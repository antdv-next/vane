//go:build !windows

package host

// osRoots is the single POSIX volume, which listDir already reaches with "..".
func osRoots() []string {
	return []string{"/"}
}
