package web

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
)

// TokenHeader carries the page's token on every request that changes
// something.
const TokenHeader = "X-Ox-Token"

// newToken is the per-start secret the pages carry in <meta name="ox-token">.
// A page on another site can't read it, so it can't send it.
func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// mutating guards a handler that changes something: POST only, sent by one
// of ox serve's own pages. The request's Origin must name this host (a
// browser always sends it on a POST, and a page can't forge it), and it
// must carry the page's token. The loopback Host check runs before this,
// in guard.
func (s *Server) mutating(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "http://"+r.Host && origin != "https://"+r.Host {
			http.Error(w, "ox serve takes changes only from its own pages", http.StatusForbidden)
			return
		}
		got := r.Header.Get(TokenHeader)
		if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) != 1 {
			http.Error(w, "this page is out of date: reload it", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}
