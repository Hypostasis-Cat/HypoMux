// hypomux-ui is a disposable Wails client. The Agent owns the network.
package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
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
	args := os.Args[1:]
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(os.Stdout, "usage: hypomux-ui.exe\nFor scripting, use hypomux-cli.exe --help.")
		return
	}
	for _, arg := range args {
		if arg != "--from-agent" && !startup.IsStandardUIRelaunchArgument(arg) {
			fmt.Fprintf(os.Stderr, "unknown UI argument %q; see hypomux-ui.exe --help\n", arg)
			os.Exit(2)
		}
	}
	launch := startup.PrepareDesktopLaunch(args)
	if launch.Relaunched {
		return
	}
	if launch.Blocked != nil {
		log.Print(launch.Blocked)
		platform.ShowOperationError(platform.DefaultLanguage(), "HypoMux could not verify your Windows account. Sign in to the desktop and open HypoMux normally.", launch.Blocked)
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
		// A direct launch can carry the internal privilege relaunch marker.
		// Only an Agent-initiated window must avoid starting its parent again.
		if !slices.Contains(args, "--from-agent") {
			if launchErr := agentclient.LaunchSibling("hypomux.exe"); launchErr == nil {
				return
			}
		}
		platform.ShowOperationError(platform.DefaultLanguage(), "The window could not connect to the background service. Reopen HypoMux from the Start menu.", err)
		return
	}
	// The native repair dialog remains available without WebView2.
	if repair, err := ui.ShowRepairIfNeeded(ctx, session, hello); repair {
		if err != nil {
			platform.ShowOperationError(platform.DefaultLanguage(), "Could not open the repair instructions. Retry from the HypoMux tray icon.", err)
		}
		return
	}
	if !platform.WebView2Available() {
		platform.ShowWebView2MissingMessage()
		return
	}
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
				// Queue even a launch received before Run. Never block Wails'
				// single-instance listener waiting for the window thread.
				application.InvokeAsync(func() { desktopHost.Show() })
			},
		},
	})

	bootMode := appearanceService.StartupMode()
	mainWindow := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:            "main",
		Title:           "HypoMux",
		Width:           wails.MainWindowWidth,
		Height:          wails.MainWindowHeight,
		MinWidth:        wails.MainWindowMinWidth,
		MinHeight:       wails.MainWindowMinHeight,
		Frameless:       true,
		Hidden:          true,
		InitialPosition: application.WindowCentered,
		// WebView2's composition mode is fixed at creation. Keep the document
		// opaque until the selected DWM backdrop has been applied.
		BackgroundType:   wails.WindowBackgroundType(),
		BackgroundColour: wails.WindowBackground(bootMode),
		URL:              "/?boot=" + bootMode + "&lang=" + platform.DefaultLanguage(),
		Windows: application.WindowsWindow{
			BackdropType:                      application.None,
			Theme:                             application.SystemDefault,
			DisableFramelessWindowDecorations: false,
		},
	})

	desktopHost = wails.NewDesktopHost(app, mainWindow)
	bridge := ui.New(session, desktopHost)
	desktopHost.OnClose(func() bool { return ui.CloseWindow(bridge) })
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
