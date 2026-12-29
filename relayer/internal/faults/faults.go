// Package faults holds the switches that make a relayer misbehave on purpose in tests (RELAYER_FAULTS).
// Only a binary built with the tag `faults` can set one. Without it a Set holds nothing, Has is constant false
// and the parser is not in the build.
//
// The text is a comma-separated list of name[=arg]. An argument may hold commas: it runs up to the next fault
// name or `name=`.
package faults

const (
	// WrongMint signs Mint with the amount plus 1 unit.
	WrongMint = "wrong-mint"
	// FalseClaim signs a false claim. Arg "collude": one false claim shared with the other colluders.
	FalseClaim = "false-claim"
	// FalseCert signs a false fact of the type named by Arg: e.g. Burn with another `to`, ExchangeCredit with
	// amount x 10, ExchangeDebits paying its own wallet, BandDay with the reference up by a half, Mint of a deposit that does
	// not exist.
	FalseCert = "false-cert"
	// Withhold signs nothing and submits nothing of the types in Arg: "all" or a comma list of type names.
	Withhold = "withhold"
	// NoHTTPS publishes nothing over HTTP, so peers must use `post`.
	NoHTTPS = "no-https"
	// DropCopy never submits SignerSet to the target named by Arg.
	DropCopy = "drop-copy"
	// DivergentDigest publishes a digest that differs from the others'.
	DivergentDigest = "divergent-digest"
	// SpuriousPause pauses without a reason.
	SpuriousPause = "spurious-pause"
	// CrashAfterStore crashes after the action named by Arg is stored and before it is done.
	CrashAfterStore = "crash-after-store"
	// Offline does nothing.
	Offline = "offline"
)

// names are all the faults.
var names = []string{WrongMint, FalseClaim, FalseCert, Withhold, NoHTTPS, DropCopy, DivergentDigest,
	SpuriousPause, CrashAfterStore, Offline}
