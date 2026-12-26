package cpa

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	sdkAuth "github.com/router-for-me/CLIProxyAPI/v8/sdk/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
	"golang.org/x/crypto/bcrypt"
)

// EmbeddedEngine wraps an in-process CLIProxyAPI/v8 SDK service bound strictly to
// an internal loopback port and shares its coreauth.Manager for passive quota reads.
type EmbeddedEngine struct {
	Service         *cliproxy.Service
	CoreManager     *coreauth.Manager
	InternalPort    int
	InternalAPIKey  string
	InternalMgmtKey string
	ConfigPath      string
	AuthDir         string

	mgmtClient      *http.Client
	baseURLOverride string
}

func NewEmbeddedEngine(baseDir string, upstreamAIProxyURL string) (*EmbeddedEngine, error) {
	cpaDir := filepath.Join(baseDir, "cpa")
	authDir := filepath.Join(cpaDir, "auths")
	if err := os.MkdirAll(authDir, 0o700); err != nil {
		return nil, fmt.Errorf("create cpa auth dir: %w", err)
	}

	port, err := pickFreeLoopbackPort(17892)
	if err != nil {
		return nil, fmt.Errorf("pick loopback port: %w", err)
	}
	internalAPIKey, err := randomHex32()
	if err != nil {
		return nil, fmt.Errorf("generate internal api key: %w", err)
	}
	internalMgmtKey, err := randomHex32()
	if err != nil {
		return nil, fmt.Errorf("generate internal management key: %w", err)
	}
	hashedMgmtKey, err := bcrypt.GenerateFromPassword([]byte(internalMgmtKey), bcrypt.MinCost)
	if err != nil {
		return nil, fmt.Errorf("hash internal management key: %w", err)
	}

	cfg := &sdkconfig.Config{
		Host:           "127.0.0.1",
		Port:           port,
		AuthDir:        authDir,
		CommercialMode: true,
		LoggingToFile:  false,
	}
	cfg.SDKConfig.APIKeys = []string{internalAPIKey}
	cfg.SDKConfig.ProxyURL = ResolveUpstreamAIProxy(upstreamAIProxyURL)
	cfg.SDKConfig.RequestLog = false

	// Disable SSE response compression to prevent encoder buffering in embedded mode.
	disableCompression := false
	cfg.SDKConfig.ResponseCompression.Enabled = &disableCompression
	cfg.ServerResponseCompression.Enabled = &disableCompression

	// Keep the embedded engine minimal and self-contained.
	// SecretKey must be populated with a bcrypt hash so CLIProxyAPI/v8 does not
	// disable /v8/management/* routes during Service.Run() -> UpdateClientsContext().
	cfg.Discovery.Enabled = false
	cfg.Plugins.Enabled = false
	cfg.RemoteManagement.AllowRemote = false
	cfg.RemoteManagement.DisableControlPanel = true
	cfg.RemoteManagement.SecretKey = string(hashedMgmtKey)

	cfgPath := filepath.Join(cpaDir, "cpa-config.yaml")
	if err := os.WriteFile(cfgPath, []byte("{}\n"), 0o600); err != nil {
		return nil, fmt.Errorf("seed initial cpa config: %w", err)
	}
	if err := sdkconfig.SaveConfigPreserveComments(cfgPath, cfg); err != nil {
		return nil, fmt.Errorf("write initial cpa config: %w", err)
	}

	tokenStore := sdkAuth.GetTokenStore()
	if setter, ok := tokenStore.(interface{ SetBaseDir(string) }); ok {
		setter.SetBaseDir(cfg.AuthDir)
	}
	coreMgr := coreauth.NewManager(tokenStore, nil, nil)

	svc, err := cliproxy.NewBuilder().
		WithConfig(cfg).
		WithConfigPath(cfgPath).
		WithCoreAuthManager(coreMgr).
		WithLocalManagementPassword(internalMgmtKey).
		Build()
	if err != nil {
		return nil, fmt.Errorf("build embedded cliproxy service: %w", err)
	}

	return &EmbeddedEngine{
		Service:         svc,
		CoreManager:     coreMgr,
		InternalPort:    port,
		InternalAPIKey:  internalAPIKey,
		InternalMgmtKey: internalMgmtKey,
		ConfigPath:      cfgPath,
		AuthDir:         authDir,
		mgmtClient:      newLoopbackMgmtClient(),
	}, nil
}

func newLoopbackMgmtClient() *http.Client {
	return &http.Client{
		Timeout: 20 * time.Second,
		Transport: &http.Transport{
			DisableCompression: true,
			MaxIdleConns:       8,
			IdleConnTimeout:    30 * time.Second,
		},
	}
}

func (e *EmbeddedEngine) httpClient() *http.Client {
	if e != nil && e.mgmtClient != nil {
		return e.mgmtClient
	}
	return newLoopbackMgmtClient()
}

func (e *EmbeddedEngine) BaseURL() string {
	if e == nil {
		return ""
	}
	if e.baseURLOverride != "" {
		return e.baseURLOverride
	}
	return fmt.Sprintf("http://127.0.0.1:%d", e.InternalPort)
}

func (e *EmbeddedEngine) Run(ctx context.Context) error {
	if e == nil || e.Service == nil {
		return fmt.Errorf("embedded cpa engine is not initialized")
	}
	return e.Service.Run(ctx)
}

func (e *EmbeddedEngine) Shutdown(ctx context.Context) error {
	if e == nil || e.Service == nil {
		return nil
	}
	return e.Service.Shutdown(ctx)
}

// WaitReady polls the internal loopback listener until CPA is accepting connections.
func (e *EmbeddedEngine) WaitReady(ctx context.Context) error {
	if e == nil || e.InternalPort <= 0 {
		return fmt.Errorf("embedded cpa engine has no internal port")
	}
	addr := fmt.Sprintf("127.0.0.1:%d", e.InternalPort)
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	dialer := &net.Dialer{Timeout: 250 * time.Millisecond}
	for {
		conn, err := dialer.DialContext(ctx, "tcp", addr)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("embedded cpa engine not ready on %s: %w", addr, err)
		case <-ticker.C:
		}
	}
}

func pickFreeLoopbackPort(preferred int) (int, error) {
	var lc net.ListenConfig
	if ln, err := lc.Listen(context.Background(), "tcp", fmt.Sprintf("127.0.0.1:%d", preferred)); err == nil {
		_ = ln.Close()
		return preferred, nil
	}
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func randomHex32() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
