// Package control is the operator's channel to the running relayer (spec 7.11, plan Decision 24): a Unix socket that
// only the relayer's own user with the secret of the key directory may use. An operation is prepared, shown,
// confirmed and then executed by the relayer itself, the one sender.
package control

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/links"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// API is what the operator's commands use; *Service and *Client give it.
type API interface {
	Status(ctx context.Context) (Status, error)
	Pending(ctx context.Context) (Pending, error)
	Alignment(ctx context.Context) ([]loops.Alignment, error)
	// Incidents are the watchdog's findings that can be accepted, and the acceptances.
	Incidents(ctx context.Context) ([]loops.Incident, error)
	// Links are the possible links of the delegations of a relayer, given by id or node wallet (spec 10 item 10).
	Links(ctx context.Context, target string) (links.Report, error)
	Prepare(ctx context.Context, op Op) (Plan, error)
	// Execute runs a prepared plan once. walletSig is the Polygon wallet's signature of its TypedData, if it has one.
	Execute(ctx context.Context, planID string, walletSig []byte) (Result, error)
}

// Op is one operation and its arguments.
type Op struct {
	// Kind is pause, unpause, vote-application, vote-proposal, propose, execute, attach-reserve-list, deliver-cs,
	// leave, withdraw-bond, withdraw-bond-deposit, release-excess-bond, lock-bond, set-return, rotate-signer,
	// set-signature-url, cancel-application, appeal, return-slash, sign-whitelist, sign-founder-removal,
	// sign-founder-removal-cancel, resend, why, prove-false-claim, wallet-hold, wallet-release,
	// accept-incident or undo-incident.
	Kind string
	// ID is the application, proposal or slash.
	ID                          uint64
	Yes, Unfounded, NoWalletSig bool
	// GiveUpEpoch lets a leave go on that loses, or may lose, the share of an ended epoch.
	GiveUpEpoch bool `json:",omitempty"`
	// Replace lets unpause and the sign- operations sign another message at a nonce this relayer has signed.
	Replace                    bool `json:",omitempty"`
	Wallet, CsReturn           string
	NewSignerKeyFile, Contract string // Contract is token, vault or all
	Channel, URL               string
	ProposalKind, Key, Value   string // of why: the certificate's type, key and target; of appeal: Value the evidence's hash; of wallet-hold: Value the duration
	Payload                    string
	Keys, Members              []string // resend: channel keys, none for all missing; members: addresses or signatures
	// a nil one is left out: as null it would arrive as the text "null", which is not nil
	Evidence json.RawMessage `json:",omitempty"` // nil: the watchdog runs now
	// Check and ID name the incident to accept or take back, Reason why.
	Check, Reason string
}

// Plan is what Execute would do.
type Plan struct {
	ID       string
	Op       Op
	Summary  string
	Calls    []PlannedCall
	Warnings []string
	// Published are the messages of the vault update's nonce that members have signed and published, with who.
	Published []string `json:",omitempty"`
	// TypedData is what the Polygon wallet of ExpectedSigner signs with eth_signTypedData_v4.
	TypedData      json.RawMessage `json:",omitempty"` // left out when nil, as Op.Evidence
	ExpectedSigner string
	ExpiresAtMs    int64
}

// PlannedCall is one transaction or published signature of a plan.
type PlannedCall struct {
	Chain, Contract, Method string
	Args                    []string
	MaxFee                  string // CS; "" where nothing is paid on Credits
}

// The outcomes of a SentCall.
const (
	Sent      = "sent"
	Published = "published"
	Refused   = "refused"
	// Unknown: the transaction may or may not have run; the chain is read before it is sent again.
	Unknown = "unknown"
	Failed  = "failed" // it did not run
)

// SentCall is what became of one PlannedCall.
type SentCall struct {
	Chain, Contract, Method string
	Outcome, Detail         string
}

// Result is what Execute did.
type Result struct {
	Sent     []SentCall
	Requeued int
	Refusal  *contracts.CallError
	Note     string
}

// Status is this relayer as it stands.
type Status struct {
	// Warnings are what the operator must know first: a store that was lost or not yet checked.
	Warnings []string
	Relayer  *RelayerStatus
	Build    BuildStatus
	Bond     *BondStatus
	// LeavingBonds are the BondClears this relayer knows to be waiting, with why and since when.
	LeavingBonds    []loops.ClearWait
	Participation   *Participation
	InactiveSinceMs int64
	Sets            []SetStatus
	Pause           *PauseStatus
	Vault           *VaultStatus
	// Queue is nil while nothing waits.
	Queue *QueueStatus
	// ClaimsWaiting is the withdrawals this relayer has signed and not seen claimed.
	ClaimsWaiting int
	Mint          *MintStatus
	// Parked is Token's parked balances, nil while they are not read.
	Parked *ParkedStatus
	// OpenMints are the deposits Mint holds other data of, that no decision has closed.
	OpenMints []uint64
	Watchdog  string // ok, failing or unknown
	// Waits are the watchdog's checks that are not complete yet, with why; nothing is signed while there are any.
	Waits                            []loops.Wait
	Alarms                           []string
	NodeCS, SubmitterPOL, WalletPOL  string
	FeesCS24h, FeesCS7d, TimedFeesCS string
	TimedReads                       int
	LastCycleMs                      int64
	// Bootstrap is what activateBootstrap waits for, nil when for nothing.
	Bootstrap *loops.BootWaiting
	// WalletHeldUntilMs is the end of the operator's hold of the node wallet, 0 when there is none.
	WalletHeldUntilMs int64
	// Incidents are the findings the operator has accepted.
	Incidents []loops.Incident
	// Unread are the parts that could not be read.
	Unread []string
}

// ParkedStatus is getParkedInfo: the buckets made of the most there can be, and the sum still parked.
type ParkedStatus struct {
	Buckets, Max uint64
	CsUSDC       string
}

// RelayerStatus is Registry's record of this node wallet.
type RelayerStatus struct {
	ID                       uint64
	Status                   string
	Founder, VersionAdmitted bool
	Version                  string
	Flags                    []loops.FlagState
}

// BuildStatus is the running build: its own hash, and whether Registry admits it, nil while that is not known.
type BuildStatus struct {
	Version  string
	Admitted *bool
}

// BondStatus is what Bonds holds of this node wallet.
type BondStatus struct {
	BondCS                                       string
	Locked                                       bool
	ExitAtMs, RemovedFromVaultAtMs               int64
	ClearedExitNonce, ExcessReleaseAtMs, SlashID int64
	// WithdrawFromMs is when withdrawBond opens, 0 while no exit counts.
	WithdrawFromMs int64
	// Clear is applied, collecting, blocked or none; ClearWhy says why.
	Clear, ClearWhy string
}

// Participation is this relayer's in the last epoch.
type Participation struct {
	Epoch    uint64
	Closed   bool
	Eligible uint64
	Flagged  bool // flag 1 of Rewards is on
}

// SetStatus is the signer set of one copy, or of the vault.
type SetStatus struct {
	Contract string
	Nonce    uint64
	N, T, U  int
}

// PauseStatus is Token's pause and when this relayer may pause again (0: now).
type PauseStatus struct {
	Level                            string // none, single or full
	Nonce                            uint64
	SinceMs, FullUntilMs             int64
	TokenNextAllowedMs, VaultNextAtS int64
	VaultBlock                       string // why the vault would take no pause of this relayer now
}

// VaultStatus is the vault at the finalized block.
type VaultStatus struct {
	Paused, WithdrawOnly    bool
	UserUsdc, Cap, DailyCap string
	Block                   uint64
	AgeS                    int64
}

// QueueStatus is the vault's queued claims that are not paid, as this relayer has read them.
type QueueStatus struct {
	Waiting int
	USDC    string
}

// MintStatus is Mint's conflict.
type MintStatus struct {
	Mismatch bool
	// Duty says what this relayer owes while it stands.
	Duty string
}

// Pending is what waits.
type Pending struct {
	Applications []Application
	Proposals    []Proposal
	Certificates []PendingCert
	Updates      []loops.SignedUpdate
	Claims       []ClaimToDeliver
	Decisions    []loops.PendingDecision
	// Bootstrap is what activateBootstrap waits for, nil when for nothing.
	Bootstrap *loops.BootWaiting
	Unread    []string
}

// Application is one still to be voted.
type Application struct {
	ID        uint64
	VoteEndMs int64
	// Yes and No are the votes of the registered voters' yes and of everybody's no.
	Yes, No uint64
	Passes  bool
	OwnVote string
	// The rule needs NeedRelayers yes of the relayers and NeedTotal of relayers and voters together.
	YesRelayers, NeedRelayers, YesTotal, NeedTotal uint64
	// Decided is "passed" or "rejected", "" while the vote is open: a decided application keeps no relayer votes.
	Decided string
	// Links is one line on what may link the donors of its delegations, "" where no history is read. It is for who
	// votes and changes nothing.
	Links string `json:",omitempty"`
}

// Counts is where the vote stands, in words.
func (a Application) Counts() string {
	switch {
	case a.Decided != "":
		return "already " + a.Decided
	case a.NeedRelayers == 0:
		return "Tally counts no votes of it yet"
	}
	return fmt.Sprintf("relayers %d of %d needed, all together %d of %d needed, %d no", a.YesRelayers, a.NeedRelayers,
		a.YesTotal, a.NeedTotal, a.No)
}

// counted takes Tally's count of the application.
func (a *Application) counted(v contracts.ApplicationVotes) {
	a.VoteEndMs, a.Yes, a.No, a.Passes = v.VoteEndMs, v.YesVoters, v.No, v.Passes
	a.YesRelayers, a.NeedRelayers, a.YesTotal, a.NeedTotal = v.YesRelayers, v.NeedRelayers, v.YesTotal, v.NeedTotal
	switch v.Decided {
	case 1:
		a.Decided = "passed"
	case 2:
		a.Decided = "rejected"
	}
}

// Proposal is one open or passed.
type Proposal struct {
	ID                       uint64
	Kind, Key, Value, Status string
	Yes, No                  uint64
	VotingEndMs              int64
	OwnVote                  string
}

// PendingCert is a certificate not yet settled at all its targets.
type PendingCert struct {
	Type, Key string
	Targets   []PendingTarget
}

// PendingTarget is one of them.
type PendingTarget struct {
	Target        string
	Signers, Need int
	State         string
}

// ClaimToDeliver is CS that Exchange holds for a wallet.
type ClaimToDeliver struct {
	Wallet, CS string
}
