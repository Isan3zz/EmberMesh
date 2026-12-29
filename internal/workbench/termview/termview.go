package termview

import (
	"context"
	"image/color"
	"io"
	"math"
	"strings"
	"sync"

	"charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/window"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/pty"
)

const (
	defaultTermCols       = 100
	defaultTermRows       = 24
	defaultTermFontSize   = 12.0
	defaultScrollbackSize = 5000
)

// View is a 100% pure-Go native GPU terminal control built on go-pty + charm.land/cvt + Viva gfx.RoleTerminal.
// It maintains a background io.Copy(ptyMaster, emulator) drain goroutine to prevent deadlocks on
// DSR/DA1/CPR terminal queries (TECH_SPEC_WORKBENCH §6.2).
type View struct {
	mu          sync.Mutex
	emu         *cvt.Emulator
	sess        *pty.Session
	cols        int
	rows        int
	cellW       float32
	cellH       float32
	lastBounds  gfx.Rect
	onDirty     func()
	closed      bool
	exited      bool
	selActive   bool
	selStartCol int
	selStartRow int
	selEndCol   int
	selEndRow   int

	handlers ui.Handlers
}

// Start launches a live PTY + VT100 emulator terminal view.
func Start(ctx context.Context, opts pty.Options, onDirty func()) (*View, error) {
	cols := opts.Cols
	rows := opts.Rows
	if cols <= 0 {
		cols = defaultTermCols
	}
	if rows <= 0 {
		rows = defaultTermRows
	}
	opts.Cols = cols
	opts.Rows = rows

	sess, err := pty.Start(ctx, opts)
	if err != nil {
		return nil, err
	}

	emu := cvt.NewEmulator(cols, rows)
	emu.SetScrollbackSize(defaultScrollbackSize)

	v := &View{
		emu:     emu,
		sess:    sess,
		cols:    cols,
		rows:    rows,
		cellW:   7.5,
		cellH:   16.0,
		onDirty: onDirty,
	}
	v.initHandlers()

	// CRITICAL ANTI-DEADLOCK (TECH_SPEC_WORKBENCH §6.2):
	// charm.land/cvt uses an unbuffered response pipe for DSR/DA1/CPR terminal queries;
	// drain it back to the PTY master continuously so PSReadLine/vim/TUI apps never deadlock.
	go func() {
		_, _ = io.Copy(sess, emu)
	}()

	// Background PTY read loop feeding VT100 state machine and triggering coalesced repaints.
	go func() {
		buf := make([]byte, 16*1024)
		for {
			n, rErr := sess.Read(buf)
			if n > 0 {
				v.mu.Lock()
				if !v.closed {
					_, _ = v.emu.Write(buf[:n])
				}
				v.mu.Unlock()
				if v.onDirty != nil {
					v.onDirty()
				}
			}
			if rErr != nil {
				v.mu.Lock()
				v.exited = true
				v.mu.Unlock()
				if v.onDirty != nil {
					v.onDirty()
				}
				return
			}
		}
	}()

	return v, nil
}

// NewHeadlessForTest constructs an emulator-backed View attached to a custom io.Writer (for unit tests).
func NewHeadlessForTest(cols, rows int, responseSink io.Writer) *View {
	emu := cvt.NewEmulator(cols, rows)
	emu.SetScrollbackSize(defaultScrollbackSize)
	v := &View{
		emu:   emu,
		cols:  cols,
		rows:  rows,
		cellW: 7.5,
		cellH: 16.0,
	}
	v.initHandlers()
	if responseSink != nil {
		go func() {
			_, _ = io.Copy(responseSink, emu)
		}()
	}
	return v
}

func (v *View) initHandlers() {
	v.handlers = ui.Handlers{
		Role:    gfx.RoleTerminal,
		Cursor:  gfx.PointerCursorText,
		Key:     v.handleKey,
		Pointer: v.handlePointer,
		Scroll:  v.handleScroll,
		Text:    v.handleTextInput,
	}
}

// WriteInput sends raw bytes to the underlying PTY shell.
func (v *View) WriteInput(data []byte) {
	if len(data) == 0 {
		return
	}
	v.mu.Lock()
	sess := v.sess
	closed := v.closed
	v.mu.Unlock()
	if sess != nil && !closed {
		_, _ = sess.Write(data)
	}
}

// Resize updates both the VT100 cell grid and OS PTY window size.
func (v *View) Resize(cols, rows int) {
	if cols < 10 {
		cols = 10
	}
	if rows < 4 {
		rows = 4
	}
	v.mu.Lock()
	if v.closed || (v.cols == cols && v.rows == rows) {
		v.mu.Unlock()
		return
	}
	v.cols = cols
	v.rows = rows
	v.emu.Resize(cols, rows)
	sess := v.sess
	v.mu.Unlock()

	if sess != nil {
		_ = sess.Resize(cols, rows)
	}
}

// Close terminates the PTY shell and closes the VT100 emulator.
func (v *View) Close() error {
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return nil
	}
	v.closed = true
	emu := v.emu
	sess := v.sess
	v.mu.Unlock()

	if emu != nil {
		_ = emu.Close()
	}
	if sess != nil {
		return sess.Close()
	}
	return nil
}

// Exited reports whether the backing shell process has exited.
func (v *View) Exited() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.exited
}

// View declares the Viva RoleTerminal GPU control that renders the VT100 cell grid.
func (v *View) View(label string, pal emui.EmberPalette) ui.Box {
	return ui.Control(label, &v.handlers).Fill().Draw(func(dc *ui.DrawContext) {
		v.paint(dc.Canvas, dc.Rect, pal)
	})
}

func (v *View) paint(c *gfx.Canvas, bounds gfx.Rect, pal emui.EmberPalette) {
	if bounds.Width <= 4 || bounds.Height <= 4 {
		return
	}
	c.Fill(bounds, pal.CodeBlockBg)
	c.Clip(bounds)

	monoFace := emui.CodeMonoFace()
	cw, ch := c.MonoCellSize(defaultTermFontSize, monoFace)
	if cw <= 0 {
		cw = 7.5
	}
	if ch <= 0 {
		ch = 16.0
	}

	const padX, padY float32 = 8, 6
	availW := bounds.Width - padX*2
	availH := bounds.Height - padY*2
	newCols := int(math.Floor(float64(availW / cw)))
	newRows := int(math.Floor(float64(availH / ch)))
	if newCols >= 10 && newRows >= 4 {
		v.Resize(newCols, newRows)
	}

	v.mu.Lock()
	v.cellW = cw
	v.cellH = ch
	v.lastBounds = bounds
	cols := v.cols
	rows := v.rows
	scrollOff := v.emu.ScrollOffset()
	sbLen := v.emu.ScrollbackLen()
	cursorPos := v.emu.CursorPosition()
	cursorHidden := v.emu.CursorHidden()
	selActive := v.selActive
	sCol, sRow, eCol, eRow := v.normalizedSelectionLocked()

	baseStyle := gfx.TextStyle{
		Size:     defaultTermFontSize,
		MonoFace: monoFace,
		Color:    pal.TextPrimary,
	}

	for row := 0; row < rows; row++ {
		y := bounds.Y + padY + float32(row)*ch
		var lineBuf strings.Builder
		runStartCol := 0
		var runFg gfx.Color
		hasRun := false

		flushRun := func() {
			if !hasRun || lineBuf.Len() == 0 {
				lineBuf.Reset()
				hasRun = false
				return
			}
			st := baseStyle
			st.Color = runFg
			rx := bounds.X + padX + float32(runStartCol)*cw
			c.Label(lineBuf.String(), gfx.Rect{
				X:      rx,
				Y:      y,
				Width:  float32(cols-runStartCol) * cw,
				Height: ch,
			}, st)
			lineBuf.Reset()
			hasRun = false
		}

		for col := 0; col < cols; col++ {
			cell := v.cellForViewportLocked(col, row, scrollOff, sbLen)
			chStr := " "
			fg := pal.TextPrimary
			var bg gfx.Color
			hasBg := false

			if cell != nil {
				if cell.Content != "" {
					chStr = cell.Content
				}
				if cell.Style.Fg != nil {
					fg = toGFXColor(cell.Style.Fg)
				}
				if cell.Style.Bg != nil {
					bg = toGFXColor(cell.Style.Bg)
					hasBg = true
				}
			}

			if selActive && inSelection(col, row, sCol, sRow, eCol, eRow) {
				bg = pal.SurfaceActive
				hasBg = true
			}
			if hasBg {
				c.Fill(gfx.Rect{
					X:      bounds.X + padX + float32(col)*cw,
					Y:      y,
					Width:  cw + 0.5,
					Height: ch,
				}, bg)
			}

			if chStr == " " && !hasRun {
				continue
			}
			if hasRun && fg != runFg {
				flushRun()
			}
			if !hasRun {
				runStartCol = col
				runFg = fg
				hasRun = true
			}
			lineBuf.WriteString(chStr)
		}
		flushRun()
	}

	// Paint block cursor when viewing live bottom screen.
	if scrollOff == 0 && !cursorHidden && cursorPos.X >= 0 && cursorPos.X < cols && cursorPos.Y >= 0 && cursorPos.Y < rows {
		c.Fill(gfx.Rect{
			X:      bounds.X + padX + float32(cursorPos.X)*cw,
			Y:      bounds.Y + padY + float32(cursorPos.Y)*ch,
			Width:  cw,
			Height: ch,
		}, gfx.RGBA(255, 255, 255, 0.35))
	}
	v.mu.Unlock()
}

func (v *View) cellForViewportLocked(col, row, scrollOff, sbLen int) *uv.Cell {
	if scrollOff <= 0 {
		return v.emu.CellAt(col, row)
	}
	sbStart := sbLen - scrollOff
	if sbStart < 0 {
		sbStart = 0
	}
	idx := sbStart + row
	if idx < sbLen {
		return v.emu.ScrollbackCellAt(col, idx)
	}
	return v.emu.CellAt(col, idx-sbLen)
}

func (v *View) handleKey(ev gfx.KeyEvent) gfx.EventResult {
	if ev.Release {
		return gfx.EventResult{}
	}

	ctrl := (ev.Modifiers & gfx.ModifierControl) != 0
	shift := (ev.Modifiers & gfx.ModifierShift) != 0
	alt := (ev.Modifiers & gfx.ModifierAlt) != 0
	meta := (ev.Modifiers & gfx.ModifierMeta) != 0

	// Copy / Paste shortcuts: Ctrl+Shift+C / Ctrl+Shift+V (or Cmd+C/V on macOS)
	if (ctrl && shift && (ev.Key == gfx.Key('c') || ev.Key == gfx.Key('C'))) ||
		(meta && (ev.Key == gfx.Key('c') || ev.Key == gfx.Key('C'))) {
		if sel := v.SelectedText(); sel != "" {
			_ = vapp.SetClipboardText(sel)
			return gfx.EventResult{Handled: true}
		}
	}
	if (ctrl && shift && (ev.Key == gfx.Key('v') || ev.Key == gfx.Key('V'))) ||
		(meta && (ev.Key == gfx.Key('v') || ev.Key == gfx.Key('V'))) {
		if clip, err := vapp.ClipboardText(); err == nil && clip != "" {
			v.WriteInput([]byte(clip))
			return gfx.EventResult{Handled: true}
		}
	}

	seq := EncodeTerminalKey(ev)
	if len(seq) > 0 {
		v.mu.Lock()
		v.emu.SetScrollOffset(0)
		v.mu.Unlock()
		v.WriteInput(seq)
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if alt && ev.Text != "" {
		v.WriteInput(append([]byte{0x1b}, []byte(ev.Text)...))
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	return gfx.EventResult{}
}

// EncodeTerminalKey translates a Viva KeyEvent into standard VT100/ANSI input bytes.
func EncodeTerminalKey(ev gfx.KeyEvent) []byte {
	ctrl := (ev.Modifiers & gfx.ModifierControl) != 0
	alt := (ev.Modifiers & gfx.ModifierAlt) != 0

	if ctrl && ev.Key >= 'a' && ev.Key <= 'z' {
		return []byte{byte(ev.Key-'a') + 1}
	}
	if ctrl && ev.Key >= 'A' && ev.Key <= 'Z' {
		return []byte{byte(ev.Key-'A') + 1}
	}

	var out []byte
	switch ev.Key {
	case gfx.KeyEnter:
		out = []byte("\r")
	case gfx.KeyBackspace:
		out = []byte{0x7f}
	case gfx.KeyTab:
		out = []byte("\t")
	case gfx.KeyEscape:
		out = []byte{0x1b}
	case gfx.KeyUp:
		out = []byte("\x1b[A")
	case gfx.KeyDown:
		out = []byte("\x1b[B")
	case gfx.KeyRight:
		out = []byte("\x1b[C")
	case gfx.KeyLeft:
		out = []byte("\x1b[D")
	case gfx.KeyHome:
		out = []byte("\x1b[H")
	case gfx.KeyEnd:
		out = []byte("\x1b[F")
	case gfx.KeyPageUp:
		out = []byte("\x1b[5~")
	case gfx.KeyPageDown:
		out = []byte("\x1b[6~")
	case gfx.KeyDelete:
		out = []byte("\x1b[3~")
	}
	if len(out) > 0 && alt {
		return append([]byte{0x1b}, out...)
	}
	return out
}

func (v *View) handleTextInput(ctx window.TextInputContext) *window.TextInput {
	v.mu.Lock()
	pos := v.emu.CursorPosition()
	cw := v.cellW
	ch := v.cellH
	b := v.lastBounds
	v.mu.Unlock()

	cursorRect := gfx.Rect{
		X:      b.X + 8 + float32(pos.X)*cw,
		Y:      b.Y + 6 + float32(pos.Y)*ch,
		Width:  cw,
		Height: ch,
	}
	if b.Width <= 0 {
		cursorRect = ctx.Bounds
	}

	return &window.TextInput{
		Bounds:             cursorRect,
		FontSize:           defaultTermFontSize,
		MonoFace:           emui.CodeMonoFace(),
		AltSendsEscape:     true,
		HideNativeOverlays: true,
		CopyOverride:       true,
		CopyText:           v.SelectedText,
		Paste: func(text string) bool {
			if text != "" {
				v.WriteInput([]byte(text))
				return true
			}
			return false
		},
		OnEvent: func(ev window.TextEvent) (window.TextState, error) {
			if ev.Text != "" && ev.Kind == window.TextInsert {
				v.WriteInput([]byte(ev.Text))
			}
			return window.TextState{}, nil
		},
	}
}

func (v *View) handlePointer(ev gfx.PointerEvent) gfx.EventResult {
	v.mu.Lock()
	cw := v.cellW
	ch := v.cellH
	b := v.lastBounds
	cols := v.cols
	rows := v.rows
	col := int((ev.X - b.X - 8) / cw)
	row := int((ev.Y - b.Y - 6) / ch)
	if col < 0 {
		col = 0
	} else if col >= cols {
		col = cols - 1
	}
	if row < 0 {
		row = 0
	} else if row >= rows {
		row = rows - 1
	}

	switch ev.Kind {
	case gfx.PointerDown:
		if ev.Button == gfx.PointerButtonPrimary {
			v.selActive = true
			v.selStartCol, v.selStartRow = col, row
			v.selEndCol, v.selEndRow = col, row
			v.mu.Unlock()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	case gfx.PointerMove:
		if v.selActive && ev.Captured {
			v.selEndCol, v.selEndRow = col, row
			v.mu.Unlock()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	case gfx.PointerUp:
		if v.selActive && v.selStartCol == v.selEndCol && v.selStartRow == v.selEndRow {
			v.selActive = false
			v.mu.Unlock()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	}
	v.mu.Unlock()
	return gfx.EventResult{}
}

func (v *View) handleScroll(ev gfx.ScrollEvent) gfx.EventResult {
	v.mu.Lock()
	cur := v.emu.ScrollOffset()
	delta := int(math.Round(float64(-ev.DeltaY / 16.0)))
	if delta == 0 {
		if ev.DeltaY > 0 {
			delta = -3
		} else if ev.DeltaY < 0 {
			delta = 3
		}
	}
	next := cur + delta
	if next < 0 {
		next = 0
	}
	maxOff := v.emu.ScrollbackLen()
	if next > maxOff {
		next = maxOff
	}
	v.emu.SetScrollOffset(next)
	v.mu.Unlock()
	return gfx.EventResult{Handled: true, Repaint: true}
}

// SelectedText returns the currently highlighted terminal grid selection.
func (v *View) SelectedText() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.selActive {
		return ""
	}
	sc, sr, ec, er := v.normalizedSelectionLocked()
	scrollOff := v.emu.ScrollOffset()
	sbLen := v.emu.ScrollbackLen()
	var lines []string
	for r := sr; r <= er; r++ {
		c0, c1 := 0, v.cols-1
		if r == sr {
			c0 = sc
		}
		if r == er {
			c1 = ec
		}
		var b strings.Builder
		for c := c0; c <= c1; c++ {
			cell := v.cellForViewportLocked(c, r, scrollOff, sbLen)
			if cell != nil && cell.Content != "" {
				b.WriteString(cell.Content)
			} else {
				b.WriteByte(' ')
			}
		}
		lines = append(lines, strings.TrimRight(b.String(), " "))
	}
	return strings.Join(lines, "\n")
}

func (v *View) normalizedSelectionLocked() (sc, sr, ec, er int) {
	sc, sr, ec, er = v.selStartCol, v.selStartRow, v.selEndCol, v.selEndRow
	if sr > er || (sr == er && sc > ec) {
		return ec, er, sc, sr
	}
	return sc, sr, ec, er
}

func inSelection(col, row, sc, sr, ec, er int) bool {
	if row < sr || row > er {
		return false
	}
	if sr == er {
		return col >= sc && col <= ec
	}
	if row == sr {
		return col >= sc
	}
	if row == er {
		return col <= ec
	}
	return true
}

func toGFXColor(col color.Color) gfx.Color {
	r, g, b, a := col.RGBA()
	return gfx.Color{
		Red:   float32(r) / 65535.0,
		Green: float32(g) / 65535.0,
		Blue:  float32(b) / 65535.0,
		Alpha: float32(a) / 65535.0,
	}
}
