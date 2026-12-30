// Package sim is the one fake of both chains for unit and acceptance tests (plan Decision 21): the vault on a virtual
// Polygon and the bridge contracts on a virtual Credits network, with the rules of the built contracts. It is
// deterministic: no wall clock, no randomness and no order taken from a map.
package sim

import (
	"bytes"
	"crypto/ed25519"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/clock"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Options of a world; a zero field takes its default.
type Options struct {
	// Relayers are the identities of set 0 (default 3, the vault needs 3 to take deposits). Founders of them are
	// founders in the vault, the first ones (default all).
	Relayers, Founders int
	// Spares are further identities, bonded but in no set.
	Spares  int
	ChainID uint64    // Polygon's, default 31337
	Start   time.Time // default 2027-01-04 00:00 UTC

	CreditsBlock time.Duration // default 1.26 s
	PolygonBlock time.Duration // default 2 s
	FinalityLag  uint64        // default 3

	// Cap and DailyCap of the vault, default 20,000 and 4,000 USDC.
	Cap, DailyCap units.CsUSDC
	// ConservativePrice opens Exchange's band, default 0.1 csUSDC per CS.
	ConservativePrice units.Price
	// NoGenesis leaves every contract before its genesis, with the bonds of set 0 bound.
	NoGenesis bool
	// TimedReads is the budget of paid reads of each identity per day, default 500 (Decision 31).
	TimedReads int
	// HolderCap is Token's HOLDER_CAP, default 22,000: parking starts 256 rows below it (spec 5.5.2).
	HolderCap int
}

// Identity is one relayer's keys.
type Identity struct {
	Node       *keys.NodeKey
	NodeWallet [32]byte
	Signer     *keys.ECKey
	Submitter  *keys.ECKey
	Wallet     *keys.ECKey // the Polygon wallet
	CsReturn   [32]byte
	RelayerID  uint64
}

// RelayCall is one relay (or mint) call that was made.
type RelayCall struct {
	Target    cert.Target
	Key       string
	Submitter int
	// Outcome is the answer, or "refused: <the contract's word>".
	Outcome string
}

type dropKey struct{ channel, key string }

type dayKey struct {
	i   int
	day int64
}

// World is the two simulated chains. Its methods are safe for concurrent use.
type World struct {
	Clock      *clock.Fake
	Identities []Identity

	mu      sync.Mutex
	opts    Options
	chainID uint64
	start   time.Time

	bridge    [32]byte
	vaultAddr common.Address
	depositor common.Address
	addrs     map[cert.Target][32]byte
	byWallet  map[[32]byte]int
	// confidants are every block's.
	confidants [][32]byte
	set0       []cert.Member
	versions   []string

	models map[cert.Target]model

	// Credits
	replaced    map[int64]int
	txs         map[[32]byte][]credits.ContractTx
	txNext      map[int64]int32   // the next free index of a block
	marked      map[[32]byte]bool // wallets that are contracts
	cs          map[[32]byte]int64
	delegations map[[32]byte][]credits.Delegation

	// Polygon
	logs   []types.Log
	reorgs []reorg
	faults map[int]Fault
	pol    map[common.Address]*big.Int
	// queue payments the relayers sent and simulated (queue.go)
	queuePays, queueSims []QueueUse
	claimPays, claimSims []ClaimUse
	noCode               map[common.Address]bool // Polygon accounts without a contract (SetCode)
	vault                vaultModel
	submits              int

	lastRefusal string
	relays      map[cert.Type][]RelayCall
	relayFees   []int64
	timed       map[int]int
	timedDay    map[dayKey]int
	timedBudget int
	tokenViews  map[int]*tokenView
	refunds     map[common.Address]*big.Int
	drops       map[dropKey]bool
	unknown     map[int]int

	// netfaults.go
	fate   func(i int, method string) Fate
	lag    map[int]*nodeLag
	late   []lateTx
	frozen *time.Time            // the time of the node whose view is shown
	real   map[cert.Target]model // the network's models, always
}

func (o Options) withDefaults() Options {
	if o.Relayers == 0 {
		o.Relayers = 3
	}
	if o.Founders == 0 {
		o.Founders = o.Relayers
	}
	if o.ChainID == 0 {
		o.ChainID = 31337
	}
	if o.Start.IsZero() {
		// a real genesis is inside a day: t0 is the start of its hour (spec 5.14), and epochs, days and bands
		// do not begin together
		o.Start = time.Date(2027, 1, 4, 13, 17, 23, 0, time.UTC)
	}
	if o.CreditsBlock == 0 {
		o.CreditsBlock = 1260 * time.Millisecond
	}
	if o.PolygonBlock == 0 {
		o.PolygonBlock = 2 * time.Second
	}
	if o.FinalityLag == 0 {
		o.FinalityLag = 3
	}
	if o.Cap == 0 {
		o.Cap = 20_000_000_000
	}
	if o.DailyCap == 0 {
		o.DailyCap = o.Cap / 5
	}
	if o.ConservativePrice == 0 {
		o.ConservativePrice = 100_000
	}
	if o.HolderCap == 0 {
		o.HolderCap = defaultHolderCap
	}
	if o.TimedReads == 0 {
		o.TimedReads = 500
	}
	return o
}

func seed(kind string, i int) []byte {
	return crypto.Keccak256([]byte(fmt.Sprintf("credits bridge sim %s %d", kind, i)))
}

func word32(kind string, i int) [32]byte { return [32]byte(seed(kind, i)) }

// identities makes n identities from fixed seeds. The key types of the relayer load only from files, so the test
// keys are written to a private temporary directory and read back.
func identities(n int) []Identity {
	dir, err := os.MkdirTemp("", "simkeys")
	if err != nil {
		panic("sim: " + err.Error())
	}
	defer os.RemoveAll(dir)
	load := func(name string, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			panic("sim: " + err.Error())
		}
		return p
	}
	ec := func(kind string, i int) *keys.ECKey {
		k, err := keys.LoadECKey(load(kind, fmt.Sprintf("%x", seed(kind, i))))
		if err != nil {
			panic("sim: " + err.Error())
		}
		return k
	}
	out := make([]Identity, n)
	for i := range out {
		priv := ed25519.NewKeyFromSeed(seed("node", i))
		node, err := keys.LoadNodeKey(load("node", base58.Encode(priv)))
		if err != nil {
			panic("sim: " + err.Error())
		}
		out[i] = Identity{Node: node, NodeWallet: node.Public(), Signer: ec("signer", i), Submitter: ec("submitter", i),
			Wallet: ec("wallet", i), CsReturn: word32("csReturn", i), RelayerID: uint64(i)}
	}
	return out
}

// NewWorld makes a world. With the genesis (the default) every contract holds set 0 and every identity has a bound,
// locked bond.
func NewWorld(o Options) *World {
	o = o.withDefaults()
	w := &World{
		Clock: &clock.Fake{T: o.Start}, opts: o, chainID: o.ChainID, start: o.Start,
		bridge:    word32("registry", 0),
		vaultAddr: common.BytesToAddress(seed("vault", 0)), depositor: common.BytesToAddress(seed("depositor", 0)),
		addrs: map[cert.Target][32]byte{}, byWallet: map[[32]byte]int{}, models: map[cert.Target]model{},
		replaced: map[int64]int{}, txs: map[[32]byte][]credits.ContractTx{}, cs: map[[32]byte]int64{},
		delegations: map[[32]byte][]credits.Delegation{}, faults: map[int]Fault{}, pol: map[common.Address]*big.Int{},
		relays: map[cert.Type][]RelayCall{}, timed: map[int]int{}, timedDay: map[dayKey]int{},
		timedBudget: o.TimedReads, drops: map[dropKey]bool{}, unknown: map[int]int{},
		tokenViews: map[int]*tokenView{}, txNext: map[int64]int32{}, marked: map[[32]byte]bool{}, refunds: map[common.Address]*big.Int{},
		versions: []string{"0.1.0"},
	}
	for t := cert.TargetToken; t <= cert.TargetRewards; t++ {
		w.addrs[t] = word32("contract", int(t))
	}
	w.addrs[cert.TargetRegistry] = w.bridge
	w.Identities = identities(o.Relayers + o.Spares)
	w.relayFees = make([]int64, len(w.Identities))
	for i := range min(len(w.Identities), 64) {
		w.confidants = append(w.confidants, w.Identities[i].NodeWallet)
	}
	for i, id := range w.Identities {
		w.byWallet[id.NodeWallet] = i
		w.cs[id.NodeWallet] = 1_000_000_000 // 1,000 CS
	}
	for _, id := range w.Identities[:o.Relayers] {
		w.set0 = append(w.set0, w.memberOf(id))
	}
	slices.SortFunc(w.set0, func(a, b cert.Member) int { return bytes.Compare(a.Signer[:], b.Signer[:]) })

	w.real = w.models
	w.newVault()
	token := newToken()
	token.holderCap = o.HolderCap
	w.models[cert.TargetToken] = token
	w.models[cert.TargetCustody] = newCustody()
	w.models[cert.TargetExchange] = newExchange()
	w.models[cert.TargetBonds] = newBonds()
	w.models[cert.TargetMint] = newMint()
	w.models[cert.TargetRegistry] = newRegistry()
	w.models[cert.TargetAttest] = newAttest()
	w.models[cert.TargetTally] = newTally()
	w.models[cert.TargetGov] = newGov()
	w.models[cert.TargetRewards] = newRewards()
	now := w.headTimeMs()
	bonds := w.bonds()
	for _, id := range w.Identities {
		bonds.bindDirect(w.memberOf(id), id.CsReturn, now)
	}
	if !o.NoGenesis {
		g := w.genesisData()
		for _, t := range w.targets() {
			if t == cert.TargetRegistry {
				w.registry().genesis, w.registry().linked = g, true
				continue
			}
			m := w.models[t]
			m.core().open(g, w.set0, now)
			m.opened(&callCtx{w: w, now: now}, 0)
		}
		for _, id := range w.Identities {
			bonds.lockDirect(id.NodeWallet, now)
		}
		w.seedRelayers(now)
	}
	return w
}

// targets are the modelled contracts, by id.
func (w *World) targets() []cert.Target {
	var out []cert.Target
	for t := cert.TargetToken; t <= cert.TargetRewards; t++ {
		if w.models[t] != nil {
			out = append(out, t)
		}
	}
	return out
}

func (w *World) token() *tokenModel       { return w.models[cert.TargetToken].(*tokenModel) }
func (w *World) mint() *mintModel         { return w.models[cert.TargetMint].(*mintModel) }
func (w *World) custody() *custodyModel   { return w.models[cert.TargetCustody].(*custodyModel) }
func (w *World) bonds() *bondsModel       { return w.models[cert.TargetBonds].(*bondsModel) }
func (w *World) exchange() *exchangeModel { return w.models[cert.TargetExchange].(*exchangeModel) }

func (w *World) registry() *registryModel { return w.models[cert.TargetRegistry].(*registryModel) }
func (w *World) attest() *attestModel     { return w.models[cert.TargetAttest].(*attestModel) }
func (w *World) tally() *tallyModel       { return w.models[cert.TargetTally].(*tallyModel) }
func (w *World) gov() *govModel           { return w.models[cert.TargetGov].(*govModel) }
func (w *World) rewards() *rewardsModel   { return w.models[cert.TargetRewards].(*rewardsModel) }

func (w *World) memberOf(id Identity) cert.Member {
	return cert.Member{Signer: id.Signer.Address(), NodeWallet: id.NodeWallet, EvmWallet: id.Wallet.Address()}
}

func (w *World) newVault() {
	v := &w.vault
	v.paid = map[uint64]bool{}
	s := &v.state
	*s = vaultState{signers: slices.Clone(w.set0), cap: int64(w.opts.Cap), dailyCap: int64(w.opts.DailyCap),
		minDeposit: 5_000_000, removals: map[common.Address]int64{}, nodeOf: map[common.Address][32]byte{},
		pausedInEpisode: map[[32]byte]uint64{}, pauseNonces: map[common.Address]uint64{},
		lastPauseBy: map[[32]byte]int64{}, bannedUntil: map[[32]byte]int64{}, claimed: map[uint64]bool{},
		queueSigs: map[uint64][][65]byte{}, blacklisted: map[common.Address]bool{}, gasFee: initialGasFee, poolTarget: initialTarget, maxPerTx: initialPerTx,
		maxPerHour: initialPerHour, submitterOf: map[common.Address]common.Address{}}
	for i, id := range w.Identities[:w.opts.Relayers] {
		a := id.Signer.Address()
		s.nodeOf[a] = id.NodeWallet
		if i < w.opts.Founders {
			s.founders = append(s.founders, a)
			s.whitelist = append(s.whitelist, a)
		}
	}
	s.updateFounders(int64(w.polyTime(polygonBase)))
	v.history = []vaultSnap{{0, clone(s)}}
}

// ---- addresses and facts --------------------------------------------------------------------

// Bridge is Registry's key, the bridge of every certificate.
func (w *World) Bridge() [32]byte { return w.bridge }

// ChainID is the Polygon chain id of the certificate domain.
func (w *World) ChainID() uint64 { return w.chainID }

// VaultAddress is the vault's Polygon address.
func (w *World) VaultAddress() common.Address { return w.vaultAddr }

// Address is the Credits address of a contract.
func (w *World) Address(t cert.Target) [32]byte { return w.addrs[t] }

func (w *World) genesisValues() cert.GenesisValues {
	a := w.addrs
	return cert.GenesisValues{Token: a[cert.TargetToken], Custody: a[cert.TargetCustody],
		Exchange: a[cert.TargetExchange], Attest: a[cert.TargetAttest], Tally: a[cert.TargetTally], Gov: a[cert.TargetGov],
		Bonds: a[cert.TargetBonds], Mint: a[cert.TargetMint], Rewards: a[cert.TargetRewards], Vault: w.vaultAddr,
		Cap: w.opts.Cap, DailyCap: w.opts.DailyCap, ConservativePrice: w.opts.ConservativePrice,
		T0: uint64(w.start.Truncate(time.Hour).UnixMilli())}
}

func (w *World) genesisFact() cert.Fact {
	return mustFact(cert.NewGenesis(w.genesisValues(), w.set0, w.versions))
}

// GenesisFact is the Genesis certificate of this world.
func (w *World) GenesisFact() cert.Fact { return w.genesisFact() }

func (w *World) genesisData() genesisData {
	g := w.genesisValues()
	contractKeys := map[cert.Target][32]byte{}
	for t, a := range w.addrs {
		contractKeys[t] = a
	}
	return genesisData{bridge: w.bridge, contracts: contractKeys, vault: w.vaultAddr, cap: int64(g.Cap),
		dailyCap: int64(g.DailyCap), conservativePrice: int64(g.ConservativePrice), t0: int64(g.T0),
		hash: w.genesisFact().StructHash(w.bridge)}
}

// SignerSetFact is set nonce of the identities ids.
func (w *World) SignerSetFact(nonce uint64, ids []int, freeze bool) cert.Fact {
	var members []cert.Member
	for _, i := range ids {
		members = append(members, w.memberOf(w.Identities[i]))
	}
	return mustFact(cert.NewSignerSet(nonce, members, freeze))
}

// byIdentity is the signature of each identity of ids over digest, in signer order.
func (w *World) byIdentity(digest [32]byte, ids []int) [][65]byte {
	ids = slices.Clone(ids)
	slices.SortFunc(ids, func(a, b int) int {
		x, y := w.Identities[a].Signer.Address(), w.Identities[b].Signer.Address()
		return bytes.Compare(x[:], y[:])
	})
	out := make([][65]byte, len(ids))
	for k, i := range ids {
		sig, err := w.Identities[i].Signer.SignDigest(digest)
		if err != nil {
			panic("sim: " + err.Error())
		}
		out[k] = sig
	}
	return out
}

// Sign is the fact signed by the identities ids, sorted as a relay takes it.
func (w *World) Sign(f cert.Fact, ids ...int) cert.Signed {
	return cert.Signed{Fact: f, Sigs: w.byIdentity(w.digest(f), ids)}
}

// SignClaim is the vault's claim signed by ids, sorted.
func (w *World) SignClaim(c eip712.Claim, ids ...int) [][65]byte {
	return w.byIdentity(eip712.Digest(w.vaultDomain(), c), ids)
}

// SignerSetUpdate is the vault update of the SignerSet fact f signed by ids.
func (w *World) SignerSetUpdate(f cert.Fact, ids ...int) evm.SignedUpdate {
	m := eip712.SignerSet{Nonce: num(f, 0), FreezeFounders: f.Fields[1] == "1"}
	for _, x := range membersOf(f.Payload) {
		m.Signers = append(m.Signers, x.Signer)
		m.NodeWallets = append(m.NodeWallets, x.NodeWallet)
		m.EvmWallets = append(m.EvmWallets, x.EvmWallet)
	}
	return evm.SignedUpdate{Kind: "signerset", Message: m, Sigs: w.byIdentity(w.digest(f), ids)}
}

// MintFact is the Mint certificate of deposit id, as a relayer reads it from the log.
func (w *World) MintFact(id uint64) cert.Fact {
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.vault.deposits[id]
	return mustFact(cert.NewMint(id, d.to, units.CsUSDC(d.amount), cert.ClampMaxPrice(d.maxPrice), d.tx))
}

// ---- user actions ----------------------------------------------------------------------------

// TryDeposit is a user's deposit into the vault.
func (w *World) TryDeposit(to [32]byte, amt units.CsUSDC, maxPrice units.Price) (uint64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.deposit(to, int64(amt), uint64(maxPrice), false)
}

// Deposit is TryDeposit of a deposit that must succeed; it panics on a refusal.
func (w *World) Deposit(to [32]byte, amt units.CsUSDC, maxPrice units.Price) uint64 {
	id, err := w.TryDeposit(to, amt, maxPrice)
	if err != nil {
		panic("sim: " + err.Error())
	}
	return id
}

// DepositOld is a deposit made before the vault refused maxCsPrice above 10^12 (spec 9.10 C-1).
func (w *World) DepositOld(to [32]byte, amt units.CsUSDC, maxCsPrice uint64) uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	id, err := w.deposit(to, int64(amt), maxCsPrice, true)
	if err != nil {
		panic("sim: " + err.Error())
	}
	return id
}

// Claim is anyone's claim on the vault.
func (w *World) Claim(c eip712.Claim, sigs [][65]byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.claim(c, sigs)
}

// userCall is a call of a user's wallet on a contract.
func (w *World) userCall(t cert.Target, from [32]byte, tx txInfo, fn func(c *callCtx, m model)) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.exec(t, from, tx, fn)
}

// ---- time ------------------------------------------------------------------------------------

// NowMs is the time of the Credits head block.
func (w *World) NowMs() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.headTimeMs()
}

// Advance moves the time on: both chains produce the blocks of d.
func (w *World) Advance(d time.Duration) { w.after(d) }

// AdvanceCreditsBlocks produces n Credits blocks (and the Polygon blocks of that time).
func (w *World) AdvanceCreditsBlocks(n int) { w.Clock.Advance(time.Duration(n) * w.opts.CreditsBlock) }

// PrimeStore gives a block watch's store the hashes of the newest keep blocks, as if it had watched them: a new store
// then signs at once instead of waiting proofDepth blocks. keep is at least proofDepth + 2 x confirmations.
func (w *World) PrimeStore(s credits.HashStore, keep int64) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	head := w.headSeq()
	for seq := max(0, head-keep+1); seq <= head; seq++ {
		if err := s.PutBlockHash(seq, w.blockHash(seq)); err != nil {
			return err
		}
	}
	return nil
}

// ReplaceCreditsBlock changes the hash of block seq: an uncertain block.
func (w *World) ReplaceCreditsBlock(seq int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.replaced[seq]++
}

// ---- inspection ------------------------------------------------------------------------------

// LastRefusal is the true reason ("word: detail") of the last call a contract or the vault refused.
func (w *World) LastRefusal() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lastRefusal
}

// Minted reports that Mint has minted deposit id.
func (w *World) Minted(id uint64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.mint().done.has(id)
}

// Credited reports that Token has applied the mint order of deposit id.
func (w *World) Credited(id uint64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.token().done.has(id)
}

// Record is Custody's kept record of withdrawal id.
func (w *World) Record(id uint64) (contracts.Withdrawal, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.custody().record(id)
}

// Slashed reports that Bonds ever slashed the node wallet.
func (w *World) Slashed(nodeWallet [32]byte) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	x := w.bonds().wallets[nodeWallet]
	return x != nil && x.slashed
}

// BondReleased reports that the bond of a former member was released: a BondClear applied for its last exit, or the
// bond was withdrawn.
func (w *World) BondReleased(nodeWallet [32]byte) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	b := w.bonds()
	x := b.bonds[nodeWallet]
	if x == nil {
		return b.withdrawn[nodeWallet]
	}
	return x.exitNonce >= 0 && x.clearedExit == x.exitNonce
}

// Band is Exchange's held band.
func (w *World) Band() (ref, floor, ceil units.Price) {
	w.mu.Lock()
	defer w.mu.Unlock()
	b := &w.exchange().band
	return units.Price(b.ref), units.Price(b.floor), units.Price(b.ceil)
}

// Paid reports that the vault paid withdrawal id (a queued one only once it is paid).
func (w *World) Paid(id uint64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.vault.paid[id]
}

// CopyNonce is the signer set a contract's copy holds; 0 before its genesis and for a contract not simulated.
func (w *World) CopyNonce(t cert.Target) uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.models[t] == nil {
		return 0
	}
	return w.models[t].core().copy.nonce
}

// RelayFees is the CS identity i paid for its relay and mint calls.
func (w *World) RelayFees(i int) units.CS {
	w.mu.Lock()
	defer w.mu.Unlock()
	return units.CS(w.relayFees[i])
}

// Relays are the relay calls (Mint: mint calls) of type t, in order.
func (w *World) Relays(t cert.Type) []RelayCall {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.relays[t])
}

func (w *World) logRelay(f cert.Fact, t cert.Target, i int, answer string, err error) {
	if err != nil && answer == "" {
		answer = "refused: " + w.lastRefusal
	}
	w.relays[f.Type] = append(w.relays[f.Type], RelayCall{Target: t, Key: f.Key(), Submitter: i, Outcome: answer})
}

// TimedReads counts the paid reads of timed getters identity i made.
func (w *World) TimedReads(i int) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.timed[i]
}

// ---- fault knobs -----------------------------------------------------------------------------

// OutcomeUnknown makes the next n sends of identity i land and answer credits.ErrOutcomeUnknown.
func (w *World) OutcomeUnknown(i, n int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.unknown[i] = n
}

// ForceMint mints csUSDC to a wallet with no deposit: an I1 break.
func (w *World) ForceMint(to [32]byte, amt units.CsUSDC) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.token().credit(to, int64(amt))
}

// ForceShortfall lowers Token's EXCHANGE by one unit: a bug.
func (w *World) ForceShortfall() {
	w.mu.Lock()
	defer w.mu.Unlock()
	t := w.token()
	t.put(exchangeAccount, max(0, t.of(exchangeAccount)-1))
}

// RepairShortfall gives EXCHANGE back n units that ForceShortfall took (the bug repaired).
func (w *World) RepairShortfall(n int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	t := w.token()
	t.put(exchangeAccount, t.of(exchangeAccount)+n)
}

// ForceMintConflict opens Mint's mismatch on the minted deposit id, with a second hash at T.
func (w *World) ForceMintConflict(id uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.mint().forceConflict(id, w.headTimeMs())
}

// CorruptChannel adds one forged term to a target's accumulator of the channel and loses one record, so that the
// counters stay equal (a bug); the first contract by id that receives the channel.
func (w *World) CorruptChannel(name string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, t := range w.targets() {
		for _, e := range w.models[t].core().ends {
			if e.name == name && !e.source {
				e.corrupt()
				return
			}
		}
	}
	panic("sim: no target of channel " + name)
}

// DropRelay makes the next relay of the channel record key answer success without the target receiving it.
func (w *World) DropRelay(channel, key string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.drops[dropKey{channel, key}] = true
}

// key58 is a base58 key that was checked before.
func key58(s string) [32]byte {
	b, err := base58.Decode(s)
	if err != nil || len(b) != 32 {
		panic("sim: bad key")
	}
	return [32]byte(b)
}

func b58(k [32]byte) string { return base58.Encode(k[:]) }
