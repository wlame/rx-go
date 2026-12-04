package findings

import (
	"testing"
	"time"

	"github.com/wlame/rx-go/internal/output"
	"github.com/wlame/rx-go/internal/signatures"
)

// Each finding's file time is the wall clock its log writes (10:00:05,
// as milliseconds read as UTC), whatever zone the answer's instant is
// read in: a zone-less file and a zoned one alike. A run without times
// has no file time.
func TestTrace_FileTimesHoldTheWallClockTheLogWrites(t *testing.T) {
	cat := loadCatalogue(t, defErrLine)
	dir := t.TempDir()
	zoneless := writeLog(t, dir, "local.log", "2026-01-15 10:00:00 INFO start\n2026-01-15 10:00:05 ERROR boom\n")
	zoned := writeLog(t, dir, "zoned.log", "2026-01-15T10:00:00+01:00 INFO start\n2026-01-15T10:00:05+01:00 ERROR boom\n")
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	instant := time.Date(2026, 1, 15, 10, 0, 5, 0, berlin).UnixMilli() // 09:00:05 UTC
	written := time.Date(2026, 1, 15, 10, 0, 5, 0, time.UTC).UnixMilli()
	opts := traceOptions(t)
	opts.LogZone = berlin
	files := traceFiles(t, zoneless, zoned)

	ans := mustTrace(t, files, cat, pick(t, cat, "err-line"), opts)
	if len(ans.Findings) != 2 || len(ans.Marks.FileTimes) != 2 {
		t.Fatalf("findings %+v, file times %v; want two of each", ans.Findings, ans.Marks.FileTimes)
	}
	for i := range ans.Findings {
		f := &ans.Findings[i]
		if f.TimeMS == nil || *f.TimeMS != instant {
			t.Errorf("%s: time_ms %v, want %d", f.File, f.TimeMS, instant)
		}
		if got := ans.Marks.FileTimes[output.KeyOf(f)]; got != written {
			t.Errorf("%s: file time %d, want %d", f.File, got, written)
		}
	}

	opts.Scan.Times = signatures.TimesNotWanted
	if ans := mustTrace(t, files, cat, pick(t, cat, "err-line"), opts); len(ans.Findings) != 2 || len(ans.Marks.FileTimes) != 0 {
		t.Errorf("without times: findings %+v, file times %v; want no time", ans.Findings, ans.Marks.FileTimes)
	}
}
