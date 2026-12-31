package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"embermesh/internal/config"
	"embermesh/internal/cpa"
	"embermesh/internal/gateway"
	"embermesh/internal/mesh"
	"embermesh/internal/quota"
)

func TestKernelLockMutexAndRuntimeInfoLifecycle(t *testing.T) {
	dir := t.TempDir()

	lockA := NewKernelLock(dir)
	ok, err := lockA.TryAcquire()
	if err != nil || !ok {
		t.Fatalf("first TryAcquire failed: ok=%v err=%v", ok, err)
	}
	defer func() { _ = lockA.Release() }()

	lockB := NewKernelLock(dir)
	ok2, err := lockB.TryAcquire()
	if err != nil || ok2 {
		t.Fatalf("second TryAcquire must fail while held: ok=%v err=%v", ok2, err)
	}

	// AppService.Start MUST fail with ErrKernelLocked BEFORE invoking InitRuntime.
	initCalled := false
	svc := NewAppService(config.Default(), dir, nil, nil, &RuntimeHooks{
		InitRuntime: func() (*mesh.Node, *cpa.EmbeddedEngine, error) {
			initCalled = true
			return nil, nil, nil
		},
	})
	if err := svc.Start(context.Background()); !errors.Is(err, ErrKernelLocked) {
		t.Fatalf("expected ErrKernelLocked, got %v", err)
	}
	if initCalled {
		t.Fatal("InitRuntime must NOT be called when kernel.lock cannot be acquired")
	}

	// Write, read, and PID-guarded cleanup of runtime.json.
	tok, err := GenerateControlToken()
	if err != nil || len(tok) != 64 {
		t.Fatalf("GenerateControlToken: len=%d err=%v", len(tok), err)
	}
	want := RuntimeInfo{
		PID:           42424,
		Role:          "node",
		Version:       AppVersion,
		GatewayAddr:   "127.0.0.1:17890",
		ControlToken:  tok,
		StartedAtUnix: time.Now().Unix(),
	}
	if err := WriteRuntimeInfo(dir, want); err != nil {
		t.Fatalf("WriteRuntimeInfo failed: %v", err)
	}
	got, err := ReadRuntimeInfo(dir)
	if err != nil {
		t.Fatalf("ReadRuntimeInfo failed: %v", err)
	}
	if *got != want {
		t.Fatalf("runtime info mismatch: got=%+v want=%+v", *got, want)
	}

	// Wrong PID must NOT delete runtime.json.
	if err := CleanupRuntimeInfo(dir, 99999); err != nil {
		t.Fatalf("CleanupRuntimeInfo wrong PID: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, RuntimeInfoFilename)); err != nil {
		t.Fatalf("runtime.json should still exist after wrong-PID cleanup: %v", err)
	}

	// Matching PID removes runtime.json cleanly.
	if err := CleanupRuntimeInfo(dir, 42424); err != nil {
		t.Fatalf("CleanupRuntimeInfo matching PID: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, RuntimeInfoFilename)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected runtime.json removed, stat err=%v", err)
	}
}

func TestControlPlaneAuthAndEndpoints(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	svc := NewAppService(cfg, dir, nil, nil, nil)
	svc.SetKernelRole("node")
	svc.peersOverride = func() []quota.PeerNode {
		return []quota.PeerNode{
			{NodeID: "peer-1", Hostname: "em-home", TailscaleIP: "100.64.0.10", Online: true},
		}
	}

	gw := svc.LocalGateway()
	token := svc.ControlToken()

	doReq := func(method, path string, body any, auth string, host string, origin string) *httptest.ResponseRecorder {
		var rBody *bytes.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			rBody = bytes.NewReader(raw)
		} else {
			rBody = bytes.NewReader(nil)
		}
		if host == "" {
			host = "127.0.0.1:17890"
		}
		req := httptest.NewRequest(method, "http://"+host+path, rBody)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		return rec
	}

	// 1. Auth & security rejections.
	if rec := doReq(http.MethodGet, "/_embermesh/control/ping", nil, "", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}
	if rec := doReq(http.MethodGet, "/_embermesh/control/ping", nil, "Bearer wrong", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong token, got %d", rec.Code)
	}
	if rec := doReq(http.MethodGet, "/_embermesh/control/ping", nil, "Bearer "+token, "evil.com:17890", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback host, got %d", rec.Code)
	}
	if rec := doReq(http.MethodGet, "/_embermesh/control/ping", nil, "Bearer "+token, "", "https://evil.com"); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin request, got %d", rec.Code)
	}

	auth := "Bearer " + token

	// 2. Ping & Config.
	if rec := doReq(http.MethodGet, "/_embermesh/control/ping", nil, auth, "", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"role":"node"`) {
		t.Fatalf("unexpected ping response: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/_embermesh/control/config", nil, auth, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("GET /config failed: %d %s", rec.Code, rec.Body.String())
	}

	// 3. Session routes PUT / GET / DELETE with strict session_token redaction.
	recPutSess := doReq(http.MethodPut, "/_embermesh/control/sessions/sess_1/route", gateway.SessionRoutePolicy{
		Scope:        gateway.SessionScopeFailover,
		TargetNodeID: "peer-1",
		Label:        "refactor-auth",
		SessionToken: "super-secret-session-token",
	}, auth, "", "")
	if recPutSess.Code != http.StatusOK {
		t.Fatalf("PUT session route failed: %d %s", recPutSess.Code, recPutSess.Body.String())
	}
	if strings.Contains(recPutSess.Body.String(), "super-secret-session-token") {
		t.Fatalf("PUT session response leaked session_token: %s", recPutSess.Body.String())
	}
	recListSess := doReq(http.MethodGet, "/_embermesh/control/sessions", nil, auth, "", "")
	if recListSess.Code != http.StatusOK || strings.Contains(recListSess.Body.String(), "super-secret-session-token") || !strings.Contains(recListSess.Body.String(), "sess_1") {
		t.Fatalf("GET sessions unexpected: %d %s", recListSess.Code, recListSess.Body.String())
	}
	if recDel := doReq(http.MethodDelete, "/_embermesh/control/sessions/sess_1/route", nil, auth, "", ""); recDel.Code != http.StatusOK {
		t.Fatalf("DELETE session failed: %d", recDel.Code)
	}

	// 4. Theme, Lending PATCH, Node Alias, Pairing Secret, Provider Routing, Approve & Block.
	if rec := doReq(http.MethodPut, "/_embermesh/control/theme", map[string]string{"theme_mode": "light"}, auth, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("PUT theme failed: %d %s", rec.Code, rec.Body.String())
	}
	if svc.GetConfig().ThemeMode != config.ThemeModeLight {
		t.Fatalf("theme not updated: %q", svc.GetConfig().ThemeMode)
	}

	mode := string(config.LendingModeSharedWithReserve)
	resPct := 25.0
	if rec := doReq(http.MethodPatch, "/_embermesh/control/lending", HostPolicyPatch{
		LendingMode:       &mode,
		ReservePrimaryPct: &resPct,
	}, auth, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("PATCH lending failed: %d %s", rec.Code, rec.Body.String())
	}
	if gotCfg := svc.GetConfig(); gotCfg.LendingMode != config.LendingModeSharedWithReserve || gotCfg.ReservePrimaryPct != 25 {
		t.Fatalf("lending patch mismatch: %+v", gotCfg)
	}

	if rec := doReq(http.MethodPut, "/_embermesh/control/nodes/peer-1/alias", map[string]string{"alias": "Home-PC"}, auth, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("PUT alias failed: %d %s", rec.Code, rec.Body.String())
	}
	snap, _ := svc.GetMeshSnapshot()
	if snap.NodeAliases["peer-1"] != "Home-PC" || len(snap.Peers) != 1 || snap.Peers[0].Alias != "Home-PC" {
		t.Fatalf("snapshot missing alias: %+v", snap)
	}

	// Provider routing requires compliance confirm first -> 403.
	if rec := doReq(http.MethodPut, "/_embermesh/control/provider-routing", map[string]any{
		"provider": "claude", "mode": "manual", "target_node_id": "peer-1", "confirm_external": false,
	}, auth, "", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 compliance_confirm_required, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPut, "/_embermesh/control/provider-routing", map[string]any{
		"provider": "claude", "mode": "manual", "target_node_id": "peer-1", "confirm_external": true,
	}, auth, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("PUT provider-routing with confirm failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodDelete, "/_embermesh/control/provider-routing/claude", nil, auth, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("DELETE provider-routing failed: %d %s", rec.Code, rec.Body.String())
	}
	if len(svc.GetConfig().ProviderRoutes) != 0 {
		t.Fatalf("expected provider route cleared, got %+v", svc.GetConfig().ProviderRoutes)
	}

	if rec := doReq(http.MethodPost, "/_embermesh/control/peers/peer-1/block", map[string]bool{"blocked": true}, auth, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("POST block failed: %d %s", rec.Code, rec.Body.String())
	}
	if blockedCfg := svc.GetConfig(); !blockedCfg.IsNodeBlocked("peer-1") {
		t.Fatal("expected peer-1 blocked")
	}

	if rec := doReq(http.MethodPost, "/_embermesh/control/kill-borrowed", nil, auth, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("POST kill-borrowed failed: %d", rec.Code)
	}
	if svc.GetConfig().LendingMode != config.LendingModeLocked {
		t.Fatalf("expected lending locked after kill-borrowed, got %q", svc.GetConfig().LendingMode)
	}
}

func TestLegacyComplianceMigrationAndPendingComplianceSnapshot(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.RoutingMode = config.RoutingModeSmartBurn
	// Legacy hostname-based approval entry; peer-new is unapproved.
	cfg.ApprovedExternalNodeIDs = []string{"em-legacy-host"}

	svc := NewAppService(cfg, dir, nil, nil, nil)
	svc.peersOverride = func() []quota.PeerNode {
		return []quota.PeerNode{
			{NodeID: "node-legacy-id", Hostname: "em-legacy-host", TailscaleIP: "100.64.0.10", Online: true},
			{NodeID: "peer-new", Hostname: "em-partner-new", TailscaleIP: "100.64.0.11", Online: true, IsPartner: true},
		}
	}

	// GetMeshSnapshot is strictly read-only: it MUST NOT write config.json to disk,
	// while still honoring legacy hostname approvals in the returned snapshot.
	snap, err := svc.GetMeshSnapshot()
	if err != nil {
		t.Fatalf("GetMeshSnapshot failed: %v", err)
	}
	cfgPath := filepath.Join(dir, "config.json")
	if _, err := os.Stat(cfgPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read-only GetMeshSnapshot must NOT write config.json to disk, stat err=%v", err)
	}
	if len(snap.PendingComplianceNodeIDs) != 1 || snap.PendingComplianceNodeIDs[0] != "peer-new" {
		t.Fatalf("unexpected PendingComplianceNodeIDs before refresh: %+v", snap.PendingComplianceNodeIDs)
	}

	// RefreshMesh triggers legacy hostname -> canonical NodeID migration and persists config.json.
	snap, err = svc.RefreshMesh()
	if err != nil {
		t.Fatalf("RefreshMesh failed: %v", err)
	}

	// Legacy hostname should have been migrated to canonical NodeID.
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("Load migrated config: %v", err)
	}
	if loaded.IsExternalNodeApproved("em-legacy-host") || !loaded.IsExternalNodeApproved("node-legacy-id") {
		t.Fatalf("expected legacy hostname migrated to node-legacy-id, got %+v", loaded.ApprovedExternalNodeIDs)
	}

	// PendingComplianceNodeIDs should expose only unapproved online peer-new.
	if len(snap.PendingComplianceNodeIDs) != 1 || snap.PendingComplianceNodeIDs[0] != "peer-new" {
		t.Fatalf("unexpected PendingComplianceNodeIDs: %+v", snap.PendingComplianceNodeIDs)
	}
	for _, p := range snap.Peers {
		if p.NodeID == "node-legacy-id" && !p.IsApproved {
			t.Fatal("expected migrated node-legacy-id IsApproved=true")
		}
		if p.NodeID == "peer-new" && p.IsApproved {
			t.Fatal("expected peer-new IsApproved=false")
		}
	}

	// Batch approve via AppService clears PendingComplianceNodeIDs.
	if err := svc.ApproveExternalNodes([]string{"em-partner-new"}); err != nil {
		t.Fatalf("ApproveExternalNodes failed: %v", err)
	}
	after, _ := svc.GetMeshSnapshot()
	if len(after.PendingComplianceNodeIDs) != 0 {
		t.Fatalf("expected empty PendingComplianceNodeIDs after batch approval, got %+v", after.PendingComplianceNodeIDs)
	}
	if finalCfg := svc.GetConfig(); !finalCfg.IsExternalNodeApproved("peer-new") {
		t.Fatalf("expected canonical NodeID peer-new approved, got %+v", finalCfg.ApprovedExternalNodeIDs)
	}
}

func TestControlPlaneSSESnapshotStream(t *testing.T) {
	dir := t.TempDir()
	svc := NewAppService(config.Default(), dir, nil, nil, nil)
	defer func() { svc.EventBus().Close() }()

	srv := httptest.NewServer(svc.LocalGateway())
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/_embermesh/control/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+svc.ControlToken())

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("SSE connect failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 SSE stream, got %d", resp.StatusCode)
	}

	reader := bufio.NewReader(resp.Body)
	readEvent := func() (string, string) {
		var evName, evData string
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatalf("read SSE line: %v", err)
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				if evName != "" || evData != "" {
					return evName, evData
				}
				continue
			}
			if after, ok := strings.CutPrefix(line, "event:"); ok {
				evName = strings.TrimSpace(after)
			} else if after, ok := strings.CutPrefix(line, "data:"); ok {
				evData = strings.TrimSpace(after)
			}
		}
	}

	ev1, data1 := readEvent()
	if ev1 != "snapshot" || !strings.Contains(data1, `"routing_mode":"manual"`) {
		t.Fatalf("unexpected initial SSE event: %q %s", ev1, data1)
	}

	// Trigger a config/alias change and verify live SSE snapshot update arrives.
	if err := svc.SetNodeAlias("self", "主力工作站"); err != nil {
		t.Fatalf("SetNodeAlias failed: %v", err)
	}
	ev2, data2 := readEvent()
	if ev2 != "snapshot" || !strings.Contains(data2, "主力工作站") {
		t.Fatalf("expected updated alias in SSE snapshot, got %q %s", ev2, data2)
	}

	// Verify /_embermesh/control/tailscale/logout enforces Bearer auth and routes cleanly.
	unauthReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/_embermesh/control/tailscale/logout", nil)
	unauthResp, err := client.Do(unauthReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token on tailscale logout, got %d", unauthResp.StatusCode)
	}

	authReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/_embermesh/control/tailscale/logout", nil)
	authReq.Header.Set("Authorization", "Bearer "+svc.ControlToken())
	authResp, err := client.Do(authReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = authResp.Body.Close()
	// svc has nil runtime mesh node in unit test -> returns 503 logout_error cleanly.
	if authResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when runtime mesh node is nil, got %d", authResp.StatusCode)
	}
}

func TestPublicStatusEndpointSanitizationAndStatuslineCompatibility(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.OwnerLabel = "Workstation"
	cfg.TailscaleAuthKey = "dummy-tailscale-auth-value"
	cfg.LocalGatewayAPIKey = "dummy-local-gateway-value"
	cfg.SetNodeAlias("self", "PrivateSelfAlias")
	cfg.SetNodeAlias("peer-1", "PrivatePartnerAlias")

	svc := NewAppService(cfg, dir, nil, nil, nil)
	defer func() { _ = svc.Shutdown() }()

	svc.peersOverride = func() []quota.PeerNode {
		return []quota.PeerNode{{
			NodeID:      "peer-1",
			Hostname:    "em-partner",
			TailscaleIP: "100.64.99.88",
			IsPartner:   true,
			Online:      true,
			Status: &quota.NodeStatus{
				NodeID:     "peer-1",
				Hostname:   "em-partner",
				OwnerLabel: "Alice",
				Providers: []quota.ProviderStatus{{
					Provider: "claude",
					Windows: []quota.QuotaWindow{{
						ID:           quota.WindowID5h,
						State:        quota.WindowStateActive,
						RemainingPct: 72.5,
						ResetAtUnix:  1800000000,
					}},
				}},
			},
		}}
	}

	// Simulate outbound record containing a private SessionID.
	done := svc.trackOutboundRequest(
		gateway.RouteCandidate{NodeID: "peer-1", Hostname: "em-partner", IsSelf: false, IsPartner: true, TargetProvider: "claude"},
		gateway.RequestMeta{SessionID: "sess-secret-uuid-999", Model: "claude-sonnet-4-5", Protocol: quota.ProtocolClaudeMessages},
		false,
	)
	done(http.StatusOK, "claude", 71.0)

	// 1. Verify unauthenticated GET /_embermesh/status returns sanitized PublicStatusSummary.
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:17890/_embermesh/status", nil)
	rec := httptest.NewRecorder()
	svc.LocalGateway().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /_embermesh/status failed: %d %s", rec.Code, rec.Body.String())
	}
	rawBody := rec.Body.String()

	// Sensitive fields MUST NOT be exposed on unauthenticated /_embermesh/status.
	for _, forbidden := range []string{
		"100.64.99.88",
		"tailscale_ip",
		"mesh_account",
		"mesh_auth_url",
		"sess-secret-uuid-999",
		"session_id",
		"active_streams",
		"node_aliases",
		"PrivateSelfAlias",
		"PrivatePartnerAlias",
		"dummy-tailscale-auth-value",
		"dummy-local-gateway-value",
	} {
		if strings.Contains(rawBody, forbidden) {
			t.Fatalf("unauthenticated /_embermesh/status leaked forbidden token %q: %s", forbidden, rawBody)
		}
	}

	// Fields required by integrations/claude-code/statusline.{ps1,sh} MUST be present and accurate.
	var summary PublicStatusSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &summary); err != nil {
		t.Fatalf("unmarshal PublicStatusSummary: %v", err)
	}
	if summary.RoutingMode != string(config.RoutingModeManual) || summary.UpdatedAtUnix == 0 {
		t.Fatalf("unexpected public status header fields: %+v", summary)
	}
	if summary.Outbound.SessionRemoteCount != 1 || summary.Outbound.SessionSelfCount != 0 {
		t.Fatalf("expected outbound session counts preserved for statusline, got %+v", summary.Outbound)
	}
	if summary.Outbound.NextRoute.Hostname == "" {
		t.Fatalf("expected outbound.next_route.hostname populated for statusline, got %+v", summary.Outbound.NextRoute)
	}
	if len(summary.Peers) != 1 || summary.Peers[0].Hostname != "em-partner" || len(summary.Peers[0].Providers) != 1 || summary.Peers[0].Providers[0].RemainingPct != 72.5 {
		t.Fatalf("expected sanitized peer name + remaining pct only, got %+v", summary.Peers)
	}

	// 2. Verify authenticated GET /_embermesh/control/config redacts secrets.
	reqCfg := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:17890/_embermesh/control/config", nil)
	reqCfg.Header.Set("Authorization", "Bearer "+svc.ControlToken())
	recCfg := httptest.NewRecorder()
	svc.LocalGateway().ServeHTTP(recCfg, reqCfg)
	if recCfg.Code != http.StatusOK {
		t.Fatalf("GET /_embermesh/control/config failed: %d %s", recCfg.Code, recCfg.Body.String())
	}
	cfgBody := recCfg.Body.String()
	if strings.Contains(cfgBody, "dummy-tailscale-auth-value") || strings.Contains(cfgBody, "dummy-local-gateway-value") {
		t.Fatalf("GET /_embermesh/control/config leaked secrets: %s", cfgBody)
	}

	// 3. Verify PUT /_embermesh/control/lending enforces strict validation bounds.
	badBody := bytes.NewBufferString(`{"lending_mode":"shared_with_reserve","reserve_primary_pct":99,"reserve_secondary_pct":10,"expiring_only_minutes":60,"max_concurrent_streams":2}`)
	reqBad := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:17890/_embermesh/control/lending", badBody)
	reqBad.Header.Set("Authorization", "Bearer "+svc.ControlToken())
	recBad := httptest.NewRecorder()
	svc.LocalGateway().ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for out-of-range PUT /lending, got %d %s", recBad.Code, recBad.Body.String())
	}

	// 4. Verify oversized control body is rejected cleanly with MaxBytesReader(w, ...).
	oversized := bytes.Repeat([]byte("a"), maxControlBodyBytes+64)
	reqBig := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:17890/_embermesh/control/theme", bytes.NewReader(oversized))
	reqBig.Header.Set("Authorization", "Bearer "+svc.ControlToken())
	recBig := httptest.NewRecorder()
	svc.LocalGateway().ServeHTTP(recBig, reqBig)
	if recBig.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for oversized JSON body, got %d %s", recBig.Code, recBig.Body.String())
	}
}

func TestControlEventBusConcurrentPublishAndTransactionalPreservation(t *testing.T) {
	t.Run("snapshot_flood_never_evicts_transactional_events", func(t *testing.T) {
		bus := NewControlEventBus()
		defer bus.Close()

		ch, unsub := bus.Subscribe()
		defer unsub()

		// Publish transactional events first, then flood far beyond channel capacity with snapshots.
		bus.Publish("outbound_start", quota.OutboundStartEvent{SessionID: "s1"})
		bus.Publish("outbound_done", quota.OutboundRecord{ID: "r1"})
		bus.Publish("failover", quota.FailoverEvent{Reason: "http_502"})
		for i := range 200 {
			bus.Publish("snapshot", &MeshSnapshot{UpdatedAtUnix: int64(i)})
		}

		// Now publish more transactional events into an already-full buffer of snapshots.
		bus.Publish("active_streams", []quota.ActiveStreamInfo{{StreamID: "st-1"}})
		bus.Publish("login_url", map[string]string{"url": "https://login.example"})

		var seen []string
		var maxSnapUnix int64
		for {
			select {
			case ev := <-ch:
				if ev.Event != "snapshot" {
					seen = append(seen, ev.Event)
				} else if snap, ok := ev.Payload.(*MeshSnapshot); ok && snap != nil && snap.UpdatedAtUnix > maxSnapUnix {
					maxSnapUnix = snap.UpdatedAtUnix
				}
			default:
				goto doneDrain
			}
		}
	doneDrain:
		want := []string{"outbound_start", "outbound_done", "failover", "active_streams", "login_url"}
		if strings.Join(seen, ",") != strings.Join(want, ",") {
			t.Fatalf("expected all transactional events preserved in FIFO order %v, got %v", want, seen)
		}
		if maxSnapUnix != 199 {
			t.Fatalf("expected latest snapshot (UpdatedAtUnix=199) retained under flood, got %d", maxSnapUnix)
		}
	})

	t.Run("snapshot_coalescing_retains_latest_and_respects_full_transactional_buffer", func(t *testing.T) {
		bus := NewControlEventBus()
		defer bus.Close()

		ch, unsub := bus.Subscribe()
		defer unsub()

		// Publish 80 snapshots to an unread 64-slot subscriber: stale snapshots must be
		// evicted so the latest snapshot (80) is retained at the tail.
		for i := int64(1); i <= 80; i++ {
			bus.Publish("snapshot", &MeshSnapshot{UpdatedAtUnix: i})
		}
		var gotUnix []int64
		for {
			select {
			case ev := <-ch:
				snap, ok := ev.Payload.(*MeshSnapshot)
				if !ok || snap == nil {
					t.Fatalf("expected *MeshSnapshot payload, got %T", ev.Payload)
				}
				gotUnix = append(gotUnix, snap.UpdatedAtUnix)
			default:
				goto drainedSnapshots
			}
		}
	drainedSnapshots:
		if len(gotUnix) != 64 || gotUnix[0] != 17 || gotUnix[len(gotUnix)-1] != 80 {
			t.Fatalf("expected 64 coalesced snapshots [17..80], got len=%d first=%d last=%d",
				len(gotUnix), gotUnix[0], gotUnix[len(gotUnix)-1])
		}

		// Fill all 64 slots with transactional events, then publish snapshots:
		// incoming snapshots MUST be dropped without evicting any transactional event.
		for i := range 64 {
			bus.Publish("outbound_done", quota.OutboundRecord{ID: strings.Repeat("x", 1), DurationMs: int64(i)})
		}
		for i := int64(1); i <= 10; i++ {
			bus.Publish("snapshot", &MeshSnapshot{UpdatedAtUnix: i})
		}
		var txCount int
		for {
			select {
			case ev := <-ch:
				if ev.Event != "outbound_done" {
					t.Fatalf("unexpected non-transactional event %q evicted transactional buffer", ev.Event)
				}
				txCount++
			default:
				goto drainedTx
			}
		}
	drainedTx:
		if txCount != 64 {
			t.Fatalf("expected all 64 transactional events preserved, got %d", txCount)
		}
	})

	t.Run("concurrent_publishers_and_multi_subscriber_snapshot_isolation", func(t *testing.T) {
		bus := NewControlEventBus()
		defer bus.Close()

		ch1, unsub1 := bus.Subscribe()
		defer unsub1()
		ch2, unsub2 := bus.Subscribe()
		defer unsub2()

		// Verify two subscribers receive distinct *MeshSnapshot pointers.
		orig := &MeshSnapshot{NodeAliases: map[string]string{"self": "A"}}
		bus.Publish("snapshot", orig)
		ev1 := <-ch1
		ev2 := <-ch2
		s1, ok1 := ev1.Payload.(*MeshSnapshot)
		s2, ok2 := ev2.Payload.(*MeshSnapshot)
		if !ok1 || !ok2 || s1 == orig || s2 == orig || s1 == s2 {
			t.Fatalf("expected distinct snapshot clones per subscriber")
		}

		// Hammer concurrent Publish calls across goroutines while one subscriber drains and one stalls.
		stopReader := make(chan struct{})
		readerDone := make(chan struct{})
		go func() {
			defer close(readerDone)
			for {
				select {
				case <-stopReader:
					return
				case _, ok := <-ch1:
					if !ok {
						return
					}
				}
			}
		}()

		var wg sync.WaitGroup
		for g := range 8 {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := range 150 {
					if i%10 == 0 {
						bus.Publish("outbound_done", quota.OutboundRecord{ID: "req"})
					} else {
						bus.Publish("snapshot", &MeshSnapshot{UpdatedAtUnix: int64(id*1000 + i)})
					}
				}
			}(g)
		}
		wg.Wait()
		close(stopReader)
		<-readerDone
	})
}
