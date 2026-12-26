package contracts

// The certificates a call of a contract's history carried (spec 5.4, 7.10). A relayer's readers of the history take
// them from here alone: a batch they did not know would be a mint, an order or a signature they miss.

import (
	"strconv"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// CallEntry is one certificate of a call of relay, mint, reportMintSigs, relayMany, mintMany or reportMany.
type CallEntry struct {
	Type cert.Type
	// ID is the first field of the certificate, which is the whole key of the types that are batched.
	ID string
	// Fields is the certificate's fields text, "" for mint and reportMintSigs, which take the values one by one.
	Fields, Sigs string
	// Report is an entry of reportMintSigs or reportMany: signatures on a mint already made.
	Report bool
	// Answer is what the contract answered for this entry, "" when that was not read.
	Answer string
}

// CallEntries are the certificates that call r of contract target carried, with the lines of answer, what the call
// returned ("" when not read). nil for any other method, and for arguments of another shape. A batch whose answer has
// not one line for each entry has no answers.
func CallEntries(target cert.Target, r credits.ContractTx, answer string) []CallEntry {
	if r.Kind != credits.KindCall {
		return nil
	}
	text := func(i int) (string, bool) {
		if i >= len(r.Params) || r.Params[i] == nil || r.Params[i].VString == nil {
			return "", false
		}
		return *r.Params[i].VString, true
	}
	switch {
	case r.Method == "relay":
		name, ok1 := text(0)
		fields, ok2 := text(1)
		ty, known := typeByName(name)
		if !ok1 || !ok2 || !known {
			return nil
		}
		sigs, _ := text(3)
		id, _, _ := strings.Cut(fields, "|")
		return []CallEntry{{Type: ty, ID: id, Fields: fields, Sigs: sigs, Answer: answer}}
	case (r.Method == mMint || r.Method == mReportMintSigs) && target == cert.TargetMint:
		if len(r.Params) == 0 {
			return nil
		}
		id, ok := longText(r.Params[0])
		if !ok {
			return nil
		}
		sigs, _ := text(5)
		return []CallEntry{{Type: cert.Mint, ID: id, Sigs: sigs, Report: r.Method == mReportMintSigs, Answer: answer}}
	case r.Method == mRelayMany:
		name, ok1 := text(0)
		entries, ok2 := text(1)
		ty, known := typeByName(name)
		if !ok1 || !ok2 || !known {
			return nil
		}
		return batchEntries(ty, entries, false, answer)
	case (r.Method == mMintMany || r.Method == mReportMany) && target == cert.TargetMint:
		entries, ok := text(0)
		if !ok {
			return nil
		}
		return batchEntries(cert.Mint, entries, r.Method == mReportMany, answer)
	}
	return nil
}

func batchEntries(ty cert.Type, text string, report bool, answer string) []CallEntry {
	// the contract counts the length of its text in characters, and skips entries it does not check: only the number
	// of entries is held here, as what a successful call carried is to be read
	if strings.Count(text, "\n") >= maxEntries {
		return nil
	}
	lines, answers := strings.Split(text, "\n"), strings.Split(answer, "\n")
	out := make([]CallEntry, len(lines))
	for i, line := range lines {
		fields, sigs, _ := strings.Cut(line, "#")
		id, _, _ := strings.Cut(fields, "|")
		out[i] = CallEntry{Type: ty, ID: id, Fields: fields, Sigs: sigs, Report: report}
		if answer != "" && len(answers) == len(lines) {
			out[i].Answer = answers[i]
		}
	}
	return out
}

// TookEffect reports that answer, a batch call's line for an entry, says the entry changed something: a certificate
// applied, or a report recorded.
func TookEffect(report bool, answer string) bool {
	if report {
		return answer == "mismatch" || strings.HasPrefix(answer, "ok ")
	}
	return answer == "applied"
}

// AppliedEntries are those of CallEntries that took effect: of a successful single call its one, of a successful batch
// the entries answered applied, and of a report's those recorded (ok, mismatch). A failed call has none.
func AppliedEntries(target cert.Target, r credits.ContractTx, answer string) (out []CallEntry) {
	if !r.Succeeded() {
		return nil
	}
	batch := r.Method == mRelayMany || r.Method == mMintMany || r.Method == mReportMany
	for _, e := range CallEntries(target, r, answer) {
		if !batch || TookEffect(e.Report, e.Answer) {
			out = append(out, e)
		}
	}
	return out
}

func typeByName(name string) (cert.Type, bool) {
	for i := range cert.TypeStrings {
		if cert.Type(i).Name() == name {
			return cert.Type(i), true
		}
	}
	return 0, false
}

// longText is the decimal text of an argument Java takes for a long.
func longText(p *general.Variant) (string, bool) {
	var v int64
	switch {
	case p == nil:
		return "", false
	case p.VLong != nil:
		v = *p.VLong
	case p.VLongBox != nil:
		v = *p.VLongBox
	case p.VInt != nil:
		v = int64(*p.VInt)
	case p.VIntBox != nil:
		v = int64(*p.VIntBox)
	default:
		return "", false
	}
	return strconv.FormatInt(v, 10), v >= 0
}
