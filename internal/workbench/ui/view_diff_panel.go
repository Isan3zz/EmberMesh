package ui

import (
	"context"
	"fmt"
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
	mu           sync.Mutex
	threadID     string
	workDir      string
	baseBranch   string
	mode         worktree.DiffMode
	layout       components.CodeDiffLayout
	files        []worktree.DiffFileSummary
	selectedPath string
	content      worktree.FileDiffContent
	result       components.CodeDiffResult
	hunks        []components.CodeDiffHunk
	activeRow    int
	loading      bool
	errText      string

	// Optional Phase 4 callbacks for single-hunk revert and quick git actions.
	OnRevertHunk func(workDir, relPath string, hunkIndex int) error
	OnQuickGit   func(action, workDir, baseBranch, commitMsg string) error

	commitMsg string
	diffCtrl  codeeditor.Diff
}

func NewDiffPanelState() *DiffPanelState {
	return &DiffPanelState{
		mode:   worktree.DiffModeWorking,
		layout: components.CodeDiffUnified,
	}
}

// SetThread updates the active thread context and triggers an asynchronous diff refresh.
func (d *DiffPanelState) SetThread(th *store.ThreadMeta, onUpdated func()) {
	d.mu.Lock()
	if th == nil {
		d.threadID = ""
		d.workDir = ""
		d.baseBranch = ""
		d.files = nil
		d.selectedPath = ""
		d.result = components.CodeDiffResult{}
		d.hunks = nil
		d.mu.Unlock()
		return
	}
	changed := d.threadID != th.ID || d.workDir != th.WorkDir
	d.threadID = th.ID
	d.workDir = th.WorkDir
	d.baseBranch = th.BaseBranch
	if changed {
		d.selectedPath = ""
		d.result = components.CodeDiffResult{}
		d.hunks = nil
	}
	d.mu.Unlock()
	d.RefreshAsync(onUpdated)
}

// RefreshAsync recomputes git diff summary and selected file full-file diff in the background.
func (d *DiffPanelState) RefreshAsync(onUpdated func()) {
	d.mu.Lock()
	workDir := d.workDir
	baseBranch := d.baseBranch
	mode := d.mode
	selPath := d.selectedPath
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
			d.loading = false
			d.errText = err.Error()
			d.mu.Unlock()
			if onUpdated != nil {
				onUpdated()
			}
			return
		}

		nextSel := selPath
		stillPresent := false
		for _, f := range files {
			if f.Path == nextSel {
				stillPresent = true
				break
			}
		}
		if !stillPresent {
			if len(files) > 0 {
				nextSel = files[0].Path
			} else {
				nextSel = ""
			}
		}

		var content worktree.FileDiffContent
		var diffRes components.CodeDiffResult
		var hunks []components.CodeDiffHunk
		if nextSel != "" {
			if loaded, lErr := worktree.LoadFileDiff(ctx, workDir, baseBranch, nextSel, mode); lErr == nil {
				content = loaded
				if !loaded.Binary && !loaded.TooLarge {
					diffRes = components.DiffCodeLines(loaded.LeftText, loaded.RightText)
					hunks = diffRes.Hunks(nil)
				}
			}
		}

		d.mu.Lock()
		if d.workDir == workDir && d.mode == mode {
			d.files = files
			d.selectedPath = nextSel
			d.content = content
			d.result = diffRes
			d.hunks = hunks
			d.loading = false
			d.errText = ""
			if len(hunks) > 0 {
				d.activeRow = hunks[0].Start
				d.diffCtrl.Code.RevealRow(hunks[0].Start)
			}
		}
		d.mu.Unlock()
		if onUpdated != nil {
			onUpdated()
		}
	}()
}

// Render paints the readonly Diff review panel inside Studio's right splitter pane.
func (d *DiffPanelState) Render(pal emui.EmberPalette, th *store.ThreadMeta, onUpdated func()) {
	d.mu.Lock()
	mode := d.mode
	layout := d.layout
	files := append([]worktree.DiffFileSummary(nil), d.files...)
	selectedPath := d.selectedPath
	content := d.content
	res := d.result
	hunks := append([]components.CodeDiffHunk(nil), d.hunks...)
	errText := d.errText
	workDir := d.workDir
	baseBranch := d.baseBranch
	d.mu.Unlock()

	ui.Column().Fill().Background(pal.BgCanvas).Children(func() {
		// Header: Mode switch (Working / Branch) + Layout switch (Unified / SideBySide) + Refresh
		ui.Row().FillWidth().Height(36).PadX(10).Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
			ui.Row().Items(ui.Center).Gap(4).Children(func() {
				if emui.SmallActionBtn(pal, "工作区", mode == worktree.DiffModeWorking, false, false).Clicked() {
					d.mu.Lock()
					d.mode = worktree.DiffModeWorking
					d.mu.Unlock()
					d.RefreshAsync(onUpdated)
				}
				if emui.SmallActionBtn(pal, "相对基线", mode == worktree.DiffModeBranch, false, false).Clicked() {
					d.mu.Lock()
					d.mode = worktree.DiffModeBranch
					d.mu.Unlock()
					d.RefreshAsync(onUpdated)
				}
			})

			ui.Row().Items(ui.Center).Gap(4).Children(func() {
				layoutLbl := "分栏"
				nextLayout := components.CodeDiffSideBySide
				if layout == components.CodeDiffSideBySide {
					layoutLbl = "统一"
					nextLayout = components.CodeDiffUnified
				}
				if emui.SmallActionBtn(pal, layoutLbl, false, false, false).Clicked() {
					d.mu.Lock()
					d.layout = nextLayout
					d.mu.Unlock()
				}
				if len(hunks) > 0 {
					if emui.SmallActionBtn(pal, "下一处", false, false, false).Clicked() {
						d.mu.Lock()
						if next, ok := d.result.NextHunk(d.activeRow, true); ok {
							d.activeRow = next.Start
							d.diffCtrl.Code.RevealRow(next.Start)
						} else if len(d.hunks) > 0 {
							d.activeRow = d.hunks[0].Start
							d.diffCtrl.Code.RevealRow(d.hunks[0].Start)
						}
						d.mu.Unlock()
					}
				}
				if emui.ToolbarIconBtn(pal, emui.IconRefresh, 12, "刷新 Diff", false, false).Clicked() {
					d.RefreshAsync(onUpdated)
				}
			})
		})
		ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)

		if errText != "" {
			ui.Column().FillWidth().Pad(8).Children(func() {
				emui.FeedbackBanner(pal, false, errText, func() {
					d.mu.Lock()
					d.errText = ""
					d.mu.Unlock()
				})
			})
		}

		if th == nil || workDir == "" {
			ui.Column().Grow(1).FillWidth().Center().Pad(16).Children(func() {
				ui.Text("选择或开始一个会话后查看代码变更").FontSize(11.5).Color(pal.TextMuted)
			})
			return
		}

		if len(files) == 0 {
			ui.Column().Grow(1).FillWidth().Center().Pad(16).Gap(6).Children(func() {
				ui.Text("工作区干净，暂无未提交变更").FontSize(12).Color(pal.TextSecondary)
			})
			return
		}

		// Changed file list strip
		ui.Scroll().FillWidth().MaxHeight(130).Children(func() {
			ui.Column().FillWidth().Pad(6).Gap(2).Children(func() {
				for _, f := range files {
					item := f
					isSel := item.Path == selectedPath
					row := ui.Row().FillWidth().PadX(7).PadY(4).Radius(5).Items(ui.Center).Justify(ui.Between).Gap(6).
						Hit(ui.ID(), "变更文件 "+item.Path).
						Hover(ui.Look{}.Background(pal.SurfaceHover))
					if isSel {
						row.Background(pal.SurfaceActive).Border(1, pal.BorderActive)
					}
					row.Children(func() {
						ui.Row().Grow(1).Items(ui.Center).Gap(5).Children(func() {
							stCol := pal.AmberText
							switch item.Status {
							case "A", "?":
								stCol = pal.EmeraldText
							case "D":
								stCol = pal.RoseText
							}
							ui.Text(item.Status).FontSize(10).Mono().Weight(gfx.WeightSemibold).Color(stCol)
							ui.Text(item.Path).FontSize(11).Mono().Color(pal.TextPrimary).Ellipsis()
						})
						if !item.Binary && !item.TooLarge {
							ui.Row().Shrink(0).Gap(4).Children(func() {
								if item.Added > 0 {
									ui.Text(fmt.Sprintf("+%d", item.Added)).FontSize(10).Mono().Color(pal.EmeraldText)
								}
								if item.Deleted > 0 {
									ui.Text(fmt.Sprintf("-%d", item.Deleted)).FontSize(10).Mono().Color(pal.RoseText)
								}
							})
						}
					})
					if row.Clicked() {
						d.mu.Lock()
						d.selectedPath = item.Path
						d.mu.Unlock()
						d.RefreshAsync(onUpdated)
					}
				}
			})
		})
		ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)

		// Main Diff body: full-file readonly Viva codeeditor.DiffView
		if content.Binary {
			ui.Column().Grow(1).FillWidth().Center().Pad(16).Children(func() {
				ui.Text("二进制文件不支持逐行文本对比").FontSize(11.5).Color(pal.TextMuted)
			})
		} else if content.TooLarge {
			ui.Column().Grow(1).FillWidth().Center().Pad(16).Children(func() {
				ui.Wrap(content.TooLargeReason).FontSize(11.5).Color(pal.TextMuted)
			})
		} else {
			// Build optional working-mode single-hunk revert gutter actions (Phase 4).
			var actions []components.CodeDiffGutterAction
			if mode == worktree.DiffModeWorking && d.OnRevertHunk != nil && len(hunks) > 0 {
				parts := d.diffCtrl.Parts()
				for i, h := range hunks {
					actID := parts.At(i + 1)
					actions = append(actions, components.CodeDiffGutterAction{
						Row:   h.Start,
						Left:  false,
						ID:    actID,
						Label: "回滚",
					})
				}
			}

			// Enforce strict read-only non-IME contract (TECH_SPEC_WORKBENCH §7.2).
			d.diffCtrl.Text = nil
			d.diffCtrl.Snapshot = components.CodeDiffSnapshot{
				Result:       res,
				Layout:       layout,
				Language:     content.Language,
				Highlight:    highlight.CodeDiffHighlighter(pal),
				AddedColor:   pal.EmeraldSoftBg,
				RemovedColor: pal.RoseSoftBg,
				FontSize:     11.5,
				MonoFace:     gfx.MonoSystem,
				ReadOnly:     true,
				ShowCaret:    false,
				Actions:      actions,
			}
			if len(actions) > 0 {
				d.diffCtrl.Pointer = func(ev gfx.PointerEvent) gfx.EventResult {
					if ev.Kind == gfx.PointerUp && ev.Button == gfx.PointerButtonPrimary {
						if idx, ok := ev.Target.In(d.diffCtrl.Parts()); ok && idx >= 1 && idx <= len(hunks) {
							hIdx := idx - 1
							go func() {
								if err := d.OnRevertHunk(workDir, selectedPath, hIdx); err != nil {
									d.mu.Lock()
									d.errText = err.Error()
									d.mu.Unlock()
								}
								d.RefreshAsync(onUpdated)
							}()
							return gfx.EventResult{Handled: true, Repaint: true}
						}
					}
					return d.diffCtrl.Code.Pointer(ev)
				}
			} else {
				d.diffCtrl.Pointer = nil
			}
			codeeditor.DiffView("代码差异 "+selectedPath, &d.diffCtrl).Grow(1).FillWidth()
		}

		// Optional Phase 4 quick git toolbar (stage / commit / merge back)
		if d.OnQuickGit != nil {
			ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)
			ui.Row().FillWidth().Pad(8).Items(ui.Center).Gap(6).Children(func() {
				ui.TextField(&d.commitMsg, "快捷提交说明", "提交说明...").Grow(1).FontSize(11)
				if emui.SmallActionBtn(pal, "暂存并提交", true, false, false).Clicked() {
					msg := d.commitMsg
					d.commitMsg = ""
					go func() {
						if err := d.OnQuickGit("commit", workDir, baseBranch, msg); err != nil {
							d.mu.Lock()
							d.errText = err.Error()
							d.mu.Unlock()
						}
						d.RefreshAsync(onUpdated)
					}()
				}
				if th.WorkspaceMode == store.WorkspaceModeWorktree && baseBranch != "" {
					if emui.SmallActionBtn(pal, "合并回 "+baseBranch, false, false, false).Clicked() {
						go func() {
							if err := d.OnQuickGit("merge", workDir, baseBranch, ""); err != nil {
								d.mu.Lock()
								d.errText = err.Error()
								d.mu.Unlock()
							}
							d.RefreshAsync(onUpdated)
						}()
					}
				}
			})
		}
	})
}
