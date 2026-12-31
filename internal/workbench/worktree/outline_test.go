package worktree

import (
	"fmt"
	"strings"
	"testing"
)

func TestExtractDocumentOutlineGoAndIncompleteSyntax(t *testing.T) {
	goSrc := `package sample

const (
	MaxItems = 100
	_        = 0
)

var (
	DefaultName = "ember"
	_           = DefaultName
)

type AliasID string

type Server struct {
	Addr string
}

type Runner interface {
	Run() error
}

func NewServer(addr string) *Server {
	return &Server{Addr: addr}
}

func (s *Server) Start() error {
	return nil
}

func (s Server) String() string {
	return s.Addr
}
`
	syms := ExtractDocumentOutline("server.go", goSrc)
	want := []OutlineSymbol{
		{Name: "MaxItems", Kind: SymbolConst, Line: 4, Depth: 0},
		{Name: "DefaultName", Kind: SymbolVar, Line: 9, Depth: 0},
		{Name: "AliasID", Kind: SymbolType, Line: 13, Depth: 0},
		{Name: "Server", Kind: SymbolStruct, Line: 15, Depth: 0},
		{Name: "Runner", Kind: SymbolInterface, Line: 19, Depth: 0},
		{Name: "NewServer", Kind: SymbolFunc, Line: 23, Depth: 0},
		{Name: "Start", Detail: "(*Server)", Kind: SymbolMethod, Line: 27, Depth: 0},
		{Name: "String", Detail: "Server", Kind: SymbolMethod, Line: 31, Depth: 0},
	}
	assertOutlineSymbols(t, syms, want)

	// Incomplete Go syntax mid-edit should still extract valid preceding symbols.
	incompleteGo := `package editing

type Config struct {
	Port int
}

func Build() *Config {
	return &Config{Port: 8080}
}

func BrokenMidEdit(
`
	partial := ExtractDocumentOutline("editing.go", incompleteGo)
	if len(partial) < 2 {
		t.Fatalf("expected valid symbols from partial Go AST, got %+v", partial)
	}
	if partial[0].Name != "Config" || partial[0].Kind != SymbolStruct || partial[0].Line != 3 {
		t.Fatalf("unexpected first partial symbol: %+v", partial[0])
	}
	if partial[1].Name != "Build" || partial[1].Kind != SymbolFunc || partial[1].Line != 7 {
		t.Fatalf("unexpected second partial symbol: %+v", partial[1])
	}
}

func TestExtractDocumentOutlineMarkdownFences(t *testing.T) {
	mdSrc := "# Title #\r\n\r\n" +
		"```bash\r\n" +
		"# not a heading inside backtick fence\r\n" +
		"## also ignored\r\n" +
		"```\r\n\r\n" +
		"## Section A ##\r\n\r\n" +
		"~~~python\r\n" +
		"# comment inside tilde fence\r\n" +
		"### still ignored\r\n" +
		"~~~\r\n\r\n" +
		"### Subsection C#\r\n"

	syms := ExtractDocumentOutline("README.md", mdSrc)
	want := []OutlineSymbol{
		{Name: "Title", Detail: "H1", Kind: SymbolHeading, Line: 1, Depth: 0},
		{Name: "Section A", Detail: "H2", Kind: SymbolHeading, Line: 8, Depth: 1},
		{Name: "Subsection C#", Detail: "H3", Kind: SymbolHeading, Line: 15, Depth: 2},
	}
	assertOutlineSymbols(t, syms, want)

	// Starting from H2 normalizes Depth relative to minLevel (H2 -> Depth 0, H3 -> Depth 1).
	subMd := "## Overview\n\n### Details\n"
	assertOutlineSymbols(t, ExtractDocumentOutline("guide.markdown", subMd), []OutlineSymbol{
		{Name: "Overview", Detail: "H2", Kind: SymbolHeading, Line: 1, Depth: 0},
		{Name: "Details", Detail: "H3", Kind: SymbolHeading, Line: 3, Depth: 1},
	})
}

func TestExtractDocumentOutlineTypeScriptAndJS(t *testing.T) {
	tsSrc := `// export function CommentedOut() {}
/*
export class BlockCommented {}
*/
export interface UserProfile {
  id: string
}

export type Role = "admin" | "member"

export enum Status {
  Active,
}

export default class UserService {
  get() {}
}

export async function fetchUser(id: string) {
  return id
}

export const formatUser = (name: string) => name.trim()

export const msg = "a => b"
export const tpl = ` + "`x => y`" + `
export const wrapped = ("a => b")

export const onClick: (e: Event) => void = (e) => {}

export const identity = <T>(x: T) => x

export const double = x => x * 2

const loadAsync = async (id: string) => {
  const localHelper = () => 42
  return localHelper()
}
`
	syms := ExtractDocumentOutline("src/service.ts", tsSrc)
	want := []OutlineSymbol{
		{Name: "UserProfile", Kind: SymbolInterface, Line: 5, Depth: 0},
		{Name: "Role", Kind: SymbolType, Line: 9, Depth: 0},
		{Name: "Status", Detail: "enum", Kind: SymbolType, Line: 11, Depth: 0},
		{Name: "UserService", Kind: SymbolClass, Line: 15, Depth: 0},
		{Name: "fetchUser", Detail: "async", Kind: SymbolFunc, Line: 19, Depth: 0},
		{Name: "formatUser", Kind: SymbolFunc, Line: 23, Depth: 0},
		{Name: "onClick", Kind: SymbolFunc, Line: 29, Depth: 0},
		{Name: "identity", Kind: SymbolFunc, Line: 31, Depth: 0},
		{Name: "double", Kind: SymbolFunc, Line: 33, Depth: 0},
		{Name: "loadAsync", Detail: "async", Kind: SymbolFunc, Line: 35, Depth: 0},
	}
	assertOutlineSymbols(t, syms, want)
}

func TestExtractDocumentOutlinePython(t *testing.T) {
	pySrc := `# def ignored_comment():
class Worker:
    """
    def ignored_docstring():
    """
    def __init__(self):
        pass

    async def run(self):
        def inner_helper():
            return 1
        return inner_helper()

SQL = """
def fake():
    pass
"""

RAW = r'''
class FakeClass:
    pass
'''

INLINE = """one line"""  # trailing """ comment

def real():
    return True
`
	syms := ExtractDocumentOutline("worker.py", pySrc)
	want := []OutlineSymbol{
		{Name: "Worker", Kind: SymbolClass, Line: 2, Depth: 0},
		{Name: "__init__", Kind: SymbolMethod, Line: 6, Depth: 1},
		{Name: "run", Detail: "async", Kind: SymbolMethod, Line: 9, Depth: 1},
		{Name: "inner_helper", Kind: SymbolFunc, Line: 10, Depth: 2},
		{Name: "real", Kind: SymbolFunc, Line: 26, Depth: 0},
	}
	assertOutlineSymbols(t, syms, want)
}

func TestExtractDocumentOutlineRust(t *testing.T) {
	rsSrc := `// fn commented() {}
#[derive(Debug)]
pub struct Engine {
    id: u32,
}

pub(crate) enum Mode {
    Fast,
}

pub trait Executor {
    fn execute(&self);
}

impl Engine {
    pub async fn start(&self) {}
}

pub unsafe fn raw_entry() {}
`
	syms := ExtractDocumentOutline("engine.rs", rsSrc)
	want := []OutlineSymbol{
		{Name: "Engine", Kind: SymbolStruct, Line: 3, Depth: 0},
		{Name: "Mode", Detail: "enum", Kind: SymbolType, Line: 7, Depth: 0},
		{Name: "Executor", Kind: SymbolInterface, Line: 11, Depth: 0},
		{Name: "execute", Kind: SymbolMethod, Line: 12, Depth: 1},
		{Name: "Engine", Detail: "impl", Kind: SymbolType, Line: 15, Depth: 0},
		{Name: "start", Detail: "async", Kind: SymbolMethod, Line: 16, Depth: 1},
		{Name: "raw_entry", Kind: SymbolFunc, Line: 19, Depth: 0},
	}
	assertOutlineSymbols(t, syms, want)
}

func TestExtractDocumentOutlineConfigFormats(t *testing.T) {
	tomlSrc := `# comment
[package]
name = "demo"

[package.metadata]
owner = "team"

[[bin]]
name = "cli"
`
	assertOutlineSymbols(t, ExtractDocumentOutline("Cargo.toml", tomlSrc), []OutlineSymbol{
		{Name: "package", Kind: SymbolSection, Line: 2, Depth: 0},
		{Name: "package.metadata", Kind: SymbolSection, Line: 5, Depth: 1},
		{Name: "bin", Detail: "array", Kind: SymbolSection, Line: 8, Depth: 0},
	})

	yamlSrc := `---
# top comment
version: "2"
linters:
  enable:
    - govet
"quoted:key": value
- ignored_list_item: true
`
	assertOutlineSymbols(t, ExtractDocumentOutline(".golangci.yml", yamlSrc), []OutlineSymbol{
		{Name: "version", Kind: SymbolSection, Line: 3, Depth: 0},
		{Name: "linters", Kind: SymbolSection, Line: 4, Depth: 0},
		{Name: "quoted:key", Kind: SymbolSection, Line: 7, Depth: 0},
	})

	jsonSrc := `{
  "title": "中文标题",
  "name": "embermesh",
  "scripts": {
    "build": "go build",
    "nested": [1, 2, {"k": "v"}]
  },
  "version": "1.0.0"
}
`
	assertOutlineSymbols(t, ExtractDocumentOutline("package.json", jsonSrc), []OutlineSymbol{
		{Name: "title", Kind: SymbolSection, Line: 2, Depth: 0},
		{Name: "name", Kind: SymbolSection, Line: 3, Depth: 0},
		{Name: "scripts", Kind: SymbolSection, Line: 4, Depth: 0},
		{Name: "version", Kind: SymbolSection, Line: 8, Depth: 0},
	})
}

func TestExtractDocumentOutlineCapAndEdgeCases(t *testing.T) {
	if got := ExtractDocumentOutline("main.go", "   \n\t\n"); got != nil {
		t.Fatalf("expected nil for blank content, got %+v", got)
	}
	if got := ExtractDocumentOutline("notes.txt", "# heading\nfunc foo() {}\n"); got != nil {
		t.Fatalf("expected nil for unknown extension, got %+v", got)
	}

	var b strings.Builder
	b.WriteString("package big\n\n")
	for i := 0; i < 620; i++ {
		fmt.Fprintf(&b, "func Fn%03d() {}\n", i)
	}
	got := ExtractDocumentOutline("big.go", b.String())
	if len(got) != maxOutlineSymbols {
		t.Fatalf("expected outline capped at %d symbols, got %d", maxOutlineSymbols, len(got))
	}
	if got[0].Name != "Fn000" || got[maxOutlineSymbols-1].Name != "Fn499" {
		t.Fatalf("unexpected first/last capped symbols: first=%+v last=%+v", got[0], got[len(got)-1])
	}
}

func assertOutlineSymbols(t *testing.T, got, want []OutlineSymbol) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("symbol count mismatch: got %d, want %d\ngot:  %+v\nwant: %+v", len(got), len(want), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("symbol[%d] mismatch:\n got: %+v\nwant: %+v", i, got[i], want[i])
		}
	}
}
