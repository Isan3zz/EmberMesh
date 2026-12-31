package ui

import (
	"reflect"
	"testing"
	"time"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/quota"
)

func TestFormatDurationMs(t *testing.T) {
	cases := []struct {
		ms   int64
		want string
	}{
		{0, "0ms"},
		{42, "42ms"},
		{999, "999ms"},
		{1000, "1.0s"},
		{1500, "1.5s"},
		{2340, "2.3s"},
	}
	for _, tc := range cases {
		if got := FormatDurationMs(tc.ms); got != tc.want {
			t.Fatalf("FormatDurationMs(%d) = %q, want %q", tc.ms, got, tc.want)
		}
		if got := formatDurationMs(tc.ms); got != tc.want {
			t.Fatalf("formatDurationMs(%d) = %q, want %q", tc.ms, got, tc.want)
		}
	}
}

func TestFormatResetCountdownShort(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name      string
		resetUnix int64
		want      string
	}{
		{"zero", 0, ""},
		{"negative", -5, ""},
		{"exact_now", now.Unix(), "即将重置"},
		{"past", now.Add(-10 * time.Minute).Unix(), "即将重置"},
		{"sub_minute_clamped", now.Add(20 * time.Second).Unix(), "1m"},
		{"minutes", now.Add(45*time.Minute + 15*time.Second).Unix(), "45m"},
		{"exact_hours", now.Add(3*time.Hour + 10*time.Second).Unix(), "3h"},
		{"hours_padded_mins", now.Add(2*time.Hour + 5*time.Minute + 30*time.Second).Unix(), "2h05m"},
		{"hours_two_digit_mins", now.Add(2*time.Hour + 43*time.Minute + 30*time.Second).Unix(), "2h43m"},
		{"exact_days", now.Add(3*24*time.Hour + 30*time.Second).Unix(), "3d"},
		{"days_hours", now.Add(2*24*time.Hour + 4*time.Hour + 10*time.Second).Unix(), "2d4h"},
		{"days_hours_minutes", now.Add(6*24*time.Hour + 2*time.Hour + 20*time.Minute + 30*time.Second).Unix(), "6d2h20m"},
		{"days_zero_hours_minutes", now.Add(24*time.Hour + 15*time.Minute + 10*time.Second).Unix(), "1d0h15m"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FormatResetCountdownShort(tc.resetUnix, now); got != tc.want {
				t.Fatalf("FormatResetCountdownShort(%d) = %q, want %q", tc.resetUnix, got, tc.want)
			}
		})
	}
}

func TestResolveNodeDisplayNamePrecedence(t *testing.T) {
	t.Run("self", func(t *testing.T) {
		selfBase := quota.PeerNode{
			NodeID:   "em-self",
			Hostname: "Work-PC",
			IsSelf:   true,
			Alias:    "Node-Alias",
			Status:   &quota.NodeStatus{OwnerLabel: "Owner-Label"},
		}
		if got := ResolveNodeDisplayName(selfBase, map[string]string{"self": " Snap-Self "}, map[string]string{"self": "Cfg-Self"}); got != "Snap-Self" {
			t.Fatalf("snap alias should win, got %q", got)
		}
		if got := ResolveNodeDisplayName(selfBase, map[string]string{"self": "  "}, map[string]string{"self": " Cfg-Self "}); got != "Cfg-Self" {
			t.Fatalf("cfg alias should win over node.Alias, got %q", got)
		}
		if got := ResolveNodeDisplayName(selfBase, nil, nil); got != "Node-Alias" {
			t.Fatalf("node.Alias should win over OwnerLabel, got %q", got)
		}
		selfNoAlias := selfBase
		selfNoAlias.Alias = " "
		if got := ResolveNodeDisplayName(selfNoAlias, nil, nil); got != "Owner-Label" {
			t.Fatalf("OwnerLabel should win over default self label, got %q", got)
		}
		selfBare := quota.PeerNode{NodeID: "em-self", Hostname: "Work-PC", IsSelf: true}
		if got := ResolveNodeDisplayName(selfBare, nil, nil); got != "本机" {
			t.Fatalf("expected fallback '本机', got %q", got)
		}
	})

	t.Run("remote", func(t *testing.T) {
		peerBase := quota.PeerNode{
			NodeID:   "em-peer-1",
			Hostname: "Alex-Studio",
			Alias:    "Peer-Alias",
			Status:   &quota.NodeStatus{OwnerLabel: "Peer-Owner"},
		}
		if got := ResolveNodeDisplayName(peerBase, map[string]string{"em-peer-1": " Snap-Peer "}, map[string]string{"em-peer-1": "Cfg-Peer"}); got != "Snap-Peer" {
			t.Fatalf("snap alias should win, got %q", got)
		}
		if got := ResolveNodeDisplayName(peerBase, map[string]string{"em-peer-1": ""}, map[string]string{"em-peer-1": " Cfg-Peer "}); got != "Cfg-Peer" {
			t.Fatalf("cfg alias should win over node.Alias, got %q", got)
		}
		if got := ResolveNodeDisplayName(peerBase, nil, nil); got != "Peer-Alias" {
			t.Fatalf("node.Alias should win over OwnerLabel, got %q", got)
		}
		peerNoAlias := peerBase
		peerNoAlias.Alias = ""
		if got := ResolveNodeDisplayName(peerNoAlias, nil, nil); got != "Peer-Owner" {
			t.Fatalf("OwnerLabel should win over Hostname, got %q", got)
		}
		peerNoOwner := peerNoAlias
		peerNoOwner.Status = &quota.NodeStatus{OwnerLabel: " "}
		if got := ResolveNodeDisplayName(peerNoOwner, nil, nil); got != "Alex-Studio" {
			t.Fatalf("Hostname should win over NodeID, got %q", got)
		}
		peerBare := quota.PeerNode{NodeID: "em-peer-1"}
		if got := ResolveNodeDisplayName(peerBare, nil, nil); got != "em-peer-1" {
			t.Fatalf("NodeID fallback expected, got %q", got)
		}
	})
}

func TestProviderLabelsAndCanonicalOrder(t *testing.T) {
	tabCases := []struct {
		raw  string
		want string
	}{
		{"", "全部"},
		{"  ", "全部"},
		{"claude", "Claude"},
		{"anthropic", "Claude"},
		{"codex", "Codex"},
		{"openai", "Codex"},
		{"gemini", "Antigravity"},
		{"antigravity", "Antigravity"},
		{"copilot", "Copilot"},
		{"github-copilot", "Copilot"},
		{"custom-llm", "custom-llm"},
	}
	for _, tc := range tabCases {
		if got := providerTabLabel(tc.raw); got != tc.want {
			t.Fatalf("providerTabLabel(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	compactCases := []struct {
		raw  string
		want string
	}{
		{"", "全部"},
		{"claude", "Claude"},
		{"codex", "Codex"},
		{"gemini", "AGY"},
		{"antigravity", "AGY"},
		{"copilot", "Copilot"},
		{"custom-llm", "custom-llm"},
	}
	for _, tc := range compactCases {
		if got := providerCompactLabel(tc.raw); got != tc.want {
			t.Fatalf("providerCompactLabel(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	if got := providerDisplayName(quota.ProviderStatus{Provider: "codex", PlanType: "pro"}); got != "Codex Pro" {
		t.Fatalf("providerDisplayName(codex/pro) = %q, want Codex Pro", got)
	}
	if got := providerDisplayName(quota.ProviderStatus{Provider: "gemini", DisplayName: "Google Antigravity", PlanType: "ultra"}); got != "Google Antigravity · Ultra" {
		t.Fatalf("providerDisplayName(explicit DisplayName) = %q", got)
	}
	if got := providerDisplayName(quota.ProviderStatus{Provider: "agy_claude_gpt"}); got != "Claude 与 GPT" {
		t.Fatalf("providerDisplayName(agy_claude_gpt) = %q", got)
	}
	if got := providerDisplayName(quota.ProviderStatus{Provider: "gemini_argon"}); got != "Gemini Argon" {
		t.Fatalf("providerDisplayName(gemini_argon) = %q", got)
	}

	snap := &emapp.MeshSnapshot{
		Self: quota.PeerNode{
			IsSelf: true,
			Status: &quota.NodeStatus{
				Providers: []quota.ProviderStatus{
					{Provider: "zeta"},
					{Provider: "github-copilot"},
					{Provider: "antigravity"},
				},
			},
		},
		Peers: []quota.PeerNode{
			{
				NodeID: "peer-1",
				Status: &quota.NodeStatus{
					Providers: []quota.ProviderStatus{
						{Provider: "openai"},
						{Provider: "alpha"},
					},
				},
			},
		},
	}
	effCfg := config.Default()
	effCfg.ProviderRoutes = map[string]config.ProviderRoutePolicy{
		"anthropic": {RoutingMode: config.RoutingModeManual, TargetNodeID: "peer-1"},
	}
	gotOrder := collectMeshProviders(snap, effCfg)
	wantOrder := []string{"claude", "codex", "gemini", "copilot", "alpha", "zeta"}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("collectMeshProviders = %v, want %v", gotOrder, wantOrder)
	}
}
