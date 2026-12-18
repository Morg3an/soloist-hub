package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"soloist-hub/internal/auth"
	"soloist-hub/internal/health"
)

// Seams for tests: the commands doctor asks, and where /proc is.
var (
	runCmd = func(name string, args ...string) (string, error) {
		out, err := exec.Command(name, args...).Output() // #nosec G204 -- fixed commands (getconf, systemctl, systemd-analyze)
		return string(out), err
	}
	procDir = "/proc"
)

const (
	okLevel   = "ok"
	warnLevel = "warn"
	failLevel = "FAIL"
)

// doctor checks this install and prints one line per check with what to do. It changes
// nothing. It fails (exit 1) when anything would stop the hub or Soloist or expose them.
func doctor(_ context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbPath := dbFlag(fs)
	soloistDir := fs.String("data-dir", defaultSoloistDataDir(), "Soloist data directory")
	tlsDir := fs.String("tls-dir", defaultTLSDir(), "TLS directory")
	wsPort := fs.Int("ws-port", 9090, "Soloist WebSocket port")
	hubPort := fs.Int("hub-port", 8443, "hub HTTPS port")
	container := fs.Bool("container", os.Getenv("SOLOIST_HUB_CONTAINER") != "", "check the hub container (set by the image)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		unitDir = filepath.Join(d, "systemd", "user")
	}
	hashesLog := filepath.Join(filepath.Dir(*dbPath), "soloist-hashes.log")
	now := time.Now()

	failed := 0
	report := func(level, name, msg string) {
		if level == failLevel {
			failed++
		}
		_, _ = fmt.Fprintf(stdout, "%-4s  %-24s %s\n", level, name, msg)
	}
	report(okLevel, "version", "soloist-hub "+version())
	if *container {
		// No units or host sandbox to check; Soloist's data dir (and its key) is in the other container.
		checkSoloist(report, hashesLog, "/opt/soloist/soloist", "", now)
	} else {
		checkGlibc(report)
		checkUnits(report)
		checkAppArmor(report, unitDir)
		checkSandbox(report)
		checkSoloist(report, hashesLog, filepath.Join(home, ".local", "bin", "soloist"), *soloistDir, now)
	}
	checkFiles(report, *dbPath, *tlsDir, now)
	checkPorts(report, *wsPort, *hubPort)
	if failed > 0 {
		return fmt.Errorf("doctor: %d check(s) failed", failed)
	}
	return nil
}

type reporter func(level, name, msg string)

func checkGlibc(report reporter) {
	out, err := runCmd("getconf", "GNU_LIBC_VERSION") // "glibc 2.39"
	v := strings.TrimPrefix(strings.TrimSpace(out), "glibc ")
	major, minor, _ := strings.Cut(v, ".")
	n, _ := strconv.Atoi(strings.SplitN(minor, ".", 2)[0])
	switch {
	case err != nil || major != "2":
		report(failLevel, "glibc", "not found (musl?): Soloist needs glibc 2.38 or newer")
	case n < 38:
		report(failLevel, "glibc", v+" is too old: Soloist needs glibc 2.38 or newer")
	default:
		report(okLevel, "glibc", v)
	}
}

func checkUnits(report reporter) {
	for _, u := range []string{"soloist.service", "soloist-hub.service", "soloist-hub-expiry.timer"} {
		out, err := runCmd("systemctl", "--user", "show", u, "-p", "LoadState,ActiveState,UnitFileState,ExecMainStatus")
		if err != nil {
			report(failLevel, "systemd", "systemctl --user doesn't work: soloist-hub needs systemd user services")
			return
		}
		p := map[string]string{}
		for _, line := range strings.Split(out, "\n") {
			if k, v, ok := strings.Cut(line, "="); ok {
				p[k] = v
			}
		}
		switch {
		case p["LoadState"] != "loaded" && strings.HasSuffix(u, ".timer"):
			report(warnLevel, u, "not installed, so no expiry alerts: run install.sh from the release")
		case p["LoadState"] != "loaded":
			report(failLevel, u, "not installed: run install.sh from the release")
		case u == "soloist.service" && p["ExecMainStatus"] == "10":
			report(failLevel, u, "exited 10, the build expired: install a new one from developer.spotify.com")
		case p["ActiveState"] != "active":
			report(warnLevel, u, p["ActiveState"]+": see systemctl --user status "+u)
		case p["UnitFileState"] != "enabled":
			report(warnLevel, u, "running but doesn't start at login: systemctl --user enable "+u)
		default:
			report(okLevel, u, "active, starts at login")
		}
	}
}

// checkAppArmor: Ubuntu's AppArmor limit on user namespaces stops the units' sandbox
// (docs/security.md §6); install.sh adds apparmor-userns.conf so they can start.
func checkAppArmor(report reporter, unitDir string) {
	b, err := os.ReadFile(filepath.Join(procDir, "sys", "kernel", "apparmor_restrict_unprivileged_userns"))
	if err != nil || strings.TrimSpace(string(b)) != "1" {
		return
	}
	var missing []string
	for _, u := range []string{"soloist-hub", "soloist"} {
		if _, err := os.Stat(filepath.Join(unitDir, u+".service.d", "apparmor-userns.conf")); err != nil { // #nosec G703 -- the user's own systemd config dir
			missing = append(missing, u)
		}
	}
	if len(missing) > 0 {
		report(failLevel, "sandbox", "AppArmor limits user namespaces here (Ubuntu), so "+strings.Join(missing, " and ")+
			" can't start without apparmor-userns.conf: run install.sh again")
		return
	}
	report(warnLevel, "sandbox", "reduced on this system: AppArmor blocks systemd's filesystem sandbox (Ubuntu); "+
		"the syscall filter and NoNewPrivileges still apply")
}

var exposure = regexp.MustCompile(`Overall exposure level for \S+: ([0-9.]+)`)

func checkSandbox(report reporter) {
	for _, u := range []string{"soloist.service", "soloist-hub.service"} {
		out, err := runCmd("systemd-analyze", "--user", "security", u, "--no-pager")
		m := exposure.FindStringSubmatch(out)
		if err != nil || m == nil {
			continue // not installed or no systemd-analyze: checkUnits says why
		}
		if score, _ := strconv.ParseFloat(m[1], 64); score > 2 {
			report(warnLevel, "exposure", u+" scores "+m[1]+" (the shipped unit scores under 2; lower is better)")
		} else {
			report(okLevel, "exposure", u+" scores "+m[1])
		}
	}
}

func checkSoloist(report reporter, hashesLog, bin, dataDir string, now time.Time) {
	if b, ok := health.SoloistBuild(hashesLog); !ok {
		report(warnLevel, "soloist build", "no entry in "+hashesLog+": log the release you installed (README)")
	} else {
		day := b.ExpiresAt.Local().Format(time.DateOnly)
		switch d := b.DaysLeft(now); {
		case d <= 0:
			report(failLevel, "soloist build", b.Version+" expired on "+day+": install a new build from developer.spotify.com")
		case d <= 14:
			report(warnLevel, "soloist build", fmt.Sprintf("%s expires in %d days (%s): get a new build soon", b.Version, d, day))
		default:
			report(okLevel, "soloist build", fmt.Sprintf("%s, expires in %d days", b.Version, d))
		}
	}

	switch sum, logged := fileSHA256(bin), loggedHash(hashesLog, "soloist"); {
	case sum == "":
		report(warnLevel, "soloist binary", bin+" not found: download Soloist from developer.spotify.com (README)")
	case logged == "":
		report(warnLevel, "soloist binary", "its sha256 isn't in soloist-hashes.log: log it (README)")
	case sum != logged:
		report(failLevel, "soloist binary", "sha256 differs from soloist-hashes.log: the file changed since you logged it")
	default:
		report(okLevel, "soloist binary", "matches soloist-hashes.log")
	}

	if dataDir == "" {
		return
	}
	key := filepath.Join(dataDir, "credentials", "api_key") // never read, only its mode
	switch fi, err := os.Stat(key); {
	case err != nil:
		report(warnLevel, "api key", "not stored: systemctl --user stop soloist && soloist setup-api-key")
	case fi.Mode().Perm()&0o077 != 0:
		report(warnLevel, "api key", "other users may read "+key+": chmod 600 it")
	default:
		report(okLevel, "api key", "stored, private")
	}
}

func fileSHA256(path string) string {
	f, err := os.Open(path) // #nosec G304 -- the user's own Soloist binary
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// loggedHash is the newest sha256 logged for file name ("<date> <version>+<build> <sha256> <file>";
// a note in brackets after the file, as in "soloist(binary)", is allowed).
func loggedHash(hashesLog, name string) string {
	f, err := os.Open(hashesLog) // #nosec G304 -- fixed path in the hub's data dir
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	var sum string
	sc := bufio.NewScanner(io.LimitReader(f, 1<<20))
	for sc.Scan() {
		if fl := strings.Fields(sc.Text()); len(fl) >= 4 && strings.SplitN(filepath.Base(fl[3]), "(", 2)[0] == name {
			sum = strings.ToLower(fl[2])
		}
	}
	return sum
}

func checkFiles(report reporter, dbPath, tlsDir string, now time.Time) {
	bad := 0
	for _, p := range []string{filepath.Dir(dbPath), dbPath, filepath.Join(tlsDir, "ca-key.pem"), filepath.Join(tlsDir, "server-key.pem")} {
		// Regular files and dirs only: the hub container hides ca-key.pem behind /dev/null.
		if fi, err := os.Stat(p); err == nil && (fi.Mode().IsRegular() || fi.IsDir()) && fi.Mode().Perm()&0o077 != 0 {
			bad++
			report(failLevel, "permissions", "other users may read "+p+": chmod "+map[bool]string{true: "700", false: "600"}[fi.IsDir()]+" it")
		}
	}
	if bad == 0 {
		report(okLevel, "permissions", "data, database and keys are private")
	}

	cert, _, err := auth.LoadServer(tlsDir)
	if err != nil {
		report(warnLevel, "certificate", "none yet: soloist-hub cert init (install.sh does this)")
		return
	}
	end := cert.Leaf.NotAfter
	switch days := int(end.Sub(now).Hours() / 24); {
	case !now.Before(end):
		report(failLevel, "certificate", "expired: soloist-hub cert init -host <same hosts>, then restart the hub")
	case days <= 30:
		report(warnLevel, "certificate", fmt.Sprintf("expires in %d days: soloist-hub cert init -host <same hosts>, then restart the hub", days))
	default:
		report(okLevel, "certificate", "valid until "+end.Local().Format(time.DateOnly))
	}
}

func checkPorts(report reporter, wsPort, hubPort int) {
	ls, err := listeners()
	if err != nil {
		report(warnLevel, "ports", "can't read the listening sockets: "+err.Error())
		return
	}
	var ws, hub []string
	exposed := false
	for _, l := range ls {
		switch int(l.Port()) {
		case wsPort:
			ws = append(ws, l.String())
			exposed = exposed || !l.Addr().IsLoopback()
		case hubPort:
			hub = append(hub, l.String())
		}
	}
	switch {
	case exposed:
		report(failLevel, "soloist ws", "port "+strconv.Itoa(wsPort)+" listens on "+strings.Join(ws, ", ")+
			": anyone on the network can control Soloist; run it with -w 127.0.0.1:"+strconv.Itoa(wsPort))
	case len(ws) == 0:
		report(warnLevel, "soloist ws", "nothing listens on port "+strconv.Itoa(wsPort)+": is Soloist running?")
	default:
		report(okLevel, "soloist ws", "loopback only ("+strings.Join(ws, ", ")+")")
	}
	if len(hub) == 0 {
		report(warnLevel, "hub https", "nothing listens on port "+strconv.Itoa(hubPort)+": is the hub running?")
	} else {
		report(okLevel, "hub https", strings.Join(hub, ", "))
	}
}

// listeners reads the listening TCP sockets from /proc/net/tcp and tcp6.
func listeners() ([]netip.AddrPort, error) {
	var out []netip.AddrPort
	for _, name := range []string{"tcp", "tcp6"} {
		data, err := os.ReadFile(filepath.Join(procDir, "net", name)) // #nosec G304 -- /proc/net, fixed names
		if errors.Is(err, fs.ErrNotExist) && name == "tcp6" {
			continue // IPv6 switched off
		}
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(string(data), "\n") {
			if f := strings.Fields(line); len(f) > 3 && f[3] == "0A" { // 0A: LISTEN
				if ap, ok := procAddr(f[1]); ok {
					out = append(out, ap)
				}
			}
		}
	}
	return out, nil
}

// procAddr decodes /proc/net/tcp's "0100007F:2382" (each 32-bit word in host order,
// little-endian here) into 127.0.0.1:9090.
func procAddr(s string) (netip.AddrPort, bool) {
	h, p, _ := strings.Cut(s, ":")
	raw, err := hex.DecodeString(h)
	port, perr := strconv.ParseUint(p, 16, 16)
	if err != nil || perr != nil || (len(raw) != 4 && len(raw) != 16) {
		return netip.AddrPort{}, false
	}
	for i := 0; i < len(raw); i += 4 {
		slices.Reverse(raw[i : i+4])
	}
	a, _ := netip.AddrFromSlice(raw)
	return netip.AddrPortFrom(a.Unmap(), uint16(port)), true
}
