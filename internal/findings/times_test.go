package findings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/wlame/rx-go/internal/signatures"
	"github.com/wlame/rx-go/internal/sigscan"
	"github.com/wlame/rx-go/internal/testutil/compressedcopy"
	"github.com/wlame/rx-go/internal/testutil/seekablefile"
)

// timedIDs are the signatures most tests here scan: a line, a block whose
// first line has no timestamp, and a run of blank lines.
var timedIDs = []string{"err-line", "py-trace", "blank-lines"}

// bothChoices are the two choices of times of a run.
var bothChoices = []signatures.Times{signatures.TimesWanted, signatures.TimesNotWanted}

// withChoice returns opts with a run's choice of times.
func withChoice(opts ScanOptions, times signatures.Times) ScanOptions {
	opts.Times = times
	return opts
}

// coldWith scans text as a new file with a fresh cache and the choice
// times: what every answer with that choice must equal.
func coldWith(t *testing.T, text string, cat *signatures.Catalogue, times signatures.Times, ids ...string) *Answer {
	t.Helper()
	path := writeLog(t, t.TempDir(), "app.log", text)
	return mustScan(t, newScheduler(1), classify(t, path), cat, pick(t, cat, ids...), withChoice(testOptions(t), times))
}

// timedCount is how many findings of ans have a time, and how many have
// none; a finding without a time must have no zone offset either.
func timedCount(t *testing.T, ans *Answer) (timed, untimed int) {
	t.Helper()
	for id, r := range ans.BySignature {
		for _, f := range r.Findings {
			if f.TimeMS != nil {
				timed++
				continue
			}
			untimed++
			if f.TimeOffsetMinutes != 0 {
				t.Errorf("%s line %d: zone offset %d without a time", id, f.StartLine, f.TimeOffsetMinutes)
			}
		}
	}
	return timed, untimed
}

// marksOf are the times_computed marks of a signature's entry file and of
// its summary in meta.json.
func marksOf(t *testing.T, dir, id string) [2]any {
	t.Helper()
	name, _ := entryName(id)
	var entry, meta map[string]any
	readJSONFile(t, filepath.Join(dir, name), &entry)
	readJSONFile(t, filepath.Join(dir, metaName), &meta)
	return [2]any{entry["times_computed"], meta["signatures"].(map[string]any)[id].(map[string]any)["times_computed"]}
}

// requireMarks fails unless both marks of every id are want.
func requireMarks(t *testing.T, dir string, want bool, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if got := marksOf(t, dir, id); got != [2]any{want, want} {
			t.Errorf("%s: times_computed %v in the entry and meta.json, want %v", id, got, want)
		}
	}
}

// A scan without times answers no time and records its entries as without
// times, in the entry file and in meta.json of format 3; the findings are
// otherwise those of a scan with times.
func TestScan_WithoutTimesRecordsItsEntriesWithoutTimes(t *testing.T) {
	cat, text := loadCatalogue(t, allDefs...), sampleLog()
	file := classify(t, writeLog(t, t.TempDir(), "app.log", text))
	opts := withChoice(testOptions(t), signatures.TimesNotWanted)
	got := mustScan(t, newScheduler(1), file, cat, pick(t, cat, timedIDs...), opts)
	want := coldWith(t, text, cat, signatures.TimesWanted, timedIDs...)
	if timed, _ := timedCount(t, want); timed == 0 {
		t.Fatal("the log gives no time; the case tests nothing")
	}
	if timed, _ := timedCount(t, got); timed != 0 {
		t.Errorf("%d findings have a time", timed)
	}
	for _, r := range want.BySignature {
		for i := range r.Findings {
			r.Findings[i].TimeMS, r.Findings[i].TimeOffsetMinutes = nil, 0
		}
	}
	requireSameFindings(t, got, want)
	dir := cacheDir(opts.Dir, file.Path())
	requireMarks(t, dir, false, timedIDs...)
	var meta map[string]any
	readJSONFile(t, filepath.Join(dir, metaName), &meta)
	if meta["version"] != float64(3) {
		t.Errorf("meta.json has version %v, want 3", meta["version"])
	}
}

// The mark is the last field of an entry file and of each summary, after
// series and scanned_at.
func TestScan_TheMarkOfTimesIsTheLastField(t *testing.T) {
	cat := loadCatalogue(t, allDefs...)
	file := classify(t, writeLog(t, t.TempDir(), "app.log", sampleLog()))
	opts := testOptions(t)
	mustScan(t, newScheduler(1), file, cat, pick(t, cat, "err-line"), opts)
	dir := cacheDir(opts.Dir, file.Path())
	entry, err := os.ReadFile(filepath.Join(dir, "err-line.json")) //nolint:gosec // the test's own cache
	if err != nil || !strings.HasSuffix(string(entry), `,"series":null,"times_computed":true}`) {
		t.Errorf("the entry file ends with %q (%v)", entry[max(0, len(entry)-60):], err)
	}
	meta, err := os.ReadFile(filepath.Join(dir, metaName)) //nolint:gosec // the test's own cache
	if err != nil || !strings.Contains(string(meta), `Z","times_computed":true}}`) {
		t.Errorf("meta.json: %s (%v)", meta, err)
	}
}

// Whatever the cache held, with times or without, a scan answers as a
// cold scan with the request's choice does, and so does a read of what
// that scan left; nothing is scanned a second time.
func TestScan_ColdAndWarmAnswersAreEqualWithAndWithoutTimes(t *testing.T) {
	cat, text := loadCatalogue(t, allDefs...), sampleLog()
	sel := pick(t, cat, timedIDs...)
	for _, first := range bothChoices {
		for _, second := range bothChoices {
			t.Run(fmt.Sprintf("%d-then-%d", first, second), func(t *testing.T) {
				file := classify(t, writeLog(t, t.TempDir(), "app.log", text))
				opts := testOptions(t)
				s, rec := newRecordedScheduler(1)
				mustScan(t, s, file, cat, sel, withChoice(opts, first))
				rec.scanned()
				want := coldWith(t, text, cat, second, timedIDs...)
				// A read before the second scan fills the times itself.
				read, err := s.read(file, cat, sel, withChoice(opts, second))
				if err != nil || len(read.Missing) > 0 {
					t.Fatalf("read: missing %v, error %v", read.Missing, err)
				}
				requireSameFindings(t, read, want)
				got := mustScan(t, s, file, cat, sel, withChoice(opts, second))
				requireSameFindings(t, got, want)
				if scans := rec.scanned(); len(scans) != 0 || got.Cached != len(sel) || read.Cached != len(sel) {
					t.Errorf("scanned %v, cached %d and %d, want every answer from the cache", scans, got.Cached, read.Cached)
				}
				requireMarks(t, cacheDir(opts.Dir, file.Path()), first == signatures.TimesWanted || second == signatures.TimesWanted, timedIDs...)
			})
		}
	}
}

// Without the cache, the choice of times decides the answer alone.
func TestScan_WithoutTheCacheFollowsTheChoiceOfTimes(t *testing.T) {
	cat := loadCatalogue(t, allDefs...)
	file := classify(t, writeLog(t, t.TempDir(), "app.log", sampleLog()))
	for _, times := range bothChoices {
		// line-burst raises the scan to every line either way.
		ans := mustScan(t, newScheduler(1), file, cat, pick(t, cat, "err-line", "line-burst"), ScanOptions{NoCache: true, LogZone: "UTC",
			Times: times, Scan: sigscan.Options{Workers: 2, LookbackBytes: 64 << 10}})
		if timed, _ := timedCount(t, ans); (timed > 0) != (times == signatures.TimesWanted) {
			t.Errorf("choice %d: %d findings with a time", times, timed)
		}
	}
}

// Without times, default leaves out a signature that needs every line's
// time, and the file's state is measured against the whole default set:
// partial. Named, that signature runs; its scan reads every line, so its
// entry keeps its times, but the answer gives none.
func TestScan_DefaultWithoutTimesIsPartial(t *testing.T) {
	cat, text := loadCatalogue(t, allDefs...), sampleLog()
	file := classify(t, writeLog(t, t.TempDir(), "app.log", text))
	s, rec := newRecordedScheduler(1)
	opts := withChoice(testOptions(t), signatures.TimesNotWanted)
	sel, err := cat.Resolve("default", opts.Times)
	if err != nil {
		t.Fatal(err)
	}
	if ans := mustScan(t, s, file, cat, sel, opts); ans.State != StatePartial || ans.BySignature["line-burst"] != nil {
		t.Errorf("default without times: state %s, checked %v, want partial without line-burst", ans.State, ans.Checked)
	}
	rec.scanned()

	named, err := cat.Resolve("err-line,line-burst", opts.Times)
	if err != nil {
		t.Fatal(err)
	}
	ans := mustScan(t, s, file, cat, named, opts)
	if scans := rec.scanned(); !reflect.DeepEqual(scans, [][]string{{"line-burst"}}) {
		t.Errorf("scanned %v, want line-burst alone", scans)
	}
	if timed, _ := timedCount(t, ans); timed != 0 || ans.State != StateFull || ans.BySignature["line-burst"].Series == nil {
		t.Errorf("state %s, %d findings with a time, series %v; want full, none, and the series kept",
			ans.State, timed, ans.BySignature["line-burst"].Series)
	}
	dir := cacheDir(opts.Dir, file.Path())
	requireMarks(t, dir, true, "line-burst")
	requireMarks(t, dir, false, "err-line")
	with := mustScan(t, s, file, cat, pick(t, cat, "line-burst"), withChoice(opts, signatures.TimesWanted))
	if scans := rec.scanned(); len(scans) != 0 {
		t.Errorf("scanned %v for an entry with times", scans)
	}
	requireSameFindings(t, with, coldWith(t, text, cat, signatures.TimesWanted, "line-burst"))
}

// A scan without times raised to every line by a named signature writes
// every entry of that scan with its times.
func TestScan_RaisedToEveryLineWritesEveryEntryWithTimes(t *testing.T) {
	cat, text := loadCatalogue(t, allDefs...), sampleLog()
	ids := []string{"err-line", "py-trace", "line-burst"}
	file := classify(t, writeLog(t, t.TempDir(), "app.log", text))
	s, rec := newRecordedScheduler(1)
	opts := testOptions(t)
	if timed, _ := timedCount(t, mustScan(t, s, file, cat, pick(t, cat, ids...), withChoice(opts, signatures.TimesNotWanted))); timed != 0 {
		t.Errorf("%d findings of the answer have a time", timed)
	}
	requireMarks(t, cacheDir(opts.Dir, file.Path()), true, ids...)
	rec.scanned()
	with := mustScan(t, s, file, cat, pick(t, cat, ids...), opts)
	if scans := rec.scanned(); len(scans) != 0 {
		t.Errorf("scanned %v, want the entries to answer with times", scans)
	}
	requireSameFindings(t, with, coldWith(t, text, cat, signatures.TimesWanted, ids...))
}

// logWithUntimedFinding is the sample log with an unstamped dump at its
// end, longer than the lookback of the test below, with an ERROR inside: a
// finding with no time.
func logWithUntimedFinding() string {
	var b strings.Builder
	b.WriteString(sampleLog())
	for i := range 40 {
		fmt.Fprintf(&b, "    dump line %d of an unstamped stretch of state\n", i)
		if i == 30 {
			b.WriteString("    ERROR deep inside the unstamped dump\n")
		}
	}
	return b.String()
}

// entryFileBytes are the bytes of the entry files of ids, and each summary of
// meta.json without when it was scanned.
func entryFileBytes(t *testing.T, dir string, ids ...string) map[string]string {
	t.Helper()
	var meta struct {
		Signatures map[string]map[string]any `json:"signatures"`
	}
	readJSONFile(t, filepath.Join(dir, metaName), &meta)
	out := map[string]string{}
	for _, id := range ids {
		name, _ := entryName(id)
		data, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // the test's own cache
		if err != nil {
			t.Fatal(err)
		}
		summary := meta.Signatures[id]
		delete(summary, "scanned_at")
		text, err := json.Marshal(summary)
		if err != nil {
			t.Fatal(err)
		}
		out[id] = string(data) + "\n" + string(text)
	}
	return out
}

// An entry written without times and then asked for with them is
// completed from the file, not scanned again, and answers as a cold scan
// with times does. The entry files and summaries written back are, byte
// for byte, those a scan with times writes: for a plain file, a gzip copy
// and a seekable zstd copy, with findings timed by their own line, by an
// earlier one, and not at all. So by a scan and by a read.
func TestScan_AnEntryWithoutTimesIsCompletedToTheOneAScanWithTimesWrites(t *testing.T) {
	cat, text := loadCatalogue(t, allDefs...), []byte(logWithUntimedFinding())
	sel := pick(t, cat, timedIDs...)
	stored := map[string][]byte{
		"plain": text, "gzip": compressedcopy.Encode(t, compressedcopy.Gzip, text),
		"seekable": seekablefile.Encode(t, seekablefile.SplitEvery(text, 4096)),
	}
	type call func(*scheduler, ScanOptions) (*Answer, error)
	for name, data := range stored {
		file := classify(t, writeLog(t, t.TempDir(), "app.log", string(data)))
		calls := map[string]call{
			"scan": func(s *scheduler, opts ScanOptions) (*Answer, error) {
				return s.scan(context.Background(), file, cat, sel, opts)
			},
			"read": func(s *scheduler, opts ScanOptions) (*Answer, error) { return s.read(file, cat, sel, opts) },
		}
		scanned := testOptions(t)
		scanned.Scan.LookbackBytes = 1024
		want := mustScan(t, newScheduler(1), file, cat, sel, scanned)
		if timed, untimed := timedCount(t, want); timed == 0 || untimed == 0 || want.BySignature["py-trace"].Findings[0].TimeMS == nil {
			t.Fatalf("%s: %d findings with a time, %d without; the case tests nothing", name, timed, untimed)
		}
		for how, ask := range calls {
			t.Run(name+"/"+how, func(t *testing.T) {
				completed := scanned
				completed.Dir = t.TempDir()
				s, rec := newRecordedScheduler(1)
				mustScan(t, s, file, cat, sel, withChoice(completed, signatures.TimesNotWanted))
				rec.scanned()
				got, err := ask(s, completed)
				if err != nil {
					t.Fatal(err)
				}
				requireSameFindings(t, got, want)
				if scans, read := rec.scanned(), s.filledBytes.Load(); len(scans) != 0 || read == 0 || got.Cached != len(sel) {
					t.Errorf("scanned %v, read %d bytes for the times, cached %d", scans, read, got.Cached)
				}
				if a, b := entryFileBytes(t, cacheDir(completed.Dir, file.Path()), timedIDs...), entryFileBytes(t, cacheDir(scanned.Dir, file.Path()), timedIDs...); !reflect.DeepEqual(a, b) {
					t.Error("the entries written back differ from those of a scan with times")
				}
				// Completed once: the next request with times reads nothing.
				before := s.filledBytes.Load()
				if got, err = ask(s, completed); err != nil {
					t.Fatal(err)
				}
				requireSameFindings(t, got, want)
				if read := s.filledBytes.Load() - before; read != 0 || len(rec.scanned()) != 0 {
					t.Errorf("a second request read %d bytes for the times", read)
				}
			})
		}
	}
}

// A request that misses one signature and finds another without times
// scans the first, fills the second, and writes both.
func TestScan_FillsAndScansInOneCall(t *testing.T) {
	cat, text := loadCatalogue(t, allDefs...), sampleLog()
	file := classify(t, writeLog(t, t.TempDir(), "app.log", text))
	s, rec := newRecordedScheduler(1)
	opts := testOptions(t)
	mustScan(t, s, file, cat, pick(t, cat, "err-line"), withChoice(opts, signatures.TimesNotWanted))
	rec.scanned()
	got := mustScan(t, s, file, cat, pick(t, cat, "err-line", "py-trace"), opts)
	requireSameFindings(t, got, coldWith(t, text, cat, signatures.TimesWanted, "err-line", "py-trace"))
	if scans := rec.scanned(); !reflect.DeepEqual(scans, [][]string{{"py-trace"}}) || got.Cached != 1 {
		t.Errorf("scanned %v, cached %d, want py-trace scanned and err-line cached", scans, got.Cached)
	}
	requireMarks(t, cacheDir(opts.Dir, file.Path()), true, "err-line", "py-trace")
}

// The call that only fills asks MayWrite before it writes, as a scan
// does: refused, it gives no answer and leaves the entry as it was.
func TestScan_AFillThatMayNotWriteLeavesTheEntry(t *testing.T) {
	cat := loadCatalogue(t, allDefs...)
	file := classify(t, writeLog(t, t.TempDir(), "app.log", sampleLog()))
	s := newScheduler(1)
	opts := testOptions(t)
	sel := pick(t, cat, "err-line")
	mustScan(t, s, file, cat, sel, withChoice(opts, signatures.TimesNotWanted))
	refused := opts
	refused.MayWrite = func() bool { return false }
	if ans, err := s.scan(context.Background(), file, cat, sel, refused); err == nil {
		t.Errorf("answer %+v, want the cancel's error", ans)
	}
	requireMarks(t, cacheDir(opts.Dir, file.Path()), false, "err-line")
}

// An entry whose mark differs from its summary's is not current: the two
// files come from different writes.
func TestRead_AMarkThatDisagreesWithMetaIsAMiss(t *testing.T) {
	cat := loadCatalogue(t, allDefs...)
	file := classify(t, writeLog(t, t.TempDir(), "app.log", sampleLog()))
	s := newScheduler(1)
	opts := testOptions(t)
	sel := pick(t, cat, "err-line", "py-trace")
	mustScan(t, s, file, cat, sel, opts)
	path := filepath.Join(cacheDir(opts.Dir, file.Path()), "err-line.json")
	data, err := os.ReadFile(path) //nolint:gosec // the test's own cache
	if err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(string(data), `"times_computed":true`, `"times_computed":false`, 1)
	if err := os.WriteFile(path, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	ans, err := s.read(file, cat, sel, opts)
	if err != nil || !reflect.DeepEqual(ans.Missing, []string{"err-line"}) {
		t.Errorf("missing %v, error %v, want err-line", ans.Missing, err)
	}
}

// The read cache never gives an entry without times to a request that
// wants them, gives the entry with times once the file has it, and what it
// holds is not changed by a request without times.
func TestRead_TheReadCacheKeepsTheMarkOfTimes(t *testing.T) {
	cat, text := loadCatalogue(t, allDefs...), sampleLog()
	file := classify(t, writeLog(t, t.TempDir(), "app.log", text))
	sel := pick(t, cat, timedIDs...)
	with := testOptions(t)
	without := withChoice(with, signatures.TimesNotWanted)
	wants := map[signatures.Times]*Answer{}
	for _, times := range bothChoices {
		wants[times] = coldWith(t, text, cat, times, timedIDs...)
	}
	read := func(s *scheduler, opts ScanOptions) {
		t.Helper()
		ans, err := s.read(file, cat, sel, opts)
		if err != nil || len(ans.Missing) > 0 {
			t.Fatalf("missing %v, error %v", ans.Missing, err)
		}
		requireSameFindings(t, ans, wants[opts.Times])
	}
	s := newScheduler(1)
	s.setReadCache(8, 64<<20)
	mustScan(t, s, file, cat, sel, without)
	for _, opts := range []ScanOptions{without, with, without, with} {
		read(s, opts)
	}

	// Another process fills the times while this one holds the entries
	// without them: they no longer agree with meta.json, so the read takes
	// the files, with times, and fills nothing.
	here, other := newScheduler(1), newScheduler(1)
	here.setReadCache(8, 64<<20)
	forced := without
	forced.Force = true
	mustScan(t, other, file, cat, sel, forced)
	read(here, without)
	mustScan(t, other, file, cat, sel, with)
	if other.filledBytes.Load() == 0 {
		t.Fatal("the other process filled nothing; the case tests nothing")
	}
	read(here, with)
	if got := here.filledBytes.Load(); got != 0 {
		t.Errorf("read %d bytes for times the cache has", got)
	}
}

// The choice of times is not in an entry's key.
func TestKey_DoesNotDependOnTheChoiceOfTimes(t *testing.T) {
	cat := loadCatalogue(t, allDefs...)
	opts := testOptions(t)
	for _, sig := range cat.Signatures() {
		if a, b := Key(sig, cat, opts), Key(sig, cat, withChoice(opts, signatures.TimesNotWanted)); a != b {
			t.Errorf("%s: key %s with times, %s without", sig.ID, a, b)
		}
	}
}

// A file that changes while the times are read is a miss for a read, and
// keeps the entries as they were.
func TestRead_AFileThatChangesDuringTheFillIsAMiss(t *testing.T) {
	cat := loadCatalogue(t, allDefs...)
	path := writeLog(t, t.TempDir(), "app.log", sampleLog())
	file := classify(t, path)
	sel := pick(t, cat, "err-line")
	opts := testOptions(t)
	s := newScheduler(1)
	mustScan(t, s, file, cat, sel, withChoice(opts, signatures.TimesNotWanted))
	s.afterFill = func() { appendLine(t, path, "2026-10-10 15:00:00.000 ERROR a line more") }
	ans, err := s.read(file, cat, sel, opts)
	if err != nil || !reflect.DeepEqual(ans.Missing, []string{"err-line"}) {
		t.Errorf("missing %v, error %v, want a miss", ans.Missing, err)
	}
	requireMarks(t, cacheDir(opts.Dir, file.Path()), false, "err-line")
}

// A file whose times cannot be read is an error of the read, also when the
// file changed meanwhile: here it is gone before its times are read.
func TestRead_AFillThatFailsIsAnError(t *testing.T) {
	cat := loadCatalogue(t, allDefs...)
	path := writeLog(t, t.TempDir(), "app.log", sampleLog())
	file := classify(t, path)
	sel := pick(t, cat, "err-line")
	opts := testOptions(t)
	s := newScheduler(1)
	mustScan(t, s, file, cat, sel, withChoice(opts, signatures.TimesNotWanted))
	s.beforeFill = func() {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if ans, err := s.read(file, cat, sel, opts); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("answer %+v, error %v, want the error of the missing file", ans, err)
	}
	requireMarks(t, cacheDir(opts.Dir, file.Path()), false, "err-line")
}
