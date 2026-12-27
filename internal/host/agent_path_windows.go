//go:build windows

package host

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var getFinalPathNameByHandleW = kernel32.NewProc("GetFinalPathNameByHandleW")

const (
	winFileFlagBackupSemantics = 0x02000000
	winFileNameNormalized      = 0x0
)

func isUNCOrNetworkPath(raw string) bool {
	s := strings.TrimSpace(raw)
	return strings.HasPrefix(s, `\\`) || strings.HasPrefix(s, `//`)
}

// resolveRealDir resolves symlinks AND Windows directory junctions (mklink /J)
// via GetFinalPathNameByHandleW, and rejects UNC / network paths.
func resolveRealDir(raw string) (string, error) {
	s := expandHome(strings.TrimSpace(raw))
	if s == "" {
		return "", errors.New("目录路径不能为空")
	}
	if isUNCOrNetworkPath(s) {
		return "", fmt.Errorf("不支持网络/UNC 路径：%s", s)
	}
	abs, err := filepath.Abs(s)
	if err != nil {
		return "", err
	}
	if isUNCOrNetworkPath(abs) {
		return "", fmt.Errorf("不支持网络/UNC 路径：%s", abs)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("目标路径不是目录")
	}

	finalPath, err := windowsFinalPath(abs)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(strings.ToUpper(finalPath), `\\?\UNC\`) || isUNCOrNetworkPath(finalPath) {
		return "", fmt.Errorf("目录解析指向网络/UNC 路径，已拒绝：%s", raw)
	}
	return filepath.Clean(finalPath), nil
}

func windowsFinalPath(path string) (string, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	h, err := syscall.CreateFile(
		p,
		0,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil,
		syscall.OPEN_EXISTING,
		winFileFlagBackupSemantics,
		0,
	)
	if err != nil {
		return "", err
	}
	defer syscall.CloseHandle(h)

	buf := make([]uint16, 512)
	for {
		r, _, callErr := getFinalPathNameByHandleW.Call(
			uintptr(h),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
			uintptr(winFileNameNormalized),
		)
		if r == 0 {
			return "", callErr
		}
		if int(r) < len(buf) {
			out := syscall.UTF16ToString(buf[:r])
			if strings.HasPrefix(strings.ToUpper(out), `\\?\UNC\`) {
				return out, nil
			}
			out = strings.TrimPrefix(out, `\\?\`)
			return out, nil
		}
		buf = make([]uint16, r+1)
	}
}

func pathWithinDir(target, base string) bool {
	t := strings.ToLower(filepath.Clean(target))
	b := strings.ToLower(filepath.Clean(base))
	rel, err := filepath.Rel(b, t)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}
