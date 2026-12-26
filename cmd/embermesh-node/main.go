package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"

	"github.com/vivaui/viva/app/singleinstance"

	"embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/cpa"
	"embermesh/internal/mesh"
	"embermesh/internal/ui"
	"embermesh/internal/ui/assets"
)

// AppKit and Win32 window loops require locking the main OS thread.
func init() {
	runtime.LockOSThread()
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	var activeCtrl atomic.Pointer[ui.Controller]

	// Retain legacy lock ID "io.embermesh.app" so upgrading from v0.1 embermesh.exe
	// wakes any already-running minimalist tray instance instead of colliding on :17890 / tsnet.
	claim, primary, err := singleinstance.SingleInstanceWithOptions(
		"io.embermesh.app",
		os.Args[1:],
		func(_ singleinstance.Launch) {
			if ctrl := activeCtrl.Load(); ctrl != nil {
				ctrl.WakeFromSecondInstance()
			}
		},
		singleinstance.Options{AllowForeground: true},
	)
	if err == nil && !primary {
		return nil
	}
	if claim != nil {
		defer claim.Close()
	}

	dataDir, err := config.AppDataDir()
	if err != nil {
		return fmt.Errorf("embermesh-node: resolve data dir: %w", err)
	}
	cfgPath := filepath.Join(dataDir, "config.json")
	cfg, err := config.Load(cfgPath)
	if err != nil {
		log.Printf("embermesh-node: load config fallback to default: %v", err)
		cfg = config.Default()
	}

	hooks := &app.RuntimeHooks{
		InitRuntime: func() (*mesh.Node, *cpa.EmbeddedEngine, error) {
			if err := mesh.InitMeshProxyIsolation(cfg.EnterpriseMeshProxyURL); err != nil {
				log.Printf("embermesh-node: init mesh proxy isolation: %v", err)
			}
			node, err := mesh.NewNode(dataDir, "", cfg.TailscaleAuthKey, cfg.TailscaleControlURL)
			if err != nil {
				return nil, nil, err
			}
			engine, err := cpa.NewEmbeddedEngine(dataDir, cfg.UpstreamAIProxyURL)
			if err != nil {
				return nil, nil, err
			}
			return node, engine, nil
		},
	}

	appService := app.NewAppService(cfg, dataDir, nil, nil, assets.TrayIconPNG, hooks)
	appService.SetKernelRole("node")
	startSilent := slices.Contains(os.Args[1:], "--silent") || slices.Contains(os.Args[1:], "--minimized")

	ctrl := ui.NewController(appService, assets.TrayIconPNG, startSilent)
	ctrl.BindHooks(hooks)
	activeCtrl.Store(ctrl)

	return ctrl.Run(context.Background())
}
