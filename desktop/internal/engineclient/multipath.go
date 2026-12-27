package engineclient

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/jsonobject"
)

// Multipath is a one-shot stdio subcommand. It never uses the privileged
// service, global Core session, or a CLI argument for the plan or credentials.
type MultipathRequest struct {
	Mode      string `json:"mode"`
	Scheduler string `json:"scheduler"`
	ExitID    string `json:"exit_id,omitempty"`
	Target    string `json:"target,omitempty"`
	PlanPath  string `json:"plan_path,omitempty"`
	// Also embedded in the desktop status. The digest is private to Core.
	PlanSHA256    string        `json:"-"`
	ApprovedSlots string        `json:"-"`
	Live          *RouteMonitor `json:"-"`
}

type multipathInput struct {
	MultipathRequest
	Digest  string `json:"plan_sha256,omitempty"`
	Slots   string `json:"approved_slots,omitempty"`
	Monitor string `json:"monitor,omitempty"`
}

func (q MultipathRequest) ValidPlanDigest() bool {
	if q.Mode != "route" {
		return q.PlanSHA256 == "" && q.ApprovedSlots == ""
	}
	if slots := q.ApprovedSlots; slots != "" && (q.Target != "dual" || len(slots) > 4 ||
		strings.Trim(slots, "0123456789abcdef") != "" || strings.Trim(slots, "0") == "") {
		return false
	}
	if len(q.PlanSHA256) != 2*sha256.Size {
		return false
	}
	raw, err := hex.DecodeString(q.PlanSHA256)
	return err == nil && hex.EncodeToString(raw) == q.PlanSHA256
}

type MultipathProxy struct {
	Address  string `json:"address"`
	User     string `json:"user"`
	Password string `json:"password"`
	// Never trust a PID supplied by a child or the desktop protocol.
	WorkerPID uint32 `json:"-"`
}

func (p MultipathProxy) Valid() bool {
	a, err := netip.ParseAddrPort(p.Address)
	return err == nil && a.Addr() == netip.MustParseAddr("127.0.0.1") && a.Port() >= 1024 &&
		len(p.User) > 0 && len(p.User) <= 255 && len(p.Password) >= 16 && len(p.Password) <= 255
}

type MultipathResult struct {
	Direction string  `json:"direction"`
	Mbps      float64 `json:"mbps"`
	Bytes     uint64  `json:"bytes"`
	MaxGapMS  float64 `json:"max_gap_ms"`
	Paths     []struct {
		Bytes uint64  `json:"bytes"`
		RTTMS float64 `json:"rtt_ms"`
	} `json:"paths"`
	Adaptive *struct {
		State      string  `json:"state"`
		Strategy   string  `json:"strategy"`
		Primary    int     `json:"primary"`
		SingleMbps float64 `json:"single_mbps"`
		JointMbps  float64 `json:"joint_mbps"`
		Rounds     int     `json:"rounds"`
	} `json:"adaptive,omitempty"`
}

type MultipathReply struct {
	State  string           `json:"state"`
	Result *MultipathResult `json:"result,omitempty"`
	Proxy  *MultipathProxy  `json:"proxy,omitempty"`
	Error  string           `json:"error,omitempty"`
}

func (r MultipathReply) valid(req MultipathRequest) bool {
	listener := req.Mode == "proxy" || req.Mode == "route"
	switch r.State {
	case "error":
		switch r.Error {
		case "invalid_request", "plan", "target", "timeout", "transfer", "unavailable", "failed":
			return r.Proxy == nil && r.Result == nil
		}
	case "listening":
		return listener && r.Proxy != nil && r.Proxy.Valid() && r.Result == nil && r.Error == ""
	case "completed":
		m := r.Result
		if listener || m == nil || r.Proxy != nil || r.Error != "" ||
			m.Mbps <= 0 || m.MaxGapMS < 0 || len(m.Paths) < 1 || len(m.Paths) > 4 {
			return false
		}
		direction, size, overhead := "download", uint64(1536<<10), uint64(112)
		if req.Mode == "paired" {
			direction, size, overhead = "upload", 1<<20, 52
		} else if (req.Mode != "shared" && req.Mode != "independent") || len(m.Paths) != 2 {
			return false
		}
		var sum uint64
		for _, p := range m.Paths {
			if p.Bytes > size+overhead || p.RTTMS < 0 {
				return false
			}
			sum += p.Bytes
		}
		if (req.Scheduler == "adaptive") != (m.Adaptive != nil) {
			return false
		}
		if s := m.Adaptive; s != nil {
			if s.Primary < 0 || s.Primary > len(m.Paths) || s.Rounds < 0 ||
				s.SingleMbps < 0 || s.JointMbps < 0 ||
				(s.Rounds == 0) != (s.SingleMbps == 0) || (s.Rounds == 0) != (s.JointMbps == 0) {
				return false
			}
			switch s.State {
			case "shared":
				if s.Strategy != "primary" || s.Primary == 0 || len(m.Paths) < 2 || s.Rounds < 2 {
					return false
				}
			case "single":
				if s.Strategy != "single" || s.Primary == 0 || s.Rounds != 0 {
					return false
				}
			case "unknown", "independent", "limited":
				if s.Strategy != "multi" || s.Primary != 0 || (s.State == "independent" && (s.Rounds < 2 || len(m.Paths) < 2)) {
					return false
				}
			default:
				return false
			}
		}
		return m.Direction == direction && m.Bytes == size && sum == size+overhead
	}
	return false
}

func RunMultipath(ctx context.Context, req MultipathRequest, listening func(*MultipathProxy)) MultipathReply {
	if path := siblingCore(); path != "" {
		return runMultipath(ctx, path, req, listening)
	}
	return MultipathReply{State: "error", Error: "unavailable"}
}

func siblingCore() string {
	// No working-directory search or environment override for this tool.
	exe, err := os.Executable()
	if err == nil {
		for _, subdir := range []string{"bin", ""} {
			path := filepath.Join(filepath.Dir(exe), subdir, "hypomux-engine.exe")
			if info, e := os.Lstat(path); e == nil && info.Mode().IsRegular() {
				return path
			}
		}
	}
	return ""
}

func runMultipath(ctx context.Context, path string, req MultipathRequest, listening func(*MultipathProxy)) MultipathReply {
	if !req.ValidPlanDigest() {
		return MultipathReply{State: "error", Error: "plan"}
	}
	unavailable := MultipathReply{State: "error", Error: "unavailable"}
	failed := MultipathReply{State: "error", Error: "failed"}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "multipath")
	cmd.Dir = filepath.Dir(path)
	configureCommand(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return unavailable
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return unavailable
	}
	// EOF requests normal shutdown. A stuck child cannot outlive the grace
	// period. The private stderr stream is discarded, including startup errors.
	cmd.Cancel, cmd.WaitDelay = in.Close, 2*time.Second
	if cmd.Start() != nil {
		return unavailable
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
	}()
	input := multipathInput{MultipathRequest: req, Digest: req.PlanSHA256, Slots: req.ApprovedSlots}
	if req.Mode == "route" && req.Live != nil {
		input.Monitor = "paths_v1"
	}
	if json.NewEncoder(in).Encode(input) != nil {
		return failed
	}
	reader := bufio.NewReaderSize(out, 16<<10)
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return failed
	}
	if _, err = jsonobject.Fields(line); err != nil {
		return failed
	}
	var r MultipathReply
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if d.Decode(&r) != nil || !r.valid(req) {
		return failed
	}
	if r.Proxy != nil {
		if req.Mode == "route" {
			r.Proxy.WorkerPID = uint32(cmd.Process.Pid)
			if req.Live != nil && req.Live.read(reader) != nil {
				return failed
			}
		}
		listening(r.Proxy)
	}
	if input.Monitor != "" && r.Proxy != nil {
		for {
			err = req.Live.read(reader)
			if err == io.EOF {
				break
			}
			if err != nil {
				return failed
			}
		}
	} else if _, err = reader.ReadByte(); err != io.EOF {
		return failed
	}
	if err = cmd.Wait(); err != nil && r.State != "error" {
		return failed
	}
	if r.Proxy != nil {
		// The only retained copy is the live status held by the Agent.
		return MultipathReply{State: "idle"}
	}
	return r
}
