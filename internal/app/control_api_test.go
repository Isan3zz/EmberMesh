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
	svc := NewAppService(config.Default(), dir, nil, nil, nil, &RuntimeHooks{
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
	svc := NewAppService(cfg, dir, nil, nil, nil, nil)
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

	svc := NewAppService(cfg, dir, nil, nil, nil, nil)
	svc.peersOverride = func() []quota.PeerNode {
		return []quota.PeerNode{
			{NodeID: "node-legacy-id", Hostname: "em-legacy-host", TailscaleIP: "100.64.0.10", Online: true},
			{NodeID: "peer-new", Hostname: "em-partner-new", TailscaleIP: "100.64.0.11", Online: true, IsPartner: true},
		}
	}

	snap, err := svc.GetMeshSnapshot()
	if err != nil {
		t.Fatalf("GetMeshSnapshot failed: %v", err)
	}

	// Legacy hostname should have been migrated to canonical NodeID.
	loaded, err := config.Load(filepath.Join(dir, "config.json"))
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
	svc := NewAppService(config.Default(), dir, nil, nil, nil, nil)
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
