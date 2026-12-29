package control

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// SecretFile is the name, in the key directory, of the secret every request carries. The key directory is the one the
// contract executor, third-party code under the same user, must never see.
const SecretFile = "ctl.secret"

const (
	maxBody      = 1 << 20
	secretBytes  = 32
	bearer       = "Bearer "
	closeTimeout = 5 * time.Second
)

// readSecret reads the secret of path: a regular file of the running user that no other may read.
func readSecret(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", fmt.Errorf("control: the secret file: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("control: the secret file: %w", err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || !ok || int(st.Uid) != os.Getuid() {
		return "", fmt.Errorf("control: the secret file %s must be a file of mode 0600 of the running user", path)
	}
	text, err := io.ReadAll(io.LimitReader(f, 256))
	if err != nil {
		return "", fmt.Errorf("control: the secret file: %w", err)
	}
	secret := strings.TrimSpace(string(text))
	if len(secret) < 2*secretBytes {
		return "", fmt.Errorf("control: the secret file %s holds less than %d characters", path, 2*secretBytes)
	}
	return secret, nil
}

// MakeSecret makes the secret file of a key directory unless there is one: for a key directory the relayer cannot
// write.
func MakeSecret(path string) error { return makeSecret(path) }

// makeSecret writes a new secret to path unless there is one.
func makeSecret(path string) error {
	var raw [secretBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Errorf("control: %w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("control: cannot make the secret file (make it by hand: openssl rand -hex 32, mode 0600): %w",
			err)
	}
	_, err = f.WriteString(hex.EncodeToString(raw[:]) + "\n")
	if err = errors.Join(err, f.Close()); err != nil {
		os.Remove(path)
		return fmt.Errorf("control: the secret file: %w", err)
	}
	return nil
}

// Server serves an API on a Unix socket.
type Server struct {
	api      API
	secret   string
	listener net.Listener
	// under is held for reading by each request under way: Serve takes it for writing before it returns.
	under sync.RWMutex
}

// peers accepts only the connections of one user.
type peers struct {
	*net.UnixListener
	uid int
}

func (l peers) Accept() (net.Conn, error) {
	for {
		c, err := l.AcceptUnix()
		if err != nil {
			return nil, err
		}
		if peerIs(c, l.uid) {
			return c, nil
		}
		c.Close()
	}
}

// NewServer listens on the socket path, in a directory of mode 0700 that it makes, for the user uid who holds the
// secret of secretFile, which it makes if there is none.
func NewServer(path string, api API, uid int, secretFile string) (*Server, error) {
	if err := makeSecret(secretFile); err != nil {
		return nil, err
	}
	secret, err := readSecret(secretFile)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("control: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("control: %w", err)
	}
	// a socket left by a process that ended; anything else at the path stays, and Listen fails
	if info, err := os.Lstat(path); err == nil && info.Mode()&fs.ModeSocket != 0 {
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			c.Close()
			return nil, fmt.Errorf("control: another process serves %s", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("control: %w", err)
		}
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("control: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, fmt.Errorf("control: %w", err)
	}
	return &Server{api: api, secret: secret, listener: peers{l, uid}}, nil
}

// Serve answers until ctx ends, then closes the socket. It returns only when no request is under way any more: its
// caller closes the relayer next, and an execute must not go on with a relayer that is closing.
func (s *Server) Serve(ctx context.Context) error {
	srv := &http.Server{Handler: s.handler(), ReadHeaderTimeout: closeTimeout, ReadTimeout: time.Minute,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	shut := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(shut)
		c, cancel := context.WithTimeout(context.Background(), closeTimeout)
		defer cancel()
		if err := srv.Shutdown(c); err != nil {
			srv.Close()
		}
	})
	err := srv.Serve(s.listener)
	if !stop() {
		// http.Server.Serve returns as the shutdown begins, and Shutdown gives up after closeTimeout: the requests
		// under way end before this does. An execute runs to its end, as what was confirmed is not left half done.
		<-shut
		s.under.Lock()
		s.under.Unlock() //nolint:staticcheck // the lock is only waited for
	}
	if !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("control: %w", err)
	}
	return nil
}

type prepareRequest struct{ Op Op }

type executeRequest struct {
	PlanID    string
	WalletSig []byte
}

type errorAnswer struct{ Error string }

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	answer := func(w http.ResponseWriter, v any, err error) {
		status := http.StatusOK
		if err != nil {
			status, v = http.StatusUnprocessableEntity, errorAnswer{err.Error()}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v) //nolint:errcheck // a client that left
	}
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		v, err := s.api.Status(r.Context())
		answer(w, v, err)
	})
	mux.HandleFunc("GET /v1/pending", func(w http.ResponseWriter, r *http.Request) {
		v, err := s.api.Pending(r.Context())
		answer(w, v, err)
	})
	mux.HandleFunc("GET /v1/alignment", func(w http.ResponseWriter, r *http.Request) {
		v, err := s.api.Alignment(r.Context())
		answer(w, v, err)
	})
	mux.HandleFunc("GET /v1/incidents", func(w http.ResponseWriter, r *http.Request) {
		v, err := s.api.Incidents(r.Context())
		answer(w, v, err)
	})
	mux.HandleFunc("GET /v1/links", func(w http.ResponseWriter, r *http.Request) {
		v, err := s.api.Links(r.Context(), r.URL.Query().Get("target"))
		answer(w, v, err)
	})
	mux.HandleFunc("POST /v1/prepare", func(w http.ResponseWriter, r *http.Request) {
		var in prepareRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			answer(w, nil, errors.New("control: not a request of at most 1 MiB"))
			return
		}
		v, err := s.api.Prepare(r.Context(), in.Op)
		answer(w, v, err)
	})
	mux.HandleFunc("POST /v1/execute", func(w http.ResponseWriter, r *http.Request) {
		var in executeRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			answer(w, nil, errors.New("control: not a request of at most 1 MiB"))
			return
		}
		// what was confirmed runs to its end although the client goes away
		v, err := s.api.Execute(context.WithoutCancel(r.Context()), in.PlanID, in.WalletSig)
		answer(w, v, err)
	})
	want := []byte(bearer + s.secret)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		s.under.RLock()
		defer s.under.RUnlock()
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		mux.ServeHTTP(w, r)
	})
}
