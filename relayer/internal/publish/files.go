// Package publish writes the files a relayer publishes, serves them read-only, fetches those of its peers and
// reads the signatures posted through Registry's post.
//
// Files live under <root>/<chainId>/<registry base58>/ (plan, Decision 23). Every name is built from a checked
// value, and only the path shapes of publishedShape are ever written or served.
package publish

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// The sources of the archive/ tree. SourceWithdrawals is Custody's, which has bucket roots.
const (
	SourceBurns       = "burns"
	SourceCredits     = "credits"
	SourceDebits      = "debits"
	SourceOrders      = "orders"
	SourceFalseClaims = "falseclaims"
	SourceDigests     = "digests"
	SourceSignerSets  = "signersets"
	SourceWithdrawals = "withdrawals"
)

var sources = []string{SourceBurns, SourceCredits, SourceDebits, SourceOrders, SourceFalseClaims, SourceDigests,
	SourceSignerSets, SourceWithdrawals}

// updateKinds are the kinds of evm.SignedUpdate that are published; claims have their own tree.
var updateKinds = []string{"signerset", "founderremoval", "founderremovalcancel", "whitelist", "cap", "pause",
	"unpause", "block", "migration", "gasparams", "mindeposit"}

const (
	indexIDs   = 2048    // ids kept in claims/index.json
	maxOwnRead = 1 << 20 // of a file read back by a Get
	maxVersion = 80
)

// ErrNotFinal is a record that is not yet deep enough to be published.
var ErrNotFinal = errors.New("publish: record not final")

var errName = errors.New("publish: not a publishable name")

// CertFile is one relayer's signature of one certificate: certs/<type>/<key>.json.
type CertFile struct {
	Type       string `json:"type"`
	Key        string `json:"key"`
	StructHash string `json:"structHash"`
	Fields     string `json:"fields"`
	Payload    string `json:"payload"`
	Signer     string `json:"signer"`
	Signature  string `json:"signature"`
	Version    string `json:"version"`
}

// ClaimFile is one relayer's signature of one vault claim: claims/<id>.json. Ids and amounts are decimal
// text (amounts in 10^-6 USDC), hashes 0x hex.
type ClaimFile struct {
	ChainID          string `json:"chainId"`
	Vault            string `json:"vault"`
	WithdrawalID     string `json:"withdrawalId"`
	Kind             uint8  `json:"kind"`
	To               string `json:"to"`
	Amount           string `json:"amount"`
	CreditsTo        string `json:"creditsTo"`
	Fallback         string `json:"fallback"`
	Signer           string `json:"signer"`
	Signature        string `json:"signature"`
	ClaimHash        string `json:"claimHash"`
	CreditsBlock     int64  `json:"creditsBlock"`
	CreditsBlockHash string `json:"creditsBlockHash"`
	Version          string `json:"version"`
}

// WithdrawalFile is a Custody record with its block: withdrawals/<id>.json.
type WithdrawalFile struct {
	ChainID          string `json:"chainId"`
	WithdrawalID     string `json:"withdrawalId"`
	Kind             uint8  `json:"kind"`
	To               string `json:"to"`
	Amount           string `json:"amount"`
	CreditsTo        string `json:"creditsTo"`
	Fallback         string `json:"fallback"`
	ClaimHash        string `json:"claimHash"`
	CreditsBlock     int64  `json:"creditsBlock"`
	CreditsBlockHash string `json:"creditsBlockHash"`
	Version          string `json:"version"`
}

// ArchiveFile is an archived source record: archive/<source>/<id>.json.
type ArchiveFile struct {
	Source string          `json:"source"`
	ID     uint64          `json:"id"`
	Record json.RawMessage `json:"record"`
	Seq    int64           `json:"seq"`
}

// RootFile is a bucket root: archive/<source>/roots/<bucket>.json.
type RootFile struct {
	Source  string `json:"source"`
	Bucket  uint64 `json:"bucket"`
	Root    string `json:"root"`
	Version string `json:"version"`
}

// DigestFile is a relayer's state digest of a period: digests/<period>.json.
type DigestFile struct {
	Period    uint64            `json:"period"`
	Values    map[string]string `json:"values"`
	Invariant bool              `json:"invariant"`
	Digest    string            `json:"digest"`
	POL       map[string]string `json:"pol"` // of the Polygon wallet and of the submitter
	Version   string            `json:"version"`
}

// UpdateFile is one relayer's signature of a vault update: updates/<kind>-<nonce>.json.
type UpdateFile struct {
	Kind        string          `json:"kind"`
	Nonce       uint64          `json:"nonce"`
	Message     json.RawMessage `json:"message"` // typed data
	MessageHash string          `json:"messageHash"`
	Signer      string          `json:"signer"`
	Signature   string          `json:"signature"`
}

// Evidence is what a watchdog check saw: evidence/<atMs>.json.
type Evidence struct {
	Check        string            `json:"check"`
	Critical     bool              `json:"critical"`
	Details      map[string]string `json:"details"`
	CreditsHead  int64             `json:"creditsHead"`
	PolygonBlock uint64            `json:"polygonBlock"`
	AtMs         int64             `json:"atMs"`
}

// Status is status.json.
type Status struct {
	Alarms   []string `json:"alarms"`
	Watchdog string   `json:"watchdog"`
	// Waits are the watchdog's checks that are not complete yet; while there are any, nothing is signed.
	Waits []StatusWait `json:"waits,omitempty"`
	// Phase is "first wave" while only Registry and Bonds are configured, and empty otherwise.
	Phase string `json:"phase,omitempty"`
	// WalletHeldUntilMs is the end of the operator's hold of the node wallet: nothing is sent from it until then.
	WalletHeldUntilMs int64  `json:"walletHeldUntilMs,omitempty"`
	Version           string `json:"version"`
	AtMs              int64  `json:"atMs"`
	FeesCS24h         string `json:"feesCs24h"`
	BalanceCS         string `json:"balanceCs"`
	SubmitterPOL      string `json:"submitterPol"`
	// TimedReads and TimedFeesCS are the paid reads of the day (UTC) and what they cost.
	TimedReads  int    `json:"timedReads"`
	TimedFeesCS string `json:"timedFeesCs"`
	// Incidents are the findings of the watchdog this relayer's operator has accepted.
	Incidents []StatusIncident `json:"incidents,omitempty"`
	// QueueWaiting is the queued claims of the vault that are not paid, and QueueUSDC their sum.
	QueueWaiting int    `json:"queueWaiting,omitempty"`
	QueueUSDC    string `json:"queueUsdc,omitempty"`
	// ClaimsWaiting is the withdrawals this relayer has signed and not seen claimed.
	ClaimsWaiting int `json:"claimsWaiting,omitempty"`
	// Replays are the replays running.
	Replays []StatusReplay `json:"replays,omitempty"`
}

// StatusIncident is an accepted finding: its check and number, nothing else.
type StatusIncident struct {
	Check string `json:"check"`
	ID    uint64 `json:"id"`
}

// StatusWait is a check of the watchdog that is not complete yet. Its reason stays in the log and in `relayer ctl
// status`: status.json is public and an error may quote a source.
type StatusWait struct {
	Check   string `json:"check"`
	SinceMs int64  `json:"sinceMs"`
}

// StatusReplay is a replay of a contract's history: how many transactions it has applied.
type StatusReplay struct {
	Contract     string `json:"contract"`
	Source       string `json:"source"`
	Transactions uint64 `json:"transactions"`
	SinceMs      int64  `json:"sinceMs"`
}

// RelayerEntry is a relayer of relayers.json.
type RelayerEntry struct {
	ID     uint64 `json:"id"`
	Signer string `json:"signer"`
	URL    string `json:"url"`
}

// RelayersFile is relayers.json.
type RelayersFile struct {
	Relayers []RelayerEntry `json:"relayers"`
	T        int            `json:"t"`
	U        int            `json:"u"`
}

type indexFile struct {
	IDs []string `json:"ids"`
}

// Publisher writes and reads the published tree of one bridge.
type Publisher struct {
	root     string
	chainID  uint64
	chain    string // directory names
	registry string
	bridge   [32]byte
	mu       sync.Mutex // the index and the evidence names are read before they are written

	// the server's limits; tests lower them
	maxConns      int
	headerTimeout time.Duration
}

// New is the publisher under root, which it creates.
func New(root string, chainID uint64, registry [32]byte) (*Publisher, error) {
	if !filepath.IsAbs(root) || chainID == 0 {
		return nil, fmt.Errorf("publish: need an absolute directory and a chain id")
	}
	p := &Publisher{root: filepath.Clean(root), chainID: chainID, chain: strconv.FormatUint(chainID, 10),
		registry: base58.Encode(registry[:]), bridge: registry, maxConns: 256, headerTimeout: 5 * time.Second}
	if _, err := os.Stat(p.root); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(p.root), 0o755); err != nil {
			return nil, fmt.Errorf("publish: %w", err)
		}
		if err := mkdir(p.root); err != nil {
			return nil, fmt.Errorf("publish: %w", err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("publish: %w", err)
	}
	return p, nil
}

// --- names

func number(s string) bool {
	n, err := strconv.ParseUint(s, 10, 64)
	return err == nil && n <= math.MaxInt64 && s == strconv.FormatUint(n, 10)
}

func small(s string) bool { return number(s) && len(s) <= 3 && (len(s) < 3 || s <= "255") }

func walletText(s string) bool {
	if len(s) > 44 {
		return false
	}
	b, err := base58.Decode(s)
	return err == nil && len(b) == 32 && base58.Encode(b) == s
}

// ValidKey reports whether key has the shape of cert.Fact.Key of type t. Only such a key names a file.
func ValidKey(t cert.Type, key string) bool {
	p := strings.Split(key, ":")
	shape := func(parts ...func(string) bool) bool {
		if len(p) != len(parts) {
			return false
		}
		for i, ok := range parts {
			if !ok(p[i]) {
				return false
			}
		}
		return true
	}
	switch t {
	case cert.Genesis:
		return key == "0"
	case cert.RelayerFlag:
		return shape(small, walletText, small, number)
	case cert.RelayerStatus, cert.BondClear:
		return shape(walletText, number)
	case cert.Payees:
		return shape(number, walletText)
	case cert.VoteOutcome, cert.Participation, cert.Payout:
		return shape(number, number)
	}
	return t >= 0 && int(t) < len(cert.TypeStrings) && shape(number)
}

func certType(name string) (cert.Type, bool) {
	for i := range cert.TypeStrings {
		if cert.Type(i).Name() == name {
			return cert.Type(i), true
		}
	}
	return 0, false
}

// publishedShape reports whether s, the path below <chainId>/<registry>/, is one this package writes.
func publishedShape(s []string) bool {
	name, ok := strings.CutSuffix(s[len(s)-1], ".json")
	if !ok {
		return false
	}
	switch {
	case len(s) == 1:
		return name == "status" || name == "relayers"
	case len(s) == 2 && s[0] == "claims":
		return name == "index" || number(name)
	case len(s) == 2 && (s[0] == "withdrawals" || s[0] == "digests" || s[0] == "evidence"):
		return number(name)
	case len(s) == 2 && s[0] == "parked":
		return parkedName(name)
	case len(s) == 3 && s[0] == "parked" && s[1] == parkedIndex:
		return isParkedPart(name)
	case len(s) == 2 && s[0] == "updates":
		kind, nonce, ok := strings.Cut(name, "-")
		return ok && slices.Contains(updateKinds, kind) && number(nonce)
	case len(s) == 3 && s[0] == "certs":
		t, ok := certType(s[1])
		return ok && (name == openName || ValidKey(t, name))
	case len(s) == 3 && s[0] == "archive":
		return slices.Contains(sources, s[1]) && number(name)
	case len(s) == 4 && s[0] == "archive" && s[2] == "roots":
		return slices.Contains(sources, s[1]) && number(name)
	}
	return false
}

func id(n uint64) string { return strconv.FormatUint(n, 10) + ".json" }

func certPath(t cert.Type, key string) []string { return []string{"certs", t.Name(), key + ".json"} }

func updatePath(kind string, nonce uint64) []string {
	return []string{"updates", kind + "-" + id(nonce)}
}

// --- values

func hexOf(s string, n int) bool {
	b, err := hexutil.Decode(s)
	return err == nil && len(b) == n
}

func version(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return len(s) <= maxVersion
}

// check is the format of a certificate file of bridge; the signature itself is the pipeline's to verify.
func (f CertFile) check(bridge [32]byte) error {
	t, ok := certType(f.Type)
	if !ok || !ValidKey(t, f.Key) {
		return errors.New("type or key")
	}
	fact, err := cert.Parse(t, f.Fields, f.Payload)
	if err != nil {
		return errors.New("fields or payload") // cert's message repeats the peer's text
	}
	if h := fact.StructHash(bridge); fact.Key() != f.Key || f.StructHash != hexutil.Encode(h[:]) {
		return errors.New("key or struct hash of another certificate")
	}
	if !hexOf(f.Signer, 20) || !hexOf(f.Signature, 65) || !version(f.Version) {
		return errors.New("signer, signature or version")
	}
	return nil
}

func (f ClaimFile) check(chain string) error {
	switch {
	case f.ChainID != chain:
		return errors.New("chain id")
	case !number(f.WithdrawalID) || !number(f.Amount) || f.Kind > 1 || f.CreditsBlock < 0:
		return errors.New("id, amount, kind or block")
	case !hexOf(f.Vault, 20) || !hexOf(f.To, 20) || !hexOf(f.Fallback, 20) || !hexOf(f.Signer, 20):
		return errors.New("address")
	case !hexOf(f.CreditsTo, 32) || !hexOf(f.ClaimHash, 32) || !hexOf(f.CreditsBlockHash, 32):
		return errors.New("hash")
	case !hexOf(f.Signature, 65) || !version(f.Version):
		return errors.New("signature or version")
	}
	return nil
}

func jsonObject(raw json.RawMessage) bool {
	return len(raw) > 0 && raw[0] == '{' && json.Valid(raw)
}

func (f ArchiveFile) check() error {
	if f.ID > math.MaxInt64 || f.Seq < 0 || !jsonObject(f.Record) {
		return errors.New("id, block or record")
	}
	return nil
}

func (f UpdateFile) check() error {
	if !jsonObject(f.Message) || !hexOf(f.MessageHash, 32) || !hexOf(f.Signer, 20) || !hexOf(f.Signature, 65) {
		return errors.New("message, hash, signer or signature")
	}
	return nil
}

func (f indexFile) parse() ([]uint64, error) {
	if len(f.IDs) > indexIDs {
		return nil, errors.New("too many ids")
	}
	out := make([]uint64, len(f.IDs))
	for i, s := range f.IDs {
		if !number(s) {
			return nil, errors.New("bad id")
		}
		out[i], _ = strconv.ParseUint(s, 10, 64)
	}
	return out, nil
}

func idTexts(ids []uint64) []string {
	out := make([]string, len(ids))
	for i, n := range ids {
		out[i] = strconv.FormatUint(n, 10)
	}
	return out
}

// strictDecode reads one JSON object whose keys are exactly v's json tags, each once and not null.
func strictDecode(data []byte, v any) error {
	bad := errors.New("not the expected JSON object")
	want := map[string]bool{}
	t := reflect.TypeOf(v).Elem()
	for i := 0; i < t.NumField(); i++ {
		want[t.Field(i).Tag.Get("json")] = true
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return bad
	}
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || !want[key] {
			return bad // also a key seen before, which is deleted below
		}
		delete(want, key)
		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil || string(raw) == "null" {
			return bad
		}
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') || len(want) != 0 {
		return bad
	}
	if _, err := d.Token(); err != io.EOF {
		return bad
	}
	if json.Unmarshal(data, v) != nil {
		return bad
	}
	return nil
}

// --- reading and writing

// openUnder opens the regular file at parts below the directory dir. No component may be a symlink, and a file
// with a second hard link is refused: both could lead to a file that is not meant to be published.
func openUnder(dir int, parts []string) (*os.File, fs.FileInfo, error) {
	fd := dir
	for i, name := range parts {
		flags := syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC | syscall.O_NONBLOCK
		if i < len(parts)-1 {
			flags |= syscall.O_DIRECTORY
		}
		next, err := syscall.Openat(fd, name, flags, 0)
		if fd != dir {
			syscall.Close(fd)
		}
		if err != nil {
			return nil, nil, &fs.PathError{Op: "open", Path: name, Err: err}
		}
		fd = next
	}
	f := os.NewFile(uintptr(fd), parts[len(parts)-1])
	info, err := f.Stat()
	if err == nil {
		// 0 links: replaced by a write since it was opened.
		if st, ok := info.Sys().(*syscall.Stat_t); !info.Mode().IsRegular() || !ok || st.Nlink > 1 {
			err = &fs.PathError{Op: "open", Path: f.Name(), Err: fs.ErrNotExist}
		}
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

func openDir(path string) (int, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return -1, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	return fd, nil
}

// get reads the file at rel into v; false if there is none.
func (p *Publisher) get(v any, rel ...string) (bool, error) { return p.getUpTo(v, maxOwnRead, rel...) }

// getUpTo is get of a file of at most limit bytes.
func (p *Publisher) getUpTo(v any, limit int64, rel ...string) (bool, error) {
	data, ok, err := p.read(limit, rel...)
	if ok {
		err = json.Unmarshal(data, v)
	}
	if err != nil {
		return false, fmt.Errorf("publish: %s: %w", filepath.Join(rel...), err)
	}
	return ok, nil
}

// read is the file at rel, at most limit bytes of it.
func (p *Publisher) read(limit int64, rel ...string) ([]byte, bool, error) {
	if !publishedShape(rel) {
		return nil, false, errName
	}
	dir, err := openDir(p.root)
	if err != nil {
		return nil, false, err
	}
	defer syscall.Close(dir)
	f, _, err := openUnder(dir, append([]string{p.chain, p.registry}, rel...))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// mkdir makes a public directory whatever the umask, and makes its entry durable.
func mkdir(path string) error {
	if err := os.Mkdir(path, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil
		}
		return err
	}
	if err := os.Chmod(path, 0o755); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

// put writes v at rel atomically: a temporary file (a dotfile, never served), fsync, rename, directory fsync.
func (p *Publisher) put(v any, rel ...string) error {
	if !publishedShape(rel) {
		return errName
	}
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	return p.write(data, rel...)
}

// putChanged is put unless the file, at most limit bytes, has this content.
func (p *Publisher) putChanged(v any, limit int64, rel ...string) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	// one that cannot be read is written again
	if old, ok, err := p.read(limit, rel...); err == nil && ok && bytes.Equal(old, data) {
		return nil
	}
	return p.write(data, rel...)
}

// write is put of data.
func (p *Publisher) write(data []byte, rel ...string) error {
	if !publishedShape(rel) {
		return errName
	}
	dir := p.root
	for _, name := range append([]string{p.chain, p.registry}, rel[:len(rel)-1]...) {
		dir = filepath.Join(dir, name)
		if err := mkdir(dir); err != nil {
			return fmt.Errorf("publish: %w", err)
		}
	}
	if err := writeAtomic(filepath.Join(dir, rel[len(rel)-1]), data); err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	return nil
}

func writeAtomic(path string, data []byte) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Chmod(0o644); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func getFile[T any](p *Publisher, rel ...string) (T, bool, error) {
	var v T
	ok, err := p.get(&v, rel...)
	if !ok {
		var zero T
		return zero, false, err
	}
	return v, true, nil
}

func invalid(err error) error { return fmt.Errorf("publish: refusing to publish: %w", err) }

// PutCert publishes a certificate signature.
func (p *Publisher) PutCert(f CertFile) error {
	if err := f.check(p.bridge); err != nil {
		return invalid(err)
	}
	t, _ := certType(f.Type)
	return p.put(f, certPath(t, f.Key)...)
}

// GetCert reads a published certificate signature.
func (p *Publisher) GetCert(t cert.Type, key string) (CertFile, bool, error) {
	return getFile[CertFile](p, certPath(t, key)...)
}

// PutClaim publishes a claim signature and adds its id to claims/index.json, which keeps the highest 2,048.
func (p *Publisher) PutClaim(f ClaimFile) error {
	if err := f.check(p.chain); err != nil {
		return invalid(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.put(f, "claims", f.WithdrawalID+".json"); err != nil {
		return err
	}
	ids, err := p.ClaimIndex()
	if err != nil {
		return err
	}
	n, _ := strconv.ParseUint(f.WithdrawalID, 10, 64)
	ids = append(ids, n)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	ids = ids[max(0, len(ids)-indexIDs):]
	return p.put(indexFile{idTexts(ids)}, "claims", "index.json")
}

// GetClaim reads a published claim signature.
func (p *Publisher) GetClaim(n uint64) (ClaimFile, bool, error) {
	return getFile[ClaimFile](p, "claims", id(n))
}

// ClaimIndex reads claims/index.json; empty if there is none.
func (p *Publisher) ClaimIndex() ([]uint64, error) {
	f, ok, err := getFile[indexFile](p, "claims", "index.json")
	if !ok {
		return nil, err
	}
	ids, err := f.parse()
	if err != nil {
		return nil, fmt.Errorf("publish: claims/index.json: %w", err)
	}
	return ids, nil
}

// PutWithdrawal publishes a Custody record.
func (p *Publisher) PutWithdrawal(f WithdrawalFile) error {
	return p.put(f, "withdrawals", f.WithdrawalID+".json")
}

// GetWithdrawal reads a published Custody record.
func (p *Publisher) GetWithdrawal(n uint64) (WithdrawalFile, bool, error) {
	return getFile[WithdrawalFile](p, "withdrawals", id(n))
}

// PutArchive publishes an archived record. Only a final one is served to peers (plan, Task 20): final is
// whether it is creditsConfirmations deep, as store.Record says.
func (p *Publisher) PutArchive(f ArchiveFile, final bool) error {
	if !final {
		return ErrNotFinal
	}
	if err := f.check(); err != nil {
		return invalid(err)
	}
	return p.put(f, "archive", f.Source, id(f.ID))
}

// GetArchive reads a published record.
func (p *Publisher) GetArchive(source string, n uint64) (ArchiveFile, bool, error) {
	return getFile[ArchiveFile](p, "archive", source, id(n))
}

// PutRoot publishes a bucket root.
func (p *Publisher) PutRoot(f RootFile) error {
	return p.put(f, "archive", f.Source, "roots", id(f.Bucket))
}

// GetRoot reads a published bucket root.
func (p *Publisher) GetRoot(source string, bucket uint64) (RootFile, bool, error) {
	return getFile[RootFile](p, "archive", source, "roots", id(bucket))
}

// PutDigest publishes a digest.
func (p *Publisher) PutDigest(f DigestFile) error { return p.put(f, "digests", id(f.Period)) }

// GetDigest reads a published digest.
func (p *Publisher) GetDigest(period uint64) (DigestFile, bool, error) {
	return getFile[DigestFile](p, "digests", id(period))
}

// PutUpdate publishes a signature of a vault update.
func (p *Publisher) PutUpdate(f UpdateFile) error { return p.put(f, updatePath(f.Kind, f.Nonce)...) }

// GetUpdate reads a published update.
func (p *Publisher) GetUpdate(kind string, nonce uint64) (UpdateFile, bool, error) {
	return getFile[UpdateFile](p, updatePath(kind, nonce)...)
}

// PutEvidence publishes evidence. It never replaces an earlier one: a second of the same millisecond takes the
// next free one.
func (p *Publisher) PutEvidence(e Evidence) error {
	if e.AtMs < 0 {
		return invalid(errors.New("time"))
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for ; e.AtMs < math.MaxInt64; e.AtMs++ {
		_, taken, err := p.GetEvidence(e.AtMs)
		if err != nil {
			return err
		}
		if !taken {
			break
		}
	}
	return p.put(e, "evidence", id(uint64(e.AtMs)))
}

// GetEvidence reads published evidence.
func (p *Publisher) GetEvidence(atMs int64) (Evidence, bool, error) {
	return getFile[Evidence](p, "evidence", strconv.FormatInt(atMs, 10)+".json")
}

// PutStatus replaces status.json.
func (p *Publisher) PutStatus(s Status) error { return p.put(s, "status.json") }

// GetStatus reads status.json.
func (p *Publisher) GetStatus() (Status, bool, error) { return getFile[Status](p, "status.json") }

// PutRelayers replaces relayers.json.
func (p *Publisher) PutRelayers(f RelayersFile) error { return p.put(f, "relayers.json") }

// GetRelayers reads relayers.json.
func (p *Publisher) GetRelayers() (RelayersFile, bool, error) {
	return getFile[RelayersFile](p, "relayers.json")
}
