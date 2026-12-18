package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"soloist-hub/internal/auth"
)

func TestProcAddr(t *testing.T) {
	for in, want := range map[string]string{
		"0100007F:2382":                         "127.0.0.1:9090",
		"00000000:20FB":                         "0.0.0.0:8443",
		"0A01A8C0:20FB":                         "192.168.1.10:8443",
		"00000000000000000000000001000000:2382": "[::1]:9090",
		"0000000000000000FFFF00000100007F:2382": "127.0.0.1:9090", // IPv4-mapped
	} {
		if ap, ok := procAddr(in); !ok || ap.String() != want {
			t.Errorf("procAddr(%q) = %v %v, want %s", in, ap, ok, want)
		}
	}
	for _, bad := range []string{"", "zz:2382", "0100007F", "0100:2382", "0100007F:fffff"} {
		if _, ok := procAddr(bad); ok {
			t.Errorf("procAddr(%q) accepted", bad)
		}
	}
}

// doctorEnv is a fake install: home, hub data, /proc and the commands doctor asks.
func doctorEnv(t *testing.T, glibc, wsAddr string) (home, proc string) {
	home, proc = t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("SOLOIST_HUB_CONTAINER", "")
	oldRun, oldProc := runCmd, procDir
	t.Cleanup(func() { runCmd, procDir = oldRun, oldProc })
	procDir = proc
	runCmd = func(name string, args ...string) (string, error) {
		switch name {
		case "getconf":
			return glibc + "\n", nil
		case "systemctl":
			return "LoadState=loaded\nActiveState=active\nUnitFileState=enabled\nExecMainStatus=0\n", nil
		case "systemd-analyze":
			return "→ Overall exposure level for " + args[2] + ": 1.1 OK 🙂\n", nil
		}
		return "", fmt.Errorf("unexpected command %s", name)
	}
	write := func(path, body string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	hub := filepath.Join(home, ".local", "share", "soloist-hub")
	write(filepath.Join(hub, "hub.db"), "", 0o600)
	if _, err := auth.InitCerts(filepath.Join(hub, "tls"), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(home, ".local", "bin", "soloist"), "soloist binary", 0o755)
	built := time.Now().Add(-10 * 24 * time.Hour).Unix() // 80 days left
	write(filepath.Join(hub, "soloist-hashes.log"), fmt.Sprintf("2026-12-01 2.0.0.26+%d %s soloist(binary)\n", built,
		fileSHA256(filepath.Join(home, ".local", "bin", "soloist"))), 0o600)
	write(filepath.Join(home, ".local", "share", "soloist", "credentials", "api_key"), "spak_test", 0o600)
	write(filepath.Join(proc, "net", "tcp"), "  sl  local_address rem_address   st\n"+
		"   0: "+wsAddr+" 00000000:0000 0A\n"+
		"   1: 0100007F:20FB 00000000:0000 0A\n"+
		"   2: 0100007F:1F90 0100007F:2382 01\n", 0o644) // established, not listening
	return home, proc
}

func TestDoctorHealthy(t *testing.T) {
	doctorEnv(t, "glibc 2.39", "0100007F:2382")
	var out, errb bytes.Buffer
	if err := doctor(context.Background(), nil, &out, &errb); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if !strings.HasPrefix(line, okLevel+" ") {
			t.Errorf("not ok: %s", line)
		}
	}
}

func TestDoctorFindsProblems(t *testing.T) {
	home, proc := doctorEnv(t, "glibc 2.35", "00000000:2382") // Soloist WS on every interface
	if err := os.WriteFile(filepath.Join(home, ".local", "bin", "soloist"), []byte("swapped"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(home, ".local", "share", "soloist-hub", "hub.db"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(proc, "sys", "kernel"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proc, "sys", "kernel", "apparmor_restrict_unprivileged_userns"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	err := doctor(context.Background(), nil, &out, &errb)
	if err == nil || !strings.Contains(err.Error(), "5 check(s) failed") {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	for _, want := range []string{"FAIL  glibc", "FAIL  sandbox", "FAIL  soloist binary", "FAIL  permissions", "FAIL  soloist ws"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in\n%s", want, out.String())
		}
	}
}

func TestAlertDue(t *testing.T) {
	for _, c := range []struct {
		days           int
		headsUp, today bool
		want           bool
	}{
		{15, false, false, false},
		{14, false, false, true}, // the heads-up
		{12, false, false, true}, // computer was off on day 14: heads-up late, not never
		{13, true, false, false}, // heads-up given for this build
		{3, true, false, true},   // daily from 3 days
		{0, true, false, true},   // expired: daily
		{2, true, true, false},   // never twice a day
	} {
		if got := alertDue(c.days, c.headsUp, c.today); got != c.want {
			t.Errorf("alertDue(%d, %v, %v) = %v", c.days, c.headsUp, c.today, got)
		}
	}
}

func TestExpiryAlertOncePerDay(t *testing.T) {
	db := filepath.Join(t.TempDir(), "hub.db")
	built := time.Now().Add(-80 * 24 * time.Hour).Unix() // 10 days left: heads-up due
	if err := os.WriteFile(filepath.Join(filepath.Dir(db), "soloist-hashes.log"), fmt.Appendf(nil, "2026-12-01 2.0.0.26+%d aa soloist\n", built), 0o600); err != nil {
		t.Fatal(err)
	}
	var sent []string
	old := notify
	t.Cleanup(func() { notify = old })
	notify = func(title, _, urgency string) error { sent = append(sent, title+" ("+urgency+")"); return nil }
	for range 2 {
		var out, errb bytes.Buffer
		if err := expiryAlert(context.Background(), []string{"-db", db}, &out, &errb); err != nil {
			t.Fatal(err)
		}
	}
	if len(sent) != 1 || sent[0] != "Soloist build expires in 10 days (normal)" {
		t.Fatalf("sent %q", sent)
	}
}

func TestDoctorExpiredCertificateFails(t *testing.T) {
	home, _ := doctorEnv(t, "glibc 2.39", "0100007F:2382")
	tls := filepath.Join(home, ".local", "share", "soloist-hub", "tls")
	// Issued 397 days and one hour ago: expired an hour ago, less than a day.
	if _, err := auth.InitCerts(tls, nil, time.Now().Add(-397*24*time.Hour-time.Hour)); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if err := doctor(context.Background(), nil, &out, &errb); err == nil || !strings.Contains(out.String(), "FAIL  certificate") {
		t.Fatalf("err %v\n%s", err, out.String())
	}
}

func TestDoctorContainerSkipsHostChecks(t *testing.T) {
	doctorEnv(t, "glibc 2.35", "0100007F:2382") // old glibc would FAIL on a host
	t.Setenv("SOLOIST_HUB_CONTAINER", "1")
	runCmd = func(name string, _ ...string) (string, error) {
		t.Errorf("container mode ran %s", name)
		return "", errors.New("no host commands in a container")
	}
	var out, errb bytes.Buffer
	if err := doctor(context.Background(), nil, &out, &errb); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, skipped := range []string{"glibc", "soloist.service", "sandbox", "api key"} {
		if strings.Contains(out.String(), skipped) {
			t.Errorf("%q checked in a container:\n%s", skipped, out.String())
		}
	}
	if !strings.Contains(out.String(), "/opt/soloist/soloist not found") {
		t.Errorf("binary not looked up at the mount point:\n%s", out.String())
	}
}
