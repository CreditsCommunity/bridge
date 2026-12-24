package credits

import (
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// closer stands before a stub as the node's API server does: it closes a connection that is silent for idle
// (server_receive_timeout, 30 s by default), or, with dropSecond, the moment a second request arrives on it,
// which is the same close racing the request.
type closer struct {
	addr       string
	accepted   atomic.Int32
	dropSecond atomic.Bool
}

func newCloser(t *testing.T, to string, idle time.Duration) *closer {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	p := &closer{addr: l.Addr().String()}
	go func() {
		for {
			in, err := l.Accept()
			if err != nil {
				return
			}
			p.accepted.Add(1)
			out, err := net.Dial("tcp", to)
			if err != nil {
				in.Close()
				return
			}
			var answered atomic.Bool
			go func() {
				defer in.Close()
				buf := make([]byte, 4096)
				for {
					k, err := out.Read(buf)
					if k > 0 {
						answered.Store(true)
						in.Write(buf[:k])
					}
					if err != nil {
						return
					}
				}
			}()
			go func() {
				defer in.Close()
				defer out.Close()
				buf := make([]byte, 4096)
				for {
					in.SetReadDeadline(time.Now().Add(idle))
					k, err := in.Read(buf)
					if k > 0 {
						if p.dropSecond.Load() && answered.Load() {
							return
						}
						out.Write(buf[:k])
					}
					if err != nil {
						return
					}
				}
			}()
		}
	}()
	return p
}

// balanceStub is a stub that answers WalletBalanceGet.
func balanceStub(t *testing.T) *stub {
	h := newStub(t)
	h.balance = &api.WalletBalanceGetResult_{Status: ok(), Balance: &general.Amount{}}
	return h
}

// A connection the node has closed for silence is not used again: neither a read nor a send sees it.
func TestNoUseOfAConnectionTheNodeClosed(t *testing.T) {
	h := balanceStub(t)
	p := newCloser(t, h.addr, 150*time.Millisecond)
	n := Dial(p.addr, time.Second)
	n.idleAge = 50 * time.Millisecond
	for i := range 2 {
		h.setLast(int64(i))
		if _, err := n.Send(ctx, key, buildApprove); err != nil {
			t.Fatal(i, err)
		}
		time.Sleep(300 * time.Millisecond)
		if _, err := n.Balance(ctx, key.Public()); err != nil {
			t.Fatal(i, err)
		}
		time.Sleep(300 * time.Millisecond)
	}
	if k := len(h.sent()); k != 2 {
		t.Fatal("transactions handed to the node:", k)
	}
}

func TestIdleConnectionIsNotKeptLong(t *testing.T) {
	// the node's default is 30 s
	if n := Dial("127.0.0.1:1", time.Second); n.idleAge <= 0 || n.idleAge > 15*time.Second {
		t.Fatal(n.idleAge)
	}
	h := balanceStub(t)
	p := newCloser(t, h.addr, time.Minute)
	n := Dial(p.addr, time.Second)
	n.idleAge = 100 * time.Millisecond
	n.Balance(ctx, key.Public())
	n.Balance(ctx, key.Public())
	if k := p.accepted.Load(); k != 1 {
		t.Fatal("a fresh connection is reused; dialled", k)
	}
	time.Sleep(200 * time.Millisecond)
	n.Balance(ctx, key.Public())
	if k := p.accepted.Load(); k != 2 {
		t.Fatal("dialled", k)
	}
}

func TestReadIsRepeatedWhenTheReusedConnectionCloses(t *testing.T) {
	h := balanceStub(t)
	p := newCloser(t, h.addr, time.Minute)
	p.dropSecond.Store(true)
	n := Dial(p.addr, time.Second)
	for i := range 3 {
		if _, err := n.Balance(ctx, key.Public()); err != nil {
			t.Fatal(i, err)
		}
	}
	// the last inner id of a send is such a read too
	_, err := n.Send(ctx, key, buildApprove)
	if !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatal(err)
	}
}

func TestSendIsNotRepeatedWhenTheReusedConnectionCloses(t *testing.T) {
	h := balanceStub(t)
	p := newCloser(t, h.addr, time.Minute)
	p.dropSecond.Store(true)
	n := Dial(p.addr, time.Second)
	// the last inner id is read first, on a connection the transaction then reuses
	_, err := n.Send(ctx, key, buildApprove)
	if !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatal(err)
	}
	if k := p.accepted.Load(); k != 1 {
		t.Fatal("the transaction went out again; dialled", k)
	}
}

// The node answers a transfer to a contract's payable only when it has given up waiting for a signal it never
// sends to such a transaction: 30 s after the contract has run. A send of a transfer waits longer than a read.
func TestSendOfATransferOutwaitsTheNode(t *testing.T) {
	// the node's waits: 180 s for the contract's new state, then 30 s
	if n := Dial("127.0.0.1:1", time.Second); n.transferWait < 210*time.Second {
		t.Fatal(n.transferWait)
	}
	h := newStub(t)
	h.onFlow = func(int) { time.Sleep(400 * time.Millisecond) }
	n := Dial(h.addr, 100*time.Millisecond)
	n.transferWait = 3 * time.Second
	pay := func(id uint64) (*api.Transaction, error) {
		return NewTextTransfer(key, id, contract, 1_000_000, []byte("bond"), EncodeMaxFee(1), time.Now())
	}
	if _, err := n.Send(ctx, key, pay); err != nil {
		t.Fatal(err)
	}
	// a contract call is still bounded by the client's own timeout, also on the connection a transfer used
	h.setLast(100)
	if _, err := n.Send(ctx, key, buildApprove); !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatal(err)
	}
}
