package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"soloist-hub/internal/auth"
	"soloist-hub/internal/store"
)

func defaultTLSDir() string { return filepath.Join(filepath.Dir(defaultDBPath()), "tls") }

const certUsage = "usage: soloist-hub cert init [-host 192.168.1.10,hub.lan] | issue -name NAME [-out FILE] | list | revoke -id N"

// cert: the private CA and server certificate (init), and client certificates (issue, list,
// revoke) that let an admin key work from another device (docs/security.md "mTLS").
func cert(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(certUsage)
	}
	switch args[0] {
	case "init":
		return certInit(args[1:], stdout, stderr)
	case "issue":
		return certIssue(ctx, args[1:], stdout, stderr)
	case "list", "revoke":
		return certManage(ctx, args, stdout, stderr)
	}
	return errors.New(certUsage)
}

// certInit creates the private CA (once) and the server certificate.
func certInit(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("cert init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	hosts := fs.String("host", "", "comma-separated LAN/VPN IPs and names the hub is reached by (loopback is always included)")
	dir := fs.String("dir", defaultTLSDir(), "TLS directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var list []string
	if *hosts != "" {
		list = strings.Split(*hosts, ",")
	}
	newCA, err := auth.InitCerts(*dir, list, time.Now())
	if err != nil {
		return err
	}
	_, names, err := auth.LoadServer(*dir)
	if err != nil {
		return err
	}
	trust := "trust this CA on your devices"
	if newCA {
		trust = "NEW CA: (re)install it on your devices, remove any older soloist-hub CA, and issue client certificates again"
	}
	_, err = fmt.Fprintf(stdout, "server certificate for %s\n%s: %s\n",
		strings.Join(names, ", "), trust, filepath.Join(*dir, auth.CAFile))
	return err
}

// certIssue signs a client certificate and writes it with its key as a PKCS #12 file for
// the device to import. The password is printed once; the file should be deleted after.
func certIssue(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("cert issue", flag.ContinueOnError)
	fs.SetOutput(stderr)
	name := fs.String("name", "", "device label, e.g. pixel (letters, digits, '.', '_', '-')")
	out := fs.String("out", "", "file to write (default NAME.p12 in this directory)")
	dir := fs.String("dir", defaultTLSDir(), "TLS directory")
	db := dbFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	now := time.Now()
	c, key, err := auth.IssueClient(*dir, *name, now)
	if err != nil {
		return err
	}
	password := rand.Text() // 128 bits
	p12, err := auth.PKCS12(c, key, *name, password)
	if err != nil {
		return err
	}
	if *out == "" {
		*out = *name + ".p12"
	}
	f, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // never overwrite another key
	if err != nil {
		return err
	}
	if _, err := f.Write(p12); err != nil {
		_ = f.Close()
		_ = os.Remove(*out)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(*out)
		return err
	}
	s, err := store.Open(ctx, *db)
	if err == nil {
		defer func() { _ = s.Close() }()
		var id int64
		if id, err = s.CreateClientCert(ctx, c.SerialNumber.Text(16), *name, c.NotAfter, now); err == nil {
			err = auditCLI(ctx, s, "cert issue", strconv.FormatInt(id, 10), map[string]any{"name": *name})
		}
	}
	if err != nil {
		_ = os.Remove(*out) // unrecorded, the hub wouldn't accept it anyway
		return err
	}
	_, err = fmt.Fprintf(stdout, "client certificate for %s, valid until %s: %s\npassword, shown once: %s\n"+
		"Import it on the device (README, \"Admin from another device\"), then delete the file.\n",
		*name, c.NotAfter.Local().Format("2006-01-02"), *out, password)
	return err
}

// certManage lists or revokes client certificates. A revoked one stops counting on the
// hub's next request; no restart needed.
func certManage(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("cert "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	db := dbFlag(fs)
	id := fs.Int64("id", 0, "certificate id (see cert list); revoke only")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	s, err := store.OpenExisting(ctx, *db)
	if err != nil {
		return err
	}
	defer func() { _ = s.Close() }()
	if args[0] == "revoke" {
		if err := s.RevokeClientCert(ctx, *id, time.Now()); errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("no active client certificate with id %d", *id)
		} else if err != nil {
			return err
		}
		if err := auditCLI(ctx, s, "cert revoke", strconv.FormatInt(*id, 10), nil); err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "client certificate %d revoked\n", *id)
		return err
	}
	certs, err := s.ClientCerts(ctx)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tNAME\tSERIAL\tISSUED\tEXPIRES\tSTATUS")
	for _, c := range certs {
		status := "active"
		if !c.RevokedAt.IsZero() {
			status = "revoked"
		} else if c.ExpiresAt.Before(time.Now()) {
			status = "expired"
		}
		_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\n", c.ID, clean(c.Name), c.Serial[:min(len(c.Serial), 12)],
			c.CreatedAt.Local().Format("2006-01-02"), c.ExpiresAt.Local().Format("2006-01-02"), status)
	}
	return tw.Flush()
}

// audit records a CLI action; the CLI runs as the owner, so its actor is "cli".
func auditCLI(ctx context.Context, db *store.Store, action, target string, args map[string]any) error {
	return db.Audit(ctx, store.AuditEntry{At: time.Now(), Actor: "cli", ActorKind: "cli", Action: action, Target: target, Args: args, Result: "ok"})
}

func token(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	const usage = "usage: soloist-hub token create -name NAME [-scopes read,control] [-expires-days N] | list | revoke -id N"
	if len(args) == 0 {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("token "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	db := dbFlag(fs)
	switch args[0] {
	case "create":
		name := fs.String("name", "", "label, e.g. phone")
		scopes := fs.String("scopes", auth.Read, "comma-separated: read, control, volume, search, admin")
		days := fs.Int("expires-days", 0, "expiry in days (0 = never)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		sc, err := auth.ParseScopes(*scopes)
		if err != nil {
			return err
		}
		if !auth.ValidName(*name) {
			return errors.New("-name is required: 1-64 printable characters")
		}
		if *days < 0 {
			return errors.New("-expires-days must be 0 or more")
		}
		s, err := store.Open(ctx, *db)
		if err != nil {
			return err
		}
		defer func() { _ = s.Close() }()
		var expires time.Time
		if *days > 0 {
			expires = time.Now().AddDate(0, 0, *days)
		}
		secret, hash := auth.NewSecret(auth.TokenPrefix)
		id, err := s.CreateToken(ctx, *name, hash, sc, expires, time.Now())
		if err != nil {
			return err
		}
		if err := auditCLI(ctx, s, "token create", strconv.FormatInt(id, 10), map[string]any{"name": *name, "scopes": strings.Join(sc, ",")}); err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "token %d (%s), shown once:\n%s\n", id, strings.Join(sc, ","), secret)
		return err
	case "list":
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		s, err := store.OpenExisting(ctx, *db)
		if err != nil {
			return err
		}
		defer func() { _ = s.Close() }()
		toks, err := s.Tokens(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "ID\tNAME\tSCOPES\tCREATED\tLAST USED\tEXPIRES\tSTATUS")
		day := func(t time.Time) string {
			if t.IsZero() {
				return "-"
			}
			return t.Local().Format("2006-01-02")
		}
		for _, t := range toks {
			status := "active"
			if !t.RevokedAt.IsZero() {
				status = "revoked"
			} else if !t.ExpiresAt.IsZero() && t.ExpiresAt.Before(time.Now()) {
				status = "expired"
			}
			_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, clean(t.Name), strings.Join(t.Scopes, ","), day(t.CreatedAt), day(t.LastUsedAt), day(t.ExpiresAt), status)
		}
		return tw.Flush()
	case "revoke":
		id := fs.Int64("id", 0, "token id (see token list)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		s, err := store.OpenExisting(ctx, *db)
		if err != nil {
			return err
		}
		defer func() { _ = s.Close() }()
		if err := s.RevokeToken(ctx, *id, time.Now()); errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("no active token with id %d", *id)
		} else if err != nil {
			return err
		}
		if err := auditCLI(ctx, s, "token revoke", strconv.FormatInt(*id, 10), nil); err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "token %d revoked; its sessions are closed\n", *id)
		return err
	}
	return errors.New(usage)
}

// pair prints a single-use code that a browser exchanges for a session within 5 minutes.
func pair(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("pair", flag.ContinueOnError)
	fs.SetOutput(stderr)
	db := dbFlag(fs)
	scopes := fs.String("scopes", auth.Read, "scopes for the paired session")
	if err := fs.Parse(args); err != nil {
		return err
	}
	sc, err := auth.ParseScopes(*scopes)
	if err != nil {
		return err
	}
	s, err := store.Open(ctx, *db)
	if err != nil {
		return err
	}
	defer func() { _ = s.Close() }()
	code, hash := auth.NewPairingCode()
	now := time.Now()
	if err := s.CreatePairingCode(ctx, hash, sc, now.Add(auth.PairingTTL), now); err != nil {
		return err
	}
	if err := auditCLI(ctx, s, "pair", "", map[string]any{"scopes": strings.Join(sc, ",")}); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "pairing code (single use, valid %d minutes, scopes %s): %s\n", int(auth.PairingTTL.Minutes()), strings.Join(sc, ","), code)
	return err
}
