package model

import "testing"

func TestPortableSchema(t *testing.T) {
	tests := map[string]struct{ in, want string }{
		"keeps property order and closes objects": {
			`{"type":"object","properties":{"b":{"type":"string"},"a":{"type":"object","properties":{}}}}`,
			`{"type":"object","properties":{"b":{"type":"string"},"a":{"type":"object","properties":{},"additionalProperties":false}},"additionalProperties":false}`},
		"drops what the API refuses": {
			`{"$schema":"x","type":"array","minItems":3,"maxItems":9,"items":{"type":"number","minimum":0,"maximum":1}}`,
			`{"type":"array","items":{"type":"number"}}`},
		"keeps minItems of one": {`{"type":"array","minItems":1}`, `{"type":"array","minItems":1}`},
		"oneOf becomes anyOf":   {`{"oneOf":[{"type":"string","minLength":1},{"type":"null"}]}`, `{"anyOf":[{"type":"string"},{"type":"null"}]}`},
		"a property may be called minimum": {
			`{"type":"object","properties":{"minimum":{"type":"string"}},"additionalProperties":true}`,
			`{"type":"object","properties":{"minimum":{"type":"string"}},"additionalProperties":false}`},
		"nullable object": {`{"type":["object","null"],"properties":{}}`, `{"type":["object","null"],"properties":{},"additionalProperties":false}`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := portableSchema([]byte(tt.in))
			if err != nil || string(got) != tt.want {
				t.Errorf("got  %s, %v\nwant %s", got, err, tt.want)
			}
		})
	}
	if _, err := portableSchema([]byte(`{"type":`)); err == nil {
		t.Error("broken schema accepted")
	}
}
