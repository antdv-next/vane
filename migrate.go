package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/antdv-next/x-chat/internal/host"
)

// Test hooks for migration failure/retry simulation.
var (
	renamePath         = os.Rename
	removeAllPath      = os.RemoveAll
	migrateRetryDelays = []time.Duration{
		30 * time.Millisecond,
		60 * time.Millisecond,
		120 * time.Millisecond,
	}
	legacyLockWaitTimeout  = 3 * time.Second
	legacyLockPollInterval = 150 * time.Millisecond
)

// acquireLegacyLock waits briefly for an exiting x-chat / Vane process (for
// example right after an in-app update Relaunch or installer exit) to release
// x-chat.lock. It returns done=true when another instance finishes migration
// while waiting.
func acquireLegacyLock(legacyData, data string) (release func(), done bool, err error) {
	deadline := time.Now().Add(legacyLockWaitTimeout)
	for {
		if !dirExists(legacyData) {
			return nil, true, nil
		}
		if markerExists(data, migrationDoneMarker) &&
			(!hasAnyMarker(legacyData, dataMarkers) || hasAnyMarker(data, dataMarkers)) {
			return nil, true, nil
		}
		rel, locked, lerr := host.LockLegacy(legacyData)
		if lerr == nil && locked {
			// Re-check after taking the lock in case another instance finished
			// migration right before we acquired it.
			if markerExists(data, migrationDoneMarker) &&
				(!hasAnyMarker(legacyData, dataMarkers) || hasAnyMarker(data, dataMarkers)) {
				rel()
				return nil, true, nil
			}
			return rel, false, nil
		}
		retryableErr := lerr != nil && isFallbackRenameErr(lerr)
		if lerr != nil && !retryableErr {
			return nil, false, fmt.Errorf("锁定旧数据目录 %s 失败：%w", legacyData, lerr)
		}
		if time.Now().After(deadline) {
			if lerr != nil {
				return nil, false, fmt.Errorf("锁定旧数据目录 %s 失败：%w", legacyData, lerr)
			}
			lockPath := filepath.Join(legacyData, "x-chat.lock")
			if pid := host.LegacyHolder(legacyData); pid > 0 {
				return nil, false, fmt.Errorf("旧版本 x-chat 仍在运行（PID %d，%s 被占用），请先在系统托盘或任务管理器中完全退出旧版本后再启动 Vane", pid, lockPath)
			}
			return nil, false, fmt.Errorf("旧版本 x-chat 仍在运行（%s 被占用），请先在系统托盘或任务管理器中完全退出旧版本后再启动 Vane", lockPath)
		}
		if legacyLockPollInterval > 0 {
			time.Sleep(legacyLockPollInterval)
		}
	}
}

// acquireDataLock acquires vane.lock with a brief wait so an in-app update
// Relaunch does not race with the exiting instance releasing the lock.
func acquireDataLock(data string) (release func(), ok bool, err error) {
	deadline := time.Now().Add(legacyLockWaitTimeout)
	for {
		rel, locked, lerr := host.Lock(data)
		if lerr == nil && locked {
			return rel, true, nil
		}
		retryableErr := lerr != nil && isFallbackRenameErr(lerr)
		if lerr != nil && !retryableErr {
			return nil, false, lerr
		}
		if time.Now().After(deadline) {
			if lerr != nil {
				return nil, false, lerr
			}
			return nil, false, nil
		}
		if legacyLockPollInterval > 0 {
			time.Sleep(legacyLockPollInterval)
		}
	}
}

// isFallbackRenameErr reports whether a rename/remove error is eligible for
// retry and copy+cleanup fallback (most commonly Windows ERROR_ACCESS_DENIED or
// ERROR_SHARING_VIOLATION when antivirus, Explorer, or another handle touches
// the legacy directory, or cross-device EXDEV moves).
func isFallbackRenameErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrExist) || errors.Is(err, syscall.EXDEV) {
		return true
	}
	return isPlatformFallbackRenameErr(err)
}

func isRetryableTransientErr(err error) bool {
	if !isFallbackRenameErr(err) {
		return false
	}
	if errors.Is(err, syscall.EXDEV) || isPlatformNonRetryableFallbackErr(err) {
		return false
	}
	return true
}

func retryOnTransient(fn func() error) error {
	err := fn()
	if err == nil || !isRetryableTransientErr(err) {
		return err
	}
	for _, d := range migrateRetryDelays {
		if d > 0 {
			time.Sleep(d)
		}
		if err = fn(); err == nil || !isRetryableTransientErr(err) {
			return err
		}
	}
	return err
}

func makeTreeWritable(root string) error {
	info, err := os.Lstat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	if !info.IsDir() {
		return os.Chmod(root, info.Mode().Perm()|0o200)
	}
	_ = os.Chmod(root, info.Mode().Perm()|0o700)
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			_ = os.Chmod(p, 0o700)
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			_ = os.Chmod(p, 0o700)
		} else {
			_ = os.Chmod(p, 0o600)
		}
		return nil
	})
}

func removeAllForce(path string) error {
	err := removeAllPath(path)
	if err == nil || os.IsNotExist(err) {
		return nil
	}
	if !isFallbackRenameErr(err) {
		return err
	}
	_ = makeTreeWritable(path)
	return retryOnTransient(func() error {
		e := removeAllPath(path)
		if os.IsNotExist(e) {
			return nil
		}
		return e
	})
}

// moveLegacyEntry moves src to dst, falling back to a copy when the rename is
// blocked. copied reports that src was left in place: the caller removes it only
// once the whole migration is done, because a resumed migration replaces dst
// with whatever src still holds.
func moveLegacyEntry(src, dst, name string, replaceExisting bool) (copied bool, err error) {
	needCopyFallback := false
	var initialErr error
	if _, err := os.Lstat(dst); err == nil {
		if !replaceExisting {
			return false, nil
		}
		if rmErr := removeAllForce(dst); rmErr != nil {
			if !isFallbackRenameErr(rmErr) {
				return false, fmt.Errorf("清理目标 %s 失败：%w", name, rmErr)
			}
			needCopyFallback = true
			initialErr = rmErr
		}
	}
	if !needCopyFallback {
		renameErr := retryOnTransient(func() error {
			return renamePath(src, dst)
		})
		if renameErr == nil {
			return false, nil
		}
		if !isFallbackRenameErr(renameErr) {
			return false, fmt.Errorf("移动 %s 失败：%w", name, renameErr)
		}
		initialErr = renameErr
	}
	// On Windows, renaming a directory (e.g. bots) fails with Access is denied
	// whenever Explorer, antivirus, Search Indexer, or any open handle touches a
	// file or subfolder inside it, even though the files are freely readable.
	// Copy into the destination instead and leave the legacy files untouched.
	if copyErr := copyEntry(src, dst, map[string]bool{}); copyErr != nil {
		return false, fmt.Errorf("移动 %s 失败（重命名：%v；复制回退：%w）", name, initialErr, copyErr)
	}
	return true, nil
}

func copyEntry(src, dst string, visited map[string]bool) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return copySymlink(src, dst, visited)
	}
	if info.IsDir() {
		return copyDir(src, dst, info, visited)
	}
	if info.Mode().IsRegular() {
		return copyFile(src, dst, info)
	}
	log.Printf("Vane: 跳过非常规迁移项 %s (%v)", src, info.Mode())
	return nil
}

func copySymlink(src, dst string, visited map[string]bool) error {
	target, err := os.Readlink(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	_ = removeAllForce(dst)
	if err := os.Symlink(target, dst); err == nil {
		return nil
	} else if !isSymlinkPrivilegeErr(err) && !errors.Is(err, os.ErrPermission) {
		return err
	}
	// Windows without Developer Mode rejects os.Symlink with ERROR_PRIVILEGE_NOT_HELD.
	// Fall back to copying the resolved target when reachable.
	targetInfo, statErr := os.Stat(src)
	if statErr != nil {
		log.Printf("Vane: 跳过无法重建的悬空符号链接 %s: %v", src, statErr)
		return nil
	}
	if targetInfo.IsDir() {
		return copyDir(src, dst, targetInfo, visited)
	}
	if targetInfo.Mode().IsRegular() {
		return copyFile(src, dst, targetInfo)
	}
	return nil
}

func copyDir(src, dst string, info fs.FileInfo, visited map[string]bool) error {
	canon, err := filepath.EvalSymlinks(src)
	if err != nil {
		canon, _ = filepath.Abs(src)
	}
	if canon != "" {
		if visited[canon] {
			log.Printf("Vane: 跳过循环目录链接 %s", src)
			return nil
		}
		visited[canon] = true
		defer delete(visited, canon)
	}
	perm := info.Mode().Perm() | 0o700
	if err := retryOnTransient(func() error {
		return os.MkdirAll(dst, perm)
	}); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		childSrc := filepath.Join(src, entry.Name())
		childDst := filepath.Join(dst, entry.Name())
		if err := copyEntry(childSrc, childDst, visited); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string, info fs.FileInfo) error {
	var in *os.File
	if err := retryOnTransient(func() error {
		f, e := os.Open(src)
		if e != nil {
			return e
		}
		in = f
		return nil
	}); err != nil {
		return err
	}
	defer in.Close()

	dstDir := filepath.Dir(dst)
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	perm := info.Mode().Perm()
	if perm == 0 {
		perm = 0o600
	}
	perm |= 0o200

	tmp, err := os.CreateTemp(dstDir, ".vane-migrate-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpPath, perm)
	if st, statErr := os.Lstat(dst); statErr == nil && st.Mode()&os.ModeSymlink == 0 {
		_ = os.Chmod(dst, 0o600)
	}
	if err := retryOnTransient(func() error {
		return os.Rename(tmpPath, dst)
	}); err != nil {
		if !isFallbackRenameErr(err) {
			return err
		}
		// Last-resort direct overwrite if destination cannot be replaced by rename.
		if st, statErr := os.Lstat(dst); statErr == nil && st.Mode()&os.ModeSymlink != 0 {
			_ = os.Remove(dst)
		}
		if _, seekErr := in.Seek(0, io.SeekStart); seekErr != nil {
			return err
		}
		out, openErr := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
		if openErr != nil {
			return openErr
		}
		if _, cpErr := io.Copy(out, in); cpErr != nil {
			_ = out.Close()
			return cpErr
		}
		if closeErr := out.Close(); closeErr != nil {
			return closeErr
		}
	} else {
		cleanupTmp = false
	}
	_ = os.Chtimes(dst, time.Now(), info.ModTime())
	return nil
}
