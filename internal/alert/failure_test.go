package alert

import (
	"bufio"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/settings"
	"go.uber.org/zap"
)

// closedAddress is an address on 127.0.0.1 nothing listens on, which a
// connection to is refused at once.
func closedAddress(t *testing.T) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}

	address := listener.Addr().String()

	err = listener.Close()
	if err != nil {
		t.Fatalf("failed to close the listener: %v", err)
	}

	return address
}

// scriptedSMTP is a mail server that greets, takes EHLO with STARTTLS offered
// and answers STARTTLS with reply, then hangs up.
func scriptedSMTP(t *testing.T, reply string) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		reader := bufio.NewReader(conn)

		_, _ = conn.Write([]byte("220 " + mailName + " ESMTP\r\n"))

		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}

			switch strings.ToUpper(strings.Fields(line)[0]) {
			case "EHLO":
				_, _ = conn.Write([]byte("250-" + mailName + "\r\n250 STARTTLS\r\n"))
			case "STARTTLS":
				_, _ = conn.Write([]byte(reply + "\r\n"))
			default:
				_, _ = conn.Write([]byte("221 bye\r\n"))
				return
			}
		}
	}()

	return listener.Addr().String()
}

// silentServer accepts a connection and says nothing on it.
func silentServer(t *testing.T) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}

			go func() {
				defer conn.Close()

				_, _ = io.Copy(io.Discard, conn)
			}()
		}
	}()

	return listener.Addr().String()
}

// failTo points m at address and gives back what sending through it failed
// with.
func (m *mailTest) failTo(t *testing.T, address string) error {
	t.Helper()

	m.sender.dial = func(ctx context.Context, network string, _ string) (net.Conn, error) {
		var dialer net.Dialer
		return dialer.DialContext(ctx, network, address)
	}

	err := m.sender.Mail(context.Background(), m.config, downEvent())
	if err == nil {
		t.Fatalf("a message sent to %s went through", address)
	}

	return err
}

// TestAFailureIsSortedByWhatWentWrong holds what Webhook and Mail fail with,
// and a few failures built by hand for the cases no fake server here can
// raise, to the kind FailureOf sorts them into. The kind is what a token that
// may not read where the alerts go is told in place of the English, so a
// failure sorted wrong is one told as something it was not.
func TestAFailureIsSortedByWhatWentWrong(t *testing.T) {
	type sorted struct {
		name string
		err  error
		want Failure
	}

	var cases []sorted

	sender := NewSender(zap.NewNop(), nil)

	err := sender.Webhook(context.Background(), "http://"+closedAddress(t)+"/hook", testEventFor())
	cases = append(cases, sorted{"a webhook that refuses", err, Failure{Kind: FailureRefused}})

	refusedPort := closedAddress(t)
	moved := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://"+refusedPort+"/", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(moved.Close)

	err = sender.Webhook(context.Background(), moved.URL, testEventFor())
	cases = append(cases, sorted{"a webhook that redirects to a port that refuses", err, Failure{Kind: FailureRefused}})

	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(failing.Close)

	err = sender.Webhook(context.Background(), failing.URL, testEventFor())
	if err == nil || err.Error() != "the webhook answered 500 Internal Server Error" {
		t.Errorf("a webhook that answers 500 failed with %v, want the status in its English", err)
	}

	cases = append(cases, sorted{"a webhook that answers 500", err, Failure{Kind: FailureStatus, Status: 500}})

	untrusted := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	untrusted.Config.ErrorLog = log.New(io.Discard, "", 0)
	untrusted.StartTLS()
	t.Cleanup(untrusted.Close)

	err = sender.Webhook(context.Background(), untrusted.URL, testEventFor())
	cases = append(cases, sorted{"a webhook with a certificate nothing trusts", err, Failure{Kind: FailureTLS}})

	m := newMailTest(t, false, true, settings.SMTPSecurityStartTLS, settings.SMTPAuthPlain)
	m.sender.roots = x509.NewCertPool()
	cases = append(cases, sorted{"STARTTLS with a certificate nothing trusts",
		m.failTo(t, m.server.listener.Addr().String()), Failure{Kind: FailureTLS}})

	m = newMailTest(t, true, false, settings.SMTPSecurityTLS, settings.SMTPAuthPlain)
	m.sender.roots = x509.NewCertPool()
	cases = append(cases, sorted{"TLS with a certificate nothing trusts",
		m.failTo(t, m.server.listener.Addr().String()), Failure{Kind: FailureTLS}})

	m = newMailTest(t, false, true, settings.SMTPSecurityStartTLS, settings.SMTPAuthPlain)
	cases = append(cases, sorted{"a mail server that refuses", m.failTo(t, closedAddress(t)), Failure{Kind: FailureRefused}})

	m = newMailTest(t, false, true, settings.SMTPSecurityStartTLS, settings.SMTPAuthPlain)
	cases = append(cases, sorted{"a mail server that refuses STARTTLS",
		m.failTo(t, scriptedSMTP(t, "454 4.7.0 TLS not available")), Failure{Kind: FailureReply, Status: 454}})

	m = newMailTest(t, false, true, settings.SMTPSecurityStartTLS, settings.SMTPAuthPlain)
	cases = append(cases, sorted{"a mail server that takes STARTTLS and then speaks no TLS",
		m.failTo(t, scriptedSMTP(t, "220 go ahead")), Failure{Kind: FailureTLS}})

	m = newMailTest(t, false, true, settings.SMTPSecurityStartTLS, settings.SMTPAuthPlain)
	m.sender.mailTimeout = 100 * time.Millisecond
	cases = append(cases, sorted{"a mail server that says nothing", m.failTo(t, silentServer(t)), Failure{Kind: FailureTimedOut}})

	cases = append(cases,
		sorted{"a recipient the mail server refused",
			fmt.Errorf("the mail server refused the recipient ops@example.com: %w",
				&textproto.Error{Code: 550, Msg: "5.1.1 <ops@example.com>: no such user"}),
			Failure{Kind: FailureReply, Status: 550}},
		sorted{"a name that did not resolve",
			&net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "mail.example.com"}},
			Failure{Kind: FailureNameNotResolved}},
		sorted{"a host nothing routes to",
			&url.Error{Op: "Post", URL: "http://192.0.2.1/", Err: &net.OpError{Op: "dial", Net: "tcp",
				Err: os.NewSyscallError("connect", errHostUnreachable)}},
			Failure{Kind: FailureNoRoute}},
		sorted{"a network nothing routes to",
			&net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", errNetworkUnreachable)},
			Failure{Kind: FailureNoRoute}},
		sorted{"a dial that ran out of time",
			&net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", errTimedOut)},
			Failure{Kind: FailureTimedOut}},
		sorted{"a post that ran out of time",
			&url.Error{Op: "Post", URL: "http://192.0.2.1/", Err: context.DeadlineExceeded},
			Failure{Kind: FailureTimedOut}},
		sorted{"too many redirects",
			&url.Error{Op: "Post", URL: "http://192.0.2.1/", Err: errors.New("stopped after 3 redirects")},
			Failure{Kind: FailureOther}},
		sorted{"a password that is not stored", errNoPassword, Failure{Kind: FailureOther}},
		sorted{"nothing", nil, Failure{}},
	)

	for _, tc := range cases {
		got := FailureOf(tc.err)
		if got != tc.want {
			t.Errorf("%s (%v) was sorted as %+v, want %+v", tc.name, tc.err, got, tc.want)
		}
	}
}

// testEventFor is the test alert, which is all a webhook here is posted.
func testEventFor() Event {
	return Event{Event: EventTest, Installation: "tm.example.com"}
}
