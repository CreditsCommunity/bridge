package loops

// The rows of a contract's history are what anyone sent it: a parameter may be a NaN, a map, or very large, and the
// method name anything. Nothing of a row is kept as it came: each call is read at first sight into an rwCall, which
// holds only what the replay uses, of the exact shape and bounded. A call of another shape keeps its id, kind and time.

import (
	"crypto/sha256"
	"strings"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// The methods the replay knows.
const (
	rwOtherCall uint8 = iota
	rwRelayCall
	rwCloseAccountingCall
	rwMintMethod
	rwReportMethod
)

// The bounds of what is kept of a call: above the largest a contract accepts.
const (
	rwMaxType    = 32
	rwMaxFields  = 2 << 10
	rwMaxPayload = 16 << 10
	rwMaxAmount  = 40
	rwMaxBase58  = 44
	rwMaxTxHex   = 66
	rwSigHex     = 132
	// rwMaxOpen bounds the calls kept while their state row is not read.
	rwMaxOpen = 256
)

// rwMintArgs are the parameters of mint and reportMintSigs.
type rwMintArgs struct {
	ID            uint64
	To, Tx        [32]byte
	Amount, Price int64
	Sigs          [][]byte
}

// rwCall is one call of a history.
type rwCall struct {
	ID, StateTx credits.TxID
	TimeMs      int64
	State       credits.TxState
	Method      uint8
	// Type, Fields and Payload of a relay that parses as a certificate.
	Type, Fields, Payload string      `json:",omitempty"`
	Epoch                 uint64      `json:",omitempty"` // of closeAccounting
	Args                  *rwMintArgs `json:",omitempty"`
}

// rwAnchor names the last row read; the method only by its hash.
type rwAnchor struct {
	ID, StartTx credits.TxID
	Kind        credits.TxKind
	Method      [32]byte
	Source      [32]byte
}

// rwPlace is a row and where it was last seen, from the newest; Missed counts the reads in a row that did not show it
// where the history should.
type rwPlace struct {
	Row    rwAnchor
	Offset int64
	Missed int
}

func anchorOf(r credits.ContractTx) rwAnchor {
	return rwAnchor{ID: r.ID, StartTx: r.StartTx, Kind: r.Kind, Method: sha256.Sum256([]byte(r.Method)), Source: r.Source}
}

// parseCall reads a call row. The node's own word on its outcome is not taken: it waits for the state row.
func parseCall(r credits.ContractTx) rwCall {
	c := rwCall{ID: r.ID, TimeMs: r.TimeMs, State: credits.StatePending}
	switch r.Method {
	case "relay":
		c.Method = rwRelayCall
		if a, ok := stringParams(r, rwMaxType, rwMaxFields, rwMaxPayload, -1); ok {
			if ty, known := certTypeNamed(a[0]); known {
				if _, err := cert.Parse(ty, a[1], a[2]); err == nil {
					c.Type, c.Fields, c.Payload = ty.Name(), strings.Clone(a[1]), strings.Clone(a[2])
				}
			}
		}
	case "closeAccounting":
		c.Method = rwCloseAccountingCall
		if len(r.Params) == 1 && r.Params[0] != nil && r.Params[0].VLong != nil && *r.Params[0].VLong >= 0 {
			c.Epoch = uint64(*r.Params[0].VLong)
		} else {
			c.Method = rwOtherCall
		}
	case "mint":
		c.Method, c.Args = rwMintMethod, mintArgsOf(r)
	case "reportMintSigs":
		c.Method, c.Args = rwReportMethod, mintArgsOf(r)
	}
	return c
}

// stringParams are string parameters no longer than max; a bound of -1 is for one that must be a string and is not
// read.
func stringParams(r credits.ContractTx, max ...int) ([]string, bool) {
	if len(r.Params) != len(max) {
		return nil, false
	}
	out := make([]string, len(max))
	for i, p := range r.Params {
		if p == nil || p.VString == nil || max[i] >= 0 && len(*p.VString) > max[i] {
			return nil, false
		}
		if max[i] >= 0 {
			out[i] = *p.VString
		}
	}
	return out, true
}

func certTypeNamed(name string) (cert.Type, bool) {
	for i := range cert.TypeStrings {
		if cert.Type(i).Name() == name {
			return cert.Type(i), true
		}
	}
	return 0, false
}

// mintArgsOf reads the six parameters of mint and reportMintSigs; nil for another shape.
func mintArgsOf(r credits.ContractTx) *rwMintArgs {
	p := r.Params
	if len(p) != 6 || p[0] == nil || p[1] == nil || p[2] == nil || p[3] == nil || p[4] == nil || p[5] == nil ||
		p[0].VLong == nil || *p[0].VLong < 0 || p[1].VString == nil || len(*p[1].VString) > rwMaxBase58 ||
		p[2].VBigDecimal == nil || len(*p[2].VBigDecimal) > rwMaxAmount ||
		p[3].VBigDecimal == nil || len(*p[3].VBigDecimal) > rwMaxAmount ||
		p[4].VString == nil || len(*p[4].VString) > rwMaxTxHex ||
		p[5].VString == nil || len(*p[5].VString) > rwMaxWallets*rwSigHex {
		return nil
	}
	to, err := base58.Decode(*p[1].VString)
	if err != nil || len(to) != 32 {
		return nil
	}
	amount, err := units.ParseCsUSDC(*p[2].VBigDecimal)
	if err != nil {
		return nil
	}
	price, err := units.ParseCsUSDC(*p[3].VBigDecimal)
	if err != nil {
		return nil
	}
	tx, err := hexutil.Decode(*p[4].VString)
	if err != nil || len(tx) != 32 {
		return nil
	}
	out := &rwMintArgs{ID: uint64(*p[0].VLong), To: [32]byte(to), Tx: [32]byte(tx), Amount: int64(amount),
		Price: int64(price)}
	for _, s := range strings.Split(*p[5].VString, "0x")[1:] {
		b, err := hexutil.Decode("0x" + s)
		if err != nil || len(b) != 65 || len(out.Sigs) == rwMaxWallets {
			return nil
		}
		out.Sigs = append(out.Sigs, b)
	}
	if len(out.Sigs) == 0 {
		return nil
	}
	return out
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
	if a == nil {
		return cert.Fact{}, false
	}
	f, err := cert.NewMint(a.ID, a.To, units.CsUSDC(a.Amount), units.Price(a.Price), a.Tx)
	return f, err == nil
}
