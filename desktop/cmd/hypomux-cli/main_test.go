package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestCommandSurface(t *testing.T) {
	for cmd, want := range map[string]string{
		"start --wait": "network.start", "stop --json": "network.stop",
		"traffic watch": "status", "adapters list": "links", "capabilities": "hello",
		"scheduling set --strategy latency-first --dry-run": "scheduling.set", "operation get abc --wait": "operation.get",
	} {
		o, err := parse(strings.Fields(cmd))
		if err != nil || o.method != want {
			t.Fatal(cmd, o, err)
		}
		if o.dry && o.task {
			t.Fatal("dry run accepted as task")
		}
	}
	for _, bad := range []string{"start --yes", "stop --dry-run", "agent quit", "start --timeout -1s", "start --mode tun", "scheduling set", "config.get"} {
		if _, err := parse(strings.Fields(bad)); err == nil {
			t.Fatal("unsupported command accepted", bad)
		}
	}
}

func TestScriptErrorsAreUnpollutedJSON(t *testing.T) {
	var out, logs bytes.Buffer
	if code := run(context.Background(), []string{"start", "--yes", "--json"}, &out, &logs); code != 2 {
		t.Fatal(code)
	}
	if !json.Valid(out.Bytes()) || !strings.Contains(out.String(), `"code":"invalid"`) || logs.Len() != 0 {
		t.Fatal(out.String(), logs.String())
	}
}
