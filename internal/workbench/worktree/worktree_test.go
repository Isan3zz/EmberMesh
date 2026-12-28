package worktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"embermesh/internal/workbench/store"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "myrepo")
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	mustGit := func(args ...string) {
		t.Helper()
		if _, err := runGit(ctx, root, args...); err != nil {
			t.Fatalf("git %v failed: %v", args, err)
		}
	}
	mustGit("init", "-b", "main")
	mustGit("config", "user.email", "test@embermesh.local")
	mustGit("config", "user.name", "EmberMesh Test")
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("SECRET_LOCAL=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".env\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit("add", "main.go", ".gitignore")
	mustGit("commit", "-m", "init")
	mustGit("branch", "feat/demo")
	return root
}

func TestCreateProjectEmptyGitInitDefaultsDirectAndBranchListing(t *testing.T) {
	emptyDir := filepath.Join(t.TempDir(), "empty-repo")
	proj, err := CreateOrImportProject(true, "empty-repo", emptyDir, true, "main")
	if err != nil {
		t.Fatalf("CreateOrImportProject failed: %v", err)
	}
	if !proj.IsGitRepo || proj.HasCommits {
		t.Fatalf("expected empty git init IsGitRepo=true HasCommits=false, got %+v", proj)
	}

	repo := initTestRepo(t)
	imported, err := CreateOrImportProject(false, "", repo, false, "")
	if err != nil {
		t.Fatalf("import repo failed: %v", err)
	}
	if !imported.IsGitRepo || !imported.HasCommits || imported.DefaultBranch != "main" {
		t.Fatalf("unexpected imported project: %+v", imported)
	}

	branches := ListBranches(context.Background(), repo)
	if len(branches) < 2 || branches[0] != "main" {
		t.Fatalf("expected main first in branches, got %+v", branches)
	}
}

func TestResolveManagedWorktreeRootAvoidsCloudSyncAndMonorepo(t *testing.T) {
	appData := t.TempDir()

	// 1. Normal sibling directory uses <RepoParent>/.embermesh-worktrees/...
	normalParent := t.TempDir()
	normalRepo := filepath.Join(normalParent, "app")
	_ = os.MkdirAll(normalRepo, 0o750)
	root, fellBack, reason := ResolveManagedWorktreeRoot(normalRepo, "", appData)
	if fellBack || reason != "" || !strings.Contains(filepath.ToSlash(root), ".embermesh-worktrees") {
		t.Fatalf("expected normal sibling root, got root=%q fellBack=%v reason=%q", root, fellBack, reason)
	}

	// 2. Cloud-sync OneDrive path falls back to appData/worktrees.
	cloudRepo := filepath.Join(t.TempDir(), "OneDrive", "repo")
	_ = os.MkdirAll(cloudRepo, 0o750)
	root2, fellBack2, reason2 := ResolveManagedWorktreeRoot(cloudRepo, "", appData)
	if !fellBack2 || reason2 != "parent_is_cloud_sync" || !strings.HasPrefix(root2, appData) {
		t.Fatalf("expected cloud-sync fallback, got root=%q fellBack=%v reason=%q", root2, fellBack2, reason2)
	}

	// 3. Monorepo parent with go.work falls back to appData/worktrees.
	monoParent := t.TempDir()
	_ = os.WriteFile(filepath.Join(monoParent, "go.work"), []byte("go 1.27\n"), 0o600)
	monoRepo := filepath.Join(monoParent, "svc")
	_ = os.MkdirAll(monoRepo, 0o750)
	root3, fellBack3, reason3 := ResolveManagedWorktreeRoot(monoRepo, "", appData)
	if !fellBack3 || reason3 != "parent_is_monorepo_root" || !strings.HasPrefix(root3, appData) {
		t.Fatalf("expected monorepo fallback, got root=%q fellBack=%v reason=%q", root3, fellBack3, reason3)
	}
}

func TestParallelWorktreesDiffWatcherAndCleanup(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)
	appData := t.TempDir()

	proj, err := CreateOrImportProject(false, "myrepo", repo, false, "")
	if err != nil {
		t.Fatal(err)
	}

	// Materialize two independent Worktrees from main.
	wt1, br1, err := MaterializeWorkspace(ctx, proj, "thr_aaa111", "auth-fix", "main", store.WorkspaceModeWorktree, "", appData)
	if err != nil {
		t.Fatalf("materialize wt1: %v", err)
	}
	wt2, br2, err := MaterializeWorkspace(ctx, proj, "thr_bbb222", "ui-polish", "main", store.WorkspaceModeWorktree, "", appData)
	if err != nil {
		t.Fatalf("materialize wt2: %v", err)
	}
	if wt1 == wt2 || br1 == br2 || !strings.HasPrefix(br1, "ember/auth-fix-") {
		t.Fatalf("unexpected worktree branches/dirs: wt1=%q br1=%q wt2=%q br2=%q", wt1, br1, wt2, br2)
	}

	// Verify .env was synced into wt1 automatically.
	if envRaw, err := os.ReadFile(filepath.Join(wt1, ".env")); err != nil || !strings.Contains(string(envRaw), "SECRET_LOCAL=1") {
		t.Fatalf("expected .env copied into worktree, err=%v raw=%q", err, string(envRaw))
	}

	// Modify wt1 only; wt2 must remain completely clean!
	if err := os.WriteFile(filepath.Join(wt1, "main.go"), []byte("package main\n\nfunc main() { println(\"wt1\") }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt1, "newfile.txt"), []byte("hello\nworld\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	files1, err := ComputeDiffSummary(ctx, wt1, "main", DiffModeWorking)
	if err != nil || len(files1) != 2 {
		t.Fatalf("expected 2 changed files in wt1, got err=%v files=%+v", err, files1)
	}
	files2, err := ComputeDiffSummary(ctx, wt2, "main", DiffModeWorking)
	if err != nil || len(files2) != 0 {
		t.Fatalf("expected 0 changed files in isolated wt2, got err=%v files=%+v", err, files2)
	}

	// Load full-file diff for Viva components.DiffCodeLines.
	diffContent, err := LoadFileDiff(ctx, wt1, "main", "main.go", DiffModeWorking)
	if err != nil {
		t.Fatalf("LoadFileDiff failed: %v", err)
	}
	if !strings.Contains(diffContent.LeftText, "func main() {}") || !strings.Contains(diffContent.RightText, `println("wt1")`) {
		t.Fatalf("unexpected FileDiffContent: %+v", diffContent)
	}

	// Verify DirWatcher debounces writes cleanly.
	var watchHits atomic.Int32
	dw, err := StartDirWatcher(wt2, 60*time.Millisecond, func() {
		watchHits.Add(1)
	})
	if err != nil {
		t.Fatalf("StartDirWatcher: %v", err)
	}
	_ = os.WriteFile(filepath.Join(wt2, "ping.txt"), []byte("1"), 0o600)
	_ = os.WriteFile(filepath.Join(wt2, "ping.txt"), []byte("2"), 0o600)
	time.Sleep(220 * time.Millisecond)
	_ = dw.Close()
	if watchHits.Load() < 1 {
		t.Fatalf("expected DirWatcher callback to fire")
	}

	// Verify Direct mode blocks switching branch when main repo is dirty.
	_ = os.WriteFile(filepath.Join(repo, "main.go"), []byte("dirty"), 0o600)
	if _, _, err := MaterializeWorkspace(ctx, proj, "thr_dir", "direct", "feat/demo", store.WorkspaceModeDirect, "", appData); err == nil {
		t.Fatal("expected Direct mode branch switch blocked on dirty repo")
	}

	// PrecheckRemove & RemoveWorktree.
	dirty, _, err := PrecheckRemove(ctx, repo, wt1, "main", br1)
	if err != nil || dirty < 1 {
		t.Fatalf("expected dirty>=1 on wt1, got dirty=%d err=%v", dirty, err)
	}
	if err := RemoveWorktree(ctx, repo, wt1, true); err != nil {
		t.Fatalf("RemoveWorktree wt1: %v", err)
	}
	if err := RemoveWorktree(ctx, repo, wt2, true); err != nil {
		t.Fatalf("RemoveWorktree wt2: %v", err)
	}
}
