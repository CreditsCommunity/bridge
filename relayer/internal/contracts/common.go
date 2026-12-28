// Package contracts is the only code that knows the method names, the argument order and the answer formats of the ten
// bridge contracts (contracts/credits/README.md "Relayer interface"). Getters are read on the node's own executor, at
// no cost; the getters that read the block time are paid calls (TimedReader). See errors.go for the outcomes of a call.
package contracts

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// RelayResult is the answer of a relay.
type RelayResult struct {
	Answer         string // applied, pending, received, late, done, stale or limit
	Detail         string // of limit: e.g. "shortfall 12"
	PendingUntilMs int64  // of pending, 0 for a bare one (Waiting)
}

// Waiting reports a bare "pending": Exchange's answer for a Payout whose entry waits for a claim slot (Pots.java),
// which a later relay of the same part retries. It is delivered, not finished.
func (r RelayResult) Waiting() bool { return r.Answer == "pending" && r.PendingUntilMs == 0 }

// Final reports an answer that settles the relay for good (plan Decision 32). On a real node a thrown done or stale is a
// refusal without a word (Decision 36), so only a returned one is seen.
func (r RelayResult) Final() bool { return r.Answer == "done" || r.Answer == "stale" }

// Delivered reports that the target has received the certificate.
func (r RelayResult) Delivered() bool {
	switch r.Answer {
	case "applied", "pending", "received", "late":
		return true
	}
	return false
}

// CertDone is getCertDone.
type CertDone struct {
	State   string // none, applied, pending, late, received or stale
	UntilMs int64  // of pending, 0 for a bare one (Waiting)
}

// Waiting reports a bare "pending": a Payout whose entry waits for a claim slot.
func (d CertDone) Waiting() bool { return d.State == "pending" && d.UntilMs == 0 }

// ChannelEnd is one end of a channel (Decision 25).
type ChannelEnd struct {
	Channel string
	Role    string // source or target
	Counter uint64
	Acc     [32]byte
}

// CopySet is the signer set a contract holds; a zero CopySet (no members) is one that has none.
type CopySet struct {
	Nonce       uint64
	AppliedAtMs int64
	Members     []cert.Member
}

// Snapshot is the digest values of one period in Decision 12 order, channel words included.
type Snapshot struct {
	Period uint64
	Words  [][32]byte
}

// Common is what every contract has.
type Common interface {
	// Relay sends s; s.Sigs must be one signature per signer, sorted by the recovered signer (as cert.Signed.SigsText
	// writes them): the adapter has no digest to sort them by.
	Relay(ctx context.Context, s cert.Signed) (RelayResult, error)
	CertDone(ctx context.Context, t cert.Type, key string) (CertDone, error)
	// CertsDone is CertDone of 1 to 100 keys, in their order, in one read. Only Token, Mint, Custody and Exchange
	// have it, Exchange not for BandDay; an answer that is not one known word a key is an error for all of them.
	CertsDone(ctx context.Context, t cert.Type, keys []string) ([]CertDone, error)
	// CopySet is the set of nonce, -1 the current one.
	CopySet(ctx context.Context, nonce int64) (CopySet, error)
	Genesis(ctx context.Context) ([32]byte, bool, error)
	// Snapshot is the snapshots kept, at most the last two periods, oldest first.
	Snapshot(ctx context.Context) ([]Snapshot, error)
	Params(ctx context.Context) (map[string]string, error)
	// Time is that of the node's last block; getTime is never read.
	Time(ctx context.Context) (int64, error)
	StateRaw(ctx context.Context) (string, error)
	Channels(ctx context.Context) ([]ChannelEnd, error)
}

// the snapshot words of each contract (Decision 12)
var snapshotWords = map[cert.Target]int{
	cert.TargetToken: 21, cert.TargetCustody: 12, cert.TargetExchange: 15, cert.TargetRegistry: 24,
	cert.TargetAttest: 13, cert.TargetTally: 13, cert.TargetGov: 21, cert.TargetBonds: 15, cert.TargetMint: 16,
	cert.TargetRewards: 17,
}

// MaxKeys is the most keys of one CertsDone, and the most records of a list getter.
const MaxKeys = maxList

const (
	minMaxFee  = 0.03 // CS
	maxMembers = 64
	maxEnds    = 64
)

// Option adds what a constructor needs for some methods.
type Option func(*conn)

// WithTimed gives the reader of the timed getters; without it they fail with ErrNoTimedReader.
func WithTimed(t *TimedReader) Option { return func(c *conn) { c.timedReader = t } }

// WithLog gives the logger of the few warnings an adapter makes itself; without it slog.Default.
func WithLog(l *slog.Logger) Option { return func(c *conn) { c.log = l } }

// conn is one contract as one identity calls it.
type conn struct {
	node        *credits.Node
	key         credits.Signer
	addr        [32]byte
	maxFee      uint16
	target      cert.Target
	params      []string // the names of the fields of a text getParams
	timedReader *TimedReader
	log         *slog.Logger
}

// checkFee panics on a max fee below EncodeMaxFee(0.03): a configuration that would fail every call.
func checkFee(maxFee uint16) {
	if !(feeValue(maxFee) >= feeValue(credits.EncodeMaxFee(minMaxFee))) {
		panic(fmt.Sprintf("contracts: max fee %#x below 0.03 CS", maxFee))
	}
}

// feeValue is the node's reading of an encoded fee: sign, 5 bits of exponent, 10 of mantissa.
func feeValue(bits uint16) float64 {
	v := float64(bits&0x3FF) / 1024 * math.Pow10(int(bits>>10&0x1F)-18)
	if bits&0x8000 != 0 {
		return -v
	}
	return v
}

func newConn(n *credits.Node, key credits.Signer, addr [32]byte, maxFee uint16, target cert.Target, params []string,
	opts []Option) conn {
	checkFee(maxFee)
	c := conn{node: n, key: key, addr: addr, maxFee: maxFee, target: target, params: params}
	for _, o := range opts {
		o(&c)
	}
	return c
}

// variant reads a plain getter.
func (c *conn) variant(ctx context.Context, method string, params ...*general.Variant) (*general.Variant, error) {
	if isTimed(c.target, method) {
		msg := fmt.Sprintf("contracts: plain read of the timed getter %s of %s", method, c.target)
		if testing.Testing() {
			panic(msg)
		}
		return nil, fmt.Errorf("%s", msg)
	}
	return c.node.Read(ctx, c.key.Public(), c.addr, method, params...)
}

// text reads a getter that answers a String.
func (c *conn) text(ctx context.Context, method string, params ...*general.Variant) (string, error) {
	v, err := c.variant(ctx, method, params...)
	if err != nil {
		return "", err
	}
	return stringOf(v)
}

func stringOf(v *general.Variant) (string, error) {
	if v == nil || v.VString == nil {
		return "", badAnswer("not a String")
	}
	if len(*v.VString) > maxAnswer {
		return "", badAnswer("%d bytes", len(*v.VString))
	}
	return *v.VString, nil
}

// long reads a getter that answers a non-negative long.
func (c *conn) long(ctx context.Context, method string, params ...*general.Variant) (uint64, error) {
	v, err := c.variant(ctx, method, params...)
	if err != nil {
		return 0, err
	}
	return longOf(v)
}

func longOf(v *general.Variant) (uint64, error) {
	var n int64
	switch {
	case v == nil:
		return 0, badAnswer("no value")
	case v.VLong != nil:
		n = *v.VLong
	default:
		return 0, badAnswer("not a long")
	}
	if n < 0 {
		return 0, badAnswer("long %d", n)
	}
	return uint64(n), nil
}

// amount reads a getter that answers a BigDecimal.
func (c *conn) amount(ctx context.Context, method string, params ...*general.Variant) (int64, error) {
	v, err := c.variant(ctx, method, params...)
	if err != nil {
		return 0, err
	}
	if v == nil || v.VBigDecimal == nil {
		return 0, badAnswer("not a BigDecimal")
	}
	a, err := units.ParseCsUSDC(*v.VBigDecimal)
	if err != nil {
		return 0, badAnswer("amount: %v", err)
	}
	return int64(a), nil
}

// timed reads a getter that reads the block time, as a paid call.
func (c *conn) timed(ctx context.Context, method string, essential bool, params ...*general.Variant) (string, error) {
	if c.timedReader == nil {
		return "", ErrNoTimedReader
	}
	v, err := c.timedReader.read(ctx, c.addr, method, essential, params...)
	if err != nil {
		return "", err
	}
	return stringOf(v)
}

// send makes a call that changes state and gives its return value (see errors.go).
func (c *conn) send(ctx context.Context, method string, params ...*general.Variant) (*general.Variant, error) {
	res, err := c.node.Send(ctx, c.key, func(id uint64) (*api.Transaction, error) {
		return credits.NewCall(c.key, id, c.addr, method, params, c.maxFee, time.Now())
	})
	if err != nil {
		return nil, err
	}
	if res.Code != 0 {
		return nil, refused(res.Code, res.Message)
	}
	return res.Result, nil
}

// call is send of a method whose answer is not read.
func (c *conn) call(ctx context.Context, method string, params ...*general.Variant) error {
	_, err := c.send(ctx, method, params...)
	return err
}

// unreadable is a landed call whose answer cannot be read: the chain is read before anything is repeated.
func unreadable(err error) error { return fmt.Errorf("%w: %w", credits.ErrOutcomeUnknown, err) }

// sendString, sendLong: a landed call and its answer.
func (c *conn) sendString(ctx context.Context, method string, params ...*general.Variant) (string, error) {
	v, err := c.send(ctx, method, params...)
	if err != nil {
		return "", err
	}
	s, err := stringOf(v)
	if err != nil {
		return "", unreadable(err)
	}
	return s, nil
}

func (c *conn) sendLong(ctx context.Context, method string, params ...*general.Variant) (uint64, error) {
	v, err := c.send(ctx, method, params...)
	if err != nil {
		return 0, err
	}
	n, err := longOf(v)
	if err != nil {
		return 0, unreadable(err)
	}
	return n, nil
}

// sigsText is 0x + 130 hex per signature, concatenated, 1 to 64 of them.
func sigsText(sigs [][65]byte) (string, error) {
	if len(sigs) == 0 || len(sigs) > maxSigners {
		return "", fmt.Errorf("contracts: %d signatures", len(sigs))
	}
	var b strings.Builder
	for _, s := range sigs {
		b.WriteString(hexutil.Encode(s[:]))
	}
	return b.String(), nil
}

// Relay implements Common.
func (c *conn) Relay(ctx context.Context, s cert.Signed) (RelayResult, error) {
	sigs, err := sigsText(s.Sigs)
	if err != nil {
		return RelayResult{}, err
	}
	answer, err := c.sendString(ctx, "relay", credits.VString(s.Fact.Type.Name()), credits.VString(s.Fact.FieldsText()),
		credits.VString(s.Fact.Payload), credits.VString(sigs))
	if err != nil {
		// a thrown done or stale, where the node gives the text, is the same result as a returned one
		if IsPrefix(err, "done") || IsPrefix(err, "stale") {
			word, detail, _ := strings.Cut(err.(*CallError).Message, ": ")
			return RelayResult{Answer: word, Detail: detail}, nil
		}
		return RelayResult{}, err
	}
	r, err := relayResult(answer)
	if err != nil {
		return RelayResult{}, unreadable(err)
	}
	return r, nil
}

func relayResult(s string) (RelayResult, error) {
	switch s {
	case "applied", "pending", "received", "late", "done", "stale":
		return RelayResult{Answer: s}, nil
	}
	if ms, ok := pendingMs(s); ok {
		return RelayResult{Answer: "pending", PendingUntilMs: ms}, nil
	}
	if detail, ok := strings.CutPrefix(s, "limit: "); ok && detail != "" && len(detail) <= maxMessage {
		return RelayResult{Answer: "limit", Detail: detail}, nil
	}
	return RelayResult{}, badAnswer("relay answered %q", clip(s))
}

func pendingMs(s string) (int64, bool) {
	ms, ok := strings.CutPrefix(s, "pending ")
	if !ok {
		return 0, false
	}
	v, ok := decimal(ms)
	return int64(v), ok && v <= math.MaxInt64
}

// CertDone implements Common.
func (c *conn) CertDone(ctx context.Context, t cert.Type, key string) (CertDone, error) {
	s, err := c.text(ctx, "getCertDone", credits.VString(t.Name()), credits.VString(key))
	if err != nil {
		return CertDone{}, err
	}
	return certDone(s)
}

// CertsDone implements Common.
func (c *conn) CertsDone(ctx context.Context, t cert.Type, keys []string) ([]CertDone, error) {
	switch c.target {
	case cert.TargetToken, cert.TargetMint, cert.TargetCustody, cert.TargetExchange:
	default:
		return nil, fmt.Errorf("contracts: %s has no getCertsDone", c.target)
	}
	if c.target == cert.TargetExchange && t == cert.BandDay {
		return nil, fmt.Errorf("contracts: getCertsDone of BandDay reads the time")
	}
	if len(keys) < 1 || len(keys) > MaxKeys {
		return nil, fmt.Errorf("contracts: %d keys asked, 1 to %d", len(keys), MaxKeys)
	}
	for _, k := range keys {
		if k == "" || strings.ContainsAny(k, ",\n") {
			return nil, fmt.Errorf("contracts: certificate key %q", k)
		}
	}
	s, err := c.text(ctx, "getCertsDone", credits.VString(t.Name()), credits.VString(strings.Join(keys, ",")))
	if err != nil {
		return nil, err
	}
	words := strings.Split(s, "\n")
	if len(words) != len(keys) {
		return nil, badAnswer("getCertsDone of %d keys answered %d", len(keys), len(words))
	}
	out := make([]CertDone, len(words))
	for i, w := range words {
		if out[i], err = certDone(w); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func certDone(s string) (CertDone, error) {
	switch s {
	case "none", "applied", "pending", "late", "received", "stale":
		return CertDone{State: s}, nil
	}
	if ms, ok := pendingMs(s); ok {
		return CertDone{State: "pending", UntilMs: ms}, nil
	}
	return CertDone{}, badAnswer("getCertDone answered %q", clip(s))
}

// CopySet implements Common for the copies (nonce|appliedAt|members); Registry, the source, answers JSON and has its own.
func (c *conn) CopySet(ctx context.Context, nonce int64) (CopySet, error) {
	s, err := c.text(ctx, "getSignerSet", credits.VLong(nonce))
	if err != nil {
		return CopySet{}, err
	}
	return copySet(s)
}

func copySet(s string) (CopySet, error) {
	if s == "" {
		return CopySet{}, nil
	}
	r, err := parseRecord(s, 3)
	if err != nil {
		return CopySet{}, err
	}
	out := CopySet{Nonce: r.u64(), AppliedAtMs: int64(r.u64())}
	rows := strings.Split(r.next(), ",")
	if err := r.done(); err != nil {
		return CopySet{}, err
	}
	if len(rows) > maxMembers {
		return CopySet{}, badAnswer("set of %d members", len(rows))
	}
	for _, row := range rows {
		p := strings.Split(row, ":")
		if len(p) != 3 {
			return CopySet{}, badAnswer("member of %d parts", len(p))
		}
		signer, ok1 := address(p[0])
		node, ok2 := base58Key(p[1])
		evm, ok3 := address(p[2])
		if !ok1 || !ok2 || !ok3 {
			return CopySet{}, badAnswer("member %q", clip(row))
		}
		out.Members = append(out.Members, cert.Member{Signer: signer, NodeWallet: node, EvmWallet: evm})
	}
	return out, nil
}

// Genesis implements Common.
func (c *conn) Genesis(ctx context.Context) ([32]byte, bool, error) {
	return c.optionalWord(ctx, "getGenesis")
}

// optionalWord reads a getter that answers 0x + 64 hex or "".
func (c *conn) optionalWord(ctx context.Context, method string, params ...*general.Variant) ([32]byte, bool, error) {
	s, err := c.text(ctx, method, params...)
	if err != nil || s == "" {
		return [32]byte{}, false, err
	}
	w, ok := hexWord(s)
	if !ok {
		return [32]byte{}, false, badAnswer("%s: %q", method, clip(s))
	}
	return w, true, nil
}

// isJSON reports the contracts whose getSnapshot and getChannels are JSON.
func (c *conn) isJSON() bool {
	switch c.target {
	case cert.TargetRegistry, cert.TargetTally, cert.TargetRewards, cert.TargetGov:
		return true
	}
	return false
}

// Snapshot implements Common.
func (c *conn) Snapshot(ctx context.Context) ([]Snapshot, error) {
	s, err := c.text(ctx, "getSnapshot")
	if err != nil {
		return nil, err
	}
	return snapshots(s, c.isJSON(), snapshotWords[c.target])
}

// snapshots reads the last two periods, oldest first, each of n words.
func snapshots(s string, isJSON bool, n int) ([]Snapshot, error) {
	type raw struct {
		Period uint64   `json:"period"`
		Words  []string `json:"words"`
	}
	var rows []raw
	if isJSON {
		if err := strictJSON(s, &rows); err != nil {
			return nil, err
		}
	} else {
		l, err := lines(s, 2)
		if err != nil {
			return nil, err
		}
		for _, line := range l {
			f := strings.Split(line, "|")
			p, ok := decimal(f[0])
			if !ok {
				return nil, badAnswer("snapshot period %q", clip(f[0]))
			}
			rows = append(rows, raw{p, f[1:]})
		}
	}
	if len(rows) > 2 {
		return nil, badAnswer("%d snapshots", len(rows))
	}
	out := make([]Snapshot, 0, len(rows))
	for _, row := range rows {
		if len(row.Words) != n || row.Period > math.MaxInt64 ||
			len(out) > 0 && row.Period <= out[len(out)-1].Period {
			return nil, badAnswer("snapshot of period %d with %d words, want %d", row.Period, len(row.Words), n)
		}
		snap := Snapshot{Period: row.Period, Words: make([][32]byte, n)}
		for i, w := range row.Words {
			v, ok := snapshotWord(w)
			if !ok {
				return nil, badAnswer("snapshot word %q", clip(w))
			}
			snap.Words[i] = v
		}
		out = append(out, snap)
	}
	return out, nil
}

// snapshotWord is a decimal long (negative: two's complement) or 0x + 64 hex, as 32 bytes big-endian.
func snapshotWord(s string) (w [32]byte, ok bool) {
	if strings.HasPrefix(s, "0x") {
		return hexWord(s)
	}
	v, good := new(big.Int).SetString(s, 10)
	if !good || !v.IsInt64() || v.String() != s {
		return w, false
	}
	if v.Sign() < 0 {
		v.Add(v, new(big.Int).Lsh(big.NewInt(1), 256))
	}
	v.FillBytes(w[:])
	return w, true
}

// strictJSON reads one JSON value of a bounded answer with no unknown field and nothing after it.
func strictJSON(s string, v any) error {
	if len(s) > maxAnswer {
		return badAnswer("%d bytes", len(s))
	}
	d := json.NewDecoder(strings.NewReader(s))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return badAnswer("JSON: %v", err)
	}
	if d.More() || d.InputOffset() != int64(len(s)) {
		return badAnswer("JSON with a tail")
	}
	return nil
}

// Params implements Common. Registry and Gov have no getParams.
func (c *conn) Params(ctx context.Context) (map[string]string, error) {
	s, err := c.text(ctx, "getParams")
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(s, "{") {
		var m map[string]json.RawMessage
		if err := strictJSON(s, &m); err != nil {
			return nil, err
		}
		out := make(map[string]string, len(m))
		for k, v := range m {
			var str string
			if json.Unmarshal(v, &str) == nil {
				out[k] = str
			} else {
				out[k] = string(v)
			}
		}
		return out, nil
	}
	r, err := parseRecord(s, len(c.params))
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(c.params))
	for i, name := range c.params {
		out[name] = r.f[i]
	}
	return out, nil
}

// Time implements Common.
func (c *conn) Time(ctx context.Context) (int64, error) { return blockTime(ctx, c.node) }

// StateRaw implements Common.
func (c *conn) StateRaw(ctx context.Context) (string, error) { return c.text(ctx, "getState") }

// Channels implements Common.
func (c *conn) Channels(ctx context.Context) ([]ChannelEnd, error) {
	s, err := c.text(ctx, "getChannels")
	if err != nil {
		return nil, err
	}
	return channels(s, c.isJSON())
}

func channels(s string, isJSON bool) ([]ChannelEnd, error) {
	type raw struct {
		Channel string      `json:"channel"`
		Role    string      `json:"role"`
		Counter json.Number `json:"counter"`
		Acc     string      `json:"acc"`
	}
	var rows []raw
	if isJSON {
		if err := strictJSON(s, &rows); err != nil {
			return nil, err
		}
	} else {
		l, err := lines(s, maxEnds)
		if err != nil {
			return nil, err
		}
		for _, line := range l {
			f := strings.Split(line, "|")
			if len(f) != 4 {
				return nil, badAnswer("channel of %d fields", len(f))
			}
			rows = append(rows, raw{f[0], f[1], json.Number(f[2]), f[3]})
		}
	}
	if len(rows) > maxEnds {
		return nil, badAnswer("%d channel ends", len(rows))
	}
	out := make([]ChannelEnd, len(rows))
	for i, row := range rows {
		n, ok1 := decimal(string(row.Counter))
		acc, ok2 := hexWord(row.Acc)
		if row.Channel == "" || len(row.Channel) > 32 || row.Role != "source" && row.Role != "target" ||
			!ok1 || n > math.MaxInt64 || !ok2 {
			return nil, badAnswer("channel end %d", i)
		}
		out[i] = ChannelEnd{Channel: row.Channel, Role: row.Role, Counter: n, Acc: acc}
	}
	return out, nil
}
