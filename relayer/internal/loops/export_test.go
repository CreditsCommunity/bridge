package loops

import (
	"context"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// SetClaimBudget shortens ClaimPayStep's waiting for peers, so that a test with slow peers is short.
func (e *Env) SetClaimBudget(d time.Duration) { e.claimBudget = d }

// SetFoldBuckets sets the bucket roots of one of Custody's folds, so that a test does not need 262,144 records.
func (e *Env) SetFoldBuckets(n uint64) { e.foldBuckets = n }

// SetMaxPages lowers the limit of one history of Bonds, so that a test does not need a million rows.
func (e *Env) SetMaxPages(n int) { e.maxPages = n }

// SetStepPages lowers the pages one SetsStep reads.
func (e *Env) SetStepPages(n int) { e.stepPages = n }

// SetSignedPerRun lowers the pages one watchdog run reads of what was signed.
func (e *Env) SetSignedPerRun(n int) { e.signedPerRun = n }

// SetOpenSuspicion is what the watchdog sets while a comparison with Polygon is open.
func (e *Env) SetOpenSuspicion(on bool) { e.openSuspicion = on }

// ResetMintPace lets MintHistoryStep read at once, as after its 10 minutes.
func (e *Env) ResetMintPace() { e.mintReadMs = 0 }

// ErrNotYet is the answer of a check that is not complete.
var ErrNotYet = errNotYet

// Attempt is a paid call with its wait.
func (e *Env) Attempt(name string, call func() error) error { return e.attempt(name, call) }

// AbsenceCovers is covers of an absence read at atMs, at the time nowMs.
func AbsenceCovers(atMs, nowMs int64) bool { return mintRead{atMs, true}.covers(nowMs) }

var FoldChannel = foldChannel

// SetCheckHook has hook answer for the checks of the watchdog it says it handles.
func (e *Env) SetCheckHook(hook func(name string) (bool, []Failure, error)) { e.checkHook = hook }

// CheckNames are the checks of the watchdog in their order, those that only alarm marked.
func CheckNames() (names []string, alarmOnly []bool) {
	for _, c := range (&wdRun{}).checks() {
		names, alarmOnly = append(names, c.name), append(alarmOnly, c.alarmOnly)
	}
	return names, alarmOnly
}

// ReadPause is the shared read of Token's pause.
func ReadPause(r *PauseReads, ctx context.Context, token contracts.Token) error {
	_, err := r.read(ctx, token, context.WithTimeout)
	return err
}
