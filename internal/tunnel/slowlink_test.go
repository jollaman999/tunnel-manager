package tunnel

import (
	"io"
	"net"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// slowLinkRate is the bandwidth of the link the tests in this file put between
// a client and its SSH server, a megabyte a second each way. The SSH channel
// window lets a bulk transfer put two megabytes in flight, so a keepalive sent
// behind one waits about two seconds, many times slowLinkTimeout.
const slowLinkRate = 1 << 20

// slowLinkTimeout is the keepalive timeout of these tests.
const slowLinkTimeout = 200 * time.Millisecond

// slowLinkProxy passes TCP between a client and one address at a fixed rate
// each way, the way a slow link does, so a transfer that outpaces it queues in
// the socket buffers on either side. Once dropping it carries nothing either
// way: what it reads is thrown away and both sockets stay open, the way a link
// that went dead in both directions looks from its ends.
type slowLinkProxy struct {
	addr     string
	rate     int64
	dropping atomic.Bool
}

func startSlowLinkProxy(t *testing.T, to string, bytesPerSec int64) *slowLinkProxy {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}

	p := &slowLinkProxy{addr: ln.Addr().String(), rate: bytesPerSec}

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

			go p.carry(up, client)
			go p.carry(client, up)
		}
	}()

	return p
}

// carry copies src to dst no faster than the rate, and throws away what it
// reads once the proxy is dropping. The rate is kept by when each write may
// go out rather than by an average since the start, so a link that was idle
// does not get to send a burst afterwards.
func (p *slowLinkProxy) carry(dst, src net.Conn) {
	buf := make([]byte, 8*1024)
	next := time.Now()

	for {
		n, err := src.Read(buf)
		if n > 0 && !p.dropping.Load() {
			if wait := time.Until(next); wait > 0 {
				time.Sleep(wait)
			}
			if p.dropping.Load() {
				continue
			}
			if _, werr := dst.Write(buf[:n]); werr != nil {
				_ = src.Close()
				return
			}

			now := time.Now()
			if next.Before(now) {
				next = now
			}
			next = next.Add(time.Duration(int64(n) * int64(time.Second) / p.rate))
		}

		if err != nil {
			if !p.dropping.Load() {
				_ = dst.Close()
			}
			return
		}
	}
}

// startSinkService takes every connection and reads it to its end, counting
// what it read.
func startSinkService(t *testing.T) (string, *atomic.Int64) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
	})

	var received atomic.Int64
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			go func() {
				defer func() {
					_ = conn.Close()
				}()
				buf := make([]byte, 32*1024)
				for {
					n, err := conn.Read(buf)
					received.Add(int64(n))
					if err != nil {
						return
					}
				}
			}()
		}
	}()

	return ln.Addr().String(), &received
}

// startSourceService writes to every connection it takes as fast as the
// connection lets it, until stop is closed.
func startSourceService(t *testing.T, stop <-chan struct{}) string {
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

			go func() {
				defer func() {
					_ = conn.Close()
				}()
				buf := make([]byte, 32*1024)
				for {
					select {
					case <-stop:
						return
					default:
					}
					if _, err := conn.Write(buf); err != nil {
						return
					}
				}
			}()
		}
	}()

	return ln.Addr().String()
}

// uploadOver opens a channel to addr on client and writes to it as fast as the
// channel lets it until stop is closed or the channel fails.
func uploadOver(t *testing.T, client *ssh.Client, addr string, stop <-chan struct{}) {
	t.Helper()

	channel, err := client.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("failed to open a channel to %s: %v", addr, err)
	}
	t.Cleanup(func() {
		_ = channel.Close()
	})

	go func() {
		buf := make([]byte, 32*1024)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := channel.Write(buf); err != nil {
				return
			}
		}
	}()
}

// downloadOver opens a channel to addr on client and reads it to its end,
// counting what it read.
func downloadOver(t *testing.T, client *ssh.Client, addr string) *atomic.Int64 {
	t.Helper()

	channel, err := client.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("failed to open a channel to %s: %v", addr, err)
	}
	t.Cleanup(func() {
		_ = channel.Close()
	})

	var received atomic.Int64
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := channel.Read(buf)
			received.Add(int64(n))
			if err != nil {
				return
			}
		}
	}()

	return &received
}

// dialOverSlowLink connects to server through a slowLinkProxy of rate the way
// a tunnel connects, and hands back the client and the proxy.
func dialOverSlowLink(t *testing.T, server string, rate int64) (*ssh.Client, *slowLinkProxy) {
	t.Helper()

	proxy := startSlowLinkProxy(t, server, rate)

	client, _, err := dialSSHClient([]sshHop{{addr: proxy.addr, config: testClientConfig(localTestTimeout)}})
	if err != nil {
		t.Fatalf("failed to connect over the slow link: %v", err)
	}
	t.Cleanup(func() {
		_ = client.Close()
	})

	return client, proxy
}

// keepaliveInBackground runs sendKeepalive on a goroutine and hands back where
// its result arrives.
func keepaliveInBackground(client *ssh.Client, timeout time.Duration) <-chan error {
	result := make(chan error, 1)
	go func() {
		result <- sendKeepalive(client, timeout)
	}()

	return result
}

// TestKeepaliveBehindABulkTransferKeepsTheConnection is a bulk transfer on a
// link slower than it, which holds the keepalive back behind the data queued
// on the way out (an upload) or its reply behind the data queued on the way
// back (a download) for several timeouts. The server is there all along and
// keeps sending, so the connection stays, and the reply that arrives once the
// queue drains is taken as the answer.
func TestKeepaliveBehindABulkTransferKeepsTheConnection(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the queue in front of the slow link is as long as the socket buffers of Linux let it get")
	}

	for _, direction := range []string{"upload", "download"} {
		t.Run(direction, func(t *testing.T) {
			server := startDirectSSHServer(t)
			client, _ := dialOverSlowLink(t, server.addr, slowLinkRate)

			stop := make(chan struct{})
			var moved *atomic.Int64
			if direction == "upload" {
				sink, received := startSinkService(t)
				uploadOver(t, client, sink, stop)
				moved = received
			} else {
				moved = downloadOver(t, client, startSourceService(t, stop))
			}

			// A tenth of a second of the link, by when the channel window
			// is in flight and the queue is as long as it gets.
			waitFor(t, localTestTimeout, "the transfer to be under way", func() bool {
				return moved.Load() >= slowLinkRate/10
			})

			result := keepaliveInBackground(client, slowLinkTimeout)

			select {
			case err := <-result:
				if err != nil {
					t.Fatalf("the keepalive gave up on a server that kept sending (%d bytes so far): %v",
						moved.Load(), err)
				}
				t.Fatal("the keepalive was answered at once, the link held nothing back and the test " +
					"shows nothing")
			case <-time.After(6 * slowLinkTimeout):
			}

			close(stop)

			select {
			case err := <-result:
				if err != nil {
					t.Fatalf("the keepalive failed once the transfer stopped: %v", err)
				}
			case <-time.After(localTestTimeout):
				t.Fatal("no reply to the keepalive arrived after the queue drained")
			}

			if err := sendKeepalive(client, slowLinkTimeout); err != nil {
				t.Fatalf("the connection does not answer on the idle link: %v", err)
			}
		})
	}
}

// TestKeepaliveOnADeadLinkGivesUpInTime is a link that went dead both ways.
// Nothing the server sent before counts, so with the link dead before the
// keepalive is sent it is given up on at the timeout, and with the link dying
// while a transfer keeps the reply waiting, a timeout after the server's last
// bytes, either way well before TCP would notice.
func TestKeepaliveOnADeadLinkGivesUpInTime(t *testing.T) {
	const slack = time.Second

	t.Run("dead before the keepalive", func(t *testing.T) {
		server := startDirectSSHServer(t)
		client, proxy := dialOverSlowLink(t, server.addr, slowLinkRate)

		if err := sendKeepalive(client, slowLinkTimeout); err != nil {
			t.Fatalf("the connection does not answer before the link dies: %v", err)
		}

		proxy.dropping.Store(true)

		startedAt := time.Now()
		result := keepaliveInBackground(client, slowLinkTimeout)

		select {
		case err := <-result:
			elapsed := time.Since(startedAt)
			if err == nil {
				t.Fatal("the keepalive reported a dead link as alive")
			}
			if elapsed < slowLinkTimeout {
				t.Fatalf("the keepalive gave up after %v, before its %v timeout", elapsed, slowLinkTimeout)
			}
			if elapsed > slowLinkTimeout+slack {
				t.Fatalf("the keepalive gave up after %v, want about the %v timeout", elapsed, slowLinkTimeout)
			}
		case <-time.After(localTestTimeout):
			t.Fatal("the keepalive is still waiting on a dead link")
		}
	})

	t.Run("dying under a transfer", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			t.Skip("the queue in front of the slow link is as long as the socket buffers of Linux let it get")
		}

		server := startDirectSSHServer(t)
		client, proxy := dialOverSlowLink(t, server.addr, slowLinkRate)

		sink, received := startSinkService(t)
		stop := make(chan struct{})
		defer close(stop)
		uploadOver(t, client, sink, stop)

		waitFor(t, localTestTimeout, "the transfer to be under way", func() bool {
			return received.Load() >= slowLinkRate/10
		})

		result := keepaliveInBackground(client, slowLinkTimeout)

		select {
		case err := <-result:
			t.Fatalf("the keepalive returned while the link was still alive and busy: %v", err)
		case <-time.After(3 * slowLinkTimeout):
		}

		proxy.dropping.Store(true)
		diedAt := time.Now()

		select {
		case err := <-result:
			elapsed := time.Since(diedAt)
			if err == nil {
				t.Fatal("the keepalive reported a link that died as alive")
			}
			if elapsed > slowLinkTimeout+slack {
				t.Fatalf("the keepalive gave up %v after the link died, want about the %v timeout",
					elapsed, slowLinkTimeout)
			}
		case <-time.After(localTestTimeout):
			t.Fatal("the keepalive is still waiting on a link that died")
		}
	})
}

// startChattyJumpServer is a jump host that opens direct-tcpip channels and,
// on every connection, sends a request of its own each interval the way an
// OpenSSH server with ClientAliveInterval set does. That keeps its connection
// busy whether or not anything comes from beyond it.
func startChattyJumpServer(t *testing.T, interval time.Duration) string {
	t.Helper()

	config, _ := newDirectSSHServerConfig(t)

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
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()

			go serveChattyJump(conn, config, interval)
		}
	}()

	return ln.Addr().String()
}

func serveChattyJump(conn net.Conn, config *ssh.ServerConfig, interval time.Duration) {
	defer func() {
		_ = conn.Close()
	}()

	sshConn, chans, reqs, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	defer func() {
		_ = sshConn.Close()
	}()

	go ssh.DiscardRequests(reqs)

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			if _, _, err := sshConn.SendRequest("keepalive@openssh.com", true, nil); err != nil {
				return
			}
		}
	}()

	for newChan := range chans {
		var target struct {
			DestAddr string
			DestPort uint32
			OrigAddr string
			OrigPort uint32
		}
		if newChan.ChannelType() != "direct-tcpip" || ssh.Unmarshal(newChan.ExtraData(), &target) != nil {
			_ = newChan.Reject(ssh.UnknownChannelType, "not supported")
			continue
		}

		upstream, err := net.DialTimeout("tcp", net.JoinHostPort(target.DestAddr,
			strconv.Itoa(int(target.DestPort))), localTestTimeout)
		if err != nil {
			_ = newChan.Reject(ssh.ConnectionFailed, err.Error())
			continue
		}

		channel, requests, err := newChan.Accept()
		if err != nil {
			_ = upstream.Close()
			continue
		}
		go ssh.DiscardRequests(requests)

		go func() {
			_, _ = io.Copy(channel, upstream)
			_ = channel.Close()
		}()
		go func() {
			_, _ = io.Copy(upstream, channel)
			_ = upstream.Close()
		}()
	}
}

// TestKeepaliveThroughAJumpHostWatchesTheHostAtTheEnd is a route whose link
// past the jump host dies while a transfer to the Host at its end runs. The
// jump host is still there and keeps sending on its own connection, so only
// what arrives from the Host at the end shows whether that Host is there. The
// keepalive gives up on it a timeout after the link died.
func TestKeepaliveThroughAJumpHostWatchesTheHostAtTheEnd(t *testing.T) {
	const slack = time.Second

	jump := startChattyJumpServer(t, slowLinkTimeout/4)
	target := startJumpTestServer(t)
	proxy := startSlowLinkProxy(t, target.addr, slowLinkRate)

	client, _, err := dialSSHClient([]sshHop{
		{hostID: 2, addr: jump, config: testClientConfig(localTestTimeout)},
		{hostID: 1, addr: proxy.addr, config: testClientConfig(localTestTimeout)},
	})
	if err != nil {
		t.Fatalf("failed to connect over the route: %v", err)
	}
	t.Cleanup(func() {
		_ = client.Close()
	})

	sink, received := startSinkService(t)
	stop := make(chan struct{})
	defer close(stop)
	uploadOver(t, client, sink, stop)

	waitFor(t, localTestTimeout, "the transfer to be under way", func() bool {
		return received.Load() >= slowLinkRate/10
	})

	result := keepaliveInBackground(client, slowLinkTimeout)

	select {
	case err := <-result:
		t.Fatalf("the keepalive returned while the link was still alive and busy: %v", err)
	case <-time.After(3 * slowLinkTimeout):
	}

	proxy.dropping.Store(true)
	diedAt := time.Now()

	select {
	case err := <-result:
		elapsed := time.Since(diedAt)
		if err == nil {
			t.Fatal("the keepalive reported a Host whose link died as alive")
		}
		if elapsed > slowLinkTimeout+slack {
			t.Fatalf("the keepalive gave up %v after the link died, want about the %v timeout",
				elapsed, slowLinkTimeout)
		}
	case <-time.After(localTestTimeout):
		t.Fatal("the keepalive is still waiting on a Host whose link died, it took what the " +
			"jump host sends for a sign of the Host")
	}
}

// TestSlowLinkProxyKeepsItsRate pins the proxy the tests above lean on: a
// transfer through it takes about as long as its rate says, so a keepalive
// behind one really waits.
func TestSlowLinkProxyKeepsItsRate(t *testing.T) {
	sink, received := startSinkService(t)
	proxy := startSlowLinkProxy(t, sink, slowLinkRate)

	conn, err := net.Dial("tcp", proxy.addr)
	if err != nil {
		t.Fatalf("failed to dial the proxy: %v", err)
	}
	defer func() {
		_ = conn.Close()
	}()

	const size = slowLinkRate / 2
	startedAt := time.Now()
	if _, err := io.CopyN(conn, zeroReader{}, size); err != nil {
		t.Fatalf("failed to write through the proxy: %v", err)
	}
	waitFor(t, localTestTimeout, "everything written to arrive", func() bool {
		return received.Load() >= size
	})

	if elapsed := time.Since(startedAt); elapsed < 400*time.Millisecond {
		t.Fatalf("half a second of the link went through in %v, the proxy does not hold its rate", elapsed)
	}
}

// zeroReader reads as zeros without end.
type zeroReader struct{}

func (zeroReader) Read(b []byte) (int, error) {
	clear(b)
	return len(b), nil
}
