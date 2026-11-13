package main

// RX_ZSTD_CHECK_BLOCKS changes nothing in rx-go, whose zstd decoder
// always checks each block: every value, a word outside the boolean
// grammar included, gives the same answer and writes no record.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestZstdCheckBlocks_EveryValueGivesTheSameAnswerAndNoRecord(t *testing.T) {
	var text strings.Builder
	for n := 1; n <= 2000; n++ {
		fmt.Fprintf(&text, "LINE %d invented text ERROR %d\n", n, n%7)
	}
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	whole := enc.EncodeAll([]byte(text.String()), nil)
	_ = enc.Close()
	dir := t.TempDir()
	files := map[string][]byte{"whole.log.zst": whole, "cut.log.zst": whole[:len(whole)*2/3]}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name := range files {
		args := []string{"trace", "-e", "ERROR 3", name, "--json"}
		_, want, wantErr := runRxIn(t, dir, nil, args...)
		if name == "cut.log.zst" && !strings.Contains(want, "not searched in full") {
			t.Fatalf("the cut file is not reported as damaged: %s", want)
		}
		for _, value := range []string{"true", "false", "maybe"} {
			_, got, gotErr := runRxIn(t, dir, []string{"RX_ZSTD_CHECK_BLOCKS=" + value}, args...)
			if withoutVolatile(got) != withoutVolatile(want) {
				t.Errorf("%s with %s: the answer differs", name, value)
			}
			if strings.Contains(gotErr, "invalid_setting") || undatedLinesWithout(gotErr) != undatedLinesWithout(wantErr) {
				t.Errorf("%s with %s: stderr %q, want %q", name, value, gotErr, wantErr)
			}
		}
	}
}

// withoutVolatile is a trace answer without the lines that change from
// run to run (request id, time).
func withoutVolatile(answer string) string {
	var kept []string
	for _, line := range strings.Split(answer, "\n") {
		if strings.Contains(line, `"request_id"`) || strings.Contains(line, `"time"`) {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// undatedLinesWithout is stderr's lines without their date, as one text.
func undatedLinesWithout(stderr string) string { return strings.Join(undatedLines(stderr), "\n") }
