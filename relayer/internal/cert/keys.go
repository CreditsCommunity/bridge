package cert

import "strings"

// Key is the certificate key of getCertDone and of the published files (Credits plan Decision 7).
func (f Fact) Key() string {
	v := f.Fields
	switch f.Type {
	case Genesis:
		return "0"
	case RelayerFlag:
		return strings.Join([]string{v[0], wallet(f.b32(2)), v[3], v[1]}, ":")
	case RelayerStatus:
		return wallet(f.b32(2)) + ":" + v[0]
	case Payees:
		return v[0] + ":" + wallet(f.b32(1))
	case BondClear:
		return wallet(f.b32(0)) + ":" + v[1]
	case VoteOutcome, Participation, Payout:
		return v[0] + ":" + v[1]
	}
	return v[0]
}
