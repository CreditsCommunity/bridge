package contracts

import (
	"errors"
	"strings"
	"testing"
)

// getApplied of Token and Exchange: one line an id, its record hash or "-".
func TestAppliedGetter(t *testing.T) {
	h, n := newStub(t)
	word := "0x" + strings.Repeat("ab", 32)
	held := AppliedHash{Held: true}
	for i := range held.Hash {
		held.Hash[i] = 0xab
	}
	for name, get := range map[string]func(uint64, int) ([]AppliedHash, error){
		"token": func(id uint64, c int) ([]AppliedHash, error) {
			return NewToken(n, signer, address0, maxFee()).Applied(ctx, id, c)
		},
		"exchange": func(id uint64, c int) ([]AppliedHash, error) {
			return NewExchange(n, signer, address0, maxFee()).Applied(ctx, id, c)
		},
	} {
		answerGetter(h, "-\n"+word+"\n-")
		got, err := get(7, 3)
		if err != nil || len(got) != 3 || got[0] != (AppliedHash{}) || got[1] != held || got[2] != (AppliedHash{}) {
			t.Fatal(name, got, err)
		}
		calls := h.readCalls()
		c := calls[len(calls)-1].SmartContract
		if c.Method != "getApplied" || *c.Params[0].VLong != 7 || *c.Params[1].VInt != 3 {
			t.Fatal(name, c.Method, c.Params)
		}
		answerGetter(h, strings.TrimSuffix(strings.Repeat("-\n", 256), "\n"))
		if got, err := get(0, 256); err != nil || len(got) != 256 {
			t.Fatal(name, len(got), err)
		}
		for _, bad := range []string{"", "-", "-\n-\n-\n-", "-\n\n-", "-\n0xab\n-", "-\n" + strings.ToUpper(word) + "\n-"} {
			answerGetter(h, bad)
			if _, err := get(0, 3); !errors.Is(err, ErrAnswer) {
				t.Fatal(name, bad, err)
			}
		}
		for _, c := range []int{0, 257} {
			if _, err := get(0, c); err == nil || errors.Is(err, ErrAnswer) {
				t.Fatal(name, c, err)
			}
		}
	}
}
