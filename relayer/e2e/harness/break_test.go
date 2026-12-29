package harness

import (
	"slices"
	"testing"
)

func TestRejectRule(t *testing.T) {
	got, err := rejectRule("-I", "127.0.0.1:4321")
	want := []string{"sudo", "-n", "iptables", "-I", "INPUT", "-p", "tcp", "-d", "127.0.0.1", "--dport", "4321",
		"-j", "REJECT", "--reject-with", "tcp-reset"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatal(got, err)
	}
	if _, err := rejectRule("-I", "nowhere"); err == nil {
		t.Fatal("an address with no port was taken")
	}
}
