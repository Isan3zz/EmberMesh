package mesh

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"testing"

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

func TestResolveUserAccountLabel(t *testing.T) {
	users := map[tailcfg.UserID]tailcfg.UserProfile{
		10: {ID: 10, LoginName: "hyc@outlook.com", DisplayName: "HYC"},
		11: {ID: 11, DisplayName: "Only Display"},
	}
	if got := resolveUserAccountLabel(users, 10); got != "hyc@outlook.com" {
		t.Fatalf("expected LoginName, got %q", got)
	}
	if got := resolveUserAccountLabel(users, 11); got != "Only Display" {
		t.Fatalf("expected DisplayName fallback, got %q", got)
	}
	if got := resolveUserAccountLabel(users, 0); got != "" {
		t.Fatalf("expected empty for zero uid, got %q", got)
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

type fakeWhoIs struct {
	resp *apitype.WhoIsResponse
	err  error
}

func (f fakeWhoIs) WhoIs(_ context.Context, _ string) (*apitype.WhoIsResponse, error) {
	return f.resp, f.err
}

func TestGuardAuthMiddleware(t *testing.T) {
	var gotID CallerIdentity
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := CallerIdentityFromContext(r.Context())
		if !ok || id.NodeID == "" {
			t.Error("expected CallerIdentity in context")
		}
		gotID = id
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "http://100.64.0.1:80/internal/v1/status", nil)

	// 1. Same personal account (non-tagged): admitted with IsPartner=false without any pairing secret.
	personalWho := &apitype.WhoIsResponse{
		Node:        &tailcfg.Node{StableID: "node-work", ComputedName: "em-work"},
		UserProfile: &tailcfg.UserProfile{ID: 42, LoginName: "me@example.com"},
	}
	guard := NewGuard(fakeWhoIs{resp: personalWho}, 42, nil)
	rec := httptest.NewRecorder()
	guard.AuthMiddleware(okHandler).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || gotID.IsPartner || gotID.NodeID != "node-work" || gotID.NodeName != "em-work" {
		t.Fatalf("expected personal device 200 IsPartner=false, got code=%d id=%+v", rec.Code, gotID)
	}

	// 2. Shared-in partner device via Tailscale Node Sharing: admitted with IsPartner=true without any secret.
	partnerWho := &apitype.WhoIsResponse{
		Node:        &tailcfg.Node{StableID: "node-alex", ComputedName: "em-alex"},
		UserProfile: &tailcfg.UserProfile{ID: 99, LoginName: "alex@example.com"},
	}
	guardPartner := NewGuard(fakeWhoIs{resp: partnerWho}, 42, nil)
	rec2 := httptest.NewRecorder()
	guardPartner.AuthMiddleware(okHandler).ServeHTTP(rec2, req)
	if rec2.Code != http.StatusOK || !gotID.IsPartner || gotID.NodeID != "node-alex" || gotID.LoginName != "alex@example.com" {
		t.Fatalf("expected shared partner 200 IsPartner=true, got code=%d id=%+v", rec2.Code, gotID)
	}

	// 3. Unknown / unauthenticated WhoIs error -> 403 Forbidden.
	guardErr := NewGuard(fakeWhoIs{err: errors.New("unknown peer")}, 42, nil)
	rec3 := httptest.NewRecorder()
	guardErr.AuthMiddleware(okHandler).ServeHTTP(rec3, req)
	if rec3.Code != http.StatusForbidden {
		t.Fatalf("expected unauthenticated WhoIs error 403, got %d", rec3.Code)
	}

	// 4. Blocked partner device -> 403 with X-EM-Reject-Reason: caller_blocked.
	guardPartner.UpdatePolicy([]string{"node-alex"})
	rec4 := httptest.NewRecorder()
	guardPartner.AuthMiddleware(okHandler).ServeHTTP(rec4, req)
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
