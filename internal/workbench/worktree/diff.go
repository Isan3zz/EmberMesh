package worktree

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	MaxDiffFileBytes   = 2 << 20 // 2 MiB per side cap for CodeDiff
	diffTooLargeReason = "文件体积超过 2 MiB，已跳过逐行 Diff 以保持零卡顿"
)

type DiffMode string

const (
	DiffModeWorking  DiffMode = "working"   // Uncommitted changes vs HEAD
	DiffModeStaged   DiffMode = "staged"    // Staged index changes vs HEAD
	DiffModeBranch   DiffMode = "branch"    // All branch changes vs merge-base(HEAD, baseBranch)
	DiffModeLastTurn DiffMode = "last_turn" // Working changes filtered to files touched in the latest turn
)

type DiffFileSummary struct {
	Path     string `json:"path"`
	Status   string `json:"status"` // "M" | "A" | "D" | "R" | "?"
	Added    int    `json:"added"`
	Deleted  int    `json:"deleted"`
	Staged   bool   `json:"staged,omitempty"`
	Unstaged bool   `json:"unstaged,omitempty"`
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

// ComputeDiffSummary builds the changed file list and line counts for working-tree
// changes (vs HEAD), staged index changes (vs HEAD), last-turn working changes,
// or full-branch changes (vs merge-base with baseBranch).
func ComputeDiffSummary(ctx context.Context, workDir, baseBranch string, mode DiffMode) ([]DiffFileSummary, error) {
	if strings.TrimSpace(workDir) == "" {
		return nil, nil
	}
	if mode == DiffModeStaged {
		return computeStagedDiffSummary(ctx, workDir)
	}

	byPath := make(map[string]*DiffFileSummary)
	collectPorcelainStatuses(ctx, workDir, byPath)
	baseRef := resolveDiffBaseRef(ctx, workDir, baseBranch, mode)
	if mode == DiffModeBranch {
		if nsRaw, err := runGitRaw(ctx, workDir, "diff", "--name-status", "-z", "--no-renames", baseRef); err == nil && len(nsRaw) > 0 {
			applyNameStatusZ(nsRaw, byPath)
		}
	}
	collectWorkingNumstat(ctx, workDir, baseRef, byPath)
	return sortDiffSummaries(byPath), nil
}

// ComputeWorkingStatusMap returns a relPath -> git status map for current working-tree
// and index changes (returning nil if clean or not a git repository).
func ComputeWorkingStatusMap(ctx context.Context, workDir string) map[string]string {
	if strings.TrimSpace(workDir) == "" {
		return nil
	}
	byPath := make(map[string]*DiffFileSummary)
	collectPorcelainEntries(ctx, workDir, byPath, false)
	if len(byPath) == 0 {
		return nil
	}
	out := make(map[string]string, len(byPath))
	for p, item := range byPath {
		if item != nil && item.Status != "" {
			out[p] = item.Status
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// FilterDiffSummaries returns a filtered slice preserving sort order where the normalized
// relative path of each entry exists in allowPaths.
func FilterDiffSummaries(files []DiffFileSummary, allowPaths map[string]struct{}) []DiffFileSummary {
	if len(files) == 0 || len(allowPaths) == 0 {
		return nil
	}
	allowed := make(map[string]struct{}, len(allowPaths))
	for p := range allowPaths {
		if norm := normalizeRel(p); norm != "" {
			allowed[norm] = struct{}{}
		}
	}
	if len(allowed) == 0 {
		return nil
	}
	var out []DiffFileSummary
	for _, f := range files {
		if _, ok := allowed[normalizeRel(f.Path)]; ok {
			out = append(out, f)
		}
	}
	return out
}

func normalizeRel(p string) string {
	s := strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	s = strings.TrimPrefix(s, "./")
	if s == "" || s == "." {
		return ""
	}
	cleaned := path.Clean(s)
	if cleaned == "." {
		return ""
	}
	return cleaned
}

func ensureSummary(byPath map[string]*DiffFileSummary, p, status string) *DiffFileSummary {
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

func sortDiffSummaries(byPath map[string]*DiffFileSummary) []DiffFileSummary {
	out := make([]DiffFileSummary, 0, len(byPath))
	for _, v := range byPath {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Path < out[j].Path
	})
	return out
}

func resolveDiffBaseRef(ctx context.Context, workDir, baseBranch string, mode DiffMode) string {
	if mode == DiffModeBranch && strings.TrimSpace(baseBranch) != "" {
		if mb, err := resolveMergeBase(ctx, workDir, baseBranch); err == nil && mb != "" {
			return mb
		}
	}
	return "HEAD"
}

func collectPorcelainStatuses(ctx context.Context, workDir string, byPath map[string]*DiffFileSummary) {
	collectPorcelainEntries(ctx, workDir, byPath, true)
}

func collectPorcelainEntries(ctx context.Context, workDir string, byPath map[string]*DiffFileSummary, withUntrackedStats bool) {
	stRaw, err := runGitRaw(ctx, workDir, "status", "--porcelain=v1", "-uall", "-z")
	if err != nil || len(stRaw) == 0 {
		return
	}
	entries := strings.Split(string(stRaw), "\x00")
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		xy := e[:2]
		pathPart := e[3:]
		// Renamed/copied entries include an extra NUL-terminated original path.
		if xy[0] == 'R' || xy[1] == 'R' || xy[0] == 'C' || xy[1] == 'C' {
			i++
		}
		status := classifyPorcelainXY(xy)
		item := ensureSummary(byPath, pathPart, status)
		if item == nil {
			continue
		}
		if xy == "??" {
			item.Staged = false
			item.Unstaged = true
			if withUntrackedStats {
				populateUntrackedStats(workDir, pathPart, item)
			}
			continue
		}
		item.Staged = xy[0] != ' ' && xy[0] != '?'
		item.Unstaged = xy[1] != ' ' && xy[1] != '?'
	}
}

func populateUntrackedStats(workDir, pathPart string, item *DiffFileSummary) {
	// Stat size BEFORE reading so oversized untracked files never OOM.
	fullPath := filepath.Join(workDir, filepath.FromSlash(pathPart))
	data, tooLarge, rErr := readFileCapped(fullPath, MaxDiffFileBytes)
	if rErr != nil {
		return
	}
	if tooLarge {
		item.TooLarge = true
		return
	}
	if isBinaryBytes(data) {
		item.Binary = true
		return
	}
	if len(data) > 0 {
		item.Added = bytes.Count(data, []byte{'\n'}) + 1
		if data[len(data)-1] == '\n' {
			item.Added--
		}
	}
}

func collectWorkingNumstat(ctx context.Context, workDir, baseRef string, byPath map[string]*DiffFileSummary) {
	numRaw, err := runGitRaw(ctx, workDir, "diff", "--numstat", "-z", "--no-renames", baseRef)
	if err == nil {
		applyNumstat(numRaw, byPath)
		return
	}
	// Unborn HEAD fallback: merge both staged (index vs empty) and unstaged (working tree vs index) numstats.
	if cachedRaw, cErr := runGitRaw(ctx, workDir, "diff", "--cached", "--numstat", "-z", "--no-renames"); cErr == nil && len(cachedRaw) > 0 {
		applyNumstat(cachedRaw, byPath)
	}
	if wtRaw, wErr := runGitRaw(ctx, workDir, "diff", "--numstat", "-z", "--no-renames"); wErr == nil && len(wtRaw) > 0 {
		applyNumstat(wtRaw, byPath)
	}
}

func computeStagedDiffSummary(ctx context.Context, workDir string) ([]DiffFileSummary, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	byPath := make(map[string]*DiffFileSummary)
	if nsRaw, err := runGitRaw(ctx, workDir, "diff", "--cached", "--name-status", "-z", "--no-renames"); err == nil && len(nsRaw) > 0 {
		applyNameStatusZ(nsRaw, byPath)
	}
	if numRaw, err := runGitRaw(ctx, workDir, "diff", "--cached", "--numstat", "-z", "--no-renames"); err == nil && len(numRaw) > 0 {
		applyNumstat(numRaw, byPath)
	}
	for _, item := range byPath {
		item.Staged = true
		item.Unstaged = false
	}
	return sortDiffSummaries(byPath), nil
}

func applyNameStatusZ(raw []byte, byPath map[string]*DiffFileSummary) {
	tokens := strings.Split(string(raw), "\x00")
	for i := 0; i+1 < len(tokens); i += 2 {
		st := strings.TrimSpace(tokens[i])
		if st == "" {
			break
		}
		ensureSummary(byPath, tokens[i+1], normalizeNameStatusCode(st))
	}
}

func normalizeNameStatusCode(st string) string {
	switch st[0] {
	case 'A', 'C':
		return "A"
	case 'D':
		return "D"
	case 'R':
		return "R"
	default:
		return "M"
	}
}

func applyNumstat(numRaw []byte, byPath map[string]*DiffFileSummary) {
	for _, entry := range strings.Split(string(numRaw), "\x00") {
		if entry == "" {
			continue
		}
		parts := strings.SplitN(entry, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		item := ensureSummary(byPath, parts[2], "M")
		if item == nil {
			continue
		}
		addStr := strings.TrimSpace(parts[0])
		delStr := strings.TrimSpace(parts[1])
		if addStr == "-" || delStr == "-" {
			item.Binary = true
			item.Added = 0
			item.Deleted = 0
			continue
		}
		if item.Binary {
			continue
		}
		if a, err := strconv.Atoi(addStr); err == nil {
			item.Added += a
		}
		if d, err := strconv.Atoi(delStr); err == nil {
			item.Deleted += d
		}
	}
}

// LoadFileDiff loads the full left (baseline) and right (current workspace or staged index)
// texts of relPath ready to pass directly into Viva's components.DiffCodeLines(left, right)
// (TECH_SPEC_WORKBENCH §5.2).
func LoadFileDiff(ctx context.Context, workDir, baseBranch, relPath string, mode DiffMode) (FileDiffContent, error) {
	absPath, cleanRel, err := validateGitFilePath(workDir, relPath)
	if err != nil {
		rawRel := filepath.ToSlash(strings.TrimSpace(relPath))
		return FileDiffContent{
			Path:     rawRel,
			Language: filepath.Base(rawRel),
		}, err
	}
	res := FileDiffContent{
		Path:     cleanRel,
		Language: filepath.Base(cleanRel),
	}

	baseRef := resolveDiffBaseRef(ctx, workDir, baseBranch, mode)

	rightRaw, rightTooLarge, errRight := loadDiffRightSide(ctx, workDir, absPath, cleanRel, mode)
	if errRight != nil {
		return res, errRight
	}
	if rightTooLarge {
		res.TooLarge = true
		res.TooLargeReason = diffTooLargeReason
		return res, nil
	}

	// Left side: baseline git object capped via io.LimitReader so huge blobs never OOM.
	leftRaw, leftTooLarge, errLeft := runGitRawLimited(ctx, workDir, MaxDiffFileBytes+1, "show", baseRef+":"+cleanRel)
	if leftTooLarge {
		res.TooLarge = true
		res.TooLargeReason = diffTooLargeReason
		return res, nil
	}
	if errLeft != nil {
		leftRaw = nil
	}

	if len(leftRaw) > MaxDiffFileBytes || len(rightRaw) > MaxDiffFileBytes {
		res.TooLarge = true
		res.TooLargeReason = diffTooLargeReason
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

func loadDiffRightSide(ctx context.Context, workDir, absPath, cleanRel string, mode DiffMode) ([]byte, bool, error) {
	if mode == DiffModeStaged {
		data, tooLarge, err := runGitRawLimited(ctx, workDir, MaxDiffFileBytes+1, "show", ":"+cleanRel)
		if tooLarge {
			return nil, true, nil
		}
		if err != nil {
			// Deleted in index -> empty right side.
			data = nil
		}
		return data, false, nil
	}

	// Working / Branch / LastTurn: stat size BEFORE reading working tree file on disk (empty if deleted).
	rightRaw, rightTooLarge, errRight := readFileCapped(absPath, MaxDiffFileBytes)
	if errRight != nil {
		if !errors.Is(errRight, os.ErrNotExist) {
			return nil, false, errRight
		}
		return nil, false, nil
	}
	return rightRaw, rightTooLarge, nil
}

// readFileCapped checks os.Stat size before reading and caps reads via io.LimitReader
// so oversized workspace files never cause excessive memory allocation.
func readFileCapped(path string, maxBytes int64) ([]byte, bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, false, err
	}
	if info.IsDir() {
		return nil, false, os.ErrInvalid
	}
	if info.Size() > maxBytes {
		return nil, true, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > maxBytes {
		return nil, true, nil
	}
	return data, false, nil
}

func runGitRawLimited(ctx context.Context, dir string, limit int64, args ...string) ([]byte, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmdCtx, cancel := context.WithTimeout(ctx, gitCmdTimeout)
	defer cancel()

	fullArgs := append([]string{"-C", dir}, args...)
	cmd := execGitCommand(cmdCtx, fullArgs...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, limit))
	exceeded := int64(len(data)) >= limit
	if exceeded {
		cancel()
	}
	waitErr := cmd.Wait()
	if exceeded {
		return data, true, nil
	}
	if readErr != nil {
		return nil, false, readErr
	}
	if waitErr != nil {
		return nil, false, waitErr
	}
	return data, false, nil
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
