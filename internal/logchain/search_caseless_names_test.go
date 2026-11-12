package logchain

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/wlame/rx-go/pkg/rxtypes"
)

// caselessDir returns a new directory on the test's temporary disk, and
// skips the test when that disk is case-sensitive.
func caselessDir(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(base, "probe")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(base, "PROBE")); err != nil {
		t.Skipf("the disk is case-sensitive: PROBE does not lead to probe (%v)", err)
	}
	if err := os.Remove(probe); err != nil {
		t.Fatal(err)
	}
	return base
}

// writeTree writes each file of files under base, making its
// directories.
func writeTree(t *testing.T, base string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		path := filepath.Join(base, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// namedFiles is the file names of answer, sorted.
func namedFiles(answer *rxtypes.ChainTraceResponse) []string {
	named := make([]string, 0, len(answer.Files))
	for _, path := range answer.Files {
		named = append(named, path)
	}
	slices.Sort(named)
	return named
}

// requireOncePerLineInTheChain fails unless answer names want (sorted)
// and holds n matches, each in a chain.
func requireOncePerLineInTheChain(t *testing.T, label string, answer *rxtypes.ChainTraceResponse, want []string, n int) {
	t.Helper()
	slices.Sort(want)
	if got := namedFiles(answer); !slices.Equal(got, want) {
		t.Errorf("%s: files %v, want %v", label, got, want)
	}
	if len(answer.Matches) != n {
		t.Errorf("%s: %d matches, want %d", label, len(answer.Matches), n)
	}
	for _, m := range answer.Matches {
		if m.Chain == nil {
			t.Errorf("%s: match %q of %s is in no chain", label, *m.LineText, answer.Files[m.File])
		}
	}
}

// On a case-insensitive disk, a part named on its own under another
// spelling of its directory is the same directory entry as the part its
// chain lists: it is searched once, in its chain, whichever path comes
// first, and keeps the spelling it was reached under first.
func TestSearch_APartNamedUnderAnotherCaseOfItsDirectoryIsSearchedOnce(t *testing.T) {
	base := caselessDir(t)
	writeTree(t, base, map[string]string{
		"F/logs/syslog.1": "LINE 1\nLINE 2\nLINE 3\n",
		"F/logs/syslog":   "LINE 4\nLINE 5\nLINE 6\n",
	})
	own, chain := filepath.Join(base, "F/LOGS/syslog.1"), filepath.Join(base, "F/logs/syslog")
	for _, tc := range []struct {
		paths []string
		first string
	}{
		{[]string{own, chain}, own},
		{[]string{chain, own}, filepath.Join(base, "F/logs/syslog.1")},
	} {
		answer := searchFor(t, SearchRequest{Paths: tc.paths, Patterns: []string{"LINE"}}).Answer
		requireOncePerLineInTheChain(t, tc.paths[0]+" first", answer, []string{tc.first, chain}, 6)
	}
}

// On a case-insensitive disk, a part named on its own under another case
// of its own name (SYSLOG.1 for the part syslog.1) reaches the one entry
// of its directory with its device and inode: it is searched once, in
// its chain, whichever path comes first.
func TestSearch_APartNamedUnderAnotherCaseOfItsNameIsSearchedOnce(t *testing.T) {
	base := caselessDir(t)
	writeTree(t, base, map[string]string{
		"logs/syslog.1": "LINE 1\nLINE 2\nLINE 3\n",
		"logs/syslog":   "LINE 4\nLINE 5\nLINE 6\n",
	})
	own, chain := filepath.Join(base, "logs/SYSLOG.1"), filepath.Join(base, "logs/syslog")
	for _, tc := range []struct {
		paths []string
		first string
	}{
		{[]string{chain, own}, filepath.Join(base, "logs/syslog.1")},
		{[]string{own, chain}, own},
	} {
		answer := searchFor(t, SearchRequest{Paths: tc.paths, Patterns: []string{"LINE"}}).Answer
		requireOncePerLineInTheChain(t, tc.paths[0]+" first", answer, []string{chain, tc.first}, 6)
	}
}

// On a case-insensitive disk, another encoding of a part named under
// another case of its name (APP.LOG.1.GZ beside app.log.1) is that
// encoding: it is skipped once, under the name its directory lists, and
// never searched, whichever path comes first.
func TestSearch_AnotherEncodingNamedUnderAnotherCaseOfItsNameIsSkipped(t *testing.T) {
	dir := filepath.Join(caselessDir(t), "chain")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sameFileChain(t, dir)
	storeIndexes(t, dir, "app.log.2.gz", "app.log.1")
	handle, other := filepath.Join(dir, "app.log"), filepath.Join(dir, "APP.LOG.1.GZ")
	for _, paths := range [][]string{{handle, other}, {other, handle}} {
		answer := searchFor(t, SearchRequest{Paths: paths, Patterns: []string{"LINE"}}).Answer
		requireEachLineOnceInOneChain(t, paths[0]+" first", answer)
		if want := filepath.Join(dir, otherEncodingName); answer.SkippedFiles[0] != want {
			t.Errorf("%s first: skipped %v, want %s", paths[0], answer.SkippedFiles, want)
		}
	}
}

// Another case of a part's name that two hard links in its directory
// share a device and inode with cannot be told from either link: it is
// searched as a file of its own beside the chain, so no line is lost.
func TestSearch_AnotherCaseOfANameTwoHardLinksShareIsSearchedOnItsOwn(t *testing.T) {
	base := caselessDir(t)
	writeTree(t, base, map[string]string{
		"logs/syslog.1": "LINE 1\nLINE 2\nLINE 3\n",
		"logs/syslog":   "LINE 4\nLINE 5\nLINE 6\n",
	})
	if err := os.Link(filepath.Join(base, "logs/syslog.1"), filepath.Join(base, "logs/kept.txt")); err != nil {
		t.Fatal(err)
	}
	paths := []string{filepath.Join(base, "logs/syslog"), filepath.Join(base, "logs/SYSLOG.1")}

	answer := searchFor(t, SearchRequest{Paths: paths, Patterns: []string{"LINE"}}).Answer

	want := []string{filepath.Join(base, "logs/SYSLOG.1"), filepath.Join(base, "logs/syslog"), filepath.Join(base, "logs/syslog.1")}
	if got := namedFiles(answer); !slices.Equal(got, want) {
		t.Errorf("files %v, want %v", got, want)
	}
	if len(answer.Matches) != 9 {
		t.Errorf("%d matches, want 9", len(answer.Matches))
	}
	alone := 0
	for _, m := range answer.Matches {
		if m.Chain == nil {
			alone++
		}
	}
	if alone != 3 {
		t.Errorf("%d matches in no chain, want the 3 of the file named on its own", alone)
	}
}
