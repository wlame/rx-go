package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// `rx index --info` and `--delete` on a directory read the stored indexes
// of the files a build of the same directory lists: the files directly in
// it, or every file below it with -r.

// indexTree writes tree/ with a file at the top and one in a
// subdirectory, and returns the directory holding tree/ and an
// environment with a cache directory of its own that every run of one
// test shares.
func indexTree(t *testing.T) (string, []string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "tree", "sub"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	files := map[string]string{
		"tree/a.log":     "LINE 1 a\nLINE 2 a\n",
		"tree/sub/b.log": "LINE 1 b\n",
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	// runRxIn sets a fresh RX_CACHE_DIR first; the later value given
	// here wins, so every run of the test sees the same cache.
	return dir, []string{"RX_CACHE_DIR=" + t.TempDir()}
}

// infoPaths is the path of every entry of an `--info --json` document of
// several files; each entry must hold an index.
func infoPaths(t *testing.T, stdout string) []string {
	t.Helper()
	var doc struct {
		Files []struct {
			Path  string          `json:"path"`
			Index json.RawMessage `json:"index"`
		} `json:"files"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("decode --info document: %v\n%s", err, stdout)
	}
	got := make([]string, 0, len(doc.Files))
	for _, file := range doc.Files {
		if !strings.HasPrefix(string(file.Index), "{") {
			t.Errorf("entry %s has no index: %s", file.Path, file.Index)
		}
		got = append(got, file.Path)
	}
	return got
}

// buildTree indexes every file of tree/ and fails the test when the
// build does not succeed.
func buildTree(t *testing.T, dir string, env []string) {
	t.Helper()
	if code, _, stderr := runRxIn(t, dir, env, "index", "-r", "--threshold=0", "tree"); code != 0 {
		t.Fatalf("index -r tree exited %d: %s", code, stderr)
	}
}

func TestIndexInfo_RecursiveListsEveryIndexedFileOfTheTree(t *testing.T) {
	dir, env := indexTree(t)
	buildTree(t, dir, env)

	code, stdout, stderr := runRxIn(t, dir, env, "index", "-r", "--info", "tree", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if got, want := infoPaths(t, stdout), []string{"tree/a.log", "tree/sub/b.log"}; !reflect.DeepEqual(got, want) {
		t.Errorf("paths: got %q, want %q", got, want)
	}

	code, stdout, stderr = runRxIn(t, dir, env, "index", "-r", "--info", "tree")
	if code != 0 {
		t.Fatalf("human: exit %d: %s", code, stderr)
	}
	for _, path := range []string{"tree/a.log", "tree/sub/b.log"} {
		if !strings.Contains(stdout, path) {
			t.Errorf("human output lacks %s:\n%s", path, stdout)
		}
	}
}

func TestIndexInfo_WithoutRecursiveListsTheFilesDirectlyInTheDirectory(t *testing.T) {
	dir, env := indexTree(t)
	buildTree(t, dir, env)

	code, stdout, stderr := runRxIn(t, dir, env, "index", "--info", "tree", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if got, want := infoPaths(t, stdout), []string{"tree/a.log"}; !reflect.DeepEqual(got, want) {
		t.Errorf("paths: got %q, want %q", got, want)
	}
}

func TestIndexInfo_OnATreeWithoutAnIndexExitsThree(t *testing.T) {
	dir, env := indexTree(t)

	code, _, stderr := runRxIn(t, dir, env, "index", "-r", "--info", "tree")
	if code != 3 {
		t.Fatalf("exit %d, want 3: %s", code, stderr)
	}
	if !strings.Contains(stderr, "No index found for tree") {
		t.Errorf("stderr: %q", stderr)
	}
}

func TestIndexDelete_RecursiveRemovesEveryIndexOfTheTree(t *testing.T) {
	dir, env := indexTree(t)
	buildTree(t, dir, env)

	code, stdout, stderr := runRxIn(t, dir, env, "index", "-r", "--delete", "tree")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if want := "deleted index for tree/a.log\ndeleted index for tree/sub/b.log\n"; stdout != want {
		t.Errorf("stdout: got %q, want %q", stdout, want)
	}

	if code, _, stderr := runRxIn(t, dir, env, "index", "-r", "--info", "tree"); code != 3 {
		t.Errorf("--info after --delete: exit %d, want 3: %s", code, stderr)
	}

	code, stdout, stderr = runRxIn(t, dir, env, "index", "-r", "--delete", "tree")
	if code != 0 {
		t.Fatalf("second delete: exit %d: %s", code, stderr)
	}
	if want := "no index found for tree\n"; stdout != want {
		t.Errorf("second delete stdout: got %q, want %q", stdout, want)
	}
}

// A directory beside a file over several paths: the directory gives one
// entry per indexed file below it, or itself with index null (a failure
// of the not-found kind, exit 3) when none of them has one.
func TestIndexInfo_ADirectoryAmongSeveralPathsGivesItsIndexedFiles(t *testing.T) {
	dir, env := indexTree(t)
	if code, _, stderr := runRxIn(t, dir, env, "index", "--threshold=0", "tree/sub/b.log"); code != 0 {
		t.Fatalf("index b.log exited %d: %s", code, stderr)
	}

	code, stdout, stderr := runRxIn(t, dir, env, "index", "-r", "--info", "tree", "tree/sub/b.log", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if got, want := infoPaths(t, stdout), []string{"tree/sub/b.log", "tree/sub/b.log"}; !reflect.DeepEqual(got, want) {
		t.Errorf("paths: got %q, want %q", got, want)
	}

	code, stdout, _ = runRxIn(t, dir, env, "index", "--info", "tree", "tree/sub/b.log", "--json")
	if code != 3 {
		t.Fatalf("top-level tree without an index: exit %d, want 3", code)
	}
	var doc struct {
		Files []struct {
			Path  string          `json:"path"`
			Index json.RawMessage `json:"index"`
		} `json:"files"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("decode: %v\n%s", err, stdout)
	}
	if len(doc.Files) != 2 || doc.Files[0].Path != "tree" || string(doc.Files[0].Index) != "null" || doc.Files[1].Path != "tree/sub/b.log" {
		t.Errorf("entries: %s", stdout)
	}
}
