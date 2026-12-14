package main

import (
	"context"
	"flag"
	"io"
	"log/slog"

	"soloist-hub/internal/bus"
	"soloist-hub/internal/clock"
	"soloist-hub/internal/logger"
	"soloist-hub/internal/store"
	"soloist-hub/internal/upstream"
)

// serve runs the long-lived hub: upstream client + listening logger (the HTTPS API joins in M3).
func serve(ctx context.Context, args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ws := fs.String("ws", "", "Soloist WebSocket `addr:port` (loopback only); default: read ws.addr/ws.port from -data-dir")
	dataDir := fs.String("data-dir", defaultSoloistDataDir(), "Soloist data directory")
	dbPath := fs.String("db", defaultDBPath(), "hub database")
	if err := fs.Parse(args); err != nil {
		return err
	}
	resolve, err := upstream.Resolver(*ws, *dataDir)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(stderr, nil))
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
	go func() { _ = upstream.New(resolve, b.Publish, log).Run(ctx) }()
	log.Info("soloist-hub serving", "db", *dbPath)
	<-done // returns after ctx is cancelled and the in-progress play is saved
	return nil
}
