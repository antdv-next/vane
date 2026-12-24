//go:build windows

package host

import (
	"errors"
	"os"
	"syscall"
	"time"
)

const (
	winRenameAccessDenied     syscall.Errno = 5
	winRenameSharingViolation syscall.Errno = 32
	winRenameLockViolation    syscall.Errno = 33
)

// renameReplace atomically replaces dst with src, retrying briefly when Windows
// antivirus or indexer holds a transient handle on either path.
func renameReplace(src, dst string) error {
	var err error
	for attempt := 0; attempt < 6; attempt++ {
		if attempt > 0 {
			if st, stErr := os.Lstat(dst); stErr == nil && st.Mode()&os.ModeSymlink == 0 {
				_ = os.Chmod(dst, 0o644)
			}
			time.Sleep(time.Duration(attempt*25) * time.Millisecond)
		}
		err = os.Rename(src, dst)
		if err == nil {
			return nil
		}
		var errno syscall.Errno
		if !errors.Is(err, os.ErrPermission) &&
			(!errors.As(err, &errno) || (errno != winRenameAccessDenied && errno != winRenameSharingViolation && errno != winRenameLockViolation)) {
			return err
		}
	}
	return err
}
