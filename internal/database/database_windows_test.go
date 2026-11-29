//go:build windows

package database

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"unsafe"

	"go.uber.org/zap"
	"golang.org/x/sys/windows"

	"github.com/jollaman999/tunnel-manager/internal/crypto"
)

// widenDir puts on dir what a directory under C:\ hands down: Users may read,
// and every entry is handed on to what is created inside.
func widenDir(t *testing.T, dir string) {
	t.Helper()

	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("failed to read the user of this process: %v", err)
	}

	wide, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + user.User.Sid.String() +
		")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FR;;;BU)")
	if err != nil {
		t.Fatalf("failed to build a wide security descriptor: %v", err)
	}

	wideDACL, _, err := wide.DACL()
	if err != nil {
		t.Fatalf("failed to read the wide DACL: %v", err)
	}

	err = windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, wideDACL, nil)
	if err != nil {
		t.Fatalf("failed to widen %s: %v", dir, err)
	}
}

// otherSIDs returns the SIDs other than the user of this process, SYSTEM and
// Administrators that the DACL of path lets in, whether the entries are its own
// or handed down.
func otherSIDs(t *testing.T, path string) []string {
	t.Helper()

	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("failed to read the security descriptor of %s: %v", path, err)
	}

	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatalf("failed to read the DACL of %s: %v", path, err)
	}

	if dacl == nil {
		return []string{"Everyone (no DACL)"}
	}

	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("failed to read the user of this process: %v", err)
	}

	allowed := map[string]bool{"S-1-5-18": true, "S-1-5-32-544": true, user.User.Sid.String(): true}

	var others []string

	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE

		err = windows.GetAce(dacl, i, &ace)
		if err != nil {
			t.Fatalf("failed to read entry %d of the DACL of %s: %v", i, path, err)
		}

		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}

		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()
		if !allowed[sid] {
			others = append(others, sid)
		}
	}

	return others
}

// TestNewDatabaseMakesItsDirectoryAndFilesForOwnerSystemAndAdminsOnly covers a
// data directory this program makes under one that lets Users read: the
// directory, the database file and the files SQLite makes beside it while the
// database is open are all kept to the owner, SYSTEM and Administrators.
func TestNewDatabaseMakesItsDirectoryAndFilesForOwnerSystemAndAdminsOnly(t *testing.T) {
	parent := t.TempDir()
	widenDir(t, parent)

	path := filepath.Join(parent, "data", "tunnel-manager.db")

	db, _, err := NewDatabase(path, zap.NewNop(), "error")
	if err != nil {
		t.Fatalf("NewDatabase returned an error: %v", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}

	t.Cleanup(func() {
		_ = sqlDB.Close()
	})

	for _, p := range append([]string{filepath.Dir(path)}, Files(path)...) {
		_, err := os.Stat(p)
		if err != nil {
			t.Errorf("%s is not there while the database is open: %v", p, err)

			continue
		}

		others := otherSIDs(t, p)
		if len(others) != 0 {
			t.Errorf("%s lets %v in", p, others)
		}
	}
}

// TestNewDatabaseKeepsItsFilesNarrowInADirectoryItDidNotMake covers -db
// pointed at a directory the operator made: its DACL is left as it is, and the
// files this program puts in it are narrow all the same.
func TestNewDatabaseKeepsItsFilesNarrowInADirectoryItDidNotMake(t *testing.T) {
	dir := t.TempDir()
	widenDir(t, dir)

	path := filepath.Join(dir, "tunnel-manager.db")

	db, _, err := NewDatabase(path, zap.NewNop(), "error")
	if err != nil {
		t.Fatalf("NewDatabase returned an error: %v", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}

	t.Cleanup(func() {
		_ = sqlDB.Close()
	})

	if len(otherSIDs(t, dir)) == 0 {
		t.Error("NewDatabase narrowed a directory it did not make")
	}

	for _, p := range Files(path) {
		_, err := os.Stat(p)
		if err != nil {
			t.Errorf("%s is not there while the database is open: %v", p, err)

			continue
		}

		others := otherSIDs(t, p)
		if len(others) != 0 {
			t.Errorf("%s lets %v in", p, others)
		}
	}

	// The rows written go through the write-ahead log, which has to be the
	// file made here and not one SQLite put in its place.
	err = db.Exec("CREATE TABLE probe (value TEXT)").Error
	if err != nil {
		t.Fatalf("failed to write to the database: %v", err)
	}

	others := otherSIDs(t, path+"-wal")
	if len(others) != 0 {
		t.Errorf("the write-ahead log lets %v in after a write", others)
	}
}

// giveToUsers makes Users the owner of path, and skips the test where this
// system does not let it. It is the giveToOtherOwner of the crypto tests: the
// change takes SeRestorePrivilege, which is enabled on a copy of the token that
// only the current thread wears, and Wine keeps no owner, so it is read back.
func giveToUsers(t *testing.T, path string) {
	t.Helper()

	users, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	if err != nil {
		t.Fatalf("failed to build the SID of Users: %v", err)
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	err = windows.ImpersonateSelf(windows.SecurityImpersonation)
	if err != nil {
		t.Fatalf("failed to copy the token of this process onto the thread: %v", err)
	}

	defer func() {
		_ = windows.RevertToSelf()
	}()

	var token windows.Token

	err = windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY,
		false, &token)
	if err != nil {
		t.Fatalf("failed to open the token of the thread: %v", err)
	}

	defer func() {
		_ = token.Close()
	}()

	name, err := windows.UTF16PtrFromString("SeRestorePrivilege")
	if err != nil {
		t.Fatal(err)
	}

	privileges := windows.Tokenprivileges{PrivilegeCount: 1}
	privileges.Privileges[0].Attributes = windows.SE_PRIVILEGE_ENABLED

	err = windows.LookupPrivilegeValue(nil, name, &privileges.Privileges[0].Luid)
	if err != nil {
		t.Fatalf("failed to look up SeRestorePrivilege: %v", err)
	}

	_ = windows.AdjustTokenPrivileges(token, false, &privileges, 0, nil, nil)

	err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION,
		users, nil, nil, nil)
	if err != nil {
		t.Skipf("this system did not let %s be given to Users, which takes SeRestorePrivilege: run the tests "+
			"as an administrator on Windows to cover it: %v", path, err)
	}

	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("failed to read the owner of %s: %v", path, err)
	}

	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		t.Fatalf("failed to read the owner of %s: %v", path, err)
	}

	if !owner.Equals(users) {
		t.Skipf("this system reported %s as given to Users and left it owned by %s, which is what Wine does: "+
			"run the tests as an administrator on Windows to cover it", path, owner)
	}
}

// TestNewDatabaseRefusesWhatAnotherAccountOwns covers a data directory, and a
// database in a directory of the operator's, that another account made before
// the install: neither is opened.
func TestNewDatabaseRefusesWhatAnotherAccountOwns(t *testing.T) {
	t.Run("directory", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "data")

		err := os.Mkdir(dir, 0700)
		if err != nil {
			t.Fatalf("failed to create the directory: %v", err)
		}

		giveToUsers(t, dir)

		path := filepath.Join(dir, "tunnel-manager.db")

		_, _, err = NewDatabase(path, zap.NewNop(), "error")

		var refused *crypto.UntrustedOwnerError
		if !errors.As(err, &refused) || refused.Path != dir {
			t.Fatalf("NewDatabase returned %v, want the refusal of %s", err, dir)
		}

		_, err = os.Lstat(path)
		if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("NewDatabase made %s in a directory it refused: %v", path, err)
		}
	})

	t.Run("file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "tunnel-manager.db")

		err := os.WriteFile(path, nil, 0600)
		if err != nil {
			t.Fatalf("failed to create the file: %v", err)
		}

		giveToUsers(t, path)

		_, _, err = NewDatabase(path, zap.NewNop(), "error")

		var refused *crypto.UntrustedOwnerError
		if !errors.As(err, &refused) || refused.Path != path {
			t.Fatalf("NewDatabase returned %v, want the refusal of %s", err, path)
		}
	})
}
