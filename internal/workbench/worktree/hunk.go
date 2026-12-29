package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

type lineRange struct {
	start int
	end   int
}

func (r lineRange) overlaps(start, end int) bool {
	return r.start <= end && start <= r.end
}

// RevertWorkingHunkByLines reverts only the git unified diff hunk(s) whose actual changed lines
// (excluding untouched 3-line context) overlap the 1-based right-side line range [rightStart, rightEnd].
// Pure-deletion hunks are represented by their 1-based insertion anchor line (0 at start-of-file).
func RevertWorkingHunkByLines(ctx context.Context, workDir, relPath string, rightStart, rightEnd int) error {
	if strings.TrimSpace(workDir) == "" || strings.TrimSpace(relPath) == "" {
		return errors.New("workDir and relPath are required")
	}
	if rightStart < 0 || rightEnd < rightStart {
		return fmt.Errorf("invalid right-side line range: [%d, %d]", rightStart, rightEnd)
	}
	rawDiffBytes, err := runGitRaw(ctx, workDir, "diff", "--unified=3", "--no-color", "HEAD", "--", relPath)
	if err != nil {
		return err
	}
	patch, err := extractOverlappingHunksPatch(string(rawDiffBytes), rightStart, rightEnd)
	if err != nil {
		return err
	}
	return applyReversePatch(ctx, workDir, patch)
}

func applyReversePatch(ctx context.Context, workDir, patch string) error {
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

	rawDiffBytes, err := runGitRaw(ctx, workDir, "diff", "--unified=3", "--no-color", "HEAD", "--", relPath)
	if err != nil {
		return err
	}
	patch, err := extractSingleHunkPatch(string(rawDiffBytes), hunkIndex)
	if err != nil {
		return err
	}

	// 1. Preflight check + apply reverse patch.
	return applyReversePatch(ctx, workDir, patch)
}

func splitUnifiedDiff(unifiedDiff string) ([]string, [][]string) {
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
	return header, hunks
}

func buildPatchFromHunks(header []string, selected [][]string) string {
	var b strings.Builder
	for _, h := range header {
		b.WriteString(h)
		b.WriteByte('\n')
	}
	for _, hunkLines := range selected {
		for i, l := range hunkLines {
			if i == len(hunkLines)-1 && l == "" {
				continue
			}
			b.WriteString(l)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// extractSingleHunkPatch extracts the file header + the Nth `@@ ... @@` hunk from a unified diff.
func extractSingleHunkPatch(unifiedDiff string, hunkIndex int) (string, error) {
	header, hunks := splitUnifiedDiff(unifiedDiff)
	if len(hunks) == 0 {
		return "", errors.New("no revertible hunks found in working diff")
	}
	if hunkIndex >= len(hunks) {
		return "", fmt.Errorf("hunk index %d out of range (total %d)", hunkIndex, len(hunks))
	}
	return buildPatchFromHunks(header, [][]string{hunks[hunkIndex]}), nil
}

func extractOverlappingHunksPatch(unifiedDiff string, rightStart, rightEnd int) (string, error) {
	header, hunks := splitUnifiedDiff(unifiedDiff)
	if len(hunks) == 0 {
		return "", errors.New("no revertible hunks found in working diff")
	}
	var selected [][]string
	for _, h := range hunks {
		if filtered, ok := filterGitHunkForRightRange(h, rightStart, rightEnd); ok {
			selected = append(selected, filtered)
		}
	}
	if len(selected) == 0 {
		return "", fmt.Errorf("未找到与右侧第 %d-%d 行重叠的可回滚代码块（请刷新 Diff 后重试）", rightStart, rightEnd)
	}
	return buildPatchFromHunks(header, selected), nil
}

func parseHunkHeaderStarts(headerLine string) (oldStart, newStart int, ok bool) {
	// Format: @@ -oldStart[,oldCount] +newStart[,newCount] @@
	parseAfter := func(marker string) (int, bool) {
		idx := strings.Index(headerLine, marker)
		if idx < 0 {
			return 0, false
		}
		rest := headerLine[idx+len(marker):]
		if end := strings.IndexAny(rest, ", "); end >= 0 {
			rest = rest[:end]
		}
		n, err := strconv.Atoi(rest)
		return n, err == nil
	}
	oldStart, okOld := parseAfter(" -")
	newStart, okNew := parseAfter(" +")
	return oldStart, newStart, okOld && okNew
}

func projectHunkRun(runLines []string, keepChange bool) (out []string, oldDelta, newDelta int) {
	prevKept := false
	for _, rl := range runLines {
		if strings.HasPrefix(rl, `\`) {
			if prevKept {
				out = append(out, rl)
			}
			continue
		}
		switch rl[0] {
		case '-':
			if keepChange {
				out = append(out, rl)
				oldDelta++
				prevKept = true
			} else {
				prevKept = false
			}
		case '+':
			if keepChange {
				out = append(out, rl)
			} else {
				out = append(out, " "+rl[1:])
				oldDelta++
			}
			newDelta++
			prevKept = true
		}
	}
	return out, oldDelta, newDelta
}

func filterGitHunkForRightRange(hunkLines []string, rightStart, rightEnd int) ([]string, bool) {
	if len(hunkLines) == 0 {
		return nil, false
	}
	oldStart, newStart, ok := parseHunkHeaderStarts(hunkLines[0])
	if !ok {
		return nil, false
	}
	var out, runLines []string
	newLine, oldCount, newCount := newStart, 0, 0
	matched, inRun, hasPlus := false, false, false
	runMin, runMax, delAnchor := 0, 0, 0
	flush := func() {
		if !inRun {
			return
		}
		r := lineRange{start: delAnchor, end: delAnchor}
		if hasPlus {
			r = lineRange{start: runMin, end: runMax}
		}
		keep := r.overlaps(rightStart, rightEnd)
		if keep {
			matched = true
		}
		projected, od, nd := projectHunkRun(runLines, keep)
		out = append(out, projected...)
		oldCount += od
		newCount += nd
		runLines = runLines[:0]
		inRun, hasPlus = false, false
	}
	body := hunkLines[1:]
	for i, line := range body {
		if line == "" && i == len(body)-1 || line == "" {
			continue
		}
		if strings.HasPrefix(line, `\`) {
			if inRun {
				runLines = append(runLines, line)
			} else {
				out = append(out, line)
			}
			continue
		}
		switch line[0] {
		case ' ':
			flush()
			out = append(out, line)
			oldCount++
			newCount++
			newLine++
		case '+':
			if !inRun || !hasPlus {
				inRun, hasPlus = true, true
				runMin, runMax = newLine, newLine
			} else {
				runMax = newLine
			}
			runLines = append(runLines, line)
			newLine++
		case '-':
			if !inRun {
				inRun = true
				delAnchor = max(newLine-1, 0)
			}
			runLines = append(runLines, line)
		}
	}
	flush()
	if !matched {
		return nil, false
	}
	if oldStart == 0 && oldCount > 0 {
		oldStart = 1
	}
	header := fmt.Sprintf("@@ -%d,%d +%d,%d @@", oldStart, oldCount, newStart, newCount)
	return append([]string{header}, out...), true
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
// On merge conflict or failure it aborts the merge and restores the repository's original branch.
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
	origBranchRaw, _ := runGit(ctx, repoRoot, "rev-parse", "--abbrev-ref", "HEAD")
	origBranch := strings.TrimSpace(origBranchRaw)
	if origBranch == "HEAD" {
		origBranch = ""
	}
	if _, err := runGit(ctx, repoRoot, "checkout", baseBranch); err != nil {
		return err
	}
	if _, err := runGit(ctx, repoRoot, "merge", "--no-ff", workBranch, "-m", fmt.Sprintf("merge: %s into %s", workBranch, baseBranch)); err != nil {
		_, _ = runGit(ctx, repoRoot, "merge", "--abort")
		if origBranch != "" && origBranch != baseBranch {
			_, _ = runGit(ctx, repoRoot, "checkout", origBranch)
		}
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
