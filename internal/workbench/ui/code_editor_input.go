package ui

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/text/find"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/codeeditor"
	"github.com/vivaui/viva/window"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/highlight"
)

// codeTabState encapsulates Viva codeeditor.Editor, text.Editor, codeeditor.FindBar,
// and text/find.Session for one open text/code file tab.
// Strict IME hygiene: when editMode is false, editor.Text is nil so read-only file
// viewing never steals OS IME focus from the chat composer.
type codeTabState struct {
	doc               text.Editor
	editor            codeeditor.Editor
	findSession       find.Session
	findBar           codeeditor.FindBar
	findOpen          bool
	editMode          bool
	dragging          bool
	dragAnchor        int
	pendingRevealLine int
	pendingFindFocus  bool
	lastCaretByte     int
	lastValueLen      int

	language        string
	onSave          func()
	wired           bool
	lastFindQuery   string
	lastFindOpts    find.Options
	findBlink       components.CaretBlink
	findScroll      base.InputScroll
	editorTextInput window.TextInput
	findTextInput   window.TextInput
}

func (s *codeTabState) ensureWired() {
	if s.wired {
		return
	}
	s.wired = true
	s.editor.Document = &s.doc
	s.editor.Key = s.handleEditorKey
	s.editor.Pointer = s.handleEditorPointer
	s.findBar.Key = s.handleFindBarKey
	s.findBar.Pointer = s.handleFindBarPointer
	s.findBar.Text = s.handleFindBarText
}

// LoadContent replaces the document text, resets undo history + save point, and
// configures language code-editing options. Must be called on the UI thread.
func (s *codeTabState) LoadContent(content, language string, startEdit bool, revealLine int) {
	s.ensureWired()
	s.language = language
	s.doc.SetCode(codeOptionsForLanguage(language))
	s.doc.ReplaceRange(text.Range{Start: 0, End: s.doc.RuneCount()}, content)
	s.doc.SetSelection(text.Range{Start: 0, End: 0})
	s.doc.ClearHistory()
	s.doc.SetSavePoint()
	s.editMode = startEdit
	s.dragging = false
	s.lastCaretByte = 0
	s.lastValueLen = len(content)
	s.syncTextProvider()
	if revealLine > 0 {
		s.pendingRevealLine = revealLine
	}
	s.findSession.Update(s.doc.String())
}

// SetEditMode switches between read-only viewing (IME disabled) and editable mode.
func (s *codeTabState) SetEditMode(edit bool) {
	s.ensureWired()
	s.editMode = edit
	s.syncTextProvider()
}

func (s *codeTabState) syncTextProvider() {
	if s.editMode {
		s.editor.Text = s.handleEditorText
	} else {
		s.editor.Text = nil
	}
}

func (s *codeTabState) isDirty() bool {
	return !s.doc.AtSavePoint()
}

func (s *codeTabState) markSaved() {
	s.doc.SetSavePoint()
}

func (s *codeTabState) text() string {
	return s.doc.String()
}

func (s *codeTabState) cursorLineCol() (line, col int) {
	val := s.doc.String()
	off := s.doc.ByteOffset(s.doc.Caret())
	if off > len(val) {
		off = len(val)
	}
	prefix := val[:off]
	line = strings.Count(prefix, "\n") + 1
	lastNL := strings.LastIndexByte(prefix, '\n')
	col = len([]rune(prefix[lastNL+1:])) + 1
	return line, col
}

// RevealLine queues or jumps to the 1-based line number in the document.
func (s *codeTabState) RevealLine(line int) {
	if line <= 0 {
		return
	}
	s.pendingRevealLine = line
}

func (s *codeTabState) applyPendingReveal() {
	if s.pendingRevealLine <= 0 {
		return
	}
	line := s.pendingRevealLine
	s.pendingRevealLine = 0
	val := s.doc.String()
	byteOff := lineStartByteOffset(val, line)
	runeIdx := s.doc.RuneIndex(byteOff)
	s.doc.SetSelection(text.Range{Start: runeIdx, End: runeIdx})
	s.editor.Code.Reveal(byteOff)
}

// OpenFind opens the FindBar, seeding the query with the current single-line selection if non-empty.
func (s *codeTabState) OpenFind() {
	s.ensureWired()
	if sel := s.selectedText(); sel != "" && !strings.ContainsAny(sel, "\r\n") {
		s.findSession.Query.ReplaceRange(text.Range{Start: 0, End: s.findSession.Query.RuneCount()}, sel)
	}
	s.findSession.Query.SetSelection(text.Range{Start: 0, End: s.findSession.Query.RuneCount()})
	s.findOpen = true
	s.pendingFindFocus = true
	s.syncFindMatches(true)
}

// CloseFind hides the FindBar and clears active search marks.
func (s *codeTabState) CloseFind() {
	s.findOpen = false
	s.pendingFindFocus = false
	s.editor.Snapshot.Marks = nil
	s.editor.Snapshot.CurrentMark = text.Span{}
}

// ToggleFind toggles FindBar visibility.
func (s *codeTabState) ToggleFind() {
	if s.findOpen {
		s.CloseFind()
		return
	}
	s.OpenFind()
}

func (s *codeTabState) selectedText() string {
	sel := s.doc.Selection()
	if sel.Start >= sel.End {
		return ""
	}
	val := s.doc.String()
	start := s.doc.ByteOffset(sel.Start)
	end := s.doc.ByteOffset(sel.End)
	if start < 0 || end > len(val) || start >= end {
		return ""
	}
	return val[start:end]
}

// selectedLineRange returns the 1-based inclusive line range covered by the current
// selection (or caret line when collapsed), along with up to 4 trimmed lines of code.
// When a multi-character selection ends at column 0 of the following line, endLine is
// clamped back by 1 so full-line selections do not bleed into the next line.
func (s *codeTabState) selectedLineRange() (startLine, endLine int, snippet string) {
	val := s.doc.String()
	if val == "" {
		return 1, 1, ""
	}
	sel := s.doc.Selection()
	selStart, selEnd := sel.Start, sel.End
	if selStart > selEnd {
		selStart, selEnd = selEnd, selStart
	}
	startByte := min(max(s.doc.ByteOffset(selStart), 0), len(val))
	endByte := min(max(s.doc.ByteOffset(selEnd), 0), len(val))

	startLine = strings.Count(val[:startByte], "\n") + 1
	if startByte == endByte {
		endLine = startLine
	} else {
		effectiveEnd := endByte
		if effectiveEnd > startByte && val[effectiveEnd-1] == '\n' {
			effectiveEnd--
		}
		endLine = strings.Count(val[:effectiveEnd], "\n") + 1
		if endLine < startLine {
			endLine = startLine
		}
	}
	return startLine, endLine, extractCodeSnippet(val, startLine, endLine)
}

func (s *codeTabState) syncFindMatches(forceSeek bool) {
	if !s.findOpen {
		return
	}
	query := s.findSession.Query.String()
	opts := s.findSession.Options
	queryOrOptsChanged := query != s.lastFindQuery || opts != s.lastFindOpts
	s.lastFindQuery = query
	s.lastFindOpts = opts

	s.findSession.Update(s.doc.String())
	if (forceSeek || queryOrOptsChanged) && !s.findSession.Empty() && s.findSession.Err() == nil {
		if s.findSession.Seek(&s.doc) {
			s.revealCurrentSelection()
		}
	}
}

func (s *codeTabState) stepFind(forward bool) {
	s.findSession.Update(s.doc.String())
	if s.findSession.Empty() || s.findSession.Err() != nil {
		return
	}
	if s.findSession.Step(&s.doc, forward) {
		s.revealCurrentSelection()
	}
}

func (s *codeTabState) revealCurrentSelection() {
	sel := s.doc.Selection()
	s.editor.Code.Reveal(s.doc.ByteOffset(sel.Start))
}

func (s *codeTabState) handleEditorText(ctx window.TextInputContext) *window.TextInput {
	if !s.editMode {
		return nil
	}
	bounds := ctx.TextBounds
	if caretRect, ok := s.editor.Code.CaretBounds(); ok {
		bounds = caretRect
	} else if bounds.Width <= 0 || bounds.Height <= 0 {
		bounds = ctx.Bounds
	}
	s.editorTextInput = window.TextInput{
		Editor:             &s.doc,
		Bounds:             bounds,
		FontSize:           11.5,
		MonoFace:           emui.CodeMonoFace(),
		HideNativeOverlays: true,
	}
	return &s.editorTextInput
}

func (s *codeTabState) handleEditorPointer(ev gfx.PointerEvent) gfx.EventResult {
	switch ev.Kind {
	case gfx.PointerDown:
		if ev.Button != gfx.PointerButtonPrimary {
			return gfx.EventResult{}
		}
		off, ok := s.editor.Code.OffsetAt(gfx.Point{X: ev.X, Y: ev.Y})
		if !ok {
			return gfx.EventResult{}
		}
		runeIdx := s.doc.RuneIndex(off)
		s.applyPointerDownSelection(runeIdx, ev.ClickCount, ev.Modifiers&gfx.ModifierShift != 0)
		return gfx.EventResult{Handled: true, Repaint: true, Focus: ev.Target}
	case gfx.PointerMove:
		if !s.dragging {
			return gfx.EventResult{}
		}
		off, ok := s.editor.Code.OffsetAt(gfx.Point{X: ev.X, Y: ev.Y})
		if !ok {
			return gfx.EventResult{}
		}
		runeIdx := s.doc.RuneIndex(off)
		s.doc.SetSelection(text.Range{Start: s.dragAnchor, End: runeIdx})
		s.editor.Code.Reveal(off)
		return gfx.EventResult{Handled: true, Repaint: true}
	case gfx.PointerUp:
		if !s.dragging {
			return gfx.EventResult{}
		}
		s.dragging = false
		return gfx.EventResult{Handled: true}
	case gfx.PointerExit:
		if s.dragging && !ev.Captured {
			s.dragging = false
		}
		return gfx.EventResult{}
	default:
		return gfx.EventResult{}
	}
}

func (s *codeTabState) applyPointerDownSelection(runeIdx, clicks int, shift bool) {
	switch {
	case shift:
		s.doc.MoveTo(runeIdx, true)
		s.dragging = true
	case clicks >= 3:
		r := text.LineRange(s.doc.String(), runeIdx)
		s.doc.SetSelection(r)
		s.dragAnchor = r.Start
		s.dragging = false
	case clicks == 2:
		r := text.WordRange(s.doc.String(), runeIdx)
		s.doc.SetSelection(r)
		s.dragAnchor = r.Start
		s.dragging = false
	default:
		s.doc.SetSelection(text.Range{Start: runeIdx, End: runeIdx})
		s.dragAnchor = runeIdx
		s.dragging = true
	}
}

func (s *codeTabState) handleEditorKey(ev gfx.KeyEvent) gfx.EventResult {
	if ev.Release {
		return gfx.EventResult{}
	}
	if res, handled := s.handleSharedShortcutKey(ev); handled {
		return res
	}
	if !s.editMode {
		if res, handled := s.handleReadOnlyKey(ev); handled {
			return res
		}
	} else if cmd, ok := components.CodeEditorCommandForKey(ev); ok && cmd.Apply(&s.doc) {
		s.editor.Code.Reveal(s.doc.ByteOffset(s.doc.Caret()))
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	return s.handleMovementKey(ev)
}

func isPrimaryLetter(ev gfx.KeyEvent, lower byte) bool {
	primary := ev.Modifiers&(gfx.ModifierControl|gfx.ModifierMeta) != 0
	shift := ev.Modifiers&gfx.ModifierShift != 0
	alt := ev.Modifiers&gfx.ModifierAlt != 0
	if !primary || alt || shift {
		return false
	}
	upper := lower - 'a' + 'A'
	if ev.Key == gfx.Key(lower) || ev.Key == gfx.Key(upper) {
		return true
	}
	return strings.EqualFold(ev.Text, string(lower))
}

func isPrimaryShiftLetter(ev gfx.KeyEvent, lower byte) bool {
	primary := ev.Modifiers&(gfx.ModifierControl|gfx.ModifierMeta) != 0
	shift := ev.Modifiers&gfx.ModifierShift != 0
	alt := ev.Modifiers&gfx.ModifierAlt != 0
	if !primary || !shift || alt {
		return false
	}
	upper := lower - 'a' + 'A'
	if ev.Key == gfx.Key(lower) || ev.Key == gfx.Key(upper) {
		return true
	}
	return strings.EqualFold(ev.Text, string(lower))
}

func (s *codeTabState) handleSharedShortcutKey(ev gfx.KeyEvent) (gfx.EventResult, bool) {
	if isPrimaryLetter(ev, 's') {
		if s.onSave != nil {
			s.onSave()
		}
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if isPrimaryLetter(ev, 'f') {
		s.OpenFind()
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if cmd, ok := components.FindBarCommandForKey(ev, false); ok {
		switch cmd {
		case components.FindBarOpen, components.FindBarOpenReplace:
			s.OpenFind()
			return gfx.EventResult{Handled: true, Repaint: true}, true
		case components.FindBarNext:
			if s.findOpen {
				s.stepFind(true)
				return gfx.EventResult{Handled: true, Repaint: true}, true
			}
		case components.FindBarPrevious:
			if s.findOpen {
				s.stepFind(false)
				return gfx.EventResult{Handled: true, Repaint: true}, true
			}
		}
	}
	if ev.Key == gfx.KeyEscape && s.findOpen {
		s.CloseFind()
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

func (s *codeTabState) handleReadOnlyKey(ev gfx.KeyEvent) (gfx.EventResult, bool) {
	if isPrimaryLetter(ev, 'a') {
		s.doc.SetSelection(text.Range{Start: 0, End: s.doc.RuneCount()})
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if isPrimaryLetter(ev, 'c') {
		sel := s.selectedText()
		return gfx.EventResult{Handled: true, ClipboardText: sel}, true
	}

	primary := ev.Modifiers&(gfx.ModifierControl|gfx.ModifierMeta) != 0
	shift := ev.Modifiers&gfx.ModifierShift != 0
	alt := ev.Modifiers&gfx.ModifierAlt != 0
	switch ev.Key {
	case gfx.KeyLeft:
		if primary || alt {
			s.doc.MoveWord(false, shift)
		} else {
			s.doc.MoveLeft(shift)
		}
		s.editor.Code.Reveal(s.doc.ByteOffset(s.doc.Caret()))
		return gfx.EventResult{Handled: true, Repaint: true}, true
	case gfx.KeyRight:
		if primary || alt {
			s.doc.MoveWord(true, shift)
		} else {
			s.doc.MoveRight(shift)
		}
		s.editor.Code.Reveal(s.doc.ByteOffset(s.doc.Caret()))
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

func (s *codeTabState) handleMovementKey(ev gfx.KeyEvent) gfx.EventResult {
	move, extend := components.TextareaMovementForKey(ev.Key, ev.Modifiers)
	if move == components.TextareaMoveNone {
		return gfx.EventResult{}
	}
	val := s.doc.String()
	to := s.editor.Code.Move(val, s.doc.ByteOffset(s.doc.Caret()), move)
	s.doc.MoveTo(s.doc.RuneIndex(to), extend)
	s.editor.Code.Reveal(to)
	return gfx.EventResult{Handled: true, Repaint: true}
}

func (s *codeTabState) handleFindBarText(ctx window.TextInputContext) *window.TextInput {
	if !s.findOpen {
		return nil
	}
	if ctx.ID == s.findBar.Parts().At(codeeditor.PartFind) {
		bounds := ctx.TextBounds
		if bounds.Width <= 0 || bounds.Height <= 0 {
			bounds = ctx.Bounds
		}
		s.findTextInput = window.TextInput{
			Editor:             &s.findSession.Query,
			Bounds:             bounds,
			FontSize:           11.5,
			HideNativeOverlays: true,
		}
		return &s.findTextInput
	}
	return nil
}

func (s *codeTabState) handleFindBarKey(ev gfx.KeyEvent) gfx.EventResult {
	if ev.Release {
		return gfx.EventResult{}
	}
	if isPrimaryLetter(ev, 's') {
		if s.onSave != nil {
			s.onSave()
		}
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if isPrimaryLetter(ev, 'f') {
		s.findSession.Query.SetSelection(text.Range{Start: 0, End: s.findSession.Query.RuneCount()})
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	cmd, ok := components.FindBarCommandForKey(ev, true)
	if !ok {
		return gfx.EventResult{}
	}
	switch cmd {
	case components.FindBarOpen, components.FindBarOpenReplace:
		s.findSession.Query.SetSelection(text.Range{Start: 0, End: s.findSession.Query.RuneCount()})
		return gfx.EventResult{Handled: true, Repaint: true}
	case components.FindBarNext:
		s.stepFind(true)
		return gfx.EventResult{Handled: true, Repaint: true}
	case components.FindBarPrevious:
		s.stepFind(false)
		return gfx.EventResult{Handled: true, Repaint: true}
	case components.FindBarCloseCommand:
		s.CloseFind()
		return gfx.EventResult{Handled: true, Repaint: true}
	default:
		return gfx.EventResult{}
	}
}

func (s *codeTabState) handleFindBarPointer(ev gfx.PointerEvent) gfx.EventResult {
	part, ok := ev.Target.In(s.findBar.Parts())
	if !ok {
		return gfx.EventResult{}
	}
	if ev.Button != gfx.PointerButtonPrimary {
		return gfx.EventResult{}
	}
	if part == codeeditor.PartFind {
		if ev.Kind == gfx.PointerDown {
			return gfx.EventResult{Handled: true, Repaint: true, Focus: ev.Target}
		}
		return gfx.EventResult{}
	}
	if ev.Kind == gfx.PointerDown {
		return gfx.EventResult{Handled: true}
	}
	if ev.Kind != gfx.PointerUp {
		return gfx.EventResult{}
	}
	switch part {
	case codeeditor.PartPrevious:
		s.stepFind(false)
	case codeeditor.PartNext:
		s.stepFind(true)
	case codeeditor.PartClose:
		s.CloseFind()
	case codeeditor.PartMatchCase:
		s.findSession.Options.CaseSensitive = !s.findSession.Options.CaseSensitive
		s.syncFindMatches(true)
	case codeeditor.PartWholeWord:
		s.findSession.Options.WholeWord = !s.findSession.Options.WholeWord
		s.syncFindMatches(true)
	case codeeditor.PartRegexp:
		s.findSession.Options.Regexp = !s.findSession.Options.Regexp
		s.syncFindMatches(true)
	default:
		return gfx.EventResult{}
	}
	return gfx.EventResult{Handled: true, Repaint: true}
}

// Render paints the optional FindBar and the main codeeditor.View inside a growable column.
func (s *codeTabState) Render(pal emui.EmberPalette, sp StudioPalette, label string) {
	s.ensureWired()
	s.syncTextProvider()
	s.applyPendingReveal()
	s.syncFindMatches(false)

	curCaret := s.doc.ByteOffset(s.doc.Caret())
	curLen := len(s.doc.String())
	if s.editMode && (curCaret != s.lastCaretByte || curLen != s.lastValueLen) {
		s.editor.Code.Reveal(curCaret)
	}
	s.lastCaretByte = curCaret
	s.lastValueLen = curLen

	var marks []text.Span
	var currentMark text.Span
	if s.findOpen {
		marks = s.findSession.Matches()
		if cur, _ := s.findSession.Position(&s.doc); cur >= 1 && cur <= len(marks) {
			currentMark = marks[cur-1]
		}
	}

	s.editor.Document = &s.doc
	s.editor.Snapshot = components.CodeEditorSnapshot{
		Language:              s.language,
		Highlight:             highlight.CodeDiffHighlighter(pal),
		FontSize:              11.5,
		MonoFace:              emui.CodeMonoFace(),
		TabWidth:              4,
		LineNumbers:           true,
		CurrentLine:           true,
		MatchBrackets:         true,
		ReadOnly:              !s.editMode,
		ShowCaret:             s.editMode,
		Marks:                 marks,
		CurrentMark:           currentMark,
		ScrollbarID:           codeeditor.Shown,
		HorizontalScrollbarID: codeeditor.Shown,
	}

	ui.Column().Grow(1).FillWidth().Background(sp.BgCode).Children(func() {
		if s.findOpen {
			s.renderFindBar(sp)
		}
		codeeditor.View(label, &s.editor).Grow(1).FillWidth()
	})
}

func (s *codeTabState) renderFindBar(sp StudioPalette) {
	queryStr := s.findSession.Query.String()
	sel := s.findSession.Query.Selection()
	findID := s.findBar.Parts().At(codeeditor.PartFind)
	focused := false
	if canvas := ui.Canvas(); canvas != nil && !findID.IsZero() {
		focused = canvas.Focused() == findID
	}

	findInput := components.InputSnapshot{
		ID:             codeeditor.Shown,
		Label:          "查找内容",
		Value:          queryStr,
		Placeholder:    "查找…",
		Focused:        focused,
		HideEditorText: true,
		ShowCaret:      focused && sel.Start == sel.End,
		Caret:          s.findSession.Query.ByteOffset(s.findSession.Query.Caret()),
		SelectionStart: s.findSession.Query.ByteOffset(sel.Start),
		SelectionEnd:   s.findSession.Query.ByteOffset(sel.End),
		Blink:          &s.findBlink,
		Scroll:         &s.findScroll,
	}
	if comp, ok := s.findSession.Query.Composition(); ok {
		findInput.CompositionStart = s.findSession.Query.ByteOffset(comp.Start)
		findInput.CompositionEnd = s.findSession.Query.ByteOffset(comp.End)
	}

	status, noResults, disabled := s.findStatus()
	s.findBar.Snapshot = components.FindBarSnapshot{
		Find:        findInput,
		PreviousID:  codeeditor.Shown,
		NextID:      codeeditor.Shown,
		CloseID:     codeeditor.Shown,
		MatchCaseID: codeeditor.Shown,
		WholeWordID: codeeditor.Shown,
		RegexpID:    codeeditor.Shown,
		MatchCase:   s.findSession.Options.CaseSensitive,
		WholeWord:   s.findSession.Options.WholeWord,
		Regexp:      s.findSession.Options.Regexp,
		Status:      status,
		NoResults:   noResults,
		Disabled:    disabled,
		Labels: components.FindBarLabels{
			Previous:  "上一个匹配",
			Next:      "下一个匹配",
			Close:     "关闭查找",
			MatchCase: "区分大小写",
			WholeWord: "全词匹配",
			Regexp:    "正则表达式",
		},
	}

	ui.Row().FillWidth().PadX(8).PadY(6).Background(sp.BgSidebar).Children(func() {
		codeeditor.FindBarView("文件内查找", &s.findBar).FillWidth()
	})
	ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)

	if s.pendingFindFocus {
		if canvas := ui.Canvas(); canvas != nil {
			if targetID := s.findBar.Parts().At(codeeditor.PartFind); !targetID.IsZero() {
				canvas.RequestFocusOnce(targetID)
				s.pendingFindFocus = false
			}
		}
	}
}

func (s *codeTabState) findStatus() (status string, noResults, disabled bool) {
	if s.findSession.Err() != nil {
		return "正则错误", true, true
	}
	if s.findSession.Empty() {
		return "", false, true
	}
	cur, total := s.findSession.Position(&s.doc)
	if total == 0 {
		return "无结果", true, true
	}
	suffix := ""
	if s.findSession.Truncated() {
		suffix = "+"
	}
	return fmt.Sprintf("%d/%d%s", cur, total, suffix), false, false
}

func lineStartByteOffset(content string, line int) int {
	if line <= 1 || content == "" {
		return 0
	}
	current := 1
	for i := 0; i < len(content); i++ {
		if content[i] == '\n' {
			current++
			if current == line {
				return i + 1
			}
		}
	}
	return len(content)
}

func codeOptionsForLanguage(language string) text.CodeOptions {
	lower := strings.ToLower(language)
	opts := text.CodeOptions{
		TabWidth:    4,
		AutoIndent:  true,
		AutoClose:   true,
		IndentAfter: "{[(",
		LineComment: "//",
	}
	switch {
	case strings.HasSuffix(lower, ".go"):
		opts.HardTabs = true
	case strings.HasSuffix(lower, ".py"), strings.HasSuffix(lower, ".yml"),
		strings.HasSuffix(lower, ".yaml"), strings.HasSuffix(lower, ".toml"),
		strings.HasSuffix(lower, ".sh"), strings.HasSuffix(lower, ".bash"),
		strings.HasSuffix(lower, ".rb"), lower == "makefile", lower == "dockerfile":
		opts.IndentAfter = "{[(:"
		opts.LineComment = "#"
		if lower == "makefile" {
			opts.HardTabs = true
		}
	case strings.HasSuffix(lower, ".sql"), strings.HasSuffix(lower, ".lua"):
		opts.LineComment = "--"
	case strings.HasSuffix(lower, ".json"), strings.HasSuffix(lower, ".md"),
		strings.HasSuffix(lower, ".markdown"), strings.HasSuffix(lower, ".txt"):
		opts.LineComment = ""
	}
	return opts
}
