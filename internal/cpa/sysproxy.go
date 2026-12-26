package cpa

import (
	"context"
	"net"
	"net/url"
	"os"
	"strings"
	"time"
)

// ResolveUpstreamAIProxy returns explicit if configured; otherwise it detects an
// active OS/environment HTTP or SOCKS5 proxy (such as Clash/V2Ray Windows System
// Proxy) strictly for CPA's upstream AI & OAuth HTTP calls without affecting tsnet.
func ResolveUpstreamAIProxy(explicit string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed
	}

	candidates := []string{
		os.Getenv("HTTPS_PROXY"),
		os.Getenv("https_proxy"),
		os.Getenv("HTTP_PROXY"),
		os.Getenv("http_proxy"),
		os.Getenv("ALL_PROXY"),
		os.Getenv("all_proxy"),
		detectPlatformSystemProxy(),
	}

	for _, raw := range candidates {
		parsed := parseSystemProxyString(raw)
		if parsed == "" {
			continue
		}
		if isProxyReachable(parsed) {
			return parsed
		}
	}
	return ""
}

// parseSystemProxyString normalizes raw WinINET or environment proxy strings into a
// valid URL accepted by CLIProxyAPI's proxyutil (http://, https://, socks5://, socks5h://).
func parseSystemProxyString(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Handle WinINET per-protocol syntax: "http=127.0.0.1:7890;https=127.0.0.1:7891;socks=127.0.0.1:1080"
	if strings.Contains(s, "=") {
		byProto := make(map[string]string)
		for _, part := range strings.Split(s, ";") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			kv := strings.SplitN(part, "=", 2)
			if len(kv) != 2 {
				continue
			}
			k := strings.ToLower(strings.TrimSpace(kv[0]))
			v := strings.TrimSpace(kv[1])
			if k != "" && v != "" {
				byProto[k] = v
			}
		}
		if v := byProto["https"]; v != "" {
			return ensureProxyScheme(v, "http")
		}
		if v := byProto["http"]; v != "" {
			return ensureProxyScheme(v, "http")
		}
		if v := byProto["socks"]; v != "" {
			return ensureProxyScheme(v, "socks5")
		}
		return ""
	}
	return ensureProxyScheme(s, "http")
}

func ensureProxyScheme(addr, defaultScheme string) string {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return ""
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = defaultScheme + "://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
		return u.String()
	default:
		return ""
	}
}

func isProxyReachable(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return false
	}
	hostPort := u.Host
	if u.Port() == "" {
		if strings.EqualFold(u.Scheme, "https") {
			hostPort = net.JoinHostPort(u.Hostname(), "443")
		} else {
			hostPort = net.JoinHostPort(u.Hostname(), "80")
		}
	}
	dialer := &net.Dialer{Timeout: 150 * time.Millisecond}
	conn, err := dialer.DialContext(context.Background(), "tcp", hostPort)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
