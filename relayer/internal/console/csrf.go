package console

// What keeps another site's page from making this relayer do anything: the Origin of every POST is this console's
// own, and every change carries a secret of its session that only a tab which signed in has.

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
)

// sameOrigin says whether a POST comes from a page of this console. The Host is one of the loopback's, checked
// before, so the Origin must be it: a page of another port or of another site has another one.
func sameOrigin(r *http.Request) bool {
	origin := r.Header.Values("Origin")
	if len(origin) != 1 || origin[0] != "http://"+r.Host {
		return false
	}
	site := r.Header.Get("Sec-Fetch-Site")
	return site == "" || site == "same-origin"
}

// secretHeader carries the tab's secret.
const secretHeader = "X-Console-Secret"

// hasSecret says whether the request carries a secret of x.
func (s *Server) hasSecret(x *session, r *http.Request) bool {
	got := sha256.Sum256([]byte(r.Header.Get(secretHeader)))
	s.mu.Lock()
	defer s.mu.Unlock()
	found := 0
	for _, want := range x.secrets {
		found |= subtle.ConstantTimeCompare(got[:], want[:])
	}
	return found == 1
}
