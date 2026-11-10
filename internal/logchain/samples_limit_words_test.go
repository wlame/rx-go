package logchain

import (
	"context"
	"fmt"
	"testing"

	"github.com/wlame/rx-go/internal/samples"
)

// A later part read past what is left of a limit is refused in the
// answer's terms: what the answer held before the part plus the part's
// own count at the refusal, against the configured limit. The part was
// read with the remainder as its limit, so its own words would name a
// count of a line or two against a limit of one or two.
func TestSamples_ALaterPartPastTheLimitNamesTheAnswersCount(t *testing.T) {
	c := windowChain(t, true)
	d := describe(t, c.dir, c.name, Options{Scan: true})
	refusal := func(req SamplesRequest) string {
		t.Helper()
		req.IndexLoader = samples.StoredIndex
		_, err := Samples(context.Background(), d, req, resolveReader)
		if err == nil {
			t.Fatalf("%+v: answered, want a refusal", req)
		}
		return err.Error()
	}

	// 296-305 holds 5 lines of app.log.4.gz, 2 of app.log.3 and 3 of
	// app.log.1.gz. With 6 allowed, app.log.3 is read with 1 line left
	// and refuses its second line, the answer's seventh.
	want := "too many lines for one samples answer: the answer reached 7 lines, more than the 6 allowed"
	if got := refusal(SamplesRequest{Lines: lines(t, "296-305"), MaxLines: 6}); got != want {
		t.Errorf("limit 6: %q, want %q", got, want)
	}
	// With 5 allowed the answer is full after app.log.4.gz; app.log.3 is
	// still read with 1 line (a read is always limited) and refuses its
	// second: the answer passed its limit at line 6, which is what it
	// names.
	want = "too many lines for one samples answer: the answer reached 6 lines, more than the 5 allowed"
	if got := refusal(SamplesRequest{Lines: lines(t, "296-305"), MaxLines: 5}); got != want {
		t.Errorf("limit 5: %q, want %q", got, want)
	}

	// Bytes are counted a line at a time, so the refusal names the
	// answer's bytes at the first line that passes the limit.
	limit := 6 * int64(len(globalLine(c, 296)))
	var sum, reached int64
	for g := int64(296); g <= 305; g++ {
		if sum += int64(len(globalLine(c, g))); sum > limit {
			reached = sum
			break
		}
	}
	want = fmt.Sprintf("too many bytes for one samples answer: the answer reached %d bytes of line text, "+
		"more than the %d allowed", reached, limit)
	if got := refusal(SamplesRequest{Lines: lines(t, "296-305"), MaxBytes: limit}); got != want {
		t.Errorf("byte limit %d: %q, want %q", limit, got, want)
	}
}
