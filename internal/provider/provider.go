package provider

import "strings"

// Canonical EmberMesh provider identifiers.
const (
	Codex   = "codex"
	Claude  = "claude"
	Gemini  = "gemini"
	Copilot = "copilot"
)

// Descriptor is the single source of truth for a built-in AI subscription provider's
// canonical key, aliases, CPA v8 OAuth key, UI labels, ordering, and fallback models.
type Descriptor struct {
	Key           string
	CPAKey        string
	DisplayName   string
	CompactLabel  string
	DefaultModels []string
	BackendRank   int
	DisplayRank   int
	Aliases       []string
}

var registry = []Descriptor{
	{
		Key:           Codex,
		CPAKey:        "codex",
		DisplayName:   "Codex",
		CompactLabel:  "Codex",
		DefaultModels: []string{"gpt-5.4", "gpt-5.3-codex"},
		BackendRank:   0,
		DisplayRank:   1,
		Aliases:       []string{"codex", "openai"},
	},
	{
		Key:           Claude,
		CPAKey:        "claude",
		DisplayName:   "Claude",
		CompactLabel:  "Claude",
		DefaultModels: []string{"claude-opus-4-7", "claude-sonnet-4-6"},
		BackendRank:   1,
		DisplayRank:   0,
		Aliases:       []string{"claude", "anthropic"},
	},
	{
		Key:           Gemini,
		CPAKey:        "antigravity",
		DisplayName:   "Antigravity",
		CompactLabel:  "AGY",
		DefaultModels: []string{"gemini-4-neon-high", "gemini-4-carbon", "gemini-2.5-pro"},
		BackendRank:   2,
		DisplayRank:   2,
		Aliases:       []string{"antigravity", "gemini", "gemini-cli"},
	},
	{
		Key:           Copilot,
		CPAKey:        "copilot",
		DisplayName:   "Copilot",
		CompactLabel:  "Copilot",
		DefaultModels: []string{"default"},
		BackendRank:   3,
		DisplayRank:   3,
		Aliases:       []string{"copilot", "github-copilot"},
	},
}

var (
	aliasToDesc = func() map[string]Descriptor {
		m := make(map[string]Descriptor, 16)
		for _, d := range registry {
			m[d.Key] = d
			for _, a := range d.Aliases {
				m[a] = d
			}
		}
		return m
	}()
)

// Normalize canonicalizes any provider alias (e.g. "openai" -> "codex", "antigravity" -> "gemini").
func Normalize(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	if d, ok := aliasToDesc[s]; ok {
		return d.Key
	}
	return s
}

// Lookup returns the registered Descriptor for raw (or any of its aliases).
func Lookup(raw string) (Descriptor, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return Descriptor{}, false
	}
	d, ok := aliasToDesc[s]
	return d, ok
}

// ToCPA maps a provider identifier or alias to the CPA v8 management OAuth provider key.
func ToCPA(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	if d, ok := aliasToDesc[s]; ok {
		return d.CPAKey
	}
	return s
}

// DisplayName returns the canonical human-readable display name for UI labels and tooltips.
func DisplayName(raw string) string {
	if d, ok := Lookup(raw); ok {
		return d.DisplayName
	}
	return strings.TrimSpace(raw)
}

// CompactLabel returns the short badge/tab label for narrow UI slots (e.g. "AGY" for gemini).
func CompactLabel(raw string) string {
	if d, ok := Lookup(raw); ok {
		return d.CompactLabel
	}
	return strings.TrimSpace(raw)
}

// DefaultModels returns conservative fallback model IDs when a peer does not publish AvailableModels.
func DefaultModels(raw string) []string {
	if d, ok := Lookup(raw); ok && len(d.DefaultModels) > 0 {
		return append([]string(nil), d.DefaultModels...)
	}
	return []string{"default"}
}

// DisplayOrder returns the canonical UI tab/summary provider ordering.
func DisplayOrder() []string {
	return []string{Claude, Codex, Gemini, Copilot}
}

// BackendOrderRank returns the deterministic backend aggregation sort rank for provider raw.
func BackendOrderRank(raw string) int {
	if d, ok := Lookup(raw); ok {
		return d.BackendRank
	}
	return 99
}

// All returns a copy of all registered provider descriptors.
func All() []Descriptor {
	out := make([]Descriptor, len(registry))
	for i, d := range registry {
		d.DefaultModels = append([]string(nil), d.DefaultModels...)
		d.Aliases = append([]string(nil), d.Aliases...)
		out[i] = d
	}
	return out
}
