package loops_test

import (
	"bytes"
	"math/big"
	"slices"
	"strconv"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// A record a replay is reading is waited for: no error, no alarm, nothing passed.
func TestBurnStepWaitsForAReplay(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 100*usd)
	c.burn(t, 10*usd)
	c.deep(t)
	e := c.Envs[0]
	e.refresh(t)
	for _, wait := range []error{archive.ErrReplaying, archive.ErrUnverified} {
		e.L.Records = noRecords{wait}
		must(t, loops.BurnStep(ctx, e.L))
	}
	if len(e.L.Alarms) != 0 || e.cursor(t, store.CurNextBurnToCertify) != 0 {
		t.Fatalf("alarms %v, cursor %d", e.L.Alarms, e.cursor(t, store.CurNextBurnToCertify))
	}
}

// What a relayer noted when it first saw a record is dropped once the record is signed and passed.
func TestFirstSightOfASignedWithdrawalIsForgotten(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	id := c.burn(t, 10*usd)
	c.record(t, id)
	e := c.Envs[0]
	key := "custody-seen/" + strconv.FormatUint(id, 10)
	e.withdraw(t)
	if _, ok, err := e.Store.Report(key); err != nil || !ok {
		t.Fatalf("at first sight: %v %v", ok, err)
	}
	c.sign(t, e)
	if !e.claimed(t, id) || e.cursor(t, store.CurNextWithdrawalToSign) != id+1 {
		t.Fatalf("not signed: %v", e.L.Alarms)
	}
	if _, ok, err := e.Store.Report(key); err != nil || ok {
		t.Errorf("kept: %v %v", ok, err)
	}
}

// pay is the user's claim of a kind 0 withdrawal on the vault, with the relayers' published signatures.
func (c *wcluster) pay(t *testing.T, id uint64) {
	t.Helper()
	var claim eip712.Claim
	type signature struct {
		signer common.Address
		sig    [65]byte
	}
	var sigs []signature
	for _, e := range c.Envs {
		f, ok, err := e.Pub.GetClaim(id)
		must(t, err)
		if !ok {
			t.Fatalf("no claim %d", id)
		}
		amount, _ := new(big.Int).SetString(f.Amount, 10)
		creditsTo, err := hexutil.Decode(f.CreditsTo)
		must(t, err)
		claim = eip712.Claim{WithdrawalID: id, Kind: f.Kind, To: common.HexToAddress(f.To), Amount: amount,
			CreditsTo: [32]byte(creditsTo), Fallback: common.HexToAddress(f.Fallback)}
		raw, err := hexutil.Decode(f.Signature)
		must(t, err)
		sigs = append(sigs, signature{common.HexToAddress(f.Signer), [65]byte(raw)})
	}
	slices.SortFunc(sigs, func(a, b signature) int { return bytes.Compare(a.signer[:], b.signer[:]) })
	var list [][65]byte
	for _, s := range sigs {
		list = append(list, s.sig)
	}
	must(t, c.W.Claim(claim, list))
}

// A kind 0 claim that the user was paid leaves the unpaid list: it is not read again for ever. Migration has no
// part in it.
func TestPaidKind0ClaimsLeaveTheUnpaidList(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	var ids []uint64
	for range 6 {
		ids = append(ids, c.burn(t, 10*usd))
	}
	c.record(t, ids...)
	for _, e := range c.Envs {
		c.sign(t, e)
	}
	for _, id := range ids[:5] {
		c.pay(t, id)
	}
	c.finalize()
	e := c.Envs[0]
	for range 4 { // a few are checked each step
		e.claims(t)
	}
	got, err := e.Store.Unpaid()
	must(t, err)
	if !slices.Equal(got, ids[5:]) {
		t.Errorf("unpaid %v, want %v", got, ids[5:])
	}
}
