package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// AgentCaller identifies an authenticated external Agent connection.
// CredentialID is populated strictly from the verified E2EE agentSession
// context and never trusted from request payloads.
type AgentCaller struct {
	CredentialID string
	SessionID    string
}

// AgentGateway is the dedicated RPC boundary for authenticated external Agents.
// It is intentionally completely separate from host.API (never registered in
// serve.go's methodTable and never reachable from human handleRemoteRPC).
// Conversely, agent sessions can ONLY invoke methods in AgentGateway's explicit
// whitelist.
type AgentGateway struct {
	h *Host
}

func newAgentGateway(h *Host) *AgentGateway {
	return &AgentGateway{h: h}
}

// AllowedMethod reports whether method is in the AgentGateway RPC whitelist.
func (g *AgentGateway) AllowedMethod(method string) bool {
	switch method {
	case "Submit", "Get", "Wait", "Cancel", "List", "RespondPermission":
		return true
	default:
		return false
	}
}

// Dispatch enforces the bidirectional access gate (requiring an authenticated,
// non-revoked, non-expired agent caller and desktop mode) and dispatches only
// whitelisted AgentGateway methods.
func (g *AgentGateway) Dispatch(ctx context.Context, caller AgentCaller, method string, args []json.RawMessage) (any, error) {
	if g == nil || g.h == nil || g.h.agentAccess == nil {
		return nil, errors.New("Agent 网关未初始化")
	}
	if strings.TrimSpace(caller.CredentialID) == "" {
		return nil, errors.New("未认证的 Agent 调用，已拒绝访问 AgentGateway")
	}
	if !g.h.agentAccess.IsCredentialActive(caller.CredentialID) {
		return nil, errors.New("Agent 凭证已失效、过期或外部接入已关闭")
	}
	if !g.AllowedMethod(method) {
		return nil, fmt.Errorf("Agent 网关不支持的方法：%s", method)
	}
	// PR 2 implements the full TaskStore and execution handlers behind these
	// whitelisted methods.
	return nil, fmt.Errorf("AgentGateway.%s 将在 PR 2（任务执行与权限透传）中启用", method)
}
