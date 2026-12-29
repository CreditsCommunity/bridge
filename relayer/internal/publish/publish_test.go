package publish

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
)

const testChain = 31337

var (
	testReg  = [32]byte{1, 2, 3}
	regText  = base58.Encode(testReg[:])
	ctx      = context.Background()
	testSig  = hexutil.Encode(bytes.Repeat([]byte{7}, 65))
	testAddr = hexutil.Encode(bytes.Repeat([]byte{9}, 20))
	testH    = hexutil.Encode(bytes.Repeat([]byte{8}, 32))
	node     = [32]byte{4, 5, 6}
)

func newPub(t *testing.T) *Publisher {
	t.Helper()
	p, err := New(filepath.Join(t.TempDir(), "public"), testChain, testReg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func flagFile(t *testing.T) (CertFile, string) {
	t.Helper()
	f, err := cert.NewRelayerFlag(cert.TargetToken, 3, node, 8, true, 100)
	if err != nil {
		t.Fatal(err)
	}
	return certFileOf(f), "1:" + base58.Encode(node[:]) + ":8:3"
}

func certFileOf(f cert.Fact) CertFile {
	h := f.StructHash(testReg)
	return CertFile{Type: f.Type.Name(), Key: f.Key(), StructHash: hexutil.Encode(h[:]), Fields: f.FieldsText(),
		Payload: f.Payload, Signer: testAddr, Signature: testSig, Version: "v1"}
}

func claimFile(id uint64) ClaimFile {
	return ClaimFile{ChainID: "31337", Vault: testAddr, WithdrawalID: strconv.FormatUint(id, 10), Kind: 0, To: testAddr,
		Amount: "199950000", CreditsTo: testH, Fallback: testAddr, Signer: testAddr, Signature: testSig,
		ClaimHash: testH, CreditsBlock: 5, CreditsBlockHash: testH, Version: "v1"}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func files(t *testing.T, dir string) (all []string) {
	t.Helper()
	must(t, filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			all = append(all, p)
		}
		return err
	}))
	return all
}

func TestCertPathPerDecision7(t *testing.T) {
	p := newPub(t)
	f, key := flagFile(t)
	if f.Key != key {
		t.Fatal(f.Key)
	}
	must(t, p.PutCert(f))
	want := filepath.Join(p.root, "31337", regText, "certs", "RelayerFlag", key+".json")
	if _, err := os.Stat(want); err != nil {
		t.Fatal(err)
	}
	got, ok, err := p.GetCert(cert.RelayerFlag, key)
	if err != nil || !ok || got != f {
		t.Fatal(got, ok, err)
	}
	if _, ok, err := p.GetCert(cert.Mint, "1"); ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestPutRefusesBadNames(t *testing.T) {
	p := newPub(t)
	f, _ := flagFile(t)
	for _, key := range []string{"", "..", "../../x", "1/2", "01", "1:abc:8:3", f.Key + "x"} {
		g := f
		g.Key = key
		if p.PutCert(g) == nil {
			t.Fatal("accepted key", key)
		}
	}
	g := f
	g.Type = "../Mint"
	if p.PutCert(g) == nil {
		t.Fatal("type")
	}
	if p.PutUpdate(UpdateFile{Kind: "../x", Nonce: 1}) == nil {
		t.Fatal("kind")
	}
	if p.PutArchive(ArchiveFile{Source: "..", ID: 1, Record: json.RawMessage(`{}`)}, true) == nil {
		t.Fatal("source")
	}
	if len(files(t, p.root)) != 0 {
		t.Fatal(files(t, p.root))
	}
}

func TestValidKeyShapes(t *testing.T) {
	w := base58.Encode(node[:])
	good := map[cert.Type]string{cert.Genesis: "0", cert.Mint: "12", cert.RelayerFlag: "1:" + w + ":8:3",
		cert.RelayerStatus: w + ":4", cert.Payees: "4:" + w, cert.BondClear: w + ":2", cert.VoteOutcome: "1:2",
		cert.Participation: "3:5", cert.Payout: "3:0"}
	for ty, k := range good {
		if !ValidKey(ty, k) {
			t.Error("refused", ty.Name(), k)
		}
		for _, bad := range []string{k + ":1", "..", k + "/", "x" + k} {
			if ValidKey(ty, bad) {
				t.Error("accepted", ty.Name(), bad)
			}
		}
	}
	for _, c := range []struct {
		t cert.Type
		k string
	}{{cert.Genesis, "1"}, {cert.Mint, "-1"}, {cert.Mint, "18446744073709551615"}, {cert.RelayerFlag, "300:" + w + ":8:3"},
		{cert.RelayerStatus, "1" + w + ":4"}, {cert.Type(99), "1"}} {
		if ValidKey(c.t, c.k) {
			t.Error("accepted", c.t, c.k)
		}
	}
}

func TestAtomicWrite(t *testing.T) {
	p := newPub(t)
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	a, b := claimFile(1), claimFile(1)
	b.Version = "v2"
	must(t, p.PutClaim(a))
	must(t, p.PutClaim(b))
	got, ok, err := p.GetClaim(1)
	if err != nil || !ok || got != b {
		t.Fatal(got, ok, err)
	}
	for _, f := range files(t, p.root) {
		if strings.Contains(filepath.Base(f), "tmp") {
			t.Fatal("left", f)
		}
		info, err := os.Stat(f)
		must(t, err)
		if info.Mode().Perm() != 0o644 {
			t.Fatal(f, info.Mode())
		}
	}
	info, err := os.Stat(filepath.Join(p.root, "31337", regText, "claims"))
	must(t, err)
	if info.Mode().Perm() != 0o755 {
		t.Fatal(info.Mode())
	}
}

func TestClaimIndexKeepsLast2048(t *testing.T) {
	p := newPub(t)
	ids := make([]uint64, 0, 2048)
	for i := uint64(0); i < 2048; i++ {
		ids = append(ids, i+10)
	}
	must(t, p.put(indexFile{IDs: idTexts(ids)}, "claims", "index.json"))
	must(t, p.PutClaim(claimFile(5000)))
	must(t, p.PutClaim(claimFile(5000)))
	must(t, p.PutClaim(claimFile(3000)))
	got, err := p.ClaimIndex()
	must(t, err)
	if len(got) != 2048 || got[0] != 12 || got[2046] != 3000 || got[2047] != 5000 {
		t.Fatal(len(got), got[0], got[2046], got[2047])
	}
}

func TestArchiveOnlyFinal(t *testing.T) {
	p := newPub(t)
	a := ArchiveFile{Source: SourceBurns, ID: 3, Record: json.RawMessage(`{"a":1}`), Seq: 9}
	if !errors.Is(p.PutArchive(a, false), ErrNotFinal) {
		t.Fatal("not final accepted")
	}
	if len(files(t, p.root)) != 0 {
		t.Fatal("written")
	}
	must(t, p.PutArchive(a, true))
	got, ok, err := p.GetArchive(SourceBurns, 3)
	if err != nil || !ok || got.Seq != 9 || string(got.Record) != `{"a":1}` {
		t.Fatal(got, ok, err)
	}
}

func TestOtherFiles(t *testing.T) {
	p := newPub(t)
	must(t, p.PutWithdrawal(WithdrawalFile{WithdrawalID: "4"}))
	must(t, p.PutDigest(DigestFile{Period: 2, Digest: testH}))
	must(t, p.PutRoot(RootFile{Source: SourceWithdrawals, Bucket: 1, Root: testH}))
	must(t, p.PutUpdate(UpdateFile{Kind: "signerset", Nonce: 2, Message: json.RawMessage(`{}`)}))
	must(t, p.PutStatus(Status{Watchdog: "ok"}))
	must(t, p.PutRelayers(RelayersFile{Relayers: []RelayerEntry{{ID: 1}}, T: 3, U: 2}))
	must(t, p.PutEvidence(Evidence{Check: "a", AtMs: 7}))
	must(t, p.PutEvidence(Evidence{Check: "b", AtMs: 7})) // a second one in the same millisecond keeps the first
	for at, check := range map[int64]string{7: "a", 8: "b"} {
		e, ok, err := p.GetEvidence(at)
		if err != nil || !ok || e.Check != check || e.AtMs != at {
			t.Fatal(e, ok, err)
		}
	}
	if w, ok, err := p.GetWithdrawal(4); err != nil || !ok || w.WithdrawalID != "4" {
		t.Fatal(w, ok, err)
	}
	if d, ok, err := p.GetDigest(2); err != nil || !ok || d.Digest != testH {
		t.Fatal(d, ok, err)
	}
	if r, ok, err := p.GetRoot(SourceWithdrawals, 1); err != nil || !ok || r.Root != testH {
		t.Fatal(r, ok, err)
	}
	if u, ok, err := p.GetUpdate("signerset", 2); err != nil || !ok || u.Nonce != 2 {
		t.Fatal(u, ok, err)
	}
	if s, ok, err := p.GetStatus(); err != nil || !ok || s.Watchdog != "ok" {
		t.Fatal(s, ok, err)
	}
	if r, ok, err := p.GetRelayers(); err != nil || !ok || r.T != 3 {
		t.Fatal(r, ok, err)
	}
}

// --- server

func serveCfg(t *testing.T, p *Publisher) config.Config {
	t.Helper()
	base := t.TempDir()
	mk := func(rel string) string {
		full := filepath.Join(base, rel)
		must(t, os.MkdirAll(filepath.Dir(full), 0o700))
		must(t, os.WriteFile(full, []byte("secret"), 0o600))
		return full
	}
	var c config.Config
	c.Keys.Dir = filepath.Dir(mk("keys/node.key"))
	c.Keys.NodeDataDir = filepath.Dir(mk("nodedata/x"))
	c.Credits.NodeKeyFile = filepath.Join(c.Keys.Dir, "node.key")
	c.Store.Path = mk("db/store.db")
	c.Publish.TLSKey = mk("tls/key.pem")
	c.Control.Socket = filepath.Join(base, "control", "ctl.sock") // does not exist yet
	c.Control.ConsoleTokenFile = mk("console/token")
	c.Publish.Dir = p.root
	return c
}

func TestCheckServed(t *testing.T) {
	p := newPub(t)
	c := serveCfg(t, p)
	must(t, CheckServed(c))
	base := filepath.Dir(c.Keys.Dir)
	link := func(target string) string {
		l := filepath.Join(t.TempDir(), "l")
		must(t, os.Symlink(target, l))
		return l
	}
	bad := map[string]func(*config.Config){
		"contains keys":        func(c *config.Config) { c.Publish.Dir = base },
		"is keys":              func(c *config.Config) { c.Publish.Dir = c.Keys.Dir },
		"symlink to keys":      func(c *config.Config) { c.Publish.Dir = link(c.Keys.Dir) },
		"claim symlink to tls": func(c *config.Config) { c.Publish.ClaimPageDir = link(filepath.Dir(c.Publish.TLSKey)) },
		"inside keys": func(c *config.Config) {
			d := filepath.Join(c.Keys.Dir, "pub")
			must(t, os.MkdirAll(d, 0o700))
			c.Publish.ClaimPageDir = d
		},
		"store": func(c *config.Config) { c.Publish.ClaimPageDir = filepath.Dir(c.Store.Path) },
		"store is a symlink in": func(c *config.Config) {
			f := filepath.Join(c.Publish.Dir, "s.db")
			must(t, os.WriteFile(f, nil, 0o600))
			c.Store.Path = link(f)
		},
		"socket dir":         func(c *config.Config) { c.Control.Socket = filepath.Join(c.Publish.Dir, "c", "ctl.sock") },
		"dangling socket in": func(c *config.Config) { c.Control.Socket = link(filepath.Join(c.Publish.Dir, "ctl.sock")) },
		"token":              func(c *config.Config) { c.Publish.ClaimPageDir = filepath.Dir(c.Control.ConsoleTokenFile) },
		"node data":          func(c *config.Config) { c.Publish.ClaimPageDir = c.Keys.NodeDataDir },
		"root":               func(c *config.Config) { c.Publish.ClaimPageDir = "/" },
		"missing claim page": func(c *config.Config) { c.Publish.ClaimPageDir = filepath.Join(base, "nope") },
		"relative":           func(c *config.Config) { c.Publish.ClaimPageDir = "claim" },
	}
	for name, change := range bad {
		x := c
		change(&x)
		if err := CheckServed(x); err == nil {
			t.Error("accepted:", name)
		}
	}
	// Serve refuses before it listens.
	x := c
	x.Publish.Listen, x.Publish.ClaimPageDir = "127.0.0.1:0", x.Keys.Dir
	if err := p.Serve(ctx, x); err == nil {
		t.Fatal("served")
	}
}

func server(t *testing.T, claimDir string) (*Publisher, *httptest.Server) {
	t.Helper()
	p := newPub(t)
	h, closeH, err := p.handler(claimDir)
	must(t, err)
	s := httptest.NewServer(h)
	t.Cleanup(func() { s.Close(); closeH() })
	return p, s
}

func get(t *testing.T, method, url string) (int, string, http.Header) {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	must(t, err)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	must(t, err)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	must(t, err)
	return resp.StatusCode, string(b), resp.Header
}

func TestServerReadOnlyCORS(t *testing.T) {
	claim := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(claim, "vendor"), 0o755))
	for _, f := range []string{"index.html", "claim.js", "vendor/e.js", ".env", "notes.txt", "claim.test.mjs"} {
		must(t, os.WriteFile(filepath.Join(claim, f), []byte("page "+f), 0o644))
	}
	p, s := server(t, claim)
	must(t, p.PutClaim(claimFile(1)))
	f, key := flagFile(t)
	must(t, p.PutCert(f))
	prefix := "/31337/" + regText
	for _, path := range []string{prefix + "/claims/1.json", prefix + "/claims/index.json",
		prefix + "/certs/RelayerFlag/" + key + ".json", prefix + "/certs/RelayerFlag/" + strings.ReplaceAll(key, ":", "%3A") + ".json",
		"/claim/", "/claim/claim.js", "/claim/vendor/e.js"} {
		for _, m := range []string{"GET", "HEAD"} {
			code, body, h := get(t, m, s.URL+path)
			if code != 200 || h.Get("Access-Control-Allow-Origin") != "*" || h.Get("X-Content-Type-Options") != "nosniff" {
				t.Fatal(m, path, code, h)
			}
			if m == "HEAD" && body != "" {
				t.Fatal(body)
			}
		}
	}
	for _, m := range []string{"POST", "PUT", "DELETE", "OPTIONS", "PATCH"} {
		code, _, h := get(t, m, s.URL+prefix+"/claims/1.json")
		if code != 405 || h.Get("Access-Control-Allow-Origin") != "*" {
			t.Fatal(m, code)
		}
	}
	if code, _, h := get(t, "GET", s.URL+"/claim"); code != 301 || h.Get("Location") != "claim/" {
		t.Fatal(code, h)
	}
	// symlinks, hard links, dotfiles, directories, traversal and unknown shapes
	secret := filepath.Join(t.TempDir(), "secret.json")
	must(t, os.WriteFile(secret, []byte("SECRET"), 0o600))
	root := filepath.Join(p.root, "31337", regText)
	must(t, os.Symlink(secret, filepath.Join(root, "claims", "2.json")))
	must(t, os.Link(secret, filepath.Join(root, "claims", "3.json")))
	must(t, os.Symlink(filepath.Dir(secret), filepath.Join(root, "digests")))
	must(t, os.WriteFile(filepath.Join(filepath.Dir(secret), "4.json"), []byte("SECRET"), 0o600))
	must(t, syscall.Mkfifo(filepath.Join(root, "claims", "5.json"), 0o600))
	must(t, os.Symlink(secret, filepath.Join(claim, "s.js")))
	must(t, os.WriteFile(filepath.Join(root, "claims", ".tmp-1"), []byte("x"), 0o644))
	must(t, os.WriteFile(filepath.Join(root, "claims", "x.json"), []byte("x"), 0o644))
	must(t, os.WriteFile(filepath.Join(p.root, "stray.json"), []byte("x"), 0o644))
	for _, path := range []string{"/", prefix, prefix + "/", prefix + "/claims/", prefix + "/claims", prefix + "/claims/2.json",
		prefix + "/claims/3.json", prefix + "/digests/4.json", prefix + "/claims/5.json", "/claim/s.js", "/claim/.env",
		"/claim/notes.txt", "/claim/claim.test.mjs", "/claim/vendor/", "/claim/vendor", prefix + "/claims/.tmp-1",
		prefix + "/claims/x.json", "/stray.json", "/claim/../stray.json", "/claim/%2e%2e/stray.json",
		"/claim/..%2fstray.json", prefix + "/claims/../claims/1.json", prefix + "//claims/1.json",
		prefix + "/claims/1.json/", "/31337/other/claims/1.json", "/1/" + regText + "/claims/1.json",
		prefix + "/certs/Nope/1.json", prefix + "/claims/01.json"} {
		code, body, _ := get(t, "GET", s.URL+path)
		if code == 200 || strings.Contains(body, "SECRET") || strings.Contains(body, "1.json") {
			t.Error(path, code, body)
		}
	}
}

// The claim page asks a wallet to send transactions: no browser may show it inside another page.
func TestServerClaimPageHeaders(t *testing.T) {
	claim := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(claim, "vendor"), 0o755))
	for _, f := range []string{"index.html", "claim.js", "vendor/e.js"} {
		must(t, os.WriteFile(filepath.Join(claim, f), []byte("page"), 0o644))
	}
	_, s := server(t, claim)
	want := map[string]string{"Content-Security-Policy": "frame-ancestors 'none'", "X-Frame-Options": "DENY",
		"X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer"}
	for _, path := range []string{"/claim", "/claim/", "/claim/index.html", "/claim/claim.js", "/claim/vendor/e.js",
		"/claim/none.js"} {
		for _, m := range []string{"GET", "HEAD"} {
			_, _, h := get(t, m, s.URL+path)
			for name, value := range want {
				if got := h.Values(name); len(got) != 1 || got[0] != value {
					t.Errorf("%s %s: %s = %q, want %q", m, path, name, got, value)
				}
			}
		}
	}
}

func TestServerNoClaimPage(t *testing.T) {
	_, s := server(t, "")
	if code, _, _ := get(t, "GET", s.URL+"/claim/"); code != 404 {
		t.Fatal(code)
	}
}

func TestServeLimitsAndShutdown(t *testing.T) {
	p := newPub(t)
	c := serveCfg(t, p)
	must(t, p.PutStatus(Status{}))
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	addr := l.Addr().String()
	l.Close()
	c.Publish.Listen = addr
	p.maxConns, p.headerTimeout = 2, 300*time.Millisecond
	cctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- p.Serve(cctx, c) }()
	url := "http://" + addr + "/31337/" + regText + "/status.json"
	for i := 0; ; i++ {
		if r, err := http.Get(url); err == nil {
			r.Body.Close()
			break
		} else if i > 100 {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	http.DefaultClient.CloseIdleConnections()
	// two silent connections fill the limit: a third request is served only once their header timeout ends
	var idle []net.Conn
	for i := 0; i < 2; i++ {
		conn, err := net.Dial("tcp", addr)
		must(t, err)
		idle = append(idle, conn)
	}
	time.Sleep(50 * time.Millisecond)
	start := time.Now()
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	r, err := client.Get(url)
	must(t, err)
	r.Body.Close()
	if d := time.Since(start); d < 150*time.Millisecond {
		t.Fatal("limit not applied", d)
	}
	// an oversized header is refused
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("X-Big", strings.Repeat("a", 64<<10))
	if r, err := client.Do(req); err == nil {
		r.Body.Close()
		if r.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
			t.Fatal(r.StatusCode)
		}
	}
	srv := p.newServer(nil)
	if srv.ReadTimeout <= 0 || srv.WriteTimeout <= 0 || srv.IdleTimeout <= 0 || srv.ReadHeaderTimeout <= 0 || srv.MaxHeaderBytes <= 0 {
		t.Fatal("timeouts")
	}
	for _, conn := range idle {
		conn.Close()
	}
	cancel()
	select {
	case err := <-done:
		must(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("no shutdown")
	}
}

func TestServeTLS(t *testing.T) {
	p := newPub(t)
	c := serveCfg(t, p)
	must(t, p.PutStatus(Status{}))
	donor := httptest.NewTLSServer(nil)
	defer donor.Close()
	pair := donor.TLS.Certificates[0]
	der, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	must(t, err)
	c.Publish.TLSCert = filepath.Join(t.TempDir(), "cert.pem")
	must(t, os.WriteFile(c.Publish.TLSCert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]}), 0o600))
	must(t, os.WriteFile(c.Publish.TLSKey, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600))
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	c.Publish.Listen = l.Addr().String()
	l.Close()
	cctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- p.Serve(cctx, c) }()
	client := donor.Client()
	var r *http.Response
	for i := 0; i < 100; i++ {
		if r, err = client.Get("https://" + c.Publish.Listen + "/31337/" + regText + "/status.json"); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	must(t, err)
	r.Body.Close()
	if r.StatusCode != 200 || r.ProtoMajor != 1 || r.TLS == nil {
		t.Fatal(r.StatusCode, r.Proto)
	}
	cancel()
	must(t, <-done)
}

// --- peers

func peerServer(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

func TestPeerFetchBounded(t *testing.T) {
	p := NewPeers(testChain, testReg, true)
	big := peerServer(t, func(w http.ResponseWriter, r *http.Request) { w.Write(bytes.Repeat([]byte(" "), 70<<10)) })
	if _, err := p.Claim(ctx, big.URL, 1); !errors.Is(err, ErrTooLarge) {
		t.Fatal("oversized:", err)
	}
	// the limit is on the decompressed body
	bomb := peerServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		z := gzip.NewWriter(w)
		z.Write(bytes.Repeat([]byte(" "), 4<<20))
		z.Close()
	})
	if _, err := p.Claim(ctx, bomb.URL, 1); !errors.Is(err, ErrTooLarge) {
		t.Fatal("bomb:", err)
	}
	release := make(chan struct{})
	slow := peerServer(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-time.After(6 * time.Second):
		}
	})
	fast := peerServer(t, func(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(claimFile(1)) })
	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ { // more than the parallel fetches of one peer
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := p.Claim(ctx, slow.URL, 1); err == nil || time.Since(start) > 5500*time.Millisecond {
				t.Error(err, time.Since(start))
			}
		}()
	}
	time.Sleep(100 * time.Millisecond)
	if _, err := p.Claim(ctx, fast.URL, 1); err != nil || time.Since(start) > time.Second {
		t.Fatal("delayed by a slow peer", err, time.Since(start))
	}
	wg.Wait()
	close(release)
}

func TestPeerParallelPerPeer(t *testing.T) {
	var mu sync.Mutex
	now, peak := 0, 0
	s := peerServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		now++
		peak = max(peak, now)
		mu.Unlock()
		time.Sleep(50 * time.Millisecond)
		mu.Lock()
		now--
		mu.Unlock()
		w.WriteHeader(404)
	})
	p := NewPeers(testChain, testReg, true)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := p.Claim(ctx, s.URL, 1); !errors.Is(err, ErrPeerNotFound) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if peak > perPeer {
		t.Fatal(peak)
	}
}

func TestPeersRefuseHTTPByDefault(t *testing.T) {
	asked := false
	s := peerServer(t, func(http.ResponseWriter, *http.Request) { asked = true })
	p := NewPeers(testChain, testReg, false)
	for _, base := range []string{s.URL, "http://x", "ftp://x", "https://u:p@example.org", "https://example.org/?a=1",
		"https://example.org/#f", "https://", "file:///etc/passwd", "::"} {
		if _, err := p.Claim(ctx, base, 1); !errors.Is(err, ErrBadURL) {
			t.Error(base, err)
		}
	}
	if asked {
		t.Fatal("request made")
	}
}

func TestPeerAddresses(t *testing.T) {
	for _, a := range []string{"127.0.0.1", "127.9.9.9", "10.0.0.1", "172.17.0.2", "192.168.1.1", "169.254.169.254",
		"100.100.100.200", "100.64.0.1", "0.0.0.0", "0.1.2.3", "224.0.0.1", "255.255.255.255", "240.0.0.1", "198.18.0.1",
		"192.0.0.170", "168.63.129.16", "::1", "::", "fe80::1", "fc00::1", "fd00:ec2::254", "ff02::1", "::ffff:127.0.0.1",
		"::ffff:169.254.169.254", "64:ff9b::7f00:1", "2002:7f00:1::", "2001::1", "2001:db8::1", "100::1", "::7f00:1"} {
		if publicAddr(netip.MustParseAddr(a)) {
			t.Error("allowed", a)
		}
	}
	for _, a := range []string{"1.1.1.1", "8.8.8.8", "93.184.216.34", "2606:4700:4700::1111"} {
		if !publicAddr(netip.MustParseAddr(a)) {
			t.Error("refused", a)
		}
	}
}

// The check is on the address dialled: a name that resolves to loopback, and a redirect, are refused.
func TestPeersRefusePrivateAddresses(t *testing.T) {
	asked := false
	target := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	defer target.Close()
	p := NewPeers(testChain, testReg, false)
	_, port, _ := net.SplitHostPort(target.Listener.Addr().String())
	for _, base := range []string{target.URL, "https://localhost:" + port, "https://[::1]:" + port,
		"https://[::ffff:127.0.0.1]:" + port, "https://169.254.169.254"} {
		if _, err := p.Claim(ctx, base, 1); err == nil {
			t.Error("fetched", base)
		}
	}
	if _, err := p.Claim(ctx, "https://localhost:"+port, 1); !errors.Is(err, ErrBlockedAddress) {
		t.Fatal(err)
	}
	if asked {
		t.Fatal("request reached a loopback server")
	}
}

// guarded is a fetcher with the checks of a public network that may reach one local server only.
func guarded(s *httptest.Server) *Peers {
	p := NewPeers(testChain, testReg, false).(*Peers)
	p.allowed = func(a netip.AddrPort) bool { return a.String() == s.Listener.Addr().String() }
	p.transport.TLSClientConfig = s.Client().Transport.(*http.Transport).TLSClientConfig
	return p
}

func TestPeerRedirects(t *testing.T) {
	asked := false
	private := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	defer private.Close()
	plain := peerServer(t, func(http.ResponseWriter, *http.Request) { asked = true })
	var to string
	hops := 0
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if to == "loop" {
			hops++
			http.Redirect(w, r, "/again"+strconv.Itoa(hops), 302)
		} else if to != "" && !strings.HasPrefix(r.URL.Path, "/ok") {
			http.Redirect(w, r, to, 302)
		} else {
			json.NewEncoder(w).Encode(claimFile(1))
		}
	}))
	defer s.Close()
	p := guarded(s)
	for _, to = range []string{"", "/ok"} {
		if _, err := p.Claim(ctx, s.URL, 1); err != nil {
			t.Fatal(to, err)
		}
	}
	to = private.URL
	if _, err := p.Claim(ctx, s.URL, 1); !errors.Is(err, ErrBlockedAddress) {
		t.Fatal(err)
	}
	to = plain.URL
	if _, err := p.Claim(ctx, s.URL, 1); !errors.Is(err, ErrBadURL) {
		t.Fatal(err)
	}
	to = "loop"
	if _, err := p.Claim(ctx, s.URL, 1); err == nil || hops > maxRedirects+1 {
		t.Fatal(err, hops)
	}
	if asked {
		t.Fatal("followed")
	}
}

func TestPeerDecodesStrictly(t *testing.T) {
	p := NewPeers(testChain, testReg, true)
	var body string
	var path string
	s := peerServer(t, func(w http.ResponseWriter, r *http.Request) { path = r.URL.Path; io.WriteString(w, body) })
	enc := func(v any) string { b, err := json.Marshal(v); must(t, err); return string(b) }
	f, key := flagFile(t)
	body = enc(f)
	got, err := p.Cert(ctx, s.URL+"/sigs/", cert.RelayerFlag, key)
	if err != nil || got != f || path != "/sigs/31337/"+regText+"/certs/RelayerFlag/"+key+".json" {
		t.Fatal(got, err, path)
	}
	if _, err := p.Cert(ctx, s.URL, cert.RelayerFlag, "../x"); err == nil {
		t.Fatal("bad key")
	}
	mutate := func(change func(*CertFile)) string { g := f; change(&g); return enc(g) }
	other, err := cert.NewRelayerFlag(cert.TargetToken, 4, node, 8, true, 100)
	must(t, err)
	for name, bad := range map[string]string{
		"not json":      "SECRETBODY",
		"trailing":      enc(f) + "{}",
		"unknown field": strings.Replace(enc(f), "{", `{"SECRETBODY":1,`, 1),
		"duplicate":     strings.Replace(enc(f), "{", `{"key":"x",`, 1),
		"case":          strings.Replace(enc(f), `"key"`, `"KEY"`, 1),
		"missing":       strings.Replace(enc(f), `"version":"v1"`, `"version":null`, 1),
		"array":         "[" + enc(f) + "]",
		"null":          "null",
		"other type":    mutate(func(g *CertFile) { g.Type = "Mint" }),
		"other key":     enc(certFileOf(other)),
		"key lies":      mutate(func(g *CertFile) { g.Fields = other.FieldsText() }),
		"fields":        mutate(func(g *CertFile) { g.Fields = "SECRETBODY" }),
		"struct hash":   mutate(func(g *CertFile) { g.StructHash = testH }),
		"64 byte sig":   mutate(func(g *CertFile) { g.Signature = testSig[:130] }),
		"sig no 0x":     mutate(func(g *CertFile) { g.Signature = testSig[2:] + "00" }),
		"signer":        mutate(func(g *CertFile) { g.Signer = "0x00" }),
		"version":       mutate(func(g *CertFile) { g.Version = strings.Repeat("v", 200) }),
	} {
		body = bad
		_, err := p.Cert(ctx, s.URL, cert.RelayerFlag, key)
		if !errors.Is(err, ErrBadAnswer) {
			t.Error(name, err)
		} else if strings.Contains(err.Error(), "SECRETBODY") {
			t.Error(name, "error holds the body:", err)
		}
	}

	body = enc(claimFile(1))
	if c, err := p.Claim(ctx, s.URL, 1); err != nil || c != claimFile(1) {
		t.Fatal(c, err)
	}
	for name, change := range map[string]func(*ClaimFile){
		"id":     func(c *ClaimFile) { c.WithdrawalID = "2" },
		"chain":  func(c *ClaimFile) { c.ChainID = "1" },
		"amount": func(c *ClaimFile) { c.Amount = "9223372036854775808" },
		"neg":    func(c *ClaimFile) { c.Amount = "-1" },
		"kind":   func(c *ClaimFile) { c.Kind = 2 },
		"block":  func(c *ClaimFile) { c.CreditsBlock = -1 },
		"sig":    func(c *ClaimFile) { c.Signature = "0x12" },
	} {
		c := claimFile(1)
		change(&c)
		body = enc(c)
		if _, err := p.Claim(ctx, s.URL, 1); !errors.Is(err, ErrBadAnswer) {
			t.Error(name, err)
		}
	}

	body = `{"ids":["1","5"]}`
	if ids, err := p.ClaimIndex(ctx, s.URL); err != nil || len(ids) != 2 || ids[1] != 5 {
		t.Fatal(ids, err)
	}
	for _, bad := range []string{`{"ids":["-1"]}`, `{"ids":[1]}`, `{"ids":["01"]}`, `{"ids":[` + strings.Repeat(`"1",`, 2048) + `"1"]}`} {
		body = bad
		if _, err := p.ClaimIndex(ctx, s.URL); !errors.Is(err, ErrBadAnswer) {
			t.Error(err)
		}
	}

	a := ArchiveFile{Source: SourceBurns, ID: 3, Record: json.RawMessage(`{"a":1}`), Seq: 2}
	body = enc(a)
	if got, err := p.Archive(ctx, s.URL, SourceBurns, 3); err != nil || got.Seq != 2 {
		t.Fatal(got, err)
	}
	if !strings.HasSuffix(path, "/archive/burns/3.json") {
		t.Fatal(path)
	}
	if _, err := p.Archive(ctx, s.URL, SourceBurns, 4); !errors.Is(err, ErrBadAnswer) {
		t.Fatal(err)
	}
	if _, err := p.Archive(ctx, s.URL, SourceCredits, 3); !errors.Is(err, ErrBadAnswer) {
		t.Fatal(err)
	}
	if _, err := p.Archive(ctx, s.URL, "..", 3); err == nil {
		t.Fatal("source")
	}
	for _, bad := range []ArchiveFile{{Source: SourceBurns, ID: 3, Record: json.RawMessage(`null`)},
		{Source: SourceBurns, ID: 3, Record: json.RawMessage(`{}`), Seq: -1}} {
		body = enc(bad)
		if _, err := p.Archive(ctx, s.URL, SourceBurns, 3); !errors.Is(err, ErrBadAnswer) {
			t.Error(err)
		}
	}

	u := UpdateFile{Kind: "cap", Nonce: 4, Message: json.RawMessage(`{"a":1}`), MessageHash: testH, Signer: testAddr, Signature: testSig}
	body = enc(u)
	if got, err := p.Update(ctx, s.URL, "cap", 4); err != nil || got.MessageHash != testH {
		t.Fatal(got, err)
	}
	if _, err := p.Update(ctx, s.URL, "cap", 5); !errors.Is(err, ErrBadAnswer) {
		t.Fatal(err)
	}
	if _, err := p.Update(ctx, s.URL, "nope", 4); err == nil {
		t.Fatal("kind")
	}
}
