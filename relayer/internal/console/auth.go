package console

// Sign-in: one token from a private file, then a session in memory. A cookie is not bound to a port: any other service
// the operator's browser opens on 127.0.0.1 receives it, and whoever has it may read the pages. So the cookie alone
// changes nothing. Each sign-in also gives the tab that made it a secret, which console.js keeps in its memory
// alone (no storage of the browser: a document that another program serves on the port finds none). After the sign-in the secret is never sent again: the tab signs its
// requests with it and the console its answers (csrf.go). It is in no page, address, cookie or log.

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"
)

const (
	sessionLife = 12 * time.Hour
	maxSessions = 8
	// maxSecrets are the tabs of one session that can change something; a further one ends the oldest.
	maxSecrets = 16
	// maxFailures wrong tokens are answered 401 within failureWindow, then 429; the right one is always taken, so that
	// no other program can keep the operator out.
	maxFailures   = 5
	failureWindow = time.Minute
	minToken      = 64 // characters
)

type session struct {
	tabs    []*tabSecret      // the oldest first
	token   [sha256.Size]byte // of the token that opened it
	created time.Time
	plans   map[string]planned
}

// readToken is the hash of the token of path: a regular file of the running user that no other may read.
func readToken(path string) (sum [sha256.Size]byte, err error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return sum, fmt.Errorf("console: the token file: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return sum, fmt.Errorf("console: the token file: %w", err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || !ok || int(st.Uid) != os.Getuid() {
		return sum, fmt.Errorf("console: the token file %s must be a file of mode 0600 of the running user", path)
	}
	text, err := io.ReadAll(io.LimitReader(f, 256))
	if err != nil {
		return sum, fmt.Errorf("console: the token file: %w", err)
	}
	token := strings.TrimSpace(string(text))
	if len(token) < minToken {
		return sum, fmt.Errorf("console: the token file %s holds less than %d characters", path, minToken)
	}
	return sha256.Sum256([]byte(token)), nil
}

func random() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("console: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

// cookieName has the port: two consoles reached on one machine keep their sessions apart.
func cookieName(r *http.Request) string {
	_, port, err := net.SplitHostPort(r.Host)
	if err != nil {
		port = "0"
	}
	return "console_" + port
}

// tabSecret is the secret of one tab that signed in.
type tabSecret struct {
	key    []byte
	used   time.Time       // of its sign-in or its last request
	nonces map[string]bool // of its requests, so that none is taken twice
}

var errLimited = errors.New("too many failed sign-ins: wait a minute")

// signedIn is what a sign-in gave: id of a new session for the cookie, secret for the tab when it asked for one.
type signedIn struct{ id, secret string }

// signIn takes the token. With the right one it opens a session, or keeps the one of held when that still counts, and
// gives the tab a secret when tab is set; a wrong one gives nothing. The tries are one at a time, so that the
// limit holds for those that arrive together.
func (s *Server) signIn(token string, held *session, tab bool) (out signedIn, ok bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clk.Now()
	recent := s.failures[:0]
	for _, t := range s.failures {
		if now.Sub(t).Abs() < failureWindow {
			recent = append(recent, t)
		}
	}
	s.failures = recent
	want, err := s.currentToken()
	if err != nil {
		return out, false, err
	}
	got := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		if len(s.failures) >= maxFailures {
			return out, false, errLimited
		}
		s.failures = append(s.failures, now)
		return out, false, nil
	}
	x := held
	// one that the change of the token file has just ended is not kept
	if !tab || x == nil || x.token != want {
		if x, out.id, err = s.open(want, now); err != nil {
			return signedIn{}, false, err
		}
	}
	if tab {
		if out.secret, err = random(); err != nil {
			return signedIn{}, false, err
		}
		if len(x.tabs) >= maxSecrets {
			x.tabs = x.tabs[1:]
		}
		x.tabs = append(x.tabs, &tabSecret{key: []byte(out.secret), used: now, nonces: map[string]bool{}})
	}
	return out, true, nil
}

// open adds a session; under mu.
func (s *Server) open(token [sha256.Size]byte, now time.Time) (*session, string, error) {
	id, err := random()
	if err != nil {
		return nil, "", err
	}
	if len(s.sessions) >= maxSessions {
		var oldest [sha256.Size]byte
		var when time.Time
		for k, x := range s.sessions {
			if when.IsZero() || x.created.Before(when) {
				oldest, when = k, x.created
			}
		}
		delete(s.sessions, oldest)
	}
	x := &session{token: token, created: now, plans: map[string]planned{}}
	s.sessions[sha256.Sum256([]byte(id))] = x
	return x, id, nil
}

// currentToken reads the token file; under mu. A file that changed, or is no longer private, ends the sessions it
// opened: all of them.
func (s *Server) currentToken() ([sha256.Size]byte, error) {
	want, err := readToken(s.tokenFile)
	for k, x := range s.sessions {
		if err != nil || x.token != want {
			delete(s.sessions, k)
		}
	}
	if err != nil {
		s.Log.Error("console: nobody can sign in", "error", err)
	}
	return want, err
}

// sessionOf is the session of the request's cookie, nil when it has none that still counts.
func (s *Server) sessionOf(r *http.Request) *session {
	cookie, err := r.Cookie(cookieName(r))
	if err != nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.currentToken(); err != nil {
		return nil
	}
	key := sha256.Sum256([]byte(cookie.Value))
	x := s.sessions[key]
	if x == nil {
		return nil
	}
	if age := s.clk.Now().Sub(x.created); age >= sessionLife || age < -failureWindow {
		delete(s.sessions, key)
		return nil
	}
	return x
}

func (s *Server) signOut(x *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, o := range s.sessions {
		if o == x {
			delete(s.sessions, k)
		}
	}
}
