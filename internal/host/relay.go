package host

import (
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

type rawWSFrame struct {
	data        []byte
	payloadType byte
}

var rawFrameCodec = websocket.Codec{
	Marshal: func(v any) ([]byte, byte, error) {
		f := v.(rawWSFrame)
		return f.data, f.payloadType, nil
	},
	Unmarshal: func(data []byte, payloadType byte, v any) error {
		f := v.(*rawWSFrame)
		cp := make([]byte, len(data))
		copy(cp, data)
		f.data = cp
		f.payloadType = payloadType
		return nil
	},
}

type relayHostConn struct {
	ws     *websocket.Conn
	sendMu sync.Mutex
}

func (rh *relayHostConn) sendJSON(v any) error {
	rh.sendMu.Lock()
	defer rh.sendMu.Unlock()
	return sendWSJSON(rh.ws, v)
}

type relayPendingSlot struct {
	ch   chan *websocket.Conn
	done chan struct{}
}

// RelayServer is a minimal zero-knowledge WebSocket blind relay.
// Desktop hosts dial outbound to /relay/host; clients connect to /relay/client/{deviceId};
// hosts accept each client on /relay/accept/{sessionId} and frames are piped blindly.
// All payloads stay end-to-end encrypted between host and client.
type RelayServer struct {
	token string

	mu      sync.Mutex
	hosts   map[string]*relayHostConn
	pending map[string]*relayPendingSlot
}

// NewRelayServer creates a new blind relay handler. When token is non-empty,
// every host and client connection must carry it via Bearer header or ?token=.
func NewRelayServer(token string) *RelayServer {
	return &RelayServer{
		token:   strings.TrimSpace(token),
		hosts:   map[string]*relayHostConn{},
		pending: map[string]*relayPendingSlot{},
	}
}

// Handler returns the http.Handler serving the relay endpoints.
func (rs *RelayServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mux.Handle("GET /relay/host", rs.wsServer(rs.handleHost))
	mux.Handle("GET /relay/client/{deviceId}", rs.wsServer(rs.handleClient))
	mux.Handle("GET /relay/accept/{sessionId}", rs.wsServer(rs.handleAccept))
	return mux
}

func (rs *RelayServer) authorized(r *http.Request) bool {
	if rs.token == "" {
		return true
	}
	got := strings.TrimSpace(r.URL.Query().Get("token"))
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		got = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(rs.token)) == 1
}

func (rs *RelayServer) wsServer(fn func(*websocket.Conn)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !rs.authorized(r) {
			httpError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		srv := websocket.Server{
			Handshake: func(cfg *websocket.Config, req *http.Request) error {
				return nil
			},
			Handler: func(ws *websocket.Conn) {
				ws.MaxPayloadBytes = 32 << 20
				fn(ws)
			},
		}
		srv.ServeHTTP(w, r)
	})
}

func relayHostChallengeMessage(deviceID, nonce string) []byte {
	return []byte("relay-host:" + deviceID + ":" + nonce)
}

func (rs *RelayServer) handleHost(ws *websocket.Conn) {
	defer ws.Close()
	deviceID := strings.TrimSpace(ws.Request().URL.Query().Get("deviceId"))
	if deviceID == "" {
		return
	}

	// Stateless cryptographic ownership verification: deviceId MUST equal
	// hex(SHA-256(hostPubKey)[:16]) and the host must sign a fresh challenge.
	// Prevents both pre-registration DoS and post-registration hijacking without
	// persisting any per-device state on the relay.
	nonceRaw, err := randomBytes(16)
	if err != nil {
		return
	}
	nonce := b64uEncode(nonceRaw)
	if err := sendWSJSON(ws, relayControlMsg{Type: "challenge", Nonce: nonce}); err != nil {
		return
	}
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	var regRaw string
	if err := websocket.Message.Receive(ws, &regRaw); err != nil {
		return
	}
	_ = ws.SetReadDeadline(time.Time{})

	var reg relayControlMsg
	if err := json.Unmarshal([]byte(regRaw), &reg); err != nil || reg.Type != "register" {
		_ = sendWSJSON(ws, relayControlMsg{Type: "error", Code: "bad_register", Message: "missing register response"})
		return
	}
	pubRaw, err := b64uDecode(reg.HostPubKey)
	sigRaw, sigErr := b64uDecode(reg.Signature)
	if err != nil || sigErr != nil ||
		len(pubRaw) != ed25519.PublicKeySize ||
		len(sigRaw) != ed25519.SignatureSize ||
		!ed25519.Verify(ed25519.PublicKey(pubRaw), relayHostChallengeMessage(deviceID, nonce), sigRaw) {
		_ = sendWSJSON(ws, relayControlMsg{Type: "error", Code: "bad_signature", Message: "invalid host challenge signature"})
		return
	}
	if remoteDeviceID(pubRaw) != deviceID {
		_ = sendWSJSON(ws, relayControlMsg{Type: "error", Code: "device_id_mismatch", Message: "deviceId does not match host public key"})
		return
	}

	hc := &relayHostConn{ws: ws}
	rs.mu.Lock()
	old := rs.hosts[deviceID]
	rs.hosts[deviceID] = hc
	rs.mu.Unlock()
	if old != nil && old.ws != ws {
		_ = old.sendJSON(relayControlMsg{
			Type:    "error",
			Code:    "replaced",
			Message: "同一设备指纹已在其他位置连接 Relay",
		})
		_ = old.ws.Close()
	}
	if err := hc.sendJSON(relayControlMsg{Type: "registered"}); err != nil {
		return
	}

	defer func() {
		rs.mu.Lock()
		if rs.hosts[deviceID] == hc {
			delete(rs.hosts, deviceID)
		}
		rs.mu.Unlock()
	}()

	done := make(chan struct{})
	defer close(done)
	go func() {
		tick := time.NewTicker(20 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				if err := hc.sendJSON(relayControlMsg{Type: "ping"}); err != nil {
					_ = ws.Close()
					return
				}
			}
		}
	}()

	for {
		_ = ws.SetReadDeadline(time.Now().Add(70 * time.Second))
		var raw string
		if err := websocket.Message.Receive(ws, &raw); err != nil {
			return
		}
		var msg relayControlMsg
		if json.Unmarshal([]byte(raw), &msg) == nil && msg.Type == "ping" {
			if err := hc.sendJSON(relayControlMsg{Type: "pong"}); err != nil {
				return
			}
		}
	}
}

func (rs *RelayServer) handleClient(ws *websocket.Conn) {
	defer ws.Close()
	deviceID := strings.TrimSpace(ws.Request().PathValue("deviceId"))
	if deviceID == "" {
		return
	}
	rs.mu.Lock()
	hc := rs.hosts[deviceID]
	if hc == nil {
		rs.mu.Unlock()
		b, _ := json.Marshal(remoteHandshakeNotice{
			Type:    "error",
			Code:    "host_offline",
			Message: "目标桌面端当前未连接到中继服务器",
		})
		_ = websocket.Message.Send(ws, string(b))
		return
	}
	sessionID := newID()
	slot := &relayPendingSlot{
		ch:   make(chan *websocket.Conn, 1),
		done: make(chan struct{}),
	}
	rs.pending[sessionID] = slot
	rs.mu.Unlock()

	cleanupPending := func() {
		rs.mu.Lock()
		delete(rs.pending, sessionID)
		rs.mu.Unlock()
	}

	if err := hc.sendJSON(relayControlMsg{Type: "accept", SessionID: sessionID}); err != nil {
		cleanupPending()
		b, _ := json.Marshal(remoteHandshakeNotice{
			Type:    "error",
			Code:    "host_offline",
			Message: "通知桌面端建立中继会话失败",
		})
		_ = websocket.Message.Send(ws, string(b))
		return
	}

	var hostWS *websocket.Conn
	select {
	case hostWS = <-slot.ch:
	case <-time.After(15 * time.Second):
		cleanupPending()
		b, _ := json.Marshal(remoteHandshakeNotice{
			Type:    "error",
			Code:    "relay_timeout",
			Message: "等待桌面端响应中继连接超时",
		})
		_ = websocket.Message.Send(ws, string(b))
		return
	}
	defer close(slot.done)
	defer hostWS.Close()

	pipeWebSockets(ws, hostWS)
}

func (rs *RelayServer) handleAccept(ws *websocket.Conn) {
	sessionID := strings.TrimSpace(ws.Request().PathValue("sessionId"))
	rs.mu.Lock()
	slot, ok := rs.pending[sessionID]
	if ok {
		delete(rs.pending, sessionID)
	}
	rs.mu.Unlock()
	if !ok {
		_ = ws.Close()
		return
	}
	select {
	case slot.ch <- ws:
		<-slot.done
	default:
		_ = ws.Close()
	}
}

func pipeWebSockets(a, b *websocket.Conn) {
	var once sync.Once
	closeBoth := func() {
		once.Do(func() {
			_ = a.Close()
			_ = b.Close()
		})
	}
	copyOne := func(dst, src *websocket.Conn) {
		defer closeBoth()
		for {
			var frame rawWSFrame
			if err := rawFrameCodec.Receive(src, &frame); err != nil {
				return
			}
			if err := rawFrameCodec.Send(dst, frame); err != nil {
				return
			}
		}
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); copyOne(b, a) }()
	go func() { defer wg.Done(); copyOne(a, b) }()
	wg.Wait()
}
