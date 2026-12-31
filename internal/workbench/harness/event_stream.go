package harness

import (
	"sync"
	"time"
)

// eventStream safely serializes AgentEvent emission with channel teardown so concurrent
// Emit and Close calls can neither panic on a closed channel nor deadlock on a full buffer.
type eventStream struct {
	events     chan AgentEvent
	doneCh     chan struct{}
	seq        uint64
	mu         sync.Mutex
	signalOnce sync.Once
	closed     bool
}

func newEventStream(buf int) *eventStream {
	if buf <= 0 {
		buf = 128
	}
	return &eventStream{
		events: make(chan AgentEvent, buf),
		doneCh: make(chan struct{}),
	}
}

func (s *eventStream) Events() <-chan AgentEvent { return s.events }

func (s *eventStream) Done() <-chan struct{} { return s.doneCh }

// SignalDone unblocks any pending Emit or waiter without closing the events channel yet.
func (s *eventStream) SignalDone() {
	s.signalOnce.Do(func() {
		close(s.doneCh)
	})
}

func (s *eventStream) Emit(ev AgentEvent) {
	if ev.Timestamp <= 0 {
		ev.Timestamp = time.Now().Unix()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	select {
	case <-s.doneCh:
		return
	default:
	}
	s.seq++
	ev.Seq = s.seq
	select {
	case s.events <- ev:
	case <-s.doneCh:
	}
}

func (s *eventStream) Close() {
	s.signalOnce.Do(func() {
		close(s.doneCh)
	})
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.events)
	}
	s.mu.Unlock()
}
