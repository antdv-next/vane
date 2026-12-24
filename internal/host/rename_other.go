//go:build !windows

package host

import "os"

func renameReplace(src, dst string) error {
	return os.Rename(src, dst)
}
