package host

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"golang.org/x/net/websocket"
)

// testAgentConn is the client side of the agent handshake.
type testAgentConn struct {
	ws     *websocket.Conn
	cipher *e2eeCipher
}

func dialTestAgent(t *testing.T, wsURL, hostPub string) (*testAgentConn, error) {
	t.Helper()
	ws, err := dialWSWithToken(wsURL, "")
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { ws.Close() })
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	nonce, _ := randomBytes(16)
	if err := sendWSJSON(ws, remoteClientHello{
		Type:            "client_hello",
		Protocol:        remoteProtocolVersion,
		ClientKind:      agentClientKind,
		ClientEphemeral: b64uEncode(eph.PublicKey().Bytes()),
		ClientNonce:     b64uEncode(nonce),
	}); err != nil {
		return nil, err
	}
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	var raw string
	if err := websocket.Message.Receive(ws, &raw); err != nil {
		return nil, err
	}
	var notice remoteHandshakeNotice
	_ = json.Unmarshal([]byte(raw), &notice)
	if notice.Type == "error" {
		return nil, &testRemoteErr{code: notice.Code, msg: notice.Message}
	}
	var sh remoteServerHello
	if err := json.Unmarshal([]byte(raw), &sh); err != nil {
		t.Fatal(err)
	}
	if sh.HostPubKey != hostPub {
		t.Fatalf("host key mismatch: %s", sh.HostPubKey)
	}
	hostRaw, _ := b64uDecode(sh.HostPubKey)
	serverEph, _ := b64uDecode(sh.ServerEphemeral)
	serverNonce, _ := b64uDecode(sh.ServerNonce)
	sig, _ := b64uDecode(sh.ServerSig)
	transcript, err := agentTranscript(eph.PublicKey().Bytes(), nonce, hostRaw, serverEph, serverNonce)
	if err != nil {
		t.Fatal(err)
	}
	if !remoteVerifyTranscript(ed25519.PublicKey(hostRaw), "server", transcript, sig) {
		t.Fatal("server signature does not cover the agent transcript")
	}
	keys, err := deriveRemoteSessionKeys(eph, serverEph, transcript)
	if err != nil {
		t.Fatal(err)
	}
	c, err := newClientE2EECipher(keys)
	if err != nil {
		t.Fatal(err)
	}
	return &testAgentConn{ws: ws, cipher: c}, nil
}

func (c *testAgentConn) send(t *testing.T, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	if err := websocket.Message.Send(c.ws, c.cipher.Seal(b)); err != nil {
		t.Fatalf("send: %v", err)
	}
}

func (c *testAgentConn) recv(timeout time.Duration) (remoteWireMsg, error) {
	var msg remoteWireMsg
	_ = c.ws.SetReadDeadline(time.Now().Add(timeout))
	var frame []byte
	if err := websocket.Message.Receive(c.ws, &frame); err != nil {
		return msg, err
	}
	plain, err := c.cipher.Open(frame)
	if err != nil {
		return msg, err
	}
	return msg, json.Unmarshal(plain, &msg)
}

func (c *testAgentConn) auth(t *testing.T, token string) remoteWireMsg {
	t.Helper()
	c.send(t, agentAuthMsg{Kind: "agent_auth", Token: token})
	msg, err := c.recv(5 * time.Second)
	if err != nil {
		t.Fatalf("no auth answer: %v", err)
	}
	return msg
}

func (c *testAgentConn) rpc(t *testing.T, method string, args ...any) remoteWireMsg {
	t.Helper()
	raw := make([]json.RawMessage, len(args))
	for i, a := range args {
		raw[i], _ = json.Marshal(a)
	}
	c.send(t, remoteWireMsg{Kind: "rpc_req", ID: method, Method: method, Args: raw})
	msg, err := c.recv(5 * time.Second)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	if msg.Kind != "rpc_res" || msg.ID != method {
		t.Fatalf("%s: unexpected answer %+v", method, msg)
	}
	return msg
}

func (c *testAgentConn) expectClosed(t *testing.T) {
	t.Helper()
	if msg, err := c.recv(3 * time.Second); err == nil {
		t.Fatalf("expected the connection to be closed, got %+v", msg)
	} else if ne, ok := err.(interface{ Timeout() bool }); ok && ne.Timeout() {
		t.Fatal("connection is still open")
	}
}

func fastAgentAuthFailure(t *testing.T) {
	t.Helper()
	prev := agentAuthFailureDelay
	agentAuthFailureDelay = 10 * time.Millisecond
	t.Cleanup(func() { agentAuthFailureDelay = prev })
}

func enableTestAgentAccess(t *testing.T, h *Host, mutate func(*AgentAccessPolicy)) *AgentAdmin {
	t.Helper()
	admin := NewAgentAdmin(h)
	p := defaultAgentAccessPolicy()
	p.Enabled = true
	if mutate != nil {
		mutate(&p)
	}
	if _, err := admin.SavePolicy(p); err != nil {
		t.Fatal(err)
	}
	return admin
}

func mustToken(t *testing.T, admin *AgentAdmin, name string) CreatedAgentCredential {
	t.Helper()
	c, err := admin.CreateCredential(name, 0)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func connectTestAgent(t *testing.T, wsURL string, c CreatedAgentCredential) *testAgentConn {
	t.Helper()
	conn, err := dialTestAgent(t, wsURL, c.HostPubKey)
	if err != nil {
		t.Fatal(err)
	}
	if msg := conn.auth(t, c.Token); msg.Kind != "agent_auth_ok" {
		t.Fatalf("auth refused: %+v", msg)
	}
	return conn
}

func TestAgentHandshakeAndGates(t *testing.T) {
	fastAgentAuthFailure(t)
	h, api, wsURL := newTestHostWithRemote(t)
	hostPub := api.RemoteStatus().HostPubKey

	if _, err := dialTestAgent(t, wsURL, hostPub); err == nil || !strings.Contains(err.Error(), "agent_disabled") {
		t.Fatalf("agents must be refused while access is off, got %v", err)
	}
	admin := enableTestAgentAccess(t, h, nil)
	cred := mustToken(t, admin, "ci")

	// A wrong token gets one attempt, no pairing prompt and no session.
	bad, err := dialTestAgent(t, wsURL, hostPub)
	if err != nil {
		t.Fatal(err)
	}
	if msg := bad.auth(t, cred.Token+"x"); msg.Kind != "agent_auth_err" {
		t.Fatalf("wrong token accepted: %+v", msg)
	}
	bad.expectClosed(t)
	if st := api.RemoteStatus(); len(st.PendingPairs) != 0 || len(st.AuthorizedClients) != 0 {
		t.Fatalf("agent branch touched pairing: %+v", st)
	}

	// Anything but agent_auth before authentication ends the connection.
	early, err := dialTestAgent(t, wsURL, hostPub)
	if err != nil {
		t.Fatal(err)
	}
	early.send(t, remoteWireMsg{Kind: "rpc_req", ID: "1", Method: "Bootstrap"})
	if msg, err := early.recv(3 * time.Second); err != nil || msg.Kind != "agent_auth_err" {
		t.Fatalf("unauthenticated request was not refused: %+v %v", msg, err)
	}
	early.expectClosed(t)

	conn := connectTestAgent(t, wsURL, cred)
	if got := api.RemoteStatus().ConnectedClients; got != 0 {
		t.Fatalf("agent connection counted as a paired device: %d", got)
	}
	if st, _ := admin.Status(); st.Credentials[0].Connections != 1 {
		t.Fatalf("connection not attributed to its credential: %+v", st.Credentials)
	}

	// Gate 1: nothing of API or AgentAdmin is reachable from an agent.
	for _, m := range []string{"Bootstrap", "SaveSettings", "Send", "TermCreate", "Status", "SavePolicy", "AgentAdmin.CreateCredential"} {
		if msg := conn.rpc(t, m); !strings.Contains(msg.Error, "no such method") {
			t.Fatalf("%s reachable from an agent: %+v", m, msg)
		}
	}
	conn.send(t, remoteWireMsg{Kind: "blob_req", ID: "b", Cwd: h.opts.DataDir, Path: "remote.json"})
	if msg, err := conn.recv(3 * time.Second); err != nil || msg.Kind != "blob_err" {
		t.Fatalf("blob_req not refused: %+v %v", msg, err)
	}

	// No push ever reaches an agent: the next frame must be the pong.
	h.opts.Push(Push{Kind: "removed", ConversationID: "x"})
	conn.send(t, remoteWireMsg{Kind: "ping", ID: "p"})
	if msg, err := conn.recv(3 * time.Second); err != nil || msg.Kind != "pong" {
		t.Fatalf("expected pong, got %+v %v", msg, err)
	}

	// Gate 2: the gateway refuses a caller without a live credential.
	gw := &AgentGateway{h: h}
	for _, id := range []string{"", "unknown"} {
		if _, err := gw.call(context.Background(), agentCaller{credentialID: id}, "List", nil); err != errAgentUnauthorized {
			t.Fatalf("caller %q passed the gateway: %v", id, err)
		}
	}
	calls := methodTable(api)
	for _, m := range []string{"Submit", "Get", "Wait", "Cancel_", "List", "RespondPermission"} {
		if _, ok := calls[m]; ok {
			t.Fatalf("gateway method %s is in the API table", m)
		}
	}

	if _, err := admin.RevokeCredential(cred.Credential.CredentialID); err != nil {
		t.Fatal(err)
	}
	conn.expectClosed(t)
	again, err := dialTestAgent(t, wsURL, hostPub)
	if err != nil {
		t.Fatal(err)
	}
	if msg := again.auth(t, cred.Token); msg.Kind != "agent_auth_err" {
		t.Fatalf("revoked token accepted: %+v", msg)
	}
}

func TestAgentConnectionsDropWithSwitches(t *testing.T) {
	h, api, wsURL := newTestHostWithRemote(t)
	admin := enableTestAgentAccess(t, h, nil)
	a, b := mustToken(t, admin, "a"), mustToken(t, admin, "b")

	ca, cb := connectTestAgent(t, wsURL, a), connectTestAgent(t, wsURL, b)
	if _, err := admin.RevokeCredential(a.Credential.CredentialID); err != nil {
		t.Fatal(err)
	}
	ca.expectClosed(t)
	if msg := cb.rpc(t, "List"); msg.Error != errAgentTasksUnavailable.Error() {
		t.Fatalf("unrelated credential affected: %+v", msg)
	}

	off := defaultAgentAccessPolicy()
	if _, err := admin.SavePolicy(off); err != nil {
		t.Fatal(err)
	}
	cb.expectClosed(t)

	enableTestAgentAccess(t, h, nil)
	cb = connectTestAgent(t, wsURL, b)
	s := h.getSettings()
	s.Remote.Enabled = false
	if _, err := api.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	cb.expectClosed(t)

	s.Remote.Enabled = true
	if _, err := api.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	wsURL = "ws://" + api.RemoteStatus().ListenAddr + "/api/remote/ws"
	cb = connectTestAgent(t, wsURL, b)
	if _, err := admin.RevokeAll(); err != nil {
		t.Fatal(err)
	}
	cb.expectClosed(t)
}

func TestAgentCredentialExpiry(t *testing.T) {
	fastAgentAuthFailure(t)
	h, _, wsURL := newTestHostWithRemote(t)
	admin := enableTestAgentAccess(t, h, nil)
	if _, err := admin.CreateCredential("old", now()-1); err == nil {
		t.Fatal("accepted an expiry in the past")
	}
	c, err := admin.CreateCredential("short", now()+1500)
	if err != nil {
		t.Fatal(err)
	}
	conn := connectTestAgent(t, wsURL, c)
	conn.expectClosed(t)
	late, err := dialTestAgent(t, wsURL, c.HostPubKey)
	if err != nil {
		t.Fatal(err)
	}
	if msg := late.auth(t, c.Token); msg.Kind != "agent_auth_err" {
		t.Fatalf("expired token accepted: %+v", msg)
	}
}

func TestAgentPreauthLimitIsSeparateFromDevices(t *testing.T) {
	h, api, wsURL := newTestHostWithRemote(t)
	enableTestAgentAccess(t, h, nil)
	hostPub := api.RemoteStatus().HostPubKey
	for i := 0; i < maxAgentPreauthConns; i++ {
		h.agentAccess.preauth <- struct{}{}
	}
	if _, err := dialTestAgent(t, wsURL, hostPub); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("limit not enforced: %v", err)
	}
	// A paired-device handshake still gets its own answer.
	if _, _, err := newTestRemoteClient(t).connect(t, wsURL, hostPub, "", nil); err == nil || !strings.Contains(err.Error(), "unauthorized") {
		t.Fatalf("device branch affected by the agent limit: %v", err)
	}
	for i := 0; i < maxAgentPreauthConns; i++ {
		<-h.agentAccess.preauth
	}
	conn, err := dialTestAgent(t, wsURL, hostPub)
	if err != nil {
		t.Fatal(err)
	}
	conn.ws.Close()
	deadline := time.Now().Add(3 * time.Second)
	for len(h.agentAccess.preauth) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("slot leaked by a client that left before authenticating")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAgentTranscriptIsDomainSeparated(t *testing.T) {
	b := make([]byte, 32)
	agent, err := agentTranscript(b, b[:16], b, b, b[:16])
	if err != nil {
		t.Fatal(err)
	}
	device, err := remoteTranscript(b, b, b[:16], b, b, b[:16])
	if err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(agent, device) {
		t.Fatal("agent and device transcripts must differ")
	}
}

// The management surface must be reachable neither over /api/call/* nor by a
// paired device, and SaveSettings must not touch the policy.
func TestAgentAdminUnreachableRemotely(t *testing.T) {
	h, api, wsURL := newTestHostWithRemote(t)
	enableTestAgentAccess(t, h, nil)
	policyFile := filepath.Join(h.opts.DataDir, "agent_access.json")
	before, err := os.ReadFile(policyFile)
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(Handler(api, NewHub(), fstest.MapFS{"index.html": {Data: []byte("x")}}, ""))
	defer srv.Close()
	pair, err := api.RemoteStartPair()
	if err != nil {
		t.Fatal(err)
	}
	ws, cipher, err := newTestRemoteClient(t).connect(t, wsURL, "", pair.Code, func() {
		for _, p := range api.RemoteStatus().PendingPairs {
			_ = api.RemoteApprovePair(p.ID)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	device := &testAgentConn{ws: ws, cipher: cipher}
	deviceCall := func(method string, args ...json.RawMessage) string {
		device.send(t, remoteWireMsg{Kind: "rpc_req", ID: method, Method: method, Args: args})
		for {
			msg, err := device.recv(10 * time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if msg.Kind == "rpc_res" && msg.ID == method {
				return msg.Error
			}
		}
	}

	names := []string{"Submit", "RespondPermission"}
	typ := reflect.TypeOf(&AgentAdmin{})
	for i := 0; i < typ.NumMethod(); i++ {
		names = append(names, typ.Method(i).Name, "AgentAdmin."+typ.Method(i).Name)
	}
	for _, name := range names {
		resp, err := http.Post(srv.URL+"/api/call/"+name, "application/json", strings.NewReader("[]"))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("/api/call/%s answered %d", name, resp.StatusCode)
		}
		if got := deviceCall(name); !strings.Contains(got, "no such method") {
			t.Fatalf("paired device reached %s: %q", name, got)
		}
	}

	raw, _ := json.Marshal(h.getSettings())
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	foreign := map[string]any{"enabled": false, "permissionMode": "auto", "allowRoots": []string{t.TempDir()}}
	m["agentAccess"], m["agent_access"] = foreign, foreign
	for k, v := range foreign {
		m[k] = v
	}
	raw, _ = json.Marshal(m)
	if got := deviceCall("SaveSettings", raw); got != "" {
		t.Fatal(got)
	}
	after, _ := os.ReadFile(policyFile)
	if string(before) != string(after) || !h.agentAccess.accepting() || h.agentAccess.tasksAutoAllow() {
		t.Fatal("SaveSettings changed the agent access policy")
	}
}

func TestServeIgnoresAgentAccessConfiguredOnDesktop(t *testing.T) {
	dir := t.TempDir()
	open := func(mode string) *Host {
		h, err := New(Options{DataDir: dir, CacheDir: filepath.Join(dir, "cache"), Mode: mode})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	d := open("desktop")
	admin := enableTestAgentAccess(t, d, nil)
	mustToken(t, admin, "ci")
	d.Close()

	h := open("web")
	defer h.Close()
	if _, err := h.ConfigureRemote(func(rs *RemoteSettings) { rs.Enabled, rs.ListenAddr = true, "127.0.0.1:0" }); err != nil {
		t.Fatal(err)
	}
	st := h.Remote().Status()
	if _, err := dialTestAgent(t, "ws://"+st.ListenAddr+"/api/remote/ws", st.HostPubKey); err == nil || !strings.Contains(err.Error(), "agent_disabled") {
		t.Fatalf("serve accepted an agent: %v", err)
	}
	if _, err := NewAgentAdmin(h).Status(); err == nil {
		t.Fatal("serve exposes agent management")
	}
}

func TestAgentAccessDetectsForeignEdits(t *testing.T) {
	dir := t.TempDir()
	open := func() (*Host, *AgentAdmin) {
		h, err := New(Options{DataDir: dir, CacheDir: filepath.Join(dir, "cache"), Mode: "desktop"})
		if err != nil {
			t.Fatal(err)
		}
		return h, NewAgentAdmin(h)
	}
	h, admin := open()
	enableTestAgentAccess(t, h, nil)
	created := mustToken(t, admin, "mine")
	credFile := filepath.Join(dir, "agent_credentials.json")
	raw, err := os.ReadFile(credFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), created.Token) {
		t.Fatal("the token is stored in clear text")
	}
	// Editing the file has no effect on the running app.
	forged := agentTokenPrefix + "forged"
	var f agentCredentialsFile
	_ = json.Unmarshal(raw, &f)
	f.Credentials = append(f.Credentials, agentCredential{CredentialID: "evil", TokenHash: hashAgentToken(forged), Name: "evil", CreatedAt: now()})
	edited, _ := json.Marshal(f)
	if err := os.WriteFile(credFile, edited, 0o600); err != nil {
		t.Fatal(err)
	}
	if h.agentAccess.credentialActive("evil") {
		t.Fatal("a running app picked up an edited file")
	}
	h.Close()

	// After a restart everything is off until the owner decides.
	h, admin = open()
	st, err := admin.Status()
	if err != nil || !st.NeedsReview || len(st.Credentials) != 2 {
		t.Fatalf("edit not reported: %+v %v", st, err)
	}
	if h.agentAccess.accepting() || h.agentAccess.credentialActive("evil") {
		t.Fatal("access stayed on with edited files")
	}
	p := defaultAgentAccessPolicy()
	if _, err := admin.SavePolicy(p); err == nil {
		t.Fatal("saving must not silently accept edited files")
	}
	if _, err := admin.CreateCredential("x", 0); err == nil {
		t.Fatal("issuing must not silently accept edited files")
	}
	if _, err := admin.RevokeCredential("evil"); err != nil {
		t.Fatal(err)
	}
	h.Close()

	h, admin = open()
	if st, _ := admin.Status(); !st.NeedsReview {
		t.Fatal("revoking accepted the edited files")
	}
	st, err = admin.ConfirmReview()
	if err != nil || st.NeedsReview || st.Policy.Enabled {
		t.Fatalf("confirm: %+v %v", st, err)
	}
	enableTestAgentAccess(t, h, nil)
	if h.agentAccess.credentialActive("evil") || !h.agentAccess.credentialActive(created.Credential.CredentialID) {
		t.Fatal("wrong credentials active after the review")
	}
	h.Close()

	h, _ = open()
	if !h.agentAccess.accepting() {
		t.Fatal("untouched files must load without a review")
	}
	h.Close()

	// Removing the seal, or one of the files, is a change as well.
	if err := os.Remove(filepath.Join(dir, "agent_access.seal")); err != nil {
		t.Fatal(err)
	}
	h, admin = open()
	defer h.Close()
	if st, _ := admin.Status(); !st.NeedsReview {
		t.Fatal("missing seal not reported")
	}
	if st, err := admin.ResetAccess(); err != nil || st.NeedsReview || len(st.Credentials) != 0 || st.Policy.Enabled {
		t.Fatalf("reset: %+v %v", st, err)
	}
}

func TestAgentPolicyAndSubmitValidation(t *testing.T) {
	h, _, _ := newTestHostWithRemote(t)
	base := t.TempDir()
	root := filepath.Join(base, "work")
	inside := filepath.Join(root, "repo")
	outside := filepath.Join(base, "work-other")
	for _, d := range []string{inside, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	admin := enableTestAgentAccess(t, h, func(p *AgentAccessPolicy) {
		p.AllowRoots = []string{root, root}
		p.AllowedAgentIDs = []string{"codex", "pi"}
	})
	st, _ := admin.Status()
	if len(st.Policy.AllowRoots) != 1 || st.Policy.PermissionMode != agentPermissionPassthrough {
		t.Fatalf("unexpected policy: %+v", st.Policy)
	}

	data := h.opts.DataDir
	if err := os.MkdirAll(filepath.Join(data, "bots"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{data, filepath.Dir(data), filepath.Join(data, "bots"), "relative", filepath.Join(base, "missing")} {
		p := st.Policy
		p.AllowRoots = []string{bad}
		if _, err := admin.SavePolicy(p); err == nil {
			t.Fatalf("root %q accepted", bad)
		}
	}
	for _, mode := range []string{"", "manual", "AUTO"} {
		p := st.Policy
		p.PermissionMode = mode
		if _, err := admin.SavePolicy(p); err == nil {
			t.Fatalf("mode %q accepted", mode)
		}
	}

	gw := &AgentGateway{h: h}
	ok := SubmitTaskRequest{IdempotencyKey: "k", AgentID: "codex", Cwd: inside, Prompt: "hi"}
	if _, err := gw.validateSubmit(ok); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	hasLink := os.Symlink(outside, link) == nil
	cases := map[string]func(*SubmitTaskRequest){
		"no key":          func(r *SubmitTaskRequest) { r.IdempotencyKey = " " },
		"no prompt":       func(r *SubmitTaskRequest) { r.Prompt = "" },
		"other agent":     func(r *SubmitTaskRequest) { r.AgentID = "gemini" },
		"pi asks nothing": func(r *SubmitTaskRequest) { r.AgentID = "pi" },
		"sibling prefix":  func(r *SubmitTaskRequest) { r.Cwd = outside },
		"dot dot":         func(r *SubmitTaskRequest) { r.Cwd = inside + "/../../work-other" },
		"data dir":        func(r *SubmitTaskRequest) { r.Cwd = data },
		"no cwd":          func(r *SubmitTaskRequest) { r.Cwd = "" },
	}
	if hasLink {
		cases["link out"] = func(r *SubmitTaskRequest) { r.Cwd = link }
	}
	for name, mutate := range cases {
		r := ok
		mutate(&r)
		if _, err := gw.validateSubmit(r); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	h.agentAccess.mu.Lock()
	h.agentAccess.policy.PermissionMode = "manual" // as loaded from a newer version
	h.agentAccess.mu.Unlock()
	if _, err := gw.validateSubmit(ok); err == nil {
		t.Error("unknown permission mode did not refuse the task")
	}
	if h.agentAccess.tasksAutoAllow() {
		t.Error("unknown permission mode auto-approves")
	}
}

func TestTaskConversationGuards(t *testing.T) {
	h, api, _ := newTestHostWithRemote(t)
	ctx := context.Background()
	gone := filepath.Join(t.TempDir(), "gone")
	add := func(id, taskID string) {
		h.store.create(Meta{ID: id, Title: id, AgentID: "codex", Cwd: gone, TaskID: taskID, Status: "idle"})
	}
	add("task", "t1")
	add("mine", "")
	blocks := []Block{{"type": "text", "text": "hi"}}
	calls := map[string]func(string) error{
		"Send":        func(id string) error { return api.Send(ctx, id, blocks, "") },
		"Interrupt":   func(id string) error { return api.Interrupt(ctx, id, blocks, "") },
		"SetMode":     func(id string) error { return api.SetMode(ctx, id, "x") },
		"SetConfig":   func(id string) error { return api.SetConfig(ctx, id, "model", "x") },
		"Steer":       func(id string) error { _, err := api.Steer(ctx, id, blocks, ""); return err },
		"SwitchAgent": func(id string) error { _, err := api.SwitchAgent(ctx, id, "nope", "", ""); return err },
	}
	for name, call := range calls {
		if err := call("task"); err != errTaskConversation {
			t.Errorf("%s on a task conversation: %v", name, err)
		}
	}
	if err := calls["SwitchAgent"]("mine"); err == errTaskConversation {
		t.Error("guard applies to ordinary conversations")
	}
	if err := h.guardTaskConversation(withTaskGateway(ctx), "task"); err != nil {
		t.Errorf("gateway refused: %v", err)
	}

	// The policy alone decides, whatever the global setting says.
	s := h.getSettings()
	s.AutoAllow = true
	if _, err := api.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	task, _ := h.store.meta("task")
	mine, _ := h.store.meta("mine")
	if h.effectiveAutoAllow(task) || !h.effectiveAutoAllow(mine) {
		t.Error("Settings.AutoAllow leaked into the task")
	}
	admin := enableTestAgentAccess(t, h, func(p *AgentAccessPolicy) { p.PermissionMode = agentPermissionAuto })
	s.AutoAllow = false
	if _, err := api.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	if !h.effectiveAutoAllow(task) || h.effectiveAutoAllow(mine) {
		t.Error("task does not follow the agent access policy")
	}
	st, _ := admin.Status()
	st.Policy.PermissionMode = agentPermissionPassthrough
	if _, err := admin.SavePolicy(st.Policy); err != nil {
		t.Fatal(err)
	}
	if h.effectiveAutoAllow(task) {
		t.Error("task still auto-approves after tightening")
	}

	h.liveMu.Lock()
	h.lives["task"] = &live{state: LiveState{Status: "running"}, pending: map[string]bool{}}
	h.liveMu.Unlock()
	if err := api.Delete("task"); err == nil {
		t.Error("deleted a running task")
	}
	h.liveMu.Lock()
	delete(h.lives, "task")
	h.liveMu.Unlock()
	if err := api.Delete("task"); err != nil {
		t.Errorf("finished task cannot be deleted: %v", err)
	}
}

func TestTaskSessionsOverSidecar(t *testing.T) {
	h, calls, mu := newFakeSidecarHost(t, false, func(_ *Host, method string, _ map[string]any) any {
		if method == "open" {
			return map[string]any{"acpSessionId": "acp-1", "configOptions": []any{}}
		}
		return map[string]any{}
	})
	h.opts.Mode = "desktop"
	h.remote = newRemoteManager(h)
	h.agentAccess = newAgentAccess(h)
	admin := enableTestAgentAccess(t, h, func(p *AgentAccessPolicy) { p.PermissionMode = agentPermissionAuto })
	ctx := context.Background()

	// A task whose directory is gone fails instead of running in the scratch dir.
	h.store.create(Meta{ID: "lost", AgentID: "codex", Cwd: filepath.Join(t.TempDir(), "gone"), TaskID: "t0"})
	if _, err := h.connect(ctx, "lost"); err == nil {
		t.Fatal("task opened without its working directory")
	}
	mu.Lock()
	if len(*calls) != 0 {
		t.Fatalf("sidecar was called: %+v", *calls)
	}
	mu.Unlock()

	h.store.create(Meta{ID: "task", AgentID: "codex", Cwd: t.TempDir(), TaskID: "t1"})
	h.store.create(Meta{ID: "mine", AgentID: "codex", Cwd: t.TempDir()})
	for _, id := range []string{"task", "mine"} {
		if _, err := h.connect(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	sent := func(method string) map[any]any {
		mu.Lock()
		defer mu.Unlock()
		out := map[any]any{}
		for _, c := range *calls {
			if c.Method == method {
				out[c.Params["key"]] = c.Params["autoAllow"]
			}
		}
		*calls = nil
		return out
	}
	if got := sent("open"); got["task"] != true || got["mine"] != false {
		t.Fatalf("open policies: %v", got)
	}
	st, _ := admin.Status()
	st.Policy.PermissionMode = agentPermissionPassthrough
	if _, err := admin.SavePolicy(st.Policy); err != nil {
		t.Fatal(err)
	}
	if got := sent("setAutoAllow"); got["task"] != false || got["mine"] != nil {
		t.Fatalf("tightening must reach the live task and nothing else: %v", got)
	}
}

func TestForkOfTaskBelongsToOwner(t *testing.T) {
	h, _ := newTestSpaceHost(t)
	parent := seedForkParent(t, h)
	h.store.update(parent.ID, func(m *Meta) { m.TaskID = "t1" })
	child, err := h.forkConversation(parent.ID, "u2")
	if err != nil {
		t.Fatal(err)
	}
	if child.TaskID != "" {
		t.Fatal("fork inherited the task id")
	}
}

func TestTaskConversationsSkipOwnerWebhooks(t *testing.T) {
	got := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- string(b)
	}))
	defer srv.Close()
	h, _, _ := newTestHostWithRemote(t)
	if _, err := h.ConfigureRemote(func(rs *RemoteSettings) {
		rs.Webhooks = []RemoteWebhook{{ID: "w", Enabled: true, Preset: "custom", URL: srv.URL, OnNeedYou: true, OnTurnDone: true}}
	}); err != nil {
		t.Fatal(err)
	}
	// The ordinary conversation goes last, so its webhooks prove delivery works.
	for _, m := range []Meta{{ID: "task", Title: "task-title", TaskID: "t1"}, {ID: "mine", Title: "mine-title"}} {
		h.store.create(m)
		h.liveMu.Lock()
		h.lives[m.ID] = &live{state: LiveState{Status: "running"}, pending: map[string]bool{}}
		h.liveMu.Unlock()
		h.agentEvents(m.ID, []Event{{"type": "permission_request", "requestId": "r", "toolCall": map[string]any{"title": "ls"}}})
		h.agentEvents(m.ID, []Event{{"type": "turn_end", "stopReason": "end_turn"}})
	}
	for i := 0; i < 2; i++ {
		select {
		case body := <-got:
			if strings.Contains(body, "task-title") {
				t.Fatalf("webhook sent for an external task: %s", body)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("ordinary conversation lost its webhooks")
		}
	}
	select {
	case body := <-got:
		t.Fatalf("extra webhook: %s", body)
	case <-time.After(300 * time.Millisecond):
	}
}
