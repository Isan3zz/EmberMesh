package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"

	"embermesh/internal/gateway"
)

const maxControlBodyBytes = 1 << 20 // 1 MiB

// ControlHandler returns the authenticated HTTP handler serving /_embermesh/control/*
// with loopback Host, strict Origin, and constant-time Bearer control_token protection.
func (s *AppService) ControlHandler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /_embermesh/control/ping", s.handleControlPing)
	mux.HandleFunc("GET /_embermesh/control/snapshot", s.handleControlSnapshot)
	mux.HandleFunc("GET /_embermesh/control/config", s.handleControlConfig)
	mux.HandleFunc("GET /_embermesh/control/events", s.handleControlEventsSSE)

	mux.HandleFunc("PUT /_embermesh/control/sessions/{id}/route", s.handleControlPutSessionRoute)
	mux.HandleFunc("DELETE /_embermesh/control/sessions/{id}/route", s.handleControlDeleteSessionRoute)
	mux.HandleFunc("GET /_embermesh/control/sessions", s.handleControlListSessions)

	mux.HandleFunc("PUT /_embermesh/control/theme", s.handleControlPutTheme)
	mux.HandleFunc("PUT /_embermesh/control/routing", s.handleControlPutRouting)
	mux.HandleFunc("PUT /_embermesh/control/provider-routing", s.handleControlPutProviderRouting)
	mux.HandleFunc("DELETE /_embermesh/control/provider-routing/{provider}", s.handleControlDeleteProviderRouting)
	mux.HandleFunc("PATCH /_embermesh/control/lending", s.handleControlPatchLending)
	mux.HandleFunc("PUT /_embermesh/control/lending", s.handleControlPutLending)
	mux.HandleFunc("POST /_embermesh/control/kill-borrowed", s.handleControlKillBorrowed)
	mux.HandleFunc("POST /_embermesh/control/refresh", s.handleControlRefresh)
	mux.HandleFunc("POST /_embermesh/control/approve-nodes", s.handleControlApproveNodes)
	mux.HandleFunc("POST /_embermesh/control/peers/{id}/block", s.handleControlBlockPeer)
	mux.HandleFunc("PUT /_embermesh/control/nodes/{id}/alias", s.handleControlPutNodeAlias)
	mux.HandleFunc("PUT /_embermesh/control/network", s.handleControlPutNetwork)
	mux.HandleFunc("POST /_embermesh/control/tailscale/login", s.handleControlTailscaleLogin)
	mux.HandleFunc("POST /_embermesh/control/tailscale/logout", s.handleControlTailscaleLogout)

	mux.HandleFunc("GET /_embermesh/control/credentials", s.handleControlListCredentials)
	mux.HandleFunc("GET /_embermesh/control/credentials/detect", s.handleControlDetectCredentials)
	mux.HandleFunc("POST /_embermesh/control/credentials/sync", s.handleControlSyncCredentials)
	mux.HandleFunc("DELETE /_embermesh/control/credentials/{name}", s.handleControlDeleteCredential)
	mux.HandleFunc("POST /_embermesh/control/oauth/start", s.handleControlOAuthStart)
	mux.HandleFunc("GET /_embermesh/control/oauth/status", s.handleControlOAuthStatus)
	mux.HandleFunc("POST /_embermesh/control/oauth/callback", s.handleControlOAuthCallback)

	mux.HandleFunc("GET /_embermesh/control/agents/snippets", s.handleControlAgentSnippets)
	mux.HandleFunc("POST /_embermesh/control/agents/apply", s.handleControlApplyAgent)

	return gateway.ControlAuthMiddleware(s.ControlToken, mux)
}

func (s *AppService) handleControlPing(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	role := s.kernelRole
	if role == "" {
		role = "node"
	}
	s.mu.RUnlock()
	snap := s.buildSnapshot()
	writeControlJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"pid":          os.Getpid(),
		"role":         role,
		"version":      AppVersion,
		"gateway_addr": snap.GatewayAddr,
	})
}

func (s *AppService) handleControlSnapshot(w http.ResponseWriter, _ *http.Request) {
	writeControlJSON(w, http.StatusOK, s.buildSnapshot())
}

func (s *AppService) handleControlConfig(w http.ResponseWriter, _ *http.Request) {
	cfg := s.GetConfig()
	cfg.TailscaleAuthKey = ""
	cfg.LocalGatewayAPIKey = ""
	writeControlJSON(w, http.StatusOK, cfg)
}

func (s *AppService) handleControlPutSessionRoute(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeControlError(w, http.StatusBadRequest, "invalid_request", "session id is required")
		return
	}
	var pol gateway.SessionRoutePolicy
	if err := decodeControlJSON(w, r, &pol); err != nil {
		writeControlError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if _, ok := gateway.ParseSessionRouteScope(string(pol.Scope)); !ok {
		writeControlError(w, http.StatusBadRequest, "invalid_scope", "unsupported session route scope")
		return
	}
	pol.SessionID = id
	saved := s.SetSessionRoute(pol)
	saved.SessionToken = ""
	writeControlJSON(w, http.StatusOK, saved)
}

func (s *AppService) handleControlDeleteSessionRoute(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeControlError(w, http.StatusBadRequest, "invalid_request", "session id is required")
		return
	}
	s.DeleteSessionRoute(id)
	writeControlJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *AppService) handleControlListSessions(w http.ResponseWriter, _ *http.Request) {
	writeControlJSON(w, http.StatusOK, s.ListSessionRoutes())
}

func (s *AppService) handleControlPutTheme(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ThemeMode string `json:"theme_mode"`
	}
	if err := decodeControlJSON(w, r, &body); err != nil {
		writeControlError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if err := s.SetThemeMode(body.ThemeMode); err != nil {
		writeControlError(w, http.StatusBadRequest, "invalid_theme", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, map[string]any{"ok": true, "theme_mode": s.GetConfig().ThemeMode})
}

func (s *AppService) handleControlPutRouting(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode            string `json:"mode"`
		TargetNodeID    string `json:"target_node_id"`
		ConfirmExternal bool   `json:"confirm_external"`
		ClearOverrides  bool   `json:"clear_overrides"`
	}
	if err := decodeControlJSON(w, r, &body); err != nil {
		writeControlError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	var err error
	if body.ClearOverrides {
		err = s.SetUnifiedRoutingPolicy(body.Mode, body.TargetNodeID, body.ConfirmExternal)
	} else {
		err = s.SetRoutingPolicy(body.Mode, body.TargetNodeID, body.ConfirmExternal)
	}
	if err != nil {
		if errors.Is(err, ErrComplianceRequired) {
			writeControlError(w, http.StatusForbidden, "compliance_confirm_required", err.Error())
			return
		}
		writeControlError(w, http.StatusBadRequest, "routing_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, s.buildSnapshot())
}

func (s *AppService) handleControlPutProviderRouting(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Provider        string `json:"provider"`
		Mode            string `json:"mode"`
		TargetNodeID    string `json:"target_node_id"`
		ConfirmExternal bool   `json:"confirm_external"`
	}
	if err := decodeControlJSON(w, r, &body); err != nil {
		writeControlError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if err := s.SetProviderRoutingPolicy(body.Provider, body.Mode, body.TargetNodeID, body.ConfirmExternal); err != nil {
		if errors.Is(err, ErrComplianceRequired) {
			writeControlError(w, http.StatusForbidden, "compliance_confirm_required", err.Error())
			return
		}
		writeControlError(w, http.StatusBadRequest, "routing_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, s.buildSnapshot())
}

func (s *AppService) handleControlDeleteProviderRouting(w http.ResponseWriter, r *http.Request) {
	prov := strings.TrimSpace(r.PathValue("provider"))
	if strings.EqualFold(prov, "all") {
		prov = ""
	}
	if err := s.ClearProviderRoutingPolicy(prov); err != nil {
		writeControlError(w, http.StatusInternalServerError, "routing_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, s.buildSnapshot())
}

func (s *AppService) handleControlPatchLending(w http.ResponseWriter, r *http.Request) {
	var patch HostPolicyPatch
	if err := decodeControlJSON(w, r, &patch); err != nil {
		writeControlError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if err := s.PatchHostPolicy(patch); err != nil {
		writeControlError(w, http.StatusBadRequest, "policy_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, s.buildSnapshot())
}

func (s *AppService) handleControlPutLending(w http.ResponseWriter, r *http.Request) {
	var input HostPolicyInput
	if err := decodeControlJSON(w, r, &input); err != nil {
		writeControlError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if err := s.UpdateHostPolicy(input); err != nil {
		writeControlError(w, http.StatusBadRequest, "policy_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, s.buildSnapshot())
}

func (s *AppService) handleControlKillBorrowed(w http.ResponseWriter, _ *http.Request) {
	killed, err := s.KillBorrowedStreams()
	if err != nil {
		writeControlError(w, http.StatusInternalServerError, "kill_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, map[string]any{"killed_count": killed})
}

func (s *AppService) handleControlRefresh(w http.ResponseWriter, _ *http.Request) {
	snap, err := s.RefreshMesh()
	if err != nil {
		writeControlError(w, http.StatusInternalServerError, "refresh_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, snap)
}

func (s *AppService) handleControlApproveNodes(w http.ResponseWriter, r *http.Request) {
	var body struct {
		NodeIDs []string `json:"node_ids"`
	}
	if err := decodeControlJSON(w, r, &body); err != nil {
		writeControlError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if err := s.ApproveExternalNodes(body.NodeIDs); err != nil {
		writeControlError(w, http.StatusBadRequest, "approve_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, s.buildSnapshot())
}

func (s *AppService) handleControlBlockPeer(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		Blocked bool `json:"blocked"`
	}
	if err := decodeControlJSON(w, r, &body); err != nil {
		writeControlError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if err := s.SetPeerBlocked(id, body.Blocked); err != nil {
		writeControlError(w, http.StatusBadRequest, "block_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, s.buildSnapshot())
}

func (s *AppService) handleControlPutNodeAlias(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		Alias string `json:"alias"`
	}
	if err := decodeControlJSON(w, r, &body); err != nil {
		writeControlError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if err := s.SetNodeAlias(id, body.Alias); err != nil {
		writeControlError(w, http.StatusBadRequest, "alias_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, s.buildSnapshot())
}

func (s *AppService) handleControlPutNetwork(w http.ResponseWriter, r *http.Request) {
	var input NetworkConfigInput
	if err := decodeControlJSON(w, r, &input); err != nil {
		writeControlError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if err := s.UpdateNetworkConfig(input); err != nil {
		writeControlError(w, http.StatusBadRequest, "network_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, s.buildSnapshot())
}

func (s *AppService) handleControlTailscaleLogin(w http.ResponseWriter, _ *http.Request) {
	// Never open browser from kernel process on remote control request; caller GUI opens URL.
	authURL, err := s.StartTailscaleLogin(false)
	if err != nil {
		writeControlError(w, http.StatusServiceUnavailable, "login_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, map[string]any{"url": authURL})
}

func (s *AppService) handleControlTailscaleLogout(w http.ResponseWriter, _ *http.Request) {
	if err := s.LogoutTailscale(); err != nil {
		writeControlError(w, http.StatusServiceUnavailable, "logout_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, s.buildSnapshot())
}

func (s *AppService) handleControlListCredentials(w http.ResponseWriter, _ *http.Request) {
	creds, err := s.ListLocalCredentials()
	if err != nil {
		writeControlError(w, http.StatusInternalServerError, "credentials_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, creds)
}

func (s *AppService) handleControlDetectCredentials(w http.ResponseWriter, _ *http.Request) {
	detected, err := s.DetectLocalCredentials()
	if err != nil {
		writeControlError(w, http.StatusInternalServerError, "credentials_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, detected)
}

func (s *AppService) handleControlSyncCredentials(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Provider string `json:"provider"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeControlJSON(w, r, &body); err != nil {
			writeControlError(w, http.StatusBadRequest, "invalid_json", err.Error())
			return
		}
	}
	imported, err := s.SyncLocalCredentials(body.Provider)
	if err != nil {
		writeControlError(w, http.StatusBadRequest, "sync_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, map[string]any{"imported": imported})
}

func (s *AppService) handleControlDeleteCredential(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		writeControlError(w, http.StatusBadRequest, "invalid_request", "credential name is required")
		return
	}
	if err := s.RemoveLocalCredential(name); err != nil {
		writeControlError(w, http.StatusBadRequest, "delete_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *AppService) handleControlOAuthStart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Provider string `json:"provider"`
	}
	if err := decodeControlJSON(w, r, &body); err != nil {
		writeControlError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	// Kernel returns URL; active caller GUI invokes OpenURL.
	res, err := s.StartProviderOAuth(body.Provider, false)
	if err != nil {
		writeControlError(w, http.StatusBadRequest, "oauth_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, res)
}

func (s *AppService) handleControlOAuthStatus(w http.ResponseWriter, r *http.Request) {
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	if state == "" {
		writeControlError(w, http.StatusBadRequest, "invalid_request", "state query parameter is required")
		return
	}
	res, err := s.PollProviderOAuth(state)
	if err != nil {
		writeControlError(w, http.StatusBadRequest, "oauth_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, res)
}

func (s *AppService) handleControlOAuthCallback(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Provider    string `json:"provider"`
		State       string `json:"state"`
		RedirectURL string `json:"redirect_url"`
	}
	if err := decodeControlJSON(w, r, &body); err != nil {
		writeControlError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if err := s.SubmitProviderOAuthCallback(body.Provider, body.State, body.RedirectURL); err != nil {
		writeControlError(w, http.StatusBadRequest, "oauth_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *AppService) handleControlAgentSnippets(w http.ResponseWriter, _ *http.Request) {
	snippets, err := s.GetAgentConfigSnippets()
	if err != nil {
		writeControlError(w, http.StatusInternalServerError, "agent_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, snippets)
}

func (s *AppService) handleControlApplyAgent(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AgentType string `json:"agent_type"`
	}
	if err := decodeControlJSON(w, r, &body); err != nil {
		writeControlError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	res, err := s.ApplyAgentConfig(body.AgentType)
	if err != nil {
		writeControlError(w, http.StatusBadRequest, "agent_error", err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, res)
}

func decodeControlJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return errors.New("empty request body")
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxControlBodyBytes))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

func writeControlJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeControlError(w http.ResponseWriter, status int, errType, message string) {
	writeControlJSON(w, status, map[string]any{
		"error": map[string]any{
			"type":    errType,
			"message": message,
		},
	})
}
