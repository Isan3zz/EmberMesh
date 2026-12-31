package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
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
	meshDialTimeout           = 5 * time.Second
	meshTTFBTimeout           = 180 * time.Second
	peerDiscoveryInterval     = 12 * time.Second
	peerPingTimeout           = 3 * time.Second
	peerStatusFetchTimeout    = 4 * time.Second
	maxPeerRefreshConcurrency = 8
)

// Node owns the embedded user-space Tailscale tsnet server, non-blocking state machine,
// peer discovery & Ping telemetry, and dedicated streaming HTTP transport.
type Node struct {
	Server   *tsnet.Server
	Hostname string

	refreshMu         sync.Mutex
	mu                sync.RWMutex
	lc                *local.Client
	guard             *Guard
	transport         *http.Transport
	statusClient      *http.Client
	httpServer        *http.Server
	state             string
	authURL           string
	selfNodeID        string
	selfUserID        tailcfg.UserID
	selfAccount       string
	selfIP            string
	blockedIDs        map[string]struct{}
	peers             map[string]quota.PeerNode
	piggybackObserved map[string]time.Time
	peerLastPollStart map[string]time.Time
	onLoginRequired   func(string)
	onPeersUpdated    func()
	cancel            context.CancelFunc
	started           bool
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
		Server:            srv,
		Hostname:          emHost,
		state:             "Starting",
		blockedIDs:        make(map[string]struct{}),
		peers:             make(map[string]quota.PeerNode),
		piggybackObserved: make(map[string]time.Time),
		peerLastPollStart: make(map[string]time.Time),
	}, nil
}

func (n *Node) SetCallbacks(onLoginRequired func(string), onPeersUpdated func()) {
	n.mu.Lock()
	n.onLoginRequired = onLoginRequired
	n.onPeersUpdated = onPeersUpdated
	n.mu.Unlock()
}

func (n *Node) UpdateAuthConfig(blockedIDs []string) {
	n.mu.Lock()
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
		guard.UpdatePolicy(blockedIDs)
	}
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
	n.guard = NewGuard(lc, n.selfUserID, blockedSlice)
	n.guard.SetSelfUserResolver(n.syncSelfIdentity)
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

func (n *Node) Account() string {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.selfAccount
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

func (n *Node) syncSelfIdentity(ctx context.Context) tailcfg.UserID {
	n.mu.RLock()
	lc := n.lc
	guard := n.guard
	n.mu.RUnlock()
	if lc == nil {
		return 0
	}
	syncCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	st, err := lc.StatusWithoutPeers(syncCtx)
	if err != nil || st == nil || st.Self == nil {
		n.mu.RLock()
		uid := n.selfUserID
		n.mu.RUnlock()
		return uid
	}
	acct := resolveUserAccountLabel(st.User, st.Self.UserID)
	if acct == "" {
		if prefs, pErr := lc.GetPrefs(syncCtx); pErr == nil && prefs != nil && prefs.Persist != nil {
			acct = firstNonEmptyAccount(prefs.Persist.UserProfile.LoginName, prefs.Persist.UserProfile.DisplayName)
		}
	}
	n.mu.Lock()
	if st.Self.ID != "" {
		n.selfNodeID = string(st.Self.ID)
	}
	if st.Self.UserID != 0 {
		n.selfUserID = st.Self.UserID
	}
	if acct != "" {
		n.selfAccount = acct
	}
	uid := n.selfUserID
	if ip, ok := selectPreferredIP(st.Self.TailscaleIPs); ok {
		n.selfIP = ip.String()
	}
	n.mu.Unlock()

	if guard != nil && uid != 0 {
		guard.SetSelfUserID(uid)
	}
	return uid
}

func (n *Node) serveInternalListener(ctx context.Context, inboundHandler http.Handler) {
	// Ensure selfUserID is synced eagerly before accepting inbound peer requests.
	n.mu.RLock()
	needSync := n.selfUserID == 0
	n.mu.RUnlock()
	if needSync {
		n.syncSelfIdentity(ctx)
	}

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
	if ctx.Err() != nil {
		return
	}
	n.refreshMu.Lock()
	defer n.refreshMu.Unlock()
	if ctx.Err() != nil {
		return
	}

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
	if acct := resolveUserAccountLabel(st.User, selfUID); acct != "" {
		n.mu.Lock()
		n.selfAccount = acct
		n.mu.Unlock()
	}

	var wg sync.WaitGroup
	sem := make(chan struct{}, maxPeerRefreshConcurrency)
	discovered := make(map[string]quota.PeerNode)
	pollStarts := make(map[string]time.Time)
	refreshStart := time.Now()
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
		isPartner := ps.IsTagged() || selfUID == 0 || ps.UserID != selfUID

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
		peerIP, hasIP := selectPreferredIP(ps.TailscaleIPs)
		if hasIP {
			peerNode.TailscaleIP = peerIP.String()
		}
		if !ps.Online || !hasIP {
			if hasPrev {
				peerNode.Status = prev.Status.Clone()
				peerNode.LastSyncUnix = prev.LastSyncUnix
			}
			discMu.Lock()
			discovered[nodeID] = peerNode
			discMu.Unlock()
			continue
		}

		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return
		}
		wg.Add(1)
		go func(pn quota.PeerNode, curAddr, relay string, prevPeer quota.PeerNode, hadPrev bool) {
			defer wg.Done()
			defer func() { <-sem }()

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
			} else if strings.TrimSpace(curAddr) != "" {
				pn.ConnectionMode = "p2p"
			} else {
				pn.ConnectionMode = "derp"
				pn.DERPRegion = strings.TrimSpace(relay)
			}

			// 2. Query /internal/v1/status directly via Tailscale virtual IP.
			pollStartedAt := time.Now()
			status, fetchErr := n.fetchPeerStatus(ctx, pn.TailscaleIP)
			var recordedPollStart time.Time
			if fetchErr == nil && status != nil {
				pn.Status = status
				pn.LastSyncUnix = time.Now().Unix()
				pn.Error = ""
				recordedPollStart = pollStartedAt
			} else {
				if hadPrev && prevPeer.Status != nil {
					pn.Status = prevPeer.Status.Clone()
					pn.LastSyncUnix = prevPeer.LastSyncUnix
				}
				if fetchErr != nil {
					pn.Error = fetchErr.Error()
				}
			}

			discMu.Lock()
			discovered[pn.NodeID] = pn
			if !recordedPollStart.IsZero() {
				pollStarts[pn.NodeID] = recordedPollStart
			}
			discMu.Unlock()
		}(peerNode, ps.CurAddr, ps.Relay, prev, hasPrev)
	}

	wg.Wait()
	if ctx.Err() != nil {
		return
	}

	n.commitDiscoveredPeers(discovered, pollStarts, refreshStart)
	n.notifyPeersUpdated()
}

func (n *Node) commitDiscoveredPeers(discovered map[string]quota.PeerNode, pollStarts map[string]time.Time, fallbackStart time.Time) {
	n.mu.Lock()
	if n.peerLastPollStart == nil {
		n.peerLastPollStart = make(map[string]time.Time)
	}
	for id, pn := range discovered {
		compareStart := fallbackStart
		if ps, ok := pollStarts[id]; ok && !ps.IsZero() {
			compareStart = ps
			n.peerLastPollStart[id] = ps
		}
		if existing, ok := n.peers[id]; ok {
			if merged, changed := mergeFreshPiggyback(existing, pn, n.piggybackObserved, compareStart); changed {
				pn = merged
			}
		}
		// Refresh IsBlocked from live blockedIDs so concurrent UpdateAuthConfig calls are never overwritten.
		_, blocked := n.blockedIDs[pn.NodeID]
		if !blocked && pn.Hostname != "" {
			_, blocked = n.blockedIDs[pn.Hostname]
		}
		pn.IsBlocked = blocked
		discovered[id] = pn
	}
	for id := range n.peerLastPollStart {
		if _, exists := discovered[id]; !exists {
			delete(n.peerLastPollStart, id)
		}
	}
	for key, obsAt := range n.piggybackObserved {
		sep := strings.IndexByte(key, '|')
		if sep <= 0 {
			delete(n.piggybackObserved, key)
			continue
		}
		nodeID := key[:sep]
		if _, exists := discovered[nodeID]; !exists {
			delete(n.piggybackObserved, key)
			continue
		}
		if ps, ok := pollStarts[nodeID]; ok && !ps.IsZero() && !obsAt.After(ps) {
			delete(n.piggybackObserved, key)
		}
	}
	n.peers = discovered
	n.mu.Unlock()
}

func (n *Node) fetchPeerStatus(ctx context.Context, peerIP string) (*quota.NodeStatus, error) {
	n.mu.RLock()
	client := n.statusClient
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
	urlStr := peerHTTPBaseURL(peerIP) + "/internal/v1/status"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, urlStr, nil)
	if err != nil {
		return nil, err
	}
	if src := strings.TrimSpace(selfNodeID); src != "" {
		req.Header.Set(HeaderSourceNode, src)
	}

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
	n.ApplyPiggybackPoolTelemetry(nodeID, provider, "", remainingPct, resetUnix)
}

// ApplyPiggybackPoolTelemetry updates a peer's cached primary quota window (targeting a specific
// sub-pool when poolID != "" on multi-pool providers such as Antigravity) in 0ms from proxied response headers.
func (n *Node) ApplyPiggybackPoolTelemetry(nodeID, provider, poolID string, remainingPct float64, resetUnix int64) {
	nodeID = strings.TrimSpace(nodeID)
	canonProv := quota.CanonicalProvider(provider)
	poolID = strings.TrimSpace(poolID)
	if nodeID == "" || canonProv == "" {
		return
	}

	now := time.Now()
	nowUnix := now.Unix()

	n.mu.Lock()
	p, ok := n.peers[nodeID]
	if !ok || p.Status == nil {
		n.mu.Unlock()
		return
	}
	targetIdx := -1
	for i := range p.Status.Providers {
		if quota.CanonicalProvider(p.Status.Providers[i].Provider) == canonProv {
			targetIdx = i
			break
		}
	}
	updated := false
	if targetIdx >= 0 {
		nextStatus := p.Status.Clone()
		prov := &nextStatus.Providers[targetIdx]

		if poolID != "" && len(prov.Pools) > 0 {
			defIdx := defaultPoolIndex(prov.Pools)
			for j := range prov.Pools {
				if prov.Pools[j].ID != poolID {
					continue
				}
				if pw, found := findShortWindowInSlice(prov.Pools[j].Windows); found {
					applyPiggybackToWindow(pw, remainingPct, resetUnix)
					if j == defIdx {
						if topW, okTop := quota.FindShortWindow(prov); okTop {
							applyPiggybackToWindow(topW, remainingPct, resetUnix)
						}
					}
					updated = true
				}
				break
			}
		} else {
			if w, found := quota.FindShortWindow(prov); found {
				applyPiggybackToWindow(w, remainingPct, resetUnix)
				if len(prov.Pools) > 0 {
					if defIdx := defaultPoolIndex(prov.Pools); defIdx >= 0 {
						if pw, okPool := findShortWindowInSlice(prov.Pools[defIdx].Windows); okPool {
							applyPiggybackToWindow(pw, remainingPct, resetUnix)
						}
					}
				}
				updated = true
			}
		}

		if updated {
			prov.UpdatedAtUnix = nowUnix
			prov.TelemetrySource = "piggyback_header"
			p.Status = nextStatus
			p.LastSyncUnix = nowUnix
			n.peers[nodeID] = p
			if n.piggybackObserved == nil {
				n.piggybackObserved = make(map[string]time.Time)
			}
			n.piggybackObserved[piggybackObservedKey(nodeID, canonProv, poolID)] = now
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
	for {
		n.mu.RLock()
		u := n.authURL
		n.mu.RUnlock()
		if u != "" {
			return u, nil
		}
		st, err := lc.StatusWithoutPeers(ctx)
		if err != nil {
			return "", err
		}
		if st != nil && strings.TrimSpace(st.AuthURL) != "" {
			u = strings.TrimSpace(st.AuthURL)
			n.handleAuthURL(u)
			return u, nil
		}
		select {
		case <-ctx.Done():
			return "", nil
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// Logout signs out the embedded tsnet profile so the user can sign in with a different Tailscale account.
func (n *Node) Logout(ctx context.Context) error {
	n.mu.RLock()
	lc := n.lc
	guard := n.guard
	n.mu.RUnlock()
	if lc == nil {
		return errors.New("mesh node not started")
	}
	if err := lc.Logout(ctx); err != nil {
		return err
	}
	n.mu.Lock()
	n.state = ipn.NeedsLogin.String()
	n.authURL = ""
	n.selfNodeID = ""
	n.selfUserID = 0
	n.selfAccount = ""
	n.selfIP = ""
	n.peers = make(map[string]quota.PeerNode)
	n.piggybackObserved = make(map[string]time.Time)
	n.peerLastPollStart = make(map[string]time.Time)
	n.mu.Unlock()
	if guard != nil {
		guard.SetSelfUserID(0)
	}
	n.notifyPeersUpdated()
	return nil
}

func resolveUserAccountLabel(users map[tailcfg.UserID]tailcfg.UserProfile, uid tailcfg.UserID) string {
	if uid == 0 || len(users) == 0 {
		return ""
	}
	prof, ok := users[uid]
	if !ok {
		return ""
	}
	return firstNonEmptyAccount(prof.LoginName, prof.DisplayName)
}

func firstNonEmptyAccount(loginName, displayName string) string {
	if v := strings.TrimSpace(loginName); v != "" {
		return v
	}
	return strings.TrimSpace(displayName)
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

func selectPreferredIP(ips []netip.Addr) (netip.Addr, bool) {
	var fallback netip.Addr
	for _, ip := range ips {
		if !ip.IsValid() {
			continue
		}
		if ip.Is4() {
			return ip, true
		}
		if !fallback.IsValid() {
			fallback = ip
		}
	}
	return fallback, fallback.IsValid()
}

func peerHTTPBaseURL(ip string) string {
	return "http://" + net.JoinHostPort(strings.TrimSpace(ip), "80")
}

func piggybackObservedKey(nodeID, canonProvider, poolID string) string {
	return nodeID + "|" + canonProvider + "|" + poolID
}

func defaultPoolIndex(pools []quota.QuotaPool) int {
	if len(pools) == 0 {
		return -1
	}
	for i := range pools {
		if pools[i].ID == "gemini" {
			return i
		}
	}
	return 0
}

func findShortWindowInSlice(windows []quota.QuotaWindow) (*quota.QuotaWindow, bool) {
	if len(windows) == 0 {
		return nil, false
	}
	for i := range windows {
		if windows[i].ID == quota.WindowID5h {
			return &windows[i], true
		}
	}
	return &windows[0], true
}

func applyPiggybackToWindow(w *quota.QuotaWindow, remainingPct float64, resetUnix int64) {
	w.RemainingPct = remainingPct
	if resetUnix > 0 {
		w.ResetAtUnix = resetUnix
	}
	if remainingPct <= 0 {
		w.State = quota.WindowStateExhausted
	} else if w.State == quota.WindowStateIdleUnstarted && remainingPct < 100 {
		w.State = quota.WindowStateActive
	}
}

// mergeFreshPiggyback preserves fresher piggyback_header window telemetry received locally
// after pollStartedAt (avoiding cross-node wall-clock skew against remote UpdatedAtUnix).
func mergeFreshPiggyback(
	existing, fetched quota.PeerNode,
	observed map[string]time.Time,
	pollStartedAt time.Time,
) (quota.PeerNode, bool) {
	if existing.Status == nil || fetched.Status == nil || len(observed) == 0 {
		return fetched, false
	}
	nodeID := strings.TrimSpace(fetched.NodeID)
	if nodeID == "" {
		nodeID = strings.TrimSpace(existing.NodeID)
	}
	if nodeID == "" {
		return fetched, false
	}

	var cloned *quota.NodeStatus
	changed := false
	var latestObsUnix int64

	ensureCloned := func() *quota.NodeStatus {
		if cloned == nil {
			cloned = fetched.Status.Clone()
		}
		return cloned
	}

	for i := range existing.Status.Providers {
		ep := existing.Status.Providers[i]
		canon := quota.CanonicalProvider(ep.Provider)
		if canon == "" {
			continue
		}

		fIdx := -1
		for j := range fetched.Status.Providers {
			if quota.CanonicalProvider(fetched.Status.Providers[j].Provider) == canon {
				fIdx = j
				break
			}
		}
		if fIdx < 0 {
			continue
		}

		fpFetched := fetched.Status.Providers[fIdx]
		if len(ep.Pools) > 0 && len(fpFetched.Pools) > 0 {
			defIdx := defaultPoolIndex(fpFetched.Pools)
			for pi := range ep.Pools {
				ePool := ep.Pools[pi]
				ew, hasEW := findShortWindowInSlice(ePool.Windows)
				if !hasEW {
					continue
				}
				obsAt, hasObs := observed[piggybackObservedKey(nodeID, canon, ePool.ID)]
				if defIdx >= 0 && ePool.ID == fpFetched.Pools[defIdx].ID {
					if legacyAt, okLeg := observed[piggybackObservedKey(nodeID, canon, "")]; okLeg && (!hasObs || legacyAt.After(obsAt)) {
						obsAt = legacyAt
						hasObs = true
					}
				}
				if !hasObs || !obsAt.After(pollStartedAt) {
					continue
				}

				for fj := range fpFetched.Pools {
					if fpFetched.Pools[fj].ID != ePool.ID {
						continue
					}
					fp := &ensureCloned().Providers[fIdx]
					if fw, hasFW := findShortWindowInSlice(fp.Pools[fj].Windows); hasFW {
						fw.RemainingPct = ew.RemainingPct
						fw.ResetAtUnix = ew.ResetAtUnix
						fw.State = ew.State
						if fj == defIdx {
							if topW, okTop := quota.FindShortWindow(fp); okTop {
								topW.RemainingPct = ew.RemainingPct
								topW.ResetAtUnix = ew.ResetAtUnix
								topW.State = ew.State
							}
						}
						fp.UpdatedAtUnix = obsAt.Unix()
						fp.TelemetrySource = "piggyback_header"
						if obsAt.Unix() > latestObsUnix {
							latestObsUnix = obsAt.Unix()
						}
						changed = true
					}
					break
				}
			}
			continue
		}

		obsAt, hasObs := observed[piggybackObservedKey(nodeID, canon, "")]
		if !hasObs || !obsAt.After(pollStartedAt) {
			continue
		}
		ew, hasEW := quota.FindShortWindow(&ep)
		if !hasEW {
			continue
		}
		fp := &ensureCloned().Providers[fIdx]
		if fw, hasFW := quota.FindShortWindow(fp); hasFW {
			fw.RemainingPct = ew.RemainingPct
			fw.ResetAtUnix = ew.ResetAtUnix
			fw.State = ew.State
			if len(fp.Pools) > 0 {
				if defIdx := defaultPoolIndex(fp.Pools); defIdx >= 0 {
					if pw, okP := findShortWindowInSlice(fp.Pools[defIdx].Windows); okP {
						pw.RemainingPct = ew.RemainingPct
						pw.ResetAtUnix = ew.ResetAtUnix
						pw.State = ew.State
					}
				}
			}
			fp.UpdatedAtUnix = obsAt.Unix()
			fp.TelemetrySource = "piggyback_header"
			if obsAt.Unix() > latestObsUnix {
				latestObsUnix = obsAt.Unix()
			}
			changed = true
		}
	}
	if !changed {
		return fetched, false
	}
	fetched.Status = cloned
	if latestObsUnix > fetched.LastSyncUnix {
		fetched.LastSyncUnix = latestObsUnix
	}
	return fetched, true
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
