package links

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// What is always said with the links.
const (
	NotProof = "A link is not proof: ask the applicant."
	OneHop   = "One hop only: CS that went through another wallet before reaching a donor is not seen."
)

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func date(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02") }

// count is all the links, and those of them through a wallet that pays many: that is a remark, never a reason to leave
// a link out, since anybody can pay many wallets on purpose.
func (r Report) count() (n, many int) {
	for _, l := range r.Links {
		if l.ManyWallets {
			many++
		}
	}
	return len(r.Links), many
}

// Summary is one line.
func (r Report) Summary() string {
	n, many := r.count()
	var s string
	switch {
	case n > 0:
		s = fmt.Sprintf("possible links: %d", n)
	case len(r.Gaps) > 0:
		s = "links not checked"
	case r.Donors == 0:
		return "no counted delegations to check for links"
	default:
		s = "no possible link found (one hop)"
	}
	if many > 0 {
		s += fmt.Sprintf(", %d through a wallet that sends to many", many)
	}
	if len(r.Gaps) > 0 {
		s += ": history not all read"
	}
	return s
}

// Lines is the whole report, for a person.
func (r Report) Lines() []string {
	head := "links of " + r.Wallet
	if r.Relayer != 0 {
		head = fmt.Sprintf("links of relayer %d, %s", r.Relayer, r.Wallet)
	}
	out := append([]string{head}, r.Notes...)
	out = append(out, fmt.Sprintf("counted one-year delegations: %s CS of %d wallets", r.Total, r.Donors), r.Summary())
	for _, l := range r.Links {
		share := fmt.Sprintf("%d.%02d %%", l.ShareBps/100, l.ShareBps%100)
		when := date(l.FirstMs)
		if l.LastMs != l.FirstMs {
			when += " to " + date(l.LastMs)
		}
		donors := strings.Join(l.Wallets, ", ")
		var head, detail string
		switch {
		case l.Kind == Direct:
			head = "possible link, direct: " + l.Source + " is the applicant's node or csReturn wallet"
			detail = "  donors: " + donors
		case l.Kind == Common:
			head = "possible link, common source: " + l.Source
			detail = "  donors: " + donors
		default:
			head = fmt.Sprintf("possible link, across relayers: %s %s relayer %d", l.Source, l.How, l.Relayer)
			detail = "  donors concerned here: " + donors
		}
		out = append(out, head, detail,
			fmt.Sprintf("  %s CS, %s, %s of the counted delegations concerned", l.CS, when, share))
		if l.Contract {
			out = append(out, "  this wallet is a contract")
		}
		if l.ManyWallets {
			out = append(out, "  this wallet sends to many wallets (an exchange or a service would, and so can anybody on purpose)")
		}
		if l.ManyUnread {
			out = append(out, "  whether this wallet sends to many wallets could not be told")
		}
	}
	for _, g := range r.Gaps {
		what := g.Why
		switch {
		case g.BackToMs != 0:
			what = "history read back to " + date(g.BackToMs) + " only: " + g.Why
		case g.Wallet != "":
			what = "not checked: " + g.Why
		}
		if g.Wallet != "" {
			what = g.Wallet + ": " + what
		}
		out = append(out, what)
	}
	return append(out, OneHop, NotProof)
}
