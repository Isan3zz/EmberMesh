package worktree

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	MaxEditableFileBytes = MaxDiffFileBytes // 2 MiB
	MaxPreviewImageBytes = 10 << 20         // 10 MiB
	DefaultMaxIndexFiles = 5000

	defaultWorkspaceFileMode fs.FileMode = 0o644
)

// FileKind classifies how a workspace file should be displayed or edited.
type FileKind string

const (
	FileKindText     FileKind = "text"
	FileKindMarkdown FileKind = "markdown"
	FileKindImage    FileKind = "image"
	FileKindBinary   FileKind = "binary"
	FileKindTooLarge FileKind = "too_large"
)

// FileEntry describes a single directory child returned by ListDir.
type FileEntry struct {
	Name      string
	RelPath   string // Always forward-slash '/' relative to workDir.
	IsDir     bool
	SizeBytes int64
}

// WorkspaceFile holds the loaded metadata and preview/editable payload of one workspace file.
type WorkspaceFile struct {
	RelPath         string
	AbsPath         string
	Name            string
	Language        string // Filename/extension hint (e.g. filepath.Base(rel)) for syntax highlighters.
	Kind            FileKind
	Text            string // Normalized '\n' text for FileKindText and FileKindMarkdown.
	OriginalCRLF    bool   // True when original file on disk used '\r\n' line endings.
	RawBytes        []byte // Populated only for FileKindImage.
	SizeBytes       int64
	ModTimeUnixNano int64
	TooLargeReason  string
}

var ignoredFileTreeDirs = map[string]struct{}{
	".git":         {},
	"node_modules": {},
	".next":        {},
	"dist":         {},
	"target":       {},
	"__pycache__":  {},
	".venv":        {},
	".cache":       {},
}

// ResolveWorkspacePath validates and resolves relPath inside workDir, blocking path traversal,
// absolute paths, NUL bytes, and symlinks escaping workDir.
func ResolveWorkspacePath(workDir, relPath string) (absPath, cleanRel string, err error) {
	if strings.ContainsRune(relPath, 0) {
		return "", "", errors.New("relPath contains invalid NUL byte")
	}
	absRoot, realRoot, err := resolveWorkspaceRoot(workDir)
	if err != nil {
		return "", "", err
	}

	trimmed := strings.TrimSpace(relPath)
	if trimmed == "" {
		return "", "", errors.New("relPath is required")
	}
	if filepath.IsAbs(trimmed) || filepath.VolumeName(trimmed) != "" {
		return "", "", fmt.Errorf("relPath must be relative: %s", relPath)
	}

	slashed := strings.ReplaceAll(trimmed, "\\", "/")
	if strings.HasPrefix(slashed, "/") || hasWindowsDrivePrefix(slashed) {
		return "", "", fmt.Errorf("relPath must be relative: %s", relPath)
	}

	cleaned := path.Clean(slashed)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", "", fmt.Errorf("relPath escapes workspace: %s", relPath)
	}

	joined := filepath.Join(absRoot, filepath.FromSlash(cleaned))
	rel, err := filepath.Rel(absRoot, joined)
	if err != nil || !isWithinRootRel(rel) {
		return "", "", fmt.Errorf("relPath escapes workspace: %s", relPath)
	}

	realTarget, err := evalPathWithAncestors(joined)
	if err != nil {
		return "", "", fmt.Errorf("resolve symlink target: %w", err)
	}
	if !isPathWithinRoot(realRoot, realTarget) {
		return "", "", fmt.Errorf("path escapes workspace via symlink: %s", relPath)
	}

	return joined, filepath.ToSlash(rel), nil
}

// ListDir lists direct children of relDir (or workDir when relDir is empty or "."),
// skipping heavy noise directories and symlinks escaping workDir.
func ListDir(workDir, relDir string) ([]FileEntry, error) {
	absRoot, _, err := resolveWorkspaceRoot(workDir)
	if err != nil {
		return nil, err
	}

	var targetAbs, baseRel string
	trimmedDir := strings.TrimSpace(relDir)
	if trimmedDir == "" || trimmedDir == "." {
		targetAbs = absRoot
	} else {
		abs, cleanRel, rerr := ResolveWorkspacePath(absRoot, trimmedDir)
		if rerr != nil {
			return nil, rerr
		}
		targetAbs = abs
		if cleanRel != "." {
			baseRel = cleanRel
		}
	}

	entries, err := os.ReadDir(targetAbs)
	if err != nil {
		return nil, err
	}

	out := make([]FileEntry, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if name == ".git" {
			continue
		}
		entryRel := name
		if baseRel != "" {
			entryRel = baseRel + "/" + name
		}

		isDir, sizeBytes, ok := inspectDirEntry(absRoot, entryRel, entry)
		if !ok {
			continue
		}
		if isDir && isIgnoredFileTreeDir(name) {
			continue
		}
		out = append(out, FileEntry{
			Name:      name,
			RelPath:   entryRel,
			IsDir:     isDir,
			SizeBytes: sizeBytes,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		li := strings.ToLower(out[i].Name)
		lj := strings.ToLower(out[j].Name)
		if li != lj {
			return li < lj
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// ListWorkspaceFiles returns sorted forward-slash relative file paths in workDir up to maxFiles.
// It uses `git ls-files` when inside a Git repository and falls back to directory traversal otherwise.
func ListWorkspaceFiles(ctx context.Context, workDir string, maxFiles int) ([]string, error) {
	absRoot, _, err := resolveWorkspaceRoot(workDir)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(absRoot)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("workDir is not a directory: %s", absRoot)
	}
	if maxFiles <= 0 {
		maxFiles = DefaultMaxIndexFiles
	}
	if ctx == nil {
		ctx = context.Background()
	}

	if files, ok, gitErr := listWorkspaceFilesGit(ctx, absRoot, maxFiles); gitErr != nil {
		return nil, gitErr
	} else if ok {
		sort.Strings(files)
		return files, nil
	}

	files, err := listWorkspaceFilesWalk(ctx, absRoot, maxFiles)
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

// ReadWorkspaceFile safely reads and classifies a workspace file for preview or editing.
func ReadWorkspaceFile(workDir, relPath string) (WorkspaceFile, error) {
	absPath, cleanRel, err := ResolveWorkspacePath(workDir, relPath)
	if err != nil {
		return WorkspaceFile{}, err
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return WorkspaceFile{}, err
	}
	if info.IsDir() {
		return WorkspaceFile{}, fmt.Errorf("path is a directory: %s", cleanRel)
	}

	baseName := path.Base(cleanRel)
	res := WorkspaceFile{
		RelPath:         cleanRel,
		AbsPath:         absPath,
		Name:            baseName,
		Language:        baseName,
		SizeBytes:       info.Size(),
		ModTimeUnixNano: info.ModTime().UnixNano(),
	}

	ext := strings.ToLower(path.Ext(cleanRel))
	if isPreviewImageExt(ext) {
		return readWorkspaceImage(res)
	}
	return readWorkspaceText(res, isMarkdownExt(ext))
}

// WriteWorkspaceFile atomically writes content to relPath inside workDir, preserving existing
// permissions and optionally CRLF line endings, and returns the updated ModTimeUnixNano.
func WriteWorkspaceFile(workDir, relPath, content string, preserveCRLF bool) (modTimeUnixNano int64, err error) {
	absPath, cleanRel, err := ResolveWorkspacePath(workDir, relPath)
	if err != nil {
		return 0, err
	}
	if cleanRel == "." || isGitInternalRelPath(cleanRel) {
		return 0, fmt.Errorf("refusing to write protected path: %s", cleanRel)
	}

	mode := defaultWorkspaceFileMode
	if info, statErr := os.Stat(absPath); statErr == nil {
		if info.IsDir() {
			return 0, fmt.Errorf("cannot write to directory: %s", cleanRel)
		}
		mode = info.Mode().Perm()
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return 0, statErr
	}

	payload := normalizeLineEndings(content)
	if preserveCRLF {
		payload = strings.ReplaceAll(payload, "\n", "\r\n")
	}

	if err := atomicWriteFile(absPath, []byte(payload), mode); err != nil {
		return 0, err
	}

	after, err := os.Stat(absPath)
	if err != nil {
		return 0, err
	}
	return after.ModTime().UnixNano(), nil
}

// ResolveToolFilePath extracts a workspace-relative file path and optional 1-based line number
// from a tool call's target summary and/or raw input payload.
func ResolveToolFilePath(workDir, rawTarget, rawInput string) (relPath string, line int, ok bool) {
	absRoot, realRoot, err := resolveWorkspaceRoot(workDir)
	if err != nil {
		return "", 0, false
	}

	candidates, targetPath, targetLine := extractToolFileCandidates(rawTarget, rawInput)
	for _, cand := range candidates {
		cleanRel, matched := resolveCandidateWorkspaceFile(absRoot, realRoot, cand.rawPath)
		if !matched {
			continue
		}
		matchedLine := cand.line
		if matchedLine == 0 && targetLine > 0 && targetPath != "" {
			if tRel, tOK := resolveCandidateWorkspaceFile(absRoot, realRoot, targetPath); tOK && tRel == cleanRel {
				matchedLine = targetLine
			}
		}
		return cleanRel, matchedLine, true
	}
	return "", 0, false
}

type toolFileCandidate struct {
	rawPath string
	line    int
}

func resolveWorkspaceRoot(workDir string) (absRoot, realRoot string, err error) {
	if strings.ContainsRune(workDir, 0) {
		return "", "", errors.New("workDir contains invalid NUL byte")
	}
	trimmed := strings.TrimSpace(workDir)
	if trimmed == "" {
		return "", "", errors.New("workDir is required")
	}
	absRoot, err = filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return "", "", fmt.Errorf("resolve workDir: %w", err)
	}
	realRoot, err = evalPathWithAncestors(absRoot)
	if err != nil {
		realRoot = absRoot
	}
	return absRoot, realRoot, nil
}

func evalPathWithAncestors(p string) (string, error) {
	clean := filepath.Clean(p)
	var missing []string
	cur := clean
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return filepath.Clean(resolved), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if fi, lerr := os.Lstat(cur); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("dangling symlink cannot be resolved safely: %s", cur)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean, nil
		}
		missing = append(missing, filepath.Base(cur))
		cur = parent
	}
}

func isPathWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return isWithinRootRel(rel)
}

func isWithinRootRel(rel string) bool {
	if rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func hasWindowsDrivePrefix(s string) bool {
	return len(s) >= 2 && s[1] == ':' && isASCIIAlpha(s[0])
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isIgnoredFileTreeDir(name string) bool {
	_, skip := ignoredFileTreeDirs[name]
	return skip
}

func hasIgnoredFileTreeSegment(rel string) bool {
	parts := strings.Split(rel, "/")
	for i, seg := range parts {
		if seg == ".git" {
			return true
		}
		if i < len(parts)-1 && isIgnoredFileTreeDir(seg) {
			return true
		}
	}
	return false
}

func isGitInternalRelPath(rel string) bool {
	for _, seg := range strings.Split(rel, "/") {
		if strings.EqualFold(seg, ".git") {
			return true
		}
	}
	return false
}

func inspectDirEntry(absRoot, entryRel string, entry fs.DirEntry) (isDir bool, sizeBytes int64, ok bool) {
	if entry.Type()&os.ModeSymlink != 0 {
		resolvedAbs, _, err := ResolveWorkspacePath(absRoot, entryRel)
		if err != nil {
			return false, 0, false
		}
		info, err := os.Stat(resolvedAbs)
		if err != nil {
			return false, 0, false
		}
		if info.IsDir() {
			return true, 0, true
		}
		return false, info.Size(), true
	}

	if entry.IsDir() {
		return true, 0, true
	}
	if info, err := entry.Info(); err == nil {
		sizeBytes = info.Size()
	}
	return false, sizeBytes, true
}

func listWorkspaceFilesGit(ctx context.Context, absRoot string, maxFiles int) ([]string, bool, error) {
	raw, err := runGitRaw(ctx, absRoot, "ls-files", "--cached", "--others", "--exclude-standard", "-z")
	if err != nil {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		return nil, false, nil
	}

	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, item := range bytes.Split(raw, []byte{0}) {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		rel := filepath.ToSlash(strings.TrimSpace(string(item)))
		if rel == "" || hasIgnoredFileTreeSegment(rel) {
			continue
		}
		if _, dup := seen[rel]; dup {
			continue
		}
		if !isExistingWorkspaceFile(absRoot, rel) {
			continue
		}
		seen[rel] = struct{}{}
		out = append(out, rel)
		if len(out) >= maxFiles {
			break
		}
	}
	return out, true, nil
}

func isExistingWorkspaceFile(absRoot, rel string) bool {
	full := filepath.Join(absRoot, filepath.FromSlash(rel))
	linfo, err := os.Lstat(full)
	if err != nil || linfo.IsDir() {
		return false
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		absTarget, _, rerr := ResolveWorkspacePath(absRoot, rel)
		if rerr != nil {
			return false
		}
		sinfo, serr := os.Stat(absTarget)
		return serr == nil && !sinfo.IsDir()
	}
	return true
}

func listWorkspaceFilesWalk(ctx context.Context, absRoot string, maxFiles int) ([]string, error) {
	var out []string
	var walk func(curAbs, curRel string) error
	walk = func(curAbs, curRel string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if len(out) >= maxFiles {
			return nil
		}
		entries, readErr := os.ReadDir(curAbs)
		if readErr != nil && curRel == "" {
			return readErr
		}
		for _, entry := range entries {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if len(out) >= maxFiles {
				return nil
			}
			name := entry.Name()
			if name == ".git" {
				continue
			}
			entryRel := name
			if curRel != "" {
				entryRel = curRel + "/" + name
			}
			if entry.Type()&os.ModeSymlink != 0 {
				if isExistingWorkspaceFile(absRoot, entryRel) {
					out = append(out, entryRel)
				}
				continue
			}
			if entry.IsDir() {
				if isIgnoredFileTreeDir(name) {
					continue
				}
				if err := walk(filepath.Join(curAbs, name), entryRel); err != nil {
					return err
				}
				continue
			}
			out = append(out, entryRel)
		}
		return nil
	}
	if err := walk(absRoot, ""); err != nil {
		return nil, err
	}
	return out, nil
}

func isPreviewImageExt(ext string) bool {
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif":
		return true
	default:
		return false
	}
}

func isMarkdownExt(ext string) bool {
	switch ext {
	case ".md", ".markdown", ".mdx":
		return true
	default:
		return false
	}
}

func readWorkspaceImage(res WorkspaceFile) (WorkspaceFile, error) {
	if res.SizeBytes > MaxPreviewImageBytes {
		res.Kind = FileKindTooLarge
		res.TooLargeReason = "图片体积超过 10 MiB，暂不内置预览"
		return res, nil
	}
	data, tooLarge, err := readFileCapped(res.AbsPath, MaxPreviewImageBytes)
	if err != nil {
		return WorkspaceFile{}, err
	}
	if tooLarge {
		res.Kind = FileKindTooLarge
		res.TooLargeReason = "图片体积超过 10 MiB，暂不内置预览"
		return res, nil
	}
	res.Kind = FileKindImage
	res.RawBytes = data
	return res, nil
}

func readWorkspaceText(res WorkspaceFile, isMarkdown bool) (WorkspaceFile, error) {
	if res.SizeBytes > MaxEditableFileBytes {
		res.Kind = FileKindTooLarge
		res.TooLargeReason = "文件体积超过 2 MiB，请使用外部编辑器打开"
		return res, nil
	}
	data, tooLarge, err := readFileCapped(res.AbsPath, MaxEditableFileBytes)
	if err != nil {
		return WorkspaceFile{}, err
	}
	if tooLarge {
		res.Kind = FileKindTooLarge
		res.TooLargeReason = "文件体积超过 2 MiB，请使用外部编辑器打开"
		return res, nil
	}
	if isBinaryBytes(data) {
		res.Kind = FileKindBinary
		return res, nil
	}
	res.OriginalCRLF = bytes.Contains(data, []byte("\r\n"))
	res.Text = normalizeLineEndings(string(data))
	if isMarkdown {
		res.Kind = FileKindMarkdown
	} else {
		res.Kind = FileKindText
	}
	return res, nil
}

func atomicWriteFile(absPath string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(absPath)
	tmp, err := os.CreateTemp(dir, ".embermesh-edit-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Chmod(tmpPath, 0o600)
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, absPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func extractToolFileCandidates(rawTarget, rawInput string) (candidates []toolFileCandidate, targetPath string, targetLine int) {
	trimmedInput := strings.TrimSpace(rawInput)
	var jsonLine int
	if strings.HasPrefix(trimmedInput, "{") {
		var obj map[string]any
		if json.Unmarshal([]byte(trimmedInput), &obj) == nil && len(obj) > 0 {
			jsonLine = extractJSONLine(obj)
			for _, key := range []string{"file_path", "path", "Path", "TargetFile", "AbsolutePath", "file", "filename"} {
				rawVal, ok := obj[key].(string)
				if !ok {
					continue
				}
				cleaned := stripWrappingQuotes(rawVal)
				if cleaned == "" {
					continue
				}
				p, l := splitPathAndLine(cleaned)
				if p != "" {
					candidates = append(candidates, toolFileCandidate{
						rawPath: p,
						line:    firstPositive(l, jsonLine),
					})
				}
			}
		}
	}

	cleanedTarget := stripWrappingQuotes(rawTarget)
	if cleanedTarget != "" {
		targetPath, targetLine = splitPathAndLine(cleanedTarget)
		if targetPath != "" {
			candidates = append(candidates, toolFileCandidate{
				rawPath: targetPath,
				line:    firstPositive(targetLine, jsonLine),
			})
		}
	}

	if trimmedInput != "" && !strings.HasPrefix(trimmedInput, "{") {
		firstLine := trimmedInput
		if idx := strings.IndexAny(firstLine, "\r\n"); idx >= 0 {
			firstLine = firstLine[:idx]
		}
		cleaned := stripWrappingQuotes(firstLine)
		if cleaned != "" {
			if p, l := splitPathAndLine(cleaned); p != "" {
				candidates = append(candidates, toolFileCandidate{rawPath: p, line: l})
			}
		}
	}

	return candidates, targetPath, targetLine
}

func extractJSONLine(obj map[string]any) int {
	for _, key := range []string{"line", "StartLine", "start_line", "offset"} {
		val, exists := obj[key]
		if !exists || val == nil {
			continue
		}
		switch v := val.(type) {
		case float64:
			if int(v) > 0 {
				return int(v)
			}
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
				return n
			}
		}
	}
	return 0
}

func stripWrappingQuotes(s string) string {
	s = strings.TrimSpace(s)
	for len(s) >= 2 {
		first, last := s[0], s[len(s)-1]
		if (first == '"' && last == '"') ||
			(first == '\'' && last == '\'') ||
			(first == '`' && last == '`') {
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
	return base, firstNum
}

func splitHashLineAnchor(s string) (prefix string, line int, ok bool) {
	idx := strings.LastIndexByte(s, '#')
	if idx <= 0 {
		return "", 0, false
	}
	frag := s[idx+1:]
	if len(frag) < 2 || (frag[0] != 'L' && frag[0] != 'l') {
		return "", 0, false
	}
	rest := frag[1:]
	if dash := strings.IndexByte(rest, '-'); dash >= 0 {
		startNum, ok1 := parsePositiveASCIIInt(rest[:dash])
		endPart := rest[dash+1:]
		if len(endPart) > 0 && (endPart[0] == 'L' || endPart[0] == 'l') {
			endPart = endPart[1:]
		}
		if _, ok2 := parsePositiveASCIIInt(endPart); !ok1 || !ok2 {
			return "", 0, false
		}
		return s[:idx], startNum, true
	}
	startNum, ok1 := parsePositiveASCIIInt(rest)
	if !ok1 {
		return "", 0, false
	}
	return s[:idx], startNum, true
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

func resolveCandidateWorkspaceFile(absRoot, realRoot, candidate string) (string, bool) {
	c := strings.TrimSpace(candidate)
	if c == "" || strings.ContainsRune(c, 0) {
		return "", false
	}

	var relCandidate string
	if filepath.IsAbs(c) {
		cleanAbs := filepath.Clean(c)
		rel, err := filepath.Rel(absRoot, cleanAbs)
		if err != nil || !isWithinRootRel(rel) {
			realCand, evalErr := evalPathWithAncestors(cleanAbs)
			if evalErr != nil {
				return "", false
			}
			rel, err = filepath.Rel(realRoot, realCand)
			if err != nil || !isWithinRootRel(rel) {
				return "", false
			}
		}
		relCandidate = filepath.ToSlash(rel)
	} else {
		relCandidate = c
	}

	absPath, cleanRel, err := ResolveWorkspacePath(absRoot, relCandidate)
	if err != nil || cleanRel == "." {
		return "", false
	}
	info, err := os.Stat(absPath)
	if err != nil || info.IsDir() {
		return "", false
	}
	return cleanRel, true
}
