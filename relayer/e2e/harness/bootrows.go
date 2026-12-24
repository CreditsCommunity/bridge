package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// bootRow is what a relayer's log says it found for D, T, F and B of the other applicants; signed once it signed it.
func bootRow(log []byte) (row string, signed bool) {
	for _, line := range bytes.Split(log, []byte("\n")) {
		var x struct{ Msg, Row string }
		if json.Unmarshal(line, &x) != nil || x.Row == "" {
			continue
		}
		switch {
		case x.Msg == "bootstrap: conditions signed":
			row, signed = x.Row, true
		case !signed:
			row = x.Row
		}
	}
	return row, signed
}

// ownBootRows waits for each relayer to read its own row from the real nodes, which it does not send
// (withhold=BootstrapConditions), and records it: the rows Registry gets are the harness'. A relayer that has not
// signed by then is recorded with what it had; the run goes on.
func (e *Env) ownBootRows(ctx context.Context) error {
	_ = poll(ctx, 3*time.Minute, "every relayer's own conditions", func() (bool, error) {
		for i := range e.Relayers {
			if _, signed := bootRow(e.RelayerLog(i)); !signed {
				return false, nil
			}
		}
		return true, nil
	})
	rows := map[string]any{}
	for i := range e.Relayers {
		row, signed := bootRow(e.RelayerLog(i))
		rows[fmt.Sprintf("relayer %d", i+1)] = map[string]any{"signed": signed, "row": row}
		e.log("relayer %d found (D T F B of each other applicant; signed %t): %s", i+1, signed, row)
	}
	e.Facts["bootstrap_rows_of_the_relayers"] = rows
	return ctx.Err()
}
