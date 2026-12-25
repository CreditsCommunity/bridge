package archive

// The leaves of a parked bucket that Token no longer shows, for a relayer that was down at the parking (spec 7.10
// "Parked lists"). They are read from a replay of Token at the transaction that made the bucket. The replay needs no
// snapshot to confirm it: whoever takes the rows checks them against the root Token holds.

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// ParkedRows are the 256 leaves bucket had when it was made. It never waits: ErrReplaying while a replay of Token
// reads them, ErrNotFound for a bucket the history does not make.
func (a *Archive) ParkedRows(_ context.Context, bucket uint64) ([]contracts.ParkedRow, error) {
	defer a.flush()
	a.mu.Lock()
	defer a.mu.Unlock()
	if rows, ok := a.parked[bucket]; ok {
		delete(a.parked, bucket)
		return rows, nil
	}
	if bucket >= math.MaxInt64 {
		return nil, fmt.Errorf("archive: bucket %d", bucket)
	}
	return nil, a.request(Parked, bucket, bucket, bucket)
}

func (a *Archive) replayParked(j *job) {
	rows, err := a.readParked(a.ctx, j.from, j)
	a.mu.Lock()
	defer a.mu.Unlock()
	if rows != nil {
		a.parked[j.from] = rows
	}
	// found once: a later call replays it again (the rows were handed over)
	j.over, j.ended, j.err, j.absent = true, a.o.Now(), err, err == nil && rows == nil
	switch {
	case err == nil:
		delete(a.wanted, Parked)
	case a.ctx.Err() == nil:
		a.raise(AlarmReplayFailed, false, fmt.Sprintf("parked bucket %d of token: %v; its list waits for it and it is "+
			"tried again", j.from, err))
	}
}

func (a *Archive) readParked(ctx context.Context, bucket uint64, j *job) (rows []contracts.ParkedRow, err error) {
	var failed error
	s, err := a.replayer.Replay(ctx, a.o.Contracts[targets[Parked]], func(s ReplayState) bool {
		j.done.Store(s.Transactions())
		if _, _, ok, _ := s.Applied(); !ok {
			return false
		}
		info, err := s.ParkedInfo(ctx)
		if err != nil {
			failed = err
			return true
		}
		if info.Buckets <= bucket {
			return false
		}
		var l contracts.ParkedList
		l, _, failed = s.Parked(ctx, bucket)
		rows = l.Rows
		return true
	}, From(func(ctx context.Context, s ReplayState) (bool, error) {
		info, err := s.ParkedInfo(ctx)
		return info.Buckets <= bucket, err
	}))
	if err != nil && !errors.Is(err, ErrUnresolved) {
		return nil, err
	}
	defer s.Close()
	switch {
	case failed != nil:
		return nil, failed
	case rows == nil:
		return nil, err // ErrUnresolved: it may be made by the transaction the replay stopped before; else never made
	}
	return rows, nil
}
