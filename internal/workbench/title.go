package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"embermesh/internal/config"
	"embermesh/internal/workbench/domain"
	"embermesh/internal/workbench/store"
)

var titleHTTPClient = &http.Client{
	Timeout: 12 * time.Second,
	Transport: &http.Transport{
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     60 * time.Second,
	},
}

func cleanInitialThreadTitle(text string) string {
	s := strings.ReplaceAll(text, "\r\n", "\n")
	var firstLine string
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(line)
		trimmed = strings.TrimLeft(trimmed, "#>-*• ")
		trimmed = strings.TrimSpace(trimmed)
		if trimmed != "" {
			firstLine = trimmed
			break
		}
	}
	if firstLine == "" {
		return "新对话"
	}
	firstLine = strings.Join(strings.Fields(firstLine), " ")
	if r := []rune(firstLine); len(r) > 24 {
		return string(r[:24]) + "…"
	}
	return firstLine
}

func sanitizeGeneratedTitle(raw string) string {
	s := strings.TrimSpace(raw)
	for {
		lo := strings.Index(strings.ToLower(s), "<think>")
		if lo < 0 {
			break
		}
		hi := strings.Index(strings.ToLower(s[lo:]), "</think>")
		if hi < 0 {
			s = strings.TrimSpace(s[:lo])
			break
		}
		s = strings.TrimSpace(s[:lo] + " " + s[lo+hi+len("</think>"):])
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var line string
	for _, l := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(l); t != "" {
			line = t
			break
		}
	}
	for _, pfx := range []string{"标题：", "标题:", "Title:", "title:"} {
		line = strings.TrimSpace(strings.TrimPrefix(line, pfx))
	}
	for {
		prev := line
		line = strings.TrimRight(line, "。.!！?？:：;；,， ")
		line = strings.Trim(line, "\"'`“”‘’「」『』《》【】*# ")
		if line == prev {
			break
		}
	}
	line = strings.Join(strings.Fields(line), " ")
	if r := []rune(line); len(r) > 26 {
		line = string(r[:26])
	}
	return strings.TrimSpace(line)
}

func pickTitleSummaryModel(providerKey, threadModel string, available []string) string {
	keywords := []string{"-haiku", "-flash-lite", "-flash", "-mini", "-nano", "-carbon"}
	for _, kw := range keywords {
		for _, m := range available {
			lm := strings.ToLower(strings.TrimSpace(m))
			if lm == "" || strings.Contains(lm, "review") || strings.Contains(lm, "guardian") {
				continue
			}
			if strings.Contains(lm, kw) {
				return strings.TrimSpace(m)
			}
		}
	}
	if strings.TrimSpace(threadModel) != "" {
		return strings.TrimSpace(threadModel)
	}
	if len(available) > 0 {
		return strings.TrimSpace(available[0])
	}
	defs := domain.DefaultModelsForProvider(providerKey)
	if len(defs) > 0 {
		return defs[0]
	}
	return ""
}

func (s *StudioService) applyThreadTitle(threadID, rawTitle, source string) {
	clean := sanitizeGeneratedTitle(rawTitle)
	if clean == "" || s.st == nil {
		return
	}
	updated := false
	_ = s.st.MutateThread(threadID, func(th *store.ThreadMeta) {
		if th.TitleSource == "manual" {
			return
		}
		if source == "auto" && (th.TitleSource == "auto" || th.TitleSource == "native") {
			return
		}
		th.Title = clean
		th.TitleSource = source
		updated = true
	})
	if !updated {
		return
	}
	s.withSink(func(sink domain.StudioUISink) {
		sink.OnThreadTitleUpdated(threadID, clean, source)
	})
}

func truncateRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "…"
}

func (s *StudioService) providerKeyForAgentKind(agentKind string) string {
	for _, ag := range domain.BuiltinAgentsMeta() {
		if ag.Kind == agentKind {
			return ag.ProviderKey
		}
	}
	if strings.HasPrefix(agentKind, "acp:") && s.st != nil {
		id := strings.TrimPrefix(agentKind, "acp:")
		for _, ca := range s.st.ListCustomAgents() {
			if ca.ID == id {
				if p := config.NormalizeProviderKey(ca.ProviderHint); p != "" {
					return p
				}
			}
		}
	}
	return "gemini"
}

func titleEndpointAndToken(gatewayBaseURL, fallbackAPIKey string, th store.ThreadMeta) (string, string) {
	base := strings.TrimRight(strings.TrimSpace(gatewayBaseURL), "/")
	if base == "" {
		return "", ""
	}
	sid := strings.TrimSpace(th.SessionID)
	tok := strings.TrimSpace(th.SessionToken)
	if sid != "" && tok != "" {
		return base + "/_s/" + sid + "~term", tok
	}
	return base, strings.TrimSpace(fallbackAPIKey)
}

func (s *StudioService) maybeAutoSummarizeTitle(th store.ThreadMeta, userText, assistantText string, delay time.Duration) {
	if s.st == nil || s.br == nil || strings.TrimSpace(userText) == "" {
		return
	}
	cur, ok := s.st.GetThread(th.ID)
	if !ok || cur.TitleSource != "placeholder" {
		return
	}
	if _, loaded := s.titleInFlight.LoadOrStore(th.ID, struct{}{}); loaded {
		return
	}

	baseCtx := s.baseContext()
	go func() {
		defer s.titleInFlight.Delete(th.ID)
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-baseCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		latest, ok := s.st.GetThread(th.ID)
		if !ok || latest.TitleSource != "placeholder" {
			return
		}
		endpointBase, apiKey := titleEndpointAndToken(s.br.GatewayBaseURL(), s.br.GetConfig().LocalGatewayAPIKey, latest)
		if endpointBase == "" {
			return
		}
		provKey := s.providerKeyForAgentKind(latest.AgentKind)
		var avail []string
		if snap, err := s.br.GetMeshSnapshot(); err == nil && snap != nil && snap.Self.Status != nil {
			for _, p := range snap.Self.Status.Providers {
				if config.NormalizeProviderKey(p.Provider) == provKey {
					avail = p.AvailableModels
					break
				}
			}
		}
		model := pickTitleSummaryModel(provKey, latest.Model, avail)
		if model == "" {
			return
		}
		ctx, cancel := context.WithTimeout(baseCtx, 12*time.Second)
		defer cancel()
		title, err := requestSummaryTitle(ctx, endpointBase, apiKey, model, userText, assistantText)
		if err != nil || title == "" {
			return
		}
		s.applyThreadTitle(th.ID, title, "auto")
	}()
}

func requestSummaryTitle(ctx context.Context, baseURL, apiKey, model, userText, assistantText string) (string, error) {
	snippet := "用户提问：" + truncateRunes(userText, 280)
	if strings.TrimSpace(assistantText) != "" {
		snippet += "\n助手首段：" + truncateRunes(assistantText, 180)
	}
	payload := map[string]any{
		"model":       model,
		"stream":      false,
		"temperature": 0.2,
		"max_tokens":  48,
		"messages": []map[string]string{
			{"role": "system", "content": "请为下面这段对话生成一个简洁精准的中文标题（不超过14个字，若原文为英文则用简短英文）。只输出标题本身，不要加引号、书名号、前缀或标点。"},
			{"role": "user", "content": snippet},
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	url := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/v1/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := titleHTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
	if err != nil {
		return "", err
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Choices) == 0 {
		return "", err
	}
	return sanitizeGeneratedTitle(out.Choices[0].Message.Content), nil
}
