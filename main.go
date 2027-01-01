package main

import (
	"context"
	"embed"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/app"
	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	transport "github.com/Maruf-Hasan1789/peerdrop/internal/transport/tcp"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

//go:embed all:frontend/dist
var assets embed.FS

// setupLogging writes logs to stderr. Set PEERDROP_LOG=debug for details.
func setupLogging() {
	level := slog.LevelInfo
	if strings.EqualFold(os.Getenv("PEERDROP_LOG"), "debug") {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
}

func fatal(msg string, err error) {
	slog.Error(msg, "err", err)
	os.Exit(1)
}

func main() {
	setupLogging()

	self, err := app.LoadIdentity()
	if err != nil {
		fatal("cannot load the device key", err)
	}

	listener, err := transport.NewListener(self)

	if err != nil {
		fatal("cannot listen for connections", err)
	}

	port := listener.GetPort()

	if port == -1 {
		fatal("listener has no port", nil)
	}

	settings, err := app.LoadOrCreateSettings()
	if err != nil {
		fatal("cannot load settings", err)
	}

	app.RestoreDownloadFolder(settings)

	d := discovery.New(discovery.GetSelfPeer(self.ID(), port))
	d.SetUserName(settings.UserName)
	trusted, err := app.LoadTrustedDevices()
	if err != nil {
		fatal("cannot load the trusted devices", err)
	}

	wailsApp := app.NewApp(d, self, trusted)
	d.AddObserver(wailsApp)
	d.InUse = wailsApp.HasSession
	listener.OnIncompatible = wailsApp.OnIncompatiblePeer

	discoveryCtx, stopDiscovery := context.WithCancel(context.Background())
	discoveryDone := make(chan struct{})

	var enableNotifications sync.Once

	err = wails.Run(&options.App{
		Title: "PeerDrop",
		// Fits on a small laptop screen, with room for the task bar.
		Width:     1080,
		Height:    700,
		MinWidth:  720,
		MinHeight: 520,
		OnStartup: func(ctx context.Context) {
			wailsApp.Startup(ctx, settings)

			go listener.Serve(ctx, d.Self, wailsApp.HandleConnection)
			go func() {
				defer close(discoveryDone)
				d.Run(discoveryCtx)
			}()
		},
		OnDomReady: func(ctx context.Context) {
			// Again after a reload, but permission is needed only once.
			enableNotifications.Do(func() { go wailsApp.EnableNotifications(ctx) })
		},
		OnShutdown: func(ctx context.Context) {
			wailsApp.Shutdown()
			runtime.CleanupNotifications(ctx)
			// Give discovery a moment to say goodbye to the network.
			stopDiscovery()
			select {
			case <-discoveryDone:
			case <-time.After(2 * time.Second):
			}
		},
		DragAndDrop: &options.DragAndDrop{
			EnableFileDrop:     true,
			DisableWebViewDrop: false,
		},
		Bind: []interface{}{
			wailsApp,
		},
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
	})
	if err != nil {
		slog.Error("app stopped with an error", "err", err)
	}
}
