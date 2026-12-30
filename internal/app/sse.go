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
	mu     sync.Mutex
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
	baseEv := ControlEvent{Event: eventName, Payload: payload}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	for _, ch := range b.subs {
		ev := cloneEventForSubscriber(baseEv)
		enqueueSubscriberEvent(ch, ev)
	}
}

func cloneEventForSubscriber(ev ControlEvent) ControlEvent {
	if snap, ok := ev.Payload.(*MeshSnapshot); ok && snap != nil {
		ev.Payload = snap.Clone()
	}
	return ev
}

// enqueueSubscriberEvent enqueues ev into a subscriber channel without blocking.
// Caller must hold ControlEventBus.mu so concurrent publishers never race draining ch.
// When ch is full:
//   - Coalescable "snapshot" events evict the oldest buffered "snapshot" (if present) and append
//     the latest "snapshot" at the tail so slow consumers receive fresh state; if all buffered
//     slots hold transactional events, the incoming "snapshot" is dropped without evicting them.
//   - Transactional events (outbound_start, outbound_done, failover, active_streams, login_url)
//     prefer evicting the oldest buffered "snapshot" while preserving FIFO order of remaining events.
func enqueueSubscriberEvent(ch chan ControlEvent, ev ControlEvent) {
	select {
	case ch <- ev:
		return
	default:
	}

	buf := make([]ControlEvent, 0, cap(ch))
	for {
		select {
		case item := <-ch:
			buf = append(buf, item)
		default:
			goto drained
		}
	}
drained:
	enqueueIncoming := true
	if len(buf) >= cap(ch) {
		dropIdx := -1
		for i := range buf {
			if buf[i].Event == "snapshot" {
				dropIdx = i
				break
			}
		}
		if dropIdx >= 0 {
			buf = append(buf[:dropIdx], buf[dropIdx+1:]...)
		} else if ev.Event == "snapshot" {
			// Every buffered slot is a transactional event: drop the incoming snapshot.
			enqueueIncoming = false
		} else if len(buf) > 0 {
			buf = buf[1:]
		}
	}
	if enqueueIncoming {
		buf = append(buf, ev)
	}
	for _, item := range buf {
		select {
		case ch <- item:
		default:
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
