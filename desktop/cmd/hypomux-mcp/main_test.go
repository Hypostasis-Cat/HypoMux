package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

const handshake = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","clientInfo":{"name":"test","version":"1"},"capabilities":{}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
`

func TestOptionsDoNotOpenStdioSession(t *testing.T) {
	for _, tc := range []struct {
		args []string
		code int
		text string
	}{
		{[]string{"--help"}, 0, "usage:"},
		{[]string{"--version"}, 0, serverVersion},
		{[]string{"--json"}, 2, "invalid MCP arguments"},
	} {
		var out, stderr bytes.Buffer
		code := runOptions(tc.args, &out, &stderr)
		if code != tc.code || !strings.Contains(out.String()+stderr.String(), tc.text) ||
			(code == 0 && stderr.Len() != 0) || (code != 0 && out.Len() != 0) {
			t.Fatal(code, out.String(), stderr.String())
		}
	}
}

func TestReadOnlySession(t *testing.T) {
	var out bytes.Buffer
	var calls []string
	input := handshake + `{"jsonrpc":"2.0","id":2,"method":"tools/list"}
{"jsonrpc":"2.0","id":"user-3","method":"tools/call","params":{"name":"hypomux_status","arguments":{}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"hypomux_links"}}
{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"network.start"}}
{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"hypomux_status","arguments":{"include_credentials":true}}}
{"jsonrpc":"2.0","id":7,"method":"ping"}
{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":4}}
`
	err := serve(context.Background(), strings.NewReader(input), &out, func(ctx context.Context, m string) (json.RawMessage, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("unbounded local call")
		}
		calls = append(calls, m)
		if m == "links" {
			return nil, errors.New("private directory")
		}
		return json.RawMessage(`{"phase":"running"}`), nil
	})
	if err != nil || !slices.Equal(calls, []string{"status", "links"}) {
		t.Fatal(err, calls)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 7 || strings.Contains(out.String(), "private directory") {
		t.Fatal(out.String())
	}
	for i, token := range []string{protocolVersion, "hypomux_links", "user-3", `"isError":true`, "-32602", "-32602", `"result":{}`} {
		if !json.Valid([]byte(lines[i])) || !strings.Contains(lines[i], token) {
			t.Fatal(lines[i])
		}
	}
}

func TestMalformedOrEarlyCallsCannotReachAgent(t *testing.T) {
	var out bytes.Buffer
	err := serve(context.Background(), strings.NewReader("oops\n"+`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"hypomux_status"}}
{"jsonrpc":"2.0","id":null,"method":"initialize"}
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}
`), &out, func(context.Context, string) (json.RawMessage, error) { t.Fatal("unexpected call"); return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"-32700", "-32002", "-32600", "-32602"} {
		if !strings.Contains(out.String(), code) {
			t.Fatal(out.String())
		}
	}
}
