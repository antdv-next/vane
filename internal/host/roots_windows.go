//go:build windows

package host

// getLogicalDrives returns a bitmask of the mounted drive letters, one bit per
// letter starting at A:. Mounted-but-empty readers are usually not reported
// here, so this stays cheap: no stat per letter, which would block on a drive
// without media.
var getLogicalDrives = kernel32.NewProc("GetLogicalDrives")

// osRoots lists the volumes the folder picker can go back to, e.g. ["C:\\", "D:\\"].
func osRoots() []string {
	mask, _, _ := getLogicalDrives.Call()
	roots := []string{}
	for i := 0; i < 26 && mask != 0; i, mask = i+1, mask>>1 {
		if mask&1 != 0 {
			roots = append(roots, string(rune('A'+i))+`:\`)
		}
	}
	return roots
}
