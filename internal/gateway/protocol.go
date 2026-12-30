package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"embermesh/internal/quota"
)

type RequestMeta struct {
	Protocol          string
	PreferredProvider string
	Model             string
	IsModelsList      bool
	SessionID         string
	Source            string // "agent" | "terminal"
}

// peekRequestBody reads up to modelPeekBytes (4 KiB) from body for model/provider detection,
// automatically expanding up to maxVirtualModelPeekBytes (256 KiB) on JSON inference paths
// when no depth-1 "model" field was seen in the initial chunk.
func peekRequestBody(body io.ReadCloser, path string) (prefixBuf []byte, bodyRest io.Reader, exhausted bool) {
	if body == nil || body == http.NoBody {
		return nil, nil, true
	}
	peek := make([]byte, modelPeekBytes)
	n, err := io.ReadFull(body, peek)
	prefixBuf = peek[:n]
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return prefixBuf, nil, true
	}
	bodyRest = body
	if isJSONInferencePath(path) && extractTopLevelJSONModel(prefixBuf) == "" {
		extra := make([]byte, maxVirtualModelPeekBytes-len(prefixBuf))
		n2, err2 := io.ReadFull(bodyRest, extra)
		if n2 > 0 {
			combined := make([]byte, len(prefixBuf)+n2)
			copy(combined, prefixBuf)
			copy(combined[len(prefixBuf):], extra[:n2])
			prefixBuf = combined
		}
		if err2 == io.EOF || err2 == io.ErrUnexpectedEOF {
			return prefixBuf, nil, true
		}
	}
	return prefixBuf, bodyRest, false
}

// DetectRequestMeta infers protocol family, model ID, and preferred AI provider
// from the stripped forwardPath and optional JSON body prefix.
func DetectRequestMeta(method, path string, bodyPrefix []byte) RequestMeta {
	rawPath := strings.TrimSpace(path)
	p := strings.ToLower(rawPath)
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
		if m := extractGeminiPathModel(rawPath); m != "" {
			meta.Model = m
		}
	case strings.HasPrefix(p, "/v1/chat/completions"):
		meta.Protocol = quota.ProtocolOpenAIChat
	}

	if meta.Model == "" && len(bodyPrefix) > 0 {
		meta.Model = extractTopLevelJSONModel(bodyPrefix)
	}

	if meta.PreferredProvider == "" && meta.Model != "" {
		cleanModel, _ := splitVirtualModelSelector(meta.Model)
		meta.PreferredProvider = inferProviderFromModel(cleanModel)
	}
	return meta
}

// extractGeminiPathModel parses /v1beta/models/<model>:<action> or /v1beta/models/<model>.
func extractGeminiPathModel(rawPath string) string {
	lower := strings.ToLower(rawPath)
	const marker = "/v1beta/models/"
	idx := strings.Index(lower, marker)
	if idx < 0 {
		return ""
	}
	rest := rawPath[idx+len(marker):]
	if rest == "" {
		return ""
	}
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		rest = rest[:slash]
	}
	if colon := strings.IndexByte(rest, ':'); colon >= 0 {
		rest = rest[:colon]
	}
	return strings.TrimSpace(rest)
}

// splitVirtualModelSelector separates "<cleanModel>@<selector>" if a trailing @selector is present.
// Upstream version/date suffixes such as "@20240620", "@2024-06-20", "@001", or "@v1" are preserved
// untouched and never misinterpreted as EmberMesh peer selectors.
func splitVirtualModelSelector(rawModel string) (cleanModel, selector string) {
	trimmed := strings.TrimSpace(rawModel)
	at := strings.LastIndexByte(trimmed, '@')
	if at <= 0 || at >= len(trimmed)-1 {
		return trimmed, ""
	}
	clean := strings.TrimSpace(trimmed[:at])
	sel := strings.TrimSpace(trimmed[at+1:])
	if clean == "" || sel == "" || isUpstreamModelVersionSuffix(sel) {
		return trimmed, ""
	}
	return clean, sel
}

// isUpstreamModelVersionSuffix returns true for upstream model version/date suffixes
// (e.g. "20240620", "001", "2024-06-20", "v1", "v1.0") that must not be treated as peer selectors.
func isUpstreamModelVersionSuffix(sel string) bool {
	if sel == "" {
		return false
	}
	// Pure ASCII digits (e.g. YYYYMMDD like 20240620, or numeric revision like 001).
	allDigits := true
	for i := 0; i < len(sel); i++ {
		if sel[i] < '0' || sel[i] > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		return true
	}
	// ISO date suffix YYYY-MM-DD.
	if len(sel) == 10 && sel[4] == '-' && sel[7] == '-' {
		isDate := true
		for i := 0; i < len(sel); i++ {
			if i == 4 || i == 7 {
				continue
			}
			if sel[i] < '0' || sel[i] > '9' {
				isDate = false
				break
			}
		}
		if isDate {
			return true
		}
	}
	// Version tag v<digits>[.<digits>...] (e.g. v1, v2, v1.0, V2.1).
	if (sel[0] == 'v' || sel[0] == 'V') && len(sel) >= 2 && sel[1] >= '0' && sel[1] <= '9' {
		prevDot := false
		for i := 1; i < len(sel); i++ {
			c := sel[i]
			if c >= '0' && c <= '9' {
				prevDot = false
				continue
			}
			if c == '.' && !prevDot && i < len(sel)-1 {
				prevDot = true
				continue
			}
			return false
		}
		return true
	}
	return false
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

// extractTopLevelJSONModel scans only depth-1 object keys using encoding/json.Decoder
// so nested prompt/message content containing `"model":"..."` never corrupts model detection.
// Works on both complete JSON payloads and truncated prefix chunks.
func extractTopLevelJSONModel(prefix []byte) string {
	trimmed := bytes.TrimSpace(prefix)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ""
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	tok, err := dec.Token()
	if err != nil {
		return ""
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return ""
	}

	depth := 1
	expectKey := true
	lastKey := ""

	for {
		tok, err := dec.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return ""
			}
			return ""
		}

		switch v := tok.(type) {
		case json.Delim:
			switch v {
			case '{', '[':
				if depth == 1 && !expectKey {
					lastKey = ""
					expectKey = true
				}
				depth++
			case '}', ']':
				depth--
				if depth <= 0 {
					return ""
				}
				if depth == 1 {
					expectKey = true
					lastKey = ""
				}
			}
		case string:
			if depth == 1 {
				if expectKey {
					lastKey = v
					expectKey = false
				} else {
					if lastKey == "model" {
						return strings.TrimSpace(v)
					}
					lastKey = ""
					expectKey = true
				}
			}
		default:
			if depth == 1 && !expectKey {
				lastKey = ""
				expectKey = true
			}
		}
	}
}
