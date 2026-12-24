package model

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
)

const testKey = "sk-ant-very-secret"

func fakeAPI(t *testing.T, h http.HandlerFunc) *AnthropicAPI {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &AnthropicAPI{Model: Haiku, Key: testKey, BaseURL: srv.URL}
}

func reply(stop, text string) string {
	b, _ := json.Marshal(map[string]any{
		"content":     []any{map[string]any{"type": "thinking", "thinking": ""}, map[string]any{"type": "text", "text": text}},
		"stop_reason": stop,
		"usage":       map[string]int{"input_tokens": 100, "cache_read_input_tokens": 2000, "cache_creation_input_tokens": 300, "output_tokens": 50},
	})
	return string(b)
}

func TestAPIRequestShape(t *testing.T) {
	var got struct {
		Model     string
		MaxTokens int `json:"max_tokens"`
		System    []block
		Messages  []struct {
			Role    string
			Content []block
		}
		OutputConfig struct {
			Format struct {
				Type   string
				Schema json.RawMessage
			}
		} `json:"output_config"`
	}
	m := fakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != testKey ||
			r.Header.Get("anthropic-version") != "2026-10-21" || r.Header.Get("content-type") != "application/json" {
			t.Errorf("%s %v", r.URL, r.Header)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		io.WriteString(w, reply("end_turn", `{"tool":"x"}`))
	})
	r, err := m.Complete(t.Context(), agentapi.Request{
		System: "sys", Prompt: "one" + CacheBreak + "two" + CacheBreak + "tail",
		Schema: json.RawMessage(`{"type":"object","properties":{"z":{"type":"integer","minimum":1},"a":{"type":"string"}},"required":["z","a"]}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(r.JSON) != `{"tool":"x"}` {
		t.Errorf("JSON = %s", r.JSON)
	}
	if got.Model != Haiku || got.MaxTokens == 0 || got.OutputConfig.Format.Type != "json_schema" {
		t.Errorf("request = %+v", got)
	}
	if want := `{"type":"object","properties":{"z":{"type":"integer"},"a":{"type":"string"}},"required":["z","a"],"additionalProperties":false}`; string(got.OutputConfig.Format.Schema) != want {
		t.Errorf("schema = %s\nwant     %s", got.OutputConfig.Format.Schema, want)
	}
	if len(got.System) != 1 || got.System[0].CacheControl == nil {
		t.Errorf("system = %+v", got.System)
	}
	blocks := got.Messages[0].Content
	if len(blocks) != 3 || blocks[0].CacheControl != nil || blocks[1].CacheControl == nil || blocks[2].CacheControl != nil {
		t.Errorf("only the last stable block should be a cache breakpoint: %+v", blocks)
	}
	if r.Usage.InputTokens != 2400 || r.Usage.CachedTokens != 2000 || r.Usage.OutputTokens != 50 {
		t.Errorf("usage = %+v", r.Usage)
	}
	// Haiku 5.5: (100*0.10 + 300*0.125 + 2000*0.01 + 50*0.50) / 1e6
	if d := r.Usage.EstimatedCostUSD - 92.5e-6; d > 1e-12 || d < -1e-12 {
		t.Errorf("cost = %v", r.Usage.EstimatedCostUSD)
	}
}

func TestAPIErrorsAreClassified(t *testing.T) {
	errBody := `{"type":"error","error":{"type":"x","message":"some reason"},"request_id":"req_1"}`
	tests := map[string]struct {
		status int
		header map[string]string
		body   string
		want   Kind
		after  time.Duration
	}{
		"rate limit":       {429, map[string]string{"retry-after": "7"}, errBody, RateLimited, 7 * time.Second},
		"spend cap":        {429, nil, errBody, RateLimited, 0},
		"overloaded":       {529, nil, errBody, Transient, 0},
		"server error":     {500, nil, errBody, Transient, 0},
		"told not to":      {500, map[string]string{"x-should-retry": "false"}, errBody, Permanent, 0},
		"bad key":          {401, nil, errBody, Permanent, 0},
		"bad request":      {400, nil, errBody, Permanent, 0},
		"redirect":         {307, map[string]string{"location": "http://127.0.0.1:1/"}, "", Permanent, 0},
		"cut off":          {200, nil, reply("max_tokens", `{"to`), BadReply, 0},
		"refusal":          {200, nil, reply("refusal", `no`), BadReply, 0},
		"schema failure":   {200, nil, reply("schema_enforcement_failed", ``), BadReply, 0},
		"garbage envelope": {200, nil, `<html>`, Transient, 0},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			m := fakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tt.header {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.body)
			})
			r, err := m.Complete(t.Context(), req)
			var e *Error
			if !asError(err, &e) || e.Kind != tt.want || e.RetryAfter != tt.after {
				t.Fatalf("got %+v, want %s after %s", err, tt.want, tt.after)
			}
			if strings.Contains(err.Error(), testKey) {
				t.Error("the key leaked into an error")
			}
			if tt.want == BadReply && r.Usage.OutputTokens != 50 {
				t.Error("a billed reply must still report its usage")
			}
		})
	}
}

func TestAPIKeyNeverPrints(t *testing.T) {
	m := &AnthropicAPI{Model: Haiku, Key: testKey}
	for _, s := range []string{sprint("%v", m), sprint("%+v", m), sprint("%#v", m), sprint("%+v", *m)} {
		if strings.Contains(s, testKey) {
			t.Errorf("key printed: %s", s)
		}
	}
}

func TestAPIWithoutKeyIsPermanent(t *testing.T) {
	if _, err := (&AnthropicAPI{Model: Haiku}).Complete(t.Context(), req); KindOf(err) != Permanent {
		t.Fatalf("got %v", err)
	}
}
