package logchain

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/wlame/rx-go/internal/compression"
	"github.com/wlame/rx-go/internal/samples"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// errDecodeTooLarge is a decoder's refusal of a frame whose window is
// above the limit, as the decoders word it.
var errDecodeTooLarge = fmt.Errorf("%w: window too large", compression.ErrTooLargeToDecode)

// requireTooLargePart fails unless err is a refusal for size that names
// the part name.
func requireTooLargePart(t *testing.T, err error, name string) {
	t.Helper()
	if !errors.Is(err, compression.ErrTooLargeToDecode) {
		t.Fatalf("error %v, want a refusal for size", err)
	}
	if got := RefusedPart(err); got != name {
		t.Errorf("the refusal names part %q, want %q (error %v)", got, name, err)
	}
	// The error's own text (rx logs samples prints it, exit 1) names the
	// part before the decoder's words.
	if want := name + ": " + errDecodeTooLarge.Error(); err.Error() != want {
		t.Errorf("error text %q, want %q", err.Error(), want)
	}
}

// A part whose read is refused for size is named in the refusal.
func TestSamples_APartTooLargeToDecodeIsNamedInTheRefusal(t *testing.T) {
	c := windowChain(t, true)
	d := describe(t, c.dir, c.name, Options{Scan: true})
	reader := func(ctx context.Context, part Part, req samples.Request) (*rxtypes.SamplesResponse, error) {
		if part.Name == "app.log.3" {
			return nil, errDecodeTooLarge
		}
		return samples.Resolve(ctx, req)
	}

	_, err := Samples(context.Background(), d, SamplesRequest{Lines: lines(t, "296-305"), IndexLoader: samples.StoredIndex}, reader)

	requireTooLargePart(t, err, "app.log.3")
}

// An earlier part whose last byte cannot be read for size is the part
// named, though the refusal comes out of the read of the part after it.
func TestSamples_AnEarlierPartTooLargeToDecodeAtItsEndIsNamedInTheRefusal(t *testing.T) {
	t.Setenv("RX_TIMESTAMP_LOOKBACK_KB", "1")
	// The earlier part's last line, 100 bytes from its start to the
	// part's end; the active file's second line starts 924 bytes into
	// it, at exactly the read back's distance, so its timestamp depends
	// on the earlier part's last byte.
	first := append(timedLines(chainBase, time.Second, 1, 3, "app.log.1"), stamped(chainBase.Add(5*time.Second), 100, "last", true)...)
	active := append(traceback(1, 924, "near"), traceback(1, 50, "edge")...)
	active = append(active, timedLines(chainBase.Add(time.Minute), time.Second, 7, 2, "app.log")...)
	c := buildChain(t, "app.log", []chainFile{{name: "app.log.1", text: first}, {name: "app.log", text: active}})
	d := describe(t, c.dir, c.name, Options{Scan: true})
	ends := partEndsWithLineBreak
	t.Cleanup(func() { partEndsWithLineBreak = ends })
	partEndsWithLineBreak = func(context.Context, samples.Request, int64, int64) (bool, error) {
		return false, errDecodeTooLarge
	}

	_, err := Samples(context.Background(), d, SamplesRequest{Lines: lines(t, "5-6"), IndexLoader: samples.StoredIndex}, resolveReader)

	requireTooLargePart(t, err, "app.log.1")
}

// A refusal that names no part keeps no part name.
func TestRefusedPart_AnErrorThatNamesNoPart(t *testing.T) {
	if got := RefusedPart(errDecodeTooLarge); got != "" {
		t.Errorf("RefusedPart = %q, want none", got)
	}
}
