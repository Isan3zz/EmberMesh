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
	"embermesh/internal/workbench/bridge"
	"embermesh/internal/workbench/domain"
	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/procutil"
	"embermesh/internal/workbench/store"
	"embermesh/internal/workbench/worktree"
)

// StudioService orchestrates the pure-Go EmberMesh Studio runtime:
// Bridge (in-process kernel) + Local Store + Harness Drivers + Turn Attribution Aggregator +
// Git Worktree/Watcher. UI shells attach through domain.StudioUISink and invoke domain.StudioBackend.
type StudioService struct {
	br      bridge.Bridge
	st      *store.Store
	dataDir string
	drivers map[harness.HarnessKind]harness.Driver
	attr    *harness.TurnAttributionAggregator
	ctx     context.Context
	cancel  context.CancelFunc

	mu               sync.Mutex
	sink             domain.StudioUISink
	sessions         map[string]harness.SessionHandle // threadID -> live handle
	starting         map[string]chan struct{}         // threadID -> in-flight StartSession barrier
	turnSeq          map[string]uint64                // threadID -> monotonic turn generation
	turnSeqByID      map[string]uint64                // turnID -> generation assigned on sendPrompt
	turnRunning      map[string]bool                  // threadID -> turn currently in progress
	turnCancels      map[string]context.CancelFunc    // threadID -> active sendPrompt/ensureSession cancel
	interruptTimeout time.Duration
	titleInFlight    sync.Map
	watcher          *worktree.DirWatcher
	watchThreadID    string
	watchDir         string
	watchBaseBranch  string
	unsubBridge      func()
}

var _ domain.StudioBackend = (*StudioService)(nil)

// NewStudioService wires the bridge, local store, built-in harness drivers, worktree cleanup,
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
		sessions:         make(map[string]harness.SessionHandle),
		starting:         make(map[string]chan struct{}),
		turnSeq:          make(map[string]uint64),
		turnSeqByID:      make(map[string]uint64),
		turnRunning:      make(map[string]bool),
		turnCancels:      make(map[string]context.CancelFunc),
		interruptTimeout: 1500 * time.Millisecond,
	}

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

func (s *StudioService) baseContext() context.Context {
	if s.ctx != nil {
		return s.ctx
	}
	return context.Background()
}

// RegisterDriver registers or overrides a Harness driver (used for Antigravity/ACP and tests).
func (s *StudioService) RegisterDriver(drv harness.Driver) {
	if drv == nil {
		return
	}
	s.mu.Lock()
	if s.drivers == nil {
		s.drivers = make(map[harness.HarnessKind]harness.Driver)
	}
	s.drivers[drv.Kind()] = drv
	s.mu.Unlock()
}

// AttachUI binds the pure-Go StudioUISink so live harness and directory watcher events update UI state.
func (s *StudioService) AttachUI(sink domain.StudioUISink) {
	s.mu.Lock()
	s.sink = sink
	s.mu.Unlock()
}

// ListBranches enumerates existing Git branches in projectPath.
func (s *StudioService) ListBranches(projectPath string) []string {
	return worktree.ListBranches(s.baseContext(), projectPath)
}

// CreateOrImportProject imports an existing directory or initializes a new project folder.
func (s *StudioService) CreateOrImportProject(isCreate bool, name, dirPath string, initGit bool, initBranch string) (store.Project, error) {
	return worktree.CreateOrImportProject(isCreate, name, dirPath, initGit, initBranch)
}

// DetectAgents probes installed built-in Agent harness CLIs concurrently.
func (s *StudioService) DetectAgents() map[string]harness.BinaryStatus {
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

	ctx, cancel := context.WithTimeout(s.baseContext(), 3*time.Second)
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

// OpenInIDE launches the detected external editor (or OS file manager) on workDir.
func (s *StudioService) OpenInIDE(workDir string) error {
	return worktree.OpenInEditor("", workDir, "", 0)
}

// RevertWorkingHunk reverts a single 0-indexed unified diff hunk in workDir.
func (s *StudioService) RevertWorkingHunk(workDir, relPath string, hunkIndex int) error {
	return worktree.RevertWorkingHunk(s.baseContext(), workDir, relPath, hunkIndex)
}

// RevertWorkingHunkByLines reverts diff hunk(s) overlapping the right-side line range [rightStart, rightEnd].
func (s *StudioService) RevertWorkingHunkByLines(workDir, relPath string, rightStart, rightEnd int) error {
	return worktree.RevertWorkingHunkByLines(s.baseContext(), workDir, relPath, rightStart, rightEnd)
}

// QuickGitCommit stages all changes in workDir and creates a commit with commitMsg.
func (s *StudioService) QuickGitCommit(workDir, commitMsg string) error {
	return worktree.QuickGitCommit(s.baseContext(), workDir, commitMsg)
}

// QuickGitMergeBack merges the thread worktree branch for workDir back into baseBranch.
func (s *StudioService) QuickGitMergeBack(workDir, baseBranch string) error {
	if s.st == nil {
		return errors.New("store unavailable")
	}
	th, ok := s.st.GetThreadByWorkDir(workDir)
	if !ok {
		return errors.New("未找到对应主仓库")
	}
	proj, ok := s.st.GetProject(th.ProjectID)
	if !ok {
		return errors.New("未找到对应主仓库")
	}
	return worktree.QuickGitMergeBack(s.baseContext(), proj.Path, th.WorkBranch, baseBranch)
}

// Close shuts down all running agent subprocess trees, watchers, UI terminals, and unsubscribes from bridge events.
func (s *StudioService) Close() {
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Lock()
	unsub := s.unsubBridge
	s.unsubBridge = nil
	watcher := s.watcher
	s.watcher = nil
	s.watchThreadID = ""
	s.watchDir = ""
	s.watchBaseBranch = ""
	sink := s.sink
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
	clear(s.turnSeqByID)
	s.mu.Unlock()

	if unsub != nil {
		unsub()
	}
	if watcher != nil {
		_ = watcher.Close()
	}
	if sink != nil {
		sink.OnTerminalCloseAll()
	}
	for _, h := range handles {
		_ = h.Close()
	}
}

// OnThreadSelected updates the active directory watcher and triggers a UI diff refresh.
func (s *StudioService) OnThreadSelected(th *store.ThreadMeta) {
	var threadID, nextDir, baseBranch string
	if th != nil {
		threadID = th.ID
		nextDir = th.WorkDir
		baseBranch = th.BaseBranch
	}
	s.withSink(func(sink domain.StudioUISink) {
		sink.OnDiffRefresh(threadID, nextDir, baseBranch)
	})

	s.mu.Lock()
	s.watchThreadID = threadID
	s.watchBaseBranch = baseBranch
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
		s.mu.Lock()
		if s.watchDir != nextDir {
			s.mu.Unlock()
			return
		}
		tid, dir, base := s.watchThreadID, s.watchDir, s.watchBaseBranch
		s.mu.Unlock()
		s.withSink(func(sink domain.StudioUISink) {
			sink.OnDiffRefresh(tid, dir, base)
		})
	})
	if err == nil {
		s.mu.Lock()
		if s.baseContext().Err() == nil && s.watchDir == nextDir {
			s.watcher = w
		} else {
			_ = w.Close()
		}
		s.mu.Unlock()
	}
}

// DeleteThreadWorkspace stops the thread session/terminal and removes any isolated worktree directory.
func (s *StudioService) DeleteThreadWorkspace(th store.ThreadMeta) error {
	_ = s.closeThreadSession(th.ID)
	s.withSink(func(sink domain.StudioUISink) {
		sink.OnTerminalCloseThread(th.ID)
	})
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
	if err := worktree.RemoveWorktree(s.baseContext(), proj.Path, th.WorkDir, true); err != nil {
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

// ForkThread duplicates an existing thread (and creates a forked worktree when in worktree mode).
func (s *StudioService) ForkThread(src store.ThreadMeta) (*store.ThreadMeta, error) {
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
				s.baseContext(), proj, store.NewID("thr"), title, base, store.WorkspaceModeWorktree, prefs.DefaultWorktreeRoot, s.dataDir,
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
			_ = worktree.RemoveWorktree(context.WithoutCancel(s.baseContext()), createdRepoRoot, createdWorkDir, true)
		}
		return nil, err
	}
	_ = s.registerThreadSessionRoute(forked)
	return &forked, nil
}

// MaterializeAndSend materializes a draft chat into a persisted thread + workspace and sends its first prompt.
func (s *StudioService) MaterializeAndSend(agentKind string, draft domain.DraftChatSpec, text string, attachments []harness.Attachment) (*store.ThreadMeta, error) {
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
	var createdRepoRoot, createdWorkDir string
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
			s.baseContext(), proj, threadID, title, draft.BaseBranch, draft.WorkspaceMode, prefs.DefaultWorktreeRoot, s.dataDir,
		)
		if err != nil {
			return nil, err
		}
		if draft.WorkspaceMode == store.WorkspaceModeWorktree && workDir != "" && workDir != proj.Path {
			createdRepoRoot = proj.Path
			createdWorkDir = workDir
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
		if createdWorkDir != "" {
			if rmErr := worktree.RemoveWorktree(context.WithoutCancel(s.baseContext()), createdRepoRoot, createdWorkDir, true); rmErr != nil {
				_ = s.st.AddPendingCleanup(store.PendingCleanupEntry{
					RepoRoot:     createdRepoRoot,
					WorktreeDir:  createdWorkDir,
					WorkBranch:   workBranch,
					LastErrorMsg: rmErr.Error(),
				})
			}
		}
		return nil, err
	}
	_ = s.registerThreadSessionRoute(th)

	s.OnThreadSelected(&th)
	// Generate one unified turnID for both the optimistic UI user bubble and the persisted/harness turn.
	turnID := store.NewID("turn")
	thCopy := th
	attCopy := append([]harness.Attachment(nil), attachments...)
	s.withSink(func(sink domain.StudioUISink) {
		sink.OnThreadMaterialized(thCopy, turnID, text, attCopy)
	})

	if strings.TrimSpace(text) != "" {
		s.maybeAutoSummarizeTitle(thCopy, text, "", 2500*time.Millisecond)
	}
	if err := s.sendPromptWithTurnID(th, turnID, text, attachments); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			_ = s.st.DeleteThread(th.ID)
			_ = s.DeleteThreadWorkspace(th)
			if s.br != nil && th.SessionID != "" {
				_ = s.br.DeleteSessionRoute(th.SessionID)
			}
			s.withSink(func(sink domain.StudioUISink) {
				sink.OnThreadInterrupted(thCopy.ID, "", time.Now())
				sink.OnStoreChanged()
			})
			return nil, err
		}
		s.withSink(func(sink domain.StudioUISink) {
			sink.OnThreadInterrupted(thCopy.ID, "", time.Now())
		})
		if errors.Is(err, context.Canceled) {
			return &th, nil
		}
		return &th, err
	}
	return &th, nil
}

func (s *StudioService) ensureSession(ctx context.Context, th store.ThreadMeta) (harness.SessionHandle, error) {
	baseCtx := s.baseContext()
	var drv harness.Driver
	for {
		s.mu.Lock()
		if baseCtx.Err() != nil {
			s.mu.Unlock()
			return nil, baseCtx.Err()
		}
		if s.sessions == nil {
			s.sessions = make(map[string]harness.SessionHandle)
		}
		if s.starting == nil {
			s.starting = make(map[string]chan struct{})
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
			case <-baseCtx.Done():
				return nil, baseCtx.Err()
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
	if baseCtx.Err() != nil {
		s.mu.Unlock()
		_ = handle.Close()
		return nil, baseCtx.Err()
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

// SendPrompt dispatches a user turn to an existing thread session.
func (s *StudioService) SendPrompt(th store.ThreadMeta, text string, attachments []harness.Attachment) error {
	return s.sendPromptWithTurnID(th, store.NewID("turn"), text, attachments)
}

func (s *StudioService) sendPromptWithTurnID(th store.ThreadMeta, turnID, text string, attachments []harness.Attachment) error {
	if s.st != nil {
		if latest, ok := s.st.GetThread(th.ID); ok {
			th = latest
		}
	}
	if turnID == "" {
		turnID = store.NewID("turn")
	}
	promptCtx, cancelPrompt := context.WithTimeout(s.baseContext(), 20*time.Second)

	s.mu.Lock()
	if s.turnSeq == nil {
		s.turnSeq = make(map[string]uint64)
	}
	if s.turnSeqByID == nil {
		s.turnSeqByID = make(map[string]uint64)
	}
	if s.turnRunning == nil {
		s.turnRunning = make(map[string]bool)
	}
	if s.turnCancels == nil {
		s.turnCancels = make(map[string]context.CancelFunc)
	}
	if prev := s.turnCancels[th.ID]; prev != nil {
		prev()
	}
	seq := s.turnSeq[th.ID] + 1
	s.turnSeq[th.ID] = seq
	s.turnSeqByID[turnID] = seq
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
		delete(s.turnSeqByID, turnID)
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
	if s.attr != nil {
		s.attr.BeginTurn(th.SessionID, turnID)
	}
	s.appendStoredPayload(th.ID, "user_message", turnID, 0, time.Now().Unix(), domain.StoredUserMessage{
		SchemaVersion: 1,
		Text:          text,
		Attachments:   attachments,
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

// SwitchModel requests a live model change on an active harness session.
func (s *StudioService) SwitchModel(th store.ThreadMeta, model string) error {
	s.mu.Lock()
	handle := s.sessions[th.ID]
	s.mu.Unlock()
	if handle == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(s.baseContext(), 5*time.Second)
	defer cancel()
	return handle.SetModel(ctx, model)
}

// RespondPermission delivers a user's tool-approval decision to an active harness session.
func (s *StudioService) RespondPermission(threadID, requestID string, allow, remember bool) error {
	s.mu.Lock()
	handle := s.sessions[threadID]
	s.mu.Unlock()
	if handle == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(s.baseContext(), 5*time.Second)
	defer cancel()
	return handle.RespondPermission(ctx, harness.PermissionDecision{
		RequestID: requestID,
		Allow:     allow,
		Remember:  remember,
	})
}

// InterruptThread cancels active gateway streams, interrupts the harness, and arms a force-close watchdog.
func (s *StudioService) InterruptThread(threadID string) error {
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
	baseCtx := s.baseContext()
	intCtx, cancel := context.WithTimeout(baseCtx, timeout)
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
		case <-baseCtx.Done():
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
	s.withSink(func(sink domain.StudioUISink) {
		sink.OnThreadInterrupted(threadID, banner, nowStop)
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
	consumer := &turnConsumer{
		svc:            s,
		th:             th,
		handle:         handle,
		lastCheckpoint: time.Now(),
	}
	consumer.run()
}

type turnConsumer struct {
	svc              *StudioService
	th               store.ThreadMeta
	handle           harness.SessionHandle
	lastCheckpoint   time.Time
	partialText      strings.Builder
	partialThink     strings.Builder
	activeTurnID     string
	activeUserText   string
	activeTurnSeq    uint64
	turnStartedAt    time.Time
	sawRedactedThink bool
	thinkDurationMs  int64
	acc              domain.TurnAccumulator
}

func (c *turnConsumer) run() {
	for ev := range c.handle.Events() {
		switch ev.Type {
		case harness.EventSessionReady:
			c.handleSessionReady(ev)
		case harness.EventTurnStart:
			c.handleTurnStart(ev)
		case harness.EventThinkingDelta:
			c.handleThinkingDelta(ev)
		case harness.EventTextDelta:
			c.handleTextDelta(ev)
		case harness.EventToolUseStart:
			c.handleToolUseStart(ev)
		case harness.EventToolResult:
			c.handleToolResult(ev)
		case harness.EventPermissionRequest:
			c.handlePermissionRequest(ev)
		case harness.EventPermissionCancelled:
			c.handlePermissionCancelled(ev)
		case harness.EventTitleUpdated:
			c.handleTitleUpdated(ev)
		case harness.EventTurnComplete:
			c.handleTurnComplete(ev)
		case harness.EventExited:
			c.handleExited(ev)
		}
	}
}

func (c *turnConsumer) precedingContentSegment(idx int) (int, *domain.TurnSegment) {
	if idx < 0 || idx >= len(c.acc.Segments) {
		return -1, nil
	}
	p := c.acc.Segments[idx]
	if p.Kind != domain.SegmentThinking && p.Kind != domain.SegmentText {
		return -1, nil
	}
	cloned := p.Clone()
	return idx, &cloned
}

func (c *turnConsumer) handleSessionReady(ev harness.AgentEvent) {
	if ev.NativeSessionID != "" && c.svc.st != nil {
		if cur, ok := c.svc.st.GetThread(c.th.ID); ok {
			cur.NativeSessionID = ev.NativeSessionID
			if saved, err := c.svc.st.UpsertThread(cur); err == nil {
				c.th = saved
				c.svc.withSink(func(sink domain.StudioUISink) {
					sink.OnThreadMetaUpdated(saved)
				})
			}
		}
	}
	c.svc.appendStoredEvent(c.th.ID, ev)
}

func (c *turnConsumer) handleTurnStart(ev harness.AgentEvent) {
	c.svc.mu.Lock()
	if c.svc.turnSeq == nil {
		c.svc.turnSeq = make(map[string]uint64)
	}
	if c.svc.turnRunning == nil {
		c.svc.turnRunning = make(map[string]bool)
	}
	var seq uint64
	if ev.TurnID != "" {
		seq = c.svc.turnSeqByID[ev.TurnID]
	}
	if seq == 0 {
		seq = c.svc.turnSeq[c.th.ID]
		if seq == 0 {
			seq = 1
			c.svc.turnSeq[c.th.ID] = seq
		}
	}
	c.svc.turnRunning[c.th.ID] = true
	c.svc.mu.Unlock()

	c.activeTurnSeq = seq
	c.activeTurnID = ev.TurnID
	c.activeUserText = ev.UserText
	c.turnStartedAt = time.Now()
	c.sawRedactedThink = false
	c.thinkDurationMs = 0
	c.partialText.Reset()
	c.partialThink.Reset()
	c.acc = domain.TurnAccumulator{
		StartedAt: c.turnStartedAt,
		Streaming: true,
	}
	c.svc.appendStoredEvent(c.th.ID, ev)

	startedAt := c.turnStartedAt
	c.svc.withSink(func(sink domain.StudioUISink) {
		sink.OnTurnStart(c.th.ID, ev.TurnID, startedAt)
	})
}

func (c *turnConsumer) handleThinkingDelta(ev harness.AgentEvent) {
	if ev.ThinkingKind == "redacted" {
		c.sawRedactedThink = true
	}
	c.partialThink.WriteString(ev.Delta)
	nowEv := time.Now()
	segIdx, created := c.acc.AppendThinkingDelta(ev.ThinkingKind, ev.Delta, nowEv)
	seg := c.acc.Segments[segIdx].Clone()
	prevIdx := -1
	var prevSeg *domain.TurnSegment
	if created && segIdx > 0 {
		prevIdx, prevSeg = c.precedingContentSegment(segIdx - 1)
	}
	c.svc.withSink(func(sink domain.StudioUISink) {
		sink.OnStreamSegment(c.th.ID, ev.TurnID, segIdx, seg, prevIdx, prevSeg, created, nowEv)
	})
}

func (c *turnConsumer) handleTextDelta(ev harness.AgentEvent) {
	if c.partialText.Len() == 0 && ev.Delta != "" && c.thinkDurationMs == 0 && !c.turnStartedAt.IsZero() && (c.partialThink.Len() > 0 || c.sawRedactedThink) {
		c.thinkDurationMs = time.Since(c.turnStartedAt).Milliseconds()
	}
	c.partialText.WriteString(ev.Delta)
	nowEv := time.Now()
	segIdx, created := c.acc.AppendTextDelta(ev.Delta, nowEv)
	if time.Since(c.lastCheckpoint) >= 2*time.Second && c.svc.st != nil && c.activeTurnID != "" {
		c.lastCheckpoint = time.Now()
		if raw, err := json.Marshal(domain.StoredCheckpoint{
			SchemaVersion: 1,
			Segments:      c.acc.SnapshotSegments(),
			Text:          c.partialText.String(),
			Thinking:      c.partialThink.String(),
		}); err == nil {
			_ = c.svc.st.SaveCheckpoint(c.th.ID, store.StoredEvent{
				Seq:     ev.Seq,
				Type:    "turn_checkpoint",
				TurnID:  c.activeTurnID,
				Payload: raw,
			})
		}
	}
	if segIdx < 0 {
		return
	}
	seg := c.acc.Segments[segIdx].Clone()
	prevIdx := -1
	var prevSeg *domain.TurnSegment
	if created && segIdx > 0 {
		prevIdx, prevSeg = c.precedingContentSegment(segIdx - 1)
	}
	c.svc.withSink(func(sink domain.StudioUISink) {
		sink.OnStreamSegment(c.th.ID, ev.TurnID, segIdx, seg, prevIdx, prevSeg, created, nowEv)
	})
}

func (c *turnConsumer) handleToolUseStart(ev harness.AgentEvent) {
	c.svc.appendStoredEvent(c.th.ID, ev)
	nowTool := time.Now()
	c.acc.CloseOpenThinking(nowTool)
	prevIdx, prevSeg := c.precedingContentSegment(len(c.acc.Segments) - 1)
	item := domain.ToolStep{
		Key:          harness.ToolCompositeKey(ev.AgentPath, ev.CallID),
		AgentPath:    append([]string(nil), ev.AgentPath...),
		CallID:       ev.CallID,
		MCPServer:    ev.MCPServer,
		ToolKind:     ev.ToolKind,
		ToolName:     ev.ToolName,
		InputSummary: ev.InputSummary,
		RawInput:     ev.RawInput,
		StartedAt:    nowTool,
	}
	c.acc.UpsertToolStart(item, nowTool)
	c.svc.withSink(func(sink domain.StudioUISink) {
		sink.OnToolStart(c.th.ID, ev.TurnID, prevIdx, prevSeg, item, nowTool)
	})
}

func (c *turnConsumer) handleToolResult(ev harness.AgentEvent) {
	c.svc.appendStoredEvent(c.th.ID, ev)
	nowRes := time.Now()
	key := harness.ToolCompositeKey(ev.AgentPath, ev.CallID)
	c.acc.CompleteToolResult(key, ev.IsError, ev.OutputPreview, ev.DurationMs, nowRes)
	c.svc.withSink(func(sink domain.StudioUISink) {
		sink.OnToolResult(c.th.ID, ev.TurnID, key, ev.IsError, ev.OutputPreview, ev.DurationMs, nowRes)
	})
}

func (c *turnConsumer) handlePermissionRequest(ev harness.AgentEvent) {
	nowPerm := time.Now()
	c.acc.CloseOpenThinking(nowPerm)
	perm := domain.PermissionPrompt{
		RequestID:     ev.RequestID,
		AgentPath:     append([]string(nil), ev.AgentPath...),
		ToolName:      ev.ToolName,
		CommandOrPath: ev.CommandOrPath,
		DiffPreview:   ev.DiffPreview,
	}
	c.svc.withSink(func(sink domain.StudioUISink) {
		sink.OnPermissionRequest(c.th.ID, ev.TurnID, perm, nowPerm)
	})
}

func (c *turnConsumer) handlePermissionCancelled(ev harness.AgentEvent) {
	c.svc.appendStoredEvent(c.th.ID, ev)
	c.svc.withSink(func(sink domain.StudioUISink) {
		sink.OnPermissionCancelled(c.th.ID, ev.TurnID, ev.RequestID, ev.Reason)
	})
}

func (c *turnConsumer) handleTitleUpdated(ev harness.AgentEvent) {
	if strings.TrimSpace(ev.Title) != "" {
		c.svc.applyThreadTitle(c.th.ID, ev.Title, "native")
	}
}

func (c *turnConsumer) handleTurnComplete(ev harness.AgentEvent) {
	turnID := ev.TurnID
	if turnID == "" {
		turnID = c.activeTurnID
	}

	c.svc.mu.Lock()
	seq := c.activeTurnSeq
	if seq == 0 && turnID != "" {
		seq = c.svc.turnSeqByID[turnID]
	}
	if turnID != "" {
		delete(c.svc.turnSeqByID, turnID)
	}
	if c.activeTurnID != "" && c.activeTurnID != turnID {
		delete(c.svc.turnSeqByID, c.activeTurnID)
	}
	if (seq != 0 && c.svc.turnSeq[c.th.ID] == seq) || (seq == 0 && c.svc.turnSeq[c.th.ID] == 0) {
		delete(c.svc.turnRunning, c.th.ID)
		delete(c.svc.turnCancels, c.th.ID)
	}
	c.svc.mu.Unlock()
	c.activeTurnSeq = 0

	// Run settle barrier so late loopback SSE outbound_done events fold into final attribution.
	if c.svc.attr != nil {
		if finalAttr := c.svc.attr.FinalizeTurn(c.svc.baseContext(), c.th.SessionID, turnID); finalAttr != nil {
			ev.Attribution = finalAttr
		}
	}

	nowEnd := time.Now()
	c.acc.FinalizeSegments(nowEnd)
	finalSegs := c.acc.SnapshotSegments()
	finalText := c.partialText.String()
	finalThink := c.partialThink.String()
	thinkKind := ""
	if c.sawRedactedThink {
		thinkKind = "redacted"
	} else if finalThink != "" {
		thinkKind = "text"
	}
	if c.thinkDurationMs == 0 && !c.turnStartedAt.IsZero() && (finalThink != "" || thinkKind != "") {
		c.thinkDurationMs = nowEnd.Sub(c.turnStartedAt).Milliseconds()
	}
	exitBanner := ""
	if strings.HasPrefix(ev.StopReason, "error:") {
		exitBanner = strings.TrimSpace(strings.TrimPrefix(ev.StopReason, "error:"))
	}

	// Store compact assistant_message without duplicating large prose outside Segments,
	// and strip MergedText/MergedThinking from the trailing turn_complete metadata record.
	storedMsg := domain.StoredAssistantMessage{
		SchemaVersion: 1,
		Segments:      finalSegs,
		ModelApplied:  ev.ModelApplied,
		StopReason:    ev.StopReason,
		ExitBanner:    exitBanner,
		Attribution:   ev.Attribution,
	}
	if len(finalSegs) == 0 {
		storedMsg.Text = finalText
		storedMsg.Thinking = finalThink
		storedMsg.ThinkingKind = thinkKind
		storedMsg.ThinkingDurationMs = c.thinkDurationMs
	}
	c.svc.appendStoredPayload(c.th.ID, "assistant_message", turnID, ev.Seq, ev.Timestamp, storedMsg)

	compactEv := ev
	compactEv.TurnID = turnID
	compactEv.MergedText = ""
	compactEv.MergedThinking = ""
	c.svc.appendStoredEvent(c.th.ID, compactEv)

	nowUnix := nowEnd.Unix()
	if c.svc.st != nil {
		c.svc.st.ClearCheckpoint(c.th.ID)
		_ = c.svc.st.TouchThread(c.th.ID, nowUnix)
	}
	if strings.TrimSpace(c.activeUserText) != "" {
		c.svc.maybeAutoSummarizeTitle(c.th, c.activeUserText, finalText, 0)
	}

	upd := domain.TurnCompleteUpdate{
		ThreadID:           c.th.ID,
		TurnID:             turnID,
		Segments:           finalSegs,
		FinalText:          finalText,
		FinalThinking:      finalThink,
		ThinkingKind:       thinkKind,
		ThinkingDurationMs: c.thinkDurationMs,
		ModelApplied:       ev.ModelApplied,
		StopReason:         ev.StopReason,
		ExitBanner:         exitBanner,
		Attribution:        domain.AttributionFromHarness(ev.Attribution),
		CompletedAt:        nowEnd,
	}
	c.svc.withSink(func(sink domain.StudioUISink) {
		sink.OnTurnComplete(upd)
	})
}

func (c *turnConsumer) handleExited(ev harness.AgentEvent) {
	c.svc.mu.Lock()
	wasManaged := c.svc.sessions[c.th.ID] == c.handle
	if wasManaged {
		delete(c.svc.sessions, c.th.ID)
		delete(c.svc.turnRunning, c.th.ID)
		delete(c.svc.turnCancels, c.th.ID)
	}
	if c.activeTurnID != "" {
		delete(c.svc.turnSeqByID, c.activeTurnID)
	}
	c.svc.mu.Unlock()
	if !wasManaged {
		// Intentionally closed/replaced session (e.g. watchdog interrupt or workspace delete).
		return
	}
	c.svc.appendStoredEvent(c.th.ID, ev)
	nowExit := time.Now()
	c.acc.FinalizeSegments(nowExit)
	banner := ""
	if ev.ExitCode != nil && *ev.ExitCode != 0 {
		banner = domain.FormatAgentExitBanner(*ev.ExitCode, ev.Reason)
	}
	turnID := c.activeTurnID
	c.svc.withSink(func(sink domain.StudioUISink) {
		sink.OnThreadExited(c.th.ID, turnID, banner, nowExit)
	})
}

func (s *StudioService) pushLiveAttribution(sessionID string, attr harness.TurnAttribution) {
	if s.st == nil {
		return
	}
	th, ok := s.st.GetThreadBySessionID(sessionID)
	if !ok {
		return
	}
	qa := domain.AttributionFromHarness(&attr)
	if qa == nil {
		return
	}
	s.withSink(func(sink domain.StudioUISink) {
		sink.OnLiveAttribution(th.ID, attr.TurnID, *qa)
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

func (s *StudioService) withSink(fn func(domain.StudioUISink)) {
	s.mu.Lock()
	sink := s.sink
	s.mu.Unlock()
	if sink != nil {
		fn(sink)
	}
}
