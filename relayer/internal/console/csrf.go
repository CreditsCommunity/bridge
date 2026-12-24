package console

// What keeps another site's page from making this relayer do anything: the Origin of every POST is this console's
// own, and every change carries the token of its session.

import (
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

func csrfMatches(x *session, got string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(x.csrf)) == 1
}
