package host

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

var tryCloudflareRe = regexp.MustCompile(`https://[a-zA-Z0-9-]+\.trycloudflare\.com`)

// discoverEndpoints returns all candidate WebSocket endpoints sorted by priority
// along with whether Tailscale was detected on this machine.
func (rm *RemoteManager) discoverEndpoints() ([]RemoteEndpoint, bool) {
	rm.mu.Lock()
	addr := rm.actualAddr
	if addr == "" {
		addr = rm.listenAddr
	}
	if addr == "" {
		addr = defaultRemoteListenAddr
	}
	tunnelURL := rm.tunnelURL
	rm.mu.Unlock()

	_, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		port = "4319"
	}

	var out []RemoteEndpoint
	seen := map[string]bool{}
	add := func(ep RemoteEndpoint) {
		if ep.URL == "" || seen[ep.URL] {
			return
		}
		seen[ep.URL] = true
		out = append(out, ep)
	}

	// Prioritize HTTPS/WSS channels first so HTTPS web/PWA clients (e.g. GitHub Pages)
	// always connect cleanly without hitting browser mixed-content blocks.

	// 1. Tailscale detection (prefer Tailscale Serve HTTPS wss:// when active).
	tsIPs, tsDNS, tsServeHTTPS, tsFound := rm.detectTailscale(port)
	if tsServeHTTPS && tsDNS != "" {
		add(RemoteEndpoint{
			Kind:     "tailscale",
			Label:    "Tailscale HTTPS (" + tsDNS + ")",
			URL:      fmt.Sprintf("wss://%s/api/remote/ws", tsDNS),
			Priority: 10,
		})
	}

	// 2. User-configured Custom URL (reverse proxy / Named Tunnel / Tailscale Serve).
	s := rm.h.getSettings().Remote
	if custom := normalizeRemoteWSURL(s.CustomURL, "/api/remote/ws"); custom != "" {
		prio := 15
		if strings.HasPrefix(custom, "ws://") {
			prio = 75
		}
		add(RemoteEndpoint{
			Kind:     "custom",
			Label:    "自定义域名",
			URL:      custom,
			Priority: prio,
		})
	}

	// 3. Active cloudflared Quick Tunnel (always HTTPS/WSS).
	if tunnelURL != "" {
		if wsURL := normalizeRemoteWSURL(tunnelURL, "/api/remote/ws"); wsURL != "" {
			add(RemoteEndpoint{
				Kind:     "cloudflared",
				Label:    "Cloudflare 临时隧道 (HTTPS)",
				URL:      wsURL,
				Priority: 20,
			})
		}
	}

	// 4. Optional self-hosted Relay endpoint.
	if relay := normalizeRelayClientWSURL(s.RelayURL, rm.deviceID, s.RelayToken); relay != "" {
		prio := 30
		if strings.HasPrefix(relay, "ws://") {
			prio = 78
		}
		add(RemoteEndpoint{
			Kind:     "relay",
			Label:    "自部署中继 Relay",
			URL:      relay,
			Priority: prio,
		})
	}

	// 5. Direct plain ws:// fallbacks (LAN / Tailscale raw IP; only usable from http:// or local dev).
	for _, ip := range DiscoverLANIPs() {
		add(RemoteEndpoint{
			Kind:     "lan",
			Label:    "局域网 " + ip + " (仅 HTTP)",
			URL:      fmt.Sprintf("ws://%s:%s/api/remote/ws", ip, port),
			Priority: 80,
		})
	}
	for _, ip := range tsIPs {
		label := "Tailscale " + ip + " (仅 HTTP)"
		if tsDNS != "" {
			label = "Tailscale " + tsDNS + " (仅 HTTP)"
		}
		add(RemoteEndpoint{
			Kind:     "tailscale",
			Label:    label,
			URL:      fmt.Sprintf("ws://%s:%s/api/remote/ws", ip, port),
			Priority: 85,
		})
	}

	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Priority < out[j].Priority
	})
	return out, tsFound
}

// DiscoverLANIPs returns non-loopback, non-link-local IPv4 addresses on up
// network interfaces, prioritizing private RFC1918 LAN addresses first.
func DiscoverLANIPs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var priv, other []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			ip4 := ip.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			// Skip CGNAT (100.64.0.0/10, used by Tailscale) and RFC 2544 benchmark range
			// (198.18.0.0/15, used by Clash/Surge/Mihomo virtual TUN interfaces).
			if (ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127) || (ip4[0] == 198 && (ip4[1] == 18 || ip4[1] == 19)) {
				continue
			}
			if ip4.IsPrivate() {
				priv = append(priv, ip4.String())
			} else {
				other = append(other, ip4.String())
			}
		}
	}
	return append(priv, other...)
}

func (rm *RemoteManager) detectTailscale(listenPort string) (ips []string, dnsName string, serveHTTPS bool, found bool) {
	// Fast check from network interfaces for 100.64.0.0/10 (Tailscale CGNAT).
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 {
				continue
			}
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, a := range addrs {
				var ip net.IP
				switch v := a.(type) {
				case *net.IPNet:
					ip = v.IP
				case *net.IPAddr:
					ip = v.IP
				}
				ip4 := ip.To4()
				if ip4 != nil && ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
					ips = append(ips, ip4.String())
					found = true
				}
			}
		}
	}

	bin := lookPath(rm.h.environ(), "tailscale")
	if bin == "" {
		return ips, "", false, found
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "status", "--json")
	cmd.Env = rm.h.environ()
	hideWindow(cmd)
	raw, err := cmd.Output()
	if err != nil {
		return ips, "", false, found
	}
	var st struct {
		BackendState string `json:"BackendState"`
		Self         struct {
			DNSName      string   `json:"DNSName"`
			TailscaleIPs []string `json:"TailscaleIPs"`
		} `json:"Self"`
	}
	if json.Unmarshal(raw, &st) != nil || st.BackendState != "Running" {
		return ips, "", false, found
	}
	found = true
	dnsName = strings.TrimSuffix(strings.TrimSpace(st.Self.DNSName), ".")
	var v4 []string
	for _, s := range st.Self.TailscaleIPs {
		if ip := net.ParseIP(s); ip != nil && ip.To4() != nil {
			v4 = append(v4, ip.To4().String())
		}
	}
	if len(v4) > 0 {
		ips = v4
	}
	// Detect if `tailscale serve` is actively proxying HTTPS :443 to our local port.
	if dnsName != "" && listenPort != "" {
		sCtx, sCancel := context.WithTimeout(context.Background(), 1000*time.Millisecond)
		sCmd := exec.CommandContext(sCtx, bin, "serve", "status", "--json")
		sCmd.Env = rm.h.environ()
		hideWindow(sCmd)
		if sRaw, sErr := sCmd.Output(); sErr == nil && strings.Contains(string(sRaw), ":"+listenPort) {
			serveHTTPS = true
		}
		sCancel()
	}
	return ips, dnsName, serveHTTPS, found
}

func normalizeRemoteWSURL(raw, defaultPath string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return ""
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = defaultPath
	}
	return u.String()
}

// normalizeWebAppBase turns a user-typed control-plane address into the origin a
// pairing link can be built on: a bare domain gets https://, a pasted wss://
// endpoint is mapped back to its page, and the query/fragment are dropped so the
// caller can append its own parameters. Returns "" for anything unusable.
func normalizeWebAppBase(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "ws":
		u.Scheme = "http"
	case "https", "wss":
		u.Scheme = "https"
	default:
		return ""
	}
	// Self-hosted setups often paste the websocket endpoint itself; the page
	// lives at the same host without that path.
	if u.Path == "/api/remote/ws" || strings.HasPrefix(u.Path, "/api/remote/ws/") {
		u.Path = ""
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

// httpsOriginFromEndpoint reports the https page origin served behind a wss/https
// endpoint, or "" when the endpoint is plain HTTP — an unencrypted origin is never
// advertised as the pairing page, the hosted client stays the fallback there.
func httpsOriginFromEndpoint(raw string) string {
	base := normalizeWebAppBase(raw)
	if strings.HasPrefix(base, "https://") {
		return base
	}
	return ""
}

func normalizeRelayBaseWSURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "wss://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return ""
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func normalizeRelayClientWSURL(raw, deviceID, token string) string {
	base := normalizeRelayBaseWSURL(raw)
	if base == "" {
		return ""
	}
	u, err := url.Parse(base + "/relay/client/" + url.PathEscape(deviceID))
	if err != nil {
		return ""
	}
	if strings.TrimSpace(token) != "" {
		q := u.Query()
		q.Set("token", strings.TrimSpace(token))
		u.RawQuery = q.Encode()
	}
	return u.String()
}

// ------------------------------------------------------------ cloudflared quick tunnel

// StartTunnel launches a zero-config Cloudflare Quick Tunnel forwarding to the
// local remote listener. All traffic inside the tunnel stays E2EE encrypted.
func (rm *RemoteManager) StartTunnel() (RemoteStatus, error) {
	rm.mu.Lock()
	if !rm.running || rm.actualAddr == "" {
		rm.mu.Unlock()
		return rm.Status(), errors.New("请先开启远程控制后再启动临时公网隧道")
	}
	if rm.tunnelStatus == "starting" || rm.tunnelStatus == "running" {
		rm.mu.Unlock()
		return rm.Status(), nil
	}
	_, port, _ := net.SplitHostPort(rm.actualAddr)
	if port == "" {
		port = "4319"
	}
	rm.mu.Unlock()

	bin := lookPath(rm.h.environ(), "cloudflared")
	if bin == "" {
		rm.mu.Lock()
		rm.tunnelStatus = "error"
		rm.tunnelErr = "未找到 cloudflared 命令（可通过 brew install cloudflared 安装）"
		rm.mu.Unlock()
		rm.broadcastStatus()
		return rm.Status(), errors.New(rm.tunnelErr)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, bin, "tunnel", "--no-autoupdate", "--url", fmt.Sprintf("http://127.0.0.1:%s", port))
	cmd.Env = rm.h.environ()
	hideWindow(cmd)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return rm.Status(), err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		rm.mu.Lock()
		rm.tunnelStatus = "error"
		rm.tunnelErr = fmt.Sprintf("启动 cloudflared 失败：%v", err)
		rm.mu.Unlock()
		rm.broadcastStatus()
		return rm.Status(), err
	}

	rm.mu.Lock()
	rm.tunnelStatus = "starting"
	rm.tunnelURL = ""
	rm.tunnelErr = ""
	rm.tunnelCmd = cmd
	rm.tunnelCancel = cancel
	rm.mu.Unlock()
	rm.broadcastStatus()

	go func() {
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			line := scanner.Text()
			if m := tryCloudflareRe.FindString(line); m != "" {
				rm.mu.Lock()
				if rm.tunnelCmd == cmd && rm.tunnelURL != m {
					rm.tunnelURL = m
					rm.tunnelStatus = "running"
					rm.tunnelErr = ""
				}
				rm.mu.Unlock()
				rm.broadcastStatus()
			}
		}
		err := cmd.Wait()
		rm.mu.Lock()
		if rm.tunnelCmd == cmd {
			rm.tunnelCmd = nil
			rm.tunnelCancel = nil
			rm.tunnelURL = ""
			if ctx.Err() != nil {
				rm.tunnelStatus = "off"
				rm.tunnelErr = ""
			} else {
				rm.tunnelStatus = "error"
				if err != nil {
					rm.tunnelErr = fmt.Sprintf("cloudflared 已退出：%v", err)
				} else {
					rm.tunnelErr = "cloudflared 已退出"
				}
			}
		}
		rm.mu.Unlock()
		rm.broadcastStatus()
	}()

	return rm.Status(), nil
}

// StopTunnel stops the running cloudflared quick tunnel if any.
func (rm *RemoteManager) StopTunnel() RemoteStatus {
	rm.stopTunnel()
	rm.broadcastStatus()
	return rm.Status()
}

func (rm *RemoteManager) stopTunnel() {
	rm.mu.Lock()
	cancel := rm.tunnelCancel
	cmd := rm.tunnelCmd
	rm.tunnelCancel = nil
	rm.tunnelCmd = nil
	rm.tunnelStatus = "off"
	rm.tunnelURL = ""
	rm.tunnelErr = ""
	rm.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// ------------------------------------------------------------ Outbound blind relay

type relayControlMsg struct {
	Type       string `json:"type"` // challenge | register | registered | accept | ping | pong | error
	SessionID  string `json:"sessionId,omitempty"`
	Nonce      string `json:"nonce,omitempty"`
	HostPubKey string `json:"hostPubKey,omitempty"`
	Signature  string `json:"signature,omitempty"`
	Code       string `json:"code,omitempty"`
	Message    string `json:"message,omitempty"`
}

// Overridable in tests.
var (
	relayControlPingInterval = 20 * time.Second
	relayControlReadTimeout  = 70 * time.Second
)

func (rm *RemoteManager) startRelay(relayURL, relayToken string) {
	base := normalizeRelayBaseWSURL(relayURL)
	if base == "" {
		rm.mu.Lock()
		rm.relayGen++
		rm.relayStatus = "error"
		rm.relayErr = "无效的 Relay 地址"
		rm.relayConfig = relayURL + "\x00" + relayToken
		rm.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	rm.mu.Lock()
	rm.relayGen++
	gen := rm.relayGen
	rm.relayCancel = cancel
	rm.relayConfig = relayURL + "\x00" + relayToken
	rm.relayStatus = "connecting"
	rm.relayErr = ""
	rm.mu.Unlock()

	go rm.relayLoop(ctx, gen, base, strings.TrimSpace(relayToken))
}

func (rm *RemoteManager) stopRelay() {
	rm.mu.Lock()
	rm.relayGen++
	cancel := rm.relayCancel
	rm.relayCancel = nil
	rm.relayConfig = ""
	rm.relayStatus = "off"
	rm.relayErr = ""
	rm.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (rm *RemoteManager) setRelayStatus(gen uint64, status, errMsg string) bool {
	rm.mu.Lock()
	if rm.relayGen != gen {
		rm.mu.Unlock()
		return false
	}
	rm.relayStatus = status
	rm.relayErr = errMsg
	rm.mu.Unlock()
	rm.broadcastStatus()
	return true
}

func dialWSWithToken(wsURL, token string) (*websocket.Conn, error) {
	return dialWSWithTokenCtx(context.Background(), wsURL, token)
}

func dialWSWithTokenCtx(ctx context.Context, wsURL, token string) (*websocket.Conn, error) {
	u, err := url.Parse(wsURL)
	if err != nil {
		return nil, err
	}
	originScheme := "http"
	if u.Scheme == "wss" {
		originScheme = "https"
	}
	cfg, err := websocket.NewConfig(wsURL, originScheme+"://"+u.Host)
	if err != nil {
		return nil, err
	}
	if cfg.Header == nil {
		cfg.Header = http.Header{}
	}
	if token != "" {
		cfg.Header.Set("Authorization", "Bearer "+token)
	}
	port := u.Port()
	if port == "" {
		if u.Scheme == "wss" {
			port = "443"
		} else {
			port = "80"
		}
	}
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 20 * time.Second}
	var rawConn net.Conn
	if u.Scheme == "wss" {
		tlsDialer := &tls.Dialer{NetDialer: d, Config: cfg.TlsConfig}
		rawConn, err = tlsDialer.DialContext(dialCtx, "tcp", net.JoinHostPort(u.Hostname(), port))
	} else {
		rawConn, err = d.DialContext(dialCtx, "tcp", net.JoinHostPort(u.Hostname(), port))
	}
	if err != nil {
		return nil, err
	}
	if dl, ok := dialCtx.Deadline(); ok {
		_ = rawConn.SetDeadline(dl)
	}
	ws, err := websocket.NewClient(cfg, rawConn)
	if err != nil {
		_ = rawConn.Close()
		return nil, err
	}
	_ = rawConn.SetDeadline(time.Time{})
	return ws, nil
}

func (rm *RemoteManager) relayLoop(ctx context.Context, gen uint64, base, token string) {
	backoff := time.Second
	lastDisconnectErr := ""
	for {
		if ctx.Err() != nil {
			return
		}
		if !rm.setRelayStatus(gen, "connecting", lastDisconnectErr) {
			return
		}

		hostURL := base + "/relay/host?deviceId=" + url.QueryEscape(rm.deviceID)
		if token != "" {
			hostURL += "&token=" + url.QueryEscape(token)
		}
		ws, err := dialWSWithTokenCtx(ctx, hostURL, token)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			rm.setRelayStatus(gen, "error", err.Error())
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 15*time.Second {
				backoff *= 2
			}
			continue
		}
		if ctx.Err() != nil {
			_ = ws.Close()
			return
		}

		// Authenticate host identity with relay challenge-response (TOFU).
		if err := rm.authenticateRelayHost(ws); err != nil {
			_ = ws.Close()
			if ctx.Err() != nil {
				return
			}
			rm.setRelayStatus(gen, "error", err.Error())
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 15*time.Second {
				backoff *= 2
			}
			continue
		}
		if ctx.Err() != nil {
			_ = ws.Close()
			return
		}

		connectedAt := time.Now()
		lastDisconnectErr = ""
		if !rm.setRelayStatus(gen, "connected", "") {
			_ = ws.Close()
			return
		}

		var writeMu sync.Mutex
		sendCtrl := func(msg relayControlMsg) error {
			writeMu.Lock()
			defer writeMu.Unlock()
			return sendWSJSON(ws, msg)
		}

		// Stop control WS when context cancels, and send bidirectional keepalive
		// pings so reverse proxies / NATs / Cloudflare Workers never drop idle
		// control sockets on short proxy_read_timeout windows.
		done := make(chan struct{})
		go func() {
			var pingC <-chan time.Time
			if interval := relayControlPingInterval; interval > 0 {
				t := time.NewTicker(interval)
				defer t.Stop()
				pingC = t.C
			}
			for {
				select {
				case <-ctx.Done():
					_ = ws.Close()
					return
				case <-done:
					return
				case <-pingC:
					if err := sendCtrl(relayControlMsg{Type: "ping"}); err != nil {
						_ = ws.Close()
						return
					}
				}
			}
		}()

		replaced := false
		serverSupportsKeepalive := false
		var recvErr error
		for {
			if serverSupportsKeepalive {
				if timeout := relayControlReadTimeout; timeout > 0 {
					_ = ws.SetReadDeadline(time.Now().Add(timeout))
				}
			}
			var raw string
			if err := websocket.Message.Receive(ws, &raw); err != nil {
				recvErr = err
				break
			}
			var msg relayControlMsg
			if json.Unmarshal([]byte(raw), &msg) != nil {
				continue
			}
			switch msg.Type {
			case "ping":
				serverSupportsKeepalive = true
				_ = sendCtrl(relayControlMsg{Type: "pong"})
			case "pong":
				serverSupportsKeepalive = true
			case "error":
				if msg.Code == "replaced" {
					replaced = true
					if strings.TrimSpace(msg.Message) != "" {
						lastDisconnectErr = strings.TrimSpace(msg.Message)
					} else {
						lastDisconnectErr = "同一设备指纹已在其他位置连接 Relay"
					}
				}
			case "accept":
				if msg.SessionID != "" {
					go rm.acceptRelaySession(ctx, base, token, msg.SessionID)
				}
			}
		}
		close(done)
		_ = ws.Close()
		if ctx.Err() != nil {
			return
		}

		uptime := time.Since(connectedAt)
		if !replaced && recvErr != nil {
			lastDisconnectErr = fmt.Sprintf("Relay 连接断开（%v），正在重连…", recvErr)
		}
		logf("remote relay disconnected after %s (replaced=%v): %v", uptime.Round(time.Millisecond), replaced, recvErr)

		// Apply backoff before reconnecting so a proxy timeout or duplicate-host
		// replacement never turns into a 0ms connect/disconnect storm.
		wait := time.Second
		if replaced {
			if backoff < 10*time.Second {
				backoff = 10 * time.Second
			}
			wait = backoff
			if backoff < 30*time.Second {
				backoff *= 2
			}
		} else if uptime < 15*time.Second {
			wait = backoff
			if backoff < 15*time.Second {
				backoff *= 2
			}
		} else {
			backoff = time.Second
			wait = time.Second
		}
		if !rm.setRelayStatus(gen, "connecting", lastDisconnectErr) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (rm *RemoteManager) authenticateRelayHost(ws *websocket.Conn) error {
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	defer ws.SetReadDeadline(time.Time{})

	var chRaw string
	if err := websocket.Message.Receive(ws, &chRaw); err != nil {
		return fmt.Errorf("读取 Relay 挑战失败: %w", err)
	}
	var ch relayControlMsg
	if err := json.Unmarshal([]byte(chRaw), &ch); err != nil || ch.Type != "challenge" || ch.Nonce == "" {
		return errors.New("Relay 握手挑战格式无效")
	}
	sig := ed25519.Sign(rm.hostPriv, relayHostChallengeMessage(rm.deviceID, ch.Nonce))
	if err := sendWSJSON(ws, relayControlMsg{
		Type:       "register",
		HostPubKey: rm.hostPubB64,
		Signature:  b64uEncode(sig),
	}); err != nil {
		return err
	}
	var respRaw string
	if err := websocket.Message.Receive(ws, &respRaw); err != nil {
		return fmt.Errorf("读取 Relay 注册结果失败: %w", err)
	}
	var resp relayControlMsg
	if err := json.Unmarshal([]byte(respRaw), &resp); err != nil {
		return errors.New("Relay 注册响应格式无效")
	}
	if resp.Type == "error" {
		if resp.Message != "" {
			return errors.New(resp.Message)
		}
		return errors.New("Relay 拒绝主机注册")
	}
	if resp.Type != "registered" {
		return fmt.Errorf("意外的 Relay 响应类型: %s", resp.Type)
	}
	return nil
}

func (rm *RemoteManager) acceptRelaySession(ctx context.Context, base, token, sessionID string) {
	if ctx.Err() != nil {
		return
	}
	acceptURL := base + "/relay/accept/" + url.PathEscape(sessionID)
	if token != "" {
		acceptURL += "?token=" + url.QueryEscape(token)
	}
	ws, err := dialWSWithTokenCtx(ctx, acceptURL, token)
	if err != nil {
		return
	}
	rm.handleRemoteConn(ws, "relay:"+sessionID)
}
