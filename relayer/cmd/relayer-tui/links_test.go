package main

import (
	"strings"
	"testing"
)

func TestApplicationLinksShown(t *testing.T) {
	f := newFake()
	f.PendingV.Applications[0].Links = "possible links: 2"
	x := start(t, f, 120, 40)
	x.press("v", "R")
	if s := x.flat(); !strings.Contains(s, "possible links: 2") || !strings.Contains(s, "relayer ctl links 7") {
		t.Fatal(s)
	}
}
