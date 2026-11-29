//go:build linux

package install

import (
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// aclUndefinedID is the id the kernel puts in an entry that names nobody: the
// owner, the owning group, the mask and everybody else.
const aclUndefinedID = 0xffffffff

// encodeAccessACL lays acl out the way the kernel keeps it in
// system.posix_acl_access, which is what getfattr -e hex prints for it.
func encodeAccessACL(acl ...aclEntry) []byte {
	value := binary.LittleEndian.AppendUint32(nil, aclXattrVersion)

	for _, entry := range acl {
		value = binary.LittleEndian.AppendUint16(value, uint16(entry.tag))
		value = binary.LittleEndian.AppendUint16(value, entry.perm)
		value = binary.LittleEndian.AppendUint32(value, entry.id)
	}

	return value
}

// setfaclACL is the access ACL setfacl -m leaves on a directory that was 0755,
// with named added: the owner keeps rwx, the owning group r-x and everybody
// else r-x, and the mask is what the owning group and the named entries are
// given put together, which is what stat then shows as the group bits.
func setfaclACL(mask uint16, named ...aclEntry) []aclEntry {
	acl := []aclEntry{{tag: aclUserObj, perm: 0o7, id: aclUndefinedID}}

	for _, entry := range named {
		if entry.tag == aclUser {
			acl = append(acl, entry)
		}
	}

	acl = append(acl, aclEntry{tag: aclGroupObj, perm: 0o5, id: aclUndefinedID})

	for _, entry := range named {
		if entry.tag == aclGroup {
			acl = append(acl, entry)
		}
	}

	return append(acl,
		aclEntry{tag: aclMask, perm: mask, id: aclUndefinedID},
		aclEntry{tag: aclOther, perm: 0o5, id: aclUndefinedID})
}

// TestParseAccessACL reads the bytes setfacl -m u:1000:rwx leaves on a
// directory, as getfattr -e hex prints them, back into its entries.
func TestParseAccessACL(t *testing.T) {
	value := []byte{
		0x02, 0x00, 0x00, 0x00,
		0x01, 0x00, 0x07, 0x00, 0xff, 0xff, 0xff, 0xff,
		0x02, 0x00, 0x07, 0x00, 0xe8, 0x03, 0x00, 0x00,
		0x04, 0x00, 0x05, 0x00, 0xff, 0xff, 0xff, 0xff,
		0x10, 0x00, 0x07, 0x00, 0xff, 0xff, 0xff, 0xff,
		0x20, 0x00, 0x05, 0x00, 0xff, 0xff, 0xff, 0xff,
	}

	want := setfaclACL(0o7, aclEntry{tag: aclUser, perm: 0o7, id: 1000})

	acl, err := parseAccessACL(value)
	if err != nil {
		t.Fatalf("parseAccessACL refused what setfacl writes: %v", err)
	}

	if !reflect.DeepEqual(acl, want) {
		t.Errorf("parseAccessACL read %+v, want %+v", acl, want)
	}

	acl, err = parseAccessACL(encodeAccessACL())
	if err != nil || len(acl) != 0 {
		t.Errorf("parseAccessACL of a version and no entries = %+v, %v, want no entries and no error", acl, err)
	}
}

// TestParseAccessACLRefusesWhatIsNotAnACL holds a value that is not laid out
// the way the kernel lays it out to be an error, rather than an ACL that says
// nothing about who may write.
func TestParseAccessACLRefusesWhatIsNotAnACL(t *testing.T) {
	whole := encodeAccessACL(setfaclACL(0o7, aclEntry{tag: aclUser, perm: 0o7, id: 1000})...)

	wrongVersion := append([]byte{}, whole...)
	wrongVersion[0] = 0x01

	cases := map[string][]byte{
		"nothing at all":       {},
		"a short version":      {0x02, 0x00},
		"a cut off last entry": whole[:len(whole)-3],
		"version 1":            wrongVersion,
	}

	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			acl, err := parseAccessACL(value)
			if err == nil {
				t.Errorf("parseAccessACL(%x) read %+v, want an error", value, acl)
			}
		})
	}
}

// TestCheckExecutableDirsHoldsTheACLOfADirectory puts the executable in a
// directory owned by root:root whose access ACL is read out of the bytes the
// kernel keeps it in, and holds the users and groups the ACL lets write to the
// same rule as the group that owns it.
func TestCheckExecutableDirsHoldsTheACLOfADirectory(t *testing.T) {
	cases := []struct {
		name string
		// gid is the group that owns the directory, and mode the mode stat
		// shows for it, whose group bits are the mask when there is an ACL.
		gid  uint32
		mode fs.FileMode
		// acl is the access ACL, nil for a directory that has none.
		acl    []aclEntry
		reason string
	}{
		{
			name:   "a named user that is not root, given rwx",
			mode:   0o775,
			acl:    setfaclACL(0o7, aclEntry{tag: aclUser, perm: 0o7, id: 1000}),
			reason: "written to by uid 1000",
		},
		{
			name:   "a named group that is not gid 0, given rwx",
			mode:   0o775,
			acl:    setfaclACL(0o7, aclEntry{tag: aclGroup, perm: 0o7, id: 50}),
			reason: "written to by gid 50",
		},
		{
			name: "a named user that is not root, given rwx under a mask of r-x",
			mode: 0o755,
			acl:  setfaclACL(0o5, aclEntry{tag: aclUser, perm: 0o7, id: 1000}),
		},
		{
			name: "a named user that is uid 0, given rwx",
			mode: 0o775,
			acl:  setfaclACL(0o7, aclEntry{tag: aclUser, perm: 0o7, id: 0}),
		},
		{
			name: "a named group that is gid 0, given rwx",
			mode: 0o775,
			acl:  setfaclACL(0o7, aclEntry{tag: aclGroup, perm: 0o7, id: 0}),
		},
		{
			name: "no ACL and 0755",
			mode: 0o755,
		},
		{
			name: "no ACL and 0775, the group being gid 0",
			mode: 0o775,
		},
		{
			name: "an owning group that is not gid 0 and has r-x, with a mask of rwx for a named root",
			gid:  50,
			mode: 0o775,
			acl:  setfaclACL(0o7, aclEntry{tag: aclUser, perm: 0o7, id: 0}),
		},
		{
			name:   "an owning group that is not gid 0 and has rwx, under a mask of rwx",
			gid:    50,
			mode:   0o775,
			acl:    []aclEntry{{tag: aclUserObj, perm: 0o7}, {tag: aclGroupObj, perm: 0o7}, {tag: aclMask, perm: 0o7}, {tag: aclOther, perm: 0o5}},
			reason: "written to by its group, gid 50",
		},
		{
			name: "an owning group that is not gid 0 and has rwx, under a mask of r-x",
			gid:  50,
			mode: 0o755,
			acl:  []aclEntry{{tag: aclUserObj, perm: 0o7}, {tag: aclGroupObj, perm: 0o7}, {tag: aclMask, perm: 0o5}, {tag: aclOther, perm: 0o5}},
		},
		{
			name: "a named user that is not root, given rwx, in a sticky directory",
			mode: 0o775 | fs.ModeSticky,
			acl:  setfaclACL(0o7, aclEntry{tag: aclUser, perm: 0o7, id: 1000}),
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var acl []aclEntry

			if c.acl != nil {
				var err error

				acl, err = parseAccessACL(encodeAccessACL(c.acl...))
				if err != nil {
					t.Fatalf("parseAccessACL refused the ACL of the case: %v", err)
				}
			}

			entries := map[string]dirEntry{
				"/":       rootDir(0o755),
				"/opt":    rootDir(0o755),
				"/opt/tm": {uid: 0, gid: c.gid, mode: fs.ModeDir | c.mode, acl: acl},
			}

			err := checkExecutableDirs("/opt/tm/tunnel-manager", fakeLstat(entries))

			switch {
			case c.reason == "" && err != nil:
				t.Errorf("checkExecutableDirs refused it: %v", err)
			case c.reason == "":
				return
			case err == nil:
				t.Errorf("checkExecutableDirs allowed it, want a refusal that says %q", c.reason)
			case !strings.Contains(err.Error(), ": /opt/tm ") || !strings.Contains(err.Error(), c.reason):
				t.Errorf("checkExecutableDirs refused it with %q, want a refusal over /opt/tm that says %q",
					err, c.reason)
			default:
				t.Logf("refused as it should: %v", err)
			}
		})
	}
}

// TestLstatDirReadsTheACLOfADirectory puts an access ACL on a directory of the
// test through the kernel and reads it back through lstatDir, and reads a
// directory without one as having none.
func TestLstatDirReadsTheACLOfADirectory(t *testing.T) {
	dir := t.TempDir()

	entry, err := lstatDir(dir)
	if err != nil {
		t.Fatalf("lstatDir(%s): %v", dir, err)
	}

	if entry.acl != nil {
		t.Errorf("lstatDir(%s) read the ACL %+v off a directory that was given none", dir, entry.acl)
	}

	other := uint32(os.Getuid()) + 1
	want := setfaclACL(0o7, aclEntry{tag: aclUser, perm: 0o7, id: other})

	err = unix.Setxattr(dir, accessACLAttr, encodeAccessACL(want...), 0)
	if errors.Is(err, unix.EOPNOTSUPP) {
		t.Skipf("the filesystem of %s has no ACLs", dir)
	}

	if err != nil {
		t.Fatalf("failed to put an ACL on %s: %v", dir, err)
	}

	entry, err = lstatDir(dir)
	if err != nil {
		t.Fatalf("lstatDir(%s): %v", dir, err)
	}

	if !reflect.DeepEqual(entry.acl, want) {
		t.Errorf("lstatDir(%s) read the ACL %+v, want %+v", dir, entry.acl, want)
	}

	if entry.mode.Perm() != 0o775 {
		t.Errorf("lstatDir(%s) read the mode %o, want the mask rwx to show as 0775", dir, entry.mode.Perm())
	}
}
