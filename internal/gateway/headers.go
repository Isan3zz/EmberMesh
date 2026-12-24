package gateway

import (
	"net/http"
	"strings"
)

// ScrubAndInjectCPAHeaders implements TECH_SPEC §4.2 before forwarding to embedded CPA (:17892):
// 1. Strip all X-EM-* internal headers and Accept-Encoding.
// 2. Overwrite Authorization (and present X-Api-Key / X-Goog-Api-Key) with internalAPIKey.
// 3. Preserve all downstream Agent fingerprint headers untouched.
func ScrubAndInjectCPAHeaders(h http.Header, internalAPIKey string) {
	if h == nil {
		return
	}
	for k := range h {
		lower := strings.ToLower(k)
		if strings.HasPrefix(lower, "x-em-") || lower == "accept-encoding" {
			h.Del(k)
		}
	}
	if internalAPIKey != "" {
		h.Set("Authorization", "Bearer "+internalAPIKey)
		if h.Get("X-Api-Key") != "" {
			h.Set("X-Api-Key", internalAPIKey)
		}
		if h.Get("X-Goog-Api-Key") != "" {
			h.Set("X-Goog-Api-Key", internalAPIKey)
		}
	}
}

// StripEmberMeshHeaders removes all internal X-EM-* headers before returning a response to local Agents.
func StripEmberMeshHeaders(h http.Header) {
	if h == nil {
		return
	}
	for k := range h {
		if strings.HasPrefix(strings.ToLower(k), "x-em-") {
			h.Del(k)
		}
	}
}
