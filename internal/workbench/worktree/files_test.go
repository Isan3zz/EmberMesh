package worktree

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestResolveWorkspacePath(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	nestedDir := filepath.Join(root, "pkg", "sub")
	if err := os.MkdirAll(nestedDir, 0o750); err != nil {
		t.Fatal(err)
	}
	nestedFile := filepath.Join(nestedDir, "handler.go")
	if err := os.WriteFile(nestedFile, []byte("package sub\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Valid nested path and backslash normalization.
	absPath, cleanRel, err := ResolveWorkspacePath(root, `pkg\sub\handler.go`)
	if err != nil {
		t.Fatalf("ResolveWorkspacePath backslash failed: %v", err)
	}
	if cleanRel != "pkg/sub/handler.go" || absPath != nestedFile {
		t.Fatalf("unexpected resolved path: abs=%q rel=%q wantAbs=%q", absPath, cleanRel, nestedFile)
	}

	// Valid non-existent file inside existing directory.
	newAbs, newRel, err := ResolveWorkspacePath(root, "pkg/sub/new_file.go")
	if err != nil {
		t.Fatalf("ResolveWorkspacePath non-existent child failed: %v", err)
	}
	if newRel != "pkg/sub/new_file.go" || newAbs != filepath.Join(nestedDir, "new_file.go") {
		t.Fatalf("unexpected non-existent resolved path: abs=%q rel=%q", newAbs, newRel)
	}

	// Invalid / traversal / absolute / NUL rejections.
	invalidCases := []struct {
		name    string
		workDir string
		relPath string
	}{
		{name: "empty workDir", workDir: "", relPath: "pkg/sub/handler.go"},
		{name: "empty relPath", workDir: root, relPath: "   "},
		{name: "NUL in relPath", workDir: root, relPath: "pkg/\x00file.go"},
		{name: "NUL in workDir", workDir: root + "\x00", relPath: "pkg/sub/handler.go"},
		{name: "parent traversal", workDir: root, relPath: "../secret.txt"},
		{name: "nested traversal", workDir: root, relPath: "pkg/../../secret.txt"},
		{name: "bare dotdot", workDir: root, relPath: ".."},
		{name: "absolute OS outside", workDir: root, relPath: outsideFile},
		{name: "unix absolute path", workDir: root, relPath: "/etc/passwd"},
		{name: "windows drive path", workDir: root, relPath: `C:\Windows\System32\drivers\etc\hosts`},
	}
	for _, tc := range invalidCases {
		if gotAbs, gotRel, err := ResolveWorkspacePath(tc.workDir, tc.relPath); err == nil {
			t.Errorf("%s: expected error, got abs=%q rel=%q", tc.name, gotAbs, gotRel)
		}
	}

	// Symlink escape rejection (skip subtest only if OS restricts symlink creation).
	t.Run("symlink escape", func(t *testing.T) {
		escapeFileLink := filepath.Join(root, "escape_file.txt")
		if err := os.Symlink(outsideFile, escapeFileLink); err != nil {
			t.Skipf("symlinks not permitted in this environment: %v", err)
		}
		if gotAbs, gotRel, err := ResolveWorkspacePath(root, "escape_file.txt"); err == nil {
			t.Fatalf("expected file symlink escape rejected, got abs=%q rel=%q", gotAbs, gotRel)
		}

		escapeDirLink := filepath.Join(root, "escape_dir")
		if err := os.Symlink(outside, escapeDirLink); err != nil {
			t.Skipf("dir symlinks not permitted in this environment: %v", err)
		}
		if gotAbs, gotRel, err := ResolveWorkspacePath(root, "escape_dir/new_escape.txt"); err == nil {
			t.Fatalf("expected non-existent child through symlinked outside dir rejected, got abs=%q rel=%q", gotAbs, gotRel)
		}

		// Internal symlink pointing inside workspace should still be allowed.
		internalLink := filepath.Join(root, "internal_link.go")
		if err := os.Symlink(nestedFile, internalLink); err != nil {
			t.Skipf("internal symlink creation failed: %v", err)
		}
		if _, rel, err := ResolveWorkspacePath(root, "internal_link.go"); err != nil || rel != "internal_link.go" {
			t.Fatalf("expected internal symlink allowed, got rel=%q err=%v", rel, err)
		}
	})
}

func TestListDirSortingAndFiltering(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	// Create noise directories that must be skipped.
	for _, noise := range []string{".git", "node_modules", ".next", "dist", "target", "__pycache__", ".venv", ".cache"} {
		if err := os.MkdirAll(filepath.Join(root, noise), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	// Create useful directories and dotfiles that must be preserved.
	for _, dir := range []string{".github", "Beta", "alpha"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		".golangci.yml":  "version: 2\n",
		".gitignore":     "*.tmp\n",
		"Zebra.go":       "package z\n",
		"app.go":         "package main\n",
		"alpha/child.go": "package alpha\n",
	}
	for rel, body := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Optional outside symlink should be skipped if symlink creation succeeds.
	outsideFile := filepath.Join(outside, "out.txt")
	_ = os.WriteFile(outsideFile, []byte("out"), 0o600)
	_ = os.Symlink(outsideFile, filepath.Join(root, "bad_link.txt"))

	entries, err := ListDir(root, "")
	if err != nil {
		t.Fatalf("ListDir root failed: %v", err)
	}

	var gotNames []string
	var gotDirs []bool
	for _, e := range entries {
		gotNames = append(gotNames, e.Name)
		gotDirs = append(gotDirs, e.IsDir)
		if e.Name == "bad_link.txt" {
			t.Fatalf("expected outside symlink skipped in ListDir, got %+v", entries)
		}
		if !e.IsDir && e.Name == "app.go" && e.SizeBytes != int64(len("package main\n")) {
			t.Fatalf("expected app.go size=%d, got %d", len("package main\n"), e.SizeBytes)
		}
	}

	wantNames := []string{".github", "alpha", "Beta", ".gitignore", ".golangci.yml", "app.go", "Zebra.go"}
	wantDirs := []bool{true, true, true, false, false, false, false}
	if !reflect.DeepEqual(gotNames, wantNames) {
		t.Fatalf("ListDir names mismatch:\n got: %v\nwant: %v", gotNames, wantNames)
	}
	if !reflect.DeepEqual(gotDirs, wantDirs) {
		t.Fatalf("ListDir isDir mismatch:\n got: %v\nwant: %v", gotDirs, wantDirs)
	}

	// Subdirectory listing returns forward-slash relative paths.
	subEntries, err := ListDir(root, "alpha")
	if err != nil {
		t.Fatalf("ListDir alpha failed: %v", err)
	}
	if len(subEntries) != 1 || subEntries[0].RelPath != "alpha/child.go" || subEntries[0].Name != "child.go" {
		t.Fatalf("unexpected subEntries: %+v", subEntries)
	}
}

func TestListWorkspaceFilesGitAndNonGitAndCap(t *testing.T) {
	ctx := context.Background()

	// 1. Real Git repo (initTestRepo creates main.go, .gitignore, and gitignored .env).
	repo := initTestRepo(t)
	if err := os.MkdirAll(filepath.Join(repo, "internal", "pkg"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "node_modules", "leftpad"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "internal", "pkg", "util.go"), []byte("package pkg\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "node_modules", "leftpad", "index.js"), []byte("module.exports = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	gitFiles, err := ListWorkspaceFiles(ctx, repo, 0)
	if err != nil {
		t.Fatalf("ListWorkspaceFiles git repo failed: %v", err)
	}
	wantGit := []string{".gitignore", "internal/pkg/util.go", "main.go"}
	if !reflect.DeepEqual(gitFiles, wantGit) {
		t.Fatalf("git ListWorkspaceFiles mismatch:\n got: %v\nwant: %v", gitFiles, wantGit)
	}

	cappedGit, err := ListWorkspaceFiles(ctx, repo, 2)
	if err != nil {
		t.Fatalf("ListWorkspaceFiles git cap failed: %v", err)
	}
	if len(cappedGit) != 2 {
		t.Fatalf("expected 2 capped git files, got %v", cappedGit)
	}

	// 2. Plain non-Git folder fallback.
	plain := t.TempDir()
	for _, rel := range []string{
		".golangci.yml",
		"README.md",
		"src/a.go",
		"src/b.go",
		"node_modules/pkg/index.js",
		"dist/bundle.js",
		".git/config",
	} {
		full := filepath.Join(plain, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	plainFiles, err := ListWorkspaceFiles(ctx, plain, 0)
	if err != nil {
		t.Fatalf("ListWorkspaceFiles non-git failed: %v", err)
	}
	wantPlain := []string{".golangci.yml", "README.md", "src/a.go", "src/b.go"}
	if !reflect.DeepEqual(plainFiles, wantPlain) {
		t.Fatalf("non-git ListWorkspaceFiles mismatch:\n got: %v\nwant: %v", plainFiles, wantPlain)
	}

	cappedPlain, err := ListWorkspaceFiles(ctx, plain, 2)
	if err != nil {
		t.Fatalf("ListWorkspaceFiles non-git cap failed: %v", err)
	}
	if len(cappedPlain) != 2 {
		t.Fatalf("expected 2 capped non-git files, got %v", cappedPlain)
	}
}

func TestReadWorkspaceFileClassification(t *testing.T) {
	root := t.TempDir()

	// Text LF
	lfPath := filepath.Join(root, "main.go")
	if err := os.WriteFile(lfPath, []byte("package main\n\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Text CRLF
	crlfPath := filepath.Join(root, "win.txt")
	if err := os.WriteFile(crlfPath, []byte("line1\r\nline2\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Markdown
	mdPath := filepath.Join(root, "docs", "README.md")
	if err := os.MkdirAll(filepath.Dir(mdPath), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mdPath, []byte("# Title\n\nBody\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// PNG image
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0d}
	pngPath := filepath.Join(root, "logo.PNG")
	if err := os.WriteFile(pngPath, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	// Binary non-image
	binPath := filepath.Join(root, "blob.bin")
	if err := os.WriteFile(binPath, []byte{0x7f, 'E', 'L', 'F', 0x00, 0x01, 0x02}, 0o600); err != nil {
		t.Fatal(err)
	}
	// Too large text (> 2 MiB)
	bigTextPath := filepath.Join(root, "huge.log")
	if err := os.WriteFile(bigTextPath, bytes.Repeat([]byte("a"), MaxEditableFileBytes+16), 0o600); err != nil {
		t.Fatal(err)
	}

	gotLF, err := ReadWorkspaceFile(root, "main.go")
	if err != nil {
		t.Fatalf("ReadWorkspaceFile LF failed: %v", err)
	}
	if gotLF.Kind != FileKindText || gotLF.OriginalCRLF || gotLF.Language != "main.go" || gotLF.Name != "main.go" || gotLF.ModTimeUnixNano <= 0 {
		t.Fatalf("unexpected LF WorkspaceFile: %+v", gotLF)
	}
	if gotLF.Text != "package main\n\nfunc main() {}\n" {
		t.Fatalf("unexpected LF text: %q", gotLF.Text)
	}

	gotCRLF, err := ReadWorkspaceFile(root, "win.txt")
	if err != nil {
		t.Fatalf("ReadWorkspaceFile CRLF failed: %v", err)
	}
	if gotCRLF.Kind != FileKindText || !gotCRLF.OriginalCRLF || gotCRLF.Text != "line1\nline2\n" {
		t.Fatalf("unexpected CRLF WorkspaceFile: %+v", gotCRLF)
	}

	gotMD, err := ReadWorkspaceFile(root, "docs/README.md")
	if err != nil {
		t.Fatalf("ReadWorkspaceFile markdown failed: %v", err)
	}
	if gotMD.Kind != FileKindMarkdown || gotMD.RelPath != "docs/README.md" || gotMD.Text != "# Title\n\nBody\n" {
		t.Fatalf("unexpected Markdown WorkspaceFile: %+v", gotMD)
	}

	gotImg, err := ReadWorkspaceFile(root, "logo.PNG")
	if err != nil {
		t.Fatalf("ReadWorkspaceFile image failed: %v", err)
	}
	if gotImg.Kind != FileKindImage || !bytes.Equal(gotImg.RawBytes, pngBytes) || gotImg.Text != "" {
		t.Fatalf("unexpected Image WorkspaceFile: kind=%s len=%d text=%q", gotImg.Kind, len(gotImg.RawBytes), gotImg.Text)
	}

	gotBin, err := ReadWorkspaceFile(root, "blob.bin")
	if err != nil {
		t.Fatalf("ReadWorkspaceFile binary failed: %v", err)
	}
	if gotBin.Kind != FileKindBinary || gotBin.Text != "" || len(gotBin.RawBytes) != 0 {
		t.Fatalf("unexpected Binary WorkspaceFile: %+v", gotBin)
	}

	gotBig, err := ReadWorkspaceFile(root, "huge.log")
	if err != nil {
		t.Fatalf("ReadWorkspaceFile too-large failed: %v", err)
	}
	if gotBig.Kind != FileKindTooLarge || gotBig.TooLargeReason == "" {
		t.Fatalf("unexpected TooLarge WorkspaceFile: %+v", gotBig)
	}

	// Directory must be rejected.
	if _, err := ReadWorkspaceFile(root, "docs"); err == nil {
		t.Fatal("expected ReadWorkspaceFile on directory to fail")
	}
}

func TestWriteWorkspaceFileAtomicCRLFAndSafety(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(target, []byte("initial\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(target, past, past); err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}

	// Write with preserveCRLF=true normalizes mixed endings to clean CRLF and updates mtime.
	mod1, err := WriteWorkspaceFile(root, "notes.txt", "line1\nline2\r\nline3\n", true)
	if err != nil {
		t.Fatalf("WriteWorkspaceFile CRLF failed: %v", err)
	}
	if mod1 <= beforeInfo.ModTime().UnixNano() {
		t.Fatalf("expected ModTimeUnixNano to advance: before=%d after=%d", beforeInfo.ModTime().UnixNano(), mod1)
	}
	raw1, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw1) != "line1\r\nline2\r\nline3\r\n" {
		t.Fatalf("expected clean CRLF output, got %q", string(raw1))
	}

	// Write with preserveCRLF=false produces pure LF.
	if _, err := WriteWorkspaceFile(root, "notes.txt", "alpha\r\nbeta\n", false); err != nil {
		t.Fatalf("WriteWorkspaceFile LF failed: %v", err)
	}
	raw2, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw2) != "alpha\nbeta\n" {
		t.Fatalf("expected clean LF output, got %q", string(raw2))
	}

	// Confirm no stray temp files remain after atomic rename.
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("unexpected leftover temp file: %s", e.Name())
		}
	}

	// Reject .git writes and traversal writes.
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{".git", ".git/config", ".git/hooks/pre-commit", "../escape.txt"} {
		if _, err := WriteWorkspaceFile(root, forbidden, "bad", false); err == nil {
			t.Errorf("expected WriteWorkspaceFile(%q) rejected", forbidden)
		}
	}
}

func TestResolveToolFilePath(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	subDir := filepath.Join(root, "internal", "svc")
	if err := os.MkdirAll(subDir, 0o750); err != nil {
		t.Fatal(err)
	}
	targetAbs := filepath.Join(subDir, "handler.go")
	if err := os.WriteFile(targetAbs, []byte("package svc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	subMainDir := filepath.Join(root, "sub")
	if err := os.MkdirAll(subMainDir, 0o750); err != nil {
		t.Fatal(err)
	}
	subMainAbs := filepath.Join(subMainDir, "main.go")
	if err := os.WriteFile(subMainAbs, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outside, "ext.go")
	if err := os.WriteFile(outsideFile, []byte("package ext\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	jsonInputBytes, err := json.Marshal(map[string]any{
		"file_path": targetAbs,
		"StartLine": 12,
	})
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name      string
		rawTarget string
		rawInput  string
		wantRel   string
		wantLine  int
		wantOK    bool
	}{
		{
			name:      "plain relative path",
			rawTarget: "internal/svc/handler.go",
			wantRel:   "internal/svc/handler.go",
			wantLine:  0,
			wantOK:    true,
		},
		{
			name:      "relative path with line",
			rawTarget: "internal/svc/handler.go:42",
			wantRel:   "internal/svc/handler.go",
			wantLine:  42,
			wantOK:    true,
		},
		{
			name:      "relative path with line and col wrapped in backticks",
			rawTarget: "`internal/svc/handler.go:42:7`",
			wantRel:   "internal/svc/handler.go",
			wantLine:  42,
			wantOK:    true,
		},
		{
			name:      "relative path with colon line range",
			rawTarget: "sub/main.go:10-25",
			wantRel:   "sub/main.go",
			wantLine:  10,
			wantOK:    true,
		},
		{
			name:      "relative path with github #L anchor",
			rawTarget: "sub/main.go#L12",
			wantRel:   "sub/main.go",
			wantLine:  12,
			wantOK:    true,
		},
		{
			name:      "relative path with github #L range",
			rawTarget: "sub/main.go#L12-L20",
			wantRel:   "sub/main.go",
			wantLine:  12,
			wantOK:    true,
		},
		{
			name:      "relative path with lowercase #l numeric range",
			rawTarget: "sub/main.go#l12-20",
			wantRel:   "sub/main.go",
			wantLine:  12,
			wantOK:    true,
		},
		{
			name:      "absolute path inside workDir",
			rawTarget: targetAbs,
			wantRel:   "internal/svc/handler.go",
			wantLine:  0,
			wantOK:    true,
		},
		{
			name:      "absolute path with line",
			rawTarget: targetAbs + ":15",
			wantRel:   "internal/svc/handler.go",
			wantLine:  15,
			wantOK:    true,
		},
		{
			name:      "absolute path with colon line range",
			rawTarget: subMainAbs + ":5-9",
			wantRel:   "sub/main.go",
			wantLine:  5,
			wantOK:    true,
		},
		{
			name:      "JSON rawInput file_path and StartLine",
			rawTarget: "handler.go",
			rawInput:  string(jsonInputBytes),
			wantRel:   "internal/svc/handler.go",
			wantLine:  12,
			wantOK:    true,
		},
		{
			name:      "nonexistent file returns false",
			rawTarget: "internal/svc/missing.go:10",
			wantOK:    false,
		},
		{
			name:      "outside workspace file returns false",
			rawTarget: outsideFile,
			wantOK:    false,
		},
		{
			name:      "directory returns false",
			rawTarget: "internal/svc",
			wantOK:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotRel, gotLine, gotOK := ResolveToolFilePath(root, tc.rawTarget, tc.rawInput)
			if gotOK != tc.wantOK || gotRel != tc.wantRel || gotLine != tc.wantLine {
				t.Fatalf("ResolveToolFilePath(%q, %q) = (%q, %d, %v), want (%q, %d, %v)",
					tc.rawTarget, tc.rawInput, gotRel, gotLine, gotOK, tc.wantRel, tc.wantLine, tc.wantOK)
			}
		})
	}

	// Verify Windows drive-letter path preservation with line-range and #L formats.
	splitCases := []struct {
		raw      string
		wantPath string
		wantLine int
	}{
		{raw: `C:\repo\sub\main.go:5-9`, wantPath: `C:\repo\sub\main.go`, wantLine: 5},
		{raw: `C:\repo\sub\main.go#L12-L20`, wantPath: `C:\repo\sub\main.go`, wantLine: 12},
		{raw: `C:\repo\sub\main.go#l12-20`, wantPath: `C:\repo\sub\main.go`, wantLine: 12},
		{raw: `D:\repo\main.go`, wantPath: `D:\repo\main.go`, wantLine: 0},
		{raw: `sub/main.go#L0`, wantPath: `sub/main.go#L0`, wantLine: 0},
		{raw: `sub/main.go:10-`, wantPath: `sub/main.go:10-`, wantLine: 0},
	}
	for _, sc := range splitCases {
		gotPath, gotLine := splitPathAndLine(sc.raw)
		if gotPath != sc.wantPath || gotLine != sc.wantLine {
			t.Fatalf("splitPathAndLine(%q) = (%q, %d), want (%q, %d)",
				sc.raw, gotPath, gotLine, sc.wantPath, sc.wantLine)
		}
	}
}

func TestRevealInFileManagerValidation(t *testing.T) {
	if err := RevealInFileManager("   "); err == nil {
		t.Fatal("expected error for empty filePath")
	}
}
