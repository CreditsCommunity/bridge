// Package links tells who votes on a relayer what may tie the donors of its delegations to it, to each other or to
// other relayers, from the histories of the wallets as one node has them. It is information only: no condition,
// attestation, vote, signature or alarm reads it (spec 10 item 10).
//
// One hop is followed: what a donor received, not what its source received. A transfer counts when it came before a
// counted delegation of the donor, and a source when what it sent is at least a tenth of what the donor delegated, so
// that dust sent on purpose ties nobody to a wallet. What could not be read is kept as a Gap and said: a history cut
// short never reads as no link.
package links

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/attest"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Chain is what is read; *credits.Node gives it.
type Chain interface {
	Sync(ctx context.Context) (credits.SyncInfo, error)
	Delegations(ctx context.Context, wallet [32]byte) ([]credits.Delegation, error)
	History(ctx context.Context, wallet [32]byte, offset, limit int64) (credits.WalletHistory, error)
}

var _ Chain = (*credits.Node)(nil)

// Party is a relayer or an applicant. CsReturn is zero when it is not known.
type Party struct {
	ID               uint64
	Wallet, CsReturn [32]byte
}

// Limits bound one reading.
type Limits struct {
	Pages   int // of pageSize rows, of one wallet's history
	Wallets int // histories of one reading
	Time    time.Duration
	// Many is from how many wallets paid a source is taken to send to many, as an exchange does.
	Many int
	Now  func() time.Time
}

// DefaultLimits are the limits of the relayer and of the command.
var DefaultLimits = Limits{Pages: 10, Wallets: 200, Time: 90 * time.Second, Many: 20, Now: time.Now}

const (
	pageSize = 100
	// manyPages is how much of a source's history tells whether it sends to many.
	manyPages = 2
	// behind is from how many blocks a node is said to be behind.
	behind = 100
)

// The kinds of Link.
const (
	Direct = "direct"
	Common = "common source"
	Across = "across relayers"
)

// What a wallet of an Across link does with the other relayer.
const (
	DelegatesTo = "delegates to"
	Funds       = "funds donors of"
	IsNode      = "is the node wallet of"
	IsReturn    = "is the csReturn wallet of"
)

// Link is one possible link.
type Link struct {
	Kind string
	// Source is the wallet the CS came from; of Across, the wallet that is found at the other relayer.
	Source string
	// Wallets are the applicant's donors concerned.
	Wallets []string
	// CS is what was moved, from Source to Wallets; of Across, what was delegated or sent to the other relayer's side,
	// or else sent by Source to Wallets. FirstMs and LastMs are the first and last date of it.
	CS              units.CS
	FirstMs, LastMs int64
	// ShareBps is the share of the applicant's counted delegations concerned.
	ShareBps int
	// Relayer and How are of Across only.
	Relayer uint64
	How     string
	// ManyWallets: Source pays many wallets, so the link alone is no sign. ManyUnread: that could not be told.
	ManyWallets, ManyUnread bool
	// Contract: Source is a contract.
	Contract bool
}

// Gap is what was not read. BackToMs is the date a history was read back to, 0 when nothing of it was read.
type Gap struct {
	Wallet   string
	BackToMs int64
	Why      string
}

// Report is what was found of one wallet.
type Report struct {
	Relayer uint64
	Wallet  string
	// Donors and Total are of the counted delegations.
	Donors   int
	Total    units.CS
	Links    []Link
	Gaps     []Gap
	ReadAtMs int64
	// Notes are of whoever read it: whose node answered.
	Notes []string
}

type donor struct {
	wallet [32]byte
	sum    units.CS
	ds     []credits.Delegation
}

// sent is what a source sent a donor before its delegations.
type sent struct {
	sum         units.CS
	first, last int64
}

type reader struct {
	ctx     context.Context
	chain   Chain
	l       Limits
	wallets int
	seen    map[[32]byte]*histories
	gaps    []Gap
	noted   map[string]bool
}

type histories struct {
	rows []credits.Movement
	gap  *Gap // nil: all of it
}

func name(k [32]byte) string { return base58.Encode(k[:]) }

func (r *reader) gap(g Gap) {
	if key := g.Wallet + "/" + g.Why; !r.noted[key] {
		r.noted[key] = true
		r.gaps = append(r.gaps, g)
	}
}

// pages reads at most n pages of a wallet's history.
func (r *reader) pages(wallet [32]byte, n int) *histories {
	out := &histories{}
	cut := func(why string) *histories {
		g := Gap{Wallet: name(wallet), Why: why}
		if len(out.rows) > 0 {
			g.BackToMs = out.rows[len(out.rows)-1].TimeMs
		}
		out.gap = &g
		return out
	}
	if r.wallets >= r.l.Wallets {
		return cut("the limit of wallets per reading is reached")
	}
	r.wallets++
	ids := map[credits.TxID]bool{}
	var offset, total int64
	for range n {
		h, err := r.chain.History(r.ctx, wallet, offset, pageSize)
		if r.ctx.Err() != nil {
			return cut("the time limit is reached")
		}
		if err != nil {
			return cut(err.Error())
		}
		total = h.Total
		for _, m := range h.Rows {
			// new rows push the older ones into the next page
			if !ids[m.ID] {
				ids[m.ID] = true
				out.rows = append(out.rows, m)
			}
		}
		offset += int64(len(h.Rows))
		if offset >= total {
			return out
		}
		if len(h.Rows) < pageSize {
			if offset == 0 {
				return cut("the node returned none of the " + itoa(total) + " transactions it counts")
			}
			return cut("the node does not keep the older ones")
		}
	}
	return cut("the page limit is reached")
}

func (r *reader) history(wallet [32]byte) *histories {
	h, ok := r.seen[wallet]
	if !ok {
		h = r.pages(wallet, r.l.Pages)
		r.seen[wallet] = h
	}
	return h
}

// donors are the counted delegations to self by wallet, the largest first: as attest.CountDelegations counts them.
func donors(ds []credits.Delegation, self [32]byte, nowSec int64) (out []*donor, total units.CS) {
	by := map[[32]byte]*donor{}
	for _, d := range ds {
		if d.From == self || d.Coeff != attest.DefaultRule.Coeff || d.ValidUntil <= nowSec || d.Sum <= 0 {
			continue
		}
		x, ok := by[d.From]
		if !ok {
			x = &donor{wallet: d.From}
			by[d.From] = x
			out = append(out, x)
		}
		x.sum, total = x.sum+d.Sum, total+d.Sum
		x.ds = append(x.ds, d)
	}
	slices.SortFunc(out, func(a, b *donor) int {
		return cmp.Or(cmp.Compare(b.sum, a.sum), bytes.Compare(a.wallet[:], b.wallet[:]))
	})
	return out, total
}

// funded is what d received before its delegations, by source, of the sources that reach a tenth of what it
// delegated.
func (r *reader) funded(d *donor) map[[32]byte]sent {
	var latest int64
	for _, x := range d.ds {
		if x.FromTime <= 0 {
			r.gap(Gap{Wallet: name(d.wallet), Why: "the node gives no date of the delegation"})
			return nil
		}
		latest = max(latest, x.FromTime)
	}
	h := r.history(d.wallet)
	if h.gap != nil {
		r.gap(*h.gap)
	}
	out := map[[32]byte]sent{}
	for _, m := range h.rows {
		if !m.Funds || m.Target != d.wallet || m.Source == d.wallet || m.Amount <= 0 || m.TimeMs/1000 > latest {
			continue
		}
		s := out[m.Source]
		s.sum += m.Amount
		if s.first == 0 || m.TimeMs < s.first {
			s.first = m.TimeMs
		}
		s.last = max(s.last, m.TimeMs)
		out[m.Source] = s
	}
	// rounded up: a tenth at least
	least := d.sum / 10
	if d.sum%10 != 0 {
		least++
	}
	for source, s := range out {
		if s.sum < least {
			delete(out, source)
		}
	}
	return out
}

// after is what d delegated at or after the first transfer: what the transfer may have funded.
func (d *donor) after(firstMs int64) (sum units.CS) {
	for _, x := range d.ds {
		if x.FromTime >= firstMs/1000 {
			sum += x.Sum
		}
	}
	return sum
}

// group collects what one link is made of.
type group struct {
	wallets [][32]byte
	cs      units.CS
	share   map[[32]byte]units.CS
	first   int64
	last    int64
}

func (g *group) donor(d [32]byte, share units.CS) {
	if g.share == nil {
		g.share = map[[32]byte]units.CS{}
	}
	if _, ok := g.share[d]; !ok {
		g.wallets = append(g.wallets, d)
	}
	g.share[d] = max(g.share[d], share)
}

func (g *group) moved(amount units.CS, first, last int64) {
	g.cs += amount
	if g.first == 0 || first < g.first {
		g.first = first
	}
	g.last = max(g.last, last)
}

func (g *group) link(kind string, source [32]byte, total units.CS) Link {
	var shared units.CS
	for _, v := range g.share {
		shared += v
	}
	l := Link{Kind: kind, Source: name(source), CS: g.cs, FirstMs: g.first, LastMs: g.last}
	for _, d := range g.wallets {
		l.Wallets = append(l.Wallets, name(d))
	}
	if total > 0 {
		l.ShareBps = int(float64(shared) / float64(total) * 10_000)
	}
	return l
}

// Read reads the possible links of subject's delegations; others are the other relayers and applicants. An error is
// a subject whose delegations cannot be read; everything else that cannot be read is a Gap.
func Read(ctx context.Context, chain Chain, subject Party, others []Party, l Limits) (Report, error) {
	if l.Now == nil {
		l.Now = time.Now
	}
	ctx, cancel := context.WithTimeout(ctx, l.Time)
	defer cancel()
	now := l.Now()
	r := &reader{ctx: ctx, chain: chain, l: l, seen: map[[32]byte]*histories{}, noted: map[string]bool{}}
	out := Report{Relayer: subject.ID, Wallet: name(subject.Wallet), ReadAtMs: now.UnixMilli()}
	sync, err := chain.Sync(ctx)
	if err != nil {
		return out, errors.New("the node's position cannot be read: " + err.Error())
	}
	if lag := sync.CurrRound - sync.LastBlock; lag > behind {
		r.gap(Gap{Why: "the node is " + itoa(lag) + " blocks behind"})
	}
	ds, err := chain.Delegations(ctx, subject.Wallet)
	if err != nil {
		return out, errors.New("the delegations cannot be read: " + err.Error())
	}
	mine, total := donors(ds, subject.Wallet, now.Unix())
	out.Donors, out.Total = len(mine), total

	var sources [][32]byte // in the order found: the largest donor's first
	from := map[[32]byte]map[[32]byte]sent{}
	for _, d := range mine {
		by := r.funded(d)
		keys := make([][32]byte, 0, len(by))
		for k := range by {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, func(a, b [32]byte) int { return cmp.Or(cmp.Compare(by[b].sum, by[a].sum), bytes.Compare(a[:], b[:])) })
		for _, k := range keys {
			if from[k] == nil {
				from[k] = map[[32]byte]sent{}
				sources = append(sources, k)
			}
			from[k][d.wallet] = by[k]
		}
	}
	byWallet := map[[32]byte]*donor{}
	for _, d := range mine {
		byWallet[d.wallet] = d
	}
	isMine := func(k [32]byte) bool {
		return k == subject.Wallet || subject.CsReturn != [32]byte{} && k == subject.CsReturn
	}

	// what a source sent to the donors
	funding := func(source [32]byte) *group {
		g := &group{}
		for _, d := range mine {
			if s, ok := from[source][d.wallet]; ok {
				g.donor(d.wallet, d.after(s.first))
				g.moved(s.sum, s.first, s.last)
			}
		}
		return g
	}
	if d, ok := byWallet[subject.CsReturn]; ok && subject.CsReturn != [32]byte{} {
		g := &group{}
		g.donor(d.wallet, d.sum)
		for _, x := range d.ds {
			g.moved(x.Sum, x.FromTime*1000, x.FromTime*1000)
		}
		out.Links = append(out.Links, g.link(Direct, subject.CsReturn, total))
	}
	for _, source := range sources {
		g := funding(source)
		if isMine(source) {
			out.Links = append(out.Links, g.link(Direct, source, total))
			continue
		}
		recipients := len(g.wallets)
		if d, ok := byWallet[source]; ok {
			g.donor(source, d.after(g.first))
			// the donor that paid comes first
			g.wallets = append([][32]byte{source}, g.wallets[:len(g.wallets)-1]...)
			recipients++
		}
		if recipients >= 2 {
			out.Links = append(out.Links, g.link(Common, source, total))
		}
	}
	out.Links = append(out.Links, r.across(subject, others, mine, sources, from, funding, total, now.Unix())...)

	for i := range out.Links {
		x := &out.Links[i]
		source, err := base58.Decode(x.Source)
		if err != nil || len(source) != 32 || isMine([32]byte(source)) {
			continue
		}
		x.ManyWallets, x.Contract, x.ManyUnread = r.many([32]byte(source), x.CS/units.CS(10*max(1, len(x.Wallets))))
	}
	slices.SortStableFunc(out.Links, func(a, b Link) int {
		return cmp.Or(cmp.Compare(kindOrder(a.Kind), kindOrder(b.Kind)), cmp.Compare(b.ShareBps, a.ShareBps))
	})
	out.Gaps = r.gaps
	return out, nil
}

func kindOrder(k string) int { return slices.Index([]string{Direct, Common, Across}, k) }

// across looks for the donors and their sources at the other relayers.
func (r *reader) across(subject Party, others []Party, mine []*donor, sources [][32]byte,
	from map[[32]byte]map[[32]byte]sent, funding func([32]byte) *group, total units.CS, nowSec int64) (out []Link) {
	var candidates [][32]byte
	listed := map[[32]byte]bool{}
	for _, d := range mine {
		candidates, listed[d.wallet] = append(candidates, d.wallet), true
	}
	for _, s := range sources {
		if !listed[s] {
			candidates, listed[s] = append(candidates, s), true
		}
	}
	// about is the donors of the subject a candidate concerns, with what it sent them
	about := func(k [32]byte) *group {
		g := funding(k)
		for _, d := range mine {
			if d.wallet == k {
				g.donor(k, d.sum)
			}
		}
		return g
	}
	done := map[[32]byte]bool{subject.Wallet: true}
	for _, o := range others {
		if done[o.Wallet] {
			continue
		}
		done[o.Wallet] = true
		ds, err := r.chain.Delegations(r.ctx, o.Wallet)
		if err != nil {
			r.gap(Gap{Wallet: name(o.Wallet), Why: "its delegations cannot be read: " + err.Error()})
			ds = nil
		}
		theirs, _ := donors(ds, o.Wallet, nowSec)
		found := func(k [32]byte, how string, moved func(*group)) {
			a := about(k)
			g := &group{wallets: a.wallets, share: a.share, cs: a.cs, first: a.first, last: a.last}
			if moved != nil {
				g.cs, g.first, g.last = 0, 0, 0
				moved(g)
			} else if g.cs == 0 {
				for _, d := range mine {
					if d.wallet == k {
						for _, x := range d.ds {
							g.moved(x.Sum, x.FromTime*1000, x.FromTime*1000)
						}
					}
				}
			}
			l := g.link(Across, k, total)
			l.Relayer, l.How = o.ID, how
			out = append(out, l)
		}
		for _, k := range candidates {
			if k == o.Wallet {
				found(k, IsNode, nil)
			}
			if o.CsReturn != [32]byte{} && k == o.CsReturn && k != o.Wallet {
				found(k, IsReturn, nil)
			}
			for _, d := range theirs {
				if d.wallet == k {
					found(k, DelegatesTo, func(g *group) {
						for _, x := range d.ds {
							g.moved(x.Sum, x.FromTime*1000, x.FromTime*1000)
						}
					})
				}
			}
		}
		paid := map[[32]byte][]sent{}
		for _, d := range theirs {
			// a wallet that delegates to both is said above
			if slices.ContainsFunc(mine, func(m *donor) bool { return m.wallet == d.wallet }) {
				continue
			}
			for source, s := range r.funded(d) {
				paid[source] = append(paid[source], s)
			}
		}
		for _, k := range candidates {
			if list := paid[k]; len(list) > 0 {
				found(k, Funds, func(g *group) {
					for _, s := range list {
						g.moved(s.sum, s.first, s.last)
					}
				})
			}
		}
	}
	return out
}

// many tells whether a source pays many wallets or is a contract; unread is that the part read does not tell.
func (r *reader) many(source [32]byte, least units.CS) (many, contract, unread bool) {
	h, ok := r.seen[source]
	if !ok {
		h = r.pages(source, manyPages)
	}
	paid := map[[32]byte]units.CS{}
	for _, m := range h.rows {
		if m.Source != source || m.Target == source {
			continue
		}
		contract = contract || m.Emitted
		if m.Funds {
			paid[m.Target] += m.Amount
		}
	}
	n := 0
	for _, sum := range paid {
		if sum >= max(1, least) {
			n++
		}
	}
	many = n >= r.l.Many
	return many, contract, !many && h.gap != nil
}
