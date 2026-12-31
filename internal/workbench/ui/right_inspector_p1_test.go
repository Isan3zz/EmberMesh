package ui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/domain"
	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/store"
	"embermesh/internal/workbench/worktree"
)

func TestReviewCommentFormattingAndSnippetCapping(t *testing.T) {
	if got := FormatReviewCommentAnchor(ReviewCommentTarget{RelPath: "./pkg\\foo.go"}); got != "@pkg/foo.go" {
		t.Fatalf("whole-file anchor = %q, want @pkg/foo.go", got)
	}
	if got := FormatReviewCommentAnchor(ReviewCommentTarget{RelPath: "pkg/foo.go", StartLine: 12, EndLine: 12}); got != "@pkg/foo.go:L12" {
		t.Fatalf("single-line anchor = %q, want @pkg/foo.go:L12", got)
	}
	if got := FormatReviewCommentAnchor(ReviewCommentTarget{RelPath: "pkg/foo.go", StartLine: 12, EndLine: 20}); got != "@pkg/foo.go:L12-L20" {
		t.Fatalf("range anchor = %q, want @pkg/foo.go:L12-L20", got)
	}
	if got := FormatReviewComment(ReviewCommentTarget{RelPath: "a.go", StartLine: 1}, "   \n\t ", true); got != "" {
		t.Fatalf("empty comment should format to empty string, got %q", got)
	}

	target := ReviewCommentTarget{
		RelPath:   "internal/app/run.go",
		StartLine: 10,
		EndLine:   16,
		Snippet:   "\nline1\nline2\nline3\nline4\nline5\n",
	}
	withSnippet := FormatReviewComment(target, "请提取 helper", true)
	if !strings.Contains(withSnippet, "请查看 `@internal/app/run.go:L10-L16` 并按以下意见修改：") {
		t.Fatalf("missing anchor header: %q", withSnippet)
	}
	if !strings.Contains(withSnippet, "```\nline1\nline2\nline3\nline4\n```") || strings.Contains(withSnippet, "line5") {
		t.Fatalf("expected snippet capped to 4 lines, got %q", withSnippet)
	}
	if !strings.HasSuffix(withSnippet, "\n请提取 helper") {
		t.Fatalf("missing trimmed body: %q", withSnippet)
	}

	withoutSnippet := FormatReviewComment(target, "只保留意见", false)
	if strings.Contains(withoutSnippet, "```") {
		t.Fatalf("expected no fenced block when includeSnippet=false, got %q", withoutSnippet)
	}

	// Verify 240-rune cap and safe alternate fence when snippet contains triple backticks.
	longTarget := ReviewCommentTarget{
		RelPath:   "doc.md",
		StartLine: 3,
		Snippet:   "```go\n" + strings.Repeat("x", 300),
	}
	formattedLong := FormatReviewComment(longTarget, "check fence", true)
	if !strings.Contains(formattedLong, "~~~~\n") {
		t.Fatalf("expected ~~~~ fence when snippet contains backticks, got %q", formattedLong)
	}
	if !strings.Contains(formattedLong, "…") {
		t.Fatalf("expected ellipsis truncation for >240 rune snippet, got %q", formattedLong)
	}
}

func TestCodeTabSelectedLineRangeClamping(t *testing.T) {
	var tab codeTabState
	tab.LoadContent("line1\nline2\nline3\nline4\nline5\nline6\n", "sample.go", false, 0)

	// 1. Collapsed cursor on line 2.
	off2 := tab.doc.RuneIndex(lineStartByteOffset(tab.doc.String(), 2))
	tab.doc.SetSelection(text.Range{Start: off2, End: off2})
	s, e, snip := tab.selectedLineRange()
	if s != 2 || e != 2 || snip != "line2" {
		t.Fatalf("collapsed cursor: got (%d, %d, %q), want (2, 2, line2)", s, e, snip)
	}

	// 2. Full-line selection ending at col 0 of line 3 (includes trailing '\n' of line 2) must clamp to line 2.
	off3 := tab.doc.RuneIndex(lineStartByteOffset(tab.doc.String(), 3))
	tab.doc.SetSelection(text.Range{Start: off2, End: off3})
	s, e, snip = tab.selectedLineRange()
	if s != 2 || e != 2 || snip != "line2" {
		t.Fatalf("full-line selection bleed check: got (%d, %d, %q), want (2, 2, line2)", s, e, snip)
	}

	// 3. Multi-line selection across lines 1..6 caps snippet to 4 lines while preserving full line range.
	tab.doc.SetSelection(text.Range{Start: 0, End: tab.doc.RuneCount()})
	s, e, snip = tab.selectedLineRange()
	if s != 1 || e != 6 {
		t.Fatalf("multi-line range: got (%d, %d), want (1, 6)", s, e)
	}
	if snip != "line1\nline2\nline3\nline4" {
		t.Fatalf("expected 4-line snippet cap, got %q", snip)
	}
}

func TestRightInspectorThreeTabSearchJumpAndReviewComment(t *testing.T) {
	projDir := t.TempDir()
	files := map[string]string{
		"internal/alpha.go": "package internal\n\nfunc AlphaNeedle() string {\n\treturn \"AlphaNeedle\"\n}\n",
		"internal/beta.go":  "package internal\n\n// alphaNeedle lowercase\nfunc Beta() {}\n",
		"docs/readme.md":    "# Guide\n\nAlphaNeedle in markdown\n",
	}
	for rel, content := range files {
		full := filepath.Join(projDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var gotFormatted string
	var gotSendNow bool
	var submitCount int

	inspector := NewRightInspectorState(nil, RightTabSearch, RightInspectorCallbacks{
		OnReviewComment: func(formatted string, sendNow bool) {
			gotFormatted = formatted
			gotSendNow = sendNow
			submitCount++
		},
	})
	defer inspector.Close()

	var ctrl *StudioController
	var driver *vapp.Driver
	ctrl, driver = openHeadlessStudio(t, newFakeBridge(), nil, StudioHooks{
		RenderDiffPane: func(pal emui.EmberPalette, _ *store.ThreadMeta) {
			var onUpd func()
			if ctrl != nil {
				onUpd = ctrl.InvalidateUI
			}
			inspector.Render(pal, onUpd)
		},
	})
	ctrl.PostUI(func() {
		ctrl.State().Panels.DiffOpen = true
		ctrl.State().AgentRailInitialized = true
		ctrl.State().EnabledAgentKinds = []string{"claude"}
		ctrl.State().ActiveAgentKind = "claude"
	})
	inspector.SetWorkspace(RightWorkspaceContext{
		WorkDir: projDir,
		IsDraft: true,
	}, ctrl.InvalidateUI)
	_ = driver.Pump()
	_ = driver.Paint()

	// Verify OpenSearch switches to Search tab and requests focus on query input.
	inspector.SetTab(RightTabChanges)
	inspector.OpenSearch(ctrl.InvalidateUI)
	if inspector.ActiveTab() != RightTabSearch {
		t.Fatalf("expected active tab %q, got %q", RightTabSearch, inspector.ActiveTab())
	}
	_ = driver.Paint()
	_ = driver.Pump()

	// Type search query into focused input -> debounced workspace search runs and groups results.
	if err := driver.Type("AlphaNeedle"); err != nil {
		t.Fatalf("driver.Type search query failed: %v", err)
	}
	waitStudio(t, driver, func() bool {
		return studioHasText(driver, "找到 4 处匹配 · 3 个文件")
	}, "debounced full-text search found 4 matches in 3 files")

	// Toggle case-sensitive (Aa) -> lowercase alphaNeedle in beta.go disappears (3 matches in 2 files).
	studioClickHit(t, driver, "搜索区分大小写")
	waitStudio(t, driver, func() bool {
		return studioHasText(driver, "找到 3 处匹配 · 2 个文件")
	}, "case-sensitive search narrowed to 3 matches in 2 files")

	// Enable path filter "*.go" -> markdown excluded (2 matches in 1 file).
	studioClickHit(t, driver, "切换路径过滤")
	studioClickHit(t, driver, "搜索路径过滤")
	if err := driver.Type("*.go"); err != nil {
		t.Fatalf("driver.Type path filter failed: %v", err)
	}
	waitStudio(t, driver, func() bool {
		return studioHasText(driver, "找到 2 处匹配 · 1 个文件")
	}, "path filter *.go narrowed to 2 matches in 1 file")

	// Collapse & re-expand file group.
	studioClickHit(t, driver, "搜索文件分组 internal/alpha.go")
	if studioHasHit(driver, "搜索结果 internal/alpha.go:3") {
		t.Fatal("expected match rows hidden while file group collapsed")
	}
	studioClickHit(t, driver, "搜索文件分组 internal/alpha.go")
	if !studioHasHit(driver, "搜索结果 internal/alpha.go:3") {
		t.Fatal("expected match row visible after expanding file group")
	}

	// Click match row -> switches to Files tab and opens internal/alpha.go at line 3.
	studioClickHit(t, driver, "搜索结果 internal/alpha.go:3")
	if inspector.ActiveTab() != RightTabFiles {
		t.Fatalf("expected clicking search match to switch to Files tab, got %q", inspector.ActiveTab())
	}
	waitStudio(t, driver, func() bool {
		tb := inspector.viewer.activeTab()
		return tb != nil && tb.relPath == "internal/alpha.go" && !tb.loading
	}, "internal/alpha.go loaded from search result")
	_ = driver.Pump()
	if line, _ := inspector.viewer.activeTab().code.cursorLineCol(); line != 3 {
		t.Fatalf("expected cursor at line 3, got %d", line)
	}

	// Open inline review comment composer from FileViewer action bar.
	studioClickHit(t, driver, "批注当前代码")
	if !inspector.viewer.reviewDraft.Open {
		t.Fatal("expected FileViewer reviewDraft open")
	}
	if !studioHasText(driver, "批注 @internal/alpha.go:L3") {
		t.Fatal("expected review composer header with @internal/alpha.go:L3")
	}

	// Escape closes reviewDraft before FindBar.
	res := inspector.HandleKey(gfx.KeyEvent{Key: gfx.KeyEscape}, ctrl.InvalidateUI)
	if !res.Handled || inspector.viewer.reviewDraft.Open {
		t.Fatalf("expected Escape to close reviewDraft, handled=%v open=%v", res.Handled, inspector.viewer.reviewDraft.Open)
	}

	// Re-open, enter opinion, and click "回填输入框" (sendNow=false).
	studioClickHit(t, driver, "批注当前代码")
	studioClickHit(t, driver, "行级批注输入")
	if err := driver.Type("请改成常量"); err != nil {
		t.Fatalf("driver.Type review comment failed: %v", err)
	}
	studioClickHit(t, driver, "回填批注到输入框")
	if submitCount != 1 || gotSendNow || !strings.Contains(gotFormatted, "@internal/alpha.go:L3") || !strings.Contains(gotFormatted, "请改成常量") {
		t.Fatalf("unexpected review comment fill result: count=%d sendNow=%v text=%q", submitCount, gotSendNow, gotFormatted)
	}
	if inspector.viewer.reviewDraft.Open {
		t.Fatal("expected reviewDraft closed after submit")
	}

	// Verify invalid regex surfaces error banner cleanly.
	studioClickHit(t, driver, "右侧面板标签 搜索")
	studioClickHit(t, driver, "搜索正则表达式")
	studioClickHit(t, driver, "清除搜索内容")
	studioClickHit(t, driver, "全局代码搜索")
	if err := driver.Type("[unclosed"); err != nil {
		t.Fatalf("driver.Type invalid regex failed: %v", err)
	}
	waitStudio(t, driver, func() bool {
		return studioHasText(driver, "invalid search regexp")
	}, "invalid regexp surfaced error banner")
}

func TestDiffPanelP1ModesStageUnstageDiscardHunkNavAndGutterComment(t *testing.T) {
	repo := initTempGitRepo(t)
	fileA := filepath.Join(repo, "a.go")
	fileB := filepath.Join(repo, "b.go")
	origA := "package demo\n\nconst A1 = 1\n\n// mid1\n// mid2\n// mid3\n// mid4\n// mid5\n// mid6\n// mid7\n// mid8\n\nconst A2 = 1\n"
	origB := "package demo\n\nconst B1 = 1\n"
	if err := os.WriteFile(fileA, []byte(origA), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte(origB), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repo, "add", ".")
	runGitInRepo(t, repo, "commit", "-m", "initial")

	// Modify both a.go (2 separate hunks) and b.go.
	modA := strings.Replace(origA, "const A1 = 1", "const A1 = 10", 1)
	modA = strings.Replace(modA, "const A2 = 1", "const A2 = 20", 1)
	if err := os.WriteFile(fileA, []byte(modA), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("package demo\n\nconst B1 = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var mutatedCount atomic.Int32
	var reviewText string
	var reviewSendNow bool

	diff := NewDiffPanelState()
	diff.OnWorkspaceMutated = func() {
		mutatedCount.Add(1)
	}
	diff.OnReviewComment = func(formatted string, sendNow bool) {
		reviewText = formatted
		reviewSendNow = sendNow
	}

	th := &store.ThreadMeta{
		ID:            "thr_p1_diff",
		WorkDir:       repo,
		BaseBranch:    "main",
		WorkspaceMode: store.WorkspaceModeDirect,
	}

	var ctrl *StudioController
	var driver *vapp.Driver
	ctrl, driver = openHeadlessStudio(t, newFakeBridge(), nil, StudioHooks{
		RenderDiffPane: func(pal emui.EmberPalette, _ *store.ThreadMeta) {
			var onUpd func()
			if ctrl != nil {
				onUpd = ctrl.InvalidateUI
			}
			diff.Render(pal, th, onUpd)
		},
	})
	ctrl.PostUI(func() {
		ctrl.State().Panels.DiffOpen = true
		ctrl.State().AgentRailInitialized = true
		ctrl.State().EnabledAgentKinds = []string{"claude"}
		ctrl.State().ActiveAgentKind = "claude"
	})
	diff.SetThread(th, ctrl.InvalidateUI)

	waitStudio(t, driver, func() bool {
		return diff.HasChangedFile("a.go") && diff.HasChangedFile("b.go")
	}, "initial working diff loaded a.go and b.go")

	// 1. Hunk navigation bar shows 2 hunks for a.go and wraps cleanly on Next/Prev.
	if !studioHasText(driver, "第 1/2 处") {
		t.Fatal("expected hunk nav bar to display 第 1/2 处")
	}
	studioClickHit(t, driver, "下一处变更")
	if !studioHasText(driver, "第 2/2 处") {
		t.Fatal("expected hunk nav bar to advance to 第 2/2 处")
	}
	studioClickHit(t, driver, "上一处变更")
	if !studioHasText(driver, "第 1/2 处") {
		t.Fatal("expected hunk nav bar to step back to 第 1/2 处")
	}

	// 2. Hunk review comment button opens composer & supports direct send (sendNow=true).
	studioClickHit(t, driver, "批注当前变更块")
	if !diff.reviewDraft.Open {
		t.Fatal("expected diff reviewDraft open from hunk bar")
	}
	studioClickHit(t, driver, "行级批注输入")
	if err := driver.Type("修复 A1 常量"); err != nil {
		t.Fatalf("driver.Type hunk review failed: %v", err)
	}
	studioClickHit(t, driver, "直接发送批注")
	if !reviewSendNow || !strings.Contains(reviewText, "@a.go:L3") || !strings.Contains(reviewText, "修复 A1 常量") {
		t.Fatalf("unexpected direct send review result: sendNow=%v text=%q", reviewSendNow, reviewText)
	}

	// 3. Diff gutter click via Parts().At(diffPartRightGutter) opens inline reviewDraft.
	rightGutterID := diff.diffCtrl.Parts().At(diffPartRightGutter)
	if rightGutterID.IsZero() {
		t.Fatal("expected non-zero right gutter part ID")
	}
	var gutterHitFound bool
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID == rightGutterID {
			gutterHitFound = true
			if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+8); err != nil {
				t.Fatalf("click diff right gutter failed: %v", err)
			}
			_ = driver.Pump()
			break
		}
	}
	if !gutterHitFound {
		t.Fatal("expected right gutter hit registered on diff canvas")
	}
	if !diff.reviewDraft.Open || diff.reviewDraft.Target.RelPath != "a.go" || diff.reviewDraft.Target.StartLine <= 0 {
		t.Fatalf("expected gutter click to open reviewDraft for a.go line, got %+v", diff.reviewDraft)
	}
	studioClickHit(t, driver, "关闭行级批注")

	// 4. Last-turn mode filters strictly to files listed in SetLastTurnFiles.
	diff.SetLastTurnFiles([]string{"b.go"}, ctrl.InvalidateUI)
	studioClickHit(t, driver, "切换 Diff 对比基准")
	studioClickHit(t, driver, "最近一轮")
	waitStudio(t, driver, func() bool {
		return diff.Mode() == worktree.DiffModeLastTurn && diff.ChangedFileCount() == 1 && diff.HasChangedFile("b.go")
	}, "last_turn mode filtered to b.go only")

	// Empty last-turn files shows dedicated empty state.
	diff.SetLastTurnFiles(nil, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		return studioHasText(driver, "最近一轮对话未修改工作区文件")
	}, "last_turn empty message rendered")

	// 5. Switch back to working, Stage a.go -> inspect Staged mode -> Commit Staged!
	studioClickHit(t, driver, "切换 Diff 对比基准")
	studioClickHit(t, driver, "未提交")
	waitStudio(t, driver, func() bool {
		return diff.HasChangedFile("a.go") && diff.HasChangedFile("b.go")
	}, "working mode restored")

	studioClickHit(t, driver, "暂存文件 a.go")
	waitStudio(t, driver, func() bool {
		return mutatedCount.Load() >= 1 && studioHasHit(driver, "取消暂存 a.go")
	}, "a.go staged and row button switched to Unstage")

	// Switch to Staged mode -> shows only a.go and "提交已暂存" button.
	studioClickHit(t, driver, "切换 Diff 对比基准")
	studioClickHit(t, driver, "已暂存")
	waitStudio(t, driver, func() bool {
		return diff.Mode() == worktree.DiffModeStaged && diff.ChangedFileCount() == 1 && diff.HasChangedFile("a.go")
	}, "staged mode shows only a.go")

	studioClickHit(t, driver, "快捷提交说明")
	if err := driver.Type("commit staged a.go"); err != nil {
		t.Fatalf("driver.Type staged commit msg failed: %v", err)
	}
	studioClickHit(t, driver, "提交已暂存")
	waitStudio(t, driver, func() bool {
		return diff.ChangedFileCount() == 0 && studioHasText(driver, "暂无已暂存的变更")
	}, "QuickGitCommitStaged committed a.go and emptied staged diff")

	// 6. Switch back to working -> only b.go remains -> Discard b.go via inline confirmation!
	studioClickHit(t, driver, "切换 Diff 对比基准")
	studioClickHit(t, driver, "未提交")
	waitStudio(t, driver, func() bool {
		return diff.ChangedFileCount() == 1 && diff.HasChangedFile("b.go")
	}, "only unstaged b.go remains in working mode")

	studioClickHit(t, driver, "撤销文件 b.go")
	if !studioHasText(driver, "确认撤销「b.go」的本地改动？") {
		t.Fatal("expected inline discard confirmation strip for b.go")
	}
	prevMutated := mutatedCount.Load()
	studioClickHit(t, driver, "确认撤销")
	waitStudio(t, driver, func() bool {
		return diff.ChangedFileCount() == 0 && mutatedCount.Load() > prevMutated && studioHasText(driver, "工作区干净，暂无未提交变更")
	}, "b.go discarded and workspace clean")

	restoredB, err := os.ReadFile(fileB)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ReplaceAll(string(restoredB), "\r\n", "\n") != origB {
		t.Fatalf("expected b.go restored to HEAD content, got %q", string(restoredB))
	}

	// Ensure SearchPanelState.Close cancels cleanly without panic even after repeated calls.
	sp := NewSearchPanelState(nil)
	sp.SetWorkDir(repo, nil)
	sp.query = "package"
	sp.SearchNow(nil)
	time.Sleep(10 * time.Millisecond)
	sp.Close()
	sp.Close()
}

func TestStudioP1CtrlShiftFSearchJumpAndPersistenceE2E(t *testing.T) {
	projDir := t.TempDir()
	sampleFile := filepath.Join(projDir, "pkg", "needle.go")
	if err := os.MkdirAll(filepath.Dir(sampleFile), 0o755); err != nil {
		t.Fatal(err)
	}
	content := "package pkg\n\n// line 3\nfunc FindMeQuickly() string {\n\treturn \"ok\"\n}\n"
	if err := os.WriteFile(sampleFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	storeDir := t.TempDir()
	st, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertProject(store.Project{
		Name: "search-e2e-proj",
		Path: projDir,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdatePreferences(func(p *store.StudioPreferences) {
		p.DiffOpen = false
		p.RightPanelTab = string(RightTabChanges)
	}); err != nil {
		t.Fatal(err)
	}

	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})
	if ctrl.State().Panels.DiffOpen {
		t.Fatal("expected right panel closed initially")
	}
	if ctrl.rightPanel.ActiveTab() != RightTabChanges {
		t.Fatalf("expected initial right tab %q, got %q", RightTabChanges, ctrl.rightPanel.ActiveTab())
	}

	// Dispatch Ctrl+Shift+F via handleGlobalKey -> opens right panel onto Search tab with focused input.
	res := ctrl.handleGlobalKey(gfx.KeyEvent{
		Key:       gfx.Key('f'),
		Modifiers: gfx.ModifierControl | gfx.ModifierShift,
	})
	if !res.Handled || !res.Repaint {
		t.Fatalf("expected Ctrl+Shift+F handled+repaint, got %+v", res)
	}
	if !ctrl.State().Panels.DiffOpen {
		t.Fatal("expected Ctrl+Shift+F to open right panel")
	}
	if ctrl.rightPanel.ActiveTab() != RightTabSearch {
		t.Fatalf("expected active tab %q after Ctrl+Shift+F, got %q", RightTabSearch, ctrl.rightPanel.ActiveTab())
	}
	if got := st.Preferences().RightPanelTab; got != string(RightTabSearch) {
		t.Fatalf("expected persisted RightPanelTab=%q, got %q", RightTabSearch, got)
	}

	// Reload store from disk right now to verify "search" tab survives restart.
	stReloadSearch, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := stReloadSearch.Preferences().RightPanelTab; got != string(RightTabSearch) || !stReloadSearch.Preferences().DiffOpen {
		t.Fatalf("expected reloaded store to have DiffOpen=true tab=search, got open=%v tab=%q",
			stReloadSearch.Preferences().DiffOpen, got)
	}

	// Paint so RequestFocusOnce focuses the query field, then type directly without clicking.
	_ = driver.Paint()
	_ = driver.Pump()
	if err := driver.Type("FindMeQuickly"); err != nil {
		t.Fatalf("driver.Type focused search query failed: %v", err)
	}
	waitStudio(t, driver, func() bool {
		return studioHasHit(driver, "搜索结果 pkg/needle.go:4")
	}, "Ctrl+Shift+F search found pkg/needle.go:4")

	// Click matched line -> switches to Files tab and opens pkg/needle.go at line 4.
	studioClickHit(t, driver, "搜索结果 pkg/needle.go:4")
	if ctrl.rightPanel.ActiveTab() != RightTabFiles {
		t.Fatalf("expected clicking search match to switch to Files tab, got %q", ctrl.rightPanel.ActiveTab())
	}
	waitStudio(t, driver, func() bool {
		tb := ctrl.rightPanel.viewer.activeTab()
		return tb != nil && tb.relPath == "pkg/needle.go" && !tb.loading
	}, "pkg/needle.go opened from search jump")
	_ = driver.Pump()
	if line, _ := ctrl.rightPanel.viewer.activeTab().code.cursorLineCol(); line != 4 {
		t.Fatalf("expected cursor at line 4 after jump, got %d", line)
	}

	// Verify RightPanelTab persisted as "files" across fresh store & StudioController reload.
	stReloadFiles, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	ctrlReloaded, _ := openHeadlessStudio(t, newFakeBridge(), stReloadFiles, StudioHooks{})
	if got := ctrlReloaded.rightPanel.ActiveTab(); got != RightTabFiles {
		t.Fatalf("expected reloaded controller tab %q, got %q", RightTabFiles, got)
	}
}

func TestStudioP1ReviewCommentsFillSendAndRunningFallbackE2E(t *testing.T) {
	repo := initTempGitRepo(t)
	fileA := filepath.Join(repo, "app.go")
	if err := os.WriteFile(fileA, []byte("package app\n\nconst Rate = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repo, "add", ".")
	runGitInRepo(t, repo, "commit", "-m", "initial")

	// Modify app.go so Diff tab has a hunk on line 3.
	if err := os.WriteFile(fileA, []byte("package app\n\nconst Rate = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	storeDir := t.TempDir()
	st, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.UpsertProject(store.Project{
		Name:          "review-e2e",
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
		Title:         "Review comment thread",
		BaseBranch:    "main",
		WorkDir:       repo,
		WorkspaceMode: store.WorkspaceModeDirect,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdatePreferences(func(p *store.StudioPreferences) {
		p.ActiveThreadID = th.ID
		p.DiffOpen = true
		p.RightPanelTab = string(RightTabFiles)
	}); err != nil {
		t.Fatal(err)
	}

	var sentMu sync.Mutex
	var sentPrompts []string
	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{
		SendPrompt: func(_ store.ThreadMeta, prompt string, _ []harness.Attachment) error {
			sentMu.Lock()
			sentPrompts = append(sentPrompts, prompt)
			sentMu.Unlock()
			return nil
		},
	})

	// 1. Open app.go in Code Viewer at line 3 -> click "批注当前代码" -> type directly (auto-focused!) -> fill composer.
	ctrl.openWorkspaceFileInInspector("app.go", 3, false)
	waitStudio(t, driver, func() bool {
		tb := ctrl.rightPanel.viewer.activeTab()
		return tb != nil && tb.relPath == "app.go" && !tb.loading
	}, "app.go loaded in Code Viewer")
	_ = driver.Pump()

	studioClickHit(t, driver, "批注当前代码")
	if !ctrl.rightPanel.viewer.reviewDraft.Open {
		t.Fatal("expected viewer reviewDraft open")
	}
	_ = driver.Paint()
	_ = driver.Pump()
	// Do NOT click "行级批注输入" — verify RequestFocusOnce auto-focused it.
	if err := driver.Type("补充边界检查"); err != nil {
		t.Fatalf("driver.Type auto-focused viewer review comment failed: %v", err)
	}
	studioClickHit(t, driver, "回填批注到输入框")

	if !strings.Contains(ctrl.State().Composer.Text, "@app.go:L3") || !strings.Contains(ctrl.State().Composer.Text, "补充边界检查") {
		t.Fatalf("expected filled composer text with @app.go:L3 + opinion, got %q", ctrl.State().Composer.Text)
	}
	if !ctrl.State().ToastOK || ctrl.State().ToastText != "已回填评审意见到输入框" {
		t.Fatalf("expected OK fill toast, got ok=%v text=%q", ctrl.State().ToastOK, ctrl.State().ToastText)
	}

	// 2. Switch to Diff tab -> click "批注当前变更块" -> type directly -> click "直接发送批注" while idle.
	studioClickHit(t, driver, "右侧面板标签 变更")
	waitStudio(t, driver, func() bool {
		return ctrl.diffPanel.HasChangedFile("app.go") && studioHasHit(driver, "批注当前变更块")
	}, "Changes tab loaded app.go diff with hunk review button")

	studioClickHit(t, driver, "批注当前变更块")
	if !ctrl.diffPanel.reviewDraft.Open {
		t.Fatal("expected diff reviewDraft open")
	}
	_ = driver.Paint()
	_ = driver.Pump()
	if err := driver.Type("常量请改回 1"); err != nil {
		t.Fatalf("driver.Type auto-focused diff review comment failed: %v", err)
	}
	studioClickHit(t, driver, "直接发送批注")

	waitStudio(t, driver, func() bool {
		sentMu.Lock()
		defer sentMu.Unlock()
		return len(sentPrompts) == 1
	}, "SendPrompt invoked for direct-send review comment")

	sentMu.Lock()
	firstSent := sentPrompts[0]
	sentMu.Unlock()
	if !strings.Contains(firstSent, "补充边界检查") || !strings.Contains(firstSent, "@app.go:L3") || !strings.Contains(firstSent, "常量请改回 1") {
		t.Fatalf("expected SendPrompt payload to contain combined review comments, got %q", firstSent)
	}
	if ctrl.State().Composer.Text != "" {
		t.Fatalf("expected composer cleared after direct send, got %q", ctrl.State().Composer.Text)
	}

	// 3. While active thread is running, direct-send must NOT call SendPrompt; preserve in composer + fallback toast.
	ctrl.PostUI(func() {
		ctrl.State().RunningThreads[th.ID] = true
	})
	_ = driver.Pump()

	studioClickHit(t, driver, "批注当前变更块")
	_ = driver.Paint()
	_ = driver.Pump()
	if err := driver.Type("下一轮顺手加注释"); err != nil {
		t.Fatalf("driver.Type running fallback review comment failed: %v", err)
	}
	studioClickHit(t, driver, "直接发送批注")
	for i := 0; i < 6; i++ {
		_ = driver.Pump()
		time.Sleep(10 * time.Millisecond)
	}

	sentMu.Lock()
	totalSent := len(sentPrompts)
	sentMu.Unlock()
	if totalSent != 1 {
		t.Fatalf("expected SendPrompt NOT called while thread running, got %d calls", totalSent)
	}
	if !strings.Contains(ctrl.State().Composer.Text, "@app.go:L3") || !strings.Contains(ctrl.State().Composer.Text, "下一轮顺手加注释") {
		t.Fatalf("expected review comment preserved in composer while running, got %q", ctrl.State().Composer.Text)
	}
	if !ctrl.State().ToastOK || ctrl.State().ToastText != "当前会话推理中，评审意见已填入输入框" {
		t.Fatalf("expected running fallback toast, got ok=%v text=%q", ctrl.State().ToastOK, ctrl.State().ToastText)
	}
}

func TestStudioP1LastTurnTrackingAcrossTurnsThreadsAndDraftE2E(t *testing.T) {
	repo := initTempGitRepo(t)
	fileA := filepath.Join(repo, "a.go")
	fileB := filepath.Join(repo, "b.go")
	if err := os.WriteFile(fileA, []byte("package demo\n\nconst A = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("package demo\n\nconst B = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repo, "add", ".")
	runGitInRepo(t, repo, "commit", "-m", "initial")

	// Modify both a.go and b.go on disk.
	if err := os.WriteFile(fileA, []byte("package demo\n\nconst A = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("package demo\n\nconst B = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	storeDir := t.TempDir()
	st, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.UpsertProject(store.Project{
		Name:          "last-turn-repo",
		Path:          repo,
		IsGitRepo:     true,
		DefaultBranch: "main",
		HasCommits:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	th1, err := st.UpsertThread(store.ThreadMeta{
		ProjectID:     proj.ID,
		AgentKind:     "claude",
		Title:         "Thread 1 (edits b.go)",
		BaseBranch:    "main",
		WorkDir:       repo,
		WorkspaceMode: store.WorkspaceModeDirect,
	})
	if err != nil {
		t.Fatal(err)
	}
	th2, err := st.UpsertThread(store.ThreadMeta{
		ProjectID:     proj.ID,
		AgentKind:     "claude",
		Title:         "Thread 2 (edits a.go)",
		BaseBranch:    "main",
		WorkDir:       repo,
		WorkspaceMode: store.WorkspaceModeDirect,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdatePreferences(func(p *store.StudioPreferences) {
		p.ActiveThreadID = th1.ID
		p.DiffOpen = true
		p.RightPanelTab = string(RightTabChanges)
	}); err != nil {
		t.Fatal(err)
	}

	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})
	waitStudio(t, driver, func() bool {
		return ctrl.diffPanel.HasChangedFile("a.go") && ctrl.diffPanel.HasChangedFile("b.go")
	}, "working diff loaded both a.go and b.go")

	// Seed thread 2 with a completed assistant turn that edited a.go (and had an errored edit on b.go that must be ignored).
	ctrl.PostUI(func() {
		ctrl.State().MessagesByThread[th2.ID] = []*ChatMessage{
			{
				TurnID: "turn_th2_1",
				Role:   "assistant",
				Tools: []ToolCardItem{
					{
						Key:          "call_th2_a",
						ToolKind:     "edit",
						ToolName:     "Edit",
						InputSummary: "a.go",
						Done:         true,
					},
					{
						Key:          "call_th2_err",
						ToolKind:     "write",
						ToolName:     "Write",
						InputSummary: "b.go",
						IsError:      true,
						Done:         true,
					},
				},
			},
		}
		ctrl.State().LoadedThreads[th2.ID] = true
	})

	// Simulate an assistant turn on th1 via real StudioUISink callbacks editing only b.go.
	now := time.Now()
	ctrl.OnTurnStart(th1.ID, "turn_th1_1", now)
	ctrl.OnToolStart(th1.ID, "turn_th1_1", -1, nil, domain.ToolStep{
		Key:          "call_edit_b",
		ToolKind:     "edit",
		ToolName:     "Edit",
		InputSummary: "b.go",
	}, now)
	ctrl.OnToolResult(th1.ID, "turn_th1_1", "call_edit_b", false, "updated b.go", 25, now)
	ctrl.OnTurnComplete(domain.TurnCompleteUpdate{
		ThreadID:    th1.ID,
		TurnID:      "turn_th1_1",
		FinalText:   "Done editing b.go",
		CompletedAt: now,
	})
	_ = driver.Pump()

	// Switch Diff mode dropdown to "最近一轮" -> shows ONLY b.go (not a.go).
	studioClickHit(t, driver, "切换 Diff 对比基准")
	studioClickHit(t, driver, "最近一轮")
	waitStudio(t, driver, func() bool {
		return ctrl.diffPanel.Mode() == worktree.DiffModeLastTurn &&
			ctrl.diffPanel.ChangedFileCount() == 1 &&
			ctrl.diffPanel.HasChangedFile("b.go") &&
			!ctrl.diffPanel.HasChangedFile("a.go")
	}, "last_turn mode shows only b.go for th1")

	// Switch to th2 -> restores th2's latest assistant turn modified files (a.go only).
	ctrl.PostUI(func() {
		ctrl.selectThread(th2.ID)
	})
	waitStudio(t, driver, func() bool {
		return ctrl.diffPanel.ChangedFileCount() == 1 &&
			ctrl.diffPanel.HasChangedFile("a.go") &&
			!ctrl.diffPanel.HasChangedFile("b.go")
	}, "switching to th2 restored a.go only in last_turn mode")

	// Switch back to th1 -> restores b.go only.
	ctrl.PostUI(func() {
		ctrl.selectThread(th1.ID)
	})
	waitStudio(t, driver, func() bool {
		return ctrl.diffPanel.ChangedFileCount() == 1 &&
			ctrl.diffPanel.HasChangedFile("b.go") &&
			!ctrl.diffPanel.HasChangedFile("a.go")
	}, "switching back to th1 restored b.go only in last_turn mode")

	// Start a new turn on th1 -> resets last_turn to empty state.
	ctrl.OnTurnStart(th1.ID, "turn_th1_2", now.Add(time.Second))
	waitStudio(t, driver, func() bool {
		return ctrl.diffPanel.ChangedFileCount() == 0 && studioHasText(driver, "最近一轮对话未修改工作区文件")
	}, "new turn reset last_turn to empty state")

	// Edit a.go in turn 2, then switch to Draft mode -> clears last_turn files cleanly.
	ctrl.OnToolStart(th1.ID, "turn_th1_2", -1, nil, domain.ToolStep{
		Key:          "call_edit_a2",
		ToolKind:     "edit",
		ToolName:     "Edit",
		InputSummary: "a.go",
	}, now.Add(2*time.Second))
	ctrl.OnToolResult(th1.ID, "turn_th1_2", "call_edit_a2", false, "ok", 10, now.Add(2*time.Second))
	waitStudio(t, driver, func() bool {
		return ctrl.diffPanel.ChangedFileCount() == 1 && ctrl.diffPanel.HasChangedFile("a.go")
	}, "live OnToolResult populated a.go in last_turn mode")

	ctrl.PostUI(func() {
		ctrl.openNewDraftChat(proj.ID)
	})
	waitStudio(t, driver, func() bool {
		return ctrl.diffPanel.ChangedFileCount() == 0 && studioHasText(driver, "最近一轮对话未修改工作区文件")
	}, "switching to draft cleared last_turn files")
}

func TestStudioP1DeferredSearchOnWorkspaceSwitchAndCloseE2E(t *testing.T) {
	ws1 := t.TempDir()
	ws2 := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws1, "one.go"), []byte("package one\n\nconst SharedMarker = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws2, "two.go"), []byte("package two\n\nconst SharedMarker = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	storeDir := t.TempDir()
	st, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	p1, err := st.UpsertProject(store.Project{Name: "ws-one", Path: ws1})
	if err != nil {
		t.Fatal(err)
	}
	p2, err := st.UpsertProject(store.Project{Name: "ws-two", Path: ws2})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdatePreferences(func(p *store.StudioPreferences) {
		p.DiffOpen = true
		p.DiffWidth = minDiffPaneWidth
		p.RightPanelTab = string(RightTabSearch)
	}); err != nil {
		t.Fatal(err)
	}

	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})
	ctrl.PostUI(func() {
		ctrl.selectDraftProject(p1.ID)
	})
	_ = driver.Pump()

	// 1. Run search on ws1 while on Search tab.
	studioClickHit(t, driver, "全局代码搜索")
	if err := driver.Type("SharedMarker"); err != nil {
		t.Fatalf("driver.Type SharedMarker failed: %v", err)
	}
	waitStudio(t, driver, func() bool {
		return studioHasHit(driver, "搜索结果 one.go:3")
	}, "initial search matched one.go in ws1")

	// 2. Switch to Changes tab (narrow 280px width also verifies sub-toolbar controls remain accessible).
	studioClickHit(t, driver, "右侧面板标签 变更")
	if !studioHasHit(driver, "切换 Diff 对比基准") || !studioHasHit(driver, "Diff 视图 Unified") || !studioHasHit(driver, "Diff 视图 Split") {
		t.Fatal("expected 30px diff sub-toolbar controls visible at narrow 280px right-pane width")
	}

	// Switch workspace to ws2 while staying on Changes tab -> search MUST defer (no immediate background scan).
	ctrl.PostUI(func() {
		ctrl.selectDraftProject(p2.ID)
	})
	for i := 0; i < 6; i++ {
		_ = driver.Pump()
		time.Sleep(15 * time.Millisecond)
	}
	sp := ctrl.rightPanel.search
	sp.mu.Lock()
	searchingNow := sp.searching
	fileCountNow := len(sp.result.Files)
	pendingNow := sp.pendingResult != nil
	sp.mu.Unlock()
	if !sp.needsRefresh || searchingNow || fileCountNow != 0 || pendingNow {
		t.Fatalf("expected workspace search deferred while on Changes tab: needsRefresh=%v searching=%v files=%d pending=%v",
			sp.needsRefresh, searchingNow, fileCountNow, pendingNow)
	}

	// 3. Switch to Search tab -> deferred search fires immediately and discovers two.go in ws2!
	studioClickHit(t, driver, "右侧面板标签 搜索")
	waitStudio(t, driver, func() bool {
		return !sp.needsRefresh && studioHasHit(driver, "搜索结果 two.go:3")
	}, "deferred search ran upon entering Search tab and found two.go")
	if studioHasHit(driver, "搜索结果 one.go:3") {
		t.Fatal("expected stale ws1 match one.go gone after deferred refresh")
	}

	// 4. Queue a debounced search and immediately call ctrl.Close() twice -> clean cancellation, zero panic/race.
	sp.launchSearch(sp.currentSearchOptions(), 200*time.Millisecond, ctrl.InvalidateUI)
	ctrl.Close()
	ctrl.Close()
	sp.mu.Lock()
	stillSearching := sp.searching
	timerActive := sp.debounceTimer != nil
	sp.mu.Unlock()
	if stillSearching || timerActive {
		t.Fatalf("expected ctrl.Close to stop search timers and clear searching, got searching=%v timer=%v",
			stillSearching, timerActive)
	}
}

func TestDiffPanelCommitFailurePreservesMsgAndBusyGuard(t *testing.T) {
	repo := initTempGitRepo(t)
	fileA := filepath.Join(repo, "a.go")
	if err := os.WriteFile(fileA, []byte("package demo\n\nconst A = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repo, "add", ".")
	runGitInRepo(t, repo, "commit", "-m", "initial")

	if err := os.WriteFile(fileA, []byte("package demo\n\nconst A = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var quickGitCalls atomic.Int32
	var failCommit atomic.Bool
	failCommit.Store(true)

	diff := NewDiffPanelState()
	diff.OnQuickGit = func(action, _, _, msg string) error {
		quickGitCalls.Add(1)
		if action == "commit" && failCommit.Load() {
			return errors.New("pre-commit hook rejected: " + msg)
		}
		return nil
	}
	th := &store.ThreadMeta{
		ID:            "thr_commit_err",
		WorkDir:       repo,
		BaseBranch:    "main",
		WorkspaceMode: store.WorkspaceModeDirect,
	}

	var ctrl *StudioController
	var driver *vapp.Driver
	ctrl, driver = openHeadlessStudio(t, newFakeBridge(), nil, StudioHooks{
		RenderDiffPane: func(pal emui.EmberPalette, _ *store.ThreadMeta) {
			var onUpd func()
			if ctrl != nil {
				onUpd = ctrl.InvalidateUI
			}
			diff.Render(pal, th, onUpd)
		},
	})
	ctrl.PostUI(func() {
		ctrl.State().Panels.DiffOpen = true
		ctrl.State().AgentRailInitialized = true
		ctrl.State().EnabledAgentKinds = []string{"claude"}
		ctrl.State().ActiveAgentKind = "claude"
	})
	diff.SetThread(th, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		return diff.HasChangedFile("a.go") && studioHasHit(driver, "暂存并提交")
	}, "diff loaded with quick git bar")

	// 1. Empty message surfaces validation error without invoking OnQuickGit.
	studioClickHit(t, driver, "暂存并提交")
	waitStudio(t, driver, func() bool {
		return studioHasText(driver, "提交说明不能为空")
	}, "empty commit message surfaced error banner")
	if quickGitCalls.Load() != 0 {
		t.Fatalf("expected 0 OnQuickGit calls for empty message, got %d", quickGitCalls.Load())
	}

	// 2. Failed commit preserves d.commitMsg and surfaces errText.
	studioClickHit(t, driver, "快捷提交说明")
	if err := driver.Type("feat: keep draft on failure"); err != nil {
		t.Fatalf("driver.Type commit msg failed: %v", err)
	}
	studioClickHit(t, driver, "暂存并提交")
	waitStudio(t, driver, func() bool {
		return studioHasText(driver, "pre-commit hook rejected: feat: keep draft on failure")
	}, "failed commit surfaced errText")
	if diff.commitMsg != "feat: keep draft on failure" {
		t.Fatalf("expected commitMsg preserved on failure, got %q", diff.commitMsg)
	}

	// 3. Direct QuickGitCommitStaged failure (nothing staged) also preserves commitMsg & surfaces errText.
	if !diff.tryBeginGitOp() {
		t.Fatal("expected tryBeginGitOp to succeed when idle")
	}
	if diff.tryBeginGitOp() {
		t.Fatal("expected overlapping tryBeginGitOp to be rejected while gitBusy")
	}
	diff.runCommitStaged(repo, diff.commitMsg, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		return studioHasText(driver, "暂无已暂存的变更可提交")
	}, "staged commit with nothing staged surfaced error")
	if diff.commitMsg != "feat: keep draft on failure" {
		t.Fatalf("expected commitMsg preserved after QuickGitCommitStaged error, got %q", diff.commitMsg)
	}

	// 4. Subsequent successful commit clears d.commitMsg cleanly.
	failCommit.Store(false)
	studioClickHit(t, driver, "暂存并提交")
	waitStudio(t, driver, func() bool {
		return diff.commitMsg == ""
	}, "successful commit cleared commitMsg")
}

func TestDiffPanelFileStatusMapPreservedAcrossModes(t *testing.T) {
	repo := initTempGitRepo(t)
	fileA := filepath.Join(repo, "a.go")
	if err := os.WriteFile(fileA, []byte("package demo\n\nconst A = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repo, "add", ".")
	runGitInRepo(t, repo, "commit", "-m", "initial")

	if err := os.WriteFile(fileA, []byte("package demo\n\nconst A = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	diff := NewDiffPanelState()
	th := &store.ThreadMeta{
		ID:            "thr_status_modes",
		WorkDir:       repo,
		BaseBranch:    "main",
		WorkspaceMode: store.WorkspaceModeDirect,
	}

	waitStatus := func(label string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for %s (status=%+v, count=%d)", label, diff.FileStatusMap(), diff.ChangedFileCount())
	}

	diff.SetThread(th, nil)
	waitStatus("working mode statuses", func() bool {
		st := diff.FileStatusMap()
		return st["a.go"] == "M" && st["untracked.txt"] == "?"
	})

	// Switch to Staged mode (nothing staged -> ChangedFileCount==0), yet FileStatusMap keeps M and ?.
	diff.SetMode(worktree.DiffModeStaged, nil)
	waitStatus("staged mode preserves working status map", func() bool {
		st := diff.FileStatusMap()
		return diff.ChangedFileCount() == 0 && st["a.go"] == "M" && st["untracked.txt"] == "?"
	})

	// Switch to LastTurn mode with empty filter -> ChangedFileCount==0, yet FileStatusMap keeps M and ?.
	diff.SetLastTurnFiles(nil, nil)
	diff.SetMode(worktree.DiffModeLastTurn, nil)
	waitStatus("last_turn mode preserves working status map", func() bool {
		st := diff.FileStatusMap()
		return diff.ChangedFileCount() == 0 && st["a.go"] == "M" && st["untracked.txt"] == "?"
	})
}

func TestDiffPanelHunkRevertGutterHiddenForUntrackedAndAddedFiles(t *testing.T) {
	repo := initTempGitRepo(t)
	modPath := filepath.Join(repo, "mod.go")
	if err := os.WriteFile(modPath, []byte("package demo\n\nconst V = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repo, "add", ".")
	runGitInRepo(t, repo, "commit", "-m", "initial")

	// Create: tracked modified (M), untracked (?), and newly staged (A).
	if err := os.WriteFile(modPath, []byte("package demo\n\nconst V = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "untracked.go"), []byte("package demo\n\nconst U = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "staged_add.go"), []byte("package demo\n\nconst S = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repo, "add", "staged_add.go")

	diff := NewDiffPanelState()
	diff.OnRevertHunkByLines = func(_, _ string, _, _ int) error { return nil }
	th := &store.ThreadMeta{
		ID:            "thr_revert_gutter",
		WorkDir:       repo,
		BaseBranch:    "main",
		WorkspaceMode: store.WorkspaceModeDirect,
	}

	var ctrl *StudioController
	var driver *vapp.Driver
	ctrl, driver = openHeadlessStudio(t, newFakeBridge(), nil, StudioHooks{
		RenderDiffPane: func(pal emui.EmberPalette, _ *store.ThreadMeta) {
			var onUpd func()
			if ctrl != nil {
				onUpd = ctrl.InvalidateUI
			}
			diff.Render(pal, th, onUpd)
		},
	})
	ctrl.PostUI(func() {
		ctrl.State().Panels.DiffOpen = true
		ctrl.State().AgentRailInitialized = true
		ctrl.State().EnabledAgentKinds = []string{"claude"}
		ctrl.State().ActiveAgentKind = "claude"
	})
	diff.SetThread(th, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		return diff.HasChangedFile("mod.go") && diff.HasChangedFile("untracked.go") && diff.HasChangedFile("staged_add.go")
	}, "all three files loaded in diff panel")

	// Tracked modified file ("M") mounts per-hunk revert gutter action.
	studioClickHit(t, driver, "变更文件 mod.go")
	waitStudio(t, driver, func() bool {
		diff.mu.Lock()
		sel := diff.selectedPath
		diff.mu.Unlock()
		return sel == "mod.go" && len(diff.diffCtrl.Snapshot.Actions) > 0
	}, "tracked modified mod.go mounts hunk revert actions")

	// Untracked file ("?") must NOT mount per-hunk revert gutter actions.
	studioClickHit(t, driver, "变更文件 untracked.go")
	waitStudio(t, driver, func() bool {
		diff.mu.Lock()
		sel := diff.selectedPath
		diff.mu.Unlock()
		return sel == "untracked.go" && len(diff.diffCtrl.Snapshot.Actions) == 0
	}, "untracked file hides hunk revert gutter actions")

	// Newly staged file ("A") must NOT mount per-hunk revert gutter actions.
	studioClickHit(t, driver, "变更文件 staged_add.go")
	waitStudio(t, driver, func() bool {
		diff.mu.Lock()
		sel := diff.selectedPath
		diff.mu.Unlock()
		return sel == "staged_add.go" && len(diff.diffCtrl.Snapshot.Actions) == 0
	}, "newly staged file hides hunk revert gutter actions")
}

func TestDiffPanelWorkspaceSwitchClearsTransientUIState(t *testing.T) {
	setupRepo := func() string {
		r := initTempGitRepo(t)
		p := filepath.Join(r, "a.go")
		if err := os.WriteFile(p, []byte("package demo\n\nconst A = 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGitInRepo(t, r, "add", ".")
		runGitInRepo(t, r, "commit", "-m", "initial")
		if err := os.WriteFile(p, []byte("package demo\n\nconst A = 2\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return r
	}
	repo1 := setupRepo()
	repo2 := setupRepo()

	diff := NewDiffPanelState()
	diff.OnReviewComment = func(string, bool) {}
	diff.OnQuickGit = func(string, string, string, string) error { return nil }

	var thMu sync.Mutex
	activeTh := &store.ThreadMeta{
		ID:            "thr_repo1",
		WorkDir:       repo1,
		BaseBranch:    "main",
		WorkspaceMode: store.WorkspaceModeDirect,
	}

	var ctrl *StudioController
	var driver *vapp.Driver
	ctrl, driver = openHeadlessStudio(t, newFakeBridge(), nil, StudioHooks{
		RenderDiffPane: func(pal emui.EmberPalette, _ *store.ThreadMeta) {
			var onUpd func()
			if ctrl != nil {
				onUpd = ctrl.InvalidateUI
			}
			thMu.Lock()
			cur := activeTh
			thMu.Unlock()
			diff.Render(pal, cur, onUpd)
		},
	})
	ctrl.PostUI(func() {
		ctrl.State().Panels.DiffOpen = true
		ctrl.State().AgentRailInitialized = true
		ctrl.State().EnabledAgentKinds = []string{"claude"}
		ctrl.State().ActiveAgentKind = "claude"
	})
	diff.SetThread(activeTh, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		return diff.HasChangedFile("a.go") && studioHasHit(driver, "撤销文件 a.go")
	}, "repo1 a.go loaded")

	// Populate transient UI state on repo1 (confirmDiscard, reviewDraft, commitMsg, modeMenuOpen).
	studioClickHit(t, driver, "撤销文件 a.go")
	studioClickHit(t, driver, "批注当前变更块")
	diff.commitMsg = "draft for repo1"
	diff.modeMenuOpen = true
	if diff.confirmDiscardPath != "a.go" || !diff.reviewDraft.Open {
		t.Fatalf("expected transient UI state open on repo1, got confirm=%q reviewOpen=%v",
			diff.confirmDiscardPath, diff.reviewDraft.Open)
	}

	// Switch to repo2 which ALSO has a.go -> all transient UI state MUST clear!
	nextTh := &store.ThreadMeta{
		ID:            "thr_repo2",
		WorkDir:       repo2,
		BaseBranch:    "main",
		WorkspaceMode: store.WorkspaceModeDirect,
	}
	thMu.Lock()
	activeTh = nextTh
	thMu.Unlock()
	diff.SetThread(nextTh, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		return diff.HasChangedFile("a.go") && diff.lastWorkDir == repo2
	}, "repo2 a.go loaded and rendered")

	if diff.confirmDiscardPath != "" || diff.confirmDiscardStatus != "" {
		t.Fatalf("expected confirmDiscard cleared on workspace switch, got %q/%q", diff.confirmDiscardPath, diff.confirmDiscardStatus)
	}
	if diff.reviewDraft.Open {
		t.Fatal("expected reviewDraft closed on workspace switch")
	}
	if diff.commitMsg != "" {
		t.Fatalf("expected commitMsg cleared on workspace switch, got %q", diff.commitMsg)
	}
	if diff.modeMenuOpen {
		t.Fatal("expected modeMenuOpen closed on workspace switch")
	}
}

func TestSearchPanelLongLineSnippetPrefixTrimAndEnterSubmit(t *testing.T) {
	// 1. Verify rune-safe left trimming helper for short, long ASCII (col 150), and CJK prefixes.
	short := "short prefix"
	if got := trimSearchSnippetPrefix(short); got != short {
		t.Fatalf("short prefix modified: got %q, want %q", got, short)
	}
	longASCII := strings.Repeat("a", 150)
	trimmedASCII := trimSearchSnippetPrefix(longASCII)
	if !strings.HasPrefix(trimmedASCII, "…") || utf8.RuneCountInString(trimmedASCII) != 21 {
		t.Fatalf("unexpected trimmed ASCII prefix: %q (runes=%d)", trimmedASCII, utf8.RuneCountInString(trimmedASCII))
	}
	longCJK := strings.Repeat("汉", 30) + "末尾"
	trimmedCJK := trimSearchSnippetPrefix(longCJK)
	if !utf8.ValidString(trimmedCJK) || !strings.HasPrefix(trimmedCJK, "…") || !strings.HasSuffix(trimmedCJK, "末尾") || utf8.RuneCountInString(trimmedCJK) != 21 {
		t.Fatalf("unexpected trimmed CJK prefix: %q (runes=%d)", trimmedCJK, utf8.RuneCountInString(trimmedCJK))
	}

	// 2. Render a match at column 150 inside SearchPanel and verify highlighted match text is visible.
	projDir := t.TempDir()
	longLine := strings.Repeat("x", 150) + "NeedleAtCol150" + " trailing\n"
	if err := os.WriteFile(filepath.Join(projDir, "long.go"), []byte(longLine), 0o600); err != nil {
		t.Fatal(err)
	}

	inspector := NewRightInspectorState(nil, RightTabSearch, RightInspectorCallbacks{})
	defer inspector.Close()

	var ctrl *StudioController
	var driver *vapp.Driver
	ctrl, driver = openHeadlessStudio(t, newFakeBridge(), nil, StudioHooks{
		RenderDiffPane: func(pal emui.EmberPalette, _ *store.ThreadMeta) {
			var onUpd func()
			if ctrl != nil {
				onUpd = ctrl.InvalidateUI
			}
			inspector.Render(pal, onUpd)
		},
	})
	ctrl.PostUI(func() {
		ctrl.State().Panels.DiffOpen = true
		ctrl.State().AgentRailInitialized = true
		ctrl.State().EnabledAgentKinds = []string{"claude"}
		ctrl.State().ActiveAgentKind = "claude"
	})
	inspector.SetWorkspace(RightWorkspaceContext{WorkDir: projDir, IsDraft: true}, ctrl.InvalidateUI)
	_ = driver.Pump()

	studioClickHit(t, driver, "全局代码搜索")
	if err := driver.Type("NeedleAtCol150"); err != nil {
		t.Fatalf("driver.Type failed: %v", err)
	}
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatalf("driver.Key Enter failed: %v", err)
	}
	waitStudio(t, driver, func() bool {
		return studioHasText(driver, "NeedleAtCol150") && studioHasText(driver, "…"+strings.Repeat("x", 20))
	}, "long-line search match rendered with trimmed ellipsis prefix and visible highlight")
}

func TestEscapeDismissesConfirmStripsAndEnterFillsReviewComment(t *testing.T) {
	repo := initTempGitRepo(t)
	fileA := filepath.Join(repo, "a.go")
	if err := os.WriteFile(fileA, []byte("package demo\n\nconst A = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repo, "add", ".")
	runGitInRepo(t, repo, "commit", "-m", "initial")
	if err := os.WriteFile(fileA, []byte("package demo\n\nconst A = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var submittedText string
	var submittedSendNow bool
	var submitCount int

	inspector := NewRightInspectorState(nil, RightTabChanges, RightInspectorCallbacks{
		OnReviewComment: func(formatted string, sendNow bool) {
			submittedText = formatted
			submittedSendNow = sendNow
			submitCount++
		},
	})
	defer inspector.Close()

	var ctrl *StudioController
	var driver *vapp.Driver
	ctrl, driver = openHeadlessStudio(t, newFakeBridge(), nil, StudioHooks{
		RenderDiffPane: func(pal emui.EmberPalette, _ *store.ThreadMeta) {
			var onUpd func()
			if ctrl != nil {
				onUpd = ctrl.InvalidateUI
			}
			inspector.Render(pal, onUpd)
		},
	})
	ctrl.PostUI(func() {
		ctrl.State().Panels.DiffOpen = true
		ctrl.State().AgentRailInitialized = true
		ctrl.State().EnabledAgentKinds = []string{"claude"}
		ctrl.State().ActiveAgentKind = "claude"
	})
	inspector.SetWorkspace(RightWorkspaceContext{
		ThreadID:      "thr_esc_confirm",
		WorkDir:       repo,
		BaseBranch:    "main",
		WorkspaceMode: store.WorkspaceModeDirect,
	}, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		return inspector.diff.HasChangedFile("a.go") && studioHasHit(driver, "撤销文件 a.go")
	}, "Changes tab loaded a.go")

	// 1. In Changes tab: Escape dismisses reviewDraft first, then confirmDiscardPath.
	studioClickHit(t, driver, "撤销文件 a.go")
	studioClickHit(t, driver, "批注当前变更块")
	if !inspector.diff.reviewDraft.Open || inspector.diff.confirmDiscardPath != "a.go" {
		t.Fatalf("expected both reviewDraft and confirmDiscard open, got review=%v confirm=%q",
			inspector.diff.reviewDraft.Open, inspector.diff.confirmDiscardPath)
	}
	res1 := inspector.HandleKey(gfx.KeyEvent{Key: gfx.KeyEscape}, ctrl.InvalidateUI)
	if !res1.Handled || !res1.Repaint || inspector.diff.reviewDraft.Open || inspector.diff.confirmDiscardPath != "a.go" {
		t.Fatalf("first Escape should close only reviewDraft, got res=%+v review=%v confirm=%q",
			res1, inspector.diff.reviewDraft.Open, inspector.diff.confirmDiscardPath)
	}
	res2 := inspector.HandleKey(gfx.KeyEvent{Key: gfx.KeyEscape}, ctrl.InvalidateUI)
	if !res2.Handled || !res2.Repaint || inspector.diff.confirmDiscardPath != "" || inspector.diff.confirmDiscardStatus != "" {
		t.Fatalf("second Escape should clear confirmDiscard, got res=%+v confirm=%q/%q",
			res2, inspector.diff.confirmDiscardPath, inspector.diff.confirmDiscardStatus)
	}
	_ = driver.Paint()
	_ = driver.Pump()
	if studioHasText(driver, "确认撤销「a.go」") {
		t.Fatal("expected confirmDiscard strip gone from UI after Escape repaint")
	}

	// 2. Pressing Enter inside ReviewCommentDraft fills composer safely (sendNow == false) and closes draft.
	studioClickHit(t, driver, "批注当前变更块")
	_ = driver.Paint()
	_ = driver.Pump()
	if err := driver.Type("回车安全回填测试"); err != nil {
		t.Fatalf("driver.Type review comment failed: %v", err)
	}
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatalf("driver.Key Enter failed: %v", err)
	}
	_ = driver.Pump()
	if submitCount != 1 || submittedSendNow || !strings.Contains(submittedText, "回车安全回填测试") || inspector.diff.reviewDraft.Open {
		t.Fatalf("expected Enter to safely fill review comment (sendNow=false) and close draft, got count=%d sendNow=%v open=%v text=%q",
			submitCount, submittedSendNow, inspector.diff.reviewDraft.Open, submittedText)
	}

	// 3. In Files tab: Escape dismisses confirmClosePath cleanly.
	inspector.OpenFile("a.go", 1, true, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		tb := inspector.viewer.activeTab()
		return tb != nil && tb.relPath == "a.go" && !tb.loading
	}, "Files tab loaded a.go")
	inspector.viewer.mu.Lock()
	inspector.viewer.confirmClosePath = "a.go"
	inspector.viewer.mu.Unlock()
	res3 := inspector.HandleKey(gfx.KeyEvent{Key: gfx.KeyEscape}, ctrl.InvalidateUI)
	inspector.viewer.mu.Lock()
	remConfirm := inspector.viewer.confirmClosePath
	inspector.viewer.mu.Unlock()
	if !res3.Handled || !res3.Repaint || remConfirm != "" {
		t.Fatalf("expected Escape in Files tab to dismiss confirmClosePath, got res=%+v confirm=%q", res3, remConfirm)
	}
}
