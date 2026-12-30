package console

// The pages. All that is shown is cleaned as relayer ctl cleans it, and goes through html/template: much of it is
// text of the chain or of peers.

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

var pageTitles = []struct{ Name, Path, Title string }{
	{"dashboard", "/", "Status"}, {"channels", "/channels", "Channels"}, {"governance", "/governance", "Governance"},
	{"pause", "/pause", "Pause"}, {"cs", "/cs", "CS and wallet"}, {"exit", "/exit", "Membership"},
}

func parsePages() (map[string]*template.Template, error) {
	out := map[string]*template.Template{}
	names := []string{"login"}
	for _, p := range pageTitles {
		names = append(names, p.Name)
	}
	for _, name := range names {
		t, err := template.ParseFS(assets, "assets/layout.html", "assets/"+name+".html")
		if err != nil {
			return nil, fmt.Errorf("console: %w", err)
		}
		out[name] = t
	}
	return out, nil
}

type line struct {
	Text, Note string
	Warn       bool
}

type row struct {
	Cells []string
	Forms []Form
}

type table struct {
	Head []string
	Rows []row
}

// block is one part of a page.
type block struct {
	Title string
	Lines []line
	Table *table
	Forms []Form
	// Paid gives the button that reads what is pending again.
	Paid bool
}

type pageData struct {
	Title, Error string
	// Refresh is the seconds after which the page is loaded again, 0 for never.
	Refresh int
	Nav     []struct{ Name, Path, Title string }
	Blocks  []*block
}

// addresses are those in a text, as an error of an RPC carries it: the path of one may hold an API key.
var addresses = regexp.MustCompile(`(?i)\b(?:https?|wss?)://[^\s"'<>,]+`)

// shown is a text as a page shows it: cleaned, and without the addresses, for the pages can be read with the cookie
// alone.
func shown(s string) string { return addresses.ReplaceAllString(clean(s), "(address hidden)") }

// clean takes the control and format characters out of text that may come from outside, so that it cannot hide what
// follows or pose as a line of its own.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return ' '
		}
		return r
	}, s)
}

func (b *block) say(format string, a ...any) {
	b.Lines = append(b.Lines, line{Text: shown(fmt.Sprintf(format, a...))})
}

func (b *block) warn(format string, a ...any) {
	b.Lines = append(b.Lines, line{Text: shown(fmt.Sprintf(format, a...)), Warn: true})
}

func (b *block) row(forms []Form, cells ...string) {
	for i, c := range cells {
		cells[i] = shown(c)
	}
	b.Table.Rows = append(b.Table.Rows, row{cells, forms})
}

func (d *pageData) block(title string) *block {
	b := &block{Title: title}
	d.Blocks = append(d.Blocks, b)
	return b
}

// forms is a part of a page that is forms only.
func (d *pageData) forms(title string, ops ...string) {
	b := d.block(title)
	for _, op := range ops {
		b.Forms = append(b.Forms, form(op, ""))
	}
}

func at(ms int64) string {
	if ms == 0 {
		return "-"
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04 MST")
}

// head says when what follows was read; false: there is nothing of it to show.
func head[T any](b *block, r reading[T]) bool {
	if r.Err != nil {
		b.warn("not read: %v", r.Err)
		return false
	}
	b.say("read %s", r.At.UTC().Format("15:04:05 MST"))
	return true
}

// pending gives b the last paid read of what is pending, with its age and the button; false: there is nothing of it
// to show.
func (s *Server) pendingHead(b *block) (control.Pending, bool) {
	b.Paid = true
	r, old := s.pending.last()
	switch {
	case r.At.IsZero():
		b.say("not read yet: a read is paid for, so it is made only with the button")
		return r.Value, false
	case r.Err != nil:
		b.warn("the paid read of %s failed: %v", r.At.UTC().Format("15:04:05 MST"), r.Err)
		return r.Value, false
	}
	b.say("paid read of %s, %s ago", r.At.UTC().Format("15:04:05 MST"), s.clk.Now().Sub(r.At).Truncate(time.Second))
	if old {
		b.warn("old: an operation has run since this read")
	}
	return r.Value, true
}

func (s *Server) render(w http.ResponseWriter, status int, name string, d pageData) {
	var out bytes.Buffer
	if err := s.pages[name].ExecuteTemplate(&out, "layout", d); err != nil {
		s.Log.Error("console: a page was not made", "page", name, "error", err)
		http.Error(w, "the page was not made: see the relayer's log", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(out.Bytes()) //nolint:errcheck // a browser that left
}

func (s *Server) loginPage(w http.ResponseWriter, status int, why string) {
	s.render(w, status, "login", pageData{Title: "Sign in", Error: why})
}

func (s *Server) page(w http.ResponseWriter, r *http.Request, name string) {
	d := pageData{Nav: pageTitles}
	for _, p := range pageTitles {
		if p.Name == name {
			d.Title = p.Title
		}
	}
	ctx := r.Context()
	switch name {
	case "dashboard":
		s.dashboard(ctx, &d)
	case "channels":
		s.channels(ctx, &d)
	case "governance":
		s.governance(ctx, &d)
	case "pause":
		s.pause(ctx, &d)
	case "cs":
		s.cs(ctx, &d)
	case "exit":
		s.exit(ctx, &d)
	}
	s.render(w, http.StatusOK, name, d)
}

// ---- status ----------------------------------------------------------------------------------

func known(read, yes bool) string {
	switch {
	case !read:
		return "unknown"
	case yes:
		return "yes"
	}
	return "no"
}

func relayerLines(b *block, s control.Status) {
	x := s.Relayer
	if x == nil {
		b.say("relayer: no record of this node wallet in Registry")
		return
	}
	b.say("relayer %d: %s, founder %v, version %s (admitted %s)", x.ID, x.Status, x.Founder, x.Version,
		known(s.Build.Admitted != nil, x.VersionAdmitted))
	for _, f := range x.Flags {
		if f.On {
			b.warn("flag %d on, set by %s (seq %d)", f.Reason, f.Source, f.Seq)
		}
	}
	if s.InactiveSinceMs != 0 {
		b.warn("inactive since %s", at(s.InactiveSinceMs))
	}
}

func bondLines(b *block, s control.Status) {
	if x := s.Bond; x != nil {
		b.say("bond %s CS, locked %v, exit %s, removed from the vault %s", x.BondCS, x.Locked, at(x.ExitAtMs),
			at(x.RemovedFromVaultAtMs))
		b.say("withdrawBond from %s, BondClear %s: %s", at(x.WithdrawFromMs), x.Clear, x.ClearWhy)
		if x.ExcessReleaseAtMs != 0 || x.SlashID >= 0 {
			b.say("excess release %s, slash %d", at(x.ExcessReleaseAtMs), x.SlashID)
		}
	}
	for _, w := range s.LeavingBonds {
		b.say("BondClear of %s waits since %s: %s", w.NodeWallet, at(w.SinceMs), w.Why)
	}
}

func holdLine(b *block, s control.Status) {
	if s.WalletHeldUntilMs != 0 {
		b.warn("node wallet held until %s: nothing is sent from it but Token's pause", at(s.WalletHeldUntilMs))
	}
}

func pauseLines(b *block, s control.Status) {
	if x := s.Pause; x != nil {
		b.say("Token pause: %s (nonce %d, since %s, full until %s); next own pause from %s", x.Level, x.Nonce,
			at(x.SinceMs), at(x.FullUntilMs), at(x.TokenNextAllowedMs))
		if x.VaultBlock != "" {
			b.warn("vault pause: not now: %s (from %s)", x.VaultBlock, at(x.VaultNextAtS*1000))
		}
	}
	if v := s.Vault; v != nil {
		b.say("vault: paused %v, withdraw only %v, user USDC %s, cap %s, daily cap %s (block %d, %ds old)", v.Paused,
			v.WithdrawOnly, v.UserUsdc, v.Cap, v.DailyCap, v.Block, v.AgeS)
	}
	if x := s.Queue; x != nil {
		b.say("vault queue: %d claims waiting, %s USDC", x.Waiting, x.USDC)
	}
	if n := s.ClaimsWaiting; n > 0 {
		b.say("withdrawals signed and not claimed: %d", n)
	}
	if m := s.Mint; m != nil && m.Mismatch {
		b.warn("Mint is in mismatch: %s", m.Duty)
	}
}

// parkedLine is Token's parked balances, with the alarms of them.
func parkedLine(b *block, s control.Status) {
	x := s.Parked
	if x == nil {
		return
	}
	var alarms []string
	for _, a := range s.Alarms {
		if a == loops.AlarmParkedListDiffers || a == loops.AlarmParkedTable {
			alarms = append(alarms, a)
		}
	}
	line := fmt.Sprintf("parked balances: %d buckets of %d, %s csUSDC", x.Buckets, x.Max, x.CsUSDC)
	if len(alarms) > 0 {
		b.warn("%s; alarm %s", line, strings.Join(alarms, ", "))
		return
	}
	b.say("%s", line)
}

func moneyLines(b *block, s control.Status) {
	b.say("node wallet %s CS, submitter %s POL, Polygon wallet %s POL", s.NodeCS, s.SubmitterPOL, s.WalletPOL)
	b.say("fees: %s CS in 24h, %s CS in 7d; %d timed reads today, %s CS", s.FeesCS24h, s.FeesCS7d, s.TimedReads,
		s.TimedFeesCS)
}

func bootstrapLines(b *block, w *loops.BootWaiting) {
	if w == nil {
		return
	}
	b.warn("activateBootstrap is not sent:")
	if w.NoList {
		b.say("relayer.founders is empty: name the node wallets of the agreed founders")
	}
	for _, wallet := range w.NotApplied {
		b.say("founder %s has not applied", wallet)
	}
	for _, a := range w.Applicants {
		b.say("applicant %d: %s", a.ID, strings.Join(a.Missing, ", "))
	}
	for _, id := range w.Strangers {
		b.say("applicant %d is qualified and not on the list", id)
	}
	if w.Unlisted > 0 {
		b.say("applications not on the list: %d", w.Unlisted)
	}
}

func (s *Server) dashboard(ctx context.Context, d *pageData) {
	d.Refresh = int(statusLife / time.Second)
	b := d.block("This relayer")
	st := s.readStatus(ctx)
	if head(b, st) {
		v := st.Value
		for _, w := range v.Warnings {
			b.warn("WARNING: %s", w)
		}
		relayerLines(b, v)
		b.say("running build %s (admitted %s)", v.Build.Version,
			known(v.Build.Admitted != nil, v.Build.Admitted != nil && *v.Build.Admitted))
		b.say("watchdog %s, last cycle %s", v.Watchdog, at(v.LastCycleMs))
		holdLine(b, v)
		for _, w := range v.Waits {
			b.warn("%s waits since %s: %s", w.Check, at(w.SinceMs), w.Why)
		}
		if len(v.Alarms) > 0 {
			a := d.block("Alarms")
			a.Table = &table{Head: []string{"alarm", "what it means"}}
			for _, name := range v.Alarms {
				text := AlarmText(name)
				if text == "" {
					text = "see the relayer's log and its README"
				}
				a.row(nil, name, text)
			}
		}
		o := d.block("Bond, pauses and balances")
		bootstrapLines(o, v.Bootstrap)
		bondLines(o, v)
		if x := v.Participation; x != nil {
			o.say("participation in epoch %d: flagged %v, closed %v, eligible %d", x.Epoch, x.Flagged, x.Closed,
				x.Eligible)
		}
		pauseLines(o, v)
		if len(v.OpenMints) > 0 {
			o.say("open mints (deposits): %v", v.OpenMints)
		}
		for _, i := range v.Incidents {
			o.warn("%s", incidentText(i))
		}
		parkedLine(o, v)
		moneyLines(o, v)
		if len(v.Sets) > 0 {
			t := d.block("Signer sets")
			t.Table = &table{Head: []string{"set", "nonce", "N", "T", "U"}}
			for _, x := range v.Sets {
				t.row(nil, x.Contract, fmt.Sprint(x.Nonce), fmt.Sprint(x.N), fmt.Sprint(x.T), fmt.Sprint(x.U))
			}
		}
		for _, u := range v.Unread {
			b.warn("not read: %s", u)
		}
	}
	s.waiting(d)
}

// waiting is what relayer ctl pending shows.
func (s *Server) waiting(d *pageData) {
	b := d.block("Pending")
	v, ok := s.pendingHead(b)
	if !ok {
		return
	}
	for _, a := range v.Applications {
		b.say("application %d: %s, voting ends %s, %s", a.ID, a.Counts(), at(a.VoteEndMs), voted(a.OwnVote))
		if a.Links != "" {
			b.say("application %d: %s (relayer ctl links %d)", a.ID, a.Links, a.ID)
		}
	}
	for _, x := range v.Proposals {
		b.say("%s, %s, %d yes, %d no, voting ends %s, %s", proposalText(x), x.Status, x.Yes, x.No, at(x.VotingEndMs),
			voted(x.OwnVote))
	}
	for _, u := range v.Updates {
		b.say("vault update signed, not applied: %s %d", u.Kind, u.Nonce)
	}
	for _, c := range v.Claims {
		b.say("to deliver: %s CS of %s", c.CS, c.Wallet)
	}
	decisionLines(b, v.Decisions)
	bootstrapLines(b, v.Bootstrap)
	for _, u := range v.Unread {
		b.warn("not read: %s", u)
	}
	if len(v.Certificates) > 0 {
		t := d.block("Pending certificates")
		t.Table = &table{Head: []string{"certificate", "key", "target", "signers", "state"}}
		for _, c := range v.Certificates {
			for _, x := range c.Targets {
				t.row(nil, c.Type, c.Key, x.Target, fmt.Sprintf("%d/%d", x.Signers, x.Need), x.State)
			}
		}
	}
}

func voted(v string) string {
	if v == "" {
		return "not voted here"
	}
	return "voted " + v
}

func proposalText(x control.Proposal) string {
	return fmt.Sprintf("proposal %d: %s %s %s", x.ID, x.Kind, x.Key, x.Value)
}

func decisionLines(b *block, list []loops.PendingDecision) {
	for _, d := range list {
		b.say("decision of proposal %d (%s), %d days old, waits at %s", d.ProposalID, d.Kind, d.AgeMs/86_400_000,
			strings.Join(d.Waiting, ", "))
		if len(d.Leavers) > 0 {
			b.say("Bonds' bar is raised by these leavers without a BondClear: %s", strings.Join(d.Leavers, ", "))
		}
		if d.Expired {
			b.warn("expired: propose it again with: %s", d.Command)
		}
	}
}

// ---- channels ----------------------------------------------------------------------------------

// shownKeys is how many missing keys a cell names.
const shownKeys = 10

func keysCell(list []string) string {
	switch {
	case len(list) == 0:
		return "-"
	case len(list) > shownKeys:
		return fmt.Sprintf("%s (%d more)", strings.Join(list[:shownKeys], ","), len(list)-shownKeys)
	}
	return strings.Join(list, ",")
}

func (s *Server) channels(ctx context.Context, d *pageData) {
	b := d.block("Alignment")
	if r := s.readAlignment(ctx); head(b, r) {
		b.Table = &table{Head: []string{"channel", "source", "counter", "target", "counter", "lag", "acc", "missing"}}
		for _, a := range r.Value {
			match := "-"
			switch {
			case a.AccMatch == nil || a.SourceCounter != a.TargetCounter:
			case *a.AccMatch:
				match = "yes"
			default:
				match = "NO"
			}
			missing := keysCell(a.Missing)
			if len(a.Late) > 0 {
				missing += " late: " + keysCell(a.Late)
			}
			if len(a.Stale) > 0 {
				missing += " stale: " + keysCell(a.Stale)
			}
			var forms []Form
			if a.Lag > 0 || len(a.Missing)+len(a.Late)+len(a.Stale) > 0 {
				forms = []Form{form("resend", "Prepare resend", "channel", clean(a.Channel))}
			}
			b.row(forms, a.Channel, a.Source, fmt.Sprint(a.SourceCounter), a.Target, fmt.Sprint(a.TargetCounter),
				fmt.Sprint(a.Lag), match, missing)
		}
	}
	d.forms("Ask and send again", "why", "resend")
}

// ---- governance --------------------------------------------------------------------------------

func votes(op string, id uint64) []Form {
	n := fmt.Sprint(id)
	return []Form{form(op, "Vote yes", "id", n, "vote", "yes"), form(op, "Vote no", "id", n, "vote", "no")}
}

func (s *Server) governance(ctx context.Context, d *pageData) {
	b := d.block("Open votes")
	if v, ok := s.pendingHead(b); ok {
		decisionLines(b, v.Decisions)
		for _, u := range v.Unread {
			b.warn("not read: %s", u)
		}
		a := d.block("Applications")
		a.Table = &table{Head: []string{"id", "count", "voting ends", "own vote", "linked wallets"}}
		for _, x := range v.Applications {
			var forms []Form
			if x.Decided == "" {
				forms = votes("vote-application", x.ID)
			}
			linked := "-"
			if x.Links != "" {
				linked = fmt.Sprintf("%s (relayer ctl links %d)", x.Links, x.ID)
			}
			a.row(forms, fmt.Sprint(x.ID), x.Counts(), at(x.VoteEndMs), voted(x.OwnVote), linked)
		}
		p := d.block("Proposals")
		p.Table = &table{Head: []string{"proposal", "status", "yes", "no", "voting ends", "own vote"}}
		for _, x := range v.Proposals {
			p.row(votes("vote-proposal", x.ID), proposalText(x), x.Status, fmt.Sprint(x.Yes), fmt.Sprint(x.No),
				at(x.VotingEndMs), voted(x.OwnVote))
		}
	}
	d.forms("Proposals", "propose", "execute", "attach-reserve-list", "pay-reserve")
	d.forms("Signatures for the vault", "sign-whitelist", "sign-founder-removal", "sign-founder-removal-cancel")
}

// ---- pause -------------------------------------------------------------------------------------

func incidentText(i loops.Incident) string {
	state := "not accepted"
	switch {
	case i.Accepted:
		state = "accepted " + at(i.AcceptedAtMs) + ": " + i.Reason
	case i.AcceptedAtMs != 0:
		state = "accepted " + at(i.AcceptedAtMs) + " but the finding differs, so it fails: " + i.Reason
	}
	out := fmt.Sprintf("%s %d: %s", i.Check, i.ID, state)
	if i.FirstSeenMs != 0 {
		out += "; first seen " + at(i.FirstSeenMs)
	}
	keys := make([]string, 0, len(i.Values))
	for k := range i.Values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		out += "; " + k + ": " + i.Values[k]
	}
	if i.Blocked != "" {
		out += "; cannot be accepted now: " + i.Blocked
	}
	return out
}

func (s *Server) pause(ctx context.Context, d *pageData) {
	b := d.block("Now")
	if r := s.readStatus(ctx); head(b, r) {
		for _, w := range r.Value.Warnings {
			b.warn("WARNING: %s", w)
		}
		b.say("watchdog %s", r.Value.Watchdog)
		pauseLines(b, r.Value)
	}
	d.forms("Pause and unpause", "pause", "unpause")
	i := d.block("Incidents")
	if r := s.readIncidents(ctx); head(i, r) {
		i.Table = &table{Head: []string{"incident"}}
		for _, x := range r.Value {
			check, id := clean(x.Check), fmt.Sprint(x.ID)
			var forms []Form
			if !x.Accepted && x.Blocked == "" {
				forms = append(forms, form("accept-incident", "Prepare acceptance", "check", check, "id", id))
			}
			if x.AcceptedAtMs != 0 {
				forms = append(forms, form("undo-incident", "Prepare undo", "check", check, "id", id))
			}
			i.row(forms, incidentText(x))
		}
	}
	d.forms("False claims", "prove-false-claim")
}

// ---- CS and the wallet -------------------------------------------------------------------------

func (s *Server) cs(ctx context.Context, d *pageData) {
	b := d.block("Balances")
	if r := s.readStatus(ctx); head(b, r) {
		holdLine(b, r.Value)
		moneyLines(b, r.Value)
	}
	c := d.block("To deliver")
	if v, ok := s.pendingHead(c); ok {
		c.Table = &table{Head: []string{"wallet", "CS"}}
		for _, x := range v.Claims {
			c.row([]Form{form("deliver-cs", "Prepare delivery", "wallet", clean(x.Wallet))}, x.Wallet, x.CS)
		}
	}
	d.forms("Node wallet", "deliver-cs", "wallet-hold", "wallet-release")
}

// ---- membership --------------------------------------------------------------------------------

func (s *Server) exit(ctx context.Context, d *pageData) {
	b := d.block("Record and bond")
	if r := s.readStatus(ctx); head(b, r) {
		for _, w := range r.Value.Warnings {
			b.warn("WARNING: %s", w)
		}
		relayerLines(b, r.Value)
		bondLines(b, r.Value)
	}
	d.forms("Leaving", "leave", "withdraw-bond", "withdraw-bond-deposit", "release-excess-bond", "cancel-application")
	d.forms("Record", "set-return", "rotate-signer", "set-signature-url")
	d.forms("Slashes", "appeal", "return-slash")
}
