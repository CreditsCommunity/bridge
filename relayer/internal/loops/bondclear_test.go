package loops_test

import (
	"context"
	"encoding/json"
	"errors"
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

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"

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
	c.exitTo(t, copyTargets, i, gone...)
}

// exitTo is exit with the new set relayed to these copies only.
func (c *wcluster) exitTo(t *testing.T, targets []cert.Target, i int, gone ...int) {
	t.Helper()
	c.leave(t, i)
	f := c.setFact(t, -1)
	nonce, err := strconv.ParseInt(f.Fields[0], 10, 64)
	must(t, err)
	signers := c.others(gone...)
	c.relaySet(t, nonce, targets, signers...)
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

// input is a transaction's own input, with the claim somewhere in it.
func input(data []byte) func(context.Context, common.Hash) ([]loops.ClaimCall, bool, error) {
	return func(context.Context, common.Hash) ([]loops.ClaimCall, bool, error) {
		return []loops.ClaimCall{{Type: "CALL", Input: data}}, false, nil
	}
}

// trace is a trace of the transaction with these calls.
func trace(calls ...loops.ClaimCall) func(context.Context, common.Hash) ([]loops.ClaimCall, bool, error) {
	return func(context.Context, common.Hash) ([]loops.ClaimCall, bool, error) { return calls, true, nil }
}

// vaultCall is a CALL frame that runs the vault.
func vaultCall(vault common.Address, data []byte) loops.ClaimCall {
	return loops.ClaimCall{Type: "CALL", Contract: vault, Input: data}
}

// wrappedFalse is a false claim signed by 0, 1 and 2 that came through another contract, and relayer 3's exit: it
// returns the call the vault got.
func wrappedFalse(t *testing.T) (*wcluster, *env, []byte) {
	t.Helper()
	c := newProver(t, 4)
	e := c.Envs[1]
	e.L.Vault = wrapped{c.W.VaultReader()}
	claim := claimOf(100, 5*int64(usd))
	data := claimCall(t, claim, c.W.SignClaim(claim, 0, 1, 2))
	c.vaultClaim(t, claim, 0, 1, 2)
	c.exit(t, 3)
	c.due(t)
	return c, e, data
}

// A trace gives the call the vault got: its signers are attributed. The wrapper's own input does not: it proves, and
// the block stays.
func TestWrappedClaimWithTraceAndWithInput(t *testing.T) {
	t.Parallel()
	for _, traced := range []bool{true, false} {
		c, e, data := wrappedFalse(t)
		if traced {
			e.L.ClaimCalls = trace(vaultCall(c.W.VaultAddress(), data))
			c.granted(t, e, 3)
		} else {
			e.L.ClaimCalls = input(append([]byte{1, 2, 3, 4, 5}, data...))
			c.refused(t, e, 3, "unattributed")
		}
		e.prove(t)
		if _, ok := c.falseOf(t, 0); !ok {
			t.Fatal(traced, "the signers of the call were not proved", e.L.Alarms, c.W.LastRefusal())
		}
	}
}

// Only a call to the vault that was not reverted counts, and of two differing ones neither.
func TestTracedCallsThatDoNotAttribute(t *testing.T) {
	t.Parallel()
	for name, calls := range map[string]func(vault common.Address, data, other []byte) []loops.ClaimCall{
		"reverted": func(v common.Address, data, _ []byte) []loops.ClaimCall {
			x := vaultCall(v, data)
			x.Reverted = true
			return []loops.ClaimCall{x}
		},
		"another contract": func(_ common.Address, data, _ []byte) []loops.ClaimCall {
			return []loops.ClaimCall{vaultCall(common.Address{19: 1}, data)}
		},
		"two differing": func(v common.Address, data, other []byte) []loops.ClaimCall {
			return []loops.ClaimCall{vaultCall(v, data), vaultCall(v, other)}
		},
	} {
		c, e, data := wrappedFalse(t)
		claim := claimOf(100, 5*int64(usd))
		other := claimCall(t, claim, c.W.SignClaim(claim, 0, 1))
		e.L.ClaimCalls = trace(calls(c.W.VaultAddress(), data, other)...)
		f, ok, why := c.clearOf(t, e, 3)
		if ok || !strings.Contains(why, "unattributed") {
			t.Fatal(name, ok, why, f.Fields)
		}
	}
}

// blind is wrapped where the events do not give the claim either, as of a migration.
type blind struct{ evm.VaultReader }

func (b blind) ClaimEvents(ctx context.Context, from, to uint64) ([]evm.ClaimEvent, error) {
	out, err := b.VaultReader.ClaimEvents(ctx, from, to)
	for i := range out {
		out[i].Sigs, out[i].Claim = nil, nil
	}
	return out, err
}

// The wrapper's input can hold any claim: one that fits Custody's record does not show what the vault got.
func TestHintNeverAttributes(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[1]
	e.L.Vault = blind{c.W.VaultReader()}
	w := c.recordOne(t)
	c.vaultClaim(t, w.Claim(), 0, 1, 2)
	e.L.ClaimCalls = input(claimCall(t, w.Claim(), c.W.SignClaim(w.Claim(), 0, 1, 2)))
	c.exit(t, 3)
	c.due(t)
	c.refused(t, e, 3, "unattributed")
	// nor does a frame that names the vault, without a trace
	call := vaultCall(c.W.VaultAddress(), claimCall(t, w.Claim(), c.W.SignClaim(w.Claim(), 0, 1, 2)))
	e.L.ClaimCalls = func(context.Context, common.Hash) ([]loops.ClaimCall, bool, error) {
		return []loops.ClaimCall{call}, false, nil
	}
	if _, ok, why := c.clearOf(t, e, 3); ok {
		t.Fatal("granted", why)
	}
}

// A source that does not answer marks nothing: the claim waits for it.
func TestTraceNotAtHandIsTriedAgain(t *testing.T) {
	t.Parallel()
	c, e, data := wrappedFalse(t)
	e.L.ClaimCalls = func(context.Context, common.Hash) ([]loops.ClaimCall, bool, error) {
		return nil, false, errors.New("rpc down")
	}
	c.refused(t, e, 3, "unattributed")
	if e.alarm("false-claim-unattributed") {
		t.Fatal("marked without an answer")
	}
	e.L.ClaimCalls = trace(vaultCall(c.W.VaultAddress(), data))
	c.granted(t, e, 3)
}

func TestLaterTraceRemovesTheMark(t *testing.T) {
	t.Parallel()
	c, e, data := wrappedFalse(t)
	c.refused(t, e, 3, "unattributed")
	if !e.alarm("false-claim-unattributed") {
		t.Fatal(e.L.Alarms)
	}
	e.L.ClaimCalls = trace(vaultCall(c.W.VaultAddress(), data))
	c.granted(t, e, 3)
	if e.alarm("false-claim-unattributed") {
		t.Fatal("still marked", e.L.Alarms)
	}
}

// relayRow is a relay of a set in Token's history whose payload names only strangers; known: it succeeded.
func (c *wcluster) strangersRelay(t *testing.T, nonce uint64, index int32, known bool) []credits.ContractTx {
	t.Helper()
	members := []cert.Member{}
	for i := range 3 {
		k := newKey(t)
		members = append(members, cert.Member{Signer: k.Address(), NodeWallet: [32]byte{31: byte(i + 1)},
			EvmWallet: common.Address{19: 1}})
	}
	f, err := cert.NewSignerSet(nonce, members, false)
	must(t, err)
	info, err := c.W.Chain().Sync(ctx)
	must(t, err)
	token := c.W.Address(cert.TargetToken)
	call := credits.ContractTx{ID: credits.TxID{Seq: info.LastBlock, Index: index}, Kind: credits.KindCall,
		Source: c.W.Identities[0].NodeWallet, Target: token, Method: "relay", TimeMs: c.W.NowMs(),
		Params: []*general.Variant{credits.VString("SignerSet"), credits.VString(f.FieldsText()),
			credits.VString(f.Payload), credits.VString("")}}
	rows := []credits.ContractTx{call}
	if known {
		rows = append(rows, credits.ContractTx{ID: credits.TxID{Seq: info.LastBlock, Index: index + 1},
			Kind: credits.KindState, Source: token, Target: token, StartTx: call.ID, Success: true})
	}
	return rows
}

// The members are those of Registry's set of that nonce, not what a call's payload says.
func TestPauseMembersNotFromThePayload(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[0]
	rows := c.strangersRelay(t, 1, 5, true)
	c.W.AdvanceCreditsBlocks(1)
	must(t, c.W.Token(3).PauseCall(ctx, "x"))
	for _, i := range []int{0, 1, 2} {
		must(t, c.W.Token(i).ApproveUnpause(ctx, 1, false))
	}
	c.exit(t, 3)
	c.due(t)
	c.jump(t, day)
	e.L.Chain = merged{c.W.Chain(), c.W.Address(cert.TargetToken), rows}
	c.granted(t, e, 3)
}

// restless is Token's history where an outsider has a new call pending at every reading.
type restless struct {
	credits.Chain
	t     *testing.T
	c     *wcluster
	added *[]credits.ContractTx
}

func (r restless) ContractTxs(ctx context.Context, a [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	token := r.c.W.Address(cert.TargetToken)
	if a == token && offset == 0 {
		relay := r.c.strangersRelay(r.t, 50, int32(1000+len(*r.added)), false)[0]
		approve := relay
		approve.ID.Index++
		approve.Method, approve.Source = "approveUnpause", [32]byte{9}
		relay.Source = [32]byte{9}
		*r.added = append(*r.added, relay, approve)
	}
	return merged{r.Chain, token, *r.added}.ContractTxs(ctx, a, offset, limit)
}

func TestOutsidersPendingCallsHoldNoBondClear(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[0]
	c.exit(t, 3)
	c.due(t)
	e.L.Chain = restless{c.W.Chain(), t, c, &[]credits.ContractTx{}}
	for range 3 {
		c.granted(t, e, 3)
		c.W.AdvanceCreditsBlocks(2)
		c.jump(t, 0)
	}
}

// A call with no state row long after it changed nothing.
func TestPauseWithoutStateRowChangedNothing(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[0]
	row := c.strangersRelay(t, 50, 5, false)[0]
	row.Method, row.Source = "pause", c.W.Identities[3].NodeWallet
	c.exit(t, 3)
	c.due(t)
	e.L.Chain = merged{c.W.Chain(), c.W.Address(cert.TargetToken), []credits.ContractTx{row}}
	c.granted(t, e, 3)
}

// hashOnly is a Registry that no longer keeps any set in full.
type hashOnly struct{ contracts.Registry }

func (h hashOnly) SignerSetRecord(ctx context.Context, nonce int64) (contracts.SetRecord, bool, error) {
	r, ok, err := h.Registry.SignerSetRecord(ctx, nonce)
	// set 0 stays: the simulated Token was given its genesis without a call
	if r.Nonce != 0 {
		r.Kept, r.Members = false, nil
	}
	return r, ok, err
}

// With the members of a set gone, Token's own word that no pause is open ends it, at its last approval.
func TestPauseEndsWithoutTheSetRecords(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[0]
	must(t, c.W.Token(3).PauseCall(ctx, "x"))
	c.jump(t, 2*day)
	for _, i := range []int{0, 1, 2} {
		must(t, c.W.Token(i).ApproveUnpause(ctx, 1, false))
	}
	c.exit(t, 3)
	e.L.Ten.Registry = hashOnly{e.L.Ten.Registry}
	c.jump(t, 33*day)
	f := c.granted(t, e, 3)
	b := c.bond(t, 3)
	want := (max(b.ExitAtMs, b.RemovedFromVaultAt) + 32*86_400_000 + 3_599_999) / 3_600_000 * 3_600_000
	if f.Fields[2] != strconv.FormatInt(want, 10) {
		t.Fatal(f.Fields, want)
	}
}

// A full level that runs out leaves the single level: the episode ends with Unpaused.
func TestVaultPauseEndsOnlyWithUnpaused(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[0]
	logs := &[]types.Log{}
	polygon, err := evm.NewMulti([]evm.Source{pauseLogs{c.W.Source(0), logs}, pauseLogs{c.W.Source(1), logs}})
	must(t, err)
	e.L.Polygon = polygon
	c.finalize()
	full := uint64(c.W.NowMs()/1000) + 72*3600
	*logs = append(*logs, c.pauseApplied(t, e, c.W.Identities[3].Signer.Address(), 0, 1),
		c.pauseApplied(t, e, c.W.Identities[2].Signer.Address(), full, 2))
	c.jump(t, 4*day)
	c.exit(t, 3)
	c.due(t)
	c.refused(t, e, 3, "pause open")
	c.finalize()
	*logs = append(*logs, c.unpaused(t, e, 3))
	end := c.W.NowMs()
	c.finalize()
	c.jump(t, 60*day)
	f := c.granted(t, e, 3)
	b := c.bond(t, 3)
	at, err := strconv.ParseInt(f.Fields[2], 10, 64)
	must(t, err)
	// about 34 days of pause, far more than the 72 hours of the full level
	if at < max(b.ExitAtMs, b.RemovedFromVaultAt)+30*86_400_000+(end-int64(full-72*3600)*1000)-3_600_000 {
		t.Fatal(at, end, b)
	}
}

// leaverSigned is a false claim signed by 1, 2 and 3, and relayer 3's exit: its BondClear waits, and attributing the
// claim to 0, 1 and 2 instead, as the decoy does, would grant it.
func leaverSigned(t *testing.T) (c *wcluster, e *env, real, decoy []byte) {
	t.Helper()
	c = newProver(t, 4)
	e = c.Envs[1]
	e.L.Vault = wrapped{c.W.VaultReader()}
	claim := claimOf(100, 5*int64(usd))
	real = claimCall(t, claim, c.W.SignClaim(claim, 1, 2, 3))
	decoy = claimCall(t, claim, c.W.SignClaim(claim, 0, 1, 2))
	c.vaultClaim(t, claim, 1, 2, 3)
	c.exit(t, 3)
	c.due(t)
	return c, e, real, decoy
}

// The vault's call is read at offset 0, however long it is: a claim further on in it is not the vault's.
func TestOversizedVaultCallWithEmbeddedDecoy(t *testing.T) {
	t.Parallel()
	c, e, real, decoy := leaverSigned(t)
	long := append(append(slices.Clone(real), make([]byte, 200<<10)...), decoy...)
	e.L.ClaimCalls = trace(vaultCall(c.W.VaultAddress(), long))
	c.refused(t, e, 3, "paid claim differs")
}

// Only a CALL frame runs the vault with its own arguments.
func TestDelegatedDecoyNextToTheRealCall(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"DELEGATECALL", "CALLCODE", "STATICCALL", ""} {
		c, e, data := wrappedFalse(t)
		claim := claimOf(100, 5*int64(usd))
		decoy := vaultCall(c.W.VaultAddress(), claimCall(t, claim, c.W.SignClaim(claim, 1, 2, 3)))
		decoy.Type = kind
		e.L.ClaimCalls = trace(decoy, vaultCall(c.W.VaultAddress(), data))
		c.granted(t, e, 3)
		// alone it attributes nothing
		c, e, _ = wrappedFalse(t)
		lone := vaultCall(c.W.VaultAddress(), data)
		lone.Type = kind
		e.L.ClaimCalls = trace(lone)
		c.refused(t, e, 3, "unattributed")
	}
}

// What the vault took carried its threshold of signatures of its set, all of them good.
func TestTracedCallTheVaultWouldRefuse(t *testing.T) {
	t.Parallel()
	for name, sigs := range map[string]func(c *wcluster, claim eip712.Claim) [][65]byte{
		"below the threshold": func(c *wcluster, claim eip712.Claim) [][65]byte { return c.W.SignClaim(claim, 0, 1) },
		"a bad signature": func(c *wcluster, claim eip712.Claim) [][65]byte {
			return append(c.W.SignClaim(claim, 0, 1, 2), [65]byte{1})
		},
		"a stranger's signature": func(c *wcluster, claim eip712.Claim) [][65]byte {
			digest := eip712.Digest(eip712.VaultDomain(bigInt(c.W.ChainID()), c.W.VaultAddress()), claim)
			sig, err := newKey(t).SignDigest(digest)
			must(t, err)
			return append(c.W.SignClaim(claim, 0, 1, 2), sig)
		},
	} {
		c, e, _ := wrappedFalse(t)
		claim := claimOf(100, 5*int64(usd))
		e.L.ClaimCalls = trace(vaultCall(c.W.VaultAddress(), claimCall(t, claim, sigs(c, claim))))
		if f, ok, why := c.clearOf(t, e, 3); ok || !strings.Contains(why, "unattributed") {
			t.Fatal(name, ok, why, f.Fields)
		}
	}
}

// oneTx is wrapped with every claim in the same transaction.
type oneTx struct{ wrapped }

func (o oneTx) ClaimEvents(ctx context.Context, from, to uint64) ([]evm.ClaimEvent, error) {
	out, err := o.wrapped.ClaimEvents(ctx, from, to)
	for i := range out {
		out[i].TxHash = common.Hash{1}
	}
	return out, err
}

func TestTwoClaimsInOneTransaction(t *testing.T) {
	t.Parallel()
	for _, both := range []bool{true, false} {
		c := newProver(t, 4)
		e := c.Envs[1]
		e.L.Vault = oneTx{wrapped{c.W.VaultReader()}}
		var calls []loops.ClaimCall
		for _, id := range []uint64{100, 101} {
			claim := claimOf(id, 5*int64(usd))
			calls = append(calls, vaultCall(c.W.VaultAddress(), claimCall(t, claim, c.W.SignClaim(claim, 0, 1, 2))))
			c.vaultClaim(t, claim, 0, 1, 2)
		}
		if !both {
			calls = calls[1:]
		}
		e.L.ClaimCalls = trace(calls...)
		c.exit(t, 3)
		c.due(t)
		if both {
			c.granted(t, e, 3)
		} else {
			c.refused(t, e, 3, "unattributed")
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

// padded is Token's history over rows old rows of no interest, so that one pass over it takes several steps.
type padded struct {
	credits.Chain
	token [32]byte
	rows  int
	read  *int64 // the furthest row asked for
}

func (p padded) ContractTxs(ctx context.Context, a [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if a != p.token {
		return p.Chain.ContractTxs(ctx, a, offset, limit)
	}
	*p.read = max(*p.read, offset)
	var real []credits.ContractTx
	for from := int64(0); ; from += 100 {
		page, err := p.Chain.ContractTxs(ctx, a, from, 100)
		if err != nil {
			return nil, err
		}
		real = append(real, page...)
		if len(page) < 100 {
			break
		}
	}
	var out []credits.ContractTx
	for i := int(offset); i < int(offset+limit) && i < len(real)+p.rows; i++ {
		if i < len(real) {
			out = append(out, real[i])
			continue
		}
		out = append(out, credits.ContractTx{ID: credits.TxID{Seq: 1, Index: int32(len(real) + p.rows - i)},
			Kind: credits.KindCall, Target: p.token, Method: "transfer"})
	}
	return out, nil
}

func TestPauseMadeDuringALongPassIsRead(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[0]
	c.exit(t, 3)
	c.due(t)
	var read int64
	e.L.Chain = padded{c.W.Chain(), c.W.Address(cert.TargetToken), 4500, &read}
	e.refresh(t)
	reading := func() {
		t.Helper()
		_, _, why, err := loops.BondClearOf(ctx, e.L, c.W.Identities[3].NodeWallet)
		must(t, err)
		if !strings.Contains(why, "reading") {
			t.Fatal("the pass took one step:", why)
		}
	}
	for read == 0 {
		reading()
	}
	if read > 2100 {
		t.Fatal("read in one step", read)
	}
	must(t, c.W.Token(1).PauseCall(ctx, "x"))
	c.W.AdvanceCreditsBlocks(20)
	c.jump(t, 0)
	c.granted(t, e, 3)
	c.granted(t, e, 3)
	if read < 4000 {
		t.Fatal("not read to the end", read)
	}
	raw, _, err := e.Store.Report("token-pauses")
	must(t, err)
	var st struct {
		Open   bool     `json:"open"`
		Opener [32]byte `json:"opener"`
	}
	must(t, json.Unmarshal(raw, &st))
	if !st.Open || st.Opener != c.W.Identities[1].NodeWallet {
		t.Fatal("the pause was skipped", string(raw))
	}
}

// Wallet 3's pause is ended by approvals; a member then repeats its approval. Two relayers read before and after.
func TestSameAtWhateverTheReadingTime(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	a, b := c.Envs[0], c.Envs[1]
	must(t, c.W.Token(3).PauseCall(ctx, "x"))
	for _, i := range []int{0, 0, 1} {
		c.jump(t, day)
		must(t, c.W.Token(i).ApproveUnpause(ctx, 1, false))
	}
	c.jump(t, day)
	must(t, c.W.Token(2).ApproveUnpause(ctx, 1, false))
	c.exit(t, 3)
	for _, e := range []*env{a, b} {
		e.L.Ten.Registry = hashOnly{e.L.Ten.Registry}
	}
	c.jump(t, 40*day)
	first := c.granted(t, a, 3)
	c.jump(t, day)
	for _, i := range []int{0, 1, 2} {
		must(t, c.W.Token(i).ApproveUnpause(ctx, 1, false))
	}
	c.jump(t, day)
	second := c.granted(t, b, 3)
	bond := c.bond(t, 3)
	// paused for four days
	want := (max(bond.ExitAtMs, bond.RemovedFromVaultAt) + 34*86_400_000 + 3_599_999) / 3_600_000 * 3_600_000
	if first.Fields[2] != strconv.FormatInt(want, 10) || second.Fields[2] != first.Fields[2] {
		t.Fatal(first.Fields[2], second.Fields[2], want)
	}
}

// While Token's copy still holds the wallet, it can open a pause yet: nothing is fixed.
func TestBondClearWaitsForTokensSet(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[0]
	c.exitTo(t, slices.DeleteFunc(slices.Clone(copyTargets), func(x cert.Target) bool { return x == cert.TargetToken }), 3)
	c.due(t)
	if _, ok, why := c.clearOf(t, e, 3); ok || why == "" {
		t.Fatal("granted", why)
	}
}

// younger is a Registry whose set 0 did not hold the wallet yet.
type younger struct {
	contracts.Registry
	wallet [32]byte
}

func (y younger) SignerSetRecord(ctx context.Context, nonce int64) (contracts.SetRecord, bool, error) {
	r, ok, err := y.Registry.SignerSetRecord(ctx, nonce)
	if r.Nonce == 0 {
		r.Members = slices.DeleteFunc(slices.Clone(r.Members), func(m cert.Member) bool { return m.NodeWallet == y.wallet })
	}
	return r, ok, err
}

// Token is still at a set from before the wallet joined: its absence there says nothing.
func TestBondClearWaitsForTokensSetBeforeTheJoin(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[0]
	must(t, c.W.Token(1).PauseCall(ctx, "x"))
	must(t, c.W.Token(0).ApproveUnpause(ctx, 1, false))
	c.exitTo(t, slices.DeleteFunc(slices.Clone(copyTargets), func(x cert.Target) bool { return x == cert.TargetToken }), 3)
	e.L.Ten.Registry = younger{e.L.Ten.Registry, c.W.Identities[3].NodeWallet}
	c.due(t)
	if _, ok, why := c.clearOf(t, e, 3); ok || why == "" {
		t.Fatal("granted", why)
	}
}

// behind is a Bonds still at the set before the exit, one that did not hold the wallet.
type behind struct{ contracts.Bonds }

func (b behind) CopySet(ctx context.Context, nonce int64) (contracts.CopySet, error) {
	s, err := b.Bonds.CopySet(ctx, nonce)
	s.Nonce, s.Members = 0, nil
	return s, err
}

func TestBondClearWaitsForBondsSet(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[0]
	c.exit(t, 3)
	c.due(t)
	e.L.Ten.Bonds = behind{e.L.Ten.Bonds}
	if _, ok, why := c.clearOf(t, e, 3); ok || why == "" {
		t.Fatal("granted", why)
	}
}

// joiner is a Registry whose latest set holds one wallet more.
type joiner struct {
	contracts.Registry
	wallet [32]byte
}

func (j joiner) SignerSetRecord(ctx context.Context, nonce int64) (contracts.SetRecord, bool, error) {
	r, ok, err := j.Registry.SignerSetRecord(ctx, -1)
	if err != nil || !ok || nonce >= 0 && uint64(nonce) <= r.Nonce {
		return j.Registry.SignerSetRecord(ctx, nonce)
	}
	r.Nonce++
	r.Members = append(slices.Clone(r.Members), cert.Member{Signer: common.Address{19: 9}, NodeWallet: j.wallet,
		EvmWallet: common.Address{19: 9}})
	return r, ok, nil
}

// A pause of a wallet of a set Token may hold, or of an unknown one while such a set cannot be read, is waited for.
func TestPendingPauseOfAPossibleMemberHoldsThePosition(t *testing.T) {
	t.Parallel()
	for name, registry := range map[string]func(contracts.Registry) contracts.Registry{
		"of a later set": func(r contracts.Registry) contracts.Registry { return joiner{r, [32]byte{31: 7}} },
		"a set unread":   func(r contracts.Registry) contracts.Registry { return hashOnly{r} },
		"of no set":      func(r contracts.Registry) contracts.Registry { return r },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newProver(t, 4)
			e := c.Envs[0]
			c.exit(t, 3)
			c.due(t)
			row := c.strangersRelay(t, 50, 5, false)[0]
			row.Method, row.Source = "pause", [32]byte{31: 7}
			e.L.Chain = merged{c.W.Chain(), c.W.Address(cert.TargetToken), []credits.ContractTx{row}}
			e.L.Ten.Registry = registry(e.L.Ten.Registry)
			c.W.AdvanceCreditsBlocks(20)
			c.jump(t, 0)
			c.granted(t, e, 3)
			raw, _, err := e.Store.Report("token-pauses")
			must(t, err)
			var st struct {
				Pos credits.Position `json:"pos"`
			}
			must(t, json.Unmarshal(raw, &st))
			if passed := st.Pos.Last.Seq > row.ID.Seq; passed != (name == "of no set") {
				t.Fatal("read past it", st.Pos.Last, row.ID)
			}
		})
	}
}

// Each of these alone holds a BondClear back, with the histories read.
func TestBondClearDoubtsAfterTheHistoriesAreRead(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[0]
	c.exit(t, 3)
	c.due(t)
	c.granted(t, e, 3)
	wallet := c.W.Identities[3].NodeWallet
	why := func() string {
		t.Helper()
		_, ok, why, err := loops.BondClearOf(ctx, e.L, wallet)
		must(t, err)
		if ok {
			t.Fatal("granted")
		}
		return why
	}
	view := e.L.View.TokenPause
	e.L.View.TokenPause = contracts.PauseState{Kind: 1, HasBy: true, By: wallet}
	if got := why(); got != "pause open on Token" {
		t.Fatal(got)
	}
	e.L.View.TokenPause = view
	early := *e.L.Finalized
	early.Time = uint64(c.bond(t, 3).RemovedFromVaultAt/1000 - 1)
	e.L.Finalized = &early
	if got := why(); got != "reading the vault up to its removal" {
		t.Fatal(got)
	}
}

// Token's history alone shows a pause of the wallet still open.
func TestBondClearWaitsForAnEpisodeStillOpenInTheHistory(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[0]
	must(t, c.W.Token(3).PauseCall(ctx, "x"))
	c.exit(t, 3)
	c.due(t)
	e.refresh(t)
	e.L.View.TokenPause = contracts.PauseState{}
	for range 200 {
		_, ok, why, err := loops.BondClearOf(ctx, e.L, c.W.Identities[3].NodeWallet)
		must(t, err)
		if ok {
			t.Fatal("granted")
		}
		if !strings.Contains(why, "reading") {
			if why != "pause open on Token" {
				t.Fatal(why)
			}
			return
		}
	}
	t.Fatal("never read")
}

// Token took an approval of an episode that is not the one read: the reading is wrong, nothing is signed.
func TestApprovalOfAnotherEpisodeHoldsBondClear(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[0]
	must(t, c.W.Token(1).PauseCall(ctx, "x"))
	rows := c.strangersRelay(t, 50, 5, true)
	nine := int64(9)
	rows[0].Method, rows[0].Source = "approveUnpause", c.W.Identities[0].NodeWallet
	rows[0].Params = []*general.Variant{{VLong: &nine}, credits.VBool(false)}
	c.W.AdvanceCreditsBlocks(20)
	c.exit(t, 3)
	c.due(t)
	e.L.Chain = merged{c.W.Chain(), c.W.Address(cert.TargetToken), rows}
	e.refresh(t)
	for range 20 {
		_, ok, _, err := loops.BondClearOf(ctx, e.L, c.W.Identities[3].NodeWallet)
		must(t, err)
		if ok {
			t.Fatal("granted")
		}
	}
}

// Nothing after a call still open is replayed, or it would be counted again at the next reading.
func TestNothingIsReplayedPastAnOpenCall(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[0]
	c.exit(t, 3)
	c.due(t)
	row := c.strangersRelay(t, 50, 5, false)[0]
	c.W.AdvanceCreditsBlocks(2)
	c.jump(t, 0)
	must(t, c.W.Token(1).PauseCall(ctx, "x"))
	for _, i := range []int{0, 1, 2} {
		must(t, c.W.Token(i).ApproveUnpause(ctx, 1, false))
	}
	c.W.AdvanceCreditsBlocks(20)
	c.jump(t, 0)
	e.L.Chain = merged{c.W.Chain(), c.W.Address(cert.TargetToken), []credits.ContractTx{row}}
	c.clearOf(t, e, 3)
	c.clearOf(t, e, 3)
	raw, _, err := e.Store.Report("token-pauses")
	must(t, err)
	var st struct {
		Pos    credits.Position `json:"pos"`
		Closed []struct{}       `json:"closed"`
	}
	must(t, json.Unmarshal(raw, &st))
	if len(st.Closed) != 0 || st.Pos.Last.Seq > row.ID.Seq {
		t.Fatal(string(raw))
	}
}
