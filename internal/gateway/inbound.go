package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"embermesh/internal/config"
	"embermesh/internal/mesh"
	"embermesh/internal/quota"
)

type activeStreamEntry struct {
	info   quota.ActiveStreamInfo
	cancel context.CancelFunc
	killed atomic.Bool
}

type InboundDeps struct {
	GetConfig       func() config.Config
	GetSelfIdentity func() (nodeID string, hostname string)
	GetSelfStatus   func(activeStreams int) quota.NodeStatus
	FindProvider    func(provider string) (*quota.ProviderStatus, bool)
	CPABaseURL      func() string
	CPAInternalKey  func() string
	OnActiveChanged func([]quota.ActiveStreamInfo)
	OnRequestServed func(durationMs int64)
}

// InboundHandler serves tsnet :80 endpoints (/internal/v1/status and /internal/v1/proxy/*)
// with sovereign lending guard enforcement, concurrency tracking, kill-switch, and piggyback headers.
type InboundHandler struct {
	deps      InboundDeps
	transport *http.Transport
	seq       atomic.Uint64

	mu      sync.RWMutex
	streams map[string]*activeStreamEntry
}

func NewInboundHandler(deps InboundDeps) *InboundHandler {
	return &InboundHandler{
		deps: deps,
		transport: &http.Transport{
			DisableCompression:    true,
			ResponseHeaderTimeout: 180 * time.Second,
			MaxIdleConnsPerHost:   16,
			IdleConnTimeout:       90 * time.Second,
		},
		streams: make(map[string]*activeStreamEntry),
	}
}

func (h *InboundHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/status":
		h.handleStatus(w, r)
	case strings.HasPrefix(r.URL.Path, "/internal/v1/proxy/"):
		h.handleProxy(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (h *InboundHandler) ActiveStreams() []quota.ActiveStreamInfo {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]quota.ActiveStreamInfo, 0, len(h.streams))
	for _, entry := range h.streams {
		out = append(out, entry.info)
	}
	return out
}

func (h *InboundHandler) ActiveStreamCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.streams)
}

// KillAllStreams immediately cancels all in-flight borrowed inference streams (PRD U-03).
func (h *InboundHandler) KillAllStreams() int {
	h.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(h.streams))
	for _, entry := range h.streams {
		entry.killed.Store(true)
		cancels = append(cancels, entry.cancel)
	}
	h.mu.Unlock()
	for _, c := range cancels {
		c()
	}
	return len(cancels)
}

// KillStreamsByNode cancels any active streams belonging to a newly blocked peer.
func (h *InboundHandler) KillStreamsByNode(nodeID string) int {
	target := strings.TrimSpace(nodeID)
	if target == "" {
		return 0
	}
	h.mu.Lock()
	var cancels []context.CancelFunc
	for _, entry := range h.streams {
		if entry.info.CallerNodeID == target || entry.info.CallerName == target {
			entry.killed.Store(true)
			cancels = append(cancels, entry.cancel)
		}
	}
	h.mu.Unlock()
	for _, c := range cancels {
		c()
	}
	return len(cancels)
}

func (h *InboundHandler) handleStatus(w http.ResponseWriter, _ *http.Request) {
	status := h.deps.GetSelfStatus(h.ActiveStreamCount())
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(status)
}

func (h *InboundHandler) handleProxy(w http.ResponseWriter, r *http.Request) {
	upstreamPath := strings.TrimPrefix(r.URL.Path, "/internal/v1/proxy")
	if upstreamPath == "" {
		upstreamPath = "/"
	}

	var peekBuf []byte
	if r.Body != nil && r.Body != http.NoBody {
		origBody := r.Body
		var bodyRest io.Reader
		var exhausted bool
		peekBuf, bodyRest, exhausted = peekRequestBody(origBody, upstreamPath)
		if exhausted || bodyRest == nil {
			r.Body = &compositeReadCloser{Reader: bytes.NewReader(peekBuf), Closer: origBody}
		} else {
			r.Body = &compositeReadCloser{Reader: io.MultiReader(bytes.NewReader(peekBuf), bodyRest), Closer: origBody}
		}
	}

	meta := DetectRequestMeta(r.Method, upstreamPath, peekBuf)
	headerTarget := strings.TrimSpace(r.Header.Get(mesh.HeaderTargetProvider))

	cfg := h.deps.GetConfig()
	now := time.Now()
	selfSt := h.deps.GetSelfStatus(h.ActiveStreamCount())
	resolvedProvider, resolvedPoolID, provStatus := resolveInboundProvider(selfSt, upstreamPath, meta, headerTarget)

	// Atomically check sovereign lending guard and reserve a stream slot.
	caller, _ := mesh.CallerIdentityFromContext(r.Context())
	if caller.NodeName == "" {
		caller.NodeName = strings.TrimSpace(r.Header.Get(mesh.HeaderSourceNode))
	}
	if caller.NodeName == "" {
		caller.NodeName = "remote-peer"
	}

	streamID := fmt.Sprintf("stream-%d", h.seq.Add(1))
	streamCtx, cancel := context.WithCancel(r.Context())

	h.mu.Lock()
	allowed, rejectReason, statusCode := quota.EvaluateLendingGuard(cfg, len(h.streams), provStatus, now)
	if !allowed {
		h.mu.Unlock()
		cancel()
		w.Header().Set(mesh.HeaderRejectReason, rejectReason)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statusCode)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{
				"message": "embermesh host guard rejected request",
				"reason":  rejectReason,
			},
		})
		return
	}

	entry := &activeStreamEntry{
		info: quota.ActiveStreamInfo{
			StreamID:      streamID,
			CallerNodeID:  caller.NodeID,
			CallerName:    caller.NodeName,
			Provider:      resolvedProvider,
			StartedAtUnix: now.Unix(),
		},
		cancel: cancel,
	}
	h.streams[streamID] = entry
	snapshot := h.snapshotActiveLocked()
	h.mu.Unlock()

	if h.deps.OnActiveChanged != nil {
		h.deps.OnActiveChanged(snapshot)
	}

	var upstreamStatus atomic.Int32
	startedAt := time.Now()
	defer func() {
		cancel()
		h.mu.Lock()
		delete(h.streams, streamID)
		afterSnap := h.snapshotActiveLocked()
		h.mu.Unlock()
		if h.deps.OnActiveChanged != nil {
			h.deps.OnActiveChanged(afterSnap)
		}
		st := int(upstreamStatus.Load())
		if h.deps.OnRequestServed != nil && st >= http.StatusOK && st < http.StatusMultipleChoices && !entry.killed.Load() {
			h.deps.OnRequestServed(time.Since(startedAt).Milliseconds())
		}
	}()

	targetURL, err := url.Parse(h.deps.CPABaseURL())
	if err != nil {
		http.Error(w, "invalid embedded cpa target", http.StatusBadGateway)
		return
	}

	internalKey := ""
	if h.deps.CPAInternalKey != nil {
		internalKey = h.deps.CPAInternalKey()
	}

	proxy := &httputil.ReverseProxy{
		FlushInterval: -1, // Zero-buffer real-time SSE streaming
		Transport:     h.transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(targetURL)
			pr.Out.URL.Path = upstreamPath
			pr.Out.URL.RawPath = ""
			pr.Out.URL.RawQuery = r.URL.RawQuery
			pr.Out.Host = targetURL.Host
			ScrubAndInjectCPAHeaders(pr.Out.Header, internalKey)
		},
		ModifyResponse: func(resp *http.Response) error {
			upstreamStatus.Store(int32(resp.StatusCode))
			if resp.StatusCode == http.StatusTooManyRequests {
				resp.Header.Set(mesh.HeaderRejectReason, quota.RejectUpstreamRateLimited)
			}
			// Piggyback latest passive quota snapshot in response headers (PRD Q-03).
			if latest := h.lookupLatestProvider(resolvedProvider, resolvedPoolID, provStatus); latest != nil {
				resp.Header.Set(mesh.HeaderServedProvider, latest.Provider)
				if rem, resetAt, hasWin := quota.PrimaryWindowSummary(latest); hasWin {
					resp.Header.Set(mesh.HeaderPrimaryRemaining, strconv.FormatFloat(rem, 'f', 1, 64))
					if resetAt > 0 {
						resp.Header.Set(mesh.HeaderPrimaryReset, strconv.FormatInt(resetAt, 10))
					}
				}
			}
			return nil
		},
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, _ error) {
			rw.Header().Set(mesh.HeaderRejectReason, "upstream_transport_error")
			rw.WriteHeader(http.StatusBadGateway)
		},
	}

	proxy.ServeHTTP(w, r.WithContext(streamCtx))
}

func (h *InboundHandler) snapshotActiveLocked() []quota.ActiveStreamInfo {
	out := make([]quota.ActiveStreamInfo, 0, len(h.streams))
	for _, entry := range h.streams {
		out = append(out, entry.info)
	}
	return out
}

type compositeReadCloser struct {
	io.Reader
	io.Closer
}

func resolveInboundProvider(selfSt quota.NodeStatus, upstreamPath string, meta RequestMeta, headerTarget string) (string, string, *quota.ProviderStatus) {
	findByCanon := func(canon string) *quota.ProviderStatus {
		if canon == "" {
			return nil
		}
		for i := range selfSt.Providers {
			if quota.CanonicalProvider(selfSt.Providers[i].Provider) == canon {
				return &selfSt.Providers[i]
			}
		}
		return nil
	}

	actualProv := quota.CanonicalProvider(meta.PreferredProvider)
	headerProv := quota.CanonicalProvider(headerTarget)

	if actualProv != "" {
		if native := findByCanon(actualProv); native != nil {
			if view, pid := selectInboundPoolView(native, meta); view != nil {
				return view.Provider, pid, view
			}
			return "", "", nil
		}
		// Local host lacks native actualProv: only honor headerTarget if it explicitly supports meta.Protocol.
		if compat := findByCanon(headerProv); compat != nil {
			if view, pid := selectInboundPoolView(compat, meta); view != nil &&
				meta.Protocol != "" && slices.Contains(view.SupportedProtocols, meta.Protocol) {
				return view.Provider, pid, view
			}
		}
		return "", "", nil
	}

	// Fail-closed for JSON inference paths that do not lock a provider by path (e.g. /v1/chat/completions):
	// if no depth-1 "model" was found within the 256 KiB peek window, reject rather than falling through
	// to a caller-supplied X-EM-Target-Provider header.
	if !meta.IsModelsList && isJSONInferencePath(upstreamPath) && meta.Model == "" {
		return "", "", nil
	}

	// Generic path without locked provider (e.g. /v1/models or unknown model):
	// honor matching headerTarget first, then pick first local provider supporting the protocol.
	matchesGeneric := func(view *quota.ProviderStatus) bool {
		if view == nil {
			return false
		}
		if meta.IsModelsList || meta.Protocol == "" || len(view.SupportedProtocols) == 0 {
			return true
		}
		return slices.Contains(view.SupportedProtocols, meta.Protocol)
	}
	if pref := findByCanon(headerProv); pref != nil {
		if view, pid := selectInboundPoolView(pref, meta); matchesGeneric(view) {
			return view.Provider, pid, view
		}
	}
	for i := range selfSt.Providers {
		if view, pid := selectInboundPoolView(&selfSt.Providers[i], meta); matchesGeneric(view) {
			return view.Provider, pid, view
		}
	}
	return "", "", nil
}

func selectInboundPoolView(p *quota.ProviderStatus, meta RequestMeta) (*quota.ProviderStatus, string) {
	if p == nil {
		return nil, ""
	}
	if len(p.Pools) == 0 {
		return p, ""
	}
	poolID := "claude_gpt"
	if meta.IsModelsList || meta.Protocol == "" || meta.Protocol == quota.ProtocolGemini {
		poolID = "gemini"
	}
	if view, ok := quota.PoolAsProviderStatus(p, poolID); ok {
		return view, poolID
	}
	if meta.IsModelsList {
		if view, ok := quota.PoolAsProviderStatus(p, p.Pools[0].ID); ok {
			return view, p.Pools[0].ID
		}
	}
	return nil, ""
}

func (h *InboundHandler) lookupLatestProvider(provider, poolID string, fallback *quota.ProviderStatus) *quota.ProviderStatus {
	if provider == "" {
		return nil
	}
	if poolID != "" && h.deps.GetSelfStatus != nil {
		latestSt := h.deps.GetSelfStatus(h.ActiveStreamCount())
		canon := quota.CanonicalProvider(provider)
		for i := range latestSt.Providers {
			if quota.CanonicalProvider(latestSt.Providers[i].Provider) == canon {
				if view, ok := quota.PoolAsProviderStatus(&latestSt.Providers[i], poolID); ok {
					return view
				}
			}
		}
	}
	if h.deps.FindProvider != nil {
		if latest, ok := h.deps.FindProvider(provider); ok {
			return latest
		}
	}
	return fallback
}
