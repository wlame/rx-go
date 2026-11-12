package main

// A gzip or bzip2 file with bytes after its last member or stream (a
// line appended, zero padding): every command reads the text of the
// members, answers as for the same file without the bytes, and logs one
// compressed_trailing_data_ignored warning for the file.

import (
	"bytes"
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	trailingText  = "LINE 1 a\nLINE 2 ERROR\nLINE 3 c\n"
	trailingBytes = "garbage\n"
	// trailingTextBzip2 is trailingText as one bzip2 stream, made once
	// with `bzip2 -9 -c` (Go has no bzip2 writer).
	trailingTextBzip2 = "425a68393141592653595f095911000009df0000104000380002259000280020003100d0015fa9036a66a36d132916459459e715dc7c5dc914e142417c256444"
)

// trailingCase writes t.log.gz and t.log.bz2 (the text, then the
// trailing bytes) and clean.log.gz (the text alone) into a new directory
// and returns it with where each file's members end.
func trailingCase(t *testing.T) (dir string, gzEnd, bzEnd int) {
	t.Helper()
	dir = t.TempDir()
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	if _, err := w.Write([]byte(trailingText)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	bz, err := hex.DecodeString(trailingTextBzip2)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		"t.log.gz":     append(bytes.Clone(gz.Bytes()), trailingBytes...),
		"t.log.bz2":    append(bytes.Clone(bz), trailingBytes...),
		"clean.log.gz": gz.Bytes(),
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, gz.Len(), len(bz)
}

// logDate is the date and time the default logger writes before a record.
var logDate = regexp.MustCompile(`^\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2} `)

// undatedLines is stderr's lines without the logger's date prefix.
func undatedLines(stderr string) []string {
	var lines []string
	for _, line := range strings.Split(strings.TrimRight(stderr, "\n"), "\n") {
		if line != "" {
			lines = append(lines, logDate.ReplaceAllString(line, ""))
		}
	}
	return lines
}

func TestTrailingData_EveryCommandReadsTheMembersAndWarnsOnce(t *testing.T) {
	dir, gzEnd, bzEnd := trailingCase(t)
	for _, c := range []struct {
		name, format string
		end          int
	}{{"t.log.gz", "gzip", gzEnd}, {"t.log.bz2", "bz2", bzEnd}} {
		want := []string{fmt.Sprintf(
			"WARN compressed_trailing_data_ignored path=%s format=%s offset=%d bytes=%d",
			c.name, c.format, c.end, len(trailingBytes))}

		code, stdout, stderr := runRxIn(t, dir, nil, "samples", c.name, "--lines=-1")
		if code != 0 || !strings.Contains(stdout, "LINE 3 c") {
			t.Errorf("%s samples: exit %d, stdout %q, stderr %q", c.name, code, stdout, stderr)
		}
		if got := undatedLines(stderr); !equalLines(got, want) {
			t.Errorf("%s samples: stderr %q, want %q", c.name, got, want)
		}

		code, stdout, stderr = runRxIn(t, dir, nil, "trace", "-e", "ERROR", c.name, "--json")
		var trace struct {
			Matches      []json.RawMessage `json:"matches"`
			SkippedFiles []string          `json:"skipped_files"`
		}
		if err := json.Unmarshal([]byte(stdout), &trace); err != nil || code != 0 {
			t.Fatalf("%s trace: exit %d, %v: %s", c.name, code, err, stderr)
		}
		if len(trace.Matches) != 1 || len(trace.SkippedFiles) != 0 {
			t.Errorf("%s trace: %d matches, skipped %q; want 1 match and none skipped", c.name,
				len(trace.Matches), trace.SkippedFiles)
		}
		if got := undatedLines(stderr); !equalLines(got, want) {
			t.Errorf("%s trace: stderr %q, want %q", c.name, got, want)
		}

		code, stdout, stderr = runRxIn(t, dir, nil, "index", "--threshold=0", c.name, "--json")
		if code != 0 || !strings.Contains(stdout, `"line_count": 3`) {
			t.Errorf("%s index: exit %d, stdout %s, stderr %q", c.name, code, stdout, stderr)
		}
		if got := undatedLines(stderr); !equalLines(got, want) {
			t.Errorf("%s index: stderr %q, want %q", c.name, got, want)
		}
	}
	code, _, stderr := runRxIn(t, dir, nil, "samples", "clean.log.gz", "--lines=-1")
	if code != 0 || stderr != "" {
		t.Errorf("clean.log.gz: exit %d, stderr %q; want 0 and nothing", code, stderr)
	}
}

// After rx index, a samples lookup answers as it did cold; the index
// says where the text ends, so the lookup reads no further and logs
// nothing.
func TestTrailingData_AnIndexedLookupAnswersTheSameAndLogsNothing(t *testing.T) {
	dir, _, _ := trailingCase(t)
	for _, name := range []string{"t.log.gz", "t.log.bz2"} {
		cache := []string{"RX_CACHE_DIR=" + t.TempDir()}
		args := []string{"samples", name, "--lines=2,-1", "--context=0", "--json"}
		_, cold, _ := runRxIn(t, dir, cache, args...)
		if code, _, stderr := runRxIn(t, dir, cache, "index", "--threshold=0", name); code != 0 {
			t.Fatalf("%s index: exit %d: %s", name, code, stderr)
		}
		code, warm, stderr := runRxIn(t, dir, cache, args...)
		if code != 0 || stderr != "" {
			t.Errorf("%s indexed samples: exit %d, stderr %q; want 0 and nothing", name, code, stderr)
		}
		var before, after struct {
			Samples json.RawMessage `json:"samples"`
		}
		if json.Unmarshal([]byte(cold), &before) != nil || json.Unmarshal([]byte(warm), &after) != nil ||
			!bytes.Equal(before.Samples, after.Samples) || len(before.Samples) == 0 {
			t.Errorf("%s: samples cold %s, indexed %s", name, before.Samples, after.Samples)
		}
	}
}

// equalLines reports whether two lists of lines are equal.
func equalLines(a, b []string) bool {
	return strings.Join(a, "\n") == strings.Join(b, "\n") && len(a) == len(b)
}
