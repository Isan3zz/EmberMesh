package gateway

import (
	"encoding/json"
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

func TestSessionTokenPreAuthIndependentOfGlobalKey(t *testing.T) {
	cfg := config.Default()
	cfg.LocalGatewayAPIKey = "global-secret-key"

	var receivedPath string
	cpaMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer cpaMock.Close()

	store := NewSessionRouteStore()
	store.Set(SessionRoutePolicy{
		SessionID:    "sess_alpha",
		Scope:        SessionScopeManual,
		TargetNodeID: "self",
		SessionToken: "sess-random-token-64hex",
	})

	// ListSanitized must strictly redact SessionToken.
	listed := store.ListSanitized()
	if len(listed) != 1 || listed[0].SessionToken != "" {
		t.Fatalf("ListSanitized leaked session_token: %+v", listed)
	}

	gw := NewLocalServer(LocalGatewayDeps{
		GetConfig:      cfg.Clone,
		GetSelfStatus:  func() quota.NodeStatus { return quota.NodeStatus{NodeID: "self", Hostname: "em-local"} },
		GetPeers:       func() []quota.PeerNode { return nil },
		CPABaseURL:     func() string { return cpaMock.URL },
		CPAInternalKey: func() string { return "internal-cpa" },
		SessionStore:   store,
	})

	// 1. Session request using global key (NOT session_token) must fail with 401.
	reqBad := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/_s/sess_alpha/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-6"}`))
	reqBad.Header.Set("Authorization", "Bearer global-secret-key")
	recBad := httptest.NewRecorder()
	gw.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when using global key on /_s/, got %d", recBad.Code)
	}

	// 2. Session request using session_token succeeds even when global LocalGatewayAPIKey is set.
	for _, hdr := range [][2]string{
		{"Authorization", "Bearer sess-random-token-64hex"},
		{"X-Api-Key", "sess-random-token-64hex"},
		{"X-Goog-Api-Key", "sess-random-token-64hex"},
	} {
		receivedPath = ""
		reqOK := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/_s/sess_alpha/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-6"}`))
		reqOK.Header.Set(hdr[0], hdr[1])
		recOK := httptest.NewRecorder()
		gw.ServeHTTP(recOK, reqOK)
		if recOK.Code != http.StatusOK {
			t.Fatalf("header %s: expected 200, got %d body=%s", hdr[0], recOK.Code, recOK.Body.String())
		}
		if receivedPath != "/v1/messages" {
			t.Fatalf("header %s: expected stripped forwardPath /v1/messages, got %q", hdr[0], receivedPath)
		}
		if recOK.Header().Get("X-EmberMesh-Session") != "sess_alpha" {
			t.Fatalf("header %s: missing X-EmberMesh-Session header, got %q", hdr[0], recOK.Header().Get("X-EmberMesh-Session"))
		}
	}

	// 3. Normal /v1/messages still enforces global LocalGatewayAPIKey.
	reqNormBad := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/messages", strings.NewReader(`{}`))
	recNormBad := httptest.NewRecorder()
	gw.ServeHTTP(recNormBad, reqNormBad)
	if recNormBad.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on normal /v1/messages without global key, got %d", recNormBad.Code)
	}
}

func TestConcurrentSessionsManualStrict503VsSmartBurnAndTermSource(t *testing.T) {
	now := time.Now()
	cfg := config.Default()
	cfg.RoutingMode = config.RoutingModeManual
	cfg.TargetNodeID = "self"
	// Set minimalist tray per-provider route to verify non-inherit sessions supersede it,
	// while inherit sessions still follow it.
	cfg.SetProviderRoute("claude", config.RoutingModeManual, "self")
	cfg.ApproveExternalNodes("peer-a", "peer-b")
	cfg.SetNodeAlias("peer-b", "Home-PC")

	var mu sync.Mutex
	peerAOnline := true
	var selfHits, peerAHits, peerBHits int
	var recordedMetas []RequestMeta

	selfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		selfHits++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer selfSrv.Close()

	peerASrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		peerAHits++
		mu.Unlock()
		w.Header().Set(mesh.HeaderServedProvider, "claude")
		w.Header().Set(mesh.HeaderPrimaryRemaining, "80")
		w.WriteHeader(http.StatusOK)
	}))
	defer peerASrv.Close()

	peerBSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		peerBHits++
		mu.Unlock()
		w.Header().Set(mesh.HeaderServedProvider, "claude")
		w.Header().Set(mesh.HeaderPrimaryRemaining, "45")
		w.WriteHeader(http.StatusOK)
	}))
	defer peerBSrv.Close()

	selfStatus := quota.NodeStatus{
		NodeID:   "self-id",
		Hostname: "em-local",
		Providers: []quota.ProviderStatus{{
			Provider:           "claude",
			AvailableForCaller: true,
			SupportedProtocols: []string{quota.ProtocolClaudeMessages},
			Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateIdleUnstarted, RemainingPct: 100}},
		}},
	}

	getPeers := func() []quota.PeerNode {
		mu.Lock()
		aOnline := peerAOnline
		mu.Unlock()
		return []quota.PeerNode{
			{
				NodeID: "peer-a", Hostname: "em-peer-a", TailscaleIP: "100.64.0.10", Online: aOnline, ConnectionMode: "p2p", LatencyMs: 10,
				Status: &quota.NodeStatus{Providers: []quota.ProviderStatus{{
					Provider: "claude", AvailableForCaller: true, SupportedProtocols: []string{quota.ProtocolClaudeMessages},
					Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 80, ResetAtUnix: now.Add(3 * time.Hour).Unix()}},
				}}},
			},
			{
				NodeID: "peer-b", Hostname: "em-peer-b", TailscaleIP: "100.64.0.11", Online: true, ConnectionMode: "p2p", LatencyMs: 12,
				Status: &quota.NodeStatus{Providers: []quota.ProviderStatus{{
					Provider: "claude", AvailableForCaller: true, SupportedProtocols: []string{quota.ProtocolClaudeMessages},
					Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 45, ResetAtUnix: now.Add(20 * time.Minute).Unix()}},
				}}},
			},
		}
	}

	store := NewSessionRouteStore()
	store.Set(SessionRoutePolicy{SessionID: "sess_a", Scope: SessionScopeManual, TargetNodeID: "peer-a", SessionToken: "tok-a"})
	store.Set(SessionRoutePolicy{SessionID: "sess_b", Scope: SessionScopeSmartBurn, SessionToken: "tok-b"})
	store.Set(SessionRoutePolicy{SessionID: "sess_inherit", Scope: SessionScopeInherit, SessionToken: "tok-i"})

	gw := NewLocalServer(LocalGatewayDeps{
		GetConfig:      cfg.Clone,
		GetSelfStatus:  func() quota.NodeStatus { return selfStatus },
		GetPeers:       getPeers,
		CPABaseURL:     func() string { return selfSrv.URL },
		CPAInternalKey: func() string { return "cpa" },
		PeerBaseURL: func(c RouteCandidate) string {
			if c.NodeID == "peer-a" {
				return peerASrv.URL
			}
			return peerBSrv.URL
		},
		SessionStore: store,
		OnOutboundStart: func(_ RouteCandidate, meta RequestMeta, _ bool) func(int, string, float64) {
			mu.Lock()
			recordedMetas = append(recordedMetas, meta)
			mu.Unlock()
			return func(int, string, float64) {}
		},
	})

	// Run concurrent Session A (manual -> peer-a), Session B (smart_burn -> peer-b),
	// Session Inherit (follows tray per-provider route -> self), and Session B ~term.
	var wg sync.WaitGroup
	errs := make(chan string, 4)

	runReq := func(path, tok, wantNode string) {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890"+path, strings.NewReader(`{"model":"claude-sonnet-4-6"}`))
		req.Header.Set("X-Api-Key", tok)
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Header().Get("X-EmberMesh-Node") != wantNode {
			errs <- path + ": got status=" + http.StatusText(rec.Code) + " node=" + rec.Header().Get("X-EmberMesh-Node") + " want=" + wantNode
		}
	}

	wg.Add(4)
	go runReq("/_s/sess_a/v1/messages", "tok-a", "em-peer-a")
	go runReq("/_s/sess_b/v1/messages", "tok-b", "em-peer-b")
	go runReq("/_s/sess_b~term/v1/messages", "tok-b", "em-peer-b")
	go runReq("/_s/sess_inherit/v1/messages", "tok-i", "em-local")
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatal(msg)
	}

	// Verify terminal source isolation in RequestMeta.
	foundTerm := false
	for _, m := range recordedMetas {
		if m.SessionID == "sess_b" && m.Source == "terminal" {
			foundTerm = true
		}
	}
	if !foundTerm {
		t.Fatalf("expected recorded meta with session=sess_b source=terminal, got %+v", recordedMetas)
	}

	// Take peer-a offline: Session A (strict manual) MUST return 503 target_node_unavailable
	// and NEVER silently burn self!
	mu.Lock()
	peerAOnline = false
	selfBefore := selfHits
	mu.Unlock()

	reqOffline := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/_s/sess_a/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-6"}`))
	reqOffline.Header.Set("X-Api-Key", "tok-a")
	recOffline := httptest.NewRecorder()
	gw.ServeHTTP(recOffline, reqOffline)
	if recOffline.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 target_node_unavailable for offline manual target, got %d body=%s", recOffline.Code, recOffline.Body.String())
	}
	if !strings.Contains(recOffline.Body.String(), "target_node_unavailable") {
		t.Fatalf("expected target_node_unavailable error type, got %s", recOffline.Body.String())
	}
	mu.Lock()
	selfAfter := selfHits
	mu.Unlock()
	if selfAfter != selfBefore {
		t.Fatalf("strict manual mode silently burned self! selfHits before=%d after=%d", selfBefore, selfAfter)
	}

	// Stateless /_node/<alias> resolves via NodeAliases ("Home-PC" -> peer-b).
	reqAlias := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/_node/home-pc/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-6"}`))
	recAlias := httptest.NewRecorder()
	gw.ServeHTTP(recAlias, reqAlias)
	if recAlias.Code != http.StatusOK || recAlias.Header().Get("X-EmberMesh-Node") != "em-peer-b" {
		t.Fatalf("expected /_node/home-pc to route to em-peer-b, got %d node=%q", recAlias.Code, recAlias.Header().Get("X-EmberMesh-Node"))
	}
}

func TestComplianceGuardAcrossAllRoutingModes(t *testing.T) {
	now := time.Now()
	cfg := config.Default()
	cfg.RoutingMode = config.RoutingModeSmartBurn
	// Only peer-approved is approved; peer-unapproved is NOT in ApprovedExternalNodeIDs.
	cfg.ApproveExternalNode("peer-approved")

	selfStatus := quota.NodeStatus{
		NodeID:   "self",
		Hostname: "em-local",
		Providers: []quota.ProviderStatus{{
			Provider:           "codex",
			AvailableForCaller: true,
			Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateIdleUnstarted, RemainingPct: 100}},
		}},
	}
	peers := []quota.PeerNode{
		{
			NodeID: "peer-unapproved", Hostname: "em-partner-new", TailscaleIP: "100.64.0.20", Online: true, IsPartner: true, ConnectionMode: "p2p", LatencyMs: 5,
			Status: &quota.NodeStatus{Providers: []quota.ProviderStatus{{
				Provider: "codex", AvailableForCaller: true,
				Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 40, ResetAtUnix: now.Add(10 * time.Minute).Unix()}},
			}}},
		},
		{
			NodeID: "peer-approved", Hostname: "em-home", TailscaleIP: "100.64.0.21", Online: true, ConnectionMode: "p2p", LatencyMs: 15,
			Status: &quota.NodeStatus{Providers: []quota.ProviderStatus{{
				Provider: "codex", AvailableForCaller: true,
				Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 70, ResetAtUnix: now.Add(60 * time.Minute).Unix()}},
			}}},
		},
	}

	// 1. Smart Burn MUST skip unapproved partner even though it expires sooner.
	sbCands := SelectCandidates(cfg, selfStatus, peers, RequestMeta{Protocol: quota.ProtocolResponses, PreferredProvider: "codex"}, now)
	for _, c := range sbCands {
		if c.NodeID == "peer-unapproved" {
			t.Fatalf("smart_burn silently selected unapproved external node: %+v", sbCands)
		}
	}
	if len(sbCands) == 0 || sbCands[0].NodeID != "peer-approved" {
		t.Fatalf("expected peer-approved first in smart_burn, got %+v", sbCands)
	}

	// 2. Failover MUST also skip unapproved partner.
	cfgFO := cfg.Clone()
	cfgFO.RoutingMode = config.RoutingModeFailover
	cfgFO.TargetNodeID = "self"
	foCands := SelectCandidates(cfgFO, selfStatus, peers, RequestMeta{Protocol: quota.ProtocolResponses, PreferredProvider: "codex"}, now)
	for _, c := range foCands {
		if c.NodeID == "peer-unapproved" {
			t.Fatalf("failover silently selected unapproved external node: %+v", foCands)
		}
	}

	// 3. Explicit /_node/<unapproved> returns 403 compliance_confirm_required with node_id.
	gw := NewLocalServer(LocalGatewayDeps{
		GetConfig:     cfg.Clone,
		GetSelfStatus: func() quota.NodeStatus { return selfStatus },
		GetPeers:      func() []quota.PeerNode { return peers },
	})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/_node/peer-unapproved/v1/responses", strings.NewReader(`{"model":"gpt-5.3-codex"}`))
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 compliance_confirm_required, got %d body=%s", rec.Code, rec.Body.String())
	}
	var errResp struct {
		Error struct {
			Type   string `json:"type"`
			NodeID string `json:"node_id"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("decode 403 error: %v", err)
	}
	if errResp.Error.Type != "compliance_confirm_required" || errResp.Error.NodeID != "peer-unapproved" {
		t.Fatalf("unexpected 403 payload: %+v", errResp)
	}
}

func TestLoopbackHostAndLayeredOriginGuards(t *testing.T) {
	cpaMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer cpaMock.Close()

	store := NewSessionRouteStore()
	store.Set(SessionRoutePolicy{SessionID: "s1", Scope: SessionScopeManual, TargetNodeID: "self", SessionToken: "tok1"})

	controlHandler := ControlAuthMiddleware(func() string { return "ctrl-secret" }, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	gw := NewLocalServer(LocalGatewayDeps{
		GetConfig:      config.Default,
		GetSelfStatus:  func() quota.NodeStatus { return quota.NodeStatus{NodeID: "self", Hostname: "em-local"} },
		GetPeers:       func() []quota.PeerNode { return nil },
		CPABaseURL:     func() string { return cpaMock.URL },
		CPAInternalKey: func() string { return "cpa" },
		StatusHandler:  func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) },
		ControlHandler: controlHandler,
		SessionStore:   store,
	})

	// 1. DNS Rebinding non-loopback Host blocked on all endpoints.
	for _, u := range []string{
		"http://evil.com:17890/_embermesh/status",
		"http://evil.com:17890/_embermesh/control/ping",
		"http://evil.com:17890/v1/responses",
		"http://evil.com:17890/_s/s1/v1/responses",
	} {
		req := httptest.NewRequest(http.MethodGet, u, nil)
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s: expected 403 for non-loopback Host, got %d", u, rec.Code)
		}
	}

	// 2. Strict Origin rejection on control, status, and /_s/ (even file:// rejected).
	for _, tc := range []struct {
		method, url, auth, origin string
	}{
		{http.MethodGet, "http://127.0.0.1:17890/_embermesh/control/ping", "Bearer ctrl-secret", "https://evil.com"},
		{http.MethodGet, "http://127.0.0.1:17890/_embermesh/control/ping", "Bearer ctrl-secret", "file://"},
		{http.MethodGet, "http://127.0.0.1:17890/_embermesh/status", "", "https://evil.com"},
		{http.MethodGet, "http://127.0.0.1:17890/_embermesh/status", "", "app://desktop"},
		{http.MethodPost, "http://127.0.0.1:17890/_s/s1/v1/responses", "Bearer tok1", "file://"},
	} {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		if tc.auth != "" {
			req.Header.Set("Authorization", tc.auth)
		}
		req.Header.Set("Origin", tc.origin)
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s Origin=%q: expected 403, got %d", tc.url, tc.origin, rec.Code)
		}
	}

	// 3. Layered Origin on /v1/*: browser origins (http/https/null) rejected; desktop origins (file://, app://, vscode-webview://) allowed.
	for _, badOrigin := range []string{"http://evil.local", "https://evil.com", "null"} {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/responses", strings.NewReader(`{}`))
		req.Header.Set("Origin", badOrigin)
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("/v1/responses Origin=%q: expected 403, got %d", badOrigin, rec.Code)
		}
	}
	for _, desktopOrigin := range []string{"file://", "app://cherry-studio", "vscode-webview://1234"} {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/responses", strings.NewReader(`{}`))
		req.Header.Set("Origin", desktopOrigin)
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("/v1/responses Origin=%q: expected 200 for desktop container, got %d", desktopOrigin, rec.Code)
		}
	}

	// 4. ControlAuthMiddleware succeeds with valid loopback Host, empty Origin, and matching Bearer token.
	reqCtrl := httptest.NewRequest(http.MethodGet, "http://localhost:17890/_embermesh/control/ping", nil)
	reqCtrl.Header.Set("Authorization", "Bearer ctrl-secret")
	recCtrl := httptest.NewRecorder()
	gw.ServeHTTP(recCtrl, reqCtrl)
	if recCtrl.Code != http.StatusOK {
		t.Fatalf("expected 200 for authorized control request, got %d", recCtrl.Code)
	}
}

func TestForwardPathProtocolAndModelSniffing(t *testing.T) {
	// 1. Gemini URL path model extraction + query preservation across /_s/<sid>.
	var gotPath, gotQuery string
	var gotMeta RequestMeta
	cpaMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		w.WriteHeader(http.StatusOK)
	}))
	defer cpaMock.Close()

	store := NewSessionRouteStore()
	store.Set(SessionRoutePolicy{SessionID: "s_agy", Scope: SessionScopeManual, TargetNodeID: "self", SessionToken: "tok_agy"})

	gw := NewLocalServer(LocalGatewayDeps{
		GetConfig:      config.Default,
		GetSelfStatus:  func() quota.NodeStatus { return quota.NodeStatus{NodeID: "self", Hostname: "em-local"} },
		GetPeers:       func() []quota.PeerNode { return nil },
		CPABaseURL:     func() string { return cpaMock.URL },
		CPAInternalKey: func() string { return "cpa" },
		SessionStore:   store,
		OnOutboundStart: func(_ RouteCandidate, meta RequestMeta, _ bool) func(int, string, float64) {
			gotMeta = meta
			return func(int, string, float64) {}
		},
	})

	reqGem := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/_s/s_agy/v1beta/models/gemini-4-neon-high:streamGenerateContent?alt=sse", strings.NewReader(`{"contents":[]}`))
	reqGem.Header.Set("X-Goog-Api-Key", "tok_agy")
	recGem := httptest.NewRecorder()
	gw.ServeHTTP(recGem, reqGem)
	if recGem.Code != http.StatusOK {
		t.Fatalf("expected 200 for Gemini /_s request, got %d", recGem.Code)
	}
	if gotPath != "/v1beta/models/gemini-4-neon-high:streamGenerateContent" || gotQuery != "alt=sse" {
		t.Fatalf("unexpected forwarded path/query: path=%q query=%q", gotPath, gotQuery)
	}
	if gotMeta.Protocol != quota.ProtocolGemini || gotMeta.Model != "gemini-4-neon-high" || gotMeta.PreferredProvider != "gemini" {
		t.Fatalf("unexpected Gemini RequestMeta: %+v", gotMeta)
	}

	// 2. /_s/<sid>/v1/models sets IsModelsList.
	reqModels := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:17890/_s/s_agy/v1/models", nil)
	reqModels.Header.Set("Authorization", "Bearer tok_agy")
	recModels := httptest.NewRecorder()
	gw.ServeHTTP(recModels, reqModels)
	if recModels.Code != http.StatusOK || !gotMeta.IsModelsList || gotPath != "/v1/models" {
		t.Fatalf("unexpected /v1/models sniffing: code=%d meta=%+v path=%q", recModels.Code, gotMeta, gotPath)
	}

	// 3. Top-level JSON model scan ignores nested `"model":"fake"` inside messages array!
	body := `{"messages":[{"role":"user","content":"please inspect {\"model\":\"claude-fake\"}"},{"role":"assistant","model":"fake-nested"}],"model":"gpt-5.3-codex"}`
	meta := DetectRequestMeta(http.MethodPost, "/v1/chat/completions", []byte(body))
	if meta.Model != "gpt-5.3-codex" || meta.PreferredProvider != "codex" {
		t.Fatalf("top-level JSON model scan corrupted by nested prompt text: %+v", meta)
	}

	// 4. Truncated JSON prefix still extracts top-level model cleanly without touching nested content.
	trunc := `{"messages":[{"role":"user","content":"{\"model\":\"fake\"}"}],"model":"claude-opus-4-7","stream":true,"extra":"unterminated`
	metaTrunc := DetectRequestMeta(http.MethodPost, "/v1/messages", []byte(trunc))
	if metaTrunc.Model != "claude-opus-4-7" || metaTrunc.PreferredProvider != "claude" {
		t.Fatalf("truncated top-level JSON model scan failed: %+v", metaTrunc)
	}
}
