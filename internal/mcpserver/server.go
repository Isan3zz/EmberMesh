package mcpserver

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

//go:embed panel.html
var panelHTML string

//go:embed mcp-bridge.mjs
var bridgeMJS string

// PanelHTML returns the bundled single-file SEP-1865 MCP App HTML.
func PanelHTML() string {
	return panelHTML
}

// BridgeMJS returns the zero-dependency Node.js stdio-to-HTTP auto-wake MCP bridge script.
func BridgeMJS() string {
	return bridgeMJS
}

const (
	AppResourceURI  = "ui://embermesh/panel.html"
	AppResourceMIME = "text/html;profile=mcp-app"
	ServerName      = "embermesh"
	ServerVersion   = "0.1.0"
	SessionIDValue  = "embermesh-local"
)

var activeResourceURI = func() string {
	sum := sha256.Sum256([]byte(panelHTML))
	return fmt.Sprintf("ui://embermesh/panel-%x.html", sum[:4])
}()

// ActiveResourceURI returns the content-hashed ui:// URI for the bundled panel HTML
// so MCP App hosts bust stale iframe/resource caches across binary upgrades.
func ActiveResourceURI() string {
	return activeResourceURI
}

func isPanelResourceURI(uri string) bool {
	if uri == AppResourceURI || uri == activeResourceURI {
		return true
	}
	return strings.HasPrefix(uri, "ui://embermesh/panel-") && strings.HasSuffix(uri, ".html")
}

// Controller decouples the MCP server from internal/app to avoid circular imports.
type Controller interface {
	MCPSnapshot(forceRefresh bool) (summaryText string, structured any, err error)
	MCPSwitchRoute(mode, targetNode string) (summaryText string, structured any, err error)
	MCPSetLending(lendingMode string, killBorrowed bool) (summaryText string, structured any, err error)
}

// Server implements a zero-dependency Streamable HTTP MCP (2025-03-26 / 2025-06-18)
// and SEP-1865 MCP Apps server mounted directly on 127.0.0.1:17890/mcp.
type Server struct {
	ctrl Controller
}

func New(ctrl Controller) *Server {
	return &Server{ctrl: ctrl}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Mcp-Session-Id", SessionIDValue)

	switch r.Method {
	case http.MethodOptions:
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodGet:
		// Streamable HTTP spec allows 405 when server does not offer unsolicited GET SSE streams.
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	case http.MethodPost:
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeRPCError(w, nil, -32700, "failed to read request body")
		return
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		writeRPCError(w, nil, -32700, "empty request body")
		return
	}

	if trimmed[0] == '[' {
		var batch []rpcRequest
		if err := json.Unmarshal(trimmed, &batch); err != nil {
			writeRPCError(w, nil, -32700, "invalid JSON-RPC batch")
			return
		}
		responses := make([]rpcResponse, 0, len(batch))
		for _, req := range batch {
			if resp, hasResp := s.handleSingle(req); hasResp {
				responses = append(responses, resp)
			}
		}
		if len(responses) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(responses)
		return
	}

	var req rpcRequest
	if err := json.Unmarshal(trimmed, &req); err != nil {
		writeRPCError(w, nil, -32700, "invalid JSON-RPC object")
		return
	}
	resp, hasResp := s.handleSingle(req)
	if !hasResp {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) handleSingle(req rpcRequest) (rpcResponse, bool) {
	// Notifications have no ID and expect HTTP 202 with no JSON-RPC response body.
	isNotification := len(bytes.TrimSpace(req.ID)) == 0 || bytes.Equal(bytes.TrimSpace(req.ID), []byte("null"))
	if strings.HasPrefix(req.Method, "notifications/") {
		return rpcResponse{}, false
	}

	var result any
	var rErr *rpcError

	switch req.Method {
	case "initialize":
		result = s.handleInitialize(req.Params)
	case "ping":
		result = map[string]any{}
	case "prompts/list":
		result = map[string]any{"prompts": []any{}}
	case "resources/templates/list":
		result = map[string]any{"resourceTemplates": []any{}}
	case "resources/list":
		result = s.handleResourcesList()
	case "resources/read":
		result, rErr = s.handleResourcesRead(req.Params)
	case "tools/list":
		result = s.handleToolsList()
	case "tools/call":
		result, rErr = s.handleToolsCall(req.Params)
	default:
		rErr = &rpcError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)}
	}

	if isNotification {
		return rpcResponse{}, false
	}
	return rpcResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result:  result,
		Error:   rErr,
	}, true
}

func (s *Server) handleInitialize(rawParams json.RawMessage) map[string]any {
	var params struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(rawParams, &params)

	version := "2025-03-26"
	switch strings.TrimSpace(params.ProtocolVersion) {
	case "2025-06-18", "2025-03-26", "2024-11-05":
		version = strings.TrimSpace(params.ProtocolVersion)
	}

	return map[string]any{
		"protocolVersion": version,
		"capabilities": map[string]any{
			"tools":     map[string]any{"listChanged": false},
			"resources": map[string]any{"subscribe": false, "listChanged": false},
			"extensions": map[string]any{
				"io.modelcontextprotocol/ui": map[string]any{
					"mimeTypes": []string{AppResourceMIME},
				},
			},
		},
		"serverInfo": map[string]any{
			"name":    ServerName,
			"version": ServerVersion,
		},
	}
}

func (s *Server) handleResourcesList() map[string]any {
	return map[string]any{
		"resources": []map[string]any{
			{
				"uri":         activeResourceURI,
				"name":        "EmberMesh Quota & Routing Dashboard",
				"description": "Live EmberMesh quota source attribution (local vs remote peer), 5h/weekly bars, and 1-click routing switcher.",
				"mimeType":    AppResourceMIME,
				"_meta": map[string]any{
					"ui": map[string]any{
						"prefersBorder": false,
					},
					"com.google.antigravity/ui": map[string]any{
						"scrollable": false,
					},
				},
			},
		},
	}
}

func (s *Server) handleResourcesRead(rawParams json.RawMessage) (any, *rpcError) {
	var params struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(rawParams, &params); err != nil || strings.TrimSpace(params.URI) == "" {
		return nil, &rpcError{Code: -32602, Message: "uri parameter is required"}
	}
	reqURI := strings.TrimSpace(params.URI)
	if !isPanelResourceURI(reqURI) {
		return nil, &rpcError{Code: -32002, Message: "resource not found: " + params.URI}
	}
	return map[string]any{
		"contents": []map[string]any{
			{
				"uri":      reqURI,
				"mimeType": AppResourceMIME,
				"text":     panelHTML,
				"_meta": map[string]any{
					"ui": map[string]any{
						"prefersBorder": false,
					},
					"com.google.antigravity/ui": map[string]any{
						"scrollable": false,
					},
				},
			},
		},
	}, nil
}

func (s *Server) handleToolsList() map[string]any {
	return map[string]any{
		"tools": []map[string]any{
			{
				"name":        "embermesh_dashboard",
				"title":       "EmberMesh 算力看板",
				"description": "Inspect live EmberMesh quota source attribution (whether requests consume local quota or a remote peer's quota), 5h/7d remaining quotas across all discovered nodes, recent request history, and open the live EmberMesh control panel.",
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"refresh": map[string]any{
							"type":        "boolean",
							"description": "Set true to trigger an active upstream quota refresh (debounced).",
						},
					},
				},
				"_meta": map[string]any{
					"ui": map[string]any{
						"resourceUri": activeResourceURI,
						"visibility":  []string{"model", "app"},
					},
					"com.google.antigravity/ui": map[string]any{
						"entrypoints": []map[string]any{
							{"type": "aux_pane", "title": "EmberMesh"},
							{"type": "global", "title": "EmberMesh"},
						},
					},
				},
			},
			{
				"name":        "embermesh_switch_route",
				"title":       "切换 EmberMesh 路由或算力节点",
				"description": "Switch EmberMesh routing strategy ('manual', 'failover', or 'smart_burn') and/or target compute node ('self' or a remote peer node_id/hostname).",
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"mode": map[string]any{
							"type":        "string",
							"enum":        []string{"manual", "failover", "smart_burn"},
							"description": "Routing strategy: manual, failover, or smart_burn (prioritize active expiring windows).",
						},
						"target_node": map[string]any{
							"type":        "string",
							"description": "Target node ID or hostname (e.g. 'self' or 'em-home-pc').",
						},
					},
				},
				"_meta": map[string]any{
					"ui": map[string]any{
						"visibility": []string{"model", "app"},
					},
				},
			},
			{
				"name":        "embermesh_set_lending",
				"title":       "修改本机出借主权策略",
				"description": "Update local sovereign lending mode ('locked', 'shared_with_reserve', or 'expiring_only') or immediately kill active external borrowed streams (kill_borrowed=true).",
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"lending_mode": map[string]any{
							"type": "string",
							"enum": []string{"locked", "shared_with_reserve", "expiring_only"},
						},
						"kill_borrowed": map[string]any{
							"type":        "boolean",
							"description": "Set true to immediately terminate all in-flight borrowed streams and lock lending.",
						},
					},
				},
				"_meta": map[string]any{
					"ui": map[string]any{
						"visibility": []string{"model", "app"},
					},
				},
			},
			{
				"name":        "embermesh_app_poll",
				"title":       "Poll Live EmberMesh Snapshot",
				"description": "App-only live polling tool for refreshing the embedded EmberMesh dashboard.",
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"refresh": map[string]any{
							"type":        "boolean",
							"description": "Set true when user clicks Refresh to force an active upstream quota check.",
						},
					},
				},
				"_meta": map[string]any{
					"ui": map[string]any{
						"visibility": []string{"app"},
					},
				},
			},
		},
	}
}

func (s *Server) handleToolsCall(rawParams json.RawMessage) (any, *rpcError) {
	if s.ctrl == nil {
		return nil, &rpcError{Code: -32603, Message: "embermesh controller unavailable"}
	}
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, &rpcError{Code: -32602, Message: "invalid tools/call params"}
	}

	var (
		text       string
		structured any
		err        error
	)

	switch strings.TrimSpace(params.Name) {
	case "embermesh_dashboard", "embermesh_app_poll":
		var args struct {
			Refresh bool `json:"refresh"`
		}
		if len(params.Arguments) > 0 {
			_ = json.Unmarshal(params.Arguments, &args)
		}
		text, structured, err = s.ctrl.MCPSnapshot(args.Refresh)
	case "embermesh_switch_route":
		var args struct {
			Mode       string `json:"mode"`
			TargetNode string `json:"target_node"`
		}
		if len(params.Arguments) > 0 {
			_ = json.Unmarshal(params.Arguments, &args)
		}
		text, structured, err = s.ctrl.MCPSwitchRoute(args.Mode, args.TargetNode)
	case "embermesh_set_lending":
		var args struct {
			LendingMode  string `json:"lending_mode"`
			KillBorrowed bool   `json:"kill_borrowed"`
		}
		if len(params.Arguments) > 0 {
			_ = json.Unmarshal(params.Arguments, &args)
		}
		text, structured, err = s.ctrl.MCPSetLending(args.LendingMode, args.KillBorrowed)
	default:
		return nil, &rpcError{Code: -32601, Message: "unknown tool: " + params.Name}
	}

	if err != nil {
		return map[string]any{
			"isError": true,
			"content": []map[string]any{
				{"type": "text", "text": err.Error()},
			},
		}, nil
	}

	return map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": text},
		},
		"structuredContent": structured,
	}, nil
}

func writeRPCError(w http.ResponseWriter, id json.RawMessage, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: msg},
	})
}
