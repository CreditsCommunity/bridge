package contracts_test

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

func callRow(state credits.TxState, method string, params ...*general.Variant) credits.ContractTx {
	return credits.ContractTx{Kind: credits.KindCall, Method: method, Params: params, State: state,
		StateTx: credits.TxID{Seq: 2}}
}

// Every reader of the history takes the certificates of a call from one function: a single call is one entry, a batch
// call one a line, each with its own answer.
func TestCallEntries(t *testing.T) {
	v, ok := credits.VString, credits.StateSuccess
	mint := []*general.Variant{credits.VLong(7), v("w"), credits.VDecimal("1"), credits.VDecimal("1"), v("t"), v("s")}
	two := v("7|a#s1\n8|b#s2")
	entry := func(ty cert.Type, id, fields, sigs, answer string) contracts.CallEntry {
		return contracts.CallEntry{Type: ty, ID: id, Fields: fields, Sigs: sigs, Answer: answer}
	}
	report := func(e contracts.CallEntry) contracts.CallEntry { e.Report = true; return e }
	for name, c := range map[string]struct {
		target  cert.Target
		row     credits.ContractTx
		answer  string
		all     []contracts.CallEntry
		applied []string // the ids that took effect
	}{
		"relay": {cert.TargetToken, callRow(ok, "relay", v("MintOrder"), v("3|x"), v(""), v("s")), "applied",
			[]contracts.CallEntry{entry(cert.MintOrder, "3", "3|x", "s", "applied")}, []string{"3"}},
		"mint": {cert.TargetMint, callRow(ok, "mint", mint...), "applied",
			[]contracts.CallEntry{entry(cert.Mint, "7", "", "s", "applied")}, []string{"7"}},
		"report": {cert.TargetMint, callRow(ok, "reportMintSigs", mint...), "ok 1 0",
			[]contracts.CallEntry{report(entry(cert.Mint, "7", "", "s", "ok 1 0"))}, []string{"7"}},
		"relayMany": {cert.TargetCustody, callRow(ok, "relayMany", v("Burn"), two), "applied\norder",
			[]contracts.CallEntry{entry(cert.Burn, "7", "7|a", "s1", "applied"), entry(cert.Burn, "8", "8|b", "s2", "order")},
			[]string{"7"}},
		"mintMany": {cert.TargetMint, callRow(ok, "mintMany", two), "done\napplied",
			[]contracts.CallEntry{entry(cert.Mint, "7", "7|a", "s1", "done"), entry(cert.Mint, "8", "8|b", "s2", "applied")},
			[]string{"8"}},
		"reportMany": {cert.TargetMint, callRow(ok, "reportMany", two), "ok 2 0\nstate",
			[]contracts.CallEntry{report(entry(cert.Mint, "7", "7|a", "s1", "ok 2 0")),
				report(entry(cert.Mint, "8", "8|b", "s2", "state"))}, []string{"7"}},
		"a batch without its answer": {cert.TargetMint, callRow(ok, "mintMany", two), "",
			[]contracts.CallEntry{entry(cert.Mint, "7", "7|a", "s1", ""), entry(cert.Mint, "8", "8|b", "s2", "")}, nil},
		"an answer of another number of lines": {cert.TargetMint, callRow(ok, "mintMany", two), "applied",
			[]contracts.CallEntry{entry(cert.Mint, "7", "7|a", "s1", ""), entry(cert.Mint, "8", "8|b", "s2", "")}, nil},
		"a failed call":      {cert.TargetMint, callRow(credits.StateFailed, "mintMany", two), "", nil, nil},
		"mintMany elsewhere": {cert.TargetToken, callRow(ok, "mintMany", two), "applied\napplied", nil, nil},
		"another method":     {cert.TargetToken, callRow(ok, "register"), "", nil, nil},
		"not a string":       {cert.TargetMint, callRow(ok, "mintMany", credits.VLong(1)), "", nil, nil},
	} {
		if got := contracts.CallEntries(c.target, c.row, c.answer); c.row.State == ok && !reflect.DeepEqual(got, c.all) {
			t.Errorf("%s: %+v, want %+v", name, got, c.all)
		}
		var applied []string
		for _, e := range contracts.AppliedEntries(c.target, c.row, c.answer) {
			applied = append(applied, e.ID)
		}
		if !reflect.DeepEqual(applied, c.applied) {
			t.Errorf("%s: applied %v, want %v", name, applied, c.applied)
		}
	}
}

// A text as long as the contract takes, in characters of three bytes, is read.
func TestCallEntriesAtTheContractsBounds(t *testing.T) {
	lines := make([]string, 16)
	for i := range lines {
		lines[i] = strconv.Itoa(i) + "|a#"
	}
	text := strings.Join(lines, "\n")
	text += strings.Repeat("\u20ac", 20_480-len(text))
	row := callRow(credits.StateSuccess, "mintMany", credits.VString(text))
	if got := contracts.CallEntries(cert.TargetMint, row, ""); len(got) != 16 || got[15].ID != "15" {
		t.Fatal(len(got), len(text))
	}
}
