package gateway

import (
	"crypto/subtle"
	"encoding/json"
	"net"
	"net/http"
	"strings"
)

// IsAllowedLoopbackHost enforces loopback-only Host headers (127.0.0.1, localhost, [::1])
// across all local gateway endpoints to defend against DNS Rebinding attacks.
func IsAllowedLoopbackHost(host string) bool {
	h := strings.TrimSpace(host)
	if h == "" {
		return false
	}
	hostname := h
	if parsedHost, _, err := net.SplitHostPort(h); err == nil {
		hostname = parsedHost
	} else if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		hostname = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
	}
	switch strings.ToLower(strings.TrimSpace(hostname)) {
	case "127.0.0.1", "localhost", "::1":
		return true
	default:
		return false
	}
}

// CheckLayeredOrigin enforces layered Origin validation:
//   - strict=true (/_embermesh/control/*, /_s/*, /_embermesh/status): reject ANY non-empty Origin header.
//   - strict=false (/v1/*, /v1beta/*, /_node/*): reject browser web origins (http://, https://, "null"),
//     while permitting local desktop container schemes (e.g. file://, app://, vscode-webview://).
func CheckLayeredOrigin(r *http.Request, strict bool) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	if strict {
		return false
	}
	lower := strings.ToLower(origin)
	if lower == "null" || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return false
	}
	return true
}

// CheckBearerToken performs a constant-time check of Authorization: Bearer <expected>.
func CheckBearerToken(r *http.Request, expected string) bool {
	if expected == "" {
		return false
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) <= len("bearer ") || !strings.EqualFold(auth[:len("bearer ")], "bearer ") {
		return false
	}
	got := strings.TrimSpace(auth[len("bearer "):])
	return subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1
}

// CheckLocalToken performs constant-time comparison across Authorization (Bearer or raw),
// X-Api-Key, and X-Goog-Api-Key headers.
func CheckLocalToken(r *http.Request, expected string) bool {
	if expected == "" {
		return false
	}
	wantBytes := []byte(expected)
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if len(auth) > len("bearer ") && strings.EqualFold(auth[:len("bearer ")], "bearer ") {
			got := strings.TrimSpace(auth[len("bearer "):])
			if subtle.ConstantTimeCompare([]byte(got), wantBytes) == 1 {
				return true
			}
		} else if subtle.ConstantTimeCompare([]byte(auth), wantBytes) == 1 {
			return true
		}
	}
	if key := strings.TrimSpace(r.Header.Get("X-Api-Key")); key != "" {
		if subtle.ConstantTimeCompare([]byte(key), wantBytes) == 1 {
			return true
		}
	}
	if key := strings.TrimSpace(r.Header.Get("X-Goog-Api-Key")); key != "" {
		if subtle.ConstantTimeCompare([]byte(key), wantBytes) == 1 {
			return true
		}
	}
	return false
}

// ControlAuthMiddleware protects /_embermesh/control/* with loopback Host verification,
// strict non-empty Origin rejection, and constant-time Bearer control_token validation.
func ControlAuthMiddleware(getToken func() string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !IsAllowedLoopbackHost(r.Host) {
			writeGatewayError(w, http.StatusForbidden, "invalid_host", "forbidden non-loopback host header")
			return
		}
		if !CheckLayeredOrigin(r, true) {
			writeGatewayError(w, http.StatusForbidden, "forbidden_origin", "cross-origin control requests are forbidden")
			return
		}
		token := ""
		if getToken != nil {
			token = strings.TrimSpace(getToken())
		}
		if !CheckBearerToken(r, token) {
			writeGatewayError(w, http.StatusUnauthorized, "unauthorized", "invalid or missing control bearer token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeGatewayError(w http.ResponseWriter, status int, errType, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	errObj := map[string]any{"message": message}
	if errType != "" {
		errObj["type"] = errType
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"error": errObj})
}
