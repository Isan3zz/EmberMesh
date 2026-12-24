package gateway

import (
	"encoding/json"
	"strings"

	"embermesh/internal/quota"
)

type RequestMeta struct {
	Protocol          string
	PreferredProvider string
	Model             string
	IsModelsList      bool
}

// DetectRequestMeta infers protocol family and preferred AI provider from path and optional JSON body prefix.
func DetectRequestMeta(method, path string, bodyPrefix []byte) RequestMeta {
	p := strings.ToLower(strings.TrimSpace(path))
	meta := RequestMeta{
		Protocol: quota.ProtocolOpenAIChat,
	}

	if p == "/v1/models" || strings.HasPrefix(p, "/v1/models/") {
		meta.IsModelsList = true
		return meta
	}

	switch {
	case strings.HasPrefix(p, "/v1/responses") || strings.HasPrefix(p, "/backend-api/codex"):
		meta.Protocol = quota.ProtocolResponses
		meta.PreferredProvider = "codex"
	case strings.HasPrefix(p, "/v1/messages"):
		meta.Protocol = quota.ProtocolClaudeMessages
		meta.PreferredProvider = "claude"
	case strings.HasPrefix(p, "/v1beta/"):
		meta.Protocol = quota.ProtocolGemini
		meta.PreferredProvider = "gemini"
	case strings.HasPrefix(p, "/v1/chat/completions"):
		meta.Protocol = quota.ProtocolOpenAIChat
	}

	if len(bodyPrefix) > 0 {
		var peek struct {
			Model string `json:"model"`
		}
		if err := json.Unmarshal(bodyPrefix, &peek); err == nil {
			meta.Model = strings.TrimSpace(peek.Model)
		} else {
			// Lightweight prefix extraction when bodyPrefix is truncated mid-JSON.
			meta.Model = extractModelFromPrefix(string(bodyPrefix))
		}
	}

	if meta.PreferredProvider == "" && meta.Model != "" {
		meta.PreferredProvider = inferProviderFromModel(meta.Model)
	}
	return meta
}

func inferProviderFromModel(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.Contains(m, "claude") || strings.HasPrefix(m, "anthropic/"):
		return "claude"
	case strings.Contains(m, "gemini") || strings.HasPrefix(m, "google/"):
		return "gemini"
	case strings.HasPrefix(m, "gpt-") || strings.HasPrefix(m, "o1") || strings.HasPrefix(m, "o3") || strings.HasPrefix(m, "o4") || strings.Contains(m, "codex") || strings.HasPrefix(m, "openai/"):
		return "codex"
	default:
		return ""
	}
}

func extractModelFromPrefix(s string) string {
	idx := strings.Index(s, `"model"`)
	if idx < 0 {
		return ""
	}
	rest := s[idx+len(`"model"`):]
	colon := strings.IndexByte(rest, ':')
	if colon < 0 {
		return ""
	}
	rest = strings.TrimSpace(rest[colon+1:])
	if len(rest) == 0 || rest[0] != '"' {
		return ""
	}
	rest = rest[1:]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(rest[:end])
}
