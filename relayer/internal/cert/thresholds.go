package cert

import (
	"slices"
	"strconv"
	"strings"
)

// Thresholds are the signature counts of a copy of N members (spec 5.3).
type Thresholds struct{ N, T, Majority, TwoThirds, U int }

// ThresholdsOf returns the thresholds of a copy of n members.
func ThresholdsOf(n int) Thresholds {
	t := max(2, min(n/2+1, 7))
	two := (2*n + 2) / 3
	return Thresholds{N: n, T: t, Majority: n/2 + 1, TwoThirds: two, U: max(t, two)}
}

// Decision kinds (Credits plan Decision 5).
const (
	kindParam = 1 + iota
	kindAdmitVersion
	kindRetireVersion
	kindPrice
	kindCap
	kindGasParams
	kindMinDeposit
	kindBond
	kindBlock
	kindMigration
	kindConflict
	kindReserve
	kindVoidShortfall
	kindBondRelease
)

// Need is how many signatures of the copy counted by th the certificate needs: th of set 0 for Genesis, of
// set n for SignerSet. BootstrapConditions is counted per applicant by Registry, so one signature is
// relayable. For a bond or reserve Decision it is the first bar: Bonds also counts the ex-members whose
// bond it holds (plan Decision 33).
func Need(f Fact, th Thresholds) int {
	switch f.Type {
	case VaultView, Mint, MintOrder, ExchangeDebits, ConditionsDay, Payees, Payout:
		return th.T
	case BondClear:
		return th.TwoThirds
	case BootstrapConditions:
		return 1
	case Decision:
		switch f.u64(1) {
		case kindMinDeposit, kindBond, kindReserve, kindVoidShortfall:
			return th.TwoThirds
		case kindParam:
			if key, _, _ := strings.Cut(f.Payload, "|"); key == "minWithdrawal" {
				return th.TwoThirds
			}
		}
	}
	return th.Majority
}

// paramTargets are the holders of the governable `param` keys (GovParams.HELD); the band parameters have
// none, since no contract receives them.
var paramTargets = map[string][]Target{
	"bridgeFee":            {TargetToken, TargetMint},
	"bridgeFeeRate":        {TargetToken, TargetMint},
	"swapFee":              {TargetToken, TargetMint},
	"minWithdrawal":        {TargetToken},
	"conversionRate":       {TargetMint},
	"conversionMin":        {TargetMint},
	"conversionMax":        {TargetMint},
	"ownerShare":           {TargetRewards},
	"delegationMin":        {TargetAttest},
	"minDonors":            {TargetAttest},
	"maxDonorShare":        {TargetAttest},
	"creditsConfirmations": {TargetCustody},
}

// decisionTargets are the targets of a kind and key (GovParams.targets), ascending; nil when none.
func decisionTargets(kind uint8, key string) []Target {
	var out []Target
	switch kind {
	case kindParam:
		out = paramTargets[key]
	case kindAdmitVersion, kindRetireVersion:
		out = []Target{TargetRegistry, TargetAttest, TargetTally, TargetRewards}
	case kindMinDeposit, kindConflict:
		out = []Target{TargetMint}
	case kindBond, kindReserve, kindBondRelease:
		out = []Target{TargetBonds}
	case kindBlock:
		out = []Target{TargetToken, TargetRegistry, TargetAttest, TargetTally, TargetBonds, TargetMint, TargetRewards}
	case kindMigration, kindVoidShortfall:
		out = []Target{TargetToken}
	}
	out = slices.Clone(out)
	slices.Sort(out)
	return out
}

// flagPairs is the one reason each flag source may set (Registry.pair).
var flagPairs = map[Target]uint8{TargetToken: 16, TargetMint: 8, TargetAttest: 2, TargetTally: 4, TargetRewards: 1}

// copies hold the signer set; Registry records it.
var copies = []Target{TargetToken, TargetCustody, TargetExchange, TargetAttest, TargetTally, TargetGov, TargetBonds,
	TargetMint, TargetRewards}

var fixedTargets = map[Type][]Target{
	SignerSet: copies,
	Genesis: {TargetToken, TargetCustody, TargetExchange, TargetRegistry, TargetAttest, TargetTally, TargetGov,
		TargetBonds, TargetMint, TargetRewards},
	VaultView:           {TargetToken, TargetBonds, TargetMint},
	Mint:                {TargetMint},
	Burn:                {TargetCustody},
	ExchangeCredit:      {TargetExchange},
	ExchangeDebits:      {TargetToken},
	Slashed:             {TargetRegistry, TargetGov},
	RelayerStatus:       {TargetAttest, TargetTally, TargetBonds, TargetRewards},
	ConditionsDay:       {TargetRegistry},
	VoteOutcome:         {TargetRegistry},
	BootstrapConditions: {TargetRegistry},
	Payees:              {TargetRewards},
	Payout:              {TargetExchange},
	FalseClaim:          {TargetBonds},
	BondClear:           {TargetBonds},
	BandDay:             {TargetExchange},
	MintOrder:           {TargetToken},
}

// Targets are the contracts f is relayed to, ascending; nil for a flag or a participation no target takes.
func Targets(f Fact) []Target {
	switch f.Type {
	case RelayerFlag:
		source, err1 := strconv.Atoi(f.Fields[0])
		reason, err2 := strconv.Atoi(f.Fields[3])
		if r, ok := flagPairs[Target(source)]; err1 != nil || err2 != nil || !ok || int(r) != reason {
			return nil
		}
		return []Target{TargetRegistry}
	case Participation:
		source, err := strconv.Atoi(f.Fields[1])
		if err != nil || !participationSource(Target(source)) {
			return nil
		}
		return []Target{TargetRewards}
	case Decision:
		key, _, _ := strings.Cut(f.Payload, "|")
		return decisionTargets(uint8(f.u64(1)), key)
	}
	return slices.Clone(fixedTargets[f.Type])
}
