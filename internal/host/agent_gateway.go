package host

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/websocket"
)

const (
	agentClientKind = "agent"
	// agentTranscriptDomain separates agent handshakes from paired-device ones:
	// a signature or key from one can never be used in the other.
	agentTranscriptDomain = "x-chat-remote/v1/agent"

	agentPreauthMaxBytes = 64 << 10
	agentMaxPayloadBytes = 4 << 20
	agentMaxInflightRPC  = 16
)

// Overridable in tests.
var (
	agentAuthTimeout      = 10 * time.Second
	agentAuthFailureDelay = time.Second
)

// agentTranscript binds the host identity, both ephemeral keys and both nonces.
// The agent has no key of its own; its token is sent inside the encrypted channel.
func agentTranscript(clientEph, clientNonce, hostPub, serverEph, serverNonce []byte) ([]byte, error) {
	if len(clientEph) != 32 || len(clientNonce) != 16 || len(hostPub) != 32 ||
		len(serverEph) != 32 || len(serverNonce) != 16 {
		return nil, errors.New("invalid handshake parameter lengths")
	}
	h := sha256.New()
	for _, b := range [][]byte{[]byte(agentTranscriptDomain), clientEph, clientNonce, hostPub, serverEph, serverNonce} {
		h.Write(b)
	}
	return h.Sum(nil), nil
}

// agentAuthMsg is the only message accepted before authentication.
type agentAuthMsg struct {
	Kind  string `json:"kind"` // agent_auth
	Token string `json:"token"`
}

// handleAgentConn serves a client that announced clientKind "agent". That field
// only selects this branch: nothing is granted until the token has been checked.
func (rm *RemoteManager) handleAgentConn(ws *websocket.Conn, hello remoteClientHello) {
	fail := func(code, msg string) {
		_ = sendWSJSON(ws, remoteHandshakeNotice{Type: "error", Code: code, Message: msg})
	}
	_ = ws.SetDeadline(time.Now().Add(agentAuthTimeout))
	aa := rm.h.agentAccess
	if !aa.accepting() {
		fail("agent_disabled", "Agent 接入未开启")
		return
	}
	// One global limit: behind a relay every connection has a different address.
	// It is separate from paired devices, so agents cannot lock the owner out.
	select {
	case aa.preauth <- struct{}{}:
	default:
		fail("busy", errAgentBusy.Error())
		return
	}
	preauthHeld := true
	releasePreauth := func() {
		if preauthHeld {
			preauthHeld = false
			<-aa.preauth
		}
	}
	defer releasePreauth()
	ws.MaxPayloadBytes = agentPreauthMaxBytes

	clientEphRaw, err := b64uDecode(hello.ClientEphemeral)
	if err != nil || len(clientEphRaw) != 32 {
		fail("bad_key", "无效的客户端临时密钥")
		return
	}
	clientNonce, err := b64uDecode(hello.ClientNonce)
	if err != nil || len(clientNonce) != 16 {
		fail("bad_nonce", "无效的握手随机数")
		return
	}
	serverEph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return
	}
	serverNonce, err := randomBytes(16)
	if err != nil {
		return
	}
	serverEphRaw := serverEph.PublicKey().Bytes()
	transcript, err := agentTranscript(clientEphRaw, clientNonce, rm.hostPub, serverEphRaw, serverNonce)
	if err != nil {
		return
	}
	keys, err := deriveRemoteSessionKeys(serverEph, clientEphRaw, transcript)
	if err != nil {
		fail("kdf_failed", "会话密钥派生失败")
		return
	}
	cipher, err := newHostE2EECipher(keys)
	if err != nil {
		return
	}
	if err := sendWSJSON(ws, remoteServerHello{
		Type:            "server_hello",
		DeviceID:        rm.deviceID,
		DeviceName:      rm.deviceName(),
		HostPubKey:      rm.hostPubB64,
		ServerEphemeral: b64uEncode(serverEphRaw),
		ServerNonce:     b64uEncode(serverNonce),
		ServerSig:       b64uEncode(remoteSignTranscript(rm.hostPriv, "server", transcript)),
	}); err != nil {
		return
	}

	// Exactly one attempt per connection.
	var frame []byte
	if err := websocket.Message.Receive(ws, &frame); err != nil {
		return
	}
	plain, err := cipher.Open(frame)
	if err != nil {
		return
	}
	sessCtx, sessCancel := context.WithCancel(context.Background())
	defer sessCancel()
	rs := &remoteSession{
		id:         newID(),
		ws:         ws,
		cipher:     cipher,
		outCh:      make(chan []byte, 64),
		done:       make(chan struct{}),
		cancelFunc: sessCancel,
	}
	var auth agentAuthMsg
	var sess *agentSession
	err = errAgentUnauthorized
	if json.Unmarshal(plain, &auth) == nil && auth.Kind == "agent_auth" {
		sess, err = aa.admit(auth.Token, rs)
	}
	if err != nil {
		// The slot stays taken meanwhile, which caps the global guessing rate
		// without letting a stranger lock out agents with a valid token.
		time.Sleep(agentAuthFailureDelay)
		if b, merr := json.Marshal(remoteWireMsg{Kind: "agent_auth_err", Error: err.Error()}); merr == nil {
			_ = websocket.Message.Send(ws, cipher.Seal(b))
		}
		return
	}
	defer aa.release(sess)
	releasePreauth()
	// Remote control may have been switched off after the check at the top; it
	// clears its flag before dropping agents, so one of the two sees the other.
	if !rm.IsEnabled() {
		return
	}
	_ = ws.SetDeadline(time.Time{})
	ws.MaxPayloadBytes = agentMaxPayloadBytes

	if b, err := json.Marshal(remoteWireMsg{Kind: "agent_auth_ok"}); err == nil {
		sess.enqueue(sessCtx, b, false)
	}
	go sess.writeLoop()

	gateway := &AgentGateway{h: rm.h}
	caller := agentCaller{credentialID: sess.credentialID}
	reply := func(msg remoteWireMsg) {
		b, err := json.Marshal(msg)
		if err != nil {
			b, _ = json.Marshal(remoteWireMsg{Kind: "rpc_res", ID: msg.ID, Error: err.Error()})
		}
		sess.enqueue(sessCtx, b, false)
	}
	inflight := make(chan struct{}, agentMaxInflightRPC)
	for {
		if timeout := remoteSessionReadTimeout; timeout > 0 {
			_ = ws.SetReadDeadline(time.Now().Add(timeout))
		}
		var frame []byte
		if err := websocket.Message.Receive(ws, &frame); err != nil {
			return
		}
		plain, err := sess.cipher.Open(frame)
		if err != nil {
			return
		}
		var msg remoteWireMsg
		if json.Unmarshal(plain, &msg) != nil {
			continue
		}
		switch msg.Kind {
		case "ping":
			reply(remoteWireMsg{Kind: "pong", ID: msg.ID})
		case "blob_req":
			reply(remoteWireMsg{Kind: "blob_err", ID: msg.ID, Error: "外部 Agent 不能读取文件"})
		case "rpc_req":
			select {
			case inflight <- struct{}{}:
			default:
				reply(remoteWireMsg{Kind: "rpc_res", ID: msg.ID, Error: "同时进行的请求过多"})
				continue
			}
			go func() {
				defer func() { <-inflight }()
				res := remoteWireMsg{Kind: "rpc_res", ID: msg.ID}
				if out, err := gateway.call(sessCtx, caller, msg.Method, msg.Args); err != nil {
					res.Error = err.Error()
				} else {
					res.Result = out
				}
				reply(res)
			}()
		}
	}
}

// ------------------------------------------------------------ gateway

// agentCaller identifies who is calling. It comes from the authenticated
// connection, never from the request.
type agentCaller struct{ credentialID string }

// AgentGateway is the whole surface an external agent can reach. It is not part
// of API, and an agent connection never reaches API's method table.
type AgentGateway struct{ h *Host }

// SubmitTaskRequest is one task from an external agent.
type SubmitTaskRequest struct {
	IdempotencyKey string `json:"idempotencyKey"`
	AgentID        string `json:"agentId"`
	Cwd            string `json:"cwd"`
	Prompt         string `json:"prompt"`
	SourceTaskID   string `json:"sourceTaskId,omitempty"`
	Worktree       bool   `json:"worktree,omitempty"`
}

var errAgentTasksUnavailable = errors.New("当前版本还不能执行外部任务")

// call is the only entry. The credential is checked on every call because it
// may have been revoked or have expired since the connection was accepted.
func (g *AgentGateway) call(_ context.Context, caller agentCaller, method string, args []json.RawMessage) (any, error) {
	if !g.h.agentAccess.credentialActive(caller.credentialID) {
		return nil, errAgentUnauthorized
	}
	switch method {
	case "Submit":
		var req SubmitTaskRequest
		if len(args) != 1 {
			return nil, errors.New("Submit 需要一个参数")
		}
		if err := json.Unmarshal(args[0], &req); err != nil {
			return nil, fmt.Errorf("argument 1: %w", err)
		}
		if _, err := g.validateSubmit(req); err != nil {
			return nil, err
		}
		// Running tasks is the next step of RFC 0003 (TaskStore).
		return nil, errAgentTasksUnavailable
	case "Get", "Wait", "Cancel", "List", "RespondPermission":
		return nil, errAgentTasksUnavailable
	}
	return nil, fmt.Errorf("no such method: %s", method)
}

// validateSubmit checks a request against the policy and returns its real
// working directory.
func (g *AgentGateway) validateSubmit(req SubmitTaskRequest) (string, error) {
	p := g.h.agentAccess.currentPolicy()
	if p.PermissionMode != agentPermissionPassthrough && p.PermissionMode != agentPermissionAuto {
		return "", fmt.Errorf("不支持的权限模式：%s", p.PermissionMode)
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" {
		return "", errors.New("缺少 idempotencyKey")
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return "", errors.New("任务内容不能为空")
	}
	if !slices.Contains(p.AllowedAgentIDs, req.AgentID) {
		return "", fmt.Errorf("不允许外部任务使用 agent：%s", req.AgentID)
	}
	// These agents never ask for permission, so there is nothing to pass through.
	if isPiAgentID(req.AgentID) && p.PermissionMode != agentPermissionAuto {
		return "", fmt.Errorf("%s 不支持权限请求，只能在自动批准模式下使用", req.AgentID)
	}
	return g.h.agentAccess.resolveTaskCwd(p, req.Cwd)
}
