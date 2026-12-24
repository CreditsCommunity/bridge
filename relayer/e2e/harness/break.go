package harness

import (
	"context"
	"fmt"
	"net"
	"time"
)

// rejectRule is the command that adds (-I) or removes (-D) the rule that resets every connection to address.
func rejectRule(op, address string) ([]string, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	return []string{"sudo", "-n", "iptables", op, "INPUT", "-p", "tcp", "-d", host, "--dport", port,
		"-j", "REJECT", "--reject-with", "tcp-reset"}, nil
}

// BreakURL makes the signature URL of relayer i unreachable to everyone, itself included, while the relayer runs on;
// mend undoes it. It needs sudo.
func (e *Env) BreakURL(ctx context.Context, i int) (mend func() error, err error) {
	address := e.founders[i].spec.Listen
	add, err := rejectRule("-I", address)
	if err != nil {
		return nil, err
	}
	del, err := rejectRule("-D", address)
	if err != nil {
		return nil, err
	}
	if _, err := run(ctx, "", nil, nil, add...); err != nil {
		return nil, fmt.Errorf("rejecting %s: %w", address, err)
	}
	mended := false
	mend = func() error {
		if mended {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, err := run(ctx, "", nil, nil, del...)
		mended = err == nil
		return err
	}
	// the rule must bite, or the scenario would stand on a URL that answers
	client := e.HTTPClient()
	defer client.CloseIdleConnections()
	response, err := client.Get("https://" + address + "/")
	if err == nil {
		response.Body.Close()
		return mend, fmt.Errorf("%s still answers", address)
	}
	return mend, nil
}
