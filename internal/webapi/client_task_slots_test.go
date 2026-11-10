package webapi

import (
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/wlame/rx-go/internal/tasks"
)

// heldWorks hands a queue works that each wait for their own release
// and report their start on started, so a test decides when a slot
// frees and sees which task took it.
type heldWorks struct {
	manager *tasks.Manager
	started chan string
	mu      sync.Mutex
	release map[string]chan struct{}
}

func newHeldWorks(manager *tasks.Manager) *heldWorks {
	return &heldWorks{manager: manager, started: make(chan string, 16), release: map[string]chan struct{}{}}
}

// work is the work of task id: it reports its start, waits for its
// release and completes the task.
func (h *heldWorks) work(id string) func() {
	h.mu.Lock()
	h.release[id] = make(chan struct{})
	h.mu.Unlock()
	return func() {
		h.started <- id
		h.mu.Lock()
		release := h.release[id]
		h.mu.Unlock()
		<-release
		h.manager.Complete(id, nil)
	}
}

// let releases task id's work.
func (h *heldWorks) let(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	close(h.release[id])
}

// awaitDone waits for task id to end.
func awaitDone(t *testing.T, manager *tasks.Manager, id string) {
	t.Helper()
	done, ok := manager.Done(id)
	if !ok {
		t.Fatalf("no task %s", id)
	}
	<-done
}

// queueTaskStatus is task id's status.
func queueTaskStatus(t *testing.T, manager *tasks.Manager, id string) tasks.Status {
	t.Helper()
	task, ok := manager.Get(id)
	if !ok {
		t.Fatalf("no task %s", id)
	}
	return task.Status
}

// At most maxRunning tasks run; the others stay queued with no
// goroutine, and start as running ones end, oldest first.
func TestClientTaskSlots_RunsAtMostTheLimitAndStartsTheOthersInCreationOrder(t *testing.T) {
	manager := tasks.New(tasks.Config{})
	held := newHeldWorks(manager)
	slots := newClientTaskSlots(manager, nil, 2)
	var ids []string
	for _, name := range []string{"a.log", "b.log", "c.log", "d.log"} {
		task, _ := manager.Create(filepath.Join("/invented", name), indexOperation)
		ids = append(ids, task.TaskID)
		slots.submit(task.TaskID, indexOperation, held.work(task.TaskID))
	}

	first := []string{<-held.started, <-held.started}
	slices.Sort(first)
	want := []string{ids[0], ids[1]}
	slices.Sort(want)
	if !slices.Equal(first, want) {
		t.Fatalf("the first two started: %q, want %q", first, want)
	}
	for _, id := range ids[2:] {
		if got := queueTaskStatus(t, manager, id); got != tasks.StatusQueued {
			t.Errorf("task %s: %s, want queued", id, got)
		}
	}
	if running, waiting := slots.counts(); running != 2 || waiting != 2 {
		t.Errorf("counts: %d running, %d waiting; want 2 and 2", running, waiting)
	}

	held.let(ids[0])
	if next := <-held.started; next != ids[2] {
		t.Errorf("after the first ended, %s started; want the third, %s", next, ids[2])
	}
	held.let(ids[1])
	if next := <-held.started; next != ids[3] {
		t.Errorf("after the second ended, %s started; want the fourth, %s", next, ids[3])
	}
	held.let(ids[2])
	held.let(ids[3])
	for _, id := range ids {
		awaitDone(t, manager, id)
		if got := queueTaskStatus(t, manager, id); got != tasks.StatusCompleted {
			t.Errorf("task %s: %s, want completed", id, got)
		}
	}
}

// A queued task over a directory that is cancelled leaves the queue and
// ends cancelled at once; its work never runs.
func TestClientTaskSlots_ACancelledQueuedTaskEndsCancelledAndNeverRuns(t *testing.T) {
	manager := tasks.New(tasks.Config{})
	held := newHeldWorks(manager)
	slots := newClientTaskSlots(manager, nil, 1)
	running, _ := manager.Create("/invented/a.log", indexOperation)
	slots.submit(running.TaskID, indexOperation, held.work(running.TaskID))
	<-held.started
	folder, _, _ := manager.CreateStoppable("/invented/dir", indexOperation)
	slots.submit(folder.TaskID, indexOperation, func() { t.Error("the cancelled task ran") })

	if err := manager.Cancel(folder.TaskID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	slots.withdraw(folder.TaskID)
	if got := queueTaskStatus(t, manager, folder.TaskID); got != tasks.StatusCancelled {
		t.Errorf("status: %s, want cancelled", got)
	}
	if _, waiting := slots.counts(); waiting != 0 {
		t.Errorf("%d tasks still waiting", waiting)
	}
	held.let(running.TaskID)
	awaitDone(t, manager, running.TaskID)
}

// Once the queue is closed (the server stopped), no queued task starts:
// the waiting ones are dropped and stay queued.
func TestClientTaskSlots_NoQueuedTaskStartsAfterTheQueueCloses(t *testing.T) {
	manager := tasks.New(tasks.Config{})
	held := newHeldWorks(manager)
	slots := newClientTaskSlots(manager, nil, 1)
	running, _ := manager.Create("/invented/a.log", indexOperation)
	slots.submit(running.TaskID, indexOperation, held.work(running.TaskID))
	<-held.started
	waiting, _ := manager.Create("/invented/b.log", indexOperation)
	slots.submit(waiting.TaskID, indexOperation, func() { t.Error("a task started after the close") })

	slots.close()
	held.let(running.TaskID)
	awaitDone(t, manager, running.TaskID)
	if _, left := slots.counts(); left != 0 {
		t.Errorf("%d tasks still waiting after the close", left)
	}
	if got := queueTaskStatus(t, manager, waiting.TaskID); got != tasks.StatusQueued {
		t.Errorf("status: %s, want queued", got)
	}
	late, _ := manager.Create("/invented/c.log", indexOperation)
	slots.submit(late.TaskID, indexOperation, func() { t.Error("a task submitted after the close started") })
}

// Over the routes: with RX_MAX_INDEX_BUILDS 2, three index posts and a
// compress post each answer 200 with a queued task; two run, two stay
// queued, and all four complete once the running ones are let go.
func TestClientTasks_IndexAndCompressPostsShareTheLimit(t *testing.T) {
	gate := make(chan struct{})
	started := make(chan string, 8)
	f := newFindingsFixture(t, func(c *Config) {
		c.MaxIndexBuilds = 2
		c.clientTaskGate = func(id string) {
			started <- id
			<-gate
		}
	})
	for _, name := range []string{"c.log", "d.log"} {
		writeFixture(t, filepath.Join(f.root, name), []byte("LINE 1 a\nLINE 2 b\n"))
	}
	var ids []string
	for _, body := range []map[string]any{
		{"path": f.log, "threshold": 0},
		{"path": filepath.Join(f.root, "c.log"), "threshold": 0},
		{"path": filepath.Join(f.root, "d.log"), "threshold": 0},
	} {
		ids = append(ids, f.startTask(t, "/v1/index", body).TaskID)
	}
	ids = append(ids, f.startTask(t, "/v1/compress", map[string]any{
		"input_path": filepath.Join(f.dir, "other.log"), "output_path": filepath.Join(f.root, "other.log.zst"),
	}).TaskID)

	runningNow := map[string]bool{<-started: true, <-started: true}
	for _, id := range ids {
		want := "queued"
		if runningNow[id] {
			want = "running"
		}
		if got := f.taskStatus(t, id).Status; got != want {
			t.Errorf("task %s: %s, want %s", id, got, want)
		}
	}
	if !runningNow[ids[0]] || !runningNow[ids[1]] {
		t.Errorf("the first two posts are not the ones running: %v", runningNow)
	}
	close(gate)
	for _, id := range ids {
		if end, _ := f.finish(t, id); end.Status != "completed" {
			t.Errorf("task %s: %+v", id, end)
		}
	}
}

// Over the routes: a queued task over a directory that DELETE cancels
// answers cancelled at once and never runs.
func TestClientTasks_DeleteOfAQueuedDirectoryTaskEndsItCancelled(t *testing.T) {
	gate := make(chan struct{})
	started := make(chan string, 8)
	f := newFindingsFixture(t, func(c *Config) {
		c.MaxIndexBuilds = 1
		c.clientTaskGate = func(id string) {
			started <- id
			<-gate
		}
	})
	file := f.startTask(t, "/v1/index", map[string]any{"path": f.log, "threshold": 0})
	<-started
	folder := f.startTask(t, "/v1/index", map[string]any{"path": f.dir, "threshold": 0})
	if folder.Status != "queued" {
		t.Fatalf("the directory task: %+v", folder)
	}

	status, raw := f.call(t, http.MethodDelete, "/v1/tasks/"+folder.TaskID, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("DELETE: %d %s", status, raw)
	}
	var answer struct {
		Status string `json:"status"`
	}
	decode(t, raw, &answer)
	if answer.Status != "cancelled" {
		t.Errorf("DELETE answered %s, want cancelled", answer.Status)
	}
	close(gate)
	if end, _ := f.finish(t, file.TaskID); end.Status != "completed" {
		t.Errorf("file task: %+v", end)
	}
	if end := f.taskStatus(t, folder.TaskID); end.Status != "cancelled" || end.Result != nil {
		t.Errorf("directory task: %+v", end)
	}
	select {
	case id := <-started:
		t.Errorf("task %s started after the cancel", id)
	default:
	}
}
