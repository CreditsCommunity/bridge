package loops

// The list getters read by blocks of ids (design of the batches, section 2): one read for up to 100 ids, kept within
// one step and never across steps. A page is one reading of one contract at one moment, held to what the single getter
// is held to: every record in order and of the block asked, else it is an error of every id of the block. A page that
// fails is not asked again in that step, and is never an empty list.

import (
	"context"
	"fmt"
	"strconv"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// pageSpan is the ids of one block.
const pageSpan = contracts.MaxKeys

// paged is one list getter as one step reads it.
type paged[T any] struct {
	// read is the records of the block that starts at from, by id; what is not there the contract does not hold.
	read   func(ctx context.Context, from uint64) (map[uint64]T, error)
	blocks map[uint64]pageBlock[T]
}

type pageBlock[T any] struct {
	records map[uint64]T
	err     error
}

func (p *paged[T]) get(ctx context.Context, id uint64) (v T, ok bool, err error) {
	from := id - id%pageSpan
	b, read := p.blocks[from]
	if !read {
		b.records, b.err = p.read(ctx, from)
		if p.blocks == nil {
			p.blocks = map[uint64]pageBlock[T]{}
		}
		p.blocks[from] = b
	}
	if b.err != nil {
		return v, false, b.err
	}
	v, ok = b.records[id]
	return v, ok, nil
}

// mintPages is getMint of the ids of a step, from getMintsFrom.
type mintPages struct{ p paged[contracts.MintRecord] }

func (e *Env) mintPages() *mintPages {
	return &mintPages{paged[contracts.MintRecord]{read: func(ctx context.Context,
		from uint64) (map[uint64]contracts.MintRecord, error) {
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
		// a page shorter than asked ends at the highest id minted: none of the ids after it is
		for id := from + uint64(len(page)); id < from+pageSpan; id++ {
			out[id] = contracts.MintRecord{ID: id}
		}
		return out, nil
	}}}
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

type keptDone struct {
	v   contracts.CertDone
	err error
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
		return a.v, a.err
	}
	ask := keys[i:min(i+pageSpan, len(keys))]
	list, err := k.c.CertsDone(ctx, k.ty, ask)
	if err == nil && len(list) != len(ask) {
		err = fmt.Errorf("%w: getCertsDone of %d keys answered %d", contracts.ErrAnswer, len(ask), len(list))
	}
	for j, key := range ask {
		if err != nil {
			k.answer[key] = keptDone{err: err}
		} else {
			k.answer[key] = keptDone{v: list[j]}
		}
	}
	return k.answer[keys[i]].v, err
}
