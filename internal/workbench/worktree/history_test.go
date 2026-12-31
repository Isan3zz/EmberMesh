package worktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestListCommitHistoryNonGitAndUnborn(t *testing.T) {
	ctx := context.Background()

	// Empty workDir returns empty without error.
	commits, hasMore, err := ListCommitHistory(ctx, "", 10, 0)
	if err != nil || hasMore || len(commits) != 0 {
		t.Fatalf("empty workDir: got commits=%v hasMore=%v err=%v", commits, hasMore, err)
	}

	// Non-git directory returns empty without error.
	plainDir := t.TempDir()
	commits, hasMore, err = ListCommitHistory(ctx, plainDir, 10, 0)
	if err != nil || hasMore || len(commits) != 0 {
		t.Fatalf("non-git dir: got commits=%v hasMore=%v err=%v", commits, hasMore, err)
	}

	// Unborn HEAD (git init, 0 commits) returns empty without error.
	unborn := initUnbornTestRepo(t)
	commits, hasMore, err = ListCommitHistory(ctx, unborn, 10, 0)
	if err != nil || hasMore || len(commits) != 0 {
		t.Fatalf("unborn HEAD: got commits=%v hasMore=%v err=%v", commits, hasMore, err)
	}
}

func TestCommitHistoryPaginationFilesAndDiffs(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t) // Creates root commit with main.go ("package main\n\nfunc main() {}\n")

	// Commit 2: add alpha.go + binary.bin + modify main.go.
	if err := os.WriteFile(filepath.Join(repo, "alpha.go"), []byte("package main\n\nconst Alpha = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "binary.bin"), []byte{0x89, 0x50, 0x4E, 0x47, 0x00, 0x01, 0x02}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"v2\")\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "commit", "-m", "feat: add alpha and binary"); err != nil {
		t.Fatal(err)
	}

	// Commit 3: delete alpha.go, modify main.go, add beta.go.
	if err := os.Remove(filepath.Join(repo, "alpha.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"v3\")\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "beta.go"), []byte("package main\n\nconst Beta = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "commit", "-m", "refactor: replace alpha with beta"); err != nil {
		t.Fatal(err)
	}

	// Verify pagination: total 3 commits -> page 1 (limit=2, skip=0) hasMore=true; page 2 (limit=2, skip=2) hasMore=false.
	page1, hasMore1, err := ListCommitHistory(ctx, repo, 2, 0)
	if err != nil {
		t.Fatalf("ListCommitHistory page1 failed: %v", err)
	}
	if !hasMore1 || len(page1) != 2 {
		t.Fatalf("expected 2 commits with hasMore=true, got len=%d hasMore=%v", len(page1), hasMore1)
	}
	if page1[0].Subject != "refactor: replace alpha with beta" || page1[1].Subject != "feat: add alpha and binary" {
		t.Fatalf("unexpected page1 order/subjects: %+v", page1)
	}
	if !isValidGitHash(page1[0].Hash) || page1[0].ShortHash == "" || page1[0].Author != "EmberMesh Test" || page1[0].AuthorUnix <= 0 {
		t.Fatalf("unexpected commit metadata: %+v", page1[0])
	}
	if !strings.Contains(page1[0].Decorations, "HEAD") {
		t.Fatalf("expected HEAD decoration on newest commit, got %q", page1[0].Decorations)
	}
	if len(page1[0].Parents) != 1 || page1[0].Parents[0] != page1[1].Hash {
		t.Fatalf("expected commit 3 parent == commit 2 hash, got %+v", page1[0].Parents)
	}

	page2, hasMore2, err := ListCommitHistory(ctx, repo, 2, 2)
	if err != nil {
		t.Fatalf("ListCommitHistory page2 failed: %v", err)
	}
	if hasMore2 || len(page2) != 1 {
		t.Fatalf("expected 1 root commit with hasMore=false, got len=%d hasMore=%v", len(page2), hasMore2)
	}
	rootCommit := page2[0]
	if len(rootCommit.Parents) != 0 {
		t.Fatalf("expected root commit to have no parents, got %+v", rootCommit.Parents)
	}

	// Root commit files & diff.
	rootFiles, err := LoadCommitFiles(ctx, repo, rootCommit.Hash)
	if err != nil {
		t.Fatalf("LoadCommitFiles root failed: %v", err)
	}
	rootMain, ok := findSummary(rootFiles, "main.go")
	if !ok || rootMain.Status != "A" || rootMain.Added == 0 || rootMain.Deleted != 0 {
		t.Fatalf("unexpected root main.go summary: ok=%v %+v", ok, rootMain)
	}
	rootDiff, err := LoadCommitFileDiff(ctx, repo, rootCommit.Hash, "main.go")
	if err != nil {
		t.Fatalf("LoadCommitFileDiff root failed: %v", err)
	}
	if rootDiff.LeftText != "" || !strings.Contains(rootDiff.RightText, "func main() {}") {
		t.Fatalf("unexpected root diff content: %+v", rootDiff)
	}

	// Commit 2 files & binary diff.
	c2Hash := page1[1].Hash
	c2Files, err := LoadCommitFiles(ctx, repo, c2Hash)
	if err != nil {
		t.Fatalf("LoadCommitFiles c2 failed: %v", err)
	}
	binSummary, ok := findSummary(c2Files, "binary.bin")
	if !ok || binSummary.Status != "A" || !binSummary.Binary {
		t.Fatalf("expected binary.bin status=A Binary=true, got ok=%v %+v", ok, binSummary)
	}
	binDiff, err := LoadCommitFileDiff(ctx, repo, c2Hash, "binary.bin")
	if err != nil {
		t.Fatalf("LoadCommitFileDiff binary failed: %v", err)
	}
	if !binDiff.Binary {
		t.Fatalf("expected Binary=true for binary.bin diff, got %+v", binDiff)
	}

	// Commit 3 files (M, A, D) & diffs.
	c3Hash := page1[0].Hash
	c3Files, err := LoadCommitFiles(ctx, repo, c3Hash)
	if err != nil {
		t.Fatalf("LoadCommitFiles c3 failed: %v", err)
	}
	mSum, ok := findSummary(c3Files, "main.go")
	if !ok || mSum.Status != "M" || mSum.Added != 1 || mSum.Deleted != 1 {
		t.Fatalf("expected main.go M +1/-1, got ok=%v %+v", ok, mSum)
	}
	aSum, ok := findSummary(c3Files, "beta.go")
	if !ok || aSum.Status != "A" || aSum.Added != 3 || aSum.Deleted != 0 {
		t.Fatalf("expected beta.go A +3/-0, got ok=%v %+v", ok, aSum)
	}
	dSum, ok := findSummary(c3Files, "alpha.go")
	if !ok || dSum.Status != "D" || dSum.Added != 0 || dSum.Deleted != 3 {
		t.Fatalf("expected alpha.go D +0/-3, got ok=%v %+v", ok, dSum)
	}

	mainDiff, err := LoadCommitFileDiff(ctx, repo, c3Hash, "main.go")
	if err != nil {
		t.Fatalf("LoadCommitFileDiff main.go failed: %v", err)
	}
	if !strings.Contains(mainDiff.LeftText, `println("v2")`) || !strings.Contains(mainDiff.RightText, `println("v3")`) {
		t.Fatalf("unexpected main.go commit diff: left=%q right=%q", mainDiff.LeftText, mainDiff.RightText)
	}

	deletedDiff, err := LoadCommitFileDiff(ctx, repo, c3Hash, "alpha.go")
	if err != nil {
		t.Fatalf("LoadCommitFileDiff deleted alpha.go failed: %v", err)
	}
	if !strings.Contains(deletedDiff.LeftText, "Alpha = 1") || deletedDiff.RightText != "" {
		t.Fatalf("unexpected deleted file diff: left=%q right=%q", deletedDiff.LeftText, deletedDiff.RightText)
	}
}

func TestLoadCommitFilesMergeCommitNoFF(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)

	// Create feature branch with a new file.
	if _, err := runGit(ctx, repo, "checkout", "-b", "feat/merge-test"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "feature.go"), []byte("package main\n\nfunc Feature() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "add", "feature.go"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "commit", "-m", "feat: add feature"); err != nil {
		t.Fatal(err)
	}

	// Switch back to main, add an independent commit, then merge --no-ff.
	if _, err := runGit(ctx, repo, "checkout", "main"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "main_side.go"), []byte("package main\n\nconst MainSide = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "add", "main_side.go"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "commit", "-m", "chore: main side commit"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repo, "merge", "--no-ff", "feat/merge-test", "-m", "Merge feat/merge-test"); err != nil {
		t.Fatal(err)
	}

	commits, _, err := ListCommitHistory(ctx, repo, 5, 0)
	if err != nil || len(commits) == 0 {
		t.Fatalf("ListCommitHistory after merge failed: commits=%+v err=%v", commits, err)
	}
	mergeCommit := commits[0]
	if len(mergeCommit.Parents) != 2 {
		t.Fatalf("expected merge commit with 2 parents, got %+v", mergeCommit.Parents)
	}

	files, err := LoadCommitFiles(ctx, repo, mergeCommit.Hash)
	if err != nil {
		t.Fatalf("LoadCommitFiles merge commit failed: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("expected exactly 1 changed file relative to first parent, got %+v", files)
	}
	featSum, ok := findSummary(files, "feature.go")
	if !ok || featSum.Status != "A" || featSum.Added != 3 || featSum.Deleted != 0 {
		t.Fatalf("unexpected merge commit file summary: ok=%v %+v", ok, featSum)
	}

	diffContent, err := LoadCommitFileDiff(ctx, repo, mergeCommit.Hash, "feature.go")
	if err != nil {
		t.Fatalf("LoadCommitFileDiff merge commit failed: %v", err)
	}
	if diffContent.LeftText != "" || !strings.Contains(diffContent.RightText, "func Feature()") {
		t.Fatalf("unexpected merge commit file diff: %+v", diffContent)
	}
}

func TestCommitHistoryValidationAndSecurity(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)

	commits, _, err := ListCommitHistory(ctx, repo, 5, 0)
	if err != nil || len(commits) == 0 {
		t.Fatalf("expected initial commit, got commits=%+v err=%v", commits, err)
	}
	validHash := commits[0].Hash

	invalidHashes := []string{
		"",
		"abc",
		"xyz1234",
		"--evil",
		"--exec=calc",
		"-m",
		"HEAD",
		validHash + "^",
		strings.Repeat("a", 65),
	}
	for _, h := range invalidHashes {
		if _, err := LoadCommitFiles(ctx, repo, h); err == nil {
			t.Errorf("LoadCommitFiles(%q): expected invalid hash error, got nil", h)
		}
		if _, err := LoadCommitFileDiff(ctx, repo, h, "main.go"); err == nil {
			t.Errorf("LoadCommitFileDiff(%q, main.go): expected invalid hash error, got nil", h)
		}
	}

	invalidPaths := []string{
		"",
		".",
		"..",
		"../x",
		".git",
		".git/config",
		"/etc/passwd",
		"bad\x00path.go",
	}
	for _, p := range invalidPaths {
		if _, err := LoadCommitFileDiff(ctx, repo, validHash, p); err == nil {
			t.Errorf("LoadCommitFileDiff(validHash, %q): expected path rejection, got nil", p)
		}
	}

	// When both <hash>:<path> and <hash>^:<path> fail (e.g. non-existent commit hash or absent file),
	// LoadCommitFileDiff must surface a non-nil error instead of silently returning empty diff text.
	if _, err := LoadCommitFileDiff(ctx, repo, "deadbeef1234", "main.go"); err == nil {
		t.Fatalf("LoadCommitFileDiff(deadbeef1234, main.go): expected non-nil error when both sides fail")
	}
	if _, err := LoadCommitFileDiff(ctx, repo, validHash, "no_such_file_in_commit.go"); err == nil {
		t.Fatalf("LoadCommitFileDiff(validHash, missing file): expected non-nil error when both sides fail")
	}
}
