package agentclient

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/websocket"

	"github.com/antdv-next/x-chat/internal/host"
)

const (
	protocolVersion          = "x-chat-remote/v1"
	agentScope               = protocolVersion + "/agent"
	defaultHeartbeatInterval = 20 * time.Second
	handshakeTimeout         = 15 * time.Second
)

// Config configures an E2EE external Agent client connecting to a Vane host.
type Config struct {
	URL               string
	HostPubKey        string // pinned base64url Ed25519 host public key (required)
	Token             string // vane_at_... token from VANE_TOKEN or --token-file
	ClientName        string
	RelayToken        string
	HeartbeatInterval time.Duration
}

type clientHello struct {
	Type            string `json:"type"`
	Protocol        string `json:"protocol"`
	ClientKind      string `json:"clientKind"`
	ClientPubKey    string `json:"clientPubKey"`
	ClientEphemeral string `json:"clientEphemeral"`
	ClientNonce     string `json:"clientNonce"`
	ClientName      string `json:"clientName"`
}

type serverHello struct {
	Type            string `json:"type"`
	Code            string `json:"code,omitempty"`
	Message         string `json:"message,omitempty"`
	DeviceID        string `json:"deviceId"`
	DeviceName      string `json:"deviceName"`
	HostPubKey      string `json:"hostPubKey"`
	ServerEphemeral string `json:"serverEphemeral"`
	ServerNonce     string `json:"serverNonce"`
	ServerSig       string `json:"serverSig"`
}

type wireMsg struct {
	Kind         string            `json:"kind"`
	ID           string            `json:"id,omitempty"`
	Method       string            `json:"method,omitempty"`
	Args         []json.RawMessage `json:"args,omitempty"`
	Result       json.RawMessage   `json:"result,omitempty"`
	Error        string            `json:"error,omitempty"`
	Token        string            `json:"token,omitempty"`
	OK           bool              `json:"ok,omitempty"`
	CredentialID string            `json:"credentialId,omitempty"`
}

type frameCipher struct {
	sendMu   sync.Mutex
	sendAEAD cipher.AEAD
	sendIV   [12]byte
	sendSeq  uint64

	recvMu   sync.Mutex
	recvAEAD cipher.AEAD
	recvIV   [12]byte
	recvSeq  uint64
}

func newClientFrameCipher(sendKey, sendIV, recvKey, recvIV []byte) (*frameCipher, error) {
	sb, err := aes.NewCipher(sendKey)
	if err != nil {
		return nil, err
	}
	sa, err := cipher.NewGCM(sb)
	if err != nil {
		return nil, err
	}
	rb, err := aes.NewCipher(recvKey)
	if err != nil {
		return nil, err
	}
	ra, err := cipher.NewGCM(rb)
	if err != nil {
		return nil, err
	}
	c := &frameCipher{
		sendAEAD: sa,
		sendSeq:  1,
		recvAEAD: ra,
		recvSeq:  1,
	}
	copy(c.sendIV[:], sendIV)
	copy(c.recvIV[:], recvIV)
	return c, nil
}

func makeNonce(base [12]byte, seq uint64) [12]byte {
	var nonce [12]byte
	copy(nonce[:], base[:])
	var seqBuf [8]byte
	binary.BigEndian.PutUint64(seqBuf[:], seq)
	for i := 0; i < 8; i++ {
		nonce[4+i] ^= seqBuf[i]
	}
	return nonce
}

func (c *frameCipher) seal(plain []byte) []byte {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	seq := c.sendSeq
	c.sendSeq++
	nonce := makeNonce(c.sendIV, seq)
	var aad [8]byte
	binary.BigEndian.PutUint64(aad[:], seq)
	out := make([]byte, 8, 8+len(plain)+c.sendAEAD.Overhead())
	copy(out[:8], aad[:])
	return c.sendAEAD.Seal(out, nonce[:], plain, aad[:])
}

func (c *frameCipher) open(frame []byte) ([]byte, error) {
	c.recvMu.Lock()
	defer c.recvMu.Unlock()
	if len(frame) < 8+c.recvAEAD.Overhead() {
		return nil, errors.New("encrypted frame too short")
	}
	seq := binary.BigEndian.Uint64(frame[:8])
	if seq != c.recvSeq {
		return nil, fmt.Errorf("unexpected frame sequence: got %d, want %d", seq, c.recvSeq)
	}
	nonce := makeNonce(c.recvIV, seq)
	plain, err := c.recvAEAD.Open(nil, nonce[:], frame[8:], frame[:8])
	if err != nil {
		return nil, fmt.Errorf("decrypt frame failed: %w", err)
	}
	c.recvSeq++
	return plain, nil
}

func b64uEncode(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

func b64uDecode(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimSpace(s))
}

func agentTranscript(clientPub, clientEph, clientNonce, hostPub, serverEph, serverNonce []byte) []byte {
	h := sha256.New()
	h.Write([]byte(agentScope))
	h.Write(clientPub)
	h.Write(clientEph)
	h.Write(clientNonce)
	h.Write(hostPub)
	h.Write(serverEph)
	h.Write(serverNonce)
	return h.Sum(nil)
}

func verifyAgentServerSig(hostPub ed25519.PublicKey, transcript, sig []byte) bool {
	if len(hostPub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return false
	}
	msg := make([]byte, 0, len("agent-server:")+len(transcript))
	msg = append(msg, "agent-server:"...)
	msg = append(msg, transcript...)
	return ed25519.Verify(hostPub, msg, sig)
}

type pendingRPC struct {
	ch chan wireMsg
}

type liveConn struct {
	ws        *websocket.Conn
	cipher    *frameCipher
	outCh     chan []byte
	done      chan struct{}
	closeOnce sync.Once
	credID    string

	pendingMu sync.Mutex
	pending   map[string]*pendingRPC
}

func (lc *liveConn) close() {
	lc.closeOnce.Do(func() {
		close(lc.done)
		// Notify all pending RPC waiters FIRST so a blocked writer holding ws's
		// internal write mutex cannot stall waiters inside ws.Close().
		lc.pendingMu.Lock()
		for id, p := range lc.pending {
			select {
			case p.ch <- wireMsg{Kind: "rpc_res", ID: id, Error: "connection closed"}:
			default:
			}
			delete(lc.pending, id)
		}
		lc.pendingMu.Unlock()
		// Force any blocked read/write on ws to fail immediately before closing.
		_ = lc.ws.SetDeadline(time.Now())
		_ = lc.ws.Close()
	})
}

func (lc *liveConn) send(ctx context.Context, msg wireMsg) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	select {
	case <-lc.done:
		return errors.New("connection closed")
	case <-ctx.Done():
		return ctx.Err()
	case lc.outCh <- b:
		return nil
	}
}

// Client manages an E2EE connection to Vane's external AgentGateway with
// host public-key pinning, serverSig verification, 20s heartbeat, and
// transparent reconnect without cancelling remote tasks.
type Client struct {
	cfg     Config
	hostPub ed25519.PublicKey

	mu     sync.Mutex
	conn   *liveConn
	closed bool
	reqSeq atomic.Uint64
}

// New validates Config and constructs an AgentGateway client (connects lazily or via Connect).
func New(cfg Config) (*Client, error) {
	cfg.URL = strings.TrimSpace(cfg.URL)
	cfg.HostPubKey = strings.TrimSpace(cfg.HostPubKey)
	cfg.Token = strings.TrimSpace(cfg.Token)
	if cfg.URL == "" {
		return nil, errors.New("缺少连接地址（--url 或 VANE_URL）")
	}
	if !strings.HasPrefix(cfg.URL, "ws://") && !strings.HasPrefix(cfg.URL, "wss://") {
		return nil, fmt.Errorf("连接地址必须以 ws:// 或 wss:// 开头：%s", cfg.URL)
	}
	if cfg.HostPubKey == "" {
		return nil, errors.New("缺少目标主机公钥（--host-pub-key 或 VANE_HOST_PUB_KEY）")
	}
	pubRaw, err := b64uDecode(cfg.HostPubKey)
	if err != nil || len(pubRaw) != ed25519.PublicKeySize {
		return nil, errors.New("无效的 hostPubKey（应为 base64url 编码的 32 字节 Ed25519 公钥）")
	}
	if cfg.Token == "" {
		return nil, errors.New("缺少 Agent 凭证 Token")
	}
	if strings.TrimSpace(cfg.ClientName) == "" {
		cfg.ClientName = "vane-agent-client"
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = defaultHeartbeatInterval
	}
	return &Client{
		cfg:     cfg,
		hostPub: ed25519.PublicKey(pubRaw),
	}, nil
}

// Connect establishes (or returns the active) E2EE authenticated session.
func (c *Client) Connect(ctx context.Context) error {
	_, err := c.ensureConn(ctx)
	return err
}

// Close closes the underlying WebSocket connection without cancelling remote tasks.
func (c *Client) Close() error {
	c.mu.Lock()
	c.closed = true
	lc := c.conn
	c.conn = nil
	c.mu.Unlock()
	if lc != nil {
		lc.close()
	}
	return nil
}

func (c *Client) ensureConn(ctx context.Context) (*liveConn, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, errors.New("client closed")
	}
	if c.conn != nil {
		select {
		case <-c.conn.done:
			c.conn = nil
		default:
			lc := c.conn
			c.mu.Unlock()
			return lc, nil
		}
	}
	c.mu.Unlock()

	lc, err := c.dialAndHandshake(ctx)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		lc.close()
		return nil, errors.New("client closed")
	}
	if c.conn != nil {
		select {
		case <-c.conn.done:
			c.conn = lc
		default:
			existing := c.conn
			c.mu.Unlock()
			lc.close()
			return existing, nil
		}
	} else {
		c.conn = lc
	}
	c.mu.Unlock()
	return lc, nil
}

func (c *Client) dialAndHandshake(ctx context.Context) (*liveConn, error) {
	wsCfg, err := websocket.NewConfig(c.cfg.URL, "http://localhost")
	if err != nil {
		return nil, fmt.Errorf("解析连接地址失败：%w", err)
	}
	if tok := strings.TrimSpace(c.cfg.RelayToken); tok != "" {
		if wsCfg.Header == nil {
			wsCfg.Header = http.Header{}
		}
		wsCfg.Header.Set("Authorization", "Bearer "+tok)
	}
	dialCtx, cancelDial := context.WithTimeout(ctx, handshakeTimeout)
	defer cancelDial()
	ws, err := wsCfg.DialContext(dialCtx)
	if err != nil {
		return nil, fmt.Errorf("连接 Vane 失败：%w", err)
	}
	ws.MaxPayloadBytes = 32 << 20
	success := false
	defer func() {
		if !success {
			_ = ws.Close()
		}
	}()

	deadline := time.Now().Add(handshakeTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = ws.SetDeadline(deadline)
	// Abort server_hello / agent_auth reads immediately if ctx is cancelled (e.g. Ctrl+C).
	stopHandshakeCancel := context.AfterFunc(ctx, func() {
		_ = ws.SetDeadline(time.Now())
	})
	defer stopHandshakeCancel()

	clientPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	clientEph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	clientNonce := make([]byte, 16)
	if _, err := rand.Read(clientNonce); err != nil {
		return nil, err
	}

	helloBytes, err := json.Marshal(clientHello{
		Type:            "client_hello",
		Protocol:        protocolVersion,
		ClientKind:      "agent",
		ClientPubKey:    b64uEncode(clientPub),
		ClientEphemeral: b64uEncode(clientEph.PublicKey().Bytes()),
		ClientNonce:     b64uEncode(clientNonce),
		ClientName:      c.cfg.ClientName,
	})
	if err != nil {
		return nil, err
	}
	if err := websocket.Message.Send(ws, string(helloBytes)); err != nil {
		return nil, fmt.Errorf("发送 client_hello 失败：%w", err)
	}

	var serverRaw string
	if err := websocket.Message.Receive(ws, &serverRaw); err != nil {
		return nil, fmt.Errorf("接收 server_hello 失败：%w", err)
	}
	var sh serverHello
	if err := json.Unmarshal([]byte(serverRaw), &sh); err != nil {
		return nil, fmt.Errorf("解析 server_hello 失败：%w", err)
	}
	if sh.Type == "error" {
		return nil, fmt.Errorf("主机拒绝握手（%s）：%s", sh.Code, sh.Message)
	}
	if sh.Type != "server_hello" {
		return nil, fmt.Errorf("意外的握手消息类型：%s", sh.Type)
	}

	// Verify pinned hostPubKey and agent-server transcript signature BEFORE sending token.
	gotHostPub, err := b64uDecode(sh.HostPubKey)
	if err != nil || !bytes.Equal(gotHostPub, c.hostPub) {
		return nil, errors.New("主机公钥不匹配（hostPubKey 校验失败），已中止并拒绝发送 Token")
	}
	serverEphRaw, err := b64uDecode(sh.ServerEphemeral)
	if err != nil || len(serverEphRaw) != 32 {
		return nil, errors.New("无效的 serverEphemeral")
	}
	serverNonce, err := b64uDecode(sh.ServerNonce)
	if err != nil || len(serverNonce) != 16 {
		return nil, errors.New("无效的 serverNonce")
	}
	serverSig, err := b64uDecode(sh.ServerSig)
	if err != nil {
		return nil, errors.New("无效的 serverSig")
	}

	transcript := agentTranscript(clientPub, clientEph.PublicKey().Bytes(), clientNonce, c.hostPub, serverEphRaw, serverNonce)
	if !verifyAgentServerSig(c.hostPub, transcript, serverSig) {
		return nil, errors.New("主机握手签名（serverSig）校验失败，已中止并拒绝发送 Token")
	}

	peerEph, err := ecdh.X25519().NewPublicKey(serverEphRaw)
	if err != nil {
		return nil, err
	}
	shared, err := clientEph.ECDH(peerEph)
	if err != nil {
		return nil, err
	}
	c2sKey, err := hkdf.Key(sha256.New, shared, transcript, agentScope+"/c2s", 32)
	if err != nil {
		return nil, err
	}
	s2cKey, err := hkdf.Key(sha256.New, shared, transcript, agentScope+"/s2c", 32)
	if err != nil {
		return nil, err
	}
	c2sIV, err := hkdf.Key(sha256.New, shared, transcript, agentScope+"/c2s-iv", 12)
	if err != nil {
		return nil, err
	}
	s2cIV, err := hkdf.Key(sha256.New, shared, transcript, agentScope+"/s2c-iv", 12)
	if err != nil {
		return nil, err
	}

	fc, err := newClientFrameCipher(c2sKey, c2sIV, s2cKey, s2cIV)
	if err != nil {
		return nil, err
	}

	// Host identity verified: now send token strictly inside E2EE frame.
	authBytes, err := json.Marshal(wireMsg{Kind: "agent_auth", Token: c.cfg.Token})
	if err != nil {
		return nil, err
	}
	if err := websocket.Message.Send(ws, fc.seal(authBytes)); err != nil {
		return nil, fmt.Errorf("发送加密 agent_auth 失败：%w", err)
	}

	var authResFrame []byte
	if err := websocket.Message.Receive(ws, &authResFrame); err != nil {
		return nil, fmt.Errorf("接收认证响应失败：%w", err)
	}
	plainRes, err := fc.open(authResFrame)
	if err != nil {
		return nil, fmt.Errorf("解密认证响应失败：%w", err)
	}
	var authRes wireMsg
	if err := json.Unmarshal(plainRes, &authRes); err != nil {
		return nil, fmt.Errorf("解析认证响应失败：%w", err)
	}
	if authRes.Kind != "agent_auth_res" || !authRes.OK {
		msg := authRes.Error
		if msg == "" {
			msg = "Agent 凭证认证失败"
		}
		return nil, errors.New(msg)
	}

	_ = ws.SetDeadline(time.Time{})
	success = true

	lc := &liveConn{
		ws:      ws,
		cipher:  fc,
		outCh:   make(chan []byte, 64),
		done:    make(chan struct{}),
		credID:  authRes.CredentialID,
		pending: map[string]*pendingRPC{},
	}

	// Single writer goroutine preserves strict monotonic AES-GCM seq order.
	// Enforce a bounded write deadline per frame so a stalled/silent peer cannot
	// block the writer mutex indefinitely when sending large prompts.
	writeTimeout := 3 * c.cfg.HeartbeatInterval
	if writeTimeout < 150*time.Millisecond {
		writeTimeout = 150 * time.Millisecond
	}
	go func() {
		defer lc.close()
		for {
			select {
			case <-lc.done:
				return
			case plain := <-lc.outCh:
				_ = lc.ws.SetWriteDeadline(time.Now().Add(writeTimeout))
				if err := websocket.Message.Send(lc.ws, lc.cipher.seal(plain)); err != nil {
					return
				}
			}
		}
	}()

	// Reader goroutine dispatches rpc_res & pong frames and enforces a rolling
	// read deadline (3 heartbeat intervals) so silent network drops (half-open
	// NAT/sleep) close the dead socket and trigger transparent reconnect.
	readTimeout := 3 * c.cfg.HeartbeatInterval
	if readTimeout < 150*time.Millisecond {
		readTimeout = 150 * time.Millisecond
	}
	go func() {
		defer lc.close()
		for {
			_ = lc.ws.SetReadDeadline(time.Now().Add(readTimeout))
			var frame []byte
			if err := websocket.Message.Receive(lc.ws, &frame); err != nil {
				return
			}
			plain, err := lc.cipher.open(frame)
			if err != nil {
				return
			}
			var msg wireMsg
			if err := json.Unmarshal(plain, &msg); err != nil {
				continue
			}
			if msg.Kind == "rpc_res" || msg.Kind == "pong" {
				lc.pendingMu.Lock()
				p := lc.pending[msg.ID]
				if p != nil {
					delete(lc.pending, msg.ID)
				}
				lc.pendingMu.Unlock()
				if p != nil {
					select {
					case p.ch <- msg:
					default:
					}
				}
			}
		}
	}()

	// 20s heartbeat goroutine keeps connection alive through NAT/proxies/relays.
	go func() {
		tick := time.NewTicker(c.cfg.HeartbeatInterval)
		defer tick.Stop()
		for {
			select {
			case <-lc.done:
				return
			case <-tick.C:
				pingID := fmt.Sprintf("ping-%d", c.reqSeq.Add(1))
				if err := lc.send(context.Background(), wireMsg{Kind: "ping", ID: pingID}); err != nil {
					lc.close()
					return
				}
			}
		}
	}()

	return lc, nil
}

func (c *Client) call(ctx context.Context, method string, args ...any) (json.RawMessage, error) {
	rawArgs := make([]json.RawMessage, 0, len(args))
	for _, a := range args {
		b, err := json.Marshal(a)
		if err != nil {
			return nil, err
		}
		rawArgs = append(rawArgs, b)
	}

	// Retry once on dropped connection (reconnect does not cancel remote tasks;
	// all AgentGateway methods are safe to retry because Submit uses idempotencyKey).
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		lc, err := c.ensureConn(ctx)
		if err != nil {
			return nil, err
		}
		id := fmt.Sprintf("req-%d", c.reqSeq.Add(1))
		p := &pendingRPC{ch: make(chan wireMsg, 1)}
		lc.pendingMu.Lock()
		select {
		case <-lc.done:
			lc.pendingMu.Unlock()
			lastErr = errors.New("connection closed")
			continue
		default:
			lc.pending[id] = p
		}
		lc.pendingMu.Unlock()

		if err := lc.send(ctx, wireMsg{Kind: "rpc_req", ID: id, Method: method, Args: rawArgs}); err != nil {
			lc.pendingMu.Lock()
			delete(lc.pending, id)
			lc.pendingMu.Unlock()
			// If the caller cancelled ctx, return immediately WITHOUT tearing down
			// the shared connection for sibling concurrent requests.
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lc.close()
			lastErr = err
			continue
		}

		select {
		case res := <-p.ch:
			if res.Error != "" {
				if res.Error == "connection closed" && attempt == 0 {
					lastErr = errors.New(res.Error)
					continue
				}
				return nil, errors.New(res.Error)
			}
			return res.Result, nil
		case <-ctx.Done():
			lc.pendingMu.Lock()
			delete(lc.pending, id)
			lc.pendingMu.Unlock()
			return nil, ctx.Err()
		}
	}
	return nil, lastErr
}

// Submit submits a new external Agent task (or returns the deduplicated snapshot).
func (c *Client) Submit(ctx context.Context, req host.SubmitTaskRequest) (host.TaskSnapshot, error) {
	if strings.TrimSpace(req.IdempotencyKey) == "" {
		b := make([]byte, 12)
		_, _ = rand.Read(b)
		req.IdempotencyKey = "idem_" + hex.EncodeToString(b)
	}
	raw, err := c.call(ctx, "Submit", req)
	if err != nil {
		return host.TaskSnapshot{}, err
	}
	var snap host.TaskSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return host.TaskSnapshot{}, err
	}
	return snap, nil
}

// Get fetches the latest snapshot of one task.
func (c *Client) Get(ctx context.Context, taskID string) (host.TaskSnapshot, error) {
	raw, err := c.call(ctx, "Get", taskID)
	if err != nil {
		return host.TaskSnapshot{}, err
	}
	var snap host.TaskSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return host.TaskSnapshot{}, err
	}
	return snap, nil
}

// Wait long-polls for a task state/revision change up to timeoutSec (default 30s, max 60s).
func (c *Client) Wait(ctx context.Context, taskID string, afterRevision uint64, timeoutSec int) (host.TaskSnapshot, error) {
	raw, err := c.call(ctx, "Wait", taskID, afterRevision, timeoutSec)
	if err != nil {
		return host.TaskSnapshot{}, err
	}
	var snap host.TaskSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return host.TaskSnapshot{}, err
	}
	return snap, nil
}

// Cancel atomically cancels a task on the remote Vane host.
func (c *Client) Cancel(ctx context.Context, taskID string) (host.TaskSnapshot, error) {
	raw, err := c.call(ctx, "Cancel", taskID)
	if err != nil {
		return host.TaskSnapshot{}, err
	}
	var snap host.TaskSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return host.TaskSnapshot{}, err
	}
	return snap, nil
}

// List returns recent tasks owned by the authenticated credential.
func (c *Client) List(ctx context.Context, req host.ListTasksRequest) ([]host.TaskSnapshot, error) {
	raw, err := c.call(ctx, "List", req)
	if err != nil {
		return nil, err
	}
	var snaps []host.TaskSnapshot
	if err := json.Unmarshal(raw, &snaps); err != nil {
		return nil, err
	}
	return snaps, nil
}

// RespondPermission answers a pending ACP permission request for a passthrough task.
func (c *Client) RespondPermission(ctx context.Context, taskID, requestID, optionID string) (host.RespondPermissionResult, error) {
	raw, err := c.call(ctx, "RespondPermission", taskID, requestID, optionID)
	if err != nil {
		return host.RespondPermissionResult{}, err
	}
	var res host.RespondPermissionResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return host.RespondPermissionResult{}, err
	}
	return res, nil
}
