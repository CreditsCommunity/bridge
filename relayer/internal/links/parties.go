package links

import (
	"fmt"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// live is a record whose relayer is or may become one: its delegations and wallets are of another relayer.
func live(status uint8) bool {
	switch status {
	case contracts.RelayerApplied, contracts.RelayerActive, contracts.RelayerInactive, contracts.RelayerExiting:
		return true
	}
	return false
}

// Select takes from Registry's list the subject, by id or else by node wallet, with its record when it has one, and
// the others.
func Select(list []contracts.Relayer, id uint64, wallet [32]byte) (subject Party, others []Party,
	record *contracts.Relayer, err error) {
	// the newest record of a wallet is the last
	for i := range list {
		if r := &list[i]; id != 0 && r.ID == id || id == 0 && r.NodeWallet == wallet {
			record = r
		}
	}
	switch {
	case record != nil:
		subject = Party{ID: record.ID, Wallet: record.NodeWallet, CsReturn: record.CsReturn}
	case id != 0:
		return subject, nil, nil, fmt.Errorf("links: Registry lists no relayer %d", id)
	default:
		subject = Party{Wallet: wallet}
	}
	for _, r := range list {
		if live(r.Status) {
			others = append(others, Party{ID: r.ID, Wallet: r.NodeWallet, CsReturn: r.CsReturn})
		}
	}
	return subject, others, record, nil
}
