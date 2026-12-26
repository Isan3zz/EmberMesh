package main

import (
	"context"
	_ "embed"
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
)

// AppKit and Win32 window loops require locking the main OS thread.
func init() {
	runtime.LockOSThread()
}

//go:embed build/trayicon.png
var trayIcon []byte

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	var activeCtrl atomic.Pointer[ui.Controller]

	// Claim per-user single-instance lock BEFORE touching cpa-config.yaml or tsnet state
	// so duplicate launches wake the running panel and exit immediately in <50ms.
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
		return fmt.Errorf("embermesh: resolve data dir: %w", err)
	}
	cfgPath := filepath.Join(dataDir, "config.json")
	cfg, err := config.Load(cfgPath)
	if err != nil {
		log.Printf("embermesh: load config fallback to default: %v", err)
		cfg = config.Default()
	}

	hooks := &app.RuntimeHooks{
		InitRuntime: func() (*mesh.Node, *cpa.EmbeddedEngine, error) {
			if err := mesh.InitMeshProxyIsolation(cfg.EnterpriseMeshProxyURL); err != nil {
				log.Printf("embermesh: init mesh proxy isolation: %v", err)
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

	appService := app.NewAppService(cfg, dataDir, nil, nil, trayIcon, hooks)
	startSilent := slices.Contains(os.Args[1:], "--silent") || slices.Contains(os.Args[1:], "--minimized")

	ctrl := ui.NewController(appService, trayIcon, startSilent)
	ctrl.BindHooks(hooks)
	activeCtrl.Store(ctrl)

	return ctrl.Run(context.Background())
}
