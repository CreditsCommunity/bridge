package main

// One operation: its plan, shown as relayer ctl shows it, the confirmation, and what became of it.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
)

type stage int

const (
	stagePreparing stage = iota
	stageShown           // nothing to confirm: a plan that explains, or one that was not made
	stageSigning         // the Polygon wallet's signature is asked
	stageConfirming
	stageExecuting
	stageDone
	stageExpired
)

type planScreen struct {
	viewport
	op        control.Op
	emergency bool
	stage     stage
	plan      control.Plan
	refused   string // why there is no plan
	input     textinput.Model
	sig       []byte
	file      string // of the typed data
	bad       string // of the last entry
	seen      bool   // the plan has been shown to its end
	upto      int    // of its lines, shown from the first without a gap
	askedAt   time.Time
	note      string // what the operator is told before the plan
	res       control.Result
	err       error // of Execute
}

type planMsg struct {
	to   *planScreen
	plan control.Plan
	err  error
}

type resultMsg struct {
	to  *planScreen
	res control.Result
	err error
}

func newPlan(op control.Op, emergency bool) *planScreen {
	return &planScreen{op: op, emergency: emergency, input: newInput()}
}

// typed is what has to be typed to confirm, "" when y does. A proof that slashes and the acceptance of an incident,
// which lets the relayer sign again, take more than a key.
func (s *planScreen) typed() string {
	switch s.op.Kind {
	case "accept-incident":
		return strconv.FormatUint(s.op.ID, 10)
	case "prove-false-claim":
		return "yes"
	}
	return ""
}

func (s *planScreen) title() string { return "Plan: " + s.op.Kind }

func (s *planScreen) takesText() bool {
	return s.stage == stageSigning || s.stage == stageConfirming && s.typed() != ""
}

// saw takes the lines from up to to of the of lines as shown: a jump leaves what it passed over unread.
func (s *planScreen) saw(from, to, of int) {
	if s.stage == stagePreparing || from > s.upto {
		return
	}
	s.upto = max(s.upto, to)
	s.seen = s.seen || s.upto >= of
}

func (s *planScreen) planned(a *app, m planMsg) tea.Cmd {
	if lostBy(m.err) {
		a.lost = true
	}
	if !slices.Contains(a.stack, screen(s)) {
		return nil // it was left while it was made: nothing is kept of it
	}
	switch {
	case m.err != nil && s.emergency && !transport(m.err) && a.top() == screen(s):
		// the pause needs evidence the watchdog does not give: the reason is asked
		a.pop()
		f, _ := formOf("pause")
		form := newFormScreen(f, nil)
		form.fields[0].pick, form.focus, form.why = 1, 1, m.err.Error()
		a.push(form)
	case m.err != nil:
		s.stage, s.refused = stageShown, m.err.Error()
	case s.op.Kind == "why":
		s.stage, s.plan = stageShown, m.plan
	case m.plan.TypedData != nil:
		s.stage, s.plan = stageSigning, m.plan
		s.input.Placeholder = "0x..."
		s.writeTyped(a)
	default:
		s.stage, s.plan = stageConfirming, m.plan
	}
	return nil
}

// writeTyped puts the typed data in a file, to be taken to the wallet.
func (s *planScreen) writeTyped(a *app) {
	f, err := os.CreateTemp(a.o.typedDir, "relayer-"+s.op.Kind+"-*.json")
	if err == nil {
		_, err = f.Write(s.plan.TypedData)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		s.bad = "the typed data was not written: " + err.Error()
		return
	}
	s.file = f.Name()
}

func (s *planScreen) expired(a *app) bool {
	return s.plan.ExpiresAtMs != 0 && a.o.now().UnixMilli() >= s.plan.ExpiresAtMs
}

// draw writes the plan with ctl's lines, or what became of it.
func (s *planScreen) draw(a *app, p *page) {
	// a plan is shown whole, addresses too: it is what is confirmed
	whole := func(first, format string, args ...any) {
		p.put(nil, first, "    ", clean(fmt.Sprintf(format, args...)))
	}
	if s.note != "" {
		p.warn("%s", s.note)
	}
	switch {
	case s.stage == stagePreparing:
		if s.op.Kind == "resend" {
			whole("", "reading channel %s, one call for each certificate: this may take minutes", s.op.Channel)
		}
		p.say("preparing: the relayer finishes its cycle first...")
		return
	case s.refused != "":
		p.warn("not prepared: %s", s.refused)
		p.say("Nothing was sent.")
		return
	case s.stage == stageDone:
		s.drawResult(p)
		return
	}
	whole("", "%s", s.plan.Summary)
	for _, c := range s.plan.Calls {
		fee := ""
		if c.MaxFee != "" {
			fee = ", max fee " + c.MaxFee + " CS"
		}
		whole("  ", "%s %s.%s(%s)%s", c.Chain, c.Contract, c.Method, strings.Join(c.Args, ", "), fee)
	}
	if len(s.plan.Published) > 0 {
		whole("", "signed and published so far:")
	}
	for _, m := range s.plan.Published {
		whole("  ", "%s", m)
	}
	for _, w := range s.plan.Warnings {
		p.put(&stWarn, "", "    ", clean("WARNING: "+w))
	}
	if s.plan.TypedData != nil {
		p.head("The Polygon wallet signs (eth_signTypedData_v4)")
		whole("", "signer: %s", s.plan.ExpectedSigner)
		if s.file != "" {
			p.say("written to")
			p.put(nil, "", "", clean(s.file))
		}
		for _, l := range strings.Split(string(s.plan.TypedData), "\n") {
			p.put(&stDim, "", "", clean(l))
		}
	}
}

// drawResult says what became of the plan. Only what is known is said.
func (s *planScreen) drawResult(p *page) {
	const unknown = "OUTCOME NOT KNOWN"
	if s.err != nil {
		var unsent notSent
		if errors.As(s.err, &unsent) {
			p.put(&stBad, "", "", "NOT SENT")
			p.say("%v", s.err)
			p.say("Nothing is sent again by itself: prepare it again if it is still wanted.")
			return
		}
		if transport(s.err) {
			p.put(&stBad, "", "", unknown)
			p.say("The answer was lost (%v).", s.err)
			p.say("It may or may not have been carried out: read the chain before sending it again. Nothing is sent " +
				"again by itself.")
			return
		}
		p.put(&stBad, "", "", "THE RELAYER ANSWERED WITH AN ERROR")
		p.say("%v", s.err)
		p.say("Nothing is sent again by itself: prepare it again if it is still wanted.")
		return
	}
	outcomes := map[string]bool{}
	for _, c := range s.res.Sent {
		outcomes[c.Outcome] = true
	}
	switch {
	case outcomes[control.Unknown]:
		p.put(&stBad, "", "", unknown)
	case s.res.Refusal != nil:
		p.put(&stBad, "", "", "REFUSED BY A CONTRACT")
	case outcomes[control.Failed]:
		p.put(&stBad, "", "", "NOT ALL WAS SENT")
	default:
		p.put(&stTitle, "", "", "The relayer's answer")
	}
	for _, c := range s.res.Sent {
		p.say("%s.%s: %s %s", c.Contract, c.Method, c.Outcome, c.Detail)
	}
	if r := s.res.Refusal; r != nil {
		p.say("refused by the contract: %s", r.Message)
		if r.Prefix != "" {
			p.say("reason word: %s", r.Prefix)
		}
	}
	if s.op.Kind == "resend" {
		p.say("%d certificates queued again", s.res.Requeued)
	}
	if s.res.Note != "" {
		p.say("%s", s.res.Note)
	}
}

func (s *planScreen) prompt(a *app, p *page) {
	switch s.stage {
	case stagePreparing:
	case stageShown:
		if s.refused == "" {
			p.say("This explains: nothing is sent. esc: back")
		}
	case stageSigning, stageConfirming:
		if s.plan.ExpiresAtMs != 0 {
			left := time.Duration(s.plan.ExpiresAtMs-a.o.now().UnixMilli()) * time.Millisecond
			p.put(&stDim, "", "", "the plan is good for "+max(left, 0).Truncate(time.Second).String())
		}
		if s.bad != "" {
			p.put(&stBad, "", "", shown(s.bad))
		}
		s.input.Width = max(a.w-6, 10)
		switch {
		case s.stage == stageSigning:
			p.say("signature (0x..., empty to stop):")
			p.lines = append(p.lines, s.input.View())
		case !s.seen:
			p.warn("scroll to the end (pgdn, end) to be asked")
		case s.typed() == "yes":
			p.warn("a proof slashes: type yes and enter to send, anything else stops")
			p.lines = append(p.lines, s.input.View())
		case s.typed() != "":
			p.warn("type the id %s and enter to accept, anything else stops", s.typed())
			p.lines = append(p.lines, s.input.View())
		default:
			p.put(&stBad, "", "", "proceed? [y/N]")
		}
	case stageExecuting:
		p.warn("executing: the relayer runs it to its end; wait for the answer")
	case stageDone:
		p.say("esc or enter: back")
	case stageExpired:
		p.put(&stBad, "", "", "the plan expired: nothing was sent. Prepare it again (esc)")
	}
}

func (s *planScreen) keys(*app) []string {
	switch s.stage {
	case stageSigning:
		return []string{"[enter] use the signature", "[esc] stop"}
	case stageConfirming:
		if s.typed() != "" {
			return []string{"[enter] confirm", "[esc] stop"}
		}
		return []string{"[y] yes", "[any other] no", "[pgup/pgdn] read"}
	case stageExecuting:
		return nil
	}
	return []string{"[esc] back"}
}

func (s *planScreen) key(a *app, k tea.KeyMsg) tea.Cmd {
	// scrolling is never an answer
	if !k.Paste {
		switch k.String() {
		case "up":
			s.off--
			return nil
		case "down":
			s.off++
			return nil
		case "home":
			s.off = 0
			return nil
		case "end":
			s.off = 1 << 30
			return nil
		}
	}
	stop := func(why string) {
		a.flash = why
		a.pop()
	}
	if (s.stage == stageSigning || s.stage == stageConfirming) && s.expired(a) {
		s.stage = stageExpired
		return nil
	}
	switch s.stage {
	case stagePreparing, stageShown, stageExpired:
		if k.String() == "esc" {
			a.pop()
		}
	case stageDone:
		if k.String() == "esc" || k.String() == "enter" {
			a.pop()
		}
	case stageSigning:
		switch {
		case !k.Paste && k.String() == "esc":
			stop("not signed: nothing was sent")
		case !k.Paste && k.String() == "enter":
			text := strings.TrimSpace(s.input.Value())
			if text == "" {
				stop("not signed: nothing was sent")
				return nil
			}
			sig, err := hexutil.Decode(text)
			if err != nil || len(sig) != 65 {
				s.bad = "a signature is 65 bytes in 0x hex"
				return nil
			}
			s.sig, s.bad, s.stage = sig, "", stageConfirming
			s.input.SetValue("")
			s.input.Placeholder = ""
		default:
			s.input, _ = s.input.Update(k)
		}
	case stageConfirming:
		if s.typed() == "" {
			if k.String() != "y" {
				stop("not confirmed: nothing was sent")
				return nil
			}
			if !s.seen {
				a.flash = "not yet: scroll to the end of the plan first"
				return nil
			}
			now := a.o.now()
			if s.askedAt.IsZero() || now.Sub(s.askedAt) < readBeforeYes || now.Sub(a.prevKey) < quietBeforeY {
				a.flash = "not yet: press y again in a moment"
				return nil
			}
			return s.execute(a)
		}
		switch {
		case !k.Paste && k.String() == "esc":
			stop("not confirmed: nothing was sent")
		case !k.Paste && k.String() == "enter":
			if strings.TrimSpace(s.input.Value()) != s.typed() {
				stop("not confirmed: nothing was sent")
				return nil
			}
			if !s.seen {
				a.flash = "not yet: scroll to the end of the plan first"
				return nil
			}
			return s.execute(a)
		default:
			s.input, _ = s.input.Update(k)
		}
	}
	return nil
}

// execute sends the confirmed plan, once.
func (s *planScreen) execute(a *app) tea.Cmd {
	if a.blocked(s.op.Kind) {
		return nil
	}
	s.stage, s.off = stageExecuting, 0
	a.running++
	api, id, sig := a.api, s.plan.ID, s.sig
	return func() tea.Msg {
		res, err := api.Execute(context.Background(), id, sig)
		return resultMsg{s, res, err}
	}
}

func (s *planScreen) executedWith(a *app, m resultMsg) tea.Cmd {
	s.stage, s.res, s.err, s.off, s.note = stageDone, m.res, m.err, 0, ""
	a.running--
	if lostBy(m.err) && !errors.As(m.err, new(notSent)) {
		a.lost = true
	}
	if a.top() != screen(s) {
		a.flash = "the answer of " + s.op.Kind + " is in: go back to it with esc"
	}
	a.forget()
	return tea.Batch(append(a.reread(), a.readStatus())...)
}
