package bridge

import (
	"context"
	"testing"
	"time"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/gateway"
	"embermesh/internal/quota"
)

func TestInProcessBridgeEventsAndSessionRoutes(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.LocalGatewayPort = 0

	svc := emapp.NewAppService(cfg, dir, nil, nil, nil, nil)
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("start host app service: %v", err)
	}
	defer func() { _ = svc.Shutdown() }()

	br := NewInProcess(svc)
	defer func() { _ = br.Close() }()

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

func TestDispatchControlEventTypedAndFallback(t *testing.T) {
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

	// Direct typed payload path (zero JSON).
	srcSnap := &emapp.MeshSnapshot{MeshState: "Running"}
	dispatchControlEvent(emapp.ControlEvent{Event: "snapshot", Payload: srcSnap}, cb)
	if gotSnap != srcSnap {
		t.Fatalf("expected direct pointer pass-through for snapshot")
	}
	dispatchControlEvent(emapp.ControlEvent{Event: "outbound_start", Payload: quota.OutboundStartEvent{SessionID: "s1"}}, cb)
	dispatchControlEvent(emapp.ControlEvent{Event: "outbound_done", Payload: quota.OutboundRecord{ID: "r1"}}, cb)
	dispatchControlEvent(emapp.ControlEvent{Event: "failover", Payload: quota.FailoverEvent{Reason: "http_502"}}, cb)
	dispatchControlEvent(emapp.ControlEvent{Event: "active_streams", Payload: []quota.ActiveStreamInfo{{StreamID: "st1"}}}, cb)
	dispatchControlEvent(emapp.ControlEvent{Event: "login_url", Payload: map[string]any{"url": "https://login.example"}}, cb)
	if gotStart.SessionID != "s1" || gotDone.ID != "r1" || gotFO.Reason != "http_502" || gotStream != 1 || gotLogin != "https://login.example" {
		t.Fatalf("typed dispatch mismatch: start=%+v done=%+v fo=%+v streams=%d login=%q", gotStart, gotDone, gotFO, gotStream, gotLogin)
	}

	// JSON fallback when Payload is nil.
	gotLogin = ""
	dispatchControlEvent(emapp.ControlEvent{Event: "login_url", Data: []byte(`{"url":"https://fallback.example"}`)}, cb)
	if gotLogin != "https://fallback.example" {
		t.Fatalf("expected JSON fallback login_url, got %q", gotLogin)
	}
}
