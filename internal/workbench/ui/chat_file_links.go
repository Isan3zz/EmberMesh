package ui

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/markdown"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/worktree"
)

const (
	workspaceFileLinkPrefix       = "https://embermesh.local/file?"
	maxAttachmentPathCacheSize    = 512
	markdownLinkDragSlopSquaredPx = 64 // 8px click-slop radius before treating pointer motion as drag-cancel
)

func encodeWorkspaceFileLink(relPath string, line int) string {
	clean := strings.TrimSpace(relPath)
	if clean == "" {
		return ""
	}
	q := url.Values{}
	q.Set("path", clean)
	if line > 0 {
		q.Set("line", strconv.Itoa(line))
	}
	return workspaceFileLinkPrefix + q.Encode()
}

func decodeWorkspaceFileLink(dest string) (relPath string, line int, ok bool) {
	if !strings.HasPrefix(dest, workspaceFileLinkPrefix) {
		return "", 0, false
	}
	q, err := url.ParseQuery(dest[len(workspaceFileLinkPrefix):])
	if err != nil {
		return "", 0, false
	}
	relPath = strings.TrimSpace(q.Get("path"))
	if relPath == "" || strings.ContainsRune(relPath, 0) {
		return "", 0, false
	}
	if rawLine := strings.TrimSpace(q.Get("line")); rawLine != "" {
		n, convErr := strconv.Atoi(rawLine)
		if convErr != nil || n <= 0 {
			return "", 0, false
		}
		line = n
	}
	return relPath, line, true
}

func formatFileLocation(relPath string, line int) string {
	if line > 0 {
		return fmt.Sprintf("%s:%d", relPath, line)
	}
	return relPath
}

// markdownLinkCache caches LinkifyWorkspaceMarkdown output on the UI thread keyed by
// (workDir, baseDir, indexRev, raw) so warm frames incur zero os.Stat or Markdown rescans.
type markdownLinkCache struct {
	valid    bool
	workDir  string
	baseDir  string
	indexRev uint64
	raw      string
	linked   string
}

func (c *markdownLinkCache) resolve(workDir, baseDir, raw string, index *worktree.WorkspaceFileIndex, indexRev uint64) string {
	wd := strings.TrimSpace(workDir)
	if wd == "" || raw == "" {
		return raw
	}
	linkify := func() string {
		if index != nil {
			return index.LinkifyMarkdown(baseDir, raw, encodeWorkspaceFileLink)
		}
		return worktree.LinkifyWorkspaceMarkdown(wd, baseDir, raw, nil, encodeWorkspaceFileLink)
	}
	if c == nil {
		return linkify()
	}
	if c.valid && c.workDir == wd && c.baseDir == baseDir && c.indexRev == indexRev && c.raw == raw {
		return c.linked
	}
	linked := linkify()
	c.valid = true
	c.workDir = wd
	c.baseDir = baseDir
	c.indexRev = indexRev
	c.raw = raw
	c.linked = linked
	return linked
}

// userFileRefsCache caches ExtractWorkspaceFileRefs output on the UI thread per user message.
type userFileRefsCache struct {
	valid    bool
	workDir  string
	indexRev uint64
	raw      string
	refs     []worktree.WorkspaceFileRef
}

func (c *userFileRefsCache) resolve(workDir, raw string, index *worktree.WorkspaceFileIndex, indexRev uint64) []worktree.WorkspaceFileRef {
	wd := strings.TrimSpace(workDir)
	if wd == "" || raw == "" {
		return nil
	}
	extract := func() []worktree.WorkspaceFileRef {
		if index != nil {
			return index.ExtractFileRefs(raw)
		}
		return worktree.ExtractWorkspaceFileRefs(wd, raw, nil)
	}
	if c == nil {
		return extract()
	}
	if c.valid && c.workDir == wd && c.indexRev == indexRev && c.raw == raw {
		return c.refs
	}
	refs := extract()
	c.valid = true
	c.workDir = wd
	c.indexRev = indexRev
	c.raw = raw
	c.refs = refs
	return refs
}

// workspaceSingleFileCache caches ResolveWorkspaceFileRef output on the UI thread for single-target
// items such as permission approval cards.
type workspaceSingleFileCache struct {
	valid    bool
	workDir  string
	indexRev uint64
	rawRef   string
	relPath  string
	line     int
	ok       bool
}

func (c *workspaceSingleFileCache) resolve(workDir, rawRef string, index *worktree.WorkspaceFileIndex, indexRev uint64) (relPath string, line int, ok bool) {
	wd := strings.TrimSpace(workDir)
	ref := strings.TrimSpace(rawRef)
	if wd == "" || ref == "" {
		return "", 0, false
	}
	resolveOne := func() (string, int, bool) {
		if index != nil {
			return index.ResolveFileRef("", ref)
		}
		return worktree.ResolveWorkspaceFileRef(wd, "", ref, nil)
	}
	if c == nil {
		return resolveOne()
	}
	if c.valid && c.workDir == wd && c.indexRev == indexRev && c.rawRef == ref {
		return c.relPath, c.line, c.ok
	}
	rel, ln, matched := resolveOne()
	c.valid = true
	c.workDir = wd
	c.indexRev = indexRev
	c.rawRef = ref
	c.relPath = rel
	c.line = ln
	c.ok = matched
	return rel, ln, matched
}

type cachedRelPathResult struct {
	relPath string
	ok      bool
}

type workspaceAttachmentPathCache struct {
	workDir  string
	indexRev uint64
	entries  map[string]cachedRelPathResult
}

// bindMarkdownFileLinkPointer wires primary-click activation on sentinel workspace file links
// rendered inside a Viva markdown.State without claiming non-workspace external links or IME focus.
func bindMarkdownFileLinkPointer(st *markdown.State, onOpenFile func(relPath string, line int)) {
	if st == nil || onOpenFile == nil {
		return
	}
	var (
		pressedDest string
		downX       float32
		downY       float32
		dragged     bool
	)
	resetPress := func() {
		pressedDest = ""
		dragged = false
	}
	movedPastSlop := func(x, y float32) bool {
		dx := x - downX
		dy := y - downY
		return dx*dx+dy*dy > markdownLinkDragSlopSquaredPx
	}
	st.Pointer = func(ev gfx.PointerEvent) gfx.EventResult {
		switch ev.Kind {
		case gfx.PointerDown:
			if ev.Button != gfx.PointerButtonPrimary {
				return gfx.EventResult{}
			}
			idx, ok := st.LinkIndex(ev.Target)
			if !ok {
				resetPress()
				return gfx.EventResult{}
			}
			dest := st.Link(idx)
			if _, _, valid := decodeWorkspaceFileLink(dest); !valid {
				resetPress()
				return gfx.EventResult{}
			}
			pressedDest = dest
			downX, downY = ev.X, ev.Y
			dragged = false
			return gfx.EventResult{Handled: true}
		case gfx.PointerMove:
			if pressedDest != "" && !dragged && movedPastSlop(ev.X, ev.Y) {
				dragged = true
			}
			return gfx.EventResult{}
		case gfx.PointerUp:
			if ev.Button != gfx.PointerButtonPrimary || pressedDest == "" {
				return gfx.EventResult{}
			}
			dest := pressedDest
			canceled := dragged || movedPastSlop(ev.X, ev.Y)
			resetPress()
			if !canceled {
				if idx, ok := st.LinkIndex(ev.Target); ok && st.Link(idx) == dest {
					if relPath, line, valid := decodeWorkspaceFileLink(dest); valid {
						onOpenFile(relPath, line)
					}
				}
			}
			return gfx.EventResult{Handled: true, Repaint: true}
		case gfx.PointerExit:
			if !ev.Captured {
				resetPress()
			}
			return gfx.EventResult{}
		default:
			return gfx.EventResult{}
		}
	}
}

func (c *StudioController) workspaceFileIndexFor(workDir string) (*worktree.WorkspaceFileIndex, uint64) {
	wd := strings.TrimSpace(workDir)
	if wd == "" || c.rightPanel == nil {
		return nil, 0
	}
	return c.rightPanel.FileIndexSnapshotFor(wd, c.InvalidateUI)
}

func (c *StudioController) resolveCachedAttachmentRelPath(workDir string, index *worktree.WorkspaceFileIndex, indexRev uint64, rawPath string) (string, bool) {
	wd := strings.TrimSpace(workDir)
	ref := strings.TrimSpace(rawPath)
	if wd == "" || ref == "" {
		return "", false
	}
	cache := &c.attachmentPathCache
	if cache.entries == nil || cache.workDir != wd || cache.indexRev != indexRev {
		cache.workDir = wd
		cache.indexRev = indexRev
		cache.entries = make(map[string]cachedRelPathResult)
	}
	if entry, hit := cache.entries[ref]; hit {
		return entry.relPath, entry.ok
	}
	if len(cache.entries) >= maxAttachmentPathCacheSize {
		cache.entries = make(map[string]cachedRelPathResult)
	}
	var rel string
	var ok bool
	if index != nil {
		rel, _, ok = index.ResolveFileRef("", ref)
	} else {
		rel, _, ok = worktree.ResolveWorkspaceFileRef(wd, "", ref, nil)
	}
	cache.entries[ref] = cachedRelPathResult{relPath: rel, ok: ok}
	return rel, ok
}

func (c *StudioController) renderUserMessageFileRefs(sp StudioPalette, m *ChatMessage) {
	if m == nil || strings.TrimSpace(m.Text) == "" {
		return
	}
	workDir := strings.TrimSpace(c.activeRightWorkspaceContext().WorkDir)
	if workDir == "" {
		return
	}
	index, indexRev := c.workspaceFileIndexFor(workDir)
	refs := m.userFileRefs.resolve(workDir, m.Text, index, indexRev)
	if len(refs) == 0 {
		return
	}

	var attRelSet map[string]struct{}
	if len(m.Attachments) > 0 {
		attRelSet = make(map[string]struct{}, len(m.Attachments))
		for _, att := range m.Attachments {
			if rel, ok := c.resolveCachedAttachmentRelPath(workDir, index, indexRev, att.Path); ok {
				attRelSet[rel] = struct{}{}
			}
		}
	}

	visible := make([]worktree.WorkspaceFileRef, 0, len(refs))
	for _, ref := range refs {
		if ref.Line == 0 {
			if _, dup := attRelSet[ref.RelPath]; dup {
				continue
			}
		}
		visible = append(visible, ref)
	}
	if len(visible) == 0 {
		return
	}

	ui.Flow().Gap(6).Children(func() {
		for _, item := range visible {
			ref := item
			chip := ui.Row().Height(22).MaxWidth(260).PadX(7).Radius(6).Items(ui.Center).Gap(4).
				Background(sp.BgPill).Border(1, sp.LineSubtle).
				Hit(ui.ID(), "打开对话文件 "+ref.Display).
				Tooltip("在右侧面板查看 " + ref.Display).
				Hover(ui.Look{}.Background(sp.TintSky))
			chip.Children(func() {
				ui.Icon(emui.IconFileText).Size(11, 11).Color(sp.AccSky).Shrink(0)
				ui.Text(ref.Display).FontSize(11).MonoFace(emui.CodeMonoFace()).Color(sp.AccSky).Ellipsis()
			})
			if chip.Clicked() {
				c.openWorkspaceFileInInspector(ref.RelPath, ref.Line, false)
			}
		}
	})
}
