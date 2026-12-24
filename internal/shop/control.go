package shop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/incident"
)

type fixRequest struct {
	Key string       `json:"key"`
	Fix incident.Fix `json:"fix"`
}

type healthReply struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

type appliedReply struct {
	Applied bool `json:"applied"`
}

// Handler exposes a stack to Client: POST /fix, GET /applied, GET /health, GET /snapshot.
// It has no authentication, so serve it on a loopback address only.
func (s *Stack) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /fix", func(w http.ResponseWriter, r *http.Request) {
		var in fixRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// A fix that has begun is finished even if the caller dies: that is what the key is for.
		if err := s.Apply(context.WithoutCancel(r.Context()), in.Key, in.Fix); err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		writeBody(w, 200, appliedReply{true})
	})
	mux.HandleFunc("GET /applied", func(w http.ResponseWriter, r *http.Request) {
		writeBody(w, 200, appliedReply{s.Applied(r.URL.Query().Get("key"))})
	})
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		ok, why := s.Healthy(r.Context())
		writeBody(w, 200, healthReply{ok, why})
	})
	mux.HandleFunc("GET /snapshot", func(w http.ResponseWriter, _ *http.Request) {
		snap, err := s.Snapshot()
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		writeBody(w, 200, snap)
	})
	return mux
}

// Client controls a shop that runs in another process.
type Client struct {
	base string
	http *http.Client
}

// Dial returns a client for `shop run -addr`; addr is "127.0.0.1:7341" or a URL.
func Dial(addr string) *Client {
	if !strings.Contains(addr, "://") {
		addr = "http://" + addr
	}
	return &Client{strings.TrimRight(addr, "/"), &http.Client{Timeout: 40 * time.Second}}
}

func (c *Client) Apply(ctx context.Context, key string, f incident.Fix) error {
	return c.do(ctx, "POST", "/fix", fixRequest{key, f}, nil)
}

// Applied is false when the shop can't be reached; use CheckApplied to tell the two apart.
func (c *Client) Applied(key string) bool {
	ok, _ := c.CheckApplied(context.Background(), key)
	return ok
}

func (c *Client) CheckApplied(ctx context.Context, key string) (bool, error) {
	var out appliedReply
	err := c.do(ctx, "GET", "/applied?key="+url.QueryEscape(key), nil, &out)
	return out.Applied, err
}

func (c *Client) Healthy(ctx context.Context) (bool, string) {
	var out healthReply
	if err := c.do(ctx, "GET", "/health", nil, &out); err != nil {
		return false, err.Error()
	}
	return out.OK, out.Detail
}

func (c *Client) WaitHealthy(ctx context.Context) error { return waitHealthy(ctx, c) }

func (c *Client) Snapshot(ctx context.Context) (*incident.Snapshot, error) {
	var out incident.Snapshot
	if err := c.do(ctx, "GET", "/snapshot", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	r, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	resp, err := c.http.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return errors.New(strings.TrimSpace(fmt.Sprintf("%s: %s", resp.Status, msg)))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
