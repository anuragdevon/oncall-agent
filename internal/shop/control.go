package shop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/incident"
)

type fixRequest struct {
	Key  string        `json:"key"`
	Fix  incident.Fix  `json:"fix"`
	Plan incident.Plan `json:"plan"`
}

type healthReply struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

type appliedReply struct {
	Applied bool `json:"applied"`
}

// Handler exposes a stack to Client: POST /fix, GET /plan, GET /applied, GET /health, GET /snapshot.
//
// It has no password, so it guards against the one untrusted party that can reach a loopback port:
// a web page in the user's browser. The Host header must be the loopback address being served, which
// stops DNS rebinding, and cross-origin writes are refused. Serve it on a listener from ListenLoopback.
func (s *Stack) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /fix", func(w http.ResponseWriter, r *http.Request) {
		if t, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || t != "application/json" {
			http.Error(w, "send application/json", http.StatusUnsupportedMediaType)
			return
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxFixBody))
		if err != nil {
			code := http.StatusBadRequest
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				code = http.StatusRequestEntityTooLarge
			}
			http.Error(w, err.Error(), code)
			return
		}
		var in fixRequest
		if err := json.Unmarshal(b, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// A fix that has begun is finished even if the caller dies: that is what the key is for.
		if err := s.Apply(context.WithoutCancel(r.Context()), in.Key, in.Fix, in.Plan); err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		writeBody(w, 200, appliedReply{true})
	})
	mux.HandleFunc("GET /applied", func(w http.ResponseWriter, r *http.Request) {
		done, err := s.Applied(r.Context(), r.URL.Query().Get("key"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		writeBody(w, 200, appliedReply{done})
	})
	mux.HandleFunc("GET /plan", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		p, err := s.Plan(r.Context(), incident.Fix{Kind: incident.FixKind(q.Get("kind")), Service: q.Get("service"), Key: q.Get("key"), Value: q.Get("value")})
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		writeBody(w, 200, p)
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
	return localOnly(http.NewCrossOriginProtection().Handler(mux))
}

const maxFixBody = 16 << 10

// localOnly refuses requests that did not arrive on a loopback address, or whose Host header is
// anything but that address and port. A rebound DNS name still sends its own name as the Host.
func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
		if !ok || !served.IP.IsLoopback() || r.Host != served.String() {
			http.Error(w, "this API answers only on its own loopback address", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ListenLoopback listens on addr, which must be a loopback IP and port such as 127.0.0.1:7341.
func ListenLoopback(addr string) (net.Listener, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("shop: %q is not a loopback IP address; use one such as 127.0.0.1:7341", addr)
	}
	return net.Listen("tcp", addr)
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

func (c *Client) Plan(ctx context.Context, f incident.Fix) (incident.Plan, error) {
	var out incident.Plan
	q := url.Values{"kind": {string(f.Kind)}, "service": {f.Service}, "key": {f.Key}, "value": {f.Value}}
	err := c.do(ctx, "GET", "/plan?"+q.Encode(), nil, &out)
	return out, err
}

func (c *Client) Apply(ctx context.Context, key string, f incident.Fix, want incident.Plan) error {
	return c.do(ctx, "POST", "/fix", fixRequest{key, f, want}, nil)
}

func (c *Client) Applied(ctx context.Context, key string) (bool, error) {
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
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	r, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		r.Header.Set("Content-Type", "application/json")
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
