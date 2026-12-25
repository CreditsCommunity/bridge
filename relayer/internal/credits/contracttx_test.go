package credits

import (
	"bytes"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// row is a transaction of the history of `contract`, sent by a user to it.
func row(seq int64, typ api.TransactionType) *api.SealedTransaction {
	s := sealed()
	s.ID = &api.TransactionId{PoolSeq: seq}
	s.Trxn.Type = typ
	s.Trxn.Target = contract[:]
	s.Trxn.SmartContract = nil
	return s
}

func callRow(seq int64, state api.SmartOperationState, stateSeq int64, params ...*general.Variant) *api.SealedTransaction {
	s := row(seq, api.TransactionType_TT_ContractCall)
	s.Trxn.SmartContract = &api.SmartContractInvocation{Method: "burnForEvm", Params: params}
	info := &api.SmartExecutionTransInfo{Method: "burnForEvm", Params: []*general.Variant{}, State: state}
	if stateSeq > 0 {
		info.StateTransaction = &api.TransactionId{PoolSeq: stateSeq}
	}
	s.Trxn.SmartInfo = &api.SmartTransInfo{VSmartExecution: info}
	return s
}

// stateRow is the new state the network wrote for the call in block start.
func stateRow(seq, start int64, success bool) *api.SealedTransaction {
	s := row(seq, api.TransactionType_TT_ContractState)
	s.Trxn.Source = contract[:]
	s.Trxn.SmartInfo = &api.SmartTransInfo{VSmartState: &api.SmartStateTransInfo{Success: success,
		ExecutionFee: &general.Amount{}, StartTransaction: &api.TransactionId{PoolSeq: start}}}
	return s
}

func page(t *testing.T, rows ...*api.SealedTransaction) []ContractTx {
	t.Helper()
	h := newStub(t)
	h.contracts = &api.TransactionsGetResult_{Status: ok(), Transactions: rows}
	txs, err := dial(h).ContractTxs(ctx, contract, 0, 100)
	if err != nil || len(txs) != len(rows) {
		t.Fatal(len(txs), err)
	}
	return txs
}

// G1 I-1: a failed call followed by an equal successful one; the state
// transaction of each comes two blocks after its call.
func TestContractTxsFailedCallThenEqualSuccessful(t *testing.T) {
	x := VLong(5)
	txs := page(t,
		stateRow(152, 150, true), callRow(150, api.SmartOperationState_SOS_Success, 152, x),
		stateRow(102, 100, false), callRow(100, api.SmartOperationState_SOS_Failed, 102, x))
	good, failed := txs[1], txs[3]
	if good.Kind != KindCall || good.State != StateSuccess || good.StateTx != (TxID{Seq: 152}) || !good.Succeeded() {
		t.Fatal(good)
	}
	if failed.State != StateFailed || failed.Succeeded() {
		t.Fatal(failed)
	}
	if good.Method != failed.Method || good.Target != contract {
		t.Fatal(good, failed)
	}
	st := txs[0]
	if st.Kind != KindState || !st.Success || st.StartTx != (TxID{Seq: 150}) || st.Method != "" || st.Succeeded() {
		t.Fatal(st)
	}
	if txs[2].Success {
		t.Fatal(txs[2])
	}
}

func TestContractTxsStateRowBeatsNodeMemory(t *testing.T) {
	txs := page(t, stateRow(12, 10, true), callRow(10, api.SmartOperationState_SOS_Failed, 0),
		stateRow(9, 7, false), callRow(7, api.SmartOperationState_SOS_Success, 9))
	if !txs[1].Succeeded() || txs[1].StateTx != (TxID{Seq: 12}) {
		t.Fatal(txs[1])
	}
	if txs[3].State != StateFailed || txs[3].Succeeded() {
		t.Fatal(txs[3])
	}
}

func TestContractTxsNodeState(t *testing.T) {
	token := row(30, api.TransactionType_TT_TokenTransfer)
	token.Trxn.SmartContract = &api.SmartContractInvocation{Method: "transfer"}
	token.Trxn.SmartInfo = &api.SmartTransInfo{VTokenTransfer: &api.TokenTransferTransInfo{Sender: key32(1), Receiver: key32(2),
		State: api.SmartOperationState_SOS_Success, StateTransaction: &api.TransactionId{PoolSeq: 32}}}
	deploy := row(20, api.TransactionType_TT_ContractDeploy)
	deploy.Trxn.SmartContract = &api.SmartContractInvocation{}
	deploy.Trxn.SmartInfo = &api.SmartTransInfo{VSmartDeploy: &api.SmartDeployTransInfo{
		State: api.SmartOperationState_SOS_Success, StateTransaction: &api.TransactionId{PoolSeq: 21}}}
	txs := page(t, token, deploy,
		callRow(5, api.SmartOperationState_SOS_Success, 0), callRow(4, api.SmartOperationState_SOS_Pending, 0))
	if !txs[0].Succeeded() || txs[0].Method != "transfer" || txs[0].StateTx != (TxID{Seq: 32}) {
		t.Fatal(txs[0])
	}
	if txs[1].Kind != KindDeploy || txs[1].Method != "" || txs[1].State != StateSuccess || txs[1].Succeeded() {
		t.Fatal(txs[1])
	}
	// without the block of its state a success is not yet one
	if txs[2].State != StateSuccess || txs[2].Succeeded() || txs[3].State != StatePending || txs[3].Succeeded() {
		t.Fatal(txs[2], txs[3])
	}
}

func TestContractTxsPayableTransfer(t *testing.T) {
	s := row(40, api.TransactionType_TT_ContractReplenish)
	s.Trxn.Amount = &general.Amount{Integral: 100, Fraction: 1_500_000_000_001}
	s.Trxn.UserFields = []byte("bond")
	s.Trxn.SmartInfo = &api.SmartTransInfo{VSmartExecution: &api.SmartExecutionTransInfo{Method: "payable",
		Params: []*general.Variant{{VAmount: s.Trxn.Amount}}, State: api.SmartOperationState_SOS_Success,
		StateTransaction: &api.TransactionId{PoolSeq: 42}}}
	x := page(t, s)[0]
	if x.Kind != KindTransfer || x.Amount != (general.Amount{Integral: 100, Fraction: 1_500_000_000_001}) ||
		string(x.UserFields) != "bond" || x.Target != contract || x.State != StateSuccess ||
		x.StateTx != (TxID{Seq: 42}) || x.Method != "" || x.Params != nil || x.Succeeded() || x.Malformed {
		t.Fatal(x)
	}
}

// only the contract writes its state, and a kind the client does not know is no call
func TestContractTxsForgedAndUnknownRows(t *testing.T) {
	forged := stateRow(12, 10, true)
	forged.Trxn.Source = key32(2)
	unknown := callRow(11, api.SmartOperationState_SOS_Success, 13)
	unknown.Trxn.Type = api.TransactionType_TT_Other
	txs := page(t, forged, unknown, callRow(10, api.SmartOperationState_SOS_Failed, 0))
	for _, x := range txs[:2] {
		if x.Kind != KindUnknown || x.Success || x.Method != "" || x.Params != nil || x.Succeeded() {
			t.Fatal(x)
		}
	}
	if txs[2].Succeeded() || txs[2].State != StateFailed {
		t.Fatal(txs[2])
	}
}

// G1 I-2: one hostile transaction marks its own row only. Go cannot write an
// empty union, so these rows do not go over the wire.
func TestContractTxsHostileRowKeepsPage(t *testing.T) {
	ok := api.SmartOperationState_SOS_Success
	many := make([]*general.Variant, maxRowValues+1)
	for i := range many {
		many[i] = VLong(1)
	}
	half := VString(strings.Repeat("a", maxRowBytes/2+1))
	payment := row(50, api.TransactionType_TT_ContractReplenish)
	payment.Trxn.UserFields = bytes.Repeat([]byte{1}, maxRowBytes+1)
	negative := callRow(50, ok, 51)
	negative.Trxn.Amount = &general.Amount{Integral: -1}
	noInvocation := row(50, api.TransactionType_TT_ContractCall)
	noState := row(50, api.TransactionType_TT_ContractState)
	noState.Trxn.Source = contract[:]
	for i, hostile := range []*api.SealedTransaction{
		callRow(50, ok, 51, &general.Variant{}),
		callRow(50, ok, 51, nil),
		callRow(50, ok, 51, &general.Variant{VArray: []*general.Variant{{}}}),
		callRow(50, ok, 51, many...),
		callRow(50, ok, 51, half, half),
		payment, negative, noInvocation, noState,
	} {
		txs, err := contractTxs(contract, []*api.SealedTransaction{callRow(60, ok, 61), hostile, callRow(40, ok, 41)})
		if err != nil || len(txs) != 3 || !txs[0].Succeeded() || !txs[2].Succeeded() {
			t.Fatal(i, txs, err)
		}
		x := txs[1]
		if !x.Malformed || x.ID != (TxID{Seq: 50}) || x.Source == ([32]byte{}) || x.Kind != KindUnknown || x.Method != "" ||
			x.Params != nil || x.UserFields != nil || x.Succeeded() {
			t.Fatal(i, x)
		}
	}
}

// the node reads arguments nested up to 64 deep; the client must read them too
func TestContractTxsDeepParamsOnTheWire(t *testing.T) {
	deep := VLong(1)
	for i := 0; i < 63; i++ {
		deep = &general.Variant{VArray: []*general.Variant{deep}}
	}
	s := api.SmartOperationState_SOS_Success
	txs := page(t, callRow(3, s, 4), callRow(2, s, 3, deep), callRow(1, s, 2))
	if !txs[0].Succeeded() || !txs[2].Succeeded() {
		t.Fatal(txs)
	}
}

func TestSendResultStateID(t *testing.T) {
	h := newStub(t)
	a := answer(0, "Success: ")
	a.ID = &api.TransactionId{PoolSeq: 7, Index: 1}
	a.StateId = &api.TransactionId{PoolSeq: 9, Index: 2}
	v := VLong(1)
	a.SmartContractResult_ = v
	h.answers = []*api.TransactionFlowResult_{a}
	_, r, err := dial(h).ReadSigned(ctx, key, contract, "getTime", EncodeMaxFee(0.1))
	if err != nil || r.ID != (TxID{Seq: 7, Index: 1}) || r.StateID != (TxID{Seq: 9, Index: 2}) {
		t.Fatal(r, err)
	}
}

// A state row carries what the call returned, when it is a short string: the contracts' answers are.
func TestContractTxReturnValue(t *testing.T) {
	long := strings.Repeat("x", 257)
	number := int64(1)
	// the longest answer of a batch call: a line for each of its 16 entries (spec 5.4)
	batch := strings.Repeat("signature\n", 15) + "signature"
	for want, v := range map[string]*general.Variant{
		"ok 1 0": VString("ok 1 0"), "": nil, batch: VString(batch),
	} {
		s := stateRow(2, 1, true)
		s.Trxn.SmartInfo.VSmartState.ReturnValue = v
		if got, err := toContractTx(s); err != nil || got.Return != want {
			t.Errorf("%q, %v, want %q", got.Return, err, want)
		}
	}
	for _, v := range []*general.Variant{VString(long), {VLong: &number}, {}} {
		s := stateRow(2, 1, true)
		s.Trxn.SmartInfo.VSmartState.ReturnValue = v
		if got, err := toContractTx(s); err != nil || got.Return != "" || got.Malformed {
			t.Errorf("%q, %v, malformed %v", got.Return, err, got.Malformed)
		}
	}
}
