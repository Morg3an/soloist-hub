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
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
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
	"soloist-hub/internal/webapi"
	"soloist-hub/web"
)

// serve runs the long-lived hub: upstream client, listening logger and the HTTPS API.
func serve(ctx context.Context, args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ws := fs.String("ws", "", "Soloist WebSocket `addr:port` (loopback only); default: read ws.addr/ws.port from -data-dir")
	dataDir := fs.String("data-dir", defaultSoloistDataDir(), "Soloist data directory")
	dbPath := fs.String("db", defaultDBPath(), "hub database")
	listen := fs.String("listen", "127.0.0.1:8443", "HTTPS `addr:port[,addr:port...]`, one port; LAN exposure is opt-in, see docs/security.md §5")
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
	addrs, port, err := listenAddrs(*listen)
	if err != nil {
		return err
	}
	resolve, err := upstream.Resolver(*ws, *dataDir)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{ReplaceAttr: logx.ReplaceAttr}))
	// No certificate yet (first start, or `cert init` skipped on upgrade): make a loopback-only
	// one, as `cert init` without -host would, rather than exit and stop the logger with us.
	if _, err := os.Stat(filepath.Join(*tlsDir, "server.pem")); errors.Is(err, os.ErrNotExist) {
		if _, err := auth.InitCerts(*tlsDir, nil, time.Now()); err != nil {
			// The unit hides ca-key.pem from serve, so this needs `cert init` outside it.
			return fmt.Errorf("no server certificate and can't create one (run `soloist-hub cert init`): %w", err)
		}
		log.Warn("created a loopback-only certificate; run `soloist-hub cert init -host ...` for LAN access", "ca", filepath.Join(*tlsDir, auth.CAFile))
	}
	cert, hosts, err := auth.LoadServer(*tlsDir)
	if err != nil {
		return err
	}
	if left := time.Until(cert.Leaf.NotAfter); left < 30*24*time.Hour {
		log.Warn("server certificate expires soon: run `soloist-hub cert init -host <LAN IP>` and restart",
			"expires_at", cert.Leaf.NotAfter, "days_left", int(left.Hours()/24))
	}
	clientCAs, err := auth.LoadCA(*tlsDir) // ca.pem is public; serve never reads the CA key
	if err != nil {
		return fmt.Errorf("load the CA for client certificates: %w", err)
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

	cfg := api.Config{
		Hosts: hosts, Port: port, MaxVolume: *maxVolume, Web: web.Files(), Spotify: spotify(db, port, log),
		Version: version(), Upstream: up.Stats, CertEnd: cert.Leaf.NotAfter, ClientCAs: clientCAs,
		HashesLog: filepath.Join(filepath.Dir(*dbPath), "soloist-hashes.log"), // AGENTS.md: logged at install
	}
	srv := api.NewHTTPServer(addrs[0], api.New(cfg, db, st, b, up, clock.Real{}, log).Handler(), cert, clientCAs, log)
	// The first address (loopback) is required. Any other that isn't in the certificate or
	// can't be opened is skipped with an error, so a forgotten `cert init -host` or a VPN that
	// isn't up yet doesn't stop the hub and its logger.
	lc := net.ListenConfig{Control: freebind}
	var lns []net.Listener
	for i, a := range addrs {
		ln, err := listenOne(ctx, lc, a, hosts)
		if err == nil {
			lns = append(lns, ln)
			continue
		}
		if i == 0 {
			for _, l := range lns {
				_ = l.Close()
			}
			return err
		}
		log.Error("skipping listen address", "err", err)
	}
	srvErr := make(chan error, len(lns))
	var bound []string
	for _, ln := range lns {
		go func() { srvErr <- srv.ServeTLS(ln, "", "") }()
		bound = append(bound, ln.Addr().String())
	}
	log.Info("soloist-hub serving", "db", *dbPath, "listen", bound, "hosts", hosts, "max_volume", *maxVolume)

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

// listenAddrs splits -listen into addresses that share one port (the Origin allowlist
// is built from it).
func listenAddrs(list string) (addrs []string, port string, err error) {
	for i, a := range strings.Split(list, ",") {
		h, p, err := net.SplitHostPort(strings.TrimSpace(a))
		if err != nil {
			return nil, "", fmt.Errorf("-listen: %w", err)
		}
		if i > 0 && p != port {
			return nil, "", errors.New("-listen: all addresses must use the same port")
		}
		port = p
		addrs = append(addrs, net.JoinHostPort(h, p))
	}
	return addrs, port, nil
}

// release is the release tag, set by the release build: -ldflags "-X main.release=v1.0.0".
var release string

// version is the release tag, else the git revision the binary was built from, else "dev".
func version() string {
	if release != "" {
		return release
	}
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	var rev, dirty string
	for _, kv := range bi.Settings {
		switch {
		case kv.Key == "vcs.revision":
			rev = kv.Value
		case kv.Key == "vcs.modified" && kv.Value == "true":
			dirty = "-dirty"
		}
	}
	if len(rev) < 12 {
		return "dev"
	}
	return rev[:12] + dirty
}

// listenOne opens one HTTPS listener; its host must be a certificate name, which also
// refuses ":8443" (every interface).
func listenOne(ctx context.Context, lc net.ListenConfig, addr string, hosts []string) (net.Listener, error) {
	if h, _, _ := net.SplitHostPort(addr); !slices.Contains(hosts, h) {
		return nil, fmt.Errorf("-listen %s: %s is not in the TLS certificate; run `soloist-hub cert init -host %s`", addr, h, h)
	}
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("-listen %s: %w", addr, err)
	}
	return ln, nil
}

// freebind lets the hub listen on an IPv4 LAN address that isn't up yet (started before
// Wi-Fi, DHCP lease lost, laptop on another network): instead of failing, and stopping the
// logger with it, the listener starts working when the address comes back.
func freebind(network, _ string, c syscall.RawConn) error {
	if network != "tcp4" {
		return nil
	}
	var serr error
	if err := c.Control(func(fd uintptr) {
		serr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_FREEBIND, 1)
	}); err != nil {
		return err
	}
	return serr
}

// prune keeps the audit log at 90 days and drops expired sessions and pairing codes,
// at start and daily.
// shortcut: retention by age only (security.md also says "rotate by size"); a single
// household writes a few thousand rows a day, add a size cap if that changes.
func prune(ctx context.Context, db *store.Store, log *slog.Logger) {
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		if n, err := db.PruneAudit(ctx, time.Now().Add(-store.AuditRetention)); err != nil {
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

// spotify sets up the Web API client when the unit provides an app client ID
// (SPOTIFY_APP_CLIENT_ID) and the refresh-token key as the systemd credential webapi-key
// (docs/architecture.md §3.7). Without them, or if they are wrong, Spotify stays off and
// the rest of the hub runs.
func spotify(db *store.Store, port string, log *slog.Logger) *webapi.Client {
	id, creds := os.Getenv("SPOTIFY_APP_CLIENT_ID"), os.Getenv("CREDENTIALS_DIRECTORY")
	if id == "" {
		return nil
	}
	if creds == "" {
		log.Error("spotify off: SPOTIFY_APP_CLIENT_ID is set but there is no webapi-key credential (LoadCredentialEncrypted=)")
		return nil
	}
	key, err := os.ReadFile(filepath.Join(creds, "webapi-key")) // #nosec G304 G703 -- set by systemd for this unit, not by a caller
	if err != nil {
		log.Error("spotify off: can't read the webapi-key credential", "err", err)
		return nil
	}
	// Registered in the Spotify app; for loopback, Spotify accepts any port with this path.
	c, err := webapi.New(id, "https://127.0.0.1:"+port+"/oauth/callback", key, db)
	if err != nil {
		log.Error("spotify off", "err", err)
		return nil
	}
	return c
}
