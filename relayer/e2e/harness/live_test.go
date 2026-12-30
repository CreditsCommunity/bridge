package harness

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apache/thrift/lib/go/thrift"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/apidiag"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

func liveInfo() LiveInfo {
	return LiveInfo{
		NetworkUUID: "18446744073709551557", // above 2^63: it must survive every step
		Nodes:       []LiveNode{{API: "127.0.0.1:9090", Diag: "127.0.0.1:9401"}},
		Contracts:   map[string]string{"token": key32(1), "exchange": key32(2)},
		Token:       key32(1), Exchange: key32(2),
		Vault: "0x5FbDB2315678afecb367f032d93F642f64180aa3", USDC: "0xe7f1725E7734CE288F8367e1Bb143E90bb3F0512",
		AnvilRPC: "http://127.0.0.1:8545", ChainID: chainID, ClaimPage: "http://127.0.0.1:8640/claim/",
		Ends: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC),
	}
}

func TestLiveFiles(t *testing.T) {
	dir := t.TempDir()
	if err := WriteLiveFiles(dir, liveInfo()); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "wallet-testnet.json"))
	if err != nil {
		t.Fatal(err)
	}
	// exactly what the wallet reads (internal/bridge/testnet.go of the wallet)
	var wallet map[uint64]struct {
		Token, Exchange, Vault, USDC string
		ClaimPage                    string `json:"claim_page"`
	}
	if err := json.Unmarshal(raw, &wallet); err != nil {
		t.Fatal(err)
	}
	e, ok := wallet[18446744073709551557]
	if !ok || len(wallet) != 1 || !strings.Contains(string(raw), `"18446744073709551557"`) {
		t.Fatalf("wallet file: %s", raw)
	}
	if e.Token != key32(1) || e.Exchange != key32(2) || e.Vault != "0x5fbdb2315678afecb367f032d93f642f64180aa3" ||
		e.USDC != "0xe7f1725e7734ce288f8367e1bb143e90bb3f0512" || e.ClaimPage != "http://127.0.0.1:8640/claim/" {
		t.Fatalf("wallet entry: %+v", e)
	}
	live, err := os.ReadFile(filepath.Join(dir, "live.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(live), `"api": "127.0.0.1:9090"`) || !strings.Contains(string(live), `"diag": "127.0.0.1:9401"`) {
		t.Fatalf("live.json: %s", live)
	}
	for _, f := range [][]byte{live, raw} {
		if strings.Contains(strings.ToLower(string(f)), "private") || strings.Contains(string(f), "key\"") {
			t.Fatalf("a key field in %s", f)
		}
	}
	left, _ := filepath.Glob(filepath.Join(dir, "*.tmp*"))
	if len(left) > 0 {
		t.Fatalf("temporary files left: %v", left)
	}
	back, err := ReadLive(dir)
	if err != nil || back.NetworkUUID != "18446744073709551557" {
		t.Fatalf("%+v %v", back, err)
	}
	RemoveLiveFiles(dir)
	if _, err := ReadLive(dir); err == nil {
		t.Fatal("live.json is still there")
	}
}

func TestLiveFilesRefused(t *testing.T) {
	for name, change := range map[string]func(*LiveInfo){
		"no claim page": func(i *LiveInfo) { i.ClaimPage = "" },
		"uuid 0":        func(i *LiveInfo) { i.NetworkUUID = "0" },
		"mainnet":       func(i *LiveInfo) { i.NetworkUUID = "11024959585341937636" },
		"no uuid":       func(i *LiveInfo) { i.NetworkUUID = "" },
		"no nodes":      func(i *LiveInfo) { i.Nodes = nil },
		"no token":      func(i *LiveInfo) { i.Token = "" },
	} {
		i := liveInfo()
		change(&i)
		dir := t.TempDir()
		if err := WriteLiveFiles(dir, i); err == nil {
			t.Errorf("%s: written", name)
		}
		if left, _ := os.ReadDir(dir); len(left) > 0 {
			t.Errorf("%s: %d files written", name, len(left))
		}
	}
}

func TestLiveHours(t *testing.T) {
	for in, want := range map[string]time.Duration{"": 8 * time.Hour, "2": 2 * time.Hour, "0.5": 30 * time.Minute, "1.5": 90 * time.Minute, "72": 72 * time.Hour} {
		got, err := LiveHours(in)
		if err != nil || got != want {
			t.Errorf("%q: %s %v", in, got, err)
		}
	}
	for _, in := range []string{"0", "-1", "inf", "NaN", "73", "1e9", "x"} {
		if d, err := LiveHours(in); err == nil {
			t.Errorf("%q taken as %s", in, d)
		}
	}
}

type fakeDiag struct {
	apidiag.API_DIAG
	uuid *int64
}

func (f fakeDiag) GetNodeInfo(context.Context, *apidiag.NodeInfoRequest) (*apidiag.NodeInfoRespone, error) {
	r := apidiag.NewNodeInfoRespone()
	r.Info = apidiag.NewNodeInfo()
	r.Info.NetworkUuid = f.uuid
	return r, nil
}

func serveDiag(t *testing.T, uuid *int64) string {
	socket, err := thrift.NewTServerSocket("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if err := socket.Listen(); err != nil {
		t.Fatal(err)
	}
	s := thrift.NewTSimpleServer4(apidiag.NewAPI_DIAGProcessor(fakeDiag{uuid: uuid}), socket,
		thrift.NewTBufferedTransportFactory(8192), thrift.NewTBinaryProtocolFactoryConf(nil))
	go func() { _ = s.AcceptLoop() }()
	t.Cleanup(func() { _ = s.Stop() })
	return socket.Addr().String()
}

func TestNodeUUID(t *testing.T) {
	id := int64(-59) // thrift has no uint64: 2^64-59 travels as -59
	got, err := NodeUUID(context.Background(), serveDiag(t, &id))
	if err != nil || got != 18446744073709551557 {
		t.Fatalf("%d %v", got, err)
	}
	zero := int64(0)
	for _, u := range []*int64{nil, &zero} {
		if got, err := NodeUUID(context.Background(), serveDiag(t, u)); err == nil {
			t.Errorf("uuid %d of a node that says none", got)
		}
	}
}

func TestSameUUID(t *testing.T) {
	hash := make([]byte, 32)
	binary.LittleEndian.PutUint64(hash, 18446744073709551557)
	if err := sameUUID(18446744073709551557, hash); err != nil {
		t.Error(err)
	}
	if err := sameUUID(18446744073709551556, hash); err == nil {
		t.Error("another uuid than that of block 1 passed")
	}
	if err := sameUUID(1, hash[:4]); err == nil {
		t.Error("a short hash passed")
	}
}

func TestCheckPrivate(t *testing.T) {
	if err := CheckPrivate(liveInfo(), 100); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		change func(*LiveInfo)
		head   int64
	}{
		"mainnet uuid":   {func(i *LiveInfo) { i.NetworkUUID = "11024959585341937636" }, 100},
		"a long chain":   {func(*LiveInfo) {}, maxTestHead + 1},
		"a remote node":  {func(i *LiveInfo) { i.Nodes[0].API = "172.17.0.2:9090" }, 100},
		"a remote diag":  {func(i *LiveInfo) { i.Nodes[0].Diag = "10.0.0.1:9401" }, 100},
		"a remote rpc":   {func(i *LiveInfo) { i.AnvilRPC = "http://10.0.0.2:8545" }, 100},
		"a remote anvil": {func(i *LiveInfo) { i.AnvilRPC = "https://polygon-rpc.com" }, 100},
		"another chain":  {func(i *LiveInfo) { i.ChainID = 137 }, 100},
	} {
		i := liveInfo()
		c.change(&i)
		if err := CheckPrivate(i, c.head); err == nil {
			t.Errorf("%s passed", name)
		}
	}
}

func TestDefaultFund(t *testing.T) {
	for ref, want := range map[string]units.CS{"0.02": 160 * cs, "0.03": 110 * cs, "0.021": 152_857_143} {
		p, err := units.ParseCsUSDC(ref)
		if err != nil {
			t.Fatal(err)
		}
		got, err := DefaultFundCS(p)
		if err != nil || got != want {
			t.Errorf("at %s: %d %v, want %d", ref, got, err, want)
		}
	}
	if _, err := DefaultFundCS(0); err == nil {
		t.Error("no price passed")
	}
}

// Owned finds what carries the network's mark and what those started, and nothing else.
func TestOwnedAndStop(t *testing.T) {
	dir := t.TempDir()
	mine := exec.Command("sh", "-c", "env -u E2E_LIVE_DIR sleep 60 & wait")
	mine.Env = append(os.Environ(), "E2E_LIVE_DIR="+dir)
	other := exec.Command("sleep", "60")
	other.Env = append(os.Environ(), "E2E_LIVE_DIR="+dir+"-other")
	for _, c := range []*exec.Cmd{mine, other} {
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Process.Kill() }()
	}
	done := make(chan error, 1)
	go func() { done <- mine.Wait() }()
	var got []int
	for range 100 {
		if got = Owned(dir); len(got) == 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(got) != 2 || !slices.Contains(got, mine.Process.Pid) || slices.Contains(got, other.Process.Pid) ||
		slices.Contains(got, os.Getpid()) {
		t.Fatalf("owned %v (mine %d, other %d)", got, mine.Process.Pid, other.Process.Pid)
	}
	if left := StopOwned(dir, 5*time.Second); len(left) > 0 {
		t.Fatalf("left %v", left)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still running")
	}
	if err := other.Process.Signal(os.Signal(nil)); err != nil && strings.Contains(err.Error(), "finished") {
		t.Fatal("the other network's process was ended")
	}
	if len(Owned(dir+"-other")) != 1 {
		t.Fatal("the other network's process is gone")
	}
}

func TestExposed(t *testing.T) {
	local, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	got, err := Exposed([]int{os.Getpid()})
	if err != nil || len(got) != 0 {
		t.Fatalf("loopback only: %v %v", got, err)
	}
	for _, addr := range []string{"0.0.0.0:0", "[::]:0"} {
		open, err := net.Listen("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		got, err = Exposed([]int{os.Getpid()})
		port := strconv.Itoa(open.Addr().(*net.TCPAddr).Port)
		open.Close()
		if err != nil || len(got) != 1 || !strings.HasSuffix(got[0], ":"+port) {
			t.Fatalf("%s: %v %v", addr, got, err)
		}
	}
	udp, err := net.ListenPacket("udp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	if got, err = Exposed([]int{os.Getpid()}); err != nil || len(got) != 1 {
		t.Fatalf("udp: %v %v", got, err)
	}
}

// The shim the network's nodes and executors run with: whatever they bind to "any" is bound on loopback.
func TestLoopbackShim(t *testing.T) {
	lib := filepath.Join(t.TempDir(), "loopback.so")
	if out, err := exec.Command("cc", "-shared", "-fPIC", "-O2", "-Wall", "-Werror", "-o", lib, "../loopback.c", "-ldl").
		CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	script := `
import socket
def bound(family, address, kind=socket.SOCK_STREAM, v6only=None):
    s = socket.socket(family, kind)
    if v6only is not None:
        s.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_V6ONLY, v6only)
    s.bind((address, 0))
    return s
print(bound(socket.AF_INET, "0.0.0.0").getsockname()[0])
print(bound(socket.AF_INET, "0.0.0.0", socket.SOCK_DGRAM).getsockname()[0])
print(bound(socket.AF_INET, "127.0.3.1").getsockname()[0])
print(bound(socket.AF_INET6, "::1").getsockname()[0])
s = bound(socket.AF_INET6, "::", v6only=0)
print(s.getsockname()[0])
s.listen()
c = socket.create_connection(("127.0.0.1", s.getsockname()[1]), timeout=5)
print("reached")
print(bound(socket.AF_INET6, "::", v6only=1).getsockname()[0])
`
	cmd := exec.Command("python3", "-I", "-c", script)
	cmd.Env = append(os.Environ(), "LD_PRELOAD="+lib)
	out, err := cmd.CombinedOutput()
	want := "127.0.0.1\n127.0.0.1\n127.0.3.1\n::1\n::ffff:127.0.0.1\nreached\n::1\n"
	if err != nil || string(out) != want {
		t.Fatalf("%v:\n%s", err, out)
	}
}

func TestSetMeta(t *testing.T) {
	page := `<meta name="bridge-chain-id" content="137">` + "\n" + `<meta name="bridge-vault" content="">`
	got := setMeta(setMeta(page, "bridge-chain-id", "31337"), "bridge-vault", "0xab")
	if got != `<meta name="bridge-chain-id" content="31337">`+"\n"+`<meta name="bridge-vault" content="0xab">` {
		t.Fatal(got)
	}
}

// One port serves the claim page and every relayer's files: a tunnel of it is enough.
func TestClaimPageServer(t *testing.T) {
	relayer := func(n string) *httptest.Server {
		s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "relayers.json") {
				_ = json.NewEncoder(w).Encode(map[string]any{"relayers": []map[string]any{
					{"id": 1, "url": "https://127.0.0.1:1111"}, {"id": 2, "url": "https://127.0.0.1:2222/"},
					{"id": 3, "url": "https://elsewhere.example"}}, "t": 2, "u": 3})
				return
			}
			_, _ = w.Write([]byte(n + " " + r.URL.Path))
		}))
		t.Cleanup(s.Close)
		return s
	}
	one, two := relayer("one"), relayer("two")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "claim.js"), []byte("the page"), 0o600); err != nil {
		t.Fatal(err)
	}
	// the two test servers share one certificate authority in httptest
	h := claimHandler(dir, "31337/reg", []claimRelayer{{"127.0.0.1:1111", one.URL}, {"127.0.0.1:2222", two.URL}},
		one.Client())
	page := httptest.NewServer(h)
	defer page.Close()
	get := func(path string) (int, string) {
		res, err := http.Get(page.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var b strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := res.Body.Read(buf)
			b.Write(buf[:n])
			if err != nil {
				return res.StatusCode, b.String()
			}
		}
	}
	if _, b := get("/claim/claim.js"); b != "the page" {
		t.Fatal(b)
	}
	if _, b := get("/31337/reg/claims/7.json"); b != "one /31337/reg/claims/7.json" {
		t.Fatal(b)
	}
	if _, b := get("/r2/31337/reg/claims/7.json"); b != "two /31337/reg/claims/7.json" {
		t.Fatal(b)
	}
	if code, _ := get("/r3/31337/reg/claims/7.json"); code != http.StatusNotFound {
		t.Fatal(code)
	}
	_, b := get("/31337/reg/relayers.json")
	var got struct {
		Relayers []struct {
			ID  int    `json:"id"`
			URL string `json:"url"`
		} `json:"relayers"`
		T int `json:"t"`
	}
	if err := json.Unmarshal([]byte(b), &got); err != nil {
		t.Fatal(err, b)
	}
	if got.T != 2 || len(got.Relayers) != 2 || got.Relayers[0].URL != page.URL+"/r1" || got.Relayers[1].URL != page.URL+"/r2" {
		t.Fatal(b)
	}
}

func TestHold(t *testing.T) {
	dir := t.TempDir()
	stop := filepath.Join(dir, "stop")
	fine := func() error { return nil }
	far := time.Now().Add(time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if why, err := Hold(ctx, stop, far, fine); err != nil || why != "signal" {
		t.Fatal(why, err)
	}
	if why, err := Hold(context.Background(), stop, time.Now().Add(100*time.Millisecond), fine); err != nil || why != "time limit" {
		t.Fatal(why, err)
	}
	if err := os.WriteFile(stop, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if why, err := Hold(context.Background(), stop, far, fine); err != nil || why != "stop" {
		t.Fatal(why, err)
	}
	if err := os.Remove(stop); err != nil {
		t.Fatal(err)
	}
	gone := func() error { return os.ErrClosed }
	ctx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if why, err := Hold(ctx, stop, far, gone); err == nil {
		t.Fatal("held a network that is gone:", why)
	}
}

func TestLiveStatusReady(t *testing.T) {
	good := func() LiveStatus {
		return LiveStatus{Heads: []int64{5, 5}, BandDay: 20000, Relayers: []LiveRelayer{{Running: true, Status: "Active"}},
			Left: time.Hour}
	}
	if err := good().Ready(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*LiveStatus){
		"a node silent":    func(s *LiveStatus) { s.Heads[1] = -1 },
		"no band":          func(s *LiveStatus) { s.BandDay = -1 },
		"a relayer down":   func(s *LiveStatus) { s.Relayers[0].Running = false },
		"a relayer out":    func(s *LiveStatus) { s.Relayers[0].Status = "Left" },
		"no relayers":      func(s *LiveStatus) { s.Relayers = nil },
		"an open listener": func(s *LiveStatus) { s.Exposed = []string{"tcp 0.0.0.0:9090"} },
		"the time is over": func(s *LiveStatus) { s.Left = 0 },
	} {
		s := good()
		change(&s)
		if err := s.Ready(); err == nil {
			t.Errorf("%s: ready", name)
		}
	}
}

func TestParseAsks(t *testing.T) {
	got, err := parseAsks("3|" + key32(7) + "|0.020000|401.000000|12\n9|" + key32(8) + "|0.021000|500.000000|13")
	if err != nil || len(got) != 2 || got[0] != (liveAsk{3, key32(7)}) || got[1] != (liveAsk{9, key32(8)}) {
		t.Fatalf("%v %v", got, err)
	}
	if got, err := parseAsks(""); err != nil || len(got) != 0 {
		t.Fatalf("an empty book: %v %v", got, err)
	}
	for _, bad := range []string{"x|a|b|c|d", "3"} {
		if _, err := parseAsks(bad); err == nil {
			t.Errorf("%q taken", bad)
		}
	}
}

// The prices of orders: from the reference up, never above the band's ceiling.
func TestOrderPrices(t *testing.T) {
	for _, c := range []struct {
		ref, ceil units.Price
		want      []string
	}{{20_000, 24_000, []string{"0.02", "0.021", "0.022"}}, {20_000, 20_500, []string{"0.02", "0.0205", "0.0205"}}} {
		got := orderPrices(c.ref, c.ceil)
		var want []units.Price
		for _, w := range c.want {
			p, err := units.ParseCsUSDC(w)
			if err != nil {
				t.Fatal(err)
			}
			want = append(want, p)
		}
		if !slices.Equal(got, want) {
			t.Errorf("ref %s ceil %s: %v", c.ref, c.ceil, got)
		}
	}
}

// A network is ready only with the bridge open.
func TestBridgeOpen(t *testing.T) {
	if err := bridgeOpen(false, "Normal"); err != nil {
		t.Fatal(err)
	}
	if bridgeOpen(true, "Normal") == nil || bridgeOpen(false, "AwaitingVault") == nil {
		t.Fatal("a closed bridge passed")
	}
}

// live.sh is run from anywhere, also through a link.
func TestLiveScriptFromAnywhere(t *testing.T) {
	script, err := filepath.Abs("../live.sh")
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(script); err != nil || st.Mode()&0o111 == 0 {
		t.Fatalf("live.sh is not executable: %v", err)
	}
	other := t.TempDir()
	link := filepath.Join(other, "live")
	if err := os.Symlink(script, link); err != nil {
		t.Fatal(err)
	}
	// the network of LIVE_DIR is found by the relayer-e2e its start built there: a stand-in says what it was run with
	dir, err := os.MkdirTemp("", "live")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	bin := filepath.Join(dir, "build", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "relayer-e2e"), []byte("#!/bin/sh\necho \"$E2E_REPO $*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	repo, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{script, link} {
		cmd := exec.Command(path, "orders")
		cmd.Dir, cmd.Env = other, append(os.Environ(), "LIVE_DIR="+dir)
		out, err := cmd.CombinedOutput()
		if want := repo + " live -dir " + dir + " orders\n"; err != nil || string(out) != want {
			t.Errorf("%s: %v %q, want %q", path, err, out, want)
		}
	}
}

// A process of the network that looks for the network's processes does not count itself: stop must not end it.
func TestOwnedNeverItself(t *testing.T) {
	if dir := os.Getenv("OWNED_CHILD_OF"); dir != "" {
		fmt.Println("self listed:", slices.Contains(Owned(dir), os.Getpid()))
		return
	}
	dir := t.TempDir()
	child := exec.Command(os.Args[0], "-test.run", "^TestOwnedNeverItself$", "-test.v")
	child.Env = append(os.Environ(), "E2E_LIVE_DIR="+dir, "OWNED_CHILD_OF="+dir)
	out, err := child.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "self listed: false") {
		t.Fatalf("%v: %s", err, out)
	}
}
