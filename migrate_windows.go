//go:build windows

package main

import (
	"errors"
	"syscall"
)

const (
	winErrAccessDenied     syscall.Errno = 5
	winErrNotSameDevice    syscall.Errno = 17
	winErrSharingViolation syscall.Errno = 32
	winErrLockViolation    syscall.Errno = 33
	winErrFileExists       syscall.Errno = 80
	winErrDirNotEmpty      syscall.Errno = 145
	winErrBusy             syscall.Errno = 170
	winErrAlreadyExists    syscall.Errno = 183
	winErrUserMappedFile   syscall.Errno = 1224
	winErrPrivilegeNotHeld syscall.Errno = 1314
)

func isPlatformFallbackRenameErr(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	switch errno {
	case winErrAccessDenied,
		winErrNotSameDevice,
		winErrSharingViolation,
		winErrLockViolation,
		winErrFileExists,
		winErrDirNotEmpty,
		winErrBusy,
		winErrAlreadyExists,
		winErrUserMappedFile:
		return true
	default:
		return false
	}
}

func isPlatformNonRetryableFallbackErr(err error) bool {
	var errno syscall.Errno
	return errors.As(err, &errno) && errno == winErrNotSameDevice
}

func isSymlinkPrivilegeErr(err error) bool {
	var errno syscall.Errno
	return errors.As(err, &errno) && (errno == winErrPrivilegeNotHeld || errno == winErrAccessDenied)
}
