package control_test

import (
	"context"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/control/controltest"
)

// short is a directory whose path fits in a socket address.
func short(t *testing.T) string {
	d, err := os.MkdirTemp("", "c")
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func serve(t *testing.T, uid int) (socket, secret string, f *controltest.Fake) {
	t.Helper()
	dir := short(t)
	socket, secret = filepath.Join(dir, "control", "ctl.sock"), filepath.Join(dir, "ctl.secret")
	f = &controltest.Fake{StatusV: control.Status{Watchdog: "ok"}}
	s, err := control.NewServer(socket, f, uid, secret)
	must(t, err)
	c, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- s.Serve(c) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Error("the server does not stop")
		}
	})
	return socket, secret, f
}

func TestSocketModesAndPeerUID(t *testing.T) {
	socket, secret, f := serve(t, os.Getuid())
	info, err := os.Stat(filepath.Dir(socket))
	must(t, err)
	if info.Mode().Perm() != 0o700 {
		t.Fatal("directory", info.Mode())
	}
	info, err = os.Stat(socket)
	must(t, err)
	if info.Mode().Perm() != 0o600 {
		t.Fatal("socket", info.Mode())
	}
	info, err = os.Stat(secret)
	must(t, err)
	if info.Mode().Perm() != 0o600 {
		t.Fatal("secret", info.Mode())
	}
	c, err := control.Dial(socket, secret)
	must(t, err)
	st, err := c.Status(ctx)
	must(t, err)
	p, err := c.Prepare(ctx, control.Op{Kind: "lock-bond"})
	must(t, err)
	_, err = c.Execute(ctx, p.ID, []byte{1, 2})
	must(t, err)
	_, err = c.Pending(ctx)
	must(t, err)
	_, err = c.Alignment(ctx)
	must(t, err)
	if st.Watchdog != "ok" || len(f.Executed) != 1 || len(f.Executed[0].Sig) != 2 {
		t.Fatalf("%+v %+v", st, f.Executed)
	}
	// another uid gets nothing
	socket, secret, f = serve(t, os.Getuid()+1)
	c, err = control.Dial(socket, secret)
	must(t, err)
	if _, err := c.Prepare(ctx, control.Op{Kind: "lock-bond"}); err == nil || len(f.Prepared) != 0 {
		t.Fatal("another user was served", err)
	}
}

func TestSocketNeedsTheSecret(t *testing.T) {
	socket, secret, f := serve(t, os.Getuid())
	other := filepath.Join(short(t), "s")
	must(t, os.WriteFile(other, []byte(hex.EncodeToString(make([]byte, 32))), 0o600))
	c, err := control.Dial(socket, other)
	must(t, err)
	_, err = c.Prepare(ctx, control.Op{Kind: "lock-bond"})
	if err == nil || len(f.Prepared) != 0 {
		t.Fatal(err)
	}
	real, rerr := os.ReadFile(secret)
	must(t, rerr)
	if strings.Contains(err.Error(), strings.TrimSpace(string(real))) {
		t.Fatal("the secret is in the error")
	}
	raw := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	for _, header := range []string{"", "Bearer ", "Bearer x", "Basic " + strings.TrimSpace(string(real))} {
		req, err := http.NewRequest("GET", "http://ctl/v1/status", nil)
		must(t, err)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		resp, err := raw.Do(req)
		must(t, err)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized || strings.Contains(string(body), "ok") {
			t.Fatal(header, resp.StatusCode, string(body))
		}
	}
	// a body over 1 MiB
	req, err := http.NewRequest("POST", "http://ctl/v1/prepare", strings.NewReader(`{"Kind":"`+strings.Repeat("a", 1<<20)+`"}`))
	must(t, err)
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(real)))
	resp, err := raw.Do(req)
	must(t, err)
	resp.Body.Close()
	if resp.StatusCode == 200 || len(f.Prepared) != 0 {
		t.Fatal(resp.StatusCode)
	}
	// a secret that others can read is not used
	must(t, os.Chmod(secret, 0o644))
	if _, err := control.Dial(socket, secret); err == nil {
		t.Fatal("a readable secret")
	}
	if _, err := control.NewServer(filepath.Join(short(t), "c", "s"), f, os.Getuid(), secret); err == nil {
		t.Fatal("a readable secret")
	}
}
