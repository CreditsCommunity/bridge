package loops

import "testing"

// The end of a pause by approvals is sure only when it holds under every set Token may have counted them against.
func TestPauseEndOverSetChangesAndForgottenSets(t *testing.T) {
	t.Parallel()
	w := func(ids ...byte) (out [][32]byte) {
		for _, i := range ids {
			out = append(out, [32]byte{i})
		}
		return out
	}
	const hour = setLagMs
	two := []pauseSet{{Nonce: 0, AtMs: hour, Wallets: w(1, 2, 3)}, {Nonce: 1, AtMs: 10 * hour, Wallets: w(4, 5, 6)}}
	forgotten := []pauseSet{two[0], {Nonce: 1}}
	for name, x := range map[string]struct {
		sets          []pauseSet
		approvers     [][32]byte
		at            int64
		surely, maybe bool
	}{
		"the set of the time":           {two, w(1, 2, 3), 5 * hour, true, true},
		"too few":                       {two, w(1), 5 * hour, false, false},
		"just after a change":           {two, w(1, 2, 3), 10*hour + 1, false, true},
		"long after it":                 {two, w(1, 2, 3), 12 * hour, false, false},
		"a later set forgotten":         {forgotten, w(1, 2, 3), 5 * hour, false, true},
		"only forgotten sets":           {[]pauseSet{{Nonce: 0}}, w(1, 2, 3), 5 * hour, false, true},
		"kept after the forgotten ones": {[]pauseSet{{Nonce: 0}, two[1]}, w(4, 5, 6), 12 * hour, true, true},
	} {
		st := &tokenPauses{Sets: x.sets}
		if surely, maybe := st.approved(x.approvers, x.at); surely != x.surely || maybe != x.maybe {
			t.Error(name, surely, maybe)
		}
	}
}
