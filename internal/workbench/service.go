package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"embermesh/internal/gateway"
	"embermesh/internal/quota"
	"embermesh/internal/workbench/bridge"
	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/highlight"
	"embermesh/internal/workbench/procutil"
	"embermesh/internal/workbench/store"
	wbui "embermesh/internal/workbench/ui"
)

// StudioService orchestrates the pure-Go EmberMesh Studio runtime:
// Bridge (Attach-or-Embed) + Local Store + Harness Drivers + Turn Attribution Aggregator + UI Hooks.
type StudioService struct {
	br      bridge.Bridge
	st      *store.Store
	drivers map[harness.HarnessKind]harness.Driver
	attr    *harness.TurnAttributionAggregator
	ctx     context.Context
	cancel  context.CancelFunc

	mu          sync.Mutex
	ctrl        *wbui.StudioController
	sessions    map[string]harness.SessionHandle // threadID -> live handle
	unsubBridge func()
}

// NewStudioService wires the bridge, local store, built-in harness drivers, and attribution aggregator.
func NewStudioService(br bridge.Bridge, st *store.Store) *StudioService {
	procutil.EnsureSelfFallbackJob()
	ctx, cancel := context.WithCancel(context.Background())

	svc := &StudioService{
		br:     br,
		st:     st,
		ctx:    ctx,
		cancel: cancel,
		drivers: map[harness.HarnessKind]harness.Driver{
			harness.KindClaudeCode: harness.NewClaudeDriver(),
			harness.KindCodex:      harness.NewCodexDriver(),
		},
		sessions: make(map[string]harness.SessionHandle),
	}

	svc.attr = harness.NewTurnAttributionAggregator(func(sessionID string, attr harness.TurnAttribution) {
		svc.pushLiveAttribution(sessionID, attr)
	})

	if br != nil {
		svc.unsubBridge = br.Subscribe(bridge.EventCallbacks{
			OnOutboundDone: func(rec quota.OutboundRecord) {
				svc.attr.OnOutboundDone(rec)
			},
			OnFailover: func(ev quota.FailoverEvent) {
				svc.attr.OnFailover(ev)
			},
		})
	}
	return svc
}

// RegisterDriver registers or overrides a Harness driver (used for Antigravity/ACP in Phase 4 and tests).
func (s *StudioService) RegisterDriver(drv harness.Driver) {
	if drv == nil {
		return
	}
	s.mu.Lock()
	s.drivers[drv.Kind()] = drv
	s.mu.Unlock()
}

// AttachController binds the Viva StudioController so live harness events update UI frames.
func (s *StudioService) AttachController(ctrl *wbui.StudioController) {
	s.mu.Lock()
	s.ctrl = ctrl
	s.mu.Unlock()
}

// Hooks returns the StudioHooks table wired into wbui.NewStudioController.
func (s *StudioService) Hooks() wbui.StudioHooks {
	return wbui.StudioHooks{
		HighlightCode:      highlight.MarkdownHighlighter(),
		MaterializeAndSend: s.materializeAndSend,
		SendPrompt:         s.sendPrompt,
		SwitchModel:        s.switchModel,
		RespondPermission:  s.respondPermission,
		InterruptThread:    s.interruptThread,
		DeleteThreadWorkspace: func(th store.ThreadMeta) error {
			return s.closeThreadSession(th.ID)
		},
	}
}

// Close shuts down all running agent subprocess trees and unsubscribes from bridge events.
func (s *StudioService) Close() {
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Lock()
	unsub := s.unsubBridge
	s.unsubBridge = nil
	handles := make([]harness.SessionHandle, 0, len(s.sessions))
	for k, h := range s.sessions {
		handles = append(handles, h)
		delete(s.sessions, k)
	}
	s.mu.Unlock()

	if unsub != nil {
		unsub()
	}
	for _, h := range handles {
		_ = h.Close()
	}
}

func (s *StudioService) materializeAndSend(agentKind string, draft wbui.DraftChatState, text string) (*store.ThreadMeta, error) {
	if s.st == nil {
		return nil, errors.New("studio store unavailable")
	}
	proj, ok := s.st.GetProject(draft.ProjectID)
	if !ok {
		return nil, fmt.Errorf("project not found: %s", draft.ProjectID)
	}

	title := strings.TrimSpace(text)
	if r := []rune(title); len(r) > 28 {
		title = string(r[:28]) + "…"
	}
	workBranch := draft.BaseBranch
	if draft.WorkspaceMode == store.WorkspaceModeWorktree {
		workBranch = "ember/" + store.NewID("wt")[3:7]
	}

	th, err := s.st.UpsertThread(store.ThreadMeta{
		ProjectID:      draft.ProjectID,
		AgentKind:      agentKind,
		Title:          title,
		BaseBranch:     draft.BaseBranch,
		WorkBranch:     workBranch,
		WorkDir:        proj.Path,
		WorkspaceMode:  draft.WorkspaceMode,
		Model:          draft.Model,
		PermissionMode: draft.PermissionMode,
		RouteScope:     draft.RouteScope,
		TargetNodeID:   draft.TargetNodeID,
	})
	if err != nil {
		return nil, err
	}

	if err := s.sendPrompt(th, text); err != nil {
		return &th, err
	}
	return &th, nil
}

func (s *StudioService) ensureSession(ctx context.Context, th store.ThreadMeta) (harness.SessionHandle, error) {
	s.mu.Lock()
	if existing, ok := s.sessions[th.ID]; ok {
		s.mu.Unlock()
		return existing, nil
	}
	drv := s.drivers[harness.HarnessKind(th.AgentKind)]
	s.mu.Unlock()

	if drv == nil {
		return nil, fmt.Errorf("agent harness %q is not registered yet", th.AgentKind)
	}

	// Register mutable /_s/<sid> session route policy with the local gateway BEFORE spawning subprocess.
	if s.br != nil {
		if _, err := s.br.SetSessionRoute(gateway.SessionRoutePolicy{
			SessionID:    th.SessionID,
			Scope:        gateway.SessionRouteScope(th.RouteScope),
			TargetNodeID: th.TargetNodeID,
			Label:        th.Title,
			SessionToken: th.SessionToken,
		}); err != nil {
			return nil, fmt.Errorf("register session route: %w", err)
		}
	}

	baseURL := "http://127.0.0.1:17890"
	if s.br != nil && s.br.GatewayBaseURL() != "" {
		baseURL = s.br.GatewayBaseURL()
	}
	runtimeDir := ""
	if s.st != nil {
		runtimeDir = s.st.RuntimeDir()
	}

	handle, err := drv.StartSession(ctx, harness.StartOptions{
		ThreadID:       th.ID,
		SessionID:      th.SessionID,
		WorkDir:        th.WorkDir,
		GatewayBaseURL: baseURL,
		GatewayToken:   th.SessionToken,
		Model:          th.Model,
		PermissionMode: harness.PermissionMode(th.PermissionMode),
		ResumeNativeID: th.NativeSessionID,
		RuntimeDir:     runtimeDir,
	})
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	s.sessions[th.ID] = handle
	s.mu.Unlock()

	go s.consumeSessionEvents(th, handle)
	return handle, nil
}

func (s *StudioService) sendPrompt(th store.ThreadMeta, text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	handle, err := s.ensureSession(ctx, th)
	if err != nil {
		return err
	}
	turnID := store.NewID("turn")
	s.attr.BeginTurn(th.SessionID, turnID)

	return handle.SendPrompt(ctx, harness.PromptInput{
		TurnID: turnID,
		Text:   text,
		Model:  th.Model,
	})
}

func (s *StudioService) switchModel(th store.ThreadMeta, model string) error {
	s.mu.Lock()
	handle := s.sessions[th.ID]
	s.mu.Unlock()
	if handle == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return handle.SetModel(ctx, model)
}

func (s *StudioService) respondPermission(threadID, requestID string, allow, remember bool) error {
	s.mu.Lock()
	handle := s.sessions[threadID]
	s.mu.Unlock()
	if handle == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return handle.RespondPermission(ctx, harness.PermissionDecision{
		RequestID: requestID,
		Allow:     allow,
		Remember:  remember,
	})
}

func (s *StudioService) interruptThread(threadID string) error {
	s.mu.Lock()
	handle := s.sessions[threadID]
	s.mu.Unlock()
	if handle == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return handle.Interrupt(ctx)
}

func (s *StudioService) closeThreadSession(threadID string) error {
	s.mu.Lock()
	handle := s.sessions[threadID]
	delete(s.sessions, threadID)
	s.mu.Unlock()
	if handle != nil {
		return handle.Close()
	}
	return nil
}

func (s *StudioService) consumeSessionEvents(th store.ThreadMeta, handle harness.SessionHandle) {
	lastCheckpoint := time.Now()
	var partialText, partialThink strings.Builder
	var activeTurnID string

	for ev := range handle.Events() {
		switch ev.Type {
		case harness.EventSessionReady:
			if ev.NativeSessionID != "" && s.st != nil {
				if cur, ok := s.st.GetThread(th.ID); ok {
					cur.NativeSessionID = ev.NativeSessionID
					_, _ = s.st.UpsertThread(cur)
				}
			}
			s.appendStoredEvent(th.ID, ev)

		case harness.EventTurnStart:
			activeTurnID = ev.TurnID
			partialText.Reset()
			partialThink.Reset()
			s.appendStoredEvent(th.ID, ev)
			s.withCtrl(func(c *wbui.StudioController) {
				c.PostUI(func() {
					c.State().RunningThreads[th.ID] = true
					c.State().MessagesByThread[th.ID] = append(c.State().MessagesByThread[th.ID], &wbui.ChatMessage{
						TurnID:    ev.TurnID,
						Role:      "assistant",
						Streaming: true,
					})
				})
			})

		case harness.EventThinkingDelta:
			partialThink.WriteString(ev.Delta)
			evCopy := ev
			s.withCtrl(func(c *wbui.StudioController) {
				c.PostLatestStream(func() {
					msg := findOrCreateAssistantMsg(c.State(), th.ID, evCopy.TurnID)
					if evCopy.ThinkingKind == "redacted" {
						msg.ThinkingKind = "redacted"
					} else if evCopy.Delta != "" {
						msg.ThinkingKind = "text"
						msg.Thinking += evCopy.Delta
					}
				})
			})

		case harness.EventTextDelta:
			partialText.WriteString(ev.Delta)
			if time.Since(lastCheckpoint) >= 2*time.Second && s.st != nil && activeTurnID != "" {
				lastCheckpoint = time.Now()
				raw, _ := json.Marshal(map[string]string{
					"text":     partialText.String(),
					"thinking": partialThink.String(),
				})
				_ = s.st.SaveCheckpoint(th.ID, store.StoredEvent{
					Seq:     ev.Seq,
					Type:    "turn_checkpoint",
					TurnID:  activeTurnID,
					Payload: raw,
				})
			}
			evCopy := ev
			s.withCtrl(func(c *wbui.StudioController) {
				c.PostLatestStream(func() {
					msg := findOrCreateAssistantMsg(c.State(), th.ID, evCopy.TurnID)
					msg.Text += evCopy.Delta
				})
			})

		case harness.EventToolUseStart:
			s.appendStoredEvent(th.ID, ev)
			evCopy := ev
			s.withCtrl(func(c *wbui.StudioController) {
				c.PostUI(func() {
					msg := findOrCreateAssistantMsg(c.State(), th.ID, evCopy.TurnID)
					key := harness.ToolCompositeKey(evCopy.AgentPath, evCopy.CallID)
					msg.Tools = append(msg.Tools, wbui.ToolCardItem{
						Key:          key,
						AgentPath:    evCopy.AgentPath,
						CallID:       evCopy.CallID,
						MCPServer:    evCopy.MCPServer,
						ToolName:     evCopy.ToolName,
						InputSummary: evCopy.InputSummary,
					})
				})
			})

		case harness.EventToolResult:
			s.appendStoredEvent(th.ID, ev)
			evCopy := ev
			s.withCtrl(func(c *wbui.StudioController) {
				c.PostUI(func() {
					msg := findOrCreateAssistantMsg(c.State(), th.ID, evCopy.TurnID)
					key := harness.ToolCompositeKey(evCopy.AgentPath, evCopy.CallID)
					for i := range msg.Tools {
						if msg.Tools[i].Key == key {
							msg.Tools[i].Done = true
							msg.Tools[i].IsError = evCopy.IsError
							msg.Tools[i].OutputPreview = evCopy.OutputPreview
							msg.Tools[i].DurationMs = evCopy.DurationMs
							return
						}
					}
				})
			})

		case harness.EventPermissionRequest:
			evCopy := ev
			s.withCtrl(func(c *wbui.StudioController) {
				c.PostUI(func() {
					msg := findOrCreateAssistantMsg(c.State(), th.ID, evCopy.TurnID)
					msg.Permissions = append(msg.Permissions, wbui.PermissionCardItem{
						RequestID:     evCopy.RequestID,
						AgentPath:     evCopy.AgentPath,
						ToolName:      evCopy.ToolName,
						CommandOrPath: evCopy.CommandOrPath,
						DiffPreview:   evCopy.DiffPreview,
					})
				})
			})

		case harness.EventPermissionCancelled:
			s.appendStoredEvent(th.ID, ev)
			evCopy := ev
			s.withCtrl(func(c *wbui.StudioController) {
				c.PostUI(func() {
					msg := findOrCreateAssistantMsg(c.State(), th.ID, evCopy.TurnID)
					for i := range msg.Permissions {
						if msg.Permissions[i].RequestID == evCopy.RequestID {
							msg.Permissions[i].Cancelled = true
							msg.Permissions[i].CancelReason = evCopy.Reason
						}
					}
				})
			})

		case harness.EventTurnComplete:
			// Run settle barrier so late loopback SSE outbound_done events fold into final attribution.
			finalAttr := s.attr.FinalizeTurn(s.ctx, th.SessionID, ev.TurnID)
			if finalAttr != nil {
				ev.Attribution = finalAttr
			}
			s.appendStoredEvent(th.ID, ev)
			if s.st != nil {
				s.st.ClearCheckpoint(th.ID)
			}
			evCopy := ev
			s.withCtrl(func(c *wbui.StudioController) {
				c.PostUI(func() {
					c.State().RunningThreads[th.ID] = false
					msg := findOrCreateAssistantMsg(c.State(), th.ID, evCopy.TurnID)
					msg.Streaming = false
					if evCopy.ModelApplied != "" {
						msg.ModelApplied = evCopy.ModelApplied
					}
					if evCopy.Attribution != nil {
						msg.Attribution = &wbui.QuotaAttributionBadge{
							PrimaryModel:       evCopy.Attribution.PrimaryModel,
							NodesUsed:          evCopy.Attribution.NodesUsed,
							RequestCount:       evCopy.Attribution.RequestCount,
							TotalDurationMs:    evCopy.Attribution.TotalDurationMs,
							LatestRemainingPct: evCopy.Attribution.LatestRemainingPct,
							FailoverCount:      evCopy.Attribution.FailoverCount,
						}
					}
				})
			})

		case harness.EventExited:
			s.appendStoredEvent(th.ID, ev)
			s.mu.Lock()
			delete(s.sessions, th.ID)
			s.mu.Unlock()
			evCopy := ev
			s.withCtrl(func(c *wbui.StudioController) {
				c.PostUI(func() {
					c.State().RunningThreads[th.ID] = false
					if evCopy.ExitCode != nil && *evCopy.ExitCode != 0 {
						msg := findOrCreateAssistantMsg(c.State(), th.ID, activeTurnID)
						msg.ExitBanner = fmt.Sprintf("Agent 进程异常退出 (exit=%d): %s", *evCopy.ExitCode, evCopy.Reason)
					}
				})
			})
		}
	}
}

func (s *StudioService) pushLiveAttribution(sessionID string, attr harness.TurnAttribution) {
	if s.st == nil {
		return
	}
	var threadID string
	for _, th := range s.st.ListThreads("") {
		if th.SessionID == sessionID {
			threadID = th.ID
			break
		}
	}
	if threadID == "" {
		return
	}
	aCopy := attr
	s.withCtrl(func(c *wbui.StudioController) {
		c.PostLatestStream(func() {
			msg := findOrCreateAssistantMsg(c.State(), threadID, aCopy.TurnID)
			msg.Attribution = &wbui.QuotaAttributionBadge{
				PrimaryModel:       aCopy.PrimaryModel,
				NodesUsed:          aCopy.NodesUsed,
				RequestCount:       aCopy.RequestCount,
				TotalDurationMs:    aCopy.TotalDurationMs,
				LatestRemainingPct: aCopy.LatestRemainingPct,
				FailoverCount:      aCopy.FailoverCount,
			}
		})
	})
}

func (s *StudioService) appendStoredEvent(threadID string, ev harness.AgentEvent) {
	if s.st == nil {
		return
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	_ = s.st.AppendEvent(threadID, store.StoredEvent{
		Seq:       ev.Seq,
		Type:      string(ev.Type),
		TurnID:    ev.TurnID,
		Timestamp: ev.Timestamp,
		Payload:   raw,
	})
}

func (s *StudioService) withCtrl(fn func(*wbui.StudioController)) {
	s.mu.Lock()
	c := s.ctrl
	s.mu.Unlock()
	if c != nil {
		fn(c)
	}
}

func findOrCreateAssistantMsg(st *wbui.StudioState, threadID, turnID string) *wbui.ChatMessage {
	list := st.MessagesByThread[threadID]
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].Role == "assistant" && (turnID == "" || list[i].TurnID == turnID) {
			return list[i]
		}
	}
	m := &wbui.ChatMessage{
		TurnID: turnID,
		Role:   "assistant",
	}
	st.MessagesByThread[threadID] = append(list, m)
	return m
}
