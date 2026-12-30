package termview

import (
	"bytes"
	"context"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/pty"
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

func TestWideGlyphRenderingAndSelectionSkipsZeroWidthCells(t *testing.T) {
	v := NewHeadlessForTest(40, 10, nil)
	defer func() { _ = v.Close() }()

	// Write mixed ASCII + CJK + ANSI-colored trailing ASCII.
	// Columns: 0:'A', 1-2:'中', 3-4:'文', 5:'B' (red)
	if _, err := v.emu.Write([]byte("A中文\x1b[31mB\x1b[0m")); err != nil {
		t.Fatalf("emu.Write failed: %v", err)
	}

	pal := emui.EmberPalette{
		TextPrimary:   gfx.RGBA(230, 230, 230, 1),
		SurfaceActive: gfx.RGBA(60, 80, 120, 1),
	}
	snap := v.snapshotFrame(gfx.Rect{Width: 320, Height: 200}, 8, 16, pal)
	row0 := snap.cells[:snap.cols]
	runs := buildRowRuns(row0)

	if len(runs) < 2 {
		t.Fatalf("expected at least 2 runs (default + red), got %+v", runs)
	}
	if runs[0].startCol != 0 || runs[0].text != "A中文" {
		t.Fatalf("expected first run at col 0 with text %q (no spurious wide spaces), got %+v", "A中文", runs[0])
	}
	if runs[1].startCol != 5 || strings.TrimRight(runs[1].text, " ") != "B" {
		t.Fatalf("expected red 'B' aligned at col 5, got %+v", runs[1])
	}

	// Verify selection over columns 0..5 copies "A中文B" without extra spaces.
	v.mu.Lock()
	v.selActive = true
	v.selStartCol, v.selStartRow = 0, 0
	v.selEndCol, v.selEndRow = 5, 0
	v.mu.Unlock()
	if sel := v.SelectedText(); sel != "A中文B" {
		t.Fatalf("expected selected text %q, got %q", "A中文B", sel)
	}
}

func TestNaturalShellEOFClosesEmulatorAndDrainsGoroutine(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var shell string
	var args []string
	if runtime.GOOS == "windows" {
		shell = "cmd.exe"
		args = []string{"/C", "echo done"}
	} else {
		shell = "/bin/sh"
		args = []string{"-c", "echo done"}
	}

	v, err := Start(ctx, pty.Options{
		WorkDir: t.TempDir(),
		Cols:    80,
		Rows:    20,
		Shell:   shell,
		Args:    args,
	}, nil)
	if err != nil {
		t.Fatalf("termview.Start failed: %v", err)
	}
	defer func() { _ = v.Close() }()

	// Without calling v.Close(), natural shell exit must close emu so io.Copy(sess, emu) exits!
	select {
	case <-v.drainDone:
	case <-time.After(5 * time.Second):
		t.Fatal("io.Copy(sess, emu) drain goroutine leaked after natural shell EOF")
	}

	deadline := time.Now().Add(2 * time.Second)
	for !v.Exited() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !v.Exited() {
		t.Fatal("expected View.Exited() to report true after shell EOF")
	}
}
