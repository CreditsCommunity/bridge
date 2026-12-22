package publish

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/config"
)

// claimName is a file or directory name of the claim page: no dotfile, no separator.
var claimName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]{0,127}$`)

var contentTypes = map[string]string{
	".json": "application/json",
	".html": "text/html; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".svg":  "image/svg+xml",
	".png":  "image/png",
	".ico":  "image/x-icon",
}

// --- what must never be served

// realPath is the path the kernel would reach: every symlink followed, a dangling one too. What does not exist
// yet keeps its name.
func realPath(p string) (string, error) {
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("%q is not absolute", p)
	}
	done, todo := "/", strings.Split(p, "/")
	for links := 0; len(todo) > 0; {
		name := todo[0]
		todo = todo[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			done = filepath.Dir(done)
			continue
		}
		next := filepath.Join(done, name)
		info, err := os.Lstat(next)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return "", err
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(next)
			if err != nil {
				return "", err
			}
			if links++; links > 40 {
				return "", fmt.Errorf("%s: too many symlinks", p)
			}
			if filepath.IsAbs(target) {
				done = "/"
			}
			todo = append(strings.Split(target, "/"), todo...)
			continue
		}
		done = next
	}
	return done, nil
}

// reaches reports whether p is dir or lies under it, both real paths; directories are compared by the files
// they are too, not only by their names.
func reaches(dir, p string) bool {
	d, derr := os.Stat(dir)
	for {
		if p == dir {
			return true
		}
		if info, err := os.Stat(p); err == nil && derr == nil && os.SameFile(info, d) {
			return true
		}
		up := filepath.Dir(p)
		if up == p {
			return false
		}
		p = up
	}
}

// CheckServed refuses a publish or claim page directory that holds, or lies inside, something that must never
// leave the machine: keys, the node's data, the store, the TLS key, the control socket or the console token.
// Serve calls it; it matters as much when another server serves the directories.
func CheckServed(cfg config.Config) error { return checkServed(cfg, cfg.Publish.Dir) }

func checkServed(cfg config.Config, dirs ...string) error {
	secrets := []struct{ name, path string }{
		{"keys.dir", cfg.Keys.Dir},
		{"keys.node_data_dir", cfg.Keys.NodeDataDir},
		{"credits.node_key_file", cfg.Credits.NodeKeyFile},
		{"polygon.signer_key_file", cfg.Polygon.SignerKeyFile},
		{"polygon.submitter_key_file", cfg.Polygon.SubmitterKeyFile},
		{"store.path", cfg.Store.Path},
		{"publish.tls_key", cfg.Publish.TLSKey},
		{"control.socket", cfg.Control.Socket},
		{"control.console_token_file", cfg.Control.ConsoleTokenFile},
	}
	if cfg.Publish.ClaimPageDir != "" {
		dirs = append(dirs, cfg.Publish.ClaimPageDir)
	}
	for _, dir := range dirs {
		real, err := realPath(dir)
		if err == nil {
			_, err = os.Stat(real)
		}
		if err != nil {
			return fmt.Errorf("publish: cannot check the served directory %s: %w", dir, err)
		}
		for _, s := range secrets {
			if s.path == "" {
				continue
			}
			secret, err := realPath(s.path)
			if err != nil {
				return fmt.Errorf("publish: cannot check %s: %w", s.name, err)
			}
			if reaches(real, secret) || reaches(secret, real) {
				return fmt.Errorf("publish: the served directory %s holds, or is inside, %s", dir, s.name)
			}
		}
	}
	return nil
}

// --- the handler

// route maps a URL path to a file below the publish root or, claim true, below the claim page directory.
func (p *Publisher) route(urlPath string) (parts []string, claim, ok bool) {
	rest, ok := strings.CutPrefix(urlPath, "/")
	if !ok {
		return nil, false, false
	}
	s := strings.Split(rest, "/")
	if len(s) > 1 && s[0] == "claim" {
		s = s[1:]
		if len(s) == 1 && s[0] == "" {
			return []string{"index.html"}, true, true
		}
		if len(s) > 2 || len(s) == 2 && s[0] != "vendor" {
			return nil, false, false
		}
		for _, name := range s {
			if !claimName.MatchString(name) {
				return nil, false, false
			}
		}
		return s, true, contentTypes[path.Ext(s[len(s)-1])] != ""
	}
	if len(s) < 3 || s[0] != p.chain || s[1] != p.registry || !publishedShape(s[2:]) {
		return nil, false, false
	}
	return s, false, true
}

// handler serves GET and HEAD of the published files and, from claimDir if set, of the claim page under
// /claim/. close releases the directories.
func (p *Publisher) handler(claimDir string) (h http.Handler, close func(), err error) {
	root, err := openDir(p.root)
	if err != nil {
		return nil, nil, fmt.Errorf("publish: %w", err)
	}
	claim := -1
	if claimDir != "" {
		if claim, err = openDir(claimDir); err != nil {
			syscall.Close(root)
			return nil, nil, fmt.Errorf("publish: %w", err)
		}
	}
	close = func() {
		syscall.Close(root)
		if claim >= 0 {
			syscall.Close(claim)
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Access-Control-Allow-Origin", "*")
		header.Set("X-Content-Type-Options", "nosniff")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			header.Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == "/claim" || strings.HasPrefix(r.URL.Path, "/claim/") {
			// The claim page asks a wallet to send transactions: it is never shown inside another page. A <meta>
			// tag cannot say so.
			header.Set("Content-Security-Policy", "frame-ancestors 'none'")
			header.Set("X-Frame-Options", "DENY")
			header.Set("Referrer-Policy", "no-referrer")
		}
		if r.URL.Path == "/claim" && claim >= 0 {
			header.Set("Location", "claim/") // relative: a reverse proxy may add a prefix
			w.WriteHeader(http.StatusMovedPermanently)
			return
		}
		parts, isClaim, ok := p.route(r.URL.Path)
		dir := root
		if isClaim {
			dir = claim
		}
		if !ok || dir < 0 {
			http.NotFound(w, r)
			return
		}
		f, info, err := openUnder(dir, parts)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		header.Set("Content-Type", contentTypes[path.Ext(parts[len(parts)-1])])
		header.Set("Cache-Control", "no-cache")
		r.Header.Del("Range") // no multi-part answers
		http.ServeContent(w, r, "", info.ModTime(), f)
	}), close, nil
}

// --- the server

// limited accepts at most cap(slots) connections at once; the others wait in the kernel's queue.
type limited struct {
	net.Listener
	slots chan struct{}
	done  chan struct{}
	once  sync.Once
}

func (l *limited) Accept() (net.Conn, error) {
	select {
	case l.slots <- struct{}{}:
	case <-l.done:
		return nil, net.ErrClosed
	}
	c, err := l.Listener.Accept()
	if err != nil {
		<-l.slots
		return nil, err
	}
	return &slotConn{Conn: c, release: sync.OnceFunc(func() { <-l.slots })}, nil
}

func (l *limited) Close() error {
	l.once.Do(func() { close(l.done) })
	return l.Listener.Close()
}

type slotConn struct {
	net.Conn
	release func()
}

func (c *slotConn) Close() error {
	defer c.release()
	return c.Conn.Close()
}

func (p *Publisher) newServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: p.headerTimeout,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
		// What it would log is chosen by whoever connects.
		ErrorLog: log.New(io.Discard, "", 0),
		// HTTP/1.1 only, so that the limit on connections is a limit on requests.
		TLSNextProto: map[string]func(*http.Server, *tls.Conn, http.Handler){},
	}
}

// Serve serves the published files on publish.listen, with TLS if a certificate is configured, until ctx ends.
// It refuses to start if CheckServed does. With no listen address it only checks and waits.
func (p *Publisher) Serve(ctx context.Context, cfg config.Config) error {
	if err := checkServed(cfg, p.root); err != nil {
		return err
	}
	if cfg.Publish.Listen == "" {
		<-ctx.Done()
		return nil
	}
	h, closeDirs, err := p.handler(cfg.Publish.ClaimPageDir)
	if err != nil {
		return err
	}
	defer closeDirs()
	srv := p.newServer(h)
	withTLS := cfg.Publish.TLSCert != ""
	if withTLS {
		pair, err := tls.LoadX509KeyPair(cfg.Publish.TLSCert, cfg.Publish.TLSKey)
		if err != nil {
			return fmt.Errorf("publish: %w", err)
		}
		srv.TLSConfig = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	}
	l, err := net.Listen("tcp", cfg.Publish.Listen)
	if err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	bounded := &limited{Listener: l, slots: make(chan struct{}, p.maxConns), done: make(chan struct{})}
	failed := make(chan error, 1)
	go func() {
		if withTLS {
			failed <- srv.ServeTLS(bounded, "", "")
		} else {
			failed <- srv.Serve(bounded)
		}
	}()
	select {
	case err := <-failed:
		return fmt.Errorf("publish: %w", err)
	case <-ctx.Done():
	}
	stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if srv.Shutdown(stop) != nil {
		srv.Close()
	}
	<-failed
	return nil
}
