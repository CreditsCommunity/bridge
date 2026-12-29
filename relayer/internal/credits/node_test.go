package credits

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

type testSigner struct{ k ed25519.PrivateKey }

func (s testSigner) Public() (p [32]byte) { copy(p[:], s.k.Public().(ed25519.PublicKey)); return }
func (s testSigner) Sign(m []byte) []byte { return ed25519.Sign(s.k, m) }

var (
	ctx      = context.Background()
	key      = testSigner{ed25519.NewKeyFromSeed(make([]byte, 32))}
	contract = [32]byte{7}
)

func dial(h *stub) *Node {
	n := Dial(h.addr, 5*time.Second)
	n.retryDelay = time.Millisecond
	n.retryFor = 200 * time.Millisecond
	return n
}

func build(fee uint16) func(uint64) (*api.Transaction, error) {
	return func(id uint64) (*api.Transaction, error) {
		return NewCall(key, id, contract, "approve", nil, fee, time.Now())
	}
}

var buildApprove = build(EncodeMaxFee(0.1))

func wantUnknown(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("err = %v, want ErrOutcomeUnknown", err)
	}
}

func TestRealTrustedWallets(t *testing.T) {
	b := Block{Confidants: [][32]byte{{1}, {2}, {3}}, RealTrusted: 0b101}
	got := b.RealTrustedWallets()
	if len(got) != 2 || got[0] != ([32]byte{1}) || got[1] != ([32]byte{3}) {
		t.Fatal(got)
	}
}

func TestSendRereadsInnerIDAfterTransportError(t *testing.T) {
	h := newStub(t)
	h.lastInnerID = 41
	h.failNextFlowWithDisconnect = true
	n := dial(h)
	_, err := n.Send(ctx, key, buildApprove)
	wantUnknown(t, err)
	if !errors.Is(err, ErrUnreachable) {
		t.Fatal(err)
	}
	var u *OutcomeUnknownError
	if !errors.As(err, &u) || u.InnerID != 48 {
		t.Fatal(err)
	}
	if len(h.sent()) != 1 {
		t.Fatal("a transaction of unknown outcome was resent")
	}
	h.setLast(48) // the first transaction landed after all
	pub := key.Public()
	h.contracts = &api.TransactionsGetResult_{Status: ok(), Transactions: []*api.SealedTransaction{walletRow(pub, 48)}}
	if _, err := n.Send(ctx, key, buildApprove); err != nil {
		t.Fatal(err)
	}
	flows := h.sent()
	if flows[len(flows)-1].ID != 64 || h.countCalls("WalletTransactionsCountGet") != 2 {
		t.Fatal(flows)
	}
}

func TestSendRetriesInProgressWithFreshInnerID(t *testing.T) {
	h := newStub(t)
	h.lastInnerID = 41
	h.answers = []*api.TransactionFlowResult_{answer(4, "Transaction in progress: ")}
	r, err := dial(h).Send(ctx, key, buildApprove)
	if err != nil || r.Code != 0 {
		t.Fatal(r, err)
	}
	if h.countCalls("WalletTransactionsCountGet") != 2 {
		t.Fatal("the inner id was not read again")
	}
	// nothing landed: the retry takes the same slot, so at most one of the two can
	if f := h.sent(); len(f) != 2 || f[0].ID != 48 || f[1].ID != 48 {
		t.Fatal(f)
	}
}

func TestSendNeverSendsASecondCopyOfALandedTransaction(t *testing.T) {
	h := newStub(t)
	h.lastInnerID = 41
	h.answers = []*api.TransactionFlowResult_{answer(4, "Transaction in progress: ")}
	h.onFlow = func(int) { h.setLast(48) }
	_, err := dial(h).Send(ctx, key, buildApprove)
	wantUnknown(t, err)
	if len(h.sent()) != 1 {
		t.Fatal(h.sent())
	}
}

func TestSendAfterInProgressNeverReportsAPlainFailure(t *testing.T) {
	for name, second := range map[string]*api.TransactionFlowResult_{
		"refused":     answer(1, "Failure: transaction is rejected by consensus"),
		"in progress": answer(4, "Transaction in progress: "),
		"not synced":  answer(1, " Node is not syncronized or last round duration is too long."),
	} {
		h := newStub(t)
		h.answers = []*api.TransactionFlowResult_{answer(4, "Transaction in progress: ")}
		for i := 0; i < 1000; i++ {
			h.answers = append(h.answers, second)
		}
		_, err := dial(h).Send(ctx, key, buildApprove)
		if !errors.Is(err, ErrOutcomeUnknown) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestSendUnknownWhenTheRereadFails(t *testing.T) {
	h := newStub(t)
	h.answers = []*api.TransactionFlowResult_{answer(4, "Transaction in progress: ")}
	h.onFlow = func(int) {
		h.mu.Lock()
		h.count = &api.WalletTransactionsCountGetResult_{Status: &general.APIResponse{Code: 1}}
		h.mu.Unlock()
	}
	_, err := dial(h).Send(ctx, key, buildApprove)
	wantUnknown(t, err)
}

func TestSendNodeAnswers(t *testing.T) {
	for message, unknown := range map[string]bool{
		"Failure: transaction is rejected by consensus": false,
		"call to contract failed":                       false,
		"This transaction has been seen before":         true,
		"Failure: wrong Node behaviour":                 true,
	} {
		h := newStub(t)
		h.answers = []*api.TransactionFlowResult_{answer(1, message)}
		r, err := dial(h).Send(ctx, key, buildApprove)
		if unknown {
			wantUnknown(t, err)
		} else if err != nil || r.Code != 1 || r.Message != message {
			t.Fatal(r, err)
		}
		if len(h.sent()) != 1 {
			t.Fatal(h.sent())
		}
	}
}

func TestSendRetriesNotSynchronized(t *testing.T) {
	const message = " Node is not syncronized or last round duration is too long."
	h := newStub(t)
	h.answers = []*api.TransactionFlowResult_{answer(1, message)}
	if r, err := dial(h).Send(ctx, key, buildApprove); err != nil || r.Code != 0 || len(h.sent()) != 2 {
		t.Fatal(r, err)
	}
	h = newStub(t)
	for i := 0; i < 1000; i++ {
		h.answers = append(h.answers, answer(1, message))
	}
	r, err := dial(h).Send(ctx, key, buildApprove)
	// never reached the network: a plain refusal
	if err != nil || r.Code != 1 || r.Message != message {
		t.Fatal(r, err)
	}
}

func TestSendResult(t *testing.T) {
	h := newStub(t)
	a := answer(0, "Success: ")
	a.ID = &api.TransactionId{PoolSeq: 100, Index: 3}
	a.Fee = &general.Amount{Fraction: 8_740_000_000_000_000}
	a.ExtraFee = []*api.ExtraFee{
		{Sum: &general.Amount{Fraction: 8_740_000_000_000_000}},
		{Sum: &general.Amount{Fraction: 20_000_000_000_000}},
	}
	h.answers = []*api.TransactionFlowResult_{a}
	r, err := dial(h).Send(ctx, key, buildApprove)
	if err != nil || r.ID != (TxID{Seq: 100, Index: 3}) || r.FeeCS != units.CS(17_500) {
		t.Fatal(r, err)
	}
}

func TestSendMalformedAnswerIsUnknown(t *testing.T) {
	badFee := answer(0, "")
	badFee.Fee = &general.Amount{Fraction: -1}
	noAmount := answer(0, "")
	noAmount.Fee = nil // reaches the client as an Amount without its required fields
	for _, a := range []*api.TransactionFlowResult_{noAmount, badFee} {
		h := newStub(t)
		h.answers = []*api.TransactionFlowResult_{a}
		_, err := dial(h).Send(ctx, key, buildApprove)
		wantUnknown(t, err)
	}
}

func TestSendRefusesBeforeSending(t *testing.T) {
	cases := map[string]func(uint64) (*api.Transaction, error){
		"fee 9.99999":     build(EncodeMaxFee(9.99999)),
		"fee 0.999999":    build(EncodeMaxFee(0.999999)),
		"fee 0.02":        build(EncodeMaxFee(0.02)),
		"negative fee":    build(EncodeMaxFee(0.1) | 0x8000),
		"cached inner id": func(uint64) (*api.Transaction, error) { return buildApprove(5) },
		"no transaction":  func(uint64) (*api.Transaction, error) { return nil, nil },
		"build error":     func(uint64) (*api.Transaction, error) { return nil, errors.New("no") },
		"no amount": func(id uint64) (*api.Transaction, error) {
			tx, err := buildApprove(id)
			tx.Amount = nil
			return tx, err
		},
		"nil parameter": func(id uint64) (*api.Transaction, error) {
			tx, err := buildApprove(id)
			tx.SmartContract.Params = []*general.Variant{nil}
			return tx, err
		},
	}
	for name, b := range cases {
		h := newStub(t)
		h.lastInnerID = 10
		_, err := dial(h).Send(ctx, key, b)
		if err == nil || errors.Is(err, ErrOutcomeUnknown) || len(h.sent()) != 0 {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Contains(name, "fee") && !errors.Is(err, ErrMaxFee) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	h := newStub(t)
	if _, err := dial(h).Send(ctx, key, build(EncodeMaxFee(0.1))); err != nil {
		t.Fatal("the default max fee was refused:", err)
	}
}

func TestReadSignedRefusesMaxFeeBeforeAnyCall(t *testing.T) {
	for _, fee := range []float64{9.99999, 0.999999} {
		h := newStub(t)
		_, _, err := dial(h).ReadSigned(ctx, key, contract, "getTime", EncodeMaxFee(fee))
		if !errors.Is(err, ErrMaxFee) || h.countCalls("WalletTransactionsCountGet") != 0 || len(h.sent()) != 0 {
			t.Fatal(fee, err)
		}
	}
}

func TestSendDialFailureIsNotUnknown(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	n := Dial(addr, time.Second)
	_, err := n.Send(ctx, key, buildApprove)
	if !errors.Is(err, ErrUnreachable) || errors.Is(err, ErrOutcomeUnknown) {
		t.Fatal(err)
	}
	if _, err := n.Sync(ctx); !errors.Is(err, ErrUnreachable) {
		t.Fatal(err)
	}
}

func within(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the call was not interrupted")
	}
}

func TestCancelInterruptsBlockedCalls(t *testing.T) {
	h := newStub(t)
	h.block = make(chan struct{})
	n := Dial(h.addr, time.Minute)
	entered := make(chan struct{}, 4)
	h.onFlow = func(int) { entered <- struct{}{} }

	c1, cancel1 := context.WithCancel(ctx)
	result := make(chan error, 1)
	go func() { _, err := n.Send(c1, key, buildApprove); result <- err }()
	<-entered

	// a second sender waits for the first: its context must free it
	within(t, func() {
		c2, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		_, err := n.Send(c2, key, buildApprove)
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrOutcomeUnknown) {
			t.Error(err)
		}
	})
	// a read is not serialised behind the send, and can be cancelled
	within(t, func() {
		c3, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		if _, err := n.Read(c3, [32]byte{}, contract, "get"); !errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
	})
	cancel1()
	within(t, func() {
		err := <-result
		if !errors.Is(err, ErrOutcomeUnknown) || !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	})
}

func value(v *general.Variant) *api.TransactionFlowResult_ {
	a := answer(0, "Success: ")
	a.SmartContractResult_ = v
	return a
}

func TestReadGetter(t *testing.T) {
	h := newStub(t)
	h.answers = []*api.TransactionFlowResult_{value(VLong(5))}
	v, err := dial(h).Read(ctx, [32]byte{1}, contract, "getN", VString("a"))
	if err != nil || v.GetVLong() != 5 {
		t.Fatal(v, err)
	}
	tx := h.sent()[0]
	if !tx.SmartContract.ForgetNewState || tx.SmartContract.Method != "getN" || len(tx.SmartContract.Params) != 1 ||
		tx.Source[0] != 1 || tx.Target[0] != 7 || h.countCalls("WalletTransactionsCountGet") != 0 {
		t.Fatal(tx)
	}
}

func TestReadErrorValueIsError(t *testing.T) {
	const thrown = "Credits Node error: Failure: "
	h := newStub(t)
	h.answers = []*api.TransactionFlowResult_{value(VString(thrown))}
	v, err := dial(h).Read(ctx, [32]byte{}, contract, "getTime")
	if !errors.Is(err, ErrGetterFailed) || v != nil {
		t.Fatal(v, err)
	}
	h.answers = []*api.TransactionFlowResult_{value(VString(thrown))}
	v, r, err := dial(h).ReadSigned(ctx, key, contract, "getTime", EncodeMaxFee(0.1))
	if !errors.Is(err, ErrGetterFailed) || v != nil || r.Code != 0 {
		t.Fatal(v, r, err)
	}
}

func TestReadFailures(t *testing.T) {
	for _, c := range []struct {
		a    *api.TransactionFlowResult_
		want error
	}{
		{answer(1, "contract is blacklisted"), ErrRefused},
		{answer(0, "Success: "), ErrBadResponse}, // no value
	} {
		h := newStub(t)
		h.answers = []*api.TransactionFlowResult_{c.a}
		if _, err := dial(h).Read(ctx, [32]byte{}, contract, "get"); !errors.Is(err, c.want) {
			t.Fatal(err, c.want)
		}
	}
}

func TestReadSignedReturnsValueAndFee(t *testing.T) {
	h := newStub(t)
	h.lastInnerID = 3
	a := value(VLong(1234))
	a.Fee = &general.Amount{Fraction: 17_500_000_000_000_000}
	h.answers = []*api.TransactionFlowResult_{a}
	v, r, err := dial(h).ReadSigned(ctx, key, contract, "getTime", EncodeMaxFee(0.1))
	if err != nil || v.GetVLong() != 1234 || r.FeeCS != units.CS(17_500) {
		t.Fatal(v, r, err)
	}
	tx := h.sent()[0]
	if tx.SmartContract.ForgetNewState || tx.ID != 16 || tx.SmartContract.Method != "getTime" {
		t.Fatal(tx)
	}
	h.answers = []*api.TransactionFlowResult_{answer(1, "call to contract failed")}
	if _, r, err := dial(h).ReadSigned(ctx, key, contract, "getTime", EncodeMaxFee(0.1)); !errors.Is(err, ErrRefused) || r.Code != 1 {
		t.Fatal(r, err)
	}
}

func TestSync(t *testing.T) {
	h := newStub(t)
	h.sync = &api.SyncStateResult_{Status: ok(), CurrRound: 12, LastBlock: 11}
	s, err := dial(h).Sync(ctx)
	if err != nil || s != (SyncInfo{LastBlock: 11, CurrRound: 12}) {
		t.Fatal(s, err)
	}
	h.sync = &api.SyncStateResult_{Status: ok(), LastBlock: -1}
	if _, err := dial(h).Sync(ctx); !errors.Is(err, ErrBadResponse) {
		t.Fatal(err)
	}
}

func key32(b byte) []byte { p := make([]byte, 32); p[0] = b; return p }

func pool(seq int64) *api.Pool {
	return &api.Pool{Hash: key32(1), PrevHash: key32(2), Time: 1000, PoolNumber: api.PoolNumber(seq),
		Writer: key32(3), TotalFee: &general.Amount{}, Confidants: []general.Address{key32(4), key32(5)}, RealTrusted: 2}
}

func TestBlock(t *testing.T) {
	h := newStub(t)
	h.pool = &api.PoolInfoGetResult_{Status: ok(), IsFound: true, Pool: pool(9)}
	b, err := dial(h).Block(ctx, 9)
	if err != nil || b.Seq != 9 || b.TimeMs != 1000 || b.Writer[0] != 3 || len(b.Hash) != 32 || b.PrevHash[0] != 2 {
		t.Fatal(b, err)
	}
	if w := b.RealTrustedWallets(); len(w) != 1 || w[0][0] != 5 {
		t.Fatal(w)
	}
	if h.lastArgs[0] != 9 || h.lastArgs[1] != 0 {
		t.Fatal(h.lastArgs)
	}
	bad := []func(*api.Pool){
		func(p *api.Pool) { p.PoolNumber = 8 },
		func(p *api.Pool) { p.Hash = nil },
		func(p *api.Pool) { p.PrevHash = key32(1)[:31] },
		func(p *api.Pool) { p.Writer = nil },
		func(p *api.Pool) { p.Confidants = []general.Address{nil} },
		func(p *api.Pool) { p.Confidants = make([]general.Address, 65) },
		func(p *api.Pool) { p.Time = -1 },
	}
	for i, f := range bad {
		p := pool(9)
		f(p)
		h.pool = &api.PoolInfoGetResult_{Status: ok(), IsFound: true, Pool: p}
		if _, err := dial(h).Block(ctx, 9); !errors.Is(err, ErrBadResponse) {
			t.Fatal(i, err)
		}
	}
	h.pool = &api.PoolInfoGetResult_{Status: ok(), IsFound: true}
	if _, err := dial(h).Block(ctx, 9); !errors.Is(err, ErrBadResponse) {
		t.Fatal(err)
	}
}

func TestBlockNotFound(t *testing.T) {
	h := newStub(t)
	h.pool = &api.PoolInfoGetResult_{Status: ok(), IsFound: false}
	if _, err := dial(h).Block(ctx, 9); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestBlocks(t *testing.T) {
	h := newStub(t)
	h.pools = &api.PoolListGetResult_{Status: ok(), Pools: []*api.Pool{pool(9), pool(8)}}
	b, err := dial(h).Blocks(ctx, 9, 2)
	if err != nil || len(b) != 2 || b[0].Seq != 9 || b[1].Seq != 8 || h.lastArgs[0] != 9 || h.lastArgs[1] != 2 {
		t.Fatal(b, err)
	}
	for _, limit := range []int{0, 101} {
		if _, err := dial(h).Blocks(ctx, 9, limit); err == nil {
			t.Fatal(limit)
		}
	}
	// more than asked, out of order, above the start
	for _, pools := range [][]*api.Pool{{pool(9), pool(8), pool(7)}, {pool(8), pool(9)}, {pool(10)}, {nil}} {
		h.pools = &api.PoolListGetResult_{Status: ok(), Pools: pools}
		if _, err := dial(h).Blocks(ctx, 9, 2); !errors.Is(err, ErrBadResponse) {
			t.Fatal(pools, err)
		}
	}
}

// wallet is WalletDataGet's answer with every amount the node always sends.
func walletData(donors ...*api.DelegatedItem) *api.WalletDataGetResult_ {
	return &api.WalletDataGetResult_{Status: ok(), WalletData: &api.WalletData{Balance: &general.Amount{},
		Delegated: &api.Delegated{Incoming: &general.Amount{}, Outgoing: &general.Amount{}, Donors: donors}}}
}

func TestDelegationsFromDonors(t *testing.T) {
	h := newStub(t)
	until, from, coeff := int64(2000), int64(1000), int8(2)
	item := &api.DelegatedItem{Wallet: key32(8), Sum: &general.Amount{Integral: 500000, Fraction: 500_000_000_000_000_000},
		ValidUntil: &until, FromTime: &from, Coeff: &coeff}
	h.wallet = walletData(item, &api.DelegatedItem{Wallet: key32(9), Sum: &general.Amount{Integral: 1}})
	d, err := dial(h).Delegations(ctx, [32]byte{1})
	if err != nil || len(d) != 2 || d[0] != (Delegation{From: [32]byte{8}, Sum: 500000_500000, ValidUntil: 2000, FromTime: 1000, Coeff: 2}) ||
		d[1] != (Delegation{From: [32]byte{9}, Sum: 1_000000}) {
		t.Fatal(d, err)
	}
	h.wallet = &api.WalletDataGetResult_{Status: ok(), WalletData: &api.WalletData{Balance: &general.Amount{}}}
	if d, err := dial(h).Delegations(ctx, [32]byte{1}); err != nil || len(d) != 0 {
		t.Fatal(d, err)
	}
	for i, r := range []*api.WalletDataGetResult_{
		walletData(&api.DelegatedItem{Wallet: key32(8)[:5], Sum: &general.Amount{}}),
		walletData(&api.DelegatedItem{Wallet: key32(8), Sum: &general.Amount{Integral: -1}}),
		walletData(&api.DelegatedItem{Wallet: key32(8), Sum: &general.Amount{Fraction: 1_000_000_000_000_000_000}}),
	} {
		h.wallet = r
		if _, err := dial(h).Delegations(ctx, [32]byte{1}); !errors.Is(err, ErrBadResponse) {
			t.Fatal(i, err)
		}
	}
}

func TestBalance(t *testing.T) {
	h := newStub(t)
	h.balance = &api.WalletBalanceGetResult_{Status: ok(), Balance: &general.Amount{Integral: 20, Fraction: 1_999_999_999_999}}
	b, err := dial(h).Balance(ctx, [32]byte{1})
	if err != nil || b != 20_000001 {
		t.Fatal(b, err)
	}
	for _, a := range []*general.Amount{{Fraction: -1}, {Integral: -1}} {
		h.balance = &api.WalletBalanceGetResult_{Status: ok(), Balance: a}
		if _, err := dial(h).Balance(ctx, [32]byte{1}); !errors.Is(err, ErrBadResponse) {
			t.Fatal(a, err)
		}
	}
}

func sealed() *api.SealedTransaction {
	return &api.SealedTransaction{
		ID: &api.TransactionId{PoolSeq: 50, Index: 1},
		Trxn: &api.Transaction{
			Source: key32(2), Target: key32(7), TimeCreation: 777, Type: api.TransactionType_TT_ContractCall,
			Amount: &general.Amount{}, Balance: &general.Amount{},
			Fee:           &api.AmountCommission{Commission: int16(EncodeMaxFee(0.00874))},
			SmartContract: &api.SmartContractInvocation{Method: "post", Params: []*general.Variant{VString("a"), VString("b"), VString("c")}},
		},
	}
}

func TestContractTxsDecodesParams(t *testing.T) {
	h := newStub(t)
	transfer := sealed()
	transfer.Trxn.SmartContract, transfer.Trxn.Type = nil, api.TransactionType_TT_Transfer
	h.contracts = &api.TransactionsGetResult_{Status: ok(), Transactions: []*api.SealedTransaction{sealed(), transfer}}
	txs, err := dial(h).ContractTxs(ctx, contract, 4, 10)
	if err != nil || len(txs) != 2 || h.lastArgs[0] != 4 || h.lastArgs[1] != 10 {
		t.Fatal(txs, err)
	}
	x := txs[0]
	if x.ID != (TxID{Seq: 50, Index: 1}) || x.Source[0] != 2 || x.Method != "post" || x.TimeMs != 777 || len(x.Params) != 3 ||
		x.Params[0].GetVString() != "a" || x.Params[1].GetVString() != "b" || x.Params[2].GetVString() != "c" {
		t.Fatal(x)
	}
	// the fee is the node's encoding: 10 bits of mantissa
	if x.FeeCS < 8700 || x.FeeCS > 8750 {
		t.Fatal(x.FeeCS)
	}
	if txs[1].Method != "" || txs[1].Params != nil {
		t.Fatal(txs[1])
	}
	for _, bad := range [][2]int64{{-1, 10}, {0, 0}, {0, 101}} {
		if _, err := dial(h).ContractTxs(ctx, contract, bad[0], bad[1]); err == nil {
			t.Fatal(bad)
		}
	}
	for i, f := range []func(*api.SealedTransaction){
		func(s *api.SealedTransaction) { s.Trxn.Source = nil },
		func(s *api.SealedTransaction) { s.ID.Index = -1 },
		func(s *api.SealedTransaction) { s.Trxn.Fee.Commission = -1 },
	} {
		s := sealed()
		f(s)
		h.contracts = &api.TransactionsGetResult_{Status: ok(), Transactions: []*api.SealedTransaction{s}}
		if _, err := dial(h).ContractTxs(ctx, contract, 0, 10); !errors.Is(err, ErrBadResponse) {
			t.Fatal(i, err)
		}
	}
}

// what the stub cannot put on the wire: fields that are not there at all
func TestMissingFieldsAreErrors(t *testing.T) {
	for i, f := range []func(*api.SealedTransaction){
		func(s *api.SealedTransaction) { s.ID = nil },
		func(s *api.SealedTransaction) { s.Trxn = nil },
		func(s *api.SealedTransaction) { s.Trxn.Fee = nil },
		func(s *api.SealedTransaction) { s.Trxn.Amount = nil },
		func(s *api.SealedTransaction) { s.Trxn.Target = nil },
	} {
		s := sealed()
		f(s)
		if _, err := toContractTx(s); !errors.Is(err, ErrBadResponse) {
			t.Fatal(i, err)
		}
	}
	for i, err := range []error{
		errOf(toContractTx(nil)),
		errOf(toBlock(nil)),
		errOf(toCS(nil)),
		checkStatus(nil),
		errOf(flowFee(&api.TransactionFlowResult_{})),
		errOf(flowFee(&api.TransactionFlowResult_{Fee: &general.Amount{}, ExtraFee: []*api.ExtraFee{nil}})),
		errOf(getterValue(nil)),
		errOf(getterValue(&general.Variant{})),
		errOf(getterValue(&general.Variant{VArray: []*general.Variant{{}}})),
	} {
		if !errors.Is(err, ErrBadResponse) {
			t.Fatal(i, err)
		}
	}
}

// over the wire an absent amount is a struct without its required fields
func TestMissingAmountOnTheWire(t *testing.T) {
	h := newStub(t)
	h.balance = &api.WalletBalanceGetResult_{Status: ok()}
	if _, err := dial(h).Balance(ctx, [32]byte{1}); err == nil {
		t.Fatal("balance without an amount")
	}
	h.wallet = walletData(&api.DelegatedItem{Wallet: key32(8)})
	if _, err := dial(h).Delegations(ctx, [32]byte{1}); err == nil {
		t.Fatal("delegation without a sum")
	}
}

func errOf[T any](_ T, err error) error { return err }

func TestOversizedResponsesAreRefused(t *testing.T) {
	deep := VLong(1)
	for i := 0; i < 1000; i++ {
		deep = &general.Variant{VArray: []*general.Variant{deep}}
	}
	long := VString(strings.Repeat("a", maxElementSize+1))
	wide := &general.Variant{}
	for i := 0; i <= maxElementSize; i++ {
		wide.VArray = append(wide.VArray, VLong(1))
	}
	for i, v := range []*general.Variant{deep, long, wide} {
		h := newStub(t)
		h.answers = []*api.TransactionFlowResult_{value(v)}
		if _, err := dial(h).Read(ctx, [32]byte{}, contract, "get"); !errors.Is(err, ErrUnreachable) {
			t.Fatal(i, err)
		}
	}
}
