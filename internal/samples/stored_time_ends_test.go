package samples

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wlame/rx-go/internal/filekind"
	"github.com/wlame/rx-go/internal/index"
	"github.com/wlame/rx-go/internal/paths"
	"github.com/wlame/rx-go/internal/timestamps"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// storedEndsOf reads the first and last time of path with the given
// loader.
func storedEndsOf(t *testing.T, path string, loader IndexLoader, lastWanted bool) StoredTimeEnds {
	t.Helper()
	source, err := paths.Pin(path)
	if err != nil {
		t.Fatal(err)
	}
	f, err := source.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	ends, err := StoredTimeEndsOf(t.Context(), StoredTimeEndsRequest{
		Source: source, Kind: filekind.OfForReading(f, source.Info().Size()), IndexLoader: loader, LastWanted: lastWanted,
	})
	if err != nil {
		t.Fatalf("StoredTimeEndsOf(%s): %v", path, err)
	}
	return ends
}

// endsText renders the ends for a comparison and a failure message.
func endsText(e StoredTimeEnds) string {
	ms := func(v *int64) string {
		if v == nil {
			return "nil"
		}
		return fmt.Sprint(*v)
	}
	return fmt.Sprintf("{%v %s %s}", e.HasTimestamps, ms(e.FirstMS), ms(e.LastMS))
}

// The ends are the values a scan stores, so they do not move with
// RX_LOG_TZ as the instants of TimeRange do. Every storage gives the same
// ones with an index and without; only a stream without an index lacks
// the last.
func TestStoredTimeEnds_EveryStorageWithAndWithoutAnIndex(t *testing.T) {
	t.Setenv("RX_LOG_TZ", "Europe/Berlin")
	lines := timeRangeLines(300)
	_, _, firstMS, lastMS := firstAndLastStamped(lines)
	both := fmt.Sprintf("{true %d %d}", firstMS, lastMS)
	firstOnly := fmt.Sprintf("{true %d nil}", firstMS)
	withoutIndex := map[string]string{"plain": both, "seekable": both, "gzip": firstOnly}
	copies := timeCopies(t, textOf(lines))
	if len(copies) != len(withoutIndex) {
		t.Fatalf("the copies %v are not the three expected", copies)
	}
	for name, path := range copies {
		if got := endsText(storedEndsOf(t, path, NoIndex, true)); got != withoutIndex[name] {
			t.Errorf("%s without an index: %s, want %s", name, got, withoutIndex[name])
		}
		if got := endsText(storedEndsOf(t, path, NoIndex, false)); got != firstOnly {
			t.Errorf("%s, the last not asked for: %s, want %s", name, got, firstOnly)
		}
		if got := endsText(storedEndsOf(t, path, indexedLoader(t, path), true)); got != both {
			t.Errorf("%s with an index: %s, want %s", name, got, both)
		}
	}
}

// A text without a timestamp format has no times, with an index (which
// then has no time section) and without one.
func TestStoredTimeEnds_NoFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plain.log")
	writeFile(t, path, []byte("one\ntwo\nthree\n"))
	for name, loader := range map[string]IndexLoader{"no index": NoIndex, "index": indexedLoader(t, path)} {
		if got := endsText(storedEndsOf(t, path, loader, true)); got != "{false nil nil}" {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// A year-less stamp takes its year from the file's mtime, as the scan
// and the index take it.
func TestStoredTimeEnds_YearFromTheModificationTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "syslog")
	writeFile(t, path, []byte("Dec 31 23:59:58 host app: LINE 1\nJan  1 00:00:02 host app: LINE 2\n"))
	mtime := time.Date(2026, 1, 1, 0, 1, 0, 0, time.UTC)
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	first := time.Date(2025, 12, 31, 23, 59, 58, 0, time.UTC).UnixMilli()
	last := time.Date(2026, 1, 1, 0, 0, 2, 0, time.UTC).UnixMilli()
	want := fmt.Sprintf("{true %d %d}", first, last)
	for name, loader := range map[string]IndexLoader{"no index": NoIndex, "index": indexedLoader(t, path)} {
		if got := endsText(storedEndsOf(t, path, loader, true)); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}

// An index that describes another file is not used.
func TestStoredTimeEnds_AnIndexOfAnotherFileIsNotUsed(t *testing.T) {
	dir := t.TempDir()
	path, other := filepath.Join(dir, "app.log"), filepath.Join(dir, "other.log")
	writeFile(t, path, []byte("2026-03-02 09:00:00 LINE 1\n"))
	writeFile(t, other, []byte("2001-01-01 00:00:00 LINE 1\nLINE 2\n"))
	idx, err := index.Build(other, index.BuildOptions{StepBytes: timeIndexStep})
	if err != nil {
		t.Fatal(err)
	}
	loader := func(string) (*rxtypes.UnifiedFileIndex, error) { return idx, nil }
	ms := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC).UnixMilli()
	if got, want := endsText(storedEndsOf(t, path, loader, true)), fmt.Sprintf("{true %d %d}", ms, ms); got != want {
		t.Errorf("%s, want %s", got, want)
	}
}

// The reads are bounded: nothing with an index, the head alone for the
// first time, and one step back from the end beside it for the last.
func TestBudget_StoredTimeEnds(t *testing.T) {
	path, _, size := largeTimedLog(t, 20_000)
	indexed := indexedLoader(t, path)
	counter := withCountingOpen(t)
	head := int64(timestamps.SampleBytes)
	for _, tc := range []struct {
		name       string
		loader     IndexLoader
		lastWanted bool
		budget     int64
	}{
		{"with an index", indexed, true, 0},
		{"the first alone", NoIndex, false, head},
		{"the last too", NoIndex, true, head + tailStepBytes + timestamps.WindowBytes + 1},
	} {
		counter.Store(0)
		ends := storedEndsOf(t, path, tc.loader, tc.lastWanted)
		if ends.FirstMS == nil || (ends.LastMS != nil) != tc.lastWanted {
			t.Errorf("%s: %s", tc.name, endsText(ends))
		}
		if read := counter.Load(); read > tc.budget {
			t.Errorf("%s: read %d bytes of %d; budget %d", tc.name, read, size, tc.budget)
		}
	}
}
