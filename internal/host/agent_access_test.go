package host

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"golang.org/x/net/websocket"
)

func newDesktopTestHost(t *testing.T) (*Host, string) {
	t.Helper()
	dataDir := t.TempDir()
	h, err := New(Options{
		DataDir:  dataDir,
		CacheDir: t.TempDir(),
		Version:  "0.1.5-test",
		Mode:     "desktop",
		Push:     func(Push) {},
	})
	if err != nil {
		t.Fatalf("New desktop host failed: %v", err)
	}
	t.Cleanup(func() { h.Close() })
	return h, dataDir
}

func dialAgentSession(t *testing.T, wsURL string, hostPub ed25519.PublicKey, token string) (*websocket.Conn, *e2eeCipher, remoteWireMsg) {
	t.Helper()
	ws, err := websocket.Dial(wsURL, "", "http://localhost")
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}

	clientPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("gen client key: %v", err)
	}
	clientEph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("gen client eph: %v", err)
	}
	clientNonce, err := randomBytes(16)
	if err != nil {
		t.Fatalf("gen nonce: %v", err)
	}

	hello := remoteClientHello{
		Type:            "client_hello",
		Protocol:        remoteProtocolVersion,
		ClientKind:      "agent",
		ClientPubKey:    b64uEncode(clientPub),
		ClientEphemeral: b64uEncode(clientEph.PublicKey().Bytes()),
		ClientNonce:     b64uEncode(clientNonce),
		ClientName:      "test-agent",
	}
	if err := sendWSJSON(ws, hello); err != nil {
		t.Fatalf("send client_hello: %v", err)
	}

	var serverRaw string
	if err := websocket.Message.Receive(ws, &serverRaw); err != nil {
		t.Fatalf("recv server_hello: %v", err)
	}
	var sh remoteServerHello
	if err := json.Unmarshal([]byte(serverRaw), &sh); err != nil || sh.Type != "server_hello" {
		t.Fatalf("expected server_hello, got: %s", serverRaw)
	}
	gotPub, err := b64uDecode(sh.HostPubKey)
	if err != nil || !bytes.Equal(gotPub, hostPub) {
		t.Fatalf("hostPubKey mismatch")
	}
	serverEphRaw, err := b64uDecode(sh.ServerEphemeral)
	if err != nil {
		t.Fatalf("decode server eph: %v", err)
	}
	serverNonce, err := b64uDecode(sh.ServerNonce)
	if err != nil {
		t.Fatalf("decode server nonce: %v", err)
	}
	serverSig, err := b64uDecode(sh.ServerSig)
	if err != nil {
		t.Fatalf("decode server sig: %v", err)
	}

	transcript, err := remoteAgentTranscript(clientPub, clientEph.PublicKey().Bytes(), clientNonce, hostPub, serverEphRaw, serverNonce)
	if err != nil {
		t.Fatalf("agent transcript: %v", err)
	}
	if !remoteVerifyTranscript(hostPub, "agent-server", transcript, serverSig) {
		t.Fatalf("serverSig failed verification under agent-server domain")
	}
	// Domain separation check: human "server" role must NOT verify an agent signature.
	humanTranscript, _ := remoteTranscript(clientPub, clientEph.PublicKey().Bytes(), clientNonce, hostPub, serverEphRaw, serverNonce)
	if remoteVerifyTranscript(hostPub, "server", humanTranscript, serverSig) {
		t.Fatalf("agent serverSig must not verify under human server transcript/role")
	}

	keys, err := deriveRemoteAgentSessionKeys(clientEph, serverEphRaw, transcript)
	if err != nil {
		t.Fatalf("derive agent keys: %v", err)
	}
	cipher, err := newClientE2EECipher(keys)
	if err != nil {
		t.Fatalf("client cipher: %v", err)
	}

	authPayload, _ := json.Marshal(remoteWireMsg{Kind: "agent_auth", Token: token})
	if err := websocket.Message.Send(ws, cipher.Seal(authPayload)); err != nil {
		t.Fatalf("send agent_auth: %v", err)
	}

	var resFrame []byte
	if err := websocket.Message.Receive(ws, &resFrame); err != nil {
		t.Fatalf("recv agent_auth_res: %v", err)
	}
	plainRes, err := cipher.Open(resFrame)
	if err != nil {
		t.Fatalf("open agent_auth_res: %v", err)
	}
	var resMsg remoteWireMsg
	if err := json.Unmarshal(plainRes, &resMsg); err != nil {
		t.Fatalf("unmarshal agent_auth_res: %v", err)
	}
	return ws, cipher, resMsg
}

func TestAgentAdminPolicyPersistenceStartupOnlyAndTamperDetection(t *testing.T) {
	h, dataDir := newDesktopTestHost(t)
	admin := NewAgentAdmin(h)
	allowedDir := t.TempDir()

	st, err := admin.SavePolicy(AgentAccessPolicy{
		Enabled:             true,
		AllowRoots:          []string{allowedDir},
		AllowedAgentIDs:     []string{"claude-code"},
		PermissionMode:      agentPermissionPassthrough,
		MaxConcurrentTasks:  8,
		MaxSubmitsPerMinute: 25,
	}, false)
	if err != nil {
		t.Fatalf("SavePolicy failed: %v", err)
	}
	if !st.Policy.Enabled || st.Policy.PermissionMode != agentPermissionPassthrough {
		t.Fatalf("unexpected saved policy: %+v", st.Policy)
	}

	created, err := admin.CreateCredential("ci-runner", 24)
	if err != nil {
		t.Fatalf("CreateCredential failed: %v", err)
	}
	if !strings.HasPrefix(created.Token, agentTokenPrefix) {
		t.Fatalf("expected token prefix %s, got %q", agentTokenPrefix, created.Token)
	}
	if credID, ok := h.AgentAccess().VerifyToken(created.Token); !ok || credID != created.Credential.CredentialID {
		t.Fatalf("VerifyToken failed: credID=%q ok=%v", credID, ok)
	}

	// On-disk tampering while running must NOT affect in-memory state (startup-only read).
	rogueToken := agentTokenPrefix + "rogue_injected_token_1234567890abcdef"
	rogueFile := agentCredentialsDiskFile{
		Credentials: []agentCredentialRecord{
			{
				CredentialID: "cred_rogue",
				Name:         "rogue",
				TokenHash:    hashAgentToken(rogueToken),
				CreatedAt:    now(),
			},
		},
		UpdatedAt: now(),
		Signature: "invalid_sig",
	}
	rawRogue, _ := json.Marshal(rogueFile)
	if err := os.WriteFile(filepath.Join(dataDir, agentCredentialsFileName), rawRogue, 0o600); err != nil {
		t.Fatalf("write rogue creds: %v", err)
	}
	if _, ok := h.AgentAccess().VerifyToken(rogueToken); ok {
		t.Fatalf("tampered disk credentials must NOT take effect during runtime")
	}
	if _, ok := h.AgentAccess().VerifyToken(created.Token); !ok {
		t.Fatalf("in-memory valid credential must remain active during runtime")
	}

	// On restart, tamper detection must automatically disable Enabled, quarantine the forged
	// credential (status=unverified), and set CredentialsTamperWarning.
	h.Close()
	h2, err := New(Options{
		DataDir:  dataDir,
		CacheDir: t.TempDir(),
		Version:  "0.1.5-test",
		Mode:     "desktop",
		Push:     func(Push) {},
	})
	if err != nil {
		t.Fatalf("restart host: %v", err)
	}
	defer h2.Close()

	if h2.AgentAccess().IsEnabled() {
		t.Fatalf("expected startup tamper detection to disable AgentAccess.Enabled")
	}
	admin2 := NewAgentAdmin(h2)
	st2, err := admin2.Status()
	if err != nil {
		t.Fatalf("Status after restart: %v", err)
	}
	if st2.CredentialsTamperWarning == "" || st2.TamperWarning == "" {
		t.Fatalf("expected non-empty CredentialsTamperWarning after disk tampering")
	}

	// Creating a new credential must NOT launder the forged credential or clear the warning.
	fresh, err := admin2.CreateCredential("fresh-legit", 0)
	if err != nil {
		t.Fatalf("CreateCredential while tampered: %v", err)
	}
	stAfterCreate, _ := admin2.Status()
	if stAfterCreate.CredentialsTamperWarning == "" {
		t.Fatalf("CreateCredential must NOT clear CredentialsTamperWarning while unverified entries remain")
	}
	// Enabling while quarantined credentials remain must be rejected.
	if _, err := admin2.SavePolicy(AgentAccessPolicy{
		Enabled:         true,
		AllowRoots:      []string{allowedDir},
		AllowedAgentIDs: []string{"claude-code"},
		PermissionMode:  agentPermissionPassthrough,
	}, false); err == nil {
		t.Fatalf("expected SavePolicy(Enabled=true) rejected while unverified credentials remain")
	}
	// Revoking the forged credential clears CredentialsTamperWarning and re-signs cleanly.
	if _, err := admin2.RevokeCredential("cred_rogue"); err != nil {
		t.Fatalf("RevokeCredential rogue: %v", err)
	}
	stResolved, _ := admin2.Status()
	if stResolved.CredentialsTamperWarning != "" {
		t.Fatalf("expected CredentialsTamperWarning cleared after revoking forged credential, got %q", stResolved.CredentialsTamperWarning)
	}
	if _, err := admin2.SavePolicy(AgentAccessPolicy{
		Enabled:         true,
		AllowRoots:      []string{allowedDir},
		AllowedAgentIDs: []string{"claude-code"},
		PermissionMode:  agentPermissionPassthrough,
	}, false); err != nil {
		t.Fatalf("SavePolicy after resolving tamper: %v", err)
	}
	if _, ok := h2.AgentAccess().VerifyToken(rogueToken); ok {
		t.Fatalf("revoked rogue token must NOT pass VerifyToken")
	}
	if _, ok := h2.AgentAccess().VerifyToken(fresh.Token); !ok {
		t.Fatalf("fresh verified token must pass VerifyToken")
	}

	// Next restart MUST stay enabled with zero warnings (fixes PR #78 review #2).
	h2.Close()
	h3, err := New(Options{
		DataDir:  dataDir,
		CacheDir: t.TempDir(),
		Version:  "0.1.5-test",
		Mode:     "desktop",
		Push:     func(Push) {},
	})
	if err != nil {
		t.Fatalf("third restart host: %v", err)
	}
	defer h3.Close()
	if !h3.AgentAccess().IsEnabled() {
		t.Fatalf("expected AgentAccess to remain Enabled after restart once tampering was resolved")
	}
	st3, _ := NewAgentAdmin(h3).Status()
	if st3.TamperWarning != "" {
		t.Fatalf("expected zero TamperWarning after clean restart, got %q", st3.TamperWarning)
	}
}

func TestAgentAdminRevokeAllDoesNotClearPolicyTamperAndHandlesDiskError(t *testing.T) {
	h, dataDir := newDesktopTestHost(t)
	admin := NewAgentAdmin(h)
	allowedDir := t.TempDir()

	if _, err := admin.SavePolicy(AgentAccessPolicy{
		Enabled:         true,
		AllowRoots:      []string{allowedDir},
		AllowedAgentIDs: []string{"claude-code"},
		PermissionMode:  agentPermissionPassthrough,
	}, false); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	created, err := admin.CreateCredential("c1", 0)
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}

	// Tamper policy file only and restart.
	_ = os.WriteFile(filepath.Join(dataDir, agentAccessFileName), []byte(`{"policy":{"enabled":true}}`), 0o600)
	h.Close()

	h2, err := New(Options{
		DataDir:  dataDir,
		CacheDir: t.TempDir(),
		Version:  "0.1.5-test",
		Mode:     "desktop",
		Push:     func(Push) {},
	})
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	defer h2.Close()
	admin2 := NewAgentAdmin(h2)
	if _, err := admin2.RevokeAllCredentials(); err != nil {
		t.Fatalf("RevokeAllCredentials: %v", err)
	}
	st, _ := admin2.Status()
	if st.PolicyTamperWarning == "" {
		t.Fatalf("RevokeAllCredentials must NOT clear PolicyTamperWarning")
	}

	// Force disk write failure during RevokeCredential (pointing credPath to a directory):
	// runtime disconnect & onRevokeCredential hook MUST still fire before returning error.
	_ = created
	if _, err := admin2.SavePolicy(AgentAccessPolicy{
		Enabled:         true,
		AllowRoots:      []string{allowedDir},
		AllowedAgentIDs: []string{"claude-code"},
		PermissionMode:  agentPermissionPassthrough,
	}, false); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	c2, err := admin2.CreateCredential("c2", 0)
	if err != nil {
		t.Fatalf("CreateCredential c2: %v", err)
	}
	revokedHookCalled := false
	h2.AgentAccess().SetLifecycleHooks(nil, func(id string) {
		if id == c2.Credential.CredentialID {
			revokedHookCalled = true
		}
	})
	h2.AgentAccess().credPath = filepath.Join(t.TempDir(), "nonexistent-parent", "\x00bad")
	if _, err := admin2.RevokeCredential(c2.Credential.CredentialID); err == nil {
		t.Fatalf("expected disk write error")
	}
	if !revokedHookCalled {
		t.Fatalf("expected onRevokeCredential hook to fire even when disk write fails")
	}
}

func TestAgentAdminValidationDataDirAndPiRestriction(t *testing.T) {
	h, dataDir := newDesktopTestHost(t)
	admin := NewAgentAdmin(h)
	goodDir := t.TempDir()

	// Reject DataDir itself, its parent, and any subdirectory inside DataDir.
	subInData := filepath.Join(dataDir, "nested")
	if err := os.MkdirAll(subInData, 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	for _, badRoot := range []string{dataDir, filepath.Dir(dataDir), subInData, `\\localhost\C$\Users`, `//server/share`} {
		if _, err := admin.SavePolicy(AgentAccessPolicy{
			Enabled:        true,
			AllowRoots:     []string{badRoot},
			PermissionMode: agentPermissionPassthrough,
		}, false); err == nil {
			t.Fatalf("expected AllowRoots to reject DataDir overlap or UNC path %q", badRoot)
		}
	}

	// Reject unknown PermissionMode (no silent fallback).
	if _, err := admin.SavePolicy(AgentAccessPolicy{
		Enabled:        true,
		AllowRoots:     []string{goodDir},
		PermissionMode: "yolo",
	}, false); err == nil {
		t.Fatalf("expected invalid PermissionMode to be rejected")
	}

	// passthrough must reject Pi / Oh My Pi, while auto allows them.
	if _, err := admin.SavePolicy(AgentAccessPolicy{
		Enabled:         true,
		AllowRoots:      []string{goodDir},
		AllowedAgentIDs: []string{"claude-code", "pi", "oh-my-pi"},
		PermissionMode:  agentPermissionPassthrough,
	}, false); err != nil {
		t.Fatalf("SavePolicy passthrough: %v", err)
	}
	if err := h.AgentAccess().ValidateAgentAllowed("claude-code"); err != nil {
		t.Fatalf("expected claude-code allowed under passthrough, got %v", err)
	}
	for _, piID := range []string{"pi", "oh-my-pi"} {
		if err := h.AgentAccess().ValidateAgentAllowed(piID); err == nil {
			t.Fatalf("expected %s rejected under passthrough mode", piID)
		}
	}
	if _, err := admin.SavePolicy(AgentAccessPolicy{
		Enabled:         true,
		AllowRoots:      []string{goodDir},
		AllowedAgentIDs: []string{"pi", "oh-my-pi"},
		PermissionMode:  agentPermissionAuto,
	}, false); err != nil {
		t.Fatalf("SavePolicy auto: %v", err)
	}
	for _, piID := range []string{"pi", "oh-my-pi"} {
		if err := h.AgentAccess().ValidateAgentAllowed(piID); err != nil {
			t.Fatalf("expected %s allowed under auto mode, got %v", piID, err)
		}
	}
}

func TestAgentAdminIsolatedFromHTTPAndRemoteRPC(t *testing.T) {
	h, _ := newDesktopTestHost(t)
	api := NewAPI(h)
	allowedDir := t.TempDir()

	// Verify AgentAdmin and AgentGateway methods are NOT in methodTable(api) or /api/call/*.
	handler := Handler(api, NewHub(), fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("ok")}}, "")
	for _, forbidden := range []string{
		"Status", "SavePolicy", "CreateCredential", "ConfirmCredential", "RevokeCredential", "RevokeAllCredentials",
		"Submit", "Get", "Wait", "RespondPermission",
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/call/"+forbidden, strings.NewReader("[]"))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("/api/call/%s returned status %d, want 404 (isolated from host.API)", forbidden, rec.Code)
		}
	}

	// SaveSettings (including AutoAllow=true) cannot alter agent_access.json or widen a passthrough task.
	admin := NewAgentAdmin(h)
	if _, err := admin.SavePolicy(AgentAccessPolicy{
		Enabled:         true,
		AllowRoots:      []string{allowedDir},
		AllowedAgentIDs: []string{"claude-code"},
		PermissionMode:  agentPermissionPassthrough,
	}, false); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}

	s := h.Settings()
	s.AutoAllow = true
	if _, err := api.SaveSettings(s); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	if h.AgentAccess().PermissionMode() != agentPermissionPassthrough {
		t.Fatalf("SaveSettings must not alter agent_access.json PermissionMode")
	}
	taskMeta := Meta{ID: "conv-task-1", AgentID: "claude-code", TaskID: "task-1"}
	if h.effectiveAutoAllow(taskMeta) {
		t.Fatalf("effectiveAutoAllow for passthrough task must stay false even when Settings.AutoAllow=true")
	}
}

func TestAgentGatewayServeModeIgnoresEnabled(t *testing.T) {
	hDesktop, dataDir := newDesktopTestHost(t)
	admin := NewAgentAdmin(hDesktop)
	allowedDir := t.TempDir()
	if _, err := admin.SavePolicy(AgentAccessPolicy{
		Enabled:         true,
		AllowRoots:      []string{allowedDir},
		AllowedAgentIDs: []string{"claude-code"},
		PermissionMode:  agentPermissionPassthrough,
	}, false); err != nil {
		t.Fatalf("SavePolicy desktop: %v", err)
	}
	hDesktop.Close()

	// Start serve mode on the SAME DataDir: must ignore Enabled: true on disk.
	hServe, err := New(Options{
		DataDir:  dataDir,
		CacheDir: t.TempDir(),
		Version:  "0.1.5-test",
		Mode:     "serve",
		Push:     func(Push) {},
	})
	if err != nil {
		t.Fatalf("New serve host: %v", err)
	}
	defer hServe.Close()

	if hServe.AgentAccess().IsEnabled() {
		t.Fatalf("serve mode must unconditionally ignore Enabled=true on disk")
	}
	if _, err := NewAgentAdmin(hServe).CreateCredential("x", 0); err == nil {
		t.Fatalf("AgentAdmin must reject calls in serve mode")
	}

	// Enable remote bridge on serve host and verify clientKind:"agent" handshake is rejected.
	hServe.remote.ApplySettings(RemoteSettings{Enabled: true, ListenAddr: "127.0.0.1:0"})
	mux := http.NewServeMux()
	hServe.remote.MountRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/remote/ws"
	ws, err := websocket.Dial(wsURL, "", "http://localhost")
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer ws.Close()
	clientPub, _, _ := ed25519.GenerateKey(rand.Reader)
	clientEph, _ := ecdh.X25519().GenerateKey(rand.Reader)
	nonce, _ := randomBytes(16)
	_ = sendWSJSON(ws, remoteClientHello{
		Type:            "client_hello",
		Protocol:        remoteProtocolVersion,
		ClientKind:      "agent",
		ClientPubKey:    b64uEncode(clientPub),
		ClientEphemeral: b64uEncode(clientEph.PublicKey().Bytes()),
		ClientNonce:     b64uEncode(nonce),
	})
	var noticeRaw string
	if err := websocket.Message.Receive(ws, &noticeRaw); err != nil {
		t.Fatalf("recv error notice: %v", err)
	}
	var notice remoteHandshakeNotice
	if err := json.Unmarshal([]byte(noticeRaw), &notice); err != nil || notice.Code != "agent_disabled" {
		t.Fatalf("expected agent_disabled in serve mode, got: %s", noticeRaw)
	}
}

func TestAgentHandshakeIsolationBidirectionalGateAndRevocation(t *testing.T) {
	h, _ := newDesktopTestHost(t)
	admin := NewAgentAdmin(h)
	allowedDir := t.TempDir()

	disableCalls := 0
	revokedIDs := []string{}
	h.AgentAccess().SetLifecycleHooks(
		func() { disableCalls++ },
		func(id string) { revokedIDs = append(revokedIDs, id) },
	)

	if _, err := admin.SavePolicy(AgentAccessPolicy{
		Enabled:         true,
		AllowRoots:      []string{allowedDir},
		AllowedAgentIDs: []string{"claude-code"},
		PermissionMode:  agentPermissionPassthrough,
	}, false); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	created, err := admin.CreateCredential("mcp-client", 0)
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}

	h.remote.ApplySettings(RemoteSettings{Enabled: true, ListenAddr: "127.0.0.1:0"})
	mux := http.NewServeMux()
	h.remote.MountRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/remote/ws"

	// Use short failure delay in test so we can verify no global DoS lockout quickly.
	prevDelay := agentAuthFailureDelay
	agentAuthFailureDelay = 5 * time.Millisecond
	t.Cleanup(func() { agentAuthFailureDelay = prevDelay })

	// 1) Repeated anonymous bad tokens must NOT globally lock out a valid token holder.
	for i := 0; i < 25; i++ {
		badWS, _, badRes := dialAgentSession(t, wsURL, h.remote.hostPub, agentTokenPrefix+"invalid_token_1234567890abcdef")
		_ = badWS.Close()
		if badRes.Kind != "agent_auth_res" || badRes.OK {
			t.Fatalf("expected failed agent_auth_res on attempt %d, got %+v", i, badRes)
		}
	}
	if h.remote.AgentSessionCount() != 0 {
		t.Fatalf("failed agent auth must not register session")
	}

	// 2) Valid token authenticates and stays strictly isolated from human sessions.
	ws, cipher, authRes := dialAgentSession(t, wsURL, h.remote.hostPub, created.Token)
	defer ws.Close()
	if authRes.Kind != "agent_auth_res" || !authRes.OK || authRes.CredentialID != created.Credential.CredentialID {
		t.Fatalf("expected successful agent_auth_res, got %+v", authRes)
	}
	if h.remote.AgentSessionCount() != 1 {
		t.Fatalf("expected 1 agent session, got %d", h.remote.AgentSessionCount())
	}
	if h.remote.Status().ConnectedClients != 0 {
		t.Fatalf("agent session must NOT appear in human rm.sessions")
	}

	// 3) Agent session must NEVER receive host Push frames; send a push then a ping
	// and verify the very next frame received is pong (not push).
	h.remote.Push(Push{Kind: "meta", Meta: &Meta{ID: "secret-conv", Title: "private"}})
	pingPayload, _ := json.Marshal(remoteWireMsg{Kind: "ping", ID: "p1"})
	if err := websocket.Message.Send(ws, cipher.Seal(pingPayload)); err != nil {
		t.Fatalf("send ping: %v", err)
	}
	var pongFrame []byte
	if err := websocket.Message.Receive(ws, &pongFrame); err != nil {
		t.Fatalf("recv pong: %v", err)
	}
	plainPong, err := cipher.Open(pongFrame)
	if err != nil {
		t.Fatalf("open pong: %v", err)
	}
	var pongMsg remoteWireMsg
	if err := json.Unmarshal(plainPong, &pongMsg); err != nil || pongMsg.Kind != "pong" || pongMsg.ID != "p1" {
		t.Fatalf("expected pong (no leaked push), got %+v", pongMsg)
	}

	// 4) Agent session must reject blob_req.
	blobPayload, _ := json.Marshal(remoteWireMsg{Kind: "blob_req", ID: "b1", Cwd: allowedDir, Path: "secret.txt"})
	if err := websocket.Message.Send(ws, cipher.Seal(blobPayload)); err != nil {
		t.Fatalf("send blob_req: %v", err)
	}
	var blobFrame []byte
	if err := websocket.Message.Receive(ws, &blobFrame); err != nil {
		t.Fatalf("recv blob_err: %v", err)
	}
	plainBlob, _ := cipher.Open(blobFrame)
	var blobRes remoteWireMsg
	_ = json.Unmarshal(plainBlob, &blobRes)
	if blobRes.Kind != "blob_err" || blobRes.ID != "b1" {
		t.Fatalf("expected blob_err for agent blob_req, got %+v", blobRes)
	}

	// 5) Agent session must reject host.API methods (Bootstrap, SaveSettings, CreateCredential).
	for _, forbiddenMethod := range []string{"Bootstrap", "SaveSettings", "CreateCredential", "ListDir"} {
		reqPayload, _ := json.Marshal(remoteWireMsg{Kind: "rpc_req", ID: "r-" + forbiddenMethod, Method: forbiddenMethod})
		if err := websocket.Message.Send(ws, cipher.Seal(reqPayload)); err != nil {
			t.Fatalf("send rpc_req %s: %v", forbiddenMethod, err)
		}
		var resFrame []byte
		if err := websocket.Message.Receive(ws, &resFrame); err != nil {
			t.Fatalf("recv rpc_res %s: %v", forbiddenMethod, err)
		}
		plainRes, _ := cipher.Open(resFrame)
		var resMsg remoteWireMsg
		_ = json.Unmarshal(plainRes, &resMsg)
		if !strings.Contains(resMsg.Error, "不支持的方法") {
			t.Fatalf("expected AgentGateway whitelist rejection for %s, got %+v", forbiddenMethod, resMsg)
		}
	}

	// 6) Unauthenticated caller directly calling AgentGateway.Dispatch is rejected.
	if _, err := h.AgentGateway().Dispatch(context.Background(), AgentCaller{}, "List", nil); err == nil {
		t.Fatalf("expected AgentGateway.Dispatch to reject empty CredentialID")
	}

	// 7) Unauthenticated agent concurrency cap rejects excess unauth handshakes.
	h.remote.maxUnauthAgentConns = 1
	wsHold, err := websocket.Dial(wsURL, "", "http://localhost")
	if err != nil {
		t.Fatalf("dial hold ws: %v", err)
	}
	defer wsHold.Close()
	cPub1, _, _ := ed25519.GenerateKey(rand.Reader)
	cEph1, _ := ecdh.X25519().GenerateKey(rand.Reader)
	cNonce1, _ := randomBytes(16)
	_ = sendWSJSON(wsHold, remoteClientHello{
		Type:            "client_hello",
		Protocol:        remoteProtocolVersion,
		ClientKind:      "agent",
		ClientPubKey:    b64uEncode(cPub1),
		ClientEphemeral: b64uEncode(cEph1.PublicKey().Bytes()),
		ClientNonce:     b64uEncode(cNonce1),
	})
	var sh1 string
	_ = websocket.Message.Receive(wsHold, &sh1) // now holding the 1 unauth slot waiting for agent_auth

	wsOver, err := websocket.Dial(wsURL, "", "http://localhost")
	if err != nil {
		t.Fatalf("dial over ws: %v", err)
	}
	defer wsOver.Close()
	cPub2, _, _ := ed25519.GenerateKey(rand.Reader)
	cEph2, _ := ecdh.X25519().GenerateKey(rand.Reader)
	cNonce2, _ := randomBytes(16)
	_ = sendWSJSON(wsOver, remoteClientHello{
		Type:            "client_hello",
		Protocol:        remoteProtocolVersion,
		ClientKind:      "agent",
		ClientPubKey:    b64uEncode(cPub2),
		ClientEphemeral: b64uEncode(cEph2.PublicKey().Bytes()),
		ClientNonce:     b64uEncode(cNonce2),
	})
	var overRaw string
	if err := websocket.Message.Receive(wsOver, &overRaw); err != nil {
		t.Fatalf("recv too_many_unauth: %v", err)
	}
	var overNotice remoteHandshakeNotice
	if err := json.Unmarshal([]byte(overRaw), &overNotice); err != nil || overNotice.Code != "too_many_unauth" {
		t.Fatalf("expected too_many_unauth when unauth cap reached, got %s", overRaw)
	}
	_ = wsHold.Close()
	h.remote.maxUnauthAgentConns = defaultAgentMaxUnauthConns

	// 8) Revoking the credential immediately disconnects the active agent session and triggers hook.
	if _, err := admin.RevokeCredential(created.Credential.CredentialID); err != nil {
		t.Fatalf("RevokeCredential: %v", err)
	}
	if len(revokedIDs) != 1 || revokedIDs[0] != created.Credential.CredentialID {
		t.Fatalf("expected onRevokeCredential hook called, got %v", revokedIDs)
	}
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	var closedFrame []byte
	if err := websocket.Message.Receive(ws, &closedFrame); err == nil {
		t.Fatalf("expected revoked agent WebSocket to close immediately")
	}

	// 9) Disabling Enabled triggers onDisable hook.
	if _, err := admin.SavePolicy(AgentAccessPolicy{
		Enabled:        false,
		AllowRoots:     []string{allowedDir},
		PermissionMode: agentPermissionPassthrough,
	}, false); err != nil {
		t.Fatalf("SavePolicy disable: %v", err)
	}
	if disableCalls != 1 {
		t.Fatalf("expected onDisable hook called once, got %d", disableCalls)
	}
}

func TestAgentCredentialExpiryTimerDisconnectsIdleSessionAndFiresHook(t *testing.T) {
	h, _ := newDesktopTestHost(t)
	admin := NewAgentAdmin(h)
	allowedDir := t.TempDir()

	expiredCh := make(chan string, 1)
	h.AgentAccess().SetLifecycleHooks(nil, func(id string) {
		select {
		case expiredCh <- id:
		default:
		}
	})

	if _, err := admin.SavePolicy(AgentAccessPolicy{
		Enabled:         true,
		AllowRoots:      []string{allowedDir},
		AllowedAgentIDs: []string{"claude-code"},
		PermissionMode:  agentPermissionPassthrough,
	}, false); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	created, err := admin.CreateCredential("short-lived", 1)
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}

	h.remote.ApplySettings(RemoteSettings{Enabled: true, ListenAddr: "127.0.0.1:0"})
	mux := http.NewServeMux()
	h.remote.MountRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/remote/ws"

	ws, _, authRes := dialAgentSession(t, wsURL, h.remote.hostPub, created.Token)
	defer ws.Close()
	if !authRes.OK {
		t.Fatalf("expected auth ok, got %+v", authRes)
	}

	// Shorten expiry AFTER handshake succeeds so parallel test load cannot flake auth,
	// and also verify an early timer invocation re-arms instead of silently dropping.
	h.AgentAccess().mu.Lock()
	nowMs := now()
	expMs := nowMs + 150
	h.AgentAccess().creds[created.Credential.CredentialID].ExpiresAt = expMs
	h.AgentAccess().mu.Unlock()
	// Simulate an early firing (clock skew): must re-arm for the remaining 150ms.
	h.AgentAccess().handleCredentialExpired(created.Credential.CredentialID)

	// Without sending any frames (idle session), re-armed expiry timer must disconnect ws & trigger hook.
	select {
	case gotID := <-expiredCh:
		if gotID != created.Credential.CredentialID {
			t.Fatalf("expected expiry hook for %s, got %s", created.Credential.CredentialID, gotID)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for credential expiry hook")
	}

	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	var frame []byte
	if err := websocket.Message.Receive(ws, &frame); err == nil {
		t.Fatalf("expected idle agent WebSocket to close immediately on credential expiry")
	}
}

func TestExternalTaskConversationGuards(t *testing.T) {
	h, _ := newDesktopTestHost(t)
	api := NewAPI(h)

	m, err := h.createOpts("claude-code", t.TempDir(), false, func(mm *Meta) {
		mm.TaskID = "task_test_1"
		mm.TaskCredentialID = "cred_test_1"
	})
	if err != nil {
		t.Fatalf("createOpts: %v", err)
	}

	ctx := context.Background()
	if err := api.Send(ctx, m.ID, []Block{{"type": "text", "text": "hi"}}, ""); err == nil {
		t.Fatalf("expected Send blocked on task conversation")
	}
	if _, err := api.Steer(ctx, m.ID, []Block{{"type": "text", "text": "hi"}}, ""); err == nil {
		t.Fatalf("expected Steer blocked on task conversation")
	}
	if err := api.Interrupt(ctx, m.ID, []Block{{"type": "text", "text": "hi"}}, ""); err == nil {
		t.Fatalf("expected Interrupt blocked on task conversation")
	}
	if err := api.SetMode(ctx, m.ID, "plan"); err == nil {
		t.Fatalf("expected SetMode blocked on task conversation")
	}
	if err := api.SetConfig(ctx, m.ID, "model", "sonnet"); err == nil {
		t.Fatalf("expected SetConfig blocked on task conversation")
	}
	if _, err := api.SwitchAgent(ctx, m.ID, "codex", "", ""); err == nil {
		t.Fatalf("expected SwitchAgent blocked on task conversation")
	}

	// Non-terminal task conversation cannot be deleted; terminal can.
	nonTerminal := true
	h.isExternalTaskNonTerminal = func(taskID string) bool { return nonTerminal && taskID == m.TaskID }
	if err := api.Delete(m.ID); err == nil {
		t.Fatalf("expected Delete blocked while task is non-terminal")
	}

	// Missing cwd on task conversation must NOT fall back to scratchDir in resolveConnectCwd.
	missingDir := filepath.Join(t.TempDir(), "deleted-dir")
	h.store.update(m.ID, func(mm *Meta) { mm.Cwd = missingDir })
	updatedM, _ := h.store.meta(m.ID)
	if _, err := h.resolveConnectCwd(updatedM); err == nil || !strings.Contains(err.Error(), "外部任务工作目录不存在") {
		t.Fatalf("expected resolveConnectCwd to reject missing cwd on task conversation without scratchDir fallback, got: %v", err)
	}
	// Normal conversation still falls back to scratchDir when cwd is missing.
	if got, err := h.resolveConnectCwd(Meta{ID: "normal", Cwd: missingDir}); err != nil || got != h.scratchDir() {
		t.Fatalf("expected normal conversation to fall back to scratchDir, got=%q err=%v", got, err)
	}

	// Forking a finished task conversation clears TaskID & TaskCredentialID.
	h.store.append(m.ID,
		Event{"type": "user_message", "id": "u1", "blocks": []Block{{"type": "text", "text": "hello"}}, "t": now()},
		Event{"type": "message_delta", "text": "done", "t": now()},
		Event{"type": "turn_end", "stopReason": "end_turn", "t": now()},
	)
	forked, err := h.forkConversation(m.ID, "u1")
	if err != nil {
		t.Fatalf("forkConversation: %v", err)
	}
	if forked.TaskID != "" || forked.TaskCredentialID != "" {
		t.Fatalf("forked conversation must clear TaskID/TaskCredentialID, got %+v", forked)
	}

	nonTerminal = false
	if err := api.Delete(m.ID); err != nil {
		t.Fatalf("expected Delete allowed once task is terminal, got: %v", err)
	}
}
