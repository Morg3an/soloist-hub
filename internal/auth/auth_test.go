package auth

import (
	"bytes"
	"crypto/x509"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSecrets(t *testing.T) {
	a, ha := NewSecret(TokenPrefix)
	b, _ := NewSecret(TokenPrefix)
	if a == b || !strings.HasPrefix(a, "shub_") || len(a) != len("shub_")+43 || !bytes.Equal(ha, Hash(a)) {
		t.Fatalf("bad secret %q", a)
	}
}

func TestScopes(t *testing.T) {
	got, err := ParseScopes("control, read,read")
	if err != nil || !slices.Equal(got, []string{"control", "read"}) {
		t.Fatalf("ParseScopes = %v, %v", got, err)
	}
	for _, bad := range []string{"", "read,", "root", "READ"} {
		if _, err := ParseScopes(bad); err == nil {
			t.Errorf("ParseScopes(%q) accepted", bad)
		}
	}
	if !Has([]string{"read"}, Read) || Has([]string{"read"}, Control) || !Has([]string{"admin"}, Volume) {
		t.Fatal("Has wrong")
	}
}

func TestPairingCode(t *testing.T) {
	code, hash := NewPairingCode()
	if len(code) != 9 || code[4] != '-' || strings.ContainsAny(code, "ILOU") {
		t.Fatalf("code %q", code)
	}
	for _, typed := range []string{code, strings.ToLower(code), strings.ReplaceAll(code, "-", " ")} {
		if !bytes.Equal(Hash(NormalizeCode(typed)), hash) {
			t.Errorf("%q does not match its code", typed)
		}
	}
}

func TestValidName(t *testing.T) {
	for n, want := range map[string]bool{
		"phone": true, "Küchen-Tablet 2": true, "": false, strings.Repeat("a", 65): false,
		"tab\tname": false, "evil\u202egnp.exe": false, "zero\u200bwidth": false, "del\x7f": false,
	} {
		if ValidName(n) != want {
			t.Errorf("ValidName(%q) = %v, want %v", n, !want, want)
		}
	}
}

func TestCerts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tls")
	now := time.Now()
	if err := InitCerts(dir, []string{"192.168.1.10", "Hub.lan"}, now); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"*.lan", "hub.lan:8443", "-x.lan", "a..b"} {
		if err := InitCerts(dir, []string{bad}, now); err == nil {
			t.Errorf("host %q accepted", bad)
		}
	}
	caBefore, _ := os.ReadFile(filepath.Join(dir, CAFile))
	if err := InitCerts(dir, []string{"192.168.1.10", "hub.lan", "10.0.0.5"}, now); err != nil {
		t.Fatal(err)
	}
	caAfter, _ := os.ReadFile(filepath.Join(dir, CAFile))
	if !bytes.Equal(caBefore, caAfter) {
		t.Fatal("re-running init replaced the CA (phones would have to re-trust it)")
	}
	for name, want := range map[string]os.FileMode{"": 0o700, caKeyFile: 0o600, serverKeyFile: 0o600} {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil || fi.Mode().Perm() != want {
			t.Errorf("%q: mode %v, %v; want %v", name, fi.Mode().Perm(), err, want)
		}
	}

	cert, hosts, err := LoadServer(dir)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(hosts)
	if want := []string{"10.0.0.5", "127.0.0.1", "192.168.1.10", "::1", "hub.lan", "localhost"}; !slices.Equal(hosts, want) {
		t.Fatalf("hosts %v, want %v", hosts, want)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caAfter)
	for _, h := range []string{"192.168.1.10", "hub.lan", "127.0.0.1"} {
		if _, err := cert.Leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: h, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
			t.Errorf("cert not valid for %s: %v", h, err)
		}
	}
	if cert.Leaf.NotAfter.Sub(now) > 398*24*time.Hour {
		t.Error("server cert lives longer than 398 days")
	}
}
