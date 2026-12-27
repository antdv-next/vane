package agentclient

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/antdv-next/x-chat/internal/host"
)

const mcpProtocolVersion = "2024-11-05"

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// MCPServer serves Vane's 6 external AgentGateway tools over stdio JSON-RPC 2.0.
type MCPServer struct {
	client  *Client
	version string
	writeMu sync.Mutex
}

// NewMCPServer wraps an authenticated AgentGateway Client as a stdio MCP server.
func NewMCPServer(client *Client, version string) *MCPServer {
	if strings.TrimSpace(version) == "" {
		version = "0.1.5"
	}
	return &MCPServer{client: client, version: version}
}

// ServeStdio reads newline-delimited JSON-RPC 2.0 MCP requests from r and writes
// responses to w until EOF or ctx cancellation.
func (s *MCPServer) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req jsonRPCRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = s.writeResponse(w, jsonRPCResponse{
				JSONRPC: "2.0",
				Error:   &jsonRPCError{Code: -32700, Message: "parse error"},
			})
			continue
		}
		// JSON-RPC notifications (no id) require no response.
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}
		resp := s.handleRequest(ctx, req)
		if err := s.writeResponse(w, resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func (s *MCPServer) writeResponse(w io.Writer, resp jsonRPCResponse) error {
	b, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = w.Write(append(b, '\n'))
	return err
}

func (s *MCPServer) handleRequest(ctx context.Context, req jsonRPCRequest) jsonRPCResponse {
	switch req.Method {
	case "initialize":
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": mcpProtocolVersion,
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    "vane-agent-gateway",
					"version": s.version,
				},
			},
		}
	case "ping":
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		}
	case "tools/list":
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": mcpToolDefinitions(),
			},
		}
	case "tools/call":
		return s.handleToolCall(ctx, req)
	default:
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func (s *MCPServer) handleToolCall(ctx context.Context, req jsonRPCRequest) jsonRPCResponse {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: -32602, Message: "invalid tools/call params"},
		}
	}

	var (
		out any
		err error
	)
	switch params.Name {
	case "submit_task":
		var arg host.SubmitTaskRequest
		if uerr := json.Unmarshal(params.Arguments, &arg); uerr != nil {
			err = fmt.Errorf("invalid submit_task arguments: %w", uerr)
		} else {
			out, err = s.client.Submit(ctx, arg)
		}

	case "get_task":
		var arg struct {
			TaskID string `json:"taskId"`
		}
		if uerr := json.Unmarshal(params.Arguments, &arg); uerr != nil {
			err = fmt.Errorf("invalid get_task arguments: %w", uerr)
		} else {
			out, err = s.client.Get(ctx, arg.TaskID)
		}

	case "wait_task":
		var arg struct {
			TaskID        string `json:"taskId"`
			AfterRevision uint64 `json:"afterRevision"`
			TimeoutSec    int    `json:"timeoutSec"`
		}
		if uerr := json.Unmarshal(params.Arguments, &arg); uerr != nil {
			err = fmt.Errorf("invalid wait_task arguments: %w", uerr)
		} else {
			out, err = s.client.Wait(ctx, arg.TaskID, arg.AfterRevision, arg.TimeoutSec)
		}

	case "cancel_task":
		var arg struct {
			TaskID string `json:"taskId"`
		}
		if uerr := json.Unmarshal(params.Arguments, &arg); uerr != nil {
			err = fmt.Errorf("invalid cancel_task arguments: %w", uerr)
		} else {
			out, err = s.client.Cancel(ctx, arg.TaskID)
		}

	case "respond_permission":
		var arg struct {
			TaskID    string `json:"taskId"`
			RequestID string `json:"requestId"`
			OptionID  string `json:"optionId"`
		}
		if uerr := json.Unmarshal(params.Arguments, &arg); uerr != nil {
			err = fmt.Errorf("invalid respond_permission arguments: %w", uerr)
		} else {
			out, err = s.client.RespondPermission(ctx, arg.TaskID, arg.RequestID, arg.OptionID)
		}

	case "list_tasks":
		var arg host.ListTasksRequest
		if len(params.Arguments) > 0 && string(params.Arguments) != "null" {
			if uerr := json.Unmarshal(params.Arguments, &arg); uerr != nil {
				err = fmt.Errorf("invalid list_tasks arguments: %w", uerr)
			}
		}
		if err == nil {
			out, err = s.client.List(ctx, arg)
		}

	default:
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: -32602, Message: "unknown tool: " + params.Name},
		}
	}

	if err != nil {
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"isError": true,
				"content": []map[string]any{
					{"type": "text", "text": err.Error()},
				},
			},
		}
	}

	textBytes, _ := json.MarshalIndent(out, "", "  ")
	return jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result: map[string]any{
			"isError": false,
			"content": []map[string]any{
				{"type": "text", "text": string(textBytes)},
			},
			"structuredContent": out,
		},
	}
}

func mcpToolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name":        "submit_task",
			"description": "Submit a scoped coding task to the remote Vane machine. Requires an idempotencyKey and a directory allowed by host AllowRoots.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"idempotencyKey": map[string]any{"type": "string", "description": "Unique deduplication key for this task submission."},
					"agentId":        map[string]any{"type": "string", "description": "Local ACP agent ID permitted on the target Vane host (e.g. claude-code, codex)."},
					"cwd":            map[string]any{"type": "string", "description": "Target directory on the Vane host inside AllowRoots."},
					"prompt":         map[string]any{"type": "string", "description": "Task instructions for the agent."},
					"sourceTaskId":   map[string]any{"type": "string", "description": "Optional terminal taskId from the same credential to continue from with summary context."},
					"worktree":       map[string]any{"type": "boolean", "description": "Create an isolated git worktree for this task (default false)."},
				},
				"required": []string{"idempotencyKey", "agentId", "prompt"},
			},
		},
		{
			"name":        "get_task",
			"description": "Fetch the latest TaskSnapshot (state, pendingRequests, finalText, changedFiles, revision) for one task.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"taskId": map[string]any{"type": "string"},
				},
				"required": []string{"taskId"},
			},
		},
		{
			"name":        "wait_task",
			"description": "Long-poll a task until its revision advances, it enters waiting_permission, reaches a terminal state, or timeoutSec (default 30s, max 60s) elapses.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"taskId":        map[string]any{"type": "string"},
					"afterRevision": map[string]any{"type": "integer", "minimum": 0},
					"timeoutSec":    map[string]any{"type": "integer", "minimum": 1, "maximum": 60},
				},
				"required": []string{"taskId"},
			},
		},
		{
			"name":        "cancel_task",
			"description": "Atomically cancel a running or waiting task on the Vane host.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"taskId": map[string]any{"type": "string"},
				},
				"required": []string{"taskId"},
			},
		},
		{
			"name":        "respond_permission",
			"description": "Approve or reject a pending ACP permission request for a passthrough task. Only allow_once and reject_once options are accepted; truncated requests allow reject_once only.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"taskId":    map[string]any{"type": "string"},
					"requestId": map[string]any{"type": "string"},
					"optionId":  map[string]any{"type": "string"},
				},
				"required": []string{"taskId", "requestId", "optionId"},
			},
		},
		{
			"name":        "list_tasks",
			"description": "List recent tasks submitted under the authenticated credential.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"state": map[string]any{"type": "string", "description": "Optional state filter (queued | running | waiting_permission | succeeded | failed | cancelled)."},
					"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 200},
				},
			},
		},
	}
}
