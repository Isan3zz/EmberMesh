package ui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	emui "embermesh/internal/ui"
)

const (
	maxReviewSnippetLines = 4
	maxReviewSnippetRunes = 240
)

// ReviewCommentTarget identifies a workspace file and optional 1-based line range
// for an inline code/diff review comment.
type ReviewCommentTarget struct {
	RelPath   string
	StartLine int // 1-based; 0 = whole file
	EndLine   int // 1-based inclusive
	Snippet   string
}

// ReviewCommentDraft owns the UI-thread inline review comment composer state shared
// by both DiffPanelState and FileViewerState.
type ReviewCommentDraft struct {
	Open           bool
	Target         ReviewCommentTarget
	Text           string
	IncludeSnippet bool
	pendingFocus   bool
	inputID        gfx.ID
}

// FormatReviewCommentAnchor formats a target as @rel, @rel:L12, or @rel:L12-L20.
func FormatReviewCommentAnchor(t ReviewCommentTarget) string {
	cleanRel := normalizeDiffRelPath(t.RelPath)
	if cleanRel == "" {
		return ""
	}
	if t.StartLine <= 0 {
		return "@" + cleanRel
	}
	if t.EndLine <= t.StartLine {
		return fmt.Sprintf("@%s:L%d", cleanRel, t.StartLine)
	}
	return fmt.Sprintf("@%s:L%d-L%d", cleanRel, t.StartLine, t.EndLine)
}

// FormatReviewComment formats an inline review comment as a concise markdown block
// suitable for filling into or sending directly via the chat composer.
func FormatReviewComment(t ReviewCommentTarget, comment string, includeSnippet bool) string {
	body := strings.TrimSpace(comment)
	if body == "" {
		return ""
	}
	anchor := FormatReviewCommentAnchor(t)
	var b strings.Builder
	if anchor != "" {
		fmt.Fprintf(&b, "请查看 `%s` 并按以下意见修改：\n", anchor)
	}
	if includeSnippet {
		if snippet := trimReviewSnippet(t.Snippet); snippet != "" {
			fence := "```"
			if strings.Contains(snippet, "```") {
				fence = "~~~~"
			}
			b.WriteString(fence)
			b.WriteByte('\n')
			b.WriteString(snippet)
			b.WriteByte('\n')
			b.WriteString(fence)
			b.WriteByte('\n')
		}
	}
	b.WriteString(body)
	return b.String()
}

// OpenTarget activates the review comment composer for target and resets its draft text.
func (d *ReviewCommentDraft) OpenTarget(target ReviewCommentTarget) {
	d.Open = true
	d.Target = target
	d.Text = ""
	d.IncludeSnippet = strings.TrimSpace(target.Snippet) != ""
	d.pendingFocus = true
}

// Close hides the review comment composer and clears its draft text.
func (d *ReviewCommentDraft) Close() {
	d.Open = false
	d.Text = ""
	d.pendingFocus = false
}

// Render paints the elevated inline review comment composer card when Open is true.
func (d *ReviewCommentDraft) Render(pal emui.EmberPalette, sp StudioPalette, onSubmit func(formatted string, sendNow bool)) {
	if !d.Open {
		return
	}

	anchor := FormatReviewCommentAnchor(d.Target)
	hasSnippet := strings.TrimSpace(d.Target.Snippet) != ""

	ui.Column().FillWidth().PadX(8).PadY(6).Background(sp.BgSidebar).Children(func() {
		ui.Column().FillWidth().Pad(8).Gap(6).Radius(8).
			Background(sp.BgElevated).Border(1, sp.LineDefault).
			Children(func() {
				d.renderHeader(sp, anchor, hasSnippet)
				d.inputID = ui.ID()
				field := ui.TextField(&d.Text, "行级批注输入", "输入修改意见或提问…", ui.WithID(d.inputID)).FillWidth().FontSize(11.5)
				if d.pendingFocus && !d.inputID.IsZero() {
					if canvas := ui.Canvas(); canvas != nil {
						canvas.RequestFocusOnce(d.inputID)
						d.pendingFocus = false
					}
				}
				// Compute canSubmit AFTER ui.TextField has synced the latest editor text into d.Text.
				canSubmit := strings.TrimSpace(d.Text) != "" && onSubmit != nil
				if field.Submitted() && canSubmit {
					if formatted := FormatReviewComment(d.Target, d.Text, d.IncludeSnippet); formatted != "" {
						onSubmit(formatted, false)
						d.Close()
						canSubmit = false
					}
				}
				d.renderFooter(pal, sp, canSubmit, onSubmit)
			})
	})
	ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
}

func (d *ReviewCommentDraft) renderHeader(sp StudioPalette, anchor string, hasSnippet bool) {
	ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
		ui.Row().Grow(1).Items(ui.Center).Gap(5).Children(func() {
			ui.Icon(emui.IconMessageSquare).Size(12, 12).Color(sp.AccAmber)
			title := "批注"
			if anchor != "" {
				title = "批注 " + anchor
			}
			ui.Text(title).FontSize(11).Weight(gfx.WeightMedium).Color(sp.Ink1).Ellipsis()
		})

		ui.Row().Shrink(0).Items(ui.Center).Gap(4).Children(func() {
			if hasSnippet {
				d.renderSnippetToggle(sp)
			}
			closeBtn := ui.Row().Size(20, 20).Center().Radius(5).
				Hit(ui.ID(), "关闭行级批注").
				Tooltip("关闭批注").
				Hover(ui.Look{}.Background(sp.BgHover))
			closeBtn.Children(func() {
				ui.Icon(emui.IconClose).Size(10, 10).Color(sp.Ink3)
			})
			if closeBtn.Clicked() {
				d.Close()
			}
		})
	})
}

func (d *ReviewCommentDraft) renderSnippetToggle(sp StudioPalette) {
	fg := sp.Ink3
	bg := sp.BgPill
	if d.IncludeSnippet {
		fg = sp.AccSky
		bg = sp.TintSky
	}
	pill := ui.Row().Height(20).PadX(6).Center().Radius(5).Background(bg).
		Hit(ui.ID(), "切换批注附带代码").
		Tooltip("是否在批注中附带选中代码片段").
		Hover(ui.Look{}.Background(sp.BgHover))
	pill.Children(func() {
		ui.Text("附带代码").FontSize(10).Weight(gfx.WeightMedium).Color(fg)
	})
	if pill.Clicked() {
		d.IncludeSnippet = !d.IncludeSnippet
	}
}

func (d *ReviewCommentDraft) renderFooter(
	pal emui.EmberPalette,
	sp StudioPalette,
	canSubmit bool,
	onSubmit func(formatted string, sendNow bool),
) {
	ui.Row().FillWidth().Items(ui.Center).Justify(ui.End).Gap(6).Children(func() {
		if reviewComposerBtn(pal, sp, "取消", "取消", false, false).Clicked() {
			d.Close()
		}
		if reviewComposerBtn(pal, sp, "回填输入框", "回填批注到输入框", false, !canSubmit).Clicked() {
			if formatted := FormatReviewComment(d.Target, d.Text, d.IncludeSnippet); formatted != "" && onSubmit != nil {
				onSubmit(formatted, false)
				d.Close()
			}
		}
		if reviewComposerBtn(pal, sp, "直接发送", "直接发送批注", true, !canSubmit).Clicked() {
			if formatted := FormatReviewComment(d.Target, d.Text, d.IncludeSnippet); formatted != "" && onSubmit != nil {
				onSubmit(formatted, true)
				d.Close()
			}
		}
	})
}

func reviewComposerBtn(pal emui.EmberPalette, sp StudioPalette, textLabel, hitLabel string, primary, disabled bool) ui.Box {
	bg := sp.BgPill
	border := sp.LineDefault
	fg := sp.Ink2
	hoverBg := sp.BgHover
	if primary {
		bg = sp.BtnPrimaryBg
		border = sp.BtnPrimaryBg
		fg = sp.BtnPrimaryFg
		hoverBg = pal.PrimaryBtnHoverBg
	}

	btn := ui.Row().Height(24).PadX(9).Shrink(0).Center().Radius(6).
		Background(bg).Border(1, border)
	if disabled {
		btn.Opacity(0.42).HitWith(ui.ID(), hitLabel, gfx.HitOptions{Disabled: true})
	} else {
		btn.Hit(ui.ID(), hitLabel).Hover(ui.Look{}.Background(hoverBg))
	}
	btn.Children(func() {
		ui.Text(textLabel).FontSize(10.5).Weight(gfx.WeightMedium).Color(fg)
	})
	return btn
}

// extractCodeSnippet extracts up to maxReviewSnippetLines (4) lines covering the
// 1-based inclusive range [startLine, endLine] from content, trimmed and capped.
func extractCodeSnippet(content string, startLine, endLine int) string {
	if content == "" || startLine <= 0 {
		return ""
	}
	if endLine < startLine {
		endLine = startLine
	}
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	startIdx := startLine - 1
	if startIdx >= len(lines) {
		return ""
	}
	endIdx := min(len(lines)-1, endLine-1)
	if endIdx-startIdx >= maxReviewSnippetLines {
		endIdx = startIdx + maxReviewSnippetLines - 1
	}
	return trimReviewSnippet(strings.Join(lines[startIdx:endIdx+1], "\n"))
}

func trimReviewSnippet(raw string) string {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return ""
	}
	if len(lines) > maxReviewSnippetLines {
		lines = lines[:maxReviewSnippetLines]
	}
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t")
	}
	joined := strings.Join(lines, "\n")
	if utf8.RuneCountInString(joined) <= maxReviewSnippetRunes {
		return joined
	}
	runes := []rune(joined)
	return string(runes[:maxReviewSnippetRunes-1]) + "…"
}
