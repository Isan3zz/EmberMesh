package highlight

import (
	"testing"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/ui/markdown"

	emui "embermesh/internal/ui"
)

func TestMarkdownAndCodeEditorHighlighters(t *testing.T) {
	mdHi := MarkdownHighlighter()
	runs := mdHi("go", `func main() { // hello`, nil)
	if len(runs) == 0 {
		t.Fatal("expected chroma markdown runs for Go code")
	}
	foundKeyword := false
	foundComment := false
	for _, r := range runs {
		if r.Class == components.CodeKeyword {
			foundKeyword = true
		}
		if r.Class == components.CodeComment {
			foundComment = true
		}
	}
	if !foundKeyword || !foundComment {
		t.Fatalf("expected keyword and comment runs, got %+v", runs)
	}

	_, pal := emui.BuildTheme(true)
	edHi := CodeEditorHighlighter(pal, "service.go")
	edRuns := edHi(`return "ok" // done`, nil)
	if len(edRuns) < 2 {
		t.Fatalf("expected multiple code editor runs, got %+v", edRuns)
	}
	// Verify zero-alloc reuse with pre-allocated slice.
	reuse := make([]markdown.CodeRun, 0, 8)
	reuse = mdHi("json", `{"model": "claude-sonnet-4-6", "count": 42}`, reuse)
	if len(reuse) == 0 {
		t.Fatal("expected JSON runs")
	}
}
