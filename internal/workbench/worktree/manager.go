package worktree

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"embermesh/internal/workbench/procutil"
	"embermesh/internal/workbench/store"
)

const gitCmdTimeout = 15 * time.Second

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmdCtx, cancel := context.WithTimeout(ctx, gitCmdTimeout)
	defer cancel()

	fullArgs := args
	if strings.TrimSpace(dir) != "" {
		fullArgs = append([]string{"-C", dir}, args...)
	}
	cmd := exec.CommandContext(cmdCtx, "git", fullArgs...)
	procutil.HideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// CreateOrImportProject imports an existing local directory or creates a new project folder
// (optionally initializing a git repository). Empty git repos (unborn HEAD) report HasCommits=false
// so Studio automatically defaults new conversations to Direct workspace mode.
func CreateOrImportProject(isCreate bool, name, dirPath string, initGit bool, initBranch string) (store.Project, error) {
	cleanPath := filepath.Clean(strings.TrimSpace(dirPath))
	if cleanPath == "" || cleanPath == "." {
		return store.Project{}, errors.New("project path is required")
	}
	if strings.TrimSpace(name) == "" {
		name = filepath.Base(cleanPath)
	}

	if isCreate {
		if err := os.MkdirAll(cleanPath, 0o750); err != nil {
			return store.Project{}, fmt.Errorf("create project directory: %w", err)
		}
		if initGit {
			br := strings.TrimSpace(initBranch)
			if br == "" {
				br = "main"
			}
			if _, err := runGit(context.Background(), "", "init", "-b", br, cleanPath); err != nil {
				return store.Project{}, err
			}
		}
	} else {
		info, err := os.Stat(cleanPath)
		if err != nil || !info.IsDir() {
			return store.Project{}, fmt.Errorf("directory does not exist: %s", cleanPath)
		}
	}

	isGit, hasCommits, defBranch := InspectGitRepo(context.Background(), cleanPath)
	if defBranch == "" {
		if b := strings.TrimSpace(initBranch); b != "" {
			defBranch = b
		} else {
			defBranch = "main"
		}
	}

	return store.Project{
		Name:          strings.TrimSpace(name),
		Path:          cleanPath,
		IsGitRepo:     isGit,
		DefaultBranch: defBranch,
		HasCommits:    hasCommits,
	}, nil
}

// InspectGitRepo checks whether dir is a Git repository, whether it has at least one commit
// (HEAD verified), and determines its current/default branch name.
func InspectGitRepo(ctx context.Context, dir string) (isGit, hasCommits bool, defaultBranch string) {
	out, err := runGit(ctx, dir, "rev-parse", "--is-inside-work-tree")
	if err != nil || strings.TrimSpace(out) != "true" {
		return false, false, ""
	}
	isGit = true

	if sha, err := runGit(ctx, dir, "rev-parse", "--verify", "HEAD"); err == nil && strings.TrimSpace(sha) != "" {
		hasCommits = true
	}
	if br, err := runGit(ctx, dir, "symbolic-ref", "--short", "HEAD"); err == nil {
		defaultBranch = strings.TrimSpace(br)
	}
	if defaultBranch == "" {
		if br, err := runGit(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
			if trimmed := strings.TrimSpace(br); trimmed != "" && trimmed != "HEAD" {
				defaultBranch = trimmed
			}
		}
	}
	return isGit, hasCommits, defaultBranch
}

// ListBranches enumerates existing local and remote branches sorted by most recent committerdate,
// skipping symbolic */HEAD refs and prioritizing the current HEAD branch first.
func ListBranches(ctx context.Context, repoRoot string) []string {
	isGit, hasCommits, headBranch := InspectGitRepo(ctx, repoRoot)
	if !isGit || !hasCommits {
		return nil
	}

	out, err := runGit(ctx, repoRoot, "for-each-ref", "--sort=-committerdate", "--format=%(refname:short)", "refs/heads", "refs/remotes")
	if err != nil {
		if headBranch != "" {
			return []string{headBranch}
		}
		return nil
	}

	seen := make(map[string]struct{})
	var branches []string
	add := func(b string) {
		b = strings.TrimSpace(b)
		if b == "" || b == "HEAD" || strings.HasSuffix(b, "/HEAD") {
			return
		}
		if _, dup := seen[b]; dup {
			return
		}
		seen[b] = struct{}{}
		branches = append(branches, b)
	}

	if headBranch != "" {
		add(headBranch)
	}
	for _, line := range strings.Split(out, "\n") {
		add(line)
	}
	return branches
}

// ResolveManagedWorktreeRoot chooses the managed worktree parent directory for repoRoot.
// Default: same-drive sibling `<RepoParent>/.embermesh-worktrees/<repo-slug>-<hash8>/`.
// Automatically falls back to `<appDataDir>/worktrees/<repo-slug>-<hash8>/` when <RepoParent> is:
//   - a drive root or unwritable,
//   - inside a cloud-sync folder (OneDrive, iCloud, Dropbox, Google Drive), or
//   - itself a monorepo / parent workspace root (.git, go.work, or package.json with workspaces).
func ResolveManagedWorktreeRoot(repoRoot, customRoot, appDataDir string) (root string, fellBack bool, reason string) {
	absRepo, err := filepath.Abs(repoRoot)
	if err != nil {
		absRepo = repoRoot
	}
	slug := sanitizeSlug(filepath.Base(absRepo))
	sum := sha256.Sum256([]byte(strings.ToLower(absRepo)))
	repoKey := slug + "-" + hex.EncodeToString(sum[:4])

	if strings.TrimSpace(customRoot) != "" {
		return filepath.Join(strings.TrimSpace(customRoot), repoKey), false, ""
	}

	parent := filepath.Dir(absRepo)
	fallbackRoot := filepath.Join(appDataDir, "worktrees", repoKey)

	if isDriveOrFSRoot(parent) {
		return fallbackRoot, true, "parent_is_drive_root"
	}
	if isCloudSyncPath(parent) {
		return fallbackRoot, true, "parent_is_cloud_sync"
	}
	if isParentMonorepoRoot(parent) {
		return fallbackRoot, true, "parent_is_monorepo_root"
	}
	if !isDirWritable(parent) {
		return fallbackRoot, true, "parent_not_writable"
	}

	return filepath.Join(parent, ".embermesh-worktrees", repoKey), false, ""
}

// MaterializeWorkspace prepares the concrete working directory for a newly materialized thread
// on its first user message (TECH_SPEC_WORKBENCH §5.1).
func MaterializeWorkspace(
	ctx context.Context,
	proj store.Project,
	threadID string,
	titleSlug string,
	baseBranch string,
	mode store.WorkspaceMode,
	customWorktreeRoot string,
	appDataDir string,
) (workDir string, workBranch string, err error) {
	base := strings.TrimSpace(baseBranch)
	if base == "" {
		base = proj.DefaultBranch
	}
	if base == "" {
		base = "main"
	}

	if mode == store.WorkspaceModeDirect || !proj.IsGitRepo || !proj.HasCommits {
		// Direct mode: if baseBranch differs from repo's current HEAD branch, require a clean tree before checkout.
		if proj.IsGitRepo && proj.HasCommits {
			_, _, curBranch := InspectGitRepo(ctx, proj.Path)
			if curBranch != "" && curBranch != base {
				statusOut, sErr := runGit(ctx, proj.Path, "status", "--porcelain")
				if sErr != nil {
					return "", "", sErr
				}
				if strings.TrimSpace(statusOut) != "" {
					return "", "", fmt.Errorf("主工作区存在未提交改动，无法在 Direct 模式下切换至分支 %q（请改用隔离 Worktree 模式或保留当前分支 %q）", base, curBranch)
				}
				if _, cErr := runGit(ctx, proj.Path, "checkout", base); cErr != nil {
					return "", "", cErr
				}
			}
		}
		return proj.Path, base, nil
	}

	// Verify repo has at least one commit before creating a Worktree.
	if _, err := runGit(ctx, proj.Path, "rev-parse", "--verify", "HEAD"); err != nil {
		return "", "", fmt.Errorf("仓库尚无初始提交，无法创建隔离 Worktree: %w", err)
	}

	managedBase, _, _ := ResolveManagedWorktreeRoot(proj.Path, customWorktreeRoot, appDataDir)
	if err := os.MkdirAll(managedBase, 0o750); err != nil {
		return "", "", fmt.Errorf("create managed worktree root: %w", err)
	}

	shortID := threadID
	if idx := strings.LastIndexByte(shortID, '_'); idx >= 0 && idx+1 < len(shortID) {
		shortID = shortID[idx+1:]
	}
	if len(shortID) > 4 {
		shortID = shortID[:4]
	}
	if shortID == "" {
		shortID = "wt01"
	}
	slug := sanitizeSlug(titleSlug)
	if len(slug) > 20 {
		slug = slug[:20]
	}
	workBranch = fmt.Sprintf("ember/%s-%s", slug, shortID)
	workDir = filepath.Join(managedBase, sanitizeSlug(threadID))

	if _, err := runGit(ctx, proj.Path, "-c", "core.longpaths=true", "worktree", "add", "-b", workBranch, workDir, base); err != nil {
		return "", "", err
	}

	// Optionally sync local ignored environment files (.env, .env.local, .worktreeinclude patterns).
	syncLocalEnvFiles(proj.Path, workDir, proj.EnvCopyPatterns)
	return workDir, workBranch, nil
}

// PrecheckRemove inspects a thread worktree for uncommitted files and unmerged commits before deletion.
func PrecheckRemove(ctx context.Context, repoRoot, worktreeDir, baseBranch, workBranch string) (dirtyFiles int, unmergedCommits int, err error) {
	if statusOut, sErr := runGit(ctx, worktreeDir, "status", "--porcelain"); sErr == nil {
		for _, line := range strings.Split(statusOut, "\n") {
			if strings.TrimSpace(line) != "" {
				dirtyFiles++
			}
		}
	}
	if baseBranch != "" && workBranch != "" && baseBranch != workBranch {
		if revOut, rErr := runGit(ctx, repoRoot, "rev-list", "--count", baseBranch+".."+workBranch); rErr == nil {
			if n, convErr := strconv.Atoi(strings.TrimSpace(revOut)); convErr == nil {
				unmergedCommits = n
			}
		}
	}
	return dirtyFiles, unmergedCommits, nil
}

// RemoveWorktree removes a managed git worktree and prunes stale administrative records.
func RemoveWorktree(ctx context.Context, repoRoot, worktreeDir string, force bool) error {
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, worktreeDir)
	_, err := runGit(ctx, repoRoot, args...)
	_, _ = runGit(ctx, repoRoot, "worktree", "prune")
	if err != nil {
		// If directory is already gone on disk, prune alone suffices.
		if _, statErr := os.Stat(worktreeDir); errors.Is(statErr, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return nil
}

// DrainPendingCleanup silently retries deleting worktree directories that were previously locked
// (e.g. held open by an external editor or gopls on Windows).
func DrainPendingCleanup(ctx context.Context, st *store.Store) {
	if st == nil {
		return
	}
	for _, entry := range st.ListPendingCleanup() {
		if ctx.Err() != nil {
			return
		}
		if err := RemoveWorktree(ctx, entry.RepoRoot, entry.WorktreeDir, true); err == nil {
			_ = st.RemovePendingCleanup(entry.WorktreeDir)
		}
	}
}

func syncLocalEnvFiles(repoRoot, worktreeDir string, extraPatterns []string) {
	patterns := []string{".env", ".env.local"}
	if raw, err := os.ReadFile(filepath.Join(repoRoot, ".worktreeinclude")); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			patterns = append(patterns, trimmed)
		}
	}
	patterns = append(patterns, extraPatterns...)

	seen := make(map[string]struct{}, len(patterns))
	for _, pat := range patterns {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		matches, err := filepath.Glob(filepath.Join(repoRoot, pat))
		if err != nil {
			continue
		}
		for _, src := range matches {
			if _, ok := seen[src]; ok {
				continue
			}
			seen[src] = struct{}{}
			info, statErr := os.Stat(src)
			if statErr != nil || info.IsDir() {
				continue
			}
			rel, relErr := filepath.Rel(repoRoot, src)
			if relErr != nil || strings.HasPrefix(rel, "..") {
				continue
			}
			dst := filepath.Join(worktreeDir, rel)
			_ = os.MkdirAll(filepath.Dir(dst), 0o750)
			_ = copySmallFile(src, dst)
		}
	}
}

func copySmallFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, io.LimitReader(in, 4<<20))
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func sanitizeSlug(raw string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "task"
	}
	return out
}

func isDriveOrFSRoot(dir string) bool {
	clean := filepath.Clean(dir)
	return filepath.Dir(clean) == clean
}

func isCloudSyncPath(dir string) bool {
	lower := strings.ToLower(filepath.ToSlash(dir))
	markers := []string{"onedrive", "dropbox", "icloud", "google drive", "googledrive", "mobile documents/com~apple~clouddocs"}
	for _, m := range markers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

func isParentMonorepoRoot(dir string) bool {
	for _, marker := range []string{".git", "go.work"} {
		if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
			return true
		}
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		if strings.Contains(string(raw), `"workspaces"`) {
			return true
		}
	}
	return false
}

func isDirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".em-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}
