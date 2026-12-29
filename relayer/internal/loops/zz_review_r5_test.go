package loops_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/merkle"
)

// stuffed gives every mintMany the text its sender may have written: the signatures of its last entry, answered done
// and so never read by the contract, are 61 times 132 characters of three bytes.
func stuffed(c credits.Chain) credits.Chain {
	return editedChain{c, func(rows []credits.ContractTx) []credits.ContractTx {
		for i := range rows {
			if rows[i].Method != "mintMany" {
				continue
			}
			text := *rows[i].Params[0].VString
			rows[i].Params = slices.Clone(rows[i].Params)
			rows[i].Params[0] = credits.VString(text[:strings.LastIndex(text, "#")+1] + strings.Repeat("\u20ac", 61*132))
		}
		return rows
	}}
}

func TestReviewR5StuffedBatchStopsParticipation(t *testing.T) {
	c := newCluster(t, 3)
	ids := c.newDeposits(t, 2)
	c.mintMany(t, c.mintSigned(ids[:1], 0, 1, 2), "applied")
	c.mintMany(t, append(c.mintSigned(ids[1:], 0, 1, 2), c.mintSigned(ids[:1], 0)...), "applied", "done")
	c.closeEpoch0(t, ids[0])
	e := c.Envs[0]
	real := e.L.Chain
	e.L.Chain = editedChain{real, func(rows []credits.ContractTx) []credits.ContractTx {
		// only the second batch, the one with two entries
		out := slices.Clone(rows)
		for i := range out {
			if out[i].Method == "mintMany" && strings.Contains(*out[i].Params[0].VString, "\n") {
				one := stuffed(fixedRows{real, out[i : i+1]})
				got, _ := one.ContractTxs(ctx, [32]byte{}, 0, 1)
				out[i] = got[0]
			}
		}
		return out
	}}
	if p := c.rederived(t); p == "" {
		all, _ := e.mintCounts(t)
		t.Fatalf("participation is never signed: %d of 2 mints read, alarms %v", all, e.L.Alarms)
	}
}

type fixedRows struct {
	credits.Chain
	rows []credits.ContractTx
}

func (f fixedRows) ContractTxs(context.Context, [32]byte, int64, int64) ([]credits.ContractTx, error) {
	return f.rows, nil
}

// behindToken is Token on a node that is behind: it has made no bucket yet.
type behindToken struct{ contracts.Token }

func (behindToken) ParkedInfo(context.Context) (contracts.ParkedInfo, error) {
	return contracts.ParkedInfo{Max: 8192}, nil
}

func bucketRows(b int) (rows []contracts.ParkedRow) {
	for i := range 256 {
		rows = append(rows, contracts.ParkedRow{Wallet: smallWallet(b*256 + i), Amount: smallAmount(b*256 + i)})
	}
	return rows
}

func TestReviewR5NodeBehindLosesTheListsAndTheTakeBacks(t *testing.T) {
	c := old(t)
	e := c.Envs[0]
	c.takeBack(t, 0, 4)
	deepen(c.W)
	e.parkedStep(t)
	e.served(t, 0, 4)
	// the node restarts from an older state and catches up: not in sync, nothing is deep
	e.refresh(t)
	real := e.L.Ten.Token
	e.L.Ten.Token, e.L.Health = behindToken{real}, credits.Health{}
	must(t, loops.ParkedStep(ctx, e.L))
	_, ok, _ := e.Pub.GetParked(0)
	t.Log("served while the node is behind:", ok)
	e.L.Ten.Token = real
	// nobody else has it: the replay gives the leaves as they were made
	e.L.Peers = noPeers{}
	e.L.Records = replayed{rows: map[uint64][]contracts.ParkedRow{0: bucketRows(0)}}
	for range 3 {
		c.jump(t, 2*3600e9)
		deepen(c.W)
		e.parkedStep(t)
	}
	e.served(t, 0, 4)
}

func TestReviewR5BucketMadeAgainWithATakeBack(t *testing.T) {
	c := parkingCluster(t, 300)
	e := c.Envs[0]
	c.park(t, 0)
	// the block first seen parked wallets 1 to 256 and not 0 to 255
	var first contracts.ParkedList
	leaves := make([][32]byte, 256)
	for i := range 256 {
		first.Rows = append(first.Rows, contracts.ParkedRow{Wallet: smallWallet(i + 1), Amount: smallAmount(i + 1)})
		leaves[i] = leafOf(smallWallet(i+1), smallAmount(i+1))
	}
	first.Root = merkle.Root(leaves)
	real := e.L.Ten.Token
	e.L.Ten.Token = formerList{real, first}
	e.parkedStep(t)
	e.L.Ten.Token = real
	c.takeBack(t, 0, 7)
	for range 3 {
		deepen(c.W)
		e.parkedStep(t)
	}
	e.served(t, 0, 7) // Token shows all its rows but the taken one
}

// A pass over a long history ends with the calls that were deep when it began.
func TestReviewR5LongPassIsNotAListThatDiffers(t *testing.T) {
	c := old(t)
	e := c.Envs[0]
	deepen(c.W)
	e.parkedStep(t)
	for range 2100 { // rows of others
		_ = c.W.Unpark(smallWallet(0), smallWallet(0), 99, 0, 1, make([][32]byte, 8), nil)
	}
	deepen(c.W)
	e.parkedStep(t) // the pass begins
	c.takeBack(t, 0, 4)
	for i := range 4 {
		e.parkedStep(t)
		if _, ok, _ := e.Pub.GetParked(0); !ok || alarmed(e, loops.AlarmParkedListDiffers) {
			t.Fatal("step", i, "served", ok, e.L.Alarms)
		}
		deepen(c.W)
	}
	_ = cert.Mint
}
