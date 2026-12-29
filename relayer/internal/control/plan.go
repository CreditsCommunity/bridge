package control

// Each operation is built as a plan: what it will send, what it warns of, the state it was built on and how it runs.
// The contracts stay the authority: a warning names a rule they would refuse on, their refusal is the result.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/clock"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

const (
	planLife = 10 * time.Minute
	maxPlans = 64
	// the chains and the pipeline, as PlannedCall.Chain names them
	onCredits, onPolygon, inPipeline = "Credits", "Polygon", "relayer"
	lockDays                         = "21 days and 1 hour"
	maxReserveEntries                = 256
)

// prepared is a plan and how it runs.
type prepared struct {
	plan Plan
	// signer signs digest, of a plan with TypedData.
	signer common.Address
	digest [32]byte
	// state is what the plan was built on; a different answer at Execute refuses it. nil: nothing.
	state func(context.Context, *loops.Env) (string, error)
	was   string
	// verdict is a judgement the plan rests on, asked again when it runs; an error and nothing is sent.
	verdict func(context.Context, *loops.Env) error
	run     func(context.Context, *exec) error
	clock   clock.Clock
}

func (p *prepared) call(chain, contract, method string, args ...string) {
	p.plan.Calls = append(p.plan.Calls, PlannedCall{Chain: chain, Contract: contract, Method: method, Args: args})
}

func (p *prepared) warn(format string, a ...any) {
	p.plan.Warnings = append(p.plan.Warnings, fmt.Sprintf(format, a...))
}

func (p *prepared) typed(domain eip712.Domain, m eip712.Message, signer common.Address) error {
	data, err := eip712.TypedDataJSON(domain, m)
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	p.plan.TypedData, p.plan.ExpectedSigner = data, signer.Hex()
	p.signer, p.digest = signer, eip712.Digest(domain, m)
	return nil
}

// exec is one run of a plan.
type exec struct {
	e *loops.Env
	// name is the intent's: op/<kind>/<id or nonce>.
	name string
	sig  [65]byte
	res  Result
}

// send records the intent, makes the call of c and notes what became of it. It reports whether it ran.
func (x *exec) send(c PlannedCall, do func() (string, error)) bool {
	out := SentCall{Chain: c.Chain, Contract: c.Contract, Method: c.Method, Outcome: Sent}
	defer func() { x.res.Sent = append(x.res.Sent, out) }()
	if _, err := x.e.Store.Intent(x.name, [32]byte{31: 1}, x.e.Clock.Now().UnixMilli()); err != nil {
		out.Outcome, out.Detail = Failed, "the store did not record the intent: "+err.Error()
		return false
	}
	detail, err := do()
	out.Detail = detail
	var refusal *contracts.CallError
	switch {
	case err == nil:
		if err := x.e.Store.SetIntentState(x.name, store.IntentSent); err != nil {
			x.res.Note = "the call was made; the store did not note it: " + err.Error()
		}
		return true
	case errors.Is(err, credits.ErrOutcomeUnknown), errors.Is(err, evm.ErrSendUnknown):
		out.Outcome, out.Detail = Unknown, err.Error()
		x.res.Note = "the outcome is not known: read the chain before sending it again"
	case errors.Is(err, contracts.ErrRefused):
		out.Outcome, out.Detail = Refused, err.Error()
		if errors.As(err, &refusal) {
			x.res.Refusal = refusal
		} else {
			x.res.Refusal = &contracts.CallError{Message: err.Error()}
		}
	default:
		out.Outcome, out.Detail = Failed, err.Error()
	}
	return false
}

// plain makes a plan of one call.
func (p *prepared) plain(contract, method string, do func(context.Context, *exec) (string, error), args ...string) {
	p.call(onCredits, contract, method, args...)
	c := p.plan.Calls[len(p.plan.Calls)-1]
	p.run = func(ctx context.Context, x *exec) error {
		x.send(c, func() (string, error) { return do(ctx, x) })
		return nil
	}
}

// Prepare implements API.
func (s *Service) Prepare(ctx context.Context, op Op) (Plan, error) {
	var out Plan
	err := s.host.Locked(func() error {
		e := s.host.ControlEnv()
		build, ok := s.builders()[op.Kind]
		if !ok {
			return fmt.Errorf("control: no operation %q", op.Kind)
		}
		p := &prepared{plan: Plan{Op: op}}
		if err := build(ctx, e, p); err != nil {
			return err
		}
		if err := s.refuseHeld(p); err != nil {
			return err
		}
		p.clock = e.Clock
		if p.state != nil {
			was, err := p.state(ctx, e)
			if err != nil {
				return fmt.Errorf("control: %w", err)
			}
			p.was = was
		}
		for i := range p.plan.Calls {
			if p.plan.Calls[i].Chain == onCredits {
				p.plan.Calls[i].MaxFee = e.Cfg.Credits.MaxFeeCS
			}
		}
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return fmt.Errorf("control: %w", err)
		}
		p.plan.ID, p.plan.ExpiresAtMs = hex.EncodeToString(id[:]), e.Clock.Now().Add(planLife).UnixMilli()
		s.keep(p, e.Clock.Now().UnixMilli())
		out = p.plan
		return nil
	})
	return out, err
}

func (s *Service) keep(p *prepared, now int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	oldest := ""
	for id, q := range s.plans {
		if q.plan.ExpiresAtMs <= now {
			delete(s.plans, id)
			continue
		}
		if oldest == "" || q.plan.ExpiresAtMs < s.plans[oldest].plan.ExpiresAtMs {
			oldest = id
		}
	}
	if len(s.plans) >= maxPlans {
		delete(s.plans, oldest)
	}
	s.plans[p.plan.ID] = p
}

// take removes the plan: it is executed once.
func (s *Service) take(id string) *prepared {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.plans[id]
	delete(s.plans, id)
	return p
}

// Execute implements API.
func (s *Service) Execute(ctx context.Context, planID string, walletSig []byte) (Result, error) {
	var out Result
	if p := s.peek(planID); p != nil && holds(p.plan.Op.Kind) {
		return s.executeHold(ctx, planID)
	}
	err := s.host.Locked(func() error {
		p := s.take(planID)
		if p == nil {
			return errors.New("control: no such plan, or it was executed already: prepare it again")
		}
		e := s.host.ControlEnv()
		if e.Clock.Now().UnixMilli() >= p.plan.ExpiresAtMs {
			return errors.New("control: the plan expired: prepare it again")
		}
		if p.verdict != nil {
			if err := p.verdict(ctx, e); err != nil {
				return err
			}
		}
		if p.state != nil {
			now, err := p.state(ctx, e)
			if err != nil {
				return fmt.Errorf("control: %w", err)
			}
			if now != p.was {
				return errors.New("control: the state the plan was built on changed: prepare it again")
			}
		}
		if err := s.refuseHeld(p); err != nil {
			return err
		}
		x := &exec{e: e, name: "op/" + p.plan.Op.Kind + "/" + p.intentID(e)}
		if p.plan.TypedData != nil {
			if len(walletSig) != 65 {
				return fmt.Errorf("control: this needs the signature of the Polygon wallet %s", p.signer.Hex())
			}
			x.sig = [65]byte(walletSig)
			got, err := eip712.Recover(p.digest, x.sig)
			if err != nil || got != p.signer {
				return fmt.Errorf("control: that is not the signature of the Polygon wallet %s over this typed data",
					p.signer.Hex())
			}
		}
		if p.run != nil {
			if err := p.run(ctx, x); err != nil {
				return err
			}
		}
		out = x.res
		return nil
	})
	return out, err
}

func (s *Service) peek(id string) *prepared {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.plans[id]
}

// executeHold runs a plan of the hold, without waiting for the cycle.
func (s *Service) executeHold(ctx context.Context, planID string) (Result, error) {
	p := s.take(planID)
	if p == nil {
		return Result{}, errors.New("control: no such plan, or it was executed already: prepare it again")
	}
	if p.clock.Now().UnixMilli() >= p.plan.ExpiresAtMs {
		return Result{}, errors.New("control: the plan expired: prepare it again")
	}
	x := &exec{}
	err := p.run(ctx, x)
	return x.res, err
}

func (p *prepared) intentID(e *loops.Env) string {
	switch p.plan.Op.Kind {
	case "vote-application", "vote-proposal", "execute", "attach-reserve-list", "appeal", "return-slash", "pay-reserve":
		return strconv.FormatUint(p.plan.Op.ID, 10)
	}
	return strconv.FormatInt(e.Clock.Now().UnixMilli(), 10)
}

type builder func(context.Context, *loops.Env, *prepared) error

func (s *Service) builders() map[string]builder {
	return map[string]builder{
		"pause": s.pause, "unpause": s.unpause, "vote-application": s.voteApplication,
		"vote-proposal": s.voteProposal, "propose": s.propose, "execute": s.execute,
		"attach-reserve-list": s.attachReserveList, "deliver-cs": s.deliverCS, "leave": s.leave,
		"withdraw-bond": s.withdrawBond, "withdraw-bond-deposit": s.withdrawDeposit,
		"release-excess-bond": s.releaseExcess, "lock-bond": s.lockBond, "set-return": s.setReturn,
		"rotate-signer": s.rotateSigner, "set-signature-url": s.setSignatureURL,
		"cancel-application": s.cancelApplication, "appeal": s.appeal, "return-slash": s.returnSlash,
		"pay-reserve":    s.payReserve,
		"sign-whitelist": s.signWhitelist, "sign-founder-removal": s.signRemoval,
		"sign-founder-removal-cancel": s.signRemovalCancel, "resend": s.resend, "why": s.why,
		"prove-false-claim": s.proveFalseClaim,
		"accept-incident":   s.acceptIncident, "undo-incident": s.undoIncident,
		kindHold: s.walletHold, kindRelease: s.walletRelease,
	}
}

// ---- pause -----------------------------------------------------------------------------------

func targetsOf(op Op) (token, vault bool, err error) {
	switch op.Contract {
	case "", "all":
		return true, true, nil
	case "token":
		return true, false, nil
	case "vault":
		return false, true, nil
	}
	return false, false, fmt.Errorf("control: contract %q: token, vault or all", op.Contract)
}

func vaultState(ctx context.Context, e *loops.Env) (string, error) {
	if e.Vault == nil || e.Finalized == nil {
		return "no vault", nil
	}
	block := e.Finalized.Number.Uint64()
	paused, _, err := e.Vault.Paused(ctx, block)
	if err != nil {
		return "", err
	}
	nonce, err := e.Vault.PauseNonce(ctx, e.Self.Signer, block)
	return fmt.Sprint(paused, nonce), err
}

func pauseState(ctx context.Context, e *loops.Env) (string, error) {
	out := ""
	if e.Ten.Token != nil {
		p, err := e.Ten.Token.Pause(ctx)
		if err != nil {
			return "", err
		}
		out = fmt.Sprint(p.Kind, p.Nonce)
	}
	v, err := vaultState(ctx, e)
	return out + "/" + v, err
}

func when(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04 MST") }

func (s *Service) pause(ctx context.Context, e *loops.Env, p *prepared) error {
	token, vault, err := targetsOf(p.plan.Op)
	if err != nil {
		return err
	}
	evidence := publish.Evidence{Check: "operator", Critical: true, Details: map[string]string{}}
	reason := "operator"
	if p.plan.Op.Evidence != nil {
		if !json.Valid(p.plan.Op.Evidence) || len(p.plan.Op.Evidence) > 4096 {
			return errors.New("control: the evidence is not JSON of at most 4096 bytes")
		}
		evidence.Details["evidence"] = string(p.plan.Op.Evidence)
	} else {
		failures, err := loops.RunWatchdog(ctx, e)
		if len(failures) == 0 {
			return errors.Join(errors.New("control: no evidence: the watchdog finds no failure now; give it with "+
				"--evidence <file>"), err)
		}
		f := failures[0]
		if i := slices.IndexFunc(failures, func(f loops.Failure) bool { return f.Critical }); i >= 0 {
			f = failures[i]
		}
		evidence.Check, reason = f.Check, "watchdog:"+f.Check
		for k, v := range f.Details {
			evidence.Details[k] = v
		}
		p.warn("the watchdog finds %q now; it also pauses by itself", f.Check)
	}
	// each leg stands alone: what one chain does not answer is a warning, and the contracts refuse a second pause
	var held []SentCall // legs a rule holds back: asked for and not sent
	var legs []PlannedCall
	if token && e.Ten.Token != nil {
		next, err := loops.TokenPauseNext(ctx, e)
		if err != nil {
			p.warn("Token's history was not read: %v", err)
		}
		if next != 0 {
			held = append(held, SentCall{Chain: onCredits, Contract: "Token", Method: "pause", Outcome: Failed,
				Detail: "not sent: one pause in 7 days, the next from " + when(next)})
		} else {
			p.call(onCredits, "Token", "pause", reason)
			legs = append(legs, p.plan.Calls[len(p.plan.Calls)-1])
		}
	}
	if vault && e.Vault != nil {
		why, next, err := "", uint64(0), finalized(ctx, e)
		if err != nil {
			p.warn("the vault's pause cannot be signed now (%v); it is tried again when the plan runs", err)
		} else if why, next, err = loops.VaultPauseBlock(ctx, e); err != nil {
			p.warn("the vault was not read: %v", err)
		}
		if why != "" {
			if next != 0 {
				why += ", the next from " + when(int64(next)*1000)
			}
			held = append(held, SentCall{Chain: onPolygon, Contract: "vault", Method: "pause", Outcome: Failed,
				Detail: "not sent: " + why})
		} else {
			p.call(onPolygon, "vault", "pause")
			legs = append(legs, p.plan.Calls[len(p.plan.Calls)-1])
		}
	}
	if len(legs) == 0 {
		var why []string
		for _, h := range held {
			why = append(why, h.Contract+": "+h.Detail)
		}
		return fmt.Errorf("control: refused: %s", join(append(why, "nothing to pause")))
	}
	for _, h := range held {
		p.warn("%s: %s", h.Contract, h.Detail)
	}
	p.plan.Summary = "pause " + strings.Join(names(legs), " and ") + " and publish the evidence"
	p.run = func(ctx context.Context, x *exec) error {
		ev := evidence
		ev.AtMs, ev.CreditsHead = x.e.Clock.Now().UnixMilli(), x.e.Health.Head
		if x.e.Finalized != nil {
			ev.PolygonBlock = x.e.Finalized.Number.Uint64()
		}
		if err := x.e.Pub.PutEvidence(ev); err != nil {
			x.res.Note = "the evidence was not published: " + err.Error()
		}
		// neither leg holds the other back: the vault's pause is signed and sent first, and waited for after Token's
		var vaultLeg func() (string, error)
		if slices.ContainsFunc(legs, func(c PlannedCall) bool { return c.Contract != "Token" }) {
			vaultLeg = startVaultLeg(ctx, x.e)
		}
		for _, c := range legs {
			if c.Contract == "Token" {
				x.send(c, func() (string, error) { return "", loops.ManualPauseToken(ctx, x.e, reason) })
				continue
			}
			x.send(c, vaultLeg)
		}
		x.res.Sent = append(x.res.Sent, held...)
		return nil
	}
	return nil
}

// startVaultLeg signs the vault's pause on the newest finalized block there is and starts its send, in a time of their
// own; the leg it gives says what came of it.
func startVaultLeg(ctx context.Context, e *loops.Env) func() (string, error) {
	wait := loops.StartPause(ctx, e, func(own context.Context) error {
		if h, err := commonFinalized(own, e); err == nil {
			e.Finalized = h
		} else if e.Finalized == nil {
			return fmt.Errorf("the vault's pause cannot be signed now: %w", err)
		}
		// a read that fails does not stop the try
		if why, _, err := loops.VaultPauseBlock(own, e); err == nil && why != "" {
			return errors.New("not sent: " + why)
		}
		return nil
	})
	return func() (string, error) {
		err := wait()
		if errors.Is(err, loops.ErrPauseUnderWay) {
			own, done := e.OwnTime(ctx, time.Minute)
			defer done()
			return "", pauseUnderWay(own, e)
		}
		if err != nil {
			return "", err // nothing signed and why, outcome unknown, or what the send failed with
		}
		return "signed and sent; a source accepted it, the vault shows it once mined", nil
	}
}

// pauseUnderWay waits, within ctx, for the send of the vault's pause under way and says what it and the vault show.
// It is an error whatever they show: this command sent nothing.
func pauseUnderWay(ctx context.Context, e *loops.Env) error {
	const none = "not sent by this command: "
	over, err := e.Sends.Wait(ctx)
	switch {
	case !over:
		return errors.New(none + "another send of the vault's pause is still under way; read ctl status")
	case vaultShowsPause(ctx, e) && err != nil:
		return fmt.Errorf(none+"the vault shows a pause, and the send that was under way failed: %w", err)
	case vaultShowsPause(ctx, e):
		return errors.New(none + "the send that was under way is over and the vault shows the pause")
	case err != nil:
		return fmt.Errorf(none+"the send that was under way failed: %w; run it again if the vault is not paused", err)
	}
	return errors.New(none + "the send that was under way was taken; the vault shows it once mined")
}

// vaultShowsPause says whether the vault reads as paused, in the latest block where the reader gives it.
func vaultShowsPause(ctx context.Context, e *loops.Env) bool {
	if latest, ok := e.Vault.(interface {
		PausedLatest(context.Context) (bool, bool, error)
	}); ok {
		paused, _, err := latest.PausedLatest(ctx)
		return err == nil && paused
	}
	h, err := commonFinalized(ctx, e)
	if err != nil {
		return false
	}
	paused, _, err := e.Vault.Paused(ctx, h.Number.Uint64())
	return err == nil && paused
}

func commonFinalized(ctx context.Context, e *loops.Env) (*types.Header, error) {
	if e.Polygon == nil {
		return nil, errors.New("no Polygon source")
	}
	h, err := e.Polygon.CommonFinalized(ctx)
	if err != nil {
		return nil, fmt.Errorf("no finalized Polygon block: %w", err)
	}
	return h, nil
}

// finalized gives e the finalized block when the last cycle got none.
func finalized(ctx context.Context, e *loops.Env) error {
	if e.Finalized != nil {
		return nil
	}
	h, err := commonFinalized(ctx, e)
	if err == nil {
		e.Finalized = h
	}
	return err
}

func names(calls []PlannedCall) (out []string) {
	for _, c := range calls {
		out = append(out, c.Contract)
	}
	return out
}

// updateState is what a signature of the vault update kind is built on: its next nonce and what this relayer has signed
// for it.
func updateState(ctx context.Context, e *loops.Env, kind string) (string, error) {
	if err := finalized(ctx, e); err != nil {
		return "", fmt.Errorf("the vault's %s cannot be signed now: %w", kind, err)
	}
	nonce, err := loops.NextUpdateNonce(ctx, e, kind)
	if err != nil {
		return "", err
	}
	hash, _, ok, err := e.Store.VaultSig(kind, nonce)
	return fmt.Sprint(nonce, ok, common.Hash(hash)), err
}

// showSigned puts in the plan what the members have signed for (kind, nonce), and refuses m in the place of another
// message of this relayer unless the operator asked for that.
func (p *prepared) showSigned(ctx context.Context, e *loops.Env, kind string, nonce uint64, m eip712.Message) error {
	v, err := loops.ViewUpdate(ctx, e, kind, nonce, m)
	switch {
	case v.Other != "" && !p.plan.Op.Replace:
		return fmt.Errorf("control: refused: this relayer has signed another %s for nonce %d: %s. This one is: %s. The "+
			"vault takes one message for a nonce; with --replace this one takes the place of the signed one", kind, nonce,
			v.Other, v.Text)
	case v.Other != "":
		p.warn("this relayer has signed another %s for nonce %d: %s. It is replaced by: %s", kind, nonce, v.Other, v.Text)
	}
	if err != nil {
		p.warn("what the members have signed was not read: %v", err)
		return nil
	}
	differ := false
	for _, x := range v.Published {
		var who []string
		for _, a := range x.Signers {
			name := a.Hex()
			if a == e.Self.Signer {
				name += " (this relayer)"
			} else if !x.Same {
				differ = true
			}
			who = append(who, name)
		}
		p.plan.Published = append(p.plan.Published, fmt.Sprintf("%s %d: %s, signed by %s", kind, nonce, x.Text,
			strings.Join(who, ", ")))
	}
	if differ {
		p.warn("members have signed messages that differ from this one (%s): the vault counts the signatures of one "+
			"message only, so agree on one", v.Text)
	}
	if v.Silent > 0 {
		p.warn("the files of %d members could not be read: they may have signed another message", v.Silent)
	}
	return nil
}

// publishUpdate signs and publishes the vault update kind at its next nonce, as the last step of run.
func (p *prepared) publishUpdate(ctx context.Context, e *loops.Env, kind string,
	message func(nonce uint64) eip712.Message, args ...string) (PlannedCall, func(*exec), error) {
	if err := finalized(ctx, e); err != nil && e.Vault != nil {
		return PlannedCall{}, nil, fmt.Errorf("control: the vault's %s cannot be signed now: %w", kind, err)
	}
	nonce, err := loops.NextUpdateNonce(ctx, e, kind)
	if err != nil {
		return PlannedCall{}, nil, fmt.Errorf("control: %w", err)
	}
	if err := p.showSigned(ctx, e, kind, nonce, message(nonce)); err != nil {
		return PlannedCall{}, nil, err
	}
	sign := loops.SignAndPublish
	if p.plan.Op.Replace {
		sign = loops.ReplaceAndPublish
	}
	p.call(onPolygon, "vault", kind, append([]string{"nonce " + strconv.FormatUint(nonce, 10)}, args...)...)
	c := p.plan.Calls[len(p.plan.Calls)-1]
	return c, func(x *exec) {
		ok := x.send(c, func() (string, error) {
			return "signed and published; it is sent once enough members signed",
				sign(x.e, kind, nonce, message(nonce))
		})
		if ok {
			x.res.Sent[len(x.res.Sent)-1].Outcome = Published
		}
	}, nil
}

func (s *Service) unpause(ctx context.Context, e *loops.Env, p *prepared) error {
	token, vault, err := targetsOf(p.plan.Op)
	if err != nil {
		return err
	}
	unfounded := p.plan.Op.Unfounded
	var steps []func(context.Context, *exec)
	var parts []string
	p.state = pauseState
	if token && e.Ten.Token != nil {
		state, err := e.Ten.Token.Pause(ctx)
		if err != nil {
			return fmt.Errorf("control: %w", err)
		}
		if state.Kind == 0 {
			p.warn("Token is not paused")
		} else {
			p.verdict = func(_ context.Context, e *loops.Env) error {
				if ok, why := loops.MayUnpauseToken(e); !ok {
					return fmt.Errorf("control: refused: Token may not be unpaused: %s", why)
				}
				return nil
			}
			if err := p.verdict(ctx, e); err != nil {
				return err
			}
			p.call(onCredits, "Token", "approveUnpause", strconv.FormatUint(state.Nonce, 10),
				strconv.FormatBool(unfounded))
			c := p.plan.Calls[len(p.plan.Calls)-1]
			parts = append(parts, "approve the unpause of Token")
			steps = append(steps, func(ctx context.Context, x *exec) {
				x.send(c, func() (string, error) {
					return "", x.e.Ten.Token.ApproveUnpause(ctx, state.Nonce, unfounded)
				})
			})
		}
	}
	if vault && e.Vault != nil && e.Finalized != nil {
		paused, _, err := e.Vault.Paused(ctx, e.Finalized.Number.Uint64())
		if err != nil {
			return fmt.Errorf("control: %w", err)
		}
		if !paused {
			p.warn("the vault is not paused")
		} else {
			_, run, err := p.publishUpdate(ctx, e, "unpause",
				func(n uint64) eip712.Message { return eip712.Unpause{Nonce: n, Unfounded: unfounded} })
			if err != nil {
				if len(steps) > 0 {
					return fmt.Errorf("%w (--contract token approves the unpause of Token alone)", err)
				}
				return err
			}
			p.state = func(ctx context.Context, e *loops.Env) (string, error) {
				pause, err := pauseState(ctx, e)
				if err != nil {
					return "", err
				}
				signed, err := updateState(ctx, e, "unpause")
				return pause + "/" + signed, err
			}
			// shown, never refused: the founders may have to open the vault with a check still failing
			if w := watchdogWarning(e); w != "" {
				p.warn("%s", w)
			}
			parts = append(parts, "sign the vault's unpause")
			steps = append(steps, func(_ context.Context, x *exec) {
				w := watchdogWarning(x.e)
				run(x)
				if w != "" {
					x.res.Note = strings.TrimPrefix(x.res.Note+"; "+w, "; ")
				}
			})
		}
	}
	if len(steps) == 0 {
		return errors.New("control: nothing is paused that this asks to unpause")
	}
	p.plan.Summary = strings.Join(parts, " and ")
	p.run = func(ctx context.Context, x *exec) error {
		for _, step := range steps {
			step(ctx, x)
		}
		return nil
	}
	return nil
}

// watchdogWarning is what the vault's unpause is signed over, "" with a watchdog that passes.
func watchdogWarning(e *loops.Env) string {
	switch failing := loops.Failing(e); {
	case len(failing) > 0:
		return "the watchdog fails (" + strings.Join(failing, ", ") + "): the unpaused vault pays claims all the same"
	case !e.WatchdogOK:
		return "the watchdog did not complete: its checks are not known to pass"
	}
	return ""
}

// ---- votes and proposals ---------------------------------------------------------------------

func saveVote(x *exec, what string, id uint64, yes bool) {
	text, _ := json.Marshal(yesNo(yes))
	if err := x.e.Store.PutReport(voteReport(what, id), text); err != nil {
		x.res.Note = "the vote was sent; the store did not note it: " + err.Error()
	}
}

func yesNo(yes bool) string {
	if yes {
		return "yes"
	}
	return "no"
}

func (s *Service) voteApplication(ctx context.Context, e *loops.Env, p *prepared) error {
	id, yes := p.plan.Op.ID, p.plan.Op.Yes
	if e.Ten.Tally == nil {
		return errors.New("control: no Tally")
	}
	a, ok, err := e.Ten.Tally.Application(ctx, id)
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	p.plan.Summary = fmt.Sprintf("vote %s on application %d", yesNo(yes), id)
	if !ok {
		p.warn("Tally holds no application %d", id)
	} else {
		var view Application
		view.counted(a)
		p.plan.Summary += " (" + view.Counts() + ")"
		if view.Decided != "" {
			p.warn("Tally has decided this application: the contract refuses the vote")
		}
	}
	if rec, found, err := ownRecord(ctx, e); err == nil && found && rec.ID == id {
		p.warn("this is your own application: the contract refuses the vote")
	}
	p.state = func(ctx context.Context, e *loops.Env) (string, error) {
		a, ok, err := e.Ten.Tally.Application(ctx, id)
		return fmt.Sprint(ok, a.Status, a.Decided), err
	}
	p.plain("Tally", "voteApplication", func(ctx context.Context, x *exec) (string, error) {
		if err := x.e.Ten.Tally.VoteApplication(ctx, id, yes); err != nil {
			return "", err
		}
		saveVote(x, "application", id, yes)
		return "", nil
	}, strconv.FormatUint(id, 10), yesNo(yes))
	return nil
}

// proposalOf reads a proposal, sets the plan's state on its status and warns what the vault would say of it.
func (p *prepared) proposalOf(ctx context.Context, e *loops.Env, id uint64) (contracts.Proposal, error) {
	if e.Ten.Gov == nil {
		return contracts.Proposal{}, errors.New("control: no Gov")
	}
	prop, ok, err := e.Ten.Gov.Proposal(ctx, id)
	if err != nil {
		return prop, fmt.Errorf("control: %w", err)
	}
	p.state = func(ctx context.Context, e *loops.Env) (string, error) {
		prop, ok, err := e.Ten.Gov.Proposal(ctx, id)
		return fmt.Sprint(ok, prop.Status), err
	}
	if !ok {
		p.warn("Gov holds no proposal %d", id)
		return prop, nil
	}
	p.vaultWarnings(ctx, e, prop.Kind, prop.Value, id)
	return prop, nil
}

func (p *prepared) vaultWarnings(ctx context.Context, e *loops.Env, kind, value string, proposal uint64) {
	warnings, err := loops.VaultWarnings(ctx, e, kind, value, proposal)
	p.plan.Warnings = append(p.plan.Warnings, warnings...)
	if err != nil {
		p.warn("the vault's rules were not all read: %v", err)
	}
}

func (s *Service) voteProposal(ctx context.Context, e *loops.Env, p *prepared) error {
	id, yes := p.plan.Op.ID, p.plan.Op.Yes
	prop, err := p.proposalOf(ctx, e, id)
	if err != nil {
		return err
	}
	p.plan.Summary = fmt.Sprintf("vote %s on proposal %d (%s %s %s, %s)", yesNo(yes), id, prop.Kind, prop.Key,
		prop.Value, prop.Status)
	p.paramWarning(prop.Kind, prop.Key, prop.Value)
	p.plain("Gov", "vote", func(ctx context.Context, x *exec) (string, error) {
		answer, err := x.e.Ten.Gov.Vote(ctx, id, yes)
		if err == nil {
			saveVote(x, "proposal", id, yes)
		}
		return answer, err
	}, strconv.FormatUint(id, 10), yesNo(yes))
	return nil
}

func (s *Service) propose(ctx context.Context, e *loops.Env, p *prepared) error {
	kind, key, value := p.plan.Op.ProposalKind, p.plan.Op.Key, p.plan.Op.Value
	if e.Ten.Gov == nil || kind == "" {
		return errors.New("control: propose needs Gov and a kind")
	}
	p.plan.Summary = fmt.Sprintf("propose %s %q %q", kind, key, value)
	p.vaultWarnings(ctx, e, kind, value, loops.NoProposal)
	p.paramWarning(kind, key, value)
	if kind == "reserve" && strings.HasPrefix(value, "reimburse|") {
		at, err := loops.ReimbursedLately(e, key)
		switch {
		case err != nil:
			p.warn("whether %s was reimbursed lately was not read: %v", key, err)
		case at != 0:
			p.warn("a reimbursement of %s was executed on %s: Gov takes no second one for %s", key, when(at), lockDays)
		}
	}
	p.plain("Gov", "propose", func(ctx context.Context, x *exec) (string, error) {
		id, err := x.e.Ten.Gov.Propose(ctx, kind, key, value)
		if err != nil {
			return "", err
		}
		return "proposal " + strconv.FormatUint(id, 10), nil
	}, kind, key, value)
	return nil
}

func (s *Service) execute(ctx context.Context, e *loops.Env, p *prepared) error {
	id := p.plan.Op.ID
	prop, err := p.proposalOf(ctx, e, id)
	if err != nil {
		return err
	}
	p.plan.Summary = fmt.Sprintf("execute proposal %d (%s %s %s, %s)", id, prop.Kind, prop.Key, prop.Value,
		prop.Status)
	p.plain("Gov", "execute", func(ctx context.Context, x *exec) (string, error) {
		return x.e.Ten.Gov.Execute(ctx, id)
	}, strconv.FormatUint(id, 10))
	return nil
}

func (s *Service) attachReserveList(ctx context.Context, e *loops.Env, p *prepared) error {
	id, payload := p.plan.Op.ID, p.plan.Op.Payload
	if e.Ten.Gov == nil || payload == "" {
		return errors.New("control: attach-reserve-list needs Gov and a list")
	}
	p.plan.Summary = fmt.Sprintf("attach a list of %d bytes to proposal %d", len(payload), id)
	p.plain("Gov", "attachReserveList", func(ctx context.Context, x *exec) (string, error) {
		return "", x.e.Ten.Gov.AttachReserveList(ctx, id, payload)
	}, strconv.FormatUint(id, 10), payload)
	return nil
}

// ---- Exchange, Bonds, Registry ---------------------------------------------------------------

func key58(s string) ([32]byte, error) {
	b, err := base58.Decode(s)
	if err != nil || len(b) != 32 {
		return [32]byte{}, fmt.Errorf("control: %q is not a base58 wallet", s)
	}
	return [32]byte(b), nil
}

func (s *Service) deliverCS(ctx context.Context, e *loops.Env, p *prepared) error {
	wallet := e.Self.NodeWallet
	if p.plan.Op.Wallet != "" {
		var err error
		if wallet, err = key58(p.plan.Op.Wallet); err != nil {
			return err
		}
	}
	if e.Ten.Exchange == nil {
		return errors.New("control: no Exchange")
	}
	v, err := e.Ten.Exchange.CsClaimable(ctx, wallet)
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	p.plan.Summary = fmt.Sprintf("deliver %s CS that Exchange holds for %s", v, b58(wallet))
	if v == 0 {
		p.warn("Exchange holds nothing for this wallet")
	}
	p.state = func(ctx context.Context, e *loops.Env) (string, error) {
		v, err := e.Ten.Exchange.CsClaimable(ctx, wallet)
		return v.String(), err
	}
	p.plain("Exchange", "deliverCs", func(ctx context.Context, x *exec) (string, error) {
		return "", x.e.Ten.Exchange.DeliverCs(ctx, wallet)
	}, b58(wallet))
	return nil
}

// bond is this node wallet's bond, and sets the plan's state on it.
func (p *prepared) bond(ctx context.Context, e *loops.Env) (contracts.Bond, bool, error) {
	if e.Ten.Bonds == nil {
		return contracts.Bond{}, false, errors.New("control: no Bonds")
	}
	b, ok, err := e.Ten.Bonds.Bond(ctx, e.Self.NodeWallet)
	if err != nil {
		return b, ok, fmt.Errorf("control: %w", err)
	}
	p.state = bondState
	return b, ok, nil
}

func bondState(ctx context.Context, e *loops.Env) (string, error) {
	b, ok, err := e.Ten.Bonds.Bond(ctx, e.Self.NodeWallet)
	return fmt.Sprint(ok, b.BindNonce, b.Locked, b.ExitNonce, b.ClearedExitNonce, b.SlashID), err
}

func (p *prepared) needsClear(b contracts.Bond, ok bool) {
	switch {
	case !ok:
		p.warn("Bonds holds no bond of this node wallet")
	case b.Locked && (b.ExitNonce < 0 || b.ClearedExitNonce != b.ExitNonce):
		p.warn("no BondClear of this exit is applied: Bonds refuses until it is")
	}
}

func (s *Service) withdrawBond(ctx context.Context, e *loops.Env, p *prepared) error {
	b, ok, err := p.bond(ctx, e)
	if err != nil {
		return err
	}
	p.needsClear(b, ok)
	p.plan.Summary = fmt.Sprintf("withdraw the bond of %s CS", b.BondCS)
	p.plain("Bonds", "withdrawBond", func(ctx context.Context, x *exec) (string, error) {
		return "", x.e.Ten.Bonds.WithdrawBond(ctx)
	})
	return nil
}

func (s *Service) releaseExcess(ctx context.Context, e *loops.Env, p *prepared) error {
	b, ok, err := p.bond(ctx, e)
	if err != nil {
		return err
	}
	p.needsClear(b, ok)
	p.plan.Summary = "release what the bond holds above what it must"
	node := e.Self.NodeWallet
	p.plain("Bonds", "releaseExcessBond", func(ctx context.Context, x *exec) (string, error) {
		return "", x.e.Ten.Bonds.ReleaseExcessBond(ctx, node)
	}, b58(node))
	return nil
}

func (s *Service) withdrawDeposit(_ context.Context, e *loops.Env, p *prepared) error {
	if e.Ten.Bonds == nil {
		return errors.New("control: no Bonds")
	}
	p.plan.Summary = "withdraw the bond deposit that is not bound"
	p.plain("Bonds", "withdrawBondDeposit", func(ctx context.Context, x *exec) (string, error) {
		return "", x.e.Ten.Bonds.WithdrawBondDeposit(ctx)
	})
	return nil
}

func (s *Service) lockBond(ctx context.Context, e *loops.Env, p *prepared) error {
	b, ok, err := p.bond(ctx, e)
	if err != nil {
		return err
	}
	if !ok {
		p.warn("Bonds holds no bond of this node wallet")
	}
	// a locked bond is reachable by whoever linked Bonds: checked now and again right before sending
	p.verdict = func(ctx context.Context, e *loops.Env) error {
		bridge, err := key58(e.Cfg.Contracts.Registry)
		if err != nil || e.Ten.Registry == nil {
			return fmt.Errorf("control: no Registry to check Bonds' genesis against: %v", err)
		}
		if err := (loops.BondsGenesis{Bonds: e.Ten.Bonds, Registry: e.Ten.Registry, Store: e.Store, Pub: e.Pub,
			Bridge: bridge}).Check(ctx, true); err != nil {
			return fmt.Errorf("control: refused: %w", err)
		}
		return nil
	}
	if err := p.verdict(ctx, e); err != nil {
		return err
	}
	p.plan.Summary = fmt.Sprintf("lock the bond of %s CS: only an exit frees it", b.BondCS)
	p.plain("Bonds", "lockBond", func(ctx context.Context, x *exec) (string, error) {
		return "", x.e.Ten.Bonds.LockBond(ctx)
	})
	return nil
}

// record is this node wallet's Registry record, and sets the plan's state on it.
func (p *prepared) record(ctx context.Context, e *loops.Env) (contracts.Relayer, error) {
	rec, ok, err := ownRecord(ctx, e)
	if err != nil {
		return rec, err
	}
	if !ok {
		return rec, errors.New("control: Registry holds no record of this node wallet")
	}
	p.state = func(ctx context.Context, e *loops.Env) (string, error) {
		rec, _, err := ownRecord(ctx, e)
		if err != nil || e.Ten.Bonds == nil {
			return "", err
		}
		b, err := bondState(ctx, e)
		return fmt.Sprint(rec.ID, rec.Status, rec.BindNonce, rec.CsReturn, rec.EvmSigner, rec.SignatureURL, b), err
	}
	return rec, nil
}

func (s *Service) setSignatureURL(ctx context.Context, e *loops.Env, p *prepared) error {
	url := p.plan.Op.URL
	rec, err := p.record(ctx, e)
	if err != nil {
		return err
	}
	if url == "" {
		return errors.New("control: set-signature-url needs a URL")
	}
	p.plan.Summary = fmt.Sprintf("set the signature URL from %s to %s", rec.SignatureURL, url)
	p.plain("Registry", "setSignatureUrl", func(ctx context.Context, x *exec) (string, error) {
		return "", x.e.Ten.Registry.SetSignatureURL(ctx, url)
	}, url)
	return nil
}

func (s *Service) cancelApplication(ctx context.Context, e *loops.Env, p *prepared) error {
	rec, err := p.record(ctx, e)
	if err != nil {
		return err
	}
	if rec.Status != contracts.RelayerApplied {
		p.warn("the record is %s: only an application, 7 days old, is cancelled", statusName(rec.Status))
	}
	p.plan.Summary = fmt.Sprintf("cancel application %d", rec.ID)
	p.plain("Registry", "cancelApplication", func(ctx context.Context, x *exec) (string, error) {
		return "", x.e.Ten.Registry.CancelApplication(ctx)
	})
	return nil
}

func (s *Service) appeal(_ context.Context, e *loops.Env, p *prepared) error {
	id := p.plan.Op.ID
	hash, err := hexutil.Decode(p.plan.Op.Value)
	if err != nil || len(hash) != 32 || e.Ten.Bonds == nil {
		return errors.New("control: appeal needs Bonds and the 32-byte hash of the evidence")
	}
	p.plan.Summary = fmt.Sprintf("appeal against slash %d with the evidence of hash %s", id, p.plan.Op.Value)
	p.warn("publish the evidence file itself where the voters can read it: the chain keeps only its hash")
	p.plain("Bonds", "appeal", func(ctx context.Context, x *exec) (string, error) {
		return "", x.e.Ten.Bonds.Appeal(ctx, id, [32]byte(hash))
	}, strconv.FormatUint(id, 10), p.plan.Op.Value)
	return nil
}

func (s *Service) returnSlash(_ context.Context, e *loops.Env, p *prepared) error {
	id := p.plan.Op.ID
	if e.Ten.Bonds == nil {
		return errors.New("control: no Bonds")
	}
	p.plan.Summary = fmt.Sprintf("return what slash %d took, as its appeal was upheld", id)
	p.plain("Bonds", "returnSlash", func(ctx context.Context, x *exec) (string, error) {
		return "", x.e.Ten.Bonds.ReturnSlash(ctx, id)
	}, strconv.FormatUint(id, 10))
	return nil
}

// payReserve sends every entry of an executed reserve list. getReserve says how many are paid, not which: an entry
// paid already is refused as such, and the others do not wait for it.
func (s *Service) payReserve(ctx context.Context, e *loops.Env, p *prepared) error {
	id := p.plan.Op.ID
	if e.Ten.Bonds == nil {
		return errors.New("control: no Bonds")
	}
	reserve, err := e.Ten.Bonds.Reserve(ctx)
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	i := slices.IndexFunc(reserve.Payouts, func(x contracts.ReservePayout) bool { return x.ProposalID == id })
	if i < 0 {
		return fmt.Errorf("control: Bonds lists no unpaid reserve list of proposal %d", id)
	}
	list := reserve.Payouts[i]
	if list.Entries > maxReserveEntries {
		return fmt.Errorf("control: a reserve list of %d entries", list.Entries)
	}
	p.plan.Summary = fmt.Sprintf("pay reserve list %d: %d of %d entries are paid; every entry is sent", id, list.Paid,
		list.Entries)
	for n := range int(list.Entries) {
		p.call(onCredits, "Bonds", "payReserve", strconv.FormatUint(id, 10), strconv.Itoa(n))
	}
	calls := slices.Clone(p.plan.Calls)
	p.run = func(ctx context.Context, x *exec) error {
		var uncovered []string
		for n, c := range calls {
			before := x.res.Refusal
			if x.send(c, func() (string, error) { return "", x.e.Ten.Bonds.PayReserve(ctx, id, n) }) {
				continue
			}
			out := &x.res.Sent[len(x.res.Sent)-1]
			switch {
			case strings.Contains(out.Detail, "state: payout"):
				out.Detail, x.res.Refusal = "already paid", before
			case strings.Contains(out.Detail, "state: reserve"):
				uncovered = append(uncovered, "entry "+strconv.Itoa(n))
			}
		}
		if len(uncovered) > 0 {
			x.res.Note = "the free reserve does not cover " + strings.Join(uncovered, ", ")
		}
		return nil
	}
	return nil
}

// ---- what the Polygon wallet signs -----------------------------------------------------------

func chainID(e *loops.Env) *big.Int { return new(big.Int).SetUint64(e.Cfg.Polygon.ChainID) }

func (s *Service) leave(ctx context.Context, e *loops.Env, p *prepared) error {
	rec, err := p.record(ctx, e)
	if err != nil {
		return err
	}
	bridge, err := key58(e.Cfg.Contracts.Registry)
	if err != nil {
		return err
	}
	if err := p.keepEpoch(ctx, e); err != nil {
		return err
	}
	noSig := p.plan.Op.NoWalletSig
	node, nonce := e.Self.NodeWallet, rec.BindNonce
	bond, bonded, err := e.Ten.Bonds.Bond(ctx, node)
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	if !noSig && bonded && bond.BindNonce >= nonce {
		p.warn("Bonds has taken nonce %d already (a change that did not reach Registry) and refuses a Leave with it: "+
			"run set-return with your present wallet first", nonce)
	}
	p.plan.Summary = fmt.Sprintf("leave: relayer %d stops being a member", rec.ID)
	if n := len(e.View.Copies[cert.TargetRegistry].Members); n < 3 {
		p.warn("the set would fall below 2 members: Registry refuses")
	}
	if noSig {
		p.warn("without the wallet's signature Registry takes a leave only after 180 days of inactivity")
	} else {
		if err := p.typed(eip712.BindDomain(chainID(e)), eip712.Leave{NodeWallet: node, ChainID: chainID(e),
			CreditsContract: bridge, Nonce: nonce}, rec.EvmWallet); err != nil {
			return err
		}
	}
	var bondsCall PlannedCall
	if !noSig && bonded {
		p.call(onCredits, "Bonds", "leaveBond", b58(node), strconv.FormatUint(nonce, 10))
		bondsCall = p.plan.Calls[len(p.plan.Calls)-1]
	}
	p.call(onCredits, "Registry", "leave")
	registryCall := p.plan.Calls[len(p.plan.Calls)-1]
	p.run = func(ctx context.Context, x *exec) error {
		if bondsCall.Method != "" {
			left := func() bool {
				b, ok, err := x.e.Ten.Bonds.Bond(ctx, node)
				return err == nil && ok && b.ExitNonce >= 0
			}
			ok := x.send(bondsCall, func() (string, error) {
				err := x.e.Ten.Bonds.LeaveBond(ctx, node, nonce, x.sig)
				if errors.Is(err, contracts.ErrRefused) && left() {
					return "Bonds shows the exit already", nil
				}
				return "", err
			})
			if !ok {
				return nil
			}
		}
		x.send(registryCall, func() (string, error) {
			var sig []byte
			if !noSig {
				sig = x.sig[:]
			}
			return "", x.e.Ten.Registry.Leave(ctx, sig)
		})
		return nil
	}
	return nil
}

// midEpoch is what every leave says.
const midEpoch = "Leaving in the middle of an epoch gives up that epoch: its rewards go to the members at its close."

// keepEpoch refuses a leave that gives up, or may give up, an ended epoch, unless the operator says so: when the
// plan is made and again when it runs, for an epoch may end in between.
func (p *prepared) keepEpoch(ctx context.Context, e *loops.Env) error {
	check := func(ctx context.Context, e *loops.Env) error {
		ep, atStake, err := e.EpochAtStake(ctx)
		switch {
		case err != nil:
			return fmt.Errorf("control: whether an ended epoch is still unpaid cannot be read (%w). If one is, leaving "+
				"now gives up your share of its rewards and your delegators' shares. %s Try again, or add "+
				"--give-up-epoch to leave all the same", err, midEpoch)
		case atStake:
			return fmt.Errorf("control: epoch %d has ended and is not closed yet: leaving now gives up your share of its "+
				"rewards and your delegators' shares of it. The close normally follows shortly after the end (2 days "+
				"after it when an input is missing): run this command again then; getAccounting(%d) of Rewards "+
				"shows \"closed\":1. %s To leave all the same, add --give-up-epoch", ep, ep, midEpoch)
		}
		return nil
	}
	err := check(ctx, e)
	switch {
	case p.plan.Op.GiveUpEpoch:
		if err != nil {
			p.warn("%s", strings.TrimPrefix(err.Error(), "control: "))
		}
	case err != nil:
		return err
	default:
		p.verdict = check
	}
	p.warn("%s", midEpoch)
	return nil
}

// bindBoth is the plan of a change the wallet and the signing key sign as a Bind: Bonds first, then Registry. With
// inBonds, Bonds took it before and Registry's call alone is missing.
func (p *prepared) bindBoth(e *loops.Env, rec contracts.Relayer, csReturn [32]byte, signer common.Address, inBonds bool,
	sign func([32]byte) ([65]byte, error), method string, registry func(context.Context, *exec, [65]byte) error) error {
	bridge, err := key58(e.Cfg.Contracts.Registry)
	if err != nil {
		return err
	}
	bind := eip712.Bind{NodeWallet: e.Self.NodeWallet, EvmWallet: rec.EvmWallet, EvmSigner: signer,
		CsReturn: csReturn, ChainID: chainID(e), CreditsContract: bridge, Nonce: rec.BindNonce}
	domain := eip712.BindDomain(chainID(e))
	if err := p.typed(domain, bind, rec.EvmWallet); err != nil {
		return err
	}
	signerSig, err := sign(eip712.Digest(domain, bind))
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	node := e.Self.NodeWallet
	bondsCall := PlannedCall{Chain: onCredits, Contract: "Bonds", Method: "bindUpdate", Args: []string{b58(node),
		signer.Hex(), b58(csReturn), strconv.FormatUint(bind.Nonce, 10)}}
	if !inBonds {
		p.plan.Calls = append(p.plan.Calls, bondsCall)
	}
	p.call(onCredits, "Registry", method)
	registryCall := p.plan.Calls[len(p.plan.Calls)-1]
	p.run = func(ctx context.Context, x *exec) error {
		shows := func() bool {
			k, ok, err := x.e.Ten.Bonds.Key(ctx, signer)
			b, has, berr := x.e.Ten.Bonds.Bond(ctx, node)
			return err == nil && berr == nil && ok && has && k.NodeWallet == node && b.CsReturn == csReturn
		}
		ok := inBonds || x.send(bondsCall, func() (string, error) {
			err := x.e.Ten.Bonds.BindUpdate(ctx, contracts.BindArgs{NodeWallet: node, EvmWallet: rec.EvmWallet,
				EvmSigner: signer, CsReturn: csReturn, Nonce: bind.Nonce, WalletSig: x.sig, SignerSig: signerSig[:]})
			if errors.Is(err, contracts.ErrRefused) && shows() {
				return "Bonds holds these values already", nil
			}
			return "", err
		})
		if ok {
			x.send(registryCall, func() (string, error) { return "", registry(ctx, x, signerSig) })
		}
		return nil
	}
	return nil
}

func (s *Service) setReturn(ctx context.Context, e *loops.Env, p *prepared) error {
	to, err := key58(p.plan.Op.CsReturn)
	if err != nil {
		return err
	}
	rec, err := p.record(ctx, e)
	if err != nil {
		return err
	}
	if e.Signer == nil || e.Signer.Address() != rec.EvmSigner {
		return fmt.Errorf("control: the configured signing key is not the record's signer %s", rec.EvmSigner.Hex())
	}
	p.plan.Summary = fmt.Sprintf("set the CS return wallet from %s to %s", b58(rec.CsReturn), b58(to))
	return p.bindBoth(e, rec, to, rec.EvmSigner, false, e.SignerFor(loops.ForOperator).SignDigest, "setRelayerReturn",
		func(ctx context.Context, x *exec, _ [65]byte) error {
			return x.e.Ten.Registry.SetRelayerReturn(ctx, to, x.sig)
		})
}

func (s *Service) rotateSigner(ctx context.Context, e *loops.Env, p *prepared) error {
	path := p.plan.Op.NewSignerKeyFile
	if err := keys.CheckIsolation(e.Cfg.Keys, []string{path}, uid(), s.opts.Lookup); err != nil {
		return fmt.Errorf("control: the new key: %w", err)
	}
	k, err := keys.LoadECKey(path)
	if err != nil {
		return fmt.Errorf("control: the new key: %w", err)
	}
	rec, err := p.record(ctx, e)
	if err != nil {
		return err
	}
	signer := k.Address()
	if signer == rec.EvmSigner {
		return errors.New("control: that is the signing key the record already holds")
	}
	// Bonds takes the key first and keeps it for good: what Registry would refuse is refused before
	p.verdict = func(ctx context.Context, e *loops.Env) error { return mayRotate(ctx, e, signer) }
	if err := p.verdict(ctx, e); err != nil {
		return err
	}
	inBonds, err := boundInBonds(ctx, e, rec, signer)
	if err != nil {
		return err
	}
	if inBonds {
		p.warn("Bonds holds the new key already: only Registry's half of the rotation is sent")
	}
	p.warn("go on with the old key until relayer ctl status says that every contract and the vault hold the new one; "+
		"then set polygon.signer_key_file to %s and restart relayer run", path)
	p.plan.Summary = fmt.Sprintf("rotate the signing key from %s to %s", rec.EvmSigner.Hex(), signer.Hex())
	err = p.bindBoth(e, rec, rec.CsReturn, signer, inBonds, k.SignDigest, "rotateSigner",
		func(ctx context.Context, x *exec, signerSig [65]byte) error {
			return x.e.Ten.Registry.RotateSigner(ctx, signer, x.sig, signerSig)
		})
	both := p.run
	p.run = func(ctx context.Context, x *exec) error {
		if err := both(ctx, x); err != nil {
			return err
		}
		if last := x.res.Sent[len(x.res.Sent)-1]; last.Contract == "Registry" {
			note := halfRotated
			if last.Outcome == Sent {
				note = keyNote(ctx, x.e, signer)
			}
			x.res.Note = strings.TrimPrefix(x.res.Note+"; "+note, "; ")
		}
		return nil
	}
	return err
}

const halfRotated = "Bonds holds the new key, and Registry's half did not go through: until it does, what this relayer " +
	"signs is not of its bond's current key. Read relayer ctl status and run the same command again: it sends " +
	"Registry's half alone"

// keyNote says who holds this relayer with another key than key, its record's, and whether to restart with it now.
func keyNote(ctx context.Context, e *loops.Env, key common.Address) string {
	missing, unread := loops.WithoutKey(ctx, e, key)
	if len(missing)+len(unread) == 0 {
		return fmt.Sprintf("every contract and the vault hold the signing key %s of the record: set "+
			"polygon.signer_key_file to its file and restart now", key.Hex())
	}
	out := fmt.Sprintf("the signing key %s of the record is not the one in use, which goes on for now", key.Hex())
	if len(missing) > 0 {
		out += "; not held yet by " + strings.Join(missing, ", ")
	}
	if len(unread) > 0 {
		out += "; not read: " + strings.Join(unread, ", ")
	}
	return out + ". relayer ctl status says when to restart with it"
}

// The bounds of Registry's rotateSigner.
const (
	maxRecordKeys = 16
	maxSignerKeys = 2048
	divergentMs   = 7 * 24 * 3_600_000
	divergesAlone = 4 // the inactiveReasons of a divergence and nothing else
)

// mayRotate checks, read fresh, what Registry checks of a rotation to signer (Outer.rotateSigner, checkRotate).
func mayRotate(ctx context.Context, e *loops.Env, signer common.Address) error {
	refuse := func(format string, a ...any) error {
		return fmt.Errorf("control: Registry would refuse the rotation, so nothing is sent: "+format, a...)
	}
	reg := e.Ten.Registry
	raw, err := reg.StateRaw(ctx)
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	state, used, err := contracts.ParseRegistryKeys(raw)
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	if state != "Normal" {
		return refuse("it is in %s, and rotates a signer only in Normal", state)
	}
	list, err := reg.Relayers(ctx)
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	var rec contracts.Relayer
	found, members := false, 0
	for _, r := range list {
		if r.NodeWallet == e.Self.NodeWallet {
			rec, found = r, true
		}
		if r.Status == contracts.RelayerActive || r.Status == contracts.RelayerInactive &&
			r.InactiveReasons == divergesAlone && e.View.NowMs < r.InactiveSinceMs+divergentMs {
			members++
		}
	}
	switch {
	case !found:
		return refuse("it holds no record of this node wallet")
	case rec.Status != contracts.RelayerActive && rec.Status != contracts.RelayerInactive:
		return refuse("the record is %s, and only an Active or Inactive relayer rotates its signer", statusName(rec.Status))
	case rec.Keys >= maxRecordKeys:
		return refuse("a record takes at most %d keys, and this one has had them", maxRecordKeys)
	case used >= maxSignerKeys:
		return refuse("the signer sets have had %d keys, the most it takes", used)
	}
	last, err := reg.CopySet(ctx, -1)
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	if members < 2 && slices.ContainsFunc(last.Members, func(m cert.Member) bool { return m.NodeWallet == rec.NodeWallet }) {
		return refuse("no set of 2 members could be recorded with the new key")
	}
	// a key serves once: it is not that of a record, or of a set that was, nor a relayer's Polygon wallet
	const before = "the new key was registered before"
	for _, r := range list {
		if r.EvmWallet == signer {
			return refuse("the new key is the Polygon wallet of a relayer")
		}
		if r.EvmSigner == signer {
			return refuse(before)
		}
		for k := range min(r.Keys, maxRecordKeys) {
			b, ok, err := reg.Bind(ctx, r.ID, k)
			if err != nil {
				return fmt.Errorf("control: %w", err)
			}
			if ok && b.EvmSigner == signer {
				return refuse(before)
			}
		}
	}
	if e.Ten.Custody == nil {
		return nil
	}
	// Custody keeps the keys of every set, those of relayers that left included
	history, err := loops.SignerHistory(ctx, e)
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	if slices.ContainsFunc(history, func(h contracts.HistoryRec) bool { return h.Signer == signer }) {
		return refuse(before)
	}
	return nil
}

// boundInBonds reports that Bonds holds signer as the current key of this relayer's bond, from a rotation Registry did
// not take. An error says that Bonds would not make signer the current key.
func boundInBonds(ctx context.Context, e *loops.Env, rec contracts.Relayer, signer common.Address) (bool, error) {
	k, bound, err := e.Ten.Bonds.Key(ctx, signer)
	if err != nil {
		return false, fmt.Errorf("control: %w", err)
	}
	if bound {
		if k.NodeWallet != rec.NodeWallet || k.Until != 0 {
			return false, errors.New("control: Bonds has had the new key before, and takes a key once: make another")
		}
		return true, nil
	}
	old, held, err := e.Ten.Bonds.Key(ctx, rec.EvmSigner)
	if err != nil {
		return false, fmt.Errorf("control: %w", err)
	}
	b, has, err := e.Ten.Bonds.Bond(ctx, rec.NodeWallet)
	if err != nil {
		return false, fmt.Errorf("control: %w", err)
	}
	// Bonds took another key with this nonce: a third one would be recorded there without becoming the current one
	if held && has && old.Until != 0 && b.BindNonce >= rec.BindNonce {
		return false, errors.New("control: Bonds holds the key of an earlier rotation that Registry did not take: give " +
			"that key file again to complete it. If that key is lost, run set-return first, with the present CS return " +
			"wallet: it moves the nonce on")
	}
	return false, nil
}

// ---- what the signing key publishes ----------------------------------------------------------

// addresses reads the members of a vault message: at least one, none zero, none twice.
func addresses(list []string) ([]common.Address, error) {
	var out []common.Address
	for _, s := range list {
		if !common.IsHexAddress(s) || common.HexToAddress(s) == (common.Address{}) {
			return nil, fmt.Errorf("control: %q is not a Polygon address", s)
		}
		out = append(out, common.HexToAddress(s))
	}
	slices.SortFunc(out, func(a, b common.Address) int { return bytes.Compare(a[:], b[:]) })
	if len(out) == 0 || len(slices.Compact(slices.Clone(out))) != len(out) {
		return nil, errors.New("control: give each address once, and at least one")
	}
	return out, nil
}

func (p *prepared) signVault(ctx context.Context, e *loops.Env, kind string, list []common.Address,
	message func(uint64) eip712.Message) error {
	var text []string
	for _, a := range list {
		text = append(text, a.Hex())
	}
	c, run, err := p.publishUpdate(ctx, e, kind, message, text...)
	if err != nil {
		return err
	}
	p.plan.Summary = fmt.Sprintf("sign %s (%s): %s", kind, c.Args[0], strings.Join(text, ", "))
	p.state = func(ctx context.Context, e *loops.Env) (string, error) { return updateState(ctx, e, kind) }
	p.run = func(_ context.Context, x *exec) error { run(x); return nil }
	return nil
}

func (s *Service) signWhitelist(ctx context.Context, e *loops.Env, p *prepared) error {
	list, err := addresses(p.plan.Op.Members)
	if err != nil {
		return err
	}
	return p.signVault(ctx, e, "whitelist", list,
		func(n uint64) eip712.Message { return eip712.Whitelist{Nonce: n, Whitelist: list} })
}

func oneAddress(p *prepared) (common.Address, []common.Address, error) {
	list, err := addresses(p.plan.Op.Members)
	if err != nil || len(list) != 1 {
		return common.Address{}, nil, errors.Join(errors.New("control: give one founder's address"), err)
	}
	return list[0], list, nil
}

func (s *Service) signRemoval(ctx context.Context, e *loops.Env, p *prepared) error {
	founder, list, err := oneAddress(p)
	if err != nil {
		return err
	}
	return p.signVault(ctx, e, "founderremoval", list,
		func(n uint64) eip712.Message { return eip712.FounderRemoval{Nonce: n, Founder: founder} })
}

func (s *Service) signRemovalCancel(ctx context.Context, e *loops.Env, p *prepared) error {
	founder, list, err := oneAddress(p)
	if err != nil {
		return err
	}
	return p.signVault(ctx, e, "founderremovalcancel", list,
		func(n uint64) eip712.Message { return eip712.FounderRemovalCancel{Nonce: n, Founder: founder} })
}

// ---- certificates ----------------------------------------------------------------------------

func (s *Service) resend(ctx context.Context, e *loops.Env, p *prepared) error {
	channel := p.plan.Op.Channel
	if e.Pipe == nil {
		return errors.New("control: no pipeline")
	}
	ctx, cancel := context.WithTimeout(ctx, readingLimit)
	defer cancel()
	channels, err := loops.ChannelNames(ctx, e)
	if !slices.Contains(channels, channel) {
		return errors.Join(fmt.Errorf("control: the getters list no channel %q; they list %s", channel,
			strings.Join(channels, ", ")), err)
	}
	wanted := p.plan.Op.Keys
	if len(wanted) == 0 {
		if wanted, err = loops.MissingKeys(ctx, e, channel); err != nil {
			return fmt.Errorf("control: %w", err)
		}
	}
	if len(wanted) == 0 {
		return fmt.Errorf("control: channel %s misses nothing", channel)
	}
	p.plan.Op.Keys = wanted
	shown := wanted
	if len(shown) > 10 {
		shown = shown[:10]
	}
	p.plan.Summary = fmt.Sprintf("send again %d certificates of channel %s: %s", len(wanted), channel,
		strings.Join(shown, ", "))
	p.call(inPipeline, "pipeline", "resend", append([]string{channel}, shown...)...)
	c := p.plan.Calls[0]
	p.run = func(ctx context.Context, x *exec) error {
		ctx, cancel := context.WithTimeout(ctx, readingLimit)
		defer cancel()
		x.send(c, func() (string, error) {
			if x.e.Bind != nil {
				ctx = x.e.Bind(ctx)
			}
			n, err := x.e.Pipe.Resend(ctx, channel, wanted)
			x.res.Requeued = n
			return fmt.Sprintf("%d queued again", n), err
		})
		return nil
	}
	return nil
}

// why runs a refused relay again on a replayed copy of the target, to show the contract's own words (Decision 36).
func (s *Service) why(ctx context.Context, e *loops.Env, p *prepared) error {
	typeName, key, targetName := p.plan.Op.ProposalKind, p.plan.Op.Key, p.plan.Op.Value
	var ty cert.Type
	var target cert.Target
	found := false
	for t := cert.SignerSet; t <= cert.MintOrder; t++ {
		if strings.EqualFold(t.Name(), typeName) {
			ty, found = t, true
		}
	}
	for t := cert.TargetToken; t <= cert.TargetRewards; t++ {
		if strings.EqualFold(t.String(), targetName) {
			target = t
		}
	}
	if !found || target == 0 || e.Pipe == nil {
		return fmt.Errorf("control: why needs a certificate type, its key and a target contract, not %q %q", typeName,
			targetName)
	}
	signed, rec, queued, err := e.Pipe.Refused(ty, key, target, e.View.Copies[target].Members)
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	if !queued {
		return fmt.Errorf("control: %s %s is not queued for %s", ty.Name(), key, target)
	}
	p.plan.Summary = fmt.Sprintf("%s %s at %s: %d refusals, last answer %q", ty.Name(), key, target, rec.Refusals,
		rec.Answer)
	replayer := s.host.Replayer()
	if replayer == nil {
		p.warn("this relayer has no replayer (no executor configured): the contract's words cannot be read")
		return nil
	}
	method, params, err := contracts.RelayCall(signed)
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	contract, err := targetKey(e, target)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, readingLimit)
	defer cancel()
	message, ok, err := replayer.Try(ctx, contract, e.Self.NodeWallet, method, params, e.View.NowMs)
	switch {
	case err != nil:
		p.warn("the replay did not end: %v", err)
	case ok:
		p.plan.Summary += "; run again on the replayed contract it is taken now"
	default:
		p.plan.Summary += "; the contract says: " + message
	}
	return nil
}

func targetKey(e *loops.Env, t cert.Target) ([32]byte, error) {
	c := e.Cfg.Contracts
	return key58(map[cert.Target]string{cert.TargetToken: c.Token, cert.TargetCustody: c.Custody,
		cert.TargetExchange: c.Exchange, cert.TargetRegistry: c.Registry, cert.TargetAttest: c.Attest,
		cert.TargetTally: c.Tally, cert.TargetGov: c.Gov, cert.TargetBonds: c.Bonds, cert.TargetMint: c.Mint,
		cert.TargetRewards: c.Rewards}[t])
}

// proveFalseClaim proves in Custody, with signatures given by hand, a claim no record matches: one that the relayer
// could not attribute by itself.
func (s *Service) proveFalseClaim(ctx context.Context, e *loops.Env, p *prepared) error {
	var file publish.ClaimFile
	if err := json.Unmarshal([]byte(p.plan.Op.Payload), &file); err != nil {
		return errors.New("control: not a claim file")
	}
	claim, err := loops.ParseClaim(file)
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	if len(p.plan.Op.Members) == 0 || len(p.plan.Op.Members) > 64 || e.Ten.Custody == nil {
		return errors.New("control: give between 1 and 64 signatures")
	}
	records, err := e.Ten.Registry.Relayers(ctx)
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	var proofs []contracts.Proof
	var calls []PlannedCall
	var whose []string
	for _, text := range p.plan.Op.Members {
		raw, err := hexutil.Decode(text)
		if err != nil || len(raw) != 65 {
			return errors.New("control: a signature is 65 bytes in 0x hex")
		}
		proof, err := judgedFalse(ctx, e, claim, [65]byte(raw))
		if err != nil {
			return err
		}
		signer, err := loops.ClaimSigner(e, claim, [65]byte(raw))
		if err != nil {
			return fmt.Errorf("control: %w", err)
		}
		who := signer.Hex() + " (no relayer's present key)"
		for _, r := range records {
			if r.EvmSigner == signer {
				who = fmt.Sprintf("%s (relayer %d)", signer.Hex(), r.ID)
			}
		}
		whose = append(whose, who)
		proofs = append(proofs, *proof)
		p.call(onCredits, "Custody", "proveFalseSignature", strconv.FormatUint(claim.WithdrawalID, 10), signer.Hex())
		calls = append(calls, p.plan.Calls[len(p.plan.Calls)-1])
	}
	p.plan.Summary = fmt.Sprintf("prove that a claim of withdrawal %d for %s is false, signed by %s",
		claim.WithdrawalID, claim.Amount, strings.Join(whose, ", "))
	p.warn("each call is paid, whether Custody accepts it or not; a proof slashes the key's relayer")
	p.verdict = func(ctx context.Context, e *loops.Env) error {
		for i := range proofs {
			proof, err := judgedFalse(ctx, e, claim, proofs[i].Sig)
			if err != nil {
				return err
			}
			proofs[i] = *proof // the path as it is now
		}
		return nil
	}
	p.run = func(ctx context.Context, x *exec) error {
		for i, c := range calls {
			x.send(c, func() (string, error) {
				id, err := x.e.Ten.Custody.ProveFalseSignature(ctx, proofs[i])
				if err != nil {
					return "", err
				}
				return "false claim " + strconv.FormatUint(id, 10), nil
			})
		}
		return nil
	}
	return nil
}

// judgedFalse is the proof that sig is a false signature of claim, or why it cannot be shown now.
func judgedFalse(ctx context.Context, e *loops.Env, claim eip712.Claim, sig [65]byte) (*contracts.Proof, error) {
	proof, why, err := loops.IsFalse(ctx, e, claim, sig)
	if err != nil {
		return nil, fmt.Errorf("control: %w", err)
	}
	if proof == nil {
		return nil, fmt.Errorf("control: refused: %s", why)
	}
	return proof, nil
}
