package host

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// External agent access (RFC 0003). The policy and the credentials live in
// their own files, never in Settings: SaveSettings is reachable from remote
// clients and from `vane serve`, and neither may widen what an external agent
// is allowed to do. Only AgentAdmin, bound inside the desktop app, writes here.

const (
	agentPermissionPassthrough = "passthrough"
	agentPermissionAuto        = "auto"

	defaultAgentMaxConcurrentTasks  = 10
	defaultAgentMaxSubmitsPerMinute = 30
	maxAgentConcurrentTasks         = 100
	maxAgentSubmitsPerMinute        = 600

	agentTokenPrefix        = "vane_at_"
	maxAgentCredentialName  = 60
	maxAgentPreauthConns    = 32
	maxAgentLiveConnections = 64
	// Keeps the expiry timer far from overflowing time.Duration.
	maxAgentCredentialLifeMs = int64(10 * 365 * 24 * time.Hour / time.Millisecond)
)

// AgentAccessPolicy is the machine-wide policy applied to every external agent.
type AgentAccessPolicy struct {
	Enabled bool `json:"enabled"`
	// AllowRoots are the directories external tasks may run in (or below).
	AllowRoots []string `json:"allowRoots"`
	// AllowedAgentIDs are the local ACP agents external tasks may use.
	AllowedAgentIDs []string `json:"allowedAgentIds"`
	// PermissionMode is "passthrough" (the token holder answers permission
	// requests) or "auto" (this machine approves them). Anything else refuses tasks.
	PermissionMode      string `json:"permissionMode"`
	MaxConcurrentTasks  int    `json:"maxConcurrentTasks"`
	MaxSubmitsPerMinute int    `json:"maxSubmitsPerMinute"`
}

// agentCredential is what is stored for a token: its hash, never the token.
type agentCredential struct {
	CredentialID string `json:"credentialId"`
	TokenHash    string `json:"tokenHash"`
	Name         string `json:"name"`
	CreatedAt    int64  `json:"createdAt"`
	ExpiresAt    int64  `json:"expiresAt,omitempty"`
	RevokedAt    int64  `json:"revokedAt,omitempty"`
}

func (c agentCredential) usable(nowMs int64) bool {
	return c.RevokedAt == 0 && (c.ExpiresAt == 0 || nowMs < c.ExpiresAt)
}

type agentCredentialsFile struct {
	Credentials []agentCredential `json:"credentials"`
}

func defaultAgentAccessPolicy() AgentAccessPolicy {
	return AgentAccessPolicy{
		AllowRoots:          []string{},
		AllowedAgentIDs:     []string{},
		PermissionMode:      agentPermissionPassthrough,
		MaxConcurrentTasks:  defaultAgentMaxConcurrentTasks,
		MaxSubmitsPerMinute: defaultAgentMaxSubmitsPerMinute,
	}
}

func cloneAgentAccessPolicy(p AgentAccessPolicy) AgentAccessPolicy {
	p.AllowRoots = append([]string{}, p.AllowRoots...)
	p.AllowedAgentIDs = append([]string{}, p.AllowedAgentIDs...)
	return p
}

// agentAccess holds the policy, the credentials and the authenticated agent
// connections. The files are read once at startup and memory is authoritative
// afterwards, so editing them does not take effect in a running app.
type agentAccess struct {
	h         *Host
	available bool // desktop app only; `vane serve` never accepts agents
	sealKey   []byte
	preauth   chan struct{}

	adminMu sync.Mutex // serializes AgentAdmin writes

	mu          sync.Mutex
	policy      AgentAccessPolicy
	credentials []agentCredential
	// needsReview is set when the files on disk are not the ones the desktop
	// UI wrote last. Access stays off until the owner confirms them.
	needsReview bool
	sessions    map[string]*agentSession
}

// agentSession is an authenticated agent connection. It is deliberately not in
// RemoteManager.sessions, so it can never receive a push.
type agentSession struct {
	*remoteSession
	credentialID string
	expiry       *time.Timer
}

func newAgentAccess(h *Host) *agentAccess {
	aa := &agentAccess{
		h:         h,
		available: h.opts.Mode == "desktop",
		preauth:   make(chan struct{}, maxAgentPreauthConns),
		policy:    defaultAgentAccessPolicy(),
		sessions:  map[string]*agentSession{},
	}
	if !aa.available {
		return aa
	}
	if h.remote != nil {
		if key, err := hkdf.Key(sha256.New, h.remote.hostPriv, nil, "vane-agent-access/seal", 32); err == nil {
			aa.sealKey = key
		}
	}
	aa.load()
	return aa
}

func (aa *agentAccess) policyPath() string {
	return filepath.Join(aa.h.opts.DataDir, "agent_access.json")
}

func (aa *agentAccess) credentialsPath() string {
	return filepath.Join(aa.h.opts.DataDir, "agent_credentials.json")
}

func (aa *agentAccess) sealPath() string {
	return filepath.Join(aa.h.opts.DataDir, "agent_access.seal")
}

// seal authenticates both files together. Agents run as the same OS user and
// could recompute it, so this only raises the bar for an edit made behind the
// app's back; it is not a security boundary.
func (aa *agentAccess) seal(policy, credentials []byte) string {
	mac := hmac.New(sha256.New, aa.sealKey)
	for _, b := range [][]byte{policy, credentials} {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(b)))
		mac.Write(n[:])
		mac.Write(b)
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func (aa *agentAccess) load() {
	policyRaw, policyErr := os.ReadFile(aa.policyPath())
	credsRaw, credsErr := os.ReadFile(aa.credentialsPath())
	sealRaw, sealErr := os.ReadFile(aa.sealPath())
	if os.IsNotExist(policyErr) && os.IsNotExist(credsErr) && os.IsNotExist(sealErr) {
		return
	}
	if policyErr != nil || credsErr != nil || sealErr != nil || len(aa.sealKey) == 0 ||
		!hmac.Equal([]byte(strings.TrimSpace(string(sealRaw))), []byte(aa.seal(policyRaw, credsRaw))) {
		aa.needsReview = true
	}
	if policyErr == nil {
		p := defaultAgentAccessPolicy()
		if json.Unmarshal(policyRaw, &p) == nil {
			// An unknown PermissionMode is kept as is: it refuses tasks rather
			// than falling back to a mode the owner did not choose.
			aa.policy = cloneAgentAccessPolicy(p)
		} else {
			aa.needsReview = true
		}
	}
	if credsErr == nil {
		var f agentCredentialsFile
		if json.Unmarshal(credsRaw, &f) == nil {
			aa.credentials = f.Credentials
		} else {
			aa.needsReview = true
		}
	}
	if aa.needsReview {
		logf("agent access: 凭证或策略文件与上次保存的不一致，已停用，等待在设置页确认")
	}
}

// persist writes both files. The seal is refreshed only for a state the owner
// has seen, so revoking a credential never silently accepts a foreign edit.
func (aa *agentAccess) persist(p AgentAccessPolicy, creds []agentCredential, reseal bool) error {
	if creds == nil {
		creds = []agentCredential{}
	}
	policyRaw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	credsRaw, err := json.MarshalIndent(agentCredentialsFile{Credentials: creds}, "", "  ")
	if err != nil {
		return err
	}
	if reseal && len(aa.sealKey) == 0 {
		return errors.New("本机身份密钥不可用，无法保存 Agent 接入配置")
	}
	if err := os.MkdirAll(aa.h.opts.DataDir, 0o755); err != nil {
		return err
	}
	if err := writeAtomicMode(aa.policyPath(), policyRaw, 0o600); err != nil {
		return err
	}
	if err := writeAtomicMode(aa.credentialsPath(), credsRaw, 0o600); err != nil {
		return err
	}
	if !reseal {
		return nil
	}
	return writeAtomicMode(aa.sealPath(), []byte(aa.seal(policyRaw, credsRaw)), 0o600)
}

func (aa *agentAccess) acceptingLocked() bool {
	return aa.available && !aa.needsReview && aa.policy.Enabled
}

// accepting reports whether external agents may connect right now.
func (aa *agentAccess) accepting() bool {
	if aa == nil {
		return false
	}
	aa.mu.Lock()
	defer aa.mu.Unlock()
	return aa.acceptingLocked()
}

// tasksAutoAllow is the only source of the auto-approve decision for external
// tasks; Settings.AutoAllow and bot overrides never apply to them.
func (aa *agentAccess) tasksAutoAllow() bool {
	if aa == nil {
		return false
	}
	aa.mu.Lock()
	defer aa.mu.Unlock()
	return aa.acceptingLocked() && aa.policy.PermissionMode == agentPermissionAuto
}

func (aa *agentAccess) currentPolicy() AgentAccessPolicy {
	aa.mu.Lock()
	defer aa.mu.Unlock()
	return cloneAgentAccessPolicy(aa.policy)
}

func hashAgentToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (aa *agentAccess) credentialByTokenLocked(token string, nowMs int64) (agentCredential, bool) {
	if !strings.HasPrefix(token, agentTokenPrefix) {
		return agentCredential{}, false
	}
	hash := []byte(hashAgentToken(token))
	var found agentCredential
	ok := false
	for _, c := range aa.credentials {
		if subtle.ConstantTimeCompare(hash, []byte(c.TokenHash)) == 1 && c.usable(nowMs) {
			found, ok = c, true
		}
	}
	return found, ok
}

// credentialActive reports whether a caller's credential still grants access.
func (aa *agentAccess) credentialActive(credentialID string) bool {
	if aa == nil || credentialID == "" {
		return false
	}
	aa.mu.Lock()
	defer aa.mu.Unlock()
	if !aa.acceptingLocked() {
		return false
	}
	nowMs := now()
	for _, c := range aa.credentials {
		if c.CredentialID == credentialID {
			return c.usable(nowMs)
		}
	}
	return false
}

var (
	errAgentUnauthorized = errors.New("凭证无效、已过期或已吊销")
	errAgentBusy         = errors.New("外部 Agent 连接数已达上限，请稍后再试")
)

// admit checks the token and registers the session in one step, so a revoke or
// a disable cannot slip in between the two.
func (aa *agentAccess) admit(token string, rs *remoteSession) (*agentSession, error) {
	aa.mu.Lock()
	defer aa.mu.Unlock()
	if !aa.acceptingLocked() {
		return nil, errAgentUnauthorized
	}
	nowMs := now()
	cred, ok := aa.credentialByTokenLocked(token, nowMs)
	if !ok {
		return nil, errAgentUnauthorized
	}
	if len(aa.sessions) >= maxAgentLiveConnections {
		return nil, errAgentBusy
	}
	s := &agentSession{remoteSession: rs, credentialID: cred.CredentialID}
	if cred.ExpiresAt > 0 {
		s.expiry = time.AfterFunc(time.Duration(min(cred.ExpiresAt-nowMs, maxAgentCredentialLifeMs))*time.Millisecond, rs.close)
	}
	aa.sessions[rs.id] = s
	return s, nil
}

func (aa *agentAccess) release(s *agentSession) {
	s.close()
	if s.expiry != nil {
		s.expiry.Stop()
	}
	aa.mu.Lock()
	delete(aa.sessions, s.id)
	aa.mu.Unlock()
}

// disconnect closes the connections of one credential, or all when it is empty.
func (aa *agentAccess) disconnect(credentialID string) {
	if aa == nil {
		return
	}
	aa.mu.Lock()
	var list []*agentSession
	for id, s := range aa.sessions {
		if credentialID == "" || s.credentialID == credentialID {
			list = append(list, s)
			delete(aa.sessions, id)
		}
	}
	aa.mu.Unlock()
	for _, s := range list {
		s.close()
	}
}

// ------------------------------------------------------------ directories

// dirContains reports whether child is parent or lies below it. It compares
// file identity while walking up, so letter case, short names and links cannot
// make the same directory look like another one.
func dirContains(parent, child string) bool {
	pi, err := os.Stat(parent)
	if err != nil {
		return false
	}
	real, err := filepath.EvalSymlinks(child)
	if err != nil {
		return false
	}
	for {
		if ci, err := os.Stat(real); err == nil && os.SameFile(pi, ci) {
			return true
		}
		up := filepath.Dir(real)
		if up == real {
			return false
		}
		real = up
	}
}

// resolveExistingDir returns the absolute, link-free path of a directory.
func resolveExistingDir(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" || !filepath.IsAbs(expandHome(p)) {
		return "", fmt.Errorf("目录必须是绝对路径：%s", p)
	}
	dir, err := canonicalDir(p)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || !isDir(real) {
		return "", fmt.Errorf("目录不存在：%s", p)
	}
	return real, nil
}

// touchesDataDir reports whether dir is, contains or lies inside Vane's data
// directory, where the credentials and this policy are stored.
func (aa *agentAccess) touchesDataDir(dir string) bool {
	data := aa.h.opts.DataDir
	return dirContains(data, dir) || dirContains(dir, data)
}

func (aa *agentAccess) normalizePolicy(p AgentAccessPolicy) (AgentAccessPolicy, error) {
	switch p.PermissionMode {
	case agentPermissionPassthrough, agentPermissionAuto:
	default:
		return p, fmt.Errorf("不支持的权限模式：%s", p.PermissionMode)
	}
	if p.MaxConcurrentTasks < 1 || p.MaxConcurrentTasks > maxAgentConcurrentTasks {
		return p, fmt.Errorf("最大并发任务数需要在 1 到 %d 之间", maxAgentConcurrentTasks)
	}
	if p.MaxSubmitsPerMinute < 1 || p.MaxSubmitsPerMinute > maxAgentSubmitsPerMinute {
		return p, fmt.Errorf("每分钟提交上限需要在 1 到 %d 之间", maxAgentSubmitsPerMinute)
	}
	roots := []string{}
	for _, raw := range p.AllowRoots {
		dir, err := resolveExistingDir(raw)
		if err != nil {
			// A root that was accepted earlier may be gone (unplugged disk, say).
			// It cannot match any task, and must not block turning access off.
			if slices.Contains(aa.currentPolicy().AllowRoots, raw) {
				roots = append(roots, raw)
				continue
			}
			return p, err
		}
		if aa.touchesDataDir(dir) {
			return p, fmt.Errorf("不能允许包含 Vane 数据目录或位于其中的目录：%s", dir)
		}
		if !slices.Contains(roots, dir) {
			roots = append(roots, dir)
		}
	}
	p.AllowRoots = roots
	ids := []string{}
	for _, id := range p.AllowedAgentIDs {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	p.AllowedAgentIDs = ids
	return p, nil
}

// resolveTaskCwd validates the working directory of an external task. The
// data directory is checked again: an accepted root may have changed since.
func (aa *agentAccess) resolveTaskCwd(p AgentAccessPolicy, cwd string) (string, error) {
	dir, err := resolveExistingDir(cwd)
	if err != nil {
		return "", err
	}
	if aa.touchesDataDir(dir) {
		return "", errors.New("工作目录不能包含 Vane 数据目录或位于其中")
	}
	for _, root := range p.AllowRoots {
		if dirContains(root, dir) {
			return dir, nil
		}
	}
	return "", errors.New("工作目录不在允许的目录范围内")
}

// ------------------------------------------------------------ admin writes

func (aa *agentAccess) savePolicy(next AgentAccessPolicy) error {
	aa.adminMu.Lock()
	defer aa.adminMu.Unlock()
	next, err := aa.normalizePolicy(next)
	if err != nil {
		return err
	}
	aa.mu.Lock()
	if aa.needsReview {
		aa.mu.Unlock()
		return errors.New("配置文件曾被外部修改，请先确认或全部吊销")
	}
	creds := slices.Clone(aa.credentials)
	// Turning access off applies at once, even if the write below fails.
	if !next.Enabled {
		aa.policy.Enabled = false
	}
	aa.mu.Unlock()
	if !next.Enabled {
		aa.disconnect("")
	}
	if err := aa.persist(next, creds, true); err != nil {
		return fmt.Errorf("保存 Agent 接入配置失败：%w", err)
	}
	aa.mu.Lock()
	aa.policy = cloneAgentAccessPolicy(next)
	aa.mu.Unlock()
	return aa.h.syncTaskAutoAllow()
}

func (aa *agentAccess) createCredential(name string, expiresAt int64) (string, agentCredential, error) {
	aa.adminMu.Lock()
	defer aa.adminMu.Unlock()
	name = cleanTitle(name, maxAgentCredentialName)
	if name == "" {
		return "", agentCredential{}, errors.New("请填写凭证名称")
	}
	if expiresAt < 0 || (expiresAt > 0 && expiresAt <= now()) {
		return "", agentCredential{}, errors.New("过期时间必须晚于现在")
	}
	secret, err := randomBytes(32)
	if err != nil {
		return "", agentCredential{}, err
	}
	token := agentTokenPrefix + b64uEncode(secret)
	cred := agentCredential{
		CredentialID: newID(),
		TokenHash:    hashAgentToken(token),
		Name:         name,
		CreatedAt:    now(),
		ExpiresAt:    expiresAt,
	}
	aa.mu.Lock()
	if aa.needsReview {
		aa.mu.Unlock()
		return "", agentCredential{}, errors.New("配置文件曾被外部修改，请先确认或全部吊销")
	}
	p := cloneAgentAccessPolicy(aa.policy)
	creds := append(slices.Clone(aa.credentials), cred)
	aa.mu.Unlock()
	if err := aa.persist(p, creds, true); err != nil {
		return "", agentCredential{}, fmt.Errorf("保存凭证失败：%w", err)
	}
	aa.mu.Lock()
	aa.credentials = creds
	aa.mu.Unlock()
	return token, cred, nil
}

// revoke revokes one credential, or all of them when credentialID is empty.
// Memory and connections change first: a failed write must not keep a token alive.
func (aa *agentAccess) revoke(credentialID string) error {
	aa.adminMu.Lock()
	defer aa.adminMu.Unlock()
	t := now()
	aa.mu.Lock()
	creds := slices.Clone(aa.credentials)
	found := credentialID == ""
	for i := range creds {
		if credentialID != "" && creds[i].CredentialID != credentialID {
			continue
		}
		found = true
		if creds[i].RevokedAt == 0 {
			creds[i].RevokedAt = t
		}
	}
	if !found {
		aa.mu.Unlock()
		return errors.New("凭证不存在")
	}
	aa.credentials = creds
	p := cloneAgentAccessPolicy(aa.policy)
	reseal := !aa.needsReview
	aa.mu.Unlock()
	aa.disconnect(credentialID)
	if err := aa.persist(p, creds, reseal); err != nil {
		return fmt.Errorf("凭证已在本次运行中吊销，但写入磁盘失败，重启后可能恢复：%w", err)
	}
	return nil
}

// confirmReview accepts the files the owner has just looked at in the UI. The
// roots are validated again because they did not come through savePolicy.
func (aa *agentAccess) confirmReview() error {
	aa.adminMu.Lock()
	defer aa.adminMu.Unlock()
	aa.mu.Lock()
	if !aa.needsReview {
		aa.mu.Unlock()
		return nil
	}
	p := cloneAgentAccessPolicy(aa.policy)
	creds := slices.Clone(aa.credentials)
	aa.mu.Unlock()
	for _, root := range p.AllowRoots {
		if dir, err := resolveExistingDir(root); err == nil && aa.touchesDataDir(dir) {
			return fmt.Errorf("允许的目录包含 Vane 数据目录或位于其中：%s", root)
		}
	}
	// Turning access back on stays a separate, explicit step.
	p.Enabled = false
	if err := aa.persist(p, creds, true); err != nil {
		return fmt.Errorf("保存 Agent 接入配置失败：%w", err)
	}
	aa.mu.Lock()
	aa.policy = p
	aa.needsReview = false
	aa.mu.Unlock()
	return nil
}

// resetReview drops foreign files altogether: default policy, no usable credential.
func (aa *agentAccess) resetReview() error {
	aa.adminMu.Lock()
	defer aa.adminMu.Unlock()
	p := defaultAgentAccessPolicy()
	if err := aa.persist(p, nil, true); err != nil {
		return fmt.Errorf("重置 Agent 接入配置失败：%w", err)
	}
	aa.mu.Lock()
	aa.policy = p
	aa.credentials = nil
	aa.needsReview = false
	aa.mu.Unlock()
	aa.disconnect("")
	return nil
}

// ------------------------------------------------------------ task sessions

type taskGatewayKey struct{}

// withTaskGateway marks a call as coming from the agent gateway, the only
// caller that may drive an external task's conversation.
func withTaskGateway(ctx context.Context) context.Context {
	return context.WithValue(ctx, taskGatewayKey{}, true)
}

// isTaskConversation reports whether id belongs to an external task. Those do
// not trigger the owner's webhooks: a batch would flood the phone.
func (h *Host) isTaskConversation(id string) bool {
	m, ok := h.store.meta(id)
	return ok && m.TaskID != ""
}

var errTaskConversation = errors.New("这是外部 Agent 的任务会话，只能查看和处理权限请求")

// guardTaskConversation refuses to drive an external task's conversation from
// anywhere but the gateway.
func (h *Host) guardTaskConversation(ctx context.Context, id string) error {
	if !h.isTaskConversation(id) {
		return nil
	}
	if ok, _ := ctx.Value(taskGatewayKey{}).(bool); ok {
		return nil
	}
	return errTaskConversation
}

// guardTaskDelete keeps a task's conversation while its agent is still working.
func (h *Host) guardTaskDelete(id string) error {
	m, ok := h.store.meta(id)
	if !ok || m.TaskID == "" {
		return nil
	}
	h.liveMu.Lock()
	busy := h.sending[id]
	if l := h.lives[id]; l != nil && (l.state.Status == "running" || l.connecting != nil) {
		busy = true
	}
	h.liveMu.Unlock()
	if busy {
		return errors.New("外部任务还在运行，结束后才能删除")
	}
	return nil
}

// syncTaskAutoAllow pushes the current policy to every live task session.
func (h *Host) syncTaskAutoAllow() error {
	h.liveMu.Lock()
	ids := make([]string, 0, len(h.lives))
	for id := range h.lives {
		ids = append(ids, id)
	}
	h.liveMu.Unlock()
	sort.Strings(ids)
	failed := 0
	for _, id := range ids {
		m, ok := h.store.meta(id)
		if !ok || m.TaskID == "" {
			continue
		}
		if err := h.pushAutoAllow(id, m); err != nil {
			logf("setAutoAllow for task %s: %v", id, err)
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("策略已保存，但有 %d 个运行中的任务没有更新权限模式，请手动停止它们", failed)
	}
	return nil
}
