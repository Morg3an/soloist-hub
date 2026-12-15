package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"soloist-hub/internal/api"
	"soloist-hub/internal/auth"
	"soloist-hub/internal/bus"
	"soloist-hub/internal/clock"
	"soloist-hub/internal/logger"
	"soloist-hub/internal/logx"
	"soloist-hub/internal/state"
	"soloist-hub/internal/store"
	"soloist-hub/internal/upstream"
)

const auditRetention = 90 * 24 * time.Hour

// serve runs the long-lived hub: upstream client, listening logger and the HTTPS API.
func serve(ctx context.Context, args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ws := fs.String("ws", "", "Soloist WebSocket `addr:port` (loopback only); default: read ws.addr/ws.port from -data-dir")
	dataDir := fs.String("data-dir", defaultSoloistDataDir(), "Soloist data directory")
	dbPath := fs.String("db", defaultDBPath(), "hub database")
	listen := fs.String("listen", "127.0.0.1:8443", "HTTPS `addr:port`; LAN exposure is opt-in, see docs/security.md §5")
	tlsDir := fs.String("tls-dir", defaultTLSDir(), "TLS directory (soloist-hub cert init)")
	maxVolume := fs.Int("max-volume", 80, "volume ceiling for every caller (0-100)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx) // also stopped when the HTTPS server fails, see below
	defer stop()
	if *maxVolume < 0 || *maxVolume > 100 {
		return errors.New("-max-volume must be 0-100")
	}
	_, port, err := net.SplitHostPort(*listen)
	if err != nil {
		return fmt.Errorf("-listen: %w", err)
	}
	resolve, err := upstream.Resolver(*ws, *dataDir)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{ReplaceAttr: logx.ReplaceAttr}))
	// No certificate yet (first start, or `cert init` skipped on upgrade): make a loopback-only
	// one, as `cert init` without -host would, rather than exit and stop the logger with us.
	if _, err := os.Stat(filepath.Join(*tlsDir, "server.pem")); errors.Is(err, os.ErrNotExist) {
		if err := auth.InitCerts(*tlsDir, nil, time.Now()); err != nil {
			return err
		}
		log.Warn("created a loopback-only certificate; run `soloist-hub cert init -host ...` for LAN access", "ca", filepath.Join(*tlsDir, auth.CAFile))
	}
	cert, hosts, err := auth.LoadServer(*tlsDir)
	if err != nil {
		return err
	}
	db, err := store.Open(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	b := bus.New[upstream.Event]()
	sub := b.Subscribe(1024, bus.Block) // the logger must never miss an event
	done := make(chan struct{})
	go func() {
		logger.Run(ctx, sub.C, db, clock.Real{}, log)
		close(done)
	}()
	st := state.New(clock.Real{})
	go st.Run(ctx, b.Subscribe(1024, bus.Block).C)
	up := upstream.New(resolve, b.Publish, log)
	go func() { _ = up.Run(ctx) }()
	go prune(ctx, db, log)

	srv := api.NewHTTPServer(*listen, api.New(api.Config{Hosts: hosts, Port: port, MaxVolume: *maxVolume}, db, st, b, up, clock.Real{}, log).Handler(), cert, log)
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	srvErr := make(chan error, 1)
	go func() { srvErr <- srv.ServeTLS(ln, "", "") }()
	log.Info("soloist-hub serving", "db", *dbPath, "listen", ln.Addr().String(), "hosts", hosts, "max_volume", *maxVolume)

	select {
	case err = <-srvErr:
		log.Error("https server stopped", "err", err)
	case <-ctx.Done():
	}
	stop() // the logger and upstream client end on ctx; without this a server error would hang <-done
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
	<-done // returns after ctx is cancelled and the in-progress play is saved
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

// prune keeps the audit log at 90 days and drops expired sessions and pairing codes,
// at start and daily.
// shortcut: retention by age only (security.md also says "rotate by size"); a single
// household writes a few thousand rows a day, add a size cap if that changes.
func prune(ctx context.Context, db *store.Store, log *slog.Logger) {
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		if n, err := db.PruneAudit(ctx, time.Now().Add(-auditRetention)); err != nil {
			log.Error("prune audit log", "err", err)
		} else if n > 0 {
			log.Info("pruned audit log", "rows", n)
		}
		if err := db.PruneAuth(ctx, time.Now()); err != nil {
			log.Error("prune sessions", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
