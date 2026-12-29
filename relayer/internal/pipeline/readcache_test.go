package pipeline_test

// The reads that confirm what a relay is settled by take nothing from the read cache or from the step's memo, and the
// depth they are compared with is taken before them.

import (
	"context"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apache/thrift/lib/go/thrift"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

type headOnly struct{ api.API }

func (headOnly) SyncStateGet(context.Context) (*api.SyncStateResult_, error) {
	return &api.SyncStateResult_{Status: &general.APIResponse{}, LastBlock: 100, CurrRound: 100}, nil
}

// marked is the context of a run of a step, as the relayer marks it.
func marked(t *testing.T) context.Context {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	var wg sync.WaitGroup
	conns := make(chan net.Conn, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		c, err := l.Accept()
		if err != nil {
			return
		}
		conns <- c
		trans := thrift.NewTBufferedTransport(thrift.NewTSocketFromConnConf(c, nil), 4096)
		proto := thrift.NewTBinaryProtocolConf(trans, nil)
		p := api.NewAPIProcessor(headOnly{})
		for {
			if ok, err := p.Process(context.Background(), proto, proto); !ok || err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		l.Close()
		select {
		case c := <-conns:
			c.Close()
		default:
		}
		wg.Wait()
	})
	n := credits.Dial(l.Addr().String(), 5*time.Second)
	_, err = n.Sync(ctx)
	must(t, err)
	of := n.Round(ctx, 0)
	if !isMarked(of) {
		t.Fatal("no round")
	}
	return of
}

func isMarked(ctx context.Context) bool {
	_, ok := credits.RoundOf(ctx)
	return ok
}

// seenReads is what a step took and read, in order; a read of a round is told from one of none.
type seenReads []string

func (s *seenReads) add(ctx context.Context, what string) {
	if isMarked(ctx) {
		what += " of a round"
	}
	*s = append(*s, what)
}

type seenCustody struct {
	contracts.Custody
	seen *seenReads
}

func (c seenCustody) CertDone(ctx context.Context, t cert.Type, key string) (contracts.CertDone, error) {
	c.seen.add(ctx, "done "+key)
	return c.Custody.CertDone(ctx, t, key)
}

func (c seenCustody) CertsDone(ctx context.Context, t cert.Type, keys []string) ([]contracts.CertDone, error) {
	c.seen.add(ctx, "done "+strings.Join(keys, ","))
	return c.Custody.CertsDone(ctx, t, keys)
}

// Each recheck reads for itself, though a page of the step had already read its key.
func TestRecheckReadsAnew(t *testing.T) {
	r := newRig(t, 5, 0)
	facts := r.burns(2)
	var seen seenReads
	n := r.nodes[0]
	n.hook = func(ten contracts.Ten) contracts.Ten {
		ten.Custody = seenCustody{ten.Custody, &seen}
		return ten
	}
	n.build()
	r.sign(burnItem(facts[0]), 0, 1, 2)
	r.sign(burnItem(facts[1]), 0, 1, 2)
	r.uncertain = 1 << 40 // no record is deep meanwhile
	n.collect()
	for range 3 {
		n.run()
	}
	for _, key := range []string{"0", "1"} {
		if rec := n.state(cert.Burn, key, cert.TargetCustody); rec.State != store.RelayDone || rec.Deep {
			t.Fatalf("%s: %+v", key, rec)
		}
	}
	r.uncertain = 0
	r.w.Advance(time.Hour)
	seen = nil
	must(t, n.p.SubmitStep(marked(t)))
	if want := (seenReads{"done 0,1", "done 1"}); !slices.Equal(seen, want) {
		t.Fatalf("%q", seen)
	}
	for _, key := range []string{"0", "1"} {
		if rec := n.state(cert.Burn, key, cert.TargetCustody); !rec.Deep {
			t.Fatalf("%s: %+v", key, rec)
		}
	}
}

type seenRegistry struct {
	contracts.Registry
	seen *seenReads
}

func (c seenRegistry) Relayers(ctx context.Context) ([]contracts.Relayer, error) {
	c.seen.add(ctx, "relayers")
	return c.Registry.Relayers(ctx)
}

func TestOutcomeGoneReadsAfterTheDepth(t *testing.T) {
	r := newRig(t, 5, 0)
	var seen seenReads
	n := r.nodes[0]
	n.hook = func(ten contracts.Ten) contracts.Ten {
		ten.Registry = seenRegistry{ten.Registry, &seen}
		return ten
	}
	n.onDepth = func() { seen = append(seen, "depth") }
	n.build()
	f, err := cert.NewVoteOutcome(1, 2, true, 3)
	must(t, err)
	r.sign(pipeline.Item{Fact: f, Targets: []cert.Target{cert.TargetRegistry}}, 0, 1, 2)
	n.collect()
	ctx := marked(t)
	seen = nil
	must(t, n.p.SubmitStep(ctx))
	must(t, n.p.SubmitStep(ctx))
	if want := (seenReads{"depth", "relayers", "depth", "relayers"}); !slices.Equal(seen, want) {
		t.Fatalf("%q", seen)
	}
}

type watchedBonds struct {
	exitBonds
	seen *seenReads
}

func (b watchedBonds) Bond(ctx context.Context, wallet [32]byte) (contracts.Bond, bool, error) {
	b.seen.add(ctx, "bond")
	return b.exitBonds.Bond(ctx, wallet)
}

func (b watchedBonds) CopySet(ctx context.Context, nonce int64) (contracts.CopySet, error) {
	b.seen.add(ctx, "set")
	return b.exitBonds.CopySet(ctx, nonce)
}

// The nonce of the copy and the bond are both read after the depth, the nonce not from what the step read before.
func TestClearGoneReadsAfterTheDepth(t *testing.T) {
	r := newRig(t, 5, 0)
	var seen seenReads
	exit := int64(-1)
	n := r.nodes[0]
	n.hook = func(ten contracts.Ten) contracts.Ten {
		ten.Bonds = watchedBonds{exitBonds{ten.Bonds, &exit}, &seen}
		return ten
	}
	n.onDepth = func() { seen = append(seen, "depth") }
	n.build()
	f, err := cert.NewBondClear(r.w.Identities[2].NodeWallet, 0, uint64(r.w.NowMs()))
	must(t, err)
	r.sign(pipeline.Item{Fact: f, Targets: []cert.Target{cert.TargetBonds}}, 0, 1, 2, 3)
	n.collect()
	ctx := marked(t)
	seen = nil
	must(t, n.p.SubmitStep(ctx))
	if want := (seenReads{"set of a round", "depth", "set", "bond"}); !slices.Equal(seen, want) {
		t.Fatalf("%q", seen)
	}
}
