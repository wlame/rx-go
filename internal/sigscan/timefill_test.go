package sigscan

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/wlame/rx-go/internal/testutil/compressedcopy"
	"github.com/wlame/rx-go/internal/testutil/journalfixture"
	"github.com/wlame/rx-go/internal/testutil/seekablefile"
	"github.com/wlame/rx-go/internal/timestamps"
	"github.com/wlame/rx-go/internal/trace"
)

// startsOf are the offsets of the first lines of res's findings, each
// once, in order.
func startsOf(res *Result) []int64 {
	var out []int64
	for _, f := range allFindings(res) {
		out = append(out, f.StartOffset)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// requireFilled fails unless filling the times of want's findings from
// file gives each finding's time and zone offset as want has them.
func requireFilled(t *testing.T, want *Result, file trace.SearchFile, opts Options) {
	t.Helper()
	filled, err := FillTimes(context.Background(), file, startsOf(want), opts)
	if err != nil {
		t.Fatal(err)
	}
	for id, r := range want.BySignature {
		for _, f := range r.Findings {
			got, ok := filled.Times[f.StartOffset]
			if ok != (f.TimeMS != nil) || (ok && got.Ms != *f.TimeMS) || got.OffsetMinutes != f.TimeOffsetMinutes {
				t.Fatalf("%s at line %d: filled %+v (%v), the scan gave %d%+d", id, f.StartLine, got, ok, derefTime(f.TimeMS), f.TimeOffsetMinutes)
			}
		}
	}
}

// Read later from the file by the offsets of their first lines, the times
// of findings equal, with their zone offsets, those a scan that reads
// every line gave: for a plain file, every compressed stream and seekable
// files whose frames cut lines; for findings whose first line is stamped,
// whose time comes from an earlier line, and that have none.
func TestFillTimes_EqualsAScanOnEveryStorage(t *testing.T) {
	sigs := loadSigs(t, timedCatalogue, timedIDs...)
	for seed := uint64(1); seed <= 2; seed++ {
		text := []byte(timedLog(seed, 120))
		if seed == 2 {
			text = append([]byte("\xEF\xBB\xBF"), text...)
		}
		files := map[string]trace.SearchFile{"plain": writeFile(t, "app.log", text)}
		for _, frame := range []int{7, 50, 300} {
			files[fmt.Sprintf("seekable-%d", frame)] = writeFile(t, "app.log.zst", seekablefile.Encode(t, seekablefile.SplitEvery(text, frame)))
		}
		for _, format := range []string{compressedcopy.Gzip, compressedcopy.Bzip2, compressedcopy.Xz, compressedcopy.Zstd} {
			if data := compressedcopy.Encode(t, format, text); data != nil {
				files[format] = writeFile(t, "app.log", data)
			}
		}
		for _, lookback := range []int{0, 256, 1500} {
			opts := Options{LookbackBytes: lookback, TimeMode: TimesEveryLine}
			want := scanVariant(t, variant{name: "reference", tune: defaultTuning(), workers: 1}, text, sigs, opts)
			for name, file := range files {
				t.Run(fmt.Sprintf("seed-%d/lookback-%d/%s", seed, lookback, name), func(t *testing.T) {
					requireFilled(t, want, file, opts)
				})
			}
		}
	}
}

// The line view cuts a line before the parser sees it; a fill cuts it the
// same way, so a timestamp past a short view is not read.
func TestFillTimes_ReadsTheScansLineView(t *testing.T) {
	sigs := loadSigs(t, timedCatalogue, "err")
	text := stampedLog(40, 4)
	for _, lineBytes := range []int{10, 23, 24, 40, 0} {
		opts := Options{LookbackBytes: 1 << 10, LineBytes: lineBytes, TimeMode: TimesEveryLine}
		file := writeFile(t, "app.log", []byte(text))
		// The view is too short for the ERROR of a line, so the findings'
		// offsets come from a scan of whole lines.
		whole := scanOne(t, text, sigs, Options{LookbackBytes: 1 << 10})
		filled, err := FillTimes(context.Background(), file, startsOf(whole), opts)
		if err != nil {
			t.Fatal(err)
		}
		// 2026-03-02T10:00:00.000Z is 24 bytes; cut to 10 it is a date
		// alone, and cut to 23 a time without its zone.
		every := loadSigs(t, sigFile(regexSig("any", `^2026`)), "any")
		want := map[int64]string{}
		for _, f := range scanOne(t, text, every, opts).BySignature["any"].Findings {
			want[f.StartOffset] = fmt.Sprintf("%d%+d", derefTime(f.TimeMS), f.TimeOffsetMinutes)
		}
		for _, s := range startsOf(whole) {
			got := fmt.Sprintf("%d%+d", -1, 0)
			if tm, ok := filled.Times[s]; ok {
				got = fmt.Sprintf("%d%+d", tm.Ms, tm.OffsetMinutes)
			}
			if got != want[s] {
				t.Errorf("a view of %d bytes, the line at %d: filled %s, the scan gives %s", lineBytes, s, got, want[s])
			}
		}
	}
}

// The findings of a systemd journal get the times of a scan of it.
func TestFillTimes_EqualsAScanOfAJournal(t *testing.T) {
	sigs := loadSigs(t, sigFile(regexSig("line", `[02468]$`)), "line")
	for _, set := range []string{"basic", "many", "stamps"} {
		file := classify(t, journalfixture.Journal(t, set+"-zstd-compact"))
		for _, lookback := range []int{0, 1 << 20} {
			opts := Options{Workers: 1, LookbackBytes: lookback, TimeMode: TimesEveryLine}
			want, err := Scan(context.Background(), file, sigs, opts)
			if err != nil {
				t.Fatal(err)
			}
			requireFilled(t, want, file, opts)
		}
	}
}

// A file without a timestamp format gives no time, and no start asked
// for reads nothing.
func TestFillTimes_NothingToFill(t *testing.T) {
	file := writeFile(t, "notes.txt", []byte(strings.Repeat("an ERROR code=1 in a note\n", 50)))
	filled, err := FillTimes(context.Background(), file, []int64{0, 26}, Options{LookbackBytes: 1 << 10})
	if err != nil || len(filled.Times) != 0 {
		t.Errorf("no format: times %v, error %v", filled, err)
	}
	filled, err = FillTimes(context.Background(), file, nil, Options{LookbackBytes: 1 << 10})
	if err != nil || len(filled.Times) != 0 || filled.BytesRead != 0 {
		t.Errorf("no start: %+v, error %v, want no byte read", filled, err)
	}
}

// On a plain file a fill reads the head of the text for its format, and
// then only around each finding: the first line's first bytes and, when
// that line has no timestamp, at most the lookback before it.
func TestFillTimes_ReadsOnlyAroundTheFindings(t *testing.T) {
	const lookback = 1024
	var b strings.Builder
	var starts []int64
	for i := range 100_000 {
		if i > 2_000 && i%1_500 == 0 {
			starts = append(starts, int64(b.Len()))
		}
		if i > 0 && i%3_000 == 0 {
			b.WriteString("    continuation without a stamp of its own\n")
			continue
		}
		fmt.Fprintf(&b, "2026-03-02T10:%02d:%02d.000Z INFO line %d served\n", i/60%60, i%60, i)
	}
	filled, err := FillTimes(context.Background(), writeFile(t, "big.log", []byte(b.String())), starts, Options{LookbackBytes: lookback})
	if err != nil {
		t.Fatal(err)
	}
	if len(filled.Times) != len(starts) {
		t.Errorf("%d of %d findings have a time", len(filled.Times), len(starts))
	}
	budget := int64(min(timestamps.SampleBytes, b.Len())) + int64(len(starts))*(512+lookback+1)
	if filled.BytesRead > budget || filled.BytesRead > int64(b.Len())/2 {
		t.Errorf("read %d bytes of %d, want at most %d", filled.BytesRead, b.Len(), budget)
	}
}

// A canceled fill gives the context's error; a file that is gone an error
// that names it.
func TestFillTimes_Errors(t *testing.T) {
	file := writeFile(t, "app.log", compressedcopy.Encode(t, compressedcopy.Gzip, []byte(stampedLog(2_000, 10))))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := FillTimes(ctx, file, []int64{0}, Options{}); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: error %v", err)
	}
	if err := os.Remove(file.Path()); err != nil {
		t.Fatal(err)
	}
	if _, err := FillTimes(context.Background(), file, []int64{0}, Options{}); err == nil || !strings.Contains(err.Error(), file.Path()) {
		t.Errorf("a file that is gone: error %v, want one that names it", err)
	}
}
