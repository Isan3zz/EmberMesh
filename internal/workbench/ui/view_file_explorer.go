package ui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path"
	"strings"
	"sync"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/worktree"
)

const (
	maxFilteredExplorerRows = 200
	explorerRowHeight       = 26
)

// FileExplorerCallbacks routes user actions from the workspace file tree and filter list.
type FileExplorerCallbacks struct {
	OnOpenFile       func(relPath string, startEdit bool)
	OnAttachFile     func(relPath string)
	OnInsertPath     func(relPath string)
	OnCopyPath       func(relPath string)
	OnOpenExternal   func(relPath string)
	OnRevealInFolder func(relPath string)
	OnPathCreated    func(relPath string, isDir bool)
	OnPathRenamed    func(oldRel, newRel string, isDir bool)
	OnPathDeleted    func(relPath string, isDir bool)
}

type explorerRow struct {
	entry    worktree.FileEntry
	depth    int
	expanded bool
	loading  bool
	key      int
}

// FileExplorerState manages a lazy-loaded Viva ui.Tree workspace browser and filename filter.
type FileExplorerState struct {
	mu              sync.Mutex
	workDir         string
	generation      uint64
	children        map[string][]worktree.FileEntry
	expanded        map[string]bool
	loadingDirs     map[string]bool
	rootLoaded      bool
	rootLoading     bool
	errText         string
	allFiles        []string
	allFilesIndex   *worktree.WorkspaceFileIndex
	allFilesLoaded  bool
	allFilesLoading bool
	allFilesFailed  bool
	allFilesRev     uint64
	hasActiveFilter bool
	crudSeq         uint64
	pendingCrud     *explorerCrudResult

	// UI-thread state.
	tree             ui.TreeState
	rows             []explorerRow
	keyByPath        map[string]int
	nextKey          int
	selectedPath     string
	filterText       string
	lastActiveFilter bool
	menuPath         string
	menuOpen         bool
	crud             explorerCrudState
	activeSp         StudioPalette
	activeGitStatus  map[string]string
	activeDirDirty   map[string]bool
	activeOnUpdated  func()
	callbacks        FileExplorerCallbacks
}

// NewFileExplorerState constructs a workspace file explorer backed by worktree.ListDir.
func NewFileExplorerState(cbs FileExplorerCallbacks) *FileExplorerState {
	f := &FileExplorerState{
		children:    make(map[string][]worktree.FileEntry),
		expanded:    make(map[string]bool),
		loadingDirs: make(map[string]bool),
		keyByPath:   make(map[string]int),
		callbacks:   cbs,
	}
	f.tree.Node = f.treeNode
	f.tree.Key = f.treeKey
	f.tree.RowHeight = explorerRowHeight
	f.tree.Indent = 14
	return f
}

// SetWorkDir switches the browsed workspace root, resetting caches and loading the root asynchronously.
func (f *FileExplorerState) SetWorkDir(workDir string, onUpdated func()) {
	clean := strings.TrimSpace(workDir)
	f.mu.Lock()
	if f.workDir == clean {
		needsLoad := clean != "" && !f.rootLoaded && !f.rootLoading
		f.mu.Unlock()
		if needsLoad {
			f.loadDirAsync("", onUpdated)
		}
		return
	}
	f.generation++
	f.workDir = clean
	f.children = make(map[string][]worktree.FileEntry)
	f.expanded = make(map[string]bool)
	f.loadingDirs = make(map[string]bool)
	f.rootLoaded = false
	f.rootLoading = false
	f.errText = ""
	f.allFiles = nil
	f.allFilesIndex = nil
	f.allFilesLoaded = false
	f.allFilesLoading = false
	f.allFilesFailed = false
	f.allFilesRev++
	f.hasActiveFilter = false
	f.crudSeq++
	f.pendingCrud = nil
	f.mu.Unlock()

	f.rows = f.rows[:0]
	f.keyByPath = make(map[string]int)
	f.nextKey = 0
	f.selectedPath = ""
	f.filterText = ""
	f.lastActiveFilter = false
	f.menuPath = ""
	f.menuOpen = false
	f.crud.close()

	if clean != "" {
		f.loadDirAsync("", onUpdated)
	} else if onUpdated != nil {
		onUpdated()
	}
}

// SetSelectedPath highlights relPath in the explorer tree.
func (f *FileExplorerState) SetSelectedPath(relPath string) {
	f.selectedPath = strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"), "./")
}

// RefreshAsync reloads the root directory, all expanded directories, and the flat file index if active.
func (f *FileExplorerState) RefreshAsync(onUpdated func()) {
	f.mu.Lock()
	workDir := f.workDir
	gen := f.generation
	if workDir == "" {
		f.mu.Unlock()
		return
	}
	dirs := make([]string, 1, 1+len(f.expanded))
	dirs[0] = ""
	for dir, open := range f.expanded {
		if open && dir != "" {
			dirs = append(dirs, dir)
		}
	}
	reloadIndex := f.allFilesLoaded || f.hasActiveFilter || f.allFilesFailed
	f.mu.Unlock()

	go func() {
		loaded := make(map[string][]worktree.FileEntry, len(dirs))
		var removedDirs []string
		var rootErr error
		for _, dir := range dirs {
			entries, err := worktree.ListDir(workDir, dir)
			if err != nil {
				if dir == "" {
					rootErr = err
				} else if errors.Is(err, os.ErrNotExist) {
					removedDirs = append(removedDirs, dir)
				}
				continue
			}
			loaded[dir] = entries
		}

		var idxFiles []string
		var compiledIdx *worktree.WorkspaceFileIndex
		var idxOK bool
		if reloadIndex {
			if list, err := worktree.ListWorkspaceFiles(context.Background(), workDir, worktree.DefaultMaxIndexFiles); err == nil {
				idxFiles = list
				compiledIdx = worktree.NewWorkspaceFileIndex(workDir, list, len(list) < worktree.DefaultMaxIndexFiles)
				idxOK = true
			}
		}

		f.mu.Lock()
		if f.generation == gen && f.workDir == workDir {
			if rootErr != nil {
				f.errText = rootErr.Error()
			} else {
				f.errText = ""
				f.rootLoaded = true
			}
			for _, dir := range removedDirs {
				delete(f.children, dir)
				delete(f.expanded, dir)
				delete(f.loadingDirs, dir)
			}
			for dir, entries := range loaded {
				f.children[dir] = entries
				delete(f.loadingDirs, dir)
			}
			f.rootLoading = false
			if idxOK {
				f.allFiles = idxFiles
				f.allFilesIndex = compiledIdx
				f.allFilesLoaded = true
				f.allFilesLoading = false
				f.allFilesFailed = false
				f.allFilesRev++
			}
		}
		f.mu.Unlock()
		if onUpdated != nil {
			onUpdated()
		}
	}()
}

func (f *FileExplorerState) loadDirAsync(relDir string, onUpdated func()) {
	f.mu.Lock()
	workDir := f.workDir
	gen := f.generation
	if workDir == "" || f.loadingDirs[relDir] {
		f.mu.Unlock()
		return
	}
	f.loadingDirs[relDir] = true
	if relDir == "" {
		f.rootLoading = true
	}
	f.mu.Unlock()

	go func() {
		entries, err := worktree.ListDir(workDir, relDir)
		f.mu.Lock()
		if f.generation == gen && f.workDir == workDir {
			delete(f.loadingDirs, relDir)
			if relDir == "" {
				f.rootLoading = false
				f.rootLoaded = true
			}
			if err != nil {
				f.errText = err.Error()
			} else {
				f.children[relDir] = entries
				if relDir == "" {
					f.errText = ""
				}
			}
		}
		f.mu.Unlock()
		if onUpdated != nil {
			onUpdated()
		}
	}()
}

// FileIndexSnapshotFor returns the precompiled immutable workspace file index and revision for
// workDir without blocking the UI thread. When workDir matches the active explorer root and the
// index has not yet been loaded, it triggers one asynchronous background load and invokes onUpdated.
func (f *FileExplorerState) FileIndexSnapshotFor(workDir string, onUpdated func()) (*worktree.WorkspaceFileIndex, uint64) {
	clean := strings.TrimSpace(workDir)
	if clean == "" {
		return nil, 0
	}
	f.mu.Lock()
	if f.workDir != clean {
		f.mu.Unlock()
		return nil, 0
	}
	if f.allFilesLoaded {
		idx := f.allFilesIndex
		rev := f.allFilesRev
		f.mu.Unlock()
		return idx, rev
	}
	rev := f.allFilesRev
	shouldLoad := !f.allFilesLoading && !f.allFilesFailed
	f.mu.Unlock()
	if shouldLoad {
		f.ensureFileIndexAsync(onUpdated)
	}
	return nil, rev
}

func (f *FileExplorerState) ensureFileIndexAsync(onUpdated func()) {
	f.mu.Lock()
	workDir := f.workDir
	gen := f.generation
	if workDir == "" || f.allFilesLoaded || f.allFilesLoading || f.allFilesFailed {
		f.mu.Unlock()
		return
	}
	f.allFilesLoading = true
	f.mu.Unlock()

	go func() {
		files, err := worktree.ListWorkspaceFiles(context.Background(), workDir, worktree.DefaultMaxIndexFiles)
		var compiledIdx *worktree.WorkspaceFileIndex
		if err == nil {
			compiledIdx = worktree.NewWorkspaceFileIndex(workDir, files, len(files) < worktree.DefaultMaxIndexFiles)
		}
		notify := false
		f.mu.Lock()
		if f.generation == gen && f.workDir == workDir {
			f.allFilesLoading = false
			if err == nil {
				f.allFiles = files
				f.allFilesIndex = compiledIdx
				f.allFilesLoaded = true
				f.allFilesFailed = false
				f.allFilesRev++
				notify = true
			} else {
				f.allFilesFailed = true
			}
		}
		f.mu.Unlock()
		if notify && onUpdated != nil {
			onUpdated()
		}
	}()
}

func (f *FileExplorerState) toggleDir(relDir string, onUpdated func()) {
	f.mu.Lock()
	next := !f.expanded[relDir]
	f.expanded[relDir] = next
	_, loaded := f.children[relDir]
	f.mu.Unlock()

	if next && !loaded {
		f.loadDirAsync(relDir, onUpdated)
	}
}

func (f *FileExplorerState) keyForPath(relPath string) int {
	if k, ok := f.keyByPath[relPath]; ok && k > 0 && k <= math.MaxInt32 {
		return k
	}
	if f.nextKey >= math.MaxInt32 {
		f.keyByPath = make(map[string]int)
		f.nextKey = 0
	}
	f.nextKey++
	f.keyByPath[relPath] = f.nextKey
	return f.nextKey
}

func (f *FileExplorerState) rebuildVisibleRows() {
	f.mu.Lock()
	childrenSnap := make(map[string][]worktree.FileEntry, len(f.children))
	for k, v := range f.children {
		childrenSnap[k] = v
	}
	expandedSnap := make(map[string]bool, len(f.expanded))
	for k, v := range f.expanded {
		if v {
			expandedSnap[k] = true
		}
	}
	loadingSnap := make(map[string]bool, len(f.loadingDirs))
	for k, v := range f.loadingDirs {
		if v {
			loadingSnap[k] = true
		}
	}
	f.mu.Unlock()

	f.rows = f.rows[:0]
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		for _, entry := range childrenSnap[dir] {
			exp := entry.IsDir && expandedSnap[entry.RelPath]
			loading := entry.IsDir && loadingSnap[entry.RelPath]
			f.rows = append(f.rows, explorerRow{
				entry:    entry,
				depth:    depth,
				expanded: exp,
				loading:  loading,
				key:      f.keyForPath(entry.RelPath),
			})
			if exp {
				walk(entry.RelPath, depth+1)
			}
		}
	}
	walk("", 0)
}

func (f *FileExplorerState) treeNode(i int) ui.TreeNode {
	if i < 0 || i >= len(f.rows) {
		return ui.TreeNode{Height: explorerRowHeight}
	}
	r := f.rows[i]
	return ui.TreeNode{
		Depth:    r.depth,
		Branch:   r.entry.IsDir,
		Expanded: r.expanded,
		Selected: r.entry.RelPath == f.selectedPath,
		Loading:  r.loading,
		Height:   explorerRowHeight,
	}
}

func (f *FileExplorerState) treeKey(i int) int {
	if i < 0 || i >= len(f.rows) {
		return 0
	}
	return f.rows[i].key
}

func (f *FileExplorerState) treeLabel(i int) string {
	if i < 0 || i >= len(f.rows) {
		return ""
	}
	return f.rows[i].entry.Name
}

func (f *FileExplorerState) treeRowContent(i int) {
	if i < 0 || i >= len(f.rows) {
		return
	}
	r := f.rows[i]
	sp := f.activeSp
	moreID := ui.ID()
	if f.menuPath == r.entry.RelPath && !f.menuOpen {
		f.menuPath = ""
	}
	rowHovered := false
	if canvas := ui.Canvas(); canvas != nil {
		hov := canvas.Hovered()
		rowHovered = hov != (gfx.ID{}) && (hov == f.tree.RowID(i) || hov == f.tree.DisclosureID(i) || hov == moreID)
	}
	menuOpen := f.menuPath == r.entry.RelPath && f.menuOpen
	status := f.activeGitStatus[r.entry.RelPath]
	dirDirty := r.entry.IsDir && f.activeDirDirty[r.entry.RelPath]

	ui.Row().Grow(1).FillHeight().Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
		ui.Row().Grow(1).Items(ui.Center).Gap(6).Children(func() {
			ic, icCol := explorerEntryIcon(sp, r.entry, status, dirDirty)
			ui.Icon(ic).Size(13, 13).Color(icCol)
			nameCol := explorerNameColor(sp, status, r.entry.RelPath == f.selectedPath)
			ui.Text(r.entry.Name).FontSize(12).Color(nameCol).Ellipsis()
		})
		f.renderRowTrailing(sp, r.entry, r.expanded, status, dirDirty, moreID, rowHovered || menuOpen, menuOpen)
	})
}

func (f *FileExplorerState) renderRowTrailing(
	sp StudioPalette,
	entry worktree.FileEntry,
	expanded bool,
	status string,
	dirDirty bool,
	moreID gfx.ID,
	showMenuBtn bool,
	menuOpen bool,
) {
	ui.Row().Shrink(0).Items(ui.Center).Gap(4).Children(func() {
		if status != "" {
			ui.Text(status).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Weight(gfx.WeightSemibold).Color(diffStatusColor(sp, status))
		} else if dirDirty {
			emui.StatusDot(5, sp.AccAmber)
		}
		if showMenuBtn {
			moreBtn := ui.Row().Size(18, 18).Center().Radius(5).
				Hit(moreID, "文件操作 "+entry.RelPath).
				Tooltip("更多操作").
				Hover(ui.Look{}.Background(sp.BgActive))
			if menuOpen {
				moreBtn.Background(sp.BgActive)
			}
			moreBtn.Children(func() {
				ui.Icon(emui.IconMoreHorizontal).Size(12, 12).Color(sp.Ink2)
			})
			if moreBtn.Clicked() {
				if f.menuPath == entry.RelPath && f.menuOpen {
					f.menuOpen = false
					f.menuPath = ""
				} else {
					f.menuPath = entry.RelPath
					f.menuOpen = true
				}
			}
			if f.menuPath == entry.RelPath {
				ui.Menu(moreBtn, &f.menuOpen, func(m *ui.MenuItems) {
					m.Beside()
					m.WidthRange(164, 240)
					f.populateRowMenu(m, entry, expanded)
				})
			}
		}
	})
}

func (f *FileExplorerState) populateRowMenu(m *ui.MenuItems, entry worktree.FileEntry, expanded bool) {
	if entry.IsDir {
		f.populateDirRowMenu(m, entry, expanded)
		return
	}
	f.populateFileRowMenu(m, entry)
}

func (f *FileExplorerState) populateDirRowMenu(m *ui.MenuItems, entry worktree.FileEntry, expanded bool) {
	toggleLbl := "展开"
	if expanded {
		toggleLbl = "折叠"
	}
	if m.Item(toggleLbl).Icon(emui.IconFolder).Clicked() {
		f.toggleDir(entry.RelPath, f.activeOnUpdated)
	}
	if m.Item("新建文件").Icon(emui.IconFilePlus).Clicked() {
		f.beginCreateFile(entry.RelPath)
	}
	if m.Item("新建文件夹").Icon(emui.IconFolderPlus).Clicked() {
		f.beginCreateDir(entry.RelPath)
	}
	m.Separator()
	if m.Item("重命名").Icon(emui.IconPencil).Clicked() {
		f.beginRename(entry.RelPath, true)
	}
	if m.Item("删除").Icon(emui.IconTrash).Clicked() {
		f.beginDelete(entry.RelPath, true)
	}
	if f.callbacks.OnCopyPath != nil || f.callbacks.OnRevealInFolder != nil {
		m.Separator()
		if f.callbacks.OnCopyPath != nil && m.Item("复制相对路径").Icon(emui.IconCopy).Clicked() {
			f.callbacks.OnCopyPath(entry.RelPath)
		}
		if f.callbacks.OnRevealInFolder != nil && m.Item("在文件夹中显示").Icon(emui.IconExternalLink).Clicked() {
			f.callbacks.OnRevealInFolder(entry.RelPath)
		}
	}
}

func (f *FileExplorerState) populateFileRowMenu(m *ui.MenuItems, entry worktree.FileEntry) {
	if f.callbacks.OnOpenFile != nil {
		if m.Item("打开文件").Icon(emui.IconEye).Clicked() {
			f.selectedPath = entry.RelPath
			f.callbacks.OnOpenFile(entry.RelPath, false)
		}
		if m.Item("编辑文件").Icon(emui.IconPencil).Clicked() {
			f.selectedPath = entry.RelPath
			f.callbacks.OnOpenFile(entry.RelPath, true)
		}
	}
	if f.callbacks.OnAttachFile != nil && m.Item("添加为对话附件").Icon(emui.IconPlus).Clicked() {
		f.callbacks.OnAttachFile(entry.RelPath)
	}
	if f.callbacks.OnInsertPath != nil && m.Item("插入路径到输入框").Icon(emui.IconArrowRight).Clicked() {
		f.callbacks.OnInsertPath(entry.RelPath)
	}
	if f.callbacks.OnCopyPath != nil && m.Item("复制相对路径").Icon(emui.IconCopy).Clicked() {
		f.callbacks.OnCopyPath(entry.RelPath)
	}
	m.Separator()
	if m.Item("重命名").Icon(emui.IconPencil).Clicked() {
		f.beginRename(entry.RelPath, false)
	}
	if m.Item("删除").Icon(emui.IconTrash).Clicked() {
		f.beginDelete(entry.RelPath, false)
	}
	if f.callbacks.OnOpenExternal != nil || f.callbacks.OnRevealInFolder != nil {
		m.Separator()
		if f.callbacks.OnOpenExternal != nil && m.Item("在外部编辑器中打开").Icon(emui.IconExternalLink).Clicked() {
			f.callbacks.OnOpenExternal(entry.RelPath)
		}
		if f.callbacks.OnRevealInFolder != nil && m.Item("在文件夹中显示").Icon(emui.IconFolder).Clicked() {
			f.callbacks.OnRevealInFolder(entry.RelPath)
		}
	}
}

// Render paints the filter input and lazy directory tree (or flat filtered match list).
func (f *FileExplorerState) Render(pal emui.EmberPalette, gitStatus map[string]string, onUpdated func()) {
	f.consumePendingCrud(onUpdated)

	sp := StudioPaletteFor(pal)
	f.activeSp = sp
	f.activeGitStatus = gitStatus
	f.activeDirDirty = buildDirtyDirSet(gitStatus)
	f.activeOnUpdated = onUpdated
	f.tree.SelectedColor = sp.BgActive
	f.tree.SelectedForeground = sp.Ink2

	f.mu.Lock()
	workDir := f.workDir
	errText := f.errText
	rootLoading := f.rootLoading
	f.mu.Unlock()

	ui.Column().Fill().Background(sp.BgSidebar).Children(func() {
		if workDir == "" {
			ui.Column().Grow(1).FillWidth().Center().Pad(16).Children(func() {
				ui.Text("选择项目或开始会话后浏览工作区文件").FontSize(11.5).Color(pal.TextMuted)
			})
			return
		}

		f.renderFilterBar(sp)
		ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
		f.renderCrudStrip(pal, sp, onUpdated)

		if errText != "" {
			ui.Column().FillWidth().Pad(8).Children(func() {
				emui.FeedbackBanner(pal, false, errText, func() {
					f.mu.Lock()
					f.errText = ""
					f.mu.Unlock()
				})
			})
		}

		query := strings.TrimSpace(f.filterText)
		activeFilter := query != ""
		if activeFilter != f.lastActiveFilter {
			f.lastActiveFilter = activeFilter
			f.mu.Lock()
			f.hasActiveFilter = activeFilter
			f.mu.Unlock()
		}
		if activeFilter {
			f.renderFilteredList(pal, sp, query, onUpdated)
			return
		}

		f.renderTreeBody(pal, rootLoading, onUpdated)
	})
}

func (f *FileExplorerState) renderFilterBar(sp StudioPalette) {
	ui.Row().FillWidth().PadX(8).PadY(6).Items(ui.Center).Gap(4).Children(func() {
		ui.Icon(emui.IconSearch).Size(12.5, 12.5).Color(sp.Ink3)
		ui.TextField(&f.filterText, "筛选工作区文件", "筛选文件名…").Grow(1).FontSize(11.5)
		if f.filterText != "" {
			clearBtn := ui.Row().Size(20, 20).Center().Radius(5).
				Hit(ui.ID(), "清除文件筛选").
				Tooltip("清除筛选").
				Hover(ui.Look{}.Background(sp.BgHover))
			clearBtn.Children(func() {
				ui.Icon(emui.IconClose).Size(10, 10).Color(sp.Ink3)
			})
			if clearBtn.Clicked() {
				f.filterText = ""
			}
		}
		f.renderFilterBarCrudButtons(sp)
	})
}

func (f *FileExplorerState) renderTreeBody(pal emui.EmberPalette, rootLoading bool, onUpdated func()) {
	f.rebuildVisibleRows()
	if len(f.rows) == 0 {
		msg := "工作区目录为空"
		if rootLoading {
			msg = "正在读取工作区文件…"
		}
		ui.Column().Grow(1).FillWidth().Center().Pad(16).Children(func() {
			ui.Text(msg).FontSize(11.5).Color(pal.TextMuted)
		})
		return
	}

	ui.Tree(&f.tree, len(f.rows), f.treeLabel, f.treeRowContent).Grow(1).FillWidth()
	if idx, ok := f.tree.Toggled(); ok && idx >= 0 && idx < len(f.rows) {
		if row := f.rows[idx]; row.entry.IsDir {
			f.toggleDir(row.entry.RelPath, onUpdated)
		}
	} else if idx, ok := f.tree.Chosen(); ok && idx >= 0 && idx < len(f.rows) {
		row := f.rows[idx]
		f.selectedPath = row.entry.RelPath
		if row.entry.IsDir {
			f.toggleDir(row.entry.RelPath, onUpdated)
		} else if f.callbacks.OnOpenFile != nil {
			f.callbacks.OnOpenFile(row.entry.RelPath, false)
		}
	}
}

func (f *FileExplorerState) renderFilteredList(pal emui.EmberPalette, sp StudioPalette, query string, onUpdated func()) {
	f.ensureFileIndexAsync(onUpdated)

	f.mu.Lock()
	allFiles := f.allFiles
	loading := f.allFilesLoading && !f.allFilesLoaded
	f.mu.Unlock()

	if loading {
		ui.Column().Grow(1).FillWidth().Center().Pad(16).Children(func() {
			ui.Text("正在索引工作区文件…").FontSize(11.5).Color(pal.TextMuted)
		})
		return
	}

	matches, totalMatches := filterWorkspacePaths(allFiles, query, maxFilteredExplorerRows)
	if len(matches) == 0 {
		ui.Column().Grow(1).FillWidth().Center().Pad(16).Children(func() {
			ui.Text("未找到匹配文件").FontSize(11.5).Color(pal.TextMuted)
		})
		return
	}

	ui.Scroll().Grow(1).FillWidth().Children(func() {
		ui.Column().FillWidth().PadX(6).PadY(4).Gap(2).Children(func() {
			for _, relPath := range matches {
				f.renderFilteredRow(sp, relPath)
			}
			if totalMatches > len(matches) {
				ui.Row().FillWidth().PadX(8).PadY(6).Center().Children(func() {
					ui.Text(fmt.Sprintf("已显示前 %d / %d 项，请输入更精确关键词", len(matches), totalMatches)).
						FontSize(10.5).Color(sp.Ink3)
				})
			}
		})
	})
}

func (f *FileExplorerState) renderFilteredRow(sp StudioPalette, relPath string) {
	rowID := ui.ID()
	moreID := ui.ID()
	if f.menuPath == relPath && !f.menuOpen {
		f.menuPath = ""
	}
	hovered := false
	if canvas := ui.Canvas(); canvas != nil {
		hov := canvas.Hovered()
		hovered = hov != (gfx.ID{}) && (hov == rowID || hov == moreID)
	}
	isSel := relPath == f.selectedPath
	menuOpen := f.menuPath == relPath && f.menuOpen
	status := f.activeGitStatus[relPath]
	baseName := path.Base(relPath)
	parentDir := path.Dir(relPath)
	entry := worktree.FileEntry{Name: baseName, RelPath: relPath, IsDir: false}

	row := ui.Row().FillWidth().Height(explorerRowHeight).PadX(8).Radius(6).Items(ui.Center).Justify(ui.Between).Gap(6).
		Hit(rowID, "文件 "+relPath).
		Hover(ui.Look{}.Background(sp.BgHover))
	if isSel || menuOpen {
		row.Background(sp.BgActive)
	}
	row.Children(func() {
		ui.Row().Grow(1).Items(ui.Center).Gap(6).Children(func() {
			ic, icCol := explorerEntryIcon(sp, entry, status, false)
			ui.Icon(ic).Size(13, 13).Color(icCol)
			ui.Text(baseName).Shrink(0).FontSize(12).Color(explorerNameColor(sp, status, isSel))
			if parentDir != "." && parentDir != "" {
				ui.Text(parentDir).Grow(1).FontSize(11).Color(sp.Ink3).Ellipsis()
			}
		})
		f.renderRowTrailing(sp, entry, false, status, false, moreID, hovered || menuOpen, menuOpen)
	})
	if row.Clicked() {
		f.selectedPath = relPath
		if f.callbacks.OnOpenFile != nil {
			f.callbacks.OnOpenFile(relPath, false)
		}
	}
}

func filterWorkspacePaths(allFiles []string, query string, limit int) (visible []string, total int) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil, 0
	}
	var baseMatches []string
	var pathMatches []string
	for _, rel := range allFiles {
		baseLower := strings.ToLower(path.Base(rel))
		if strings.Contains(baseLower, q) {
			total++
			if len(baseMatches) < limit {
				baseMatches = append(baseMatches, rel)
			}
			continue
		}
		if strings.Contains(strings.ToLower(rel), q) {
			total++
			if len(pathMatches) < limit {
				pathMatches = append(pathMatches, rel)
			}
		}
	}
	visible = make([]string, 0, min(limit, len(baseMatches)+len(pathMatches)))
	visible = append(visible, baseMatches...)
	if rem := limit - len(visible); rem > 0 && len(pathMatches) > 0 {
		if len(pathMatches) > rem {
			pathMatches = pathMatches[:rem]
		}
		visible = append(visible, pathMatches...)
	}
	return visible, total
}

func buildDirtyDirSet(gitStatus map[string]string) map[string]bool {
	if len(gitStatus) == 0 {
		return nil
	}
	dirs := make(map[string]bool)
	for relPath := range gitStatus {
		cur := path.Dir(relPath)
		for cur != "." && cur != "/" && cur != "" {
			if dirs[cur] {
				break
			}
			dirs[cur] = true
			cur = path.Dir(cur)
		}
	}
	return dirs
}

func explorerEntryIcon(sp StudioPalette, entry worktree.FileEntry, status string, dirDirty bool) (gfx.Icon, gfx.Color) {
	if entry.IsDir {
		if dirDirty {
			return emui.IconFolder, sp.AccAmber
		}
		return emui.IconFolder, sp.Ink3
	}
	ext := strings.ToLower(path.Ext(entry.Name))
	if ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".gif" {
		return emui.IconImage, sp.AccSky
	}
	if status != "" {
		return emui.IconFileText, diffStatusColor(sp, status)
	}
	return emui.IconFileText, sp.Ink3
}

func explorerNameColor(sp StudioPalette, status string, selected bool) gfx.Color {
	if status != "" {
		return diffStatusColor(sp, status)
	}
	if selected {
		return sp.Ink1
	}
	return sp.Ink2
}
