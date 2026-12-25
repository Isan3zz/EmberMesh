package main

import (
	"embed"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/cpa"
	"embermesh/internal/mesh"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

const (
	fullWindowWidth  = 380
	fullWindowHeight = 560
	miniWindowWidth  = 292
	miniWindowHeight = 72
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/trayicon.png
var trayIcon []byte

func main() {
	dataDir, err := config.AppDataDir()
	if err != nil {
		log.Fatalf("embermesh: resolve data dir: %v", err)
	}
	cfgPath := filepath.Join(dataDir, "config.json")
	cfg, err := config.Load(cfgPath)
	if err != nil {
		log.Printf("embermesh: load config fallback to default: %v", err)
		cfg = config.Default()
	}

	// Defer tsnet node & embedded CPA initialization into ServiceStartup so that
	// Wails SingleInstance exits immediately on any duplicate launch without
	// overwriting cpa-config.yaml or touching tsnet/auths state.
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

	var (
		systray           *application.SystemTray
		popover           *application.WebviewWindow
		posMu             sync.Mutex
		initialPositioned bool
	)

	showPanel := func(resetPos bool) {
		if popover == nil {
			return
		}
		posMu.Lock()
		needPos := resetPos || !initialPositioned
		if needPos {
			initialPositioned = true
		}
		posMu.Unlock()
		if needPos && systray != nil {
			_ = systray.PositionWindow(popover, 5)
		}
		popover.Show().Focus()
	}

	wailsApp := application.New(application.Options{
		Name:        "EmberMesh",
		Description: "Zero-Server P2P AI Subscription Quota Mesh",
		Services: []application.Service{
			application.NewService(appService),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Mac: application.MacOptions{
			ActivationPolicy: application.ActivationPolicyAccessory,
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "io.embermesh.app",
			OnSecondInstanceLaunch: func(_ application.SecondInstanceData) {
				showPanel(false)
			},
		},
	})

	popover = wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "EmberMesh",
		Width:            fullWindowWidth,
		Height:           fullWindowHeight,
		Frameless:        true,
		AlwaysOnTop:      true,
		Hidden:           true,
		DisableResize:    true,
		BackgroundColour: application.NewRGB(9, 9, 11),
		Mac: application.MacWindow{
			Backdrop: application.MacBackdropTranslucent,
			TitleBar: application.MacTitleBarHiddenInset,
		},
		Windows: application.WindowsWindow{
			HiddenOnTaskbar: true,
		},
		URL: "/",
	})

	systray = wailsApp.SystemTray.New()
	if runtime.GOOS == "darwin" {
		systray.SetTemplateIcon(trayIcon)
		systray.SetLabel(" EmberMesh")
	} else {
		systray.SetIcon(trayIcon)
		systray.SetTooltip("EmberMesh - P2P AI Quota Mesh")
	}

	hooks.Emit = func(name string, data any) {
		wailsApp.Event.Emit(name, data)
	}
	hooks.OpenURL = func(rawURL string) error {
		return wailsApp.Browser.OpenURL(rawURL)
	}
	hooks.HideWindow = func() {
		popover.Hide()
	}
	hooks.SetPinned = func(pinned bool) {
		popover.SetAlwaysOnTop(pinned)
	}
	hooks.SetMiniMode = func(mini bool) {
		if mini {
			popover.SetSize(miniWindowWidth, miniWindowHeight)
			return
		}
		bounds := popover.Bounds()
		bounds.Width = fullWindowWidth
		bounds.Height = fullWindowHeight
		if scr, err := popover.GetScreen(); err == nil && scr != nil {
			wa := scr.WorkArea
			if bounds.X+bounds.Width > wa.X+wa.Width {
				bounds.X = wa.X + wa.Width - bounds.Width - 6
			}
			if bounds.Y+bounds.Height > wa.Y+wa.Height {
				bounds.Y = wa.Y + wa.Height - bounds.Height - 6
			}
			if bounds.X < wa.X {
				bounds.X = wa.X + 6
			}
			if bounds.Y < wa.Y {
				bounds.Y = wa.Y + 6
			}
		}
		popover.SetBounds(bounds)
	}
	hooks.UpdateTray = func(label, tooltip string, icon []byte) {
		if runtime.GOOS == "darwin" {
			systray.SetLabel(label)
		} else {
			if len(icon) > 0 {
				systray.SetIcon(icon)
			}
			if tooltip != "" {
				systray.SetTooltip(tooltip)
			}
		}
	}

	systray.AttachWindow(popover).
		WindowOffset(5).
		WindowDebounce(200 * time.Millisecond)

	// Preserve user-dragged coordinates when toggling from the system tray.
	systray.OnClick(func() {
		if popover.IsVisible() {
			popover.Hide()
		} else {
			showPanel(false)
		}
	})

	menu := wailsApp.NewMenu()
	menu.Add("打开面板").OnClick(func(_ *application.Context) {
		showPanel(false)
	})
	menu.Add("重置窗口位置").OnClick(func(_ *application.Context) {
		showPanel(true)
	})
	menu.AddSeparator()
	menu.Add("退出 EmberMesh").OnClick(func(_ *application.Context) {
		wailsApp.Quit()
	})
	systray.SetMenu(menu)

	startSilent := slices.Contains(os.Args[1:], "--silent") || slices.Contains(os.Args[1:], "--minimized")
	if !startSilent {
		wailsApp.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(_ *application.ApplicationEvent) {
			showPanel(true)
		})
	}

	if err := wailsApp.Run(); err != nil {
		log.Fatal(err)
	}
}
