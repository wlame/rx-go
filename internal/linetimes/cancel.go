package linetimes

import (
	"context"
	"io"
)

// UntilCanceled reads through to r until ctx is canceled, and then fails
// every read with ctx's error: a long decode of a stream stops at its
// next read. A decoder may wrap that error, so a caller asks ctx itself
// whether it ended.
func UntilCanceled(ctx context.Context, r io.ReaderAt) io.ReaderAt {
	return canceledReaderAt{ctx: ctx, r: r}
}

type canceledReaderAt struct {
	ctx context.Context
	r   io.ReaderAt
}

func (c canceledReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.ReadAt(p, off)
}
