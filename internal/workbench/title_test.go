package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"embermesh/internal/workbench/store"
)

func TestTitleCleaningAndSanitization(t *testing.T) {
	if got := cleanInitialThreadTitle("\n  # 检查C盘占用大头\n第二行忽略"); got != "检查C盘占用大头" {
		t.Fatalf("cleanInitialThreadTitle got %q", got)
	}
	if got := sanitizeGeneratedTitle("<think>先想想</think>\n标题：「C 盘空间排查与清理」。"); got != "C 盘空间排查与清理" {
		t.Fatalf("sanitizeGeneratedTitle got %q", got)
	}
	if got := pickTitleSummaryModel("claude", "claude-opus-4-7", []string{"claude-opus-4-7", "claude-haiku-4-5"}); got != "claude-haiku-4-5" {
		t.Fatalf("expected fastest haiku model picked, got %q", got)
	}
	if got := pickTitleSummaryModel("gemini", "gemini-4-neon-high", []string{"gemini-4-neon-high", "gemini-4-carbon"}); got != "gemini-4-carbon" {
		t.Fatalf("expected carbon/light model picked, got %q", got)
	}
}

func TestRequestSummaryTitleAndManualProtection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-key" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "“C 盘空间占用排查与清理”。"}},
			},
		})
	}))
	defer srv.Close()

	got, err := requestSummaryTitle(context.Background(), srv.URL, "test-key", "gemini-4-carbon", "检查c盘占用大头，梳理出哪些是可以删除的", "")
	if err != nil || got != "C 盘空间占用排查与清理" {
		t.Fatalf("unexpected summary title: got=%q err=%v", got, err)
	}

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.UpsertThread(store.ThreadMeta{AgentKind: "antigravity", Title: "占位标题", TitleSource: "placeholder"})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.MutateThread(th.ID, func(m *store.ThreadMeta) { m.UpdatedAtUnix = 12345 })

	svc := &StudioService{st: st}
	sink := newRecordingUISink()
	svc.AttachUI(sink)
	svc.applyThreadTitle(th.ID, "C 盘空间占用排查与清理", "auto")
	cur, _ := st.GetThread(th.ID)
	if cur.Title != "C 盘空间占用排查与清理" || cur.TitleSource != "auto" || cur.UpdatedAtUnix != 12345 {
		t.Fatalf("expected auto title applied without touching timestamp, got %+v", cur)
	}
	// Native harness title can upgrade auto title, but manual title is strictly protected.
	svc.applyThreadTitle(th.ID, "C 盘清理方案", "native")
	cur, _ = st.GetThread(th.ID)
	if cur.Title != "C 盘清理方案" || cur.TitleSource != "native" {
		t.Fatalf("expected native title upgrade, got %+v", cur)
	}
	_ = st.MutateThread(th.ID, func(m *store.ThreadMeta) { m.Title = "我的自定义标题"; m.TitleSource = "manual" })
	svc.applyThreadTitle(th.ID, "不应覆盖", "native")
	cur, _ = st.GetThread(th.ID)
	if cur.Title != "我的自定义标题" {
		t.Fatalf("manual title must never be overwritten, got %q", cur.Title)
	}
	sink.mu.Lock()
	titleCount := len(sink.titleUpdates)
	sink.mu.Unlock()
	if titleCount != 2 {
		t.Fatalf("expected 2 sink title updates (auto + native, none for blocked manual), got %d", titleCount)
	}
}

func TestTitleSessionRoutingEndpointAndToken(t *testing.T) {
	// 1. Thread with SessionID and SessionToken routes through /_s/<sid>~term with SessionToken.
	thWithSess := store.ThreadMeta{SessionID: "sess_abc", SessionToken: "tok_secret"}
	ep, tok := titleEndpointAndToken("http://127.0.0.1:17890/", "global-key", thWithSess)
	if ep != "http://127.0.0.1:17890/_s/sess_abc~term" || tok != "tok_secret" {
		t.Fatalf("unexpected session-routed title endpoint: ep=%q tok=%q", ep, tok)
	}

	// 2. Fallback to root gateway URL + LocalGatewayAPIKey when session credentials are absent.
	epFallback, tokFallback := titleEndpointAndToken("http://127.0.0.1:17890/", "global-key", store.ThreadMeta{})
	if epFallback != "http://127.0.0.1:17890" || tokFallback != "global-key" {
		t.Fatalf("unexpected fallback title endpoint: ep=%q tok=%q", epFallback, tokFallback)
	}

	// 3. End-to-end HTTP call via /_s/<sid>~term/v1/chat/completions honors SessionToken.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/_s/sess_abc~term/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer tok_secret" {
			http.Error(w, "bad session route", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "会话路由标题生成"}},
			},
		})
	}))
	defer srv.Close()

	routeBase, routeTok := titleEndpointAndToken(srv.URL, "global-key", thWithSess)
	got, err := requestSummaryTitle(context.Background(), routeBase, routeTok, "gemini-4-carbon", "帮我重构路由策略", "")
	if err != nil || got != "会话路由标题生成" {
		t.Fatalf("unexpected session-routed title result: got=%q err=%v", got, err)
	}
}
