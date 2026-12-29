package worktree

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const MaxDiffFileBytes = 2 << 20 // 2 MiB per side cap for CodeDiff

type DiffMode string

const (
	DiffModeWorking DiffMode = "working" // Uncommitted changes vs HEAD
	DiffModeBranch  DiffMode = "branch"  // All branch changes vs merge-base(HEAD, baseBranch)
)

type DiffFileSummary struct {
	Path     string `json:"path"`
	Status   string `json:"status"` // "M" | "A" | "D" | "R" | "?"
	Added    int    `json:"added"`
	Deleted  int    `json:"deleted"`
	Binary   bool   `json:"binary,omitempty"`
	TooLarge bool   `json:"too_large,omitempty"`
}

type FileDiffContent struct {
	Path           string
	Language       string
	LeftText       string
	RightText      string
	Binary         bool
	TooLarge       bool
	TooLargeReason string
}

// ComputeDiffSummary builds the changed file list and line counts for either working-tree
// changes (vs HEAD) or full-branch changes (vs merge-base with baseBranch).
func ComputeDiffSummary(ctx context.Context, workDir, baseBranch string, mode DiffMode) ([]DiffFileSummary, error) {
	if strings.TrimSpace(workDir) == "" {
		return nil, nil
	}

	byPath := make(map[string]*DiffFileSummary)
	ensure := func(p, status string) *DiffFileSummary {
		p = filepath.ToSlash(strings.TrimSpace(p))
		if p == "" {
			return nil
		}
		if cur, ok := byPath[p]; ok {
			if cur.Status == "" && status != "" {
				cur.Status = status
			}
			return cur
		}
		item := &DiffFileSummary{Path: p, Status: status}
		byPath[p] = item
		return item
	}

	// 1. Always collect uncommitted & untracked files via porcelain -z (stdout only to ignore stderr CRLF warnings).
	if stRaw, err := runGitRaw(ctx, workDir, "status", "--porcelain=v1", "-uall", "-z"); err == nil && len(stRaw) > 0 {
		entries := strings.Split(string(stRaw), "\x00")
		for i := 0; i < len(entries); i++ {
			e := entries[i]
			if len(e) < 4 {
				continue
			}
			xy := e[:2]
			pathPart := e[3:]
			// Renamed entries include an extra NUL-terminated original path.
			if xy[0] == 'R' || xy[1] == 'R' || xy[0] == 'C' || xy[1] == 'C' {
				i++
			}
			status := classifyPorcelainXY(xy)
			item := ensure(pathPart, status)
			if item != nil && status == "?" {
				// Count lines for untracked text files if small enough.
				if data, rErr := os.ReadFile(filepath.Join(workDir, filepath.FromSlash(pathPart))); rErr == nil {
					if len(data) > MaxDiffFileBytes {
						item.TooLarge = true
					} else if isBinaryBytes(data) {
						item.Binary = true
					} else if len(data) > 0 {
						item.Added = bytes.Count(data, []byte{'\n'}) + 1
						if data[len(data)-1] == '\n' {
							item.Added--
						}
					}
				}
			}
		}
	}

	// 2. Collect numstat against HEAD (working) or merge-base (branch).
	baseRef := "HEAD"
	if mode == DiffModeBranch && strings.TrimSpace(baseBranch) != "" {
		if mb, err := resolveMergeBase(ctx, workDir, baseBranch); err == nil && mb != "" {
			baseRef = mb
		}
	}

	numRaw, err := runGitRaw(ctx, workDir, "diff", "--numstat", "-z", "--no-renames", baseRef)
	if err != nil {
		// Unborn HEAD fallback: compare working tree against index.
		numRaw, _ = runGitRaw(ctx, workDir, "diff", "--numstat", "-z", "--no-renames")
	}
	for _, entry := range strings.Split(string(numRaw), "\x00") {
		if entry == "" {
			continue
		}
		parts := strings.SplitN(entry, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		p := parts[2]
		item := ensure(p, "M")
		if item == nil {
			continue
		}
		addStr := strings.TrimSpace(parts[0])
		delStr := strings.TrimSpace(parts[1])
		if addStr == "-" || delStr == "-" {
			item.Binary = true
			continue
		}
		if a, err := strconv.Atoi(addStr); err == nil {
			item.Added = a
		}
		if d, err := strconv.Atoi(delStr); err == nil {
			item.Deleted = d
		}
	}

	out := make([]DiffFileSummary, 0, len(byPath))
	for _, v := range byPath {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Path < out[j].Path
	})
	return out, nil
}

// LoadFileDiff loads the full left (baseline) and right (current workspace) texts of relPath
// ready to pass directly into Viva's components.DiffCodeLines(left, right) (TECH_SPEC_WORKBENCH §5.2).
func LoadFileDiff(ctx context.Context, workDir, baseBranch, relPath string, mode DiffMode) (FileDiffContent, error) {
	rel := filepath.ToSlash(strings.TrimSpace(relPath))
	res := FileDiffContent{
		Path:     rel,
		Language: filepath.Base(rel),
	}
	if rel == "" {
		return res, errors.New("relPath is required")
	}

	baseRef := "HEAD"
	if mode == DiffModeBranch && strings.TrimSpace(baseBranch) != "" {
		if mb, err := resolveMergeBase(ctx, workDir, baseBranch); err == nil && mb != "" {
			baseRef = mb
		}
	}

	// Left side: baseline git object (empty if file is newly added/untracked).
	leftRaw, errLeft := runGitRaw(ctx, workDir, "show", baseRef+":"+rel)
	if errLeft != nil {
		leftRaw = nil
	}

	// Right side: current working tree file on disk (empty if deleted).
	diskPath := filepath.Join(workDir, filepath.FromSlash(rel))
	rightRaw, errRight := os.ReadFile(diskPath)
	if errRight != nil {
		if !errors.Is(errRight, os.ErrNotExist) {
			return res, errRight
		}
		rightRaw = nil
	}

	if len(leftRaw) > MaxDiffFileBytes || len(rightRaw) > MaxDiffFileBytes {
		res.TooLarge = true
		res.TooLargeReason = "文件体积超过 2 MiB，已跳过逐行 Diff 以保持零卡顿"
		return res, nil
	}
	if isBinaryBytes(leftRaw) || isBinaryBytes(rightRaw) {
		res.Binary = true
		return res, nil
	}

	res.LeftText = normalizeLineEndings(string(leftRaw))
	res.RightText = normalizeLineEndings(string(rightRaw))
	return res, nil
}

func resolveMergeBase(ctx context.Context, workDir, baseBranch string) (string, error) {
	out, err := runGit(ctx, workDir, "merge-base", "HEAD", baseBranch)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func runGitRaw(ctx context.Context, dir string, args ...string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmdCtx, cancel := context.WithTimeout(ctx, gitCmdTimeout)
	defer cancel()

	fullArgs := append([]string{"-C", dir}, args...)
	cmd := execGitCommand(cmdCtx, fullArgs...)
	return cmd.Output()
}

func classifyPorcelainXY(xy string) string {
	switch {
	case xy == "??":
		return "?"
	case strings.Contains(xy, "D"):
		return "D"
	case strings.Contains(xy, "A"):
		return "A"
	case strings.Contains(xy, "R"):
		return "R"
	default:
		return "M"
	}
}

func isBinaryBytes(b []byte) bool {
	limit := len(b)
	if limit > 8192 {
		limit = 8192
	}
	return bytes.IndexByte(b[:limit], 0) >= 0
}

func normalizeLineEndings(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}
