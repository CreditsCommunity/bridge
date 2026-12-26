package console

// The operations of the console: the fields of each form, and the control.Op they make, as relayer ctl makes it from
// its command line.

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
)

// maxInput bounds each file, as of relayer ctl.
const maxInput = 64 << 10

// Field is one input of a form. Type is text, select, check, file or hidden.
type Field struct {
	Name, Label, Type, Value string
	Options                  []string // of a select; the first is what stands before a choice
}

// Form is an operation as a page shows it: nothing is filled in but what the page was built on.
type Form struct {
	Op, Title, Button, Note string
	Fields                  []Field
}

func text(name, label string) Field   { return Field{Name: name, Label: label, Type: "text"} }
func check(name, label string) Field  { return Field{Name: name, Label: label, Type: "check"} }
func file(name, label string) Field   { return Field{Name: name, Label: label, Type: "file"} }
func hidden(name, value string) Field { return Field{Name: name, Type: "hidden", Value: value} }
func choose(name, label string, options ...string) Field {
	return Field{Name: name, Label: label, Type: "select", Options: options}
}

// contracts of a pause: all first, as without --contract.
var contracts = choose("contract", "Contracts", "all", "token", "vault")

var replace = check("replace", "Override --replace: sign another message at a nonce already signed")

// forms are the operations, each with the form that asks for it.
var forms = map[string]Form{
	"pause": {Title: "Pause", Button: "Prepare pause", Fields: []Field{
		choose("source", "Evidence", "", "auto", "file"), file("evidence", "Evidence file (with \"file\")"), contracts}},
	"unpause": {Title: "Unpause", Button: "Prepare unpause", Fields: []Field{contracts,
		check("unfounded", "Override --unfounded: the pause had no ground (bans the pausers for 30 days)"), replace}},
	"vote-application": {Title: "Vote on an application", Button: "Prepare vote",
		Fields: []Field{text("id", "Application id"), choose("vote", "Vote", "", "yes", "no")}},
	"vote-proposal": {Title: "Vote on a proposal", Button: "Prepare vote",
		Fields: []Field{text("id", "Proposal id"), choose("vote", "Vote", "", "yes", "no")}},
	"propose": {Title: "Propose", Button: "Prepare proposal",
		Fields: []Field{text("type", "Kind"), text("key", "Key (may be empty)"), text("value", "Value")}},
	"execute": {Title: "Execute a proposal", Button: "Prepare execution", Fields: []Field{text("id", "Proposal id")}},
	"attach-reserve-list": {Title: "Attach a reserve list", Button: "Prepare attaching",
		Fields: []Field{text("id", "Proposal id"), file("list", "Reserve list file")}},
	"pay-reserve": {Title: "Pay the reserve", Button: "Prepare payment", Fields: []Field{text("id", "Proposal id")}},
	"sign-whitelist": {Title: "Sign a whitelist of founders", Button: "Prepare signature",
		Fields: []Field{text("members", "Addresses, separated by commas"), replace}},
	"sign-founder-removal": {Title: "Sign a founder's removal", Button: "Prepare signature",
		Fields: []Field{text("members", "Address"), replace}},
	"sign-founder-removal-cancel": {Title: "Sign the cancel of a removal", Button: "Prepare signature",
		Fields: []Field{text("members", "Address"), replace}},
	"prove-false-claim": {Title: "Prove a false claim", Button: "Prepare proof",
		Fields: []Field{file("claim", "Claim file"), file("signatures", "Signatures file, one 0x... per line")}},
	"accept-incident": {Title: "Accept an incident", Button: "Prepare acceptance",
		Fields: []Field{text("check", "Check"), text("id", "Number"), text("reason", "Reason")}},
	"undo-incident": {Title: "Take back an acceptance", Button: "Prepare undo",
		Fields: []Field{text("check", "Check"), text("id", "Number")}},
	"resend": {Title: "Send a channel again", Button: "Prepare resend", Note: "Reads one call for each certificate: " +
		"this may take minutes.", Fields: []Field{text("channel", "Channel"), text("keys", "Keys (empty: all missing)")}},
	"why": {Title: "Why was a relay refused", Button: "Ask", Note: "Nothing is sent.",
		Fields: []Field{text("type", "Certificate type"), text("key", "Key"), text("target", "Target")}},
	"deliver-cs": {Title: "Deliver CS", Button: "Prepare delivery",
		Fields: []Field{text("wallet", "Wallet (empty: your own)")}},
	"wallet-hold": {Title: "Hold the node wallet", Button: "Prepare hold",
		Fields: []Field{text("for", "For how long (empty: 30m, at most 4h)")}},
	"wallet-release": {Title: "End the hold of the node wallet", Button: "Prepare release"},
	"leave": {Title: "Leave", Button: "Prepare leave", Fields: []Field{
		check("no-wallet-sig", "Override --no-wallet-sig: only after 180 days of inactivity, the wallet's key being lost"),
		check("give-up-epoch", "Override --give-up-epoch: leave although the share of an ended epoch is lost")}},
	"withdraw-bond":         {Title: "Withdraw the bond", Button: "Prepare withdrawal"},
	"withdraw-bond-deposit": {Title: "Withdraw the bond deposit", Button: "Prepare withdrawal"},
	"release-excess-bond":   {Title: "Release the excess bond", Button: "Prepare release"},
	"set-return": {Title: "Set the CS return wallet", Button: "Prepare change",
		Fields: []Field{text("wallet", "Credits wallet (base58)")}},
	"rotate-signer": {Title: "Rotate the signing key", Button: "Prepare rotation",
		Note:   "The new key file is made on the server, in keys.dir: relayer keygen -out FILE.",
		Fields: []Field{text("new-key", "Path of the new key file on the server")}},
	"set-signature-url":  {Title: "Set the signature URL", Button: "Prepare change", Fields: []Field{text("url", "URL")}},
	"cancel-application": {Title: "Cancel the application", Button: "Prepare cancel"},
	"appeal": {Title: "Appeal a slash", Button: "Prepare appeal", Note: "The chain keeps the file's hash: publish " +
		"the file yourself.", Fields: []Field{text("id", "Slash id"), file("evidence", "Evidence file")}},
	"return-slash": {Title: "Return a slash", Button: "Prepare return", Fields: []Field{text("id", "Slash id")}},
}

// Operations are the kinds the console has a form for.
func Operations() []string {
	out := make([]string, 0, len(forms))
	for op := range forms {
		out = append(out, op)
	}
	slices.Sort(out)
	return out
}

// form is the form of op with some fields fixed: they are hidden, and the title says what they are.
func form(op, button string, fixed ...string) Form {
	f := forms[op]
	f.Op = op
	if button != "" {
		f.Button = button
	}
	fields := slices.Clone(f.Fields)
	for i := 0; i+1 < len(fixed); i += 2 {
		j := slices.IndexFunc(fields, func(x Field) bool { return x.Name == fixed[i] })
		if j >= 0 {
			fields[j] = hidden(fixed[i], fixed[i+1])
		}
	}
	f.Fields = fields
	return f
}

func number(s string) (uint64, error) {
	n, err := strconv.ParseUint(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number", s)
	}
	return n, nil
}

// OpOf is the operation of a form. A field the form does not have is refused, so that nothing gets into an operation
// that its page did not show.
func OpOf(kind string, fields map[string]string, files map[string][]byte) (op control.Op, err error) {
	f, ok := forms[kind]
	if !ok {
		return op, fmt.Errorf("the console has no operation %q", kind)
	}
	known := func(name string, isFile bool) bool {
		return slices.ContainsFunc(f.Fields, func(x Field) bool { return x.Name == name && (x.Type == "file") == isFile })
	}
	for name := range fields {
		if !known(name, false) {
			return op, fmt.Errorf("%s takes no %q", kind, name)
		}
	}
	for name, data := range files {
		if !known(name, true) {
			return op, fmt.Errorf("%s takes no file %q", kind, name)
		}
		if len(data) > maxInput {
			return op, fmt.Errorf("the file holds more than %d bytes", maxInput)
		}
	}
	get := func(name string) string { return strings.TrimSpace(fields[name]) }
	on := func(name string) bool { return fields[name] == "true" }
	need := func(name string) ([]byte, error) {
		data, ok := files[name]
		if !ok {
			return nil, fmt.Errorf("%s needs the file %q", kind, name)
		}
		return data, nil
	}
	id := func() (err error) {
		op.ID, err = number(fields["id"])
		return err
	}
	op.Kind = kind
	switch kind {
	case "pause", "unpause":
		switch op.Contract = get("contract"); op.Contract {
		case "":
			op.Contract = "all"
		case "all", "token", "vault":
		default:
			return op, errors.New("contracts: all, token or vault")
		}
		if kind == "unpause" {
			op.Unfounded, op.Replace = on("unfounded"), on("replace")
			break
		}
		switch get("source") {
		case "auto":
			if _, ok := files["evidence"]; ok {
				return op, errors.New("a file is given: choose \"file\" as the evidence")
			}
		case "file":
			data, err := need("evidence")
			if err != nil {
				return op, err
			}
			if !json.Valid(data) {
				if data, err = json.Marshal(string(data)); err != nil {
					return op, err
				}
			}
			op.Evidence = data
		default:
			return op, errors.New("pause needs the evidence: auto, or a file")
		}
	case "vote-application", "vote-proposal":
		if v := get("vote"); v != "yes" && v != "no" {
			return op, errors.New("vote yes or no")
		}
		op.Yes = get("vote") == "yes"
		err = id()
	case "propose":
		op.ProposalKind, op.Key, op.Value = get("type"), get("key"), get("value")
	case "why":
		op.ProposalKind, op.Key, op.Value = get("type"), get("key"), get("target")
	case "execute", "return-slash", "pay-reserve":
		err = id()
	case "attach-reserve-list":
		if err = id(); err != nil {
			return op, err
		}
		data, err := need("list")
		op.Payload = string(data)
		return op, err
	case "prove-false-claim":
		claim, err := need("claim")
		if err != nil {
			return op, err
		}
		sigs, err := need("signatures")
		op.Payload, op.Members = string(claim), strings.Fields(string(sigs))
		return op, err
	case "accept-incident", "undo-incident":
		op.Check, op.Reason = get("check"), get("reason")
		if kind == "accept-incident" && op.Reason == "" {
			return op, errors.New("accepting an incident needs a reason")
		}
		err = id()
	case "resend":
		op.Channel = get("channel")
		if keys := strings.Fields(get("keys")); len(keys) > 0 {
			op.Keys = keys
		}
	case "wallet-hold":
		op.Value = get("for")
	case "deliver-cs":
		op.Wallet = get("wallet")
	case "leave":
		op.NoWalletSig, op.GiveUpEpoch = on("no-wallet-sig"), on("give-up-epoch")
	case "set-return":
		op.CsReturn = get("wallet")
	case "rotate-signer":
		// the relayer reads it; a relative path would be one of its working directory, which the page does not show
		if op.NewSignerKeyFile = get("new-key"); !filepath.IsAbs(op.NewSignerKeyFile) {
			return op, errors.New("give the absolute path of the new key file on the server")
		}
	case "set-signature-url":
		op.URL = get("url")
	case "appeal":
		if err = id(); err != nil {
			return op, err
		}
		data, err := need("evidence")
		op.Value = hexutil.Encode(crypto.Keccak256(data))
		return op, err
	case "sign-whitelist", "sign-founder-removal", "sign-founder-removal-cancel":
		for _, m := range strings.Split(get("members"), ",") {
			op.Members = append(op.Members, strings.TrimSpace(m))
		}
		op.Replace = on("replace")
	}
	return op, err
}

// FormOf is the form of the operation kind, as the console shows it: cmd/relayer-tui shares the forms (with
// Operations, OpOf and AlarmText). The relayer itself does not call it.
func FormOf(kind string) (Form, bool) {
	if _, ok := forms[kind]; !ok {
		return Form{}, false
	}
	return form(kind, ""), true
}
