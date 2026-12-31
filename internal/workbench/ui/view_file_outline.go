package ui

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/worktree"
)

const outlineFilterRevealThreshold = 8

// ensureTabOutline returns the cached outline symbols for tab, re-extracting only
// when the document edit revision or language changes.
func ensureTabOutline(tab *openFileTab) []worktree.OutlineSymbol {
	if tab == nil || !tab.isEditableKind() || tab.loading {
		return nil
	}
	rev := tab.code.doc.TrackEdits()
	lang := tab.language
	if lang == "" {
		lang = tab.name
	}
	if tab.outlineCached && tab.outlineRev == rev && tab.outlineLang == lang {
		return tab.outlineSymbols
	}
	tab.outlineSymbols = worktree.ExtractDocumentOutline(lang, tab.code.text())
	tab.outlineRev = rev
	tab.outlineLang = lang
	tab.outlineCached = true
	return tab.outlineSymbols
}

func (v *FileViewerState) renderOutlineDrawer(pal emui.EmberPalette, sp StudioPalette, tab *openFileTab) {
	symbols := ensureTabOutline(tab)
	visible := filterOutlineSymbols(symbols, v.outlineFilter)

	ui.Column().FillWidth().Background(sp.BgSidebar).Children(func() {
		v.renderOutlineHeader(sp, len(symbols))
		ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)

		if len(symbols) == 0 {
			ui.Row().FillWidth().PadX(10).PadY(8).Center().Children(func() {
				ui.Text("当前文件无可用代码大纲").FontSize(11).Color(pal.TextMuted)
			})
			return
		}
		if len(visible) == 0 {
			ui.Row().FillWidth().PadX(10).PadY(8).Center().Children(func() {
				ui.Text("无匹配符号").FontSize(11).Color(pal.TextMuted)
			})
			return
		}

		ui.Scroll().FillWidth().MaxHeight(164).Children(func() {
			ui.Column().FillWidth().PadX(6).PadY(4).Gap(1).Children(func() {
				for _, sym := range visible {
					v.renderOutlineSymbolRow(sp, tab, sym)
				}
			})
		})
	})
	ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
}

func (v *FileViewerState) renderOutlineHeader(sp StudioPalette, totalCount int) {
	ui.Row().FillWidth().Height(26).PadX(10).Items(ui.Center).Justify(ui.Between).Gap(6).
		Background(sp.BgElevated).
		Children(func() {
			ui.Text(fmt.Sprintf("大纲 · %d 个符号", totalCount)).
				Shrink(0).FontSize(10.5).Weight(gfx.WeightMedium).Color(sp.Ink2)

			ui.Row().Grow(1).Items(ui.Center).Justify(ui.End).Gap(4).Children(func() {
				if totalCount > outlineFilterRevealThreshold || v.outlineFilter != "" {
					ui.TextField(&v.outlineFilter, "筛选代码大纲", "筛选符号…").
						Grow(1).MaxWidth(160).FontSize(10.5)
					if v.outlineFilter != "" {
						clearBtn := ui.Row().Size(18, 18).Shrink(0).Center().Radius(5).
							Hit(ui.ID(), "清除大纲筛选").
							Tooltip("清除大纲筛选").
							Hover(ui.Look{}.Background(sp.BgHover))
						clearBtn.Children(func() {
							ui.Icon(emui.IconClose).Size(9.5, 9.5).Color(sp.Ink3)
						})
						if clearBtn.Clicked() {
							v.outlineFilter = ""
						}
					}
				}
				closeBtn := ui.Row().Size(18, 18).Shrink(0).Center().Radius(5).
					Hit(ui.ID(), "关闭代码大纲").
					Tooltip("关闭代码大纲").
					Hover(ui.Look{}.Background(sp.BgHover))
				closeBtn.Children(func() {
					ui.Icon(emui.IconClose).Size(10, 10).Color(sp.Ink3)
				})
				if closeBtn.Clicked() {
					v.outlineOpen = false
				}
			})
		})
}

func (v *FileViewerState) renderOutlineSymbolRow(sp StudioPalette, tab *openFileTab, sym worktree.OutlineSymbol) {
	badge, fg, bg := outlineKindBadge(sp, sym.Kind)
	indent := float32(6 + max(sym.Depth, 0)*12)

	row := ui.Row().FillWidth().Height(23).PadLeft(indent).PadRight(6).Radius(5).
		Items(ui.Center).Justify(ui.Between).Gap(6).
		Hit(ui.ID(), fmt.Sprintf("大纲符号 %s:%d", sym.Name, sym.Line)).
		Hover(ui.Look{}.Background(sp.BgHover))
	row.Children(func() {
		ui.Row().Grow(1).Items(ui.Center).Gap(6).Clip().Children(func() {
			ui.Row().MinWidth(20).Height(16).PadX(4).Shrink(0).Center().Radius(4).Background(bg).Children(func() {
				ui.Text(badge).FontSize(9.5).MonoFace(emui.CodeMonoFace()).Weight(gfx.WeightSemibold).Color(fg)
			})
			ui.Text(sym.Name).FontSize(11.5).Color(sp.Ink1).Ellipsis()
			if sym.Detail != "" {
				ui.Text(sym.Detail).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink3).Ellipsis()
			}
		})
		ui.Text(fmt.Sprintf(":%d", sym.Line)).
			Shrink(0).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink3)
	})
	if row.Clicked() {
		if tab.kind == worktree.FileKindMarkdown {
			tab.markdownPreview = false
		}
		tab.code.RevealLine(sym.Line)
	}
}

func filterOutlineSymbols(symbols []worktree.OutlineSymbol, query string) []worktree.OutlineSymbol {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return symbols
	}
	var out []worktree.OutlineSymbol
	for _, sym := range symbols {
		if strings.Contains(strings.ToLower(sym.Name), q) ||
			(sym.Detail != "" && strings.Contains(strings.ToLower(sym.Detail), q)) {
			out = append(out, sym)
		}
	}
	return out
}

func outlineKindBadge(sp StudioPalette, kind worktree.OutlineSymbolKind) (label string, fg, bg gfx.Color) {
	switch kind {
	case worktree.SymbolFunc:
		return "fn", sp.AccSky, sp.TintSky
	case worktree.SymbolMethod:
		return "M", sp.AccViolet, studioWithAlpha(sp.AccViolet, 0.12)
	case worktree.SymbolStruct:
		return "S", sp.AccAmber, sp.TintAmber
	case worktree.SymbolInterface:
		return "I", sp.AccEmerald, sp.TintEmerald
	case worktree.SymbolType:
		return "T", sp.AccOrange, sp.TintOrange
	case worktree.SymbolConst:
		return "C", sp.AccRose, sp.TintRose
	case worktree.SymbolVar:
		return "V", sp.Ink2, sp.BgPill
	case worktree.SymbolClass:
		return "cls", sp.AccAmber, sp.TintAmber
	case worktree.SymbolHeading:
		return "H", sp.AccSky, sp.TintSky
	case worktree.SymbolSection:
		return "§", sp.AccEmerald, sp.TintEmerald
	default:
		return "·", sp.Ink3, sp.BgPill
	}
}
