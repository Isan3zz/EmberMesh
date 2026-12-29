package bridge

import (
	"encoding/json"
	"fmt"
	"sync"

	emapp "embermesh/internal/app"
	"embermesh/internal/gateway"
	"embermesh/internal/quota"
)

// EventCallbacks delivers live kernel updates to Studio UI and attribution aggregators.
type EventCallbacks struct {
	OnSnapshot      func(*emapp.MeshSnapshot)
	OnOutboundStart func(quota.OutboundStartEvent)
	OnOutboundDone  func(quota.OutboundRecord)
	OnFailover      func(quota.FailoverEvent)
	OnActiveStreams func([]quota.ActiveStreamInfo)
	OnLoginURL      func(string)
}

// Bridge is the control-plane interface consumed by EmberMesh Studio.
// It embeds emapp.MeshController so shared internal/ui settings panels reuse the exact same kernel.
type Bridge interface {
	emapp.MeshController

	Subscribe(cb EventCallbacks) func()
	GatewayBaseURL() string
	HasActiveBorrowedStreams() bool
	SetSessionRoute(pol gateway.SessionRoutePolicy) (gateway.SessionRoutePolicy, error)
	DeleteSessionRoute(sessionID string) error
	ListSessionRoutes() ([]gateway.SessionRoutePolicy, error)
	CancelSessionStreams(sessionID string) int
	Close() error
}

// InProcess wraps an already-hosted *emapp.AppService inside the unified single-process binary.
// Closing InProcess only detaches its EventBus subscription; kernel shutdown stays owned by main.
type InProcess struct {
	*emapp.AppService

	mu      sync.RWMutex
	nextID  uint64
	subs    map[uint64]EventCallbacks
	unsub   func()
	stopped bool
}

var _ Bridge = (*InProcess)(nil)

// NewInProcess attaches Studio directly to the shared in-process AppService.
func NewInProcess(svc *emapp.AppService) *InProcess {
	ch, unsub := svc.EventBus().Subscribe()
	b := &InProcess{
		AppService: svc,
		subs:       make(map[uint64]EventCallbacks),
		unsub:      unsub,
	}
	go b.pump(ch)
	return b
}

func (b *InProcess) Subscribe(cb EventCallbacks) func() {
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	b.subs[id] = cb
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		delete(b.subs, id)
		b.mu.Unlock()
	}
}

func (b *InProcess) GatewayBaseURL() string {
	if gw := b.LocalGateway(); gw != nil && gw.Addr() != "" {
		return "http://" + gw.Addr()
	}
	return fmt.Sprintf("http://127.0.0.1:%d", b.GetConfig().LocalGatewayPort)
}

func (b *InProcess) HasActiveBorrowedStreams() bool {
	snap, err := b.GetMeshSnapshot()
	return err == nil && snap != nil && len(snap.ActiveStreams) > 0
}

func (b *InProcess) SetSessionRoute(pol gateway.SessionRoutePolicy) (gateway.SessionRoutePolicy, error) {
	return b.AppService.SetSessionRoute(pol), nil
}

func (b *InProcess) DeleteSessionRoute(sessionID string) error {
	b.AppService.DeleteSessionRoute(sessionID)
	return nil
}

func (b *InProcess) ListSessionRoutes() ([]gateway.SessionRoutePolicy, error) {
	return b.AppService.ListSessionRoutes(), nil
}

func (b *InProcess) CancelSessionStreams(sessionID string) int {
	return b.AppService.CancelSessionStreams(sessionID)
}

func (b *InProcess) Close() error {
	b.mu.Lock()
	if b.stopped {
		b.mu.Unlock()
		return nil
	}
	b.stopped = true
	unsub := b.unsub
	b.unsub = nil
	b.mu.Unlock()
	if unsub != nil {
		unsub()
	}
	return nil
}

func (b *InProcess) pump(ch <-chan emapp.ControlEvent) {
	for ev := range ch {
		b.mu.RLock()
		cbs := make([]EventCallbacks, 0, len(b.subs))
		for _, cb := range b.subs {
			cbs = append(cbs, cb)
		}
		b.mu.RUnlock()
		for _, cb := range cbs {
			dispatchControlEvent(ev, cb)
		}
	}
}

func dispatchControlEvent(ev emapp.ControlEvent, cb EventCallbacks) {
	switch ev.Event {
	case "snapshot":
		if cb.OnSnapshot == nil {
			return
		}
		switch v := ev.Payload.(type) {
		case *emapp.MeshSnapshot:
			if v != nil {
				cb.OnSnapshot(v)
			}
			return
		case emapp.MeshSnapshot:
			cp := v
			cb.OnSnapshot(&cp)
			return
		}
		if ev.Payload == nil && len(ev.Data) > 0 {
			var snap emapp.MeshSnapshot
			if json.Unmarshal(ev.Data, &snap) == nil {
				cb.OnSnapshot(&snap)
			}
		}
	case "outbound_start":
		if cb.OnOutboundStart == nil {
			return
		}
		switch v := ev.Payload.(type) {
		case quota.OutboundStartEvent:
			cb.OnOutboundStart(v)
			return
		case *quota.OutboundStartEvent:
			if v != nil {
				cb.OnOutboundStart(*v)
			}
			return
		}
		if ev.Payload == nil && len(ev.Data) > 0 {
			var outEv quota.OutboundStartEvent
			if json.Unmarshal(ev.Data, &outEv) == nil {
				cb.OnOutboundStart(outEv)
			}
		}
	case "outbound_done":
		if cb.OnOutboundDone == nil {
			return
		}
		switch v := ev.Payload.(type) {
		case quota.OutboundRecord:
			cb.OnOutboundDone(v)
			return
		case *quota.OutboundRecord:
			if v != nil {
				cb.OnOutboundDone(*v)
			}
			return
		}
		if ev.Payload == nil && len(ev.Data) > 0 {
			var rec quota.OutboundRecord
			if json.Unmarshal(ev.Data, &rec) == nil {
				cb.OnOutboundDone(rec)
			}
		}
	case "failover":
		if cb.OnFailover == nil {
			return
		}
		switch v := ev.Payload.(type) {
		case quota.FailoverEvent:
			cb.OnFailover(v)
			return
		case *quota.FailoverEvent:
			if v != nil {
				cb.OnFailover(*v)
			}
			return
		}
		if ev.Payload == nil && len(ev.Data) > 0 {
			var foEv quota.FailoverEvent
			if json.Unmarshal(ev.Data, &foEv) == nil {
				cb.OnFailover(foEv)
			}
		}
	case "active_streams":
		if cb.OnActiveStreams == nil {
			return
		}
		if streams, ok := ev.Payload.([]quota.ActiveStreamInfo); ok {
			cb.OnActiveStreams(streams)
			return
		}
		if ev.Payload == nil && len(ev.Data) > 0 {
			var streams []quota.ActiveStreamInfo
			if json.Unmarshal(ev.Data, &streams) == nil {
				cb.OnActiveStreams(streams)
			}
		}
	case "login_url":
		if cb.OnLoginURL == nil {
			return
		}
		switch v := ev.Payload.(type) {
		case map[string]string:
			if u := v["url"]; u != "" {
				cb.OnLoginURL(u)
			}
			return
		case map[string]any:
			if u, ok := v["url"].(string); ok && u != "" {
				cb.OnLoginURL(u)
			}
			return
		}
		if ev.Payload == nil && len(ev.Data) > 0 {
			var payload struct {
				URL string `json:"url"`
			}
			if json.Unmarshal(ev.Data, &payload) == nil && payload.URL != "" {
				cb.OnLoginURL(payload.URL)
			}
		}
	}
}
