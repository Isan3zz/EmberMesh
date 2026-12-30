package cpa

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

func TestConvertAntigravityLocalJSONWindowsSlimUnified(t *testing.T) {
	// Windows Generic Credential blobs strip id_token above 2560 bytes and preserve id_token_email + unified=true.
	raw := []byte(`{
		"token": {
			"access_token": "ya29.test-access-token-1234567890abcdef",
			"refresh_token": "1//0gtest-refresh-token-1234567890abcdef",
			"token_type": "Bearer",
			"expiry": "2026-12-25T18:00:00Z"
		},
		"id_token_email": "alice@example.com",
		"unified": true
	}`)

	converted, filename, email, err := convertAntigravityLocalJSON(raw, true, "my-gcp-project-01")
	if err != nil {
		t.Fatalf("convertAntigravityLocalJSON failed: %v", err)
	}
	if email != "alice@example.com" {
		t.Fatalf("unexpected email: %q", email)
	}
	if !strings.HasPrefix(filename, "antigravity-local-") || !strings.HasSuffix(filename, ".json") {
		t.Fatalf("unexpected filename: %q", filename)
	}

	var doc map[string]any
	if err := json.Unmarshal(converted, &doc); err != nil {
		t.Fatalf("unmarshal converted json: %v", err)
	}
	if doc["type"] != "antigravity" || doc["oauth_client"] != "unified" || doc["unified"] != true {
		t.Fatalf("unexpected unified metadata: %+v", doc)
	}
	if doc["project_id"] != "my-gcp-project-01" {
		t.Fatalf("expected project_id preserved, got %v", doc["project_id"])
	}
	if _, hasGranted := doc["aicode_scope_granted"]; hasGranted {
		t.Fatalf("aicode_scope_granted must be omitted when scope is absent so CPA can dynamically probe")
	}
}

func TestConvertAntigravityLocalJSONWithJWTSubject(t *testing.T) {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"109876543210987654321","email":"bob@gmail.com"}`))
	idTok := header + "." + payload + ".sig"

	raw, _ := json.Marshal(map[string]any{
		"token": map[string]any{
			"access_token":  "ya29.test-access-token-jwt-1234567890",
			"refresh_token": "1//0gtest-refresh-token-jwt-1234567890",
			"scope":         "https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/aicode",
		},
		"id_token": idTok,
	})

	converted, filename, email, err := convertAntigravityLocalJSON(raw, false, "")
	if err != nil {
		t.Fatalf("convertAntigravityLocalJSON failed: %v", err)
	}
	if email != "bob@gmail.com" {
		t.Fatalf("expected bob@gmail.com, got %q", email)
	}
	var doc map[string]any
	_ = json.Unmarshal(converted, &doc)
	binding, _ := doc["antigravity_account_binding"].(string)
	if len(binding) != 64 || filename != "antigravity-"+binding+".json" {
		t.Fatalf("expected 64-hex subject binding filename, got binding=%q filename=%q", binding, filename)
	}
	if doc["oauth_client"] != "consumer" || doc["aicode_scope_granted"] != true {
		t.Fatalf("unexpected consumer/aicode metadata: %+v", doc)
	}
}

func TestDecodeDarwinKeyringSecret(t *testing.T) {
	orig := `{"token":{"refresh_token":"1//abc"},"unified":true}`
	prefixed := goKeyringBase64Prefix + base64.StdEncoding.EncodeToString([]byte(orig))

	got, ok := decodeDarwinKeyringSecret(prefixed)
	if !ok || string(got) != orig {
		t.Fatalf("direct go-keyring-base64 decode failed: ok=%v got=%q", ok, string(got))
	}

	hexWrapped := hex.EncodeToString([]byte(prefixed))
	gotHex, okHex := decodeDarwinKeyringSecret(hexWrapped)
	if !okHex || string(gotHex) != orig {
		t.Fatalf("hex-wrapped go-keyring-base64 decode failed: ok=%v got=%q", okHex, string(gotHex))
	}
}

func TestExtractGoogleOAuthFromProtobuf(t *testing.T) {
	wantAT := "ya29.a0ARrdaM-test-access-token-value-1234567890"
	wantRT := "1//0gTestRefreshTokenValue1234567890abcdef"

	var inner []byte
	inner = protowire.AppendTag(inner, 1, protowire.BytesType)
	inner = protowire.AppendString(inner, wantAT)
	inner = protowire.AppendTag(inner, 3, protowire.BytesType)
	inner = protowire.AppendString(inner, wantRT)

	innerB64 := base64.StdEncoding.EncodeToString(inner)
	var outer []byte
	outer = protowire.AppendTag(outer, 6, protowire.BytesType)
	outer = protowire.AppendString(outer, innerB64)

	outerB64 := base64.StdEncoding.EncodeToString(outer)
	gotAT, gotRT := extractGoogleOAuthFromProtobuf([]byte(outerB64))
	if gotAT != wantAT || gotRT != wantRT {
		t.Fatalf("protobuf token extraction mismatch: got at=%q rt=%q", gotAT, gotRT)
	}
}

func TestConvertClaudeLocalJSON(t *testing.T) {
	creds := []byte(`{
		"claudeAiOauth": {
			"accessToken": "sk-ant-oat01-test-access",
			"refreshToken": "sk-ant-ort01-test-refresh",
			"expiresAt": 1800000000000,
			"subscriptionType": "max",
			"rateLimitTier": "default_claude_max_20x"
		}
	}`)
	profile := []byte(`{
		"oauthAccount": {
			"emailAddress": "dev@anthropic-user.example",
			"accountUuid": "acc-123",
			"organizationUuid": "org-456"
		}
	}`)

	converted, filename, email, plan, err := convertClaudeLocalJSON(creds, profile)
	if err != nil {
		t.Fatalf("convertClaudeLocalJSON failed: %v", err)
	}
	if email != "dev@anthropic-user.example" || plan != "max" || filename != "claude-dev-anthropic-user-example.json" {
		t.Fatalf("unexpected claude conversion outputs: email=%q plan=%q filename=%q", email, plan, filename)
	}
	var doc map[string]any
	_ = json.Unmarshal(converted, &doc)
	if doc["type"] != "claude" || doc["access_token"] != "sk-ant-oat01-test-access" || doc["refresh_token"] != "sk-ant-ort01-test-refresh" || doc["account_uuid"] != "acc-123" {
		t.Fatalf("unexpected claude converted json: %+v", doc)
	}
}

func TestMaskEmailHint(t *testing.T) {
	if got := maskEmailHint("ikxx266@gmail.com"); got != "ik***@gmail.com" {
		t.Fatalf("unexpected mask: %q", got)
	}
	if got := maskEmailHint("ab@test.io"); got != "a*@test.io" {
		t.Fatalf("unexpected short mask: %q", got)
	}
}

func TestIsLocalAuthImported(t *testing.T) {
	tests := []struct {
		name    string
		managed []CredentialSummary
		prov    string
		email   string
		want    bool
	}{
		{
			name:    "empty managed list",
			managed: nil,
			prov:    "claude",
			email:   "alice@example.com",
			want:    false,
		},
		{
			name:    "exact case-insensitive email match",
			managed: []CredentialSummary{{Provider: "anthropic", Email: "alice@example.com"}},
			prov:    "claude",
			email:   "ALICE@example.com",
			want:    true,
		},
		{
			name:    "distinct email not imported",
			managed: []CredentialSummary{{Provider: "claude", Email: "bob@example.com"}},
			prov:    "claude",
			email:   "alice@example.com",
			want:    false,
		},
		{
			name: "empty-email managed cred does not hide distinct local email when emailed cred exists",
			managed: []CredentialSummary{
				{Provider: "claude", Email: "bob@example.com"},
				{Provider: "claude", Email: ""},
			},
			prov:  "claude",
			email: "alice@example.com",
			want:  false,
		},
		{
			name:    "single legacy empty-email managed cred prevents duplicate nagging",
			managed: []CredentialSummary{{Provider: "claude", Email: ""}},
			prov:    "claude",
			email:   "alice@example.com",
			want:    true,
		},
		{
			name:    "local without email matches existing provider",
			managed: []CredentialSummary{{Provider: "claude", Email: "bob@example.com"}},
			prov:    "claude",
			email:   "",
			want:    true,
		},
		{
			name:    "other provider ignored",
			managed: []CredentialSummary{{Provider: "codex", Email: ""}},
			prov:    "claude",
			email:   "alice@example.com",
			want:    false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isLocalAuthImported(tc.managed, tc.prov, tc.email); got != tc.want {
				t.Fatalf("isLocalAuthImported(%+v, %q, %q) = %v, want %v", tc.managed, tc.prov, tc.email, got, tc.want)
			}
		})
	}
}

func TestDetectLocalCredentialsNeverLeaksRawTokens(t *testing.T) {
	var eng *EmbeddedEngine
	items := eng.DetectLocalCredentials(t.Context())
	for _, item := range items {
		for _, field := range []string{item.Provider, item.ClientName, item.Source, item.AccountHint} {
			for _, bad := range []string{"ya29.", "1//", "sk-ant-", "eyJ"} {
				if strings.Contains(field, bad) {
					t.Fatalf("raw token prefix %q leaked in DetectedLocalAuth: %+v", bad, item)
				}
			}
		}
		t.Logf("detected provider=%s client=%q source=%q hint=%q", item.Provider, item.ClientName, item.Source, item.AccountHint)
	}
}
