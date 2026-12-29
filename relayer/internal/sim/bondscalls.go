package sim

import (
	"context"
	"fmt"
	"math"
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// The calls of Bonds by a relayer or anyone (spec 5.6.3, 5.6.4), and its view.

// csReturn is a canonical Credits address that is not zero, not Bonds' own and, once linked, no bridge contract.
func (m *bondsModel) csReturn(s string) [32]byte {
	k := decisionKey(s)
	bad := k == ([32]byte{})
	if m.linked {
		bad = bad || k == m.genesis.bridge
		for _, x := range m.genesis.contracts {
			bad = bad || x == k
		}
	}
	if bad {
		throw("address", "csReturn")
	}
	return k
}

func (m *bondsModel) gate(open, notBlocked bool) {
	if !m.linked && !open {
		throw("state", "closed")
	}
	if m.blocked && notBlocked {
		throw("blocked", "closed")
	}
}

// payBond is payable `bond`.
func (m *bondsModel) payBond(c *callCtx, u int64) {
	w := c.caller
	if m.bonds[w] != nil {
		throw("state", "bound")
	}
	old, had := m.deposits[w]
	if u < bondMinPayment || old.units+u > m.bondAmount {
		throw("bond", "payment")
	}
	if !had && len(m.deposits) >= maxDeposits {
		var pick *[32]byte
		for _, k := range sortedWords(m.deposits) {
			d := m.deposits[k]
			if c.now >= d.at+7*dayMs && m.bonds[k] == nil && (pick == nil || d.at < m.deposits[*pick].at) {
				pick = &k
			}
		}
		if pick == nil && u == m.bondAmount {
			// a whole bond paid at once displaces the smallest deposit below it, the lowest key among equals
			for _, k := range sortedWords(m.deposits) {
				d := m.deposits[k]
				if d.units < u && m.bonds[k] == nil && (pick == nil || d.units < m.deposits[*pick].units) {
					pick = &k
				}
			}
		}
		if pick == nil {
			throw("limit", "deposits")
		}
		c.emit(*pick, m.deposits[*pick].units)
		delete(m.deposits, *pick)
	}
	m.deposits[w] = deposit{old.units + u, c.now}
}

func (m *bondsModel) takeDeposit(w [32]byte) int64 {
	d, ok := m.deposits[w]
	if !ok {
		throw("bond", "no deposit")
	}
	delete(m.deposits, w)
	return d.units
}

// idle is the idle bond a bindBond on a full table evicts.
func (m *bondsModel) idle(now int64) (pick *bond) {
	for _, k := range sortedWords(m.bonds) {
		b := m.bonds[k]
		var free bool
		if b.locked {
			free = (b.status == rsRejected || b.status == rsCancelled) && now >= b.statusAt+applicantMs ||
				now >= b.lockedAt+valveMs
		} else {
			free = now >= b.boundAt+applicantMs
		}
		if !b.listed && b.slashID < 0 && free && (pick == nil || b.boundAt < pick.boundAt) {
			pick = b
		}
	}
	return pick
}

// bind is bindBond's record.
func (m *bondsModel) bind(node [32]byte, evm, signer common.Address, ret [32]byte, nonce uint64, now int64, ev *bond) {
	if m.bonds[node] != nil || nonce < m.nextNonce(node) || m.keys[signer] != nil {
		throw("state", "bind")
	}
	if d, ok := m.deposits[node]; !ok || d.units != m.bondAmount {
		throw("bond", "deposit")
	}
	if len(m.bonds) >= maxBonds && ev == nil {
		throw("limit", "bonds")
	}
	if len(m.keys) >= maxKeys {
		throw("limit", "keys")
	}
	m.walletRoom(node)
	if ev != nil {
		m.drop(ev)
	}
	w := m.wallet(node)
	b := &bond{node: node, evm: evm, ret: ret, signer: signer, bindNonce: nonce, startNonce: nonce, keyNonce: nonce,
		retNonce: nonce, boundAt: now, life: w.lives, status: -1, exitNonce: -1, clearedExit: -1, slashID: -1}
	w.lives++
	m.addKey(b, signer, now, true)
	b.cs = m.takeDeposit(node)
	m.seen(node, nonce)
	m.bonds[node] = b
}

// drop removes a bond record; one never listed and never slashed frees the keys of its life. A wallet row left with
// no key, lock or slash keeps a status alone: it goes when that is not above statusFloor, else it becomes evictable.
func (m *bondsModel) drop(b *bond) {
	delete(m.bonds, b.node)
	if b.listed || b.slashID >= 0 {
		return
	}
	kept := false
	for a, k := range m.keys {
		if k.node != b.node {
			continue
		}
		if k.life == b.life {
			delete(m.keys, a)
		} else {
			kept = true
		}
	}
	if w := m.wallets[b.node]; !kept && !b.locked && w != nil && !w.slashed {
		if w.statusSeq <= m.statusFloor {
			delete(m.wallets, b.node)
		} else {
			w.nextNonce, w.lives = 0, 0
		}
	}
}

func (m *bondsModel) verifyBind(c *callCtx, node [32]byte, evm, signer common.Address, ret [32]byte, nonce uint64,
	walletSig [65]byte, signerSig []byte) {
	id := new(big.Int).SetUint64(c.w.chainID)
	d := eip712.Digest(eip712.BindDomain(id), eip712.Bind{NodeWallet: node, EvmWallet: evm, EvmSigner: signer,
		CsReturn: ret, ChainID: id, CreditsContract: c.w.bridge, Nonce: nonce})
	if a, err := eip712.Recover(d, walletSig); err != nil || a != evm {
		throw("signature", "bind")
	}
	if signerSig == nil {
		return
	}
	if len(signerSig) != 65 {
		throw("signature", "bind")
	}
	if a, err := eip712.Recover(d, [65]byte(signerSig)); err != nil || a != signer {
		throw("signature", "bind")
	}
}

func (m *bondsModel) update(c *callCtx, b *bond, signer common.Address, ret [32]byte, nonce uint64, own bool) {
	if nonce < b.startNonce {
		throw("state", "nonce")
	}
	changed := false
	k := m.keys[signer]
	switch {
	case k == nil:
		if b.keys >= maxKeysPerBond || len(m.keys) >= maxKeys {
			throw("limit", "keys")
		}
		current := nonce > b.keyNonce
		if current {
			m.keys[b.signer].until = c.now
		}
		m.addKey(b, signer, c.now, current)
		if current {
			b.signer, b.keyNonce = signer, nonce
		}
		changed = true
	case k.node != b.node || k.life != b.life:
		throw("state", "key bound")
	}
	if own && nonce > b.retNonce {
		b.ret, b.retNonce = ret, nonce
		changed = true
	}
	if !changed {
		throw("done", "bind")
	}
	b.bindNonce = max(b.bindNonce, nonce)
	m.seen(b.node, nonce)
}

func (m *bondsModel) lockBond(c *callCtx) {
	b := m.bonds[c.caller]
	if b == nil || b.locked || !b.held() {
		throw("state", "lock")
	}
	b.locked, b.lockedAt = true, c.now
}

func (m *bondsModel) leaveBond(c *callCtx, node [32]byte, nonce uint64, sig [65]byte) {
	b := m.bonds[node]
	if b == nil {
		throw("state", "no bond")
	}
	if b.leftAt > 0 {
		throw("done", "leaving")
	}
	if nonce < m.nextNonce(node) {
		throw("state", "nonce")
	}
	id := new(big.Int).SetUint64(c.w.chainID)
	d := eip712.Digest(eip712.BindDomain(id), eip712.Leave{NodeWallet: node, ChainID: id, CreditsContract: c.w.bridge,
		Nonce: nonce})
	if a, err := eip712.Recover(d, sig); err != nil || a != b.evm {
		throw("signature", "leave")
	}
	m.seen(node, nonce)
	b.leftAt = c.now
}

func (m *bondsModel) withdrawBond(c *callCtx) {
	b := m.bonds[c.caller]
	if b == nil || !b.held() {
		throw("state", "no bond")
	}
	if m.linked && b.locked && !m.released {
		if m.holdsBond(c.caller) {
			throw("blocked", "end of life")
		}
		if !b.everMember {
			if !((b.status == rsRejected || b.status == rsCancelled) && c.now >= b.statusAt+applicantMs ||
				c.now >= b.lockedAt+valveMs || b.leftAt > 0 && c.now >= b.leftAt+exitMs) {
				throw("time", "bond")
			}
		} else {
			if b.leftAt == 0 || b.member {
				throw("state", "member")
			}
			if c.now < b.exitAt+exitMs || b.removedAt == 0 || c.now < b.removedAt+exitMs {
				throw("time", "bond")
			}
			if b.clearedExit != b.exitNonce {
				throw("state", "no BondClear")
			}
		}
	}
	m.drop(b)
	m.withdrawn[b.node] = true
	c.emit(b.ret, b.cs)
}

func (m *bondsModel) releaseExcess(c *callCtx, node [32]byte) int64 {
	b := m.bonds[node]
	if b == nil || !b.held() || b.excessAt == 0 || b.cs <= m.bondAmount {
		throw("state", "excess")
	}
	if c.now < b.excessAt {
		throw("time", "excess")
	}
	if m.holdsBond(node) {
		throw("blocked", "end of life")
	}
	u := b.cs - m.bondAmount
	b.cs, b.excessAt = m.bondAmount, 0
	c.emit(b.ret, u)
	return u
}

func (m *bondsModel) slashUnbound(c *callCtx, node [32]byte) uint64 {
	b := m.bonds[node]
	if b == nil || !b.locked {
		throw("state", "inert")
	}
	if len(m.keys) >= maxKeys {
		throw("limit", "keys")
	}
	if !b.held() || !b.member || m.current(*b.setKey) == b {
		throw("state", "bound")
	}
	if c.now < b.setKeyAt+applicantMs {
		throw("time", "unbound")
	}
	return m.slashBond(c, b, *b.setKey, c.caller, -1)
}

func (m *bondsModel) appeal(c *callCtx, id uint64, evidence [32]byte) {
	if evidence == ([32]byte{}) {
		throw("mismatch", "evidence")
	}
	s := m.slash(id)
	if s == nil || s.node != c.caller || s.left == 0 {
		throw("state", "appeal")
	}
	if s.appealAt != 0 {
		throw("done", "appeal")
	}
	if c.now >= s.at+appealMs {
		throw("time", "appeal")
	}
	s.appealAt, s.evidence = c.now, evidence
}

func (m *bondsModel) returnSlash(c *callCtx, id uint64) {
	s := m.slash(id)
	if s == nil || !s.appealed() || s.left == 0 {
		throw("state", "return")
	}
	if c.now < s.appealAt+returnMs {
		throw("time", "return")
	}
	to := m.bonds[s.node].ret
	u := s.left
	s.returned = true
	m.lower(s, u)
	c.emit(to, u)
}

func (m *bondsModel) payReserve(c *callCtx, pid uint64, index int) {
	l := m.payouts[pid]
	if l == nil || index < 0 || index >= len(l.entries) || l.entries[index].paid {
		throw("state", "payout")
	}
	e := &l.entries[index]
	s := m.slash(l.slashID)
	to, u := e.to, int64(0)
	switch {
	case l.kind == payReimburse:
		if e.units > m.free() {
			throw("state", "reserve") // paid in full or not at all (I-3)
		}
		u = e.units
		m.spend(u)
	case s == nil:
	case l.kind == payReturn:
		u = s.left - s.unpaid()
		if u > 0 {
			to = m.bonds[s.node].ret
		}
		m.lower(s, u)
	default:
		if s.appealed() {
			throw("state", "appeal")
		}
		u = s.unpaid()
		s.paid = true
		m.lower(s, u)
	}
	e.paid = true
	all := true
	for _, x := range l.entries {
		all = all && x.paid
	}
	if all {
		delete(m.payouts, pid)
	}
	c.emit(to, u)
}

// ---- view ----------------------------------------------------------------------------------

type bondsView struct{ contractView }

var _ contracts.Bonds = (*bondsView)(nil)

// Bonds is CsUsdcBonds as identity i calls it; its node wallet is the caller.
func (w *World) Bonds(i int) contracts.Bonds { return &bondsView{contractView{w, i, cert.TargetBonds}} }

func (v *bondsView) read(fn func(m *bondsModel)) {
	defer v.lock()()
	fn(v.w.bonds())
}

func (v *bondsView) Bond(_ context.Context, node [32]byte) (out contracts.Bond, ok bool, err error) {
	v.read(func(m *bondsModel) {
		b := m.bonds[node]
		if ok = b != nil; !ok {
			return
		}
		out = contracts.Bond{NodeWallet: node, EvmWallet: b.evm, CsReturn: b.ret, BindNonce: b.bindNonce,
			BondCS: units.CS(b.cs), Status: int64(b.status), StatusSeq: m.statusSeq(node), Locked: b.locked,
			ExitNonce: b.exitNonce, ExitAtMs: b.exitAt, RemovedFromVaultAt: b.removedAt, ClearedExitNonce: b.clearedExit,
			ExcessReleaseAtMs: b.excessAt, SlashID: b.slashID}
	})
	return out, ok, nil
}

func (v *bondsView) Key(_ context.Context, signer common.Address) (out contracts.KeyRec, ok bool, err error) {
	v.read(func(m *bondsModel) {
		if k := m.keys[signer]; k != nil {
			out, ok = contracts.KeyRec{NodeWallet: k.node, From: k.from, Until: k.until, LifeIndex: k.life}, true
		}
	})
	return out, ok, nil
}

func (v *bondsView) Slash(_ context.Context, id uint64) (out contracts.SlashRec, ok bool, err error) {
	v.read(func(m *bondsModel) {
		s := m.slash(id)
		if ok = s != nil; !ok {
			return
		}
		out = contracts.SlashRec{SlashID: id, NodeWallet: s.node, Signer: s.signer, SlashedAt: uint64(s.at),
			Prover: s.prover, ReserveCS: units.CS(s.cs), ReserveLeft: units.CS(s.left), ProverShare: units.CS(s.share()),
			ProverPaid: s.paid, FalseID: s.falseID, AppealAt: s.appealAt, EvidenceHash: s.evidence, Upheld: s.upheld}
	})
	return out, ok, nil
}

func (v *bondsView) Reserve(context.Context) (out contracts.ReserveState, err error) {
	v.read(func(m *bondsModel) {
		out = contracts.ReserveState{Total: units.CS(m.total), UnpaidProverShares: units.CS(m.unpaidShares())}
		for _, id := range sortedIDs(m.payouts) {
			p := contracts.ReservePayout{ProposalID: id, Entries: uint64(len(m.payouts[id].entries))}
			for _, e := range m.payouts[id].entries {
				p.Paid += uint64(boolInt(e.paid))
			}
			out.Payouts = append(out.Payouts, p)
		}
	})
	return out, nil
}

func (v *bondsView) VaultView(context.Context) (out cert.VaultValues, hour uint64, err error) {
	v.read(func(m *bondsModel) { out, hour, err = m.view.values() })
	return out, hour, err
}

func (v *bondsView) Health(context.Context) (out contracts.BondsHealth, err error) {
	v.read(func(m *bondsModel) {
		if m.linked {
			out = contracts.BondsHealth{Unbonded: m.unbonded(false), UnboundKeys: m.unbonded(true)}
		}
	})
	return out, nil
}

func (v *bondsView) KeyTable(context.Context) (used, bound uint64, err error) {
	v.read(func(m *bondsModel) { used, bound = uint64(len(m.keys)), maxKeys })
	return used, bound, nil
}

// call runs one state-changing method of Bonds, after its gate.
func (v *bondsView) call(method string, params []*general.Variant, open, notBlocked bool,
	fn func(c *callCtx, m *bondsModel)) error {
	defer v.lock()()
	return v.send(method, params, func(c *callCtx, x model) {
		x.begin(c)
		m := x.(*bondsModel)
		m.gate(open, notBlocked)
		fn(c, m)
	})
}

func (v *bondsView) PayBond(_ context.Context, amount units.CS) error {
	if amount <= 0 {
		return fmt.Errorf("sim: payment of %s CS", amount)
	}
	defer v.lock()()
	defer v.w.live(v.i)()
	return v.w.exec(cert.TargetBonds, v.me(), txInfo{amount: int64(amount), data: []byte("bond")},
		func(c *callCtx, x model) {
			x.begin(c)
			m := x.(*bondsModel)
			m.gate(true, true)
			m.payBond(c, int64(amount))
		})
}

func bindParams(a contracts.BindArgs, withWallet bool) []*general.Variant {
	p := []*general.Variant{credits.VString(b58(a.NodeWallet))}
	if withWallet {
		p = append(p, credits.VString(hexAddrText(a.EvmWallet)))
	}
	n, _ := longArg(a.Nonce)
	sig := ""
	if len(a.SignerSig) > 0 {
		sig = fmt.Sprintf("0x%x", a.SignerSig)
	}
	return append(p, credits.VString(hexAddrText(a.EvmSigner)), credits.VString(b58(a.CsReturn)), n,
		credits.VString(fmt.Sprintf("0x%x", a.WalletSig[:])), credits.VString(sig))
}

func hexAddrText(a common.Address) string { return fmt.Sprintf("0x%x", a[:]) }

func (v *bondsView) BindBond(_ context.Context, a contracts.BindArgs) error {
	if _, err := longArg(a.Nonce); err != nil {
		return err
	}
	return v.call("bindBond", bindParams(a, true), true, true, func(c *callCtx, m *bondsModel) {
		if a.NodeWallet != c.caller {
			throw("state", "not the node wallet")
		}
		ret := m.csReturn(b58(a.CsReturn))
		sig := a.SignerSig
		if sig == nil {
			sig = []byte{}
		}
		m.verifyBind(c, a.NodeWallet, a.EvmWallet, a.EvmSigner, ret, a.Nonce, a.WalletSig, sig)
		var ev *bond
		if len(m.bonds) >= maxBonds {
			ev = m.idle(c.now)
		}
		m.bind(a.NodeWallet, a.EvmWallet, a.EvmSigner, ret, a.Nonce, c.now, ev)
		if m.linked {
			m.track(int64(m.copy.nonce), c.now)
		}
		if ev != nil {
			c.emit(ev.node, ev.cs)
		}
	})
}

func (v *bondsView) BindUpdate(_ context.Context, a contracts.BindArgs) error {
	if _, err := longArg(a.Nonce); err != nil {
		return err
	}
	return v.call("bindUpdate", bindParams(a, false), true, false, func(c *callCtx, m *bondsModel) {
		b := m.bonds[a.NodeWallet]
		if b == nil {
			throw("state", "no bond")
		}
		ret := m.csReturn(b58(a.CsReturn))
		own, walletOnly := a.NodeWallet == c.caller, len(a.SignerSig) == 0
		if !own && walletOnly {
			throw("state", "not the node wallet")
		}
		if walletOnly && a.EvmSigner != b.signer {
			throw("signature", "signerSig")
		}
		var sig []byte
		if !walletOnly {
			sig = a.SignerSig
		}
		m.verifyBind(c, b.node, b.evm, a.EvmSigner, ret, a.Nonce, a.WalletSig, sig)
		m.update(c, b, a.EvmSigner, ret, a.Nonce, own)
		if m.linked {
			m.track(int64(m.copy.nonce), c.now)
		}
	})
}

func (v *bondsView) LockBond(context.Context) error {
	return v.call("lockBond", nil, false, false, func(c *callCtx, m *bondsModel) { m.lockBond(c) })
}

func (v *bondsView) LeaveBond(_ context.Context, node [32]byte, nonce uint64, sig [65]byte) error {
	n, err := longArg(nonce)
	if err != nil {
		return err
	}
	params := []*general.Variant{credits.VString(b58(node)), n, credits.VString(fmt.Sprintf("0x%x", sig[:]))}
	return v.call("leaveBond", params, false, false, func(c *callCtx, m *bondsModel) { m.leaveBond(c, node, nonce, sig) })
}

func (v *bondsView) WithdrawBondDeposit(context.Context) error {
	return v.call("withdrawBondDeposit", nil, true, false, func(c *callCtx, m *bondsModel) {
		c.emit(c.caller, m.takeDeposit(c.caller))
	})
}

func (v *bondsView) WithdrawBond(context.Context) error {
	return v.call("withdrawBond", nil, true, false, func(c *callCtx, m *bondsModel) { m.withdrawBond(c) })
}

func (v *bondsView) ReleaseExcessBond(_ context.Context, node [32]byte) error {
	return v.call("releaseExcessBond", []*general.Variant{credits.VString(b58(node))}, false, false,
		func(c *callCtx, m *bondsModel) { m.releaseExcess(c, node) })
}

func (v *bondsView) SlashUnbound(_ context.Context, node [32]byte) (id uint64, err error) {
	err = v.call("slashUnbound", []*general.Variant{credits.VString(b58(node))}, false, false,
		func(c *callCtx, m *bondsModel) { id = m.slashUnbound(c, node) })
	if err != nil {
		return 0, err
	}
	return id, nil
}

func (v *bondsView) PayReserve(_ context.Context, pid uint64, index int) error {
	p, err := longArg(pid)
	if err != nil {
		return err
	}
	if index < 0 || index > math.MaxInt32 {
		return fmt.Errorf("sim: entry %d", index)
	}
	return v.call("payReserve", []*general.Variant{p, credits.VInt(int32(index))}, false, false,
		func(c *callCtx, m *bondsModel) { m.payReserve(c, pid, index) })
}

func (v *bondsView) Appeal(_ context.Context, id uint64, evidence [32]byte) error {
	p, err := longArg(id)
	if err != nil {
		return err
	}
	return v.call("appeal", []*general.Variant{p, credits.VString(hexWord(evidence))}, false, false,
		func(c *callCtx, m *bondsModel) { m.appeal(c, id, evidence) })
}

func (v *bondsView) ReturnSlash(_ context.Context, id uint64) error {
	p, err := longArg(id)
	if err != nil {
		return err
	}
	return v.call("returnSlash", []*general.Variant{p}, false, false,
		func(c *callCtx, m *bondsModel) { m.returnSlash(c, id) })
}

func (v *bondsView) WalletRows(context.Context) (used, bound uint64, err error) {
	v.read(func(m *bondsModel) { used = uint64(len(m.wallets)) })
	return used, maxWallets, nil
}
