package loops

import (
	"testing"
	"time"
)

// A step that stops itself in order has time left before it is cut (review G7 M-3).
func TestStepBudgetIsBelowTheStepLimit(t *testing.T) {
	if stepBudget >= 20*time.Second || stepBudget <= 0 {
		t.Fatal(stepBudget)
	}
}
