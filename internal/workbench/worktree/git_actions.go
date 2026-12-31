package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
)

func validateGitFilePath(workDir, relPath string) (absPath, cleanRel string, err error) {
	absPath, cleanRel, err = ResolveWorkspacePath(workDir, relPath)
	if err != nil {
		return "", "", err
	}
	if cleanRel == "." || isGitInternalRelPath(cleanRel) {
		return "", "", fmt.Errorf("refusing git operation on protected path: %s", cleanRel)
	}
	return absPath, cleanRel, nil
}

// StageFile stages a single workspace file (additions, modifications, or deletions).
func StageFile(ctx context.Context, workDir, relPath string) error {
	_, cleanRel, err := validateGitFilePath(workDir, relPath)
	if err != nil {
		return err
	}
	_, err = runGit(ctx, workDir, "add", "-A", "--", cleanRel)
	return err
}

// UnstageFile removes a single file's staged changes from the Git index without modifying the working tree.
func UnstageFile(ctx context.Context, workDir, relPath string) error {
	_, cleanRel, err := validateGitFilePath(workDir, relPath)
	if err != nil {
		return err
	}
	if _, headErr := runGit(ctx, workDir, "rev-parse", "--verify", "HEAD"); headErr == nil {
		_, err = runGit(ctx, workDir, "reset", "HEAD", "--", cleanRel)
		return err
	}
	_, err = runGit(ctx, workDir, "rm", "--cached", "--", cleanRel)
	return err
}

// DiscardFile discards local changes for a single workspace file.
// Untracked files ("?") are removed after verifying they are not directories; tracked files
// present in HEAD are restored from HEAD; newly staged files absent from HEAD are unstaged and removed.
func DiscardFile(ctx context.Context, workDir, relPath, status string) error {
	absPath, cleanRel, err := validateGitFilePath(workDir, relPath)
	if err != nil {
		return err
	}
	if strings.TrimSpace(status) == "?" {
		return removeNonDirFile(absPath, cleanRel)
	}
	if _, headErr := runGit(ctx, workDir, "cat-file", "-e", "HEAD:"+cleanRel); headErr == nil {
		_, err = runGit(ctx, workDir, "checkout", "HEAD", "--", cleanRel)
		return err
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	_ = UnstageFile(ctx, workDir, cleanRel)
	return removeNonDirFile(absPath, cleanRel)
}

func removeNonDirFile(absPath, cleanRel string) error {
	info, err := os.Lstat(absPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("refusing to discard directory: %s", cleanRel)
	}
	if err := os.Remove(absPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// QuickGitCommitStaged creates a commit containing only currently staged index changes.
func QuickGitCommitStaged(ctx context.Context, workDir, message string) error {
	if strings.TrimSpace(workDir) == "" {
		return errors.New("workDir is required")
	}
	msg := strings.TrimSpace(message)
	if msg == "" {
		return errors.New("提交说明不能为空")
	}
	stagedRaw, err := runGitRaw(ctx, workDir, "diff", "--cached", "--name-only")
	if err != nil {
		return fmt.Errorf("检查已暂存变更失败: %w", err)
	}
	if strings.TrimSpace(string(stagedRaw)) == "" {
		return errors.New("暂无已暂存的变更可提交")
	}
	_, err = runGit(ctx, workDir, "commit", "-m", msg)
	return err
}
