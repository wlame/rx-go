package logchain

import (
	"errors"

	"github.com/wlame/rx-go/internal/compression"
	"github.com/wlame/rx-go/internal/samples"
)

// partError is a per-file error of one part of a chain, named before it
// (`<part>: <error>`): a part that could not be classified, and a part
// whose text needs more than 128 MiB at once to decode
// (compression.ErrTooLargeToDecode), which the routes name in their 400
// (RefusedPart).
type partError struct {
	part string
	err  error
}

// Error names the part before the per-file error.
func (e *partError) Error() string { return e.part + ": " + e.err.Error() }

// Unwrap returns the per-file error, so errors.Is sees through the name.
func (e *partError) Unwrap() error { return e.err }

// RefusedPart returns the name of the part whose read was refused for
// its size (compression.ErrTooLargeToDecode), or "" when err is no such
// refusal or names no part. When reads of several parts are involved
// (the read of a part also reads an earlier part's last byte, or a time
// query the last part's last instant), the part named is the one whose
// own read was refused.
func RefusedPart(err error) string {
	var named *partError
	if !errors.Is(err, compression.ErrTooLargeToDecode) || !errors.As(err, &named) {
		return ""
	}
	return named.part
}

// noteTooLarge returns err, the error of a read of part, as it is; a
// refusal for size is first named by the part. A refusal that already
// names a part keeps that name: the read of part may carry the error of
// an earlier part's read (its last byte, a time query's last instant),
// whose own read was the one refused.
func noteTooLarge(part Part, err error) error {
	if err == nil || !errors.Is(err, compression.ErrTooLargeToDecode) {
		return err
	}
	var named *partError
	if errors.As(err, &named) {
		return err
	}
	return &partError{part: part.Name, err: err}
}

// noteTimeQueryTooLarge is noteTooLarge for the resolution of a chain's
// time queries, which reads its first part with lines and, for a query
// that needs the chain's last instant, its last one: a refusal of the
// last instant's read (samples.LastFileError) names last, any other
// names first.
func noteTimeQueryTooLarge(first, last Part, err error) error {
	var lastFile *samples.LastFileError
	if errors.As(err, &lastFile) {
		return noteTooLarge(last, err)
	}
	return noteTooLarge(first, err)
}
