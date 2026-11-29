package crypto

import (
	"strings"
	"testing"
)

// TestOwnerTrusted holds which owners of a file of this installation are
// trusted: SYSTEM, Administrators, TrustedInstaller and the account this
// process runs as, compared as whole SIDs, and nobody else.
func TestOwnerTrusted(t *testing.T) {
	const processUser = "S-1-5-21-1-2-3-1001"

	cases := []struct {
		name  string
		owner string
		want  bool
	}{
		{name: "SYSTEM", owner: "S-1-5-18", want: true},
		{name: "Administrators", owner: "S-1-5-32-544", want: true},
		{name: "TrustedInstaller", owner: "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464", want: true},
		{name: "the account of this process", owner: processUser, want: true},
		{name: "the built-in Administrator", owner: "S-1-5-21-1-2-3-500", want: false},
		{name: "another user", owner: "S-1-5-21-1-2-3-1002", want: false},
		{name: "Users", owner: "S-1-5-32-545", want: false},
		{name: "Guest", owner: "S-1-5-21-1-2-3-501", want: false},
		{name: "Everyone", owner: "S-1-1-0", want: false},
		{name: "a SID that only starts like a trusted one", owner: "S-1-5-180", want: false},
		{name: "no SID", owner: "", want: false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ownerTrusted(c.owner, processUser)
			if got != c.want {
				t.Errorf("ownerTrusted(%q) = %v, want %v", c.owner, got, c.want)
			}
		})
	}
}

// TestUntrustedOwnerErrorSaysWhatAndHow holds the refusal to the path, the
// owner, the account this process runs as and the command that hands the path
// to Administrators, which goes into what a directory holds and not into the
// directory of a file.
func TestUntrustedOwnerErrorSaysWhatAndHow(t *testing.T) {
	dir := (&UntrustedOwnerError{
		Path:        `C:\ProgramData\tunnel-manager`,
		Owner:       `DESKTOP\guest`,
		ProcessUser: `NT AUTHORITY\SYSTEM`,
		Dir:         true,
	}).Error()

	for _, want := range []string{
		`C:\ProgramData\tunnel-manager is owned by DESKTOP\guest`,
		`(NT AUTHORITY\SYSTEM)`,
		`icacls "C:\ProgramData\tunnel-manager" /setowner Administrators /T`,
	} {
		if !strings.Contains(dir, want) {
			t.Errorf("the refusal of a directory does not say %q:\n%s", want, dir)
		}
	}

	file := (&UntrustedOwnerError{
		Path:        `C:\ProgramData\tunnel-manager\keys\tunnel-manager.key`,
		Owner:       "S-1-5-21-1-2-3-1002",
		ProcessUser: `NT AUTHORITY\SYSTEM`,
	}).Error()

	want := `icacls "C:\ProgramData\tunnel-manager\keys\tunnel-manager.key" /setowner Administrators`
	if !strings.HasSuffix(file, want) {
		t.Errorf("the refusal of a file does not end in %q:\n%s", want, file)
	}

	if !strings.Contains(file, "is owned by S-1-5-21-1-2-3-1002") {
		t.Errorf("the refusal of a file owned by an unknown SID does not name the SID:\n%s", file)
	}
}
