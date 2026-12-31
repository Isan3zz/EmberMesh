package worktree

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func initUnbornTestRepo(t *testing.T) string {
	t.Helper()
	root := filepath.Join(cleanTempDir(t), "unborn")
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "test@embermesh.local"},
		{"config", "user.name", "EmberMesh Test"},
	} {
		if _, err := runGit(ctx, root, args...); err != nil {
			t.Fatalf("git %v failed: %v", args, err)
		}
	}
	return root
}

func findSummary(files []DiffFileSummary, relPath string) (DiffFileSummary, bool) {
	for _, f := range files {
		if f.Path == relPath {
			return f, true
		}
	}
	return DiffFileSummary{}, false
}

func TestStageUnstageDiscardAndStagedDiff(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)

	// 1. Modify tracked file -> working shows Unstaged=true, Staged=false.
	mainPath := filepath.Join(repo, "main.go")
	stagedBody := "package main\n\nfunc main() { println(\"v1-staged\") }\n"
	if err := os.WriteFile(mainPath, []byte(stagedBody), 0o600); err != nil {
		t.Fatal(err)
	}
	working1, err := ComputeDiffSummary(ctx, repo, "main", DiffModeWorking)
	if err != nil {
		t.Fatalf("ComputeDiffSummary working failed: %v", err)
	}
	m1, ok := findSummary(working1, "main.go")
	if !ok || m1.Staged || !m1.Unstaged || m1.Status != "M" {
		t.Fatalf("expected unstaged modified main.go, got %+v (ok=%v)", m1, ok)
	}

	// Stage main.go -> working shows Staged=true, Unstaged=false; staged mode includes it.
	if err := StageFile(ctx, repo, "main.go"); err != nil {
		t.Fatalf("StageFile main.go failed: %v", err)
	}
	working2, err := ComputeDiffSummary(ctx, repo, "main", DiffModeWorking)
	if err != nil {
		t.Fatal(err)
	}
	m2, ok := findSummary(working2, "main.go")
	if !ok || !m2.Staged || m2.Unstaged {
		t.Fatalf("expected staged-only main.go, got %+v", m2)
	}

	// Modify main.go again on disk -> porcelain MM -> Staged=true AND Unstaged=true.
	// LoadFileDiff(DiffModeStaged) must show HEAD vs staged index (v1-staged), NOT v2-disk!
	diskBody := "package main\n\nfunc main() { println(\"v2-disk\") }\n"
	if err := os.WriteFile(mainPath, []byte(diskBody), 0o600); err != nil {
		t.Fatal(err)
	}
	working3, err := ComputeDiffSummary(ctx, repo, "main", DiffModeWorking)
	if err != nil {
		t.Fatal(err)
	}
	m3, ok := findSummary(working3, "main.go")
	if !ok || !m3.Staged || !m3.Unstaged {
		t.Fatalf("expected partially staged (MM) main.go Staged=true Unstaged=true, got %+v", m3)
	}
	stagedOnly, err := ComputeDiffSummary(ctx, repo, "main", DiffModeStaged)
	if err != nil {
		t.Fatal(err)
	}
	ms, ok := findSummary(stagedOnly, "main.go")
	if !ok || !ms.Staged || ms.Unstaged || ms.Status != "M" || ms.Added == 0 {
		t.Fatalf("unexpected DiffModeStaged summary for main.go: %+v", ms)
	}
	stagedContent, err := LoadFileDiff(ctx, repo, "main", "main.go", DiffModeStaged)
	if err != nil {
		t.Fatalf("LoadFileDiff staged failed: %v", err)
	}
	if !strings.Contains(stagedContent.LeftText, "func main() {}") ||
		!strings.Contains(stagedContent.RightText, "v1-staged") ||
		strings.Contains(stagedContent.RightText, "v2-disk") {
		t.Fatalf("unexpected staged FileDiffContent: %+v", stagedContent)
	}

	// Unstage main.go -> Staged=false, Unstaged=true, disk keeps v2-disk.
	if err := UnstageFile(ctx, repo, "main.go"); err != nil {
		t.Fatalf("UnstageFile main.go failed: %v", err)
	}
	stagedAfterUnstage, err := ComputeDiffSummary(ctx, repo, "main", DiffModeStaged)
	if err != nil || len(stagedAfterUnstage) != 0 {
		t.Fatalf("expected empty staged summary after unstage, got err=%v files=%+v", err, stagedAfterUnstage)
	}
	rawDisk, err := os.ReadFile(mainPath)
	if err != nil || string(rawDisk) != diskBody {
		t.Fatalf("UnstageFile should preserve disk content, got %q err=%v", string(rawDisk), err)
	}

	// Discard tracked modified file restores HEAD cleanly.
	if err := DiscardFile(ctx, repo, "main.go", "M"); err != nil {
		t.Fatalf("DiscardFile main.go failed: %v", err)
	}
	restored, err := os.ReadFile(mainPath)
	if err != nil || normalizeLineEndings(string(restored)) != "package main\n\nfunc main() {}\n" {
		t.Fatalf("expected main.go restored to HEAD, got %q err=%v", string(restored), err)
	}

	// 2. Untracked file ("?") -> Staged=false, Unstaged=true; DiscardFile deletes it.
	untrackedPath := filepath.Join(repo, "scratch.txt")
	if err := os.WriteFile(untrackedPath, []byte("temp\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	workingU, err := ComputeDiffSummary(ctx, repo, "main", DiffModeWorking)
	if err != nil {
		t.Fatal(err)
	}
	mu, ok := findSummary(workingU, "scratch.txt")
	if !ok || mu.Status != "?" || mu.Staged || !mu.Unstaged {
		t.Fatalf("expected untracked summary Staged=false Unstaged=true, got %+v", mu)
	}
	if err := DiscardFile(ctx, repo, "scratch.txt", "?"); err != nil {
		t.Fatalf("DiscardFile untracked failed: %v", err)
	}
	if _, err := os.Stat(untrackedPath); !os.IsNotExist(err) {
		t.Fatalf("expected scratch.txt removed, stat err=%v", err)
	}

	// Refuse discarding a directory.
	subDir := filepath.Join(repo, "subdir")
	if err := os.MkdirAll(subDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := DiscardFile(ctx, repo, "subdir", "?"); err == nil {
		t.Fatal("expected DiscardFile on directory to fail")
	}

	// 3. Newly staged file ("A", not in HEAD) -> DiscardFile unstages and deletes from disk.
	addedPath := filepath.Join(repo, "added.go")
	if err := os.WriteFile(addedPath, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := StageFile(ctx, repo, "added.go"); err != nil {
		t.Fatal(err)
	}
	if err := DiscardFile(ctx, repo, "added.go", "A"); err != nil {
		t.Fatalf("DiscardFile newly staged file failed: %v", err)
	}
	if _, err := os.Stat(addedPath); !os.IsNotExist(err) {
		t.Fatalf("expected newly staged added.go removed on discard, stat err=%v", err)
	}
	stagedCheck, err := ComputeDiffSummary(ctx, repo, "main", DiffModeStaged)
	if err != nil || len(stagedCheck) != 0 {
		t.Fatalf("expected staged index clean after discarding newly staged file, got %+v err=%v", stagedCheck, err)
	}

	// 4. Staged deletion ("D") -> LoadFileDiff(DiffModeStaged) has LeftText and empty RightText;
	//    DiscardFile restores file from HEAD.
	if err := os.Remove(mainPath); err != nil {
		t.Fatal(err)
	}
	if err := StageFile(ctx, repo, "main.go"); err != nil {
		t.Fatalf("StageFile deletion failed: %v", err)
	}
	stagedDel, err := ComputeDiffSummary(ctx, repo, "main", DiffModeStaged)
	if err != nil {
		t.Fatal(err)
	}
	md, ok := findSummary(stagedDel, "main.go")
	if !ok || md.Status != "D" || !md.Staged || md.Unstaged {
		t.Fatalf("expected staged deletion D, got %+v", md)
	}
	delDiff, err := LoadFileDiff(ctx, repo, "main", "main.go", DiffModeStaged)
	if err != nil {
		t.Fatalf("LoadFileDiff staged deletion failed: %v", err)
	}
	if !strings.Contains(delDiff.LeftText, "package main") || delDiff.RightText != "" {
		t.Fatalf("unexpected staged deletion diff content: %+v", delDiff)
	}
	if err := DiscardFile(ctx, repo, "main.go", "D"); err != nil {
		t.Fatalf("DiscardFile staged deletion failed: %v", err)
	}
	if _, err := os.Stat(mainPath); err != nil {
		t.Fatalf("expected main.go restored after discarding deletion, err=%v", err)
	}
}

func TestUnbornHEADStageUnstageDiffAndCommitStaged(t *testing.T) {
	ctx := context.Background()
	repo := initUnbornTestRepo(t)

	if err := os.WriteFile(filepath.Join(repo, "first.go"), []byte("package main\n\nfunc init() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "second.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := StageFile(ctx, repo, "first.go"); err != nil {
		t.Fatalf("StageFile on unborn HEAD failed: %v", err)
	}

	staged, err := ComputeDiffSummary(ctx, repo, "main", DiffModeStaged)
	if err != nil {
		t.Fatalf("ComputeDiffSummary staged on unborn HEAD failed: %v", err)
	}
	if len(staged) != 1 || staged[0].Path != "first.go" || staged[0].Status != "A" || !staged[0].Staged || staged[0].Unstaged || staged[0].Added != 3 {
		t.Fatalf("unexpected unborn staged summary: %+v", staged)
	}

	diffContent, err := LoadFileDiff(ctx, repo, "main", "first.go", DiffModeStaged)
	if err != nil {
		t.Fatalf("LoadFileDiff staged on unborn HEAD failed: %v", err)
	}
	if diffContent.LeftText != "" || !strings.Contains(diffContent.RightText, "func init() {}") {
		t.Fatalf("unexpected unborn staged FileDiffContent: %+v", diffContent)
	}

	// Unstage on unborn HEAD must use `git rm --cached` and keep disk file intact.
	if err := UnstageFile(ctx, repo, "first.go"); err != nil {
		t.Fatalf("UnstageFile on unborn HEAD failed: %v", err)
	}
	stagedAfter, err := ComputeDiffSummary(ctx, repo, "main", DiffModeStaged)
	if err != nil || len(stagedAfter) != 0 {
		t.Fatalf("expected 0 staged files after unborn unstage, got %+v err=%v", stagedAfter, err)
	}
	if _, err := os.Stat(filepath.Join(repo, "first.go")); err != nil {
		t.Fatalf("expected first.go preserved on disk after unstage, err=%v", err)
	}

	// Re-stage first.go and commit ONLY staged changes via QuickGitCommitStaged.
	if err := StageFile(ctx, repo, "first.go"); err != nil {
		t.Fatal(err)
	}
	if err := QuickGitCommitStaged(ctx, repo, "initial commit"); err != nil {
		t.Fatalf("QuickGitCommitStaged on unborn HEAD failed: %v", err)
	}

	// second.go must remain untracked!
	remaining, err := ComputeDiffSummary(ctx, repo, "main", DiffModeWorking)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 1 || remaining[0].Path != "second.go" || remaining[0].Status != "?" {
		t.Fatalf("expected only second.go remaining untracked, got %+v", remaining)
	}
}

func TestQuickGitCommitStagedValidationAndIsolation(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)

	// Empty message rejected.
	if err := QuickGitCommitStaged(ctx, repo, "   "); err == nil || !strings.Contains(err.Error(), "提交说明不能为空") {
		t.Fatalf("expected empty message error, got %v", err)
	}

	// Modify main.go (unstaged) and add untracked note.txt -> nothing staged yet.
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc main() { println(1) }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "note.txt"), []byte("draft\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := QuickGitCommitStaged(ctx, repo, "should fail"); err == nil || !strings.Contains(err.Error(), "暂无已暂存的变更可提交") {
		t.Fatalf("expected no-staged-changes error, got %v", err)
	}

	// Stage ONLY note.txt and commit -> main.go must stay unstaged and NOT committed.
	if err := StageFile(ctx, repo, "note.txt"); err != nil {
		t.Fatal(err)
	}
	if err := QuickGitCommitStaged(ctx, repo, "add note only"); err != nil {
		t.Fatalf("QuickGitCommitStaged failed: %v", err)
	}

	working, err := ComputeDiffSummary(ctx, repo, "main", DiffModeWorking)
	if err != nil {
		t.Fatal(err)
	}
	if len(working) != 1 || working[0].Path != "main.go" || working[0].Staged || !working[0].Unstaged {
		t.Fatalf("expected main.go untouched as unstaged after staged commit, got %+v", working)
	}
	headFiles, err := runGit(ctx, repo, "show", "--name-only", "--format=", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(headFiles) != "note.txt" {
		t.Fatalf("expected HEAD commit to contain only note.txt, got %q", headFiles)
	}
}

func TestGitActionsRejectProtectedAndEscapingPaths(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)

	forbidden := []string{
		"",
		".",
		"..",
		"../outside.txt",
		".git",
		".git/config",
		".git/hooks/pre-commit",
		"/etc/passwd",
		"bad\x00path.go",
	}
	for _, p := range forbidden {
		if err := StageFile(ctx, repo, p); err == nil {
			t.Errorf("StageFile(%q): expected error", p)
		}
		if err := UnstageFile(ctx, repo, p); err == nil {
			t.Errorf("UnstageFile(%q): expected error", p)
		}
		if err := DiscardFile(ctx, repo, p, "M"); err == nil {
			t.Errorf("DiscardFile(%q): expected error", p)
		}
	}
}

func TestDiffModeStagedBinaryAndTooLarge(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)

	binPath := filepath.Join(repo, "img.bin")
	if err := os.WriteFile(binPath, []byte{0x89, 'P', 'N', 'G', 0x00, 0x01}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := StageFile(ctx, repo, "img.bin"); err != nil {
		t.Fatal(err)
	}
	binDiff, err := LoadFileDiff(ctx, repo, "main", "img.bin", DiffModeStaged)
	if err != nil || !binDiff.Binary {
		t.Fatalf("expected staged binary diff Binary=true, got err=%v res=%+v", err, binDiff)
	}

	bigPath := filepath.Join(repo, "big.txt")
	if err := os.WriteFile(bigPath, bytes.Repeat([]byte("a"), MaxDiffFileBytes+64), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := StageFile(ctx, repo, "big.txt"); err != nil {
		t.Fatal(err)
	}
	bigDiff, err := LoadFileDiff(ctx, repo, "main", "big.txt", DiffModeStaged)
	if err != nil || !bigDiff.TooLarge {
		t.Fatalf("expected staged huge blob TooLarge=true, got err=%v res=%+v", err, bigDiff)
	}
}

func TestDiffModeLastTurnAndFilterDiffSummaries(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)

	if err := os.MkdirAll(filepath.Join(repo, "pkg"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc main() { println(2) }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "pkg", "a.go"), []byte("package pkg\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "pkg", "b.go"), []byte("package pkg\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	working, err := ComputeDiffSummary(ctx, repo, "main", DiffModeWorking)
	if err != nil {
		t.Fatal(err)
	}
	lastTurn, err := ComputeDiffSummary(ctx, repo, "main", DiffModeLastTurn)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(working, lastTurn) {
		t.Fatalf("expected DiffModeLastTurn to match DiffModeWorking summary:\nworking=%+v\nlastTurn=%+v", working, lastTurn)
	}

	// LoadFileDiff in DiffModeLastTurn also works identically to working mode.
	ltContent, err := LoadFileDiff(ctx, repo, "main", "main.go", DiffModeLastTurn)
	if err != nil || !strings.Contains(ltContent.RightText, "println(2)") {
		t.Fatalf("unexpected DiffModeLastTurn LoadFileDiff: err=%v res=%+v", err, ltContent)
	}

	// FilterDiffSummaries normalizes paths and preserves original sort order.
	filtered := FilterDiffSummaries(lastTurn, map[string]struct{}{
		`pkg\b.go`:  {},
		"./main.go": {},
	})
	if len(filtered) != 2 || filtered[0].Path != "main.go" || filtered[1].Path != "pkg/b.go" {
		t.Fatalf("unexpected FilterDiffSummaries output: %+v", filtered)
	}
	if empty := FilterDiffSummaries(lastTurn, nil); len(empty) != 0 {
		t.Fatalf("expected empty filtered result for nil allowPaths, got %+v", empty)
	}
	if empty := FilterDiffSummaries(nil, map[string]struct{}{"main.go": {}}); len(empty) != 0 {
		t.Fatalf("expected empty filtered result for nil files, got %+v", empty)
	}
}
