package paths

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeFile writes a one-line file at path, creating nothing else.
func writeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("LINE 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// symlinkAt makes the link path pointing at target.
func symlinkAt(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

// walkLinksWithoutRoots builds a tree holding logs/ with a plain file,
// links to a hidden file beside it, to a file in a hidden directory above
// it and to a plain file above it, walks logs/ recursively with no search
// root, and returns the walk's refusal for each path relative to the
// tree ("" for a path it reads).
func walkLinksWithoutRoots(t *testing.T, includeHidden bool) map[string]string {
	t.Helper()
	Reset()
	t.Cleanup(Reset)
	SetIncludeHidden(includeHidden)
	t.Cleanup(func() { SetIncludeHidden(false) })

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"logs", ".private"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(root, "logs", "a.log"))
	writeFile(t, filepath.Join(root, "logs", ".hidden.log"))
	writeFile(t, filepath.Join(root, ".private", "p.log"))
	writeFile(t, filepath.Join(root, "up.log"))
	symlinkAt(t, ".hidden.log", filepath.Join(root, "logs", "hid.log"))
	symlinkAt(t, "../.private/p.log", filepath.Join(root, "logs", "priv.log"))
	symlinkAt(t, "../.private", filepath.Join(root, "logs", "priv-dir"))
	symlinkAt(t, "../up.log", filepath.Join(root, "logs", "up.log"))

	entries, err := WalkDir(filepath.Join(root, "logs"), true)
	if err != nil {
		t.Fatalf("WalkDir: %v", err)
	}
	got := map[string]string{}
	for _, entry := range entries {
		rel, err := filepath.Rel(root, entry.Path)
		if err != nil {
			t.Fatal(err)
		}
		got[rel] = entry.Refused
	}
	return got
}

func TestWalkDir_WithoutRootsRefusesALinkIntoAHiddenEntry(t *testing.T) {
	got := walkLinksWithoutRoots(t, false)

	want := map[string]string{
		"logs/a.log":    "",
		"logs/up.log":   "",
		"logs/hid.log":  ReasonLinkHidden,
		"logs/priv.log": ReasonLinkHidden,
		"logs/priv-dir": ReasonLinkHidden,
	}
	for path, wantReason := range want {
		reason, ok := got[path]
		if !ok {
			t.Errorf("%s not reported: %v", path, got)
			continue
		}
		if reason != wantReason {
			t.Errorf("%s: refused %q, want %q", path, reason, wantReason)
		}
	}
	for path := range got {
		if strings.Contains(path, ".hidden") || strings.HasSuffix(path, "/p.log") {
			t.Errorf("the walk reached %s through a hidden entry", path)
		}
	}
}

func TestWalkDir_WithoutRootsFollowsALinkIntoAHiddenEntryWithHidden(t *testing.T) {
	got := walkLinksWithoutRoots(t, true)

	for _, path := range []string{"logs/hid.log", "logs/priv.log", "logs/priv-dir/p.log", "logs/.hidden.log"} {
		reason, ok := got[path]
		if !ok || reason != "" {
			t.Errorf("%s: refused %q (reported %v), want it read with hidden entries on", path, reason, ok)
		}
	}
}

// A walk of a directory the caller named inside a hidden directory
// follows a link that stays within what the walk itself names: the
// hidden component is shared with the walked directory.
func TestWalkDir_InsideANamedHiddenDirectoryFollowsItsPlainLinks(t *testing.T) {
	Reset()
	t.Cleanup(Reset)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".logs", "app"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, ".logs", "other.log"))
	symlinkAt(t, "../other.log", filepath.Join(root, ".logs", "app", "other.log"))

	entries, err := WalkDir(filepath.Join(root, ".logs", "app"), true)
	if err != nil {
		t.Fatalf("WalkDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Refused != "" || entries[0].File.IsZero() {
		t.Fatalf("walk reported %+v, want the one link read", entries)
	}
}

func TestHiddenComponentBeyond(t *testing.T) {
	cases := []struct{ from, canonical, want string }{
		{"/x/.logs/app", "/x/.logs/b.log", ""},
		{"/x/logs", "/x/.private/p.log", ".private"},
		{"/x/logs", "/x/logs/.hidden.log", ".hidden.log"},
		{"/x/logs", "/x/up.log", ""},
		{"/", "/.a/b", ".a"},
	}
	for _, c := range cases {
		if got := hiddenComponentBeyond(c.from, c.canonical); got != c.want {
			t.Errorf("hiddenComponentBeyond(%q, %q) = %q, want %q", c.from, c.canonical, got, c.want)
		}
	}
}
