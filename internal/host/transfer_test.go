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
	for _, listed := range api.ListTransferJobs() {
		if listed.ID == job.ID && listed.DownloadToken != "" {
			t.Fatalf("discarded archive token still advertised: %+v", listed)
		}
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

func TestTransferRejectsEphemeralAndStripsBtwMeta(t *testing.T) {
	h := newTransferTestHost(t)
	api := NewAPI(h)
	m := Meta{
		ID: "btw-1", Title: "旁聊", AgentID: "claude-code", AgentName: "Claude Code",
		Ephemeral: true, BtwParentID: "parent-1", UpdatedAt: 2,
	}
	h.store.createEphemeral(m)
	candidates, err := api.ListTransferCandidates()
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 0 {
		t.Fatalf("ephemeral conversation listed as candidate: %+v", candidates)
	}
	if _, err := api.StartTransferExport(TransferExportRequest{IDs: []string{m.ID}}); err == nil {
		t.Fatal("ephemeral conversation was allowed to export")
	}
	portable := transferPortableMeta(m)
	if portable.Ephemeral || portable.BtwParentID != "" {
		t.Fatalf("portable meta leaked btw state: %+v", portable)
	}
}

func TestTransferValidationRejectsMalformedEvents(t *testing.T) {
	valid := []Event{
		{"type": "user_message", "blocks": []any{map[string]any{"type": "text", "text": "hi"}}},
		{"type": "message_delta", "text": "hello"},
		{"type": "thought_delta", "text": "thinking"},
		{"type": "tool_call", "toolCall": map[string]any{"toolCallId": "tc-1", "status": "in_progress"}},
		{"type": "plan", "entries": []any{map[string]any{"content": "step", "priority": "high", "status": "pending"}}},
		{"type": "permission_request", "requestId": "req-1", "options": []any{map[string]any{"optionId": "allow", "name": "Allow", "kind": "allow_once"}}},
		{"type": "permission_resolved", "requestId": "req-1", "optionId": "allow"},
		{"type": "notice", "level": "info", "text": "note"},
		{"type": "agent_error", "message": "boom"},
		{"type": "turn_end", "stopReason": "end_turn"},
	}
	if err := validateTransferEvents(valid, len(valid)); err != nil {
		t.Fatalf("valid events rejected: %v", err)
	}
	bad := []struct {
		name string
		ev   Event
	}{
		{"blocks not array", Event{"type": "user_message", "blocks": "bad"}},
		{"block missing type", Event{"type": "user_message", "blocks": []any{map[string]any{"text": "x"}}}},
		{"text block non-string text", Event{"type": "user_message", "blocks": []any{map[string]any{"type": "text", "text": 12}}}},
		{"toolCall missing", Event{"type": "tool_call"}},
		{"toolCall not object", Event{"type": "tool_call_update", "toolCall": "bad"}},
		{"plan entries not array", Event{"type": "plan", "entries": "bad"}},
		{"permission options not array", Event{"type": "permission_request", "requestId": "r", "options": "bad"}},
		{"permission missing requestId", Event{"type": "permission_request", "options": []any{}}},
		{"message text non-string", Event{"type": "message_delta", "text": 42}},
		{"turn_end missing stopReason", Event{"type": "turn_end"}},
	}
	for _, tc := range bad {
		if err := validateTransferEvents([]Event{tc.ev}, 1); err == nil {
			t.Errorf("%s was accepted", tc.name)
		}
	}
}

func TestTransferExportRespectsPackageSizeLimit(t *testing.T) {
	h := newTransferTestHost(t)
	api := NewAPI(h)
	m := Meta{ID: "size-source", Title: "超限", AgentID: "codex", AgentName: "Codex", CreatedAt: 1, UpdatedAt: 2}
	seedTransferConversation(t, h, m)
	oldLimit := transferMaxPackageBytes
	transferMaxPackageBytes = 1
	defer func() { transferMaxPackageBytes = oldLimit }()

	job, err := api.StartTransferExport(TransferExportRequest{IDs: []string{m.ID}})
	if err != nil {
		t.Fatal(err)
	}
	job = waitTransferJob(t, api, job.ID)
	if job.Status != "error" || !strings.Contains(job.Error, "上限") || job.DownloadToken != "" {
		t.Fatalf("oversized export job = %+v", job)
	}
	tm := h.transferManager()
	tm.mu.Lock()
	archives := len(tm.archives)
	tm.mu.Unlock()
	if archives != 0 {
		t.Fatalf("oversized export left %d archive(s) behind", archives)
	}
}

func TestDiscardTransferUploadRemovesTempFile(t *testing.T) {
	h := newTransferTestHost(t)
	api := NewAPI(h)
	id, err := api.BeginTransferUpload("partial.xchat", 1024)
	if err != nil {
		t.Fatal(err)
	}
	tm := h.transferManager()
	tm.mu.Lock()
	up := tm.uploads[id]
	tm.mu.Unlock()
	if up == nil {
		t.Fatal("upload session missing")
	}
	if err := api.DiscardTransferUpload(id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(up.path); !os.IsNotExist(err) {
		t.Fatalf("discarded upload still exists: %v", err)
	}
	if err := api.WriteTransferUpload(id, 0, base64.StdEncoding.EncodeToString([]byte("x"))); err == nil {
		t.Fatal("write succeeded after upload was discarded")
	}
}

func TestDiscardTransferSourceDefersDeletionUntilImportReleases(t *testing.T) {
	h := newTransferTestHost(t)
	api := NewAPI(h)
	tm := h.transferManager()
	path := filepath.Join(t.TempDir(), "pinned.xchat")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	tm.mu.Lock()
	tm.sources["tok"] = &transferSource{name: "pinned.xchat", path: path, size: 1, owned: true}
	tm.mu.Unlock()
	if _, err := tm.acquireSource("tok"); err != nil {
		t.Fatal(err)
	}
	if err := api.DiscardTransferSource("tok"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("source file deleted while import still holds it: %v", err)
	}
	tm.releaseSourceUse("tok")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("source file not deleted after import released it: %v", err)
	}
}

func TestReplaceTransferFileKeepsNewContentsAndCleansBackup(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "export.xchat")
	tmpPath := filepath.Join(dir, "new.tmp")
	if err := os.WriteFile(dest, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmpPath, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := replaceTransferFile(tmpPath, dest); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Fatalf("dest = %q, want new", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".xchat-old-") {
			t.Fatalf("backup file left behind: %s", entry.Name())
		}
	}
}

func TestTransferRejectsRelativeCwdAndSupportsRemap(t *testing.T) {
	h := newTransferTestHost(t)
	existingDir := t.TempDir()
	remappedDir := t.TempDir()

	for _, rel := range []string{".", "..", "relative/subdir"} {
		entry := transferManifestEntry{
			ID:        "rel",
			Path:      "conversations/rel.json",
			SHA256:    strings.Repeat("0", 64),
			Title:     "relative cwd",
			AgentID:   "codex",
			AgentName: "Codex",
			Cwd:       rel,
		}
		if _, err := h.importTransferMeta(Meta{}, entry, TransferImportRequest{Continue: true}, now()); err == nil {
			t.Fatalf("relative cwd %q was accepted with continue=true", rel)
		}
		got, err := h.importTransferMeta(Meta{}, entry, TransferImportRequest{Continue: false}, now())
		if err != nil {
			t.Fatalf("relative cwd %q with continue=false failed: %v", rel, err)
		}
		if got.Cwd != "" {
			t.Fatalf("relative cwd %q resolved to %q, want empty", rel, got.Cwd)
		}
		if got.ImportedCwd != rel {
			t.Fatalf("ImportedCwd = %q, want %q", got.ImportedCwd, rel)
		}
	}

	// Relative mapped directory must also be rejected.
	if _, err := h.importTransferMeta(Meta{}, transferManifestEntry{
		ID: "id1", Title: "t", AgentID: "codex", Cwd: "/nonexistent/source",
	}, TransferImportRequest{
		Continue: true,
		CwdMap:   map[string]string{"/nonexistent/source": ".."},
	}, now()); err == nil {
		t.Fatal("relative mapped directory was accepted")
	}

	// Existing local directory can still be remapped, and whitespace-padded source cwds match trimmed keys.
	paddedCwd := "  " + existingDir + "  "
	got, err := h.importTransferMeta(Meta{}, transferManifestEntry{
		ID: "id2", Title: "t", AgentID: "codex", Cwd: paddedCwd,
	}, TransferImportRequest{
		Continue: true,
		CwdMap:   map[string]string{existingDir: remappedDir},
	}, now())
	if err != nil {
		t.Fatalf("remap existing cwd failed: %v", err)
	}
	if got.Cwd != filepath.Clean(remappedDir) {
		t.Fatalf("remapped cwd = %q, want %q", got.Cwd, filepath.Clean(remappedDir))
	}

	// inspectTransferPackage must mark relative cwds unavailable.
	pkgPath := filepath.Join(t.TempDir(), "rel-cwd.xchat")
	f, err := os.Create(pkgPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	manifest := transferManifest{
		Format:  transferFormat,
		Version: transferFormatVersion,
		Conversations: []transferManifestEntry{{
			ID: "rel1", Path: "conversations/rel1.json", SHA256: strings.Repeat("0", 64),
			Title: "dotdot", AgentID: "codex", Cwd: "..",
		}, {
			ID: "abs1", Path: "conversations/abs1.json", SHA256: strings.Repeat("0", 64),
			Title: "existing", AgentID: "codex", Cwd: paddedCwd,
		}},
	}
	mb, _ := json.Marshal(manifest)
	for _, name := range []string{"conversations/rel1.json", "conversations/abs1.json"} {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte(`{"meta":{"id":"x"},"events":[]}`))
	}
	w, _ := zw.Create("manifest.json")
	_, _ = w.Write(mb)
	_ = zw.Close()
	_ = f.Close()

	insp, err := h.inspectTransferPackage(pkgPath, "rel-cwd.xchat", 128)
	if err != nil {
		t.Fatal(err)
	}
	if insp.Conversations[0].CwdAvailable {
		t.Fatal("relative cwd '..' marked CwdAvailable=true")
	}
	if !insp.Conversations[1].CwdAvailable || insp.Conversations[1].Cwd != existingDir {
		t.Fatalf("existing abs cwd summary = %+v, want CwdAvailable=true and trimmed Cwd=%q", insp.Conversations[1], existingDir)
	}
}

func TestTransferManagerFallbackTempDirUsesAppSubdir(t *testing.T) {
	tm := newTransferManager(&Host{})
	want := filepath.Join(os.TempDir(), "x-chat", "transfer")
	if tm.dir != want {
		t.Fatalf("fallback transfer dir = %q, want %q", tm.dir, want)
	}
}

func TestTransferRejectsOversizedManifestBotName(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "huge-bot.xchat")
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
			Title: "ok", AgentID: "codex", BotName: strings.Repeat("b", 121),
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
		t.Fatal("oversized manifest botName was accepted")
	}
}

func TestDiscardTransferArchiveDefersDeletionUntilReadReleases(t *testing.T) {
	h := newTransferTestHost(t)
	api := NewAPI(h)
	tm := h.transferManager()
	path := filepath.Join(t.TempDir(), "export.xchat")
	if err := os.WriteFile(path, []byte("zipdata"), 0o600); err != nil {
		t.Fatal(err)
	}
	tm.mu.Lock()
	tm.archives["arch-tok"] = &transferArchive{path: path, name: "export.xchat", size: 7}
	tm.mu.Unlock()
	if _, err := tm.acquireArchive("arch-tok"); err != nil {
		t.Fatal(err)
	}
	if err := api.DiscardTransferArchive("arch-tok"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("archive file deleted while reader still holds it: %v", err)
	}
	tm.releaseArchiveUse("arch-tok")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("archive file not deleted after reader released it: %v", err)
	}
}
