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
	want := []string{"genesis", "deposit-and-conversion", "a-withdrawal-to-claim", "orders-in-the-book", "live"}
	if !slices.Equal(names, want) {
		t.Fatalf("%v", names)
	}
}
