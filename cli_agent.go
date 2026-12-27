package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/antdv-next/x-chat/internal/agentclient"
	"github.com/antdv-next/x-chat/internal/host"
)

func runMCP(args []string) int {
	if err := agentclient.RejectPlaintextTokenFlag(args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	// Keep all defaults empty so -h / flag errors NEVER print secret env values.
	url := fs.String("url", "", "Vane 远程 WebSocket 地址（ws:// 或 wss://，未传则读取 VANE_URL）")
	hostPub := fs.String("host-pub-key", "", "目标主机 Ed25519 公钥 base64url（未传则读取 VANE_HOST_PUB_KEY）")
	tokenFile := fs.String("token-file", "", "0600 权限的 Token 文件路径（未传则读取 VANE_TOKEN）")
	relayTokenFile := fs.String("relay-token-file", "", "可选自建 Relay Bearer Token 文件路径（0600 权限，未传则读取 VANE_RELAY_TOKEN）")
	clientName := fs.String("name", "vane-mcp", "客户端标识名称")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "vane mcp 不接受额外位置参数：%s（请将 flag 放在命令最前）\n", strings.Join(fs.Args(), " "))
		return 2
	}

	resolvedURL := strings.TrimSpace(*url)
	if resolvedURL == "" {
		resolvedURL = strings.TrimSpace(os.Getenv(agentclient.EnvURL))
	}
	resolvedHostPub := strings.TrimSpace(*hostPub)
	if resolvedHostPub == "" {
		resolvedHostPub = strings.TrimSpace(os.Getenv(agentclient.EnvHostPubKey))
	}
	token, err := agentclient.LoadToken(*tokenFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	relayToken, err := agentclient.LoadRelayToken(*relayTokenFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	client, err := agentclient.New(agentclient.Config{
		URL:        resolvedURL,
		HostPubKey: resolvedHostPub,
		Token:      token,
		ClientName: *clientName,
		RelayToken: relayToken,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	defer client.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := agentclient.NewMCPServer(client, appVersion())
	if err := srv.ServeStdio(ctx, os.Stdin, os.Stdout); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(os.Stderr, "vane mcp 运行失败：%v\n", err)
		return 1
	}
	return 0
}

// runAgentCLI invokes the remote AgentGateway over E2EE WebSocket.
// Per RFC 0003 Section 2.2, this CLI NEVER provides local token creation or
// policy mutation commands (credentials can only be minted in the desktop GUI).
func runAgentCLI(args []string, stdout, stderr io.Writer) int {
	if err := agentclient.RejectPlaintextTokenFlag(args); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printAgentCLIUsage(stderr)
		return 0
	}
	sub := args[0]
	subArgs := args[1:]

	if sub == "token" || sub == "policy" || sub == "admin" {
		fmt.Fprintln(stderr, "安全策略限制：凭证签发与策略配置仅支持在 Vane 桌面端「设置 → Agent 接入」界面操作，不提供 CLI 命令。")
		return 2
	}

	fs := flag.NewFlagSet("agent "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	// Keep defaults empty so -h / parse errors NEVER leak secret env values.
	url := fs.String("url", "", "Vane 远程 WebSocket 地址（未传则读取 VANE_URL）")
	hostPub := fs.String("host-pub-key", "", "目标主机 Ed25519 公钥（未传则读取 VANE_HOST_PUB_KEY）")
	tokenFile := fs.String("token-file", "", "0600 权限的 Token 文件路径（未传则读取 VANE_TOKEN）")
	relayTokenFile := fs.String("relay-token-file", "", "可选自建 Relay Bearer Token 文件路径（0600 权限，未传则读取 VANE_RELAY_TOKEN）")
	asJSON := fs.Bool("json", false, "以 JSON 格式输出结果")

	var (
		idempKey   string
		agentID    string
		cwd        string
		prompt     string
		sourceTask string
		worktree   bool
		afterRev   uint64
		timeoutSec int
		state      string
		limit      int
	)
	expectedPos := 0
	switch sub {
	case "submit":
		fs.StringVar(&idempKey, "idempotency-key", "", "幂等去重键（留空自动生成）")
		fs.StringVar(&agentID, "agent", "", "目标 ACP Agent ID（必填）")
		fs.StringVar(&cwd, "cwd", "", "目标工作目录")
		fs.StringVar(&prompt, "prompt", "", "任务指令（必填）")
		fs.StringVar(&sourceTask, "source-task", "", "可选：引用同凭证已终态任务续跑")
		fs.BoolVar(&worktree, "worktree", false, "在独立 git worktree 中执行")
		expectedPos = 0
	case "wait":
		fs.Uint64Var(&afterRev, "after-revision", 0, "等待版本号大于该值")
		fs.IntVar(&timeoutSec, "timeout", 30, "单次等待秒数（1-60）")
		expectedPos = 1
	case "list":
		fs.StringVar(&state, "state", "", "按状态过滤")
		fs.IntVar(&limit, "limit", 50, "返回条数上限")
		expectedPos = 0
	case "get", "cancel":
		expectedPos = 1
	case "respond":
		expectedPos = 3
	default:
		fmt.Fprintf(stderr, "未知子命令：%s\n\n", sub)
		printAgentCLIUsage(stderr)
		return 2
	}

	if err := fs.Parse(subArgs); err != nil {
		return 2
	}
	pos := fs.Args()
	if len(pos) > expectedPos {
		fmt.Fprintf(stderr, "多余的位置参数：%s（请将 --json 等选项放在位置参数之前）\n", strings.Join(pos[expectedPos:], " "))
		return 2
	}

	resolvedURL := strings.TrimSpace(*url)
	if resolvedURL == "" {
		resolvedURL = strings.TrimSpace(os.Getenv(agentclient.EnvURL))
	}
	resolvedHostPub := strings.TrimSpace(*hostPub)
	if resolvedHostPub == "" {
		resolvedHostPub = strings.TrimSpace(os.Getenv(agentclient.EnvHostPubKey))
	}
	token, err := agentclient.LoadToken(*tokenFile)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	relayToken, err := agentclient.LoadRelayToken(*relayTokenFile)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	client, err := agentclient.New(agentclient.Config{
		URL:        resolvedURL,
		HostPubKey: resolvedHostPub,
		Token:      token,
		ClientName: "vane-agent-cli",
		RelayToken: relayToken,
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	defer client.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var result any
	switch sub {
	case "submit":
		if strings.TrimSpace(agentID) == "" || strings.TrimSpace(prompt) == "" {
			fmt.Fprintln(stderr, "submit 需要 --agent 与 --prompt 参数")
			return 2
		}
		result, err = client.Submit(ctx, host.SubmitTaskRequest{
			IdempotencyKey: idempKey,
			AgentID:        agentID,
			Cwd:            cwd,
			Prompt:         prompt,
			SourceTaskID:   sourceTask,
			Worktree:       worktree,
		})
	case "get":
		if len(pos) < 1 {
			fmt.Fprintln(stderr, "用法：vane agent get [flags] <taskId>")
			return 2
		}
		result, err = client.Get(ctx, pos[0])
	case "wait":
		if len(pos) < 1 {
			fmt.Fprintln(stderr, "用法：vane agent wait [flags] <taskId>")
			return 2
		}
		result, err = client.Wait(ctx, pos[0], afterRev, timeoutSec)
	case "cancel":
		if len(pos) < 1 {
			fmt.Fprintln(stderr, "用法：vane agent cancel [flags] <taskId>")
			return 2
		}
		result, err = client.Cancel(ctx, pos[0])
	case "respond":
		if len(pos) < 3 {
			fmt.Fprintln(stderr, "用法：vane agent respond [flags] <taskId> <requestId> <optionId>")
			return 2
		}
		result, err = client.RespondPermission(ctx, pos[0], pos[1], pos[2])
	case "list":
		result, err = client.List(ctx, host.ListTasksRequest{State: state, Limit: limit})
	}

	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(result)
		return 0
	}
	printAgentCLIHuman(stdout, result)
	return 0
}

func printAgentCLIHuman(w io.Writer, result any) {
	switch v := result.(type) {
	case host.TaskSnapshot:
		fmt.Fprintf(w, "Task: %s  State: %s  Rev: %d  Agent: %s\n", v.TaskID, v.State, v.Revision, v.AgentID)
		if v.Cwd != "" {
			fmt.Fprintf(w, "Cwd:  %s\n", v.Cwd)
		}
		if len(v.PendingRequests) > 0 {
			fmt.Fprintf(w, "Pending permissions (%d):\n", len(v.PendingRequests))
			for _, p := range v.PendingRequests {
				fmt.Fprintf(w, "  - [%s] %s", p.RequestID, p.ToolCallTitle)
				if p.ToolCallKind != "" {
					fmt.Fprintf(w, " (%s)", p.ToolCallKind)
				}
				fmt.Fprintln(w)
				if p.Command != "" {
					fmt.Fprintf(w, "      command:  %s\n", p.Command)
				}
				if p.FilePath != "" {
					fmt.Fprintf(w, "      filePath: %s\n", p.FilePath)
				}
				if p.Detail != "" {
					fmt.Fprintf(w, "      detail:   %s\n", p.Detail)
				}
				if p.DetailTruncated {
					fmt.Fprintln(w, "      [警告] 详情已截断（detailTruncated=true）：外部调用方仅允许选 reject_once，如需批准请在本机桌面端查看完整内容")
				}
				for _, opt := range p.Options {
					fmt.Fprintf(w, "      optionId=%s kind=%s name=%s\n", opt.OptionID, opt.Kind, opt.Name)
				}
			}
		}
		if v.Error != "" {
			fmt.Fprintf(w, "Error: %s\n", v.Error)
		}
		if v.FinalText != "" {
			fmt.Fprintf(w, "\n%s\n", v.FinalText)
		}
	case []host.TaskSnapshot:
		if len(v) == 0 {
			fmt.Fprintln(w, "暂无任务")
			return
		}
		for _, t := range v {
			fmt.Fprintf(w, "%s\t%s\t%s\trev=%d\n", t.TaskID, t.State, t.AgentID, t.Revision)
		}
	case host.RespondPermissionResult:
		fmt.Fprintf(w, "Applied: %v  State: %s  EffectiveOption: %s  ResolvedBy: %s\n",
			v.Applied, v.State, v.EffectiveOptionID, v.ResolvedBy)
	default:
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(v)
	}
}

func printAgentCLIUsage(w io.Writer) {
	fmt.Fprintln(w, `用法：
  vane mcp   [--url ...] [--host-pub-key ...] [--token-file ...] [--relay-token-file ...]
  vane agent <submit|get|wait|cancel|respond|list> [flags] [args]

凭证仅支持通过环境变量 VANE_TOKEN / VANE_RELAY_TOKEN 或 0600 权限文件提供（禁止明文 --token / --relay-token 参数）。
凭证签发与权限策略仅限在 Vane 桌面端「设置 → Agent 接入」界面管理。`)
}
