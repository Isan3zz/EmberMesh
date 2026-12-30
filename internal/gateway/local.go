package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"embermesh/internal/config"
	"embermesh/internal/mesh"
	"embermesh/internal/quota"
)

const (
	// MaxRetryBufferBytes caps request-body buffering for pre-first-byte failover at 32 MiB (PRD R-03).
	MaxRetryBufferBytes  = 32 << 20
	modelPeekBytes       = 4096
	peerCooldownDuration = 15 * time.Second
)

type LocalGatewayDeps struct {
	GetConfig                func() config.Config
	GetSelfStatus            func() quota.NodeStatus
	GetPeers                 func() []quota.PeerNode
	CPABaseURL               func() string
	CPAInternalKey           func() string
	MeshTransport            func() http.RoundTripper
	PeerBaseURL              func(c RouteCandidate) string // optional override for tests; default http://<TailscaleIP>:80
	OnPiggybackTelemetry     func(nodeID, provider string, remainingPct float64, resetUnix int64)
	OnPiggybackPoolTelemetry func(nodeID, provider, poolID string, remainingPct float64, resetUnix int64)
	OnFailover               func(ev quota.FailoverEvent)
	OnOutboundStart          func(cand RouteCandidate, meta RequestMeta, wasFailover bool) func(statusCode int, servedProvider string, remainingPct float64)
	StatusHandler            http.HandlerFunc
	ControlHandler           http.Handler
	SessionStore             *SessionRouteStore
}

// LocalServer listens strictly on 127.0.0.1:<port> and provides universal multi-Agent
// transparent streaming proxying, WebSocket downgrade guard, session-level dynamic routing,
// loopback security guards, and 32 MiB bounded failover.
type LocalServer struct {
	deps           LocalGatewayDeps
	sessionStore   *SessionRouteStore
	loopbackClient *http.Client
	mu             sync.Mutex
	httpServer     *http.Server
	listener       net.Listener
	boundAddr      string
	cooldownMu     sync.RWMutex
	peerCooldown   map[string]time.Time
	streamMu       sync.Mutex
	sessionStreams map[string]map[uint64]context.CancelFunc
	nextStreamID   uint64
}

func NewLocalServer(deps LocalGatewayDeps) *LocalServer {
	store := deps.SessionStore
	if store == nil {
		store = NewSessionRouteStore()
	}
	return &LocalServer{
		deps:           deps,
		sessionStore:   store,
		peerCooldown:   make(map[string]time.Time),
		sessionStreams: make(map[string]map[uint64]context.CancelFunc),
		loopbackClient: &http.Client{
			Transport: &http.Transport{
				DisableCompression:    true,
				ResponseHeaderTimeout: 180 * time.Second,
				MaxIdleConnsPerHost:   16,
				IdleConnTimeout:       90 * time.Second,
			},
		},
	}
}

// SessionStore returns the mutable session route store bound to this local gateway.
func (s *LocalServer) SessionStore() *SessionRouteStore {
	return s.sessionStore
}

func (s *LocalServer) registerSessionStream(sessionID string, cancel context.CancelFunc) func() {
	s.streamMu.Lock()
	if s.sessionStreams == nil {
		s.sessionStreams = make(map[string]map[uint64]context.CancelFunc)
	}
	s.nextStreamID++
	id := s.nextStreamID
	bucket := s.sessionStreams[sessionID]
	if bucket == nil {
		bucket = make(map[uint64]context.CancelFunc)
		s.sessionStreams[sessionID] = bucket
	}
	bucket[id] = cancel
	s.streamMu.Unlock()
	return func() {
		s.streamMu.Lock()
		if b := s.sessionStreams[sessionID]; b != nil {
			delete(b, id)
			if len(b) == 0 {
				delete(s.sessionStreams, sessionID)
			}
		}
		s.streamMu.Unlock()
	}
}

// CancelSessionStreams immediately cancels all in-flight non-terminal agent HTTP/SSE streams
// belonging to sessionID and returns the number of cancelled streams.
func (s *LocalServer) CancelSessionStreams(sessionID string) int {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return 0
	}
	s.streamMu.Lock()
	bucket := s.sessionStreams[sessionID]
	delete(s.sessionStreams, sessionID)
	s.streamMu.Unlock()
	for _, cancel := range bucket {
		cancel()
	}
	return len(bucket)
}

// Start binds strictly to 127.0.0.1:<port> (zero physical LAN exposure) and serves in background.
func (s *LocalServer) Start(port int) error {
	if port <= 0 {
		port = config.DefaultLocalGatewayPort
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", addr)
	if err != nil {
		return fmt.Errorf("bind local gateway %s: %w", addr, err)
	}
	srv := &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 15 * time.Second,
	}

	s.mu.Lock()
	s.listener = ln
	s.httpServer = srv
	s.boundAddr = ln.Addr().String()
	s.mu.Unlock()

	go func() {
		_ = srv.Serve(ln)
	}()
	return nil
}

func (s *LocalServer) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.boundAddr
}

func (s *LocalServer) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	srv := s.httpServer
	s.mu.Unlock()
	if srv == nil {
		return nil
	}
	return srv.Shutdown(ctx)
}

func (s *LocalServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// 0. Unified loopback Host guard across ALL endpoints (blocks DNS Rebinding).
	if !IsAllowedLoopbackHost(r.Host) {
		writeGatewayError(w, http.StatusForbidden, "invalid_host", "forbidden non-loopback host header")
		return
	}

	// 1. Authenticated local control plane (/_embermesh/control/*).
	if strings.HasPrefix(r.URL.Path, "/_embermesh/control/") || r.URL.Path == "/_embermesh/control" {
		if !CheckLayeredOrigin(r, true) {
			writeGatewayError(w, http.StatusForbidden, "forbidden_origin", "cross-origin control requests are forbidden")
			return
		}
		if s.deps.ControlHandler == nil {
			writeGatewayError(w, http.StatusNotFound, "control_unavailable", "local control plane handler is not configured")
			return
		}
		s.deps.ControlHandler.ServeHTTP(w, r)
		return
	}

	// 2. Built-in local loopback read-only telemetry status (/_embermesh/status).
	if s.deps.StatusHandler != nil && r.Method == http.MethodGet && r.URL.Path == "/_embermesh/status" {
		if !CheckLayeredOrigin(r, true) {
			writeGatewayError(w, http.StatusForbidden, "forbidden_origin", "cross-origin status requests are forbidden")
			return
		}
		s.deps.StatusHandler(w, r)
		return
	}

	// The built-in /mcp server was removed; answer stale MCP clients locally.
	if r.URL.Path == "/mcp" || strings.HasPrefix(r.URL.Path, "/mcp/") {
		writeGatewayError(w, http.StatusGone, "mcp_removed",
			"EmberMesh built-in MCP server has been removed; delete the embermesh MCP entry from your agent config")
		return
	}

	// 3. WebSocket Downgrade Guard (TECH_SPEC §4.1): reject WS upgrades with 426 so Agents fall back to HTTP SSE.
	if isWebSocketUpgrade(r) {
		writeGatewayError(w, http.StatusUpgradeRequired, "websocket_disabled",
			"WebSocket transport is disabled by EmberMesh to enable stateless P2P failover; fall back to HTTP SSE")
		return
	}

	// 4. Route prefix stripping & split authentication (TECH_SPEC_WORKBENCH §2.2 & §3.2):
	//    /_s/<sid>[~term] validates per-session random session_token BEFORE global LocalGatewayAPIKey.
	prefix := stripRoutePrefix(r.URL.Path)
	if prefix.Malformed {
		writeGatewayError(w, http.StatusBadRequest, "invalid_route_prefix", "malformed EmberMesh route prefix")
		return
	}

	cfg := s.deps.GetConfig()
	var sessionPolicy SessionRoutePolicy

	if prefix.MatchedSession {
		if !CheckLayeredOrigin(r, true) {
			writeGatewayError(w, http.StatusForbidden, "forbidden_origin", "cross-origin session requests are forbidden")
			return
		}
		pol, ok := s.sessionStore.Get(prefix.SessionID)
		if !ok || !CheckLocalToken(r, pol.SessionToken) {
			writeGatewayError(w, http.StatusUnauthorized, "invalid_session_token", "invalid or unknown session token")
			return
		}
		sessionPolicy = pol
	} else {
		if !CheckLayeredOrigin(r, false) {
			writeGatewayError(w, http.StatusForbidden, "forbidden_origin", "browser cross-origin requests are forbidden")
			return
		}
		if cfg.LocalGatewayAPIKey != "" && !CheckLocalToken(r, cfg.LocalGatewayAPIKey) {
			writeGatewayError(w, http.StatusUnauthorized, "invalid_api_key", "invalid local gateway api key")
			return
		}
	}

	forwardPath := prefix.ForwardPath

	// 5. Peek small prefix for model detection (and expand up to 256 KiB when scanning JSON
	//    requests that didn't expose top-level "model" within the first 4 KiB).
	prefixBuf, bodyRest, bodyExhausted := peekRequestBody(r.Body, forwardPath)

	// 5b. Dual-carrier model@selector extraction & rewrite (TECH_SPEC_WORKBENCH §2.4):
	//     Strip @selector BEFORE provider inference so hostname substrings never mislead provider classification.
	virtualSelector := ""
	virtualContentLenDelta := 0
	if rewrittenPath, cleanModel, sel, ok := rewriteGeminiPathVirtualModel(forwardPath); ok {
		forwardPath = rewrittenPath
		virtualSelector = sel
		_ = cleanModel
	} else if isJSONInferencePath(forwardPath) && len(prefixBuf) > 0 {
		if rewrittenBuf, _, sel, deltaRemoved, ok := rewriteTopLevelJSONVirtualModel(prefixBuf); ok {
			prefixBuf = rewrittenBuf
			virtualSelector = sel
			virtualContentLenDelta = deltaRemoved
		}
	}

	meta := DetectRequestMeta(r.Method, forwardPath, prefixBuf)
	meta.SessionID = prefix.SessionID
	meta.Source = prefix.Source

	selfStatus := s.deps.GetSelfStatus()
	peers := s.deps.GetPeers()

	// 6. Compute request-scoped effective routing config without mutating global config.
	effCfg := buildEffectiveRouteConfig(cfg, prefix, sessionPolicy, virtualSelector, selfStatus, peers)

	// Explicit manual remote compliance check (returns 403 compliance_confirm_required).
	if nodeID, needsConfirm := CheckExplicitTargetCompliance(effCfg, selfStatus, peers, meta); needsConfirm {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{
				"type":    "compliance_confirm_required",
				"node_id": nodeID,
				"message": "external node requires corporate confidentiality confirmation before routing",
			},
		})
		return
	}

	candidates := SelectCandidates(effCfg, selfStatus, peers, meta, time.Now())

	if len(candidates) == 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		effMode, effTarget, _ := effCfg.EffectiveRoutingForProvider(meta.PreferredProvider)
		if effMode == config.RoutingModeManual && !isSelfTarget(effCfg, effTarget, selfStatus) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"type":    "target_node_unavailable",
					"node_id": effTarget,
					"message": "pinned target EmberMesh node is offline or unavailable",
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{"message": "no available EmberMesh node for request"},
		})
		return
	}
	if len(candidates) > 1 {
		candidates = s.applyPeerCooldownOrder(candidates, time.Now())
	}

	// 7. Bounded 32 MiB retry buffer (only when multiple candidates exist for failover/smart_burn).
	var bufferedBody []byte
	canRetry := false
	var singleShotBody io.Reader

	if len(candidates) > 1 {
		if bodyExhausted {
			bufferedBody = prefixBuf
			canRetry = true
		} else {
			remainingLimit := int64(MaxRetryBufferBytes - len(prefixBuf) + 1)
			restChunk, readErr := io.ReadAll(io.LimitReader(bodyRest, remainingLimit))
			if readErr != nil {
				http.Error(w, "failed reading request body", http.StatusBadRequest)
				return
			}
			combined := make([]byte, len(prefixBuf)+len(restChunk))
			copy(combined, prefixBuf)
			copy(combined[len(prefixBuf):], restChunk)
			prefixBuf = nil //nolint:ineffassign // release prefix buffer immediately for GC

			if len(combined) <= MaxRetryBufferBytes {
				bufferedBody = combined
				canRetry = true
			} else {
				// Payload exceeded 32 MiB: downgrade to single-shot streaming passthrough (zero OOM).
				singleShotBody = io.MultiReader(bytes.NewReader(combined), bodyRest)
				canRetry = false
			}
		}
	} else {
		if bodyExhausted {
			singleShotBody = bytes.NewReader(prefixBuf)
		} else {
			singleShotBody = io.MultiReader(bytes.NewReader(prefixBuf), bodyRest)
		}
	}

	// 8. Execute across candidates with pre-first-byte failover.
	attempts := candidates
	if !canRetry && len(attempts) > 1 {
		attempts = attempts[:1]
	}

	reqCtx := r.Context()
	if meta.SessionID != "" && meta.Source != "terminal" {
		var cancelReq context.CancelFunc
		reqCtx, cancelReq = context.WithCancel(r.Context())
		unregisterStream := s.registerSessionStream(meta.SessionID, cancelReq)
		defer func() {
			unregisterStream()
			cancelReq()
		}()
	}

	var lastResp *http.Response
	var lastErr error
	var lastCandidate RouteCandidate
	var finishOutbound func(statusCode int, servedProvider string, remainingPct float64)

	for i, cand := range attempts {
		var bodyReader io.Reader
		var contentLen int64
		if canRetry {
			bodyReader = bytes.NewReader(bufferedBody)
			contentLen = int64(len(bufferedBody))
		} else {
			bodyReader = singleShotBody
			contentLen = r.ContentLength
			if contentLen > 0 && virtualContentLenDelta != 0 {
				contentLen -= int64(virtualContentLenDelta)
				if contentLen < 0 {
					contentLen = 0
				}
			}
		}

		if s.deps.OnOutboundStart != nil {
			finishOutbound = s.deps.OnOutboundStart(cand, meta, i > 0)
		}

		resp, err := s.dispatchCandidate(reqCtx, r, forwardPath, cand, selfStatus.NodeID, bodyReader, contentLen)
		lastCandidate = cand

		shouldRetry := false
		failReason := ""
		if err != nil {
			lastErr = err
			if reqCtx.Err() == nil {
				shouldRetry = true
				failReason = "transport_error"
				if !cand.IsSelf {
					s.markPeerCooldown(cand.NodeID, cand.TargetProvider, time.Now())
				}
			}
		} else {
			if !cand.IsSelf && reqCtx.Err() == nil {
				if isPeerCooldownStatus(resp.StatusCode) {
					s.markPeerCooldown(cand.NodeID, cand.TargetProvider, time.Now())
				} else if resp.StatusCode < http.StatusInternalServerError {
					s.clearPeerCooldown(cand.NodeID, cand.TargetProvider)
				}
			}
			if reqCtx.Err() == nil && isRetryableStatus(resp.StatusCode) {
				shouldRetry = true
				failReason = strings.TrimSpace(resp.Header.Get(mesh.HeaderRejectReason))
				if failReason == "" {
					failReason = fmt.Sprintf("http_%d", resp.StatusCode)
				}
			}
		}

		if shouldRetry && i < len(attempts)-1 {
			if finishOutbound != nil {
				finishOutbound(0, "", -1)
				finishOutbound = nil
			}
			if resp != nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
				_ = resp.Body.Close()
			}
			if s.deps.OnFailover != nil {
				s.deps.OnFailover(quota.FailoverEvent{
					SessionID:     meta.SessionID,
					FromNode:      cand.Hostname,
					ToNode:        attempts[i+1].Hostname,
					Provider:      cand.TargetProvider,
					Reason:        failReason,
					TimestampUnix: time.Now().Unix(),
				})
			}
			continue
		}

		lastResp = resp
		lastErr = err
		break
	}

	// Release bounded retry buffer immediately before streaming response body.
	bufferedBody = nil //nolint:ineffassign // release up to 32 MiB buffer before long SSE stream
	prefixBuf = nil    //nolint:ineffassign // release prefix buffer before long SSE stream

	if lastErr != nil && lastResp == nil {
		if finishOutbound != nil {
			finishOutbound(http.StatusBadGateway, lastCandidate.TargetProvider, -1)
		}
		writeGatewayError(w, http.StatusBadGateway, "upstream_unavailable",
			fmt.Sprintf("embermesh upstream unavailable: %v", lastErr))
		return
	}
	defer lastResp.Body.Close()

	// 9. Extract Piggyback telemetry from remote response headers, then strip X-EM-* before returning to Agent.
	servedProv := lastCandidate.TargetProvider
	piggyRem := -1.0
	if !lastCandidate.IsSelf {
		p, poolID, rem, ok := parsePiggyback(lastResp.Header)
		if ok {
			if p != "" {
				servedProv = p
			}
			piggyRem = rem
			resetAt, _ := strconv.ParseInt(strings.TrimSpace(lastResp.Header.Get(mesh.HeaderPrimaryReset)), 10, 64)
			if s.deps.OnPiggybackPoolTelemetry != nil {
				s.deps.OnPiggybackPoolTelemetry(lastCandidate.NodeID, p, poolID, rem, resetAt)
			} else if s.deps.OnPiggybackTelemetry != nil {
				s.deps.OnPiggybackTelemetry(lastCandidate.NodeID, p, rem, resetAt)
			}
		}
	}
	if finishOutbound != nil {
		defer finishOutbound(lastResp.StatusCode, servedProv, piggyRem)
	}

	copyHeadersWithoutEM(w.Header(), lastResp.Header)
	quotaSource := "local"
	if !lastCandidate.IsSelf {
		if lastCandidate.IsPartner {
			quotaSource = "remote-partner"
		} else {
			quotaSource = "remote-own"
		}
	}
	w.Header().Set("X-EmberMesh-Node", lastCandidate.Hostname)
	w.Header().Set("X-EmberMesh-Quota-Source", quotaSource)
	if servedProv != "" {
		w.Header().Set("X-EmberMesh-Provider", servedProv)
	}
	if meta.SessionID != "" {
		w.Header().Set("X-EmberMesh-Session", meta.SessionID)
	}
	w.WriteHeader(lastResp.StatusCode)

	// 10. Zero-buffer real-time SSE flush loop (equivalent to FlushInterval = -1).
	streamDone := make(chan struct{})
	defer close(streamDone)
	if reqCtx.Done() != nil {
		go func(body io.ReadCloser) {
			select {
			case <-reqCtx.Done():
				_ = body.Close()
			case <-streamDone:
			}
		}(lastResp.Body)
	}
	streamResponseBody(w, lastResp.Body)
}

func buildEffectiveRouteConfig(
	cfg config.Config,
	prefix routePrefixInfo,
	sessionPolicy SessionRoutePolicy,
	virtualSelector string,
	selfStatus quota.NodeStatus,
	peers []quota.PeerNode,
) config.Config {
	eff := cfg.Clone()

	// Priority 1: Mutable session policy (/_s/<sid>) when not inheriting tray defaults.
	if prefix.MatchedSession && sessionPolicy.Scope != "" && sessionPolicy.Scope != SessionScopeInherit {
		// Clear minimalist tray per-provider overrides so session route takes strict precedence.
		eff.ProviderRoutes = nil
		if sessionPolicy.AllowCrossProtocolFallback != nil {
			eff.AllowCrossProtocolFallback = *sessionPolicy.AllowCrossProtocolFallback
		}
		switch sessionPolicy.Scope {
		case SessionScopeSmartBurn:
			eff.RoutingMode = config.RoutingModeSmartBurn
			eff.TargetNodeID = ""
		case SessionScopeFailover:
			eff.RoutingMode = config.RoutingModeFailover
			resolved, _ := resolveSelectorTarget(sessionPolicy.TargetNodeID, cfg, selfStatus, peers)
			eff.TargetNodeID = resolved
		default: // SessionScopeManual
			eff.RoutingMode = config.RoutingModeManual
			resolved, _ := resolveSelectorTarget(sessionPolicy.TargetNodeID, cfg, selfStatus, peers)
			eff.TargetNodeID = resolved
		}
		return eff
	}

	// Priority 2: Stateless path selector (/_node/<selector>).
	if prefix.MatchedNode {
		eff.ProviderRoutes = nil
		if isSmartBurnSelector(prefix.NodeSelector) {
			eff.RoutingMode = config.RoutingModeSmartBurn
			eff.TargetNodeID = ""
		} else {
			eff.RoutingMode = config.RoutingModeManual
			resolved, _ := resolveSelectorTarget(prefix.NodeSelector, cfg, selfStatus, peers)
			eff.TargetNodeID = resolved
		}
		return eff
	}

	// Priority 3: Virtual model suffix (model@<selector> in JSON body or Gemini URL path).
	if sel := strings.TrimSpace(virtualSelector); sel != "" {
		eff.ProviderRoutes = nil
		if isSmartBurnSelector(sel) {
			eff.RoutingMode = config.RoutingModeSmartBurn
			eff.TargetNodeID = ""
		} else {
			eff.RoutingMode = config.RoutingModeManual
			resolved, _ := resolveSelectorTarget(sel, cfg, selfStatus, peers)
			eff.TargetNodeID = resolved
		}
		return eff
	}

	return eff
}

func (s *LocalServer) dispatchCandidate(
	ctx context.Context,
	orig *http.Request,
	forwardPath string,
	cand RouteCandidate,
	selfNodeID string,
	body io.Reader,
	contentLength int64,
) (*http.Response, error) {
	var targetURL string
	var client *http.Client

	if cand.IsSelf {
		base := strings.TrimRight(s.deps.CPABaseURL(), "/")
		targetURL = base + forwardPath
		if orig.URL.RawQuery != "" {
			targetURL += "?" + orig.URL.RawQuery
		}
		client = s.loopbackClient
	} else {
		var base string
		if s.deps.PeerBaseURL != nil {
			base = strings.TrimRight(s.deps.PeerBaseURL(cand), "/")
		} else {
			base = "http://" + net.JoinHostPort(strings.TrimSpace(cand.TailscaleIP), "80")
		}
		targetURL = base + "/internal/v1/proxy" + forwardPath
		if orig.URL.RawQuery != "" {
			targetURL += "?" + orig.URL.RawQuery
		}
		var rt http.RoundTripper
		if s.deps.MeshTransport != nil {
			rt = s.deps.MeshTransport()
		}
		if rt == nil {
			rt = s.loopbackClient.Transport
		}
		client = &http.Client{Transport: rt}
	}

	parsedTarget, err := url.Parse(targetURL)
	if err != nil {
		return nil, err
	}

	outReq, err := http.NewRequestWithContext(ctx, orig.Method, parsedTarget.String(), body)
	if err != nil {
		return nil, err
	}
	if contentLength >= 0 {
		outReq.ContentLength = contentLength
	}
	copyRequestHeaders(outReq.Header, orig.Header)
	outReq.Header.Del("Accept-Encoding")

	if cand.IsSelf {
		internalKey := ""
		if s.deps.CPAInternalKey != nil {
			internalKey = s.deps.CPAInternalKey()
		}
		ScrubAndInjectCPAHeaders(outReq.Header, internalKey)
	} else {
		ScrubForRemotePeer(outReq.Header)
		if cand.TargetProvider != "" {
			outReq.Header.Set(mesh.HeaderTargetProvider, cand.TargetProvider)
		}
		if src := strings.TrimSpace(selfNodeID); src != "" {
			outReq.Header.Set(mesh.HeaderSourceNode, src)
		}
	}

	return client.Do(outReq)
}

func parsePiggyback(h http.Header) (provider, poolID string, remainingPct float64, ok bool) {
	prov := strings.TrimSpace(h.Get(mesh.HeaderServedProvider))
	remStr := strings.TrimSpace(h.Get(mesh.HeaderPrimaryRemaining))
	if prov == "" || remStr == "" {
		return "", "", -1, false
	}
	rem, err := strconv.ParseFloat(remStr, 64)
	if err != nil {
		return "", "", -1, false
	}
	pool := strings.TrimSpace(h.Get(mesh.HeaderServedPool))
	return prov, pool, rem, true
}

func isWebSocketUpgrade(r *http.Request) bool {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
		return true
	}
	for _, val := range r.Header.Values("Connection") {
		if strings.Contains(strings.ToLower(val), "upgrade") && strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key")) != "" {
			return true
		}
	}
	return false
}

func isRetryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func isPeerCooldownStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func peerCooldownKey(nodeID, provider string) string {
	id := strings.TrimSpace(nodeID)
	if id == "" {
		return ""
	}
	return id + "|" + quota.CanonicalProvider(provider)
}

func (s *LocalServer) markPeerCooldown(nodeID, provider string, now time.Time) {
	key := peerCooldownKey(nodeID, provider)
	if key == "" {
		return
	}
	s.cooldownMu.Lock()
	if s.peerCooldown == nil {
		s.peerCooldown = make(map[string]time.Time)
	}
	s.peerCooldown[key] = now.Add(peerCooldownDuration)
	for id, exp := range s.peerCooldown {
		if !now.Before(exp) {
			delete(s.peerCooldown, id)
		}
	}
	s.cooldownMu.Unlock()
}

func (s *LocalServer) clearPeerCooldown(nodeID, provider string) {
	key := peerCooldownKey(nodeID, provider)
	if key == "" {
		return
	}
	s.cooldownMu.RLock()
	_, exists := s.peerCooldown[key]
	s.cooldownMu.RUnlock()
	if !exists {
		return
	}
	s.cooldownMu.Lock()
	delete(s.peerCooldown, key)
	s.cooldownMu.Unlock()
}

func (s *LocalServer) applyPeerCooldownOrder(candidates []RouteCandidate, now time.Time) []RouteCandidate {
	if len(candidates) <= 1 {
		return candidates
	}
	s.cooldownMu.RLock()
	if len(s.peerCooldown) == 0 {
		s.cooldownMu.RUnlock()
		return candidates
	}
	var healthy, cooled []RouteCandidate
	for _, c := range candidates {
		if !c.IsSelf {
			if exp, ok := s.peerCooldown[peerCooldownKey(c.NodeID, c.TargetProvider)]; ok && now.Before(exp) {
				cooled = append(cooled, c)
				continue
			}
		}
		healthy = append(healthy, c)
	}
	s.cooldownMu.RUnlock()
	if len(cooled) == 0 {
		return candidates
	}
	return append(healthy, cooled...)
}

func copyRequestHeaders(dst, src http.Header) {
	for k, vals := range src {
		if isHopByHop(k) {
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func copyHeadersWithoutEM(dst, src http.Header) {
	for k, vals := range src {
		if isHopByHop(k) || strings.HasPrefix(strings.ToLower(k), "x-em-") {
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func isHopByHop(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "te", "trailers", "transfer-encoding", "upgrade":
		return true
	default:
		return false
	}
}

func streamResponseBody(w http.ResponseWriter, src io.Reader) {
	flusher, canFlush := w.(http.Flusher)
	buf := make([]byte, 32*1024)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if _, wErr := w.Write(buf[:n]); wErr != nil {
				return
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}
