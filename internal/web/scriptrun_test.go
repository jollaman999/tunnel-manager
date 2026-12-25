package web

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// runScript runs a script made of declarations of the UI and of what stands in
// for the rest of the page, and reads the JSON it writes to its output into
// into. A test that runs one is skipped where there is no node to run it with.
func runScript(t *testing.T, source string, into any) {
	t.Helper()

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on the PATH, so the script cannot be run")
	}

	file := filepath.Join(t.TempDir(), "script.js")
	if err := os.WriteFile(file, []byte(source), 0o600); err != nil {
		t.Fatalf("failed to write the script: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	out, err := exec.CommandContext(ctx, node, file).Output()
	if err != nil {
		stderr := ""

		var exit *exec.ExitError
		if errors.As(err, &exit) {
			stderr = string(exit.Stderr)
		}

		t.Fatalf("node failed on the script: %v\n%s", err, stderr)
	}

	if err := json.Unmarshal(out, into); err != nil {
		t.Fatalf("node said %q, which is not what the test reads: %v", out, err)
	}
}
