package harness

import (
	"regexp"
	"strings"
	"sync"
)

const (
	defaultStderrTailBytes = 4096
	maxStderrSummaryBytes  = 512
)

var (
	reBearerSecret = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{4,}`)
	reSkSecret     = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{8,}`)
)

// stderrTailBuffer is a concurrency-safe bounded tail buffer for subprocess stderr diagnostics.
// It keeps at most maxBytes of the latest output on valid UTF-8 boundaries and never persists to disk.
type stderrTailBuffer struct {
	mu       sync.Mutex
	maxBytes int
	buf      []byte
}

func newStderrTailBuffer(maxBytes int) *stderrTailBuffer {
	if maxBytes <= 0 {
		maxBytes = defaultStderrTailBytes
	}
	return &stderrTailBuffer{maxBytes: maxBytes}
}

func (b *stderrTailBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	if len(p) >= b.maxBytes {
		tail := trimLeadingUTF8Continuation(p[len(p)-b.maxBytes:])
		b.buf = append(b.buf[:0], tail...)
		return len(p), nil
	}

	b.buf = append(b.buf, p...)
	if len(b.buf) > b.maxBytes {
		tail := trimLeadingUTF8Continuation(b.buf[len(b.buf)-b.maxBytes:])
		next := make([]byte, len(tail), b.maxBytes)
		copy(next, tail)
		b.buf = next
	}
	return len(p), nil
}

func (b *stderrTailBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.buf)
}

// Summary returns a trimmed, redacted, single-line diagnostic excerpt capped to maxStderrSummaryBytes.
func (b *stderrTailBuffer) Summary(secrets ...string) string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	if len(b.buf) == 0 {
		b.mu.Unlock()
		return ""
	}
	raw := string(b.buf)
	b.mu.Unlock()

	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	for _, sec := range secrets {
		if sec != "" {
			s = strings.ReplaceAll(s, sec, "[REDACTED]")
		}
	}
	s = reBearerSecret.ReplaceAllString(s, "Bearer [REDACTED]")
	s = reSkSecret.ReplaceAllString(s, "[REDACTED]")
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= maxStderrSummaryBytes {
		return s
	}
	tail := trimLeadingUTF8Continuation([]byte(s[len(s)-(maxStderrSummaryBytes-3):]))
	return "..." + string(tail)
}

func trimLeadingUTF8Continuation(p []byte) []byte {
	i := 0
	for i < len(p) && (p[i]&0xC0) == 0x80 {
		i++
	}
	return p[i:]
}

func appendStderrDiag(base, diag string) string {
	if diag == "" {
		return base
	}
	if base == "" {
		return "stderr: " + diag
	}
	return base + " (stderr: " + diag + ")"
}
