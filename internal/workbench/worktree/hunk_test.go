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
