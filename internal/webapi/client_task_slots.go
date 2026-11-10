package webapi

import (
	"log/slog"
	"sync"

	"github.com/wlame/rx-go/internal/tasks"
)

// clientTaskSlots bounds the tasks a client starts: the index tasks of
// POST /v1/index (a file or a directory) and the compress tasks of
// POST /v1/compress. At most maxRunning of them run at once; the others
// wait as queued tasks, in the order they were created, and start as
// running ones end.
//
//   - The answer of the request does not wait: the task is created
//     queued, answered 200, and its work is handed to submit, which
//     starts it now or keeps it in the queue.
//   - A queued task holds no goroutine: the queue keeps its work as a
//     function, and a goroutine is started for it only when a slot frees
//     (finish, oldest first).
//   - A queued task that DELETE /v1/tasks/{id} cancels (a task over a
//     directory; the others cannot be cancelled) leaves the queue at once
//     and ends cancelled (withdraw); its work never runs. Once the server
//     has stopped (close) no queued task starts.
//   - The slots are this queue's own, apart from the samples builds'
//     (samplesIndexBuilds), which count against the same setting
//     (RX_MAX_INDEX_BUILDS) with slots of their own: a client that queues
//     many tasks never makes a samples lookup wait behind them, and a
//     chain's index task, which waits for its parts' samples builds,
//     never holds a slot a part needs. The findings tasks keep their own
//     bound (scanPlaces and RX_MAX_SIGNATURE_SCANS).
//
// INVARIANT: the queue's lock is taken before the task manager's, never
// the other way round: nothing the manager does calls in here.
type clientTaskSlots struct {
	maxRunning int
	tasks      *tasks.Manager
	logger     *slog.Logger
	// gate, when set (tests only), is called on a worker's goroutine with
	// its task's id after the task is marked running and before its
	// work, so a test can keep slots taken for as long as it needs.
	gate func(taskID string)

	mu sync.Mutex
	// active counts the workers started and not finished.
	active int
	// queue holds the tasks waiting for a slot, the oldest first.
	queue []waitingClientTask
	// closed is set once the server has stopped: nothing more starts.
	closed bool
}

// waitingClientTask is a task whose work waits for a slot.
type waitingClientTask struct {
	taskID    string
	operation string
	work      func()
}

// newClientTaskSlots is a queue over manager that runs at most
// maxRunning tasks at once, at least one. logger receives the panic
// records of runDetached (nil: slog's default).
func newClientTaskSlots(manager *tasks.Manager, logger *slog.Logger, maxRunning int) *clientTaskSlots {
	return &clientTaskSlots{maxRunning: max(maxRunning, 1), tasks: manager, logger: logger}
}

// submit runs work as the worker of task taskID (of operation) on a
// goroutine of its own: now when a slot is free, else once the tasks
// before it have taken theirs. The task is queued until its worker
// starts, then running. A panic in work fails the task (runDetached) and
// frees its slot. After close, submit drops work unrun.
func (q *clientTaskSlots) submit(taskID, operation string, work func()) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	waiting := waitingClientTask{taskID: taskID, operation: operation, work: work}
	if q.active < q.maxRunning {
		q.startLocked(waiting)
		return
	}
	q.queue = append(q.queue, waiting)
}

// startLocked takes a slot and starts the task's worker. The caller
// holds q.mu.
//
// Go note: the goroutine runs after startLocked returns, so it takes no
// lock the caller holds; the deferred finish gives the slot back when
// the work returns or panics (a deferred call runs during a panic's
// unwinding, before runDetached's recover turns the panic into a failed
// task).
func (q *clientTaskSlots) startLocked(waiting waitingClientTask) {
	q.active++
	gate := q.gate
	go runDetached(q.tasks, waiting.taskID, waiting.operation, q.logger, func() {
		defer q.finish()
		q.tasks.MarkRunning(waiting.taskID)
		if gate != nil {
			gate(waiting.taskID)
		}
		waiting.work()
	})
}

// finish gives a finished worker's slot back and starts the oldest
// waiting tasks while slots are free. A waiting task that is no longer
// queued is dropped: a cancel made it cancelling (it ends cancelled
// here) or it has ended.
func (q *clientTaskSlots) finish() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.active--
	for q.active < q.maxRunning && !q.closed && len(q.queue) > 0 {
		next := q.queue[0]
		q.queue = q.queue[1:]
		if !q.stillQueued(next.taskID) {
			q.tasks.Stopped(next.taskID)
			continue
		}
		q.startLocked(next)
	}
}

// stillQueued reports whether task taskID still waits to start.
func (q *clientTaskSlots) stillQueued(taskID string) bool {
	task, ok := q.tasks.Get(taskID)
	return ok && task.Status == tasks.StatusQueued
}

// withdraw takes task taskID out of the queue, if it waits there, and
// ends it as a stopped worker would (a cancelling task becomes
// cancelled). DELETE /v1/tasks/{id} calls it after the cancel, so a
// queued task's cancel ends it at once and its work never runs. A task
// whose worker has started is left to that worker.
func (q *clientTaskSlots) withdraw(taskID string) {
	if q.remove(taskID) {
		q.tasks.Stopped(taskID)
	}
}

// remove takes task taskID out of the queue and reports whether it was
// there.
func (q *clientTaskSlots) remove(taskID string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, waiting := range q.queue {
		if waiting.taskID == taskID {
			q.queue = append(q.queue[:i], q.queue[i+1:]...)
			return true
		}
	}
	return false
}

// close stops the queue when the server stops: the waiting tasks are
// dropped unrun (they stay queued), and no task starts after.
func (q *clientTaskSlots) close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	q.queue = nil
}

// counts is how many tasks run and how many wait, for tests.
func (q *clientTaskSlots) counts() (running, waiting int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.active, len(q.queue)
}
