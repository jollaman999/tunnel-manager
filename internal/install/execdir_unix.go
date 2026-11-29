//go:build linux || darwin

package install

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func init() {
	checkExecutableDir = refuseUnsafeExecutableDir
}

// maxSymbolicLinks is how many symbolic links the walk below follows before it
// gives up on a path, which is the limit Linux puts on a lookup of its own. A
// path that needs more is one the kernel would refuse to open anyway.
const maxSymbolicLinks = 40

// dirEntry is what the walk below reads of one path, without following it.
type dirEntry struct {
	uid  uint32
	gid  uint32
	mode fs.FileMode
	// target is what a symbolic link points at, and empty for anything else.
	target string
	// acl is the access ACL of a directory, and nil for a directory that has
	// none, which is one whose mode says all there is to say about who may
	// write to it.
	acl []aclEntry
}

// aclTag says whom an entry of an access ACL is about, with the values Linux
// keeps them under.
type aclTag uint16

const (
	aclUserObj  aclTag = 0x01
	aclUser     aclTag = 0x02
	aclGroupObj aclTag = 0x04
	aclGroup    aclTag = 0x08
	aclMask     aclTag = 0x10
	aclOther    aclTag = 0x20
)

// aclWrite is the bit of an ACL entry's permissions that lets it write.
const aclWrite = 0o2

// aclEntry is one entry of an access ACL. id is the uid of an aclUser entry and
// the gid of an aclGroup one, and means nothing for the others.
type aclEntry struct {
	tag  aclTag
	perm uint16
	id   uint32
}

// lstatFunc reads one path the way lstat does. It is handed in so that the
// judgement is held by a test: a test is not root and cannot make a directory
// root owns, and the directories that matter are exactly the ones it owns.
type lstatFunc func(path string) (dirEntry, error)

// refuseUnsafeExecutableDir is checkExecutableDir on this platform.
func refuseUnsafeExecutableDir(executable string) error {
	return checkExecutableDirs(executable, lstatDir)
}

// lstatDir reads the owner, the group, the mode and, for a symbolic link, the
// target of path, without following it, and the access ACL of a directory.
func lstatDir(path string) (dirEntry, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return dirEntry{}, err
	}

	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return dirEntry{}, fmt.Errorf("the system did not say who owns %s", path)
	}

	entry := dirEntry{uid: stat.Uid, gid: stat.Gid, mode: info.Mode()}

	if info.Mode()&fs.ModeSymlink != 0 {
		entry.target, err = os.Readlink(path)
		if err != nil {
			return dirEntry{}, err
		}
	}

	if info.IsDir() {
		entry.acl, err = readAccessACL(path)
		if err != nil {
			return dirEntry{}, err
		}
	}

	return entry, nil
}

// checkExecutableDirs refuses executable when somebody other than root could
// put another file at its path.
//
// The service runs that file as root, and what decides who can put a file at a
// path is not the file but every directory on the way to it. A user who can
// write to the directory renames a file of their own over the executable; a
// user who can write to one above renames the directory and puts one of their
// own in its place. So each of them, from / down, has to be owned by root and
// writable by nobody else.
//
// Its group may write to it when that group is gid 0, root on Linux and wheel
// on macOS. That group holds root and nobody else on a system as it comes, and
// /usr/local/bin is root:root 0775 on some Linux distributions, which would
// otherwise refuse the default path there. Any other group, staff among them,
// is somebody other than root.
//
// On Linux a directory may also have an access ACL, which lets users and
// groups it names write to it as well as its owner and its group. setfacl
// giving one user rwx on a root:root 0755 directory leaves it looking like 0775
// to stat, since the group bits then hold the ACL's mask, so the mode alone
// would take it for a directory only gid 0 can write to. A user or a group the
// ACL names is held to the same rule as the group above: it may write when it
// is root, uid 0 or gid 0, and is somebody other than root otherwise.
//
// A directory with the sticky bit, /tmp and the like, may be writable by
// everybody: there a file or a directory can be renamed only by whoever owns
// it, or by root, and the walk holds whatever is under it to root too.
//
// A symbolic link on the way, /var on macOS among them, is followed, and the
// directories it leads to are what is held to this. The link itself has to be
// owned by root as well, since in a directory with the sticky bit its owner can
// replace it with one that leads somewhere else.
//
// A directory that does not exist yet passes, with everything under it: this
// install makes it, as root, with executableMode, and nobody else could have
// made it first without being able to write to the one above, which has been
// held to this already.
func checkExecutableDirs(executable string, lstat lstatFunc) error {
	dir, err := filepath.Abs(filepath.Dir(executable))
	if err != nil {
		return fmt.Errorf("failed to work out the directory the executable %s goes in: %w", executable, err)
	}

	current := string(filepath.Separator)

	entry, err := lstat(current)
	if err != nil {
		return fmt.Errorf("failed to read who owns %s, which the executable %s goes under: %w",
			current, executable, err)
	}

	problems := unsafeDirProblems(entry)
	if len(problems) > 0 {
		return refuseExecutableDir(executable, current, problems)
	}

	rest := pathNames(dir)
	links := 0

	for len(rest) > 0 {
		name := rest[0]
		rest = rest[1:]

		switch name {
		case "", ".":
			continue
		case "..":
			// current has had every link in it followed already, so its parent
			// is the directory the kernel goes up to as well.
			current = filepath.Dir(current)

			continue
		}

		next := filepath.Join(current, name)

		entry, err := lstat(next)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("failed to read who owns %s, which the executable %s goes under: %w",
				next, executable, err)
		}

		if entry.mode&fs.ModeSymlink != 0 {
			if entry.uid != 0 {
				return refuseExecutableDir(executable, next,
					[]string{"is a symbolic link owned by " + ownerText(entry.uid) + ", not by root"})
			}

			links++
			if links > maxSymbolicLinks {
				return fmt.Errorf("the executable %s goes under more than %d symbolic links, which is more "+
					"than a path is followed through", executable, maxSymbolicLinks)
			}

			if filepath.IsAbs(entry.target) {
				current = string(filepath.Separator)
			}

			rest = append(pathNames(entry.target), rest...)

			continue
		}

		if !entry.mode.IsDir() {
			return fmt.Errorf("the executable %s cannot be installed: %s is on its path and is not a directory",
				executable, next)
		}

		problems := unsafeDirProblems(entry)
		if len(problems) > 0 {
			return refuseExecutableDir(executable, next, problems)
		}

		current = next
	}

	return nil
}

// pathNames splits path into the names it is made of, leaving out the empty
// ones a leading or doubled separator gives.
func pathNames(path string) []string {
	var names []string

	for _, name := range strings.Split(path, string(filepath.Separator)) {
		if name != "" {
			names = append(names, name)
		}
	}

	return names
}

// unsafeDirProblems answers what about a directory lets somebody other than
// root rename a file in it, each as the end of a sentence that starts with the
// directory, and nothing for a directory that is safe. A group that is gid 0 is
// taken to be root, as checkExecutableDirs says, and so are a user that is uid 0
// and a group that is gid 0 named in its access ACL.
func unsafeDirProblems(entry dirEntry) []string {
	var problems []string

	if entry.uid != 0 {
		problems = append(problems, "is owned by "+ownerText(entry.uid)+", not by root")
	}

	if entry.mode&fs.ModeSticky == 0 {
		if groupCanWrite(entry) && entry.gid != 0 {
			problems = append(problems, "can be written to by its group, "+groupText(entry.gid)+
				", and has no sticky bit")
		}

		for _, named := range entry.acl {
			if !aclEntryCanWrite(entry.acl, named) {
				continue
			}

			switch {
			case named.tag == aclUser && named.id != 0:
				problems = append(problems, "can be written to by "+ownerText(named.id)+
					" through its ACL, and has no sticky bit")
			case named.tag == aclGroup && named.id != 0:
				problems = append(problems, "can be written to by "+groupText(named.id)+
					" through its ACL, and has no sticky bit")
			}
		}

		if entry.mode.Perm()&0o002 != 0 {
			problems = append(problems, "can be written to by every user, and has no sticky bit")
		}
	}

	return problems
}

// groupCanWrite answers whether the group that owns a directory may write to
// it. Without an access ACL that is the group bits of its mode. With one, the
// group bits are the ACL's mask instead, which caps what the named entries
// get, and what the owning group itself gets is its own entry under that mask.
func groupCanWrite(entry dirEntry) bool {
	for _, owning := range entry.acl {
		if owning.tag == aclGroupObj {
			return aclEntryCanWrite(entry.acl, owning)
		}
	}

	return entry.mode.Perm()&0o020 != 0
}

// aclEntryCanWrite answers whether entry, one of acl, lets whom it names write.
// A named user, a named group and the owning group get what they are given
// under the mask of the ACL, and an ACL without a mask, which the system does
// not keep for one that has named entries, caps nothing.
func aclEntryCanWrite(acl []aclEntry, entry aclEntry) bool {
	if entry.perm&aclWrite == 0 {
		return false
	}

	switch entry.tag {
	case aclUser, aclGroup, aclGroupObj:
	default:
		return false
	}

	for _, mask := range acl {
		if mask.tag == aclMask {
			return mask.perm&aclWrite != 0
		}
	}

	return true
}

// refuseExecutableDir is the refusal of an executable path over dir.
func refuseExecutableDir(executable string, dir string, problems []string) error {
	return fmt.Errorf("the executable cannot be installed at %s: %s %s.\n"+
		"The service runs it as root, and whoever can write to a directory it is under can put a file "+
		"of their own in its place, which root then runs the next time the service starts.\n"+
		"Name a place only root can write to with -bin, or make %s, and every directory above it, owned by "+
		"root and not writable by other users, nor by its group unless that group is gid 0, nor by a user "+
		"or a group its ACL names unless that is uid 0 or gid 0",
		executable, dir, strings.Join(problems, " and "), dir)
}

// ownerText names a user by its uid and, where this system can say, its name.
// The uid comes first because it is what the directory holds; the name is
// looked up and may not be there.
func ownerText(uid uint32) string {
	text := "uid " + strconv.FormatUint(uint64(uid), 10)

	found, err := user.LookupId(strconv.FormatUint(uint64(uid), 10))
	if err == nil && found.Username != "" {
		text += " (" + found.Username + ")"
	}

	return text
}

// groupText names a group the way ownerText names a user.
func groupText(gid uint32) string {
	text := "gid " + strconv.FormatUint(uint64(gid), 10)

	found, err := user.LookupGroupId(strconv.FormatUint(uint64(gid), 10))
	if err == nil && found.Name != "" {
		text += " (" + found.Name + ")"
	}

	return text
}
