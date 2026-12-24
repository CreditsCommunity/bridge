package scenarios

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// A contract that does not take a type answers getCertDone with "state: type": only the type's targets are asked, and
// what one of them answers in error stays an error.
func TestAppliedAsksTheTargetsOfEachCertificate(t *testing.T) {
	published := map[cert.Type]map[string]cert.Fact{
		cert.Mint:           {"7": {Type: cert.Mint}},
		cert.ExchangeCredit: {"3": {Type: cert.ExchangeCredit}},
		cert.Participation: {"1:8": {Type: cert.Participation,
			Fields: []string{"1", strconv.Itoa(int(cert.TargetTally))}}},
		cert.Decision: {"0": {Type: cert.Decision, Fields: []string{"0", "1"}, Payload: "minWithdrawal|2"}},
	}
	var failing error
	done := func(_ context.Context, target cert.Target, ty cert.Type, key string) (string, error) {
		if !slices.Contains(cert.Targets(published[ty][key]), target) {
			return "", errors.New(`getCertDone answered "state: type"`)
		}
		return "applied", failing
	}
	n, err := appliedOf(context.Background(), published, done)
	if err != nil {
		t.Fatal(err)
	}
	for ty := range published {
		if n[ty] != 1 {
			t.Errorf("%s: %d applied", ty.Name(), n[ty])
		}
	}
	failing = errors.New(`getCertDone answered "state: genesis"`)
	if _, err := appliedOf(context.Background(), published, done); !errors.Is(err, failing) {
		t.Error("an error of a type's own target is not returned:", err)
	}
}

// An entry that waits, or a certificate a later one replaced, is not applied.
func TestOnlyAnAppliedCertificateCounts(t *testing.T) {
	published := map[cert.Type]map[string]cert.Fact{cert.ExchangeCredit: {"3": {Type: cert.ExchangeCredit}}}
	for _, state := range []string{"none", "pending", "late", "received", "stale"} {
		n, err := appliedOf(context.Background(), published,
			func(context.Context, cert.Target, cert.Type, string) (string, error) { return state, nil })
		if err != nil || n[cert.ExchangeCredit] != 0 {
			t.Errorf("%s counted as applied: %d %v", state, n[cert.ExchangeCredit], err)
		}
	}
}

// What a contract was seen to have applied stays applied for the suite, also when the contract forgets it: Bonds answers
// none for a BondClear once the bond is withdrawn.
func TestAppliedOnceSeenStays(t *testing.T) {
	published := map[cert.Type]map[string]cert.Fact{cert.BondClear: {"w:1": {Type: cert.BondClear}}}
	state, seen := "none", map[string]bool{}
	done := remembered(seen, func(context.Context, cert.Target, cert.Type, string) (string, error) { return state, nil })
	for i, want := range []struct {
		state string
		n     int
	}{{"none", 0}, {"applied", 1}, {"none", 1}} {
		state = want.state
		if n, err := appliedOf(context.Background(), published, done); err != nil || n[cert.BondClear] != want.n {
			t.Errorf("reading %d: %d applied, want %d: %v", i, n[cert.BondClear], want.n, err)
		}
	}
}

// Rewards answers applied for an epoch's Participation and Payees only while the epoch is open, and late after: the
// epoch suite sees them before the close. Late on its own is not applied: a certificate that came too late gives it too.
func TestEpochIsSeenBeforeItCloses(t *testing.T) {
	published := map[cert.Type]map[string]cert.Fact{
		cert.Participation: {"1:6": {Type: cert.Participation,
			Fields: []string{"1", strconv.Itoa(int(cert.TargetTally))}}},
		cert.Payees: {"1:w": {Type: cert.Payees}},
	}
	closed := false
	rewards := func(context.Context, cert.Target, cert.Type, string) (string, error) {
		if closed {
			return "late", nil
		}
		return "applied", nil
	}
	done := remembered(map[string]bool{}, rewards)
	err := seeOpen(func(ty cert.Type) error {
		_, err := appliedOf(context.Background(), map[cert.Type]map[string]cert.Fact{ty: published[ty]}, done)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	closed = true
	for name, want := range map[string]struct {
		done certDone
		n    int
	}{"seen while open": {done, 1}, "never seen": {remembered(map[string]bool{}, rewards), 0}} {
		n, err := appliedOf(context.Background(), published, want.done)
		if err != nil || n[cert.Participation] != want.n || n[cert.Payees] != want.n {
			t.Errorf("%s: %v applied, want %d of each: %v", name, n, want.n, err)
		}
	}
}
