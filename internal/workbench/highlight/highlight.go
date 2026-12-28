package highlight

import (
	"strings"
	"sync"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui/markdown"

	emui "embermesh/internal/ui"
)

var lexerCache sync.Map // map[string]chroma.Lexer

func lookupLexer(hint string) chroma.Lexer {
	key := strings.ToLower(strings.TrimSpace(hint))
	if key == "" {
		return nil
	}
	if v, ok := lexerCache.Load(key); ok {
		l, _ := v.(chroma.Lexer)
		return l
	}
	var l chroma.Lexer
	if strings.Contains(key, ".") {
		l = lexers.Match(key)
	}
	if l == nil {
		l = lexers.Get(key)
	}
	if l != nil {
		l = chroma.Coalesce(l)
	}
	lexerCache.Store(key, l)
	return l
}

// MarkdownHighlighter returns a zero-CGO chroma/v2 highlighter callback directly compatible
// with Viva's ui/markdown.Style.Highlight.
func MarkdownHighlighter() func(language, line string, dst []markdown.CodeRun) []markdown.CodeRun {
	return func(language, line string, dst []markdown.CodeRun) []markdown.CodeRun {
		if line == "" {
			return dst
		}
		lexer := lookupLexer(language)
		if lexer == nil {
			return dst
		}
		it, err := lexer.Tokenise(nil, line)
		if err != nil {
			return dst
		}
		offset := 0
		for tok := it(); tok != chroma.EOF; tok = it() {
			n := len(tok.Value)
			if n == 0 {
				continue
			}
			end := offset + n
			if end > len(line) {
				end = len(line)
			}
			if cls := mapMarkdownCodeClass(tok.Type); cls != 0 && end > offset {
				dst = append(dst, markdown.CodeRun{
					Start: offset,
					End:   end,
					Class: cls,
				})
			}
			offset = end
			if offset >= len(line) {
				break
			}
		}
		return dst
	}
}

// CodeDiffHighlighter returns a chroma/v2 highlighter callback matching Viva's
// components.CodeDiffSnapshot.Highlight signature (`func(language, line string, dst []components.CodeEditorRun)`).
func CodeDiffHighlighter(pal emui.EmberPalette) func(language, line string, dst []components.CodeEditorRun) []components.CodeEditorRun {
	return func(language, line string, dst []components.CodeEditorRun) []components.CodeEditorRun {
		if line == "" {
			return dst
		}
		lexer := lookupLexer(language)
		if lexer == nil {
			return dst
		}
		it, err := lexer.Tokenise(nil, line)
		if err != nil {
			return dst
		}
		offset := 0
		for tok := it(); tok != chroma.EOF; tok = it() {
			n := len(tok.Value)
			if n == 0 {
				continue
			}
			end := offset + n
			if end > len(line) {
				end = len(line)
			}
			if col, italic, ok := mapEditorTokenStyle(pal, tok.Type); ok && end > offset {
				dst = append(dst, components.CodeEditorRun{
					Start:  offset,
					End:    end,
					Color:  col,
					Italic: italic,
				})
			}
			offset = end
			if offset >= len(line) {
				break
			}
		}
		return dst
	}
}

// CodeEditorHighlighter returns a chroma/v2 highlighter callback compatible with
// Viva's components.CodeDiff / CodeEditor line highlighters, adapting to dark & light palettes.
func CodeEditorHighlighter(pal emui.EmberPalette, fileOrLang string) func(line string, dst []components.CodeEditorRun) []components.CodeEditorRun {
	lexer := lookupLexer(fileOrLang)
	return func(line string, dst []components.CodeEditorRun) []components.CodeEditorRun {
		if line == "" || lexer == nil {
			return dst
		}
		it, err := lexer.Tokenise(nil, line)
		if err != nil {
			return dst
		}
		offset := 0
		for tok := it(); tok != chroma.EOF; tok = it() {
			n := len(tok.Value)
			if n == 0 {
				continue
			}
			end := offset + n
			if end > len(line) {
				end = len(line)
			}
			if col, italic, ok := mapEditorTokenStyle(pal, tok.Type); ok && end > offset {
				dst = append(dst, components.CodeEditorRun{
					Start:  offset,
					End:    end,
					Color:  col,
					Italic: italic,
				})
			}
			offset = end
			if offset >= len(line) {
				break
			}
		}
		return dst
	}
}

func mapMarkdownCodeClass(t chroma.TokenType) markdown.CodeClass {
	switch {
	case t.InCategory(chroma.Comment):
		return components.CodeComment
	case t.InCategory(chroma.LiteralString):
		return components.CodeString
	case t.InCategory(chroma.LiteralNumber):
		return components.CodeNumber
	case t.InCategory(chroma.Keyword):
		return components.CodeKeyword
	case t == chroma.NameFunction || t == chroma.NameFunctionMagic || t == chroma.NameBuiltin:
		return components.CodeFunction
	case t == chroma.NameAttribute || t == chroma.NameTag || t == chroma.NameProperty:
		return components.CodeKey
	case t == chroma.NameVariable || t == chroma.NameVariableGlobal || t == chroma.NameVariableInstance:
		return components.CodeVariable
	case t == chroma.GenericInserted:
		return components.CodeAdded
	case t == chroma.GenericDeleted:
		return components.CodeRemoved
	default:
		return 0
	}
}

func mapEditorTokenStyle(pal emui.EmberPalette, t chroma.TokenType) (gfx.Color, bool, bool) {
	switch {
	case t.InCategory(chroma.Comment):
		return pal.TextMuted, true, true
	case t.InCategory(chroma.LiteralString):
		return pal.EmeraldText, false, true
	case t.InCategory(chroma.LiteralNumber):
		return pal.AmberText, false, true
	case t.InCategory(chroma.Keyword):
		return pal.VioletDot, false, true
	case t == chroma.NameFunction || t == chroma.NameFunctionMagic || t == chroma.NameBuiltin:
		return pal.SkyDot, false, true
	case t == chroma.NameAttribute || t == chroma.NameTag || t == chroma.NameProperty:
		return pal.AmberText, false, true
	default:
		return gfx.Color{}, false, false
	}
}
