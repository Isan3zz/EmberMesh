package bridge

import (
	"context"
	"errors"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/gateway"
)

func TestRemoteAttachBridgeLifecycleAndSSE(t *testing.T) {
	dir := t.TempDir()
	hostSvc := emapp.NewAppService(config.Default(), dir, nil, nil, nil, nil)
	hostSvc.SetKernelRole("node")
	defer func() { _ = hostSvc.Shutdown() }()

	srv := httptest.NewServer(hostSvc.LocalGateway())
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	if err := emapp.WriteRuntimeInfo(dir, emapp.RuntimeInfo{
		PID:           12345,
		Role:          "node",
		Version:       emapp.AppVersion,
		GatewayAddr:   addr,
		ControlToken:  hostSvc.ControlToken(),
		StartedAtUnix: time.Now().Unix(),
	}); err != nil {
		t.Fatalf("WriteRuntimeInfo: %v", err)
	}

	mgr, err := Open(context.Background(), OpenOptions{
		DataDir:       dir,
		AutoSpawnNode: false,
	})
	if err != nil {
		t.Fatalf("bridge.Open failed: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	if mgr.Mode() != ModeAttached {
		t.Fatalf("expected ModeAttached, got %q", mgr.Mode())
	}
	if mgr.GatewayBaseURL() != srv.URL {
		t.Fatalf("unexpected GatewayBaseURL: %q", mgr.GatewayBaseURL())
	}

	snapCh := make(chan *emapp.MeshSnapshot, 8)
	unsub := mgr.Subscribe(EventCallbacks{
		OnSnapshot: func(snap *emapp.MeshSnapshot) {
			select {
			case snapCh <- snap:
			default:
			}
		},
	})
	defer unsub()

	// Round-trip control plane mutations through Attached RemoteBridge.
	if err := mgr.SetNodeAlias("self", "Studio-Attached-Test"); err != nil {
		t.Fatalf("SetNodeAlias via RemoteBridge: %v", err)
	}
	if _, err := mgr.SetSessionRoute(gateway.SessionRoutePolicy{
		SessionID:    "sess_remote_1",
		Scope:        gateway.SessionScopeSmartBurn,
		SessionToken: "secret-tok",
	}); err != nil {
		t.Fatalf("SetSessionRoute via RemoteBridge: %v", err)
	}
	listed, err := mgr.ListSessionRoutes()
	if err != nil || len(listed) != 1 || listed[0].SessionID != "sess_remote_1" || listed[0].SessionToken != "" {
		t.Fatalf("unexpected ListSessionRoutes: err=%v listed=%+v", err, listed)
	}
	if err := mgr.DeleteSessionRoute("sess_remote_1"); err != nil {
		t.Fatalf("DeleteSessionRoute: %v", err)
	}

	// Verify SSE push arrived with the updated alias.
	deadline := time.After(3 * time.Second)
	gotAlias := false
	for !gotAlias {
		select {
		case s := <-snapCh:
			if s != nil && s.NodeAliases["self"] == "Studio-Attached-Test" {
				gotAlias = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for SSE snapshot with updated alias")
		}
	}
}

func TestEmbeddedBridgeAndNodeStandbyTakeover(t *testing.T) {
	dir := t.TempDir()
	// Pick a free loopback port so tests never collide with a live instance on 17890.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	freePort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	cfg := config.Default()
	cfg.LocalGatewayPort = freePort

	// 1. Standalone Studio starts in Embedded mode and claims kernel.lock + runtime.json(role="studio").
	mgr, err := Open(context.Background(), OpenOptions{
		DataDir:       dir,
		Config:        cfg,
		AutoSpawnNode: false,
	})
	if err != nil {
		t.Fatalf("embedded bridge.Open failed: %v", err)
	}
	if mgr.Mode() != ModeEmbedded {
		t.Fatalf("expected ModeEmbedded, got %q", mgr.Mode())
	}

	rtInfo, err := emapp.ReadRuntimeInfo(dir)
	if err != nil || rtInfo.Role != "studio" {
		t.Fatalf("expected runtime.json with role=studio, got err=%v info=%+v", err, rtInfo)
	}

	// 2. A companion embermesh-node starting while Studio owns kernel.lock receives ErrKernelLocked
	//    without corrupting state.
	standbyNode := emapp.NewAppService(cfg, dir, nil, nil, nil, nil)
	if err := standbyNode.Start(context.Background()); !errors.Is(err, emapp.ErrKernelLocked) {
		t.Fatalf("expected ErrKernelLocked for standby node while studio holds kernel, got %v", err)
	}

	// 3. Once Studio closes and releases kernel.lock, standby node cleanly takes over.
	if err := mgr.Close(); err != nil {
		t.Fatalf("embedded mgr.Close: %v", err)
	}
	if err := standbyNode.Start(context.Background()); err != nil {
		t.Fatalf("standby node takeover Start failed after studio closed: %v", err)
	}
	defer func() { _ = standbyNode.Shutdown() }()

	rtAfter, err := emapp.ReadRuntimeInfo(dir)
	if err != nil || rtAfter.Role != "node" {
		t.Fatalf("expected runtime.json with role=node after takeover, got err=%v info=%+v", err, rtAfter)
	}
}
