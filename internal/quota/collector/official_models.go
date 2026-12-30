package collector

import (
	"encoding/json"
	"sort"
	"strings"

	"embermesh/internal/quota"
)

// ParseAntigravityRecommendedModels extracts the exact model list shown in the official
// Google Antigravity client dropdown from a /v1internal:fetchAvailableModels JSON payload.
// Priority 1: agentModelSorts[].groups[].modelIds (Google's official curated picker order).
// Priority 2: models[id] where recommended == true && !isInternal && !disabled.
func ParseAntigravityRecommendedModels(body []byte) []string {
	if len(body) == 0 {
		return nil
	}
	var top map[string]any
	if err := json.Unmarshal(body, &top); err != nil || top == nil {
		return nil
	}
	if nested, ok := top["response"].(map[string]any); ok && nested != nil {
		top = nested
	}

	modelsMap, _ := top["models"].(map[string]any)
	deprecatedSet := make(map[string]struct{})
	for _, depKey := range []string{"deprecatedModelIds", "deprecated_model_ids"} {
		if dm, ok := top[depKey].(map[string]any); ok {
			for k := range dm {
				deprecatedSet[strings.ToLower(strings.TrimSpace(k))] = struct{}{}
			}
		}
	}
	isAllowed := func(id string) bool {
		clean := strings.TrimSpace(id)
		if clean == "" || quota.IsNonCodingModel(clean, nil) {
			return false
		}
		if _, dep := deprecatedSet[strings.ToLower(clean)]; dep {
			return false
		}
		if entry, ok := modelsMap[clean].(map[string]any); ok && entry != nil {
			if isAntigravityEntryHidden(entry) {
				return false
			}
		}
		return true
	}

	seen := make(map[string]struct{})
	var ordered []string
	addUnique := func(id string) {
		clean := strings.TrimSpace(id)
		if !isAllowed(clean) {
			return
		}
		low := strings.ToLower(clean)
		if _, dup := seen[low]; dup {
			return
		}
		seen[low] = struct{}{}
		ordered = append(ordered, clean)
	}

	// 1. Official curated order from agentModelSorts[].groups[].modelIds
	sorts, _ := top["agentModelSorts"].([]any)
	if len(sorts) == 0 {
		sorts, _ = top["agent_model_sorts"].([]any)
	}
	for _, sItem := range sorts {
		sm, _ := sItem.(map[string]any)
		if sm == nil {
			continue
		}
		groups, _ := sm["groups"].([]any)
		for _, gItem := range groups {
			gm, _ := gItem.(map[string]any)
			if gm == nil {
				continue
			}
			ids, _ := gm["modelIds"].([]any)
			if len(ids) == 0 {
				ids, _ = gm["model_ids"].([]any)
			}
			for _, rawID := range ids {
				if id, ok := rawID.(string); ok {
					addUnique(id)
				}
			}
		}
	}
	if len(ordered) > 0 {
		return ordered
	}

	// 2. Fallback: models explicitly marked recommended == true (and not internal/disabled)
	var recList []string
	for id, rawEntry := range modelsMap {
		entry, _ := rawEntry.(map[string]any)
		if entry == nil || isAntigravityEntryHidden(entry) {
			continue
		}
		rec, _ := entry["recommended"].(bool)
		isRec, _ := entry["isRecommended"].(bool)
		if (rec || isRec) && isAllowed(id) {
			recList = append(recList, strings.TrimSpace(id))
		}
	}
	if len(recList) > 0 {
		return quota.SortModelsForCoding(recList)
	}
	return nil
}

func isAntigravityEntryHidden(entry map[string]any) bool {
	for _, k := range []string{"disabled", "isInternal", "is_internal", "internal", "internalOnly", "internal_only"} {
		if b, ok := entry[k].(bool); ok && b {
			return true
		}
	}
	if vis, ok := entry["visibility"].(string); ok {
		v := strings.ToUpper(strings.TrimSpace(vis))
		if v != "" && v != "PUBLIC" && v != "AUTHORIZED" {
			return true
		}
	}
	return false
}

// ParseCodexOfficialModels extracts official picker-visible Codex models from
// ChatGPT's /backend-api/codex/models response (visibility == "list").
func ParseCodexOfficialModels(body []byte) []string {
	if len(body) == 0 {
		return nil
	}
	var payload struct {
		Models []struct {
			Slug           string `json:"slug"`
			ID             string `json:"id"`
			Visibility     string `json:"visibility"`
			SupportedInAPI *bool  `json:"supported_in_api"`
			Priority       *int   `json:"priority"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || len(payload.Models) == 0 {
		return nil
	}

	type item struct {
		id       string
		priority int
		hasPrio  bool
		idx      int
	}
	seen := make(map[string]struct{})
	var kept []item
	for i, m := range payload.Models {
		id := strings.TrimSpace(m.Slug)
		if id == "" {
			id = strings.TrimSpace(m.ID)
		}
		if id == "" || quota.IsNonCodingModel(id, nil) {
			continue
		}
		if m.SupportedInAPI != nil && !*m.SupportedInAPI {
			continue
		}
		vis := strings.ToLower(strings.TrimSpace(m.Visibility))
		if vis != "" && vis != "list" && vis != "public" {
			continue
		}
		low := strings.ToLower(id)
		if _, dup := seen[low]; dup {
			continue
		}
		seen[low] = struct{}{}
		it := item{id: id, idx: i}
		if m.Priority != nil {
			it.priority = *m.Priority
			it.hasPrio = true
		}
		kept = append(kept, it)
	}
	if len(kept) == 0 {
		return nil
	}
	sort.SliceStable(kept, func(i, j int) bool {
		if kept[i].hasPrio && kept[j].hasPrio && kept[i].priority != kept[j].priority {
			return kept[i].priority < kept[j].priority
		}
		return kept[i].idx < kept[j].idx
	})
	out := make([]string, 0, len(kept))
	for _, it := range kept {
		out = append(out, it.id)
	}
	return out
}

// ParseClaudeOfficialModels extracts active Claude Code picker models from Anthropic's
// GET /v1/models response, preferring canonical un-dated IDs and keeping the newest
// generation per model family (opus, sonnet, haiku, etc.).
func ParseClaudeOfficialModels(body []byte) []string {
	if len(body) == 0 {
		return nil
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || len(payload.Data) == 0 {
		return nil
	}

	type candidate struct {
		id         string
		major, min int
		dateStamp  string // "" for canonical un-dated ID
	}
	bestByFamily := make(map[string]candidate)
	for _, item := range payload.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" || quota.IsNonCodingModel(id, nil) {
			continue
		}
		fam := claudeModelFamily(id)
		maj, min := quota.ExtractModelVersion(id)
		_, stamp := splitDateSuffix(id)
		cand := candidate{id: id, major: maj, min: min, dateStamp: stamp}

		cur, exists := bestByFamily[fam]
		if !exists || isNewerClaudeCandidate(cand, cur) {
			bestByFamily[fam] = cand
		}
	}
	if len(bestByFamily) == 0 {
		return nil
	}
	list := make([]string, 0, len(bestByFamily))
	for _, c := range bestByFamily {
		list = append(list, c.id)
	}
	return quota.SortModelsForCoding(list)
}

func claudeModelFamily(id string) string {
	lower := strings.ToLower(id)
	for _, fam := range []string{"opus", "sonnet", "haiku"} {
		if strings.Contains(lower, fam) {
			return fam
		}
	}
	base, _ := splitDateSuffix(lower)
	return base
}

func splitDateSuffix(id string) (base, stamp string) {
	if len(id) > 9 && id[len(id)-9] == '-' {
		tail := id[len(id)-8:]
		allDigits := true
		for i := 0; i < 8; i++ {
			if tail[i] < '0' || tail[i] > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			return id[:len(id)-9], tail
		}
	}
	return id, ""
}

func isNewerClaudeCandidate(a, b struct {
	id         string
	major, min int
	dateStamp  string
}) bool {
	if a.major != b.major {
		return a.major > b.major
	}
	if a.min != b.min {
		return a.min > b.min
	}
	// Prefer canonical un-dated alias over dated snapshot for the same generation.
	if (a.dateStamp == "") != (b.dateStamp == "") {
		return a.dateStamp == ""
	}
	if a.dateStamp != b.dateStamp {
		return a.dateStamp > b.dateStamp
	}
	return len(a.id) < len(b.id)
}
