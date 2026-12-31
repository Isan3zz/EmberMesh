package ui

import (
	"strings"
	"time"

	"embermesh/internal/workbench/domain"
	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/highlight"
	"embermesh/internal/workbench/store"
)

var _ domain.StudioUISink = (*StudioController)(nil)

// HooksFromBackend adapts a pure-Go domain.StudioBackend into StudioHooks so callers
// (such as cmd/embermesh) can wire StudioService into StudioController without
// internal/workbench importing internal/workbench/ui.
func HooksFromBackend(backend domain.StudioBackend, onSwitchToDashboard func()) StudioHooks {
	h := StudioHooks{
		Backend:             backend,
		HighlightCode:       highlight.MarkdownHighlighter(),
		OnSwitchToDashboard: onSwitchToDashboard,
	}
	if backend == nil {
		return h
	}
	h.ListBranches = backend.ListBranches
	h.CreateOrImportProject = backend.CreateOrImportProject
	h.DetectAgents = backend.DetectAgents
	h.MaterializeAndSend = backend.MaterializeAndSend
	h.SendPrompt = backend.SendPrompt
	h.SwitchModel = backend.SwitchModel
	h.RespondPermission = backend.RespondPermission
	h.InterruptThread = backend.InterruptThread
	h.DeleteThreadWorkspace = backend.DeleteThreadWorkspace
	h.ForkThread = backend.ForkThread
	h.OpenInIDE = backend.OpenInIDE
	h.OnThreadSelected = backend.OnThreadSelected
	return h
}

func (c *StudioController) OnStoreChanged() {
	c.PostUI(func() {
		c.RefreshStoreData()
		if c.st == nil {
			return
		}
		exists := make(map[string]bool, len(c.state.Threads))
		for _, th := range c.state.Threads {
			exists[th.ID] = true
		}
		if c.state.ActiveThreadID != "" && !exists[c.state.ActiveThreadID] {
			c.state.ActiveThreadID = ""
			c.syncRightInspectorWorkspace()
		}
		for tid := range c.state.RunningThreads {
			if !exists[tid] {
				delete(c.state.RunningThreads, tid)
			}
		}
		for tid := range c.state.InterruptingThreads {
			if !exists[tid] {
				delete(c.state.InterruptingThreads, tid)
			}
		}
		for tid := range c.state.UnreadThreads {
			if !exists[tid] {
				delete(c.state.UnreadThreads, tid)
			}
		}
		for tid := range c.state.LoadedThreads {
			if !exists[tid] {
				delete(c.state.LoadedThreads, tid)
			}
		}
		for tid := range c.state.MessagesByThread {
			if !exists[tid] {
				delete(c.state.MessagesByThread, tid)
			}
		}
	})
}

func (c *StudioController) OnThreadMaterialized(th store.ThreadMeta, userTurnID, userText string, attachments []harness.Attachment) {
	thCopy := th
	attCopy := append([]harness.Attachment(nil), attachments...)
	c.PostUI(func() {
		c.RefreshStoreData()
		found := false
		for i := range c.state.Threads {
			if c.state.Threads[i].ID == thCopy.ID {
				c.state.Threads[i] = thCopy
				found = true
				break
			}
		}
		if !found {
			c.state.Threads = append([]store.ThreadMeta{thCopy}, c.state.Threads...)
		}
		c.state.ActiveThreadID = thCopy.ID
		if thCopy.AgentKind != "" {
			c.state.ActiveAgentKind = thCopy.AgentKind
		}
		c.state.LoadedThreads[thCopy.ID] = true
		c.state.RunningThreads[thCopy.ID] = true
		delete(c.state.InterruptingThreads, thCopy.ID)
		delete(c.state.UnreadThreads, thCopy.ID)
		c.state.MessagesByThread[thCopy.ID] = append(c.state.MessagesByThread[thCopy.ID], &ChatMessage{
			TurnID:      userTurnID,
			Role:        "user",
			Text:        userText,
			Attachments: attCopy,
		})
		c.syncRightInspectorWorkspace()
	})
}

func (c *StudioController) OnThreadMetaUpdated(th store.ThreadMeta) {
	thCopy := th
	c.PostUI(func() {
		for i := range c.state.Threads {
			if c.state.Threads[i].ID == thCopy.ID {
				mergeThreadMeta(&c.state.Threads[i], thCopy)
				return
			}
		}
	})
}

func mergeThreadMeta(dst *store.ThreadMeta, src store.ThreadMeta) {
	if src.SessionID != "" {
		dst.SessionID = src.SessionID
	}
	if src.SessionToken != "" {
		dst.SessionToken = src.SessionToken
	}
	if src.ProjectID != "" {
		dst.ProjectID = src.ProjectID
	}
	if src.AgentKind != "" {
		dst.AgentKind = src.AgentKind
	}
	if src.Title != "" {
		dst.Title = src.Title
	}
	if src.TitleSource != "" {
		dst.TitleSource = src.TitleSource
	}
	if src.BaseBranch != "" {
		dst.BaseBranch = src.BaseBranch
	}
	if src.WorkBranch != "" {
		dst.WorkBranch = src.WorkBranch
	}
	if src.WorkDir != "" {
		dst.WorkDir = src.WorkDir
	}
	if src.WorkspaceMode != "" {
		dst.WorkspaceMode = src.WorkspaceMode
	}
	if src.NativeSessionID != "" {
		dst.NativeSessionID = src.NativeSessionID
	}
	if src.Model != "" {
		dst.Model = src.Model
	}
	if src.Effort != "" {
		dst.Effort = src.Effort
	}
	if src.PermissionMode != "" {
		dst.PermissionMode = src.PermissionMode
	}
	if src.RouteScope != "" {
		dst.RouteScope = src.RouteScope
	}
	if src.TargetNodeID != "" {
		dst.TargetNodeID = src.TargetNodeID
	}
	if src.CreatedAtUnix > 0 {
		dst.CreatedAtUnix = src.CreatedAtUnix
	}
	if src.UpdatedAtUnix > 0 {
		dst.UpdatedAtUnix = src.UpdatedAtUnix
	}
	// Only overwrite boolean flags when src represents a complete ThreadMeta snapshot.
	if src.SessionID != "" || src.CreatedAtUnix > 0 {
		dst.Pinned = src.Pinned
		dst.Archived = src.Archived
	}
}

func (c *StudioController) OnThreadTitleUpdated(threadID, title, source string) {
	c.PostUI(func() {
		for i := range c.state.Threads {
			if c.state.Threads[i].ID == threadID {
				c.state.Threads[i].Title = title
				c.state.Threads[i].TitleSource = source
				return
			}
		}
	})
}

func (c *StudioController) OnTurnStart(threadID, turnID string, startedAt time.Time) {
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	c.PostUI(func() {
		c.state.RunningThreads[threadID] = true
		delete(c.state.InterruptingThreads, threadID)
		c.state.MessagesByThread[threadID] = append(c.state.MessagesByThread[threadID], &ChatMessage{
			TurnID:    turnID,
			Role:      "assistant",
			Streaming: true,
			StartedAt: startedAt,
		})
		if c.state.ActiveThreadID == threadID {
			c.syncRightInspectorLastTurnFiles()
		}
	})
}

func (c *StudioController) OnStreamSegment(
	threadID, turnID string,
	segIdx int, seg domain.TurnSegment,
	prevIdx int, prevSeg *domain.TurnSegment,
	created bool, at time.Time,
) {
	segCopy := seg.Clone()
	var prevCopy *domain.TurnSegment
	if prevSeg != nil {
		cp := prevSeg.Clone()
		prevCopy = &cp
	}
	apply := func() {
		msg := findOrCreateAssistantMsg(&c.state, threadID, turnID)
		if prevCopy != nil && prevIdx >= 0 && (prevCopy.Kind == domain.SegmentThinking || prevCopy.Kind == domain.SegmentText) {
			msg.SetSegmentContent(prevIdx, prevCopy.Kind, prevCopy.ThinkingKind, prevCopy.Text, at)
			if prevCopy.Kind == domain.SegmentThinking && prevCopy.ThinkingDurationMs > 0 && prevIdx < len(msg.Segments) {
				msg.Segments[prevIdx].ThinkingDurationMs = prevCopy.ThinkingDurationMs
			}
		}
		if segIdx >= 0 {
			msg.SetSegmentContent(segIdx, segCopy.Kind, segCopy.ThinkingKind, segCopy.Text, at)
			if segCopy.Kind == domain.SegmentThinking && segCopy.ThinkingDurationMs > 0 && segIdx < len(msg.Segments) {
				msg.Segments[segIdx].ThinkingDurationMs = segCopy.ThinkingDurationMs
			}
		}
	}
	if created {
		if prevCopy != nil {
			c.clearCoalescedStreams(threadID + "|seg")
		}
		c.PostUI(apply)
		return
	}
	c.postCoalescedStream(threadID+"|seg", apply)
}

func (c *StudioController) OnToolStart(threadID, turnID string, prevIdx int, prevSeg *domain.TurnSegment, item domain.ToolStep, at time.Time) {
	var prevCopy *domain.TurnSegment
	if prevSeg != nil {
		cp := prevSeg.Clone()
		prevCopy = &cp
		c.clearCoalescedStreams(threadID + "|seg")
	}
	uiItem := domainToolStepToUI(item)
	if uiItem.StartedAt.IsZero() {
		uiItem.StartedAt = at
	}
	c.PostUI(func() {
		msg := findOrCreateAssistantMsg(&c.state, threadID, turnID)
		if prevCopy != nil && prevIdx >= 0 && (prevCopy.Kind == domain.SegmentThinking || prevCopy.Kind == domain.SegmentText) {
			msg.SetSegmentContent(prevIdx, prevCopy.Kind, prevCopy.ThinkingKind, prevCopy.Text, at)
			if prevCopy.Kind == domain.SegmentThinking && prevCopy.ThinkingDurationMs > 0 && prevIdx < len(msg.Segments) {
				msg.Segments[prevIdx].ThinkingDurationMs = prevCopy.ThinkingDurationMs
			}
		}
		msg.UpsertToolStart(uiItem, at)
	})
}

func (c *StudioController) OnToolResult(threadID, turnID, key string, isError bool, output string, durationMs int64, at time.Time) {
	c.PostUI(func() {
		msg := findOrCreateAssistantMsg(&c.state, threadID, turnID)
		msg.CompleteToolResult(key, isError, output, durationMs, at)
		if c.state.ActiveThreadID == threadID {
			c.syncRightInspectorLastTurnFiles()
		}
	})
}

func (c *StudioController) OnPermissionRequest(threadID, turnID string, perm domain.PermissionPrompt, at time.Time) {
	permItem := PermissionCardItem{
		RequestID:     perm.RequestID,
		AgentPath:     append([]string(nil), perm.AgentPath...),
		ToolName:      perm.ToolName,
		CommandOrPath: perm.CommandOrPath,
		DiffPreview:   perm.DiffPreview,
	}
	c.PostUI(func() {
		msg := findOrCreateAssistantMsg(&c.state, threadID, turnID)
		msg.CollapseOpenThinking(at)
		if !msg.ThinkingUserToggled {
			msg.ThinkingExpanded = false
		}
		msg.Permissions = append(msg.Permissions, permItem)
	})
}

func (c *StudioController) OnPermissionCancelled(threadID, turnID, requestID, reason string) {
	c.PostUI(func() {
		msg := findOrCreateAssistantMsg(&c.state, threadID, turnID)
		for i := range msg.Permissions {
			if msg.Permissions[i].RequestID == requestID {
				msg.Permissions[i].Cancelled = true
				msg.Permissions[i].CancelReason = reason
			}
		}
	})
}

func (c *StudioController) OnTurnComplete(upd domain.TurnCompleteUpdate) {
	c.clearCoalescedStreams(upd.ThreadID+"|seg", upd.ThreadID+"|attr")
	nowEnd := upd.CompletedAt
	if nowEnd.IsZero() {
		nowEnd = time.Now()
	}
	finalSegs := make([]domain.TurnSegment, len(upd.Segments))
	for i, s := range upd.Segments {
		finalSegs[i] = s.Clone()
	}
	attrBadge := domainAttributionToUI(upd.Attribution)

	c.PostUI(func() {
		c.state.RunningThreads[upd.ThreadID] = false
		delete(c.state.InterruptingThreads, upd.ThreadID)
		if c.state.ActiveThreadID != upd.ThreadID {
			if c.state.UnreadThreads == nil {
				c.state.UnreadThreads = make(map[string]bool)
			}
			c.state.UnreadThreads[upd.ThreadID] = true
		}
		nowUnix := nowEnd.Unix()
		for i := range c.state.Threads {
			if c.state.Threads[i].ID == upd.ThreadID {
				c.state.Threads[i].UpdatedAtUnix = nowUnix
				break
			}
		}
		msg := findOrCreateAssistantMsg(&c.state, upd.ThreadID, upd.TurnID)
		for idx, seg := range finalSegs {
			switch seg.Kind {
			case domain.SegmentThinking, domain.SegmentText:
				msg.SetSegmentContent(idx, seg.Kind, seg.ThinkingKind, seg.Text, nowEnd)
				if seg.Kind == domain.SegmentThinking && seg.ThinkingDurationMs > 0 && idx < len(msg.Segments) {
					msg.Segments[idx].ThinkingDurationMs = seg.ThinkingDurationMs
				}
			case domain.SegmentTools:
				if idx >= len(msg.Segments) {
					for len(msg.Segments) < idx {
						msg.Segments = append(msg.Segments, TurnSegment{Kind: SegmentTools})
					}
					msg.Segments = append(msg.Segments, domainSegmentToUI(seg))
				}
			}
		}
		msg.FinalizeSegments(nowEnd)
		if len(msg.Segments) == 0 {
			if upd.FinalText != "" {
				msg.Text = upd.FinalText
			}
			if upd.FinalThinking != "" && msg.ThinkingKind != "redacted" {
				msg.ThinkingKind = "text"
				msg.Thinking = upd.FinalThinking
			}
			if upd.ThinkingKind != "" && msg.ThinkingKind == "" {
				msg.ThinkingKind = upd.ThinkingKind
			}
			if upd.ThinkingDurationMs > 0 {
				msg.ThinkingDurationMs = upd.ThinkingDurationMs
			} else if msg.ThinkingDurationMs == 0 && !msg.StartedAt.IsZero() && (msg.Thinking != "" || msg.ThinkingKind != "") {
				msg.ThinkingDurationMs = nowEnd.Sub(msg.StartedAt).Milliseconds()
			}
			if !msg.ThinkingUserToggled {
				msg.ThinkingExpanded = false
			}
		}
		if upd.ModelApplied != "" {
			msg.ModelApplied = upd.ModelApplied
		}
		if upd.ExitBanner != "" {
			msg.ExitBanner = upd.ExitBanner
		} else if strings.HasPrefix(upd.StopReason, "error:") {
			msg.ExitBanner = strings.TrimSpace(strings.TrimPrefix(upd.StopReason, "error:"))
		}
		if attrBadge != nil {
			msg.Attribution = attrBadge
		}
		if c.state.ActiveThreadID == upd.ThreadID {
			c.syncRightInspectorLastTurnFiles()
		}
	})
}

func (c *StudioController) OnThreadInterrupted(threadID, reason string, at time.Time) {
	c.clearCoalescedStreams(threadID+"|seg", threadID+"|attr")
	if at.IsZero() {
		at = time.Now()
	}
	c.PostUI(func() {
		c.state.RunningThreads[threadID] = false
		delete(c.state.InterruptingThreads, threadID)
		list := c.state.MessagesByThread[threadID]
		if n := len(list); n > 0 && list[n-1].Role == "user" && reason != "" {
			c.state.MessagesByThread[threadID] = append(list, &ChatMessage{
				Role:       "assistant",
				ExitBanner: reason,
			})
			return
		}
		for i := len(list) - 1; i >= 0; i-- {
			if list[i].Role == "assistant" {
				if list[i].Streaming {
					list[i].FinalizeSegments(at)
					if list[i].ExitBanner == "" && reason != "" {
						list[i].ExitBanner = reason
					}
				}
				break
			}
		}
	})
}

func (c *StudioController) OnThreadExited(threadID, turnID, banner string, at time.Time) {
	c.clearCoalescedStreams(threadID+"|seg", threadID+"|attr")
	if at.IsZero() {
		at = time.Now()
	}
	c.PostUI(func() {
		c.state.RunningThreads[threadID] = false
		delete(c.state.InterruptingThreads, threadID)
		if turnID != "" {
			msg := findOrCreateAssistantMsg(&c.state, threadID, turnID)
			msg.FinalizeSegments(at)
			if banner != "" && msg.ExitBanner == "" {
				msg.ExitBanner = banner
			}
		} else if banner != "" {
			msg := findOrCreateAssistantMsg(&c.state, threadID, "")
			msg.Streaming = false
			if msg.ExitBanner == "" {
				msg.ExitBanner = banner
			}
		}
	})
}

func (c *StudioController) OnLiveAttribution(threadID, turnID string, attr domain.QuotaAttribution) {
	badge := domainAttributionToUI(&attr)
	c.postCoalescedStream(threadID+"|attr", func() {
		msg := findOrCreateAssistantMsg(&c.state, threadID, turnID)
		msg.Attribution = badge
	})
}

func (c *StudioController) OnDiffRefresh(threadID, workDir, baseBranch string) {
	c.PostUI(func() {
		if c.rightPanel != nil {
			if threadID == "" && workDir == "" {
				c.syncRightInspectorWorkspace()
				return
			}
			if c.rightPanel.ctx.WorkDir == workDir && c.rightPanel.ctx.ThreadID == threadID && c.rightPanel.ctx.BaseBranch == baseBranch {
				c.rightPanel.RefreshWorkspace(c.InvalidateUI)
				if threadID != "" && threadID == c.state.ActiveThreadID {
					c.syncRightInspectorLastTurnFiles()
				}
				return
			}
			wsMode := store.WorkspaceModeDirect
			if th := c.state.activeThread(); th != nil && th.ID == threadID && th.WorkspaceMode != "" {
				wsMode = th.WorkspaceMode
			}
			c.rightPanel.SetWorkspace(RightWorkspaceContext{
				ThreadID:      threadID,
				WorkDir:       workDir,
				BaseBranch:    baseBranch,
				WorkspaceMode: wsMode,
				IsDraft:       threadID == "",
			}, c.InvalidateUI)
			if threadID != "" && threadID == c.state.ActiveThreadID {
				c.syncRightInspectorLastTurnFiles()
			}
			return
		}
		if c.diffPanel == nil {
			return
		}
		if threadID == "" && workDir == "" {
			c.diffPanel.SetThread(nil, c.InvalidateUI)
			return
		}
		c.diffPanel.SetThread(&store.ThreadMeta{
			ID:         threadID,
			WorkDir:    workDir,
			BaseBranch: baseBranch,
		}, c.InvalidateUI)
	})
}

func (c *StudioController) OnTerminalCloseThread(threadID string) {
	if c.termPanel != nil {
		c.termPanel.CloseThread(threadID)
	}
}

func (c *StudioController) OnTerminalCloseAll() {
	if c.termPanel != nil {
		c.termPanel.CloseAll()
	}
}

func findOrCreateAssistantMsg(st *StudioState, threadID, turnID string) *ChatMessage {
	list := st.MessagesByThread[threadID]
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].Role == "assistant" && (turnID == "" || list[i].TurnID == turnID) {
			return list[i]
		}
	}
	m := &ChatMessage{
		TurnID: turnID,
		Role:   "assistant",
	}
	st.MessagesByThread[threadID] = append(list, m)
	return m
}

func domainToolStepToUI(step domain.ToolStep) ToolCardItem {
	return ToolCardItem{
		Key:           step.Key,
		AgentPath:     append([]string(nil), step.AgentPath...),
		CallID:        step.CallID,
		MCPServer:     step.MCPServer,
		ToolKind:      step.ToolKind,
		ToolName:      step.ToolName,
		InputSummary:  step.InputSummary,
		RawInput:      step.RawInput,
		OutputPreview: step.OutputPreview,
		IsError:       step.IsError,
		Done:          step.Done,
		DurationMs:    step.DurationMs,
		StartedAt:     step.StartedAt,
	}
}

func domainSegmentToUI(seg domain.TurnSegment) TurnSegment {
	out := TurnSegment{
		Kind:               seg.Kind,
		Text:               seg.Text,
		ThinkingKind:       seg.ThinkingKind,
		ThinkingDurationMs: seg.ThinkingDurationMs,
		StartedAt:          seg.StartedAt,
	}
	if len(seg.Tools) > 0 {
		out.Tools = make([]ToolCardItem, len(seg.Tools))
		for i, t := range seg.Tools {
			out.Tools[i] = domainToolStepToUI(t)
		}
	}
	return out
}

func domainAttributionToUI(a *domain.QuotaAttribution) *QuotaAttributionBadge {
	if a == nil {
		return nil
	}
	return &QuotaAttributionBadge{
		PrimaryModel:       a.PrimaryModel,
		NodesUsed:          append([]string(nil), a.NodesUsed...),
		RequestCount:       a.RequestCount,
		TotalDurationMs:    a.TotalDurationMs,
		LatestRemainingPct: a.LatestRemainingPct,
		FailoverCount:      a.FailoverCount,
	}
}
