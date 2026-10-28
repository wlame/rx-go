package webapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/wlame/rx-go/internal/tasks"
)

// A directory as input_path (a link to one too) is refused with 400
// `<input as sent>: is a directory` before any task exists, as
// `rx compress <dir>` refuses it before any work; a regular file still
// starts a task.
func TestCompress_ADirectoryInputIs400AndCreatesNoTask(t *testing.T) {
	files := sandboxedFiles(t, map[string]string{"app.log": "alpha\n"})
	root := filepath.Dir(files["app.log"])
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("sub", filepath.Join(root, "to-sub")); err != nil {
		t.Fatal(err)
	}
	manager := tasks.New(tasks.Config{})
	ts := httptest.NewServer(NewServer(Config{AppVersion: "unit-test", TaskManager: manager}))
	t.Cleanup(ts.Close)
	t.Cleanup(func() { awaitEveryTask(t, manager) })

	for _, sent := range []string{root + "/sub", root + "/sub/", root + "/to-sub"} {
		body := fmt.Sprintf(`{"input_path": %q, "output_path": %q}`, sent, root+"/sub.zst")
		status, answer := postCompressRaw(t, ts.URL, body)
		if status != http.StatusBadRequest || answer["detail"] != sent+": is a directory" {
			t.Errorf("%s: %d %v, want 400 %q", sent, status, answer, sent+": is a directory")
		}
	}
	if n := len(manager.List()); n != 0 {
		t.Errorf("%d tasks were created", n)
	}
	if _, err := os.Lstat(filepath.Join(root, "sub.zst")); !os.IsNotExist(err) {
		t.Errorf("sub.zst exists: %v", err)
	}
	body := fmt.Sprintf(`{"input_path": %q, "output_path": %q}`, files["app.log"], root+"/app.zst")
	if status, answer := postCompressRaw(t, ts.URL, body); status != http.StatusOK {
		t.Errorf("app.log: %d %v, want 200", status, answer)
	}
}
