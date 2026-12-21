package jsonobject

import "testing"

func TestFieldsRejectsAmbiguousOrMalformedObjects(t *testing.T) {
	for _, raw := range []string{
		"", "null", "[{}]", "{", `{"a":false,}`, `{"a":true`, `{"a":true,"a":false}`,
		`{"A":true,"a":false}`, `{"socks_port":1,"socKs_port":2}`, `{"ſtrict":false,"strict":true}`, `{"a":true,"\u0061":false}`, `{"a":null} []`, `{}x`, "{\"name\":\"\xff\"}",
	} {
		if _, err := Fields([]byte(raw)); err == nil {
			t.Errorf("accepted %q", raw)
		}
		if _, err := FoldedFields([]byte(raw)); err == nil {
			t.Errorf("folded accepted %q", raw)
		}
	}
	fields, err := Fields([]byte(` {"enabled":false,"missing":null,"nested":[{}, 42]} `))
	if err != nil || string(fields["enabled"]) != "false" || string(fields["missing"]) != "null" || string(fields["nested"]) != "[{}, 42]" {
		t.Fatal(fields, err)
	}
}

func TestSchemaNamesAndExactNames(t *testing.T) {
	data := []byte(`{"VerSion":3,"socKs_port":1,"ſtrict":false}`)
	a, err := Fields(data)
	if err != nil || a["VerSion"] == nil || a["version"] != nil {
		t.Fatal(a, err)
	}
	b, err := FoldedFields(data)
	if err != nil || b["VerSion"] != nil || string(b["version"]) != "3" || string(b["strict"]) != "false" || string(b["socks_port"]) != "1" {
		t.Fatal(b, err)
	}
}
