package console

// What keeps another site's page from making this relayer do anything: the Origin of every POST is this console's
// own, and every change is signed with the secret of a tab that signed in. The secret is the key of an HMAC and is
// never sent, so a program that takes the console's port gets nothing it can use; the console signs its answers and the
// pages it is asked to prove, so that the tab does not take that program for the console.

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"
	"time"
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

const (
	nonceHeader     = "X-Console-Nonce"     // of a request: 32 hex characters, new each time
	proofHeader     = "X-Console-Proof"     // of a request, and of what the console answers
	challengeHeader = "X-Console-Challenge" // of a page that is to be proved
	// idleLife is how long a tab's secret lasts with no request.
	idleLife = 30 * time.Minute
	// maxNonces are the requests one secret signs.
	maxNonces = 4096
)

// proof is HMAC-SHA256 of the parts, one a line, under a tab's secret. The first part says what is signed, so that
// nothing signed for one use passes for another.
func proof(key []byte, parts ...string) string {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(h.Sum(nil))
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func isNonce(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 16
}

// A request that a tab of the session signed, and that is refused all the same.
const (
	refusedIdle   = "this tab has not been used for 30 minutes, or has signed too many requests: sign in again"
	refusedReplay = "this request was taken before"
)

// signer is the secret of x that signed this request, once: a nil key for none. refused says why a request that a
// tab did sign is not taken (an idle secret, which is ended, or a used nonce): the key is returned all the same, to
// sign the refusal, so that the tab knows the answer for the console's and not for another program's.
func (s *Server) signer(x *session, r *http.Request, body []byte) (key []byte, refused string) {
	nonce, got := r.Header.Get(nonceHeader), r.Header.Get(proofHeader)
	if !isNonce(nonce) {
		return nil, ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, t := range x.tabs {
		if !hmac.Equal([]byte(got), []byte(proof(t.key, "request", r.URL.Path, nonce, digest(body)))) {
			continue
		}
		now := s.clk.Now()
		if idle := now.Sub(t.used); idle >= idleLife || idle < -failureWindow || len(t.nonces) >= maxNonces {
			x.tabs = slices.Delete(x.tabs, i, i+1)
			return t.key, refusedIdle
		}
		if t.nonces[nonce] {
			return t.key, refusedReplay
		}
		t.nonces[nonce], t.used = true, now
		return t.key, ""
	}
	return nil, ""
}

// proofs signs a page for each tab of x: the tab that asked finds its own. It does not count as the tab's use.
func (s *Server) proofs(x *session, path, challenge string, page []byte) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(x.tabs))
	for i, t := range x.tabs {
		out[i] = proof(t.key, "page", path, challenge, digest(page))
	}
	return strings.Join(out, ",")
}
