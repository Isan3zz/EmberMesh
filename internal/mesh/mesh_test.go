package mesh

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"testing"
	"time"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"

	"embermesh/internal/quota"
)

func TestSanitizeHostname(t *testing.T) {
	if got := sanitizeHostname("Work_MacBook.Pro "); got != "work-macbook-pro" {
		t.Fatalf("unexpected sanitized hostname: %q", got)
	}
	if got := sanitizeHostname("!!!"); got != "node" {
		t.Fatalf("expected fallback node, got %q", got)
	}
}

func TestProxyIsolationUpdate(t *testing.T) {
	if err := InitMeshProxyIsolation(""); err != nil {
		t.Fatalf("InitMeshProxyIsolation failed: %v", err)
	}
	if err := UpdateEnterpriseMeshProxy("http://127.0.0.1:8080"); err != nil {
		t.Fatalf("UpdateEnterpriseMeshProxy set failed: %v", err)
	}
	if enterpriseMeshProxy.Load() == nil || enterpriseMeshProxy.Load().String() != "http://127.0.0.1:8080" {
		t.Fatalf("expected enterprise proxy stored, got %v", enterpriseMeshProxy.Load())
	}
	if err := UpdateEnterpriseMeshProxy(""); err != nil {
		t.Fatalf("UpdateEnterpriseMeshProxy clear failed: %v", err)
	}
	if enterpriseMeshProxy.Load() != nil {
		t.Fatalf("expected nil proxy after clear, got %v", enterpriseMeshProxy.Load())
	}
}

func TestHMACSignAndVerify(t *testing.T) {
	now := time.Unix(1766564500, 0)
	req := httptest.NewRequest(http.MethodPost, "http://100.64.0.2:80/internal/v1/proxy/v1/responses", nil)
	SignRequest(req, "pair-secret-1", "em-work-mac", now)

	if err := VerifyRequest(req, "pair-secret-1", now.Add(30*time.Second)); err != nil {
		t.Fatalf("expected valid HMAC within ±60s, got %v", err)
	}
	if err := VerifyRequest(req, "wrong-secret", now); err == nil {
		t.Fatal("expected error with wrong secret")
	}
	if err := VerifyRequest(req, "pair-secret-1", now.Add(90*time.Second)); err == nil {
		t.Fatal("expected replay window skew error")
	}
	// Tampered path must fail.
	reqTampered := req.Clone(context.Background())
	reqTampered.URL.Path = "/internal/v1/proxy/v1/messages"
	if err := VerifyRequest(reqTampered, "pair-secret-1", now); err == nil {
		t.Fatal("expected tampered path to fail verification")
	}
}

type fakeWhoIs struct {
	resp *apitype.WhoIsResponse
	err  error
}

func (f fakeWhoIs) WhoIs(_ context.Context, _ string) (*apitype.WhoIsResponse, error) {
	return f.resp, f.err
}

func TestGuardAuthMiddleware(t *testing.T) {
	now := time.Unix(1766564500, 0)
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := CallerIdentityFromContext(r.Context())
		if !ok || id.NodeID == "" {
			t.Error("expected CallerIdentity in context")
		}
		w.WriteHeader(http.StatusOK)
	})

	// 1. Same personal account (non-tagged): allowed without HMAC.
	personalWho := &apitype.WhoIsResponse{
		Node:        &tailcfg.Node{StableID: "node-work", ComputedName: "em-work"},
		UserProfile: &tailcfg.UserProfile{ID: 42, LoginName: "me@example.com"},
	}
	guard := NewGuard(fakeWhoIs{resp: personalWho}, 42, "pair-sec", nil)
	guard.nowFn = func() time.Time { return now }

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://100.64.0.1:80/internal/v1/status", nil)
	guard.AuthMiddleware(okHandler).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected personal device 200, got %d", rec.Code)
	}

	// 2. Partner device without HMAC -> 401.
	partnerWho := &apitype.WhoIsResponse{
		Node:        &tailcfg.Node{StableID: "node-alex", ComputedName: "em-alex"},
		UserProfile: &tailcfg.UserProfile{ID: 99, LoginName: "alex@example.com"},
	}
	guardPartner := NewGuard(fakeWhoIs{resp: partnerWho}, 42, "pair-sec", nil)
	guardPartner.nowFn = func() time.Time { return now }

	rec2 := httptest.NewRecorder()
	guardPartner.AuthMiddleware(okHandler).ServeHTTP(rec2, req)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("expected unsigned partner 401, got %d", rec2.Code)
	}

	// 3. Partner device with valid HMAC -> 200.
	signedReq := httptest.NewRequest(http.MethodGet, "http://100.64.0.1:80/internal/v1/status", nil)
	SignRequest(signedReq, "pair-sec", "em-alex", now)
	rec3 := httptest.NewRecorder()
	guardPartner.AuthMiddleware(okHandler).ServeHTTP(rec3, signedReq)
	if rec3.Code != http.StatusOK {
		t.Fatalf("expected signed partner 200, got %d", rec3.Code)
	}

	// 4. Blocked partner device -> 403 with X-EM-Reject-Reason: caller_blocked.
	guardPartner.UpdatePolicy("pair-sec", []string{"node-alex"})
	rec4 := httptest.NewRecorder()
	guardPartner.AuthMiddleware(okHandler).ServeHTTP(rec4, signedReq)
	if rec4.Code != http.StatusForbidden || rec4.Header().Get(HeaderRejectReason) != quota.RejectCallerBlocked {
		t.Fatalf("expected blocked partner 403 + caller_blocked, got code=%d reason=%q", rec4.Code, rec4.Header().Get(HeaderRejectReason))
	}
}

func TestNodePeersCloneAndPiggybackConcurrency(t *testing.T) {
	node := &Node{
		Hostname:   "em-self",
		blockedIDs: make(map[string]struct{}),
		peers: map[string]quota.PeerNode{
			"peer-1": {
				NodeID:   "peer-1",
				Hostname: "em-peer-1",
				Online:   true,
				Status: &quota.NodeStatus{
					NodeID: "peer-1",
					Providers: []quota.ProviderStatus{{
						Provider:           "codex",
						AvailableForCaller: true,
						SupportedProtocols: []string{quota.ProtocolResponses},
						Windows: []quota.QuotaWindow{{
							ID:           quota.WindowID5h,
							State:        quota.WindowStateActive,
							RemainingPct: 90,
							ResetAtUnix:  1800000000,
						}},
					}},
				},
			},
		},
	}

	// Verify snapshot isolation: mutating returned Peers() slice or piggyback updates must not alias.
	before := node.Peers()
	if len(before) != 1 || before[0].Status == nil {
		t.Fatalf("expected 1 peer with status, got %+v", before)
	}
	node.ApplyPiggybackTelemetry("peer-1", "codex", 42.5, 1800001234)
	if before[0].Status.Providers[0].Windows[0].RemainingPct != 90 {
		t.Fatalf("ApplyPiggybackTelemetry mutated previously returned snapshot: got %.1f", before[0].Status.Providers[0].Windows[0].RemainingPct)
	}

	var wg sync.WaitGroup
	for r := 0; r < 6; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				peers := node.Peers()
				for _, p := range peers {
					if p.Status != nil && len(p.Status.Providers) > 0 && len(p.Status.Providers[0].Windows) > 0 {
						_ = p.Status.Providers[0].Windows[0].RemainingPct
						p.Status.Providers[0].Windows[0].RemainingPct = -1 // mutate caller copy
					}
				}
			}
		}()
	}
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				node.ApplyPiggybackTelemetry("peer-1", "codex", float64((i+worker)%100), int64(1800000000+i))
			}
		}(w)
	}
	wg.Wait()

	after := node.Peers()
	if after[0].Status.Providers[0].Windows[0].RemainingPct < 0 {
		t.Fatalf("caller mutation leaked into node state: %.1f", after[0].Status.Providers[0].Windows[0].RemainingPct)
	}
}

func TestSelectPreferredIPAndIPv6BaseURL(t *testing.T) {
	v6 := netip.MustParseAddr("fd7a:115c:a1e0::1")
	v4 := netip.MustParseAddr("100.64.0.9")

	got, ok := selectPreferredIP([]netip.Addr{v6, v4})
	if !ok || got != v4 {
		t.Fatalf("expected IPv4 preferred over IPv6, got %v (ok=%v)", got, ok)
	}
	gotOnlyV6, ok := selectPreferredIP([]netip.Addr{v6})
	if !ok || gotOnlyV6 != v6 {
		t.Fatalf("expected IPv6 fallback when no IPv4 present, got %v (ok=%v)", gotOnlyV6, ok)
	}
	if u := peerHTTPBaseURL(v6.String()); u != "http://[fd7a:115c:a1e0::1]:80" {
		t.Fatalf("expected bracketed IPv6 URL, got %q", u)
	}
	if u := peerHTTPBaseURL(v4.String()); u != "http://100.64.0.9:80" {
		t.Fatalf("expected IPv4 URL, got %q", u)
	}
}

func TestMergeFreshPiggybackPreservesNewerTelemetry(t *testing.T) {
	existing := quota.PeerNode{
		NodeID:       "peer-1",
		LastSyncUnix: 2000,
		Status: &quota.NodeStatus{
			NodeID: "peer-1",
			Providers: []quota.ProviderStatus{{
				Provider:        "codex",
				TelemetrySource: "piggyback_header",
				UpdatedAtUnix:   2000,
				Windows: []quota.QuotaWindow{{
					ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 35, ResetAtUnix: 5000,
				}},
			}},
		},
	}
	staleFetched := quota.PeerNode{
		NodeID:       "peer-1",
		LastSyncUnix: 1990,
		Status: &quota.NodeStatus{
			NodeID: "peer-1",
			Providers: []quota.ProviderStatus{{
				Provider:        "codex",
				TelemetrySource: "active_poll",
				UpdatedAtUnix:   1950,
				Windows: []quota.QuotaWindow{{
					ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 80, ResetAtUnix: 4900,
				}},
			}},
		},
	}

	merged, changed := mergeFreshPiggyback(existing, staleFetched)
	if !changed {
		t.Fatal("expected fresher piggyback telemetry to be preserved")
	}
	w5, _ := quota.FindShortWindow(&merged.Status.Providers[0])
	if w5.RemainingPct != 35 || merged.Status.Providers[0].TelemetrySource != "piggyback_header" || merged.LastSyncUnix != 2000 {
		t.Fatalf("unexpected merged piggyback state: %+v", merged.Status.Providers[0])
	}

	// Newer status poll must NOT be overwritten by older piggyback data.
	newerFetched := staleFetched.Clone()
	newerFetched.Status.Providers[0].UpdatedAtUnix = 2100
	if _, changed2 := mergeFreshPiggyback(existing, newerFetched); changed2 {
		t.Fatal("expected newer status poll not to be reverted by older piggyback")
	}
}
