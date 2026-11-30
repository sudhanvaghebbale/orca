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

	"github.com/sudhanva/orca/internal/config"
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
	dataDir := flag.String("data", "./data", "folder for the encrypted library, its key file, settings and uploads")
	addr := flag.String("addr", ":3000", "address to listen on")
	flag.Parse()

	paths := config.Paths{Dir: *dataDir}
	if err := os.MkdirAll(paths.Dir, 0o700); err != nil {
		return err
	}
	settings, err := config.Open(paths.Settings())
	if err != nil {
		return err
	}
	store, err := photos.NewStore(paths.Uploads())
	if err != nil {
		return err
	}

	var assets fs.FS = web.FS
	if *dev {
		assets = os.DirFS("web")
	}

	srv, err := server.New(server.Options{Paths: paths, Settings: settings, Store: store, Assets: assets, Dev: *dev})
	if err != nil {
		return err
	}
	// Closing checkpoints the WAL.
	defer srv.Close()
	handler, err := srv.Handler()
	if err != nil {
		return err
	}

	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		// A whole upload (up to the upload limit, over a phone connection) is read and processed within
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
	slog.Info("orca listening", "addr", ln.Addr().String(), "data", paths.Dir, "dev", *dev)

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
