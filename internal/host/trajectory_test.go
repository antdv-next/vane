package host

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antdv-next/x-chat/internal/sidecar"
	"github.com/klauspost/compress/zstd"
)

func writeTrajectoryFixture(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func zstdCompressFixture(t *testing.T, data string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(data)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestTrajectoryAgentKind(t *testing.T) {
	cases := map[string]string{
		"claude-code":  "claude",
		"codebuddy":    "codebuddy",
		"qoder":        "qoder",
		"command-code": "command-code",
		"Command Code": "command-code",
		"pi":           "pi",
		"pi-coding":    "pi",
		"oh-my-pi":     "oh-my-pi",
		"omp":          "oh-my-pi",
		"codex":        "codex",
		"dsh":          "dsh",
		"dsh-cli":      "dsh",
		"grok":         "grok",
		"opencode":     "opencode",
		"antigravity":  "",
	}
	for id, want := range cases {
		if got := trajectoryAgentKind(id); got != want {
			t.Errorf("trajectoryAgentKind(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestSessionTrajectorySafeIDs(t *testing.T) {
	uuid := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	for _, id := range []string{uuid, strings.ToUpper(uuid), "ses_abcd", "session-abcd"} {
		if !isSafeTrajectorySessionID(id) {
			t.Errorf("expected %q to be a safe trajectory id", id)
		}
	}
	for _, id := range []string{
		"",
		"abc",
		"../" + uuid,
		"ses_a",
		"session-ab",
		"ses_abc/def",
		"session-abc/def",
		"foo-1234",
		"ses_" + strings.Repeat("a", 125),
	} {
		if isSafeTrajectorySessionID(id) {
			t.Errorf("expected %q to be rejected", id)
		}
	}
}

func TestSessionTrajectoryClaudeFamilyEnvOverrides(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	sid := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"

	qoderRoot := filepath.Join(home, "qoder-config")
	t.Setenv("QODER_CONFIG_DIR", qoderRoot)
	writeTrajectoryFixture(t, filepath.Join(qoderRoot, "projects", "-proj", sid+".jsonl"), []byte("{\"qoder\":1}\n"))
	if got, err := (&API{}).SessionTrajectory("qoder", sid); err != nil || got != "{\"qoder\":1}\n" {
		t.Fatalf("qoder log = %q, err = %v", got, err)
	}

	commandRoot := filepath.Join(home, "command-config")
	t.Setenv("COMMANDCODE_CONFIG_DIR", commandRoot)
	writeTrajectoryFixture(t, filepath.Join(commandRoot, "projects", "-proj", sid+".jsonl"), []byte("{\"command\":1}\n"))
	if got, err := (&API{}).SessionTrajectory("command-code", sid); err != nil || got != "{\"command\":1}\n" {
		t.Fatalf("command-code log = %q, err = %v", got, err)
	}
}

func TestSessionTrajectoryPiFamilyRecursive(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	sid := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"

	piDir := filepath.Join(home, "pi-agent")
	t.Setenv("PI_CODING_AGENT_DIR", piDir)
	writeTrajectoryFixture(
		t,
		filepath.Join(piDir, "sessions", "--repo--", "2026-12-08T15-47-28-145Z_"+sid+".jsonl"),
		[]byte("{\"pi\":1}\n"),
	)
	if got, err := (&API{}).SessionTrajectory("pi", sid); err != nil || got != "{\"pi\":1}\n" {
		t.Fatalf("pi log = %q, err = %v", got, err)
	}

	ompDir := filepath.Join(home, "omp-agent")
	t.Setenv("OMP_CODING_AGENT_DIR", ompDir)
	writeTrajectoryFixture(
		t,
		filepath.Join(ompDir, "sessions", "nested", "2026-12-24T02-34-19-496Z_"+sid+".jsonl"),
		[]byte("{\"omp\":1}\n"),
	)
	if got, err := (&API{}).SessionTrajectory("omp", sid); err != nil || got != "{\"omp\":1}\n" {
		t.Fatalf("omp log = %q, err = %v", got, err)
	}
}

func TestSessionTrajectoryCodexFormatsAndZstdTail(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")

	plainID := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	writeTrajectoryFixture(
		t,
		filepath.Join(home, ".codex", "sessions", "2026", "12", "24", "rollout-2026-12-24T00-00-00-"+plainID+".jsonl"),
		[]byte("{\"plain\":1}\n"),
	)
	if got, err := (&API{}).SessionTrajectory("codex", plainID); err != nil || got != "{\"plain\":1}\n" {
		t.Fatalf("plain codex log = %q, err = %v", got, err)
	}

	archivedID := "bbbbbbbb-cccc-4ddd-8eee-ffffffffffff"
	writeTrajectoryFixture(
		t,
		filepath.Join(home, ".codex", "archived_sessions", "rollout-2026-12-24T00-00-00-"+archivedID+".jsonl.zstd"),
		zstdCompressFixture(t, "{\"archived\":1}\n"),
	)
	if got, err := (&API{}).SessionTrajectory("codex", archivedID); err != nil || got != "{\"archived\":1}\n" {
		t.Fatalf("archived codex log = %q, err = %v", got, err)
	}

	truncatedID := "cccccccc-dddd-4eee-8fff-aaaaaaaaaaaa"
	payload := "prefix\n" + strings.Repeat("x", maxTrajectoryBytes+100) + "\nTAIL\n"
	writeTrajectoryFixture(
		t,
		filepath.Join(home, ".codex", "sessions", "2026", "12", "24", "rollout-2026-12-24T00-00-00-"+truncatedID+".jsonl.zst"),
		zstdCompressFixture(t, payload),
	)
	got, err := (&API{}).SessionTrajectory("codex", truncatedID)
	if err != nil || got != "TAIL\n" {
		t.Fatalf("truncated codex log = %q (len %d), err = %v", got, len(got), err)
	}
}

func TestSessionTrajectoryDshLogSelection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dshRoot := filepath.Join(home, "dsh")
	t.Setenv("DSH_HOME", dshRoot)
	sessions := filepath.Join(dshRoot, "sessions")

	id := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	dir := filepath.Join(sessions, id)
	writeTrajectoryFixture(t, filepath.Join(dir, "session.v1.jsonl"), []byte("{\"v\":1}\n"))
	writeTrajectoryFixture(t, filepath.Join(dir, "session.v2.jsonl"), []byte("{\"v\":2}\n"))
	writeTrajectoryFixture(t, filepath.Join(dir, "session.v2.jsonl.zstd"), zstdCompressFixture(t, "{\"v\":\"2z\"}\n"))
	if got, err := (&API{}).SessionTrajectory("dsh", id); err != nil || got != "{\"v\":\"2z\"}\n" {
		t.Fatalf("dsh zstd log = %q, err = %v", got, err)
	}

	prefixedID := "bbbbbbbb-cccc-4ddd-8eee-ffffffffffff"
	writeTrajectoryFixture(
		t,
		filepath.Join(sessions, prefixedID, "session.v3.jsonl"),
		[]byte("{\"v\":3}\n"),
	)
	if got, err := (&API{}).SessionTrajectory("dsh", "session-"+prefixedID); err != nil || got != "{\"v\":3}\n" {
		t.Fatalf("prefixed dsh log = %q, err = %v", got, err)
	}
}

func TestSessionTrajectoryGrokHeaders(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	grokRoot := filepath.Join(home, "grok")
	t.Setenv("GROK_HOME", grokRoot)
	sid := "session-grok-abc123"
	dir := filepath.Join(grokRoot, "sessions", "workspace", sid)
	writeTrajectoryFixture(t, filepath.Join(dir, "summary.json"), []byte(`{"info":{"id":"grok-sid","cwd":"/repo"},"current_model_id":"grok-4.6"}`))
	writeTrajectoryFixture(t, filepath.Join(dir, "system_prompt.txt"), []byte("be nice"))
	writeTrajectoryFixture(t, filepath.Join(dir, "updates.jsonl"), []byte("{\"method\":\"session/update\"}\n"))

	got, err := (&API{}).SessionTrajectory("grok", sid)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 3 {
		t.Fatalf("grok lines = %d: %q", len(lines), got)
	}
	var summary struct {
		Type    string `json:"type"`
		Summary struct {
			Info struct {
				ID  string `json:"id"`
				Cwd string `json:"cwd"`
			} `json:"info"`
			CurrentModelID string `json:"current_model_id"`
		} `json:"summary"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Type != "grok-summary" || summary.Summary.Info.ID != "grok-sid" || summary.Summary.Info.Cwd != "/repo" || summary.Summary.CurrentModelID != "grok-4.6" {
		t.Fatalf("summary line = %+v", summary)
	}
	var system struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &system); err != nil {
		t.Fatal(err)
	}
	if system.Type != "grok-system" || system.Text != "be nice" {
		t.Fatalf("system line = %+v", system)
	}
	if lines[2] != `{"method":"session/update"}` {
		t.Fatalf("updates line = %q", lines[2])
	}
}

func TestSessionTrajectoryOpenCodeLegacy(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)
	storage := filepath.Join(xdg, "opencode", "storage")
	sid := "ses_legacytest123"
	writeTrajectoryFixture(t, filepath.Join(storage, "session", "proj", sid+".json"), []byte(`{"id":"`+sid+`","directory":"/repo"}`))

	writeTrajectoryFixture(t, filepath.Join(storage, "message", sid, "m1.json"), []byte(`{"id":"m1","time":{"created":100}}`))
	writeTrajectoryFixture(t, filepath.Join(storage, "part", "m1", "0001.json"), []byte(`{"type":"text","text":"hello","time":{"start":100,"end":100}}`))
	writeTrajectoryFixture(t, filepath.Join(storage, "message", sid, "m2.json"), []byte(`{"id":"m2","time":{"created":200}}`))
	writeTrajectoryFixture(t, filepath.Join(storage, "part", "m2", "0001.json"), []byte(`{"type":"text","text":"world","time":{"start":200,"end":200}}`))

	got, err := (&API{}).SessionTrajectory("opencode", sid)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
		Messages []struct {
			Message struct {
				ID string `json:"id"`
			} `json:"message"`
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(got), &doc); err != nil {
		t.Fatalf("opencode legacy json: %v: %q", err, got)
	}
	if doc.Session.ID != sid || len(doc.Messages) != 2 {
		t.Fatalf("opencode legacy doc = %+v", doc)
	}
	if doc.Messages[0].Message.ID != "m1" || len(doc.Messages[0].Parts) != 1 || doc.Messages[0].Parts[0].Text != "hello" {
		t.Fatalf("first legacy message = %+v", doc.Messages[0])
	}
	if doc.Messages[1].Message.ID != "m2" || len(doc.Messages[1].Parts) != 1 || doc.Messages[1].Parts[0].Text != "world" {
		t.Fatalf("second legacy message = %+v", doc.Messages[1])
	}

	if got, err := (&API{}).SessionTrajectory("opencode", "ses_missing123456"); err != nil || got != "" {
		t.Fatalf("missing opencode log = %q, err = %v", got, err)
	}
}

func TestSessionTrajectoryOpenCodeSQLite(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	if len(sidecar.Script()) == 0 {
		t.Skip("sidecar not built (pnpm build:sidecar)")
	}
	dataHome := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dataHome)
	dbPath := filepath.Join(dataHome, "opencode", "opencode.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	const sid = "ses_sqlite123"
	script := `
import { DatabaseSync } from "node:sqlite";
const db = new DatabaseSync(process.env.XQ_TEST_DB);
db.exec("CREATE TABLE session_v2 (id TEXT PRIMARY KEY, directory TEXT); CREATE TABLE session_message (id TEXT PRIMARY KEY, session_id TEXT, seq INTEGER, time_created INTEGER, type TEXT, data TEXT); CREATE TABLE session_part (id TEXT PRIMARY KEY, message_id TEXT, session_id TEXT, ordinal INTEGER, time_created INTEGER, time_updated INTEGER, type TEXT, call_id TEXT, data TEXT);");
db.prepare("INSERT INTO session_v2 (id, directory) VALUES (?, ?)").run(process.env.XQ_TEST_SID, "/repo");
const insertMessage = db.prepare("INSERT INTO session_message (id, session_id, seq, time_created, type, data) VALUES (?, ?, ?, ?, ?, ?)");
insertMessage.run("m1", process.env.XQ_TEST_SID, 1, 1000, "user", JSON.stringify({ time: { created: 1000 }, text: "hello" }));
insertMessage.run("m2", process.env.XQ_TEST_SID, 2, 2000, "assistant", JSON.stringify({ time: { created: 2000 }, model: { id: "big-pickle", providerID: "opencode" }, content: [] }));
db.prepare("INSERT INTO session_part (id, message_id, session_id, ordinal, time_created, time_updated, type, call_id, data) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)").run("p1", "m2", process.env.XQ_TEST_SID, 0, 2100, 2200, "text", null, JSON.stringify({ type: "text", text: "hi" }));
db.close();
`
	cmd := exec.Command("node", "--input-type=module", "-e", script)
	cmd.Env = append(os.Environ(), "XQ_TEST_DB="+dbPath, "XQ_TEST_SID="+sid)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("node:sqlite unavailable: %v: %s", err, out)
	}

	_, api := newTestSpaceHost(t)
	got, err := api.SessionTrajectory("opencode", sid)
	if err != nil {
		t.Fatal(err)
	}
	if got == "" {
		t.Fatal("opencode sqlite trajectory was empty")
	}
	var doc struct {
		Session struct {
			ID        string `json:"id"`
			Directory string `json:"directory"`
		} `json:"session"`
		Messages []struct {
			Message struct {
				ID   string `json:"id"`
				Data string `json:"data"`
			} `json:"message"`
			Parts []struct {
				Data string `json:"data"`
			} `json:"parts"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(got), &doc); err != nil {
		t.Fatalf("opencode sqlite json: %v: %q", err, got)
	}
	if doc.Session.ID != sid || doc.Session.Directory != "/repo" || len(doc.Messages) != 2 {
		t.Fatalf("opencode sqlite doc = %+v", doc)
	}
	if !strings.Contains(doc.Messages[0].Message.Data, "hello") {
		t.Fatalf("first message data = %q", doc.Messages[0].Message.Data)
	}
	if doc.Messages[1].Message.ID != "m2" || len(doc.Messages[1].Parts) != 1 || !strings.Contains(doc.Messages[1].Parts[0].Data, "hi") {
		t.Fatalf("second message = %+v", doc.Messages[1])
	}
}
