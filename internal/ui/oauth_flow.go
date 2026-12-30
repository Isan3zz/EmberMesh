package ui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	vapp "github.com/vivaui/viva/app"

	emapp "embermesh/internal/app"
	"embermesh/internal/cpa"
)

const (
	defaultOAuthPollInterval   = time.Second
	defaultOAuthPollTimeout    = 10 * time.Minute
	defaultOAuthCopyResetDelay = 1500 * time.Millisecond
)

// OAuthFlowController manages the full browser / device-code OAuth lifecycle
// (start, background status polling, manual callback submission, and cancelable
// clipboard copy-badge timers) for both Tray AccountsView and Studio AgentManagerModal.
//
// Exported UI-state fields (Active, Status, CallbackURL, CopiedURL, CopiedCode, Busy)
// are mutated strictly on the UI thread (via postUI or direct UI-thread calls).
type OAuthFlowController struct {
	svc    emapp.AccountControl
	postUI func(func())

	// Optional callbacks invoked on the UI thread.
	OnChange  func()
	OnSuccess func(provider, msg string)
	OnError   func(msg string)

	// Configurable polling & clipboard hooks (sensible production defaults; overridable in tests).
	PollInterval time.Duration
	PollTimeout  time.Duration
	SetClipboard func(string) error

	// UI-thread state rendered directly by Viva views.
	Active      *cpa.OAuthStartResult
	Status      string
	CallbackURL string
	CopiedURL   bool
	CopiedCode  bool
	Busy        bool

	mu             sync.Mutex
	gen            uint64
	inFlight       bool
	busyGen        uint64
	pollCancel     context.CancelFunc
	copyURLTimer   *time.Timer
	copyCodeTimer  *time.Timer
	copyResetDelay time.Duration
}

// NewOAuthFlowController constructs an OAuthFlowController backed by svc and dispatching
// all UI-state transitions onto postUI.
func NewOAuthFlowController(svc emapp.AccountControl, postUI func(func())) *OAuthFlowController {
	return &OAuthFlowController{
		svc:            svc,
		postUI:         postUI,
		PollInterval:   defaultOAuthPollInterval,
		PollTimeout:    defaultOAuthPollTimeout,
		SetClipboard:   vapp.SetClipboardText,
		copyResetDelay: defaultOAuthCopyResetDelay,
	}
}

// SetCopyResetDelay overrides how long CopiedURL / CopiedCode stays true before auto-resetting.
func (c *OAuthFlowController) SetCopyResetDelay(d time.Duration) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.copyResetDelay = d
	c.mu.Unlock()
}

// Start begins a browser or device-code OAuth flow for providerID.
func (c *OAuthFlowController) Start(providerID string) {
	if c == nil || c.svc == nil {
		return
	}
	interval := c.PollInterval
	if interval <= 0 {
		interval = defaultOAuthPollInterval
	}
	timeout := c.PollTimeout
	if timeout <= 0 {
		timeout = defaultOAuthPollTimeout
	}

	c.mu.Lock()
	if c.inFlight && c.busyGen == c.gen {
		c.mu.Unlock()
		return
	}
	c.gen++
	myGen := c.gen
	c.inFlight = true
	c.busyGen = myGen
	oldCancel := c.clearTimersAndPollLocked()
	c.mu.Unlock()
	if oldCancel != nil {
		oldCancel()
	}

	c.Busy = true
	c.Active = nil
	c.Status = ""
	c.CallbackURL = ""
	c.CopiedURL = false
	c.CopiedCode = false
	c.notifyChange()

	svc := c.svc
	go func() {
		res, err := svc.StartProviderOAuth(providerID, true)
		c.dispatchUI(func() {
			if !c.isCurrentGen(myGen) {
				return
			}
			c.clearInFlight(myGen)
			c.Busy = false
			if err != nil {
				c.notifyError(err.Error())
				c.notifyChange()
				return
			}
			if res == nil {
				c.notifyError("未能启动浏览器授权流程")
				c.notifyChange()
				return
			}
			c.Active = res
			c.CallbackURL = ""
			c.CopiedURL = false
			c.CopiedCode = false
			if res.Flow == "device" || res.UserCode != "" {
				c.Status = "请在浏览器中输入设备验证码完成授权"
			} else {
				c.Status = "等待浏览器完成授权..."
			}
			prov := res.Provider
			if prov == "" {
				prov = providerID
			}
			c.startPoll(myGen, res.State, prov, interval, timeout)
			c.notifyChange()
		})
	}()
}

// SubmitCallback submits a manually pasted OAuth redirect URL for the active flow.
func (c *OAuthFlowController) SubmitCallback() {
	if c == nil || c.svc == nil {
		return
	}
	oauth := c.Active
	cbURL := strings.TrimSpace(c.CallbackURL)
	if oauth == nil || cbURL == "" {
		return
	}

	c.mu.Lock()
	if c.inFlight && c.busyGen == c.gen {
		c.mu.Unlock()
		return
	}
	myGen := c.gen
	c.inFlight = true
	c.busyGen = myGen
	c.mu.Unlock()

	c.Busy = true
	c.notifyChange()

	provider, stateToken := oauth.Provider, oauth.State
	svc := c.svc
	go func() {
		err := svc.SubmitProviderOAuthCallback(provider, stateToken, cbURL)
		c.dispatchUI(func() {
			if !c.isCurrentGen(myGen) {
				return
			}
			c.clearInFlight(myGen)
			c.Busy = false
			if err != nil && !strings.Contains(strings.ToLower(err.Error()), "already completed") {
				c.notifyError(err.Error())
				c.notifyChange()
				return
			}
			c.finishActiveFlow(myGen)
			c.notifySuccess(provider, "回调验证通过，凭证已保存至本机隔离目录")
			c.notifyChange()
		})
	}()
}

// CopyURL copies the active authorization URL to the clipboard and arms a cancelable reset timer.
func (c *OAuthFlowController) CopyURL() {
	if c == nil || c.Active == nil {
		return
	}
	rawURL := strings.TrimSpace(c.Active.URL)
	if rawURL == "" {
		return
	}
	c.writeClipboard(rawURL)
	c.CopiedURL = true
	c.notifyChange()

	c.mu.Lock()
	if c.copyURLTimer != nil {
		c.copyURLTimer.Stop()
	}
	myGen := c.gen
	delay := c.copyResetDelay
	if delay <= 0 {
		delay = defaultOAuthCopyResetDelay
	}
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		c.mu.Lock()
		stale := c.gen != myGen || c.copyURLTimer != timer
		if c.copyURLTimer == timer {
			c.copyURLTimer = nil
		}
		c.mu.Unlock()
		if stale {
			return
		}
		c.dispatchUI(func() {
			if !c.isCurrentGen(myGen) {
				return
			}
			c.CopiedURL = false
			c.notifyChange()
		})
	})
	c.copyURLTimer = timer
	c.mu.Unlock()
}

// CopyCode copies the active device user code to the clipboard and arms a cancelable reset timer.
func (c *OAuthFlowController) CopyCode() {
	if c == nil || c.Active == nil {
		return
	}
	code := strings.TrimSpace(c.Active.UserCode)
	if code == "" {
		return
	}
	c.writeClipboard(code)
	c.CopiedCode = true
	c.notifyChange()

	c.mu.Lock()
	if c.copyCodeTimer != nil {
		c.copyCodeTimer.Stop()
	}
	myGen := c.gen
	delay := c.copyResetDelay
	if delay <= 0 {
		delay = defaultOAuthCopyResetDelay
	}
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		c.mu.Lock()
		stale := c.gen != myGen || c.copyCodeTimer != timer
		if c.copyCodeTimer == timer {
			c.copyCodeTimer = nil
		}
		c.mu.Unlock()
		if stale {
			return
		}
		c.dispatchUI(func() {
			if !c.isCurrentGen(myGen) {
				return
			}
			c.CopiedCode = false
			c.notifyChange()
		})
	})
	c.copyCodeTimer = timer
	c.mu.Unlock()
}

// Reset cancels all background work and timers and clears all UI-thread OAuth state.
func (c *OAuthFlowController) Reset() {
	if c == nil {
		return
	}
	c.Stop()
	c.Active = nil
	c.Status = ""
	c.CallbackURL = ""
	c.CopiedURL = false
	c.CopiedCode = false
	c.Busy = false
	c.notifyChange()
}

// Stop cancels any active polling goroutine and copy-reset timers and invalidates
// any in-flight callbacks already queued onto postUI. The controller remains reusable afterwards.
func (c *OAuthFlowController) Stop() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.gen++
	c.inFlight = false
	oldCancel := c.clearTimersAndPollLocked()
	c.mu.Unlock()
	if oldCancel != nil {
		oldCancel()
	}
}

func (c *OAuthFlowController) startPoll(myGen uint64, stateToken, provider string, interval, timeout time.Duration) {
	if stateToken == "" || c.svc == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())

	c.mu.Lock()
	if c.gen != myGen {
		c.mu.Unlock()
		cancel()
		return
	}
	oldCancel := c.pollCancel
	c.pollCancel = cancel
	c.mu.Unlock()
	if oldCancel != nil {
		oldCancel()
	}

	svc := c.svc
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		timer := time.NewTimer(timeout)
		defer timer.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				c.dispatchUI(func() {
					if !c.isCurrentGen(myGen) {
						return
					}
					c.finishActiveFlow(myGen)
					msg := fmt.Sprintf("%s 授权超时，请重新发起授权", provider)
					if timeout == defaultOAuthPollTimeout {
						msg = fmt.Sprintf("%s 授权超时（10 分钟未完成），请重新发起授权", provider)
					}
					c.notifyError(msg)
					c.notifyChange()
				})
				return
			case <-ticker.C:
				res, err := svc.PollProviderOAuth(stateToken)
				if err != nil || res == nil {
					continue
				}
				if strings.EqualFold(res.Status, "ok") {
					c.dispatchUI(func() {
						if !c.isCurrentGen(myGen) {
							return
						}
						c.finishActiveFlow(myGen)
						c.notifySuccess(provider, fmt.Sprintf("%s 凭证已保存至本机隔离目录", provider))
						c.notifyChange()
					})
					return
				}
				if strings.EqualFold(res.Status, "error") {
					errText := strings.TrimSpace(res.Error)
					if errText == "" {
						errText = "未知错误"
					}
					c.dispatchUI(func() {
						if !c.isCurrentGen(myGen) {
							return
						}
						c.finishActiveFlow(myGen)
						c.notifyError("授权失败: " + errText)
						c.notifyChange()
					})
					return
				}
			}
		}
	}()
}

func (c *OAuthFlowController) finishActiveFlow(expectedGen uint64) {
	c.mu.Lock()
	var oldCancel context.CancelFunc
	if c.gen == expectedGen {
		c.gen++
		c.inFlight = false
		oldCancel = c.clearTimersAndPollLocked()
	}
	c.mu.Unlock()
	if oldCancel != nil {
		oldCancel()
	}
	c.Busy = false
	c.Active = nil
	c.Status = ""
	c.CallbackURL = ""
	c.CopiedURL = false
	c.CopiedCode = false
}

func (c *OAuthFlowController) clearTimersAndPollLocked() context.CancelFunc {
	oldCancel := c.pollCancel
	c.pollCancel = nil
	if c.copyURLTimer != nil {
		c.copyURLTimer.Stop()
		c.copyURLTimer = nil
	}
	if c.copyCodeTimer != nil {
		c.copyCodeTimer.Stop()
		c.copyCodeTimer = nil
	}
	return oldCancel
}

func (c *OAuthFlowController) isCurrentGen(gen uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen == gen
}

func (c *OAuthFlowController) clearInFlight(gen uint64) {
	c.mu.Lock()
	if c.busyGen == gen {
		c.inFlight = false
	}
	c.mu.Unlock()
}

func (c *OAuthFlowController) dispatchUI(fn func()) {
	if c.postUI != nil {
		c.postUI(fn)
		return
	}
	fn()
}

func (c *OAuthFlowController) writeClipboard(text string) {
	clip := c.SetClipboard
	if clip == nil {
		clip = vapp.SetClipboardText
	}
	_ = clip(text)
}

func (c *OAuthFlowController) notifyChange() {
	if c.OnChange != nil {
		c.OnChange()
	}
}

func (c *OAuthFlowController) notifySuccess(provider, msg string) {
	if c.OnSuccess != nil {
		c.OnSuccess(provider, msg)
	}
}

func (c *OAuthFlowController) notifyError(msg string) {
	if c.OnError != nil {
		c.OnError(msg)
	}
}
