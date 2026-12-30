package ui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"sync"
	"testing"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/quota"
	"embermesh/internal/ui/assets"
)

func makeTinyTrayPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 30, G: 30, B: 40, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestRenderTrayIconWithBadge(t *testing.T) {
	base := makeTinyTrayPNG(t)
	for _, st := range []TrayBadgeState{TrayStateHealthy, TrayStateRemoteQuota, TrayStateWarning, TrayStateCritical, TrayStateBorrowing} {
		out := RenderTrayIconWithBadge(base, st)
		if len(out) == 0 {
			t.Fatalf("empty output for state %d", st)
		}
		if _, err := png.Decode(bytes.NewReader(out)); err != nil {
			t.Fatalf("invalid png output for state %d: %v", st, err)
		}
	}
}

func TestAdaptTrayIconForLightSurface(t *testing.T) {
	// Empty or invalid inputs pass through untouched.
	if got := AdaptTrayIconForLightSurface(nil); len(got) != 0 {
		t.Fatalf("expected empty output for nil input, got %d bytes", len(got))
	}
	bad := []byte("not-a-png")
	if got := AdaptTrayIconForLightSurface(bad); !bytes.Equal(got, bad) {
		t.Fatalf("expected invalid PNG to pass through untouched")
	}

	// Synthetic icon: silver left half, orange right half, transparent border.
	img := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	for y := 2; y <= 13; y++ {
		for x := 2; x <= 6; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 210, G: 213, B: 220, A: 255})
		}
		for x := 9; x <= 13; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 250, G: 120, B: 30, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	adaptedBytes := AdaptTrayIconForLightSurface(buf.Bytes())
	adapted, err := png.Decode(bytes.NewReader(adaptedBytes))
	if err != nil {
		t.Fatalf("decode adapted png: %v", err)
	}

	topLeft := color.NRGBAModel.Convert(adapted.At(4, 2)).(color.NRGBA)
	botLeft := color.NRGBAModel.Convert(adapted.At(4, 13)).(color.NRGBA)
	if topLeft != (color.NRGBA{R: 82, G: 82, B: 91, A: 255}) {
		t.Fatalf("expected top silver pixel to become #52525B, got %+v", topLeft)
	}
	if botLeft != (color.NRGBA{R: 63, G: 63, B: 70, A: 255}) {
		t.Fatalf("expected bottom silver pixel to become #3F3F46, got %+v", botLeft)
	}
	orangePx := color.NRGBAModel.Convert(adapted.At(11, 8)).(color.NRGBA)
	if orangePx != (color.NRGBA{R: 250, G: 120, B: 30, A: 255}) {
		t.Fatalf("expected orange flame pixel untouched, got %+v", orangePx)
	}
	transparentPx := color.NRGBAModel.Convert(adapted.At(0, 0)).(color.NRGBA)
	if transparentPx.A != 0 {
		t.Fatalf("expected transparent pixel untouched, got %+v", transparentPx)
	}

	// Verify real embedded trayicon.png asset adapts cleanly without touching the orange flame.
	realAsset := assets.TrayIconPNG
	if len(realAsset) == 0 {
		t.Fatal("embedded assets.TrayIconPNG is empty")
	}
	realAdaptedBytes := AdaptTrayIconForLightSurface(realAsset)
	realAdapted, err := png.Decode(bytes.NewReader(realAdaptedBytes))
	if err != nil {
		t.Fatalf("decode adapted real trayicon: %v", err)
	}
	leftFlame := color.NRGBAModel.Convert(realAdapted.At(76, 138)).(color.NRGBA)
	if leftFlame.A != 255 || leftFlame.R > 85 || leftFlame.G > 85 || leftFlame.B > 95 {
		t.Fatalf("expected real trayicon left flame to be dark charcoal, got %+v", leftFlame)
	}
	rightFlame := color.NRGBAModel.Convert(realAdapted.At(102, 166)).(color.NRGBA)
	if rightFlame.A != 255 || rightFlame.R < 240 || rightFlame.B > 50 {
		t.Fatalf("expected real trayicon right flame to remain orange, got %+v", rightFlame)
	}
}

func TestRefreshTrayUISelectsLightOrDarkSurface(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()

	img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	for y := 4; y < 28; y++ {
		for x := 4; x < 14; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 210, G: 213, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	svc := emapp.NewAppService(cfg, dir, nil, nil, nil)
	defer func() { _ = svc.Shutdown() }()

	ctrl := NewController(svc, buf.Bytes(), false)
	lightSurface := false
	ctrl.isLightSurface = func() bool { return lightSurface }

	snap, err := svc.GetMeshSnapshot()
	if err != nil {
		t.Fatal(err)
	}

	_, _, lastIcon := ctrl.renderTrayUpdate(snap)
	darkImg, err := png.Decode(bytes.NewReader(lastIcon))
	if err != nil {
		t.Fatalf("decode dark-surface tray icon: %v", err)
	}
	darkPx := color.NRGBAModel.Convert(darkImg.At(8, 12)).(color.NRGBA)
	if darkPx.R < 180 {
		t.Fatalf("expected silver flame on dark taskbar, got %+v", darkPx)
	}

	lightSurface = true
	_, _, lastIcon = ctrl.renderTrayUpdate(snap)
	lightImg, err := png.Decode(bytes.NewReader(lastIcon))
	if err != nil {
		t.Fatalf("decode light-surface tray icon: %v", err)
	}
	lightPx := color.NRGBAModel.Convert(lightImg.At(8, 12)).(color.NRGBA)
	if lightPx.R > 90 || lightPx.G > 90 || lightPx.B > 100 {
		t.Fatalf("expected dark charcoal flame on light taskbar, got %+v", lightPx)
	}
}

func TestTrayIconCacheReusesRenderedBytesAndCapsEntries(t *testing.T) {
	base := makeTinyTrayPNG(t)
	light := AdaptTrayIconForLightSurface(base)
	var cache trayIconCache

	first := cache.GetOrRender(false, TrayStateHealthy, base)
	second := cache.GetOrRender(false, TrayStateHealthy, base)
	if len(first) == 0 || &first[0] != &second[0] {
		t.Fatal("expected tray icon cache hit to reuse cached slice without re-encoding")
	}

	for _, isLight := range []bool{false, true} {
		src := base
		if isLight {
			src = light
		}
		for _, st := range []TrayBadgeState{TrayStateHealthy, TrayStateRemoteQuota, TrayStateWarning, TrayStateCritical, TrayStateBorrowing} {
			got := cache.GetOrRender(isLight, st, src)
			if len(got) == 0 {
				t.Fatalf("empty cached icon for light=%v state=%d", isLight, st)
			}
		}
	}

	cache.mu.RLock()
	count := len(cache.entries)
	cache.mu.RUnlock()
	if count != 10 {
		t.Fatalf("expected exactly 10 cached tray icon variants, got %d", count)
	}
}

type stubTrayWindowControl struct {
	closedFn func()
}

func (w *stubTrayWindowControl) Close() {
	if w.closedFn != nil {
		w.closedFn()
	}
}
func (w *stubTrayWindowControl) Hide() {}
func (w *stubTrayWindowControl) Show() {}
func (w *stubTrayWindowControl) Frame() (gfx.Rect, bool) {
	return gfx.Rect{Width: 380, Height: 560}, true
}

type recordingStatusItemControl struct {
	mu      sync.Mutex
	tooltip string
	icons   int
	removed bool
}

func (s *recordingStatusItemControl) SetIcon(vapp.StatusIcon) error {
	s.mu.Lock()
	s.icons++
	s.mu.Unlock()
	return nil
}

func (s *recordingStatusItemControl) SetTooltip(tip string) {
	s.mu.Lock()
	s.tooltip = tip
	s.mu.Unlock()
}

func (s *recordingStatusItemControl) Remove() {
	s.mu.Lock()
	s.removed = true
	s.mu.Unlock()
}

type stubTrayHost struct {
	status *recordingStatusItemControl
}

func (h *stubTrayHost) OpenWindow(_ vapp.Config, _ *gfx.Canvas, closed func()) (vapp.WindowControl, error) {
	return &stubTrayWindowControl{closedFn: closed}, nil
}
func (h *stubTrayHost) AddStatusItem(vapp.StatusItemConfig) (vapp.StatusItemControl, error) {
	return h.status, nil
}
func (h *stubTrayHost) SetDockBadge(string) {}
func (h *stubTrayHost) SetProgress(float32) {}
func (h *stubTrayHost) Quit()               {}
func (h *stubTrayHost) Post(fn func()) {
	if fn != nil {
		fn()
	}
}

func TestTrayPresenterSplitTooltipBadgeStatesAndDirectControllerRefresh(t *testing.T) {
	// 1. Split routing tooltip uses provider.DisplayOrder & provider.DisplayName cleanly.
	splitSnap := &emapp.MeshSnapshot{
		MeshState: "Running",
		Self: quota.PeerNode{
			NodeID:   "self-node",
			Hostname: "local-pc",
			IsSelf:   true,
			Online:   true,
		},
		Peers: []quota.PeerNode{
			{NodeID: "node-codex-b", Hostname: "Codex-Box", Online: true},
			{NodeID: "node-claude-c", Hostname: "Claude-Box", Online: true},
		},
		ProviderRoutes: map[string]config.ProviderRoutePolicy{
			"codex":  {RoutingMode: config.RoutingModeManual, TargetNodeID: "node-codex-b"},
			"claude": {RoutingMode: config.RoutingModeFailover, TargetNodeID: "node-claude-c"},
			"gemini": {RoutingMode: config.RoutingModeManual, TargetNodeID: "self"},
		},
		Outbound: quota.OutboundActivity{
			SessionSelfCount:   2,
			SessionRemoteCount: 5,
			NextRoute: quota.NextRoutePreview{
				NodeID:   "self-node",
				Hostname: "local-pc",
				IsSelf:   true,
			},
		},
	}

	pres := buildTrayPresentation(splitSnap)
	if !strings.Contains(pres.tooltip, "分流") || !strings.Contains(pres.tooltip, "Antigravity:本机") {
		t.Fatalf("expected tray tooltip to show split summary with Antigravity:本机, got %q", pres.tooltip)
	}
	wantOrder := "Claude:Claude-Box · Codex:Codex-Box · Antigravity:本机"
	if !strings.Contains(pres.tooltip, wantOrder) {
		t.Fatalf("expected canonical provider.DisplayOrder %q in tooltip, got %q", wantOrder, pres.tooltip)
	}
	if !strings.Contains(pres.tooltip, "本机2/远端5") {
		t.Fatalf("expected session counts in split tooltip, got %q", pres.tooltip)
	}

	// 2. Smart burn route renders as "临期".
	smartSnap := splitSnap.Clone()
	smartSnap.ProviderRoutes = map[string]config.ProviderRoutePolicy{
		"codex": {RoutingMode: config.RoutingModeSmartBurn},
	}
	if got := formatTraySplitSummary(smartSnap); got != "Codex:临期" {
		t.Fatalf("expected Codex:临期, got %q", got)
	}

	// 3. Badge states across Borrowing, RemoteQuota, NeedsLogin, Critical, Warning, Healthy.
	borrowingSnap := splitSnap.Clone()
	borrowingSnap.ActiveStreams = []quota.ActiveStreamInfo{{StreamID: "st-1", CallerName: "Partner"}}
	pBorrow := buildTrayPresentation(borrowingSnap)
	if pBorrow.badgeState != TrayStateBorrowing || !strings.Contains(pBorrow.label, "代跑×1") || !strings.Contains(pBorrow.tooltip, "代跑中×1") {
		t.Fatalf("unexpected borrowing presentation: %+v", pBorrow)
	}

	inFlightRemote := &emapp.MeshSnapshot{
		MeshState: "Running",
		Self:      splitSnap.Self,
		Outbound: quota.OutboundActivity{
			InFlightCount:   1,
			ActiveNodeID:    "peer-p",
			ActiveNodeName:  "Alex-Mac",
			ActiveIsSelf:    false,
			ActiveIsPartner: true,
			ActiveProvider:  "claude",
		},
	}
	pRemote := buildTrayPresentation(inFlightRemote)
	if pRemote.badgeState != TrayStateRemoteQuota || !strings.Contains(pRemote.tooltip, "搭子:Alex-Mac") || !strings.Contains(pRemote.tooltip, "(claude)") {
		t.Fatalf("unexpected in-flight remote presentation: %+v", pRemote)
	}

	makeSelfQuotaSnap := func(meshState string, pct float64) *emapp.MeshSnapshot {
		return &emapp.MeshSnapshot{
			MeshState: meshState,
			Self: quota.PeerNode{
				NodeID:   "self-node",
				Hostname: "local-pc",
				IsSelf:   true,
				Status: &quota.NodeStatus{
					Providers: []quota.ProviderStatus{{
						Provider: "codex",
						Windows:  []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: pct}},
					}},
				},
			},
			Outbound: quota.OutboundActivity{NextRoute: quota.NextRoutePreview{IsSelf: true, NodeID: "self-node", Hostname: "local-pc"}},
		}
	}
	if st := buildTrayPresentation(makeSelfQuotaSnap("NeedsLogin", 90)).badgeState; st != TrayStateWarning {
		t.Fatalf("expected TrayStateWarning for NeedsLogin, got %d", st)
	}
	if st := buildTrayPresentation(makeSelfQuotaSnap("Running", 10)).badgeState; st != TrayStateCritical {
		t.Fatalf("expected TrayStateCritical for 10%% quota, got %d", st)
	}
	if st := buildTrayPresentation(makeSelfQuotaSnap("Running", 30)).badgeState; st != TrayStateWarning {
		t.Fatalf("expected TrayStateWarning for 30%% quota, got %d", st)
	}
	if st := buildTrayPresentation(makeSelfQuotaSnap("Running", 85)).badgeState; st != TrayStateHealthy {
		t.Fatalf("expected TrayStateHealthy for 85%% quota, got %d", st)
	}

	// 4. Verify Controller.applySnapshotOnUI updates StatusItem directly without AppService tray hooks.
	statusCtrl := &recordingStatusItemControl{}
	host := &stubTrayHost{status: statusCtrl}
	vapp.UseApplicationRunner(func(start func(vapp.Host) error) error {
		return start(host)
	})
	defer vapp.UseApplicationRunner(nil)

	svc := emapp.NewAppService(config.Default(), t.TempDir(), nil, nil, nil)
	defer func() { _ = svc.Shutdown() }()
	ctrl := NewController(svc, makeTinyTrayPNG(t), true)

	err := vapp.RunApplication(func(application *vapp.Application) error {
		if err := ctrl.AttachApplication(application, false); err != nil {
			return err
		}
		ctrl.applySnapshotOnUI(splitSnap)
		statusCtrl.mu.Lock()
		gotTip := statusCtrl.tooltip
		statusCtrl.mu.Unlock()
		if !strings.Contains(gotTip, wantOrder) {
			t.Fatalf("expected applySnapshotOnUI to push split tooltip %q directly to tray, got %q", wantOrder, gotTip)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("RunApplication failed: %v", err)
	}
}
