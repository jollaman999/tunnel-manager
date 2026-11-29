//go:build darwin

package install

// readAccessACL answers nil on this platform.
//
// macOS keeps the ACLs chmod +a writes in a form of its own, not the POSIX one
// Linux keeps, and that form is not read here, so a directory on this platform
// is judged by its owner and its mode alone. A directory an ACL there lets a
// user or a group other than root write to passes, as long as its owner and
// its mode would pass.
func readAccessACL(path string) ([]aclEntry, error) {
	return nil, nil
}
