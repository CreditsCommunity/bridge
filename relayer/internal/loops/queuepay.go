package loops

// The relayers pay the vault's queue (spec 6.3, 7.10).

import (
	"context"
	"math/big"
)

// AlarmQueueWaiting is a queued claim that could be paid and has waited more than an hour.
const AlarmQueueWaiting = "queue-waiting"

// QueuePayStep pays queued claims of the vault from the submitter.
func QueuePayStep(context.Context, *Env) error { return nil }

// QueueWaiting is the queued claims not paid that QueuePayStep has read, and their sum in USDC units.
func (e *Env) QueueWaiting() (int, *big.Int, error) { return 0, new(big.Int), nil }
