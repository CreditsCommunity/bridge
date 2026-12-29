package relayer

import (
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
)

// The loops read a final record without a chain read only of an archive that offers it (spec 7.4): the one they are
// given does.
func TestRecordsGiveFinalRecords(t *testing.T) {
	var x any = records{}
	if _, ok := x.(interface {
		Final(archive.Source, uint64) (archive.Record, bool, error)
	}); !ok {
		t.Fatal("the loops' archive has no Final")
	}
}
