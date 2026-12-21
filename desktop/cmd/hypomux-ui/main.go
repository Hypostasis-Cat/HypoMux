// hypomux-ui is a disposable Wails client. The Agent owns the network.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/build"
	"github.com/Hypostasis-Cat/HypoMux/desktop/frontend"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/appearance"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/maintenance"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform/wails"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/startup"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/storage"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/ui"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

func main() {
	launch := startup.PrepareDesktopLaunch(os.Args[1:])
	if launch.Relaunched {
		return
	}
	if launch.Elevated {
		platform.ShowErrorMessage("HypoMux", "请使用普通用户权限打开界面。")
		return
	}
	if err := maintenance.Check(); err != nil {
		log.Print(err)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := agentclient.LocalClient()
	session, hello, err := agentclient.Connect(ctx, client)
	if err != nil {
		if len(os.Args) == 1 {
			if launchErr := agentclient.LaunchSibling("hypomux.exe"); launchErr == nil {
				return
			}
		}
		platform.ShowErrorMessage("HypoMux", err.Error())
		return
	}
	// The native repair dialog remains available without WebView2.
	if repair, err := ui.ShowRepairIfNeeded(ctx, session, hello); repair {
		if err != nil {
			platform.ShowErrorMessage("HypoMux", err.Error())
		}
		return
	}
	if !platform.WebView2Available() {
		platform.ShowWebView2MissingMessage()
		return
	}
	var mainWindow application.Window
	var desktopHost *wails.DesktopHost
	appearanceService := appearance.NewAppearanceService()
	appearanceBackground := appearance.NewAppearanceBackgroundHandler(appearanceService)
	frontendAssets := application.AssetFileServerFS(frontend.Assets)
	app := application.New(application.Options{
		Name:        "HypoMux",
		Description: "HypoMux",
		Icon:        build.Icon,
		Assets: application.AssetOptions{
			Handler: http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				if request.URL.Path == appearance.AppearanceBackgroundPath {
					appearanceBackground.ServeHTTP(response, request)
					return
				}
				frontendAssets.ServeHTTP(response, request)
			}),
		},
		Windows: application.WindowsOptions{WebviewUserDataPath: webViewProfile()},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: false,
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "io.hypomux.desktop",
			OnSecondInstanceLaunch: func(_ application.SecondInstanceData) {
				if desktopHost != nil {
					desktopHost.Show()
				} else if mainWindow != nil {
					mainWindow.Show().Focus()
				}
			},
		},
	})

	mainWindow = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:            "main",
		Title:           "HypoMux",
		Width:           wails.MainWindowWidth,
		Height:          wails.MainWindowHeight,
		MinWidth:        wails.MainWindowMinWidth,
		MinHeight:       wails.MainWindowMinHeight,
		Frameless:       true,
		Hidden:          true,
		InitialPosition: application.WindowCentered,
		// Wails only applies Windows backdrops after WebView2 is ready when the
		// window uses its translucent composition path. Using Transparent here
		// leaves the first launch on an uninitialised fallback until a later
		// appearance change happens to reapply the DWM material.
		BackgroundType:   application.BackgroundTypeTranslucent,
		BackgroundColour: application.NewRGBA(0, 0, 0, 0),
		URL:              "/",
		Windows: application.WindowsWindow{
			BackdropType:                      application.None,
			Theme:                             application.SystemDefault,
			DisableFramelessWindowDecorations: false,
		},
	})

	desktopHost = wails.NewDesktopHost(app, mainWindow)
	bridge := ui.New(session, desktopHost)
	desktopHost.OnClose(func() { ui.CloseWindow(bridge) })
	app.RegisterService(application.NewService(bridge))
	app.RegisterService(application.NewService(desktopHost))
	app.RegisterService(application.NewService(appearanceService))
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(_ *application.ApplicationEvent) {
		go ui.Watch(ctx, bridge, desktopHost.Quit)
		// Still reveal the window if the JavaScript startup path failed.
		time.AfterFunc(4*time.Second, desktopHost.ShowStartup)
	})
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

// Preserve the profile used by the original executable when the UI moves into
// its own process. An explicit data directory isolates all client storage too.
func webViewProfile() string {
	if os.Getenv("HYPOMUX_DATA_DIR") == "" && os.Getenv("APPDATA") != "" {
		return filepath.Join(os.Getenv("APPDATA"), "hypomux.exe")
	}
	return filepath.Join(storage.Directory(), "wv")
}
