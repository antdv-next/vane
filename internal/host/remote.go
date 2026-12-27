package host

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/websocket"

	"github.com/antdv-next/x-chat/internal/webdist"
)

const (
	defaultRemoteListenAddr = "0.0.0.0:4319"
	defaultRemoteWebAppURL  = "https://antdv-next.github.io/vane/app"
	remotePairTTL           = 5 * time.Minute
	remotePairMaxFailures   = 5
	remotePairBlockDuration = time.Minute
	remoteApproveTimeout    = 2 * time.Minute
	remoteMaxBlobBytes      = 16 << 20 // 16 MiB
	remoteBlobChunkBytes    = 192 * 1024

	// External Agent gateway handshake bounds (independent from human remote pool).
	defaultAgentMaxUnauthConns  = 32
	agentAuthTimeout            = 10 * time.Second
	agentPreAuthMaxPayloadBytes = 16 << 10 // 16 KiB before token auth succeeds
)

// agentAuthFailureDelay holds a failed unauthenticated connection briefly
// inside its unauth concurrency slot before closing, throttling resource burn
// without any global lockout that an anonymous attacker could abuse to DoS
// legitimate token holders.
var agentAuthFailureDelay = time.Second

// remoteSessionReadTimeout closes half-open WebSockets that stop sending
// application frames or client keepalive pings (sent every 20s).
var remoteSessionReadTimeout = 90 * time.Second

type remoteStateFile struct {
	DeviceID          string             `json:"deviceId"`
	HostPrivKey       string             `json:"hostPrivKey"`
	AuthorizedClients []AuthorizedClient `json:"authorizedClients"`
}

type pendingPairEntry struct {
	info PendingPair
	ch   chan bool
}

type activePairEntry struct {
	code      string
	normCode  string
	expiresAt time.Time
}

// pairFailure throttles one client fingerprint that keeps submitting a wrong
// pairing code. The active code itself is never invalidated: doing so handed
// anyone who could reach the socket an unauthenticated way to cancel the
// operator's code, and a client retrying a stale code would burn attempts
// against whichever code happened to be active.
type pairFailure struct {
	failures     int
	blockedUntil time.Time
	seen         time.Time
}

type remoteSession struct {
	id           string
	pubKey       string
	credentialID string // non-empty ONLY for authenticated external agent sessions
	isAgent      bool
	ws           *websocket.Conn
	cipher       *e2eeCipher
	outCh        chan []byte
	done         chan struct{}
	closeOnce    sync.Once
	cancelFunc   context.CancelFunc
}

func (s *remoteSession) close() {
	s.closeOnce.Do(func() {
		if s.cancelFunc != nil {
			s.cancelFunc()
		}
		close(s.done)
		_ = s.ws.Close()
	})
}

// enqueue sends a plaintext JSON payload to the single writer goroutine.
// If dropIfFull is true (used for live pushes), slow clients are dropped cleanly.
func (s *remoteSession) enqueue(ctx context.Context, payload []byte, dropIfFull bool) bool {
	if dropIfFull {
		select {
		case <-s.done:
			return false
		case s.outCh <- payload:
			return true
		default:
			s.close()
			return false
		}
	}
	select {
	case <-s.done:
		return false
	case <-ctx.Done():
		return false
	case s.outCh <- payload:
		return true
	}
}

// RemoteManager owns the host's E2EE identity, authorized remote clients,
// pairing sessions, local WS listener, optional cloudflared tunnel, and outbound relay.
type RemoteManager struct {
	h          *Host
	statePath  string
	deviceID   string
	hostPriv   ed25519.PrivateKey
	hostPub    ed25519.PublicKey
	hostPubB64 string
	hostFP     string

	mu             sync.Mutex
	enabled        bool
	running        bool
	lastErr        string
	listenAddr     string
	actualAddr     string
	srv            *http.Server
	authorized     map[string]*AuthorizedClient // keyed by base64url pubKey
	pendingPairs   map[string]*pendingPairEntry
	activePair     *activePairEntry
	pairFailures   map[string]*pairFailure // keyed by client fingerprint
	sessions       map[string]*remoteSession
	activeSessions atomic.Int32
	// agentSessions holds authenticated external Agent connections completely
	// isolated from human remote sessions (never receives Push, never enters
	// handleRemoteRPC or blob_req).
	agentSessions       map[string]*remoteSession
	unauthAgentConns    atomic.Int32
	maxUnauthAgentConns int32
	calls               map[string]method
	tunnelStatus        string // off | starting | running | error
	tunnelURL           string
	tunnelErr           string
	tunnelCmd           *exec.Cmd
	tunnelCancel        context.CancelFunc
	relayStatus         string // off | connecting | connected | error
	relayErr            string
	relayCancel         context.CancelFunc
	relayConfig         string
	relayGen            uint64
	closed              bool
}

func newRemoteManager(h *Host) *RemoteManager {
	rm := &RemoteManager{
		h:                   h,
		statePath:           filepath.Join(h.opts.DataDir, "remote.json"),
		authorized:          map[string]*AuthorizedClient{},
		pendingPairs:        map[string]*pendingPairEntry{},
		pairFailures:        map[string]*pairFailure{},
		sessions:            map[string]*remoteSession{},
		agentSessions:       map[string]*remoteSession{},
		maxUnauthAgentConns: defaultAgentMaxUnauthConns,
		tunnelStatus:        "off",
		relayStatus:         "off",
	}
	rm.loadOrInitState()
	rm.calls = methodTable(NewAPI(h))
	return rm
}

func (rm *RemoteManager) loadOrInitState() {
	var sf remoteStateFile
	if b, err := os.ReadFile(rm.statePath); err == nil {
		_ = json.Unmarshal(b, &sf)
	}
	dirty := false
	var priv ed25519.PrivateKey
	if sf.HostPrivKey != "" {
		if raw, err := b64uDecode(sf.HostPrivKey); err == nil && len(raw) == ed25519.PrivateKeySize {
			priv = ed25519.PrivateKey(raw)
		}
	}
	if len(priv) != ed25519.PrivateKeySize {
		_, genPriv, err := ed25519.GenerateKey(rand.Reader)
		if err == nil {
			priv = genPriv
			sf.HostPrivKey = b64uEncode(priv)
			dirty = true
		}
	}
	rm.hostPriv = priv
	if len(priv) == ed25519.PrivateKeySize {
		rm.hostPub = priv.Public().(ed25519.PublicKey)
		rm.hostPubB64 = b64uEncode(rm.hostPub)
		rm.hostFP = remoteFingerprint(rm.hostPub)
		derivedID := remoteDeviceID(rm.hostPub)
		if sf.DeviceID != derivedID {
			sf.DeviceID = derivedID
			dirty = true
		}
	}
	rm.deviceID = sf.DeviceID
	for _, c := range sf.AuthorizedClients {
		if c.PubKey == "" {
			continue
		}
		cp := c
		cp.Online = false
		rm.authorized[cp.PubKey] = &cp
	}
	if dirty {
		rm.saveStateLocked()
	}
}

func (rm *RemoteManager) saveStateLocked() {
	clients := make([]AuthorizedClient, 0, len(rm.authorized))
	for _, c := range rm.authorized {
		cp := *c
		cp.Online = false
		clients = append(clients, cp)
	}
	sort.Slice(clients, func(i, j int) bool { return clients[i].PairedAt > clients[j].PairedAt })
	sf := remoteStateFile{
		DeviceID:          rm.deviceID,
		HostPrivKey:       b64uEncode(rm.hostPriv),
		AuthorizedClients: clients,
	}
	b, err := json.MarshalIndent(sf, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(rm.statePath), 0o755)
	_ = writeAtomicMode(rm.statePath, b, 0o600)
}

func (rm *RemoteManager) deviceName() string {
	s := rm.h.getSettings().Remote
	if name := strings.TrimSpace(s.DeviceName); name != "" {
		return name
	}
	if hn, err := os.Hostname(); err == nil && strings.TrimSpace(hn) != "" {
		return strings.TrimSuffix(strings.TrimSpace(hn), ".local")
	}
	return "x-chat-" + rm.deviceID[:6]
}

// IsEnabled reports whether remote control is currently enabled and the manager is open.
func (rm *RemoteManager) IsEnabled() bool {
	rm.mu.Lock()
	enabled := rm.enabled && !rm.closed
	rm.mu.Unlock()
	return enabled
}

// ApplySettings reconciles the listener, cloudflared tunnel, and outbound relay
// with the current Settings.Remote configuration.
func (rm *RemoteManager) ApplySettings(s RemoteSettings) {
	rm.mu.Lock()
	if rm.closed {
		rm.mu.Unlock()
		return
	}
	rm.enabled = s.Enabled
	wantAddr := strings.TrimSpace(s.ListenAddr)
	if wantAddr == "" {
		wantAddr = defaultRemoteListenAddr
	}
	needRestartListener := s.Enabled && (!rm.running || rm.listenAddr != wantAddr)
	wantRelay := ""
	if s.Enabled && strings.TrimSpace(s.RelayURL) != "" {
		wantRelay = strings.TrimSpace(s.RelayURL) + "\x00" + strings.TrimSpace(s.RelayToken)
	}
	relayChanged := wantRelay != rm.relayConfig
	wantTunnel := s.Enabled && s.CloudflaredEnabled
	hasTunnel := rm.tunnelStatus == "starting" || rm.tunnelStatus == "running"
	if !s.Enabled {
		rm.activePair = nil
		for _, p := range rm.pendingPairs {
			select {
			case p.ch <- false:
			default:
			}
		}
		rm.pendingPairs = map[string]*pendingPairEntry{}
	}
	rm.mu.Unlock()

	if !s.Enabled {
		rm.stopListener()
		rm.stopTunnel()
		rm.stopRelay()
		rm.disconnectAll()
		rm.broadcastStatus()
		return
	}
	if needRestartListener {
		rm.stopListener()
		if err := rm.startListener(wantAddr); err != nil {
			rm.mu.Lock()
			rm.lastErr = err.Error()
			rm.mu.Unlock()
		} else {
			rm.mu.Lock()
			rm.lastErr = ""
			rm.mu.Unlock()
		}
	}
	if relayChanged {
		rm.stopRelay()
		if wantRelay != "" {
			rm.startRelay(strings.TrimSpace(s.RelayURL), strings.TrimSpace(s.RelayToken))
		}
	}
	if wantTunnel && !hasTunnel {
		_, _ = rm.StartTunnel()
	}
	rm.broadcastStatus()
}

// Close shuts down the listener, tunnel, relay, and all active remote sessions.
func (rm *RemoteManager) Close() {
	rm.mu.Lock()
	rm.closed = true
	for _, p := range rm.pendingPairs {
		select {
		case p.ch <- false:
		default:
		}
	}
	rm.pendingPairs = map[string]*pendingPairEntry{}
	rm.mu.Unlock()

	rm.stopTunnel()
	rm.stopRelay()
	rm.stopListener()
	rm.disconnectAll()
}

func (rm *RemoteManager) disconnectAll() {
	rm.mu.Lock()
	list := make([]*remoteSession, 0, len(rm.sessions)+len(rm.agentSessions))
	for _, s := range rm.sessions {
		list = append(list, s)
	}
	for _, s := range rm.agentSessions {
		list = append(list, s)
	}
	rm.sessions = map[string]*remoteSession{}
	rm.agentSessions = map[string]*remoteSession{}
	rm.activeSessions.Store(0)
	rm.mu.Unlock()
	for _, s := range list {
		s.close()
	}
}

// AgentSessionCount returns the number of currently authenticated external Agent sessions.
func (rm *RemoteManager) AgentSessionCount() int {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	return len(rm.agentSessions)
}

// DisconnectAllAgentSessions immediately closes every active external Agent session.
func (rm *RemoteManager) DisconnectAllAgentSessions() {
	rm.mu.Lock()
	list := make([]*remoteSession, 0, len(rm.agentSessions))
	for _, s := range rm.agentSessions {
		list = append(list, s)
	}
	rm.agentSessions = map[string]*remoteSession{}
	rm.mu.Unlock()
	for _, s := range list {
		s.close()
	}
}

// DisconnectAgentCredential immediately closes every active external Agent
// session bound to credentialID.
func (rm *RemoteManager) DisconnectAgentCredential(credentialID string) {
	rm.mu.Lock()
	var list []*remoteSession
	for id, s := range rm.agentSessions {
		if s.credentialID == credentialID {
			list = append(list, s)
			delete(rm.agentSessions, id)
		}
	}
	rm.mu.Unlock()
	for _, s := range list {
		s.close()
	}
}

func (rm *RemoteManager) startListener(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("启动远程控制监听失败 (%s): %w", addr, err)
	}
	mux := http.NewServeMux()
	rm.MountRoutes(mux)
	// Serve the unified embedded web workbench directly on the remote listener
	// so LAN phones/browsers can scan http://<lan-ip>:<port>/?pair=... and
	// connect over same-origin E2EE WebSocket with zero external tunnels.
	remoteUI := webdist.FS()
	files := http.FileServerFS(remoteUI)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		if _, err := fs.Stat(remoteUI, p); err != nil {
			r = r.Clone(r.Context())
			r.URL.Path = "/"
		}
		if strings.HasPrefix(p, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		files.ServeHTTP(w, r)
	})
	srv := &http.Server{Handler: mux}

	rm.mu.Lock()
	rm.srv = srv
	rm.listenAddr = addr
	rm.actualAddr = ln.Addr().String()
	rm.running = true
	rm.lastErr = ""
	rm.mu.Unlock()

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			rm.mu.Lock()
			if rm.srv == srv {
				rm.running = false
				rm.lastErr = err.Error()
			}
			rm.mu.Unlock()
			rm.broadcastStatus()
		}
	}()
	return nil
}

func (rm *RemoteManager) stopListener() {
	rm.mu.Lock()
	srv := rm.srv
	rm.srv = nil
	rm.running = false
	rm.actualAddr = ""
	rm.mu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
}

// MountRoutes mounts the remote info and E2EE WebSocket endpoints onto mux.
// Used both by the embedded desktop remote listener and by `x-chat serve`.
func (rm *RemoteManager) MountRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/remote/info", rm.handleInfo)
	mux.HandleFunc("OPTIONS /api/remote/info", rm.handleInfo)
	mux.Handle("GET /api/remote/ws", rm.wsHandler())
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
}

func (rm *RemoteManager) handleInfo(w http.ResponseWriter, r *http.Request) {
	if !rm.IsEnabled() {
		httpError(w, http.StatusNotFound, "remote control disabled")
		return
	}
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"protocol":    remoteProtocolVersion,
		"deviceId":    rm.deviceID,
		"deviceName":  rm.deviceName(),
		"hostPubKey":  rm.hostPubB64,
		"fingerprint": rm.hostFP,
		"version":     rm.h.opts.Version,
	})
}

func (rm *RemoteManager) wsHandler() http.Handler {
	return websocket.Server{
		Handshake: func(cfg *websocket.Config, req *http.Request) error {
			// E2EE mutual Ed25519 authentication replaces Origin checks, so any
			// hosted static PWA / mobile WebView can connect across origins.
			return nil
		},
		Handler: func(ws *websocket.Conn) {
			rm.handleRemoteConn(ws, ws.Request().RemoteAddr)
		},
	}
}

func redactSettingsForRemote(s Settings) Settings {
	s.Remote = RemoteSettings{
		Enabled:    s.Remote.Enabled,
		DeviceName: s.Remote.DeviceName,
	}
	return s
}

// Push fans out host push events to every connected remote session over E2EE.
func (rm *RemoteManager) Push(p Push) {
	// Never leak local desktop remote-management UI updates over remote sessions.
	if p.Kind == "remote_status" || rm.activeSessions.Load() == 0 {
		return
	}
	// Never leak sensitive remote management secrets (relay token, webhook URLs/secrets)
	// when settings updates are broadcast to remote sessions.
	if p.Kind == "settings" && p.Settings != nil {
		redacted := redactSettingsForRemote(*p.Settings)
		p.Settings = &redacted
	}
	payload, err := json.Marshal(remoteWireMsg{Kind: "push", Push: &p})
	if err != nil {
		return
	}
	rm.mu.Lock()
	sessions := make([]*remoteSession, 0, len(rm.sessions))
	for _, s := range rm.sessions {
		sessions = append(sessions, s)
	}
	rm.mu.Unlock()

	ctx := context.Background()
	for _, s := range sessions {
		s.enqueue(ctx, payload, true)
	}
}

func (rm *RemoteManager) broadcastStatus() {
	st := rm.Status()
	rm.h.emitLocalPush(Push{Kind: "remote_status", RemoteStatus: &st})
}

// Status returns a complete snapshot of remote control state for the desktop UI.
func (rm *RemoteManager) Status() RemoteStatus {
	endpoints, tsFound := rm.discoverEndpoints()
	cfFound := lookPath(rm.h.environ(), "cloudflared") != ""

	rm.mu.Lock()
	defer rm.mu.Unlock()

	onlineByPub := map[string]bool{}
	for _, s := range rm.sessions {
		onlineByPub[s.pubKey] = true
	}
	clients := make([]AuthorizedClient, 0, len(rm.authorized))
	for _, c := range rm.authorized {
		cp := *c
		cp.Online = onlineByPub[cp.PubKey]
		clients = append(clients, cp)
	}
	sort.Slice(clients, func(i, j int) bool { return clients[i].PairedAt > clients[j].PairedAt })

	pending := make([]PendingPair, 0, len(rm.pendingPairs))
	for _, p := range rm.pendingPairs {
		pending = append(pending, p.info)
	}
	sort.Slice(pending, func(i, j int) bool { return pending[i].CreatedAt < pending[j].CreatedAt })

	var activePair *ActivePairSession
	if rm.activePair != nil && time.Now().Before(rm.activePair.expiresAt) {
		activePair = rm.buildPairSessionLocked(rm.activePair, endpoints)
	} else {
		rm.activePair = nil
	}

	addr := rm.actualAddr
	if addr == "" {
		addr = rm.listenAddr
	}
	return RemoteStatus{
		Enabled:           rm.enabled,
		Running:           rm.running,
		Error:             rm.lastErr,
		DeviceID:          rm.deviceID,
		DeviceName:        rm.deviceName(),
		HostPubKey:        rm.hostPubB64,
		Fingerprint:       rm.hostFP,
		ListenAddr:        addr,
		Endpoints:         endpoints,
		TunnelStatus:      rm.tunnelStatus,
		TunnelURL:         rm.tunnelURL,
		TunnelError:       rm.tunnelErr,
		CloudflaredFound:  cfFound,
		TailscaleFound:    tsFound,
		RelayStatus:       rm.relayStatus,
		RelayError:        rm.relayErr,
		ConnectedClients:  len(rm.sessions),
		AuthorizedClients: clients,
		PendingPairs:      pending,
		ActivePair:        activePair,
	}
}

type pairPayload struct {
	Version    int              `json:"v"`
	DeviceID   string           `json:"deviceId"`
	DeviceName string           `json:"deviceName"`
	HostPubKey string           `json:"hostPubKey"`
	PairCode   string           `json:"pairCode"`
	Endpoints  []RemoteEndpoint `json:"endpoints"`
}

// webAppBaseURL is the origin every pairing link and webhook deep link opens.
func (rm *RemoteManager) webAppBaseURL() string {
	return resolveRemoteWebAppBase(rm.h.getSettings().Remote)
}

// resolveRemoteWebAppBase picks the control-plane page for a host: the explicitly
// configured domain first, then — for the self-hosted mode — the origin of the
// user's own custom endpoint, since the listener serves the same bundle the
// hosted Pages client does. Only when neither is set does the pairing link fall
// back to the hosted GitHub Pages app.
func resolveRemoteWebAppBase(rs RemoteSettings) string {
	if base := normalizeWebAppBase(rs.WebAppURL); base != "" {
		return base
	}
	if strings.EqualFold(strings.TrimSpace(rs.Mode), "custom") {
		if origin := httpsOriginFromEndpoint(rs.CustomURL); origin != "" {
			return origin
		}
	}
	return defaultRemoteWebAppURL
}

// pairLinkBase decides the origin the pairing link actually uses for one QR
// payload. A configured domain is only handed out when the payload carries a
// wss:// route: browsers refuse to open an insecure ws:// socket from an https
// page, so a ws-only (LAN) payload stays on its own http origin.
func pairLinkBase(qrEndpoints []RemoteEndpoint, base string) string {
	hasWSS := false
	lanBase := ""
	for _, ep := range qrEndpoints {
		if strings.HasPrefix(ep.URL, "wss://") {
			hasWSS = true
		} else if lanBase == "" && strings.HasPrefix(ep.URL, "ws://") {
			trimmed := strings.TrimSuffix(ep.URL, "/api/remote/ws")
			lanBase = "http://" + strings.TrimPrefix(trimmed, "ws://")
		}
	}
	if !hasWSS && lanBase != "" && !strings.HasPrefix(base, "http://") {
		return lanBase
	}
	return base
}

// compactEndpointsForQR keeps QR payloads short and HTTPS-ready:
// when at least one wss:// route is available, include only wss:// routes so
// HTTPS web/PWA clients connect immediately without mixed-content failures.
func compactEndpointsForQR(endpoints []RemoteEndpoint) []RemoteEndpoint {
	var secure, plain []RemoteEndpoint
	lanCount := 0
	for _, ep := range endpoints {
		compact := RemoteEndpoint{Kind: ep.Kind, URL: ep.URL, Priority: ep.Priority}
		if strings.HasPrefix(ep.URL, "wss://") {
			secure = append(secure, compact)
			continue
		}
		if ep.Kind == "lan" {
			if lanCount >= 1 {
				continue
			}
			lanCount++
		}
		plain = append(plain, compact)
	}
	chosen := secure
	if len(chosen) == 0 {
		chosen = plain
	}
	if len(chosen) > 4 {
		chosen = chosen[:4]
	}
	return chosen
}

// selectEndpointsForMode filters endpoints strictly according to the user's chosen
// remote access mode (lan | cloudflared | custom | relay). When mode is empty,
// falls back to compact auto-selection.
func selectEndpointsForMode(mode, lanHost string, endpoints []RemoteEndpoint) []RemoteEndpoint {
	mode = strings.ToLower(strings.TrimSpace(mode))
	lanHost = strings.TrimSpace(lanHost)
	compact := func(ep RemoteEndpoint) RemoteEndpoint {
		return RemoteEndpoint{Kind: ep.Kind, URL: ep.URL, Priority: ep.Priority}
	}
	switch mode {
	case "lan":
		var lans []RemoteEndpoint
		for _, ep := range endpoints {
			if ep.Kind != "lan" {
				continue
			}
			if lanHost != "" && strings.Contains(ep.URL, "://"+lanHost+":") {
				return []RemoteEndpoint{compact(ep)}
			}
			lans = append(lans, compact(ep))
		}
		if len(lans) > 0 {
			return lans[:1]
		}
		return nil
	case "cloudflared":
		for _, ep := range endpoints {
			if ep.Kind == "cloudflared" {
				return []RemoteEndpoint{compact(ep)}
			}
		}
		return nil
	case "custom":
		var out []RemoteEndpoint
		for _, ep := range endpoints {
			if ep.Kind == "custom" || (ep.Kind == "tailscale" && strings.HasPrefix(ep.URL, "wss://")) {
				out = append(out, compact(ep))
			}
		}
		return out
	case "relay":
		for _, ep := range endpoints {
			if ep.Kind == "relay" {
				return []RemoteEndpoint{compact(ep)}
			}
		}
		return nil
	default:
		return compactEndpointsForQR(endpoints)
	}
}

func (rm *RemoteManager) buildPairSessionLocked(ap *activePairEntry, endpoints []RemoteEndpoint) *ActivePairSession {
	rs := rm.h.getSettings().Remote
	qrEndpoints := selectEndpointsForMode(rs.Mode, rs.LanHost, endpoints)
	if len(qrEndpoints) == 0 {
		qrEndpoints = compactEndpointsForQR(endpoints)
	}
	pp := pairPayload{
		Version:    1,
		DeviceID:   rm.deviceID,
		DeviceName: rm.deviceName(),
		HostPubKey: rm.hostPubB64,
		PairCode:   ap.code,
		Endpoints:  qrEndpoints,
	}
	raw, _ := json.Marshal(pp)
	encoded := b64uEncode(raw)

	base := pairLinkBase(qrEndpoints, rm.webAppBaseURL())
	shareURL := base + "/?pair=" + encoded
	return &ActivePairSession{
		Code:      ap.code,
		ExpiresAt: ap.expiresAt.UnixMilli(),
		Payload:   encoded,
		ShareURL:  shareURL,
	}
}

// StartPair creates a new short-lived pairing code and QR payload.
func (rm *RemoteManager) StartPair() (ActivePairSession, error) {
	code, err := generatePairCode()
	if err != nil {
		return ActivePairSession{}, err
	}
	endpoints, _ := rm.discoverEndpoints()
	rm.mu.Lock()
	ap := &activePairEntry{
		code:      code,
		normCode:  normalizePairCode(code),
		expiresAt: time.Now().Add(remotePairTTL),
	}
	rm.activePair = ap
	sess := rm.buildPairSessionLocked(ap, endpoints)
	rm.mu.Unlock()
	rm.broadcastStatus()
	return *sess, nil
}

// CancelPair invalidates any active pairing code.
func (rm *RemoteManager) CancelPair() {
	rm.mu.Lock()
	rm.activePair = nil
	rm.mu.Unlock()
	rm.broadcastStatus()
}

// ApprovePair approves a waiting remote client and adds its public key to the whitelist.
func (rm *RemoteManager) ApprovePair(id string) error {
	rm.mu.Lock()
	entry, ok := rm.pendingPairs[id]
	if !ok {
		rm.mu.Unlock()
		return errors.New("配对请求不存在或已过期")
	}
	delete(rm.pendingPairs, id)
	nowMs := time.Now().UnixMilli()
	rm.authorized[entry.info.PubKey] = &AuthorizedClient{
		PubKey:      entry.info.PubKey,
		Fingerprint: entry.info.Fingerprint,
		Name:        entry.info.Name,
		PairedAt:    nowMs,
		LastSeenAt:  nowMs,
	}
	rm.saveStateLocked()
	rm.mu.Unlock()

	select {
	case entry.ch <- true:
	default:
	}
	rm.broadcastStatus()
	return nil
}

// RejectPair rejects a waiting remote client pairing request.
func (rm *RemoteManager) RejectPair(id string) error {
	rm.mu.Lock()
	entry, ok := rm.pendingPairs[id]
	if !ok {
		rm.mu.Unlock()
		return errors.New("配对请求不存在或已过期")
	}
	delete(rm.pendingPairs, id)
	rm.mu.Unlock()

	select {
	case entry.ch <- false:
	default:
	}
	rm.broadcastStatus()
	return nil
}

// RevokeClient removes an authorized client and immediately closes any active sessions from it.
func (rm *RemoteManager) RevokeClient(pubKey string) error {
	rm.mu.Lock()
	if _, ok := rm.authorized[pubKey]; !ok {
		rm.mu.Unlock()
		return errors.New("设备不在授权列表中")
	}
	delete(rm.authorized, pubKey)
	rm.saveStateLocked()
	var toClose []*remoteSession
	for id, s := range rm.sessions {
		if s.pubKey == pubKey {
			toClose = append(toClose, s)
			delete(rm.sessions, id)
		}
	}
	rm.activeSessions.Store(int32(len(rm.sessions)))
	rm.mu.Unlock()
	for _, s := range toClose {
		s.close()
	}
	rm.broadcastStatus()
	return nil
}

// ------------------------------------------------------------ E2EE WS Session

type remoteClientHello struct {
	Type            string `json:"type"`
	Protocol        string `json:"protocol"`
	ClientKind      string `json:"clientKind,omitempty"` // "" (human) | "agent" (plaintext branch selector only)
	ClientPubKey    string `json:"clientPubKey"`
	ClientEphemeral string `json:"clientEphemeral"`
	ClientNonce     string `json:"clientNonce"`
	ClientName      string `json:"clientName"`
	PairCode        string `json:"pairCode,omitempty"`
}

type remoteServerHello struct {
	Type            string `json:"type"`
	DeviceID        string `json:"deviceId"`
	DeviceName      string `json:"deviceName"`
	HostPubKey      string `json:"hostPubKey"`
	ServerEphemeral string `json:"serverEphemeral"`
	ServerNonce     string `json:"serverNonce"`
	ServerSig       string `json:"serverSig"`
}

type remoteClientAuth struct {
	Type      string `json:"type"`
	ClientSig string `json:"clientSig"`
}

type remoteHandshakeNotice struct {
	Type        string `json:"type"`
	Code        string `json:"code,omitempty"`
	Message     string `json:"message,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

type remoteWireMsg struct {
	Kind         string            `json:"kind"` // rpc_req | rpc_res | push | blob_req | blob_chunk | blob_err | ping | pong | agent_auth | agent_auth_res
	ID           string            `json:"id,omitempty"`
	Method       string            `json:"method,omitempty"`
	Args         []json.RawMessage `json:"args,omitempty"`
	Result       any               `json:"result,omitempty"`
	Error        string            `json:"error,omitempty"`
	Push         *Push             `json:"push,omitempty"`
	Cwd          string            `json:"cwd,omitempty"`
	Path         string            `json:"path,omitempty"`
	MimeType     string            `json:"mimeType,omitempty"`
	Size         int64             `json:"size,omitempty"`
	Seq          int               `json:"seq,omitempty"`
	EOF          bool              `json:"eof,omitempty"`
	Data         string            `json:"data,omitempty"` // base64 chunk
	Token        string            `json:"token,omitempty"`
	OK           bool              `json:"ok,omitempty"`
	CredentialID string            `json:"credentialId,omitempty"`
}

// remoteBlockedMethods cannot be invoked by remote clients for safety and UX clarity.
// All `Remote*` methods are also blocked unconditionally in handleRemoteRPC.
var remoteBlockedMethods = map[string]string{
	"PickFolder":           "远程模式下请使用目录浏览器选择工作目录",
	"OpenEditorWindow":     "独立代码窗口仅在本地桌面端可用",
	"CloseEditorWindow":    "独立代码窗口仅在本地桌面端可用",
	"FocusMainWindow":      "窗口聚焦仅在本地桌面端可用",
	"SetEditorAlwaysOnTop": "窗口置顶仅在本地桌面端可用",
	"SetEditorDirty":       "仅本地桌面端可用",
	"Reveal":               "打开本地文件管理器仅在本地桌面端可用",
	"OpenExternal":         "打开本地浏览器仅在本地桌面端可用",
	"CheckUpdates":         "应用更新仅在本地桌面端可用",
}

func sendWSJSON(ws *websocket.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return websocket.Message.Send(ws, string(b))
}

func (rm *RemoteManager) handleRemoteConn(ws *websocket.Conn, remoteAddr string) {
	defer ws.Close()
	ws.MaxPayloadBytes = 32 << 20

	if !rm.IsEnabled() {
		_ = sendWSJSON(ws, remoteHandshakeNotice{Type: "error", Code: "disabled", Message: "远程控制未开启"})
		return
	}

	// 1. Read client_hello (bounded deadline).
	_ = ws.SetReadDeadline(time.Now().Add(15 * time.Second))
	var helloRaw string
	if err := websocket.Message.Receive(ws, &helloRaw); err != nil {
		return
	}
	var hello remoteClientHello
	if err := json.Unmarshal([]byte(helloRaw), &hello); err != nil ||
		hello.Type != "client_hello" || hello.Protocol != remoteProtocolVersion {
		_ = sendWSJSON(ws, remoteHandshakeNotice{Type: "error", Code: "bad_hello", Message: "协议版本不匹配或握手报文无效"})
		return
	}
	clientPubRaw, err := b64uDecode(hello.ClientPubKey)
	if err != nil || len(clientPubRaw) != ed25519.PublicKeySize {
		_ = sendWSJSON(ws, remoteHandshakeNotice{Type: "error", Code: "bad_key", Message: "无效的客户端公钥"})
		return
	}
	clientEphRaw, err := b64uDecode(hello.ClientEphemeral)
	if err != nil || len(clientEphRaw) != 32 {
		_ = sendWSJSON(ws, remoteHandshakeNotice{Type: "error", Code: "bad_key", Message: "无效的客户端临时密钥"})
		return
	}
	clientNonce, err := b64uDecode(hello.ClientNonce)
	if err != nil || len(clientNonce) != 16 {
		_ = sendWSJSON(ws, remoteHandshakeNotice{Type: "error", Code: "bad_nonce", Message: "无效的握手随机数"})
		return
	}
	clientPubB64 := b64uEncode(clientPubRaw)
	clientFP := remoteFingerprint(clientPubRaw)
	clientName := strings.TrimSpace(hello.ClientName)
	if clientName == "" {
		clientName = "远程浏览器"
	}

	if hello.ClientKind == "agent" {
		rm.handleAgentConn(ws, clientPubRaw, clientEphRaw, clientNonce)
		return
	}
	if hello.ClientKind != "" {
		_ = sendWSJSON(ws, remoteHandshakeNotice{Type: "error", Code: "bad_hello", Message: "不支持的客户端类型"})
		return
	}

	// 2. Authorization check or pairing approval wait.
	authorized := rm.checkOrAwaitAuthorization(ws, clientPubB64, clientFP, clientName, remoteAddr, hello.PairCode)
	if !authorized {
		return
	}

	// 3. Generate server ephemeral X25519 key + nonce and send signed server_hello.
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
	transcript, err := remoteTranscript(clientPubRaw, clientEphRaw, clientNonce, rm.hostPub, serverEphRaw, serverNonce)
	if err != nil {
		return
	}
	serverSig := remoteSignTranscript(rm.hostPriv, "server", transcript)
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

	// 4. Receive and verify client_auth.
	_ = ws.SetReadDeadline(time.Now().Add(15 * time.Second))
	var authRaw string
	if err := websocket.Message.Receive(ws, &authRaw); err != nil {
		return
	}
	var auth remoteClientAuth
	if err := json.Unmarshal([]byte(authRaw), &auth); err != nil || auth.Type != "client_auth" {
		_ = sendWSJSON(ws, remoteHandshakeNotice{Type: "error", Code: "bad_auth", Message: "缺少客户端签名认证"})
		return
	}
	clientSig, err := b64uDecode(auth.ClientSig)
	if err != nil || !remoteVerifyTranscript(ed25519.PublicKey(clientPubRaw), "client", transcript, clientSig) {
		_ = sendWSJSON(ws, remoteHandshakeNotice{Type: "error", Code: "auth_failed", Message: "客户端身份签名校验失败"})
		return
	}

	// 5. Derive E2EE AES-256-GCM session keys.
	keys, err := deriveRemoteSessionKeys(serverEph, clientEphRaw, transcript)
	if err != nil {
		_ = sendWSJSON(ws, remoteHandshakeNotice{Type: "error", Code: "kdf_failed", Message: "会话密钥派生失败"})
		return
	}
	cipher, err := newHostE2EECipher(keys)
	if err != nil {
		return
	}
	_ = ws.SetReadDeadline(time.Time{})

	// Register live session.
	sessCtx, sessCancel := context.WithCancel(context.Background())
	sess := &remoteSession{
		id:         newID(),
		pubKey:     clientPubB64,
		ws:         ws,
		cipher:     cipher,
		outCh:      make(chan []byte, 512),
		done:       make(chan struct{}),
		cancelFunc: sessCancel,
	}
	rm.mu.Lock()
	if rm.closed || !rm.enabled {
		rm.mu.Unlock()
		sessCancel()
		return
	}
	if ac, ok := rm.authorized[clientPubB64]; ok {
		ac.LastSeenAt = time.Now().UnixMilli()
		if clientName != "" {
			ac.Name = clientName
		}
		rm.saveStateLocked()
	}
	rm.sessions[sess.id] = sess
	rm.activeSessions.Store(int32(len(rm.sessions)))
	rm.mu.Unlock()
	rm.broadcastStatus()

	defer func() {
		sess.close()
		rm.mu.Lock()
		delete(rm.sessions, sess.id)
		rm.activeSessions.Store(int32(len(rm.sessions)))
		rm.mu.Unlock()
		rm.broadcastStatus()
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

	// Reader loop: open encrypted binary frames and dispatch.
	for {
		if timeout := remoteSessionReadTimeout; timeout > 0 {
			_ = ws.SetReadDeadline(time.Now().Add(timeout))
		}
		var frame []byte
		if err := websocket.Message.Receive(ws, &frame); err != nil {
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
			go rm.handleRemoteRPC(sessCtx, sess, msg)
		case "blob_req":
			go rm.handleRemoteBlob(sessCtx, sess, msg)
		}
	}
}

func (rm *RemoteManager) pairBlockedLocked(clientFP string, now time.Time) bool {
	f := rm.pairFailures[clientFP]
	return f != nil && now.Before(f.blockedUntil)
}

// recordPairFailureLocked counts a wrong pairing code for one client. After
// remotePairMaxFailures the client is throttled for remotePairBlockDuration,
// while the operator's active code stays valid.
func (rm *RemoteManager) recordPairFailureLocked(clientFP string, now time.Time) {
	if len(rm.pairFailures) > 256 {
		for k, f := range rm.pairFailures {
			if !now.Before(f.blockedUntil) && now.Sub(f.seen) > remotePairBlockDuration {
				delete(rm.pairFailures, k)
			}
		}
	}
	f := rm.pairFailures[clientFP]
	if f == nil {
		f = &pairFailure{}
		rm.pairFailures[clientFP] = f
	}
	f.seen = now
	f.failures++
	if f.failures >= remotePairMaxFailures {
		log.Printf("remote: throttled pairing attempts from client %s for %s", clientFP, remotePairBlockDuration)
		f.failures = 0
		f.blockedUntil = now.Add(remotePairBlockDuration)
	}
}

func (rm *RemoteManager) checkOrAwaitAuthorization(
	ws *websocket.Conn,
	clientPubB64, clientFP, clientName, remoteAddr, pairCode string,
) bool {
	rm.mu.Lock()
	if _, ok := rm.authorized[clientPubB64]; ok {
		rm.mu.Unlock()
		return true
	}
	now := time.Now()
	if rm.pairBlockedLocked(clientFP, now) {
		rm.mu.Unlock()
		_ = sendWSJSON(ws, remoteHandshakeNotice{
			Type:    "error",
			Code:    "unauthorized",
			Message: "配对尝试过于频繁，请稍后再试",
		})
		return false
	}
	ap := rm.activePair
	validCode := ap != nil &&
		now.Before(ap.expiresAt) &&
		pairCode != "" &&
		subtle.ConstantTimeCompare([]byte(normalizePairCode(pairCode)), []byte(ap.normCode)) == 1
	if !validCode {
		// Only count guesses while a usable code exists: a reconnect during the
		// approval wait (code already consumed) must not burn the throttle.
		if pairCode != "" && ap != nil && now.Before(ap.expiresAt) {
			rm.recordPairFailureLocked(clientFP, now)
		}
		rm.mu.Unlock()
		_ = sendWSJSON(ws, remoteHandshakeNotice{
			Type:    "error",
			Code:    "unauthorized",
			Message: "设备未授权或配对码已失效，请在桌面端重新生成配对码",
		})
		return false
	}
	delete(rm.pairFailures, clientFP)

	// Consume the one-time pairing code immediately so no bystander can reuse it
	// to enqueue a competing approval request while the first device waits.
	rm.activePair = nil
	reqID := newID()
	entry := &pendingPairEntry{
		info: PendingPair{
			ID:          reqID,
			PubKey:      clientPubB64,
			Fingerprint: clientFP,
			Name:        clientName,
			RemoteAddr:  remoteAddr,
			CreatedAt:   time.Now().UnixMilli(),
		},
		ch: make(chan bool, 1),
	}
	rm.pendingPairs[reqID] = entry
	rm.mu.Unlock()

	_ = sendWSJSON(ws, remoteHandshakeNotice{
		Type:        "pair_pending",
		Message:     "等待桌面端确认授权…",
		Fingerprint: clientFP,
	})
	rm.broadcastStatus()

	timer := time.NewTimer(remoteApproveTimeout)
	defer timer.Stop()

	select {
	case approved := <-entry.ch:
		if !approved {
			_ = sendWSJSON(ws, remoteHandshakeNotice{Type: "error", Code: "pair_rejected", Message: "桌面端已拒绝配对请求"})
			return false
		}
		return true
	case <-timer.C:
		rm.mu.Lock()
		delete(rm.pendingPairs, reqID)
		rm.mu.Unlock()
		rm.broadcastStatus()
		_ = sendWSJSON(ws, remoteHandshakeNotice{Type: "error", Code: "pair_timeout", Message: "配对等待超时"})
		return false
	}
}

func (rm *RemoteManager) handleRemoteRPC(ctx context.Context, sess *remoteSession, msg remoteWireMsg) {
	if strings.HasPrefix(msg.Method, "Remote") {
		b, _ := json.Marshal(remoteWireMsg{Kind: "rpc_res", ID: msg.ID, Error: "远程控制与设备管理仅允许在本地桌面端操作"})
		sess.enqueue(ctx, b, false)
		return
	}
	if reason, blocked := remoteBlockedMethods[msg.Method]; blocked {
		b, _ := json.Marshal(remoteWireMsg{Kind: "rpc_res", ID: msg.ID, Error: reason})
		sess.enqueue(ctx, b, false)
		return
	}
	m, ok := rm.calls[msg.Method]
	if !ok {
		b, _ := json.Marshal(remoteWireMsg{Kind: "rpc_res", ID: msg.ID, Error: "no such method: " + msg.Method})
		sess.enqueue(ctx, b, false)
		return
	}
	args := msg.Args
	// Remote callers cannot alter Settings.Remote (relay, tunnel, webhooks, listenAddr, enabled).
	if msg.Method == "SaveSettings" && len(args) > 0 {
		var incoming Settings
		if err := json.Unmarshal(args[0], &incoming); err != nil {
			b, _ := json.Marshal(remoteWireMsg{Kind: "rpc_res", ID: msg.ID, Error: fmt.Sprintf("argument 1: %v", err)})
			sess.enqueue(ctx, b, false)
			return
		}
		incoming.Remote = rm.h.getSettings().Remote
		sanitized, err := json.Marshal(incoming)
		if err != nil {
			b, _ := json.Marshal(remoteWireMsg{Kind: "rpc_res", ID: msg.ID, Error: err.Error()})
			sess.enqueue(ctx, b, false)
			return
		}
		args = append([]json.RawMessage{sanitized}, args[1:]...)
	}
	out, err := m.call(ctx, args)
	res := remoteWireMsg{Kind: "rpc_res", ID: msg.ID}
	if err != nil {
		res.Error = err.Error()
	} else {
		// Never leak remote management secrets (relay token, webhook URLs/secrets)
		// back over remote Bootstrap / SaveSettings responses.
		if bOut, ok := out.(Bootstrap); ok {
			bOut.Settings = redactSettingsForRemote(bOut.Settings)
			out = bOut
		} else if sOut, ok := out.(Settings); ok {
			out = redactSettingsForRemote(sOut)
		}
		res.Result = out
	}
	b, merr := json.Marshal(res)
	if merr != nil {
		b, _ = json.Marshal(remoteWireMsg{Kind: "rpc_res", ID: msg.ID, Error: merr.Error()})
	}
	sess.enqueue(ctx, b, false)
}

func (rm *RemoteManager) handleRemoteBlob(ctx context.Context, sess *remoteSession, msg remoteWireMsg) {
	fullPath, info, err := resolveWorkspacePath(msg.Cwd, msg.Path)
	if err != nil {
		b, _ := json.Marshal(remoteWireMsg{Kind: "blob_err", ID: msg.ID, Error: err.Error()})
		sess.enqueue(ctx, b, false)
		return
	}
	if info.Size() > remoteMaxBlobBytes {
		b, _ := json.Marshal(remoteWireMsg{Kind: "blob_err", ID: msg.ID, Error: "文件过大，超出远程加密预览限制 (16 MB)"})
		sess.enqueue(ctx, b, false)
		return
	}
	f, err := os.Open(fullPath)
	if err != nil {
		b, _ := json.Marshal(remoteWireMsg{Kind: "blob_err", ID: msg.ID, Error: err.Error()})
		sess.enqueue(ctx, b, false)
		return
	}
	defer f.Close()

	mt := workspaceMimeType(msg.Path)
	if mt == "" {
		mt = "application/octet-stream"
	}
	buf := make([]byte, remoteBlobChunkBytes)
	seq := 0
	for {
		n, rerr := f.Read(buf)
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			b, _ := json.Marshal(remoteWireMsg{Kind: "blob_err", ID: msg.ID, Error: rerr.Error()})
			sess.enqueue(ctx, b, false)
			return
		}
		eof := errors.Is(rerr, io.EOF) || n == 0
		chunk := remoteWireMsg{
			Kind:     "blob_chunk",
			ID:       msg.ID,
			MimeType: mt,
			Size:     info.Size(),
			Seq:      seq,
			EOF:      eof,
		}
		if n > 0 {
			chunk.Data = base64.StdEncoding.EncodeToString(buf[:n])
		}
		b, _ := json.Marshal(chunk)
		if !sess.enqueue(ctx, b, false) {
			return
		}
		seq++
		if eof {
			return
		}
	}
}
