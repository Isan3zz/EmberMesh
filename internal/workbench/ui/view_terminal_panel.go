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
	id       string
	title    string
	injected bool
	view     *termview.View
}

// TerminalPanelState manages multi-tab pure-Go GPU terminals per thread using Viva editabletabs.
type TerminalPanelState struct {
	mu               sync.Mutex
	ctx              context.Context
	cancel           context.CancelFunc
	threadCtxs       map[string]context.Context
	threadCancels    map[string]context.CancelFunc
	tabsByThread     map[string][]*termTabEntry
	activeByThread   map[string]int
	opening          map[string]uint64
	openSeq          uint64
	closed           bool
	strip            *editabletabs.EditableTabs
	injectSessionEnv bool
	gatewayBaseURL   func() string
	onDirty          func()
	errByThread      map[string]string
}

func NewTerminalPanelState(gatewayBaseURL func() string, onDirty func()) *TerminalPanelState {
	ctx, cancel := context.WithCancel(context.Background())
	return &TerminalPanelState{
		ctx:              ctx,
		cancel:           cancel,
		threadCtxs:       make(map[string]context.Context),
		threadCancels:    make(map[string]context.CancelFunc),
		tabsByThread:     make(map[string][]*termTabEntry),
		activeByThread:   make(map[string]int),
		opening:          make(map[string]uint64),
		errByThread:      make(map[string]string),
		strip:            editabletabs.New(),
		injectSessionEnv: true,
		gatewayBaseURL:   gatewayBaseURL,
		onDirty:          onDirty,
	}
}

func (t *TerminalPanelState) ensureThreadContextLocked(key string) context.Context {
	if t.ctx == nil {
		t.ctx, t.cancel = context.WithCancel(context.Background())
	}
	if t.threadCtxs == nil {
		t.threadCtxs = make(map[string]context.Context)
		t.threadCancels = make(map[string]context.CancelFunc)
	}
	if tctx, ok := t.threadCtxs[key]; ok && tctx.Err() == nil {
		return tctx
	}
	tctx, tcancel := context.WithCancel(t.ctx)
	t.threadCtxs[key] = tctx
	t.threadCancels[key] = tcancel
	return tctx
}

// CloseThread closes all terminal tabs owned by threadID and cancels its per-thread context.
func (t *TerminalPanelState) CloseThread(threadID string) {
	t.mu.Lock()
	tabs := t.tabsByThread[threadID]
	delete(t.tabsByThread, threadID)
	delete(t.activeByThread, threadID)
	delete(t.opening, threadID)
	delete(t.errByThread, threadID)
	tcancel := t.threadCancels[threadID]
	delete(t.threadCancels, threadID)
	delete(t.threadCtxs, threadID)
	t.mu.Unlock()
	if tcancel != nil {
		tcancel()
	}
	for _, tab := range tabs {
		if tab.view != nil {
			_ = tab.view.Close()
		}
	}
}

// CloseAll terminates every open PTY terminal across all threads and cancels the panel lifecycle context.
func (t *TerminalPanelState) CloseAll() {
	t.mu.Lock()
	t.closed = true
	cancel := t.cancel
	t.cancel = nil
	threadCancels := t.threadCancels
	t.threadCancels = make(map[string]context.CancelFunc)
	t.threadCtxs = make(map[string]context.Context)
	all := t.tabsByThread
	t.tabsByThread = make(map[string][]*termTabEntry)
	t.activeByThread = make(map[string]int)
	t.opening = make(map[string]uint64)
	t.errByThread = make(map[string]string)
	t.mu.Unlock()
	for _, tc := range threadCancels {
		if tc != nil {
			tc()
		}
	}
	if cancel != nil {
		cancel()
	}
	for _, list := range all {
		for _, tab := range list {
			if tab.view != nil {
				_ = tab.view.Close()
			}
		}
	}
}

func (t *TerminalPanelState) closeTabAt(key string, closedIdx, curActive int) ([]*termTabEntry, int, *termTabEntry) {
	t.mu.Lock()
	list := t.tabsByThread[key]
	if closedIdx < 0 || closedIdx >= len(list) {
		cloned := append([]*termTabEntry(nil), list...)
		t.mu.Unlock()
		if curActive >= len(cloned) {
			curActive = maxInt(0, len(cloned)-1)
		}
		return cloned, curActive, nil
	}
	closing := list[closedIdx]
	next := make([]*termTabEntry, 0, len(list)-1)
	next = append(next, list[:closedIdx]...)
	next = append(next, list[closedIdx+1:]...)
	t.tabsByThread[key] = next

	nextActive := curActive
	if closedIdx < nextActive {
		nextActive--
	}
	if nextActive >= len(next) {
		nextActive = len(next) - 1
	}
	if nextActive < 0 {
		nextActive = 0
	}
	t.activeByThread[key] = nextActive
	cloned := append([]*termTabEntry(nil), next...)
	t.mu.Unlock()
	return cloned, nextActive, closing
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
	if t.closed || t.opening[key] != 0 {
		t.mu.Unlock()
		return
	}
	t.openSeq++
	openToken := t.openSeq
	t.opening[key] = openToken
	delete(t.errByThread, key)
	inject := t.injectSessionEnv
	onDirty := t.onDirty
	threadCtx := t.ensureThreadContextLocked(key)
	t.mu.Unlock()

	go func() {
		effectiveInject := inject && sid != ""
		view, err := termview.Start(threadCtx, pty.Options{
			WorkDir:          workDir,
			Cols:             100,
			Rows:             20,
			InjectSessionEnv: effectiveInject,
			GatewayBaseURL:   gwURL,
			SessionID:        sid,
			GatewayToken:     tok,
		}, onDirty)

		t.mu.Lock()
		if t.closed || t.opening[key] != openToken || threadCtx.Err() != nil {
			t.mu.Unlock()
			if view != nil {
				_ = view.Close()
			}
			return
		}
		delete(t.opening, key)
		if err != nil {
			t.errByThread[key] = err.Error()
			t.mu.Unlock()
			if onDirty != nil {
				onDirty()
			}
			return
		}
		prev := t.tabsByThread[key]
		idx := len(prev) + 1
		delete(t.errByThread, key)
		next := make([]*termTabEntry, len(prev)+1)
		copy(next, prev)
		next[len(prev)] = &termTabEntry{
			id:       store.NewID("term"),
			title:    fmt.Sprintf("终端 %d", idx),
			injected: effectiveInject,
			view:     view,
		}
		t.tabsByThread[key] = next
		t.activeByThread[key] = len(next) - 1
		t.mu.Unlock()
		if onDirty != nil {
			onDirty()
		}
	}()
}

// Render paints the bottom multi-tab GPU terminal panel.
func (t *TerminalPanelState) Render(pal emui.EmberPalette, th *store.ThreadMeta, onClosePanel func()) {
	key := "draft"
	if th != nil {
		key = th.ID
	}

	t.mu.Lock()
	tabs := append([]*termTabEntry(nil), t.tabsByThread[key]...)
	active := t.activeByThread[key]
	inject := t.injectSessionEnv
	errText := t.errByThread[key]
	opening := t.opening[key] != 0
	t.mu.Unlock()

	// Lazy-open the first terminal tab asynchronously so PTY startup never blocks the UI frame.
	if len(tabs) == 0 && errText == "" && !opening {
		t.openTab(th)
		opening = true
	}

	if active >= len(tabs) {
		active = len(tabs) - 1
	}
	if active < 0 {
		active = 0
	}
	prevActive := active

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
					var closing *termTabEntry
					tabs, active, closing = t.closeTabAt(key, closedIdx, active)
					prevActive = active
					if closing != nil && closing.view != nil {
						_ = closing.view.Close()
					}
				}
				if t.strip.Added() {
					t.openTab(th)
				}

				ui.Row().Shrink(0).Items(ui.Center).Gap(6).Children(func() {
					var activeTab *termTabEntry
					if len(tabs) > 0 && active >= 0 && active < len(tabs) {
						activeTab = tabs[active]
					}
					envLbl, envTip, dotActive := terminalEnvPillState(activeTab, inject)
					envDot := sp.Ink3
					if dotActive {
						envDot = sp.AccAmber
					}
					envBtn := ui.Row().Height(22).PadX(8).Radius(6).Items(ui.Center).Gap(5).
						Hit(ui.ID(), "切换终端路由注入").
						Tooltip(envTip).
						Hover(ui.Look{}.Background(sp.BgHover))
					envBtn.Children(func() {
						emui.StatusDot(5.5, envDot)
						ui.Text(envLbl).FontSize(11).Color(sp.Ink2)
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

		if active != prevActive {
			t.mu.Lock()
			t.activeByThread[key] = active
			t.mu.Unlock()
		}

		ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)

		if errText != "" {
			ui.Column().Grow(1).FillWidth().Center().Pad(12).Gap(6).Children(func() {
				ui.Text("终端启动失败: " + errText).FontSize(11.5).Color(pal.RoseText)
				if emui.SmallActionBtn(pal, "重试", true, false, false).Clicked() {
					t.mu.Lock()
					delete(t.errByThread, key)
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
		} else if opening {
			ui.Column().Grow(1).FillWidth().Center().Children(func() {
				ui.Text("正在启动终端…").FontSize(11.5).Weight(gfx.WeightMedium).Color(pal.TextMuted)
			})
		} else {
			ui.Column().Grow(1).FillWidth().Center().Children(func() {
				ui.Text("点击 + 新建内置终端标签").FontSize(11.5).Weight(gfx.WeightMedium).Color(pal.TextMuted)
			})
		}
	})
}

func terminalEnvPillState(activeTab *termTabEntry, inject bool) (label, tooltip string, dotActive bool) {
	if activeTab != nil && activeTab.injected != inject {
		if inject {
			return "新标签共享算力", "已打开终端保持创建时未共享环境；点击 + 新建标签将共享本会话所选算力节点", true
		}
		return "新标签不共享", "已打开终端保持创建时共享算力环境；点击 + 新建标签将不注入本会话算力路由", false
	}
	if inject {
		return "共享本会话算力", "当前终端共享本会话所选算力节点；切换开关仅对新建 + 标签生效", true
	}
	return "未共享算力", "当前终端未注入会话算力路由；切换开关仅对新建 + 标签生效", false
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
