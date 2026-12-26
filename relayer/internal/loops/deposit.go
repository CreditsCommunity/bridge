package loops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	// Mint takes a deposit id below the vault view's nextDepositId + depositAhead and below mintedBelow +
	// depositWindow (spec 5.5b).
	depositAhead  = 4096
	depositWindow = 256
	// maxDeposit is the largest amount Mint and Token take (the vault's largest cap), in 10^-6 USDC.
	maxDeposit = 1_000_000_000_000
	// reportWindowMs is the time after a mint in which a signature counts for participation.
	reportWindowMs = 600_000
	// reportScan bounds the ids one ReportMintStep looks at.
	reportScan = 512

	// curNextMintToReport is the lowest deposit id whose mint record is not archived yet.
	curNextMintToReport = "nextMintToReport"
)

// deposit is what the relayer keeps of a finalized Deposit log, to check Mint's order against.
type deposit struct {
	CreditsTo  [32]byte `json:"creditsTo"`
	Amount     string   `json:"amount"` // 10^-6 USDC, as large as the log says
	MaxCsPrice string   `json:"maxCsPrice"`
	TxHash     [32]byte `json:"txHash"`
	Block      uint64   `json:"block"`
}

func depositReport(id uint64) string { return "deposit/" + strconv.FormatUint(id, 10) }

// keepDeposit stores the deposit once; a finalized deposit never changes, so another one for the id is an error.
func (e *Env) keepDeposit(d evm.Deposit) (same bool, err error) {
	data, err := json.Marshal(deposit{d.CreditsTo, d.Amount.String(), d.MaxCsPrice.String(), d.TxHash, d.Block})
	if err != nil {
		return false, fmt.Errorf("loops: %w", err)
	}
	old, ok, err := e.Store.Report(depositReport(d.ID))
	if err != nil {
		return false, fmt.Errorf("loops: %w", err)
	}
	if ok {
		return string(old) == string(data), nil
	}
	if err := e.Store.PutReport(depositReport(d.ID), data); err != nil {
		return false, fmt.Errorf("loops: %w", err)
	}
	return true, nil
}

// mintFact is the Mint of a deposit; wrong adds one unit (fault wrong-mint). A deposit no certificate takes is an
// error: the vault refuses each of these, so one means a broken or lying source.
func mintFact(d evm.Deposit, wrong bool) (cert.Fact, error) {
	switch {
	case d.Amount.Sign() <= 0 || d.Amount.Cmp(big.NewInt(maxDeposit)) > 0:
		return cert.Fact{}, fmt.Errorf("amount %s", d.Amount)
	case d.CreditsTo == [32]byte{}:
		return cert.Fact{}, errors.New("creditsTo is zero, the EXCHANGE account")
	case !d.MaxCsPrice.IsUint64():
		return cert.Fact{}, fmt.Errorf("maxCsPrice %s", d.MaxCsPrice)
	}
	amount := d.Amount.Int64()
	if wrong {
		amount++
	}
	return cert.NewMint(d.ID, d.CreditsTo, units.CsUSDC(amount), cert.ClampMaxPrice(d.MaxCsPrice.Uint64()), d.TxHash)
}

// depositRun is what one DepositStep works with.
type depositRun struct {
	vaultNext   uint64 // the vault's nextDepositId at the finalized block
	viewNext    uint64 // of Mint's vault view
	mintedBelow uint64
	deepMs      int64
	cursor      uint64
	advancing   bool // every id from the cursor on is minted deep so far
	sign        bool // unminted deposits may be signed
	records     *mintPages
}

// DepositStep signs the Mint of each finalized deposit not yet minted (spec 7.3): ids in order, none skipped, within
// Mint's window. A minted one is compared with the deposit, also while nothing may be signed; one of other data goes
// to the open differing mints, which ReportMintStep reports. The cursor passes an id once it is minted deep.
func DepositStep(ctx context.Context, e *Env) error {
	deepMs, ok, err := e.deepTimeMs(ctx)
	if err != nil {
		return err
	}
	// minted deposits are compared whatever may be signed
	if !ok || e.Finalized == nil || e.Ten.Mint == nil {
		return nil
	}
	fin := e.Finalized.Number.Uint64()
	values, err := e.Vault.Values(ctx, fin)
	if err != nil {
		return e.evmError(err)
	}
	cursor, err := e.Store.Cursor(store.CurNextDeposit)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	scanFrom, err := e.Store.Cursor(store.CurPolygonScanFrom)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if values.NextDepositID <= cursor {
		// no deposit up to fin waits: the next one is in a later block
		if values.NextDepositID == cursor && fin+1 > scanFrom {
			if err := e.Store.SetCursor(store.CurPolygonScanFrom, fin+1); err != nil {
				return fmt.Errorf("loops: %w", err)
			}
		}
		return nil
	}
	run := &depositRun{vaultNext: values.NextDepositID, deepMs: deepMs, cursor: cursor, advancing: true,
		records: e.mintPages(),
		sign:    e.CanSign(cert.Mint, false) && e.View.RegistryState == "Normal" && e.View.MintMismatch == nil}
	// before the first vault view Mint's nextDepositId is 0
	view, _, err := e.Ten.Mint.VaultView(ctx)
	if err != nil && !errors.Is(err, contracts.ErrNoRecord) {
		return fmt.Errorf("loops: %w", err)
	}
	run.viewNext = view.NextDepositID
	if run.mintedBelow, err = e.Ten.Mint.MintedBelow(ctx); err != nil {
		return fmt.Errorf("loops: %w", err)
	}

	vault := vaultAddress(e)
	window := max(e.Cfg.Polygon.LogWindow, 1)
	expected := cursor
	// window by window, so that a range the sources do not agree on holds up only what is in it and after it
	for from := max(scanFrom, e.Cfg.Polygon.VaultDeployBlock); from <= fin && expected < run.vaultNext; {
		to := from + min(window-1, fin-from)
		found, err := e.Polygon.Deposits(ctx, vault, from, to, window)
		if err != nil {
			return e.evmError(err)
		}
		batch, err := evm.ContiguousFrom(found, expected)
		if errors.Is(err, evm.ErrGap) {
			e.alarm(AlarmDepositGap, "from", expected, "error", err)
		}
		if err != nil {
			return e.evmError(err)
		}
		for _, d := range batch {
			stop, err := e.deposit(ctx, run, d)
			if stop || err != nil {
				return err
			}
			expected++
		}
		from = to + 1
	}
	if expected < run.vaultNext {
		e.alarm(AlarmDepositGap, "from", expected, "vaultNextDepositId", run.vaultNext)
		return fmt.Errorf("loops: %w: deposit %d is in no log", evm.ErrGap, expected)
	}
	return nil
}

// deposit handles one deposit; stop ends the step: this one and every later one wait.
func (e *Env) deposit(ctx context.Context, run *depositRun, d evm.Deposit) (stop bool, err error) {
	if d.ID >= run.vaultNext {
		e.alarm(AlarmDepositInvalid, "depositId", d.ID, "vaultNextDepositId", run.vaultNext)
		return true, nil
	}
	same, err := e.keepDeposit(d)
	if err != nil {
		return true, err
	}
	if !same {
		e.alarm(AlarmDepositInvalid, "depositId", d.ID, "error", "not the deposit seen before")
		run.advancing = false
		return false, nil
	}
	rec, err := run.records.record(ctx, d.ID)
	if err != nil {
		return true, fmt.Errorf("loops: %w", err)
	}
	// An evicted record (2) keeps no hash: what was minted is then only in the mint call of Mint's history and in the
	// archived records, which the watchdog compares (check mint-hash, Task 26).
	if rec.Status == 1 {
		if err := e.compare(run, d, rec); err != nil {
			return true, err
		}
	}
	evicted, err := e.evictedDeep(ctx, d.ID, rec.Status)
	if err != nil {
		return true, err
	}
	if rec.Status == 1 || rec.Status == 2 {
		// every evicted record is dated, also behind one the cursor stays on
		if run.advancing = run.advancing && (evicted || rec.Status == 1 && rec.TimeMs <= run.deepMs); !run.advancing {
			return false, nil
		}
		if err := e.Store.SetCursor(store.CurNextDeposit, d.ID+1); err != nil {
			return true, fmt.Errorf("loops: %w", err)
		}
		if err := e.Store.SetCursor(store.CurPolygonScanFrom, d.Block); err != nil {
			return true, fmt.Errorf("loops: %w", err)
		}
		return false, nil
	}
	run.advancing = false
	limit := e.View.BlockDepositLimit
	if d.ID >= run.viewNext+depositAhead || d.ID >= run.mintedBelow+depositWindow ||
		e.View.Blocked && limit != nil && d.ID >= *limit {
		return true, nil
	}
	if !run.sign {
		return false, nil
	}
	f, err := mintFact(d, e.Faults.Has(faults.WrongMint))
	if err != nil {
		e.alarm(AlarmDepositInvalid, "depositId", d.ID, "error", err)
		return false, nil
	}
	err = e.Store.RecordMint(d.ID, f.StructHash(e.bridge()))
	if err == nil {
		err = e.Pipe.Sign(ctx, pipeline.Item{Fact: f, Targets: []cert.Target{cert.TargetMint}})
	}
	switch {
	case errors.Is(err, store.ErrConflict):
		e.alarm(AlarmCertConflict, "depositId", d.ID, "error", err)
		return false, nil
	case errors.Is(err, pipeline.ErrQueueFull):
		return true, nil
	case err != nil:
		return true, fmt.Errorf("loops: mint %d: %w", d.ID, err)
	}
	return false, nil
}

// evictedDeep reports that the record of a mint, read with status, is evicted since a deep block: an eviction read at
// the head can be of a block that is replaced. No time says when it was, so it counts from the head of its first
// reading, again after an uncertain block or a restart.
func (e *Env) evictedDeep(ctx context.Context, id uint64, status uint8) (bool, error) {
	if status != 2 {
		delete(e.evictedAt, id)
		return false, nil
	}
	seq, ok := e.evictedAt[id]
	if ok && seq > e.Health.LastUncertain {
		return e.Health.SafeToSign(seq), nil
	}
	info, err := e.Chain.Sync(ctx)
	if err != nil {
		return false, fmt.Errorf("loops: %w", err)
	}
	if e.evictedAt == nil {
		e.evictedAt = map[uint64]int64{}
	}
	e.evictedAt[id] = info.LastBlock
	return false, nil
}

// compare checks a minted deposit against its record. A difference, which only a colluding threshold or a relayer
// reading other data can make, is kept as an open differing mint; with a full list the cursor stays on it.
func (e *Env) compare(run *depositRun, d evm.Deposit, rec contracts.MintRecord) error {
	f, err := mintFact(d, e.Faults.Has(faults.WrongMint))
	var own [32]byte
	if err != nil {
		// nothing to sign and nothing that could be right
		e.alarm(AlarmDepositInvalid, "depositId", d.ID, "error", err)
	} else if own = f.StructHash(e.bridge()); own == rec.Hash {
		return nil
	}
	held, err := e.differs(d.ID, rec.Hash, own)
	if !held {
		run.advancing = false
	}
	return err
}

// differs raises the critical alarm of a mint of other data than the deposit's and keeps it in the open list.
func (e *Env) differs(id uint64, minted, own [32]byte) (held bool, err error) {
	e.alarm(AlarmMintDiffers, "critical", true, "depositId", id, "minted", hexHash(minted), "own", hexHash(own))
	if held, err = e.addOpenMint(id, minted, own); err != nil {
		return false, fmt.Errorf("loops: open mint %d: %w", id, err)
	}
	return held, nil
}

func hexHash(h [32]byte) string { return hexutil.Encode(h[:]) }

// ReportMintStep reports to Mint this relayer's signature of a mint whose record lacks it, once and within 10 minutes
// of the mint, for participation (spec 7.3 step 5): for a mint it had not signed, a signature made for the report
// alone, once the mint is deep and matches the finalized deposit. It also archives every mint record once those are
// over (Task 29), and works through the open differing mints, whose reports are the witness (spec 5.5b).
func ReportMintStep(ctx context.Context, e *Env) error {
	deepMs, ok, err := e.deepTimeMs(ctx)
	if err != nil {
		return err
	}
	if !ok || e.Finalized == nil || e.Ten.Mint == nil {
		return nil
	}
	return errors.Join(e.scanMints(ctx, deepMs), e.reportOpenMints(ctx, deepMs))
}

func (e *Env) scanMints(ctx context.Context, deepMs int64) error {
	values, err := e.Vault.Values(ctx, e.Finalized.Number.Uint64())
	if err != nil {
		return e.evmError(err)
	}
	cursor, err := e.Store.Cursor(curNextMintToReport)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	list, err := e.mintList()
	if err != nil {
		return err
	}
	advancing := true
	var errs []error
	var reports []participation // sent together after the scan
	records := e.mintPages()
	for id := cursor; id < min(values.NextDepositID, cursor+reportScan); id++ {
		done := listed(list, id) // the open list deals with it
		if !done {
			if done, err = e.reportMint(ctx, records, id, deepMs, &reports); err != nil {
				errs = append(errs, fmt.Errorf("loops: report of mint %d: %w", id, err))
			}
		}
		if advancing = advancing && done; advancing {
			if err := e.Store.SetCursor(curNextMintToReport, id+1); err != nil {
				return fmt.Errorf("loops: %w", err)
			}
		}
	}
	return errors.Join(append(errs, e.participate(ctx, reports))...)
}

// reportMint handles one deposit id; done means the scan has nothing left to do for it. A report that is due is added
// to reports.
func (e *Env) reportMint(ctx context.Context, records *mintPages, id uint64, deepMs int64,
	reports *[]participation) (done bool, err error) {
	if _, _, final, ok, err := e.Store.Record("mints", id); err != nil || ok && final {
		return err == nil, err
	}
	rec, err := records.record(ctx, id)
	if err != nil {
		return false, err
	}
	if evicted, err := e.evictedDeep(ctx, id, rec.Status); err != nil || rec.Status != 1 {
		if err == nil && evicted {
			err = e.dropSentNote(id)
		}
		return evicted, err
	}
	mine, signed, err := e.signed(cert.Mint, strconv.FormatUint(id, 10))
	if err != nil {
		return false, err
	}
	own := mine.Hash
	if !signed {
		// compared with the deposit DepositStep kept; without it the id waits
		f, ok, err := e.ownMint(id)
		if err != nil || !ok {
			return false, err
		}
		own = [32]byte{}
		if f.Fields != nil {
			own = f.StructHash(e.bridge())
		}
	}
	if own != rec.Hash {
		return e.differs(id, rec.Hash, own)
	}
	over := e.View.NowMs-rec.TimeMs > reportWindowMs
	// only a deep mint: the mask read is then that of the mint itself and every signature it carried
	if _, member := e.Self.MemberIndex[cert.TargetMint]; member && !over && rec.TimeMs <= deepMs {
		var f cert.Fact
		sig, ok := mine.Sig, true
		if signed {
			if f, err = cert.Parse(cert.Mint, mine.Fields, mine.Payload); err == nil {
				sig, err = e.ownSig(mine, f)
			}
		} else {
			// too late to sign it for the mint, not to have verified it: the signature goes to Mint's record only
			f, sig, ok, err = e.witnessSig(id, own)
		}
		if err == nil && ok {
			err = e.prepare(rec, f, sig, reports)
		}
		if err != nil {
			return false, err
		}
	}
	if !over || rec.TimeMs > deepMs {
		return false, nil
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return false, err
	}
	if err := e.dropSentNote(id); err != nil {
		return false, err
	}
	return true, e.Store.PutRecord("mints", id, data, 0, true)
}

// dropSentNote drops what was kept to send a witness report again: its time is over.
func (e *Env) dropSentNote(id uint64) error {
	if err := e.Store.DeleteReport("report/" + strconv.FormatUint(id, 10)); err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	return nil
}

// participation is one report due: the certificate with this relayer's signature, and the intent that keeps it to one
// send.
type participation struct {
	name   string
	signed cert.Signed
}

// prepare adds the report of a mint of this relayer's data whose record lacks its bit, once. The mask is over the
// signer copy at the time and Mint restarts it when the set changes, so it spares the fee only while the set is the one
// of the mint.
func (e *Env) prepare(rec contracts.MintRecord, f cert.Fact, sig [65]byte, reports *[]participation) error {
	i, member := e.Self.MemberIndex[cert.TargetMint]
	sameSet := e.View.Copies[cert.TargetMint].AppliedAtMs < rec.TimeMs
	if !member || sameSet && rec.Mask&(1<<i) != 0 {
		return nil
	}
	name := "report/" + f.Key()
	fresh, err := e.Store.Intent(name, f.StructHash(e.bridge()), e.View.NowMs)
	if err != nil {
		return err
	}
	again := false
	if !fresh {
		state, _, err := e.Store.IntentState(name)
		if err != nil {
			return err
		}
		if state != store.IntentPending {
			if lost, err := e.lostReport(name, rec); err != nil || !lost {
				return err
			}
			again = true
		}
	}
	// where it was sent from, for lostReport
	var sent sentReport
	if err := e.loadState(name, &sent); err != nil {
		return err
	}
	sent.Head, sent.Again = e.Health.Head, sent.Again || again
	if err := e.saveState(name, sent); err != nil {
		return err
	}
	*reports = append(*reports, participation{name, cert.Signed{Fact: f, Sigs: [][65]byte{sig}}})
	return nil
}

// participate sends the reports due.
func (e *Env) participate(ctx context.Context, reports []participation) error {
	list := make([]cert.Signed, len(reports))
	for i, r := range reports {
		list[i] = r.signed
	}
	var errs []error
	e.sendReports(ctx, list, func(i int, _ string, err error) {
		if err != nil {
			errs = append(errs, fmt.Errorf("loops: report of mint %s: %w", list[i].Fact.Key(), err))
			if !errors.Is(err, contracts.ErrRefused) && !outcomeUnknown(err) {
				return // nothing was sent: again next cycle
			}
		}
		// a fee may have been paid: never twice
		if err := e.Store.SetIntentState(reports[i].name, store.IntentSent); err != nil {
			errs = append(errs, err)
		}
	})
	return errors.Join(errs...)
}

type sentReport struct {
	Head  int64
	Again bool
}

// lostReport reports that a sent report may have gone with a replaced block and still counts for participation: the
// record lacks the bit, a block from the send on was replaced, the 10 minutes are not over. It is sent again once.
func (e *Env) lostReport(name string, rec contracts.MintRecord) (bool, error) {
	var sent sentReport
	if err := e.loadState(name, &sent); err != nil {
		return false, err
	}
	return sent.Head != 0 && !sent.Again && e.Health.Uncertain() >= sent.Head &&
		e.View.NowMs-rec.TimeMs <= rwWitnessMs, nil
}

// ownMint is this relayer's Mint of the deposit DepositStep kept: ok is false without one, and the fact is empty for
// a deposit no certificate takes.
func (e *Env) ownMint(id uint64) (f cert.Fact, ok bool, err error) {
	raw, ok, err := e.Store.Report(depositReport(id))
	if err != nil || !ok {
		return f, false, err
	}
	var d deposit
	if err := json.Unmarshal(raw, &d); err != nil {
		return f, false, fmt.Errorf("deposit %d: %w", id, errors.Join(store.ErrCorrupt, err))
	}
	amount, ok1 := new(big.Int).SetString(d.Amount, 10)
	price, ok2 := new(big.Int).SetString(d.MaxCsPrice, 10)
	if !ok1 || !ok2 {
		return f, false, fmt.Errorf("deposit %d: %w", id, store.ErrCorrupt)
	}
	f, err = mintFact(evm.Deposit{ID: id, CreditsTo: d.CreditsTo, Amount: amount, MaxCsPrice: price, TxHash: d.TxHash},
		e.Faults.Has(faults.WrongMint))
	if err != nil {
		return cert.Fact{}, true, nil
	}
	return f, true, nil
}
