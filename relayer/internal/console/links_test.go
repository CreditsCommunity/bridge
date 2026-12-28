package console_test

import (
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
)

func TestApplicationLinksShown(t *testing.T) {
	x := newBox(t)
	x.fake.PendingV = control.Pending{Applications: []control.Application{{ID: 4, Links: "possible links: <2>"}}}
	c := x.login(t)
	c.read(t)
	for _, path := range []string{"/", "/governance"} {
		body := c.get(path).Body.String()
		for _, want := range []string{"possible links: &lt;2&gt;", "relayer ctl links 4"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: no %q", path, want)
			}
		}
	}
}
