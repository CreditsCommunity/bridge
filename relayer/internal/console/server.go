// Package console is the operator's web console (plan Task 41): pages over control.API, for one person on their own
// server, reached through an SSH tunnel. It has no operation of its own: every change is a plan of Prepare that the
// operator reads, confirms and then executes, once.
package console

import (
	"context"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/clock"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
)

//go:embed assets/*.html assets/console.css assets/console.js
var assets embed.FS

// The bounds that keep the console from starving the relayer: whatever asks, it holds a bounded number of
// connections, requests and operations, and reads the relayer a bounded number of times.
const (
	maxConns    = 64
	maxRequests = 32
	// maxOperations bounds the prepares and executes at once: each waits for the relayer's cycle to be free.
	maxOperations = 4
	maxBody       = 512 << 10
	maxFormBody   = 4 << 10
	maxHeader     = 16 << 10

	headerWait = 5 * time.Second
	readWait   = 30 * time.Second
	// writeWait is long: a resend reads one channel, one call for each certificate
	writeWait = 6 * time.Minute
	idleWait  = time.Minute
	closeWait = 5 * time.Second
)

// Server is the console of one relayer.
type Server struct {
	// Log takes what the console does; the token is never in it. Set it, and OnPanic, before Serve.
	Log *slog.Logger
	// OnPanic is told of a panic that was held back.
	OnPanic func(what string)

	api       control.API
	listen    netip.Addr
	tokenFile string
	clk       clock.Clock
	listener  net.Listener
	pages     map[string]*template.Template

	requests, operations chan struct{}

	mu       sync.Mutex
	sessions map[[sha256.Size]byte]*session
	failures []time.Time // of logins
	logged   time.Time   // when failed ones were last logged
	unlogged int         // those since

	status    cache[control.Status]
	pending   paid
	alignment cache[aligned]
	incidents cache[incidentList]
}

// New listens on listen, a loopback IP address and port, for the pages of api. tokenFile holds the token that signs
// in: a file of mode 0600 of the running user (relayer console-token).
func New(api control.API, listen, tokenFile string, clk clock.Clock) (*Server, error) {
	addr, err := config.ConsoleAddr(listen)
	if err != nil {
		return nil, fmt.Errorf("console: listen %q: %w", listen, err)
	}
	if _, err := readToken(tokenFile); err != nil {
		return nil, err
	}
	pages, err := parsePages()
	if err != nil {
		return nil, err
	}
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), api: api, listen: addr.Addr(),
		tokenFile: tokenFile, clk: clk, pages: pages, requests: make(chan struct{}, maxRequests),
		operations: make(chan struct{}, maxOperations), sessions: map[[sha256.Size]byte]*session{}}
	l, err := net.Listen("tcp", addr.String())
	if err != nil {
		return nil, fmt.Errorf("console: %w", err)
	}
	s.listener = &limited{Listener: l, free: make(chan struct{}, maxConns), done: make(chan struct{})}
	return s, nil
}

// Addr is where the console listens.
func (s *Server) Addr() string { return s.listener.Addr().String() }

// Close frees the port of a console that is not served.
func (s *Server) Close() error { return s.listener.Close() }

// Serve answers until ctx ends.
func (s *Server) Serve(ctx context.Context) error {
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: headerWait, ReadTimeout: readWait,
		WriteTimeout: writeWait, IdleTimeout: idleWait, MaxHeaderBytes: maxHeader,
		ErrorLog: slog.NewLogLogger(s.Log.Handler(), slog.LevelDebug)}
	shut := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(shut)
		c, cancel := context.WithTimeout(context.Background(), closeWait)
		defer cancel()
		if err := srv.Shutdown(c); err != nil {
			srv.Close()
		}
	})
	err := srv.Serve(s.listener)
	if !stop() {
		<-shut
		// http.Server.Serve returns as the shutdown begins: the requests under way, an execute among them, end before
		// this does, so that none goes on with a relayer that is closing
		for range cap(s.requests) {
			s.requests <- struct{}{}
		}
		for range cap(s.requests) {
			<-s.requests
		}
	}
	if !errors.Is(err, http.ErrServerClosed) && ctx.Err() == nil {
		return fmt.Errorf("console: %w", err)
	}
	return nil
}

// limited holds at most cap(free) connections at once.
type limited struct {
	net.Listener
	free   chan struct{}
	closed sync.Once
	done   chan struct{} // closed with the listener: an Accept waiting for a place ends
}

func (l *limited) Accept() (net.Conn, error) {
	select {
	case l.free <- struct{}{}:
	case <-l.done:
		return nil, net.ErrClosed
	}
	c, err := l.Listener.Accept()
	if err != nil {
		<-l.free
		return nil, err
	}
	return &held{Conn: c, release: sync.OnceFunc(func() { <-l.free })}, nil
}

func (l *limited) Close() error {
	l.closed.Do(func() { close(l.done) })
	return l.Listener.Close()
}

type held struct {
	net.Conn
	release func()
}

func (c *held) Close() error {
	defer c.release()
	return c.Conn.Close()
}

// Handler is the console's: the bounds, the headers and the Host check before any route.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.routes(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy",
			"default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; object-src 'none'")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		// not no-referrer: a browser then sends "Origin: null" with a form, which is refused
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		defer func() {
			if p := recover(); p != nil {
				s.panicked(r.Method+" "+r.URL.Path, p)
				http.Error(w, "the console failed on this request; see the relayer's log. If it was an execute, "+
					"its outcome is not known", http.StatusInternalServerError)
			}
		}()
		select {
		case s.requests <- struct{}{}:
			defer func() { <-s.requests }()
		default:
			http.Error(w, "too many requests at once", http.StatusServiceUnavailable)
			return
		}
		if !s.ownHost(r.Host) {
			http.Error(w, "this console answers only on the loopback address", http.StatusMisdirectedRequest)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// ownHost says whether host names this machine's loopback: any other name may be one that another site has made to
// resolve here (DNS rebinding). The port is not compared: a tunnel may have another local one.
func (s *Server) ownHost(host string) bool {
	name, _, err := net.SplitHostPort(host)
	if err != nil {
		name = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	}
	switch name {
	case "127.0.0.1", "localhost", "::1", s.listen.String():
		return true
	}
	return false
}

func (s *Server) panicked(what string, p any) {
	s.Log.Error("alarm console-panic", "request", what, "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
	if s.OnPanic != nil {
		s.OnPanic(what)
	}
}
