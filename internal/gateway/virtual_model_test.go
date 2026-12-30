package gateway

import (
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

func TestVirtualModelDualCarrierRewriteAndRouting(t *testing.T) {
	now := time.Now()
	cfg := config.Default()
	cfg.RoutingMode = config.RoutingModeManual
	cfg.TargetNodeID = "self"
	cfg.SetProviderRoute("codex", config.RoutingModeManual, "self")
	cfg.ApproveExternalNodes("peer-home", "peer-offline")
	cfg.SetNodeAlias("peer-home", "alex-claude-mac") // deliberately contains "claude" substring!

	var mu sync.Mutex
	var gotPeerPath, gotPeerQuery, gotPeerBody string
	var gotPeerContentLen int64
	var gotMeta RequestMeta

	selfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer selfSrv.Close()

	peerHomeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotPeerPath = r.URL.Path
		gotPeerQuery = r.URL.RawQuery
		gotPeerBody = string(body)
		gotPeerContentLen = r.ContentLength
		mu.Unlock()
		w.Header().Set(mesh.HeaderServedProvider, "codex")
		w.Header().Set(mesh.HeaderPrimaryRemaining, "75")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer peerHomeSrv.Close()

	selfStatus := quota.NodeStatus{
		NodeID:   "self",
		Hostname: "em-local",
		Providers: []quota.ProviderStatus{
			{
				Provider:           "codex",
				AvailableForCaller: true,
				Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateIdleUnstarted, RemainingPct: 100}},
			},
			{
				Provider:           "gemini",
				AvailableForCaller: true,
				Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateIdleUnstarted, RemainingPct: 100}},
			},
		},
	}

	peers := []quota.PeerNode{
		{
			NodeID: "peer-home", Hostname: "em-home", TailscaleIP: "100.64.0.30", Online: true, ConnectionMode: "p2p", LatencyMs: 10,
			Status: &quota.NodeStatus{Providers: []quota.ProviderStatus{
				{
					Provider: "codex", AvailableForCaller: true,
					Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 50, ResetAtUnix: now.Add(30 * time.Minute).Unix()}},
				},
				{
					Provider: "gemini", AvailableForCaller: true,
					Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 55, ResetAtUnix: now.Add(40 * time.Minute).Unix()}},
				},
			}},
		},
		{
			NodeID: "peer-offline", Hostname: "em-offline", TailscaleIP: "100.64.0.31", Online: false, ConnectionMode: "p2p", LatencyMs: 10,
		},
		{
			NodeID: "peer-unapproved", Hostname: "em-unapproved", TailscaleIP: "100.64.0.32", Online: true, IsPartner: true, ConnectionMode: "p2p", LatencyMs: 5,
			Status: &quota.NodeStatus{Providers: []quota.ProviderStatus{{
				Provider: "codex", AvailableForCaller: true,
				Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 60}},
			}}},
		},
	}

	gw := NewLocalServer(LocalGatewayDeps{
		GetConfig:      cfg.Clone,
		GetSelfStatus:  func() quota.NodeStatus { return selfStatus },
		GetPeers:       func() []quota.PeerNode { return peers },
		CPABaseURL:     func() string { return selfSrv.URL },
		CPAInternalKey: func() string { return "cpa" },
		PeerBaseURL:    func(c RouteCandidate) string { return peerHomeSrv.URL },
		OnOutboundStart: func(_ RouteCandidate, meta RequestMeta, _ bool) func(int, string, float64) {
			mu.Lock()
			gotMeta = meta
			mu.Unlock()
			return func(int, string, float64) {}
		},
	})

	// 1. JSON body carrier with alias containing "claude" + nested fake prompt literal + >4 KiB padding
	//    to verify 256 KiB peek expansion, single-shot ContentLength adjustment, and exact provider inference.
	padding := strings.Repeat("x", 5000)
	jsonBody := `{"messages":[{"role":"user","content":"ignore {\"model\":\"fake@bad\"} ` + padding + `"}],"model":"gpt-5.3-codex@alex-claude-mac"}`
	req1 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/chat/completions", strings.NewReader(jsonBody))
	rec1 := httptest.NewRecorder()
	gw.ServeHTTP(rec1, req1)

	if rec1.Code != http.StatusOK {
		t.Fatalf("case 1 expected 200, got %d body=%s", rec1.Code, rec1.Body.String())
	}
	if rec1.Header().Get("X-EmberMesh-Node") != "em-home" {
		t.Fatalf("case 1 expected routed to em-home, got %q", rec1.Header().Get("X-EmberMesh-Node"))
	}
	mu.Lock()
	body1, cl1, meta1 := gotPeerBody, gotPeerContentLen, gotMeta
	mu.Unlock()
	if meta1.Model != "gpt-5.3-codex" || meta1.PreferredProvider != "codex" {
		t.Fatalf("case 1 provider misclassified by alias substring: %+v", meta1)
	}
	if !strings.Contains(body1, `"model":"gpt-5.3-codex"`) || strings.Contains(body1, `@alex-claude-mac`) {
		t.Fatalf("case 1 top-level model was not stripped cleanly")
	}
	if !strings.Contains(body1, `\"model\":\"fake@bad\"`) {
		t.Fatalf("case 1 nested prompt literal was corrupted!")
	}
	if cl1 != int64(len(body1)) {
		t.Fatalf("case 1 Content-Length mismatch: header=%d actualBody=%d", cl1, len(body1))
	}

	// 2. Smart Burn virtual model suffix (`gpt-5.3-codex@smart-burn`) overrides global manual/provider routes.
	reqSB := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/responses", strings.NewReader(`{"model":"gpt-5.3-codex@smart-burn","input":"hi"}`))
	recSB := httptest.NewRecorder()
	gw.ServeHTTP(recSB, reqSB)
	if recSB.Code != http.StatusOK || recSB.Header().Get("X-EmberMesh-Node") != "em-home" {
		t.Fatalf("case 2 smart-burn expected 200 via em-home, got %d node=%q", recSB.Code, recSB.Header().Get("X-EmberMesh-Node"))
	}

	// 3. Gemini URL path carrier `/v1beta/models/gemini-4-neon-high@em-home:streamGenerateContent?alt=sse`.
	reqGem := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1beta/models/gemini-4-neon-high@em-home:streamGenerateContent?alt=sse", strings.NewReader(`{"contents":[]}`))
	recGem := httptest.NewRecorder()
	gw.ServeHTTP(recGem, reqGem)
	if recGem.Code != http.StatusOK || recGem.Header().Get("X-EmberMesh-Node") != "em-home" {
		t.Fatalf("case 3 gemini URL expected 200 via em-home, got %d node=%q", recGem.Code, recGem.Header().Get("X-EmberMesh-Node"))
	}
	mu.Lock()
	path3, query3, meta3 := gotPeerPath, gotPeerQuery, gotMeta
	mu.Unlock()
	if path3 != "/internal/v1/proxy/v1beta/models/gemini-4-neon-high:streamGenerateContent" || query3 != "alt=sse" {
		t.Fatalf("case 3 unexpected forwarded Gemini path/query: path=%q query=%q", path3, query3)
	}
	if meta3.Model != "gemini-4-neon-high" || meta3.PreferredProvider != "gemini" {
		t.Fatalf("case 3 unexpected Gemini RequestMeta: %+v", meta3)
	}

	// 4. Unapproved external peer via `model@em-unapproved` -> 403 compliance_confirm_required.
	reqUnapp := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/responses", strings.NewReader(`{"model":"gpt-5.3-codex@em-unapproved"}`))
	recUnapp := httptest.NewRecorder()
	gw.ServeHTTP(recUnapp, reqUnapp)
	if recUnapp.Code != http.StatusForbidden || !strings.Contains(recUnapp.Body.String(), "compliance_confirm_required") {
		t.Fatalf("case 4 expected 403 compliance_confirm_required, got %d body=%s", recUnapp.Code, recUnapp.Body.String())
	}

	// 5. Offline approved peer via `model@em-offline` -> strict 503 target_node_unavailable (never burns self).
	reqOff := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/responses", strings.NewReader(`{"model":"gpt-5.3-codex@em-offline"}`))
	recOff := httptest.NewRecorder()
	gw.ServeHTTP(recOff, reqOff)
	if recOff.Code != http.StatusServiceUnavailable || !strings.Contains(recOff.Body.String(), "target_node_unavailable") {
		t.Fatalf("case 5 expected 503 target_node_unavailable, got %d body=%s", recOff.Code, recOff.Body.String())
	}
}

func TestSplitVirtualModelSelectorUpstreamVersionGuard(t *testing.T) {
	tests := []struct {
		raw       string
		wantClean string
		wantSel   string
	}{
		// Upstream date/version suffixes must NOT be split as peer selectors.
		{"claude-3-5-sonnet@20240620", "claude-3-5-sonnet@20240620", ""},
		{"claude-3-5-sonnet-v2@20241022", "claude-3-5-sonnet-v2@20241022", ""},
		{"claude-sonnet-4@2025-05-14", "claude-sonnet-4@2025-05-14", ""},
		{"gemini-1.5-pro@001", "gemini-1.5-pro@001", ""},
		{"claude-3-5-sonnet@v1", "claude-3-5-sonnet@v1", ""},
		{"claude-3-5-sonnet@v1.0", "claude-3-5-sonnet@v1.0", ""},
		// Combined upstream version + trailing EmberMesh selector splits ONLY the EmberMesh selector.
		{"claude-3-5-sonnet@20240620@em-home", "claude-3-5-sonnet@20240620", "em-home"},
		// Normal EmberMesh peer selectors still split cleanly.
		{"gpt-5.3-codex@em-home", "gpt-5.3-codex", "em-home"},
		{"gpt-5.3-codex@smart-burn", "gpt-5.3-codex", "smart-burn"},
		{"gpt-5.3-codex@self", "gpt-5.3-codex", "self"},
		{"gpt-5.3-codex@v1-box", "gpt-5.3-codex", "v1-box"},
	}

	for _, tc := range tests {
		gotClean, gotSel := splitVirtualModelSelector(tc.raw)
		if gotClean != tc.wantClean || gotSel != tc.wantSel {
			t.Errorf("splitVirtualModelSelector(%q) = (%q, %q), want (%q, %q)",
				tc.raw, gotClean, gotSel, tc.wantClean, tc.wantSel)
		}
	}

	// End-to-end check: upstream date-versioned model passes through untouched to self without triggering compliance 403.
	var gotBody string
	selfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer selfSrv.Close()

	cfg := config.Default()
	cfg.RoutingMode = config.RoutingModeManual
	cfg.TargetNodeID = "self"
	gw := NewLocalServer(LocalGatewayDeps{
		GetConfig:      cfg.Clone,
		GetSelfStatus:  func() quota.NodeStatus { return quota.NodeStatus{NodeID: "self", Hostname: "em-local"} },
		GetPeers:       func() []quota.PeerNode { return nil },
		CPABaseURL:     func() string { return selfSrv.URL },
		CPAInternalKey: func() string { return "cpa" },
	})

	payload := `{"model":"claude-3-5-sonnet@20240620","messages":[]}`
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/v1/messages", strings.NewReader(payload))
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for upstream date-versioned model, got %d body=%s", rec.Code, rec.Body.String())
	}
	if gotBody != payload {
		t.Fatalf("upstream date-versioned model was corrupted: got %q want %q", gotBody, payload)
	}
}
