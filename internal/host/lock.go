package host

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Lock takes an exclusive lock on the data directory and returns a release
// function. A second x-chat sharing the directory would otherwise write
// the conversation index over the other's (see the merge in store.flush).
func Lock(dir string) (release func(), ok bool, err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, false, err
	}
	return lockFile(filepath.Join(dir, "vane.lock"))
}

// LockLegacy takes the lock an older x-chat build holds in its pre-rename
// data directory, so migration cannot move data while that build is running.
func LockLegacy(dir string) (release func(), ok bool, err error) {
	return lockFile(filepath.Join(dir, "x-chat.lock"))
}

func lockFile(path string) (release func(), ok bool, err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		if isLockBusyOpenErr(err) {
			return nil, false, nil
		}
		if os.IsPermission(err) {
			if st, stErr := os.Lstat(path); stErr == nil && st.Mode()&os.ModeSymlink == 0 {
				_ = os.Chmod(path, 0o644)
				f, err = os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
			}
		}
		if err != nil {
			if isLockBusyOpenErr(err) {
				return nil, false, nil
			}
			return nil, false, err
		}
	}
	locked, err := tryLock(f)
	if err != nil {
		f.Close()
		return nil, false, err
	}
	if !locked {
		f.Close()
		return nil, false, nil
	}
	_ = f.Truncate(0)
	_, _ = f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	return func() {
		unlock(f)
		f.Close()
	}, true, nil
}

// Holder returns the pid recorded in dir's lock file, 0 when unknown.
func Holder(dir string) int {
	return readLockHolder(filepath.Join(dir, "vane.lock"))
}

// LegacyHolder returns the pid recorded in dir's legacy x-chat.lock file, 0 when unknown.
func LegacyHolder(dir string) int {
	return readLockHolder(filepath.Join(dir, "x-chat.lock"))
}

func readLockHolder(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0
	}
	return n
}
