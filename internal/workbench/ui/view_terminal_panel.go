package ui

import (
	"context"
	"fmt"
	"sync"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/editabletabs"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/pty"
	"embermesh/internal/workbench/store"
	"embermesh/internal/workbench/termview"
)

type termTabEntry struct {
	id    string
	title string
	view  *termview.View
}

// TerminalPanelState manages multi-tab pure-Go GPU terminals per thread using Viva editabletabs.
type TerminalPanelState struct {
	mu               sync.Mutex
	tabsByThread     map[string][]*termTabEntry
	activeByThread   map[string]int
	strip            *editabletabs.EditableTabs
	injectSessionEnv bool
	gatewayBaseURL   func() string
	onDirty          func()
	errText          string
}

func NewTerminalPanelState(gatewayBaseURL func() string, onDirty func()) *TerminalPanelState {
	return &TerminalPanelState{
		tabsByThread:     make(map[string][]*termTabEntry),
		activeByThread:   make(map[string]int),
		strip:            editabletabs.New(),
		injectSessionEnv: true,
		gatewayBaseURL:   gatewayBaseURL,
		onDirty:          onDirty,
	}
}

// CloseThread closes all terminal tabs owned by threadID.
func (t *TerminalPanelState) CloseThread(threadID string) {
	t.mu.Lock()
	tabs := t.tabsByThread[threadID]
	delete(t.tabsByThread, threadID)
	delete(t.activeByThread, threadID)
	t.mu.Unlock()
	for _, tab := range tabs {
		if tab.view != nil {
			_ = tab.view.Close()
		}
	}
}

// CloseAll terminates every open PTY terminal across all threads.
func (t *TerminalPanelState) CloseAll() {
	t.mu.Lock()
	all := t.tabsByThread
	t.tabsByThread = make(map[string][]*termTabEntry)
	t.activeByThread = make(map[string]int)
	t.mu.Unlock()
	for _, list := range all {
		for _, tab := range list {
			if tab.view != nil {
				_ = tab.view.Close()
			}
		}
	}
}

func (t *TerminalPanelState) openTab(th *store.ThreadMeta) {
	key := "draft"
	workDir := ""
	sid := ""
	tok := ""
	if th != nil {
		key = th.ID
		workDir = th.WorkDir
		sid = th.SessionID
		tok = th.SessionToken
	}

	gwURL := ""
	if t.gatewayBaseURL != nil {
		gwURL = t.gatewayBaseURL()
	}

	t.mu.Lock()
	inject := t.injectSessionEnv
	idx := len(t.tabsByThread[key]) + 1
	t.mu.Unlock()

	view, err := termview.Start(context.Background(), pty.Options{
		WorkDir:          workDir,
		Cols:             100,
		Rows:             20,
		InjectSessionEnv: inject && sid != "",
		GatewayBaseURL:   gwURL,
		SessionID:        sid,
		GatewayToken:     tok,
	}, t.onDirty)
	if err != nil {
		t.mu.Lock()
		t.errText = err.Error()
		t.mu.Unlock()
		return
	}

	t.mu.Lock()
	t.errText = ""
	t.tabsByThread[key] = append(t.tabsByThread[key], &termTabEntry{
		id:    store.NewID("term"),
		title: fmt.Sprintf("终端 %d", idx),
		view:  view,
	})
	t.activeByThread[key] = len(t.tabsByThread[key]) - 1
	t.mu.Unlock()
}

// Render paints the bottom multi-tab GPU terminal panel.
func (t *TerminalPanelState) Render(pal emui.EmberPalette, th *store.ThreadMeta, onClosePanel func()) {
	key := "draft"
	if th != nil {
		key = th.ID
	}

	t.mu.Lock()
	tabs := t.tabsByThread[key]
	active := t.activeByThread[key]
	inject := t.injectSessionEnv
	errText := t.errText
	t.mu.Unlock()

	// Lazy-open the first terminal tab automatically when user opens the terminal panel.
	if len(tabs) == 0 && errText == "" {
		t.openTab(th)
		t.mu.Lock()
		tabs = t.tabsByThread[key]
		active = t.activeByThread[key]
		errText = t.errText
		t.mu.Unlock()
	}

	if active >= len(tabs) {
		active = len(tabs) - 1
	}
	if active < 0 {
		active = 0
	}

	sp := BuildStudioPalette(pal)

	ui.Column().Fill().Background(sp.BgTerminal).Children(func() {
		// Prototype 32px tab strip header (BgSidebar) + ~term session env pill + collapse chevron
		ui.Row().FillWidth().Height(32).PadX(10).Items(ui.Center).Justify(ui.Between).Gap(8).
			Background(sp.BgSidebar).
			Children(func() {
				tabSpecs := make([]editabletabs.Tab, 0, len(tabs))
				for _, tb := range tabs {
					tabSpecs = append(tabSpecs, editabletabs.Tab{Title: tb.title})
				}
				ui.Row().Grow(1).FillHeight().Items(ui.Center).Gap(6).Children(func() {
					ui.Icon(emui.IconTerminal).Size(12, 12).Color(sp.AccEmerald)
					t.strip.View("终端标签", &active, editabletabs.Spec{
						Tabs:    tabSpecs,
						Addable: true,
					}).FillWidth()
				})
				if closedIdx, ok := t.strip.Closed(); ok && closedIdx >= 0 && closedIdx < len(tabs) {
					closing := tabs[closedIdx]
					t.mu.Lock()
					list := t.tabsByThread[key]
					if closedIdx < len(list) {
						t.tabsByThread[key] = append(list[:closedIdx], list[closedIdx+1:]...)
					}
					t.activeByThread[key] = maxInt(0, active-1)
					t.mu.Unlock()
					if closing.view != nil {
						_ = closing.view.Close()
					}
				}
				if t.strip.Added() {
					t.openTab(th)
				}

				ui.Row().Shrink(0).Items(ui.Center).Gap(6).Children(func() {
					envDot := sp.Ink3
					envLbl := "~term 路由未注入"
					if inject {
						envDot = sp.AccAmber
						envLbl = "~term 路由已注入"
					}
					envBtn := ui.Row().Height(22).PadX(8).Radius(6).Items(ui.Center).Gap(5).
						Background(sp.BgPill).Border(1, sp.LineSubtle).
						Hit(ui.ID(), "切换终端路由注入").
						Tooltip("将该线程的 /_s/<sid>~term 算力路由注入终端环境变量，与对话归属隔离").
						Hover(ui.Look{}.Background(sp.BgActive))
					envBtn.Children(func() {
						emui.StatusDot(5.5, envDot)
						ui.Text(envLbl).FontSize(10.5).Mono().Color(sp.Ink2)
					})
					if envBtn.Clicked() {
						t.mu.Lock()
						t.injectSessionEnv = !t.injectSessionEnv
						t.mu.Unlock()
					}
					if studioGhostIconBtn(sp, emui.IconChevronDown, 13, "收起终端", false).Clicked() && onClosePanel != nil {
						onClosePanel()
					}
				})
			})

		t.mu.Lock()
		t.activeByThread[key] = active
		t.mu.Unlock()

		ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)

		if errText != "" {
			ui.Column().Grow(1).FillWidth().Center().Pad(12).Gap(6).Children(func() {
				ui.Text("终端启动失败: " + errText).FontSize(11.5).Color(pal.RoseText)
				if emui.SmallActionBtn(pal, "重试", true, false, false).Clicked() {
					t.mu.Lock()
					t.errText = ""
					t.mu.Unlock()
					t.openTab(th)
				}
			})
			return
		}

		if len(tabs) > 0 && active >= 0 && active < len(tabs) {
			activeTab := tabs[active]
			ui.Column().Grow(1).FillWidth().Children(func() {
				activeTab.view.View("GPU终端 "+activeTab.id, pal)
			})
		} else {
			ui.Column().Grow(1).FillWidth().Center().Children(func() {
				ui.Text("点击 + 新建内置终端标签").FontSize(11.5).Weight(gfx.WeightMedium).Color(pal.TextMuted)
			})
		}
	})
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
