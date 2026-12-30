package ui

import (
	"reflect"
	"testing"
	"time"

	"embermesh/internal/quota"
	emui "embermesh/internal/ui"
)

func TestGroupModelsByEffort_AntigravitySuffixCollapse(t *testing.T) {
	raw := []string{
		"gemini-4-neon-xhigh",
		"gemini-4-neon-high",
		"gemini-4-neon-medium",
		"gemini-4-neon-low",
		"gemini-4-carbon-high",
		"gemini-4-carbon-low",
		"gemini-3.5-flash-lite",
	}
	fams := GroupModelsByEffort(raw, "gemini")
	if len(fams) != 3 {
		t.Fatalf("expected 3 grouped families, got %d: %+v", len(fams), fams)
	}
	if fams[0].BaseID != "gemini-4-neon" || !fams[0].UsesSuffixID {
		t.Fatalf("unexpected family 0: %+v", fams[0])
	}
	if want := []string{"low", "medium", "high", "xhigh"}; !reflect.DeepEqual(fams[0].Efforts, want) {
		t.Fatalf("neon efforts = %v, want %v", fams[0].Efforts, want)
	}
	if fams[0].DefaultEffort != "high" || fams[0].DefaultModel != "gemini-4-neon-high" {
		t.Fatalf("neon default = (%q, %q), want (high, gemini-4-neon-high)", fams[0].DefaultEffort, fams[0].DefaultModel)
	}
	if eff, id := fams[0].ResolveEffort("xhigh"); eff != "xhigh" || id != "gemini-4-neon-xhigh" {
		t.Fatalf("ResolveEffort(xhigh) = (%q, %q)", eff, id)
	}
	// Switching from xhigh neon to carbon (only low/high) falls back cleanly to high.
	if eff, id := fams[1].ResolveEffort("xhigh"); eff != "high" || id != "gemini-4-carbon-high" {
		t.Fatalf("carbon fallback ResolveEffort(xhigh) = (%q, %q)", eff, id)
	}
	// Non-thinking model has no effort options.
	if len(fams[2].Efforts) != 0 || fams[2].DefaultModel != "gemini-3.5-flash-lite" {
		t.Fatalf("flash-lite should have no efforts: %+v", fams[2])
	}
}

func TestGroupModelsByEffort_CodexAndClaude(t *testing.T) {
	codex := GroupModelsByEffort([]string{"gpt-5.4", "gpt-5.3-codex"}, "codex")
	if len(codex) != 2 || codex[0].UsesSuffixID || !reflect.DeepEqual(codex[0].Efforts, []string{"low", "medium", "high", "xhigh"}) {
		t.Fatalf("unexpected codex families: %+v", codex)
	}
	if eff, id := codex[0].ResolveEffort("medium"); eff != "medium" || id != "gpt-5.4" {
		t.Fatalf("codex ResolveEffort(medium) = (%q, %q)", eff, id)
	}

	claude := GroupModelsByEffort([]string{"claude-opus-4-6", "claude-haiku-4-5-20251001"}, "claude")
	if len(claude) != 2 || !reflect.DeepEqual(claude[0].Efforts, []string{"low", "medium", "high", "max"}) {
		t.Fatalf("unexpected claude opus family: %+v", claude[0])
	}
	if len(claude[1].Efforts) != 0 {
		t.Fatalf("claude haiku should not expose thinking efforts: %+v", claude[1])
	}
}

func TestNodeModelPoolsForProvider_IncludesAntigravityClaudeGPTPool(t *testing.T) {
	node := quota.PeerNode{
		NodeID: "self",
		IsSelf: true,
		Status: &quota.NodeStatus{
			Providers: []quota.ProviderStatus{
				{
					Provider: "gemini",
					Pools: []quota.QuotaPool{
						{
							ID:              "gemini",
							Label:           "Gemini",
							AvailableModels: []string{"gemini-4-neon-high", "gemini-4-neon-low"},
							Windows: []quota.QuotaWindow{
								{ID: quota.WindowID5h, RemainingPct: 96, State: quota.WindowStateActive},
								{ID: quota.WindowID7d, RemainingPct: 82, State: quota.WindowStateActive},
							},
						},
						{
							ID:              "claude_gpt",
							Label:           "Claude & GPT",
							AvailableModels: []string{"claude-opus-5-5-high", "claude-sonnet-5-5-medium"},
							Windows: []quota.QuotaWindow{
								{ID: quota.WindowID5h, RemainingPct: 74, State: quota.WindowStateActive},
								{ID: quota.WindowID7d, RemainingPct: 60, State: quota.WindowStateActive},
							},
						},
					},
				},
			},
		},
	}

	pools, ok := nodeModelPoolsForProvider(node, "gemini")
	if !ok || len(pools) != 2 {
		t.Fatalf("expected 2 antigravity pools, got ok=%v len=%d", ok, len(pools))
	}
	if pools[1].ID != "claude_gpt" || pools[1].Pct5h != 74 || pools[1].PctWeek != 60 {
		t.Fatalf("unexpected claude_gpt pool: %+v", pools[1])
	}
	if p5, pw, _ := nodeQuotaMetaForModel(node, "gemini", "claude-opus-5-5-high"); p5 != 74 || pw != 60 {
		t.Fatalf("nodeQuotaMetaForModel(claude_gpt) = (%v, %v), want (74, 60)", p5, pw)
	}
	if p5, pw, _ := nodeQuotaMetaForModel(node, "gemini", "gemini-4-neon-high"); p5 != 96 || pw != 82 {
		t.Fatalf("nodeQuotaMetaForModel(gemini) = (%v, %v), want (96, 82)", p5, pw)
	}
}

func TestComputePopoverRightEffortSubPane(t *testing.T) {
	c := NewStudioController(newFakeBridge(), nil, StudioHooks{})
	defer c.Close()

	selfNode := quota.PeerNode{NodeID: "self", IsSelf: true, IsApproved: true, Online: true}
	fams := GroupModelsByEffort([]string{
		"gemini-4-neon-low",
		"gemini-4-neon-high",
		"gemini-4-neon-xhigh",
		"claude-opus-5-5",
	}, "gemini")
	if len(fams) != 2 {
		t.Fatalf("expected 2 families, got %d", len(fams))
	}

	// Selecting a model with efforts keeps the compute popover open and expands the right effort sub-list.
	c.state.Overlays.ShowComputePopover = true
	c.selectNodeAndFamily(selfNode, fams[0])
	if !c.state.Overlays.ShowComputePopover || !c.state.Overlays.ComputeEffortSubOpen || c.state.Overlays.ComputeEffortFamily == nil {
		t.Fatalf("expected right effort sub-pane open, got pop=%v sub=%v fam=%v",
			c.state.Overlays.ShowComputePopover, c.state.Overlays.ComputeEffortSubOpen, c.state.Overlays.ComputeEffortFamily)
	}
	if c.state.Overlays.ComputeEffortFamily.BaseID != "gemini-4-neon" {
		t.Fatalf("unexpected sub-pane family: %s", c.state.Overlays.ComputeEffortFamily.BaseID)
	}

	// Clicking the exact same model a second time collapses the right effort sub-list while keeping the popover open.
	c.selectNodeAndFamily(selfNode, fams[0])
	if !c.state.Overlays.ShowComputePopover || c.state.Overlays.ComputeEffortSubOpen || c.state.Overlays.ComputeEffortFamily != nil {
		t.Fatalf("expected right effort sub-pane collapsed on 2nd click, got pop=%v sub=%v fam=%v",
			c.state.Overlays.ShowComputePopover, c.state.Overlays.ComputeEffortSubOpen, c.state.Overlays.ComputeEffortFamily)
	}

	// Clicking it again re-expands the right effort sub-list.
	c.selectNodeAndFamily(selfNode, fams[0])
	if !c.state.Overlays.ShowComputePopover || !c.state.Overlays.ComputeEffortSubOpen || c.state.Overlays.ComputeEffortFamily == nil {
		t.Fatalf("expected right effort sub-pane re-opened on 3rd click")
	}

	// Picking an effort applies it and closes the compute popover + sub-pane.
	_, concrete := fams[0].ResolveEffort("xhigh")
	c.selectEffort("xhigh", concrete)
	if c.state.Overlays.ShowComputePopover || c.state.Overlays.ComputeEffortSubOpen || c.state.Overlays.ComputeEffortFamily != nil {
		t.Fatalf("expected compute popover closed after selecting effort")
	}
	if c.state.Draft.Model != "gemini-4-neon-xhigh" || c.state.Draft.Effort != "xhigh" {
		t.Fatalf("unexpected draft model/effort: %s / %s", c.state.Draft.Model, c.state.Draft.Effort)
	}

	// Selecting a model without efforts closes the compute popover immediately.
	c.state.Overlays.ShowComputePopover = true
	c.selectNodeAndFamily(selfNode, fams[1])
	if c.state.Overlays.ShowComputePopover || c.state.Overlays.ComputeEffortSubOpen {
		t.Fatalf("expected popover closed immediately for model without efforts")
	}
	if c.state.Draft.Model != "claude-opus-5-5" || c.state.Draft.Effort != "" {
		t.Fatalf("unexpected draft after non-effort model: %s / %q", c.state.Draft.Model, c.state.Draft.Effort)
	}
}

func TestFormatResetCountdownDaysHoursMinutes(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	gotShort := emui.FormatResetCountdownShort(now.Add(2*time.Hour+43*time.Minute+30*time.Second).Unix(), now)
	if gotShort != "2h43m" {
		t.Fatalf("short countdown = %q, want 2h43m", gotShort)
	}
	gotWeek := emui.FormatResetCountdownShort(now.Add(6*24*time.Hour+2*time.Hour+20*time.Minute+30*time.Second).Unix(), now)
	if gotWeek != "6d2h20m" {
		t.Fatalf("weekly countdown = %q, want 6d2h20m", gotWeek)
	}
	gotExactDays := emui.FormatResetCountdownShort(now.Add(3*24*time.Hour+30*time.Second).Unix(), now)
	if gotExactDays != "3d" {
		t.Fatalf("exact days countdown = %q, want 3d", gotExactDays)
	}
}

func TestFormatThreadRelativeTime(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.Local)
	cases := []struct {
		ts   int64
		want string
	}{
		{0, ""},
		{now.Add(-20 * time.Second).Unix(), "刚刚"},
		{now.Add(-5 * time.Minute).Unix(), "5m"},
		{now.Add(-3 * time.Hour).Unix(), "3h"},
		{now.Add(-48 * time.Hour).Unix(), "2d"},
		{now.Add(-10 * 24 * time.Hour).Unix(), "12-18"},
		{time.Date(2025, 11, 5, 9, 0, 0, 0, time.Local).Unix(), "2025-11-05"},
	}
	for _, tc := range cases {
		if got := formatThreadRelativeTime(tc.ts, now); got != tc.want {
			t.Fatalf("formatThreadRelativeTime(%d) = %q, want %q", tc.ts, got, tc.want)
		}
	}
}

func TestFormatModelDisplayName(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"gpt-6-luna", "GPT-6-Luna"},
		{"gpt-5.6-luna", "GPT-5.6-Luna"},
		{"gpt-5.6-terra", "GPT-5.6-Terra"},
		{"gpt-5.3-codex", "GPT-5.3-Codex"},
		{"gpt-4o-mini", "GPT-4o-Mini"},
		{"o3", "o3"},
		{"o4-mini", "o4-mini"},
		{"claude-opus-5-5", "Claude Opus 5.5"},
		{"claude-opus-5-5-high", "Claude Opus 5.5"},
		{"claude-sonnet-4-6", "Claude Sonnet 4.6"},
		{"claude-haiku-4-5-20251001", "Claude Haiku 4.5"},
		{"gemini-4-neon-xhigh", "Gemini 4 Neon"},
		{"gemini-4-carbon", "Gemini 4 Carbon"},
		{"gemini-helium", "Gemini Helium"},
		{"gemini-3.8-flash", "Gemini 3.8 Flash"},
		{"deepseek-r1", "DeepSeek R1"},
		{"glm-4.7", "GLM 4.7"},
	}
	for _, tc := range cases {
		if got := FormatModelDisplayName(tc.raw); got != tc.want {
			t.Fatalf("FormatModelDisplayName(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
