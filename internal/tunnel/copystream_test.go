package tunnel

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"testing"
)

// chunkReader hands out chunks one read at a time, each cut to the buffer it
// is read into, and keeps the size of every buffer it was handed.
type chunkReader struct {
	chunks [][]byte
	sizes  []int
}

func (r *chunkReader) Read(p []byte) (int, error) {
	r.sizes = append(r.sizes, len(p))
	if len(r.chunks) == 0 {
		return 0, io.EOF
	}

	n := copy(p, r.chunks[0])
	r.chunks[0] = r.chunks[0][n:]
	if len(r.chunks[0]) == 0 {
		r.chunks = r.chunks[1:]
	}

	return n, nil
}

// TestCopyStreamGrowsItsBufferOnceAReadFillsIt pins how copyStream sizes what
// it reads into: reads that come short stay on the small buffer, the first
// read that fills it moves the copy to the large one, and what was read
// arrives whole and in order either way.
func TestCopyStreamGrowsItsBufferOnceAReadFillsIt(t *testing.T) {
	var want []byte
	chunk := func(size int, fill byte) []byte {
		b := bytes.Repeat([]byte{fill}, size)
		want = append(want, b...)

		return b
	}

	src := &chunkReader{chunks: [][]byte{
		chunk(100, 'a'),
		chunk(forwardCopyStartSize-1, 'b'),
		chunk(forwardCopyStartSize, 'c'),
		chunk(forwardCopyBufferSize+10, 'd'),
	}}

	var dst bytes.Buffer
	if err := copyStream(&dst, src); err != nil {
		t.Fatalf("a copy that reached the end of src returned %v, want nil", err)
	}
	if !bytes.Equal(dst.Bytes(), want) {
		t.Fatalf("the copy wrote %d bytes that differ from the %d read", dst.Len(), len(want))
	}

	wantSizes := []int{
		forwardCopyStartSize, forwardCopyStartSize, forwardCopyStartSize,
		forwardCopyBufferSize, forwardCopyBufferSize, forwardCopyBufferSize,
	}
	if !slices.Equal(src.sizes, wantSizes) {
		t.Fatalf("the reads were into buffers of %v, want %v", src.sizes, wantSizes)
	}
}

// shortWriter fails every write with err when err is set, and otherwise takes
// one byte less than it is given.
type shortWriter struct {
	err error
}

func (w shortWriter) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}

	return len(p) - 1, nil
}

// TestCopyStreamReportsAWriteThatFailedOrCameShort is the other end of the
// copy: a write that failed is what the copy returns, and one that took less
// than it was given without saying why is io.ErrShortWrite, as io.Copy has it.
func TestCopyStreamReportsAWriteThatFailedOrCameShort(t *testing.T) {
	failed := errors.New("write failed")

	err := copyStream(shortWriter{err: failed}, &chunkReader{chunks: [][]byte{[]byte("data")}})
	if !errors.Is(err, failed) {
		t.Fatalf("a failed write returned %v, want %v", err, failed)
	}

	err = copyStream(shortWriter{}, &chunkReader{chunks: [][]byte{[]byte("data")}})
	if !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("a short write returned %v, want %v", err, io.ErrShortWrite)
	}
}
