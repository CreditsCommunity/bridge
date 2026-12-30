// The private test network that stays up (relayer/e2e/live.sh): the network mode's bridge, held for people and for the
// wallet's tests. Its two files, its claim page on one port, the processes it owns and the commands on it.

package harness

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/apache/thrift/lib/go/thrift"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/apidiag"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	// mainnetUUID is mainnet's network uuid (the wallet's node.MainnetUUID): no command runs on it.
	mainnetUUID = 11024959585341937636
	// liveMark is the environment variable that marks every process of a live network. live.sh sets it for run.sh
	// only; what run.sh starts inherits it.
	liveMark = "E2E_LIVE_DIR"
	// maxLiveHours is the longest a network is held: it always has a limit.
	maxLiveHours = 72
)

// LiveNode is a node of a live network.
type LiveNode struct {
	API  string `json:"api"`
	Diag string `json:"diag"`
}

// LiveWithdrawal is the withdrawal the network leaves to be claimed.
type LiveWithdrawal struct {
	ID uint64 `json:"id"`
	To string `json:"to"`
}

// LiveInfo is live.json. It holds no private key.
type LiveInfo struct {
	NetworkUUID string            `json:"network_uuid"` // a uint64, in decimal: never a number of JSON
	Nodes       []LiveNode        `json:"nodes"`
	Relayers    []string          `json:"relayers"` // where each serves its files
	Contracts   map[string]string `json:"contracts"`
	Token       string            `json:"token"`
	Exchange    string            `json:"exchange"`
	Vault       string            `json:"vault"`
	USDC        string            `json:"usdc"`
	AnvilRPC    string            `json:"anvil_rpc"`
	ChainID     int               `json:"chain_id"`
	ClaimPage   string            `json:"claim_page"`
	DepositPage string            `json:"depositPage"`
	Ends        time.Time         `json:"ends"`
	Withdrawal  *LiveWithdrawal   `json:"test_withdrawal,omitempty"`
}

// walletEntry is one network of the file the wallet reads (internal/bridge/testnet.go of the wallet).
type walletEntry struct {
	Token     string `json:"token"`
	Exchange  string `json:"exchange"`
	Vault     string `json:"vault"`
	USDC      string `json:"usdc"`
	ClaimPage string `json:"claim_page"`
}

func writeWhole(dir, name string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, name+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // gone once renamed
	_, err = f.Write(append(data, '\n'))
	if err = errors.Join(err, f.Chmod(0o644), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

// WriteLiveFiles writes wallet-testnet.json and then live.json, each whole: live.json says the network is ready.
func WriteLiveFiles(dir string, i LiveInfo) error {
	uuid, err := strconv.ParseUint(i.NetworkUUID, 10, 64)
	if err != nil || uuid == 0 || uuid == mainnetUUID {
		return fmt.Errorf("network uuid %q: not that of a private network", i.NetworkUUID)
	}
	if len(i.Nodes) == 0 || i.Token == "" || i.Exchange == "" || i.Vault == "" || i.USDC == "" || i.ClaimPage == "" {
		return errors.New("the network's files want its nodes, Token, Exchange, vault, USDC and claim page")
	}
	i.Vault, i.USDC = strings.ToLower(i.Vault), strings.ToLower(i.USDC)
	wallet := map[string]walletEntry{strconv.FormatUint(uuid, 10): {i.Token, i.Exchange, i.Vault, i.USDC, i.ClaimPage}}
	if err := writeWhole(dir, "wallet-testnet.json", wallet); err != nil {
		return err
	}
	return writeWhole(dir, "live.json", i)
}

// ReadLive is live.json of dir.
func ReadLive(dir string) (LiveInfo, error) {
	var i LiveInfo
	data, err := os.ReadFile(filepath.Join(dir, "live.json"))
	if err != nil {
		return i, fmt.Errorf("no network is ready in %s: %w", dir, err)
	}
	return i, json.Unmarshal(data, &i)
}

// RemoveLiveFiles takes both files away: the network is no longer there to be used.
func RemoveLiveFiles(dir string) {
	_ = os.Remove(filepath.Join(dir, "live.json"))
	_ = os.Remove(filepath.Join(dir, "wallet-testnet.json"))
}

// LiveHours is E2E_LIVE_HOURS: how long the network is held. 8 when empty, and always a limit.
func LiveHours(s string) (time.Duration, error) {
	if s == "" {
		return 8 * time.Hour, nil
	}
	h, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(h) || h <= 0 || h > maxLiveHours {
		return 0, fmt.Errorf("E2E_LIVE_HOURS %q: a number of hours above 0, at most %d", s, maxLiveHours)
	}
	return time.Duration(h * float64(time.Hour)), nil
}

// NodeUUID is the network uuid the node's diagnostic API reports (NodeInfo.networkUuid).
func NodeUUID(ctx context.Context, diag string) (uint64, error) {
	conf := &thrift.TConfiguration{ConnectTimeout: 10 * time.Second, SocketTimeout: 30 * time.Second}
	trans := thrift.NewTBufferedTransport(thrift.NewTSocketConf(diag, conf), 8192)
	if err := trans.Open(); err != nil {
		return 0, err
	}
	defer trans.Close()
	r, err := apidiag.NewAPI_DIAGClientFactory(trans, thrift.NewTBinaryProtocolFactoryConf(conf)).
		GetNodeInfo(ctx, &apidiag.NodeInfoRequest{})
	if err != nil {
		return 0, fmt.Errorf("GetNodeInfo of %s: %w", diag, err)
	}
	if r == nil || r.Info == nil || r.Info.NetworkUuid == nil || *r.Info.NetworkUuid == 0 {
		return 0, fmt.Errorf("the node at %s reports no network uuid", diag)
	}
	// thrift has no uint64: the same 64 bits travel as an i64
	return uint64(*r.Info.NetworkUuid), nil
}

// sameUUID checks the diagnostic API against the chain: the uuid is the first 8 bytes of block 1's hash.
func sameUUID(uuid uint64, block1 []byte) error {
	if len(block1) < 8 || binary.LittleEndian.Uint64(block1) != uuid {
		return fmt.Errorf("the node reports network uuid %d, which its block 1 (%x) does not give", uuid, block1)
	}
	return nil
}

func onLoopback(address string) bool {
	host, _, err := net.SplitHostPort(address)
	ip := net.ParseIP(host)
	return err == nil && ip != nil && ip.IsLoopback()
}

// CheckPrivate refuses everything that is not a private test network on this machine; head is its last block.
func CheckPrivate(i LiveInfo, head int64) error {
	uuid, err := strconv.ParseUint(i.NetworkUUID, 10, 64)
	if err != nil || uuid == 0 || uuid == mainnetUUID {
		return fmt.Errorf("network uuid %q: not a private test network, nothing is sent", i.NetworkUUID)
	}
	if i.ChainID != chainID || len(i.Nodes) == 0 {
		return fmt.Errorf("chain id %d: not a private test network, nothing is sent", i.ChainID)
	}
	rpcURL, err := url.Parse(i.AnvilRPC)
	if err != nil || rpcURL.Scheme != "http" || !onLoopback(rpcURL.Host) {
		return fmt.Errorf("Anvil at %q is not on this machine, nothing is sent", i.AnvilRPC)
	}
	for _, n := range i.Nodes {
		if !onLoopback(n.API) || !onLoopback(n.Diag) {
			return fmt.Errorf("the node %s (diag %s) is not on this machine, nothing is sent", n.API, n.Diag)
		}
	}
	return testChain(head)
}

// DefaultFundCS is what fund sends when no amount is given: the CS of 3 csUSDC at the reference price, and 10 CS.
func DefaultFundCS(ref units.Price) (units.CS, error) {
	if ref <= 0 {
		return 0, errors.New("Exchange holds no reference price")
	}
	const threeUsdc = 3_000_000
	return units.CS((threeUsdc*int64(cs)+int64(ref)-1)/int64(ref)) + 10*cs, nil
}

// ---- the processes -----------------------------------------------------------------------------------------------

type liveProc struct {
	pid, ppid int
	start     string // its start time: a pid used again is another process
	zombie    bool
}

func procOf(pid int) (liveProc, bool) {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return liveProc{}, false
	}
	// the fields after the last ")", which ends the command's name: state ppid ... starttime (the 22nd of all)
	f := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	if len(f) < 20 {
		return liveProc{}, false
	}
	ppid, _ := strconv.Atoi(f[1])
	return liveProc{pid: pid, ppid: ppid, start: f[19], zombie: f[0] == "Z"}, true
}

// Owned are the processes of the live network of dir: those that carry its mark and those they started. Never this
// process or what started it.
func Owned(dir string) []int {
	entries, _ := os.ReadDir("/proc")
	all := map[int]liveProc{}
	marked := map[int]bool{}
	mark := []byte(liveMark + "=" + dir)
	for _, d := range entries {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		p, ok := procOf(pid)
		if !ok || p.zombie {
			continue
		}
		all[pid] = p
		if env, err := os.ReadFile("/proc/" + d.Name() + "/environ"); err == nil {
			marked[pid] = slices.ContainsFunc(bytes.Split(env, []byte{0}), func(v []byte) bool { return bytes.Equal(v, mark) })
		}
	}
	for more := true; more; {
		more = false
		for pid, p := range all {
			if !marked[pid] && marked[p.ppid] {
				marked[pid], more = true, true
			}
		}
	}
	for pid := os.Getpid(); pid > 1; pid = all[pid].ppid {
		delete(marked, pid)
	}
	var out []int
	for pid, m := range marked {
		if m {
			out = append(out, pid)
		}
	}
	slices.Sort(out)
	return out
}

// StopOwned ends the network's processes: SIGTERM, after wait SIGKILL. It returns those still there.
func StopOwned(dir string, wait time.Duration) []int {
	seen := map[int]string{} // pid: start time, so that a child whose parent has gone is not forgotten
	left := func() (out []int) {
		for _, pid := range Owned(dir) {
			if p, ok := procOf(pid); ok {
				seen[pid] = p.start
			}
		}
		for pid, start := range seen {
			if p, ok := procOf(pid); ok && !p.zombie && p.start == start {
				out = append(out, pid)
			}
		}
		slices.Sort(out)
		return out
	}
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		for _, pid := range left() {
			_ = syscall.Kill(pid, sig)
		}
		for until := time.Now().Add(wait); len(left()) > 0 && time.Now().Before(until); {
			time.Sleep(100 * time.Millisecond)
		}
	}
	return left()
}

// Exposed are the listening sockets of pids that are not on loopback, as "tcp 0.0.0.0:9090".
func Exposed(pids []int) ([]string, error) {
	inodes := map[string]bool{}
	for _, pid := range pids {
		dir := "/proc/" + strconv.Itoa(pid) + "/fd/"
		fds, _ := os.ReadDir(dir) // a process that has gone has none
		for _, fd := range fds {
			if to, err := os.Readlink(dir + fd.Name()); err == nil && strings.HasPrefix(to, "socket:[") {
				inodes[strings.TrimSuffix(strings.TrimPrefix(to, "socket:["), "]")] = true
			}
		}
	}
	var out []string
	// 0A is a listening TCP socket, 07 a UDP socket with no peer: one that takes what anyone sends
	for name, state := range map[string]string{"tcp": "0A", "tcp6": "0A", "udp": "07", "udp6": "07"} {
		f, err := os.Open("/proc/net/" + name)
		if err != nil {
			return nil, err
		}
		lines := bufio.NewScanner(f)
		for lines.Scan() {
			x := strings.Fields(lines.Text())
			if len(x) < 10 || x[3] != state || !inodes[x[9]] {
				continue
			}
			address, err := procAddress(x[1])
			if err != nil {
				f.Close()
				return nil, err
			}
			if !address.Addr().Unmap().IsLoopback() {
				out = append(out, strings.TrimSuffix(name, "6")+" "+address.String())
			}
		}
		if err := errors.Join(lines.Err(), f.Close()); err != nil {
			return nil, err
		}
	}
	slices.Sort(out)
	return out, nil
}

// procAddress reads "0100007F:1F90": the address as 32-bit words in the host's (little-endian) order.
func procAddress(s string) (netip.AddrPort, error) {
	host, port, _ := strings.Cut(s, ":")
	b, err := hex.DecodeString(host)
	p, perr := strconv.ParseUint(port, 16, 16)
	if err != nil || perr != nil || (len(b) != 4 && len(b) != 16) {
		return netip.AddrPort{}, fmt.Errorf("/proc/net holds the address %q", s)
	}
	for i := 0; i < len(b); i += 4 {
		slices.Reverse(b[i : i+4])
	}
	a, _ := netip.AddrFromSlice(b)
	return netip.AddrPortFrom(a, uint16(p)), nil
}

// ---- the book ----------------------------------------------------------------------------------------------------

// liveAsk is an open ask of Exchange's book.
type liveAsk struct {
	id    int64
	owner string // base58
}

// parseAsks reads getAsks: a line id|owner|price|remaining|at of each.
func parseAsks(text string) ([]liveAsk, error) {
	var out []liveAsk
	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "|")
		id, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil || len(f) != 5 {
			return nil, fmt.Errorf("getAsks answered the line %q", line)
		}
		out = append(out, liveAsk{id, f[1]})
	}
	return out, nil
}

// asks are the first 100 of the book, which is more than a test network ever holds.
func (e *Env) asks(ctx context.Context) ([]liveAsk, error) {
	exchange, err := Key(e.Contracts.Exchange)
	if err != nil {
		return nil, err
	}
	v, err := e.Credits.Node.Read(ctx, e.Master.Public(), exchange, "getAsks", credits.VInt(100))
	if err != nil {
		return nil, fmt.Errorf("getAsks: %w", err)
	}
	if v == nil || v.VString == nil {
		return nil, fmt.Errorf("getAsks answered %v", v)
	}
	return parseAsks(*v.VString)
}

// EmptyBook cancels the asks of the harness' own wallets and fails if any offer is left. It returns how many it
// cancelled.
func (e *Env) EmptyBook(ctx context.Context, owners ...Wallet) (int, error) {
	list, err := e.asks(ctx)
	if err != nil {
		return 0, err
	}
	for _, a := range list {
		i := slices.IndexFunc(owners, func(w Wallet) bool { return w.B58() == a.owner })
		if i < 0 {
			return 0, fmt.Errorf("the ask %d is of %s, not a wallet of the harness", a.id, a.owner)
		}
		if err := e.Call(ctx, owners[i], e.Contracts.Exchange, "cancelAsk", credits.VLong(a.id)); err != nil {
			return 0, err
		}
	}
	return len(list), e.wait(ctx, 2*time.Minute, "the book to be empty", func() (bool, error) {
		left, err := e.asks(ctx)
		return err == nil && len(left) == 0, err
	})
}

// orderAmount is what each ask of orders offers.
const orderAmount = 500 * cs

// orderPrices are the reference price and two above it, 5 % and 10 %, none above the band's ceiling.
func orderPrices(ref, ceil units.Price) []units.Price {
	return []units.Price{ref, min(ref+ref/20, ceil), min(ref+ref/10, ceil)}
}

// PlaceOrders offers CS for sale from a wallet of the harness, which the deployer funds as needed.
func (e *Env) PlaceOrders(ctx context.Context) ([]units.Price, error) {
	band, err := e.Ten.Exchange.HeldBand(ctx)
	if err != nil || band.Day < 0 {
		return nil, fmt.Errorf("Exchange holds no band: %w", err)
	}
	seller := TestWallet("live seller")
	prices := orderPrices(band.Ref, band.Ceil)
	need := units.CS(len(prices))*orderAmount + 10*cs // and the fees
	have, err := e.Credits.Node.Balance(ctx, seller.Public())
	if err != nil {
		return nil, err
	}
	if have < need {
		if err := e.Credits.Transfer(ctx, e.Master, seller.Public(), need-have); err != nil {
			return nil, err
		}
	}
	for _, p := range prices {
		if err := e.Ask(ctx, seller, orderAmount, p.String()); err != nil {
			return nil, err
		}
	}
	return prices, nil
}

// bridgeOpen says why the bridge takes no user's operation.
func bridgeOpen(vaultPaused bool, registry string) error {
	if vaultPaused || registry != "Normal" {
		return fmt.Errorf("the bridge is not open: vault paused %t, Registry %q", vaultPaused, registry)
	}
	return nil
}

// ---- holding -----------------------------------------------------------------------------------------------------

// holdFailures is how many checks in a row the network may fail before the hold ends.
const holdFailures = 10

// Hold waits until ctx ends (a signal), stopFile is there, until passes, or alive has failed for too long. It returns
// which.
func Hold(ctx context.Context, stopFile string, until time.Time, alive func() error) (string, error) {
	limit := time.NewTimer(time.Until(until))
	defer limit.Stop()
	for failed := 0; ; {
		if ctx.Err() != nil {
			return "signal", nil
		}
		if _, err := os.Stat(stopFile); err == nil {
			return "stop", nil
		}
		if err := alive(); err == nil {
			failed = 0
		} else if failed++; failed >= holdFailures {
			return "", fmt.Errorf("the network is gone: %w", err)
		}
		select {
		case <-ctx.Done():
		case <-limit.C:
			return "time limit", nil
		case <-time.After(time.Second):
		}
	}
}

// ---- the status ---------------------------------------------------------------------------------------------------

// LiveRelayer is what a relayer says of itself.
type LiveRelayer struct {
	Running bool   `json:"running"`
	Status  string `json:"status"`
}

// LiveStatus is what status shows.
type LiveStatus struct {
	Heads         []int64       `json:"nodeHeads"` // -1: the node does not answer
	Relayers      []LiveRelayer `json:"relayers"`
	BandDay       int64         `json:"bandDay"`
	VaultPaused   bool          `json:"vaultPaused"`
	RegistryState string        `json:"registryState"`
	OpenAsks      int           `json:"openAsks"` // the offers in Exchange's book
	Exposed       []string      `json:"listeningBeyondLoopback"`
	Left          time.Duration `json:"-"`
	HoursLeft     float64       `json:"hoursLeft"`
	DepositPage   string        `json:"depositPage"`
}

// Ready says why the network cannot be traded on, nil when it can.
func (s LiveStatus) Ready() error {
	var errs []error
	for i, h := range s.Heads {
		if h < 0 {
			errs = append(errs, fmt.Errorf("node %d does not answer", i+1))
		}
	}
	if s.BandDay < 0 {
		errs = append(errs, errors.New("Exchange holds no band"))
	}
	if len(s.Relayers) == 0 {
		errs = append(errs, errors.New("no relayer"))
	}
	for i, r := range s.Relayers {
		if !r.Running || r.Status != "Active" {
			errs = append(errs, fmt.Errorf("relayer %d: running %t, status %q", i+1, r.Running, r.Status))
		}
	}
	if len(s.Exposed) > 0 {
		errs = append(errs, fmt.Errorf("listening beyond loopback: %v", s.Exposed))
	}
	if s.Left <= 0 {
		errs = append(errs, errors.New("the time of the network is over"))
	}
	return errors.Join(errs...)
}

// ---- the claim page ---------------------------------------------------------------------------------------------

// setMeta sets the content of the meta tag name of a page.
func setMeta(page, name, value string) string {
	open := `<meta name="` + name + `" content="`
	before, after, ok := strings.Cut(page, open)
	if !ok {
		return page
	}
	_, rest, ok := strings.Cut(after, `"`)
	if !ok {
		return page
	}
	return before + open + value + `"` + rest
}

// claimPageCopy copies the claim page into dir, configured for this bridge.
func claimPageCopy(from, dir string, metas map[string]string) error {
	return filepath.WalkDir(from, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dir, rel), 0o755)
		}
		if strings.HasSuffix(rel, ".test.mjs") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.HasSuffix(rel, ".html") {
			page := string(data)
			for name, value := range metas {
				page = setMeta(page, name, value)
			}
			data = []byte(page)
		}
		return os.WriteFile(filepath.Join(dir, rel), data, 0o644)
	})
}

// claimRelayer is a relayer behind the claim page's server: the address it names in relayers.json and its base URL.
type claimRelayer struct{ listen, url string }

// claimHandler serves the claim page of dir at /claim/ and, on the same port, every relayer's files: the relayers'
// certificates are of the harness' own authority and their ports are many, which no browser through a tunnel takes.
// tree is "<chain id>/<registry>". The page takes only signatures of the vault's signers, whoever serves them.
func claimHandler(dir, tree string, relayers []claimRelayer, client *http.Client) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/claim/", http.StripPrefix("/claim/", http.FileServer(http.Dir(dir))))
	for i, r := range relayers {
		to, err := url.Parse(r.url)
		if err != nil {
			continue
		}
		proxy := &httputil.ReverseProxy{Transport: client.Transport, Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(to)
		}}
		prefix := "/r" + strconv.Itoa(i+1)
		mux.Handle(prefix+"/", http.StripPrefix(prefix, proxy))
		if i == 0 {
			mux.Handle("/"+tree+"/", proxy)
		}
	}
	mux.HandleFunc("/"+tree+"/relayers.json", func(w http.ResponseWriter, req *http.Request) {
		if len(relayers) == 0 {
			http.NotFound(w, req)
			return
		}
		list, err := rewrittenRelayers(req, relayers[0].url+"/"+tree+"/relayers.json", relayers, client)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(list)
	})
	return mux
}

// rewrittenRelayers is relayers.json with each relayer's URL on this server.
func rewrittenRelayers(req *http.Request, from string, relayers []claimRelayer, client *http.Client) (map[string]any, error) {
	get, err := http.NewRequestWithContext(req.Context(), http.MethodGet, from, nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(get)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var file map[string]any
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&file); err != nil {
		return nil, err
	}
	entries, _ := file["relayers"].([]any)
	kept := []any{}
	for _, x := range entries {
		entry, _ := x.(map[string]any)
		raw, _ := entry["url"].(string)
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		if i := slices.IndexFunc(relayers, func(r claimRelayer) bool { return r.listen == u.Host }); i >= 0 {
			entry["url"] = "http://" + req.Host + "/r" + strconv.Itoa(i+1)
			kept = append(kept, entry)
		}
	}
	file["relayers"] = kept
	return file, nil
}

// ---- the network of a suite ---------------------------------------------------------------------------------------

// GoLive makes the running bridge of the network mode a live network of dir: the claim page on port, and, once the
// network can trade and nothing of it listens beyond loopback, its two files. ends is when the hold ends.
func (e *Env) GoLive(ctx context.Context, dir string, port int, ends time.Time, withdrawal *LiveWithdrawal) (LiveInfo, error) {
	var none LiveInfo
	if e.net == nil {
		return none, errors.New("a live network is one of the network mode")
	}
	var nodes []LiveNode
	for i, api := range e.net.apis {
		nodes = append(nodes, LiveNode{API: api, Diag: "127.0.0.1:" + strconv.Itoa(9401+i)})
	}
	uuid, err := NodeUUID(ctx, nodes[0].Diag)
	if err != nil {
		return none, err
	}
	first, err := e.Credits.Node.Block(ctx, 1)
	if err != nil {
		return none, err
	}
	if err := sameUUID(uuid, first.Hash); err != nil {
		return none, err
	}
	band, err := e.Ten.Exchange.HeldBand(ctx)
	if err != nil || band.Day < 0 {
		return none, fmt.Errorf("Exchange holds no band (day %d): %w", band.Day, err)
	}
	if got := len(e.RunningRelayers()); got != len(e.Relayers) {
		return none, fmt.Errorf("%d of %d relayers run", got, len(e.Relayers))
	}
	paused, err := e.VaultPaused(ctx)
	if err != nil {
		return none, err
	}
	state, err := e.registryState(ctx)
	if err != nil {
		return none, err
	}
	if err := bridgeOpen(paused, state); err != nil {
		return none, err
	}
	if left, err := e.asks(ctx); err != nil || len(left) > 0 {
		return none, fmt.Errorf("the book holds %d offers: %w", len(left), err)
	}
	c := e.Contracts
	page := filepath.Join(dir, "claim")
	if err := claimPageCopy(filepath.Join(e.opts.repo, "relayer", "claimpage"), page, map[string]string{
		"bridge-chain-id": strconv.Itoa(chainID), "bridge-vault": e.Vault.Hex(), "bridge-registry": c.Registry,
		"bridge-token": c.Token, "bridge-contracts": strings.Join(e.Contracts10(), " ")}); err != nil {
		return none, err
	}
	var listens []string
	var relayers []claimRelayer
	for _, f := range e.founders[:len(e.Relayers)] {
		listens = append(listens, f.spec.Listen)
		relayers = append(relayers, claimRelayer{f.spec.Listen, "https://" + f.spec.Listen})
	}
	address := "127.0.0.1:" + strconv.Itoa(port)
	l, err := net.Listen("tcp", address)
	if err != nil {
		return none, err
	}
	s := &http.Server{Handler: claimHandler(page, strconv.Itoa(chainID)+"/"+c.Registry, relayers, e.HTTPClient()),
		ReadHeaderTimeout: time.Minute}
	go func() { _ = s.Serve(l) }()
	e.servers = append(e.servers, s)
	exposed, err := Exposed(append(Owned(dir), os.Getpid()))
	if err != nil || len(exposed) > 0 {
		return none, fmt.Errorf("listening beyond loopback: %v %w", exposed, err)
	}
	names := []string{"registry", "bonds", "token", "mint", "custody", "exchange", "attest", "tally", "gov", "rewards"}
	contracts := map[string]string{}
	for i, a := range e.Contracts10() {
		contracts[names[i]] = a
	}
	info := LiveInfo{NetworkUUID: strconv.FormatUint(uuid, 10), Nodes: nodes, Relayers: listens, Contracts: contracts,
		Token: c.Token, Exchange: c.Exchange, Vault: strings.ToLower(e.Vault.Hex()), USDC: e.usdc(), AnvilRPC: e.Anvil.URL,
		ChainID: chainID, ClaimPage: "http://" + address + "/claim/",
		DepositPage: "http://" + address + "/claim/deposit.html", Ends: ends.UTC().Truncate(time.Second),
		Withdrawal: withdrawal}
	return info, WriteLiveFiles(dir, info)
}

// ---- the commands on a running network ----------------------------------------------------------------------------

// OpenLive is the running network of dir as a command reads and uses it: repo is the bridge's checkout and bin the
// directory of the relayer binary. It refuses anything but a private network before it reads a key.
func OpenLive(ctx context.Context, dir, repo, bin string) (*Env, LiveInfo, error) {
	info, err := ReadLive(dir)
	if err != nil {
		return nil, info, err
	}
	if err := CheckPrivate(info, 0); err != nil {
		return nil, info, err
	}
	node := credits.Dial(info.Nodes[0].API, 2*time.Minute)
	sync, err := node.Sync(ctx)
	if err != nil {
		return nil, info, err
	}
	if err := CheckPrivate(info, sync.LastBlock); err != nil {
		return nil, info, err
	}
	work := filepath.Join(dir, "net", "e2e")
	master, err := keys.LoadNodeKey(filepath.Join(work, "deployer.key"))
	if err != nil {
		return nil, info, err
	}
	e := &Env{Work: work, Mode: "network", Master: master, caPEM: filepath.Join(work, "ca.pem"),
		opts: options{repo: repo, bin: bin}, contracts: info.Contracts, Facts: map[string]any{},
		Vault: common.HexToAddress(info.Vault), USDC: common.HexToAddress(info.USDC),
		Credits:  &Credits{Node: node, Addr: info.Nodes[0].API, Master: master, confirm: true},
		Relayers: make([]*Proc, len(info.Relayers))}
	for i, listen := range info.Relayers {
		e.founders = append(e.founders, &founder{conf: filepath.Join(work, "conf", fmt.Sprintf("r%d.toml", i+1)),
			spec: configSpec{Listen: listen}})
	}
	e.Contracts.Registry, e.Contracts.Bonds = info.Contracts["registry"], info.Contracts["bonds"]
	e.Contracts.Token, e.Contracts.Mint = info.Contracts["token"], info.Contracts["mint"]
	e.Contracts.Custody, e.Contracts.Exchange = info.Contracts["custody"], info.Contracts["exchange"]
	e.Contracts.Attest, e.Contracts.Tally = info.Contracts["attest"], info.Contracts["tally"]
	e.Contracts.Gov, e.Contracts.Rewards = info.Contracts["gov"], info.Contracts["rewards"]
	if err := e.buildTen(); err != nil {
		return nil, info, err
	}
	a := &Anvil{URL: info.AnvilRPC}
	if a.rpc, err = rpc.Dial(a.URL); err != nil {
		return nil, info, err
	}
	var accounts []common.Address
	if err := a.call(ctx, &accounts, "eth_accounts"); err != nil || len(accounts) == 0 {
		return nil, info, fmt.Errorf("Anvil names no account: %w", err)
	}
	a.dev, e.Anvil = accounts[0], a
	out := filepath.Join(repo, "contracts", "evm", "out")
	if e.usdcABI, err = loadABI(out, "MockUsdc.sol", "MockUsdc"); err != nil {
		return nil, info, err
	}
	e.vaultABI, err = loadABI(out, "UsdcVault.sol", "UsdcVault")
	return e, info, err
}

func loadABI(out, file, name string) (abi.ABI, error) {
	data, err := os.ReadFile(filepath.Join(out, file, name+".json"))
	if err != nil {
		return abi.ABI{}, err
	}
	var art artifact
	if err := json.Unmarshal(data, &art); err != nil {
		return abi.ABI{}, err
	}
	return abi.JSON(bytes.NewReader(art.ABI))
}

// Status is what status shows of the live network of dir.
func (e *Env) Status(ctx context.Context, dir string, info LiveInfo) (LiveStatus, error) {
	s := LiveStatus{Left: time.Until(info.Ends), BandDay: -1, DepositPage: info.DepositPage}
	s.HoursLeft = math.Round(s.Left.Hours()*100) / 100
	for _, n := range info.Nodes {
		head := int64(-1)
		if sync, err := credits.Dial(n.API, 30*time.Second).Sync(ctx); err == nil {
			head = sync.LastBlock
		}
		s.Heads = append(s.Heads, head)
	}
	for i := range info.Relayers {
		var r LiveRelayer
		if out, err := e.Ctl(ctx, i, "status"); err == nil {
			var status control.Status
			if err := json.Unmarshal(out, &status); err != nil {
				return s, fmt.Errorf("ctl status printed %q: %w", out, err)
			}
			r.Running = true
			if status.Relayer != nil {
				r.Status = status.Relayer.Status
			}
		}
		s.Relayers = append(s.Relayers, r)
	}
	band, err := e.Ten.Exchange.HeldBand(ctx)
	if err != nil {
		return s, err
	}
	s.BandDay = band.Day
	if s.VaultPaused, err = e.VaultPaused(ctx); err != nil {
		return s, err
	}
	if s.RegistryState, err = e.registryState(ctx); err != nil {
		return s, err
	}
	asks, err := e.asks(ctx)
	if err != nil {
		return s, err
	}
	s.OpenAsks = len(asks)
	s.Exposed, err = Exposed(Owned(dir))
	return s, err
}

// ClaimFrom claims withdrawal id with the claim page's code, from the files served at root, sent from the account
// from.
func (e *Env) ClaimFrom(ctx context.Context, root string, id uint64, from PolygonUser) (PageClaim, error) {
	return e.pageClaim(ctx, root, id, from)
}

// FiguresOf is the load of the machine from from to to, by the samples a run has written at path.
func FiguresOf(path string, from, to time.Time) (MachineSummary, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return MachineSummary{}, err
	}
	var samples []Sample
	for _, line := range bytes.Split(data, []byte("\n")) {
		var x Sample
		if len(line) > 0 && json.Unmarshal(line, &x) == nil { // the last line may be in the writing
			samples = append(samples, x)
		}
	}
	m := summarize(samples, from, to)
	if m.Samples == 0 {
		return m, fmt.Errorf("%s holds no sample from %s to %s", path, from, to)
	}
	return m, nil
}
