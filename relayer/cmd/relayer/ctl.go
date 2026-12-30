package main

// relayer ctl: the operator's commands to the running relayer (spec 7.11), over its control socket. An operation is
// prepared, shown, confirmed and then executed by the relayer itself.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// The exit codes of relayer ctl.
const (
	exitDone         = 0
	exitError        = 1
	exitRefused      = 2 // a contract refused
	exitNotConfirmed = 3
)

const (
	defaultConfig = "/etc/credits-relayer/config.toml"
	maxInput      = 64 << 10 // of a file given to a command
	ctlUsage      = `usage: relayer ctl [-config path] [--json] [--yes] <command>
  status | pending | alignment
  links <relayer id or wallet>           what may link the donors of its delegations
  resend <channel> [--key <key>]...      why <type> <key> <target>
  pause --evidence <file|auto> [--contract all|token|vault]
  unpause [--unfounded] [--replace] [--contract all|token|vault]
  vote application|proposal <id> yes|no  propose <kind> <key> <value>
  execute <id>                           attach-reserve-list <id> <file>
  prove-false-claim <claim file> --signatures <file>
  deliver-cs [wallet]                    leave [--wallet-sig 0x..|--no-wallet-sig] [--typed-data-out file]
                                               [--give-up-epoch]
  withdraw-bond | withdraw-bond-deposit | release-excess-bond | lock-bond
  set-return <wallet> [--wallet-sig 0x..] [--typed-data-out file]
  rotate-signer --new-key <file> [--wallet-sig 0x..] [--typed-data-out file]
  set-signature-url <url> | cancel-application
  appeal <slashId> --evidence <file>     return-slash <slashId>
  pay-reserve <proposalId>
  sign-whitelist <0x..,0x..> | sign-founder-removal <0x..> | sign-founder-removal-cancel <0x..>
                                               each [--replace]: in the place of the message signed before
  wallet-hold [--for 30m]                wallet-release
  incidents                              accept-incident <check> <id> --reason <text> | --undo
exit codes: 0 done, 1 error, 2 refused by a contract, 3 not confirmed`
)

// connectControl reaches the relayer of a configuration file.
func connectControl(path string) (control.API, error) {
	cfg, err := loadConfig(path)
	if err != nil {
		return nil, err
	}
	if cfg.Control.Socket == "" {
		return nil, errors.New("control.socket is not set: the relayer serves no commands")
	}
	return control.Dial(cfg.Control.Socket, filepath.Join(cfg.Keys.Dir, control.SecretFile))
}

// ctlArgs are a command line: flags anywhere among the words.
type ctlArgs struct {
	words []string
	flags map[string][]string
}

// switches take no value.
var switches = []string{"json", "yes", "unfounded", "no-wallet-sig", "give-up-epoch", "undo", "replace"}

var valued = []string{"config", "key", "evidence", "contract", "wallet-sig", "typed-data-out", "new-key", "signatures", "for", "reason"}

func parseCtl(args []string) (ctlArgs, error) {
	a := ctlArgs{flags: map[string][]string{}}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if len(arg) < 2 || arg[0] != '-' {
			a.words = append(a.words, arg)
			continue
		}
		name, value, has := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		switch {
		case slices.Contains(switches, name) && !has:
		case slices.Contains(valued, name):
			if !has {
				if i++; i == len(args) {
					return a, fmt.Errorf("%s needs a value", arg)
				}
				value = args[i]
			}
		default:
			return a, fmt.Errorf("unknown flag %s", arg)
		}
		a.flags[name] = append(a.flags[name], value)
	}
	return a, nil
}

func (a ctlArgs) has(name string) bool { return len(a.flags[name]) > 0 }

func (a ctlArgs) get(name string) string {
	if v := a.flags[name]; len(v) > 0 {
		return v[len(v)-1]
	}
	return ""
}

// command is a command of ctl: how many words it takes after its name and the flags of its own.
type ctlCommand struct {
	min, max int
	flags    []string
}

var signFlags = []string{"wallet-sig", "typed-data-out"}

var ctlCommands = map[string]ctlCommand{
	"status": {}, "pending": {}, "alignment": {}, "links": {1, 1, nil}, "resend": {1, 1, []string{"key"}}, "why": {3, 3, nil},
	"pause": {0, 0, []string{"evidence", "contract"}}, "unpause": {0, 0, []string{"unfounded", "replace", "contract"}},
	"vote": {3, 3, nil}, "propose": {3, 3, nil}, "execute": {1, 1, nil}, "attach-reserve-list": {2, 2, nil},
	"prove-false-claim": {1, 1, []string{"signatures"}}, "deliver-cs": {0, 1, nil},
	"leave": {0, 0, []string{"wallet-sig", "typed-data-out", "no-wallet-sig", "give-up-epoch"}}, "withdraw-bond": {},
	"withdraw-bond-deposit": {}, "release-excess-bond": {}, "lock-bond": {}, "set-return": {1, 1, signFlags},
	"rotate-signer": {0, 0, []string{"wallet-sig", "typed-data-out", "new-key"}}, "set-signature-url": {1, 1, nil},
	"cancel-application": {}, "appeal": {1, 1, []string{"evidence"}}, "return-slash": {1, 1, nil},
	"pay-reserve":    {1, 1, nil},
	"sign-whitelist": {1, 1, []string{"replace"}}, "sign-founder-removal": {1, 1, []string{"replace"}},
	"sign-founder-removal-cancel": {1, 1, []string{"replace"}},
	"wallet-hold":                 {0, 0, []string{"for"}}, "wallet-release": {},
	"incidents": {}, "accept-incident": {2, 2, []string{"reason", "undo"}},
}

func readInput(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxInput+1))
	if err == nil && len(data) > maxInput {
		err = fmt.Errorf("%s holds more than %d bytes", path, maxInput)
	}
	return data, err
}

func number(s string) (uint64, error) {
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number", s)
	}
	return n, nil
}

// opOf is the operation of a command line.
func opOf(name string, a ctlArgs, w []string) (op control.Op, err error) {
	op.Kind = name
	switch name {
	case "resend":
		op.Channel, op.Keys = w[0], a.flags["key"]
	case "why":
		op.ProposalKind, op.Key, op.Value = w[0], w[1], w[2]
	case "pause":
		switch ev := a.get("evidence"); ev {
		case "":
			return op, errors.New("pause needs --evidence <file|auto>")
		case "auto":
		default:
			data, err := readInput(ev)
			if err != nil {
				return op, err
			}
			if !json.Valid(data) {
				if data, err = json.Marshal(string(data)); err != nil {
					return op, err
				}
			}
			op.Evidence = data
		}
		if op.Contract = a.get("contract"); op.Contract == "" {
			op.Contract = "all"
		}
	case "unpause":
		if op.Contract = a.get("contract"); op.Contract == "" {
			op.Contract = "all"
		}
		op.Unfounded, op.Replace = a.has("unfounded"), a.has("replace")
	case "vote":
		if w[0] != "application" && w[0] != "proposal" || w[2] != "yes" && w[2] != "no" {
			return op, errors.New("vote application|proposal <id> yes|no")
		}
		op.Kind, op.Yes = "vote-"+w[0], w[2] == "yes"
		op.ID, err = number(w[1])
	case "propose":
		op.ProposalKind, op.Key, op.Value = w[0], w[1], w[2]
	case "execute", "return-slash", "pay-reserve":
		op.ID, err = number(w[0])
	case "attach-reserve-list":
		if op.ID, err = number(w[0]); err != nil {
			return op, err
		}
		data, err := readInput(w[1])
		if err != nil {
			return op, err
		}
		op.Payload = string(data)
	case "prove-false-claim":
		claim, err := readInput(w[0])
		if err != nil {
			return op, err
		}
		if a.get("signatures") == "" {
			return op, errors.New("prove-false-claim needs --signatures <file>")
		}
		sigs, err := readInput(a.get("signatures"))
		if err != nil {
			return op, err
		}
		op.Payload, op.Members = string(claim), strings.Fields(string(sigs))
	case "accept-incident":
		op.Check, op.Reason = w[0], strings.TrimSpace(a.get("reason"))
		switch {
		case a.has("undo"):
			op.Kind = "undo-incident"
		case op.Reason == "":
			return op, errors.New("accept-incident needs --reason <text>")
		}
		op.ID, err = number(w[1])
	case "wallet-hold":
		op.Value = a.get("for")
	case "deliver-cs":
		if len(w) > 0 {
			op.Wallet = w[0]
		}
	case "leave":
		op.NoWalletSig, op.GiveUpEpoch = a.has("no-wallet-sig"), a.has("give-up-epoch")
	case "set-return":
		op.CsReturn = w[0]
	case "rotate-signer":
		if op.NewSignerKeyFile = a.get("new-key"); op.NewSignerKeyFile == "" {
			return op, errors.New("rotate-signer needs --new-key <file>")
		}
		// the relayer reads it, from its own directory
		op.NewSignerKeyFile, err = filepath.Abs(op.NewSignerKeyFile)
	case "set-signature-url":
		op.URL = w[0]
	case "appeal":
		if op.ID, err = number(w[0]); err != nil {
			return op, err
		}
		if a.get("evidence") == "" {
			return op, errors.New("appeal needs --evidence <file>")
		}
		data, err := readInput(a.get("evidence"))
		if err != nil {
			return op, err
		}
		op.Value = hexutil.Encode(crypto.Keccak256(data))
	case "sign-whitelist", "sign-founder-removal", "sign-founder-removal-cancel":
		op.Members, op.Replace = strings.Split(w[0], ","), a.has("replace")
	}
	return op, err
}

// clean takes the control and format characters out of text that may come from outside, so that it cannot move the
// cursor, hide what follows or pose as a line of its own.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return ' '
		}
		return r
	}, s)
}

type printer struct{ w io.Writer }

// line writes one line, cleaned.
func (p printer) line(format string, a ...any) {
	fmt.Fprintln(p.w, clean(fmt.Sprintf(format, a...)))
}

// table writes rows in columns.
func (p printer) table(rows [][]string) {
	t := tabwriter.NewWriter(p.w, 0, 4, 2, ' ', 0)
	for _, row := range rows {
		cells := make([]string, len(row))
		for i, c := range row {
			cells[i] = clean(c)
		}
		fmt.Fprintln(t, strings.Join(cells, "\t"))
	}
	t.Flush()
}

type ctlRun struct {
	ctx  context.Context
	args ctlArgs
	in   *bufio.Reader
	out  io.Writer // the answer
	show printer   // what a person reads: stderr with --json, so that out stays JSON
	api  control.API
}

// ctl runs "relayer ctl args" and returns its exit code.
func ctl(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer,
	connect func(configPath string) (control.API, error)) int {
	fail := func(err error) int {
		printer{errOut}.line("relayer ctl: %v", err)
		return exitError
	}
	a, err := parseCtl(args)
	if err != nil {
		return fail(err)
	}
	if len(a.words) == 0 {
		fmt.Fprintln(errOut, ctlUsage)
		return exitError
	}
	name, words := a.words[0], a.words[1:]
	c, ok := ctlCommands[name]
	if !ok || len(words) < c.min || len(words) > c.max {
		fmt.Fprintln(errOut, ctlUsage)
		return fail(fmt.Errorf("unknown command or wrong number of arguments: %s", name))
	}
	for f := range a.flags {
		if f != "config" && f != "json" && f != "yes" && !slices.Contains(c.flags, f) {
			return fail(fmt.Errorf("%s takes no --%s", name, f))
		}
	}
	r := &ctlRun{ctx: ctx, args: a, in: bufio.NewReader(in), out: out, show: printer{out}}
	if a.has("json") {
		r.show = printer{errOut}
	}
	var op control.Op
	if !slices.Contains([]string{"status", "pending", "alignment", "incidents", "links"}, name) {
		if op, err = opOf(name, a, words); err != nil {
			return fail(err)
		}
	}
	path := a.get("config")
	if path == "" {
		path = defaultConfig
	}
	if r.api, err = connect(path); err != nil {
		return fail(err)
	}
	var code int
	switch name {
	case "status":
		code, err = r.status()
	case "pending":
		code, err = r.pending()
	case "alignment":
		code, err = r.alignment()
	case "incidents":
		code, err = r.incidents()
	case "links":
		code, err = r.links(words[0])
	default:
		code, err = r.operate(op)
	}
	if err != nil {
		return fail(err)
	}
	return code
}

func (r *ctlRun) json(v any) error {
	e := json.NewEncoder(r.out)
	e.SetIndent("", "  ")
	return e.Encode(v)
}

// ask reads one line of the answer.
func (r *ctlRun) ask(prompt string) string {
	fmt.Fprint(r.show.w, prompt)
	line, _ := r.in.ReadString('\n')
	return strings.TrimSpace(line)
}

// walletSig is the Polygon wallet's signature of the plan's typed data, nil when none was given.
func (r *ctlRun) walletSig(plan control.Plan) ([]byte, error) {
	r.show.line("")
	r.show.line("The Polygon wallet %s has to sign this typed data (eth_signTypedData_v4):", plan.ExpectedSigner)
	for _, line := range strings.Split(string(plan.TypedData), "\n") {
		r.show.line("%s", line)
	}
	if file := r.args.get("typed-data-out"); file != "" {
		if err := os.WriteFile(file, plan.TypedData, 0o600); err != nil {
			return nil, err
		}
		r.show.line("written to %s", file)
	}
	text := r.args.get("wallet-sig")
	if text == "" && !r.args.has("yes") && !r.args.has("json") {
		text = r.ask("signature (0x..., empty to stop): ")
	}
	if text == "" {
		r.show.line("not signed: nothing was sent. Run the command again with --wallet-sig 0x...")
		return nil, nil
	}
	sig, err := hexutil.Decode(text)
	if err != nil || len(sig) != 65 {
		return nil, errors.New("a signature is 65 bytes in 0x hex")
	}
	return sig, nil
}

func (r *ctlRun) operate(op control.Op) (int, error) {
	if op.Kind == "resend" {
		r.show.line("reading channel %s, one call for each certificate: this may take minutes", op.Channel)
	}
	plan, err := r.api.Prepare(r.ctx, op)
	if err != nil {
		return 0, err
	}
	r.show.line("%s", plan.Summary)
	for _, c := range plan.Calls {
		fee := ""
		if c.MaxFee != "" {
			fee = ", max fee " + c.MaxFee + " CS"
		}
		r.show.line("  %s %s.%s(%s)%s", c.Chain, c.Contract, c.Method, strings.Join(c.Args, ", "), fee)
	}
	if len(plan.Published) > 0 {
		r.show.line("signed and published so far:")
	}
	for _, m := range plan.Published {
		r.show.line("  %s", m)
	}
	for _, w := range plan.Warnings {
		r.show.line("WARNING: %s", w)
	}
	if op.Kind == "why" {
		if r.args.has("json") {
			return exitDone, r.json(plan)
		}
		return exitDone, nil
	}
	var sig []byte
	if plan.TypedData != nil {
		if sig, err = r.walletSig(plan); err != nil || sig == nil {
			return exitNotConfirmed, err
		}
	}
	// an accepted incident lets the relayer sign again: the number is typed, always
	if op.Kind == "accept-incident" {
		id := strconv.FormatUint(op.ID, 10)
		if r.ask("type the id "+id+" to accept: ") != id {
			r.show.line("not confirmed: nothing was accepted")
			return exitNotConfirmed, nil
		}
	} else if !r.args.has("yes") || op.Kind == "prove-false-claim" { // a proof that slashes is asked for always
		if answer := r.ask("proceed? [y/N] "); answer != "y" && answer != "yes" {
			r.show.line("not confirmed: nothing was sent")
			return exitNotConfirmed, nil
		}
	}
	res, err := r.api.Execute(r.ctx, plan.ID, sig)
	if err != nil {
		return 0, err
	}
	code := exitDone
	for _, s := range res.Sent {
		if s.Outcome == control.Failed || s.Outcome == control.Unknown {
			code = exitError
		}
	}
	if res.Refusal != nil {
		code = exitRefused
	}
	if r.args.has("json") {
		return code, r.json(res)
	}
	for _, s := range res.Sent {
		r.show.line("%s.%s: %s %s", s.Contract, s.Method, s.Outcome, s.Detail)
	}
	if res.Refusal != nil {
		r.show.line("refused by the contract: %s", res.Refusal.Message)
		if res.Refusal.Prefix != "" {
			r.show.line("reason word: %s", res.Refusal.Prefix)
		}
	}
	if op.Kind == "resend" {
		r.show.line("%d certificates queued again", res.Requeued)
	}
	if res.Note != "" {
		r.show.line("%s", res.Note)
	}
	return code, nil
}

func at(ms int64) string {
	if ms == 0 {
		return "-"
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04 MST")
}

// known is yes or no, unknown while the answer was not read.
func known(read, yes bool) string {
	switch {
	case !read:
		return "unknown"
	case yes:
		return "yes"
	}
	return "no"
}

func (r *ctlRun) status() (int, error) {
	s, err := r.api.Status(r.ctx)
	if err != nil {
		return 0, err
	}
	if r.args.has("json") {
		return exitDone, r.json(s)
	}
	p := r.show
	for _, w := range s.Warnings {
		p.line("WARNING: %s", w)
	}
	if x := s.Relayer; x != nil {
		// without the admitted versions, neither is known
		p.line("relayer %d: %s, founder %v, version %s (admitted %s)", x.ID, x.Status, x.Founder, x.Version,
			known(s.Build.Admitted != nil, x.VersionAdmitted))
		for _, f := range x.Flags {
			if f.On {
				p.line("  flag %d on, set by %s (seq %d)", f.Reason, f.Source, f.Seq)
			}
		}
		if s.InactiveSinceMs != 0 {
			p.line("  inactive since %s", at(s.InactiveSinceMs))
		}
	} else {
		p.line("relayer: no record of this node wallet in Registry")
	}
	p.line("running build %s (admitted %s)", s.Build.Version,
		known(s.Build.Admitted != nil, s.Build.Admitted != nil && *s.Build.Admitted))
	p.line("watchdog %s, last cycle %s", s.Watchdog, at(s.LastCycleMs))
	if s.WalletHeldUntilMs != 0 {
		p.line("node wallet held until %s: nothing is sent from it (relayer ctl wallet-release ends it)",
			at(s.WalletHeldUntilMs))
	}
	for _, w := range s.Waits {
		p.line("  %s waits since %s: %s", w.Check, at(w.SinceMs), w.Why)
	}
	if len(s.Alarms) > 0 {
		p.line("alarms: %s", strings.Join(s.Alarms, ", "))
	}
	r.bootstrapWait(s.Bootstrap)
	if b := s.Bond; b != nil {
		p.line("bond %s CS, locked %v, exit %s, removed from the vault %s", b.BondCS, b.Locked, at(b.ExitAtMs),
			at(b.RemovedFromVaultAtMs))
		p.line("  withdrawBond from %s, BondClear %s: %s", at(b.WithdrawFromMs), b.Clear, b.ClearWhy)
		if b.ExcessReleaseAtMs != 0 || b.SlashID >= 0 {
			p.line("  excess release %s, slash %d", at(b.ExcessReleaseAtMs), b.SlashID)
		}
	}
	for _, w := range s.LeavingBonds {
		p.line("BondClear of %s waits since %s: %s", w.NodeWallet, at(w.SinceMs), w.Why)
	}
	if x := s.Participation; x != nil {
		p.line("participation in epoch %d: flagged %v, closed %v, eligible %d", x.Epoch, x.Flagged, x.Closed, x.Eligible)
	}
	if len(s.Sets) > 0 {
		rows := [][]string{{"set", "nonce", "N", "T", "U"}}
		for _, x := range s.Sets {
			rows = append(rows, []string{x.Contract, fmt.Sprint(x.Nonce), fmt.Sprint(x.N), fmt.Sprint(x.T),
				fmt.Sprint(x.U)})
		}
		p.table(rows)
	}
	if x := s.Pause; x != nil {
		p.line("Token pause: %s (nonce %d, since %s, full until %s); next own pause from %s", x.Level, x.Nonce,
			at(x.SinceMs), at(x.FullUntilMs), at(x.TokenNextAllowedMs))
		if x.VaultBlock != "" {
			p.line("vault pause: not now: %s (from %s)", x.VaultBlock, at(x.VaultNextAtS*1000))
		}
	}
	if v := s.Vault; v != nil {
		p.line("vault: paused %v, withdraw only %v, user USDC %s, cap %s, daily cap %s (block %d, %ds old)", v.Paused,
			v.WithdrawOnly, v.UserUsdc, v.Cap, v.DailyCap, v.Block, v.AgeS)
	}
	if x := s.Queue; x != nil {
		p.line("vault queue: %d claims waiting, %s USDC", x.Waiting, x.USDC)
	}
	if n := s.ClaimsWaiting; n > 0 {
		p.line("withdrawals signed and not claimed: %d", n)
	}
	if m := s.Mint; m != nil && m.Mismatch {
		p.line("Mint is in mismatch: %s", m.Duty)
	}
	if len(s.OpenMints) > 0 {
		p.line("open mints (deposits): %v", s.OpenMints)
	}
	for _, i := range s.Incidents {
		r.incident(i)
	}
	p.line("node wallet %s CS, submitter %s POL, Polygon wallet %s POL", s.NodeCS, s.SubmitterPOL, s.WalletPOL)
	p.line("fees: %s CS in 24h, %s CS in 7d; %d timed reads today, %s CS", s.FeesCS24h, s.FeesCS7d, s.TimedReads,
		s.TimedFeesCS)
	for _, u := range s.Unread {
		p.line("not read: %s", u)
	}
	return exitDone, nil
}

func (r *ctlRun) incidents() (int, error) {
	list, err := r.api.Incidents(r.ctx)
	if err != nil {
		return 0, err
	}
	if r.args.has("json") {
		return exitDone, r.json(list)
	}
	for _, i := range list {
		r.incident(i)
	}
	if len(list) == 0 {
		r.show.line("no incidents")
	}
	return exitDone, nil
}

func (r *ctlRun) incident(i loops.Incident) {
	state := "not accepted"
	switch {
	case i.Accepted:
		state = "accepted " + at(i.AcceptedAtMs) + ": " + i.Reason
	case i.AcceptedAtMs != 0:
		state = "accepted " + at(i.AcceptedAtMs) + " but the finding differs, so it fails: " + i.Reason
	}
	r.show.line("%s %d: %s", i.Check, i.ID, state)
	if i.FirstSeenMs != 0 {
		r.show.line("  first seen %s", at(i.FirstSeenMs))
	}
	keys := make([]string, 0, len(i.Values))
	for k := range i.Values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		r.show.line("  %s: %s", k, i.Values[k])
	}
	if i.Blocked != "" {
		r.show.line("  cannot be accepted now: %s", i.Blocked)
	}
}

func (r *ctlRun) pending() (int, error) {
	s, err := r.api.Pending(r.ctx)
	if err != nil {
		return 0, err
	}
	if r.args.has("json") {
		return exitDone, r.json(s)
	}
	p := r.show
	vote := func(v string) string {
		if v == "" {
			return "not voted here"
		}
		return "voted " + v
	}
	for _, a := range s.Applications {
		p.line("application %d: %s, voting ends %s, %s", a.ID, a.Counts(), at(a.VoteEndMs), vote(a.OwnVote))
		if a.Links != "" {
			p.line("  %s (relayer ctl links %d)", a.Links, a.ID)
		}
	}
	for _, x := range s.Proposals {
		p.line("proposal %d: %s %s %s, %s, %d yes, %d no, voting ends %s, %s", x.ID, x.Kind, x.Key, x.Value, x.Status,
			x.Yes, x.No, at(x.VotingEndMs), vote(x.OwnVote))
	}
	if len(s.Certificates) > 0 {
		rows := [][]string{{"certificate", "key", "target", "signers", "state"}}
		for _, c := range s.Certificates {
			for _, t := range c.Targets {
				rows = append(rows, []string{c.Type, c.Key, t.Target, fmt.Sprintf("%d/%d", t.Signers, t.Need), t.State})
			}
		}
		p.table(rows)
	}
	for _, u := range s.Updates {
		p.line("vault update signed, not applied: %s %d", u.Kind, u.Nonce)
	}
	for _, c := range s.Claims {
		p.line("to deliver: %s CS of %s (relayer ctl deliver-cs %s)", c.CS, c.Wallet, c.Wallet)
	}
	for _, d := range s.Decisions {
		p.line("decision of proposal %d (%s), %d days old, waits at %s", d.ProposalID, d.Kind, d.AgeMs/86_400_000,
			strings.Join(d.Waiting, ", "))
		if len(d.Leavers) > 0 {
			p.line("  Bonds' bar is raised by these leavers without a BondClear: %s", strings.Join(d.Leavers, ", "))
		}
		if d.Expired {
			p.line("  expired: propose it again with: %s", d.Command)
		}
	}
	r.bootstrapWait(s.Bootstrap)
	for _, u := range s.Unread {
		p.line("not read: %s", u)
	}
	return exitDone, nil
}

func (r *ctlRun) links(target string) (int, error) {
	report, err := r.api.Links(r.ctx, target)
	if err != nil {
		return 0, err
	}
	if r.args.has("json") {
		return exitDone, r.json(report)
	}
	for _, l := range report.Lines() {
		r.show.line("%s", l)
	}
	return exitDone, nil
}

// bootstrapWait says why activateBootstrap is not sent.
func (r *ctlRun) bootstrapWait(w *loops.BootWaiting) {
	if w == nil {
		return
	}
	p := r.show
	p.line("activateBootstrap is not sent:")
	if w.NoList {
		p.line("  relayer.founders is empty: name the node wallets of the agreed founders")
	}
	for _, wallet := range w.NotApplied {
		p.line("  founder %s has not applied", wallet)
	}
	for _, a := range w.Applicants {
		p.line("  applicant %d: %s", a.ID, strings.Join(a.Missing, ", "))
	}
	for _, id := range w.Strangers {
		p.line("  applicant %d is qualified and not on the list", id)
	}
	if w.Unlisted > 0 {
		p.line("  applications not on the list: %d", w.Unlisted)
	}
}

// shownKeys is how many missing keys the table names.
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

func (r *ctlRun) alignment() (int, error) {
	list, err := r.api.Alignment(r.ctx)
	if err != nil {
		return 0, err
	}
	if r.args.has("json") {
		return exitDone, r.json(list)
	}
	rows := [][]string{{"channel", "source", "counter", "target", "counter", "lag", "acc", "missing"}}
	for _, a := range list {
		rows = append(rows, alignmentRow(a))
	}
	r.show.table(rows)
	return exitDone, nil
}

func alignmentRow(a loops.Alignment) []string {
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
	return []string{a.Channel, a.Source, fmt.Sprint(a.SourceCounter), a.Target, fmt.Sprint(a.TargetCounter),
		fmt.Sprint(a.Lag), match, missing}
}
