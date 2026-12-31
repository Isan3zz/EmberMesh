package ui

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/store"
	"embermesh/internal/workbench/worktree"
)

func TestStudioP2VectorIcons(t *testing.T) {
	icons := []struct {
		name string
		icon gfx.Icon
	}{
		{"IconFilePlus", emui.IconFilePlus},
		{"IconTrash", emui.IconTrash},
		{"IconHistory", emui.IconHistory},
		{"IconListTree", emui.IconListTree},
	}
	for _, tc := range icons {
		if tc.icon.ViewBox != 24.0 {
			t.Fatalf("%s ViewBox = %v, want 24", tc.name, tc.icon.ViewBox)
		}
		if tc.icon.Stroke <= 0 {
			t.Fatalf("%s Stroke = %v, want > 0", tc.name, tc.icon.Stroke)
		}
		if len(tc.icon.Commands) == 0 {
			t.Fatalf("%s has no path commands", tc.name)
		}
	}
}

func TestFileExplorerCrudHelpersAndHeadlessWorkflow(t *testing.T) {
	// 1. Pure helper checks.
	if got := resolveCrudTargetPath("", "main.go"); got != "main.go" {
		t.Fatalf("root resolve = %q, want main.go", got)
	}
	if got := resolveCrudTargetPath("pkg", "sub/foo.go"); got != "pkg/sub/foo.go" {
		t.Fatalf("subdir resolve = %q, want pkg/sub/foo.go", got)
	}
	if got := resolveCrudTargetPath("pkg", "/etc/passwd"); got != "/etc/passwd" {
		t.Fatalf("absolute input should remain absolute for validation, got %q", got)
	}

	helperExp := NewFileExplorerState(FileExplorerCallbacks{})
	helperExp.mu.Lock()
	helperExp.expanded["pkg"] = true
	helperExp.children["pkg"] = []worktree.FileEntry{{Name: "a.go", RelPath: "pkg/a.go", IsDir: false}}
	helperExp.mu.Unlock()
	helperExp.SetSelectedPath("pkg")
	if got := helperExp.defaultCreateParentDir(); got != "pkg" {
		t.Fatalf("selected dir parent = %q, want pkg", got)
	}
	helperExp.SetSelectedPath("pkg/a.go")
	if got := helperExp.defaultCreateParentDir(); got != "pkg" {
		t.Fatalf("selected nested file parent = %q, want pkg", got)
	}
	helperExp.SetSelectedPath("root.go")
	if got := helperExp.defaultCreateParentDir(); got != "" {
		t.Fatalf("selected root file parent = %q, want empty", got)
	}

	helperExp.beginCreateFile("pkg")
	if !helperExp.HandleEscape() || helperExp.crud.active() {
		t.Fatal("expected HandleEscape to close active CRUD strip")
	}
	if helperExp.HandleEscape() {
		t.Fatal("expected second HandleEscape to return false")
	}

	// 2. Full headless Viva workflow starting from an EMPTY workspace.
	projDir := t.TempDir()
	var mu sync.Mutex
	var created []string
	var renamed []string
	var deleted []string

	exp := NewFileExplorerState(FileExplorerCallbacks{
		OnPathCreated: func(relPath string, isDir bool) {
			mu.Lock()
			created = append(created, fmt.Sprintf("%s:%v", relPath, isDir))
			mu.Unlock()
		},
		OnPathRenamed: func(oldRel, newRel string, isDir bool) {
			mu.Lock()
			renamed = append(renamed, fmt.Sprintf("%s->%s:%v", oldRel, newRel, isDir))
			mu.Unlock()
		},
		OnPathDeleted: func(relPath string, isDir bool) {
			mu.Lock()
			deleted = append(deleted, fmt.Sprintf("%s:%v", relPath, isDir))
			mu.Unlock()
		},
	})

	var ctrl *StudioController
	var driver *vapp.Driver
	ctrl, driver = openHeadlessStudio(t, newFakeBridge(), nil, StudioHooks{
		RenderDiffPane: func(pal emui.EmberPalette, _ *store.ThreadMeta) {
			var onUpd func()
			if ctrl != nil {
				onUpd = ctrl.InvalidateUI
			}
			exp.Render(pal, nil, onUpd)
		},
	})
	ctrl.PostUI(func() {
		ctrl.State().Panels.DiffOpen = true
		ctrl.State().AgentRailInitialized = true
		ctrl.State().EnabledAgentKinds = []string{"claude"}
		ctrl.State().ActiveAgentKind = "claude"
	})
	exp.SetWorkDir(projDir, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		return studioHasText(driver, "工作区目录为空")
	}, "empty workspace root finished loading")
	studioClickHit(t, driver, "新建文件夹")
	_ = driver.Paint()
	_ = driver.Pump()
	if err := driver.Type("pkg"); err != nil {
		t.Fatalf("driver.Type folder name failed: %v", err)
	}
	studioClickHit(t, driver, "确定")

	waitStudio(t, driver, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(created) == 1 && created[0] == "pkg:true"
	}, "created pkg directory via toolbar button")

	if exp.selectedPath != "pkg" {
		t.Fatalf("expected selectedPath=pkg after folder creation, got %q", exp.selectedPath)
	}

	// Create file while "pkg" is selected -> parentDir auto-targets "pkg".
	studioClickHit(t, driver, "新建文件")
	if exp.crud.parentDir != "pkg" {
		t.Fatalf("expected defaultCreateParentDir=pkg, got %q", exp.crud.parentDir)
	}
	_ = driver.Paint()
	_ = driver.Pump()
	if err := driver.Type("hello.go"); err != nil {
		t.Fatalf("driver.Type file name failed: %v", err)
	}
	studioClickHit(t, driver, "确定")

	waitStudio(t, driver, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(created) == 2 && created[1] == "pkg/hello.go:false"
	}, "created pkg/hello.go inside selected pkg dir")

	if _, err := os.Stat(filepath.Join(projDir, "pkg", "hello.go")); err != nil {
		t.Fatalf("expected pkg/hello.go on disk: %v", err)
	}
	exp.mu.Lock()
	pkgExpanded := exp.expanded["pkg"]
	exp.mu.Unlock()
	if !pkgExpanded {
		t.Fatal("expected ancestor pkg marked expanded after creating pkg/hello.go")
	}

	// Duplicate creation surfaces error banner and keeps CRUD strip open with typed input intact.
	studioClickHit(t, driver, "新建文件")
	_ = driver.Paint()
	_ = driver.Pump()
	if err := driver.Type("hello.go"); err != nil {
		t.Fatalf("driver.Type duplicate name failed: %v", err)
	}
	studioClickHit(t, driver, "确定")
	waitStudio(t, driver, func() bool {
		return studioHasText(driver, "目标已存在")
	}, "duplicate file creation surfaced error banner")
	if !exp.crud.active() || exp.crud.inputText != "hello.go" {
		t.Fatalf("expected CRUD strip to stay open with typed name preserved, got %+v", exp.crud)
	}
	if !exp.HandleEscape() || exp.crud.active() {
		t.Fatal("expected HandleEscape to dismiss CRUD strip after error")
	}

	// Rename pkg/hello.go -> pkg/world.go.
	exp.beginRename("pkg/hello.go", false)
	exp.crud.inputText = "world.go"
	_ = driver.Paint()
	_ = driver.Pump()
	studioClickHit(t, driver, "确定")
	waitStudio(t, driver, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(renamed) == 1 && renamed[0] == "pkg/hello.go->pkg/world.go:false"
	}, "renamed pkg/hello.go to pkg/world.go")
	if _, err := os.Stat(filepath.Join(projDir, "pkg", "world.go")); err != nil {
		t.Fatalf("expected pkg/world.go on disk: %v", err)
	}

	// Rename directory pkg -> core and verify expanded map migration.
	exp.beginRename("pkg", true)
	exp.crud.inputText = "core"
	_ = driver.Paint()
	_ = driver.Pump()
	studioClickHit(t, driver, "确定")
	waitStudio(t, driver, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(renamed) == 2 && renamed[1] == "pkg->core:true"
	}, "renamed directory pkg to core")
	exp.mu.Lock()
	oldExp := exp.expanded["pkg"]
	newExp := exp.expanded["core"]
	exp.mu.Unlock()
	if oldExp || !newExp {
		t.Fatalf("expected expanded key migrated pkg->core, got old=%v new=%v", oldExp, newExp)
	}

	// Delete directory core via inline amber confirmation strip.
	exp.beginDelete("core", true)
	_ = driver.Paint()
	_ = driver.Pump()
	if !studioHasText(driver, "确认删除文件夹「core」及其全部内容？") {
		t.Fatal("expected folder delete confirmation message")
	}
	studioClickHit(t, driver, "确认删除")
	waitStudio(t, driver, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(deleted) == 1 && deleted[0] == "core:true"
	}, "deleted core directory")
	if _, err := os.Stat(filepath.Join(projDir, "core")); !os.IsNotExist(err) {
		t.Fatalf("expected core deleted from disk, stat err=%v", err)
	}
	if exp.selectedPath != "" {
		t.Fatalf("expected selectedPath cleared after deleting selected dir, got %q", exp.selectedPath)
	}

	// SetWorkDir closes any active CRUD state.
	exp.beginCreateFile("")
	exp.SetWorkDir("", nil)
	if exp.crud.active() {
		t.Fatal("expected SetWorkDir to close active CRUD state")
	}
}

func TestGitHistoryRelativeTimeFormatting(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		sec  int64
		want string
	}{
		{0, ""},
		{now.Add(-20 * time.Second).Unix(), "刚刚"},
		{now.Add(-5 * time.Minute).Unix(), "5分钟前"},
		{now.Add(-3 * time.Hour).Unix(), "3小时前"},
		{now.Add(-48 * time.Hour).Unix(), "2天前"},
		{time.Date(2026, 1, 2, 8, 0, 0, 0, time.UTC).Unix(), "2026-01-02"},
	}
	for _, tc := range cases {
		if got := formatRelativeCommitTimeAt(tc.sec, now); got != tc.want {
			t.Fatalf("formatRelativeCommitTimeAt(%d) = %q, want %q", tc.sec, got, tc.want)
		}
	}
}

func TestGitHistoryStateLazyPaginationAndReadOnlyDiff(t *testing.T) {
	repo := initTempGitRepo(t)
	fileA := filepath.Join(repo, "alpha.go")
	fileObs := filepath.Join(repo, "obsolete.txt")

	origA := "package demo\n\nconst A1 = 1\n\n// m1\n// m2\n// m3\n// m4\n// m5\n// m6\n// m7\n// m8\n\nconst A2 = 1\n"
	if err := os.WriteFile(fileA, []byte(origA), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileObs, []byte("to be deleted\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repo, "add", ".")
	runGitInRepo(t, repo, "commit", "-m", "first commit")

	modA := strings.Replace(origA, "const A1 = 1", "const A1 = 10", 1)
	modA = strings.Replace(modA, "const A2 = 1", "const A2 = 20", 1)
	if err := os.WriteFile(fileA, []byte(modA), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(fileObs); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repo, "add", "-A")
	runGitInRepo(t, repo, "commit", "-m", "second commit two hunks")

	var openedFiles []string
	var copiedHashes []string
	hist := NewGitHistoryState(GitHistoryCallbacks{
		OnOpenFile: func(relPath string) {
			openedFiles = append(openedFiles, relPath)
		},
		OnCopyHash: func(hash string) {
			copiedHashes = append(copiedHashes, hash)
		},
	})

	// 1. Verify SetWorkDir is strictly LAZY (does not run git log before Render).
	hist.SetWorkDir(repo, nil)
	hist.mu.Lock()
	lazyOK := hist.needsRefresh && !hist.loading && len(hist.commits) == 0
	hist.mu.Unlock()
	if !lazyOK {
		t.Fatal("expected SetWorkDir to defer git log lazily until Render")
	}

	var ctrl *StudioController
	var driver *vapp.Driver
	ctrl, driver = openHeadlessStudio(t, newFakeBridge(), nil, StudioHooks{
		RenderDiffPane: func(pal emui.EmberPalette, _ *store.ThreadMeta) {
			var onUpd func()
			if ctrl != nil {
				onUpd = ctrl.InvalidateUI
			}
			hist.Render(pal, onUpd)
		},
	})
	ctrl.PostUI(func() {
		ctrl.State().Panels.DiffOpen = true
		ctrl.State().AgentRailInitialized = true
		ctrl.State().EnabledAgentKinds = []string{"claude"}
		ctrl.State().ActiveAgentKind = "claude"
	})

	waitStudio(t, driver, func() bool {
		return studioHasText(driver, "提交历史 · 2 条") && studioHasText(driver, "第 1/2 处")
	}, "lazy history refresh loaded 2 commits and 2-hunk diff for alpha.go")

	// Strict read-only non-IME contract verification.
	if hist.diffCtrl.Text != nil || !hist.diffCtrl.Snapshot.ReadOnly || hist.diffCtrl.Snapshot.ShowCaret {
		t.Fatalf("expected strict read-only non-IME diffCtrl, got text=%v readOnly=%v showCaret=%v",
			hist.diffCtrl.Text != nil, hist.diffCtrl.Snapshot.ReadOnly, hist.diffCtrl.Snapshot.ShowCaret)
	}

	// Open-file button exists for modified alpha.go, and MUST NOT exist for deleted obsolete.txt.
	if !studioHasHit(driver, "在文件面板打开历史文件 alpha.go") {
		t.Fatal("expected open-file button for modified alpha.go")
	}
	if studioHasHit(driver, "在文件面板打开历史文件 obsolete.txt") {
		t.Fatal("expected NO open-file button for deleted obsolete.txt")
	}

	studioClickHit(t, driver, "在文件面板打开历史文件 alpha.go")
	if len(openedFiles) != 1 || openedFiles[0] != "alpha.go" {
		t.Fatalf("expected OnOpenFile(alpha.go), got %v", openedFiles)
	}

	studioClickHit(t, driver, "复制提交 Hash")
	if len(copiedHashes) != 1 || len(copiedHashes[0]) < 7 {
		t.Fatalf("expected full commit hash copied, got %v", copiedHashes)
	}

	// Hunk navigation wraps cleanly.
	studioClickHit(t, driver, "历史下一处变更")
	if !studioHasText(driver, "第 2/2 处") {
		t.Fatal("expected hunk nav to advance to 第 2/2 处")
	}
	studioClickHit(t, driver, "历史上一处变更")
	if !studioHasText(driver, "第 1/2 处") {
		t.Fatal("expected hunk nav to step back to 第 1/2 处")
	}

	// Unified / Split layout toggle.
	studioClickHit(t, driver, "历史 Diff 视图 Split")
	hist.mu.Lock()
	layoutSplit := hist.layout
	hist.mu.Unlock()
	if layoutSplit != components.CodeDiffSideBySide {
		t.Fatalf("expected Split layout, got %v", layoutSplit)
	}
	studioClickHit(t, driver, "历史 Diff 视图 Unified")
	hist.mu.Lock()
	layoutUnified := hist.layout
	hist.mu.Unlock()
	if layoutUnified != components.CodeDiffUnified {
		t.Fatalf("expected Unified layout, got %v", layoutUnified)
	}

	// Click first (older) commit and verify its commit files load.
	hist.mu.Lock()
	olderShort := hist.commits[1].ShortHash
	olderHash := hist.commits[1].Hash
	hist.mu.Unlock()
	studioClickHit(t, driver, "历史提交 "+olderShort)
	waitStudio(t, driver, func() bool {
		hist.mu.Lock()
		defer hist.mu.Unlock()
		return hist.selectedHash == olderHash && !hist.filesLoading && len(hist.commitFiles) == 2
	}, "older commit selected and its 2 initial files loaded")

	// Add a 3rd commit and verify MarkStale reloads cleanly on next Render.
	if err := os.WriteFile(filepath.Join(repo, "third.txt"), []byte("3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repo, "add", ".")
	runGitInRepo(t, repo, "commit", "-m", "third commit")
	hist.MarkStale()
	_ = driver.Paint()
	waitStudio(t, driver, func() bool {
		return studioHasText(driver, "提交历史 · 3 条")
	}, "MarkStale triggered reload of 3rd commit")

	// 2. Pagination check (>50 commits) using git fast-import into a separate temp repo.
	pagedRepo := initTempGitRepo(t)
	var stream strings.Builder
	baseUnix := time.Now().Add(-2 * time.Hour).Unix()
	for i := 1; i <= 55; i++ {
		fmt.Fprintf(&stream, "commit refs/heads/main\n")
		fmt.Fprintf(&stream, "mark :%d\n", i)
		fmt.Fprintf(&stream, "committer EmberMesh Test <test@embermesh.local> %d +0000\n", baseUnix+int64(i))
		msg := fmt.Sprintf("commit %02d", i)
		fmt.Fprintf(&stream, "data %d\n%s\n", len(msg), msg)
		if i > 1 {
			fmt.Fprintf(&stream, "from :%d\n", i-1)
		}
		body := fmt.Sprintf("v%d\n", i)
		fmt.Fprintf(&stream, "M 100644 inline count.txt\ndata %d\n%s\n", len(body), body)
	}
	cmd := exec.Command("git", "fast-import", "--quiet")
	cmd.Dir = pagedRepo
	cmd.Stdin = strings.NewReader(stream.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git fast-import failed: %v\n%s", err, string(out))
	}
	runGitInRepo(t, pagedRepo, "checkout", "-f", "main")

	hist.SetWorkDir(pagedRepo, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		hist.mu.Lock()
		defer hist.mu.Unlock()
		return len(hist.commits) == 50 && hist.hasMore && !hist.loading
	}, "first page loaded 50 commits with hasMore=true")

	hist.LoadMoreAsync(ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		hist.mu.Lock()
		defer hist.mu.Unlock()
		return len(hist.commits) == 55 && !hist.hasMore && !hist.loadingMore
	}, "LoadMoreAsync appended remaining 5 commits")
}

func TestFileViewerOutlineCachingMarkdownPreviewAndTabSync(t *testing.T) {
	projDir := t.TempDir()
	goSrc := strings.Join([]string{
		"package sample",
		"",
		"const MaxItems = 10",
		"var GlobalFlag = true",
		"type Config struct{ Name string }",
		"type Runner interface{ Run() }",
		"type Alias int",
		"func Alpha() {}",
		"func Beta() {}",
		"func Gamma() {}",
		"func (c *Config) Delta() {}",
		"func Epsilon() {}",
	}, "\n") + "\n"
	mdSrc := "# Top Title\n\nIntro paragraph.\n\n## Section Two\n\nDetails here.\n"

	files := map[string]string{
		"pkg/service.go": goSrc,
		"pkg/clean.go":   "package pkg\n\nfunc Clean() {}\n",
		"pkg/dirty.go":   "package pkg\n\nfunc Dirty() {}\n",
		"pkg2/other.go":  "package pkg2\n\nfunc Other() {}\n",
		"docs/guide.md":  mdSrc,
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

	viewer := NewFileViewerState(FileViewerCallbacks{})
	viewer.SetWorkDir(projDir)

	var ctrl *StudioController
	var driver *vapp.Driver
	ctrl, driver = openHeadlessStudio(t, newFakeBridge(), nil, StudioHooks{
		RenderDiffPane: func(pal emui.EmberPalette, _ *store.ThreadMeta) {
			var onUpd func()
			if ctrl != nil {
				onUpd = ctrl.InvalidateUI
			}
			viewer.Render(pal, onUpd)
		},
	})
	ctrl.PostUI(func() {
		ctrl.State().Panels.DiffOpen = true
		ctrl.State().AgentRailInitialized = true
		ctrl.State().EnabledAgentKinds = []string{"claude"}
		ctrl.State().ActiveAgentKind = "claude"
	})

	// 1. Open Markdown file (starts in Preview mode) -> outline button MUST be visible & clickable.
	viewer.OpenFile("docs/guide.md", 0, false, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "docs/guide.md" && !tb.loading
	}, "guide.md loaded")

	mdTab := viewer.activeTab()
	if !mdTab.markdownPreview {
		t.Fatal("expected guide.md to open in Markdown preview mode")
	}
	if !studioHasHit(driver, "代码大纲") {
		t.Fatal("expected 代码大纲 button visible in Markdown preview mode")
	}

	studioClickHit(t, driver, "代码大纲")
	if !viewer.outlineOpen {
		t.Fatal("expected outlineOpen=true after clicking 代码大纲")
	}
	if !studioHasText(driver, "大纲 · 2 个符号") {
		t.Fatal("expected Markdown outline drawer with 2 headings")
	}

	// Clicking a Markdown heading exits preview mode and reveals the target line.
	studioClickHit(t, driver, "大纲符号 Section Two:5")
	_ = driver.Pump()
	if mdTab.markdownPreview {
		t.Fatal("expected clicking Markdown outline heading to exit preview mode")
	}
	if line, _ := mdTab.code.cursorLineCol(); line != 5 {
		t.Fatalf("expected cursor jumped to line 5, got %d", line)
	}

	// 2. Open Go file with >8 symbols -> verify outline cache hit, inline filter, and symbol jump.
	viewer.OpenFile("pkg/service.go", 0, false, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "pkg/service.go" && !tb.loading
	}, "pkg/service.go loaded")

	goTab := viewer.activeTab()
	syms1 := ensureTabOutline(goTab)
	if len(syms1) != 10 {
		t.Fatalf("expected 10 Go outline symbols, got %d", len(syms1))
	}
	rev1 := goTab.outlineRev
	syms2 := ensureTabOutline(goTab)
	if &syms1[0] != &syms2[0] || goTab.outlineRev != rev1 {
		t.Fatal("expected ensureTabOutline to return cached slice without re-parsing")
	}

	// Mutating code text advances TrackEdits() revision and re-extracts symbols.
	goTab.code.doc.ReplaceRange(text.Range{Start: goTab.code.doc.RuneCount(), End: goTab.code.doc.RuneCount()}, "\nfunc Zeta() {}\n")
	syms3 := ensureTabOutline(goTab)
	if len(syms3) != 11 || goTab.outlineRev == rev1 {
		t.Fatalf("expected updated outline after edit, len=%d revSame=%v", len(syms3), goTab.outlineRev == rev1)
	}
	goTab.code.doc.SetSavePoint()

	_ = driver.Paint()
	_ = driver.Pump()
	if !studioHasHit(driver, "筛选代码大纲") {
		t.Fatal("expected outline filter input visible when symbols > 8")
	}

	// Jump to visible symbol Alpha at line 8, then filter to reveal & jump to Delta at line 11.
	studioClickHit(t, driver, "大纲符号 Alpha:8")
	_ = driver.Pump()
	if line, _ := goTab.code.cursorLineCol(); line != 8 {
		t.Fatalf("expected cursor jumped to Alpha line 8, got %d", line)
	}

	studioClickHit(t, driver, "筛选代码大纲")
	if err := driver.Type("Delta"); err != nil {
		t.Fatalf("driver.Type outline filter failed: %v", err)
	}
	_ = driver.Paint()
	_ = driver.Pump()
	studioClickHit(t, driver, "大纲符号 Delta:11")
	_ = driver.Pump()
	if line, _ := goTab.code.cursorLineCol(); line != 11 {
		t.Fatalf("expected cursor jumped to Delta line 11, got %d", line)
	}

	// Filter to unmatched text shows empty-match message; closing drawer hides it.
	viewer.outlineFilter = "NoSuchSymbolXYZ"
	_ = driver.Paint()
	if !studioHasText(driver, "无匹配符号") {
		t.Fatal("expected 无匹配符号 when outline filter matches nothing")
	}
	studioClickHit(t, driver, "关闭代码大纲")
	if viewer.outlineOpen {
		t.Fatal("expected outlineOpen=false after clicking 关闭代码大纲")
	}

	// 3. Rename & Delete tab synchronization (file + directory, clean + dirty tabs).
	viewer.OpenFile("pkg/clean.go", 0, false, ctrl.InvalidateUI)
	viewer.OpenFile("pkg/dirty.go", 0, true, ctrl.InvalidateUI)
	viewer.OpenFile("pkg2/other.go", 0, false, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		viewer.mu.Lock()
		defer viewer.mu.Unlock()
		if len(viewer.tabs) != 5 {
			return false
		}
		for _, tb := range viewer.tabs {
			if tb.loading {
				return false
			}
		}
		return true
	}, "all 5 tabs loaded")

	// Make pkg/dirty.go dirty and open a review draft + confirmClosePath targeting it.
	var dirtyTab *openFileTab
	viewer.mu.Lock()
	for _, tb := range viewer.tabs {
		if tb.relPath == "pkg/dirty.go" {
			dirtyTab = tb
		}
	}
	viewer.confirmClosePath = "pkg/dirty.go"
	viewer.mu.Unlock()
	dirtyTab.code.doc.ReplaceRange(text.Range{Start: 0, End: 0}, "// dirty edit\n")
	viewer.reviewDraft.OpenTarget(ReviewCommentTarget{RelPath: "pkg/dirty.go", StartLine: 1, EndLine: 1})

	// Single-file rename pkg/clean.go -> pkg/cleaned.go.
	viewer.NotifyPathRenamed("pkg/clean.go", "pkg/cleaned.go", false)
	// Directory rename pkg -> core (must NOT touch pkg2/other.go!).
	viewer.NotifyPathRenamed("pkg", "core", true)

	viewer.mu.Lock()
	var paths []string
	var confirmAfter string
	for _, tb := range viewer.tabs {
		paths = append(paths, tb.relPath)
		if tb.relPath == "core/service.go" && tb.outlineCached {
			t.Fatal("expected outlineCached invalidated after rename")
		}
	}
	confirmAfter = viewer.confirmClosePath
	viewer.mu.Unlock()

	joined := strings.Join(paths, ",")
	for _, want := range []string{"core/service.go", "core/cleaned.go", "core/dirty.go", "pkg2/other.go"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in open tabs after rename, got %v", want, paths)
		}
	}
	if confirmAfter != "core/dirty.go" {
		t.Fatalf("expected confirmClosePath remapped to core/dirty.go, got %q", confirmAfter)
	}
	if viewer.reviewDraft.Target.RelPath != "core/dirty.go" {
		t.Fatalf("expected reviewDraft target remapped to core/dirty.go, got %q", viewer.reviewDraft.Target.RelPath)
	}

	// Delete directory "core": clean tabs close immediately; dirty tab stays open marked externallyDeleted.
	viewer.NotifyPathDeleted("core", true, ctrl.InvalidateUI)
	_ = driver.Pump()

	viewer.mu.Lock()
	remaining := make(map[string]*openFileTab, len(viewer.tabs))
	for _, tb := range viewer.tabs {
		remaining[tb.relPath] = tb
	}
	viewer.mu.Unlock()

	if _, exists := remaining["core/service.go"]; exists {
		t.Fatal("expected clean tab core/service.go closed after directory deletion")
	}
	if _, exists := remaining["core/cleaned.go"]; exists {
		t.Fatal("expected clean tab core/cleaned.go closed after directory deletion")
	}
	if _, exists := remaining["pkg2/other.go"]; !exists {
		t.Fatal("expected unrelated tab pkg2/other.go untouched by deleting core")
	}
	dt, exists := remaining["core/dirty.go"]
	if !exists || !dt.externallyDeleted {
		t.Fatalf("expected dirty tab core/dirty.go preserved with externallyDeleted=true, exists=%v", exists)
	}

	// Switch to core/dirty.go and verify the deleted protection strip renders.
	viewer.OpenFile("core/dirty.go", 0, false, ctrl.InvalidateUI)
	_ = driver.Paint()
	if !studioHasText(driver, "文件已在磁盘上被删除") {
		t.Fatal("expected 文件已在磁盘上被删除 banner on protected dirty tab")
	}
}

func TestStudioP2FileExplorerCrudAndTabSyncE2E(t *testing.T) {
	repo := initTempGitRepo(t)
	initialFiles := map[string]string{
		"README.md": "# CRUD E2E\n",
		"clean.go":  "package demo\n\nfunc Clean() {}\n",
		"dirty.go":  "package demo\n\nfunc Dirty() {}\n",
		"notes.txt": "hello world\n",
	}
	for rel, content := range initialFiles {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGitInRepo(t, repo, "add", ".")
	runGitInRepo(t, repo, "commit", "-m", "initial commit")

	storeDir := t.TempDir()
	st, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.UpsertProject(store.Project{
		Name:          "p2-crud-e2e",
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
		Title:         "P2 CRUD thread",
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

	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})
	exp := ctrl.rightPanel.explorer
	viewer := ctrl.rightPanel.viewer

	waitStudio(t, driver, func() bool {
		return studioHasText(driver, "README.md") && studioHasHit(driver, "新建文件")
	}, "explorer loaded root files on Files tab")

	// 1. Click "新建文件", type "pkg/created.go", press Enter -> creates file on disk, auto-opens in Edit mode, shows toast.
	studioClickHit(t, driver, "新建文件")
	_ = driver.Paint()
	_ = driver.Pump()
	if err := driver.Type("pkg/created.go"); err != nil {
		t.Fatalf("driver.Type new file path failed: %v", err)
	}
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatalf("Enter to submit new file failed: %v", err)
	}

	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "pkg/created.go" && !tb.loading && tb.code.editMode
	}, "pkg/created.go created and auto-opened in Edit mode")

	if _, err := os.Stat(filepath.Join(repo, "pkg", "created.go")); err != nil {
		t.Fatalf("expected pkg/created.go on disk: %v", err)
	}
	if !ctrl.State().ToastOK || ctrl.State().ToastText != "已创建 pkg/created.go" {
		t.Fatalf("expected create toast '已创建 pkg/created.go', got ok=%v text=%q", ctrl.State().ToastOK, ctrl.State().ToastText)
	}

	// 2. Edit open file and save via Ctrl+S -> verify written to disk and dirty state clears.
	createdTab := viewer.activeTab()
	const goCode = "package pkg\n\nfunc Created() string {\n\treturn \"ok\"\n}\n"
	createdTab.code.doc.ReplaceRange(text.Range{Start: 0, End: createdTab.code.doc.RuneCount()}, goCode)
	_ = driver.Paint()
	if !viewer.HasDirtyTabs() {
		t.Fatal("expected dirty tab after editing pkg/created.go")
	}
	if err := driver.Key(gfx.Key('s'), gfx.ModifierControl); err != nil {
		t.Fatalf("Ctrl+S save failed: %v", err)
	}
	waitStudio(t, driver, func() bool {
		return !viewer.HasDirtyTabs() && ctrl.diffPanel.HasChangedFile("pkg/created.go")
	}, "Ctrl+S saved pkg/created.go and refreshed Diff")
	diskBytes, err := os.ReadFile(filepath.Join(repo, "pkg", "created.go"))
	if err != nil || string(diskBytes) != goCode {
		t.Fatalf("expected saved pkg/created.go on disk, err=%v got=%q", err, string(diskBytes))
	}

	// 3. Rename pkg/created.go -> pkg/renamed.go via explorer CRUD + Enter -> open tab seamlessly renamed + toast.
	exp.beginRename("pkg/created.go", false)
	exp.crud.inputText = "renamed.go"
	_ = driver.Paint()
	_ = driver.Pump()
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatalf("Enter to submit rename failed: %v", err)
	}
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "pkg/renamed.go" && ctrl.State().ToastText == "已重命名为 pkg/renamed.go"
	}, "pkg/created.go renamed to pkg/renamed.go and open tab synced")
	if _, err := os.Stat(filepath.Join(repo, "pkg", "renamed.go")); err != nil {
		t.Fatalf("expected pkg/renamed.go on disk: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "pkg", "created.go")); !os.IsNotExist(err) {
		t.Fatalf("expected old pkg/created.go removed, stat err=%v", err)
	}
	if renamedTab := viewer.activeTab(); renamedTab.language != "renamed.go" || renamedTab.code.language != "renamed.go" {
		t.Fatalf("expected updated syntax language 'renamed.go', got tab=%q code=%q", renamedTab.language, renamedTab.code.language)
	}

	// Also verify extension change (.txt -> .go) immediately updates text.Editor CodeOptions (e.g. LineComment "//").
	ctrl.rightPanel.OpenFile("notes.txt", 0, true, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "notes.txt" && !tb.loading
	}, "notes.txt loaded")
	notesTab := viewer.activeTab()
	components.CodeEditorToggleComment.Apply(&notesTab.code.doc)
	if notesTab.code.text() != "hello world\n" {
		t.Fatalf("expected .txt file to have empty LineComment (toggle comment should leave text unchanged), got %q", notesTab.code.text())
	}
	exp.beginRename("notes.txt", false)
	exp.crud.inputText = "notes.go"
	_ = driver.Paint()
	_ = driver.Pump()
	studioClickHit(t, driver, "确定")
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "notes.go"
	}, "notes.txt renamed to notes.go")
	components.CodeEditorToggleComment.Apply(&notesTab.code.doc)
	if !strings.HasPrefix(notesTab.code.text(), "// ") {
		t.Fatalf("expected CodeOptions updated to Go '// ' comment rule after .txt->.go rename, got %q", notesTab.code.text())
	}
	// Restore save point on notes.go so only intended tabs are dirty below.
	notesTab.code.doc.SetSavePoint()

	// 4. Delete a clean open file -> auto-closes tab; delete a dirty open file -> stays open with externallyDeleted strip.
	ctrl.rightPanel.OpenFile("clean.go", 0, false, ctrl.InvalidateUI)
	ctrl.rightPanel.OpenFile("dirty.go", 0, true, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		viewer.mu.Lock()
		defer viewer.mu.Unlock()
		var haveClean, haveDirty bool
		for _, tb := range viewer.tabs {
			if tb.relPath == "clean.go" && !tb.loading {
				haveClean = true
			}
			if tb.relPath == "dirty.go" && !tb.loading {
				haveDirty = true
			}
		}
		return haveClean && haveDirty
	}, "clean.go and dirty.go opened in viewer")

	dirtyTab := viewer.activeTab()
	if dirtyTab == nil || dirtyTab.relPath != "dirty.go" {
		t.Fatalf("expected active tab dirty.go, got %v", dirtyTab)
	}
	dirtyTab.code.doc.ReplaceRange(text.Range{Start: 0, End: 0}, "// unsaved local edit\n")
	_ = driver.Paint()

	// Delete clean.go -> tab closes automatically.
	exp.beginDelete("clean.go", false)
	_ = driver.Paint()
	_ = driver.Pump()
	studioClickHit(t, driver, "确认删除")
	waitStudio(t, driver, func() bool {
		viewer.mu.Lock()
		defer viewer.mu.Unlock()
		for _, tb := range viewer.tabs {
			if tb.relPath == "clean.go" {
				return false
			}
		}
		return ctrl.State().ToastText == "已删除 clean.go"
	}, "clean.go deleted and its open tab auto-closed")

	// Delete dirty.go -> tab stays open with externallyDeleted=true banner.
	exp.beginDelete("dirty.go", false)
	_ = driver.Paint()
	_ = driver.Pump()
	studioClickHit(t, driver, "确认删除")
	waitStudio(t, driver, func() bool {
		return viewer.isTabExternallyDeleted(dirtyTab) && studioHasText(driver, "文件已在磁盘上被删除")
	}, "dirty.go deleted on disk while keeping dirty tab protected with inline banner")
	if !ctrl.State().ToastOK || ctrl.State().ToastText != "已删除 dirty.go" {
		t.Fatalf("expected delete toast '已删除 dirty.go', got ok=%v text=%q", ctrl.State().ToastOK, ctrl.State().ToastText)
	}

	// 5. Start "新建文件夹" -> verify stale crudSeq results cannot clobber it, then dismiss cleanly via handleGlobalKey(Escape).
	studioClickHit(t, driver, "新建文件夹")
	if !exp.crud.active() || exp.crud.mode != explorerCrudNewFolder {
		t.Fatalf("expected active new-folder CRUD strip, got %+v", exp.crud)
	}
	exp.mu.Lock()
	staleSeq := exp.crudSeq - 1
	exp.pendingCrud = &explorerCrudResult{
		gen:     exp.generation,
		seq:     staleSeq,
		workDir: exp.workDir,
		mode:    explorerCrudNewFile,
		newRel:  "stale.go",
	}
	exp.mu.Unlock()
	exp.consumePendingCrud(nil)
	if !exp.crud.active() || exp.crud.mode != explorerCrudNewFolder {
		t.Fatalf("expected stale crudSeq result ignored without clobbering active strip, got %+v", exp.crud)
	}

	escRes := ctrl.handleGlobalKey(gfx.KeyEvent{Key: gfx.KeyEscape})
	if !escRes.Handled || !escRes.Repaint {
		t.Fatalf("expected handleGlobalKey(Escape) to dismiss explorer CRUD strip, got %+v", escRes)
	}
	if exp.crud.active() {
		t.Fatal("expected CRUD strip closed after Escape")
	}
}

func TestStudioP2GitHistoryToggleBrowseAndEscapeE2E(t *testing.T) {
	repo := initTempGitRepo(t)
	mainPath := filepath.Join(repo, "main.go")
	if err := os.WriteFile(mainPath, []byte("package main\n\nfunc main() { println(\"v1\") }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repo, "add", ".")
	runGitInRepo(t, repo, "commit", "-m", "commit one initial main")

	if err := os.WriteFile(mainPath, []byte("package main\n\nfunc main() { println(\"v2\") }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "second.go"), []byte("package main\n\nfunc Helper() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repo, "add", ".")
	runGitInRepo(t, repo, "commit", "-m", "commit two update main and add second")

	storeDir := t.TempDir()
	st, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.UpsertProject(store.Project{
		Name:          "p2-history-e2e",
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
		Title:         "P2 History thread",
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
		p.RightPanelTab = string(RightTabChanges)
	}); err != nil {
		t.Fatal(err)
	}

	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})
	hist := ctrl.rightPanel.history

	// 1. Start on Changes tab -> history MUST remain lazy (not loaded while showingHistory == false).
	_ = driver.Paint()
	_ = driver.Pump()
	if ctrl.rightPanel.ActiveTab() != RightTabChanges || ctrl.rightPanel.showingHistory {
		t.Fatalf("expected Changes tab with showingHistory=false, got tab=%q hist=%v",
			ctrl.rightPanel.ActiveTab(), ctrl.rightPanel.showingHistory)
	}
	hist.mu.Lock()
	lazyOK := hist.needsRefresh && !hist.loading && len(hist.commits) == 0
	hist.mu.Unlock()
	if !lazyOK {
		t.Fatal("expected GitHistoryState to stay lazy while showingHistory == false")
	}

	// 2. Click "查看提交历史" -> showingHistory=true, loads both commits.
	studioClickHit(t, driver, "查看提交历史")
	if !ctrl.rightPanel.showingHistory {
		t.Fatal("expected showingHistory=true after clicking 查看提交历史")
	}
	waitStudio(t, driver, func() bool {
		return studioHasText(driver, "提交历史 · 2 条") &&
			studioHasText(driver, "commit two update main and add second") &&
			studioHasText(driver, "commit one initial main")
	}, "commit history loaded both commits")

	// 3. Click older commit -> verify commit file list (main.go) and strict readonly DiffView.
	hist.mu.Lock()
	olderShort := hist.commits[1].ShortHash
	olderHash := hist.commits[1].Hash
	hist.mu.Unlock()

	studioClickHit(t, driver, "历史提交 "+olderShort)
	waitStudio(t, driver, func() bool {
		hist.mu.Lock()
		defer hist.mu.Unlock()
		return hist.selectedHash == olderHash && !hist.filesLoading && !hist.diffLoading &&
			len(hist.commitFiles) == 1 && hist.commitFiles[0].Path == "main.go"
	}, "older commit files and diff loaded")
	_ = driver.Paint()
	if hist.diffCtrl.Text != nil || !hist.diffCtrl.Snapshot.ReadOnly || hist.diffCtrl.Snapshot.ShowCaret {
		t.Fatalf("expected strict read-only non-IME history DiffView, got text=%v readOnly=%v showCaret=%v",
			hist.diffCtrl.Text != nil, hist.diffCtrl.Snapshot.ReadOnly, hist.diffCtrl.Snapshot.ShowCaret)
	}

	// 4. Click "在文件面板打开历史文件 main.go" -> switches to Files tab and opens main.go.
	studioClickHit(t, driver, "在文件面板打开历史文件 main.go")
	if ctrl.rightPanel.ActiveTab() != RightTabFiles {
		t.Fatalf("expected switching to Files tab, got %q", ctrl.rightPanel.ActiveTab())
	}
	waitStudio(t, driver, func() bool {
		tb := ctrl.rightPanel.viewer.activeTab()
		return tb != nil && tb.relPath == "main.go" && !tb.loading
	}, "main.go opened in FileViewer from commit history")

	// 5. Switch back to Changes tab (still in history view) -> press Escape via handleGlobalKey -> returns to live Diff!
	studioClickHit(t, driver, "右侧面板标签 变更")
	if !ctrl.rightPanel.showingHistory {
		t.Fatal("expected showingHistory preserved when switching back to Changes tab")
	}
	escRes := ctrl.handleGlobalKey(gfx.KeyEvent{Key: gfx.KeyEscape})
	if !escRes.Handled || !escRes.Repaint {
		t.Fatalf("expected handleGlobalKey(Escape) to exit history mode, got %+v", escRes)
	}
	if ctrl.rightPanel.showingHistory {
		t.Fatal("expected showingHistory=false after pressing Escape")
	}
	_ = driver.Paint()
	if !studioHasText(driver, "工作区干净，暂无未提交变更") {
		t.Fatal("expected live working Diff body restored after exiting history")
	}

	// 6. Create a 3rd commit and fire OnWorkspaceMutated -> MarkStale() causes 3rd commit to load on toggle!
	if err := os.WriteFile(filepath.Join(repo, "third.go"), []byte("package main\n\nfunc Third() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repo, "add", ".")
	runGitInRepo(t, repo, "commit", "-m", "commit three after mutation")

	ctrl.diffPanel.OnWorkspaceMutated()
	studioClickHit(t, driver, "查看提交历史")
	waitStudio(t, driver, func() bool {
		return studioHasText(driver, "提交历史 · 3 条") && studioHasText(driver, "commit three after mutation")
	}, "3rd commit appeared automatically after MarkStale()")

	// Clicking active "变更" pill while in history view returns to live Diff.
	studioClickHit(t, driver, "右侧面板标签 变更")
	if ctrl.rightPanel.showingHistory {
		t.Fatal("expected clicking active 变更 pill to exit history back to live Diff")
	}
}

func TestStudioP2CodeOutlineGoAndMarkdownJumpE2E(t *testing.T) {
	projDir := t.TempDir()
	goSrc := strings.Join([]string{
		"package service",
		"",
		"type Engine struct {",
		"\tName string",
		"}",
		"",
		"func (e *Engine) Start() error {",
		"\treturn nil",
		"}",
		"",
		"func NewEngine() *Engine {",
		"\treturn &Engine{}",
		"}",
	}, "\n") + "\n"

	mdSrc := strings.Join([]string{
		"# Intro",
		"",
		"```bash",
		"# fake comment",
		"echo hello",
		"```",
		"",
		"## Architecture",
		"",
		"Details here.",
	}, "\n") + "\n"

	if err := os.WriteFile(filepath.Join(projDir, "service.go"), []byte(goSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "guide.md"), []byte(mdSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	storeDir := t.TempDir()
	st, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.UpsertProject(store.Project{
		Name:      "p2-outline-e2e",
		Path:      projDir,
		IsGitRepo: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.UpsertThread(store.ThreadMeta{
		ProjectID:     proj.ID,
		AgentKind:     "claude",
		Title:         "P2 Outline thread",
		WorkDir:       projDir,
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

	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})
	viewer := ctrl.rightPanel.viewer

	// 1. Open service.go -> toggle "代码大纲" -> verify Go symbols appear -> click method symbol to jump to line 7.
	ctrl.rightPanel.OpenFile("service.go", 0, false, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "service.go" && !tb.loading
	}, "service.go loaded in FileViewer")

	studioClickHit(t, driver, "代码大纲")
	if !viewer.outlineOpen {
		t.Fatal("expected outline drawer open after clicking 代码大纲")
	}
	if !studioHasText(driver, "大纲 · 3 个符号") {
		t.Fatal("expected Go outline drawer with 3 symbols (Engine, Start, NewEngine)")
	}
	for _, wantHit := range []string{"大纲符号 Engine:3", "大纲符号 Start:7", "大纲符号 NewEngine:11"} {
		if !studioHasHit(driver, wantHit) {
			t.Fatalf("expected outline hit %q", wantHit)
		}
	}

	studioClickHit(t, driver, "大纲符号 Start:7")
	_ = driver.Pump()
	if line, _ := viewer.activeTab().code.cursorLineCol(); line != 7 {
		t.Fatalf("expected editor cursor jumped to Start method line 7, got %d", line)
	}

	// 2. Open guide.md (starts in Markdown Preview mode) -> outline shows Intro & Architecture, NOT '# fake comment'.
	ctrl.rightPanel.OpenFile("guide.md", 0, false, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "guide.md" && !tb.loading
	}, "guide.md loaded in FileViewer")

	mdTab := viewer.activeTab()
	if !mdTab.markdownPreview {
		t.Fatal("expected guide.md to open in Markdown Preview mode")
	}
	_ = driver.Paint()
	if !studioHasText(driver, "大纲 · 2 个符号") {
		t.Fatal("expected Markdown outline drawer with 2 real headings")
	}
	if !studioHasHit(driver, "大纲符号 Intro:1") || !studioHasHit(driver, "大纲符号 Architecture:8") {
		t.Fatal("expected Intro:1 and Architecture:8 outline hits")
	}
	if studioHasHit(driver, "大纲符号 fake comment:4") {
		t.Fatal("expected fenced code block '# fake comment' excluded from Markdown outline")
	}

	// Clicking Architecture exits Markdown Preview mode and jumps cursor to exact heading line 8.
	studioClickHit(t, driver, "大纲符号 Architecture:8")
	_ = driver.Pump()
	if mdTab.markdownPreview {
		t.Fatal("expected clicking Architecture outline symbol to exit Markdown Preview mode")
	}
	if line, _ := mdTab.code.cursorLineCol(); line != 8 {
		t.Fatalf("expected cursor jumped to Architecture heading line 8, got %d", line)
	}
}

func TestFileViewerNarrowActionBar280pxAndOutlineFilterClear(t *testing.T) {
	projDir := t.TempDir()
	goSrc := strings.Join([]string{
		"package narrow",
		"func F1() {}",
		"func F2() {}",
		"func F3() {}",
		"func F4() {}",
		"func F5() {}",
		"func F6() {}",
		"func F7() {}",
		"func F8() {}",
		"func F9() {}",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(projDir, "narrow.go"), []byte(goSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	var attached []string
	var extOpened []string
	viewer := NewFileViewerState(FileViewerCallbacks{
		OnAttachFile:    func(relPath string) { attached = append(attached, relPath) },
		OnOpenExternal:  func(relPath string, _ int) { extOpened = append(extOpened, relPath) },
		OnReviewComment: func(_ string, _ bool) {},
	})
	viewer.SetWorkDir(projDir)

	var ctrl *StudioController
	var driver *vapp.Driver
	ctrl, driver = openHeadlessStudio(t, newFakeBridge(), nil, StudioHooks{
		RenderDiffPane: func(pal emui.EmberPalette, _ *store.ThreadMeta) {
			var onUpd func()
			if ctrl != nil {
				onUpd = ctrl.InvalidateUI
			}
			ui.Column().Width(280).FillHeight().Clip().Children(func() {
				viewer.Render(pal, onUpd)
			})
		},
	})
	ctrl.PostUI(func() {
		ctrl.State().Panels.DiffOpen = true
		ctrl.State().AgentRailInitialized = true
		ctrl.State().EnabledAgentKinds = []string{"claude"}
		ctrl.State().ActiveAgentKind = "claude"
	})

	viewer.OpenFile("narrow.go", 0, false, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		tb := viewer.activeTab()
		return tb != nil && tb.relPath == "narrow.go" && !tb.loading
	}, "narrow.go loaded")
	_ = driver.Paint()
	_ = driver.Pump()

	// All 4 key action buttons must remain visible, unclipped inside 280px, and clickable.
	var firstX, maxRight float32
	for i, lbl := range []string{"代码模式 只读", "文件内查找 (Ctrl+F)", "批注当前代码", "代码大纲", "引用到对话", "外部打开"} {
		found := false
		for _, hit := range driver.Snapshot().Hits {
			if hit.Label == lbl {
				found = true
				if hit.Bounds.Width <= 0 || hit.Bounds.Height <= 0 {
					t.Fatalf("expected non-empty bounds for %q at 280px, got %+v", lbl, hit.Bounds)
				}
				if i == 0 || hit.Bounds.X < firstX {
					firstX = hit.Bounds.X
				}
				if right := hit.Bounds.X + hit.Bounds.Width; right > maxRight {
					maxRight = right
				}
				break
			}
		}
		if !found {
			t.Fatalf("expected action bar button %q visible at 280px width", lbl)
		}
	}
	if span := maxRight - firstX; span > 280 {
		t.Fatalf("expected action bar controls span <= 280px, got %.1fpx", span)
	}
	studioClickHit(t, driver, "引用到对话")
	if len(attached) != 1 || attached[0] != "narrow.go" {
		t.Fatalf("expected 引用到对话 callback fired at 280px, got %v", attached)
	}
	studioClickHit(t, driver, "外部打开")
	if len(extOpened) != 1 || extOpened[0] != "narrow.go" {
		t.Fatalf("expected 外部打开 callback fired at 280px, got %v", extOpened)
	}
	studioClickHit(t, driver, "批注当前代码")
	if !viewer.reviewDraft.Open {
		t.Fatal("expected 批注当前代码 to open review draft at 280px")
	}
	viewer.reviewDraft.Close()

	// Open outline drawer and test both the clear button and Escape clearing outlineFilter.
	studioClickHit(t, driver, "代码大纲")
	if !viewer.outlineOpen {
		t.Fatal("expected 代码大纲 drawer opened at 280px")
	}
	viewer.outlineFilter = "F9"
	_ = driver.Paint()
	_ = driver.Pump()
	if !studioHasHit(driver, "清除大纲筛选") {
		t.Fatal("expected 清除大纲筛选 button visible when outlineFilter is non-empty")
	}
	studioClickHit(t, driver, "清除大纲筛选")
	if viewer.outlineFilter != "" {
		t.Fatalf("expected outlineFilter cleared after clicking 清除大纲筛选, got %q", viewer.outlineFilter)
	}

	// Escape clears outlineFilter while leaving outlineOpen intact.
	viewer.outlineFilter = "F1"
	res := viewer.HandleShortcutKey(gfx.KeyEvent{Key: gfx.KeyEscape}, ctrl.InvalidateUI)
	if !res.Handled || !res.Repaint {
		t.Fatalf("expected Escape to handle non-empty outlineFilter, got %+v", res)
	}
	if viewer.outlineFilter != "" || !viewer.outlineOpen {
		t.Fatalf("expected outlineFilter cleared and outlineOpen kept true, filter=%q open=%v", viewer.outlineFilter, viewer.outlineOpen)
	}
}

func TestFileViewerRenameDedupAndMidLoadRenameConsistency(t *testing.T) {
	projDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projDir, "src.go"), []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "dest.go"), []byte("package b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "renamed_midload.go"), []byte("package midload\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	viewer := NewFileViewerState(FileViewerCallbacks{})
	viewer.SetWorkDir(projDir)

	var ctrl *StudioController
	var driver *vapp.Driver
	ctrl, driver = openHeadlessStudio(t, newFakeBridge(), nil, StudioHooks{
		RenderDiffPane: func(pal emui.EmberPalette, _ *store.ThreadMeta) {
			var onUpd func()
			if ctrl != nil {
				onUpd = ctrl.InvalidateUI
			}
			viewer.Render(pal, onUpd)
		},
	})
	ctrl.PostUI(func() {
		ctrl.State().Panels.DiffOpen = true
		ctrl.State().AgentRailInitialized = true
		ctrl.State().EnabledAgentKinds = []string{"claude"}
		ctrl.State().ActiveAgentKind = "claude"
	})

	// 1. Duplicate clean ghost tab at destination path is removed on NotifyPathRenamed,
	//    and externallyDeleted on the renamed tab is cleared.
	viewer.OpenFile("src.go", 0, false, ctrl.InvalidateUI)
	viewer.OpenFile("dest.go", 0, false, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		viewer.mu.Lock()
		defer viewer.mu.Unlock()
		return len(viewer.tabs) == 2 && !viewer.tabs[0].loading && !viewer.tabs[1].loading
	}, "src.go and dest.go tabs loaded")

	viewer.mu.Lock()
	viewer.tabs[0].externallyDeleted = true
	viewer.tabs[1].externallyDeleted = true
	viewer.activeIdx = 1 // Ghost dest.go was active.
	viewer.mu.Unlock()

	viewer.NotifyPathRenamed("src.go", "dest.go", false)

	viewer.mu.Lock()
	tabCount := len(viewer.tabs)
	activeIdx := viewer.activeIdx
	var onlyPath string
	var stillDeleted bool
	if tabCount == 1 {
		onlyPath = viewer.tabs[0].relPath
		stillDeleted = viewer.tabs[0].externallyDeleted
	}
	viewer.mu.Unlock()
	if tabCount != 1 || activeIdx != 0 || onlyPath != "dest.go" || stillDeleted {
		t.Fatalf("expected single live dest.go tab after rename dedup, count=%d activeIdx=%d path=%q deleted=%v",
			tabCount, activeIdx, onlyPath, stillDeleted)
	}

	// 2. Mid-load rename consistency: loadFileWorker reading an old path after tab.relPath changed
	//    re-launches loading from the updated relPath instead of storing a stale error payload.
	viewer.mu.Lock()
	midTab := &openFileTab{
		relPath: "renamed_midload.go",
		name:    "renamed_midload.go",
		loading: true,
	}
	viewer.tabs = append(viewer.tabs, midTab)
	gen := viewer.generation
	viewer.mu.Unlock()

	go viewer.loadFileWorker(projDir, gen, midTab, "old_missing_name.go", 0, false, false, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool {
		viewer.mu.Lock()
		loading := midTab.loading
		viewer.mu.Unlock()
		return !loading
	}, "mid-load renamed tab finished retrying from renamed_midload.go")

	if midTab.errText != "" || !strings.Contains(midTab.code.text(), "package midload") {
		t.Fatalf("expected mid-load rename retry to succeed, err=%q text=%q", midTab.errText, midTab.code.text())
	}
}

func TestCrudCancelClearsStickyErrAndInspectorWorkspaceResetsHistoryAndDecorations(t *testing.T) {
	// 1. Cancelling a failed CRUD strip via Escape or "取消" clears f.errText immediately.
	projDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projDir, "dup.go"), []byte("package dup\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	exp := NewFileExplorerState(FileExplorerCallbacks{})

	var ctrl *StudioController
	var driver *vapp.Driver
	ctrl, driver = openHeadlessStudio(t, newFakeBridge(), nil, StudioHooks{
		RenderDiffPane: func(pal emui.EmberPalette, _ *store.ThreadMeta) {
			var onUpd func()
			if ctrl != nil {
				onUpd = ctrl.InvalidateUI
			}
			exp.Render(pal, nil, onUpd)
		},
	})
	ctrl.PostUI(func() {
		ctrl.State().Panels.DiffOpen = true
		ctrl.State().AgentRailInitialized = true
		ctrl.State().EnabledAgentKinds = []string{"claude"}
		ctrl.State().ActiveAgentKind = "claude"
	})
	exp.SetWorkDir(projDir, ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool { return studioHasText(driver, "dup.go") }, "explorer loaded dup.go")

	// Trigger duplicate error and dismiss via Escape.
	exp.beginCreateFile("")
	exp.crud.inputText = "dup.go"
	exp.submitCrud(ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool { return studioHasText(driver, "目标已存在") }, "duplicate error surfaced")
	if !exp.HandleEscape() {
		t.Fatal("expected HandleEscape to close active CRUD strip")
	}
	exp.mu.Lock()
	errAfterEsc := exp.errText
	exp.mu.Unlock()
	if errAfterEsc != "" {
		t.Fatalf("expected f.errText cleared on Escape, got %q", errAfterEsc)
	}

	// Trigger duplicate error again and dismiss via clicking "取消".
	exp.beginCreateFile("")
	exp.crud.inputText = "dup.go"
	exp.submitCrud(ctrl.InvalidateUI)
	waitStudio(t, driver, func() bool { return studioHasText(driver, "目标已存在") }, "duplicate error surfaced again")
	studioClickHit(t, driver, "取消")
	exp.mu.Lock()
	errAfterCancel := exp.errText
	exp.mu.Unlock()
	if errAfterCancel != "" {
		t.Fatalf("expected f.errText cleared on 取消 click, got %q", errAfterCancel)
	}

	// 2. RightInspectorState.SetWorkspace resets showingHistory on WorkDir change.
	repoA := initTempGitRepo(t)
	if err := os.WriteFile(filepath.Join(repoA, "a.go"), []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitInRepo(t, repoA, "add", ".")
	runGitInRepo(t, repoA, "commit", "-m", "init repoA")
	runGitInRepo(t, repoA, "tag", "v1.0.0")
	repoB := t.TempDir()

	insp := NewRightInspectorState(NewDiffPanelState(), RightTabChanges, RightInspectorCallbacks{})
	t.Cleanup(insp.Close)
	insp.SetWorkspace(RightWorkspaceContext{WorkDir: repoA}, nil)
	insp.showingHistory = true
	insp.SetWorkspace(RightWorkspaceContext{WorkDir: repoA}, nil)
	if !insp.showingHistory {
		t.Fatal("expected showingHistory preserved when SetWorkspace called with same WorkDir")
	}
	insp.SetWorkspace(RightWorkspaceContext{WorkDir: repoB}, nil)
	if insp.showingHistory {
		t.Fatal("expected showingHistory reset to false when switching to a different WorkDir")
	}

	// 3. GitHistoryState renders commit Decorations badge (e.g. HEAD -> main, tag: v1.0.0).
	hist := NewGitHistoryState(GitHistoryCallbacks{})
	hist.SetWorkDir(repoA, nil)
	var ctrlH *StudioController
	var driverH *vapp.Driver
	ctrlH, driverH = openHeadlessStudio(t, newFakeBridge(), nil, StudioHooks{
		RenderDiffPane: func(pal emui.EmberPalette, _ *store.ThreadMeta) {
			var onUpd func()
			if ctrlH != nil {
				onUpd = ctrlH.InvalidateUI
			}
			hist.Render(pal, onUpd)
		},
	})
	ctrlH.PostUI(func() {
		ctrlH.State().Panels.DiffOpen = true
		ctrlH.State().AgentRailInitialized = true
		ctrlH.State().EnabledAgentKinds = []string{"claude"}
		ctrlH.State().ActiveAgentKind = "claude"
	})
	waitStudio(t, driverH, func() bool {
		return studioHasText(driverH, "提交历史 · 1 条") && studioHasText(driverH, "HEAD")
	}, "commit Decorations badge rendered in selected commit detail bar")
}
