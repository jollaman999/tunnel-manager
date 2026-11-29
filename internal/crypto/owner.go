package crypto

import "fmt"

// The accounts whose ownership of a file of this installation is trusted on
// Windows, by their SIDs. SYSTEM is the account the service runs as,
// Administrators may take any file over anyway, and TrustedInstaller owns what
// Windows itself put on disk. The account this process runs as is trusted too,
// since a file it made is owned by it.
const (
	systemSID           = "S-1-5-18"
	administratorsSID   = "S-1-5-32-544"
	trustedInstallerSID = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
)

// ownerTrusted reports whether a file owned by the SID owner may be used by a
// process that runs as the SID processUser.
func ownerTrusted(owner, processUser string) bool {
	switch owner {
	case systemSID, administratorsSID, trustedInstallerSID, processUser:
		return true
	}

	return false
}

// UntrustedOwnerError reports a file or directory of this installation that is
// owned by an account ownerTrusted does not trust.
//
// It is refused rather than taken over. Its owner may give itself back any
// right this program takes away, since the owner of a file may always rewrite
// its DACL, and what it holds may have been put there by that account: a key
// whose bytes another account chose, or a database with an account in it that
// somebody else set up. Taking the ownership would keep those.
type UntrustedOwnerError struct {
	// Path is the file or directory, as it was handed to the check.
	Path string
	// Owner names the owner as DOMAIN\account, or by its SID when it names no
	// account this system can look up.
	Owner string
	// ProcessUser names the account this process runs as the same way.
	ProcessUser string
	// Dir is whether Path is a directory, which decides whether the command
	// that hands it to Administrators goes into what it holds.
	Dir bool
}

func (e *UntrustedOwnerError) Error() string {
	recurse := ""
	if e.Dir {
		recurse = " /T"
	}

	return fmt.Sprintf("%s is owned by %s, which is not SYSTEM, Administrators, TrustedInstaller "+
		"or the account this process runs as (%s). Its owner can give itself "+
		"back any access this program takes away, and what it holds may have been put there by that "+
		"account, so it is not used. If nobody you trust made it, remove it and start or install again. "+
		"If it is this installation's own, make Administrators its owner: icacls \"%s\" /setowner Administrators%s",
		e.Path, e.Owner, e.ProcessUser, e.Path, recurse)
}
