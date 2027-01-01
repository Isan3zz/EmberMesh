package worktree

import (
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxExtractedWorkspaceFileRefs = 12
	maxInlineFileCandidateLen     = 260
)

// WorkspaceFileRef represents a verified reference to a file inside a workspace.
type WorkspaceFileRef struct {
	RelPath string
	Line    int
	Display string
}

var knownExtensionlessFiles = map[string]struct{}{
	"Makefile":    {},
	"Dockerfile":  {},
	"LICENSE":     {},
	"README":      {},
	"Justfile":    {},
	"Taskfile":    {},
	"Procfile":    {},
	"Vagrantfile": {},
}

var rejectedOpaqueURLSchemes = []string{
	"mailto:",
	"data:",
	"javascript:",
	"vbscript:",
	"tel:",
	"about:",
	"blob:",
	"urn:",
}

// WorkspaceFileIndex holds an immutable, precompiled lookup index of workspace files for a single
// workDir. Building it once off the UI thread eliminates repeated EvalSymlinks calls, index map
// rebuilds, and bare-identifier os.Stat syscalls during streaming Markdown renders.
type WorkspaceFileIndex struct {
	absRoot    string
	realRoot   string
	complete   bool
	normIndex  []string
	lowerIndex []string
	baseMap    map[string][]string
	lowerBase  map[string][]string
	rootFiles  map[string]struct{}
	lowerRoot  map[string]struct{}
}

// NewWorkspaceFileIndex compiles an immutable lookup index for workDir and files.
// Set complete to true when files represents the entire non-ignored workspace file list so
// non-existent bare identifiers (e.g. "fmt.Sprintf") are rejected in O(1) without os.Stat.
// Root-level files (including gitignored files such as ".env") are also indexed so complete
// fast-rejection never drops valid root files.
// Returns nil if workDir is invalid.
func NewWorkspaceFileIndex(workDir string, files []string, complete bool) *WorkspaceFileIndex {
	absRoot, realRoot, err := resolveWorkspaceRoot(workDir)
	if err != nil {
		return nil
	}
	idx := &WorkspaceFileIndex{
		absRoot:  absRoot,
		realRoot: realRoot,
		complete: complete,
	}
	idx.buildFromFiles(files)
	if complete {
		idx.buildRootFiles()
	}
	return idx
}

func (idx *WorkspaceFileIndex) buildRootFiles() {
	entries, err := os.ReadDir(idx.absRoot)
	if err != nil {
		// If root listing failed, disable complete fast-reject rather than risking false negatives.
		idx.complete = false
		return
	}
	idx.rootFiles = make(map[string]struct{}, len(entries))
	if runtime.GOOS == "windows" {
		idx.lowerRoot = make(map[string]struct{}, len(entries))
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		idx.rootFiles[name] = struct{}{}
		if runtime.GOOS == "windows" {
			idx.lowerRoot[strings.ToLower(name)] = struct{}{}
		}
	}
}

func (idx *WorkspaceFileIndex) buildFromFiles(files []string) {
	if len(files) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(files))
	idx.normIndex = make([]string, 0, len(files))
	idx.baseMap = make(map[string][]string, len(files))
	if runtime.GOOS == "windows" {
		idx.lowerIndex = make([]string, 0, len(files))
		idx.lowerBase = make(map[string][]string, len(files))
	}

	for _, raw := range files {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		slashed := strings.ReplaceAll(trimmed, "\\", "/")
		slashed = strings.TrimPrefix(slashed, "./")
		cleaned := path.Clean(slashed)
		if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
			continue
		}
		if _, dup := seen[cleaned]; dup {
			continue
		}
		seen[cleaned] = struct{}{}
		idx.normIndex = append(idx.normIndex, cleaned)
		base := path.Base(cleaned)
		idx.baseMap[base] = append(idx.baseMap[base], cleaned)
		if runtime.GOOS == "windows" {
			idx.lowerIndex = append(idx.lowerIndex, strings.ToLower(cleaned))
			lbase := strings.ToLower(base)
			idx.lowerBase[lbase] = append(idx.lowerBase[lbase], cleaned)
		}
	}
}

func (idx *WorkspaceFileIndex) hasBareFile(name string) bool {
	if idx == nil {
		return false
	}
	if _, ok := idx.rootFiles[name]; ok {
		return true
	}
	if len(idx.baseMap[name]) > 0 {
		return true
	}
	if runtime.GOOS == "windows" {
		lower := strings.ToLower(name)
		if _, ok := idx.lowerRoot[lower]; ok {
			return true
		}
		return len(idx.lowerBase[lower]) > 0
	}
	return false
}

// ResolveFileRef resolves rawRef using this precompiled workspace index.
func (idx *WorkspaceFileIndex) ResolveFileRef(baseDir, rawRef string) (relPath string, line int, ok bool) {
	if idx == nil {
		return "", 0, false
	}
	resolver := newWorkspaceRefResolverFromIndex(idx, baseDir)
	return resolver.resolve(rawRef)
}

// LinkifyMarkdown rewrites verified workspace file references inside Markdown using this precompiled index.
func (idx *WorkspaceFileIndex) LinkifyMarkdown(baseDir, src string, encodeLink func(relPath string, line int) string) string {
	if idx == nil || src == "" || encodeLink == nil {
		return src
	}
	return linkifyWorkspaceMarkdownWithResolver(newWorkspaceRefResolverFromIndex(idx, baseDir), src, encodeLink)
}

// ExtractFileRefs extracts deduplicated workspace file references from text using this precompiled index.
func (idx *WorkspaceFileIndex) ExtractFileRefs(text string) []WorkspaceFileRef {
	if idx == nil || text == "" {
		return nil
	}
	return extractWorkspaceFileRefsWithResolver(newWorkspaceRefResolverFromIndex(idx, ""), text)
}

// ResolveWorkspaceFileRef resolves a raw file reference (relative path, workspace-root path,
// baseDir-relative path, absolute path, file:// URI, @mention, or unique indexFiles suffix/basename)
// to a verified forward-slash workspace-relative path and optional 1-based line number.
func ResolveWorkspaceFileRef(workDir, baseDir, rawRef string, indexFiles []string) (relPath string, line int, ok bool) {
	resolver, valid := newWorkspaceRefResolver(workDir, baseDir, indexFiles)
	if !valid {
		return "", 0, false
	}
	return resolver.resolve(rawRef)
}

// LinkifyWorkspaceMarkdown rewrites verified workspace file references inside Markdown text into
// clickable Markdown links produced by encodeLink, preserving fenced code blocks, images, existing
// non-workspace links, URLs, emails, and surrounding punctuation.
func LinkifyWorkspaceMarkdown(
	workDir, baseDir, src string,
	indexFiles []string,
	encodeLink func(relPath string, line int) string,
) string {
	if strings.TrimSpace(workDir) == "" || src == "" || encodeLink == nil {
		return src
	}
	resolver, valid := newWorkspaceRefResolver(workDir, baseDir, indexFiles)
	if !valid {
		return src
	}
	return linkifyWorkspaceMarkdownWithResolver(resolver, src, encodeLink)
}

func linkifyWorkspaceMarkdownWithResolver(
	resolver *workspaceRefResolver,
	src string,
	encodeLink func(relPath string, line int) string,
) string {
	var b strings.Builder
	b.Grow(len(src) + 64)
	changed := false

	hooks := markdownScanHooks{
		writeText: func(s string) {
			b.WriteString(s)
		},
		onLink: func(rawSegment, labelRaw, titleRaw, relPath string, line int) {
			target := strings.TrimSpace(encodeLink(relPath, line))
			if target == "" {
				b.WriteString(rawSegment)
				return
			}
			rewritten := buildMarkdownLink(labelRaw, target, titleRaw)
			if rewritten != rawSegment {
				changed = true
			}
			b.WriteString(rewritten)
		},
		onCode: func(rawSpan, relPath string, line int) {
			target := strings.TrimSpace(encodeLink(relPath, line))
			if target == "" {
				b.WriteString(rawSpan)
				return
			}
			changed = true
			b.WriteString(buildMarkdownLink(rawSpan, target, ""))
		},
		onBare: func(rawToken, relPath string, line int) {
			target := strings.TrimSpace(encodeLink(relPath, line))
			if target == "" {
				b.WriteString(rawToken)
				return
			}
			changed = true
			b.WriteString(buildMarkdownLink(escapeMarkdownLinkLabel(rawToken), target, ""))
		},
	}

	scanWorkspaceMarkdown(src, resolver, hooks)
	if !changed {
		return src
	}
	return b.String()
}

// ExtractWorkspaceFileRefs extracts up to 12 deduplicated workspace file references from text in
// appearance order, skipping fenced code blocks and non-file URLs.
func ExtractWorkspaceFileRefs(workDir, text string, indexFiles []string) []WorkspaceFileRef {
	if strings.TrimSpace(workDir) == "" || text == "" {
		return nil
	}
	resolver, valid := newWorkspaceRefResolver(workDir, "", indexFiles)
	if !valid {
		return nil
	}
	return extractWorkspaceFileRefsWithResolver(resolver, text)
}

func extractWorkspaceFileRefsWithResolver(resolver *workspaceRefResolver, text string) []WorkspaceFileRef {
	type refKey struct {
		relPath string
		line    int
	}
	seen := make(map[refKey]struct{}, maxExtractedWorkspaceFileRefs)
	out := make([]WorkspaceFileRef, 0, 4)

	record := func(relPath string, line int) {
		if len(out) >= maxExtractedWorkspaceFileRefs {
			return
		}
		k := refKey{relPath: relPath, line: line}
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		out = append(out, WorkspaceFileRef{
			RelPath: relPath,
			Line:    line,
			Display: formatWorkspaceFileRefDisplay(relPath, line),
		})
	}

	hooks := markdownScanHooks{
		onLink: func(_, _, _, relPath string, line int) {
			record(relPath, line)
		},
		onCode: func(_, relPath string, line int) {
			record(relPath, line)
		},
		onBare: func(_, relPath string, line int) {
			record(relPath, line)
		},
		stop: func() bool {
			return len(out) >= maxExtractedWorkspaceFileRefs
		},
	}

	scanWorkspaceMarkdown(text, resolver, hooks)
	if len(out) == 0 {
		return nil
	}
	return out
}

func formatWorkspaceFileRefDisplay(relPath string, line int) string {
	if line > 0 {
		return relPath + ":" + strconv.Itoa(line)
	}
	return relPath
}

type workspaceRefResolver struct {
	absRoot    string
	realRoot   string
	baseDir    string
	indexFiles []string
	compiled   *WorkspaceFileIndex

	statCache map[string]statCacheEntry
}

type statCacheEntry struct {
	cleanRel string
	ok       bool
}

func newWorkspaceRefResolver(workDir, baseDir string, indexFiles []string) (*workspaceRefResolver, bool) {
	absRoot, realRoot, err := resolveWorkspaceRoot(workDir)
	if err != nil {
		return nil, false
	}
	return &workspaceRefResolver{
		absRoot:    absRoot,
		realRoot:   realRoot,
		baseDir:    normalizeBaseDir(baseDir),
		indexFiles: indexFiles,
		statCache:  make(map[string]statCacheEntry),
	}, true
}

func newWorkspaceRefResolverFromIndex(compiled *WorkspaceFileIndex, baseDir string) *workspaceRefResolver {
	return &workspaceRefResolver{
		absRoot:   compiled.absRoot,
		realRoot:  compiled.realRoot,
		baseDir:   normalizeBaseDir(baseDir),
		compiled:  compiled,
		statCache: make(map[string]statCacheEntry),
	}
}

func normalizeBaseDir(baseDir string) string {
	trimmed := strings.TrimSpace(baseDir)
	if trimmed == "" {
		return ""
	}
	slashed := strings.ReplaceAll(trimmed, "\\", "/")
	if strings.HasPrefix(slashed, "/") || hasWindowsDrivePrefix(slashed) {
		return ""
	}
	cleaned := path.Clean(slashed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return ""
	}
	return cleaned
}

func (r *workspaceRefResolver) resolve(rawRef string) (relPath string, line int, ok bool) {
	rawPath, line, isFileURI, valid := parseRawFileRef(rawRef)
	if !valid {
		return "", 0, false
	}
	if rel, matched := r.resolveParsedOrFragment(rawPath, isFileURI); matched {
		return rel, line, true
	}

	// Fallback for percent-encoded Markdown relative links like "docs/my%20spec.md".
	if !isFileURI && strings.ContainsRune(rawPath, '%') {
		if unescaped, err := url.PathUnescape(rawPath); err == nil && unescaped != rawPath {
			if rel, matched := r.resolveParsedOrFragment(unescaped, false); matched {
				return rel, line, true
			}
		}
	}
	return "", 0, false
}

func (r *workspaceRefResolver) resolveParsedOrFragment(rawPath string, isFileURI bool) (string, bool) {
	if rel, matched := r.resolveParsedPath(rawPath, isFileURI); matched {
		return rel, true
	}
	// Fallback for Markdown heading fragments like "./TECH_SPEC.md#overview" (never for invalid #L0).
	if !isFileURI {
		if idx := strings.IndexByte(rawPath, '#'); idx > 0 {
			frag := rawPath[idx+1:]
			if !isMalformedLineFragment(frag) {
				if rel, matched := r.resolveParsedPath(rawPath[:idx], false); matched {
					return rel, true
				}
			}
		}
	}
	return "", false
}

func (r *workspaceRefResolver) resolveParsedPath(rawPath string, isFileURI bool) (string, bool) {
	if isAbsoluteRefPath(rawPath, isFileURI) {
		return r.resolveCandidate(rawPath)
	}

	// Fast-reject non-existent bare identifiers (e.g. "fmt.Sprintf", "v0.7.1") without touching the
	// filesystem when resolving from workspace root with a complete precompiled index.
	// Skip fast-reject when baseDir != "" because gitignored sibling files inside baseDir may not
	// be in git ls-files or rootFiles.
	if r.baseDir == "" && r.compiled != nil && r.compiled.complete && !strings.ContainsAny(rawPath, "/\\") {
		noAt := strings.TrimPrefix(rawPath, "@")
		if !r.compiled.hasBareFile(rawPath) && (noAt == rawPath || !r.compiled.hasBareFile(noAt)) {
			return "", false
		}
	}

	if rel, ok := r.resolveDirectRelative(rawPath); ok {
		return rel, true
	}

	if strings.HasPrefix(rawPath, "@") {
		noAt := strings.TrimPrefix(rawPath, "@")
		if noAt != "" && !isAbsoluteRefPath(noAt, false) {
			if rel, ok := r.resolveDirectRelative(noAt); ok {
				return rel, true
			}
		}
	}

	if r.hasIndex() {
		if rel, ok := r.resolveViaIndex(rawPath); ok {
			return rel, true
		}
		if strings.HasPrefix(rawPath, "@") {
			noAt := strings.TrimPrefix(rawPath, "@")
			if noAt != "" {
				return r.resolveViaIndex(noAt)
			}
		}
	}
	return "", false
}

func (r *workspaceRefResolver) hasIndex() bool {
	if r.compiled != nil {
		return len(r.compiled.normIndex) > 0
	}
	return len(r.indexFiles) > 0
}

func (r *workspaceRefResolver) resolveDirectRelative(rawPath string) (string, bool) {
	if r.baseDir != "" {
		slashPath := strings.ReplaceAll(rawPath, "\\", "/")
		joined := path.Join(r.baseDir, slashPath)
		if joined != ".." && !strings.HasPrefix(joined, "../") {
			if rel, ok := r.resolveCandidate(joined); ok {
				return rel, true
			}
		}
	}
	return r.resolveCandidate(rawPath)
}

func (r *workspaceRefResolver) resolveCandidate(candidate string) (string, bool) {
	if entry, cached := r.statCache[candidate]; cached {
		return entry.cleanRel, entry.ok
	}
	cleanRel, ok := resolveCandidateWorkspaceFile(r.absRoot, r.realRoot, candidate)
	r.statCache[candidate] = statCacheEntry{cleanRel: cleanRel, ok: ok}
	return cleanRel, ok
}

func (r *workspaceRefResolver) ensureIndex() *WorkspaceFileIndex {
	if r.compiled != nil {
		return r.compiled
	}
	idx := &WorkspaceFileIndex{
		absRoot:  r.absRoot,
		realRoot: r.realRoot,
	}
	idx.buildFromFiles(r.indexFiles)
	r.compiled = idx
	return idx
}

func (r *workspaceRefResolver) resolveViaIndex(rawPath string) (string, bool) {
	cand, ok := normalizeIndexCandidate(rawPath)
	if !ok {
		return "", false
	}
	idx := r.ensureIndex()
	if len(idx.normIndex) == 0 {
		return "", false
	}

	var matched string
	if strings.ContainsRune(cand, '/') {
		matched, ok = idx.matchIndexSuffix(cand)
	} else {
		if !isEligibleBareFilename(cand) {
			return "", false
		}
		matched, ok = idx.matchIndexBasename(cand)
	}
	if !ok {
		return "", false
	}
	return r.resolveCandidate(matched)
}

func (idx *WorkspaceFileIndex) matchIndexSuffix(cand string) (string, bool) {
	suffix := "/" + cand
	var match string
	count := 0
	for _, f := range idx.normIndex {
		if f == cand || strings.HasSuffix(f, suffix) {
			match = f
			count++
			if count > 1 {
				return "", false
			}
		}
	}
	if count == 1 {
		return match, true
	}
	if runtime.GOOS != "windows" {
		return "", false
	}

	lowerCand := strings.ToLower(cand)
	lowerSuffix := "/" + lowerCand
	count = 0
	for i, lf := range idx.lowerIndex {
		if lf == lowerCand || strings.HasSuffix(lf, lowerSuffix) {
			match = idx.normIndex[i]
			count++
			if count > 1 {
				return "", false
			}
		}
	}
	return match, count == 1
}

func (idx *WorkspaceFileIndex) matchIndexBasename(cand string) (string, bool) {
	if matches := idx.baseMap[cand]; len(matches) == 1 {
		return matches[0], true
	} else if len(matches) > 1 {
		return "", false
	}
	if runtime.GOOS != "windows" {
		return "", false
	}
	if matches := idx.lowerBase[strings.ToLower(cand)]; len(matches) == 1 {
		return matches[0], true
	}
	return "", false
}

func normalizeIndexCandidate(rawPath string) (string, bool) {
	s := strings.ReplaceAll(strings.TrimSpace(rawPath), "\\", "/")
	if s == "" || isAbsoluteRefPath(s, false) {
		return "", false
	}
	for {
		switch {
		case strings.HasPrefix(s, "./"):
			s = strings.TrimPrefix(s, "./")
		case strings.HasPrefix(s, "…/"):
			s = strings.TrimPrefix(s, "…/")
		case strings.HasPrefix(s, ".../"):
			s = strings.TrimPrefix(s, ".../")
		case strings.HasPrefix(s, "/"):
			s = strings.TrimPrefix(s, "/")
		default:
			goto stripped
		}
	}
stripped:
	if s == "" || hasParentTraversalSegment(s) {
		return "", false
	}
	cleaned := path.Clean(s)
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", false
	}
	return cleaned, true
}

func hasParentTraversalSegment(slashPath string) bool {
	for _, seg := range strings.Split(slashPath, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func isEligibleBareFilename(name string) bool {
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, "..") {
		return false
	}
	if _, ok := knownExtensionlessFiles[name]; ok {
		return true
	}
	dot := strings.LastIndexByte(name, '.')
	return dot >= 0 && dot < len(name)-1 && !strings.HasSuffix(name, ".")
}

func isAbsoluteRefPath(rawPath string, isFileURI bool) bool {
	if isFileURI {
		return true
	}
	if filepath.IsAbs(rawPath) || hasWindowsDrivePrefix(rawPath) {
		return true
	}
	return strings.HasPrefix(rawPath, "/") || strings.HasPrefix(rawPath, "\\")
}

// parseRawFileRef normalizes wrapping quotes/delimiters, rejects non-file URLs, decodes file://
// URIs, and extracts the underlying path and optional 1-based line number.
func parseRawFileRef(rawRef string) (rawPath string, line int, isFileURI bool, ok bool) {
	s := stripWrappingQuotes(rawRef)
	if s == "" || strings.ContainsRune(s, 0) {
		return "", 0, false, false
	}
	if isFileURIScheme(s) {
		decoded, ln, decodedOK := decodeFileURI(s)
		if !decodedOK {
			return "", 0, false, false
		}
		return decoded, ln, true, true
	}
	if hasRejectedURLScheme(s) {
		return "", 0, false, false
	}
	p, ln := splitPathAndLine(s)
	p = stripWrappingQuotes(p)
	if p == "" {
		return "", 0, false, false
	}
	return p, ln, false, true
}

func isFileURIScheme(s string) bool {
	if len(s) < 6 {
		return false
	}
	return strings.EqualFold(s[:6], "file:/")
}

func hasRejectedURLScheme(s string) bool {
	if isFileURIScheme(s) {
		return false
	}
	if idx := strings.Index(s, "://"); idx >= 2 && isValidURLScheme(s[:idx]) {
		return true
	}
	lower := strings.ToLower(s)
	for _, prefix := range rejectedOpaqueURLSchemes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func isValidURLScheme(scheme string) bool {
	if len(scheme) < 2 || !isASCIIAlpha(scheme[0]) {
		return false
	}
	for i := 1; i < len(scheme); i++ {
		c := scheme[i]
		if !isASCIIAlpha(c) && (c < '0' || c > '9') && c != '+' && c != '-' && c != '.' {
			return false
		}
	}
	return true
}

func decodeFileURI(raw string) (decodedPath string, line int, ok bool) {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "file") {
		return "", 0, false
	}

	if u.Fragment != "" {
		if ln, parsed := parseHashLineFragment(u.Fragment); parsed {
			line = ln
		}
	}
	if line == 0 && u.RawQuery != "" {
		if qLine := strings.TrimSpace(u.Query().Get("line")); qLine != "" {
			if ln, parsed := parsePositiveASCIIInt(qLine); parsed {
				line = ln
			}
		}
	}

	unescaped, err := url.PathUnescape(u.EscapedPath())
	if err != nil {
		return "", 0, false
	}

	host := u.Host
	switch {
	case host == "" || strings.EqualFold(host, "localhost"):
		decodedPath = unescaped
	case len(host) == 2 && isASCIIAlpha(host[0]) && host[1] == ':':
		decodedPath = host + unescaped
	default:
		return "", 0, false
	}

	// Strip leading slash before Windows drive letter (e.g. "/D:/repo/a.go" -> "D:/repo/a.go").
	if len(decodedPath) >= 3 && decodedPath[0] == '/' && isASCIIAlpha(decodedPath[1]) && decodedPath[2] == ':' {
		decodedPath = decodedPath[1:]
	}
	if decodedPath == "" || strings.ContainsRune(decodedPath, 0) {
		return "", 0, false
	}

	if line == 0 {
		p, ln := splitPathAndLine(decodedPath)
		if ln > 0 && p != "" {
			decodedPath = p
			line = ln
		}
	}
	return decodedPath, line, true
}

func stripWrappingQuotes(s string) string {
	s = strings.TrimSpace(s)
	for len(s) >= 2 {
		first, last := s[0], s[len(s)-1]
		if (first == '"' && last == '"') ||
			(first == '\'' && last == '\'') ||
			(first == '`' && last == '`') ||
			(first == '<' && last == '>') {
			s = strings.TrimSpace(s[1 : len(s)-1])
			continue
		}
		break
	}
	return s
}

func splitPathAndLine(raw string) (string, int) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", 0
	}
	if base, lineNum, ok := splitHashLineAnchor(s); ok {
		return base, lineNum
	}
	if base, lineNum, ok := splitTrailingColonLSpec(s); ok {
		return base, lineNum
	}
	if base, lineNum, ok := splitTrailingColonLineRange(s); ok {
		return base, lineNum
	}
	base, firstNum, ok := splitTrailingPositiveColonInt(s)
	if !ok {
		return s, 0
	}
	if prevBase, lineNum, ok2 := splitTrailingPositiveColonInt(base); ok2 {
		return prevBase, lineNum
	}
	if prevBase, lineNum, ok2 := splitTrailingColonLSpec(base); ok2 {
		return prevBase, lineNum
	}
	return base, firstNum
}

func splitHashLineAnchor(s string) (prefix string, line int, ok bool) {
	idx := strings.LastIndexByte(s, '#')
	if idx <= 0 {
		return "", 0, false
	}
	lineNum, ok := parseHashLineFragment(s[idx+1:])
	if !ok {
		return "", 0, false
	}
	return s[:idx], lineNum, true
}

func parseHashLineFragment(frag string) (int, bool) {
	if len(frag) < 2 || (frag[0] != 'L' && frag[0] != 'l') {
		return 0, false
	}
	rest := frag[1:]
	if dash := strings.IndexByte(rest, '-'); dash >= 0 {
		startNum, ok1 := parseLineWithOptionalCol(rest[:dash])
		endPart := rest[dash+1:]
		if len(endPart) > 0 && (endPart[0] == 'L' || endPart[0] == 'l') {
			endPart = endPart[1:]
		}
		if _, ok2 := parseLineWithOptionalCol(endPart); !ok1 || !ok2 {
			return 0, false
		}
		return startNum, true
	}
	return parseLineWithOptionalCol(rest)
}

func parseLineWithOptionalCol(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	if colIdx := strings.IndexAny(s, "Cc"); colIdx >= 0 {
		lineNum, ok1 := parsePositiveASCIIInt(s[:colIdx])
		if _, ok2 := parsePositiveASCIIInt(s[colIdx+1:]); !ok1 || !ok2 {
			return 0, false
		}
		return lineNum, true
	}
	return parsePositiveASCIIInt(s)
}

func isMalformedLineFragment(frag string) bool {
	return len(frag) >= 2 && (frag[0] == 'L' || frag[0] == 'l') && frag[1] >= '0' && frag[1] <= '9'
}

func splitTrailingColonLSpec(s string) (prefix string, line int, ok bool) {
	idx := strings.LastIndexByte(s, ':')
	if idx <= 0 || (idx == 1 && isASCIIAlpha(s[0])) {
		return "", 0, false
	}
	lineNum, ok := parseHashLineFragment(s[idx+1:])
	if !ok {
		return "", 0, false
	}
	return s[:idx], lineNum, true
}

func splitTrailingColonLineRange(s string) (prefix string, line int, ok bool) {
	idx := strings.LastIndexByte(s, ':')
	if idx <= 0 || (idx == 1 && isASCIIAlpha(s[0])) {
		return "", 0, false
	}
	suffix := s[idx+1:]
	dash := strings.IndexByte(suffix, '-')
	if dash <= 0 {
		return "", 0, false
	}
	startNum, ok1 := parsePositiveASCIIInt(suffix[:dash])
	if _, ok2 := parsePositiveASCIIInt(suffix[dash+1:]); !ok1 || !ok2 {
		return "", 0, false
	}
	return s[:idx], startNum, true
}

func splitTrailingPositiveColonInt(s string) (prefix string, num int, ok bool) {
	idx := strings.LastIndexByte(s, ':')
	if idx <= 0 {
		return "", 0, false
	}
	// Preserve Windows drive letter prefix such as "D:\..." or "D:...".
	if idx == 1 && isASCIIAlpha(s[0]) {
		return "", 0, false
	}
	n, ok := parsePositiveASCIIInt(s[idx+1:])
	if !ok {
		return "", 0, false
	}
	return s[:idx], n, true
}

func parsePositiveASCIIInt(s string) (int, bool) {
	if s == "" || !isASCIIDigits(s) {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func isASCIIDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func firstPositive(vals ...int) int {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

// --- Shared Markdown scanner for LinkifyWorkspaceMarkdown & ExtractWorkspaceFileRefs ---

type markdownScanHooks struct {
	writeText func(s string)
	onLink    func(rawSegment, labelRaw, titleRaw, relPath string, line int)
	onCode    func(rawSpan, relPath string, line int)
	onBare    func(rawToken, relPath string, line int)
	stop      func() bool
}

func (h *markdownScanHooks) emit(s string) {
	if h.writeText != nil && s != "" {
		h.writeText(s)
	}
}

func (h *markdownScanHooks) stopped() bool {
	return h.stop != nil && h.stop()
}

func scanWorkspaceMarkdown(src string, resolver *workspaceRefResolver, hooks markdownScanHooks) {
	inFence := false
	var fenceChar byte
	var fenceLen int

	for pos := 0; pos < len(src); {
		if hooks.stopped() {
			return
		}
		lineEnd := strings.IndexByte(src[pos:], '\n')
		var lineBody, lineBreak string
		if lineEnd < 0 {
			lineBody = src[pos:]
			pos = len(src)
		} else {
			fullEnd := pos + lineEnd + 1
			if lineEnd > 0 && src[pos+lineEnd-1] == '\r' {
				lineBody = src[pos : pos+lineEnd-1]
				lineBreak = "\r\n"
			} else {
				lineBody = src[pos : pos+lineEnd]
				lineBreak = "\n"
			}
			pos = fullEnd
		}

		if inFence {
			hooks.emit(lineBody)
			hooks.emit(lineBreak)
			if isClosingFence(lineBody, fenceChar, fenceLen) {
				inFence = false
				fenceChar = 0
				fenceLen = 0
			}
			continue
		}

		if ch, n, ok := detectOpeningFence(lineBody); ok {
			inFence = true
			fenceChar = ch
			fenceLen = n
			hooks.emit(lineBody)
			hooks.emit(lineBreak)
			continue
		}

		scanMarkdownLine(lineBody, resolver, hooks)
		hooks.emit(lineBreak)
	}
}

func detectOpeningFence(line string) (fenceChar byte, fenceLen int, ok bool) {
	i := countLeadingSpacesUpTo3(line)
	if i >= len(line) {
		return 0, 0, false
	}
	ch := line[i]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	j := i
	for j < len(line) && line[j] == ch {
		j++
	}
	n := j - i
	if n < 3 {
		return 0, 0, false
	}
	// CommonMark: backtick fence info string cannot contain backticks (prevents matching ```code```).
	if ch == '`' && strings.IndexByte(line[j:], '`') >= 0 {
		return 0, 0, false
	}
	return ch, n, true
}

func isClosingFence(line string, fenceChar byte, minLen int) bool {
	i := countLeadingSpacesUpTo3(line)
	if i >= len(line) || line[i] != fenceChar {
		return false
	}
	j := i
	for j < len(line) && line[j] == fenceChar {
		j++
	}
	if j-i < minLen {
		return false
	}
	for k := j; k < len(line); k++ {
		if line[k] != ' ' && line[k] != '\t' {
			return false
		}
	}
	return true
}

func countLeadingSpacesUpTo3(line string) int {
	n := 0
	for n < len(line) && n < 3 && line[n] == ' ' {
		n++
	}
	return n
}

func scanMarkdownLine(line string, resolver *workspaceRefResolver, hooks markdownScanHooks) {
	for i := 0; i < len(line); {
		if hooks.stopped() {
			return
		}
		b := line[i]

		if b == '\\' && i+1 < len(line) && isMarkdownEscapeTarget(line[i+1]) {
			hooks.emit(line[i : i+2])
			i += 2
			continue
		}

		if b == '`' {
			i = handleInlineCodeSpan(line, i, resolver, hooks)
			continue
		}

		if b == '!' && i+1 < len(line) && line[i+1] == '[' {
			if _, _, _, endIdx, ok := parseMarkdownLink(line, i+1); ok {
				hooks.emit(line[i:endIdx])
				i = endIdx
				continue
			}
			hooks.emit("!")
			i++
			continue
		}

		if b == '[' {
			if next, handled := handleMarkdownLink(line, i, resolver, hooks); handled {
				i = next
				continue
			}
			hooks.emit("[")
			i++
			continue
		}

		if b == '<' {
			if next, handled := handleAngleAutolink(line, i, resolver, hooks); handled {
				i = next
				continue
			}
			hooks.emit("<")
			i++
			continue
		}

		if b == '@' && i > 0 && isEmailLocalChar(line[i-1]) {
			if endIdx, ok := scanEmailDomainAfterAt(line, i); ok {
				hooks.emit(line[i:endIdx])
				i = endIdx
				continue
			}
		}

		if endIdx, ok := matchBareNonFileURL(line, i); ok {
			hooks.emit(line[i:endIdx])
			i = endIdx
			continue
		}

		if next, handled := handleBareToken(line, i, resolver, hooks); handled {
			i = next
			continue
		}

		_, size := utf8.DecodeRuneInString(line[i:])
		if size <= 0 {
			size = 1
		}
		hooks.emit(line[i : i+size])
		i += size
	}
}

func isMarkdownEscapeTarget(b byte) bool {
	return b == '`' || b == '[' || b == ']' || b == '!'
}

func handleInlineCodeSpan(line string, start int, resolver *workspaceRefResolver, hooks markdownScanHooks) int {
	tickEnd := start
	for tickEnd < len(line) && line[tickEnd] == '`' {
		tickEnd++
	}
	tickLen := tickEnd - start
	closeStart, closeEnd, ok := findClosingBackticks(line, tickEnd, tickLen)
	if !ok {
		hooks.emit(line[start:tickEnd])
		return tickEnd
	}

	rawSpan := line[start:closeEnd]
	inner := line[tickEnd:closeStart]
	if isInlineCodeFileCandidate(inner) {
		if relPath, ln, matched := resolver.resolve(inner); matched {
			if hooks.onCode != nil {
				hooks.onCode(rawSpan, relPath, ln)
			}
			return closeEnd
		}
	}
	hooks.emit(rawSpan)
	return closeEnd
}

func findClosingBackticks(line string, from, tickLen int) (closeStart, closeEnd int, ok bool) {
	for i := from; i < len(line); {
		if line[i] != '`' {
			i++
			continue
		}
		j := i
		for j < len(line) && line[j] == '`' {
			j++
		}
		if j-i == tickLen {
			return i, j, true
		}
		i = j
	}
	return 0, 0, false
}

func isInlineCodeFileCandidate(inner string) bool {
	s := strings.TrimSpace(inner)
	if s == "" || len(s) > maxInlineFileCandidateLen || strings.HasPrefix(s, "-") {
		return false
	}
	if strings.ContainsAny(s, "\r\n;|=\"'`") || strings.Contains(s, "&&") || strings.Contains(s, "$(") {
		return false
	}
	if strings.ContainsAny(s, " \t") && !strings.ContainsAny(s, "/\\") {
		return false
	}
	if isFileURIScheme(s) || strings.ContainsAny(s, "/\\") || strings.HasPrefix(s, "@") {
		return true
	}
	base, ln := splitPathAndLine(s)
	return ln > 0 || isEligibleBareFilename(base)
}

func handleMarkdownLink(line string, start int, resolver *workspaceRefResolver, hooks markdownScanHooks) (next int, handled bool) {
	if labelEnd, found := findMatchingLinkLabelEnd(line, start); found && labelEnd+1 < len(line) && line[labelEnd+1] == '[' {
		if refEnd, refOK := findMatchingLinkLabelEnd(line, labelEnd+1); refOK {
			hooks.emit(line[start : refEnd+1])
			return refEnd + 1, true
		}
	}
	labelRaw, destRaw, titleRaw, endIdx, ok := parseMarkdownLink(line, start)
	if !ok {
		return start, false
	}
	rawSegment := line[start:endIdx]
	dest := strings.TrimSpace(destRaw)
	if dest == "" || strings.HasPrefix(dest, "#") || hasRejectedURLScheme(dest) {
		hooks.emit(rawSegment)
		return endIdx, true
	}
	if relPath, ln, matched := resolver.resolve(dest); matched {
		if hooks.onLink != nil {
			hooks.onLink(rawSegment, labelRaw, titleRaw, relPath, ln)
		}
		return endIdx, true
	}
	hooks.emit(rawSegment)
	return endIdx, true
}

func parseMarkdownLink(line string, start int) (labelRaw, destRaw, titleRaw string, endIdx int, ok bool) {
	if start >= len(line) || line[start] != '[' {
		return "", "", "", 0, false
	}
	labelEnd, found := findMatchingLinkLabelEnd(line, start)
	if !found || labelEnd+1 >= len(line) || line[labelEnd+1] != '(' {
		return "", "", "", 0, false
	}
	destRaw, titleRaw, closeParen, ok := parseMarkdownLinkDest(line, labelEnd+2)
	if !ok {
		return "", "", "", 0, false
	}
	return line[start+1 : labelEnd], destRaw, titleRaw, closeParen + 1, true
}

func findMatchingLinkLabelEnd(line string, start int) (int, bool) {
	depth := 0
	for i := start; i < len(line); i++ {
		switch line[i] {
		case '\\':
			if i+1 < len(line) {
				i++
			}
		case '`':
			tickEnd := i
			for tickEnd < len(line) && line[tickEnd] == '`' {
				tickEnd++
			}
			if _, closeEnd, ok := findClosingBackticks(line, tickEnd, tickEnd-i); ok {
				i = closeEnd - 1
			} else {
				i = tickEnd - 1
			}
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return i, true
			}
		}
	}
	return 0, false
}

func parseMarkdownLinkDest(line string, pos int) (destRaw, titleRaw string, closeParen int, ok bool) {
	i := skipHorizontalSpace(line, pos)
	if i >= len(line) {
		return "", "", 0, false
	}

	if line[i] == '<' {
		gt := -1
		for j := i + 1; j < len(line); j++ {
			if line[j] == '\\' && j+1 < len(line) {
				j++
				continue
			}
			if line[j] == '<' {
				return "", "", 0, false
			}
			if line[j] == '>' {
				gt = j
				break
			}
		}
		if gt < 0 {
			return "", "", 0, false
		}
		destRaw = line[i+1 : gt]
		i = gt + 1
	} else {
		start := i
		parenDepth := 0
		for i < len(line) {
			c := line[i]
			if c == '\\' && i+1 < len(line) {
				i += 2
				continue
			}
			if c == ' ' || c == '\t' {
				break
			}
			if c == '(' {
				parenDepth++
			} else if c == ')' {
				if parenDepth == 0 {
					break
				}
				parenDepth--
			}
			i++
		}
		destRaw = line[start:i]
	}

	i = skipHorizontalSpace(line, i)
	if i < len(line) && line[i] == ')' {
		return destRaw, "", i, true
	}
	if i < len(line) && (line[i] == '"' || line[i] == '\'' || line[i] == '(') {
		titleStart := i
		titleEnd, parsedTitle := parseMarkdownLinkTitle(line, i)
		if !parsedTitle {
			return "", "", 0, false
		}
		titleRaw = line[titleStart:titleEnd]
		i = skipHorizontalSpace(line, titleEnd)
		if i < len(line) && line[i] == ')' {
			return destRaw, titleRaw, i, true
		}
	}
	return "", "", 0, false
}

func parseMarkdownLinkTitle(line string, start int) (end int, ok bool) {
	openCh := line[start]
	closeCh := openCh
	if openCh == '(' {
		closeCh = ')'
	}
	for i := start + 1; i < len(line); i++ {
		if line[i] == '\\' && i+1 < len(line) {
			i++
			continue
		}
		if line[i] == closeCh {
			return i + 1, true
		}
	}
	return 0, false
}

func skipHorizontalSpace(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return i
}

func handleAngleAutolink(line string, start int, resolver *workspaceRefResolver, hooks markdownScanHooks) (next int, handled bool) {
	gt := strings.IndexByte(line[start+1:], '>')
	if gt <= 0 {
		return start, false
	}
	inner := line[start+1 : start+1+gt]
	if strings.ContainsAny(inner, " \t\r\n<") {
		return start, false
	}
	endIdx := start + 1 + gt + 1
	if hasRejectedURLScheme(inner) {
		hooks.emit(line[start:endIdx])
		return endIdx, true
	}
	if isFileURIScheme(inner) {
		if relPath, ln, matched := resolver.resolve(inner); matched {
			if hooks.onBare != nil {
				hooks.onBare(inner, relPath, ln)
			}
			return endIdx, true
		}
		hooks.emit(line[start:endIdx])
		return endIdx, true
	}
	return start, false
}

func matchBareNonFileURL(line string, start int) (endIdx int, ok bool) {
	if start > 0 && isASCIIWordChar(line[start-1]) {
		return 0, false
	}
	rest := line[start:]
	if !startsWithNonFileURL(rest) {
		return 0, false
	}
	i := start
	for i < len(line) {
		b := line[i]
		if b >= utf8.RuneSelf || b <= ' ' || strings.IndexByte("<>\"'`|)]}", b) >= 0 {
			break
		}
		i++
	}
	return i, i > start
}

func startsWithNonFileURL(s string) bool {
	if isFileURIScheme(s) {
		return false
	}
	if idx := strings.Index(s, "://"); idx >= 2 && idx <= 24 && isValidURLScheme(s[:idx]) {
		return true
	}
	lower := strings.ToLower(s)
	for _, prefix := range rejectedOpaqueURLSchemes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func isEmailLocalChar(b byte) bool {
	return isASCIIAlpha(b) || (b >= '0' && b <= '9') || b == '.' || b == '_' || b == '+' || b == '-'
}

func scanEmailDomainAfterAt(line string, atIdx int) (int, bool) {
	i := atIdx + 1
	dotSeen := false
	for i < len(line) {
		b := line[i]
		if isASCIIAlpha(b) || (b >= '0' && b <= '9') || b == '-' {
			i++
			continue
		}
		if b == '.' && i > atIdx+1 && i+1 < len(line) && isASCIIAlpha(line[i+1]) {
			dotSeen = true
			i++
			continue
		}
		break
	}
	return i, dotSeen && i > atIdx+2
}

func handleBareToken(line string, start int, resolver *workspaceRefResolver, hooks markdownScanHooks) (next int, handled bool) {
	if !canStartBareToken(line, start) {
		return start, false
	}
	rawEnd := scanBareTokenEnd(line, start)
	if rawEnd <= start {
		return start, false
	}

	// Protect email addresses whose local-part happens to match a workspace filename (e.g. foo.go@example.com).
	if rawEnd < len(line) && line[rawEnd] == '@' && isEmailLocalChar(line[rawEnd-1]) {
		if emailEnd, ok := scanEmailDomainAfterAt(line, rawEnd); ok {
			hooks.emit(line[start:emailEnd])
			return emailEnd, true
		}
	}

	rawTok := line[start:rawEnd]
	trimmedTok := trimTrailingBarePunct(rawTok)
	if trimmedTok != "" && looksLikeBareFileRef(trimmedTok) {
		if relPath, ln, matched := resolver.resolve(trimmedTok); matched {
			if hooks.onBare != nil {
				hooks.onBare(trimmedTok, relPath, ln)
			}
			trailing := rawTok[len(trimmedTok):]
			hooks.emit(trailing)
			return rawEnd, true
		}
	}

	hooks.emit(rawTok)
	return rawEnd, true
}

func canStartBareToken(line string, i int) bool {
	if i > 0 && isASCIIWordChar(line[i-1]) {
		return false
	}
	b := line[i]
	if isASCIIWordChar(b) || b == '.' {
		return true
	}
	if b == '@' {
		return i == 0 || !isEmailLocalChar(line[i-1])
	}
	if b == '/' {
		return i == 0 || !isASCIIWordChar(line[i-1])
	}
	return strings.HasPrefix(line[i:], "…/")
}

func scanBareTokenEnd(line string, start int) int {
	rest := line[start:]
	if isFileURIScheme(rest) {
		i := start
		for i < len(line) {
			b := line[i]
			if b >= utf8.RuneSelf || b <= ' ' || strings.IndexByte("<>\"'`|()[]{}", b) >= 0 {
				break
			}
			i++
		}
		return i
	}

	i := start
	if strings.HasPrefix(rest, "…/") {
		i += len("…/")
	} else if line[i] == '@' {
		i++
	}

	for i < len(line) {
		b := line[i]
		if b >= utf8.RuneSelf {
			break
		}
		// Stop before Markdown strikethrough delimiter "~~" (e.g. "~~pkg/a.go~~").
		if b == '~' && i+1 < len(line) && line[i+1] == '~' {
			break
		}
		if isBarePathBodyByte(b) {
			i++
			continue
		}
		if b == '[' && i > start && (line[i-1] == '/' || line[i-1] == '\\') {
			if closeIdx, ok := scanBracketedPathSegment(line, i); ok {
				i = closeIdx + 1
				continue
			}
		}
		if b == ':' && isAllowedBareColon(line, start, i) {
			i++
			continue
		}
		if b == '#' && isAllowedBareHash(line, i) {
			i++
			continue
		}
		break
	}
	return i
}

func scanBracketedPathSegment(line string, openIdx int) (int, bool) {
	for j := openIdx + 1; j < len(line); j++ {
		c := line[j]
		if c == ']' {
			return j, j > openIdx+1
		}
		if c >= utf8.RuneSelf || !isBarePathBodyByte(c) {
			return 0, false
		}
	}
	return 0, false
}

func isBarePathBodyByte(b byte) bool {
	return isASCIIWordChar(b) || b == '/' || b == '\\' || b == '.' || b == '-' || b == '+' || b == '~' || b == '%' || b == '$'
}

func isAllowedBareColon(line string, tokStart, colonIdx int) bool {
	if colonIdx+1 >= len(line) {
		return false
	}
	next := line[colonIdx+1]
	// Windows drive letter such as D:\repo\a.go or D:/repo/a.go.
	if colonIdx == tokStart+1 && isASCIIAlpha(line[tokStart]) && (next == '\\' || next == '/') {
		return true
	}
	// Trailing line spec such as :42, :42-50, :42:7, :L12, :L12-L20.
	if next >= '0' && next <= '9' {
		return true
	}
	if (next == 'L' || next == 'l') && colonIdx+2 < len(line) && line[colonIdx+2] >= '0' && line[colonIdx+2] <= '9' {
		return true
	}
	return false
}

func isAllowedBareHash(line string, hashIdx int) bool {
	if hashIdx+2 >= len(line) {
		return false
	}
	next := line[hashIdx+1]
	return (next == 'L' || next == 'l') && line[hashIdx+2] >= '0' && line[hashIdx+2] <= '9'
}

func trimTrailingBarePunct(s string) string {
	for len(s) > 0 {
		switch s[len(s)-1] {
		case '.', ',', ';', ':', '?', '!', '#', '=':
			s = s[:len(s)-1]
		default:
			return s
		}
	}
	return s
}

func looksLikeBareFileRef(tok string) bool {
	if len(tok) == 0 || len(tok) > maxInlineFileCandidateLen {
		return false
	}
	if isFileURIScheme(tok) || strings.ContainsAny(tok, "/\\") || strings.HasPrefix(tok, "@") {
		return true
	}
	base, _ := splitPathAndLine(tok)
	return isEligibleBareFilename(base)
}

func isASCIIWordChar(b byte) bool {
	return isASCIIAlpha(b) || (b >= '0' && b <= '9') || b == '_'
}

func escapeMarkdownLinkLabel(label string) string {
	if !strings.ContainsAny(label, "[]\\") {
		return label
	}
	var b strings.Builder
	b.Grow(len(label) + 4)
	for i := 0; i < len(label); i++ {
		c := label[i]
		switch {
		case c == '[' || c == ']':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c == '\\' && i+1 < len(label) && isASCIIPunctByte(label[i+1]):
			// Preserve literal backslashes before Markdown punctuation (e.g. D:\repo\.github\ci.yml).
			b.WriteString(`\\`)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func isASCIIPunctByte(b byte) bool {
	return b > ' ' && b < utf8.RuneSelf && !isASCIIAlpha(b) && (b < '0' || b > '9')
}

func buildMarkdownLink(label, dest, titleRaw string) string {
	formattedDest := formatMarkdownLinkDest(dest)
	if titleRaw != "" {
		return "[" + label + "](" + formattedDest + " " + titleRaw + ")"
	}
	return "[" + label + "](" + formattedDest + ")"
}

func formatMarkdownLinkDest(dest string) string {
	if strings.ContainsAny(dest, " \t()") {
		return "<" + dest + ">"
	}
	return dest
}
