package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/types/logger"

	"embermesh/internal/quota"
)

const (
	meshDialTimeout        = 5 * time.Second
	meshTTFBTimeout        = 180 * time.Second
	peerDiscoveryInterval  = 12 * time.Second
	peerPingTimeout        = 3 * time.Second
	peerStatusFetchTimeout = 4 * time.Second
)

// Node owns the embedded user-space Tailscale tsnet server, non-blocking state machine,
// peer discovery & Ping telemetry, and dedicated streaming HTTP transport.
type Node struct {
	Server   *tsnet.Server
	Hostname string

	mu              sync.RWMutex
	lc              *local.Client
	guard           *Guard
	transport       *http.Transport
	statusClient    *http.Client
	httpServer      *http.Server
	state           string
	authURL         string
	selfNodeID      string
	selfUserID      tailcfg.UserID
	selfIP          string
	pairingSecret   string
	blockedIDs      map[string]struct{}
	peers           map[string]quota.PeerNode
	onLoginRequired func(string)
	onPeersUpdated  func()
	cancel          context.CancelFunc
	started         bool
}

// NewNode constructs an unstarted tsnet.Server with persisted state under dataDir/tsnet
// and silent backend logs (combined with ts_omit_logtail build tag).
func NewNode(dataDir, hostname, authKey, controlURL string) (*Node, error) {
	if strings.TrimSpace(hostname) == "" {
		h, err := os.Hostname()
		if err != nil || strings.TrimSpace(h) == "" {
			h = "node"
		}
		hostname = h
	}
	tsDir := filepath.Join(dataDir, "tsnet")
	if err := os.MkdirAll(tsDir, 0o700); err != nil {
		return nil, err
	}
	emHost := "em-" + sanitizeHostname(hostname)
	srv := &tsnet.Server{
		Hostname:   emHost,
		Dir:        tsDir,
		AuthKey:    strings.TrimSpace(authKey),
		ControlURL: strings.TrimSpace(controlURL),
		Logf:       logger.Discard,
		UserLogf:   func(string, ...any) {},
	}
	return &Node{
		Server:     srv,
		Hostname:   emHost,
		state:      "Starting",
		blockedIDs: make(map[string]struct{}),
		peers:      make(map[string]quota.PeerNode),
	}, nil
}

func (n *Node) SetCallbacks(onLoginRequired func(string), onPeersUpdated func()) {
	n.mu.Lock()
	n.onLoginRequired = onLoginRequired
	n.onPeersUpdated = onPeersUpdated
	n.mu.Unlock()
}

func (n *Node) UpdateAuthConfig(pairingSecret string, blockedIDs []string) {
	n.mu.Lock()
	n.pairingSecret = strings.TrimSpace(pairingSecret)
	n.blockedIDs = make(map[string]struct{}, len(blockedIDs))
	for _, id := range blockedIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			n.blockedIDs[trimmed] = struct{}{}
		}
	}
	guard := n.guard
	for k, p := range n.peers {
		_, blocked := n.blockedIDs[p.NodeID]
		if !blocked {
			_, blocked = n.blockedIDs[p.Hostname]
		}
		p.IsBlocked = blocked
		n.peers[k] = p
	}
	n.mu.Unlock()

	if guard != nil {
		guard.UpdatePolicy(pairingSecret, blockedIDs)
	}
}

func (n *Node) PairingSecret() string {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.pairingSecret
}

// Start brings up tsnet non-blockingly via LocalClient + WatchIPNBus (never calls blocking Up).
func (n *Node) Start(parentCtx context.Context, inboundHandler http.Handler) error {
	if n == nil || n.Server == nil {
		return fmt.Errorf("mesh node is not initialized")
	}
	n.mu.Lock()
	if n.started {
		n.mu.Unlock()
		return nil
	}
	n.started = true
	n.mu.Unlock()

	lc, err := n.Server.LocalClient()
	if err != nil {
		return fmt.Errorf("init tsnet local client: %w", err)
	}

	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialCtx, cancel := context.WithTimeout(ctx, meshDialTimeout)
			defer cancel()
			return n.Server.Dial(dialCtx, network, addr)
		},
		DisableCompression:    true,
		ResponseHeaderTimeout: meshTTFBTimeout,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
	}

	n.mu.Lock()
	blockedSlice := make([]string, 0, len(n.blockedIDs))
	for id := range n.blockedIDs {
		blockedSlice = append(blockedSlice, id)
	}
	n.lc = lc
	n.guard = NewGuard(lc, n.selfUserID, n.pairingSecret, blockedSlice)
	n.transport = transport
	n.statusClient = &http.Client{Transport: transport}
	ctx, cancel := context.WithCancel(parentCtx)
	n.cancel = cancel
	n.mu.Unlock()

	go n.watchStateLoop(ctx, inboundHandler)
	go n.discoveryLoop(ctx)
	return nil
}

func (n *Node) MeshTransport() *http.Transport {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.transport
}

func (n *Node) State() (state, authURL, selfNodeID, selfHostname, selfIP string) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	id := n.selfNodeID
	if id == "" {
		id = n.Hostname
	}
	return n.state, n.authURL, id, n.Hostname, n.selfIP
}

func (n *Node) Peers() []quota.PeerNode {
	n.mu.RLock()
	defer n.mu.RUnlock()
	out := make([]quota.PeerNode, 0, len(n.peers))
	for _, p := range n.peers {
		out = append(out, p.Clone())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Online != out[j].Online {
			return out[i].Online
		}
		if out[i].IsPartner != out[j].IsPartner {
			return !out[i].IsPartner
		}
		return out[i].Hostname < out[j].Hostname
	})
	return out
}

func (n *Node) watchStateLoop(ctx context.Context, inboundHandler http.Handler) {
	n.mu.RLock()
	lc := n.lc
	n.mu.RUnlock()
	if lc == nil {
		return
	}

	watcher, err := lc.WatchIPNBus(ctx, ipn.NotifyInitialState)
	if err != nil {
		return
	}
	defer func() { _ = watcher.Close() }()

	var listenerStarted bool
	for {
		notify, err := watcher.Next()
		if err != nil {
			return
		}
		if notify.BrowseToURL != nil && strings.TrimSpace(*notify.BrowseToURL) != "" {
			n.handleAuthURL(strings.TrimSpace(*notify.BrowseToURL))
		}
		if notify.State == nil {
			continue
		}
		stateStr := notify.State.String()
		n.mu.Lock()
		n.state = stateStr
		n.mu.Unlock()

		switch *notify.State {
		case ipn.NeedsLogin:
			if st, err := lc.StatusWithoutPeers(ctx); err == nil && st != nil && strings.TrimSpace(st.AuthURL) != "" {
				n.handleAuthURL(strings.TrimSpace(st.AuthURL))
			}
			n.notifyPeersUpdated()
		case ipn.Running:
			n.syncSelfIdentity(ctx)
			n.mu.Lock()
			n.authURL = ""
			n.mu.Unlock()
			if !listenerStarted && inboundHandler != nil {
				listenerStarted = true
				go n.serveInternalListener(ctx, inboundHandler)
			}
			go n.RefreshPeers(ctx)
		default:
			n.notifyPeersUpdated()
		}
	}
}

func (n *Node) handleAuthURL(u string) {
	n.mu.Lock()
	changed := n.authURL != u
	n.authURL = u
	cb := n.onLoginRequired
	n.mu.Unlock()
	if changed && cb != nil {
		cb(u)
	}
}

func (n *Node) syncSelfIdentity(ctx context.Context) {
	n.mu.RLock()
	lc := n.lc
	guard := n.guard
	n.mu.RUnlock()
	if lc == nil {
		return
	}
	st, err := lc.StatusWithoutPeers(ctx)
	if err != nil || st == nil || st.Self == nil {
		return
	}
	n.mu.Lock()
	if st.Self.ID != "" {
		n.selfNodeID = string(st.Self.ID)
	}
	if st.Self.UserID != 0 {
		n.selfUserID = st.Self.UserID
	}
	if len(st.Self.TailscaleIPs) > 0 {
		n.selfIP = st.Self.TailscaleIPs[0].String()
	}
	n.mu.Unlock()

	if guard != nil && st.Self.UserID != 0 {
		guard.SetSelfUserID(st.Self.UserID)
	}
}

func (n *Node) serveInternalListener(ctx context.Context, inboundHandler http.Handler) {
	ln, err := n.Server.Listen("tcp", ":80")
	if err != nil {
		return
	}
	n.mu.RLock()
	guard := n.guard
	n.mu.RUnlock()

	handler := inboundHandler
	if guard != nil {
		handler = guard.AuthMiddleware(inboundHandler)
	}

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 15 * time.Second,
	}
	n.mu.Lock()
	n.httpServer = srv
	n.mu.Unlock()

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	_ = srv.Serve(ln)
}

func (n *Node) discoveryLoop(ctx context.Context) {
	ticker := time.NewTicker(peerDiscoveryInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n.RefreshPeers(ctx)
		}
	}
}

// RefreshPeers scans reachable em-* peers, runs Disco Pings for P2P/DERP RTT,
// and pulls /internal/v1/status directly over peer virtual IPs.
func (n *Node) RefreshPeers(ctx context.Context) {
	n.mu.RLock()
	lc := n.lc
	state := n.state
	selfUID := n.selfUserID
	n.mu.RUnlock()
	if lc == nil || state != ipn.Running.String() {
		return
	}

	stCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	st, err := lc.Status(stCtx)
	cancel()
	if err != nil || st == nil {
		return
	}
	if st.Self != nil && selfUID == 0 && st.Self.UserID != 0 {
		n.syncSelfIdentity(ctx)
		selfUID = st.Self.UserID
	}

	var wg sync.WaitGroup
	discovered := make(map[string]quota.PeerNode)
	var discMu sync.Mutex

	for _, ps := range st.Peer {
		if ps == nil {
			continue
		}
		if !isEmberMeshPeer(ps.HostName, ps.DNSName) {
			continue
		}

		nodeID := string(ps.ID)
		if nodeID == "" {
			nodeID = ps.HostName
		}
		isPartner := ps.IsTagged() || (selfUID != 0 && ps.UserID != selfUID)

		n.mu.RLock()
		_, blocked := n.blockedIDs[nodeID]
		if !blocked {
			_, blocked = n.blockedIDs[ps.HostName]
		}
		prev, hasPrev := n.peers[nodeID]
		n.mu.RUnlock()

		peerNode := quota.PeerNode{
			NodeID:         nodeID,
			Hostname:       ps.HostName,
			IsPartner:      isPartner,
			IsBlocked:      blocked,
			Online:         ps.Online,
			ConnectionMode: "offline",
		}
		if len(ps.TailscaleIPs) > 0 {
			peerNode.TailscaleIP = ps.TailscaleIPs[0].String()
		}
		if !ps.Online || len(ps.TailscaleIPs) == 0 {
			if hasPrev {
				peerNode.Status = prev.Status.Clone()
				peerNode.LastSyncUnix = prev.LastSyncUnix
			}
			discMu.Lock()
			discovered[nodeID] = peerNode
			discMu.Unlock()
			continue
		}

		peerIP := ps.TailscaleIPs[0]
		wg.Add(1)
		go func(pn quota.PeerNode) {
			defer wg.Done()

			// 1. Trigger UDP hole-punching and RTT measurement via PingDisco.
			pingCtx, pingCancel := context.WithTimeout(ctx, peerPingTimeout)
			pingRes, pingErr := lc.Ping(pingCtx, peerIP, tailcfg.PingDisco)
			pingCancel()
			if pingErr == nil && pingRes != nil && pingRes.Err == "" {
				pn.LatencyMs = int(pingRes.LatencySeconds * 1000)
				if strings.TrimSpace(pingRes.Endpoint) != "" {
					pn.ConnectionMode = "p2p"
				} else {
					pn.ConnectionMode = "derp"
					pn.DERPRegion = strings.TrimSpace(pingRes.DERPRegionCode)
				}
			} else if strings.TrimSpace(ps.CurAddr) != "" {
				pn.ConnectionMode = "p2p"
			} else {
				pn.ConnectionMode = "derp"
				pn.DERPRegion = strings.TrimSpace(ps.Relay)
			}

			// 2. Query /internal/v1/status directly via Tailscale virtual IP.
			status, fetchErr := n.fetchPeerStatus(ctx, pn.TailscaleIP)
			if fetchErr == nil && status != nil {
				pn.Status = status
				pn.LastSyncUnix = time.Now().Unix()
				pn.Error = ""
			} else {
				if hasPrev && prev.Status != nil {
					pn.Status = prev.Status.Clone()
					pn.LastSyncUnix = prev.LastSyncUnix
				}
				if fetchErr != nil {
					pn.Error = fetchErr.Error()
				}
			}

			discMu.Lock()
			discovered[pn.NodeID] = pn
			discMu.Unlock()
		}(peerNode)
	}

	wg.Wait()

	n.mu.Lock()
	n.peers = discovered
	n.mu.Unlock()
	n.notifyPeersUpdated()
}

func (n *Node) fetchPeerStatus(ctx context.Context, peerIP string) (*quota.NodeStatus, error) {
	n.mu.RLock()
	client := n.statusClient
	secret := n.pairingSecret
	selfNodeID := n.selfNodeID
	if selfNodeID == "" {
		selfNodeID = n.Hostname
	}
	n.mu.RUnlock()
	if client == nil {
		return nil, errors.New("mesh client not initialized")
	}

	reqCtx, cancel := context.WithTimeout(ctx, peerStatusFetchTimeout)
	defer cancel()
	urlStr := fmt.Sprintf("http://%s:80/internal/v1/status", peerIP)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, urlStr, nil)
	if err != nil {
		return nil, err
	}
	SignRequest(req, secret, selfNodeID, time.Now())

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		reason := strings.TrimSpace(resp.Header.Get(HeaderRejectReason))
		if reason != "" {
			return nil, fmt.Errorf("status %d (%s)", resp.StatusCode, reason)
		}
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	var st quota.NodeStatus
	if err := json.Unmarshal(body, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// ApplyPiggybackTelemetry updates a peer's cached primary quota window in 0ms from proxied response headers.
func (n *Node) ApplyPiggybackTelemetry(nodeID, provider string, remainingPct float64, resetUnix int64) {
	if strings.TrimSpace(nodeID) == "" || strings.TrimSpace(provider) == "" {
		return
	}
	canonProv := quota.CanonicalProvider(provider)

	n.mu.Lock()
	p, ok := n.peers[nodeID]
	if !ok || p.Status == nil {
		n.mu.Unlock()
		return
	}
	targetIdx := -1
	for i := range p.Status.Providers {
		if quota.CanonicalProvider(p.Status.Providers[i].Provider) != canonProv {
			continue
		}
		if _, found := quota.FindShortWindow(&p.Status.Providers[i]); found {
			targetIdx = i
		}
		break
	}
	updated := false
	if targetIdx >= 0 {
		nextStatus := p.Status.Clone()
		prov := &nextStatus.Providers[targetIdx]
		if w, found := quota.FindShortWindow(prov); found {
			nowUnix := time.Now().Unix()
			w.RemainingPct = remainingPct
			if resetUnix > 0 {
				w.ResetAtUnix = resetUnix
			}
			if remainingPct <= 0 {
				w.State = quota.WindowStateExhausted
			} else if w.State == quota.WindowStateIdleUnstarted && remainingPct < 100 {
				w.State = quota.WindowStateActive
			}
			prov.UpdatedAtUnix = nowUnix
			prov.TelemetrySource = "piggyback_header"
			p.Status = nextStatus
			p.LastSyncUnix = nowUnix
			n.peers[nodeID] = p
			updated = true
		}
	}
	n.mu.Unlock()

	if updated {
		n.notifyPeersUpdated()
	}
}

// RequestInteractiveLogin returns the current Tailscale AuthURL or initiates interactive login.
func (n *Node) RequestInteractiveLogin(ctx context.Context) (string, error) {
	n.mu.RLock()
	lc := n.lc
	cachedURL := n.authURL
	n.mu.RUnlock()
	if cachedURL != "" {
		return cachedURL, nil
	}
	if lc == nil {
		return "", errors.New("mesh node not started")
	}
	if err := lc.StartLoginInteractive(ctx); err != nil {
		return "", err
	}
	st, err := lc.StatusWithoutPeers(ctx)
	if err != nil {
		return "", err
	}
	if st != nil && strings.TrimSpace(st.AuthURL) != "" {
		n.handleAuthURL(strings.TrimSpace(st.AuthURL))
		return strings.TrimSpace(st.AuthURL), nil
	}
	return "", nil
}

func (n *Node) notifyPeersUpdated() {
	n.mu.RLock()
	cb := n.onPeersUpdated
	n.mu.RUnlock()
	if cb != nil {
		cb()
	}
}

func (n *Node) Close() error {
	if n == nil {
		return nil
	}
	n.mu.Lock()
	cancel := n.cancel
	httpSrv := n.httpServer
	n.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if httpSrv != nil {
		shutdownCtx, c := context.WithTimeout(context.Background(), 2*time.Second)
		_ = httpSrv.Shutdown(shutdownCtx)
		c()
	}
	if n.Server == nil {
		return nil
	}
	return n.Server.Close()
}

func isEmberMeshPeer(hostName, dnsName string) bool {
	h := strings.ToLower(strings.TrimSpace(hostName))
	d := strings.ToLower(strings.TrimSpace(dnsName))
	return strings.HasPrefix(h, "em-") || strings.HasPrefix(d, "em-")
}

func sanitizeHostname(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else if r == '_' || r == ' ' || r == '.' {
			b.WriteRune('-')
		}
	}
	res := strings.Trim(b.String(), "-")
	if res == "" {
		return "node"
	}
	return res
}
