package harness

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"
)

// The files, under the work directory, of the seconds the harness node's and the relayers' clocks are ahead.
const (
	nodeClock    = "clock-node"
	relayerClock = "clock-relayers"
)

// writeClock puts the offset in the file name, atomically: a reader never sees a part of it.
func (e *Env) writeClock(name string, ahead time.Duration) error {
	path := filepath.Join(e.Work, name)
	if err := os.WriteFile(path+".new", []byte(strconv.FormatInt(int64(ahead/time.Second), 10)), 0o644); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// Jump moves the time of the whole test bridge on by d: the chains first, then the relayers, which are suspended
// meanwhile, so that none sees the chains and its own clock apart. Timers stay on the machine's time.
func (e *Env) Jump(ctx context.Context, d time.Duration) (err error) {
	if d < time.Second {
		return errors.New("a jump of less than a second")
	}
	e.signalRelayers(syscall.SIGSTOP)
	defer e.signalRelayers(syscall.SIGCONT)
	e.ahead += d.Truncate(time.Second)
	if err := e.writeClock(nodeClock, e.ahead); err != nil {
		return err
	}
	if err := e.Anvil.call(ctx, nil, "evm_increaseTime", uint64(d/time.Second)); err != nil {
		return err
	}
	// enough blocks for the finalized one to be of the new time
	if err := e.Anvil.call(ctx, nil, "anvil_mine", hexutil.Uint64(finalityLag+1), hexutil.Uint64(1)); err != nil {
		return err
	}
	want := time.Now().Add(e.ahead).Add(-2 * time.Second).UnixMilli()
	err = poll(ctx, time.Minute, "the harness node's head at the new time", func() (bool, error) {
		sync, err := e.Credits.Node.Sync(ctx)
		if err != nil {
			return false, err
		}
		b, err := e.Credits.Node.Block(ctx, sync.LastBlock)
		return err == nil && b.TimeMs >= want, err
	})
	if err != nil {
		return fmt.Errorf("jump of %s: %w", d, err)
	}
	return e.writeClock(relayerClock, e.ahead)
}

// Now is the time of the test bridge.
func (e *Env) Now() time.Time { return time.Now().Add(e.ahead) }

func (e *Env) signalRelayers(sig syscall.Signal) {
	for _, p := range e.Relayers {
		if p != nil && p.Running() {
			p.signal(sig)
		}
	}
}
