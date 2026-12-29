package store

import (
	"slices"

	bolt "go.etcd.io/bbolt"
)

// The states of an InFlight.
const (
	InFlightSending = iota // handed to the node or about to be: after a restart its outcome is unknown
	InFlightUnknown        // it may have landed, or may still
	InFlightDone           // its outcome is known; kept so that its inner id is not taken again
)

// InFlight is a transaction of the node wallet by its inner id, recorded before it is sent (credits.IDStore).
type InFlight struct {
	ID               uint64
	Source, Contract [32]byte
	Method           string
	Hash             [32]byte // of what the transaction does
	Subject          string   // calls of one subject never have two ids while one of them may still land
	AtMs             int64    // when the id was first given out
	State            int
}

func inFlightKey(source [32]byte, id uint64) []byte {
	return append(slices.Clone(source[:]), u64(id)...)
}

// PutInFlight records a transaction, replacing the record of the same wallet and inner id.
func (s *Store) PutInFlight(f InFlight) error {
	return s.set(bInFlight, inFlightKey(f.Source, f.ID), f)
}

// DropInFlight removes the record of source's inner id.
func (s *Store) DropInFlight(source [32]byte, id uint64) error {
	return s.write(func(tx *bolt.Tx) error { return tx.Bucket(bInFlight).Delete(inFlightKey(source, id)) })
}

// InFlight are the records, by wallet and inner id.
func (s *Store) InFlight() (out []InFlight, err error) {
	err = s.view(func(tx *bolt.Tx) error {
		return each(tx, bInFlight, func(_ []byte, f InFlight) error {
			out = append(out, f)
			return nil
		})
	})
	return out, err
}
