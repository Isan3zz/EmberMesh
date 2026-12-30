package cpa

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdkconfig "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

func makeFakeJWT(t *testing.T, payload map[string]any) string {
	t.Helper()
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal jwt payload: %v", err)
	}
	body := base64.RawURLEncoding.EncodeToString(bodyBytes)
	return hdr + "." + body + ".sig"
}

func TestConvertCodexAuthJSONNestedWithJWT(t *testing.T) {
	idTok := makeFakeJWT(t, map[string]any{
		"email": "dev@example.com",
		"exp":   float64(1893456000),
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_plan_type":  "pro",
			"chatgpt_account_id": "acct-123",
		},
	})
	raw := []byte(`{
		"tokens": {
			"id_token": "` + idTok + `",
			"access_token": "at-xyz",
			"refresh_token": "rt-abc"
		},
		"last_refresh": "2026-12-24T10:00:00Z"
	}`)

	converted, filename, err := convertCodexAuthJSON(raw)
	if err != nil {
		t.Fatalf("convertCodexAuthJSON failed: %v", err)
	}
	if filename != "codex-dev-example-com.json" {
		t.Fatalf("unexpected filename: %s", filename)
	}
	var out map[string]any
	if err := json.Unmarshal(converted, &out); err != nil {
		t.Fatalf("unmarshal converted: %v", err)
	}
	if out["type"] != "codex" || out["email"] != "dev@example.com" || out["plan_type"] != "pro" || out["account_id"] != "acct-123" || out["access_token"] != "at-xyz" || out["refresh_token"] != "rt-abc" {
		t.Fatalf("unexpected converted codex json: %+v", out)
	}
}

func TestManagementClientEndpoints(t *testing.T) {
	const mgmtKey = "secret-mgmt-key"
	var uploadedFileName string
	var uploadedPayload []byte
	var lastProxyValue string
	var proxyDeleted bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+mgmtKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v8/management/oauth/auth-url":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["provider"] != "antigravity" || body["is_webui"] != true {
				t.Errorf("unexpected oauth start body: %+v", body)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok",
				"url":    "https://auth.example.com/login",
				"state":  "st-123",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/oauth/status":
			if r.URL.Query().Get("state") != "st-123" {
				t.Errorf("unexpected state query: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		case r.Method == http.MethodPost && r.URL.Path == "/v8/management/oauth/callback":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		case r.Method == http.MethodPost && r.URL.Path == "/v8/management/credentials":
			file, header, err := r.FormFile("file")
			if err != nil {
				t.Errorf("missing multipart file: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			defer file.Close()
			uploadedFileName = header.Filename
			uploadedPayload, _ = io.ReadAll(file)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		case r.Method == http.MethodPut && r.URL.Path == "/v0/management/proxy-url":
			var body struct {
				Value string `json:"value"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			lastProxyValue = body.Value
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		case r.Method == http.MethodDelete && r.URL.Path == "/v0/management/proxy-url":
			proxyDeleted = true
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		case r.Method == http.MethodPost && r.URL.Path == "/v8/management/requests/api-call":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status_code": 200,
				"header":      map[string][]string{"Content-Type": {"application/json"}},
				"body":        `{"ok":true}`,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	eng := &EmbeddedEngine{
		InternalMgmtKey: mgmtKey,
		baseURLOverride: srv.URL,
		mgmtClient:      srv.Client(),
	}

	ctx := context.Background()
	startRes, err := eng.StartOAuth(ctx, "gemini", "socks5://127.0.0.1:7890")
	if err != nil || startRes.State != "st-123" || startRes.Provider != "antigravity" {
		t.Fatalf("StartOAuth failed: res=%+v err=%v", startRes, err)
	}
	statusRes, err := eng.GetOAuthStatus(ctx, "st-123")
	if err != nil || statusRes.Status != "ok" {
		t.Fatalf("GetOAuthStatus failed: res=%+v err=%v", statusRes, err)
	}
	if err := eng.SubmitOAuthCallback(ctx, "codex", "st-123", "http://localhost:1455/auth/callback?code=abc&state=st-123"); err != nil {
		t.Fatalf("SubmitOAuthCallback failed: %v", err)
	}

	tmpAuth := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(tmpAuth, []byte(`{"tokens":{"access_token":"tok1","refresh_token":"ref1"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := eng.ImportLocalCodexAuth(ctx, tmpAuth); err != nil {
		t.Fatalf("ImportLocalCodexAuth failed: %v", err)
	}
	if uploadedFileName != "codex-imported.json" || !strings.Contains(string(uploadedPayload), `"type": "codex"`) {
		t.Fatalf("unexpected uploaded credential: name=%s body=%s", uploadedFileName, string(uploadedPayload))
	}

	if err := eng.UpdateUpstreamProxy(ctx, "socks5://127.0.0.1:7890"); err != nil || lastProxyValue != "socks5://127.0.0.1:7890" {
		t.Fatalf("UpdateUpstreamProxy set failed: err=%v val=%q", err, lastProxyValue)
	}
	if err := eng.UpdateUpstreamProxy(ctx, ""); err != nil || !proxyDeleted {
		t.Fatalf("UpdateUpstreamProxy clear failed: err=%v deleted=%v", err, proxyDeleted)
	}

	apiResp, err := eng.APICall(ctx, APICallRequest{
		AuthIndex: "idx-1",
		Method:    http.MethodGet,
		URL:       "https://chatgpt.com/backend-api/wham/usage",
	})
	if err != nil || apiResp.StatusCode != 200 || apiResp.Body != `{"ok":true}` {
		t.Fatalf("APICall failed: resp=%+v err=%v", apiResp, err)
	}
}

func TestNewEmbeddedEngineColdStart(t *testing.T) {
	baseDir := t.TempDir()
	eng, err := NewEmbeddedEngine(baseDir, "")
	if err != nil {
		t.Fatalf("NewEmbeddedEngine cold start failed: %v", err)
	}
	info, err := os.Stat(eng.ConfigPath)
	if err != nil || info.Size() == 0 {
		t.Fatalf("expected non-empty cpa-config.yaml at %s, err=%v", eng.ConfigPath, err)
	}
	loadedCfg, err := sdkconfig.LoadConfig(eng.ConfigPath)
	if err != nil {
		t.Fatalf("load generated cpa-config.yaml: %v", err)
	}
	if loadedCfg.Host != "127.0.0.1" {
		t.Fatalf("expected loopback host 127.0.0.1, got %q", loadedCfg.Host)
	}
	if loadedCfg.LoggingToFile || loadedCfg.RequestLog || !loadedCfg.CommercialMode {
		t.Fatalf("privacy invariant violated: logging_to_file=%v request_log=%v commercial_mode=%v",
			loadedCfg.LoggingToFile, loadedCfg.RequestLog, loadedCfg.CommercialMode)
	}
	if loadedCfg.RemoteManagement.AllowRemote || !loadedCfg.RemoteManagement.DisableControlPanel {
		t.Fatalf("management invariant violated: allow_remote=%v disable_control_panel=%v",
			loadedCfg.RemoteManagement.AllowRemote, loadedCfg.RemoteManagement.DisableControlPanel)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() {
		runDone <- eng.Run(ctx)
	}()

	waitCtx, waitCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer waitCancel()
	if err := eng.WaitReady(waitCtx); err != nil {
		cancel()
		t.Fatalf("embedded cpa failed to become ready: %v", err)
	}

	// Verify /v8/management/oauth/auth-url remains enabled (not 404) after Service.Run() -> UpdateClientsContext().
	var oauthResp struct {
		Status string `json:"status"`
		URL    string `json:"url"`
		State  string `json:"state"`
	}
	if err := eng.doMgmtJSON(waitCtx, http.MethodPost, "/v8/management/oauth/auth-url", map[string]any{
		"provider": "codex",
		"is_webui": false,
	}, &oauthResp); err != nil {
		cancel()
		t.Fatalf("real embedded /v8/management/oauth/auth-url failed: %v", err)
	}
	if oauthResp.URL == "" || oauthResp.State == "" {
		cancel()
		t.Fatalf("expected non-empty oauth url & state from real embedded cpa, got %+v", oauthResp)
	}

	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer shutdownCancel()
	_ = eng.Shutdown(shutdownCtx)
	<-runDone
}

func TestParseSystemProxyString(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"127.0.0.1:7897", "http://127.0.0.1:7897"},
		{"http=127.0.0.1:7890;https=127.0.0.1:7891", "http://127.0.0.1:7891"},
		{"http=127.0.0.1:7890;socks=127.0.0.1:1080", "http://127.0.0.1:7890"},
		{"socks=127.0.0.1:1080", "socks5://127.0.0.1:1080"},
		{"socks5://127.0.0.1:7897", "socks5://127.0.0.1:7897"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := parseSystemProxyString(tc.in); got != tc.want {
			t.Fatalf("parseSystemProxyString(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeCPAProviderAndCanonicalManagedProvider(t *testing.T) {
	cpaCases := []struct {
		in   string
		want string
	}{
		{"gemini", "antigravity"},
		{"gemini-cli", "antigravity"},
		{"antigravity", "antigravity"},
		{"anthropic", "claude"},
		{"claude", "claude"},
		{"openai", "codex"},
		{"codex", "codex"},
		{"github-copilot", "copilot"},
		{"copilot", "copilot"},
		{"  Custom ", "custom"},
		{"", ""},
	}
	for _, tc := range cpaCases {
		if got := NormalizeCPAProvider(tc.in); got != tc.want {
			t.Fatalf("NormalizeCPAProvider(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	canonCases := []struct {
		in   string
		want string
	}{
		{"antigravity", "gemini"},
		{"gemini-cli", "gemini"},
		{"openai", "codex"},
		{"anthropic", "claude"},
		{"github-copilot", "copilot"},
		{"", ""},
	}
	for _, tc := range canonCases {
		if got := canonicalManagedProvider(tc.in); got != tc.want {
			t.Fatalf("canonicalManagedProvider(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
