// hypomux.exe is the signed-in user's background owner. A second launch
// connects to this instance instead of reconstructing network services.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agent"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/controlapi"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/maintenance"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/startup"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/storage"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/systemproxy"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/tray"
)

func main() {
	args := os.Args[1:]
	if code, handled := runNativeHelper(args); handled {
		os.Exit(code)
	}
	var silent, background bool
	for _, arg := range args {
		switch arg {
		case "--silent":
			silent = true
		case "--background":
			background = true
		default:
			if !startup.IsStandardUIRelaunchArgument(arg) {
				fmt.Fprintf(os.Stderr, "unknown desktop argument %q; see hypomux.exe --help\n", arg)
				os.Exit(2)
			}
		}
	}
	launchSecurity := startup.PrepareDesktopLaunch(args)
	if launchSecurity.Relaunched {
		return
	}
	if launchSecurity.Blocked != nil {
		log.Print(launchSecurity.Blocked)
		if !silent && !background {
			platform.ShowOperationError(platform.DefaultLanguage(), "HypoMux could not verify your Windows account. Sign in to the desktop and open HypoMux normally.", launchSecurity.Blocked)
		}
		os.Exit(1)
	}
	err := runAgent(silent, background, launchSecurity)
	for errors.Is(err, errRetryProfile) {
		err = runAgent(false, false, launchSecurity)
	}
	if err != nil {
		log.Print(err)
		if !silent && !background {
			platform.ShowOperationError(platform.DefaultLanguage(), "The HypoMux background service stopped. Check the details below and reopen HypoMux.", err)
		}
		os.Exit(1)
	}
}

func recoverOffline() error {
	if err := startup.CheckProxyRecovery(); err != nil {
		return err
	}
	release, err := storage.Claim()
	if err != nil {
		return err
	}
	defer release()
	_, err = systemproxy.Restore()
	return err
}

func notifyExistingAgent(quiet bool) error {
	method := "agent.show"
	if quiet {
		method = "agent.ping"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	return agentclient.LocalClient().Call(ctx, method, nil)
}

func runAgent(silent, background bool, launch startup.DesktopLaunchSecurity) error {
	if err := maintenance.Check(); err != nil {
		return err
	}
	listener, err := controlapi.Listen()
	if err != nil {
		// The first process reserves the pipe before opening any user files. It
		// may still be starting, so allow time for the first request to complete.
		if connectErr := notifyExistingAgent(silent || background); connectErr != nil {
			return fmt.Errorf("无法启动或连接后台：%w", errors.Join(err, connectErr))
		}
		return nil
	}
	defer listener.Close()
	release, err := storage.Claim()
	if err != nil {
		return err
	}
	defer release()
	if err := maintenance.Check(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot, cancelBoot := context.WithCancel(ctx)
	defer cancelBoot()
	exit, endSession := signal.NotifyContext(ctx, os.Interrupt)
	defer endSession()
	quitRequests := make(chan struct{}, 1)
	var quitPending atomic.Bool
	quit := func() {
		if quitPending.CompareAndSwap(false, true) {
			quitRequests <- struct{}{}
		}
	}
	var a *agent.Agent
	cancelStartup := func() {
		cancelBoot()
		if a != nil {
			a.SetWaitingForNetwork(false)
		}
	}
	show := func() error { return agentclient.LaunchSibling("hypomux-ui.exe", launch.WindowArguments()...) }
	a, err = agent.New(agent.Host{
		Show: show, Quit: quit, CancelBoot: cancelStartup, Approve: tray.Approve,
		Privilege: services.HostPrivilegeCompatibility{
			Elevated: launch.Elevated, ProxySafe: launch.ProxyCompatible, Detail: launch.Detail,
		},
	})
	if err != nil {
		return err
	}
	if a.RepairRequired() {
		return runProfileRepair(ctx, exit, listener, a, quitRequests, !silent && !background)
	}
	settings := a.Settings.Get()
	autoStart := shouldAutoStartAcceleration(silent, settings, a.State().Snapshot)
	// Publish before accepting commands. A Stop arriving during startup must
	// never be followed by a late "waiting" state from the boot worker.
	a.SetWaitingForNetwork(autoStart)
	server := controlapi.Server{Listener: listener, Handler: a, Identify: controlapi.Identify}
	fatal := make(chan error, 2)
	serverDone := make(chan struct{})
	go func() { defer close(serverDone); fatal <- server.Serve(ctx) }()
	showWindow := func() {
		if err := show(); err != nil {
			platform.ShowOperationError(a.Settings.Observation().Language, "Could not open the HypoMux window. Check the installation and try again.", err)
		}
	}
	go func() {
		fatal <- tray.Run(ctx, tray.Actions{
			Changed: a.StateChanged,
			Current: func() tray.Status {
				prefs := a.Settings.Observation()
				return tray.FromView(a.State(), prefs.SystemProxyTakeover, prefs.Language == "en")
			},
			Show: showWindow,
			Command: func(start bool) {
				cancelStartup()
				if _, err := a.Command(ctx, start, a.Settings.Observation().Mode); err != nil {
					advice := "Could not stop aggregation. Open HypoMux to check the network status and retry cleanup."
					if start {
						advice = "Could not start aggregation. Open HypoMux to check the selected links and startup warnings."
					}
					platform.ShowOperationError(a.Settings.Observation().Language, advice, err)
				}
			},
			SetRateSource: func(mode, source string) {
				if err := a.SetRateSource(mode, source); err != nil {
					platform.ShowOperationError(a.Settings.Observation().Language, "Could not save the speed source. Check the current mode and try again.", err)
				}
			},
			Quit:       quit,
			EndSession: endSession,
		})
	}()
	if autoStart {
		go func() {
			defer a.SetWaitingForNetwork(false)
			wait, stop := context.WithTimeout(boot, autoStartAdapterWaitTimeout)
			defer stop()
			wifi := startup.NewWiFiConnector()
			err := runAutoStartAcceleration(wait, settings, func(ctx context.Context) error {
				return waitForSelectedAdapters(ctx, settings.SelectedAdapterIDs, autoStartAdapterPollInterval, a.Adapters.List,
					func(ctx context.Context) error {
						return prepareBootWiFi(ctx, settings.Settings, a.Settings.Current(), wifi.TryConnect)
					})
			}, func(mode string) (services.EngineSnapshot, error) {
				// A preference may have changed during the final OS enumeration,
				// including a scan that immediately found all adapters.
				if !loginInputsMatch(settings.Settings, a.Settings.Current()) {
					return services.EngineSnapshot{}, context.Canceled
				}
				return a.Command(boot, true, mode)
			}, func(phase, _ string) {
				// The Agent projects the accepted start over the wait. Clearing
				// before Command accepts it would briefly advertise an idle UI.
				if phase != "starting" {
					a.SetWaitingForNetwork(false)
				}
			})
			if err != nil && !errors.Is(err, context.Canceled) {
				a.Logs.RecordEvent("auto_start", "failed", map[string]any{"reason": err.Error()})
			}
		}()
	}
	if !silent && !background {
		showWindow()
	}
	var serveErr error
	var remaining = 2
waitForExit:
	for {
		select {
		case serveErr = <-fatal:
			remaining--
			break waitForExit
		case <-exit.Done():
			break waitForExit
		case <-quitRequests:
			if err := a.TryClose(); err != nil {
				quitPending.Store(false)
				message := "网络清理未完成，后台和托盘已保留。请检查后重试停止并退出。"
				if a.Settings.Cached().Language == "en" {
					message = "Network cleanup failed. The background agent and tray are still available. Check the error and retry Stop and quit."
				}
				go platform.ShowErrorMessage("HypoMux", message+"\n\n"+err.Error())
				continue
			}
			break waitForExit
		}
	}
	cancelStartup()
	closeErr := a.Close()
	_ = listener.Close()
	select {
	case <-serverDone:
	case <-time.After(time.Second):
	}
	cancel()
	for range remaining {
		select {
		case <-fatal:
		case <-time.After(time.Second):
		}
	}
	return errors.Join(serveErr, closeErr)
}

func runCoreServiceSelfTest(ctx context.Context) error {
	client := engineclient.New()
	defer client.Kill()
	hello, err := client.EnsureElevated(ctx)
	if err != nil {
		return err
	}
	if !hello.Elevated {
		return fmt.Errorf("Core Service 未报告管理员身份")
	}
	if hello.Launcher != "service" || hello.Fallback {
		return fmt.Errorf("连接未使用已安装 Core Service（launcher=%s fallback=%t）", hello.Launcher, hello.Fallback)
	}
	for _, method := range []string{"engine.status", "health.check", "engine.status"} {
		var response map[string]any
		if err := client.Request(ctx, method, nil, &response); err != nil {
			return fmt.Errorf("%s：%w", method, err)
		}
	}
	return nil
}

func shouldAutoStartAcceleration(startSilent bool, settings config.Profile, state services.EngineSnapshot) bool {
	if !startSilent || !settings.Autostart || !settings.AutoStartEngine ||
		state.Phase != "stopped" || state.CleanupPending || state.Stale {
		return false
	}
	// A startup recovery notice means Windows settings were edited or the
	// journal couldn't establish ownership. Leave takeover to a manual start.
	return settings.Mode != "proxy" || !settings.SystemProxyTakeover || state.Reason == ""
}

const (
	autoStartAdapterPollInterval = 2 * time.Second
	autoStartAdapterWaitTimeout  = 2 * time.Minute
)

func runAutoStartAcceleration(
	ctx context.Context,
	settings config.Profile,
	waitUntilReady func(context.Context) error,
	start func(string) (services.EngineSnapshot, error),
	setStatus func(string, string),
) error {
	if waitUntilReady != nil {
		if err := waitUntilReady(ctx); err != nil {
			if errors.Is(err, context.Canceled) {
				setStatus("stopped", settings.Mode)
			} else {
				setStatus("failed", settings.Mode)
			}
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	setStatus("starting", settings.Mode)
	snapshot, err := start(settings.Mode)
	if err != nil {
		setStatus("failed", settings.Mode)
		return err
	}
	setStatus(snapshot.Phase, snapshot.Mode)
	return nil
}

// Re-read preferences while waiting: disabling startup or changing its inputs
// cancels this boot attempt instead of starting an obsolete configuration.
func loginInputsMatch(expected, current config.Settings) bool {
	return current.Autostart && current.AutoStartEngine && current.Mode == expected.Mode &&
		(current.Mode != "proxy" || current.SystemProxyTakeover == expected.SystemProxyTakeover) &&
		slices.Equal(current.SelectedAdapterIDs, expected.SelectedAdapterIDs)
}

func prepareBootWiFi(ctx context.Context, expected, current config.Settings, connect func(context.Context, []string) error) error {
	if !loginInputsMatch(expected, current) {
		return context.Canceled
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !current.AutoConnectWiFi {
		return nil
	}
	return connect(ctx, current.SelectedAdapterIDs)
}

func waitForSelectedAdapters(
	ctx context.Context,
	selectedIDs []string,
	pollInterval time.Duration,
	list func() ([]services.AdapterView, error),
	prepare ...func(context.Context) error,
) error {
	wanted := make(map[string]struct{}, len(selectedIDs))
	for _, id := range selectedIDs {
		if id = strings.TrimSpace(id); id != "" {
			wanted[id] = struct{}{}
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	if pollInterval <= 0 {
		pollInterval = autoStartAdapterPollInterval
	}

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	missing := make([]string, 0, len(wanted))
	var lastListErr, lastWiFiErr error
	for {
		for _, request := range prepare {
			if err := request(ctx); err != nil {
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return err
				}
				lastWiFiErr = err
			}
		}
		adapters, err := list()
		if err == nil {
			lastListErr = nil
			available := make(map[string]struct{}, len(adapters))
			for _, adapter := range adapters {
				available[adapter.ID] = struct{}{}
			}
			missing = missing[:0]
			for id := range wanted {
				if _, ok := available[id]; !ok {
					missing = append(missing, id)
				}
			}
			if len(missing) == 0 {
				return nil
			}
			sort.Strings(missing)
		} else {
			lastListErr = err
		}

		select {
		case <-ctx.Done():
			if lastListErr != nil {
				return fmt.Errorf("等待开机网卡就绪失败：%v：%w", lastListErr, ctx.Err())
			}
			if lastWiFiErr != nil {
				return fmt.Errorf("等待开机网卡就绪超时（缺少：%s）；最近的 Wi-Fi 连接提示：%v：%w", strings.Join(missing, "、"), lastWiFiErr, ctx.Err())
			}
			return fmt.Errorf("等待开机网卡就绪超时（缺少：%s）；请检查网线、Wi-Fi 自动连接和 DHCP：%w", strings.Join(missing, "、"), ctx.Err())
		case <-ticker.C:
		}
	}
}
