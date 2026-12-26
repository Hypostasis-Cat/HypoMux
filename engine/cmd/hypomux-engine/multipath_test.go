package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestMultipathRejectsArgumentsAndUnknownFields(t *testing.T) {
	for _, args := range [][]string{{"multipath", "--plan", "secret"}, {"multipath"}} {
		var out, diag bytes.Buffer
		code := run(args, strings.NewReader(`{"secret":"invalid"}`+"\n"), &out, &diag)
		if code == 0 || diag.Len() != 0 || out.String() != `{"state":"error","error":"invalid_request"}`+"\n" {
			t.Fatal("expected one sanitized multipath error")
		}
	}
}
