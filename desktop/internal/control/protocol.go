// Package control defines the local application protocol. It deliberately has
// no dependency on Wails, the engine client, or the network implementation.
package control

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

const (
	Version  = 1
	MaxFrame = 1 << 20
	// Logs and rule imports may be larger than a single control frame.
	MaxMessage = 16 << 20
	chunkSize  = 720 << 10
	maxParams  = 16
)

type Role string

const (
	Launcher Role = "launcher"
	Desktop  Role = "desktop"
	CLI      Role = "cli"
	MCP      Role = "mcp"
)

// Peer is provided by the transport, never deserialized from a request.
type Peer struct {
	Role     Role
	PID      uint32
	Elevated bool
}

type Request struct {
	Version int               `json:"version"`
	ID      string            `json:"id"`
	AgentID string            `json:"agent_id,omitempty"`
	Method  string            `json:"method"`
	Params  []json.RawMessage `json:"params,omitempty"`
}

type Response struct {
	Version int             `json:"version"`
	ID      string          `json:"id"`
	AgentID string          `json:"agent_id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

type Error struct {
	Code        string `json:"code"`
	Message     string `json:"message"`
	Hint        string `json:"hint,omitempty"`
	OperationID string `json:"operation_id,omitempty"`
}

func (e *Error) Error() string { return e.Message }

func Failure(code, message string) *Error {
	return &Error{Code: code, Message: message}
}

func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func NewRequest(method string, args ...any) (Request, error) {
	req := Request{Version: Version, ID: NewID(), Method: method}
	for _, arg := range args {
		body, err := json.Marshal(arg)
		if err != nil {
			return Request{}, err
		}
		req.Params = append(req.Params, body)
	}
	return req, nil
}

func VersionError() *Error {
	return Failure("version", "客户端与后台协议不兼容，请使用同一安装包中的程序")
}

func (r Request) Validate() *Error {
	if r.Version != Version {
		return VersionError()
	}
	if r.ID == "" || len(r.ID) > 96 || r.Method == "" || len(r.Method) > 96 || len(r.AgentID) > 96 || len(r.Params) > maxParams {
		return Failure("invalid", "无效的操作标识或参数")
	}
	return nil
}

type Hello struct {
	SessionStop     bool     `json:"session_stop,omitempty"`
	DisabledMethods []string `json:"disabled_methods,omitempty"`
	AgentID         string   `json:"agent_id"`
	Role            Role     `json:"role"`
	Methods         []string `json:"methods"`
	MaxFrame        int      `json:"max_frame"`
}

type Operation struct {
	ID       string          `json:"id"`
	Method   string          `json:"method"`
	State    string          `json:"state"`
	Started  time.Time       `json:"started_at"`
	Finished *time.Time      `json:"finished_at,omitempty"`
	Result   json.RawMessage `json:"result,omitempty"`
	Error    *Error          `json:"error,omitempty"`
}

// Each subframe is valid JSON. Only large messages use base64 fragment
// envelopes. Total length and fragment count are bounded before allocation.
type fragment struct {
	Bytes []byte `json:"_chunk"`
	More  bool   `json:"more"`
}

var ErrTooLarge = errors.New("本地控制消息超过大小限制")

func writeAll(w io.Writer, buf []byte) error {
	for len(buf) > 0 {
		n, err := w.Write(buf)
		if err != nil {
			return err
		}
		if n <= 0 || n > len(buf) {
			return io.ErrShortWrite
		}
		buf = buf[n:]
	}
	return nil
}

func writeFrame(w io.Writer, b []byte) error {
	if len(b) == 0 || len(b) > MaxFrame {
		return ErrTooLarge
	}
	var head [4]byte
	binary.LittleEndian.PutUint32(head[:], uint32(len(b)))
	if err := writeAll(w, head[:]); err != nil {
		return err
	}
	return writeAll(w, b)
}

// WriteMessage encodes one bounded v1 request or response.
func WriteMessage(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) > MaxMessage {
		return ErrTooLarge
	}
	if len(b) <= MaxFrame {
		return writeFrame(w, b)
	}
	for len(b) > 0 {
		n := min(len(b), chunkSize)
		encoded, err := json.Marshal(fragment{Bytes: b[:n], More: n < len(b)})
		if err != nil {
			return err
		}
		if err = writeFrame(w, encoded); err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

// ReadMessage rejects oversized frames before allocating their bodies.
func ReadMessage(r io.Reader, dst any) error {
	var data []byte
	for i := 0; i <= MaxMessage/chunkSize; i++ {
		var head [4]byte
		if _, err := io.ReadFull(r, head[:]); err != nil {
			return err
		}
		n := binary.LittleEndian.Uint32(head[:])
		if n == 0 || n > MaxFrame {
			return ErrTooLarge
		}
		frame := make([]byte, int(n))
		if _, err := io.ReadFull(r, frame); err != nil {
			return err
		}
		part, err := decodeEnvelope(frame, dst)
		if err != nil {
			return fmt.Errorf("invalid local frame: %w", err)
		}
		if part == nil {
			if i != 0 {
				return errors.New("missing local continuation frame")
			}
			return nil
		}
		if len(part.Bytes) == 0 || len(part.Bytes) > chunkSize || len(data)+len(part.Bytes) > MaxMessage {
			return ErrTooLarge
		}
		data = append(data, part.Bytes...)
		if !part.More {
			nested, err := decodeEnvelope(data, dst)
			if err != nil {
				return err
			}
			if nested != nil {
				return errors.New("nested local fragments are not supported")
			}
			return nil
		}
	}
	return ErrTooLarge
}
