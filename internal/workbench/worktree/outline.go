package worktree

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"sort"
	"strings"
)

const (
	maxOutlineSymbols = 500
	maxOutlineDepth   = 4
)

// OutlineSymbolKind classifies a structural symbol in a source or document outline.
type OutlineSymbolKind string

const (
	SymbolFunc      OutlineSymbolKind = "func"
	SymbolMethod    OutlineSymbolKind = "method"
	SymbolType      OutlineSymbolKind = "type"
	SymbolStruct    OutlineSymbolKind = "struct"
	SymbolInterface OutlineSymbolKind = "interface"
	SymbolConst     OutlineSymbolKind = "const"
	SymbolVar       OutlineSymbolKind = "var"
	SymbolClass     OutlineSymbolKind = "class"
	SymbolHeading   OutlineSymbolKind = "heading"
	SymbolSection   OutlineSymbolKind = "section"
)

// OutlineSymbol describes a navigable symbol or section extracted from a document.
type OutlineSymbol struct {
	Name   string
	Detail string
	Kind   OutlineSymbolKind
	Line   int // 1-based line number
	Depth  int // 0-based nesting depth
}

// ExtractDocumentOutline extracts an ordered list of structural symbols for supported file
// extensions using pure-Go parsers and line scanners, capped at maxOutlineSymbols.
func ExtractDocumentOutline(fileName, content string) []OutlineSymbol {
	normalized := normalizeLineEndings(content)
	if strings.TrimSpace(normalized) == "" {
		return nil
	}

	ext := strings.ToLower(path.Ext(strings.ReplaceAll(strings.TrimSpace(fileName), "\\", "/")))
	var symbols []OutlineSymbol
	switch ext {
	case ".go":
		symbols = extractGoOutline(fileName, normalized)
	case ".md", ".markdown":
		symbols = extractMarkdownOutline(normalized)
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs":
		symbols = extractJSOutline(normalized)
	case ".py":
		symbols = extractPythonOutline(normalized)
	case ".rs":
		symbols = extractRustOutline(normalized)
	case ".toml", ".ini":
		symbols = extractTOMLOutline(normalized)
	case ".yml", ".yaml":
		symbols = extractYAMLOutline(normalized)
	case ".json":
		symbols = extractJSONOutline(normalized)
	default:
		return nil
	}

	if len(symbols) > maxOutlineSymbols {
		symbols = symbols[:maxOutlineSymbols]
	}
	if len(symbols) == 0 {
		return nil
	}
	return symbols
}

func extractGoOutline(fileName, src string) []OutlineSymbol {
	fset := token.NewFileSet()
	file, _ := parser.ParseFile(fset, fileName, src, parser.SkipObjectResolution)
	if file == nil {
		return nil
	}

	out := make([]OutlineSymbol, 0, len(file.Decls))
	for _, decl := range file.Decls {
		if len(out) >= maxOutlineSymbols {
			break
		}
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if sym, ok := buildGoFuncSymbol(fset, d); ok {
				out = append(out, sym)
			}
		case *ast.GenDecl:
			out = appendGoGenDeclSymbols(out, fset, d)
		}
	}
	return out
}

func buildGoFuncSymbol(fset *token.FileSet, d *ast.FuncDecl) (OutlineSymbol, bool) {
	if d.Name == nil || d.Name.Name == "" || d.Name.Name == "_" {
		return OutlineSymbol{}, false
	}
	kind := SymbolFunc
	detail := ""
	if d.Recv != nil && len(d.Recv.List) > 0 {
		kind = SymbolMethod
		detail = formatGoReceiver(d.Recv.List[0].Type)
	}
	return OutlineSymbol{
		Name:   d.Name.Name,
		Detail: detail,
		Kind:   kind,
		Line:   fset.Position(d.Pos()).Line,
		Depth:  0,
	}, true
}

func appendGoGenDeclSymbols(out []OutlineSymbol, fset *token.FileSet, d *ast.GenDecl) []OutlineSymbol {
	switch d.Tok {
	case token.TYPE:
		for _, spec := range d.Specs {
			if len(out) >= maxOutlineSymbols {
				break
			}
			ts, ok := spec.(*ast.TypeSpec)
			if !ok || ts.Name == nil || ts.Name.Name == "" || ts.Name.Name == "_" {
				continue
			}
			out = append(out, OutlineSymbol{
				Name:  ts.Name.Name,
				Kind:  classifyGoTypeKind(ts.Type),
				Line:  fset.Position(ts.Pos()).Line,
				Depth: 0,
			})
		}
	case token.CONST, token.VAR:
		kind := SymbolConst
		if d.Tok == token.VAR {
			kind = SymbolVar
		}
		for _, spec := range d.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for _, ident := range vs.Names {
				if len(out) >= maxOutlineSymbols {
					return out
				}
				if ident == nil || ident.Name == "" || ident.Name == "_" {
					continue
				}
				out = append(out, OutlineSymbol{
					Name:  ident.Name,
					Kind:  kind,
					Line:  fset.Position(ident.Pos()).Line,
					Depth: 0,
				})
			}
		}
	}
	return out
}

func classifyGoTypeKind(expr ast.Expr) OutlineSymbolKind {
	switch expr.(type) {
	case *ast.StructType:
		return SymbolStruct
	case *ast.InterfaceType:
		return SymbolInterface
	default:
		return SymbolType
	}
}

func formatGoReceiver(expr ast.Expr) string {
	if star, ok := expr.(*ast.StarExpr); ok {
		return "(*" + formatGoTypeExpr(star.X) + ")"
	}
	return formatGoTypeExpr(expr)
}

func formatGoTypeExpr(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return "*" + formatGoTypeExpr(t.X)
	case *ast.SelectorExpr:
		return formatGoTypeExpr(t.X) + "." + t.Sel.Name
	case *ast.IndexExpr:
		return formatGoTypeExpr(t.X) + "[" + formatGoTypeExpr(t.Index) + "]"
	case *ast.IndexListExpr:
		parts := make([]string, 0, len(t.Indices))
		for _, idx := range t.Indices {
			parts = append(parts, formatGoTypeExpr(idx))
		}
		return formatGoTypeExpr(t.X) + "[" + strings.Join(parts, ", ") + "]"
	default:
		return ""
	}
}

type rawMarkdownHeading struct {
	title string
	level int
	line  int
}

func extractMarkdownOutline(src string) []OutlineSymbol {
	lines := strings.Split(src, "\n")
	var headings []rawMarkdownHeading
	minLevel := 7
	inFence := false
	var fenceChar byte
	fenceLen := 0

	for i, line := range lines {
		if len(headings) >= maxOutlineSymbols {
			break
		}
		ch, count, rest, isFence := parseMarkdownFence(line)
		if inFence {
			if isFence && ch == fenceChar && count >= fenceLen && strings.TrimSpace(rest) == "" {
				inFence = false
			}
			continue
		}
		if isFence && (ch != '`' || !strings.ContainsRune(rest, '`')) {
			inFence = true
			fenceChar = ch
			fenceLen = count
			continue
		}

		title, level, ok := parseATXHeading(line)
		if !ok {
			continue
		}
		if level < minLevel {
			minLevel = level
		}
		headings = append(headings, rawMarkdownHeading{
			title: title,
			level: level,
			line:  i + 1,
		})
	}

	out := make([]OutlineSymbol, 0, len(headings))
	for _, h := range headings {
		depth := min(max(h.level-minLevel, 0), maxOutlineDepth)
		out = append(out, OutlineSymbol{
			Name:   h.title,
			Detail: fmt.Sprintf("H%d", h.level),
			Kind:   SymbolHeading,
			Line:   h.line,
			Depth:  depth,
		})
	}
	return out
}

func parseMarkdownFence(line string) (char byte, count int, rest string, ok bool) {
	trimmed, indent := trimUpToThreeSpaces(line)
	if indent > 3 || len(trimmed) < 3 {
		return 0, 0, "", false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, "", false
	}
	count = 0
	for count < len(trimmed) && trimmed[count] == ch {
		count++
	}
	if count < 3 {
		return 0, 0, "", false
	}
	return ch, count, trimmed[count:], true
}

func parseATXHeading(line string) (title string, level int, ok bool) {
	trimmed, indent := trimUpToThreeSpaces(line)
	if indent > 3 || len(trimmed) == 0 || trimmed[0] != '#' {
		return "", 0, false
	}
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}
	if level < 1 || level > 6 {
		return "", 0, false
	}
	if level < len(trimmed) && trimmed[level] != ' ' && trimmed[level] != '\t' {
		return "", 0, false
	}
	body := stripTrailingATXHashes(strings.TrimSpace(trimmed[level:]))
	if body == "" {
		return "", 0, false
	}
	return body, level, true
}

func stripTrailingATXHashes(s string) string {
	trimmed := strings.TrimRight(s, " \t")
	if trimmed == "" || trimmed[len(trimmed)-1] != '#' {
		return trimmed
	}
	withoutHashes := strings.TrimRight(trimmed, "#")
	if withoutHashes == "" {
		return ""
	}
	last := withoutHashes[len(withoutHashes)-1]
	if last == ' ' || last == '\t' {
		return strings.TrimRight(withoutHashes, " \t")
	}
	return trimmed
}

func trimUpToThreeSpaces(line string) (string, int) {
	spaces := 0
	for spaces < len(line) && line[spaces] == ' ' {
		spaces++
	}
	if spaces > 3 {
		return line, spaces
	}
	return line[spaces:], spaces
}

func extractJSOutline(src string) []OutlineSymbol {
	lines := strings.Split(src, "\n")
	var out []OutlineSymbol
	inBlockComment := false

	for i, line := range lines {
		if len(out) >= maxOutlineSymbols {
			break
		}
		trimmed := strings.TrimSpace(line)
		trimmed, inBlockComment = stripLineBlockComments(trimmed, inBlockComment)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") {
			continue
		}
		isTopLevel := len(line) > 0 && line[0] != ' ' && line[0] != '\t'
		if sym, ok := matchJSLineSymbol(trimmed, i+1, isTopLevel); ok {
			out = append(out, sym)
		}
	}
	return out
}

func stripLineBlockComments(trimmed string, inBlock bool) (string, bool) {
	for {
		if inBlock {
			end := strings.Index(trimmed, "*/")
			if end < 0 {
				return "", true
			}
			trimmed = strings.TrimSpace(trimmed[end+2:])
			inBlock = false
			continue
		}
		if strings.HasPrefix(trimmed, "/*") {
			end := strings.Index(trimmed[2:], "*/")
			if end < 0 {
				return "", true
			}
			trimmed = strings.TrimSpace(trimmed[end+4:])
			continue
		}
		return trimmed, false
	}
}

func matchJSLineSymbol(trimmed string, lineNum int, isTopLevel bool) (OutlineSymbol, bool) {
	rest := stripLeadingKeywords(trimmed, []string{"export", "default", "declare", "abstract"})
	depth := 0
	if !isTopLevel {
		depth = 1
	}

	if sym, ok := matchJSNamedDecl(rest, lineNum, depth); ok {
		return sym, true
	}
	if !isTopLevel {
		return OutlineSymbol{}, false
	}
	return matchJSArrowDecl(rest, lineNum)
}

func matchJSNamedDecl(rest string, lineNum, depth int) (OutlineSymbol, bool) {
	switch {
	case hasKeywordPrefix(rest, "class"):
		if name, ok := parseIdentAfterKeyword(rest, "class"); ok {
			return OutlineSymbol{Name: name, Kind: SymbolClass, Line: lineNum, Depth: depth}, true
		}
	case hasKeywordPrefix(rest, "interface"):
		if name, ok := parseIdentAfterKeyword(rest, "interface"); ok {
			return OutlineSymbol{Name: name, Kind: SymbolInterface, Line: lineNum, Depth: depth}, true
		}
	case hasKeywordPrefix(rest, "type"):
		if name, after, ok := parseIdentAndRest(rest, "type"); ok && isJSTypeDeclTrailer(after) {
			return OutlineSymbol{Name: name, Kind: SymbolType, Line: lineNum, Depth: depth}, true
		}
	case hasKeywordPrefix(rest, "enum"):
		if name, ok := parseIdentAfterKeyword(rest, "enum"); ok {
			return OutlineSymbol{Name: name, Detail: "enum", Kind: SymbolType, Line: lineNum, Depth: depth}, true
		}
	case hasKeywordPrefix(rest, "const"):
		afterConst := strings.TrimSpace(rest[len("const"):])
		if hasKeywordPrefix(afterConst, "enum") {
			if name, ok := parseIdentAfterKeyword(afterConst, "enum"); ok {
				return OutlineSymbol{Name: name, Detail: "enum", Kind: SymbolType, Line: lineNum, Depth: depth}, true
			}
		}
	case hasKeywordPrefix(rest, "async"):
		afterAsync := strings.TrimSpace(rest[len("async"):])
		if name, ok := parseJSFunctionName(afterAsync); ok {
			return OutlineSymbol{Name: name, Detail: "async", Kind: SymbolFunc, Line: lineNum, Depth: depth}, true
		}
	case strings.HasPrefix(rest, "function"):
		if name, ok := parseJSFunctionName(rest); ok {
			return OutlineSymbol{Name: name, Kind: SymbolFunc, Line: lineNum, Depth: depth}, true
		}
	}
	return OutlineSymbol{}, false
}

func parseJSFunctionName(s string) (string, bool) {
	if !strings.HasPrefix(s, "function") || len(s) == len("function") {
		return "", false
	}
	next := s[len("function")]
	if next != ' ' && next != '\t' && next != '*' {
		return "", false
	}
	after := strings.TrimSpace(s[len("function"):])
	after = strings.TrimSpace(strings.TrimPrefix(after, "*"))
	name, _ := scanIdentifier(after)
	if name == "" {
		return "", false
	}
	return name, true
}

func isJSTypeDeclTrailer(after string) bool {
	trimmed := strings.TrimSpace(after)
	return strings.HasPrefix(trimmed, "=") || strings.HasPrefix(trimmed, "<")
}

func matchJSArrowDecl(rest string, lineNum int) (OutlineSymbol, bool) {
	var after string
	switch {
	case hasKeywordPrefix(rest, "const"):
		after = strings.TrimSpace(rest[len("const"):])
	case hasKeywordPrefix(rest, "let"):
		after = strings.TrimSpace(rest[len("let"):])
	default:
		return OutlineSymbol{}, false
	}

	name, tail := scanIdentifier(after)
	if name == "" {
		return OutlineSymbol{}, false
	}
	eqIdx := findJSAssignEq(tail)
	if eqIdx < 0 {
		return OutlineSymbol{}, false
	}
	rhs := strings.TrimSpace(tail[eqIdx+1:])
	isFunc, isAsync := classifyJSFuncRHS(rhs)
	if !isFunc {
		return OutlineSymbol{}, false
	}
	detail := ""
	if isAsync {
		detail = "async"
	}
	return OutlineSymbol{
		Name:   name,
		Detail: detail,
		Kind:   SymbolFunc,
		Line:   lineNum,
		Depth:  0,
	}, true
}

func findJSAssignEq(tail string) int {
	var quote byte
	for i := 0; i < len(tail); i++ {
		ch := tail[i]
		if quote != 0 {
			if ch == '\\' && i+1 < len(tail) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			quote = ch
			continue
		}
		if ch != '=' {
			continue
		}
		if i+1 < len(tail) && (tail[i+1] == '>' || tail[i+1] == '=') {
			for i+1 < len(tail) && (tail[i+1] == '=' || tail[i+1] == '>') {
				i++
			}
			continue
		}
		if i > 0 && (tail[i-1] == '!' || tail[i-1] == '<' || tail[i-1] == '>') {
			continue
		}
		return i
	}
	return -1
}

func classifyJSFuncRHS(rhs string) (isFunc, isAsync bool) {
	if isJSFuncExpr(rhs) {
		return true, false
	}
	if hasKeywordPrefix(rhs, "async") {
		after := strings.TrimSpace(rhs[len("async"):])
		if isJSFuncExpr(after) || strings.HasPrefix(after, "(") || strings.HasPrefix(after, "<") || isJSSingleParamArrow(after) {
			return true, true
		}
		return false, false
	}
	if strings.HasPrefix(rhs, "async(") && hasUnquotedArrow(rhs[len("async"):]) {
		return true, true
	}
	if strings.HasPrefix(rhs, "(") && hasUnquotedArrow(rhs) {
		return true, false
	}
	if isJSGenericArrow(rhs) || isJSSingleParamArrow(rhs) {
		return true, false
	}
	return false, false
}

func isJSFuncExpr(s string) bool {
	return hasKeywordPrefix(s, "function") || strings.HasPrefix(s, "function(") || strings.HasPrefix(s, "function*")
}

func isJSSingleParamArrow(s string) bool {
	ident, rest := scanIdentifier(s)
	return ident != "" && strings.HasPrefix(strings.TrimSpace(rest), "=>")
}

func isJSGenericArrow(rhs string) bool {
	if !strings.HasPrefix(rhs, "<") {
		return false
	}
	depth := 0
	for i := 0; i < len(rhs); i++ {
		switch rhs[i] {
		case '<':
			depth++
		case '>':
			if i > 0 && rhs[i-1] == '=' {
				continue
			}
			depth--
			if depth == 0 {
				rest := strings.TrimSpace(rhs[i+1:])
				return strings.HasPrefix(rest, "(") && hasUnquotedArrow(rest)
			}
		}
	}
	return false
}

func hasUnquotedArrow(s string) bool {
	var quote byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '"', '\'', '`':
			quote = ch
		case '/':
			if i+1 < len(s) && s[i+1] == '/' {
				return false
			}
		case '=':
			if i+1 < len(s) && s[i+1] == '>' {
				return true
			}
		}
	}
	return false
}

type pyScope struct {
	indent  int
	isClass bool
}

func extractPythonOutline(src string) []OutlineSymbol {
	lines := strings.Split(src, "\n")
	var out []OutlineSymbol
	var stack []pyScope
	tripleQuote := ""

	for i, line := range lines {
		if len(out) >= maxOutlineSymbols {
			break
		}
		trimmed := strings.TrimSpace(line)
		if tripleQuote != "" {
			if idx := findTripleQuoteClose(trimmed, tripleQuote); idx >= 0 {
				tripleQuote = detectOpenTripleQuote(trimmed[idx+3:])
			}
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		openedTriple := detectOpenTripleQuote(trimmed)

		indent := countIndentColumns(line)
		sym, isClass, ok := matchPythonDecl(trimmed, i+1)
		if !ok {
			if openedTriple != "" {
				tripleQuote = openedTriple
			}
			continue
		}
		for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
		sym.Depth = min(len(stack), maxOutlineDepth)
		if !isClass && len(stack) > 0 && stack[len(stack)-1].isClass {
			sym.Kind = SymbolMethod
		}
		out = append(out, sym)
		stack = append(stack, pyScope{indent: indent, isClass: isClass})
		if openedTriple != "" {
			tripleQuote = openedTriple
		}
	}
	return out
}

func detectOpenTripleQuote(trimmed string) string {
	for i := 0; i < len(trimmed); {
		ch := trimmed[i]
		if ch == '#' {
			return ""
		}
		if strings.HasPrefix(trimmed[i:], `"""`) || strings.HasPrefix(trimmed[i:], `'''`) {
			q := trimmed[i : i+3]
			closeIdx := findTripleQuoteClose(trimmed[i+3:], q)
			if closeIdx < 0 {
				return q
			}
			i += 3 + closeIdx + 3
			continue
		}
		if ch == '"' || ch == '\'' {
			i++
			for i < len(trimmed) {
				if trimmed[i] == '\\' && i+1 < len(trimmed) {
					i += 2
					continue
				}
				if trimmed[i] == ch {
					i++
					break
				}
				i++
			}
			continue
		}
		i++
	}
	return ""
}

func findTripleQuoteClose(s, q string) int {
	for i := 0; i < len(s); {
		if s[i] == '\\' && i+1 < len(s) {
			i += 2
			continue
		}
		if strings.HasPrefix(s[i:], q) {
			return i
		}
		i++
	}
	return -1
}

func matchPythonDecl(trimmed string, lineNum int) (OutlineSymbol, bool, bool) {
	switch {
	case hasKeywordPrefix(trimmed, "class"):
		if name, ok := parseIdentAfterKeyword(trimmed, "class"); ok {
			return OutlineSymbol{Name: name, Kind: SymbolClass, Line: lineNum}, true, true
		}
	case hasKeywordPrefix(trimmed, "def"):
		if name, ok := parseIdentAfterKeyword(trimmed, "def"); ok {
			return OutlineSymbol{Name: name, Kind: SymbolFunc, Line: lineNum}, false, true
		}
	case hasKeywordPrefix(trimmed, "async"):
		after := strings.TrimSpace(trimmed[len("async"):])
		if name, ok := parseIdentAfterKeyword(after, "def"); ok {
			return OutlineSymbol{Name: name, Detail: "async", Kind: SymbolFunc, Line: lineNum}, false, true
		}
	}
	return OutlineSymbol{}, false, false
}

func extractRustOutline(src string) []OutlineSymbol {
	lines := strings.Split(src, "\n")
	var out []OutlineSymbol
	inBlockComment := false

	for i, line := range lines {
		if len(out) >= maxOutlineSymbols {
			break
		}
		trimmed := strings.TrimSpace(line)
		trimmed, inBlockComment = stripLineBlockComments(trimmed, inBlockComment)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#[") || strings.HasPrefix(trimmed, "#![") {
			continue
		}
		depth := 0
		if len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
			depth = 1
		}
		if sym, ok := matchRustLineSymbol(trimmed, i+1, depth); ok {
			out = append(out, sym)
		}
	}
	return out
}

func matchRustLineSymbol(trimmed string, lineNum, depth int) (OutlineSymbol, bool) {
	rest, isAsync := stripRustPrefixes(trimmed)
	switch {
	case hasKeywordPrefix(rest, "struct"):
		if name, ok := parseIdentAfterKeyword(rest, "struct"); ok {
			return OutlineSymbol{Name: name, Kind: SymbolStruct, Line: lineNum, Depth: depth}, true
		}
	case hasKeywordPrefix(rest, "enum"):
		if name, ok := parseIdentAfterKeyword(rest, "enum"); ok {
			return OutlineSymbol{Name: name, Detail: "enum", Kind: SymbolType, Line: lineNum, Depth: depth}, true
		}
	case hasKeywordPrefix(rest, "trait"):
		if name, ok := parseIdentAfterKeyword(rest, "trait"); ok {
			return OutlineSymbol{Name: name, Kind: SymbolInterface, Line: lineNum, Depth: depth}, true
		}
	case hasKeywordPrefix(rest, "impl"):
		if target := parseRustImplTarget(rest); target != "" {
			return OutlineSymbol{Name: target, Detail: "impl", Kind: SymbolType, Line: lineNum, Depth: depth}, true
		}
	case hasKeywordPrefix(rest, "fn"):
		if name, ok := parseIdentAfterKeyword(rest, "fn"); ok {
			kind := SymbolFunc
			if depth > 0 {
				kind = SymbolMethod
			}
			detail := ""
			if isAsync {
				detail = "async"
			}
			return OutlineSymbol{Name: name, Detail: detail, Kind: kind, Line: lineNum, Depth: depth}, true
		}
	}
	return OutlineSymbol{}, false
}

func stripRustPrefixes(s string) (rest string, isAsync bool) {
	cur := strings.TrimSpace(s)
	for {
		switch {
		case strings.HasPrefix(cur, "pub("):
			end := strings.IndexByte(cur, ')')
			if end < 0 {
				return cur, isAsync
			}
			cur = strings.TrimSpace(cur[end+1:])
		case hasKeywordPrefix(cur, "pub"):
			cur = strings.TrimSpace(cur[len("pub"):])
		case hasKeywordPrefix(cur, "async"):
			isAsync = true
			cur = strings.TrimSpace(cur[len("async"):])
		case hasKeywordPrefix(cur, "unsafe"):
			cur = strings.TrimSpace(cur[len("unsafe"):])
		case hasKeywordPrefix(cur, "const"):
			cur = strings.TrimSpace(cur[len("const"):])
		case hasKeywordPrefix(cur, "default"):
			cur = strings.TrimSpace(cur[len("default"):])
		default:
			return cur, isAsync
		}
	}
}

func parseRustImplTarget(rest string) string {
	body := strings.TrimSpace(rest[len("impl"):])
	if strings.HasPrefix(body, "<") {
		body = stripLeadingAngleBracketGroup(body)
	}
	if idx := strings.IndexAny(body, "{;"); idx >= 0 {
		body = body[:idx]
	}
	if idx := strings.Index(body, " where "); idx >= 0 {
		body = body[:idx]
	}
	return strings.TrimSpace(body)
}

func stripLeadingAngleBracketGroup(s string) string {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '<':
			depth++
		case '>':
			depth--
			if depth == 0 {
				return strings.TrimSpace(s[i+1:])
			}
		}
	}
	return strings.TrimSpace(s)
}

func extractTOMLOutline(src string) []OutlineSymbol {
	lines := strings.Split(src, "\n")
	var out []OutlineSymbol

	for i, line := range lines {
		if len(out) >= maxOutlineSymbols {
			break
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed[0] == '#' || trimmed[0] == ';' || trimmed[0] != '[' {
			continue
		}
		name, detail, ok := parseTOMLSectionHeader(trimmed)
		if !ok {
			continue
		}
		depth := min(strings.Count(name, "."), maxOutlineDepth)
		out = append(out, OutlineSymbol{
			Name:   name,
			Detail: detail,
			Kind:   SymbolSection,
			Line:   i + 1,
			Depth:  depth,
		})
	}
	return out
}

func parseTOMLSectionHeader(trimmed string) (name, detail string, ok bool) {
	if strings.HasPrefix(trimmed, "[[") {
		end := strings.Index(trimmed[2:], "]]")
		if end < 0 {
			return "", "", false
		}
		name = strings.TrimSpace(trimmed[2 : 2+end])
		return name, "array", name != ""
	}
	end := strings.IndexByte(trimmed[1:], ']')
	if end < 0 {
		return "", "", false
	}
	name = strings.TrimSpace(trimmed[1 : 1+end])
	return name, "", name != ""
}

func extractYAMLOutline(src string) []OutlineSymbol {
	lines := strings.Split(src, "\n")
	var out []OutlineSymbol

	for i, line := range lines {
		if len(out) >= maxOutlineSymbols {
			break
		}
		if len(line) == 0 || line[0] == ' ' || line[0] == '\t' || line[0] == '#' || line[0] == '-' {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed == "---" || trimmed == "..." {
			continue
		}
		key, ok := parseYAMLTopLevelKey(line)
		if !ok {
			continue
		}
		out = append(out, OutlineSymbol{
			Name:  key,
			Kind:  SymbolSection,
			Line:  i + 1,
			Depth: 0,
		})
	}
	return out
}

func parseYAMLTopLevelKey(line string) (string, bool) {
	if line[0] == '"' || line[0] == '\'' {
		quote := line[0]
		end := strings.IndexByte(line[1:], quote)
		if end < 0 {
			return "", false
		}
		rest := line[end+2:]
		if !strings.HasPrefix(rest, ":") {
			return "", false
		}
		key := strings.TrimSpace(line[1 : end+1])
		return key, key != ""
	}
	colonIdx := strings.IndexByte(line, ':')
	if colonIdx <= 0 {
		return "", false
	}
	if colonIdx+1 < len(line) && line[colonIdx+1] != ' ' && line[colonIdx+1] != '\t' {
		return "", false
	}
	key := strings.TrimSpace(line[:colonIdx])
	return key, key != ""
}

func extractJSONOutline(src string) []OutlineSymbol {
	dec := json.NewDecoder(strings.NewReader(src))
	first, err := dec.Token()
	if err != nil {
		return nil
	}
	delim, ok := first.(json.Delim)
	if !ok || delim != '{' {
		return nil
	}

	newlineOffsets := indexNewlineOffsets(src)
	var out []OutlineSymbol

	for dec.More() && len(out) < maxOutlineSymbols {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		key, ok := tok.(string)
		if !ok {
			break
		}
		pos := max(int(dec.InputOffset())-1, 0)
		line := sort.SearchInts(newlineOffsets, pos) + 1
		if key != "" {
			out = append(out, OutlineSymbol{
				Name:  key,
				Kind:  SymbolSection,
				Line:  line,
				Depth: 0,
			})
		}
		if err := skipJSONValue(dec); err != nil {
			break
		}
	}
	return out
}

func indexNewlineOffsets(s string) []int {
	var offsets []int
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			offsets = append(offsets, i)
		}
	}
	return offsets
}

func skipJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok || (delim != '{' && delim != '[') {
		return nil
	}
	depth := 1
	for depth > 0 {
		next, err := dec.Token()
		if err != nil {
			return err
		}
		if d, ok := next.(json.Delim); ok {
			switch d {
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
		}
	}
	return nil
}

func stripLeadingKeywords(s string, keywords []string) string {
	cur := strings.TrimSpace(s)
	for {
		matched := false
		for _, kw := range keywords {
			if hasKeywordPrefix(cur, kw) {
				cur = strings.TrimSpace(cur[len(kw):])
				matched = true
				break
			}
		}
		if !matched {
			return cur
		}
	}
}

func hasKeywordPrefix(s, kw string) bool {
	if !strings.HasPrefix(s, kw) {
		return false
	}
	if len(s) == len(kw) {
		return false
	}
	next := s[len(kw)]
	return next == ' ' || next == '\t' || next == '<'
}

func parseIdentAfterKeyword(s, kw string) (string, bool) {
	name, _, ok := parseIdentAndRest(s, kw)
	return name, ok
}

func parseIdentAndRest(s, kw string) (name, rest string, ok bool) {
	if !hasKeywordPrefix(s, kw) {
		return "", "", false
	}
	after := strings.TrimSpace(s[len(kw):])
	name, rest = scanIdentifier(after)
	if name == "" {
		return "", "", false
	}
	return name, rest, true
}

func scanIdentifier(s string) (ident, rest string) {
	if len(s) == 0 || !isIdentStart(s[0]) {
		return "", s
	}
	i := 1
	for i < len(s) && isIdentPart(s[i]) {
		i++
	}
	return s[:i], s[i:]
}

func isIdentStart(b byte) bool {
	return isASCIIAlpha(b) || b == '_' || b == '$'
}

func isIdentPart(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func countIndentColumns(line string) int {
	cols := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			cols++
		case '\t':
			cols += 4
		default:
			return cols
		}
	}
	return cols
}
