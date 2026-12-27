//go:build !windows

package host

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func isUNCOrNetworkPath(raw string) bool {
	s := strings.TrimSpace(raw)
	return strings.HasPrefix(s, `\\`) || strings.HasPrefix(s, `//`)
}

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
	realPath, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(realPath)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("目标路径不是目录")
	}
	return filepath.Clean(realPath), nil
}

func pathWithinDir(target, base string) bool {
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(target))
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}
