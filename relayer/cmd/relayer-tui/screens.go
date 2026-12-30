package main

// The screens that show the relayer. The words of a status are those of relayer ctl.

import (
	"fmt"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CreditsCommunity/bridge/relayer/internal/console"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// plain is what every screen without fields does with a key: move, open another screen, read.
func plain(a *app, v *viewport, k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "esc":
		a.pop()
	case "up", "k":
		v.off--
	case "down", "j":
		v.off++
	case "home":
		v.off = 0
	case "end":
		v.off = 1 << 30
	case "r":
		return a.readStatus()
	case "R":
		return a.readPaid()
	case "v":
		a.push(&votesScreen{})
	case "p":
		a.push(&pauseScreen{})
		if due(a, &a.incidents, incidentsLife) {
			return a.readIncidents()
		}
	case "m":
		a.push(&membershipScreen{})
	case "c":
		a.push(&channelsScreen{})
		if due(a, &a.alignment, alignmentLife) {
			return a.readAlignment()
		}
	case "i":
		a.push(&incidentsScreen{})
		if due(a, &a.incidents, incidentsLife) {
			return a.readIncidents()
		}
	case "a":
		a.push(&opsScreen{})
	case "?":
		a.push(&helpScreen{})
	}
	return nil
}

// list is the selection of a screen with items.
type list struct {
	viewport
	sel int
}

// move takes up and down; false: the key is another one.
func (l *list) move(k tea.KeyMsg, n int) bool {
	switch k.String() {
	case "up", "k":
		if l.sel == 0 {
			l.off--
			return true
		}
		l.sel--
	case "down", "j":
		if l.sel >= n-1 {
			l.off++
			return true
		}
		l.sel++
	default:
		return false
	}
	l.follow = true
	return true
}

func statusHead(a *app, p *page) (control.Status, bool) {
	if !a.status.ok {
		if a.status.err == nil {
			p.say("reading the status...")
		} else {
			p.warn("the status was never read")
		}
	}
	return a.status.value, a.status.ok
}

// pendingHead says how old the paid read is; false: there is nothing of it to show.
func pendingHead(a *app, p *page) (control.Pending, bool) {
	r := &a.pending
	switch {
	case r.busy:
		p.say("paid read under way...")
		if r.ok {
			p.say("below, the read of %s", clock(r.at))
		}
	case r.began.IsZero():
		p.say("votes and claims: not read yet: a read is paid for, so it is made only with R")
	case r.err != nil:
		p.warn("the paid read of %s failed: %v", clock(r.began), r.err)
		if r.ok {
			p.warn("old: below, the read of %s", clock(r.at))
		}
	default:
		p.say("paid read of %s, %s ago (R reads again, at most once in 10 minutes)", clock(r.at),
			a.o.now().Sub(r.at).Truncate(1e9))
		if r.stale() {
			p.warn("old: an operation has run since this read")
		}
	}
	return r.value, r.ok
}

// states are Registry's words with the operator's.
var states = map[string]string{"Applied": "candidate: applied, waiting for the vote", "Active": "active",
	"Inactive": "inactive", "Exiting": "leaving", "Exited": "has left", "Slashed": "slashed", "Rejected": "rejected",
	"Cancelled": "cancelled"}

func known(read, yes bool) string {
	switch {
	case !read:
		return "unknown"
	case yes:
		return "yes"
	}
	return "no"
}

func relayerLines(a *app, p *page, s control.Status) {
	for _, w := range s.Warnings {
		p.warn("WARNING: %s", w)
	}
	for _, u := range s.Unread {
		p.warn("not read: %s", u)
	}
	x := s.Relayer
	if x == nil {
		if slices.ContainsFunc(s.Unread, func(u string) bool { return strings.HasPrefix(u, "Registry:") }) {
			p.warn("relayer: Registry was not read")
		} else {
			p.say("relayer: no record of this node wallet in Registry")
		}
		return
	}
	state := states[x.Status]
	for _, app := range a.pending.value.Applications {
		if app.ID == x.ID && app.Decided == "passed" && x.Status == "Applied" {
			state = "candidate: voted in, not active yet"
		}
	}
	p.say("relayer %d: %s (%s), founder %v", x.ID, x.Status, state, x.Founder)
	p.detail("version %s (admitted %s), running build %s (admitted %s)", x.Version,
		known(s.Build.Admitted != nil, x.VersionAdmitted), s.Build.Version,
		known(s.Build.Admitted != nil, s.Build.Admitted != nil && *s.Build.Admitted))
	for _, f := range x.Flags {
		if f.On {
			p.warn("flag %d on, set by %s (seq %d)", f.Reason, f.Source, f.Seq)
		}
	}
	if s.InactiveSinceMs != 0 {
		p.warn("inactive since %s", at(s.InactiveSinceMs))
	}
}

func holdLine(p *page, s control.Status) {
	if s.WalletHeldUntilMs != 0 {
		p.warn("node wallet held until %s: nothing is sent from it but Token's pause", at(s.WalletHeldUntilMs))
	}
}

func watchdogLines(p *page, s control.Status) {
	p.say("watchdog %s, last cycle %s", s.Watchdog, at(s.LastCycleMs))
	for _, w := range s.Waits {
		p.warn("%s waits since %s: %s", w.Check, at(w.SinceMs), w.Why)
	}
}

func pauseLines(p *page, s control.Status) {
	if x := s.Pause; x != nil {
		p.say("Token pause: %s (nonce %d, since %s, full until %s); next own pause from %s", x.Level, x.Nonce,
			at(x.SinceMs), at(x.FullUntilMs), at(x.TokenNextAllowedMs))
		if x.VaultBlock != "" {
			p.warn("vault pause: not now: %s (from %s)", x.VaultBlock, at(x.VaultNextAtS*1000))
		}
	}
	if v := s.Vault; v != nil {
		p.say("vault: paused %v, withdraw only %v, user USDC %s, cap %s, daily cap %s (block %d, %ds old)", v.Paused,
			v.WithdrawOnly, v.UserUsdc, v.Cap, v.DailyCap, v.Block, v.AgeS)
	}
	if x := s.Queue; x != nil {
		p.say("vault queue: %d claims waiting, %s USDC", x.Waiting, x.USDC)
	}
	if n := s.ClaimsWaiting; n > 0 {
		p.say("withdrawals signed and not claimed: %d", n)
	}
	if m := s.Mint; m != nil && m.Mismatch {
		p.warn("Mint is in mismatch: %s", m.Duty)
	}
}

func bondLines(p *page, s control.Status) {
	if b := s.Bond; b != nil {
		p.say("bond %s CS, locked %v, exit %s, removed from the vault %s", b.BondCS, b.Locked, at(b.ExitAtMs),
			at(b.RemovedFromVaultAtMs))
		p.detail("withdrawBond from %s, BondClear %s: %s", at(b.WithdrawFromMs), b.Clear, b.ClearWhy)
		if b.ExcessReleaseAtMs != 0 || b.SlashID >= 0 {
			p.detail("excess release %s, slash %d", at(b.ExcessReleaseAtMs), b.SlashID)
		}
	}
	for _, w := range s.LeavingBonds {
		p.say("BondClear of %s waits since %s: %s", w.NodeWallet, at(w.SinceMs), w.Why)
	}
}

// alarmed says whether one of the alarms of the status is one of names.
func alarmed(s control.Status, names ...string) bool {
	return slices.ContainsFunc(s.Alarms, func(a string) bool {
		base, _, _ := strings.Cut(a, ":")
		return slices.Contains(names, base)
	})
}

// balance is one line, marked LOW while the relayer raises an alarm of it: the thresholds are its own.
func balance(p *page, what, v, unit string, low bool) {
	if v == "" {
		v, unit = "not", "read"
	}
	if low {
		p.warn("%s %s %s  LOW", what, v, unit)
		return
	}
	p.say("%s %s %s", what, v, unit)
}

func balanceLines(p *page, s control.Status) {
	balance(p, "node wallet", s.NodeCS, "CS", alarmed(s, "cs-low"))
	balance(p, "submitter", s.SubmitterPOL, "POL", alarmed(s, "pol-low", "pause-submitter-funds"))
	balance(p, "Polygon wallet", s.WalletPOL, "POL", false)
	p.say("fees: %s CS in 24h, %s CS in 7d; %d timed reads today, %s CS", s.FeesCS24h, s.FeesCS7d, s.TimedReads,
		s.TimedFeesCS)
}

func bootstrapLines(p *page, w *loops.BootWaiting) {
	if w == nil {
		return
	}
	p.warn("activateBootstrap is not sent:")
	if w.NoList {
		p.detail("relayer.founders is empty: name the node wallets of the agreed founders")
	}
	for _, wallet := range w.NotApplied {
		p.detail("founder %s has not applied", wallet)
	}
	for _, x := range w.Applicants {
		p.detail("applicant %d: %s", x.ID, strings.Join(x.Missing, ", "))
	}
	for _, id := range w.Strangers {
		p.detail("applicant %d is qualified and not on the list", id)
	}
	if w.Unlisted > 0 {
		p.detail("applications not on the list: %d", w.Unlisted)
	}
}

func voted(v string) string {
	if v == "" {
		return "not voted here"
	}
	return "voted " + v
}

func decisionLines(p *page, list []loops.PendingDecision) {
	for _, d := range list {
		p.say("decision of proposal %d (%s), %d days old, waits at %s", d.ProposalID, d.Kind, d.AgeMs/86_400_000,
			strings.Join(d.Waiting, ", "))
		if len(d.Leavers) > 0 {
			p.detail("Bonds' bar is raised by these leavers without a BondClear: %s", strings.Join(d.Leavers, ", "))
		}
		if d.Expired {
			p.warn("expired: propose it again with: %s", d.Command)
		}
	}
}

func waitingLines(p *page, v control.Pending) {
	n := len(p.lines)
	for _, x := range v.Applications {
		if x.Decided == "" && x.OwnVote == "" {
			p.say("vote on application %d, voting ends %s (v)", x.ID, at(x.VoteEndMs))
		}
	}
	for _, x := range v.Proposals {
		switch {
		case x.Status == "passed":
			p.say("proposal %d passed: execute it (v)", x.ID)
		case x.OwnVote == "":
			p.say("vote on proposal %d, voting ends %s (v)", x.ID, at(x.VotingEndMs))
		}
	}
	for _, c := range v.Claims {
		p.say("to deliver: %s CS of %s (m)", c.CS, c.Wallet)
	}
	for _, u := range v.Updates {
		p.say("vault update signed, not applied: %s %d", u.Kind, u.Nonce)
	}
	decisionLines(p, v.Decisions)
	bootstrapLines(p, v.Bootstrap)
	for _, u := range v.Unread {
		p.warn("not read: %s", u)
	}
	if len(p.lines) == n {
		p.say("nothing")
	}
}

// ---- home --------------------------------------------------------------------------------------

type homeScreen struct{ viewport }

func (*homeScreen) title() string      { return "Home" }
func (*homeScreen) prompt(*app, *page) {}
func (h *homeScreen) keys(*app) []string {
	return []string{"[v] votes", "[p] pause", "[m] membership", "[c] channels", "[i] incidents", "[a] all operations",
		"[R] paid read", "[?] help", "[q] quit"}
}

func (h *homeScreen) key(a *app, k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "q":
		return tea.Quit
	case "esc":
		return nil
	}
	return plain(a, &h.viewport, k)
}

func (h *homeScreen) draw(a *app, p *page) {
	s, ok := statusHead(a, p)
	if !ok {
		return
	}
	relayerLines(a, p, s)
	watchdogLines(p, s)
	pauseLines(p, s)
	holdLine(p, s)
	p.head("Alarms")
	if len(s.Alarms) == 0 {
		p.say("none")
	}
	alarms := slices.Clone(s.Alarms)
	slices.SortStableFunc(alarms, func(x, y string) int {
		switch {
		case critical(x) == critical(y):
			return 0
		case critical(x):
			return -1
		}
		return 1
	})
	for _, name := range alarms {
		text := console.AlarmText(name)
		if text == "" {
			text = "see the relayer's log and its README"
		}
		p.warn("! %s", name)
		p.detail("%s", text)
	}
	p.head("Balances")
	balanceLines(p, s)
	p.head("Waiting for you")
	for _, x := range s.Incidents {
		if !x.Accepted {
			p.warn("an acceptance no longer matches its finding: %s %d (i)", x.Check, x.ID)
		}
	}
	bootstrapLines(p, s.Bootstrap)
	if v, ok := pendingHead(a, p); ok {
		waitingLines(p, v)
	}
	p.head("Relayer")
	bondLines(p, s)
	if x := s.Participation; x != nil {
		p.say("participation in epoch %d: flagged %v, closed %v, eligible %d", x.Epoch, x.Flagged, x.Closed, x.Eligible)
	}
	if x := s.Parked; x != nil {
		p.say("parked balances: %d buckets of %d, %s csUSDC", x.Buckets, x.Max, x.CsUSDC)
	}
	for _, x := range s.Sets {
		p.say("set %s: nonce %d, N %d, T %d, U %d", x.Contract, x.Nonce, x.N, x.T, x.U)
	}
	if len(s.OpenMints) > 0 {
		p.say("open mints (deposits): %v", s.OpenMints)
	}
	for _, x := range s.Incidents {
		incidentLines(p, x)
	}
}

// ---- votes -------------------------------------------------------------------------------------

type votesScreen struct{ list }

func (*votesScreen) title() string      { return "Votes and proposals" }
func (*votesScreen) prompt(*app, *page) {}
func (*votesScreen) keys(*app) []string {
	return []string{"[f] vote yes", "[n] vote no", "[e] execute", "[R] paid read", "[a] all operations", "[esc] back"}
}

func (s *votesScreen) draw(a *app, p *page) {
	v, ok := pendingHead(a, p)
	if !ok {
		return
	}
	decisionLines(p, v.Decisions)
	for _, u := range v.Unread {
		p.warn("not read: %s", u)
	}
	i := 0
	p.head("Applications")
	if len(v.Applications) == 0 {
		p.say("none")
	}
	for _, x := range v.Applications {
		p.item(s.sel == i, "application %d: %s", x.ID, x.Counts())
		p.detail("voting ends %s, %s", at(x.VoteEndMs), voted(x.OwnVote))
		if x.Links != "" {
			p.detail("%s (relayer ctl links %d)", x.Links, x.ID)
		}
		i++
	}
	p.head("Proposals")
	if len(v.Proposals) == 0 {
		p.say("none")
	}
	for _, x := range v.Proposals {
		p.item(s.sel == i, "proposal %d: %s %s %s", x.ID, x.Kind, x.Key, x.Value)
		p.detail("%s, %d yes, %d no, voting ends %s, %s", x.Status, x.Yes, x.No, at(x.VotingEndMs), voted(x.OwnVote))
		i++
	}
}

func (s *votesScreen) key(a *app, k tea.KeyMsg) tea.Cmd {
	apps, props := a.pending.value.Applications, a.pending.value.Proposals
	if s.move(k, len(apps)+len(props)) {
		return nil
	}
	var kind string
	var id uint64
	switch {
	case s.sel < len(apps):
		if apps[s.sel].Decided == "" {
			kind, id = "vote-application", apps[s.sel].ID
		}
	case s.sel-len(apps) < len(props):
		kind, id = "vote-proposal", props[s.sel-len(apps)].ID
	}
	switch k.String() {
	// y confirms a plan, so it asks for none
	case "f", "n":
		if kind != "" {
			vote := map[string]string{"f": "yes", "n": "no"}[k.String()]
			return a.fromPaid(a.run(kind, map[string]string{"id": fmt.Sprint(id), "vote": vote}))
		}
		return nil
	case "e":
		if kind == "vote-proposal" {
			return a.fromPaid(a.run("execute", map[string]string{"id": fmt.Sprint(id)}))
		}
		return nil
	}
	return plain(a, &s.viewport, k)
}

// run prepares the operation of fields that are all known, made as the console makes it.
func (a *app) run(kind string, fields map[string]string) tea.Cmd {
	op, err := console.OpOf(kind, fields, nil)
	if err != nil {
		a.flash = err.Error()
		return nil
	}
	return a.prepare(op, false)
}

// fromPaid tells a plan asked from a paid read that is old that it is.
func (a *app) fromPaid(cmd tea.Cmd) tea.Cmd {
	if p, ok := a.top().(*planScreen); ok && cmd != nil && (a.pending.err != nil || a.pending.stale()) {
		p.note = "this list is old (read of " + clock(a.pending.at) +
			"): the relayer makes the plan from what it holds now"
	}
	return cmd
}

// ---- pause -------------------------------------------------------------------------------------

type pauseScreen struct{ viewport }

func (*pauseScreen) title() string      { return "Pause" }
func (*pauseScreen) prompt(*app, *page) {}
func (*pauseScreen) keys(*app) []string {
	return []string{"[p] pause...", "[u] unpause...", "[i] incidents", "[esc] back"}
}

func (s *pauseScreen) draw(a *app, p *page) {
	st, ok := statusHead(a, p)
	if !ok {
		return
	}
	for _, w := range st.Warnings {
		p.warn("WARNING: %s", w)
	}
	pauseLines(p, st)
	watchdogLines(p, st)
	holdLine(p, st)
	p.head("Alarms")
	for _, name := range st.Alarms {
		p.warn("! %s", name)
		p.detail("%s", console.AlarmText(name))
	}
	if len(st.Alarms) == 0 {
		p.say("none")
	}
	p.head("Evidence")
	p.say("ctrl+p pauses with what the watchdog finds now. p takes your reason or a file, published as evidence.")
	r := &a.incidents
	if r.err != nil {
		p.warn("incidents not read: %v", r.err)
	}
	if r.ok {
		p.say("incidents read %s", clock(r.at))
	}
	for _, x := range r.value {
		incidentLines(p, x)
	}
}

func (s *pauseScreen) key(a *app, k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "p":
		return a.open("pause", nil)
	case "u":
		return a.open("unpause", nil)
	}
	return plain(a, &s.viewport, k)
}

// ---- membership and CS -------------------------------------------------------------------------

var membershipOps = []string{"deliver-cs", "wallet-hold", "wallet-release", "cancel-application", "set-return",
	"rotate-signer", "set-signature-url", "lock-bond", "release-excess-bond", "leave", "withdraw-bond",
	"withdraw-bond-deposit", "appeal", "return-slash"}

type membershipScreen struct{ list }

func (*membershipScreen) title() string      { return "Membership and CS" }
func (*membershipScreen) prompt(*app, *page) {}
func (*membershipScreen) keys(*app) []string {
	return []string{"[enter] open", "[R] paid read", "[a] all operations", "[esc] back"}
}

func (s *membershipScreen) draw(a *app, p *page) {
	if st, ok := statusHead(a, p); ok {
		relayerLines(a, p, st)
		bondLines(p, st)
		holdLine(p, st)
		balanceLines(p, st)
	}
	p.head("Operations")
	for i, kind := range membershipOps {
		f, _ := formOf(kind)
		p.item(s.sel == i, "%s", f.Title)
	}
	p.head("CS to deliver")
	if v, ok := pendingHead(a, p); ok {
		for _, c := range v.Claims {
			p.say("to deliver: %s CS of %s", c.CS, c.Wallet)
		}
		if len(v.Claims) == 0 {
			p.say("none")
		}
	}
}

func (s *membershipScreen) key(a *app, k tea.KeyMsg) tea.Cmd {
	if s.move(k, len(membershipOps)) {
		return nil
	}
	if k.String() == "enter" {
		return a.open(membershipOps[s.sel], nil)
	}
	return plain(a, &s.viewport, k)
}

// ---- channels ----------------------------------------------------------------------------------

type channelsScreen struct{ list }

func (*channelsScreen) title() string      { return "Channels" }
func (*channelsScreen) prompt(*app, *page) {}
func (*channelsScreen) keys(*app) []string {
	return []string{"[s] send again", "[w] why refused", "[r] read again", "[esc] back"}
}

// shownKeys is how many missing keys are named.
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

func (s *channelsScreen) draw(a *app, p *page) {
	r := &a.alignment
	if r.busy {
		p.say("reading the channels: this may take a while")
	}
	if r.err != nil {
		p.warn("not read: %v", r.err)
	}
	if !r.ok {
		return
	}
	p.say("read %s (at most once in 5 minutes)", clock(r.at))
	for i, x := range r.value {
		match := "-"
		switch {
		case x.AccMatch == nil || x.SourceCounter != x.TargetCounter:
		case *x.AccMatch:
			match = "yes"
		default:
			match = "NO"
		}
		p.item(s.sel == i, "%s: %s %d, %s %d, lag %d, acc %s", x.Channel, x.Source, x.SourceCounter, x.Target,
			x.TargetCounter, x.Lag, match)
		p.detail("missing: %s", keysCell(x.Missing))
		if len(x.Late) > 0 {
			p.detail("late: %s", keysCell(x.Late))
		}
		if len(x.Stale) > 0 {
			p.detail("stale: %s", keysCell(x.Stale))
		}
	}
}

func (s *channelsScreen) key(a *app, k tea.KeyMsg) tea.Cmd {
	rows := a.alignment.value
	if s.move(k, len(rows)) {
		return nil
	}
	switch k.String() {
	case "s", "enter":
		if s.sel < len(rows) {
			return a.open("resend", map[string]string{"channel": clean(rows[s.sel].Channel)})
		}
		return nil
	case "w":
		return a.open("why", nil)
	case "r":
		if !due(a, &a.alignment, alignmentLife) && a.alignment.err == nil {
			a.flash = "read " + a.o.now().Sub(a.alignment.at).Truncate(1e9).String() +
				" ago: again after 5 minutes"
			return nil
		}
		return a.readAlignment()
	}
	return plain(a, &s.viewport, k)
}

// ---- incidents ---------------------------------------------------------------------------------

func incidentLines(p *page, i loops.Incident) {
	incidentItem(p, false, false, i)
}

func incidentItem(p *page, selectable, selected bool, i loops.Incident) {
	state := "not accepted"
	switch {
	case i.Accepted:
		state = "accepted " + at(i.AcceptedAtMs) + ": " + i.Reason
	case i.AcceptedAtMs != 0:
		state = "accepted " + at(i.AcceptedAtMs) + " but the finding differs, so it fails: " + i.Reason
	}
	if selectable {
		p.item(selected, "%s %d: %s", i.Check, i.ID, state)
	} else {
		p.say("%s %d: %s", i.Check, i.ID, state)
	}
	if i.FirstSeenMs != 0 {
		p.detail("first seen %s", at(i.FirstSeenMs))
	}
	keys := make([]string, 0, len(i.Values))
	for k := range i.Values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		p.detail("%s: %s", k, i.Values[k])
	}
	if i.Blocked != "" {
		p.detail("cannot be accepted now: %s", i.Blocked)
	}
}

type incidentsScreen struct{ list }

func (*incidentsScreen) title() string      { return "Incidents" }
func (*incidentsScreen) prompt(*app, *page) {}
func (*incidentsScreen) keys(*app) []string {
	return []string{"[a] accept...", "[u] take back", "[f] prove a false claim", "[esc] back"}
}

func (s *incidentsScreen) draw(a *app, p *page) {
	r := &a.incidents
	if r.err != nil {
		p.warn("not read: %v", r.err)
	}
	if !r.ok {
		p.say("reading...")
		return
	}
	p.say("read %s", clock(r.at))
	if len(r.value) == 0 {
		p.say("no incidents")
	}
	for i, x := range r.value {
		incidentItem(p, true, s.sel == i, x)
	}
}

func (s *incidentsScreen) key(a *app, k tea.KeyMsg) tea.Cmd {
	rows := a.incidents.value
	if s.move(k, len(rows)) {
		return nil
	}
	fixed := func() map[string]string {
		return map[string]string{"check": rows[s.sel].Check, "id": fmt.Sprint(rows[s.sel].ID)}
	}
	switch k.String() {
	case "a", "u":
		if s.sel >= len(rows) {
			return nil
		}
		if k.String() == "u" {
			if rows[s.sel].AcceptedAtMs == 0 {
				a.flash = "it is not accepted"
				return nil
			}
			return a.run("undo-incident", fixed())
		}
		return a.open("accept-incident", fixed())
	case "f":
		return a.open("prove-false-claim", nil)
	}
	return plain(a, &s.viewport, k)
}

// ---- help --------------------------------------------------------------------------------------

type helpScreen struct{ viewport }

func (*helpScreen) title() string      { return "Help" }
func (*helpScreen) prompt(*app, *page) {}
func (*helpScreen) keys(*app) []string { return []string{"[esc] back"} }
func (h *helpScreen) key(a *app, k tea.KeyMsg) tea.Cmd {
	return plain(a, &h.viewport, k)
}

func (*helpScreen) draw(_ *app, p *page) {
	p.head("From every screen")
	p.say("ctrl+p: the plan of a pause of Token and the vault, then y sends it")
	p.say("y is taken once the question has been on the screen for a second, from a quiet keyboard")
	p.say("esc: back. ctrl+c: quit")
	p.say("arrows, pgup, pgdn: move and scroll")
	p.head("Screens")
	p.say("v votes, p pause, m membership and CS, c channels, i incidents, a all operations")
	p.head("Reading")
	p.say("The status is read every 30 s. The channels, at most every 5 minutes, only when looked at.")
	p.say("R reads what is pending (votes, claims): it is paid for, so never by itself, at most once in 10 minutes.")
	p.head("Operations")
	p.say("Each one is shown first, as relayer ctl shows it, and asks: the answer is No unless you press y.")
	p.say("A plan is good for 10 minutes and runs once. Nothing is ever sent again by itself.")
}
