package sim

import (
	"fmt"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// heldView is shared/VaultView.java: the latest hour of the vault a contract accepted.
type heldView struct {
	held                                         bool
	hour                                         uint64
	userUsdc, cap, dailyCap                      int64
	nextDepositID, signerNonce, blockedDepositID uint64
	withdrawOnly                                 bool
	at                                           int64
}

// apply takes a VaultView certificate; false when its hour is not newer than the held one.
func (v *heldView) apply(f cert.Fact, copyNonce uint64, now int64) bool {
	h, cur := num(f, 0), uint64(now/hourMs)
	if h != cur && h+1 != cur {
		throw("time", "hour")
	}
	sn := num(f, 5)
	if sn > copyNonce || v.held && h > v.hour && sn < v.signerNonce {
		throw("mismatch", "signerNonce")
	}
	if v.held && h <= v.hour {
		return false
	}
	*v = heldView{held: true, hour: h, userUsdc: amt(f, 1), nextDepositID: num(f, 2), cap: amt(f, 3), dailyCap: amt(f, 4),
		signerNonce: sn, withdrawOnly: f.Fields[6] == "1", blockedDepositID: num(f, 7), at: now}
	return true
}

// relayVaultView is the VaultView branch of a relay: T of the copy.
func (b *base) relayVaultView(c *callCtx, f cert.Fact, sigs [][65]byte, excluded uint64, v *heldView) {
	need(b.verify(c, f, sigs, excluded), b.copy.th().T)
	if !v.apply(f, b.copy.nonce, c.now) {
		throw("done", "hour")
	}
}

func (v *heldView) done(key string) string {
	n, ok := keyNum(key)
	return yes(ok && v.held && n <= v.hour)
}

func (v *heldView) values() (cert.VaultValues, uint64, error) {
	if !v.held {
		return cert.VaultValues{}, 0, fmt.Errorf("%w: no vault view yet", contracts.ErrNoRecord)
	}
	return cert.VaultValues{UserUsdc: units.CsUSDC(v.userUsdc), Cap: units.CsUSDC(v.cap),
		DailyCap: units.CsUSDC(v.dailyCap), NextDepositID: v.nextDepositID, SignerNonce: v.signerNonce,
		BlockedDepositID: v.blockedDepositID, WithdrawOnly: v.withdrawOnly}, v.hour, nil
}
