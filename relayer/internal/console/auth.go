package console

// Sign-in: one token from a private file, then a session in memory. Cookies are not bound to a port, so the CSRF
// token and the Origin check, not the cookie, keep another local server's pages out.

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
	// maxFailures logins may fail within failureWindow; then every try waits.
	maxFailures   = 5
	failureWindow = time.Minute
	minToken      = 64 // characters
)

type session struct {
	csrf    string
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

var errLimited = errors.New("too many failed sign-ins: wait a minute")

// signIn opens a session for the token, "" when it is not the right one. The tries are one at a time, so that the
// limit holds for those that arrive together.
func (s *Server) signIn(token string) (id string, err error) {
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
	if len(s.failures) >= maxFailures {
		return "", errLimited
	}
	want, err := s.currentToken()
	if err != nil {
		return "", err
	}
	got := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		s.failures = append(s.failures, now)
		return "", nil
	}
	if id, err = random(); err != nil {
		return "", err
	}
	csrf, err := random()
	if err != nil {
		return "", err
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
	s.sessions[sha256.Sum256([]byte(id))] = &session{csrf: csrf, token: want, created: now, plans: map[string]planned{}}
	return id, nil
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
