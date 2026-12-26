package mcpserver

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type fakeController struct {
	lastMode    string
	lastTarget  string
	lastLend    string
	lastKill    bool
	lastRefresh bool
}

func (f *fakeController) MCPSnapshot(forceRefresh bool) (string, any, error) {
	f.lastRefresh = forceRefresh
	return "EmberMesh OK: remote em-home-pc", map[string]any{"routing_mode": "smart_burn"}, nil
}

func (f *fakeController) MCPSwitchRoute(mode, targetNode string) (string, any, error) {
	f.lastMode = mode
	f.lastTarget = targetNode
	return "switched", map[string]any{"routing_mode": mode, "target_node_id": targetNode}, nil
}

func (f *fakeController) MCPSetLending(lendingMode string, killBorrowed bool) (string, any, error) {
	f.lastLend = lendingMode
	f.lastKill = killBorrowed
	return "updated", map[string]any{"lending_mode": lendingMode}, nil
}

func postRPC(t *testing.T, h http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890/mcp", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestStreamableHTTPMCPProtocol(t *testing.T) {
	ctrl := &fakeController{}
	srv := New(ctrl)

	// 1. Initialize
	rec := postRPC(t, srv, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("initialize expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"protocolVersion":"2025-06-18"`) ||
		!strings.Contains(rec.Body.String(), AppResourceMIME) {
		t.Fatalf("unexpected initialize body: %s", rec.Body.String())
	}

	// 2. Notification returns 202 Accepted
	recNotif := postRPC(t, srv, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if recNotif.Code != http.StatusAccepted {
		t.Fatalf("notification expected 202, got %d", recNotif.Code)
	}

	// 3. tools/list declares aux_pane + global entrypoints and ui:// resourceUri
	recTools := postRPC(t, srv, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if recTools.Code != http.StatusOK {
		t.Fatalf("tools/list expected 200, got %d", recTools.Code)
	}
	bodyStr := recTools.Body.String()
	for _, want := range []string{
		`"embermesh_dashboard"`,
		`"embermesh_switch_route"`,
		`"embermesh_set_lending"`,
		`"embermesh_app_poll"`,
		ActiveResourceURI(),
		`"aux_pane"`,
		`"global"`,
	} {
		if !strings.Contains(bodyStr, want) {
			t.Fatalf("tools/list missing %s: %s", want, bodyStr)
		}
	}

	// 4. resources/read serves bundled single-file MCP App HTML for both canonical and hashed URIs
	for _, targetURI := range []string{AppResourceURI, ActiveResourceURI()} {
		recRes := postRPC(t, srv, `{"jsonrpc":"2.0","id":3,"method":"resources/read","params":{"uri":"`+targetURI+`"}}`)
		var resPayload struct {
			Result struct {
				Contents []struct {
					URI      string `json:"uri"`
					MimeType string `json:"mimeType"`
					Text     string `json:"text"`
				} `json:"contents"`
			} `json:"result"`
		}
		if recRes.Code != http.StatusOK || json.Unmarshal(recRes.Body.Bytes(), &resPayload) != nil ||
			len(resPayload.Result.Contents) != 1 ||
			resPayload.Result.Contents[0].URI != targetURI ||
			resPayload.Result.Contents[0].MimeType != AppResourceMIME ||
			!strings.Contains(resPayload.Result.Contents[0].Text, "<!DOCTYPE html>") {
			t.Fatalf("resources/read(%s) invalid: code=%d", targetURI, recRes.Code)
		}
	}

	// 5. tools/call switch_route & set_lending
	recCall := postRPC(t, srv, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"embermesh_switch_route","arguments":{"mode":"smart_burn","target_node":"em-home"}}}`)
	if recCall.Code != http.StatusOK || ctrl.lastMode != "smart_burn" || ctrl.lastTarget != "em-home" {
		t.Fatalf("switch_route failed: code=%d ctrl=%+v", recCall.Code, ctrl)
	}

	recLend := postRPC(t, srv, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"embermesh_set_lending","arguments":{"lending_mode":"locked","kill_borrowed":true}}}`)
	if recLend.Code != http.StatusOK || ctrl.lastLend != "locked" || !ctrl.lastKill {
		t.Fatalf("set_lending failed: code=%d ctrl=%+v", recLend.Code, ctrl)
	}

	recRefresh := postRPC(t, srv, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"embermesh_app_poll","arguments":{"refresh":true}}}`)
	if recRefresh.Code != http.StatusOK || !ctrl.lastRefresh {
		t.Fatalf("app_poll refresh failed: code=%d ctrl=%+v", recRefresh.Code, ctrl)
	}

	var parsed map[string]any
	if err := json.Unmarshal(recCall.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid json response: %v", err)
	}
}

func runBridgeStdio(t *testing.T, scriptPath, mcpURL, input string) []map[string]any {
	t.Helper()
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}
	cmd := exec.Command(nodePath, scriptPath)
	cmd.Env = append(os.Environ(),
		"EMBERMESH_MCP_URL="+mcpURL,
		"EMBERMESH_NO_AUTOSTART=1",
	)
	cmd.Stdin = strings.NewReader(input)
	var out bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("node bridge failed: %v stderr=%s", err, stderr.String())
	}
	var results []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			preview := line
			if len(preview) > 300 {
				preview = preview[:300] + "..."
			}
			t.Fatalf("invalid JSON line from bridge (len=%d): %q err=%v", len(line), preview, err)
		}
		results = append(results, obj)
	}
	return results
}

func findByID(t *testing.T, items []map[string]any, id float64) map[string]any {
	t.Helper()
	for _, it := range items {
		if v, ok := it["id"].(float64); ok && v == id {
			return it
		}
	}
	t.Fatalf("missing response with id=%v in %d responses", id, len(items))
	return nil
}

func TestMCPBridgeStdioOfflineAndOnline(t *testing.T) {
	tmp := t.TempDir()
	scriptPath := filepath.Join(tmp, "mcp-bridge.mjs")
	if err := os.WriteFile(scriptPath, []byte(BridgeMJS()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "panel.html"), []byte(PanelHTML()), 0o644); err != nil {
		t.Fatal(err)
	}

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"ui://embermesh/panel.html"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"embermesh_dashboard","arguments":{}}}`,
	}, "\n") + "\n"

	// 1. Offline mode (closed loopback port): zero transport errors, graceful offline card payload.
	offlineRes := runBridgeStdio(t, scriptPath, "http://127.0.0.1:1/mcp", input)
	if len(offlineRes) != 3 {
		t.Fatalf("expected 3 responses (notification suppressed), got %d", len(offlineRes))
	}
	offRead := findByID(t, offlineRes, 2)
	offReadRes, _ := offRead["result"].(map[string]any)
	offContents, _ := offReadRes["contents"].([]any)
	if len(offContents) != 1 {
		t.Fatalf("expected 1 offline resource content, got %+v", offRead)
	}
	offHTML, _ := offContents[0].(map[string]any)["text"].(string)
	if !strings.Contains(offHTML, "<!DOCTYPE html>") || !strings.Contains(offHTML, "</html>") {
		t.Fatalf("offline panel.html truncated (len=%d)", len(offHTML))
	}

	offCall := findByID(t, offlineRes, 3)
	callResult, _ := offCall["result"].(map[string]any)
	sc, _ := callResult["structuredContent"].(map[string]any)
	if sc == nil || sc["offline"] != true {
		t.Fatalf("expected offline=true structuredContent, got %+v", offCall)
	}

	// 2. Online mode: transparently proxies to live Streamable HTTP server.
	ts := httptest.NewServer(New(&fakeController{}))
	defer ts.Close()
	onlineRes := runBridgeStdio(t, scriptPath, ts.URL, input)
	if len(onlineRes) != 3 {
		t.Fatalf("expected 3 online responses, got %d", len(onlineRes))
	}
	liveRead := findByID(t, onlineRes, 2)
	liveReadRes, _ := liveRead["result"].(map[string]any)
	liveContents, _ := liveReadRes["contents"].([]any)
	if len(liveContents) != 1 {
		t.Fatalf("expected 1 live resource content, got %+v", liveRead)
	}
	liveHTML, _ := liveContents[0].(map[string]any)["text"].(string)
	if !strings.Contains(liveHTML, "<!DOCTYPE html>") || !strings.Contains(liveHTML, "</html>") {
		t.Fatalf("live panel.html truncated (len=%d)", len(liveHTML))
	}

	liveCall := findByID(t, onlineRes, 3)
	liveResult, _ := liveCall["result"].(map[string]any)
	liveSC, _ := liveResult["structuredContent"].(map[string]any)
	if liveSC == nil || liveSC["routing_mode"] != "smart_burn" {
		t.Fatalf("expected proxied live structuredContent, got %+v", liveCall)
	}
}

func TestAntigravityArtifactsInSync(t *testing.T) {
	pairs := [][2]string{
		{"mcp-bridge.mjs", filepath.Join("..", "..", "integrations", "antigravity", "mcp-bridge.mjs")},
		{"panel.html", filepath.Join("..", "..", "integrations", "antigravity", "panel.html")},
	}
	for _, pair := range pairs {
		src, err := os.ReadFile(pair[0])
		if err != nil {
			t.Fatalf("read %s: %v", pair[0], err)
		}
		dst, err := os.ReadFile(pair[1])
		if err != nil {
			t.Fatalf("read %s: %v", pair[1], err)
		}
		// Compare ignoring CRLF vs LF differences so Windows checkout never causes false failures.
		normSrc := bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n"))
		normDst := bytes.ReplaceAll(dst, []byte("\r\n"), []byte("\n"))
		if !bytes.Equal(normSrc, normDst) {
			t.Fatalf("artifact drift detected: %s and %s differ; run `task build:mcp` or sync mcp-bridge.mjs", pair[0], pair[1])
		}
	}
}
