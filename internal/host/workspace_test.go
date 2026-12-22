package host

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceCreateRenameDelete(t *testing.T) {
	root := t.TempDir()

	// Create nested file and directory.
	if err := createWorkspaceEntry(root, "src/app.ts", false); err != nil {
		t.Fatalf("create file failed: %v", err)
	}
	if st, err := os.Stat(filepath.Join(root, "src", "app.ts")); err != nil || st.IsDir() {
		t.Fatalf("expected regular file, got err=%v info=%v", err, st)
	}
	if err := createWorkspaceEntry(root, "src/components", true); err != nil {
		t.Fatalf("create dir failed: %v", err)
	}
	if st, err := os.Stat(filepath.Join(root, "src", "components")); err != nil || !st.IsDir() {
		t.Fatalf("expected directory, got err=%v info=%v", err, st)
	}

	// Duplicate creation should fail.
	if err := createWorkspaceEntry(root, "src/app.ts", false); err == nil {
		t.Fatalf("expected duplicate create to fail")
	}

	// Rename file and directory.
	if err := renameWorkspaceEntry(root, "src/app.ts", "src/main.ts"); err != nil {
		t.Fatalf("rename file failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "src", "main.ts")); err != nil {
		t.Fatalf("expected renamed file to exist: %v", err)
	}
	if err := renameWorkspaceEntry(root, "src/components", "src/ui"); err != nil {
		t.Fatalf("rename dir failed: %v", err)
	}
	if st, err := os.Stat(filepath.Join(root, "src", "ui")); err != nil || !st.IsDir() {
		t.Fatalf("expected renamed dir to exist: %v", err)
	}

	// Delete file and non-empty directory.
	if err := deleteWorkspaceEntry(root, "src/main.ts"); err != nil {
		t.Fatalf("delete file failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "src", "main.ts")); !os.IsNotExist(err) {
		t.Fatalf("expected file to be deleted, err=%v", err)
	}
	if err := deleteWorkspaceEntry(root, "src"); err != nil {
		t.Fatalf("delete dir failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "src")); !os.IsNotExist(err) {
		t.Fatalf("expected dir to be deleted, err=%v", err)
	}
}

func TestWorkspaceMutationSafetyGuards(t *testing.T) {
	root := t.TempDir()

	for _, bad := range []string{"", "/", "/absolute", ".", "..", "../escape.txt", "a/../b", ".git", ".git/config", "nested/.GIT/config"} {
		if err := createWorkspaceEntry(root, bad, false); err == nil {
			t.Fatalf("expected create(%q) to be rejected", bad)
		}
		if err := deleteWorkspaceEntry(root, bad); err == nil {
			t.Fatalf("expected delete(%q) to be rejected", bad)
		}
	}
}

func TestWorkspaceMutationRejectsSymlinks(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := createWorkspaceEntry(root, "original.txt", false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := createWorkspaceEntry(root, "link/new.txt", false); err == nil {
		t.Fatal("created a file through a symlink")
	}
	if err := renameWorkspaceEntry(root, "original.txt", "link/keep.txt"); err == nil {
		t.Fatal("renamed over a file through a symlink")
	}
	if err := deleteWorkspaceEntry(root, "link/keep.txt"); err == nil {
		t.Fatal("deleted a file through a symlink")
	}
	if contents, err := os.ReadFile(filepath.Join(outside, "keep.txt")); err != nil || string(contents) != "keep" {
		t.Fatalf("file outside workspace changed: data=%q err=%v", contents, err)
	}
}

func TestWorkspaceSearchContent(t *testing.T) {
	root := t.TempDir()

	write := func(rel string, data []byte) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("src/app.ts", []byte("  const greeting = 'Hello World';\nconst helloWorld = true;\n// 中文前缀 Hello 后缀\n"))
	write("src/util.go", []byte("package util\n\nfunc Hello() string { return \"hello\" }\n"))
	write("README.md", []byte("# Hello\nWelcome to x-chat.\n"))
	write("node_modules/pkg/index.js", []byte("const hello = 1;\n"))
	write("assets/bin.dat", []byte{0x00, 0x01, 'h', 'e', 'l', 'l', 'o', 0x00})

	// 1. Default case-insensitive substring search (ignores node_modules and binary)
	res, err := searchWorkspaceContent(context.Background(), root, "hello", WorkspaceSearchOptions{})
	if err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if res.TotalFiles != 3 || res.TotalMatches != 5 {
		t.Fatalf("unexpected counts: files=%d matches=%d (%+v)", res.TotalFiles, res.TotalMatches, res.Files)
	}

	// Verify UTF-16 offset on CJK line
	var cjkMatch *WorkspaceSearchMatch
	for _, f := range res.Files {
		if f.Path == "src/app.ts" {
			for i := range f.Matches {
				if f.Matches[i].Line == 3 {
					cjkMatch = &f.Matches[i]
				}
			}
		}
	}
	if cjkMatch == nil {
		t.Fatalf("missing CJK line match")
	}
	// "// 中文前缀 " is 8 UTF-16 code units -> Start=8, End=13
	if cjkMatch.Start != 8 || cjkMatch.End != 13 || cjkMatch.Length != 5 {
		t.Fatalf("unexpected UTF-16 offsets: %+v", cjkMatch)
	}

	// 2. Case-sensitive + whole word
	res, err = searchWorkspaceContent(context.Background(), root, "Hello", WorkspaceSearchOptions{
		CaseSensitive: true,
		WholeWord:     true,
	})
	if err != nil {
		t.Fatalf("case+word search failed: %v", err)
	}
	// Should match README.md:1, src/app.ts:1, src/app.ts:3, src/util.go:3 (NOT helloWorld)
	if res.TotalMatches != 4 {
		t.Fatalf("expected 4 whole-word case-sensitive matches, got %d (%+v)", res.TotalMatches, res.Files)
	}

	// 3. Include / Exclude globs
	res, err = searchWorkspaceContent(context.Background(), root, "hello", WorkspaceSearchOptions{
		Include: "*.ts, *.go",
		Exclude: "*.go",
	})
	if err != nil {
		t.Fatalf("glob search failed: %v", err)
	}
	if res.TotalFiles != 1 || res.Files[0].Path != "src/app.ts" {
		t.Fatalf("expected only src/app.ts, got %+v", res.Files)
	}

	// 4. Regex & invalid regex error
	res, err = searchWorkspaceContent(context.Background(), root, `func\s+Hello\(\)`, WorkspaceSearchOptions{Regex: true})
	if err != nil {
		t.Fatalf("regex search failed: %v", err)
	}
	if res.TotalFiles != 1 || res.Files[0].Path != "src/util.go" {
		t.Fatalf("expected src/util.go regex match, got %+v", res.Files)
	}
	if _, err := searchWorkspaceContent(context.Background(), root, "[invalid", WorkspaceSearchOptions{Regex: true}); err == nil || !strings.Contains(err.Error(), "正则") {
		t.Fatalf("expected invalid regex error, got %v", err)
	}
}

func TestWorkspaceSearchResolvesSymlinkedRoot(t *testing.T) {
	realRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(realRoot, "app.ts"), []byte("const needle = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkRoot := filepath.Join(t.TempDir(), "workspace")
	if err := os.Symlink(realRoot, linkRoot); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(linkRoot) })

	res, err := searchWorkspaceContent(context.Background(), linkRoot, "needle", WorkspaceSearchOptions{})
	if err != nil {
		t.Fatalf("search through symlinked root failed: %v", err)
	}
	if res.TotalFiles != 1 || res.Files[0].Path != "app.ts" {
		t.Fatalf("expected app.ts through symlinked root, got %+v", res.Files)
	}
}

func TestWorkspaceSearchSkipsSymlinks(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "inside.txt"), []byte("needle inside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("needle outside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "linked.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linked-dir")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	res, err := searchWorkspaceContent(context.Background(), root, "needle", WorkspaceSearchOptions{})
	if err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if res.TotalFiles != 1 || res.Files[0].Path != "inside.txt" {
		t.Fatalf("symlink outside the root leaked into results: %+v", res.Files)
	}
}

func TestWorkspaceSearchScanBudget(t *testing.T) {
	oldFiles, oldBytes := workspaceSearchMaxScanFiles, workspaceSearchMaxScanBytes
	workspaceSearchMaxScanFiles = 2
	workspaceSearchMaxScanBytes = 1 << 20
	defer func() {
		workspaceSearchMaxScanFiles, workspaceSearchMaxScanBytes = oldFiles, oldBytes
	}()

	root := t.TempDir()
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("needle\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	res, err := searchWorkspaceContent(context.Background(), root, "needle", WorkspaceSearchOptions{})
	if err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if !res.Truncated {
		t.Fatalf("expected scan budget to mark results truncated")
	}
	if res.TotalFiles != 2 {
		t.Fatalf("expected traversal to stop after 2 files, got %+v", res.Files)
	}
}

func TestWorkspaceReadWriteRejectsSymlinkEscape(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("top-secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(root, "inside.txt")
	if err := os.WriteFile(inside, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "escape-file.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape-dir")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(inside, filepath.Join(root, "internal-link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	// Windows cannot remove a non-empty directory through a dangling symlink
	// during TempDir cleanup, so drop the links first.
	t.Cleanup(func() {
		for _, name := range []string{"escape-file.txt", "escape-dir", "internal-link.txt"} {
			_ = os.Remove(filepath.Join(root, name))
		}
	})

	// Reading through symlinks pointing outside root must be rejected.
	if _, err := readWorkspaceFile(root, "escape-file.txt"); err == nil {
		t.Fatal("readWorkspaceFile allowed reading outside file via symlink")
	}
	if _, err := readWorkspaceFile(root, "escape-dir/secret.txt"); err == nil {
		t.Fatal("readWorkspaceFile allowed reading outside dir via symlink")
	}

	// Writing through symlinks pointing outside root must be rejected without touching target.
	if err := writeWorkspaceFile(root, "escape-file.txt", "pwned"); err == nil {
		t.Fatal("writeWorkspaceFile allowed overwriting outside file via symlink")
	}
	if err := writeWorkspaceFile(root, "escape-dir/new.txt", "pwned"); err == nil {
		t.Fatal("writeWorkspaceFile allowed creating outside file via dir symlink")
	}
	if data, err := os.ReadFile(secret); err != nil || string(data) != "top-secret\n" {
		t.Fatalf("outside secret was modified: %q %v", data, err)
	}

	// Internal files and symlinks strictly within root remain readable and writable.
	if got, err := readWorkspaceFile(root, "internal-link.txt"); err != nil || got != "hello\n" {
		t.Fatalf("expected internal symlink to remain readable, got %q err=%v", got, err)
	}
	if err := writeWorkspaceFile(root, "inside.txt", "updated\n"); err != nil {
		t.Fatalf("expected normal workspace write to succeed: %v", err)
	}
	if got, err := readWorkspaceFile(root, "inside.txt"); err != nil || got != "updated\n" {
		t.Fatalf("expected updated content, got %q err=%v", got, err)
	}
}

func findWorkspaceNodeByPath(nodes []WorkspaceNode, rel string) *WorkspaceNode {
	segments := strings.Split(rel, "/")
	list := nodes
	for i, seg := range segments {
		var found *WorkspaceNode
		for j := range list {
			if list[j].Path == seg || list[j].Title == seg {
				found = &list[j]
				break
			}
		}
		if found == nil {
			return nil
		}
		if i == len(segments)-1 {
			return found
		}
		list = found.Children
	}
	return nil
}

func TestWorkspaceTreeTruncatedDirsStayDirectories(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b", "c", "d", "e", "f")
	if err := os.MkdirAll(filepath.Join(deep, "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deep, "leaf.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deep, "inner", "x.ts"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	nodes, err := listWorkspaceTree(root)
	if err != nil {
		t.Fatalf("listWorkspaceTree: %v", err)
	}
	f := findWorkspaceNodeByPath(nodes, "a/b/c/d/e/f")
	if f == nil {
		t.Fatal("expected depth-limited directory f to remain in the tree")
	}
	if !f.IsDir || !f.Truncated || f.Children != nil {
		t.Fatalf("expected f to be an unloaded directory, got %+v", *f)
	}
	raw, err := json.Marshal(*f)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"isDir":true`) || !strings.Contains(string(raw), `"truncated":true`) {
		t.Fatalf("expected JSON to identify unloaded directory, got %s", raw)
	}

	children, err := listWorkspaceDir(root, "a/b/c/d/e/f")
	if err != nil {
		t.Fatalf("listWorkspaceDir: %v", err)
	}
	if len(children) != 2 {
		t.Fatalf("expected 2 children, got %+v", children)
	}
	inner := findWorkspaceNodeByPath(children, "inner")
	if inner == nil || !inner.IsDir || !inner.Truncated || inner.Children != nil {
		t.Fatalf("expected inner to be an unloaded directory, got %+v", inner)
	}
	if leaf := findWorkspaceNodeByPath(children, "leaf.txt"); leaf == nil || leaf.IsDir {
		t.Fatalf("expected leaf.txt to be a file, got %+v", leaf)
	}
	grandchildren, err := listWorkspaceDir(root, "a/b/c/d/e/f/inner")
	if err != nil {
		t.Fatalf("listWorkspaceDir inner: %v", err)
	}
	if x := findWorkspaceNodeByPath(grandchildren, "x.ts"); x == nil || x.IsDir {
		t.Fatalf("expected x.ts in inner, got %+v", grandchildren)
	}
}

func TestWorkspaceTreeBudgetMarksDirsTruncated(t *testing.T) {
	root := t.TempDir()
	a := filepath.Join(root, "a")
	if err := os.MkdirAll(a, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range workspaceMaxEntries {
		if err := os.WriteFile(filepath.Join(a, fmt.Sprintf("f%04d.txt", i)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b := filepath.Join(root, "b")
	if err := os.MkdirAll(b, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b, "child.ts"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	nodes, err := listWorkspaceTree(root)
	if err != nil {
		t.Fatalf("listWorkspaceTree: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("expected full root listing, got %d nodes", len(nodes))
	}
	nodeA := findWorkspaceNodeByPath(nodes, "a")
	if nodeA == nil || !nodeA.IsDir || !nodeA.Truncated || nodeA.Children != nil {
		t.Fatalf("expected a to stay an unloaded directory, got %+v", nodeA)
	}
	nodeB := findWorkspaceNodeByPath(nodes, "b")
	if nodeB == nil || !nodeB.IsDir || nodeB.Truncated || len(nodeB.Children) != 1 || nodeB.Children[0].Path != "child.ts" {
		t.Fatalf("expected sibling directory b to still be scanned, got %+v", nodeB)
	}
	children, err := listWorkspaceDir(root, "a")
	if err != nil {
		t.Fatalf("listWorkspaceDir: %v", err)
	}
	if len(children) != workspaceMaxDirEntries+1 {
		t.Fatalf("expected capped lazy directory listing of %d entries + notice, got %d", workspaceMaxDirEntries, len(children))
	}
	notice := children[len(children)-1]
	wantNotice := fmt.Sprintf("还有 %d 项未显示", workspaceMaxEntries-workspaceMaxDirEntries)
	if !notice.Notice || notice.Title != wantNotice {
		t.Fatalf("expected trailing notice %q, got %+v", wantNotice, notice)
	}
}

func TestWorkspaceListDirRejectsUnsafePaths(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "file.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(filepath.Join(root, "link")) })

	for _, rel := range []string{"", ".", "..", "../", "sub/file.txt", "link", ".git"} {
		if _, err := listWorkspaceDir(root, rel); err == nil {
			t.Fatalf("expected listWorkspaceDir(%q) to fail", rel)
		}
	}
}

func TestWorkspaceListDirGitStatusScopedToSubdir(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "Test")
	run("config", "user.email", "test@example.com")
	if err := os.MkdirAll(filepath.Join(root, "dirA"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "dirB"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dirA", "a.txt"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dirB", "b.txt"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "init")

	if err := os.WriteFile(filepath.Join(root, "dirA", "a.txt"), []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dirB", "b.txt"), []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}

	children, err := listWorkspaceDir(root, "dirA")
	if err != nil {
		t.Fatalf("listWorkspaceDir: %v", err)
	}
	a := findWorkspaceNodeByPath(children, "a.txt")
	if a == nil || a.GitStatus != "M" {
		t.Fatalf("expected dirA/a.txt to have gitStatus M, got %+v", a)
	}
}
