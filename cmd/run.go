package cmd

import (
	"io/fs"
	"net/http"
	"strings"

	apiPkg "github.com/lugvitc/amazingwhats/api"
	"github.com/lugvitc/amazingwhats/internal/misc"
	"github.com/lugvitc/amazingwhats/internal/server"
	"github.com/lugvitc/amazingwhats/internal/store"
	"github.com/lugvitc/amazingwhats/internal/tray"
	"github.com/urfave/cli"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/updater"
	"github.com/wailsapp/wails/v3/pkg/updater/providers/github"
)

// assetHandler keeps the /cached-image/ route (and its path-traversal guard)
// in front of the embedded frontend assets. In v2 this was the AssetServer
// fallback Handler; in v3 Assets.Handler serves every request, so the two
// handlers are composed explicitly here.
func assetHandler(assets fs.FS) http.Handler {
	files := application.AssetFileServerFS(assets)
	cachedImages := server.NewAssetFileServer()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/cached-image/") {
			cachedImages.ServeHTTP(w, r)
			return
		}
		files.ServeHTTP(w, r)
	})
}

const (
	// updaterRepository is the GitHub Releases feed the in-app updater reads.
	updaterRepository = "SugeethJSA/amazingwhats"
	// updaterChecksumAsset is the exact name of the checksum sidecar published
	// alongside every updater asset (see the release workflows).
	updaterChecksumAsset = "SHA256SUMS"
)

// updaterAssetMatcher pins the updater to the single-entry archives produced
// by the release workflows. The GitHub provider's default matcher accepts any
// asset whose name contains both the platform and the architecture; our
// releases also ship a licensed ZIP and a raw exe, and only an archive with a
// single top-level entry can be promoted by Wails' helper for the swap.
// Falling back to the default is done only for an unrecognised platform.
func updaterAssetMatcher(req updater.CheckRequest, assets []github.ReleaseAsset) int {
	var want string
	switch req.Platform {
	case "windows":
		want = "amazingwhats-windows-" + req.Arch + ".zip"
	case "darwin":
		want = "amazingwhats-darwin-" + req.Arch + ".zip"
	case "linux":
		want = "amazingwhats-linux-" + req.Arch + ".AppImage"
	}
	if want == "" {
		return github.DefaultAssetMatcher(req, assets)
	}
	for i, a := range assets {
		if a.Name == want {
			return i
		}
	}
	return -1
}

func run(assets fs.FS) cli.ActionFunc {
	return func(ctx *cli.Context) error {
		// Legacy config migration runs inside misc.defaultConfigDir() at package
		// init, before internal/settings reads it. It is non-fatal and idempotent.

		// v3 service lifecycle: the Api service loads and closes the settings
		// file in ServiceStartup / ServiceShutdown so the handle stays open for
		// the whole application lifetime.

		// The second-instance callback is installed before the window exists;
		// capture the variable and guard against an early notification.
		var window *application.WebviewWindow
		var systray *tray.Tray
		// Set on the main window's genuine quit path so secondary windows stop
		// cancelling their close hooks during app shutdown.
		var quitting bool

		// Read the saved setting before creating the window so a background
		// start never flashes a visible window. --hidden is used by the OS
		// autostart entry and by anyone launching from the command line.
		store.LoadSettings()
		startHidden := ctx.Bool("hidden")
		if value, ok := store.GetSettings()["runInBackground"].(bool); ok && value {
			startHidden = true
		}

		app := application.New(application.Options{
			Name:        misc.AppName,
			Description: "An unofficial WhatsApp client.",
			OnShutdown: func() {
				// Shutdown can fire before the tray is built (e.g. a failed
				// startup or an early quit). Calling Destroy on a nil tray
				// dereferences it and crashes the whole process on exit.
				if systray != nil {
					systray.Destroy()
				}
				// Clear the shared backfill-window handle first: any late
				// watcher callback already queued on the main thread re-checks
				// this handle and becomes a no-op instead of touching a window
				// that is about to be destroyed.
				apiPkg.SetBackfillWindow(nil)
			},
			Assets: application.AssetOptions{
				Handler: assetHandler(assets),
			},
			SingleInstance: &application.SingleInstanceOptions{
				UniqueID: misc.AppID,
				OnSecondInstanceLaunch: func(_ application.SecondInstanceData) {
					if window == nil {
						return
					}
					// Same main-thread requirement as the tray's Open action.
					application.InvokeAsync(func() {
						window.UnMinimise()
						window.Show()
						window.Focus()
					})
				},
			},
			// These flags only suppress v3's automatic quit when the last window
			// closes. They do NOT keep the window alive: the default WindowClosing
			// listener destroys it, which is why the tray's Open action could not
			// restore it. The close hook below decides hide-vs-quit explicitly.
			Windows: application.WindowsOptions{
				DisableQuitOnLastWindowClosed: true,
			},
			Mac: application.MacOptions{
				ApplicationShouldTerminateAfterLastWindowClosed: false,
			},
			Linux: application.LinuxOptions{
				ProgramName:                   misc.AppName,
				DisableQuitOnLastWindowClosed: true,
			},
		})

		// The Wails single-instance mechanism above is scoped to the login
		// session (a named mutex on Windows, the session bus on Linux, a
		// temp-dir lock on macOS), so a process from another session, or from
		// a desktop port whose session bus is unavailable, can get past it.
		// Take the per-user file lock before any service opens the session
		// database: the OS owns it and releases it on exit or crash, so a
		// second instance is refused instead of corrupting account storage.
		// A normal second launch never reaches this point: Wails hands it to
		// the running instance above and exits.
		instanceLock, err := misc.AcquireInstanceLock(misc.ConfigDir)
		if err != nil {
			return err
		}
		defer func() { _ = instanceLock.Close() }()

		window = app.Window.NewWithOptions(application.WebviewWindowOptions{
			Title:  misc.AppName,
			Width:  1024,
			Height: 768,
			Hidden: startHidden,
			// A:1 is preserved byte-for-byte from the v2 RGBA option.
			BackgroundColour: application.NewRGBA(27, 38, 54, 1),
			Linux: application.LinuxWindow{
				WindowIsTranslucent: false,
				// Software rendering avoids WebKitGTK GPU-process crashes across
				// mixed Mesa/NVIDIA/Wayland setups.
				WebviewGpuPolicy: application.WebviewGpuPolicyNever,
			},
		})

		api := apiPkg.New(app, window)
		api.SetStartedHidden(startHidden)
		app.RegisterService(application.NewService(api))

		// General > "Minimize to system tray" controls close behaviour.
		//
		// Wails v3 runs hooks before its default WindowClosing listener. Cancelling
		// there is the only way to keep the window object alive for the tray's
		// Open action; without Cancel, the default listener marks it destroyed and
		// removes it from the window manager, so Show() on a tray click is a no-op.
		// Reading the setting at close time makes UI toggles effective immediately.
		window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
			if api.MinimizeToTray() {
				event.Cancel()
				window.Hide()
				return
			}
			// Suppressed auto-quit is not a quit: terminate explicitly after the
			// native close has been allowed to proceed.
			quitting = true
			application.InvokeAsync(func() { app.Quit() })
		})

		// CALL-003: one dedicated, hidden call window owns the call UI. It
		// loads /call.html, a separate Vite entry that renders ONLY the call
		// surface — never the chat SPA. The api package toggles its visibility
		// when call events fire. This window is intentionally separate from
		// the single-instance/tray restore path used for the main window.
		callWindow := app.Window.NewWithOptions(application.WebviewWindowOptions{
			Title: "amazingwhats Call",
			URL:   "/call.html",
			// A compact but genuinely usable stage: the 420x560 card used to
			// cram remote video, tiles and four rows of tiny buttons into a
			// phone-sized window. The window stays resizable.
			Width:       760,
			Height:      600,
			AlwaysOnTop: true,
			Hidden:      true,
		})
		apiPkg.SetCallWindow(callWindow)

		// D-BACKFILLWINDOW-001: one dedicated, hidden progress window owns the
		// live "backfill all groups" table. It loads the SAME index bundle with
		// a distinct query (?window=backfill); main.tsx routes that query to
		// BackfillWindow instead of the chat SPA. Keeping it on the main entry
		// avoids a third Vite entry while still giving the progress view its own
		// WebviewWindow, exactly like the call window above.
		//
		// The api package shows it when BackfillAllGroups starts and hides it
		// once every tracked session settles. It is deliberately outside the
		// single-instance/tray restore path used for the main window.
		backfillWindow := app.Window.NewWithOptions(application.WebviewWindowOptions{
			Title:  "amazingwhats Backfill Progress",
			URL:    "/?window=backfill",
			Width:  900,
			Height: 640,
			Hidden: true,
		})
		// The native close button hides instead of destroying this secondary
		// window, so a later run can show the same window again. The frontend
		// Close button uses the same hide path via CloseBackfillWindow.
		// During app shutdown we must NOT cancel the close: doing so would keep
		// the window alive and hang Quit. Clear the shared handle here too, so
		// any queued show/hide callback becomes a harmless no-op.
		backfillWindow.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
			if quitting {
				apiPkg.SetBackfillWindow(nil)
				return
			}
			event.Cancel()
			backfillWindow.Hide()
		})
		apiPkg.SetBackfillWindow(backfillWindow)

		// Inbuilt update checker. The Wails v3 updater is wired with a GitHub
		// Releases provider; digest verification is handled by the provider via
		// the SHA256SUMS sidecar asset. No CheckInterval is set — checks are
		// manual (CheckForUpdates) plus one silent startup check, so no window
		// ever pops up unexpectedly. Provider/init failures are non-fatal: log
		// them and let the app run normally offline and in dev builds. The
		// service is only marked ready when BOTH steps succeed, so no code path
		// ever calls Updater.Check on an uninitialised updater.
		//
		// D-UPDATER-001: production Wails builds replace app.Logger with a
		// handler that writes to io.Discard, so warnings sent there were
		// invisible in a shipped binary. Every updater diagnostic below uses
		// the global slog logger, which honours AMAZINGWHATS_LOG_FILE from
		// main.go and therefore reaches a real log file in production.
		rawVersion := ctx.App.Version
		currentVersion := apiPkg.NormalizeUpdateVersion(rawVersion)
		apiPkg.LogUpdaterSnapshot(rawVersion, currentVersion, updaterRepository, updaterChecksumAsset)

		provider, err := github.New(github.Config{
			Repository:    updaterRepository,
			ChecksumAsset: updaterChecksumAsset,
			AssetMatcher:  updaterAssetMatcher,
		})
		if err != nil {
			apiPkg.LogUpdaterFailure("github provider", err)
		} else if err := app.Updater.Init(updater.Config{
			CurrentVersion: currentVersion,
			Providers:      []updater.Provider{provider},
		}); err != nil {
			apiPkg.LogUpdaterFailure("updater init", err)
		} else {
			apiPkg.MarkUpdaterReady(api)
		}

		// The tray lives in-process now; build it once the window and service
		// exist so every menu action has a target.
		systray = tray.New(app, window, api)

		return app.Run()
	}
}
