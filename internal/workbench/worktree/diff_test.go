package worktree

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestComputeDiffSummaryBranchTrueAddedAndDeletedStatuses(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)

	// Create a feature branch off main with committed additions and deletions.
	if _, err := runGit(ctx, repo, "checkout", "-b", "feat/branch-status"); err != nil {
		t.Fatalf("git checkout -b failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "added_only.go"), []byte("package main\n\nconst Added = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "added_then_edited.go"), []byte("package main\n\nconst V = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, "main.go")); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "add", "-A"); err != nil {
		t.Fatalf("git add -A failed: %v", err)
	}
	if _, err := runGit(ctx, repo, "commit", "-m", "branch add and delete"); err != nil {
		t.Fatalf("git commit failed: %v", err)
	}

	// Modify added_then_edited.go locally so working-tree porcelain status ("M") should win over committed "A".
	if err := os.WriteFile(filepath.Join(repo, "added_then_edited.go"), []byte("package main\n\nconst V = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	files, err := ComputeDiffSummary(ctx, repo, "main", DiffModeBranch)
	if err != nil {
		t.Fatalf("ComputeDiffSummary branch failed: %v", err)
	}

	added, ok := findSummary(files, "added_only.go")
	if !ok || added.Status != "A" || added.Added != 3 || added.Deleted != 0 {
		t.Fatalf("expected added_only.go status A (+3/-0), got ok=%v %+v", ok, added)
	}
	deleted, ok := findSummary(files, "main.go")
	if !ok || deleted.Status != "D" || deleted.Deleted == 0 {
		t.Fatalf("expected main.go status D (-N), got ok=%v %+v", ok, deleted)
	}
	edited, ok := findSummary(files, "added_then_edited.go")
	if !ok || edited.Status != "M" || edited.Added != 3 {
		t.Fatalf("expected working-tree status M to take precedence for added_then_edited.go, got ok=%v %+v", ok, edited)
	}
}

func TestComputeDiffSummaryUnbornHEADStagedNumstat(t *testing.T) {
	ctx := context.Background()
	repo := initUnbornTestRepo(t)

	stagedPath := filepath.Join(repo, "staged.go")
	if err := os.WriteFile(stagedPath, []byte("package main\n\nconst A = 1\nconst B = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := StageFile(ctx, repo, "staged.go"); err != nil {
		t.Fatalf("StageFile on unborn HEAD failed: %v", err)
	}

	working, err := ComputeDiffSummary(ctx, repo, "main", DiffModeWorking)
	if err != nil {
		t.Fatalf("ComputeDiffSummary working on unborn HEAD failed: %v", err)
	}
	item, ok := findSummary(working, "staged.go")
	if !ok || item.Status != "A" || !item.Staged || item.Unstaged || item.Added != 4 || item.Deleted != 0 {
		t.Fatalf("expected unborn staged.go to report Status=A Staged=true Added=4, got ok=%v %+v", ok, item)
	}

	// Delete one line on disk while still on unborn HEAD -> staged Added=4 must NOT be overwritten with 0!
	if err := os.WriteFile(stagedPath, []byte("package main\n\nconst A = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	workingAfterEdit, err := ComputeDiffSummary(ctx, repo, "main", DiffModeWorking)
	if err != nil {
		t.Fatalf("ComputeDiffSummary working after edit failed: %v", err)
	}
	item2, ok := findSummary(workingAfterEdit, "staged.go")
	if !ok || item2.Added != 4 || item2.Deleted != 1 {
		t.Fatalf("expected merged unborn staged+working numstat (+4/-1), got ok=%v %+v", ok, item2)
	}
}

func TestLoadFileDiffRejectsEscapingAndGitInternalPaths(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)

	forbidden := []string{
		"",
		".",
		"..",
		"../escape",
		"../outside.txt",
		".git",
		".git/config",
		".git/HEAD",
		"/etc/passwd",
		"bad\x00file.go",
	}
	for _, rel := range forbidden {
		for _, mode := range []DiffMode{DiffModeWorking, DiffModeStaged, DiffModeBranch} {
			if _, err := LoadFileDiff(ctx, repo, "main", rel, mode); err == nil {
				t.Errorf("LoadFileDiff(%q, %q): expected containment error, got nil", rel, mode)
			}
		}
	}
}

func TestComputeWorkingStatusMap(t *testing.T) {
	ctx := context.Background()

	if got := ComputeWorkingStatusMap(ctx, ""); got != nil {
		t.Fatalf("expected nil for empty workDir, got %+v", got)
	}
	nonGit := cleanTempDir(t)
	if got := ComputeWorkingStatusMap(ctx, nonGit); got != nil {
		t.Fatalf("expected nil for non-git dir, got %+v", got)
	}

	repo := initTestRepo(t)
	if got := ComputeWorkingStatusMap(ctx, repo); got != nil {
		t.Fatalf("expected nil for clean repo, got %+v", got)
	}

	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc main() { println(1) }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "staged_new.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := StageFile(ctx, repo, "staged_new.go"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got := ComputeWorkingStatusMap(ctx, repo)
	want := map[string]string{
		"main.go":       "M",
		"staged_new.go": "A",
		"untracked.txt": "?",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ComputeWorkingStatusMap = %+v, want %+v", got, want)
	}
}
