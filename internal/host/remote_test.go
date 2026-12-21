package host

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"golang.org/x/net/websocket"
)

func TestRemoteCryptoCipherAndReplay(t *testing.T) {
	hostPub, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	clientPub, clientPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostEph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	clientEph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cNonce, _ := randomBytes(16)
	sNonce, _ := randomBytes(16)

	transcript, err := remoteTranscript(clientPub, clientEph.PublicKey().Bytes(), cNonce, hostPub, hostEph.PublicKey().Bytes(), sNonce)
	if err != nil {
		t.Fatal(err)
	}
	sSig := remoteSignTranscript(hostPriv, "server", transcript)
	cSig := remoteSignTranscript(clientPriv, "client", transcript)
	if !remoteVerifyTranscript(hostPub, "server", transcript, sSig) {
		t.Fatal("server signature failed verification")
	}
	if remoteVerifyTranscript(hostPub, "client", transcript, sSig) {
		t.Fatal("role separation failed")
	}
	if !remoteVerifyTranscript(clientPub, "client", transcript, cSig) {
		t.Fatal("client signature failed verification")
	}

	hostKeys, err := deriveRemoteSessionKeys(hostEph, clientEph.PublicKey().Bytes(), transcript)
	if err != nil {
		t.Fatal(err)
	}
	clientKeys, err := deriveRemoteSessionKeys(clientEph, hostEph.PublicKey().Bytes(), transcript)
	if err != nil {
		t.Fatal(err)
	}
	hc, err := newHostE2EECipher(hostKeys)
	if err != nil {
		t.Fatal(err)
	}
	cc, err := newClientE2EECipher(clientKeys)
	if err != nil {
		t.Fatal(err)
	}

	f1 := cc.Seal([]byte(`{"kind":"ping","id":"1"}`))
	f2 := cc.Seal([]byte(`{"kind":"ping","id":"2"}`))

	// Out-of-order frame must fail.
	if _, err := hc.Open(f2); err == nil {
		t.Fatal("expected out-of-order frame to be rejected")
	}
	// Correct order succeeds.
	p1, err := hc.Open(f1)
	if err != nil || string(p1) != `{"kind":"ping","id":"1"}` {
		t.Fatalf("open f1 failed: %q err=%v", p1, err)
	}
	// Replay of f1 must fail.
	if _, err := hc.Open(f1); err == nil {
		t.Fatal("expected replayed frame to be rejected")
	}
	// Tampered ciphertext must fail.
	tampered := append([]byte(nil), f2...)
	tampered[len(tampered)-1] ^= 0xff
	if _, err := hc.Open(tampered); err == nil {
		t.Fatal("expected tampered frame to be rejected")
	}
	// Authentic f2 succeeds after failed attempts (recvSeq unchanged on error).
	p2, err := hc.Open(f2)
	if err != nil || string(p2) != `{"kind":"ping","id":"2"}` {
		t.Fatalf("open f2 failed: %q err=%v", p2, err)
	}

	// Host -> client direction works as well.
	sf := hc.Seal([]byte("hello client"))
	sp, err := cc.Open(sf)
	if err != nil || string(sp) != "hello client" {
		t.Fatalf("host->client failed: %q err=%v", sp, err)
	}
}

// testRemoteDialClient performs the client side of x-chat-remote/v1 E2EE handshake.
type testRemoteClient struct {
	pub    ed25519.PublicKey
	priv   ed25519.PrivateKey
	pubB64 string
}

func newTestRemoteClient(t *testing.T) *testRemoteClient {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &testRemoteClient{pub: pub, priv: priv, pubB64: b64uEncode(pub)}
}

func (tc *testRemoteClient) connect(
	t *testing.T,
	wsURL string,
	expectedHostPub string,
	pairCode string,
	onPending func(),
) (*websocket.Conn, *e2eeCipher, error) {
	t.Helper()
	ws, err := dialWSWithToken(wsURL, "")
	if err != nil {
		return nil, nil, err
	}
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		ws.Close()
		return nil, nil, err
	}
	cNonce, _ := randomBytes(16)
	if err := sendWSJSON(ws, remoteClientHello{
		Type:            "client_hello",
		Protocol:        remoteProtocolVersion,
		ClientPubKey:    tc.pubB64,
		ClientEphemeral: b64uEncode(eph.PublicKey().Bytes()),
		ClientNonce:     b64uEncode(cNonce),
		ClientName:      "Test Phone",
		PairCode:        pairCode,
	}); err != nil {
		ws.Close()
		return nil, nil, err
	}

	var sh remoteServerHello
	for {
		var raw string
		if err := websocket.Message.Receive(ws, &raw); err != nil {
			ws.Close()
			return nil, nil, err
		}
		var env map[string]any
		if err := json.Unmarshal([]byte(raw), &env); err != nil {
			ws.Close()
			return nil, nil, err
		}
		switch env["type"] {
		case "pair_pending":
			if onPending != nil {
				onPending()
			}
			continue
		case "error":
			ws.Close()
			msg, _ := env["message"].(string)
			code, _ := env["code"].(string)
			return nil, nil, &testRemoteErr{code: code, msg: msg}
		case "server_hello":
			if err := json.Unmarshal([]byte(raw), &sh); err != nil {
				ws.Close()
				return nil, nil, err
			}
		}
		break
	}

	if expectedHostPub != "" && sh.HostPubKey != expectedHostPub {
		ws.Close()
		t.Fatalf("host pubkey mismatch: got %s want %s", sh.HostPubKey, expectedHostPub)
	}
	hostPubRaw, err := b64uDecode(sh.HostPubKey)
	if err != nil {
		ws.Close()
		return nil, nil, err
	}
	serverEphRaw, err := b64uDecode(sh.ServerEphemeral)
	if err != nil {
		ws.Close()
		return nil, nil, err
	}
	serverNonce, err := b64uDecode(sh.ServerNonce)
	if err != nil {
		ws.Close()
		return nil, nil, err
	}
	serverSig, err := b64uDecode(sh.ServerSig)
	if err != nil {
		ws.Close()
		return nil, nil, err
	}
	transcript, err := remoteTranscript(tc.pub, eph.PublicKey().Bytes(), cNonce, hostPubRaw, serverEphRaw, serverNonce)
	if err != nil {
		ws.Close()
		return nil, nil, err
	}
	if !remoteVerifyTranscript(ed25519.PublicKey(hostPubRaw), "server", transcript, serverSig) {
		ws.Close()
		t.Fatal("invalid server signature")
	}
	clientSig := remoteSignTranscript(tc.priv, "client", transcript)
	if err := sendWSJSON(ws, remoteClientAuth{
		Type:      "client_auth",
		ClientSig: b64uEncode(clientSig),
	}); err != nil {
		ws.Close()
		return nil, nil, err
	}
	keys, err := deriveRemoteSessionKeys(eph, serverEphRaw, transcript)
	if err != nil {
		ws.Close()
		return nil, nil, err
	}
	cipher, err := newClientE2EECipher(keys)
	if err != nil {
		ws.Close()
		return nil, nil, err
	}
	return ws, cipher, nil
}

type testRemoteErr struct {
	code string
	msg  string
}

func (e *testRemoteErr) Error() string { return e.code + ": " + e.msg }

func newTestHostWithRemote(t *testing.T) (*Host, *API, string) {
	t.Helper()
	dir := t.TempDir()
	h, err := New(Options{
		DataDir:  dir,
		CacheDir: filepath.Join(dir, "cache"),
		Version:  "0.0.6-test",
		Mode:     "desktop",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	api := NewAPI(h)
	s := h.getSettings()
	s.Remote.Enabled = true
	s.Remote.ListenAddr = "127.0.0.1:0"
	s.Remote.DeviceName = "Test-Mac"
	if _, err := api.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	st := api.RemoteStatus()
	if !st.Running || st.ListenAddr == "" {
		t.Fatalf("expected remote listener running, got %+v", st)
	}
	wsURL := "ws://" + st.ListenAddr + "/api/remote/ws"
	return h, api, wsURL
}

func TestRemotePairingRPCBlobPushAndRevoke(t *testing.T) {
	h, api, wsURL := newTestHostWithRemote(t)
	st := api.RemoteStatus()
	client := newTestRemoteClient(t)

	// 1. Unauthorized without pair code must fail.
	if _, _, err := client.connect(t, wsURL, st.HostPubKey, "", nil); err == nil {
		t.Fatal("expected unauthorized client without pairCode to fail")
	}

	// 2. Start pairing, connect, approve on desktop, establish E2EE session.
	pair, err := api.RemoteStartPair()
	if err != nil || pair.Code == "" {
		t.Fatalf("RemoteStartPair failed: %+v err=%v", pair, err)
	}

	ws, cipher, err := client.connect(t, wsURL, st.HostPubKey, pair.Code, func() {
		go func() {
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				cur := api.RemoteStatus()
				if len(cur.PendingPairs) > 0 {
					_ = api.RemoteApprovePair(cur.PendingPairs[0].ID)
					return
				}
				time.Sleep(15 * time.Millisecond)
			}
		}()
	})
	if err != nil {
		t.Fatalf("paired connect failed: %v", err)
	}
	defer ws.Close()

	// Helper to send encrypted wire message and read until matching kind/id.
	sendMsg := func(m remoteWireMsg) {
		b, _ := json.Marshal(m)
		if err := websocket.Message.Send(ws, cipher.Seal(b)); err != nil {
			t.Fatalf("send encrypted frame: %v", err)
		}
	}
	recvMsg := func() remoteWireMsg {
		_ = ws.SetReadDeadline(time.Now().Add(3 * time.Second))
		var frame []byte
		if err := websocket.Message.Receive(ws, &frame); err != nil {
			t.Fatalf("recv encrypted frame: %v", err)
		}
		plain, err := cipher.Open(frame)
		if err != nil {
			t.Fatalf("open encrypted frame: %v", err)
		}
		var m remoteWireMsg
		if err := json.Unmarshal(plain, &m); err != nil {
			t.Fatalf("unmarshal wire msg: %v", err)
		}
		return m
	}

	// 3. RPC call: Bootstrap succeeds over E2EE.
	sendMsg(remoteWireMsg{Kind: "rpc_req", ID: "r1", Method: "Bootstrap", Args: []json.RawMessage{}})
	res := recvMsg()
	if res.Kind != "rpc_res" || res.ID != "r1" || res.Error != "" {
		t.Fatalf("unexpected Bootstrap rpc_res: %+v", res)
	}
	bootMap, ok := res.Result.(map[string]any)
	if !ok || bootMap["version"] != "0.0.6-test" {
		t.Fatalf("unexpected Bootstrap payload: %+v", res.Result)
	}

	// 4. Desktop-only & pairing-approval methods must be blocked remotely.
	for _, blocked := range []string{"PickFolder", "RemoteApprovePair", "RemoteRevokeClient"} {
		sendMsg(remoteWireMsg{Kind: "rpc_req", ID: "blk-" + blocked, Method: blocked, Args: []json.RawMessage{}})
		r := recvMsg()
		if r.Error == "" {
			t.Fatalf("expected %s to be blocked over remote", blocked)
		}
	}

	// 5. Encrypted workspace blob streaming.
	workDir := t.TempDir()
	sample := []byte("hello encrypted workspace file!\n" + strings.Repeat("A", 1024))
	if err := os.WriteFile(filepath.Join(workDir, "demo.txt"), sample, 0o644); err != nil {
		t.Fatal(err)
	}
	sendMsg(remoteWireMsg{Kind: "blob_req", ID: "b1", Cwd: workDir, Path: "demo.txt"})
	var gotBlob []byte
	for {
		m := recvMsg()
		if m.Kind == "blob_err" {
			t.Fatalf("blob_err: %s", m.Error)
		}
		if m.Kind != "blob_chunk" || m.ID != "b1" {
			continue
		}
		if m.Data != "" {
			chunk, err := base64.StdEncoding.DecodeString(m.Data)
			if err != nil {
				t.Fatal(err)
			}
			gotBlob = append(gotBlob, chunk...)
		}
		if m.EOF {
			break
		}
	}
	if string(gotBlob) != string(sample) {
		t.Fatalf("blob mismatch: got %d bytes, want %d bytes", len(gotBlob), len(sample))
	}

	// 6. Host Push fan-out reaches remote client encrypted.
	h.opts.Push(Push{Kind: "focus", ConversationID: "conv-remote-42"})
	pmsg := recvMsg()
	if pmsg.Kind != "push" || pmsg.Push == nil || pmsg.Push.ConversationID != "conv-remote-42" {
		t.Fatalf("unexpected push frame: %+v", pmsg)
	}

	// 7. Revoking client immediately closes live session and blocks reconnect.
	if err := api.RemoteRevokeClient(client.pubB64); err != nil {
		t.Fatalf("RemoteRevokeClient failed: %v", err)
	}
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	var dummy []byte
	if err := websocket.Message.Receive(ws, &dummy); err == nil {
		t.Fatal("expected live session to close after revoke")
	}
	if _, _, err := client.connect(t, wsURL, st.HostPubKey, "", nil); err == nil {
		t.Fatal("expected revoked client reconnect to fail")
	}
}

func TestRemoteBlindRelayEndToEnd(t *testing.T) {
	const relayToken = "relay-secret-123"
	relay := NewRelayServer(relayToken)
	relaySrv := httptest.NewServer(relay.Handler())
	defer relaySrv.Close()

	relayWSBase := "ws" + strings.TrimPrefix(relaySrv.URL, "http")

	h, api, _ := newTestHostWithRemote(t)
	s := h.getSettings()
	s.Remote.RelayURL = relayWSBase
	s.Remote.RelayToken = relayToken
	if _, err := api.SaveSettings(s); err != nil {
		t.Fatal(err)
	}

	// Wait for host to register with blind relay.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if api.RemoteStatus().RelayStatus == "connected" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	st := api.RemoteStatus()
	if st.RelayStatus != "connected" {
		t.Fatalf("host did not connect to relay: %+v", st)
	}

	// Pre-authorize a client via normal pair flow through the relay itself!
	pair, err := api.RemoteStartPair()
	if err != nil {
		t.Fatal(err)
	}
	client := newTestRemoteClient(t)
	clientRelayURL := relayWSBase + "/relay/client/" + st.DeviceID + "?token=" + relayToken

	// Wrong relay token must be rejected.
	badURL := relayWSBase + "/relay/client/" + st.DeviceID + "?token=wrong"
	if _, _, err := client.connect(t, badURL, st.HostPubKey, pair.Code, nil); err == nil {
		t.Fatal("expected bad relay token to fail")
	}

	ws, cipher, err := client.connect(t, clientRelayURL, st.HostPubKey, pair.Code, func() {
		go func() {
			dl := time.Now().Add(2 * time.Second)
			for time.Now().Before(dl) {
				cur := api.RemoteStatus()
				if len(cur.PendingPairs) > 0 {
					_ = api.RemoteApprovePair(cur.PendingPairs[0].ID)
					return
				}
				time.Sleep(15 * time.Millisecond)
			}
		}()
	})
	if err != nil {
		t.Fatalf("E2EE connect via blind relay failed: %v", err)
	}
	defer ws.Close()

	// Call Bootstrap over E2EE through the blind relay.
	reqBytes, _ := json.Marshal(remoteWireMsg{Kind: "rpc_req", ID: "relay-1", Method: "Bootstrap", Args: []json.RawMessage{}})
	if err := websocket.Message.Send(ws, cipher.Seal(reqBytes)); err != nil {
		t.Fatal(err)
	}
	_ = ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	var frame []byte
	if err := websocket.Message.Receive(ws, &frame); err != nil {
		t.Fatal(err)
	}
	plain, err := cipher.Open(frame)
	if err != nil {
		t.Fatal(err)
	}
	var res remoteWireMsg
	if err := json.Unmarshal(plain, &res); err != nil || res.ID != "relay-1" || res.Error != "" {
		t.Fatalf("unexpected relay rpc_res: %+v err=%v", res, err)
	}
}

func TestRemoteWebhooks(t *testing.T) {
	var mu sync.Mutex
	var received []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		received = append(received, body)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Redacted by default: should not contain secret command details.
	title, body := buildWebhookCopy("need_you", "MacBook", "Fix auth", "rm -rf /secret", false)
	if strings.Contains(body, "rm -rf") || strings.Contains(title, "rm -rf") {
		t.Fatalf("redacted webhook leaked details: title=%q body=%q", title, body)
	}
	_, bodyFull := buildWebhookCopy("need_you", "MacBook", "Fix auth", "Run tests", true)
	if !strings.Contains(bodyFull, "Run tests") {
		t.Fatalf("detailed webhook missing detail: %q", bodyFull)
	}

	for _, preset := range []string{"bark", "feishu", "dingtalk", "wecom", "telegram", "custom"} {
		wh := RemoteWebhook{
			ID:     preset,
			Name:   preset,
			Preset: preset,
			URL:    srv.URL,
			Secret: "chat-42",
		}
		if err := sendRemoteWebhook(context.Background(), wh, "Test Title", "Test Body", "https://remote.example"); err != nil {
			t.Fatalf("preset %s failed: %v", preset, err)
		}
	}
	mu.Lock()
	n := len(received)
	mu.Unlock()
	if n != 6 {
		t.Fatalf("expected 6 webhook deliveries, got %d", n)
	}
}

func TestRemoteServeAuthWhenDisabled(t *testing.T) {
	dir := t.TempDir()
	hub := NewHub()
	h, err := New(Options{
		DataDir:  dir,
		CacheDir: filepath.Join(dir, "cache"),
		Version:  "0.0.6-test",
		Mode:     "web",
		Push:     hub.Push,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	api := NewAPI(h)
	memFS := fstest.MapFS{"index.html": {Data: []byte("<html>ok</html>")}}
	srv := httptest.NewServer(Handler(api, hub, memFS, "secret-tok"))
	defer srv.Close()

	// 1. Disabled + no token => 401 (must not bypass serve token gate).
	resp, err := http.Get(srv.URL + "/api/remote/info")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /api/remote/info when disabled, got %d", resp.StatusCode)
	}

	// 2. Disabled + valid token => 404 (remote control disabled, no host identity leak).
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/remote/info", nil)
	req.Header.Set("Authorization", "Bearer secret-tok")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for authenticated /api/remote/info when disabled, got %d", resp.StatusCode)
	}

	// 3. Disabled => WS handshake on /api/remote/ws without token fails.
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/remote/ws"
	client := newTestRemoteClient(t)
	if _, _, err := client.connect(t, wsURL, "", "", nil); err == nil {
		t.Fatal("expected WS connect to fail when remote is disabled")
	}

	// 4. Enable remote control => /api/remote/info returns 200 and pairing works via serve WS.
	s := h.getSettings()
	s.Remote.Enabled = true
	s.Remote.ListenAddr = "127.0.0.1:0"
	if _, err := api.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	resp, err = http.Get(srv.URL + "/api/remote/info")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for /api/remote/info when enabled, got %d", resp.StatusCode)
	}

	pair, err := api.RemoteStartPair()
	if err != nil {
		t.Fatal(err)
	}
	st := api.RemoteStatus()
	ws, _, err := client.connect(t, wsURL, st.HostPubKey, pair.Code, func() {
		go func() {
			dl := time.Now().Add(2 * time.Second)
			for time.Now().Before(dl) {
				if cur := api.RemoteStatus(); len(cur.PendingPairs) > 0 {
					_ = api.RemoteApprovePair(cur.PendingPairs[0].ID)
					return
				}
				time.Sleep(15 * time.Millisecond)
			}
		}()
	})
	if err != nil {
		t.Fatalf("expected serve WS connect to succeed when enabled: %v", err)
	}
	defer ws.Close()

	// 5. Disable remote control again => active serve WS drops immediately & reconnect fails.
	s.Remote.Enabled = false
	if _, err := api.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	var dummy []byte
	if err := websocket.Message.Receive(ws, &dummy); err == nil {
		t.Fatal("expected active serve WS session to close when remote is disabled")
	}
	if _, _, err := client.connect(t, wsURL, st.HostPubKey, "", nil); err == nil {
		t.Fatal("expected authorized client reconnect to fail after disabling remote")
	}
}

func TestRemoteBlockedMethodsAndSettingsIsolation(t *testing.T) {
	h, api, wsURL := newTestHostWithRemote(t)
	s := h.getSettings()
	s.Remote.RelayToken = "top-secret-relay-token"
	s.Remote.Webhooks = []RemoteWebhook{{ID: "w1", Name: "Bark", Preset: "bark", URL: "https://api.day.app/secret"}}
	if _, err := api.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	st := api.RemoteStatus()
	pair, err := api.RemoteStartPair()
	if err != nil {
		t.Fatal(err)
	}
	client := newTestRemoteClient(t)
	ws, cipher, err := client.connect(t, wsURL, st.HostPubKey, pair.Code, func() {
		go func() {
			dl := time.Now().Add(2 * time.Second)
			for time.Now().Before(dl) {
				if cur := api.RemoteStatus(); len(cur.PendingPairs) > 0 {
					_ = api.RemoteApprovePair(cur.PendingPairs[0].ID)
					return
				}
				time.Sleep(15 * time.Millisecond)
			}
		}()
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	var observedPushes []Push
	callRPC := func(id, method string, args ...any) remoteWireMsg {
		rawArgs := make([]json.RawMessage, len(args))
		for i, a := range args {
			b, _ := json.Marshal(a)
			rawArgs[i] = b
		}
		b, _ := json.Marshal(remoteWireMsg{Kind: "rpc_req", ID: id, Method: method, Args: rawArgs})
		if err := websocket.Message.Send(ws, cipher.Seal(b)); err != nil {
			t.Fatal(err)
		}
		for {
			_ = ws.SetReadDeadline(time.Now().Add(3 * time.Second))
			var frame []byte
			if err := websocket.Message.Receive(ws, &frame); err != nil {
				t.Fatal(err)
			}
			plain, err := cipher.Open(frame)
			if err != nil {
				t.Fatal(err)
			}
			var m remoteWireMsg
			if err := json.Unmarshal(plain, &m); err != nil {
				t.Fatal(err)
			}
			if m.Kind == "push" && m.Push != nil {
				observedPushes = append(observedPushes, *m.Push)
				continue
			}
			if m.Kind == "rpc_res" && m.ID == id {
				return m
			}
		}
	}

	blockedCases := []string{
		"PickFolder",
		"OpenEditorWindow",
		"CloseEditorWindow",
		"FocusMainWindow",
		"SetEditorAlwaysOnTop",
		"SetEditorDirty",
		"Reveal",
		"OpenExternal",
		"CheckUpdates",
		"RemoteStatus",
		"RemoteStartPair",
		"RemoteCancelPair",
		"RemoteApprovePair",
		"RemoteRejectPair",
		"RemoteRevokeClient",
		"RemoteStartTunnel",
		"RemoteStopTunnel",
		"RemoteTestWebhook",
	}
	for _, method := range blockedCases {
		t.Run("block_"+method, func(t *testing.T) {
			res := callRPC("blk-"+method, method)
			if res.Error == "" {
				t.Fatalf("expected method %s to be blocked over remote RPC", method)
			}
		})
	}

	// Bootstrap over remote must not leak RelayToken or Webhooks.
	bootRes := callRPC("boot", "Bootstrap")
	if bootRes.Error != "" {
		t.Fatalf("Bootstrap failed: %s", bootRes.Error)
	}
	bootJSON, _ := json.Marshal(bootRes.Result)
	if strings.Contains(string(bootJSON), "top-secret-relay-token") || strings.Contains(string(bootJSON), "api.day.app/secret") {
		t.Fatalf("remote Bootstrap leaked sensitive remote settings: %s", bootJSON)
	}

	// Remote SaveSettings can update regular settings (e.g. Theme) but cannot alter Settings.Remote.
	evil := h.getSettings()
	evil.Theme = "dark"
	evil.Remote.Enabled = false
	evil.Remote.RelayURL = "wss://attacker.invalid"
	evil.Remote.RelayToken = "evil-token"
	evil.Remote.CloudflaredEnabled = true
	evil.Remote.Webhooks = nil
	saveRes := callRPC("save", "SaveSettings", evil)
	if saveRes.Error != "" {
		t.Fatalf("SaveSettings failed: %s", saveRes.Error)
	}
	after := h.getSettings()
	if after.Theme != "dark" {
		t.Fatalf("expected non-remote setting Theme=dark to persist, got %q", after.Theme)
	}
	if !after.Remote.Enabled || after.Remote.RelayURL != "" || after.Remote.RelayToken != "top-secret-relay-token" || len(after.Remote.Webhooks) != 1 {
		t.Fatalf("remote SaveSettings modified protected Settings.Remote: %+v", after.Remote)
	}

	// Trigger a local SaveSettings too and verify all settings push frames are redacted.
	localCopy := h.getSettings()
	localCopy.SendKey = "enter"
	if _, err := api.SaveSettings(localCopy); err != nil {
		t.Fatal(err)
	}
	// Drain until we've observed at least one settings push frame (using a ping barrier).
	_ = callRPC("ping-drain", "Bootstrap")
	sawSettingsPush := false
	for _, p := range observedPushes {
		if p.Kind != "settings" {
			continue
		}
		sawSettingsPush = true
		pj, _ := json.Marshal(p)
		if strings.Contains(string(pj), "top-secret-relay-token") || strings.Contains(string(pj), "api.day.app/secret") {
			t.Fatalf("settings push frame leaked sensitive remote settings: %s", pj)
		}
	}
	if !sawSettingsPush {
		t.Fatal("expected to observe at least one settings push frame after SaveSettings")
	}
}

func TestRemotePairCodeOneTimeUse(t *testing.T) {
	_, api, wsURL := newTestHostWithRemote(t)
	st := api.RemoteStatus()
	pair, err := api.RemoteStartPair()
	if err != nil {
		t.Fatal(err)
	}

	c1 := newTestRemoteClient(t)
	c2 := newTestRemoteClient(t)

	c1Pending := make(chan struct{})
	c1Done := make(chan error, 1)
	go func() {
		ws, _, err := c1.connect(t, wsURL, st.HostPubKey, pair.Code, func() {
			close(c1Pending)
		})
		if ws != nil {
			ws.Close()
		}
		c1Done <- err
	}()

	select {
	case <-c1Pending:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for first client to reach pair_pending")
	}

	// Second client reusing the same pairing code must be rejected immediately.
	if _, _, err := c2.connect(t, wsURL, st.HostPubKey, pair.Code, nil); err == nil {
		t.Fatal("expected second client reusing one-time pair code to fail")
	}
	cur := api.RemoteStatus()
	if len(cur.PendingPairs) != 1 {
		t.Fatalf("expected exactly 1 pending pair, got %d", len(cur.PendingPairs))
	}
	if cur.ActivePair != nil {
		t.Fatal("expected activePair to be cleared once consumed")
	}

	// Approve c1 cleanly so goroutine exits.
	if err := api.RemoteApprovePair(cur.PendingPairs[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := <-c1Done; err != nil {
		t.Fatalf("expected first client pairing to succeed after approval: %v", err)
	}
}

func TestRemoteRelayDeviceIDBindingAntiHijack(t *testing.T) {
	// Open stateless relay (no shared token): cryptographic binding
	// deviceId == hex(SHA-256(hostPub)[:16]) + Ed25519 challenge signature must
	// stop BOTH pre-registration DoS and post-registration hijacking.
	relay := NewRelayServer("")
	relaySrv := httptest.NewServer(relay.Handler())
	defer relaySrv.Close()
	relayWSBase := "ws" + strings.TrimPrefix(relaySrv.URL, "http")

	h, api, _ := newTestHostWithRemote(t)
	stBefore := api.RemoteStatus()
	hostPubRaw, err := b64uDecode(stBefore.HostPubKey)
	if err != nil {
		t.Fatal(err)
	}
	if stBefore.DeviceID != remoteDeviceID(hostPubRaw) {
		t.Fatalf("expected deviceId %s to match derived pubkey id %s", stBefore.DeviceID, remoteDeviceID(hostPubRaw))
	}

	attemptHijack := func(label string) {
		t.Helper()
		attackerPub, attackerPriv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		attackerWS, err := dialWSWithToken(relayWSBase+"/relay/host?deviceId="+stBefore.DeviceID, "")
		if err != nil {
			t.Fatal(err)
		}
		defer attackerWS.Close()

		var chRaw string
		if err := websocket.Message.Receive(attackerWS, &chRaw); err != nil {
			t.Fatalf("%s: attacker did not receive challenge: %v", label, err)
		}
		var ch relayControlMsg
		if err := json.Unmarshal([]byte(chRaw), &ch); err != nil || ch.Type != "challenge" {
			t.Fatalf("%s: unexpected challenge msg: %s", label, chRaw)
		}
		sig := ed25519.Sign(attackerPriv, relayHostChallengeMessage(stBefore.DeviceID, ch.Nonce))
		if err := sendWSJSON(attackerWS, relayControlMsg{
			Type:       "register",
			HostPubKey: b64uEncode(attackerPub),
			Signature:  b64uEncode(sig),
		}); err != nil {
			t.Fatal(err)
		}
		var respRaw string
		if err := websocket.Message.Receive(attackerWS, &respRaw); err != nil {
			t.Fatalf("%s: expected error response to attacker: %v", label, err)
		}
		var resp relayControlMsg
		if err := json.Unmarshal([]byte(respRaw), &resp); err != nil || resp.Type != "error" || resp.Code != "device_id_mismatch" {
			t.Fatalf("%s: expected device_id_mismatch rejection, got: %s", label, respRaw)
		}
	}

	// 1. Pre-registration hijack attempt BEFORE the legitimate host ever connects to relay.
	attemptHijack("pre-registration")

	// 2. Legitimate host connects and succeeds cleanly.
	s := h.getSettings()
	s.Remote.RelayURL = relayWSBase
	if _, err := api.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if api.RemoteStatus().RelayStatus == "connected" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	st := api.RemoteStatus()
	if st.RelayStatus != "connected" {
		t.Fatalf("legitimate host did not connect to relay: %+v", st)
	}

	// 3. Post-registration hijack attempt while legitimate host is online.
	attemptHijack("post-registration")

	// 4. Legitimate host remains registered and reachable through the relay.
	pair, err := api.RemoteStartPair()
	if err != nil {
		t.Fatal(err)
	}
	client := newTestRemoteClient(t)
	clientWS, _, err := client.connect(t, relayWSBase+"/relay/client/"+st.DeviceID, st.HostPubKey, pair.Code, func() {
		go func() {
			dl := time.Now().Add(2 * time.Second)
			for time.Now().Before(dl) {
				if cur := api.RemoteStatus(); len(cur.PendingPairs) > 0 {
					_ = api.RemoteApprovePair(cur.PendingPairs[0].ID)
					return
				}
				time.Sleep(15 * time.Millisecond)
			}
		}()
	})
	if err != nil {
		t.Fatalf("legitimate host became unreachable after hijack attempt: %v", err)
	}
	clientWS.Close()
}

func TestRemoteRelayBidirectionalKeepaliveAndReplacedNotice(t *testing.T) {
	prevPing := relayControlPingInterval
	prevRead := relayControlReadTimeout
	relayControlPingInterval = 40 * time.Millisecond
	relayControlReadTimeout = 500 * time.Millisecond
	defer func() {
		relayControlPingInterval = prevPing
		relayControlReadTimeout = prevRead
	}()

	relay := NewRelayServer("tok")
	relaySrv := httptest.NewServer(relay.Handler())
	defer relaySrv.Close()
	relayWSBase := "ws" + strings.TrimPrefix(relaySrv.URL, "http")

	h, api, _ := newTestHostWithRemote(t)
	s := h.getSettings()
	s.Remote.Enabled = true
	s.Remote.RelayURL = relayWSBase
	s.Remote.RelayToken = "tok"
	if _, err := api.SaveSettings(s); err != nil {
		t.Fatal(err)
	}

	// Wait for host to register and survive several bidirectional ping/pong cycles.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if api.RemoteStatus().RelayStatus == "connected" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	st := api.RemoteStatus()
	if st.RelayStatus != "connected" {
		t.Fatalf("expected connected relay status, got %+v", st)
	}
	// Sleep > 3x ping interval and ensure connection stays connected without flapping.
	time.Sleep(160 * time.Millisecond)
	if cur := api.RemoteStatus(); cur.RelayStatus != "connected" || cur.RelayError != "" {
		t.Fatalf("relay should stay stably connected across keepalive pings, got %+v", cur)
	}

	// Simulate a second instance with the SAME host identity connecting to the relay:
	// RelayServer must notify the existing host with code="replaced", causing the
	// displaced host to surface the reason and back off instead of immediately kicking back.
	dupWS, err := dialWSWithToken(relayWSBase+"/relay/host?deviceId="+st.DeviceID+"&token=tok", "tok")
	if err != nil {
		t.Fatalf("dial duplicate host: %v", err)
	}
	defer dupWS.Close()
	if err := h.remote.authenticateRelayHost(dupWS); err != nil {
		t.Fatalf("authenticate duplicate host: %v", err)
	}

	// Also verify host-initiated ping gets pong back on the duplicate control WS.
	if err := sendWSJSON(dupWS, relayControlMsg{Type: "ping"}); err != nil {
		t.Fatalf("send ping: %v", err)
	}
	_ = dupWS.SetReadDeadline(time.Now().Add(2 * time.Second))
	var pongRaw string
	if err := websocket.Message.Receive(dupWS, &pongRaw); err != nil {
		t.Fatalf("receive pong: %v", err)
	}
	var pongMsg relayControlMsg
	if err := json.Unmarshal([]byte(pongRaw), &pongMsg); err != nil || pongMsg.Type != "pong" {
		t.Fatalf("expected pong reply, got %q", pongRaw)
	}

	// Displaced host should enter connecting with a clear replaced error message (and back off).
	deadline = time.Now().Add(2 * time.Second)
	var displaced RemoteStatus
	for time.Now().Before(deadline) {
		displaced = api.RemoteStatus()
		if displaced.RelayStatus == "connecting" && strings.Contains(displaced.RelayError, "其他位置") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if displaced.RelayStatus != "connecting" || !strings.Contains(displaced.RelayError, "其他位置") {
		t.Fatalf("expected displaced host to report replaced error and back off, got %+v", displaced)
	}
}

func TestRemoteSelectEndpointsForMode(t *testing.T) {
	all := []RemoteEndpoint{
		{Kind: "lan", URL: "ws://192.168.31.195:4319/api/remote/ws", Label: "LAN 1", Priority: 10},
		{Kind: "lan", URL: "ws://10.0.0.8:4319/api/remote/ws", Label: "LAN 2", Priority: 11},
		{Kind: "cloudflared", URL: "wss://demo-abc.trycloudflare.com/api/remote/ws", Label: "Tunnel", Priority: 20},
		{Kind: "custom", URL: "wss://mac.example.com/api/remote/ws", Label: "Custom", Priority: 15},
		{Kind: "tailscale", URL: "wss://my-mac.tail123.ts.net/api/remote/ws", Label: "TS HTTPS", Priority: 12},
		{Kind: "tailscale", URL: "ws://100.64.0.1:4319/api/remote/ws", Label: "TS IP", Priority: 13},
		{Kind: "relay", URL: "wss://relay.example.com/relay/client/dev1", Label: "Relay", Priority: 30},
	}

	got := selectEndpointsForMode("lan", "", all)
	if len(got) != 1 || got[0].URL != "ws://192.168.31.195:4319/api/remote/ws" {
		t.Fatalf("lan default: got %+v", got)
	}
	got = selectEndpointsForMode("lan", "10.0.0.8", all)
	if len(got) != 1 || got[0].URL != "ws://10.0.0.8:4319/api/remote/ws" {
		t.Fatalf("lan explicit host: got %+v", got)
	}
	got = selectEndpointsForMode("cloudflared", "", all)
	if len(got) != 1 || got[0].Kind != "cloudflared" {
		t.Fatalf("cloudflared mode: got %+v", got)
	}
	got = selectEndpointsForMode("custom", "", all)
	if len(got) != 2 || got[0].Kind != "custom" || got[1].Kind != "tailscale" {
		t.Fatalf("custom mode should include custom + wss tailscale only: got %+v", got)
	}
	got = selectEndpointsForMode("relay", "", all)
	if len(got) != 1 || got[0].Kind != "relay" {
		t.Fatalf("relay mode: got %+v", got)
	}
}

func TestConfigureRemoteHeadless(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Options{DataDir: dir, CacheDir: dir, Version: "test", Mode: "web"})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	st, err := h.ConfigureRemote(func(rs *RemoteSettings) {
		rs.Enabled = true
		rs.DeviceName = "linux-gpu-01"
		rs.ListenAddr = "127.0.0.1:0"
		rs.Mode = "lan"
	})
	if err != nil {
		t.Fatalf("ConfigureRemote failed: %v", err)
	}
	if !st.Enabled || !st.Running {
		t.Fatalf("expected remote enabled & running, got %+v", st)
	}
	if st.DeviceName != "linux-gpu-01" {
		t.Fatalf("expected device name linux-gpu-01, got %q", st.DeviceName)
	}

	// Verify persisted settings reload cleanly.
	loaded := loadSettings(dir)
	if !loaded.Remote.Enabled || loaded.Remote.DeviceName != "linux-gpu-01" {
		t.Fatalf("persisted remote settings mismatch: %+v", loaded.Remote)
	}

	// Verify pairing session can be started headless immediately.
	sess, err := h.Remote().StartPair()
	if err != nil {
		t.Fatalf("StartPair failed: %v", err)
	}
	if sess.Code == "" || sess.Payload == "" {
		t.Fatalf("expected non-empty pair code and payload, got %+v", sess)
	}
}

func TestNormalizeWebAppBase(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"   ", ""},
		{"mac.example.com", "https://mac.example.com"},
		{"https://mac.example.com/", "https://mac.example.com"},
		{"https://mac.example.com/x-chat", "https://mac.example.com/x-chat"},
		{"https://mac.example.com/x-chat///", "https://mac.example.com/x-chat"},
		{"https://mac.example.com/?utm=1#go", "https://mac.example.com"},
		{"wss://mac.example.com/api/remote/ws", "https://mac.example.com"},
		{"ws://192.168.1.5:4319/api/remote/ws", "http://192.168.1.5:4319"},
		{"http://mac.example.com", "http://mac.example.com"},
		{"ftp://mac.example.com", ""},
		{"javascript:alert(1)", ""},
		{"https://user:pass@mac.example.com", ""},
		{"not a url", ""},
	}
	for _, c := range cases {
		if got := normalizeWebAppBase(c.in); got != c.want {
			t.Errorf("normalizeWebAppBase(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestResolveRemoteWebAppBase(t *testing.T) {
	if got := resolveRemoteWebAppBase(RemoteSettings{}); got != defaultRemoteWebAppURL {
		t.Errorf("empty settings should keep the hosted client, got %q", got)
	}
	if got := resolveRemoteWebAppBase(RemoteSettings{Mode: "lan", CustomURL: "https://mac.example.com"}); got != defaultRemoteWebAppURL {
		t.Errorf("lan mode should not follow a stale custom url, got %q", got)
	}
	if got := resolveRemoteWebAppBase(RemoteSettings{Mode: "custom", CustomURL: "wss://mac.example.com/api/remote/ws"}); got != "https://mac.example.com" {
		t.Errorf("custom mode should default the pairing page to the custom domain, got %q", got)
	}
	if got := resolveRemoteWebAppBase(RemoteSettings{
		Mode:      "custom",
		CustomURL: "https://mac.example.com",
		WebAppURL: "https://chat.example.com/x-chat",
	}); got != "https://chat.example.com/x-chat" {
		t.Errorf("an explicit webAppUrl must win, got %q", got)
	}
	if got := resolveRemoteWebAppBase(RemoteSettings{Mode: "custom", CustomURL: "http://192.168.1.5:4319"}); got != defaultRemoteWebAppURL {
		t.Errorf("an insecure custom endpoint should not become the default page, got %q", got)
	}
}

func TestPairLinkBaseKeepsInsecurePayloadOnLANOrigin(t *testing.T) {
	// A ws://-only payload cannot be opened from an https page, so the link stays
	// on the host's own http origin even when a domain is configured.
	lanOnly := []RemoteEndpoint{{Kind: "lan", URL: "ws://192.168.1.5:4319/api/remote/ws"}}
	if got := pairLinkBase(lanOnly, "https://chat.example.com"); got != "http://192.168.1.5:4319" {
		t.Errorf("ws-only payload should use the LAN origin, got %q", got)
	}
	wss := []RemoteEndpoint{
		{Kind: "custom", URL: "wss://chat.example.com/api/remote/ws"},
		{Kind: "lan", URL: "ws://192.168.1.5:4319/api/remote/ws"},
	}
	if got := pairLinkBase(wss, "https://chat.example.com"); got != "https://chat.example.com" {
		t.Errorf("wss payload should use the configured domain, got %q", got)
	}
	if got := pairLinkBase(wss, "http://192.168.1.5:4319"); got != "http://192.168.1.5:4319" {
		t.Errorf("an explicitly configured http page must be honoured, got %q", got)
	}
	if got := pairLinkBase(nil, defaultRemoteWebAppURL); got != defaultRemoteWebAppURL {
		t.Errorf("no endpoint should keep the hosted client, got %q", got)
	}
}

func TestPairShareURLFollowsCustomDomain(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Options{DataDir: dir, CacheDir: dir, Version: "test", Mode: "web"})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	if _, err := h.ConfigureRemote(func(rs *RemoteSettings) {
		rs.Enabled = true
		rs.ListenAddr = "127.0.0.1:0"
		rs.Mode = "custom"
		rs.CustomURL = "https://mac.example.com"
	}); err != nil {
		t.Fatalf("ConfigureRemote failed: %v", err)
	}
	sess, err := h.Remote().StartPair()
	if err != nil {
		t.Fatalf("StartPair failed: %v", err)
	}
	if !strings.HasPrefix(sess.ShareURL, "https://mac.example.com/?pair=") {
		t.Fatalf("expected the pairing link on the custom domain, got %q", sess.ShareURL)
	}

	if _, err := h.ConfigureRemote(func(rs *RemoteSettings) {
		rs.WebAppURL = "chat.example.com/x-chat"
	}); err != nil {
		t.Fatalf("ConfigureRemote failed: %v", err)
	}
	updated := h.Remote().Status().ActivePair
	if updated == nil {
		t.Fatal("expected the active pair session to survive a settings change")
	}
	if !strings.HasPrefix(updated.ShareURL, "https://chat.example.com/x-chat/?pair=") {
		t.Fatalf("expected a bare domain to gain https:// and keep its subpath, got %q", updated.ShareURL)
	}
}

func TestWebhookDeepLinkPreselectsHost(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Options{DataDir: dir, CacheDir: dir, Version: "test", Mode: "web"})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	rm := h.Remote()
	if _, err := h.ConfigureRemote(func(rs *RemoteSettings) {
		rs.Enabled = true
		rs.ListenAddr = "127.0.0.1:0"
		rs.Mode = "custom"
		rs.WebAppURL = "https://chat.example.com/x-chat"
	}); err != nil {
		t.Fatalf("ConfigureRemote failed: %v", err)
	}

	origin := "https://chat.example.com/x-chat/"
	host := "host=" + url.QueryEscape(rm.deviceID)
	if got := rm.webhookDeepLink(""); got != origin+"?"+host {
		t.Fatalf("test notification deep link = %q, want %q", got, origin+"?"+host)
	}
	// url.Values.Encode sorts keys, so the conversation hint lands before the host.
	if got := rm.webhookDeepLink("conv-1"); got != origin+"?conv=conv-1&"+host {
		t.Fatalf("approval deep link = %q, want %q", got, origin+"?conv=conv-1&"+host)
	}
}
