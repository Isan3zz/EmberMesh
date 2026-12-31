package mesh

import (
	"context"
	"errors"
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
	t0 := time.Unix(2000, 0)
	tAfterPoll := t0.Add(2 * time.Second)
	tBeforePoll := t0.Add(-5 * time.Second)

	existing := quota.PeerNode{
		NodeID:       "peer-1",
		LastSyncUnix: tAfterPoll.Unix(),
		Status: &quota.NodeStatus{
			NodeID: "peer-1",
			Providers: []quota.ProviderStatus{{
				Provider:        "codex",
				TelemetrySource: "piggyback_header",
				UpdatedAtUnix:   tAfterPoll.Unix(),
				Windows: []quota.QuotaWindow{{
					ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 35, ResetAtUnix: 5000,
				}},
			}},
		},
	}
	// Remote peer clock is 1 hour AHEAD of local (clock skew +3600s):
	// piggyback observed locally AFTER pollStartedAt MUST still win!
	skewAheadFetched := quota.PeerNode{
		NodeID:       "peer-1",
		LastSyncUnix: t0.Unix(),
		Status: &quota.NodeStatus{
			NodeID: "peer-1",
			Providers: []quota.ProviderStatus{{
				Provider:        "codex",
				TelemetrySource: "active_poll",
				UpdatedAtUnix:   t0.Unix() + 3600,
				Windows: []quota.QuotaWindow{{
					ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 80, ResetAtUnix: 4900,
				}},
			}},
		},
	}

	obsAfter := map[string]time.Time{
		piggybackObservedKey("peer-1", "codex", ""): tAfterPoll,
	}
	merged, changed := mergeFreshPiggyback(existing, skewAheadFetched, obsAfter, t0)
	if !changed {
		t.Fatal("expected fresher local piggyback telemetry to be preserved despite remote +1h clock skew")
	}
	w5, _ := quota.FindShortWindow(&merged.Status.Providers[0])
	if w5.RemainingPct != 35 || merged.Status.Providers[0].TelemetrySource != "piggyback_header" || merged.LastSyncUnix != tAfterPoll.Unix() {
		t.Fatalf("unexpected merged piggyback state: %+v", merged.Status.Providers[0])
	}

	// Remote peer clock is 1 hour BEHIND local (clock skew -3600s):
	// when the /status poll started AFTER the piggyback was observed, the newer poll MUST NOT be overwritten!
	skewBehindFetched := skewAheadFetched.Clone()
	skewBehindFetched.Status.Providers[0].UpdatedAtUnix = t0.Unix() - 3600
	obsBefore := map[string]time.Time{
		piggybackObservedKey("peer-1", "codex", ""): tBeforePoll,
	}
	if _, changed2 := mergeFreshPiggyback(existing, skewBehindFetched, obsBefore, t0); changed2 {
		t.Fatal("expected newer status poll not to be reverted by older piggyback despite remote -1h clock skew")
	}
}

func TestGuardSelfUserIDZeroAndLazyResolver(t *testing.T) {
	var gotID CallerIdentity
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, _ := CallerIdentityFromContext(r.Context())
		gotID = id
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "http://100.64.0.1:80/internal/v1/status", nil)

	// 1. Before syncSelfIdentity completes (selfUserID == 0, no resolver): fail closed as IsPartner=true,
	//    even if WhoIs reports UserProfile.ID == 0.
	zeroWho := &apitype.WhoIsResponse{
		Node:        &tailcfg.Node{StableID: "node-zero", ComputedName: "em-zero"},
		UserProfile: &tailcfg.UserProfile{ID: 0, LoginName: "zero@example.com"},
	}
	guardNoSync := NewGuard(fakeWhoIs{resp: zeroWho}, 0, nil)
	rec1 := httptest.NewRecorder()
	guardNoSync.AuthMiddleware(okHandler).ServeHTTP(rec1, req)
	if rec1.Code != http.StatusOK || !gotID.IsPartner {
		t.Fatalf("expected selfUserID==0 to fail closed as IsPartner=true, got code=%d id=%+v", rec1.Code, gotID)
	}

	// 2. With lazy resolver wired: first request resolves selfUserID=42 and classifies own device as IsPartner=false.
	personalWho := &apitype.WhoIsResponse{
		Node:        &tailcfg.Node{StableID: "node-own", ComputedName: "em-own"},
		UserProfile: &tailcfg.UserProfile{ID: 42, LoginName: "me@example.com"},
	}
	resolveCalls := 0
	guardLazy := NewGuard(fakeWhoIs{resp: personalWho}, 0, nil)
	guardLazy.SetSelfUserResolver(func(context.Context) tailcfg.UserID {
		resolveCalls++
		return 42
	})
	rec2 := httptest.NewRecorder()
	guardLazy.AuthMiddleware(okHandler).ServeHTTP(rec2, req)
	if rec2.Code != http.StatusOK || gotID.IsPartner || resolveCalls != 1 {
		t.Fatalf("expected lazy selfUserID sync to classify own device as IsPartner=false (calls=%d), got code=%d id=%+v",
			resolveCalls, rec2.Code, gotID)
	}

	// Second request uses cached selfUserID without calling resolver again.
	rec3 := httptest.NewRecorder()
	guardLazy.AuthMiddleware(okHandler).ServeHTTP(rec3, req)
	if rec3.Code != http.StatusOK || gotID.IsPartner || resolveCalls != 1 {
		t.Fatalf("expected cached selfUserID on subsequent request (calls=%d), got code=%d id=%+v",
			resolveCalls, rec3.Code, gotID)
	}
}

func TestRefreshPeersConcurrentUpdateAuthConfigPreservesBlock(t *testing.T) {
	node := &Node{
		Hostname:          "em-self",
		blockedIDs:        make(map[string]struct{}),
		peers:             make(map[string]quota.PeerNode),
		piggybackObserved: make(map[string]time.Time),
		peerLastPollStart: make(map[string]time.Time),
	}

	// Simulate RefreshPeers having already built discovered while peer-1 and peer-2 were unblocked.
	discovered := map[string]quota.PeerNode{
		"peer-1": {NodeID: "peer-1", Hostname: "em-peer-1", Online: true, IsBlocked: false},
		"peer-2": {NodeID: "peer-2", Hostname: "em-peer-2", Online: true, IsBlocked: false},
		"peer-3": {NodeID: "peer-3", Hostname: "em-peer-3", Online: true, IsBlocked: true}, // stale blocked
	}

	// Concurrently user blocks peer-1 by NodeID, blocks peer-2 by Hostname, and unblocks peer-3.
	node.UpdateAuthConfig([]string{"peer-1", "em-peer-2"})

	// RefreshPeers now commits its stale discovered snapshot.
	node.commitDiscoveredPeers(discovered, nil, time.Now())

	byID := make(map[string]quota.PeerNode)
	for _, p := range node.Peers() {
		byID[p.NodeID] = p
	}
	if !byID["peer-1"].IsBlocked {
		t.Fatal("stale RefreshPeers snapshot overwrote live NodeID block for peer-1")
	}
	if !byID["peer-2"].IsBlocked {
		t.Fatal("stale RefreshPeers snapshot overwrote live Hostname block for peer-2")
	}
	if byID["peer-3"].IsBlocked {
		t.Fatal("stale RefreshPeers snapshot re-blocked unblocked peer-3")
	}
}

func TestApplyPiggybackPoolTelemetryAndMultiPoolMerge(t *testing.T) {
	makeAgyPeer := func(gemRem, cgRem float64, updatedAt int64) quota.PeerNode {
		return quota.PeerNode{
			NodeID:   "peer-agy",
			Hostname: "em-agy",
			Online:   true,
			Status: &quota.NodeStatus{
				NodeID: "peer-agy",
				Providers: []quota.ProviderStatus{{
					Provider:        "gemini",
					TelemetrySource: "active_poll",
					UpdatedAtUnix:   updatedAt,
					Windows:         []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: gemRem, ResetAtUnix: 1800000000}},
					Pools: []quota.QuotaPool{
						{
							ID:      "gemini",
							Label:   "Gemini",
							Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: gemRem, ResetAtUnix: 1800000000}},
						},
						{
							ID:      "claude_gpt",
							Label:   "Claude 与 GPT",
							Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: cgRem, ResetAtUnix: 1800001000}},
						},
					},
				}},
			},
		}
	}

	node := &Node{
		Hostname:          "em-self",
		blockedIDs:        make(map[string]struct{}),
		peers:             map[string]quota.PeerNode{"peer-agy": makeAgyPeer(80, 70, 1000)},
		piggybackObserved: make(map[string]time.Time),
		peerLastPollStart: make(map[string]time.Time),
	}

	// 1. Piggyback for claude_gpt updates ONLY claude_gpt pool, leaving gemini pool and top-level Windows untouched.
	pollStartedBeforeCG := time.Now().Add(-10 * time.Millisecond)
	node.ApplyPiggybackPoolTelemetry("peer-agy", "gemini", "claude_gpt", 45.5, 1800005000)

	p := node.Peers()[0]
	prov := p.Status.Providers[0]
	if prov.Windows[0].RemainingPct != 80 {
		t.Fatalf("claude_gpt piggyback must not overwrite top-level gemini window, got %.1f", prov.Windows[0].RemainingPct)
	}
	if prov.Pools[0].Windows[0].RemainingPct != 80 {
		t.Fatalf("claude_gpt piggyback must not overwrite gemini pool, got %.1f", prov.Pools[0].Windows[0].RemainingPct)
	}
	if prov.Pools[1].Windows[0].RemainingPct != 45.5 || prov.Pools[1].Windows[0].ResetAtUnix != 1800005000 {
		t.Fatalf("expected claude_gpt pool updated to 45.5%%, got %+v", prov.Pools[1].Windows[0])
	}

	// 2. Concurrent /status poll that started BEFORE the claude_gpt piggyback (with remote clock +2h ahead!)
	//    returns updated gemini (76%) and stale claude_gpt (70%): merge must preserve claude_gpt=45.5% and accept gemini=76%!
	fetchedStaleCG := makeAgyPeer(76, 70, time.Now().Unix()+7200)
	node.commitDiscoveredPeers(
		map[string]quota.PeerNode{"peer-agy": fetchedStaleCG},
		map[string]time.Time{"peer-agy": pollStartedBeforeCG},
		pollStartedBeforeCG,
	)

	p2 := node.Peers()[0].Status.Providers[0]
	if p2.Windows[0].RemainingPct != 76 || p2.Pools[0].Windows[0].RemainingPct != 76 {
		t.Fatalf("expected fresh gemini poll (76%%) accepted, got top=%.1f pool=%.1f",
			p2.Windows[0].RemainingPct, p2.Pools[0].Windows[0].RemainingPct)
	}
	if p2.Pools[1].Windows[0].RemainingPct != 45.5 {
		t.Fatalf("expected fresher claude_gpt piggyback (45.5%%) preserved despite +2h remote clock skew, got %.1f",
			p2.Pools[1].Windows[0].RemainingPct)
	}

	// 3. Piggyback for default "gemini" pool updates BOTH gemini pool and top-level Windows, leaving claude_gpt untouched.
	node.ApplyPiggybackPoolTelemetry("peer-agy", "gemini", "gemini", 32.0, 1800006000)
	p3 := node.Peers()[0].Status.Providers[0]
	if p3.Windows[0].RemainingPct != 32.0 || p3.Pools[0].Windows[0].RemainingPct != 32.0 {
		t.Fatalf("expected gemini pool + top-level Windows updated to 32.0%%, got top=%.1f pool=%.1f",
			p3.Windows[0].RemainingPct, p3.Pools[0].Windows[0].RemainingPct)
	}
	if p3.Pools[1].Windows[0].RemainingPct != 45.5 {
		t.Fatalf("expected claude_gpt pool untouched at 45.5%%, got %.1f", p3.Pools[1].Windows[0].RemainingPct)
	}

	// 4. Subsequent /status poll started AFTER both piggybacks (even with remote clock -2h behind!)
	//    must supersede both piggybacks and prune piggybackObserved.
	pollStartedAfter := time.Now().Add(10 * time.Millisecond)
	fetchedFresh := makeAgyPeer(95, 92, time.Now().Unix()-7200)
	node.commitDiscoveredPeers(
		map[string]quota.PeerNode{"peer-agy": fetchedFresh},
		map[string]time.Time{"peer-agy": pollStartedAfter},
		pollStartedAfter,
	)
	p4 := node.Peers()[0].Status.Providers[0]
	if p4.Pools[0].Windows[0].RemainingPct != 95 || p4.Pools[1].Windows[0].RemainingPct != 92 {
		t.Fatalf("expected newer poll to supersede older piggybacks despite -2h clock skew, got gem=%.1f cg=%.1f",
			p4.Pools[0].Windows[0].RemainingPct, p4.Pools[1].Windows[0].RemainingPct)
	}
	node.mu.RLock()
	obsLeft := len(node.piggybackObserved)
	node.mu.RUnlock()
	if obsLeft != 0 {
		t.Fatalf("expected superseded piggybackObserved entries pruned, got %d remaining", obsLeft)
	}
}
