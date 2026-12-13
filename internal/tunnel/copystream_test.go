package tunnel

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"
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

// TestCopyStreamReadsIntoTheLargeBufferOnlyWhileReadsFillIt pins how
// copyStream sizes what it reads into from a src that takes no read deadline,
// which is a channel: reads that come short stay on the small buffer, the
// first read that fills it moves the copy to the large one, the first read
// that comes short of the large one moves it back, and what was read arrives
// whole and in order throughout.
func TestCopyStreamReadsIntoTheLargeBufferOnlyWhileReadsFillIt(t *testing.T) {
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
		chunk(forwardCopyStartSize+5, 'e'),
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
		forwardCopyBufferSize, forwardCopyBufferSize,
		forwardCopyStartSize, forwardCopyBufferSize,
		forwardCopyStartSize,
	}
	if !slices.Equal(src.sizes, wantSizes) {
		t.Fatalf("the reads were into buffers of %v, want %v", src.sizes, wantSizes)
	}
}

// gap stands for a pause of the peer in the chunks of a deadlineReader.
var gap []byte

// deadlineReader is a chunkReader that takes a read deadline, the way a socket
// does. It keeps the deadline every read was made under, and answers a read
// that reaches a gap with the deadline running out, or with an error naming
// the read as one that would have waited for ever where it has no deadline.
type deadlineReader struct {
	chunks    [][]byte
	sizes     []int
	deadlines []bool
	deadline  time.Time
}

var errReadWithoutDeadline = errors.New("read would have waited with no deadline")

func (r *deadlineReader) SetReadDeadline(t time.Time) error {
	r.deadline = t

	return nil
}

func (r *deadlineReader) Read(p []byte) (int, error) {
	r.sizes = append(r.sizes, len(p))
	r.deadlines = append(r.deadlines, !r.deadline.IsZero())
	if len(r.chunks) == 0 {
		return 0, io.EOF
	}

	if r.chunks[0] == nil {
		if r.deadline.IsZero() {
			return 0, errReadWithoutDeadline
		}
		r.chunks = r.chunks[1:]

		return 0, os.ErrDeadlineExceeded
	}

	n := copy(p, r.chunks[0])
	r.chunks[0] = r.chunks[0][n:]
	if len(r.chunks[0]) == 0 {
		r.chunks = r.chunks[1:]
	}

	return n, nil
}

// TestCopyStreamWaitsOnASocketInTheLargeBufferOnlyUnderADeadline is the
// copy of a src that takes a read deadline, which is a socket: a read that
// comes short of the large buffer keeps it, since a socket read comes short
// whenever it catches up with its peer, every read into it is made under a
// deadline, and the read that runs out of its deadline moves the copy back to
// the small buffer with no deadline, which is where it waits for a peer that
// went quiet. Running out of the deadline is not where the copy ends.
func TestCopyStreamWaitsOnASocketInTheLargeBufferOnlyUnderADeadline(t *testing.T) {
	var want []byte
	chunk := func(size int, fill byte) []byte {
		b := bytes.Repeat([]byte{fill}, size)
		want = append(want, b...)

		return b
	}

	src := &deadlineReader{chunks: [][]byte{
		chunk(forwardCopyStartSize, 'a'),
		chunk(1000, 'b'),
		chunk(forwardCopyBufferSize, 'c'),
		gap,
		chunk(forwardCopyStartSize-1, 'd'),
	}}

	var dst bytes.Buffer
	if err := copyStream(&dst, src); err != nil {
		t.Fatalf("a copy that reached the end of src returned %v, want nil", err)
	}
	if !bytes.Equal(dst.Bytes(), want) {
		t.Fatalf("the copy wrote %d bytes that differ from the %d read", dst.Len(), len(want))
	}

	wantSizes := []int{
		forwardCopyStartSize,
		forwardCopyBufferSize, forwardCopyBufferSize, forwardCopyBufferSize,
		forwardCopyStartSize, forwardCopyStartSize,
	}
	wantDeadlines := []bool{false, true, true, true, false, false}
	if !slices.Equal(src.sizes, wantSizes) || !slices.Equal(src.deadlines, wantDeadlines) {
		t.Fatalf("the reads were into buffers of %v under deadlines %v, want %v under %v",
			src.sizes, src.deadlines, wantSizes, wantDeadlines)
	}
}

// TestCountingReaderDoesNotTakeARunOutDeadlineForAFailedRead holds what
// joinConns reads readFailed for to a read that failed: a read that ran out of
// the deadline copyStream set is not one, and the deadline reaches src.
func TestCountingReaderDoesNotTakeARunOutDeadlineForAFailedRead(t *testing.T) {
	var moved atomic.Int64
	src := &deadlineReader{chunks: [][]byte{gap}}
	reader := &countingReader{src: src, moved: &moved}

	if err := reader.SetReadDeadline(time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("setting a deadline on a src that takes one returned %v", err)
	}
	if src.deadline.IsZero() {
		t.Fatal("the deadline did not reach src")
	}
	if _, err := reader.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("the read returned %v, want %v", err, os.ErrDeadlineExceeded)
	}
	if reader.readFailed {
		t.Fatal("a read that ran out of its deadline was kept as a failed read")
	}

	failed := &countingReader{src: errReader{errors.New("broken")}, moved: &moved}
	if _, err := failed.Read(make([]byte, 1)); err == nil || !failed.readFailed {
		t.Fatalf("a read that failed returned %v and readFailed %v, want an error and true", err, failed.readFailed)
	}
	if err := failed.SetReadDeadline(time.Now()); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("setting a deadline on a src that takes none returned %v, want %v", err, errors.ErrUnsupported)
	}
}

// errReader fails every read with err.
type errReader struct {
	err error
}

func (r errReader) Read([]byte) (int, error) {
	return 0, r.err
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

// tcpPair returns the two ends of a TCP connection over the loopback, both
// closed when the test ends.
func tcpPair(t testing.TB, ln net.Listener) (net.Conn, net.Conn) {
	t.Helper()

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			accepted <- nil
			return
		}
		accepted <- conn
	}()

	dialed, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("failed to dial %s: %v", ln.Addr(), err)
	}
	other := <-accepted
	if other == nil {
		_ = dialed.Close()
		t.Fatalf("failed to accept on %s", ln.Addr())
	}
	t.Cleanup(func() {
		_ = dialed.Close()
		_ = other.Close()
	})

	return dialed, other
}

// memoryInUse is what the heap and the stacks hold once what nothing refers to
// is gone. Two collections empty a sync.Pool, whose first collection only
// moves what it holds aside.
func memoryInUse() uint64 {
	runtime.GC()
	runtime.GC()

	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)

	return stats.HeapInuse + stats.StackInuse
}

// TestAConnectionThatWentQuietHoldsNoLargeCopyBuffer joins many connections,
// sends one large answer through each and lets them sit, which is a pool of
// database connections or the connections of a browser behind a SOCKS proxy
// between requests. What they hold then is held for up to forwardIdleTimeout,
// so it has to be what they held before the answer, not a large buffer each.
func TestAConnectionThatWentQuietHoldsNoLargeCopyBuffer(t *testing.T) {
	const (
		joined = 200
		answer = 1 << 20
		// slack is what a connection may hold beyond what it held before
		// its answer: an eighth of the large buffer, which is what one
		// connection in eight keeping it would hold on top.
		slack = forwardCopyBufferSize / 8
	)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
	})

	sent := bytes.Repeat([]byte{'x'}, answer)
	received := make([]byte, answer)

	type ends struct {
		client, server net.Conn
	}
	var all []ends
	var joins sync.WaitGroup
	for range joined {
		client, conn := tcpPair(t, ln)
		channel, server := tcpPair(t, ln)
		all = append(all, ends{client: client, server: server})

		joins.Add(1)
		go func() {
			defer joins.Done()
			joinConns(conn, channel, nil, time.Hour, zap.NewNop())
		}()
	}
	t.Cleanup(func() {
		for _, e := range all {
			_ = e.client.Close()
			_ = e.server.Close()
		}
		joins.Wait()
	})

	// A small exchange first puts every copy in its read and every
	// connection in the shape it has between requests.
	for _, e := range all {
		if _, err := e.client.Write([]byte("ping")); err != nil {
			t.Fatalf("failed to write to a joined connection: %v", err)
		}
		if _, err := io.ReadFull(e.server, received[:4]); err != nil {
			t.Fatalf("failed to read what a joined connection carried: %v", err)
		}
	}
	before := memoryInUse()

	for _, e := range all {
		wrote := make(chan error, 1)
		go func() {
			_, err := e.client.Write(sent)
			wrote <- err
		}()
		if _, err := io.ReadFull(e.server, received); err != nil {
			t.Fatalf("failed to read the answer a joined connection carried: %v", err)
		}
		if err := <-wrote; err != nil {
			t.Fatalf("failed to write the answer to a joined connection: %v", err)
		}
	}

	// A copy reading a socket gives the large buffer back once a read of it
	// has waited forwardCopyLargeWait, and the last write of a copy can
	// return before the copy is back in its read, so the memory is read
	// after that wait and again for a while before it counts.
	time.Sleep(forwardCopyLargeWait)

	var grown int64
	for range 40 {
		grown = (int64(memoryInUse()) - int64(before)) / joined
		if grown < slack {
			t.Logf("a joined connection held %d KiB before its answer and %d KiB more after it",
				int64(before)/joined>>10, grown>>10)

			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("a connection that went quiet after a %d byte answer holds %d KiB more than the %d KiB before it, want under %d KiB more",
		answer, grown>>10, int64(before)/joined>>10, slack>>10)
}

// startBulkSSHServer is an SSH server that answers a channel to port 1 with
// size bytes and then the end of the stream, and reads a channel to any other
// port to its end and then closes it.
func startBulkSSHServer(b *testing.B, size int64) *ssh.Client {
	b.Helper()

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		b.Fatalf("failed to generate host key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		b.Fatalf("failed to create signer: %v", err)
	}
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatalf("failed to listen: %v", err)
	}
	b.Cleanup(func() {
		_ = ln.Close()
	})

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		_, chans, reqs, err := ssh.NewServerConn(conn, config)
		if err != nil {
			_ = conn.Close()
			return
		}
		go ssh.DiscardRequests(reqs)

		for newChan := range chans {
			var target struct {
				Host     string
				Port     uint32
				OrigHost string
				OrigPort uint32
			}
			if err := ssh.Unmarshal(newChan.ExtraData(), &target); err != nil {
				_ = newChan.Reject(ssh.ConnectionFailed, err.Error())
				continue
			}
			channel, chanReqs, err := newChan.Accept()
			if err != nil {
				continue
			}
			go ssh.DiscardRequests(chanReqs)

			go func() {
				defer func() {
					_ = channel.Close()
				}()

				buf := make([]byte, forwardCopyBufferSize)
				if target.Port != 1 {
					for {
						if _, err := channel.Read(buf); err != nil {
							return
						}
					}
				}

				for left := size; left > 0; {
					n := min(left, int64(len(buf)))
					if _, err := channel.Write(buf[:n]); err != nil {
						return
					}
					left -= n
				}
				_ = channel.CloseWrite()
				_, _ = io.Copy(io.Discard, channel)
			}()
		}
	}()

	client, err := ssh.Dial("tcp", ln.Addr().String(), &ssh.ClientConfig{
		User:            "tester",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         3 * time.Second,
	})
	if err != nil {
		b.Fatalf("failed to dial the bulk server: %v", err)
	}
	b.Cleanup(func() {
		_ = client.Close()
	})

	return client
}

// BenchmarkJoinConnsBulkStream carries one large stream through joinConns per
// operation, between a channel of an SSH connection over the loopback and a
// TCP connection over the loopback, in each direction. It is what a bulk
// transfer through a tunnel costs the copy, the SSH connection included.
func BenchmarkJoinConnsBulkStream(b *testing.B) {
	const size = 64 << 20

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatalf("failed to listen: %v", err)
	}
	b.Cleanup(func() {
		_ = ln.Close()
	})

	client := startBulkSSHServer(b, size)

	run := func(b *testing.B, port string, carry func(far net.Conn) error) {
		b.SetBytes(size)
		for b.Loop() {
			channel, err := client.Dial("tcp", net.JoinHostPort("127.0.0.1", port))
			if err != nil {
				b.Fatalf("failed to open a channel: %v", err)
			}
			conn, far := tcpPair(b, ln)

			joined := make(chan struct{})
			go func() {
				defer close(joined)
				joinConns(conn, channel, client, time.Hour, zap.NewNop())
			}()

			if err := carry(far); err != nil {
				b.Fatalf("the stream broke: %v", err)
			}
			<-joined
			_ = far.Close()
		}
	}

	b.Run("download", func(b *testing.B) {
		run(b, "1", func(far net.Conn) error {
			buf := make([]byte, forwardCopyBufferSize)
			var got int64
			for {
				n, err := far.Read(buf)
				got += int64(n)
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					return err
				}
			}
			if got != size {
				return fmt.Errorf("read %d bytes, want %d", got, size)
			}

			return far.(*net.TCPConn).CloseWrite()
		})
	})

	b.Run("upload", func(b *testing.B) {
		run(b, "2", func(far net.Conn) error {
			buf := make([]byte, forwardCopyBufferSize)
			for left := int64(size); left > 0; {
				n := min(left, int64(len(buf)))
				if _, err := far.Write(buf[:n]); err != nil {
					return err
				}
				left -= n
			}
			if err := far.(*net.TCPConn).CloseWrite(); err != nil {
				return err
			}
			_, err := io.Copy(io.Discard, far)

			return err
		})
	})
}
