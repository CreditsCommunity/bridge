package loops

import "errors"

// What a signature is for: the relayer's gate judges by it (spec 7.5, "The money lane and its gate"). A Signer that
// is asked without one signs only under a watchdog that passed.

// Purpose says what a signature asked of Env.Signer is for.
type Purpose uint8

const (
	// ForNothing says nothing: a watchdog that passed is needed.
	ForNothing Purpose = iota
	// ForClaim is the vault's Claim: USDC leaves with it, so the watchdog must have passed and the release
	// conditions hold (ReleaseAllowed).
	ForClaim
	// ForSignerSet is the vault's signer set, signed whatever the watchdog says.
	ForSignerSet
	// ForLowering is a message the step has judged to lower risk.
	ForLowering
	// ForWitness is this relayer's signature of a Mint that is minted already: it can mint nothing (spec 7.3 step 5).
	ForWitness
	// ForOperator is what the operator's own command signs.
	ForOperator
	// ForBootstrap is what the first wave signs, which has no watchdog.
	ForBootstrap
	// ForRelease is a raise of the vault's cap or a migration, which let USDC leave: the watchdog must have passed
	// and no suspicion of a false signature be open.
	ForRelease
	// ForDelayedClaim is a claim that a single pause of Token holds back (delayedInAPause): what ForClaim asks, and no
	// pause of Token.
	ForDelayedClaim
)

// ErrRefused is a signature that may not be made now: by what the verdicts say, or the step's own values. What it was
// for is tried again later.
var ErrRefused = errors.New("relayer: no verdict allows this signature now")

// PurposeSigner is a Signer that is told what a signature is for.
type PurposeSigner interface {
	Signer
	For(Purpose) Signer
}

// SignerFor is e.Signer asked for p.
func (e *Env) SignerFor(p Purpose) Signer {
	if s, ok := e.Signer.(PurposeSigner); ok {
		return s.For(p)
	}
	return e.Signer
}
