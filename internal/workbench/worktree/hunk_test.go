package worktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"embermesh/internal/workbench/store"
)

func TestRevertWorkingHunkPreservesSiblingHunkAndPreflights(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)

	// Build a 25-line file so changes near line 2 and line 23 form two distinct unified diff hunks.
	var origLines []string
	for i := 1; i <= 25; i++ {
		origLines = append(origLines, "line "+string(rune('A'+i-1)))
	}
	appFile := filepath.Join(repo, "app.txt")
	if err := os.WriteFile(appFile, []byte(strings.Join(origLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "add", "app.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "commit", "-m", "add app.txt"); err != nil {
		t.Fatal(err)
	}

	// Modify hunk 0 (line 2) and hunk 1 (line 23).
	modLines := append([]string(nil), origLines...)
	modLines[1] = "line B MODIFIED HUNK 0"
	modLines[22] = "line W MODIFIED HUNK 1"
	if err := os.WriteFile(appFile, []byte(strings.Join(modLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Revert ONLY hunk 0 -> line 2 returns to original, line 23 stays modified!
	if err := RevertWorkingHunk(ctx, repo, "app.txt", 0); err != nil {
		t.Fatalf("RevertWorkingHunk(0) failed: %v", err)
	}
	afterRaw, err := os.ReadFile(appFile)
	if err != nil {
		t.Fatal(err)
	}
	after := strings.ReplaceAll(string(afterRaw), "\r\n", "\n")
	if strings.Contains(after, "MODIFIED HUNK 0") {
		t.Fatalf("hunk 0 was not reverted:\n%s", after)
	}
	if !strings.Contains(after, "line B\n") {
		t.Fatalf("original line B not restored:\n%s", after)
	}
	if !strings.Contains(after, "line W MODIFIED HUNK 1") {
		t.Fatalf("sibling hunk 1 was unexpectedly altered:\n%s", after)
	}

	// Out-of-range hunk index returns clean error.
	if err := RevertWorkingHunk(ctx, repo, "app.txt", 5); err == nil {
		t.Fatal("expected error for out-of-range hunk index")
	}
}

func TestQuickGitCommitAndMergeBack(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)
	proj, err := CreateOrImportProject(false, "myrepo", repo, false, "")
	if err != nil {
		t.Fatal(err)
	}

	wtDir, workBranch, err := MaterializeWorkspace(ctx, proj, "thr_qgit", "quick-git", "main", store.WorkspaceModeWorktree, "", t.TempDir())
	if err != nil {
		t.Fatalf("MaterializeWorkspace: %v", err)
	}
	defer func() { _ = RemoveWorktree(ctx, repo, wtDir, true) }()

	// Edit a file inside the worktree and commit via QuickGitCommit.
	if err := os.WriteFile(filepath.Join(wtDir, "feature.txt"), []byte("quick commit content\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := QuickGitCommit(ctx, wtDir, "feat: add feature.txt"); err != nil {
		t.Fatalf("QuickGitCommit: %v", err)
	}

	// Merge workBranch back into main inside repo.
	if err := QuickGitMergeBack(ctx, repo, workBranch, "main"); err != nil {
		t.Fatalf("QuickGitMergeBack: %v", err)
	}

	merged, err := os.ReadFile(filepath.Join(repo, "feature.txt"))
	if err != nil || !strings.Contains(string(merged), "quick commit content") {
		t.Fatalf("expected merged feature.txt in base repo, got err=%v content=%q", err, string(merged))
	}
}

func TestComputeDiffSummaryUnicodeNoDuplicateEntries(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)

	cnFile := filepath.Join(repo, "中文目录", "测试文件.txt")
	if err := os.MkdirAll(filepath.Dir(cnFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cnFile, []byte("第一行\n第二行\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "add", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "commit", "-m", "add unicode file"); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(cnFile, []byte("第一行\n第二行修改\n第三行\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	files, err := ComputeDiffSummary(ctx, repo, "main", DiffModeWorking)
	if err != nil {
		t.Fatalf("ComputeDiffSummary: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("expected exactly 1 unicode diff entry, got %d: %+v", len(files), files)
	}
	if files[0].Path != "中文目录/测试文件.txt" || files[0].Added != 2 || files[0].Deleted != 1 {
		t.Fatalf("unexpected unicode summary: %+v", files[0])
	}
}

func TestRevertWorkingHunkByLinesAcrossMergedGitHunks(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)

	var origLines []string
	for i := 1; i <= 25; i++ {
		origLines = append(origLines, "line "+string(rune('A'+i-1)))
	}
	appFile := filepath.Join(repo, "app.txt")
	if err := os.WriteFile(appFile, []byte(strings.Join(origLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "add", "app.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "commit", "-m", "add app.txt"); err != nil {
		t.Fatal(err)
	}

	// Lines 2 and 5 are <= 6 lines apart so git --unified=3 merges them into ONE git hunk,
	// whereas Viva's line diff treats lines 2, 5, and 22 as 3 separate UI hunks.
	modLines := append([]string(nil), origLines...)
	modLines[1] = "line B MOD"
	modLines[4] = "line E MOD"
	modLines[21] = "line V MOD"
	if err := os.WriteFile(appFile, []byte(strings.Join(modLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Revert ONLY line 2 inside the merged git hunk: line 2 must revert to "line B"
	//    while its sibling line 5 inside the SAME git hunk stays "line E MOD"!
	if err := RevertWorkingHunkByLines(ctx, repo, "app.txt", 2, 2); err != nil {
		t.Fatalf("RevertWorkingHunkByLines(2,2) failed: %v", err)
	}
	midRaw, err := os.ReadFile(appFile)
	if err != nil {
		t.Fatal(err)
	}
	mid := strings.ReplaceAll(string(midRaw), "\r\n", "\n")
	if strings.Contains(mid, "line B MOD") || !strings.Contains(mid, "line B\n") {
		t.Fatalf("line 2 was not reverted:\n%s", mid)
	}
	if !strings.Contains(mid, "line E MOD") {
		t.Fatalf("sibling line 5 in the same merged git hunk was erroneously reverted:\n%s", mid)
	}
	if !strings.Contains(mid, "line V MOD") {
		t.Fatalf("line 22 was unexpectedly altered:\n%s", mid)
	}

	// 2. Revert only the UI hunk covering right-side line 22; line 5 must still remain modified.
	if err := RevertWorkingHunkByLines(ctx, repo, "app.txt", 22, 22); err != nil {
		t.Fatalf("RevertWorkingHunkByLines(22,22) failed: %v", err)
	}
	afterRaw, err := os.ReadFile(appFile)
	if err != nil {
		t.Fatal(err)
	}
	after := strings.ReplaceAll(string(afterRaw), "\r\n", "\n")
	if strings.Contains(after, "line V MOD") || !strings.Contains(after, "line V\n") {
		t.Fatalf("line 22 was not reverted:\n%s", after)
	}
	if !strings.Contains(after, "line E MOD") || !strings.Contains(after, "line B\n") {
		t.Fatalf("unexpected state after reverting line 22:\n%s", after)
	}
}

func TestQuickGitMergeBackAbortsOnConflictAndRestoresBranch(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "conflict.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _ = runGit(ctx, repo, "add", "conflict.txt")
	_, _ = runGit(ctx, repo, "commit", "-m", "base conflict.txt")

	_, _ = runGit(ctx, repo, "checkout", "-b", "feat/work")
	if err := os.WriteFile(filepath.Join(repo, "conflict.txt"), []byte("from-work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _ = runGit(ctx, repo, "commit", "-am", "work edit")

	_, _ = runGit(ctx, repo, "checkout", "main")
	if err := os.WriteFile(filepath.Join(repo, "conflict.txt"), []byte("from-main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _ = runGit(ctx, repo, "commit", "-am", "main edit")

	_, _ = runGit(ctx, repo, "checkout", "-b", "other-branch")
	if err := QuickGitMergeBack(ctx, repo, "feat/work", "main"); err == nil {
		t.Fatal("expected merge conflict error")
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "MERGE_HEAD")); !os.IsNotExist(err) {
		t.Fatalf("expected MERGE_HEAD to be aborted, stat err=%v", err)
	}
	curBranch, err := runGit(ctx, repo, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil || strings.TrimSpace(curBranch) != "other-branch" {
		t.Fatalf("expected repo restored to other-branch, got %q (err=%v)", strings.TrimSpace(curBranch), err)
	}
}

func TestRevertWorkingHunkByLinesWithLineShiftOffsets(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)

	var origLines []string
	for i := 1; i <= 25; i++ {
		origLines = append(origLines, "line "+string(rune('A'+i-1)))
	}
	appFile := filepath.Join(repo, "shift.txt")
	if err := os.WriteFile(appFile, []byte(strings.Join(origLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "add", "shift.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "commit", "-m", "add shift.txt"); err != nil {
		t.Fatal(err)
	}

	// (a) Top hunk adds +5 lines (kept); bottom hunk modifies line 21 (right-side line 26).
	modA := append([]string{"add1", "add2", "add3", "add4", "add5"}, origLines...)
	modA[25] = "line U MODIFIED"
	if err := os.WriteFile(appFile, []byte(strings.Join(modA, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RevertWorkingHunkByLines(ctx, repo, "shift.txt", 26, 26); err != nil {
		t.Fatalf("cross-hunk shifted RevertWorkingHunkByLines(26,26) failed: %v", err)
	}
	afterA, _ := os.ReadFile(appFile)
	textA := strings.ReplaceAll(string(afterA), "\r\n", "\n")
	if !strings.HasPrefix(textA, "add1\nadd2\nadd3\nadd4\nadd5\n") || strings.Contains(textA, "line U MODIFIED") || !strings.Contains(textA, "line U\n") {
		t.Fatalf("scenario (a) unexpected content:\n%s", textA)
	}

	// Reset file to HEAD for scenario (b): same merged git hunk where Run 1 adds +3 lines
	// and Run 2 (1-2 context lines later) modifies + deletes lines.
	if _, err := runGit(ctx, repo, "checkout", "--", "shift.txt"); err != nil {
		t.Fatal(err)
	}
	var modB []string
	modB = append(modB, origLines[:2]...)             // lines 1-2: A, B
	modB = append(modB, "run1-a", "run1-b", "run1-c") // lines 3-5 (+3 added)
	modB = append(modB, origLines[2], origLines[3])   // lines 6-7: C, D (2 context lines)
	modB = append(modB, "line E MODIFIED")            // line 8 (replaces E and deletes F)
	modB = append(modB, origLines[6:]...)             // lines 9..: G..
	if err := os.WriteFile(appFile, []byte(strings.Join(modB, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RevertWorkingHunkByLines(ctx, repo, "shift.txt", 8, 8); err != nil {
		t.Fatalf("same-hunk shifted RevertWorkingHunkByLines(8,8) failed: %v", err)
	}
	afterB, _ := os.ReadFile(appFile)
	textB := strings.ReplaceAll(string(afterB), "\r\n", "\n")
	if !strings.Contains(textB, "run1-a\nrun1-b\nrun1-c\n") {
		t.Fatalf("scenario (b) lost Run 1 additions:\n%s", textB)
	}
	if strings.Contains(textB, "line E MODIFIED") || !strings.Contains(textB, "line E\nline F\n") {
		t.Fatalf("scenario (b) did not revert Run 2:\n%s", textB)
	}
}
