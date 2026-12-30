package procutil

import "strings"

// ScrubEnv returns a copy of base environment variables with dropKeys removed (case-insensitively)
// and overrides applied cleanly.
func ScrubEnv(base []string, dropKeys []string, overrides map[string]string) []string {
	drop := make(map[string]struct{}, len(dropKeys)+len(overrides))
	for _, k := range dropKeys {
		drop[strings.ToUpper(strings.TrimSpace(k))] = struct{}{}
	}
	for k := range overrides {
		drop[strings.ToUpper(strings.TrimSpace(k))] = struct{}{}
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		key := strings.ToUpper(kv[:eq])
		if _, blocked := drop[key]; blocked {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		if strings.TrimSpace(k) != "" {
			out = append(out, k+"="+v)
		}
	}
	return out
}
