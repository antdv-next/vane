package host

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
)

// auInstallTimeout is generous on purpose: a global npm install of a large
// agent can take well over ten minutes on a slow link, and the user can cancel
// from the page instead of waiting for the clock.
const auInstallTimeout = 30 * time.Minute

func auSupportedInstallChannels(agent auAgentSpec, avail map[AgentUpdateChannel]bool) []AgentUpdateChannel {
	order := []AgentUpdateChannel{auChannelMise, auChannelNpm, auChannelPnpm, auChannelBun, auChannelBrew}
	var out []AgentUpdateChannel
	for _, ch := range order {
		if !avail[ch] {
			continue
		}
		switch ch {
		case auChannelMise:
			if len(agent.MiseTools) > 0 {
				out = append(out, ch)
			}
		case auChannelNpm, auChannelPnpm, auChannelBun:
			if agent.NpmPackage != "" {
				out = append(out, ch)
			}
		case auChannelBrew:
			if agent.BrewCask != "" {
				out = append(out, ch)
			}
		}
	}
	return out
}

func auBuildInstallCommand(agent auAgentSpec, channel AgentUpdateChannel) ([]string, error) {
	switch channel {
	case auChannelMise:
		if len(agent.MiseTools) == 0 {
			return nil, fmt.Errorf("%s 不支持通过 mise 安装", agent.Name)
		}
		return []string{"mise", "use", "-g", agent.MiseTools[0] + "@latest"}, nil
	case auChannelNpm:
		if agent.NpmPackage == "" {
			return nil, fmt.Errorf("%s 不支持通过 npm 安装", agent.Name)
		}
		// http 日志是唯一在非 TTY 下还会持续输出的级别，安装日志面板靠它
		// 显示「正在下载」，否则 npm 会安静几分钟。
		return []string{"npm", "install", "-g", agent.NpmPackage + "@latest", "--no-fund", "--no-audit", "--loglevel=http"}, nil
	case auChannelPnpm:
		if agent.NpmPackage == "" {
			return nil, fmt.Errorf("%s 不支持通过 pnpm 安装", agent.Name)
		}
		return []string{"pnpm", "add", "-g", agent.NpmPackage + "@latest"}, nil
	case auChannelBun:
		if agent.NpmPackage == "" {
			return nil, fmt.Errorf("%s 不支持通过 bun 安装", agent.Name)
		}
		return []string{"bun", "add", "-g", agent.NpmPackage + "@latest"}, nil
	case auChannelBrew:
		if agent.BrewCask == "" {
			return nil, fmt.Errorf("%s 不支持通过 Homebrew 安装", agent.Name)
		}
		return []string{"brew", "install", "--cask", agent.BrewCask}, nil
	default:
		return nil, fmt.Errorf("不支持的安装渠道：%s", channel)
	}
}

func auInstall(
	ctx context.Context,
	env []string,
	agentID string,
	channel AgentUpdateChannel,
	onProgress func(AgentUpdateProgress),
) (*AgentUpdateResult, error) {
	emit := func(p AgentUpdateProgress) {
		if onProgress != nil {
			onProgress(p)
		}
	}
	spec, ok := auMatchAgent(auDefaultAgents(), agentID)
	if !ok {
		return nil, fmt.Errorf("未找到匹配的 agent：%s", agentID)
	}
	home, _ := os.UserHomeDir()
	mise := auDiscoverMise(env, home)
	avail := map[AgentUpdateChannel]bool{
		auChannelMise: mise != nil,
		auChannelNpm:  lookPath(env, "npm") != "",
		auChannelPnpm: lookPath(env, "pnpm") != "",
		auChannelBun:  lookPath(env, "bun") != "",
		auChannelBrew: lookPath(env, "brew") != "",
	}
	if !avail[channel] {
		return nil, fmt.Errorf("当前环境未检测到 %s，无法使用该方式安装", channel)
	}
	argv, err := auBuildInstallCommand(spec, channel)
	if err != nil {
		return nil, err
	}
	if channel == auChannelMise && mise != nil && len(argv) > 0 {
		argv[0] = mise.Bin
	}

	streamInstall := func(cmdArgv []string, note string) auRunResult {
		if note != "" {
			emit(AgentUpdateProgress{
				Stage:     "installing",
				AgentID:   spec.ID,
				AgentName: spec.Name,
				Completed: 0,
				Total:     1,
				Percent:   25,
				Message:   note,
				Line:      note,
			})
		}
		emit(AgentUpdateProgress{
			Stage:     "installing",
			AgentID:   spec.ID,
			AgentName: spec.Name,
			Completed: 0,
			Total:     1,
			Percent:   15,
			Message:   fmt.Sprintf("正在通过 %s 安装 %s…", channel, spec.Name),
			Line:      "$ " + strings.Join(cmdArgv, " "),
		})
		return auRunCmdStream(ctx, env, home, auInstallTimeout, cmdArgv, func(line string) {
			emit(AgentUpdateProgress{
				Stage:     "installing",
				AgentID:   spec.ID,
				AgentName: spec.Name,
				Completed: 0,
				Total:     1,
				Percent:   40,
				Message:   fmt.Sprintf("正在通过 %s 安装 %s…", channel, spec.Name),
				Line:      line,
			})
		})
	}

	res := streamInstall(argv, "")
	// mise @latest filters out prereleases (-rc / -alpha / -beta); packages like
	// @deepseek-ai/dsh that only publish prereleases fail with "no versions found".
	// Fall back to resolving the exact npm dist-tag `latest` version and installing it.
	if res.Code != 0 && !res.Canceled && !res.TimedOut &&
		channel == auChannelMise && spec.NpmPackage != "" &&
		len(spec.MiseTools) > 0 && strings.HasPrefix(spec.MiseTools[0], "npm:") &&
		strings.Contains(strings.ToLower(res.Stderr+"\n"+res.Stdout), "no versions found") {
		if resolved := auFetchVersion(ctx, nil, spec.NpmPackage, "latest"); resolved != "" && auExactSemverRe.MatchString(resolved) {
			retryArgv := []string{argv[0], "use", "-g", spec.MiseTools[0] + "@" + resolved}
			res = streamInstall(retryArgv, fmt.Sprintf("mise @latest 未匹配到稳定版，改用 npm latest 预览版 %s 安装…", resolved))
		}
	}
	switch {
	case res.Canceled:
		return nil, fmt.Errorf("已取消安装 %s", spec.Name)
	case res.TimedOut:
		return nil, fmt.Errorf("安装 %s 超时：%d 分钟仍未完成，请检查网络或换用镜像后重试", spec.Name, int(auInstallTimeout.Minutes()))
	case res.Code != 0:
		msg := auExtractErrorSummary(res.Stderr, res.Stdout, res.Code)
		return nil, fmt.Errorf("安装 %s 失败：%s", spec.Name, msg)
	}

	if channel == auChannelMise && mise != nil {
		emit(AgentUpdateProgress{
			Stage:     "reshim",
			AgentID:   spec.ID,
			AgentName: spec.Name,
			Completed: 0,
			Total:     1,
			Percent:   80,
			Message:   "正在刷新 mise shims…",
		})
		_ = mise.reshim(ctx)
	}

	emit(AgentUpdateProgress{
		Stage:     "verifying",
		AgentID:   spec.ID,
		AgentName: spec.Name,
		Completed: 0,
		Total:     1,
		Percent:   90,
		Message:   fmt.Sprintf("正在验证 %s 安装结果…", spec.Name),
	})

	return &AgentUpdateResult{
		ID:      spec.ID,
		Agent:   spec.Name,
		Bin:     spec.Bin,
		Status:  auStatusUpToDate,
		Channel: channel,
	}, nil
}

const auBatchOpKey = "__all__"

// beginInstall registers a running install or upgrade so the page can cancel it.
// It reports false when that target is already busy.
func (h *Host) beginInstall(agentID string, cancel context.CancelFunc) bool {
	key := auBatchOpKey
	if strings.TrimSpace(agentID) != "" {
		key = auCanonicalAgentID(agentID)
	}
	h.installMu.Lock()
	defer h.installMu.Unlock()
	if key == auBatchOpKey {
		if len(h.installs) > 0 {
			return false
		}
	} else {
		if _, busy := h.installs[key]; busy {
			return false
		}
		if _, batchBusy := h.installs[auBatchOpKey]; batchBusy {
			return false
		}
	}
	h.installs[key] = cancel
	return true
}

func (h *Host) endInstall(agentID string) {
	key := auBatchOpKey
	if strings.TrimSpace(agentID) != "" {
		key = auCanonicalAgentID(agentID)
	}
	h.installMu.Lock()
	delete(h.installs, key)
	h.installMu.Unlock()
}

func (h *Host) cancelInstall(agentID string) bool {
	key := auBatchOpKey
	if strings.TrimSpace(agentID) != "" {
		key = auCanonicalAgentID(agentID)
	}
	h.installMu.Lock()
	cancel, ok := h.installs[key]
	if !ok && key != auBatchOpKey {
		cancel, ok = h.installs[auBatchOpKey]
	}
	h.installMu.Unlock()
	if ok {
		cancel()
	}
	return ok
}

func (h *Host) cancelAllInstalls() {
	h.installMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(h.installs))
	for k, fn := range h.installs {
		cancels = append(cancels, fn)
		delete(h.installs, k)
	}
	h.installMu.Unlock()
	for _, fn := range cancels {
		fn()
	}
}

func auCanonicalAgentID(agentID string) string {
	if spec, ok := auMatchAgent(auDefaultAgents(), agentID); ok {
		return spec.ID
	}
	return strings.ToLower(strings.TrimSpace(agentID))
}

func auUninstall(
	ctx context.Context,
	env []string,
	agentID string,
	onProgress func(AgentUpdateProgress),
) (*AgentUpdateResult, error) {
	emit := func(p AgentUpdateProgress) {
		if onProgress != nil {
			onProgress(p)
		}
	}
	spec, ok := auMatchAgent(auDefaultAgents(), agentID)
	if !ok {
		return nil, fmt.Errorf("未找到匹配的 agent：%s", agentID)
	}

	emit(AgentUpdateProgress{
		Stage:     "uninstalling",
		AgentID:   spec.ID,
		AgentName: spec.Name,
		Completed: 0,
		Total:     1,
		Percent:   15,
		Message:   fmt.Sprintf("正在识别 %s 的安装渠道…", spec.Name),
	})

	report, mise, err := auInspectWithEnv(ctx, env, AgentUpdateOptions{Only: []string{spec.ID}}, nil)
	if err != nil {
		return nil, err
	}
	if len(report.Results) == 0 || report.Results[0].Status == auStatusNotInstalled {
		return nil, fmt.Errorf("%s 当前未安装", spec.Name)
	}
	cur := report.Results[0]
	if !cur.CanUninstall {
		return nil, fmt.Errorf("%s 当前渠道（%s）不支持自动卸载，请手动处理", spec.Name, cur.Channel)
	}

	home, _ := os.UserHomeDir()
	emit(AgentUpdateProgress{
		Stage:     "uninstalling",
		AgentID:   spec.ID,
		AgentName: spec.Name,
		Completed: 0,
		Total:     1,
		Percent:   40,
		Message:   fmt.Sprintf("正在通过 %s 卸载 %s…", cur.Channel, spec.Name),
	})

	var res auRunResult
	switch cur.Channel {
	case auChannelMise:
		tool := cur.miseTool
		if tool == "" {
			tool = cur.Identity
		}
		runMise := func(timeout time.Duration, args ...string) auRunResult {
			if mise != nil {
				return mise.run(ctx, timeout, args...)
			}
			return auRunCmd(ctx, env, home, timeout, append([]string{"mise"}, args...))
		}
		// Remove from global mise config first, then remove all installed versions
		// so `mise uninstall` does not skip after `unuse` clears the active version.
		_ = runMise(2*time.Minute, "unuse", "-g", tool)
		res = runMise(5*time.Minute, "uninstall", "--all", tool)
		if res.Code != 0 && cur.Current != "" {
			res = runMise(5*time.Minute, "uninstall", tool+"@"+cur.Current)
		}
		if res.Code != 0 {
			res = runMise(5*time.Minute, "uninstall", tool)
		}
		if r := runMise(2*time.Minute, "reshim", "--force"); r.Code != 0 && mise != nil {
			_ = mise.reshim(ctx)
		}
	case auChannelNpm:
		pkg := spec.NpmPackage
		if pkg == "" {
			pkg = cur.Identity
		}
		res = auRunCmd(ctx, env, home, 5*time.Minute, []string{"npm", "uninstall", "-g", pkg})
		if res.Code == 0 && mise != nil {
			if r := mise.run(ctx, 2*time.Minute, "reshim", "--force"); r.Code != 0 {
				_ = mise.reshim(ctx)
			}
		}
	case auChannelPnpm:
		pkg := spec.NpmPackage
		if pkg == "" {
			pkg = cur.Identity
		}
		res = auRunCmd(ctx, env, home, 5*time.Minute, []string{"pnpm", "remove", "-g", pkg})
		if res.Code == 0 && mise != nil {
			if r := mise.run(ctx, 2*time.Minute, "reshim", "--force"); r.Code != 0 {
				_ = mise.reshim(ctx)
			}
		}
	case auChannelBun:
		pkg := spec.NpmPackage
		if pkg == "" {
			pkg = cur.Identity
		}
		res = auRunCmd(ctx, env, home, 5*time.Minute, []string{"bun", "remove", "-g", pkg})
		if res.Code == 0 && mise != nil {
			if r := mise.run(ctx, 2*time.Minute, "reshim", "--force"); r.Code != 0 {
				_ = mise.reshim(ctx)
			}
		}
	case auChannelBrew:
		if cur.brewKind == "cask" {
			res = auRunCmd(ctx, env, home, 5*time.Minute, []string{"brew", "uninstall", "--cask", cur.Identity})
		} else {
			res = auRunCmd(ctx, env, home, 5*time.Minute, []string{"brew", "uninstall", cur.Identity})
		}
	default:
		return nil, fmt.Errorf("%s 当前渠道不支持自动卸载", spec.Name)
	}

	if res.Code != 0 {
		msg := auExtractErrorSummary(res.Stderr, res.Stdout, res.Code)
		return nil, fmt.Errorf("卸载 %s 失败：%s", spec.Name, msg)
	}

	emit(AgentUpdateProgress{
		Stage:     "verifying",
		AgentID:   spec.ID,
		AgentName: spec.Name,
		Completed: 0,
		Total:     1,
		Percent:   85,
		Message:   fmt.Sprintf("正在验证 %s 卸载结果…", spec.Name),
	})

	return &AgentUpdateResult{
		ID:     spec.ID,
		Agent:  spec.Name,
		Bin:    spec.Bin,
		Status: auStatusNotInstalled,
	}, nil
}
