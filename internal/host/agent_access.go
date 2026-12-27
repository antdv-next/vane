package host

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	agentAccessFileName      = "agent_access.json"
	agentCredentialsFileName = "agent_credentials.json"

	agentPermissionPassthrough = "passthrough"
	agentPermissionAuto        = "auto"

	defaultAgentMaxConcurrentTasks  = 10
	defaultAgentMaxSubmitsPerMinute = 30
	maxAgentMaxConcurrentTasks      = 100
	maxAgentMaxSubmitsPerMinute     = 600

	agentTokenPrefix = "vane_at_"
)

type agentAccessDiskFile struct {
	Policy    AgentAccessPolicy `json:"policy"`
	UpdatedAt int64             `json:"updatedAt,omitempty"`
	Signature string            `json:"signature,omitempty"`
}

type agentCredentialRecord struct {
	CredentialID string `json:"credentialId"`
	Name         string `json:"name"`
	TokenHash    string `json:"tokenHash"`
	CreatedAt    int64  `json:"createdAt"`
	ExpiresAt    int64  `json:"expiresAt,omitempty"`
	RevokedAt    int64  `json:"revokedAt,omitempty"`
	LastUsedAt   int64  `json:"lastUsedAt,omitempty"`
	// Unverified marks a credential loaded from a tampered credentials file.
	// Unverified records can NEVER pass VerifyToken or IsCredentialActive until
	// explicitly confirmed by the owner in desktop GUI (ConfirmCredential), and
	// are persisted with Unverified=true so creating a new credential cannot
	// silently launder/re-sign them.
	Unverified bool `json:"unverified,omitempty"`
}

type agentCredentialsDiskFile struct {
	Credentials []agentCredentialRecord `json:"credentials"`
	UpdatedAt   int64                   `json:"updatedAt,omitempty"`
	Signature   string                  `json:"signature,omitempty"`
}

// AgentAccessManager owns the external Agent-to-Machine policy and credentials.
// Both agent_access.json and agent_credentials.json are read ONLY at startup;
// runtime state is authoritative in memory so local file edits cannot take
// effect while Vane is running. Management mutations are exclusively exposed
// through AgentAdmin (bound only in the desktop GUI process).
type AgentAccessManager struct {
	h        *Host
	polPath  string
	credPath string

	mu                       sync.Mutex
	closed                   bool
	policy                   AgentAccessPolicy
	creds                    map[string]*agentCredentialRecord
	policyTampered           bool
	policyTamperWarning      string
	credentialsTampered      bool
	credentialsTamperWarning string
	expiryTimers             map[string]*time.Timer

	onDisable          func()
	onRevokeCredential func(credentialID string)
}

func defaultAgentAccessPolicy() AgentAccessPolicy {
	return AgentAccessPolicy{
		Enabled:             false,
		AllowRoots:          []string{},
		AllowedAgentIDs:     []string{},
		PermissionMode:      agentPermissionPassthrough,
		MaxConcurrentTasks:  defaultAgentMaxConcurrentTasks,
		MaxSubmitsPerMinute: defaultAgentMaxSubmitsPerMinute,
	}
}

func newAgentAccessManager(h *Host) *AgentAccessManager {
	m := &AgentAccessManager{
		h:            h,
		polPath:      filepath.Join(h.opts.DataDir, agentAccessFileName),
		credPath:     filepath.Join(h.opts.DataDir, agentCredentialsFileName),
		policy:       defaultAgentAccessPolicy(),
		creds:        map[string]*agentCredentialRecord{},
		expiryTimers: map[string]*time.Timer{},
	}
	m.loadAtStartup()
	return m
}

// Close cancels all scheduled credential expiration timers.
func (m *AgentAccessManager) Close() {
	m.mu.Lock()
	m.closed = true
	for id, t := range m.expiryTimers {
		t.Stop()
		delete(m.expiryTimers, id)
	}
	m.mu.Unlock()
}

func (m *AgentAccessManager) isDesktopMode() bool {
	return m.h != nil && m.h.opts.Mode == "desktop"
}

func (m *AgentAccessManager) signBytes(domain string, payload []byte) string {
	if m.h == nil || m.h.remote == nil || len(m.h.remote.hostPriv) != ed25519.PrivateKeySize {
		return ""
	}
	msg := make([]byte, 0, len(domain)+1+len(payload))
	msg = append(msg, domain...)
	msg = append(msg, ':')
	msg = append(msg, payload...)
	return b64uEncode(ed25519.Sign(m.h.remote.hostPriv, msg))
}

func (m *AgentAccessManager) verifyBytes(domain string, payload []byte, sigB64 string) bool {
	if m.h == nil || m.h.remote == nil || len(m.h.remote.hostPub) != ed25519.PublicKeySize {
		return false
	}
	sig, err := b64uDecode(sigB64)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return false
	}
	msg := make([]byte, 0, len(domain)+1+len(payload))
	msg = append(msg, domain...)
	msg = append(msg, ':')
	msg = append(msg, payload...)
	return ed25519.Verify(m.h.remote.hostPub, msg, sig)
}

func canonicalPolicyPayload(p AgentAccessPolicy, updatedAt int64) []byte {
	b, _ := json.Marshal(struct {
		Policy    AgentAccessPolicy `json:"policy"`
		UpdatedAt int64             `json:"updatedAt,omitempty"`
	}{Policy: p, UpdatedAt: updatedAt})
	return b
}

func canonicalCredentialsPayload(creds []agentCredentialRecord, updatedAt int64) []byte {
	b, _ := json.Marshal(struct {
		Credentials []agentCredentialRecord `json:"credentials"`
		UpdatedAt   int64                   `json:"updatedAt,omitempty"`
	}{Credentials: creds, UpdatedAt: updatedAt})
	return b
}

func (m *AgentAccessManager) loadAtStartup() {
	if raw, err := os.ReadFile(m.polPath); err == nil {
		var df agentAccessDiskFile
		if uerr := json.Unmarshal(raw, &df); uerr != nil {
			m.policyTampered = true
			m.policyTamperWarning = "agent_access.json 解析失败，已自动停用 Agent 接入，请在设置页重新确认并保存策略"
			m.policy = defaultAgentAccessPolicy()
		} else {
			norm := normalizeLoadedPolicy(df.Policy)
			if df.Signature == "" || !m.verifyBytes("agent-access-policy", canonicalPolicyPayload(df.Policy, df.UpdatedAt), df.Signature) {
				m.policyTampered = true
				m.policyTamperWarning = "检测到 agent_access.json 与上次桌面界面写入不一致，已自动停用 Agent 接入，请核对策略后手动重新保存"
				norm.Enabled = false
			}
			m.policy = norm
		}
	}

	if raw, err := os.ReadFile(m.credPath); err == nil {
		var df agentCredentialsDiskFile
		if uerr := json.Unmarshal(raw, &df); uerr != nil {
			m.credentialsTampered = true
			m.credentialsTamperWarning = "agent_credentials.json 解析失败，已自动停用 Agent 接入，请点击「一键全部吊销」或重新清理凭证后开启"
			m.policy.Enabled = false
		} else {
			sigValid := df.Signature != "" && m.verifyBytes("agent-access-credentials", canonicalCredentialsPayload(df.Credentials, df.UpdatedAt), df.Signature)
			if !sigValid {
				m.credentialsTampered = true
				m.credentialsTamperWarning = "检测到 agent_credentials.json 与上次桌面界面写入不一致，已自动停用 Agent 接入；所有未验证凭证已隔离且禁止鉴权，请逐条确认或吊销"
				m.policy.Enabled = false
			}
			hasUnverified := false
			for _, rec := range df.Credentials {
				if strings.TrimSpace(rec.CredentialID) == "" || strings.TrimSpace(rec.TokenHash) == "" {
					continue
				}
				cp := rec
				if !sigValid && cp.RevokedAt == 0 {
					cp.Unverified = true
				}
				if cp.Unverified && cp.RevokedAt == 0 {
					hasUnverified = true
				}
				m.creds[cp.CredentialID] = &cp
			}
			if hasUnverified && !m.credentialsTampered {
				m.credentialsTampered = true
				m.credentialsTamperWarning = "存在尚未确认的可疑凭证（已隔离且禁止鉴权），请在凭证列表中逐条确认保留或吊销"
				m.policy.Enabled = false
			}
		}
	}

	nowMs := now()
	for id, rec := range m.creds {
		if rec != nil && rec.RevokedAt == 0 && !rec.Unverified && rec.ExpiresAt > 0 {
			m.armExpiryTimerLocked(id, rec.ExpiresAt, nowMs)
		}
	}
}

func (m *AgentAccessManager) armExpiryTimerLocked(credentialID string, expiresAtMs, nowMs int64) {
	if t, ok := m.expiryTimers[credentialID]; ok {
		t.Stop()
		delete(m.expiryTimers, credentialID)
	}
	if m.closed || expiresAtMs <= 0 {
		return
	}
	delay := time.Duration(expiresAtMs-nowMs) * time.Millisecond
	if delay <= 0 {
		delay = time.Millisecond
	}
	m.expiryTimers[credentialID] = time.AfterFunc(delay, func() {
		m.handleCredentialExpired(credentialID)
	})
}

func (m *AgentAccessManager) stopExpiryTimerLocked(credentialID string) {
	if t, ok := m.expiryTimers[credentialID]; ok {
		t.Stop()
		delete(m.expiryTimers, credentialID)
	}
}

func (m *AgentAccessManager) handleCredentialExpired(credentialID string) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	delete(m.expiryTimers, credentialID)
	rec := m.creds[credentialID]
	if rec == nil || rec.RevokedAt > 0 || rec.ExpiresAt == 0 {
		m.mu.Unlock()
		return
	}
	if nowMs := now(); nowMs < rec.ExpiresAt {
		// Clock skew / early monotonic firing: re-arm for the remaining wall-clock time.
		m.armExpiryTimerLocked(credentialID, rec.ExpiresAt, nowMs)
		m.mu.Unlock()
		return
	}
	onRevoke := m.onRevokeCredential
	m.mu.Unlock()

	if m.h != nil && m.h.remote != nil {
		m.h.remote.DisconnectAgentCredential(credentialID)
	}
	if onRevoke != nil {
		onRevoke(credentialID)
	}
}

func normalizeLoadedPolicy(p AgentAccessPolicy) AgentAccessPolicy {
	if p.AllowRoots == nil {
		p.AllowRoots = []string{}
	}
	if p.AllowedAgentIDs == nil {
		p.AllowedAgentIDs = []string{}
	}
	p.PermissionMode = strings.TrimSpace(p.PermissionMode)
	if p.PermissionMode == "" {
		p.PermissionMode = agentPermissionPassthrough
	}
	if p.MaxConcurrentTasks <= 0 {
		p.MaxConcurrentTasks = defaultAgentMaxConcurrentTasks
	}
	if p.MaxConcurrentTasks > maxAgentMaxConcurrentTasks {
		p.MaxConcurrentTasks = maxAgentMaxConcurrentTasks
	}
	if p.MaxSubmitsPerMinute <= 0 {
		p.MaxSubmitsPerMinute = defaultAgentMaxSubmitsPerMinute
	}
	if p.MaxSubmitsPerMinute > maxAgentMaxSubmitsPerMinute {
		p.MaxSubmitsPerMinute = maxAgentMaxSubmitsPerMinute
	}
	return p
}

// IsEnabled reports whether external Agent gateway connections are currently allowed.
// Phase 1 serve mode (Mode != "desktop") unconditionally ignores Enabled on disk.
func (m *AgentAccessManager) IsEnabled() bool {
	if !m.isDesktopMode() {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.policy.Enabled
}

// Policy returns a defensive copy of the current in-memory policy.
func (m *AgentAccessManager) Policy() AgentAccessPolicy {
	m.mu.Lock()
	defer m.mu.Unlock()
	return cloneAgentAccessPolicy(m.policy)
}

// PermissionMode returns the current in-memory permission mode string.
func (m *AgentAccessManager) PermissionMode() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.policy.PermissionMode
}

func cloneAgentAccessPolicy(p AgentAccessPolicy) AgentAccessPolicy {
	cp := p
	cp.AllowRoots = append([]string{}, p.AllowRoots...)
	if cp.AllowRoots == nil {
		cp.AllowRoots = []string{}
	}
	cp.AllowedAgentIDs = append([]string{}, p.AllowedAgentIDs...)
	if cp.AllowedAgentIDs == nil {
		cp.AllowedAgentIDs = []string{}
	}
	return cp
}

// SetLifecycleHooks wires task cancellation hooks (used by PR 2 TaskStore)
// invoked whenever Agent access is disabled or a credential is revoked/expired.
func (m *AgentAccessManager) SetLifecycleHooks(onDisable func(), onRevoke func(credentialID string)) {
	m.mu.Lock()
	m.onDisable = onDisable
	m.onRevokeCredential = onRevoke
	m.mu.Unlock()
}

func hashAgentToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// VerifyToken checks a bearer token in constant time against all active,
// verified (non-revoked, non-expired, non-unverified) credentials in memory.
func (m *AgentAccessManager) VerifyToken(token string) (string, bool) {
	if !m.IsEnabled() {
		return "", false
	}
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(token, agentTokenPrefix) || len(token) < len(agentTokenPrefix)+16 {
		return "", false
	}
	wantHash := hashAgentToken(token)
	wantBytes := []byte(wantHash)
	nowMs := now()

	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.policy.Enabled {
		return "", false
	}
	var matchedID string
	for id, rec := range m.creds {
		if rec == nil || rec.RevokedAt > 0 || rec.Unverified {
			continue
		}
		if rec.ExpiresAt > 0 && nowMs >= rec.ExpiresAt {
			continue
		}
		if len(rec.TokenHash) == len(wantBytes) &&
			subtle.ConstantTimeCompare([]byte(rec.TokenHash), wantBytes) == 1 {
			matchedID = id
		}
	}
	if matchedID == "" {
		return "", false
	}
	m.creds[matchedID].LastUsedAt = nowMs
	return matchedID, true
}

// IsCredentialActive verifies that credentialID still exists, is verified, is
// not revoked, is not expired, and Agent access is still enabled.
func (m *AgentAccessManager) IsCredentialActive(credentialID string) bool {
	if !m.IsEnabled() || strings.TrimSpace(credentialID) == "" {
		return false
	}
	nowMs := now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.policy.Enabled {
		return false
	}
	rec, ok := m.creds[credentialID]
	if !ok || rec == nil || rec.RevokedAt > 0 || rec.Unverified {
		return false
	}
	if rec.ExpiresAt > 0 && nowMs >= rec.ExpiresAt {
		return false
	}
	return true
}

// ValidatePermissionMode checks that mode is strictly "passthrough" or "auto".
func ValidatePermissionMode(mode string) error {
	switch strings.TrimSpace(mode) {
	case agentPermissionPassthrough, agentPermissionAuto:
		return nil
	default:
		return fmt.Errorf("不支持的权限模式 %q：Phase 1 仅支持 passthrough 或 auto", mode)
	}
}

// ValidateAgentAllowed checks that agentID is permitted under the current policy
// and permission mode. Pi / Oh My Pi cannot emit ACP permission requests and
// are therefore rejected under passthrough mode.
func (m *AgentAccessManager) ValidateAgentAllowed(agentID string) error {
	p := m.Policy()
	if err := ValidatePermissionMode(p.PermissionMode); err != nil {
		return err
	}
	id := strings.TrimSpace(agentID)
	if id == "" {
		return errors.New("agentId 不能为空")
	}
	allowed := false
	for _, a := range p.AllowedAgentIDs {
		if a == id {
			allowed = true
			break
		}
	}
	if !allowed {
		return fmt.Errorf("Agent %q 不在允许列表中", id)
	}
	if p.PermissionMode != agentPermissionAuto && isPiAgentID(id) {
		return fmt.Errorf("Agent %q 不支持权限请求确认，passthrough 模式下已拒绝（仅 auto 模式允许）", id)
	}
	return nil
}

// ValidateCwd checks that cwd exists, resolves symlinks & Windows junctions,
// rejects UNC/network paths, is inside AllowRoots, and does not overlap Vane's
// own DataDir.
func (m *AgentAccessManager) ValidateCwd(cwd string) (string, error) {
	p := m.Policy()
	resolved, err := resolveRealDir(cwd)
	if err != nil {
		return "", fmt.Errorf("工作目录无效：%w", err)
	}
	if err := m.rejectDataDirOverlap(resolved); err != nil {
		return "", err
	}
	if len(p.AllowRoots) == 0 {
		return "", errors.New("未配置允许的工作目录白名单（AllowRoots）")
	}
	for _, root := range p.AllowRoots {
		realRoot, rerr := resolveRealDir(root)
		if rerr != nil {
			continue
		}
		if pathWithinDir(resolved, realRoot) {
			return resolved, nil
		}
	}
	return "", fmt.Errorf("工作目录 %s 不在允许的白名单范围内", resolved)
}

// rejectDataDirOverlap prevents AllowRoots or task cwds from covering or
// entering Vane's own DataDir (which houses agent_access.json,
// agent_credentials.json, remote.json, settings.json).
func (m *AgentAccessManager) rejectDataDirOverlap(realDir string) error {
	if m.h == nil || strings.TrimSpace(m.h.opts.DataDir) == "" {
		return nil
	}
	dataResolved, err := resolveRealDir(m.h.opts.DataDir)
	if err != nil {
		dataAbs, aerr := filepath.Abs(m.h.opts.DataDir)
		if aerr != nil {
			return nil
		}
		dataResolved = filepath.Clean(dataAbs)
	}
	if pathWithinDir(realDir, dataResolved) || pathWithinDir(dataResolved, realDir) {
		return fmt.Errorf("目录 %s 覆盖或位于 Vane 数据目录内，已拒绝以保护本地配置与凭证", realDir)
	}
	return nil
}

func (m *AgentAccessManager) hasUnverifiedCredentialsLocked() bool {
	for _, rec := range m.creds {
		if rec != nil && rec.Unverified && rec.RevokedAt == 0 {
			return true
		}
	}
	return false
}

func (m *AgentAccessManager) savePolicyLocked() error {
	ts := now()
	cp := cloneAgentAccessPolicy(m.policy)
	df := agentAccessDiskFile{
		Policy:    cp,
		UpdatedAt: ts,
		Signature: m.signBytes("agent-access-policy", canonicalPolicyPayload(cp, ts)),
	}
	b, err := json.MarshalIndent(df, "", "  ")
	if err != nil {
		return err
	}
	_ = os.MkdirAll(filepath.Dir(m.polPath), 0o755)
	return writeAtomicMode(m.polPath, b, 0o600)
}

func (m *AgentAccessManager) sortedCredentialsLocked() []agentCredentialRecord {
	out := make([]agentCredentialRecord, 0, len(m.creds))
	for _, rec := range m.creds {
		if rec != nil {
			out = append(out, *rec)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].CredentialID < out[j].CredentialID
	})
	return out
}

func (m *AgentAccessManager) saveCredentialsLocked() error {
	ts := now()
	recs := m.sortedCredentialsLocked()
	df := agentCredentialsDiskFile{
		Credentials: recs,
		UpdatedAt:   ts,
		Signature:   m.signBytes("agent-access-credentials", canonicalCredentialsPayload(recs, ts)),
	}
	b, err := json.MarshalIndent(df, "", "  ")
	if err != nil {
		return err
	}
	_ = os.MkdirAll(filepath.Dir(m.credPath), 0o755)
	return writeAtomicMode(m.credPath, b, 0o600)
}

func (m *AgentAccessManager) status() AgentAccessStatus {
	var endpoints []RemoteEndpoint
	remoteEnabled := false
	remoteRunning := false
	hostPub := ""
	deviceID := ""
	activeConns := 0
	if m.h != nil && m.h.remote != nil {
		rs := m.h.remote.Status()
		endpoints = rs.Endpoints
		remoteEnabled = rs.Enabled
		remoteRunning = rs.Running
		hostPub = rs.HostPubKey
		deviceID = rs.DeviceID
		activeConns = m.h.remote.AgentSessionCount()
	}
	if endpoints == nil {
		endpoints = []RemoteEndpoint{}
	}

	nowMs := now()
	m.mu.Lock()
	pol := cloneAgentAccessPolicy(m.policy)
	if !m.isDesktopMode() {
		pol.Enabled = false
	}
	recs := m.sortedCredentialsLocked()
	polWarn := m.policyTamperWarning
	credWarn := m.credentialsTamperWarning
	m.mu.Unlock()

	var combined []string
	if polWarn != "" {
		combined = append(combined, polWarn)
	}
	if credWarn != "" {
		combined = append(combined, credWarn)
	}

	views := make([]AgentCredentialView, 0, len(recs))
	for _, rec := range recs {
		status := "active"
		switch {
		case rec.RevokedAt > 0:
			status = "revoked"
		case rec.Unverified:
			status = "unverified"
		case rec.ExpiresAt > 0 && nowMs >= rec.ExpiresAt:
			status = "expired"
		}
		views = append(views, AgentCredentialView{
			CredentialID: rec.CredentialID,
			Name:         rec.Name,
			CreatedAt:    rec.CreatedAt,
			ExpiresAt:    rec.ExpiresAt,
			RevokedAt:    rec.RevokedAt,
			LastUsedAt:   rec.LastUsedAt,
			Status:       status,
		})
	}

	return AgentAccessStatus{
		Policy:                   pol,
		Credentials:              views,
		RemoteEnabled:            remoteEnabled,
		RemoteRunning:            remoteRunning,
		HostPubKey:               hostPub,
		DeviceID:                 deviceID,
		Endpoints:                endpoints,
		ActiveConnections:        activeConns,
		DesktopOnly:              !m.isDesktopMode(),
		TamperWarning:            strings.Join(combined, "；"),
		PolicyTamperWarning:      polWarn,
		CredentialsTamperWarning: credWarn,
	}
}

func (m *AgentAccessManager) syncLiveTaskAutoAllow() {
	if m.h == nil {
		return
	}
	m.h.liveMu.Lock()
	ids := make([]string, 0, len(m.h.lives))
	for id := range m.h.lives {
		ids = append(ids, id)
	}
	m.h.liveMu.Unlock()
	for _, id := range ids {
		meta, ok := m.h.store.meta(id)
		if !ok || meta.TaskID == "" {
			continue
		}
		m.h.syncAutoAllowForConversation(id)
	}
}

// --------------------------------------------------------------- AgentAdmin
// AgentAdmin is intentionally a separate type from host.API so it is NEVER
// registered in serve.go's methodTable (/api/call/*) and NEVER reachable from
// RemoteManager.handleRemoteRPC. It is bound exclusively in desktop() via
// mygo.BindAs("AgentAdmin", host.NewAgentAdmin(h)).

type AgentAdmin struct {
	h *Host
}

// NewAgentAdmin returns the desktop-only administration surface for Agent Access.
func NewAgentAdmin(h *Host) *AgentAdmin {
	return &AgentAdmin{h: h}
}

func (a *AgentAdmin) requireDesktop() (*AgentAccessManager, error) {
	if a == nil || a.h == nil || a.h.agentAccess == nil {
		return nil, errors.New("Agent 接入管理器未初始化")
	}
	if !a.h.agentAccess.isDesktopMode() {
		return nil, errors.New("Phase 1 仅支持在本地桌面端管理 Agent 接入策略与凭证")
	}
	return a.h.agentAccess, nil
}

// Status returns the current policy, credentials (without token hashes), and
// connection info for the desktop Settings → Agent Access pane.
func (a *AgentAdmin) Status() (AgentAccessStatus, error) {
	m, err := a.requireDesktop()
	if err != nil {
		return AgentAccessStatus{}, err
	}
	return m.status(), nil
}

// SavePolicy validates and persists agent_access.json, optionally enabling
// Remote Control in one click when enabling Agent Access.
func (a *AgentAdmin) SavePolicy(policy AgentAccessPolicy, enableRemote bool) (AgentAccessStatus, error) {
	m, err := a.requireDesktop()
	if err != nil {
		return AgentAccessStatus{}, err
	}
	mode := strings.TrimSpace(policy.PermissionMode)
	if mode == "" {
		mode = agentPermissionPassthrough
	}
	if err := ValidatePermissionMode(mode); err != nil {
		return AgentAccessStatus{}, err
	}
	if policy.MaxConcurrentTasks <= 0 {
		policy.MaxConcurrentTasks = defaultAgentMaxConcurrentTasks
	}
	if policy.MaxConcurrentTasks > maxAgentMaxConcurrentTasks {
		return AgentAccessStatus{}, fmt.Errorf("最大并发任务数不能超过 %d", maxAgentMaxConcurrentTasks)
	}
	if policy.MaxSubmitsPerMinute <= 0 {
		policy.MaxSubmitsPerMinute = defaultAgentMaxSubmitsPerMinute
	}
	if policy.MaxSubmitsPerMinute > maxAgentMaxSubmitsPerMinute {
		return AgentAccessStatus{}, fmt.Errorf("每分钟提交上限不能超过 %d", maxAgentMaxSubmitsPerMinute)
	}

	seenRoots := map[string]bool{}
	cleanRoots := make([]string, 0, len(policy.AllowRoots))
	for _, raw := range policy.AllowRoots {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		realRoot, rerr := resolveRealDir(trimmed)
		if rerr != nil {
			return AgentAccessStatus{}, fmt.Errorf("允许目录 %q 无效：%w", trimmed, rerr)
		}
		if oerr := m.rejectDataDirOverlap(realRoot); oerr != nil {
			return AgentAccessStatus{}, oerr
		}
		if !seenRoots[realRoot] {
			seenRoots[realRoot] = true
			cleanRoots = append(cleanRoots, realRoot)
		}
	}

	seenAgents := map[string]bool{}
	cleanAgents := make([]string, 0, len(policy.AllowedAgentIDs))
	for _, raw := range policy.AllowedAgentIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seenAgents[id] {
			continue
		}
		seenAgents[id] = true
		cleanAgents = append(cleanAgents, id)
	}

	next := AgentAccessPolicy{
		Enabled:             policy.Enabled,
		AllowRoots:          cleanRoots,
		AllowedAgentIDs:     cleanAgents,
		PermissionMode:      mode,
		MaxConcurrentTasks:  policy.MaxConcurrentTasks,
		MaxSubmitsPerMinute: policy.MaxSubmitsPerMinute,
	}

	m.mu.Lock()
	if next.Enabled && (m.credentialsTampered || m.hasUnverifiedCredentialsLocked()) {
		m.mu.Unlock()
		return AgentAccessStatus{}, errors.New("检测到凭证文件存在未确认的异常变更，请先在凭证列表中逐条确认保留或吊销可疑凭证（或一键全部吊销）后再开启接入")
	}
	wasEnabled := m.policy.Enabled
	prevMode := m.policy.PermissionMode
	m.policy = next
	m.policyTampered = false
	m.policyTamperWarning = ""
	saveErr := m.savePolicyLocked()
	onDisable := m.onDisable
	m.mu.Unlock()

	// Always enforce runtime teardown BEFORE surfacing any disk write failure so
	// disabling Agent Access immediately disconnects active sessions & cancels tasks.
	if wasEnabled && !next.Enabled {
		if a.h.remote != nil {
			a.h.remote.DisconnectAllAgentSessions()
		}
		if onDisable != nil {
			onDisable()
		}
	}
	if prevMode != next.PermissionMode {
		m.syncLiveTaskAutoAllow()
	}

	if saveErr != nil {
		return m.status(), fmt.Errorf("策略已在内存中生效，但写入磁盘失败（重启后可能恢复）：%w", saveErr)
	}

	if enableRemote && next.Enabled {
		if _, err := a.h.ConfigureRemote(func(rs *RemoteSettings) {
			rs.Enabled = true
		}); err != nil {
			return AgentAccessStatus{}, err
		}
	}

	return m.status(), nil
}

// CreateCredential generates a high-entropy token (returned ONCE in plaintext),
// persists only its SHA-256 hash in agent_credentials.json, and returns the
// host public key & connection endpoints for MCP client setup.
//
// Creating a new credential NEVER clears credentialsTampered and NEVER promotes
// quarantined Unverified records into verified credentials.
func (a *AgentAdmin) CreateCredential(name string, ttlHours int) (AgentCredentialCreateResult, error) {
	m, err := a.requireDesktop()
	if err != nil {
		return AgentCredentialCreateResult{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return AgentCredentialCreateResult{}, errors.New("请填写凭证名称")
	}
	if ttlHours < 0 {
		return AgentCredentialCreateResult{}, errors.New("过期时间不能为负数")
	}

	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return AgentCredentialCreateResult{}, fmt.Errorf("生成随机凭证失败：%w", err)
	}
	token := agentTokenPrefix + b64uEncode(secret)
	createdAt := now()
	var expiresAt int64
	if ttlHours > 0 {
		expiresAt = createdAt + int64(ttlHours)*int64(time.Hour/time.Millisecond)
	}
	rec := &agentCredentialRecord{
		CredentialID: "cred_" + newID(),
		Name:         name,
		TokenHash:    hashAgentToken(token),
		CreatedAt:    createdAt,
		ExpiresAt:    expiresAt,
		Unverified:   false,
	}

	m.mu.Lock()
	m.creds[rec.CredentialID] = rec
	if expiresAt > 0 {
		m.armExpiryTimerLocked(rec.CredentialID, expiresAt, createdAt)
	}
	saveErr := m.saveCredentialsLocked()
	m.mu.Unlock()
	if saveErr != nil {
		return AgentCredentialCreateResult{}, saveErr
	}

	st := m.status()
	view := AgentCredentialView{
		CredentialID: rec.CredentialID,
		Name:         rec.Name,
		CreatedAt:    rec.CreatedAt,
		ExpiresAt:    rec.ExpiresAt,
		Status:       "active",
	}
	return AgentCredentialCreateResult{
		Credential: view,
		Token:      token,
		HostPubKey: st.HostPubKey,
		DeviceID:   st.DeviceID,
		Endpoints:  st.Endpoints,
	}, nil
}

// ConfirmCredential explicitly approves a quarantined (unverified) credential
// loaded from a tampered agent_credentials.json. Once all quarantined entries
// are resolved (confirmed or revoked), the credentials tamper warning clears
// and agent_credentials.json is re-signed cleanly.
func (a *AgentAdmin) ConfirmCredential(credentialID string) (AgentAccessStatus, error) {
	m, err := a.requireDesktop()
	if err != nil {
		return AgentAccessStatus{}, err
	}
	id := strings.TrimSpace(credentialID)
	nowMs := now()
	m.mu.Lock()
	rec, ok := m.creds[id]
	if !ok || rec == nil {
		m.mu.Unlock()
		return AgentAccessStatus{}, errors.New("凭证不存在")
	}
	if rec.RevokedAt > 0 {
		m.mu.Unlock()
		return AgentAccessStatus{}, errors.New("已吊销的凭证不能重新确认")
	}
	rec.Unverified = false
	if rec.ExpiresAt > 0 {
		m.armExpiryTimerLocked(id, rec.ExpiresAt, nowMs)
	}
	if !m.hasUnverifiedCredentialsLocked() {
		m.credentialsTampered = false
		m.credentialsTamperWarning = ""
	}
	saveErr := m.saveCredentialsLocked()
	m.mu.Unlock()
	if saveErr != nil {
		return m.status(), fmt.Errorf("凭证已在内存中确认，但写入磁盘失败：%w", saveErr)
	}
	return m.status(), nil
}

// RevokeCredential revokes one credential, immediately disconnects all live
// agent sessions bound to it, and cancels any running external tasks under it.
func (a *AgentAdmin) RevokeCredential(credentialID string) (AgentAccessStatus, error) {
	m, err := a.requireDesktop()
	if err != nil {
		return AgentAccessStatus{}, err
	}
	id := strings.TrimSpace(credentialID)
	m.mu.Lock()
	rec, ok := m.creds[id]
	if !ok || rec == nil {
		m.mu.Unlock()
		return AgentAccessStatus{}, errors.New("凭证不存在")
	}
	if rec.RevokedAt == 0 {
		rec.RevokedAt = now()
	}
	rec.Unverified = false
	m.stopExpiryTimerLocked(id)
	if !m.hasUnverifiedCredentialsLocked() {
		m.credentialsTampered = false
		m.credentialsTamperWarning = ""
	}
	saveErr := m.saveCredentialsLocked()
	onRevoke := m.onRevokeCredential
	m.mu.Unlock()

	// Always disconnect & cancel tasks BEFORE returning any disk write error.
	if a.h.remote != nil {
		a.h.remote.DisconnectAgentCredential(id)
	}
	if onRevoke != nil {
		onRevoke(id)
	}
	if saveErr != nil {
		return m.status(), fmt.Errorf("凭证已在内存中吊销并断开连接，但写入磁盘失败（重启后可能恢复）：%w", saveErr)
	}
	return m.status(), nil
}

// RevokeAllCredentials revokes every active/unverified credential, immediately
// disconnects all live agent sessions, and cancels all running external tasks.
// Does NOT clear policyTamperWarning if agent_access.json was tampered.
func (a *AgentAdmin) RevokeAllCredentials() (AgentAccessStatus, error) {
	m, err := a.requireDesktop()
	if err != nil {
		return AgentAccessStatus{}, err
	}
	ts := now()
	m.mu.Lock()
	for id, rec := range m.creds {
		if rec != nil {
			if rec.RevokedAt == 0 {
				rec.RevokedAt = ts
			}
			rec.Unverified = false
		}
		m.stopExpiryTimerLocked(id)
	}
	m.credentialsTampered = false
	m.credentialsTamperWarning = ""
	saveErr := m.saveCredentialsLocked()
	onDisable := m.onDisable
	m.mu.Unlock()

	// Always disconnect & cancel tasks BEFORE returning any disk write error.
	if a.h.remote != nil {
		a.h.remote.DisconnectAllAgentSessions()
	}
	if onDisable != nil {
		onDisable()
	}
	if saveErr != nil {
		return m.status(), fmt.Errorf("全部凭证已在内存中吊销并断开连接，但写入磁盘失败（重启后可能恢复）：%w", saveErr)
	}
	return m.status(), nil
}
