package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/app/iconpng"
	"github.com/vivaui/viva/app/singleinstance"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/desktop"

	"embermesh/internal/config"
	emui "embermesh/internal/ui"
	"embermesh/internal/ui/assets"
)

const (
	studioTitle          = "EmberMesh Studio"
	studioDefaultWidth   = 1280
	studioDefaultHeight  = 800
	studioMinWidth       = 960
	studioMinHeight      = 640
	studioTitlebarHeight = 42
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
	var wakeFn atomic.Pointer[func()]

	claim, primary, err := singleinstance.SingleInstanceWithOptions(
		"io.embermesh.studio",
		os.Args[1:],
		func(_ singleinstance.Launch) {
			if fn := wakeFn.Load(); fn != nil {
				(*fn)()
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

	winIcon, _ := iconpng.Decode(assets.AppIconPNG)

	return vapp.RunApplication(func(application *vapp.Application) error {
		emui.InstallEmbeddedFonts()
		vapp.SetNativeAppearance(emui.NativeAppearanceFor(cfg.ThemeMode))
		isDark := emui.ResolveIsDark(cfg.ThemeMode, vapp.SystemAppearance())
		theme, pal := emui.BuildTheme(isDark)

		var invalidator vapp.Invalidator
		var delivery vapp.Delivery
		var win *vapp.Window

		winCfg := vapp.Config{
			Title:                 studioTitle,
			Class:                 "embermesh-studio",
			Icon:                  winIcon,
			Width:                 studioDefaultWidth,
			Height:                studioDefaultHeight,
			MinWidth:              studioMinWidth,
			MinHeight:             studioMinHeight,
			WindowMode:            vapp.WindowCustomTitlebar,
			TitlebarHeight:        studioTitlebarHeight,
			D3D11LowMemoryUploads: true,
			ClearColor: vapp.Color{
				Red:   float64(pal.BgCanvas.Red),
				Green: float64(pal.BgCanvas.Green),
				Blue:  float64(pal.BgCanvas.Blue),
				Alpha: 1,
			},
			WindowControls: func() vapp.WindowControlsStyle {
				return vapp.WindowControlsStyle{
					Foreground:      pal.TextMuted,
					Hover:           pal.SurfaceHover,
					Pressed:         pal.SurfaceActive,
					Close:           pal.RoseBar,
					CloseForeground: pal.PrimaryBtnFg,
				}
			},
			WindowBorderColor: func() vapp.Color {
				b := pal.BorderCard
				return vapp.Color{Red: float64(b.Red), Green: float64(b.Green), Blue: float64(b.Blue), Alpha: float64(b.Alpha)}
			},
			Invalidator: &invalidator,
			Delivery:    &delivery,
		}

		page := ui.PageConfig{
			Theme:       &theme,
			Invalidator: &invalidator,
			View: func() {
				leading, trailing := ui.TitlebarInsets()
				ui.Column().Fill().Background(pal.BgCanvas).Children(func() {
					ui.Row().FillWidth().Height(studioTitlebarHeight).
						PadLeft(leading + 12).PadRight(trailing + 12).
						Items(ui.Center).Gap(8).
						Background(pal.BgHeader).MovesWindow().
						Children(func() {
							ui.Icon(pal.BrandIcon).Size(16, 16)
							ui.Text(studioTitle).FontSize(13).Weight(gfx.WeightSemibold).Color(pal.TextPrimary)
						})
					ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)
					ui.Column().Fill().Items(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
						ui.Text(studioTitle).FontSize(18).Weight(gfx.WeightSemibold).Color(pal.TextPrimary)
						ui.Text("Dual-binary bootstrap ready (Phase 0A).").FontSize(12.5).Color(pal.TextMuted)
					})
				})
			},
		}

		opened, openErr := desktop.OpenWindow(application, winCfg, page)
		if openErr != nil {
			return openErr
		}
		win = opened
		wake := func() {
			delivery.Post(func() {
				if win != nil {
					win.Show()
				}
			})
		}
		wakeFn.Store(&wake)
		return nil
	})
}
