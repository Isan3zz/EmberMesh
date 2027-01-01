package ui

import (
	"bytes"
	"errors"
	"fmt"
	stdimage "image"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/editabletabs"
	vivaimage "github.com/vivaui/viva/ui/image"
	"github.com/vivaui/viva/ui/imagepreview"
	"github.com/vivaui/viva/ui/markdown"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/highlight"
	"embermesh/internal/workbench/worktree"
)

const maxPreviewImageDimension = 8192

var nextPreviewBitmapID atomic.Uint64

// FileViewerCallbacks connects file viewer actions back to the inspector and workbench shell.
type FileViewerCallbacks struct {
	OnFileSaved     func(relPath string)
	OnOpenFile      func(relPath string, line int)
	GetFileIndex    func(workDir string) (*worktree.WorkspaceFileIndex, uint64)
	OnAttachFile    func(relPath string)
	OnOpenExternal  func(relPath string, line int)
	OnReviewComment func(formatted string, sendNow bool)
	OnToast         func(ok bool, msg string)
}

type loadedFilePayload struct {
	file          worktree.WorkspaceFile
	bitmap        gfx.Bitmap
	imgW          int
	imgH          int
	imgErr        string
	err           error
	startEdit     bool
	line          int
	isReload      bool
	deletedOnDisk bool
}

type savedFilePayload struct {
	content     string
	modTimeNano int64
	err         error
	closeAfter  bool
}

type openFileTab struct {
	relPath             string
	absPath             string
	name                string
	language            string
	kind                worktree.FileKind
	originalCRLF        bool
	sizeBytes           int64
	diskModTimeNano     int64
	conflictModTimeNano int64
	tooLargeReason      string
	loading             bool
	saving              bool
	errText             string
	externallyModified  bool
	externallyDeleted   bool
	markdownPreview     bool
	mdState             *markdown.State
	mdLinks             markdownLinkCache
	code                codeTabState
	bitmap              gfx.Bitmap
	imgW, imgH          int
	imgView             *vivaimage.State
	imgErr              string

	// Cached document outline (invalidated when text edit revision or language changes).
	outlineRev     uint64
	outlineLang    string
	outlineSymbols []worktree.OutlineSymbol
	outlineCached  bool

	// Async handoff payloads consumed strictly on the UI thread in Render.
	pendingLoad       *loadedFilePayload
	pendingSave       *savedFilePayload
	pendingDiskUpdate *loadedFilePayload
}

func (t *openFileTab) isEditableKind() bool {
	return t.kind == worktree.FileKindText || t.kind == worktree.FileKindMarkdown
}

func (t *openFileTab) isDirty() bool {
	return t.isEditableKind() && !t.loading && t.code.isDirty()
}

// FileViewerState manages multi-tab workspace file previewing and editing.
type FileViewerState struct {
	mu               sync.Mutex
	workDir          string
	generation       uint64
	tabs             []*openFileTab
	activeIdx        int
	strip            *editabletabs.EditableTabs
	tabSpecs         []editabletabs.Tab
	confirmClosePath string
	imgPreview       *imagepreview.Preview
	reviewDraft      ReviewCommentDraft
	outlineOpen      bool
	outlineFilter    string
	activeOnUpdated  func()
	callbacks        FileViewerCallbacks
}

// NewFileViewerState constructs a multi-tab file viewer/editor state.
func NewFileViewerState(cbs FileViewerCallbacks) *FileViewerState {
	return &FileViewerState{
		strip:      editabletabs.New(),
		imgPreview: imagepreview.New(),
		callbacks:  cbs,
	}
}

// SetWorkDir resets open tabs when switching to a different workspace directory.
func (v *FileViewerState) SetWorkDir(workDir string) {
	clean := strings.TrimSpace(workDir)
	v.mu.Lock()
	if v.workDir == clean {
		v.mu.Unlock()
		return
	}
	v.generation++
	v.workDir = clean
	v.tabs = nil
	v.activeIdx = 0
	v.confirmClosePath = ""
	v.mu.Unlock()

	v.closeImagePreview()
	v.reviewDraft.Close()
	v.outlineFilter = ""
}

func (v *FileViewerState) closeImagePreview() {
	if v.imgPreview != nil {
		v.imgPreview.Close()
	}
}

func (v *FileViewerState) isTabSaving(tab *openFileTab) bool {
	if tab == nil {
		return false
	}
	v.mu.Lock()
	saving := tab.saving
	v.mu.Unlock()
	return saving
}

func (v *FileViewerState) isTabExternallyDeleted(tab *openFileTab) bool {
	if tab == nil {
		return false
	}
	v.mu.Lock()
	deleted := tab.externallyDeleted
	v.mu.Unlock()
	return deleted
}

// HasOpenTabs reports whether any file tabs are currently open.
func (v *FileViewerState) HasOpenTabs() bool {
	v.mu.Lock()
	n := len(v.tabs)
	v.mu.Unlock()
	return n > 0
}

// HasDirtyTabs reports whether any open editable tab has unsaved modifications.
func (v *FileViewerState) HasDirtyTabs() bool {
	v.mu.Lock()
	tabs := append([]*openFileTab(nil), v.tabs...)
	v.mu.Unlock()
	for _, tab := range tabs {
		if tab.isDirty() {
			return true
		}
	}
	return false
}

// ActiveTabPath returns the workspace-relative path of the active tab, or empty if none.
func (v *FileViewerState) ActiveTabPath() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.activeIdx < 0 || v.activeIdx >= len(v.tabs) {
		return ""
	}
	return v.tabs[v.activeIdx].relPath
}

// OpenFile opens relPath in a tab (or activates an existing tab) and optionally jumps to line / enters edit mode.
func (v *FileViewerState) OpenFile(relPath string, line int, startEdit bool, onUpdated func()) {
	cleanRel := normalizeDiffRelPath(relPath)
	if cleanRel == "" {
		return
	}
	if onUpdated != nil {
		v.activeOnUpdated = onUpdated
	}

	v.mu.Lock()
	workDir := v.workDir
	gen := v.generation
	if workDir == "" {
		v.mu.Unlock()
		return
	}
	for i, existing := range v.tabs {
		if existing.relPath == cleanRel {
			switched := v.activeIdx != i
			v.activeIdx = i
			v.confirmClosePath = ""
			loading := existing.loading
			v.mu.Unlock()
			if switched {
				v.closeImagePreview()
				v.reviewDraft.Close()
				v.outlineFilter = ""
			}
			if startEdit && (loading || existing.isEditableKind()) {
				existing.markdownPreview = false
				existing.code.SetEditMode(true)
			}
			if line > 0 {
				if existing.kind == worktree.FileKindMarkdown {
					existing.markdownPreview = false
				}
				existing.code.RevealLine(line)
			}
			if existing.errText != "" && !loading {
				v.reloadTabWithOptions(existing, line, startEdit || existing.code.editMode, onUpdated)
			}
			if onUpdated != nil {
				onUpdated()
			}
			return
		}
	}

	tab := &openFileTab{
		relPath:         cleanRel,
		name:            path.Base(cleanRel),
		loading:         true,
		markdownPreview: true,
		imgView:         vivaimage.New(),
	}
	tab.code.onSave = func() {
		v.saveTab(tab, false, v.activeOnUpdated)
	}
	v.tabs = append(v.tabs, tab)
	v.activeIdx = len(v.tabs) - 1
	v.confirmClosePath = ""
	v.mu.Unlock()

	v.closeImagePreview()
	v.reviewDraft.Close()
	v.outlineFilter = ""
	if onUpdated != nil {
		onUpdated()
	}

	go v.loadFileWorker(workDir, gen, tab, cleanRel, line, startEdit, false, onUpdated)
}

func (v *FileViewerState) loadFileWorker(
	workDir string,
	gen uint64,
	tab *openFileTab,
	relPath string,
	line int,
	startEdit bool,
	isReload bool,
	onUpdated func(),
) {
	payload := readAndDecodeWorkspaceFile(workDir, relPath)
	payload.line = line
	payload.startEdit = startEdit
	payload.isReload = isReload

	var retryRelPath string
	v.mu.Lock()
	if v.generation == gen && v.workDir == workDir {
		if tab.relPath != relPath {
			if slices.Contains(v.tabs, tab) {
				retryRelPath = tab.relPath
			}
		} else {
			tab.pendingLoad = &payload
		}
	}
	v.mu.Unlock()
	if retryRelPath != "" {
		go v.loadFileWorker(workDir, gen, tab, retryRelPath, line, startEdit, isReload, onUpdated)
		return
	}
	if onUpdated != nil {
		onUpdated()
	}
}

func readAndDecodeWorkspaceFile(workDir, relPath string) loadedFilePayload {
	wf, err := worktree.ReadWorkspaceFile(workDir, relPath)
	if err != nil {
		return loadedFilePayload{err: err}
	}
	payload := loadedFilePayload{file: wf}
	if wf.Kind == worktree.FileKindImage {
		bmp, w, h, derr := decodePreviewBitmap(wf.RawBytes)
		if derr != nil {
			payload.imgErr = derr.Error()
		} else {
			payload.bitmap = bmp
			payload.imgW = w
			payload.imgH = h
		}
	}
	return payload
}

// SaveActiveTab asynchronously writes the active editable tab's contents back to disk.
func (v *FileViewerState) SaveActiveTab(onUpdated func()) {
	tab := v.activeTab()
	if tab == nil {
		return
	}
	v.saveTab(tab, false, onUpdated)
}

func (v *FileViewerState) saveTab(tab *openFileTab, closeAfter bool, onUpdated func()) {
	if tab == nil || !tab.isEditableKind() || tab.loading {
		return
	}
	dirty := tab.isDirty()
	if onUpdated != nil {
		v.activeOnUpdated = onUpdated
	}

	v.mu.Lock()
	if !dirty && !tab.externallyDeleted {
		v.mu.Unlock()
		return
	}
	workDir := v.workDir
	gen := v.generation
	if workDir == "" || tab.saving {
		v.mu.Unlock()
		return
	}
	relPath := tab.relPath
	tab.saving = true
	v.mu.Unlock()

	content := tab.code.text()
	preserveCRLF := tab.originalCRLF

	go func() {
		modTime, err := worktree.WriteWorkspaceFile(workDir, relPath, content, preserveCRLF)
		v.mu.Lock()
		if v.generation == gen && v.workDir == workDir {
			tab.pendingSave = &savedFilePayload{
				content:     content,
				modTimeNano: modTime,
				err:         err,
				closeAfter:  closeAfter,
			}
		}
		v.mu.Unlock()
		if onUpdated != nil {
			onUpdated()
		}
	}()
}

// NotifyDiskChanged re-stats open tabs asynchronously; clean tabs reload silently while
// dirty tabs show an inline conflict banner without clobbering unsaved edits, and deleted
// files show an inline deletion warning strip.
func (v *FileViewerState) NotifyDiskChanged(onUpdated func()) {
	type statTarget struct {
		tab            *openFileTab
		relPath        string
		absPath        string
		modTimeNano    int64
		alreadyDeleted bool
	}

	v.mu.Lock()
	workDir := v.workDir
	gen := v.generation
	if workDir == "" || len(v.tabs) == 0 {
		v.mu.Unlock()
		return
	}
	targets := make([]statTarget, 0, len(v.tabs))
	for _, tab := range v.tabs {
		if tab.loading || tab.saving || tab.absPath == "" {
			continue
		}
		targets = append(targets, statTarget{
			tab:            tab,
			relPath:        tab.relPath,
			absPath:        tab.absPath,
			modTimeNano:    tab.diskModTimeNano,
			alreadyDeleted: tab.externallyDeleted,
		})
	}
	v.mu.Unlock()

	if len(targets) == 0 {
		return
	}

	go func() {
		changedAny := false
		for _, item := range targets {
			info, err := os.Stat(item.absPath)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) && !item.alreadyDeleted {
					payload := loadedFilePayload{deletedOnDisk: true, isReload: true}
					v.mu.Lock()
					if v.generation == gen && v.workDir == workDir {
						item.tab.pendingDiskUpdate = &payload
						changedAny = true
					}
					v.mu.Unlock()
				}
				continue
			}
			if !item.alreadyDeleted && info.ModTime().UnixNano() == item.modTimeNano {
				continue
			}
			payload := readAndDecodeWorkspaceFile(workDir, item.relPath)
			payload.isReload = true
			v.mu.Lock()
			if v.generation == gen && v.workDir == workDir {
				item.tab.pendingDiskUpdate = &payload
				changedAny = true
			}
			v.mu.Unlock()
		}
		if changedAny && onUpdated != nil {
			onUpdated()
		}
	}()
}

// HandleShortcutKey handles Escape (review comment / find), Ctrl/Cmd+S save, and Ctrl/Cmd+F find on the active tab.
func (v *FileViewerState) HandleShortcutKey(ev gfx.KeyEvent, onUpdated func()) gfx.EventResult {
	if ev.Release {
		return gfx.EventResult{}
	}
	if ev.Key == gfx.KeyEscape {
		if v.reviewDraft.Open {
			v.reviewDraft.Close()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		v.mu.Lock()
		hadConfirm := v.confirmClosePath != ""
		if hadConfirm {
			v.confirmClosePath = ""
		}
		v.mu.Unlock()
		if hadConfirm {
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	}
	tab := v.activeTab()
	if tab == nil || !tab.isEditableKind() || tab.loading {
		return gfx.EventResult{}
	}
	if isPrimaryLetter(ev, 's') {
		if tab.code.editMode || tab.isDirty() || v.isTabExternallyDeleted(tab) {
			v.saveTab(tab, false, onUpdated)
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		return gfx.EventResult{}
	}
	if isPrimaryLetter(ev, 'f') {
		if tab.kind == worktree.FileKindMarkdown && tab.markdownPreview {
			tab.markdownPreview = false
		}
		tab.code.OpenFind()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if ev.Key == gfx.KeyEscape {
		if tab.code.findOpen {
			tab.code.CloseFind()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		if v.outlineOpen && v.outlineFilter != "" {
			v.outlineFilter = ""
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	}
	return gfx.EventResult{}
}

func (v *FileViewerState) activeTab() *openFileTab {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.activeIdx < 0 || v.activeIdx >= len(v.tabs) {
		return nil
	}
	return v.tabs[v.activeIdx]
}

func (v *FileViewerState) applyPendingAsyncUpdates() {
	v.mu.Lock()
	tabs := append([]*openFileTab(nil), v.tabs...)
	v.mu.Unlock()

	for _, tab := range tabs {
		v.mu.Lock()
		loadP := tab.pendingLoad
		tab.pendingLoad = nil
		saveP := tab.pendingSave
		tab.pendingSave = nil
		diskP := tab.pendingDiskUpdate
		tab.pendingDiskUpdate = nil
		v.mu.Unlock()

		if loadP != nil {
			v.applyLoadedPayload(tab, loadP)
		}
		if saveP != nil {
			v.applySavedPayload(tab, saveP)
		}
		if diskP != nil {
			v.applyDiskUpdatePayload(tab, diskP)
		}
	}
}

func (v *FileViewerState) applyLoadedPayload(tab *openFileTab, p *loadedFilePayload) {
	v.mu.Lock()
	tab.loading = false
	if p.err == nil {
		tab.absPath = p.file.AbsPath
		tab.diskModTimeNano = p.file.ModTimeUnixNano
		tab.externallyDeleted = false
	}
	v.mu.Unlock()

	tab.externallyModified = false
	tab.conflictModTimeNano = 0
	if p.err != nil {
		tab.errText = p.err.Error()
		return
	}
	tab.errText = ""
	tab.name = p.file.Name
	tab.language = p.file.Language
	tab.kind = p.file.Kind
	tab.originalCRLF = p.file.OriginalCRLF
	tab.sizeBytes = p.file.SizeBytes
	tab.tooLargeReason = p.file.TooLargeReason
	tab.bitmap = p.bitmap
	tab.imgW = p.imgW
	tab.imgH = p.imgH
	tab.imgErr = p.imgErr
	tab.outlineCached = false
	tab.outlineSymbols = nil

	if tab.isEditableKind() {
		keepEdit := p.startEdit || tab.code.editMode
		if keepEdit || p.line > 0 {
			tab.markdownPreview = false
		} else if !p.isReload {
			tab.markdownPreview = tab.kind == worktree.FileKindMarkdown
		}
		tab.code.LoadContent(p.file.Text, p.file.Language, keepEdit, p.line)
	} else {
		tab.code.SetEditMode(false)
	}
}

func (v *FileViewerState) applySavedPayload(tab *openFileTab, p *savedFilePayload) {
	v.mu.Lock()
	tab.saving = false
	if p.err == nil {
		tab.diskModTimeNano = p.modTimeNano
		tab.externallyDeleted = false
	}
	v.mu.Unlock()

	if p.err != nil {
		tab.errText = "保存失败: " + p.err.Error()
		if v.callbacks.OnToast != nil {
			v.callbacks.OnToast(false, tab.errText)
		}
		return
	}
	tab.errText = ""
	tab.externallyModified = false
	tab.conflictModTimeNano = 0
	if tab.code.text() == p.content {
		tab.code.markSaved()
	}
	if v.callbacks.OnFileSaved != nil {
		v.callbacks.OnFileSaved(tab.relPath)
	}
	if v.callbacks.OnToast != nil {
		v.callbacks.OnToast(true, "已保存 "+tab.name)
	}
	if p.closeAfter && !tab.isDirty() {
		v.closeTabByPath(tab.relPath)
	}
}

func (v *FileViewerState) applyDiskUpdatePayload(tab *openFileTab, p *loadedFilePayload) {
	if p.deletedOnDisk {
		v.mu.Lock()
		tab.externallyDeleted = true
		v.mu.Unlock()
		tab.externallyModified = false
		tab.conflictModTimeNano = 0
		return
	}
	if p.err != nil {
		return
	}
	if tab.isDirty() {
		v.mu.Lock()
		tab.externallyDeleted = false
		v.mu.Unlock()
		tab.externallyModified = true
		tab.conflictModTimeNano = p.file.ModTimeUnixNano
		return
	}
	v.applyLoadedPayload(tab, p)
}

func (v *FileViewerState) closeTabAt(idx int) {
	v.mu.Lock()
	if idx < 0 || idx >= len(v.tabs) {
		v.mu.Unlock()
		return
	}
	closingPath := v.tabs[idx].relPath
	next := make([]*openFileTab, 0, len(v.tabs)-1)
	next = append(next, v.tabs[:idx]...)
	next = append(next, v.tabs[idx+1:]...)
	v.tabs = next
	if len(v.tabs) == 0 {
		v.activeIdx = 0
	} else if v.activeIdx > idx || v.activeIdx >= len(v.tabs) {
		v.activeIdx = max(0, v.activeIdx-1)
	}
	if v.confirmClosePath == closingPath {
		v.confirmClosePath = ""
	}
	v.mu.Unlock()
	v.closeImagePreview()
	v.outlineFilter = ""
	if v.reviewDraft.Open && v.reviewDraft.Target.RelPath == closingPath {
		v.reviewDraft.Close()
	}
}

// NotifyPathRenamed updates open tab paths, metadata, confirmation banners, and review targets
// after a file or directory rename in the workspace.
func (v *FileViewerState) NotifyPathRenamed(oldRel, newRel string, isDir bool) {
	cleanOld := normalizeDiffRelPath(oldRel)
	cleanNew := normalizeDiffRelPath(newRel)
	if cleanOld == "" || cleanNew == "" || cleanOld == cleanNew {
		return
	}

	v.mu.Lock()
	workDir := v.workDir
	var activeTab *openFileTab
	if v.activeIdx >= 0 && v.activeIdx < len(v.tabs) {
		activeTab = v.tabs[v.activeIdx]
	}
	var dropSet map[*openFileTab]bool
	for _, tab := range v.tabs {
		if dropSet[tab] {
			continue
		}
		updatedRel, matched := remapPathPrefix(tab.relPath, cleanOld, cleanNew, isDir)
		if !matched {
			continue
		}
		for _, other := range v.tabs {
			if other == tab || dropSet[other] || other.relPath != updatedRel || other.isDirty() {
				continue
			}
			if dropSet == nil {
				dropSet = make(map[*openFileTab]bool)
			}
			dropSet[other] = true
			if activeTab == other {
				activeTab = tab
			}
		}
		updateRenamedTabLocked(tab, workDir, updatedRel)
	}
	if len(dropSet) > 0 {
		v.compactDroppedTabsLocked(dropSet, activeTab)
	}
	if updatedConfirm, matched := remapPathPrefix(v.confirmClosePath, cleanOld, cleanNew, isDir); matched {
		v.confirmClosePath = updatedConfirm
	}
	v.mu.Unlock()

	if v.reviewDraft.Open {
		if updatedTarget, matched := remapPathPrefix(v.reviewDraft.Target.RelPath, cleanOld, cleanNew, isDir); matched {
			v.reviewDraft.Target.RelPath = updatedTarget
		}
	}
}

func updateRenamedTabLocked(tab *openFileTab, workDir, updatedRel string) {
	tab.relPath = updatedRel
	tab.name = path.Base(updatedRel)
	tab.language = tab.name
	tab.code.language = tab.language
	tab.externallyDeleted = false
	tab.outlineCached = false
	tab.outlineSymbols = nil
	if workDir != "" {
		if abs, _, err := worktree.ResolveWorkspacePath(workDir, updatedRel); err == nil {
			tab.absPath = abs
		}
	}
	if tab.kind == worktree.FileKindText || tab.kind == worktree.FileKindMarkdown {
		ext := strings.ToLower(path.Ext(tab.name))
		if ext == ".md" || ext == ".markdown" {
			tab.kind = worktree.FileKindMarkdown
		} else {
			tab.kind = worktree.FileKindText
			tab.markdownPreview = false
		}
	}
	if tab.isEditableKind() {
		tab.code.doc.SetCode(codeOptionsForLanguage(tab.language))
	}
}

func (v *FileViewerState) compactDroppedTabsLocked(dropSet map[*openFileTab]bool, activeTab *openFileTab) {
	kept := make([]*openFileTab, 0, len(v.tabs)-len(dropSet))
	nextActive := 0
	for _, tb := range v.tabs {
		if dropSet[tb] {
			continue
		}
		if tb == activeTab {
			nextActive = len(kept)
		}
		kept = append(kept, tb)
	}
	v.tabs = kept
	if len(v.tabs) == 0 {
		v.activeIdx = 0
	} else {
		v.activeIdx = nextActive
	}
}

// NotifyPathDeleted closes clean open tabs matching the deleted file/directory and marks
// dirty open tabs as externally deleted so unsaved edits are protected by the inline strip.
func (v *FileViewerState) NotifyPathDeleted(relPath string, isDir bool, onUpdated func()) {
	cleanTarget := normalizeDiffRelPath(relPath)
	if cleanTarget == "" {
		return
	}

	v.mu.Lock()
	var cleanToClose []string
	markedDirty := false
	for _, tab := range v.tabs {
		if !pathMatchesTarget(tab.relPath, cleanTarget, isDir) {
			continue
		}
		if tab.isDirty() {
			tab.externallyDeleted = true
			tab.externallyModified = false
			tab.conflictModTimeNano = 0
			markedDirty = true
		} else {
			cleanToClose = append(cleanToClose, tab.relPath)
		}
	}
	v.mu.Unlock()

	for _, p := range cleanToClose {
		v.closeTabByPath(p)
	}
	if (len(cleanToClose) > 0 || markedDirty) && onUpdated != nil {
		onUpdated()
	}
}

func (v *FileViewerState) closeTabByPath(relPath string) {
	v.mu.Lock()
	idx := -1
	for i, tab := range v.tabs {
		if tab.relPath == relPath {
			idx = i
			break
		}
	}
	v.mu.Unlock()
	if idx >= 0 {
		v.closeTabAt(idx)
	}
}

func (v *FileViewerState) reloadTabAsync(tab *openFileTab, onUpdated func()) {
	v.reloadTabWithOptions(tab, 0, tab.code.editMode, onUpdated)
}

func (v *FileViewerState) reloadTabWithOptions(tab *openFileTab, line int, startEdit bool, onUpdated func()) {
	if tab == nil {
		return
	}
	v.mu.Lock()
	workDir := v.workDir
	gen := v.generation
	if workDir == "" {
		v.mu.Unlock()
		return
	}
	relPath := tab.relPath
	tab.loading = true
	v.mu.Unlock()
	tab.externallyModified = false
	tab.conflictModTimeNano = 0
	go v.loadFileWorker(workDir, gen, tab, relPath, line, startEdit, true, onUpdated)
}

func (v *FileViewerState) openTabExternal(tab *openFileTab) {
	if tab == nil {
		return
	}
	line := 0
	if tab.isEditableKind() {
		line, _ = tab.code.cursorLineCol()
	}
	if v.callbacks.OnOpenExternal != nil {
		v.callbacks.OnOpenExternal(tab.relPath, line)
		return
	}
	v.mu.Lock()
	wd := v.workDir
	v.mu.Unlock()
	if wd == "" {
		return
	}
	target := tab.absPath
	if target == "" {
		if abs, _, err := worktree.ResolveWorkspacePath(wd, tab.relPath); err == nil {
			target = abs
		}
	}
	_ = worktree.OpenInEditor("", wd, target, line)
}

// Render paints the multi-tab strip, active file toolbar, banners, and content body.
func (v *FileViewerState) Render(pal emui.EmberPalette, onUpdated func()) {
	if onUpdated != nil {
		v.activeOnUpdated = onUpdated
	}
	v.applyPendingAsyncUpdates()

	v.mu.Lock()
	tabs := append([]*openFileTab(nil), v.tabs...)
	active := v.activeIdx
	confirmPath := v.confirmClosePath
	v.mu.Unlock()

	sp := StudioPaletteFor(pal)
	if len(tabs) == 0 {
		ui.Column().Fill().Background(sp.BgSidebar).Center().Pad(16).Children(func() {
			ui.Text("从上方文件树选择文件以查看或编辑").FontSize(11.5).Color(pal.TextMuted)
		})
		return
	}

	if active < 0 || active >= len(tabs) {
		active = 0
	}
	prevActive := active

	ui.Column().Fill().Background(sp.BgSidebar).Children(func() {
		closeHandled := v.renderTabStrip(sp, tabs, &active)
		if active != prevActive {
			v.closeImagePreview()
			v.reviewDraft.Close()
			v.outlineFilter = ""
			if !closeHandled {
				v.mu.Lock()
				v.activeIdx = active
				v.confirmClosePath = ""
				v.mu.Unlock()
			}
		}
		v.mu.Lock()
		confirmPath = v.confirmClosePath
		v.mu.Unlock()

		tab := v.activeTab()
		if tab == nil {
			return
		}

		v.renderActionBar(pal, sp, tab, onUpdated)
		ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)

		if confirmPath == tab.relPath {
			v.renderCloseConfirmStrip(pal, sp, tab, onUpdated)
		}
		if v.isTabExternallyDeleted(tab) {
			v.renderDiskDeletedStrip(pal, sp, tab, onUpdated)
		} else if tab.externallyModified {
			v.renderDiskConflictStrip(pal, sp, tab, onUpdated)
		}
		if tab.errText != "" {
			ui.Column().FillWidth().Pad(8).Children(func() {
				emui.FeedbackBanner(pal, false, tab.errText, func() {
					tab.errText = ""
				})
			})
		}
		if v.reviewDraft.Open && tab.isEditableKind() && !tab.loading && !(tab.kind == worktree.FileKindMarkdown && tab.markdownPreview) {
			v.reviewDraft.Render(pal, sp, v.callbacks.OnReviewComment)
		}
		if v.outlineOpen && tab.isEditableKind() && !tab.loading {
			v.renderOutlineDrawer(pal, sp, tab)
		}

		v.renderTabBody(pal, sp, tab, onUpdated)
	})
}

func (v *FileViewerState) renderTabStrip(sp StudioPalette, tabs []*openFileTab, active *int) bool {
	v.tabSpecs = v.tabSpecs[:0]
	for _, tb := range tabs {
		title := tb.name
		if tb.isDirty() {
			title = "● " + title
		}
		v.tabSpecs = append(v.tabSpecs, editabletabs.Tab{Title: title})
	}
	ui.Row().FillWidth().Background(sp.BgSidebar).Children(func() {
		v.strip.View("打开的文件标签", active, editabletabs.Spec{
			Tabs:       v.tabSpecs,
			Addable:    false,
			CloseLabel: "关闭标签",
		}).FillWidth()
	})
	if closedIdx, ok := v.strip.Closed(); ok && closedIdx >= 0 && closedIdx < len(tabs) {
		closing := tabs[closedIdx]
		if closing.isDirty() {
			*active = closedIdx
			v.mu.Lock()
			v.activeIdx = closedIdx
			v.confirmClosePath = closing.relPath
			v.mu.Unlock()
		} else {
			v.closeTabAt(closedIdx)
			v.mu.Lock()
			*active = v.activeIdx
			v.mu.Unlock()
		}
		return true
	}
	return false
}

func (v *FileViewerState) renderActionBar(pal emui.EmberPalette, sp StudioPalette, tab *openFileTab, onUpdated func()) {
	ui.Row().FillWidth().Height(34).PadX(8).Items(ui.Center).Justify(ui.Between).Gap(4).
		Background(sp.BgSidebar).
		Children(func() {
			ui.Row().Grow(1).Items(ui.Center).Gap(4).Clip().Children(func() {
				if tab.kind == worktree.FileKindMarkdown && !tab.loading {
					v.renderMarkdownToggle(sp, tab)
				}
				if tab.isEditableKind() && !tab.loading && !(tab.kind == worktree.FileKindMarkdown && tab.markdownPreview) {
					v.renderCodeModeControls(pal, sp, tab, onUpdated)
				}
				if tab.isEditableKind() && !tab.loading {
					if viewerActionIconBtn(sp, emui.IconListTree, "代码大纲", "代码大纲", v.outlineOpen).Clicked() {
						v.outlineOpen = !v.outlineOpen
					}
				}
				if tab.kind == worktree.FileKindImage && !tab.loading && tab.bitmap.Width > 0 {
					zoomBtn := viewerCompactPillBtn(sp, emui.IconExpand, "放大预览", "在弹窗中缩放平移图片", false)
					if zoomBtn.Clicked() {
						v.imgPreview.Open()
					}
				}
			})

			ui.Row().Shrink(0).Items(ui.Center).Gap(4).Children(func() {
				if v.callbacks.OnAttachFile != nil {
					attachBtn := viewerActionIconBtn(sp, emui.IconPlus, "引用到对话", "引用到对话（添加为对话附件）", false)
					if attachBtn.Clicked() {
						v.callbacks.OnAttachFile(tab.relPath)
					}
				}
				extBtn := viewerActionIconBtn(sp, emui.IconExternalLink, "外部打开", "在外部编辑器中打开", false)
				if extBtn.Clicked() {
					v.openTabExternal(tab)
				}
			})
		})
}

func (v *FileViewerState) renderMarkdownToggle(sp StudioPalette, tab *openFileTab) {
	ui.Row().Shrink(0).Pad(2).Radius(7).Background(sp.BgPill).Items(ui.Center).Gap(2).Children(func() {
		for _, opt := range []struct {
			lbl     string
			icon    gfx.Icon
			preview bool
		}{
			{"预览", emui.IconEye, true},
			{"源码", emui.IconCode, false},
		} {
			act := tab.markdownPreview == opt.preview
			fg := sp.Ink3
			if act {
				fg = sp.Ink1
			}
			seg := ui.Row().Height(20).PadX(6).Center().Radius(5).Gap(3).
				Hit(ui.ID(), "Markdown "+opt.lbl).
				Hover(ui.Look{}.Background(sp.BgHover))
			if act {
				seg.Background(sp.BgActive)
			}
			seg.Children(func() {
				ui.Icon(opt.icon).Size(11, 11).Color(fg)
				ui.Text(opt.lbl).FontSize(10.5).Weight(gfx.WeightMedium).Color(fg)
			})
			if seg.Clicked() {
				tab.markdownPreview = opt.preview
				if opt.preview {
					v.reviewDraft.Close()
				}
			}
		}
	})
}

func (v *FileViewerState) renderCodeModeControls(pal emui.EmberPalette, sp StudioPalette, tab *openFileTab, onUpdated func()) {
	// Read-only / Edit segmented pill
	ui.Row().Shrink(0).Pad(2).Radius(7).Background(sp.BgPill).Items(ui.Center).Gap(2).Children(func() {
		for _, opt := range []struct {
			lbl  string
			icon gfx.Icon
			edit bool
		}{
			{"只读", emui.IconEye, false},
			{"编辑", emui.IconPencil, true},
		} {
			act := tab.code.editMode == opt.edit
			fg := sp.Ink3
			if act {
				fg = sp.Ink1
			}
			seg := ui.Row().Height(20).PadX(6).Center().Radius(5).Gap(3).
				Hit(ui.ID(), "代码模式 "+opt.lbl).
				Hover(ui.Look{}.Background(sp.BgHover))
			if act {
				seg.Background(sp.BgActive)
			}
			seg.Children(func() {
				ui.Icon(opt.icon).Size(10.5, 10.5).Color(fg)
				ui.Text(opt.lbl).FontSize(10.5).Weight(gfx.WeightMedium).Color(fg)
			})
			if seg.Clicked() {
				tab.code.SetEditMode(opt.edit)
			}
		}
	})

	dirty := tab.isDirty()
	deleted := v.isTabExternallyDeleted(tab)
	saving := v.isTabSaving(tab)
	if tab.code.editMode || dirty || deleted {
		saveLbl := "保存"
		if saving {
			saveLbl = "保存中…"
		}
		canSave := dirty || deleted
		if viewerSaveBtn(pal, sp, saveLbl, canSave, !canSave || saving).Clicked() {
			v.saveTab(tab, false, onUpdated)
		}
		if dirty && !deleted {
			discardBtn := viewerActionIconBtn(sp, emui.IconRotateCcw, "放弃修改", "放弃修改并恢复磁盘内容", false)
			if discardBtn.Clicked() {
				v.reloadTabAsync(tab, onUpdated)
			}
		}
	}

	if viewerActionIconBtn(sp, emui.IconSearch, "文件内查找 (Ctrl+F)", "文件内查找 (Ctrl+F)", tab.code.findOpen).Clicked() {
		tab.code.ToggleFind()
	}

	if v.callbacks.OnReviewComment != nil {
		commentActive := v.reviewDraft.Open && v.reviewDraft.Target.RelPath == tab.relPath
		commentBtn := viewerActionIconBtn(sp, emui.IconMessageSquare, "批注当前代码", "批注当前行或选区并回填给 Agent", commentActive)
		if commentBtn.Clicked() {
			startLine, endLine, snippet := tab.code.selectedLineRange()
			v.reviewDraft.OpenTarget(ReviewCommentTarget{
				RelPath:   tab.relPath,
				StartLine: startLine,
				EndLine:   endLine,
				Snippet:   snippet,
			})
		}
	}
}

func (v *FileViewerState) renderCloseConfirmStrip(pal emui.EmberPalette, sp StudioPalette, tab *openFileTab, onUpdated func()) {
	saving := v.isTabSaving(tab)
	ui.Row().FillWidth().PadX(10).PadY(7).Items(ui.Center).Justify(ui.Between).Gap(8).
		Background(sp.TintAmber).
		Children(func() {
			ui.Text(fmt.Sprintf("「%s」有未保存修改", tab.name)).Grow(1).FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.AccAmber).Ellipsis()
			ui.Row().Shrink(0).Items(ui.Center).Gap(6).Children(func() {
				if emui.SmallActionBtn(pal, "保存并关闭", true, false, saving).Clicked() {
					v.saveTab(tab, true, onUpdated)
				}
				if emui.SmallActionBtn(pal, "放弃并关闭", false, true, false).Clicked() {
					v.closeTabByPath(tab.relPath)
				}
				if emui.SmallActionBtn(pal, "取消", false, false, false).Clicked() {
					v.mu.Lock()
					v.confirmClosePath = ""
					v.mu.Unlock()
				}
			})
		})
	ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
}

func (v *FileViewerState) renderDiskConflictStrip(pal emui.EmberPalette, sp StudioPalette, tab *openFileTab, onUpdated func()) {
	ui.Row().FillWidth().PadX(10).PadY(7).Items(ui.Center).Justify(ui.Between).Gap(8).
		Background(sp.TintAmber).
		Children(func() {
			ui.Text("文件已在磁盘上被修改").Grow(1).FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.AccAmber).Ellipsis()
			ui.Row().Shrink(0).Items(ui.Center).Gap(6).Children(func() {
				if emui.SmallActionBtn(pal, "重新加载", true, false, false).Clicked() {
					v.reloadTabAsync(tab, onUpdated)
				}
				if emui.SmallActionBtn(pal, "忽略", false, false, false).Clicked() {
					tab.externallyModified = false
					v.mu.Lock()
					if tab.conflictModTimeNano != 0 {
						tab.diskModTimeNano = tab.conflictModTimeNano
						tab.conflictModTimeNano = 0
					}
					v.mu.Unlock()
				}
			})
		})
	ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
}

func (v *FileViewerState) renderDiskDeletedStrip(pal emui.EmberPalette, sp StudioPalette, tab *openFileTab, onUpdated func()) {
	saving := v.isTabSaving(tab)
	ui.Row().FillWidth().PadX(10).PadY(7).Items(ui.Center).Justify(ui.Between).Gap(8).
		Background(sp.TintAmber).
		Children(func() {
			ui.Text("文件已在磁盘上被删除").Grow(1).FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.AccAmber).Ellipsis()
			ui.Row().Shrink(0).Items(ui.Center).Gap(6).Children(func() {
				if tab.isEditableKind() {
					if emui.SmallActionBtn(pal, "重新保存", true, false, saving).Clicked() {
						v.saveTab(tab, false, onUpdated)
					}
				}
				if emui.SmallActionBtn(pal, "关闭标签", false, true, false).Clicked() {
					v.closeTabByPath(tab.relPath)
				}
			})
		})
	ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
}

func (v *FileViewerState) renderTabBody(pal emui.EmberPalette, sp StudioPalette, tab *openFileTab, onUpdated func()) {
	if tab.loading {
		ui.Column().Grow(1).FillWidth().Center().Pad(16).Children(func() {
			ui.Text("正在加载 " + tab.name + "…").FontSize(11.5).Color(pal.TextMuted)
		})
		return
	}

	switch tab.kind {
	case worktree.FileKindMarkdown:
		if tab.markdownPreview {
			v.renderMarkdownPreview(sp, tab, onUpdated)
			return
		}
		v.renderCodeTab(pal, sp, tab)
	case worktree.FileKindText:
		v.renderCodeTab(pal, sp, tab)
	case worktree.FileKindImage:
		v.renderImageTab(pal, sp, tab)
	case worktree.FileKindTooLarge:
		v.renderFallbackTab(pal, tab.tooLargeReason, tab)
	default:
		v.renderFallbackTab(pal, "二进制文件不支持内置预览", tab)
	}
}

func (v *FileViewerState) renderCodeTab(pal emui.EmberPalette, sp StudioPalette, tab *openFileTab) {
	tab.code.Render(pal, sp, "代码编辑 "+tab.relPath)
	ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
	line, col := tab.code.cursorLineCol()
	eol := "LF"
	if tab.originalCRLF {
		eol = "CRLF"
	}
	modeLbl := "只读"
	if tab.code.editMode {
		modeLbl = "编辑中"
	}
	ui.Row().FillWidth().Height(22).PadX(10).Items(ui.Center).Justify(ui.Between).Gap(8).
		Background(sp.BgSidebar).
		Children(func() {
			ui.Text(tab.relPath).Grow(1).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink3).Ellipsis()
			ui.Row().Shrink(0).Items(ui.Center).Gap(8).Children(func() {
				if tab.isDirty() {
					ui.Row().Items(ui.Center).Gap(4).Children(func() {
						emui.StatusDot(5, sp.AccAmber)
						ui.Text("未保存").FontSize(10.5).Color(sp.AccAmber)
					})
				}
				ui.Text(fmt.Sprintf("Ln %d, Col %d", line, col)).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink3)
				ui.Text(eol).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink3)
				ui.Text(modeLbl).FontSize(10.5).Color(sp.Ink3)
			})
		})
}

func (v *FileViewerState) renderMarkdownPreview(sp StudioPalette, tab *openFileTab, onUpdated func()) {
	source := tab.code.text()
	if tab.mdState == nil {
		tab.mdState = &markdown.State{
			Style: markdown.Style{
				Size:       13,
				CodeSize:   11.5,
				LineHeight: 21,
				Face:       emui.ProseFontFace(),
				MonoFace:   emui.CodeMonoFace(),
				FillTables: true,
				Highlight:  highlight.MarkdownHighlighter(),
			},
		}
		bindMarkdownFileLinkPointer(tab.mdState, func(relPath string, line int) {
			if v.callbacks.OnOpenFile != nil {
				v.callbacks.OnOpenFile(relPath, line)
				return
			}
			v.OpenFile(relPath, line, false, v.activeOnUpdated)
		})
	}
	v.mu.Lock()
	workDir := v.workDir
	v.mu.Unlock()
	linkedSource := source
	if workDir != "" {
		baseDir := path.Dir(tab.relPath)
		if baseDir == "." {
			baseDir = ""
		}
		var index *worktree.WorkspaceFileIndex
		var indexRev uint64
		if v.callbacks.GetFileIndex != nil {
			index, indexRev = v.callbacks.GetFileIndex(workDir)
		}
		linkedSource = tab.mdLinks.resolve(workDir, baseDir, source, index, indexRev)
	}
	tab.mdState.Look = studioMarkdownLook(sp)
	tab.mdState.Source = linkedSource
	h := tab.mdState.Height()
	if h <= 0 {
		h = float32(strings.Count(source, "\n")+2) * 21
		if onUpdated != nil {
			onUpdated()
		}
	}

	ui.Scroll().Grow(1).FillWidth().Background(sp.BgCanvas).Children(func() {
		ui.Column().FillWidth().PadX(16).PadY(14).Children(func() {
			markdown.View("Markdown 预览 "+tab.relPath, tab.mdState).FillWidth().Height(h)
		})
	})
}

func (v *FileViewerState) renderImageTab(pal emui.EmberPalette, sp StudioPalette, tab *openFileTab) {
	if tab.imgErr != "" || tab.bitmap.Width <= 0 || tab.bitmap.Height <= 0 {
		msg := tab.imgErr
		if msg == "" {
			msg = "图片解码失败"
		}
		v.renderFallbackTab(pal, msg, tab)
		return
	}
	if tab.imgView == nil {
		tab.imgView = vivaimage.New()
	}

	ui.Column().Grow(1).FillWidth().Background(sp.BgCode).Pad(12).Children(func() {
		tab.imgView.Reset().Bitmap(tab.bitmap).Fit()
		vivaimage.View("图片预览 "+tab.relPath, tab.imgView).Grow(1).FillWidth()
		if tab.imgView.Clicked() {
			v.imgPreview.Open()
		}
	})
	ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
	ui.Row().FillWidth().Height(24).PadX(10).Items(ui.Center).Justify(ui.Between).Gap(8).
		Background(sp.BgSidebar).
		Children(func() {
			ui.Text(tab.relPath).Grow(1).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink3).Ellipsis()
			ui.Text(fmt.Sprintf("%d × %d · %s", tab.imgW, tab.imgH, formatPreviewBytes(tab.sizeBytes))).
				Shrink(0).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink3)
		})

	if v.imgPreview != nil && v.imgPreview.IsOpen() {
		v.imgPreview.View(imagepreview.Spec{
			Bitmap: tab.bitmap,
			Title:  tab.name,
			Labels: [4]string{"缩小", "放大", "适应窗口", "原始尺寸"},
		})
	}
}

func (v *FileViewerState) renderFallbackTab(pal emui.EmberPalette, message string, tab *openFileTab) {
	if message == "" {
		message = "该文件暂不支持内置预览"
	}
	ui.Column().Grow(1).FillWidth().Center().Pad(20).Gap(10).Children(func() {
		ui.Wrap(message).FontSize(12).Color(pal.TextSecondary)
		if tab.sizeBytes > 0 {
			ui.Text(formatPreviewBytes(tab.sizeBytes)).FontSize(11).MonoFace(emui.CodeMonoFace()).Color(pal.TextMuted)
		}
		if emui.SmallActionBtn(pal, "在外部编辑器打开", true, false, false).Clicked() {
			v.openTabExternal(tab)
		}
	})
}

func viewerSaveBtn(pal emui.EmberPalette, sp StudioPalette, label string, primary, disabled bool) ui.Box {
	bg := sp.BgPill
	border := sp.LineSubtle
	fg := sp.Ink2
	hoverBg := sp.BgHover
	if primary {
		bg = sp.BtnPrimaryBg
		border = sp.BtnPrimaryBg
		fg = sp.BtnPrimaryFg
		hoverBg = pal.PrimaryBtnHoverBg
	}
	btn := ui.Row().Height(24).PadX(8).Shrink(0).Items(ui.Center).Justify(ui.Center).Gap(4).Radius(6).
		Background(bg).Border(1, border)
	if disabled {
		btn.Opacity(0.45).HitWith(ui.ID(), label, gfx.HitOptions{Disabled: true})
	} else {
		btn.Hit(ui.ID(), label).Hover(ui.Look{}.Background(hoverBg))
	}
	btn.Tooltip("保存文件 (Ctrl+S)")
	btn.Children(func() {
		ui.Icon(emui.IconSave).Size(11.5, 11.5).Color(fg)
		ui.Text(label).FontSize(10.5).Weight(gfx.WeightMedium).Color(fg)
	})
	return btn
}

func viewerActionIconBtn(sp StudioPalette, icon gfx.Icon, hitLabel, tip string, active bool) ui.Box {
	fg := sp.Ink2
	if active {
		fg = sp.Ink1
	}
	btn := ui.Row().Size(24, 24).Shrink(0).Center().Radius(6).
		Hit(ui.ID(), hitLabel).
		Tooltip(tip).
		Hover(ui.Look{}.Background(sp.BgHover))
	if active {
		btn.Background(sp.BgActive)
	}
	btn.Children(func() {
		ui.Icon(icon).Size(12.5, 12.5).Color(fg)
	})
	return btn
}

func viewerCompactPillBtn(sp StudioPalette, icon gfx.Icon, label, tip string, active bool) ui.Box {
	fg := sp.Ink2
	if active {
		fg = sp.Ink1
	}
	btn := ui.Row().Height(24).PadX(7).Radius(6).Items(ui.Center).Gap(4).
		Hit(ui.ID(), label).
		Tooltip(tip).
		Hover(ui.Look{}.Background(sp.BgHover))
	if active {
		btn.Background(sp.BgActive)
	}
	btn.Children(func() {
		ui.Icon(icon).Size(11.5, 11.5).Color(fg)
		ui.Text(label).FontSize(11).Color(fg)
	})
	return btn
}

// decodePreviewBitmap decodes PNG/JPEG/GIF bytes into Viva's immutable premultiplied BGRA gfx.Bitmap.
func decodePreviewBitmap(raw []byte) (gfx.Bitmap, int, int, error) {
	cfg, _, err := stdimage.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return gfx.Bitmap{}, 0, 0, fmt.Errorf("无法读取图片信息: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return gfx.Bitmap{}, 0, 0, fmt.Errorf("无效的图片尺寸: %d×%d", cfg.Width, cfg.Height)
	}
	if cfg.Width > maxPreviewImageDimension || cfg.Height > maxPreviewImageDimension {
		return gfx.Bitmap{}, 0, 0, fmt.Errorf("图片尺寸 %d×%d 超过内置预览上限 (%d×%d)",
			cfg.Width, cfg.Height, maxPreviewImageDimension, maxPreviewImageDimension)
	}

	src, _, err := stdimage.Decode(bytes.NewReader(raw))
	if err != nil {
		return gfx.Bitmap{}, 0, 0, fmt.Errorf("图片解码失败: %w", err)
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || w > maxPreviewImageDimension || h > maxPreviewImageDimension {
		return gfx.Bitmap{}, 0, 0, fmt.Errorf("图片尺寸超出安全范围")
	}

	// stdimage.RGBA stores alpha-premultiplied RGBA; swap R and B to produce Viva premultiplied BGRA.
	rgba := stdimage.NewRGBA(stdimage.Rect(0, 0, w, h))
	draw.Draw(rgba, rgba.Bounds(), src, b.Min, draw.Src)

	pix := make([]byte, w*h*4)
	for i := 0; i < len(pix); i += 4 {
		pix[i+0] = rgba.Pix[i+2] // B
		pix[i+1] = rgba.Pix[i+1] // G
		pix[i+2] = rgba.Pix[i+0] // R
		pix[i+3] = rgba.Pix[i+3] // A
	}
	return gfx.Bitmap{
		Pix:     pix,
		Width:   w,
		Height:  h,
		Stride:  w * 4,
		ID:      nextPreviewBitmapID.Add(1),
		Version: 1,
	}, w, h, nil
}

func formatPreviewBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024.0)
	default:
		return fmt.Sprintf("%.2f MiB", float64(n)/(1024.0*1024.0))
	}
}
