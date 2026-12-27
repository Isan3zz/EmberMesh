package bridge

import (
	"context"
	"testing"
	"time"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/gateway"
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
