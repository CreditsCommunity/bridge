package sim

import (
	"bytes"
	"fmt"
	"math/big"
	"slices"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
)

// The signed messages of the vault: signer sets, pauses, caps, block, migration, founders and the whitelist.

// ---- signed updates ------------------------------------------------------------------------

// update applies a signed message of the vault.
func (w *World) update(u evm.SignedUpdate) error {
	if len(u.Sigs) == 0 || len(u.Sigs) > 64 {
		return fmt.Errorf("%w: %d signatures", evm.ErrBadUpdate, len(u.Sigs))
	}
	switch m := u.Message.(type) {
	case eip712.Claim:
		if u.Kind == "claim" {
			return w.claim(m, u.Sigs)
		}
	case eip712.SignerSet:
		if u.Kind == "signerset" {
			return w.vaultTx(func(s *vaultState, now int64) { w.updateSigners(s, now, m, u.Sigs) })
		}
	case eip712.Pause:
		if u.Kind == "pause" {
			if len(u.Sigs) != 1 {
				return fmt.Errorf("%w: pause takes exactly one signature", evm.ErrBadUpdate)
			}
			return w.vaultTx(func(s *vaultState, now int64) { w.pause(s, now, m, u.Sigs[0]) })
		}
	case eip712.Unpause:
		if u.Kind == "unpause" {
			return w.vaultTx(func(s *vaultState, now int64) { w.unpause(s, now, m, u.Sigs) })
		}
	case eip712.Block:
		if u.Kind == "block" {
			return w.vaultTx(func(s *vaultState, _ int64) {
				if s.withdrawOnly {
					vthrow("AlreadyBlocked")
				}
				s.useNonce(4, m.Nonce)
				w.verify(s, m, u.Sigs, s.threshold())
				s.withdrawOnly, s.blockedDepositID = true, s.nextDepositID
			})
		}
	case eip712.Migration:
		if u.Kind == "migration" {
			return w.vaultTx(func(s *vaultState, now int64) {
				if !s.withdrawOnly {
					vthrow("NotWithdrawOnly")
				}
				s.useNonce(5, m.Nonce)
				if m.Target == (common.Address{}) || w.noCode[m.Target] || m.Target == w.vaultAddr {
					vthrow("BadMigrationTarget")
				}
				w.verify(s, m, u.Sigs, s.threshold())
				s.migrationTarget, s.migrationTime = m.Target, now+changeDelay
				w.applied("migration", now, eip712.Migration{Target: m.Target})
			})
		}
	case eip712.Cap:
		if u.Kind == "cap" {
			return w.vaultTx(func(s *vaultState, now int64) { w.setCap(s, now, m, u.Sigs) })
		}
	case eip712.Whitelist:
		if u.Kind == "whitelist" {
			return w.vaultTx(func(s *vaultState, now int64) { w.setWhitelist(s, now, m, u.Sigs) })
		}
	case eip712.FounderRemoval:
		if u.Kind == "founderremoval" {
			return w.vaultTx(func(s *vaultState, now int64) {
				s.useNonce(0, m.Nonce)
				if !s.isFounder(m.Founder) {
					vthrow("NotFounder")
				}
				if len(u.Sigs) == 1 {
					a, err := eip712.Recover(eip712.Digest(w.vaultDomain(), m), u.Sigs[0])
					if err == nil && a == m.Founder {
						w.verify(s, m, u.Sigs, 1)
						s.removeFounder(m.Founder, now)
						return
					}
				}
				w.verify(s, m, u.Sigs, s.threshold())
				s.removals[m.Founder] = now + founderDelay
			})
		}
	case eip712.FounderRemovalCancel:
		if u.Kind == "founderremovalcancel" {
			return w.vaultTx(func(s *vaultState, _ int64) {
				s.useNonce(8, m.Nonce)
				if s.removals[m.Founder] == 0 {
					vthrow("RemovalNotPending")
				}
				required := s.foundersInSet()/2 + 1
				if _, founders := w.verify(s, m, u.Sigs, required); founders < required {
					vthrow("NotEnoughSignatures")
				}
				delete(s.removals, m.Founder)
			})
		}
	case eip712.GasParams:
		if u.Kind == "gasparams" {
			return w.vaultTx(func(s *vaultState, now int64) {
				s.useNonce(6, m.Nonce)
				w.verify(s, m, u.Sigs, s.threshold())
				s.setGas(m)
				event := m
				event.Nonce = 0
				w.applied("gasparams", now, event)
			})
		}
	case eip712.MinDeposit:
		if u.Kind == "mindeposit" {
			return w.vaultTx(func(s *vaultState, now int64) {
				s.useNonce(7, m.Nonce)
				if m.Amount == nil || !m.Amount.IsInt64() || m.Amount.Int64() < 1_000_000 ||
					m.Amount.Int64() > 1_000_000_000 {
					vthrow("BadAmount")
				}
				w.verify(s, m, u.Sigs, s.threshold())
				s.minDeposit = m.Amount.Int64()
				w.applied("mindeposit", now, eip712.MinDeposit{Amount: m.Amount})
			})
		}
	}
	return fmt.Errorf("%w: message does not fit kind %q", evm.ErrBadUpdate, u.Kind)
}

// setGas applies signed gas parameters within the hard caps (D13).
func (s *vaultState) setGas(m eip712.GasParams) {
	gwei := func(v *big.Int, capWei string) int64 {
		top, _ := new(big.Int).SetString(capWei, 10)
		if v == nil || v.Sign() < 0 || v.Cmp(top) > 0 {
			vthrow("GasParamAboveCap")
		}
		return new(big.Int).Div(v, big.NewInt(1_000_000_000)).Int64()
	}
	fee := gwei(m.GasFee, "100000000000000000")
	target := gwei(m.GasPoolTarget, "500000000000000000000")
	perTx := gwei(m.MaxRefundPerTx, "5000000000000000000")
	gwei(m.MaxRefundGasPrice, "5000000000000")
	s.gasFee, s.poolTarget, s.maxPerTx = fee, target, perTx
	s.maxPerHour = gwei(m.MaxRefundPerHour, "25000000000000000000")
}

func (s *vaultState) removeFounder(a common.Address, now int64) {
	s.founders = slices.DeleteFunc(s.founders, func(f common.Address) bool { return f == a })
	delete(s.removals, a)
	s.updateFounders(now)
}

// FinalizeFounderRemoval applies a matured founder removal.
func (w *World) FinalizeFounderRemoval(a common.Address) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.vaultTx(func(s *vaultState, now int64) {
		at := s.removals[a]
		if at == 0 {
			vthrow("RemovalNotPending")
		}
		if now < at {
			vthrow("RemovalNotMature")
		}
		s.removeFounder(a, now)
	})
}

func (w *World) updateSigners(s *vaultState, now int64, m eip712.SignerSet, sigs [][65]byte) {
	if m.Nonce != s.signerNonce+1 {
		vthrow("BadNonce")
	}
	n := len(m.Signers)
	if n < 2 || n > 64 || len(m.NodeWallets) != n || len(m.EvmWallets) != n {
		vthrow("BadSignerSet")
	}
	for i, k := range m.Signers {
		if k == (common.Address{}) || m.NodeWallets[i] == [32]byte{} || m.EvmWallets[i] == (common.Address{}) ||
			i > 0 && bytes.Compare(k[:], m.Signers[i-1][:]) <= 0 || slices.Contains(m.NodeWallets[:i], m.NodeWallets[i]) {
			vthrow("BadSignerSet")
		}
		if bound, ok := s.nodeOf[k]; ok && bound != m.NodeWallets[i] {
			vthrow("KeyBoundElsewhere")
		}
	}
	if len(m.FoundersToAdd) > 0 && s.foundersFrozen {
		vthrow("FoundersFrozen")
	}
	for _, f := range m.FoundersToAdd {
		if !slices.Contains(m.Signers, f) {
			vthrow("FounderNotInSet")
		}
	}
	w.verify(s, m, sigs, s.n()/2+1) // a majority, not T (C-3)
	s.signers = nil
	for i, k := range m.Signers {
		s.signers = append(s.signers, cert.Member{Signer: k, NodeWallet: m.NodeWallets[i], EvmWallet: m.EvmWallets[i]})
		s.nodeOf[k] = m.NodeWallets[i]
	}
	for _, f := range m.FoundersToAdd {
		if !s.isFounder(f) {
			s.founders = append(s.founders, f)
		}
	}
	s.foundersFrozen = s.foundersFrozen || m.FreezeFounders
	s.signerNonce = m.Nonce
	s.updateFounders(now)
}

func (w *World) pause(s *vaultState, now int64, m eip712.Pause, sig [65]byte) {
	d := int64(m.Deadline)
	if d < now || d > now+maxPauseDeadline {
		vthrow("PauseDeadline")
	}
	signer, err := eip712.Recover(eip712.Digest(w.vaultDomain(), m), sig)
	if err != nil {
		vthrow("BadSignature")
	}
	i := s.member(signer)
	if i < 0 {
		vthrow("NotSigner")
	}
	node := s.signers[i].NodeWallet
	if m.Nonce != s.pauseNonces[signer]+1 {
		vthrow("BadNonce")
	}
	open := s.paused
	if open && s.pausedInEpisode[node] == s.episode {
		vthrow("AlreadyPausedInEpisode")
	}
	last := s.lastPauseBy[node]
	if last != 0 && now < last+pauseCooldownSec || now < s.bannedUntil[node] {
		vthrow("PauseCooldown")
	}
	s.pauseNonces[signer], s.lastPauseBy[node] = m.Nonce, now
	if !open {
		s.episode++
		s.paused = true
	} else {
		s.fullUntil = now + fullPauseSec
	}
	s.pausedInEpisode[node] = s.episode
	s.episodeNodeWallets = append(s.episodeNodeWallets, node)
}

func (w *World) unpause(s *vaultState, now int64, m eip712.Unpause, sigs [][65]byte) {
	if !s.paused {
		vthrow("NotPaused")
	}
	s.useNonce(3, m.Nonce)
	w.verify(s, m, sigs, s.unpauseThreshold())
	if m.Unfounded {
		for _, node := range s.episodeNodeWallets {
			s.bannedUntil[node] = now + pauseBanSec
		}
	}
	s.paused, s.fullUntil, s.episodeNodeWallets = false, 0, nil
}

func (w *World) setCap(s *vaultState, now int64, m eip712.Cap, sigs [][65]byte) {
	s.useNonce(2, m.Nonce)
	w.verify(s, m, sigs, s.threshold())
	if m.Cap == nil || m.DailyCap == nil || !m.Cap.IsInt64() || !m.DailyCap.IsInt64() {
		vthrow("CapRule")
	}
	c, d := m.Cap.Int64(), m.DailyCap.Int64()
	if c <= 0 || d <= 0 || d > c/5 || c > vaultMaxCap || s.foundersInSet() >= s.threshold() && c > vaultFounderCap ||
		c > 2*s.cap || d > 2*s.dailyCap {
		vthrow("CapRule")
	}
	w.applied("cap", now, eip712.Cap{Cap: m.Cap, DailyCap: m.DailyCap})
	s.pendingCap, s.pendingCapAt, s.pendingDaily, s.pendingDayAt = 0, 0, 0, 0
	if c > s.cap {
		s.pendingCap, s.pendingCapAt = c, now+changeDelay
	} else {
		s.cap = c
	}
	if d > s.dailyCap {
		s.pendingDaily, s.pendingDayAt = d, now+changeDelay
	} else {
		s.dailyCap = d
	}
}

func (w *World) setWhitelist(s *vaultState, now int64, m eip712.Whitelist, sigs [][65]byte) {
	s.useNonce(1, m.Nonce)
	if len(m.Whitelist) > 64 {
		vthrow("BadWhitelist")
	}
	var prev common.Address
	for _, a := range m.Whitelist {
		if bytes.Compare(a[:], prev[:]) <= 0 {
			vthrow("BadWhitelist")
		}
		prev = a
	}
	if since := s.foundersBelowTwoSince; since != 0 && now >= since+whitelistFallback {
		w.verify(s, m, sigs, s.n()/2+1)
		s.pendingList, s.pendingListAt = slices.Clone(m.Whitelist), now+changeDelay
		return
	}
	required := s.foundersInSet()/2 + 1
	if _, founders := w.verify(s, m, sigs, required); founders < required {
		vthrow("NotEnoughSignatures")
	}
	s.pendingList, s.pendingListAt = nil, 0
	s.whitelist = slices.Clone(m.Whitelist)
}
