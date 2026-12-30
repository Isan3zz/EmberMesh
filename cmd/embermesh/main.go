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

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/app/singleinstance"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/cpa"
	"embermesh/internal/mesh"
	emui "embermesh/internal/ui"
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

func parseShellOverride(args []string) string {
	switch {
	case slices.Contains(args, "--dashboard"), slices.Contains(args, "--tray"):
		return "dashboard"
	case slices.Contains(args, "--studio"):
		return "studio"
	default:
		return ""
	}
}

func run() error {
	var onWake atomic.Pointer[func(args []string)]

	claim, primary, err := singleinstance.SingleInstanceWithOptions(
		"io.embermesh.app",
		os.Args[1:],
		func(launch singleinstance.Launch) {
			if fn := onWake.Load(); fn != nil && *fn != nil {
				(*fn)(launch.Args)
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
	cfg, err := config.Load(filepath.Join(dataDir, "config.json"))
	if err != nil {
		log.Printf("embermesh: load config fallback to default: %v", err)
		cfg = config.Default()
	}
	st, err := store.Open(dataDir)
	if err != nil {
		return fmt.Errorf("embermesh: open local store: %w", err)
	}

	initialShell := st.Preferences().PreferredShell
	if initialShell != "dashboard" && initialShell != "studio" {
		initialShell = "studio"
	}
	if ov := parseShellOverride(os.Args[1:]); ov != "" {
		initialShell = ov
	}
	startSilent := slices.Contains(os.Args[1:], "--silent") || slices.Contains(os.Args[1:], "--minimized")

	var appSvc *emapp.AppService
	hooks := &emapp.RuntimeHooks{
		InitRuntime: func() (*mesh.Node, *cpa.EmbeddedEngine, error) {
			liveCfg := cfg
			if appSvc != nil {
				liveCfg = appSvc.GetConfig()
			}
			if err := mesh.InitMeshProxyIsolation(liveCfg.EnterpriseMeshProxyURL); err != nil {
				log.Printf("embermesh: init mesh proxy isolation: %v", err)
			}
			node, err := mesh.NewNode(dataDir, "", liveCfg.TailscaleAuthKey, liveCfg.TailscaleControlURL)
			if err != nil {
				return nil, nil, err
			}
			engine, err := cpa.NewEmbeddedEngine(dataDir, liveCfg.UpstreamAIProxyURL)
			if err != nil {
				_ = node.Close()
				return nil, nil, err
			}
			return node, engine, nil
		},
	}

	appSvc = emapp.NewAppService(cfg, dataDir, nil, nil, assets.TrayIconPNG, hooks)
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		_ = appSvc.Shutdown()
	}()
	br := bridge.NewInProcess(appSvc)
	defer func() { _ = br.Close() }()

	studioSvc := workbench.NewStudioService(br, st)
	defer studioSvc.Close()

	dashCtrl := emui.NewController(appSvc, assets.TrayIconPNG, startSilent)
	dashCtrl.BindHooks(hooks)

	var activeShell atomic.Value
	activeShell.Store(initialShell)
	saveShellPref := func(mode string) {
		activeShell.Store(mode)
		_ = st.UpdatePreferences(func(p *store.StudioPreferences) { p.PreferredShell = mode })
	}

	var studioCtrl *wbui.StudioController
	switchToStudio := func() {
		saveShellPref("studio")
		dashCtrl.HidePanel()
		if studioCtrl != nil {
			studioCtrl.ShowWindow()
		}
	}
	switchToDashboard := func() {
		saveShellPref("dashboard")
		if studioCtrl != nil {
			studioCtrl.HideWindow()
		}
		dashCtrl.ShowPanelAsync(false)
	}

	studioHooks := wbui.HooksFromBackend(studioSvc, switchToDashboard)
	studioCtrl = wbui.NewStudioController(br, st, studioHooks)
	studioSvc.AttachUI(studioCtrl)
	if th := studioCtrl.ActiveThreadMeta(); th != nil {
		studioSvc.OnThreadSelected(th)
	}

	var quitOnce atomic.Bool
	quitAll := func() {
		studioCtrl.RequestQuit(func() {
			if !quitOnce.CompareAndSwap(false, true) {
				return
			}
			dashCtrl.QuitWithCleanup(func() {
				cancel()
				studioSvc.Close()
				studioCtrl.Close()
			})
		})
	}
	dashCtrl.SetShellHooks(emui.ShellHooks{
		OpenStudio: switchToStudio,
		OnShowDash: func() {
			saveShellPref("dashboard")
			if studioCtrl != nil {
				studioCtrl.HideWindow()
			}
		},
		ActiveShell:       func() string { v, _ := activeShell.Load().(string); return v },
		OnQuit:            quitAll,
		CloseStudioWindow: studioCtrl.CloseWindow,
	})

	wakeFn := func(args []string) {
		target := parseShellOverride(args)
		if target == "" {
			target, _ = activeShell.Load().(string)
		}
		if target == "dashboard" {
			switchToDashboard()
		} else {
			switchToStudio()
		}
	}
	onWake.Store(&wakeFn)

	return vapp.RunApplication(func(application *vapp.Application) error {
		if err := dashCtrl.AttachApplication(application, !startSilent && initialShell == "dashboard"); err != nil {
			return err
		}
		if err := studioCtrl.AttachApplication(application, !startSilent && initialShell == "studio"); err != nil {
			return err
		}
		go func() {
			if err := appSvc.Start(ctx); err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Printf("embermesh: service start error: %v", err)
				dashCtrl.ApplyErrorToast(err.Error())
				studioCtrl.ApplyErrorToast(err.Error())
				return
			}
			if snap, err := appSvc.GetMeshSnapshot(); err == nil && snap != nil {
				dashCtrl.ApplySnapshotAsync(snap)
			}
		}()
		return nil
	})
}
