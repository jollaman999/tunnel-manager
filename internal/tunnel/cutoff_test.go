package tunnel

import (
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/models"
)

// cutTestStart is how much of a stream a test reads before it takes the SSH
// connection away, which is enough to know the stream runs end to end.
const cutTestStart = 1 << 20

// cutTestStreamSize is how much a stream that ends on its own carries. It is
// larger than the socket buffers and the channel window on the way, so a
// stream that was cut short cannot have been buffered into looking whole.
const cutTestStreamSize = 8 << 20

// endGapLimit is how long after its last bytes a stream may reach its end at
// the client. It is a quarter of the round trip of the links the tests below
// put in the way, so an end that waited for anything to cross the link and
// come back is well past it.
const endGapLimit = 50 * time.Millisecond

// patternByte is the byte at offset off of every stream startStreamService
// sends, which is how the client tells a stream that arrived whole from one
// that arrived with as many bytes in the wrong place.
func patternByte(off int64) byte {
	return byte(off % 251)
}

// startStreamService answers every connection with size bytes and ends the
// stream, or with bytes until the connection fails when size is negative. The
// end goes out as a half-close, and what the client sends is read until it
// ends, so a client that is still sending when the stream ends is not reset
// by a close with its bytes unread.
func startStreamService(t *testing.T, size int64) (string, int) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
	})

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			go func(conn net.Conn) {
				defer func() {
					_ = conn.Close()
				}()

				_ = conn.SetDeadline(time.Now().Add(localTestTimeout))

				chunk := make([]byte, 64<<10)
				for sent := int64(0); size < 0 || sent < size; {
					piece := chunk
					if size >= 0 && size-sent < int64(len(piece)) {
						piece = piece[:size-sent]
					}
					for i := range piece {
						piece[i] = patternByte(sent + int64(i))
					}
					if _, err := conn.Write(piece); err != nil {
						return
					}
					sent += int64(len(piece))
				}

				_ = conn.(*net.TCPConn).CloseWrite()
				_, _ = io.Copy(io.Discard, conn)
			}(conn)
		}
	}()

	return "127.0.0.1", ln.Addr().(*net.TCPAddr).Port
}

// sinkEnd is how one connection to a startReportingSink ended: how much was
// read from it, and the error that ended it, nil for an orderly end.
type sinkEnd struct {
	read int64
	err  error
}

// startReportingSink reads every connection to its end and reports how it
// ended on ended. started is closed once a connection has read cutTestStart.
func startReportingSink(t *testing.T) (string, int, <-chan struct{}, <-chan sinkEnd) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
	})

	started := make(chan struct{})
	var once sync.Once
	ended := make(chan sinkEnd, 4)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			go func(conn net.Conn) {
				defer func() {
					_ = conn.Close()
				}()

				_ = conn.SetDeadline(time.Now().Add(localTestTimeout))

				var read int64
				buf := make([]byte, 64<<10)
				for {
					n, err := conn.Read(buf)
					read += int64(n)
					if read >= cutTestStart {
						once.Do(func() { close(started) })
					}
					if errors.Is(err, io.EOF) {
						ended <- sinkEnd{read: read}
						return
					}
					if err != nil {
						ended <- sinkEnd{read: read, err: err}
						return
					}
				}
			}(conn)
		}
	}()

	return "127.0.0.1", ln.Addr().(*net.TCPAddr).Port, started, ended
}

// streamRead is what readStream saw of a stream of startStreamService.
type streamRead struct {
	read   int64
	intact bool
	// endGap is how long after the last bytes the end of the stream came.
	endGap time.Duration
	err    error
}

// readStream reads conn to its end, checking every byte against patternByte.
func readStream(conn net.Conn) streamRead {
	got := streamRead{intact: true}

	var last time.Time
	buf := make([]byte, 64<<10)
	for {
		n, err := conn.Read(buf)
		if n > 0 {
			last = time.Now()
			for i, b := range buf[:n] {
				if b != patternByte(got.read+int64(i)) {
					got.intact = false
				}
			}
			got.read += int64(n)
		}
		if errors.Is(err, io.EOF) {
			got.endGap = time.Since(last)
			return got
		}
		if err != nil {
			got.err = err
			return got
		}
	}
}

// assertReset fails the test unless a stream ended with a reset.
func assertReset(t *testing.T, what string, read int64, err error) {
	t.Helper()

	if err == nil {
		t.Fatalf("%s ended in order after %d bytes, want a reset", what, read)
	}
	if !errors.Is(err, acceptResetErrno) {
		t.Fatalf("%s ended with %v after %d bytes, want a reset (%v)", what, err, read, acceptResetErrno)
	}
}

// cutRoutes are the two ways Host 1 of a jumpFixture is reached in the tests
// below: on its own, and through Host 2.
var cutRoutes = []struct {
	name string
	jump bool
}{
	{name: "direct", jump: false},
	{name: "through a jump host", jump: true},
}

// newCutFixture is a jumpFixture whose Host 1 is reached through Host 2 when
// jump is set and on its own when it is not, and the server whose drop takes
// the SSH connection to Host 1 away: the Host itself, or the Host passed
// through, which takes the connection to the Host at the end down with it.
func newCutFixture(t *testing.T, jump bool, edit func(target, jump *models.Host)) (*jumpFixture, *jumpTestServer) {
	t.Helper()

	f := newJumpFixture(t, edit)
	if !jump {
		f.route(t)

		return f, f.target
	}

	return f, f.jump
}

// dialLocalForward gives Host 1 of f a local forward to ip:port, waits for it
// to connect and returns a connection to its local port.
func dialLocalForward(t *testing.T, f *jumpFixture, ip string, port int) net.Conn {
	t.Helper()

	localPort := freeDualStackPort(t)
	f.addLocalForward(t, localPort, ip, port)

	result := f.reconcile(t)
	if result.Started != 1 || result.Failed != 0 {
		t.Fatalf("the first pass reported %+v, want one started", result)
	}

	state := waitLocalStatus(t, f.m, LocalForwardKey{HostID: 1, Number: 1}, "the local forward to connect", isConnected)

	conn, err := net.DialTimeout("tcp", openedLoopback(t, state.OpenReach, localPort), localTestTimeout)
	if err != nil {
		t.Fatalf("failed to connect to the local port: %v", err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
	})

	_ = conn.SetDeadline(time.Now().Add(localTestTimeout))

	return conn
}

// TestALocalForwardResetsAStreamTheSSHConnectionDroppedUnder is a download
// through a local forward whose SSH connection goes away mid-transfer. The
// channel reads as ended then, as it does when the target ends the stream, and
// the client is to be told the stream broke rather than that it ended.
func TestALocalForwardResetsAStreamTheSSHConnectionDroppedUnder(t *testing.T) {
	for _, route := range cutRoutes {
		t.Run(route.name, func(t *testing.T) {
			ip, port := startStreamService(t, -1)
			f, drop := newCutFixture(t, route.jump, nil)
			conn := dialLocalForward(t, f, ip, port)

			_, err := io.ReadFull(conn, make([]byte, cutTestStart))
			if err != nil {
				t.Fatalf("the stream did not start: %v", err)
			}

			drop.drop()

			got := readStream(conn)
			assertReset(t, "the stream through the local forward", got.read, got.err)
		})
	}
}

// TestASocksProxyResetsAStreamTheSSHConnectionDroppedUnder is the test above
// for a connection the SOCKS5 proxy carries.
func TestASocksProxyResetsAStreamTheSSHConnectionDroppedUnder(t *testing.T) {
	for _, route := range cutRoutes {
		t.Run(route.name, func(t *testing.T) {
			ip, port := startStreamService(t, -1)
			socksPort := freeDualStackPort(t)

			f, drop := newCutFixture(t, route.jump, func(target, _ *models.Host) {
				target.SocksEnabled = true
				target.SocksPort = socksPort
				target.SocksBindScope = models.BindScopeLoopback
			})

			result := f.reconcile(t)
			if result.Started != 1 || result.Failed != 0 {
				t.Fatalf("the first pass reported %+v, want one started", result)
			}

			state := waitSocksConnected(t, f.m, 1)

			conn := dialSocks(t, state, socksPort)
			socksGreet(t, conn)
			addr := netip.MustParseAddr(ip).As4()
			if rep := socksRequest(t, conn, socksCmdConnect, socksAtypIPv4, addr[:], port); rep != socksRepSucceeded {
				t.Fatalf("CONNECT to %s:%d was answered with %d", ip, port, rep)
			}

			_, err := io.ReadFull(conn, make([]byte, cutTestStart))
			if err != nil {
				t.Fatalf("the stream did not start: %v", err)
			}

			drop.drop()

			got := readStream(conn)
			assertReset(t, "the stream through the SOCKS5 proxy", got.read, got.err)
		})
	}
}

// startRemoteTunnel gives Host 1 of f a tunnel to ip:port, waits for it to
// connect and returns a connection to the forwarded port on the Host.
func startRemoteTunnel(t *testing.T, f *jumpFixture, ip string, port int) net.Conn {
	t.Helper()

	f.addTunnel(t, ip, port, freeDualStackPort(t))

	result := f.reconcile(t)
	if result.Started != 1 || result.Failed != 0 {
		t.Fatalf("the first pass reported %+v, want one started", result)
	}

	row := f.waitTunnelRow(t, "the tunnel to connect", func(row models.Tunnel) bool {
		return row.Status == statusConnected
	})

	conn, err := net.DialTimeout("tcp", row.Local, localTestTimeout)
	if err != nil {
		t.Fatalf("failed to connect to the forwarded port %s: %v", row.Local, err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
	})

	_ = conn.SetDeadline(time.Now().Add(localTestTimeout))

	return conn
}

// TestARemoteTunnelResetsAStreamTheSSHConnectionDroppedUnder is an upload
// through a tunnel whose SSH connection goes away mid-transfer. The service on
// this machine is the end that reads the stream here, and it is the one to be
// told the stream broke.
func TestARemoteTunnelResetsAStreamTheSSHConnectionDroppedUnder(t *testing.T) {
	for _, route := range cutRoutes {
		t.Run(route.name, func(t *testing.T) {
			ip, port, started, ended := startReportingSink(t)
			f, drop := newCutFixture(t, route.jump, nil)
			conn := startRemoteTunnel(t, f, ip, port)

			go func() {
				buf := make([]byte, 64<<10)
				for {
					if _, err := conn.Write(buf); err != nil {
						return
					}
				}
			}()

			select {
			case <-started:
			case <-time.After(localTestTimeout):
				t.Fatal("the stream did not reach the service")
			}

			drop.drop()

			select {
			case end := <-ended:
				assertReset(t, "the stream to the service", end.read, end.err)
			case <-time.After(localTestTimeout):
				t.Fatal("the stream to the service did not end")
			}
		})
	}
}

// TestAStreamTheFarEndEndedArrivesWholeAndInOrder is the other side of the
// tests above: a stream its sender ended reaches the other end whole and ends
// in order, through each kind of forward, and the end comes with the last
// bytes rather than after them.
func TestAStreamTheFarEndEndedArrivesWholeAndInOrder(t *testing.T) {
	for _, route := range cutRoutes {
		t.Run("local forward "+route.name, func(t *testing.T) {
			ip, port := startStreamService(t, cutTestStreamSize)
			f, _ := newCutFixture(t, route.jump, nil)
			conn := dialLocalForward(t, f, ip, port)

			got := readStream(conn)
			if got.err != nil {
				t.Fatalf("the stream ended with %v after %d bytes, want an orderly end", got.err, got.read)
			}
			if got.read != cutTestStreamSize || !got.intact {
				t.Fatalf("the client received %d bytes, intact %v, want %d intact",
					got.read, got.intact, cutTestStreamSize)
			}
			if got.endGap > endGapLimit {
				t.Fatalf("the end came %v after the last bytes, want it within %v", got.endGap, endGapLimit)
			}
		})

		t.Run("tunnel "+route.name, func(t *testing.T) {
			ip, port, _, ended := startReportingSink(t)
			f, _ := newCutFixture(t, route.jump, nil)
			conn := startRemoteTunnel(t, f, ip, port)

			_, err := io.CopyN(conn, zeroReader{}, cutTestStreamSize)
			if err != nil {
				t.Fatalf("failed to send the stream: %v", err)
			}
			err = conn.(*net.TCPConn).CloseWrite()
			if err != nil {
				t.Fatalf("failed to end the stream: %v", err)
			}

			select {
			case end := <-ended:
				if end.err != nil || end.read != cutTestStreamSize {
					t.Fatalf("the service read %d bytes and ended with %v, want %d and an orderly end",
						end.read, end.err, cutTestStreamSize)
				}
			case <-time.After(localTestTimeout):
				t.Fatal("the stream to the service did not end")
			}
		})
	}
}

// startDelayProxy passes TCP between a client and to, holding what it carries
// for oneWay in each direction, the way a long link does, at no limit of rate.
func startDelayProxy(t *testing.T, to string, oneWay time.Duration) string {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}

	var mu sync.Mutex
	var conns []net.Conn
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}
	})

	go func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}

			up, err := net.Dial("tcp", to)
			if err != nil {
				_ = client.Close()
				continue
			}

			mu.Lock()
			conns = append(conns, client, up)
			mu.Unlock()

			go carryDelayed(up, client, oneWay)
			go carryDelayed(client, up, oneWay)
		}
	}()

	return ln.Addr().String()
}

// carryDelayed copies src to dst, writing each read oneWay after it was read,
// in the order it was read.
func carryDelayed(dst, src net.Conn, oneWay time.Duration) {
	type piece struct {
		data []byte
		due  time.Time
	}

	pieces := make(chan piece, 4096)
	go func() {
		defer close(pieces)
		for {
			buf := make([]byte, 32<<10)
			n, err := src.Read(buf)
			if n > 0 {
				pieces <- piece{data: buf[:n], due: time.Now().Add(oneWay)}
			}
			if err != nil {
				return
			}
		}
	}()

	for p := range pieces {
		time.Sleep(time.Until(p.due))
		if _, err := dst.Write(p.data); err != nil {
			_ = src.Close()
			return
		}
	}
	_ = dst.Close()
}

// TestTheEndOfAStreamDoesNotWaitOnTheLink holds the end of a stream to the
// moment its last bytes arrive on links where anything that crosses the link
// and comes back takes long: one with a round trip of 200ms, and one an upload
// on the same connection fills, where whatever is sent queues behind it.
func TestTheEndOfAStreamDoesNotWaitOnTheLink(t *testing.T) {
	const size = 256 << 10

	cases := []struct {
		name   string
		via    func(t *testing.T, to string) string
		upload bool
	}{
		{name: "a round trip of 200ms", via: func(t *testing.T, to string) string {
			return startDelayProxy(t, to, 100*time.Millisecond)
		}},
		{name: "a link an upload fills", via: func(t *testing.T, to string) string {
			return startSlowLinkProxy(t, to, 1<<20).addr
		}, upload: true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ip, port := startStreamService(t, size)
			f, _ := newCutFixture(t, false, func(target, _ *models.Host) {
				proxy := c.via(t, net.JoinHostPort(target.Address, strconv.Itoa(target.Port)))
				target.Address, target.Port = splitTestAddr(t, proxy)
			})
			conn := dialLocalForward(t, f, ip, port)

			if c.upload {
				go func() {
					buf := make([]byte, 64<<10)
					for {
						if _, err := conn.Write(buf); err != nil {
							return
						}
					}
				}()
			}

			got := readStream(conn)
			if got.err != nil || got.read != size || !got.intact {
				t.Fatalf("the stream ended with %v after %d bytes, intact %v, want %d intact and an orderly end",
					got.err, got.read, got.intact, size)
			}
			t.Logf("the end came %v after the last bytes", got.endGap)
			if got.endGap > endGapLimit {
				t.Fatalf("the end came %v after the last bytes, want it within %v", got.endGap, endGapLimit)
			}
		})
	}
}
