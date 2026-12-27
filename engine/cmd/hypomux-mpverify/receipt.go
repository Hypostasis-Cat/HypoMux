package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
)

// A read-only projection of the lab reports. This executable uses only
// standard library packages, no transport, credentials or sockets.
type measurement struct {
	Bytes  uint64 `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type path struct {
	Delivered uint64 `json:"delivered"`
	Received  uint64 `json:"received"`
}
type transport struct {
	Flow     string `json:"flow"`
	Sent     uint64 `json:"committed_out"`
	Received uint64 `json:"committed_in"`
	Paths    []path `json:"paths"`
}
type result struct {
	Mode      string       `json:"mode"`
	Test      string       `json:"test"`
	Accept    uint64       `json:"accept_sequence"`
	Upload    *measurement `json:"upload"`
	Download  *measurement `json:"download"`
	Transport transport    `json:"transport"`
	Relay     *transport   `json:"relay_transport"`
}

type report struct {
	Transfers      int    `json:"verified_transfers"`
	Digests        int    `json:"verified_digests"`
	Upload         uint64 `json:"upload_bytes"`
	Download       uint64 `json:"download_bytes"`
	PeerChecks     int    `json:"verified_transport_pairs"`
	TargetChecks   int    `json:"verified_target_receipts"`
	ExpectedErrors int    `json:"expected_errors"`
}

type verifier struct {
	report
	remaining    uint64
	tests, flows map[string]bool
	node         *nodeLog
}

func (v *verifier) payload(nonce []byte, dir byte, m *measurement) (uint64, error) {
	if m == nil {
		return 0, nil
	}
	if m.Bytes == 0 || m.Bytes > 2<<30 || m.Bytes > v.remaining || len(m.SHA256) != 64 {
		return 0, errors.New("invalid length, digest or verification budget exceeded")
	}
	v.remaining -= m.Bytes
	var seed [32]byte
	copy(seed[:], nonce)
	seed[16] = dir
	h := sha256.New()
	if _, err := io.CopyN(h, rand.NewChaCha8(seed), int64(m.Bytes)); err != nil {
		return 0, err
	}
	if hex.EncodeToString(h.Sum(nil)) != m.SHA256 {
		return 0, errors.New("synthetic payload SHA-256 mismatch")
	}
	v.Digests++
	return m.Bytes, nil
}

func (v *verifier) check(r result) error {
	nonce, err := hex.DecodeString(r.Test)
	if err != nil || len(nonce) != 16 || r.Test != hex.EncodeToString(nonce) || v.tests[r.Test] ||
		r.Accept == 0 || (r.Upload == nil && r.Download == nil) {
		return errors.New("invalid or duplicate test receipt")
	}
	c := r.Transport
	id, err := hex.DecodeString(c.Flow)
	if err != nil || len(id) != 8 || c.Flow != hex.EncodeToString(id) || c.Flow == "0000000000000000" ||
		v.flows[c.Flow] || len(c.Paths) == 0 || len(c.Paths) > 4 {
		return errors.New("invalid or duplicate flow ID or path count")
	}
	v.tests[r.Test], v.flows[c.Flow] = true, true
	if v.node == nil {
		if (r.Mode != "" && r.Mode != "self") || r.Accept != 1 || r.Relay == nil {
			return errors.New("need an isolated self/matrix result or use -server for run")
		}
	} else if r.Mode != "run" || r.Relay != nil {
		return errors.New("-server requires run records without embedded relay counters")
	}
	up, err := v.payload(nonce, 0, r.Upload)
	if err != nil {
		return fmt.Errorf("upload: %w", err)
	}
	down, err := v.payload(nonce, 1, r.Download)
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	if c.Sent != up+52 || c.Received != down+112 {
		return errors.New("HMB1 byte accounting mismatch")
	}
	other := r.Relay
	if v.node != nil {
		a, ok := v.node.accepts[r.Test]
		if !ok || a.Accept != r.Accept || a.Up != up || a.Down != down {
			return errors.New("independent target mismatch")
		}
		delete(v.node.accepts, r.Test)
		other = v.node.flows[c.Flow]
		delete(v.node.flows, c.Flow)
		v.TargetChecks++
	}
	if other == nil || other.Flow != c.Flow || other.Sent != c.Received || other.Received != c.Sent || len(other.Paths) != len(c.Paths) {
		return errors.New("relay mismatch")
	}
	out, in := c.Sent, c.Received
	for i, p := range c.Paths {
		if p.Delivered > out || p.Received > in || p.Delivered != other.Paths[i].Received || p.Received != other.Paths[i].Delivered {
			return errors.New("path attribution mismatch")
		}
		out -= p.Delivered
		in -= p.Received
	}
	if out != 0 || in != 0 {
		return errors.New("incomplete path totals")
	}
	v.PeerChecks++
	v.Upload += up
	v.Download += down
	v.Transfers++
	return nil
}
