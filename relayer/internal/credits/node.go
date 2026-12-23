package credits

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"syscall"
	"time"

	"github.com/apache/thrift/lib/go/thrift"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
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
	statusNotFound   = 3
	statusInProgress = 4

	sendRetryFor   = 120 * time.Second
	sendRetryDelay = 5 * time.Second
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

// Node is the client of one node's Thrift API. It is safe for concurrent use:
// sends are serialised, reads are not.
type Node struct {
	addr    string
	timeout time.Duration

	sending chan struct{} // held by the one Send in progress
	idle    chan *conn

	retryFor, retryDelay time.Duration

	// of every connection: the check of the address dialled (nil: any) and the bytes one answer may hold
	control   func(network, address string, c syscall.RawConn) error
	maxAnswer int
}

// Dial makes the client of the node at addr (host:port); it connects on first use.
// timeout bounds the connection and each read and write of the socket: it must be
// longer than the time the node takes to run a transaction, or its outcome is
// unknown.
func Dial(addr string, timeout time.Duration) *Node {
	return &Node{
		addr:       addr,
		timeout:    timeout,
		sending:    make(chan struct{}, 1),
		idle:       make(chan *conn, maxIdle),
		retryFor:   sendRetryFor,
		retryDelay: sendRetryDelay,
		maxAnswer:  maxResponseBytes,
	}
}

// DialStranger is Dial for a node somebody else named: control (net.Dialer.Control) checks the resolved address of
// every connection, reconnects included, and an answer holds at most 64 KiB, enough to read a block. It is not for
// sending.
func DialStranger(addr string, timeout time.Duration, control func(string, string, syscall.RawConn) error) *Node {
	n := Dial(addr, timeout)
	n.control, n.maxAnswer = control, maxStrangerBytes
	return n
}

// conn is one connection: TSocket, buffered, binary.
type conn struct {
	raw    *budgetConn
	client *api.APIClient
}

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
	select {
	case c := <-n.idle:
		return c, nil
	default:
	}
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
	select {
	case n.idle <- c:
	default:
		c.raw.Close()
	}
}

// query is one request on a connection of its own.
func (n *Node) query(ctx context.Context, request func(*api.APIClient) error) error {
	c, err := n.connect(ctx)
	if err != nil {
		return err
	}
	if err := n.call(ctx, c, request); err != nil {
		return err
	}
	n.release(c)
	return nil
}

func flow(tx *api.Transaction, r **api.TransactionFlowResult_) func(*api.APIClient) error {
	return func(c *api.APIClient) (err error) {
		*r, err = c.TransactionFlow(context.Background(), tx)
		return err
	}
}

// Read runs a getter on the node's own executor: nothing is sent to the network
// and no fee is paid. A getter that throws is ErrGetterFailed.
func (n *Node) Read(ctx context.Context, source, contract [32]byte, method string, params ...*general.Variant) (*general.Variant, error) {
	tx := NewGetter(source, contract, method, params, time.Now())
	if err := checkInvocation(tx.SmartContract); err != nil {
		return nil, err
	}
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

// Send builds a transaction with the next inner id of from's wallet and hands it
// to the node. Only one Send runs at a time.
//
// It returns, in this order of certainty:
//   - a SendResult with Code 0: the transaction landed;
//   - a SendResult with another Code: it had no effect. The node refused it, or
//     ran it and the call failed, and then a fee was paid that is not reported;
//   - an *OutcomeUnknownError: it may have landed, or may still;
//   - any other error: it was not handed to the node.
//
// "Not synchronized" and "in progress" answers are retried for up to 120 s. The
// inner id is read again each time; after "in progress" the retry is made only
// while the node still gives the same id, so that at most one of the copies can
// land.
func (n *Node) Send(ctx context.Context, from Signer, build func(innerID uint64) (*api.Transaction, error)) (SendResult, error) {
	if from == nil || build == nil {
		return SendResult{}, errors.New("credits: send without a signer or a transaction")
	}
	select {
	case n.sending <- struct{}{}:
		defer func() { <-n.sending }()
	case <-ctx.Done():
		return SendResult{}, ctx.Err()
	}

	start := time.Now()
	var pending uint64 // the inner id of a transaction of unknown outcome, 0 if none
	// fail keeps an earlier unknown outcome from reading as a plain failure
	fail := func(err error) (SendResult, error) {
		if pending != 0 {
			err = &OutcomeUnknownError{InnerID: pending, Err: err}
		}
		return SendResult{}, err
	}
	for {
		c, err := n.connect(ctx)
		if err != nil {
			return fail(err)
		}
		id, err := n.nextInnerID(ctx, c, from.Public())
		if err != nil {
			return fail(err)
		}
		if pending != 0 && id != pending {
			n.release(c)
			return fail(fmt.Errorf("the node's next inner id is now %d: not resent", id))
		}
		tx, err := build(id)
		if err == nil {
			err = checkSend(tx, id, from.Public())
		}
		if err != nil {
			n.release(c)
			return fail(err)
		}

		unknown := func(err error) (SendResult, error) {
			return SendResult{}, &OutcomeUnknownError{InnerID: id, Err: err}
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
			return res, nil
		case code == statusInProgress || strings.Contains(message, "Transaction in progress"):
			pending = id
		case strings.Contains(message, "not syncronized"): // refused before reaching the network
		case strings.Contains(message, "seen before"), strings.Contains(message, "wrong Node behaviour"):
			return unknown(fmt.Errorf("status %d: %s", code, message))
		case pending != 0:
			return fail(fmt.Errorf("retry refused: status %d: %s", code, message))
		default:
			return refusal(r), nil
		}

		if time.Since(start)+n.retryDelay >= n.retryFor {
			if pending != 0 {
				return fail(fmt.Errorf("status %d: %s", code, message))
			}
			return refusal(r), nil
		}
		select {
		case <-time.After(n.retryDelay):
		case <-ctx.Done():
			return fail(ctx.Err())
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
