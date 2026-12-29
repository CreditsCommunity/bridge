// Package pipeline is where every certificate passes (spec 7.10): it signs a fact once, publishes the signature,
// collects those of the other members from their files and from Registry's post calls, and relays the certificate to
// each of its targets.
//
// Signing order: the fact is recorded in the store first (synced), then signed, then published, so that no two facts
// are ever signed for one key. A peer only ever contributes a signature over the digest of the fact this relayer
// built itself. A relay costs a fee also when it is refused, and a real node gives no reason (plan Decision 36): the
// pipeline checks what it can read before sending, and backs off after a refusal with a state kept in the store.
package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/clock"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/meter"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	// maxQueue bounds the certificates being worked on (those delivered and only waiting to be read again at depth
	// are not counted, up to as many again). When it is full, Sign refuses a new one before it records
	// or signs anything, so the caller (which keeps its own cursor) tries again later: nothing is dropped.
	maxQueue = 4096
	// maxExtra is the most extra members of an item: a signer set has no more.
	maxExtra = 64
	// peerBudget bounds the time one peer may take in a Collect; the peers are read at the same time.
	peerBudget = 5 * time.Second
)

// ErrQueueFull refuses a new certificate while maxQueue are being worked on.
var ErrQueueFull = errors.New("pipeline: queue full")

// The alarms (Alarms).
const (
	AlarmCertConflict    = "cert-conflict"
	AlarmRelayRefused    = "relay-refused:" // followed by the type name
	AlarmDecisionExpired = "decision-expired"
	// AlarmEpochExpired is a Payees or Participation not relayed before its epoch moved on: it is never sent.
	AlarmEpochExpired = "epoch-expired"
	// AlarmUnconfigured is a certificate left out of the queue: its remaining targets have no adapter.
	AlarmUnconfigured = "unconfigured-target"
	// AlarmSubmitBehind: for ten minutes no submit step has read the queue to its end. Everything in it is still
	// reached in turn; the cause is a slow node or more certificates than the relays keep up with.
	AlarmSubmitBehind = "submit-behind"
)

// Item is one certificate to sign and relay.
type Item struct {
	Fact cert.Fact
	// Seq is the Credits block of the source record, 0 for Polygon.
	Seq int64
	// Targets are the contracts it is relayed to; empty means cert.Targets(Fact).
	Targets []cert.Target
	// Strict is a channel applied in key order (Burn, ExchangeDebits).
	Strict bool
	// NotBefore is the block time before which it is not submitted, ms.
	NotBefore int64
	// Extra are members whose signatures are wanted besides those of the targets' copies (a SignerSet for nonce j:
	// the members of set j-1). Every member of both is then asked until it has signed or the certificate is done.
	// Theirs count only for Signatures: a target gets those of its own copy. They are not stored: the caller gives
	// them again with Sign.
	Extra []cert.Member
}

// Store is what the pipeline keeps in the relayer's store; *store.Store is one.
type Store interface {
	RecordFact(rec store.CertRecord) error
	SetCertSig(t cert.Type, key string, structHash [32]byte, sig [65]byte) error
	ReplaceCertSigner(t cert.Type, key string, structHash, digest [32]byte, sig [65]byte) error
	Cert(t cert.Type, key string) (store.CertRecord, bool, error)
	CertsSince(ms int64) ([]store.CertRecord, error)
	CertsAfter(seq uint64, n int) ([]store.SeqCert, error)
	Report(key string) ([]byte, bool, error)
	PutReport(key string, data []byte) error
	RelayState(t cert.Type, key string, target cert.Target) (store.RelayRec, bool, error)
	SetRelayState(t cert.Type, key string, target cert.Target, rec store.RelayRec) error
	Intent(key string, hash [32]byte, atMs int64) (bool, error)
	IntentState(key string) (store.IntentStatus, bool, error)
	SetIntentState(key string, state store.IntentStatus) error
	UncertainSeq() (int64, error)
	Cursor(cursor string) (uint64, error)
	SetCursor(cursor string, v uint64) error
}

// Signer is the relayer's certificate key; *keys.ECKey is one.
type Signer interface {
	Address() common.Address
	SignDigest(digest [32]byte) ([65]byte, error)
}

// Binder is a Signer that signs only in the name of the step whose context asks, and for a certificate of type t.
type Binder interface {
	Bind(ctx context.Context, t cert.Type) Signer
}

type loweringKey struct{}

// WithLowering says that the step that signs under ctx has judged the certificate to lower risk: a Decision, a
// Slashed or a FalseClaim is then signed while the watchdog fails. What signs stored records again never says so.
func WithLowering(ctx context.Context) context.Context {
	return context.WithValue(ctx, loweringKey{}, true)
}

// Lowering is whether ctx says so.
func Lowering(ctx context.Context) bool {
	b, _ := ctx.Value(loweringKey{}).(bool)
	return b
}

func (p *Pipeline) signer(ctx context.Context, t cert.Type) Signer {
	if b, ok := p.d.Signer.(Binder); ok {
		return b.Bind(ctx, t)
	}
	return p.d.Signer
}

// Depth says whether a block is deep enough to rely on, and which block was last uncertain; credits.Health is one.
type Depth interface {
	SafeToSign(seq int64) bool
	Uncertain() int64
}

// Deps is what a pipeline works with.
type Deps struct {
	Store Store
	Pub   *publish.Publisher
	Peers publish.PeerFetcher
	// Posts reads Registry's post calls; one instance for the life of the relayer. nil: none are read.
	Posts *publish.PostScan
	Ten   func() contracts.Ten
	// Balance is the node wallet's CS: the fee of a relay is what it lost over it. nil records no fees.
	Balance func(ctx context.Context) (units.CS, error)
	Vault   common.Address
	ChainID uint64
	Bridge  [32]byte
	Signer  Signer
	Self    [32]byte // the node wallet
	Clock   clock.Clock
	Rand    *rand.Rand
	Faults  faults.Set
	Cfg     config.RelayerCfg
	Log     *slog.Logger
	// MemberURLs maps a member's signer to its signatureUrl.
	MemberURLs func() map[common.Address]string
	// Source builds a certificate of a channel that was never signed, for Resend. nil: such keys are skipped.
	Source func(ctx context.Context, channel, key string) (Item, bool, error)
	// Own fetches this relayer's own files through its public URL (publish.NewSelfPeers); nil: Peers.
	Own publish.PeerFetcher
	// Decisions are the executed decisions as read from Gov (Task 30): with those this relayer signed, they tell
	// which subjects a target has seen and which decisions are superseded. nil: only the signed ones.
	Decisions func(ctx context.Context) ([]cert.Fact, error)
	// Depth is that of the cycle's block watch and Head the node's last block: with them a relay read as done from
	// head state is read again once that head is deep. Without them none is ever taken as confirmed.
	Depth func() Depth
	Head  func(ctx context.Context) (int64, error)
	// Prior is asked before a key that the store does not hold is recorded. An error that is store.ErrConflict
	// says that this relayer has already published a signature of another fact for it: nothing is signed. nil:
	// not asked.
	Prior func(ctx context.Context, f cert.Fact) error
	// FormerKey says that every one of targets still holds this relayer with a former key, not the running one: a
	// signature made with that key is then the one that counts, and is left in place. nil: never.
	FormerKey func(targets []cert.Target) bool
	// MaxInFlight is the relays made at once; 0 or 1 sends each before the next is decided.
	MaxInFlight int
	// Turn is how long each relayer waits for the one before it to send a certificate.
	Turn time.Duration
	// Wallet says whether the operator holds the node wallet: nothing is sent then. nil: never.
	Wallet Wallet
}

// Wallet is the hold of the node wallet; credits.Holder is one.
type Wallet interface {
	Held() (until time.Time, held bool)
}

type id struct {
	t   cert.Type
	key string
}

type entry struct {
	Item
	hash, digest [32]byte
	signedAtMs   int64
	// sigs are the signatures by signer, this relayer's included.
	sigs map[common.Address][65]byte
	// mine is this relayer's signature as published: a former key's while that one counts. It is what open.json holds.
	mine [65]byte
	// delay is the wall time (ms) before which a target is not submitted, chosen once.
	delay map[cert.Target]int64
	// again is the same for a Payout that waits, chosen when a claim slot is seen free.
	again map[cert.Target]int64
	// postedAtMs is the wall time of the last post (or of first seeing, after a restart, that one was made); landed
	// is set once this relayer's post is read in Registry's history.
	postedAtMs int64
	landed     bool
}

// Pipeline is safe for concurrent use; a step holds it for its whole length.
type Pipeline struct {
	d   Deps
	log *slog.Logger
	mu  sync.Mutex
	q   map[id]*entry
	// former: a queued certificate keeps a signature of a former key (Deps.FormerKey)
	former bool
	// awaiting are the queued certificates delivered to every configured target and not yet confirmed at depth.
	awaiting map[id]bool
	ids      []id // in first-seen order
	self     common.Address

	conflict bool
	// stale are the types whose open.json is to be written again (open.go).
	stale map[cert.Type]bool
	// missed are, by type, the NotBefore of the newest certificate of an epoch dropped because the epoch had moved on.
	missed map[cert.Type]int64
	// expired are the decisions dropped as too old; latest is the highest seq signed of each decision subject.
	expired map[id]subjectSeq
	latest  map[string]uint64
	// decided are the Decisions recorded, by key: read from the store once (decidedRead), then kept up to date, so
	// that no step reads every certificate again.
	decided     map[string]cert.Fact
	decidedRead bool
	// crashes are the facts at which the fault crash-after-store struck (faults build only)
	crashes      map[id]bool
	unconfigured map[id]bool
	// published is the file of this relayer written or seen last; ownCheck and ownSince are when it was last read
	// through the public URL and since when that fails (0: it does not).
	published          id
	ownCheck, ownSince int64
	// down is, by signer, the wall time (ms) a peer has been failing since.
	down  map[common.Address]int64
	round int
	// posted keeps posted signatures of certificates not signed yet (postlog.go).
	posted   postCache
	postFrom int64
	scanned  bool
	// postsRead: the last Collect read Registry's history to its end.
	postsRead bool

	peerBudget time.Duration
	maxQueue   int
	// rechecks counts the certificates the running SubmitStep has read again.
	rechecks int
	// resume is where the SubmitStep that was last cut by its time stopped reading; behindSince is the wall time (ms)
	// since which no step has read the queue to its end, 0 when the last one did.
	// reads are the values the running SubmitStep read for ready; nil outside a step.
	reads map[string]keptRead
	// ahead is what a pass of the running SubmitStep has still to look at, the one in hand first.
	ahead []pair
	// perCall is the most entries of a batch call (tests of the single calls set 1).
	perCall int
	// clock is the time a SubmitStep's budget is measured in.
	clock stepClock
	// chain: a batch of burns ends at next - 1, so that next may join it though Custody has not taken those before.
	chain struct {
		on   bool
		next uint64
	}
	resume      pair
	resumeFront pair // the same among the superseding ones, read before the rest
	behindSince int64
}

// New is a pipeline with an empty queue (Restore fills it from the store).
func New(d Deps) *Pipeline {
	log := d.Log
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Pipeline{d: d, log: log, q: map[id]*entry{}, awaiting: map[id]bool{}, expired: map[id]subjectSeq{}, missed: map[cert.Type]int64{}, latest: map[string]uint64{},
		decided:      map[string]cert.Fact{},
		unconfigured: map[id]bool{}, down: map[common.Address]int64{}, perCall: batchEntries, clock: stepClock{time.Now, context.WithDeadline},
		self: d.Signer.Address(), peerBudget: peerBudget, maxQueue: maxQueue}
}

func (p *Pipeline) nowMs() int64 { return p.d.Clock.Now().UnixMilli() }

func (p *Pipeline) withheld(t cert.Type) bool {
	if !p.d.Faults.Has(faults.Withhold) {
		return false
	}
	arg := p.d.Faults.Arg(faults.Withhold)
	return arg == "all" || slices.Contains(strings.Split(arg, ","), t.Name())
}

type subjectSeq struct {
	subject string
	seq     uint64
}

// subjectOf is a Decision's (kind, key) and seq.
func subjectOf(f cert.Fact) subjectSeq {
	key, _, _ := strings.Cut(f.Payload, "|")
	seq, _ := strconv.ParseUint(f.Fields[2], 10, 64) // cert.Parse accepted it
	return subjectSeq{f.Fields[1] + "|" + key, seq}
}

func (p *Pipeline) note(f cert.Fact) {
	if f.Type == cert.Decision {
		s := subjectOf(f)
		p.latest[s.subject] = max(p.latest[s.subject], s.seq)
	}
}

// configured reports that one of targets has an adapter.
func (p *Pipeline) configured(targets []cert.Target) bool {
	ten := p.d.Ten()
	return slices.ContainsFunc(targets, func(t cert.Target) bool { return ten.Target(t) != nil })
}

// Sign records, signs, publishes and queues it. The same fact again changes nothing; another fact for a key already
// signed is store.ErrConflict and the alarm cert-conflict, and nothing is signed.
func (p *Pipeline) Sign(ctx context.Context, it Item) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	defer p.writeOpen()
	return p.sign(ctx, it)
}

func (p *Pipeline) sign(ctx context.Context, it Item) error {
	f := it.Fact
	if p.withheld(f.Type) {
		p.log.Warn("fault: withheld", "type", f.Type.Name(), "key", f.Key())
		return nil
	}
	if len(it.Targets) == 0 {
		it.Targets = cert.Targets(f)
	}
	if len(it.Targets) == 0 {
		return fmt.Errorf("pipeline: %s has no target", f.Type.Name())
	}
	if len(it.Extra) > maxExtra {
		return fmt.Errorf("pipeline: %d extra members", len(it.Extra))
	}
	k := id{f.Type, f.Key()}
	hash := f.StructHash(p.d.Bridge)
	var targets uint16
	for _, t := range it.Targets {
		if t < cert.TargetToken || t > cert.TargetRewards {
			return fmt.Errorf("pipeline: target %d", int(t))
		}
		targets |= 1 << t
	}
	_, queued := p.q[k]
	settled := false
	if !queued {
		var err error
		if settled, err = p.settled(k, it.Targets); err != nil {
			return err
		}
		// a signer set is never refused: a copy behind takes nothing that needs a newer member until it has it, and
		// the caller bounds how many there are
		if !settled && f.Type != cert.SignerSet && p.configured(it.Targets) && p.full() {
			open, err := p.open(k, it.Targets)
			if err != nil {
				return err
			}
			if len(open) > 0 {
				return ErrQueueFull
			}
		}
	}
	// a fact already recorded is not written (and synced) again
	rec, found, err := p.d.Store.Cert(f.Type, k.key)
	if err != nil {
		return fmt.Errorf("pipeline: reading the record of %s %s: %w", f.Type.Name(), k.key, err)
	}
	if !found && p.d.Prior != nil {
		if err := p.d.Prior(ctx, f); err != nil {
			if errors.Is(err, store.ErrConflict) {
				p.conflict = true
				p.log.Error("alarm "+AlarmCertConflict, "type", f.Type.Name(), "key", k.key, "error", err)
			}
			return fmt.Errorf("pipeline: %s %s: %w", f.Type.Name(), k.key, err)
		}
	}
	fresh := !found || rec.Hash != hash
	if fresh {
		rec = store.CertRecord{Type: f.Type, Key: k.key, Hash: hash, AtMs: p.nowMs(), Fields: f.FieldsText(),
			Payload: f.Payload, Seq: it.Seq, NotBefore: it.NotBefore, Targets: targets, Strict: it.Strict}
		err := p.d.Store.RecordFact(rec)
		if errors.Is(err, store.ErrConflict) {
			p.conflict = true
			p.log.Error("alarm "+AlarmCertConflict, "type", f.Type.Name(), "key", k.key, "hash", hexutil.Encode(hash[:]))
		}
		if err != nil {
			return fmt.Errorf("pipeline: recording %s %s: %w", f.Type.Name(), k.key, err)
		}
		if f.Type == cert.Decision {
			p.decided[k.key] = f
		}
	}
	if p.d.Faults.Has(faults.CrashAfterStore) && p.d.Faults.Arg(faults.CrashAfterStore) == "sign-"+f.Type.Name() {
		// every time for a fact this process stored, as one that is dead; never for an older one a start takes up
		if fresh {
			if p.crashes == nil {
				p.crashes = map[id]bool{}
			}
			p.crashes[k] = true
		}
		if p.crashes[k] {
			panic("fault: crash-after-store " + f.Type.Name())
		}
	}
	digest := cert.Digest(p.d.ChainID, f, p.d.Bridge, p.d.Vault)
	sig, own := rec.Sig, p.self
	if sig == ([65]byte{}) {
		if sig, err = p.signer(ctx, f.Type).SignDigest(digest); err != nil {
			return fmt.Errorf("pipeline: %w", err)
		}
		if err := p.d.Store.SetCertSig(f.Type, k.key, hash, sig); err != nil {
			return fmt.Errorf("pipeline: %w", err)
		}
		// the time line of the load suite (faults build only): at is the block that had to be deep
		if f.Type == cert.MintOrder {
			meter.First("signed", k.key, it.Seq)
		}
	} else if a, err := recovered(digest, sig); err == nil && a != p.self && p.d.FormerKey != nil &&
		p.d.FormerKey(it.Targets) {
		// signed with a former key, which every target still holds: that signature counts there and one of the
		// running key does not. It is left until a target knows the running key (review F3-3); Collect looks again
		own, p.former = a, true
	} else if err != nil || a != p.self {
		// signed with a former key of this relayer: the same fact is signed again
		was, known := a, err == nil
		if sig, err = p.signer(ctx, f.Type).SignDigest(digest); err != nil {
			return fmt.Errorf("pipeline: %w", err)
		}
		if err := p.postAgain(k); err != nil {
			return err
		}
		if err := p.d.Store.ReplaceCertSigner(f.Type, k.key, hash, digest, sig); err != nil {
			return fmt.Errorf("pipeline: %w", err)
		}
		// only now that the new signature is stored: after a refused signing the old one stays
		if e := p.q[k]; e != nil {
			if known {
				delete(e.sigs, was)
			}
			e.sigs[p.self] = sig
		}
	}
	if err := p.publish(f, hash, digest, sig); err != nil {
		return err
	}
	p.note(f)
	if e := p.q[k]; e != nil && e.mine != sig {
		e.mine = sig
		p.reopen(k.t)
	}
	if queued && it.Extra != nil {
		p.q[k].Extra = it.Extra
	}
	if queued || settled {
		return nil
	}
	if !p.configured(it.Targets) {
		p.leaveOut(k)
		return nil
	}
	delete(p.unconfigured, k)
	p.enqueue(k, it, hash, digest, sig, own, rec.AtMs)
	return nil
}

// resignFormer signs again, with the running key, the queued certificates left with a signature of a former key,
// once a target of theirs no longer holds that key; p.mu is held.
func (p *Pipeline) resignFormer(ctx context.Context) error {
	if !p.former {
		return nil
	}
	p.former = false
	var errs []error
	for _, k := range slices.Clone(p.ids) {
		e := p.q[k]
		if _, mine := e.sigs[p.self]; mine {
			continue
		}
		if err := p.sign(ctx, e.Item); err != nil {
			errs = append(errs, err)
			p.former = true // tried again in the next cycle
		}
	}
	return errors.Join(errs...)
}

func (p *Pipeline) enqueue(k id, it Item, hash, digest [32]byte, sig [65]byte, own common.Address, atMs int64) {
	e := &entry{Item: it, hash: hash, digest: digest, signedAtMs: atMs,
		sigs: map[common.Address][65]byte{own: sig}, mine: sig, delay: map[cert.Target]int64{}, again: map[cert.Target]int64{}}
	for _, s := range p.posted.take(k) {
		e.add(s)
	}
	p.q[k] = e
	p.ids = append(p.ids, k)
	p.reopen(k.t)
	if p.delivered(k) {
		p.awaiting[k] = true
	}
}

func (p *Pipeline) full() bool {
	return len(p.q)-len(p.awaiting) >= p.maxQueue || len(p.q) >= 2*p.maxQueue
}

// leaveOut remembers for the alarm a certificate kept out of the queue; past maxQueue of them the alarm stands
// anyway.
func (p *Pipeline) leaveOut(k id) {
	if p.unconfigured[k] || len(p.unconfigured) >= p.maxQueue {
		return
	}
	p.log.Error("alarm "+AlarmUnconfigured, "type", k.t.Name(), "key", k.key)
	p.unconfigured[k] = true
}

// add keeps sig under the signer it recovers to over the fact's digest.
func (e *entry) add(sig [65]byte) {
	a, err := eip712.Recover(e.digest, sig)
	if err != nil {
		return
	}
	if _, ok := e.sigs[a]; !ok {
		e.sigs[a] = sig
	}
}

// publish writes this relayer's file, unless it is there already or the fault no-https is on. The file names the key
// that made sig: a former one, for a certificate that was settled before the key changed.
func (p *Pipeline) publish(f cert.Fact, hash, digest [32]byte, sig [65]byte) error {
	if p.d.Faults.Has(faults.NoHTTPS) {
		return nil
	}
	file := publish.CertFile{Type: f.Type.Name(), Key: f.Key(), StructHash: hexutil.Encode(hash[:]),
		Fields: f.FieldsText(), Payload: f.Payload, Signature: hexutil.Encode(sig[:])}
	old, found, err := p.d.Pub.GetCert(f.Type, f.Key())
	if found = err == nil && found; found {
		// the same signature over the same fact is the same signer's: it is not recovered again (a start reads every
		// certificate ever signed)
		file.Signer = old.Signer
		if old == file && common.IsHexAddress(old.Signer) {
			p.published = id{f.Type, f.Key()}
			return nil
		}
	}
	signer, err := recovered(digest, sig)
	if err != nil {
		signer = p.self
	}
	file.Signer = signer.Hex()
	if err := p.d.Pub.PutCert(file); err != nil {
		return fmt.Errorf("pipeline: publishing %s %s: %w", f.Type.Name(), f.Key(), err)
	}
	p.published = id{f.Type, f.Key()}
	return nil
}

// settled reports that every target has a Final record, or a Done one confirmed at depth.
func (p *Pipeline) settled(k id, targets []cert.Target) (bool, error) {
	for _, t := range targets {
		rec, _, err := p.d.Store.RelayState(k.t, k.key, t)
		if err != nil {
			return false, fmt.Errorf("pipeline: %w", err)
		}
		if !settledFor(rec) {
			return false, nil
		}
	}
	return true, nil
}

// prune drops the certificates settled at every target (their state stays in the store) and, with an alarm, those
// whose remaining targets have no adapter (Restore queues them again). A Done not yet confirmed at depth stays.
func (p *Pipeline) prune() error {
	var first error
	ten := p.d.Ten()
	p.ids = slices.DeleteFunc(p.ids, func(k id) bool {
		open, configured, unconfirmed := false, false, false
		for _, t := range p.q[k].Targets {
			rec, _, err := p.d.Store.RelayState(k.t, k.key, t)
			if err != nil {
				first = err
				return false
			}
			switch {
			case settledFor(rec):
			case rec.State == store.RelayDone:
				unconfirmed = true
			default:
				open = true
				configured = configured || ten.Target(t) != nil
			}
		}
		delete(p.awaiting, k)
		if configured {
			return false
		}
		if open {
			p.leaveOut(k)
		}
		if unconfirmed {
			p.awaiting[k] = true
			return false
		}
		delete(p.q, k)
		p.reopen(k.t)
		return true
	})
	return first
}

// itemOf rebuilds the item of a stored record.
func (p *Pipeline) itemOf(rec store.CertRecord) (Item, error) {
	f, err := cert.Parse(rec.Type, rec.Fields, rec.Payload)
	if err != nil {
		return Item{}, fmt.Errorf("pipeline: stored %s %s: %w", rec.Type.Name(), rec.Key, err)
	}
	if f.StructHash(p.d.Bridge) != rec.Hash || f.Key() != rec.Key {
		return Item{}, fmt.Errorf("pipeline: stored %s %s is not the recorded fact: %w", rec.Type.Name(), rec.Key,
			store.ErrCorrupt)
	}
	it := Item{Fact: f, Seq: rec.Seq, Strict: rec.Strict, NotBefore: rec.NotBefore}
	for t := cert.TargetToken; t <= cert.TargetRewards; t++ {
		if rec.Targets&(1<<t) != 0 {
			it.Targets = append(it.Targets, t)
		}
	}
	return it, nil
}

const (
	// restorePage is how many stored certificates Restore holds at a time.
	restorePage = 2000
	// restoredReport is Restore's mark in the store; maxOpenBelow bounds its list.
	restoredReport = "restart/restored"
	maxOpenBelow   = 1024
)

// restoredMark says how far the stored certificates were found settled at an earlier start: every one recorded up to
// Through (in the order of the store's records) was settled at all its targets, with its file published, but those of
// Open. A settled relay never changes, so a later start looks at those only for their files (stress S2-3).
type restoredMark struct {
	Through uint64   `json:"through"`
	Open    []uint64 `json:"open,omitempty"`
}

func (p *Pipeline) restored() (m restoredMark, err error) {
	data, ok, err := p.d.Store.Report(restoredReport)
	if err != nil || !ok {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return restoredMark{}, nil // not readable: everything is looked at again
	}
	return m, nil
}

// Restore queues every stored certificate that is not settled at all its targets, in the order first recorded. A fact
// recorded and not yet signed (a crash in between) is signed: it is the same fact. So is one signed with a former key.
// The certificates are read a page at a time, and what was found settled is marked in the store: a start with years
// behind it reads the old ones without working on them again. A Restore that is cut (ctx) has kept what it did.
func (p *Pipeline) Restore(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	defer p.writeOpen()
	mark, err := p.restored()
	if err != nil {
		return fmt.Errorf("pipeline: %w", err)
	}
	wasOpen := map[uint64]bool{}
	for _, seq := range mark.Open {
		wasOpen[seq] = true
	}
	next := restoredMark{Through: mark.Through}
	advancing, complete, allDecided := true, false, true
	var errs []error
	var seq uint64
	for !complete {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		page, err := p.d.Store.CertsAfter(seq, restorePage)
		if err != nil {
			return fmt.Errorf("pipeline: %w", err)
		}
		complete = len(page) == 0
		for _, sc := range page {
			seq = sc.Seq
			ok, err := p.restore(ctx, sc.CertRecord, seq <= mark.Through && !wasOpen[seq])
			if err != nil {
				errs = append(errs, err)
				_, noted := p.decided[sc.Key]
				allDecided = allDecided && (sc.Type != cert.Decision || noted)
			}
			switch {
			case seq <= mark.Through:
				if !ok {
					next.Open = append(next.Open, seq)
				}
			case !advancing:
			case ok:
				next.Through = seq
			case len(next.Open) < maxOpenBelow:
				next.Open, next.Through = append(next.Open, seq), seq
			default:
				advancing = false // too many are open: from here on the next start looks at all again
			}
		}
	}
	for _, old := range mark.Open {
		if old > seq { // not reached by a Restore that was cut
			next.Open = append(next.Open, old)
		}
	}
	if complete && allDecided {
		p.decidedRead = true
	}
	if data, err := json.Marshal(next); err != nil {
		errs = append(errs, err)
	} else if err := p.d.Store.PutReport(restoredReport, data); err != nil {
		errs = append(errs, fmt.Errorf("pipeline: %w", err))
	}
	return errors.Join(errs...)
}

// leftToItsStep says that rec has no signature and its block is one that became uncertain, or an older one: the fact
// may be in no contract any more. What signs stored records again leaves it to the step it came from, which reads the
// fact anew. A record of no Credits block is not one of these.
func (p *Pipeline) leftToItsStep(rec store.CertRecord) (bool, error) {
	if rec.Sig != ([65]byte{}) || rec.Seq <= 0 {
		return false, nil
	}
	uncertain, err := p.d.Store.UncertainSeq()
	if err != nil {
		return false, fmt.Errorf("pipeline: %w", err)
	}
	return rec.Seq <= uncertain, nil
}

// restore is Restore for one record. known: an earlier start found it settled and published. ok says that it is
// settled and published now.
func (p *Pipeline) restore(ctx context.Context, rec store.CertRecord, known bool) (ok bool, err error) {
	if rec.Fields == "" && rec.Payload == "" {
		return true, nil // recorded without its fact
	}
	// the decisions are all kept, and an expired certificate of an epoch raises its alarm again
	if known && rec.Type != cert.Decision && !epochFact(rec.Type) && rec.Sig != ([65]byte{}) {
		if p.d.Faults.Has(faults.NoHTTPS) {
			return true, nil
		}
		if has, err := p.d.Pub.HasCert(rec.Type, rec.Key); err == nil && has {
			return true, nil
		}
	}
	it, err := p.itemOf(rec)
	if err != nil {
		return false, err
	}
	if rec.Type == cert.Decision {
		p.decided[rec.Key] = it.Fact
	}
	p.note(it.Fact)
	if err := p.recallExpired(it); err != nil {
		return false, err
	}
	settled, err := p.settled(id{rec.Type, rec.Key}, it.Targets)
	switch {
	case err != nil:
		return false, err
	case settled && rec.Sig != ([65]byte{}):
		// a deleted file is written again. Nobody needs a signature of the present key: none is made
		digest := cert.Digest(p.d.ChainID, it.Fact, p.d.Bridge, p.d.Vault)
		return true, p.publish(it.Fact, rec.Hash, digest, rec.Sig)
	}
	if left, err := p.leftToItsStep(rec); err != nil || left {
		return false, err
	}
	return false, p.sign(ctx, it)
}

// keepDecided takes the Decisions of all the stored certificates.
func (p *Pipeline) keepDecided(recs []store.CertRecord) error {
	for _, rec := range recs {
		if rec.Type != cert.Decision || rec.Fields == "" {
			continue
		}
		it, err := p.itemOf(rec)
		if err != nil {
			return err
		}
		p.decided[rec.Key] = it.Fact
	}
	p.decidedRead = true
	return nil
}

// RecheckSent reads again, at a start, what became of the calls sent and not yet seen done (spec 7.9): one that
// getCertDone shows is done; the others stay queued, with their back-off. Final records are left alone.
func (p *Pipeline) RecheckSent(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	var errs []error
	for _, k := range p.ids {
		for _, t := range p.q[k].Targets {
			rec, _, err := p.d.Store.RelayState(k.t, k.key, t)
			if err != nil {
				return fmt.Errorf("pipeline: %w", err)
			}
			c := p.d.Ten().Target(t)
			if rec.State != store.RelaySent || c == nil {
				continue
			}
			cd, err := c.CertDone(ctx, k.t, k.key)
			if err == nil {
				_, err = p.done(ctx, k, t, rec, cd)
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("pipeline: %s %s at %s: %w", k.t.Name(), k.key, t, err))
			}
		}
	}
	return errors.Join(append(errs, p.prune())...)
}

// recallExpired raises again the alarm of a decision dropped as too old.
func (p *Pipeline) recallExpired(it Item) error {
	if epochFact(it.Fact.Type) {
		for _, t := range it.Targets {
			rec, _, err := p.d.Store.RelayState(it.Fact.Type, it.Fact.Key(), t)
			if err != nil {
				return fmt.Errorf("pipeline: %w", err)
			}
			if rec.State == store.RelayFinal && rec.Answer == answerExpired {
				p.miss(it.Fact.Type, it.NotBefore)
			}
		}
		return nil
	}
	if it.Fact.Type != cert.Decision {
		return nil
	}
	for _, t := range it.Targets {
		rec, _, err := p.d.Store.RelayState(cert.Decision, it.Fact.Key(), t)
		if err != nil {
			return fmt.Errorf("pipeline: %w", err)
		}
		if rec.State == store.RelayFinal && rec.Answer == answerExpired {
			p.expired[id{cert.Decision, it.Fact.Key()}] = subjectOf(it.Fact)
		}
	}
	return nil
}

// PendingTarget is one target of a pending certificate.
type PendingTarget struct {
	Target  cert.Target
	Signers int // collected of that target's copy
	Need    int // 0 when the copy cannot be read
	// State is collecting, waiting, sent, refused, done or final.
	State string
}

// PendingCert is a certificate not yet settled at all its targets.
type PendingCert struct {
	Type    cert.Type
	Key     string
	Targets []PendingTarget
}

// delivered reports that every configured target of the queued certificate k is done or final, confirmed at depth
// or not.
func (p *Pipeline) delivered(k id) bool {
	open, err := p.open(k, p.q[k].Targets)
	ten := p.d.Ten()
	return err == nil && !slices.ContainsFunc(open, func(t cert.Target) bool { return ten.Target(t) != nil })
}

// hotFor is how long a certificate counts as fresh work after it was signed.
const hotFor = 2 * time.Minute

// Hot reports that a certificate signed in the last two minutes is still queued: one that waits for the others'
// signatures, for its relay, or for the depth at which what follows it is signed. The relayer then begins its next cycle
// sooner. A certificate that stays longer no longer counts, so that a standstill does not make the cycles busier.
func (p *Pipeline) Hot() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.nowMs()
	for _, k := range p.ids {
		if at := p.q[k].signedAtMs; now >= at && now-at < hotFor.Milliseconds() {
			return true
		}
	}
	return false
}

// Pending are the queued certificates not yet delivered, in first-seen order.
func (p *Pipeline) Pending() []PendingCert {
	p.mu.Lock()
	defer p.mu.Unlock()
	ctx := context.Background()
	copies := p.newCopies()
	out := make([]PendingCert, 0, len(p.ids))
	for _, k := range p.ids {
		if p.delivered(k) {
			continue // waits only to be read again at depth
		}
		e := p.q[k]
		c := PendingCert{Type: k.t, Key: k.key}
		for _, t := range e.Targets {
			pt := PendingTarget{Target: t, State: "collecting"}
			if cs, ok := copies.of(ctx, e, t); ok {
				pt.Signers = len(e.of(cs.Members))
				pt.Need = cert.Need(e.Fact, cert.ThresholdsOf(len(cs.Members)))
				if pt.Signers >= pt.Need {
					pt.State = "waiting"
				}
			}
			if rec, ok, err := p.d.Store.RelayState(k.t, k.key, t); err == nil && ok {
				switch {
				case rec.State == store.RelayDone:
					pt.State = "done"
				case rec.State == store.RelayFinal:
					pt.State = "final"
				case rec.State == store.RelaySent:
					pt.State = "sent"
				case rec.Refusals > 0:
					pt.State = "refused"
				}
			}
			c.Targets = append(c.Targets, pt)
		}
		out = append(out, c)
	}
	return out
}

// Signatures is how many of members have a verified signature held for the queued certificate (t, key), this
// relayer's included: what SubmitStep would count on a copy of those members. It asks nobody. hash is the struct hash
// of the fact meant: signatures of another fact under the same key (a source record replaced since) count nothing.
func (p *Pipeline) Signatures(t cert.Type, key string, hash [32]byte, members []cert.Member) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	e := p.q[id{t, key}]
	if e == nil || e.hash != hash {
		return 0
	}
	return len(e.of(members))
}

// Alarms are the alarms that stand now, sorted.
func (p *Pipeline) Alarms() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	if p.conflict {
		out = append(out, AlarmCertConflict)
	}
	// until a later epoch's certificate of the type is applied, or for one more epoch
	for _, notBefore := range p.missed {
		if p.nowMs() < notBefore+2*epochMs {
			out = append(out, AlarmEpochExpired)
		}
	}
	for _, s := range p.expired {
		// until the subject's next decision is signed
		if p.latest[s.subject] <= s.seq {
			out = append(out, AlarmDecisionExpired)
		}
	}
	if len(p.unconfigured) > 0 {
		out = append(out, AlarmUnconfigured)
	}
	if p.behindSince != 0 && p.nowMs()-p.behindSince >= behindAfter.Milliseconds() {
		out = append(out, AlarmSubmitBehind)
	}
	for _, k := range p.ids {
		for _, t := range p.q[k].Targets {
			rec, _, err := p.d.Store.RelayState(k.t, k.key, t)
			if err == nil && alarming(rec) {
				out = append(out, AlarmRelayRefused+k.t.Name())
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// alarming is a relay refused twice, or once with a word that says it needs a person.
func alarming(rec store.RelayRec) bool {
	if rec.State == store.RelayDone || rec.State == store.RelayFinal {
		return false
	}
	word, _, _ := strings.Cut(rec.Answer, ":")
	return rec.Refusals >= 2 || rec.Refusals > 0 && slices.Contains([]string{"state", "limit", "cap", "time"}, word)
}

// channelTypes are the certificate type and targets of a channel name (spec 7.11); match filters a key's fact.
func channelTypes(channel string) (t cert.Type, targets []cert.Target, match func(cert.Fact) bool, err error) {
	all := func(cert.Fact) bool { return true }
	name, sub, _ := strings.Cut(channel, ".")
	var source cert.Target
	for x := cert.TargetToken; x <= cert.TargetRewards; x++ {
		if strings.EqualFold(x.String(), sub) {
			source = x
		}
	}
	fixed := map[string]cert.Type{"sets": cert.SignerSet, "mints": cert.Mint, "mintOrders": cert.MintOrder,
		"burns": cert.Burn, "credits": cert.ExchangeCredit, "debits": cert.ExchangeDebits, "falseClaims": cert.FalseClaim,
		"slashes": cert.Slashed, "statuses": cert.RelayerStatus, "payouts": cert.Payout,
		"conditionsDays": cert.ConditionsDay, "voteOutcomes": cert.VoteOutcome}
	if ty, ok := fixed[channel]; ok {
		return ty, cert.Targets(cert.Fact{Type: ty}), all, nil
	}
	from := func(i int) func(cert.Fact) bool {
		return func(f cert.Fact) bool { return f.Fields[i] == strconv.Itoa(int(source)) }
	}
	switch {
	case source == 0:
	case name == "flags":
		return cert.RelayerFlag, []cert.Target{cert.TargetRegistry}, from(0), nil
	case name == "participation":
		return cert.Participation, []cert.Target{cert.TargetRewards}, from(1), nil
	case name == "decisions":
		return cert.Decision, []cert.Target{source}, all, nil
	}
	return 0, nil, nil, fmt.Errorf("pipeline: unknown channel %q", channel)
}

// missingAt are the targets of the channel that have not received the record of k and may still take it.
func (p *Pipeline) missingAt(ctx context.Context, k id, targets []cert.Target) ([]cert.Target, error) {
	ten := p.d.Ten()
	var out []cert.Target
	for _, t := range targets {
		c := ten.Target(t)
		if c == nil {
			continue
		}
		rec, _, err := p.d.Store.RelayState(k.t, k.key, t)
		if err != nil {
			return nil, fmt.Errorf("pipeline: %w", err)
		}
		if rec.State == store.RelayFinal {
			continue
		}
		cd, err := c.CertDone(ctx, k.t, k.key)
		if err != nil {
			return nil, fmt.Errorf("pipeline: getCertDone %s %s at %s: %w", k.t.Name(), k.key, t, err)
		}
		if cd.State == "none" || unpaid(k.t, cd) {
			out = append(out, t)
		}
	}
	return out, nil
}

// MissingKeys are the keys of this relayer's signed certificates of channel that a target shows none for and that no
// final answer settles, in the order first signed. Records it never signed are the archive's (Task 26).
func (p *Pipeline) MissingKeys(ctx context.Context, channel string) ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.missingKeys(ctx, channel)
}

func (p *Pipeline) missingKeys(ctx context.Context, channel string) ([]string, error) {
	ty, targets, match, err := channelTypes(channel)
	if err != nil {
		return nil, err
	}
	recs, err := p.d.Store.CertsSince(0)
	if err != nil {
		return nil, fmt.Errorf("pipeline: %w", err)
	}
	slices.SortStableFunc(recs, func(a, b store.CertRecord) int { return int(a.AtMs - b.AtMs) })
	var out []string
	for _, rec := range recs {
		if rec.Type != ty || rec.Fields == "" && rec.Payload == "" {
			continue
		}
		it, err := p.itemOf(rec)
		if err != nil {
			return nil, err
		}
		if !match(it.Fact) {
			continue
		}
		missing, err := p.missingAt(ctx, id{ty, rec.Key}, intersect(it.Targets, targets))
		if err != nil {
			return nil, err
		}
		if len(missing) > 0 {
			out = append(out, rec.Key)
		}
	}
	return out, nil
}

func intersect(a, b []cert.Target) (out []cert.Target) {
	for _, t := range a {
		if slices.Contains(b, t) {
			out = append(out, t)
		}
	}
	return out
}

// Resend queues again each key of channel (all of MissingKeys when keys is empty) that a target still shows none
// for, with the stored fact and own signature; a key never signed is built by Deps.Source and signed as usual. A key
// with a final answer, or one already queued and not yet delivered, is left alone. Signatures are collected again and
// the usual order and delays apply. It returns how many were queued again.
func (p *Pipeline) Resend(ctx context.Context, channel string, keys []string) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	defer p.writeOpen()
	ty, targets, match, err := channelTypes(channel)
	if err != nil {
		return 0, err
	}
	if len(keys) == 0 {
		if keys, err = p.missingKeys(ctx, channel); err != nil {
			return 0, err
		}
	}
	n := 0
	var errs []error // one key that is not sent does not hold the others back
	for _, key := range slices.Compact(slices.Clone(keys)) {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		again, err := p.resend(ctx, channel, id{ty, key}, targets, match)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if again {
			n++
		}
	}
	return n, errors.Join(errs...)
}

func (p *Pipeline) resend(ctx context.Context, channel string, k id, targets []cert.Target,
	match func(cert.Fact) bool) (bool, error) {
	rec, found, err := p.d.Store.Cert(k.t, k.key)
	if err != nil {
		return false, fmt.Errorf("pipeline: %w", err)
	}
	if found {
		if left, err := p.leftToItsStep(rec); err != nil || left {
			return false, err
		}
	}
	var it Item
	switch {
	case found && (rec.Fields != "" || rec.Payload != ""):
		if it, err = p.itemOf(rec); err != nil {
			return false, err
		}
	case p.d.Source != nil:
		var ok bool
		if it, ok, err = p.d.Source(ctx, channel, k.key); err != nil || !ok {
			return false, err
		}
		if it.Fact.Type != k.t || it.Fact.Key() != k.key {
			return false, fmt.Errorf("pipeline: the source gave another certificate for %s %s", k.t.Name(), k.key)
		}
		if len(it.Targets) == 0 {
			it.Targets = cert.Targets(it.Fact)
		}
	default:
		return false, nil
	}
	if !match(it.Fact) {
		return false, nil
	}
	missing, err := p.missingAt(ctx, k, intersect(it.Targets, targets))
	if err != nil || len(missing) == 0 {
		return false, err
	}
	reset := false
	for _, t := range missing {
		r, _, err := p.d.Store.RelayState(k.t, k.key, t)
		if err != nil {
			return false, fmt.Errorf("pipeline: %w", err)
		}
		cd, err := p.d.Ten().Target(t).CertDone(ctx, k.t, k.key)
		if err != nil {
			return false, fmt.Errorf("pipeline: %w", err)
		}
		switch {
		case unpaid(k.t, cd):
			// a waiting Payout does not wait for its back-off on an operator's request; it still needs a free slot
			r.State, r.RetryAtMs, r.AtMs = store.RelayPending, p.nowMs(), p.nowMs()
		case r.State == store.RelayDone:
			r = store.RelayRec{State: store.RelayPending, Answer: "resend", AtMs: p.nowMs()}
		default:
			continue
		}
		if err := p.d.Store.SetRelayState(k.t, k.key, t, r); err != nil {
			return false, fmt.Errorf("pipeline: %w", err)
		}
		reset = true
	}
	e, queued := p.q[k]
	if queued && !reset {
		return false, nil // already on its way
	}
	if queued {
		delete(p.awaiting, k)
		e.sigs = map[common.Address][65]byte{p.self: e.sigs[p.self]}
		e.delay, e.again = map[cert.Target]int64{}, map[cert.Target]int64{}
		return true, nil
	}
	if err := p.sign(ctx, it); err != nil {
		return false, err
	}
	_, queued = p.q[k]
	return queued, nil
}
