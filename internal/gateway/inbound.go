package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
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
}

type InboundDeps struct {
	GetConfig        func() config.Config
	GetSelfIdentity  func() (nodeID string, hostname string)
	GetSelfStatus    func(activeStreams int) quota.NodeStatus
	FindProvider     func(provider string) (*quota.ProviderStatus, bool)
	CPABaseURL       func() string
	CPAInternalKey   func() string
	OnActiveChanged  func([]quota.ActiveStreamInfo)
	OnRequestServed  func(durationMs int64)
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

	targetProvider := strings.TrimSpace(r.Header.Get(mesh.HeaderTargetProvider))
	if targetProvider == "" {
		meta := DetectRequestMeta(r.Method, upstreamPath, nil)
		targetProvider = meta.PreferredProvider
	}

	cfg := h.deps.GetConfig()
	now := time.Now()
	var provStatus *quota.ProviderStatus
	if targetProvider != "" && h.deps.FindProvider != nil {
		if p, ok := h.deps.FindProvider(targetProvider); ok {
			provStatus = p
		}
	}
	if provStatus == nil {
		// Fall back to first available local provider if path was generic (e.g. /v1/models).
		selfSt := h.deps.GetSelfStatus(h.ActiveStreamCount())
		if len(selfSt.Providers) > 0 {
			provStatus = &selfSt.Providers[0]
			if targetProvider == "" {
				targetProvider = provStatus.Provider
			}
		}
	}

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

	h.streams[streamID] = &activeStreamEntry{
		info: quota.ActiveStreamInfo{
			StreamID:      streamID,
			CallerNodeID:  caller.NodeID,
			CallerName:    caller.NodeName,
			Provider:      targetProvider,
			StartedAtUnix: now.Unix(),
		},
		cancel: cancel,
	}
	snapshot := h.snapshotActiveLocked()
	h.mu.Unlock()

	if h.deps.OnActiveChanged != nil {
		h.deps.OnActiveChanged(snapshot)
	}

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
		if h.deps.OnRequestServed != nil {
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
			if resp.StatusCode == http.StatusTooManyRequests {
				resp.Header.Set(mesh.HeaderRejectReason, quota.RejectUpstreamRateLimited)
			}
			// Piggyback latest passive quota snapshot in response headers (PRD Q-03).
			if targetProvider != "" && h.deps.FindProvider != nil {
				if latest, ok := h.deps.FindProvider(targetProvider); ok {
					resp.Header.Set(mesh.HeaderServedProvider, latest.Provider)
					if rem, resetAt, hasWin := quota.PrimaryWindowSummary(latest); hasWin {
						resp.Header.Set(mesh.HeaderPrimaryRemaining, strconv.FormatFloat(rem, 'f', 1, 64))
						if resetAt > 0 {
							resp.Header.Set(mesh.HeaderPrimaryReset, strconv.FormatInt(resetAt, 10))
						}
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
