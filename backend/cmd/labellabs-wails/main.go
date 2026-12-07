package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"labellabs-backend/internal/api"
	frontendassets "labellabs-backend/internal/frontend"
	"labellabs-backend/internal/logging"
)

const (
	eventQueueSize = 128
	minimizedFlag  = "--minimized"
)

const summonShortcut = "Ctrl+Alt+Shift+L"

var version = "1.1.0"

// releaseRepo is the "owner/repo" whose GitHub Releases the update check reads.
// Release builds override it with -X main.releaseRepo from package.json.
var releaseRepo = "P-0001/label-labs"

type hostEvent struct {
	topic string
	data  map[string]any
}

func forwardHostEvents(queue <-chan hostEvent, done <-chan struct{}, emit func(string, map[string]any)) {
	for {
		select {
		case <-done:
			return
		case event, ok := <-queue:
			if !ok {
				return
			}
			select {
			case <-done:
				return
			default:
			}
			if channel := topicChannel(event.topic); channel != "" {
				emit(channel, event.data)
			}
		}
	}
}

func topicChannel(topic string) string {
	switch topic {
	case "folder":
		return "folder:progress"
	case "export":
		return "export:progress"
	case "ai.batch":
		return "ai:batch-progress"
	case "ai.install":
		return "ai:install-event"
	case "save.batch":
		return "labels:saveBatch-progress"
	default:
		return ""
	}
}

func shutdownHost(service *Service, eventDone chan struct{}, eventExited <-chan struct{}) {
	service.cancelRequests()
	service.server.SetEventSink(nil)
	close(eventDone)
	<-eventExited
	service.server.CloseFolder()
}

// appDataPath is %AppData%\Label Labs on Windows, ~/Library/Application Support/Label Labs
// on macOS and $XDG_CONFIG_HOME (~/.config)/Label Labs on Linux.
func appDataPath() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config directory: %w", err)
	}
	return filepath.Join(base, "Label Labs"), nil
}

func findRepoRoot(start string) (string, error) {
	root, err := filepath.Abs(start)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", start, err)
	}
	for {
		if info, err := os.Stat(filepath.Join(root, "src", "index.html")); err == nil && !info.IsDir() {
			return root, nil
		}
		parent := filepath.Dir(root)
		if parent == root {
			return "", fmt.Errorf("repository root not found from %s", start)
		}
		root = parent
	}
}

func frontendAssets(dev bool) (fs.FS, error) {
	if !dev {
		return frontendassets.Production()
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("get working directory: %w", err)
	}
	root, err := findRepoRoot(cwd)
	if err != nil {
		return nil, err
	}
	return devFrontendAssets(root)
}

// devFrontendAssets serves the bundles scripts/dev-frontend.js builds, not src/
// itself, because the renderer may be TypeScript.
func devFrontendAssets(root string) (fs.FS, error) {
	dir := filepath.Join(root, "build", "dev", "src")
	if info, err := os.Stat(filepath.Join(dir, "index.html")); err != nil || info.IsDir() {
		return nil, fmt.Errorf("dev frontend build not found at %s; run `bun run dev:frontend` first", dir)
	}
	return os.DirFS(dir), nil
}

func resolveWebviewRuntime(executable string) string {
	path := filepath.Join(filepath.Dir(executable), "webview2")
	info, err := os.Stat(filepath.Join(path, "msedgewebview2.exe"))
	if err != nil || info.IsDir() {
		return ""
	}
	return path
}

func mediaLoader(server *api.Server) loadMediaFunc {
	return func(ctx context.Context, path string) (api.ImageResult, error) {
		if strings.HasPrefix(path, "/thumb/") {
			return server.Thumbnail(ctx, strings.TrimPrefix(path, "/thumb/"))
		}
		return server.Image(ctx, strings.TrimPrefix(path, "/img/"))
	}
}

func main() {
	dev := flag.Bool("dev", false, "enable Wails development tools")
	minimized := flag.Bool("minimized", false, "start minimised to the taskbar (launch at login)")
	flag.Parse()

	userData, err := appDataPath()
	if err != nil {
		panic(err)
	}
	logging.Init(userData)

	executable, err := os.Executable()
	if err != nil {
		panic(err)
	}
	frontend, err := frontendAssets(*dev)
	if err != nil {
		panic(err)
	}

	webviewRuntime := resolveWebviewRuntime(executable)
	server := api.New("", filepath.Join(userData, "journal"), userData)
	service := newService(server, userData)
	service.loadSettings()
	eventQueue := make(chan hostEvent, eventQueueSize)
	eventDone := make(chan struct{})
	eventExited := make(chan struct{})
	notifier := newNativeNotifier()
	service.notify = notifier.send
	var shutdownOnce sync.Once
	shutdown := func() {
		shutdownOnce.Do(func() {
			notifier.stop()
			shutdownHost(service, eventDone, eventExited)
		})
	}

	var window *application.WebviewWindow
	var app *application.App
	options := application.Options{
		Name:     "Label Labs",
		Icon:     frontendassets.Icon(),
		Services: []application.Service{application.NewService(service)},
		Assets: application.AssetOptions{
			Handler: newAssetHandler(frontend, mediaLoader(server)),
		},
		// macOS keeps an app alive with no windows by default. This is a single-window
		// app, so closing it (red button, Cmd+Q, or a confirmed quit) must end the process
		// the same way it does on Windows and Linux; WindowClosing and ShouldQuit (below)
		// still veto a running job.
		Mac: application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
		// GTK takes the Wayland app_id and X11 class from the program name, so it must
		// match build/linux/label-labs.desktop for the taskbar icon and window grouping.
		Linux: application.LinuxOptions{ProgramName: "label-labs"},
		Windows: application.WindowsOptions{
			WebviewUserDataPath: filepath.Join(userData, "webview2"),
			WebviewBrowserPath:  webviewRuntime,
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "com.labellabs.app",
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				// Show too: a still-hidden instance would otherwise swallow every relaunch.
				if window != nil {
					window.Show()
					window.UnMinimise()
					window.Focus()
				}
			},
		},
		OnShutdown: shutdown,
	}
	if runtime.GOOS == "darwin" {
		// Dock Quit, logout and restart reach applicationShouldTerminate, which asks only
		// ShouldQuit and never runs WindowClosing, so apply the same running-job veto here.
		options.ShouldQuit = func() bool {
			if service.closingAllowed() {
				return true
			}
			if window != nil {
				window.Show()
				window.Focus()
			}
			if app != nil {
				app.Event.Emit("app:close-requested")
			}
			return false
		}
	}
	// -H windowsgui swallows the default panic, so a webview failure would otherwise
	// look like the app simply not starting. 0x800700aa means the WebView2 profile is
	// wedged (a hard-killed run leaves it that way) and only deleting it recovers.
	options.ErrorHandler = func(err error) {
		message := "Label Labs could not start its webview: " + err.Error()
		if webviewRuntime != "" {
			message = fmt.Sprintf("Label Labs could not start its bundled WebView2 runtime in %s: %v", filepath.Base(webviewRuntime), err)
		}
		if strings.Contains(strings.ToLower(err.Error()), "800700aa") {
			message += fmt.Sprintf("; delete %s and relaunch", filepath.Join(userData, "webview2"))
		}
		logging.Error("APP", message)
		fmt.Fprintln(os.Stderr, message)
		var fatal *application.FatalError
		if errors.As(err, &fatal) {
			os.Exit(1)
		}
	}

	app = application.New(options)
	service.app = app
	// Windows gets no menu bar; macOS needs it for Edit/Quit.
	if runtime.GOOS != "windows" {
		app.Menu.Set(buildAppMenu(app, func() *application.WebviewWindow { return window }, func(items []*application.MenuItem) {
			service.folderItems = items
		}))
	}
	registerContextMenus(app)
	app.Event.OnApplicationEvent(events.Common.SystemWillSleep, func(*application.ApplicationEvent) {
		app.Event.Emit("app:suspend")
	})
	app.Event.OnApplicationEvent(events.Common.SystemDidWake, func(*application.ApplicationEvent) {
		app.Event.Emit("app:resume")
	})
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		// Off the event goroutine: both calls block on the main thread.
		go func() {
			notifier.start(app)
			summon := func() {
				if window != nil {
					window.Show()
					window.UnMinimise()
					window.Focus()
				}
			}
			if err := app.GlobalShortcut.Register(summonShortcut, summon); err != nil {
				logging.Warn("APP", "global shortcut "+summonShortcut+": "+err.Error())
			}
		}()
	})
	server.SetEventSink(func(topic string, payload map[string]any) {
		select {
		case eventQueue <- hostEvent{topic: topic, data: payload}:
		case <-eventDone:
		default:
		}
	})
	go func() {
		defer close(eventExited)
		forwardHostEvents(eventQueue, eventDone, func(channel string, data map[string]any) {
			app.Event.Emit(channel, data)
		})
	}()
	defer shutdown()

	windowOptions := application.WebviewWindowOptions{
		Name:            "main",
		Title:           "Label Labs",
		Width:           1400,
		Height:          900,
		MinWidth:        1000,
		MinHeight:       600,
		Hidden:          true,
		Frameless:       true,
		EnableFileDrop:  true,
		DevToolsEnabled: *dev,
		URL:             "/",

		UseApplicationMenu: runtime.GOOS != "windows",
		Windows:            application.WindowsWindow{Theme: application.Dark},
	}
	if runtime.GOOS != "windows" {
		// Matches --surface-base so the first paint and resize gaps are not white.
		windowOptions.BackgroundColour = application.RGBA{Red: 0x00, Green: 0x12, Blue: 0x33, Alpha: 255}
	}
	if runtime.GOOS == "darwin" {
		// A frameless NSWindow has no traffic lights or native window behaviour. Keep a
		// real window with a transparent full-size title bar instead: the native traffic
		// lights overlay the renderer's #titlebar strip (which hides its own controls and
		// leaves left padding, see src/style.css) and the strip stays draggable via CSS.
		windowOptions.Frameless = false
		windowOptions.Mac = application.MacWindow{
			TitleBar:   application.MacTitleBarHiddenInset,
			Appearance: application.NSAppearanceNameDarkAqua,
		}
	}
	if runtime.GOOS == "linux" {
		// Frameless stays on for GTK: Wails 3.1 injects edge resizing for frameless
		// Linux windows (runtime drag.ts) and wails:drag starts a native move, so the
		// custom titlebar and its min/max/close buttons work as on Windows.
		windowOptions.Linux = application.LinuxWindow{Icon: frontendassets.Icon()}
	}
	window = app.Window.NewWithOptions(windowOptions)
	service.window = window
	service.focused = window.IsFocused
	window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if !service.closingAllowed() {
			e.Cancel()
			app.Event.Emit("app:close-requested")
		}
	})
	window.OnWindowEvent(events.Common.WindowRuntimeReady, func(*application.WindowEvent) {
		window.Show()
		if *minimized {
			window.Minimise()
		}
	})
	window.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
		files := event.Context().DroppedFiles()
		if len(files) > 0 {
			app.Event.Emit("app:file-drop", files[0])
		}
	})
	if err := app.Run(); err != nil {
		logging.Error("APP", "Wails app failed: "+err.Error())
		panic(err)
	}
}
