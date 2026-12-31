package worktree

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	defaultHistoryLimit = 50
	maxHistoryLimit     = 200
)

// CommitSummary holds metadata for a single Git commit in history browsing.
type CommitSummary struct {
	Hash        string   `json:"hash"`
	ShortHash   string   `json:"short_hash"`
	Subject     string   `json:"subject"`
	Author      string   `json:"author"`
	AuthorUnix  int64    `json:"author_unix"`
	Decorations string   `json:"decorations,omitempty"`
	Parents     []string `json:"parents,omitempty"`
}

func isValidGitHash(h string) bool {
	if len(h) < 7 || len(h) > 64 {
		return false
	}
	for i := 0; i < len(h); i++ {
		b := h[i]
		isDigit := b >= '0' && b <= '9'
		isLowerHex := b >= 'a' && b <= 'f'
		isUpperHex := b >= 'A' && b <= 'F'
		if !isDigit && !isLowerHex && !isUpperHex {
			return false
		}
	}
	return true
}

// ListCommitHistory returns commits from HEAD in reverse chronological order with pagination.
// Non-git directories or repositories with an unborn HEAD return (nil, false, nil).
func ListCommitHistory(ctx context.Context, workDir string, limit, skip int) (commits []CommitSummary, hasMore bool, err error) {
	if strings.TrimSpace(workDir) == "" {
		return nil, false, nil
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	if limit <= 0 {
		limit = defaultHistoryLimit
	}
	limit = min(limit, maxHistoryLimit)
	skip = max(skip, 0)

	raw, err := runGitRaw(
		ctx,
		workDir,
		"log",
		"-n", strconv.Itoa(limit+1),
		"--skip", strconv.Itoa(skip),
		"--format=%H%x1f%h%x1f%s%x1f%an%x1f%at%x1f%D%x1f%P%x00",
	)
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		return nil, false, nil
	}

	commits = parseCommitLogRecords(raw)
	if len(commits) > limit {
		hasMore = true
		commits = commits[:limit]
	}
	return commits, hasMore, nil
}

func parseCommitLogRecords(raw []byte) []CommitSummary {
	if len(raw) == 0 {
		return nil
	}
	records := strings.Split(string(raw), "\x00")
	out := make([]CommitSummary, 0, len(records))
	for _, rec := range records {
		rec = strings.TrimLeft(rec, "\r\n")
		if rec == "" {
			continue
		}
		fields := strings.Split(rec, "\x1f")
		if len(fields) < 7 {
			continue
		}
		hash := strings.TrimSpace(fields[0])
		if hash == "" {
			continue
		}
		authorUnix, _ := strconv.ParseInt(strings.TrimSpace(fields[4]), 10, 64)
		parents := strings.Fields(fields[6])
		if len(parents) == 0 {
			parents = nil
		}
		out = append(out, CommitSummary{
			Hash:        hash,
			ShortHash:   strings.TrimSpace(fields[1]),
			Subject:     fields[2],
			Author:      fields[3],
			AuthorUnix:  authorUnix,
			Decorations: strings.TrimSpace(fields[5]),
			Parents:     parents,
		})
	}
	return out
}

// LoadCommitFiles returns the sorted changed-file summary (status and +/- line counts)
// introduced by commitHash, using first-parent diff semantics for merge commits.
func LoadCommitFiles(ctx context.Context, workDir, commitHash string) ([]DiffFileSummary, error) {
	if strings.TrimSpace(workDir) == "" {
		return nil, errors.New("workDir is required")
	}
	if !isValidGitHash(commitHash) {
		return nil, fmt.Errorf("invalid commit hash: %q", commitHash)
	}

	// Use `log -1 --format= -m --first-parent` instead of `diff-tree -m --first-parent`:
	// git diff-tree ignores --first-parent and emits separate diffs against every merge parent,
	// whereas git log -1 enforces true first-parent semantics across root, regular, and merge commits.
	nsRaw, err := runGitRaw(
		ctx,
		workDir,
		"log",
		"-1",
		"--format=",
		"--name-status",
		"-m",
		"--first-parent",
		"-z",
		"--no-renames",
		commitHash,
	)
	if err != nil {
		return nil, err
	}

	numRaw, err := runGitRaw(
		ctx,
		workDir,
		"log",
		"-1",
		"--format=",
		"--numstat",
		"-m",
		"--first-parent",
		"-z",
		"--no-renames",
		commitHash,
	)
	if err != nil {
		return nil, err
	}

	byPath := make(map[string]*DiffFileSummary)
	if len(nsRaw) > 0 {
		applyNameStatusZ(nsRaw, byPath)
	}
	if len(numRaw) > 0 {
		applyNumstat(numRaw, byPath)
	}
	return sortDiffSummaries(byPath), nil
}

// LoadCommitFileDiff loads the before (commitHash^) and after (commitHash) texts of relPath,
// enforcing the same size cap, binary detection, and line-ending normalization as LoadFileDiff.
func LoadCommitFileDiff(ctx context.Context, workDir, commitHash, relPath string) (FileDiffContent, error) {
	rawRel := filepath.ToSlash(strings.TrimSpace(relPath))
	if !isValidGitHash(commitHash) {
		return FileDiffContent{
			Path:     rawRel,
			Language: filepath.Base(rawRel),
		}, fmt.Errorf("invalid commit hash: %q", commitHash)
	}
	_, cleanRel, err := validateGitFilePath(workDir, relPath)
	if err != nil {
		return FileDiffContent{
			Path:     rawRel,
			Language: filepath.Base(rawRel),
		}, err
	}

	res := FileDiffContent{
		Path:     cleanRel,
		Language: filepath.Base(cleanRel),
	}

	rightRaw, rightTooLarge, errRight := runGitRawLimited(ctx, workDir, MaxDiffFileBytes+1, "show", commitHash+":"+cleanRel)
	if rightTooLarge {
		res.TooLarge = true
		res.TooLargeReason = diffTooLargeReason
		return res, nil
	}
	if errRight != nil {
		if ctx != nil && ctx.Err() != nil {
			return res, ctx.Err()
		}
		rightRaw = nil
	}

	leftRaw, leftTooLarge, errLeft := runGitRawLimited(ctx, workDir, MaxDiffFileBytes+1, "show", commitHash+"^:"+cleanRel)
	if leftTooLarge {
		res.TooLarge = true
		res.TooLargeReason = diffTooLargeReason
		return res, nil
	}
	if errLeft != nil {
		if ctx != nil && ctx.Err() != nil {
			return res, ctx.Err()
		}
		leftRaw = nil
	}
	if errRight != nil && errLeft != nil {
		return res, errRight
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
