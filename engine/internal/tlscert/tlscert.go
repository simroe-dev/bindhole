// Package tlscert keeps the TLS certificate of the web UI.
package tlscert

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Files are the certificate, with its chain, and the key, both in PEM.
type Files struct {
	Cert string
	Key  string
}

// In returns the files in dir, named as ACME clients name them.
func In(dir string) Files {
	return Files{
		Cert: filepath.Join(dir, "fullchain.pem"),
		Key:  filepath.Join(dir, "privkey.pem"),
	}
}

// Create writes a self-signed certificate for names, which must not be empty,
// unless there is a certificate already, and reports whether it did.
func (f Files) Create(names []string) (bool, error) {
	certExists, err := exists(f.Cert)
	if err != nil {
		return false, err
	}
	keyExists, err := exists(f.Key)
	if err != nil {
		return false, err
	}
	switch {
	case certExists && keyExists:
		return false, nil
	case certExists:
		return false, halfPair(f.Key, f.Cert)
	case keyExists:
		return false, halfPair(f.Cert, f.Key)
	}
	certPEM, keyPEM, err := selfSigned(names)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(f.Cert), 0o755); err != nil {
		return false, fmt.Errorf("create the certificate directory: %w", err)
	}
	if err := writeNew(f.Key, keyPEM, 0o600); err != nil {
		return false, err
	}
	if err := writeNew(f.Cert, certPEM, 0o644); err != nil {
		_ = os.Remove(f.Key) // Without its certificate it would stop the next start.
		return false, err
	}
	return true, nil
}

// Pin returns the public key of the certificate as curl --pinnedpubkey takes it.
func (f Files) Pin() (string, error) {
	cert, err := f.load()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(cert.Leaf.RawSubjectPublicKeyInfo)
	return "sha256//" + base64.StdEncoding.EncodeToString(sum[:]), nil
}

func (f Files) load() (*tls.Certificate, error) {
	cert, err := tls.LoadX509KeyPair(f.Cert, f.Key)
	if err != nil {
		return nil, fmt.Errorf("load the TLS certificate %s: %w", f.Cert, err)
	}
	return &cert, nil
}

// stat follows symlinks, so a renewal behind one shows too.
func (f Files) stat() ([2]os.FileInfo, error) {
	var infos [2]os.FileInfo
	for i, path := range [2]string{f.Cert, f.Key} {
		info, err := os.Stat(path)
		if err != nil {
			return infos, err
		}
		infos[i] = info
	}
	return infos, nil
}

// retryAfter spaces the attempts to read files that could not be read.
const retryAfter = time.Minute

// Loader serves the certificate of Files, and reads it again once they change,
// so that a renewal needs no restart.
type Loader struct {
	files Files

	mu     sync.Mutex
	cert   *tls.Certificate
	seen   [2]os.FileInfo // the files at the last attempt to load them
	failed time.Time      // when reading them failed, zero once it works
}

// Load reads the certificate for the first time.
func Load(f Files) (*Loader, error) {
	// Before reading, so that a change right after it is not missed.
	seen, err := f.stat()
	if err != nil {
		return nil, err
	}
	cert, err := f.load()
	if err != nil {
		return nil, err
	}
	warnExpired(f.Cert, cert.Leaf)
	return &Loader{files: f, cert: cert, seen: seen}, nil
}

// Certificate is the GetCertificate of a tls.Config.
func (l *Loader) Certificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reload()
	return l.cert, nil
}

// reload reads changed files. After a failure the old certificate stays, and it
// tries again later, or at once when the files change.
func (l *Loader) reload() {
	waiting := time.Since(l.failed) < retryAfter
	seen, err := l.files.stat()
	if err != nil {
		if !waiting {
			l.fail(err)
		}
		return
	}
	if !changed(l.seen, seen) && (l.failed.IsZero() || waiting) {
		return
	}
	l.seen = seen
	cert, err := l.files.load()
	if err != nil {
		// A renewal may have replaced only one of the files so far.
		l.fail(err)
		return
	}
	l.cert, l.failed = cert, time.Time{}
	slog.Info("read the new TLS certificate")
	warnExpired(l.files.Cert, cert.Leaf)
}

func (l *Loader) fail(err error) {
	l.failed = time.Now()
	slog.Warn("cannot read the new TLS certificate, so the old one stays", "error", err)
}

func changed(old, now [2]os.FileInfo) bool {
	differs := func(a, b os.FileInfo) bool {
		return !os.SameFile(a, b) || !a.ModTime().Equal(b.ModTime()) || a.Size() != b.Size()
	}
	return differs(old[0], now[0]) || differs(old[1], now[1])
}

func warnExpired(file string, leaf *x509.Certificate) {
	if time.Now().After(leaf.NotAfter) {
		slog.Warn("the TLS certificate has expired", "file", file, "since", leaf.NotAfter)
	}
}

// exists counts a dangling symlink too, so that nothing is written through it.
func exists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func halfPair(missing, present string) error {
	return fmt.Errorf("%s is missing, but %s exists: add it, or remove that one too for a new "+
		"self-signed certificate", missing, present)
}

// writeNew never touches a file that is already there.
func writeNew(path string, data []byte, perm fs.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	// Without Sync, a power loss could leave an empty file.
	if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
		_ = os.Remove(path) // Half a file would stop the next start.
		return err
	}
	return nil
}

func selfSigned(names []string) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("make a key: %w", err)
	}
	template, err := serverTemplate(names)
	if err != nil {
		return nil, nil, err
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return nil, nil, fmt.Errorf("make a self-signed certificate: %w", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, fmt.Errorf("encode the key: %w", err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM, nil
}

func serverTemplate(names []string) (*x509.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, fmt.Errorf("make a serial number: %w", err)
	}
	start := time.Now().Add(-time.Hour) // for clients with a slow clock
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: names[0]},
		NotBefore:    start,
		// Apple refuses certificates that are valid for longer.
		NotAfter:              start.AddDate(0, 0, 825),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	for _, name := range names {
		if addr, err := netip.ParseAddr(name); err == nil {
			template.IPAddresses = append(template.IPAddresses, net.IP(addr.AsSlice()))
		} else {
			template.DNSNames = append(template.DNSNames, name)
		}
	}
	return template, nil
}
