package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"embermesh/internal/gateway"
	"embermesh/internal/quota"
	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/bridge"
	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/highlight"
	"embermesh/internal/workbench/procutil"
	"embermesh/internal/workbench/store"
	wbui "embermesh/internal/workbench/ui"
	"embermesh/internal/workbench/worktree"
)

// StudioService orchestrates the pure-Go EmberMesh Studio runtime:
// Bridge (Attach-or-Embed) + Local Store + Harness Drivers + Turn Attribution Aggregator +
// Git Worktree/Diff/Watcher + Pure-Go GPU Terminal + UI Hooks.
type StudioService struct {
	br      bridge.Bridge
	st      *store.Store
	dataDir string
	drivers map[harness.HarnessKind]harness.Driver
	attr    *harness.TurnAttributionAggregator
	diff    *wbui.DiffPanelState
	term    *wbui.TerminalPanelState
	ctx     context.Context
	cancel  context.CancelFunc

	mu               sync.Mutex
	ctrl             *wbui.StudioController
	sessions         map[string]harness.SessionHandle // threadID -> live handle
	starting         map[string]chan struct{}         // threadID -> in-flight StartSession barrier
	turnSeq          map[string]uint64                // threadID -> monotonic turn generation
	turnRunning      map[string]bool                  // threadID -> turn currently in progress
	turnCancels      map[string]context.CancelFunc    // threadID -> active sendPrompt/ensureSession cancel
	interruptTimeout time.Duration
	titleInFlight    sync.Map
	watcher          *worktree.DirWatcher
	watchDir         string
	unsubBridge      func()
}

// NewStudioService wires the bridge, local store, built-in harness drivers, worktree/diff/terminal engines,
// and attribution aggregator.
func NewStudioService(br bridge.Bridge, st *store.Store) *StudioService {
	procutil.EnsureSelfFallbackJob()
	ctx, cancel := context.WithCancel(context.Background())

	dataDir := ""
	if st != nil {
		dataDir = st.RootDir()
	}

	svc := &StudioService{
		br:      br,
		st:      st,
		dataDir: dataDir,
		ctx:     ctx,
		cancel:  cancel,
		drivers: map[harness.HarnessKind]harness.Driver{
			harness.KindClaudeCode:  harness.NewClaudeDriver(),
			harness.KindCodex:       harness.NewCodexDriver(),
			harness.KindAntigravity: harness.NewAntigravityDriver(),
		},
		diff:             wbui.NewDiffPanelState(),
		sessions:         make(map[string]harness.SessionHandle),
		starting:         make(map[string]chan struct{}),
		turnSeq:          make(map[string]uint64),
		turnRunning:      make(map[string]bool),
		turnCancels:      make(map[string]context.CancelFunc),
		interruptTimeout: 1500 * time.Millisecond,
	}

	// Wire Phase 4 single-hunk revert (--reverse --check) and quick git actions onto the Diff panel.
	svc.diff.OnRevertHunk = func(workDir, relPath string, hunkIndex int) error {
		return worktree.RevertWorkingHunk(svc.ctx, workDir, relPath, hunkIndex)
	}
	svc.diff.OnRevertHunkByLines = func(workDir, relPath string, rightStart, rightEnd int) error {
		return worktree.RevertWorkingHunkByLines(svc.ctx, workDir, relPath, rightStart, rightEnd)
	}
	svc.diff.OnQuickGit = func(action, workDir, baseBranch, commitMsg string) error {
		switch action {
		case "commit":
			return worktree.QuickGitCommit(svc.ctx, workDir, commitMsg)
		case "merge":
			if svc.st == nil {
				return errors.New("store unavailable")
			}
			for _, th := range svc.st.ListThreads("") {
				if th.WorkDir == workDir {
					if proj, ok := svc.st.GetProject(th.ProjectID); ok {
						return worktree.QuickGitMergeBack(svc.ctx, proj.Path, th.WorkBranch, baseBranch)
					}
				}
			}
			return errors.New("未找到对应主仓库")
		default:
			return fmt.Errorf("unsupported git action: %s", action)
		}
	}

	svc.term = wbui.NewTerminalPanelState(
		func() string {
			if svc.br != nil {
				return svc.br.GatewayBaseURL()
			}
			return "http://127.0.0.1:17890"
		},
		func() {
			svc.withCtrl(func(c *wbui.StudioController) {
				c.PostLatestStream(func() {})
			})
		},
	)

	svc.attr = harness.NewTurnAttributionAggregator(func(sessionID string, attr harness.TurnAttribution) {
		svc.pushLiveAttribution(sessionID, attr)
	})

	if br != nil {
		svc.unsubBridge = br.Subscribe(bridge.EventCallbacks{
			OnOutboundStart: func(ev quota.OutboundStartEvent) {
				svc.attr.OnOutboundStart(ev.SessionID, ev.Source)
			},
			OnOutboundDone: func(rec quota.OutboundRecord) {
				svc.attr.OnOutboundDone(rec)
			},
			OnFailover: func(ev quota.FailoverEvent) {
				svc.attr.OnFailover(ev)
			},
		})
	}

	// Hydrate persisted session routes into the gateway so restored threads (including built-in terminal)
	// authenticate cleanly on startup before the first chat prompt is sent.
	if br != nil && st != nil {
		for _, th := range st.ListThreads("") {
			_ = svc.registerThreadSessionRoute(th)
		}
	}

	// Drain any previously locked worktree directories queued in pending_cleanup.
	if st != nil {
		go worktree.DrainPendingCleanup(ctx, st)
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
	if ctrl != nil {
		if th := ctrl.ActiveThreadMeta(); th != nil {
			s.onThreadSelected(th)
		}
	}
}

// Hooks returns the StudioHooks table wired into wbui.NewStudioController.
func (s *StudioService) Hooks() wbui.StudioHooks {
	return wbui.StudioHooks{
		ListBranches: func(projectPath string) []string {
			return worktree.ListBranches(s.ctx, projectPath)
		},
		CreateOrImportProject: worktree.CreateOrImportProject,
		DetectAgents:          s.detectAgents,
		HighlightCode:         highlight.MarkdownHighlighter(),
		MaterializeAndSend:    s.materializeAndSend,
		SendPrompt:            s.sendPrompt,
		SwitchModel:           s.switchModel,
		RespondPermission:     s.respondPermission,
		InterruptThread:       s.interruptThread,
		DeleteThreadWorkspace: s.deleteThreadWorkspace,
		ForkThread:            s.forkThread,
		OpenInIDE: func(workDir string) error {
			return worktree.OpenInEditor("", workDir, "", 0)
		},
		OnThreadSelected: s.onThreadSelected,
		RenderDiffPane: func(pal emui.EmberPalette, th *store.ThreadMeta) {
			s.diff.Render(pal, th, func() {
				s.withCtrl(func(c *wbui.StudioController) {
					c.PostLatestStream(func() {})
				})
			})
		},
		RenderTerminalPane: func(pal emui.EmberPalette, th *store.ThreadMeta) {
			s.term.Render(pal, th, func() {
				s.withCtrl(func(c *wbui.StudioController) {
					c.State().TerminalOpen = false
				})
			})
		},
	}
}

// DiffPanel returns the DiffPanelState for attaching Phase 4 hunk-revert and git callbacks.
func (s *StudioService) DiffPanel() *wbui.DiffPanelState {
	return s.diff
}

func (s *StudioService) detectAgents() map[string]harness.BinaryStatus {
	kinds := []harness.HarnessKind{
		harness.KindClaudeCode,
		harness.KindCodex,
		harness.KindAntigravity,
	}
	s.mu.Lock()
	drvs := make(map[harness.HarnessKind]harness.Driver, len(kinds))
	for _, k := range kinds {
		if d := s.drivers[k]; d != nil {
			drvs[k] = d
		}
	}
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(s.ctx, 3*time.Second)
	defer cancel()

	out := make(map[string]harness.BinaryStatus, len(kinds))
	var outMu sync.Mutex
	var wg sync.WaitGroup
	for _, k := range kinds {
		kind := k
		drv := drvs[kind]
		if drv == nil {
			outMu.Lock()
			out[string(kind)] = harness.BinaryStatus{Kind: kind, Available: false}
			outMu.Unlock()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			st := drv.Detect(ctx)
			if st.Kind == "" {
				st.Kind = kind
			}
			outMu.Lock()
			out[string(kind)] = st
			outMu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

// Close shuts down all running agent subprocess trees, watchers, PTYs, and unsubscribes from bridge events.
func (s *StudioService) Close() {
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Lock()
	unsub := s.unsubBridge
	s.unsubBridge = nil
	watcher := s.watcher
	s.watcher = nil
	s.watchDir = ""
	handles := make([]harness.SessionHandle, 0, len(s.sessions))
	for k, h := range s.sessions {
		handles = append(handles, h)
		delete(s.sessions, k)
	}
	for k, cancelFn := range s.turnCancels {
		cancelFn()
		delete(s.turnCancels, k)
	}
	clear(s.turnRunning)
	s.mu.Unlock()

	if unsub != nil {
		unsub()
	}
	if watcher != nil {
		_ = watcher.Close()
	}
	if s.term != nil {
		s.term.CloseAll()
	}
	for _, h := range handles {
		_ = h.Close()
	}
}

func (s *StudioService) onThreadSelected(th *store.ThreadMeta) {
	s.diff.SetThread(th, func() {
		s.withCtrl(func(c *wbui.StudioController) {
			c.PostLatestStream(func() {})
		})
	})

	nextDir := ""
	if th != nil {
		nextDir = th.WorkDir
	}
	s.mu.Lock()
	if s.watchDir == nextDir {
		s.mu.Unlock()
		return
	}
	old := s.watcher
	s.watcher = nil
	s.watchDir = nextDir
	s.mu.Unlock()

	if old != nil {
		_ = old.Close()
	}
	if nextDir == "" {
		return
	}
	w, err := worktree.StartDirWatcher(nextDir, 250*time.Millisecond, func() {
		s.diff.RefreshAsync(func() {
			s.withCtrl(func(c *wbui.StudioController) {
				c.PostLatestStream(func() {})
			})
		})
	})
	if err == nil {
		s.mu.Lock()
		if s.watchDir == nextDir {
			s.watcher = w
		} else {
			_ = w.Close()
		}
		s.mu.Unlock()
	}
}

func (s *StudioService) deleteThreadWorkspace(th store.ThreadMeta) error {
	_ = s.closeThreadSession(th.ID)
	if s.term != nil {
		s.term.CloseThread(th.ID)
	}
	if s.st != nil && strings.TrimSpace(th.SessionID) != "" {
		_ = os.RemoveAll(harness.AntigravitySessionDir(s.st.RuntimeDir(), th.SessionID))
	}
	if th.WorkspaceMode != store.WorkspaceModeWorktree || th.WorkDir == "" || s.st == nil {
		return nil
	}
	proj, ok := s.st.GetProject(th.ProjectID)
	if !ok || proj.Path == "" || th.WorkDir == proj.Path {
		return nil
	}
	if err := worktree.RemoveWorktree(s.ctx, proj.Path, th.WorkDir, true); err != nil {
		// Windows handle lock resilience: queue into pending_cleanup instead of blocking deletion.
		_ = s.st.AddPendingCleanup(store.PendingCleanupEntry{
			RepoRoot:     proj.Path,
			WorktreeDir:  th.WorkDir,
			WorkBranch:   th.WorkBranch,
			LastErrorMsg: err.Error(),
		})
	}
	return nil
}

func (s *StudioService) registerThreadSessionRoute(th store.ThreadMeta) error {
	if s.br == nil || th.SessionID == "" {
		return nil
	}
	_, err := s.br.SetSessionRoute(gateway.SessionRoutePolicy{
		SessionID:    th.SessionID,
		Scope:        gateway.SessionRouteScope(th.RouteScope),
		TargetNodeID: th.TargetNodeID,
		Label:        th.Title,
		SessionToken: th.SessionToken,
	})
	return err
}

func (s *StudioService) forkThread(src store.ThreadMeta) (*store.ThreadMeta, error) {
	if s.st == nil {
		return nil, errors.New("studio store unavailable")
	}
	title := strings.TrimSpace(src.Title)
	if title == "" {
		title = "新对话"
	}
	title += " (Fork)"

	workDir := src.WorkDir
	workBranch := src.WorkBranch
	mode := src.WorkspaceMode
	var createdRepoRoot, createdWorkDir string
	if mode == store.WorkspaceModeWorktree && strings.TrimSpace(src.ProjectID) != "" {
		if proj, ok := s.st.GetProject(src.ProjectID); ok {
			base := src.WorkBranch
			if base == "" {
				base = src.BaseBranch
			}
			prefs := s.st.Preferences()
			newDir, newBr, err := worktree.MaterializeWorkspace(
				s.ctx, proj, store.NewID("thr"), title, base, store.WorkspaceModeWorktree, prefs.DefaultWorktreeRoot, s.dataDir,
			)
			if err != nil {
				return nil, fmt.Errorf("创建分叉 Worktree 失败: %w", err)
			}
			workDir = newDir
			workBranch = newBr
			createdRepoRoot = proj.Path
			createdWorkDir = newDir
		}
	}

	forked, err := s.st.ForkThread(src.ID, title, workDir, workBranch, mode)
	if err != nil {
		if createdWorkDir != "" {
			_ = worktree.RemoveWorktree(s.ctx, createdRepoRoot, createdWorkDir, true)
		}
		return nil, err
	}
	_ = s.registerThreadSessionRoute(forked)
	return &forked, nil
}

func (s *StudioService) materializeAndSend(agentKind string, draft wbui.DraftChatState, text string, attachments []harness.Attachment) (*store.ThreadMeta, error) {
	if s.st == nil {
		return nil, errors.New("studio store unavailable")
	}

	title := cleanInitialThreadTitle(text)
	if strings.TrimSpace(text) == "" && len(attachments) > 0 {
		name := strings.TrimSpace(attachments[0].Name)
		if name == "" {
			name = filepath.Base(attachments[0].Path)
		}
		if name != "" && name != "." {
			title = cleanInitialThreadTitle("附件: " + name)
		}
	}
	threadID := store.NewID("thr")

	var workDir, workBranch string
	if strings.TrimSpace(draft.ProjectID) == "" {
		// Project-free General / Scratch chat: run in a dedicated local scratch directory.
		draft.ProjectID = ""
		draft.BaseBranch = ""
		draft.WorkspaceMode = store.WorkspaceModeDirect
		if strings.TrimSpace(s.dataDir) != "" {
			workDir = filepath.Join(s.dataDir, "studio", "scratch")
		} else if home, err := os.UserHomeDir(); err == nil && home != "" {
			workDir = home
		} else {
			workDir = os.TempDir()
		}
		if err := os.MkdirAll(workDir, 0o700); err != nil {
			return nil, fmt.Errorf("create scratch workspace: %w", err)
		}
	} else {
		proj, ok := s.st.GetProject(draft.ProjectID)
		if !ok {
			return nil, fmt.Errorf("project not found: %s", draft.ProjectID)
		}
		prefs := s.st.Preferences()
		var err error
		workDir, workBranch, err = worktree.MaterializeWorkspace(
			s.ctx, proj, threadID, title, draft.BaseBranch, draft.WorkspaceMode, prefs.DefaultWorktreeRoot, s.dataDir,
		)
		if err != nil {
			return nil, err
		}
	}

	th, err := s.st.UpsertThread(store.ThreadMeta{
		ID:             threadID,
		ProjectID:      draft.ProjectID,
		AgentKind:      agentKind,
		Title:          title,
		TitleSource:    "placeholder",
		BaseBranch:     draft.BaseBranch,
		WorkBranch:     workBranch,
		WorkDir:        workDir,
		WorkspaceMode:  draft.WorkspaceMode,
		Model:          draft.Model,
		Effort:         draft.Effort,
		PermissionMode: draft.PermissionMode,
		RouteScope:     draft.RouteScope,
		TargetNodeID:   draft.TargetNodeID,
	})
	if err != nil {
		return nil, err
	}
	_ = s.registerThreadSessionRoute(th)

	s.onThreadSelected(&th)
	// Publish the user's message bubble and switch to the materialized thread BEFORE
	// starting/streaming the agent turn so the user message is guaranteed to render above
	// the assistant's reply (and gives instant visual feedback while the model thinks).
	thCopy := th
	attCopy := append([]harness.Attachment(nil), attachments...)
	userTurnID := store.NewID("turn")
	s.withCtrl(func(c *wbui.StudioController) {
		c.PostUI(func() {
			c.RefreshStoreData()
			c.State().ActiveThreadID = thCopy.ID
			c.State().LoadedThreads[thCopy.ID] = true
			c.State().RunningThreads[thCopy.ID] = true
			c.State().MessagesByThread[thCopy.ID] = append(c.State().MessagesByThread[thCopy.ID], &wbui.ChatMessage{
				TurnID:      userTurnID,
				Role:        "user",
				Text:        text,
				Attachments: attCopy,
			})
		})
	})

	if strings.TrimSpace(text) != "" {
		s.maybeAutoSummarizeTitle(thCopy, text, "", 2500*time.Millisecond)
	}
	if err := s.sendPrompt(th, text, attachments); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			_ = s.st.DeleteThread(th.ID)
			_ = s.deleteThreadWorkspace(th)
			if s.br != nil && th.SessionID != "" {
				_ = s.br.DeleteSessionRoute(th.SessionID)
			}
			s.withCtrl(func(c *wbui.StudioController) {
				c.PostUI(func() {
					delete(c.State().RunningThreads, thCopy.ID)
					delete(c.State().InterruptingThreads, thCopy.ID)
					delete(c.State().MessagesByThread, thCopy.ID)
					if c.State().ActiveThreadID == thCopy.ID {
						c.State().ActiveThreadID = ""
					}
					c.RefreshStoreData()
				})
			})
			return nil, err
		}
		s.withCtrl(func(c *wbui.StudioController) {
			c.PostUI(func() {
				c.State().RunningThreads[thCopy.ID] = false
				delete(c.State().InterruptingThreads, thCopy.ID)
			})
		})
		if errors.Is(err, context.Canceled) {
			return &th, nil
		}
		return &th, err
	}
	return &th, nil
}

func (s *StudioService) ensureSession(ctx context.Context, th store.ThreadMeta) (harness.SessionHandle, error) {
	var drv harness.Driver
	for {
		s.mu.Lock()
		if s.ctx.Err() != nil {
			s.mu.Unlock()
			return nil, s.ctx.Err()
		}
		if existing, ok := s.sessions[th.ID]; ok {
			s.mu.Unlock()
			return existing, nil
		}
		if waitCh, busy := s.starting[th.ID]; busy {
			s.mu.Unlock()
			select {
			case <-waitCh:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-s.ctx.Done():
				return nil, s.ctx.Err()
			}
		}
		drv = s.drivers[harness.HarnessKind(th.AgentKind)]
		doneCh := make(chan struct{})
		s.starting[th.ID] = doneCh
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			if s.starting[th.ID] == doneCh {
				delete(s.starting, th.ID)
			}
			s.mu.Unlock()
			close(doneCh)
		}()
		break
	}

	// Dynamically resolve user-registered custom ACP agents ("acp:<id>").
	if drv == nil && strings.HasPrefix(th.AgentKind, "acp:") && s.st != nil {
		acpID := strings.TrimPrefix(th.AgentKind, "acp:")
		for _, ag := range s.st.ListCustomAgents() {
			if ag.ID == acpID {
				drv = harness.NewCustomACPDriver(ag.Command, ag.Args, ag.Env)
				break
			}
		}
	}

	if drv == nil {
		return nil, fmt.Errorf("agent harness %q is not registered yet", th.AgentKind)
	}

	// Register mutable /_s/<sid> session route policy with the local gateway BEFORE spawning subprocess.
	if err := s.registerThreadSessionRoute(th); err != nil {
		return nil, fmt.Errorf("register session route: %w", err)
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
		Effort:         th.Effort,
		PermissionMode: harness.PermissionMode(th.PermissionMode),
		ResumeNativeID: th.NativeSessionID,
		RuntimeDir:     runtimeDir,
	})
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		_ = handle.Close()
		return nil, s.ctx.Err()
	}
	if ctx.Err() != nil {
		s.mu.Unlock()
		_ = handle.Close()
		return nil, ctx.Err()
	}
	if s.st != nil {
		if _, ok := s.st.GetThread(th.ID); !ok {
			s.mu.Unlock()
			_ = handle.Close()
			if s.br != nil && th.SessionID != "" {
				_ = s.br.DeleteSessionRoute(th.SessionID)
			}
			return nil, fmt.Errorf("thread %s was deleted while starting session", th.ID)
		}
	}
	s.sessions[th.ID] = handle
	s.mu.Unlock()

	go s.consumeSessionEvents(th, handle)
	return handle, nil
}

func (s *StudioService) sendPrompt(th store.ThreadMeta, text string, attachments []harness.Attachment) error {
	if s.st != nil {
		if latest, ok := s.st.GetThread(th.ID); ok {
			th = latest
		}
	}
	promptCtx, cancelPrompt := context.WithTimeout(s.ctx, 20*time.Second)

	s.mu.Lock()
	if prev := s.turnCancels[th.ID]; prev != nil {
		prev()
	}
	seq := s.turnSeq[th.ID] + 1
	s.turnSeq[th.ID] = seq
	s.turnRunning[th.ID] = true
	s.turnCancels[th.ID] = cancelPrompt
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		if s.turnSeq[th.ID] == seq {
			delete(s.turnCancels, th.ID)
		}
		s.mu.Unlock()
		cancelPrompt()
	}()

	clearRunningOnErr := func() {
		s.mu.Lock()
		if s.turnSeq[th.ID] == seq {
			delete(s.turnRunning, th.ID)
		}
		s.mu.Unlock()
	}

	handle, err := s.ensureSession(promptCtx, th)
	if err != nil {
		clearRunningOnErr()
		return err
	}
	turnID := store.NewID("turn")
	s.attr.BeginTurn(th.SessionID, turnID)
	s.appendStoredPayload(th.ID, "user_message", turnID, 0, time.Now().Unix(), wbui.StoredUserMessage{
		Text:        text,
		Attachments: attachments,
	})

	if err := handle.SendPrompt(promptCtx, harness.PromptInput{
		TurnID:         turnID,
		Text:           text,
		Model:          th.Model,
		Effort:         th.Effort,
		PermissionMode: harness.PermissionMode(th.PermissionMode),
		Attachments:    attachments,
	}); err != nil {
		clearRunningOnErr()
		return err
	}
	return nil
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
	// 1. Immediately abort any in-flight non-terminal agent HTTP/SSE stream at the gateway.
	if s.st != nil && s.br != nil {
		if th, ok := s.st.GetThread(threadID); ok && th.SessionID != "" {
			s.br.CancelSessionStreams(th.SessionID)
		}
	}

	// 2. Cancel any in-flight StartSession/SendPrompt handshake immediately.
	s.mu.Lock()
	handle := s.sessions[threadID]
	cancelPrompt := s.turnCancels[threadID]
	delete(s.turnCancels, threadID)
	seq := s.turnSeq[threadID]
	timeout := s.interruptTimeout
	if handle == nil {
		delete(s.turnRunning, threadID)
	}
	s.mu.Unlock()

	if cancelPrompt != nil {
		cancelPrompt()
	}
	if handle == nil {
		s.finalizeInterruptedUI(threadID, "已中断")
		return nil
	}

	if timeout <= 0 {
		timeout = 1500 * time.Millisecond
	}
	intCtx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()

	// 3. Send native Interrupt and arm a 1.5s watchdog fallback to kill stuck process trees.
	err := handle.Interrupt(intCtx)
	if err != nil {
		s.forceStopTurn(threadID, seq)
		return err
	}

	go func() {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case <-timer.C:
			s.forceStopTurn(threadID, seq)
		case <-s.ctx.Done():
		}
	}()
	return nil
}

func (s *StudioService) forceStopTurn(threadID string, seq uint64) {
	s.mu.Lock()
	if s.turnSeq[threadID] != seq || !s.turnRunning[threadID] {
		s.mu.Unlock()
		return
	}
	delete(s.turnRunning, threadID)
	delete(s.turnCancels, threadID)
	s.mu.Unlock()

	_ = s.closeThreadSession(threadID)
	s.finalizeInterruptedUI(threadID, "已中断")
}

func (s *StudioService) finalizeInterruptedUI(threadID, banner string) {
	nowStop := time.Now()
	s.withCtrl(func(c *wbui.StudioController) {
		c.PostUI(func() {
			c.State().RunningThreads[threadID] = false
			delete(c.State().InterruptingThreads, threadID)
			list := c.State().MessagesByThread[threadID]
			if n := len(list); n > 0 && list[n-1].Role == "user" && banner != "" {
				c.State().MessagesByThread[threadID] = append(list, &wbui.ChatMessage{
					Role:       "assistant",
					ExitBanner: banner,
				})
				return
			}
			for i := len(list) - 1; i >= 0; i-- {
				if list[i].Role == "assistant" {
					if list[i].Streaming {
						list[i].FinalizeSegments(nowStop)
						if list[i].ExitBanner == "" && banner != "" {
							list[i].ExitBanner = banner
						}
					}
					break
				}
			}
		})
	})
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
	var activeUserText string
	var turnStartedAt time.Time
	var sawRedactedThink bool
	var thinkDurationMs int64
	var turnBuf wbui.ChatMessage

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
			s.mu.Lock()
			s.turnRunning[th.ID] = true
			s.mu.Unlock()
			activeTurnID = ev.TurnID
			activeUserText = ev.UserText
			turnStartedAt = time.Now()
			sawRedactedThink = false
			thinkDurationMs = 0
			partialText.Reset()
			partialThink.Reset()
			turnBuf = wbui.ChatMessage{TurnID: ev.TurnID, Role: "assistant", Streaming: true, StartedAt: turnStartedAt}
			s.appendStoredEvent(th.ID, ev)
			s.withCtrl(func(c *wbui.StudioController) {
				c.PostUI(func() {
					c.State().RunningThreads[th.ID] = true
					delete(c.State().InterruptingThreads, th.ID)
					c.State().MessagesByThread[th.ID] = append(c.State().MessagesByThread[th.ID], &wbui.ChatMessage{
						TurnID:    ev.TurnID,
						Role:      "assistant",
						Streaming: true,
						StartedAt: time.Now(),
					})
				})
			})

		case harness.EventThinkingDelta:
			if ev.ThinkingKind == "redacted" {
				sawRedactedThink = true
			}
			partialThink.WriteString(ev.Delta)
			nowEv := time.Now()
			segIdx, created := turnBuf.AppendThinkingDelta(ev.ThinkingKind, ev.Delta, nowEv)
			seg := turnBuf.Segments[segIdx]
			var prevSeg *wbui.TurnSegment
			if created && segIdx > 0 {
				p := turnBuf.Segments[segIdx-1]
				if p.Kind == wbui.SegmentThinking || p.Kind == wbui.SegmentText {
					prevSeg = &p
				}
			}
			evCopy := ev
			s.withCtrl(func(c *wbui.StudioController) {
				apply := func() {
					msg := findOrCreateAssistantMsg(c.State(), th.ID, evCopy.TurnID)
					if prevSeg != nil {
						msg.SetSegmentContent(segIdx-1, prevSeg.Kind, prevSeg.ThinkingKind, prevSeg.Text, nowEv)
					}
					msg.SetSegmentContent(segIdx, wbui.SegmentThinking, seg.ThinkingKind, seg.Text, nowEv)
				}
				if created {
					c.PostUI(apply)
				} else {
					c.PostLatestStream(apply)
				}
			})

		case harness.EventTextDelta:
			if partialText.Len() == 0 && ev.Delta != "" && thinkDurationMs == 0 && !turnStartedAt.IsZero() && (partialThink.Len() > 0 || sawRedactedThink) {
				thinkDurationMs = time.Since(turnStartedAt).Milliseconds()
			}
			partialText.WriteString(ev.Delta)
			nowEv := time.Now()
			segIdx, created := turnBuf.AppendTextDelta(ev.Delta, nowEv)
			if time.Since(lastCheckpoint) >= 2*time.Second && s.st != nil && activeTurnID != "" {
				lastCheckpoint = time.Now()
				raw, _ := json.Marshal(map[string]any{
					"segments": turnBuf.SnapshotSegments(),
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
			if segIdx < 0 {
				continue
			}
			segText := turnBuf.Segments[segIdx].Text
			var prevSeg *wbui.TurnSegment
			if created && segIdx > 0 {
				p := turnBuf.Segments[segIdx-1]
				if p.Kind == wbui.SegmentThinking || p.Kind == wbui.SegmentText {
					prevSeg = &p
				}
			}
			evCopy := ev
			s.withCtrl(func(c *wbui.StudioController) {
				apply := func() {
					msg := findOrCreateAssistantMsg(c.State(), th.ID, evCopy.TurnID)
					if prevSeg != nil {
						msg.SetSegmentContent(segIdx-1, prevSeg.Kind, prevSeg.ThinkingKind, prevSeg.Text, nowEv)
					}
					msg.SetSegmentContent(segIdx, wbui.SegmentText, "", segText, nowEv)
				}
				if created {
					c.PostUI(apply)
				} else {
					c.PostLatestStream(apply)
				}
			})

		case harness.EventToolUseStart:
			s.appendStoredEvent(th.ID, ev)
			evCopy := ev
			nowTool := time.Now()
			prevIdx := len(turnBuf.Segments) - 1
			var prevSeg *wbui.TurnSegment
			if prevIdx >= 0 && (turnBuf.Segments[prevIdx].Kind == wbui.SegmentThinking || turnBuf.Segments[prevIdx].Kind == wbui.SegmentText) {
				cp := turnBuf.Segments[prevIdx]
				prevSeg = &cp
			}
			item := wbui.ToolCardItem{
				Key:          harness.ToolCompositeKey(evCopy.AgentPath, evCopy.CallID),
				AgentPath:    evCopy.AgentPath,
				CallID:       evCopy.CallID,
				MCPServer:    evCopy.MCPServer,
				ToolKind:     evCopy.ToolKind,
				ToolName:     evCopy.ToolName,
				InputSummary: evCopy.InputSummary,
				RawInput:     evCopy.RawInput,
				StartedAt:    nowTool,
			}
			turnBuf.UpsertToolStart(item, nowTool)
			s.withCtrl(func(c *wbui.StudioController) {
				c.PostUI(func() {
					msg := findOrCreateAssistantMsg(c.State(), th.ID, evCopy.TurnID)
					if prevSeg != nil {
						msg.SetSegmentContent(prevIdx, prevSeg.Kind, prevSeg.ThinkingKind, prevSeg.Text, nowTool)
					}
					msg.UpsertToolStart(item, nowTool)
				})
			})

		case harness.EventToolResult:
			s.appendStoredEvent(th.ID, ev)
			evCopy := ev
			nowRes := time.Now()
			key := harness.ToolCompositeKey(evCopy.AgentPath, evCopy.CallID)
			turnBuf.CompleteToolResult(key, evCopy.IsError, evCopy.OutputPreview, evCopy.DurationMs, nowRes)
			s.withCtrl(func(c *wbui.StudioController) {
				c.PostUI(func() {
					msg := findOrCreateAssistantMsg(c.State(), th.ID, evCopy.TurnID)
					msg.CompleteToolResult(key, evCopy.IsError, evCopy.OutputPreview, evCopy.DurationMs, nowRes)
				})
			})

		case harness.EventPermissionRequest:
			evCopy := ev
			nowPerm := time.Now()
			s.withCtrl(func(c *wbui.StudioController) {
				c.PostUI(func() {
					msg := findOrCreateAssistantMsg(c.State(), th.ID, evCopy.TurnID)
					msg.CollapseOpenThinking(nowPerm)
					if !msg.ThinkingUserToggled {
						msg.ThinkingExpanded = false
					}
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

		case harness.EventTitleUpdated:
			if strings.TrimSpace(ev.Title) != "" {
				s.applyThreadTitle(th.ID, ev.Title, "native")
			}

		case harness.EventTurnComplete:
			s.mu.Lock()
			delete(s.turnRunning, th.ID)
			delete(s.turnCancels, th.ID)
			s.mu.Unlock()
			// Run settle barrier so late loopback SSE outbound_done events fold into final attribution.
			finalAttr := s.attr.FinalizeTurn(s.ctx, th.SessionID, ev.TurnID)
			if finalAttr != nil {
				ev.Attribution = finalAttr
			}
			nowEnd := time.Now()
			turnBuf.FinalizeSegments(nowEnd)
			finalSegs := turnBuf.SnapshotSegments()
			finalText := partialText.String()
			finalThink := partialThink.String()
			thinkKind := ""
			if sawRedactedThink {
				thinkKind = "redacted"
			} else if finalThink != "" {
				thinkKind = "text"
			}
			if thinkDurationMs == 0 && !turnStartedAt.IsZero() && (finalThink != "" || thinkKind != "") {
				thinkDurationMs = nowEnd.Sub(turnStartedAt).Milliseconds()
			}
			exitBanner := ""
			if strings.HasPrefix(ev.StopReason, "error:") {
				exitBanner = strings.TrimSpace(strings.TrimPrefix(ev.StopReason, "error:"))
			}
			s.appendStoredPayload(th.ID, "assistant_message", ev.TurnID, ev.Seq, ev.Timestamp, wbui.StoredAssistantMessage{
				Segments:           finalSegs,
				Text:               finalText,
				Thinking:           finalThink,
				ThinkingKind:       thinkKind,
				ThinkingDurationMs: thinkDurationMs,
				ModelApplied:       ev.ModelApplied,
				StopReason:         ev.StopReason,
				ExitBanner:         exitBanner,
				Attribution:        ev.Attribution,
			})
			s.appendStoredEvent(th.ID, ev)
			nowUnix := nowEnd.Unix()
			if s.st != nil {
				s.st.ClearCheckpoint(th.ID)
				_ = s.st.TouchThread(th.ID, nowUnix)
			}
			if strings.TrimSpace(activeUserText) != "" {
				s.maybeAutoSummarizeTitle(th, activeUserText, finalText, 0)
			}
			evCopy := ev
			s.withCtrl(func(c *wbui.StudioController) {
				c.PostUI(func() {
					c.State().RunningThreads[th.ID] = false
					delete(c.State().InterruptingThreads, th.ID)
					if c.State().ActiveThreadID != th.ID {
						if c.State().UnreadThreads == nil {
							c.State().UnreadThreads = make(map[string]bool)
						}
						c.State().UnreadThreads[th.ID] = true
					}
					for i := range c.State().Threads {
						if c.State().Threads[i].ID == th.ID {
							c.State().Threads[i].UpdatedAtUnix = nowUnix
							break
						}
					}
					msg := findOrCreateAssistantMsg(c.State(), th.ID, evCopy.TurnID)
					for idx, seg := range finalSegs {
						if seg.Kind == wbui.SegmentThinking || seg.Kind == wbui.SegmentText {
							msg.SetSegmentContent(idx, seg.Kind, seg.ThinkingKind, seg.Text, nowEnd)
						}
					}
					msg.FinalizeSegments(nowEnd)
					if len(msg.Segments) == 0 {
						if finalText != "" {
							msg.Text = finalText
						}
						if finalThink != "" && msg.ThinkingKind != "redacted" {
							msg.ThinkingKind = "text"
							msg.Thinking = finalThink
						}
						if msg.ThinkingDurationMs == 0 && !msg.StartedAt.IsZero() && (msg.Thinking != "" || msg.ThinkingKind != "") {
							msg.ThinkingDurationMs = nowEnd.Sub(msg.StartedAt).Milliseconds()
						}
						if !msg.ThinkingUserToggled {
							msg.ThinkingExpanded = false
						}
					}
					if evCopy.ModelApplied != "" {
						msg.ModelApplied = evCopy.ModelApplied
					}
					if strings.HasPrefix(evCopy.StopReason, "error:") {
						msg.ExitBanner = strings.TrimSpace(strings.TrimPrefix(evCopy.StopReason, "error:"))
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
			s.mu.Lock()
			wasManaged := s.sessions[th.ID] == handle
			if wasManaged {
				delete(s.sessions, th.ID)
				delete(s.turnRunning, th.ID)
				delete(s.turnCancels, th.ID)
			}
			s.mu.Unlock()
			if !wasManaged {
				// Intentionally closed/replaced session (e.g. watchdog interrupt or workspace delete).
				continue
			}
			s.appendStoredEvent(th.ID, ev)
			evCopy := ev
			turnCopy := activeTurnID
			nowExit := time.Now()
			s.withCtrl(func(c *wbui.StudioController) {
				c.PostUI(func() {
					c.State().RunningThreads[th.ID] = false
					delete(c.State().InterruptingThreads, th.ID)
					if turnCopy != "" {
						msg := findOrCreateAssistantMsg(c.State(), th.ID, turnCopy)
						msg.FinalizeSegments(nowExit)
						if evCopy.ExitCode != nil && *evCopy.ExitCode != 0 && msg.ExitBanner == "" {
							msg.ExitBanner = fmt.Sprintf("Agent 进程异常退出 (exit=%d): %s", *evCopy.ExitCode, evCopy.Reason)
						}
					} else if evCopy.ExitCode != nil && *evCopy.ExitCode != 0 {
						msg := findOrCreateAssistantMsg(c.State(), th.ID, "")
						msg.Streaming = false
						if msg.ExitBanner == "" {
							msg.ExitBanner = fmt.Sprintf("Agent 进程异常退出 (exit=%d): %s", *evCopy.ExitCode, evCopy.Reason)
						}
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
	s.appendStoredPayload(threadID, string(ev.Type), ev.TurnID, ev.Seq, ev.Timestamp, ev)
}

func (s *StudioService) appendStoredPayload(threadID, typ, turnID string, seq uint64, ts int64, payload any) {
	if s.st == nil {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	if ts <= 0 {
		ts = time.Now().Unix()
	}
	_ = s.st.AppendEvent(threadID, store.StoredEvent{
		Seq:       seq,
		Type:      typ,
		TurnID:    turnID,
		Timestamp: ts,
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
