package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

const sseKeepaliveInterval = 15 * time.Second

// ControlEvent represents a single control-plane event distributed in-process
// and optionally marshaled to JSON for external /_embermesh/control/events SSE clients.
type ControlEvent struct {
	Event   string
	Data    []byte
	Payload any
}

// ControlEventBus fans out control plane updates to connected SSE subscribers without ever blocking callers.
type ControlEventBus struct {
	mu     sync.RWMutex
	nextID uint64
	subs   map[uint64]chan ControlEvent
	closed bool
}

func NewControlEventBus() *ControlEventBus {
	return &ControlEventBus{
		subs: make(map[uint64]chan ControlEvent),
	}
}

func (b *ControlEventBus) Subscribe() (<-chan ControlEvent, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ch := make(chan ControlEvent, 64)
	if b.closed {
		close(ch)
		return ch, func() {}
	}
	b.nextID++
	id := b.nextID
	b.subs[id] = ch
	cancel := func() {
		b.mu.Lock()
		if c, ok := b.subs[id]; ok {
			delete(b.subs, id)
			close(c)
		}
		b.mu.Unlock()
	}
	return ch, cancel
}

func (b *ControlEventBus) Publish(eventName string, payload any) {
	if b == nil || eventName == "" {
		return
	}
	ev := ControlEvent{Event: eventName, Payload: payload}

	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return
	}
	for _, ch := range b.subs {
		select {
		case ch <- ev:
		default:
			// Slow consumer: drop oldest buffered event if possible and enqueue latest.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- ev:
			default:
			}
		}
	}
}

func (b *ControlEventBus) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	if !b.closed {
		b.closed = true
		for id, ch := range b.subs {
			delete(b.subs, id)
			close(ch)
		}
	}
	b.mu.Unlock()
}

func writeSSEEvent(w http.ResponseWriter, flusher http.Flusher, ev ControlEvent) error {
	data := ev.Data
	if len(data) == 0 && ev.Payload != nil {
		if raw, err := json.Marshal(ev.Payload); err == nil {
			data = raw
		}
	}
	if len(data) == 0 {
		return nil
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Event, data); err != nil {
		return err
	}
	if flusher != nil {
		flusher.Flush()
	}
	return nil
}

func (s *AppService) handleControlEventsSSE(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	flusher, _ := w.(http.Flusher)
	ch, unsubscribe := s.eventBus.Subscribe()
	defer unsubscribe()

	// Emit initial snapshot immediately upon subscription.
	if initData, err := json.Marshal(s.buildSnapshot()); err == nil {
		if err := writeSSEEvent(w, flusher, ControlEvent{Event: "snapshot", Data: initData}); err != nil {
			return
		}
	}

	ticker := time.NewTicker(sseKeepaliveInterval)
	defer ticker.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if err := writeSSEEvent(w, flusher, ev); err != nil {
				return
			}
		}
	}
}
