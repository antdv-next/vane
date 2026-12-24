//go:build windows

package host

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

var (
	kernel32     = syscall.NewLazyDLL("kernel32.dll")
	lockFileEx   = kernel32.NewProc("LockFileEx")
	unlockFileEx = kernel32.NewProc("UnlockFileEx")
)

const (
	lockfileExclusiveLock   = 0x2
	lockfileFailImmediately = 0x1

	winErrSharingViolation syscall.Errno = 32
	winErrLockViolation    syscall.Errno = 33
)

func isLockBusyOpenErr(err error) bool {
	var errno syscall.Errno
	return errors.As(err, &errno) && (errno == winErrSharingViolation || errno == winErrLockViolation)
}

func tryLock(f *os.File) (bool, error) {
	var ol syscall.Overlapped
	r, _, err := lockFileEx.Call(f.Fd(), lockfileExclusiveLock|lockfileFailImmediately, 0, 1, 0, uintptr(unsafe.Pointer(&ol)))
	if r == 0 {
		if errno, ok := err.(syscall.Errno); ok && (errno == winErrLockViolation || errno == winErrSharingViolation) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func unlock(f *os.File) {
	var ol syscall.Overlapped
	_, _, _ = unlockFileEx.Call(f.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(&ol)))
}
