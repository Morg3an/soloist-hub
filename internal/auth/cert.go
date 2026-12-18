package auth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Files in the TLS directory. Keys are 0600, the directory 0700.
const (
	CAFile        = "ca.pem" // install this on phones/browsers to trust the hub
	caKeyFile     = "ca-key.pem"
	serverFile    = "server.pem"
	serverKeyFile = "server-key.pem"
)

// Server certs stay under Apple's 398-day limit for TLS server certificates.
const serverValidity = 397 * 24 * time.Hour

// The CA is name-constrained to private addresses and local names, so a phone that trusts
// it can't be fooled about any public site even if ca-key.pem is stolen.
var (
	permittedDomains = []string{"localhost", "local", "lan", "home.arpa", "internal"}
	permittedNets    = cidrs("127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16",
		"100.64.0.0/10", "::1/128", "fc00::/7") // 100.64/10 and fc00::/7 cover Tailscale-style VPNs
)

// cidrs parses constant ranges; TestCerts checks every one of them made it.
func cidrs(list ...string) []*net.IPNet {
	var out []*net.IPNet
	for _, c := range list {
		if _, n, err := net.ParseCIDR(c); err == nil {
			out = append(out, n)
		}
	}
	return out
}

// permitted reports whether the CA may vouch for host (an IP or a DNS name).
func permitted(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return slices.ContainsFunc(permittedNets, func(n *net.IPNet) bool { return n.Contains(ip) })
	}
	return slices.ContainsFunc(permittedDomains, func(d string) bool { return host == d || strings.HasSuffix(host, "."+d) })
}

// InitCerts creates the private CA (once) and (re)issues the server certificate for hosts
// plus 127.0.0.1, ::1 and localhost. The certificate's names are also the Host allowlist.
// newCA reports that a CA was created, so devices must (re-)install ca.pem; a CA from
// before name constraints is replaced.
func InitCerts(dir string, hosts []string, now time.Time) (newCA bool, err error) {
	names := []string{"127.0.0.1", "::1", "localhost"}
	for _, h := range hosts {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == "" {
			continue
		}
		if net.ParseIP(h) == nil && !validDNSName(h) {
			return false, fmt.Errorf("host %q: want an IP address or DNS name (no port, no wildcard)", h)
		}
		if !permitted(h) {
			return false, fmt.Errorf("host %q: want a private IP (10/8, 172.16/12, 192.168/16, 100.64/10, fc00::/7) or a .local/.lan/.home.arpa/.internal name", h)
		}
		names = append(names, h)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false, err
	}
	defer root.Close()

	ca, caKey, err := loadPair(root, CAFile, caKeyFile)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && len(ca.PermittedIPRanges) == 0) {
		newCA = true
		ca, caKey, err = createCA(root, now)
	}
	if err != nil {
		return false, fmt.Errorf("CA: %w", err)
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return false, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial(),
		Subject:      pkix.Name{CommonName: "soloist-hub"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(serverValidity),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, n)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		return false, err
	}
	return newCA, writePair(root, serverFile, serverKeyFile, der, key)
}

// ClientValidity: like the server certificate; re-issue yearly, revoke at any time.
const ClientValidity = serverValidity

var clientName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// IssueClient signs a client certificate for name (a device label; also its file name) with
// the CA in dir. Only the CLI can: the running hub can't read ca-key.pem.
func IssueClient(dir, name string, now time.Time) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	if !clientName.MatchString(name) {
		return nil, nil, errors.New("name: 1-64 letters, digits, '.', '_' or '-'")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("TLS directory (run `soloist-hub cert init` first): %w", err)
	}
	defer root.Close()
	ca, caKey, err := loadPair(root, CAFile, caKeyFile)
	if err != nil {
		return nil, nil, fmt.Errorf("CA: %w", err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: serial(),
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(ClientValidity),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}, ca, &key.PublicKey, caKey)
	if err != nil {
		return nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	return cert, key, err
}

// LoadCA returns the CA as a pool, to check client certificates against.
func LoadCA(dir string) (*x509.CertPool, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	b, err := root.ReadFile(CAFile)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(b) {
		return nil, errors.New("ca.pem: no certificate")
	}
	return pool, nil
}

// VerifyClient checks a presented client certificate against the CA at now; it returns the
// serial (hex) to look up for revocation.
func VerifyClient(pool *x509.CertPool, cert *x509.Certificate, now time.Time) (string, error) {
	_, err := cert.Verify(x509.VerifyOptions{Roots: pool, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
	if err != nil {
		return "", err
	}
	return cert.SerialNumber.Text(16), nil
}

// LoadServer returns the server certificate and the host names/IPs it is valid for.
func LoadServer(dir string) (tls.Certificate, []string, error) {
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, serverFile), filepath.Join(dir, serverKeyFile))
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("load TLS certificate (run `soloist-hub cert init` first): %w", err)
	}
	leaf := cert.Leaf
	hosts := append([]string(nil), leaf.DNSNames...)
	for _, ip := range leaf.IPAddresses {
		hosts = append(hosts, ip.String())
	}
	return cert, hosts, nil
}

func createCA(root *os.Root, now time.Time) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial(),
		Subject:               pkix.Name{CommonName: "soloist-hub local CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		// RFC 5280 wants name constraints critical; Go sets that for all of them with this flag.
		PermittedDNSDomainsCritical: true,
		PermittedDNSDomains:         permittedDomains,
		PermittedIPRanges:           permittedNets,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	if err := writePair(root, CAFile, caKeyFile, der, key); err != nil {
		return nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	return cert, key, err
}

func loadPair(root *os.Root, certFile, keyFile string) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	cb, err := root.ReadFile(certFile)
	if err != nil {
		return nil, nil, err
	}
	kb, err := root.ReadFile(keyFile)
	if err != nil {
		return nil, nil, err
	}
	cp, _ := pem.Decode(cb)
	kp, _ := pem.Decode(kb)
	if cp == nil || kp == nil {
		return nil, nil, errors.New("bad PEM")
	}
	cert, err := x509.ParseCertificate(cp.Bytes)
	if err != nil {
		return nil, nil, err
	}
	key, err := x509.ParseECPrivateKey(kp.Bytes)
	return cert, key, err
}

func writePair(root *os.Root, certFile, keyFile string, der []byte, key *ecdsa.PrivateKey) error {
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	if err := root.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		return err
	}
	if err := root.Chmod(keyFile, 0o600); err != nil { // WriteFile keeps the mode of an existing file
		return err
	}
	return root.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
}

func serial() *big.Int {
	n, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	return n
}

func validDNSName(h string) bool {
	if len(h) > 253 || strings.HasPrefix(h, ".") || strings.HasSuffix(h, ".") {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}
	return true
}
