package auth

import (
	"bytes"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"os/exec"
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
	if newCA, err := InitCerts(dir, []string{"192.168.1.10", "Hub.lan"}, now); err != nil || !newCA {
		t.Fatal(newCA, err)
	}
	// Malformed, and outside what the name-constrained CA may vouch for.
	for _, bad := range []string{"*.lan", "hub.lan:8443", "-x.lan", "a..b", "8.8.8.8", "bank.example", "lan.evil.com", "192.169.0.1", "2001:db8::1"} {
		if _, err := InitCerts(dir, []string{bad}, now); err == nil {
			t.Errorf("host %q accepted", bad)
		}
	}
	caBefore, _ := os.ReadFile(filepath.Join(dir, CAFile))
	if newCA, err := InitCerts(dir, []string{"192.168.1.10", "hub.lan", "10.0.0.5", "100.101.102.103", "fd7a:115c:a1e0::1", "hub.home.arpa"}, now); err != nil || newCA {
		t.Fatal(newCA, err)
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
	if want := []string{"10.0.0.5", "100.101.102.103", "127.0.0.1", "192.168.1.10", "::1", "fd7a:115c:a1e0::1", "hub.home.arpa", "hub.lan", "localhost"}; !slices.Equal(hosts, want) {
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

	// The CA itself refuses to vouch for public names, whatever signs with its key.
	ca, caKey, err := loadPair(must(os.OpenRoot(dir)), CAFile, caKeyFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(ca.PermittedIPRanges) != 7 || len(ca.PermittedDNSDomains) != 5 {
		t.Fatalf("constraints: %v %v", ca.PermittedIPRanges, ca.PermittedDNSDomains)
	}
	for _, h := range []string{"bank.example", "8.8.8.8"} {
		tmpl := &x509.Certificate{SerialNumber: serial(), NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = []net.IP{ip}
		} else {
			tmpl.DNSNames = []string{h}
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &caKey.PublicKey, caKey)
		if err != nil {
			t.Fatal(err)
		}
		forged, _ := x509.ParseCertificate(der)
		if _, err := forged.Verify(x509.VerifyOptions{Roots: pool, DNSName: h}); err == nil {
			t.Errorf("CA vouches for %s", h)
		}
	}

	// A CA from before name constraints is replaced on the next init.
	old := filepath.Join(t.TempDir(), "tls")
	root := must(os.OpenRoot(must(old, os.MkdirAll(old, 0o700))))
	tmpl := &x509.Certificate{SerialNumber: serial(), NotBefore: now, NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &caKey.PublicKey, caKey)
	if err := writePair(root, CAFile, caKeyFile, der, caKey); err != nil {
		t.Fatal(err)
	}
	if newCA, err := InitCerts(old, nil, now); err != nil || !newCA {
		t.Fatalf("unconstrained CA kept: %v %v", newCA, err)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestClientCerts(t *testing.T) {
	now := time.Now()
	dir, other := t.TempDir(), t.TempDir()
	for _, d := range []string{dir, other} {
		if _, err := InitCerts(d, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	pool, err := LoadCA(dir)
	if err != nil {
		t.Fatal(err)
	}
	cert, _, err := IssueClient(dir, "pixel", now)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := VerifyClient(pool, cert, now); err != nil || s != cert.SerialNumber.Text(16) {
		t.Fatalf("valid cert: serial %q, %v", s, err)
	}
	if _, err := VerifyClient(pool, cert, now.Add(ClientValidity+time.Hour)); err == nil {
		t.Error("expired cert verified")
	}
	foreign, _, _ := IssueClient(other, "pixel", now)
	if _, err := VerifyClient(pool, foreign, now); err == nil {
		t.Error("cert from another CA verified")
	}
	// The server certificate is for servers: it must not work as a client certificate.
	srv, _, _ := LoadServer(dir)
	if _, err := VerifyClient(pool, srv.Leaf, now); err == nil {
		t.Error("server cert accepted as a client cert")
	}
	for _, bad := range []string{"", "a/b", "../x", "my phone", strings.Repeat("a", 65)} {
		if _, _, err := IssueClient(dir, bad, now); err == nil {
			t.Errorf("name %q accepted", bad)
		}
	}
}

// OpenSSL must read the file (phones use the same format), and only with the password.
func TestPKCS12OpenSSL(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl not installed")
	}
	dir := t.TempDir()
	if _, err := InitCerts(dir, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	cert, key, err := IssueClient(dir, "pixel", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	p12, err := PKCS12(cert, key, "pixel", "correct-horse")
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, "pixel.p12")
	if err := os.WriteFile(f, p12, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("openssl", "pkcs12", "-in", f, "-passin", "pass:correct-horse", "-noenc").CombinedOutput()
	if err != nil {
		t.Fatalf("openssl: %v\n%s", err, out)
	}
	// The key that comes out must be the one that went in.
	block := strings.Index(string(out), "-----BEGIN PRIVATE KEY-----")
	p8, _ := x509.MarshalPKCS8PrivateKey(key)
	if block < 0 || !strings.Contains(string(out), "subject=CN=pixel") || !bytes.Contains(out, []byte(pemBody(p8))) {
		t.Fatalf("openssl output lacks the cert or the same key:\n%s", out)
	}
	if out, err := exec.Command("openssl", "pkcs12", "-in", f, "-passin", "pass:wrong", "-noenc").CombinedOutput(); err == nil {
		t.Fatalf("wrong password accepted:\n%s", out)
	}
}

// pemBody is the first base64 line of b as PEM writes it.
func pemBody(b []byte) string {
	return strings.Split(string(pem.EncodeToMemory(&pem.Block{Type: "X", Bytes: b})), "\n")[1]
}
