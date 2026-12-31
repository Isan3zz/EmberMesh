package ui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/codeeditor"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/highlight"
	"embermesh/internal/workbench/worktree"
)

const gitHistoryPageSize = 50

// GitHistoryCallbacks connects Git commit history browser actions back to the inspector.
type GitHistoryCallbacks struct {
	OnOpenFile func(relPath string)
	OnCopyHash func(hash string)
	OnToast    func(ok bool, msg string)
}

// GitHistoryState owns lazy-loaded Git commit history, per-commit changed files,
// and a strict read-only Viva codeeditor.Diff preview canvas.
type GitHistoryState struct {
	mu            sync.Mutex
	workDir       string
	generation    uint64
	commitSeq     uint64
	fileDiffSeq   uint64
	layout        components.CodeDiffLayout
	commits       []worktree.CommitSummary
	hasMore       bool
	loading       bool
	loadingMore   bool
	needsRefresh  bool
	selectedHash  string
	commitFiles   []worktree.DiffFileSummary
	filesLoading  bool
	selectedFile  string
	content       worktree.FileDiffContent
	result        components.CodeDiffResult
	hunks         []components.CodeDiffHunk
	diffLoading   bool
	pendingReveal int
	hasPendingRev bool
	diffRev       uint64
	errText       string
	callbacks     GitHistoryCallbacks

	// UI-thread state.
	diffCtrl      codeeditor.Diff
	activeHunkIdx int
	lastDiffRev   uint64
}

type gitHistoryRenderSnapshot struct {
	workDir       string
	layout        components.CodeDiffLayout
	commits       []worktree.CommitSummary
	hasMore       bool
	loading       bool
	loadingMore   bool
	needsRefresh  bool
	selectedHash  string
	commitFiles   []worktree.DiffFileSummary
	filesLoading  bool
	selectedFile  string
	content       worktree.FileDiffContent
	result        components.CodeDiffResult
	hunks         []components.CodeDiffHunk
	diffLoading   bool
	pendingReveal int
	hasPendingRev bool
	diffRev       uint64
	errText       string
}

// NewGitHistoryState creates a lazy-loaded Git commit history browser state.
func NewGitHistoryState(cbs GitHistoryCallbacks) *GitHistoryState {
	return &GitHistoryState{
		layout:    components.CodeDiffUnified,
		callbacks: cbs,
	}
}

// SetWorkDir switches the inspected workspace root, clearing cached commits and diffs.
// Refresh is deferred lazily until Render is next invoked.
func (h *GitHistoryState) SetWorkDir(workDir string, onUpdated func()) {
	clean := strings.TrimSpace(workDir)
	h.mu.Lock()
	if h.workDir == clean {
		h.mu.Unlock()
		return
	}
	h.generation++
	h.commitSeq++
	h.fileDiffSeq++
	h.workDir = clean
	h.commits = nil
	h.hasMore = false
	h.loading = false
	h.loadingMore = false
	h.needsRefresh = clean != ""
	h.selectedHash = ""
	h.commitFiles = nil
	h.filesLoading = false
	h.selectedFile = ""
	h.content = worktree.FileDiffContent{}
	h.result = components.CodeDiffResult{}
	h.hunks = nil
	h.diffLoading = false
	h.pendingReveal = 0
	h.hasPendingRev = false
	h.errText = ""
	h.diffRev++
	h.mu.Unlock()

	if onUpdated != nil {
		onUpdated()
	}
}

// MarkStale marks commit history for lazy reload on the next Render.
func (h *GitHistoryState) MarkStale() {
	h.mu.Lock()
	if h.workDir != "" {
		h.needsRefresh = true
	}
	h.mu.Unlock()
}

// RefreshAsync immediately reloads the first page of commits and automatically loads
// the top commit's changed files and first file diff.
func (h *GitHistoryState) RefreshAsync(onUpdated func()) {
	h.mu.Lock()
	workDir := h.workDir
	if workDir == "" {
		h.mu.Unlock()
		return
	}
	h.needsRefresh = false
	h.commitSeq++
	h.fileDiffSeq++
	gen := h.generation
	seq := h.commitSeq
	h.loading = true
	h.loadingMore = false
	h.errText = ""
	h.mu.Unlock()

	go func() {
		commits, hasMore, err := worktree.ListCommitHistory(context.Background(), workDir, gitHistoryPageSize, 0)
		if err != nil {
			h.mu.Lock()
			applied := h.generation == gen && h.commitSeq == seq && h.workDir == workDir
			if applied {
				h.loading = false
				h.errText = err.Error()
			}
			h.mu.Unlock()
			if applied && onUpdated != nil {
				onUpdated()
			}
			return
		}

		var firstHash string
		var fSeq uint64
		h.mu.Lock()
		applied := h.generation == gen && h.commitSeq == seq && h.workDir == workDir
		if applied {
			h.commits = commits
			h.hasMore = hasMore
			h.loading = false
			h.errText = ""
			h.commitFiles = nil
			h.selectedFile = ""
			h.content = worktree.FileDiffContent{}
			h.result = components.CodeDiffResult{}
			h.hunks = nil
			h.pendingReveal = 0
			h.hasPendingRev = false
			h.diffRev++
			if len(commits) > 0 {
				firstHash = commits[0].Hash
				h.selectedHash = firstHash
				h.filesLoading = true
				h.diffLoading = false
				h.fileDiffSeq++
				fSeq = h.fileDiffSeq
			} else {
				h.selectedHash = ""
				h.filesLoading = false
				h.diffLoading = false
			}
		}
		h.mu.Unlock()

		if !applied {
			return
		}
		if onUpdated != nil {
			onUpdated()
		}
		if firstHash != "" {
			h.loadCommitFilesWorker(gen, fSeq, workDir, firstHash, onUpdated)
		}
	}()
}

// LoadMoreAsync appends the next page of commits when more history is available.
func (h *GitHistoryState) LoadMoreAsync(onUpdated func()) {
	h.mu.Lock()
	if h.workDir == "" || !h.hasMore || h.loading || h.loadingMore {
		h.mu.Unlock()
		return
	}
	h.loadingMore = true
	gen := h.generation
	seq := h.commitSeq
	workDir := h.workDir
	skip := len(h.commits)
	h.mu.Unlock()

	go func() {
		more, hasMore, err := worktree.ListCommitHistory(context.Background(), workDir, gitHistoryPageSize, skip)
		h.mu.Lock()
		applied := h.generation == gen && h.commitSeq == seq && h.workDir == workDir
		if applied {
			h.loadingMore = false
			if err != nil {
				h.errText = err.Error()
			} else {
				h.commits = appendUniqueCommits(h.commits, more)
				h.hasMore = hasMore
			}
		}
		h.mu.Unlock()
		if applied && onUpdated != nil {
			onUpdated()
		}
	}()
}

func (h *GitHistoryState) selectCommitAsync(commitHash string, onUpdated func()) {
	h.mu.Lock()
	workDir := h.workDir
	if workDir == "" || commitHash == "" || h.selectedHash == commitHash {
		h.mu.Unlock()
		return
	}
	gen := h.generation
	h.fileDiffSeq++
	fSeq := h.fileDiffSeq
	h.selectedHash = commitHash
	h.commitFiles = nil
	h.filesLoading = true
	h.selectedFile = ""
	h.content = worktree.FileDiffContent{}
	h.result = components.CodeDiffResult{}
	h.hunks = nil
	h.diffLoading = false
	h.pendingReveal = 0
	h.hasPendingRev = false
	h.errText = ""
	h.diffRev++
	h.mu.Unlock()

	go h.loadCommitFilesWorker(gen, fSeq, workDir, commitHash, onUpdated)
}

func (h *GitHistoryState) selectFileAsync(relPath string, onUpdated func()) {
	h.mu.Lock()
	workDir := h.workDir
	commitHash := h.selectedHash
	if workDir == "" || commitHash == "" || relPath == "" || h.selectedFile == relPath {
		h.mu.Unlock()
		return
	}
	gen := h.generation
	h.fileDiffSeq++
	fSeq := h.fileDiffSeq
	h.selectedFile = relPath
	h.content = worktree.FileDiffContent{}
	h.result = components.CodeDiffResult{}
	h.hunks = nil
	h.diffLoading = true
	h.pendingReveal = 0
	h.hasPendingRev = false
	h.errText = ""
	h.diffRev++
	h.mu.Unlock()

	go h.loadCommitFileDiffWorker(gen, fSeq, workDir, commitHash, relPath, onUpdated)
}

func (h *GitHistoryState) loadCommitFilesWorker(gen, fSeq uint64, workDir, commitHash string, onUpdated func()) {
	files, err := worktree.LoadCommitFiles(context.Background(), workDir, commitHash)
	if err != nil {
		h.mu.Lock()
		applied := h.generation == gen && h.fileDiffSeq == fSeq && h.workDir == workDir && h.selectedHash == commitHash
		if applied {
			h.filesLoading = false
			h.diffLoading = false
			h.errText = err.Error()
		}
		h.mu.Unlock()
		if applied && onUpdated != nil {
			onUpdated()
		}
		return
	}

	firstFile := ""
	if len(files) > 0 {
		firstFile = files[0].Path
	}
	h.mu.Lock()
	applied := h.generation == gen && h.fileDiffSeq == fSeq && h.workDir == workDir && h.selectedHash == commitHash
	if applied {
		h.commitFiles = files
		h.filesLoading = false
		h.selectedFile = firstFile
		h.diffLoading = firstFile != ""
		h.content = worktree.FileDiffContent{}
		h.result = components.CodeDiffResult{}
		h.hunks = nil
		h.pendingReveal = 0
		h.hasPendingRev = false
		h.diffRev++
	}
	h.mu.Unlock()

	if !applied {
		return
	}
	if onUpdated != nil {
		onUpdated()
	}
	if firstFile != "" {
		h.loadCommitFileDiffWorker(gen, fSeq, workDir, commitHash, firstFile, onUpdated)
	}
}

func (h *GitHistoryState) loadCommitFileDiffWorker(gen, fSeq uint64, workDir, commitHash, relPath string, onUpdated func()) {
	content, err := worktree.LoadCommitFileDiff(context.Background(), workDir, commitHash, relPath)
	var diffRes components.CodeDiffResult
	var hunks []components.CodeDiffHunk
	if err == nil && !content.Binary && !content.TooLarge {
		diffRes = components.DiffCodeLines(content.LeftText, content.RightText)
		hunks = diffRes.Hunks(nil)
	}

	h.mu.Lock()
	applied := h.generation == gen && h.fileDiffSeq == fSeq && h.workDir == workDir &&
		h.selectedHash == commitHash && h.selectedFile == relPath
	if applied {
		h.diffLoading = false
		if err != nil {
			h.errText = err.Error()
			h.content = worktree.FileDiffContent{}
			h.result = components.CodeDiffResult{}
			h.hunks = nil
			h.pendingReveal = 0
			h.hasPendingRev = false
		} else {
			h.content = content
			h.result = diffRes
			h.hunks = hunks
			h.errText = ""
			if len(hunks) > 0 {
				h.pendingReveal = hunks[0].Start
				h.hasPendingRev = true
			} else {
				h.pendingReveal = 0
				h.hasPendingRev = false
			}
		}
		h.diffRev++
	}
	h.mu.Unlock()
	if applied && onUpdated != nil {
		onUpdated()
	}
}

func (h *GitHistoryState) takeRenderSnapshot() gitHistoryRenderSnapshot {
	h.mu.Lock()
	snap := gitHistoryRenderSnapshot{
		workDir:       h.workDir,
		layout:        h.layout,
		commits:       append([]worktree.CommitSummary(nil), h.commits...),
		hasMore:       h.hasMore,
		loading:       h.loading,
		loadingMore:   h.loadingMore,
		needsRefresh:  h.needsRefresh,
		selectedHash:  h.selectedHash,
		commitFiles:   append([]worktree.DiffFileSummary(nil), h.commitFiles...),
		filesLoading:  h.filesLoading,
		selectedFile:  h.selectedFile,
		content:       h.content,
		result:        h.result,
		hunks:         append([]components.CodeDiffHunk(nil), h.hunks...),
		diffLoading:   h.diffLoading,
		pendingReveal: h.pendingReveal,
		hasPendingRev: h.hasPendingRev,
		diffRev:       h.diffRev,
		errText:       h.errText,
	}
	h.hasPendingRev = false
	h.mu.Unlock()
	return snap
}

// Render paints the lazy-loaded Git commit history list, selected commit file strip, and readonly diff viewer.
func (h *GitHistoryState) Render(pal emui.EmberPalette, onUpdated func()) {
	snap := h.takeRenderSnapshot()
	if snap.diffRev != h.lastDiffRev {
		h.lastDiffRev = snap.diffRev
		h.activeHunkIdx = 0
	}
	h.activeHunkIdx = clampHunkIndex(h.activeHunkIdx, len(snap.hunks))
	sp := StudioPaletteFor(pal)

	ui.Column().Fill().Background(sp.BgSidebar).Children(func() {
		if snap.workDir == "" {
			ui.Column().Grow(1).FillWidth().Center().Pad(16).Children(func() {
				ui.Text("选择项目或开始会话后查看提交历史").FontSize(11.5).Color(pal.TextMuted)
			})
			return
		}

		if snap.needsRefresh {
			h.RefreshAsync(onUpdated)
			snap.loading = true
		}

		if snap.errText != "" {
			ui.Column().FillWidth().Pad(8).Children(func() {
				emui.FeedbackBanner(pal, false, snap.errText, func() {
					h.mu.Lock()
					h.errText = ""
					h.mu.Unlock()
				})
			})
		}

		if len(snap.commits) == 0 {
			msg := "当前工作区暂无提交记录"
			if snap.loading {
				msg = "正在加载提交历史…"
			}
			ui.Column().Grow(1).FillWidth().Center().Pad(16).Children(func() {
				ui.Text(msg).FontSize(11.5).Color(pal.TextMuted)
			})
			return
		}

		h.renderHistoryHeader(sp, snap)
		h.renderCommitList(sp, snap, onUpdated)
		ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
		h.renderSelectedCommitDetail(pal, sp, snap, onUpdated)
		ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
		h.renderHistoryDiffCanvas(pal, sp, snap)
	})
}

func (h *GitHistoryState) renderHistoryHeader(sp StudioPalette, snap gitHistoryRenderSnapshot) {
	ui.Row().FillWidth().Height(28).PadX(10).Items(ui.Center).Justify(ui.Between).Gap(6).
		Background(sp.BgSidebar).
		Children(func() {
			ui.Text(fmt.Sprintf("提交历史 · %d 条", len(snap.commits))).
				FontSize(11).Weight(gfx.WeightMedium).Color(sp.Ink2).Ellipsis()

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
						Hit(ui.ID(), "历史 Diff 视图 "+opt.lbl).
						Hover(ui.Look{}.Background(sp.BgHover))
					if act {
						seg.Background(sp.BgActive)
					}
					seg.Children(func() {
						ui.Text(opt.lbl).FontSize(10.5).Weight(gfx.WeightMedium).Color(fg)
					})
					if seg.Clicked() {
						h.mu.Lock()
						h.layout = opt.val
						h.mu.Unlock()
					}
				}
			})
		})
	ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
}

func (h *GitHistoryState) renderCommitList(sp StudioPalette, snap gitHistoryRenderSnapshot, onUpdated func()) {
	ui.Scroll().FillWidth().MaxHeight(164).Children(func() {
		ui.Column().FillWidth().PadX(8).PadY(5).Gap(2).Children(func() {
			for _, c := range snap.commits {
				isSel := c.Hash == snap.selectedHash
				h.renderCommitRow(sp, c, isSel, onUpdated)
			}
			if snap.hasMore {
				h.renderLoadMoreRow(sp, snap.loadingMore, onUpdated)
			}
		})
	})
}

func (h *GitHistoryState) renderCommitRow(
	sp StudioPalette,
	c worktree.CommitSummary,
	isSel bool,
	onUpdated func(),
) {
	row := ui.Row().FillWidth().PadX(8).PadY(5).Radius(6).Items(ui.Center).Justify(ui.Between).Gap(8).
		Hit(ui.ID(), "历史提交 "+c.ShortHash).
		Hover(ui.Look{}.Background(sp.BgHover))
	if isSel {
		row.Background(sp.BgActive)
	}
	hashCol := sp.AccSky
	subjCol := sp.Ink2
	if isSel {
		hashCol = sp.AccAmber
		subjCol = sp.Ink1
	}
	meta := formatCommitMeta(c.Author, formatRelativeCommitTime(c.AuthorUnix))
	row.Children(func() {
		ui.Row().Grow(1).Items(ui.Center).Gap(6).Clip().Children(func() {
			ui.Text(c.ShortHash).Shrink(0).FontSize(11).MonoFace(emui.CodeMonoFace()).Weight(gfx.WeightMedium).Color(hashCol)
			ui.Text(c.Subject).Grow(1).FontSize(11.5).Color(subjCol).Ellipsis()
		})
		if meta != "" {
			ui.Text(meta).Shrink(0).FontSize(10.5).Color(sp.Ink3)
		}
	})
	if row.Clicked() {
		h.selectCommitAsync(c.Hash, onUpdated)
	}
}

func (h *GitHistoryState) renderLoadMoreRow(sp StudioPalette, loadingMore bool, onUpdated func()) {
	label := "加载更多提交"
	if loadingMore {
		label = "正在加载更多提交…"
	}
	btn := ui.Row().FillWidth().Height(24).Center().Radius(6).Background(sp.BgPill)
	if loadingMore {
		btn.Opacity(0.5).HitWith(ui.ID(), "加载更多提交", gfx.HitOptions{Disabled: true})
	} else {
		btn.Hit(ui.ID(), "加载更多提交").Hover(ui.Look{}.Background(sp.BgHover))
	}
	btn.Children(func() {
		ui.Text(label).FontSize(10.5).Weight(gfx.WeightMedium).Color(sp.Ink2)
	})
	if btn.Clicked() && !loadingMore {
		h.LoadMoreAsync(onUpdated)
	}
}

func (h *GitHistoryState) renderSelectedCommitDetail(
	pal emui.EmberPalette,
	sp StudioPalette,
	snap gitHistoryRenderSnapshot,
	onUpdated func(),
) {
	selCommit, ok := findCommitByHash(snap.commits, snap.selectedHash)
	if !ok {
		return
	}

	ui.Column().FillWidth().MaxHeight(124).Background(sp.BgSidebar).Children(func() {
		ui.Row().FillWidth().Height(28).PadX(10).Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
			ui.Row().Grow(1).Items(ui.Center).Gap(6).Clip().Children(func() {
				ui.Text(selCommit.ShortHash).Shrink(0).FontSize(11).MonoFace(emui.CodeMonoFace()).Weight(gfx.WeightSemibold).Color(sp.AccSky)
				if selCommit.Decorations != "" {
					ui.Row().Height(18).PadX(6).Shrink(0).MaxWidth(120).Center().Radius(4).Background(sp.TintSky).Clip().Children(func() {
						ui.Text(selCommit.Decorations).FontSize(10).Weight(gfx.WeightMedium).Color(sp.AccSky).Ellipsis()
					})
				}
				ui.Text(selCommit.Subject).Grow(1).FontSize(11).Color(sp.Ink1).Ellipsis()
			})
			copyBtn := diffRowIconBtn(sp, emui.IconCopy, "复制提交 Hash", "复制完整 Commit Hash", false)
			if copyBtn.Clicked() {
				h.copyCommitHash(selCommit)
			}
		})

		if snap.filesLoading {
			ui.Row().FillWidth().PadX(10).PadY(6).Children(func() {
				ui.Text("正在加载提交变更文件…").FontSize(11).Color(pal.TextMuted)
			})
			return
		}
		if len(snap.commitFiles) == 0 {
			ui.Row().FillWidth().PadX(10).PadY(6).Children(func() {
				ui.Text("该提交无文件变更").FontSize(11).Color(pal.TextMuted)
			})
			return
		}

		ui.Scroll().FillWidth().MaxHeight(96).Children(func() {
			ui.Column().FillWidth().PadX(8).PadBottom(6).Gap(2).Children(func() {
				for _, f := range snap.commitFiles {
					h.renderCommitFileRow(sp, f, f.Path == snap.selectedFile, onUpdated)
				}
			})
		})
	})
}

func (h *GitHistoryState) renderCommitFileRow(
	sp StudioPalette,
	item worktree.DiffFileSummary,
	isSel bool,
	onUpdated func(),
) {
	row := ui.Row().FillWidth().PadX(8).PadY(4).Radius(6).Items(ui.Center).Justify(ui.Between).Gap(6).
		Hit(ui.ID(), "历史文件 "+item.Path).
		Hover(ui.Look{}.Background(sp.BgHover))
	if isSel {
		row.Background(sp.BgActive)
	}
	row.Children(func() {
		ui.Row().Grow(1).Items(ui.Center).Gap(6).Clip().Children(func() {
			ui.Text(item.Status).Shrink(0).FontSize(11).MonoFace(emui.CodeMonoFace()).Weight(gfx.WeightSemibold).Color(diffStatusColor(sp, item.Status))
			ui.Text(item.Path).Grow(1).FontSize(11).MonoFace(emui.CodeMonoFace()).Color(sp.Ink1).Ellipsis()
		})
		ui.Row().Shrink(0).Items(ui.Center).Gap(4).Children(func() {
			if !item.Binary && !item.TooLarge {
				if item.Added > 0 {
					ui.Text(fmt.Sprintf("+%d", item.Added)).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Color(sp.AccEmerald)
				}
				if item.Deleted > 0 {
					ui.Text(fmt.Sprintf("-%d", item.Deleted)).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Color(sp.AccRose)
				}
			}
			if item.Status != "D" && h.callbacks.OnOpenFile != nil {
				openBtn := diffRowIconBtn(sp, emui.IconFileText, "在文件面板打开历史文件 "+item.Path, "在文件面板打开", false)
				if openBtn.Clicked() {
					h.callbacks.OnOpenFile(item.Path)
				}
			}
		})
	})
	if row.Clicked() {
		h.selectFileAsync(item.Path, onUpdated)
	}
}

func (h *GitHistoryState) renderHistoryDiffCanvas(pal emui.EmberPalette, sp StudioPalette, snap gitHistoryRenderSnapshot) {
	if snap.diffLoading {
		ui.Column().Grow(1).FillWidth().Center().Pad(16).Children(func() {
			ui.Text("正在加载提交代码差异…").FontSize(11.5).Color(pal.TextMuted)
		})
		return
	}
	if snap.selectedFile == "" {
		ui.Column().Grow(1).FillWidth().Center().Pad(16).Children(func() {
			ui.Text("选择提交中的文件查看历史变更").FontSize(11.5).Color(pal.TextMuted)
		})
		return
	}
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

	h.renderHistoryHunkNavBar(sp, snap)

	// Strictly enforce read-only non-IME contract (Text=nil, ReadOnly=true, ShowCaret=false).
	h.diffCtrl.Text = nil
	h.diffCtrl.Pointer = nil
	h.diffCtrl.Snapshot = components.CodeDiffSnapshot{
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
	if snap.hasPendingRev {
		h.diffCtrl.Code.RevealRow(snap.pendingReveal)
	}
	ui.Column().Grow(1).FillWidth().Background(sp.BgCode).Children(func() {
		codeeditor.DiffView("历史代码差异 "+snap.selectedFile, &h.diffCtrl).Grow(1).FillWidth()
	})
}

func (h *GitHistoryState) renderHistoryHunkNavBar(sp StudioPalette, snap gitHistoryRenderSnapshot) {
	if len(snap.hunks) == 0 {
		return
	}
	idx := clampHunkIndex(h.activeHunkIdx, len(snap.hunks))
	h.activeHunkIdx = idx

	ui.Row().FillWidth().Height(26).PadX(10).Items(ui.Center).Justify(ui.Between).Gap(8).
		Background(sp.BgSidebar).
		Children(func() {
			ui.Row().Grow(1).Items(ui.Center).Gap(8).Clip().Children(func() {
				ui.Text(snap.selectedFile).FontSize(11).MonoFace(emui.CodeMonoFace()).Color(sp.Ink2).Ellipsis()
				ui.Text(fmt.Sprintf("第 %d/%d 处", idx+1, len(snap.hunks))).
					Shrink(0).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink3)
			})
			ui.Row().Shrink(0).Items(ui.Center).Gap(4).Children(func() {
				if diffRowIconBtn(sp, emui.IconChevronUp, "历史上一处变更", "上一处变更", false).Clicked() {
					next := idx - 1
					if next < 0 {
						next = len(snap.hunks) - 1
					}
					h.activeHunkIdx = next
					h.diffCtrl.Code.RevealRow(snap.hunks[next].Start)
				}
				if diffRowIconBtn(sp, emui.IconChevronDown, "历史下一处变更", "下一处变更", false).Clicked() {
					next := (idx + 1) % len(snap.hunks)
					h.activeHunkIdx = next
					h.diffCtrl.Code.RevealRow(snap.hunks[next].Start)
				}
			})
		})
	ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
}

func (h *GitHistoryState) copyCommitHash(c worktree.CommitSummary) {
	if h.callbacks.OnCopyHash != nil {
		h.callbacks.OnCopyHash(c.Hash)
		return
	}
	_ = vapp.SetClipboardText(c.Hash)
	if h.callbacks.OnToast != nil {
		h.callbacks.OnToast(true, "已复制提交 Hash: "+c.ShortHash)
	}
}

func findCommitByHash(commits []worktree.CommitSummary, hash string) (worktree.CommitSummary, bool) {
	for _, c := range commits {
		if c.Hash == hash {
			return c, true
		}
	}
	return worktree.CommitSummary{}, false
}

func appendUniqueCommits(existing, incoming []worktree.CommitSummary) []worktree.CommitSummary {
	if len(incoming) == 0 {
		return existing
	}
	seen := make(map[string]struct{}, len(existing))
	for _, c := range existing {
		seen[c.Hash] = struct{}{}
	}
	out := existing
	for _, c := range incoming {
		if _, dup := seen[c.Hash]; dup {
			continue
		}
		seen[c.Hash] = struct{}{}
		out = append(out, c)
	}
	return out
}

func formatCommitMeta(author, rel string) string {
	name := strings.TrimSpace(author)
	switch {
	case name != "" && rel != "":
		return name + " · " + rel
	case name != "":
		return name
	default:
		return rel
	}
}

func formatRelativeCommitTime(unixSec int64) string {
	return formatRelativeCommitTimeAt(unixSec, time.Now())
}

func formatRelativeCommitTimeAt(unixSec int64, now time.Time) string {
	if unixSec <= 0 {
		return ""
	}
	ts := time.Unix(unixSec, 0)
	diff := now.Sub(ts)
	if diff < time.Minute {
		return "刚刚"
	}
	if diff < time.Hour {
		return fmt.Sprintf("%d分钟前", int(diff.Minutes()))
	}
	if diff < 24*time.Hour {
		return fmt.Sprintf("%d小时前", int(diff.Hours()))
	}
	if diff < 30*24*time.Hour {
		return fmt.Sprintf("%d天前", int(diff.Hours()/24))
	}
	return ts.Format("2006-01-02")
}
