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
	mu               sync.Mutex
	threadID         string
	workDir          string
	baseBranch       string
	mode             worktree.DiffMode
	layout           components.CodeDiffLayout
	files            []worktree.DiffFileSummary
	selectedPath     string
	content          worktree.FileDiffContent
	result           components.CodeDiffResult
	hunks            []components.CodeDiffHunk
	pendingRevealRow int
	hasPendingReveal bool
	loading          bool
	errText          string

	// Optional Phase 4 callbacks for single-hunk revert and quick git actions.
	OnRevertHunk        func(workDir, relPath string, hunkIndex int) error
	OnRevertHunkByLines func(workDir, relPath string, rightStart, rightEnd int) error
	OnQuickGit          func(action, workDir, baseBranch, commitMsg string) error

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
		d.pendingRevealRow = 0
		d.hasPendingReveal = false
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
		d.selectedPath = ""
		d.result = components.CodeDiffResult{}
		d.hunks = nil
		d.pendingRevealRow = 0
		d.hasPendingReveal = false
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
				d.pendingRevealRow = hunks[0].Start
				d.hasPendingReveal = true
			} else {
				d.pendingRevealRow = 0
				d.hasPendingReveal = false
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
	pendingRevealRow := d.pendingRevealRow
	hasPendingReveal := d.hasPendingReveal
	d.hasPendingReveal = false
	errText := d.errText
	workDir := d.workDir
	baseBranch := d.baseBranch
	d.mu.Unlock()

	sp := BuildStudioPalette(pal)
	totalAdd, totalDel := 0, 0
	for _, f := range files {
		totalAdd += f.Added
		totalDel += f.Deleted
	}

	ui.Column().Fill().Background(sp.BgSidebar).Children(func() {
		// Prototype 40px Diff header: "变更 N +add -del" | Base toggle + Unified|Split segmented pill
		ui.Row().FillWidth().Height(40).PadX(12).Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
			ui.Row().Items(ui.Center).Gap(6).Children(func() {
				ui.Text("变更").FontSize(12).Weight(gfx.WeightSemibold).Color(sp.Ink1)
				ui.Text(fmt.Sprintf("%d", len(files))).FontSize(12).Color(sp.Ink3)
				if totalAdd > 0 || totalDel > 0 {
					ui.Row().Items(ui.Center).Gap(4).PadLeft(4).Children(func() {
						ui.Text(fmt.Sprintf("+%d", totalAdd)).FontSize(12).Color(sp.AccEmerald)
						ui.Text(fmt.Sprintf("-%d", totalDel)).FontSize(12).Color(sp.AccRose)
					})
				}
			})

			ui.Row().Items(ui.Center).Gap(6).Children(func() {
				baseLbl := "未提交"
				nextMode := worktree.DiffModeBranch
				if mode == worktree.DiffModeBranch {
					baseLbl = "相对基线"
					nextMode = worktree.DiffModeWorking
				}
				baseBtn := ui.Row().Height(24).PadX(7).Radius(6).Items(ui.Center).Gap(3).
					Hit(ui.ID(), "切换 Diff 对比基准").
					Tooltip("切换：未提交工作区 / 相对基线分支").
					Hover(ui.Look{}.Background(sp.BgHover))
				baseBtn.Children(func() {
					ui.Text(baseLbl).FontSize(11).Color(sp.Ink2)
					ui.Icon(emui.IconChevronDown).Size(10, 10).Color(sp.Ink3)
				})
				if baseBtn.Clicked() {
					d.mu.Lock()
					d.mode = nextMode
					d.mu.Unlock()
					d.RefreshAsync(onUpdated)
				}

				// Unified / Split borderless segmented pill
				ui.Row().Pad(2).Radius(7).Background(sp.BgPill).Items(ui.Center).Gap(2).Children(func() {
					for _, opt := range []struct {
						lbl string
						val components.CodeDiffLayout
					}{
						{"Unified", components.CodeDiffUnified},
						{"Split", components.CodeDiffSideBySide},
					} {
						act := layout == opt.val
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

				if studioGhostIconBtn(sp, emui.IconRefresh, 12, "刷新 Diff", false).Clicked() {
					d.RefreshAsync(onUpdated)
				}
			})
		})
		ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)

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

		// Changed file list strip (max 146px matching prototype)
		ui.Scroll().FillWidth().MaxHeight(146).Children(func() {
			ui.Column().FillWidth().PadX(8).PadY(6).Gap(2).Children(func() {
				for _, f := range files {
					item := f
					isSel := item.Path == selectedPath
					row := ui.Row().FillWidth().PadX(8).PadY(5).Radius(7).Items(ui.Center).Justify(ui.Between).Gap(6).
						Hit(ui.ID(), "变更文件 "+item.Path).
						Hover(ui.Look{}.Background(sp.BgHover))
					if isSel {
						row.Background(sp.BgActive)
					}
					row.Children(func() {
						ui.Row().Grow(1).Items(ui.Center).Gap(6).Children(func() {
							stCol := sp.AccAmber
							switch item.Status {
							case "A", "?":
								stCol = sp.AccEmerald
							case "D":
								stCol = sp.AccRose
							}
							ui.Text(item.Status).FontSize(11.5).MonoFace(emui.CodeMonoFace()).Weight(gfx.WeightSemibold).Color(stCol)
							ui.Text(item.Path).FontSize(11.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink1).Ellipsis()
						})
						if !item.Binary && !item.TooLarge {
							ui.Row().Shrink(0).Items(ui.Center).Gap(5).Children(func() {
								if item.Added > 0 {
									ui.Text(fmt.Sprintf("+%d", item.Added)).FontSize(11.5).MonoFace(emui.CodeMonoFace()).Color(sp.AccEmerald)
								}
								if item.Deleted > 0 {
									ui.Text(fmt.Sprintf("-%d", item.Deleted)).FontSize(11.5).MonoFace(emui.CodeMonoFace()).Color(sp.AccRose)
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
		ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)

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
			canRevert := mode == worktree.DiffModeWorking && (d.OnRevertHunkByLines != nil || d.OnRevertHunk != nil)
			if canRevert && len(hunks) > 0 {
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

			// Enforce strict read-only non-IME contract (TECH_SPEC_WORKBENCH §7.2) while supplying
			// Value = content.RightText so added & unchanged right-side lines render with full syntax highlighting.
			d.diffCtrl.Text = nil
			d.diffCtrl.Snapshot = components.CodeDiffSnapshot{
				Result:       res,
				Layout:       layout,
				Value:        content.RightText,
				Language:     content.Language,
				Highlight:    highlight.CodeDiffHighlighter(pal),
				AddedColor:   sp.TintEmerald,
				RemovedColor: sp.TintRose,
				FontSize:     11.5,
				MonoFace:     emui.CodeMonoFace(),
				ReadOnly:     true,
				ShowCaret:    false,
				Actions:      actions,
			}
			if hasPendingReveal {
				d.diffCtrl.Code.RevealRow(pendingRevealRow)
			}
			if len(actions) > 0 {
				d.diffCtrl.Pointer = func(ev gfx.PointerEvent) gfx.EventResult {
					if ev.Kind == gfx.PointerUp && ev.Button == gfx.PointerButtonPrimary {
						if idx, ok := ev.Target.In(d.diffCtrl.Parts()); ok && idx >= 1 && idx <= len(hunks) {
							hIdx := idx - 1
							rightStart, rightEnd := hunkRightLineRange(res, hunks[hIdx])
							go func() {
								var err error
								if d.OnRevertHunkByLines != nil {
									err = d.OnRevertHunkByLines(workDir, selectedPath, rightStart, rightEnd)
								} else if d.OnRevertHunk != nil {
									err = d.OnRevertHunk(workDir, selectedPath, hIdx)
								}
								if err != nil {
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
			ui.Column().Grow(1).FillWidth().Background(sp.BgCode).Children(func() {
				codeeditor.DiffView("代码差异 "+selectedPath, &d.diffCtrl).Grow(1).FillWidth()
			})
		}

		// Optional Phase 4 quick git toolbar (stage / commit / merge back)
		if d.OnQuickGit != nil {
			ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
			ui.Row().FillWidth().Pad(10).Items(ui.Center).Gap(6).Background(sp.BgSidebar).Children(func() {
				ui.TextField(&d.commitMsg, "快捷提交说明", "提交说明 (Commit message)…").Grow(1).FontSize(11.5)
				commitBtn := ui.Row().Height(30).PadX(12).Center().Radius(8).
					Background(sp.BtnPrimaryBg).
					Hit(ui.ID(), "暂存并提交").
					Hover(ui.Look{}.Background(pal.PrimaryBtnHoverBg))
				commitBtn.Children(func() {
					ui.Text("提交").FontSize(12).Weight(gfx.WeightMedium).Color(sp.BtnPrimaryFg)
				})
				if commitBtn.Clicked() {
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
					mergeBtn := ui.Row().Height(30).PadX(10).Center().Radius(8).
						Background(sp.BgPill).Border(1, sp.LineSubtle).
						Hit(ui.ID(), "合并回基线分支").
						Hover(ui.Look{}.Background(sp.BgActive))
					mergeBtn.Children(func() {
						ui.Text("合并回 " + baseBranch).FontSize(11.5).Color(sp.Ink2)
					})
					if mergeBtn.Clicked() {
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
