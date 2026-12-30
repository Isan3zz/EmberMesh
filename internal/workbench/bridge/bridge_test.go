package bridge

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/gateway"
	"embermesh/internal/quota"
)

func TestInProcessBridgeEventsAndSessionRoutes(t *testing.T) {
	// Occupy the default port (if not already held by a live EmberMesh instance) to prove
	// this test never collides with :17890.
	if blocker, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", config.DefaultLocalGatewayPort)); err == nil {
		defer func() { _ = blocker.Close() }()
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate ephemeral port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	dir := t.TempDir()
	cfg := config.Default()
	cfg.LocalGatewayPort = port

	svc := emapp.NewAppService(cfg, dir, nil, nil, nil, nil)
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("start host app service: %v", err)
	}
	defer func() { _ = svc.Shutdown() }()

	br := NewInProcess(svc)
	defer func() { _ = br.Close() }()

	wantBaseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	if got := br.GatewayBaseURL(); got != wantBaseURL {
		t.Fatalf("unexpected GatewayBaseURL: got=%q want=%q", got, wantBaseURL)
	}

	snapCh := make(chan *emapp.MeshSnapshot, 4)
	unsub := br.Subscribe(EventCallbacks{
		OnSnapshot: func(snap *emapp.MeshSnapshot) {
			select {
			case snapCh <- snap:
			default:
			}
		},
	})
	defer unsub()

	if err := br.SetNodeAlias("self", "Unified-Node"); err != nil {
		t.Fatalf("SetNodeAlias: %v", err)
	}
	if _, err := br.SetSessionRoute(gateway.SessionRoutePolicy{
		SessionID:    "sid_1",
		Scope:        gateway.SessionScopeManual,
		TargetNodeID: "self",
		SessionToken: "tok_test",
	}); err != nil {
		t.Fatalf("SetSessionRoute: %v", err)
	}
	if got, err := br.ListSessionRoutes(); err != nil || len(got) != 1 || got[0].SessionID != "sid_1" {
		t.Fatalf("unexpected session routes: got=%+v err=%v", got, err)
	}
	if err := br.DeleteSessionRoute("sid_1"); err != nil {
		t.Fatalf("DeleteSessionRoute: %v", err)
	}
	select {
	case snap := <-snapCh:
		if snap == nil || snap.NodeAliases["self"] != "Unified-Node" {
			t.Fatalf("unexpected snapshot alias: %+v", snap)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for in-process bridge snapshot event")
	}
}

func TestDispatchControlEventTyped(t *testing.T) {
	var (
		gotSnap   *emapp.MeshSnapshot
		gotStart  quota.OutboundStartEvent
		gotDone   quota.OutboundRecord
		gotFO     quota.FailoverEvent
		gotLogin  string
		gotStream int
	)
	cb := EventCallbacks{
		OnSnapshot:      func(s *emapp.MeshSnapshot) { gotSnap = s },
		OnOutboundStart: func(ev quota.OutboundStartEvent) { gotStart = ev },
		OnOutboundDone:  func(rec quota.OutboundRecord) { gotDone = rec },
		OnFailover:      func(ev quota.FailoverEvent) { gotFO = ev },
		OnActiveStreams: func(st []quota.ActiveStreamInfo) { gotStream = len(st) },
		OnLoginURL:      func(u string) { gotLogin = u },
	}

	// Pointer & value typed dispatch across all 6 control event types.
	srcSnap := &emapp.MeshSnapshot{MeshState: "Running"}
	dispatchControlEvent(emapp.ControlEvent{Event: "snapshot", Payload: srcSnap}, cb)
	if gotSnap != srcSnap {
		t.Fatalf("expected direct pointer pass-through for snapshot")
	}
	dispatchControlEvent(emapp.ControlEvent{Event: "snapshot", Payload: emapp.MeshSnapshot{MeshState: "Idle"}}, cb)
	if gotSnap == nil || gotSnap.MeshState != "Idle" {
		t.Fatalf("expected value snapshot dispatch, got %+v", gotSnap)
	}

	dispatchControlEvent(emapp.ControlEvent{Event: "outbound_start", Payload: quota.OutboundStartEvent{SessionID: "s1"}}, cb)
	if gotStart.SessionID != "s1" {
		t.Fatalf("expected value outbound_start dispatch, got %+v", gotStart)
	}
	dispatchControlEvent(emapp.ControlEvent{Event: "outbound_start", Payload: &quota.OutboundStartEvent{SessionID: "s2"}}, cb)
	if gotStart.SessionID != "s2" {
		t.Fatalf("expected pointer outbound_start dispatch, got %+v", gotStart)
	}

	dispatchControlEvent(emapp.ControlEvent{Event: "outbound_done", Payload: quota.OutboundRecord{ID: "r1"}}, cb)
	if gotDone.ID != "r1" {
		t.Fatalf("expected value outbound_done dispatch, got %+v", gotDone)
	}
	dispatchControlEvent(emapp.ControlEvent{Event: "outbound_done", Payload: &quota.OutboundRecord{ID: "r2"}}, cb)
	if gotDone.ID != "r2" {
		t.Fatalf("expected pointer outbound_done dispatch, got %+v", gotDone)
	}

	dispatchControlEvent(emapp.ControlEvent{Event: "failover", Payload: quota.FailoverEvent{Reason: "http_502"}}, cb)
	if gotFO.Reason != "http_502" {
		t.Fatalf("expected value failover dispatch, got %+v", gotFO)
	}
	dispatchControlEvent(emapp.ControlEvent{Event: "failover", Payload: &quota.FailoverEvent{Reason: "http_429"}}, cb)
	if gotFO.Reason != "http_429" {
		t.Fatalf("expected pointer failover dispatch, got %+v", gotFO)
	}

	dispatchControlEvent(emapp.ControlEvent{Event: "active_streams", Payload: []quota.ActiveStreamInfo{{StreamID: "st1"}}}, cb)
	if gotStream != 1 {
		t.Fatalf("expected active_streams dispatch, got %d", gotStream)
	}

	dispatchControlEvent(emapp.ControlEvent{Event: "login_url", Payload: map[string]any{"url": "https://login.example"}}, cb)
	if gotLogin != "https://login.example" {
		t.Fatalf("expected map[string]any login_url dispatch, got %q", gotLogin)
	}
	dispatchControlEvent(emapp.ControlEvent{Event: "login_url", Payload: map[string]string{"url": "https://login2.example"}}, cb)
	if gotLogin != "https://login2.example" {
		t.Fatalf("expected map[string]string login_url dispatch, got %q", gotLogin)
	}

	// Nil payload / raw JSON data without typed payload is ignored cleanly.
	gotLogin = ""
	dispatchControlEvent(emapp.ControlEvent{Event: "login_url", Data: []byte(`{"url":"https://legacy.example"}`)}, cb)
	if gotLogin != "" {
		t.Fatalf("expected untyped JSON data to be ignored, got %q", gotLogin)
	}
}
