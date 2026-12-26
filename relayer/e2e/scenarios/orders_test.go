package scenarios

import (
	"strconv"
	"strings"
	"testing"
)

// Each milestone of a mint order on each relayer, in seconds from the start: when its mint is deep by the node's head
// (block seq+10), when the verdict's head says so, when the relayer signed, saw T signatures, sent it, and when it was
// applied on the chain.
func TestTheTimeLineOfEveryMintOrder(t *testing.T) {
	itoa := strconv.Itoa
	ev := func(at, name, id string, n int) string {
		return `{"time":"1970-01-01T00:00:` + at + `Z","msg":"meter","kind":"event","name":"` + name + `","id":"` + id +
			`","at":` + itoa(n) + "}\n"
	}
	r1 := ev("03", "verdict", "", 109) + ev("14", "verdict", "", 110) + ev("19", "verdict", "", 130) +
		ev("20.5", "signed", "4", 100) + ev("22", "quorum", "4", 100) + ev("24", "sent", "4", 100) +
		ev("40", "sent", "4", 100) + "not json\n"
	r2 := ev("15", "verdict", "", 112) + ev("21", "signed", "4", 100)
	blocks := func(seq int64) (int64, error) { return 10_000 + (seq-100)*1000, nil }
	lines, err := orderLines([][]byte{[]byte(r1), []byte(r2)}, 2000, map[string]mintOrder{"4": {mint: 100, applied: 27_000},
		"5": {mint: 101}}, blocks)
	if err != nil {
		t.Fatal(err)
	}
	want := []orderLine{
		{Relayer: 1, ID: "4", Block: 100, DeepNode: 18, DeepVerdict: 12, Signed: 18.5, Quorum: 20, Sent: 22, Applied: 25},
		{Relayer: 2, ID: "4", Block: 100, DeepNode: 18, DeepVerdict: 13, Signed: 19, Quorum: -1, Sent: -1, Applied: 25},
		{Relayer: 1, ID: "5", Block: 101, DeepNode: 19, DeepVerdict: 17, Signed: -1, Quorum: -1, Sent: -1, Applied: -1},
		{Relayer: 2, ID: "5", Block: 101, DeepNode: 19, DeepVerdict: 13, Signed: -1, Quorum: -1, Sent: -1, Applied: -1},
	}
	if len(lines) != len(want) {
		t.Fatalf("%+v", lines)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Errorf("%+v, want %+v", lines[i], want[i])
		}
	}
	text := orderTable(lines)
	for _, s := range []string{"r1", "r2", "deep(node)", "deep(verdict)", "signed", "T sigs", "sent", "applied"} {
		if !strings.Contains(text, s) {
			t.Errorf("no %q in\n%s", s, text)
		}
	}
}
