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
	MaxRetryBufferBytes = 32 << 20
	modelPeekBytes      = 4096
)

type LocalGatewayDeps struct {
	GetConfig            func() config.Config
	GetSelfStatus        func() quota.NodeStatus
	GetPeers             func() []quota.PeerNode
	CPABaseURL           func() string
	CPAInternalKey       func() string
	MeshTransport        func() http.RoundTripper
	PeerBaseURL          func(c RouteCandidate) string // optional override for tests; default http://<TailscaleIP>:80
	OnPiggybackTelemetry func(nodeID, provider string, remainingPct float64, resetUnix int64)
	OnFailover           func(ev quota.FailoverEvent)
	OnOutboundStart      func(cand RouteCandidate, meta RequestMeta, wasFailover bool) func(statusCode int, servedProvider string, remainingPct float64)
	StatusHandler        http.HandlerFunc
}

// LocalServer listens strictly on 127.0.0.1:<port> and provides universal multi-Agent
// transparent streaming proxying, WebSocket downgrade guard, and 32 MiB bounded failover.
type LocalServer struct {
	deps           LocalGatewayDeps
	loopbackClient *http.Client
	mu             sync.Mutex
	httpServer     *http.Server
	listener       net.Listener
	boundAddr      string
}

func NewLocalServer(deps LocalGatewayDeps) *LocalServer {
	return &LocalServer{
		deps: deps,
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
	// 0. Built-in local loopback read-only telemetry status (/_embermesh/status).
	if s.deps.StatusHandler != nil && r.Method == http.MethodGet && r.URL.Path == "/_embermesh/status" {
		s.deps.StatusHandler(w, r)
		return
	}
	// The built-in /mcp server was removed; answer stale MCP clients (old Codex/Claude/
	// Cursor configs or a leftover AGY plugin) locally instead of forwarding their
	// JSON-RPC traffic to self/peer upstreams, where it would consume peer slots and
	// pollute outbound accounting.
	if r.URL.Path == "/mcp" || strings.HasPrefix(r.URL.Path, "/mcp/") {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusGone)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{
				"type":    "mcp_removed",
				"message": "EmberMesh built-in MCP server has been removed; delete the embermesh MCP entry from your agent config",
			},
		})
		return
	}

	// 1. WebSocket Downgrade Guard (TECH_SPEC §4.1): reject WS upgrades with 426 so Agents fall back to HTTP SSE.
	if isWebSocketUpgrade(r) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUpgradeRequired)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{
				"type":    "websocket_disabled",
				"message": "WebSocket transport is disabled by EmberMesh to enable stateless P2P failover; fall back to HTTP SSE",
			},
		})
		return
	}

	cfg := s.deps.GetConfig()

	// 2. Optional local gateway API key verification.
	if cfg.LocalGatewayAPIKey != "" && !checkLocalAPIKey(r, cfg.LocalGatewayAPIKey) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{"message": "invalid local gateway api key"},
		})
		return
	}

	// 3. Peek small prefix for model detection before computing candidate order.
	var prefixBuf []byte
	var bodyRest io.Reader
	bodyExhausted := false

	if r.Body != nil && r.Body != http.NoBody {
		peek := make([]byte, modelPeekBytes)
		n, err := io.ReadFull(r.Body, peek)
		prefixBuf = peek[:n]
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			bodyExhausted = true
		} else {
			bodyRest = r.Body
		}
	} else {
		bodyExhausted = true
	}

	meta := DetectRequestMeta(r.Method, r.URL.Path, prefixBuf)
	selfStatus := s.deps.GetSelfStatus()
	peers := s.deps.GetPeers()
	candidates := SelectCandidates(cfg, selfStatus, peers, meta, time.Now())

	if len(candidates) == 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{"message": "no available EmberMesh node for request"},
		})
		return
	}

	// 4. Bounded 32 MiB retry buffer (only when multiple candidates exist for failover/smart_burn).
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

	// 5. Execute across candidates with pre-first-byte failover.
	attempts := candidates
	if !canRetry && len(attempts) > 1 {
		attempts = attempts[:1]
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
		}

		if s.deps.OnOutboundStart != nil {
			finishOutbound = s.deps.OnOutboundStart(cand, meta, i > 0)
		}

		resp, err := s.dispatchCandidate(r.Context(), r, cand, cfg, selfStatus.NodeID, bodyReader, contentLen)
		lastCandidate = cand

		shouldRetry := false
		failReason := ""
		if err != nil {
			lastErr = err
			shouldRetry = true
			failReason = "transport_error"
		} else if isRetryableStatus(resp.StatusCode) {
			shouldRetry = true
			failReason = strings.TrimSpace(resp.Header.Get(mesh.HeaderRejectReason))
			if failReason == "" {
				failReason = fmt.Sprintf("http_%d", resp.StatusCode)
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
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{"message": fmt.Sprintf("embermesh upstream unavailable: %v", lastErr)},
		})
		return
	}
	defer lastResp.Body.Close()

	// 6. Extract Piggyback telemetry from remote response headers, then strip X-EM-* before returning to Agent.
	servedProv := lastCandidate.TargetProvider
	piggyRem := -1.0
	if !lastCandidate.IsSelf {
		p, rem, ok := parsePiggyback(lastResp.Header)
		if ok {
			if p != "" {
				servedProv = p
			}
			piggyRem = rem
			if s.deps.OnPiggybackTelemetry != nil {
				resetAt, _ := strconv.ParseInt(strings.TrimSpace(lastResp.Header.Get(mesh.HeaderPrimaryReset)), 10, 64)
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
	w.WriteHeader(lastResp.StatusCode)

	// 7. Zero-buffer real-time SSE flush loop (equivalent to FlushInterval = -1).
	streamResponseBody(w, lastResp.Body)
}

func (s *LocalServer) dispatchCandidate(
	ctx context.Context,
	orig *http.Request,
	cand RouteCandidate,
	cfg config.Config,
	selfNodeID string,
	body io.Reader,
	contentLength int64,
) (*http.Response, error) {
	var targetURL string
	var client *http.Client

	if cand.IsSelf {
		base := strings.TrimRight(s.deps.CPABaseURL(), "/")
		targetURL = base + orig.URL.Path
		if orig.URL.RawQuery != "" {
			targetURL += "?" + orig.URL.RawQuery
		}
		client = s.loopbackClient
	} else {
		var base string
		if s.deps.PeerBaseURL != nil {
			base = strings.TrimRight(s.deps.PeerBaseURL(cand), "/")
		} else {
			base = fmt.Sprintf("http://%s:80", cand.TailscaleIP)
		}
		targetURL = base + "/internal/v1/proxy" + orig.URL.Path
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
		if cand.TargetProvider != "" {
			outReq.Header.Set(mesh.HeaderTargetProvider, cand.TargetProvider)
		}
		mesh.SignRequest(outReq, cfg.PairingSecret, selfNodeID, time.Now())
	}

	return client.Do(outReq)
}

func parsePiggyback(h http.Header) (provider string, remainingPct float64, ok bool) {
	prov := strings.TrimSpace(h.Get(mesh.HeaderServedProvider))
	remStr := strings.TrimSpace(h.Get(mesh.HeaderPrimaryRemaining))
	if prov == "" || remStr == "" {
		return "", -1, false
	}
	rem, err := strconv.ParseFloat(remStr, 64)
	if err != nil {
		return "", -1, false
	}
	return prov, rem, true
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

func checkLocalAPIKey(r *http.Request, expected string) bool {
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			if strings.TrimSpace(auth[7:]) == expected {
				return true
			}
		} else if auth == expected {
			return true
		}
	}
	if strings.TrimSpace(r.Header.Get("X-Api-Key")) == expected {
		return true
	}
	if strings.TrimSpace(r.Header.Get("X-Goog-Api-Key")) == expected {
		return true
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
