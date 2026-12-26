package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/gateway"
	"embermesh/internal/quota"
)

// embeddedBridge hosts *emapp.AppService directly inside the Studio process (standalone single-binary mode).
type embeddedBridge struct {
	*emapp.AppService

	mu      sync.Mutex
	unsub   func()
	stopped bool
	cancel  context.CancelFunc
}

func startEmbeddedBridge(ctx context.Context, opts OpenOptions, cb EventCallbacks) (*embeddedBridge, error) {
	cfg := opts.Config
	if cfg.LocalGatewayPort == 0 {
		cfg = config.Default()
	}
	hooks := &emapp.RuntimeHooks{
		InitRuntime: opts.InitEmbeddedRuntime,
		OpenURL:     opts.OpenURL,
	}
	svc := emapp.NewAppService(cfg, opts.DataDir, nil, nil, opts.TrayIcon, hooks)
	svc.SetKernelRole("studio")

	runCtx, cancel := context.WithCancel(context.Background())
	if err := svc.Start(runCtx); err != nil {
		cancel()
		return nil, err
	}

	ch, unsub := svc.EventBus().Subscribe()
	eb := &embeddedBridge{
		AppService: svc,
		unsub:      unsub,
		cancel:     cancel,
	}

	go func() {
		for ev := range ch {
			dispatchControlEvent(ev.Event, ev.Data, cb)
		}
	}()

	// Respect parent ctx cancellation only during initial startup; lifetime ends on Close().
	if ctx.Err() != nil {
		_ = eb.Close()
		return nil, ctx.Err()
	}
	return eb, nil
}

func (e *embeddedBridge) Mode() Mode {
	return ModeEmbedded
}

func (e *embeddedBridge) GatewayBaseURL() string {
	if gw := e.LocalGateway(); gw != nil && gw.Addr() != "" {
		return "http://" + gw.Addr()
	}
	return fmt.Sprintf("http://127.0.0.1:%d", e.GetConfig().LocalGatewayPort)
}

func (e *embeddedBridge) HasActiveBorrowedStreams() bool {
	snap, err := e.GetMeshSnapshot()
	return err == nil && snap != nil && len(snap.ActiveStreams) > 0
}

func (e *embeddedBridge) SetSessionRoute(pol gateway.SessionRoutePolicy) (gateway.SessionRoutePolicy, error) {
	return e.AppService.SetSessionRoute(pol), nil
}

func (e *embeddedBridge) DeleteSessionRoute(sessionID string) error {
	e.AppService.DeleteSessionRoute(sessionID)
	return nil
}

func (e *embeddedBridge) ListSessionRoutes() ([]gateway.SessionRoutePolicy, error) {
	return e.AppService.ListSessionRoutes(), nil
}

func (e *embeddedBridge) Close() error {
	e.mu.Lock()
	if e.stopped {
		e.mu.Unlock()
		return nil
	}
	e.stopped = true
	unsub := e.unsub
	cancel := e.cancel
	e.mu.Unlock()

	if unsub != nil {
		unsub()
	}
	if cancel != nil {
		cancel()
	}
	return e.Shutdown()
}

func dispatchControlEvent(eventName string, data []byte, cb EventCallbacks) {
	switch eventName {
	case "snapshot":
		if cb.OnSnapshot == nil {
			return
		}
		var snap emapp.MeshSnapshot
		if json.Unmarshal(data, &snap) == nil {
			cb.OnSnapshot(&snap)
		}
	case "outbound_done":
		if cb.OnOutboundDone == nil {
			return
		}
		var rec quota.OutboundRecord
		if json.Unmarshal(data, &rec) == nil {
			cb.OnOutboundDone(rec)
		}
	case "failover":
		if cb.OnFailover == nil {
			return
		}
		var ev quota.FailoverEvent
		if json.Unmarshal(data, &ev) == nil {
			cb.OnFailover(ev)
		}
	case "active_streams":
		if cb.OnActiveStreams == nil {
			return
		}
		var streams []quota.ActiveStreamInfo
		if json.Unmarshal(data, &streams) == nil {
			cb.OnActiveStreams(streams)
		}
	case "login_url":
		if cb.OnLoginURL == nil {
			return
		}
		var payload struct {
			URL string `json:"url"`
		}
		if json.Unmarshal(data, &payload) == nil && payload.URL != "" {
			cb.OnLoginURL(payload.URL)
		}
	}
}
