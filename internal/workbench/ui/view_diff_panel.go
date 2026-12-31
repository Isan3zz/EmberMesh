package ui

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/codeeditor"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/highlight"
	"embermesh/internal/workbench/store"
	"embermesh/internal/workbench/worktree"
)

// DiffPanelState owns the readonly Viva codeeditor.Diff control and current thread diff cache.
// Per TECH_SPEC_WORKBENCH §5.2 & §7.2: Snapshot.ReadOnly=true, ShowCaret=false, and Diff.Text=nil
// so the diff viewer never steals IME/text input focus from the chat composer.
type DiffPanelState struct {
	mu               sync.Mutex
	threadID         string
	workDir          string
	baseBranch       string
	mode             worktree.DiffMode
	layout           components.CodeDiffLayout
	files            []worktree.DiffFileSummary
	workingStatus    map[string]string
	lastTurnFiles    map[string]struct{}
	selectedPath     string
	content          worktree.FileDiffContent
	result           components.CodeDiffResult
	hunks            []components.CodeDiffHunk
	pendingRevealRow int
	hasPendingReveal bool
	loading          bool
	gitBusy          bool
	clearCommitMsg   bool
	errText          string
	refreshSeq       uint64
	diffRev          uint64

	// Optional Phase 4 callbacks for single-hunk revert and quick git actions.
	OnRevertHunk        func(workDir, relPath string, hunkIndex int) error
	OnRevertHunkByLines func(workDir, relPath string, rightStart, rightEnd int) error
	OnQuickGit          func(action, workDir, baseBranch, commitMsg string) error
	// Optional callback invoked when the user clicks "open in file viewer" on a changed file row.
	OnOpenFile func(relPath string)
	// Optional P1 callbacks for inline review comments and cross-panel workspace mutations.
	OnReviewComment    func(formatted string, sendNow bool)
	OnWorkspaceMutated func()

	// UI-thread state.
	commitMsg            string
	diffCtrl             codeeditor.Diff
	modeMenuOpen         bool
	activeHunkIdx        int
	lastDiffRev          uint64
	lastThreadID         string
	lastWorkDir          string
	lastSelectedPath     string
	lastMode             worktree.DiffMode
	confirmDiscardPath   string
	confirmDiscardStatus string
	reviewDraft          ReviewCommentDraft
}

type diffRenderSnapshot struct {
	threadID         string
	mode             worktree.DiffMode
	layout           components.CodeDiffLayout
	files            []worktree.DiffFileSummary
	selectedPath     string
	content          worktree.FileDiffContent
	result           components.CodeDiffResult
	hunks            []components.CodeDiffHunk
	pendingRevealRow int
	hasPendingReveal bool
	gitBusy          bool
	clearCommitMsg   bool
	errText          string
	workDir          string
	baseBranch       string
	diffRev          uint64
}

func NewDiffPanelState() *DiffPanelState {
	return &DiffPanelState{
		mode:   worktree.DiffModeWorking,
		layout: components.CodeDiffUnified,
	}
}

// ChangedFileCount returns the number of changed files in the latest diff snapshot.
func (d *DiffPanelState) ChangedFileCount() int {
	d.mu.Lock()
	n := len(d.files)
	d.mu.Unlock()
	return n
}

// DiffTotals returns the changed file count and aggregate added/deleted line counts.
func (d *DiffPanelState) DiffTotals() (files, added, deleted int) {
	d.mu.Lock()
	files = len(d.files)
	for _, f := range d.files {
		added += f.Added
		deleted += f.Deleted
	}
	d.mu.Unlock()
	return files, added, deleted
}

// FileStatusMap returns a snapshot copy of working-tree relPath -> git status (e.g. "M", "A", "D", "?").
func (d *DiffPanelState) FileStatusMap() map[string]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.workingStatus) > 0 {
		out := make(map[string]string, len(d.workingStatus))
		for k, v := range d.workingStatus {
			out[k] = v
		}
		return out
	}
	if d.workingStatus == nil && d.mode == worktree.DiffModeWorking && len(d.files) > 0 {
		out := make(map[string]string, len(d.files))
		for _, f := range d.files {
			out[f.Path] = f.Status
		}
		return out
	}
	return nil
}

// HasChangedFile reports whether relPath is present in the latest diff summary list.
func (d *DiffPanelState) HasChangedFile(relPath string) bool {
	target := normalizeDiffRelPath(relPath)
	if target == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, f := range d.files {
		if normalizeDiffRelPath(f.Path) == target {
			return true
		}
	}
	return false
}

// SelectFile selects relPath if present in the current diff list and triggers RefreshAsync.
func (d *DiffPanelState) SelectFile(relPath string, onUpdated func()) bool {
	target := normalizeDiffRelPath(relPath)
	if target == "" {
		return false
	}
	d.mu.Lock()
	matched := ""
	for _, f := range d.files {
		if normalizeDiffRelPath(f.Path) == target {
			matched = f.Path
			break
		}
	}
	if matched == "" {
		d.mu.Unlock()
		return false
	}
	d.selectedPath = matched
	d.refreshSeq++
	d.mu.Unlock()
	d.RefreshAsync(onUpdated)
	return true
}

func normalizeDiffRelPath(relPath string) string {
	s := strings.TrimSpace(strings.ReplaceAll(relPath, "\\", "/"))
	s = strings.TrimPrefix(s, "./")
	return s
}

// SetThread updates the active thread context and triggers an asynchronous diff refresh.
func (d *DiffPanelState) SetThread(th *store.ThreadMeta, onUpdated func()) {
	d.mu.Lock()
	d.refreshSeq++
	if th == nil {
		d.threadID = ""
		d.workDir = ""
		d.baseBranch = ""
		d.files = nil
		d.workingStatus = nil
		d.lastTurnFiles = nil
		d.selectedPath = ""
		d.content = worktree.FileDiffContent{}
		d.result = components.CodeDiffResult{}
		d.hunks = nil
		d.pendingRevealRow = 0
		d.hasPendingReveal = false
		d.loading = false
		d.clearCommitMsg = false
		d.errText = ""
		d.diffRev++
		d.mu.Unlock()
		if onUpdated != nil {
			onUpdated()
		}
		return
	}
	changed := d.threadID != th.ID || d.workDir != th.WorkDir
	d.threadID = th.ID
	d.workDir = th.WorkDir
	d.baseBranch = th.BaseBranch
	if changed {
		d.workingStatus = nil
		d.lastTurnFiles = nil
		d.selectedPath = ""
		d.result = components.CodeDiffResult{}
		d.hunks = nil
		d.pendingRevealRow = 0
		d.hasPendingReveal = false
		d.clearCommitMsg = false
		d.errText = ""
		d.diffRev++
	}
	d.mu.Unlock()
	d.RefreshAsync(onUpdated)
}

// RefreshAsync recomputes git diff summary and selected file full-file diff in the background.
func (d *DiffPanelState) RefreshAsync(onUpdated func()) {
	d.refreshAsync(onUpdated, false)
}

func (d *DiffPanelState) refreshAsync(onUpdated func(), preserveErr bool) {
	d.mu.Lock()
	d.refreshSeq++
	seq := d.refreshSeq
	workDir := d.workDir
	baseBranch := d.baseBranch
	mode := d.mode
	selPath := d.selectedPath
	var lastTurnSnap map[string]struct{}
	if mode == worktree.DiffModeLastTurn && len(d.lastTurnFiles) > 0 {
		lastTurnSnap = make(map[string]struct{}, len(d.lastTurnFiles))
		for k := range d.lastTurnFiles {
			lastTurnSnap[k] = struct{}{}
		}
	}
	d.loading = workDir != ""
	d.mu.Unlock()

	if workDir == "" {
		return
	}

	go func() {
		ctx := context.Background()
		files, err := worktree.ComputeDiffSummary(ctx, workDir, baseBranch, mode)
		if err != nil {
			d.mu.Lock()
			applied := d.refreshSeq == seq && d.workDir == workDir && d.mode == mode
			if applied {
				d.loading = false
				d.errText = err.Error()
			}
			d.mu.Unlock()
			if applied && onUpdated != nil {
				onUpdated()
			}
			return
		}

		var workingStatus map[string]string
		if mode == worktree.DiffModeWorking || mode == worktree.DiffModeLastTurn {
			if len(files) > 0 {
				workingStatus = make(map[string]string, len(files))
				for _, f := range files {
					if f.Status != "" {
						workingStatus[f.Path] = f.Status
					}
				}
			}
		} else {
			workingStatus = worktree.ComputeWorkingStatusMap(ctx, workDir)
		}

		if mode == worktree.DiffModeLastTurn {
			files = worktree.FilterDiffSummaries(files, lastTurnSnap)
		}

		nextSel := pickSelectedDiffPath(files, selPath)
		var content worktree.FileDiffContent
		var diffRes components.CodeDiffResult
		var hunks []components.CodeDiffHunk
		loadErrText := ""
		if nextSel != "" {
			loaded, lErr := worktree.LoadFileDiff(ctx, workDir, baseBranch, nextSel, mode)
			if lErr != nil {
				loadErrText = lErr.Error()
			} else {
				content = loaded
				if !loaded.Binary && !loaded.TooLarge {
					diffRes = components.DiffCodeLines(loaded.LeftText, loaded.RightText)
					hunks = diffRes.Hunks(nil)
				}
			}
		}

		d.mu.Lock()
		applied := d.refreshSeq == seq && d.workDir == workDir && d.mode == mode
		if applied {
			d.files = files
			d.workingStatus = workingStatus
			d.selectedPath = nextSel
			d.content = content
			d.result = diffRes
			d.hunks = hunks
			d.loading = false
			if loadErrText != "" || !preserveErr {
				d.errText = loadErrText
			}
			d.diffRev++
			if len(hunks) > 0 {
				d.pendingRevealRow = hunks[0].Start
				d.hasPendingReveal = true
			} else {
				d.pendingRevealRow = 0
				d.hasPendingReveal = false
			}
		}
		d.mu.Unlock()
		if applied && onUpdated != nil {
			onUpdated()
		}
	}()
}

func pickSelectedDiffPath(files []worktree.DiffFileSummary, current string) string {
	for _, f := range files {
		if f.Path == current {
			return current
		}
	}
	if len(files) > 0 {
		return files[0].Path
	}
	return ""
}

func (d *DiffPanelState) takeRenderSnapshot() diffRenderSnapshot {
	d.mu.Lock()
	snap := diffRenderSnapshot{
		threadID:         d.threadID,
		mode:             d.mode,
		layout:           d.layout,
		files:            append([]worktree.DiffFileSummary(nil), d.files...),
		selectedPath:     d.selectedPath,
		content:          d.content,
		result:           d.result,
		hunks:            append([]components.CodeDiffHunk(nil), d.hunks...),
		pendingRevealRow: d.pendingRevealRow,
		hasPendingReveal: d.hasPendingReveal,
		gitBusy:          d.gitBusy,
		clearCommitMsg:   d.clearCommitMsg,
		errText:          d.errText,
		workDir:          d.workDir,
		baseBranch:       d.baseBranch,
		diffRev:          d.diffRev,
	}
	d.hasPendingReveal = false
	d.clearCommitMsg = false
	d.mu.Unlock()
	return snap
}

// RenderHeaderControls renders the compact right-aligned refresh action for the 40px panel header.
func (d *DiffPanelState) RenderHeaderControls(sp StudioPalette, onUpdated func()) {
	ui.Row().Items(ui.Center).Gap(4).Children(func() {
		if studioGhostIconBtn(sp, emui.IconRefresh, 12, "刷新 Diff", false).Clicked() {
			d.RefreshAsync(onUpdated)
		}
	})
}

func (d *DiffPanelState) renderDiffSubToolbar(sp StudioPalette, snap diffRenderSnapshot, onUpdated func()) {
	totalAdd, totalDel := 0, 0
	for _, f := range snap.files {
		totalAdd += f.Added
		totalDel += f.Deleted
	}

	ui.Row().FillWidth().Height(30).PadX(10).Items(ui.Center).Justify(ui.Between).Gap(6).
		Background(sp.BgSidebar).
		Children(func() {
			ui.Row().Grow(1).Items(ui.Center).Gap(6).Clip().Children(func() {
				d.renderModeDropdown(sp, snap.mode, onUpdated)
				if len(snap.files) > 0 {
					ui.Text(fmt.Sprintf("%d 个文件", len(snap.files))).Shrink(0).FontSize(10.5).Color(sp.Ink3)
					if totalAdd > 0 {
						ui.Text(fmt.Sprintf("+%d", totalAdd)).Shrink(0).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Color(sp.AccEmerald)
					}
					if totalDel > 0 {
						ui.Text(fmt.Sprintf("-%d", totalDel)).Shrink(0).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Color(sp.AccRose)
					}
				}
			})

			// Unified / Split borderless segmented pill
			ui.Row().Shrink(0).Pad(2).Radius(7).Background(sp.BgPill).Items(ui.Center).Gap(2).Children(func() {
				for _, opt := range []struct {
					lbl string
					val components.CodeDiffLayout
				}{
					{"Unified", components.CodeDiffUnified},
					{"Split", components.CodeDiffSideBySide},
				} {
					act := snap.layout == opt.val
					fg := sp.Ink3
					if act {
						fg = sp.Ink1
					}
					seg := ui.Row().Height(20).PadX(7).Center().Radius(5).
						Hit(ui.ID(), "Diff 视图 "+opt.lbl).
						Hover(ui.Look{}.Background(sp.BgHover))
					if act {
						seg.Background(sp.BgActive)
					}
					seg.Children(func() {
						ui.Text(opt.lbl).FontSize(10.5).Weight(gfx.WeightMedium).Color(fg)
					})
					if seg.Clicked() {
						d.mu.Lock()
						d.layout = opt.val
						d.mu.Unlock()
					}
				}
			})
		})
	ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
}

// RenderBody paints the diff panel content area (errors, sub-toolbar, empty state, changed files, diff view, quick git bar).
func (d *DiffPanelState) RenderBody(pal emui.EmberPalette, th *store.ThreadMeta, onUpdated func()) {
	snap := d.takeRenderSnapshot()
	d.syncDiffUIState(snap)
	sp := StudioPaletteFor(pal)

	if snap.errText != "" {
		ui.Column().FillWidth().Pad(8).Children(func() {
			emui.FeedbackBanner(pal, false, snap.errText, func() {
				d.mu.Lock()
				d.errText = ""
				d.mu.Unlock()
			})
		})
	}

	if th == nil || snap.workDir == "" {
		ui.Column().Grow(1).FillWidth().Center().Pad(16).Children(func() {
			ui.Text("选择或开始一个会话后查看代码变更").FontSize(11.5).Color(pal.TextMuted)
		})
		return
	}

	d.renderDiffSubToolbar(sp, snap, onUpdated)

	if len(snap.files) == 0 {
		ui.Column().Grow(1).FillWidth().Center().Pad(16).Gap(6).Children(func() {
			ui.Text(diffEmptyMessage(snap.mode)).FontSize(12).Color(pal.TextSecondary)
		})
		return
	}

	d.renderChangedFileList(pal, sp, snap, onUpdated)
	ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
	d.renderDiffCanvas(pal, sp, snap, onUpdated)
	if d.OnQuickGit != nil || snap.mode == worktree.DiffModeStaged {
		d.renderQuickGitBar(pal, sp, th, snap, onUpdated)
	}
}

func (d *DiffPanelState) renderChangedFileList(
	pal emui.EmberPalette,
	sp StudioPalette,
	snap diffRenderSnapshot,
	onUpdated func(),
) {
	ui.Scroll().FillWidth().MaxHeight(146).Children(func() {
		ui.Column().FillWidth().PadX(8).PadY(6).Gap(2).Children(func() {
			for _, f := range snap.files {
				d.renderChangedFileRow(sp, snap, f, f.Path == snap.selectedPath, onUpdated)
			}
		})
	})
	d.renderDiscardConfirmStrip(pal, sp, snap.workDir, snap.gitBusy, onUpdated)
}

func (d *DiffPanelState) renderChangedFileRow(
	sp StudioPalette,
	snap diffRenderSnapshot,
	item worktree.DiffFileSummary,
	isSel bool,
	onUpdated func(),
) {
	row := ui.Row().FillWidth().PadX(8).PadY(5).Radius(7).Items(ui.Center).Justify(ui.Between).Gap(6).
		Hit(ui.ID(), "变更文件 "+item.Path).
		Hover(ui.Look{}.Background(sp.BgHover))
	if isSel {
		row.Background(sp.BgActive)
	}
	row.Children(func() {
		ui.Row().Grow(1).Items(ui.Center).Gap(6).Children(func() {
			stCol := diffStatusColor(sp, item.Status)
			ui.Text(item.Status).FontSize(11.5).MonoFace(emui.CodeMonoFace()).Weight(gfx.WeightSemibold).Color(stCol)
			ui.Text(item.Path).FontSize(11.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink1).Ellipsis()
		})
		ui.Row().Shrink(0).Items(ui.Center).Gap(4).Children(func() {
			if !item.Binary && !item.TooLarge {
				if item.Added > 0 {
					ui.Text(fmt.Sprintf("+%d", item.Added)).FontSize(11.5).MonoFace(emui.CodeMonoFace()).Color(sp.AccEmerald)
				}
				if item.Deleted > 0 {
					ui.Text(fmt.Sprintf("-%d", item.Deleted)).FontSize(11.5).MonoFace(emui.CodeMonoFace()).Color(sp.AccRose)
				}
			}
			d.renderFileRowActions(sp, snap, item, onUpdated)
		})
	})
	if row.Clicked() {
		d.mu.Lock()
		d.selectedPath = item.Path
		d.mu.Unlock()
		d.RefreshAsync(onUpdated)
	}
}

func diffStatusColor(sp StudioPalette, status string) gfx.Color {
	switch status {
	case "A", "?":
		return sp.AccEmerald
	case "D":
		return sp.AccRose
	default:
		return sp.AccAmber
	}
}

func (d *DiffPanelState) renderDiffCanvas(pal emui.EmberPalette, sp StudioPalette, snap diffRenderSnapshot, onUpdated func()) {
	if snap.content.Binary {
		ui.Column().Grow(1).FillWidth().Center().Pad(16).Children(func() {
			ui.Text("二进制文件不支持逐行文本对比").FontSize(11.5).Color(pal.TextMuted)
		})
		return
	}
	if snap.content.TooLarge {
		ui.Column().Grow(1).FillWidth().Center().Pad(16).Children(func() {
			ui.Wrap(snap.content.TooLargeReason).FontSize(11.5).Color(pal.TextMuted)
		})
		return
	}

	d.renderHunkNavBar(sp, snap)
	if d.reviewDraft.Open {
		d.reviewDraft.Render(pal, sp, d.OnReviewComment)
	}

	// Enforce strict read-only non-IME contract (TECH_SPEC_WORKBENCH §7.2) while supplying
	// Value = content.RightText so added & unchanged right-side lines render with full syntax highlighting.
	d.diffCtrl.Text = nil
	d.diffCtrl.Snapshot = components.CodeDiffSnapshot{
		Result:                snap.result,
		Layout:                snap.layout,
		Value:                 snap.content.RightText,
		Language:              snap.content.Language,
		Highlight:             highlight.CodeDiffHighlighter(pal),
		AddedColor:            sp.TintEmerald,
		RemovedColor:          sp.TintRose,
		FontSize:              11.5,
		MonoFace:              emui.CodeMonoFace(),
		ReadOnly:              true,
		ShowCaret:             false,
		VerticalScrollbarID:   codeeditor.Shown,
		HorizontalScrollbarID: codeeditor.Shown,
	}
	if snap.hasPendingReveal {
		d.diffCtrl.Code.RevealRow(snap.pendingRevealRow)
	}
	ui.Column().Grow(1).FillWidth().Background(sp.BgCode).Children(func() {
		codeeditor.DiffView("代码差异 "+snap.selectedPath, &d.diffCtrl).Grow(1).FillWidth()
	})

	// Assign Parts()-based gutter & revert action IDs immediately after DiffView declares
	// the control so even the first paint has non-zero hit IDs with zero scrollbar collisions.
	parts := d.diffCtrl.Parts()
	if d.OnReviewComment != nil && !parts.IsZero() {
		d.diffCtrl.Snapshot.LeftGutterID = parts.At(diffPartLeftGutter)
		d.diffCtrl.Snapshot.RightGutterID = parts.At(diffPartRightGutter)
	}
	actions := d.buildRevertGutterActions(snap)
	d.diffCtrl.Snapshot.Actions = actions
	d.bindDiffPointer(snap, len(actions) > 0, onUpdated)
}

func (d *DiffPanelState) buildRevertGutterActions(snap diffRenderSnapshot) []components.CodeDiffGutterAction {
	canRevert := !snap.gitBusy &&
		(snap.mode == worktree.DiffModeWorking || snap.mode == worktree.DiffModeLastTurn) &&
		(d.OnRevertHunkByLines != nil || d.OnRevertHunk != nil)
	if !canRevert || len(snap.hunks) == 0 {
		return nil
	}
	if sel, ok := findDiffFileSummary(snap.files, snap.selectedPath); ok && (sel.Status == "?" || sel.Status == "A") {
		return nil
	}
	parts := d.diffCtrl.Parts()
	if parts.IsZero() {
		return nil
	}
	actions := make([]components.CodeDiffGutterAction, 0, len(snap.hunks))
	for i, h := range snap.hunks {
		actions = append(actions, components.CodeDiffGutterAction{
			Row:   h.Start,
			Left:  false,
			ID:    parts.At(diffPartActionOffset + i),
			Label: "回滚",
		})
	}
	return actions
}

func (d *DiffPanelState) bindDiffPointer(snap diffRenderSnapshot, hasActions bool, onUpdated func()) {
	hasGutterReview := d.OnReviewComment != nil
	if !hasActions && !hasGutterReview {
		d.diffCtrl.Pointer = nil
		return
	}
	d.diffCtrl.Pointer = func(ev gfx.PointerEvent) gfx.EventResult {
		if ev.Button != gfx.PointerButtonPrimary {
			return gfx.EventResult{}
		}
		idx, ok := ev.Target.In(d.diffCtrl.Parts())
		if !ok {
			return gfx.EventResult{}
		}
		isRevert := hasActions && idx >= diffPartActionOffset && idx < diffPartActionOffset+len(snap.hunks)
		isGutter := hasGutterReview && (idx == diffPartLeftGutter || idx == diffPartRightGutter)
		if !isRevert && !isGutter {
			return gfx.EventResult{}
		}
		if ev.Kind == gfx.PointerDown {
			return gfx.EventResult{Handled: true}
		}
		if ev.Kind != gfx.PointerUp {
			return gfx.EventResult{}
		}
		if isRevert {
			hIdx := idx - diffPartActionOffset
			rightStart, rightEnd := hunkRightLineRange(snap.result, snap.hunks[hIdx])
			if !snap.gitBusy && d.tryBeginGitOp() {
				go d.runHunkRevert(snap.workDir, snap.selectedPath, hIdx, rightStart, rightEnd, onUpdated)
			}
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		row, line, left, got := d.diffCtrl.Code.GutterAt(gfx.Point{X: ev.X, Y: ev.Y})
		if !got {
			return gfx.EventResult{}
		}
		d.reviewDraft.OpenTarget(buildGutterReviewTarget(snap, row, line, left))
		return gfx.EventResult{Handled: true, Repaint: true}
	}
}

func (d *DiffPanelState) runHunkRevert(workDir, relPath string, hIdx, rightStart, rightEnd int, onUpdated func()) {
	var err error
	if d.OnRevertHunkByLines != nil {
		err = d.OnRevertHunkByLines(workDir, relPath, rightStart, rightEnd)
	} else if d.OnRevertHunk != nil {
		err = d.OnRevertHunk(workDir, relPath, hIdx)
	}
	d.finishGitOp(workDir, false, err, onUpdated)
}

func (d *DiffPanelState) renderQuickGitBar(
	pal emui.EmberPalette,
	sp StudioPalette,
	th *store.ThreadMeta,
	snap diffRenderSnapshot,
	onUpdated func(),
) {
	isStaged := snap.mode == worktree.DiffModeStaged
	commitLabel := "提交"
	commitHitLabel := "暂存并提交"
	if isStaged {
		commitLabel = "提交已暂存"
		commitHitLabel = "提交已暂存"
	}

	ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
	ui.Row().FillWidth().Pad(10).Items(ui.Center).Gap(6).Background(sp.BgSidebar).Children(func() {
		ui.TextField(&d.commitMsg, "快捷提交说明", "提交说明 (Commit message)…").Grow(1).FontSize(11.5)
		commitBtn := ui.Row().Height(30).PadX(12).Center().Radius(8).
			Background(sp.BtnPrimaryBg)
		if snap.gitBusy {
			commitBtn.Opacity(0.5).HitWith(ui.ID(), commitHitLabel, gfx.HitOptions{Disabled: true})
		} else {
			commitBtn.Hit(ui.ID(), commitHitLabel).Hover(ui.Look{}.Background(pal.PrimaryBtnHoverBg))
		}
		commitBtn.Children(func() {
			ui.Text(commitLabel).FontSize(12).Weight(gfx.WeightMedium).Color(sp.BtnPrimaryFg)
		})
		if commitBtn.Clicked() && !snap.gitBusy {
			msg := d.commitMsg
			if strings.TrimSpace(msg) == "" {
				d.mu.Lock()
				d.errText = "提交说明不能为空"
				d.mu.Unlock()
				if onUpdated != nil {
					onUpdated()
				}
			} else if isStaged {
				if d.tryBeginGitOp() {
					go d.runCommitStaged(snap.workDir, msg, onUpdated)
				}
			} else if d.OnQuickGit != nil {
				if d.tryBeginGitOp() {
					go d.runQuickGit("commit", snap.workDir, snap.baseBranch, msg, onUpdated)
				}
			}
		}
		if d.OnQuickGit != nil && th.WorkspaceMode == store.WorkspaceModeWorktree && snap.baseBranch != "" {
			mergeBtn := ui.Row().Height(30).PadX(10).Center().Radius(8).
				Background(sp.BgPill).Border(1, sp.LineSubtle)
			if snap.gitBusy {
				mergeBtn.Opacity(0.5).HitWith(ui.ID(), "合并回基线分支", gfx.HitOptions{Disabled: true})
			} else {
				mergeBtn.Hit(ui.ID(), "合并回基线分支").Hover(ui.Look{}.Background(sp.BgActive))
			}
			mergeBtn.Children(func() {
				ui.Text("合并回 " + snap.baseBranch).FontSize(11.5).Color(sp.Ink2)
			})
			if mergeBtn.Clicked() && !snap.gitBusy && d.tryBeginGitOp() {
				go d.runQuickGit("merge", snap.workDir, snap.baseBranch, "", onUpdated)
			}
		}
	})
}

func (d *DiffPanelState) runQuickGit(action, workDir, baseBranch, commitMsg string, onUpdated func()) {
	var err error
	if d.OnQuickGit != nil {
		err = d.OnQuickGit(action, workDir, baseBranch, commitMsg)
	}
	d.finishGitOp(workDir, action == "commit", err, onUpdated)
}

// Render paints the standalone readonly Diff review panel inside Studio's right splitter pane.
func (d *DiffPanelState) Render(pal emui.EmberPalette, th *store.ThreadMeta, onUpdated func()) {
	sp := StudioPaletteFor(pal)
	fileCount := d.ChangedFileCount()

	ui.Column().Fill().Background(sp.BgSidebar).Children(func() {
		// Standalone 40px Diff header: "变更 N" | compact refresh action
		ui.Row().FillWidth().Height(40).PadX(12).Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
			ui.Row().Items(ui.Center).Gap(6).Children(func() {
				ui.Text("变更").FontSize(12).Weight(gfx.WeightSemibold).Color(sp.Ink1)
				ui.Text(fmt.Sprintf("%d", fileCount)).FontSize(12).Color(sp.Ink3)
			})
			d.RenderHeaderControls(sp, onUpdated)
		})
		ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
		d.RenderBody(pal, th, onUpdated)
	})
}

// hunkRightLineRange computes the 1-based inclusive right-side line range [start, end]
// covered by a Viva CodeDiffHunk. For pure-deletion hunks (no right-side lines), it
// returns the 1-based insertion anchor line (0 if deleted before line 1).
func hunkRightLineRange(res components.CodeDiffResult, h components.CodeDiffHunk) (int, int) {
	if h.Start < 0 {
		h.Start = 0
	}
	if h.End > len(res.Rows) {
		h.End = len(res.Rows)
	}
	minLine, maxLine := -1, -1
	for i := h.Start; i < h.End; i++ {
		rl := res.Rows[i].RightLine
		if rl >= 0 {
			line := rl + 1
			if minLine < 0 || line < minLine {
				minLine = line
			}
			if line > maxLine {
				maxLine = line
			}
		}
	}
	if minLine >= 0 {
		return minLine, maxLine
	}
	// Pure deletion: find the nearest preceding right-side line as 1-based anchor.
	for i := h.Start - 1; i >= 0; i-- {
		if res.Rows[i].RightLine >= 0 {
			anchor := res.Rows[i].RightLine + 1
			return anchor, anchor
		}
	}
	return 0, 0
}
