package ui

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/worktree"
)

const searchDebounceDelay = 120 * time.Millisecond

type searchAsyncPayload struct {
	seq     uint64
	gen     uint64
	workDir string
	result  worktree.SearchResult
	errText string
}

// SearchPanelState owns debounced, cancellable workspace full-text search inside
// Studio's right inspector panel.
type SearchPanelState struct {
	mu            sync.Mutex
	workDir       string
	generation    uint64
	searchSeq     uint64
	cancel        context.CancelFunc
	debounceTimer *time.Timer
	searching     bool
	errText       string
	result        worktree.SearchResult
	pendingResult *searchAsyncPayload

	// UI-thread fields only (never read or written from background goroutines).
	query          string
	pathFilter     string
	showPathFilter bool
	caseSensitive  bool
	useRegexp      bool
	lastQuery      string
	lastPathFilter string
	lastCase       bool
	lastRegexp     bool
	collapsedFiles map[string]bool
	pendingFocus   bool
	needsRefresh   bool
	queryFieldID   gfx.ID
	onOpenMatch    func(relPath string, line int)
}

// NewSearchPanelState creates a workspace full-text search panel state.
func NewSearchPanelState(onOpenMatch func(relPath string, line int)) *SearchPanelState {
	return &SearchPanelState{
		collapsedFiles: make(map[string]bool),
		onOpenMatch:    onOpenMatch,
	}
}

// SetWorkDir switches the searched workspace root, cancels any in-flight search,
// resets results, and marks a deferred refresh to run when the Search tab is next rendered.
func (s *SearchPanelState) SetWorkDir(workDir string, onUpdated func()) {
	clean := strings.TrimSpace(workDir)
	s.mu.Lock()
	if s.workDir == clean {
		s.mu.Unlock()
		return
	}
	s.stopTimersAndCancelLocked()
	s.generation++
	s.searchSeq++
	s.workDir = clean
	s.searching = false
	s.errText = ""
	s.result = worktree.SearchResult{}
	s.pendingResult = nil
	s.mu.Unlock()

	s.collapsedFiles = make(map[string]bool)
	s.syncLastInputs()
	s.needsRefresh = clean != "" && strings.TrimSpace(s.query) != ""
	if onUpdated != nil {
		onUpdated()
	}
}

// RequestFocus schedules focus onto the main search query input on the next Render frame.
func (s *SearchPanelState) RequestFocus() {
	s.pendingFocus = true
}

// SearchNow immediately cancels any pending timer or active search and runs the current query.
func (s *SearchPanelState) SearchNow(onUpdated func()) {
	s.needsRefresh = false
	opts := s.currentSearchOptions()
	s.syncLastInputs()
	if strings.TrimSpace(opts.Query) == "" {
		s.clearResults(onUpdated)
		return
	}
	s.collapsedFiles = make(map[string]bool)
	s.launchSearch(opts, 0, onUpdated)
}

// Close cancels any debounce timer and in-flight search context.
func (s *SearchPanelState) Close() {
	s.mu.Lock()
	s.stopTimersAndCancelLocked()
	s.generation++
	s.searchSeq++
	s.searching = false
	s.pendingResult = nil
	s.mu.Unlock()
}

func (s *SearchPanelState) stopTimersAndCancelLocked() {
	if s.debounceTimer != nil {
		s.debounceTimer.Stop()
		s.debounceTimer = nil
	}
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
}

func (s *SearchPanelState) currentSearchOptions() worktree.SearchOptions {
	return worktree.SearchOptions{
		Query:         s.query,
		CaseSensitive: s.caseSensitive,
		Regexp:        s.useRegexp,
		PathFilter:    s.pathFilter,
	}
}

func (s *SearchPanelState) syncLastInputs() {
	s.lastQuery = s.query
	s.lastPathFilter = s.pathFilter
	s.lastCase = s.caseSensitive
	s.lastRegexp = s.useRegexp
}

func (s *SearchPanelState) clearResults(onUpdated func()) {
	s.needsRefresh = false
	s.mu.Lock()
	s.stopTimersAndCancelLocked()
	s.searchSeq++
	s.searching = false
	s.errText = ""
	s.result = worktree.SearchResult{}
	s.pendingResult = nil
	s.mu.Unlock()
	s.collapsedFiles = make(map[string]bool)
	if onUpdated != nil {
		onUpdated()
	}
}

func (s *SearchPanelState) launchSearch(opts worktree.SearchOptions, delay time.Duration, onUpdated func()) {
	s.mu.Lock()
	s.stopTimersAndCancelLocked()
	s.searchSeq++
	seq := s.searchSeq
	gen := s.generation
	workDir := s.workDir
	if workDir == "" {
		s.searching = false
		s.errText = ""
		s.result = worktree.SearchResult{}
		s.pendingResult = nil
		s.mu.Unlock()
		return
	}
	s.searching = true
	s.errText = ""
	s.pendingResult = nil
	if delay > 0 {
		s.debounceTimer = time.AfterFunc(delay, func() {
			s.runSearchWorker(gen, seq, workDir, opts, onUpdated)
		})
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	go s.runSearchWorker(gen, seq, workDir, opts, onUpdated)
}

func (s *SearchPanelState) runSearchWorker(
	gen uint64,
	seq uint64,
	workDir string,
	opts worktree.SearchOptions,
	onUpdated func(),
) {
	s.mu.Lock()
	if s.generation != gen || s.searchSeq != seq || s.workDir != workDir {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.debounceTimer = nil
	s.mu.Unlock()

	res, err := worktree.SearchWorkspace(ctx, workDir, opts)
	cancel()
	if errors.Is(err, context.Canceled) {
		return
	}

	payload := &searchAsyncPayload{
		seq:     seq,
		gen:     gen,
		workDir: workDir,
		result:  res,
	}
	if err != nil {
		payload.errText = err.Error()
		payload.result = worktree.SearchResult{}
	}

	s.mu.Lock()
	applied := s.generation == gen && s.searchSeq == seq && s.workDir == workDir
	if applied {
		s.cancel = nil
		s.pendingResult = payload
	}
	s.mu.Unlock()

	if applied && onUpdated != nil {
		onUpdated()
	}
}

func (s *SearchPanelState) consumePendingResult() (workDir string, searching bool, errText string, res worktree.SearchResult) {
	s.mu.Lock()
	if p := s.pendingResult; p != nil {
		s.pendingResult = nil
		if p.gen == s.generation && p.seq == s.searchSeq && p.workDir == s.workDir {
			s.searching = false
			s.errText = p.errText
			s.result = p.result
		}
	}
	workDir = s.workDir
	searching = s.searching
	errText = s.errText
	res = s.result
	s.mu.Unlock()
	return workDir, searching, errText, res
}

func (s *SearchPanelState) syncReactiveSearch(onUpdated func()) {
	changed := s.query != s.lastQuery ||
		s.pathFilter != s.lastPathFilter ||
		s.caseSensitive != s.lastCase ||
		s.useRegexp != s.lastRegexp
	if !changed {
		return
	}
	s.syncLastInputs()
	if strings.TrimSpace(s.query) == "" {
		s.clearResults(nil)
		return
	}
	s.collapsedFiles = make(map[string]bool)
	s.launchSearch(s.currentSearchOptions(), searchDebounceDelay, onUpdated)
}

// Render paints the workspace full-text search toolbar, status strip, and file-grouped matches.
func (s *SearchPanelState) Render(pal emui.EmberPalette, onUpdated func()) {
	workDir, searching, errText, res := s.consumePendingResult()
	sp := StudioPaletteFor(pal)

	ui.Column().Fill().Background(sp.BgSidebar).Children(func() {
		if workDir == "" {
			ui.Column().Grow(1).FillWidth().Center().Pad(16).Children(func() {
				ui.Text("选择项目或开始会话后搜索代码").FontSize(11.5).Color(pal.TextMuted)
			})
			return
		}

		if s.needsRefresh {
			s.needsRefresh = false
			s.syncLastInputs()
			if strings.TrimSpace(s.query) != "" {
				s.collapsedFiles = make(map[string]bool)
				s.launchSearch(s.currentSearchOptions(), 0, onUpdated)
			}
		}

		s.renderSearchToolbar(sp, onUpdated)
		if s.showPathFilter || strings.TrimSpace(s.pathFilter) != "" {
			s.renderPathFilterRow(sp, onUpdated)
		}

		s.syncReactiveSearch(onUpdated)
		s.mu.Lock()
		searching = s.searching
		errText = s.errText
		res = s.result
		s.mu.Unlock()

		ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
		s.renderSearchBody(pal, sp, searching, errText, res)
	})
}

func (s *SearchPanelState) renderSearchToolbar(sp StudioPalette, onUpdated func()) {
	ui.Row().FillWidth().PadX(8).PadY(6).Items(ui.Center).Gap(4).Children(func() {
		ui.Icon(emui.IconSearch).Size(12.5, 12.5).Color(sp.Ink3)
		s.queryFieldID = ui.ID()
		queryField := ui.TextField(&s.query, "全局代码搜索", "搜索代码内容…", ui.WithID(s.queryFieldID)).Grow(1).FontSize(11.5)
		if queryField.Submitted() {
			s.SearchNow(onUpdated)
		}
		if s.pendingFocus && !s.queryFieldID.IsZero() {
			if canvas := ui.Canvas(); canvas != nil {
				canvas.RequestFocusOnce(s.queryFieldID)
				s.pendingFocus = false
			}
		}

		if s.query != "" {
			clearBtn := ui.Row().Size(20, 20).Center().Radius(5).
				Hit(ui.ID(), "清除搜索内容").
				Tooltip("清除搜索").
				Hover(ui.Look{}.Background(sp.BgHover))
			clearBtn.Children(func() {
				ui.Icon(emui.IconClose).Size(10, 10).Color(sp.Ink3)
			})
			if clearBtn.Clicked() {
				s.query = ""
			}
		}

		if searchTogglePill(sp, "Aa", "搜索区分大小写", "区分大小写", s.caseSensitive).Clicked() {
			s.caseSensitive = !s.caseSensitive
		}
		if searchTogglePill(sp, ".*", "搜索正则表达式", "使用正则表达式", s.useRegexp).Clicked() {
			s.useRegexp = !s.useRegexp
		}
		filterActive := s.showPathFilter || strings.TrimSpace(s.pathFilter) != ""
		filterBtn := ui.Row().Size(22, 22).Center().Radius(5).
			Hit(ui.ID(), "切换路径过滤").
			Tooltip("切换路径过滤").
			Hover(ui.Look{}.Background(sp.BgHover))
		if filterActive {
			filterBtn.Background(sp.BgActive)
		}
		filterBtn.Children(func() {
			icCol := sp.Ink3
			if filterActive {
				icCol = sp.Ink1
			}
			ui.Icon(emui.IconSliders).Size(11.5, 11.5).Color(icCol)
		})
		if filterBtn.Clicked() {
			s.showPathFilter = !s.showPathFilter
		}
	})
}

func searchTogglePill(sp StudioPalette, textLabel, hitLabel, tip string, active bool) ui.Box {
	fg := sp.Ink3
	if active {
		fg = sp.Ink1
	}
	btn := ui.Row().Height(22).PadX(5).Center().Radius(5).
		Hit(ui.ID(), hitLabel).
		Tooltip(tip).
		Hover(ui.Look{}.Background(sp.BgHover))
	if active {
		btn.Background(sp.BgActive)
	}
	btn.Children(func() {
		ui.Text(textLabel).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Weight(gfx.WeightMedium).Color(fg)
	})
	return btn
}

func (s *SearchPanelState) renderPathFilterRow(sp StudioPalette, onUpdated func()) {
	ui.Row().FillWidth().PadX(8).PadBottom(6).Items(ui.Center).Gap(4).Children(func() {
		filterField := ui.TextField(&s.pathFilter, "搜索路径过滤", "路径过滤（如 *.go, internal/, !*_test.go）").Grow(1).FontSize(11)
		if filterField.Submitted() {
			s.SearchNow(onUpdated)
		}
		if s.pathFilter != "" {
			clearBtn := ui.Row().Size(20, 20).Center().Radius(5).
				Hit(ui.ID(), "清除路径过滤").
				Tooltip("清除路径过滤").
				Hover(ui.Look{}.Background(sp.BgHover))
			clearBtn.Children(func() {
				ui.Icon(emui.IconClose).Size(10, 10).Color(sp.Ink3)
			})
			if clearBtn.Clicked() {
				s.pathFilter = ""
			}
		}
	})
}

func (s *SearchPanelState) renderSearchBody(
	pal emui.EmberPalette,
	sp StudioPalette,
	searching bool,
	errText string,
	res worktree.SearchResult,
) {
	if errText != "" {
		ui.Column().FillWidth().Pad(8).Children(func() {
			emui.FeedbackBanner(pal, false, errText, func() {
				s.mu.Lock()
				s.errText = ""
				s.mu.Unlock()
			})
		})
	}

	if strings.TrimSpace(s.query) == "" {
		ui.Column().Grow(1).FillWidth().Center().Pad(16).Children(func() {
			ui.Text("输入关键词在当前工作区全文搜索").FontSize(11.5).Color(pal.TextMuted)
		})
		return
	}

	if errText == "" {
		s.renderStatusStrip(sp, searching, res)
		ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
	}

	if errText != "" {
		ui.Column().Grow(1).FillWidth()
		return
	}
	if !searching && len(res.Files) == 0 {
		ui.Column().Grow(1).FillWidth().Center().Pad(16).Children(func() {
			ui.Text("未找到匹配内容").FontSize(11.5).Color(pal.TextMuted)
		})
		return
	}

	ui.Scroll().Grow(1).FillWidth().Children(func() {
		ui.Column().FillWidth().PadX(6).PadY(4).Gap(2).Children(func() {
			for _, grp := range res.Files {
				s.renderFileGroup(sp, grp)
			}
		})
	})
}

func (s *SearchPanelState) renderStatusStrip(sp StudioPalette, searching bool, res worktree.SearchResult) {
	status := "搜索中…"
	if !searching {
		status = fmt.Sprintf("找到 %d 处匹配 · %d 个文件", res.TotalMatches, len(res.Files))
		if res.Truncated {
			status += "（结果已截断）"
		}
	}
	ui.Row().FillWidth().Height(24).PadX(10).Items(ui.Center).Background(sp.BgSidebar).Children(func() {
		ui.Text(status).FontSize(10.5).Color(sp.Ink3).Ellipsis()
	})
}

func (s *SearchPanelState) renderFileGroup(sp StudioPalette, grp worktree.SearchFileGroup) {
	collapsed := s.collapsedFiles[grp.RelPath]
	chev := emui.IconChevronDown
	if collapsed {
		chev = emui.IconChevronRight
	}
	baseName := path.Base(grp.RelPath)
	parentDir := path.Dir(grp.RelPath)

	hdr := ui.Row().FillWidth().Height(26).PadX(6).Radius(6).Items(ui.Center).Justify(ui.Between).Gap(6).
		Hit(ui.ID(), "搜索文件分组 "+grp.RelPath).
		Hover(ui.Look{}.Background(sp.BgHover))
	hdr.Children(func() {
		ui.Row().Grow(1).Items(ui.Center).Gap(5).Children(func() {
			ui.Icon(chev).Size(11, 11).Color(sp.Ink3)
			ui.Text(baseName).Shrink(0).FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.Ink1)
			if parentDir != "." && parentDir != "" {
				ui.Text(parentDir).Grow(1).FontSize(10.5).Color(sp.Ink3).Ellipsis()
			}
		})
		ui.Row().Shrink(0).Height(18).PadX(6).Center().Radius(9).Background(sp.BgPill).Children(func() {
			ui.Text(fmt.Sprintf("%d", len(grp.Matches))).FontSize(10).MonoFace(emui.CodeMonoFace()).Color(sp.Ink3)
		})
	})
	if hdr.Clicked() {
		s.collapsedFiles[grp.RelPath] = !collapsed
	}

	if collapsed {
		return
	}
	for _, m := range grp.Matches {
		s.renderMatchRow(sp, m)
	}
}

func (s *SearchPanelState) renderMatchRow(sp StudioPalette, m worktree.SearchMatch) {
	row := ui.Row().FillWidth().Height(24).PadLeft(22).PadRight(6).Radius(5).Items(ui.Center).Gap(8).
		Hit(ui.ID(), fmt.Sprintf("搜索结果 %s:%d", m.RelPath, m.Line)).
		Hover(ui.Look{}.Background(sp.BgHover))
	row.Children(func() {
		ui.Row().Width(34).Shrink(0).Justify(ui.End).Items(ui.Center).Children(func() {
			ui.Text(fmt.Sprintf("%d", m.Line)).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink3)
		})
		renderHighlightedSearchSnippet(sp, m)
	})
	if row.Clicked() && s.onOpenMatch != nil {
		s.onOpenMatch(m.RelPath, m.Line)
	}
}

const (
	searchSnippetMaxPrefixRunes  = 22
	searchSnippetKeepPrefixRunes = 20
)

func trimSearchSnippetPrefix(prefix string) string {
	if utf8.RuneCountInString(prefix) <= searchSnippetMaxPrefixRunes {
		return prefix
	}
	runes := []rune(prefix)
	return "…" + string(runes[len(runes)-searchSnippetKeepPrefixRunes:])
}

func renderHighlightedSearchSnippet(sp StudioPalette, m worktree.SearchMatch) {
	line := m.LineText
	hasHighlight := m.MatchStart >= 0 && m.MatchEnd > m.MatchStart && m.MatchEnd <= len(line)
	if !hasHighlight {
		ui.Text(line).Grow(1).FontSize(11).MonoFace(emui.CodeMonoFace()).Color(sp.Ink2).Ellipsis()
		return
	}
	prefix := trimSearchSnippetPrefix(line[:m.MatchStart])
	matched := line[m.MatchStart:m.MatchEnd]
	suffix := line[m.MatchEnd:]
	ui.Row().Grow(1).Items(ui.Center).Clip().Children(func() {
		if prefix != "" {
			ui.Text(prefix).Shrink(0).FontSize(11).MonoFace(emui.CodeMonoFace()).Color(sp.Ink2)
		}
		ui.Row().Shrink(0).Radius(3).PadX(1).Background(sp.TintAmber).Children(func() {
			ui.Text(matched).FontSize(11).MonoFace(emui.CodeMonoFace()).Weight(gfx.WeightSemibold).Color(sp.AccAmber)
		})
		if suffix != "" {
			ui.Text(suffix).Grow(1).FontSize(11).MonoFace(emui.CodeMonoFace()).Color(sp.Ink2).Ellipsis()
		}
	})
}
