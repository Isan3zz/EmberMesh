package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

type preparedRequest struct {
	forwardPath            string
	meta                   RequestMeta
	selfNodeID             string
	prefixBuf              []byte
	bodyRest               io.Reader
	bodyExhausted          bool
	virtualContentLenDelta int
}

type outboundFinishFunc func(statusCode int, servedProvider string, remainingPct float64)

type requestBodyReadError struct {
	err error
}

func (e requestBodyReadError) Error() string { return e.err.Error() }
func (e requestBodyReadError) Unwrap() error { return e.err }

func (s *LocalServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.handleSpecialRoutes(w, r) {
		return
	}

	cfg := s.deps.GetConfig()
	prefix, sessionPolicy, ok := s.authenticateAndStripRoute(w, r, cfg)
	if !ok {
		return
	}

	prep, candidates, ok := s.prepareRouting(w, r, cfg, prefix, sessionPolicy)
	if !ok {
		return
	}

	reqCtx, releaseSession := s.bindSessionContext(r.Context(), prep.meta)
	defer releaseSession()

	resp, cand, finishOutbound, err := s.executeWithFailover(reqCtx, r, &prep, candidates)
	if resp == nil {
		var bodyErr requestBodyReadError
		if errors.As(err, &bodyErr) {
			http.Error(w, "failed reading request body", http.StatusBadRequest)
			return
		}
		if finishOutbound != nil {
			finishOutbound(http.StatusBadGateway, cand.TargetProvider, -1)
		}
		writeGatewayError(w, http.StatusBadGateway, "upstream_unavailable",
			fmt.Sprintf("embermesh upstream unavailable: %v", err))
		return
	}
	defer resp.Body.Close()

	s.writeProxyResponse(reqCtx, w, resp, cand, prep.meta.SessionID, finishOutbound)
}

func (s *LocalServer) handleSpecialRoutes(w http.ResponseWriter, r *http.Request) bool {
	// Unified loopback Host guard across ALL endpoints (blocks DNS Rebinding).
	if !IsAllowedLoopbackHost(r.Host) {
		writeGatewayError(w, http.StatusForbidden, "invalid_host", "forbidden non-loopback host header")
		return true
	}

	// Authenticated local control plane (/_embermesh/control/*).
	if strings.HasPrefix(r.URL.Path, "/_embermesh/control/") || r.URL.Path == "/_embermesh/control" {
		if !CheckLayeredOrigin(r, true) {
			writeGatewayError(w, http.StatusForbidden, "forbidden_origin", "cross-origin control requests are forbidden")
			return true
		}
		if s.deps.ControlHandler == nil {
			writeGatewayError(w, http.StatusNotFound, "control_unavailable", "local control plane handler is not configured")
			return true
		}
		s.deps.ControlHandler.ServeHTTP(w, r)
		return true
	}

	// Built-in local loopback read-only telemetry status (/_embermesh/status).
	if s.deps.StatusHandler != nil && r.Method == http.MethodGet && r.URL.Path == "/_embermesh/status" {
		if !CheckLayeredOrigin(r, true) {
			writeGatewayError(w, http.StatusForbidden, "forbidden_origin", "cross-origin status requests are forbidden")
			return true
		}
		s.deps.StatusHandler(w, r)
		return true
	}

	// The built-in /mcp server was removed; answer stale MCP clients locally.
	if r.URL.Path == "/mcp" || strings.HasPrefix(r.URL.Path, "/mcp/") {
		writeGatewayError(w, http.StatusGone, "mcp_removed",
			"EmberMesh built-in MCP server has been removed; delete the embermesh MCP entry from your agent config")
		return true
	}

	// WebSocket Downgrade Guard (TECH_SPEC §4.1): reject WS upgrades with 426 so Agents fall back to HTTP SSE.
	if isWebSocketUpgrade(r) {
		writeGatewayError(w, http.StatusUpgradeRequired, "websocket_disabled",
			"WebSocket transport is disabled by EmberMesh to enable stateless P2P failover; fall back to HTTP SSE")
		return true
	}

	return false
}

func (s *LocalServer) authenticateAndStripRoute(
	w http.ResponseWriter,
	r *http.Request,
	cfg config.Config,
) (routePrefixInfo, SessionRoutePolicy, bool) {
	// Route prefix stripping & split authentication (TECH_SPEC_WORKBENCH §2.2 & §3.2):
	// /_s/<sid>[~term] validates per-session random session_token BEFORE global LocalGatewayAPIKey.
	prefix := stripRoutePrefix(r.URL.Path)
	if prefix.Malformed {
		writeGatewayError(w, http.StatusBadRequest, "invalid_route_prefix", "malformed EmberMesh route prefix")
		return prefix, SessionRoutePolicy{}, false
	}

	if prefix.MatchedSession {
		if !CheckLayeredOrigin(r, true) {
			writeGatewayError(w, http.StatusForbidden, "forbidden_origin", "cross-origin session requests are forbidden")
			return prefix, SessionRoutePolicy{}, false
		}
		pol, ok := s.sessionStore.Get(prefix.SessionID)
		if !ok || !CheckLocalToken(r, pol.SessionToken) {
			writeGatewayError(w, http.StatusUnauthorized, "invalid_session_token", "invalid or unknown session token")
			return prefix, SessionRoutePolicy{}, false
		}
		return prefix, pol, true
	}

	if !CheckLayeredOrigin(r, false) {
		writeGatewayError(w, http.StatusForbidden, "forbidden_origin", "browser cross-origin requests are forbidden")
		return prefix, SessionRoutePolicy{}, false
	}
	if cfg.LocalGatewayAPIKey != "" && !CheckLocalToken(r, cfg.LocalGatewayAPIKey) {
		writeGatewayError(w, http.StatusUnauthorized, "invalid_api_key", "invalid local gateway api key")
		return prefix, SessionRoutePolicy{}, false
	}
	return prefix, SessionRoutePolicy{}, true
}

func (s *LocalServer) prepareRouting(
	w http.ResponseWriter,
	r *http.Request,
	cfg config.Config,
	prefix routePrefixInfo,
	sessionPolicy SessionRoutePolicy,
) (preparedRequest, []RouteCandidate, bool) {
	forwardPath := prefix.ForwardPath
	// Peek small prefix for model detection (and expand up to 256 KiB when scanning JSON
	// requests that didn't expose top-level "model" within the first 4 KiB).
	prefixBuf, bodyRest, bodyExhausted := peekRequestBody(r.Body, forwardPath)

	// Dual-carrier model@selector extraction & rewrite (TECH_SPEC_WORKBENCH §2.4):
	// Strip @selector BEFORE provider inference so hostname substrings never mislead provider classification.
	virtualSelector := ""
	virtualContentLenDelta := 0
	if rewrittenPath, _, sel, ok := rewriteGeminiPathVirtualModel(forwardPath); ok {
		forwardPath = rewrittenPath
		virtualSelector = sel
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

	// Compute request-scoped effective routing config without mutating global config.
	effCfg := buildEffectiveRouteConfig(cfg, prefix, sessionPolicy, virtualSelector, selfStatus, peers)

	// Explicit manual remote compliance check (returns 403 compliance_confirm_required).
	if nodeID, needsConfirm := CheckExplicitTargetCompliance(effCfg, selfStatus, peers, meta); needsConfirm {
		writeComplianceError(w, nodeID)
		return preparedRequest{}, nil, false
	}

	now := time.Now()
	candidates := SelectCandidates(effCfg, selfStatus, peers, meta, now)
	if len(candidates) == 0 {
		writeNoCandidateError(w, effCfg, selfStatus, meta)
		return preparedRequest{}, nil, false
	}
	if len(candidates) > 1 {
		candidates = s.applyPeerCooldownOrder(candidates, now)
	}

	return preparedRequest{
		forwardPath:            forwardPath,
		meta:                   meta,
		selfNodeID:             selfStatus.NodeID,
		prefixBuf:              prefixBuf,
		bodyRest:               bodyRest,
		bodyExhausted:          bodyExhausted,
		virtualContentLenDelta: virtualContentLenDelta,
	}, candidates, true
}

func writeComplianceError(w http.ResponseWriter, nodeID string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"type":    "compliance_confirm_required",
			"node_id": nodeID,
			"message": "external node requires corporate confidentiality confirmation before routing",
		},
	})
}

func writeNoCandidateError(w http.ResponseWriter, effCfg config.Config, selfStatus quota.NodeStatus, meta RequestMeta) {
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
}

func (s *LocalServer) bindSessionContext(parent context.Context, meta RequestMeta) (context.Context, func()) {
	if meta.SessionID == "" || meta.Source == "terminal" {
		return parent, func() {}
	}
	reqCtx, cancelReq := context.WithCancel(parent)
	unregisterStream := s.registerSessionStream(meta.SessionID, cancelReq)
	return reqCtx, func() {
		unregisterStream()
		cancelReq()
	}
}

// prepareAttemptBody builds either a bounded 32 MiB retry buffer (when multiple candidates exist)
// or a zero-OOM single-shot streaming reader, releasing prep.prefixBuf immediately.
func prepareAttemptBody(prep *preparedRequest, multiCandidate bool) (bufferedBody []byte, singleShotBody io.Reader, canRetry bool, err error) {
	prefixBuf := prep.prefixBuf
	bodyRest := prep.bodyRest
	prep.prefixBuf = nil
	prep.bodyRest = nil

	if !multiCandidate {
		if prep.bodyExhausted {
			return nil, bytes.NewReader(prefixBuf), false, nil
		}
		return nil, io.MultiReader(bytes.NewReader(prefixBuf), bodyRest), false, nil
	}
	if prep.bodyExhausted {
		return prefixBuf, nil, true, nil
	}

	remainingLimit := int64(MaxRetryBufferBytes - len(prefixBuf) + 1)
	restChunk, readErr := io.ReadAll(io.LimitReader(bodyRest, remainingLimit))
	if readErr != nil {
		return nil, nil, false, readErr
	}
	combined := make([]byte, len(prefixBuf)+len(restChunk))
	copy(combined, prefixBuf)
	copy(combined[len(prefixBuf):], restChunk)
	if len(combined) <= MaxRetryBufferBytes {
		return combined, nil, true, nil
	}
	// Payload exceeded 32 MiB: downgrade to single-shot streaming passthrough (zero OOM).
	return nil, io.MultiReader(bytes.NewReader(combined), bodyRest), false, nil
}

func buildAttemptReader(
	origContentLen int64,
	virtualContentLenDelta int,
	bufferedBody []byte,
	singleShotBody io.Reader,
	canRetry bool,
) (io.Reader, int64) {
	if canRetry {
		return bytes.NewReader(bufferedBody), int64(len(bufferedBody))
	}
	contentLen := origContentLen
	if contentLen > 0 && virtualContentLenDelta != 0 {
		contentLen -= int64(virtualContentLenDelta)
		if contentLen < 0 {
			contentLen = 0
		}
	}
	return singleShotBody, contentLen
}

func (s *LocalServer) executeWithFailover(
	reqCtx context.Context,
	r *http.Request,
	prep *preparedRequest,
	candidates []RouteCandidate,
) (*http.Response, RouteCandidate, outboundFinishFunc, error) {
	bufferedBody, singleShotBody, canRetry, readErr := prepareAttemptBody(prep, len(candidates) > 1)
	if readErr != nil {
		return nil, RouteCandidate{}, nil, requestBodyReadError{err: readErr}
	}

	attempts := candidates
	if !canRetry && len(attempts) > 1 {
		attempts = attempts[:1]
	}

	var lastCandidate RouteCandidate
	var lastErr error
	var finishOutbound outboundFinishFunc

	for i, cand := range attempts {
		bodyReader, contentLen := buildAttemptReader(r.ContentLength, prep.virtualContentLenDelta, bufferedBody, singleShotBody, canRetry)

		if s.deps.OnOutboundStart != nil {
			finishOutbound = s.deps.OnOutboundStart(cand, prep.meta, i > 0)
		}

		resp, err := s.dispatchCandidate(reqCtx, r, prep.forwardPath, cand, prep.selfNodeID, bodyReader, contentLen)
		lastCandidate = cand
		lastErr = err

		shouldRetry, failReason := s.evaluateAttemptOutcome(reqCtx, cand, resp, err)
		if shouldRetry && i < len(attempts)-1 {
			if finishOutbound != nil {
				finishOutbound(0, "", -1)
				finishOutbound = nil
			}
			if resp != nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
				_ = resp.Body.Close()
			}
			s.emitFailoverEvent(prep.meta.SessionID, cand, attempts[i+1], failReason)
			continue
		}

		return resp, cand, finishOutbound, err
	}

	return nil, lastCandidate, finishOutbound, lastErr
}

func (s *LocalServer) evaluateAttemptOutcome(
	reqCtx context.Context,
	cand RouteCandidate,
	resp *http.Response,
	err error,
) (shouldRetry bool, failReason string) {
	if reqCtx.Err() != nil {
		return false, ""
	}
	if err != nil {
		if !cand.IsSelf {
			s.markPeerCooldown(cand.NodeID, cand.TargetProvider, time.Now())
		}
		return true, "transport_error"
	}
	if !cand.IsSelf {
		if isPeerCooldownStatus(resp.StatusCode) {
			s.markPeerCooldown(cand.NodeID, cand.TargetProvider, time.Now())
		} else if resp.StatusCode < http.StatusInternalServerError {
			s.clearPeerCooldown(cand.NodeID, cand.TargetProvider)
		}
	}
	if isRetryableStatus(resp.StatusCode) {
		reason := strings.TrimSpace(resp.Header.Get(mesh.HeaderRejectReason))
		if reason == "" {
			reason = fmt.Sprintf("http_%d", resp.StatusCode)
		}
		return true, reason
	}
	return false, ""
}

func (s *LocalServer) emitFailoverEvent(sessionID string, from, to RouteCandidate, reason string) {
	if s.deps.OnFailover == nil {
		return
	}
	s.deps.OnFailover(quota.FailoverEvent{
		SessionID:     sessionID,
		FromNode:      from.Hostname,
		ToNode:        to.Hostname,
		Provider:      from.TargetProvider,
		Reason:        reason,
		TimestampUnix: time.Now().Unix(),
	})
}

func (s *LocalServer) writeProxyResponse(
	reqCtx context.Context,
	w http.ResponseWriter,
	resp *http.Response,
	cand RouteCandidate,
	sessionID string,
	finishOutbound outboundFinishFunc,
) {
	// Extract Piggyback telemetry from remote response headers, then strip X-EM-* before returning to Agent.
	servedProv, piggyRem := s.recordPiggybackTelemetry(cand, resp.Header)
	if finishOutbound != nil {
		defer finishOutbound(resp.StatusCode, servedProv, piggyRem)
	}

	copyHeadersWithoutEM(w.Header(), resp.Header)
	w.Header().Set("X-EmberMesh-Node", cand.Hostname)
	w.Header().Set("X-EmberMesh-Quota-Source", candidateQuotaSource(cand))
	if servedProv != "" {
		w.Header().Set("X-EmberMesh-Provider", servedProv)
	}
	if sessionID != "" {
		w.Header().Set("X-EmberMesh-Session", sessionID)
	}
	w.WriteHeader(resp.StatusCode)

	// Zero-buffer real-time SSE flush loop (equivalent to FlushInterval = -1).
	streamDone := make(chan struct{})
	defer close(streamDone)
	if reqCtx.Done() != nil {
		go func(body io.ReadCloser) {
			select {
			case <-reqCtx.Done():
				_ = body.Close()
			case <-streamDone:
			}
		}(resp.Body)
	}
	streamResponseBody(w, resp.Body)
}

func (s *LocalServer) recordPiggybackTelemetry(cand RouteCandidate, headers http.Header) (servedProv string, piggyRem float64) {
	servedProv = cand.TargetProvider
	piggyRem = -1.0
	if cand.IsSelf {
		return servedProv, piggyRem
	}
	p, poolID, rem, ok := parsePiggyback(headers)
	if !ok {
		return servedProv, piggyRem
	}
	if p != "" {
		servedProv = p
	}
	piggyRem = rem
	resetAt, _ := strconv.ParseInt(strings.TrimSpace(headers.Get(mesh.HeaderPrimaryReset)), 10, 64)
	if s.deps.OnPiggybackPoolTelemetry != nil {
		s.deps.OnPiggybackPoolTelemetry(cand.NodeID, p, poolID, rem, resetAt)
	} else if s.deps.OnPiggybackTelemetry != nil {
		s.deps.OnPiggybackTelemetry(cand.NodeID, p, rem, resetAt)
	}
	return servedProv, piggyRem
}

func candidateQuotaSource(cand RouteCandidate) string {
	if cand.IsSelf {
		return "local"
	}
	if cand.IsPartner {
		return "remote-partner"
	}
	return "remote-own"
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
