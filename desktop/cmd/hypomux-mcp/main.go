// hypomux-mcp is a standalone, read-only stdio adapter. An external host
// launches it on demand. It neither invokes the CLI nor starts the Agent.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

const (
	protocolVersion = "2025-11-25"
	serverVersion   = "1.0.0"
)

type query func(context.Context, string) (json.RawMessage, error)

func readAgent(ctx context.Context, method string) (json.RawMessage, error) {
	if method != "status" && method != "links" {
		return nil, errors.New("unsupported operation")
	}
	client, hello, err := agentclient.Connect(ctx, agentclient.LocalClient())
	if err != nil {
		return nil, err
	}
	if hello.Role != control.MCP || !slices.Contains(hello.Methods, method) {
		return nil, errors.New("operation unavailable")
	}
	req, err := control.NewRequest(method)
	if err != nil {
		return nil, err
	}
	return client.Invoke(ctx, req)
}

type server struct {
	query             query
	negotiated, ready bool
}

type object = map[string]any

type request struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func tool(name, description string) object {
	return object{"name": name, "description": description,
		"inputSchema": object{"type": "object", "properties": object{}, "additionalProperties": false},
		"annotations": object{"readOnlyHint": true, "openWorldHint": false}}
}

func rpcError(id json.RawMessage, code int, message string) object {
	return object{"jsonrpc": "2.0", "id": id, "error": object{"code": code, "message": message}}
}

func (s *server) handle(ctx context.Context, raw []byte) object {
	var req request
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return rpcError(nil, -32700, "Parse error")
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.Version != "2.0" || req.Method == "" {
		return rpcError(nil, -32600, "Invalid request")
	}
	if req.ID == nil {
		if req.Method == "notifications/initialized" && s.negotiated {
			s.ready = true
		}
		return nil
	}
	var num int64
	if req.ID[0] != '"' && (string(req.ID) == "null" || json.Unmarshal(req.ID, &num) != nil) {
		return rpcError(nil, -32600, "Invalid request ID")
	}
	ok := func(value any) object { return object{"jsonrpc": "2.0", "id": req.ID, "result": value} }
	fail := func(code int, msg string) object { return rpcError(req.ID, code, msg) }
	switch req.Method {
	case "ping":
		return ok(object{})
	case "initialize":
		if s.negotiated {
			return fail(-32600, "Already initialized")
		}
		var p struct {
			ProtocolVersion string                         `json:"protocolVersion"`
			Capabilities    object                         `json:"capabilities"`
			ClientInfo      struct{ Name, Version string } `json:"clientInfo"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.ProtocolVersion == "" || p.Capabilities == nil || p.ClientInfo.Name == "" || p.ClientInfo.Version == "" {
			return fail(-32602, "Invalid client capabilities")
		}
		version := protocolVersion
		if slices.Contains([]string{"2024-11-05", "2025-03-26", "2025-06-18", protocolVersion}, p.ProtocolVersion) {
			version = p.ProtocolVersion
		}
		s.negotiated = true
		return ok(object{
			"protocolVersion": version,
			"capabilities":    object{"tools": object{"listChanged": false}},
			"serverInfo":      object{"name": "hypomux-mcp", "version": serverVersion},
		})
	}
	if !s.ready {
		return fail(-32002, "Initialize the session first")
	}
	switch req.Method {
	case "tools/list":
		return ok(object{"tools": []object{
			tool("hypomux_status", "Read local aggregation state and Core rates in bytes/s. Only interpret rates when sample_valid is true. Does not start HypoMux."),
			tool("hypomux_links", "Read anonymous links from the current scan. Compare selected, online, participating and health_state. Rates in bytes/s are meaningful only when sample_valid is true. Missing fields are unknown."),
		}})
	case "tools/call":
		var p struct {
			Name      string                     `json:"name"`
			Arguments map[string]json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(req.Params, &p) != nil || len(p.Arguments) > 0 {
			return fail(-32602, "These tools take no arguments")
		}
		method := ""
		switch p.Name {
		case "hypomux_status":
			method = "status"
		case "hypomux_links":
			method = "links"
		default:
			return fail(-32602, "Unknown tool")
		}
		wait, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		data, err := s.query(wait, method)
		failed := err != nil || !json.Valid(data)
		body := string(data)
		if failed {
			body = "HypoMux is unavailable. Check that the local Agent is running and external access is enabled."
		}
		return ok(object{"content": []object{{"type": "text", "text": body}}, "isError": failed})
	default:
		return fail(-32601, "Method not found")
	}
}

func serve(ctx context.Context, in io.Reader, out io.Writer, q query) error {
	s := server{query: q}
	scan := bufio.NewScanner(in)
	scan.Buffer(make([]byte, 4096), 1024*1024)
	encode := json.NewEncoder(out)
	for scan.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if response := s.handle(ctx, scan.Bytes()); response != nil {
			if err := encode.Encode(response); err != nil {
				return err
			}
		}
	}
	return scan.Err()
}

func main() {
	if args := os.Args[1:]; len(args) != 0 {
		os.Exit(runOptions(args, os.Stdout, os.Stderr))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	cancelRead := context.AfterFunc(ctx, func() { _ = os.Stdin.Close() })
	defer cancelRead()
	if err := serve(ctx, os.Stdin, os.Stdout, readAgent); err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "HypoMux MCP stream closed:", err)
		os.Exit(1)
	}
}

func runOptions(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 {
		switch args[0] {
		case "--help", "-h":
			fmt.Fprintln(stdout, "usage: hypomux-mcp [--help | --version]\nRun with no arguments for read-only MCP over stdio.")
			return 0
		case "--version":
			fmt.Fprintln(stdout, "hypomux-mcp", serverVersion)
			return 0
		}
	}
	fmt.Fprintln(stderr, "invalid MCP arguments; see hypomux-mcp --help")
	return 2
}
