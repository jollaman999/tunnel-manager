package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/jollaman999/tunnel-manager/internal/auth"
	"github.com/jollaman999/tunnel-manager/internal/install"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// uninstallTestPassword opens the account the test below stores.
const uninstallTestPassword = "a password the uninstall is sent with"

// storeAccount puts an account whose setup is done into the database, so that
// the program started on it signs in with uninstallTestPassword.
func storeAccount(t *testing.T, databaseFile string) {
	t.Helper()

	db, err := gorm.Open(sqlite.Open(databaseFile), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil {
		t.Fatalf("failed to open the database: %v", err)
	}

	hash, err := auth.HashPassword(uninstallTestPassword)
	if err == nil {
		err = db.AutoMigrate(&models.User{})
	}
	if err == nil {
		err = db.Create(&models.User{Username: "operator", PasswordHash: hash}).Error
	}

	sqlDB, dbErr := db.DB()
	if dbErr == nil {
		_ = sqlDB.Close()
	}

	if err != nil {
		t.Fatalf("failed to store the account: %v", err)
	}
}

// postToServe sends body to the program and answers the status and the body of
// the answer.
func postToServe(client *http.Client, url string, csrf string, body interface{}) (int, []byte, error) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}

	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(encoded))
	if err != nil {
		return 0, nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}

	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()

	var answer bytes.Buffer

	_, err = answer.ReadFrom(resp.Body)

	return resp.StatusCode, answer.Bytes(), err
}

// signIn signs in to the program listening on base, trying for as long as it
// takes the program to start listening, and answers the key of the session.
func signIn(t *testing.T, run *serveRun, client *http.Client, base string) string {
	t.Helper()

	credentials := map[string]string{"username": "operator", "password": uninstallTestPassword}

	var lastErr error

	for try := 0; try < 300; try++ {
		status, body, err := postToServe(client, base+"/api/login", "", credentials)
		if err == nil && status == http.StatusOK {
			var answer struct {
				Data struct {
					CSRFToken string `json:"csrf_token"`
				} `json:"data"`
			}

			err = json.Unmarshal(body, &answer)
			if err != nil || answer.Data.CSRFToken == "" {
				t.Fatalf("the login answered %s, which holds no key of the session", body)
			}

			return answer.Data.CSRFToken
		}

		if err == nil {
			lastErr = fmt.Errorf("the login answered %d: %s", status, body)
		} else {
			lastErr = err
		}

		select {
		case exitErr := <-run.exited:
			run.exited <- exitErr
			t.Fatalf("the program ended before it could be signed in to (%v); the console:\n%s",
				exitErr, run.console.String())
		case <-time.After(100 * time.Millisecond):
		}
	}

	t.Fatalf("the program could not be signed in to: %v; the console:\n%s", lastErr, run.console.String())

	return ""
}

// uninstallOnServe starts the program on an installation of its own with an
// account in it, has prepare do what it does to the data directory first, and
// sends the uninstall. It answers the program, the data directory and the
// answer to the uninstall.
func uninstallOnServe(t *testing.T, prepare func(dataDir string)) (*serveRun, string, int, []byte) {
	t.Helper()

	port := freeLoopbackPort(t)

	databaseFile := newInstallationWith(t, map[string]interface{}{
		"api_port":          port,
		"api_https_enabled": false,
	}, "")
	storeAccount(t, databaseFile)

	dataDir := filepath.Dir(databaseFile)

	if prepare != nil {
		prepare(dataDir)
	}

	run := startServe(t, databaseFile)

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("failed to make a cookie jar: %v", err)
	}

	client := &http.Client{Jar: jar, Timeout: 30 * time.Second}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)

	csrf := signIn(t, run, client, base)

	status, body, err := postToServe(client, base+"/api/uninstall", csrf,
		map[string]string{"password": uninstallTestPassword})
	if err != nil {
		t.Fatalf("the uninstall could not be sent: %v; the console:\n%s", err, run.console.String())
	}

	return run, dataDir, status, body
}

// waitForTheEnd waits for the program to end after the uninstall.
func waitForTheEnd(t *testing.T, run *serveRun) {
	t.Helper()

	select {
	case <-run.exited:
		run.exited <- nil
	case <-time.After(30 * time.Second):
		t.Fatalf("the program did not end after the uninstall; the console:\n%s", run.console.String())
	}
}

// TestAnInstallTypedAtATerminalIsRefusedBehindTheUninstall is the uninstall on
// the Settings screen and an -install typed at a terminal on the same
// installation, the install coming once the uninstall got past its password.
// The install takes the lock in the data directory first of all
// (installRelease), so the lock is what has to refuse it. Let through, it
// downloads a release while the uninstall removes the files, and then makes
// the data directory again, registers the service and starts it: an
// installation with no account in it.
//
// The lock is asked for once the answer to the uninstall is in, which is the
// widest the gap between the look at the lock and the uninstall going on ever
// gets. Once the process has ended the lock is free again, so that the
// installation can be installed afresh. On Windows it is free from the moment
// the data directory goes, which a file held open in it would keep there.
func TestAnInstallTypedAtATerminalIsRefusedBehindTheUninstall(t *testing.T) {
	run, dataDir, status, body := uninstallOnServe(t, nil)
	if status != http.StatusOK {
		t.Fatalf("the uninstall answered %d: %s; the console:\n%s", status, body, run.console.String())
	}

	unlock, err := install.LockInstall(dataDir)
	if err == nil && runtime.GOOS == "windows" {
		unlock(false)
		waitForTheEnd(t, run)

		return
	}

	if err == nil {
		unlock(false)

		t.Fatalf("an install took the lock of the installation while the uninstall that got past its " +
			"password was still in the process; it has to be refused until the process ends")
	}

	if !errors.Is(err, install.ErrInstallRunning) {
		t.Fatalf("the install behind the uninstall failed with %v, want %v", err, install.ErrInstallRunning)
	}

	waitForTheEnd(t, run)

	unlock, err = install.LockInstall(dataDir)
	if err != nil {
		t.Fatalf("an install was refused the lock once the uninstalled process had ended: %v", err)
	}

	unlock(false)
}

// TestTheUninstallGoesOnWhereTheLockCannotBeTaken is a lock in the data
// directory that cannot be taken for a reason other than an install holding
// it: here a directory stands where the file goes. An install is refused by
// it all the same, so no install can run beside the uninstall, and the
// uninstall goes on and says why it holds no lock, rather than answering that
// an install is running when none is.
func TestTheUninstallGoesOnWhereTheLockCannotBeTaken(t *testing.T) {
	run, dataDir, status, body := uninstallOnServe(t, func(dataDir string) {
		err := os.Mkdir(filepath.Join(dataDir, "install.lock"), 0o700)
		if err != nil {
			t.Fatalf("failed to put a directory where the lock goes: %v", err)
		}
	})

	if status != http.StatusOK {
		run.stop()
		t.Fatalf("the uninstall answered %d: %s, want 200; the console:\n%s", status, body, run.console.String())
	}

	unlock, err := install.LockInstall(dataDir)
	if err == nil {
		unlock(false)
		t.Fatal("an install took the lock the uninstall could not take")
	}

	waitForTheEnd(t, run)

	failed := `"log_id":"uninstall.install_lock_failed"`
	if !strings.Contains(run.console.String(), failed) {
		t.Fatalf("the console does not say the lock could not be taken (%s); it holds:\n%s",
			failed, run.console.String())
	}
}
