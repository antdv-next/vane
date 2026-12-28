// x-chat: a desktop workbench for the coding agents on your machine.
//
//	x-chat                 the desktop app (mygo window + webview)
//	x-chat serve [flags]   no window: serve the same UI over HTTP
//	x-chat relay [flags]   zero-knowledge blind WebSocket relay for remote control
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io/fs"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"

	"github.com/antdv-next/x-chat/internal/host"
	"github.com/antdv-next/x-chat/internal/sidecar"
	"github.com/antdv-next/x-chat/internal/webdist"
)

// PushEvent carries every update of the host to the pages.
var PushEvent = mygo.NewEvent[host.Push]("push")

//go:embed package.json
var packageJSON []byte

//go:embed resources/icon.png
var trayIconPNG []byte

// parseHexColor parses a 6-digit "#rrggbb" hex string into RGB bytes.
func parseHexColor(s string) (r, g, b uint8, ok bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) != 6 {
		return 0, 0, 0, false
	}
	raw, err := hex.DecodeString(s)
	if err != nil || len(raw) != 3 {
		return 0, 0, 0, false
	}
	return raw[0], raw[1], raw[2], true
}

// tintAppIconPNG recolors the white Vane mark inside the embedded app icon PNG
// while leaving the dark obsidian squircle tile, outer rim, and transparency intact.
// An empty or "#ffffff" hex color returns src unchanged.
func tintAppIconPNG(src []byte, hexColor string) []byte {
	c := strings.ToLower(strings.TrimSpace(hexColor))
	if c == "" || c == "#ffffff" {
		return src
	}
	tr, tg, tb, ok := parseHexColor(c)
	if !ok {
		return src
	}
	img, err := png.Decode(bytes.NewReader(src))
	if err != nil {
		return src
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)

	// The Vane mark sits strictly inside [190..835] x [280..760] on the 1024px icon,
	// well clear of the outer squircle glass rim, so every bright pixel inside this
	// box is an anti-aliased blend from #111215 to #ffffff.
	x0 := w * 190 / 1024
	x1 := w * 835 / 1024
	y0 := h * 280 / 1024
	y1 := h * 760 / 1024
	const (
		baseR = 17.0
		baseG = 18.0
		baseB = 21.0
	)
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			off := dst.PixOffset(x, y)
			r, g, bl, a := dst.Pix[off], dst.Pix[off+1], dst.Pix[off+2], dst.Pix[off+3]
			if a != 255 || (r <= 17 && g <= 18 && bl <= 21) {
				continue
			}
			t := ((float64(r)-baseR)/(255.0-baseR) + (float64(g)-baseG)/(255.0-baseG) + (float64(bl)-baseB)/(255.0-baseB)) / 3.0
			if t <= 0 {
				continue
			}
			if t > 1 {
				t = 1
			}
			dst.Pix[off] = uint8(math.Round(baseR + t*(float64(tr)-baseR)))
			dst.Pix[off+1] = uint8(math.Round(baseG + t*(float64(tg)-baseG)))
			dst.Pix[off+2] = uint8(math.Round(baseB + t*(float64(tb)-baseB)))
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return src
	}
	return buf.Bytes()
}

// resizeTrayIconPNG downsamples the embedded app icon to a square PNG suitable
// for system trays (Windows rejects PNGs > 256px; mygo recommends 32x32).
func resizeTrayIconPNG(src []byte, size int) []byte {
	img, err := png.Decode(bytes.NewReader(src))
	if err != nil {
		return src
	}
	b := img.Bounds()
	if b.Dx() <= size && b.Dy() <= size {
		return src
	}
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	srcW, srcH := b.Dx(), b.Dy()
	for y := 0; y < size; y++ {
		y0 := b.Min.Y + y*srcH/size
		y1 := b.Min.Y + (y+1)*srcH/size
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < size; x++ {
			x0 := b.Min.X + x*srcW/size
			x1 := b.Min.X + (x+1)*srcW/size
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var rSum, gSum, bSum, aSum, count uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					r, g, bl, a := img.At(sx, sy).RGBA()
					rSum += uint64(r)
					gSum += uint64(g)
					bSum += uint64(bl)
					aSum += uint64(a)
					count++
				}
			}
			if count == 0 || aSum == 0 {
				continue
			}
			// Convert averaged premultiplied 16-bit RGBA back to non-premultiplied 8-bit NRGBA.
			a8 := uint8((aSum / count) >> 8)
			r8 := uint8(min(255, (rSum*255+aSum/2)/aSum))
			g8 := uint8(min(255, (gSum*255+aSum/2)/aSum))
			b8 := uint8(min(255, (bSum*255+aSum/2)/aSum))
			dst.SetNRGBA(x, y, color.NRGBA{R: r8, G: g8, B: b8, A: a8})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return src
	}
	return buf.Bytes()
}

func appVersion() string {
	var metadata struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(packageJSON, &metadata); err != nil {
		log.Fatalf("读取应用版本失败: %v", err)
	}
	return metadata.Version
}

func dataDirs() (data, cache string) {
	if d := os.Getenv("X_CHAT_DATA"); d != "" {
		return d, filepath.Join(d, "cache")
	}
	cfg, err := os.UserConfigDir()
	if err != nil {
		cfg = os.TempDir()
	}
	c, err := os.UserCacheDir()
	if err != nil {
		c = os.TempDir()
	}
	return filepath.Join(cfg, "Vane"), filepath.Join(c, "Vane")
}

// legacyDirs returns the pre-rename x-chat data and cache directories. Custom
// data directories (X_CHAT_DATA) never use the legacy locations.
func legacyDirs() (data, cache string, ok bool) {
	if os.Getenv("X_CHAT_DATA") != "" {
		return "", "", false
	}
	cfg, err := os.UserConfigDir()
	if err != nil {
		cfg = os.TempDir()
	}
	c, err := os.UserCacheDir()
	if err != nil {
		c = os.TempDir()
	}
	return filepath.Join(cfg, "x-chat"), filepath.Join(c, "x-chat"), true
}

const (
	migrationDoneMarker       = ".x-chat-migration-done"
	migrationInProgressMarker = ".x-chat-migration-in-progress"
)

// dataMarkers are the paths that indicate real user data in a data directory.
// Empty directories and settings.json are deliberately excluded: host startup
// (including `mygo generate`) creates those as an empty skeleton.
var dataMarkers = []string{"index.json", "conversations", "bots", "spaces_index.json", "spaces"}

// migrateLegacyData moves pre-rename x-chat data and cache into Vane's
// directories before the host opens them. It skips `mygo generate`, which only
// runs the app to write bindings and must not touch the user's data.
func migrateLegacyData(data, cache string) error {
	if os.Getenv("MYGO_GENERATE") != "" {
		return nil
	}
	legacyData, legacyCache, ok := legacyDirs()
	if !ok {
		return nil
	}
	return migrateLegacyPair(legacyData, data, legacyCache, cache)
}

func migrateLegacyPair(legacyData, data, legacyCache, cache string) error {
	dataPending := dirExists(legacyData) && !markerExists(data, migrationDoneMarker)
	if !dataPending && dirExists(legacyData) && markerExists(data, migrationDoneMarker) &&
		hasAnyMarker(legacyData, dataMarkers) && !hasAnyMarker(data, dataMarkers) {
		// A pre-migration run (e.g. `mygo generate`) created an empty Vane
		// skeleton and the next start recorded completion without moving the
		// legacy data. Retry while legacy still holds real data and Vane has none.
		_ = os.Remove(filepath.Join(data, migrationDoneMarker))
		dataPending = true
	}
	cachePending := dirExists(legacyCache) && !markerExists(cache, migrationDoneMarker)
	if !dataPending && !cachePending {
		return nil
	}
	// An older x-chat still holds <legacy>/x-chat.lock while it runs. Take that
	// lock only when data migration is still pending, waiting briefly so an
	// exiting process during auto-update Relaunch can release it cleanly.
	var release func()
	if dataPending && dirExists(legacyData) {
		rel, alreadyDone, err := acquireLegacyLock(legacyData, data)
		if err != nil {
			return err
		}
		if alreadyDone {
			dataPending = false
		} else {
			release = rel
		}
	}
	released := false
	releaseLock := func() {
		if release != nil && !released {
			released = true
			release()
		}
	}
	defer releaseLock()

	if dataPending {
		if err := migrateLegacyDir(legacyData, data, dataMarkers, "worktrees"); err != nil {
			return fmt.Errorf("迁移旧数据目录失败：%w", err)
		}
	}
	if cachePending {
		if err := migrateLegacyDir(legacyCache, cache, []string{"sidecar", "acp-bridges"}); err != nil {
			log.Printf("Vane: 迁移旧缓存目录失败（已跳过，下次启动将重试）：%v", err)
		}
	}
	releaseLock()
	// The migration completed; drop the old lock file and any now-empty legacy
	// directory. A whole-directory rename may have moved x-chat.lock into the
	// new directory, so clean that copy too.
	_ = os.Remove(filepath.Join(legacyData, "x-chat.lock"))
	_ = os.Remove(legacyData)
	_ = os.Remove(filepath.Join(legacyCache, "x-chat.lock"))
	_ = os.Remove(legacyCache)
	_ = os.Remove(filepath.Join(data, "x-chat.lock"))
	_ = os.Remove(filepath.Join(cache, "x-chat.lock"))
	return nil
}

// migrateLegacyDir moves entries left in the pre-rename x-chat directory into
// Vane's directory. A completion marker is written only once every movable
// entry has been handled; an interrupted migration resumes on the next start
// (tracked by an in-progress marker) instead of treating partial data in the
// destination as already migrated. Entries named in keep stay in the legacy
// directory: git worktrees cannot be moved because their gitdir links and the
// absolute paths saved in sessions would break.
func migrateLegacyDir(legacy, current string, markers []string, keep ...string) error {
	if legacy == "" || current == "" || samePath(legacy, current) {
		return nil
	}
	if markerExists(current, migrationDoneMarker) {
		return nil
	}
	entries, err := os.ReadDir(legacy)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	keepSet := make(map[string]bool, len(keep))
	for _, name := range keep {
		keepSet[name] = true
	}
	var movable []string
	keepPresent := false
	for _, entry := range entries {
		name := entry.Name()
		if name == "x-chat.lock" || name == "vane.lock" ||
			name == migrationDoneMarker || name == migrationInProgressMarker {
			continue
		}
		if keepSet[name] {
			keepPresent = true
			continue
		}
		movable = append(movable, name)
	}
	inProgress := markerExists(current, migrationInProgressMarker)
	if len(movable) == 0 {
		if inProgress {
			return finishMigration(current)
		}
		if keepPresent {
			if err := os.MkdirAll(current, 0o755); err != nil {
				return err
			}
			return writeMigrationMarker(current, migrationDoneMarker)
		}
		return nil
	}
	if !inProgress && hasAnyMarker(current, markers) {
		// Vane's directory already holds live data (not a partial migration of
		// ours): leave the stale legacy directory alone and record completion
		// so later starts do not retry it.
		return writeMigrationMarker(current, migrationDoneMarker)
	}
	// Fresh destination (possibly an empty host-created skeleton or a resumed
	// migration): conflicting skeleton entries are replaced by the legacy ones.
	replaceExisting := inProgress || !hasAnyMarker(current, markers)
	// Fast path: with nothing to keep behind, move the whole directory in one
	// atomic step.
	if !inProgress && !keepPresent && !dirExists(current) {
		if err := os.MkdirAll(filepath.Dir(current), 0o755); err == nil {
			if err := renamePath(legacy, current); err == nil {
				return writeMigrationMarker(current, migrationDoneMarker)
			}
		}
	}
	if err := os.MkdirAll(current, 0o755); err != nil {
		return err
	}
	if !inProgress {
		if err := writeMigrationMarker(current, migrationInProgressMarker); err != nil {
			return err
		}
	}
	var copied []string
	for _, name := range movable {
		src := filepath.Join(legacy, name)
		dst := filepath.Join(current, name)
		wasCopied, err := moveLegacyEntry(src, dst, name, replaceExisting)
		if err != nil {
			return err
		}
		if wasCopied {
			copied = append(copied, name)
		}
	}
	if err := finishMigration(current); err != nil {
		return err
	}
	// Only now is it safe to drop the sources of copied entries (best effort).
	for _, name := range copied {
		src := filepath.Join(legacy, name)
		if err := removeAllForce(src); err != nil {
			log.Printf("Vane: 已通过复制迁移 %s，但旧路径 %s 暂无法删除（可忽略）：%v", name, src, err)
		}
	}
	return nil
}

func finishMigration(current string) error {
	if err := writeMigrationMarker(current, migrationDoneMarker); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(current, migrationInProgressMarker))
	return nil
}

func writeMigrationMarker(dir, name string) error {
	path := filepath.Join(dir, name)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte("1\n"), 0o600); err != nil {
		return err
	}
	if err := retryOnTransient(func() error { return os.Rename(tmp, path) }); err != nil {
		_ = os.Remove(tmp)
		if isFallbackRenameErr(err) {
			_ = os.Chmod(path, 0o600)
			return os.WriteFile(path, []byte("1\n"), 0o600)
		}
		return err
	}
	return nil
}

func hasAnyMarker(dir string, markers []string) bool {
	for _, marker := range markers {
		path := filepath.Join(dir, marker)
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			return true
		}
		entries, err := os.ReadDir(path)
		if err == nil && len(entries) > 0 {
			return true
		}
	}
	return false
}

func markerExists(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

func dirExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

func samePath(a, b string) bool {
	aa, err := filepath.Abs(a)
	if err != nil {
		return a == b
	}
	bb, err := filepath.Abs(b)
	if err != nil {
		return a == b
	}
	return aa == bb
}

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "relay":
			relay(os.Args[2:])
			return
		case "mcp":
			os.Exit(runMCP(os.Args[2:]))
		case "agent":
			attachParentConsoleIfNeeded()
			os.Exit(runAgentCLI(os.Args[2:], os.Stdout, os.Stderr))
		}
	}
	// `mygo generate` runs the app to write the bindings; it needs no sidecar.
	if len(sidecar.Script()) == 0 && os.Getenv("MYGO_GENERATE") == "" {
		log.Fatal("sidecar 未构建：先运行 `pnpm build:sidecar`（`pnpm dev` 与 `pnpm build` 会先构建它）")
	}
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		serve(os.Args[2:])
		return
	}
	desktop()
}

// windowBackgroundColor fills a window until its page paints, so no frame
// shows white before the web content draws the saved theme's solid background.
func windowBackgroundColor(h *host.Host) string {
	switch h.Settings().Theme {
	case "dark":
		return "#111215"
	case "light":
		return "#ffffff"
	default:
		return "light-dark(#ffffff, #111215)"
	}
}

// isDevDesktop reports whether the desktop app is running in development mode
// without an explicit X_CHAT_DATA override or MYGO_GENERATE run. Dev builds use
// an isolated data/cache directory ("Vane-dev") so a production Vane instance
// and `pnpm dev` can run side-by-side without contending on vane.lock.
func isDevDesktop() bool {
	return mygo.IsDev() && os.Getenv("X_CHAT_DATA") == "" && os.Getenv("MYGO_GENERATE") == ""
}

func devDataDirs() (data, cache string) {
	cfg, err := os.UserConfigDir()
	if err != nil {
		cfg = os.TempDir()
	}
	c, err := os.UserCacheDir()
	if err != nil {
		c = os.TempDir()
	}
	return filepath.Join(cfg, "Vane-dev"), filepath.Join(c, "Vane-dev")
}

// desktopDataDirs returns the data and cache directories for desktop runs:
//   - `mygo generate` gets an isolated temp directory so binding generation
//     never creates a skeleton in the user's data directory.
//   - Dev builds (`pnpm dev` / `go run .`) without X_CHAT_DATA use Vane-dev so
//     they can run alongside the installed production Vane app.
//   - Production builds (or explicit X_CHAT_DATA / MYGO_ENV=production) use dataDirs().
func desktopDataDirs() (data, cache string, cleanup func()) {
	if os.Getenv("MYGO_GENERATE") != "" {
		root, err := os.MkdirTemp("", "vane-generate-")
		if err != nil {
			log.Printf("Vane: 创建 generate 临时目录失败: %v", err)
			data, cache = dataDirs()
			return data, cache, func() {}
		}
		return filepath.Join(root, "data"), filepath.Join(root, "cache"), func() { _ = os.RemoveAll(root) }
	}
	if isDevDesktop() {
		data, cache = devDataDirs()
		return data, cache, func() {}
	}
	data, cache = dataDirs()
	return data, cache, func() {}
}

func desktop() {
	if !mygo.App.RequestSingleInstanceLock() {
		return // another x-chat has the window (and the data directory)
	}
	devBuild := mygo.IsDev()
	devIsolated := isDevDesktop()
	data, cache, cleanupData := desktopDataDirs()
	defer cleanupData()
	if devIsolated {
		log.Printf("Vane (Dev): 使用独立开发数据目录 data=%s cache=%s（可通过 X_CHAT_DATA 或 MYGO_ENV=production 覆盖）", data, cache)
	} else {
		if err := migrateLegacyData(data, cache); err != nil {
			log.Printf("Vane: %v", err)
			mygo.App.WhenReady(func() {
				mygo.Dialog.Error("Vane 无法启动", err.Error())
				mygo.App.Quit()
			})
			_ = mygo.App.Run()
			return
		}
	}
	releaseDataLock, locked, lockErr := acquireDataLock(data)
	if lockErr != nil || !locked {
		var msg string
		if lockErr != nil {
			msg = fmt.Sprintf("锁定数据目录失败：%v", lockErr)
		} else if pid := host.Holder(data); pid > 0 {
			msg = fmt.Sprintf("Vane 已经在运行（PID %d），请检查系统托盘、任务管理器或已打开的 Vane serve 进程", pid)
		} else {
			msg = fmt.Sprintf("Vane 已经在运行（%s 被占用），请检查系统托盘、任务管理器或已打开的 Vane serve 进程", filepath.Join(data, "vane.lock"))
		}
		log.Printf("Vane: %s", msg)
		mygo.App.WhenReady(func() {
			mygo.Dialog.Error("Vane 无法启动", msg)
			mygo.App.Quit()
		})
		_ = mygo.App.Run()
		return
	}
	var releaseDataLockOnce sync.Once
	unlockData := func() {
		releaseDataLockOnce.Do(func() {
			if releaseDataLock != nil {
				releaseDataLock()
			}
		})
	}
	defer unlockData()
	// Signed updates from the GitHub releases of mygo.config.ts: the plugin
	// checks in the background, once a day, and shows its window when there
	// is a newer version. Development builds and apps a package manager
	// installed cannot update themselves; the window says why.
	mygo.Use(updater.Plugin)
	// All desktop window/tray references are read and mutated strictly on the
	// UI main thread (via mygo.RunOnMain and mygo lifecycle callbacks), which
	// avoids AB-BA deadlocks between RPC goroutines and OnClosed callbacks.
	var win *mygo.Window
	var mainWinOpen atomic.Bool
	var tray *mygo.Tray
	var editorWin *mygo.Window
	var editorAlwaysOnTop bool
	var h *host.Host
	var iconMu sync.Mutex
	var appliedLogoColor string
	var currentAppIcon = trayIconPNG
	var currentTrayIcon = resizeTrayIconPNG(trayIconPNG, 32)
	applyDesktopAppIcon := func(logoColor string, force bool) {
		iconMu.Lock()
		if !force && logoColor == appliedLogoColor {
			iconMu.Unlock()
			return
		}
		appliedLogoColor = logoColor
		appPNG := tintAppIconPNG(trayIconPNG, logoColor)
		trayPNG := resizeTrayIconPNG(appPNG, 32)
		currentAppIcon = appPNG
		currentTrayIcon = trayPNG
		iconMu.Unlock()
		mygo.RunOnMain(func() {
			if runtime.GOOS == "darwin" {
				_ = mygo.App.Dock.SetIcon(appPNG)
			}
			if win != nil && !win.IsDestroyed() {
				_ = win.SetIcon(appPNG)
			}
			if editorWin != nil && !editorWin.IsDestroyed() {
				_ = editorWin.SetIcon(appPNG)
			}
			if tray != nil {
				_ = tray.SetIcon(trayPNG, false)
			}
		})
	}
	getCurrentIcons := func() (appPNG, trayPNG []byte, custom bool) {
		iconMu.Lock()
		defer iconMu.Unlock()
		return currentAppIcon, currentTrayIcon, appliedLogoColor != ""
	}
	var closeHostOnce sync.Once
	closeHost := func() {
		closeHostOnce.Do(func() {
			if h != nil {
				h.Close()
			}
			unlockData()
		})
	}

	openEditorWindow := func() error {
		mygo.RunOnMain(func() {
			if editorWin != nil && !editorWin.IsDestroyed() {
				if editorWin.IsMinimized() {
					editorWin.Restore()
				}
				editorWin.Show()
				editorWin.Focus()
				return
			}
			editorTitle := "代码编辑器 · Vane"
			if devBuild {
				editorTitle = "代码编辑器 · Vane (Dev)"
			}
			opts := mygo.WindowOptions{
				Title:             editorTitle,
				URL:               "/?window=editor",
				Width:             920,
				Height:            680,
				MinWidth:          480,
				MinHeight:         340,
				TitleBarStyle:     mygo.TitleBarHiddenInset,
				HideWindowButtons: runtime.GOOS != "darwin",
				AlwaysOnTop:       editorAlwaysOnTop,
				StateKey:          "workspace-editor",
				BackgroundColor:   windowBackgroundColor(h),
			}
			if runtime.GOOS == "darwin" {
				opts.TrafficLightPosition = &mygo.Point{X: 14, Y: 14}
			}
			ew := mygo.NewWindow(opts)
			editorWin = ew
			if appPNG, _, custom := getCurrentIcons(); custom && len(appPNG) > 0 {
				_ = ew.SetIcon(appPNG)
			}
			ew.OnClosed(func() {
				if editorWin == ew {
					editorWin = nil
				}
				if h != nil {
					go h.MarkEditorClosed()
				}
			})
			ew.Show()
			ew.Focus()
		})
		return nil
	}

	closeEditorWindow := func() error {
		mygo.RunOnMain(func() {
			if editorWin != nil && !editorWin.IsDestroyed() {
				editorWin.Close()
			}
		})
		return nil
	}

	focusMainWindow := func() error {
		mygo.RunOnMain(func() {
			if win != nil && !win.IsDestroyed() {
				if win.IsMinimized() {
					win.Restore()
				}
				win.Show()
				win.Focus()
				mygo.App.Focus()
				return
			}
			mainTitle := "Vane"
			if devBuild {
				mainTitle = "Vane (Dev)"
			}
			opts := mygo.WindowOptions{
				Title:         mainTitle,
				URL:           "/",
				Width:         1200,
				Height:        800,
				MinWidth:      860,
				MinHeight:     540,
				TitleBarStyle: mygo.TitleBarHiddenInset,
				// The page draws the window controls, except on macOS where the
				// traffic lights are the ones users expect (the page keeps clear of
				// them with --titlebar padding).
				HideWindowButtons: runtime.GOOS != "darwin",
				StateKey:          "main",
				BackgroundColor:   windowBackgroundColor(h),
			}
			if runtime.GOOS == "darwin" {
				opts.TrafficLightPosition = &mygo.Point{X: 18, Y: 18}
			}
			w := mygo.NewWindow(opts)
			win = w
			if appPNG, _, custom := getCurrentIcons(); custom && len(appPNG) > 0 {
				_ = w.SetIcon(appPNG)
			}
			mainWinOpen.Store(true)
			w.OnClosed(func() {
				if win == w {
					win = nil
					mainWinOpen.Store(false)
				}
				if editorWin != nil && !editorWin.IsDestroyed() {
					editorWin.Close()
				}
			})
			w.Show()
			w.Focus()
			mygo.App.Focus()
		})
		return nil
	}

	setEditorAlwaysOnTop := func(v bool) error {
		mygo.RunOnMain(func() {
			editorAlwaysOnTop = v
			if editorWin != nil && !editorWin.IsDestroyed() {
				editorWin.SetAlwaysOnTop(v)
			}
		})
		return nil
	}

	setEditorDirty := func(v bool) error {
		mygo.RunOnMain(func() {
			if editorWin != nil && !editorWin.IsDestroyed() {
				editorWin.SetDocumentEdited(v)
			}
		})
		return nil
	}

	var err error
	h, err = host.New(host.Options{
		DataDir:  data,
		CacheDir: cache,
		Version:  appVersion(),
		Mode:     "desktop",
		Push: func(p host.Push) {
			if p.Kind == "settings" && p.Settings != nil {
				applyDesktopAppIcon(p.Settings.LogoColor, false)
			}
			PushEvent.Broadcast(p)
		},
		OpenEditorWindow:     openEditorWindow,
		CloseEditorWindow:    closeEditorWindow,
		FocusMainWindow:      focusMainWindow,
		HasMainWindow:        func() bool { return mainWinOpen.Load() },
		SetEditorAlwaysOnTop: setEditorAlwaysOnTop,
		SetEditorDirty:       setEditorDirty,
		PickFolder: func(ctx context.Context) (string, error) {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:    mygo.CallerWindow(ctx),
				Title:     "选择工作目录",
				Directory: true,
			})
			if err != nil || len(paths) == 0 {
				return "", err
			}
			return paths[0], nil
		},
		PickFile: func(ctx context.Context, title string, extensions []string) (string, error) {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:  mygo.CallerWindow(ctx),
				Title:   title,
				Filters: []mygo.FileFilter{{Name: "Vane 会话迁移包", Extensions: extensions}},
			})
			if err != nil || len(paths) == 0 {
				return "", err
			}
			return paths[0], nil
		},
		SaveFile: func(ctx context.Context, title, suggestedName string, extensions []string) (string, error) {
			return mygo.Dialog.Save(mygo.SaveDialogOptions{
				Parent:      mygo.CallerWindow(ctx),
				Title:       title,
				DefaultPath: suggestedName,
				Filters:     []mygo.FileFilter{{Name: "Vane 会话迁移包", Extensions: extensions}},
			})
		},
		CheckUpdates: func() { updater.CheckForUpdates() },
		Reveal:       func(path string) error { mygo.Shell.ShowItemInFolder(path); return nil },
		OpenExternal: func(target string) error {
			return mygo.Shell.OpenExternal(target)
		},
		Notify: func(conversationID, title, subtitle, body string, sound bool) error {
			if !mygo.NotificationsSupported() {
				return nil
			}
			n := mygo.NewNotification(mygo.NotificationOptions{
				Group:    conversationID,
				Title:    title,
				Subtitle: subtitle,
				Body:     body,
				Silent:   !sound,
			})
			n.OnClick(func() {
				_ = focusMainWindow()
				if conversationID != "" {
					PushEvent.Broadcast(host.Push{Kind: "focus", ConversationID: conversationID})
				}
				n.Close()
			})
			return n.Show()
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	mygo.App.OnDidBecomeActive(func() { mygo.ClearNotifications() })
	mygo.BindAs("Host", host.NewAPI(h))
	// AgentAdmin is bound ONLY in the desktop GUI process (never on host.API,
	// never in serve mode /api/call/*, never in RemoteManager.handleRemoteRPC).
	mygo.BindAs("AgentAdmin", host.NewAgentAdmin(h))
	// Also in development builds: a plain `go build` has no embedded frontend
	// of its own, and this is what serves the page then.
	mygo.SetFrontend(webdist.FS())

	// Keep the host (and background bot scheduler) alive when the main window is closed,
	// provided the user still has a way to reopen it (system tray or macOS Dock).
	mygo.App.OnWindowAllClosed(func() {
		if tray == nil && runtime.GOOS != "darwin" {
			mygo.App.Quit()
		}
	})
	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows || win == nil || win.IsDestroyed() {
			_ = focusMainWindow()
		}
	})
	mygo.App.OnSecondInstance(func([]string, string) {
		_ = focusMainWindow()
	})

	mygo.App.WhenReady(func() {
		initialLogoColor := h.Settings().LogoColor
		if initialLogoColor != "" {
			applyDesktopAppIcon(initialLogoColor, true)
		}
		_ = focusMainWindow()
		_, trayPNG, _ := getCurrentIcons()
		trayID := "vane"
		trayTitle := "Vane"
		quitLabel := "退出 Vane"
		if devBuild {
			trayID = "vane-dev"
			trayTitle = "Vane (Dev)"
			quitLabel = "退出 Vane (Dev)"
		}
		if t, err := mygo.NewTray(mygo.TrayOptions{
			ID:      trayID,
			Icon:    trayPNG,
			ToolTip: trayTitle,
			Menu: mygo.NewMenu([]*mygo.MenuItem{
				{Label: "显示主窗口", Click: func(*mygo.MenuItem, *mygo.Window) { _ = focusMainWindow() }},
				mygo.Separator(),
				{Label: quitLabel, Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() }},
			}),
		}); err != nil {
			log.Printf("vane: 创建系统托盘失败: %v", err)
		} else {
			if runtime.GOOS == "windows" {
				t.OnClick(func() { _ = focusMainWindow() })
			}
			tray = t
		}
		if runtime.GOOS == "darwin" {
			mygo.App.SetMenu(appMenu())
		}
	})

	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		if tray != nil {
			tray.Destroy()
			tray = nil
		}
		closeHost()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
	closeHost()
}

func appMenu() *mygo.Menu {
	return mygo.NewMenu([]*mygo.MenuItem{
		{Label: "Vane", Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout},
			updater.MenuItem(),
			mygo.Separator(),
			{Role: mygo.RoleServices},
			mygo.Separator(),
			{Role: mygo.RoleHide},
			{Role: mygo.RoleHideOthers},
			{Role: mygo.RoleUnhide},
			mygo.Separator(),
			{Role: mygo.RoleQuit},
		}},
		{Role: mygo.RoleFileMenu},
		{Role: mygo.RoleEditMenu},
		{Role: mygo.RoleViewMenu},
		{Role: mygo.RoleWindowMenu},
	})
}

func serve(args []string) {
	fl := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fl.String("addr", "127.0.0.1:4311", "listen address")
	token := fl.String("token", os.Getenv("X_CHAT_TOKEN"), "access token (default: random; empty with -no-auth)")
	noAuth := fl.Bool("no-auth", false, "serve without an access token (only on trusted networks)")
	dist := fl.String("dist", "", "serve the frontend from this directory instead of the embedded one")
	remoteEnable := fl.Bool("remote", false, "enable E2EE remote control on startup")
	remoteAddr := fl.String("remote-addr", "", "E2EE remote listen address (default 0.0.0.0:4319)")
	remoteName := fl.String("remote-name", "", "display name for this machine in E2EE remote control")
	remoteMode := fl.String("remote-mode", "", "remote access mode: lan | cloudflared | custom | relay")
	remoteURL := fl.String("remote-url", "", "custom HTTPS / Tailscale URL for E2EE remote access")
	remoteWebAppURL := fl.String("remote-webapp-url", os.Getenv("X_CHAT_WEBAPP_URL"), "custom domain serving the pairing page; also used as the access endpoint unless -remote-url/-remote-relay/-remote-tunnel is given")
	remoteRelay := fl.String("remote-relay", "", "self-hosted blind relay WebSocket URL (wss://...)")
	remoteRelayToken := fl.String("remote-relay-token", "", "optional relay access token (fallback: X_CHAT_RELAY_TOKEN)")
	remoteTunnel := fl.Bool("remote-tunnel", false, "start a temporary Cloudflare Quick Tunnel on startup")
	pairNow := fl.Bool("pair", false, "enable E2EE remote control, generate a pairing code, and approve in terminal")
	_ = fl.Parse(args)

	data, cache := dataDirs()
	if err := migrateLegacyData(data, cache); err != nil {
		log.Fatalf("Vane: %v", err)
	}
	release, ok, err := acquireDataLock(data)
	if err != nil {
		log.Fatalf("数据目录不可用：%v", err)
	}
	if !ok {
		if pid := host.Holder(data); pid > 0 {
			fmt.Printf("Vane 已经在运行（pid %d），窗口在那边。\n", pid)
		} else {
			fmt.Printf("Vane 已经在运行（%s 被占用），窗口在那边。\n", filepath.Join(data, "vane.lock"))
		}
		return
	}
	defer release()
	hub := host.NewHub()
	remoteStatusCh := make(chan host.RemoteStatus, 16)
	push := func(p host.Push) {
		hub.Push(p)
		if p.Kind == "remote_status" && p.RemoteStatus != nil {
			select {
			case remoteStatusCh <- *p.RemoteStatus:
			default:
			}
		}
	}
	h, err := host.New(host.Options{DataDir: data, CacheDir: cache, Version: appVersion(), Mode: "web", Push: push})
	if err != nil {
		log.Fatal(err)
	}

	hasRemoteFlags := *remoteEnable || *pairNow || *remoteTunnel ||
		strings.TrimSpace(*remoteAddr) != "" ||
		strings.TrimSpace(*remoteName) != "" ||
		strings.TrimSpace(*remoteMode) != "" ||
		strings.TrimSpace(*remoteURL) != "" ||
		strings.TrimSpace(*remoteWebAppURL) != "" ||
		strings.TrimSpace(*remoteRelay) != "" ||
		strings.TrimSpace(*remoteRelayToken) != ""
	if hasRemoteFlags {
		_, err = h.ConfigureRemote(func(rs *host.RemoteSettings) {
			rs.Enabled = true
			if v := strings.TrimSpace(*remoteAddr); v != "" {
				rs.ListenAddr = v
			}
			if v := strings.TrimSpace(*remoteName); v != "" {
				rs.DeviceName = v
			}
			if v := strings.TrimSpace(*remoteURL); v != "" {
				rs.CustomURL = v
				if strings.TrimSpace(*remoteMode) == "" {
					rs.Mode = "custom"
				}
			}
			if v := strings.TrimSpace(*remoteWebAppURL); v != "" {
				rs.WebAppURL = v
				if strings.TrimSpace(*remoteURL) == "" && strings.TrimSpace(*remoteRelay) == "" && !*remoteTunnel && strings.TrimSpace(*remoteMode) == "" {
					rs.CustomURL = v
					rs.Mode = "custom"
				}
			}
			if v := strings.TrimSpace(*remoteRelay); v != "" {
				rs.RelayURL = v
				if tok := strings.TrimSpace(*remoteRelayToken); tok != "" {
					rs.RelayToken = tok
				} else if envTok := strings.TrimSpace(os.Getenv("X_CHAT_RELAY_TOKEN")); envTok != "" && rs.RelayToken == "" {
					rs.RelayToken = envTok
				}
				if strings.TrimSpace(*remoteMode) == "" {
					rs.Mode = "relay"
				}
			} else if tok := strings.TrimSpace(*remoteRelayToken); tok != "" {
				rs.RelayToken = tok
			}
			if *remoteTunnel {
				rs.CloudflaredEnabled = true
				if strings.TrimSpace(*remoteMode) == "" {
					rs.Mode = "cloudflared"
				}
			}
			if v := strings.TrimSpace(*remoteMode); v != "" {
				rs.Mode = strings.ToLower(v)
			}
			if rs.Mode == "" {
				rs.Mode = "lan"
			}
		})
		if err != nil {
			log.Printf("保存远程控制配置失败：%v", err)
		}
	}

	if *noAuth {
		*token = ""
	} else if *token == "" {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		*token = hex.EncodeToString(b)
	}
	var frontend fs.FS = webdist.FS()
	if *dist != "" {
		frontend = os.DirFS(*dist)
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	printServeBanner(appVersion(), ln.Addr().String(), *token, data)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if h.Remote().IsEnabled() {
		if *remoteTunnel || strings.TrimSpace(*remoteRelay) != "" {
			waitRemoteTransportReady(ctx, h.Remote(), *remoteTunnel, strings.TrimSpace(*remoteRelay) != "")
		}
		printRemoteSummary(h.Remote().Status())
		if *pairNow {
			if sess, pErr := h.Remote().StartPair(); pErr != nil {
				fmt.Printf("  ! 生成配对码失败：%v\n\n", pErr)
			} else {
				printPairSession(h.Remote().Status(), sess)
			}
		}
		go runHeadlessRemoteCLI(ctx, h.Remote(), remoteStatusCh)
	}

	srv := &http.Server{Handler: host.Handler(host.NewAPI(h), hub, frontend, *token)}
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		<-sig
		cancel()
		h.Close()
		_ = srv.Close()
	}()
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func stdinIsTTY() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func waitRemoteTransportReady(ctx context.Context, rm *host.RemoteManager, wantTunnel, wantRelay bool) {
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		st := rm.Status()
		tunnelOK := !wantTunnel || st.TunnelStatus == "running" || st.TunnelStatus == "error"
		relayOK := !wantRelay || st.RelayStatus == "connected" || st.RelayStatus == "error"
		if tunnelOK && relayOK {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func printRemoteSummary(st host.RemoteStatus) {
	color := stdoutSupportsColor()
	style := func(code, s string) string {
		if !color {
			return s
		}
		return "\x1b[" + code + "m" + s + "\x1b[0m"
	}
	green := func(s string) string { return style("32", s) }
	cyan := func(s string) string { return style("36", s) }
	bold := func(s string) string { return style("1", s) }
	dim := func(s string) string { return style("2", s) }
	yellow := func(s string) string { return style("33", s) }

	fmt.Printf("  %s  %s  %s %s\n", green("➜"), bold("E2EE Remote:"), st.DeviceName, dim("("+st.Fingerprint+")"))
	if st.Error != "" {
		fmt.Printf("     %s %s\n", yellow("Error:"), st.Error)
	} else if st.ListenAddr != "" {
		fmt.Printf("     %s %s  %s\n", dim("Listen:"), st.ListenAddr, dim(fmt.Sprintf("已授权 %d 台设备", len(st.AuthorizedClients))))
	}
	if st.TunnelURL != "" {
		fmt.Printf("     %s %s\n", dim("Tunnel:"), cyan(st.TunnelURL))
	} else if st.TunnelError != "" {
		fmt.Printf("     %s %s\n", yellow("Tunnel:"), st.TunnelError)
	}
	if st.RelayStatus == "connected" {
		fmt.Printf("     %s %s\n", dim("Relay:"), green("connected"))
	} else if st.RelayError != "" {
		fmt.Printf("     %s %s\n", yellow("Relay:"), st.RelayError)
	}
	for _, ep := range st.Endpoints {
		fmt.Printf("     %s %s  %s\n", dim("Route:"), cyan(ep.URL), dim(ep.Label))
	}
	if stdinIsTTY() {
		fmt.Printf("     %s %s\n", dim("CLI:"), dim("输入 pair 生成配对码，输入 status 查看状态"))
	}
	fmt.Println()
}

func printPairSession(st host.RemoteStatus, sess host.ActivePairSession) {
	fmt.Println("  ┌──────────────────────────────────────────────────────────")
	fmt.Printf("  │ E2EE 配对就绪 · %s (指纹 %s)\n", st.DeviceName, st.Fingerprint)
	fmt.Printf("  │ 一次性配对码: %s  (5 分钟内有效)\n", sess.Code)
	if sess.ShareURL != "" {
		fmt.Printf("  │ 配对链接:     %s\n", sess.ShareURL)
	}
	fmt.Println("  │ 在任意 Vane 桌面端或 Web 端点击「切换设备 → 添加远程机器」，粘贴上方链接即可连接。")
	fmt.Println("  └──────────────────────────────────────────────────────────")
	fmt.Println()
}

func runHeadlessRemoteCLI(ctx context.Context, rm *host.RemoteManager, statusCh <-chan host.RemoteStatus) {
	tty := stdinIsTTY()
	var (
		mu         sync.Mutex
		seenPairs  = map[string]bool{}
		activeReq  *host.PendingPair
		printReady = func(p host.PendingPair) {
			fmt.Printf("\n  [远程配对请求] 设备: %s  指纹: %s  来源: %s\n", p.Name, p.Fingerprint, p.RemoteAddr)
			if tty {
				fmt.Print("  批准此设备完全控制本机？输入 y 批准 / n 拒绝: ")
			} else {
				fmt.Println("  (非交互终端：请在 Web 端「设置 → 远程控制」中点击批准)")
			}
		}
	)

	// Watch pending pair notifications from RemoteManager.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case st := <-statusCh:
				mu.Lock()
				liveIDs := map[string]bool{}
				for _, p := range st.PendingPairs {
					liveIDs[p.ID] = true
					if !seenPairs[p.ID] {
						seenPairs[p.ID] = true
						cp := p
						if activeReq == nil {
							activeReq = &cp
						}
						printReady(cp)
					}
				}
				if activeReq != nil && !liveIDs[activeReq.ID] {
					activeReq = nil
					// Promote next waiting pending pair if any.
					for _, p := range st.PendingPairs {
						cp := p
						activeReq = &cp
						printReady(cp)
						break
					}
				}
				mu.Unlock()
			}
		}
	}()

	if !tty {
		return
	}

	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return
		}
		line := strings.ToLower(strings.TrimSpace(scanner.Text()))
		if line == "" {
			continue
		}
		mu.Lock()
		req := activeReq
		mu.Unlock()
		if req != nil {
			switch line {
			case "y", "yes":
				if err := rm.ApprovePair(req.ID); err != nil {
					fmt.Printf("  ! 批准失败：%v\n", err)
				} else {
					fmt.Printf("  ✓ 已批准 %s (%s)\n", req.Name, req.Fingerprint)
				}
				mu.Lock()
				if activeReq != nil && activeReq.ID == req.ID {
					activeReq = nil
				}
				mu.Unlock()
				continue
			case "n", "no":
				if err := rm.RejectPair(req.ID); err != nil {
					fmt.Printf("  ! 拒绝失败：%v\n", err)
				} else {
					fmt.Printf("  ✕ 已拒绝 %s (%s)\n", req.Name, req.Fingerprint)
				}
				mu.Lock()
				if activeReq != nil && activeReq.ID == req.ID {
					activeReq = nil
				}
				mu.Unlock()
				continue
			}
		}
		switch line {
		case "p", "pair":
			sess, err := rm.StartPair()
			if err != nil {
				fmt.Printf("  ! 生成配对码失败：%v\n", err)
			} else {
				printPairSession(rm.Status(), sess)
			}
		case "s", "status":
			printRemoteSummary(rm.Status())
		}
	}
}

func stdoutSupportsColor() bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	fi, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func printServeBanner(version, listenAddr, token, dataDir string) {
	color := stdoutSupportsColor()
	style := func(code, s string) string {
		if !color {
			return s
		}
		return "\x1b[" + code + "m" + s + "\x1b[0m"
	}
	green := func(s string) string { return style("32", s) }
	cyan := func(s string) string { return style("36", s) }
	bold := func(s string) string { return style("1", s) }
	boldGreen := func(s string) string { return style("1;32", s) }
	dim := func(s string) string { return style("2", s) }
	yellow := func(s string) string { return style("33", s) }

	query := ""
	if token != "" {
		query = "?token=" + token
	}
	hostPart, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		hostPart = listenAddr
		port = ""
	}
	formatURL := func(h string) string {
		if strings.Contains(h, ":") && !strings.HasPrefix(h, "[") {
			h = "[" + h + "]"
		}
		if port != "" {
			return fmt.Sprintf("http://%s:%s/%s", h, port, query)
		}
		return fmt.Sprintf("http://%s/%s", h, query)
	}

	badge := boldGreen("VANE") + " " + green("v"+version)
	status := dim("ready")
	if token == "" {
		status += " " + yellow("(no-auth)")
	}
	fmt.Printf("\n  %s  %s\n\n", badge, status)

	arrow := green("➜")
	isWildcard := hostPart == "" || hostPart == "0.0.0.0" || hostPart == "::"
	isLoopback := hostPart == "127.0.0.1" || hostPart == "::1" || hostPart == "localhost"

	if isWildcard {
		fmt.Printf("  %s  %s   %s\n", arrow, bold("Local:"), cyan(formatURL("localhost")))
		lanIPs := host.DiscoverLANIPs()
		if len(lanIPs) == 0 {
			fmt.Printf("  %s  %s %s\n", arrow, bold("Network:"), dim("未检测到局域网 IP"))
		} else {
			for _, ip := range lanIPs {
				fmt.Printf("  %s  %s %s\n", arrow, bold("Network:"), cyan(formatURL(ip)))
			}
		}
	} else if isLoopback {
		fmt.Printf("  %s  %s   %s\n", arrow, bold("Local:"), cyan(formatURL(hostPart)))
		hintPort := port
		if hintPort == "" {
			hintPort = "4311"
		}
		fmt.Printf("  %s  %s %s\n", arrow, bold("Network:"), dim(fmt.Sprintf("use -addr 0.0.0.0:%s to expose", hintPort)))
	} else {
		fmt.Printf("  %s  %s  %s\n", arrow, bold("Server:"), cyan(formatURL(hostPart)))
	}
	fmt.Printf("  %s  %s    %s\n\n", dim("➜"), dim("Data:"), dim(dataDir))
}

func relay(args []string) {
	fl := flag.NewFlagSet("relay", flag.ExitOnError)
	addr := fl.String("addr", "0.0.0.0:4312", "listen address")
	token := fl.String("token", os.Getenv("X_CHAT_RELAY_TOKEN"), "optional shared access token")
	_ = fl.Parse(args)

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	rs := host.NewRelayServer(*token)
	srv := &http.Server{Handler: rs.Handler()}
	fmt.Printf("Vane %s blind relay listening on ws://%s\n", appVersion(), ln.Addr().String())
	if *token != "" {
		fmt.Println("  auth: token required")
	} else {
		fmt.Println("  auth: open (all payloads stay E2EE between host and client)")
	}
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		<-sig
		_ = srv.Close()
	}()
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
