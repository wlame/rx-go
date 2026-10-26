package webapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/wlame/rx-go/internal/cachefill"
	"github.com/wlame/rx-go/internal/tasks"
)

// indexThresholdServer is a server over one search root holding app.log
// and a directory sub/, with its task manager, so a test can see that a
// refused request created no task.
func indexThresholdServer(t *testing.T) (*httptest.Server, *tasks.Manager, string) {
	t.Helper()
	files := sandboxedFiles(t, map[string]string{"app.log": "alpha\nbeta\n"})
	root := filepath.Dir(files["app.log"])
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "b.log"), []byte("gamma\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	manager := tasks.New(tasks.Config{})
	ts := httptest.NewServer(NewServer(Config{AppVersion: "unit-test", TaskManager: manager}))
	t.Cleanup(ts.Close)
	t.Cleanup(func() { awaitEveryTask(t, manager) })
	return ts, manager, root
}

// postIndexRaw POSTs body to /v1/index and returns the status and the
// decoded answer.
func postIndexRaw(t *testing.T, url, body string) (int, map[string]any) {
	t.Helper()
	resp, err := http.Post(url+"/v1/index", "application/json", bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var decoded map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&decoded)
	return resp.StatusCode, decoded
}

// A threshold whose byte count does not fit in 64 bits is a 422 naming
// the bound, for a file and a directory alike, before any path is
// looked at and before any task exists.
func TestIndexPost_AThresholdOutsideItsBoundsIs422(t *testing.T) {
	ts, manager, root := indexThresholdServer(t)
	maxMB, minMB := int64(cachefill.MaxThresholdMB), int64(cachefill.MinThresholdMB)
	for _, tc := range []struct {
		path      string
		threshold string
		want      string
	}{
		{filepath.Join(root, "app.log"), fmt.Sprint(maxMB + 1), fmt.Sprintf("threshold must be at most %d, got %d", maxMB, maxMB+1)},
		{filepath.Join(root, "app.log"), "17592186044416", "threshold must be at most 8796093022207, got 17592186044416"},
		{filepath.Join(root, "app.log"), "9223372036854775807", "threshold must be at most 8796093022207, got 9223372036854775807"},
		{filepath.Join(root, "sub"), fmt.Sprint(maxMB + 1), fmt.Sprintf("threshold must be at most %d, got %d", maxMB, maxMB+1)},
		{filepath.Join(root, "app.log"), fmt.Sprint(minMB - 1), "threshold must be at least -8796093022208, got -8796093022209"},
		{filepath.Join(root, "sub"), "-9223372036854775808", "threshold must be at least -8796093022208, got -9223372036854775808"},
		{"nope.log", fmt.Sprint(maxMB + 1), fmt.Sprintf("threshold must be at most %d, got %d", maxMB, maxMB+1)},
		{"/outside/the/roots.log", fmt.Sprint(maxMB + 1), fmt.Sprintf("threshold must be at most %d, got %d", maxMB, maxMB+1)},
	} {
		body := fmt.Sprintf(`{"path": %q, "threshold": %s}`, tc.path, tc.threshold)
		status, answer := postIndexRaw(t, ts.URL, body)
		if status != http.StatusUnprocessableEntity || answer["detail"] != tc.want {
			t.Errorf("%s: %d %v, want 422 %q", body, status, answer, tc.want)
		}
	}
	if n := len(manager.List()); n != 0 {
		t.Errorf("%d tasks were created", n)
	}
}

// The largest threshold that fits is read as a size: a small file below
// it is refused with 400, as any file below its threshold is.
func TestIndexPost_TheLargestThresholdSkipsASmallFile(t *testing.T) {
	ts, manager, root := indexThresholdServer(t)
	body := fmt.Sprintf(`{"path": %q, "threshold": %d}`, filepath.Join(root, "app.log"), int64(cachefill.MaxThresholdMB))
	if status, answer := postIndexRaw(t, ts.URL, body); status != http.StatusBadRequest {
		t.Errorf("%d %v, want 400", status, answer)
	}
	if n := len(manager.List()); n != 0 {
		t.Errorf("%d tasks were created", n)
	}
}
