package loops

// The list getters read by blocks of ids (design of the batches, section 2): one read for up to 100 ids, kept within
// one step and never across steps. A page is one reading of one contract at one moment, held to what the single getter
// is held to: every record in order and of the block asked. A page that cannot be used for what is in it (a record that
// does not decode, one out of place, a wrong count), and an id that a page does not show, is read by the single getter:
// one bad record does not hide its neighbours. A page the node did not answer is the error of every id of its block, is
// not asked again in that step, and is never an empty list.

import (
	"context"
	"fmt"
	"strconv"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// pageSpan is the ids of one block.
const pageSpan = contracts.MaxKeys

// paged is one list getter as one step reads it.
type paged[T any] struct {
	// read is the records of the block that starts at from, by id.
	read func(ctx context.Context, from uint64) (map[uint64]T, error)
	// one is the single getter, for an id the page does not give.
	one    func(ctx context.Context, id uint64) (T, bool, error)
	blocks map[uint64]pageBlock[T]
}

// unusable says that a page failed for what is in it, so that its ids are read one by one.
func unusable(ctx context.Context, err error) bool {
	return ctx.Err() == nil && contracts.Unusable(err)
}

type pageBlock[T any] struct {
	records map[uint64]T
	err     error
}

func (p *paged[T]) get(ctx context.Context, id uint64) (v T, ok bool, err error) {
	if v, ok, _, err = p.page(ctx, id); ok || err != nil {
		return v, ok, err
	}
	return p.one(ctx, id)
}

// page is id as its page gives it, with no single read; missing says that a page that can be used does not show it.
func (p *paged[T]) page(ctx context.Context, id uint64) (v T, ok, missing bool, err error) {
	from := id - id%pageSpan
	b, read := p.blocks[from]
	if !read {
		b.records, b.err = p.read(ctx, from)
		if p.blocks == nil {
			p.blocks = map[uint64]pageBlock[T]{}
		}
		p.blocks[from] = b
	}
	if b.err != nil && !unusable(ctx, b.err) {
		return v, false, false, b.err
	}
	v, ok = b.records[id]
	return v, ok, !ok && b.err == nil, nil
}

// finalRecords is a Records that gives what it holds as final without reading a chain; *archive.Archive is one.
type finalRecords interface {
	Final(src archive.Source, id uint64) (archive.Record, bool, error)
}

// kept is the final record of src and id that the archive holds already; ok is false for any other.
func (e *Env) kept(src archive.Source, id uint64) (archive.Record, bool, error) {
	f, can := e.Records.(finalRecords)
	if !can {
		return archive.Record{}, false, nil
	}
	rec, ok, err := f.Final(src, id)
	if err != nil {
		return rec, false, fmt.Errorf("loops: %s %d: %w", src, id, err)
	}
	return rec, ok, nil
}

// shownBurn is Token's burn request id where the archive is read next: the page's record; for an id that a usable
// page does not show, the archive's final record, which costs no read; only then the single getter. may, when set, is
// asked before that getter, and its error is the answer.
func (e *Env) shownBurn(ctx context.Context, requests *paged[contracts.BurnRecord], id uint64,
	may func() error) (contracts.BurnRecord, bool, error) {
	b, ok, missing, err := requests.page(ctx, id)
	if err != nil || ok {
		return b, ok, err
	}
	if missing {
		rec, ok, err := e.kept(archive.Burns, id)
		if err != nil || ok && rec.Burn != nil {
			if rec.Burn != nil {
				b = *rec.Burn
			}
			return b, err == nil, err
		}
	}
	if may != nil {
		if err := may(); err != nil {
			return b, false, err
		}
	}
	return requests.one(ctx, id)
}

// burnsOf is shownBurn as burnRequestFrom takes it.
func (e *Env) burnsOf(requests *paged[contracts.BurnRecord]) func(context.Context,
	uint64) (contracts.BurnRecord, bool, error) {
	return func(ctx context.Context, id uint64) (contracts.BurnRecord, bool, error) {
		return e.shownBurn(ctx, requests, id, nil)
	}
}

// shownCredit is shownBurn for Token's credit id.
func (e *Env) shownCredit(ctx context.Context, records *paged[contracts.CreditRecord],
	id uint64) (contracts.CreditRecord, bool, error) {
	c, ok, missing, err := records.page(ctx, id)
	if err != nil || ok {
		return c, ok, err
	}
	if missing {
		rec, ok, err := e.kept(archive.Credits, id)
		if err != nil {
			return c, false, err
		}
		if ok && rec.Credit != nil && rec.Credit.ID == id {
			return *rec.Credit, true, nil
		}
	}
	return records.one(ctx, id)
}

// mintPages is getMint of the ids of a step, from getMintsFrom.
type mintPages struct{ p paged[contracts.MintRecord] }

func (e *Env) mintPages() *mintPages {
	return &mintPages{paged[contracts.MintRecord]{read: e.mintPage,
		one: func(ctx context.Context, id uint64) (contracts.MintRecord, bool, error) {
			r, err := e.Ten.Mint.MintRecord(ctx, id)
			return r, true, err
		}}}
}

func (e *Env) mintPage(ctx context.Context, from uint64) (map[uint64]contracts.MintRecord, error) {
	page, err := e.Ten.Mint.MintsFrom(ctx, from, pageSpan)
	if err != nil {
		return nil, err
	}
	out := make(map[uint64]contracts.MintRecord, pageSpan)
	for i, r := range page {
		if i >= pageSpan || r.ID != from+uint64(i) {
			return nil, fmt.Errorf("%w: getMintsFrom %d: record %d is of %d", contracts.ErrAnswer, from, i, r.ID)
		}
		out[r.ID] = r
	}
	end := from + uint64(len(page))
	if end == from+pageSpan {
		return out, nil
	}
	// a shorter page ends at the highest id minted: none of the ids after it is. One that ends below what the window
	// shows is cut short, and the ids after it are read one by one.
	w, err := e.Ten.Mint.Window(ctx)
	if err != nil {
		return nil, err
	}
	if end >= min(w.MintedAbove, from+pageSpan) {
		for id := end; id < from+pageSpan; id++ {
			out[id] = contracts.MintRecord{ID: id}
		}
	}
	return out, nil
}

// record is MintRecord of id.
func (m *mintPages) record(ctx context.Context, id uint64) (contracts.MintRecord, error) {
	r, _, err := m.p.get(ctx, id)
	return r, err
}

// window is the records of a list getter that shows those it keeps of the ids from to from+99: ascending, each of an
// id of the block.
func window[T any](getter string, from uint64, page []T, idOf func(T) uint64) (map[uint64]T, error) {
	out := make(map[uint64]T, len(page))
	next := from
	for _, r := range page {
		id := idOf(r)
		if id < next || id >= from+pageSpan {
			return nil, fmt.Errorf("%w: %s %d answered %d out of place", contracts.ErrAnswer, getter, from, id)
		}
		out[id], next = r, id+1
	}
	return out, nil
}

// burnPages is Token's getBurn of the ids of a step, from getBurnsFrom.
func (e *Env) burnPages() *paged[contracts.BurnRecord] {
	return &paged[contracts.BurnRecord]{read: func(ctx context.Context,
		from uint64) (map[uint64]contracts.BurnRecord, error) {
		page, err := e.Ten.Token.BurnsFrom(ctx, from, pageSpan)
		if err != nil {
			return nil, err
		}
		return window("getBurnsFrom", from, page, func(b contracts.BurnRecord) uint64 { return b.ID })
	}, one: func(ctx context.Context, id uint64) (contracts.BurnRecord, bool, error) {
		return e.Ten.Token.Burn(ctx, id)
	}}
}

// creditPages is Token's getCredit of the ids of a step, from getCreditsFrom.
func (e *Env) creditPages() *paged[contracts.CreditRecord] {
	return &paged[contracts.CreditRecord]{read: func(ctx context.Context,
		from uint64) (map[uint64]contracts.CreditRecord, error) {
		page, err := e.Ten.Token.CreditsFrom(ctx, from, pageSpan)
		if err != nil {
			return nil, err
		}
		return window("getCreditsFrom", from, page, func(c contracts.CreditRecord) uint64 { return c.ID })
	}, one: func(ctx context.Context, id uint64) (contracts.CreditRecord, bool, error) {
		return e.Ten.Token.Credit(ctx, id)
	}}
}

// donePages is getCertDone of numbered keys of type ty at one contract, from getCertsDone.
type donePages struct{ p paged[contracts.CertDone] }

func donePagesOf(c contracts.Common, ty cert.Type) *donePages {
	return &donePages{paged[contracts.CertDone]{read: func(ctx context.Context,
		from uint64) (map[uint64]contracts.CertDone, error) {
		keys := make([]string, pageSpan)
		for i := range keys {
			keys[i] = strconv.FormatUint(from+uint64(i), 10)
		}
		list, err := c.CertsDone(ctx, ty, keys)
		if err != nil {
			return nil, err
		}
		if len(list) != len(keys) {
			return nil, fmt.Errorf("%w: getCertsDone of %d keys answered %d", contracts.ErrAnswer, len(keys), len(list))
		}
		out := make(map[uint64]contracts.CertDone, len(list))
		for i, d := range list {
			out[from+uint64(i)] = d
		}
		return out, nil
	}, one: func(ctx context.Context, id uint64) (contracts.CertDone, bool, error) {
		d, err := c.CertDone(ctx, ty, strconv.FormatUint(id, 10))
		return d, true, err
	}}}
}

// done is CertDone of the key id.
func (d *donePages) done(ctx context.Context, id uint64) (contracts.CertDone, error) {
	v, _, err := d.p.get(ctx, id)
	return v, err
}

// keyDone is getCertDone of keys as they are asked, the ones that follow with it: one reading for up to 100 keys of
// type ty at one contract. Only Token, Mint, Custody and Exchange have getCertsDone, Exchange not for BandDay: the
// others are read one by one.
type keyDone struct {
	c      contracts.Common
	ty     cert.Type
	paged  bool
	answer map[string]keptDone
}

// keptDone is the answer of a page for one key, or single: the page could not be used and the key is read by itself.
type keptDone struct {
	v      contracts.CertDone
	err    error
	single bool
}

// hasCertsDone says whether the contract of target answers getCertsDone for certificates of type ty.
func hasCertsDone(target cert.Target, ty cert.Type) bool {
	switch target {
	case cert.TargetToken, cert.TargetMint, cert.TargetCustody:
		return true
	case cert.TargetExchange:
		return ty != cert.BandDay
	}
	return false
}

func (e *Env) keyDone(target cert.Target, ty cert.Type) *keyDone {
	return &keyDone{c: e.Ten.Target(target), ty: ty, paged: hasCertsDone(target, ty), answer: map[string]keptDone{}}
}

// of is CertDone of keys[i].
func (k *keyDone) of(ctx context.Context, keys []string, i int) (contracts.CertDone, error) {
	if !k.paged {
		return k.c.CertDone(ctx, k.ty, keys[i])
	}
	if a, ok := k.answer[keys[i]]; ok {
		if a.single {
			return k.c.CertDone(ctx, k.ty, keys[i])
		}
		return a.v, a.err
	}
	ask := keys[i:min(i+pageSpan, len(keys))]
	list, err := k.c.CertsDone(ctx, k.ty, ask)
	if err == nil && len(list) != len(ask) {
		err = fmt.Errorf("%w: getCertsDone of %d keys answered %d", contracts.ErrAnswer, len(ask), len(list))
	}
	single := err != nil && unusable(ctx, err)
	for j, key := range ask {
		switch {
		case single:
			k.answer[key] = keptDone{single: true}
		case err != nil:
			k.answer[key] = keptDone{err: err}
		default:
			k.answer[key] = keptDone{v: list[j]}
		}
	}
	if single {
		return k.c.CertDone(ctx, k.ty, keys[i])
	}
	return k.answer[keys[i]].v, err
}
