package host

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	workspaceMaxDepth       = 6
	workspaceMaxEntries     = 2500
	workspaceMaxDirEntries  = 500
	workspaceMaxSkippedDirs = 32
	workspaceMaxBytes       = 512 * 1024
)

var workspaceSkipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"dist":         true,
	"build":        true,
	".next":        true,
	".nuxt":        true,
	".turbo":       true,
	".cache":       true,
	".venv":        true,
	"venv":         true,
	"__pycache__":  true,
	"target":       true,
	"vendor":       true,
	".idea":        true,
}

// listWorkspaceTree scans root into a tree compatible with @antdv-next/x Folder.
// Uses breadth-first traversal so root-level files and folders are always included
// before deeper subdirectories consume the entry budget.
func listWorkspaceTree(root string) ([]WorkspaceNode, error) {
	dir := expandHome(strings.TrimSpace(root))
	if dir == "" {
		return []WorkspaceNode{}, nil
	}
	dir = filepath.Clean(dir)
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return nil, fmt.Errorf("工作目录不存在：%s", dir)
	}
	nodes := scanWorkspaceBFS(dir)
	if statuses := workspaceGitStatuses(dir); len(statuses) > 0 {
		applyGitStatuses(nodes, "", statuses)
	}
	return nodes, nil
}

type bfsTreeNode struct {
	title          string
	path           string
	isDir          bool
	childrenLoaded bool
	children       []*bfsTreeNode
}

func (n *bfsTreeNode) toWorkspaceNode() WorkspaceNode {
	out := WorkspaceNode{
		Title: n.title,
		Path:  n.path,
		IsDir: n.isDir,
	}
	if n.isDir {
		out.Truncated = !n.childrenLoaded
		if n.childrenLoaded {
			out.Children = make([]WorkspaceNode, 0, len(n.children))
			for _, c := range n.children {
				out.Children = append(out.Children, c.toWorkspaceNode())
			}
		}
	}
	return out
}

type workspaceDirItem struct {
	name  string
	isDir bool
}

func sortedWorkspaceItems(entries []os.DirEntry) []workspaceDirItem {
	items := make([]workspaceDirItem, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if name == ".DS_Store" || name == "Thumbs.db" {
			continue
		}
		isDir := e.IsDir()
		if isDir && workspaceSkipDirs[name] {
			continue
		}
		items = append(items, workspaceDirItem{name: name, isDir: isDir})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].isDir != items[j].isDir {
			return items[i].isDir
		}
		return strings.ToLower(items[i].name) < strings.ToLower(items[j].name)
	})
	return items
}

func readSortedDirItems(dir string) []workspaceDirItem {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	return sortedWorkspaceItems(entries)
}

func scanWorkspaceBFS(rootDir string) []WorkspaceNode {
	rootNode := &bfsTreeNode{isDir: true, childrenLoaded: true}
	rootItems := readSortedDirItems(rootDir)
	type queueItem struct {
		dir   string
		depth int
		node  *bfsTreeNode
	}
	queue := make([]queueItem, 0, len(rootItems))
	for _, it := range rootItems {
		child := &bfsTreeNode{
			title: it.name,
			path:  it.name,
			isDir: it.isDir,
		}
		rootNode.children = append(rootNode.children, child)
		if it.isDir && workspaceMaxDepth > 1 {
			queue = append(queue, queueItem{
				dir:   filepath.Join(rootDir, it.name),
				depth: 1,
				node:  child,
			})
		}
	}
	remaining := workspaceMaxEntries - len(rootItems)
	if remaining < 0 {
		remaining = 0
	}

	skipped := 0
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if remaining <= 0 || cur.depth >= workspaceMaxDepth {
			continue
		}
		items := readSortedDirItems(cur.dir)
		// Do not emit a partial child list: leave the directory whole so the
		// frontend fetches its exact contents on demand, and continue scanning
		// sibling directories up to a bounded skip count.
		if len(items) > remaining {
			skipped++
			if skipped >= workspaceMaxSkippedDirs {
				break
			}
			continue
		}
		remaining -= len(items)
		cur.node.childrenLoaded = true
		for _, it := range items {
			child := &bfsTreeNode{
				title: it.name,
				path:  it.name,
				isDir: it.isDir,
			}
			cur.node.children = append(cur.node.children, child)
			if it.isDir && cur.depth+1 < workspaceMaxDepth {
				queue = append(queue, queueItem{
					dir:   filepath.Join(cur.dir, it.name),
					depth: cur.depth + 1,
					node:  child,
				})
			}
		}
	}

	out := make([]WorkspaceNode, 0, len(rootNode.children))
	for _, c := range rootNode.children {
		out = append(out, c.toWorkspaceNode())
	}
	return out
}

// listWorkspaceDir returns one directory level for lazy tree expansion.
func listWorkspaceDir(root, relPath string) ([]WorkspaceNode, error) {
	rel := strings.Trim(strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"), "/")
	if rel == "" {
		return nil, errors.New("目录路径不能为空")
	}
	var nodes []WorkspaceNode
	var dirPath string
	err := workspaceMutation(root, func(ws *os.Root) error {
		path, err := workspaceTarget(ws, rel)
		if err != nil {
			return err
		}
		f, err := ws.Open(path)
		if err != nil {
			return fmt.Errorf("无法读取目录：%w", err)
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errors.New("目标不是目录")
		}
		entries, err := f.ReadDir(-1)
		if err != nil {
			return err
		}
		items := sortedWorkspaceItems(entries)
		omitted := 0
		if len(items) > workspaceMaxDirEntries {
			omitted = len(items) - workspaceMaxDirEntries
			items = items[:workspaceMaxDirEntries]
		}
		nodes = make([]WorkspaceNode, 0, len(items)+1)
		for _, it := range items {
			nodes = append(nodes, WorkspaceNode{
				Title:     it.name,
				Path:      it.name,
				IsDir:     it.isDir,
				Truncated: it.isDir,
			})
		}
		if omitted > 0 {
			nodes = append(nodes, WorkspaceNode{
				Title:  fmt.Sprintf("还有 %d 项未显示", omitted),
				Path:   "__truncated__",
				Notice: true,
			})
		}
		base := expandHome(strings.TrimSpace(root))
		dirPath, err = filepath.Abs(filepath.Join(base, filepath.FromSlash(rel)))
		return err
	})
	if err != nil {
		return nil, err
	}
	if statuses := workspaceGitStatuses(dirPath); len(statuses) > 0 {
		applyGitStatuses(nodes, "", statuses)
	}
	return nodes, nil
}

func gitStatusPriority(s string) int {
	switch s {
	case "U":
		return 4
	case "M":
		return 3
	case "A":
		return 2
	case "R":
		return 1
	default:
		return 0
	}
}

func mergeGitStatus(a, b string) string {
	if gitStatusPriority(b) > gitStatusPriority(a) {
		return b
	}
	return a
}

func classifyGitXY(x, y byte) string {
	if x == 'U' || y == 'U' || (x == 'A' && y == 'A') || (x == 'D' && y == 'D') {
		return "U"
	}
	if x == '?' && y == '?' {
		return "A"
	}
	if x == 'M' || y == 'M' || x == 'T' || y == 'T' {
		return "M"
	}
	if x == 'A' || y == 'A' {
		return "A"
	}
	if x == 'R' || y == 'R' {
		return "R"
	}
	return ""
}

func workspaceGitStatuses(dir string) map[string]string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	topCmd := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--show-toplevel")
	hideWindow(topCmd)
	topOut, err := topCmd.Output()
	if err != nil {
		return nil
	}
	repoRoot := strings.TrimSpace(string(topOut))
	if repoRoot == "" {
		return nil
	}
	if evalDir, err := filepath.EvalSymlinks(dir); err == nil {
		dir = evalDir
	}
	if evalRoot, err := filepath.EvalSymlinks(repoRoot); err == nil {
		repoRoot = evalRoot
	}

	stCmd := exec.CommandContext(ctx, "git", "-C", dir, "status", "--porcelain=v1", "-z", "-uall", "--", ".")
	hideWindow(stCmd)
	out, err := stCmd.Output()
	if err != nil || len(out) == 0 {
		return nil
	}

	statuses := map[string]string{}
	parts := bytes.Split(out, []byte{0})
	for i := 0; i < len(parts); i++ {
		entry := parts[i]
		if len(entry) < 4 || entry[2] != ' ' {
			continue
		}
		x, y := entry[0], entry[1]
		gitRel := string(entry[3:])
		if x == 'R' || x == 'C' {
			// Porcelain v1 -z emits newpath\0oldpath\0 for renames/copies.
			i++
		}
		st := classifyGitXY(x, y)
		if st == "" {
			continue
		}
		full := filepath.Join(repoRoot, filepath.FromSlash(gitRel))
		rel, err := filepath.Rel(dir, full)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			continue
		}
		slashRel := filepath.ToSlash(rel)
		statuses[slashRel] = mergeGitStatus(statuses[slashRel], st)
	}
	return statuses
}

func applyGitStatuses(nodes []WorkspaceNode, prefix string, statuses map[string]string) string {
	best := ""
	for i := range nodes {
		if nodes[i].Notice {
			continue
		}
		rel := nodes[i].Path
		if prefix != "" {
			rel = prefix + "/" + nodes[i].Path
		}
		st := statuses[rel]
		if len(nodes[i].Children) > 0 {
			st = mergeGitStatus(st, applyGitStatuses(nodes[i].Children, rel, statuses))
		} else if nodes[i].IsDir {
			dirPrefix := rel + "/"
			for k, v := range statuses {
				if strings.HasPrefix(k, dirPrefix) {
					st = mergeGitStatus(st, v)
				}
			}
		}
		nodes[i].GitStatus = st
		best = mergeGitStatus(best, st)
	}
	return best
}

func pathWithinRoot(candidate, root string) bool {
	return candidate == root || strings.HasPrefix(candidate, root+string(os.PathSeparator))
}

// resolveWorkspacePath validates that relPath resolves to a regular file strictly inside root,
// rejecting both lexical traversal and symlink escapes outside root.
func resolveWorkspacePath(root, relPath string) (string, os.FileInfo, error) {
	dir := expandHome(strings.TrimSpace(root))
	if dir == "" {
		return "", nil, errors.New("未指定工作目录")
	}
	cleanRoot, err := filepath.Abs(filepath.Clean(dir))
	if err != nil {
		return "", nil, err
	}
	evalRoot, err := filepath.EvalSymlinks(cleanRoot)
	if err != nil {
		return "", nil, fmt.Errorf("工作目录不可访问：%w", err)
	}
	rel := filepath.FromSlash(strings.TrimPrefix(strings.TrimSpace(relPath), "/"))
	if rel == "" {
		return "", nil, errors.New("文件路径不能为空")
	}
	fullPath, err := filepath.Abs(filepath.Join(cleanRoot, rel))
	if err != nil {
		return "", nil, err
	}
	if !pathWithinRoot(fullPath, cleanRoot) {
		return "", nil, errors.New("拒绝访问工作目录之外的文件")
	}
	info, err := os.Stat(fullPath)
	if err != nil {
		return "", nil, fmt.Errorf("无法读取文件：%w", err)
	}
	evalPath, err := filepath.EvalSymlinks(fullPath)
	if err != nil {
		return "", nil, fmt.Errorf("无法解析文件路径：%w", err)
	}
	if !pathWithinRoot(evalPath, evalRoot) {
		return "", nil, errors.New("拒绝访问工作目录之外的文件")
	}
	if info.IsDir() {
		return "", nil, errors.New("目标是一个目录")
	}
	return evalPath, info, nil
}

// workspaceMimeType returns an explicit MIME type for common previewable extensions.
func workspaceMimeType(relPath string) string {
	switch strings.ToLower(filepath.Ext(relPath)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".avif":
		return "image/avif"
	case ".ico":
		return "image/x-icon"
	case ".bmp":
		return "image/bmp"
	case ".svg":
		return "image/svg+xml"
	case ".pdf":
		return "application/pdf"
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	case ".ogg":
		return "audio/ogg"
	case ".m4a":
		return "audio/mp4"
	case ".flac":
		return "audio/flac"
	case ".aac":
		return "audio/aac"
	case ".opus":
		return "audio/opus"
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".mov":
		return "video/quicktime"
	case ".ogv":
		return "video/ogg"
	case ".md", ".markdown", ".mdx":
		return "text/markdown; charset=utf-8"
	default:
		if mt := mime.TypeByExtension(strings.ToLower(filepath.Ext(relPath))); mt != "" {
			return mt
		}
		return ""
	}
}

// serveWorkspaceFile streams a file strictly inside cwd using http.ServeContent,
// supporting HTTP Range requests (206 Partial Content) for smooth media playback.
func serveWorkspaceFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httpError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	cwd := r.URL.Query().Get("cwd")
	relPath := r.URL.Query().Get("path")
	fullPath, info, err := resolveWorkspacePath(cwd, relPath)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, os.ErrNotExist) {
			status = http.StatusNotFound
		} else if strings.Contains(err.Error(), "拒绝访问") {
			status = http.StatusForbidden
		}
		httpError(w, status, err.Error())
		return
	}

	f, err := os.Open(fullPath)
	if err != nil {
		httpError(w, http.StatusInternalServerError, fmt.Sprintf("无法打开文件：%v", err))
		return
	}
	defer f.Close()

	ct := workspaceMimeType(relPath)
	if ct == "" {
		var sniff [512]byte
		n, _ := f.Read(sniff[:])
		if _, serr := f.Seek(0, io.SeekStart); serr == nil && n > 0 {
			ct = http.DetectContentType(sniff[:n])
		}
	}
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	if strings.HasPrefix(ct, "image/svg+xml") || strings.HasPrefix(ct, "text/html") {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self' data: blob:; style-src 'unsafe-inline'")
	}

	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

// ensureFileServer lazily starts a loopback-only HTTP server for streaming workspace
// files in desktop mode (where the frontend communicates with Go via mygo RPC).
func (h *Host) ensureFileServer() (string, string, error) {
	h.fileSrvMu.Lock()
	defer h.fileSrvMu.Unlock()
	if h.fileSrv != nil {
		return h.fileSrvBaseURL, h.fileSrvToken, nil
	}

	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	token := hex.EncodeToString(b)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", fmt.Errorf("启动本地文件预览服务失败：%w", err)
	}

	mux := http.NewServeMux()
	handle := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Range")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		got := r.URL.Query().Get("token")
		if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			httpError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		serveWorkspaceFile(w, r)
	}
	mux.HandleFunc("GET /api/workspace/file", handle)
	mux.HandleFunc("OPTIONS /api/workspace/file", handle)

	srv := &http.Server{Handler: mux}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logf("workspace file server stopped: %v", err)
		}
	}()

	h.fileSrv = srv
	h.fileSrvBaseURL = "http://" + ln.Addr().String()
	h.fileSrvToken = token
	return h.fileSrvBaseURL, h.fileSrvToken, nil
}

func (h *Host) closeFileServer() {
	h.fileSrvMu.Lock()
	srv := h.fileSrv
	h.fileSrv = nil
	h.fileSrvBaseURL = ""
	h.fileSrvToken = ""
	h.fileSrvMu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
}

func (h *Host) workspaceFileInfo(cwd, relPath string) (WorkspaceFileInfo, error) {
	_, info, err := resolveWorkspacePath(cwd, relPath)
	if err != nil {
		return WorkspaceFileInfo{}, err
	}
	mt := workspaceMimeType(relPath)
	if mt == "" {
		mt = "application/octet-stream"
	}
	modMs := info.ModTime().UnixMilli()
	q := url.Values{}
	q.Set("cwd", cwd)
	q.Set("path", relPath)
	q.Set("v", strconv.FormatInt(modMs, 10))

	var fileURL string
	if h.opts.Mode == "web" {
		fileURL = "api/workspace/file?" + q.Encode()
	} else {
		baseURL, token, err := h.ensureFileServer()
		if err != nil {
			return WorkspaceFileInfo{}, err
		}
		q.Set("token", token)
		fileURL = baseURL + "/api/workspace/file?" + q.Encode()
	}

	return WorkspaceFileInfo{
		URL:      fileURL,
		MimeType: mt,
		Size:     info.Size(),
		ModTime:  modMs,
	}, nil
}

// readWorkspaceFile reads a UTF-8 text file strictly inside root.
func readWorkspaceFile(root, relPath string) (string, error) {
	fullPath, info, err := resolveWorkspacePath(root, relPath)
	if err != nil {
		return "", err
	}
	if info.Size() > workspaceMaxBytes {
		return "", fmt.Errorf("文件过大（%.1f KB），暂不支持文本编辑（上限 512 KB）", float64(info.Size())/1024)
	}
	b, err := os.ReadFile(fullPath)
	if err != nil {
		return "", err
	}
	sample := b
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if bytes.IndexByte(sample, 0) >= 0 || !utf8.Valid(b) {
		return "", errors.New("二进制文件暂不支持文本预览")
	}
	return string(b), nil
}

// writeWorkspaceFile atomically writes UTF-8 text content strictly inside root,
// rejecting lexical traversal and symlink escapes outside root.
func writeWorkspaceFile(root, relPath, content string) error {
	dir := expandHome(strings.TrimSpace(root))
	if dir == "" {
		return errors.New("未指定工作目录")
	}
	cleanRoot, err := filepath.Abs(filepath.Clean(dir))
	if err != nil {
		return err
	}
	evalRoot, err := filepath.EvalSymlinks(cleanRoot)
	if err != nil {
		return fmt.Errorf("工作目录不可访问：%w", err)
	}
	rel := filepath.FromSlash(strings.TrimPrefix(strings.TrimSpace(relPath), "/"))
	if rel == "" {
		return errors.New("文件路径不能为空")
	}
	fullPath, err := filepath.Abs(filepath.Join(cleanRoot, rel))
	if err != nil {
		return err
	}
	if !pathWithinRoot(fullPath, cleanRoot) {
		return errors.New("拒绝写入工作目录之外的文件")
	}
	evalParent, err := filepath.EvalSymlinks(filepath.Dir(fullPath))
	if err != nil {
		return fmt.Errorf("父目录不可访问：%w", err)
	}
	if !pathWithinRoot(evalParent, evalRoot) {
		return errors.New("拒绝写入工作目录之外的文件")
	}
	targetPath := filepath.Join(evalParent, filepath.Base(fullPath))
	if linfo, err := os.Lstat(targetPath); err == nil {
		if linfo.Mode()&os.ModeSymlink != 0 {
			evalTarget, err := filepath.EvalSymlinks(targetPath)
			if err != nil || !pathWithinRoot(evalTarget, evalRoot) {
				return errors.New("拒绝通过符号链接写入工作目录之外的文件")
			}
			targetPath = evalTarget
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(content) > workspaceMaxBytes*2 {
		return errors.New("文件内容过大，超出单次写入上限（1 MB）")
	}
	if !utf8.ValidString(content) {
		return errors.New("仅支持保存 UTF-8 文本文件")
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(targetPath); err == nil {
		if info.IsDir() {
			return errors.New("目标是一个目录，无法写入")
		}
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(targetPath), ".x-chat-save-*")
	if err != nil {
		return os.WriteFile(targetPath, []byte(content), mode)
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, targetPath); err != nil {
		_ = os.Remove(tmpName)
		return os.WriteFile(targetPath, []byte(content), mode)
	}
	return nil
}
