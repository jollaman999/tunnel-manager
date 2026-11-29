//go:build linux

package install

import (
	"encoding/binary"
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// accessACLAttr is the extended attribute Linux keeps the access ACL of a file
// in, which is what getfacl reads and setfacl -m writes.
const accessACLAttr = "system.posix_acl_access"

// aclXattrVersion is the version the kernel puts at the head of accessACLAttr.
// A value with any other version is not laid out the way parseAccessACL reads.
const aclXattrVersion = 2

// aclXattrHeaderSize and aclXattrEntrySize are the sizes of the version at the
// head of accessACLAttr and of each entry after it: a 16 bit tag, 16 bits of
// permissions and a 32 bit id, all little endian whatever the machine is.
const (
	aclXattrHeaderSize = 4
	aclXattrEntrySize  = 8
)

// readAccessACLAttempts is how many times readAccessACL asks again when the ACL
// grew between asking how long it is and reading it.
const readAccessACLAttempts = 3

// readAccessACL reads the access ACL of path, without following it, and
// answers nil for a path that has none.
//
// A path has none when the attribute is not there, which is how Linux keeps a
// file whose ACL says no more than its mode, and when its filesystem has no
// ACLs at all. Either way the mode is the whole answer.
func readAccessACL(path string) ([]aclEntry, error) {
	for range readAccessACLAttempts {
		size, err := unix.Lgetxattr(path, accessACLAttr, nil)
		if errors.Is(err, unix.ENODATA) || errors.Is(err, unix.EOPNOTSUPP) {
			return nil, nil
		}

		if err != nil {
			return nil, fmt.Errorf("failed to read the ACL of %s: %w", path, err)
		}

		value := make([]byte, size)

		size, err = unix.Lgetxattr(path, accessACLAttr, value)
		if errors.Is(err, unix.ERANGE) {
			continue
		}

		if errors.Is(err, unix.ENODATA) || errors.Is(err, unix.EOPNOTSUPP) {
			return nil, nil
		}

		if err != nil {
			return nil, fmt.Errorf("failed to read the ACL of %s: %w", path, err)
		}

		acl, err := parseAccessACL(value[:size])
		if err != nil {
			return nil, fmt.Errorf("the ACL of %s cannot be read: %w", path, err)
		}

		return acl, nil
	}

	return nil, fmt.Errorf("failed to read the ACL of %s: it kept changing while it was read", path)
}

// parseAccessACL reads the entries out of the value of accessACLAttr.
//
// A value that is not laid out the way the kernel lays it out is an error and
// not an empty ACL: what it would have said about who may write is not known,
// and a directory nobody can tell that about is not one to put the executable
// under.
func parseAccessACL(value []byte) ([]aclEntry, error) {
	if len(value) < aclXattrHeaderSize || (len(value)-aclXattrHeaderSize)%aclXattrEntrySize != 0 {
		return nil, fmt.Errorf("it is %d bytes long, which is not a version and whole entries", len(value))
	}

	version := binary.LittleEndian.Uint32(value)
	if version != aclXattrVersion {
		return nil, fmt.Errorf("it is version %d, not version %d", version, aclXattrVersion)
	}

	entries := value[aclXattrHeaderSize:]
	acl := make([]aclEntry, 0, len(entries)/aclXattrEntrySize)

	for len(entries) > 0 {
		acl = append(acl, aclEntry{
			tag:  aclTag(binary.LittleEndian.Uint16(entries)),
			perm: binary.LittleEndian.Uint16(entries[2:]),
			id:   binary.LittleEndian.Uint32(entries[4:]),
		})

		entries = entries[aclXattrEntrySize:]
	}

	return acl, nil
}
