package compression

import (
	"bufio"
	"compress/gzip"
	"io"

	"github.com/wlame/rx-go/internal/compression/bzip2"
)

// TrailingNoter is a decoder that notes where the bytes after its last
// gzip member or bzip2 stream start, when they do not start another one.
//
// GNU gzip and bzip2 decode the members of such a file and ignore what
// follows them with a warning ("trailing garbage ignored"); such bytes
// are common (zero padding after a crash on a preallocated file, a line
// appended to a compressed log). rx reads the file the same way: its
// gzip and bzip2 decoders end the text there, and TrailingAt says where
// the ignored bytes start, so the opener of the file's text can warn
// about them (filetext.OpenNamed).
type TrailingNoter interface {
	// TrailingAt returns where the ignored bytes start in the
	// compressed bytes, once the decoder has stopped there; ok is false
	// before that, and for a file whose last member or stream ends it.
	TrailingAt() (offset int64, ok bool)
}

// gzipMagic is what a gzip member starts with (RFC 1952: ID1, ID2).
var gzipMagic = [2]byte{0x1f, 0x8b}

// gzipMembers reads the members of a gzip file one after another as one
// text, as compress/gzip's multistream mode does, except after a member:
// the bytes that follow are read as another member only when they start
// with the gzip magic. Other bytes end the text and are noted
// (TrailingAt); compress/gzip would read them as a member's header and
// fail ("gzip: invalid header", or unexpected EOF for fewer than ten
// bytes). A member that starts with the magic and is damaged or cut
// short is still an error, with compress/gzip's words.
type gzipMembers struct {
	// src buffers the compressed bytes for the gzip reader. A
	// *bufio.Reader is an io.ByteReader, so compress/gzip and
	// compress/flate read it directly, byte by byte where they need to,
	// and never read past a member's trailer on their own: after a
	// member, src is positioned at the byte that follows it.
	src *bufio.Reader
	// counted counts the bytes src took from the file (xz.go), so the position
	// of the next unread byte is counted.n - src.Buffered().
	counted *countingReader
	// z decodes one member at a time (multistream off).
	z *gzip.Reader
	// trailingAt and hasTrailing note where the ignored bytes start.
	trailingAt  int64
	hasTrailing bool
	// done is set once the text has ended; Read then returns io.EOF.
	done bool
}

// newGzipMembers reads the first member's header at once, as
// gzip.NewReader does, and returns its error unwrapped.
func newGzipMembers(r io.Reader) (*gzipMembers, error) {
	counted := &countingReader{r: r}
	src := bufio.NewReader(counted)
	z, err := gzip.NewReader(src)
	if err != nil {
		return nil, err
	}
	z.Multistream(false)
	return &gzipMembers{src: src, counted: counted, z: z}, nil
}

// Read returns the text of the members. When a member ends (its
// trailer checked by compress/gzip, which then returns io.EOF in
// single-member mode), the bytes after it decide what comes next: none
// end the text, the gzip magic starts the next member, anything else is
// noted as trailing bytes and ends the text.
func (g *gzipMembers) Read(p []byte) (int, error) {
	if g.done {
		return 0, io.EOF
	}
	n, err := g.z.Read(p)
	if err != io.EOF {
		return n, err
	}
	if n > 0 {
		// The member's last bytes: hand them out now and look past the
		// member on the next Read (compress/gzip gives io.EOF again),
		// so a reader that stops at the end of the text never reads the
		// bytes after it.
		return n, nil
	}
	follows, err := g.memberFollows()
	if err != nil {
		return n, err
	}
	if !follows {
		g.done = true
		return n, io.EOF
	}
	// Reset reads the next member's header, with the errors the
	// multistream mode gives for it, and turns multistream back on.
	if err := g.z.Reset(g.src); err != nil {
		return n, err
	}
	g.z.Multistream(false)
	return n, nil
}

// memberFollows reports whether the bytes after a member start another
// one: the file does not end here and the next two bytes are the gzip
// magic. Other bytes are trailing bytes: where they start is noted.
func (g *gzipMembers) memberFollows() (bool, error) {
	head, err := g.src.Peek(len(gzipMagic))
	if err != nil && err != io.EOF {
		return false, err
	}
	if len(head) == 0 {
		return false, nil
	}
	if len(head) == len(gzipMagic) && head[0] == gzipMagic[0] && head[1] == gzipMagic[1] {
		return true, nil
	}
	g.trailingAt = int64(g.counted.n) - int64(g.src.Buffered()) //nolint:gosec // a file size fits in int64
	g.hasTrailing = true
	return false, nil
}

// TrailingAt implements TrailingNoter.
func (g *gzipMembers) TrailingAt() (int64, bool) { return g.trailingAt, g.hasTrailing }

// Close releases the gzip reader.
func (g *gzipMembers) Close() error { return g.z.Close() }

// bzip2ReadCloser gives the bzip2 reader, which holds nothing to
// release, the Close of an io.ReadCloser.
type bzip2ReadCloser struct{ *bzip2.Reader }

// Close does nothing.
func (bzip2ReadCloser) Close() error { return nil }

// TrailingAt returns where the bytes after the last gzip member or
// bzip2 stream of the text rc start, when rc is a decoder NewReader
// returned for one of those formats and it has stopped there; ok is
// false otherwise.
func TrailingAt(rc io.Reader) (offset int64, ok bool) {
	c, isChain := rc.(*chainCloser)
	if !isChain {
		return 0, false
	}
	noter, isNoter := c.wrapped.(TrailingNoter)
	if !isNoter {
		return 0, false
	}
	return noter.TrailingAt()
}
