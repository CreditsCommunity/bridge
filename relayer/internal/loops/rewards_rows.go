package loops

// The rows of a contract's history are what anyone sent it: a parameter may be a NaN, a map, or very large, and the
// method name anything. Nothing of a row is kept as it came: each call is read at first sight into an rwCall, which
// holds only what the replay uses, of the exact shape and bounded. Only the calls the replay may need are kept while
// their state row is not read: those of the methods below with arguments the contract's method takes. Of any other
// call only that it succeeded at some time matters, and its state row says that.

import (
	"crypto/sha256"
	"slices"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// The methods the replay knows.
const (
	rwRelayCall uint8 = iota + 1
	rwCloseAccountingCall
	rwMintMethod
	rwReportMethod
	// the calls of several certificates (spec 5.4); each entry that took effect is applied as the single call is
	rwMintBatch
	rwReportBatch
)

// The bounds of what is kept of a call: above the largest a contract accepts.
const (
	rwMaxType    = 32
	rwMaxFields  = 2 << 10
	rwMaxPayload = 16 << 10
	rwMaxBase58  = 44
	rwMaxTxHex   = 66
	rwSigText    = 132
)

// rwMintArgs are what is kept of mint and reportMintSigs: the deposit id, the signatures, and the values sent when they
// can be read (Valued).
type rwMintArgs struct {
	ID            uint64
	Sigs          [][]byte
	Valued        bool
	To, Tx        [32]byte
	Amount, Price int64
}

// rwCall is one call of a history.
type rwCall struct {
	ID, StateTx credits.TxID
	TimeMs      int64
	State       credits.TxState
	Method      uint8
	// Answer is what a mint or a report returned, from its state row.
	Answer rwAnswer `json:",omitempty"`
	// Type, Fields and Payload of a relay that parses as a certificate. A relay with no Type, or a mint with no Args,
	// cannot be read: if it succeeded, its epoch is not at hand.
	Type, Fields, Payload string      `json:",omitempty"`
	Epoch                 uint64      `json:",omitempty"` // of closeAccounting
	Args                  *rwMintArgs `json:",omitempty"`
	// Batch are the entries of mintMany and reportMany, nil where one cannot be read; Lines is what the call
	// returned, one line an entry, from its state row.
	Batch []*rwMintArgs `json:",omitempty"`
	Lines string        `json:",omitempty"`
}

// rwAnchor names the last row read; the method only by its hash.
type rwAnchor struct {
	ID, StartTx credits.TxID
	Kind        credits.TxKind
	Method      [32]byte
	Source      [32]byte
}

func anchorOf(r credits.ContractTx) rwAnchor {
	return rwAnchor{ID: r.ID, StartTx: r.StartTx, Kind: r.Kind, Method: sha256.Sum256([]byte(r.Method)), Source: r.Source}
}

// parseCall reads a call row of contract t; ok is false for a call the replay never needs. The node's own word on its
// outcome is not taken: the call waits for its state row.
func parseCall(r credits.ContractTx, t cert.Target) (rwCall, bool) {
	c := rwCall{ID: r.ID, TimeMs: r.TimeMs, State: credits.StatePending}
	switch {
	case r.Method == "relay":
		a, ok := stringParams(r, 4)
		if !ok {
			return c, false
		}
		c.Method = rwRelayCall
		ty, known := certTypeNamed(a[0])
		if !known || !replayed(t, ty) {
			return c, false // no contract takes the first, and the replay has no use for the second
		}
		if len(a[1]) <= rwMaxFields && len(a[2]) <= rwMaxPayload {
			if _, err := cert.Parse(ty, a[1], a[2]); err == nil {
				c.Type, c.Fields, c.Payload = ty.Name(), strings.Clone(a[1]), strings.Clone(a[2])
			}
		}
	case r.Method == "closeAccounting" && t == cert.TargetRewards && len(r.Params) == 1:
		ep, ok := integer(r.Params[0])
		if !ok || ep < 0 {
			return c, false
		}
		c.Method, c.Epoch = rwCloseAccountingCall, uint64(ep)
	case (r.Method == "mint" || r.Method == "reportMintSigs") && t == cert.TargetMint && mintShape(r.Params):
		c.Method, c.Args = rwMintMethod, mintArgsOf(r)
		if r.Method == "reportMintSigs" {
			c.Method = rwReportMethod
		}
	case (r.Method == "mintMany" || r.Method == "reportMany") && t == cert.TargetMint:
		// one that cannot be read is kept with no entry: a successful one is never passed over
		entries := contracts.CallEntries(t, r, "")
		c.Method = rwMintBatch
		if r.Method == "reportMany" {
			c.Method = rwReportBatch
		}
		for _, x := range entries {
			c.Batch = append(c.Batch, entryArgs(x))
		}
	default:
		return c, false
	}
	return c, true
}

// entryArgs are what is kept of an entry of mintMany or reportMany; nil if it is not what a successful call can have.
func entryArgs(x contracts.CallEntry) *rwMintArgs {
	f, err := cert.Parse(cert.Mint, x.Fields, "")
	sigs, ok := readSigs(x.Sigs)
	if err != nil || !ok {
		return nil
	}
	return &rwMintArgs{ID: fieldU64(f, 0), Sigs: sigs, Valued: true, To: fieldWord(f, 1), Tx: fieldWord(f, 4),
		Amount: int64(fieldU64(f, 2)), Price: int64(fieldU64(f, 3))}
}

// batch reports that c is a call of several entries.
func (c rwCall) batch() bool { return c.Method == rwMintBatch || c.Method == rwReportBatch }

// entries are the calls a successful batch c stands for: a mint for each entry answered applied, a report for each
// recorded one. ok is false when the answer does not tell them.
func (c rwCall) entries() (out []rwCall, ok bool) {
	lines := strings.Split(c.Lines, "\n")
	if c.Lines == "" || len(lines) != len(c.Batch) {
		return nil, false
	}
	for i, line := range lines {
		one := rwCall{ID: c.ID, StateTx: c.StateTx, TimeMs: c.TimeMs, State: c.State, Args: c.Batch[i]}
		one.Method, one.Answer = rwMintMethod, answerOf(line)
		if c.Method == rwReportBatch {
			one.Method = rwReportMethod
		}
		if !contracts.TookEffect(c.Method == rwReportBatch, line) {
			continue
		}
		out = append(out, one)
	}
	return out, true
}

// replayed reports that the replay of contract t uses a relayed certificate of type ty.
func replayed(t cert.Target, ty cert.Type) bool {
	switch ty {
	case cert.Genesis, cert.SignerSet:
		return true
	case cert.Participation, cert.Payees, cert.RelayerStatus, cert.Decision:
		return t == cert.TargetRewards
	}
	return false
}

// stringParams are n string arguments.
func stringParams(r credits.ContractTx, n int) ([]string, bool) {
	if len(r.Params) != n {
		return nil, false
	}
	out := make([]string, n)
	for i, p := range r.Params {
		if p == nil || p.VString == nil {
			return nil, false
		}
		out[i] = *p.VString
	}
	return out, true
}

// integer is an argument Java takes for a long.
func integer(p *general.Variant) (int64, bool) {
	switch {
	case p == nil:
	case p.VLong != nil:
		return *p.VLong, true
	case p.VLongBox != nil:
		return *p.VLongBox, true
	case p.VInt != nil:
		return int64(*p.VInt), true
	case p.VIntBox != nil:
		return int64(*p.VIntBox), true
	case p.VShort != nil:
		return int64(*p.VShort), true
	case p.VShortBox != nil:
		return int64(*p.VShortBox), true
	case p.VByte != nil:
		return int64(*p.VByte), true
	case p.VByteBox != nil:
		return int64(*p.VByteBox), true
	}
	return 0, false
}

// mintShape reports that the arguments are of the types of mint and reportMintSigs.
func mintShape(p []*general.Variant) bool {
	if len(p) != 6 || slices.Contains(p, nil) {
		return false
	}
	_, id := integer(p[0])
	return id && p[1].VString != nil && p[2].VBigDecimal != nil && p[3].VBigDecimal != nil && p[4].VString != nil &&
		p[5].VString != nil
}

func certTypeNamed(name string) (cert.Type, bool) {
	for i := range cert.TypeStrings {
		if cert.Type(i).Name() == name {
			return cert.Type(i), true
		}
	}
	return 0, false
}

// mintArgsOf reads the arguments of mint and reportMintSigs, of the types of mintShape; nil if the id or the signatures
// are not what a successful call can have.
func mintArgsOf(r credits.ContractTx) *rwMintArgs {
	p := r.Params
	id, _ := integer(p[0])
	sigs, ok := readSigs(*p[5].VString)
	if id < 0 || !ok {
		return nil
	}
	out := &rwMintArgs{ID: uint64(id), Sigs: sigs}
	out.value(p)
	return out
}

// readSigs reads sigs as Cert.signers does: at most 64 of "0x" and 130 lowercase hex digits, end to end.
func readSigs(text string) ([][]byte, bool) {
	if len(text) == 0 || len(text) > rwMaxWallets*rwSigText || len(text)%rwSigText != 0 {
		return nil, false
	}
	out := make([][]byte, 0, len(text)/rwSigText)
	for ; text != ""; text = text[rwSigText:] {
		one := text[:rwSigText]
		b, err := hexutil.Decode(one)
		if err != nil || len(b) != 65 || one != hexutil.Encode(b) {
			return nil, false
		}
		out = append(out, b)
	}
	return out, true
}

// value takes the values sent, when they are in a form this relayer reads.
func (a *rwMintArgs) value(p []*general.Variant) {
	if len(*p[1].VString) > rwMaxBase58 || len(*p[4].VString) > rwMaxTxHex {
		return
	}
	to, err := base58.Decode(*p[1].VString)
	amount, ok1 := decimalUnits(*p[2].VBigDecimal, rwMaxDeposit, true)
	price, ok2 := decimalUnits(*p[3].VBigDecimal, rwMaxPrice, false)
	tx, err2 := hexutil.Decode(*p[4].VString)
	if err != nil || len(to) != 32 || !ok1 || !ok2 || err2 != nil || len(tx) != 32 {
		return
	}
	a.Valued, a.To, a.Tx, a.Amount, a.Price = true, [32]byte(to), [32]byte(tx), amount, price
}

// relayedFact is the certificate a relay carried; ok is false for another call.
func relayedFact(c rwCall) (cert.Fact, bool) {
	ty, ok := certTypeNamed(c.Type)
	if c.Method != rwRelayCall || !ok {
		return cert.Fact{}, false
	}
	f, err := cert.Parse(ty, c.Fields, c.Payload)
	return f, err == nil
}

// mintFactOf is the Mint certificate of mint and reportMintSigs.
func mintFactOf(a *rwMintArgs) (cert.Fact, bool) {
	if a == nil || !a.Valued {
		return cert.Fact{}, false
	}
	f, err := cert.NewMint(a.ID, a.To, units.CsUSDC(a.Amount), units.Price(a.Price), a.Tx)
	return f, err == nil
}

// rwAnswer is what Mint answered a call with: nothing read, "applied" to a mint, or to a report how many members it
// added to the record.
type rwAnswer uint8

const (
	rwNoAnswer rwAnswer = iota
	rwApplied
	rwJoinedNone // rwJoinedNone + n: a report that added n members
)

// answerOf reads a return value: "applied", "mismatch" (nobody added) or "ok <joined> <marks>" (mint/Outer.java).
func answerOf(text string) rwAnswer {
	switch text {
	case "applied":
		return rwApplied
	case "mismatch":
		return rwJoinedNone
	}
	rest, ok := strings.CutPrefix(text, "ok ")
	joined, marks, two := strings.Cut(rest, " ")
	n, err := strconv.ParseUint(joined, 10, 8)
	_, err2 := strconv.ParseUint(marks, 10, 8)
	if !ok || !two || err != nil || err2 != nil || n > rwMaxWallets {
		return rwNoAnswer
	}
	return rwJoinedNone + rwAnswer(n)
}

// joined is the number of members a report added; ok is false for another answer.
func (a rwAnswer) joined() (int, bool) { return int(a) - int(rwJoinedNone), a >= rwJoinedNone }
