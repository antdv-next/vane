package host

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"strings"
	"time"

	"golang.org/x/net/websocket"
)

func (rm *RemoteManager) isAgentAuthThrottled() bool {
	now := time.Now()
	cutoff := now.Add(-agentAuthFailWindow)
	rm.mu.Lock()
	defer rm.mu.Unlock()
	kept := rm.agentAuthFailTimes[:0]
	for _, ts := range rm.agentAuthFailTimes {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	rm.agentAuthFailTimes = kept
	return len(rm.agentAuthFailTimes) >= agentAuthMaxFailures
}

func (rm *RemoteManager) recordAgentAuthFailure() {
	now := time.Now()
	cutoff := now.Add(-agentAuthFailWindow)
	rm.mu.Lock()
	defer rm.mu.Unlock()
	kept := rm.agentAuthFailTimes[:0]
	for _, ts := range rm.agentAuthFailTimes {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	rm.agentAuthFailTimes = append(kept, now)
}

func (rm *RemoteManager) acquireUnauthAgentSlot() bool {
	limit := rm.maxUnauthAgentConns
	if limit <= 0 {
		limit = defaultAgentMaxUnauthConns
	}
	for {
		cur := rm.unauthAgentConns.Load()
		if cur >= limit {
			return false
		}
		if rm.unauthAgentConns.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

// handleAgentConn runs the isolated E2EE handshake & RPC loop for external
// Agent connections (clientKind == "agent").
//
// Security invariants enforced here:
//   - Only available in desktop mode with AgentAccess.Enabled == true (serve mode
//     unconditionally rejects even if agent_access.json has Enabled: true).
//   - Never inspects authorizedClients, never triggers pairing popups, and never
//     joins rm.sessions (so rm.Push never delivers events to agent connections).
//   - Uses domain-separated transcript ("x-chat-remote/v1/agent"), signature role
//     ("agent-server"), and HKDF scope so human and agent handshakes cannot be
//     cross-replayed.
//   - Accepts exactly ONE encrypted agent_auth frame within 10s; any failure
//     closes the socket immediately.
//   - Authenticated agent sessions ONLY dispatch rpc_req to AgentGateway's
//     explicit whitelist and reject blob_req / all host.API methods.
func (rm *RemoteManager) handleAgentConn(
	ws *websocket.Conn,
	clientPubRaw, clientEphRaw, clientNonce []byte,
) {
	if rm.h == nil || rm.h.agentAccess == nil || !rm.h.agentAccess.IsEnabled() {
		_ = sendWSJSON(ws, remoteHandshakeNotice{
			Type:    "error",
			Code:    "agent_disabled",
			Message: "外部 Agent 接入未开启（仅本地桌面端支持开启）",
		})
		return
	}
	if !rm.acquireUnauthAgentSlot() {
		_ = sendWSJSON(ws, remoteHandshakeNotice{
			Type:    "error",
			Code:    "too_many_unauth",
			Message: "未认证 Agent 连接数已达上限，请稍后再试",
		})
		return
	}
	unauthHeld := true
	releaseUnauth := func() {
		if unauthHeld {
			unauthHeld = false
			rm.unauthAgentConns.Add(-1)
		}
	}
	defer releaseUnauth()

	if rm.isAgentAuthThrottled() {
		_ = sendWSJSON(ws, remoteHandshakeNotice{
			Type:    "error",
			Code:    "auth_throttled",
			Message: "Agent 凭证校验失败过于频繁，请稍后再试",
		})
		return
	}

	// Generate ephemeral X25519 key + nonce and send domain-separated signed server_hello.
	serverEph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		_ = sendWSJSON(ws, remoteHandshakeNotice{Type: "error", Code: "internal", Message: "密钥协商初始化失败"})
		return
	}
	serverNonce, err := randomBytes(16)
	if err != nil {
		return
	}
	serverEphRaw := serverEph.PublicKey().Bytes()
	transcript, err := remoteAgentTranscript(clientPubRaw, clientEphRaw, clientNonce, rm.hostPub, serverEphRaw, serverNonce)
	if err != nil {
		return
	}
	serverSig := remoteSignTranscript(rm.hostPriv, "agent-server", transcript)
	if err := sendWSJSON(ws, remoteServerHello{
		Type:            "server_hello",
		DeviceID:        rm.deviceID,
		DeviceName:      rm.deviceName(),
		HostPubKey:      rm.hostPubB64,
		ServerEphemeral: b64uEncode(serverEphRaw),
		ServerNonce:     b64uEncode(serverNonce),
		ServerSig:       b64uEncode(serverSig),
	}); err != nil {
		return
	}

	keys, err := deriveRemoteAgentSessionKeys(serverEph, clientEphRaw, transcript)
	if err != nil {
		_ = sendWSJSON(ws, remoteHandshakeNotice{Type: "error", Code: "kdf_failed", Message: "会话密钥派生失败"})
		return
	}
	cipher, err := newHostE2EECipher(keys)
	if err != nil {
		return
	}

	// Single-shot encrypted agent_auth frame within 10s.
	_ = ws.SetReadDeadline(time.Now().Add(agentAuthTimeout))
	var authFrame []byte
	if err := websocket.Message.Receive(ws, &authFrame); err != nil {
		return
	}
	plainAuth, err := cipher.Open(authFrame)
	if err != nil {
		rm.recordAgentAuthFailure()
		return
	}
	var authMsg remoteWireMsg
	if err := json.Unmarshal(plainAuth, &authMsg); err != nil || authMsg.Kind != "agent_auth" {
		rm.recordAgentAuthFailure()
		if b, merr := json.Marshal(remoteWireMsg{Kind: "agent_auth_res", OK: false, Error: "缺少 agent_auth 认证帧"}); merr == nil {
			_ = websocket.Message.Send(ws, cipher.Seal(b))
		}
		return
	}

	credID, ok := rm.h.agentAccess.VerifyToken(authMsg.Token)
	if !ok {
		rm.recordAgentAuthFailure()
		if b, merr := json.Marshal(remoteWireMsg{Kind: "agent_auth_res", OK: false, Error: "凭证无效、已过期或已吊销"}); merr == nil {
			_ = websocket.Message.Send(ws, cipher.Seal(b))
		}
		return
	}

	// Authenticated: release unauth slot and register ONLY in rm.agentSessions.
	releaseUnauth()
	_ = ws.SetReadDeadline(time.Time{})

	sessCtx, sessCancel := context.WithCancel(context.Background())
	sess := &remoteSession{
		id:           newID(),
		credentialID: credID,
		isAgent:      true,
		ws:           ws,
		cipher:       cipher,
		outCh:        make(chan []byte, 256),
		done:         make(chan struct{}),
		cancelFunc:   sessCancel,
	}

	rm.mu.Lock()
	if rm.closed || !rm.enabled || !rm.h.agentAccess.IsCredentialActive(credID) {
		rm.mu.Unlock()
		sessCancel()
		return
	}
	rm.agentSessions[sess.id] = sess
	rm.mu.Unlock()

	defer func() {
		sess.close()
		rm.mu.Lock()
		delete(rm.agentSessions, sess.id)
		rm.mu.Unlock()
	}()

	// Writer goroutine guarantees strict monotonic seq ordering.
	go func() {
		defer sess.close()
		for {
			select {
			case <-sess.done:
				return
			case plain := <-sess.outCh:
				frame := sess.cipher.Seal(plain)
				if err := websocket.Message.Send(ws, frame); err != nil {
					return
				}
			}
		}
	}()

	// Confirm authentication to client over E2EE channel.
	if b, merr := json.Marshal(remoteWireMsg{Kind: "agent_auth_res", OK: true, CredentialID: credID}); merr == nil {
		if !sess.enqueue(sessCtx, b, false) {
			return
		}
	}

	// Reader loop: strictly isolated to ping + AgentGateway rpc_req only.
	for {
		if timeout := remoteSessionReadTimeout; timeout > 0 {
			_ = ws.SetReadDeadline(time.Now().Add(timeout))
		}
		var frame []byte
		if err := websocket.Message.Receive(ws, &frame); err != nil {
			return
		}
		if !rm.h.agentAccess.IsCredentialActive(credID) {
			return
		}
		plain, err := sess.cipher.Open(frame)
		if err != nil {
			return
		}
		var msg remoteWireMsg
		if err := json.Unmarshal(plain, &msg); err != nil {
			continue
		}
		switch msg.Kind {
		case "ping":
			if b, err := json.Marshal(remoteWireMsg{Kind: "pong", ID: msg.ID}); err == nil {
				sess.enqueue(sessCtx, b, false)
			}
		case "rpc_req":
			go rm.handleAgentRPC(sessCtx, sess, msg)
		case "blob_req":
			if b, err := json.Marshal(remoteWireMsg{
				Kind:  "blob_err",
				ID:    msg.ID,
				Error: "Agent 会话禁止访问工作区文件流",
			}); err == nil {
				sess.enqueue(sessCtx, b, false)
			}
		default:
			if msg.ID != "" {
				if b, err := json.Marshal(remoteWireMsg{
					Kind:  "rpc_res",
					ID:    msg.ID,
					Error: "Agent 会话不支持的消息类型：" + strings.TrimSpace(msg.Kind),
				}); err == nil {
					sess.enqueue(sessCtx, b, false)
				}
			}
		}
	}
}

func (rm *RemoteManager) handleAgentRPC(ctx context.Context, sess *remoteSession, msg remoteWireMsg) {
	if !sess.isAgent || strings.TrimSpace(sess.credentialID) == "" {
		b, _ := json.Marshal(remoteWireMsg{Kind: "rpc_res", ID: msg.ID, Error: "未认证的 Agent 会话"})
		sess.enqueue(ctx, b, false)
		return
	}
	if rm.h == nil || rm.h.agentAccess == nil || !rm.h.agentAccess.IsCredentialActive(sess.credentialID) {
		b, _ := json.Marshal(remoteWireMsg{Kind: "rpc_res", ID: msg.ID, Error: "Agent 凭证已失效或外部接入已关闭"})
		sess.enqueue(ctx, b, false)
		sess.close()
		return
	}
	out, err := rm.h.agentGateway.Dispatch(ctx, AgentCaller{
		CredentialID: sess.credentialID,
		SessionID:    sess.id,
	}, msg.Method, msg.Args)
	res := remoteWireMsg{Kind: "rpc_res", ID: msg.ID}
	if err != nil {
		res.Error = err.Error()
	} else {
		res.Result = out
	}
	b, merr := json.Marshal(res)
	if merr != nil {
		b, _ = json.Marshal(remoteWireMsg{Kind: "rpc_res", ID: msg.ID, Error: merr.Error()})
	}
	sess.enqueue(ctx, b, false)
}
