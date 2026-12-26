package bridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"embermesh/internal/agentcfg"
	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/cpa"
	"embermesh/internal/gateway"
)

const (
	remoteReqTimeout      = 10 * time.Second
	remoteReconnectWindow = 2 * time.Second
)

// remoteBridge attaches Studio to an existing embermesh-node process over loopback HTTP + SSE.
type remoteBridge struct {
	dataDir   string
	openURL   func(string) error
	callbacks EventCallbacks

	httpClient *http.Client
	sseClient  *http.Client

	mu          sync.RWMutex
	baseURL     string
	token       string
	mode        Mode
	cachedCfg   config.Config
	hasBorrowed bool
	cancel      context.CancelFunc
	closed      bool
}

func tryConnectRemote(ctx context.Context, dataDir string, openURL func(string) error, cb EventCallbacks) (*remoteBridge, bool) {
	info, err := emapp.ReadRuntimeInfo(dataDir)
	if err != nil || info == nil || strings.TrimSpace(info.GatewayAddr) == "" || strings.TrimSpace(info.ControlToken) == "" {
		return nil, false
	}

	rb := &remoteBridge{
		dataDir:   dataDir,
		openURL:   openURL,
		callbacks: cb,
		baseURL:   "http://" + strings.TrimSpace(info.GatewayAddr),
		token:     strings.TrimSpace(info.ControlToken),
		mode:      ModeAttached,
		cachedCfg: config.Default(),
		httpClient: &http.Client{
			Timeout:   remoteReqTimeout,
			Transport: &http.Transport{Proxy: nil},
		},
		sseClient: &http.Client{
			Transport: &http.Transport{Proxy: nil},
		},
	}

	pingCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	if err := rb.ping(pingCtx); err != nil {
		return nil, false
	}

	// Prime cached config immediately so synchronous GetConfig() works on first paint.
	if cfg, err := rb.fetchConfig(pingCtx); err == nil {
		rb.mu.Lock()
		rb.cachedCfg = cfg
		rb.mu.Unlock()
	}

	sseCtx, sseCancel := context.WithCancel(context.Background())
	rb.cancel = sseCancel
	go rb.runSSELoop(sseCtx)
	return rb, true
}

func (r *remoteBridge) credentials() (baseURL, token string) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.baseURL, r.token
}

func (r *remoteBridge) refreshRuntimeInfoFromDisk() {
	info, err := emapp.ReadRuntimeInfo(r.dataDir)
	if err != nil || info == nil || info.GatewayAddr == "" || info.ControlToken == "" {
		return
	}
	r.mu.Lock()
	r.baseURL = "http://" + strings.TrimSpace(info.GatewayAddr)
	r.token = strings.TrimSpace(info.ControlToken)
	r.mu.Unlock()
}

func (r *remoteBridge) setMode(next Mode) {
	r.mu.Lock()
	changed := r.mode != next
	r.mode = next
	r.mu.Unlock()
	if changed && r.callbacks.OnModeChanged != nil {
		r.callbacks.OnModeChanged(next)
	}
}

func (r *remoteBridge) Mode() Mode {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.mode
}

func (r *remoteBridge) GatewayBaseURL() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.baseURL
}

func (r *remoteBridge) HasActiveBorrowedStreams() bool {
	// Attached Studio never hosts the kernel, so closing Studio never interrupts peer streams.
	return false
}

func (r *remoteBridge) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	cancel := r.cancel
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

func (r *remoteBridge) runSSELoop(ctx context.Context) {
	var disconnectedAt time.Time
	for {
		if ctx.Err() != nil {
			return
		}
		err := r.streamSSEOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if disconnectedAt.IsZero() {
				disconnectedAt = time.Now()
				r.setMode(ModeReconnecting)
			} else if time.Since(disconnectedAt) >= remoteReconnectWindow {
				r.setMode(ModeDegraded)
			}
			r.refreshRuntimeInfoFromDisk()
			wait := 400 * time.Millisecond
			if r.Mode() == ModeDegraded {
				wait = 2 * time.Second
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		} else {
			disconnectedAt = time.Time{}
		}
	}
}

func (r *remoteBridge) streamSSEOnce(ctx context.Context) error {
	baseURL, token := r.credentials()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/_embermesh/control/events", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "text/event-stream")

	resp, err := r.sseClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("sse status %d", resp.StatusCode)
	}

	r.setMode(ModeAttached)

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4<<20)

	var eventName string
	var dataBuf bytes.Buffer
	flush := func() {
		if eventName == "" && dataBuf.Len() == 0 {
			return
		}
		ev := eventName
		raw := append([]byte(nil), dataBuf.Bytes()...)
		eventName = ""
		dataBuf.Reset()
		if ev == "snapshot" {
			var snap emapp.MeshSnapshot
			if json.Unmarshal(raw, &snap) == nil {
				r.mu.Lock()
				r.hasBorrowed = len(snap.ActiveStreams) > 0
				r.mu.Unlock()
			}
		}
		dispatchControlEvent(ev, raw, r.callbacks)
	}

	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue // keepalive comment
		}
		if after, ok := strings.CutPrefix(line, "event:"); ok {
			eventName = strings.TrimSpace(after)
		} else if after, ok := strings.CutPrefix(line, "data:"); ok {
			if dataBuf.Len() > 0 {
				dataBuf.WriteByte('\n')
			}
			dataBuf.WriteString(strings.TrimSpace(after))
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return io.EOF
}

func (r *remoteBridge) doJSON(ctx context.Context, method, path string, reqBody, respBody any) error {
	baseURL, token := r.credentials()
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errPayload struct {
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &errPayload) == nil {
			if errPayload.Error.Type == "compliance_confirm_required" {
				return errors.New(emapp.ErrComplianceConfirmRequired)
			}
			if errPayload.Error.Message != "" {
				return errors.New(errPayload.Error.Message)
			}
		}
		return fmt.Errorf("control api %s %s failed: HTTP %d", method, path, resp.StatusCode)
	}
	if respBody != nil && len(raw) > 0 {
		return json.Unmarshal(raw, respBody)
	}
	return nil
}

func (r *remoteBridge) ping(ctx context.Context) error {
	var res struct {
		OK bool `json:"ok"`
	}
	if err := r.doJSON(ctx, http.MethodGet, "/_embermesh/control/ping", nil, &res); err != nil {
		return err
	}
	if !res.OK {
		return errors.New("ping returned ok=false")
	}
	return nil
}

func (r *remoteBridge) fetchConfig(ctx context.Context) (config.Config, error) {
	var cfg config.Config
	if err := r.doJSON(ctx, http.MethodGet, "/_embermesh/control/config", nil, &cfg); err != nil {
		return config.Default(), err
	}
	cfg.Normalize()
	return cfg, nil
}

func (r *remoteBridge) GetConfig() config.Config {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if cfg, err := r.fetchConfig(ctx); err == nil {
		r.mu.Lock()
		r.cachedCfg = cfg
		r.mu.Unlock()
		return cfg.Clone()
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.cachedCfg.Clone()
}

func (r *remoteBridge) GetMeshSnapshot() (*emapp.MeshSnapshot, error) {
	var snap emapp.MeshSnapshot
	if err := r.doJSON(context.Background(), http.MethodGet, "/_embermesh/control/snapshot", nil, &snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

func (r *remoteBridge) RefreshMesh() (*emapp.MeshSnapshot, error) {
	var snap emapp.MeshSnapshot
	if err := r.doJSON(context.Background(), http.MethodPost, "/_embermesh/control/refresh", nil, &snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

func (r *remoteBridge) SetThemeMode(mode string) error {
	return r.doJSON(context.Background(), http.MethodPut, "/_embermesh/control/theme", map[string]string{
		"theme_mode": mode,
	}, nil)
}

func (r *remoteBridge) SetRoutingPolicy(mode, targetNodeID string, confirmExternal bool) error {
	return r.doJSON(context.Background(), http.MethodPut, "/_embermesh/control/routing", map[string]any{
		"mode":             mode,
		"target_node_id":   targetNodeID,
		"confirm_external": confirmExternal,
	}, nil)
}

func (r *remoteBridge) SetUnifiedRoutingPolicy(mode, targetNodeID string, confirmExternal bool) error {
	return r.doJSON(context.Background(), http.MethodPut, "/_embermesh/control/routing", map[string]any{
		"mode":             mode,
		"target_node_id":   targetNodeID,
		"confirm_external": confirmExternal,
		"clear_overrides":  true,
	}, nil)
}

func (r *remoteBridge) SetProviderRoutingPolicy(provider, mode, targetNodeID string, confirmExternal bool) error {
	return r.doJSON(context.Background(), http.MethodPut, "/_embermesh/control/provider-routing", map[string]any{
		"provider":         provider,
		"mode":             mode,
		"target_node_id":   targetNodeID,
		"confirm_external": confirmExternal,
	}, nil)
}

func (r *remoteBridge) ClearProviderRoutingPolicy(provider string) error {
	p := strings.TrimSpace(provider)
	if p == "" {
		p = "all"
	}
	return r.doJSON(context.Background(), http.MethodDelete, "/_embermesh/control/provider-routing/"+url.PathEscape(p), nil, nil)
}

func (r *remoteBridge) PatchHostPolicy(patch emapp.HostPolicyPatch) error {
	return r.doJSON(context.Background(), http.MethodPatch, "/_embermesh/control/lending", patch, nil)
}

func (r *remoteBridge) KillBorrowedStreams() (int, error) {
	var res struct {
		KilledCount int `json:"killed_count"`
	}
	if err := r.doJSON(context.Background(), http.MethodPost, "/_embermesh/control/kill-borrowed", nil, &res); err != nil {
		return 0, err
	}
	return res.KilledCount, nil
}

func (r *remoteBridge) SetPeerBlocked(nodeID string, blocked bool) error {
	return r.doJSON(context.Background(), http.MethodPost, "/_embermesh/control/peers/"+url.PathEscape(nodeID)+"/block", map[string]bool{
		"blocked": blocked,
	}, nil)
}

func (r *remoteBridge) ApproveExternalNodes(nodeIDs []string) error {
	return r.doJSON(context.Background(), http.MethodPost, "/_embermesh/control/approve-nodes", map[string]any{
		"node_ids": nodeIDs,
	}, nil)
}

func (r *remoteBridge) SetNodeAlias(nodeID, alias string) error {
	return r.doJSON(context.Background(), http.MethodPut, "/_embermesh/control/nodes/"+url.PathEscape(nodeID)+"/alias", map[string]string{
		"alias": alias,
	}, nil)
}

func (r *remoteBridge) GeneratePairingSecret() (string, error) {
	var res struct {
		PairingSecret string `json:"pairing_secret"`
	}
	if err := r.doJSON(context.Background(), http.MethodPost, "/_embermesh/control/pairing-secret", nil, &res); err != nil {
		return "", err
	}
	return res.PairingSecret, nil
}

func (r *remoteBridge) UpdateNetworkConfig(input emapp.NetworkConfigInput) error {
	return r.doJSON(context.Background(), http.MethodPut, "/_embermesh/control/network", input, nil)
}

func (r *remoteBridge) StartTailscaleLogin(openBrowser bool) (string, error) {
	var res struct {
		URL string `json:"url"`
	}
	if err := r.doJSON(context.Background(), http.MethodPost, "/_embermesh/control/tailscale/login", nil, &res); err != nil {
		return "", err
	}
	if openBrowser && res.URL != "" && r.openURL != nil {
		_ = r.openURL(res.URL)
	}
	return res.URL, nil
}

func (r *remoteBridge) ListLocalCredentials() ([]cpa.CredentialSummary, error) {
	var res []cpa.CredentialSummary
	if err := r.doJSON(context.Background(), http.MethodGet, "/_embermesh/control/credentials", nil, &res); err != nil {
		return nil, err
	}
	return res, nil
}

func (r *remoteBridge) DetectLocalCredentials() ([]cpa.DetectedLocalAuth, error) {
	var res []cpa.DetectedLocalAuth
	if err := r.doJSON(context.Background(), http.MethodGet, "/_embermesh/control/credentials/detect", nil, &res); err != nil {
		return nil, err
	}
	return res, nil
}

func (r *remoteBridge) SyncLocalCredentials(provider string) ([]string, error) {
	var res struct {
		Imported []string `json:"imported"`
	}
	if err := r.doJSON(context.Background(), http.MethodPost, "/_embermesh/control/credentials/sync", map[string]string{
		"provider": provider,
	}, &res); err != nil {
		return nil, err
	}
	return res.Imported, nil
}

func (r *remoteBridge) RemoveLocalCredential(name string) error {
	return r.doJSON(context.Background(), http.MethodDelete, "/_embermesh/control/credentials/"+url.PathEscape(name), nil, nil)
}

func (r *remoteBridge) StartProviderOAuth(provider string, openBrowser bool) (*cpa.OAuthStartResult, error) {
	var res cpa.OAuthStartResult
	if err := r.doJSON(context.Background(), http.MethodPost, "/_embermesh/control/oauth/start", map[string]string{
		"provider": provider,
	}, &res); err != nil {
		return nil, err
	}
	if openBrowser && res.URL != "" && r.openURL != nil {
		_ = r.openURL(res.URL)
	}
	return &res, nil
}

func (r *remoteBridge) PollProviderOAuth(state string) (*cpa.OAuthStatusResult, error) {
	var res cpa.OAuthStatusResult
	if err := r.doJSON(context.Background(), http.MethodGet, "/_embermesh/control/oauth/status?state="+url.QueryEscape(state), nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (r *remoteBridge) SubmitProviderOAuthCallback(provider, state, redirectURL string) error {
	return r.doJSON(context.Background(), http.MethodPost, "/_embermesh/control/oauth/callback", map[string]string{
		"provider":     provider,
		"state":        state,
		"redirect_url": redirectURL,
	}, nil)
}

func (r *remoteBridge) GetAgentConfigSnippets() ([]agentcfg.AgentSnippet, error) {
	var res []agentcfg.AgentSnippet
	if err := r.doJSON(context.Background(), http.MethodGet, "/_embermesh/control/agents/snippets", nil, &res); err != nil {
		return nil, err
	}
	return res, nil
}

func (r *remoteBridge) ApplyAgentConfig(agentType string) (*agentcfg.ApplyResult, error) {
	var res agentcfg.ApplyResult
	if err := r.doJSON(context.Background(), http.MethodPost, "/_embermesh/control/agents/apply", map[string]string{
		"agent_type": agentType,
	}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (r *remoteBridge) SetSessionRoute(pol gateway.SessionRoutePolicy) (gateway.SessionRoutePolicy, error) {
	var out gateway.SessionRoutePolicy
	if err := r.doJSON(context.Background(), http.MethodPut, "/_embermesh/control/sessions/"+url.PathEscape(pol.SessionID)+"/route", pol, &out); err != nil {
		return gateway.SessionRoutePolicy{}, err
	}
	return out, nil
}

func (r *remoteBridge) DeleteSessionRoute(sessionID string) error {
	return r.doJSON(context.Background(), http.MethodDelete, "/_embermesh/control/sessions/"+url.PathEscape(sessionID)+"/route", nil, nil)
}

func (r *remoteBridge) ListSessionRoutes() ([]gateway.SessionRoutePolicy, error) {
	var out []gateway.SessionRoutePolicy
	if err := r.doJSON(context.Background(), http.MethodGet, "/_embermesh/control/sessions", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}
