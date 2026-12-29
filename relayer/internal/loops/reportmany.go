package loops

import (
	"context"
	"errors"
	"fmt"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// reportsPerCall is the most ids of one reportMany (spec 7.10 "Signatures sent").
const reportsPerCall = 16

// sendReports sends the witness reports of list, up to reportsPerCall ids a call and one call at a time: one alone
// goes with reportMintSigs. then has the answer of each, the word of its line, or the error of its call. A call of
// several that Mint refuses as a whole is sent again one report at a time, so that a bad one holds back no other.
func (e *Env) sendReports(ctx context.Context, list []cert.Signed, then func(i int, answer string, err error)) {
	one := func(i int) {
		answer, err := e.Ten.Mint.ReportMintSigs(ctx, list[i].Fact, list[i].Sigs)
		then(i, answer, err)
	}
	for from := 0; from < len(list); from += reportsPerCall {
		to := min(from+reportsPerCall, len(list))
		if to-from == 1 {
			one(from)
			continue
		}
		answers, err := e.Ten.Mint.ReportMany(ctx, list[from:to])
		for i := from; i < to; i++ {
			switch {
			case errors.Is(err, contracts.ErrRefused):
				one(i)
			case err != nil:
				then(i, "", err)
			default:
				// as reportMintSigs answers: "ok <joined> <orphans>", which contracts.TookEffect reads
				a := answers[i-from]
				if a.Word == "ok" {
					a.Word = fmt.Sprintf("ok %d %d", a.Joined, a.Orphans)
				}
				then(i, a.Word, nil)
			}
		}
	}
}
