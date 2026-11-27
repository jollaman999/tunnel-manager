//go:build !windows

package install

// isControlCharacter answers whether r is one of the ASCII control characters,
// 0x00 to 0x1f and 0x7f, which neither a systemd unit nor a LaunchDaemon plist
// is given in a path.
//
// The two backends refuse them for reasons of their own - a line break ends a
// line of a unit, and most of the range is not a character XML can hold - and
// they share the one range so that a path is judged the same way on both.
func isControlCharacter(r rune) bool {
	return r < 0x20 || r == 0x7f
}
