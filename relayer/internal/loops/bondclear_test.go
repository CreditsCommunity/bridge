package loops_test

import (
	"context"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

func (c *wcluster) bond(t *testing.T, i int) contracts.Bond {
	t.Helper()
	b, ok, err := c.W.Bonds(0).Bond(ctx, c.W.Identities[i].NodeWallet)
	must(t, err)
	if !ok {
		t.Fatal("no bond")
	}
	return b
}

func (c *wcluster) others(i ...int) (out []int) {
	for j := range c.Envs {
		if !slices.Contains(i, j) {
			out = append(out, j)
		}
	}
	return out
}

// exit is relayer i leaving: Registry's new set in every copy and the vault, and Bonds' view of the vault past it.
func (c *wcluster) exit(t *testing.T, i int, gone ...int) {
	t.Helper()
	c.leave(t, i)
	f := c.setFact(t, -1)
	nonce, err := strconv.ParseInt(f.Fields[0], 10, 64)
	must(t, err)
	signers := c.others(gone...)
	c.relaySet(t, nonce, copyTargets, signers...)
	if _, err := c.W.Submitter(0).Submit(ctx, c.W.SignerSetUpdate(f, signers...)); err != nil {
		t.Fatalf("vault set: %v (%s)", err, c.W.LastRefusal())
	}
	c.finalize()
	c.jump(t, time.Hour)
	e := c.Envs[0]
	e.refresh(t)
	v, err := c.W.VaultReader().Values(ctx, e.L.Finalized.Number.Uint64())
	must(t, err)
	vf, err := cert.NewVaultView(uint64(c.W.NowMs()/3_600_000), v)
	must(t, err)
	members := c.others(append(gone, i)...)
	if _, err := c.W.Bonds(0).Relay(ctx, c.W.Sign(vf, members...)); err != nil {
		t.Fatalf("view: %v (%s)", err, c.W.LastRefusal())
	}
}

// due passes the 30 days after the exit.
func (c *wcluster) due(t *testing.T) { c.jump(t, 30*day+2*time.Hour) }

// clearOf is BondClearOf of relayer i's wallet once the histories are read.
func (c *wcluster) clearOf(t *testing.T, e *env, i int) (cert.Fact, bool, string) {
	t.Helper()
	e.refresh(t)
	for range 200 {
		f, ok, why, err := loops.BondClearOf(ctx, e.L, c.W.Identities[i].NodeWallet)
		must(t, err)
		if !strings.Contains(why, "reading") {
			return f, ok, why
		}
	}
	t.Fatal("never read", e.L.Alarms)
	return cert.Fact{}, false, ""
}

func (c *wcluster) refused(t *testing.T, e *env, i int, want string) {
	t.Helper()
	f, ok, why := c.clearOf(t, e, i)
	if ok || !strings.Contains(why, want) {
		t.Fatalf("got %v %q %v, want %q", ok, why, f.Fields, want)
	}
}

func (c *wcluster) granted(t *testing.T, e *env, i int) cert.Fact {
	t.Helper()
	f, ok, why := c.clearOf(t, e, i)
	if !ok {
		t.Fatal(why, e.L.Alarms)
	}
	return f
}

// clear runs BondClearStep on envs until the histories are read; it is once an hour for a wallet.
func (c *wcluster) clear(t *testing.T, envs ...*env) {
	t.Helper()
	for _, e := range envs {
		e.refresh(t)
		for range 20 {
			must(t, loops.BondClearStep(ctx, e.L))
		}
	}
}

func (c *wcluster) clearKey(t *testing.T, i int) string {
	t.Helper()
	b := c.bond(t, i)
	return base58Of(b.NodeWallet) + ":" + strconv.FormatInt(b.ExitNonce, 10)
}

func TestBondClearAtCanonical(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	c.exit(t, 3)
	c.refused(t, c.Envs[0], 3, "not due")
	c.due(t)
	var hashes [][32]byte
	for _, e := range c.Envs[:3] {
		c.clear(t, e)
		rec, ok, err := e.Store.Cert(cert.BondClear, c.clearKey(t, 3))
		must(t, err)
		if !ok {
			t.Fatal("not signed", e.L.Alarms)
		}
		hashes = append(hashes, rec.Hash)
		c.jump(t, time.Minute)
	}
	if hashes[0] != hashes[1] || hashes[1] != hashes[2] {
		t.Fatal("three structs")
	}
	f := c.granted(t, c.Envs[0], 3)
	b := c.bond(t, 3)
	want := (max(b.ExitAtMs, b.RemovedFromVaultAt) + 30*86_400_000 + 3_599_999) / 3_600_000 * 3_600_000
	if f.Fields[2] != strconv.FormatInt(want, 10) {
		t.Fatal(f.Fields, want)
	}
	c.pipe(t)
	if b := c.bond(t, 3); b.ClearedExitNonce != b.ExitNonce {
		t.Fatal("not applied", c.W.LastRefusal())
	}
}

func TestBondClearAfter30DaysPlusPauses(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	must(t, c.W.Token(3).PauseCall(ctx, "x"))
	c.jump(t, 2*day)
	for _, i := range []int{0, 1, 2} {
		must(t, c.W.Token(i).ApproveUnpause(ctx, 1, false))
	}
	c.exit(t, 3)
	c.due(t)
	c.refused(t, c.Envs[0], 3, "not due")
	c.jump(t, 2*day)
	f := c.granted(t, c.Envs[0], 3)
	b := c.bond(t, 3)
	want := (max(b.ExitAtMs, b.RemovedFromVaultAt) + 32*86_400_000 + 3_599_999) / 3_600_000 * 3_600_000
	if f.Fields[2] != strconv.FormatInt(want, 10) {
		t.Fatal(f.Fields, want)
	}
}

func TestBondClearWaitsWhilePauseOpen(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	must(t, c.W.Token(3).PauseCall(ctx, "x"))
	c.exit(t, 3)
	c.due(t)
	c.refused(t, c.Envs[0], 3, "pause open")
	for _, i := range []int{0, 1} {
		must(t, c.W.Token(i).ApproveUnpause(ctx, 1, false))
	}
	c.refused(t, c.Envs[0], 3, "pause open")
	must(t, c.W.Token(2).ApproveUnpause(ctx, 1, false))
	c.jump(t, 31*day)
	c.granted(t, c.Envs[0], 3)
}

// pauseLogs adds vault pause events, in seconds, to what a source serves.
type pauseLogs struct {
	evm.Source
	logs *[]types.Log
}

func (p pauseLogs) FilterLogs(ctx context.Context, q ethereum.FilterQuery) ([]types.Log, error) {
	out, err := p.Source.FilterLogs(ctx, q)
	if err != nil {
		return nil, err
	}
	for _, l := range *p.logs {
		if l.BlockNumber < q.FromBlock.Uint64() || l.BlockNumber > q.ToBlock.Uint64() || len(q.Topics) == 0 ||
			!slices.Contains(q.Topics[0], l.Topics[0]) {
			continue
		}
		h, err := p.HeaderByNumber(ctx, new(big.Int).SetUint64(l.BlockNumber))
		if err != nil {
			return nil, err
		}
		l.BlockHash = h.Hash()
		out = append(out, l)
	}
	slices.SortFunc(out, func(a, b types.Log) int {
		if a.BlockNumber != b.BlockNumber {
			return int(a.BlockNumber) - int(b.BlockNumber)
		}
		return int(a.Index) - int(b.Index)
	})
	return out, nil
}

func (c *wcluster) head(t *testing.T, e *env) uint64 {
	t.Helper()
	h, err := c.W.Source(0).FinalizedHeader(ctx)
	must(t, err)
	return h.Number.Uint64()
}

func (c *wcluster) pauseApplied(t *testing.T, e *env, signer common.Address, until uint64, n int) types.Log {
	data := make([]byte, 64)
	if until != 0 {
		data[31] = 1
	}
	new(big.Int).SetUint64(until).FillBytes(data[32:])
	return types.Log{Address: c.W.VaultAddress(), BlockNumber: c.head(t, e), Index: uint(900 + n),
		TxHash: common.Hash{31: byte(n)}, Data: data,
		Topics: []common.Hash{crypto.Keccak256Hash([]byte("PauseApplied(address,bool,uint64)")),
			common.BytesToHash(signer.Bytes())}}
}

func (c *wcluster) unpaused(t *testing.T, e *env, n int) types.Log {
	return types.Log{Address: c.W.VaultAddress(), BlockNumber: c.head(t, e), Index: uint(900 + n),
		TxHash: common.Hash{31: byte(n)}, Data: make([]byte, 32),
		Topics: []common.Hash{crypto.Keccak256Hash([]byte("Unpaused(uint64,bool)")), {31: 1}}}
}

func TestBondClearCountsVaultPauses(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[0]
	logs := &[]types.Log{}
	polygon, err := evm.NewMulti([]evm.Source{pauseLogs{c.W.Source(0), logs}, pauseLogs{c.W.Source(1), logs}})
	must(t, err)
	e.L.Polygon = polygon
	c.finalize()
	*logs = append(*logs, c.pauseApplied(t, e, c.W.Identities[3].Signer.Address(), 0, 1))
	c.jump(t, day)
	c.exit(t, 3)
	c.due(t)
	c.refused(t, e, 3, "pause open")
	c.finalize() // a block the walk has not read
	*logs = append(*logs, c.unpaused(t, e, 2))
	c.finalize()
	c.jump(t, 40*day)
	f := c.granted(t, e, 3)
	b := c.bond(t, 3)
	at, err := strconv.ParseInt(f.Fields[2], 10, 64)
	must(t, err)
	// the pause lasted from before the exit to after the 30 days
	if at < max(b.ExitAtMs, b.RemovedFromVaultAt)+60*86_400_000 {
		t.Fatal(at, b)
	}
}

func TestBondClearChecksQueuedClaims(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	w := c.recordOne(t)
	// an honest claim that was taken, and a false one that only waits in the queue
	c.vaultClaim(t, w.Claim(), 0, 1, 3)
	c.vaultClaim(t, claimOf(500, 2000*int64(usd)), 0, 1, 3)
	c.exit(t, 3)
	c.due(t)
	c.refused(t, c.Envs[0], 3, "paid claim differs")
}

func TestBondClearNotWhileFalseClaimExists(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	c.falsify(t, 0, c.W.Identities[3].Signer, 100)
	c.exit(t, 3)
	c.due(t)
	c.refused(t, c.Envs[0], 3, "false claim")
}

func TestBondClearNotWhenPaidClaimDiffers(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	c.vaultClaim(t, claimOf(100, 5*int64(usd)), 0, 1, 3)
	c.exit(t, 3)
	c.due(t)
	e := c.Envs[0]
	c.refused(t, e, 3, "paid claim differs")
	c.clear(t, e)
	if _, ok, err := e.Store.Cert(cert.BondClear, c.clearKey(t, 3)); err != nil || ok {
		t.Fatal("signed", err)
	}
	e.prove(t)
	c.refused(t, e, 3, "false claim")
}

func TestBondClearNeedsTwoThirds(t *testing.T) {
	t.Parallel()
	c := newProver(t, 8)
	c.exit(t, 7)
	c.due(t)
	c.clear(t, c.Envs[:4]...)
	for range 3 {
		c.pipe(t)
	}
	if b := c.bond(t, 7); b.ClearedExitNonce == b.ExitNonce {
		t.Fatal("applied with 4 of 7")
	}
	c.jump(t, 0) // its watch has seen the blocks the others waited
	c.clear(t, c.Envs[4])
	for range 3 {
		c.pipe(t)
	}
	if b := c.bond(t, 7); b.ClearedExitNonce != b.ExitNonce {
		t.Fatal("not applied with 5 of 7", c.W.LastRefusal())
	}
}

func TestBondClearOncePerExitNonce(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	c.exit(t, 3)
	c.due(t)
	e := c.Envs[0]
	c.clear(t, e)
	key := c.clearKey(t, 3)
	first, ok, err := e.Store.Cert(cert.BondClear, key)
	must(t, err)
	if !ok {
		t.Fatal("not signed", e.L.Alarms)
	}
	b := c.bond(t, 3)
	intent := "bondclear/" + base58Of(b.NodeWallet) + "/" + strconv.FormatInt(b.ExitNonce, 10)
	if _, ok, err := e.Store.IntentState(intent); err != nil || !ok {
		t.Fatal("no intent", err)
	}
	c.jump(t, 2*time.Hour)
	c.clear(t, e)
	again, _, err := e.Store.Cert(cert.BondClear, key)
	must(t, err)
	if again.AtMs != first.AtMs || again.Hash != first.Hash || slices.Contains(e.L.Alarms, loops.AlarmCertConflict) {
		t.Fatal("signed again", e.L.Alarms)
	}
}

func TestBondClearNeverForSlashed(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	c.slashed(t, 3)
	c.exit(t, 3)
	c.due(t)
	c.refused(t, c.Envs[0], 3, "slashed")
}

func TestBondClearNeverBeforeTheExitOrInert(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	c.refused(t, c.Envs[0], 3, "member")
	c.exit(t, 3)
	c.due(t)
	e := c.Envs[0]
	e.L.Ten.Bonds = alteredBond{c.W.Bonds(0), func(b *contracts.Bond) { b.Locked = false }}
	c.refused(t, e, 3, "inert")
}

// alteredBond is Bonds with every bond changed.
type alteredBond struct {
	contracts.Bonds
	change func(*contracts.Bond)
}

func (a alteredBond) Bond(ctx context.Context, w [32]byte) (contracts.Bond, bool, error) {
	b, ok, err := a.Bonds.Bond(ctx, w)
	a.change(&b)
	return b, ok, err
}

// wrapped is the vault where every claim came through another contract: the signatures cannot be read.
type wrapped struct{ evm.VaultReader }

func (w wrapped) ClaimEvents(ctx context.Context, from, to uint64) ([]evm.ClaimEvent, error) {
	out, err := w.VaultReader.ClaimEvents(ctx, from, to)
	for i := range out {
		out[i].Sigs = nil
	}
	return out, err
}

func TestWrappedFalseClaimBlocksBondClear(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[1]
	e.L.Vault = wrapped{c.W.VaultReader()}
	// taken while relayer 3 is in the vault's set, signed by others
	c.vaultClaim(t, claimOf(100, 5*int64(usd)), 0, 1, 2)
	c.exit(t, 3)
	c.due(t)
	c.refused(t, e, 3, "unattributed")
	if !e.alarm("false-claim-unattributed") {
		t.Fatal(e.L.Alarms)
	}
}

func TestWrappedFalseClaimAfterTheExitBlocksNobodyElse(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[1]
	e.L.Vault = wrapped{c.W.VaultReader()}
	c.exit(t, 3)
	c.vaultClaim(t, claimOf(100, 5*int64(usd)), 0, 1, 2)
	c.due(t)
	c.granted(t, e, 3)
}

// claimCall is the calldata of the vault's claim.
func claimCall(t *testing.T, claim eip712.Claim, sigs [][65]byte) []byte {
	t.Helper()
	a, err := abi.JSON(strings.NewReader(`[{"type":"function","name":"claim","inputs":[
		{"name":"c","type":"tuple","components":[{"name":"withdrawalId","type":"uint64"},{"name":"kind","type":"uint8"},
		{"name":"to","type":"address"},{"name":"amount","type":"uint256"},{"name":"creditsTo","type":"bytes32"},
		{"name":"fallbackTo","type":"address"}]},{"name":"sigs","type":"bytes[]"}]}]`))
	must(t, err)
	raw := make([][]byte, len(sigs))
	for i := range sigs {
		raw[i] = sigs[i][:]
	}
	data, err := a.Pack("claim", struct {
		WithdrawalId uint64
		Kind         uint8
		To           common.Address
		Amount       *big.Int
		CreditsTo    [32]byte
		FallbackTo   common.Address
	}{claim.WithdrawalID, claim.Kind, claim.To, claim.Amount, claim.CreditsTo, claim.Fallback}, raw)
	must(t, err)
	return data
}

// A trace gives the call the vault got: its signers are attributed. The wrapper's own input does not: it proves, and
// the block stays.
func TestWrappedClaimWithTraceAndWithInput(t *testing.T) {
	t.Parallel()
	for _, traced := range []bool{true, false} {
		c := newProver(t, 4)
		e := c.Envs[1]
		e.L.Vault = wrapped{c.W.VaultReader()}
		claim := claimOf(100, 5*int64(usd))
		data := append([]byte{1, 2, 3, 4, 5}, claimCall(t, claim, c.W.SignClaim(claim, 0, 1, 2))...)
		e.L.ClaimCalls = func(context.Context, common.Hash) ([][]byte, bool, error) {
			if traced {
				return [][]byte{data[5:]}, true, nil
			}
			return [][]byte{data}, false, nil
		}
		c.vaultClaim(t, claim, 0, 1, 2)
		c.exit(t, 3)
		c.due(t)
		if traced {
			c.granted(t, e, 3)
		} else {
			c.refused(t, e, 3, "unattributed")
		}
		e.prove(t)
		if _, ok := c.falseOf(t, 0); !ok {
			t.Fatal(traced, "the signers of the call were not proved", e.L.Alarms, c.W.LastRefusal())
		}
	}
}

// fullKeys is Bonds with a full signerKeys table.
type fullKeys struct{ contracts.Bonds }

func (fullKeys) KeyTable(context.Context) (uint64, uint64, error) { return 2048, 2048, nil }

func (c *wcluster) unbound(t *testing.T, e *env) {
	t.Helper()
	e.refresh(t)
	must(t, loops.SlashUnboundStep(ctx, e.L))
}

func (c *wcluster) calls(t *testing.T, method string) (n int) {
	t.Helper()
	rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetBonds), 0, 100)
	must(t, err)
	for _, r := range rows {
		if r.Method == method {
			n++
		}
	}
	return n
}

func TestSlashUnboundOnlyAfterSevenDaysAndBoundElsewhere(t *testing.T) {
	t.Parallel()
	targets := []cert.Target{cert.TargetCustody, cert.TargetBonds}
	t.Run("bindable", func(t *testing.T) {
		t.Parallel()
		c := newProver(t, 4)
		k := newKey(t)
		c.rotate(t, 1, k)
		c.relaySet(t, 1, targets, 0, 2, 3)
		e := c.Envs[0]
		c.unbound(t, e)
		c.jump(t, 8*day)
		c.unbound(t, e)
		if _, ok, err := c.W.Bonds(0).Key(ctx, k.Address()); err != nil || !ok {
			t.Fatal("not bound", err, e.L.Alarms)
		}
		if c.calls(t, "slashUnbound") != 0 {
			t.Fatal("slashed a bindable key")
		}
	})
	t.Run("bound elsewhere", func(t *testing.T) {
		t.Parallel()
		c := newProver(t, 4)
		bad := newKey(t)
		c.bindInBondsOnly(t, 3, bad)
		c.rotate(t, 1, bad)
		c.relaySet(t, 1, targets, 0, 2, 3)
		e := c.Envs[0]
		c.unbound(t, e)
		e.L.Ten.Bonds = fullKeys{c.W.Bonds(0)}
		c.jump(t, 8*day)
		c.unbound(t, e)
		if c.calls(t, "slashUnbound") != 0 {
			t.Fatal("called with a full key table")
		}
		e.L.Ten.Bonds = c.W.Bonds(0)
		c.unbound(t, e)
		c.unbound(t, e)
		if n := c.calls(t, "slashUnbound"); n != 1 || c.slashID(t, 1) < 0 {
			t.Fatal(n, e.L.Alarms, c.W.LastRefusal())
		}
	})
	t.Run("six days", func(t *testing.T) {
		t.Parallel()
		c := newProver(t, 4)
		bad := newKey(t)
		c.bindInBondsOnly(t, 3, bad)
		c.rotate(t, 1, bad)
		c.relaySet(t, 1, targets, 0, 2, 3)
		e := c.Envs[0]
		c.jump(t, 6*day)
		c.unbound(t, e)
		c.jump(t, day-time.Hour)
		c.unbound(t, e)
		if c.calls(t, "slashUnbound") != 0 {
			t.Fatal("before 7 days")
		}
		c.jump(t, time.Hour+time.Minute)
		c.unbound(t, e)
		if c.calls(t, "slashUnbound") != 1 {
			t.Fatal("not after 7 days", e.L.Alarms)
		}
	})
	t.Run("inert", func(t *testing.T) {
		t.Parallel()
		c := newProver(t, 4)
		bad := newKey(t)
		c.bindInBondsOnly(t, 3, bad)
		c.rotate(t, 1, bad)
		c.relaySet(t, 1, targets, 0, 2, 3)
		e := c.Envs[0]
		e.L.Ten.Bonds = alteredBond{c.W.Bonds(0), func(b *contracts.Bond) { b.Locked = false }}
		c.unbound(t, e)
		c.jump(t, 8*day)
		c.unbound(t, e)
		if c.calls(t, "slashUnbound") != 0 || !e.alarm("unbound-inert") {
			t.Fatal(e.L.Alarms)
		}
	})
}
