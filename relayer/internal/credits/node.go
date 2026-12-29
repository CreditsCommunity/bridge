package credits

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/apache/thrift/lib/go/thrift"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/meter"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Bounds on what one answer of the node may hold.
const (
	maxResponseBytes = 32 << 20
	maxStrangerBytes = 64 << 10 // of a node of DialStranger
	maxElementSize   = 1 << 18  // bytes of a string, elements of a list, set or map
	maxStructDepth   = 128      // the node itself reads arguments 64 deep, inside 4 more structs
)

const (
	statusFailed     = 1 // the node's ERROR_CODE
	statusNotFound   = 3
	statusInProgress = 4

	sendRetryFor   = 120 * time.Second
	sendRetryDelay = 5 * time.Second
	settleDelay    = time.Second
	minSendFee     = 0.03 // CS (Q8)
	maxIdle        = 4
	// the value a getter that threw answers, with status 0
	getterErrorPrefix = "Credits Node error:"
)

// SendResult is the node's answer about a transaction. Code is 0 for success;
// otherwise the node refused it and Message says why. FeeCS is every fee the
// node reported: the transaction's and those of the state it produced.
type SendResult struct {
	Code    int32
	Message string
	Result  *general.Variant
	ID      TxID
	// StateID is the transaction of the new state a successful call produced,
	// zero when the node gave none.
	StateID TxID
	FeeCS   units.CS
}

// OutcomeUnknownError is a transaction that was handed to the node and may or may
// not have landed. It matches ErrOutcomeUnknown and the cause (ErrUnreachable, the
// context's error). It is not a failure: whether it landed is learnt from the
// chain, and the inner id is read again before anything else is sent.
type OutcomeUnknownError struct {
	InnerID uint64
	Err     error
}

func (e *OutcomeUnknownError) Error() string {
	return fmt.Sprintf("%v (inner id %d): %v", ErrOutcomeUnknown, e.InnerID, e.Err)
}

// Is makes errors.Is(err, ErrOutcomeUnknown) true.
func (e *OutcomeUnknownError) Is(target error) bool { return target == ErrOutcomeUnknown }

// Unwrap gives the cause.
func (e *OutcomeUnknownError) Unwrap() error { return e.Err }

// Node is the client of one node's Thrift API. It is safe for concurrent use; its
// allocator bounds the sends in flight and gives each its inner id.
type Node struct {
	addr    string
	timeout time.Duration

	alloc   *allocator
	idle    chan *conn
	idleAge time.Duration // maxIdleAge; a test shortens it

	retryFor, retryDelay, urgentLook time.Duration
	settleEvery                      time.Duration // how often a payment is looked for on the chain

	// of every connection: the check of the address dialled (nil: any) and the bytes one answer may hold
	control   func(network, address string, c syscall.RawConn) error
	maxAnswer int

	stranger bool         // a node somebody else named (DialStranger)
	cache    *readCache   // nil: every Read runs the getter
	latest   atomic.Int64 // the highest block Sync has answered
	syncMu   sync.Mutex   // held to raise latest, with raises
	raises   uint64       // of latest
}

// Dial makes the client of the node at addr (host:port); it connects on first use.
// timeout bounds the connection and each read and write of the socket: it must be
// longer than the time the node takes to run a transaction, or its outcome is
// unknown.
func Dial(addr string, timeout time.Duration) *Node {
	return &Node{
		addr:        addr,
		timeout:     timeout,
		alloc:       newAllocator(),
		idle:        make(chan *conn, maxIdle),
		idleAge:     maxIdleAge,
		retryFor:    sendRetryFor,
		retryDelay:  sendRetryDelay,
		settleEvery: settleDelay,
		urgentLook:  urgentLook,
		maxAnswer:   maxResponseBytes,
	}
}

// DialStranger is Dial for a node somebody else named: control (net.Dialer.Control) checks the resolved address of
// every connection, reconnects included, and an answer holds at most 64 KiB, enough to read a block. It is not for
// sending.
func DialStranger(addr string, timeout time.Duration, control func(string, string, syscall.RawConn) error) *Node {
	n := Dial(addr, timeout)
	n.control, n.maxAnswer, n.stranger = control, maxStrangerBytes, true
	return n
}

// conn is one connection: TSocket, buffered, binary.
type conn struct {
	raw    *budgetConn
	client *api.APIClient
	since  time.Time // when it was last put back
	reused bool      // it has answered a request before
}

// maxIdleAge: the node closes a connection that is silent for its server_receive_timeout, 30 s by default,
// and a request on a closed one is lost: for a send, of unknown outcome. One idle for longer than this, well
// under the node's limit, is closed and dialled anew before it is used.
const maxIdleAge = 10 * time.Second

// budgetConn refuses to read more than left bytes.
type budgetConn struct {
	net.Conn
	left int
}

func (c *budgetConn) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, errors.New("credits: answer too large")
	}
	if len(p) > c.left {
		p = p[:c.left]
	}
	k, err := c.Conn.Read(p)
	c.left -= k
	return k, err
}

// depthProtocol bounds the nesting of the structs read, which the generated code
// does not: a Variant holds Variants.
type depthProtocol struct {
	thrift.TProtocol
	depth int
}

func (p *depthProtocol) ReadStructBegin(ctx context.Context) (string, error) {
	if p.depth++; p.depth > maxStructDepth {
		return "", errors.New("credits: answer nested too deeply")
	}
	return p.TProtocol.ReadStructBegin(ctx)
}

func (p *depthProtocol) ReadStructEnd(ctx context.Context) error {
	p.depth--
	return p.TProtocol.ReadStructEnd(ctx)
}

// connect returns an idle connection or a new one.
func (n *Node) connect(ctx context.Context) (*conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for {
		select {
		case c := <-n.idle:
			if time.Since(c.since) > n.idleAge {
				c.raw.Close()
				continue
			}
			c.reused = true
			return c, nil
		default:
			return n.dial(ctx)
		}
	}
}

func (n *Node) dial(ctx context.Context) (*conn, error) {
	d := net.Dialer{Timeout: n.timeout, Control: n.control}
	raw, err := d.DialContext(ctx, "tcp", n.addr)
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	b := &budgetConn{Conn: raw}
	cfg := &thrift.TConfiguration{SocketTimeout: n.timeout, MaxMessageSize: maxElementSize}
	trans := thrift.NewTBufferedTransport(thrift.NewTSocketFromConnConf(b, cfg), 4096)
	in := &depthProtocol{TProtocol: thrift.NewTBinaryProtocolConf(trans, cfg)}
	out := thrift.NewTBinaryProtocolConf(trans, cfg)
	return &conn{raw: b, client: api.NewAPIClient(thrift.NewTStandardClient(in, out))}, nil
}

// call runs one request on c. The end of ctx closes the connection, which is
// what interrupts a blocked read. After an error c is closed; otherwise it is
// kept for the next request (release).
func (n *Node) call(ctx context.Context, c *conn, request func(*api.APIClient) error) error {
	c.raw.left = n.maxAnswer
	stop := context.AfterFunc(ctx, func() { c.raw.Close() })
	// the generated client gets no deadline: with one, thrift ignores the socket timeout
	err := request(c.client)
	alive := stop()
	if err != nil {
		c.raw.Close()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	if !alive {
		c.raw.left = -1 // closed by ctx after the answer: not to be kept
	}
	return nil
}

func (n *Node) release(c *conn) {
	if c.raw.left < 0 {
		return
	}
	c.since = time.Now()
	select {
	case n.idle <- c:
	default:
		c.raw.Close()
	}
}

// query is one request that has no effect on the node, on a connection of its own.
func (n *Node) query(ctx context.Context, request func(*api.APIClient) error) error {
	c, err := n.read(ctx, func(c *conn) error { return n.call(ctx, c, request) })
	if err != nil {
		return err
	}
	n.release(c)
	return nil
}

// read runs a request that may be repeated, and returns the connection it ran on. If a reused connection turns out
// to be closed, it is repeated once on a new one. A send never goes through here: the node may have taken it.
func (n *Node) read(ctx context.Context, request func(*conn) error) (*conn, error) {
	c, err := n.connect(ctx)
	if err != nil {
		return nil, err
	}
	err = request(c)
	var timeout net.Error
	if err != nil && c.reused && ctx.Err() == nil && errors.Is(err, ErrUnreachable) &&
		!(errors.As(err, &timeout) && timeout.Timeout()) {
		if c, err = n.dial(ctx); err != nil {
			return nil, err
		}
		err = request(c)
	}
	return c, err
}

func flow(tx *api.Transaction, r **api.TransactionFlowResult_) func(*api.APIClient) error {
	return func(c *api.APIClient) (err error) {
		*r, err = c.TransactionFlow(context.Background(), tx)
		return err
	}
}

// Read runs a getter on the node's own executor: nothing is sent to the network
// and no fee is paid. A getter that throws is ErrGetterFailed. With EnableReadCache and a ctx of a Round, an answer
// already read in that round may be given instead.
func (n *Node) Read(ctx context.Context, source, contract [32]byte, method string, params ...*general.Variant) (*general.Variant, error) {
	tx := NewGetter(source, contract, method, params, time.Now())
	if err := checkInvocation(tx.SmartContract); err != nil {
		return nil, err
	}
	if low, ok := RoundOf(ctx); ok && n.cache != nil && n.latest.Load() > 0 {
		return n.cachedRead(ctx, low, tx, source, contract, method, params)
	}
	return n.runGetter(ctx, tx, contract, method)
}

// runGetter has the node run the getter of tx.
func (n *Node) runGetter(ctx context.Context, tx *api.Transaction, contract [32]byte, method string) (*general.Variant, error) {
	defer meter.Read(ctx, contract, method, time.Now())
	var r *api.TransactionFlowResult_
	if err := n.query(ctx, flow(tx, &r)); err != nil {
		return nil, err
	}
	if err := checkStatus(r.Status); err != nil {
		return nil, err
	}
	return getterValue(r.SmartContractResult_)
}

// ReadSigned runs a getter as a paid transaction, for the getters that read the
// block time (Decision 31). The SendResult is set whenever the node answered.
func (n *Node) ReadSigned(ctx context.Context, from Signer, contract [32]byte, method string, maxFee uint16, params ...*general.Variant) (*general.Variant, SendResult, error) {
	if err := checkMaxFee(maxFee); err != nil {
		return nil, SendResult{}, err
	}
	defer meter.Read(ctx, contract, "paid "+method, time.Now())
	res, err := n.Send(ctx, from, func(innerID uint64) (*api.Transaction, error) {
		return NewCall(from, innerID, contract, method, params, maxFee, time.Now())
	})
	if err != nil {
		return nil, res, err
	}
	if res.Code != 0 {
		return nil, res, fmt.Errorf("%w: status %d: %s", ErrRefused, res.Code, res.Message)
	}
	v, err := getterValue(res.Result)
	return v, res, err
}

func getterValue(v *general.Variant) (*general.Variant, error) {
	if v == nil {
		return nil, badResponse("getter without a value")
	}
	if err := checkVariant(v); err != nil {
		return nil, badResponse("getter value: %v", err)
	}
	if v.VString != nil && strings.HasPrefix(*v.VString, getterErrorPrefix) {
		return nil, fmt.Errorf("%w: %s", ErrGetterFailed, *v.VString)
	}
	return v, nil
}

// Send builds a transaction with an inner id of its own and hands it to the node. Up to the allocator's places are
// in flight at once. build is called first with the id 0, to learn what the call does, and then with its id.
//
// It returns, in this order of certainty:
//   - a SendResult with Code 0: the transaction landed;
//   - a SendResult with another Code: it had no effect. The node refused it, or
//     ran it and the call failed, and then a fee was paid that is not reported;
//   - an *OutcomeUnknownError: it may have landed, or may still;
//   - any other error: it was not handed to the node.
//
// "Not synchronized" and "in progress" answers are retried for up to 120 s with
// the same id and content; after "in progress" only while the chain's last id is
// below it, so that at most one of the copies can land. A call of a subject whose
// earlier transaction may still land takes that transaction's id.
func (n *Node) Send(ctx context.Context, from Signer, build func(innerID uint64) (*api.Transaction, error)) (SendResult, error) {
	if from == nil || build == nil {
		return SendResult{}, errors.New("credits: send without a signer or a transaction")
	}
	source := from.Public()
	probe, err := build(0)
	if err == nil && probe != nil {
		err = checkSend(probe, uint64(probe.ID), source)
	} else if err == nil {
		err = errors.New("credits: incomplete transaction")
	}
	if err != nil {
		return SendResult{}, err
	}
	what, err := contentOf(probe)
	if err != nil {
		return SendResult{}, err
	}
	p := &place{source: source, urgent: isUrgent(ctx), pause: IsPause(ctx), subject: hex.EncodeToString(what.hash[:])}
	if s, ok := ctx.Value(subjectKey{}).(string); ok && s != "" {
		p.subject, p.explicit = s, true
	}
	if err := n.acquire(ctx, p, what); err != nil {
		return SendResult{}, err
	}
	defer n.freePlace(p)

	// reused: the record is of a transaction that may still land
	rec, reused := n.openRecord(p)
	giveBack := func() {
		if reused {
			n.settle(rec, store.InFlightUnknown)
		} else if rec.ID != 0 {
			n.drop(source, rec.ID)
		}
	}
	notSent := func(err error) (SendResult, error) {
		giveBack()
		if reused {
			err = &OutcomeUnknownError{InnerID: rec.ID, Err: err}
		}
		return SendResult{}, err
	}
	last, err := n.lastID(ctx, source)
	if err != nil {
		return notSent(err)
	}
	if reused {
		look, stop := ctx, context.CancelFunc(func() {})
		if p.urgent {
			look, stop = context.WithTimeout(ctx, n.urgentLook)
		}
		f, err := n.lookUp(look, rec, last)
		stop()
		switch {
		case err == nil:
		case p.urgent && ctx.Err() == nil:
			// Token's pause does not wait for the history: a second one is refused by the contract, at the cost of
			// a fee at most
			f = landedOrGone
		default:
			return notSent(err)
		}
		if f == landedOrGone {
			n.settle(rec, store.InFlightDone)
			rec, reused = store.InFlight{}, false
		}
	}
	if !reused {
		id, err := n.newID(p, last)
		if err != nil {
			return SendResult{}, err
		}
		rec = store.InFlight{ID: id, Source: source, Subject: p.subject, AtMs: n.alloc.now().UnixMilli()}
	}
	tx, err := build(rec.ID)
	if err == nil {
		err = checkSend(tx, rec.ID, source)
	}
	if err != nil {
		return notSent(err)
	}
	rec.Contract, rec.Method, rec.Hash, rec.State = what.contract, what.method, what.hash, store.InFlightSending
	if err := n.put(rec); err != nil {
		return notSent(err)
	}

	start := time.Now()
	handed := false // a copy of this call may be in the node's hands
	unknown := func(err error) (SendResult, error) {
		n.settle(rec, store.InFlightUnknown)
		return SendResult{}, &OutcomeUnknownError{InnerID: rec.ID, Err: err}
	}
	// fail keeps an earlier unknown outcome from reading as a plain failure
	fail := func(err error) (SendResult, error) {
		if handed {
			return unknown(err)
		}
		return notSent(err)
	}
	// refused is an answer that says this copy had no effect
	refused := func(r *api.TransactionFlowResult_) (SendResult, error) {
		if reused || handed {
			return unknown(fmt.Errorf("refused: status %d: %s", r.Status.Code, r.Status.Message))
		}
		n.settle(rec, store.InFlightDone)
		return refusal(r), nil
	}
	if isPayment(tx) {
		return n.sendPayment(ctx, rec, tx, reused)
	}
	for {
		// a connection of its own: a pooled one may be dead, after a restart of the node, and a send on it is of
		// unknown outcome
		c, err := n.dial(ctx)
		if err != nil {
			return fail(err)
		}
		var r *api.TransactionFlowResult_
		if err := n.call(ctx, c, flow(tx, &r)); err != nil {
			return unknown(err)
		}
		n.release(c)
		if r.Status == nil {
			return unknown(badResponse("no status"))
		}
		code, message := r.Status.Code, r.Status.Message
		switch {
		case code == 0:
			res, err := toSendResult(r)
			if err != nil {
				return unknown(err)
			}
			n.settle(rec, store.InFlightDone)
			return res, nil
		case code == statusInProgress || strings.Contains(message, "Transaction in progress"):
			handed = true
		case strings.Contains(message, "not syncronized"): // refused before reaching the network
		case strings.Contains(message, "seen before"), strings.Contains(message, "wrong Node behaviour"):
			return unknown(fmt.Errorf("status %d: %s", code, message))
		default:
			return refused(r)
		}

		if time.Since(start)+n.retryDelay >= n.retryFor {
			return refused(r)
		}
		select {
		case <-time.After(n.retryDelay):
		case <-ctx.Done():
			return fail(ctx.Err())
		}
		if handed {
			last, err := n.lastID(ctx, source)
			if err != nil {
				return unknown(err)
			}
			if last >= rec.ID {
				return unknown(fmt.Errorf("the chain's last inner id is now %d: not resent", last))
			}
		}
	}
}

// nextInnerID asks the node; on an error other than a status c is closed.
func (n *Node) nextInnerID(ctx context.Context, c *conn, wallet [32]byte) (uint64, error) {
	var r *api.WalletTransactionsCountGetResult_
	err := n.call(ctx, c, func(a *api.APIClient) (err error) {
		r, err = a.WalletTransactionsCountGet(context.Background(), wallet[:])
		return err
	})
	if err != nil {
		return 0, err
	}
	last := int64(r.LastTransactionInnerId)
	err = checkStatus(r.Status)
	if err == nil && (last < 0 || last >= maxInnerID) {
		err = badResponse("last inner id %d", last)
	}
	if err != nil {
		n.release(c)
		return 0, err
	}
	return uint64(last) + 1, nil
}

// checkSend refuses, before anything is sent, what is not the transaction asked
// for, what the generated code would panic on and a max fee below 0.03 CS.
func checkSend(tx *api.Transaction, innerID uint64, source [32]byte) error {
	if tx == nil || tx.Amount == nil || tx.Balance == nil || tx.Fee == nil {
		return errors.New("credits: incomplete transaction")
	}
	if uint64(tx.ID) != innerID {
		return fmt.Errorf("credits: transaction with inner id %d, not the %d just read", tx.ID, innerID)
	}
	if string(tx.Source) != string(source[:]) {
		return errors.New("credits: transaction of another wallet")
	}
	if tx.SmartContract != nil {
		if tx.SmartContract.ForgetNewState {
			return errors.New("credits: a getter is not sent")
		}
		if err := checkInvocation(tx.SmartContract); err != nil {
			return err
		}
	}
	return checkMaxFee(uint16(tx.Fee.Commission))
}

// CheckMaxFee refuses an encoded max fee the node would read as below what a transaction needs: a process checks
// its configured fee with it at start.
func CheckMaxFee(encoded uint16) error { return checkMaxFee(encoded) }

// checkMaxFee decodes what the node will read, which is not always what was
// configured: EncodeMaxFee gives 0 for 9.99999.
func checkMaxFee(encoded uint16) error {
	if fee := decodeFee(encoded); !(fee >= minSendFee) {
		return fmt.Errorf("%w: it encodes %g CS", ErrMaxFee, fee)
	}
	return nil
}

// decodeFee is csdb::AmountCommission to CS: sign, 5 bits of exponent, 10 of mantissa.
func decodeFee(bits uint16) float64 {
	v := float64(bits&0x3FF) / 1024 * math.Pow10(int(bits>>10&0x1F)-18)
	if bits&0x8000 != 0 {
		return -v
	}
	return v
}

// refusal is the SendResult of an answer with a status other than 0.
func refusal(r *api.TransactionFlowResult_) SendResult {
	res := SendResult{Code: int32(r.Status.Code), Message: r.Status.Message}
	if fee, err := flowFee(r); err == nil {
		res.FeeCS = fee
	}
	return res
}

func toSendResult(r *api.TransactionFlowResult_) (res SendResult, err error) {
	res.Message = r.Status.Message
	if res.FeeCS, err = flowFee(r); err != nil {
		return SendResult{}, err
	}
	if r.ID != nil {
		if res.ID, err = toTxID(r.ID); err != nil {
			return SendResult{}, err
		}
	}
	// like the value, a state id that is not one is left out
	if r.StateId != nil {
		if id, err := toTxID(r.StateId); err == nil {
			res.StateID = id
		}
	}
	// a value that is not well formed is left out: the transaction landed all the same
	if v := r.SmartContractResult_; v != nil && checkVariant(v) == nil {
		res.Result = v
	}
	return res, nil
}

func flowFee(r *api.TransactionFlowResult_) (units.CS, error) {
	total, err := toCS(r.Fee)
	if err != nil {
		return 0, err
	}
	for _, e := range r.ExtraFee {
		if e == nil {
			return 0, badResponse("nil extra fee")
		}
		fee, err := toCS(e.Sum)
		if err != nil {
			return 0, err
		}
		// each is below 2^52 and there are at most maxElementSize of them
		if total += fee; total < 0 || total > 1<<62 {
			return 0, badResponse("fees out of range")
		}
	}
	return total, nil
}
