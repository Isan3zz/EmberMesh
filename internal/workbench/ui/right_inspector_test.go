package ui

import (
	"bytes"
	stdimage "image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"

	"embermesh/internal/workbench/store"
	"embermesh/internal/workbench/worktree"
)

func initTempGitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	repo := cleanGitTempDir(t)
	runGitInRepo(t, repo, "init")
	runGitInRepo(t, repo, "config", "user.email", "test@embermesh.local")
	runGitInRepo(t, repo, "config", "user.name", "EmberMesh Test")
	return repo
}

func runGitInRepo(t *testing.T, repo string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func studioClickID(t *testing.T, driver *vapp.Driver, id gfx.ID, desc string) {
	t.Helper()
	_ = driver.Pump()
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID == id {
			b := hit.Bounds
			if err := driver.Click(b.X+b.Width/2, b.Y+b.Height/2); err != nil {
				t.Fatalf("click %s failed: %v", desc, err)
			}
			_ = driver.Pump()
			return
		}
	}
	t.Fatalf("no hit with ID %v (%s)", id, desc)
}

func makeTestPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := stdimage.NewRGBA(stdimage.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode failed: %v", err)
	}
	return buf.Bytes()
}

func TestRightInspectorTabSwitchAndPersistence(t *testing.T) {
	storeDir := t.TempDir()
	st, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}

	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})
	if ctrl.rightPanel == nil {
		t.Fatal("expected rightPanel initialized when RenderDiffPane hook is nil")
	}
	if !ctrl.State().Panels.DiffOpen {
		t.Fatal("expected right panel open by default")
	}
	if got := ctrl.rightPanel.ActiveTab(); got != RightTabChanges {
		t.Fatalf("expected default right tab %q, got %q", RightTabChanges, got)
	}

	studioClickHit(t, driver, "右侧面板标签 文件")
	if got := ctrl.rightPanel.ActiveTab(); got != RightTabFiles {
		t.Fatalf("expected active tab %q after click, got %q", RightTabFiles, got)
	}
	if got := st.Preferences().RightPanelTab; got != string(RightTabFiles) {
		t.Fatalf("expected persisted RightPanelTab=%q, got %q", RightTabFiles, got)
	}

	// Reload store from disk into a fresh StudioController and verify tab restoration.
	st2, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	ctrl2, driver2 := openHeadlessStudio(t, newFakeBridge(), st2, StudioHooks{})
	if got := ctrl2.rightPanel.ActiveTab(); got != RightTabFiles {
		t.Fatalf("expected restored right tab %q, got %q", RightTabFiles, got)
	}

	studioClickHit(t, driver2, "右侧面板标签 变更")
	if got := ctrl2.rightPanel.ActiveTab(); got != RightTabChanges {
		t.Fatalf("expected active tab %q after switching back, got %q", RightTabChanges, got)
	}
	if got := st2.Preferences().RightPanelTab; got != string(RightTabChanges) {
		t.Fatalf("expected persisted RightPanelTab=%q, got %q", RightTabChanges, got)
	}
}

func TestRightInspectorDraftProjectBrowseAndFilter(t *testing.T) {
	storeDir := t.TempDir()
	st, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}

	projDir := t.TempDir()
	for rel, content := range map[string]string{
		"README.md":               "# Draft Workspace\n",
		"main.go":                 "package main\n",
		"pkg/alpha/worker.go":     "package alpha\n",
		"pkg/alpha/helper.go":     "package alpha\n",
		"pkg/beta/service.go":     "package beta\n",
		"node_modules/ignored.js": "console.log('ignored')\n",
	} {
		full := filepath.Join(projDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := st.UpsertProject(store.Project{
		Name:      "draft-proj",
		Path:      projDir,
		IsGitRepo: false,
	}); err != nil {
		t.Fatal(err)
	}

	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})
	if ctrl.State().ActiveThreadID != "" {
		t.Fatalf("expected Draft mode (empty ActiveThreadID), got %q", ctrl.State().ActiveThreadID)
	}
	if ctrl.rightPanel.ctx.WorkDir != projDir || !ctrl.rightPanel.ctx.IsDraft {
		t.Fatalf("expected rightPanel synced to draft project %q, got %+v", projDir, ctrl.rightPanel.ctx)
	}

	// Ensure OnDiffRefresh("", "", "") in Draft mode preserves the selected Draft project.
	ctrl.OnDiffRefresh("", "", "")
	_ = driver.Pump()
	if ctrl.rightPanel.ctx.WorkDir != projDir {
		t.Fatalf("expected Draft workDir preserved after empty OnDiffRefresh, got %q", ctrl.rightPanel.ctx.WorkDir)
	}

	studioClickHit(t, driver, "右侧面板标签 文件")
	exp := ctrl.rightPanel.explorer
	waitStudio(t, driver, func() bool {
		return len(exp.rows) >= 3
	}, "draft project root directory rows loaded")

	pkgIdx := -1
	for i, row := range exp.rows {
		if row.entry.RelPath == "node_modules" {
			t.Fatal("expected node_modules excluded from file explorer tree")
		}
		if row.entry.RelPath == "pkg" && row.entry.IsDir {
			pkgIdx = i
		}
	}
	if pkgIdx < 0 {
		t.Fatalf("expected 'pkg' directory row in explorer, got %+v", exp.rows)
	}

	// Click the disclosure arrow of "pkg" to lazily load and expand subdirectories.
	studioClickID(t, driver, exp.tree.DisclosureID(pkgIdx), "pkg disclosure")
	waitStudio(t, driver, func() bool {
		hasAlpha, hasBeta := false, false
		for _, r := range exp.rows {
			if r.entry.RelPath == "pkg/alpha" {
				hasAlpha = true
			}
			if r.entry.RelPath == "pkg/beta" {
				hasBeta = true
			}
		}
		return hasAlpha && hasBeta
	}, "pkg subdirectory children loaded and expanded")

	// Quick filter narrows flat matches cleanly and updates mutex-protected hasActiveFilter.
	studioClickHit(t, driver, "筛选工作区文件")
	if err := driver.Type("worker"); err != nil {
		t.Fatalf("driver.Type filter failed: %v", err)
	}
	waitStudio(t, driver, func() bool {
		exp.mu.Lock()
		loaded := exp.allFilesLoaded
		active := exp.hasActiveFilter
		exp.mu.Unlock()
		return loaded && active && studioHasText(driver, "worker.go")
	}, "quick filter indexed workspace and matched worker.go")

	if studioHasText(driver, "service.go") {
		t.Fatal("expected unmatched file service.go hidden while filter='worker'")
	}

	studioClickHit(t, driver, "清除文件筛选")
	_ = driver.Pump()
	exp.mu.Lock()
	stillActive := exp.hasActiveFilter
	exp.mu.Unlock()
	if stillActive || exp.filterText != "" {
		t.Fatalf("expected filter cleared, got text=%q hasActiveFilter=%v", exp.filterText, stillActive)
	}
}

func TestRightInspectorFileViewerReadOnlyEditSaveCRLFAndDiffSync(t *testing.T) {
	repo := initTempGitRepo(t)
	target := filepath.Join(repo, "greet.go")
	origCRLF := "package greet\r\n\r\nfunc Greet() string {\r\n\treturn \"hello\"\r\n}\r\n"
	if err := os.WriteFile(target, []byte(origCRLF), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repo, "add", ".")
	runGitInRepo(t, repo, "commit", "-m", "initial")

	storeDir := t.TempDir()
	st, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.UpsertProject(store.Project{
		Name:          "greet-repo",
		Path:          repo,
		IsGitRepo:     true,
		DefaultBranch: "main",
		HasCommits:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.UpsertThread(store.ThreadMeta{
		ProjectID:     proj.ID,
		AgentKind:     "claude",
		Title:         "Edit CRLF test",
		BaseBranch:    "main",
		WorkDir:       repo,
		WorkspaceMode: store.WorkspaceModeDirect,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.UpdatePreferences(func(p *store.StudioPreferences) {
		p.ActiveThreadID = th.ID
		p.DiffOpen = true
		p.RightPanelTab = string(RightTabFiles)
	})

	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})
	ctrl.openWorkspaceFileInInspector("greet.go", 0, false)

	viewer := ctrl.rightPanel.viewer
	waitStudio(t, driver, func() bool {
		tab := viewer.activeTab()
		return tab != nil && tab.relPath == "greet.go" && !tab.loading
	}, "greet.go loaded in file viewer")

	tab := viewer.activeTab()
	if tab.code.editMode {
		t.Fatal("expected file to open in read-only mode by default")
	}
	if tab.code.editor.Text != nil {
		t.Fatal("expected editor.Text == nil in read-only mode (IME hygiene)")
	}
	if !tab.code.editor.Snapshot.ReadOnly {
		t.Fatal("expected editor.Snapshot.ReadOnly == true in read-only mode")
	}
	if !tab.originalCRLF {
		t.Fatal("expected originalCRLF detected as true")
	}

	// Switch to Edit mode and modify buffer.
	studioClickHit(t, driver, "代码模式 编辑")
	_ = driver.Pump()
	if !tab.code.editMode || tab.code.editor.Text == nil || tab.code.editor.Snapshot.ReadOnly {
		t.Fatalf("expected edit mode active with IME provider wired, editMode=%v textNil=%v readOnly=%v",
			tab.code.editMode, tab.code.editor.Text == nil, tab.code.editor.Snapshot.ReadOnly)
	}

	edited := strings.Replace(tab.code.text(), "\"hello\"", "\"world\"", 1)
	tab.code.doc.ReplaceRange(text.Range{Start: 0, End: tab.code.doc.RuneCount()}, edited)
	_ = driver.Paint()

	if !viewer.HasDirtyTabs() {
		t.Fatal("expected HasDirtyTabs() true after editing")
	}
	if !studioHasText(driver, "● greet.go") {
		t.Fatal("expected dirty tab title prefix '● greet.go'")
	}

	// Save via Ctrl+S key event (Windows Win32 style Key('s') + ModifierControl).
	if err := driver.Key(gfx.Key('s'), gfx.ModifierControl); err != nil {
		t.Fatalf("Ctrl+S key failed: %v", err)
	}
	waitStudio(t, driver, func() bool {
		return !viewer.HasDirtyTabs() && ctrl.diffPanel.HasChangedFile("greet.go")
	}, "Ctrl+S saved file and refreshed Changes diff")

	rawSaved, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(rawSaved, []byte("\"world\"")) {
		t.Fatalf("expected saved file to contain updated content, got %q", string(rawSaved))
	}
	if !bytes.Contains(rawSaved, []byte("\r\n")) || bytes.Contains(bytes.ReplaceAll(rawSaved, []byte("\r\n"), nil), []byte("\n")) {
		t.Fatalf("expected CRLF line endings preserved on disk, got %q", string(rawSaved))
	}

	// Switch to Changes tab and confirm header shows +1 -1 totals and modified file.
	studioClickHit(t, driver, "右侧面板标签 变更")
	if !studioHasText(driver, "greet.go") || !studioHasText(driver, "+1") || !studioHasText(driver, "-1") {
		t.Fatal("expected Changes tab to display greet.go and +1 -1 diff summary")
	}

	// Return to Files tab and test dirty tab close confirmation (Cancel, Discard & Close, Save & Close).
	studioClickHit(t, driver, "右侧面板标签 文件")
	dirty1 := strings.Replace(tab.code.text(), "\"world\"", "\"dirty1\"", 1)
	tab.code.doc.ReplaceRange(text.Range{Start: 0, End: tab.code.doc.RuneCount()}, dirty1)
	_ = driver.Paint()

	studioClickHit(t, driver, "关闭标签")
	if !studioHasText(driver, "有未保存修改") || !viewer.HasOpenTabs() {
		t.Fatal("expected dirty close confirmation banner without closing tab")
	}
	studioClickHit(t, driver, "取消")
	if studioHasText(driver, "有未保存修改") || !viewer.HasDirtyTabs() {
		t.Fatal("expected Cancel to dismiss confirm banner and retain dirty tab")
	}

	studioClickHit(t, driver, "关闭标签")
	studioClickHit(t, driver, "放弃并关闭")
	if viewer.HasOpenTabs() {
		t.Fatal("expected Discard & Close to close tab")
	}
	afterDiscard, _ := os.ReadFile(target)
	if !bytes.Contains(afterDiscard, []byte("\"world\"")) || bytes.Contains(afterDiscard, []byte("\"dirty1\"")) {
		t.Fatalf("expected disk unchanged after Discard & Close, got %q", string(afterDiscard))
	}

	// Re-open in Edit mode, edit, and verify Save & Close writes to disk with CRLF and closes tab.
	ctrl.rightPanel.OpenFile("greet.go", 0, true, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && !tb.loading && tb.code.editMode
	}, "greet.go reopened in edit mode")
	tab = viewer.activeTab()
	savedClose := strings.Replace(tab.code.text(), "\"world\"", "\"saved_close\"", 1)
	tab.code.doc.ReplaceRange(text.Range{Start: 0, End: tab.code.doc.RuneCount()}, savedClose)
	_ = driver.Paint()
	studioClickHit(t, driver, "关闭标签")
	studioClickHit(t, driver, "保存并关闭")
	waitStudio(t, driver, func() bool {
		return !viewer.HasOpenTabs()
	}, "Save & Close wrote file and closed tab")
	afterSaveClose, _ := os.ReadFile(target)
	if !bytes.Contains(afterSaveClose, []byte("\"saved_close\"")) || !bytes.Contains(afterSaveClose, []byte("\r\n")) {
		t.Fatalf("expected Save & Close to write CRLF content, got %q", string(afterSaveClose))
	}

	// External disk modification: clean tab reloads automatically; dirty tab flags conflict without overwriting.
	ctrl.rightPanel.OpenFile("greet.go", 0, false, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && !tb.loading
	}, "greet.go reopened clean")
	tab = viewer.activeTab()

	extClean := "package greet\r\n\r\nfunc Greet() string {\r\n\treturn \"external_clean\"\r\n}\r\n"
	if err := os.WriteFile(target, []byte(extClean), 0o600); err != nil {
		t.Fatal(err)
	}
	t1 := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(target, t1, t1)

	// Invoke OnDiffRefresh from a background goroutine (just like DirWatcher) to verify thread-safety.
	go ctrl.OnDiffRefresh(th.ID, repo, "main")
	waitStudio(t, driver, func() bool {
		return strings.Contains(tab.code.text(), "\"external_clean\"") && !tab.externallyModified
	}, "clean tab auto-reloaded after external disk change")

	// Make tab dirty, modify disk again, and verify conflict banner appears while preserving local edits.
	studioClickHit(t, driver, "代码模式 编辑")
	localEdit := strings.Replace(tab.code.text(), "\"external_clean\"", "\"unsaved_local\"", 1)
	tab.code.doc.ReplaceRange(text.Range{Start: 0, End: tab.code.doc.RuneCount()}, localEdit)
	_ = driver.Paint()

	extConflict := "package greet\r\n\r\nfunc Greet() string {\r\n\treturn \"external_conflict\"\r\n}\r\n"
	if err := os.WriteFile(target, []byte(extConflict), 0o600); err != nil {
		t.Fatal(err)
	}
	t2 := t1.Add(2 * time.Second)
	_ = os.Chtimes(target, t2, t2)

	go ctrl.OnDiffRefresh(th.ID, repo, "main")
	waitStudio(t, driver, func() bool {
		return tab.externallyModified && studioHasText(driver, "文件已在磁盘上被修改")
	}, "dirty tab flagged external disk modification")
	if !strings.Contains(tab.code.text(), "\"unsaved_local\"") {
		t.Fatalf("expected unsaved local edits preserved on conflict, got %q", tab.code.text())
	}
}

func TestRightInspectorMarkdownPreviewImageAndFindBar(t *testing.T) {
	storeDir := t.TempDir()
	st, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}

	projDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projDir, "doc.md"), []byte("# Heading\n\nalpha beta alpha\n\nthird alpha\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pngBytes := makeTestPNG(t, 4, 3, color.RGBA{R: 200, G: 100, B: 50, A: 255})
	if err := os.WriteFile(filepath.Join(projDir, "pixel.png"), pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "blob.bin"), []byte{0x00, 0x01, 0xFF, 0x00, 0x42}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertProject(store.Project{Name: "media-proj", Path: projDir}); err != nil {
		t.Fatal(err)
	}

	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})
	viewer := ctrl.rightPanel.viewer

	// 1. Markdown file defaults to Preview, toggles to Source, and supports Ctrl+F FindBar + Escape.
	ctrl.openWorkspaceFileInInspector("doc.md", 0, false)
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "doc.md" && !tb.loading
	}, "doc.md loaded")

	mdTab := viewer.activeTab()
	if mdTab.kind != worktree.FileKindMarkdown || !mdTab.markdownPreview {
		t.Fatalf("expected markdown preview by default, kind=%q preview=%v", mdTab.kind, mdTab.markdownPreview)
	}

	studioClickHit(t, driver, "Markdown 源码")
	if mdTab.markdownPreview {
		t.Fatal("expected Markdown switched to Source view")
	}

	if err := driver.Key(gfx.Key('f'), gfx.ModifierControl); err != nil {
		t.Fatalf("Ctrl+F failed: %v", err)
	}
	_ = driver.Paint()
	if !mdTab.code.findOpen {
		t.Fatal("expected FindBar open after Ctrl+F")
	}

	if err := driver.Type("alpha"); err != nil {
		t.Fatalf("driver.Type in FindBar failed: %v", err)
	}
	_ = driver.Paint()
	if got := len(mdTab.code.findSession.Matches()); got != 3 {
		t.Fatalf("expected 3 matches for 'alpha', got %d (query=%q)", got, mdTab.code.findSession.Query.String())
	}
	if status, _, _ := mdTab.code.findStatus(); status != "1/3" {
		t.Fatalf("expected initial match status 1/3, got %q", status)
	}

	studioClickHit(t, driver, "下一个匹配")
	if status, _, _ := mdTab.code.findStatus(); status != "2/3" {
		t.Fatalf("expected match status 2/3 after Next, got %q", status)
	}
	studioClickHit(t, driver, "上一个匹配")
	if status, _, _ := mdTab.code.findStatus(); status != "1/3" {
		t.Fatalf("expected match status 1/3 after Previous, got %q", status)
	}

	if err := driver.Key(gfx.KeyEscape, 0); err != nil {
		t.Fatalf("Escape failed: %v", err)
	}
	_ = driver.Pump()
	if mdTab.code.findOpen {
		t.Fatal("expected FindBar closed on Escape")
	}

	// 2. Image preview decodes premultiplied BGRA gfx.Bitmap and opens/closes imagepreview cleanly.
	ctrl.openWorkspaceFileInInspector("pixel.png", 0, false)
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "pixel.png" && !tb.loading
	}, "pixel.png loaded")

	imgTab := viewer.activeTab()
	if imgTab.kind != worktree.FileKindImage {
		t.Fatalf("expected FileKindImage, got %q", imgTab.kind)
	}
	if imgTab.bitmap.Width != 4 || imgTab.bitmap.Height != 3 || imgTab.bitmap.ID == 0 || len(imgTab.bitmap.Pix) != 4*3*4 {
		t.Fatalf("unexpected decoded bitmap: %dx%d id=%d len=%d", imgTab.bitmap.Width, imgTab.bitmap.Height, imgTab.bitmap.ID, len(imgTab.bitmap.Pix))
	}
	// Verify BGRA channel order from R=200, G=100, B=50, A=255.
	if imgTab.bitmap.Pix[0] != 50 || imgTab.bitmap.Pix[1] != 100 || imgTab.bitmap.Pix[2] != 200 || imgTab.bitmap.Pix[3] != 255 {
		t.Fatalf("expected premultiplied BGRA [50 100 200 255], got %v", imgTab.bitmap.Pix[:4])
	}

	studioClickHit(t, driver, "放大预览")
	if !viewer.imgPreview.IsOpen() {
		t.Fatal("expected imagepreview lightbox open after clicking zoom")
	}
	_ = driver.Pump()

	// 3. Opening a binary file auto-closes the lightbox and renders fallback without panic.
	ctrl.openWorkspaceFileInInspector("blob.bin", 0, false)
	if viewer.imgPreview.IsOpen() {
		t.Fatal("expected imagepreview lightbox closed when switching tabs")
	}
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "blob.bin" && !tb.loading
	}, "blob.bin loaded")
	if viewer.activeTab().kind != worktree.FileKindBinary {
		t.Fatalf("expected FileKindBinary, got %q", viewer.activeTab().kind)
	}
	if !studioHasText(driver, "二进制文件不支持内置预览") {
		t.Fatal("expected binary fallback message rendered")
	}
}

func TestRightInspectorChatToolCardAndExplorerComposerLinkage(t *testing.T) {
	repo := initTempGitRepo(t)
	var lines []string
	for i := 1; i <= 15; i++ {
		lines = append(lines, "// line "+strings.Repeat("x", i))
	}
	mainContent := "package app\n" + strings.Join(lines, "\n") + "\n"
	if err := os.MkdirAll(filepath.Join(repo, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(repo, "app", "main.go")
	editedPath := filepath.Join(repo, "app", "edited.go")
	notesPath := filepath.Join(repo, "notes.txt")
	if err := os.WriteFile(mainPath, []byte(mainContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(editedPath, []byte("package app\n\nconst Version = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(notesPath, []byte("attachment notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repo, "add", ".")
	runGitInRepo(t, repo, "commit", "-m", "initial")

	// Modify app/edited.go on disk so it appears in Changes diff.
	if err := os.WriteFile(editedPath, []byte("package app\n\nconst Version = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	storeDir := t.TempDir()
	st, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.UpsertProject(store.Project{
		Name:          "linkage-repo",
		Path:          repo,
		IsGitRepo:     true,
		DefaultBranch: "main",
		HasCommits:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.UpsertThread(store.ThreadMeta{
		ProjectID:     proj.ID,
		AgentKind:     "claude",
		Title:         "Tool linkage thread",
		BaseBranch:    "main",
		WorkDir:       repo,
		WorkspaceMode: store.WorkspaceModeDirect,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.UpdatePreferences(func(p *store.StudioPreferences) {
		p.ActiveThreadID = th.ID
		p.DiffOpen = false
	})

	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})
	if ctrl.State().Panels.DiffOpen {
		t.Fatal("expected right panel initially closed")
	}

	// Seed an assistant message with Read (with line 10) and Edit tool cards.
	ctrl.PostUI(func() {
		ctrl.State().MessagesByThread[th.ID] = []*ChatMessage{
			{
				TurnID: "turn_tools_1",
				Role:   "assistant",
				Tools: []ToolCardItem{
					{
						Key:          "call_read",
						ToolKind:     "read",
						ToolName:     "Read",
						InputSummary: "app/main.go:10",
						RawInput:     `{"file_path":"app/main.go","line":10}`,
						Done:         true,
					},
					{
						Key:          "call_edit",
						ToolKind:     "edit",
						ToolName:     "Edit",
						InputSummary: "app/edited.go",
						RawInput:     `{"file_path":"app/edited.go"}`,
						Done:         true,
					},
				},
			},
		}
	})

	waitStudio(t, driver, func() bool {
		return ctrl.diffPanel.HasChangedFile("app/edited.go")
	}, "initial git diff loaded app/edited.go")

	// Verify tool path resolution cached on ToolCardItem (zero per-frame os.Stat after first check).
	readTool := &ctrl.State().MessagesByThread[th.ID][0].Tools[0]
	if !readTool.resolvedChecked || readTool.resolvedRelPath != "app/main.go" || readTool.resolvedLine != 10 {
		t.Fatalf("expected cached tool resolution app/main.go:10, got checked=%v rel=%q line=%d",
			readTool.resolvedChecked, readTool.resolvedRelPath, readTool.resolvedLine)
	}

	// Click the Read tool row's trailing open-file icon button -> auto-opens right panel, switches to Files, jumps to line 10.
	studioClickHit(t, driver, "在右侧打开 app/main.go")
	if !ctrl.State().Panels.DiffOpen {
		t.Fatal("expected clicking tool card open-file button to auto-open right panel")
	}
	if ctrl.rightPanel.ActiveTab() != RightTabFiles {
		t.Fatalf("expected right panel switched to Files tab, got %q", ctrl.rightPanel.ActiveTab())
	}

	viewer := ctrl.rightPanel.viewer
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "app/main.go" && !tb.loading
	}, "app/main.go opened from tool card")
	_ = driver.Pump()
	if line, _ := viewer.activeTab().code.cursorLineCol(); line != 10 {
		t.Fatalf("expected caret revealed at line 10, got line %d", line)
	}

	// Expand Edit tool drawer -> click "查看变更" -> switches to Changes tab for app/edited.go.
	studioClickHit(t, driver, "工具调用 call_edit")
	studioClickHit(t, driver, "查看变更")
	if ctrl.rightPanel.ActiveTab() != RightTabChanges {
		t.Fatalf("expected '查看变更' to switch right panel to Changes tab, got %q", ctrl.rightPanel.ActiveTab())
	}

	// Click "在文件面板打开" from Changes tab -> opens app/edited.go in Files tab.
	studioClickHit(t, driver, "在文件面板打开 app/edited.go")
	if ctrl.rightPanel.ActiveTab() != RightTabFiles {
		t.Fatalf("expected '在文件面板打开' to switch to Files tab, got %q", ctrl.rightPanel.ActiveTab())
	}
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "app/edited.go" && !tb.loading
	}, "app/edited.go opened from Changes tab")

	// Verify Composer linkage: OnAttachFile adds attachment & OnInsertPath inserts @relPath cleanly.
	ctrl.rightPanel.callbacks.OnAttachFile("notes.txt")
	waitStudio(t, driver, func() bool {
		return len(ctrl.State().Composer.Attachments) == 1
	}, "OnAttachFile appended attachment to Composer")
	if got := ctrl.State().Composer.Attachments[0].Name; got != "notes.txt" {
		t.Fatalf("expected attached file 'notes.txt', got %q", got)
	}

	ctrl.rightPanel.callbacks.OnInsertPath("app/main.go")
	if got := ctrl.State().Composer.Text; got != "@app/main.go" {
		t.Fatalf("expected Composer.Text=%q, got %q", "@app/main.go", got)
	}
	if !ctrl.State().ToastOK || !strings.Contains(ctrl.State().ToastText, "@app/main.go") {
		t.Fatalf("expected OK toast for inserted path, got ok=%v text=%q", ctrl.State().ToastOK, ctrl.State().ToastText)
	}

	ctrl.rightPanel.callbacks.OnInsertPath("notes.txt")
	if got := ctrl.State().Composer.Text; got != "@app/main.go @notes.txt" {
		t.Fatalf("expected space-separated Composer.Text=%q, got %q", "@app/main.go @notes.txt", got)
	}
}

func TestRightInspectorNativeTypingCaretRevealAndCleanSaveGuard(t *testing.T) {
	storeDir := t.TempDir()
	st, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}

	projDir := t.TempDir()
	target := filepath.Join(projDir, "long.go")
	var b strings.Builder
	b.WriteString("package demo\n")
	for i := 1; i <= 80; i++ {
		b.WriteString("// line_padding_content\n")
	}
	if err := os.WriteFile(target, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-30 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(target, past, past); err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := st.UpsertProject(store.Project{Name: "typing-proj", Path: projDir}); err != nil {
		t.Fatal(err)
	}

	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})
	ctrl.openWorkspaceFileInInspector("long.go", 0, false)

	viewer := ctrl.rightPanel.viewer
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "long.go" && !tb.loading
	}, "long.go loaded")

	tab := viewer.activeTab()
	studioClickHit(t, driver, "代码模式 编辑")
	studioClickHit(t, driver, "代码编辑 long.go")
	_ = driver.Paint()

	// Clean Ctrl+S when !isDirty() must be handled without writing unchanged bytes or emitting toast.
	ctrl.State().ToastText = ""
	if err := driver.Key(gfx.Key('s'), gfx.ModifierControl); err != nil {
		t.Fatalf("clean Ctrl+S failed: %v", err)
	}
	for i := 0; i < 6; i++ {
		_ = driver.Pump()
		time.Sleep(15 * time.Millisecond)
	}
	afterCleanInfo, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if afterCleanInfo.ModTime().UnixNano() != beforeInfo.ModTime().UnixNano() {
		t.Fatalf("expected clean Ctrl+S to skip disk write: before=%d after=%d",
			beforeInfo.ModTime().UnixNano(), afterCleanInfo.ModTime().UnixNano())
	}
	if strings.Contains(ctrl.State().ToastText, "已保存") {
		t.Fatalf("expected no fake save toast on clean Ctrl+S, got %q", ctrl.State().ToastText)
	}

	// Move caret to the off-screen bottom of the file, keep scroll at top, then type via native TextInput.
	tab.code.doc.SetSelection(text.Range{Start: tab.code.doc.RuneCount(), End: tab.code.doc.RuneCount()})
	tab.code.editor.Code.SetScrollY(0)
	tab.code.lastCaretByte = tab.code.doc.ByteOffset(tab.code.doc.Caret())
	tab.code.lastValueLen = len(tab.code.text())
	_ = driver.Paint()

	if err := driver.Type("// native-typed-line\n"); err != nil {
		t.Fatalf("driver.Type in codeeditor failed: %v", err)
	}
	_ = driver.Paint()

	if !strings.Contains(tab.code.text(), "// native-typed-line") {
		t.Fatalf("expected native TextInput edit applied to code editor document, got tail %q",
			tab.code.text()[max(0, len(tab.code.text())-60):])
	}
	if !tab.isDirty() {
		t.Fatal("expected tab dirty after native keyboard typing")
	}
	if tab.code.editor.Code.MaxScrollY() <= 0 {
		t.Fatalf("expected multi-line file to overflow viewport (MaxScrollY > 0), got %v", tab.code.editor.Code.MaxScrollY())
	}
	if tab.code.editor.Code.ScrollY() <= 0 {
		t.Fatalf("expected caret auto-revealed (ScrollY > 0) after typing at bottom, got ScrollY=%v MaxScrollY=%v",
			tab.code.editor.Code.ScrollY(), tab.code.editor.Code.MaxScrollY())
	}
}

func TestRightInspectorExternalDeletionConflictIgnoreAndGuards(t *testing.T) {
	repo := initTempGitRepo(t)
	target := filepath.Join(repo, "sample.go")
	if err := os.WriteFile(target, []byte("package sample\n\nconst V = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pngBytes := makeTestPNG(t, 2, 2, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	if err := os.WriteFile(filepath.Join(repo, "icon.png"), pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repo, "add", ".")
	runGitInRepo(t, repo, "commit", "-m", "initial")

	storeDir := t.TempDir()
	st, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.UpsertProject(store.Project{
		Name:          "del-conflict-repo",
		Path:          repo,
		IsGitRepo:     true,
		DefaultBranch: "main",
		HasCommits:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.UpsertThread(store.ThreadMeta{
		ProjectID:     proj.ID,
		AgentKind:     "claude",
		Title:         "Delete & conflict test",
		BaseBranch:    "main",
		WorkDir:       repo,
		WorkspaceMode: store.WorkspaceModeDirect,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.UpdatePreferences(func(p *store.StudioPreferences) {
		p.ActiveThreadID = th.ID
		p.DiffOpen = true
		p.RightPanelTab = string(RightTabFiles)
	})

	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})
	viewer := ctrl.rightPanel.viewer
	ctrl.openWorkspaceFileInInspector("sample.go", 0, false)
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "sample.go" && !tb.loading
	}, "sample.go loaded")

	tab := viewer.activeTab()
	// 1. Conflict "忽略" advances diskModTimeNano so unchanged subsequent refresh does not re-trigger,
	//    while a newer disk write DOES re-trigger.
	studioClickHit(t, driver, "代码模式 编辑")
	localEdit := strings.Replace(tab.code.text(), "const V = 1", "const V = 99", 1)
	tab.code.doc.ReplaceRange(text.Range{Start: 0, End: tab.code.doc.RuneCount()}, localEdit)
	_ = driver.Paint()

	t1 := time.Now().Add(2 * time.Second).Truncate(time.Second)
	if err := os.WriteFile(target, []byte("package sample\n\nconst V = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(target, t1, t1)

	go ctrl.OnDiffRefresh(th.ID, repo, "main")
	waitStudio(t, driver, func() bool {
		return tab.externallyModified && studioHasText(driver, "文件已在磁盘上被修改")
	}, "conflict banner appeared on external write")

	studioClickHit(t, driver, "忽略")
	if tab.externallyModified {
		t.Fatal("expected externallyModified cleared after clicking 忽略")
	}

	// Trigger another refresh with unchanged mtime -> must NOT re-trigger banner.
	go ctrl.OnDiffRefresh(th.ID, repo, "main")
	for i := 0; i < 8; i++ {
		_ = driver.Pump()
		time.Sleep(15 * time.Millisecond)
	}
	if tab.externallyModified || studioHasText(driver, "文件已在磁盘上被修改") {
		t.Fatal("expected ignored conflict NOT to re-trigger on subsequent refresh with unchanged mtime")
	}

	// A later disk edit MUST re-trigger conflict banner.
	t2 := t1.Add(3 * time.Second)
	if err := os.WriteFile(target, []byte("package sample\n\nconst V = 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(target, t2, t2)

	go ctrl.OnDiffRefresh(th.ID, repo, "main")
	waitStudio(t, driver, func() bool {
		return tab.externallyModified && studioHasText(driver, "文件已在磁盘上被修改")
	}, "conflict banner re-triggered on newer disk edit")

	studioClickHit(t, driver, "重新加载")
	waitStudio(t, driver, func() bool {
		return !tab.loading && !tab.isDirty() && strings.Contains(tab.code.text(), "const V = 3")
	}, "tab reloaded clean after conflict")

	// 2. External file deletion shows inline strip and "重新保存" recreates file on disk.
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	go ctrl.OnDiffRefresh(th.ID, repo, "main")
	waitStudio(t, driver, func() bool {
		return viewer.isTabExternallyDeleted(tab) && studioHasText(driver, "文件已在磁盘上被删除")
	}, "externallyDeleted strip appeared after os.Remove")

	studioClickHit(t, driver, "重新保存")
	waitStudio(t, driver, func() bool {
		return !viewer.isTabExternallyDeleted(tab)
	}, "重新保存 recreated deleted file and cleared externallyDeleted")

	recreated, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("expected recreated file on disk after 重新保存: %v", err)
	}
	if !strings.Contains(string(recreated), "const V = 3") {
		t.Fatalf("unexpected recreated file content: %q", string(recreated))
	}

	// Delete again and verify the inline strip's "关闭标签" button closes the tab directly.
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	go ctrl.OnDiffRefresh(th.ID, repo, "main")
	waitStudio(t, driver, func() bool {
		return viewer.isTabExternallyDeleted(tab) && studioHasText(driver, "文件已在磁盘上被删除")
	}, "externallyDeleted strip appeared before close")

	var closeStripID gfx.ID
	for _, hit := range driver.Snapshot().Hits {
		if hit.Label == "关闭标签" {
			closeStripID = hit.ID
		}
	}
	if closeStripID.IsZero() {
		t.Fatal("expected inline delete strip 关闭标签 button hit")
	}
	studioClickID(t, driver, closeStripID, "delete strip 关闭标签")
	if viewer.HasOpenTabs() {
		t.Fatal("expected delete strip 关闭标签 to close the deleted tab")
	}

	// 3. Failed tab reload retry when re-opening after file appears on disk.
	ctrl.openWorkspaceFileInInspector("later.go", 0, false)
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "later.go" && !tb.loading && tb.errText != ""
	}, "missing later.go surfaced load error")

	if err := os.WriteFile(filepath.Join(repo, "later.go"), []byte("package sample\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctrl.rightPanel.OpenFile("later.go", 0, true, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "later.go" && !tb.loading && tb.errText == "" && tb.code.editMode
	}, "re-opening failed tab retried load and succeeded")

	// 4. Re-opening an image tab with startEdit=true must NOT enable code edit mode.
	ctrl.openWorkspaceFileInInspector("icon.png", 0, false)
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "icon.png" && !tb.loading
	}, "icon.png loaded")
	ctrl.rightPanel.OpenFile("icon.png", 0, true, ctrl.InvalidateUI)
	_ = driver.Pump()
	imgTab := viewer.activeTab()
	if imgTab.code.editMode || imgTab.code.editor.Text != nil {
		t.Fatalf("expected image tab edit guard to keep editMode=false and Text=nil, got editMode=%v textNil=%v",
			imgTab.code.editMode, imgTab.code.editor.Text == nil)
	}
}

func TestRightInspectorStreamingWriteToolAndDeletedDiffRow(t *testing.T) {
	repo := initTempGitRepo(t)
	if err := os.MkdirAll(filepath.Join(repo, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	keepPath := filepath.Join(repo, "app", "keep.go")
	gonePath := filepath.Join(repo, "app", "gone.go")
	if err := os.WriteFile(keepPath, []byte("package app\n\nconst K = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gonePath, []byte("package app\n\nconst Gone = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repo, "add", ".")
	runGitInRepo(t, repo, "commit", "-m", "initial")

	// Modify keep.go and delete gone.go so Changes has both M and D rows.
	if err := os.WriteFile(keepPath, []byte("package app\n\nconst K = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gonePath); err != nil {
		t.Fatal(err)
	}

	storeDir := t.TempDir()
	st, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.UpsertProject(store.Project{
		Name:          "stream-del-repo",
		Path:          repo,
		IsGitRepo:     true,
		DefaultBranch: "main",
		HasCommits:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.UpsertThread(store.ThreadMeta{
		ProjectID:     proj.ID,
		AgentKind:     "claude",
		Title:         "Streaming write & deleted diff",
		BaseBranch:    "main",
		WorkDir:       repo,
		WorkspaceMode: store.WorkspaceModeDirect,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.UpdatePreferences(func(p *store.StudioPreferences) {
		p.ActiveThreadID = th.ID
		p.DiffOpen = true
		p.RightPanelTab = string(RightTabChanges)
	})

	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})
	ctrl.PostUI(func() {
		ctrl.State().MessagesByThread[th.ID] = []*ChatMessage{
			{
				TurnID: "turn_stream_write",
				Role:   "assistant",
				Tools: []ToolCardItem{
					{
						Key:          "call_write_new",
						ToolKind:     "write",
						ToolName:     "Write",
						InputSummary: "app/created.go",
						RawInput:     `{"file_path":"app/created.go"}`,
						Done:         false,
					},
				},
			},
		}
	})

	waitStudio(t, driver, func() bool {
		return ctrl.diffPanel.HasChangedFile("app/keep.go") && ctrl.diffPanel.HasChangedFile("app/gone.go")
	}, "diff loaded modified keep.go and deleted gone.go")

	// While streaming (!Done) and file does not exist yet: no open button, negative cache recorded with resolvedDone=false.
	writeTool := &ctrl.State().MessagesByThread[th.ID][0].Tools[0]
	if !writeTool.resolvedChecked || writeTool.resolvedDone || writeTool.resolvedRelPath != "" {
		t.Fatalf("expected negative streaming cache, got checked=%v done=%v rel=%q",
			writeTool.resolvedChecked, writeTool.resolvedDone, writeTool.resolvedRelPath)
	}
	if studioHasHit(driver, "在右侧打开 app/created.go") {
		t.Fatal("expected no open-file button before streamed file is created")
	}

	// Create the file on disk and mark tool Done=true -> cache invalidates once and button appears!
	if err := os.WriteFile(filepath.Join(repo, "app", "created.go"), []byte("package app\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctrl.PostUI(func() {
		ctrl.State().MessagesByThread[th.ID][0].Tools[0].Done = true
	})
	waitStudio(t, driver, func() bool {
		return studioHasHit(driver, "在右侧打开 app/created.go")
	}, "open-file button appeared after streaming Write completed")

	// Deleted file in Changes diff (Status == "D") must NOT render "在文件面板打开" button,
	// whereas modified keep.go MUST render it, and compact summary strip is visible.
	if !studioHasText(driver, "2 个文件") {
		t.Fatal("expected compact changed-file summary in Changes sub-toolbar")
	}
	if !studioHasHit(driver, "在文件面板打开 app/keep.go") {
		t.Fatal("expected open-file button for modified app/keep.go")
	}
	if studioHasHit(driver, "在文件面板打开 app/gone.go") {
		t.Fatal("expected NO open-file button for deleted app/gone.go (Status == D)")
	}
}

func TestRightInspectorPruneDeletedExpandedDirsAndBranchEmptyText(t *testing.T) {
	repo := initTempGitRepo(t)
	alphaDir := filepath.Join(repo, "pkg", "alpha")
	if err := os.MkdirAll(alphaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(alphaDir, "worker.go"), []byte("package alpha\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repo, "add", ".")
	runGitInRepo(t, repo, "commit", "-m", "initial")

	storeDir := t.TempDir()
	st, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.UpsertProject(store.Project{
		Name:          "prune-repo",
		Path:          repo,
		IsGitRepo:     true,
		DefaultBranch: "main",
		HasCommits:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.UpsertThread(store.ThreadMeta{
		ProjectID:     proj.ID,
		AgentKind:     "claude",
		Title:         "Prune & branch empty test",
		BaseBranch:    "main",
		WorkDir:       repo,
		WorkspaceMode: store.WorkspaceModeDirect,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.UpdatePreferences(func(p *store.StudioPreferences) {
		p.ActiveThreadID = th.ID
		p.DiffOpen = true
		p.RightPanelTab = string(RightTabChanges)
	})

	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})

	// 1. Clean repo shows working-mode empty message, and toggling to branch mode shows branch-mode message.
	waitStudio(t, driver, func() bool {
		return studioHasText(driver, "工作区干净，暂无未提交变更")
	}, "working mode empty text")

	studioClickHit(t, driver, "切换 Diff 对比基准")
	studioClickHit(t, driver, "相对基线")
	waitStudio(t, driver, func() bool {
		return studioHasText(driver, "相对基线分支暂无代码变更")
	}, "branch mode empty text")

	// 2. Expand pkg -> pkg/alpha, remove pkg/alpha from disk, RefreshAsync must prune stale maps.
	studioClickHit(t, driver, "右侧面板标签 文件")
	exp := ctrl.rightPanel.explorer
	waitStudio(t, driver, func() bool {
		for _, r := range exp.rows {
			if r.entry.RelPath == "pkg" && r.entry.IsDir {
				return true
			}
		}
		return false
	}, "pkg root row loaded")

	exp.toggleDir("pkg", ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		for _, r := range exp.rows {
			if r.entry.RelPath == "pkg/alpha" && r.entry.IsDir {
				return true
			}
		}
		return false
	}, "pkg/alpha loaded under pkg")

	exp.toggleDir("pkg/alpha", ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		for _, r := range exp.rows {
			if r.entry.RelPath == "pkg/alpha/worker.go" {
				return true
			}
		}
		return false
	}, "pkg/alpha/worker.go loaded")

	if err := os.RemoveAll(alphaDir); err != nil {
		t.Fatal(err)
	}
	exp.RefreshAsync(ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		exp.mu.Lock()
		_, hasChildren := exp.children["pkg/alpha"]
		_, hasExpanded := exp.expanded["pkg/alpha"]
		_, hasLoading := exp.loadingDirs["pkg/alpha"]
		exp.mu.Unlock()
		return !hasChildren && !hasExpanded && !hasLoading
	}, "deleted expanded subdir pkg/alpha pruned from explorer state")
}
