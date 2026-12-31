package gateway

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"embermesh/internal/config"
	"embermesh/internal/mesh"
	"embermesh/internal/quota"
)

func TestWebSocketDowngradeGuard(t *testing.T) {
	local := NewLocalServer(LocalGatewayDeps{
		GetConfig:     config.Default,
		GetSelfStatus: func() quota.NodeStatus { return quota.NodeStatus{NodeID: "self"} },
		GetPeers:      func() []quota.PeerNode { return nil },
	})

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:17890/v1/responses", nil)
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	rec := httptest.NewRecorder()

	local.ServeHTTP(rec, req)
	if rec.Code != http.StatusUpgradeRequired {
		t.Fatalf("expected 426 Upgrade Required for websocket, got %d", rec.Code)
	}
}

func TestRemovedMCPPathAnsweredLocally(t *testing.T) {
	var started int
	local := NewLocalServer(LocalGatewayDeps{
		GetConfig:     config.Default,
		GetSelfStatus: func() quota.NodeStatus { return quota.NodeStatus{NodeID: "self"} },
		GetPeers:      func() []quota.PeerNode { return nil },
		OnOutboundStart: func(RouteCandidate, RequestMeta, bool) func(int, string, float64) {
			started++
			return func(int, string, float64) {}
		},
	})

	for _, path := range []string{"/mcp", "/mcp/sse"} {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890"+path,
			strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
		rec := httptest.NewRecorder()
		local.ServeHTTP(rec, req)
		if rec.Code != http.StatusGone {
			t.Fatalf("%s: expected 410 Gone, got %d", path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "mcp_removed") {
			t.Fatalf("%s: unexpected body %q", path, rec.Body.String())
		}
	}
	if started != 0 {
		t.Fatalf("stale /mcp traffic must not be forwarded upstream, outbound started %d times", started)
	}
}

func TestScrubAndInjectCPAHeaders(t *testing.T) {
	h := http.Header{}
	h.Set("X-EM-Source-Node", "em-work")
	h.Set("X-EM-Signature", "deadbeef")
	h.Set("Accept-Encoding", "gzip, zstd")
	h.Set("Authorization", "Bearer client-placeholder")
	h.Set("X-Api-Key", "claude-placeholder")
	h.Set("X-Goog-Api-Key", "gemini-placeholder")
	h.Set("Anthropic-Beta", "claude-code-20250219")
	h.Set("User-Agent", "codex-cli/1.0")
	h.Set("Originator", "codex_cli_rs")
	h.Set("X-Codex-Beta-Features", "test")

	ScrubAndInjectCPAHeaders(h, "internal-cpa-secret")

	if h.Get("X-EM-Source-Node") != "" || h.Get("X-EM-Signature") != "" || h.Get("Accept-Encoding") != "" {
		t.Fatalf("expected X-EM-* and Accept-Encoding stripped, got %+v", h)
	}
	if h.Get("Authorization") != "Bearer internal-cpa-secret" ||
		h.Get("X-Api-Key") != "internal-cpa-secret" ||
		h.Get("X-Goog-Api-Key") != "internal-cpa-secret" {
		t.Fatalf("expected auth headers replaced with internal key, got %+v", h)
	}
	if h.Get("Anthropic-Beta") != "claude-code-20250219" ||
		h.Get("User-Agent") != "codex-cli/1.0" ||
		h.Get("Originator") != "codex_cli_rs" ||
		h.Get("X-Codex-Beta-Features") != "test" {
		t.Fatalf("expected agent fingerprint headers preserved, got %+v", h)
	}
}

func TestSmartBurnCandidateOrdering(t *testing.T) {
	now := time.Unix(1766564500, 0)
	cfg := config.Default()
	cfg.RoutingMode = config.RoutingModeSmartBurn
	cfg.ApproveExternalNodes("peer-slow-reset", "peer-expiring-soon")

	selfStatus := quota.NodeStatus{
		NodeID:   "self-node",
		Hostname: "em-work",
		Providers: []quota.ProviderStatus{{
			Provider:           "codex",
			AvailableForCaller: true,
			Windows: []quota.QuotaWindow{{
				ID:           quota.WindowID5h,
				State:        quota.WindowStateIdleUnstarted,
				RemainingPct: 100,
				ResetAtUnix:  0,
			}},
		}},
	}
	peers := []quota.PeerNode{
		{
			NodeID:         "peer-slow-reset",
			Hostname:       "em-home-1",
			TailscaleIP:    "100.64.0.10",
			Online:         true,
			ConnectionMode: "p2p",
			LatencyMs:      10,
			Status: &quota.NodeStatus{
				Providers: []quota.ProviderStatus{{
					Provider:           "codex",
					AvailableForCaller: true,
					Windows: []quota.QuotaWindow{{
						ID:           quota.WindowID5h,
						State:        quota.WindowStateActive,
						RemainingPct: 80,
						ResetAtUnix:  now.Unix() + 7200, // 120m left
					}},
				}},
			},
		},
		{
			NodeID:         "peer-expiring-soon",
			Hostname:       "em-alex",
			TailscaleIP:    "100.64.0.11",
			Online:         true,
			ConnectionMode: "derp",
			LatencyMs:      35,
			Status: &quota.NodeStatus{
				Providers: []quota.ProviderStatus{{
					Provider:           "codex",
					AvailableForCaller: true,
					Windows: []quota.QuotaWindow{{
						ID:           quota.WindowID5h,
						State:        quota.WindowStateActive,
						RemainingPct: 60,
						ResetAtUnix:  now.Unix() + 1500, // 25m left -> MUST WIN!
					}},
				}},
			},
		},
	}

	cands := SelectCandidates(cfg, selfStatus, peers, RequestMeta{Protocol: quota.ProtocolResponses, PreferredProvider: "codex"}, now)
	if len(cands) != 3 {
		t.Fatalf("expected 3 candidates, got %d", len(cands))
	}
	if cands[0].NodeID != "peer-expiring-soon" || cands[1].NodeID != "peer-slow-reset" || cands[2].NodeID != "self-node" {
		t.Fatalf("smart_burn order wrong: got [%s, %s, %s]", cands[0].NodeID, cands[1].NodeID, cands[2].NodeID)
	}
}

func TestInboundSovereignGuardAndKillSwitch(t *testing.T) {
	now := time.Now()
	cfg := config.Default()
	cfg.LendingMode = config.LendingModeSharedWithReserve
	cfg.ReservePrimaryPct = 15
	cfg.MaxConcurrentStreams = 2

	prov := &quota.ProviderStatus{
		Provider: "codex",
		Windows: []quota.QuotaWindow{{
			ID:           quota.WindowID5h,
			State:        quota.WindowStateActive,
			RemainingPct: 75.5,
			ResetAtUnix:  now.Unix() + 1800,
		}},
	}

	streamStarted := make(chan struct{})
	cpaMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer cpa-secret" {
			t.Errorf("missing internal cpa key: %q", r.Header.Get("Authorization"))
		}
		if r.Header.Get("Originator") != "codex_cli_rs" {
			t.Errorf("lost originator header")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "data: chunk1\n\n")
		if fl != nil {
			fl.Flush()
		}
		select {
		case <-streamStarted:
		default:
			close(streamStarted)
		}
		<-r.Context().Done()
	}))
	defer cpaMock.Close()

	var cfgMu sync.RWMutex
	inbound := NewInboundHandler(InboundDeps{
		GetConfig: func() config.Config {
			cfgMu.RLock()
			defer cfgMu.RUnlock()
			return cfg
		},
		GetSelfIdentity: func() (string, string) { return "home-id", "em-home" },
		GetSelfStatus: func(active int) quota.NodeStatus {
			return quota.NodeStatus{NodeID: "home-id", Hostname: "em-home", Providers: []quota.ProviderStatus{*prov}}
		},
		FindProvider:   func(string) (*quota.ProviderStatus, bool) { return prov, true },
		CPABaseURL:     func() string { return cpaMock.URL },
		CPAInternalKey: func() string { return "cpa-secret" },
	})

	inboundSrv := httptest.NewServer(inbound)
	defer inboundSrv.Close()

	// 1. Locked mode rejects immediately with X-EM-Reject-Reason: lending_locked.
	cfgMu.Lock()
	cfg.LendingMode = config.LendingModeLocked
	cfgMu.Unlock()

	resp, err := http.Post(inboundSrv.URL+"/internal/v1/proxy/v1/responses", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get(mesh.HeaderRejectReason) != quota.RejectLendingLocked {
		t.Fatalf("expected 503 lending_locked, got %d %q", resp.StatusCode, resp.Header.Get(mesh.HeaderRejectReason))
	}

	// 2. Shared mode allows SSE stream, attaches piggyback headers, and KillAllStreams cancels it.
	cfgMu.Lock()
	cfg.LendingMode = config.LendingModeSharedWithReserve
	cfgMu.Unlock()

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, inboundSrv.URL+"/internal/v1/proxy/v1/responses", strings.NewReader(`{"input":"hi"}`))
	req.Header.Set("Originator", "codex_cli_rs")
	req.Header.Set(mesh.HeaderSourceNode, "em-work")

	headersReady := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		r2, err := http.DefaultClient.Do(req)
		if err != nil {
			close(headersReady)
			done <- err
			return
		}
		defer r2.Body.Close()
		if r2.Header.Get(mesh.HeaderServedProvider) != "codex" || r2.Header.Get(mesh.HeaderPrimaryRemaining) != "75.5" {
			close(headersReady)
			done <- fmt.Errorf("missing piggyback headers: %+v", r2.Header)
			return
		}
		close(headersReady)
		_, _ = io.ReadAll(r2.Body)
		done <- nil
	}()

	<-streamStarted
	<-headersReady
	if killed := inbound.KillAllStreams(); killed != 1 {
		t.Fatalf("expected KillAllStreams=1, got %d", killed)
	}
	if err := <-done; err != nil {
		t.Fatalf("stream request failed: %v", err)
	}
}

func TestLocalGatewayFailoverAndPiggyback(t *testing.T) {
	peer1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(mesh.HeaderRejectReason, quota.RejectReserveThresholdReached)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer peer1.Close()

	var peer2ReceivedBody string
	peer2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		peer2ReceivedBody = string(b)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set(mesh.HeaderServedProvider, "codex")
		w.Header().Set(mesh.HeaderPrimaryRemaining, "64.2")
		w.Header().Set(mesh.HeaderPrimaryReset, "1766568800")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: ok-from-peer2\n\n"))
	}))
	defer peer2.Close()

	cfg := config.Default()
	cfg.RoutingMode = config.RoutingModeFailover
	cfg.TargetNodeID = "peer-1"
	cfg.ApproveExternalNodes("peer-1", "peer-2")

	var failoverEvents []quota.FailoverEvent
	var piggyNode, piggyProv string
	var piggyRem float64
	var finalOutboundNode string
	var finalOutboundStatus int
	var finalWasFailover bool

	local := NewLocalServer(LocalGatewayDeps{
		GetConfig: func() config.Config { return cfg },
		GetSelfStatus: func() quota.NodeStatus {
			return quota.NodeStatus{NodeID: "self", Hostname: "em-work"}
		},
		GetPeers: func() []quota.PeerNode {
			return []quota.PeerNode{
				{
					NodeID: "peer-1", Hostname: "em-home-1", TailscaleIP: "100.64.0.1", Online: true, ConnectionMode: "p2p", LatencyMs: 10,
					Status: &quota.NodeStatus{Providers: []quota.ProviderStatus{{
						Provider: "codex", AvailableForCaller: true,
						Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 20}},
					}}},
				},
				{
					NodeID: "peer-2", Hostname: "em-home-2", TailscaleIP: "100.64.0.2", Online: true, ConnectionMode: "p2p", LatencyMs: 15,
					Status: &quota.NodeStatus{Providers: []quota.ProviderStatus{{
						Provider: "codex", AvailableForCaller: true,
						Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 65}},
					}}},
				},
			}
		},
		PeerBaseURL: func(c RouteCandidate) string {
			if c.NodeID == "peer-1" {
				return peer1.URL
			}
			return peer2.URL
		},
		OnPiggybackTelemetry: func(nodeID, provider string, remainingPct float64, _ int64) {
			piggyNode, piggyProv, piggyRem = nodeID, provider, remainingPct
		},
		OnFailover: func(ev quota.FailoverEvent) {
			failoverEvents = append(failoverEvents, ev)
		},
		OnOutboundStart: func(cand RouteCandidate, _ RequestMeta, wasFailover bool) func(statusCode int, servedProvider string, remainingPct float64) {
			return func(statusCode int, _ string, _ float64) {
				if statusCode > 0 {
					finalOutboundNode = cand.Hostname
					finalOutboundStatus = statusCode
					finalWasFailover = wasFailover
				}
			}
		},
	})

	payload := `{"model":"gpt-5-codex","input":"hello"}`
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/responses", bytes.NewBufferString(payload))
	rec := httptest.NewRecorder()
	local.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected failover to succeed with 200, got %d", rec.Code)
	}
	if rec.Body.String() != "data: ok-from-peer2\n\n" {
		t.Fatalf("unexpected streamed body: %q", rec.Body.String())
	}
	if peer2ReceivedBody != payload {
		t.Fatalf("peer2 did not receive intact replayed body: got %q want %q", peer2ReceivedBody, payload)
	}
	if rec.Header().Get(mesh.HeaderServedProvider) != "" || rec.Header().Get(mesh.HeaderPrimaryRemaining) != "" {
		t.Fatalf("expected X-EM-* headers stripped before returning to client, got %+v", rec.Header())
	}
	if piggyNode != "peer-2" || piggyProv != "codex" || piggyRem != 64.2 {
		t.Fatalf("unexpected piggyback callback: node=%s prov=%s rem=%v", piggyNode, piggyProv, piggyRem)
	}
	if len(failoverEvents) != 1 || failoverEvents[0].Reason != quota.RejectReserveThresholdReached {
		t.Fatalf("expected 1 failover event with reserve_threshold_reached, got %+v", failoverEvents)
	}
	if rec.Header().Get("X-EmberMesh-Node") != "em-home-2" || rec.Header().Get("X-EmberMesh-Quota-Source") != "remote-own" {
		t.Fatalf("missing local attribution headers: node=%q source=%q", rec.Header().Get("X-EmberMesh-Node"), rec.Header().Get("X-EmberMesh-Quota-Source"))
	}
	if finalOutboundNode != "em-home-2" || finalOutboundStatus != http.StatusOK || !finalWasFailover {
		t.Fatalf("unexpected outbound attribution callback: node=%q status=%d failover=%v", finalOutboundNode, finalOutboundStatus, finalWasFailover)
	}
}

func TestAntigravitySubPoolRouting(t *testing.T) {
	now := time.Now()
	cfg := config.Default()
	cfg.RoutingMode = config.RoutingModeFailover
	cfg.ApproveExternalNode("peer-agy")

	// Node has only a Gemini Ultra container whose Gemini 5h pool is exhausted,
	// while its Claude & GPT sub-pool still has 63% remaining.
	peer := quota.PeerNode{
		NodeID:         "peer-agy",
		Hostname:       "em-agy-ultra",
		TailscaleIP:    "100.64.0.9",
		Online:         true,
		ConnectionMode: "p2p",
		LatencyMs:      8,
		Status: &quota.NodeStatus{
			Providers: []quota.ProviderStatus{{
				Provider:           "gemini",
				PlanType:           "ultra",
				AvailableForCaller: true,
				SupportedProtocols: []string{quota.ProtocolGemini, quota.ProtocolOpenAIChat, quota.ProtocolClaudeMessages},
				Windows: []quota.QuotaWindow{
					{ID: quota.WindowID5h, State: quota.WindowStateExhausted, RemainingPct: 0},
				},
				Pools: []quota.QuotaPool{
					{
						ID:                 "gemini",
						Label:              "Gemini",
						AvailableForCaller: false,
						SupportedProtocols: []string{quota.ProtocolGemini, quota.ProtocolOpenAIChat},
						Windows: []quota.QuotaWindow{
							{ID: quota.WindowID5h, State: quota.WindowStateExhausted, RemainingPct: 0},
						},
					},
					{
						ID:                 "claude_gpt",
						Label:              "Claude 与 GPT",
						AvailableForCaller: true,
						SupportedProtocols: []string{quota.ProtocolClaudeMessages, quota.ProtocolOpenAIChat, quota.ProtocolResponses},
						Windows: []quota.QuotaWindow{
							{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 63},
						},
					},
				},
			}},
		},
	}

	selfStatus := quota.NodeStatus{NodeID: "self", Hostname: "em-local"}

	// By default (AllowCrossProtocolFallback == false), codex and claude subscriptions are
	// strictly separated from gemini (Antigravity) and must NOT silently match peer-agy.
	codexCands := SelectCandidates(cfg, selfStatus, []quota.PeerNode{peer}, RequestMeta{
		Protocol:          quota.ProtocolResponses,
		PreferredProvider: "codex",
		Model:             "gpt-5.3-codex",
	}, now)
	if len(codexCands) != 1 || !codexCands[0].IsSelf {
		t.Fatalf("expected codex request not to cross-match gemini node by default, got %+v", codexCands)
	}
	claudeDefaultCands := SelectCandidates(cfg, selfStatus, []quota.PeerNode{peer}, RequestMeta{
		Protocol:          quota.ProtocolClaudeMessages,
		PreferredProvider: "claude",
		Model:             "claude-sonnet-5-5",
	}, now)
	if len(claudeDefaultCands) != 1 || !claudeDefaultCands[0].IsSelf {
		t.Fatalf("expected claude request not to cross-match gemini node by default, got %+v", claudeDefaultCands)
	}

	// When AllowCrossProtocolFallback is explicitly enabled, a Claude request may fall back
	// to peer-agy's usable claude_gpt sub-pool (63%), while Gemini still sees its gemini pool exhausted.
	cfg.AllowCrossProtocolFallback = true
	cands := SelectCandidates(cfg, selfStatus, []quota.PeerNode{peer}, RequestMeta{
		Protocol:          quota.ProtocolClaudeMessages,
		PreferredProvider: "claude",
		Model:             "claude-sonnet-5-5",
	}, now)
	if len(cands) != 1 || cands[0].NodeID != "peer-agy" || cands[0].ShortWindow == nil || cands[0].ShortWindow.RemainingPct != 63 {
		t.Fatalf("expected peer-agy claude_gpt sub-pool (63%%) under cross-protocol fallback, got %+v", cands)
	}

	// Gemini request must NOT select peer-agy because its gemini sub-pool is exhausted.
	gemCands := SelectCandidates(cfg, selfStatus, []quota.PeerNode{peer}, RequestMeta{
		Protocol:          quota.ProtocolGemini,
		PreferredProvider: "gemini",
		Model:             "gemini-4-carbon",
	}, now)
	if len(gemCands) != 1 || !gemCands[0].IsSelf {
		t.Fatalf("expected fallback to self when gemini sub-pool is exhausted, got %+v", gemCands)
	}
}

func TestPerProviderIndependentRoutingAndLocalServerDispatch(t *testing.T) {
	now := time.Now()
	cfg := config.Default()
	cfg.RoutingMode = config.RoutingModeManual
	cfg.TargetNodeID = "self"
	cfg.ApproveExternalNodes("peer-codex", "peer-claude")
	// Antigravity (gemini) -> self, Codex -> peer-codex, Claude -> peer-claude
	cfg.SetProviderRoute("gemini", config.RoutingModeManual, "self")
	cfg.SetProviderRoute("codex", config.RoutingModeManual, "peer-codex")
	cfg.SetProviderRoute("claude", config.RoutingModeManual, "peer-claude")

	selfStatus := quota.NodeStatus{
		NodeID:   "self",
		Hostname: "em-local",
		Providers: []quota.ProviderStatus{
			{
				Provider:           "gemini",
				AvailableForCaller: true,
				SupportedProtocols: []string{quota.ProtocolGemini},
				Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 90, ResetAtUnix: now.Add(2 * time.Hour).Unix()}},
			},
		},
	}

	var hitLocal, hitCodexPeer, hitClaudePeer int
	localCPA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitLocal++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"served":"self-antigravity"}`))
	}))
	defer localCPA.Close()

	codexPeerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitCodexPeer++
		w.Header().Set(mesh.HeaderServedProvider, "codex")
		w.Header().Set(mesh.HeaderPrimaryRemaining, "85")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"served":"peer-codex"}`))
	}))
	defer codexPeerSrv.Close()

	claudePeerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitClaudePeer++
		w.Header().Set(mesh.HeaderServedProvider, "claude")
		w.Header().Set(mesh.HeaderPrimaryRemaining, "72")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"served":"peer-claude"}`))
	}))
	defer claudePeerSrv.Close()

	peers := []quota.PeerNode{
		{
			NodeID:         "peer-codex",
			Hostname:       "Codex-Box",
			TailscaleIP:    "100.64.0.2",
			Online:         true,
			ConnectionMode: "p2p",
			LatencyMs:      10,
			Status: &quota.NodeStatus{
				NodeID:   "peer-codex",
				Hostname: "Codex-Box",
				Providers: []quota.ProviderStatus{{
					Provider:           "codex",
					AvailableForCaller: true,
					SupportedProtocols: []string{quota.ProtocolResponses, quota.ProtocolOpenAIChat},
					Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 85, ResetAtUnix: now.Add(90 * time.Minute).Unix()}},
				}},
			},
		},
		{
			NodeID:         "peer-claude",
			Hostname:       "Claude-Box",
			TailscaleIP:    "100.64.0.3",
			Online:         true,
			IsPartner:      true,
			ConnectionMode: "p2p",
			LatencyMs:      18,
			Status: &quota.NodeStatus{
				NodeID:   "peer-claude",
				Hostname: "Claude-Box",
				Providers: []quota.ProviderStatus{{
					Provider:           "claude",
					AvailableForCaller: true,
					SupportedProtocols: []string{quota.ProtocolClaudeMessages},
					Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 72, ResetAtUnix: now.Add(40 * time.Minute).Unix()}},
				}},
			},
		},
	}

	gw := NewLocalServer(LocalGatewayDeps{
		GetConfig:      cfg.Clone,
		GetSelfStatus:  func() quota.NodeStatus { return selfStatus },
		GetPeers:       func() []quota.PeerNode { return peers },
		CPABaseURL:     func() string { return localCPA.URL },
		CPAInternalKey: func() string { return "internal-cpa" },
		PeerBaseURL: func(c RouteCandidate) string {
			if c.NodeID == "peer-codex" {
				return codexPeerSrv.URL
			}
			return claudePeerSrv.URL
		},
	})

	// 1. Gemini/Antigravity request -> routed to self
	recGem := httptest.NewRecorder()
	reqGem := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1beta/models/gemini-2.5-pro:generateContent", strings.NewReader(`{"contents":[]}`))
	gw.ServeHTTP(recGem, reqGem)
	if recGem.Code != http.StatusOK || recGem.Header().Get("X-EmberMesh-Node") != "em-local" || hitLocal != 1 {
		t.Fatalf("expected gemini routed to self, got code=%d node=%q hitLocal=%d", recGem.Code, recGem.Header().Get("X-EmberMesh-Node"), hitLocal)
	}

	// 2. Codex request -> routed to peer-codex
	recCodex := httptest.NewRecorder()
	reqCodex := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/responses", strings.NewReader(`{"model":"gpt-5.3-codex"}`))
	gw.ServeHTTP(recCodex, reqCodex)
	if recCodex.Code != http.StatusOK || recCodex.Header().Get("X-EmberMesh-Node") != "Codex-Box" || hitCodexPeer != 1 {
		t.Fatalf("expected codex routed to Codex-Box, got code=%d node=%q hitCodex=%d", recCodex.Code, recCodex.Header().Get("X-EmberMesh-Node"), hitCodexPeer)
	}

	// 3. Claude Code request -> routed to peer-claude
	recClaude := httptest.NewRecorder()
	reqClaude := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-6"}`))
	gw.ServeHTTP(recClaude, reqClaude)
	if recClaude.Code != http.StatusOK || recClaude.Header().Get("X-EmberMesh-Node") != "Claude-Box" || hitClaudePeer != 1 {
		t.Fatalf("expected claude routed to Claude-Box, got code=%d node=%q hitClaude=%d", recClaude.Code, recClaude.Header().Get("X-EmberMesh-Node"), hitClaudePeer)
	}

	// 4. Verify independent mixed routing modes (e.g. claude switched to smart_burn while codex stays manual)
	cfg.SetProviderRoute("claude", config.RoutingModeSmartBurn, "")
	claudeCands := SelectCandidates(cfg, selfStatus, peers, RequestMeta{
		Protocol:          quota.ProtocolClaudeMessages,
		PreferredProvider: "claude",
	}, now)
	if len(claudeCands) == 0 || claudeCands[0].NodeID != "peer-claude" {
		t.Fatalf("expected smart_burn for claude to pick active expiring peer-claude, got %+v", claudeCands)
	}
	codexCands := SelectCandidates(cfg, selfStatus, peers, RequestMeta{
		Protocol:          quota.ProtocolResponses,
		PreferredProvider: "codex",
	}, now)
	if len(codexCands) != 1 || codexCands[0].NodeID != "peer-codex" {
		t.Fatalf("expected codex to remain manual on peer-codex, got %+v", codexCands)
	}
}

func TestInboundSpoofedTargetProviderBlockedByGuard(t *testing.T) {
	now := time.Now()
	cfg := config.Default()
	cfg.LendingMode = config.LendingModeSharedWithReserve
	cfg.ReservePrimaryPct = 15

	var upstreamHits int
	cpaMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits++
		w.WriteHeader(http.StatusOK)
	}))
	defer cpaMock.Close()

	// Host has healthy codex (85%) and low claude (10% <= 15% reserve floor).
	selfStatus := quota.NodeStatus{
		NodeID:   "host-1",
		Hostname: "em-host",
		Providers: []quota.ProviderStatus{
			{
				Provider:           "codex",
				AvailableForCaller: true,
				SupportedProtocols: []string{quota.ProtocolResponses, quota.ProtocolOpenAIChat},
				Windows: []quota.QuotaWindow{{
					ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 85, ResetAtUnix: now.Unix() + 1800,
				}},
			},
			{
				Provider:           "claude",
				AvailableForCaller: false,
				SupportedProtocols: []string{quota.ProtocolClaudeMessages},
				Windows: []quota.QuotaWindow{{
					ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 10, ResetAtUnix: now.Unix() + 1800,
				}},
			},
		},
	}

	inbound := NewInboundHandler(InboundDeps{
		GetConfig:       func() config.Config { return cfg },
		GetSelfIdentity: func() (string, string) { return "host-1", "em-host" },
		GetSelfStatus:   func(int) quota.NodeStatus { return selfStatus },
		CPABaseURL:      func() string { return cpaMock.URL },
		CPAInternalKey:  func() string { return "cpa-secret" },
	})
	srv := httptest.NewServer(inbound)
	defer srv.Close()

	// Attacker spoofs X-EM-Target-Provider: codex while sending /v1/messages (Claude protocol).
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/internal/v1/proxy/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-6","messages":[]}`))
	req.Header.Set(mesh.HeaderTargetProvider, "codex")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get(mesh.HeaderRejectReason) != quota.RejectReserveThresholdReached {
		t.Fatalf("expected spoofed /v1/messages rejected with 503 reserve_threshold_reached, got %d %q",
			resp.StatusCode, resp.Header.Get(mesh.HeaderRejectReason))
	}
	if upstreamHits != 0 {
		t.Fatalf("expected 0 upstream hits when blocked by guard, got %d", upstreamHits)
	}
}

func TestInboundOnRequestServedOnlyOnSuccessfulUnkilled2xx(t *testing.T) {
	now := time.Now()
	cfg := config.Default()
	cfg.LendingMode = config.LendingModeSharedWithReserve
	cfg.ReservePrimaryPct = 15

	streamReady := make(chan struct{})
	var lastBodyMu sync.Mutex
	var lastBody string
	cpaMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		lastBodyMu.Lock()
		lastBody = string(b)
		lastBodyMu.Unlock()
		switch r.URL.Query().Get("mode") {
		case "429":
			w.WriteHeader(http.StatusTooManyRequests)
		case "500":
			w.WriteHeader(http.StatusInternalServerError)
		case "kill":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if fl, ok := w.(http.Flusher); ok {
				_, _ = fmt.Fprint(w, "data: partial\n\n")
				fl.Flush()
			}
			close(streamReady)
			<-r.Context().Done()
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer cpaMock.Close()

	var servedCount int
	var servedMu sync.Mutex
	prov := quota.ProviderStatus{
		Provider:           "codex",
		AvailableForCaller: true,
		SupportedProtocols: []string{quota.ProtocolResponses},
		Windows: []quota.QuotaWindow{{
			ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 80, ResetAtUnix: now.Unix() + 1800,
		}},
	}
	inbound := NewInboundHandler(InboundDeps{
		GetConfig:       func() config.Config { return cfg },
		GetSelfIdentity: func() (string, string) { return "host-1", "em-host" },
		GetSelfStatus: func(int) quota.NodeStatus {
			return quota.NodeStatus{NodeID: "host-1", Providers: []quota.ProviderStatus{prov}}
		},
		CPABaseURL:     func() string { return cpaMock.URL },
		CPAInternalKey: func() string { return "cpa-secret" },
		OnRequestServed: func(int64) {
			servedMu.Lock()
			servedCount++
			servedMu.Unlock()
		},
	})
	reqDone := make(chan struct{}, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { reqDone <- struct{}{} }()
		inbound.ServeHTTP(w, r)
	}))
	defer srv.Close()

	post := func(query, body string) int {
		resp, err := http.Post(srv.URL+"/internal/v1/proxy/v1/responses"+query, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("post %s: %v", query, err)
		}
		_, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		<-reqDone
		return resp.StatusCode
	}

	if code := post("?mode=429", `{"model":"gpt-5.3-codex"}`); code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", code)
	}
	if code := post("?mode=500", `{"model":"gpt-5.3-codex"}`); code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", code)
	}

	killDone := make(chan struct{})
	go func() {
		defer close(killDone)
		resp, err := http.Post(srv.URL+"/internal/v1/proxy/v1/responses?mode=kill", "application/json", strings.NewReader(`{"model":"gpt-5.3-codex"}`))
		if err == nil {
			_, _ = io.ReadAll(resp.Body)
			resp.Body.Close()
		}
	}()
	<-streamReady
	inbound.KillAllStreams()
	<-killDone
	<-reqDone

	servedMu.Lock()
	afterFailed := servedCount
	servedMu.Unlock()
	if afterFailed != 0 {
		t.Fatalf("expected 0 served counts after 429/500/killed, got %d", afterFailed)
	}

	payload := `{"model":"gpt-5.3-codex","input":"` + strings.Repeat("a", 5000) + `"}`
	if code := post("?mode=ok", payload); code != http.StatusOK {
		t.Fatalf("expected 200, got %d", code)
	}
	lastBodyMu.Lock()
	gotBody := lastBody
	lastBodyMu.Unlock()
	if gotBody != payload {
		t.Fatalf("expected lossless body forwarding (len %d), got len %d", len(payload), len(gotBody))
	}
	servedMu.Lock()
	finalServed := servedCount
	servedMu.Unlock()
	if finalServed != 1 {
		t.Fatalf("expected exactly 1 served count after 200 OK, got %d", finalServed)
	}
}

func TestInboundMissingNativeProviderAndCompatPoolGuard(t *testing.T) {
	now := time.Now()
	cfg := config.Default()
	cfg.LendingMode = config.LendingModeSharedWithReserve
	cfg.ReservePrimaryPct = 15

	cpaMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer cpaMock.Close()

	// 1. Host only has codex (no claude): /v1/messages MUST NOT blindly fall back to Providers[0].
	onlyCodex := quota.NodeStatus{
		NodeID: "host-codex",
		Providers: []quota.ProviderStatus{{
			Provider:           "codex",
			AvailableForCaller: true,
			SupportedProtocols: []string{quota.ProtocolResponses, quota.ProtocolOpenAIChat},
			Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 90, ResetAtUnix: now.Unix() + 1800}},
		}},
	}
	h1 := NewInboundHandler(InboundDeps{
		GetConfig:      func() config.Config { return cfg },
		GetSelfStatus:  func(int) quota.NodeStatus { return onlyCodex },
		CPABaseURL:     func() string { return cpaMock.URL },
		CPAInternalKey: func() string { return "cpa-secret" },
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/internal/v1/proxy/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-6"}`))
	req.Header.Set(mesh.HeaderTargetProvider, "codex")
	h1.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when host lacks claude and codex does not support claude_messages, got %d", rec.Code)
	}

	// 2. Host has Antigravity gemini with claude_gpt sub-pool explicitly supporting claude_messages.
	withAgy := quota.NodeStatus{
		NodeID: "host-agy",
		Providers: []quota.ProviderStatus{{
			Provider:           "gemini",
			AvailableForCaller: true,
			Pools: []quota.QuotaPool{
				{ID: "gemini", SupportedProtocols: []string{quota.ProtocolGemini}, Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 95}}},
				{ID: "claude_gpt", SupportedProtocols: []string{quota.ProtocolClaudeMessages}, Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 10}}},
			},
		}},
	}
	h2 := NewInboundHandler(InboundDeps{
		GetConfig:      func() config.Config { return cfg },
		GetSelfStatus:  func(int) quota.NodeStatus { return withAgy },
		CPABaseURL:     func() string { return cpaMock.URL },
		CPAInternalKey: func() string { return "cpa-secret" },
	})
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/internal/v1/proxy/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-6"}`))
	req2.Header.Set(mesh.HeaderTargetProvider, "gemini")
	h2.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusServiceUnavailable || rec2.Header().Get(mesh.HeaderRejectReason) != quota.RejectReserveThresholdReached {
		t.Fatalf("expected Antigravity claude_gpt sub-pool (10%%) to trigger 503 reserve_threshold_reached, got %d %q",
			rec2.Code, rec2.Header().Get(mesh.HeaderRejectReason))
	}
}

func TestInboundChatCompletionsLateAndOversizedModelBypassBlocked(t *testing.T) {
	now := time.Now()
	cfg := config.Default()
	cfg.LendingMode = config.LendingModeSharedWithReserve
	cfg.ReservePrimaryPct = 15

	var upstreamHits int
	cpaMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits++
		w.WriteHeader(http.StatusOK)
	}))
	defer cpaMock.Close()

	selfStatus := quota.NodeStatus{
		NodeID: "host-1",
		Providers: []quota.ProviderStatus{
			{
				Provider:           "codex",
				AvailableForCaller: true,
				SupportedProtocols: []string{quota.ProtocolResponses, quota.ProtocolOpenAIChat},
				Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 85, ResetAtUnix: now.Unix() + 1800}},
			},
			{
				Provider:           "claude",
				AvailableForCaller: false,
				SupportedProtocols: []string{quota.ProtocolClaudeMessages, quota.ProtocolOpenAIChat},
				Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 10, ResetAtUnix: now.Unix() + 1800}},
			},
		},
	}

	inbound := NewInboundHandler(InboundDeps{
		GetConfig:      func() config.Config { return cfg },
		GetSelfStatus:  func(int) quota.NodeStatus { return selfStatus },
		CPABaseURL:     func() string { return cpaMock.URL },
		CPAInternalKey: func() string { return "cpa-secret" },
	})

	// 1. 16 KiB leading messages field pushing "model":"claude-sonnet-4-6" past 4 KiB -> must expand peek and reject with 503 reserve_threshold_reached.
	lateBody := `{"messages":[{"role":"user","content":"` + strings.Repeat("x", 16<<10) + `"}],"model":"claude-sonnet-4-6"}`
	rec1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/internal/v1/proxy/v1/chat/completions", strings.NewReader(lateBody))
	req1.Header.Set(mesh.HeaderTargetProvider, "codex")
	inbound.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusServiceUnavailable || rec1.Header().Get(mesh.HeaderRejectReason) != quota.RejectReserveThresholdReached {
		t.Fatalf("expected 16KiB padded /v1/chat/completions rejected with 503 reserve_threshold_reached, got %d %q",
			rec1.Code, rec1.Header().Get(mesh.HeaderRejectReason))
	}

	// 2. >260 KiB padding hiding "model" past 256 KiB peek cap -> must fail-closed with 503.
	oversizedBody := `{"messages":[{"role":"user","content":"` + strings.Repeat("y", 260<<10) + `"}],"model":"claude-sonnet-4-6"}`
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/internal/v1/proxy/v1/chat/completions", strings.NewReader(oversizedBody))
	req2.Header.Set(mesh.HeaderTargetProvider, "codex")
	inbound.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected >260KiB hidden-model /v1/chat/completions fail-closed with 503, got %d", rec2.Code)
	}
	if upstreamHits != 0 {
		t.Fatalf("expected 0 upstream hits for bypass attempts, got %d", upstreamHits)
	}
}

func TestLocalGatewayPeerCooldownDemotesFailingPeer(t *testing.T) {
	var peerAHits, peerBHits int
	peerAStatus := http.StatusBadGateway
	peerBStatus := http.StatusOK

	peerA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peerAHits++
		w.WriteHeader(peerAStatus)
		_, _ = w.Write([]byte("peer-a"))
	}))
	defer peerA.Close()

	peerB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peerBHits++
		w.WriteHeader(peerBStatus)
		_, _ = w.Write([]byte("peer-b"))
	}))
	defer peerB.Close()

	cfg := config.Default()
	cfg.RoutingMode = config.RoutingModeFailover
	cfg.TargetNodeID = "peer-a"
	cfg.ApproveExternalNodes("peer-a", "peer-b")

	local := NewLocalServer(LocalGatewayDeps{
		GetConfig:     func() config.Config { return cfg },
		GetSelfStatus: func() quota.NodeStatus { return quota.NodeStatus{NodeID: "self", Hostname: "em-work"} },
		GetPeers: func() []quota.PeerNode {
			return []quota.PeerNode{
				{
					NodeID: "peer-a", Hostname: "em-a", TailscaleIP: "100.64.0.1", Online: true, ConnectionMode: "p2p", LatencyMs: 5,
					Status: &quota.NodeStatus{Providers: []quota.ProviderStatus{{
						Provider: "codex", AvailableForCaller: true,
						Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 80}},
					}}},
				},
				{
					NodeID: "peer-b", Hostname: "em-b", TailscaleIP: "100.64.0.2", Online: true, ConnectionMode: "p2p", LatencyMs: 10,
					Status: &quota.NodeStatus{Providers: []quota.ProviderStatus{{
						Provider: "codex", AvailableForCaller: true,
						Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 70}},
					}}},
				},
			}
		},
		PeerBaseURL: func(c RouteCandidate) string {
			if c.NodeID == "peer-a" {
				return peerA.URL
			}
			return peerB.URL
		},
	})

	doReq := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/responses", strings.NewReader(`{"model":"gpt-5-codex"}`))
		rec := httptest.NewRecorder()
		local.ServeHTTP(rec, req)
		return rec
	}

	// 1st request: Peer A returns 502 -> fails over to Peer B and cools Peer A down.
	if rec := doReq(); rec.Code != http.StatusOK || rec.Header().Get("X-EmberMesh-Node") != "em-b" {
		t.Fatalf("1st req expected failover to em-b, got %d node=%q", rec.Code, rec.Header().Get("X-EmberMesh-Node"))
	}
	if peerAHits != 1 || peerBHits != 1 {
		t.Fatalf("1st req expected hits A=1 B=1, got A=%d B=%d", peerAHits, peerBHits)
	}

	// 2nd request within 15s cooldown: Peer B is tried first without stalling on Peer A.
	if rec := doReq(); rec.Code != http.StatusOK || rec.Header().Get("X-EmberMesh-Node") != "em-b" {
		t.Fatalf("2nd req expected direct em-b, got %d node=%q", rec.Code, rec.Header().Get("X-EmberMesh-Node"))
	}
	if peerAHits != 1 || peerBHits != 2 {
		t.Fatalf("2nd req should bypass cooled Peer A: got A=%d B=%d", peerAHits, peerBHits)
	}

	// 3rd request: Peer B fails (503), Peer A is still retained as fallback and recovers (200) clearing cooldown.
	peerAStatus = http.StatusOK
	peerBStatus = http.StatusServiceUnavailable
	if rec := doReq(); rec.Code != http.StatusOK || rec.Header().Get("X-EmberMesh-Node") != "em-a" {
		t.Fatalf("3rd req expected fallback recovery on em-a, got %d node=%q", rec.Code, rec.Header().Get("X-EmberMesh-Node"))
	}
	if peerAHits != 2 || peerBHits != 3 {
		t.Fatalf("3rd req expected hits A=2 B=3, got A=%d B=%d", peerAHits, peerBHits)
	}
}

func TestLocalGatewayCancelSessionStreams(t *testing.T) {
	agentEntered := make(chan struct{}, 2)
	termEntered := make(chan struct{}, 1)
	termRelease := make(chan struct{})
	serverStop := make(chan struct{})
	var peerBHits int
	var mu sync.Mutex

	peerA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/v1/chat/completions") {
			termEntered <- struct{}{}
			<-termRelease
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("term-ok"))
			return
		}
		agentEntered <- struct{}{}
		if r.URL.Query().Get("phase") == "stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("data: chunk1\n\n"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		select {
		case <-r.Context().Done():
		case <-serverStop:
		}
	}))
	defer peerA.Close()
	defer close(serverStop)

	peerB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		peerBHits++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer peerB.Close()

	cfg := config.Default()
	cfg.RoutingMode = config.RoutingModeFailover
	cfg.TargetNodeID = "peer-a"
	cfg.ApproveExternalNodes("peer-a", "peer-b")
	local := NewLocalServer(LocalGatewayDeps{
		GetConfig:     func() config.Config { return cfg },
		GetSelfStatus: func() quota.NodeStatus { return quota.NodeStatus{NodeID: "self", Hostname: "em-work"} },
		GetPeers: func() []quota.PeerNode {
			mk := func(id, ip string) quota.PeerNode {
				return quota.PeerNode{
					NodeID: id, Hostname: id, TailscaleIP: ip, Online: true, ConnectionMode: "p2p", LatencyMs: 5,
					Status: &quota.NodeStatus{Providers: []quota.ProviderStatus{{
						Provider: "codex", AvailableForCaller: true,
						Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 80}},
					}}},
				}
			}
			return []quota.PeerNode{mk("peer-a", "100.64.0.1"), mk("peer-b", "100.64.0.2")}
		},
		PeerBaseURL: func(c RouteCandidate) string {
			if c.NodeID == "peer-a" {
				return peerA.URL
			}
			return peerB.URL
		},
	})
	local.SessionStore().Set(SessionRoutePolicy{SessionID: "sid_1", Scope: SessionScopeInherit, SessionToken: "tok_1"})

	startReq := func(rawURL string) chan int {
		done := make(chan int, 1)
		go func() {
			req := httptest.NewRequest(http.MethodPost, rawURL, strings.NewReader(`{"model":"gpt-5-codex"}`))
			req.Header.Set("Authorization", "Bearer tok_1")
			rec := httptest.NewRecorder()
			local.ServeHTTP(rec, req)
			done <- rec.Code
		}()
		return done
	}

	// 1. Streaming agent request + ~term request in flight concurrently.
	agentDone := startReq("http://127.0.0.1:17890/_s/sid_1/v1/responses?phase=stream")
	termDone := startReq("http://127.0.0.1:17890/_s/sid_1~term/v1/chat/completions")
	<-agentEntered
	<-termEntered

	if n := local.CancelSessionStreams("sid_1"); n != 1 {
		t.Fatalf("expected exactly 1 agent stream cancelled (excluding ~term), got %d", n)
	}
	select {
	case <-agentDone:
	case <-time.After(2 * time.Second):
		t.Fatal("streaming agent request did not exit promptly after CancelSessionStreams")
	}
	close(termRelease)
	if code := <-termDone; code != http.StatusOK {
		t.Fatalf("expected ~term request unaffected and return 200, got %d", code)
	}

	// 2. Pre-first-byte cancel must neither failover to peer-b nor mark peer-a in cooldown.
	preDone := startReq("http://127.0.0.1:17890/_s/sid_1/v1/responses?phase=header")
	<-agentEntered
	if n := local.CancelSessionStreams("sid_1"); n != 1 {
		t.Fatalf("expected 1 pre-header stream cancelled, got %d", n)
	}
	select {
	case <-preDone:
	case <-time.After(2 * time.Second):
		t.Fatal("pre-header agent request did not exit promptly after CancelSessionStreams")
	}
	mu.Lock()
	bHits := peerBHits
	mu.Unlock()
	if bHits != 0 {
		t.Fatalf("cancelled request must not failover to peer-b, got %d hits", bHits)
	}
	local.cooldownMu.RLock()
	_, cooled := local.peerCooldown[peerCooldownKey("peer-a", "codex")]
	totalCooled := len(local.peerCooldown)
	local.cooldownMu.RUnlock()
	if cooled || totalCooled != 0 {
		t.Fatalf("cancelled request must not mark healthy peer-a in cooldown: cooled=%v total=%d", cooled, totalCooled)
	}
}

func TestRemotePeerDispatchScrubsCredentialsAndSmuggledHeaders(t *testing.T) {
	var mu sync.Mutex
	var gotHeaders []http.Header

	peerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotHeaders = append(gotHeaders, r.Header.Clone())
		mu.Unlock()
		w.Header().Set(mesh.HeaderServedProvider, "codex")
		w.Header().Set(mesh.HeaderPrimaryRemaining, "80")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer peerSrv.Close()

	cfg := config.Default()
	cfg.LocalGatewayAPIKey = "super-secret-local-gw-key"
	cfg.RoutingMode = config.RoutingModeManual
	cfg.TargetNodeID = "peer-partner"
	cfg.ApproveExternalNode("peer-partner")

	store := NewSessionRouteStore()
	store.Set(SessionRoutePolicy{
		SessionID:    "sess_secret",
		Scope:        SessionScopeManual,
		TargetNodeID: "peer-partner",
		SessionToken: "super-secret-session-token",
	})

	peers := []quota.PeerNode{{
		NodeID: "peer-partner", Hostname: "em-partner", TailscaleIP: "100.64.0.77", Online: true, IsPartner: true, ConnectionMode: "p2p",
		Status: &quota.NodeStatus{Providers: []quota.ProviderStatus{{
			Provider: "codex", AvailableForCaller: true, SupportedProtocols: []string{quota.ProtocolResponses},
			Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 80}},
		}}},
	}}

	gw := NewLocalServer(LocalGatewayDeps{
		GetConfig:     cfg.Clone,
		GetSelfStatus: func() quota.NodeStatus { return quota.NodeStatus{NodeID: "self-node-id", Hostname: "em-self"} },
		GetPeers:      func() []quota.PeerNode { return peers },
		PeerBaseURL:   func(RouteCandidate) string { return peerSrv.URL },
		SessionStore:  store,
	})

	// Case 1: Global LocalGatewayAPIKey + smuggled X-EM-* headers on normal /v1/responses.
	req1 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/responses", strings.NewReader(`{"model":"gpt-5.3-codex"}`))
	req1.Header.Set("Authorization", "Bearer super-secret-local-gw-key")
	req1.Header.Set("X-Api-Key", "super-secret-local-gw-key")
	req1.Header.Set("X-Goog-Api-Key", "super-secret-local-gw-key")
	req1.Header.Set("X-EM-Target-Provider", "spoofed-provider")
	req1.Header.Set("X-EM-Source-Node", "spoofed-node")
	req1.Header.Set("X-EM-Reject-Reason", "spoofed-reason")
	req1.Header.Set("X-EM-Custom", "smuggled")
	req1.Header.Set("Originator", "codex_cli_rs")
	req1.Header.Set("Anthropic-Beta", "claude-code-20250219")
	req1.Header.Set("User-Agent", "codex-cli/1.0")
	rec1 := httptest.NewRecorder()
	gw.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("case 1 expected 200, got %d body=%s", rec1.Code, rec1.Body.String())
	}

	// Case 2: Per-session SessionToken + smuggled X-EM-* headers on /_s/sess_secret/v1/responses.
	req2 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/_s/sess_secret/v1/responses", strings.NewReader(`{"model":"gpt-5.3-codex"}`))
	req2.Header.Set("Authorization", "Bearer super-secret-session-token")
	req2.Header.Set("X-Api-Key", "super-secret-session-token")
	req2.Header.Set("X-Goog-Api-Key", "super-secret-session-token")
	req2.Header.Set("X-EM-Custom", "smuggled-2")
	req2.Header.Set("Originator", "codex_cli_rs")
	rec2 := httptest.NewRecorder()
	gw.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("case 2 expected 200, got %d body=%s", rec2.Code, rec2.Body.String())
	}

	mu.Lock()
	captured := append([]http.Header(nil), gotHeaders...)
	mu.Unlock()
	if len(captured) != 2 {
		t.Fatalf("expected 2 requests captured by peer, got %d", len(captured))
	}

	for idx, h := range captured {
		for _, forbidden := range []string{"Authorization", "X-Api-Key", "X-Goog-Api-Key", "X-EM-Custom", "X-EM-Reject-Reason"} {
			if val := h.Get(forbidden); val != "" {
				t.Fatalf("request %d leaked forbidden header %s=%q to remote peer", idx+1, forbidden, val)
			}
		}
		if h.Get(mesh.HeaderTargetProvider) != "codex" {
			t.Fatalf("request %d expected gateway-set X-EM-Target-Provider=codex, got %q", idx+1, h.Get(mesh.HeaderTargetProvider))
		}
		if h.Get(mesh.HeaderSourceNode) != "self-node-id" {
			t.Fatalf("request %d expected gateway-set X-EM-Source-Node=self-node-id, got %q", idx+1, h.Get(mesh.HeaderSourceNode))
		}
		if h.Get("Originator") != "codex_cli_rs" {
			t.Fatalf("request %d lost Originator fingerprint header", idx+1)
		}
	}
	if captured[0].Get("Anthropic-Beta") != "claude-code-20250219" || captured[0].Get("User-Agent") != "codex-cli/1.0" {
		t.Fatalf("request 1 lost fingerprint headers: %+v", captured[0])
	}
}

func TestProviderScopedCooldownAnd429(t *testing.T) {
	var mu sync.Mutex
	var peerAClaudeHits, peerACodexHits, peerBClaudeHits, peerBCodexHits int
	peerAClaudeStatus := http.StatusServiceUnavailable
	peerACodexStatus := http.StatusOK

	peerA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/v1/messages") {
			peerAClaudeHits++
			w.WriteHeader(peerAClaudeStatus)
			return
		}
		peerACodexHits++
		w.WriteHeader(peerACodexStatus)
	}))
	defer peerA.Close()

	peerB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/v1/messages") {
			peerBClaudeHits++
		} else {
			peerBCodexHits++
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer peerB.Close()

	cfg := config.Default()
	cfg.RoutingMode = config.RoutingModeFailover
	cfg.TargetNodeID = "peer-a"
	cfg.ApproveExternalNodes("peer-a", "peer-b")

	mkPeer := func(id, host, ip string, lat int) quota.PeerNode {
		return quota.PeerNode{
			NodeID: id, Hostname: host, TailscaleIP: ip, Online: true, ConnectionMode: "p2p", LatencyMs: lat,
			Status: &quota.NodeStatus{Providers: []quota.ProviderStatus{
				{
					Provider: "claude", AvailableForCaller: true, SupportedProtocols: []string{quota.ProtocolClaudeMessages},
					Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 80}},
				},
				{
					Provider: "codex", AvailableForCaller: true, SupportedProtocols: []string{quota.ProtocolResponses},
					Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 80}},
				},
			}},
		}
	}

	local := NewLocalServer(LocalGatewayDeps{
		GetConfig:     cfg.Clone,
		GetSelfStatus: func() quota.NodeStatus { return quota.NodeStatus{NodeID: "self", Hostname: "em-self"} },
		GetPeers: func() []quota.PeerNode {
			return []quota.PeerNode{mkPeer("peer-a", "em-a", "100.64.0.1", 5), mkPeer("peer-b", "em-b", "100.64.0.2", 10)}
		},
		PeerBaseURL: func(c RouteCandidate) string {
			if c.NodeID == "peer-a" {
				return peerA.URL
			}
			return peerB.URL
		},
	})

	// 1. Claude 503 on Peer A -> fails over to Peer B and cools down ONLY (peer-a, claude).
	recClaude1 := httptest.NewRecorder()
	local.ServeHTTP(recClaude1, httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-6"}`)))
	if recClaude1.Code != http.StatusOK || recClaude1.Header().Get("X-EmberMesh-Node") != "em-b" {
		t.Fatalf("claude req 1 expected failover to em-b, got %d node=%q", recClaude1.Code, recClaude1.Header().Get("X-EmberMesh-Node"))
	}

	// 2. Codex on Peer A MUST remain immediately eligible and hit Peer A directly!
	recCodex1 := httptest.NewRecorder()
	local.ServeHTTP(recCodex1, httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/responses", strings.NewReader(`{"model":"gpt-5.3-codex"}`)))
	if recCodex1.Code != http.StatusOK || recCodex1.Header().Get("X-EmberMesh-Node") != "em-a" {
		t.Fatalf("codex req 1 expected direct em-a despite claude cooldown, got %d node=%q", recCodex1.Code, recCodex1.Header().Get("X-EmberMesh-Node"))
	}

	// 3. Second Claude request skips cooled Peer A and goes directly to Peer B.
	recClaude2 := httptest.NewRecorder()
	local.ServeHTTP(recClaude2, httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-6"}`)))
	if recClaude2.Code != http.StatusOK || recClaude2.Header().Get("X-EmberMesh-Node") != "em-b" {
		t.Fatalf("claude req 2 expected direct em-b, got %d node=%q", recClaude2.Code, recClaude2.Header().Get("X-EmberMesh-Node"))
	}
	mu.Lock()
	cA, cB, xA, xB := peerAClaudeHits, peerBClaudeHits, peerACodexHits, peerBCodexHits
	mu.Unlock()
	if cA != 1 || cB != 2 || xA != 1 || xB != 0 {
		t.Fatalf("unexpected hit counts after claude 503: claude(A=%d,B=%d) codex(A=%d,B=%d)", cA, cB, xA, xB)
	}

	// 4. Retryable 429 on Codex from Peer A cools down (peer-a, codex) too.
	mu.Lock()
	peerACodexStatus = http.StatusTooManyRequests
	mu.Unlock()
	recCodex2 := httptest.NewRecorder()
	local.ServeHTTP(recCodex2, httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/responses", strings.NewReader(`{"model":"gpt-5.3-codex"}`)))
	if recCodex2.Code != http.StatusOK || recCodex2.Header().Get("X-EmberMesh-Node") != "em-b" {
		t.Fatalf("codex 429 expected failover to em-b, got %d node=%q", recCodex2.Code, recCodex2.Header().Get("X-EmberMesh-Node"))
	}
	// Next Codex request bypasses Peer A (cooled down by 429).
	recCodex3 := httptest.NewRecorder()
	local.ServeHTTP(recCodex3, httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/responses", strings.NewReader(`{"model":"gpt-5.3-codex"}`)))
	if recCodex3.Code != http.StatusOK || recCodex3.Header().Get("X-EmberMesh-Node") != "em-b" {
		t.Fatalf("codex req 3 expected direct em-b after 429 cooldown, got %d node=%q", recCodex3.Code, recCodex3.Header().Get("X-EmberMesh-Node"))
	}
	mu.Lock()
	xA2, xB2 := peerACodexHits, peerBCodexHits
	mu.Unlock()
	if xA2 != 2 || xB2 != 2 {
		t.Fatalf("expected 429 to cool down Peer A codex (want A=2, B=2), got A=%d B=%d", xA2, xB2)
	}
}

func TestAntigravityModelFirstPoolSelectionOverOpenAIChatAndServedPoolPiggyback(t *testing.T) {
	now := time.Now()
	cfg := config.Default()
	cfg.RoutingMode = config.RoutingModeFailover
	cfg.LendingMode = config.LendingModeSharedWithReserve
	cfg.ReservePrimaryPct = 15
	cfg.ApproveExternalNode("peer-agy")

	// Antigravity node where:
	// - gemini pool is HEALTHY (78%)
	// - claude_gpt pool is EXHAUSTED (0%)
	// - gemini_argon pool is HEALTHY (55%)
	agyProv := quota.ProviderStatus{
		Provider:           "gemini",
		PlanType:           "ultra",
		AvailableForCaller: true,
		SupportedProtocols: []string{quota.ProtocolGemini, quota.ProtocolOpenAIChat, quota.ProtocolClaudeMessages},
		Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 78}},
		Pools: []quota.QuotaPool{
			{
				ID:                 "gemini",
				Label:              "Gemini",
				AvailableForCaller: true,
				SupportedProtocols: []string{quota.ProtocolGemini, quota.ProtocolOpenAIChat},
				AvailableModels:    []string{"gemini-4-neon-high", "gemini-4-carbon"},
				Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 78, ResetAtUnix: now.Unix() + 1800}},
			},
			{
				ID:                 "claude_gpt",
				Label:              "Claude 与 GPT",
				AvailableForCaller: false,
				SupportedProtocols: []string{quota.ProtocolClaudeMessages, quota.ProtocolOpenAIChat, quota.ProtocolResponses},
				AvailableModels:    []string{"claude-sonnet-4-6", "gpt-5.3-codex"},
				Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateExhausted, RemainingPct: 0, ResetAtUnix: now.Unix() + 1800}},
			},
			{
				ID:                 "gemini_argon",
				Label:              "Gemini Argon",
				AvailableForCaller: true,
				SupportedProtocols: []string{quota.ProtocolGemini, quota.ProtocolOpenAIChat},
				AvailableModels:    []string{"gemini-4-argon"},
				Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 55, ResetAtUnix: now.Unix() + 1800}},
			},
		},
	}

	peer := quota.PeerNode{
		NodeID: "peer-agy", Hostname: "em-agy", TailscaleIP: "100.64.0.9", Online: true, ConnectionMode: "p2p", LatencyMs: 8,
		Status: &quota.NodeStatus{NodeID: "peer-agy", Hostname: "em-agy", Providers: []quota.ProviderStatus{agyProv}},
	}
	selfStatus := quota.NodeStatus{NodeID: "self", Hostname: "em-local"}

	// 1. Router: gemini-4-neon-high over /v1/chat/completions (ProtocolOpenAIChat) MUST select gemini pool (78%), NOT exhausted claude_gpt!
	metaGemOpenAI := DetectRequestMeta(http.MethodPost, "/v1/chat/completions", []byte(`{"model":"gemini-4-neon-high"}`))
	if metaGemOpenAI.Protocol != quota.ProtocolOpenAIChat || metaGemOpenAI.PreferredProvider != "gemini" {
		t.Fatalf("unexpected meta for gemini over openai_chat: %+v", metaGemOpenAI)
	}
	cands := SelectCandidates(cfg, selfStatus, []quota.PeerNode{peer}, metaGemOpenAI, now)
	if len(cands) != 1 || cands[0].NodeID != "peer-agy" || cands[0].ShortWindow == nil || cands[0].ShortWindow.RemainingPct != 78 {
		t.Fatalf("expected gemini-4-neon-high over openai_chat to select peer-agy gemini pool (78%%), got %+v", cands)
	}

	// 2. Router: gemini-4-argon over /v1/chat/completions MUST select gemini_argon pool (55%)!
	metaArgon := DetectRequestMeta(http.MethodPost, "/v1/chat/completions", []byte(`{"model":"gemini-4-argon"}`))
	argonCands := SelectCandidates(cfg, selfStatus, []quota.PeerNode{peer}, metaArgon, now)
	if len(argonCands) != 1 || argonCands[0].NodeID != "peer-agy" || argonCands[0].ShortWindow == nil || argonCands[0].ShortWindow.RemainingPct != 55 {
		t.Fatalf("expected gemini-4-argon over openai_chat to select gemini_argon pool (55%%), got %+v", argonCands)
	}

	// 3. InboundHandler + LocalServer end-to-end:
	//    - gemini-4-neon-high over /v1/chat/completions is admitted using gemini pool (78%), emits X-EM-Served-Pool: gemini
	//    - LocalServer invokes OnPiggybackPoolTelemetry with poolID="gemini" and strips X-EM-Served-Pool from client response!
	cpaMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer cpaMock.Close()

	inbound := NewInboundHandler(InboundDeps{
		GetConfig:       cfg.Clone,
		GetSelfIdentity: func() (string, string) { return "peer-agy", "em-agy" },
		GetSelfStatus:   func(int) quota.NodeStatus { return *peer.Status },
		CPABaseURL:      func() string { return cpaMock.URL },
		CPAInternalKey:  func() string { return "cpa-secret" },
	})
	peerSrv := httptest.NewServer(inbound)
	defer peerSrv.Close()

	var gotNode, gotProv, gotPool string
	var gotRem float64
	local := NewLocalServer(LocalGatewayDeps{
		GetConfig:     cfg.Clone,
		GetSelfStatus: func() quota.NodeStatus { return selfStatus },
		GetPeers:      func() []quota.PeerNode { return []quota.PeerNode{peer} },
		PeerBaseURL:   func(RouteCandidate) string { return peerSrv.URL },
		OnPiggybackPoolTelemetry: func(nodeID, provider, poolID string, remainingPct float64, _ int64) {
			gotNode, gotProv, gotPool, gotRem = nodeID, provider, poolID, remainingPct
		},
	})

	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/chat/completions", strings.NewReader(`{"model":"gemini-4-neon-high","messages":[]}`))
	rec := httptest.NewRecorder()
	local.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for gemini-4-neon-high over /v1/chat/completions, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get(mesh.HeaderServedPool) != "" {
		t.Fatalf("expected X-EM-Served-Pool stripped from client response, got %q", rec.Header().Get(mesh.HeaderServedPool))
	}
	if gotNode != "peer-agy" || gotProv != "gemini" || gotPool != "gemini" || gotRem != 78.0 {
		t.Fatalf("unexpected pool piggyback callback: node=%q prov=%q pool=%q rem=%.1f", gotNode, gotProv, gotPool, gotRem)
	}
}

func TestInboundMissingProviderReturnsProviderUnavailable(t *testing.T) {
	cfg := config.Default()
	cfg.LendingMode = config.LendingModeSharedWithReserve

	onlyCodex := quota.NodeStatus{
		NodeID: "host-codex",
		Providers: []quota.ProviderStatus{{
			Provider:           "codex",
			AvailableForCaller: true,
			SupportedProtocols: []string{quota.ProtocolResponses},
			Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 90}},
		}},
	}
	h := NewInboundHandler(InboundDeps{
		GetConfig:     cfg.Clone,
		GetSelfStatus: func(int) quota.NodeStatus { return onlyCodex },
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/internal/v1/proxy/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-6"}`))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for missing provider, got %d", rec.Code)
	}
	if got := rec.Header().Get(mesh.HeaderRejectReason); got != quota.RejectProviderUnavailable {
		t.Fatalf("expected X-EM-Reject-Reason=%q, got %q", quota.RejectProviderUnavailable, got)
	}
}

func TestInboundOnActiveChangedSerializedAndOrdered(t *testing.T) {
	cfg := config.Default()
	cfg.LendingMode = config.LendingModeSharedWithReserve
	cfg.MaxConcurrentStreams = 10

	cpaMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer cpaMock.Close()

	selfSt := quota.NodeStatus{
		NodeID: "host-1",
		Providers: []quota.ProviderStatus{{
			Provider:           "codex",
			AvailableForCaller: true,
			SupportedProtocols: []string{quota.ProtocolResponses},
			Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 90}},
		}},
	}

	var inCallback int32
	var overlapDetected bool
	var lastSnapLen int = -1
	var cbMu sync.Mutex

	var h *InboundHandler
	h = NewInboundHandler(InboundDeps{
		GetConfig:      cfg.Clone,
		GetSelfStatus:  func(int) quota.NodeStatus { return selfSt },
		CPABaseURL:     func() string { return cpaMock.URL },
		CPAInternalKey: func() string { return "cpa-secret" },
		OnActiveChanged: func(streams []quota.ActiveStreamInfo) {
			cbMu.Lock()
			if inCallback > 0 {
				overlapDetected = true
			}
			inCallback++
			cbMu.Unlock()

			// Exercise re-entrancy into h.ActiveStreamCount() to verify h.mu is NOT held during callback.
			_ = h.ActiveStreamCount()
			time.Sleep(time.Millisecond)

			cbMu.Lock()
			lastSnapLen = len(streams)
			inCallback--
			cbMu.Unlock()
		},
	})
	var handlerWg sync.WaitGroup
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlerWg.Add(1)
		defer handlerWg.Done()
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Post(srv.URL+"/internal/v1/proxy/v1/responses", "application/json", strings.NewReader(`{"model":"gpt-5.3-codex"}`))
			if err != nil {
				t.Errorf("request failed: %v", err)
				return
			}
			_, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
		}()
	}
	wg.Wait()
	handlerWg.Wait()

	cbMu.Lock()
	overlap := overlapDetected
	finalLen := lastSnapLen
	cbMu.Unlock()
	if overlap {
		t.Fatal("OnActiveChanged callbacks overlapped concurrently")
	}
	if finalLen != 0 {
		t.Fatalf("expected final OnActiveChanged snapshot to be empty (0 active streams), got %d", finalLen)
	}
}

type failingAfterPrefixReader struct {
	prefix []byte
	sent   bool
	err    error
}

func (f *failingAfterPrefixReader) Read(p []byte) (int, error) {
	if !f.sent {
		n := copy(p, f.prefix)
		f.prefix = f.prefix[n:]
		if len(f.prefix) == 0 {
			f.sent = true
		}
		return n, nil
	}
	return 0, f.err
}

func TestLocalServerDecomposedEdgeCases(t *testing.T) {
	now := time.Now()
	cfg := config.Default()
	cfg.RoutingMode = config.RoutingModeFailover
	cfg.TargetNodeID = "self"
	cfg.ApproveExternalNode("peer-1")

	selfSt := quota.NodeStatus{
		NodeID:   "self",
		Hostname: "em-local",
		Providers: []quota.ProviderStatus{{
			Provider:           "codex",
			AvailableForCaller: true,
			Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 80, ResetAtUnix: now.Add(time.Hour).Unix()}},
		}},
	}
	peers := []quota.PeerNode{{
		NodeID: "peer-1", Hostname: "em-peer-1", TailscaleIP: "100.64.0.50", Online: true, ConnectionMode: "p2p", LatencyMs: 10,
		Status: &quota.NodeStatus{Providers: []quota.ProviderStatus{{
			Provider:           "codex",
			AvailableForCaller: true,
			Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 70, ResetAtUnix: now.Add(time.Hour).Unix()}},
		}}},
	}}

	outboundCalls := 0
	local := NewLocalServer(LocalGatewayDeps{
		GetConfig:     cfg.Clone,
		GetSelfStatus: func() quota.NodeStatus { return selfSt },
		GetPeers:      func() []quota.PeerNode { return peers },
		OnOutboundStart: func(RouteCandidate, RequestMeta, bool) func(int, string, float64) {
			outboundCalls++
			return func(int, string, float64) {}
		},
	})

	// 1. Control endpoint when ControlHandler is nil -> 404 control_unavailable.
	recCtrl := httptest.NewRecorder()
	local.ServeHTTP(recCtrl, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:17890/_embermesh/control/ping", nil))
	if recCtrl.Code != http.StatusNotFound || !strings.Contains(recCtrl.Body.String(), "control_unavailable") {
		t.Fatalf("expected 404 control_unavailable, got %d body=%s", recCtrl.Code, recCtrl.Body.String())
	}

	// 2. Malformed /_s/ and /_node/ prefixes -> 400 invalid_route_prefix.
	for _, badPath := range []string{"/_s/only-session", "/_s//v1/responses", "/_node/only-node"} {
		recBad := httptest.NewRecorder()
		local.ServeHTTP(recBad, httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890"+badPath, nil))
		if recBad.Code != http.StatusBadRequest || !strings.Contains(recBad.Body.String(), "invalid_route_prefix") {
			t.Fatalf("%s: expected 400 invalid_route_prefix, got %d body=%s", badPath, recBad.Code, recBad.Body.String())
		}
	}

	// 3. Body read error during multi-candidate failover buffering -> 400 without invoking upstream/OnOutboundStart.
	//    Prefix must exceed modelPeekBytes (4 KiB) so peekRequestBody does not hit EOF before prepareAttemptBody.
	prefixPayload := `{"model":"gpt-5.3-codex","pad":"` + strings.Repeat("a", modelPeekBytes+64)
	bodyReader := &failingAfterPrefixReader{
		prefix: []byte(prefixPayload),
		err:    errors.New("simulated client reset"),
	}
	reqErr := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/responses", io.NopCloser(bodyReader))
	recErr := httptest.NewRecorder()
	local.ServeHTTP(recErr, reqErr)
	if recErr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on request body read failure, got %d body=%s", recErr.Code, recErr.Body.String())
	}
	if outboundCalls != 0 {
		t.Fatalf("expected zero upstream dispatches on body read error, got %d", outboundCalls)
	}

	// 4. prepareAttemptBody releases prep buffers and preserves exact payload in single-shot mode.
	prep := &preparedRequest{
		prefixBuf:     []byte("hello "),
		bodyRest:      strings.NewReader("world"),
		bodyExhausted: false,
	}
	buf, singleShot, canRetry, err := prepareAttemptBody(prep, false)
	if err != nil || canRetry || buf != nil {
		t.Fatalf("expected single-shot streaming reader, got buf=%v canRetry=%v err=%v", buf, canRetry, err)
	}
	if prep.prefixBuf != nil || prep.bodyRest != nil {
		t.Fatal("expected prepareAttemptBody to clear prep buffers immediately")
	}
	gotAll, err := io.ReadAll(singleShot)
	if err != nil || string(gotAll) != "hello world" {
		t.Fatalf("unexpected single-shot payload: %q err=%v", string(gotAll), err)
	}
}
