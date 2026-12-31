package worktree

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const defaultWorkspaceDirMode fs.FileMode = 0o750

// CreateWorkspaceFile atomically creates a new empty file at relPath inside workDir,
// creating missing parent directories as needed. It rejects path escapes, protected
// paths (., .git), symlink escapes, and existing targets.
func CreateWorkspaceFile(workDir, relPath string) (cleanRel string, err error) {
	absPath, cleanRel, err := validateGitFilePath(workDir, relPath)
	if err != nil {
		return "", err
	}
	if _, statErr := os.Lstat(absPath); statErr == nil {
		return "", fmt.Errorf("目标已存在: %s: %w", cleanRel, os.ErrExist)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", statErr
	}

	if err := os.MkdirAll(filepath.Dir(absPath), defaultWorkspaceDirMode); err != nil {
		return "", err
	}
	f, err := os.OpenFile(absPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	if closeErr := f.Close(); closeErr != nil {
		return "", closeErr
	}
	return cleanRel, nil
}

// CreateWorkspaceDir creates a new directory (and any missing parents) at relPath
// inside workDir. It rejects path escapes, protected paths (., .git), symlink escapes,
// and existing targets.
func CreateWorkspaceDir(workDir, relPath string) (cleanRel string, err error) {
	absPath, cleanRel, err := validateGitFilePath(workDir, relPath)
	if err != nil {
		return "", err
	}
	if _, statErr := os.Lstat(absPath); statErr == nil {
		return "", fmt.Errorf("目标已存在: %s: %w", cleanRel, os.ErrExist)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", statErr
	}

	if err := os.MkdirAll(absPath, defaultWorkspaceDirMode); err != nil {
		return "", err
	}
	return cleanRel, nil
}

// RenameWorkspacePath moves or renames a file or directory within workDir.
// It supports case-only renames on case-insensitive filesystems while rejecting
// destination collisions, moving a directory into itself, and protected/escaping paths.
func RenameWorkspacePath(workDir, oldRel, newRel string) (cleanNewRel string, err error) {
	oldAbs, cleanOld, err := validateGitFilePath(workDir, oldRel)
	if err != nil {
		return "", err
	}
	newAbs, cleanNew, err := validateGitFilePath(workDir, newRel)
	if err != nil {
		return "", err
	}
	if cleanOld == cleanNew {
		return cleanNew, nil
	}
	if strings.HasPrefix(cleanNew+"/", cleanOld+"/") {
		return "", fmt.Errorf("不能将目录移动到其自身内部: %s", cleanNew)
	}

	oldInfo, err := os.Lstat(oldAbs)
	if err != nil {
		return "", err
	}
	if oldInfo.IsDir() && hasSameFileAncestor(oldInfo, newAbs) {
		return "", fmt.Errorf("不能将目录移动到其自身内部: %s", cleanNew)
	}

	caseOnlyRename := strings.EqualFold(cleanOld, cleanNew) && cleanOld != cleanNew
	if newInfo, statErr := os.Lstat(newAbs); statErr == nil {
		if !caseOnlyRename || !os.SameFile(oldInfo, newInfo) {
			return "", fmt.Errorf("目标已存在: %s: %w", cleanNew, os.ErrExist)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", statErr
	}

	if err := os.MkdirAll(filepath.Dir(newAbs), defaultWorkspaceDirMode); err != nil {
		return "", err
	}
	if err := os.Rename(oldAbs, newAbs); err != nil {
		return "", err
	}
	return cleanNew, nil
}

func hasSameFileAncestor(dirInfo os.FileInfo, targetAbs string) bool {
	cur := filepath.Dir(targetAbs)
	for {
		if info, err := os.Lstat(cur); err == nil && os.SameFile(dirInfo, info) {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

// DeleteWorkspacePath removes a file, symlink, or directory within workDir.
// Symlinks are unlinked directly without following them into os.RemoveAll.
func DeleteWorkspacePath(workDir, relPath string) error {
	absPath, _, err := validateGitFilePath(workDir, relPath)
	if err != nil {
		return err
	}
	fi, err := os.Lstat(absPath)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return os.Remove(absPath)
	}
	if !fi.IsDir() {
		return os.Remove(absPath)
	}
	return os.RemoveAll(absPath)
}
