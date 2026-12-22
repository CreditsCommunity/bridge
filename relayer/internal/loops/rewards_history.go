package loops

// What Rewards and Mint were given, read from their own call histories on the relayer's node: the archive of the
// re-derivations of Decision 14 for the participation of Mint (source 9) and for the Payout parts. A contract keeps
// none of these inputs once it has used them.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/period"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	rwInputsMint    = "rewards-inputs/mint"
	rwInputsRewards = "rewards-inputs/rewards"
	// rwScanPages bounds the pages of 100 rows of one step.
	rwScanPages = 20
	// rwWitnessMs is how long after a mint a signature still counts for participation (Witness.PART_MS), and how long
	// after its end an epoch closes.
	rwWitnessMs = 600_000
	// rwKeptEpochs is how far back the events of an epoch are kept.
	rwKeptEpochs    = 3
	rwMaxWallets    = 64
	rwOwnerDefault  = 200_000
	rwOwnerMax      = 500_000
	rwRaiseDelayMs  = 7 * 86_400_000
	rwKindParam     = "1"
	rwCountParts    = "participation."
	rwCountStatuses = "statuses"
	rwCountMints    = "mints"
)

// The kinds of rwEvent.
const (
	rwMint          = "mint"
	rwReport        = "report"
	rwParticipation = "participation"
	rwPayees        = "payees"
	rwStatus        = "status"
	rwOwner         = "owner"
	rwClose         = "close"
	rwSet           = "set" // the copy's signer set applied by Genesis or SignerSet
)

// rwEvent is one successful call that gave an input.
type rwEvent struct {
	ID     credits.TxID
	TimeMs int64
	Kind   string
	Epoch  uint64     `json:",omitempty"`
	Source uint8      `json:",omitempty"` // of a participation
	Wallet [32]byte   `json:",omitempty"` // the member of a payees list, the wallet of a status
	Seq    uint64     `json:",omitempty"` // of a status
	Status uint8      `json:",omitempty"`
	Cs     [32]byte   `json:",omitempty"` // csReturn of a status
	Text   string     `json:",omitempty"` // payload, or the value of ownerShare
	Mint   uint64     `json:",omitempty"` // deposit id
	Hash   [32]byte   `json:",omitempty"` // of the Mint data
	Nonce  uint64     `json:",omitempty"` // of Mint's set at the call
	Who    [][32]byte `json:",omitempty"` // the node wallets whose signatures the call carried
	// Members is the set of a set event, of nonce Nonce.
	Members []cert.Member `json:",omitempty"`
}

// rwHistory is one contract's inputs.
type rwHistory struct {
	Position credits.Position
	Events   []rwEvent
	// Counts are the calls read per channel, all of them, to be compared with the contract's own counters.
	Counts map[string]uint64
	Seen   map[uint64]bool // status seqs counted
	// CloseMs is, of a mint epoch, the time of the first successful call of Mint from its closing time on.
	CloseMs map[uint64]int64
	// Built is the rebuilt Participation payload of a mint epoch.
	Built  map[uint64]string
	LastMs int64 // of the newest call read
	// Complete: the last pass read to its end; Unsettled is the block of the oldest call without an outcome (0 none)
	// and Waiting the successful ones per channel.
	Complete  bool
	Unsettled int64
	Waiting   map[string]uint64
}

func (e *Env) loadHistory(key string) (rwHistory, error) {
	var h rwHistory
	raw, ok, err := e.Store.Report(key)
	if err != nil {
		return h, fmt.Errorf("loops: %w", err)
	}
	if ok {
		if err := json.Unmarshal(raw, &h); err != nil {
			return rwHistory{}, fmt.Errorf("loops: %s: %w", key, errors.Join(store.ErrCorrupt, err))
		}
	}
	if h.Counts == nil {
		h.Counts = map[string]uint64{}
	}
	if h.Seen == nil {
		h.Seen = map[uint64]bool{}
	}
	if h.CloseMs == nil {
		h.CloseMs = map[uint64]int64{}
	}
	if h.Built == nil {
		h.Built = map[uint64]string{}
	}
	return h, nil
}

// t0 is the genesis time; ok is false while it is not known.
func (e *Env) t0() (int64, bool) {
	g := e.View.Genesis
	if g == nil || g.T0 > math.MaxInt64 {
		return 0, false
	}
	return int64(g.T0), true
}

// rwEpochStart is the first millisecond of epoch ep.
func rwEpochStart(ep uint64, t0 int64) int64 {
	if ep == 0 {
		return t0
	}
	return period.EpochEndMs(ep-1, t0)
}

// scanInputs goes on with the history of contract t, taking what is deep, and stores what it learnt with its place.
func (e *Env) scanInputs(ctx context.Context, key string, t cert.Target, scanner *credits.Scanner,
	t0 int64) (rwHistory, error) {
	h, err := e.loadHistory(key)
	if err != nil {
		return h, err
	}
	deep, ok := e.deepSeq()
	if !ok {
		h.Complete = false
		return h, nil
	}
	address := e.Cfg.Contracts.Rewards
	if t == cert.TargetMint {
		address = e.Cfg.Contracts.Mint
	}
	scanner.History, scanner.Contract, scanner.MaxPages = e.Chain, key32(address), rwScanPages
	scanner.Want = func(r credits.ContractTx) bool { return r.Kind == credits.KindCall && !r.Malformed }
	got, err := scanner.Scan(ctx, h.Position, deep)
	if err != nil {
		h.Complete = false
		return h, fmt.Errorf("loops: history of %s: %w", t, err)
	}
	if !got.Complete {
		h.Complete = false
		return h, nil
	}
	for _, c := range got.Calls {
		// a call whose state row never came changed nothing
		if !c.Known {
			continue
		}
		if t == cert.TargetMint {
			e.mintCall(&h, c.ContractTx, t0)
		} else {
			rewardsCall(&h, c.ContractTx)
		}
		h.LastMs = max(h.LastMs, c.TimeMs)
	}
	h.Position, h.Complete, h.Unsettled, h.Waiting = got.Position, true, 0, map[string]uint64{}
	for _, c := range got.Pending {
		if h.Unsettled == 0 || c.ID.Seq < h.Unsettled {
			h.Unsettled = c.ID.Seq
		}
		if !c.Succeeded() {
			continue
		}
		var w rwHistory
		w.Counts, w.Seen, w.CloseMs = map[string]uint64{}, map[uint64]bool{}, map[uint64]int64{}
		if t == cert.TargetMint {
			if c.Method == "mint" {
				h.Waiting[rwCountMints]++
			}
			continue
		}
		rewardsCall(&w, c)
		for k, n := range w.Counts {
			if k != rwCountStatuses {
				h.Waiting[k] += n
			}
		}
		for seq := range w.Seen {
			if !h.Seen[seq] {
				h.Waiting[rwCountStatuses]++
			}
		}
	}
	if now := e.View.NowMs; now >= t0 {
		h.prune(period.Epoch(now, t0), t0)
	}
	return h, e.saveState(key, h)
}

// prune drops the events of epochs long closed; of the statuses older than that the newest of each wallet stays.
func (h *rwHistory) prune(cur uint64, t0 int64) {
	if cur <= rwKeptEpochs {
		return
	}
	from := rwEpochStart(cur-rwKeptEpochs, t0)
	newest := map[[32]byte]uint64{}
	for _, x := range h.Events {
		if x.Kind == rwStatus && x.TimeMs < from {
			newest[x.Wallet] = max(newest[x.Wallet], x.Seq)
		}
	}
	h.Events = slices.DeleteFunc(h.Events, func(x rwEvent) bool {
		switch {
		case x.TimeMs >= from || x.Kind == rwOwner || x.Kind == rwSet:
			return false
		case x.Kind == rwStatus:
			return x.Seq != newest[x.Wallet]
		}
		return true
	})
	for ep := range h.CloseMs {
		if ep+rwKeptEpochs < cur {
			delete(h.CloseMs, ep)
			delete(h.Built, ep)
		}
	}
}

// add keeps an event in chain order.
func (h *rwHistory) add(x rwEvent) {
	i, _ := slices.BinarySearchFunc(h.Events, x.ID, func(a rwEvent, id credits.TxID) int {
		if a.ID.Seq != id.Seq {
			return int(a.ID.Seq - id.Seq)
		}
		return int(a.ID.Index - id.Index)
	})
	h.Events = slices.Insert(h.Events, i, x)
}

// textParams are n string parameters.
func textParams(t credits.ContractTx, n int) ([]string, bool) {
	if len(t.Params) != n {
		return nil, false
	}
	out := make([]string, n)
	for i, p := range t.Params {
		if p == nil || p.VString == nil {
			return nil, false
		}
		out[i] = *p.VString
	}
	return out, true
}

func certTypeNamed(name string) (cert.Type, bool) {
	for i := range cert.TypeStrings {
		if cert.Type(i).Name() == name {
			return cert.Type(i), true
		}
	}
	return 0, false
}

// relayedFact is the certificate a successful relay carried; ok is false for another call.
func relayedFact(c credits.ContractTx) (cert.Fact, bool) {
	a, ok := textParams(c, 4)
	if c.Method != "relay" || !ok {
		return cert.Fact{}, false
	}
	ty, ok := certTypeNamed(a[0])
	if !ok {
		return cert.Fact{}, false
	}
	f, err := cert.Parse(ty, a[1], a[2])
	return f, err == nil
}

func fieldU64(f cert.Fact, i int) uint64 {
	v, _ := strconv.ParseUint(f.Fields[i], 10, 64) // cert.Parse accepted it
	return v
}

func fieldWord(f cert.Fact, i int) (w [32]byte) {
	b, err := hexutil.Decode(f.Fields[i])
	if err == nil && len(b) == len(w) {
		copy(w[:], b)
	}
	return w
}

// rwMembers reads signer:nodeWallet:evmWallet,...
func rwMembers(payload string) ([]cert.Member, bool) {
	var out []cert.Member
	for _, row := range strings.Split(payload, ",") {
		p := strings.Split(row, ":")
		if len(p) != 3 || len(out) == rwMaxWallets || !common.IsHexAddress(p[0]) || !common.IsHexAddress(p[2]) {
			return nil, false
		}
		node, err := base58.Decode(p[1])
		if err != nil || len(node) != 32 {
			return nil, false
		}
		out = append(out, cert.Member{Signer: common.HexToAddress(p[0]), NodeWallet: [32]byte(node),
			EvmWallet: common.HexToAddress(p[2])})
	}
	return out, true
}

// setRelayed takes a Genesis or SignerSet the copy applied: the contract keeps the current set alone, so the past
// ones are known from these calls.
func setRelayed(h *rwHistory, x rwEvent, f cert.Fact) bool {
	payload := f.Payload
	switch f.Type {
	case cert.Genesis:
		payload, _, _ = strings.Cut(payload, "|")
	case cert.SignerSet:
		x.Nonce = fieldU64(f, 0)
	default:
		return false
	}
	members, ok := rwMembers(payload)
	if ok {
		x.Kind, x.Members = rwSet, members
		h.add(x)
	}
	return true
}

// setBefore is the newest set event among events[:until].
func setBefore(events []rwEvent, until int) (rwEvent, int, bool) {
	for i := until - 1; i >= 0; i-- {
		if events[i].Kind == rwSet {
			return events[i], i, true
		}
	}
	return rwEvent{}, 0, false
}

// rewardsCall takes one successful call of Rewards.
func rewardsCall(h *rwHistory, c credits.ContractTx) {
	x := rwEvent{ID: c.ID, TimeMs: c.TimeMs}
	if c.Method == "closeAccounting" {
		if len(c.Params) == 1 && c.Params[0] != nil && c.Params[0].VLong != nil && *c.Params[0].VLong >= 0 {
			x.Kind, x.Epoch = rwClose, uint64(*c.Params[0].VLong)
			h.add(x)
		}
		return
	}
	f, ok := relayedFact(c)
	if !ok || setRelayed(h, x, f) {
		return
	}
	switch f.Type {
	case cert.Participation:
		src := fieldU64(f, 1)
		x.Kind, x.Epoch, x.Source, x.Text = rwParticipation, fieldU64(f, 0), uint8(src), f.Payload
		h.Counts[rwCountParts+strings.ToLower(cert.Target(src).String())]++
	case cert.Payees:
		x.Kind, x.Epoch, x.Wallet, x.Text = rwPayees, fieldU64(f, 0), fieldWord(f, 1), f.Payload
	case cert.RelayerStatus:
		x.Kind, x.Seq, x.Wallet = rwStatus, fieldU64(f, 0), fieldWord(f, 2)
		x.Status, x.Cs = uint8(fieldU64(f, 3)), fieldWord(f, 4)
		if !h.Seen[x.Seq] {
			h.Seen[x.Seq] = true
			h.Counts[rwCountStatuses]++
		}
	case cert.Decision:
		key, value, _ := strings.Cut(f.Payload, "|")
		if f.Fields[1] != rwKindParam || key != "ownerShare" {
			return
		}
		x.Kind, x.Text = rwOwner, value
	default:
		return
	}
	h.add(x)
}

// rwSets reads Registry's past signer sets once each: it keeps them, the copies keep only their current one.
type rwSets struct {
	e    *Env
	seen map[uint64]contracts.CopySet
}

var errSetGone = errors.New("loops: a past signer set is not kept")

func (s *rwSets) set(ctx context.Context, nonce int64) (contracts.CopySet, error) {
	if v, ok := s.seen[uint64(nonce)]; ok && nonce >= 0 {
		return v, nil
	}
	v, err := s.e.Ten.Registry.CopySet(ctx, nonce)
	if errors.Is(err, contracts.ErrNoRecord) || err == nil && len(v.Members) == 0 {
		return v, fmt.Errorf("%w: set %d", errSetGone, nonce)
	}
	if err != nil {
		return v, fmt.Errorf("loops: set %d: %w", nonce, err)
	}
	s.seen[v.Nonce] = v
	return v, nil
}

func memberOfSet(set contracts.CopySet, node [32]byte) bool {
	return slices.ContainsFunc(set.Members, func(m cert.Member) bool { return m.NodeWallet == node })
}

// mintFactOf is the Mint certificate of the parameters of mint and reportMintSigs, and its signatures.
func mintFactOf(c credits.ContractTx) (f cert.Fact, sigs [][65]byte, ok bool) {
	p := c.Params
	if len(p) != 6 || slices.Contains(p, nil) || p[0].VLong == nil || *p[0].VLong < 0 || p[1].VString == nil ||
		p[2].VBigDecimal == nil || p[3].VBigDecimal == nil || p[4].VString == nil || p[5].VString == nil {
		return f, nil, false
	}
	to, err1 := base58.Decode(*p[1].VString)
	amount, err2 := units.ParseCsUSDC(*p[2].VBigDecimal)
	price, err3 := units.ParseCsUSDC(*p[3].VBigDecimal)
	tx, err4 := hexutil.Decode(*p[4].VString)
	if errors.Join(err1, err2, err3, err4) != nil || len(to) != 32 || len(tx) != 32 {
		return f, nil, false
	}
	f, err := cert.NewMint(uint64(*p[0].VLong), [32]byte(to), amount, units.Price(price), [32]byte(tx))
	if err != nil {
		return f, nil, false
	}
	for _, s := range strings.Split(*p[5].VString, "0x")[1:] {
		b, err := hexutil.Decode("0x" + s)
		if err != nil || len(b) != 65 || len(sigs) == rwMaxWallets {
			return f, nil, false
		}
		sigs = append(sigs, [65]byte(b))
	}
	return f, sigs, len(sigs) > 0
}

// mintCall takes one successful call of Mint: a set change, a mint, a witness report, and for any call the closing of
// epochs.
func (e *Env) mintCall(h *rwHistory, c credits.ContractTx, t0 int64) {
	if c.TimeMs-rwWitnessMs >= t0 {
		// an open epoch closes at the first call from its end + 10 minutes on; at most two are open
		for back := uint64(1); back <= 2; back++ {
			if cur := period.Epoch(c.TimeMs-rwWitnessMs, t0); cur >= back {
				if old, ok := h.CloseMs[cur-back]; !ok || c.TimeMs < old {
					h.CloseMs[cur-back] = c.TimeMs
				}
			}
		}
	}
	if f, ok := relayedFact(c); ok {
		setRelayed(h, rwEvent{ID: c.ID, TimeMs: c.TimeMs}, f)
		return
	}
	if c.Method != "mint" && c.Method != "reportMintSigs" {
		return
	}
	if c.Method == "mint" {
		h.Counts[rwCountMints]++
	}
	f, sigs, ok := mintFactOf(c)
	set, _, known := setBefore(h.Events, len(h.Events))
	if !ok || !known || c.TimeMs < t0 {
		return
	}
	digest := cert.Digest(e.Cfg.Polygon.ChainID, f, e.bridge(), vaultAddress(e))
	x := rwEvent{ID: c.ID, TimeMs: c.TimeMs, Kind: rwReport, Mint: fieldU64(f, 0), Hash: f.StructHash(e.bridge()),
		Nonce: set.Nonce}
	if c.Method == "mint" {
		x.Kind, x.Epoch = rwMint, period.Epoch(c.TimeMs, t0)
	}
	for _, sig := range sigs {
		signer, err := eip712.Recover(digest, sig)
		if err != nil {
			continue
		}
		i := slices.IndexFunc(set.Members, func(m cert.Member) bool { return m.Signer == signer })
		if i >= 0 && !slices.Contains(x.Who, set.Members[i].NodeWallet) {
			x.Who = append(x.Who, set.Members[i].NodeWallet)
		}
	}
	h.add(x)
}

// buildMint is the Participation payload of a mint epoch as Mint's Witness makes it: per member of the copy at the
// closing call, then the other counted wallets by their base58 text, its signatures within 10 minutes of a mint, by
// the copy of that time, and the mints of the epoch as expected. "" for an epoch without a mint; ok is false without
// the set of the closing call.
func buildMint(h *rwHistory, ep uint64) (payload string, ok bool) {
	type record struct {
		x      rwEvent
		mask   map[[32]byte]bool
		nonce  uint64
		frozen bool
	}
	records := map[uint64]*record{}
	done := map[[32]byte]uint64{}
	count := func(w [32]byte) {
		if _, ok := done[w]; ok || len(done) < rwMaxWallets {
			done[w]++
		}
	}
	expected := uint64(0)
	for _, x := range h.Events {
		switch x.Kind {
		case rwMint:
			if x.Epoch != ep {
				continue
			}
			r := &record{x: x, mask: map[[32]byte]bool{}, nonce: x.Nonce}
			records[x.Mint] = r
			expected++
			for _, w := range x.Who {
				r.mask[w] = true
				count(w)
			}
		case rwReport:
			r := records[x.Mint]
			if r == nil {
				continue
			}
			if r.nonce != x.Nonce {
				r.nonce, r.mask, r.frozen = x.Nonce, map[[32]byte]bool{}, true
			}
			if x.Hash != r.x.Hash {
				continue
			}
			for _, w := range x.Who {
				if !r.mask[w] {
					r.mask[w] = true
					if !r.frozen && x.TimeMs-r.x.TimeMs <= rwWitnessMs {
						count(w)
					}
				}
			}
		}
	}
	if expected == 0 {
		return "", true
	}
	// the set before the closing call: the lazy close runs before what that call does
	i := len(h.Events)
	for i > 0 && h.Events[i-1].TimeMs >= h.CloseMs[ep] {
		i--
	}
	set, _, known := setBefore(h.Events, i)
	if !known {
		return "", false
	}
	var rows []string
	seen := map[[32]byte]bool{}
	add := func(w [32]byte) {
		if len(seen) < rwMaxWallets && !seen[w] {
			seen[w] = true
			rows = append(rows, base58.Encode(w[:])+":"+strconv.FormatUint(done[w], 10)+":"+
				strconv.FormatUint(expected, 10))
		}
	}
	for _, m := range set.Members {
		add(m.NodeWallet)
	}
	others := map[string][32]byte{}
	for w := range done {
		others[base58.Encode(w[:])] = w
	}
	for _, k := range rwSortedKeys(others) {
		add(others[k])
	}
	return strings.Join(rows, ","), true
}

// setsCurrent reports that the newest set of the history is the one the copy holds now.
func (e *Env) setsCurrent(ctx context.Context, t cert.Target, h rwHistory) (bool, error) {
	now, err := e.Ten.Target(t).CopySet(ctx, -1)
	if err != nil {
		return false, fmt.Errorf("loops: set of %s: %w", t, err)
	}
	set, _, ok := setBefore(h.Events, len(h.Events))
	return ok && set.Nonce == now.Nonce, nil
}

// channelsMatch reports that the history holds as many calls of each channel as the contract counts.
func (e *Env) channelsMatch(ctx context.Context, t cert.Target, h rwHistory, names ...string) (bool, error) {
	ends, err := e.Ten.Target(t).Channels(ctx)
	if err != nil {
		return false, fmt.Errorf("loops: channels of %s: %w", t, err)
	}
	for _, name := range names {
		i := slices.IndexFunc(ends, func(c contracts.ChannelEnd) bool { return c.Channel == name })
		if i < 0 || ends[i].Counter != h.Counts[name]+h.Waiting[name] {
			return false, nil
		}
	}
	return true, nil
}

func rwSortedKeys(m map[string][32]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
