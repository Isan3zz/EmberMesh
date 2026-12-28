package termview

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// TestCVTResponsePipeDrainPreventsDeadlock verifies that DSR (\x1b[6n) cursor-position queries
// are continuously drained via io.Copy without blocking emulator.Write (TECH_SPEC_WORKBENCH §6.2).
func TestCVTResponsePipeDrainPreventsDeadlock(t *testing.T) {
	sink := &syncBuffer{}
	v := NewHeadlessForTest(80, 24, sink)
	defer func() { _ = v.Close() }()

	done := make(chan struct{})
	go func() {
		// Emit multiple DSR (Device Status Report) queries that would deadlock an undrained cvt pipe.
		for i := 0; i < 8; i++ {
			_, _ = v.emu.Write([]byte("hello\x1b[6n\r\n"))
		}
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("cvt.Emulator deadlocked on DSR query response pipe!")
	}

	time.Sleep(50 * time.Millisecond)
	resp := sink.String()
	if !strings.Contains(resp, "\x1b[") || !strings.Contains(resp, "R") {
		t.Fatalf("expected CPR cursor position report in drained sink, got %q", resp)
	}
}

func TestEncodeTerminalKey(t *testing.T) {
	if got := EncodeTerminalKey(gfx.KeyEvent{Key: 'c', Modifiers: gfx.ModifierControl}); len(got) != 1 || got[0] != 3 {
		t.Fatalf("Ctrl+C expected 0x03, got %v", got)
	}
	if got := EncodeTerminalKey(gfx.KeyEvent{Key: gfx.KeyUp}); string(got) != "\x1b[A" {
		t.Fatalf("Up arrow expected ESC[A, got %q", got)
	}
	if got := EncodeTerminalKey(gfx.KeyEvent{Key: gfx.KeyEnter}); string(got) != "\r" {
		t.Fatalf("Enter expected CR, got %q", got)
	}
}
