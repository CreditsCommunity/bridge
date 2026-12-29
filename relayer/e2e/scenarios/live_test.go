package scenarios

import (
	"slices"
	"testing"
)

func TestNetworkLiveSuite(t *testing.T) {
	list, err := Suite("network-live", nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range list {
		names = append(names, s.Name)
	}
	want := []string{"genesis", "deposit-and-conversion", "a-withdrawal-to-claim", "an-empty-book", "live"}
	if !slices.Equal(names, want) {
		t.Fatalf("%v", names)
	}
}

// The withdrawal left to be claimed pays an address nobody has the key of: claim must work all the same.
func TestLiveRecipient(t *testing.T) {
	if liveRecipient != "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed" {
		t.Fatal(liveRecipient)
	}
}
