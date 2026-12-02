package web

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"mime"
	"net/http"
	"net/url"
)

// TokenHeader carries the page's token on every request that changes
// something.
const TokenHeader = "X-Ox-Token"

// csrf is this server's token: random, made once per start, and readable
// only by a page this server served (the page's <meta name="ox-token">).
func (s *Server) csrf() string {
	s.tokenOnce.Do(func() {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			panic(fmt.Sprintf("ox serve: no randomness for the page token: %v", err))
		}
		s.token = hex.EncodeToString(b)
	})
	return s.token
}

// mutating guards a handler that changes something. The request must come
// from a page this server served: a POST, same origin, on loopback unless
// --allow-remote, carrying the page's token, as JSON (a plain form post from
// another site can't send that). Anything else gets a 403 or 415.
func (s *Server) mutating(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		if !s.sameOrigin(r) {
			http.Error(w, "this comes from the home page only", http.StatusForbidden)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get(TokenHeader)), []byte(s.csrf())) != 1 {
			http.Error(w, "missing or stale token: reload the page", http.StatusForbidden)
			return
		}
		if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
			http.Error(w, "send JSON", http.StatusUnsupportedMediaType)
			return
		}
		h(w, r)
	}
}

// sameOrigin says whether a request comes from a page this server served:
// its Origin is this host over http, on loopback unless remote is allowed,
// and the browser, when it says, calls it same-origin.
func (s *Server) sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	u, err := url.Parse(o)
	if o == "" || err != nil || u.Scheme != "http" || u.Host != r.Host || (u.Path != "" && u.Path != "/") {
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	return s.AllowRemote || loopbackHost(u.Host)
}
