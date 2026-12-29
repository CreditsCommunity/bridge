package harness

import "testing"

// The row a relayer found for the other applicants is read from its log: the signed one, else the latest reading.
func TestBootRowFromLog(t *testing.T) {
	reading := `{"level":"WARN","msg":"bootstrap: conditions not all read yet, trying again","day":1,"row":"2:TUTT"}`
	signed := `{"level":"INFO","msg":"bootstrap: conditions signed","day":1,"row":"2:TFTT"}`
	for _, c := range []struct {
		log    string
		row    string
		signed bool
	}{
		{"", "", false},
		{"not json\n" + reading, "2:TUTT", false},
		{reading + "\n" + signed + "\n" + reading, "2:TFTT", true},
	} {
		if row, signed := bootRow([]byte(c.log)); row != c.row || signed != c.signed {
			t.Fatal(c.log, row, signed)
		}
	}
}
