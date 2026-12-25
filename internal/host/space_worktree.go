package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	spaceWorktreeModeAuto     = "auto"
	spaceWorktreeModeIsolated = "isolated"
	spaceWorktreeModeShared   = "shared"

	defaultSpaceClaimTTL = 10 * time.Minute
	maxSpaceClaimTTL     = 60 * time.Minute
)

// shouldUseSpaceWorktree determines whether a non-Leader member should run in
// its own linked Git worktree.
//   - "shared": never isolate.
//   - "isolated": always isolate non-Leader workers when sp.Cwd is a git repo.
//   - "" / "auto": isolate when running inside a multi-worker batch dispatch OR
//     when this member already has an active linked worktree in this session.
func (h *Host) shouldUseSpaceWorktree(sp Space, sessionID, botID string, isLead bool, batchID string) bool {
	if isLead || strings.TrimSpace(sp.Cwd) == "" {
		return false
	}
	mode := strings.ToLower(strings.TrimSpace(sp.WorktreeMode))
	if mode == spaceWorktreeModeShared {
		return false
	}
	if mode == spaceWorktreeModeIsolated {
		return true
	}
	// A parallel instance would otherwise edit the same files as its siblings.
	if _, slot := splitSpaceWorkerID(botID); slot > 1 {
		return true
	}
	// Auto mode: isolate parallel multi-worker batches or reuse existing worktree.
	if ms := h.spaces.memberState(sp.ID, sessionID, botID); ms.WorktreePath != "" && isDir(ms.WorktreePath) {
		return true
	}
	if batchID != "" {
		runKey := spaceRunKey(sp.ID, sessionID)
		h.spaceMu.Lock()
		rt := h.spaceRuntimes[runKey]
		multiWorker := false
		if rt != nil {
			if b := rt.batches[batchID]; b != nil && len(b.order) > 1 {
				multiWorker = true
			}
		}
		h.spaceMu.Unlock()
		return multiWorker
	}
	return false
}

// resolveSpaceMemberWorkDir resolves the working directory for one Space member
// session. When useWorktree is true and sp.Cwd points to a Git repository, it
// allocates (or reuses) an isolated linked worktree for that worker.
func (h *Host) resolveSpaceMemberWorkDir(ctx context.Context, sp *Space, sessionID string, bot Bot, isLead, useWorktree bool) (cwd string, ms SpaceMemberState, err error) {
	baseDir, err := h.resolveSpaceSessionWorkspaceDir(sp, sessionID, true)
	if err != nil {
		return "", SpaceMemberState{}, err
	}
	ms = h.spaces.memberState(sp.ID, sessionID, bot.ID)
	if !useWorktree || isLead || strings.TrimSpace(sp.Cwd) == "" {
		h.warnSharedSpaceWorkerDir(sp.ID, sessionID, bot, ms, baseDir)
		return baseDir, ms, nil
	}

	h.worktreeMu.Lock()
	defer h.worktreeMu.Unlock()

	mainRepo, repoErr := h.resolveMainGitRepo(ctx, baseDir)
	if repoErr != nil {
		// Bound directory is not a Git repository; gracefully share baseDir.
		h.warnSharedSpaceWorkerDir(sp.ID, sessionID, bot, ms, baseDir)
		return baseDir, ms, nil
	}

	// Reuse existing linked worktree for this member when it still belongs to mainRepo.
	if ms.WorktreePath != "" && isDir(ms.WorktreePath) && sameDirectory(ms.WorktreeRepo, mainRepo) {
		if _, err := h.linkedWorktreePath(ctx, mainRepo, ms.WorktreePath); err == nil {
			return ms.WorktreePath, ms, nil
		}
	}

	wtPath, baseRef, branch, copied, err := h.createSpaceWorkerWorktreeLocked(ctx, mainRepo, sp.ID, sessionID, bot)
	if err != nil {
		// Fall back cleanly if git repo has no commits yet or worktree add fails.
		logf("为 Space Worker %s 创建 worktree 失败，回退共享目录: %v", bot.Name, err)
		h.warnSharedSpaceWorkerDir(sp.ID, sessionID, bot, ms, baseDir)
		return baseDir, ms, nil
	}
	ms = h.spaces.setMemberState(sp.ID, sessionID, bot.ID, func(s *SpaceMemberState) {
		s.WorktreePath = wtPath
		s.WorktreeRepo = mainRepo
		s.WorktreeBranch = branch
		s.WorktreeBase = baseRef
	})
	note := fmt.Sprintf("已为 @%s 分配独立 Git Worktree（分支 `%s`）", bot.Name, branch)
	if len(copied) > 0 {
		note += fmt.Sprintf("，已同步 %d 个 .worktreeinclude 文件", len(copied))
	}
	h.emitSpace(spaceRunKey(sp.ID, sessionID), Event{
		"type":  "notice",
		"level": "info",
		"text":  note,
		"t":     now(),
	})
	return wtPath, ms, nil
}

// warnSharedSpaceWorkerDir tells the user that a new parallel instance has no
// worktree of its own. Silent for main instances and for resumed sessions.
func (h *Host) warnSharedSpaceWorkerDir(spaceID, sessionID string, bot Bot, ms SpaceMemberState, dir string) {
	if _, slot := splitSpaceWorkerID(bot.ID); slot < 2 || canResumeSpaceSession(ms, dir) {
		return
	}
	h.emitSpace(spaceRunKey(spaceID, sessionID), Event{
		"type":  "notice",
		"level": "warn",
		"text":  fmt.Sprintf("@%s 没有独立 Worktree，正与其他实例共用工作目录 `%s`，请避免同时修改相同文件", bot.Name, dir),
		"t":     now(),
	})
}

func (h *Host) createSpaceWorkerWorktreeLocked(ctx context.Context, mainRepo, spaceID, sessionID string, bot Bot) (wtPath, baseRef, branch string, copied []string, err error) {
	if cur, berr := h.runGit(ctx, mainRepo, "symbolic-ref", "--short", "HEAD"); berr == nil && cur != "" {
		baseRef = cur
	} else {
		baseRef = "HEAD"
	}
	spaceSeg := sanitizeWorktreeSegment(spaceID)
	if len(spaceSeg) > 12 {
		spaceSeg = spaceSeg[:12]
	}
	roleID, slot := splitSpaceWorkerID(bot.ID)
	botSeg := sanitizeWorktreeSegment(spaceRoleName(bot.Name, slot))
	if botSeg == "" || botSeg == "worktree" {
		botSeg = sanitizeWorktreeSegment(roleID)
	}
	if len(botSeg) > 16 {
		botSeg = botSeg[:16]
	}
	if slot > 1 {
		botSeg += fmt.Sprintf("-%d", slot)
	}
	token := shortWorktreeToken()
	branch = fmt.Sprintf("space/%s/%s-%s", spaceSeg, botSeg, token)

	wtBase, err := filepath.Abs(filepath.Join(h.opts.DataDir, "worktrees"))
	if err != nil {
		return "", "", "", nil, err
	}
	repoSlug := sanitizeWorktreeSegment(filepath.Base(mainRepo))
	repoBucket := filepath.Join(wtBase, repoSlug)
	if err := os.MkdirAll(repoBucket, 0o755); err != nil {
		return "", "", "", nil, err
	}
	dirSlug := sanitizeWorktreeSegment(fmt.Sprintf("space-%s-%s-%s", spaceSeg, botSeg, token))
	wtPath = filepath.Join(repoBucket, dirSlug)
	if _, err := os.Stat(wtPath); err == nil {
		wtPath = filepath.Join(repoBucket, dirSlug+"-"+shortWorktreeToken())
	}

	_, _ = h.runGit(ctx, mainRepo, "worktree", "prune")
	if _, err := h.runGit(ctx, mainRepo, "worktree", "add", "-b", branch, wtPath, baseRef); err != nil {
		return "", "", "", nil, err
	}
	copied = copyWorktreeIncludes(mainRepo, wtPath)
	return wtPath, baseRef, branch, copied, nil
}

// isSpaceWorktreeBusy reports whether any Space worker is currently running or
// connecting inside wtPath.
func (h *Host) isSpaceWorktreeBusy(wtPath string) bool {
	if h == nil || wtPath == "" {
		return false
	}
	h.spaceMu.Lock()
	defer h.spaceMu.Unlock()
	for runKey, rt := range h.spaceRuntimes {
		if rt == nil || rt.closing {
			continue
		}
		spaceID, sessionID := splitSpaceRunKey(runKey)
		for botID, sess := range rt.sessions {
			if sess == nil || (sess.activeRun == nil && sess.connecting == nil && sess.status != "running") {
				continue
			}
			ms := h.spaces.memberState(spaceID, sessionID, botID)
			if sameDirectory(ms.WorktreePath, wtPath) || sameDirectory(ms.SessionCwd, wtPath) {
				return true
			}
		}
	}
	return false
}

// spaceWorktrees inspects all worker worktrees allocated in a Space session.
func (h *Host) spaceWorktrees(ctx context.Context, spaceID, sessionID string) ([]SpaceWorkerWorktree, error) {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return nil, errors.New("协作空间不存在")
	}
	sess, _, err := h.resolveSpaceSession(sp, sessionID)
	if err != nil {
		return nil, err
	}
	sessionID = sess.ID
	runKey := spaceRunKey(spaceID, sessionID)

	h.spaces.mu.Lock()
	stMap := h.spaces.loadStatesLocked(runKey)
	states := make([]SpaceMemberState, 0, len(stMap))
	for _, ms := range stMap {
		if ms.WorktreePath != "" {
			states = append(states, ms)
		}
	}
	h.spaces.mu.Unlock()

	sort.Slice(states, func(i, j int) bool { return states[i].actorID() < states[j].actorID() })
	out := make([]SpaceWorkerWorktree, 0, len(states))
	for _, ms := range states {
		info := SpaceWorkerWorktree{
			BotID:      ms.BotID,
			WorkerID:   ms.WorkerID,
			BotName:    h.botDisplayName(ms.actorID()),
			Path:       ms.WorktreePath,
			Repo:       ms.WorktreeRepo,
			Branch:     ms.WorktreeBranch,
			BaseBranch: ms.WorktreeBase,
			Files:      []WorktreeFileChange{},
			Exists:     isDir(ms.WorktreePath),
		}
		if info.Exists {
			if cur, err := h.runGit(ctx, ms.WorktreePath, "symbolic-ref", "--short", "HEAD"); err == nil && cur != "" {
				info.Branch = cur
			}
			wtFiles, _ := h.parsePorcelainFiles(ctx, ms.WorktreePath)
			info.Files = append(info.Files, wtFiles...)
			if info.BaseBranch != "" && info.Branch != "" && info.BaseBranch != info.Branch {
				if cntStr, err := h.runGit(ctx, ms.WorktreePath, "rev-list", "--count", info.BaseBranch+"..HEAD", "--"); err == nil {
					var cnt int
					_, _ = fmt.Sscanf(cntStr, "%d", &cnt)
					info.CommitCount = cnt
				}
			}
			info.HasChanges = info.CommitCount > 0 || len(info.Files) > 0
		}
		out = append(out, info)
	}
	return out, nil
}

// mergeSpaceWorktree merges one Space worker's isolated worktree branch back
// into the Space repository's base branch ("merge" or "squash"), optionally
// removing the worktree and branch afterward.
func (h *Host) mergeSpaceWorktree(ctx context.Context, spaceID, sessionID, botID, strategy, commitMsg string, cleanup bool) error {
	if strategy == "" {
		strategy = "merge"
	}
	if strategy != "merge" && strategy != "squash" {
		return errors.New("无效的合入方式")
	}
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return errors.New("协作空间不存在")
	}
	sess, _, err := h.resolveSpaceSession(sp, sessionID)
	if err != nil {
		return err
	}
	sessionID = sess.ID

	h.worktreeMu.Lock()
	defer h.worktreeMu.Unlock()

	ms := h.spaces.memberState(spaceID, sessionID, botID)
	if ms.WorktreePath == "" {
		return errors.New("该成员没有独立的 Worktree")
	}
	if !isDir(ms.WorktreePath) {
		return errors.New("Worktree 目录已不存在")
	}
	if h.isSpaceWorktreeBusy(ms.WorktreePath) {
		return errors.New("该成员仍在运行中，请等待完成或先停止后再合入")
	}
	repo := ms.WorktreeRepo
	if repo == "" {
		repo, err = h.resolveMainGitRepo(ctx, ms.WorktreePath)
		if err != nil {
			return err
		}
	}
	if _, err := h.linkedWorktreePath(ctx, repo, ms.WorktreePath); err != nil {
		return err
	}
	wtBranch, err := h.runGit(ctx, ms.WorktreePath, "symbolic-ref", "--short", "HEAD")
	if err != nil || wtBranch == "" {
		return errors.New("Worker Worktree 处于游离 HEAD，无法自动合入")
	}
	baseBranch := ms.WorktreeBase
	if baseBranch == "" {
		baseBranch, _ = h.runGit(ctx, repo, "symbolic-ref", "--short", "HEAD")
	}
	if baseBranch == "" || baseBranch == wtBranch {
		return errors.New("无法确定基准分支或分支相同，无需合入")
	}
	repoFiles, err := h.parsePorcelainFiles(ctx, repo)
	if err != nil {
		return err
	}
	if len(repoFiles) > 0 {
		return fmt.Errorf("主仓库有 %d 处未提交更改，请先处理再合入", len(repoFiles))
	}

	// Auto-commit dirty worker files inside its isolated worktree.
	wtFiles, err := h.parsePorcelainFiles(ctx, ms.WorktreePath)
	if err != nil {
		return err
	}
	msg := strings.TrimSpace(commitMsg)
	botName := h.botDisplayName(botID)
	if len(wtFiles) > 0 {
		if msg == "" {
			msg = fmt.Sprintf("feat(space): %s changes (%s)", botName, wtBranch)
		}
		if _, err := h.runGit(ctx, ms.WorktreePath, "add", "-A"); err != nil {
			return fmt.Errorf("暂存 Worker 更改失败：%w", err)
		}
		if _, err := h.runGit(ctx, ms.WorktreePath, "commit", "-m", msg); err != nil {
			return fmt.Errorf("提交 Worker 更改失败：%w", err)
		}
	}

	wtRef := "refs/heads/" + wtBranch
	cntStr, err := h.runGit(ctx, repo, "rev-list", "--count", "refs/heads/"+baseBranch+".."+wtRef, "--")
	if err != nil {
		return err
	}
	if cntStr == "0" {
		return fmt.Errorf("分支 %s 相对 %s 没有新的提交", wtBranch, baseBranch)
	}
	curRepoBranch, _ := h.runGit(ctx, repo, "symbolic-ref", "--short", "HEAD")
	if curRepoBranch != baseBranch {
		return fmt.Errorf("主仓库当前在 %s；请先切换到基准分支 %s 再合入", curRepoBranch, baseBranch)
	}

	if strategy == "squash" {
		if _, err := h.runGit(ctx, repo, "merge", "--squash", wtRef); err != nil {
			_, _ = h.runGit(ctx, repo, "reset", "--merge")
			return fmt.Errorf("压缩合入发生冲突（已回滚主仓库）：%w", err)
		}
		if msg == "" {
			msg = fmt.Sprintf("feat(space): merge %s (%s)", botName, wtBranch)
		}
		if _, err := h.runGit(ctx, repo, "commit", "-m", msg); err != nil {
			_, _ = h.runGit(ctx, repo, "reset", "--merge")
			return fmt.Errorf("提交压缩合入失败：%w", err)
		}
	} else {
		if _, err := h.runGit(ctx, repo, "merge", "--no-ff", "-m", fmt.Sprintf("Merge Space worker '%s' (%s) into %s", botName, wtBranch, baseBranch), wtRef); err != nil {
			_, _ = h.runGit(ctx, repo, "merge", "--abort")
			return fmt.Errorf("合并发生冲突（已中止合并）：%w", err)
		}
	}

	if cleanup {
		if err := h.cleanupSpaceWorkerWorktreeLocked(ctx, spaceID, sessionID, botID, ms, false, strategy == "squash"); err != nil {
			return fmt.Errorf("已合入，但清理 Worktree 未完成：%w", err)
		}
	}
	h.emitSpace(spaceRunKey(spaceID, sessionID), Event{
		"type":  "notice",
		"level": "info",
		"text":  fmt.Sprintf("已将 @%s 的 Worktree 分支 `%s` 合入 `%s`", botName, wtBranch, baseBranch),
		"t":     now(),
	})
	return nil
}

// cleanupSpaceWorktrees removes one (when botID != "") or all worker worktrees
// allocated inside a Space session and clears their SpaceMemberState links.
func (h *Host) cleanupSpaceWorktrees(ctx context.Context, spaceID, sessionID, botID string, force bool) error {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return errors.New("协作空间不存在")
	}
	sess, _, err := h.resolveSpaceSession(sp, sessionID)
	if err != nil {
		return err
	}
	sessionID = sess.ID
	runKey := spaceRunKey(spaceID, sessionID)

	h.worktreeMu.Lock()
	defer h.worktreeMu.Unlock()

	h.spaces.mu.Lock()
	stMap := h.spaces.loadStatesLocked(runKey)
	var targets []SpaceMemberState
	for id, ms := range stMap {
		if ms.WorktreePath == "" {
			continue
		}
		if botID != "" && id != botID {
			continue
		}
		targets = append(targets, ms)
	}
	h.spaces.mu.Unlock()

	var errs []error
	for _, ms := range targets {
		if err := h.cleanupSpaceWorkerWorktreeLocked(ctx, spaceID, sessionID, ms.actorID(), ms, force, force); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (h *Host) cleanupSpaceWorkerWorktreeLocked(ctx context.Context, spaceID, sessionID, botID string, ms SpaceMemberState, force, forceBranch bool) error {
	if ms.WorktreePath == "" {
		return nil
	}
	if !force && h.isSpaceWorktreeBusy(ms.WorktreePath) {
		return fmt.Errorf("成员 %s 的 Worktree 正在运行中", h.botDisplayName(botID))
	}
	if sc := h.aliveSidecar(); sc != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = sc.call(closeCtx, "close", map[string]any{"key": spaceSessionKey(spaceID, sessionID, botID)}, nil)
		cancel()
	}
	repo := ms.WorktreeRepo
	if repo == "" && isDir(ms.WorktreePath) {
		repo, _ = h.resolveMainGitRepo(ctx, ms.WorktreePath)
	}
	if repo != "" && isDir(repo) {
		if isDir(ms.WorktreePath) {
			args := []string{"worktree", "remove"}
			if force {
				args = append(args, "--force")
			}
			args = append(args, ms.WorktreePath)
			if _, err := h.runGit(ctx, repo, args...); err != nil {
				if !force {
					return fmt.Errorf("移除 Worktree 失败：%w", err)
				}
				_ = os.RemoveAll(ms.WorktreePath)
			}
		}
		_, _ = h.runGit(ctx, repo, "worktree", "prune")
		if ms.WorktreeBranch != "" {
			flag := "-d"
			if forceBranch || force {
				flag = "-D"
			}
			_, _ = h.runGit(ctx, repo, "branch", flag, ms.WorktreeBranch)
		}
	}
	h.spaces.setMemberState(spaceID, sessionID, botID, func(s *SpaceMemberState) {
		s.WorktreePath = ""
		s.WorktreeBranch = ""
		s.WorktreeBase = ""
		s.WorktreeRepo = ""
		s.AcpSessionID = ""
		s.SessionCwd = ""
	})
	return nil
}

// ------------------------------------------------------------ file & task claims

func normalizeClaimResource(kind, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("claim resource 不能为空")
	}
	switch kind {
	case "file":
		cleaned := path.Clean(strings.ReplaceAll(trimmed, "\\", "/"))
		cleaned = strings.TrimPrefix(cleaned, "./")
		cleaned = strings.TrimPrefix(cleaned, "/")
		if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
			return "", fmt.Errorf("无效的文件路径：%s", raw)
		}
		return cleaned, nil
	case "task":
		return trimmed, nil
	default:
		return "", fmt.Errorf("无效的 claim 类型：%s（支持 file 或 task）", kind)
	}
}

func claimsConflict(kind, resA, resB string) bool {
	if resA == resB {
		return true
	}
	if kind == "file" {
		return strings.HasPrefix(resA, resB+"/") || strings.HasPrefix(resB, resA+"/")
	}
	return false
}

// acquireSpaceClaim acquires or renews a file or task claim for a Space member.
// botID is the holder's instance id, so parallel instances of one bot conflict.
// Re-acquiring by the same holder is idempotent and extends the lease TTL;
// conflicting claims held by another active bot return an error.
func (h *Host) acquireSpaceClaim(spaceID, sessionID, botID, botName, runID, batchID, kind, resource string, ttl time.Duration) (SpaceResourceClaim, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	norm, err := normalizeClaimResource(kind, resource)
	if err != nil {
		return SpaceResourceClaim{}, err
	}
	if ttl <= 0 {
		ttl = defaultSpaceClaimTTL
	}
	if ttl > maxSpaceClaimTTL {
		ttl = maxSpaceClaimTTL
	}
	runKey := spaceRunKey(spaceID, sessionID)
	ts := now()
	exp := ts + ttl.Milliseconds()
	wtPath := h.spaces.memberState(spaceID, sessionID, botID).WorktreePath

	h.spaceMu.Lock()
	rt := h.spaceRuntimeLocked(runKey)
	if rt == nil || rt.closing {
		h.spaceMu.Unlock()
		return SpaceResourceClaim{}, errors.New("协作会话已关闭")
	}
	if rt.claims == nil {
		rt.claims = map[string]*SpaceResourceClaim{}
	}
	// Prune expired claims first.
	for id, c := range rt.claims {
		if c == nil || (c.ExpiresAt > 0 && c.ExpiresAt <= ts) {
			delete(rt.claims, id)
		}
	}
	for _, existing := range rt.claims {
		if existing.Kind != kind || !claimsConflict(kind, existing.Resource, norm) {
			continue
		}
		if existing.actorID() == botID {
			if existing.Resource == norm {
				existing.ExpiresAt = exp
				if runID != "" {
					existing.RunID = runID
				}
				if batchID != "" {
					existing.BatchID = batchID
				}
				cp := *existing
				h.spaceMu.Unlock()
				h.persistSpaceRuntime(spaceID, sessionID)
				return cp, nil
			}
			continue
		}
		holder := existing.BotName
		if holder == "" {
			holder = existing.actorID()
		}
		h.spaceMu.Unlock()
		return SpaceResourceClaim{}, fmt.Errorf("资源冲突：%s %q 已被 @%s 锁定（claim=%s）", kind, existing.Resource, holder, existing.ID)
	}

	claim := &SpaceResourceClaim{
		ID:         "clm-" + newID(),
		Kind:       kind,
		Resource:   norm,
		BotID:      spaceRoleID(botID),
		WorkerID:   spaceWorkerField(botID),
		BotName:    botName,
		RunID:      runID,
		BatchID:    batchID,
		Worktree:   wtPath,
		AcquiredAt: ts,
		ExpiresAt:  exp,
	}
	rt.claims[claim.ID] = claim
	cp := *claim
	h.spaceMu.Unlock()
	h.persistSpaceRuntime(spaceID, sessionID)
	return cp, nil
}

func (h *Host) releaseSpaceClaim(spaceID, sessionID, botID, kind, resource string, releaseAll bool) int {
	runKey := spaceRunKey(spaceID, sessionID)
	norm := ""
	if !releaseAll && resource != "" {
		var err error
		norm, err = normalizeClaimResource(strings.ToLower(strings.TrimSpace(kind)), resource)
		if err != nil {
			return 0
		}
	}
	released := 0
	h.spaceMu.Lock()
	if rt := h.spaceRuntimes[runKey]; rt != nil && len(rt.claims) > 0 {
		for id, c := range rt.claims {
			if c == nil {
				delete(rt.claims, id)
				continue
			}
			if botID != "" && c.actorID() != botID {
				continue
			}
			if releaseAll || (c.Kind == strings.ToLower(strings.TrimSpace(kind)) && c.Resource == norm) {
				delete(rt.claims, id)
				released++
			}
		}
	}
	h.spaceMu.Unlock()
	if released > 0 {
		h.persistSpaceRuntime(spaceID, sessionID)
	}
	return released
}

func (h *Host) releaseSpaceClaimByID(spaceID, sessionID, claimID string) error {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return errors.New("协作空间不存在")
	}
	sess, _, err := h.resolveSpaceSession(sp, sessionID)
	if err != nil {
		return err
	}
	runKey := spaceRunKey(spaceID, sess.ID)
	found := false
	h.spaceMu.Lock()
	if rt := h.spaceRuntimes[runKey]; rt != nil && rt.claims != nil {
		if _, ok := rt.claims[claimID]; ok {
			delete(rt.claims, claimID)
			found = true
		}
	}
	h.spaceMu.Unlock()
	if !found {
		return errors.New("指定的 claim 不存在或已释放")
	}
	h.persistSpaceRuntime(spaceID, sess.ID)
	return nil
}

func (h *Host) releaseSpaceRunClaims(spaceID, sessionID, runID string) {
	if runID == "" {
		return
	}
	runKey := spaceRunKey(spaceID, sessionID)
	released := 0
	h.spaceMu.Lock()
	if rt := h.spaceRuntimes[runKey]; rt != nil && len(rt.claims) > 0 {
		for id, c := range rt.claims {
			if c != nil && c.RunID == runID {
				delete(rt.claims, id)
				released++
			}
		}
	}
	h.spaceMu.Unlock()
	if released > 0 {
		h.persistSpaceRuntime(spaceID, sessionID)
	}
}

func (h *Host) listSpaceClaims(spaceID, sessionID string) ([]SpaceResourceClaim, error) {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return nil, errors.New("协作空间不存在")
	}
	sess, _, err := h.resolveSpaceSession(sp, sessionID)
	if err != nil {
		return nil, err
	}
	h.restoreSpaceRuntime(spaceID, sess.ID)
	runKey := spaceRunKey(spaceID, sess.ID)
	ts := now()
	out := []SpaceResourceClaim{}
	h.spaceMu.Lock()
	if rt := h.spaceRuntimes[runKey]; rt != nil {
		for id, c := range rt.claims {
			if c == nil || (c.ExpiresAt > 0 && c.ExpiresAt <= ts) {
				delete(rt.claims, id)
				continue
			}
			out = append(out, *c)
		}
	}
	h.spaceMu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].AcquiredAt < out[j].AcquiredAt })
	return out, nil
}
