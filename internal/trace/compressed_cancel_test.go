package trace

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/wlame/rx-go/internal/compression"
)

// cancelWhenCompressedSearchStarts makes the next compressed search call
// cancel as soon as ripgrep has started on its stream, and restores the
// hook when the test ends.
func cancelWhenCompressedSearchStarts(t *testing.T, cancel context.CancelFunc) {
	t.Helper()
	t.Cleanup(func() { compressedSearchStarted = nil })
	compressedSearchStarted = cancel
}

// matchingLines is n lines that all match the pattern "error".
func matchingLines(n int) []byte {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "LINE %d error here\n", i)
	}
	return []byte(b.String())
}

// A cancel while a compressed file, read as one stream, is searched ends
// the search wherever it lands: the matches read before it are no
// answer, also when the file is the last one of the plan.
func TestRun_ACancelWhileTheLastFileIsReadAsAStreamEndsTheSearch(t *testing.T) {
	requireRipgrep(t)
	t.Setenv("RX_CACHE_DIR", t.TempDir())
	p := writeGzipFile(t, matchingLines(200_000))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelWhenCompressedSearchStarts(t, cancel)

	resp, err := New().RunWithOptions(ctx, []string{p}, []string{"error"}, Options{})

	if !errors.Is(err, context.Canceled) {
		matches := -1
		if resp != nil {
			matches = len(resp.Matches)
		}
		t.Fatalf("error %v with %d matches, want the search ended as canceled", err, matches)
	}
}

// The compressed search itself returns the cancel like every other read,
// rather than the matches it read before it.
func TestProcessCompressed_ReturnsTheCancel(t *testing.T) {
	requireRipgrep(t)
	p := writeGzipFile(t, matchingLines(200_000))
	src := pinForTest(t, p)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelWhenCompressedSearchStarts(t, cancel)

	_, _, _, err := ProcessCompressed(ctx, src, compression.FormatGzip,
		map[string]string{"p1": "error"}, []string{"p1"}, nil, 0, 0, nil)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v, want context canceled", err)
	}
}
