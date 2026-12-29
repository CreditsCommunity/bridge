package credits

// The node wallet's one allocator (task 38c). Several transactions are in flight at once, each with an inner id of
// its own that is recorded, with what it does, before it is handed to the node. The node accepts gaps and refuses an
// id used before or more than 1,024 below the highest used; the relayer uses only the multiples of 16, so that a
// wallet program, which takes the chain's last id plus one, does not collide with it.

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

const (
	idStep       = 16
	holdDistance = 4 * idStep // an urgent call during a hold stays this far above the operator's wallet program
	idWindow     = 1024       // the node's TransactionsTail
	// MaxInFlightLimit keeps the ids in flight within half of the node's window.
	MaxInFlightLimit = 32
	// MaxHold is the longest hold of the wallet.
	MaxHold = 4 * time.Hour

	historyPage  = 100
	historyPages = 20
	// historySlack is how far before an id was given out the chain's clock may put its transaction.
	historySlack = time.Hour
	// urgentLook is how long an urgent call waits to learn what became of an earlier one.
	urgentLook = 2 * time.Second
)

// ErrHeld is a send refused because the operator holds the node wallet; nothing was sent.
var ErrHeld = errors.New("credits: the node wallet is held by the operator (relayer ctl wallet-release ends it)")

var errSubjectBusy = errors.New("credits: a call for the same subject is in flight")

// IDStore keeps the transactions by inner id and the end of a hold; store.Store is one.
type IDStore interface {
	PutInFlight(f store.InFlight) error
	DropInFlight(source [32]byte, id uint64) error
	InFlight() ([]store.InFlight, error)
	Cursor(name string) (uint64, error)
	SetCursor(name string, v uint64) error
}

// WalletOptions configure the allocator of a Node.
type WalletOptions struct {
	MaxInFlight int     // transactions at once, besides the place of the urgent ones and the pause's; 0 is 1
	Store       IDStore // nil: in memory
	Now         func() time.Time
}

type urgentKey struct{}
type subjectKey struct{}

// Urgent marks a call that may use the reserved place, and is sent during a hold: Token's pause and what it needs.
func Urgent(ctx context.Context) context.Context { return context.WithValue(ctx, urgentKey{}, true) }

func isUrgent(ctx context.Context) bool { v, _ := ctx.Value(urgentKey{}).(bool); return v }

type pauseKey struct{}

// Pause marks the call that pauses Token in an emergency: urgent, and with a place nothing else can take, so that not
// even a hanging paid read keeps it waiting.
func Pause(ctx context.Context) context.Context {
	return context.WithValue(Urgent(ctx), pauseKey{}, true)
}

// IsPause reports a context made by Pause.
func IsPause(ctx context.Context) bool { v, _ := ctx.Value(pauseKey{}).(bool); return v }

// WithSubject names what a call is about. While a call of a subject may still land, the next call of it takes its
// inner id, so that only one of them can; without a subject it is the content of the call.
func WithSubject(ctx context.Context, subject string) context.Context {
	return context.WithValue(ctx, subjectKey{}, subject)
}

type allocator struct {
	mu      sync.Mutex
	changed chan struct{} // closed and replaced when a place is freed or a hold changes
	max     int
	store   IDStore
	now     func() time.Time
	wallets map[[32]byte]*walletState
}

type walletState struct {
	recs     map[uint64]store.InFlight
	active   map[uint64]bool // records a Send of this process holds
	normal   int             // places taken, the reserved one not counted
	reserved bool
	pausing  bool    // the place of Token's pause is taken
	costs    float64 // CS: the max fees and amounts of the calls in the places
	busy     map[string]bool
	seeks    map[uint64]seek
	until    int64 // the end of the hold in ms, 0 none
}

// seek is where a search of the wallet's history for one inner id stopped: the block of the last row read, the offset
// after it and the number of rows there were.
type seek struct{ seq, offset, total int64 }

func newAllocator() *allocator {
	return &allocator{changed: make(chan struct{}), max: 1, store: &memIDs{recs: map[string]store.InFlight{}},
		now: time.Now, wallets: map[[32]byte]*walletState{}}
}

// SetWallet configures the allocator; it is called before the first send.
func (n *Node) SetWallet(o WalletOptions) error {
	if o.MaxInFlight == 0 {
		o.MaxInFlight = 1
	}
	if o.MaxInFlight < 1 || o.MaxInFlight > MaxInFlightLimit {
		return fmt.Errorf("credits: %d calls in flight, not 1 to %d", o.MaxInFlight, MaxInFlightLimit)
	}
	a := n.alloc
	a.mu.Lock()
	defer a.mu.Unlock()
	a.max, a.wallets = o.MaxInFlight, map[[32]byte]*walletState{}
	if o.Store != nil {
		a.store = o.Store
	}
	if o.Now != nil {
		a.now = o.Now
	}
	return nil
}

func holdCursor(wallet [32]byte) string { return "wallet-hold-until:" + hex.EncodeToString(wallet[:]) }

// wallet loads the state of a wallet from the store; a.mu is held.
func (a *allocator) wallet(source [32]byte) (*walletState, error) {
	if w := a.wallets[source]; w != nil {
		return w, nil
	}
	recs, err := a.store.InFlight()
	if err != nil {
		return nil, fmt.Errorf("credits: the inner ids are not read: %w", err)
	}
	until, err := a.store.Cursor(holdCursor(source))
	if err != nil {
		return nil, fmt.Errorf("credits: the wallet's hold is not read: %w", err)
	}
	w := &walletState{recs: map[uint64]store.InFlight{}, active: map[uint64]bool{}, busy: map[string]bool{},
		seeks: map[uint64]seek{},
		until: int64(until)}
	for _, r := range recs {
		if r.Source == source {
			w.recs[r.ID] = r
		}
	}
	a.wallets[source] = w
	return w, nil
}

// held is the end of the hold in force; a.mu is held. A hold never ends more than MaxHold from now.
func (a *allocator) held(source [32]byte, w *walletState) (time.Time, bool) {
	now := a.now()
	if w.until == 0 || now.UnixMilli() >= w.until {
		return time.Time{}, false
	}
	if limit := now.Add(MaxHold).UnixMilli(); w.until > limit {
		w.until = limit
		_ = a.store.SetCursor(holdCursor(source), uint64(limit))
	}
	return time.UnixMilli(w.until).UTC(), true
}

func (a *allocator) wake() {
	close(a.changed)
	a.changed = make(chan struct{})
}

// content is what a transaction does, without its inner id.
type content struct {
	contract [32]byte
	method   string
	hash     [32]byte
	fee      float64 // CS, the max fee
	cost     float64 // CS, the max fee and the amount
}

func contentOf(tx *api.Transaction) (content, error) {
	c := content{method: "transfer", fee: decodeFee(uint16(tx.Fee.Commission))}
	copy(c.contract[:], tx.Target)
	c.cost = c.fee + float64(tx.Amount.Integral) + float64(tx.Amount.Fraction)/1e18
	h := sha256.New()
	h.Write(tx.Target)
	_ = binary.Write(h, binary.BigEndian, []int64{int64(tx.Amount.Integral), tx.Amount.Fraction})
	h.Write(tx.UserFields)
	if tx.SmartContract != nil {
		c.method = tx.SmartContract.Method
		data, err := SerializeInvocation(tx.SmartContract)
		if err != nil {
			return content{}, err
		}
		h.Write(data)
	}
	h.Sum(c.hash[:0])
	return c, nil
}

// place is one of the places of a wallet, held by one Send.
type place struct {
	source   [32]byte
	subject  string
	explicit bool
	urgent   bool
	reserved bool
	pause    bool // Token's emergency pause
	own      bool // it holds the pause's place
	cost     float64
}

// acquire waits for a place. A call that is not urgent also waits while the balance does not cover the max fees and
// amounts of the calls in flight, its own and a max fee more for each of the two places of the urgent calls; with
// nothing in flight the node decides.
func (n *Node) acquire(ctx context.Context, p *place, c content) error {
	a := n.alloc
	var balance float64
	haveBalance := false
	for {
		a.mu.Lock()
		w, err := a.wallet(p.source)
		if err != nil {
			a.mu.Unlock()
			return err
		}
		if _, held := a.held(p.source, w); held && !p.urgent {
			a.mu.Unlock()
			return ErrHeld
		}
		if p.explicit && w.busy[p.subject] {
			a.mu.Unlock()
			return errSubjectBusy
		}
		slot, reserved, own := w.normal < a.max, false, p.pause && !w.pausing
		switch {
		case own:
			slot = true
		case !slot && p.urgent && !w.reserved:
			slot, reserved = true, true
		}
		alone := w.normal == 0 && !w.reserved && !w.pausing
		if slot && (p.urgent || alone || haveBalance && w.costs+c.cost+2*c.fee <= balance) {
			switch {
			case own:
				w.pausing = true
			case reserved:
				w.reserved = true
			default:
				w.normal++
			}
			p.reserved, p.own, p.cost = reserved, own, c.cost
			w.costs += c.cost
			if p.explicit {
				w.busy[p.subject] = true
			}
			a.mu.Unlock()
			return nil
		}
		changed := a.changed
		a.mu.Unlock()
		if slot && !haveBalance {
			v, err := n.Balance(ctx, p.source)
			if err != nil {
				return err
			}
			balance, haveBalance = float64(v)/1e6, true
			continue
		}
		select {
		case <-changed:
			haveBalance = false
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (n *Node) freePlace(p *place) {
	a := n.alloc
	a.mu.Lock()
	defer a.mu.Unlock()
	w := a.wallets[p.source]
	switch {
	case p.own:
		w.pausing = false
	case p.reserved:
		w.reserved = false
	default:
		w.normal--
	}
	w.costs -= p.cost
	if p.explicit {
		delete(w.busy, p.subject)
	}
	a.wake()
}

// openRecord takes the lowest record of p's subject whose transaction may still land.
func (n *Node) openRecord(p *place) (rec store.InFlight, ok bool) {
	a := n.alloc
	a.mu.Lock()
	defer a.mu.Unlock()
	w := a.wallets[p.source]
	for _, id := range sortedIDs(w.recs) {
		if r := w.recs[id]; r.State != store.InFlightDone && r.Subject == p.subject && !w.active[id] {
			w.active[id] = true
			return r, true
		}
	}
	return store.InFlight{}, false
}

func sortedIDs(recs map[uint64]store.InFlight) []uint64 {
	ids := make([]uint64, 0, len(recs))
	for id := range recs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// fate is what the chain says of a recorded transaction whose outcome is unknown.
type fate int

const (
	mayLand      fate = iota // the chain does not hold it: it may still land, and only with this id may it be sent again
	landedOrGone             // the chain holds it, or can never take it
)

// lookUp reads the chain: last is the wallet's last inner id there. An error is a chain that does not tell yet.
//
// The wallet's history holds what others send to it too, as many rows as they like. Only the wallet's own rows end the
// search, by the inner id or by their time; and a search that reads its pages goes on, the next time, from the block
// it reached, so that a flood delays it and does not stop it for good.
func (n *Node) lookUp(ctx context.Context, rec store.InFlight, last uint64) (fate, error) {
	switch {
	case rec.ID+idWindow < last:
		return landedOrGone, nil
	case rec.ID > last:
		return mayLand, nil
	}
	oldest := rec.AtMs - historySlack.Milliseconds()
	from, resuming := n.seek(rec, nil)
	offset, moved := from.offset, false
	for range historyPages {
		var r *api.TransactionsGetResult_
		err := n.query(ctx, func(c *api.APIClient) (err error) {
			r, err = c.TransactionsGet(context.Background(), rec.Source[:], offset, historyPage)
			return err
		})
		if err != nil {
			return mayLand, err
		}
		if err := checkStatus(r.Status); err != nil {
			return mayLand, err
		}
		for _, row := range r.Transactions {
			if row == nil || row.ID == nil || row.Trxn == nil {
				return mayLand, badResponse("nil transaction")
			}
		}
		total := int64(r.TotalTrxnsCount)
		if resuming {
			// new rows push the old ones down: first by their number, then back while the page starts past the block
			// reached
			if added := total - from.total; !moved && added > 0 {
				offset, moved = from.offset+added, true
				continue
			}
			moved = true
			if offset > 0 && (len(r.Transactions) == 0 || int64(r.Transactions[0].ID.PoolSeq) < from.seq) {
				offset = max(offset-historyPage, 0)
				continue
			}
			resuming = false
		}
		for _, row := range r.Transactions {
			if string(row.Trxn.Source) != string(rec.Source[:]) {
				continue // whatever it says
			}
			if uint64(row.Trxn.ID) == rec.ID {
				return n.found(rec, landedOrGone)
			}
			if int64(row.Trxn.TimeCreation) < oldest {
				return n.found(rec, mayLand)
			}
		}
		if len(r.Transactions) < historyPage {
			return n.found(rec, mayLand)
		}
		offset += int64(len(r.Transactions))
		n.seek(rec, &seek{int64(r.Transactions[len(r.Transactions)-1].ID.PoolSeq), offset, total})
	}
	return mayLand, fmt.Errorf("credits: the wallet's history is not read down to inner id %d yet: it goes on at the "+
		"next call", rec.ID)
}

// seek is where the search for rec stopped; with set, where it stops now.
func (n *Node) seek(rec store.InFlight, set *seek) (seek, bool) {
	a := n.alloc
	a.mu.Lock()
	defer a.mu.Unlock()
	w := a.wallets[rec.Source]
	if set != nil {
		w.seeks[rec.ID] = *set
	}
	s, ok := w.seeks[rec.ID]
	return s, ok
}

// found ends a search: the next one starts from the newest row.
func (n *Node) found(rec store.InFlight, f fate) (fate, error) {
	a := n.alloc
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.wallets[rec.Source].seeks, rec.ID)
	return f, nil
}

// put records rec, in the store first.
func (n *Node) put(rec store.InFlight) error {
	a := n.alloc
	if err := a.store.PutInFlight(rec); err != nil {
		return fmt.Errorf("credits: the inner id is not recorded: %w", err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.wallets[rec.Source].recs[rec.ID] = rec
	return nil
}

// newID gives out the next id: the first multiple of 16 above the chain's last id and every recorded one, and during
// a hold at least 64 above the last. Records the chain has passed are dropped.
func (n *Node) newID(p *place, last uint64) (uint64, error) {
	a := n.alloc
	a.mu.Lock()
	defer a.mu.Unlock()
	w := a.wallets[p.source]
	floor := last
	if _, held := a.held(p.source, w); held {
		if !p.urgent {
			return 0, ErrHeld
		}
		floor = last + holdDistance - 1
	}
	for id := range w.recs {
		floor = max(floor, id)
	}
	id := (floor/idStep + 1) * idStep
	if id >= maxInnerID {
		return 0, badResponse("last inner id %d", floor)
	}
	for old, r := range w.recs {
		if !w.active[old] && (r.State == store.InFlightDone && old <= last || old+idWindow < last) {
			if err := a.store.DropInFlight(p.source, old); err != nil {
				return 0, fmt.Errorf("credits: the inner ids are not updated: %w", err)
			}
			delete(w.recs, old)
		}
	}
	// reserved until put or drop
	w.recs[id] = store.InFlight{ID: id, Source: p.source, Subject: p.subject, State: store.InFlightSending}
	w.active[id] = true
	return id, nil
}

// drop forgets an id that was never handed to the node.
func (n *Node) drop(source [32]byte, id uint64) {
	a := n.alloc
	a.mu.Lock()
	defer a.mu.Unlock()
	w := a.wallets[source]
	// a record that stays in the store only keeps its id from being taken
	_ = a.store.DropInFlight(source, id)
	delete(w.recs, id)
	delete(w.active, id)
}

// settle records the outcome of rec and lets it go.
func (n *Node) settle(rec store.InFlight, state int) {
	rec.State = state
	// on a failed write the record stays "sending", which reads as unknown
	_ = n.put(rec)
	a := n.alloc
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.wallets[rec.Source].active, rec.ID)
}

func (n *Node) lastID(ctx context.Context, wallet [32]byte) (uint64, error) {
	var next uint64
	c, err := n.read(ctx, func(c *conn) (err error) {
		next, err = n.nextInnerID(ctx, c, wallet)
		return err
	})
	if err != nil {
		return 0, err
	}
	n.release(c)
	return next - 1, nil
}

// Holder is the hold of one wallet of the node.
type Holder struct {
	n      *Node
	wallet [32]byte
}

// Holder is the hold of wallet.
func (n *Node) Holder(wallet [32]byte) Holder { return Holder{n, wallet} }

// Held is the end of the hold in force.
func (h Holder) Held() (time.Time, bool) {
	a := h.n.alloc
	a.mu.Lock()
	defer a.mu.Unlock()
	w, err := a.wallet(h.wallet)
	if err != nil {
		return time.Time{}, false // nothing is sent while the store is not read
	}
	return a.held(h.wallet, w)
}

func (h Holder) set(until int64) error {
	a := h.n.alloc
	a.mu.Lock()
	defer a.mu.Unlock()
	w, err := a.wallet(h.wallet)
	if err != nil {
		return err
	}
	if err := a.store.SetCursor(holdCursor(h.wallet), uint64(until)); err != nil {
		return fmt.Errorf("credits: the hold is not recorded: %w", err)
	}
	w.until = until
	a.wake()
	return nil
}

// Release ends the hold.
func (h Holder) Release() error { return h.set(0) }

// Hold starts no new send from the wallet for d (at most MaxHold from now; a second call replaces the end), waits
// for the transactions in flight and returns those whose outcome stays unknown. The hold stands also on an error
// after it was recorded: a zero until means it was not.
func (h Holder) Hold(ctx context.Context, d time.Duration) (until time.Time, unknown []store.InFlight, err error) {
	if d <= 0 || d > MaxHold {
		return time.Time{}, nil, fmt.Errorf("credits: a hold of %s: more than 0 and at most %s", d, MaxHold)
	}
	a := h.n.alloc
	until = time.UnixMilli(a.now().Add(d).UnixMilli()).UTC()
	if err := h.set(until.UnixMilli()); err != nil {
		return time.Time{}, nil, err
	}
	for {
		a.mu.Lock()
		w := a.wallets[h.wallet]
		busy, changed := w.normal > 0 || w.reserved || w.pausing, a.changed
		a.mu.Unlock()
		if !busy {
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return until, nil, ctx.Err()
		}
	}
	a.mu.Lock()
	var open []store.InFlight
	w := a.wallets[h.wallet]
	for _, id := range sortedIDs(w.recs) {
		if r := w.recs[id]; r.State != store.InFlightDone && !w.active[id] {
			open = append(open, r)
		}
	}
	a.mu.Unlock()
	if len(open) == 0 {
		return until, nil, nil
	}
	last, lastErr := h.n.lastID(ctx, h.wallet)
	for _, r := range open {
		if lastErr == nil {
			if f, err := h.n.lookUp(ctx, r, last); err == nil && f == landedOrGone {
				h.n.settle(r, store.InFlightDone)
				continue
			}
		}
		unknown = append(unknown, r)
	}
	return until, unknown, nil
}

// memIDs is an IDStore in memory.
type memIDs struct {
	mu      sync.Mutex
	recs    map[string]store.InFlight
	cursors map[string]uint64
}

func memKey(source [32]byte, id uint64) string { return fmt.Sprintf("%x/%d", source, id) }

func (m *memIDs) PutInFlight(f store.InFlight) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recs[memKey(f.Source, f.ID)] = f
	return nil
}

func (m *memIDs) DropInFlight(source [32]byte, id uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.recs, memKey(source, id))
	return nil
}

func (m *memIDs) InFlight() ([]store.InFlight, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []store.InFlight
	for _, r := range m.recs {
		out = append(out, r)
	}
	return out, nil
}

func (m *memIDs) Cursor(name string) (uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cursors[name], nil
}

func (m *memIDs) SetCursor(name string, v uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cursors == nil {
		m.cursors = map[string]uint64{}
	}
	m.cursors[name] = v
	return nil
}
