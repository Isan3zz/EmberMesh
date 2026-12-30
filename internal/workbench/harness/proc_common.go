package harness

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"time"

	"embermesh/internal/workbench/procutil"
)

const (
	ndjsonInitBufBytes = 64 * 1024
	ndjsonMaxBufBytes  = 8 << 20
)

// newNDJSONScanner constructs a shared line scanner configured for up to 8 MiB NDJSON frames.
func newNDJSONScanner(r io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, ndjsonInitBufBytes), ndjsonMaxBufBytes)
	return scanner
}

// detectBinaryVersion resolves a CLI binary and probes `<binary> --version` with a 4s timeout.
func detectBinaryVersion(ctx context.Context, kind HarnessKind, configured string, includeProbeErr bool) BinaryStatus {
	resolved, err := ResolveBinary(kind, configured)
	if err != nil {
		return BinaryStatus{Kind: kind, Available: false, Error: err.Error()}
	}
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, resolved, "--version")
	procutil.HideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		st := BinaryStatus{Kind: kind, Available: true, Path: resolved}
		if includeProbeErr {
			st.Error = err.Error()
		}
		return st
	}
	return BinaryStatus{
		Kind:      kind,
		Available: true,
		Path:      resolved,
		Version:   strings.TrimSpace(string(out)),
	}
}

type tokenUsageKeys struct {
	Input         []string
	Output        []string
	Reasoning     []string
	CacheRead     []string
	CacheWrite    []string
	ContextUsed   []string
	ContextWindow []string
}

// parseTokenUsageMap decodes a JSON usage map into a TokenUsage following
// "unreported => nil, explicit zero => &0, never inferred" (TECH_SPEC_WORKBENCH §4.2).
func parseTokenUsageMap(raw any, keys tokenUsageKeys) *TokenUsage {
	m, ok := raw.(map[string]any)
	if !ok || len(m) == 0 {
		return nil
	}
	u := &TokenUsage{}
	hasAny := false
	read := func(fieldKeys []string) *int {
		for _, k := range fieldKeys {
			if v, exists := m[k]; exists {
				if f, ok := v.(float64); ok {
					hasAny = true
					n := int(f)
					return &n
				}
			}
		}
		return nil
	}
	u.Input = read(keys.Input)
	u.Output = read(keys.Output)
	u.Reasoning = read(keys.Reasoning)
	u.CacheRead = read(keys.CacheRead)
	u.CacheWrite = read(keys.CacheWrite)
	u.ContextUsed = read(keys.ContextUsed)
	u.ContextWindow = read(keys.ContextWindow)
	if !hasAny {
		return nil
	}
	return u
}

func exitStatusFromWaitErr(waitErr error, stderrBuf *stderrTailBuffer, secret string) (code int, reason string) {
	if waitErr == nil {
		return 0, ""
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		code = exitErr.ExitCode()
	} else {
		code = 1
	}
	return code, appendStderrDiag(waitErr.Error(), stderrBuf.Summary(secret))
}
