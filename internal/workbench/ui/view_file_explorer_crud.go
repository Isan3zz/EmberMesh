package ui

import (
	"fmt"
	"path"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/worktree"
)

type explorerCrudMode uint8

const (
	explorerCrudNone explorerCrudMode = iota
	explorerCrudNewFile
	explorerCrudNewFolder
	explorerCrudRename
	explorerCrudDeleteConfirm
)

type explorerCrudResult struct {
	gen     uint64
	seq     uint64
	workDir string
	mode    explorerCrudMode
	oldRel  string
	newRel  string
	isDir   bool
	err     error
}

// explorerCrudState converges all inline file-tree create/rename/delete UI state
// into a single cohesive sub-structure owned by FileExplorerState.
type explorerCrudState struct {
	mode          explorerCrudMode
	targetRelPath string
	targetIsDir   bool
	parentDir     string
	inputText     string
	inputID       gfx.ID
	pendingFocus  bool
	busy          bool
}

func (s *explorerCrudState) active() bool {
	return s.mode != explorerCrudNone
}

func (s *explorerCrudState) close() {
	s.mode = explorerCrudNone
	s.targetRelPath = ""
	s.targetIsDir = false
	s.parentDir = ""
	s.inputText = ""
	s.pendingFocus = false
	s.busy = false
}

func (f *FileExplorerState) bumpCrudSeqLocked() uint64 {
	f.crudSeq++
	f.pendingCrud = nil
	return f.crudSeq
}

func (f *FileExplorerState) resetCrudAndClearError() uint64 {
	f.mu.Lock()
	seq := f.bumpCrudSeqLocked()
	f.errText = ""
	f.mu.Unlock()
	return seq
}

func (f *FileExplorerState) closeCrud() {
	f.resetCrudAndClearError()
	f.crud.close()
}

// HandleEscape closes any active inline file creation, rename, or delete confirmation strip.
func (f *FileExplorerState) HandleEscape() bool {
	if !f.crud.active() {
		return false
	}
	f.closeCrud()
	return true
}

func (f *FileExplorerState) beginCreateFile(parentDir string) {
	f.resetCrudAndClearError()
	f.menuOpen = false
	f.menuPath = ""
	f.crud = explorerCrudState{
		mode:         explorerCrudNewFile,
		targetIsDir:  false,
		parentDir:    normalizeExplorerDir(parentDir),
		pendingFocus: true,
	}
}

func (f *FileExplorerState) beginCreateDir(parentDir string) {
	f.resetCrudAndClearError()
	f.menuOpen = false
	f.menuPath = ""
	f.crud = explorerCrudState{
		mode:         explorerCrudNewFolder,
		targetIsDir:  true,
		parentDir:    normalizeExplorerDir(parentDir),
		pendingFocus: true,
	}
}

func (f *FileExplorerState) beginRename(relPath string, isDir bool) {
	clean := normalizeDiffRelPath(relPath)
	if clean == "" {
		return
	}
	f.resetCrudAndClearError()
	f.menuOpen = false
	f.menuPath = ""
	f.crud = explorerCrudState{
		mode:          explorerCrudRename,
		targetRelPath: clean,
		targetIsDir:   isDir,
		parentDir:     explorerParentDir(clean),
		inputText:     path.Base(clean),
		pendingFocus:  true,
	}
}

func (f *FileExplorerState) beginDelete(relPath string, isDir bool) {
	clean := normalizeDiffRelPath(relPath)
	if clean == "" {
		return
	}
	f.resetCrudAndClearError()
	f.menuOpen = false
	f.menuPath = ""
	f.crud = explorerCrudState{
		mode:          explorerCrudDeleteConfirm,
		targetRelPath: clean,
		targetIsDir:   isDir,
		parentDir:     explorerParentDir(clean),
	}
}

func (f *FileExplorerState) defaultCreateParentDir() string {
	sel := normalizeDiffRelPath(f.selectedPath)
	if sel == "" {
		return ""
	}
	for _, r := range f.rows {
		if r.entry.RelPath == sel {
			if r.entry.IsDir {
				return sel
			}
			return explorerParentDir(sel)
		}
	}
	f.mu.Lock()
	isKnownDir := f.expanded[sel]
	if !isKnownDir {
		_, isKnownDir = f.children[sel]
	}
	if !isKnownDir {
		for _, entry := range f.children[explorerParentDir(sel)] {
			if entry.RelPath == sel && entry.IsDir {
				isKnownDir = true
				break
			}
		}
	}
	f.mu.Unlock()
	if isKnownDir {
		return sel
	}
	return explorerParentDir(sel)
}

func (f *FileExplorerState) renderFilterBarCrudButtons(sp StudioPalette) {
	if explorerToolbarIconBtn(sp, emui.IconFilePlus, "新建文件", f.crud.mode == explorerCrudNewFile).Clicked() {
		f.beginCreateFile(f.defaultCreateParentDir())
	}
	if explorerToolbarIconBtn(sp, emui.IconFolderPlus, "新建文件夹", f.crud.mode == explorerCrudNewFolder).Clicked() {
		f.beginCreateDir(f.defaultCreateParentDir())
	}
}

func explorerToolbarIconBtn(sp StudioPalette, icon gfx.Icon, label string, active bool) ui.Box {
	fg := sp.Ink3
	if active {
		fg = sp.Ink1
	}
	btn := ui.Row().Size(22, 22).Center().Radius(5).
		Hit(ui.ID(), label).
		Tooltip(label).
		Hover(ui.Look{}.Background(sp.BgHover))
	if active {
		btn.Background(sp.BgActive)
	}
	btn.Children(func() {
		ui.Icon(icon).Size(12, 12).Color(fg)
	})
	return btn
}

func (f *FileExplorerState) renderCrudStrip(pal emui.EmberPalette, sp StudioPalette, onUpdated func()) {
	if !f.crud.active() {
		return
	}
	if f.crud.mode == explorerCrudDeleteConfirm {
		f.renderDeleteConfirmStrip(pal, sp, onUpdated)
		return
	}

	title, hint, placeholder := f.crudInputCopy()
	ui.Column().FillWidth().PadX(8).PadY(6).Background(sp.BgSidebar).Children(func() {
		ui.Column().FillWidth().Pad(8).Gap(6).Radius(8).
			Background(sp.BgElevated).Border(1, sp.LineDefault).
			Children(func() {
				ui.Row().FillWidth().Items(ui.Center).Gap(6).Children(func() {
					ui.Text(title).Shrink(0).FontSize(11).Weight(gfx.WeightMedium).Color(sp.Ink1)
					if hint != "" {
						ui.Text(hint).Grow(1).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink3).Ellipsis()
					}
				})

				f.crud.inputID = ui.ID()
				field := ui.TextField(&f.crud.inputText, "文件名称输入", placeholder, ui.WithID(f.crud.inputID)).
					FillWidth().FontSize(11.5)
				if f.crud.pendingFocus && !f.crud.inputID.IsZero() {
					if canvas := ui.Canvas(); canvas != nil {
						canvas.RequestFocusOnce(f.crud.inputID)
						f.crud.pendingFocus = false
					}
				}

				canSubmit := strings.TrimSpace(f.crud.inputText) != "" && !f.crud.busy
				if field.Submitted() && canSubmit {
					f.submitCrud(onUpdated)
					canSubmit = false
				}

				ui.Row().FillWidth().Items(ui.Center).Justify(ui.End).Gap(6).Children(func() {
					if emui.SmallActionBtn(pal, "取消", false, false, false).Clicked() {
						f.closeCrud()
					}
					if emui.SmallActionBtn(pal, "确定", true, false, !canSubmit).Clicked() && canSubmit {
						f.submitCrud(onUpdated)
					}
				})
			})
	})
	ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
}

func (f *FileExplorerState) renderDeleteConfirmStrip(pal emui.EmberPalette, sp StudioPalette, onUpdated func()) {
	msg := fmt.Sprintf("确认删除「%s」？", f.crud.targetRelPath)
	if f.crud.targetIsDir {
		msg = fmt.Sprintf("确认删除文件夹「%s」及其全部内容？", f.crud.targetRelPath)
	}
	ui.Row().FillWidth().PadX(10).PadY(7).Items(ui.Center).Justify(ui.Between).Gap(8).
		Background(sp.TintAmber).
		Children(func() {
			ui.Text(msg).Grow(1).FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.AccAmber).Ellipsis()
			ui.Row().Shrink(0).Items(ui.Center).Gap(6).Children(func() {
				if emui.SmallActionBtn(pal, "确认删除", false, true, f.crud.busy).Clicked() && !f.crud.busy {
					f.submitCrud(onUpdated)
				}
				if emui.SmallActionBtn(pal, "取消", false, false, false).Clicked() {
					f.closeCrud()
				}
			})
		})
	ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
}

func (f *FileExplorerState) crudInputCopy() (title, hint, placeholder string) {
	switch f.crud.mode {
	case explorerCrudNewFile:
		title = "新建文件"
		if f.crud.parentDir != "" {
			hint = f.crud.parentDir + "/"
		}
		return title, hint, "输入文件名，如 main.go 或 sub/foo.go…"
	case explorerCrudNewFolder:
		title = "新建文件夹"
		if f.crud.parentDir != "" {
			hint = f.crud.parentDir + "/"
		}
		return title, hint, "输入文件夹名称…"
	case explorerCrudRename:
		title = "重命名"
		if f.crud.parentDir != "" {
			hint = f.crud.parentDir + "/"
		}
		return title, hint, "输入新名称…"
	default:
		return "", "", ""
	}
}

func (f *FileExplorerState) submitCrud(onUpdated func()) {
	if !f.crud.active() || f.crud.busy {
		return
	}
	mode := f.crud.mode
	oldRel := f.crud.targetRelPath
	isDir := f.crud.targetIsDir
	parentDir := f.crud.parentDir
	targetRel := ""
	if mode != explorerCrudDeleteConfirm {
		targetRel = resolveCrudTargetPath(parentDir, f.crud.inputText)
		if targetRel == "" {
			return
		}
	}

	f.mu.Lock()
	workDir := f.workDir
	gen := f.generation
	if workDir == "" {
		f.mu.Unlock()
		return
	}
	seq := f.bumpCrudSeqLocked()
	f.errText = ""
	f.mu.Unlock()

	f.crud.busy = true
	go func() {
		var cleanNew string
		var err error
		switch mode {
		case explorerCrudNewFile:
			cleanNew, err = worktree.CreateWorkspaceFile(workDir, targetRel)
		case explorerCrudNewFolder:
			cleanNew, err = worktree.CreateWorkspaceDir(workDir, targetRel)
		case explorerCrudRename:
			cleanNew, err = worktree.RenameWorkspacePath(workDir, oldRel, targetRel)
		case explorerCrudDeleteConfirm:
			err = worktree.DeleteWorkspacePath(workDir, oldRel)
		}
		res := &explorerCrudResult{
			gen:     gen,
			seq:     seq,
			workDir: workDir,
			mode:    mode,
			oldRel:  oldRel,
			newRel:  cleanNew,
			isDir:   isDir,
			err:     err,
		}
		f.mu.Lock()
		if f.generation == gen && f.workDir == workDir && f.crudSeq == seq {
			f.pendingCrud = res
		}
		f.mu.Unlock()
		if onUpdated != nil {
			onUpdated()
		}
	}()
}

func (f *FileExplorerState) consumePendingCrud(onUpdated func()) {
	f.mu.Lock()
	res := f.pendingCrud
	f.pendingCrud = nil
	valid := res != nil && res.gen == f.generation && res.workDir == f.workDir && res.seq == f.crudSeq
	if valid && res.err != nil {
		f.errText = res.err.Error()
	}
	f.mu.Unlock()

	if !valid {
		return
	}
	f.crud.busy = false
	if res.err != nil {
		return
	}

	f.closeCrud()
	f.applyCrudSuccessCacheSync(res)
	f.RefreshAsync(onUpdated)

	switch res.mode {
	case explorerCrudNewFile, explorerCrudNewFolder:
		if f.callbacks.OnPathCreated != nil {
			f.callbacks.OnPathCreated(res.newRel, res.isDir)
		}
	case explorerCrudRename:
		if res.oldRel != res.newRel && f.callbacks.OnPathRenamed != nil {
			f.callbacks.OnPathRenamed(res.oldRel, res.newRel, res.isDir)
		}
	case explorerCrudDeleteConfirm:
		if f.callbacks.OnPathDeleted != nil {
			f.callbacks.OnPathDeleted(res.oldRel, res.isDir)
		}
	}
}

func (f *FileExplorerState) applyCrudSuccessCacheSync(res *explorerCrudResult) {
	f.mu.Lock()
	f.errText = ""
	switch res.mode {
	case explorerCrudNewFile:
		expandAncestorsLocked(f.expanded, res.newRel)
	case explorerCrudNewFolder:
		expandAncestorsLocked(f.expanded, res.newRel)
		f.expanded[res.newRel] = true
		if _, exists := f.children[res.newRel]; !exists {
			f.children[res.newRel] = nil
		}
	case explorerCrudRename:
		expandAncestorsLocked(f.expanded, res.newRel)
		if res.isDir && res.oldRel != res.newRel {
			remapDirMapKeysLocked(f.expanded, res.oldRel, res.newRel)
			pruneDirChildrenKeysLocked(f.children, res.oldRel)
		}
	case explorerCrudDeleteConfirm:
		if res.isDir {
			pruneDirMapKeysLocked(f.expanded, res.oldRel)
			pruneDirChildrenKeysLocked(f.children, res.oldRel)
			pruneDirMapKeysLocked(f.loadingDirs, res.oldRel)
		}
	}
	f.mu.Unlock()

	switch res.mode {
	case explorerCrudNewFile, explorerCrudNewFolder:
		f.selectedPath = res.newRel
	case explorerCrudRename:
		if updated, ok := remapPathPrefix(f.selectedPath, res.oldRel, res.newRel, res.isDir); ok {
			f.selectedPath = updated
		} else {
			f.selectedPath = res.newRel
		}
	case explorerCrudDeleteConfirm:
		if pathMatchesTarget(f.selectedPath, res.oldRel, res.isDir) {
			f.selectedPath = ""
		}
	}
}

func resolveCrudTargetPath(parentDir, rawInput string) string {
	trimmed := strings.TrimSpace(rawInput)
	if trimmed == "" {
		return ""
	}
	slashed := strings.ReplaceAll(trimmed, "\\", "/")
	if parentDir == "" || strings.HasPrefix(slashed, "/") || strings.Contains(slashed, ":") {
		return slashed
	}
	return parentDir + "/" + slashed
}

func normalizeExplorerDir(relDir string) string {
	clean := normalizeDiffRelPath(relDir)
	if clean == "." || clean == "/" {
		return ""
	}
	return clean
}

func explorerParentDir(relPath string) string {
	dir := path.Dir(normalizeDiffRelPath(relPath))
	if dir == "." || dir == "/" {
		return ""
	}
	return dir
}

func expandAncestorsLocked(expanded map[string]bool, relPath string) {
	cur := explorerParentDir(relPath)
	for cur != "" {
		expanded[cur] = true
		cur = explorerParentDir(cur)
	}
}

func pathMatchesTarget(candidate, target string, isDir bool) bool {
	if candidate == "" || target == "" {
		return false
	}
	if candidate == target {
		return true
	}
	return isDir && strings.HasPrefix(candidate, target+"/")
}

func remapPathPrefix(candidate, oldRel, newRel string, isDir bool) (string, bool) {
	if candidate == "" || oldRel == "" {
		return candidate, false
	}
	if candidate == oldRel {
		return newRel, true
	}
	if isDir && strings.HasPrefix(candidate, oldRel+"/") {
		return newRel + candidate[len(oldRel):], true
	}
	return candidate, false
}

func remapDirMapKeysLocked(m map[string]bool, oldDir, newDir string) {
	var updates [][2]string
	for k := range m {
		if updated, ok := remapPathPrefix(k, oldDir, newDir, true); ok {
			updates = append(updates, [2]string{k, updated})
		}
	}
	vals := make([]bool, len(updates))
	for i, pair := range updates {
		vals[i] = m[pair[0]]
		delete(m, pair[0])
	}
	for i, pair := range updates {
		m[pair[1]] = vals[i]
	}
}

func pruneDirMapKeysLocked(m map[string]bool, dir string) {
	for k := range m {
		if pathMatchesTarget(k, dir, true) {
			delete(m, k)
		}
	}
}

func pruneDirChildrenKeysLocked(m map[string][]worktree.FileEntry, dir string) {
	for k := range m {
		if pathMatchesTarget(k, dir, true) {
			delete(m, k)
		}
	}
}
