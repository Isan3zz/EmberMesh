package cpa

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type OAuthStartResult struct {
	Provider string `json:"provider"`
	Status   string `json:"status"`
	URL      string `json:"url"`
	State    string `json:"state"`
	Flow     string `json:"flow,omitempty"`
	UserCode string `json:"user_code,omitempty"`
}

type OAuthStatusResult struct {
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

type CredentialSummary struct {
	ID            string `json:"id"`
	FileName      string `json:"file_name"`
	Provider      string `json:"provider"`
	Label         string `json:"label,omitempty"`
	Email         string `json:"email,omitempty"`
	PlanType      string `json:"plan_type,omitempty"`
	Disabled      bool   `json:"disabled"`
	Unavailable   bool   `json:"unavailable"`
	UpdatedAtUnix int64  `json:"updated_at_unix"`
}

type APICallRequest struct {
	AuthIndex string            `json:"auth_index"`
	Method    string            `json:"method"`
	URL       string            `json:"url"`
	Header    map[string]string `json:"header,omitempty"`
	Data      string            `json:"data,omitempty"`
	ProxyURL  string            `json:"proxy_url,omitempty"`
}

type APICallResponse struct {
	StatusCode int                 `json:"status_code"`
	Header     map[string][]string `json:"header"`
	Body       string              `json:"body"`
}

// NormalizeCPAProvider maps UI-friendly provider aliases to CPA v8 OAuth provider keys.
func NormalizeCPAProvider(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "gemini", "gemini-cli", "antigravity":
		return "antigravity"
	case "claude", "anthropic":
		return "claude"
	case "codex", "openai":
		return "codex"
	case "copilot", "github-copilot":
		return "copilot"
	default:
		return strings.ToLower(strings.TrimSpace(provider))
	}
}

func (e *EmbeddedEngine) doMgmtJSON(ctx context.Context, method, path string, payload any, out any) error {
	if e == nil {
		return fmt.Errorf("embedded cpa engine is nil")
	}
	var bodyReader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, e.BaseURL()+path, bodyReader)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+e.InternalMgmtKey)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := e.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("management %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("read management response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errResp struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(respBytes, &errResp)
		msg := strings.TrimSpace(errResp.Error)
		if msg == "" {
			msg = strings.TrimSpace(errResp.Message)
		}
		if msg == "" {
			msg = strings.TrimSpace(string(respBytes))
		}
		return fmt.Errorf("management %s %s failed (%d): %s", method, path, resp.StatusCode, msg)
	}
	if out != nil && len(bytes.TrimSpace(respBytes)) > 0 {
		if err := json.Unmarshal(respBytes, out); err != nil {
			return fmt.Errorf("decode management response: %w", err)
		}
	}
	return nil
}

// StartOAuth initiates a non-blocking GUI OAuth flow via embedded CPA /v8/management.
func (e *EmbeddedEngine) StartOAuth(ctx context.Context, provider, proxyURL string) (*OAuthStartResult, error) {
	mapped := NormalizeCPAProvider(provider)
	if mapped == "" {
		return nil, fmt.Errorf("provider is required")
	}
	makeReqBody := func(isWebUI bool) map[string]any {
		body := map[string]any{
			"provider": mapped,
			"is_webui": isWebUI,
		}
		if trimmedProxy := strings.TrimSpace(proxyURL); trimmedProxy != "" {
			body["proxy_url"] = trimmedProxy
		}
		return body
	}
	var rawResp struct {
		Status   string `json:"status"`
		URL      string `json:"url"`
		State    string `json:"state"`
		Flow     string `json:"flow"`
		UserCode string `json:"user_code"`
		Error    string `json:"error"`
	}
	err := e.doMgmtJSON(ctx, http.MethodPost, "/v8/management/oauth/auth-url", makeReqBody(true), &rawResp)
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "failed to start callback server") {
		// Fallback when the local callback port (e.g. 1455 / 54545) is temporarily occupied by another CLI.
		rawResp = struct {
			Status   string `json:"status"`
			URL      string `json:"url"`
			State    string `json:"state"`
			Flow     string `json:"flow"`
			UserCode string `json:"user_code"`
			Error    string `json:"error"`
		}{}
		err = e.doMgmtJSON(ctx, http.MethodPost, "/v8/management/oauth/auth-url", makeReqBody(false), &rawResp)
	}
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(rawResp.Status, "error") || rawResp.Error != "" {
		return nil, fmt.Errorf("start oauth %s: %s", mapped, rawResp.Error)
	}
	return &OAuthStartResult{
		Provider: mapped,
		Status:   rawResp.Status,
		URL:      rawResp.URL,
		State:    rawResp.State,
		Flow:     rawResp.Flow,
		UserCode: rawResp.UserCode,
	}, nil
}

// GetOAuthStatus polls the embedded CPA OAuth session status for the given state token.
func (e *EmbeddedEngine) GetOAuthStatus(ctx context.Context, state string) (*OAuthStatusResult, error) {
	trimmed := strings.TrimSpace(state)
	if trimmed == "" {
		return nil, fmt.Errorf("oauth state is required")
	}
	var res OAuthStatusResult
	path := "/v8/management/oauth/status?state=" + url.QueryEscape(trimmed)
	if err := e.doMgmtJSON(ctx, http.MethodGet, path, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// SubmitOAuthCallback forwards a manually pasted browser redirect URL to CPA.
func (e *EmbeddedEngine) SubmitOAuthCallback(ctx context.Context, provider, state, redirectURL string) error {
	trimmedState := strings.TrimSpace(state)
	reqBody := map[string]string{
		"state":        trimmedState,
		"redirect_url": strings.TrimSpace(redirectURL),
	}
	// When state is present, omit provider so CPA resolves the exact session provider
	// (e.g. "anthropic" for Claude) without risking alias mismatch.
	if trimmedState == "" {
		reqBody["provider"] = NormalizeCPAProvider(provider)
	}
	return e.doMgmtJSON(ctx, http.MethodPost, "/v8/management/oauth/callback", reqBody, nil)
}

// ImportLocalCodexAuth converts ~/.codex/auth.json (or customPath) into CPA's CodexTokenStorage
// JSON format and uploads it via POST /v8/management/credentials.
func (e *EmbeddedEngine) ImportLocalCodexAuth(ctx context.Context, customPath string) error {
	srcPath := strings.TrimSpace(customPath)
	if srcPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("resolve home dir: %w", err)
		}
		srcPath = filepath.Join(home, ".codex", "auth.json")
	}
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		return fmt.Errorf("read codex auth file %s: %w", srcPath, err)
	}
	converted, filename, err := convertCodexAuthJSON(raw)
	if err != nil {
		return err
	}
	return e.uploadCredentialFile(ctx, filename, converted)
}

func convertCodexAuthJSON(raw []byte) ([]byte, string, error) {
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed == nil {
		return nil, "", fmt.Errorf("invalid codex auth.json format")
	}

	out := map[string]any{
		"type": "codex",
	}
	copyStr := func(src map[string]any, key string) string {
		if src == nil {
			return ""
		}
		if v, ok := src[key].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}

	// Official Codex CLI stores tokens nested under "tokens".
	var tokenSrc map[string]any
	if nested, ok := parsed["tokens"].(map[string]any); ok && nested != nil {
		tokenSrc = nested
	} else {
		tokenSrc = parsed
	}

	idToken := copyStr(tokenSrc, "id_token")
	accessToken := copyStr(tokenSrc, "access_token")
	refreshToken := copyStr(tokenSrc, "refresh_token")
	accountID := copyStr(tokenSrc, "account_id")
	if accountID == "" {
		accountID = copyStr(parsed, "account_id")
	}
	lastRefresh := copyStr(parsed, "last_refresh")
	if lastRefresh == "" {
		lastRefresh = copyStr(tokenSrc, "last_refresh")
	}
	if lastRefresh == "" {
		lastRefresh = time.Now().UTC().Format(time.RFC3339)
	}
	email := copyStr(parsed, "email")
	planType := copyStr(parsed, "plan_type")
	expired := copyStr(parsed, "expired")

	if accessToken == "" && refreshToken == "" {
		return nil, "", fmt.Errorf("codex auth.json contains neither access_token nor refresh_token")
	}

	// Extract email, plan_type, account_id, and expiration from JWT claims when absent.
	if claims := decodeJWTPayload(idToken); claims != nil {
		if email == "" {
			if eStr, ok := claims["email"].(string); ok {
				email = strings.TrimSpace(eStr)
			}
		}
		if authClaims, ok := claims["https://api.openai.com/auth"].(map[string]any); ok {
			if planType == "" {
				if p, ok := authClaims["chatgpt_plan_type"].(string); ok {
					planType = strings.TrimSpace(p)
				}
			}
			if accountID == "" {
				if aid, ok := authClaims["chatgpt_account_id"].(string); ok {
					accountID = strings.TrimSpace(aid)
				}
			}
		}
		if expired == "" {
			if expNum, ok := claims["exp"].(float64); ok && expNum > 0 {
				expired = time.Unix(int64(expNum), 0).UTC().Format(time.RFC3339)
			}
		}
	}
	if expired == "" {
		if claims := decodeJWTPayload(accessToken); claims != nil {
			if expNum, ok := claims["exp"].(float64); ok && expNum > 0 {
				expired = time.Unix(int64(expNum), 0).UTC().Format(time.RFC3339)
			}
		}
	}

	out["id_token"] = idToken
	out["access_token"] = accessToken
	out["refresh_token"] = refreshToken
	out["account_id"] = accountID
	out["last_refresh"] = lastRefresh
	if email != "" {
		out["email"] = email
	}
	if planType != "" {
		out["plan_type"] = planType
	}
	if expired != "" {
		out["expired"] = expired
	}

	encoded, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, "", fmt.Errorf("encode converted codex credential: %w", err)
	}
	filename := "codex-imported.json"
	if email != "" {
		safe := strings.NewReplacer("@", "-", ".", "-", "/", "-", "\\", "-", " ", "-").Replace(strings.ToLower(email))
		filename = "codex-" + safe + ".json"
	}
	return encoded, filename, nil
}

func decodeJWTPayload(token string) map[string]any {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) < 2 {
		return nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var claims map[string]any
	if err := json.Unmarshal(decoded, &claims); err != nil {
		return nil
	}
	return claims
}

func (e *EmbeddedEngine) uploadCredentialFile(ctx context.Context, filename string, data []byte) error {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return fmt.Errorf("create multipart form: %w", err)
	}
	if _, err := fw.Write(data); err != nil {
		return fmt.Errorf("write credential payload: %w", err)
	}
	if err := mw.Close(); err != nil {
		return fmt.Errorf("finalize multipart form: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.BaseURL()+"/v8/management/credentials", &buf)
	if err != nil {
		return fmt.Errorf("create upload request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+e.InternalMgmtKey)
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := e.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("upload credential: %w", err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("upload credential failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	return nil
}

// ListCredentials returns managed credentials directly from the shared in-memory CoreManager.
func (e *EmbeddedEngine) ListCredentials() []CredentialSummary {
	if e == nil || e.CoreManager == nil {
		return []CredentialSummary{}
	}
	auths := e.CoreManager.List()
	res := make([]CredentialSummary, 0, len(auths))
	for _, a := range auths {
		if a == nil {
			continue
		}
		summary := CredentialSummary{
			ID:            a.ID,
			FileName:      a.FileName,
			Provider:      strings.ToLower(strings.TrimSpace(a.Provider)),
			Label:         a.Label,
			Disabled:      a.Disabled,
			Unavailable:   a.Unavailable,
			UpdatedAtUnix: a.UpdatedAt.Unix(),
		}
		if summary.FileName == "" {
			summary.FileName = a.ID
		}
		if a.Metadata != nil {
			if email, ok := a.Metadata["email"].(string); ok {
				summary.Email = strings.TrimSpace(email)
			}
			if plan, ok := a.Metadata["plan_type"].(string); ok {
				summary.PlanType = strings.TrimSpace(plan)
			}
			if summary.PlanType == "" {
				for _, key := range []string{"paid_tier", "tier", "current_tier"} {
					if rawTier, ok := a.Metadata[key].(string); ok {
						if norm := normalizeCredentialTier(rawTier); norm != "" {
							summary.PlanType = norm
							break
						}
					}
				}
			}
		}
		res = append(res, summary)
	}
	return res
}

func normalizeCredentialTier(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(s, "ultra"):
		return "ultra"
	case strings.Contains(s, "pro"):
		return "pro"
	case strings.Contains(s, "plus"):
		return "plus"
	case strings.Contains(s, "team"):
		return "team"
	case strings.Contains(s, "enterprise"):
		return "enterprise"
	case strings.Contains(s, "free"):
		return "free"
	default:
		return ""
	}
}

// DeleteCredential removes a managed credential via CPA management API and cleans up local state.
func (e *EmbeddedEngine) DeleteCredential(ctx context.Context, name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return fmt.Errorf("credential name is required")
	}
	path := "/v8/management/credentials?name=" + url.QueryEscape(trimmed)
	err := e.doMgmtJSON(ctx, http.MethodDelete, path, nil, nil)
	if err == nil {
		return nil
	}
	// Fallback: direct removal from CoreManager and AuthDir if filename/id differs.
	if e.CoreManager != nil {
		e.CoreManager.Remove(ctx, trimmed)
	}
	if e.AuthDir != "" {
		base := filepath.Base(trimmed)
		if base != "." && base != string(filepath.Separator) {
			if rmErr := os.Remove(filepath.Join(e.AuthDir, base)); rmErr == nil {
				return nil
			}
		}
	}
	return err
}

// UpdateUpstreamProxy hot-updates CPA's outbound AI proxy URL without restarting the process.
func (e *EmbeddedEngine) UpdateUpstreamProxy(ctx context.Context, proxyURL string) error {
	trimmed := strings.TrimSpace(proxyURL)
	if trimmed == "" {
		return e.doMgmtJSON(ctx, http.MethodDelete, "/v0/management/proxy-url", nil, nil)
	}
	return e.doMgmtJSON(ctx, http.MethodPut, "/v0/management/proxy-url", map[string]string{
		"value": trimmed,
	}, nil)
}

// APICall executes an authenticated upstream HTTP call through CPA's token & proxy pipeline.
func (e *EmbeddedEngine) APICall(ctx context.Context, req APICallRequest) (*APICallResponse, error) {
	var resp APICallResponse
	if err := e.doMgmtJSON(ctx, http.MethodPost, "/v8/management/requests/api-call", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}
