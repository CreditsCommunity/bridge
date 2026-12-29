// Bootstrap and genesis (spec 5.14): the applicants' attestation of each other in Registry's Bootstrap, activateBootstrap,
// and the genesis, which genesis-sign signs once (BuildGenesis, SignGenesis) and GenesisStep relays to the ten.
package loops

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/attest"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	// AlarmGenesisDiffers is critical: a contract or a member of set 0 holds another genesis than the signed one.
	AlarmGenesisDiffers = "genesis-differs"
	AlarmGenesisRefused = "genesis-refused"
	// AlarmGenesisMissing stands while Registry holds a genesis whose file is neither here nor at a member that was
	// asked: without its T0 this relayer signs no BandDay and nothing of the rewards.
	AlarmGenesisMissing = "genesis-missing"
	// AlarmBootstrapWaiting: Registry is in Bootstrap and the agreed founders are not all there, so activateBootstrap
	// is not sent.
	AlarmBootstrapWaiting = "bootstrap-waiting"

	// MaxGenesisSet is the largest set 0 whose genesis fits one call.
	MaxGenesisSet = 30

	stateBootstrapDay = "bootstrap/day"
	stateGenesisFact  = "genesis/signed"
	stateGenesisRelay = "genesis/relay"

	minApplicants = 3 // below it Registry counts no value
	// bootWaitMs is how long a value that cannot be read is waited for; then it is attested unknown.
	bootWaitMs = 3_600_000
	// bootScanPages bounds one step's reading of blocks for the trusted condition, 100 blocks each.
	bootScanPages = 100
	trustedDays   = 30
	activateDelay = 120 * time.Second
	bootRetryMs   = 600_000
	// midnightMarginMs is how long before 00:00 UTC activateBootstrap needs every founder qualified by the day's values.
	midnightMarginMs = 600_000
	// bondsWaitMs is how long the genesis waits for every founder's signature before it goes to Bonds (spec 9.8).
	bondsWaitMs = 24 * 3_600_000
	// The founders' caps that Token takes (spec 5.14 step 6): every set 0 is founders, who reach T.
	maxGenesisCap = units.CsUSDC(20_000 * 1_000_000)
	// maxT0Age is how old a t0 given to genesis-sign may be.
	maxT0AgeMs = 7 * dayMillis
	hourMillis = 3_600_000
	peerWait   = 5 * time.Second
	// genesisRetryMs is how often the peers are asked again for the genesis file the contracts hold.
	genesisRetryMs = 600_000
)

// ---- the signature of a fact made outside the pipeline ---------------------------------------

// signFact records f, then signs it. It is recorded without its text, so the pipeline never queues or relays it, and
// one fact is still signed per key.
func signFact(st interface {
	Cert(t cert.Type, key string) (store.CertRecord, bool, error)
	RecordFact(rec store.CertRecord) error
	SetCertSig(t cert.Type, key string, structHash [32]byte, sig [65]byte) error
	ReplaceCertSigner(t cert.Type, key string, structHash, digest [32]byte, sig [65]byte) error
}, signer pipelineSigner, chainID uint64, bridge [32]byte, vault common.Address, f cert.Fact, atMs int64) (sig [65]byte, err error) {
	hash := f.StructHash(bridge)
	if err := st.RecordFact(store.CertRecord{Type: f.Type, Key: f.Key(), Hash: hash, AtMs: atMs}); err != nil {
		return sig, fmt.Errorf("loops: recording %s %s: %w", f.Type.Name(), f.Key(), err)
	}
	rec, ok, err := st.Cert(f.Type, f.Key())
	if err != nil {
		return sig, fmt.Errorf("loops: %w", err)
	}
	digest := cert.Digest(chainID, f, bridge, vault)
	signed := ok && rec.Sig != ([65]byte{})
	if by, err := eip712.Recover(digest, rec.Sig); signed && err == nil && by == signer.Address() {
		return rec.Sig, nil
	}
	if sig, err = signer.SignDigest(digest); err != nil {
		return sig, fmt.Errorf("loops: %w", err)
	}
	if signed {
		err = st.ReplaceCertSigner(f.Type, f.Key(), hash, digest, sig) // by a former key
	} else {
		err = st.SetCertSig(f.Type, f.Key(), hash, sig)
	}
	if err != nil {
		return sig, fmt.Errorf("loops: %w", err)
	}
	return sig, nil
}

type pipelineSigner interface {
	Address() common.Address
	SignDigest(digest [32]byte) ([65]byte, error)
}

// ---- BootstrapConditions and activateBootstrap ------------------------------------------------

type bootCandidate struct {
	ID         uint64
	NodeWallet [32]byte
	EvmSigner  common.Address
	NodeAPI    string
	EvmWallet  common.Address // Registry's
}

// bootState is the day's reading of the applicants, what was signed of it, and the activation.
type bootState struct {
	Day     uint64
	Set     string // the applicants of the reading
	StartMs int64
	Head    int64 // the first block of the day
	Others  []bootCandidate
	Entries []attest.ConditionEntry // of Others
	// The scan for the trusted condition: down from Head-1 to First.
	Next, First int64
	Seen        []bool

	SignedDay       uint64
	Fields, Payload string
	Sig             []byte
	Sent            bool
	RetryMs         int64

	ActivateAtMs, ActivateRetryMs int64
	// Blocked is why activateBootstrap is not sent, nil when it may be.
	Blocked *BootWaiting
}

// BootMissing is a founder that has applied and is not qualified, and the conditions Registry does not hold true of it.
type BootMissing struct {
	ID      uint64
	Missing []string
}

// BootWaiting is why activateBootstrap is not sent.
type BootWaiting struct {
	NoList     bool          // relayer.founders is empty
	NotApplied []string      // founders' node wallets with no application
	Applicants []BootMissing // founders not qualified
	Strangers  []uint64      // qualified applicants that are not on the list
	Unlisted   int           // applications that are not on the list
}

// BootstrapWaiting is what this relayer's last BootstrapStep waited for, nil when for nothing.
func BootstrapWaiting(e *Env) (*BootWaiting, error) {
	if e.View.RegistryState != "Bootstrap" {
		return nil, nil
	}
	var st bootState
	if err := e.loadState(stateBootstrapDay, &st); err != nil {
		return nil, err
	}
	return st.Blocked, nil
}

// BootstrapStep attests, while Registry is in Bootstrap and this relayer is an applicant, the four conditions of every
// other applicant: read in the first hour of the UTC day, or when the applicants change, and signed once a day (Registry
// keeps a signer's first row of a day, and one fact is signed per key: an applicant who comes later is attested the
// next day). Then it sends activateBootstrap once every founder of relayer.founders has applied and is qualified, and no
// other applicant is. Whether or not it has applied itself, it says what is still missing.
func (e *Env) BootstrapStep(ctx context.Context) error {
	if e.View.RegistryState != "Bootstrap" || e.Ten.Registry == nil || e.Ten.Bonds == nil {
		return nil
	}
	relayers, err := e.Ten.Registry.Relayers(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	var applicants []contracts.Relayer
	me := false
	for _, r := range relayers {
		if r.Status != contracts.RelayerApplied {
			continue
		}
		applicants = append(applicants, r)
		me = me || r.NodeWallet == e.Self.NodeWallet && r.EvmSigner == e.Self.Signer
	}
	slices.SortFunc(applicants, func(a, b contracts.Relayer) int { return cmp.Compare(a.ID, b.ID) })
	var st bootState
	if err := e.loadState(stateBootstrapDay, &st); err != nil {
		return err
	}
	if err := e.waitForFounders(ctx, &st, applicants); err != nil {
		return err
	}
	if !me {
		return nil
	}
	if err := e.activateStep(ctx, &st, applicants); err != nil {
		return err
	}
	if err := e.conditionsOfApplicants(ctx, &st, applicants); err != nil {
		return err
	}
	return e.saveState(stateBootstrapDay, st)
}

func (e *Env) conditionsOfApplicants(ctx context.Context, st *bootState, applicants []contracts.Relayer) error {
	now := e.View.NowMs
	today := uint64(now / dayMillis)
	if st.Sig != nil && !st.Sent && st.SignedDay+1 >= today {
		e.sendBootstrap(ctx, st)
	}
	if len(applicants) < minApplicants || st.SignedDay == today {
		return nil
	}
	var set strings.Builder
	for _, r := range applicants {
		fmt.Fprintf(&set, "%d/%x/%x;", r.ID, r.NodeWallet, r.EvmSigner)
	}
	if st.Set != set.String() || st.Day != today && now%dayMillis < readWindowMs {
		start := now
		if st.Day == today {
			start = st.StartMs // the day's wait does not restart with the applicants
		}
		fresh := bootState{Day: today, Set: set.String(), StartMs: start, SignedDay: st.SignedDay, Sent: st.Sent,
			Fields: st.Fields, Payload: st.Payload, Sig: st.Sig, RetryMs: st.RetryMs,
			ActivateAtMs: st.ActivateAtMs, ActivateRetryMs: st.ActivateRetryMs, Blocked: st.Blocked}
		for _, r := range applicants {
			if r.NodeWallet != e.Self.NodeWallet {
				fresh.Others = append(fresh.Others, bootCandidate{r.ID, r.NodeWallet, r.EvmSigner, r.NodeAPI, r.EvmWallet})
			}
		}
		fresh.Entries = make([]attest.ConditionEntry, len(fresh.Others))
		fresh.Seen = make([]bool, len(fresh.Others))
		for i, c := range fresh.Others {
			fresh.Entries[i].RelayerID = c.ID
		}
		*st = fresh
	}
	if st.Day != today || len(st.Others) == 0 || len(st.Entries) != len(st.Others) || len(st.Seen) != len(st.Others) {
		return nil
	}
	ready, err := e.readApplicants(ctx, st)
	if err != nil || !ready {
		return err
	}
	return e.signBootstrap(ctx, st, applicants)
}

// readApplicants reads what is still unknown of each other applicant; true once nothing is, or the day's wait is over.
func (e *Env) readApplicants(ctx context.Context, st *bootState) (bool, error) {
	deep, ok := e.deepSeq()
	if !ok {
		return false, nil
	}
	if st.Head == 0 {
		head, err := attest.FirstBlockAtOrAfter(ctx, e.Chain, int64(st.Day)*dayMillis, e.Health.Head)
		if err != nil {
			return false, fmt.Errorf("loops: %w", err)
		}
		if head > deep {
			return false, nil
		}
		first, err := attest.FirstBlockAtOrAfter(ctx, e.Chain, (int64(st.Day)-trustedDays)*dayMillis, e.Health.Head)
		if err != nil {
			return false, fmt.Errorf("loops: %w", err)
		}
		st.Head, st.Next, st.First = head, head-1, max(first, 1)
	}
	first, err := e.Chain.Block(ctx, st.Head)
	if err != nil {
		return false, fmt.Errorf("loops: block %d: %w", st.Head, err)
	}
	e.scanTrusted(ctx, st)
	rule, ruleOK := e.delegationRule(ctx)
	budget := e.partBudget()
	var wg sync.WaitGroup
	for i, c := range st.Others {
		out := &st.Entries[i]
		if out.D == cert.Unknown {
			out.D = e.delegationsOf(ctx, c.NodeWallet, rule, ruleOK)
		}
		if out.B == cert.Unknown {
			out.B = e.BondElement(ctx, c.NodeWallet, c.EvmSigner, c.EvmWallet, true)
		}
		switch {
		case st.Seen[i]:
			out.T = cert.True
		case st.Next < st.First:
			out.T = cert.False // every block of the 30 days was read
		}
		if out.F != cert.Unknown {
			continue
		}
		seqs := attest.ChallengeSeqs(uint32(st.Day), c.ID, first.Hash, st.Head, e.Cfg.Relayer.FullNodeMinAge)
		if len(seqs) == 0 || c.NodeAPI == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			bounded, cancel := context.WithTimeout(ctx, budget)
			defer cancel()
			out.F = attest.CheckFullNode(bounded, e.Chain, e.dialRemote(c.NodeAPI), seqs)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return false, fmt.Errorf("loops: %w", ctx.Err())
	}
	all, any := true, false
	for _, v := range st.Entries {
		for _, x := range []cert.Tri{v.D, v.T, v.F, v.B} {
			all, any = all && x != cert.Unknown, any || x != cert.Unknown
		}
	}
	if all {
		return true, nil
	}
	if e.View.NowMs-st.StartMs < bootWaitMs || !any {
		e.log().Warn("bootstrap: conditions not all read yet, trying again", "day", st.Day, "row", st.rowText())
		return false, nil
	}
	e.log().Warn("bootstrap: conditions attested with unknown values", "day", st.Day)
	return true, nil
}

// scanTrusted reads blocks of the 30 days before the day until every candidate was seen as real trusted.
func (e *Env) scanTrusted(ctx context.Context, st *bootState) {
	for page := 0; page < bootScanPages && st.Next >= st.First && slices.Contains(st.Seen, false); page++ {
		blocks, err := e.Chain.Blocks(ctx, st.Next, int(min(100, st.Next-st.First+1)))
		if err != nil || len(blocks) == 0 {
			e.log().Warn("bootstrap: blocks", "from", st.Next, "error", err)
			return
		}
		for _, b := range blocks {
			if b.Seq != st.Next || st.Next < st.First {
				if b.Seq != st.Next {
					e.log().Warn("bootstrap: block missing", "seq", st.Next)
				}
				return
			}
			for _, w := range b.RealTrustedWallets() {
				for i, c := range st.Others {
					st.Seen[i] = st.Seen[i] || c.NodeWallet == w
				}
			}
			st.Next--
		}
	}
}

func (e *Env) signBootstrap(ctx context.Context, st *bootState, applicants []contracts.Relayer) error {
	var entries []cert.BootEntry
	for _, r := range applicants {
		entry := cert.BootEntry{RelayerID: r.ID} // of oneself: unknown
		if i := slices.IndexFunc(st.Others, func(c bootCandidate) bool { return c.ID == r.ID }); i >= 0 {
			v := st.Entries[i]
			entry.D, entry.T, entry.F, entry.B = v.D, v.T, v.F, v.B
		}
		entries = append(entries, entry)
	}
	f, err := cert.NewBootstrapConditions(st.Day, entries)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	sig, err := signFact(e.Store, e.SignerFor(ForBootstrap), e.Cfg.Polygon.ChainID, e.bridge(), vaultAddress(e), f, e.View.NowMs)
	if err != nil {
		return err
	}
	st.SignedDay, st.Fields, st.Payload, st.Sig, st.Sent, st.RetryMs = st.Day, f.FieldsText(), f.Payload, sig[:], false, 0
	// kept before it is sent
	if err := e.saveState(stateBootstrapDay, st); err != nil {
		return err
	}
	e.log().Info("bootstrap: conditions signed", "day", st.Day, "row", st.rowText())
	e.sendBootstrap(ctx, st)
	return nil
}

// rowText is the reading of the other applicants: each id with D, T, F and B as T, F or U (unknown).
func (st *bootState) rowText() string {
	var out []string
	for i, v := range st.Entries {
		text := fmt.Sprintf("%d:", st.Others[i].ID)
		for _, x := range []cert.Tri{v.D, v.T, v.F, v.B} {
			text += string("UFT"[x])
		}
		out = append(out, text)
	}
	return strings.Join(out, " ")
}

func (e *Env) sendBootstrap(ctx context.Context, st *bootState) {
	now := e.View.NowMs
	if now < st.RetryMs || len(st.Sig) != 65 || e.withholdsBootstrap() {
		return
	}
	f, err := cert.Parse(cert.BootstrapConditions, st.Fields, st.Payload)
	if err != nil {
		e.log().Warn("bootstrap: stored conditions", "error", err)
		st.Sig = nil
		return
	}
	st.RetryMs = now + bootRetryMs
	r, err := e.Ten.Registry.Relay(ctx, cert.Signed{Fact: f, Sigs: [][65]byte{[65]byte(st.Sig)}})
	switch {
	case err != nil:
		e.log().Warn("bootstrap: conditions not taken", "day", st.SignedDay, "error", err)
	case r.Delivered() || r.Final():
		st.Sent = true
	default:
		e.log().Warn("bootstrap: conditions not taken", "day", st.SignedDay, "answer", r.Answer)
	}
}

// withholdsBootstrap is the fault withhold for BootstrapConditions, which each applicant sends itself, past the pipeline.
func (e *Env) withholdsBootstrap() bool {
	arg := e.Faults.Arg(faults.Withhold)
	return arg == "all" || slices.Contains(strings.Split(arg, ","), cert.BootstrapConditions.Name())
}

// lacking is, for each applicant, what keeps Registry from making it a founder: a condition not true on the day it is
// nearest (today or yesterday), or a flag. Nothing for a qualified one.
func (e *Env) lacking(ctx context.Context, applicants []contracts.Relayer,
	days ...uint64) (map[uint64][]string, error) {
	out := map[uint64][]string{}
	for _, day := range days {
		values, err := e.Ten.Registry.Bootstrap(ctx, day)
		if err != nil {
			return nil, fmt.Errorf("loops: %w", err)
		}
		for _, v := range values {
			not := []string{}
			for _, c := range []struct {
				name  string
				value cert.Tri
			}{{"delegations", v.D}, {"trusted", v.T}, {"full node", v.F}, {"bond", v.B}} {
				if c.value != cert.True {
					not = append(not, c.name)
				}
			}
			if old, seen := out[v.RelayerID]; !seen || len(not) < len(old) {
				out[v.RelayerID] = not
			}
		}
	}
	for _, r := range applicants {
		not, seen := out[r.ID]
		if !seen {
			not = []string{"delegations", "trusted", "full node", "bond"}
		}
		if r.InactiveReasons != 0 {
			not = append(not, "flagged")
		}
		out[r.ID] = not
	}
	return out, nil
}

// blocked is why the applicants are not the set the founders of the configuration agreed, nil when they are.
func (e *Env) blocked(ctx context.Context, applicants []contracts.Relayer) (*BootWaiting, error) {
	var founders [][32]byte
	for _, f := range e.Cfg.Relayer.Founders {
		b, err := base58.Decode(f)
		if err != nil || len(b) != 32 {
			return nil, fmt.Errorf("loops: relayer.founders: %q is not a node wallet", f)
		}
		founders = append(founders, [32]byte(b))
	}
	w := &BootWaiting{NoList: len(founders) < minApplicants}
	if w.NoList {
		return w, nil
	}
	today := uint64(e.View.NowMs / dayMillis)
	lacks, err := e.lacking(ctx, applicants, today, today-1)
	if err != nil {
		return nil, err
	}
	for _, f := range founders {
		if !slices.ContainsFunc(applicants, func(r contracts.Relayer) bool { return r.NodeWallet == f }) {
			w.NotApplied = append(w.NotApplied, base58.Encode(f[:]))
		}
	}
	for _, r := range applicants {
		switch not := lacks[r.ID]; {
		case !slices.Contains(founders, r.NodeWallet):
			w.Unlisted++
			if len(not) == 0 {
				w.Strangers = append(w.Strangers, r.ID)
			}
		case len(not) > 0:
			w.Applicants = append(w.Applicants, BootMissing{r.ID, not})
		}
	}
	if len(w.NotApplied)+len(w.Applicants)+len(w.Strangers) == 0 {
		return nil, nil
	}
	return w, nil
}

// waitForFounders keeps what activateBootstrap waits for and raises the alarm while it waits for anything.
func (e *Env) waitForFounders(ctx context.Context, st *bootState, applicants []contracts.Relayer) error {
	w, err := e.blocked(ctx, applicants)
	if err != nil {
		return err
	}
	if w != nil {
		var lacking []string
		for _, x := range w.Applicants {
			lacking = append(lacking, fmt.Sprintf("%d: %s", x.ID, strings.Join(x.Missing, ", ")))
		}
		e.alarm(AlarmBootstrapWaiting, "noFoundersList", w.NoList, "notApplied", strings.Join(w.NotApplied, " "),
			"lacking", strings.Join(lacking, "; "), "qualifiedStrangers", fmt.Sprint(w.Strangers),
			"applicationsNotListed", w.Unlisted)
		st.ActivateAtMs = 0
	}
	st.Blocked = w
	return e.saveState(stateBootstrapDay, st)
}

func (e *Env) activateStep(ctx context.Context, st *bootState, applicants []contracts.Relayer) error {
	now := e.View.NowMs
	if st.Blocked != nil {
		return nil
	}
	if now < st.ActivateRetryMs {
		return nil
	}
	if st.ActivateAtMs == 0 {
		st.ActivateAtMs = now + e.Rand.Int63n(activateDelay.Milliseconds()+1)
	}
	if now < st.ActivateAtMs {
		return nil
	}
	// another applicant may have been first
	raw, err := e.Ten.Registry.StateRaw(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if phase, err := contracts.ParseRegistryState(raw); err != nil || phase != "Bootstrap" {
		if err != nil {
			return fmt.Errorf("loops: %w", err)
		}
		return nil
	}
	// Registry founds whoever is qualified when the call runs: near 00:00 UTC that may be by the values of the day that
	// is ending alone, and a founder qualified only by the day before's would be left out
	if now%dayMillis >= dayMillis-midnightMarginMs {
		today, err := e.lacking(ctx, applicants, uint64(now/dayMillis))
		if err != nil {
			return err
		}
		// nothing blocks here, so whoever is not qualified today and was found qualified is a founder
		for _, r := range applicants {
			if len(today[r.ID]) > 0 && slices.ContainsFunc(e.Cfg.Relayer.Founders, func(f string) bool {
				return f == base58.Encode(r.NodeWallet[:])
			}) {
				return nil
			}
		}
	}
	fee := e.Cfg.Credits.MaxFeeCS
	balance, err := e.Chain.Balance(ctx, e.Self.NodeWallet)
	if err != nil {
		return fmt.Errorf("loops: balance: %w", err)
	}
	if most, err := units.ParseCS(cmp.Or(fee, "0.1")); err != nil || balance < most {
		e.log().Warn("bootstrap: balance too low for activateBootstrap", "balanceCs", balance.String(), "maxFeeCs", fee)
		return nil
	}
	e.log().Info("bootstrap: sending activateBootstrap", "maxFeeCs", fee, "registry", e.Cfg.Contracts.Registry,
		"node", e.Cfg.Credits.NodeAPI, "polygonChainId", e.Cfg.Polygon.ChainID, "founders", len(e.Cfg.Relayer.Founders))
	st.ActivateAtMs, st.ActivateRetryMs = 0, now+bootRetryMs
	if err := e.saveState(stateBootstrapDay, st); err != nil {
		return err
	}
	if err := e.Ten.Registry.ActivateBootstrap(ctx); err != nil {
		e.log().Warn("bootstrap: activateBootstrap", "error", err)
	}
	return nil
}

// ---- genesis: building and signing ------------------------------------------------------------

// GenesisSources are where a genesis is read from. Values gives the nine addresses besides Registry's (Bridge), the
// vault, the conservative price and, if not zero, t0; the caps come from the vault.
type GenesisSources struct {
	Ten    contracts.Ten
	Chain  credits.Chain
	Vault  evm.VaultReader // also an evm.VaultMembers
	Block  uint64          // a finalized Polygon block
	Bridge [32]byte
	Values cert.GenesisValues
}

// GenesisDoc is a genesis as read from both chains.
type GenesisDoc struct {
	Values   cert.GenesisValues
	Set0     []cert.Member // by signer
	Versions []string
	Fact     cert.Fact
}

// BuildGenesis reads the genesis and refuses one that the chains do not agree on: a value not read from both sides is
// an error, never a default.
func BuildGenesis(ctx context.Context, s GenesisSources) (GenesisDoc, error) {
	var none GenesisDoc
	refuse := func(format string, a ...any) (GenesisDoc, error) { return none, fmt.Errorf("genesis: "+format, a...) }
	v := s.Values
	addresses := map[cert.Target][32]byte{cert.TargetToken: v.Token, cert.TargetCustody: v.Custody,
		cert.TargetExchange: v.Exchange, cert.TargetRegistry: s.Bridge, cert.TargetAttest: v.Attest,
		cert.TargetTally: v.Tally, cert.TargetGov: v.Gov, cert.TargetBonds: v.Bonds, cert.TargetMint: v.Mint,
		cert.TargetRewards: v.Rewards}
	seen := map[[32]byte]cert.Target{}
	for t := cert.TargetToken; t <= cert.TargetRewards; t++ {
		a := addresses[t]
		if a == ([32]byte{}) {
			return refuse("the address of %s is not given", t)
		}
		if other, ok := seen[a]; ok {
			return refuse("the addresses of %s and %s are equal", other, t)
		}
		seen[a] = t
		if s.Ten.Target(t) == nil {
			return refuse("no contract %s", t)
		}
	}
	if v.Vault == (common.Address{}) {
		return refuse("the vault is not given")
	}
	if v.ConservativePrice <= 0 {
		return refuse("the conservative price must be positive")
	}

	// Credits: the phase, set 0 and the versions of Registry
	raw, err := s.Ten.Registry.StateRaw(ctx)
	if err != nil {
		return refuse("Registry's state: %w", err)
	}
	phase, err := contracts.ParseRegistryState(raw)
	if err != nil {
		return refuse("Registry's state: %w", err)
	}
	if phase != "AwaitingVault" && phase != "Normal" {
		return refuse("Registry is in %s, not AwaitingVault", phase)
	}
	set, ok, err := s.Ten.Registry.SignerSetRecord(ctx, 0)
	if err != nil {
		return refuse("Registry's set 0: %w", err)
	}
	if !ok || !set.Kept || set.FreezeFounders {
		return refuse("Registry does not show set 0")
	}
	members := slices.Clone(set.Members)
	slices.SortFunc(members, func(a, b cert.Member) int { return bytes.Compare(a.Signer[:], b.Signer[:]) })
	if len(members) > MaxGenesisSet {
		return refuse("set 0 has %d members: the genesis of at most %d fits one call", len(members), MaxGenesisSet)
	}
	if len(members) < 2 {
		return refuse("set 0 has %d members", len(members))
	}
	versions, err := s.Ten.Registry.Versions(ctx)
	if err != nil {
		return refuse("Registry's versions: %w", err)
	}
	if len(versions) == 0 {
		return refuse("Registry lists no version")
	}

	// Polygon: the vault's constructor set and caps
	if s.Vault == nil {
		return refuse("no vault reader")
	}
	owners, ok := s.Vault.(evm.VaultMembers)
	if !ok {
		return refuse("the vault reader gives no wallets")
	}
	values, err := s.Vault.Values(ctx, s.Block)
	if err != nil {
		return refuse("the vault's values: %w", err)
	}
	nonce, signers, err := s.Vault.Signers(ctx, s.Block)
	if err != nil {
		return refuse("the vault's signers: %w", err)
	}
	if nonce != 0 || values.SignerNonce != 0 {
		return refuse("the vault has applied a signer set already: nonce %d", nonce)
	}
	if len(signers) != len(members) {
		return refuse("the vault has %d signers, Registry's set 0 %d", len(signers), len(members))
	}
	for _, m := range members {
		if !slices.Contains(signers, m.Signer) {
			return refuse("the vault does not have the signer %s of set 0", m.Signer)
		}
		node, err := owners.NodeWalletOf(ctx, m.Signer, s.Block)
		if err != nil {
			return refuse("the vault's nodeWalletOf: %w", err)
		}
		if node != m.NodeWallet {
			return refuse("the vault has another node wallet for %s", m.Signer)
		}
		wallet, err := owners.EvmWalletOf(ctx, m.NodeWallet, s.Block)
		if err != nil {
			return refuse("the vault's evmWalletOf: %w", err)
		}
		if wallet != m.EvmWallet {
			return refuse("the vault has another Polygon wallet for %s", base58.Encode(m.NodeWallet[:]))
		}
	}
	if values.Cap <= 0 || values.Cap > maxGenesisCap || values.DailyCap <= 0 || values.DailyCap > values.Cap/5 {
		return refuse("the vault's cap %s and daily cap %s: the cap is at most %s USDC, the daily cap a fifth of it",
			values.Cap, values.DailyCap, maxGenesisCap)
	}
	v.Cap, v.DailyCap = values.Cap, values.DailyCap

	// t0: the start of an hour of the Credits chain
	head, err := headTime(ctx, s.Chain)
	if err != nil {
		return refuse("the node's time: %w", err)
	}
	hour := uint64(head/hourMillis) * hourMillis
	switch {
	case v.T0 == 0:
		v.T0 = hour
	case v.T0%hourMillis != 0:
		return refuse("t0 %d is not the start of an hour", v.T0)
	case v.T0 > hour || hour-v.T0 > uint64(maxT0AgeMs):
		return refuse("t0 %d is ahead of the chain or more than 7 days old", v.T0)
	}

	f, err := cert.NewGenesis(v, members, versions)
	if err != nil {
		return refuse("%w", err)
	}
	hash := f.StructHash(s.Bridge)
	for t := cert.TargetToken; t <= cert.TargetRewards; t++ {
		g, ok, err := s.Ten.Target(t).Genesis(ctx)
		if err != nil {
			return refuse("getGenesis of %s: %w", t, err)
		}
		if ok && g != hash {
			return refuse("%s already answers another genesis, %s", t, hexutil.Encode(g[:]))
		}
	}
	slices.Sort(versions)
	return GenesisDoc{Values: v, Set0: members, Versions: versions, Fact: f}, nil
}

func headTime(ctx context.Context, c credits.Chain) (int64, error) {
	s, err := c.Sync(ctx)
	if err != nil {
		return 0, err
	}
	b, err := c.Block(ctx, s.LastBlock)
	if err != nil {
		return 0, err
	}
	if b.TimeMs <= 0 {
		return 0, errors.New("loops: a block without a time")
	}
	return b.TimeMs, nil
}

// GenesisStore is what keeps a signed genesis; *store.Store is one.
type GenesisStore interface {
	Cert(t cert.Type, key string) (store.CertRecord, bool, error)
	RecordFact(rec store.CertRecord) error
	SetCertSig(t cert.Type, key string, structHash [32]byte, sig [65]byte) error
	ReplaceCertSigner(t cert.Type, key string, structHash, digest [32]byte, sig [65]byte) error
	Report(key string) ([]byte, bool, error)
	PutReport(key string, data []byte) error
	Flag(flag string) (bool, error)
	SetFlag(flag string, v bool) error
}

// GenesisKeys is what SignGenesis signs and publishes with.
type GenesisKeys struct {
	Store   GenesisStore
	Pub     *publish.Publisher
	Signer  pipelineSigner
	ChainID uint64
	Bridge  [32]byte
	// Own reads the genesis file that the own public URL serves; found is false when it serves none. nil: there is no
	// URL to ask.
	Own func() (file publish.CertFile, found bool, err error)
	// ByHand signs although the own URL must be asked and cannot be read: it may make a second, different genesis
	// signature.
	ByHand bool
}

// ByHandFlag is the flag of genesis-sign that sets GenesisKeys.ByHand.
const ByHandFlag = "sign-without-own-url"

// otherGenesis refuses a genesis of hash where one of another hash may have been signed (review G5, M-2): the own
// publish directory holds one, or the store is new or marked store-lost and the own public URL serves one or cannot
// be read.
func (k GenesisKeys) otherGenesis(key string, hash [32]byte) error {
	want := hexutil.Encode(hash[:])
	file, found, err := k.Pub.GetCert(cert.Genesis, key)
	if err != nil {
		return fmt.Errorf("genesis: the genesis file in publish.dir: %w", err)
	}
	if found && file.StructHash != want {
		return fmt.Errorf("genesis: publish.dir holds another genesis, %s: a genesis is signed once: %w",
			file.StructHash, store.ErrConflict)
	}
	ask := false
	for _, flag := range []string{store.FlagStoreLost, store.FlagGenesisUnchecked} {
		on, err := k.Store.Flag(flag)
		if err != nil {
			return fmt.Errorf("genesis: %w", err)
		}
		ask = ask || on
	}
	if !ask {
		return nil
	}
	err = errors.New("there is no public URL to ask")
	if k.Own != nil {
		file, found, err = k.Own()
	}
	switch {
	case err == nil && found && file.StructHash != want:
		return fmt.Errorf("genesis: the public URL serves another genesis, %s: a genesis is signed once: %w",
			file.StructHash, store.ErrConflict)
	case err == nil || k.ByHand:
		return nil
	}
	return fmt.Errorf("genesis: this store is new or marked store-lost, so a genesis may have been signed and lost, "+
		"and the public URL cannot be read: %w. Start relayer run once, until its restart checks pass, stop it and "+
		"sign again (it serves the published files); -%s signs all the same, and may make a second, different "+
		"genesis signature", err, ByHandFlag)
}

type signedText struct{ Fields, Payload string }

// SignGenesis signs doc and publishes the signature. A genesis is signed once: another one is refused, the same one
// is only written again.
func SignGenesis(k GenesisKeys, doc GenesisDoc) error {
	self := k.Signer.Address()
	if !slices.ContainsFunc(doc.Set0, func(m cert.Member) bool { return m.Signer == self }) {
		return errors.New("genesis: this relayer's signing key is not in set 0")
	}
	f := doc.Fact
	hash := f.StructHash(k.Bridge)
	rec, found, err := k.Store.Cert(cert.Genesis, f.Key())
	if err != nil {
		return fmt.Errorf("genesis: %w", err)
	}
	if found && rec.Hash != hash {
		return fmt.Errorf("genesis: already signed another genesis, %s: %w", hexutil.Encode(rec.Hash[:]), store.ErrConflict)
	}
	if err := k.otherGenesis(f.Key(), hash); err != nil {
		return err
	}
	// the text first: once the hash is recorded it must be found again
	text, err := json.Marshal(signedText{f.FieldsText(), f.Payload})
	if err != nil {
		return fmt.Errorf("genesis: %w", err)
	}
	if err := k.Store.PutReport(stateGenesisFact, text); err != nil {
		return fmt.Errorf("genesis: %w", err)
	}
	sig, err := signFact(k.Store, k.Signer, k.ChainID, k.Bridge, doc.Values.Vault, f, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	if err := publishGenesis(k.Pub, f, hash, self, sig); err != nil {
		return err
	}
	if err := k.Store.SetFlag(store.FlagGenesisUnchecked, false); err != nil {
		return fmt.Errorf("genesis: %w", err)
	}
	return nil
}

func publishGenesis(p *publish.Publisher, f cert.Fact, hash [32]byte, self common.Address, sig [65]byte) error {
	err := p.PutCert(publish.CertFile{Type: f.Type.Name(), Key: f.Key(), StructHash: hexutil.Encode(hash[:]),
		Fields: f.FieldsText(), Payload: f.Payload, Signer: self.Hex(), Signature: hexutil.Encode(sig[:])})
	if err != nil {
		return fmt.Errorf("genesis: publishing: %w", err)
	}
	return nil
}

// SignedGenesis is the genesis this relayer signed, if it did.
func SignedGenesis(st interface {
	Cert(t cert.Type, key string) (store.CertRecord, bool, error)
	Report(key string) ([]byte, bool, error)
}, bridge [32]byte) (f cert.Fact, sig [65]byte, ok bool, err error) {
	rec, found, err := st.Cert(cert.Genesis, "0")
	if err != nil {
		return f, sig, false, fmt.Errorf("genesis: %w", err)
	}
	if !found || rec.Sig == ([65]byte{}) {
		return f, sig, false, nil
	}
	data, found, err := st.Report(stateGenesisFact)
	if err != nil || !found {
		return f, sig, false, fmt.Errorf("genesis: the signed genesis is recorded without its text: %w", cmp.Or(err, store.ErrCorrupt))
	}
	var text signedText
	if err := json.Unmarshal(data, &text); err != nil {
		return f, sig, false, fmt.Errorf("genesis: %w", store.ErrCorrupt)
	}
	f, err = cert.Parse(cert.Genesis, text.Fields, text.Payload)
	if err != nil || f.StructHash(bridge) != rec.Hash {
		return cert.Fact{}, sig, false, fmt.Errorf("genesis: the stored text is not what was signed: %w", store.ErrCorrupt)
	}
	return f, rec.Sig, true, nil
}

// DecodeGenesis are the values and set 0 of a Genesis fact that cert.Parse accepted.
func DecodeGenesis(f cert.Fact) (v cert.GenesisValues, set0 []cert.Member, err error) {
	bad := errors.New("genesis: not readable")
	if f.Type != cert.Genesis || len(f.Fields) != 16 {
		return v, nil, bad
	}
	for i, dst := range []*[32]byte{&v.Token, &v.Custody, &v.Exchange, &v.Attest, &v.Tally, &v.Gov, &v.Bonds, &v.Mint,
		&v.Rewards} {
		w, err := hexutil.Decode(f.Fields[i])
		if err != nil || len(w) != 32 {
			return v, nil, bad
		}
		*dst = [32]byte(w)
	}
	v.Vault = common.HexToAddress(f.Fields[9])
	for i, dst := range []*units.CsUSDC{&v.Cap, &v.DailyCap, &v.ConservativePrice} {
		n, err := strconv.ParseUint(f.Fields[11+i], 10, 64)
		if err != nil || n > math.MaxInt64 {
			return v, nil, bad
		}
		*dst = units.CsUSDC(n)
	}
	if v.T0, err = strconv.ParseUint(f.Fields[14], 10, 64); err != nil || v.T0 > math.MaxInt64 {
		return v, nil, bad
	}
	set, _, _ := strings.Cut(f.Payload, "|")
	for _, row := range strings.Split(set, ",") {
		p := strings.Split(row, ":")
		if len(p) != 3 {
			return v, nil, bad
		}
		node, err := base58.Decode(p[1])
		if err != nil || len(node) != 32 {
			return v, nil, bad
		}
		set0 = append(set0, cert.Member{Signer: common.HexToAddress(p[0]), NodeWallet: [32]byte(node),
			EvmWallet: common.HexToAddress(p[2])})
	}
	return v, set0, nil
}

// ---- genesis: relaying ------------------------------------------------------------------------

type genesisTry struct {
	N    int
	AtMs int64
}

type genesisRelayState struct {
	SinceMs int64 // when more than half of set 0 had signed
	Tries   map[cert.Target]genesisTry
	Due     map[cert.Target]int64
}

// GenesisStep relays the genesis this relayer signed, once more than half of set 0 signed it, to each of the ten that
// has none; to Bonds with every founder's signature, waiting up to 24 hours for them: Bonds locks only the bonds of
// those who signed (spec 9.8). It signs nothing: genesis-sign does.
func (e *Env) GenesisStep(ctx context.Context) error {
	if e.Ten.Registry == nil || e.Pub == nil {
		return nil
	}
	e.fetchGenesis(ctx)
	bridge := e.bridge()
	f, sig, ok, err := SignedGenesis(e.Store, bridge)
	if err != nil {
		return err
	}
	if !ok {
		if e.View.RegistryState == "AwaitingVault" {
			e.log().Warn("genesis: not signed by this relayer yet: run \"relayer genesis-sign\"")
		}
		return nil
	}
	hash := f.StructHash(bridge)
	if _, found, err := e.Pub.GetCert(cert.Genesis, f.Key()); err != nil || !found {
		if err := publishGenesis(e.Pub, f, hash, e.Self.Signer, sig); err != nil {
			return err
		}
	}
	var pending []cert.Target
	for t := cert.TargetToken; t <= cert.TargetRewards; t++ {
		c := e.Ten.Target(t)
		if c == nil {
			continue
		}
		g, has, err := c.Genesis(ctx)
		switch {
		case err != nil:
			e.log().Warn("genesis: getGenesis", "target", t.String(), "error", err)
		case !has:
			pending = append(pending, t)
		case g != hash:
			e.alarm(AlarmGenesisDiffers, "critical", true, "target", t.String(), "genesis", hexutil.Encode(g[:]))
		}
	}
	if len(pending) == 0 || e.View.RegistryState != "AwaitingVault" && e.View.RegistryState != "Normal" {
		return nil
	}
	_, set0, err := DecodeGenesis(f)
	if err != nil {
		return err
	}
	digest := cert.Digest(e.Cfg.Polygon.ChainID, f, bridge, vaultAddress(e))
	sigs := e.genesisSigs(ctx, f, hash, digest, sig, set0)
	if len(sigs) < len(set0)/2+1 {
		return nil
	}
	now := e.View.NowMs
	var st genesisRelayState
	if err := e.loadState(stateGenesisRelay, &st); err != nil {
		return err
	}
	if st.Tries == nil {
		st.Tries = map[cert.Target]genesisTry{}
	}
	if st.Due == nil {
		st.Due = map[cert.Target]int64{}
	}
	if st.SinceMs == 0 {
		st.SinceMs = now
	}
	signed := cert.Signed{Fact: f, Sigs: sigs}
	for _, t := range pending {
		if ctx.Err() != nil {
			break // the targets left go out at the next step, untried
		}
		if t == cert.TargetBonds && len(sigs) < len(set0) && now-st.SinceMs < bondsWaitMs {
			e.log().Info("genesis: Bonds waits for every founder's signature", "have", len(sigs), "of", len(set0))
			continue
		}
		if x := st.Tries[t]; x.N > 0 && now < x.AtMs+genesisBackOff(x.N) {
			continue
		}
		due, chosen := st.Due[t]
		if !chosen {
			due = now + e.Rand.Int63n(e.Cfg.Relayer.SubmitDelayMax.Milliseconds()+1)
			st.Due[t] = due
		}
		if now < due {
			continue
		}
		delete(st.Due, t)
		before := st.Tries[t]
		st.Tries[t] = genesisTry{before.N + 1, now} // saved first: a crash while sending leaves it counted
		if err := e.saveState(stateGenesisRelay, st); err != nil {
			return err
		}
		r, err := e.Ten.Target(t).Relay(ctx, signed)
		switch {
		case notSent(err):
			e.log().Warn("genesis: relay not sent", "target", t.String(), "error", err)
			st.Tries[t], st.Due[t] = before, due
		case errors.Is(err, contracts.ErrRefused):
			e.alarm(AlarmGenesisRefused, "target", t.String(), "error", err)
		case err != nil:
			e.log().Warn("genesis: relay", "target", t.String(), "error", err)
		case !r.Delivered() && !r.Final():
			e.log().Warn("genesis: relay", "target", t.String(), "answer", r.Answer)
		}
	}
	return e.saveState(stateGenesisRelay, st)
}

// notSent says that err came before anything was handed to the node: the step's time had ended, or no connection was
// made. A transaction that may have landed is credits.ErrOutcomeUnknown, whatever its cause.
func notSent(err error) bool {
	return err != nil && !outcomeUnknown(err) && (errors.Is(err, credits.ErrUnreachable) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded))
}

func genesisBackOff(n int) int64 {
	switch {
	case n <= 1:
		return bootRetryMs
	case n == 2:
		return hourMillis
	}
	return dayMillis
}

// genesisSigs are the signatures of set 0 over this relayer's genesis, its own and those of the members' files,
// sorted by signer. A file of another genesis is refused whole.
func (e *Env) genesisSigs(ctx context.Context, f cert.Fact, hash, digest [32]byte, own [65]byte,
	set0 []cert.Member) [][65]byte {
	member := func(a common.Address) bool {
		return slices.ContainsFunc(set0, func(m cert.Member) bool { return m.Signer == a })
	}
	got := map[common.Address][65]byte{}
	if member(e.Self.Signer) {
		got[e.Self.Signer] = own
	}
	var urls map[common.Address]string
	if e.MemberURLs != nil && e.Peers != nil {
		urls = e.MemberURLs()
	}
	var members []common.Address
	var from []string
	for _, m := range set0 {
		if m.Signer != e.Self.Signer && urls[m.Signer] != "" {
			members, from = append(members, m.Signer), append(from, urls[m.Signer])
		}
	}
	for i, file := range e.peerGenesis(ctx, from) {
		if file == nil {
			continue
		}
		if file.Fields != f.FieldsText() || file.Payload != f.Payload || file.StructHash != hexutil.Encode(hash[:]) {
			e.alarm(AlarmGenesisDiffers, "critical", true, "member", members[i])
			continue
		}
		raw, err := hexutil.Decode(file.Signature)
		if err != nil || len(raw) != 65 {
			continue
		}
		if who, err := eip712.Recover(digest, [65]byte(raw)); err == nil && member(who) {
			got[who] = [65]byte(raw)
		}
	}
	signers := make([]common.Address, 0, len(got))
	for a := range got {
		signers = append(signers, a)
	}
	slices.SortFunc(signers, func(a, b common.Address) int { return bytes.Compare(a[:], b[:]) })
	out := make([][65]byte, len(signers))
	for i, a := range signers {
		out[i] = got[a]
	}
	return out
}

// GenesisHold is the genesis Registry holds as a relayer knows it: its hash, its values once a file of it is at hand,
// and when the members were last asked for that file. One is shared by all the Envs of a relayer: the step that reads
// the hash, the one that fetches the file and those that need its T0 each have an Env of their own (stress S2-4).
type GenesisHold struct {
	mu      sync.Mutex
	hash    [32]byte
	values  *cert.GenesisValues
	triedMs int64
	tried   bool // the members were asked and none gave the file
}

func (e *Env) genesisHold() *GenesisHold {
	if e.Genesis == nil {
		e.Genesis = &GenesisHold{}
	}
	return e.Genesis
}

// get is the hash Registry answers (zero while not read), a copy of the values (nil while no file is at hand) and
// whether the members were asked in vain.
func (h *GenesisHold) get() (hash [32]byte, values *cert.GenesisValues, tried bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.values != nil {
		out := *h.values
		values = &out
	}
	return h.hash, values, h.tried
}

// take keeps f's values if f is the genesis of the hash read from Registry.
func (h *GenesisHold) take(f cert.Fact, bridge [32]byte) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.hash == ([32]byte{}) || f.StructHash(bridge) != h.hash {
		return false
	}
	values, _, err := DecodeGenesis(f)
	if err != nil {
		return false
	}
	h.values = &values
	return true
}

// genesisValues is View.Genesis: the values of the genesis Registry holds, from a file whose hash is the one Registry
// answers: this relayer's own file, or one GenesisStep fetched from a member and keeps in the publish directory. nil
// while there is none; AlarmGenesisMissing stands then, once the members were asked.
func (e *Env) genesisValues(ctx context.Context) *cert.GenesisValues {
	h := e.genesisHold()
	hash, values, tried := h.get()
	if values != nil {
		return values
	}
	if e.Ten.Registry == nil {
		return nil
	}
	// a genesis never changes: its hash is read once
	if hash == ([32]byte{}) {
		got, has, err := e.Ten.Registry.Genesis(ctx)
		if err != nil || !has {
			if err != nil {
				e.log().Warn("genesis: getGenesis of Registry", "error", err)
			}
			return nil
		}
		h.mu.Lock()
		h.hash = got
		h.mu.Unlock()
	}
	if e.ownGenesis() {
		_, values, _ = h.get()
		return values
	}
	if tried {
		e.alarm(AlarmGenesisMissing, "critical", false, "details", "Registry holds a genesis and no file of it is "+
			"here or at a member: no BandDay and nothing of the rewards is signed. Copy a member's "+
			"certs/Genesis file into publish.dir")
	}
	return nil
}

// GenesisT0 is the time of the genesis Registry holds, outside a cycle; ok is false while its file is not at hand.
func (e *Env) GenesisT0(ctx context.Context) (int64, bool) {
	g := e.genesisValues(ctx)
	if g == nil || g.T0 > math.MaxInt64/2 {
		return 0, false
	}
	return int64(g.T0), true
}

// ownGenesis takes the genesis from what is here: the store of a relayer that signed it, else the file in the publish
// directory (its own, one fetched before, or one put there by hand).
func (e *Env) ownGenesis() bool {
	if f, _, ok, err := SignedGenesis(e.Store, e.bridge()); err == nil && ok && e.takeGenesis(f) {
		return true
	}
	if e.Pub != nil {
		if file, ok, err := e.Pub.GetCert(cert.Genesis, "0"); err == nil && ok && e.takeGenesisFile(file) {
			return true
		}
	}
	return false
}

// takeGenesis keeps f's values if f is the genesis Registry answers.
func (e *Env) takeGenesis(f cert.Fact) bool { return e.genesisHold().take(f, e.bridge()) }

func (e *Env) takeGenesisFile(file publish.CertFile) bool {
	f, err := cert.Parse(cert.Genesis, file.Fields, file.Payload)
	return err == nil && e.takeGenesis(f)
}

// fetchGenesis asks the members for the file of the genesis Registry holds, while it is not here: for a relayer that
// did not sign it (one that joined later, or a founder with a lost disk). All are asked at once, within peerWait. The
// file found is kept in the publish directory, as it was signed by the member that gave it: it is there at the next
// start, and is served on to those who come later, also when no founder is left.
func (e *Env) fetchGenesis(ctx context.Context) {
	h := e.genesisHold()
	now := e.View.NowMs
	h.mu.Lock()
	wait := h.values != nil || h.hash == ([32]byte{}) || h.triedMs != 0 && now-h.triedMs < genesisRetryMs
	if !wait && e.MemberURLs != nil && e.Peers != nil {
		h.triedMs = now
	}
	h.mu.Unlock()
	if wait || e.MemberURLs == nil || e.Peers == nil {
		return
	}
	found := func() {
		_, values, _ := h.get()
		e.View.Genesis = values
		h.mu.Lock()
		h.tried = false
		h.mu.Unlock()
	}
	if e.ownGenesis() {
		found()
		return
	}
	var urls []string
	byMember := e.MemberURLs()
	for _, m := range e.View.Copies[cert.TargetRegistry].Members {
		if url := byMember[m.Signer]; url != "" && m.Signer != e.Self.Signer {
			urls = append(urls, url)
		}
	}
	taken := false
	for _, file := range e.peerGenesis(ctx, urls) {
		if file == nil || !e.takeGenesisFile(*file) {
			continue
		}
		taken = true
		found() // the values are Registry's, whoever serves them
		// Kept only with the signature of the signer it names, which may be another than the member that serves it: a
		// file kept and served on. Any other would be this relayer's own file at its next start, under any name.
		if !e.signedAsNamed(*file) {
			continue
		}
		if e.Pub != nil {
			if err := e.Pub.PutCert(*file); err != nil {
				e.log().Warn("genesis: the file a member gave is not kept in publish.dir", "error", err)
			}
		}
		e.log().Info("genesis: its file was fetched from a member")
		return
	}
	if taken {
		return
	}
	h.mu.Lock()
	h.tried = true
	h.mu.Unlock()
	e.alarm(AlarmGenesisMissing, "critical", false, "details", "Registry holds a genesis and none of the members "+
		"asked gave its file: no BandDay and nothing of the rewards is signed", "asked", len(urls))
}

// signedAsNamed says that file's signature over its genesis is by the signer it names.
func (e *Env) signedAsNamed(file publish.CertFile) bool {
	f, err := cert.Parse(cert.Genesis, file.Fields, file.Payload)
	sig, hexErr := hexutil.Decode(file.Signature)
	if err != nil || hexErr != nil || len(sig) != 65 || !common.IsHexAddress(file.Signer) {
		return false
	}
	who, err := eip712.Recover(cert.Digest(e.Cfg.Polygon.ChainID, f, e.bridge(), vaultAddress(e)), [65]byte(sig))
	return err == nil && who == common.HexToAddress(file.Signer)
}

// peerGenesis asks every url at once; nil where there was no file in time.
func (e *Env) peerGenesis(ctx context.Context, urls []string) []*publish.CertFile {
	bounded, cancel := context.WithTimeout(ctx, peerWait)
	defer cancel()
	out := make([]*publish.CertFile, len(urls))
	var wg sync.WaitGroup
	for i, url := range urls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if file, err := e.Peers.Cert(bounded, url, cert.Genesis, "0"); err == nil {
				out[i] = &file
			}
		}()
	}
	wg.Wait()
	return out
}
