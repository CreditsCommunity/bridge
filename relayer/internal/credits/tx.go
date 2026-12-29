package credits

import (
	"context"
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/apache/thrift/lib/go/thrift"
	"golang.org/x/crypto/blake2s"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// The layouts below are those of the node's ci/testnet/fund.py and
// contracts.py; testdata/tx_vectors.json pins them.

// Transaction types of the node's API.
const (
	TxTransfer = 0
	TxDeploy   = 1
	TxExecute  = 2
)

// CurrencyCS is the currency of every transaction.
const CurrencyCS = 1

// User field ids of a transfer.
const (
	UFText      = 1 // the user data a contract's payable receives
	UFDelegated = 5 // a delegation: 1 without limit, 2 withdraw, else the expiry in Unix seconds
)

// csdb::UserField types, in the userFields of an api.Transaction
const (
	ufTypeInteger = 1
	ufTypeString  = 2
)

// getterMaxFee is the max fee of the node's own getter transactions; a getter pays nothing.
const getterMaxFee = 10

// the inner id is signed and stored in 6 bytes
const maxInnerID = 1<<48 - 1

// Signer signs with the node wallet's ed25519 key; keys.NodeKey is one.
type Signer interface {
	Public() [32]byte
	Sign([]byte) []byte
}

// EncodeMaxFee encodes a max fee in CS as csdb::AmountCommission does (the uint16
// bit pattern of fund.py's encode_max_fee). Like the node it has 10 bits of
// mantissa and 5 of exponent, and wraps outside them: it is meant for the fees of
// the configuration. A value that is not a positive finite number is 0.
func EncodeMaxFee(cs float64) uint16 {
	// below 1e-300 the power of ten would be 0
	if !(cs >= 1e-300) || math.IsInf(cs, 1) {
		return 0
	}
	// int() truncates towards zero: this is Python's rounding of the exponent
	exp := math.Log10(cs)
	if exp >= 0 {
		exp += 0.5
	} else {
		exp -= 0.5
	}
	e := int(exp)
	v := cs / math.Pow10(e)
	if v >= 1 {
		v *= 0.1
		e++
	}
	return uint16((e+18)&0x1F)<<10 | uint16(int(math.RoundToEven(v*1024))&0x3FF)
}

// SerializeInvocation is the Thrift binary form of an invocation, which is what
// the signature of a call or a deploy covers.
func SerializeInvocation(sci *api.SmartContractInvocation) ([]byte, error) {
	if err := checkInvocation(sci); err != nil {
		return nil, err
	}
	buf := thrift.NewTMemoryBuffer()
	proto := thrift.NewTBinaryProtocolConf(buf, nil)
	ctx := context.Background()
	if err := sci.Write(ctx, proto); err != nil {
		return nil, fmt.Errorf("credits: serialize invocation: %w", err)
	}
	if err := proto.Flush(ctx); err != nil {
		return nil, fmt.Errorf("credits: serialize invocation: %w", err)
	}
	return buf.Bytes(), nil
}

// checkInvocation refuses the nil pointers on which the generated code panics.
func checkInvocation(sci *api.SmartContractInvocation) error {
	if sci == nil {
		return errors.New("credits: no invocation")
	}
	for i, p := range sci.Params {
		if err := checkVariant(p); err != nil {
			return fmt.Errorf("credits: parameter %d: %w", i, err)
		}
	}
	if d := sci.SmartContractDeploy; d != nil {
		for _, o := range d.ByteCodeObjects {
			if o == nil {
				return errors.New("credits: nil byte code object")
			}
		}
		for _, m := range d.Methods {
			if m == nil {
				return errors.New("credits: nil method description")
			}
		}
	}
	return nil
}

// checkVariant wants exactly one value in v and in every variant inside it.
func checkVariant(v *general.Variant) error {
	if v == nil {
		return errors.New("nil variant")
	}
	if n := v.CountSetFieldsVariant(); n != 1 {
		return fmt.Errorf("variant with %d values", n)
	}
	for _, list := range [][]*general.Variant{v.VArray, v.VList, v.VSet} {
		for _, e := range list {
			if err := checkVariant(e); err != nil {
				return err
			}
		}
	}
	for key, value := range v.VMap {
		if err := checkVariant(key); err != nil {
			return err
		}
		if err := checkVariant(value); err != nil {
			return err
		}
	}
	return nil
}

// NewCall makes a signed contract call that changes state.
func NewCall(k Signer, innerID uint64, contract [32]byte, method string, params []*general.Variant, maxFee uint16, now time.Time) (*api.Transaction, error) {
	if method == "" {
		return nil, errors.New("credits: call without a method")
	}
	tx := newTransaction([32]byte{}, contract, TxExecute, maxFee, now)
	tx.SmartContract = invocation(method, params)
	if err := signInvocation(k, innerID, tx); err != nil {
		return nil, err
	}
	return tx, nil
}

// NewGetter makes the unsigned transaction that runs a getter on the node's own
// executor: nothing reaches consensus and no fee is paid. The source is any wallet.
// The params must come from the V functions (they are not checked here).
func NewGetter(source, contract [32]byte, method string, params []*general.Variant, now time.Time) *api.Transaction {
	tx := newTransaction(source, contract, TxExecute, EncodeMaxFee(getterMaxFee), now)
	tx.Signature = make([]byte, ed25519.SignatureSize)
	tx.SmartContract = invocation(method, params)
	tx.SmartContract.ForgetNewState = true
	return tx
}

// NewDeploy makes a signed contract deployment and returns it with the address of
// the new contract, blake2s(deployer, inner id, byte code in the order of bc). The
// node wants a source that is not empty but does not check it against the byte code.
func NewDeploy(k Signer, innerID uint64, source string, bc []*general.ByteCodeObject, tokenStandard int32, maxFee uint16, now time.Time) (*api.Transaction, [32]byte, error) {
	var address [32]byte
	fail := func(err error) (*api.Transaction, [32]byte, error) { return nil, [32]byte{}, err }
	if k == nil {
		return fail(errors.New("credits: no signer"))
	}
	if source == "" {
		return fail(errors.New("credits: deploy without a source"))
	}
	if len(bc) == 0 {
		return fail(errors.New("credits: deploy without byte code"))
	}
	public := k.Public()
	id := le(innerID, 8)[:6]
	preimage := append(append([]byte(nil), public[:]...), id...)
	for _, o := range bc {
		if o == nil || o.Name == "" || len(o.ByteCode) == 0 {
			return fail(errors.New("credits: deploy with an empty class"))
		}
		preimage = append(preimage, o.ByteCode...)
	}
	address = blake2s.Sum256(preimage)
	tx := newTransaction([32]byte{}, address, TxDeploy, maxFee, now)
	tx.SmartContract = invocation("", nil)
	tx.SmartContract.SmartContractDeploy = &api.SmartContractDeploy{
		SourceCode: source, ByteCodeObjects: bc, TokenStandard: tokenStandard,
	}
	if err := signInvocation(k, innerID, tx); err != nil {
		return fail(err)
	}
	return tx, address, nil
}

// NewTransfer makes a signed CS transfer without user data.
func NewTransfer(k Signer, innerID uint64, target [32]byte, amount units.CS, maxFee uint16, now time.Time) (*api.Transaction, error) {
	tx := newTransaction([32]byte{}, target, TxTransfer, maxFee, now)
	if err := setAmount(tx, amount); err != nil {
		return nil, err
	}
	// signed form of "no user field": a count of 0
	if err := sign(k, innerID, tx, []byte{0}); err != nil {
		return nil, err
	}
	return tx, nil
}

// NewTextTransfer makes a signed CS transfer with a text user field, the only way
// to reach a contract's payable.
func NewTextTransfer(k Signer, innerID uint64, target [32]byte, amount units.CS, text []byte, maxFee uint16, now time.Time) (*api.Transaction, error) {
	if len(text) == 0 || uint64(len(text)) > math.MaxInt32 {
		return nil, errors.New("credits: text transfer without text or with too much of it")
	}
	tx := newTransaction([32]byte{}, target, TxTransfer, maxFee, now)
	if err := setAmount(tx, amount); err != nil {
		return nil, err
	}
	value := append(le(uint64(len(text)), 4), text...)
	tx.UserFields = userField(UFText, ufTypeString, value)
	if err := sign(k, innerID, tx, append([]byte{1}, value...)); err != nil {
		return nil, err
	}
	return tx, nil
}

// NewDelegation makes a signed delegation of amount to target (end-to-end tests).
// The expiry is in Unix seconds; 1 delegates without limit and 2 withdraws.
func NewDelegation(k Signer, innerID uint64, target [32]byte, amount units.CS, expiry uint64, maxFee uint16, now time.Time) (*api.Transaction, error) {
	if expiry == 0 {
		return nil, errors.New("credits: delegation without an expiry")
	}
	tx := newTransaction([32]byte{}, target, TxTransfer, maxFee, now)
	if err := setAmount(tx, amount); err != nil {
		return nil, err
	}
	value := le(expiry, 8)
	tx.UserFields = userField(UFDelegated, ufTypeInteger, value)
	if err := sign(k, innerID, tx, append([]byte{1}, value...)); err != nil {
		return nil, err
	}
	return tx, nil
}

// VString is a String parameter.
func VString(s string) *general.Variant { return &general.Variant{VString: &s} }

// VLong is a long parameter.
func VLong(n int64) *general.Variant { return &general.Variant{VLong: &n} }

// VBool is a boolean parameter.
func VBool(b bool) *general.Variant { return &general.Variant{VBoolean: &b} }

// VInt is an int parameter.
func VInt(n int32) *general.Variant { return &general.Variant{VInt: &n} }

// VDecimal is a BigDecimal parameter, given in decimal notation.
func VDecimal(s string) *general.Variant { return &general.Variant{VBigDecimal: &s} }

// newTransaction sets what every transaction has. The signing functions replace
// the source with the signer's key.
func newTransaction(source, target [32]byte, txType api.TransactionType, maxFee uint16, now time.Time) *api.Transaction {
	return &api.Transaction{
		Source:  source[:],
		Target:  target[:],
		Amount:  &general.Amount{},
		Balance: &general.Amount{},
		// the encoding has 15 bits, so the API's signed field holds it
		Fee:          &api.AmountCommission{Commission: int16(maxFee)},
		Currency:     CurrencyCS,
		TimeCreation: api.Time(now.UnixMilli()),
		Type:         txType,
	}
}

// invocation sets every field that is not optional, so that the bytes equal those
// of the reference implementation.
func invocation(method string, params []*general.Variant) *api.SmartContractInvocation {
	return &api.SmartContractInvocation{
		Method:        method,
		Params:        params,
		UsedContracts: []general.Address{},
		Version:       1,
	}
}

func setAmount(tx *api.Transaction, amount units.CS) error {
	// CS.Amount panics outside the node's int32 integral part
	if amount < 0 || amount.WholeCS() > math.MaxInt32 {
		return fmt.Errorf("credits: amount %s CS out of range", amount)
	}
	tx.Amount.Integral, tx.Amount.Fraction = amount.Amount()
	return nil
}

// signInvocation signs a call or a deploy: the invocation is its one user field.
func signInvocation(k Signer, innerID uint64, tx *api.Transaction) error {
	code, err := SerializeInvocation(tx.SmartContract)
	if err != nil {
		return err
	}
	fields := append([]byte{1}, le(uint64(len(code)), 4)...)
	return sign(k, innerID, tx, append(fields, code...))
}

// sign sets the inner id, the source and the signature of tx. The signed bytes
// are those of Transaction::to_byte_stream_for_sig with source and target given
// as public keys; fields is the signed form of the user fields.
func sign(k Signer, innerID uint64, tx *api.Transaction, fields []byte) error {
	if k == nil {
		return errors.New("credits: no signer")
	}
	if innerID > maxInnerID {
		return fmt.Errorf("credits: inner id %d does not fit in 48 bits", innerID)
	}
	public := k.Public()
	tx.ID = api.TransactionInnerId(innerID)
	tx.Source = public[:]

	msg := le(innerID, 8)[:6]
	msg = append(msg, tx.Source...)
	msg = append(msg, tx.Target...)
	msg = append(msg, le(uint64(uint32(tx.Amount.Integral)), 4)...)
	msg = append(msg, le(uint64(tx.Amount.Fraction), 8)...)
	msg = append(msg, le(uint64(uint16(tx.Fee.Commission)), 2)...)
	msg = append(msg, CurrencyCS)
	msg = append(msg, fields...)

	tx.Signature = k.Sign(msg)
	if len(tx.Signature) != ed25519.SignatureSize {
		return fmt.Errorf("credits: signature of %d bytes", len(tx.Signature))
	}
	return nil
}

// userField is the API form of one user field: flag 0, count 1, id, type, value.
func userField(id uint32, fieldType byte, value []byte) []byte {
	out := append([]byte{0, 1}, le(uint64(id), 4)...)
	out = append(out, fieldType)
	return append(out, value...)
}

// le is the little-endian form of the low n bytes of v (n <= 8).
func le(v uint64, n int) []byte {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	return append([]byte(nil), b[:n]...)
}
