package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
)

// RevertWorkingHunk reverts a single 0-indexed unified diff hunk from relPath in working-tree mode.
// Strictly preserves 3-line unified context and runs `git apply --reverse --check -` preflight
// (NEVER uses --unidiff-zero) to guarantee drift-safe partial reverts (TECH_SPEC_WORKBENCH §5.2).
func RevertWorkingHunk(ctx context.Context, workDir, relPath string, hunkIndex int) error {
	if strings.TrimSpace(workDir) == "" || strings.TrimSpace(relPath) == "" {
		return errors.New("workDir and relPath are required")
	}
	if hunkIndex < 0 {
		return fmt.Errorf("invalid hunk index: %d", hunkIndex)
	}

	rawDiff, err := runGit(ctx, workDir, "diff", "--unified=3", "--no-color", "HEAD", "--", relPath)
	if err != nil {
		return err
	}
	patch, err := extractSingleHunkPatch(rawDiff, hunkIndex)
	if err != nil {
		return err
	}

	// 1. Preflight check (without --unidiff-zero) so drifted code never corrupts neighboring lines.
	if err := runGitWithStdin(ctx, workDir, patch, "apply", "--reverse", "--check", "-"); err != nil {
		return fmt.Errorf("单块回滚预检失败（文件可能已变化，请刷新 Diff 后重试）: %w", err)
	}
	// 2. Apply exact reverse patch.
	if err := runGitWithStdin(ctx, workDir, patch, "apply", "--reverse", "-"); err != nil {
		return fmt.Errorf("单块回滚失败: %w", err)
	}
	return nil
}

// extractSingleHunkPatch extracts the file header + the Nth `@@ ... @@` hunk from a unified diff.
func extractSingleHunkPatch(unifiedDiff string, hunkIndex int) (string, error) {
	lines := strings.Split(strings.ReplaceAll(unifiedDiff, "\r\n", "\n"), "\n")
	var header []string
	var hunks [][]string
	var curHunk []string
	inHunks := false

	for _, line := range lines {
		if strings.HasPrefix(line, "@@ ") {
			inHunks = true
			if len(curHunk) > 0 {
				hunks = append(hunks, curHunk)
			}
			curHunk = []string{line}
			continue
		}
		if !inHunks {
			header = append(header, line)
		} else {
			curHunk = append(curHunk, line)
		}
	}
	if len(curHunk) > 0 {
		hunks = append(hunks, curHunk)
	}
	if len(hunks) == 0 {
		return "", errors.New("no revertible hunks found in working diff")
	}
	if hunkIndex >= len(hunks) {
		return "", fmt.Errorf("hunk index %d out of range (total %d)", hunkIndex, len(hunks))
	}

	var b strings.Builder
	for _, h := range header {
		b.WriteString(h)
		b.WriteByte('\n')
	}
	hunkLines := hunks[hunkIndex]
	for i, l := range hunkLines {
		// Drop trailing empty split element after final newline.
		if i == len(hunkLines)-1 && l == "" {
			continue
		}
		b.WriteString(l)
		b.WriteByte('\n')
	}
	return b.String(), nil
}

// QuickGitCommit stages all changes in workDir and creates a commit with message.
func QuickGitCommit(ctx context.Context, workDir, message string) error {
	msg := strings.TrimSpace(message)
	if msg == "" {
		return errors.New("提交说明不能为空")
	}
	if _, err := runGit(ctx, workDir, "add", "-A"); err != nil {
		return err
	}
	if _, err := runGit(ctx, workDir, "commit", "-m", msg); err != nil {
		return err
	}
	return nil
}

// QuickGitMergeBack merges workBranch back into baseBranch inside repoRoot (requiring a clean target).
func QuickGitMergeBack(ctx context.Context, repoRoot, workBranch, baseBranch string) error {
	if strings.TrimSpace(repoRoot) == "" || strings.TrimSpace(workBranch) == "" || strings.TrimSpace(baseBranch) == "" {
		return errors.New("repoRoot, workBranch, and baseBranch are required")
	}
	st, err := runGit(ctx, repoRoot, "status", "--porcelain")
	if err != nil {
		return err
	}
	if strings.TrimSpace(st) != "" {
		return errors.New("主仓库存在未提交改动，请先清理后再合并回基线分支")
	}
	if _, err := runGit(ctx, repoRoot, "checkout", baseBranch); err != nil {
		return err
	}
	if _, err := runGit(ctx, repoRoot, "merge", "--no-ff", workBranch, "-m", fmt.Sprintf("merge: %s into %s", workBranch, baseBranch)); err != nil {
		return err
	}
	return nil
}

func runGitWithStdin(ctx context.Context, dir, stdinText string, args ...string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cmdCtx, cancel := context.WithTimeout(ctx, gitCmdTimeout)
	defer cancel()

	fullArgs := append([]string{"-C", dir}, args...)
	cmd := execGitCommand(cmdCtx, fullArgs...)
	cmd.Stdin = strings.NewReader(stdinText)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(out.String()))
	}
	return nil
}
