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

	if !cfg.CookieSecure {
		slog.Warn("COOKIE_SECURE is off: the session cookie will be sent over plain HTTP. Serve Orca over HTTPS and set COOKIE_SECURE=true unless this is a local test.")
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
		// A whole upload (up to MAX_UPLOAD_MB over a phone connection) is read and processed within
		// these, so they are generous; they exist so a stalled client can't hold a connection forever.
		ReadTimeout:    15 * time.Minute,
		WriteTimeout:   20 * time.Minute,
		IdleTimeout:    2 * time.Minute,
		MaxHeaderBytes: 32 << 10,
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
