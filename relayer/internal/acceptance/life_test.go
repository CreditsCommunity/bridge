//go:build faults && acceptance

// Months of the bridge's life with everything on: deposits, withdrawals and trades every hour, weekly payouts, votes,
// key changes, members that leave, are slashed or join, unfounded pauses, and now and then a fault around a relayer.
// LIFE_DAYS, LIFE_N and LIFE_SEED; two rounds an hour.
package acceptance_test

import (
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

type life struct {
	ledger ledger
	churn  float64 // of the operators' acts: 1 as the seeds had them, less for a quieter life
	*chaos
	loud map[int]int // by relayer: how many times 50 MB its log has passed
	day  int
	made map[string]int64 // when a deposit or a withdrawal was made, ms
	late map[string]bool
	// next is the spare that applies next; joining the one whose application runs, -1 none; gone who left or was slashed.
	next, joining int
	gone          map[int]bool
	voted         map[string]bool
	proposals     []uint64
	keys          map[int]int
	acts          map[string]int
	refusals      map[string]int
	pausedSince   int64
	pausedHours   int
	told          bool
	began         time.Time
}

// try is an operator's command that may be refused: the refusal is counted, not fatal.
func (l *life) try(i int, op control.Op) bool {
	x := l.N[i]
	if !x.up {
		return false
	}
	name := op.Kind + op.ProposalKind
	refuse := func(why any) bool {
		l.refusals[fmt.Sprintf("%s: %.90v", name, why)]++
		return false
	}
	s := l.operator(x)
	p, err := s.Prepare(ctx, op)
	if err != nil {
		return refuse(err)
	}
	var sig []byte
	if len(p.TypedData) > 0 {
		signed, err := signTyped(l.W.Identities[i].Wallet, p.TypedData)
		must(l.t, err)
		sig = signed
	}
	r, err := s.Execute(ctx, p.ID, sig)
	switch {
	case err != nil:
		return refuse(err)
	case r.Refusal != nil:
		return refuse(fmt.Sprintf("%+v", *r.Refusal))
	}
	l.acts[name]++
	return true
}

func (l *life) state(i int) (uint8, contracts.Relayer, bool) {
	all, err := l.W.Registry(0).Relayers(ctx)
	must(l.t, err)
	for _, r := range all {
		if r.NodeWallet == l.W.Identities[i].NodeWallet {
			return r.Status, r, true
		}
	}
	return 0, contracts.Relayer{}, false
}

func (l *life) active() (out []int) {
	for i := range l.N {
		if s, _, ok := l.state(i); ok && s == contracts.RelayerActive {
			out = append(out, i)
		}
	}
	return out
}

// someone is a running active member that is no founder, -1 none.
func (l *life) someone() int {
	var out []int
	for _, i := range l.active() {
		if l.N[i].up && i >= 3 {
			out = append(out, i)
		}
	}
	if len(out) == 0 {
		return -1
	}
	return out[l.rng.Intn(len(out))]
}

func (l *life) back365() {
	for _, id := range l.W.Identities {
		l.W.SetDelegations(id.NodeWallet, []credits.Delegation{
			{From: [32]byte{0: 0xd0, 31: 1}, Sum: 300_000 * cs, ValidUntil: l.W.NowMs()/1000 + 365*86400, FromTime: 1, Coeff: 4},
			{From: [32]byte{0: 0xd0, 31: 2}, Sum: 200_000 * cs, ValidUntil: l.W.NowMs()/1000 + 365*86400, FromTime: 1, Coeff: 4}})
		l.W.SetBalance(id.NodeWallet, 1_000*cs)
	}
}

// sell has people offer CS at the reference price of the day, as a market that follows the band does. Without them the
// buyback finds nothing to buy: the fund grows and the weeks are paid nothing.
func (l *life) sell() {
	m, err := l.W.Exchange(0).Market(ctx)
	must(l.t, err)
	for i := range 3 {
		maker := user(byte(230 + i))
		l.W.SetBalance(maker, 10_000*cs)
		if _, err := l.W.Ask(maker, 1_000*cs, m.Ref); err != nil {
			l.refusals["sell: "+l.W.LastRefusal()]++
		} else {
			l.acts["sold"]++
		}
	}
}

// newDay is what operators and members do on a day.
func (l *life) newDay() {
	r := l.rng
	if os.Getenv("LIFE_SELLERS") != "0" {
		l.sell()
	}
	if l.day%30 == 0 {
		l.back365()
	}
	// a member changes its signing key
	if r.Float64() < 0.1*l.churn {
		if i := l.someone(); i >= 0 && l.keys[i] < 12 && !l.liars[i] {
			key := l.newKey()
			_, rec, _ := l.state(i)
			id := l.W.Identities[i]
			b := bindArgs(l.cluster, id.NodeWallet, id.Wallet.Address(), key, rec.CsReturn, rec.BindNonce, id.Wallet)
			if err := l.W.Registry(i).RotateSigner(ctx, key.Address(), b.WalletSig, [65]byte(b.SignerSig)); err == nil {
				l.look(i)
				l.keys[i]++
				l.switchKey(i, key)
				l.acts["rotated"]++
			} else {
				l.refusals["rotate: "+l.W.LastRefusal()]++
			}
		}
	}
	active := l.active()
	small := l.joining < 0 && l.next < len(l.N)
	switch {
	// one leaves, or is caught with a false signature, while there is a spare for its place
	case l.day > 5 && small && r.Float64() < 0.07*l.churn && len(active) > 4:
		i := l.someone()
		if i < 0 || l.gone[i] {
			break
		}
		if r.Intn(2) == 0 {
			if l.try(i, control.Op{Kind: "leave"}) {
				l.gone[i] = true
			}
			break
		}
		l.falseSignature(i)
	// a spare applies
	case small && len(active) < l.founders:
		if _, err := l.tryApply(l.next, "0.1.0"); err != nil {
			l.refusals["apply: "+l.W.LastRefusal()]++
			break
		}
		l.joining = l.next
		l.next++
		l.acts["applied"]++
	}
	if len(l.proposals) < 2 && r.Float64() < 0.12*l.churn {
		l.propose()
	}
	if r.Float64() < 0.03*l.churn && !l.paused() {
		if i := l.someone(); i >= 0 && l.W.Token(i).PauseCall(credits.Pause(ctx), "look") == nil {
			l.acts["unfounded pause"]++
		}
	}
}

func (l *life) falseSignature(i int) {
	to := l.W.Identities[0].Submitter.Address()
	id := uint64(1_000_000 + l.day)
	claim := eip712.Claim{WithdrawalID: id, To: to, Amount: big.NewInt(1)}
	_, err := l.W.Custody(0).ProveFalseSignature(ctx, contracts.Proof{ID: id, To: to, Amount: 1,
		Sig: l.W.SignClaim(claim, i)[0]})
	if err != nil {
		l.refusals["prove: "+l.W.LastRefusal()]++
		return
	}
	l.gone[i], l.liars[i] = true, true
	l.acts["false signature"]++
}

func (l *life) propose() {
	r := l.rng
	var op control.Op
	switch r.Intn(4) {
	case 0:
		op = control.Op{ProposalKind: "admitVersion", Key: "1." + strconv.Itoa(l.day) + ".0"}
	case 1:
		op = control.Op{ProposalKind: "minDeposit", Value: strconv.Itoa(2 + r.Intn(5))}
	case 2:
		op = control.Op{ProposalKind: "cap", Value: fmt.Sprintf("%d|%d", 25_000+r.Intn(10)*1000, 4_000+r.Intn(10)*100)}
	case 3:
		op = control.Op{ProposalKind: "price", Value: "0.1"}
	}
	op.Kind = "propose"
	i := l.someone()
	if i < 0 || !l.try(i, op) {
		return
	}
	l.proposals = append(l.proposals, l.newest())
}

func (l *life) newest() (id uint64) {
	for i, status := range l.W.Proposals() {
		if status == "open" {
			id = max(id, i)
		}
	}
	return id
}

// vote has every running member vote what is open, and executes what has passed.
func (l *life) vote() {
	var open []uint64
	status := l.W.Proposals()
	for _, id := range l.proposals {
		if status[id] == "" { // executed, failed or expired
			continue
		}
		open = append(open, id)
		for _, i := range l.active() {
			k := fmt.Sprintf("p%d by %d", id, i)
			if !l.voted[k] && status[id] == "open" && l.try(i, control.Op{Kind: "vote-proposal", ID: id, Yes: true}) {
				l.voted[k] = true
			}
		}
		if status[id] != "open" {
			l.try(0, control.Op{Kind: "execute", ID: id})
		}
	}
	l.proposals = open
	if l.joining < 0 {
		return
	}
	s, rec, ok := l.state(l.joining)
	switch {
	case !ok, s == contracts.RelayerRejected:
		l.t.Logf("day %d: application of %d ended: %d", l.day, l.joining, s)
		l.acts["rejected"]++
		l.joining = -1
	case s == contracts.RelayerActive:
		l.acts["joined"]++
		l.joining = -1
	default:
		if _, decided, err := l.W.Tally(0).VoteOutcome(ctx, rec.ID); err != nil || decided {
			return
		}
		for _, i := range l.active() {
			k := fmt.Sprintf("a%d by %d", rec.ID, i)
			if !l.voted[k] && l.try(i, control.Op{Kind: "vote-application", ID: rec.ID, Yes: true}) {
				l.voted[k] = true
			}
		}
	}
}

// overdue fails for a deposit or a withdrawal that waits two days with nothing in its way.
func (l *life) overdue() {
	now := l.W.NowMs()
	if l.stopped() {
		if l.pausedSince == 0 {
			l.pausedSince = now
		}
		if now-l.pausedSince > 3*86_400_000 {
			l.fail("paused for three days from day %d: %+v, vault %v", l.day-3, l.W.PauseState(), l.vaultStopped())
		}
		for k := range l.made { // a pause is a reason: the time counts from its end
			l.made[k] = now
		}
		return
	}
	l.pausedSince = 0
	check := func(k string, done bool) {
		at, known := l.made[k]
		switch {
		case done:
			delete(l.made, k)
			l.late[k] = true
		case !known && !l.late[k]:
			l.made[k] = now
		case known && now-at > 2*86_400_000:
			l.fail("%s not served in two days", k)
		}
	}
	for _, id := range l.deposits {
		if k := "deposit " + strconv.FormatUint(id, 10); !l.late[k] {
			check(k, l.W.Credited(id))
		}
	}
	for _, b := range l.burns {
		if k := "withdrawal " + strconv.FormatUint(b.id, 10); !l.late[k] {
			check(k, l.W.Paid(b.id))
		}
	}
	for _, b := range l.burns {
		if k := "withdrawal " + strconv.FormatUint(b.id, 10); l.made[k] != 0 && now-l.made[k] > 86_400_000 && !l.told {
			l.told = true
			l.whyUnpaid(b.id)
		}
	}
}

// whyUnpaid says what is known of a withdrawal that waits.
func (l *life) whyUnpaid(id uint64) {
	set := l.W.VaultSigners()
	l.t.Logf("  TRACE withdrawal %d waits: the vault has %d signers; paying it answers: %v; last refusal %s", id, len(set), l.pay(id), l.W.LastRefusal())
	for i, x := range l.N {
		if !x.up {
			l.t.Logf("  TRACE relayer %d: down", i)
			continue
		}
		f, published, err := x.pub.GetClaim(id)
		rec, signed, err2 := x.st.SignedWithdrawal(id)
		l.t.Logf("  TRACE relayer %d: published %v (%v) by %s, in the vault's set %v, key now %s; signed %v (%v) %+v; watchdog %v", i,
			published, err, f.Signer, set[common.HexToAddress(f.Signer)], l.W.Identities[i].Signer.Address(), signed, err2, rec, x.r.Verdict())
		n := 0
		for _, s := range strings.Split(x.logs.String(), "\n") {
			if n < 6 && regexp.MustCompile(`\b`+strconv.FormatUint(id, 10)+`\b`).MatchString(s) {
				l.t.Logf("  TRACE    %.500s", s)
				n++
			}
		}
	}

}

func (l *life) sizes() string {
	var m runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m)
	var db, pub int64
	var files int
	for i, x := range l.N[:3] {
		if st, err := os.Stat(filepath.Join(x.dir, "db", "store.db")); err == nil {
			db += st.Size() / 3
		}
		if i == 0 {
			_ = filepath.WalkDir(filepath.Join(x.dir, "pub"), func(_ string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					if s, err := d.Info(); err == nil {
						files++
						pub += s.Size()
					}
				}
				return nil
			})
		}
	}
	logs := 0
	for _, x := range l.N {
		logs += x.logs.size()
	}
	for i, x := range l.N { // each time one has said another 50 MB: what it says
		if total := x.logs.total(); total>>20/50 > l.loud[i] {
			l.loud[i] = total >> 20 / 50
			l.t.Logf("relayer %d has said %d MB\n%s", i, total>>20, x.logs.most(5))
		}
	}
	return fmt.Sprintf("heap %d MB, of it logs %d MB, %d goroutines, store %d KB, %d published files %d KB", m.HeapAlloc>>20,
		logs>>20, runtime.NumGoroutine(), db>>10, files, pub>>10)
}

// prime gives the running relayers the blocks of the hours jumped over. An armed kill may strike in it: such a process
// is started again by the next round.
func (l *life) prime() {
	for i, x := range l.N {
		if !x.up || l.procs[i].dead.Load() {
			continue
		}
		if err := l.W.PrimeStore(x.st, watched); err != nil && !l.procs[i].dead.Load() {
			l.t.Fatal(err)
		}
	}
}

// catchUp is the cycles a real hour has, while a signer set waits. A set may wait for the history of Bonds to be read, 20 pages a
// step, and a reading is dropped when more blocks than the proof depth went by between two cycles (loops.watchScans):
// with two rounds an hour a history longer than a step never is read, and after a day the watchdogs pause.
func (l *life) catchUp() {
	behind := func() bool {
		for _, t := range copies() {
			if l.W.CopyNonce(t) < l.W.CopyNonce(cert.TargetRegistry) {
				return true
			}
		}
		return false
	}
	defer func(was bool) { l.quiet = was }(l.quiet)
	l.quiet = true
	for range 20 {
		if os.Getenv("LIFE_CATCHUP") == "0" || !behind() {
			return
		}
		l.step()
	}
}

// hour is an hour with two rounds in it.
func (l *life) hour() {
	const past = 5 * time.Minute
	now := l.W.Clock.Now()
	l.W.Advance(now.Truncate(time.Hour).Add(time.Hour + past).Sub(now))
	l.prime()
	_ = l.W.ExecuteQueued(16) // as anyone may, for the claims above the vault's daily sum whose day is over
	for range 2 {
		l.step()
		for range 3 {
			l.payOne()
		}
	}
	l.catchUp()
	l.prime()
	l.book()
	if !l.stopped() {
		l.pausedHours = 0
		return
	}
	if l.pausedHours++; l.pausedHours == 1 || l.pausedHours%24 == 0 {
		l.whyPaused()
	}
	l.unpause(true)
}

// withGenesis is how many of the active relayers have the file of the genesis: the others sign no band and nothing of
// the rewards (S2-4).
func (l *life) withGenesis() (n int) {
	for _, i := range l.active() {
		if _, ok, err := l.N[i].pub.GetCert(cert.Genesis, "0"); err == nil && ok {
			n++
		}
	}
	return n
}

// whyPaused says what each relayer's watchdog holds against the end of the pause.
func (l *life) whyPaused() {
	l.t.Logf("  TRACE paused for %d hours, on day %d: token %v, vault %v", l.pausedHours, l.day, l.paused(), l.vaultStopped())
	for i, x := range l.N {
		if !x.up {
			l.t.Logf("  TRACE relayer %d: down", i)
			continue
		}
		var last, waits string
		for _, s := range strings.Split(x.logs.String(), "\n") {
			if strings.Contains(s, "step=Watchdog") || strings.Contains(s, "alarm watchdog") {
				last = s
			}
			if strings.Contains(s, "alarm set-unbound-key") {
				waits = s
			}
		}
		l.t.Logf("  TRACE relayer %d: watchdog ok %v, alarms %v; its last word: %.500s; %.500s", i, x.r.Verdict(), x.r.Alarms(), last, waits)
	}
}

func (l *life) report() {
	l.t.Logf("day %d (%s, set %d of %d, %d with the genesis): %d deposits, %d withdrawals, payouts %d, bands %d; %s", l.day,
		time.Since(l.began).Round(time.Second), l.W.CopyNonce(cert.TargetToken), len(l.active()), l.withGenesis(), len(l.deposits),
		len(l.burns), l.applied(cert.Payout), l.applied(cert.BandDay), l.sizes())
}

// ledger is what became of the pay of the weeks and of the day's band: a line for each week, once Rewards takes nothing
// more of it, and for each day whose band Exchange does not hold in time, with what the relayers said about it.
type ledger struct {
	week, day   int64
	stopped, up map[int64]int // hours stopped, by week and by day
	mark        []int
	said        map[string]int
	lines       []string
	paid, owed  int
	cs          units.CS // paid to the relayers and their delegators
	traced      int
	down        map[int]int
}

var numbers = regexp.MustCompile(`[0-9a-fA-Fx]{6,}|time=[^ ]+ |[0-9]+(\.[0-9]+)?(ms|s) `)

// trace says of each relayer what it holds of the band of day and of the payout of epoch ep.
func (l *life) trace(day int64, ep uint64) {
	// no paid read here: it would be relayer 0's, and change the run
	set, err := l.W.Exchange(0).CopySet(ctx, -1)
	l.t.Logf("  TRACE Exchange's set: %d members, nonce %d (%v)", len(set.Members), set.Nonce, err)
	for _, r := range l.W.Relays(cert.BandDay) {
		if n, _ := strconv.ParseInt(r.Key, 10, 64); n >= day-1 {
			l.t.Logf("  TRACE relay %+v", r)
		}
	}
	for i, x := range l.N {
		if !x.up {
			l.t.Logf("  TRACE relayer %d: down", i)
			continue
		}
		line := fmt.Sprintf("  TRACE relayer %d: watchdog ok %v, watch-only %v", i, x.r.Verdict(), x.alarm(relayer.AlarmWatchOnly))
		cur, err := x.st.Cursor(store.CurBandDay)
		line += fmt.Sprintf(", band cursor %d (%v)", cur, err)
		for _, k := range []struct {
			t   cert.Type
			key string
		}{{cert.BandDay, strconv.FormatInt(day-1, 10)}, {cert.BandDay, strconv.FormatInt(day, 10)}, {cert.Payout, strconv.FormatUint(ep, 10) + ":0"}} {
			rec, ok, err := x.st.Cert(k.t, k.key)
			rel, sent, _ := x.st.RelayState(k.t, k.key, cert.TargetExchange)
			line += fmt.Sprintf("; %s %s signed %v hash %x fields %s relay %v %+v (%v)", k.t.Name(), k.key, ok && rec.Sig != ([65]byte{}),
				rec.Hash[:3], rec.Fields, sent, rel, err)
		}
		l.t.Log(line)
		l.t.Logf("  TRACE relayer %d alarms %v; last lines: %.1500s", i, x.r.Alarms(), x.logs.tail(6))
	}
}

func (l *life) book() {
	b := &l.ledger
	if b.stopped == nil {
		b.stopped, b.up, b.mark, b.said = map[int64]int{}, map[int64]int{}, make([]int, len(l.N)), map[string]int{}
		b.day = l.W.NowMs() / 86_400_000
	}
	now := l.W.NowMs()
	week, day := (now-l.W.T0())/(7*86_400_000), now/86_400_000
	if l.stopped() {
		b.stopped[week]++
		b.up[day]++
	}
	if b.down == nil {
		b.down = map[int]int{}
	}
	for i, x := range l.N {
		if !x.up {
			b.down[i]++
		}
		all := x.logs.String()
		for _, line := range strings.Split(all[min(b.mark[i], len(all)):], "\n") {
			for _, w := range []string{"step=Band", "step=Particip", "step=MintHistory", "step=Payees", "step=Close", "step=Payout",
				"band-", "Participation", "Payout", "BandDay", "closeAccounting"} {
				if strings.Contains(line, w) {
					line = numbers.ReplaceAllString(line, "_ ")
					b.said[fmt.Sprintf("%.260s", line)]++
					break
				}
			}
		}
		b.mark[i] = len(all)
	}
	say := func() {
		keys := make([]string, 0, len(b.said))
		for k := range b.said {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return b.said[keys[i]] > b.said[keys[j]] })
		for _, k := range keys[:min(len(keys), 12)] {
			l.t.Logf("  said %d times: %s", b.said[k], k)
		}
	}
	if day > b.day {
		held := false
		for _, r := range l.W.Relays(cert.BandDay) {
			held = held || r.Outcome == "applied" && r.Key == strconv.FormatInt(b.day, 10)
		}
		if !held {
			l.t.Logf("LEDGER life day %d: no band of day %d, %d of 24 hours stopped, %d active, %d with the genesis", l.day, b.day, b.up[b.day], len(l.active()), l.withGenesis())
			say()
			if b.traced++; l.day > 1 && b.traced <= 5 {
				l.trace(b.day, uint64(max(week-1, 0)))
			}
		}
		b.day, b.said = day, map[string]int{}
	}
	if week > b.week {
		// the week before the one that ended: Rewards took it until now
		if ep := uint64(b.week - 1); b.week > 0 {
			acc, err := l.W.Rewards(0).Accounting(ctx, ep)
			must(l.t, err)
			pot, err := l.W.Exchange(0).Pot(ctx, ep)
			must(l.t, err)
			tok, err := l.W.Token(0).Epoch(ctx)
			must(l.t, err)
			parts := 0
			for _, r := range l.W.Relays(cert.Payout) {
				if r.Outcome == "applied" && strings.HasPrefix(r.Key, strconv.FormatUint(ep, 10)+":") {
					parts++
				}
			}
			sources := []string{}
			for _, r := range l.W.Relays(cert.Participation) {
				if r.Outcome == "applied" && strings.HasPrefix(r.Key, strconv.FormatUint(ep, 10)+":") {
					sources = append(sources, r.Key)
				}
			}
			b.owed++
			b.cs += pot.Paid
			if parts > 0 {
				b.paid++
			}
			line := fmt.Sprintf("LEDGER week %d: parts paid %d, closed %v, eligible %d of %d active, sources %v, pot %s CS paid %s, fund %s; "+
				"stopped %d hours in it, %d in the week after", ep, parts, acc.Closed, acc.Eligible, len(l.active()), sources, pot.Pot, pot.Paid,
				tok.Fund, b.stopped[b.week-1], b.stopped[b.week])
			b.lines = append(b.lines, line)
			l.t.Log(line)
			for _, key := range sources {
				l.t.Logf("  TRACE participation %s (relayer=done/expected): %s", key, l.shares(key))
			}
			l.t.Logf("  TRACE hours down in week %d or the one after, by relayer: %v", ep, b.down)
		}
		b.week, b.down = week, map[int]int{}
	}
}

// shares is what a source reported of each relayer, from the certificate as the relayers hold it.
func (l *life) shares(key string) string {
	for _, x := range l.N {
		if !x.up {
			continue
		}
		rec, ok, err := x.st.Cert(cert.Participation, key)
		if err != nil || !ok || rec.Payload == "" {
			continue
		}
		var out []string
		for _, row := range strings.Split(rec.Payload, ",") {
			p := strings.Split(row, ":")
			for i, id := range l.W.Identities {
				if base58.Encode(id.NodeWallet[:]) == p[0] {
					out = append(out, fmt.Sprintf("%d=%s/%s", i, p[1], p[2]))
				}
			}
		}
		return strings.Join(out, " ")
	}
	return "no relayer holds it"
}

func TestLife(t *testing.T) {
	if os.Getenv("LIFE_DAYS") == "" {
		t.Skip("a stress test: give LIFE_DAYS")
	}
	n, days, seed := int(envInt("LIFE_N", 7)), int(envInt("LIFE_DAYS", 7)), envInt("LIFE_SEED", 1)
	spares := 1 + days/25
	t.Logf("LIFE_SEED=%d LIFE_N=%d LIFE_DAYS=%d, %d spares", seed, n, days, spares)
	h := newChaos(t, seed, options{Options: sim.Options{Relayers: n, Founders: 3, Spares: spares}, runSpares: true,
		genesisByHand: os.Getenv("LIFE_GENESIS") == "1"})
	h.storm = float64(envInt("LIFE_STORM", 10)) / 1000
	l := &life{chaos: h, loud: map[int]int{}, made: map[string]int64{}, late: map[string]bool{}, next: n, joining: -1, gone: map[int]bool{},
		voted: map[string]bool{}, keys: map[int]int{}, acts: map[string]int{}, refusals: map[string]int{},
		began: time.Now()}
	l.churn = float64(envInt("LIFE_CHURN", 100)) / 100
	l.back365()
	l.run(2)
	stop := int(envInt("LIFE_STOP", int64(days))) // the same life, cut short
	for l.day = 1; l.day <= min(days, stop); l.day++ {
		l.newDay()
		for h := range 24 {
			l.hour()
			if h%6 == 0 {
				l.vote()
			}
		}
		l.overdue()
		if l.day%5 == 0 {
			l.report()
		}
		if len(l.broken) > 20 {
			break
		}
	}
	// a day and more with no user and no new fault, for the claims in the vault's queue
	l.quiet = true
	for range 26 {
		l.hour()
	}
	l.settle(300)
	l.report()
	t.Log("acts:", counts(l.acts))
	t.Log("refused:", counts(l.refusals))
	for ty := range cert.TypeStrings {
		t.Logf("%s: %d applied", cert.Type(ty).Name(), l.applied(cert.Type(ty)))
	}
	for _, line := range l.ledger.lines {
		t.Log(line)
	}
	t.Logf("%d of %d weeks paid, %s CS in all", l.ledger.paid, l.ledger.owed, l.ledger.cs)
	if b := l.ledger; b.paid < b.owed {
		l.fail("%d of %d weeks paid", b.paid, b.owed)
	}
	l.finish()
}
