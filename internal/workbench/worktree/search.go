package worktree

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"
)

const (
	DefaultMaxSearchMatches  = 500
	DefaultMaxMatchesPerFile = 50
	MaxSearchSnippetRunes    = 240
)

// SearchOptions configures a workspace full-text search.
type SearchOptions struct {
	Query             string
	CaseSensitive     bool
	Regexp            bool
	PathFilter        string
	MaxMatches        int
	MaxMatchesPerFile int
}

// SearchMatch describes one matching line within a workspace file.
type SearchMatch struct {
	RelPath    string
	Line       int    // 1-based line number.
	Column     int    // 1-based rune column in the original line.
	LineText   string // Trimmed and capped display snippet.
	MatchStart int    // Byte offset inside LineText where the match starts, or -1 if clipped.
	MatchEnd   int    // Byte offset inside LineText where the match ends, or -1 if clipped.
}

// SearchFileGroup groups all matches within a single workspace file.
type SearchFileGroup struct {
	RelPath string
	Matches []SearchMatch
}

// SearchResult holds the aggregated, deterministically sorted results of SearchWorkspace.
type SearchResult struct {
	Query         string
	Files         []SearchFileGroup
	TotalMatches  int
	FilesSearched int
	Truncated     bool
}

type lineMatcher func(line string) (startByte, endByte int, ok bool)

type pathFilter struct {
	includes []string
	excludes []string
}

// SearchWorkspace runs a fast, bounded, cancellable pure-Go full-text search across workDir.
func SearchWorkspace(ctx context.Context, workDir string, opts SearchOptions) (SearchResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	absRoot, _, err := resolveWorkspaceRoot(workDir)
	if err != nil {
		return SearchResult{}, err
	}
	if strings.TrimSpace(opts.Query) == "" {
		return SearchResult{}, nil
	}

	matcher, err := compileLineMatcher(opts)
	if err != nil {
		return SearchResult{}, err
	}

	maxMatches := opts.MaxMatches
	if maxMatches <= 0 {
		maxMatches = DefaultMaxSearchMatches
	}
	maxPerFile := opts.MaxMatchesPerFile
	if maxPerFile <= 0 {
		maxPerFile = DefaultMaxMatchesPerFile
	}

	allFiles, err := ListWorkspaceFiles(ctx, absRoot, DefaultMaxIndexFiles)
	if err != nil {
		return SearchResult{}, err
	}

	filter := parsePathFilter(opts.PathFilter)
	candidates := filterWorkspacePaths(allFiles, filter)
	if len(candidates) == 0 {
		return SearchResult{Query: opts.Query}, nil
	}

	perFile, filesSearched, anyTruncated, err := scanFilesParallel(ctx, absRoot, candidates, matcher, maxMatches, maxPerFile)
	if err != nil {
		return SearchResult{}, err
	}

	return assembleSearchResult(opts.Query, candidates, perFile, filesSearched, maxMatches, anyTruncated), nil
}

func compileLineMatcher(opts SearchOptions) (lineMatcher, error) {
	if opts.Regexp {
		pattern := opts.Query
		if !opts.CaseSensitive {
			pattern = "(?i)" + pattern
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, fmt.Errorf("invalid search regexp: %w", err)
		}
		return func(line string) (int, int, bool) {
			loc := re.FindStringIndex(line)
			if loc == nil {
				return 0, 0, false
			}
			return loc[0], loc[1], true
		}, nil
	}

	query := opts.Query
	if opts.CaseSensitive {
		return func(line string) (int, int, bool) {
			idx := strings.Index(line, query)
			if idx < 0 {
				return 0, 0, false
			}
			return idx, idx + len(query), true
		}, nil
	}

	lowerQuery := strings.ToLower(query)
	queryASCII := isASCIIString(query)
	return func(line string) (int, int, bool) {
		return findCaseInsensitiveLiteral(line, lowerQuery, queryASCII)
	}, nil
}

func findCaseInsensitiveLiteral(line, lowerQuery string, queryASCII bool) (int, int, bool) {
	lowerLine := strings.ToLower(line)
	idx := strings.Index(lowerLine, lowerQuery)
	if idx < 0 {
		return 0, 0, false
	}
	if queryASCII && isASCIIString(line) {
		return idx, idx + len(lowerQuery), true
	}
	start, end := mapLowerByteOffsets(line, idx, idx+len(lowerQuery))
	return start, end, true
}

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func mapLowerByteOffsets(orig string, lowerStart, lowerEnd int) (int, int) {
	origStart, origEnd := -1, -1
	lowerOff := 0
	for origOff, r := range orig {
		if origStart < 0 && lowerOff >= lowerStart {
			origStart = origOff
		}
		if origEnd < 0 && lowerOff >= lowerEnd {
			origEnd = origOff
			break
		}
		lr := unicode.ToLower(r)
		n := utf8.RuneLen(lr)
		if n < 0 {
			n = utf8.RuneLen(utf8.RuneError)
		}
		lowerOff += n
	}
	if origStart < 0 {
		origStart = len(orig)
	}
	if origEnd < 0 {
		origEnd = len(orig)
	}
	return origStart, origEnd
}

func parsePathFilter(raw string) pathFilter {
	tokens := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	})
	var pf pathFilter
	for _, tok := range tokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		negated := strings.HasPrefix(tok, "!")
		if negated {
			tok = strings.TrimSpace(tok[1:])
			if tok == "" {
				continue
			}
		}
		norm := strings.ToLower(strings.ReplaceAll(tok, "\\", "/"))
		norm = strings.TrimPrefix(norm, "./")
		if norm == "" {
			continue
		}
		if negated {
			pf.excludes = append(pf.excludes, norm)
		} else {
			pf.includes = append(pf.includes, norm)
		}
	}
	return pf
}

func (f pathFilter) match(rel string) bool {
	if len(f.includes) == 0 && len(f.excludes) == 0 {
		return true
	}
	relLower := strings.ToLower(filepath.ToSlash(rel))
	baseLower := path.Base(relLower)

	if len(f.includes) > 0 {
		matched := false
		for _, tok := range f.includes {
			if matchPathToken(tok, relLower, baseLower) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	for _, tok := range f.excludes {
		if matchPathToken(tok, relLower, baseLower) {
			return false
		}
	}
	return true
}

func matchPathToken(tokLower, relLower, baseLower string) bool {
	if ok, err := path.Match(tokLower, relLower); err == nil && ok {
		return true
	}
	if ok, err := path.Match(tokLower, baseLower); err == nil && ok {
		return true
	}
	return strings.Contains(relLower, tokLower)
}

func filterWorkspacePaths(files []string, filter pathFilter) []string {
	if len(filter.includes) == 0 && len(filter.excludes) == 0 {
		return files
	}
	out := make([]string, 0, len(files))
	for _, rel := range files {
		if filter.match(rel) {
			out = append(out, rel)
		}
	}
	return out
}

func scanFilesParallel(
	ctx context.Context,
	absRoot string,
	candidates []string,
	matcher lineMatcher,
	maxMatches int,
	maxPerFile int,
) (perFile [][]SearchMatch, filesSearched int, anyTruncated bool, err error) {
	workers := min(4, max(1, runtime.NumCPU()))
	if len(candidates) < workers {
		workers = len(candidates)
	}

	searchCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	perFile = make([][]SearchMatch, len(candidates))
	var nextIdx atomic.Int64
	var completed atomic.Int64
	var searched atomic.Int64
	var approxMatches atomic.Int64
	var truncated atomic.Bool

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for {
				if searchCtx.Err() != nil {
					return
				}
				idx := int(nextIdx.Add(1) - 1)
				if idx >= len(candidates) {
					return
				}
				rel := candidates[idx]
				absPath := filepath.Join(absRoot, filepath.FromSlash(rel))
				matches, ok, fileTrunc, aborted := searchSingleFile(searchCtx, absPath, rel, matcher, maxPerFile)
				if !aborted {
					completed.Add(1)
				}
				if !ok {
					continue
				}
				searched.Add(1)
				if fileTrunc {
					truncated.Store(true)
				}
				if len(matches) == 0 {
					continue
				}
				perFile[idx] = matches
				total := int(approxMatches.Add(int64(len(matches))))
				if total >= maxMatches {
					cancel()
					return
				}
			}
		}()
	}
	wg.Wait()

	if ctx.Err() != nil {
		return nil, 0, false, ctx.Err()
	}
	anyTruncated = truncated.Load() || int(approxMatches.Load()) > maxMatches || int(completed.Load()) < len(candidates)
	return perFile, int(searched.Load()), anyTruncated, nil
}

func searchSingleFile(
	ctx context.Context,
	absPath string,
	relPath string,
	matcher lineMatcher,
	maxPerFile int,
) (matches []SearchMatch, searched bool, truncated bool, aborted bool) {
	data, tooLarge, err := readFileCapped(absPath, MaxEditableFileBytes)
	if err != nil || tooLarge || isBinaryBytes(data) {
		return nil, false, false, false
	}

	rest := normalizeLineEndings(string(data))
	lineNum := 1
	for len(rest) > 0 {
		if lineNum&0xFF == 0 && ctx.Err() != nil {
			return matches, true, truncated, true
		}
		var line string
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			line = rest[:nl]
			rest = rest[nl+1:]
		} else {
			line = rest
			rest = ""
		}

		if startByte, endByte, ok := matcher(line); ok {
			if len(matches) >= maxPerFile {
				return matches, true, true, false
			}
			col, snippet, mStart, mEnd := buildSearchSnippet(line, startByte, endByte)
			matches = append(matches, SearchMatch{
				RelPath:    relPath,
				Line:       lineNum,
				Column:     col,
				LineText:   snippet,
				MatchStart: mStart,
				MatchEnd:   mEnd,
			})
		}
		lineNum++
	}
	return matches, true, false, false
}

func assembleSearchResult(
	query string,
	candidates []string,
	perFile [][]SearchMatch,
	filesSearched int,
	maxMatches int,
	anyTruncated bool,
) SearchResult {
	res := SearchResult{
		Query:         query,
		FilesSearched: filesSearched,
		Truncated:     anyTruncated,
	}
	for i := range perFile {
		ms := perFile[i]
		if len(ms) == 0 {
			continue
		}
		rem := maxMatches - res.TotalMatches
		if rem <= 0 {
			res.Truncated = true
			break
		}
		if len(ms) > rem {
			ms = ms[:rem]
			res.Truncated = true
		}
		res.Files = append(res.Files, SearchFileGroup{
			RelPath: candidates[i],
			Matches: ms,
		})
		res.TotalMatches += len(ms)
	}
	sort.Slice(res.Files, func(i, j int) bool {
		return res.Files[i].RelPath < res.Files[j].RelPath
	})
	return res
}

func buildSearchSnippet(rawLine string, matchStartByte, matchEndByte int) (col int, snippet string, mStart, mEnd int) {
	if matchStartByte < 0 {
		matchStartByte = 0
	}
	if matchStartByte > len(rawLine) {
		matchStartByte = len(rawLine)
	}
	if matchEndByte < matchStartByte {
		matchEndByte = matchStartByte
	}
	if matchEndByte > len(rawLine) {
		matchEndByte = len(rawLine)
	}

	col = utf8.RuneCountInString(rawLine[:matchStartByte]) + 1

	trimmedLeft := strings.TrimLeftFunc(rawLine, unicode.IsSpace)
	leadBytes := len(rawLine) - len(trimmedLeft)
	if leadBytes > matchStartByte {
		leadBytes = matchStartByte
	}

	trimmedRight := strings.TrimRightFunc(rawLine[leadBytes:], unicode.IsSpace)
	endByte := leadBytes + len(trimmedRight)
	if endByte < matchEndByte {
		endByte = matchEndByte
	}

	trimmed := rawLine[leadBytes:endByte]
	relStart := matchStartByte - leadBytes
	relEnd := matchEndByte - leadBytes

	if utf8.RuneCountInString(trimmed) <= MaxSearchSnippetRunes {
		return col, trimmed, relStart, relEnd
	}
	snippet, mStart, mEnd = windowSearchSnippet(trimmed, relStart, relEnd, MaxSearchSnippetRunes)
	return col, snippet, mStart, mEnd
}

func windowSearchSnippet(trimmed string, mStart, mEnd, maxRunes int) (string, int, int) {
	runeOffsets := make([]int, 0, utf8.RuneCountInString(trimmed)+1)
	for off := range trimmed {
		runeOffsets = append(runeOffsets, off)
	}
	runeOffsets = append(runeOffsets, len(trimmed))
	numRunes := len(runeOffsets) - 1

	mStartRune, mEndRune := findRuneBounds(runeOffsets, mStart, mEnd)
	winStart, winEnd := computeSnippetWindow(mStartRune, mEndRune, numRunes, maxRunes)

	prefix := ""
	suffix := ""
	if winStart > 0 {
		prefix = "…"
		if winEnd-winStart > 0 {
			if winStart < mStartRune {
				winStart++
			} else {
				winEnd--
			}
		}
	}
	if winEnd < numRunes {
		suffix = "…"
		if winEnd-winStart > 0 {
			if winEnd > mEndRune {
				winEnd--
			} else if winStart < mStartRune {
				winStart++
			} else {
				winEnd--
			}
		}
	}

	sliceStartByte := runeOffsets[winStart]
	sliceEndByte := runeOffsets[winEnd]
	snippet := prefix + trimmed[sliceStartByte:sliceEndByte] + suffix

	if mStart < sliceStartByte || mStart > sliceEndByte {
		return snippet, -1, -1
	}
	outStart := len(prefix) + (mStart - sliceStartByte)
	clampedEnd := mEnd
	if clampedEnd > sliceEndByte {
		clampedEnd = sliceEndByte
	}
	outEnd := len(prefix) + (clampedEnd - sliceStartByte)
	return snippet, outStart, outEnd
}

func findRuneBounds(runeOffsets []int, mStart, mEnd int) (startRune, endRune int) {
	numRunes := len(runeOffsets) - 1
	startRune = numRunes
	endRune = numRunes
	for i := 0; i <= numRunes; i++ {
		if startRune == numRunes && runeOffsets[i] >= mStart {
			startRune = i
		}
		if runeOffsets[i] >= mEnd {
			endRune = i
			break
		}
	}
	if endRune < startRune {
		endRune = startRune
	}
	return startRune, endRune
}

func computeSnippetWindow(mStartRune, mEndRune, numRunes, maxRunes int) (winStart, winEnd int) {
	matchRunes := mEndRune - mStartRune
	if matchRunes < maxRunes {
		winStart = mStartRune - (maxRunes-matchRunes)/3
		if winStart < 0 {
			winStart = 0
		}
	} else {
		winStart = mStartRune
	}
	winEnd = winStart + maxRunes
	if winEnd > numRunes {
		winEnd = numRunes
		winStart = max(0, winEnd-maxRunes)
	}
	return winStart, winEnd
}
