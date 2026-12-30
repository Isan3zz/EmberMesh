package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"embermesh/internal/agentcfg"
	"embermesh/internal/cpa"
	"embermesh/internal/provider"
)

func (s *AppService) StartProviderOAuth(providerKey string, openBrowser bool) (*cpa.OAuthStartResult, error) {
	eng := s.runtimeEngine()
	if eng == nil {
		return nil, errors.New("embedded cpa engine unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	effectiveProxy := cpa.ResolveUpstreamAIProxy(s.GetConfig().UpstreamAIProxyURL)
	res, err := eng.StartOAuth(ctx, providerKey, effectiveProxy)
	if err != nil {
		return nil, err
	}
	if openBrowser && res.URL != "" && s.hooks != nil && s.hooks.OpenURL != nil {
		_ = s.hooks.OpenURL(res.URL)
	}
	return res, nil
}

func (s *AppService) PollProviderOAuth(state string) (*cpa.OAuthStatusResult, error) {
	eng := s.runtimeEngine()
	if eng == nil {
		return nil, errors.New("embedded cpa engine unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := eng.GetOAuthStatus(ctx, state)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(res.Status, "ok") {
		for _, cred := range eng.ListCredentials() {
			s.setAutoImportSkipped(cred.Provider, false)
		}
		go func() {
			rCtx, rCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer rCancel()
			if col := s.runtimeCollector(); col != nil {
				col.RefreshActiveNow(rCtx)
			}
			s.emitMeshSnapshot()
		}()
	}
	return res, nil
}

func (s *AppService) SubmitProviderOAuthCallback(providerKey, state, redirectURL string) error {
	eng := s.runtimeEngine()
	if eng == nil {
		return errors.New("embedded cpa engine unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := eng.SubmitOAuthCallback(ctx, providerKey, state, redirectURL); err != nil {
		return err
	}
	if canon := provider.Normalize(providerKey); canon != "" {
		s.setAutoImportSkipped(canon, false)
	}
	go func() {
		rCtx, rCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer rCancel()
		if col := s.runtimeCollector(); col != nil {
			col.RefreshActiveNow(rCtx)
		}
		s.emitMeshSnapshot()
	}()
	return nil
}

func (s *AppService) DetectLocalCredentials() ([]cpa.DetectedLocalAuth, error) {
	eng := s.runtimeEngine()
	if eng == nil {
		return []cpa.DetectedLocalAuth{}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return eng.DetectLocalCredentials(ctx), nil
}

// SyncLocalCredentials imports locally signed-in client accounts (Antigravity, Codex,
// Claude Code) into embedded CPA without browser OAuth callbacks.
func (s *AppService) SyncLocalCredentials(providerKey string) ([]string, error) {
	eng := s.runtimeEngine()
	if eng == nil {
		return nil, errors.New("embedded cpa engine unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	target := strings.ToLower(strings.TrimSpace(providerKey))
	if target == "" || target == "all" {
		target = "all"
	} else {
		target = provider.Normalize(target)
	}

	var imported []string
	var lastErr error

	tryOne := func(canon, displayName string, fn func(context.Context) error) {
		if target != "all" && target != canon {
			return
		}
		if err := fn(ctx); err != nil {
			if target != "all" {
				lastErr = err
			}
			return
		}
		s.setAutoImportSkipped(canon, false)
		imported = append(imported, displayName)
	}

	tryOne(provider.Gemini, "Google Antigravity", eng.ImportLocalAntigravityAuth)
	tryOne(provider.Codex, "OpenAI Codex", func(c context.Context) error {
		return eng.ImportLocalCodexAuth(c, "")
	})
	tryOne(provider.Claude, "Claude Code", func(c context.Context) error {
		return eng.ImportLocalClaudeAuth(c, "")
	})

	if len(imported) == 0 {
		if lastErr != nil {
			return nil, lastErr
		}
		return []string{}, nil
	}

	if col := s.runtimeCollector(); col != nil {
		col.RefreshActiveNow(ctx)
	}
	s.emitMeshSnapshot()
	return imported, nil
}

func (s *AppService) autoSyncLocalCredentials(parentCtx context.Context) {
	eng := s.runtimeEngine()
	if eng == nil {
		return
	}
	cfg := s.GetConfig()
	existing := make(map[string]bool)
	for _, cred := range eng.ListCredentials() {
		if canon := provider.Normalize(cred.Provider); canon != "" {
			existing[canon] = true
		}
	}

	ctx, cancel := context.WithTimeout(parentCtx, 5*time.Second)
	defer cancel()

	if !existing[provider.Gemini] && !cfg.IsAutoImportSkipped(provider.Gemini) {
		_ = eng.ImportLocalAntigravityAuth(ctx)
	}
	if !existing[provider.Codex] && !cfg.IsAutoImportSkipped(provider.Codex) {
		_ = eng.ImportLocalCodexAuth(ctx, "")
	}
	if !existing[provider.Claude] && !cfg.IsAutoImportSkipped(provider.Claude) {
		_ = eng.ImportLocalClaudeAuth(ctx, "")
	}
}

func (s *AppService) setAutoImportSkipped(canonicalProvider string, skipped bool) {
	p := provider.Normalize(canonicalProvider)
	if p == "" {
		return
	}
	s.mu.Lock()
	changed := s.cfg.IsAutoImportSkipped(p) != skipped
	if changed {
		s.cfg.SetAutoImportSkipped(p, skipped)
	}
	s.mu.Unlock()
	if changed {
		_ = s.saveCurrentConfig()
	}
}

func (s *AppService) ListLocalCredentials() ([]cpa.CredentialSummary, error) {
	eng := s.runtimeEngine()
	if eng == nil {
		return []cpa.CredentialSummary{}, nil
	}
	return eng.ListCredentials(), nil
}

func (s *AppService) RemoveLocalCredential(name string) error {
	eng := s.runtimeEngine()
	if eng == nil {
		return errors.New("embedded cpa engine unavailable")
	}
	trimmed := strings.TrimSpace(name)
	var removedProvider string
	for _, cred := range eng.ListCredentials() {
		if cred.FileName == trimmed || cred.ID == trimmed {
			removedProvider = provider.Normalize(cred.Provider)
			break
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := eng.DeleteCredential(ctx, name); err != nil {
		return err
	}

	// If the user explicitly removed the last credential for a provider, remember
	// that choice so restarting EmberMesh respects zero-credential borrower mode.
	if removedProvider != "" {
		stillHas := false
		for _, cred := range eng.ListCredentials() {
			if provider.Normalize(cred.Provider) == removedProvider {
				stillHas = true
				break
			}
		}
		if !stillHas {
			s.setAutoImportSkipped(removedProvider, true)
		}
	}

	s.emitMeshSnapshot()
	return nil
}

func (s *AppService) GetAgentConfigSnippets() ([]agentcfg.AgentSnippet, error) {
	cfg := s.GetConfig()
	return agentcfg.GetSnippets(cfg.LocalGatewayPort, cfg.LocalGatewayAPIKey), nil
}

func (s *AppService) ApplyAgentConfig(agentType string) (*agentcfg.ApplyResult, error) {
	cfg := s.GetConfig()
	res, err := agentcfg.Apply(agentType, "", cfg.LocalGatewayPort, cfg.LocalGatewayAPIKey)
	if err != nil {
		return nil, err
	}
	eng := s.runtimeEngine()
	if res != nil && res.Applied && eng != nil && strings.EqualFold(strings.TrimSpace(agentType), provider.Codex) {
		hasCodex := false
		for _, cred := range eng.ListCredentials() {
			if provider.Normalize(cred.Provider) == provider.Codex {
				hasCodex = true
				break
			}
		}
		if !hasCodex {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			if errImport := eng.ImportLocalCodexAuth(ctx, ""); errImport == nil {
				s.setAutoImportSkipped(provider.Codex, false)
				if col := s.runtimeCollector(); col != nil {
					col.RefreshActiveNow(ctx)
				}
				s.emitMeshSnapshot()
				res.Message += "（已自动同步导入本机 ~/.codex/auth.json 凭证）"
			}
			cancel()
		}
	}
	return res, nil
}
