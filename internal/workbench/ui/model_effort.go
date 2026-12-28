package ui

import (
	"sort"
	"strings"

	"embermesh/internal/config"
)

// ModelFamilyOption represents one deduplicated logical model in the Studio picker,
// binding its concrete variant IDs (e.g. gemini-4-neon-low/medium/high/xhigh) or
// parameter-based effort tiers (Codex/Claude) under a single model name.
type ModelFamilyOption struct {
	BaseID        string
	DisplayName   string
	DefaultModel  string
	DefaultEffort string
	Efforts       []string
	EffortToID    map[string]string
	UsesSuffixID  bool
}

var effortRankOrder = map[string]int{
	"minimal": 0,
	"low":     1,
	"medium":  2,
	"high":    3,
	"xhigh":   4,
	"max":     5,
}

var knownEffortSuffixes = []string{"xhigh", "medium", "minimal", "high", "low", "max"}

// SplitModelEffortSuffix splits a trailing thinking-effort suffix from modelID
// (e.g. "gemini-4-neon-xhigh" -> "gemini-4-neon", "xhigh").
func SplitModelEffortSuffix(modelID string) (baseID, effort string) {
	trimmed := strings.TrimSpace(modelID)
	lower := strings.ToLower(trimmed)
	for _, suf := range knownEffortSuffixes {
		needle := "-" + suf
		if strings.HasSuffix(lower, needle) && len(trimmed) > len(needle) {
			return trimmed[:len(trimmed)-len(needle)], suf
		}
	}
	return trimmed, ""
}

// EffortDisplayLabel returns compact Chinese & English labels for a thinking effort tier.
func EffortDisplayLabel(effort string) (shortCN, eng string) {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "minimal":
		return "极低", "Minimal"
	case "low":
		return "低", "Low"
	case "medium":
		return "中", "Medium"
	case "high":
		return "高", "High"
	case "xhigh":
		return "极高", "XHigh"
	case "max":
		return "Max", "Max"
	default:
		return "默认", "Default"
	}
}

// GroupModelsByEffort collapses effort-suffixed model variants (e.g. -low/-medium/-high/-xhigh)
// into one ModelFamilyOption per logical model while preserving upstream order.
func GroupModelsByEffort(rawModels []string, providerKey string) []ModelFamilyOption {
	if len(rawModels) == 0 {
		return nil
	}
	byKey := make(map[string]*ModelFamilyOption, len(rawModels))
	order := make([]string, 0, len(rawModels))

	for _, raw := range rawModels {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		base, suf := SplitModelEffortSuffix(id)
		key := strings.ToLower(base)
		fam, exists := byKey[key]
		if !exists {
			fam = &ModelFamilyOption{
				BaseID:      base,
				DisplayName: FormatModelDisplayName(base),
				EffortToID:  make(map[string]string),
			}
			byKey[key] = fam
			order = append(order, key)
		}
		if suf != "" {
			fam.UsesSuffixID = true
			if _, ok := fam.EffortToID[suf]; !ok {
				fam.EffortToID[suf] = id
			}
		} else if fam.DefaultModel == "" {
			fam.DefaultModel = id
		}
	}

	out := make([]ModelFamilyOption, 0, len(order))
	for _, key := range order {
		fam := byKey[key]
		if fam.UsesSuffixID {
			effs := make([]string, 0, len(fam.EffortToID))
			for e := range fam.EffortToID {
				effs = append(effs, e)
			}
			sort.Slice(effs, func(i, j int) bool {
				return effortRankOrder[effs[i]] < effortRankOrder[effs[j]]
			})
			fam.Efforts = effs
			fam.DefaultEffort = pickPreferredEffort(effs)
			fam.DefaultModel = fam.EffortToID[fam.DefaultEffort]
		} else {
			if fam.DefaultModel == "" {
				fam.DefaultModel = fam.BaseID
			}
			if effs, def := defaultNonSuffixEfforts(fam.BaseID, providerKey); len(effs) > 0 {
				fam.Efforts = effs
				fam.DefaultEffort = def
				for _, e := range effs {
					fam.EffortToID[e] = fam.DefaultModel
				}
			}
		}
		out = append(out, *fam)
	}
	return out
}

func pickPreferredEffort(efforts []string) string {
	for _, pref := range []string{"high", "medium", "xhigh", "max", "low", "minimal"} {
		for _, e := range efforts {
			if e == pref {
				return e
			}
		}
	}
	if len(efforts) > 0 {
		return efforts[0]
	}
	return ""
}

func defaultNonSuffixEfforts(baseID, providerKey string) (efforts []string, def string) {
	lower := strings.ToLower(strings.TrimSpace(baseID))
	prov := config.NormalizeProviderKey(providerKey)
	switch prov {
	case "codex":
		return []string{"low", "medium", "high", "xhigh"}, "high"
	case "claude":
		if strings.Contains(lower, "haiku") {
			return nil, ""
		}
		return []string{"low", "medium", "high", "max"}, "high"
	default:
		return nil, ""
	}
}

// ResolveEffort resolves the concrete upstream model ID and normalized effort for this family.
func (f ModelFamilyOption) ResolveEffort(preferred string) (effort, concreteModel string) {
	if len(f.Efforts) == 0 {
		if f.DefaultModel != "" {
			return "", f.DefaultModel
		}
		return "", f.BaseID
	}
	want := strings.ToLower(strings.TrimSpace(preferred))
	for _, e := range f.Efforts {
		if e == want {
			if id := f.EffortToID[e]; id != "" {
				return e, id
			}
			return e, f.DefaultModel
		}
	}
	if f.DefaultEffort != "" {
		if id := f.EffortToID[f.DefaultEffort]; id != "" {
			return f.DefaultEffort, id
		}
	}
	return f.Efforts[0], f.DefaultModel
}

// ResolveModelAndEffort locates the logical family matching curModel and returns the
// active effort tier and concrete model ID.
func ResolveModelAndEffort(families []ModelFamilyOption, curModel, curEffort string) (fam ModelFamilyOption, effort, concrete string, found bool) {
	base, embedded := SplitModelEffortSuffix(curModel)
	wantEff := strings.ToLower(strings.TrimSpace(curEffort))
	if wantEff == "" {
		wantEff = embedded
	}
	for _, f := range families {
		if strings.EqualFold(f.BaseID, base) || strings.EqualFold(f.DefaultModel, curModel) {
			eff, id := f.ResolveEffort(wantEff)
			return f, eff, id, true
		}
	}
	if len(families) > 0 {
		eff, id := families[0].ResolveEffort(wantEff)
		return families[0], eff, id, false
	}
	return ModelFamilyOption{BaseID: base, DisplayName: FormatModelDisplayName(base), DefaultModel: curModel}, wantEff, curModel, false
}

// FormatModelDisplayName converts a raw upstream model slug (e.g. "gpt-6-luna",
// "claude-opus-5-5", "gemini-4-neon-high") into a clean human-facing label
// ("GPT-6-Luna", "Claude Opus 5.5", "Gemini 4 Neon") while keeping raw slugs
// intact for API requests, CLI flags, and routing.
func FormatModelDisplayName(modelID string) string {
	base, _ := SplitModelEffortSuffix(modelID)
	base = strings.TrimSpace(base)
	if base == "" {
		return ""
	}
	lower := strings.ToLower(base)
	if len(base) > 9 && base[len(base)-9] == '-' && isAllASCIIDigits(base[len(base)-8:]) {
		base = base[:len(base)-9]
		lower = strings.ToLower(base)
	}
	if len(lower) >= 2 && lower[0] == 'o' && lower[1] >= '0' && lower[1] <= '9' {
		return lower
	}

	parts := strings.Split(base, "-")
	if strings.EqualFold(parts[0], "gpt") {
		out := make([]string, 0, len(parts))
		for i, p := range parts {
			if p == "" {
				continue
			}
			if i == 0 {
				out = append(out, "GPT")
			} else {
				out = append(out, formatModelToken(p))
			}
		}
		return strings.Join(out, "-")
	}

	out := make([]string, 0, len(parts))
	for i := 0; i < len(parts); i++ {
		p := parts[i]
		if p == "" {
			continue
		}
		if i+1 < len(parts) && len(p) == 1 && isAllASCIIDigits(p) && len(parts[i+1]) == 1 && isAllASCIIDigits(parts[i+1]) {
			out = append(out, p+"."+parts[i+1])
			i++
			continue
		}
		out = append(out, formatModelToken(p))
	}
	return strings.Join(out, " ")
}

func formatModelToken(tok string) string {
	if tok == "" {
		return ""
	}
	if tok[0] >= '0' && tok[0] <= '9' {
		return tok
	}
	switch strings.ToLower(tok) {
	case "gpt":
		return "GPT"
	case "glm":
		return "GLM"
	case "deepseek":
		return "DeepSeek"
	case "qwen":
		return "Qwen"
	case "api":
		return "API"
	}
	if len(tok) == 2 && ((tok[0] >= 'a' && tok[0] <= 'z') || (tok[0] >= 'A' && tok[0] <= 'Z')) && tok[1] >= '0' && tok[1] <= '9' {
		return strings.ToUpper(tok)
	}
	low := strings.ToLower(tok)
	if low[0] >= 'a' && low[0] <= 'z' {
		return strings.ToUpper(low[:1]) + low[1:]
	}
	return tok
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// activeNodeModelsForProvider returns the raw model list on the currently targeted node
// (or merged self + online peers in smart_burn mode) for providerKey.
func (s *StudioState) activeNodeModelsForProvider(providerKey string) []string {
	scope, targetNodeID, _ := s.currentRoute()
	if s.Snapshot != nil {
		if scope != "smart_burn" && targetNodeID != "" && targetNodeID != "self" && targetNodeID != s.Snapshot.Self.NodeID {
			for _, p := range s.Snapshot.Peers {
				if p.NodeID == targetNodeID || p.Hostname == targetNodeID {
					if m, ok := nodeModelsForProvider(p, providerKey); ok && len(m) > 0 {
						return m
					}
				}
			}
		}
		if m, ok := nodeModelsForProvider(s.Snapshot.Self, providerKey); ok && len(m) > 0 {
			return m
		}
		for _, p := range s.Snapshot.Peers {
			if !p.Online {
				continue
			}
			if m, ok := nodeModelsForProvider(p, providerKey); ok && len(m) > 0 {
				return m
			}
		}
	}
	return DefaultModelsForProvider(providerKey)
}
