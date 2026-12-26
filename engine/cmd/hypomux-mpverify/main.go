// Command hypomux-mpverify replays the deterministic HMB1 data generator
// offline. This checks log consistency, not the authenticity of a log or
// any network route. The originals are still checked during each transfer.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "mpverify:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("mpverify", flag.ContinueOnError)
	server := fs.String("server", "", "matching hypomux-server serve JSONL (for run only)")
	budget := fs.Uint64("max-bytes", 64<<30, "upper bound on regenerated payload bytes")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 || *budget == 0 || *budget > 128<<30 {
		return errors.New("usage: hypomux-mpverify [-server node.jsonl] [-max-bytes n] client.jsonl")
	}
	v := verifier{remaining: *budget, tests: map[string]bool{}, flows: map[string]bool{}}
	if *server != "" {
		v.node = &nodeLog{accepts: map[string]eventData{}, flows: map[string]*transport{}, seen: map[uint64]bool{}}
		if err := readFile(*server, v.node.read); err != nil {
			return fmt.Errorf("server: %w", err)
		}
		if !v.node.stopped {
			return errors.New("missing node totals")
		}
	}
	if err := readFile(fs.Arg(0), v.read); err != nil {
		return fmt.Errorf("client: %w", err)
	}
	if v.Transfers == 0 {
		return errors.New("no transfers")
	}
	if n := v.node; n != nil && (len(n.accepts) != 0 || len(n.flows) != 0 || n.total != v.Upload+v.Download || n.count != uint64(v.Transfers)) {
		return errors.New("unmatched target, flow or node totals")
	}
	return json.NewEncoder(out).Encode(v.report)
}

func readFile(name string, cb func([]byte) error) error {
	info, err := os.Stat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<20 {
		return errors.New("expected a regular report up to 64 MiB")
	}
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	reader := &io.LimitedReader{R: f, N: (64 << 20) + 1}
	scan := bufio.NewScanner(reader)
	for n := 1; scan.Scan(); n++ {
		if n > 16384 {
			return errors.New("too many records")
		}
		b := bytes.TrimSpace(scan.Bytes())
		if n == 1 {
			b = bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf})
		}
		if len(b) == 0 {
			continue
		}
		if err := cb(b); err != nil {
			return fmt.Errorf("line %d: %w", n, err)
		}
	}
	if reader.N == 0 {
		return errors.New("report grew beyond the limit")
	}
	return scan.Err()
}

// Matrix summaries contain no application bytes. The qualification reader
// separately checks their medians and required rounds against raw samples.
func (v *verifier) read(b []byte) error {
	var line struct {
		result
		Wrapped   *result `json:"result"`
		Suite     string  `json:"suite"`
		Group     string  `json:"group"`
		Direction string  `json:"direction"`
		Rounds    int     `json:"rounds"`
		Expected  string  `json:"expected_failure"`
		ExitCode  int     `json:"exit_code"`
		Elapsed   float64 `json:"elapsed_seconds"`
	}
	if err := json.Unmarshal(b, &line); err != nil {
		return err
	}
	if line.Wrapped != nil {
		if line.Test != "" || line.Suite == "" || line.Group == "" || line.Expected != "" {
			return errors.New("ambiguous result")
		}
		return v.check(*line.Wrapped)
	}
	if line.Test == "" && line.Transport.Flow == "" && line.Upload == nil && line.Download == nil && v.node == nil {
		if line.Group == "" && line.Rounds > 0 && (line.Direction == "up" || line.Direction == "down") {
			return nil
		}
		if line.Suite == "Continuity" && line.Group == "all-long" && line.Expected == "grace_expired" &&
			line.ExitCode == 1 && line.Elapsed >= 10 && v.ExpectedErrors == 0 {
			v.ExpectedErrors++
			return nil
		}
	}
	return v.check(line.result)
}

type eventData struct {
	OK          bool       `json:"ok"`
	Test        string     `json:"test"`
	Accept      uint64     `json:"accept_sequence"`
	Up          uint64     `json:"upload_bytes"`
	Down        uint64     `json:"download_bytes"`
	Flow        *transport `json:"transport"`
	Count       uint64     `json:"tcp_accepts"`
	Total       uint64     `json:"reserved_bytes"`
	Mode        string     `json:"mode"`
	Budget      *uint64    `json:"budget"`
	UDPBudget   *uint64    `json:"udp_send_budget"`
	UDPSent     *uint64    `json:"udp_sent_bytes"`
	UDPExceeded *bool      `json:"udp_send_exceeded"`
}

type nodeLog struct {
	accepts           map[string]eventData
	flows             map[string]*transport
	seen              map[uint64]bool
	ready, stopped    bool
	count, total      uint64
	budget, udpBudget *uint64
}

// Old logs may have no UDP meter, and the ready event may be omitted.
// If a meter is declared, require a complete and successful settlement.
func (n *nodeLog) checkLimits(d eventData) error {
	if n.budget != nil && d.Total > *n.budget {
		return errors.New("application budget exceeded")
	}
	if n.udpBudget == nil && d.UDPBudget == nil && d.UDPSent == nil && d.UDPExceeded == nil {
		return nil
	}
	if d.UDPBudget == nil || *d.UDPBudget == 0 || d.UDPSent == nil || d.UDPExceeded == nil ||
		*d.UDPExceeded || *d.UDPSent > *d.UDPBudget || (d.Count > 0 && *d.UDPSent == 0) {
		return errors.New("incomplete or exceeded UDP send budget")
	}
	if n.ready && (n.udpBudget == nil || *n.udpBudget != *d.UDPBudget) {
		return errors.New("inconsistent UDP send budget")
	}
	return nil
}

func (n *nodeLog) read(b []byte) error {
	var e struct {
		Event string    `json:"event"`
		Data  eventData `json:"data"`
	}
	if err := json.Unmarshal(b, &e); err != nil {
		return err
	}
	if n.stopped {
		return errors.New("event after node stop")
	}
	d := e.Data
	switch e.Event {
	case "ready":
		if n.ready || d.Mode != "serve" || len(n.accepts)+len(n.flows) != 0 {
			return errors.New("unexpected readiness event")
		}
		n.ready = true
		n.budget, n.udpBudget = d.Budget, d.UDPBudget
	case "target":
		if !d.OK || d.Test == "" || d.Accept == 0 || n.seen[d.Accept] || n.accepts[d.Test].OK {
			return errors.New("unexpected target accept")
		}
		n.accepts[d.Test], n.seen[d.Accept] = d, true
	case "flow":
		if !d.OK || d.Flow == nil || d.Flow.Flow == "" || n.flows[d.Flow.Flow] != nil {
			return errors.New("invalid node flow")
		}
		n.flows[d.Flow.Flow] = d.Flow
	case "stopped":
		if err := n.checkLimits(d); err != nil {
			return err
		}
		if d.Count != uint64(len(n.accepts)) || len(n.accepts) != len(n.flows) {
			return errors.New("node counts disagree")
		}
		for seq := range n.seen {
			if seq > d.Count {
				return errors.New("non-contiguous accept sequence")
			}
		}
		n.count, n.total, n.stopped = d.Count, d.Total, true
	default:
		return errors.New("unknown node event")
	}
	return nil
}
