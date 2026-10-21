package frontend

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// ============================================================================
// Tarball extractor — traversal attacks and normal content
// ============================================================================
//
// Writing synthetic tarballs on the fly keeps tests fast and reproducible.
// Each helper returns a path to a temp tar.gz file.

type tarEntry struct {
	name     string
	data     []byte
	typeflag byte
	linkname string
}

// writeTarGz assembles a tarball from entries.
func writeTarGz(t *testing.T, entries []tarEntry) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "bundle.tar.gz")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{
			Name:     e.name,
			Mode:     0o600,
			Size:     int64(len(e.data)),
			Typeflag: e.typeflag,
			Linkname: e.linkname,
		}
		if e.typeflag == 0 {
			hdr.Typeflag = tar.TypeReg
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if len(e.data) > 0 {
			if _, err := tw.Write(e.data); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestExtractTarGz_NormalContent(t *testing.T) {
	dest := t.TempDir()
	tb := writeTarGz(t, []tarEntry{
		{name: "index.html", data: []byte("<html></html>")},
		{name: "assets/", typeflag: tar.TypeDir},
		{name: "assets/app.js", data: []byte("console.log('hi');")},
	})
	if err := extractTarGz(tb, dest); err != nil {
		t.Fatalf("extractTarGz: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "index.html")); err != nil {
		t.Errorf("index.html missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "assets/app.js")); err != nil {
		t.Errorf("assets/app.js missing: %v", err)
	}
}

func TestExtractTarGz_RejectsParentTraversal(t *testing.T) {
	dest := t.TempDir()
	tb := writeTarGz(t, []tarEntry{
		{name: "../etc/passwd", data: []byte("root:x:0:0")},
	})
	err := extractTarGz(tb, dest)
	if !errors.Is(err, ErrTarballTraversal) {
		t.Fatalf("want ErrTarballTraversal, got %v", err)
	}
	// NO file was created outside destDir.
	if _, err := os.Stat(filepath.Join(dest, "..", "etc", "passwd")); err == nil {
		t.Error("attacker file landed outside destDir")
	}
}

func TestExtractTarGz_RejectsAbsolutePath(t *testing.T) {
	dest := t.TempDir()
	tb := writeTarGz(t, []tarEntry{
		{name: "/etc/passwd", data: []byte("root:x:0:0")},
	})
	err := extractTarGz(tb, dest)
	if !errors.Is(err, ErrTarballTraversal) {
		t.Errorf("want ErrTarballTraversal, got %v", err)
	}
}

func TestExtractTarGz_RejectsDeepTraversal(t *testing.T) {
	dest := t.TempDir()
	tb := writeTarGz(t, []tarEntry{
		{name: "a/b/../../../etc/passwd", data: []byte("root")},
	})
	err := extractTarGz(tb, dest)
	if !errors.Is(err, ErrTarballTraversal) {
		t.Errorf("want ErrTarballTraversal, got %v", err)
	}
}

// A bundle holds regular files and directories only: every symbolic
// link is refused at its entry, whatever its target, and nothing after
// it is written. A link inside the tree is refused too, because a chain
// of links whose targets stay inside by their text can still lead a
// later entry out (y -> ., x -> y/.., z -> x/.., then z/evil.txt).
func TestExtractTarGz_RefusesEverySymbolicLink(t *testing.T) {
	unpack := func(entries []tarEntry) (string, string) {
		dest := filepath.Join(t.TempDir(), "out")
		if err := os.Mkdir(dest, 0o700); err != nil {
			t.Fatal(err)
		}
		err := extractTarGz(writeTarGz(t, entries), dest)
		if err == nil {
			t.Fatalf("extractTarGz(%v) = nil, want a refusal", entries)
		}
		return err.Error(), dest
	}

	// A link inside the tree, to a sibling directory.
	text, dest := unpack([]tarEntry{
		{name: "assets/v1/", typeflag: tar.TypeDir},
		{name: "assets/v1/app.js", data: []byte("a")},
		{name: "assets/current", typeflag: tar.TypeSymlink, linkname: "v1"},
		{name: "after.txt", data: []byte("after")},
	})
	if text != "symbolic link not allowed: assets/current" {
		t.Errorf("in-tree link: %q", text)
	}
	if _, err := os.Lstat(filepath.Join(dest, "assets/current")); err == nil {
		t.Error("the link was made")
	}
	if _, err := os.Stat(filepath.Join(dest, "after.txt")); err == nil {
		t.Error("an entry after the refused link was written")
	}

	// A chain is refused at its first link, before anything climbs.
	text, dest = unpack([]tarEntry{
		{name: "y", typeflag: tar.TypeSymlink, linkname: "."},
		{name: "x", typeflag: tar.TypeSymlink, linkname: "y/.."},
		{name: "z", typeflag: tar.TypeSymlink, linkname: "x/.."},
		{name: "z/evil.txt", data: []byte("e")},
	})
	if text != "symbolic link not allowed: y" {
		t.Errorf("chain: %q", text)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dest), "evil.txt")); err == nil {
		t.Error("a file was written above the destination")
	}

	// An absolute or climbing target is refused the same way.
	for _, link := range []tarEntry{
		{name: "l", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"},
		{name: "a/l", typeflag: tar.TypeSymlink, linkname: "../../x"},
	} {
		if text, _ := unpack([]tarEntry{link}); text != "symbolic link not allowed: "+link.name {
			t.Errorf("link %s -> %s: %q", link.name, link.linkname, text)
		}
	}

	// A hard link is an entry type the bundle may not hold.
	text, _ = unpack([]tarEntry{{name: "h", typeflag: tar.TypeLink, linkname: "x"}})
	if text != "unsupported tarball entry type: h (typeflag 1)" {
		t.Errorf("hard link: %q", text)
	}
}

func TestExtractTarGz_UnsupportedEntryType(t *testing.T) {
	dest := t.TempDir()
	// Hardlink is unsupported in our extractor.
	tb := writeTarGz(t, []tarEntry{
		{name: "hl", typeflag: tar.TypeLink, linkname: "anywhere"},
	})
	err := extractTarGz(tb, dest)
	if !errors.Is(err, ErrTarballUnsupportedEntry) {
		t.Errorf("want ErrTarballUnsupportedEntry, got %v", err)
	}
}

// ============================================================================
// validateTarPath direct unit tests
// ============================================================================

func TestValidateTarPath_Cases(t *testing.T) {
	dest := t.TempDir()
	absDest, _ := filepath.Abs(dest)
	okCases := []string{
		"index.html",
		"assets/app.js",
		"deeply/nested/file.txt",
	}
	for _, c := range okCases {
		if err := validateTarPath(absDest, c); err != nil {
			t.Errorf("unexpected rejection of %q: %v", c, err)
		}
	}
	badCases := []string{
		"",
		"/etc/passwd",
		"../boom",
		"a/../b", // still contains ".." segment
		"../../etc",
	}
	for _, c := range badCases {
		if err := validateTarPath(absDest, c); err == nil {
			t.Errorf("%q should have been rejected", c)
		}
	}
}

// ============================================================================
// Edge case: entry size exceeds the 512 MB cap
// ============================================================================

// The 512 MB entry-size cap is a defense against a pathological
// tarball claiming a massive size. It's hard to exercise in a unit
// test without producing a 512 MB file on disk; the code path is
// simple enough (an Int64 compare) that we settle for inspecting
// the constant via go vet / manual review. If this ever becomes a
// source of bugs, replace with an integration test that generates
// a fake-large tarball from `io.LimitReader` + custom `tar.Writer`.

// ============================================================================
// Integration: roundtrip via a real io stream (no filesystem attacker)
// ============================================================================

func TestExtractTarGz_IOCopyHappens(t *testing.T) {
	// Assemble a tarball in memory and verify file contents on disk
	// match what we put in.
	content := []byte("hello from a test")
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{
		Name:     "note.txt",
		Mode:     0o600,
		Size:     int64(len(content)),
		Typeflag: tar.TypeReg,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	tb := filepath.Join(t.TempDir(), "x.tar.gz")
	if err := os.WriteFile(tb, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	if err := extractTarGz(tb, dest); err != nil {
		t.Fatalf("extract: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "note.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, content) {
		t.Errorf("file contents mismatch: got %q want %q", got, content)
	}
}
