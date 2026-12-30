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
	StripEmberMeshHeaders(h)
	for k := range h {
		if strings.ToLower(k) == "accept-encoding" {
			delete(h, k)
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

// ScrubForRemotePeer removes caller credentials (LocalGatewayAPIKey / SessionToken)
// and any client-smuggled X-EM-* headers before forwarding to a remote peer over the mesh,
// while preserving downstream Agent fingerprint headers untouched.
func ScrubForRemotePeer(h http.Header) {
	if h == nil {
		return
	}
	StripEmberMeshHeaders(h)
	for k := range h {
		switch strings.ToLower(k) {
		case "authorization", "x-api-key", "x-goog-api-key", "accept-encoding":
			delete(h, k)
		}
	}
}

// StripEmberMeshHeaders removes all internal X-EM-* headers.
func StripEmberMeshHeaders(h http.Header) {
	if h == nil {
		return
	}
	for k := range h {
		if strings.HasPrefix(strings.ToLower(k), "x-em-") {
			delete(h, k)
		}
	}
}
