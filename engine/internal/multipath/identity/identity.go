// Package identity pairs a device and node by exchanging their exact
// public certificates out of band. Neither process holds a CA signing key.
package identity

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

const (
	serverName      = "node.hypomux.invalid"
	Certificate     = "identity.pem"
	keyFile         = "identity.key"
	gatewayValidity = 90 * 24 * time.Hour
	clockSkew       = 5 * time.Minute
)

func role(node bool) (string, x509.ExtKeyUsage) {
	if node {
		return serverName, x509.ExtKeyUsageServerAuth
	}
	return "device.hypomux.invalid", x509.ExtKeyUsageClientAuth
}

// Generate refuses to reuse an existing directory, including partial runs.
func Generate(dir string, node bool) (string, error) {
	return generate(dir, node, 24*time.Hour)
}

// GenerateGateway explicitly opts into a longer lifetime for a paired
// gateway. Lab identities created with Generate still expire in 24 hours.
func GenerateGateway(dir string, node bool) (string, error) {
	return generate(dir, node, gatewayValidity)
}

func generate(dir string, node bool, validity time.Duration) (string, error) {
	if dir == "" {
		return "", errors.New("an empty new identity directory is required")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	defer clear(priv)
	name, usage := role(node)
	now := time.Now()
	var serial [16]byte
	rand.Read(serial[:])
	tmpl := x509.Certificate{
		SerialNumber: new(big.Int).SetBytes(serial[:]), Subject: pkix.Name{CommonName: name},
		DNSNames: []string{name}, NotBefore: now.Add(-clockSkew), NotAfter: now.Add(validity),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, pub, priv)
	if err != nil {
		return "", err
	}
	key, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return "", err
	}
	defer clear(key)
	if err = os.Mkdir(dir, 0700); err != nil {
		return "", err
	}
	encoded := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})
	defer clear(encoded)
	if err = saveKey(filepath.Join(dir, keyFile), encoded); err != nil {
		return "", err
	}
	if err = os.WriteFile(filepath.Join(dir, Certificate), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
		return "", err
	}
	fp := sha256.Sum256(der)
	return hex.EncodeToString(fp[:]), nil
}

func validate(c *x509.Certificate, node bool) error {
	name, usage := role(node)
	if c.IsCA || len(c.ExtKeyUsage) != 1 || c.ExtKeyUsage[0] != usage || len(c.DNSNames) != 1 || c.DNSNames[0] != name ||
		c.KeyUsage != x509.KeyUsageDigitalSignature || c.PublicKeyAlgorithm != x509.Ed25519 ||
		c.CheckSignature(c.SignatureAlgorithm, c.RawTBSCertificate, c.Signature) != nil ||
		c.NotAfter.Sub(c.NotBefore) > gatewayValidity+clockSkew ||
		time.Now().Before(c.NotBefore) || !time.Now().Before(c.NotAfter) {
		return fmt.Errorf("invalid or expired %s identity", name)
	}
	return nil
}

// ValidatePeer validates exactly one public PEM certificate before import.
// node describes the certificate in data, not the party importing it.
func ValidatePeer(data []byte, node bool) error {
	_, err := parsePeer(data, node)
	return err
}

func parsePeer(data []byte, node bool) (*x509.Certificate, error) {
	invalid := errors.New("expected exactly one peer certificate")
	if len(data) > 64<<10 {
		return nil, invalid
	}
	data = bytes.TrimSpace(data)
	// pem.Decode skips garbage before the first valid PEM block.
	if !bytes.HasPrefix(data, []byte("-----BEGIN CERTIFICATE-----")) || bytes.Count(data, []byte("-----BEGIN")) != 1 {
		return nil, invalid
	}
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 || len(rest) != 0 {
		return nil, invalid
	}
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, err
	}
	if err := validate(c, node); err != nil {
		return nil, err
	}
	return c, nil
}

// A profile should not turn a key read into an unbounded read from a
// device, a named pipe, or a file replaced between validation and open.
func readIdentity(root *os.Root, path string, ownerOnly bool) ([]byte, error) {
	const maxSize = 64 << 10
	lstat, open := os.Lstat, os.Open
	if root != nil {
		lstat, open = root.Lstat, root.Open
	}
	before, err := lstat(path)
	if err != nil {
		return nil, err
	}
	invalid := errors.New("identity requires a bounded regular file with suitable permissions")
	if !before.Mode().IsRegular() || before.Size() > maxSize || (ownerOnly && before.Mode().Perm()&0077 != 0) {
		return nil, invalid
	}
	f, err := open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) || !after.Mode().IsRegular() || (ownerOnly && after.Mode().Perm()&0077 != 0) {
		return nil, invalid
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil || len(data) > maxSize {
		clear(data)
		return nil, invalid
	}
	return data, nil
}

func Load(dir, peerFile string, node bool) (*tls.Config, error) {
	return load(nil, dir, peerFile, node)
}

// LoadRoot keeps all certificate and key opens confined to the same
// directory handle as the desktop plan, even if a parent is renamed.
func LoadRoot(root *os.Root, dir, peerFile string, node bool) (*tls.Config, error) {
	if root == nil {
		return nil, errors.New("identity root required")
	}
	return load(root, dir, peerFile, node)
}

func load(root *os.Root, dir, peerFile string, node bool) (*tls.Config, error) {
	if dir == "" || peerFile == "" {
		return nil, errors.New("identity directory and public peer certificate are required")
	}
	cert, err := readIdentity(root, filepath.Join(dir, Certificate), false)
	if err != nil {
		return nil, err
	}
	key, err := loadKey(root, filepath.Join(dir, keyFile))
	if err != nil {
		return nil, err
	}
	defer clear(key)
	own, err := tls.X509KeyPair(cert, key)
	if err != nil {
		return nil, err
	}
	if len(own.Certificate) != 1 {
		return nil, errors.New("expected exactly one local certificate")
	}
	local, err := x509.ParseCertificate(own.Certificate[0])
	if err != nil {
		return nil, err
	}
	if err = validate(local, node); err != nil {
		return nil, err
	}
	p, err := readIdentity(root, peerFile, false)
	if err != nil {
		return nil, err
	}
	peer, err := parsePeer(p, !node)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(peer)
	cfg := &tls.Config{
		Certificates: []tls.Certificate{own}, NextProtos: []string{wire.ALPN},
		MinVersion: tls.VersionTLS13, SessionTicketsDisabled: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if cs.DidResume || cs.NegotiatedProtocol != wire.ALPN || len(cs.VerifiedChains) == 0 ||
				len(cs.PeerCertificates) != 1 || !cs.PeerCertificates[0].Equal(peer) {
				return errors.New("unpaired lab peer")
			}
			return nil
		},
	}
	if node {
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
		cfg.ClientCAs = pool
	} else {
		cfg.ServerName = serverName
		cfg.RootCAs = pool
	}
	return cfg, nil
}
