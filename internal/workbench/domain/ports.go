package domain

import (
	"time"

	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/store"
)

// StudioBackend is the pure-Go command/query port implemented by workbench.StudioService
// and consumed by workbench/ui without coupling backend orchestration to Viva UI packages.
type StudioBackend interface {
	ListBranches(projectPath string) []string
	CreateOrImportProject(isCreate bool, name, dirPath string, initGit bool, initBranch string) (store.Project, error)
	DetectAgents() map[string]harness.BinaryStatus
	MaterializeAndSend(agentKind string, draft DraftChatSpec, text string, attachments []harness.Attachment) (*store.ThreadMeta, error)
	SendPrompt(thread store.ThreadMeta, text string, attachments []harness.Attachment) error
	SwitchModel(thread store.ThreadMeta, model string) error
	RespondPermission(threadID, requestID string, allow, remember bool) error
	InterruptThread(threadID string) error
	DeleteThreadWorkspace(thread store.ThreadMeta) error
	ForkThread(thread store.ThreadMeta) (*store.ThreadMeta, error)
	OpenInIDE(workDir string) error
	OnThreadSelected(thread *store.ThreadMeta)
	RevertWorkingHunk(workDir, relPath string, hunkIndex int) error
	RevertWorkingHunkByLines(workDir, relPath string, rightStart, rightEnd int) error
	QuickGitCommit(workDir, commitMsg string) error
	QuickGitMergeBack(workDir, baseBranch string) error
}

// TurnCompleteUpdate carries the final state of a completed assistant turn pushed to the UI sink.
type TurnCompleteUpdate struct {
	ThreadID           string
	TurnID             string
	Segments           []TurnSegment
	FinalText          string
	FinalThinking      string
	ThinkingKind       string
	ThinkingDurationMs int64
	ModelApplied       string
	StopReason         string
	ExitBanner         string
	Attribution        *QuotaAttribution
	CompletedAt        time.Time
}

// StudioUISink is the pure-Go event sink implemented by workbench/ui.StudioController so
// workbench.StudioService never imports Viva or mutates raw UI state structs directly.
type StudioUISink interface {
	OnStoreChanged()
	OnThreadMaterialized(th store.ThreadMeta, userTurnID, userText string, attachments []harness.Attachment)
	OnThreadMetaUpdated(th store.ThreadMeta)
	OnThreadTitleUpdated(threadID, title, source string)
	OnTurnStart(threadID, turnID string, startedAt time.Time)
	OnStreamSegment(threadID, turnID string, segIdx int, seg TurnSegment, prevIdx int, prevSeg *TurnSegment, created bool, at time.Time)
	OnToolStart(threadID, turnID string, prevIdx int, prevSeg *TurnSegment, item ToolStep, at time.Time)
	OnToolResult(threadID, turnID, key string, isError bool, output string, durationMs int64, at time.Time)
	OnPermissionRequest(threadID, turnID string, perm PermissionPrompt, at time.Time)
	OnPermissionCancelled(threadID, turnID, requestID, reason string)
	OnTurnComplete(upd TurnCompleteUpdate)
	OnThreadInterrupted(threadID, reason string, at time.Time)
	OnThreadExited(threadID, turnID, banner string, at time.Time)
	OnLiveAttribution(threadID, turnID string, attr QuotaAttribution)
	OnDiffRefresh(threadID, workDir, baseBranch string)
	OnTerminalCloseThread(threadID string)
	OnTerminalCloseAll()
}
