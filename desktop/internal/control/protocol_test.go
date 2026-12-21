package control

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestFraming(t *testing.T) {
	for _, n := range []int{8, MaxFrame - 1, MaxFrame + 1, MaxFrame * 3} {
		r, _ := NewRequest("import", strings.Repeat("x", n))
		var wire bytes.Buffer
		if err := WriteMessage(&wire, r); err != nil {
			t.Fatal(err)
		}
		var got Request
		if err := ReadMessage(&wire, &got); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Params[0], r.Params[0]) || got.ID != r.ID || wire.Len() != 0 {
			t.Fatal("message corruption")
		}
	}
	for _, n := range []uint32{0, MaxFrame + 1, ^uint32(0)} {
		buf := bytes.NewReader(binary.LittleEndian.AppendUint32(nil, n))
		if err := ReadMessage(buf, &Request{}); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("length %d: %v", n, err)
		}
	}
}

func TestLocalEnvelopeRejectsAmbiguousFieldsAndMixedFragments(t *testing.T) {
	invalid := []string{
		`{"id":"a","version":1,"method":"hello","method":"network.stop"}`,
		`{"id":"a","version":1,"method":"hello","ID":"b"}`,
		`{"id":"a","version":1,"method":"hello","params":null}`,
		`{"id":"a","version":1,"method":"network.stop","agent_id":null}`,
		`{"_chunk":"e30=","more":null}`,
		`{"_chunk":[123,125],"more":false}`,
		`{"id":"a","version":1,"method":"hello","role":"desktop"}`,
		`{"id":"a","version":1,"method":"hello","more":true}`,
		`{"id":"a","version":1,"method":"hello","params":[` + strings.Repeat("1,", 16) + "1]}",
		`{"id":"a","version":1,"method":"hello"} {}`,
		"{\"id\":\"\xff\",\"version\":1,\"method\":\"hello\"}",
	}
	for i, body := range invalid {
		for _, chunked := range []bool{false, true} {
			var wire bytes.Buffer
			payload := []byte(body)
			if chunked {
				payload, _ = json.Marshal(fragment{Bytes: payload})
			}
			if err := writeFrame(&wire, payload); err != nil {
				t.Fatal(err)
			}
			if err := ReadMessage(&wire, &Request{}); err == nil {
				t.Errorf("case %d chunked=%t accepted invalid envelope", i, chunked)
			}
		}
	}
	// Large valid responses can carry arbitrary application-specific fields.
	response := Response{Version: 1, ID: "a", AgentID: "b"}
	response.Result, _ = json.Marshal(map[string]string{"_chunk": strings.Repeat("x", MaxFrame+1)})
	var wire bytes.Buffer
	if err := WriteMessage(&wire, response); err != nil {
		t.Fatal(err)
	}
	var got Response
	if err := ReadMessage(&wire, &got); err != nil || !bytes.Equal(got.Result, response.Result) {
		t.Fatal("lost a valid chunked response", err)
	}
}
