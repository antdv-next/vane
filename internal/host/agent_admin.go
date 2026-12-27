package host

import (
	"errors"
	"sort"
)

// AgentAdmin manages external agent access. It is bound only inside the desktop
// app and is deliberately separate from API: everything on API is reachable
// through /api/call/* and, mostly, by remote clients.
type AgentAdmin struct{ h *Host }

// NewAgentAdmin returns the desktop-only management surface.
func NewAgentAdmin(h *Host) *AgentAdmin { return &AgentAdmin{h: h} }

// AgentCredentialInfo describes a credential without its token or hash.
type AgentCredentialInfo struct {
	CredentialID string `json:"credentialId"`
	Name         string `json:"name"`
	CreatedAt    int64  `json:"createdAt"`
	ExpiresAt    int64  `json:"expiresAt,omitempty"`
	RevokedAt    int64  `json:"revokedAt,omitempty"`
	// Connections is how many agent connections use it right now.
	Connections int `json:"connections"`
}

// AgentAccessStatus is everything the settings page shows.
type AgentAccessStatus struct {
	Policy      AgentAccessPolicy     `json:"policy"`
	Credentials []AgentCredentialInfo `json:"credentials"`
	// NeedsReview is set when the stored files were changed outside this page.
	NeedsReview   bool             `json:"needsReview"`
	RemoteEnabled bool             `json:"remoteEnabled"`
	HostPubKey    string           `json:"hostPubKey"`
	Endpoints     []RemoteEndpoint `json:"endpoints"`
	// FullAccessAgentIDs never ask for permission, so they need "auto".
	FullAccessAgentIDs []string `json:"fullAccessAgentIds"`
}

// CreatedAgentCredential carries the token, which is shown exactly once.
type CreatedAgentCredential struct {
	Token      string              `json:"token"`
	Credential AgentCredentialInfo `json:"credential"`
	HostPubKey string              `json:"hostPubKey"`
	Endpoints  []RemoteEndpoint    `json:"endpoints"`
}

func (a *AgentAdmin) access() (*agentAccess, error) {
	if a.h == nil || a.h.agentAccess == nil || !a.h.agentAccess.available {
		return nil, errors.New("Agent 接入仅支持在本机桌面端管理")
	}
	return a.h.agentAccess, nil
}

func credentialInfo(c agentCredential, connections int) AgentCredentialInfo {
	return AgentCredentialInfo{
		CredentialID: c.CredentialID,
		Name:         c.Name,
		CreatedAt:    c.CreatedAt,
		ExpiresAt:    c.ExpiresAt,
		RevokedAt:    c.RevokedAt,
		Connections:  connections,
	}
}

func (a *AgentAdmin) status(aa *agentAccess) AgentAccessStatus {
	endpoints, _ := a.h.remote.discoverEndpoints()
	if endpoints == nil {
		endpoints = []RemoteEndpoint{}
	}
	st := AgentAccessStatus{
		RemoteEnabled:      a.h.remote.IsEnabled(),
		HostPubKey:         a.h.remote.hostPubB64,
		Endpoints:          endpoints,
		FullAccessAgentIDs: append([]string{}, piAgentIDs...),
	}
	aa.mu.Lock()
	defer aa.mu.Unlock()
	online := map[string]int{}
	for _, s := range aa.sessions {
		online[s.credentialID]++
	}
	st.Policy = cloneAgentAccessPolicy(aa.policy)
	st.NeedsReview = aa.needsReview
	st.Credentials = make([]AgentCredentialInfo, 0, len(aa.credentials))
	for _, c := range aa.credentials {
		st.Credentials = append(st.Credentials, credentialInfo(c, online[c.CredentialID]))
	}
	sort.SliceStable(st.Credentials, func(i, j int) bool {
		return st.Credentials[i].CreatedAt > st.Credentials[j].CreatedAt
	})
	return st
}

// Status returns the policy, the credentials and how to reach this machine.
func (a *AgentAdmin) Status() (AgentAccessStatus, error) {
	aa, err := a.access()
	if err != nil {
		return AgentAccessStatus{}, err
	}
	return a.status(aa), nil
}

// SavePolicy stores the policy and applies it to every agent connection.
func (a *AgentAdmin) SavePolicy(p AgentAccessPolicy) (AgentAccessStatus, error) {
	aa, err := a.access()
	if err != nil {
		return AgentAccessStatus{}, err
	}
	if err := aa.savePolicy(p); err != nil {
		return AgentAccessStatus{}, err
	}
	return a.status(aa), nil
}

// EnableRemote turns on remote control, whose listener and relay agents use.
func (a *AgentAdmin) EnableRemote() (AgentAccessStatus, error) {
	aa, err := a.access()
	if err != nil {
		return AgentAccessStatus{}, err
	}
	if _, err := a.h.ConfigureRemote(func(rs *RemoteSettings) { rs.Enabled = true }); err != nil {
		return AgentAccessStatus{}, err
	}
	return a.status(aa), nil
}

// CreateCredential issues a token. expiresAt is in Unix milliseconds, 0 for never.
func (a *AgentAdmin) CreateCredential(name string, expiresAt int64) (CreatedAgentCredential, error) {
	aa, err := a.access()
	if err != nil {
		return CreatedAgentCredential{}, err
	}
	token, cred, err := aa.createCredential(name, expiresAt)
	if err != nil {
		return CreatedAgentCredential{}, err
	}
	st := a.status(aa)
	return CreatedAgentCredential{
		Token:      token,
		Credential: credentialInfo(cred, 0),
		HostPubKey: st.HostPubKey,
		Endpoints:  st.Endpoints,
	}, nil
}

// RevokeCredential revokes one credential and drops its connections.
func (a *AgentAdmin) RevokeCredential(credentialID string) (AgentAccessStatus, error) {
	aa, err := a.access()
	if err != nil {
		return AgentAccessStatus{}, err
	}
	if credentialID == "" {
		return AgentAccessStatus{}, errors.New("凭证不存在")
	}
	if err := aa.revoke(credentialID); err != nil {
		return AgentAccessStatus{}, err
	}
	return a.status(aa), nil
}

// RevokeAll revokes every credential and drops every agent connection.
func (a *AgentAdmin) RevokeAll() (AgentAccessStatus, error) {
	aa, err := a.access()
	if err != nil {
		return AgentAccessStatus{}, err
	}
	if err := aa.revoke(""); err != nil {
		return AgentAccessStatus{}, err
	}
	return a.status(aa), nil
}

// ConfirmReview accepts externally changed files; access stays off until enabled.
func (a *AgentAdmin) ConfirmReview() (AgentAccessStatus, error) {
	aa, err := a.access()
	if err != nil {
		return AgentAccessStatus{}, err
	}
	if err := aa.confirmReview(); err != nil {
		return AgentAccessStatus{}, err
	}
	return a.status(aa), nil
}

// ResetAccess discards the policy and every credential.
func (a *AgentAdmin) ResetAccess() (AgentAccessStatus, error) {
	aa, err := a.access()
	if err != nil {
		return AgentAccessStatus{}, err
	}
	if err := aa.resetReview(); err != nil {
		return AgentAccessStatus{}, err
	}
	return a.status(aa), nil
}
