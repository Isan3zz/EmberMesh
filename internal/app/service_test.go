package app

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"testing"

	"embermesh/internal/config"
)

func makeTinyPNG(t *testing.T) []byte {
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
	base := makeTinyPNG(t)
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

func TestAppServiceRoutingComplianceAndHostPolicy(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	var emittedEvents []string
	var latestSnap *MeshSnapshot
	var observedTheme config.ThemeMode

	svc := NewAppService(cfg, dir, nil, nil, makeTinyPNG(t), &RuntimeHooks{
		Emit: func(name string, _ any) {
			emittedEvents = append(emittedEvents, name)
		},
		OnSnapshot: func(snap *MeshSnapshot) {
			latestSnap = snap
		},
		OnThemeChanged: func(mode config.ThemeMode) {
			observedTheme = mode
		},
	})
	defer func() { _ = svc.Shutdown() }()

	// Switching to an unapproved external peer must demand compliance confirmation first (PRD U-03).
	err := svc.SetRoutingPolicy("manual", "node-partner-1", false)
	if err == nil || err.Error() != ErrComplianceConfirmRequired {
		t.Fatalf("expected %s, got %v", ErrComplianceConfirmRequired, err)
	}

	// Confirming external node succeeds and persists approval.
	if err := svc.SetRoutingPolicy("manual", "node-partner-1", true); err != nil {
		t.Fatalf("confirmed SetRoutingPolicy failed: %v", err)
	}
	loaded, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.TargetNodeID != "node-partner-1" || !loaded.IsExternalNodeApproved("node-partner-1") {
		t.Fatalf("expected persisted approval and target, got %+v", loaded)
	}

	// Update host policy & pairing secret generation.
	if err := svc.UpdateHostPolicy(HostPolicyInput{
		LendingMode:          string(config.LendingModeExpiringOnly),
		ReservePrimaryPct:    20,
		ReserveSecondaryPct:  10,
		ExpiringOnlyMinutes:  45,
		MaxConcurrentStreams: 2,
		KeepAwake:            false,
		OwnerLabel:           "家里主机",
	}); err != nil {
		t.Fatalf("UpdateHostPolicy failed: %v", err)
	}
	secret, err := svc.GeneratePairingSecret()
	if err != nil || len(secret) < 16 {
		t.Fatalf("GeneratePairingSecret failed: secret=%q err=%v", secret, err)
	}
	if len(emittedEvents) == 0 || latestSnap == nil {
		t.Fatal("expected mesh:peers_updated events and typed OnSnapshot callback to be emitted")
	}

	// Verify SetThemeMode and CycleThemeMode persistence + hook notifications.
	if err := svc.SetThemeMode("invalid"); err == nil {
		t.Fatal("expected invalid theme mode to fail")
	}
	nextTheme, err := svc.CycleThemeMode()
	if err != nil || nextTheme != config.ThemeModeLight || observedTheme != config.ThemeModeLight {
		t.Fatalf("expected cycle system -> light, got next=%q observed=%q err=%v", nextTheme, observedTheme, err)
	}
	if latestSnap.ThemeMode != string(config.ThemeModeLight) {
		t.Fatalf("expected snapshot ThemeMode=light, got %q", latestSnap.ThemeMode)
	}
	nextTheme, err = svc.CycleThemeMode()
	if err != nil || nextTheme != config.ThemeModeDark {
		t.Fatalf("expected cycle light -> dark, got %q err=%v", nextTheme, err)
	}
	nextTheme, err = svc.CycleThemeMode()
	if err != nil || nextTheme != config.ThemeModeSystem {
		t.Fatalf("expected cycle dark -> system, got %q err=%v", nextTheme, err)
	}
}
