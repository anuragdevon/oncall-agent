package shop

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"math/rand/v2"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

// cardnetMode is the provider's current condition, set by the supervisor.
type cardnetMode struct {
	ExtraMs  int `json:"extra_ms"`
	ErrorPct int `json:"error_pct"`
}

var plainAmount = regexp.MustCompile(`^\d+\.\d\d$`)

// newCardnet stands in for the card provider. It belongs to someone else, so the shop's operators
// (and every snapshot) see it only through what payments records about its calls.
func newCardnet(s *service) error {
	var mode atomic.Pointer[cardnetMode]
	mode.Store(&cardnetMode{})
	s.admin.HandleFunc("POST /mode", func(w http.ResponseWriter, r *http.Request) {
		var m cardnetMode
		if json.NewDecoder(r.Body).Decode(&m) == nil {
			mode.Store(&m)
		}
	})
	secret := []byte(s.get("signing_secret"))
	s.handle("POST /v2/charges", func(r *http.Request) (int, any) {
		m := *mode.Load()
		// Log-normal: about 110 ms in the middle, 230 ms at the 99th percentile.
		wait := time.Duration(110*math.Exp(rand.NormFloat64()*0.3)) * time.Millisecond
		if m.ExtraMs > 0 {
			wait += time.Duration(float64(m.ExtraMs)*(0.6+0.8*rand.Float64())) * time.Millisecond
		}
		if _, err := checkToken(secret, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), time.Now()); err != nil {
			time.Sleep(15 * time.Millisecond)
			return 401, map[string]string{"error": "invalid_token"}
		}
		time.Sleep(wait)
		if rand.IntN(100) < m.ErrorPct {
			return 503, map[string]string{"error": "service_unavailable", "message": "acquirer link degraded"}
		}
		var in struct{ Amount string }
		json.NewDecoder(r.Body).Decode(&in)
		if !plainAmount.MatchString(in.Amount) {
			return 400, map[string]string{"error": "invalid_request", "field": "amount"}
		}
		if rand.IntN(100) < 3 {
			return 402, map[string]string{"error": "card_declined"}
		}
		return 201, map[string]string{"status": "captured"}
	})
	return nil
}

type claims struct {
	KeyID   string    `json:"kid"`
	Expires time.Time `json:"exp"`
}

// mintToken signs claims the way the provider's key service would.
func mintToken(secret []byte, c claims) string {
	b, _ := json.Marshal(c)
	body := base64.RawURLEncoding.EncodeToString(b)
	return body + "." + base64.RawURLEncoding.EncodeToString(sign(secret, body))
}

func checkToken(secret []byte, token string, now time.Time) (claims, error) {
	body, sig, _ := strings.Cut(token, ".")
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(got, sign(secret, body)) {
		return claims{}, errors.New("bad signature")
	}
	c, err := readClaims(token)
	if err != nil {
		return c, err
	}
	if !now.Before(c.Expires) {
		return c, errors.New("token expired")
	}
	return c, nil
}

func readClaims(token string) (c claims, err error) {
	body, _, _ := strings.Cut(token, ".")
	b, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(b, &c)
}

func sign(secret []byte, body string) []byte {
	h := hmac.New(sha256.New, secret)
	h.Write([]byte(body))
	return h.Sum(nil)
}
