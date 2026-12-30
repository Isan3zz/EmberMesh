package cpa

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
)

const (
	antigravityKeyringService        = "gemini"
	antigravityKeyringUnifiedAccount = "antigravity-unified"
	antigravityKeyringLegacyAccount  = "antigravity"
	goKeyringBase64Prefix            = "go-keyring-base64:"
)

var gcpProjectIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{4,61}[a-z0-9]$`)

// DetectedLocalAuth describes a locally signed-in AI client credential discovered
// on disk or in the OS credential store without exposing raw tokens.
type DetectedLocalAuth struct {
	Provider        string `json:"provider"`
	ClientName      string `json:"client_name"`
	Source          string `json:"source"`
	AccountHint     string `json:"account_hint"`
	AlreadyImported bool   `json:"already_imported"`
}

// DetectLocalCredentials scans local Antigravity, Codex, and Claude Code credential
// stores (read-only) and compares them against already-managed embedded CPA accounts.
func (e *EmbeddedEngine) DetectLocalCredentials(ctx context.Context) []DetectedLocalAuth {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return []DetectedLocalAuth{}
	}
	managed := e.ListCredentials()
	out := make([]DetectedLocalAuth, 0, 3)

	if _, _, email, source, err := readLocalAntigravity(ctx, home); err == nil {
		hint := maskEmailHint(email)
		if hint == "" {
			hint = "Google 账号"
		}
		out = append(out, DetectedLocalAuth{
			Provider:        "gemini",
			ClientName:      "Google Antigravity",
			Source:          source,
			AccountHint:     hint,
			AlreadyImported: isLocalAuthImported(managed, "gemini", email),
		})
	}

	if _, _, email, planHint, source, err := readLocalCodex(home); err == nil {
		hint := maskEmailHint(email)
		if hint == "" && planHint != "" {
			hint = planHint
		}
		if hint == "" {
			hint = "ChatGPT 账号"
		}
		out = append(out, DetectedLocalAuth{
			Provider:        "codex",
			ClientName:      "OpenAI Codex",
			Source:          source,
			AccountHint:     hint,
			AlreadyImported: isLocalAuthImported(managed, "codex", email),
		})
	}

	if _, _, email, planHint, source, err := readLocalClaude(ctx, home, ""); err == nil {
		hint := maskEmailHint(email)
		if hint == "" && planHint != "" {
			hint = "Claude " + strings.ToUpper(planHint[:1]) + planHint[1:]
		}
		if hint == "" {
			hint = "Claude 账号"
		}
		out = append(out, DetectedLocalAuth{
			Provider:        "claude",
			ClientName:      "Claude Code",
			Source:          source,
			AccountHint:     hint,
			AlreadyImported: isLocalAuthImported(managed, "claude", email),
		})
	}

	return out
}

// ImportLocalAntigravityAuth reads the local Antigravity Desktop / CLI OAuth session
// (OS Keyring -> standalone token file -> legacy state.vscdb) and uploads it into embedded CPA.
func (e *EmbeddedEngine) ImportLocalAntigravityAuth(ctx context.Context) error {
	if e == nil {
		return errors.New("embedded cpa engine unavailable")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home dir: %w", err)
	}
	converted, filename, _, _, err := readLocalAntigravity(ctx, home)
	if err != nil {
		return err
	}
	return e.uploadCredentialFile(ctx, filename, converted)
}

// ImportLocalClaudeAuth reads ~/.claude/.credentials.json (or macOS Keychain fallback)
// and uploads it into embedded CPA.
func (e *EmbeddedEngine) ImportLocalClaudeAuth(ctx context.Context, customPath string) error {
	if e == nil {
		return errors.New("embedded cpa engine unavailable")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home dir: %w", err)
	}
	converted, filename, _, _, _, err := readLocalClaude(ctx, home, customPath)
	if err != nil {
		return err
	}
	return e.uploadCredentialFile(ctx, filename, converted)
}

func isLocalAuthImported(managed []CredentialSummary, canonicalProv, email string) bool {
	targetEmail := strings.ToLower(strings.TrimSpace(email))
	hasProvider := false
	hasManagedEmail := false
	hasManagedEmptyEmail := false
	for _, c := range managed {
		if canonicalManagedProvider(c.Provider) != canonicalProv {
			continue
		}
		hasProvider = true
		managedEmail := strings.TrimSpace(c.Email)
		if managedEmail != "" {
			hasManagedEmail = true
			if targetEmail != "" && strings.EqualFold(managedEmail, targetEmail) {
				return true
			}
		} else {
			hasManagedEmptyEmail = true
		}
	}
	// If the local source did not carry an email claim, treat provider presence as imported.
	if targetEmail == "" {
		return hasProvider
	}
	// Only fall back to an email-less managed credential when NO managed credential for this
	// provider carries an email (e.g. a single legacy import without an email claim).
	return !hasManagedEmail && hasManagedEmptyEmail
}

func canonicalManagedProvider(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "antigravity", "gemini", "gemini-cli":
		return "gemini"
	case "codex", "openai":
		return "codex"
	case "claude", "anthropic":
		return "claude"
	case "copilot", "github-copilot":
		return "copilot"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func readLocalCodex(homeDir string) ([]byte, string, string, string, string, error) {
	srcPath := filepath.Join(homeDir, ".codex", "auth.json")
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		return nil, "", "", "", "", err
	}
	converted, filename, err := convertCodexAuthJSON(raw)
	if err != nil {
		return nil, "", "", "", "", err
	}
	var meta struct {
		Email    string `json:"email"`
		PlanType string `json:"plan_type"`
	}
	_ = json.Unmarshal(converted, &meta)
	return converted, filename, strings.TrimSpace(meta.Email), strings.TrimSpace(meta.PlanType), "~/.codex/auth.json", nil
}

func readLocalAntigravity(ctx context.Context, homeDir string) ([]byte, string, string, string, error) {
	defaultProjectID := readLocalAntigravityProjectHint(homeDir)

	// 1. OS Keyring unified session slot (Antigravity 2.40+ / agy 1.6.1+).
	if raw, err := readOSKeyringSecret(ctx, antigravityKeyringService, antigravityKeyringUnifiedAccount); err == nil && len(bytes.TrimSpace(raw)) > 0 {
		if converted, filename, email, errConv := convertAntigravityLocalJSON(raw, true, defaultProjectID); errConv == nil {
			return converted, filename, email, "系统凭据库 (Antigravity)", nil
		}
	}

	// 2. OS Keyring legacy Antigravity slot.
	if raw, err := readOSKeyringSecret(ctx, antigravityKeyringService, antigravityKeyringLegacyAccount); err == nil && len(bytes.TrimSpace(raw)) > 0 {
		if converted, filename, email, errConv := convertAntigravityLocalJSON(raw, false, defaultProjectID); errConv == nil {
			return converted, filename, email, "系统凭据库 (Antigravity)", nil
		}
	}

	// 3. Standalone fallback token file written by Antigravity CLI/App when keyring is unavailable.
	fallbackPath := filepath.Join(homeDir, ".gemini", "jetski-standalone-oauth-token")
	if raw, err := os.ReadFile(fallbackPath); err == nil && len(bytes.TrimSpace(raw)) > 0 {
		if converted, filename, email, errConv := convertAntigravityLocalJSON(raw, false, defaultProjectID); errConv == nil {
			return converted, filename, email, "~/.gemini/jetski-standalone-oauth-token", nil
		}
	}

	// 4. Legacy VS Code-fork Antigravity IDE state.vscdb fallback (via sqlite3 CLI if installed).
	if raw, email, err := readLegacyAntigravityStateDB(ctx, homeDir); err == nil && len(raw) > 0 {
		if converted, filename, resolvedEmail, errConv := convertAntigravityLocalJSON(raw, false, defaultProjectID); errConv == nil {
			if resolvedEmail == "" {
				resolvedEmail = email
			}
			return converted, filename, resolvedEmail, "Antigravity IDE (state.vscdb)", nil
		}
	}

	return nil, "", "", "", os.ErrNotExist
}

func readLocalAntigravityProjectHint(homeDir string) string {
	candidates := []string{
		filepath.Join(homeDir, ".gemini", "antigravity-cli", "cache", "default_project_id.txt"),
		filepath.Join(homeDir, ".gemini", "antigravity", "cache", "default_project_id.txt"),
	}
	for _, p := range candidates {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		candidate := strings.TrimSpace(string(raw))
		if gcpProjectIDPattern.MatchString(candidate) {
			return candidate
		}
	}
	return ""
}

func convertAntigravityLocalJSON(raw []byte, forceUnified bool, defaultProjectID string) ([]byte, string, string, error) {
	var parsed map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(raw), &parsed); err != nil || parsed == nil {
		return nil, "", "", fmt.Errorf("invalid antigravity credential json")
	}

	copyStr := func(m map[string]any, key string) string {
		if m == nil {
			return ""
		}
		if v, ok := m[key].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}

	tokenSrc := parsed
	if nested, ok := parsed["token"].(map[string]any); ok && nested != nil {
		tokenSrc = nested
	}

	accessToken := copyStr(tokenSrc, "access_token")
	if accessToken == "" {
		accessToken = copyStr(parsed, "access_token")
	}
	refreshToken := copyStr(tokenSrc, "refresh_token")
	if refreshToken == "" {
		refreshToken = copyStr(parsed, "refresh_token")
	}
	if accessToken == "" && refreshToken == "" {
		return nil, "", "", fmt.Errorf("antigravity credential contains neither access_token nor refresh_token")
	}

	idToken := copyStr(parsed, "id_token")
	if idToken == "" {
		idToken = copyStr(tokenSrc, "id_token")
	}
	email := copyStr(parsed, "email")
	if email == "" {
		email = copyStr(parsed, "id_token_email")
	}
	var subject string
	if claims := decodeJWTPayload(idToken); claims != nil {
		if email == "" {
			if eStr, ok := claims["email"].(string); ok {
				email = strings.TrimSpace(eStr)
			}
		}
		if subStr, ok := claims["sub"].(string); ok {
			subject = strings.TrimSpace(subStr)
		}
	}

	isUnified := forceUnified
	if u, ok := parsed["unified"].(bool); ok && u {
		isUnified = true
	}
	if strings.EqualFold(copyStr(parsed, "oauth_client"), "unified") {
		isUnified = true
	}

	now := time.Now().UTC()
	expiredStr := copyStr(tokenSrc, "expiry")
	if expiredStr == "" {
		expiredStr = copyStr(parsed, "expired")
	}
	if expiredStr == "" {
		expiredStr = copyStr(parsed, "expiry")
	}
	var expiresIn int64 = 3300
	if expiredStr != "" {
		if t, err := time.Parse(time.RFC3339Nano, expiredStr); err == nil {
			expiredStr = t.UTC().Format(time.RFC3339)
			if rem := int64(time.Until(t).Seconds()); rem > 0 && rem <= 86400 {
				expiresIn = rem
			}
		} else if t, err := time.Parse(time.RFC3339, expiredStr); err == nil {
			expiredStr = t.UTC().Format(time.RFC3339)
			if rem := int64(time.Until(t).Seconds()); rem > 0 && rem <= 86400 {
				expiresIn = rem
			}
		} else {
			expiredStr = ""
		}
	}
	if expiredStr == "" {
		if ms, ok := parsed["expiry_date"].(float64); ok && ms > 0 {
			t := time.UnixMilli(int64(ms)).UTC()
			expiredStr = t.Format(time.RFC3339)
			if rem := int64(time.Until(t).Seconds()); rem > 0 && rem <= 86400 {
				expiresIn = rem
			}
		}
	}
	if expiredStr == "" {
		expiredStr = now.Add(time.Duration(expiresIn) * time.Second).Format(time.RFC3339)
	}

	out := map[string]any{
		"type":          "antigravity",
		"access_token":  accessToken,
		"refresh_token": refreshToken,
		"expires_in":    expiresIn,
		"timestamp":     now.UnixMilli(),
		"expired":       expiredStr,
	}
	if isUnified {
		out["oauth_client"] = "unified"
		out["unified"] = true
	} else {
		out["oauth_client"] = "consumer"
	}
	if email != "" {
		out["email"] = email
	}
	projectID := copyStr(parsed, "project_id")
	if !gcpProjectIDPattern.MatchString(projectID) && gcpProjectIDPattern.MatchString(defaultProjectID) {
		projectID = defaultProjectID
	}
	if projectID != "" {
		out["project_id"] = projectID
	}
	// Only set scope/aicode_scope_granted when explicitly present so CPA does not
	// skip dynamic aicode scope exchange when keyring omits the scope string.
	if scope := copyStr(tokenSrc, "scope"); scope != "" {
		out["scope"] = scope
		out["aicode_scope_granted"] = hasScopeToken(scope, "https://www.googleapis.com/auth/aicode")
	} else if scope := copyStr(parsed, "scope"); scope != "" {
		out["scope"] = scope
		out["aicode_scope_granted"] = hasScopeToken(scope, "https://www.googleapis.com/auth/aicode")
	}

	var filename string
	if isNumericGoogleSubject(subject) {
		binding := fmt.Sprintf("%x", sha256.Sum256([]byte("antigravity-google-subject:"+subject)))
		out["antigravity_account_binding"] = binding
		filename = "antigravity-" + binding + ".json"
	} else {
		seed := strings.ToLower(strings.TrimSpace(email))
		if seed == "" {
			seed = refreshToken
		}
		if seed == "" {
			seed = accessToken
		}
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte("antigravity-local:"+seed)))
		filename = "antigravity-local-" + digest[:16] + ".json"
	}

	encoded, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, "", "", fmt.Errorf("encode antigravity credential: %w", err)
	}
	return encoded, filename, email, nil
}

func readLegacyAntigravityStateDB(ctx context.Context, homeDir string) ([]byte, string, error) {
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		if appData := os.Getenv("APPDATA"); appData != "" {
			candidates = append(candidates, filepath.Join(appData, "Antigravity", "User", "globalStorage", "state.vscdb"))
		}
		candidates = append(candidates, filepath.Join(homeDir, "AppData", "Roaming", "Antigravity", "User", "globalStorage", "state.vscdb"))
	case "darwin":
		candidates = append(candidates, filepath.Join(homeDir, "Library", "Application Support", "Antigravity", "User", "globalStorage", "state.vscdb"))
	default:
		candidates = append(candidates,
			filepath.Join(homeDir, ".config", "Antigravity", "User", "globalStorage", "state.vscdb"),
			filepath.Join(homeDir, ".config", "Antigravity IDE", "User", "globalStorage", "state.vscdb"),
		)
	}

	var dbPath string
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 0 {
			dbPath = p
			break
		}
	}
	if dbPath == "" {
		return nil, "", os.ErrNotExist
	}
	sqliteBin, err := exec.LookPath("sqlite3")
	if err != nil {
		return nil, "", os.ErrNotExist
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	queryValue := func(key string) string {
		cmd := exec.CommandContext(tctx, sqliteBin, "-readonly", dbPath, fmt.Sprintf("SELECT value FROM ItemTable WHERE key='%s' LIMIT 1;", key))
		hideCmdWindow(cmd)
		out, errRun := cmd.Output()
		if errRun != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}

	var accessToken, refreshToken string
	for _, key := range []string{"antigravityUnifiedStateSync.oauthToken", "jetskiStateSync.agentManagerInitState"} {
		val := queryValue(key)
		if val == "" {
			continue
		}
		at, rt := extractGoogleOAuthFromProtobuf([]byte(val))
		if accessToken == "" {
			accessToken = at
		}
		if refreshToken == "" {
			refreshToken = rt
		}
		if refreshToken != "" {
			break
		}
	}
	if accessToken == "" && refreshToken == "" {
		return nil, "", os.ErrNotExist
	}

	var email string
	if statusVal := queryValue("antigravityAuthStatus"); statusVal != "" {
		var statusObj map[string]any
		if json.Unmarshal([]byte(statusVal), &statusObj) == nil && statusObj != nil {
			if e, ok := statusObj["email"].(string); ok {
				email = strings.TrimSpace(e)
			}
		}
	}

	payload := map[string]any{
		"access_token":  accessToken,
		"refresh_token": refreshToken,
		"email":         email,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, "", err
	}
	return encoded, email, nil
}

// extractGoogleOAuthFromProtobuf recursively walks a raw or Base64-wrapped Protobuf
// payload (such as Antigravity's legacy state.vscdb entries) to locate Google OAuth
// access tokens ("ya29.*") and refresh tokens ("1//*").
func extractGoogleOAuthFromProtobuf(raw []byte) (accessToken, refreshToken string) {
	walkProtobufForTokens(bytes.TrimSpace(raw), 0, &accessToken, &refreshToken)
	return accessToken, refreshToken
}

func walkProtobufForTokens(data []byte, depth int, accessToken, refreshToken *string) {
	if len(data) == 0 || depth > 5 || (*accessToken != "" && *refreshToken != "") {
		return
	}
	if utf8.Valid(data) {
		s := strings.TrimSpace(string(data))
		if isLikelyGoogleAccessToken(s) && *accessToken == "" {
			*accessToken = s
			return
		}
		if isLikelyGoogleRefreshToken(s) && *refreshToken == "" {
			*refreshToken = s
			return
		}
		if decoded, ok := tryDecodeBase64Payload(s); ok && len(decoded) >= 4 {
			walkProtobufForTokens(decoded, depth+1, accessToken, refreshToken)
			if *accessToken != "" && *refreshToken != "" {
				return
			}
		}
	}

	// Attempt Protobuf wire-format traversal.
	b := data
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 || num <= 0 || num > 10000 {
			break
		}
		b = b[n:]
		m := protowire.ConsumeFieldValue(num, typ, b)
		if m < 0 {
			break
		}
		if typ == protowire.BytesType {
			val, vn := protowire.ConsumeBytes(b)
			if vn > 0 && len(val) > 0 {
				walkProtobufForTokens(val, depth+1, accessToken, refreshToken)
				if *accessToken != "" && *refreshToken != "" {
					return
				}
			}
		}
		b = b[m:]
	}
}

func isLikelyGoogleAccessToken(s string) bool {
	if len(s) < 30 || len(s) > 4096 || !strings.HasPrefix(s, "ya29.") {
		return false
	}
	return !strings.ContainsAny(s, " \t\r\n\"'")
}

func isLikelyGoogleRefreshToken(s string) bool {
	if len(s) < 25 || len(s) > 1024 || !strings.HasPrefix(s, "1//") {
		return false
	}
	return !strings.ContainsAny(s, " \t\r\n\"'")
}

func tryDecodeBase64Payload(s string) ([]byte, bool) {
	if len(s) < 16 || len(s) > 256*1024 || strings.ContainsAny(s, " \t\r\n{}") {
		return nil, false
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if decoded, err := enc.DecodeString(s); err == nil && len(decoded) > 0 {
			return decoded, true
		}
	}
	return nil, false
}

func readLocalClaude(ctx context.Context, homeDir, customPath string) ([]byte, string, string, string, string, error) {
	var raw []byte
	var source string
	if trimmed := strings.TrimSpace(customPath); trimmed != "" {
		b, err := os.ReadFile(trimmed)
		if err != nil {
			return nil, "", "", "", "", err
		}
		raw = b
		source = trimmed
	} else {
		credPath := filepath.Join(homeDir, ".claude", ".credentials.json")
		if b, err := os.ReadFile(credPath); err == nil && len(bytes.TrimSpace(b)) > 0 {
			raw = b
			source = "~/.claude/.credentials.json"
		} else if kb, kerr := readClaudeOSKeyringJSON(ctx); kerr == nil && len(bytes.TrimSpace(kb)) > 0 {
			raw = kb
			source = "系统钥匙串 (Claude Code)"
		} else {
			return nil, "", "", "", "", os.ErrNotExist
		}
	}

	profileRaw, _ := os.ReadFile(filepath.Join(homeDir, ".claude.json"))
	converted, filename, email, planHint, err := convertClaudeLocalJSON(raw, profileRaw)
	if err != nil {
		return nil, "", "", "", "", err
	}
	return converted, filename, email, planHint, source, nil
}

func convertClaudeLocalJSON(raw []byte, claudeProfileRaw []byte) ([]byte, string, string, string, error) {
	var parsed map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(raw), &parsed); err != nil || parsed == nil {
		return nil, "", "", "", fmt.Errorf("invalid claude credentials json")
	}

	copyStr := func(m map[string]any, keys ...string) string {
		if m == nil {
			return ""
		}
		for _, k := range keys {
			if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}

	oauthSrc := parsed
	if nested, ok := parsed["claudeAiOauth"].(map[string]any); ok && nested != nil {
		oauthSrc = nested
	}

	accessToken := copyStr(oauthSrc, "accessToken", "access_token")
	refreshToken := copyStr(oauthSrc, "refreshToken", "refresh_token")
	if accessToken == "" && refreshToken == "" {
		return nil, "", "", "", fmt.Errorf("claude credentials contain neither accessToken nor refreshToken")
	}

	var expiredStr string
	if expMs, ok := oauthSrc["expiresAt"].(float64); ok && expMs > 0 {
		if expMs > 1e12 {
			expiredStr = time.UnixMilli(int64(expMs)).UTC().Format(time.RFC3339)
		} else {
			expiredStr = time.Unix(int64(expMs), 0).UTC().Format(time.RFC3339)
		}
	}
	if expiredStr == "" {
		expiredStr = copyStr(oauthSrc, "expired", "expires_at")
	}

	planType := strings.ToLower(copyStr(oauthSrc, "subscriptionType", "plan_type"))
	rateLimitTier := copyStr(oauthSrc, "rateLimitTier", "rate_limit_tier")
	email := copyStr(parsed, "email")
	accountUUID := copyStr(parsed, "account_uuid", "accountUuid")
	orgUUID := copyStr(parsed, "organization_uuid", "organizationUuid")
	orgName := copyStr(parsed, "organization_name", "organizationName")

	if len(bytes.TrimSpace(claudeProfileRaw)) > 0 {
		var profile map[string]any
		if json.Unmarshal(claudeProfileRaw, &profile) == nil && profile != nil {
			if acct, ok := profile["oauthAccount"].(map[string]any); ok && acct != nil {
				if email == "" {
					email = copyStr(acct, "emailAddress", "email")
				}
				if accountUUID == "" {
					accountUUID = copyStr(acct, "accountUuid", "account_uuid")
				}
				if orgUUID == "" {
					orgUUID = copyStr(acct, "organizationUuid", "organization_uuid")
				}
				if orgName == "" {
					orgName = copyStr(acct, "organizationName", "organization_name")
				}
			}
		}
	}

	out := map[string]any{
		"type":          "claude",
		"access_token":  accessToken,
		"refresh_token": refreshToken,
		"last_refresh":  time.Now().UTC().Format(time.RFC3339),
	}
	if expiredStr != "" {
		out["expired"] = expiredStr
	}
	if email != "" {
		out["email"] = email
	}
	if planType != "" {
		out["plan_type"] = planType
	}
	if rateLimitTier != "" {
		out["rate_limit_tier"] = rateLimitTier
	}
	if accountUUID != "" {
		out["account_uuid"] = accountUUID
	}
	if orgUUID != "" {
		out["organization_uuid"] = orgUUID
	}
	if orgName != "" {
		out["organization_name"] = orgName
	}

	var filename string
	if email != "" {
		safe := strings.NewReplacer("@", "-", ".", "-", "/", "-", "\\", "-", " ", "-").Replace(strings.ToLower(email))
		filename = "claude-" + safe + ".json"
	} else {
		seed := refreshToken
		if seed == "" {
			seed = accessToken
		}
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte("claude-local:"+seed)))
		filename = "claude-local-" + digest[:12] + ".json"
	}

	encoded, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, "", "", "", fmt.Errorf("encode claude credential: %w", err)
	}
	return encoded, filename, email, planType, nil
}

// decodeDarwinKeyringSecret unwraps go-keyring's base64 prefix and hex-encoded
// output emitted by macOS `/usr/bin/security find-generic-password -w`.
func decodeDarwinKeyringSecret(stored string) ([]byte, bool) {
	text := strings.TrimSpace(stored)
	if text == "" {
		return nil, false
	}
	if strings.HasPrefix(text, goKeyringBase64Prefix) {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(text, goKeyringBase64Prefix))
		if err != nil {
			return nil, false
		}
		return decoded, true
	}
	if len(text)%2 == 0 && !strings.HasPrefix(text, "{") && isHexString(text) {
		rawHex, err := hex.DecodeString(text)
		if err == nil {
			trimmed := strings.TrimSpace(string(rawHex))
			if strings.HasPrefix(trimmed, goKeyringBase64Prefix) {
				decoded, errB64 := base64.StdEncoding.DecodeString(strings.TrimPrefix(trimmed, goKeyringBase64Prefix))
				if errB64 == nil {
					return decoded, true
				}
			}
			if strings.HasPrefix(trimmed, "{") {
				return []byte(trimmed), true
			}
		}
	}
	return []byte(text), true
}

func isHexString(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func hasScopeToken(scope, want string) bool {
	for _, tok := range strings.Fields(scope) {
		if tok == want {
			return true
		}
	}
	return false
}

func isNumericGoogleSubject(sub string) bool {
	if len(sub) == 0 || len(sub) > 128 {
		return false
	}
	for _, r := range sub {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func maskEmailHint(email string) string {
	trimmed := strings.TrimSpace(email)
	at := strings.IndexByte(trimmed, '@')
	if at <= 0 || at >= len(trimmed)-1 {
		return ""
	}
	local := trimmed[:at]
	domain := trimmed[at:]
	runes := []rune(local)
	switch {
	case len(runes) <= 1:
		return "*" + domain
	case len(runes) == 2:
		return string(runes[:1]) + "*" + domain
	default:
		return string(runes[:2]) + "***" + domain
	}
}
