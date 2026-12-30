package quota

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"embermesh/internal/provider"
)

// AntigravityGroupQuota represents one independent quota pool returned by
// Cloud Code retrieveUserQuotaSummary (e.g. Gemini Models vs Claude & GPT).
type AntigravityGroupQuota struct {
	ProviderKey string
	DisplayName string
	Protocols   []string
	Windows     []QuotaWindow
}

// ActiveUsageSnapshot caches results fetched via Track 2 active usage polling.
type ActiveUsageSnapshot struct {
	FetchedAt         time.Time
	PlanType          string
	Windows           []QuotaWindow
	Groups            []AntigravityGroupQuota
	RecommendedModels []string
}

// CanonicalProvider maps raw provider identifiers to canonical EmberMesh provider keys.
func CanonicalProvider(raw string) string {
	return provider.Normalize(raw)
}

// ProviderOrderRank returns the deterministic backend aggregation sort rank for raw.
func ProviderOrderRank(raw string) int {
	return provider.BackendOrderRank(raw)
}

// SupportedProtocolsForProvider returns the wire protocols supported by a canonical provider.
func SupportedProtocolsForProvider(providerKey string) []string {
	switch CanonicalProvider(providerKey) {
	case provider.Codex:
		return []string{ProtocolResponses, ProtocolOpenAIChat, ProtocolClaudeMessages}
	case provider.Claude:
		return []string{ProtocolClaudeMessages, ProtocolOpenAIChat, ProtocolResponses}
	case provider.Gemini:
		return []string{ProtocolGemini, ProtocolOpenAIChat}
	case provider.Copilot:
		return []string{ProtocolOpenAIChat, ProtocolClaudeMessages, ProtocolResponses}
	default:
		return []string{ProtocolOpenAIChat}
	}
}

// NormalizeAntigravityTier maps Google Cloud Code / Antigravity tier identifiers
// (e.g. "g1-pro-tier", "g1-ultra-tier", "Google AI Pro") to concise plan labels.
func NormalizeAntigravityTier(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	switch {
	case strings.Contains(s, "ultra"):
		return "ultra"
	case strings.Contains(s, "pro"):
		return "pro"
	case strings.Contains(s, "plus"):
		return "plus"
	case strings.Contains(s, "team"):
		return "team"
	case strings.Contains(s, "enterprise"):
		return "enterprise"
	case strings.Contains(s, "free"):
		return "free"
	default:
		return ""
	}
}

// ExtractAntigravityPlanTier inspects Antigravity credential metadata keys in priority order.
func ExtractAntigravityPlanTier(metadata map[string]any) string {
	if len(metadata) == 0 {
		return ""
	}
	for _, key := range []string{"paid_tier", "plan_type", "tier", "current_tier"} {
		if raw, ok := metadata[key].(string); ok {
			if norm := NormalizeAntigravityTier(raw); norm != "" {
				return norm
			}
		}
	}
	return ""
}

// ClassifyAntigravityModelPool maps a model ID to its canonical Antigravity quota pool
// ("gemini_argon", "claude_gpt", or "gemini"), returning "" when the model family is unrecognized.
func ClassifyAntigravityModelPool(model string) string {
	lower := strings.ToLower(strings.TrimSpace(model))
	if lower == "" {
		return ""
	}
	switch {
	case strings.Contains(lower, "argon"):
		return "gemini_argon"
	case strings.Contains(lower, "claude") ||
		strings.Contains(lower, "gpt") ||
		strings.Contains(lower, "codex") ||
		strings.HasPrefix(lower, "o1") ||
		strings.HasPrefix(lower, "o3") ||
		strings.HasPrefix(lower, "o4") ||
		strings.HasPrefix(lower, "anthropic/") ||
		strings.HasPrefix(lower, "openai/") ||
		strings.Contains(lower, "3p") ||
		strings.Contains(lower, "third") ||
		strings.Contains(lower, "perplexity"):
		return "claude_gpt"
	case strings.Contains(lower, "gemini") || strings.HasPrefix(lower, "google/"):
		return "gemini"
	default:
		return ""
	}
}

// IsNonCodingModel reports whether a model ID or its declared output modalities
// indicate a media/embedding/internal model unsuitable for coding model pickers.
func IsNonCodingModel(modelID string, outputModalities []string) bool {
	if len(outputModalities) > 0 {
		hasText := false
		for _, mod := range outputModalities {
			if strings.EqualFold(strings.TrimSpace(mod), "text") {
				hasText = true
				break
			}
		}
		if !hasText {
			return true
		}
	}
	lower := strings.ToLower(strings.TrimSpace(modelID))
	if lower == "" {
		return true
	}
	for _, token := range []string{
		"-image", "_image", "imagen", "veo-", "veo_", "sora", "dall-e",
		"tts", "whisper", "transcribe", "embedding", "embed-", "moderation",
		"realtime", "-live", "_live", "-audio", "_audio", "music", "lyria",
		"chirp", "genie", "robotics", "deep-research",
		"nano-banana", "orchestrator",
		// Internal Codex Guardian automatic permission-review models (never user-selectable).
		"auto-review", "auto_review", "codex-review", "guardian",
	} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

// FilterCodingModelsPreserveOrder strips non-coding models and duplicates while preserving
// the authoritative upstream picker order (e.g. Antigravity agentModelSorts / Codex priority).
func FilterCodingModelsPreserveOrder(models []string) []string {
	if len(models) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(models))
	out := make([]string, 0, len(models))
	for _, m := range models {
		trimmed := strings.TrimSpace(m)
		if trimmed == "" || IsNonCodingModel(trimmed, nil) {
			continue
		}
		low := strings.ToLower(trimmed)
		if _, dup := seen[low]; dup {
			continue
		}
		seen[low] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

// SortModelsForCoding deduplicates and sorts coding model IDs by version descending,
// flagship coding tier descending, shorter canonical alias first, then lexicographically.
func SortModelsForCoding(models []string) []string {
	if len(models) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(models))
	out := make([]string, 0, len(models))
	for _, m := range models {
		trimmed := strings.TrimSpace(m)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		vaMajor, vaMinor := ExtractModelVersion(a)
		vbMajor, vbMinor := ExtractModelVersion(b)
		if vaMajor != vbMajor {
			return vaMajor > vbMajor
		}
		if vaMinor != vbMinor {
			return vaMinor > vbMinor
		}
		ta, tb := modelCodingTierScore(a), modelCodingTierScore(b)
		if ta != tb {
			return ta > tb
		}
		if len(a) != len(b) {
			return len(a) < len(b)
		}
		return a < b
	})
	return out
}

// ExtractModelVersion parses the highest (major, minor) generation version from a model ID,
// skipping 4+ digit date stamps such as 20250514.
func ExtractModelVersion(id string) (major, minor int) {
	lower := strings.ToLower(id)
	for i := 0; i < len(lower); i++ {
		if lower[i] < '0' || lower[i] > '9' {
			continue
		}
		// Skip date stamps like 20250514 (4+ digits).
		j := i
		for j < len(lower) && lower[j] >= '0' && lower[j] <= '9' {
			j++
		}
		if j-i >= 4 {
			i = j
			continue
		}
		maj, _ := strconv.Atoi(lower[i:j])
		min := 0
		if j+1 < len(lower) && (lower[j] == '.' || lower[j] == '-') && lower[j+1] >= '0' && lower[j+1] <= '9' {
			k := j + 1
			for k < len(lower) && lower[k] >= '0' && lower[k] <= '9' {
				k++
			}
			if k-(j+1) <= 2 {
				min, _ = strconv.Atoi(lower[j+1 : k])
				j = k
			}
		}
		if maj > major || (maj == major && min > minor) {
			major, minor = maj, min
		}
		i = j
	}
	return major, minor
}

func modelCodingTierScore(id string) int {
	lower := strings.ToLower(id)
	score := 30
	switch {
	case strings.Contains(lower, "opus") || strings.Contains(lower, "ultra"):
		score = 60
	case strings.Contains(lower, "neon"):
		score = 55
	case strings.Contains(lower, "pro") || strings.Contains(lower, "codex"):
		score = 50
	case strings.Contains(lower, "sonnet") || strings.Contains(lower, "carbon"):
		score = 45
	case strings.Contains(lower, "flash") || strings.Contains(lower, "hydrogen"):
		score = 30
	case strings.Contains(lower, "haiku") || strings.Contains(lower, "mini"):
		score = 20
	}
	if strings.Contains(lower, "xhigh") {
		score += 4
	} else if strings.Contains(lower, "high") {
		score += 2
	}
	if strings.Contains(lower, "lite") || strings.Contains(lower, "nano") {
		score -= 10
	}
	if strings.Contains(lower, "thinking") {
		score -= 5
	}
	return score
}
