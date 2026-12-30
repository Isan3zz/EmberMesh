package ui

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"embermesh/internal/agentcfg"
	"embermesh/internal/cpa"
)

type fakeOAuthAccountControl struct {
	mu           sync.Mutex
	startFn      func(provider string, openBrowser bool) (*cpa.OAuthStartResult, error)
	pollFn       func(state string) (*cpa.OAuthStatusResult, error)
	submitFn     func(provider, state, redirectURL string) error
	startCalls   int
	pollCalls    int
	submitCalls  int
	lastSubmitCB string
}

func (f *fakeOAuthAccountControl) ListLocalCredentials() ([]cpa.CredentialSummary, error) {
	return nil, nil
}
func (f *fakeOAuthAccountControl) DetectLocalCredentials() ([]cpa.DetectedLocalAuth, error) {
	return nil, nil
}
func (f *fakeOAuthAccountControl) SyncLocalCredentials(string) ([]string, error) { return nil, nil }
func (f *fakeOAuthAccountControl) RemoveLocalCredential(string) error            { return nil }
func (f *fakeOAuthAccountControl) GetAgentConfigSnippets() ([]agentcfg.AgentSnippet, error) {
	return nil, nil
}
func (f *fakeOAuthAccountControl) ApplyAgentConfig(string) (*agentcfg.ApplyResult, error) {
	return nil, nil
}

func (f *fakeOAuthAccountControl) StartProviderOAuth(provider string, openBrowser bool) (*cpa.OAuthStartResult, error) {
	f.mu.Lock()
	f.startCalls++
	fn := f.startFn
	f.mu.Unlock()
	if fn != nil {
		return fn(provider, openBrowser)
	}
	return &cpa.OAuthStartResult{
		Provider: provider,
		Flow:     "auth_code",
		URL:      "https://example.test/oauth/" + provider,
		State:    "state-" + provider,
	}, nil
}

func (f *fakeOAuthAccountControl) PollProviderOAuth(state string) (*cpa.OAuthStatusResult, error) {
	f.mu.Lock()
	f.pollCalls++
	fn := f.pollFn
	f.mu.Unlock()
	if fn != nil {
		return fn(state)
	}
	return &cpa.OAuthStatusResult{Status: "pending"}, nil
}

func (f *fakeOAuthAccountControl) SubmitProviderOAuthCallback(provider, state, redirectURL string) error {
	f.mu.Lock()
	f.submitCalls++
	f.lastSubmitCB = redirectURL
	fn := f.submitFn
	f.mu.Unlock()
	if fn != nil {
		return fn(provider, state, redirectURL)
	}
	return nil
}

type testUIQueue struct {
	mu    sync.Mutex
	fns   []func()
	count atomic.Int32
}

func (q *testUIQueue) post(fn func()) {
	q.count.Add(1)
	q.mu.Lock()
	q.fns = append(q.fns, fn)
	q.mu.Unlock()
}

func (q *testUIQueue) drain() int {
	q.mu.Lock()
	batch := q.fns
	q.fns = nil
	q.mu.Unlock()
	for _, fn := range batch {
		fn()
	}
	return len(batch)
}

func (q *testUIQueue) pending() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.fns)
}

func waitQueueCondition(t *testing.T, q *testUIQueue, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		q.drain()
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestOAuthFlowStartAndPollSuccess(t *testing.T) {
	var polls atomic.Int32
	fake := &fakeOAuthAccountControl{
		pollFn: func(state string) (*cpa.OAuthStatusResult, error) {
			if polls.Add(1) >= 2 {
				return &cpa.OAuthStatusResult{Status: "ok"}, nil
			}
			return &cpa.OAuthStatusResult{Status: "pending"}, nil
		},
	}
	q := &testUIQueue{}
	flow := NewOAuthFlowController(fake, q.post)
	t.Cleanup(flow.Stop)
	flow.PollInterval = 5 * time.Millisecond
	flow.PollTimeout = time.Second
	flow.SetClipboard = func(string) error { return nil }

	var (
		gotProvider string
		gotMsg      string
		gotErr      string
		changes     int
	)
	flow.OnChange = func() { changes++ }
	flow.OnSuccess = func(provider, msg string) {
		gotProvider = provider
		gotMsg = msg
	}
	flow.OnError = func(msg string) { gotErr = msg }

	flow.Start("codex")
	if !flow.Busy {
		t.Fatal("expected Busy=true immediately after Start")
	}

	waitQueueCondition(t, q, func() bool {
		return gotProvider == "codex"
	}, "OAuth poll success callback")

	if gotErr != "" {
		t.Fatalf("unexpected error callback: %q", gotErr)
	}
	if !strings.Contains(gotMsg, "codex") {
		t.Fatalf("expected success message mentioning codex, got %q", gotMsg)
	}
	if flow.Active != nil || flow.Status != "" || flow.Busy {
		t.Fatalf("expected clean state after success; active=%v status=%q busy=%v", flow.Active, flow.Status, flow.Busy)
	}
	if changes == 0 {
		t.Fatal("expected OnChange to be notified")
	}
}

func TestOAuthFlowPollErrorAndStartError(t *testing.T) {
	t.Run("poll_error", func(t *testing.T) {
		fake := &fakeOAuthAccountControl{
			startFn: func(provider string, _ bool) (*cpa.OAuthStartResult, error) {
				return &cpa.OAuthStartResult{
					Provider: provider,
					Flow:     "device",
					URL:      "https://github.com/login/device",
					UserCode: "ABCD-1234",
					State:    "st-dev",
				}, nil
			},
			pollFn: func(string) (*cpa.OAuthStatusResult, error) {
				return &cpa.OAuthStatusResult{Status: "error", Error: "access_denied"}, nil
			},
		}
		q := &testUIQueue{}
		flow := NewOAuthFlowController(fake, q.post)
		t.Cleanup(flow.Stop)
		flow.PollInterval = 5 * time.Millisecond
		flow.PollTimeout = time.Second

		var gotErr string
		flow.OnError = func(msg string) { gotErr = msg }

		flow.Start("copilot")
		waitQueueCondition(t, q, func() bool { return gotErr != "" }, "OAuth poll error")

		if !strings.Contains(gotErr, "access_denied") {
			t.Fatalf("expected access_denied error, got %q", gotErr)
		}
		if flow.Active != nil || flow.Busy {
			t.Fatalf("expected active state cleared on poll error; active=%v busy=%v", flow.Active, flow.Busy)
		}
	})

	t.Run("start_error", func(t *testing.T) {
		fake := &fakeOAuthAccountControl{
			startFn: func(string, bool) (*cpa.OAuthStartResult, error) {
				return nil, errors.New("cpa unreachable")
			},
		}
		q := &testUIQueue{}
		flow := NewOAuthFlowController(fake, q.post)
		t.Cleanup(flow.Stop)

		var gotErr string
		flow.OnError = func(msg string) { gotErr = msg }

		flow.Start("claude")
		waitQueueCondition(t, q, func() bool { return gotErr != "" }, "OAuth start error")

		if gotErr != "cpa unreachable" {
			t.Fatalf("gotErr = %q, want 'cpa unreachable'", gotErr)
		}
		if flow.Busy || flow.Active != nil {
			t.Fatalf("expected Busy=false and Active=nil after start error")
		}
	})
}

func TestOAuthFlowPollTimeout(t *testing.T) {
	fake := &fakeOAuthAccountControl{
		pollFn: func(string) (*cpa.OAuthStatusResult, error) {
			return &cpa.OAuthStatusResult{Status: "pending"}, nil
		},
	}
	q := &testUIQueue{}
	flow := NewOAuthFlowController(fake, q.post)
	t.Cleanup(flow.Stop)
	flow.PollInterval = 10 * time.Millisecond
	flow.PollTimeout = 35 * time.Millisecond

	var gotErr string
	flow.OnError = func(msg string) { gotErr = msg }

	flow.Start("gemini")
	waitQueueCondition(t, q, func() bool { return gotErr != "" }, "OAuth poll timeout")

	if !strings.Contains(gotErr, "授权超时") || !strings.Contains(gotErr, "gemini") {
		t.Fatalf("unexpected timeout error: %q", gotErr)
	}
	if flow.Active != nil || flow.Status != "" {
		t.Fatalf("expected Active and Status cleared on timeout")
	}
}

func TestOAuthFlowManualCallbackAndAlreadyCompletedTolerance(t *testing.T) {
	var submitMode atomic.Int32 // 0 = invalid url err, 1 = already completed, 2 = nil
	fake := &fakeOAuthAccountControl{
		pollFn: func(string) (*cpa.OAuthStatusResult, error) {
			return &cpa.OAuthStatusResult{Status: "pending"}, nil
		},
		submitFn: func(_, _, _ string) error {
			switch submitMode.Load() {
			case 0:
				return errors.New("state mismatch")
			case 1:
				return errors.New("OAuth session Already Completed")
			default:
				return nil
			}
		},
	}
	q := &testUIQueue{}
	flow := NewOAuthFlowController(fake, q.post)
	t.Cleanup(flow.Stop)
	flow.PollInterval = 50 * time.Millisecond
	flow.PollTimeout = time.Second

	var (
		gotSuccess int
		gotErr     string
	)
	flow.OnSuccess = func(_, _ string) { gotSuccess++ }
	flow.OnError = func(msg string) { gotErr = msg }

	// 1. Start flow and wait until Active is populated.
	flow.Start("codex")
	waitQueueCondition(t, q, func() bool { return flow.Active != nil }, "OAuth active")

	// 2. Submit failing callback: error surfaces, Active stays intact so user can retry.
	flow.CallbackURL = "http://localhost:1455/auth/callback?code=bad"
	flow.SubmitCallback()
	waitQueueCondition(t, q, func() bool { return gotErr != "" && !flow.Busy }, "manual callback error")
	if gotErr != "state mismatch" {
		t.Fatalf("gotErr = %q, want 'state mismatch'", gotErr)
	}
	if flow.Active == nil {
		t.Fatal("Active flow should remain open after recoverable callback error")
	}

	// 3. Submit callback returning "already completed": tolerated as success.
	gotErr = ""
	submitMode.Store(1)
	flow.CallbackURL = "http://localhost:1455/auth/callback?code=done"
	flow.SubmitCallback()
	waitQueueCondition(t, q, func() bool { return gotSuccess == 1 }, "already completed tolerance")
	if gotErr != "" {
		t.Fatalf("already completed error should be tolerated, got %q", gotErr)
	}
	if flow.Active != nil || flow.CallbackURL != "" || flow.Busy {
		t.Fatalf("expected clean state after already-completed callback; active=%v cb=%q busy=%v",
			flow.Active, flow.CallbackURL, flow.Busy)
	}

	// 4. Direct callback success on a fresh flow.
	submitMode.Store(2)
	flow.Start("claude")
	waitQueueCondition(t, q, func() bool { return flow.Active != nil }, "second OAuth active")
	flow.CallbackURL = "  http://localhost:1455/auth/callback?code=ok  "
	flow.SubmitCallback()
	waitQueueCondition(t, q, func() bool { return gotSuccess == 2 }, "direct callback success")
	fake.mu.Lock()
	lastCB := fake.lastSubmitCB
	fake.mu.Unlock()
	if lastCB != "http://localhost:1455/auth/callback?code=ok" {
		t.Fatalf("expected trimmed callback URL, got %q", lastCB)
	}
}

func TestOAuthFlowCopyTimersStopCancellationAndReuse(t *testing.T) {
	fake := &fakeOAuthAccountControl{
		startFn: func(provider string, _ bool) (*cpa.OAuthStartResult, error) {
			return &cpa.OAuthStartResult{
				Provider: provider,
				Flow:     "device",
				URL:      "https://github.com/login/device",
				UserCode: "ZXCV-9876",
				State:    "st-copy",
			}, nil
		},
		pollFn: func(string) (*cpa.OAuthStatusResult, error) {
			return &cpa.OAuthStatusResult{Status: "pending"}, nil
		},
	}
	q := &testUIQueue{}
	flow := NewOAuthFlowController(fake, q.post)
	t.Cleanup(flow.Stop)
	flow.PollInterval = 100 * time.Millisecond
	flow.PollTimeout = 5 * time.Second
	flow.SetCopyResetDelay(25 * time.Millisecond)

	var copied []string
	flow.SetClipboard = func(text string) error {
		copied = append(copied, text)
		return nil
	}

	flow.Start("copilot")
	waitQueueCondition(t, q, func() bool { return flow.Active != nil }, "device flow active")

	// CopyURL and CopyCode copy to injectable clipboard and auto-reset after copyResetDelay.
	flow.CopyURL()
	flow.CopyCode()
	if !flow.CopiedURL || !flow.CopiedCode {
		t.Fatalf("expected CopiedURL and CopiedCode true immediately after copy")
	}
	if len(copied) != 2 || copied[0] != "https://github.com/login/device" || copied[1] != "ZXCV-9876" {
		t.Fatalf("unexpected clipboard writes: %v", copied)
	}
	waitQueueCondition(t, q, func() bool { return !flow.CopiedURL && !flow.CopiedCode }, "copy badges auto-reset")

	// Arm both copy timers and call Stop() immediately: neither should enqueue postUI callbacks.
	q.drain()
	beforeStopPosts := q.count.Load()
	flow.CopyURL()
	flow.CopyCode()
	flow.Stop()
	time.Sleep(70 * time.Millisecond)
	q.drain()
	if got := q.count.Load(); got != beforeStopPosts {
		t.Fatalf("expected Stop() to cancel both copy timers without posting to UI; before=%d after=%d", beforeStopPosts, got)
	}
	if !flow.CopiedURL || !flow.CopiedCode {
		t.Fatal("expected cancelled copy reset timers not to clear flags after Stop()")
	}

	// Generation guard: timer fires and queues closure onto postUI, then Stop() runs before drain.
	flow.CopyURL()
	waitQueued := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(waitQueued) {
		if q.pending() > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if q.pending() == 0 {
		t.Fatal("expected copy-reset closure to queue before Stop()")
	}
	flow.Stop()
	q.drain()
	if !flow.CopiedURL {
		t.Fatal("expected Stop() generation guard to drop already-queued copy-reset closure")
	}

	// Reset and reuse the exact same OAuthFlowController for a new flow + copy reset.
	flow.Reset()
	if flow.Active != nil || flow.CopiedURL || flow.CopiedCode || flow.Busy {
		t.Fatalf("Reset() did not clear UI state cleanly")
	}

	var reusedSuccess string
	flow.OnSuccess = func(provider, _ string) { reusedSuccess = provider }
	fake.mu.Lock()
	fake.pollFn = func(string) (*cpa.OAuthStatusResult, error) {
		return &cpa.OAuthStatusResult{Status: "ok"}, nil
	}
	fake.mu.Unlock()
	flow.PollInterval = 5 * time.Millisecond

	flow.Start("codex")
	waitQueueCondition(t, q, func() bool { return reusedSuccess == "codex" }, "reused flow poll success")
}
