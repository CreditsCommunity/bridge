package contracts

import "github.com/CreditsCommunity/bridge/relayer/internal/cert"

// The answers of the record getters, for the readers that run a contract themselves (package archive replays
// the source contracts). Same checks as the adapters.

// ParseBurns reads an answer of getBurn or getBurnsFrom.
func ParseBurns(s string) ([]BurnRecord, error) { return parseList(s, maxList, 8, fillBurn) }

// ParseCredits reads an answer of getCredit or getCreditsFrom.
func ParseCredits(s string) ([]CreditRecord, error) { return parseList(s, maxList, 7, fillCredit) }

// ParseDebits reads an answer of getDebit or getDebitsFrom.
func ParseDebits(s string) ([]DebitRecord, error) { return parseList(s, maxList, 6, fillDebit) }

// ParseOrders reads an answer of getOrder or getOrdersFrom.
func ParseOrders(s string) ([]OrderRecord, error) { return parseList(s, maxList, 6, fillOrder) }

// ParseFalseClaims reads an answer of getFalseClaim.
func ParseFalseClaims(s string) ([]FalseClaimRec, error) {
	return parseList(s, maxList, 6, fillFalseClaim)
}

// ParseSnapshots reads the answer of getSnapshot of the contract of target.
func ParseSnapshots(s string, target cert.Target) ([]Snapshot, error) {
	// only Registry, Tally, Rewards and Gov answer JSON
	isJSON := target == cert.TargetRegistry || target == cert.TargetTally || target == cert.TargetRewards ||
		target == cert.TargetGov
	return snapshots(s, isJSON, snapshotWords[target])
}
