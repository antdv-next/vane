package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/antdv-next/x-chat/internal/agentclient"
	"github.com/antdv-next/x-chat/internal/host"
)

func TestAgentCLIRejectsPlaintextTokenAndNoLocalMinting(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := runAgentCLI([]string{"list", "--token", "vane_at_leak"}, &out, &errBuf); code == 0 {
		t.Fatalf("expected --token rejected with non-zero exit code")
	}
	if !strings.Contains(errBuf.String(), "VANE_TOKEN") {
		t.Fatalf("expected actionable token guidance, got: %s", errBuf.String())
	}

	for _, forbidden := range [][]string{{"token", "create"}, {"policy"}, {"admin"}} {
		out.Reset()
		errBuf.Reset()
		if code := runAgentCLI(forbidden, &out, &errBuf); code == 0 {
			t.Fatalf("expected %v rejected with non-zero exit code", forbidden)
		}
		if !strings.Contains(errBuf.String(), "桌面端") {
			t.Fatalf("expected desktop-only message for %v, got: %s", forbidden, errBuf.String())
		}
	}

	// Reject plaintext --relay-token flag and never print VANE_RELAY_TOKEN on -h or bogus flags.
	t.Setenv(agentclient.EnvRelayToken, "SUPER_SECRET_RELAY_TOKEN_DO_NOT_PRINT")
	out.Reset()
	errBuf.Reset()
	if code := runAgentCLI([]string{"list", "--relay-token", "leak"}, &out, &errBuf); code == 0 {
		t.Fatalf("expected --relay-token rejected")
	}
	out.Reset()
	errBuf.Reset()
	_ = runAgentCLI([]string{"list", "-h"}, &out, &errBuf)
	if strings.Contains(out.String()+errBuf.String(), "SUPER_SECRET_RELAY_TOKEN_DO_NOT_PRINT") {
		t.Fatalf("help output leaked VANE_RELAY_TOKEN!")
	}
	out.Reset()
	errBuf.Reset()
	if code := runAgentCLI([]string{"get", "task-1", "--json"}, &out, &errBuf); code == 0 {
		t.Fatalf("expected trailing flag after positional arg rejected")
	}

	// Human output displays filePath, detail, and detailTruncated warning.
	out.Reset()
	printAgentCLIHuman(&out, host.TaskSnapshot{
		TaskID: "task-1", State: "waiting_permission", AgentID: "claude-code",
		PendingRequests: []host.TaskPendingPermission{{
			RequestID: "req-1", ToolCallTitle: "Edit", ToolCallKind: "edit",
			FilePath: "/repo/a.go", Detail: `{"path":"/repo/a.go"}`, DetailTruncated: true,
			Options: []host.TaskPermissionOption{{OptionID: "r1", Kind: "reject_once", Name: "拒绝"}},
		}},
	})
	rendered := out.String()
	if !strings.Contains(rendered, "/repo/a.go") || !strings.Contains(rendered, "detailTruncated=true") {
		t.Fatalf("expected human output to include filePath and detailTruncated warning, got:\n%s", rendered)
	}
}

func TestAgentCLIListJSONEndToEnd(t *testing.T) {
	h, err := host.New(host.Options{
		DataDir:  t.TempDir(),
		CacheDir: t.TempDir(),
		Version:  "0.1.5-test",
		Mode:     "desktop",
		Push:     func(host.Push) {},
	})
	if err != nil {
		t.Fatalf("host.New: %v", err)
	}
	defer h.Close()

	admin := host.NewAgentAdmin(h)
	if _, err := admin.SavePolicy(host.AgentAccessPolicy{
		Enabled:             true,
		AllowRoots:          []string{t.TempDir()},
		AllowedAgentIDs:     []string{"claude-code"},
		PermissionMode:      "passthrough",
		MaxConcurrentTasks:  10,
		MaxSubmitsPerMinute: 30,
	}, false); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	created, err := admin.CreateCredential("cli-test", 0)
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}
	h.Remote().ApplySettings(host.RemoteSettings{Enabled: true, ListenAddr: "127.0.0.1:0"})
	mux := http.NewServeMux()
	h.Remote().MountRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/remote/ws"
	t.Setenv(agentclient.EnvToken, created.Token)

	var out, errBuf bytes.Buffer
	code := runAgentCLI([]string{"list", "--url", wsURL, "--host-pub-key", created.HostPubKey, "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("vane agent list --json exited %d: stderr=%s", code, errBuf.String())
	}
	var snaps []host.TaskSnapshot
	if err := json.Unmarshal(out.Bytes(), &snaps); err != nil {
		t.Fatalf("invalid JSON output from vane agent list --json: %v\noutput=%s", err, out.String())
	}
	if len(snaps) != 0 {
		t.Fatalf("expected 0 tasks, got %+v", snaps)
	}
}
