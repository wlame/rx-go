package linetimes

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wlame/rx-go/internal/filekind"
	"github.com/wlame/rx-go/internal/index"
	"github.com/wlame/rx-go/internal/testutil/compressedcopy"
	"github.com/wlame/rx-go/internal/testutil/counting"
	"github.com/wlame/rx-go/internal/testutil/journalfixture"
	"github.com/wlame/rx-go/internal/testutil/seekablefile"
	"github.com/wlame/rx-go/internal/timestamps"
)

// logText is a log of n lines: most stamped, some without a timestamp, of
// varied lengths, so a lookback of a few hundred bytes reaches a stamped
// line from some lines and not from others.
func logText(n int) string {
	var b strings.Builder
	for i := range n {
		if i%5 == 3 || i%11 == 4 || i%11 == 5 {
			fmt.Fprintf(&b, "    at frame.call%d %s\n", i, strings.Repeat("x", i%97))
			continue
		}
		fmt.Fprintf(&b, "2026-03-02 09:%02d:%02d.%03d INFO worker=%d request handled\n", i/60%60, i%60, i*7%1000, i)
	}
	return b.String()
}

// lineStarts are the offsets of every line of text.
func lineStarts(text []byte) []int64 {
	starts := []int64{0}
	for i, c := range text {
		if c == '\n' && i+1 < len(text) {
			starts = append(starts, int64(i)+1)
		}
	}
	return starts
}

// timeText shows an answer of TimeAt, "-" for none.
func timeText(t LineTime, ok bool) string {
	if !ok {
		return "-"
	}
	return fmt.Sprintf("%d%+d", t.Ms, t.OffsetMinutes)
}

// everyLineTimes is the time of every line by reading every line: its own
// stamp, else the last stamped line's when that one starts at most
// lookback before it.
func everyLineTimes(p *timestamps.Parser, text []byte, lookback int64) []string {
	var last LineTime
	lastAt := int64(-1)
	var out []string
	starts := lineStarts(text)
	for i, s := range starts {
		end := int64(len(text))
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		if stamp, ok := index.LineStamp(p, text[s:end]); ok {
			last, lastAt = LineTime{Ms: stamp.Ms, OffsetMinutes: stamp.OffsetMinutes}, s
		}
		out = append(out, timeText(last, lastAt >= 0 && s-lastAt <= lookback))
	}
	return out
}

// parserOf is the parser of the format detected from text's head.
func parserOf(t *testing.T, text []byte) *timestamps.Parser {
	t.Helper()
	format, ok := timestamps.Detect(text[:min(len(text), timestamps.SampleBytes)])
	if !ok {
		t.Fatal("no timestamp format")
	}
	p, err := timestamps.NewParser(format, time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC).UnixNano())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// readingOf is a scan's reading with the given lookback.
func readingOf(p *timestamps.Parser, lookback int64) Reading {
	return Reading{Parser: p, Lookback: lookback, LineBytes: 65536}
}

// writeFile writes data to name in a new temporary directory.
func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// timesInRounds reads the times of each round of starts in the file at
// path with one walk, the text opened again for each round, and returns
// them with the bytes of the file that read.
func timesInRounds(t *testing.T, path string, reading Reading, rounds ...[]int64) ([]string, int64) {
	t.Helper()
	file, read := counting.OpenCounting(t, path)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	kind := filekind.Of(file, info.Size())
	before := read.Load()
	walk := NewWalk(reading)
	var out []string
	for _, starts := range rounds {
		text, err := Open(file, info.Size(), kind, path)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range starts {
			got, ok, err := walk.TimeAt(text, s)
			if err != nil {
				t.Fatalf("the line at %d: %v", s, err)
			}
			out = append(out, timeText(got, ok))
		}
		if err := text.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return out, read.Load() - before
}

// every returns every step-th element of list.
func every[T any](list []T, step int) []T {
	var out []T
	for i := 0; i < len(list); i += step {
		out = append(out, list[i])
	}
	return out
}

// storedCopies are copies of text in every stored form, by name.
func storedCopies(t *testing.T, text []byte) map[string]string {
	t.Helper()
	copies := map[string]string{"plain": writeFile(t, "app.log", text)}
	for _, frame := range []int{70, 1000} {
		copies[fmt.Sprintf("seekable in %d byte frames", frame)] =
			writeFile(t, "app.log.zst", seekablefile.Encode(t, seekablefile.SplitEvery(text, frame)))
	}
	for _, format := range []string{compressedcopy.Gzip, compressedcopy.Bzip2, compressedcopy.Xz, compressedcopy.Zstd} {
		if data := compressedcopy.Encode(t, format, text); data != nil {
			copies[format] = writeFile(t, "app.log", data)
		}
	}
	return copies
}

// Every stored form gives the time a reading of every line gives, for
// every line asked for and for every seventh, whose walks back read the
// lines between.
func TestWalk_EveryStorageGivesTheTimeOfAFullRead(t *testing.T) {
	// The second text starts with a byte-order mark, and has "\r\n" line
	// ends, blank lines, a line of carriage returns longer than a first
	// read and no final newline.
	marked := "\xEF\xBB\xBF" + strings.ReplaceAll(logText(90), "\n", "\r\n") + "\n\n" + strings.Repeat("\r", 900) + "x\n" +
		strings.Repeat("\r", 700) + "\n" + strings.TrimSuffix(logText(60), "\n")
	for name, text := range map[string][]byte{"log": []byte(logText(1500)), "marked": []byte(marked)} {
		p := parserOf(t, text)
		copies := storedCopies(t, text)
		starts := lineStarts(text)
		for _, lookback := range []int64{0, 60, 300, 1500, 65536} {
			want := everyLineTimes(p, text, lookback)
			if !slices.Contains(want, "-") && lookback < 300 {
				t.Fatalf("%s, lookback %d: every line has a time; the case tests nothing", name, lookback)
			}
			for _, step := range []int{1, 7} {
				for storage, path := range copies {
					got, _ := timesInRounds(t, path, readingOf(p, lookback), every(starts, step))
					if !slices.Equal(got, every(want, step)) {
						t.Errorf("%s, %s, lookback %d, every %d lines: other times than a full read", name, storage, lookback, step)
					}
				}
			}
		}
	}
}

// A journal's rendered text gives the times of the same text in a plain
// file.
func TestWalk_AJournalGivesTheTimesOfItsText(t *testing.T) {
	text := journalfixture.SetText(t, "many")
	p := parserOf(t, text)
	starts := every(lineStarts(text), 5)
	want := every(everyLineTimes(p, text, 4096), 5)
	got, _ := timesInRounds(t, journalfixture.Journal(t, "many-zstd-compact"), readingOf(p, 4096), starts)
	if !slices.Equal(got, want) {
		t.Error("the journal gives other times than its text")
	}
}

// A line without a timestamp takes the one before it only when that line
// starts at most the lookback before: exactly at the bound it counts. So
// when every line is asked for, and when the line is asked for alone and
// the walk reads back to the stamped one itself.
func TestWalk_TheLookbackBound(t *testing.T) {
	text := []byte("2026-03-02 09:00:01 ERROR failed\n    at one\n    at two\n2026-03-02 09:00:07.250 INFO next\n")
	p := parserOf(t, text)
	path := writeFile(t, "app.log", text)
	starts := lineStarts(text)
	for lookback, want := range map[int64]bool{starts[2]: true, starts[2] - 1: false} {
		got, _ := timesInRounds(t, path, readingOf(p, lookback), starts)
		if got[0] == "-" || got[1] != got[0] || (got[2] == got[0]) != want {
			t.Errorf("lookback %d: times %v", lookback, got)
		}
		if alone, _ := timesInRounds(t, path, readingOf(p, lookback), starts[2:3]); (alone[0] == got[0]) != want {
			t.Errorf("lookback %d, the line asked for alone: time %s", lookback, alone[0])
		}
		// The same lines after others, so the stamped line does not start
		// at the text's first byte.
		shifted := append([]byte("2026-03-02 08:59:00 INFO before\n"), text...)
		at := lineStarts(shifted)[3]
		alone, _ := timesInRounds(t, writeFile(t, "app.log", shifted), readingOf(p, lookback), []int64{at})
		if (alone[0] == got[0]) != want {
			t.Errorf("lookback %d, the line asked for alone after other lines: time %s", lookback, alone[0])
		}
	}
}

// The same start asked again gives the same time; an earlier one is
// refused, since its bytes may be gone.
func TestWalk_AnEarlierStartIsRefused(t *testing.T) {
	text := []byte(logText(50))
	starts := lineStarts(text)
	src, err := Open(bytes.NewReader(text), int64(len(text)), filekind.Kind{}, "app.log")
	if err != nil {
		t.Fatal(err)
	}
	walk := NewWalk(readingOf(parserOf(t, text), 4096))
	first, ok, err := walk.TimeAt(src, starts[4])
	if err != nil || !ok {
		t.Fatalf("time %v, %v", ok, err)
	}
	if again, ok, err := walk.TimeAt(src, starts[4]); err != nil || !ok || again != first {
		t.Errorf("asked again: %v, %v, %v, want %v", again, ok, err, first)
	}
	if _, _, err := walk.TimeAt(src, starts[2]); !errors.Is(err, ErrBackward) {
		t.Errorf("an earlier line: error %v, want ErrBackward", err)
	}
}

// A walk kept while its text is opened again between rounds gives the
// times of one round; a seekable file still reads only the frames around
// the lines asked for.
func TestWalk_ATextOpenedAgainForEachRound(t *testing.T) {
	text := []byte(logText(6000))
	p := parserOf(t, text)
	asked := every(lineStarts(text), 250)
	want := every(everyLineTimes(p, text, 700), 250)
	data := seekablefile.Encode(t, seekablefile.SplitEvery(text, 1000))
	for name, path := range map[string]string{"plain": writeFile(t, "app.log", text), "seekable": writeFile(t, "app.log.zst", data)} {
		got, read := timesInRounds(t, path, readingOf(p, 700), slices.Collect(slices.Chunk(asked, 3))...)
		if !slices.Equal(got, want) {
			t.Errorf("%s: other times than in one round", name)
		}
		if read > int64(len(data))/2 && name == "seekable" {
			t.Errorf("read %d bytes of a file of %d", read, len(data))
		}
	}
}

// A few lines of a large plain file read a few blocks each, never the
// file: the line's first bytes, and back from it at most the lookback in
// blocks of 4 KiB.
func TestWalk_APlainFileIsReadOnlyAroundTheLines(t *testing.T) {
	text := []byte(logText(100_000))
	p := parserOf(t, text)
	asked := every(lineStarts(text), 4000)
	got, read := timesInRounds(t, writeFile(t, "app.log", text), readingOf(p, 2048), asked)
	if !slices.Equal(got, every(everyLineTimes(p, text, 2048), 4000)) {
		t.Error("other times than a full read")
	}
	if budget := int64(len(asked)) * (firstLineRead + 2048 + 1); read > budget {
		t.Errorf("read %d bytes for %d lines, want at most %d", read, len(asked), budget)
	}
}

// Lines deep in a long unstamped stretch read the stretch once: a walk
// back stops where the one before it began.
func TestWalk_ALongUnstampedStretchIsReadOnce(t *testing.T) {
	head := logText(40)
	text := []byte(head + strings.Repeat("    a line of a long dump without a stamp\n", 20_000))
	p := parserOf(t, []byte(head))
	asked := every(lineStarts(text)[41:], 100)
	got, read := timesInRounds(t, writeFile(t, "app.log", text), readingOf(p, 1<<30), asked)
	if slices.Contains(got, "-") {
		t.Error("a line has no time within a lookback longer than the file")
	}
	if budget := int64(len(text)) + int64(len(asked))*firstLineRead; read > budget {
		t.Errorf("read %d bytes of a text of %d, want at most %d", read, len(text), budget)
	}
}

// A compressed stream is decoded once, up to the last line asked for.
func TestWalk_AStreamIsDecodedOnceUpToTheLastLine(t *testing.T) {
	text := []byte(logText(40_000))
	p := parserOf(t, text)
	data := compressedcopy.Encode(t, compressedcopy.Gzip, text)
	starts := lineStarts(text)
	got, read := timesInRounds(t, writeFile(t, "app.log.gz", data), readingOf(p, 1024), []int64{starts[10], starts[200], starts[2000]})
	want := everyLineTimes(p, text, 1024)
	if !slices.Equal(got, []string{want[10], want[200], want[2000]}) {
		t.Errorf("times %v", got)
	}
	if read > int64(len(data))/2 {
		t.Errorf("read %d of %d compressed bytes for lines in the first twentieth", read, len(data))
	}
}

// failingReaderAt fails every read past a position.
type failingReaderAt struct {
	text []byte
	from int64
}

var errBroken = errors.New("the disk is broken")

func (f failingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off >= f.from {
		return 0, errBroken
	}
	return bytes.NewReader(f.text).ReadAt(p, off)
}

// A read that fails is the answer's error, and a text that ends before
// the line asked for is ErrTextEnded: never a time from other bytes.
func TestWalk_ErrorsOfTheRead(t *testing.T) {
	text := []byte(logText(200))
	p, size := parserOf(t, text), int64(len(text))
	for name, tc := range map[string]struct {
		src  failingReaderAt
		want error
	}{
		"a failed read":  {failingReaderAt{text: text, from: 0}, errBroken},
		"a shorter file": {failingReaderAt{text: text[:200], from: size}, ErrTextEnded},
	} {
		src, err := Open(tc.src, size, filekind.Kind{}, "app.log")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := NewWalk(readingOf(p, 4096)).TimeAt(src, lineStarts(text)[100]); !errors.Is(err, tc.want) {
			t.Errorf("%s: error %v, want %v", name, err, tc.want)
		}
	}
}
