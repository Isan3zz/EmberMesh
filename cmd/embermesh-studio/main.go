package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/app/singleinstance"

	"embermesh/internal/config"
	"embermesh/internal/cpa"
	"embermesh/internal/mesh"
	"embermesh/internal/ui/assets"
	"embermesh/internal/workbench"
	"embermesh/internal/workbench/bridge"
	"embermesh/internal/workbench/store"
	wbui "embermesh/internal/workbench/ui"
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
	var activeCtrl atomic.Pointer[wbui.StudioController]

	claim, primary, err := singleinstance.SingleInstanceWithOptions(
		"io.embermesh.studio",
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
		return fmt.Errorf("embermesh-studio: resolve data dir: %w", err)
	}
	cfg, err := config.Load(filepath.Join(dataDir, "config.json"))
	if err != nil {
		log.Printf("embermesh-studio: load config fallback to default: %v", err)
		cfg = config.Default()
	}

	st, err := store.Open(dataDir)
	if err != nil {
		return fmt.Errorf("embermesh-studio: open local store: %w", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	br, err := bridge.Open(ctx, bridge.OpenOptions{
		DataDir:       dataDir,
		Config:        cfg,
		AutoSpawnNode: true,
		OpenURL:       vapp.OpenURL,
		TrayIcon:      assets.TrayIconPNG,
		InitEmbeddedRuntime: func() (*mesh.Node, *cpa.EmbeddedEngine, error) {
			if err := mesh.InitMeshProxyIsolation(cfg.EnterpriseMeshProxyURL); err != nil {
				log.Printf("embermesh-studio: init mesh proxy isolation: %v", err)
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
	})
	if err != nil {
		return fmt.Errorf("embermesh-studio: open bridge: %w", err)
	}
	defer func() { _ = br.Close() }()

	studioSvc := workbench.NewStudioService(br, st)
	defer studioSvc.Close()

	ctrl := wbui.NewStudioController(br, st, studioSvc.Hooks())
	studioSvc.AttachController(ctrl)
	activeCtrl.Store(ctrl)
	return ctrl.Run(ctx)
}
