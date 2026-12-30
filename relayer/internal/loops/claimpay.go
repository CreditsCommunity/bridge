package loops

import "context"

// AlarmClaimWaiting is a withdrawal that could be claimed and has waited more than an hour.
const AlarmClaimWaiting = "claim-waiting"

// ClaimsWaiting is the withdrawals this relayer has signed and not seen claimed.
func ClaimsWaiting(s StoreAPI) (int, error) { return 0, nil }

// ClaimPayStep sends the claims of the signed withdrawals for their users.
func ClaimPayStep(ctx context.Context, e *Env) error { return nil }
