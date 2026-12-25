//go:build !windows

package main

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/logid"
)

// signedInServe starts the program on an installation of its own with an
// account in it and signs in. It answers the program, the database file, the
// client that holds the session, the address and the key of the session.
func signedInServe(t *testing.T) (*serveRun, string, *http.Client, string, string) {
	t.Helper()

	port := freeLoopbackPort(t)

	databaseFile := newInstallationWith(t, map[string]interface{}{
		"api_port":          port,
		"api_https_enabled": false,
	}, "")
	storeAccount(t, databaseFile)

	run := startServe(t, databaseFile)

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("failed to make a cookie jar: %v", err)
	}

	client := &http.Client{Jar: jar, Timeout: 60 * time.Second}
	base := fmt.Sprintf("127.0.0.1:%d", port)

	return run, databaseFile, client, base, signIn(t, run, client, "http://"+base)
}

// waitUntil asks met every tenth of a second for up to 30 seconds and reports
// whether it was.
func waitUntil(met func() bool) bool {
	for try := 0; try < 300; try++ {
		if met() {
			return true
		}

		time.Sleep(100 * time.Millisecond)
	}

	return false
}

// TestAStopDuringTheShutdownOfARestartEndsTheProcess is systemctl stop, or a
// docker stop, a moment after Restart was pressed. The select in serve has
// woken up to the restart by then, so the signal is one nothing reads until
// the shutdown is over. Running this program again then would keep the process
// whoever sent the signal waits for the end of.
//
// A request whose body never arrives whole is what holds the shutdown open, so
// that the signal lands inside it.
func TestAStopDuringTheShutdownOfARestartEndsTheProcess(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String(), func(t *testing.T) {
			run, databaseFile, client, base, csrf := signedInServe(t)
			logFile := filepath.Join(filepath.Dir(databaseFile), "logs", "tunnel-manager.log")

			logged := func(id logid.ID) bool {
				written, _ := os.ReadFile(logFile)

				return bytes.Contains(written, []byte(`"log_id":"`+string(id)+`"`))
			}

			held, err := net.Dial("tcp", base)
			if err != nil {
				t.Fatalf("failed to connect: %v", err)
			}
			defer held.Close()

			_, err = io.WriteString(held, "POST /api/login HTTP/1.1\r\nHost: "+base+
				"\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{")
			if err != nil {
				t.Fatalf("failed to send the request that holds the shutdown: %v", err)
			}

			status, body, err := postToServe(client, "http://"+base+"/api/restart", csrf, map[string]string{})
			if err != nil || status != http.StatusOK {
				t.Fatalf("the restart answered %d: %s (%v)", status, body, err)
			}

			if !waitUntil(func() bool { return logged(logid.ShutdownRestartAsked) }) {
				t.Fatal("the restart never began to shut the program down")
			}

			err = run.cmd.Process.Signal(sig)
			if err != nil {
				t.Fatalf("failed to send the signal: %v", err)
			}

			_ = held.Close()

			waitForTheEnd(t, run)

			console := run.console.String()

			if logged(logid.RestartRunningAgain) {
				t.Fatalf("the program was run again behind a stop; the console:\n%s", console)
			}

			if !strings.Contains(console, `"log_id":"shutdown.stop_during_restart"`) {
				t.Fatalf("the console does not say the stop took the place of the restart:\n%s", console)
			}

			if code := run.cmd.ProcessState.ExitCode(); code != 0 {
				t.Fatalf("the stopped program ended with %d, want 0; the console:\n%s", code, console)
			}
		})
	}
}

// slowSystemctl puts a systemctl ahead of the one of this machine for the
// programs the test starts. It takes the given number of seconds over every
// call, leaves the file it answers the name of once it has been called, and
// says the service is a process that is none of theirs, so nothing of a service
// registered here is reached.
func slowSystemctl(t *testing.T, seconds int) string {
	t.Helper()

	info, err := os.Stat("/run/systemd/system")
	if err != nil || !info.IsDir() {
		t.Skip("this system was not booted with systemd, so the uninstall asks no systemctl")
	}

	dir := t.TempDir()
	called := filepath.Join(dir, "called")
	script := fmt.Sprintf("#!/bin/sh\n: > '%s'\nsleep %d\necho 1\n", called, seconds)

	err = os.WriteFile(filepath.Join(dir, "systemctl"), []byte(script), 0o700)
	if err != nil {
		t.Fatalf("failed to write the systemctl of the test: %v", err)
	}

	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	return called
}

// TestAStopDuringAnUninstallWaitsForIt is a stop that arrives while the
// uninstall is still at work, for longer than the API server is given to
// drain. Ended there, the process would leave whatever the uninstall had not
// come to yet, and the browser that asked for it without an answer.
func TestAStopDuringAnUninstallWaitsForIt(t *testing.T) {
	called := slowSystemctl(t, int(shutdownTimeout/time.Second)+3)

	run, databaseFile, client, base, csrf := signedInServe(t)

	type answer struct {
		status int
		body   []byte
		err    error
	}

	answered := make(chan answer, 1)

	go func() {
		status, body, err := postToServe(client, "http://"+base+"/api/uninstall", csrf,
			map[string]string{"password": uninstallTestPassword})
		answered <- answer{status: status, body: body, err: err}
	}()

	if !waitUntil(func() bool {
		_, err := os.Stat(called)

		return err == nil
	}) {
		t.Fatal("the uninstall never came to the service")
	}

	err := run.cmd.Process.Signal(syscall.SIGTERM)
	if err != nil {
		t.Fatalf("failed to send the signal: %v", err)
	}

	got := <-answered

	waitForTheEnd(t, run)

	console := run.console.String()

	if got.err != nil || got.status != http.StatusOK {
		t.Fatalf("the uninstall the stop arrived in was answered %d: %s (%v); the console:\n%s",
			got.status, got.body, got.err, console)
	}

	if !strings.Contains(console, `"log_id":"uninstall.not_a_service"`) {
		t.Fatalf("the process ended before the uninstall was through; the console:\n%s", console)
	}

	if strings.Contains(console, `"log_id":"`+string(logid.ApiServerShutdownFailed)+`"`) {
		t.Fatalf("waiting for the uninstall was reported as a failure; the console:\n%s", console)
	}

	if _, err := os.Stat(databaseFile); !os.IsNotExist(err) {
		t.Fatalf("the database is still there after the uninstall: %v", err)
	}
}

// TestAStopIsSeenOnceTheShutdownIsOver holds stopAskedMeanwhile to seeing a
// signal that arrived before it was called, every time: what signal.Stop
// promises is that a signal on its way is in the channel once it returns.
func TestAStopIsSeenOnceTheShutdownIsOver(t *testing.T) {
	never := make(chan struct{})

	// The signal is one nothing else in the test binary uses, and the outer
	// channel keeps it from ending the test once the inner one lets go.
	outer := make(chan os.Signal, 1)
	signal.Notify(outer, syscall.SIGUSR2)

	defer signal.Stop(outer)

	for round := 0; round < 200; round++ {
		signals := make(chan os.Signal, 1)
		signal.Notify(signals, syscall.SIGUSR2)

		if got := stopAskedMeanwhile(signals, never); got != "" {
			t.Fatalf("round %d: a stop nobody asked for was seen: %q", round, got)
		}

		signal.Notify(signals, syscall.SIGUSR2)

		err := syscall.Kill(os.Getpid(), syscall.SIGUSR2)
		if err != nil {
			t.Fatalf("failed to send the signal: %v", err)
		}

		<-outer

		if got := stopAskedMeanwhile(signals, never); got != syscall.SIGUSR2.String() {
			t.Fatalf("round %d: the signal that arrived was answered as %q", round, got)
		}
	}

	stopped := make(chan struct{})
	close(stopped)

	if got := stopAskedMeanwhile(make(chan os.Signal, 1), stopped); got == "" {
		t.Fatal("a stop from the service manager was not seen")
	}
}
