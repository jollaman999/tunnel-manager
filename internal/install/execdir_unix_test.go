//go:build linux || darwin

package install

import (
	"io/fs"
	"strings"
	"testing"
)

// fakeLstat answers what is in entries and that nothing else exists, the way a
// directory nobody has made yet answers.
func fakeLstat(entries map[string]dirEntry) lstatFunc {
	return func(path string) (dirEntry, error) {
		entry, found := entries[path]
		if !found {
			return dirEntry{}, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrNotExist}
		}

		return entry, nil
	}
}

func rootDir(perm fs.FileMode) dirEntry {
	return dirEntry{uid: 0, gid: 0, mode: fs.ModeDir | perm}
}

// TestCheckExecutableDirs holds who may own a directory the executable goes
// under, and with which mode, to what the service running it as root needs:
// nobody but root can rename a file in any of them.
func TestCheckExecutableDirs(t *testing.T) {
	safe := map[string]dirEntry{
		"/":              rootDir(0o755),
		"/usr":           rootDir(0o755),
		"/usr/local":     rootDir(0o755),
		"/usr/local/bin": rootDir(0o755),
	}

	with := func(path string, entry dirEntry, more ...any) map[string]dirEntry {
		entries := map[string]dirEntry{}

		for p, e := range safe {
			entries[p] = e
		}

		entries[path] = entry

		for i := 0; i+1 < len(more); i += 2 {
			entries[more[i].(string)] = more[i+1].(dirEntry)
		}

		return entries
	}

	cases := []struct {
		name       string
		executable string
		entries    map[string]dirEntry
		// refusedAt is the directory the refusal has to name, empty for a path
		// that is allowed. reason is what it has to say about it.
		refusedAt string
		reason    string
	}{
		{
			name:       "every directory owned by root with 0755",
			executable: "/usr/local/bin/tunnel-manager",
			entries:    safe,
		},
		{
			name:       "the directory owned by another user, as Homebrew leaves it on an Intel Mac",
			executable: "/usr/local/bin/tunnel-manager",
			entries:    with("/usr/local/bin", dirEntry{uid: 501, gid: 80, mode: fs.ModeDir | 0o775}),
			refusedAt:  "/usr/local/bin",
			reason:     "owned by uid 501",
		},
		{
			name:       "the directory owned by root and writable by its group gid 0, as Ubuntu has it",
			executable: "/usr/local/bin/tunnel-manager",
			entries:    with("/usr/local/bin", rootDir(0o775)),
		},
		{
			name:       "the directory owned by root and writable by its group staff, as Debian has it",
			executable: "/usr/local/bin/tunnel-manager",
			entries:    with("/usr/local/bin", dirEntry{uid: 0, gid: 50, mode: fs.ModeDir | fs.ModeSetgid | 0o775}),
			refusedAt:  "/usr/local/bin",
			reason:     "written to by its group, gid 50",
		},
		{
			name:       "the directory owned by root and gid 0 and writable by other users",
			executable: "/usr/local/bin/tunnel-manager",
			entries:    with("/usr/local/bin", rootDir(0o757)),
			refusedAt:  "/usr/local/bin",
			reason:     "written to by every user",
		},
		{
			name:       "the directory owned by root and writable by its group gid 0 and by other users",
			executable: "/usr/local/bin/tunnel-manager",
			entries:    with("/usr/local/bin", rootDir(0o777)),
			refusedAt:  "/usr/local/bin",
			reason:     "written to by every user",
		},
		{
			name:       "the directory owned by root, writable by everybody and sticky, as /tmp is",
			executable: "/usr/local/bin/tunnel-manager",
			entries:    with("/usr/local/bin", rootDir(0o777|fs.ModeSticky)),
		},
		{
			name:       "a sticky directory owned by another user",
			executable: "/usr/local/bin/tunnel-manager",
			entries:    with("/usr/local/bin", dirEntry{uid: 1000, mode: fs.ModeDir | fs.ModeSticky | 0o777}),
			refusedAt:  "/usr/local/bin",
			reason:     "owned by uid 1000",
		},
		{
			name:       "only a directory above it owned by another user",
			executable: "/usr/local/bin/tunnel-manager",
			entries:    with("/usr/local", dirEntry{uid: 1000, mode: fs.ModeDir | 0o755}),
			refusedAt:  "/usr/local",
			reason:     "owned by uid 1000",
		},
		{
			name:       "only a directory above it writable by its group, which is not gid 0",
			executable: "/usr/local/bin/tunnel-manager",
			entries:    with("/usr", dirEntry{uid: 0, gid: 50, mode: fs.ModeDir | 0o775}),
			refusedAt:  "/usr",
			reason:     "written to by its group, gid 50",
		},
		{
			name:       "/ itself writable by other users",
			executable: "/usr/local/bin/tunnel-manager",
			entries:    with("/", rootDir(0o757)),
			refusedAt:  "/",
			reason:     "written to by every user",
		},
		{
			name:       "a directory that does not exist yet, under one owned by root",
			executable: "/usr/local/tunnel-manager/bin/tunnel-manager",
			entries:    safe,
		},
		{
			name:       "a directory that does not exist yet, under one owned by another user",
			executable: "/home/someone/bin/tunnel-manager",
			entries: with("/home", rootDir(0o755),
				"/home/someone", dirEntry{uid: 1000, mode: fs.ModeDir | 0o700}),
			refusedAt: "/home/someone",
			reason:    "owned by uid 1000",
		},
		{
			name:       "a link owned by root to a directory owned by root, as /var is on macOS",
			executable: "/var/tm/tunnel-manager",
			entries: with("/var", dirEntry{uid: 0, mode: fs.ModeSymlink | 0o755, target: "private/var"},
				"/private", rootDir(0o755),
				"/private/var", rootDir(0o755),
				"/private/var/tm", rootDir(0o755)),
		},
		{
			name:       "a link owned by root to a directory owned by another user",
			executable: "/var/tm/tunnel-manager",
			entries: with("/var", dirEntry{uid: 0, mode: fs.ModeSymlink | 0o755, target: "/private/var"},
				"/private", rootDir(0o755),
				"/private/var", rootDir(0o755),
				"/private/var/tm", dirEntry{uid: 501, mode: fs.ModeDir | 0o755}),
			refusedAt: "/private/var/tm",
			reason:    "owned by uid 501",
		},
		{
			name:       "a link owned by another user in a sticky directory",
			executable: "/tmp/bin/tunnel-manager",
			entries: with("/tmp", rootDir(0o777|fs.ModeSticky),
				"/tmp/bin", dirEntry{uid: 1000, mode: fs.ModeSymlink | 0o777, target: "/usr/local/bin"}),
			refusedAt: "/tmp/bin",
			reason:    "symbolic link owned by uid 1000",
		},
		{
			name:       "a link that goes up and over to a directory writable by its group, which is not gid 0",
			executable: "/usr/local/bin/tunnel-manager",
			entries: with("/usr/local/bin", dirEntry{uid: 0, mode: fs.ModeSymlink | 0o777, target: "../share/bin"},
				"/usr/share", rootDir(0o755),
				"/usr/share/bin", dirEntry{uid: 0, gid: 50, mode: fs.ModeDir | 0o775}),
			refusedAt: "/usr/share/bin",
			reason:    "written to by its group, gid 50",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := checkExecutableDirs(c.executable, fakeLstat(c.entries))

			switch {
			case c.refusedAt == "" && err != nil:
				t.Errorf("checkExecutableDirs(%s) refused it: %v", c.executable, err)
			case c.refusedAt == "":
				return
			case err == nil:
				t.Errorf("checkExecutableDirs(%s) allowed it, want a refusal over %s", c.executable, c.refusedAt)
			case !strings.Contains(err.Error(), ": "+c.refusedAt+" "):
				t.Errorf("checkExecutableDirs(%s) refused it with %q, want a refusal over %s",
					c.executable, err, c.refusedAt)
			case !strings.Contains(err.Error(), c.reason):
				t.Errorf("checkExecutableDirs(%s) refused it with %q, want a refusal that says %q",
					c.executable, err, c.reason)
			case !strings.Contains(err.Error(), "-bin"):
				t.Errorf("checkExecutableDirs(%s) refused it with %q, which does not say -bin is the way out",
					c.executable, err)
			default:
				t.Logf("refused as it should: %v", err)
			}
		})
	}
}

// TestCheckExecutableDirsGivesUpOnALinkLoop is a link that leads to itself. It
// has to end in an answer, and the answer cannot be that the path is safe.
func TestCheckExecutableDirsGivesUpOnALinkLoop(t *testing.T) {
	entries := map[string]dirEntry{
		"/":     rootDir(0o755),
		"/loop": {uid: 0, mode: fs.ModeSymlink | 0o777, target: "/loop"},
	}

	err := checkExecutableDirs("/loop/tunnel-manager", fakeLstat(entries))
	if err == nil {
		t.Fatal("a path through a link that leads to itself was allowed")
	}

	t.Logf("refused as it should: %v", err)
}
