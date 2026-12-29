package contracts

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// RelayCall is the method and arguments with which Relay sends s, for a replay that runs a refused one again.
func RelayCall(s cert.Signed) (string, []*general.Variant, error) {
	sigs, err := sigsText(s.Sigs)
	if err != nil {
		return "", nil, err
	}
	return "relay", []*general.Variant{credits.VString(s.Fact.Type.Name()), credits.VString(s.Fact.FieldsText()),
		credits.VString(s.Fact.Payload), credits.VString(sigs)}, nil
}

// ---- several certificates in one call (spec 5.4) ---------------------------------------------------------------------

const (
	mRelayMany  = "relayMany"
	mMintMany   = "mintMany"
	mReportMany = "reportMany"

	// the bounds of one call (Cert.many): entries, characters of the text, signatures of all the entries
	maxEntries   = 16
	maxBatchText = 20_480
)

// EntryAnswer is the line of a batch call for one of its entries: applied, done, order, limit, blocked, signature,
// later, state, ok or mismatch. Joined and Orphans are those of reportMany's ok. The truth about a key is CertDone,
// never this answer.
type EntryAnswer struct {
	Word            string
	Joined, Orphans int
}

// BatchEntries is the entries text of a batch call of certificates of type t: one line FieldsText()#sigs an entry,
// the signatures written as Relay writes them (each entry's sorted by signer). What the contract would refuse for the
// form of the whole call is refused here.
func BatchEntries(t cert.Type, list []cert.Signed) (string, error) {
	if len(list) < 1 || len(list) > maxEntries {
		return "", fmt.Errorf("contracts: %d entries, 1 to %d", len(list), maxEntries)
	}
	lines, total := make([]string, len(list)), 0
	for i, s := range list {
		if s.Fact.Type != t || s.Fact.Payload != "" {
			return "", fmt.Errorf("contracts: entry %d is not a %s", i, t.Name())
		}
		if _, err := cert.Parse(t, s.Fact.FieldsText(), ""); err != nil {
			return "", err
		}
		sigs, err := sigsText(s.Sigs)
		if err != nil {
			return "", err
		}
		total += len(s.Sigs)
		lines[i] = s.Fact.FieldsText() + "#" + sigs
	}
	text := strings.Join(lines, "\n")
	if total > maxSigners || len(text) > maxBatchText {
		return "", fmt.Errorf("contracts: a batch of %d signatures and %d characters", total, len(text))
	}
	return text, nil
}

// entryWords are the words a method of a contract answers, without reportMany's "ok <joined> <orphans>".
func entryWords(target cert.Target, method string) []string {
	switch {
	case method == mMintMany:
		return []string{"applied", "done", "limit", "blocked", "signature"}
	case method == mReportMany:
		return []string{"done", "state", "signature", "mismatch"}
	case target == cert.TargetToken:
		return []string{"applied", "done", "limit", "signature"}
	case target == cert.TargetCustody:
		return []string{"applied", "done", "order", "signature"}
	case target == cert.TargetExchange:
		return []string{"applied", "done", "limit", "signature", "later"}
	}
	return nil
}

// ParseEntryAnswers reads the answer of a batch call of n entries: n lines of known words.
func ParseEntryAnswers(target cert.Target, method, answer string, n int) ([]EntryAnswer, error) {
	l, err := lines(answer, maxEntries)
	if err != nil {
		return nil, err
	}
	if len(l) != n {
		return nil, badAnswer("%s of %d entries answered %d", method, n, len(l))
	}
	words := entryWords(target, method)
	out := make([]EntryAnswer, n)
	for i, s := range l {
		switch {
		case slices.Contains(words, s):
			out[i] = EntryAnswer{Word: s}
		case method == mReportMany && reportAnswer(s):
			f := strings.Fields(s)
			j, _ := decimal(f[1])
			o, _ := decimal(f[2])
			out[i] = EntryAnswer{Word: "ok", Joined: int(j), Orphans: int(o)}
		default:
			return nil, badAnswer("%s answered %q", method, clip(s))
		}
	}
	return out, nil
}

// batch sends one batch call of n entries and reads its lines.
func (c *conn) batch(ctx context.Context, method string, n int, params ...*general.Variant) ([]EntryAnswer, error) {
	s, err := c.sendString(ctx, method, params...)
	if err != nil {
		return nil, err
	}
	out, err := ParseEntryAnswers(c.target, method, s, n)
	if err != nil {
		return nil, unreadable(err)
	}
	return out, nil
}

// relayMany is RelayMany of Token, Custody and Exchange.
func (c *conn) relayMany(ctx context.Context, t cert.Type, list []cert.Signed) ([]EntryAnswer, error) {
	text, err := BatchEntries(t, list)
	if err != nil {
		return nil, err
	}
	return c.batch(ctx, mRelayMany, len(list), credits.VString(t.Name()), credits.VString(text))
}

// mintBatch is MintMany and ReportMany of Mint.
func (c *conn) mintBatch(ctx context.Context, method string, list []cert.Signed) ([]EntryAnswer, error) {
	text, err := BatchEntries(cert.Mint, list)
	if err != nil {
		return nil, err
	}
	return c.batch(ctx, method, len(list), credits.VString(text))
}
