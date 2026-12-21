package control

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"unicode/utf8"
)

var errEnvelope = errors.New("无效或有歧义的本地控制消息")

// Read the envelope once. A frame is either a fragment or an application
// message, never both. Application payloads remain raw until their own
// method validates them. Count parameters before allocating the next one.
func decodeEnvelope(data []byte, dst any) (*fragment, error) {
	if !utf8.Valid(data) {
		return nil, errEnvelope
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return nil, errEnvelope
	}
	var req Request
	var resp Response
	var part fragment
	var more *bool
	_, isRequest := dst.(*Request)
	seen := make(map[string]bool)
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || seen[name] {
			return nil, errEnvelope
		}
		seen[name] = true
		var target any
		switch name {
		case "_chunk":
			// Decode only the base64 string form. Decoding directly to []byte
			// would also accept arbitrary JSON arrays of numbers.
			var encoded string
			if d.Decode(&encoded) != nil {
				return nil, errEnvelope
			}
			part.Bytes, err = base64.StdEncoding.Strict().DecodeString(encoded)
			if err != nil {
				return nil, errEnvelope
			}
			continue
		case "more":
			target = &more
		case "version":
			target = &req.Version
		case "id":
			target = &req.ID
		case "agent_id":
			target = &req.AgentID
		case "method":
			if !isRequest {
				return nil, errEnvelope
			}
			target = &req.Method
		case "params":
			if !isRequest {
				return nil, errEnvelope
			}
			if token, err := d.Token(); err != nil || token != json.Delim('[') {
				return nil, errEnvelope
			}
			for d.More() {
				var value json.RawMessage
				if len(req.Params) == maxParams || d.Decode(&value) != nil {
					return nil, errEnvelope
				}
				req.Params = append(req.Params, value)
			}
			if token, err := d.Token(); err != nil || token != json.Delim(']') {
				return nil, errEnvelope
			}
			continue
		case "result":
			if isRequest {
				return nil, errEnvelope
			}
			target = &resp.Result
		case "error":
			if isRequest {
				return nil, errEnvelope
			}
			target = &resp.Error
		default:
			return nil, errEnvelope
		}
		if err := d.Decode(target); err != nil {
			return nil, errEnvelope
		}
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') || len(bytes.TrimSpace(data[d.InputOffset():])) != 0 {
		return nil, errEnvelope
	}
	if seen["_chunk"] || seen["more"] {
		if len(seen) != 2 || more == nil || len(part.Bytes) == 0 {
			return nil, errEnvelope
		}
		part.More = *more
		return &part, nil
	}
	switch out := dst.(type) {
	case *Request:
		if seen["agent_id"] && req.AgentID == "" {
			return nil, errEnvelope
		}
		*out = req
	case *Response:
		if seen["result"] == seen["error"] || (seen["error"] && resp.Error == nil) {
			return nil, errEnvelope
		}
		resp.ID, resp.AgentID, resp.Version = req.ID, req.AgentID, req.Version
		*out = resp
	default:
		return nil, errEnvelope
	}
	return nil, nil
}
