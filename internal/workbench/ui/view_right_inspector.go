package ui

import (
	"fmt"
	"strings"
	"sync"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/store"
	"embermesh/internal/workbench/worktree"
)

// RightPanelTab identifies the active sub-tab inside Studio's right inspector pane.
type RightPanelTab string

const (
	RightTabChanges RightPanelTab = "changes"
	RightTabFiles   RightPanelTab = "files"
	RightTabSearch  RightPanelTab = "search"
)

// RightWorkspaceContext carries the active thread or draft workspace metadata for the right inspector.
type RightWorkspaceContext struct {
	ThreadID      string
	WorkDir       string
	BaseBranch    string
	WorkspaceMode store.WorkspaceMode
	IsDraft       bool
}

// RightInspectorCallbacks wires right-inspector file and review actions to StudioController.
type RightInspectorCallbacks struct {
	OnTabChanged     func(tab RightPanelTab)
	OnAttachFile     func(relPath string)
	OnInsertPath     func(relPath string)
	OnCopyPath       func(relPath string)
	OnOpenExternal   func(relPath string, line int)
	OnRevealInFolder func(relPath string)
	OnReviewComment  func(formatted string, sendNow bool)
	OnToast          func(ok bool, msg string)
}

// RightInspectorState unifies Changes (DiffPanelState + GitHistoryState), Files
// (FileExplorerState + FileViewerState), and Search (SearchPanelState) under a
// single 40px header inside Studio's right splitter pane.
type RightInspectorState struct {
	diff           *DiffPanelState
	history        *GitHistoryState
	explorer       *FileExplorerState
	viewer         *FileViewerState
	search         *SearchPanelState
	activeTab      RightPanelTab
	showingHistory bool
	ctx            RightWorkspaceContext
	callbacks      RightInspectorCallbacks
	fileSplit      ui.SplitterState
	treeCollapsed  bool
	onUpdatedMu    sync.Mutex
	onUpdated      func()
}

func (r *RightInspectorState) setOnUpdated(fn func()) {
	if fn == nil {
		return
	}
	r.onUpdatedMu.Lock()
	r.onUpdated = fn
	r.onUpdatedMu.Unlock()
}

func (r *RightInspectorState) getOnUpdated() func() {
	r.onUpdatedMu.Lock()
	fn := r.onUpdated
	r.onUpdatedMu.Unlock()
	return fn
}

// NewRightInspectorState builds a unified right inspector sharing diff, file explorer, file viewer, and search.
func NewRightInspectorState(diff *DiffPanelState, initialTab RightPanelTab, cbs RightInspectorCallbacks) *RightInspectorState {
	if diff == nil {
		diff = NewDiffPanelState()
	}
	r := &RightInspectorState{
		diff:      diff,
		activeTab: normalizeRightPanelTab(initialTab),
		callbacks: cbs,
		fileSplit: ui.SplitterState{Pos: 220},
	}

	r.history = NewGitHistoryState(GitHistoryCallbacks{
		OnOpenFile: func(relPath string) {
			r.OpenFile(relPath, 0, false, r.getOnUpdated())
		},
		OnToast: cbs.OnToast,
	})

	r.diff.OnOpenFile = func(relPath string) {
		r.OpenFile(relPath, 0, false, r.getOnUpdated())
	}
	r.diff.OnReviewComment = cbs.OnReviewComment
	r.diff.OnWorkspaceMutated = func() {
		onUpd := r.getOnUpdated()
		r.explorer.RefreshAsync(onUpd)
		r.viewer.NotifyDiskChanged(onUpd)
		r.history.MarkStale()
	}

	r.explorer = NewFileExplorerState(FileExplorerCallbacks{
		OnOpenFile: func(relPath string, startEdit bool) {
			r.OpenFile(relPath, 0, startEdit, r.getOnUpdated())
		},
		OnAttachFile: cbs.OnAttachFile,
		OnInsertPath: cbs.OnInsertPath,
		OnCopyPath:   r.copyRelPath,
		OnOpenExternal: func(relPath string) {
			r.openExternal(relPath, 0)
		},
		OnRevealInFolder: r.revealInFolder,
		OnPathCreated: func(relPath string, isDir bool) {
			onUpd := r.getOnUpdated()
			r.diff.RefreshAsync(onUpd)
			if !isDir {
				r.OpenFile(relPath, 0, true, onUpd)
			}
			if cbs.OnToast != nil {
				cbs.OnToast(true, "已创建 "+relPath)
			}
		},
		OnPathRenamed: func(oldRel, newRel string, isDir bool) {
			onUpd := r.getOnUpdated()
			r.viewer.NotifyPathRenamed(oldRel, newRel, isDir)
			r.diff.RefreshAsync(onUpd)
			if cbs.OnToast != nil {
				cbs.OnToast(true, "已重命名为 "+newRel)
			}
		},
		OnPathDeleted: func(relPath string, isDir bool) {
			onUpd := r.getOnUpdated()
			r.viewer.NotifyPathDeleted(relPath, isDir, onUpd)
			r.diff.RefreshAsync(onUpd)
			if cbs.OnToast != nil {
				cbs.OnToast(true, "已删除 "+relPath)
			}
		},
	})

	r.viewer = NewFileViewerState(FileViewerCallbacks{
		OnFileSaved: func(_ string) {
			onUpd := r.getOnUpdated()
			r.diff.RefreshAsync(onUpd)
			r.explorer.RefreshAsync(onUpd)
		},
		OnOpenFile: func(relPath string, line int) {
			r.OpenFile(relPath, line, false, r.getOnUpdated())
		},
		GetFileIndex: func(workDir string) (*worktree.WorkspaceFileIndex, uint64) {
			return r.FileIndexSnapshotFor(workDir, r.getOnUpdated())
		},
		OnAttachFile:    cbs.OnAttachFile,
		OnOpenExternal:  r.openExternal,
		OnReviewComment: cbs.OnReviewComment,
		OnToast:         cbs.OnToast,
	})

	r.search = NewSearchPanelState(func(relPath string, line int) {
		r.OpenFile(relPath, line, false, r.getOnUpdated())
	})

	return r
}

func normalizeRightPanelTab(tab RightPanelTab) RightPanelTab {
	switch tab {
	case RightTabFiles:
		return RightTabFiles
	case RightTabSearch:
		return RightTabSearch
	default:
		return RightTabChanges
	}
}

func (r *RightInspectorState) copyRelPath(relPath string) {
	if r.callbacks.OnCopyPath != nil {
		r.callbacks.OnCopyPath(relPath)
		return
	}
	_ = vapp.SetClipboardText(relPath)
	if r.callbacks.OnToast != nil {
		r.callbacks.OnToast(true, "已复制相对路径: "+relPath)
	}
}

func (r *RightInspectorState) openExternal(relPath string, line int) {
	if r.callbacks.OnOpenExternal != nil {
		r.callbacks.OnOpenExternal(relPath, line)
		return
	}
	wd := strings.TrimSpace(r.ctx.WorkDir)
	if wd == "" {
		return
	}
	absPath, _, err := worktree.ResolveWorkspacePath(wd, relPath)
	if err != nil {
		if r.callbacks.OnToast != nil {
			r.callbacks.OnToast(false, err.Error())
		}
		return
	}
	if err := worktree.OpenInEditor("", wd, absPath, line); err != nil && r.callbacks.OnToast != nil {
		r.callbacks.OnToast(false, err.Error())
	}
}

func (r *RightInspectorState) revealInFolder(relPath string) {
	if r.callbacks.OnRevealInFolder != nil {
		r.callbacks.OnRevealInFolder(relPath)
		return
	}
	wd := strings.TrimSpace(r.ctx.WorkDir)
	if wd == "" {
		return
	}
	absPath, _, err := worktree.ResolveWorkspacePath(wd, relPath)
	if err != nil {
		if r.callbacks.OnToast != nil {
			r.callbacks.OnToast(false, err.Error())
		}
		return
	}
	if err := worktree.RevealInFileManager(absPath); err != nil && r.callbacks.OnToast != nil {
		r.callbacks.OnToast(false, err.Error())
	}
}

func (r *RightInspectorState) diffThreadMeta() *store.ThreadMeta {
	if strings.TrimSpace(r.ctx.WorkDir) == "" {
		return nil
	}
	return &store.ThreadMeta{
		ID:            r.ctx.ThreadID,
		WorkDir:       r.ctx.WorkDir,
		BaseBranch:    r.ctx.BaseBranch,
		WorkspaceMode: r.ctx.WorkspaceMode,
	}
}

// SetWorkspace switches the active workspace across Changes, Commit History, File Explorer, File Viewer, and Search.
func (r *RightInspectorState) SetWorkspace(ctx RightWorkspaceContext, onUpdated func()) {
	r.setOnUpdated(onUpdated)
	if strings.TrimSpace(r.ctx.WorkDir) != strings.TrimSpace(ctx.WorkDir) {
		r.showingHistory = false
	}
	r.ctx = ctx
	r.diff.SetThread(r.diffThreadMeta(), onUpdated)
	r.history.SetWorkDir(ctx.WorkDir, onUpdated)
	r.explorer.SetWorkDir(ctx.WorkDir, onUpdated)
	r.viewer.SetWorkDir(ctx.WorkDir)
	r.search.SetWorkDir(ctx.WorkDir, onUpdated)
}

// RefreshWorkspace asynchronously refreshes git diff, commit history staleness, explorer tree, and open file disk states.
func (r *RightInspectorState) RefreshWorkspace(onUpdated func()) {
	r.setOnUpdated(onUpdated)
	r.diff.RefreshAsync(onUpdated)
	r.history.MarkStale()
	if r.activeTab == RightTabChanges && r.showingHistory {
		r.history.RefreshAsync(onUpdated)
	}
	r.explorer.RefreshAsync(onUpdated)
	r.viewer.NotifyDiskChanged(onUpdated)
}

// SetTab switches the active right-inspector tab and notifies OnTabChanged if it changed.
func (r *RightInspectorState) SetTab(tab RightPanelTab) {
	next := normalizeRightPanelTab(tab)
	if r.activeTab == next {
		return
	}
	r.activeTab = next
	if r.callbacks.OnTabChanged != nil {
		r.callbacks.OnTabChanged(next)
	}
}

// ActiveTab returns the currently selected right-inspector tab.
func (r *RightInspectorState) ActiveTab() RightPanelTab {
	return r.activeTab
}

// OpenSearch switches to the Search tab and focuses its query input on the next frame.
func (r *RightInspectorState) OpenSearch(onUpdated func()) {
	r.setOnUpdated(onUpdated)
	r.SetTab(RightTabSearch)
	r.search.RequestFocus()
	if onUpdated != nil {
		onUpdated()
	}
}

// SetLastTurnFiles forwards the latest turn's touched files to the Diff panel.
func (r *RightInspectorState) SetLastTurnFiles(paths []string, onUpdated func()) {
	r.setOnUpdated(onUpdated)
	r.diff.SetLastTurnFiles(paths, onUpdated)
}

// Close releases background search timers and contexts owned by the inspector.
func (r *RightInspectorState) Close() {
	if r.search != nil {
		r.search.Close()
	}
}

// FileIndexSnapshotFor forwards a non-blocking precompiled workspace file index request to the explorer.
func (r *RightInspectorState) FileIndexSnapshotFor(workDir string, onUpdated func()) (*worktree.WorkspaceFileIndex, uint64) {
	if r == nil || r.explorer == nil {
		return nil, 0
	}
	r.setOnUpdated(onUpdated)
	return r.explorer.FileIndexSnapshotFor(workDir, onUpdated)
}

// OpenFile switches to the Files tab, highlights relPath in the tree, and opens it in the viewer/editor.
func (r *RightInspectorState) OpenFile(relPath string, line int, startEdit bool, onUpdated func()) {
	r.setOnUpdated(onUpdated)
	r.SetTab(RightTabFiles)
	r.explorer.SetSelectedPath(relPath)
	r.viewer.OpenFile(relPath, line, startEdit, onUpdated)
}

// OpenDiffOrFile selects relPath in Changes when no specific line was requested and the file has a diff;
// otherwise opens relPath directly in the Files viewer/editor at line.
func (r *RightInspectorState) OpenDiffOrFile(relPath string, line int, onUpdated func()) {
	r.setOnUpdated(onUpdated)
	if line <= 0 && r.diff.HasChangedFile(relPath) {
		if r.diff.SelectFile(relPath, onUpdated) {
			r.showingHistory = false
			r.SetTab(RightTabChanges)
			return
		}
	}
	r.OpenFile(relPath, line, false, onUpdated)
}

// HandleKey routes panel-level shortcuts (Escape for CRUD/history/review draft, Ctrl/Cmd+S, Ctrl/Cmd+F).
func (r *RightInspectorState) HandleKey(ev gfx.KeyEvent, onUpdated func()) gfx.EventResult {
	r.setOnUpdated(onUpdated)
	switch r.activeTab {
	case RightTabFiles:
		if !ev.Release && ev.Key == gfx.KeyEscape && r.explorer.HandleEscape() {
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		return r.viewer.HandleShortcutKey(ev, onUpdated)
	case RightTabChanges:
		if !ev.Release && ev.Key == gfx.KeyEscape {
			if r.showingHistory {
				r.showingHistory = false
				return gfx.EventResult{Handled: true, Repaint: true}
			}
			if r.diff.reviewDraft.Open {
				r.diff.reviewDraft.Close()
				return gfx.EventResult{Handled: true, Repaint: true}
			}
			if r.diff.confirmDiscardPath != "" {
				r.diff.confirmDiscardPath = ""
				r.diff.confirmDiscardStatus = ""
				return gfx.EventResult{Handled: true, Repaint: true}
			}
		}
	}
	return gfx.EventResult{}
}

// Render paints the unified 40px header and the active Changes, Files, or Search inspector view.
func (r *RightInspectorState) Render(pal emui.EmberPalette, onUpdated func()) {
	r.setOnUpdated(onUpdated)
	sp := StudioPaletteFor(pal)

	ui.Column().Fill().Background(sp.BgSidebar).Children(func() {
		r.renderHeader(sp, onUpdated)
		ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)

		switch r.activeTab {
		case RightTabChanges:
			if r.showingHistory {
				r.history.Render(pal, onUpdated)
			} else {
				r.diff.RenderBody(pal, r.diffThreadMeta(), onUpdated)
			}
		case RightTabSearch:
			r.search.Render(pal, onUpdated)
		default:
			r.renderFilesBody(pal, onUpdated)
		}
	})
}

func (r *RightInspectorState) renderHeader(sp StudioPalette, onUpdated func()) {
	changedCount := r.diff.ChangedFileCount()
	hasDirty := r.viewer.HasDirtyTabs()
	hasOpenTabs := r.viewer.HasOpenTabs()

	ui.Row().FillWidth().Height(40).PadX(10).Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
		// Left: Segmented Changes | Files | Search pill tabs
		ui.Row().Pad(2).Radius(7).Background(sp.BgPill).Items(ui.Center).Gap(2).Children(func() {
			r.renderTabPill(sp, RightTabChanges, "变更", changedCount, false)
			r.renderTabPill(sp, RightTabFiles, "文件", 0, hasDirty)
			r.renderTabPill(sp, RightTabSearch, "搜索", 0, false)
		})

		// Right: Context-specific header controls
		switch r.activeTab {
		case RightTabChanges:
			ui.Row().Items(ui.Center).Gap(4).Children(func() {
				if studioGhostIconBtn(sp, emui.IconHistory, 12.5, "查看提交历史", r.showingHistory).Clicked() {
					r.showingHistory = !r.showingHistory
				}
				if r.showingHistory {
					if studioGhostIconBtn(sp, emui.IconRefresh, 12, "刷新提交历史", false).Clicked() {
						r.history.RefreshAsync(onUpdated)
					}
				} else {
					r.diff.RenderHeaderControls(sp, onUpdated)
				}
			})
		case RightTabSearch:
			ui.Row().Items(ui.Center).Gap(4).Children(func() {
				if studioGhostIconBtn(sp, emui.IconRefresh, 12, "重新搜索", false).Clicked() {
					r.search.SearchNow(onUpdated)
				}
			})
		default:
			ui.Row().Items(ui.Center).Gap(4).Children(func() {
				if hasOpenTabs {
					tip := "折叠文件树"
					if r.treeCollapsed {
						tip = "展开文件树"
					}
					if studioGhostIconBtn(sp, emui.IconFolder, 13, tip, !r.treeCollapsed).Clicked() {
						r.treeCollapsed = !r.treeCollapsed
					}
				}
				if studioGhostIconBtn(sp, emui.IconRefresh, 12, "刷新工作区文件", false).Clicked() {
					r.explorer.RefreshAsync(onUpdated)
					r.viewer.NotifyDiskChanged(onUpdated)
					r.diff.RefreshAsync(onUpdated)
				}
			})
		}
	})
}

func (r *RightInspectorState) renderTabPill(sp StudioPalette, tab RightPanelTab, label string, badge int, dirtyDot bool) {
	act := r.activeTab == tab
	fg := sp.Ink3
	if act {
		fg = sp.Ink1
	}
	btn := ui.Row().Height(22).PadX(8).Center().Radius(5).Gap(5).
		Hit(ui.ID(), "右侧面板标签 "+label).
		Hover(ui.Look{}.Background(sp.BgHover))
	if act {
		btn.Background(sp.BgActive)
	}
	btn.Children(func() {
		ui.Text(label).FontSize(11.5).Weight(gfx.WeightMedium).Color(fg)
		if badge > 0 {
			ui.Text(fmt.Sprintf("%d", badge)).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink3)
		}
		if dirtyDot {
			emui.StatusDot(5.5, sp.AccAmber)
		}
	})
	if btn.Clicked() {
		if tab == RightTabChanges && r.activeTab == RightTabChanges && r.showingHistory {
			r.showingHistory = false
		} else {
			r.SetTab(tab)
		}
	}
}

func (r *RightInspectorState) renderFilesBody(pal emui.EmberPalette, onUpdated func()) {
	gitStatus := r.diff.FileStatusMap()
	if !r.viewer.HasOpenTabs() {
		ui.Column().Grow(1).FillWidth().Children(func() {
			r.explorer.Render(pal, gitStatus, onUpdated)
		})
		return
	}
	if r.treeCollapsed {
		ui.Column().Grow(1).FillWidth().Children(func() {
			r.viewer.Render(pal, onUpdated)
		})
		return
	}

	ui.Column().Height(r.fileSplit.Pos).FillWidth().Children(func() {
		r.explorer.Render(pal, gitStatus, onUpdated)
	})
	ui.Splitter(&r.fileSplit).Mins(120, 180)
	ui.Column().Grow(1).FillWidth().Children(func() {
		r.viewer.Render(pal, onUpdated)
	})
}
