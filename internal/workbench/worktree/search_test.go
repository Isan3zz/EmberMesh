package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func writeWorkspaceTestFile(t *testing.T, root, rel string, data []byte) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSearchWorkspaceLiteralCaseAndSkipping(t *testing.T) {
	ctx := context.Background()

	// Exercise both a plain folder and a real git repo.
	plain := t.TempDir()
	writeWorkspaceTestFile(t, plain, "b/two.go", []byte("package b\r\n\r\n    func HelloWorld() {}\r\n"))
	writeWorkspaceTestFile(t, plain, "a/one.go", []byte("package a\n\n// hello world\nfunc hello() {}\n"))
	writeWorkspaceTestFile(t, plain, "docs/guide.md", []byte("# HELLO Guide\n"))
	writeWorkspaceTestFile(t, plain, "bin/blob.dat", []byte{0x00, 'h', 'e', 'l', 'l', 'o', 0x00})
	writeWorkspaceTestFile(t, plain, "node_modules/pkg/index.js", []byte("const hello = 1;\n"))
	writeWorkspaceTestFile(t, plain, ".git/config", []byte("hello = true\n"))
	writeWorkspaceTestFile(t, plain, "huge.txt", append(bytes.Repeat([]byte("x"), MaxEditableFileBytes+32), []byte("hello")...))

	// Empty query returns empty result cleanly.
	emptyRes, err := SearchWorkspace(ctx, plain, SearchOptions{Query: "   "})
	if err != nil || len(emptyRes.Files) != 0 || emptyRes.TotalMatches != 0 {
		t.Fatalf("expected empty result for blank query, got res=%+v err=%v", emptyRes, err)
	}
	// Invalid workDir returns error.
	if _, err := SearchWorkspace(ctx, "", SearchOptions{Query: "hello"}); err == nil {
		t.Fatal("expected error for empty workDir")
	}

	// Case-insensitive literal search.
	res, err := SearchWorkspace(ctx, plain, SearchOptions{Query: "hello"})
	if err != nil {
		t.Fatalf("SearchWorkspace case-insensitive failed: %v", err)
	}
	if res.Query != "hello" || res.Truncated {
		t.Fatalf("unexpected result metadata: %+v", res)
	}
	if res.FilesSearched != 3 {
		t.Fatalf("expected 3 text files searched (skipping binary/huge/node_modules/.git), got %d", res.FilesSearched)
	}
	if len(res.Files) != 3 || res.TotalMatches != 4 {
		t.Fatalf("expected 3 matching files and 4 matches, got files=%d total=%d (%+v)", len(res.Files), res.TotalMatches, res)
	}
	// Deterministic ascending RelPath order.
	if res.Files[0].RelPath != "a/one.go" || res.Files[1].RelPath != "b/two.go" || res.Files[2].RelPath != "docs/guide.md" {
		t.Fatalf("unexpected file sort order: %+v", res.Files)
	}

	// Verify CRLF line numbers, 1-based rune column, trimmed LineText, and exact match offsets.
	mTwo := res.Files[1].Matches[0]
	if mTwo.Line != 3 || mTwo.Column != 10 {
		t.Fatalf("expected b/two.go match at line 3 col 10, got %+v", mTwo)
	}
	if mTwo.LineText != "func HelloWorld() {}" {
		t.Fatalf("expected trimmed LineText, got %q", mTwo.LineText)
	}
	if got := mTwo.LineText[mTwo.MatchStart:mTwo.MatchEnd]; got != "Hello" {
		t.Fatalf("expected slice %q, got %q (start=%d end=%d)", "Hello", got, mTwo.MatchStart, mTwo.MatchEnd)
	}

	// Case-sensitive search only matches lowercase "hello".
	csRes, err := SearchWorkspace(ctx, plain, SearchOptions{Query: "hello", CaseSensitive: true})
	if err != nil {
		t.Fatalf("SearchWorkspace case-sensitive failed: %v", err)
	}
	if len(csRes.Files) != 1 || csRes.Files[0].RelPath != "a/one.go" || csRes.TotalMatches != 2 {
		t.Fatalf("expected only a/one.go (2 matches) for case-sensitive search, got %+v", csRes)
	}

	// Also verify inside a real Git repository (gitignored .env skipped by ListWorkspaceFiles).
	repo := initTestRepo(t)
	gitRes, err := SearchWorkspace(ctx, repo, SearchOptions{Query: "SECRET_LOCAL"})
	if err != nil {
		t.Fatalf("SearchWorkspace git repo failed: %v", err)
	}
	if gitRes.TotalMatches != 0 {
		t.Fatalf("expected gitignored .env skipped, got %+v", gitRes)
	}
	mainRes, err := SearchWorkspace(ctx, repo, SearchOptions{Query: "func main"})
	if err != nil || mainRes.TotalMatches != 1 || mainRes.Files[0].RelPath != "main.go" {
		t.Fatalf("expected main.go match in git repo, got res=%+v err=%v", mainRes, err)
	}
}

func TestSearchWorkspaceRegexpAndUnicodeOffsets(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	// Include CJK characters and Turkish dotted capital I (İ U+0130, 2 bytes -> 'i' 1 byte in ToLower).
	writeWorkspaceTestFile(t, root, "unicode.go", []byte(
		"package u\n"+
			"  // 搜索 SearchTarget 结束\n"+
			"\tİFooBar = 42\n"+
			"var item_123 = 7\n",
	))

	// Invalid regexp returns error.
	if _, err := SearchWorkspace(ctx, root, SearchOptions{Query: "[unclosed", Regexp: true}); err == nil {
		t.Fatal("expected invalid regexp error")
	}

	// Case-insensitive literal with CJK prefix.
	cjkRes, err := SearchWorkspace(ctx, root, SearchOptions{Query: "searchtarget"})
	if err != nil || cjkRes.TotalMatches != 1 {
		t.Fatalf("expected 1 CJK-line match, got res=%+v err=%v", cjkRes, err)
	}
	mCJK := cjkRes.Files[0].Matches[0]
	// Original line: "  // 搜索 SearchTarget 结束" -> runes before 'S': ' ',' ','/','/',' ','搜','索',' ' = 8 -> Column 9.
	if mCJK.Line != 2 || mCJK.Column != 9 {
		t.Fatalf("unexpected CJK match position: %+v", mCJK)
	}
	if got := mCJK.LineText[mCJK.MatchStart:mCJK.MatchEnd]; got != "SearchTarget" {
		t.Fatalf("unexpected CJK match slice: %q in %q", got, mCJK.LineText)
	}

	// Case-insensitive literal after Unicode rune whose lowercase byte length shrinks (İ -> i).
	turkRes, err := SearchWorkspace(ctx, root, SearchOptions{Query: "foobar"})
	if err != nil || turkRes.TotalMatches != 1 {
		t.Fatalf("expected 1 Turkish-prefix match, got res=%+v err=%v", turkRes, err)
	}
	mTurk := turkRes.Files[0].Matches[0]
	// Original line: "\tİFooBar = 42" -> runes before 'F': '\t','İ' = 2 -> Column 3.
	if mTurk.Line != 3 || mTurk.Column != 3 {
		t.Fatalf("unexpected Turkish-prefix match position: %+v", mTurk)
	}
	if got := mTurk.LineText[mTurk.MatchStart:mTurk.MatchEnd]; got != "FooBar" {
		t.Fatalf("unexpected Turkish-prefix match slice: %q in %q", got, mTurk.LineText)
	}

	// Regexp match (case-insensitive vs case-sensitive).
	reRes, err := SearchWorkspace(ctx, root, SearchOptions{Query: `ITEM_\d+`, Regexp: true})
	if err != nil || reRes.TotalMatches != 1 {
		t.Fatalf("expected 1 case-insensitive regex match, got res=%+v err=%v", reRes, err)
	}
	mRe := reRes.Files[0].Matches[0]
	if got := mRe.LineText[mRe.MatchStart:mRe.MatchEnd]; got != "item_123" {
		t.Fatalf("unexpected regex match slice: %q", got)
	}

	reCSRes, err := SearchWorkspace(ctx, root, SearchOptions{Query: `ITEM_\d+`, Regexp: true, CaseSensitive: true})
	if err != nil || reCSRes.TotalMatches != 0 {
		t.Fatalf("expected 0 case-sensitive regex matches, got res=%+v err=%v", reCSRes, err)
	}
}

func TestSearchWorkspacePathFilter(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	for _, rel := range []string{
		"internal/ui/view.go",
		"internal/ui/view_test.go",
		"internal/app/service.go",
		"docs/readme.md",
		"README.txt",
	} {
		writeWorkspaceTestFile(t, root, rel, []byte("needle here\n"))
	}

	cases := []struct {
		name      string
		filter    string
		wantPaths []string
	}{
		{
			name:      "single glob",
			filter:    "*.md",
			wantPaths: []string{"docs/readme.md"},
		},
		{
			name:      "comma separated globs",
			filter:    "*.md, *.txt",
			wantPaths: []string{"README.txt", "docs/readme.md"},
		},
		{
			name:      "directory substring with backslash",
			filter:    `internal\ui\`,
			wantPaths: []string{"internal/ui/view.go", "internal/ui/view_test.go"},
		},
		{
			name:      "include glob with negation",
			filter:    "*.go !*_test.go",
			wantPaths: []string{"internal/app/service.go", "internal/ui/view.go"},
		},
		{
			name:      "negation only",
			filter:    "!internal/ !*.txt",
			wantPaths: []string{"docs/readme.md"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := SearchWorkspace(ctx, root, SearchOptions{
				Query:      "needle",
				PathFilter: tc.filter,
			})
			if err != nil {
				t.Fatalf("SearchWorkspace(%q) failed: %v", tc.filter, err)
			}
			var got []string
			for _, f := range res.Files {
				got = append(got, f.RelPath)
			}
			if strings.Join(got, ",") != strings.Join(tc.wantPaths, ",") {
				t.Fatalf("filter %q paths = %v, want %v", tc.filter, got, tc.wantPaths)
			}
		})
	}
}

func TestSearchWorkspaceLongLineWindowing(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	startLine := "   " + strings.Repeat("a", 10) + "TARGET_START" + strings.Repeat("b", 400)
	midLine := strings.Repeat("中", 200) + "TARGET_MID" + strings.Repeat("文", 200)
	endLine := strings.Repeat("z", 400) + "TARGET_END" + "   "
	giantMatch := strings.Repeat("p", 30) + strings.Repeat("M", MaxSearchSnippetRunes+60) + strings.Repeat("q", 30)

	writeWorkspaceTestFile(t, root, "long.txt", []byte(strings.Join([]string{
		startLine,
		midLine,
		endLine,
		giantMatch,
	}, "\n")+"\n"))

	for _, tc := range []struct {
		query   string
		wantCol int
		wantHit string
	}{
		{query: "TARGET_START", wantCol: 14, wantHit: "TARGET_START"},
		{query: "TARGET_MID", wantCol: 201, wantHit: "TARGET_MID"},
		{query: "TARGET_END", wantCol: 401, wantHit: "TARGET_END"},
	} {
		res, err := SearchWorkspace(ctx, root, SearchOptions{Query: tc.query})
		if err != nil || res.TotalMatches != 1 {
			t.Fatalf("query %q: expected 1 match, got res=%+v err=%v", tc.query, res, err)
		}
		m := res.Files[0].Matches[0]
		if m.Column != tc.wantCol {
			t.Fatalf("query %q: col=%d, want %d", tc.query, m.Column, tc.wantCol)
		}
		if runeLen := utf8.RuneCountInString(m.LineText); runeLen > MaxSearchSnippetRunes {
			t.Fatalf("query %q: snippet rune length %d exceeds cap %d", tc.query, runeLen, MaxSearchSnippetRunes)
		}
		if !utf8.ValidString(m.LineText) {
			t.Fatalf("query %q: snippet is not valid UTF-8", tc.query)
		}
		if m.MatchStart < 0 || m.MatchEnd <= m.MatchStart || m.MatchEnd > len(m.LineText) {
			t.Fatalf("query %q: invalid match offsets [%d:%d] in len=%d", tc.query, m.MatchStart, m.MatchEnd, len(m.LineText))
		}
		if got := m.LineText[m.MatchStart:m.MatchEnd]; got != tc.wantHit {
			t.Fatalf("query %q: snippet match = %q, want %q", tc.query, got, tc.wantHit)
		}
	}

	// Giant match exceeding MaxSearchSnippetRunes must remain valid UTF-8 and bounded.
	giantQuery := strings.Repeat("M", MaxSearchSnippetRunes+60)
	gRes, err := SearchWorkspace(ctx, root, SearchOptions{Query: giantQuery})
	if err != nil || gRes.TotalMatches != 1 {
		t.Fatalf("giant query failed: res=%+v err=%v", gRes, err)
	}
	gm := gRes.Files[0].Matches[0]
	if utf8.RuneCountInString(gm.LineText) > MaxSearchSnippetRunes || !utf8.ValidString(gm.LineText) {
		t.Fatalf("giant snippet invalid or too long: runes=%d", utf8.RuneCountInString(gm.LineText))
	}
	if gm.MatchStart < 0 || gm.MatchEnd <= gm.MatchStart || gm.MatchEnd > len(gm.LineText) {
		t.Fatalf("giant match offsets out of range: [%d:%d] len=%d", gm.MatchStart, gm.MatchEnd, len(gm.LineText))
	}
	if strings.Trim(gm.LineText[gm.MatchStart:gm.MatchEnd], "M") != "" {
		t.Fatalf("expected visible portion of giant match to be all 'M', got %q", gm.LineText[gm.MatchStart:gm.MatchEnd])
	}
}

func TestSearchWorkspaceCapsTruncationAndCancel(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	// Create 10 files with 10 matching lines each (100 matches total).
	var content strings.Builder
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(&content, "line %d token\n", i)
	}
	for f := 0; f < 10; f++ {
		writeWorkspaceTestFile(t, root, fmt.Sprintf("f_%02d.txt", f), []byte(content.String()))
	}

	// MaxMatchesPerFile cap.
	perFileRes, err := SearchWorkspace(ctx, root, SearchOptions{
		Query:             "token",
		MaxMatches:        500,
		MaxMatchesPerFile: 3,
	})
	if err != nil {
		t.Fatalf("MaxMatchesPerFile search failed: %v", err)
	}
	if !perFileRes.Truncated || perFileRes.TotalMatches != 30 {
		t.Fatalf("expected Truncated=true TotalMatches=30, got %+v", perFileRes)
	}
	for _, fg := range perFileRes.Files {
		if len(fg.Matches) != 3 {
			t.Fatalf("expected 3 matches in %s, got %d", fg.RelPath, len(fg.Matches))
		}
	}

	// Global MaxMatches cap.
	globalRes, err := SearchWorkspace(ctx, root, SearchOptions{
		Query:             "token",
		MaxMatches:        12,
		MaxMatchesPerFile: 50,
	})
	if err != nil {
		t.Fatalf("MaxMatches search failed: %v", err)
	}
	if !globalRes.Truncated || globalRes.TotalMatches != 12 {
		t.Fatalf("expected Truncated=true TotalMatches=12, got %+v", globalRes)
	}

	// Cancelled context returns context.Canceled.
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := SearchWorkspace(cancelCtx, root, SearchOptions{Query: "token"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
