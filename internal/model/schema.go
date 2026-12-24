package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
)

type member struct {
	key string
	val json.RawMessage
}

// portableSchema rewrites a JSON Schema into the subset the API's structured outputs accept.
// Unknown keywords are dropped rather than sent, because the API answers them with a 400; the
// loop checks values itself. Property order is kept, since the model writes keys in that order.
func portableSchema(raw json.RawMessage) (json.RawMessage, error) {
	if t := bytes.TrimSpace(raw); len(t) > 0 && t[0] != '{' {
		return raw, nil // true or false
	}
	in, err := members(raw)
	if err != nil {
		return nil, err
	}
	var out []member
	has := func(k string) bool { return slices.ContainsFunc(in, func(m member) bool { return m.key == k }) }
	union := has("anyOf") || has("oneOf")
	for _, m := range in {
		switch m.key {
		case "description", "title", "required", "enum", "const", "default", "pattern", "format", "$ref":
		case "type":
			if union {
				continue // not allowed beside anyOf
			}
		case "minItems":
			if v := string(m.val); v != "0" && v != "1" {
				continue
			}
		case "properties", "$defs", "definitions":
			m.val, err = eachMember(m.val, portableSchema)
		case "items":
			m.val, err = portableSchema(m.val)
		case "anyOf", "oneOf", "allOf":
			if m.key == "oneOf" {
				m.key = "anyOf"
			}
			m.val, err = eachElement(m.val, portableSchema)
		default:
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if !union && isObject(in) {
		out = append(out, member{"additionalProperties", json.RawMessage("false")})
	}
	return encode(out)
}

func isObject(schema []member) bool {
	for _, m := range schema {
		if m.key == "properties" || m.key == "type" && bytes.Contains(m.val, []byte(`"object"`)) {
			return true
		}
	}
	return false
}

func members(raw json.RawMessage) ([]member, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, fmt.Errorf("schema: want an object, got %v (%v)", t, err)
	}
	var out []member
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return nil, err
		}
		m := member{key: t.(string)}
		if err := d.Decode(&m.val); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	_, err := d.Token()
	return out, err
}

func encode(ms []member) (json.RawMessage, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range ms {
		if i > 0 {
			b.WriteByte(',')
		}
		k, err := json.Marshal(m.key)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		if err := json.Compact(&b, m.val); err != nil {
			return nil, err
		}
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func eachMember(raw json.RawMessage, f func(json.RawMessage) (json.RawMessage, error)) (json.RawMessage, error) {
	ms, err := members(raw)
	if err != nil {
		return nil, err
	}
	for i := range ms {
		if ms[i].val, err = f(ms[i].val); err != nil {
			return nil, err
		}
	}
	return encode(ms)
}

func eachElement(raw json.RawMessage, f func(json.RawMessage) (json.RawMessage, error)) (json.RawMessage, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	for i := range items {
		var err error
		if items[i], err = f(items[i]); err != nil {
			return nil, err
		}
	}
	return json.Marshal(items)
}
