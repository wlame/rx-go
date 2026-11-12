// Copyright 2011 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package bzip2

import (
	"bufio"
	"io"
)

// bitReader wraps an io.Reader and provides the ability to read values,
// bit-by-bit, from it. Its Read* methods don't return the usual error
// because the error handling was verbose. Instead, any error is kept and can
// be checked afterwards.
type bitReader struct {
	r    *bufio.Reader
	n    uint64
	bits uint
	err  error
	// src counts the bytes r has taken from the source, so position can
	// say how many of them the decoder consumed.
	src *countingReader
}

// newBitReader returns a new bitReader reading from r through a
// bufio.Reader over a byte counter. (Go's own reads an io.ByteReader
// directly; this copy always buffers, so it can peek at the bytes after
// a stream and say where they start.)
func newBitReader(r io.Reader) bitReader {
	src := &countingReader{r: r}
	return bitReader{r: bufio.NewReader(src), src: src}
}

// position is how many bytes of the source the decoder consumed: the
// bytes taken from it less the ones still buffered. At a byte boundary
// (br.bits == 0) it is where the next unread byte starts.
func (br *bitReader) position() int64 {
	return br.src.n - int64(br.r.Buffered())
}

// peek returns the next n bytes without consuming them, or fewer with
// the error that stopped the read (io.EOF at the end of the source).
func (br *bitReader) peek(n int) ([]byte, error) {
	return br.r.Peek(n)
}

// countingReader counts the bytes read through it.
type countingReader struct {
	r io.Reader
	n int64
}

// Read reads from the wrapped reader and counts what it gave.
func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// ReadBits64 reads the given number of bits and returns them in the
// least-significant part of a uint64. In the event of an error, it returns 0
// and the error can be obtained by calling bitReader.Err().
func (br *bitReader) ReadBits64(bits uint) (n uint64) {
	for bits > br.bits {
		b, err := br.r.ReadByte()
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		if err != nil {
			br.err = err
			return 0
		}
		br.n <<= 8
		br.n |= uint64(b)
		br.bits += 8
	}

	// br.n looks like this (assuming that br.bits = 14 and bits = 6):
	// Bit: 111111
	//      5432109876543210
	//
	//         (6 bits, the desired output)
	//        |-----|
	//        V     V
	//      0101101101001110
	//        ^            ^
	//        |------------|
	//           br.bits (num valid bits)
	//
	// The next line right shifts the desired bits into the
	// least-significant places and masks off anything above.
	n = (br.n >> (br.bits - bits)) & ((1 << bits) - 1)
	br.bits -= bits
	return
}

func (br *bitReader) ReadBits(bits uint) (n int) {
	n64 := br.ReadBits64(bits)
	return int(n64)
}

func (br *bitReader) ReadBit() bool {
	n := br.ReadBits(1)
	return n != 0
}

func (br *bitReader) Err() error {
	return br.err
}
