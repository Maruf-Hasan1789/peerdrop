package main

import (
	"context"
	"embed"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/app"
	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transfer"
	transport "github.com/Maruf-Hasan1789/peerdrop/internal/transport/tcp"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
)

var wailsApp *app.App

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

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	listener, err := transport.NewListener()

	if err != nil {
		fatal("cannot listen for connections", err)
	}

	port := listener.GetPort()

	if port == -1 {
		fatal("listener has no port", nil)
	}

	selfPeer := discovery.GetSelfPeer(port)

	d := discovery.New()

	settings, err := app.LoadOrCreateSettings()

	if err != nil {
		fatal("cannot load settings", err)
	}
	var userName string

	if settings.UserName == "" {
		userName = selfPeer.Name
	} else {
		userName = settings.UserName
	}

	selfPeer.UserName = userName
	//start registering
	go func() {
		err := d.Register(ctx, selfPeer, userName)
		if err != nil {
			slog.Error("cannot announce this device", "err", err)
			cancel()
		}
	}()

	//start browsing
	go func() {

		err := d.Browse(ctx, *selfPeer)
		if err != nil {
			slog.Error("cannot browse for devices", "err", err)
			cancel()
		}

		ticker := time.NewTicker(30 * time.Second)
		for range ticker.C {
			err := d.Browse(ctx, *selfPeer)
			if err != nil {
				slog.Error("cannot browse for devices", "err", err)
				cancel()
			}
		}

	}()

	transferRegistry := transfer.NewRegistry()

	wailsApp = app.NewApp(d, transferRegistry, selfPeer)
	d.AddObserver(wailsApp)

	err = wails.Run(&options.App{
		Title:  "PeerDrop",
		Width:  1920,
		Height: 1080,
		OnStartup: func(ctx context.Context) {
			wailsApp.Startup(ctx, settings)

			go listener.Serve(ctx, selfPeer, wailsApp.HandleConnection)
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
		cancel()
	}

}
