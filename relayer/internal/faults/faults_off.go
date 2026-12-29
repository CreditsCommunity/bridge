//go:build !faults

package faults

// Built says whether this build can switch faults on.
const Built = false

// Set is the faults that are switched on: none, in this build.
type Set struct{}

// Parse ignores s: this build has no faults.
func Parse(s string) (Set, error) { return Set{}, nil }

// Has is false.
func (Set) Has(name string) bool { return false }

// Arg is empty.
func (Set) Arg(name string) string { return "" }
