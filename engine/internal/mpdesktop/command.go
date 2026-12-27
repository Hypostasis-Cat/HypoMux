// Package mpdesktop serves one private desktop subprocess. It never starts
// the Core control server or changes TUN, routing or system proxy settings.
package mpdesktop

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"regexp"
	"time"
	"unicode/utf8"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/mpbench"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/policy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

type request struct {
	approvedSlots            string
	mode, plan, exit, target string
	planSHA256               [sha256.Size]byte
	scheduler                flow.Selection
	monitor                  bool
}

var remoteID = regexp.MustCompile("^remote_[a-z0-9_]{1,41}$")

// This protocol is a flat object of strings. Reject repeated or case-folded
// keys so an exit or target can't be silently replaced by the last value.
func parse(line []byte) (request, bool) {
	if !utf8.Valid(line) {
		return request{}, false
	}
	d := json.NewDecoder(bytes.NewReader(line))
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return request{}, false
	}
	fields := map[string]string{}
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return request{}, false
		}
		key, ok := k.(string)
		if !ok {
			return request{}, false
		}
		switch key {
		case "mode", "scheduler", "plan_path", "plan_sha256", "exit_id", "target", "monitor", "approved_slots":
		default:
			return request{}, false
		}
		v, err := d.Token()
		value, ok := v.(string)
		if _, seen := fields[key]; err != nil || !ok || seen {
			return request{}, false
		}
		fields[key] = value
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return request{}, false
	}
	if _, err := d.Token(); err != io.EOF {
		return request{}, false
	}
	q := request{
		mode: fields["mode"], scheduler: flow.Selection(fields["scheduler"]),
		plan: fields["plan_path"], exit: fields["exit_id"], target: fields["target"],
	}
	if value, ok := fields["monitor"]; ok {
		if value != "paths_v1" || q.mode != "route" {
			return request{}, false
		}
		q.monitor = true
	}
	if slots, ok := fields["approved_slots"]; ok {
		if q.mode != "route" || q.target != remoteclient.DualGrant || len(slots) < 1 || len(slots) > 4 {
			return request{}, false
		}
		for _, b := range slots {
			if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f') {
				return request{}, false
			}
		}
		q.approvedSlots = slots
	}
	switch q.scheduler {
	case flow.Adaptive, flow.Earliest, flow.Balanced:
	default:
		return request{}, false
	}
	switch q.mode {
	case "independent", "shared":
		return q, len(fields) == 2
	case "paired":
		return q, len(fields) == 4 && q.plan != "" && remoteID.MatchString(q.exit)
	case "route", "proxy":
		if q.plan == "" || !remoteID.MatchString(q.exit) || q.target == "" {
			return request{}, false
		}
		if q.mode == "proxy" {
			return q, len(fields) == 5
		}
		digest := fields["plan_sha256"]
		if q.scheduler != flow.Adaptive || len(digest) != sha256.Size*2 {
			return request{}, false
		}
		_, err := hex.Decode(q.planSHA256[:], []byte(digest))
		return q, err == nil && digest == hex.EncodeToString(q.planSHA256[:])
	}
	return request{}, false
}

type response struct {
	State  string     `json:"state"`
	Error  string     `json:"error,omitempty"`
	Result *result    `json:"result,omitempty"`
	Proxy  *proxyInfo `json:"proxy,omitempty"`
}

func fail(enc *json.Encoder, code string) int {
	// Never pass back raw errors, host addresses, file names or credentials.
	_ = enc.Encode(response{State: "error", Error: code})
	return 1
}

// Reject interactive and redirected file output for the one response that
// contains live credentials. The desktop launches this through private pipes.
func pipe(v any) bool {
	f, ok := v.(*os.File)
	if !ok || f == nil {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeNamedPipe != 0
}

// Run consumes one line. The launcher holds stdin open until it receives
// the result or wants to stop. EOF, an input error or any additional byte
// revokes the session. The command owns its private stdin pipe.
func Run(parent context.Context, args []string, input io.Reader, output io.Writer) int {
	enc := json.NewEncoder(output)
	if len(args) != 0 {
		return fail(enc, "invalid_request")
	}
	stopCtx, stop := context.WithCancel(parent)
	defer stop()
	// On normal completion the Agent is still waiting for stdout EOF. Close
	// our reader first so the cancellation watcher cannot outlive Run.
	readerDone := make(chan struct{})
	if f, ok := input.(*os.File); ok && pipe(f) {
		defer func() {
			_ = f.Close()
			<-readerDone
		}()
	}
	first := make(chan request, 1)
	go func() {
		defer close(readerDone)
		r := bufio.NewReaderSize(input, 16<<10)
		line, err := r.ReadSlice('\n')
		q, ok := parse(line)
		if err != nil || !ok || r.Buffered() != 0 {
			first <- request{}
			return
		}
		first <- q
		_, _ = r.ReadByte()
		stop()
	}()
	var q request
	select {
	case <-time.After(5 * time.Second):
		return fail(enc, "timeout")
	case <-stopCtx.Done():
		return fail(enc, "failed")
	case q = <-first:
		if q.mode == "" {
			return fail(enc, "invalid_request")
		}
	}
	ctx, cancel := sessionContext(stopCtx, q.mode)
	defer cancel()
	var exit remoteclient.Exit
	var err error
	switch q.mode {
	case "proxy", "route":
		if !pipe(input) || !pipe(output) {
			return fail(enc, "unavailable")
		}
		var service netip.AddrPort
		dynamic := q.mode == "route" && remoteclient.DynamicGrant(q.target)
		if !dynamic {
			service, err = netip.ParseAddrPort(q.target)
			if err != nil || !service.Addr().Is4() || service.Port() == 0 {
				return fail(enc, "target")
			}
		}
		if q.mode == "route" {
			if !dynamic && q.target != service.String() {
				return fail(enc, "target")
			}
			exit, err = remoteclient.LoadDesktopRoute(q.plan, q.exit, service, q.planSHA256)
			if err == nil {
				err = exit.ApplyRouteApproval(q.approvedSlots)
			}
		} else {
			exit, err = remoteclient.LoadDesktopExit(q.plan, q.exit, service)
		}
		if errors.Is(err, policy.ErrTarget) {
			return fail(enc, "target")
		}
		if err != nil {
			return fail(enc, "plan")
		}
		if dynamic && (exit.DualStack != (q.target == remoteclient.DualGrant) || !exit.Public) {
			return fail(enc, "target")
		}
		if !dynamic && policy.PublicTarget(exit.Node.Addr(), service) != nil {
			return fail(enc, "target")
		}
		exit.Options.Selection = q.scheduler
		if q.monitor {
			exit.EnableMonitoring()
		}
		return serve(ctx, enc, exit)
	case "paired":
		exit, err = remoteclient.LoadDesktopExit(q.plan, q.exit, mpbench.Service)
		if err != nil {
			return fail(enc, "plan")
		}
	}
	result, err := measure(ctx, q, exit)
	if ctx.Err() == context.DeadlineExceeded {
		return fail(enc, "timeout")
	}
	if err != nil || ctx.Err() != nil {
		return fail(enc, "transfer")
	}
	if enc.Encode(response{State: "completed", Result: result}) != nil {
		return 1
	}
	return 0
}

func sessionContext(parent context.Context, mode string) (context.Context, context.CancelFunc) {
	switch mode {
	case "route":
		// The owning Agent closes stdin when its TUN session stops or
		// is replaced. Never expire an active route on the demo timer.
		return context.WithCancel(parent)
	case "proxy":
		return context.WithTimeout(parent, 10*time.Minute)
	default:
		return context.WithTimeout(parent, 45*time.Second)
	}
}
