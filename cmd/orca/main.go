// Command orca runs the Orca photo-memories server.
package main

import (
	"context"
	"errors"
	"flag"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/sudhanva/orca/internal/auth"
	"github.com/sudhanva/orca/internal/config"
	"github.com/sudhanva/orca/internal/db"
	"github.com/sudhanva/orca/internal/photos"
	"github.com/sudhanva/orca/internal/server"
	"github.com/sudhanva/orca/web"
)

func main() {
	if err := run(); err != nil {
		slog.Error("orca failed", "err", err)
		os.Exit(1)
	}
}

func run() error {
	dev := flag.Bool("dev", false, "read templates and static files from ./web on every request instead of the embedded copy")
	envFile := flag.String("env", ".env", "path to a .env file (optional)")
	flag.Parse()

	if err := config.LoadDotEnv(*envFile); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	database, err := db.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	// Closing checkpoints the WAL.
	defer database.Close()

	store, err := photos.NewStore(cfg.UploadsDir)
	if err != nil {
		return err
	}

	var assets fs.FS = web.FS
	if *dev {
		assets = os.DirFS("web")
	}

	am := auth.New(cfg.Username, cfg.Password, cfg.SessionSecret, cfg.SessionTTL, cfg.CookieSecure)
	srv, err := server.New(cfg, database, store, am, assets, *dev)
	if err != nil {
		return err
	}
	handler, err := srv.Handler()
	if err != nil {
		return err
	}

	httpSrv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	// Listen first so a port conflict is reported before we claim to be serving.
	ln, err := net.Listen("tcp", httpSrv.Addr)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() { errCh <- httpSrv.Serve(ln) }()
	slog.Info("orca listening", "addr", "http://localhost:"+cfg.Port, "dev", *dev)

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		slog.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			return err
		}
	}
	return nil
}
