package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"soloist-hub/internal/auth"
	"soloist-hub/internal/store"
)

func defaultTLSDir() string { return filepath.Join(filepath.Dir(defaultDBPath()), "tls") }

// cert init: create the private CA (once) and the server certificate.
func cert(_ context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "init" {
		return errors.New("usage: soloist-hub cert init [-host 192.168.1.10,hub.lan]")
	}
	fs := flag.NewFlagSet("cert init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	hosts := fs.String("host", "", "comma-separated LAN/VPN IPs and names the hub is reached by (loopback is always included)")
	dir := fs.String("dir", defaultTLSDir(), "TLS directory")
	if err := fs.Parse(args[1:]); err != nil {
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
		trust = "NEW CA: (re)install it on your devices and remove any older soloist-hub CA"
	}
	_, err = fmt.Fprintf(stdout, "server certificate for %s\n%s: %s\n",
		strings.Join(names, ", "), trust, filepath.Join(*dir, auth.CAFile))
	return err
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
