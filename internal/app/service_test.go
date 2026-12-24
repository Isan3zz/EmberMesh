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

	svc := NewAppService(cfg, dir, nil, nil, makeTinyPNG(t), &RuntimeHooks{
		Emit: func(name string, _ any) {
			emittedEvents = append(emittedEvents, name)
		},
	})
	defer func() { _ = svc.ServiceShutdown() }()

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
	if len(emittedEvents) == 0 {
		t.Fatal("expected mesh:peers_updated events to be emitted")
	}
}
