package contracts

import "testing"

func TestParseStates(t *testing.T) {
	// the answers of the real contracts (testdata)
	m, err := ParseMintState("3|1|1715818602000|5|-1|1|1699999200000")
	if err != nil || !m.Blocked || m.BlockDepositLimit != nil {
		t.Fatal(m, err)
	}
	m, err = ParseMintState("3|1|1715818602000|5|7|0|1699999200000")
	if err != nil || m.BlockDepositLimit == nil || *m.BlockDepositLimit != 7 {
		t.Fatal(m, err)
	}
	if m, err = ParseMintState("0|0|0|-1|-1|0|-1"); err != nil || m.Blocked {
		t.Fatal(m, err)
	}
	r, err := ParseRegistryState(`{"state":3,"blocked":false,"statusSeq":10,"setNonce":0,"relayers":5,"active":5,"signerKeys":5}`)
	if err != nil || r != "Normal" {
		t.Fatal(r, err)
	}
	for _, bad := range []string{"", "{}", `{"state":9}`, "3|0"} {
		if _, err := ParseRegistryState(bad); err == nil {
			t.Error(bad)
		}
		if _, err := ParseMintState(bad); err == nil {
			t.Error(bad)
		}
	}
}
