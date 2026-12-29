package harness

import (
	"sync"
	"testing"
	"time"
)

func TestEventStreamConcurrentEmitAndClose(t *testing.T) {
	// Test both drained and intentionally full-buffer close paths under high contention.
	for _, buf := range []int{1, 16} {
		for iter := 0; iter < 50; iter++ {
			es := newEventStream(buf)
			var wg sync.WaitGroup

			for w := 0; w < 8; w++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for i := 0; i < 64; i++ {
						es.Emit(AgentEvent{Type: EventTextDelta, Delta: "x"})
					}
				}()
			}

			// Close concurrently while emitters may be blocked on a full buffer.
			closeDone := make(chan struct{})
			go func() {
				es.Close()
				es.Close() // idempotent
				close(closeDone)
			}()

			select {
			case <-closeDone:
			case <-time.After(2 * time.Second):
				t.Fatalf("buf=%d iter=%d: Close deadlocked while emitters were active", buf, iter)
			}

			wg.Wait()

			// Drain remaining buffered events and verify channel is properly closed
			// and emitted sequence numbers are strictly monotonic.
			var prevSeq uint64
			for ev := range es.Events() {
				if ev.Seq <= prevSeq {
					t.Fatalf("buf=%d iter=%d: non-monotonic seq: prev=%d cur=%d", buf, iter, prevSeq, ev.Seq)
				}
				prevSeq = ev.Seq
			}

			// Post-close Emit must be a safe no-op.
			es.Emit(AgentEvent{Type: EventTextDelta, Delta: "after-close"})
		}
	}
}
