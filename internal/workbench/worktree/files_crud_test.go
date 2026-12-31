package worktree

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateWorkspaceFileAndDir(t *testing.T) {
	root := t.TempDir()

	// Create nested file creates missing parents and returns cleaned forward-slash relPath.
	rel, err := CreateWorkspaceFile(root, `pkg\sub\new.go`)
	if err != nil {
		t.Fatalf("CreateWorkspaceFile nested failed: %v", err)
	}
	if rel != "pkg/sub/new.go" {
		t.Fatalf("expected clean rel pkg/sub/new.go, got %q", rel)
	}
	info, err := os.Stat(filepath.Join(root, "pkg", "sub", "new.go"))
	if err != nil || info.IsDir() || info.Size() != 0 {
		t.Fatalf("expected empty created file, got info=%v err=%v", info, err)
	}

	// Duplicate file creation fails with os.ErrExist.
	if _, err := CreateWorkspaceFile(root, "pkg/sub/new.go"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist for duplicate file, got %v", err)
	}
	// Creating file on top of existing directory fails with os.ErrExist.
	if _, err := CreateWorkspaceFile(root, "pkg/sub"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist when file path is existing dir, got %v", err)
	}

	// Create nested directory.
	dirRel, err := CreateWorkspaceDir(root, "assets/icons/dark")
	if err != nil {
		t.Fatalf("CreateWorkspaceDir nested failed: %v", err)
	}
	if dirRel != "assets/icons/dark" {
		t.Fatalf("expected clean rel assets/icons/dark, got %q", dirRel)
	}
	dirInfo, err := os.Stat(filepath.Join(root, "assets", "icons", "dark"))
	if err != nil || !dirInfo.IsDir() {
		t.Fatalf("expected created directory, got info=%v err=%v", dirInfo, err)
	}

	// Duplicate dir creation fails with os.ErrExist.
	if _, err := CreateWorkspaceDir(root, "assets/icons/dark"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist for duplicate dir, got %v", err)
	}
	// Creating dir on top of existing file fails with os.ErrExist.
	if _, err := CreateWorkspaceDir(root, "pkg/sub/new.go"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist when dir path is existing file, got %v", err)
	}
}

func TestRenameWorkspacePath(t *testing.T) {
	root := t.TempDir()

	// Create file with content and rename across nested directories.
	if _, err := CreateWorkspaceFile(root, "foo.go"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "foo.go"), []byte("package foo\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Case-only rename (foo.go -> Foo.go).
	got, err := RenameWorkspacePath(root, "foo.go", "Foo.go")
	if err != nil {
		t.Fatalf("case-only rename failed: %v", err)
	}
	if got != "Foo.go" {
		t.Fatalf("expected Foo.go, got %q", got)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	foundExactCase := false
	for _, e := range entries {
		if e.Name() == "Foo.go" {
			foundExactCase = true
		}
	}
	if !foundExactCase {
		t.Fatalf("expected exact on-disk filename Foo.go after case-only rename, entries=%v", entries)
	}

	// No-op rename to identical path succeeds cleanly.
	if same, err := RenameWorkspacePath(root, "Foo.go", "./Foo.go"); err != nil || same != "Foo.go" {
		t.Fatalf("same-path rename failed: got %q err=%v", same, err)
	}

	// Rename file into new nested directory.
	moved, err := RenameWorkspacePath(root, "Foo.go", "internal/moved/bar.go")
	if err != nil {
		t.Fatalf("rename into nested dir failed: %v", err)
	}
	if moved != "internal/moved/bar.go" {
		t.Fatalf("expected internal/moved/bar.go, got %q", moved)
	}
	raw, err := os.ReadFile(filepath.Join(root, "internal", "moved", "bar.go"))
	if err != nil || string(raw) != "package foo\n" {
		t.Fatalf("expected preserved content after rename, got %q err=%v", string(raw), err)
	}

	// Collision rejected with os.ErrExist.
	if _, err := CreateWorkspaceFile(root, "existing.go"); err != nil {
		t.Fatal(err)
	}
	if _, err := RenameWorkspacePath(root, "internal/moved/bar.go", "existing.go"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist on rename collision, got %v", err)
	}

	// Rename directory preserves its contents.
	renamedDir, err := RenameWorkspacePath(root, "internal/moved", "internal/renamed_pkg")
	if err != nil {
		t.Fatalf("directory rename failed: %v", err)
	}
	if renamedDir != "internal/renamed_pkg" {
		t.Fatalf("expected internal/renamed_pkg, got %q", renamedDir)
	}
	rawAfterDirRename, err := os.ReadFile(filepath.Join(root, "internal", "renamed_pkg", "bar.go"))
	if err != nil || string(rawAfterDirRename) != "package foo\n" {
		t.Fatalf("expected directory contents preserved, got %q err=%v", string(rawAfterDirRename), err)
	}

	// Moving directory into itself must be rejected.
	if _, err := RenameWorkspacePath(root, "internal/renamed_pkg", "internal/renamed_pkg/sub/deep"); err == nil || !strings.Contains(err.Error(), "不能将目录移动到其自身内部") {
		t.Fatalf("expected self-move error when moving directory into itself, got %v", err)
	}

	// Case-insensitive directory self-move (pkg -> PKG/sub) must be rejected without mutating pkg.
	if _, err := CreateWorkspaceFile(root, "pkg/keep.txt"); err != nil {
		t.Fatal(err)
	}
	pkgInfo, err := os.Lstat(filepath.Join(root, "pkg"))
	if err != nil {
		t.Fatal(err)
	}
	if !hasSameFileAncestor(pkgInfo, filepath.Join(root, "pkg", "sub", "deep")) {
		t.Fatal("expected hasSameFileAncestor true for nested child path")
	}
	if upperInfo, statErr := os.Lstat(filepath.Join(root, "PKG")); statErr == nil && os.SameFile(pkgInfo, upperInfo) {
		if _, err := RenameWorkspacePath(root, "pkg", "PKG/sub"); err == nil || !strings.Contains(err.Error(), "不能将目录移动到其自身内部") {
			t.Fatalf("expected case-insensitive self-move error for pkg -> PKG/sub, got %v", err)
		}
		if _, statSub := os.Lstat(filepath.Join(root, "pkg", "sub")); !errors.Is(statSub, os.ErrNotExist) {
			t.Fatalf("expected pkg/sub not created on rejected self-move, stat err=%v", statSub)
		}
		if _, statKeep := os.Lstat(filepath.Join(root, "pkg", "keep.txt")); statKeep != nil {
			t.Fatalf("expected pkg/keep.txt preserved, err=%v", statKeep)
		}
	}

	// Renaming non-existent source fails with os.ErrNotExist.
	if _, err := RenameWorkspacePath(root, "does/not/exist.go", "target.go"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for missing source, got %v", err)
	}
}

func TestDeleteWorkspacePath(t *testing.T) {
	root := t.TempDir()

	// Delete single file.
	if _, err := CreateWorkspaceFile(root, "single.txt"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteWorkspacePath(root, "single.txt"); err != nil {
		t.Fatalf("DeleteWorkspacePath file failed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "single.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected file removed, got err=%v", err)
	}

	// Delete non-empty directory.
	if _, err := CreateWorkspaceFile(root, "tree/a/b/file.txt"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteWorkspacePath(root, "tree"); err != nil {
		t.Fatalf("DeleteWorkspacePath non-empty dir failed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "tree")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected dir removed, got err=%v", err)
	}

	// Delete non-existent path returns os.ErrNotExist.
	if err := DeleteWorkspacePath(root, "missing.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist, got %v", err)
	}

	// Deleting an internal symlink to a directory must unlink ONLY the symlink, preserving target contents.
	t.Run("internal dir symlink unlinked without deleting target", func(t *testing.T) {
		if _, err := CreateWorkspaceFile(root, "keep_dir/important.txt"); err != nil {
			t.Fatal(err)
		}
		linkPath := filepath.Join(root, "link_to_keep")
		if err := os.Symlink(filepath.Join(root, "keep_dir"), linkPath); err != nil {
			t.Skipf("symlinks not permitted in this environment: %v", err)
		}
		if err := DeleteWorkspacePath(root, "link_to_keep"); err != nil {
			t.Fatalf("DeleteWorkspacePath symlink failed: %v", err)
		}
		if _, err := os.Lstat(linkPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected symlink removed, got err=%v", err)
		}
		if _, err := os.Stat(filepath.Join(root, "keep_dir", "important.txt")); err != nil {
			t.Fatalf("expected target file preserved after unlinking symlink, got err=%v", err)
		}
	})
}

func TestWorkspaceCRUDSecurityContainment(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "config"), []byte("[core]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateWorkspaceFile(root, "safe.txt"); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outside, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	forbidden := []string{
		"",
		"   ",
		".",
		"..",
		"../escape",
		"a/../../escape.txt",
		".git",
		".git/config",
		".GIT/HEAD",
		"sub/.git/hooks",
		outsideFile,
		"/etc/passwd",
		`C:\Windows\System32\drivers\etc\hosts`,
		"bad\x00file.go",
	}

	for _, rel := range forbidden {
		if _, err := CreateWorkspaceFile(root, rel); err == nil {
			t.Errorf("CreateWorkspaceFile(%q): expected rejection, got nil", rel)
		}
		if _, err := CreateWorkspaceDir(root, rel); err == nil {
			t.Errorf("CreateWorkspaceDir(%q): expected rejection, got nil", rel)
		}
		if _, err := RenameWorkspacePath(root, rel, "dest.txt"); err == nil {
			t.Errorf("RenameWorkspacePath(%q -> dest.txt): expected rejection, got nil", rel)
		}
		if _, err := RenameWorkspacePath(root, "safe.txt", rel); err == nil {
			t.Errorf("RenameWorkspacePath(safe.txt -> %q): expected rejection, got nil", rel)
		}
		if err := DeleteWorkspacePath(root, rel); err == nil {
			t.Errorf("DeleteWorkspacePath(%q): expected rejection, got nil", rel)
		}
	}

	// Verify .git/config and safe.txt remain intact.
	if _, err := os.Stat(filepath.Join(root, ".git", "config")); err != nil {
		t.Fatalf(".git/config should be untouched: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "safe.txt")); err != nil {
		t.Fatalf("safe.txt should be untouched: %v", err)
	}

	t.Run("symlink escape blocked across all CRUD ops", func(t *testing.T) {
		escapeDirLink := filepath.Join(root, "escape_dir")
		if err := os.Symlink(outside, escapeDirLink); err != nil {
			t.Skipf("symlinks not permitted in this environment: %v", err)
		}
		escapeFileLink := filepath.Join(root, "escape_file.txt")
		if err := os.Symlink(outsideFile, escapeFileLink); err != nil {
			t.Skipf("file symlinks not permitted in this environment: %v", err)
		}

		if _, err := CreateWorkspaceFile(root, "escape_dir/injected.txt"); err == nil {
			t.Errorf("CreateWorkspaceFile through symlink escape should fail")
		}
		if _, err := CreateWorkspaceDir(root, "escape_dir/injected_dir"); err == nil {
			t.Errorf("CreateWorkspaceDir through symlink escape should fail")
		}
		if _, err := RenameWorkspacePath(root, "safe.txt", "escape_dir/moved.txt"); err == nil {
			t.Errorf("RenameWorkspacePath into symlink escape should fail")
		}
		if _, err := RenameWorkspacePath(root, "escape_file.txt", "stolen.txt"); err == nil {
			t.Errorf("RenameWorkspacePath from symlink escape should fail")
		}
		if err := DeleteWorkspacePath(root, "escape_dir/outside.txt"); err == nil {
			t.Errorf("DeleteWorkspacePath through symlink escape should fail")
		}
		if err := DeleteWorkspacePath(root, "escape_file.txt"); err == nil {
			t.Errorf("DeleteWorkspacePath on escaping file symlink should fail")
		}
		// Ensure outside file is completely untouched.
		raw, err := os.ReadFile(outsideFile)
		if err != nil || !strings.Contains(string(raw), "secret") {
			t.Fatalf("outside file was damaged: raw=%q err=%v", string(raw), err)
		}
	})
}
