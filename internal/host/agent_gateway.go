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
	if g == nil || g.h == nil || g.h.agentAccess == nil || g.h.taskStore == nil {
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

	switch method {
	case "Submit":
		var req SubmitTaskRequest
		if len(args) < 1 || json.Unmarshal(args[0], &req) != nil {
			return nil, errors.New("Submit 参数无效，需要 SubmitTaskRequest")
		}
		return g.h.taskStore.Submit(ctx, caller, req)

	case "Get":
		var taskID string
		if len(args) < 1 || json.Unmarshal(args[0], &taskID) != nil {
			return nil, errors.New("Get 参数无效，需要 taskId")
		}
		return g.h.taskStore.Get(caller, taskID)

	case "Wait":
		var taskID string
		var afterRev uint64
		var timeoutSec int
		if len(args) < 1 || json.Unmarshal(args[0], &taskID) != nil {
			return nil, errors.New("Wait 参数无效，需要 taskId")
		}
		if len(args) >= 2 && len(args[1]) > 0 {
			_ = json.Unmarshal(args[1], &afterRev)
		}
		if len(args) >= 3 && len(args[2]) > 0 {
			_ = json.Unmarshal(args[2], &timeoutSec)
		}
		return g.h.taskStore.Wait(ctx, caller, taskID, afterRev, timeoutSec)

	case "Cancel":
		var taskID string
		if len(args) < 1 || json.Unmarshal(args[0], &taskID) != nil {
			return nil, errors.New("Cancel 参数无效，需要 taskId")
		}
		return g.h.taskStore.Cancel(ctx, caller, taskID)

	case "List":
		var req ListTasksRequest
		if len(args) >= 1 && len(args[0]) > 0 {
			if err := json.Unmarshal(args[0], &req); err != nil {
				return nil, fmt.Errorf("List 参数无效：%w", err)
			}
		}
		return g.h.taskStore.List(caller, req)

	case "RespondPermission":
		var taskID, requestID, optionID string
		if len(args) < 3 ||
			json.Unmarshal(args[0], &taskID) != nil ||
			json.Unmarshal(args[1], &requestID) != nil ||
			json.Unmarshal(args[2], &optionID) != nil {
			return nil, errors.New("RespondPermission 参数无效，需要 (taskId, requestId, optionId)")
		}
		return g.h.taskStore.RespondPermission(ctx, caller, taskID, requestID, optionID)

	default:
		return nil, fmt.Errorf("Agent 网关不支持的方法：%s", method)
	}
}
