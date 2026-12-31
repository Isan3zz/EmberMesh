package ui

import (
	"context"
	"fmt"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/worktree"
)

const (
	// Reserved diffCtrl.Parts() indices:
	// 0 = vertical scrollbar (mapped by Viva diff.go)
	// 1 = horizontal scrollbar (mapped by Viva diff.go)
	// 2 = left gutter click hit
	// 3 = right gutter click hit
	// 10+ = per-hunk revert gutter action buttons
	diffPartLeftGutter   = 2
	diffPartRightGutter  = 3
	diffPartActionOffset = 10
)

type diffModeOption struct {
	mode  worktree.DiffMode
	label string
}

var diffModeOptions = []diffModeOption{
	{mode: worktree.DiffModeWorking, label: "未提交"},
	{mode: worktree.DiffModeStaged, label: "已暂存"},
	{mode: worktree.DiffModeLastTurn, label: "最近一轮"},
	{mode: worktree.DiffModeBranch, label: "相对基线"},
}

func normalizeDiffMode(mode worktree.DiffMode) worktree.DiffMode {
	switch mode {
	case worktree.DiffModeStaged, worktree.DiffModeLastTurn, worktree.DiffModeBranch:
		return mode
	default:
		return worktree.DiffModeWorking
	}
}

func diffModeLabel(mode worktree.DiffMode) string {
	switch mode {
	case worktree.DiffModeStaged:
		return "已暂存"
	case worktree.DiffModeLastTurn:
		return "最近一轮"
	case worktree.DiffModeBranch:
		return "相对基线"
	default:
		return "未提交"
	}
}

func diffEmptyMessage(mode worktree.DiffMode) string {
	switch mode {
	case worktree.DiffModeStaged:
		return "暂无已暂存的变更"
	case worktree.DiffModeLastTurn:
		return "最近一轮对话未修改工作区文件"
	case worktree.DiffModeBranch:
		return "相对基线分支暂无代码变更"
	default:
		return "工作区干净，暂无未提交变更"
	}
}

// Mode returns the currently selected Diff comparison mode.
func (d *DiffPanelState) Mode() worktree.DiffMode {
	d.mu.Lock()
	mode := d.mode
	d.mu.Unlock()
	return mode
}

// SetMode switches the Diff comparison mode and refreshes asynchronously.
func (d *DiffPanelState) SetMode(mode worktree.DiffMode, onUpdated func()) {
	next := normalizeDiffMode(mode)
	d.mu.Lock()
	d.mode = next
	d.errText = ""
	d.mu.Unlock()
	d.RefreshAsync(onUpdated)
}

// SetLastTurnFiles updates the set of workspace-relative paths modified during the
// latest agent turn. When DiffModeLastTurn is active, triggers an async refresh.
func (d *DiffPanelState) SetLastTurnFiles(paths []string, onUpdated func()) {
	nextSet := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		if norm := normalizeDiffRelPath(p); norm != "" {
			nextSet[norm] = struct{}{}
		}
	}
	d.mu.Lock()
	d.lastTurnFiles = nextSet
	shouldRefresh := d.mode == worktree.DiffModeLastTurn && d.workDir != ""
	d.mu.Unlock()
	if shouldRefresh {
		d.RefreshAsync(onUpdated)
	}
}

func (d *DiffPanelState) renderModeDropdown(sp StudioPalette, mode worktree.DiffMode, onUpdated func()) {
	baseBtn := ui.Row().Height(24).PadX(7).Shrink(0).Radius(6).Items(ui.Center).Gap(3).
		Hit(ui.ID(), "切换 Diff 对比基准").
		Tooltip("切换 Diff 对比模式").
		Hover(ui.Look{}.Background(sp.BgHover))
	if d.modeMenuOpen {
		baseBtn.Background(sp.BgActive)
	}
	baseBtn.Children(func() {
		ui.Text(diffModeLabel(mode)).FontSize(11).Color(sp.Ink2)
		ui.Icon(emui.IconChevronDown).Size(10, 10).Color(sp.Ink3)
	})
	if baseBtn.Clicked() {
		d.modeMenuOpen = !d.modeMenuOpen
	}
	ui.Menu(baseBtn, &d.modeMenuOpen, func(m *ui.MenuItems) {
		m.Align(ui.Start)
		m.WidthRange(136, 196)
		for _, opt := range diffModeOptions {
			if m.Item(opt.label).Chosen(mode == opt.mode).Clicked() {
				d.SetMode(opt.mode, onUpdated)
			}
		}
	})
}

func (d *DiffPanelState) renderFileRowActions(
	sp StudioPalette,
	snap diffRenderSnapshot,
	item worktree.DiffFileSummary,
	onUpdated func(),
) {
	switch snap.mode {
	case worktree.DiffModeWorking, worktree.DiffModeLastTurn:
		if item.Unstaged || item.Status == "?" {
			if diffRowIconBtn(sp, emui.IconPlus, "暂存文件 "+item.Path, "暂存此文件", snap.gitBusy).Clicked() && !snap.gitBusy && d.tryBeginGitOp() {
				go d.runStageFile(snap.workDir, item.Path, onUpdated)
			}
		} else if item.Staged {
			if diffRowIconBtn(sp, emui.IconMinus, "取消暂存 "+item.Path, "取消暂存", snap.gitBusy).Clicked() && !snap.gitBusy && d.tryBeginGitOp() {
				go d.runUnstageFile(snap.workDir, item.Path, onUpdated)
			}
		}
		if diffRowIconBtn(sp, emui.IconRotateCcw, "撤销文件 "+item.Path, "撤销此文件本地改动", snap.gitBusy).Clicked() && !snap.gitBusy {
			d.confirmDiscardPath = item.Path
			d.confirmDiscardStatus = item.Status
		}
	case worktree.DiffModeStaged:
		if diffRowIconBtn(sp, emui.IconMinus, "取消暂存 "+item.Path, "取消暂存", snap.gitBusy).Clicked() && !snap.gitBusy && d.tryBeginGitOp() {
			go d.runUnstageFile(snap.workDir, item.Path, onUpdated)
		}
	}

	if d.OnOpenFile != nil && item.Status != "D" {
		if diffRowIconBtn(sp, emui.IconFileText, "在文件面板打开 "+item.Path, "在文件面板打开", false).Clicked() {
			d.OnOpenFile(item.Path)
		}
	}
}

func diffRowIconBtn(sp StudioPalette, icon gfx.Icon, hitLabel, tip string, disabled bool) ui.Box {
	btn := ui.Row().Size(20, 20).Center().Radius(5)
	if disabled {
		btn.Opacity(0.45).HitWith(ui.ID(), hitLabel, gfx.HitOptions{Disabled: true}).Tooltip(tip)
	} else {
		btn.Hit(ui.ID(), hitLabel).Tooltip(tip).Hover(ui.Look{}.Background(sp.BgActive))
	}
	btn.Children(func() {
		ui.Icon(icon).Size(11.5, 11.5).Color(sp.Ink3)
	})
	return btn
}

func (d *DiffPanelState) renderDiscardConfirmStrip(
	pal emui.EmberPalette,
	sp StudioPalette,
	workDir string,
	gitBusy bool,
	onUpdated func(),
) {
	if d.confirmDiscardPath == "" {
		return
	}
	targetPath := d.confirmDiscardPath
	targetStatus := d.confirmDiscardStatus

	ui.Row().FillWidth().PadX(10).PadY(7).Items(ui.Center).Justify(ui.Between).Gap(8).
		Background(sp.TintAmber).
		Children(func() {
			ui.Text(fmt.Sprintf("确认撤销「%s」的本地改动？", targetPath)).
				Grow(1).FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.AccAmber).Ellipsis()
			ui.Row().Shrink(0).Items(ui.Center).Gap(6).Children(func() {
				if emui.SmallActionBtn(pal, "确认撤销", false, true, gitBusy).Clicked() && !gitBusy && d.tryBeginGitOp() {
					d.confirmDiscardPath = ""
					d.confirmDiscardStatus = ""
					go d.runDiscardFile(workDir, targetPath, targetStatus, onUpdated)
				}
				if emui.SmallActionBtn(pal, "取消", false, false, false).Clicked() {
					d.confirmDiscardPath = ""
					d.confirmDiscardStatus = ""
				}
			})
		})
	ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
}

func (d *DiffPanelState) renderHunkNavBar(sp StudioPalette, snap diffRenderSnapshot) {
	if len(snap.hunks) == 0 {
		return
	}
	idx := clampHunkIndex(d.activeHunkIdx, len(snap.hunks))
	d.activeHunkIdx = idx

	ui.Row().FillWidth().Height(28).PadX(10).Items(ui.Center).Justify(ui.Between).Gap(8).
		Background(sp.BgSidebar).
		Children(func() {
			ui.Row().Grow(1).Items(ui.Center).Gap(8).Children(func() {
				ui.Text(snap.selectedPath).FontSize(11).MonoFace(emui.CodeMonoFace()).Color(sp.Ink2).Ellipsis()
				ui.Text(fmt.Sprintf("第 %d/%d 处", idx+1, len(snap.hunks))).
					Shrink(0).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink3)
			})
			ui.Row().Shrink(0).Items(ui.Center).Gap(4).Children(func() {
				if diffRowIconBtn(sp, emui.IconChevronUp, "上一处变更", "上一处变更", false).Clicked() {
					next := idx - 1
					if next < 0 {
						next = len(snap.hunks) - 1
					}
					d.activeHunkIdx = next
					d.diffCtrl.Code.RevealRow(snap.hunks[next].Start)
				}
				if diffRowIconBtn(sp, emui.IconChevronDown, "下一处变更", "下一处变更", false).Clicked() {
					next := (idx + 1) % len(snap.hunks)
					d.activeHunkIdx = next
					d.diffCtrl.Code.RevealRow(snap.hunks[next].Start)
				}
				if d.OnReviewComment != nil {
					commentBtn := ui.Row().Height(20).PadX(6).Center().Radius(5).Gap(4).
						Hit(ui.ID(), "批注当前变更块").
						Tooltip("批注当前变更块并回填给 Agent").
						Hover(ui.Look{}.Background(sp.BgHover))
					if d.reviewDraft.Open {
						commentBtn.Background(sp.BgActive)
					}
					commentBtn.Children(func() {
						ui.Icon(emui.IconMessageSquare).Size(11, 11).Color(sp.Ink2)
						ui.Text("批注").FontSize(10.5).Color(sp.Ink2)
					})
					if commentBtn.Clicked() {
						d.reviewDraft.OpenTarget(buildHunkReviewTarget(snap.selectedPath, snap.content, snap.result, snap.hunks[idx]))
					}
				}
			})
		})
	ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
}

func clampHunkIndex(idx, total int) int {
	if total <= 0 {
		return 0
	}
	if idx < 0 {
		return 0
	}
	if idx >= total {
		return total - 1
	}
	return idx
}

func buildHunkReviewTarget(
	relPath string,
	content worktree.FileDiffContent,
	res components.CodeDiffResult,
	h components.CodeDiffHunk,
) ReviewCommentTarget {
	startLine, endLine := hunkRightLineRange(res, h)
	snippet := ""
	if startLine > 0 {
		snippet = extractCodeSnippet(content.RightText, startLine, endLine)
	} else {
		leftStart, leftEnd := hunkLeftLineRange(res, h)
		if leftStart > 0 {
			snippet = extractCodeSnippet(content.LeftText, leftStart, leftEnd)
		}
	}
	return ReviewCommentTarget{
		RelPath:   relPath,
		StartLine: startLine,
		EndLine:   endLine,
		Snippet:   snippet,
	}
}

func hunkLeftLineRange(res components.CodeDiffResult, h components.CodeDiffHunk) (int, int) {
	start := max(0, h.Start)
	end := min(len(res.Rows), h.End)
	minLine, maxLine := -1, -1
	for i := start; i < end; i++ {
		if ll := res.Rows[i].LeftLine; ll >= 0 {
			line := ll + 1
			if minLine < 0 || line < minLine {
				minLine = line
			}
			if line > maxLine {
				maxLine = line
			}
		}
	}
	if minLine < 0 {
		return 0, 0
	}
	return minLine, maxLine
}

func buildGutterReviewTarget(snap diffRenderSnapshot, row, line int, left bool) ReviewCommentTarget {
	targetLine := 0
	snippet := ""
	if row >= 0 && row < len(snap.result.Rows) && snap.result.Rows[row].RightLine >= 0 {
		targetLine = snap.result.Rows[row].RightLine + 1
		snippet = extractCodeSnippet(snap.content.RightText, targetLine, targetLine)
	} else if line >= 0 {
		targetLine = line + 1
		if left {
			snippet = extractCodeSnippet(snap.content.LeftText, targetLine, targetLine)
		} else {
			snippet = extractCodeSnippet(snap.content.RightText, targetLine, targetLine)
		}
	}
	return ReviewCommentTarget{
		RelPath:   snap.selectedPath,
		StartLine: targetLine,
		EndLine:   targetLine,
		Snippet:   snippet,
	}
}

func (d *DiffPanelState) notifyWorkspaceMutated() {
	if d.OnWorkspaceMutated != nil {
		d.OnWorkspaceMutated()
	}
}

func (d *DiffPanelState) tryBeginGitOp() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.gitBusy {
		return false
	}
	d.gitBusy = true
	d.errText = ""
	return true
}

func (d *DiffPanelState) finishGitOp(workDir string, clearCommit bool, err error, onUpdated func()) {
	d.mu.Lock()
	d.gitBusy = false
	sameWorkDir := d.workDir == workDir
	hasWorkDir := d.workDir != ""
	if sameWorkDir {
		if err != nil {
			d.errText = err.Error()
		} else if clearCommit {
			d.clearCommitMsg = true
		}
	}
	d.mu.Unlock()

	if !sameWorkDir {
		if onUpdated != nil {
			onUpdated()
		}
		return
	}
	if err == nil {
		d.notifyWorkspaceMutated()
		if hasWorkDir {
			d.RefreshAsync(onUpdated)
		} else if onUpdated != nil {
			onUpdated()
		}
		return
	}
	if onUpdated != nil {
		onUpdated()
	}
	if hasWorkDir {
		d.refreshAsync(onUpdated, true)
	}
}

func (d *DiffPanelState) runStageFile(workDir, relPath string, onUpdated func()) {
	err := worktree.StageFile(context.Background(), workDir, relPath)
	d.finishGitOp(workDir, false, err, onUpdated)
}

func (d *DiffPanelState) runUnstageFile(workDir, relPath string, onUpdated func()) {
	err := worktree.UnstageFile(context.Background(), workDir, relPath)
	d.finishGitOp(workDir, false, err, onUpdated)
}

func (d *DiffPanelState) runDiscardFile(workDir, relPath, status string, onUpdated func()) {
	err := worktree.DiscardFile(context.Background(), workDir, relPath, status)
	d.finishGitOp(workDir, false, err, onUpdated)
}

func (d *DiffPanelState) runCommitStaged(workDir, commitMsg string, onUpdated func()) {
	err := worktree.QuickGitCommitStaged(context.Background(), workDir, commitMsg)
	d.finishGitOp(workDir, true, err, onUpdated)
}

func (d *DiffPanelState) syncDiffUIState(snap diffRenderSnapshot) {
	if snap.clearCommitMsg {
		d.commitMsg = ""
	}
	if snap.diffRev != d.lastDiffRev {
		d.lastDiffRev = snap.diffRev
		d.activeHunkIdx = 0
	}
	if snap.workDir != d.lastWorkDir || snap.threadID != d.lastThreadID {
		d.lastWorkDir = snap.workDir
		d.lastThreadID = snap.threadID
		d.lastSelectedPath = snap.selectedPath
		d.lastMode = snap.mode
		d.commitMsg = ""
		d.modeMenuOpen = false
		d.reviewDraft.Close()
		d.confirmDiscardPath = ""
		d.confirmDiscardStatus = ""
	} else if snap.selectedPath != d.lastSelectedPath || snap.mode != d.lastMode {
		d.lastSelectedPath = snap.selectedPath
		d.lastMode = snap.mode
		d.reviewDraft.Close()
		d.confirmDiscardPath = ""
		d.confirmDiscardStatus = ""
	}
	d.activeHunkIdx = clampHunkIndex(d.activeHunkIdx, len(snap.hunks))
	if d.confirmDiscardPath != "" && !diffSummaryContainsPath(snap.files, d.confirmDiscardPath) {
		d.confirmDiscardPath = ""
		d.confirmDiscardStatus = ""
	}
}

func findDiffFileSummary(files []worktree.DiffFileSummary, target string) (worktree.DiffFileSummary, bool) {
	norm := normalizeDiffRelPath(target)
	if norm == "" {
		return worktree.DiffFileSummary{}, false
	}
	for _, f := range files {
		if normalizeDiffRelPath(f.Path) == norm {
			return f, true
		}
	}
	return worktree.DiffFileSummary{}, false
}

func diffSummaryContainsPath(files []worktree.DiffFileSummary, target string) bool {
	_, ok := findDiffFileSummary(files, target)
	return ok
}
