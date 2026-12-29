package relayer_test

// Review gate G5, I-4: a stranger lengthens Mint's history faster than a reading every 10 minutes can follow.

import (
	"cmp"
	"context"
	"encoding/hex"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
)

// junkHistory is the chain with failed calls added to the history of the contract at.
type junkHistory struct {
	credits.Chain
	at   [32]byte
	mu   *sync.Mutex
	rows *[]credits.ContractTx
}

func (c junkHistory) ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if contract != c.at {
		return c.Chain.ContractTxs(ctx, contract, offset, limit)
	}
	c.mu.Lock()
	all := slices.Clone(*c.rows)
	c.mu.Unlock()
	for off := int64(0); ; off += 100 {
		rows, err := c.Chain.ContractTxs(ctx, contract, off, 100)
		if err != nil {
			return nil, err
		}
		all = append(all, rows...)
		if len(rows) < 100 {
			break
		}
	}
	slices.SortStableFunc(all, func(a, b credits.ContractTx) int {
		return cmp.Or(cmp.Compare(b.ID.Seq, a.ID.Seq), cmp.Compare(b.ID.Index, a.ID.Index))
	})
	from := min(offset, int64(len(all)))
	return all[from:min(from+limit, int64(len(all)))], nil
}

// publishGenesis gives every node the file of the world's genesis, from which its cycle knows t0.
func hexOf(b []byte) string { return "0x" + hex.EncodeToString(b) }

func publishGenesis(t *testing.T, g *rig) {
	t.Helper()
	f, bridge := g.W.GenesisFact(), g.W.Bridge()
	hash := f.StructHash(bridge)
	for i, x := range g.Nodes {
		// another member's signature: a node takes its own for one it lost
		id := g.W.Identities[(i+1)%len(g.Nodes)]
		sig, err := id.Signer.SignDigest(cert.Digest(g.W.ChainID(), f, bridge, g.W.VaultAddress()))
		must(t, err)
		must(t, x.pub.PutCert(publish.CertFile{Type: f.Type.Name(), Key: f.Key(), StructHash: hexOf(hash[:]),
			Fields: f.FieldsText(), Payload: f.Payload, Signer: id.Signer.Address().Hex(), Signature: hexOf(sig[:])}))
	}
}

func TestMintHistoryOutrunsNoParticipation(t *testing.T) {
	t.Parallel()
	g := three(t)
	publishGenesis(t, g)
	var mu sync.Mutex
	var rows []credits.ContractTx
	next := 0
	// junk adds n failed calls, two rows each, five to a block in the blocks before the newest
	junk := func(n int) {
		s, err := g.W.Chain().Sync(ctx)
		must(t, err)
		mu.Lock()
		defer mu.Unlock()
		for i := range n {
			seq := s.LastBlock - 1 - int64((n-1-i)/5)
			call := credits.ContractTx{ID: credits.TxID{Seq: seq - 1, Index: int32(1000 + next)},
				Kind: credits.KindCall, Method: "nothing", TimeMs: 1, State: credits.StatePending}
			rows = append(rows, call, credits.ContractTx{ID: credits.TxID{Seq: seq, Index: int32(100_000 + next)},
				Kind: credits.KindState, StartTx: call.ID})
			next++
		}
	}
	for range 3 {
		g.W.Deposit(user(1), 100_000_000, 0)
	}
	g.run(t, 8)
	t0, err := strconv.ParseInt(g.W.GenesisFact().Fields[14], 10, 64)
	must(t, err)
	g.jump(t, time.Duration(t0+7*24*3_600_000-g.W.NowMs())*time.Millisecond+20*time.Minute)
	// a report of a signature already in the record: the call that closes the epoch
	s := g.W.Sign(g.W.MintFact(2), 0, 1, 2)
	_, err = g.W.Mint(0).ReportMintSigs(ctx, s.Fact, s.Sigs)
	must(t, err)
	x := g.Nodes[0]
	x.change = func(d *relayer.Deps) {
		d.Chain = junkHistory{d.Chain, g.W.Address(cert.TargetMint), &mu, &rows}
	}
	x.restart(t)
	// more than a reading of 2,000 rows every 10 minutes can follow: 2,500 rows every 10 minutes, and a backlog
	junk(3000)
	for range 45 {
		junk(125)
		x.cycle(t)
		// one reading a cycle, however long the machine takes over it: the time and the calls move on only after it
		x.r.Settle()
		g.W.Advance(61 * time.Second)
	}
	key := "0:" + strconv.Itoa(int(cert.TargetMint))
	if rec, ok, err := x.st.Cert(cert.Participation, key); err != nil || !ok || rec.Sig == ([65]byte{}) {
		matched, _, _ := x.st.Report("rewards/mint-checked")
		t.Fatalf("Mint's participation is not signed: history matched %s, %v %v", matched, err, x.r.Alarms())
	}
}

// A store is marked at its creation, and `relayer run` clears the mark once its restart checks found no trace of a
// lost one; a store that another command made after a loss is checked as a new one.
func TestRunClearsTheMarkOfANewStoreWithNoTrace(t *testing.T) {
	t.Parallel()
	g := three(t)
	marked := func(x *node, flag string) bool {
		v, err := x.st.Flag(flag)
		must(t, err)
		return v
	}
	x := g.Nodes[0]
	if !marked(x, "genesis/own-url-unchecked") {
		t.Fatal("a new store is not marked")
	}
	must(t, x.r.Recover(ctx))
	if marked(x, "genesis/own-url-unchecked") || marked(x, relayer.FlagStoreLost) {
		t.Fatal("the mark stands after checks that found nothing")
	}
	y := g.Nodes[1]
	must(t, y.st.SetFlag(relayer.FlagStoreLost, true))
	must(t, y.r.Recover(ctx))
	if !marked(y, "genesis/own-url-unchecked") {
		t.Fatal("the mark is cleared although a store was lost")
	}
}

func TestStoreMadeAgainByAnotherCommandIsChecked(t *testing.T) {
	t.Parallel()
	g := three(t)
	claimed(t, g)
	x := g.Nodes[0]
	x.r.Close()
	must(t, x.st.Close())
	must(t, os.Remove(x.storePath()))
	// bond, apply or lock-bond: the store is made, nothing is written into it
	x.open(t)
	x.restart(t)
	must(t, x.r.Recover(ctx))
	if lost, err := x.st.Flag(relayer.FlagStoreLost); err != nil || !lost {
		t.Fatal("store-lost is not set", err)
	}
}
