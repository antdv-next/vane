package host

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTransferTestHost(t *testing.T) *Host {
	t.Helper()
	dir := t.TempDir()
	st, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	h := &Host{
		opts:      Options{DataDir: dir, CacheDir: dir, Version: "test"},
		store:     st,
		presets:   []preset{},
		envLoaded: true,
		env:       []string{},
		lives:     map[string]*live{},
	}
	h.opts.Push = func(Push) {}
	t.Cleanup(func() {
		st.flush()
		if h.transfer != nil {
			h.transfer.close()
		}
	})
	return h
}

func seedTransferConversation(t *testing.T, h *Host, m Meta) []Event {
	t.Helper()
	events := []Event{
		{"type": "user_message", "id": "u-" + m.ID, "agentId": m.AgentID, "agentName": m.AgentName, "blocks": []Block{{"type": "text", "text": "帮我修一下 " + m.Title}}, "t": 10},
		{"type": "tool_call", "toolCall": map[string]any{"toolCallId": "tc-" + m.ID, "title": "Edit main.go", "locations": []any{map[string]any{"path": "main.go"}}}, "t": 11},
		{"type": "message_delta", "text": "已经处理 " + m.Title, "t": 12},
		{"type": "turn_end", "stopReason": "end_turn", "t": 13},
	}
	h.store.createWithEvents(m, events)
	return events
}

func waitTransferJob(t *testing.T, api *API, jobID string) TransferJob {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		for _, j := range api.ListTransferJobs() {
			if j.ID == jobID {
				if j.Status != "running" {
					return j
				}
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("transfer job %s did not finish", jobID)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func registerExportAsSource(t *testing.T, h *Host, archiveToken string) TransferInspection {
	t.Helper()
	ar, err := h.transferManager().archive(archiveToken)
	if err != nil {
		t.Fatal(err)
	}
	inspection, err := h.transferManager().registerSource(ar.path, ar.name, false, ar.size)
	if err != nil {
		t.Fatal(err)
	}
	return inspection
}

func equalTransferEvents(t *testing.T, a, b []Event) bool {
	t.Helper()
	aj, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	bj, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Equal(aj, bj)
}

func TestTransferExportPackageAndImportRoundTrip(t *testing.T) {
	h := newTransferTestHost(t)
	api := NewAPI(h)
	work := t.TempDir()
	source := Meta{
		ID:              "source-1",
		Title:           "迁移重构方案",
		TitleLocked:     true,
		AgentID:         "claude-code",
		AgentName:       "Claude Code",
		Cwd:             work,
		AcpSessionID:    "native-session",
		ModelConfigID:   "model",
		ModelValue:      "opus",
		ThoughtConfigID: "thought",
		ThoughtValue:    "high",
		BotID:           "bot-1",
		BotName:         "助手",
		ScheduleJobID:   "job-1",
		ScheduleJobName: "每日巡检",
		Pinned:          true,
		Archived:        true,
		CreatedAt:       101,
		UpdatedAt:       202,
		Preview:         "最后一轮",
		Status:          "idle",
	}
	events := seedTransferConversation(t, h, source)
	other := Meta{ID: "source-2", Title: "不要导出", AgentID: "codex", AgentName: "Codex", Cwd: work, CreatedAt: 1, UpdatedAt: 2}
	seedTransferConversation(t, h, other)
	h.store.flush()

	candidates, err := api.ListTransferCandidates()
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 2 {
		t.Fatalf("candidates = %d, want 2", len(candidates))
	}
	job, err := api.StartTransferExport(TransferExportRequest{IDs: []string{source.ID}})
	if err != nil {
		t.Fatal(err)
	}
	job = waitTransferJob(t, api, job.ID)
	if job.Status != "done" || job.DownloadToken == "" || job.FileName == "" {
		t.Fatalf("export job = %+v", job)
	}
	archive, err := h.transferManager().archive(job.DownloadToken)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(archive.path)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := readTransferManifest(zr)
	zr.Close()
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Conversations) != 1 || manifest.Conversations[0].ID != source.ID {
		t.Fatalf("manifest conversations = %+v", manifest.Conversations)
	}
	if manifest.Conversations[0].TurnCount != 1 || manifest.Conversations[0].EventCount != len(events) {
		t.Fatalf("manifest counts = %+v", manifest.Conversations[0])
	}

	// A package cannot carry runtime state or bindings to the source machine.
	data, err := os.ReadFile(archive.path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("native-session")) || bytes.Contains(data, []byte(`"botId"`)) || bytes.Contains(data, []byte(`"acpSessionId"`)) {
		t.Fatal("export archive leaked native/runtime metadata")
	}

	inspection := registerExportAsSource(t, h, job.DownloadToken)
	if len(inspection.Conversations) != 1 || inspection.Conversations[0].ID != source.ID {
		t.Fatalf("inspection = %+v", inspection)
	}
	if inspection.Conversations[0].TurnCount != 1 || !inspection.Conversations[0].CwdAvailable {
		t.Fatalf("inspection summary = %+v", inspection.Conversations[0])
	}

	importJob, err := api.StartTransferImport(TransferImportRequest{
		Token:    inspection.Token,
		IDs:      []string{source.ID},
		Continue: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	importJob = waitTransferJob(t, api, importJob.ID)
	if importJob.Status != "done" || len(importJob.ImportedIDs) != 1 || len(importJob.Failures) != 0 {
		t.Fatalf("import job = %+v", importJob)
	}
	newID := importJob.ImportedIDs[0]
	if newID == source.ID {
		t.Fatal("import overwrote the source conversation ID")
	}
	imported, ok := h.store.meta(newID)
	if !ok {
		t.Fatal("imported conversation missing")
	}
	if imported.Title != source.Title || !imported.TitleLocked || imported.AgentID != source.AgentID || imported.AgentName != source.AgentName {
		t.Fatalf("imported portable metadata = %+v", imported)
	}
	if imported.AcpSessionID != "" || imported.BotID != "" || imported.ScheduleJobID != "" || imported.ModelValue != "" || imported.ThoughtValue != "" || imported.PendingHandoff || imported.PendingFork {
		t.Fatalf("imported runtime/bindings were not cleared: %+v", imported)
	}
	if imported.Pinned || imported.Archived {
		t.Fatalf("imported should be visible and unpinned: %+v", imported)
	}
	if imported.ImportedFrom != source.ID || imported.ImportedAt == 0 || imported.ImportedCwd != work {
		t.Fatalf("import provenance = %+v", imported)
	}
	if !imported.PendingImport {
		t.Fatal("continue-imported conversation should carry history context once")
	}
	if got := h.store.transcript(newID); !equalTransferEvents(t, got, events) {
		t.Fatalf("imported transcript changed:\n got %#v\nwant %#v", got, events)
	}
	// Source remains untouched and both conversations can be persisted/reloaded.
	h.store.flush()
	reopened, err := openStore(h.opts.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reopened.meta(newID); !ok {
		t.Fatal("imported conversation was not persisted")
	}
	if got := reopened.transcript(newID); !equalTransferEvents(t, got, events) {
		t.Fatalf("reloaded imported transcript differs: %#v", got)
	}
	orig, ok := reopened.meta(source.ID)
	if !ok || orig.AcpSessionID != "native-session" || orig.BotID != "bot-1" {
		t.Fatalf("source metadata was modified: %+v", orig)
	}

	// The import context is injected on the first prompt and can be stripped
	// again for retries, so it never nests.
	blocks, used := h.injectImportContextIfNeeded(imported, []Block{{"type": "text", "text": "继续完成剩余部分"}})
	if !used {
		t.Fatal("imported context was not injected")
	}
	text, _ := blocks[0]["text"].(string)
	for _, want := range []string{importContextOpenTag, "帮我修一下 迁移重构方案", "已经处理 迁移重构方案", "继续完成剩余部分", importContextCloseTag} {
		if !strings.Contains(text, want) {
			t.Fatalf("imported context missing %q:\n%s", want, text)
		}
	}
	cleaned := stripInjectedBlocks(blocks)
	if len(cleaned) != 1 || cleaned[0]["text"] != "继续完成剩余部分" {
		t.Fatalf("stripInjectedBlocks = %#v", cleaned)
	}
	if got := stripDisplayContext(text); got != "继续完成剩余部分" {
		t.Fatalf("stripDisplayContext = %q", got)
	}

	// Importing the same package again creates a distinct copy, never an
	// overwrite.
	again, err := api.StartTransferImport(TransferImportRequest{Token: inspection.Token, IDs: []string{source.ID}, Continue: false})
	if err != nil {
		t.Fatal(err)
	}
	again = waitTransferJob(t, api, again.ID)
	if len(again.ImportedIDs) != 1 || again.ImportedIDs[0] == newID || again.ImportedIDs[0] == source.ID {
		t.Fatalf("second import IDs = %+v", again.ImportedIDs)
	}
	duplicate, _ := h.store.meta(again.ImportedIDs[0])
	if duplicate.PendingImport {
		t.Fatal("history-only import must not inject context")
	}
}

func TestTransferImportRequiresUsableCwdWhenContinuing(t *testing.T) {
	h := newTransferTestHost(t)
	api := NewAPI(h)
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	source := Meta{ID: "missing-cwd", Title: "缺目录", AgentID: "codex", AgentName: "Codex", Cwd: missing, UpdatedAt: 2}
	seedTransferConversation(t, h, source)
	export, err := api.StartTransferExport(TransferExportRequest{IDs: []string{source.ID}})
	if err != nil {
		t.Fatal(err)
	}
	export = waitTransferJob(t, api, export.ID)
	inspection := registerExportAsSource(t, h, export.DownloadToken)
	if inspection.Conversations[0].CwdAvailable {
		t.Fatal("missing cwd unexpectedly marked available")
	}

	// Continuing without a mapping fails this entry and creates nothing.
	job, err := api.StartTransferImport(TransferImportRequest{Token: inspection.Token, IDs: []string{source.ID}, Continue: true})
	if err != nil {
		t.Fatal(err)
	}
	job = waitTransferJob(t, api, job.ID)
	if job.Status != "error" || len(job.ImportedIDs) != 0 || len(job.Failures) != 1 || !strings.Contains(job.Failures[0].Error, "工作目录") {
		t.Fatalf("unmapped continue job = %+v", job)
	}
	if len(h.store.list()) != 1 {
		t.Fatalf("failed import created conversations: %+v", h.store.list())
	}

	// History-only import succeeds without a cwd and never continues the old
	// session implicitly.
	history, err := api.StartTransferImport(TransferImportRequest{Token: inspection.Token, IDs: []string{source.ID}, Continue: false})
	if err != nil {
		t.Fatal(err)
	}
	history = waitTransferJob(t, api, history.ID)
	if len(history.ImportedIDs) != 1 {
		t.Fatalf("history-only import = %+v", history)
	}
	only, _ := h.store.meta(history.ImportedIDs[0])
	if only.Cwd != "" || only.ImportedCwd != missing || only.PendingImport {
		t.Fatalf("history-only imported meta = %+v", only)
	}

	// Mapping the source directory lets a continuing import use the target
	// directory while retaining the origin path.
	target := t.TempDir()
	mapped, err := api.StartTransferImport(TransferImportRequest{
		Token:    inspection.Token,
		IDs:      []string{source.ID},
		Continue: true,
		CwdMap:   map[string]string{missing: target},
	})
	if err != nil {
		t.Fatal(err)
	}
	mapped = waitTransferJob(t, api, mapped.ID)
	if len(mapped.ImportedIDs) != 1 {
		t.Fatalf("mapped import = %+v", mapped)
	}
	im, _ := h.store.meta(mapped.ImportedIDs[0])
	if im.Cwd != target || im.ImportedCwd != missing || !im.PendingImport {
		t.Fatalf("mapped imported meta = %+v", im)
	}
}

func TestTransferArchiveChunksAndNativeSave(t *testing.T) {
	h := newTransferTestHost(t)
	api := NewAPI(h)
	m := Meta{ID: "chunk-source", Title: "分片下载 / 中文", AgentID: "pi", AgentName: "Pi", CreatedAt: 1, UpdatedAt: 2}
	seedTransferConversation(t, h, m)
	job, err := api.StartTransferExport(TransferExportRequest{IDs: []string{m.ID}})
	if err != nil {
		t.Fatal(err)
	}
	job = waitTransferJob(t, api, job.ID)
	if job.Status != "done" {
		t.Fatalf("job = %+v", job)
	}
	archive, err := h.transferManager().archive(job.DownloadToken)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(archive.path)
	if err != nil {
		t.Fatal(err)
	}
	var got []byte
	offset := int64(0)
	for {
		chunk, err := api.ReadTransferArchive(job.DownloadToken, offset, 64*1024)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := base64.StdEncoding.DecodeString(chunk.Data)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, raw...)
		offset += int64(len(raw))
		if chunk.EOF {
			break
		}
		if len(raw) == 0 {
			t.Fatal("chunk made no progress")
		}
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("downloaded chunks differ: got %d bytes, want %d", len(got), len(want))
	}

	h.opts.SaveFile = func(_ context.Context, _, _ string, _ []string) (string, error) { return "", nil }
	if path, err := api.SaveTransferArchive(context.Background(), job.DownloadToken); err != nil || path != "" {
		t.Fatalf("cancelled save = %q, %v; want empty no-op", path, err)
	}
	if _, err := os.Stat(archive.path); err != nil {
		t.Fatalf("cancelled save removed the archive: %v", err)
	}

	var savedTo string
	h.opts.SaveFile = func(_ context.Context, _, suggestedName string, extensions []string) (string, error) {
		if !strings.HasSuffix(suggestedName, ".xchat") || len(extensions) == 0 || extensions[0] != ".xchat" {
			t.Fatalf("save suggestion = %q, %v", suggestedName, extensions)
		}
		savedTo = filepath.Join(t.TempDir(), "保存结果.xchat")
		return savedTo, nil
	}
	path, err := api.SaveTransferArchive(context.Background(), job.DownloadToken)
	if err != nil {
		t.Fatal(err)
	}
	if path != savedTo {
		t.Fatalf("saved path = %q, want %q", path, savedTo)
	}
	copied, err := os.ReadFile(savedTo)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(copied, want) {
		t.Fatal("native save changed archive bytes")
	}
	if err := api.DiscardTransferArchive(job.DownloadToken); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(archive.path); !os.IsNotExist(err) {
		t.Fatalf("discarded archive still exists: %v", err)
	}
}

func TestTransferUploadAndPreview(t *testing.T) {
	h := newTransferTestHost(t)
	api := NewAPI(h)
	m := Meta{ID: "upload-source", Title: "上传测试", AgentID: "claude-code", AgentName: "Claude Code", CreatedAt: 1, UpdatedAt: 2}
	seedTransferConversation(t, h, m)
	export, err := api.StartTransferExport(TransferExportRequest{IDs: []string{m.ID}})
	if err != nil {
		t.Fatal(err)
	}
	export = waitTransferJob(t, api, export.ID)
	archive, _ := h.transferManager().archive(export.DownloadToken)
	data, err := os.ReadFile(archive.path)
	if err != nil {
		t.Fatal(err)
	}
	uploadID, err := api.BeginTransferUpload("上传.xchat", int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for off := 0; off < len(data); off += 32 * 1024 {
		end := off + 32*1024
		if end > len(data) {
			end = len(data)
		}
		if err := api.WriteTransferUpload(uploadID, int64(off), base64.StdEncoding.EncodeToString(data[off:end])); err != nil {
			t.Fatal(err)
		}
	}
	inspection, err := api.FinishTransferUpload(uploadID)
	if err != nil {
		t.Fatal(err)
	}
	if inspection.Name != "上传.xchat" || len(inspection.Conversations) != 1 {
		t.Fatalf("inspection = %+v", inspection)
	}
	preview, err := api.PreviewTransferConversation(TransferPreviewRequest{Token: inspection.Token, ConversationID: m.ID, Package: true})
	if err != nil {
		t.Fatal(err)
	}
	if preview.Title != m.Title || preview.TurnCount != 1 || len(preview.Messages) != 2 {
		t.Fatalf("preview = %+v", preview)
	}
	if preview.Messages[0].Role != "user" || !strings.Contains(preview.Messages[1].Text, "已经处理 上传测试") {
		t.Fatalf("preview messages = %+v", preview.Messages)
	}
	local, err := api.PreviewTransferConversation(TransferPreviewRequest{ConversationID: m.ID})
	if err != nil {
		t.Fatal(err)
	}
	if local.Title != m.Title || len(local.Messages) != 2 {
		t.Fatalf("local preview = %+v", local)
	}
	src, err := h.transferManager().source(inspection.Token)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.DiscardTransferSource(inspection.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src.path); !os.IsNotExist(err) {
		t.Fatalf("discarded upload still exists: %v", err)
	}
}

func TestTransferRejectsRunningAndBrokenPackages(t *testing.T) {
	h := newTransferTestHost(t)
	api := NewAPI(h)
	m := Meta{ID: "busy", Title: "运行中", AgentID: "codex", AgentName: "Codex", CreatedAt: 1, UpdatedAt: 2}
	seedTransferConversation(t, h, m)
	h.liveMu.Lock()
	h.lives[m.ID] = &live{state: LiveState{Status: "running"}}
	h.liveMu.Unlock()

	candidates, err := api.ListTransferCandidates()
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || candidates[0].Exportable || candidates[0].Reason == "" {
		t.Fatalf("running candidate = %+v", candidates)
	}
	if _, err := api.StartTransferExport(TransferExportRequest{IDs: []string{m.ID}}); err == nil {
		t.Fatal("running conversation was allowed to export")
	}
	delete(h.lives, m.ID)

	// send() marks sending before the live state flips to running; export must
	// honor that window too or it can snapshot a half-started turn.
	h.liveMu.Lock()
	h.sending = map[string]bool{m.ID: true}
	h.liveMu.Unlock()
	candidates, err = api.ListTransferCandidates()
	if err != nil {
		t.Fatal(err)
	}
	if candidates[0].Exportable {
		t.Fatal("conversation with an accepted send was allowed to export")
	}
	if _, err := api.StartTransferExport(TransferExportRequest{IDs: []string{m.ID}}); err == nil {
		t.Fatal("accepted-send conversation was allowed to export")
	}
	h.liveMu.Lock()
	delete(h.sending, m.ID)
	h.liveMu.Unlock()

	job, err := api.StartTransferExport(TransferExportRequest{IDs: []string{m.ID}})
	if err != nil {
		t.Fatal(err)
	}
	job = waitTransferJob(t, api, job.ID)
	archive, err := h.transferManager().archive(job.DownloadToken)
	if err != nil {
		t.Fatal(err)
	}

	writeZip := func(name string, files map[string][]byte) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), name)
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(f)
		for n, body := range files {
			w, err := zw.Create(n)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(body); err != nil {
				t.Fatal(err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		return path
	}
	zipFiles := func(src string) map[string][]byte {
		t.Helper()
		zr, err := zip.OpenReader(src)
		if err != nil {
			t.Fatal(err)
		}
		defer zr.Close()
		out := map[string][]byte{}
		for _, zf := range zr.File {
			rc, err := zf.Open()
			if err != nil {
				t.Fatal(err)
			}
			var b bytes.Buffer
			if _, err := b.ReadFrom(rc); err != nil {
				t.Fatal(err)
			}
			rc.Close()
			out[zf.Name] = b.Bytes()
		}
		return out
	}
	files := zipFiles(archive.path)

	future := zipFiles(archive.path)
	var fm transferManifest
	if err := json.Unmarshal(future["manifest.json"], &fm); err != nil {
		t.Fatal(err)
	}
	fm.Version = transferFormatVersion + 1
	future["manifest.json"], _ = json.Marshal(fm)
	if _, err := h.inspectTransferPackage(writeZip("future.xchat", future), "future.xchat", 0); err == nil || !strings.Contains(err.Error(), "版本") {
		t.Fatalf("future version error = %v", err)
	}

	missing := map[string][]byte{"manifest.json": files["manifest.json"]}
	if _, err := h.inspectTransferPackage(writeZip("missing.xchat", missing), "missing.xchat", 0); err == nil || !strings.Contains(err.Error(), "缺少") {
		t.Fatalf("missing conversation error = %v", err)
	}

	corrupt := zipFiles(archive.path)
	corrupt["conversations/"+m.ID+".json"] = append([]byte(nil), corrupt["conversations/"+m.ID+".json"]...)
	corrupt["conversations/"+m.ID+".json"][0] ^= 0xff
	corruptPath := writeZip("corrupt.xchat", corrupt)
	// The manifest is still valid, so listing only needs its index. Corruption
	// must surface when the selected entry is actually read.
	corruptInspection, err := h.inspectTransferPackage(corruptPath, "corrupt.xchat", 0)
	if err != nil {
		t.Fatalf("inspection should not need conversation bodies: %v", err)
	}
	token := transferToken()
	h.transferManager().mu.Lock()
	h.transferManager().sources[token] = &transferSource{name: "corrupt.xchat", path: corruptPath, owned: true}
	h.transferManager().mu.Unlock()
	if _, err := api.PreviewTransferConversation(TransferPreviewRequest{Token: token, ConversationID: corruptInspection.Conversations[0].ID, Package: true}); err == nil || !strings.Contains(err.Error(), "校验") {
		t.Fatalf("corrupt preview error = %v", err)
	}
	badJob, err := api.StartTransferImport(TransferImportRequest{Token: token, IDs: []string{corruptInspection.Conversations[0].ID}})
	if err != nil {
		t.Fatal(err)
	}
	badJob = waitTransferJob(t, api, badJob.ID)
	if badJob.Status != "error" || len(badJob.ImportedIDs) != 0 || len(badJob.Failures) != 1 {
		t.Fatalf("corrupt import job = %+v", badJob)
	}
}

func TestTransferManifestValidationRejectsUnsafePaths(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "unsafe.xchat")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	manifest := transferManifest{
		Format:  transferFormat,
		Version: transferFormatVersion,
		Conversations: []transferManifestEntry{{
			ID:     "safe-id",
			Path:   "../escape.json",
			SHA256: strings.Repeat("0", 64),
			Title:  "bad",
		}},
	}
	body, _ := json.Marshal(manifest)
	w, _ := zw.Create("manifest.json")
	_, _ = w.Write(body)
	_ = zw.Close()
	_ = f.Close()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	if _, err := readTransferManifest(zr); err == nil {
		t.Fatal("unsafe manifest path was accepted")
	}
}

func TestForkOfImportedConversationDropsPendingImport(t *testing.T) {
	h := newTransferTestHost(t)
	parent := Meta{
		ID: "imported-parent", Title: "已导入待继续", AgentID: "codex", AgentName: "Codex",
		Cwd: t.TempDir(), CreatedAt: 1, UpdatedAt: 2,
		ImportedAt: 100, ImportedFrom: "remote-id", ImportedCwd: "/remote/dir", PendingImport: true,
	}
	seedTransferConversation(t, h, parent)
	child, err := h.forkConversation(parent.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if !child.PendingFork {
		t.Fatal("fork child should carry fork context")
	}
	if child.PendingImport || child.ImportedAt != 0 || child.ImportedFrom != "" || child.ImportedCwd != "" {
		t.Fatalf("fork child inherited import state: %+v", child)
	}
}

func TestContextSummaryStripsPreviousInjectionWrappers(t *testing.T) {
	wrapped := "<bot-context>old bot</bot-context>\n\n" +
		"<handoff-context>older handoff</handoff-context>\n\n" +
		"<fork-context>older fork</fork-context>\n\n" +
		"<import-context>older import</import-context>\n\n真正的用户问题"
	events := []Event{
		{"type": "user_message", "id": "u1", "agentName": "Codex", "blocks": []Block{{"type": "text", "text": wrapped}}},
		{"type": "message_delta", "text": "这是回复"},
		{"type": "turn_end", "stopReason": "end_turn"},
	}
	got := buildImportContext(events)
	if !strings.Contains(got, "真正的用户问题") || !strings.Contains(got, "这是回复") {
		t.Fatalf("summary dropped the real turn:\n%s", got)
	}
	for _, old := range []string{"old bot", "older handoff", "older fork", "older import", "<import-context>", "<fork-context>", "<handoff-context>"} {
		if strings.Contains(got, old) {
			t.Fatalf("summary recursively kept %q:\n%s", old, got)
		}
	}
	blocks := []Block{{"type": "text", "text": "<import-context>old</import-context>\n\n<fork-context>old</fork-context>\n\n真实输入"}}
	cleaned := stripInjectedBlocks(blocks)
	if len(cleaned) != 1 || cleaned[0]["text"] != "真实输入" {
		t.Fatalf("nested injected blocks = %#v", cleaned)
	}
}

func TestTransferRejectsOversizedManifestSummary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "huge-title.xchat")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	manifest := transferManifest{
		Format:  transferFormat,
		Version: transferFormatVersion,
		Conversations: []transferManifestEntry{{
			ID: "id", Path: "conversations/id.json", SHA256: strings.Repeat("0", 64),
			Title: strings.Repeat("标题", 400), AgentID: "codex",
		}},
	}
	body, _ := json.Marshal(manifest)
	w, _ := zw.Create("conversations/id.json")
	_, _ = w.Write([]byte(`{"meta":{"id":"id"},"events":[]}`))
	w, _ = zw.Create("manifest.json")
	_, _ = w.Write(body)
	_ = zw.Close()
	_ = f.Close()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	if _, err := readTransferManifest(zr); err == nil {
		t.Fatal("oversized manifest string was accepted")
	}
}
