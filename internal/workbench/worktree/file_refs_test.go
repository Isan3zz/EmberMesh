package worktree

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func makeTestWorkspace(t *testing.T, relFiles []string) string {
	t.Helper()
	root := t.TempDir()
	for _, rel := range relFiles {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte("// "+rel+"\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	return root
}

func absToFileURI(absPath string, withLocalhost bool) string {
	slashed := filepath.ToSlash(absPath)
	segs := strings.Split(slashed, "/")
	for i, seg := range segs {
		if i == 0 && hasWindowsDrivePrefix(seg) {
			continue
		}
		segs[i] = url.PathEscape(seg)
	}
	encoded := strings.Join(segs, "/")
	if !strings.HasPrefix(encoded, "/") {
		encoded = "/" + encoded
	}
	if withLocalhost {
		return "file://localhost" + encoded
	}
	return "file://" + encoded
}

func TestParseRawFileRefURIAndLineFormats(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		wantPath  string
		wantLine  int
		wantURI   bool
		wantValid bool
	}{
		{
			name:      "windows file triple-slash with #L range",
			raw:       "file:///D:/repo/a.go#L10-L20",
			wantPath:  "D:/repo/a.go",
			wantLine:  10,
			wantURI:   true,
			wantValid: true,
		},
		{
			name:      "windows file double-slash drive",
			raw:       "file://D:/repo/a.go#L10C4",
			wantPath:  "D:/repo/a.go",
			wantLine:  10,
			wantURI:   true,
			wantValid: true,
		},
		{
			name:      "windows file localhost with %20 space and #L5",
			raw:       "file://localhost/D:/repo/dir%20a/doc.md#L5",
			wantPath:  "D:/repo/dir a/doc.md",
			wantLine:  5,
			wantURI:   true,
			wantValid: true,
		},
		{
			name:      "windows file encoded drive colon %3A",
			raw:       "file:///d%3A/repo/a.go#L10c4",
			wantPath:  "d:/repo/a.go",
			wantLine:  10,
			wantURI:   true,
			wantValid: true,
		},
		{
			name:      "unix file triple-slash preserves leading slash",
			raw:       "file:///Users/alice/repo/a.go#L10-L20",
			wantPath:  "/Users/alice/repo/a.go",
			wantLine:  10,
			wantURI:   true,
			wantValid: true,
		},
		{
			name:      "file URI with query line=12",
			raw:       "file:///D:/repo/a.go?line=12",
			wantPath:  "D:/repo/a.go",
			wantLine:  12,
			wantURI:   true,
			wantValid: true,
		},
		{
			name:      "file URI fragment takes precedence over query line",
			raw:       "file:///D:/repo/a.go?line=12#L5",
			wantPath:  "D:/repo/a.go",
			wantLine:  5,
			wantURI:   true,
			wantValid: true,
		},
		{
			name:      "colon L single line",
			raw:       "internal/app/run.go:L10",
			wantPath:  "internal/app/run.go",
			wantLine:  10,
			wantValid: true,
		},
		{
			name:      "colon L-L range with @ mention",
			raw:       "@internal/app/run.go:L10-L20",
			wantPath:  "@internal/app/run.go",
			wantLine:  10,
			wantValid: true,
		},
		{
			name:      "colon L-num range",
			raw:       "internal/app/run.go:L10-20",
			wantPath:  "internal/app/run.go",
			wantLine:  10,
			wantValid: true,
		},
		{
			name:      "hash L col uppercase",
			raw:       "internal/app/run.go#L10C4",
			wantPath:  "internal/app/run.go",
			wantLine:  10,
			wantValid: true,
		},
		{
			name:      "hash L col lowercase",
			raw:       "internal/app/run.go#L10c4",
			wantPath:  "internal/app/run.go",
			wantLine:  10,
			wantValid: true,
		},
		{
			name:      "colon line:col",
			raw:       "internal/app/run.go:10:4",
			wantPath:  "internal/app/run.go",
			wantLine:  10,
			wantValid: true,
		},
		{
			name:      "colon line range",
			raw:       "internal/app/run.go:10-20",
			wantPath:  "internal/app/run.go",
			wantLine:  10,
			wantValid: true,
		},
		{
			name:      "angle bracket wrapping",
			raw:       "<docs/dir a/doc.md#L5>",
			wantPath:  "docs/dir a/doc.md",
			wantLine:  5,
			wantValid: true,
		},
		{
			name:      "windows drive path not rejected as URL scheme",
			raw:       `D:\repo\a.go:L12`,
			wantPath:  `D:\repo\a.go`,
			wantLine:  12,
			wantValid: true,
		},
		{name: "reject http", raw: "http://example.com/a.go", wantValid: false},
		{name: "reject https", raw: "https://example.com/a.go#L10", wantValid: false},
		{name: "reject mailto", raw: "mailto:user@example.com", wantValid: false},
		{name: "reject data", raw: "data:text/plain;base64,SGVsbG8=", wantValid: false},
		{name: "reject javascript", raw: "javascript:alert(1)", wantValid: false},
		{name: "reject ftp", raw: "ftp://files.example.com/a.go", wantValid: false},
		{name: "reject remote file host", raw: "file://remote-host/share/a.go", wantValid: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotPath, gotLine, gotURI, gotValid := parseRawFileRef(tc.raw)
			if gotValid != tc.wantValid || gotPath != tc.wantPath || gotLine != tc.wantLine || gotURI != tc.wantURI {
				t.Fatalf("parseRawFileRef(%q) = (%q, %d, uri=%v, ok=%v), want (%q, %d, uri=%v, ok=%v)",
					tc.raw, gotPath, gotLine, gotURI, gotValid, tc.wantPath, tc.wantLine, tc.wantURI, tc.wantValid)
			}
		})
	}
}

func TestResolveWorkspaceFileRef(t *testing.T) {
	files := []string{
		"AGENTS.md",
		"Makefile",
		"README",
		"docs/PRD.md",
		"docs/TECH_SPEC.md",
		"docs/dir a/doc.md",
		"internal/app/run.go",
		"internal/workbench/ui/controller.go",
		"internal/unique_file.go",
		"packages/@scope/pkg/index.ts",
		"pkg1/index.go",
		"pkg2/index.go",
		"a/dup/same.go",
		"b/dup/same.go",
	}
	root := makeTestWorkspace(t, files)
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	docWithSpaceAbs := filepath.Join(root, "docs", "dir a", "doc.md")
	runAbs := filepath.Join(root, "internal", "app", "run.go")

	cases := []struct {
		name     string
		baseDir  string
		rawRef   string
		index    []string
		wantRel  string
		wantLine int
		wantOK   bool
	}{
		{
			name:     "file URI with %20 space and #L5",
			rawRef:   absToFileURI(docWithSpaceAbs, true) + "#L5",
			wantRel:  "docs/dir a/doc.md",
			wantLine: 5,
			wantOK:   true,
		},
		{
			name:     "file URI triple slash with query line=12",
			rawRef:   absToFileURI(runAbs, false) + "?line=12",
			wantRel:  "internal/app/run.go",
			wantLine: 12,
			wantOK:   true,
		},
		{
			name:     "file URI with #L10C4",
			rawRef:   absToFileURI(runAbs, false) + "#L10C4",
			wantRel:  "internal/app/run.go",
			wantLine: 10,
			wantOK:   true,
		},
		{
			name:   "file URI outside workspace rejected",
			rawRef: absToFileURI(outsideFile, false) + "#L1",
			index:  files,
			wantOK: false,
		},
		{
			name:     "at-mention with :L12-L20",
			rawRef:   "@internal/app/run.go:L12-L20",
			wantRel:  "internal/app/run.go",
			wantLine: 12,
			wantOK:   true,
		},
		{
			name:     "at-mention with :L12",
			rawRef:   "@internal/app/run.go:L12",
			wantRel:  "internal/app/run.go",
			wantLine: 12,
			wantOK:   true,
		},
		{
			name:     "literal @scope path matched before stripping @",
			rawRef:   "@scope/pkg/index.ts:3",
			index:    files,
			wantRel:  "packages/@scope/pkg/index.ts",
			wantLine: 3,
			wantOK:   true,
		},
		{
			name:     "relative :10:4",
			rawRef:   "internal/app/run.go:10:4",
			wantRel:  "internal/app/run.go",
			wantLine: 10,
			wantOK:   true,
		},
		{
			name:     "relative :10-20",
			rawRef:   "internal/app/run.go:10-20",
			wantRel:  "internal/app/run.go",
			wantLine: 10,
			wantOK:   true,
		},
		{
			name:     "baseDir sibling ./TECH_SPEC.md",
			baseDir:  "docs",
			rawRef:   "./TECH_SPEC.md",
			wantRel:  "docs/TECH_SPEC.md",
			wantLine: 0,
			wantOK:   true,
		},
		{
			name:     "baseDir parent ../AGENTS.md",
			baseDir:  "docs",
			rawRef:   "../AGENTS.md#L3",
			wantRel:  "AGENTS.md",
			wantLine: 3,
			wantOK:   true,
		},
		{
			name:    "baseDir traversal escape blocked",
			baseDir: "docs",
			rawRef:  "../../outside.txt",
			index:   files,
			wantOK:  false,
		},
		{
			name:     "indexFiles unique suffix ui/controller.go",
			rawRef:   "ui/controller.go:42",
			index:    files,
			wantRel:  "internal/workbench/ui/controller.go",
			wantLine: 42,
			wantOK:   true,
		},
		{
			name:     "indexFiles unicode ellipsis prefix …/ui/controller.go",
			rawRef:   "…/ui/controller.go",
			index:    files,
			wantRel:  "internal/workbench/ui/controller.go",
			wantLine: 0,
			wantOK:   true,
		},
		{
			name:     "indexFiles ascii ellipsis prefix .../ui/controller.go",
			rawRef:   ".../ui/controller.go:L9",
			index:    files,
			wantRel:  "internal/workbench/ui/controller.go",
			wantLine: 9,
			wantOK:   true,
		},
		{
			name:     "indexFiles unique bare filename",
			rawRef:   "unique_file.go:7",
			index:    files,
			wantRel:  "internal/unique_file.go",
			wantLine: 7,
			wantOK:   true,
		},
		{
			name:     "indexFiles known extensionless file Makefile",
			rawRef:   "Makefile",
			index:    files,
			wantRel:  "Makefile",
			wantLine: 0,
			wantOK:   true,
		},
		{
			name:   "indexFiles ambiguous basename rejected",
			rawRef: "index.go",
			index:  files,
			wantOK: false,
		},
		{
			name:     "indexFiles disambiguated path accepted",
			rawRef:   "pkg1/index.go",
			index:    files,
			wantRel:  "pkg1/index.go",
			wantLine: 0,
			wantOK:   true,
		},
		{
			name:   "indexFiles ambiguous suffix rejected",
			rawRef: "dup/same.go",
			index:  files,
			wantOK: false,
		},
		{
			name:   "directory path rejected",
			rawRef: "internal/app",
			index:  files,
			wantOK: false,
		},
		{
			name:   "non-file URL rejected",
			rawRef: "https://example.com/internal/app/run.go",
			index:  files,
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotRel, gotLine, gotOK := ResolveWorkspaceFileRef(root, tc.baseDir, tc.rawRef, tc.index)
			if gotOK != tc.wantOK || gotRel != tc.wantRel || gotLine != tc.wantLine {
				t.Fatalf("ResolveWorkspaceFileRef(%q, %q) = (%q, %d, %v), want (%q, %d, %v)",
					tc.baseDir, tc.rawRef, gotRel, gotLine, gotOK, tc.wantRel, tc.wantLine, tc.wantOK)
			}
		})
	}

	t.Run("windows case-insensitive unique index fallback", func(t *testing.T) {
		if runtime.GOOS != "windows" {
			t.Skip("case-insensitive index fallback is Windows-only")
		}
		gotRel, gotLine, gotOK := ResolveWorkspaceFileRef(root, "", "UI/Controller.go:19", files)
		if !gotOK || gotRel != "internal/workbench/ui/controller.go" || gotLine != 19 {
			t.Fatalf("expected Windows case-insensitive suffix match, got (%q, %d, %v)", gotRel, gotLine, gotOK)
		}
		if rel, ln, ok := ResolveWorkspaceFileRef(root, "", "INDEX.GO", files); ok {
			t.Fatalf("expected ambiguous Windows case-insensitive basename rejected, got (%q, %d)", rel, ln)
		}
	})

	t.Run("symlink escape rejected even via indexFiles", func(t *testing.T) {
		escapeLink := filepath.Join(root, "escape_ref.txt")
		if err := os.Symlink(outsideFile, escapeLink); err != nil {
			t.Skipf("symlinks not permitted in this environment: %v", err)
		}
		indexWithLink := append(append([]string(nil), files...), "escape_ref.txt")
		if rel, ln, ok := ResolveWorkspaceFileRef(root, "", "escape_ref.txt", indexWithLink); ok {
			t.Fatalf("expected symlink escape rejected, got (%q, %d)", rel, ln)
		}
		if rel, ln, ok := ResolveWorkspaceFileRef(root, "", absToFileURI(escapeLink, false), indexWithLink); ok {
			t.Fatalf("expected file:// symlink escape rejected, got (%q, %d)", rel, ln)
		}
	})
}

func TestLinkifyWorkspaceMarkdown(t *testing.T) {
	files := []string{
		"AGENTS.md",
		"README.md",
		"Makefile",
		"docs/PRD.md",
		"docs/TECH_SPEC.md",
		"docs/dir a/doc.md",
		"docs/file_(v1).md",
		"app/users/[id]/page.tsx",
		"internal/a.go",
		"internal/unique.go",
		"internal/workbench/ui/controller.go",
		"pkg1/index.go",
		"pkg2/index.go",
	}
	root := makeTestWorkspace(t, files)
	aAbs := filepath.Join(root, "internal", "a.go")
	aURI := absToFileURI(aAbs, false)

	encode := func(rel string, line int) string {
		if line > 0 {
			return fmt.Sprintf("emfile://open/%s#L%d", rel, line)
		}
		return fmt.Sprintf("emfile://open/%s", rel)
	}

	cases := []struct {
		name    string
		baseDir string
		src     string
		want    string
	}{
		{
			name: "existing markdown links rewritten while preserving labels",
			src: fmt.Sprintf(
				"See [file uri](%s#L10), [rel link](internal/a.go#L5), and [`a.go`](internal/a.go:L8-L12).",
				aURI,
			),
			want: "See [file uri](emfile://open/internal/a.go#L10), [rel link](emfile://open/internal/a.go#L5), and [`a.go`](emfile://open/internal/a.go#L8).",
		},
		{
			name:    "baseDir relative markdown link and heading fragment",
			baseDir: "docs",
			src:     "Read [Spec](./TECH_SPEC.md), [Agents](../AGENTS.md#L2), and [Overview](./PRD.md#overview).",
			want:    "Read [Spec](emfile://open/docs/TECH_SPEC.md), [Agents](emfile://open/AGENTS.md#L2), and [Overview](emfile://open/docs/PRD.md).",
		},
		{
			name: "angle bracketed link destination with spaces",
			src:  "Open [guide](<docs/dir a/doc.md#L5>).",
			want: "Open [guide](<emfile://open/docs/dir a/doc.md#L5>).",
		},
		{
			name: "balanced parens in link destination and bracketed route escaping in bare path",
			src:  "See [v1](docs/file_(v1).md#L3) and app/users/[id]/page.tsx:9.",
			want: "See [v1](<emfile://open/docs/file_(v1).md#L3>) and [app/users/\\[id\\]/page.tsx:9](emfile://open/app/users/[id]/page.tsx#L9).",
		},
		{
			name: "non-workspace links, images, and inline code inside links stay untouched",
			src:  "Keep [ext](https://example.com), ![img](internal/a.go), [`a.go`](https://example.com), [missing](internal/missing.go), [internal/a.go](internal/missing.go), [sec](#heading), and [internal/a.go][ref].",
			want: "Keep [ext](https://example.com), ![img](internal/a.go), [`a.go`](https://example.com), [missing](internal/missing.go), [internal/a.go](internal/missing.go), [sec](#heading), and [internal/a.go][ref].",
		},
		{
			name: "inline code file references wrapped as markdown links",
			src:  "Check `internal/a.go:42`, `unique.go`, ``internal/a.go``, and `docs/dir a/doc.md`.",
			want: "Check [`internal/a.go:42`](emfile://open/internal/a.go#L42), [`unique.go`](emfile://open/internal/unique.go), [``internal/a.go``](emfile://open/internal/a.go), and [`docs/dir a/doc.md`](<emfile://open/docs/dir a/doc.md>).",
		},
		{
			name: "bare paths with Chinese and ASCII punctuation kept outside links",
			src:  "请看 internal/a.go:42，以及 docs/PRD.md。也看（internal/a.go:L12-L20）和 @internal/a.go:L12-L20、…/ui/controller.go。",
			want: "请看 [internal/a.go:42](emfile://open/internal/a.go#L42)，以及 [docs/PRD.md](emfile://open/docs/PRD.md)。也看（[internal/a.go:L12-L20](emfile://open/internal/a.go#L12)）和 [@internal/a.go:L12-L20](emfile://open/internal/a.go#L12)、[…/ui/controller.go](emfile://open/internal/workbench/ui/controller.go)。",
		},
		{
			name: "markdown table cells linkified without breaking pipe separators",
			src:  "| File | Line |\n| --- | --- |\n| internal/a.go:42 | docs/PRD.md |",
			want: "| File | Line |\n| --- | --- |\n| [internal/a.go:42](emfile://open/internal/a.go#L42) | [docs/PRD.md](emfile://open/docs/PRD.md) |",
		},
		{
			name: "fenced code blocks backticks and tildes untouched",
			src: strings.Join([]string{
				"Before internal/a.go:1",
				"```go",
				"// internal/a.go:42",
				"docs/PRD.md",
				"```",
				"   ~~~markdown",
				"See `internal/a.go:42` and [x](docs/PRD.md)",
				"   ~~~",
				"After docs/PRD.md",
			}, "\n"),
			want: strings.Join([]string{
				"Before [internal/a.go:1](emfile://open/internal/a.go#L1)",
				"```go",
				"// internal/a.go:42",
				"docs/PRD.md",
				"```",
				"   ~~~markdown",
				"See `internal/a.go:42` and [x](docs/PRD.md)",
				"   ~~~",
				"After [docs/PRD.md](emfile://open/docs/PRD.md)",
			}, "\n"),
		},
		{
			name: "shell commands, missing paths, ambiguous basenames, emails, and URLs untouched",
			src:  "Run `go test ./internal/...` or `cat internal/a.go | head`; missing internal/nope.go; ambiguous index.go; email user@README.md and foo.bar@domain.com; url https://example.com/internal/a.go and mailto:user@README.md.",
			want: "Run `go test ./internal/...` or `cat internal/a.go | head`; missing internal/nope.go; ambiguous index.go; email user@README.md and foo.bar@domain.com; url https://example.com/internal/a.go and mailto:user@README.md.",
		},
		{
			name: "no match returns exact original string including CRLF",
			src:  "Plain text with no files.\r\nSecond line.\r\n",
			want: "Plain text with no files.\r\nSecond line.\r\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := LinkifyWorkspaceMarkdown(root, tc.baseDir, tc.src, files, encode)
			if got != tc.want {
				t.Fatalf("LinkifyWorkspaceMarkdown mismatch:\n got: %q\nwant: %q", got, tc.want)
			}
			// Idempotency: running a second time must not double-link or alter output.
			second := LinkifyWorkspaceMarkdown(root, tc.baseDir, got, files, encode)
			if second != got {
				t.Fatalf("LinkifyWorkspaceMarkdown not idempotent:\nfirst:  %q\nsecond: %q", got, second)
			}
		})
	}
}

func TestExtractWorkspaceFileRefs(t *testing.T) {
	files := []string{
		"docs/PRD.md",
		"internal/workbench/ui/controller.go",
		"pkg/demo.go",
	}
	for i := 1; i <= 15; i++ {
		files = append(files, fmt.Sprintf("many/f%02d.go", i))
	}
	root := makeTestWorkspace(t, files)
	demoURI := absToFileURI(filepath.Join(root, "pkg", "demo.go"), false) + "#L4"

	text := strings.Join([]string{
		"请看 @internal/workbench/ui/controller.go:L12-L20 和 `pkg/demo.go:4`，以及 docs/PRD.md。",
		"重复引用 " + demoURI + " 和 @internal/workbench/ui/controller.go:12（应去重），",
		"不同行号 internal/workbench/ui/controller.go:99（应保留）。",
		"跳过 URL https://example.com/docs/PRD.md 和邮箱 user@PRD.md。",
		"```",
		"many/f01.go",
		"```",
	}, "\n")

	got := ExtractWorkspaceFileRefs(root, text, files)
	want := []WorkspaceFileRef{
		{RelPath: "internal/workbench/ui/controller.go", Line: 12, Display: "internal/workbench/ui/controller.go:12"},
		{RelPath: "pkg/demo.go", Line: 4, Display: "pkg/demo.go:4"},
		{RelPath: "docs/PRD.md", Line: 0, Display: "docs/PRD.md"},
		{RelPath: "internal/workbench/ui/controller.go", Line: 99, Display: "internal/workbench/ui/controller.go:99"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ExtractWorkspaceFileRefs mismatch:\n got: %+v\nwant: %+v", got, want)
	}

	// Verify 12-item cap.
	var manyParts []string
	for i := 1; i <= 15; i++ {
		manyParts = append(manyParts, fmt.Sprintf("many/f%02d.go", i))
	}
	capped := ExtractWorkspaceFileRefs(root, strings.Join(manyParts, " "), files)
	if len(capped) != 12 {
		t.Fatalf("expected 12 capped refs, got %d: %+v", len(capped), capped)
	}
	if capped[0].RelPath != "many/f01.go" || capped[11].RelPath != "many/f12.go" {
		t.Fatalf("unexpected capped order: first=%+v last=%+v", capped[0], capped[11])
	}
}

func TestResolveToolFilePathWithIndex(t *testing.T) {
	files := []string{
		"docs/PRD.md",
		"internal/svc/handler.go",
		"internal/workbench/ui/controller.go",
		"pkg1/index.go",
		"pkg2/index.go",
	}
	root := makeTestWorkspace(t, files)
	handlerAbs := filepath.Join(root, "internal", "svc", "handler.go")

	mustJSON := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	cases := []struct {
		name      string
		rawTarget string
		rawInput  string
		index     []string
		wantRel   string
		wantLine  int
		wantOK    bool
	}{
		{
			name:     "filePath JSON field with file:// URI",
			rawInput: mustJSON(map[string]any{"filePath": absToFileURI(handlerAbs, false) + "#L18"}),
			index:    files,
			wantRel:  "internal/svc/handler.go",
			wantLine: 18,
			wantOK:   true,
		},
		{
			name:     "target_file JSON field with :L10-L20",
			rawInput: mustJSON(map[string]any{"target_file": "internal/svc/handler.go:L10-L20"}),
			index:    files,
			wantRel:  "internal/svc/handler.go",
			wantLine: 10,
			wantOK:   true,
		},
		{
			name:     "TargetPath JSON field",
			rawInput: mustJSON(map[string]any{"TargetPath": "docs/PRD.md", "start_line": 7}),
			index:    files,
			wantRel:  "docs/PRD.md",
			wantLine: 7,
			wantOK:   true,
		},
		{
			name:     "Codex changes array with path",
			rawInput: mustJSON(map[string]any{"changes": []any{map[string]any{"path": "internal/workbench/ui/controller.go:L25"}}}),
			index:    files,
			wantRel:  "internal/workbench/ui/controller.go",
			wantLine: 25,
			wantOK:   true,
		},
		{
			name:     "files string array",
			rawInput: mustJSON(map[string]any{"files": []any{"docs/PRD.md:3"}}),
			index:    files,
			wantRel:  "docs/PRD.md",
			wantLine: 3,
			wantOK:   true,
		},
		{
			name:      "compacted 2-segment tool path resolved uniquely via indexFiles",
			rawTarget: "ui/controller.go:42",
			index:     files,
			wantRel:   "internal/workbench/ui/controller.go",
			wantLine:  42,
			wantOK:    true,
		},
		{
			name:      "compacted 2-segment tool path without indexFiles returns false",
			rawTarget: "ui/controller.go:42",
			index:     nil,
			wantOK:    false,
		},
		{
			name:      "ambiguous basename in tool target rejected",
			rawTarget: "index.go",
			index:     files,
			wantOK:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotRel, gotLine, gotOK := ResolveToolFilePathWithIndex(root, tc.rawTarget, tc.rawInput, tc.index)
			if gotOK != tc.wantOK || gotRel != tc.wantRel || gotLine != tc.wantLine {
				t.Fatalf("ResolveToolFilePathWithIndex(%q, %q) = (%q, %d, %v), want (%q, %d, %v)",
					tc.rawTarget, tc.rawInput, gotRel, gotLine, gotOK, tc.wantRel, tc.wantLine, tc.wantOK)
			}
		})
	}
}

func TestLinkifyWorkspaceMarkdownPercentEncodedAndEmailLocalPart(t *testing.T) {
	files := []string{
		"docs/my spec.md",
		"docs/设计 方案.md",
		"pkg/foo.go",
	}
	root := makeTestWorkspace(t, files)

	encode := func(relPath string, line int) string {
		if line > 0 {
			return fmt.Sprintf("https://embermesh.local/file?path=%s&line=%d", url.QueryEscape(relPath), line)
		}
		return fmt.Sprintf("https://embermesh.local/file?path=%s", url.QueryEscape(relPath))
	}

	// 1. Percent-encoded relative links (spaces & CJK) resolve accurately.
	src := "见 [英文文档](./my%20spec.md#L4) 和 [中文文档](./%E8%AE%BE%E8%AE%A1%20%E6%96%B9%E6%A1%88.md#overview)。"
	got := LinkifyWorkspaceMarkdown(root, "docs", src, files, encode)
	want := "见 [英文文档](" + encode("docs/my spec.md", 4) + ") 和 [中文文档](" + encode("docs/设计 方案.md", 0) + ")。"
	if got != want {
		t.Fatalf("percent-encoded relative link mismatch:\ngot:  %q\nwant: %q", got, want)
	}

	// 2. Email whose local-part matches an existing workspace filename must NOT be linkified.
	emailSrc := "联系 foo.go@example.com 获取支持，但可以打开 foo.go。"
	emailGot := LinkifyWorkspaceMarkdown(root, "", emailSrc, files, encode)
	emailWant := "联系 foo.go@example.com 获取支持，但可以打开 [foo.go](" + encode("pkg/foo.go", 0) + ")。"
	if emailGot != emailWant {
		t.Fatalf("email local-part protection mismatch:\ngot:  %q\nwant: %q", emailGot, emailWant)
	}
}

func TestCompiledWorkspaceFileIndex(t *testing.T) {
	files := []string{
		"internal/workbench/ui/controller.go",
		"docs/PRD.md",
	}
	root := makeTestWorkspace(t, files)
	idx := NewWorkspaceFileIndex(root, files, true)
	if idx == nil {
		t.Fatal("expected non-nil WorkspaceFileIndex")
	}

	if rel, ln, ok := idx.ResolveFileRef("", "controller.go:15"); !ok || rel != "internal/workbench/ui/controller.go" || ln != 15 {
		t.Fatalf("ResolveFileRef mismatch: rel=%q ln=%d ok=%v", rel, ln, ok)
	}
	if rel, ln, ok := idx.ResolveToolFilePath("ui/controller.go:7", ""); !ok || rel != "internal/workbench/ui/controller.go" || ln != 7 {
		t.Fatalf("ResolveToolFilePath mismatch: rel=%q ln=%d ok=%v", rel, ln, ok)
	}
	if _, _, ok := idx.ResolveFileRef("", "fmt.Sprintf"); ok {
		t.Fatal("expected bare identifier fmt.Sprintf rejected by complete index")
	}

	encode := func(relPath string, line int) string {
		return fmt.Sprintf("https://embermesh.local/file?path=%s&line=%d", url.QueryEscape(relPath), line)
	}
	linked := idx.LinkifyMarkdown("", "检查 `controller.go:9` 与 `fmt.Sprintf`。", encode)
	want := "检查 [`controller.go:9`](" + encode("internal/workbench/ui/controller.go", 9) + ") 与 `fmt.Sprintf`。"
	if linked != want {
		t.Fatalf("LinkifyMarkdown mismatch:\ngot:  %q\nwant: %q", linked, want)
	}
	refs := idx.ExtractFileRefs("请看 @docs/PRD.md:L3 和 fmt.Sprintf")
	if len(refs) != 1 || refs[0].RelPath != "docs/PRD.md" || refs[0].Line != 3 {
		t.Fatalf("ExtractFileRefs mismatch: %+v", refs)
	}

	// Root-level gitignored file (.env) and baseDir sibling (docs/local.md) not listed in git ls-files
	// must still resolve even when complete=true.
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("PORT=8080\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "local.md"), []byte("# local\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	idx2 := NewWorkspaceFileIndex(root, files, true)
	if rel, _, ok := idx2.ResolveFileRef("", ".env"); !ok || rel != ".env" {
		t.Fatalf("expected root gitignored .env resolved, got rel=%q ok=%v", rel, ok)
	}
	if rel, _, ok := idx2.ResolveFileRef("docs", "local.md"); !ok || rel != "docs/local.md" {
		t.Fatalf("expected baseDir gitignored sibling resolved, got rel=%q ok=%v", rel, ok)
	}

	// Markdown strikethrough ~~docs/PRD.md~~ must keep ~~ delimiters outside the generated link.
	strike := idx2.LinkifyMarkdown("", "已废弃 ~~docs/PRD.md~~ 请看新版。", encode)
	wantStrike := "已废弃 ~~[docs/PRD.md](" + encode("docs/PRD.md", 0) + ")~~ 请看新版。"
	if strike != wantStrike {
		t.Fatalf("strikethrough linkify mismatch:\ngot:  %q\nwant: %q", strike, wantStrike)
	}

	// Backslashes before punctuation in bare paths must be escaped in Markdown link labels.
	if err := os.MkdirAll(filepath.Join(root, ".github"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".github", "ci.yml"), []byte("name: ci\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	winRel := `.\.github\ci.yml`
	winLinked := idx2.LinkifyMarkdown("", "检查 "+winRel, encode)
	wantWin := `检查 [.\\.github\ci.yml](` + encode(".github/ci.yml", 0) + ")"
	if winLinked != wantWin {
		t.Fatalf("backslash label escaping mismatch:\ngot:  %q\nwant: %q", winLinked, wantWin)
	}
}
