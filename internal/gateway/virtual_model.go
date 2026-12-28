package gateway

import (
	"bytes"
	"encoding/json"
	"strings"
)

// maxVirtualModelPeekBytes caps streaming peek expansion when scanning for a depth-1 "model"
// field in JSON bodies before falling back to passthrough (TECH_SPEC_WORKBENCH §2.4).
const maxVirtualModelPeekBytes = 256 << 10

func isJSONInferencePath(path string) bool {
	p := strings.ToLower(strings.TrimSpace(path))
	return strings.HasPrefix(p, "/v1/messages") ||
		strings.HasPrefix(p, "/v1/responses") ||
		strings.HasPrefix(p, "/v1/chat/completions") ||
		strings.HasPrefix(p, "/backend-api/codex")
}

// rewriteGeminiPathVirtualModel checks whether forwardPath is `/v1beta/models/<clean>@<selector>[:action]`.
// When matched, it returns the rewritten path without `@<selector>`, the clean model name, and the selector.
func rewriteGeminiPathVirtualModel(forwardPath string) (rewrittenPath, cleanModel, selector string, matched bool) {
	lower := strings.ToLower(forwardPath)
	const marker = "/v1beta/models/"
	idx := strings.Index(lower, marker)
	if idx < 0 {
		return forwardPath, "", "", false
	}
	prefix := forwardPath[:idx+len(marker)]
	rest := forwardPath[idx+len(marker):]
	if rest == "" {
		return forwardPath, "", "", false
	}

	// Isolate model segment before ':' or '/'.
	endSeg := len(rest)
	for i := 0; i < len(rest); i++ {
		if rest[i] == ':' || rest[i] == '/' {
			endSeg = i
			break
		}
	}
	rawModel := rest[:endSeg]
	suffix := rest[endSeg:]

	clean, sel := splitVirtualModelSelector(rawModel)
	if sel == "" || clean == "" {
		return forwardPath, "", "", false
	}
	return prefix + clean + suffix, clean, sel, true
}

// rewriteTopLevelJSONVirtualModel scans ONLY depth-1 JSON keys in buf (never touching nested
// prompt messages/input/tools) to locate `"model": "<clean>@<selector>"`, and replaces ONLY
// that exact string literal span with `<clean>`.
// Returns (rewrittenBuf, cleanModel, selector, deltaBytesRemoved, rewritten).
func rewriteTopLevelJSONVirtualModel(buf []byte) ([]byte, string, string, int, bool) {
	valStart, valEnd, rawModel, found := findTopLevelJSONModelSpan(buf)
	if !found {
		return buf, "", "", 0, false
	}
	clean, sel := splitVirtualModelSelector(rawModel)
	if sel == "" || clean == "" {
		return buf, "", "", 0, false
	}
	encodedClean, err := json.Marshal(clean)
	if err != nil {
		return buf, "", "", 0, false
	}
	oldLen := valEnd - valStart
	newLen := len(encodedClean)
	deltaRemoved := oldLen - newLen

	out := make([]byte, 0, len(buf)-deltaRemoved)
	out = append(out, buf[:valStart]...)
	out = append(out, encodedClean...)
	out = append(out, buf[valEnd:]...)
	return out, clean, sel, deltaRemoved, true
}

// findTopLevelJSONModelSpan walks raw JSON bytes tracking string escaping and brace/bracket nesting
// depth to find the exact byte offsets [valStart, valEnd) (including surrounding quotes) of the
// depth-1 `"model"` string value. Works cleanly on both full JSON bodies and truncated prefixes.
func findTopLevelJSONModelSpan(buf []byte) (valStart, valEnd int, modelValue string, found bool) {
	n := len(buf)
	i := skipJSONSpace(buf, 0)
	if i >= n || buf[i] != '{' {
		return 0, 0, "", false
	}
	i++ // enter root object (depth = 1)
	depth := 1
	expectKey := true
	lastKeyIsModel := false

	for i < n {
		i = skipJSONSpace(buf, i)
		if i >= n {
			return 0, 0, "", false
		}
		b := buf[i]

		if b == '"' {
			strStart := i
			strEnd, ok := scanJSONStringEnd(buf, i)
			if !ok {
				return 0, 0, "", false
			}
			i = strEnd
			if depth == 1 {
				if expectKey {
					var key string
					if json.Unmarshal(buf[strStart:strEnd], &key) == nil {
						lastKeyIsModel = (key == "model")
					} else {
						lastKeyIsModel = false
					}
					expectKey = false
				} else if lastKeyIsModel {
					var val string
					if json.Unmarshal(buf[strStart:strEnd], &val) == nil {
						return strStart, strEnd, strings.TrimSpace(val), true
					}
					lastKeyIsModel = false
				}
			}
			continue
		}

		switch b {
		case ':':
			i++
		case ',':
			if depth == 1 {
				expectKey = true
				lastKeyIsModel = false
			}
			i++
		case '{', '[':
			if depth == 1 {
				lastKeyIsModel = false
			}
			depth++
			i++
		case '}', ']':
			depth--
			i++
			if depth <= 0 {
				return 0, 0, "", false
			}
			if depth == 1 {
				lastKeyIsModel = false
			}
		default:
			// Primitive token (number, true, false, null) at depth >= 1
			if depth == 1 {
				lastKeyIsModel = false
			}
			for i < n && !isJSONDelimiter(buf[i]) {
				i++
			}
		}
	}
	return 0, 0, "", false
}

func skipJSONSpace(buf []byte, i int) int {
	for i < len(buf) {
		switch buf[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

// scanJSONStringEnd returns the index immediately after the closing '"' of a JSON string starting at start.
func scanJSONStringEnd(buf []byte, start int) (int, bool) {
	i := start + 1
	for i < len(buf) {
		if buf[i] == '\\' {
			i += 2
			continue
		}
		if buf[i] == '"' {
			return i + 1, true
		}
		i++
	}
	return 0, false
}

func isJSONDelimiter(b byte) bool {
	return bytes.IndexByte([]byte(" \t\r\n,:{}[]\""), b) >= 0
}
