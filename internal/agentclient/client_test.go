package agentclient

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"github.com/antdv-next/x-chat/internal/host"
)

func TestLoadTokenAnd0600Enforcement(t *testing.T) {
	if err := RejectPlaintextTokenFlag([]string{"submit", "--token", "secret"}); err == nil {
		t.Fatalf("expected --token rejected")
	}
	if err := RejectPlaintextTokenFlag([]string{"--token=secret"}); err == nil {
		t.Fatalf("expected --token= rejected")
	}
	if err := RejectPlaintextTokenFlag([]string{"--token-file", "/tmp/tok"}); err != nil {
		t.Fatalf("expected --token-file allowed, got %v", err)
	}

	t.Setenv(EnvToken, "vane_at_env_token_1234567890abcdef")
	tok, err := LoadToken("")
	if err != nil || tok != "vane_at_env_token_1234567890abcdef" {
		t.Fatalf("LoadToken from env failed: tok=%q err=%v", tok, err)
	}

	dir := t.TempDir()
	goodFile := filepath.Join(dir, "good.tok")
	if err := os.WriteFile(goodFile, []byte("vane_at_file_token_1234567890abcdef\n"), 0o600); err != nil {
		t.Fatalf("write good token file: %v", err)
	}
	tok, err = LoadToken(goodFile)
	if err != nil || tok != "vane_at_file_token_1234567890abcdef" {
		t.Fatalf("LoadToken from 0600 file failed: tok=%q err=%v", tok, err)
	}

	if runtime.GOOS != "windows" {
		badFile := filepath.Join(dir, "bad.tok")
		if err := os.WriteFile(badFile, []byte("vane_at_world_readable"), 0o644); err != nil {
			t.Fatalf("write bad token file: %v", err)
		}
		if _, err := LoadToken(badFile); err == nil {
			t.Fatalf("expected 0644 token file to be rejected on Unix")
		}
	}
}

func TestAgentClientAbortsBeforeSendingTokenOnMITM(t *testing.T) {
	expectedPub, _, _ := ed25519.GenerateKey(rand.Reader)
	roguePub, roguePriv, _ := ed25519.GenerateKey(rand.Reader)

	for _, tc := range []struct {
		name      string
		sendPub   ed25519.PublicKey
		tamperSig bool
	}{
		{name: "wrong_host_pubkey", sendPub: roguePub, tamperSig: false},
		{name: "bad_server_sig", sendPub: expectedPub, tamperSig: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var authFrameReceived atomic.Bool
			srv := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
				defer ws.Close()
				var rawHello string
				if err := websocket.Message.Receive(ws, &rawHello); err != nil {
					return
				}
				var ch clientHello
				_ = json.Unmarshal([]byte(rawHello), &ch)
				cPub, _ := b64uDecode(ch.ClientPubKey)
				cEph, _ := b64uDecode(ch.ClientEphemeral)
				cNonce, _ := b64uDecode(ch.ClientNonce)

				sEph, _ := ecdh.X25519().GenerateKey(rand.Reader)
				sNonce := make([]byte, 16)
				_, _ = rand.Read(sNonce)

				tr := agentTranscript(cPub, cEph, cNonce, tc.sendPub, sEph.PublicKey().Bytes(), sNonce)
				msg := append([]byte("agent-server:"), tr...)
				sig := ed25519.Sign(roguePriv, msg)
				if tc.tamperSig {
					sig[0] ^= 0xff
				}
				shBytes, _ := json.Marshal(serverHello{
					Type:            "server_hello",
					DeviceID:        "fake-dev",
					DeviceName:      "fake",
					HostPubKey:      b64uEncode(tc.sendPub),
					ServerEphemeral: b64uEncode(sEph.PublicKey().Bytes()),
					ServerNonce:     b64uEncode(sNonce),
					ServerSig:       b64uEncode(sig),
				})
				_ = websocket.Message.Send(ws, string(shBytes))

				// Wait briefly to assert the client NEVER sends the encrypted token frame.
				_ = ws.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
				var extra []byte
				if err := websocket.Message.Receive(ws, &extra); err == nil {
					authFrameReceived.Store(true)
				}
			}))
			defer srv.Close()

			c, err := New(Config{
				URL:        "ws" + strings.TrimPrefix(srv.URL, "http"),
				HostPubKey: b64uEncode(expectedPub),
				Token:      "vane_at_super_secret_token_never_leak",
			})
			if err != nil {
				t.Fatalf("New client: %v", err)
			}
			defer c.Close()

			if err := c.Connect(context.Background()); err == nil {
				t.Fatalf("expected handshake to fail for %s", tc.name)
			}
			if authFrameReceived.Load() {
				t.Fatalf("client MUST NOT transmit token when %s fails", tc.name)
			}
		})
	}
}

func startRealDesktopGateway(t *testing.T) (*host.Host, string, string, string, string) {
	t.Helper()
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
	t.Cleanup(func() { h.Close() })

	workDir := t.TempDir()
	admin := host.NewAgentAdmin(h)
	if _, err := admin.SavePolicy(host.AgentAccessPolicy{
		Enabled:             true,
		AllowRoots:          []string{workDir},
		AllowedAgentIDs:     []string{"claude-code"},
		PermissionMode:      "passthrough",
		MaxConcurrentTasks:  10,
		MaxSubmitsPerMinute: 30,
	}, false); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	created, err := admin.CreateCredential("e2e-mcp", 0)
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}
	h.Remote().ApplySettings(host.RemoteSettings{Enabled: true, ListenAddr: "127.0.0.1:0"})
	mux := http.NewServeMux()
	h.Remote().MountRoutes(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/remote/ws"
	return h, wsURL, created.HostPubKey, created.Token, workDir
}

func TestAgentClientEndToEndGatewayReconnectAndMCP(t *testing.T) {
	h, wsURL, hostPub, token, workDir := startRealDesktopGateway(t)

	client, err := New(Config{
		URL:               wsURL,
		HostPubKey:        hostPub,
		Token:             token,
		ClientName:        "e2e-test-client",
		HeartbeatInterval: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("New client: %v", err)
	}
	defer client.Close()

	ctx := context.Background()
	tasks, err := client.List(ctx, host.ListTasksRequest{})
	if err != nil || len(tasks) != 0 {
		t.Fatalf("initial List failed: tasks=%+v err=%v", tasks, err)
	}

	// Simulate network disconnect without revoking credential -> client reconnects transparently.
	h.Remote().DisconnectAllAgentSessions()
	time.Sleep(50 * time.Millisecond)

	tasksAfterDrop, err := client.List(ctx, host.ListTasksRequest{})
	if err != nil || len(tasksAfterDrop) != 0 {
		t.Fatalf("List after reconnect failed: tasks=%+v err=%v", tasksAfterDrop, err)
	}

	// Exercise MCP stdio server over in-memory pipes (verifying 2025-06-18 negotiation,
	// parse error "id":null, object structuredContent on list_tasks, and submit_task).
	mcp := NewMCPServer(client, "0.1.5-test")
	in := strings.Join([]string{
		`{invalid json`,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_tasks","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"submit_task","arguments":{"idempotencyKey":"mcp-k1","agentId":"claude-code","cwd":` + jsonString(workDir) + `,"prompt":"echo hello"}}}`,
	}, "\n") + "\n"

	var outBuf bytes.Buffer
	if err := mcp.ServeStdio(ctx, strings.NewReader(in), &outBuf); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(outBuf.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 JSON-RPC responses (parse error + 4 requests), got %d:\n%s", len(lines), outBuf.String())
	}

	byID := map[string]string{}
	for _, ln := range lines {
		var env struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.Unmarshal([]byte(ln), &env)
		byID[strings.TrimSpace(string(env.ID))] = ln
	}

	// Parse error response MUST include explicit `"id":null` (JSON-RPC 2.0).
	if !strings.Contains(byID["null"], `"id":null`) {
		t.Fatalf("expected parse error response to include explicit \"id\":null, got: %s", byID["null"])
	}

	// Response 2: tools/list must expose the exact 6 RFC 0003 tools.
	var listResp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(byID["2"]), &listResp); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	wantTools := map[string]bool{
		"submit_task": true, "get_task": true, "wait_task": true,
		"cancel_task": true, "respond_permission": true, "list_tasks": true,
	}
	if len(listResp.Result.Tools) != len(wantTools) {
		t.Fatalf("expected %d tools, got %d", len(wantTools), len(listResp.Result.Tools))
	}
	for _, tl := range listResp.Result.Tools {
		if !wantTools[tl.Name] {
			t.Fatalf("unexpected MCP tool %q", tl.Name)
		}
	}

	// Response 3: list_tasks structuredContent MUST be a JSON object {"tasks": [...]}, never a bare array.
	var listTasksResp struct {
		Result struct {
			StructuredContent json.RawMessage `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(byID["3"]), &listTasksResp); err != nil {
		t.Fatalf("unmarshal list_tasks response: %v", err)
	}
	if !strings.HasPrefix(strings.TrimSpace(string(listTasksResp.Result.StructuredContent)), "{") {
		t.Fatalf("list_tasks structuredContent must be a JSON object, got: %s", string(listTasksResp.Result.StructuredContent))
	}

	// Response 4: submit_task returns a TaskSnapshot with a taskId.
	var submitResp struct {
		Result struct {
			IsError           bool              `json:"isError"`
			StructuredContent host.TaskSnapshot `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(byID["4"]), &submitResp); err != nil {
		t.Fatalf("unmarshal submit_task response: %v", err)
	}
	if submitResp.Result.IsError || submitResp.Result.StructuredContent.TaskID == "" {
		t.Fatalf("expected successful submit_task via MCP, got %s", byID["4"])
	}

	// Cancel via client and verify terminal state.
	cancelled, err := client.Cancel(ctx, submitResp.Result.StructuredContent.TaskID)
	if err != nil {
		t.Fatalf("Cancel via client failed: %v", err)
	}
	if cancelled.State != "cancelled" && cancelled.State != "failed" && cancelled.State != "succeeded" {
		t.Fatalf("expected terminal state after Cancel, got %+v", cancelled)
	}
}

func TestMCPServerContextCancelExitsImmediatelyAndHandlesConcurrentPing(t *testing.T) {
	_, wsURL, hostPub, token, _ := startRealDesktopGateway(t)
	client, err := New(Config{
		URL:        wsURL,
		HostPubKey: hostPub,
		Token:      token,
	})
	if err != nil {
		t.Fatalf("New client: %v", err)
	}
	defer client.Close()

	// 1) ServeStdio returns promptly on ctx cancel even while stdin is blocked.
	pr, pw := io.Pipe()
	defer pw.Close()
	defer pr.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	var out bytes.Buffer
	mcp := NewMCPServer(client, "0.1.5-test")
	go func() {
		done <- mcp.ServeStdio(ctx, pr, &out)
	}()

	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("ServeStdio did not exit promptly upon ctx cancellation")
	}

	// 2) Handshake respects ctx cancellation immediately when peer accepts WS but stays silent.
	silentAccept := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		defer ws.Close()
		var hello string
		_ = websocket.Message.Receive(ws, &hello)
		time.Sleep(5 * time.Second)
	}))
	defer silentAccept.Close()
	dummyPub, _, _ := ed25519.GenerateKey(rand.Reader)
	c2, _ := New(Config{
		URL:        "ws" + strings.TrimPrefix(silentAccept.URL, "http"),
		HostPubKey: b64uEncode(dummyPub),
		Token:      "vane_at_cancel_handshake_test_123456",
	})
	defer c2.Close()
	hsCtx, hsCancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer hsCancel()
	hsStart := time.Now()
	if err := c2.Connect(hsCtx); err == nil {
		t.Fatalf("expected handshake cancelled")
	}
	if time.Since(hsStart) > time.Second {
		t.Fatalf("handshake did not abort promptly on ctx cancel (took %v)", time.Since(hsStart))
	}

	// 3) Cancelling one RPC does NOT tear down the shared connection for sibling requests.
	if err := client.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	client.mu.Lock()
	connBefore := client.conn
	client.mu.Unlock()
	cancelledCtx, cancelOne := context.WithCancel(context.Background())
	cancelOne()
	if _, err := client.List(cancelledCtx, host.ListTasksRequest{}); err == nil {
		t.Fatalf("expected pre-cancelled RPC to fail")
	}
	client.mu.Lock()
	connAfter := client.conn
	client.mu.Unlock()
	select {
	case <-connBefore.done:
		t.Fatalf("cancelling one RPC must NOT close the shared connection")
	default:
	}
	if connAfter != connBefore {
		t.Fatalf("expected shared connection preserved")
	}
}

func TestAgentClientDetectsSilentNetworkDrop(t *testing.T) {
	// Spin up a peer that completes valid E2EE auth and then silently ignores all
	// subsequent frames (simulating a half-open NAT drop / laptop sleep).
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	srv := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		defer ws.Close()
		var rawHello string
		if err := websocket.Message.Receive(ws, &rawHello); err != nil {
			return
		}
		var ch clientHello
		_ = json.Unmarshal([]byte(rawHello), &ch)
		cPub, _ := b64uDecode(ch.ClientPubKey)
		cEph, _ := b64uDecode(ch.ClientEphemeral)
		cNonce, _ := b64uDecode(ch.ClientNonce)

		sEph, _ := ecdh.X25519().GenerateKey(rand.Reader)
		sNonce := make([]byte, 16)
		_, _ = rand.Read(sNonce)

		tr := agentTranscript(cPub, cEph, cNonce, hostPub, sEph.PublicKey().Bytes(), sNonce)
		sig := ed25519.Sign(hostPriv, append([]byte("agent-server:"), tr...))
		shBytes, _ := json.Marshal(serverHello{
			Type:            "server_hello",
			DeviceID:        "silent-dev",
			DeviceName:      "silent",
			HostPubKey:      b64uEncode(hostPub),
			ServerEphemeral: b64uEncode(sEph.PublicKey().Bytes()),
			ServerNonce:     b64uEncode(sNonce),
			ServerSig:       b64uEncode(sig),
		})
		_ = websocket.Message.Send(ws, string(shBytes))

		peerEph, _ := ecdh.X25519().NewPublicKey(cEph)
		shared, _ := sEph.ECDH(peerEph)
		c2sKey, _ := hkdf.Key(sha256.New, shared, tr, agentScope+"/c2s", 32)
		s2cKey, _ := hkdf.Key(sha256.New, shared, tr, agentScope+"/s2c", 32)
		c2sIV, _ := hkdf.Key(sha256.New, shared, tr, agentScope+"/c2s-iv", 12)
		s2cIV, _ := hkdf.Key(sha256.New, shared, tr, agentScope+"/s2c-iv", 12)
		fc, _ := newClientFrameCipher(s2cKey, s2cIV, c2sKey, c2sIV)

		var authFrame []byte
		if err := websocket.Message.Receive(ws, &authFrame); err != nil {
			return
		}
		_, _ = fc.open(authFrame)
		okBytes, _ := json.Marshal(wireMsg{Kind: "agent_auth_res", OK: true, CredentialID: "cred_silent"})
		_ = websocket.Message.Send(ws, fc.seal(okBytes))

		// Go completely silent until connection closes.
		for {
			var ignored []byte
			if err := websocket.Message.Receive(ws, &ignored); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	c, err := New(Config{
		URL:               "ws" + strings.TrimPrefix(srv.URL, "http"),
		HostPubKey:        b64uEncode(hostPub),
		Token:             "vane_at_silent_drop_test_token_123456",
		HeartbeatInterval: 60 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New client: %v", err)
	}
	defer c.Close()

	start := time.Now()
	_, err = c.List(context.Background(), host.ListTasksRequest{})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected silent drop to fail after read timeout")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected silent drop detected quickly via rolling read deadline, took %v", elapsed)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
