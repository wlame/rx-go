package findings

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// rewriteFile replaces old by its replacement in the file at path, which
// must hold it.
func rewriteFile(t *testing.T, path, old, replacement string) {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // the test's own cache
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		t.Fatalf("%s does not hold %s", path, old)
	}
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(data), old, replacement)), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A cache directory of an earlier format version counts as absent: a read
// finds nothing, a scan scans every selected signature again, and the
// directory then carries the current version. A format 2 directory is
// written here as that format is: without the marks of times.
func TestScan_APreviousCacheVersionIsAbsent(t *testing.T) {
	for _, version := range []int{2, 1} {
		t.Run(fmt.Sprintf("version-%d", version), func(t *testing.T) {
			cat := loadCatalogue(t, allDefs...)
			text := sampleLog()
			file := classify(t, writeLog(t, t.TempDir(), "app.log", text))
			opts := testOptions(t)
			dir := cacheDir(opts.Dir, file.Path())
			s, rec := newRecordedScheduler(1)
			sel := pick(t, cat, "err-line", "warn-line")
			mustScan(t, s, file, cat, sel, opts)
			rec.scanned()

			metaPath := filepath.Join(dir, metaName)
			rewriteFile(t, metaPath, `"version":3,`, fmt.Sprintf(`"version":%d,`, version))
			for _, name := range []string{metaName, "err-line.json", "warn-line.json"} {
				rewriteFile(t, filepath.Join(dir, name), `,"times_computed":true`, "")
			}
			if ans, err := s.read(file, cat, sel, opts); err != nil || len(ans.Missing) != len(sel) || ans.State != StateNone {
				t.Errorf("a read answers %+v, %v, want a miss", ans, err)
			}

			got := mustScan(t, s, file, cat, sel, opts)
			if scans := rec.scanned(); !reflect.DeepEqual(scans, [][]string{{"err-line", "warn-line"}}) {
				t.Fatalf("scanned %v, want both signatures again", scans)
			}
			requireSameFindings(t, got, coldAnswer(t, text, cat, "err-line", "warn-line"))
			data, err := os.ReadFile(metaPath) //nolint:gosec // the test's own cache
			if err != nil {
				t.Fatal(err)
			}
			var meta map[string]any
			if err := json.Unmarshal(data, &meta); err != nil {
				t.Fatal(err)
			}
			if meta["version"] != float64(CacheVersion) {
				t.Errorf("version after the rescan %v, want %d", meta["version"], CacheVersion)
			}
			requireMarks(t, dir, true, "err-line", "warn-line")
		})
	}
}
