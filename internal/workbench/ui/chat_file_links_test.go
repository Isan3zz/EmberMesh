package ui

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui/markdown"

	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/store"
	"embermesh/internal/workbench/worktree"
)

func writeWorkspaceTestFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func makeFileURIForTest(absPath string, line int) string {
	slashed := filepath.ToSlash(absPath)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	u := &url.URL{Scheme: "file", Path: slashed}
	if line > 0 {
		u.Fragment = fmt.Sprintf("L%d", line)
	}
	return u.String()
}

func studioFindLinkHit(driver *vapp.Driver, label string) (gfx.Hit, bool) {
	_ = driver.Pump()
	for _, hit := range driver.Snapshot().Hits {
		if hit.Role == gfx.RoleLink && hit.Label == label {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

func studioClickLinkHit(t *testing.T, driver *vapp.Driver, label string) {
	t.Helper()
	hit, ok := studioFindLinkHit(driver, label)
	if !ok {
		var links []string
		for _, h := range driver.Snapshot().Hits {
			if h.Role == gfx.RoleLink {
				links = append(links, h.Label)
			}
		}
		t.Fatalf("no link hit with label %q; available links: %v", label, links)
	}
	b := hit.Bounds
	if err := driver.Click(b.X+b.Width/2, b.Y+b.Height/2); err != nil {
		t.Fatalf("click link %q failed: %v", label, err)
	}
	_ = driver.Pump()
}

func studioHasExactHit(driver *vapp.Driver, label string) bool {
	_ = driver.Pump()
	for _, hit := range driver.Snapshot().Hits {
		if hit.Label == label {
			return true
		}
	}
	return false
}

func setupChatFileLinksThread(t *testing.T, repoDir string, diffOpen bool) (*StudioController, *vapp.Driver, store.ThreadMeta) {
	t.Helper()
	storeDir := t.TempDir()
	st, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.UpsertProject(store.Project{
		Name:      "chat-links-proj",
		Path:      repoDir,
		IsGitRepo: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.UpsertThread(store.ThreadMeta{
		ProjectID:     proj.ID,
		AgentKind:     "claude",
		Title:         "Chat file links thread",
		WorkDir:       repoDir,
		WorkspaceMode: store.WorkspaceModeDirect,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdatePreferences(func(p *store.StudioPreferences) {
		p.ActiveThreadID = th.ID
		p.DiffOpen = diffOpen
		p.RightPanelTab = string(RightTabChanges)
	}); err != nil {
		t.Fatal(err)
	}
	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})
	return ctrl, driver, th
}

func TestChatFileLinksEncodeDecodeAndPointerGuards(t *testing.T) {
	encoded := encodeWorkspaceFileLink("docs/my spec.md", 12)
	if !strings.HasPrefix(encoded, workspaceFileLinkPrefix) {
		t.Fatalf("expected sentinel prefix, got %q", encoded)
	}
	rel, line, ok := decodeWorkspaceFileLink(encoded)
	if !ok || rel != "docs/my spec.md" || line != 12 {
		t.Fatalf("decode round-trip failed: rel=%q line=%d ok=%v", rel, line, ok)
	}

	encodedNoLine := encodeWorkspaceFileLink("pkg/demo.go", 0)
	rel, line, ok = decodeWorkspaceFileLink(encodedNoLine)
	if !ok || rel != "pkg/demo.go" || line != 0 {
		t.Fatalf("decode without line failed: rel=%q line=%d ok=%v", rel, line, ok)
	}

	for _, bad := range []string{
		"",
		"https://example.com/file?path=pkg/demo.go",
		workspaceFileLinkPrefix,
		workspaceFileLinkPrefix + "line=5",
		workspaceFileLinkPrefix + "path=pkg/demo.go&line=0",
		workspaceFileLinkPrefix + "path=pkg/demo.go&line=-3",
		workspaceFileLinkPrefix + "path=pkg/demo.go&line=abc",
		workspaceFileLinkPrefix + "path=bad%00.go",
	} {
		if gotRel, gotLine, gotOK := decodeWorkspaceFileLink(bad); gotOK {
			t.Fatalf("expected decode failure for %q, got rel=%q line=%d", bad, gotRel, gotLine)
		}
	}

	// Verify non-workspace markdown links and pointer cancellation do not trigger callback.
	var opened []string
	st := &markdown.State{}
	bindMarkdownFileLinkPointer(st, func(relPath string, ln int) {
		opened = append(opened, formatFileLocation(relPath, ln))
	})
	if res := st.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary}); res.Handled {
		t.Fatal("expected secondary button ignored")
	}
	if res := st.Pointer(gfx.PointerEvent{Kind: gfx.PointerExit, Captured: false}); res.Handled {
		t.Fatal("expected uncaptured exit unhandled")
	}
	if len(opened) != 0 {
		t.Fatalf("expected no opened files, got %v", opened)
	}

	// Verify UI caches hit in O(1) with zero os.Stat on unchanged (workDir, baseDir, indexRev, source),
	// and invalidate once when indexRev advances.
	repo := t.TempDir()
	writeWorkspaceTestFiles(t, repo, map[string]string{
		"pkg/cached.go": "package pkg\n",
	})
	var mdCache markdownLinkCache
	var userCache userFileRefsCache
	var singleCache workspaceSingleFileCache
	compiledIdx := worktree.NewWorkspaceFileIndex(repo, []string{"pkg/cached.go"}, true)

	linked1 := mdCache.resolve(repo, "", "see `pkg/cached.go:2`", compiledIdx, 1)
	if !strings.Contains(linked1, workspaceFileLinkPrefix) {
		t.Fatalf("expected linkified markdown, got %q", linked1)
	}
	refs1 := userCache.resolve(repo, "check pkg/cached.go:2", compiledIdx, 1)
	if len(refs1) != 1 || refs1[0].RelPath != "pkg/cached.go" || refs1[0].Line != 2 {
		t.Fatalf("unexpected user refs: %+v", refs1)
	}
	sRel, sLine, sOK := singleCache.resolve(repo, "pkg/cached.go:2", compiledIdx, 1)
	if !sOK || sRel != "pkg/cached.go" || sLine != 2 {
		t.Fatalf("unexpected single ref: rel=%q line=%d ok=%v", sRel, sLine, sOK)
	}

	// Remove the file from disk; warm caches with same indexRev must NOT re-stat disk.
	if err := os.Remove(filepath.Join(repo, "pkg", "cached.go")); err != nil {
		t.Fatal(err)
	}
	if linked2 := mdCache.resolve(repo, "", "see `pkg/cached.go:2`", compiledIdx, 1); linked2 != linked1 {
		t.Fatalf("expected warm markdownLinkCache hit without os.Stat, got %q", linked2)
	}
	if refs2 := userCache.resolve(repo, "check pkg/cached.go:2", compiledIdx, 1); len(refs2) != 1 {
		t.Fatalf("expected warm userFileRefsCache hit without os.Stat, got %+v", refs2)
	}
	if _, _, ok2 := singleCache.resolve(repo, "pkg/cached.go:2", compiledIdx, 1); !ok2 {
		t.Fatal("expected warm workspaceSingleFileCache hit without os.Stat")
	}

	// Bumping indexRev invalidates all caches and reflects deletion.
	if linked3 := mdCache.resolve(repo, "", "see `pkg/cached.go:2`", nil, 2); strings.Contains(linked3, workspaceFileLinkPrefix) {
		t.Fatalf("expected cache invalidation on indexRev change, got %q", linked3)
	}
	if refs3 := userCache.resolve(repo, "check pkg/cached.go:2", nil, 2); len(refs3) != 0 {
		t.Fatalf("expected user cache invalidation on indexRev change, got %+v", refs3)
	}
	if _, _, ok3 := singleCache.resolve(repo, "pkg/cached.go:2", nil, 2); ok3 {
		t.Fatal("expected single cache invalidation on indexRev change")
	}

	// Verify FileIndexSnapshotFor never leaks index across mismatched workDir.
	exp := NewFileExplorerState(FileExplorerCallbacks{})
	exp.SetWorkDir(repo, nil)
	if idx, rev := exp.FileIndexSnapshotFor(t.TempDir(), nil); idx != nil || rev != 0 {
		t.Fatalf("expected (nil, 0) for mismatched workDir, got (%v, %d)", idx, rev)
	}
}

func TestChatFileLinksAssistantMarkdown(t *testing.T) {
	repo := t.TempDir()
	writeWorkspaceTestFiles(t, repo, map[string]string{
		"internal/workbench/ui/controller.go": strings.Join([]string{
			"package ui",
			"",
			"// line 3",
			"// line 4",
			"// line 5",
			"func targetLineSix() {}",
			"// line 7",
			"// line 8",
		}, "\n") + "\n",
		"pkg/demo.go": strings.Join([]string{
			"package pkg",
			"",
			"// line 3",
			"func demoLineFour() {}",
			"// line 5",
			"// line 6",
			"// line 7",
			"// line 8",
			"func fencedLineNine() {}",
		}, "\n") + "\n",
		"docs/guide.md": "# Guide\n\nline 3\nline 4\n",
	})

	ctrl, driver, th := setupChatFileLinksThread(t, repo, false)
	if ctrl.State().Panels.DiffOpen {
		t.Fatal("expected right panel initially closed")
	}

	ctrlAbs := filepath.Join(repo, "internal", "workbench", "ui", "controller.go")
	mdBody := fmt.Sprintf(
		"请检查 [controller.go](%s)、`pkg/demo.go:4`、docs/guide.md 以及 [外部链接](https://example.com)。\n\n```\npkg/demo.go:9\n```\n",
		makeFileURIForTest(ctrlAbs, 6),
	)

	ctrl.PostUI(func() {
		ctrl.State().MessagesByThread[th.ID] = []*ChatMessage{
			{
				TurnID: "turn_md_1",
				Role:   "assistant",
				Segments: []TurnSegment{
					{
						Kind: SegmentText,
						Text: mdBody,
					},
				},
			},
		}
	})

	waitStudio(t, driver, func() bool {
		_, ok1 := studioFindLinkHit(driver, "controller.go")
		_, ok2 := studioFindLinkHit(driver, "pkg/demo.go:4")
		_, ok3 := studioFindLinkHit(driver, "docs/guide.md")
		_, ok4 := studioFindLinkHit(driver, "外部链接")
		return ok1 && ok2 && ok3 && ok4
	}, "assistant markdown workspace file links rendered")

	// Fenced code block contents must never be linkified.
	if _, fencedHit := studioFindLinkHit(driver, "pkg/demo.go:9"); fencedHit {
		t.Fatal("expected fenced code block reference pkg/demo.go:9 NOT to become a link hit")
	}

	// Clicking a normal external https link must not open the right inspector.
	studioClickLinkHit(t, driver, "外部链接")
	if ctrl.State().Panels.DiffOpen {
		t.Fatal("expected clicking non-workspace https link not to open right panel")
	}

	// Pressing down on a workspace link, dragging away (>8px), and releasing must cancel activation.
	ctrlHit, ok := studioFindLinkHit(driver, "controller.go")
	if !ok {
		t.Fatal("expected controller.go link hit")
	}
	startX := ctrlHit.Bounds.X + ctrlHit.Bounds.Width/2
	startY := ctrlHit.Bounds.Y + ctrlHit.Bounds.Height/2
	if err := driver.Press(startX, startY, gfx.PointerButtonPrimary); err != nil {
		t.Fatalf("press on link failed: %v", err)
	}
	if err := driver.Move(startX+40, startY+24); err != nil {
		t.Fatalf("move away from link failed: %v", err)
	}
	if err := driver.Release(startX+40, startY+24, gfx.PointerButtonPrimary); err != nil {
		t.Fatalf("release away from link failed: %v", err)
	}
	_ = driver.Pump()
	if ctrl.State().Panels.DiffOpen {
		t.Fatal("expected dragging away from workspace link to cancel opening right panel")
	}

	// 1. Click [controller.go](file:///...#L6) -> auto-expands right panel, switches to Files, jumps to line 6.
	studioClickLinkHit(t, driver, "controller.go")
	if !ctrl.State().Panels.DiffOpen {
		t.Fatal("expected clicking markdown file link to auto-open right panel")
	}
	if ctrl.rightPanel.ActiveTab() != RightTabFiles {
		t.Fatalf("expected right panel switched to Files tab, got %q", ctrl.rightPanel.ActiveTab())
	}
	viewer := ctrl.rightPanel.viewer
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "internal/workbench/ui/controller.go" && !tb.loading
	}, "controller.go loaded from markdown link")
	_ = driver.Pump()
	if line, _ := viewer.activeTab().code.cursorLineCol(); line != 6 {
		t.Fatalf("expected controller.go revealed at line 6, got line %d", line)
	}

	// 2. Click inline code `pkg/demo.go:4` -> opens pkg/demo.go at line 4.
	studioClickLinkHit(t, driver, "pkg/demo.go:4")
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "pkg/demo.go" && !tb.loading
	}, "pkg/demo.go loaded from inline code link")
	_ = driver.Pump()
	if line, _ := viewer.activeTab().code.cursorLineCol(); line != 4 {
		t.Fatalf("expected pkg/demo.go revealed at line 4, got line %d", line)
	}

	// 3. Click bare path docs/guide.md -> opens docs/guide.md.
	studioClickLinkHit(t, driver, "docs/guide.md")
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "docs/guide.md" && !tb.loading
	}, "docs/guide.md loaded from bare path link")
}

func TestChatFileLinksToolCards(t *testing.T) {
	repo := t.TempDir()
	writeWorkspaceTestFiles(t, repo, map[string]string{
		"internal/workbench/ui/controller.go": "package ui\n\n// line 3\n",
		"pkg/codex_target.go":                 "package pkg\n\n// line 3\nfunc CodexPatched() {}\n",
	})

	ctrl, driver, th := setupChatFileLinksThread(t, repo, false)

	ctrl.PostUI(func() {
		ctrl.State().MessagesByThread[th.ID] = []*ChatMessage{
			{
				TurnID: "turn_tools_links",
				Role:   "assistant",
				Tools: []ToolCardItem{
					{
						Key:          "call_compact",
						ToolKind:     "read",
						ToolName:     "Read",
						InputSummary: "ui/controller.go",
						RawInput:     "",
						Done:         true,
					},
					{
						Key:          "call_codex_changes",
						ToolKind:     "edit",
						ToolName:     "apply_patch",
						InputSummary: "codex_target.go",
						RawInput:     `{"changes":[{"path":"pkg/codex_target.go","line":4}]}`,
						Done:         true,
					},
				},
			},
		}
	})

	// Wait for background workspace index load so compacted "ui/controller.go" resolves.
	waitStudio(t, driver, func() bool {
		return studioHasHit(driver, "打开工具文件 internal/workbench/ui/controller.go") &&
			studioHasHit(driver, "打开工具文件 pkg/codex_target.go")
	}, "async workspace index resolved compacted and Codex changes tool file links")

	// Click compacted tool filename -> opens controller.go WITHOUT toggling tool drawer expansion.
	studioClickHit(t, driver, "打开工具文件 internal/workbench/ui/controller.go")
	if !ctrl.State().Panels.DiffOpen || ctrl.rightPanel.ActiveTab() != RightTabFiles {
		t.Fatalf("expected right panel open on Files tab, open=%v tab=%q", ctrl.State().Panels.DiffOpen, ctrl.rightPanel.ActiveTab())
	}
	viewer := ctrl.rightPanel.viewer
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "internal/workbench/ui/controller.go" && !tb.loading
	}, "controller.go opened from compacted tool filename pill")

	compactTool := &ctrl.State().MessagesByThread[th.ID][0].Tools[0]
	if compactTool.Expanded {
		t.Fatal("expected clicking tool filename pill NOT to toggle drawer Expanded")
	}

	// Click Codex changes tool filename -> opens pkg/codex_target.go at line 4 WITHOUT expanding drawer.
	studioClickHit(t, driver, "打开工具文件 pkg/codex_target.go")
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "pkg/codex_target.go" && !tb.loading
	}, "pkg/codex_target.go opened from Codex changes tool filename pill")
	_ = driver.Pump()
	if line, _ := viewer.activeTab().code.cursorLineCol(); line != 4 {
		t.Fatalf("expected pkg/codex_target.go revealed at line 4, got line %d", line)
	}
	codexTool := &ctrl.State().MessagesByThread[th.ID][0].Tools[1]
	if codexTool.Expanded {
		t.Fatal("expected clicking Codex tool filename pill NOT to toggle drawer Expanded")
	}
}

func TestChatFileLinksAttachmentsAndUserRefs(t *testing.T) {
	repo := t.TempDir()
	outsideDir := t.TempDir()
	writeWorkspaceTestFiles(t, repo, map[string]string{
		"pkg/demo.go": strings.Join([]string{
			"package pkg",
			"",
			"// line 3",
			"func Target() {}",
			"// line 5",
			"// line 6",
		}, "\n") + "\n",
		"docs/notes.txt": "workspace notes\n",
	})
	outsidePath := filepath.Join(outsideDir, "outside.txt")
	if err := os.WriteFile(outsidePath, []byte("outside workspace\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	demoAbs := filepath.Join(repo, "pkg", "demo.go")
	ctrl, driver, th := setupChatFileLinksThread(t, repo, false)

	ctrl.PostUI(func() {
		ctrl.State().MessagesByThread[th.ID] = []*ChatMessage{
			{
				TurnID: "turn_user_refs",
				Role:   "user",
				Text:   "请看 @pkg/demo.go:L4-L6 以及 docs/notes.txt（另外 pkg/demo.go 已作为附件附带）",
				Attachments: []harness.Attachment{
					{Name: "demo.go", Path: demoAbs, Kind: "file", SizeBytes: 64},
					{Name: "outside.txt", Path: outsidePath, Kind: "file", SizeBytes: 18},
				},
			},
		}
		ctrl.State().Composer.Attachments = []harness.Attachment{
			{Name: "demo.go", Path: demoAbs, Kind: "file", SizeBytes: 64},
			{Name: "outside.txt", Path: outsidePath, Kind: "file", SizeBytes: 18},
		}
	})

	waitStudio(t, driver, func() bool {
		return studioHasHit(driver, "打开消息附件 demo.go") &&
			studioHasHit(driver, "预览待发送附件 demo.go") &&
			studioHasExactHit(driver, "打开对话文件 pkg/demo.go:4") &&
			studioHasExactHit(driver, "打开对话文件 docs/notes.txt")
	}, "attachment and user file reference chips rendered")

	// External (out-of-workspace) attachments must not get clickable inspector hits.
	if studioHasHit(driver, "打开消息附件 outside.txt") || studioHasHit(driver, "预览待发送附件 outside.txt") {
		t.Fatal("expected out-of-workspace attachment not to be clickable")
	}
	// Duplicate line-0 ref matching an existing message attachment must be skipped.
	if studioHasExactHit(driver, "打开对话文件 pkg/demo.go") {
		t.Fatal("expected duplicate line-0 user file ref skipped when already in message attachments")
	}

	viewer := ctrl.rightPanel.viewer

	// 1. Click sent message attachment -> opens pkg/demo.go.
	studioClickHit(t, driver, "打开消息附件 demo.go")
	if !ctrl.State().Panels.DiffOpen || ctrl.rightPanel.ActiveTab() != RightTabFiles {
		t.Fatalf("expected right panel open on Files tab, open=%v tab=%q", ctrl.State().Panels.DiffOpen, ctrl.rightPanel.ActiveTab())
	}
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "pkg/demo.go" && !tb.loading
	}, "pkg/demo.go opened from sent message attachment")

	// 2. Click user message chip for docs/notes.txt -> switches active tab to docs/notes.txt.
	studioClickHit(t, driver, "打开对话文件 docs/notes.txt")
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "docs/notes.txt" && !tb.loading
	}, "docs/notes.txt opened from user bubble ref chip")

	// 3. Click pending composer attachment -> previews pkg/demo.go WITHOUT removing pending attachments.
	studioClickHit(t, driver, "预览待发送附件 demo.go")
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "pkg/demo.go" && !tb.loading
	}, "pkg/demo.go previewed from pending composer attachment")
	if got := len(ctrl.State().Composer.Attachments); got != 2 {
		t.Fatalf("expected pending composer attachments preserved (len=2), got %d", got)
	}

	// 4. Click user message chip @pkg/demo.go:L4-L6 -> jumps to pkg/demo.go line 4.
	studioClickHit(t, driver, "打开对话文件 pkg/demo.go:4")
	_ = driver.Pump()
	if tb := viewer.activeTab(); tb == nil || tb.relPath != "pkg/demo.go" {
		t.Fatalf("expected active tab pkg/demo.go, got %+v", tb)
	}
	if line, _ := viewer.activeTab().code.cursorLineCol(); line != 4 {
		t.Fatalf("expected pkg/demo.go revealed at line 4, got line %d", line)
	}
}

func TestChatFileLinksMarkdownPreviewRelative(t *testing.T) {
	repo := t.TempDir()
	writeWorkspaceTestFiles(t, repo, map[string]string{
		"docs/index.md": "# 索引\n\n请查看 [详情](./guide.md#L3) 或 [外链](https://example.com)。\n",
		"docs/guide.md": "# 指南\n\n第三行目标内容\n第四行内容\n",
	})

	ctrl, driver, _ := setupChatFileLinksThread(t, repo, true)
	ctrl.openWorkspaceFileInInspector("docs/index.md", 0, false)

	viewer := ctrl.rightPanel.viewer
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "docs/index.md" && !tb.loading && tb.markdownPreview
	}, "docs/index.md loaded in markdown preview mode")

	waitStudio(t, driver, func() bool {
		_, ok := studioFindLinkHit(driver, "详情")
		return ok
	}, "relative markdown preview link '详情' rendered")

	studioClickLinkHit(t, driver, "详情")
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "docs/guide.md" && !tb.loading
	}, "docs/guide.md opened from relative markdown preview link")
	_ = driver.Pump()

	guideTab := viewer.activeTab()
	if guideTab.markdownPreview {
		t.Fatal("expected docs/guide.md switched to Source view when opened with #L3")
	}
	if line, _ := guideTab.code.cursorLineCol(); line != 3 {
		t.Fatalf("expected docs/guide.md revealed at line 3, got line %d", line)
	}
}

func TestChatFileLinksPermissionCard(t *testing.T) {
	repo := t.TempDir()
	writeWorkspaceTestFiles(t, repo, map[string]string{
		"pkg/demo.go": strings.Join([]string{
			"package pkg",
			"",
			"// line 3",
			"// line 4",
			"func NeedsApproval() {}",
			"// line 6",
		}, "\n") + "\n",
	})

	ctrl, driver, th := setupChatFileLinksThread(t, repo, false)

	ctrl.PostUI(func() {
		ctrl.State().MessagesByThread[th.ID] = []*ChatMessage{
			{
				TurnID: "turn_perm_links",
				Role:   "assistant",
				Permissions: []PermissionCardItem{
					{
						RequestID:     "req_file_1",
						ToolName:      "Edit",
						CommandOrPath: "pkg/demo.go:5",
					},
					{
						RequestID:     "req_shell_1",
						ToolName:      "Bash",
						CommandOrPath: "go test ./...",
					},
				},
			},
		}
	})

	waitStudio(t, driver, func() bool {
		return studioHasHit(driver, "查看审批文件 req_file_1")
	}, "permission card view-file button rendered")

	if studioHasHit(driver, "查看审批文件 req_shell_1") {
		t.Fatal("expected shell command permission card NOT to show view-file button")
	}

	studioClickHit(t, driver, "查看审批文件 req_file_1")
	if !ctrl.State().Panels.DiffOpen || ctrl.rightPanel.ActiveTab() != RightTabFiles {
		t.Fatalf("expected right panel open on Files tab, open=%v tab=%q", ctrl.State().Panels.DiffOpen, ctrl.rightPanel.ActiveTab())
	}
	viewer := ctrl.rightPanel.viewer
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "pkg/demo.go" && !tb.loading
	}, "pkg/demo.go opened from permission approval card")
	_ = driver.Pump()
	if line, _ := viewer.activeTab().code.cursorLineCol(); line != 5 {
		t.Fatalf("expected pkg/demo.go revealed at line 5, got line %d", line)
	}
	if perm := ctrl.State().MessagesByThread[th.ID][0].Permissions[0]; perm.Resolved {
		t.Fatal("expected viewing permission file NOT to resolve the approval request")
	}
}
