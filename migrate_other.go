//go:build !windows

package main

import (
	"errors"
	"syscall"
)

func isPlatformFallbackRenameErr(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	switch errno {
	case syscall.EACCES, syscall.EPERM, syscall.EXDEV, syscall.EBUSY, syscall.ENOTEMPTY, syscall.EEXIST:
		return true
	default:
		return false
	}
}

func isPlatformNonRetryableFallbackErr(err error) bool {
	return false
}

func isSymlinkPrivilegeErr(err error) bool {
	return false
}
