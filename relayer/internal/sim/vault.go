package sim

import (
	"bytes"
	"fmt"
	"math/big"
	"slices"
	"sort"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
)

// The vault (contracts/evm/src/UsdcVault.sol, spec 6). Time is the block time of the head Polygon block in seconds.
// The gas pool, the refunds and setSubmitter are in pause.go.

const (
	vaultDelayThreshold = 1_000_000_000 // 1,000 USDC
	vaultFounderCap     = 20_000_000_000
	vaultMaxCap         = 1_000_000_000_000
	vaultMaxCsPrice     = 1_000_000_000_000
	claimDelay          = 24 * 3600
	changeDelay         = 7 * 86400
	founderDelay        = 30 * 86400
	whitelistFallback   = 30 * 86400
	fullPauseSec        = 72 * 3600
	pauseCooldownSec    = 7 * 86400
	pauseBanSec         = 30 * 86400
	maxPauseDeadline    = 3600
	reserveScan         = 16
	migrationFallback   = 30 * 86400
)

type bucket struct{ hour, amount int64 }

type hourWindow [24]bucket

func (w *hourWindow) total(now int64) (sum int64) {
	h := now / 3600
	for _, b := range w {
		if b.hour <= h && b.hour+24 > h {
			sum += b.amount
		}
	}
	return sum
}

func (w *hourWindow) add(now, amount int64) {
	h := now / 3600
	b := &w[h%24]
	if b.hour != h {
		*b = bucket{hour: h}
	}
	b.amount += amount
}

type vaultState struct {
	signers                    []cert.Member // by signer
	signerNonce                uint64
	founders                   []common.Address
	foundersFrozen             bool
	foundersBelowTwoSince      int64
	whitelist, pendingList     []common.Address
	pendingListAt              int64
	nonces                     [9]uint64
	removals                   map[common.Address]int64
	nodeOf                     map[common.Address][32]byte
	nextDepositID              uint64
	userUsdc, cap, dailyCap    int64
	pendingCap, pendingDaily   int64
	pendingCapAt, pendingDayAt int64
	minDeposit                 int64
	withdrawOnly               bool
	blockedDepositID           uint64
	migrationTarget            common.Address
	migrationTime              int64

	paused             bool
	fullUntil          int64
	episode            uint64
	pausedInEpisode    map[[32]byte]uint64
	episodeNodeWallets [][32]byte
	pauseNonces        map[common.Address]uint64
	lastPauseBy        map[[32]byte]int64
	bannedUntil        map[[32]byte]int64

	pool, gasFee, poolTarget, maxPerTx, maxPerHour, refundHour, refunded int64
	submitterOf                                                          map[common.Address]common.Address

	claimed           map[uint64]bool
	window, undelayed hourWindow
	queue             []evm.QueuedClaim
	queueSigs         map[uint64][][65]byte
	queueHead         int
	// usdcRefuses: the token refuses every transfer of the vault; blacklisted: it refuses these recipients.
	usdcRefuses bool
	blacklisted map[common.Address]bool
}

type vaultDeposit struct {
	to       [32]byte
	amount   int64
	maxPrice uint64
	tx       common.Hash
}

type vaultEvent struct {
	block uint64
	ev    evm.ClaimEvent
}

type vaultModel struct {
	state    vaultState
	history  []vaultSnap
	deposits []vaultDeposit
	events   []vaultEvent
	paid     map[uint64]bool
	actions  []evm.ActionEvent // of the Gov-approved actions, in block order
}

type vaultSnap struct {
	block uint64
	state *vaultState
}

type vrevert struct{ name string }

func vthrow(name string) { panic(vrevert{name}) }

// vaultTx runs one vault transaction at the head block, atomically.
func (w *World) vaultTx(fn func(s *vaultState, now int64)) (err error) {
	v := &w.vault
	saved := clone(&v.state)
	logs, events, deposits := len(w.logs), len(v.events), len(v.deposits)
	paid := map[uint64]bool{}
	for k := range v.paid {
		paid[k] = true
	}
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		r, ok := p.(vrevert)
		if !ok {
			panic(p)
		}
		v.state, v.paid = *saved, paid
		w.logs, v.events, v.deposits = w.logs[:logs], v.events[:events], v.deposits[:deposits]
		w.lastRefusal = r.name
		err = fmt.Errorf("%w: %s", evm.ErrReverted, r.name)
	}()
	now := int64(w.polyTime(w.polyHead()))
	v.state.applyPending(now)
	fn(&v.state, now)
	w.snapVault()
	return nil
}

func (w *World) snapVault() {
	v := &w.vault
	n := w.polyHead()
	s := vaultSnap{n, clone(&v.state)}
	if k := len(v.history); k > 0 && v.history[k-1].block == n {
		v.history[k-1] = s
		return
	}
	v.history = append(v.history, s)
}

// at is the state at the end of block n.
func (v *vaultModel) at(n uint64) (*vaultState, error) {
	i := sort.Search(len(v.history), func(i int) bool { return v.history[i].block > n })
	if i == 0 {
		return nil, fmt.Errorf("sim: no vault at block %d", n)
	}
	return v.history[i-1].state, nil
}

func (s *vaultState) n() int { return len(s.signers) }

func (s *vaultState) threshold() int { return max(2, min(s.n()/2+1, 7)) }

func (s *vaultState) unpauseThreshold() int { return max(s.threshold(), (2*s.n()+2)/3) }

func (s *vaultState) member(a common.Address) int {
	return slices.IndexFunc(s.signers, func(m cert.Member) bool { return m.Signer == a })
}

func (s *vaultState) isFounder(a common.Address) bool { return slices.Contains(s.founders, a) }

func (s *vaultState) foundersInSet() (n int) {
	for _, f := range s.founders {
		if s.member(f) >= 0 {
			n++
		}
	}
	return n
}

func (s *vaultState) updateFounders(now int64) {
	if s.foundersInSet() < 2 {
		if s.foundersBelowTwoSince == 0 {
			s.foundersBelowTwoSince = now
		}
	} else {
		s.foundersBelowTwoSince = 0
	}
}

func (s *vaultState) effectiveCap() int64 {
	if s.foundersInSet() >= s.threshold() && s.cap > vaultFounderCap {
		return vaultFounderCap
	}
	return s.cap
}

func (s *vaultState) applyPending(now int64) {
	if s.pendingCapAt != 0 && now >= s.pendingCapAt {
		if s.pendingCap <= vaultMaxCap && !(s.foundersInSet() >= s.threshold() && s.pendingCap > vaultFounderCap) {
			s.cap = s.pendingCap
		}
		s.pendingCap, s.pendingCapAt = 0, 0
	}
	if s.pendingDayAt != 0 && now >= s.pendingDayAt {
		s.dailyCap = min(s.pendingDaily, s.cap/5)
		s.pendingDaily, s.pendingDayAt = 0, 0
	}
	if s.pendingListAt != 0 && now >= s.pendingListAt {
		s.whitelist, s.pendingList, s.pendingListAt = s.pendingList, nil, 0
	}
}

func (s *vaultState) useNonce(kind int, nonce uint64) {
	if nonce != s.nonces[kind]+1 {
		vthrow("BadNonce")
	}
	s.nonces[kind] = nonce
}

// verify is VaultSigLib.verify: at least required, at most the set, strictly ascending signers, all members.
func (w *World) verify(s *vaultState, m eip712.Message, sigs [][65]byte, required int) (whitelisted, founderSigs int) {
	if len(sigs) < required {
		vthrow("NotEnoughSignatures")
	}
	if len(sigs) > s.n() {
		vthrow("TooManySignatures")
	}
	digest := eip712.Digest(w.vaultDomain(), m)
	var prev common.Address
	for _, sig := range sigs {
		a, err := eip712.Recover(digest, sig)
		if err != nil {
			vthrow("BadSignature")
		}
		if bytes.Compare(a[:], prev[:]) <= 0 {
			vthrow("SignaturesNotSorted")
		}
		if s.member(a) < 0 {
			vthrow("NotSigner")
		}
		prev = a
		if slices.Contains(s.whitelist, a) {
			whitelisted++
		}
		if s.isFounder(a) {
			founderSigs++
		}
	}
	return whitelisted, founderSigs
}

func (w *World) vaultDomain() eip712.Domain {
	return eip712.VaultDomain(new(big.Int).SetUint64(w.chainID), w.vaultAddr)
}

// ---- deposit -------------------------------------------------------------------------------

func (w *World) deposit(to [32]byte, amount int64, maxPrice uint64, old bool) (id uint64, err error) {
	err = w.vaultTx(func(s *vaultState, now int64) {
		switch {
		case s.paused || s.withdrawOnly:
			vthrow("DepositsClosed")
		case s.n() < 3:
			vthrow("TooFewSigners")
		case amount <= 0:
			vthrow("BadAmount")
		case amount < s.minDeposit:
			vthrow("BelowMinDeposit")
		case to == [32]byte{}:
			vthrow("ZeroCreditsTo")
		case maxPrice > vaultMaxCsPrice && !old:
			vthrow("MaxPriceTooHigh")
		case s.userUsdc+amount > s.effectiveCap():
			vthrow("CapExceeded")
		}
		if s.pool < s.poolTarget {
			s.pool += s.gasFee // a depositor sends the current gas fee
		}
		id = s.nextDepositID
		s.nextDepositID++
		s.userUsdc += amount
		data := make([]byte, 96)
		big.NewInt(amount).FillBytes(data[:32])
		copy(data[32:64], to[:])
		new(big.Int).SetUint64(maxPrice).FillBytes(data[64:])
		var idWord common.Hash
		new(big.Int).SetUint64(id).FillBytes(idWord[:])
		tx := w.addLog([]common.Hash{evm.DepositTopic, idWord, common.BytesToHash(w.depositor.Bytes())}, data)
		w.vault.deposits = append(w.vault.deposits, vaultDeposit{to, amount, maxPrice, tx})
	})
	return id, err
}

// ---- claims --------------------------------------------------------------------------------

func (w *World) claim(c eip712.Claim, sigs [][65]byte) error {
	return w.vaultTx(func(s *vaultState, now int64) {
		if c.Amount == nil || !c.Amount.IsInt64() {
			vthrow("BadClaim")
		}
		amount := c.Amount.Int64()
		paused := s.paused
		if paused {
			if now < s.fullUntil {
				vthrow("FullyPaused")
			}
			if c.Kind != 0 || amount >= vaultDelayThreshold {
				vthrow("PausedClaimRefused")
			}
		}
		zero := common.Address{}
		bad := amount <= 0 || c.To == zero || c.To == w.vaultAddr
		if c.Kind == 0 {
			bad = bad || c.CreditsTo != [32]byte{} || c.Fallback != zero
		} else {
			bad = bad || c.Kind != 1 || c.CreditsTo == [32]byte{} || c.Fallback == zero || c.Fallback == w.vaultAddr
		}
		if bad {
			vthrow("BadClaim")
		}
		if s.claimed[c.WithdrawalID] {
			vthrow("AlreadyClaimed")
		}
		wl, _ := w.verify(s, c, sigs, s.threshold())
		var whitelisted int
		for _, a := range s.whitelist {
			if s.member(a) >= 0 {
				whitelisted++
			}
		}
		majority := whitelisted > 0 && wl >= whitelisted/2+1
		overUndelayed := !majority && s.undelayed.total(now)+amount > vaultDelayThreshold
		overCap := s.window.total(now)+amount+s.claimReserve(now, paused) > s.dailyCap
		if paused && (overUndelayed || overCap) {
			vthrow("PausedClaimRefused")
		}
		s.claimed[c.WithdrawalID] = true
		claim := c
		claim.Amount = new(big.Int).Set(c.Amount)
		event := evm.ClaimEvent{ID: c.WithdrawalID, Kind: c.Kind, Amount: claim.Amount, Claim: &claim,
			Sigs: slices.Clone(sigs)}
		if overUndelayed {
			w.enqueue(s, event, c, now, true)
			return
		}
		if !majority {
			s.undelayed.add(now, amount)
		}
		if overCap {
			w.enqueue(s, event, c, now, false)
			return
		}
		to := c.To
		if c.Kind == 1 && !(s.migrationTarget != zero && c.To == s.migrationTarget && now >= s.migrationTime) {
			to = c.Fallback
		}
		if amount > s.userUsdc {
			vthrow("InsufficientUserFunds")
		}
		// the token refuses the transfer of a direct claim: the whole call reverts
		if s.usdcRefuses || s.blacklisted[to] {
			vthrow("TransferFailed")
		}
		w.pay(s, event, to, now, amount)
	})
}

func (w *World) pay(s *vaultState, ev evm.ClaimEvent, to common.Address, now, amount int64) {
	s.userUsdc -= amount
	s.window.add(now, amount)
	ev.Paid = to
	ev.Queued = false
	ev.TxHash = w.addLog([]common.Hash{crypto.Keccak256Hash([]byte("Claimed"))}, nil)
	ev.Block = w.polyHead()
	w.vault.events = append(w.vault.events, vaultEvent{ev.Block, ev})
	w.vault.paid[ev.ID] = true
}

func (w *World) enqueue(s *vaultState, ev evm.ClaimEvent, c eip712.Claim, now int64, delayed bool) {
	unlock := now
	if delayed {
		unlock += claimDelay
	}
	index := uint64(len(s.queue))
	s.queue = append(s.queue, evm.QueuedClaim{Index: index, ID: c.WithdrawalID, Kind: c.Kind, Delayed: delayed,
		UnlockTime: uint64(unlock), FirstSeen: uint64(now), To: c.To, Fallback: c.Fallback,
		Amount: new(big.Int).Set(c.Amount), CreditsTo: c.CreditsTo})
	s.queueSigs[index] = ev.Sigs
	ev.Queued = true
	ev.TxHash = w.addLog([]common.Hash{crypto.Keccak256Hash([]byte("ClaimQueued"))}, nil)
	ev.Block = w.polyHead()
	w.vault.events = append(w.vault.events, vaultEvent{ev.Block, ev})
}

func (s *vaultState) reservedHead(now int64) int64 {
	for i := s.queueHead; i < min(s.queueHead+reserveScan, len(s.queue)); i++ {
		q := s.queue[i]
		if !q.Paid && int64(q.UnlockTime) <= now && q.Amount.Int64() <= s.userUsdc {
			return q.Amount.Int64()
		}
	}
	return 0
}

// claimReserve is what a direct claim must leave of the daily cap: the reserved head, and nothing while paused, when
// the queue cannot be paid and only small claims go on (D2, F1-2).
func (s *vaultState) claimReserve(now int64, paused bool) int64 {
	if paused {
		return 0
	}
	return s.reservedHead(now)
}

// ExecuteQueued pays up to count queued claims from the head, as the vault's executeQueued.
func (w *World) ExecuteQueued(count int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err := w.executeQueued(evm.QueueCall{Count: uint64(count)})
	return err
}

// executeQueued is executeQueuedFrom of the vault (executeQueued when the call is not by index): the paid entries are
// counted, a refused payout sets its entry aside, and a token that refuses every transfer reverts the call. The caller
// holds mu.
func (w *World) executeQueued(call evm.QueueCall) (paid uint64, err error) {
	err = w.vaultTx(func(s *vaultState, now int64) {
		paid = 0
		if s.paused {
			vthrow("VaultPaused")
		}
		head := s.queueHead
		from := head
		if call.ByIndex {
			from = int(call.From)
		}
		end := len(s.queue)
		if from < end && call.Count < uint64(end-from) {
			end = from + int(call.Count)
		}
		window, reserve, reservedAt := s.window.total(now), int64(0), -1
		for i := head; i < min(head+reserveScan, len(s.queue)); i++ {
			q := s.queue[i]
			if !q.Paid && int64(q.UnlockTime) <= now && q.Amount.Int64() <= s.userUsdc {
				reserve, reservedAt = q.Amount.Int64(), i
				break
			}
		}
		for i := from; i < end; i++ {
			if i == reservedAt {
				reserve = 0
			}
			q := s.queue[i]
			amount := q.Amount.Int64()
			aside := q.UnlockTime == evm.SetAside
			if q.Paid || amount > s.userUsdc {
				continue
			}
			if aside && i != from && i >= head || !aside && int64(q.UnlockTime) > now {
				continue
			}
			fits := window+amount+reserve <= s.dailyCap
			if amount > s.dailyCap {
				fits = window == 0 && reserve == 0
			}
			if !fits {
				if reserve == 0 && !aside {
					reserve = amount
				}
				continue
			}
			to := q.To
			if q.Kind == 1 && !(to == s.migrationTarget && now >= s.migrationTime &&
				now < int64(q.FirstSeen)+migrationFallback) {
				to = q.Fallback
			}
			if s.usdcRefuses || s.blacklisted[to] {
				if s.usdcRefuses {
					vthrow("TokenRefusesAll")
				}
				s.queue[i].UnlockTime = evm.SetAside
				continue
			}
			s.queue[i].Paid = true
			claim := q.Claim()
			w.pay(s, evm.ClaimEvent{ID: q.ID, Kind: q.Kind, Amount: claim.Amount, Claim: &claim,
				Sigs: s.queueSigs[q.Index]}, to, now, amount)
			window += amount
			paid++
		}
		if from <= head {
			h := head
			for h < end && (s.queue[h].Paid || s.queue[h].UnlockTime == evm.SetAside) {
				h++
			}
			s.queueHead = h
		}
	})
	return paid, err
}
