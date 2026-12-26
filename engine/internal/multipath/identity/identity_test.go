package identity

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestExplicitPairOnly(t *testing.T) {
	base := t.TempDir()
	d, n, x := filepath.Join(base, "d"), filepath.Join(base, "n"), filepath.Join(base, "x")
	if _, err := Generate(d, false); err != nil {
		t.Fatal(err)
	}
	if _, err := Generate(n, true); err != nil {
		t.Fatal(err)
	}
	if _, err := Generate(x, false); err != nil {
		t.Fatal(err)
	}
	if _, err := Generate(n, true); err == nil {
		t.Fatal("replaced existing key")
	}
	device, err := Load(d, filepath.Join(n, Certificate), false)
	if err != nil {
		t.Fatal(err)
	}
	node, err := Load(n, filepath.Join(d, Certificate), true)
	if err != nil {
		t.Fatal(err)
	}
	if device.InsecureSkipVerify || device.MinVersion != tls.VersionTLS13 || node.ClientAuth != tls.RequireAndVerifyClientCert ||
		!node.SessionTicketsDisabled || device.ClientSessionCache != nil {
		t.Fatal("unauthenticated or resumable TLS")
	}
	if _, err = Load(n, filepath.Join(n, Certificate), true); err == nil {
		t.Fatal("wrong peer role")
	}
	peer, err := x509.ParseCertificate(device.Certificates[0].Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	cs := tls.ConnectionState{PeerCertificates: []*x509.Certificate{peer}, VerifiedChains: [][]*x509.Certificate{{peer}}, NegotiatedProtocol: device.NextProtos[0]}
	if err = node.VerifyConnection(cs); err != nil {
		t.Fatal(err)
	}
	cs.DidResume = true
	if err = node.VerifyConnection(cs); err == nil {
		t.Fatal("resumption")
	}
	cs.DidResume = false
	peer.Raw = bytes.Clone(peer.Raw)
	peer.Raw[0] ^= 1
	if err = node.VerifyConnection(cs); err == nil {
		t.Fatal("not pinned")
	}
	peer.NotAfter = time.Now().Add(-time.Minute)
	if validate(peer, false) == nil {
		t.Fatal("expired certificate")
	}
	cert, err := os.ReadFile(filepath.Join(n, Certificate))
	if err != nil {
		t.Fatal(err)
	}
	doubled := filepath.Join(base, "double.pem")
	if err = os.WriteFile(doubled, append(cert, cert...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = Load(d, doubled, false); err == nil {
		t.Fatal("accepted multiple pins")
	}
}
