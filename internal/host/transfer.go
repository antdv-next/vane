package host

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// A conversation transfer package is a zip file. The manifest only carries the
// small fields needed by the import picker; prose and tool output stay in one
// file per conversation and are read only for the entries the user selected.
//
//	manifest.json
//	conversations/<source-id>.json
//
// Importing always creates new local conversation IDs. x-chat's files contain
// the visible transcript, not the Agent's native session, so "continue" after
// import is a new Agent session seeded with the same bounded history summary
// used by handoff/fork. It never pretends to restore a native ACP session.
const (
	transferFormat             = "xchat.conversation-transfer"
	transferFormatVersion      = 1
	transferChunkBytes         = 512 << 10
	transferUploadLimit        = int64(8) << 30
	transferConversationLimit  = int64(512) << 20
	transferManifestLimit      = int64(64) << 20
	transferMaxEntries         = 100000
	transferUploadNameFallback = "conversations.xchat"
)

// transferMaxPackageBytes bounds exported packages so an archive can always be
// imported again (import rejects files above transferUploadLimit). It is a
// variable so tests can exercise the limit with small fixtures.
var transferMaxPackageBytes = transferUploadLimit

var transferSafeID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// TransferFeatures tells the page which file transport it should use. Native
// file dialogs win on a local desktop; the browser upload/download path also
// works through remote control.
type TransferFeatures struct {
	NativeFiles bool `json:"nativeFiles"`
}

// TransferCandidate is one exportable x-chat conversation in the settings
// picker. It is intentionally only metadata: the transcript stays on disk.
type TransferCandidate struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	AgentID        string `json:"agentId"`
	AgentName      string `json:"agentName"`
	Cwd            string `json:"cwd,omitempty"`
	Preview        string `json:"preview,omitempty"`
	CreatedAt      int64  `json:"createdAt"`
	UpdatedAt      int64  `json:"updatedAt"`
	Bytes          int64  `json:"bytes"`
	Archived       bool   `json:"archived,omitempty"`
	BotName        string `json:"botName,omitempty"`
	AgentAvailable bool   `json:"agentAvailable"`
	Exportable     bool   `json:"exportable"`
	Reason         string `json:"reason,omitempty"`
}

// TransferConversationSummary is the manifest row shown by the import picker.
// It contains no transcript text beyond the sidebar-sized preview.
type TransferConversationSummary struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	AgentID        string `json:"agentId"`
	AgentName      string `json:"agentName"`
	Cwd            string `json:"cwd,omitempty"`
	Preview        string `json:"preview,omitempty"`
	CreatedAt      int64  `json:"createdAt"`
	UpdatedAt      int64  `json:"updatedAt"`
	Bytes          int64  `json:"bytes"`
	EventCount     int    `json:"eventCount"`
	TurnCount      int    `json:"turnCount"`
	Archived       bool   `json:"archived,omitempty"`
	BotName        string `json:"botName,omitempty"`
	AgentAvailable bool   `json:"agentAvailable"`
	CwdAvailable   bool   `json:"cwdAvailable"`
}

// TransferInspection is a validated (but not yet imported) package index.
type TransferInspection struct {
	Token         string                        `json:"token"`
	Name          string                        `json:"name"`
	Size          int64                         `json:"size"`
	ExportedAt    int64                         `json:"exportedAt"`
	AppVersion    string                        `json:"appVersion"`
	Conversations []TransferConversationSummary `json:"conversations"`
}

// TransferImportRequest selects package entries to import. CwdMap maps a
// source working directory to a directory on this machine; only mapped or
// already-existing source directories are used.
type TransferImportRequest struct {
	Token    string            `json:"token"`
	IDs      []string          `json:"ids"`
	Continue bool              `json:"continue"`
	CwdMap   map[string]string `json:"cwdMap,omitempty"`
}

// TransferExportRequest selects local conversations to export either into a
// .xchat zip archive (target "" or "zip") or directly into a local Agent's
// native session store ("claude-code", "codex", "pi", "oh-my-pi", "codebuddy",
// "qoder", "command-code").
type TransferExportRequest struct {
	IDs    []string `json:"ids"`
	Target string   `json:"target,omitempty"`
}

// TransferExportedSession reports one conversation written directly into a
// local Agent's native session store (such as Claude Code or Codex).
type TransferExportedSession struct {
	SourceID        string `json:"sourceId"`
	Title           string `json:"title"`
	TargetAgentID   string `json:"targetAgentId"`
	TargetAgentName string `json:"targetAgentName"`
	NativeSessionID string `json:"nativeSessionId"`
	Path            string `json:"path"`
	Cwd             string `json:"cwd,omitempty"`
	ResumeCommand   string `json:"resumeCommand,omitempty"`
}

// TransferFailure reports one selected conversation that could not be
// transferred. Other conversations in the same job may still have succeeded.
type TransferFailure struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	Error string `json:"error"`
}

// TransferJob is a background import or export. Progress is also pushed as
// kind "transfer" so the settings pane can be closed and reopened safely.
type TransferJob struct {
	ID               string                    `json:"id"`
	Kind             string                    `json:"kind"`             // import | export
	Source           string                    `json:"source,omitempty"` // zip | agent
	Target           string                    `json:"target,omitempty"` // zip | claude-code | codex
	Status           string                    `json:"status"`           // running | done | cancelled | error
	Completed        int                       `json:"completed"`
	Total            int                       `json:"total"`
	Percent          int                       `json:"percent"`
	Current          string                    `json:"current,omitempty"`
	Message          string                    `json:"message,omitempty"`
	Error            string                    `json:"error,omitempty"`
	StartedAt        int64                     `json:"startedAt"`
	UpdatedAt        int64                     `json:"updatedAt"`
	ImportedIDs      []string                  `json:"importedIds,omitempty"`
	ImportedTitles   []string                  `json:"importedTitles,omitempty"`
	ExportedSessions []TransferExportedSession `json:"exportedSessions,omitempty"`
	Failures         []TransferFailure         `json:"failures,omitempty"`
	DownloadToken    string                    `json:"downloadToken,omitempty"`
	FileName         string                    `json:"fileName,omitempty"`
	FileSize         int64                     `json:"fileSize,omitempty"`
}

// TransferPreviewMessage is one short line of a lazily opened transcript
// preview. The full conversation is never rendered inside the settings list.
type TransferPreviewMessage struct {
	Role      string   `json:"role"` // user | assistant
	AgentName string   `json:"agentName,omitempty"`
	Text      string   `json:"text"`
	Thinking  string   `json:"thinking,omitempty"`
	Tools     []string `json:"tools,omitempty"`
}

// TransferPreview is the small preview dialog for a selected package entry or
// local export candidate.
type TransferPreview struct {
	ID            string                   `json:"id"`
	Title         string                   `json:"title"`
	AgentID       string                   `json:"agentId"`
	AgentName     string                   `json:"agentName"`
	Cwd           string                   `json:"cwd,omitempty"`
	TurnCount     int                      `json:"turnCount"`
	Messages      []TransferPreviewMessage `json:"messages"`
	Truncated     bool                     `json:"truncated,omitempty"`
	SourceName    string                   `json:"sourceName,omitempty"`
	ResumeCommand string                   `json:"resumeCommand,omitempty"`
	SourcePath    string                   `json:"sourcePath,omitempty"`
}

// TransferPreviewRequest identifies one preview source. Package requests use
// the inspected token; local requests read only from the current store.
type TransferPreviewRequest struct {
	Token          string `json:"token,omitempty"`
	ConversationID string `json:"conversationId"`
	Package        bool   `json:"package"`
}

// TransferChunk is one base64 chunk of an export archive. The browser path
// uses it because it works identically on a local server and through remote
// control, whose RPC frames are JSON.
type TransferChunk struct {
	Data string `json:"data"`
	Size int64  `json:"size"`
	EOF  bool   `json:"eof"`
}

// TransferArchiveInfo describes a finished export archive held in the temp
// area until it is saved or downloaded.
type TransferArchiveInfo struct {
	Token    string `json:"token"`
	FileName string `json:"fileName"`
	Size     int64  `json:"size"`
}

type transferManifest struct {
	Format        string                  `json:"format"`
	Version       int                     `json:"version"`
	BundleID      string                  `json:"bundleId"`
	ExportedAt    int64                   `json:"exportedAt"`
	AppVersion    string                  `json:"appVersion"`
	Conversations []transferManifestEntry `json:"conversations"`
}

type transferManifestEntry struct {
	ID         string `json:"id"`
	Path       string `json:"path"`
	SHA256     string `json:"sha256"`
	Title      string `json:"title"`
	AgentID    string `json:"agentId"`
	AgentName  string `json:"agentName"`
	Cwd        string `json:"cwd,omitempty"`
	Preview    string `json:"preview,omitempty"`
	CreatedAt  int64  `json:"createdAt"`
	UpdatedAt  int64  `json:"updatedAt"`
	Bytes      int64  `json:"bytes"`
	EventCount int    `json:"eventCount"`
	TurnCount  int    `json:"turnCount"`
	Archived   bool   `json:"archived,omitempty"`
	BotName    string `json:"botName,omitempty"`
}

type transferConversationFile struct {
	Meta   Meta    `json:"meta"`
	Events []Event `json:"events"`
}

type transferUpload struct {
	name    string
	path    string
	size    int64
	written int64
}

type transferSource struct {
	name  string
	path  string
	size  int64
	owned bool
}

type transferArchive struct {
	path string
	name string
	size int64
}

type transferJobState struct {
	job    TransferJob
	cancel context.CancelFunc
}

type transferManager struct {
	h *Host

	mu               sync.Mutex
	dir              string
	uploads          map[string]*transferUpload
	sources          map[string]*transferSource
	sourceUses       map[string]int
	sourceDeletes    map[string]string
	archives         map[string]*transferArchive
	archiveUses      map[string]int
	archiveDeletes   map[string]string
	externalSessions map[string]externalSessionRef
	jobs             map[string]*transferJobState
	jobOrder         []string
	wg               sync.WaitGroup
	closed           bool
}

func newTransferManager(h *Host) *transferManager {
	base := strings.TrimSpace(h.opts.CacheDir)
	if base == "" {
		base = strings.TrimSpace(h.opts.DataDir)
	}
	if base == "" {
		base = filepath.Join(os.TempDir(), "x-chat")
	}
	dir := filepath.Join(base, "transfer")
	// Transfer temp files are disposable and jobs do not survive a restart.
	// Clearing the dedicated directory keeps interrupted large exports from
	// accumulating forever.
	_ = os.RemoveAll(dir)
	_ = os.MkdirAll(dir, 0o700)
	return &transferManager{
		h:                h,
		dir:              dir,
		uploads:          map[string]*transferUpload{},
		sources:          map[string]*transferSource{},
		sourceUses:       map[string]int{},
		sourceDeletes:    map[string]string{},
		archives:         map[string]*transferArchive{},
		archiveUses:      map[string]int{},
		archiveDeletes:   map[string]string{},
		externalSessions: map[string]externalSessionRef{},
		jobs:             map[string]*transferJobState{},
	}
}

func (m *transferManager) close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	for _, st := range m.jobs {
		if st.job.Status == "running" && st.cancel != nil {
			st.cancel()
		}
	}
	m.mu.Unlock()
	m.wg.Wait()
	_ = os.RemoveAll(m.dir)
}

func transferToken() string {
	return newID()
}

func transferFileName(ids []string, titles []string) string {
	if len(ids) == 1 && len(titles) > 0 {
		s := strings.Map(func(r rune) rune {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
				return r
			case r >= 0x4e00 && r <= 0x9fff:
				return r
			default:
				return '-'
			}
		}, strings.TrimSpace(titles[0]))
		s = strings.Trim(s, "-")
		if len([]rune(s)) > 48 {
			s = string([]rune(s)[:48])
		}
		if s != "" {
			return "x-chat-" + s + ".xchat"
		}
	}
	return "x-chat-sessions-" + time.Now().Format("20060102-150405") + ".xchat"
}

func cloneTransferJob(j TransferJob) TransferJob {
	out := j
	out.ImportedIDs = append([]string(nil), j.ImportedIDs...)
	out.ImportedTitles = append([]string(nil), j.ImportedTitles...)
	out.ExportedSessions = append([]TransferExportedSession(nil), j.ExportedSessions...)
	out.Failures = append([]TransferFailure(nil), j.Failures...)
	return out
}

func (m *transferManager) listJobs() []TransferJob {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]TransferJob, 0, len(m.jobOrder))
	for i := len(m.jobOrder) - 1; i >= 0; i-- {
		if st := m.jobs[m.jobOrder[i]]; st != nil {
			out = append(out, cloneTransferJob(st.job))
		}
	}
	return out
}

func (m *transferManager) job(id string) (TransferJob, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.jobs[id]
	if !ok {
		return TransferJob{}, false
	}
	return cloneTransferJob(st.job), true
}

func (m *transferManager) beginJob(kind string, total int, message string) (string, context.Context) {
	ctx, cancel := context.WithCancel(context.Background())
	id := newID()
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		cancel()
		return "", nil
	}
	j := TransferJob{
		ID:        id,
		Kind:      kind,
		Status:    "running",
		Total:     total,
		Message:   message,
		StartedAt: now(),
		UpdatedAt: now(),
	}
	m.jobs[id] = &transferJobState{job: j, cancel: cancel}
	m.jobOrder = append(m.jobOrder, id)
	// Keep a bounded in-memory job history and release the temp archives of
	// evicted jobs so they cannot become unreachable disk leaks.
	var evictedCancels []context.CancelFunc
	var evictedArchives []string
	for len(m.jobOrder) > 40 {
		oldest := m.jobOrder[0]
		m.jobOrder = m.jobOrder[1:]
		st := m.jobs[oldest]
		delete(m.jobs, oldest)
		if st == nil {
			continue
		}
		if st.job.Status == "running" && st.cancel != nil {
			evictedCancels = append(evictedCancels, st.cancel)
		}
		if token := st.job.DownloadToken; token != "" {
			if ar := m.archives[token]; ar != nil {
				delete(m.archives, token)
				if ar.path != "" {
					if m.archiveUses[token] > 0 {
						m.archiveDeletes[token] = ar.path
					} else {
						evictedArchives = append(evictedArchives, ar.path)
					}
				}
			}
		}
	}
	m.wg.Add(1)
	m.mu.Unlock()
	for _, cancel := range evictedCancels {
		cancel()
	}
	for _, path := range evictedArchives {
		if path != "" {
			_ = os.Remove(path)
		}
	}
	return id, ctx
}

func (m *transferManager) pushJob(job TransferJob) {
	if m.h != nil && m.h.opts.Push != nil {
		m.h.opts.Push(Push{Kind: "transfer", Transfer: &job})
	}
}

func (m *transferManager) updateJob(id string, fn func(*TransferJob), push bool) {
	m.mu.Lock()
	st, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return
	}
	fn(&st.job)
	st.job.UpdatedAt = now()
	job := cloneTransferJob(st.job)
	m.mu.Unlock()
	if push {
		m.pushJob(job)
	}
}

func (m *transferManager) failJob(id, message string) {
	m.updateJob(id, func(j *TransferJob) {
		j.Status = "error"
		j.Error = message
		j.Message = message
		j.Current = ""
	}, true)
}

func (m *transferManager) finishCancelled(id, message string) {
	m.updateJob(id, func(j *TransferJob) {
		j.Status = "cancelled"
		j.Message = message
		j.Error = ""
		j.Current = ""
	}, true)
}

func (m *transferManager) cancel(id string) error {
	m.mu.Lock()
	st, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return errors.New("迁移任务不存在")
	}
	if st.job.Status != "running" {
		m.mu.Unlock()
		return errors.New("迁移任务已经结束")
	}
	cancel := st.cancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

func (m *transferManager) registerSource(path, name string, owned bool, size int64) (TransferInspection, error) {
	if !owned {
		st, err := os.Stat(path)
		if err != nil {
			return TransferInspection{}, fmt.Errorf("读取迁移文件失败：%w", err)
		}
		if !st.Mode().IsRegular() {
			return TransferInspection{}, errors.New("请选择 .xchat 会话迁移文件")
		}
		size = st.Size()
	}
	if size <= 0 || size > transferUploadLimit {
		return TransferInspection{}, fmt.Errorf("迁移文件大小需要在 1 字节到 %s 之间", formatTransferBytes(transferUploadLimit))
	}
	inspection, err := m.h.inspectTransferPackage(path, name, size)
	if err != nil {
		if owned {
			_ = os.Remove(path)
		}
		return TransferInspection{}, err
	}
	token := transferToken()
	inspection.Token = token
	m.mu.Lock()
	m.sources[token] = &transferSource{name: name, path: path, size: size, owned: owned}
	m.mu.Unlock()
	return inspection, nil
}

func formatTransferBytes(n int64) string {
	const unit = int64(1024)
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	v := float64(n)
	i := -1
	for v >= float64(unit) && i < len(units)-1 {
		v /= float64(unit)
		i++
	}
	if i < 0 {
		i = 0
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}

func (m *transferManager) beginUpload(name string, size int64) (string, error) {
	if size <= 0 || size > transferUploadLimit {
		return "", fmt.Errorf("迁移文件大小需要在 1 字节到 %s 之间", formatTransferBytes(transferUploadLimit))
	}
	name = filepath.Base(strings.TrimSpace(name))
	if name == "" || name == "." || name == string(filepath.Separator) {
		name = transferUploadNameFallback
	}
	id := transferToken()
	path := filepath.Join(m.dir, id+".upload")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", fmt.Errorf("创建迁移文件缓存失败：%w", err)
	}
	_ = f.Close()
	m.mu.Lock()
	m.uploads[id] = &transferUpload{name: name, path: path, size: size}
	m.mu.Unlock()
	return id, nil
}

func (m *transferManager) writeUpload(id string, offset int64, data string) error {
	if len(data) > base64.StdEncoding.EncodedLen(transferChunkBytes) {
		return fmt.Errorf("上传分片大小必须在 1 字节到 %d 字节之间", transferChunkBytes)
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return errors.New("上传内容不是有效的文件数据")
	}
	if len(raw) > transferChunkBytes || len(raw) == 0 {
		return fmt.Errorf("上传分片大小必须在 1 字节到 %d 字节之间", transferChunkBytes)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	up := m.uploads[id]
	if up == nil {
		return errors.New("上传会话不存在或已经结束")
	}
	if offset != up.written {
		return errors.New("上传分片顺序不正确")
	}
	if up.written+int64(len(raw)) > up.size {
		return errors.New("上传内容超过了声明的文件大小")
	}
	f, err := os.OpenFile(up.path, os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("写入迁移文件失败：%w", err)
	}
	n, werr := f.WriteAt(raw, offset)
	cerr := f.Close()
	if werr != nil {
		return fmt.Errorf("写入迁移文件失败：%w", werr)
	}
	if cerr != nil {
		return fmt.Errorf("写入迁移文件失败：%w", cerr)
	}
	up.written += int64(n)
	return nil
}

func (m *transferManager) finishUpload(id string) (TransferInspection, error) {
	m.mu.Lock()
	up := m.uploads[id]
	if up == nil {
		m.mu.Unlock()
		return TransferInspection{}, errors.New("上传会话不存在或已经结束")
	}
	if up.written != up.size {
		have := up.written
		m.mu.Unlock()
		return TransferInspection{}, fmt.Errorf("迁移文件还没有上传完整（%d/%d 字节）", have, up.size)
	}
	delete(m.uploads, id)
	m.mu.Unlock()
	inspection, err := m.h.inspectTransferPackage(up.path, up.name, up.size)
	if err != nil {
		_ = os.Remove(up.path)
		return TransferInspection{}, err
	}
	token := transferToken()
	inspection.Token = token
	m.mu.Lock()
	m.sources[token] = &transferSource{name: up.name, path: up.path, size: up.size, owned: true}
	m.mu.Unlock()
	return inspection, nil
}

func (m *transferManager) source(token string) (transferSource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	src := m.sources[token]
	if src == nil {
		return transferSource{}, errors.New("迁移文件已失效，请重新选择")
	}
	return *src, nil
}

// acquireSource pins a source while an import job reads it. Discarding the
// source during the job removes it from the picker immediately but defers
// deleting its owned temp file until the job releases it.
func (m *transferManager) acquireSource(token string) (transferSource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	src := m.sources[token]
	if src == nil {
		return transferSource{}, errors.New("迁移文件已失效，请重新选择")
	}
	m.sourceUses[token]++
	return *src, nil
}

func (m *transferManager) releaseSourceUse(token string) {
	var removePath string
	m.mu.Lock()
	if m.sourceUses[token] > 0 {
		m.sourceUses[token]--
		if m.sourceUses[token] == 0 {
			delete(m.sourceUses, token)
			if path, ok := m.sourceDeletes[token]; ok {
				delete(m.sourceDeletes, token)
				removePath = path
			}
		}
	}
	m.mu.Unlock()
	if removePath != "" {
		_ = os.Remove(removePath)
	}
}

func (m *transferManager) archive(token string) (transferArchive, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.archives[token]
	if a == nil {
		return transferArchive{}, errors.New("导出文件已失效，请重新导出")
	}
	return *a, nil
}

// acquireArchive pins an export archive while it is being read or saved so
// concurrent discard/eviction defers removing its temp file until done.
func (m *transferManager) acquireArchive(token string) (transferArchive, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.archives[token]
	if a == nil {
		return transferArchive{}, errors.New("导出文件已失效，请重新导出")
	}
	m.archiveUses[token]++
	return *a, nil
}

func (m *transferManager) releaseArchiveUse(token string) {
	var removePath string
	m.mu.Lock()
	if m.archiveUses[token] > 0 {
		m.archiveUses[token]--
		if m.archiveUses[token] == 0 {
			delete(m.archiveUses, token)
			if path, ok := m.archiveDeletes[token]; ok {
				delete(m.archiveDeletes, token)
				removePath = path
			}
		}
	}
	m.mu.Unlock()
	if removePath != "" {
		_ = os.Remove(removePath)
	}
}

func (a *API) TransferFeatures() TransferFeatures {
	h := a.h
	return TransferFeatures{NativeFiles: h.opts.PickFile != nil && h.opts.SaveFile != nil}
}

// ListTransferCandidates returns sidebar metadata for every persistent chat.
// Space sessions are intentionally not part of v1.
func (a *API) ListTransferCandidates() ([]TransferCandidate, error) {
	h := a.h
	if h.store == nil {
		return []TransferCandidate{}, nil
	}
	avail := h.transferAgentAvailability()
	metas := h.store.list()
	out := make([]TransferCandidate, 0, len(metas))
	for _, m := range metas {
		c := TransferCandidate{
			ID:             m.ID,
			Title:          m.Title,
			AgentID:        m.AgentID,
			AgentName:      m.AgentName,
			Cwd:            m.Cwd,
			Preview:        m.Preview,
			CreatedAt:      m.CreatedAt,
			UpdatedAt:      m.UpdatedAt,
			Archived:       m.Archived,
			BotName:        m.BotName,
			AgentAvailable: avail[m.AgentID],
			Exportable:     true,
		}
		if strings.TrimSpace(c.Title) == "" {
			c.Title = "未命名对话"
		}
		if h.transferConversationBusy(m.ID) {
			c.Exportable = false
			c.Reason = "当前回合仍在运行，请先结束或停止"
		}
		if st, err := os.Stat(h.store.path(m.ID)); err == nil {
			c.Bytes = st.Size()
		}
		out = append(out, c)
	}
	return out, nil
}

func (h *Host) transferAgentAvailability() map[string]bool {
	out := map[string]bool{}
	for _, a := range h.agents() {
		out[a.ID] = a.Available
	}
	return out
}

// transferConversationBusy reports whether a turn is running or has been
// accepted but has not reached the live running state yet. Export takes a
// point-in-time snapshot, so it must not race with a send that is about to
// append a user_message and collect its reply.
func (h *Host) transferConversationBusy(id string) bool {
	h.liveMu.Lock()
	defer h.liveMu.Unlock()
	if h.sending[id] {
		return true
	}
	if l := h.lives[id]; l != nil && (l.state.Status == "running" || l.pendingSteer != nil) {
		return true
	}
	return false
}

func (a *API) PickTransferFile(ctx context.Context) (TransferInspection, error) {
	h := a.h
	if h.opts.PickFile == nil {
		return TransferInspection{}, errors.New("当前环境不支持系统文件对话框，请使用页面上的上传按钮")
	}
	path, err := h.opts.PickFile(ctx, "选择 Vane 会话迁移文件", []string{".xchat"})
	if err != nil {
		return TransferInspection{}, err
	}
	if strings.TrimSpace(path) == "" {
		// The native dialog was cancelled. Returning the zero value lets the
		// page stay on its current screen without treating cancel as an error.
		return TransferInspection{}, nil
	}
	st, err := os.Stat(path)
	if err != nil {
		return TransferInspection{}, fmt.Errorf("读取迁移文件失败：%w", err)
	}
	if !st.Mode().IsRegular() {
		return TransferInspection{}, errors.New("请选择 .xchat 迁移文件")
	}
	return h.transferManager().registerSource(path, filepath.Base(path), false, st.Size())
}

func (a *API) BeginTransferUpload(name string, size int64) (string, error) {
	return a.h.transferManager().beginUpload(name, size)
}

func (a *API) WriteTransferUpload(id string, offset int64, data string) error {
	return a.h.transferManager().writeUpload(id, offset, data)
}

func (a *API) FinishTransferUpload(id string) (TransferInspection, error) {
	return a.h.transferManager().finishUpload(id)
}

func (a *API) ListTransferJobs() []TransferJob {
	return a.h.transferManager().listJobs()
}

func (a *API) CancelTransferJob(id string) error {
	return a.h.transferManager().cancel(id)
}

// PreviewTransferConversation loads one short preview. It is never called by
// the selection list itself; the full conversation is not sent to the page.
func (a *API) PreviewTransferConversation(req TransferPreviewRequest) (TransferPreview, error) {
	h := a.h
	if req.ConversationID == "" {
		return TransferPreview{}, errors.New("缺少对话 ID")
	}
	var m Meta
	var events []Event
	if req.Package {
		tm := h.transferManager()
		src, err := tm.acquireSource(req.Token)
		if err != nil {
			return TransferPreview{}, err
		}
		defer tm.releaseSourceUse(req.Token)
		zr, err := zip.OpenReader(src.path)
		if err != nil {
			return TransferPreview{}, fmt.Errorf("打开迁移文件失败：%w", err)
		}
		defer zr.Close()
		manifest, err := readTransferManifest(zr)
		if err != nil {
			return TransferPreview{}, err
		}
		entry, ok := findTransferEntry(manifest, req.ConversationID)
		if !ok {
			return TransferPreview{}, errors.New("迁移包里找不到这条对话")
		}
		conv, err := readTransferConversation(zr, entry)
		if err != nil {
			return TransferPreview{}, err
		}
		m, events = conv.Meta, conv.Events
	} else {
		var ok bool
		m, ok = h.store.meta(req.ConversationID)
		if !ok {
			return TransferPreview{}, errors.New("对话不存在")
		}
		events = h.store.transcript(req.ConversationID)
	}
	preview := previewTransferConversation(m, events)
	if !req.Package && m.AcpSessionID != "" {
		preview.ResumeCommand = buildAgentResumeCommand(m.AgentID, m.AcpSessionID, "", preview.Cwd)
	}
	return preview, nil
}

// StartTransferImport validates the request, then imports the selected entries
// in the background. Every entry is written independently, so a corrupt entry
// cannot leave a half-written conversation behind.
func (a *API) StartTransferImport(req TransferImportRequest) (TransferJob, error) {
	h := a.h
	tm := h.transferManager()
	src, err := tm.acquireSource(req.Token)
	if err != nil {
		return TransferJob{}, err
	}
	acquired := true
	defer func() {
		if acquired {
			tm.releaseSourceUse(req.Token)
		}
	}()
	if len(req.IDs) == 0 {
		return TransferJob{}, errors.New("请至少勾选一条要导入的对话")
	}
	ids, err := uniqueTransferIDs(req.IDs)
	if err != nil {
		return TransferJob{}, err
	}
	zr, err := zip.OpenReader(src.path)
	if err != nil {
		return TransferJob{}, fmt.Errorf("打开迁移文件失败：%w", err)
	}
	manifest, merr := readTransferManifest(zr)
	_ = zr.Close()
	if merr != nil {
		return TransferJob{}, merr
	}
	for _, id := range ids {
		if _, ok := findTransferEntry(manifest, id); !ok {
			return TransferJob{}, fmt.Errorf("迁移包里找不到对话 %s", id)
		}
	}
	jobID, ctx := tm.beginJob("import", len(ids), "准备导入")
	if jobID == "" {
		return TransferJob{}, errors.New("应用正在退出，无法开始导入")
	}
	acquired = false
	go h.runTransferImport(ctx, jobID, src.path, manifest, ids, req)
	job, _ := tm.job(jobID)
	return job, nil
}

func uniqueTransferIDs(ids []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			return nil, errors.New("勾选的对话 ID 为空")
		}
		if !transferSafeID.MatchString(id) {
			return nil, errors.New("勾选的对话 ID 格式不正确")
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

// StartTransferExport validates the selected IDs and packages them in the
// background. Idle conversations are snapshotted one at a time, so selecting
// a large history never requires building one giant intermediate array.
func (a *API) StartTransferExport(req TransferExportRequest) (TransferJob, error) {
	h := a.h
	if len(req.IDs) == 0 {
		return TransferJob{}, errors.New("请至少勾选一条要导出的对话")
	}
	target := strings.ToLower(strings.TrimSpace(req.Target))
	if target == "" {
		target = "zip"
	}
	switch target {
	case "zip", "claude-code", "codex", "pi", "oh-my-pi", "codebuddy", "qoder", "command-code":
	default:
		return TransferJob{}, fmt.Errorf("不支持的导出目标：%s", req.Target)
	}
	ids, err := uniqueTransferIDs(req.IDs)
	if err != nil {
		return TransferJob{}, err
	}
	for _, id := range ids {
		m, ok := h.store.meta(id)
		if !ok {
			return TransferJob{}, fmt.Errorf("对话不存在：%s", id)
		}
		if m.Ephemeral {
			return TransferJob{}, errors.New("旁聊会话仅存在于内存，不能导出")
		}
		if h.transferConversationBusy(id) {
			return TransferJob{}, fmt.Errorf("“%s”当前回合仍在运行，请先结束或停止后再导出", m.Title)
		}
	}
	tm := h.transferManager()
	jobID, ctx := tm.beginJob("export", len(ids), "准备导出")
	if jobID == "" {
		return TransferJob{}, errors.New("应用正在退出，无法开始导出")
	}
	tm.updateJob(jobID, func(j *TransferJob) {
		j.Target = target
	}, false)
	if target == "zip" {
		go h.runTransferExport(ctx, jobID, ids)
	} else {
		go h.runTransferExportToAgent(ctx, jobID, ids, target)
	}
	job, _ := tm.job(jobID)
	return job, nil
}

func (h *Host) runTransferImport(ctx context.Context, jobID, sourcePath string, manifest transferManifest, ids []string, req TransferImportRequest) {
	tm := h.transferManager()
	defer tm.wg.Done()
	defer tm.releaseSourceUse(req.Token)
	zr, err := zip.OpenReader(sourcePath)
	if err != nil {
		tm.failJob(jobID, "打开迁移文件失败："+err.Error())
		return
	}
	defer zr.Close()

	importedIDs := []string{}
	importedTitles := []string{}
	failures := []TransferFailure{}
	for i, id := range ids {
		if ctx.Err() != nil {
			tm.updateJob(jobID, func(j *TransferJob) {
				j.ImportedIDs = append([]string(nil), importedIDs...)
				j.ImportedTitles = append([]string(nil), importedTitles...)
				j.Failures = append([]TransferFailure(nil), failures...)
			}, false)
			tm.finishCancelled(jobID, fmt.Sprintf("已取消，已导入的 %d 条会话仍然保留", len(importedIDs)))
			return
		}
		entry, _ := findTransferEntry(manifest, id)
		title := entry.Title
		if strings.TrimSpace(title) == "" {
			title = "未命名对话"
		}
		tm.updateJob(jobID, func(j *TransferJob) {
			j.Current = title
			j.Message = "正在导入"
		}, true)
		conv, err := readTransferConversation(zr, entry)
		if err == nil {
			err = validateTransferEvents(conv.Events, entry.EventCount)
		}
		if err != nil {
			failures = append(failures, TransferFailure{ID: id, Title: title, Error: err.Error()})
			tm.updateJob(jobID, func(j *TransferJob) {
				j.Completed = i + 1
				j.Percent = (i + 1) * 100 / len(ids)
				j.Failures = append([]TransferFailure(nil), failures...)
			}, false)
			continue
		}
		meta, err := h.importTransferMeta(conv.Meta, entry, req, now())
		if err != nil {
			failures = append(failures, TransferFailure{ID: id, Title: title, Error: err.Error()})
		} else {
			if meta.PendingImport && buildImportContext(conv.Events) == "" {
				meta.PendingImport = false
			}
			h.store.createWithEvents(meta, conv.Events)
			// Flush each imported conversation before moving to the next one.
			// createWithEvents marks its transcript dirty; dirty transcripts
			// cannot be evicted by the store's LRU, so a large multi-select
			// would otherwise pin every imported transcript in memory until the
			// final flush of the batch.
			h.store.flush()
			h.pushMeta(meta)
			importedIDs = append(importedIDs, meta.ID)
			importedTitles = append(importedTitles, meta.Title)
		}
		tm.updateJob(jobID, func(j *TransferJob) {
			j.Completed = i + 1
			j.Percent = (i + 1) * 100 / len(ids)
			j.ImportedIDs = append([]string(nil), importedIDs...)
			j.ImportedTitles = append([]string(nil), importedTitles...)
			j.Failures = append([]TransferFailure(nil), failures...)
		}, true)
	}
	h.store.flush()
	if ctx.Err() != nil {
		tm.finishCancelled(jobID, fmt.Sprintf("已取消，已导入的 %d 条会话仍然保留", len(importedIDs)))
		return
	}
	status := "done"
	statusMsg := fmt.Sprintf("已导入 %d 条对话", len(importedIDs))
	if len(failures) > 0 {
		statusMsg += fmt.Sprintf("，%d 条失败", len(failures))
	}
	if len(importedIDs) == 0 && len(failures) > 0 {
		// A job that wrote nothing must not look like a green success in the
		// picker. Partial success remains "done" with the failure list attached.
		status = "error"
		statusMsg = fmt.Sprintf("没有导入任何对话，%d 条失败", len(failures))
	}
	tm.updateJob(jobID, func(j *TransferJob) {
		j.Status = status
		j.Completed = len(ids)
		j.Percent = 100
		j.Current = ""
		j.Message = statusMsg
		if status == "error" {
			j.Error = statusMsg
		} else {
			j.Error = ""
		}
		j.ImportedIDs = append([]string(nil), importedIDs...)
		j.ImportedTitles = append([]string(nil), importedTitles...)
		j.Failures = append([]TransferFailure(nil), failures...)
	}, true)
}

// transferUsableLocalDir reports whether a package-supplied working directory
// is an absolute path that already exists as a directory on this machine.
// Relative paths (such as "." or "..") are never trusted against the host
// process cwd and must be mapped explicitly or imported as history-only.
func transferUsableLocalDir(p string) (string, bool) {
	p = strings.TrimSpace(p)
	if p == "" || !filepath.IsAbs(p) || !isDir(p) {
		return "", false
	}
	return filepath.Clean(p), true
}

func transferLookupCwdMap(cwdMap map[string]string, rawCwd, sourceCwd string) (string, bool) {
	if len(cwdMap) == 0 {
		return "", false
	}
	if mapped, ok := cwdMap[sourceCwd]; ok && strings.TrimSpace(mapped) != "" {
		return mapped, true
	}
	if rawCwd != sourceCwd {
		if mapped, ok := cwdMap[rawCwd]; ok && strings.TrimSpace(mapped) != "" {
			return mapped, true
		}
	}
	return "", false
}

func (h *Host) importTransferMeta(src Meta, entry transferManifestEntry, req TransferImportRequest, at int64) (Meta, error) {
	// Use the validated manifest row for portable metadata. The payload's own
	// Meta is inside the same user-selected archive and could disagree with the
	// index; only bools such as TitleLocked need to be carried from there.
	sourceCwd := strings.TrimSpace(entry.Cwd)
	resolvedCwd, _ := transferUsableLocalDir(sourceCwd)
	if mapped, ok := transferLookupCwdMap(req.CwdMap, entry.Cwd, sourceCwd); ok {
		expanded := expandHome(strings.TrimSpace(mapped))
		if !filepath.IsAbs(expanded) {
			return Meta{}, fmt.Errorf("映射的工作目录必须是绝对路径：%s", mapped)
		}
		cwd, err := canonicalDir(expanded)
		if err != nil || cwd == "" || !isDir(cwd) {
			return Meta{}, fmt.Errorf("映射的工作目录不存在：%s", mapped)
		}
		resolvedCwd = cwd
	}
	if req.Continue && sourceCwd != "" && resolvedCwd == "" {
		return Meta{}, errors.New("原工作目录在本机不存在，请为它选择目录，或改用“仅保存历史”")
	}
	title := cleanTitle(entry.Title, 300)
	if title == "" {
		title = "导入的对话"
	}
	agentName := cleanTitle(entry.AgentName, 120)
	if agentName == "" {
		agentName = cleanTitle(entry.AgentID, 120)
	}
	return Meta{
		ID:            newID(),
		Title:         title,
		TitleLocked:   src.TitleLocked && strings.TrimSpace(entry.Title) != "",
		AgentID:       cleanTitle(entry.AgentID, 128),
		AgentName:     agentName,
		Cwd:           resolvedCwd,
		CreatedAt:     entry.CreatedAt,
		UpdatedAt:     at,
		ImportedAt:    at,
		ImportedFrom:  entry.ID,
		ImportedCwd:   sourceCwd,
		PendingImport: req.Continue,
		Preview:       oneLine(stripDisplayContext(entry.Preview), 300),
	}, nil
}

func (h *Host) runTransferExport(ctx context.Context, jobID string, ids []string) {
	tm := h.transferManager()
	defer tm.wg.Done()
	dir := tm.dir
	if err := os.MkdirAll(dir, 0o700); err != nil {
		tm.failJob(jobID, "创建临时导出目录失败："+err.Error())
		return
	}
	partPath := filepath.Join(dir, transferToken()+".part")
	f, err := os.OpenFile(partPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		tm.failJob(jobID, "创建导出文件失败："+err.Error())
		return
	}
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(partPath)
	}
	zw := zip.NewWriter(f)
	entries := []transferManifestEntry{}
	failures := []TransferFailure{}
	exportedTitles := []string{}
	var packageBytes int64
	for i, id := range ids {
		if ctx.Err() != nil {
			_ = zw.Close()
			cleanup()
			tm.finishCancelled(jobID, "已取消导出，没有生成迁移包")
			return
		}
		m, ok := h.store.meta(id)
		if !ok {
			failures = append(failures, TransferFailure{ID: id, Error: "对话不存在"})
			tm.updateJob(jobID, func(j *TransferJob) {
				j.Completed = i + 1
				j.Percent = (i + 1) * 100 / len(ids)
				j.Failures = append([]TransferFailure(nil), failures...)
			}, false)
			continue
		}
		title := m.Title
		if strings.TrimSpace(title) == "" {
			title = "未命名对话"
		}
		tm.updateJob(jobID, func(j *TransferJob) {
			j.Current = title
			j.Message = "正在打包"
		}, true)
		if m.Ephemeral {
			failures = append(failures, TransferFailure{ID: id, Title: title, Error: "旁聊会话仅存在于内存，不能导出"})
		} else if h.transferConversationBusy(id) {
			failures = append(failures, TransferFailure{ID: id, Title: title, Error: "当前回合仍在运行，未能导出"})
		} else if !transferSafeID.MatchString(m.ID) {
			failures = append(failures, TransferFailure{ID: id, Title: title, Error: "对话 ID 不适合写入迁移包"})
		} else {
			events, _ := h.store.transcriptSnapshot(id)
			if h.transferConversationBusy(id) {
				failures = append(failures, TransferFailure{ID: id, Title: title, Error: "导出过程中对话开始运行，请重新导出"})
			} else {
				portable := transferPortableMeta(m)
				data, jerr := json.Marshal(transferConversationFile{Meta: portable, Events: events})
				if jerr != nil {
					failures = append(failures, TransferFailure{ID: id, Title: title, Error: "序列化对话失败：" + jerr.Error()})
				} else if int64(len(data)) > transferConversationLimit {
					failures = append(failures, TransferFailure{ID: id, Title: title, Error: "单条对话超过 " + formatTransferBytes(transferConversationLimit) + "，暂不支持导出"})
				} else if packageBytes+int64(len(data)) > transferMaxPackageBytes {
					tm.failJob(jobID, fmt.Sprintf("迁移包超过 %s 上限，请减少导出的会话数量", formatTransferBytes(transferMaxPackageBytes)))
					_ = zw.Close()
					cleanup()
					return
				} else if werr := writeTransferZipEntry(zw, "conversations/"+m.ID+".json", data); werr != nil {
					_ = zw.Close()
					tm.failJob(jobID, "写入迁移包失败："+werr.Error())
					cleanup()
					return
				} else {
					packageBytes += int64(len(data))
					sum := sha256.Sum256(data)
					entries = append(entries, transferManifestEntry{
						ID:         m.ID,
						Path:       "conversations/" + m.ID + ".json",
						SHA256:     hex.EncodeToString(sum[:]),
						Title:      title,
						AgentID:    m.AgentID,
						AgentName:  m.AgentName,
						Cwd:        m.Cwd,
						Preview:    m.Preview,
						CreatedAt:  m.CreatedAt,
						UpdatedAt:  m.UpdatedAt,
						Bytes:      int64(len(data)),
						EventCount: len(events),
						TurnCount:  countTransferTurns(events),
						Archived:   m.Archived,
						BotName:    m.BotName,
					})
					exportedTitles = append(exportedTitles, title)
				}
			}
		}
		tm.updateJob(jobID, func(j *TransferJob) {
			j.Completed = i + 1
			j.Percent = (i + 1) * 100 / len(ids)
			j.Failures = append([]TransferFailure(nil), failures...)
		}, true)
	}
	if len(entries) == 0 {
		_ = zw.Close()
		cleanup()
		msg := "没有成功导出任何对话"
		if len(failures) > 0 {
			msg += "：" + failures[0].Error
		}
		tm.failJob(jobID, msg)
		return
	}
	manifest := transferManifest{
		Format:        transferFormat,
		Version:       transferFormatVersion,
		BundleID:      transferToken(),
		ExportedAt:    now(),
		AppVersion:    h.opts.Version,
		Conversations: entries,
	}
	mb, err := json.Marshal(manifest)
	if err != nil {
		_ = zw.Close()
		cleanup()
		tm.failJob(jobID, "生成迁移清单失败："+err.Error())
		return
	}
	if err := writeTransferZipEntry(zw, "manifest.json", mb); err != nil {
		_ = zw.Close()
		cleanup()
		tm.failJob(jobID, "写入迁移清单失败："+err.Error())
		return
	}
	if err := zw.Close(); err != nil {
		cleanup()
		tm.failJob(jobID, "完成迁移包失败："+err.Error())
		return
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(partPath)
		tm.failJob(jobID, "完成迁移包失败："+err.Error())
		return
	}
	if pst, err := os.Stat(partPath); err != nil {
		_ = os.Remove(partPath)
		tm.failJob(jobID, "完成迁移包失败："+err.Error())
		return
	} else if pst.Size() > transferMaxPackageBytes {
		_ = os.Remove(partPath)
		tm.failJob(jobID, fmt.Sprintf("迁移包超过 %s 上限，请减少导出的会话数量", formatTransferBytes(transferMaxPackageBytes)))
		return
	}
	token := transferToken()
	finalPath := filepath.Join(dir, token+".xchat")
	if err := os.Rename(partPath, finalPath); err != nil {
		_ = os.Remove(partPath)
		tm.failJob(jobID, "保存迁移包失败："+err.Error())
		return
	}
	st, err := os.Stat(finalPath)
	if err != nil {
		_ = os.Remove(finalPath)
		tm.failJob(jobID, "保存迁移包失败："+err.Error())
		return
	}
	name := transferFileName(ids, exportedTitles)
	tm.mu.Lock()
	tm.archives[token] = &transferArchive{path: finalPath, name: name, size: st.Size()}
	tm.mu.Unlock()
	msg := fmt.Sprintf("已导出 %d 条对话", len(entries))
	if len(failures) > 0 {
		msg += fmt.Sprintf("，%d 条失败", len(failures))
	}
	tm.updateJob(jobID, func(j *TransferJob) {
		j.Status = "done"
		j.Completed = len(ids)
		j.Percent = 100
		j.Current = ""
		j.Message = msg
		j.Failures = append([]TransferFailure(nil), failures...)
		j.DownloadToken = token
		j.FileName = name
		j.FileSize = st.Size()
	}, true)
}

func transferPortableMeta(m Meta) Meta {
	out := m
	// Never carry live/runtime state, Agent-native IDs, host-local bindings or
	// permission state into a package. The transcript is the source of truth.
	out.AcpSessionID = ""
	out.PendingHandoff = false
	out.PendingFork = false
	out.PendingImport = false
	out.ImportedAt = 0
	out.ImportedFrom = ""
	out.ImportedCwd = ""
	out.ModelConfigID = ""
	out.ModelValue = ""
	out.ThoughtConfigID = ""
	out.ThoughtValue = ""
	out.Worktree = false
	out.WorktreeRepo = ""
	out.WorktreeBranch = ""
	out.WorktreeBase = ""
	out.BotID = ""
	out.BotName = ""
	out.Ephemeral = false
	out.BtwParentID = ""
	out.TaskID = ""
	out.TaskCredentialID = ""
	out.ScheduleJobID = ""
	out.ScheduleJobName = ""
	out.Status = ""
	out.Pending = 0
	out.Pinned = false
	out.Archived = false
	// Fork provenance references conversation IDs from the source store. A
	// single selected package may not contain the parent, so clear it rather
	// than leave a dangling local relationship.
	out.ForkedFrom = ""
	out.ForkedFromTurnID = ""
	return out
}

func writeTransferZipEntry(zw *zip.Writer, name string, data []byte) error {
	hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
	hdr.SetMode(0o600)
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

func readTransferManifest(zr *zip.ReadCloser) (transferManifest, error) {
	var zero transferManifest
	f, err := transferZipFile(zr, "manifest.json")
	if err != nil {
		return zero, errors.New("迁移文件缺少 manifest.json，可能不是 Vane 导出的会话包")
	}
	data, err := readTransferFileLimited(f, transferManifestLimit+1)
	if err != nil {
		return zero, err
	}
	if int64(len(data)) > transferManifestLimit {
		return zero, errors.New("迁移包清单过大，无法读取")
	}
	var manifest transferManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return zero, fmt.Errorf("迁移包清单无法解析：%w", err)
	}
	if manifest.Format != transferFormat {
		return zero, errors.New("这不是 Vane 的会话迁移包")
	}
	if manifest.Version != transferFormatVersion {
		return zero, fmt.Errorf("迁移包版本不受支持（需要版本 %d，实际为 %d）。请升级 Vane 或重新导出", transferFormatVersion, manifest.Version)
	}
	if len(manifest.Conversations) == 0 {
		return zero, errors.New("迁移包里没有对话")
	}
	if len(manifest.Conversations) > transferMaxEntries {
		return zero, errors.New("迁移包里的对话数量异常，无法读取")
	}
	seen := map[string]bool{}
	names := map[string]bool{}
	for _, f := range zr.File {
		if names[f.Name] {
			return zero, fmt.Errorf("迁移包包含重复的文件：%s", f.Name)
		}
		names[f.Name] = true
	}
	for _, entry := range manifest.Conversations {
		if !transferSafeID.MatchString(entry.ID) {
			return zero, errors.New("迁移包包含格式不正确的对话 ID")
		}
		if seen[entry.ID] {
			return zero, errors.New("迁移包包含重复的对话 ID")
		}
		seen[entry.ID] = true
		if entry.Path != "conversations/"+entry.ID+".json" {
			return zero, errors.New("迁移包里的对话路径格式不正确")
		}
		if len(entry.SHA256) != 64 {
			return zero, errors.New("迁移包缺少有效的对话校验值")
		}
		if _, err := hex.DecodeString(entry.SHA256); err != nil {
			return zero, errors.New("迁移包里的对话校验值格式不正确")
		}
		if entry.Bytes < 0 || entry.Bytes > transferConversationLimit {
			return zero, errors.New("迁移包里的单条对话大小超出限制")
		}
		if !names[entry.Path] {
			return zero, fmt.Errorf("迁移包不完整：缺少 %s", entry.Path)
		}
		// The manifest comes from a file the user selected, not from x-chat's
		// own store. Bound the strings that end up in Meta/UI and reject
		// impossible counters before they can create an unusable conversation.
		if utf8.RuneCountInString(entry.Title) > 300 || utf8.RuneCountInString(entry.AgentName) > 120 ||
			utf8.RuneCountInString(entry.BotName) > 120 || len(entry.AgentID) > 128 || len(entry.Cwd) > 32768 ||
			utf8.RuneCountInString(entry.Preview) > 300 {
			return zero, errors.New("迁移包里的对话摘要字段超出限制")
		}
		if entry.CreatedAt < 0 || entry.UpdatedAt < 0 || entry.EventCount < 0 || entry.TurnCount < 0 {
			return zero, errors.New("迁移包里的对话统计或时间字段不正确")
		}
	}
	return manifest, nil
}

func transferZipFile(zr *zip.ReadCloser, name string) (*zip.File, error) {
	for _, f := range zr.File {
		if f.Name == name {
			return f, nil
		}
	}
	return nil, os.ErrNotExist
}

func readTransferFileLimited(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("打开迁移包内容失败：%w", err)
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, limit))
	if err != nil {
		return nil, fmt.Errorf("读取迁移包内容失败：%w", err)
	}
	return data, nil
}

func findTransferEntry(manifest transferManifest, id string) (transferManifestEntry, bool) {
	for _, entry := range manifest.Conversations {
		if entry.ID == id {
			return entry, true
		}
	}
	return transferManifestEntry{}, false
}

func readTransferConversation(zr *zip.ReadCloser, entry transferManifestEntry) (transferConversationFile, error) {
	var zero transferConversationFile
	f, err := transferZipFile(zr, entry.Path)
	if err != nil {
		return zero, errors.New("迁移包里找不到这条对话")
	}
	if f.UncompressedSize64 > uint64(transferConversationLimit) {
		return zero, errors.New("这条对话在迁移包里的体积超过限制")
	}
	data, err := readTransferFileLimited(f, transferConversationLimit+1)
	if err != nil {
		return zero, err
	}
	if int64(len(data)) > transferConversationLimit {
		return zero, errors.New("这条对话体积超过限制")
	}
	if entry.Bytes > 0 && int64(len(data)) != entry.Bytes {
		return zero, errors.New("迁移包里的对话大小与清单不一致")
	}
	sum := sha256.Sum256(data)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), entry.SHA256) {
		return zero, errors.New("迁移包里的对话校验失败，文件可能已损坏")
	}
	var conv transferConversationFile
	if err := json.Unmarshal(data, &conv); err != nil {
		return zero, fmt.Errorf("对话内容无法解析：%w", err)
	}
	if conv.Meta.ID == "" || conv.Meta.ID != entry.ID {
		return zero, errors.New("迁移包里的对话 ID 与清单不一致")
	}
	return conv, nil
}

func validateTransferEvents(events []Event, want int) error {
	if want >= 0 && len(events) != want {
		return errors.New("迁移包里的消息数量与清单不一致")
	}
	for i, ev := range events {
		if ev == nil {
			return fmt.Errorf("迁移包第 %d 条消息为空", i+1)
		}
		t, ok := ev["type"].(string)
		if !ok || strings.TrimSpace(t) == "" {
			return fmt.Errorf("迁移包第 %d 条消息缺少类型", i+1)
		}
		var err error
		switch t {
		case "user_message":
			err = validateTransferUserMessage(ev)
		case "message_delta", "thought_delta":
			if _, ok := ev["text"].(string); !ok {
				err = errors.New("text 字段不是字符串")
			}
		case "tool_call", "tool_call_update":
			err = validateTransferToolCall(ev["toolCall"])
		case "plan":
			err = validateTransferPlan(ev["entries"])
		case "permission_request":
			err = validateTransferPermissionRequest(ev)
		case "permission_resolved":
			if _, ok := ev["requestId"].(string); !ok {
				err = errors.New("requestId 字段不是字符串")
			}
		case "turn_end":
			if _, ok := ev["stopReason"].(string); !ok {
				err = errors.New("stopReason 字段不是字符串")
			}
		case "notice":
			if _, ok := ev["text"].(string); !ok {
				err = errors.New("text 字段不是字符串")
			}
		case "agent_error":
			if _, ok := ev["message"].(string); !ok {
				err = errors.New("message 字段不是字符串")
			}
		}
		if err != nil {
			return fmt.Errorf("迁移包第 %d 条消息格式不正确：%w", i+1, err)
		}
	}
	return nil
}

func transferBlockMaps(raw any) ([]map[string]any, bool) {
	switch v := raw.(type) {
	case nil:
		return nil, true
	case []any:
		out := make([]map[string]any, 0, len(v))
		for _, item := range v {
			bm, ok := item.(map[string]any)
			if !ok || bm == nil {
				return nil, false
			}
			out = append(out, bm)
		}
		return out, true
	case []Block:
		out := make([]map[string]any, 0, len(v))
		for _, bm := range v {
			if bm == nil {
				return nil, false
			}
			out = append(out, bm)
		}
		return out, true
	default:
		return nil, false
	}
}

func validateTransferUserMessage(ev Event) error {
	blocks, ok := transferBlockMaps(ev["blocks"])
	if !ok {
		return errors.New("blocks 必须是对象数组")
	}
	for i, bm := range blocks {
		bt, ok := bm["type"].(string)
		if !ok || strings.TrimSpace(bt) == "" {
			return fmt.Errorf("blocks[%d] 缺少类型", i)
		}
		switch bt {
		case "text":
			if _, ok := bm["text"].(string); !ok {
				return fmt.Errorf("blocks[%d].text 不是字符串", i)
			}
		case "image":
			for _, key := range []string{"data", "mimeType", "uri"} {
				if v, ok := bm[key]; ok && v != nil {
					if _, ok := v.(string); !ok {
						return fmt.Errorf("blocks[%d].%s 不是字符串", i, key)
					}
				}
			}
		case "resource_link":
			for _, key := range []string{"uri", "name", "mimeType"} {
				if v, ok := bm[key]; ok && v != nil {
					if _, ok := v.(string); !ok {
						return fmt.Errorf("blocks[%d].%s 不是字符串", i, key)
					}
				}
			}
		case "resource":
			res, ok := bm["resource"].(map[string]any)
			if !ok || res == nil {
				return fmt.Errorf("blocks[%d].resource 必须是对象", i)
			}
			if v, ok := res["uri"]; ok && v != nil {
				if _, ok := v.(string); !ok {
					return fmt.Errorf("blocks[%d].resource.uri 不是字符串", i)
				}
			}
			if v, ok := res["text"]; ok && v != nil {
				if _, ok := v.(string); !ok {
					return fmt.Errorf("blocks[%d].resource.text 不是字符串", i)
				}
			}
		}
	}
	return nil
}

func validateTransferToolCall(raw any) error {
	call, ok := raw.(map[string]any)
	if !ok || call == nil {
		return errors.New("toolCall 必须是对象")
	}
	for _, key := range []string{"toolCallId", "status", "kind", "title", "detailRef"} {
		if v, ok := call[key]; ok && v != nil {
			if _, ok := v.(string); !ok {
				return fmt.Errorf("toolCall.%s 不是字符串", key)
			}
		}
	}
	if v, ok := call["content"]; ok && v != nil {
		items, ok := v.([]any)
		if !ok {
			return errors.New("toolCall.content 必须是数组")
		}
		for i, item := range items {
			m, ok := item.(map[string]any)
			if !ok || m == nil {
				return fmt.Errorf("toolCall.content[%d] 不是对象", i)
			}
			if t, ok := m["type"]; ok && t != nil {
				if _, ok := t.(string); !ok {
					return fmt.Errorf("toolCall.content[%d].type 不是字符串", i)
				}
			}
		}
	}
	if v, ok := call["locations"]; ok && v != nil {
		items, ok := v.([]any)
		if !ok {
			return errors.New("toolCall.locations 必须是数组")
		}
		for i, item := range items {
			m, ok := item.(map[string]any)
			if !ok || m == nil {
				return fmt.Errorf("toolCall.locations[%d] 不是对象", i)
			}
			if p, ok := m["path"]; ok && p != nil {
				if _, ok := p.(string); !ok {
					return fmt.Errorf("toolCall.locations[%d].path 不是字符串", i)
				}
			}
		}
	}
	return nil
}

func validateTransferPlan(raw any) error {
	entries, ok := raw.([]any)
	if !ok {
		return errors.New("entries 必须是数组")
	}
	for i, item := range entries {
		m, ok := item.(map[string]any)
		if !ok || m == nil {
			return fmt.Errorf("entries[%d] 不是对象", i)
		}
		for _, key := range []string{"content", "priority", "status"} {
			if v, ok := m[key]; ok && v != nil {
				if _, ok := v.(string); !ok {
					return fmt.Errorf("entries[%d].%s 不是字符串", i, key)
				}
			}
		}
	}
	return nil
}

func validateTransferPermissionRequest(ev Event) error {
	if _, ok := ev["requestId"].(string); !ok {
		return errors.New("requestId 字段不是字符串")
	}
	if v, ok := ev["options"]; ok && v != nil {
		options, ok := v.([]any)
		if !ok {
			return errors.New("options 必须是数组")
		}
		for i, item := range options {
			m, ok := item.(map[string]any)
			if !ok || m == nil {
				return fmt.Errorf("options[%d] 不是对象", i)
			}
			for _, key := range []string{"optionId", "name", "kind"} {
				if val, ok := m[key]; ok && val != nil {
					if _, ok := val.(string); !ok {
						return fmt.Errorf("options[%d].%s 不是字符串", i, key)
					}
				}
			}
		}
	}
	if v, ok := ev["toolCall"]; ok && v != nil {
		if err := validateTransferToolCall(v); err != nil {
			return err
		}
	}
	if v, ok := ev["resolved"]; ok && v != nil {
		resolved, ok := v.(map[string]any)
		if !ok || resolved == nil {
			return errors.New("resolved 必须是对象")
		}
		if oid, ok := resolved["optionId"]; ok && oid != nil {
			if _, ok := oid.(string); !ok {
				return errors.New("resolved.optionId 不是字符串")
			}
		}
	}
	return nil
}

func countTransferTurns(events []Event) int {
	n := 0
	for _, ev := range events {
		if t, _ := ev["type"].(string); t == "user_message" {
			n++
		}
	}
	return n
}

func (h *Host) inspectTransferPackage(path, name string, size int64) (TransferInspection, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return TransferInspection{}, errors.New("无法打开迁移文件，请确认它是完整的 .xchat 文件")
	}
	defer zr.Close()
	manifest, err := readTransferManifest(zr)
	if err != nil {
		return TransferInspection{}, err
	}
	avail := h.transferAgentAvailability()
	summaries := make([]TransferConversationSummary, 0, len(manifest.Conversations))
	for _, entry := range manifest.Conversations {
		// Inspection only reads the manifest. Opening every conversation body
		// here would let a crafted package stall the picker by hash-checking
		// thousands of large entries; previews/imports verify bodies lazily.
		turnCount := entry.TurnCount
		sourceCwd := strings.TrimSpace(entry.Cwd)
		_, cwdOK := transferUsableLocalDir(sourceCwd)
		summaries = append(summaries, TransferConversationSummary{
			ID:             entry.ID,
			Title:          entry.Title,
			AgentID:        entry.AgentID,
			AgentName:      entry.AgentName,
			Cwd:            sourceCwd,
			Preview:        entry.Preview,
			CreatedAt:      entry.CreatedAt,
			UpdatedAt:      entry.UpdatedAt,
			Bytes:          entry.Bytes,
			EventCount:     entry.EventCount,
			TurnCount:      turnCount,
			Archived:       entry.Archived,
			BotName:        entry.BotName,
			AgentAvailable: avail[entry.AgentID],
			CwdAvailable:   sourceCwd == "" || cwdOK,
		})
	}
	return TransferInspection{
		Name:          name,
		Size:          size,
		ExportedAt:    manifest.ExportedAt,
		AppVersion:    manifest.AppVersion,
		Conversations: summaries,
	}, nil
}

func previewTransferConversation(m Meta, events []Event) TransferPreview {
	type turnView struct {
		user      string
		agentName string
		assistant strings.Builder
		thinking  strings.Builder
		tools     []string
		toolSet   map[string]bool
	}
	var turns []*turnView
	var cur *turnView
	for _, ev := range events {
		t, _ := ev["type"].(string)
		switch t {
		case "user_message":
			cur = &turnView{
				user:      stripDisplayContext(extractUserBlocksText(ev["blocks"])),
				agentName: stringValue(ev["agentName"]),
				toolSet:   map[string]bool{},
			}
			turns = append(turns, cur)
		case "message_delta":
			if cur != nil {
				cur.assistant.WriteString(stringValue(ev["text"]))
			}
		case "thought_delta":
			if cur != nil {
				cur.thinking.WriteString(stringValue(ev["text"]))
			}
		case "tool_call", "tool_call_update":
			if cur == nil {
				continue
			}
			call, _ := ev["toolCall"].(map[string]any)
			if call == nil {
				continue
			}
			s := summarizeHandoffToolCall(call)
			if s != "" && !cur.toolSet[s] && len(cur.tools) < 8 {
				cur.toolSet[s] = true
				cur.tools = append(cur.tools, s)
			}
		}
	}
	// Only the tail is previewed. Keep the real total separately so the UI can
	// say that older content exists without transferring it.
	start := 0
	if len(turns) > 6 {
		start = len(turns) - 6
	}
	msgs := make([]TransferPreviewMessage, 0, (len(turns)-start)*2)
	for _, turn := range turns[start:] {
		text := strings.TrimSpace(stripDisplayContext(turn.user))
		if text == "" {
			text = "[非文本消息]"
		}
		msgs = append(msgs, TransferPreviewMessage{
			Role: "user",
			Text: trimRunesMiddle(text, 1800),
		})
		answer, inlineThought := splitInlineThinking(turn.assistant.String())
		thought := strings.TrimSpace(turn.thinking.String())
		if inlineThought != "" {
			if thought != "" {
				thought += "\n\n" + inlineThought
			} else {
				thought = inlineThought
			}
		}
		if answer != "" || thought != "" || len(turn.tools) > 0 {
			msgs = append(msgs, TransferPreviewMessage{
				Role:      "assistant",
				AgentName: turn.agentName,
				Text:      trimRunesMiddle(answer, 3000),
				Thinking:  trimRunesMiddle(thought, 3000),
				Tools:     turn.tools,
			})
		}
	}
	return TransferPreview{
		ID:        m.ID,
		Title:     m.Title,
		AgentID:   m.AgentID,
		AgentName: m.AgentName,
		Cwd:       m.Cwd,
		TurnCount: len(turns),
		Messages:  msgs,
		Truncated: len(turns) > 6,
	}
}

// splitInlineThinking extracts <thinking>...</thinking> or <think>...</think>
// blocks (including mismatched or unclosed tags emitted by some models) out of
// assistant text so previews can render reasoning in a collapsible section.
func splitInlineThinking(raw string) (answer, thinking string) {
	if raw == "" {
		return "", ""
	}
	lower := strings.ToLower(raw)
	if !strings.Contains(lower, "<think") {
		return strings.TrimSpace(raw), ""
	}
	var ansParts []string
	var thinkParts []string
	pos := 0
	for pos < len(raw) {
		rel := strings.Index(lower[pos:], "<think")
		if rel < 0 {
			ansParts = append(ansParts, raw[pos:])
			break
		}
		openStart := pos + rel
		openTagLen := 0
		if strings.HasPrefix(lower[openStart:], "<thinking>") {
			openTagLen = len("<thinking>")
		} else if strings.HasPrefix(lower[openStart:], "<think>") {
			openTagLen = len("<think>")
		} else {
			ansParts = append(ansParts, raw[pos:openStart+len("<think")])
			pos = openStart + len("<think")
			continue
		}
		if openStart > pos {
			ansParts = append(ansParts, raw[pos:openStart])
		}
		contentStart := openStart + openTagLen
		closeEnd := -1
		contentEnd := -1
		if idx := strings.Index(lower[contentStart:], "</thinking>"); idx >= 0 {
			contentEnd = contentStart + idx
			closeEnd = contentEnd + len("</thinking>")
		}
		if idx := strings.Index(lower[contentStart:], "</think>"); idx >= 0 {
			candEnd := contentStart + idx
			if contentEnd < 0 || candEnd < contentEnd {
				contentEnd = candEnd
				closeEnd = contentEnd + len("</think>")
			}
		}
		if contentEnd < 0 {
			if chunk := strings.TrimSpace(raw[contentStart:]); chunk != "" {
				thinkParts = append(thinkParts, chunk)
			}
			break
		}
		if chunk := strings.TrimSpace(raw[contentStart:contentEnd]); chunk != "" {
			thinkParts = append(thinkParts, chunk)
		}
		pos = closeEnd
	}
	answer = strings.TrimSpace(strings.Join(ansParts, ""))
	thinking = strings.TrimSpace(strings.Join(thinkParts, "\n\n"))
	return answer, thinking
}

func stringValue(v any) string {
	s, _ := v.(string)
	return s
}

// TransferArchiveInfo returns the download metadata for a finished export.
func (a *API) TransferArchiveInfo(token string) (TransferArchiveInfo, error) {
	ar, err := a.h.transferManager().archive(token)
	if err != nil {
		return TransferArchiveInfo{}, err
	}
	return TransferArchiveInfo{Token: token, FileName: ar.name, Size: ar.size}, nil
}

// ReadTransferArchive returns a bounded base64 chunk. Five hundred twelve KiB
// keeps every JSON RPC frame comfortably under the remote-control frame cap.
func (a *API) ReadTransferArchive(token string, offset int64, maxBytes int) (TransferChunk, error) {
	tm := a.h.transferManager()
	ar, err := tm.acquireArchive(token)
	if err != nil {
		return TransferChunk{}, err
	}
	defer tm.releaseArchiveUse(token)
	if offset < 0 || offset > ar.size {
		return TransferChunk{}, errors.New("导出文件读取位置不正确")
	}
	if offset == ar.size {
		return TransferChunk{Size: ar.size, EOF: true}, nil
	}
	if maxBytes <= 0 || maxBytes > transferChunkBytes {
		maxBytes = transferChunkBytes
	}
	if rem := ar.size - offset; int64(maxBytes) > rem {
		maxBytes = int(rem)
	}
	buf := make([]byte, maxBytes)
	f, err := os.Open(ar.path)
	if err != nil {
		return TransferChunk{}, errors.New("导出文件已失效，请重新导出")
	}
	n, rerr := f.ReadAt(buf, offset)
	_ = f.Close()
	if rerr != nil && !errors.Is(rerr, io.EOF) {
		return TransferChunk{}, fmt.Errorf("读取导出文件失败：%w", rerr)
	}
	// Trust the actual read length; a short read is not fatal unless no bytes
	// came back at all before EOF.
	buf = buf[:n]
	if n == 0 && offset < ar.size {
		return TransferChunk{}, errors.New("读取导出文件时没有读到数据")
	}
	return TransferChunk{Data: base64.StdEncoding.EncodeToString(buf), Size: ar.size, EOF: offset+int64(n) >= ar.size}, nil
}

// SaveTransferArchive writes a finished export to the path chosen in the
// native save dialog. It returns the selected absolute path for the result UI.
func (a *API) SaveTransferArchive(ctx context.Context, token string) (string, error) {
	h := a.h
	tm := h.transferManager()
	ar, err := tm.acquireArchive(token)
	if err != nil {
		return "", err
	}
	defer tm.releaseArchiveUse(token)
	if h.opts.SaveFile == nil {
		return "", errors.New("当前环境不支持系统保存对话框，请使用页面上的下载按钮")
	}
	dest, err := h.opts.SaveFile(ctx, "保存会话迁移包", ar.name, []string{".xchat"})
	if err != nil {
		return "", err
	}
	dest = strings.TrimSpace(dest)
	if dest == "" {
		// Cancel in the native save dialog is a no-op, not a save failure.
		return "", nil
	}
	if err := saveTransferFileAtomically(ar.path, dest); err != nil {
		return "", err
	}
	return dest, nil
}

func saveTransferFileAtomically(src, dest string) error {
	abs, err := filepath.Abs(dest)
	if err != nil {
		return fmt.Errorf("保存导出文件失败：%w", err)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return fmt.Errorf("创建保存目录失败：%w", err)
	}
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("读取导出文件失败：%w", err)
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(abs), ".xchat-save-*")
	if err != nil {
		return fmt.Errorf("创建保存文件失败：%w", err)
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := io.Copy(tmp, in); err != nil {
		return fmt.Errorf("保存导出文件失败：%w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("保存导出文件失败：%w", err)
	}
	_ = os.Chmod(tmpName, 0o600)
	// The native save dialog has already confirmed replacement. Windows
	// refuses to rename over an existing target; keep the old file as a backup
	// until the replacement rename succeeds so a failure cannot delete it.
	if err := os.Rename(tmpName, abs); err != nil {
		if rerr := replaceTransferFile(tmpName, abs); rerr != nil {
			return fmt.Errorf("保存导出文件失败：%w", rerr)
		}
	}
	ok = true
	return nil
}

func replaceTransferFile(tmpName, abs string) error {
	info, err := os.Stat(abs)
	if err != nil {
		return os.Rename(tmpName, abs)
	}
	if info.IsDir() {
		return errors.New("目标路径是一个目录")
	}
	backup, err := os.CreateTemp(filepath.Dir(abs), ".xchat-old-*")
	if err != nil {
		return err
	}
	backupName := backup.Name()
	if err := backup.Close(); err != nil {
		_ = os.Remove(backupName)
		return err
	}
	if err := os.Remove(backupName); err != nil {
		return err
	}
	if err := os.Rename(abs, backupName); err != nil {
		return err
	}
	if err := os.Rename(tmpName, abs); err != nil {
		if restoreErr := os.Rename(backupName, abs); restoreErr != nil {
			return fmt.Errorf("%w（原文件备份在 %s）", err, backupName)
		}
		return err
	}
	_ = os.Remove(backupName)
	return nil
}

// DiscardTransferSource releases an uploaded temp file. A natively picked file
// belongs to the user and is never deleted.
func (a *API) DiscardTransferSource(token string) error {
	m := a.h.transferManager()
	m.mu.Lock()
	src := m.sources[token]
	if src == nil {
		m.mu.Unlock()
		return nil
	}
	delete(m.sources, token)
	path, owned := src.path, src.owned
	if owned && path != "" && m.sourceUses[token] > 0 {
		m.sourceDeletes[token] = path
		path = ""
	}
	m.mu.Unlock()
	if owned && path != "" {
		_ = os.Remove(path)
	}
	return nil
}

// DiscardTransferUpload aborts an incomplete browser upload and removes its
// temporary file.
func (a *API) DiscardTransferUpload(id string) error {
	m := a.h.transferManager()
	m.mu.Lock()
	up := m.uploads[id]
	if up == nil {
		m.mu.Unlock()
		return nil
	}
	delete(m.uploads, id)
	m.mu.Unlock()
	if up.path != "" {
		_ = os.Remove(up.path)
	}
	return nil
}

// DiscardTransferArchive releases a finished export after saving/downloading.
func (a *API) DiscardTransferArchive(token string) error {
	m := a.h.transferManager()
	m.mu.Lock()
	ar := m.archives[token]
	if ar == nil {
		m.mu.Unlock()
		return nil
	}
	delete(m.archives, token)
	path := ar.path
	if path != "" && m.archiveUses[token] > 0 {
		m.archiveDeletes[token] = path
		path = ""
	}
	var changed *TransferJob
	for _, st := range m.jobs {
		if st != nil && st.job.DownloadToken == token {
			st.job.DownloadToken = ""
			st.job.UpdatedAt = now()
			cp := cloneTransferJob(st.job)
			changed = &cp
		}
	}
	m.mu.Unlock()
	if path != "" {
		_ = os.Remove(path)
	}
	if changed != nil {
		m.pushJob(*changed)
	}
	return nil
}
