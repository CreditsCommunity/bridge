# CsUsdcBridge (Credits contract)

`CsUsdcBridge.java` is the single Java 11 smart contract on Credits that issues **csUSDC**, the
token bridged from the native USDC held by the `UsdcVault` on Polygon PoS (`contracts/evm/`).
Specification: [`docs/spec.md`](../../docs/spec.md) §4–§5 (revision 8). Implementation plan:
[`docs/superpowers/plans/2026-12-08-credits-contract.md`](../../docs/superpowers/plans/2026-12-08-credits-contract.md).

Token: name `Credits Bridged USDC`, symbol `csUSDC`, 6 decimals (the same as USDC, D23), standard
`com.credits.scapi.v1.ExtensionTokenStandard` on `com.credits.scapi.v3.SmartContract`. No owner,
no admin method: `burn` always throws `use burnForEvm`, `setFrozen` always throws, `register` does
nothing.

The contract is built task by task. The skeleton has the token core (`transfer`, `transferFrom`,
`approve` and the getters), `getTime` and `getAccounts`. Incoming and outgoing CS: `payable` (`bond`,
`ask`, `sell`), `deliverCs`, `claimCs`, `setReturnAddress`, `withdrawBondDeposit` and the getter
`getCsClaimable`. The order book: see "Order book" below. The buyback and the rewards (`buybackTick`,
`closeEpoch`, `getEpoch`): see "Buyback slots, epochs and rewards" below.

Bond deposits (`payable` `bond` before `applyRelayer`) are kept for at most `MAX_BOND_DEPOSITS` (64)
wallets. When the table is full a new depositor evicts the stalest deposit of a wallet with no relayer
application and a last payment at least 7 days old (ties: oldest payment, then wallet order); the
evicted amount goes to that wallet's `csClaimable`. The eviction is reported in the `payable` result:
`bond <total> evicted <wallet> <amount>`. With nothing evictable the payment is refused (`limit`).

## Layout

| Path | What |
|---|---|
| `CsUsdcBridge.java` | The contract: one top-level class, every area a nested `static final` class |
| `tests/stubs/` | Compile-only stubs of the executor API (`v3.SmartContract`, `v1` token interfaces, `@Getter`) with the signatures of `contract-executor/sc-api-support` |
| `tests/unit.sh`, `tests/unit/` | Java unit tests of the nested classes (zero-dependency runner) |
| `tests/harness/` | pytest scenarios through the executor harness of CreditsCommunity/node (`ci/contracts/executor_harness.py`) |
| `tests/compare_traces.py` | Compares the per-test traces of two executor jars |
| `tests/variants.py` | Rewrites compile-time constants for test and network variants |

## Unit tests (local, seconds)

```sh
contracts/credits/tests/unit.sh                       # every unit/*Test.java
contracts/credits/tests/unit.sh AmtTest LedgerTest.testMintBurnSupply
```

Needs a JDK ≥ 11 (`javac --release 11`). Output goes to `${TMPDIR:-/tmp}/csusdc-unit`.

## Harness tests on one executor jar (local)

Needs Python 3 with `pytest thriftpy2 base58` and `eth-account==0.13.4` (`tools/vectors/requirements.txt`), a
CreditsCommunity/node checkout with its Thrift IDL submodule, a contract executor jar with its
`sc-api-support.jar` beside it, and the JDK 11 the executor runs on:

```sh
git clone --depth 1 --branch community-v4.2.532-community.16 https://github.com/CreditsCommunity/node.git $S/node
git -C $S/node submodule update --init --depth 1 third-party/thrift-interface-definitions
python3 -m pytest contracts/credits/tests/harness -q --node $S/node --jar $S/contract-executor.jar \
    --jdk $S/java-11-openjdk-11.0.4 [--executor official|community] --trace-dir $S/tr1
```

Each test deploys a fresh contract (compiled once per session) on one executor process and writes
its steps (through `executor_harness.comparable`) to `<trace-dir>/<test>.jsonl`. The block time
the contract sees is `executor_harness.BLOCK_TIME_MS`, set through the `clock` fixture.

With `--executor official` a deploy that fails with `NullPointerException: contract constants is null` is
retried (3 attempts, failed step dropped from the trace): the 1518 sc-api-support keeps per-call constants in a
WeakHashMap keyed by a boxed thread id (~0.1-0.5% of deploys; fixed in community 7b3e0d32). The community jar never retries.

Heavy runs (both jars, maximum state) belong to CI, not to a shared machine.

## State budget and storage (D24)

The serialized contract state must stay ≤ 2 MB (measured: about 20 ms per MB per call on both
executors; the node runs the executor with `-Xmx768m`). `StateBudgetTest` (in the default
`unit.sh` run, so CI enforces it) builds every bounded structure at its bound and the balances at
`MAX_HOLDERS`, prints the size of each structure and fails above **1,600 KB** (2 MB − 20 %).
Every map now has a bound in code.

Bounds (D24): `MAX_HOLDERS` 14,000 (20,000 before Task 12, then 15,000: lowered so the order book
fits with 100 KB left for Tasks 13–18; 14,000 since Task 15 fix round 3, the owner's decision, to
keep 16 payees per relayer); `MAX_ORDERS` 2,000 open orders (`MAX_SIDE_ORDERS` 1,000 per side) and `MAX_BOOK_RECORDS` 2,100 records
(open orders and closed bids) of 64 (ask) or 72 (bid) bytes; `MINT_WINDOW` and `MAX_MINT_RECORDS` 256; `WITHDRAWAL_BUCKET`
256 (so 256–511 records kept in full); bucket roots folded by `ROOT_FOLD` (1,024) into at most
`MAX_ROOT_FOLDS` (256) fold roots, so at most `MAX_WITHDRAWALS` = 256 × 1,024 × 256 ≈ 67 M
withdrawals ever (≈ 367 years at 500 a day; `limit` beyond); `MAX_SIGNER_HISTORY` 2,048 (which
bounds the nonce floors); `MAX_OLD_SET_HASHES` 256; `MAX_ALLOWANCE_ENTRIES` 512 non-zero allowances
in all (besides 20 per owner; `limit`); `MAX_RETURN_ADDRESSES` 512; `MAX_CLAIMABLE` 1,024 CS claims
(below). At this commit:

| Structure | Bytes |
|---|---:|
| Ledger: 14,000 balances + 512 allowances (37,403) | 597,852 |
| Registry: signer history 81,947, nonce floors (1,921) 76,867, relayers 53,339 (8 of them applications with a full vote bitmap, all 64 with the slash-reserve fields of Task 11 and `activeSince` of Task 15), sets 13,150 + member pool 9,706, old set hashes 8,219, indexes 7,912; `appealAt` and the pooled reserve of Task 18 | 246,539 |
| Attest (the `voters` tallies: 2 days × 1,024 voters, 16 chunks; `payees` keys with relayer ids of 10 digits) | 119,540 |
| Voters: 1,024 voters × 49 bytes (Task 10) | 50,251 |
| Mints: pending 45,217, records 45,217, recentMintAt 4,123, conflicts 2,770 | 97,117 |
| Withdrawals: 511 records 53,700, 1,023 bucket roots 32,763, 256 fold roots 8,219 | 94,783 |
| CsBook: 1,024 claims, 512 return addresses, 64 bond deposits | 86,441 |
| Trust: 1,024 wallets | 36,982 |
| Digests: 2 snapshots, 2 periods × 64 hashes (Task 9) | 6,010 |
| Book: 2,100 bid records of 72 bytes (1,000 open, 1,100 closed), each with filled CS (Task 12) | 151,776 |
| Band: the current day and 7 complete days of volumes, all large (Task 13) | 2,631 |
| Rewards (Task 15): 64 payee lists of `MAX_PAYEES` (16) entries 43,169, 64 pending shares (one per slot) with their own lists 46,753, 8 departed shares with their lists 5,985, 256 owed wallets 10,267, the participation counters of 64 slots 3,180; the blocked fund distribution of Task 17 (a flag, a slot mask, a share, the 64 relayer ids of the freeze) | 110,293 |
| Life (with the block and migration fields of Task 16 and `userUsdcAtBlock` of Task 17), Params (with the band and conversion parameters of Task 13, `ownerShare` and the governable keys of Task 16), PauseState (64 pausers, an 80-character reason; Task 14) | 5,612 |
| Gov (Task 16): 48 proposals of the longest text a kind accepts (120 characters), 4 of them with 16 reserve payees | 13,512 |
| **Total** (budget 1,638,400) | **1,619,339** |

A balance costs 40 bytes; 19,061 bytes are left (19,662 before Task 18, 20,332 before Task 17, 34,351
before Task 16; Task 18 adds `Relayer.appealAt` and `Registry.pooledReserveCs`, 601 bytes; the lazy
runner and `getBounds` are views, and counting `Rejected` records in the 64 removes the records the
worst case above did not count). The payee bound of Task 15 costs
about (2 × 64 + 8) × 40 = 5,440 bytes per payee step (the current lists and the copies kept by the
pending and departed shares). The holder slots the order book
reserves (below) need no state of their own: `holders + reserved ≤ MAX_HOLDERS`, so the ledger at
`MAX_HOLDERS` entries is already their worst case.

**Liveness margins.** `MINT_WINDOW` 256: approvals are accepted for ids below `mintedBelow` + 256,
so one deposit that never mints holds back the ones 256 ids later (deposits are minted within
minutes). `WITHDRAWAL_BUCKET` 256: a record stays readable in full for at least 256 more
withdrawals, ≈ 12 h at 500 withdrawals a day; relayers must fetch the records in time
(`getWithdrawalsFrom`) or rebuild them from the `burnForEvm` call history of the chain.

**Known risks.** (1) Only the bridge mint (and, once after a permanent block, the ≤ 64 `csReturn`
wallets of the fund distribution, Task 17) creates holders beyond `MAX_HOLDERS` (the mint never fails, see
the holder policy; `Ledger.settle` pays only wallets with a balance entry or a holder slot reserved by
their open orders, so fills, refunds and the conversion's payments to ask makers stay within the
bound); each mint costs a real deposit of at least the vault's `minDeposit`. The state then grows past the budget, but the cost degrades gracefully: measured
≈ 20 ms per MB per call (≈ 80 ms per call at 4 MB). (2) Holder-cap griefing: anyone can hold
14,000 entries at 1 csUSDC each (≈ 14,000 USDC tied up, recoverable) and so block new holders by
transfer (`limit`) until entries empty; mints still reach new holders. The allowance and
return-address tables cannot be filled by empty wallets: a new allowance needs a balance entry and
goes with it; a return address needs a claim or a bond deposit and goes with them.

**Full claimable table.** A claim of at least 0.001 CS is never dropped or displaced. With
`MAX_CLAIMABLE` claims and none for the wallet, the smallest claim below 0.001 CS (undeliverable;
ties: lowest key) goes to the CS `dust` and makes room; with none, the crediting call refuses
`limit` before any change, and the CS stay in their source: `withdrawBondDeposit` (the deposit),
`cancelApplication` and `withdrawBond` (the bond); a bond-deposit eviction skips a wallet that
cannot get a claim slot. `deliverCs` is open to anyone, so a slot can always be freed. Paths that
must never fail check first: the conversion at mint (Task 13) credits `csClaimable[to]` only when
`to` can get a claim slot and is skipped otherwise (the whole net is minted as csUSDC, as with an
empty book); the rewards of Task 15 keep a part no claim slot can take as owed to its wallet,
retried at every `closeEpoch` (see "Buyback slots, epochs and rewards"). A **new** claim entry created
by a user trade (`buy`, the unsold CS of a `sell`) needs at least 1 CS (`amount`; a `sell` is then
refunded by the node), so filling the table that way costs at least 1,024 CS; adding to an existing
claim is not limited, and bond, reward, eviction and conversion claims are unaffected (Task 15 fix
round 1). The other user-trade paths that return CS (`cancelAsk`, `cancelBid` and `claimOrder` of the
CS filled into a bid, and an order eviction's evicted ask and closed bid) open **no claim below 1 CS
for a wallet without one** (fix round 2): `e = emittable(cs)` is emitted to the wallet's return
address in the same call when `e ≥ 0.001` (the L1 double rounding to the CS dust), otherwise all of it
goes to the CS dust (§10 I4 exact). A call emits at most one transfer: when one placement evicts both
an ask and a closed bid that would both be emitted, the second becomes a claim (the book has checked
its slot). 1 CS or more, or a wallet that already holds a claim, takes the normal path (a claim; a
free claim slot needed).

**Withdrawal proofs.** A withdrawal id is proven leaf (its claim hash) → bucket root (`DEPTH` = 8
siblings, index id mod 256) → fold root (`FOLD_DEPTH` = 10 siblings, index bucket mod 1,024).
`getWithdrawalRoot(bucket)` answers while the bucket's fold is open, `getWithdrawalFoldRoot(fold)`
once folded; relayers keep the records and the bucket roots.

Compact encodings (one sorted `byte[]` of fixed-length records per map, binary search, keys
compared as unsigned bytes; `Recs`): Credits addresses are stored as their 32-byte key (only
canonical base58 is accepted: `address`), Polygon addresses as 20 bytes, hashes as 32 bytes.

| Map | Record |
|---|---|
| `Ledger.bal` | key32 ‖ balance in 10⁻⁶ units (long) |
| `Ledger.allow` | owner32 ‖ spender32 ‖ allowance in 10⁻⁶ units (9 bytes: up to 10¹⁵ csUSDC) |
| `CsBook.claim` | key32 ‖ scale (1 byte) ‖ unscaled (16 bytes): the exact `BigDecimal` |
| `CsBook.ret`, `CsBook.bonds` | key32 ‖ return key32; key32 ‖ CS units ‖ last payment time |
| `Registry.signerHistory` | signer20 ‖ relayer id (int) ‖ from ‖ until |
| `Registry.nonceFloor` | node32 ‖ nonce |
| `Registry.sets` | per set: nonce, freeze, hash, time and 2-byte member indexes into a pool of signer20 ‖ node32 ‖ evm20 (a slot is reused once no kept set refers to it); `olderSetHashes` 32 bytes each |
| `Trust.recentTrusted` | key32 ‖ day bits (int) |
| `Voters` | per voter slot (indexed by slot, not sorted): key32 ‖ registeredAt ‖ state (0 free, 1 unknown, 2 false, 3 true) ‖ lastPositiveDay (int) ‖ decidedDay (int) |
| `Relayer.voted` | 128 bytes: bit `v` = voter slot `v` voted (finding 10), only while the application is open; `voteStart` a long |
| `Mints.recentMintAt` | id ‖ time |
| `Book.asks` | priceUnits ‖ id ‖ owner32 ‖ remaining CS units ‖ placed at (64 bytes) |
| `Book.bids` | (10¹² − priceUnits) ‖ id ‖ owner32 ‖ remaining csUSDC units ‖ placed at ‖ filled CS units (72 bytes) |
| `Withdrawals` | per record kind ‖ from32 ‖ to20 ‖ time ‖ amount units (long) [‖ creditsTo32 ‖ fallback20]; the claim hash is never stored nor taken from a caller: `add` (burnForEvm, migrate) and the getters recompute it from the record (Task 17); roots 32 bytes each in one array |

Getters keep their output formats; ties that a former `TreeMap<String, …>` broke by text order
still do (the bond-deposit eviction compares the base58 texts).

## Bounded state, compaction and lazy work (Task 18; §5.1, §5.11, Decision 30)

**Bounds.** Every collection of the state has a bound in code; a call that would exceed it throws
`limit` before any change, or the collection evicts as documented. `getBounds()` reports each one
(`unit/BoundsTest.java` asserts each bound):

| `getBounds` key | Collection | Bound | Beyond it |
|---|---|---:|---|
| `holders` | csUSDC balances | 14,000 (`HOLDER_CAP`) | `limit` (transfers, new makers, sells); the mint and `settle` are exempt (known risk 1) |
| `allowances` | non-zero allowances | 512 (20 per owner) | `limit` |
| `claims` | CS claims | 1,024 | a claim below 0.001 CS goes to the dust, else `limit` (see "Full claimable table") |
| `returnAddresses` | return addresses (canonical 32-byte base58 only, `address`) | 512 | `limit` |
| `bondDeposits` | bond deposits | 64 | the stalest evictable deposit goes to its claim, else `limit` |
| `pendingMints`, `mintedAbove` | approvals / minted ids above the watermark | `MINT_WINDOW` 256 | `limit` for ids ≥ `mintedBelow` + 256; pending entries expire after 30 days (lazy) |
| `mintRecords`, `recentMints` | minted records, mint times of the last 10 minutes | 256 | the oldest dropped |
| `mintConflicts` | mint-mismatch conflicts | 16 | the oldest dropped |
| `withdrawalRecords`, `withdrawalRoots`, `withdrawalFolds` | full records, bucket roots, fold roots | 511, 1,023, 256 | compacted into a root every 256, roots folded every 1,024; `limit` after 256 folds |
| `relayers`, `applications` | relayer records (Rejected included until compacted), Applied ones | 64, 8 | `limit` |
| `signerKeys`, `nonceFloors`, `setMembers` | signer keys ever, nonce floors, member pool slots | 2,048 each | `limit` (keys; the others follow the keys) |
| `signerSets`, `olderSetHashes` | sets in full, older set hashes | 64, 256 | older sets as hashes; the oldest hash dropped |
| `attestTallies`, `attestLists`, `reportBodies` | exact-payload keys (4 hashes each), list keys, report chunks waiting | 194, 4, 8 | the open hash with the fewest counted submitters evicted, else `limit`; 2 periods per kind (30 report days), the older dropped; `limit` |
| `recentTrusted` | trusted wallets of the 30-day window | 1,024 | `limit` |
| `digestPeriods` | digest periods (64 hashes each) | 2 | the older dropped; one hash per slot (`limit`) |
| `voters` | registered voters | 1,024 | stale voters evicted lazily; a registration evicts the oldest evictable one, else `limit` |
| `proposals`, `openProposals`, `autoProposals`, `reserveLists`, `reservePayees` | records, open relayer proposals (3 per creator, the last 4 reserved), open automatic ones, open reserve lists, payees per list | 48, 32, 4, 4, 16 | a closed record evicted, else `limit`; `limit`; later calls |
| `versions` | admitted versions | 16 | `limit` |
| `asks`, `bids`, `bookRecords` | open asks, open bids, all records (20 per wallet) | 1,000, 1,000, 2,100 | a strictly better order evicts the worst; the oldest closed bid evicted; else `limit` |
| `bandDays` | daily volumes | 8 | the oldest dropped |
| `payeeLists`, `payees`, `pendingShares`, `departedShares`, `owed` | payee lists, payees per list, pending shares (one per slot), departed shares, owed wallets | 64, 16, 64, 8, 256 | `limit` (payees, departed: `applyRelayer`); a share that does not fit owed is kept for a later close |
| `pausers` | pausers of the episode (reason ≤ 80 characters) | 64 | `limit` |

`getBounds()` → `{"holders":{"size","bound"},"allowances":{"size","bound"},...}`, the keys in the order
of the table (sizes as stored: the next call's lazy updates may lower them).

**Lazy work** (`Lazy.run(now, 50)`, every state-changing call, before the state matrix): epoch roll
(with the status refresh of at most 15 relayers) → band roll → digest snapshot → slot buyback (skipped
while paused or blocked) → mint expiry → proposals → relayer compaction → voter eviction → auto
proposals → the caller's excess bond release. The steps up to the buyback are bounded by themselves
(≤ 15 refreshes, one band roll of ≤ 60 steps, one snapshot, ≤ 25 fills), always run and charge their
updates (the refreshes, one each for a band roll, a snapshot and a slot) to the call's 50; the later
steps take what is left, one unit per record changed (a mint entry or time dropped, a proposal decided,
removed or stripped of its list, a record compacted, a voter evicted, a proposal created, the release),
and stop when it runs out; each unit is charged before its change, so a step never exceeds what is left
(fix round 1, M1). Each works from the state, so the next call resumes where it stopped (200
expired mint entries: 4 calls of 50). Outside Normal only the mint expiry runs. Measured at the bounds
(the whole state of `StateBudgetTest`, a roll with 15 refreshes, a slot of 25 fills, the rest of the
budget on each step in turn): 2–8 ms per call JIT-warm in the unit runner (15 ms on a loaded machine),
≈ 107 ms with `-Xint` (`BoundsTest.testLazyWorstCallTiming`). The method body's own status refreshes
(`settleStatuses` and the caller's refresh, ≤ 16, `MAX_STATUS_UPDATES`) are the method's work, outside
the 50 lazy updates (M4). Because the proposal step is budgeted, a proposal's `passedAt` is recorded by
the first call that reaches that step within its budget (or by a vote or an `execute`), possibly a
later call than the first one after the votes passed (M3).

**Compaction** (`Lazy.compactRelayers`, always through `Registry.compact`, which keeps the node wallet's
`bindNonce` as its nonce floor and the signer key in the history): `Slashed` records that were
`Rejected` applications first, then the other `Slashed` ones, then `Rejected` ones, by id; never the
caller's own record (its call may be its `withdrawBond`). A `Slashed` record goes once 30 days passed
since the slash, its automatic pay-prover proposal was created or it appealed (so the N10 proposal is
never skipped: compaction runs before the auto proposals), no reserve proposal concerning it is open,
and its reserve is empty or `max(slashedAt, appealAt) + 90 days` is reached (fix round 1: an appeal on
day 29 can still propose `return` for 60 days). What is left of its reserve then moves to the **pooled
reserve** (`Registry.pooledReserveCs`, part of `slashReserveCs`, so `getAccounts` `reserve` and §10 I4 do
not change; an unpaid prover share goes with it): nothing is stranded. A `reserve` proposal with key
`pool` and value `reimburse|0x<list hash>` (two thirds, its `reservePayees` list `pool|reimburse|...`)
spends the pool; `return` and `prover` need the record. `getReserve(-1)` shows the pool.
A `Rejected` record goes at `withdrawBond`, or 30 days after the rejection, not while paused: its bond
is credited to `csReturn` when a claim slot takes it (otherwise it waits). **SPEC-AMEND** (§5.1,
finding 10: the spec compacts a `Rejected` record only once its owner withdrew the bond). When
`applyRelayer` finds the 64 records taken, it first evicts the oldest `Rejected` record whose bond may
leave (7 days after the rejection, as `withdrawBond`, so a proof keeps its target; not paused; a claim
slot for `csReturn`): bond to `csReturn`, record compacted with its nonce floor; with none, `limit`
(fix round 1). `Exited` and `Cancelled` records are compacted by the call that makes them so.

## Performance at the bounds (Task 19; §5.1, §5.11, §12.1)

`tests/perf_bounds.py` (CI job `bounds`) builds the maximum state through public calls and times every
state-changing method and every getter at it, on both executors:

```sh
python3 contracts/credits/tests/perf_bounds.py --node $S/node --jar official=$S/official.jar \
    --jar community=$S/community.jar --jdk $S/java-11-openjdk-11.0.4 --reps 20 --xint \
    --json bounds/bounds.json --trace-dir bounds/tr
python3 contracts/credits/tests/perf_bounds.py --small --reps 3 --node ... --jar community=... --jdk ...   # local smoke
```

- **Lockstep on both jars.** Every call of the build and of the timing goes to both executor processes;
  its trace step (`executor_harness.comparable`: answer, error, state hash, emitted transfers) must be
  identical at once, or the run stops (the deploy-time token standard is the one field left out, F16).
  The build calls run on the two executors in parallel, the timed calls one after the other. The
  traces are also written per jar and compared by `compare_traces.py`.
- **Gate** (exit 1): a call above 1,000 ms on either jar (the maximum of the repetitions), a serialized
  state above 1,638,400 B (D24, the design budget of `StateBudgetTest`), a differing trace step, or a
  measured call that did not take its intended path: every refusal is expected with its exact message,
  every labelled path with its answer (`bond … evicted`, `bought 500000.000000 for 1.001000`, `sold
  5000000.000000`, the burn's id) and a check of the state it left, read with getters on both jars (50
  asks gone and 500,000 CS in the recipient's claim after the mint, the fold after the burn, the Rejected
  record compacted and 8 `Applied` after `applyRelayer`, the evictions keeping each table at its bound).
  The `-Xint` pass never fails the run: an error there is recorded as a note.
- **Timing.** Each timed call starts from the same saved state bytes and block time (the harness keeps
  the state the node would pass; it is reset before every repetition), so its 2 warm-up and 20 timed
  repetitions are the same execution; the jars alternate within each repetition. The time is the wall
  time of the whole `executeByteCode` round trip (deserialize, method, serialize), as the node waits for
  it. `--xint` runs the 5 heaviest calls (community median) once on the community jar with `-Xint`:
  information only, the node runs the executor with the JIT on.
- `--small` scales the filled sizes down (a smoke run of the script in minutes on one jar); the gate is
  meaningful only at full scale, which runs on CI only (heavy runs never on the shared server).

**The maximum state** (bounds as implemented, `getBounds`), on a fixed calendar of block times (days
0–28) so that the time-dependent structures exist together:

| Structure | Filled to | How |
|---|---|---|
| relayers | 64 records: 55 `Active` (8 founders, 47 admitted in batches of 8 by the community vote), 2 `Rejected` (vote ended on day 20, evictable from day 27), 7 `Applied` (open vote, one of them passed) | public calls |
| signer keys / sets | 14 rotations per Active relayer: 834 keys (64 applications + 770 rotations), 64 sets in full, 256 older set hashes, 118 member slots | public calls; the 2,048 keys and nonce floors of `StateBudgetTest` need about 70 relayer lifecycles (keys outlive compacted records), not reachable in a CI run: **shortcut, not filled** |
| holders | 14,000 (`HOLDER_CAP`) | the distributor's mint, then transfers of 1 csUSDC |
| book | 1,000 open asks (10,000 CS at 0.000002, the band's ceiling at the link price 0.000001), 1,000 open bids (0.1 csUSDC at 0.000001), 100 closed bids: 2,100 records | public calls; the asks the hourly buyback took are placed again on day 28 |
| claims / owed | 1,024 claims of at least 1 CS (a sell above every bid; the makers first, so cancels and evictions can credit them), then the close of day 14 routes the payees' parts to owed: 256 | public calls |
| rewards | 62 payee lists of 16 (every slot holder), 55 pending shares with their 16-payee lists (every eligible relayer; the close of day 14 kept the 39 the full tables could not take, the next rolls added the others' shares) | public calls |
| mints | 256 minted in the last 10 minutes (`MINT_WINDOW`, `recentMints`, `mintRecords`), the next 256 ids pending (one of them one approval short: the timed mint) | public calls |
| withdrawals | 3 fold roots, 1,023 open bucket roots (the largest open-root list) and 3 kept records | **variant** `WITHDRAWAL_BUCKET = 2` (below) |
| voters / trusted | 1,024 voters (16 accepted false), the `voters` tallies of 2 days; 1,024 trusted wallets (8 reports of 128) | public calls |
| proposals | 48 records: 17 failed (closed day 21, kept 21 days), 31 open (27 `admitVersion` with 80-character keys, 4 cap lowerings, one passed); one open slot left so `propose` can be timed | public calls |
| allowances, return addresses, bond deposits | 512, 512, 64 | public calls |
| not filled | departed shares (need a slot taken from a relayer with a share), automatic and reserve proposals and reserve payees (need slashed relayers), mint conflicts, pausers | the timed `proveFalseSignature`, `pause` and the derived states exercise the paths |

**Withdrawals (variant).** At `WITHDRAWAL_BUCKET` 256, one million withdrawals are 3,906 buckets: 3
folds of `ROOT_FOLD` (1,024) bucket roots and 834 open roots. The bounds allow up to 1,023 open roots
before a fold, so the run takes 3 folds and 1,023 open roots (4,095 buckets, 1,048,320 withdrawals at
256 per bucket). With `WITHDRAWAL_BUCKET = 2` (`variants.with_constants`; `DEPTH`, the kept count and
the proof length follow the constant, F12) that is (3 × 1,024 + 1,023) × 2 + 3 = **8,193 burns**: the
root and fold lists have their real sizes (32 bytes per root whatever the bucket), and the next burn
(the timed `burnForEvm`) closes root 1,024 and folds it. The variant keeps 2–3 full records instead of
256–511 (about 53 KB less than `StateBudgetTest`'s worst case) and hashes a bucket of 2 leaves instead
of 256 at a compaction (255 keccaks more in the real contract, well under a millisecond).

**Derived states.** Methods that need another state are timed on a state derived from the maximum one
by public calls: `base+31d` (the lazy run at full budget: epoch rolls, a band roll of 31 days, the
snapshot, a buyback slot of up to 25 fills, 256 expired mint entries, 31 proposals decided at
`votingEnd`), `claims freed` (120 claims delivered: a close that credits 100 parts of 16-payee
shares), `slashed` (`appeal`), `paused` and `paused, U-1 approvals` (`approveUnpause`, the one that ends
the episode), `blocked` (the fund distribution of `closeEpoch`), `blocked+migration` (`migrate`, 50
days later). `activateBootstrap` and the completing `link` attestation run on a second contract with 8
applicants (the `Applied` bound), since the maximum state is in Normal. `releaseExcessBond` is timed on
its refusal (a release pending needs a bond decrease executed 30 days before).

**Results** (CI run 48607131176, commit a83693a, GitHub-hosted ubuntu-24.04; full scale, 20 timed
repetitions per jar after 2 warm-ups; ms of the whole `executeByteCode` round trip). Gate: **pass** on both
jars; 41,629 trace steps per jar compared, none differs (the token-standard field excepted, F16); every
labelled path answered as expected and its state check passed (after the `;` in the Result column).
Serialized state: **1,276,468 B** at the maximum state, at most **1,276,727 B** in any state or
after any timed call (limit 1,638,400 B). The run took 42 min, the build 35 min of it.

Sizes at the maximum state (`getBounds`, size/bound; `withdrawalRecords` of the variant):
`holders` 14,000/14,000, `allowances` 512/512, `claims` 1,024/1,024, `returnAddresses` 512/512, `bondDeposits` 64/64, `pendingMints` 256/256, `mintedAbove` 0/256, `mintRecords` 256/256, `recentMints` 256/256, `mintConflicts` 0/16, `withdrawalRecords` 3/3, `withdrawalRoots` 1,023/1,023, `withdrawalFolds` 3/256, `relayers` 64/64, `applications` 7/8, `signerKeys` 834/2,048, `nonceFloors` 0/2,048, `signerSets` 64/64, `olderSetHashes` 256/256, `setMembers` 118/2,048, `attestTallies` 146/194, `attestLists` 4/4, `reportBodies` 0/8, `recentTrusted` 1,024/1,024, `digestPeriods` 2/2, `voters` 1,024/1,024, `proposals` 48/48, `openProposals` 31/32, `autoProposals` 0/4, `reserveLists` 0/4, `reservePayees` 0/16, `versions` 1/16, `asks` 1,000/1,000, `bids` 1,000/1,000, `bookRecords` 2,100/2,100, `bandDays` 3/8, `payeeLists` 62/64, `payees` 16/16, `pendingShares` 55/64, `departedShares` 0/8, `owed` 256/256, `pausers` 0/64.

| Call | State | Result | official median | official max | community median | community max |
|---|---|---|---:|---:|---:|---:|
| transfer (existing holder) | base | ok: True | 70 | 103 | 64 | 107 |
| transferFrom (allowance) | base | ok: True | 70 | 115 | 55 | 100 |
| approve (change an allowance) | base | ok: 0 | 76 | 143 | 59 | 73 |
| burn (always throws) | base | error: use burnForEvm: burn records no withdrawal | 79 | 100 | 51 | 139 |
| setFrozen (always throws) | base | error: state: no admin | 80 | 109 | 51 | 63 |
| register (no-op) | base | ok: 0 | 60 | 101 | 50 | 93 |
| payable bond (table full: evicts the stalest) | base | ok: bond 10000.000000 evicted 26iThnmsCBREQs1rkE…; ok: bondDeposits stays 64 | 76 | 124 | 55 | 73 |
| payable ask (side full, not better: limit) | base | error: limit: at most 1000 open asks, and the pr… | 67 | 118 | 72 | 119 |
| payable ask (better price: evicts the worst ask) | base | ok: ask 2301; ok: asks stay 1,000 (the worst evicted), the new one is best | 65 | 108 | 69 | 110 |
| payable sell (fills 50 bids) | base | ok: sold 5000000.000000 for 4.995000; ok: 50 bids filled: 950 open | 64 | 105 | 63 | 96 |
| deliverCs | base | ok: 0 | 65 | 125 | 57 | 292 |
| claimCs | base | ok: 0 | 54 | 66 | 60 | 71 |
| setReturnAddress (change) | base | ok: 0 | 60 | 267 | 63 | 130 |
| withdrawBondDeposit | base | ok: 0 | 55 | 87 | 61 | 95 |
| placeBid (better price: evicts the worst bid) | base | ok: 2301; ok: 1000 bids open with the new best at 0.000002 (the worst evicted), 1000 asks untouched | 54 | 139 | 69 | 98 |
| placeBid (side full, not better: limit) | base | error: limit: at most 1000 open bids, and the pr… | 54 | 137 | 70 | 90 |
| cancelAsk | base | ok: 0 | 54 | 64 | 75 | 138 |
| cancelBid | base | ok: 0 | 53 | 93 | 75 | 109 |
| claimOrder (closed bid) | base | ok: 100000.000000 | 53 | 110 | 77 | 104 |
| buy (fills 50 asks) | base | ok: bought 500000.000000 for 1.001000; ok: 50 asks filled: 950 open | 57 | 177 | 74 | 92 |
| approveMint (mint, conversion fills 50 asks) | base | ok: minted; ok: claim +500000.000000 CS, 950 asks open (50 fills of 10000 CS) | 56 | 111 | 65 | 113 |
| approveMint (pending, new approval) | base | ok: pending 2 | 59 | 101 | 63 | 89 |
| burnForEvm (bucket root and fold) | base | ok: 8193; ok: root 1,024 folded: folds +1, open roots 0 | 79 | 150 | 108 | 151 |
| applyRelayer (64 records: evicts the oldest Rejected) | base | ok: 64; ok: 64 records, 8 Applied, 1 Rejected, record 55 compacted, record 56 kept | 69 | 108 | 70 | 136 |
| cancelApplication | base | ok: 0 | 60 | 102 | 59 | 112 |
| setSignatureUrl | base | ok: 0 | 54 | 159 | 63 | 89 |
| setRelayerReturn | base | ok: 0 | 58 | 109 | 68 | 94 |
| rotateSigner (new signer set) | base | ok: 0 | 70 | 121 | 75 | 112 |
| submitDigest (new) | base | ok: accepted | 54 | 140 | 66 | 108 |
| attest conditions (new, every open relayer) | base | ok: accepted | 54 | 109 | 68 | 120 |
| attest participation (new chunk) | base | ok: accepted | 52 | 87 | 54 | 152 |
| attest voters (repeat: re-evaluated) | base | ok: accepted | 57 | 70 | 56 | 103 |
| attest voters (new, accepted chunk) | base | ok: accepted | 56 | 78 | 55 | 74 |
| attest payees (16 payees) | base | ok: accepted | 54 | 76 | 53 | 65 |
| attest vault (repeat) | base | ok: accepted | 53 | 98 | 52 | 71 |
| leave | base | ok: 0 | 62 | 82 | 61 | 90 |
| withdrawBond (Rejected) | base | ok: 0 | 59 | 134 | 61 | 110 |
| updateStatus | base | ok: Active | 54 | 76 | 64 | 102 |
| registerVoter (table full: evicts one accepted false) | base | ok: 40; ok: voters stay 1,024 | 52 | 105 | 50 | 92 |
| voteApplication | base | ok: 0 | 55 | 103 | 56 | 85 |
| activate (passed: Active, new signer set) | base | ok: Active | 58 | 98 | 61 | 92 |
| proveFalseSignature (slash, new signer set) | base | ok: 1 | 67 | 119 | 72 | 124 |
| pause | base | ok: paused | 53 | 110 | 65 | 114 |
| buybackTick (slot already run) | base | ok: slot 472898 bought 250000.000000 for 0.500000 | 52 | 83 | 54 | 146 |
| closeEpoch (owed retried, full claim table) | base | ok: more | 70 | 112 | 71 | 112 |
| propose (last reserved slot, evicts a closed record) | base | ok: 48 | 84 | 145 | 83 | 160 |
| vote | base | ok: pending 1 | 74 | 123 | 78 | 186 |
| execute (cap lowering) | base | ok: executed | 90 | 138 | 75 | 106 |
| releaseExcessBond (none pending) | base | error: state: no excess bond release pending | 79 | 129 | 54 | 72 |
| migrate (not blocked) | base | error: state: not open in this state | 63 | 102 | 55 | 161 |
| getName | base | ok | 59 | 87 | 49 | 159 |
| getSymbol | base | ok | 48 | 91 | 46 | 97 |
| getDecimal | base | ok | 47 | 86 | 47 | 83 |
| totalSupply | base | ok: 960724.650000 | 45 | 95 | 47 | 68 |
| balanceOf | base | ok: 52.000000 | 49 | 98 | 49 | 85 |
| allowance | base | ok: 1.000000 | 47 | 60 | 50 | 85 |
| getCsClaimable | base | ok | 46 | 63 | 45 | 56 |
| getTime | base | ok | 47 | 62 | 46 | 89 |
| getAccounts | base | ok | 50 | 89 | 48 | 74 |
| getBounds | base | ok | 48 | 115 | 47 | 64 |
| getState | base | ok | 48 | 79 | 47 | 67 |
| getPause | base | ok | 48 | 110 | 47 | 86 |
| getLink | base | ok | 47 | 141 | 45 | 75 |
| getVaultView | base | ok | 47 | 80 | 46 | 85 |
| getVersions | base | ok | 46 | 74 | 46 | 67 |
| getParams | base | ok | 48 | 61 | 49 | 82 |
| getApproved | base | ok | 61 | 97 | 50 | 213 |
| getEpoch | base | ok | 79 | 124 | 60 | 153 |
| getThresholds | base | ok | 58 | 91 | 60 | 109 |
| getMintedBelow | base | ok | 65 | 268 | 64 | 135 |
| getMint | base | ok | 117 | 150 | 85 | 127 |
| getNextWithdrawalId | base | ok | 128 | 150 | 68 | 132 |
| getWithdrawal | base | ok | 69 | 147 | 89 | 136 |
| getWithdrawalsFrom | base | ok | 60 | 141 | 81 | 135 |
| getWithdrawalRoot | base | ok | 68 | 137 | 80 | 142 |
| getWithdrawalFoldRoot | base | ok | 82 | 138 | 58 | 120 |
| getRelayers | base | ok | 83 | 120 | 60 | 154 |
| getRelayer | base | ok | 72 | 113 | 57 | 138 |
| getApplication | base | ok | 69 | 136 | 62 | 130 |
| getConditions | base | ok | 57 | 145 | 57 | 94 |
| getSignerSet | base | ok | 66 | 145 | 58 | 82 |
| getApplyNonce | base | ok | 69 | 111 | 51 | 83 |
| getSnapshot | base | ok | 55 | 80 | 49 | 76 |
| getDigests | base | ok | 49 | 97 | 52 | 114 |
| getTrust | base | ok | 49 | 114 | 52 | 79 |
| getReportDays | base | ok | 49 | 58 | 48 | 82 |
| getVoter | base | ok | 49 | 73 | 53 | 81 |
| getVoters | base | ok | 52 | 101 | 54 | 138 |
| getAttestation | base | ok | 49 | 85 | 49 | 88 |
| getReserve | base | ok | 50 | 102 | 51 | 87 |
| getProposal | base | ok | 60 | 218 | 52 | 116 |
| getAsks | base | ok | 61 | 120 | 63 | 129 |
| getBids | base | ok | 66 | 110 | 61 | 143 |
| getMarket | base | ok | 64 | 103 | 62 | 93 |
| getOrder | base | ok | 68 | 101 | 58 | 148 |
| bindDigest | base | ok: 0x7e3762b6d059d2fbe4f7cba7f7f98f42075b17efda… | 68 | 120 | 53 | 125 |
| leaveDigest | base | ok: 0x4244a31c46bf03bd911c232bd730d2cf5bdd55c84f… | 70 | 145 | 59 | 91 |
| claimHash | base | ok: 0xdb07de406aeee2173ffb31236721c8149cd6f91c4c… | 74 | 131 | 61 | 155 |
| pauseHash | base | ok: 0x83096b62eb6f5fa57ddd75474b77dde3850df79cd3… | 69 | 172 | 57 | 96 |
| recover | base | ok: 0xd46cf06a4c5cdc39c1b12f3e73103d838b8f49e1 | 86 | 139 | 84 | 343 |
| recoverMany | base | ok: 0xd46cf06a4c5cdc39c1b12f3e73103d838b8f49e1,0… | 115 | 164 | 172 | 234 |
| buybackTick (lazy run at full budget) | base+31d | ok: slot 473642 bought 250000.000000 for 0.500000 | 93 | 157 | 100 | 144 |
| updateStatus (lazy run at full budget) | base+31d | ok: Active | 81 | 147 | 104 | 153 |
| closeEpoch (100 credits, 16-payee shares) | claims freed | ok: more | 97 | 134 | 105 | 176 |
| appeal | slashed | ok: 0 | 94 | 156 | 84 | 116 |
| approveUnpause (one) | paused | ok: pending 1 | 89 | 147 | 83 | 163 |
| approveUnpause (ends the episode) | paused, U-1 approvals | ok: unpaused | 72 | 147 | 94 | 160 |
| closeEpoch (blocked: freezes the fund) | blocked | ok: more | 87 | 183 | 109 | 188 |
| burnForEvm (blocked, no fee) | blocked | ok: 8193 | 90 | 263 | 83 | 136 |
| migrate | blocked+migration | ok: 8193 | 74 | 88 | 77 | 125 |
| activateBootstrap (8 applicants) | bootstrap (8 applicants) | ok: 0 | 46 | 61 | 46 | 79 |
| attest link (completes: Normal) | awaiting vault, link pending | ok: accepted | 46 | 74 | 47 | 60 |

Worst maximum: 343 ms (`recover`, community, one repetition; its median is 84 ms: the round trip and the
(de)serialization of 1.28 MB dominate every call). Worst median: 172 ms (`recoverMany`, community). Earlier green runs:
48572457833 (worst max 248 ms) and 48584120824 (362 ms, a no-op `register`): the maximum varies with runner jitter.

The gap to `StateBudgetTest`'s synthetic worst case (1,619,339 B) is what a CI run cannot fill (see the
table above): the nonce floors (76,867 B there, 0 here), about 1,200 more signer keys (≈ 48 KB), 256–511 full
withdrawal records instead of 3 (≈ 51 KB), the departed shares, reserve lists and mint conflicts. At the
measured ≈ 20 ms per MB per call (D24) those 343 KB would add about 7 ms to every call above.

**-Xint** (information only, not a gate; one call each on the community jar, the 5 heaviest by community
median): recoverMany [base] 1465 ms; closeEpoch (blocked: freezes the fund) [blocked] 393 ms; burnForEvm (bucket root and fold) [base] 258 ms; closeEpoch (100 credits, 16-payee shares) [claims freed] 280 ms; updateStatus (lazy run at full budget) [base+31d] 157 ms.

## csUSDC holder policy (D24)

- A **new holder** (an address with no balance) is created only with a resulting balance of at
  least 1 csUSDC (`amount: new holder needs at least 1 csUSDC`) and while fewer than `MAX_HOLDERS`
  balances exist, counting the one the same transfer empties (`limit`). An existing holder may
  receive any amount, also below 1.
- When an operation leaves a balance **below 0.01 csUSDC**, the remainder goes to the csUSDC dust
  account and the balance is removed. The supply does not change: §10 I5 reads
  Σ balances + bid escrow + fund + `usdcDust` = supply, exactly.
- The rule covers only `transfer` and `transferFrom`. The bridge mint and `Ledger.settle` (escrow
  returns and order-book fills of Tasks 12–13) are exempt from the 1-csUSDC rule and the cap (a
  refused mint would block that deposit id and the mint watermark for ever; a refused settlement
  would trap an escrow or a fill); a new balance from them below 0.01 goes to dust. `settle` pays
  only wallets with an entry or a slot reserved by the book (fix round 1 of Task 12), so it never
  takes the holders past the cap; only the mint can (see the known risks above).
- `transferFrom` never sweeps the owner: it refuses (`amount`) a transfer that would leave the
  owner 0 < rest < 0.01 csUSDC.
- A new allowance needs an owner with a balance (`state`); the owner's allowances are dropped
  when its balance is emptied or swept. `setReturnAddress` needs a CS claim or a bond deposit
  (`state`); the return address is dropped once the wallet has neither.

## CI

`.github/workflows/contract.yml`, on every push touching `contracts/**`:

- `unit`: `tests/unit.sh` on JDK 11;
- `harness`: the composite action `.github/actions/credits-executors` fetches the official
  executor 1518 (mainnet release 4.2.532.0, with its JDK) and the community executor, the harness
  runs once per jar (`--executor official`, `--executor community`), then
  `compare_traces.py tr-official tr-community` fails the job on any differing step. The only field
  ignored is the deploy-time token standard reported by `getContractMethods` (§12.1, F16): the API
  reads it, contract execution never does. The traces are uploaded as an artifact.
- `bounds` (`needs: harness`): `tests/perf_bounds.py` on both jars, see "Performance at the bounds"
  above; results in the job summary and the artifact `contract-bounds-<run id>`.
- `network` (pushes to `main`, and `workflow_dispatch` with `network: true`; never a push to another
  branch): the private Credits network, see "Private Credits network" below.

## Private Credits network (Task 20; §12.2)

`tests/network/bridge_contract_net.py` runs the contract on a private network of 5 nodes built from
CreditsCommunity/node (`ci/testnet/run.sh`, `-DCREDITS_TESTNET=ON`): odd nodes run the community
executor, even nodes the official 1518 (`EXECUTOR_JAR_ALT`), and the restart test stops n5 at
sequence 600 and starts it again (quick start, then sync with contract re-execution). `run.sh` has no
hook for outside scripts, so the composite action `.github/actions/credits-testnet` builds the node,
fetches both executors and puts the script in place of `ci/testnet/tokens.py` (the original becomes
`node_tokens.py`); run.sh then starts it with `TOKENS=1` once fund.py's load is over:

```sh
tokens.py <work_dir> <nodes> [--via N] [--json OUT] [--strict-api]   # BRIDGE_CONTRACT_SOURCE=.../CsUsdcBridge.java
```

The wallet of the last node deploys the network variant (see "Variants") and funds three founders
and three users; every Credits key derives from that wallet (new each run) and the Polygon keys are
generated by `eth_account.Account.create()`: throwaway test keys, none is stored. Through node 1:

1. bonds (`payable` `bond`) and `applyRelayer` with eth-account `Bind` signatures (the contract's
   `bindDigest` compared first); `conditions` and `participation` attestations; `activateBootstrap`;
   `link` (signer set 0 hash compared with eth-account); a `vault` view at `T` = 2;
2. Bob's `ask|0.02` (500 CS); the script then waits for the restart test to stop n5, so the rest
   reaches n5 through its sync;
3. deposit 0 (100 csUSDC to Alice) approved by two founders: §16.1's conversion (97.951000 csUSDC,
   99.850100 CS claimable, 1.997002 to Bob); a failed `approveMint` (unadmitted version) and a
   late one (`done`); `deliverCs` by Carol for Alice (the 6-decimal amount through the `double` of
   `sendTransaction`); `buy`; `claimCs`; `burnForEvm` (withdrawal 0, `Claim` hash compared with
   eth-account) and a failed one (below the minimum); a transfer to a new holder (≥ 1 csUSDC, D24);
4. a malformed payment (`ask|x`): `payable` throws and the CS come back to Carol;
5. Bob cancels his ask and sets a contract (`BridgeSink`) as his return address; `deliverCs` for
   him fails (an emitted transfer to a contract fails the call) and his CS stay claimable;
6. the token API of node 1 (`tokens_cache=true`: `TokenBalancesGet`, `TokenInfoGet`) against
   `balanceOf`/`totalSupply`, a finding when they differ (`--strict-api` fails on it);
7. once run.sh has let the calls after the restart go (`restart-done`), the contract state hash
   and the balances on all 5 nodes.

Every step checks the contract's answer and §10 I4/I5 (`getAccounts`); results in
`testnet-run/tokens.json` and `tokens.log` (artifact `contract-network-<run id>`).

The deploy is a large transaction (about 576 KB of source and 350 KB of byte code): the node charges
it by size (`csnode/src/fee.cpp`, 5,732.42 CS between 768 KB and 1 MB), so the script signs it with
a maximum fee of 9,000 CS and records what the deployer paid.

**Result (CI run 48632229939, 2026-12-10): blocked, the contract cannot be deployed.** The network
ran (5 nodes, 1.88 blocks/s, n5 restarted at sequence 637, contracts.py's states equal on all nodes),
but `SmartContractCompile` of the source dropped the connection on every attempt for 10 minutes, with
nothing in the node or executor logs. The cause is a platform limit, the same in
CREDITSCOM/node and CreditsCommunity/node:

- `Consensus::MaxTransactionSize` = 100 KiB (`solver/src/consensus.cpp:88`); a transaction above it
  is refused by prevalidation (`solver/src/smartcontracts.cpp:1145`, `LimitExceeded`), by
  `trustedstage1state.cpp:174` and by `itervalidator.cpp`. Special order 26 (`csnode/src/node.cpp:5063`)
  changes it, for consensus only, by the network's admin key;
- the node API's Thrift protocol has the same string limit (`api/src/csconnector.cpp:32`,
  `kStringLimit`, set once at start), so `SmartContractCompile` and `TransactionFlow` refuse a
  longer source or deploy and drop the connection.

The contract is 576 KB of source and 353 KB of byte code (60 classes, `javac --release 11`): the
deploy transaction, which carries both, is about 9 times the limit, and the byte code alone 3.5 times.
No §13.2 item is answered by this run (1, 2, 4 and 7 stay TO VERIFY). The script now fails at once
with this reason instead of retrying. Deploying needs a contract (source and byte code together)
under 100 KiB, or a network whose limit is raised by order 26 and whose API is rebuilt with a
larger string limit: an owner's decision (contract source unchanged in Task 20).

## Variants

```sh
python3 contracts/credits/tests/variants.py contracts/credits/CsUsdcBridge.java \
    EVM_CHAIN_ID=31337L BOND_INITIAL=100L MIN_BOND=50L BOND_MIN_PAYMENT=10L > CsUsdcBridge.java
```

Each name must be declared exactly once as `static final long NAME = ...;` or
`static final String NAME = "...";`. Constants: `HOLDER_CAP`, `ORDER_CAP`, `BOOK_RECORD_CAP` (the int
`MAX_HOLDERS`, `MAX_ORDERS`, `MAX_BOOK_RECORDS`; harness tests at the bounds), `EVM_CHAIN_ID` (137 Polygon PoS, 80002 Amoy,
31337 Anvil), `BOND_INITIAL`, `MIN_BOND`, `BOND_MIN_PAYMENT`, `WITHDRAWAL_BUCKET`, `USDC_TOKEN`
(Polygon PoS `0x3c499c542cef5e3811e1192ce70d8cc03d5c3359`, Amoy MockUsdc
`0x3ee03899ac4dac8e685852104c153131b1b36bf6`). The relayer plan's e2e set is
`EVM_CHAIN_ID=31337L BOND_INITIAL=100L MIN_BOND=50L BOND_MIN_PAYMENT=10L`, plus
`USDC_TOKEN=0x…` of the MockUsdc deployed on Anvil.

The private-network variant (`tests/network/bridge_contract_net.py`, `VARIANT`) is
`EVM_CHAIN_ID=31337L BOND_INITIAL=1000L MIN_BOND=500L BOND_MIN_PAYMENT=100L
USDC_TOKEN=0x5fbdb2315678afecb367f032d93f642f64180aa3` (the first contract the default Anvil account
deploys): three founders bond 1,000 CS each out of the 60,000 CS fund.py gives the node wallet,
which also pays the deploy (see "Private Credits network").

## Units and errors

- **Magnitudes before rescaling** (`Amt.sane`): every `BigDecimal` argument is refused (`amount`)
  from its precision and scale alone, before any `setScale` or `stripTrailingZeros`, when it is
  non-zero with more integer digits than its bound (20 for csUSDC, CS and prices; 72 for a proved
  claim amount, the digits of (2²⁵⁶ − 1)/10⁶) or more than 6 decimals; `stripTrailingZeros` runs
  only when the scale exceeds 6 by less than the precision. Zero is normalised without rescaling.
  So `1E+2147483647`, `1e5000000` and `1e-5000000` are refused in microseconds (they took seconds
  and executor heap before, an executor every contract on the node shares).
- csUSDC and CS amounts are `BigDecimal` at scale 6; prices are csUSDC per CS at scale 6. An
  argument with trailing zeros or an exponent (`5.000000000`, `1E+3`) is accepted and normalised;
  zero or negative amounts, more than 6 decimals, or values above the bounds (10¹⁵ csUSDC, 10⁸ CS
  per payment or transfer, a price of 10⁶) throw `amount`.
- The EVM `amount` is the csUSDC amount in 10⁻⁶ units (`Amt.units`), with no rescaling.
- Errors are `IllegalStateException` with the message `"<prefix>: <detail>"`, the prefix one of
  `paused`, `blocked`, `not relayer`, `version`, `mismatch`, `amount`, `address`, `bond`, `cap`,
  `time`, `proof`, `limit`, `state`, `signature`, `vote` (and `use burnForEvm` for `burn`). A failed
  call keeps the previous state and emits nothing.

## Getters (relayer interface)

Formats are those of plan Decision 26 and spec §5.4 "Getters and formats for relayers"; each is
listed here as it is implemented. Results that are not plain values are compact JSON with keys in
the order shown; amounts are strings.

| Getter | Result |
|---|---|
| `getName()`, `getSymbol()`, `getDecimal()` | `Credits Bridged USDC`, `csUSDC`, `6` |
| `totalSupply()`, `balanceOf(owner)`, `allowance(owner, spender)` | csUSDC, scale 6 |
| `getTime()` | the block time the contract sees, ms |
| `bindDigest(nodeWallet, evmWallet, evmSigner, csReturn, nonce)` | `0x`+64 hex: the EIP-712 `Bind` digest (§4.1; domain `CreditsUsdcBridgeBind`/`1`, chain id `EVM_CHAIN_ID`, `creditsContract` = this contract's key); relayers compare it with their own before applying (Decision 5) |
| `leaveDigest(nodeWallet, nonce)` | `0x`+64 hex: the `Leave` digest, same domain |
| `claimHash(id, kind, to, amount, creditsTo, fallback)` | `0x`+64 hex: `hashStruct(Claim)` of §6.2 (no domain); `amount` in csUSDC; `creditsTo` (base58) and `fallback` are `""` for kind 0 |
| `pauseHash(nonce, deadline)` | `0x`+64 hex: `hashStruct(Pause)` |
| `recover(digestHex, sigHex)` | the signer, lowercase `0x`+40 hex, or `""` for an invalid or high-`s` signature or a `v` other than 27/28 (as the vault: OpenZeppelin `tryRecover`); malformed hex throws `signature` |
| `recoverMany(digestHex, sigsHex)` | `recover` for 1–16 concatenated signatures over one digest, in one call, the results joined by `,`; changes nothing; the harness times T = 7 recoveries per call with it (§5.11) |
| `getMint(id)` | `{"id","status":"none\|pending\|minted\|mismatch","hashes":[{"hash","count","slots"}],"evicted"}`: per data hash (Decision 12; the minted hash first) the count of active approvers and the slots counted for it; `evicted`: the slots whose approval was evicted and that are counted nowhere now (cleared at the mint). An id below `getMintedBelow()` whose record was dropped answers `minted` with no hashes |
| `getMintedBelow()` | every deposit id below it is minted |
| `getWithdrawal(id)` | `{"id","kind","from","to","creditsTo","fallback","amount","time","hash"}` (`amount` net csUSDC, `hash` = `hashStruct(Claim)`, `creditsTo`/`fallback` `""` for kind 0), or `""` when the id is compacted or not yet used |
| `getWithdrawalsFrom(id, n)` | a list of up to `n` (≤ 100) records from `id` on; compacted ids are skipped, so a list from a compacted id starts at the first kept id |
| `getWithdrawalRoot(bucket)` | `0x`+64 hex: the Merkle root of withdrawals `[bucket × WITHDRAWAL_BUCKET, (bucket + 1) × WITHDRAWAL_BUCKET)` (keccak(left ‖ right), always full, depth `log2(WITHDRAWAL_BUCKET)`) while its fold is open, or `""` |
| `getWithdrawalFoldRoot(fold)` | `0x`+64 hex: the Merkle root of the `ROOT_FOLD` (1,024) bucket roots of buckets `[fold × 1,024, (fold + 1) × 1,024)`, depth 10, or `""` (D24) |
| `getNextWithdrawalId()` | the id the next withdrawal gets |
| `getRelayers()`, `getRelayer(id)` | `{"id","nodeWallet","evmWallet","evmSigner","csReturn","signatureUrl","nodeApi","status","founder","slot","appliedAt","bondCs","bindNonce","orphans","divergences","inactiveReasons","version","participation":{"done","expected"},"exitAt","removedFromVaultAt","excessReleaseAt","inactiveSince"}` (`orphans` the marks of the last 7 days, `divergences` the digest periods with a mark among the last 24, `inactiveReasons` the IR bits: 1 participation, 2 conditions, 4 divergence, 8 orphans, 16 unfounded; `status` one of `Applied`, `Active`, `Inactive`, `Exiting`, `Exited`, `Slashed`, `Rejected`, `Cancelled`; `founder` a JSON boolean, true only while the founder holds its set-0 signer key (Decision 14); `bindNonce` the nonce the next `Bind` or `Leave` signs; the last five keys are additive (Task 15, for the operator CLI): `participation` the done and expected counts of the current epoch (Decision 17; 0 without a slot), the times in ms, 0 = none); the list holds at most 100 records by id; `""` for an unknown or compacted id |
| `getSignerSet(nonce)` | `{"nonce","signers","nodeWallets","evmWallets","foundersToAdd","freezeFounders","hash","recordedAt"}` (`-1` = latest; arrays parallel, sorted by signer; `nodeWallets` base58; `hash` = `hashStruct(SignerSet)`), or `""` when unknown or kept only as a hash (older than the last 64 sets) |
| `getApplyNonce(nodeWallet)` | the `Bind` nonce the node wallet signs now: with a live relayer record its `bindNonce` (the next `Bind` or `Leave`), otherwise the nonce `applyRelayer` needs (0 for a new wallet, else the floor its compacted records left); a malformed address throws `address` |
| `getConditions(id)` | `{"id","okSince","failSince","acceptedDay","today","yesterday","conditionDivergences"}`: `okSince`/`failSince` the start (ms, UTC midnight) of the current run of days whose conditions were accepted all true / with one false (0 = no run), `acceptedDay` the last such UTC day index (-1 = none); `today`/`yesterday` the accepted values of delegations, trusted, full node as three characters `1`, `0` or `u` (not decided); `conditionDivergences` the pairs of consecutive days the relayer's value differed from the decided one (rewards only); `""` for an unknown id |
| `getAttestation(kind, period, chunk)` | `{"kind","period","chunk","hashes":[{"hash","count","slots","state"}],"evicted"}` for an exact-payload key (`count`: counted submitters; `state` `open`, `accepted` (a chunk waiting for the other chunk of its list) or `done`; `evicted`: slots evicted and not counted now), or `""` when nothing is pending; a relayer whose slot is in no `slots` re-sends |
| `getTrust(wallet)` | `{"wallet","trusted","trustedDays","reportDays"}`: `trusted` 1 (in an accepted report of the 30 days before today), 0 (not in any, with at least 20 of those days reported) or -1 (unknown); `trustedDays` the days it appears in, `reportDays` the days with an accepted report |
| `getReportDays()` | `{"baseDay","days"}`: today's UTC day index and the accepted report days among the 30 before it, ascending |
| `getThresholds()` | `{"n","t","u","twoThirds"}`: active relayers, `T = max(2, min(floor(N/2)+1, 7))`, `U = max(T, ceil(2N/3))`, `ceil(2N/3)` |
| `getState()` | `{"state":"Bootstrap\|AwaitingVault\|Normal","now","pause":{"on","full","mismatch","nonce","by","second","since","fullUntil"},"blocked","blockDepositLimit","nextWithdrawalId","mintedBelow","totalSupply","n","t","u","delayThreshold","creditsConfirmations","proofDepth","signerNonce","lastSlot","epochIndex","epochStart","epochCloseDue","link","vaultView"}`; `link`/`vaultView` `null` before the link (otherwise as the two getters below); `signerNonce` the current set (-1 = none); `pause` as described under "Pause" (`by`/`second` relayer ids, -1 = none; `since`/`fullUntil` 0 when not paused; `full` evaluated at `now`); `lastSlot`, `epochIndex`, `epochStart` as stored (Task 15: lazy, 0 / -1 before the first call in Normal), `epochCloseDue` true while a close is open or an epoch end has passed that no call has rolled yet (also while blocked: the remaining fund to distribute, Task 17); `blocked` the permanent block, `blockDepositLimit` the attested `blockedDepositId` once a `withdrawOnly` view was accepted while blocked (-1 = none, always -1 while not blocked) |
| `getPause()` | `getState().pause` plus `"reason"` (of the latest pause of the episode), `"mismatchId"` (-1 = none), `"pausers"` (relayer ids, ascending), `"approvals"` and `"unfounded"` (counted among the Active relayers now), `"n"`, `"u"` |
| `getLink()` | `{"vault","chainId","domainSeparator","initialSetHash"}`, or `""` before the link |
| `getVaultView()` | `{"userUsdc","nextDepositId","cap","dailyCap","signerNonce","withdrawOnly","blockedDepositId","period","at"}` (`withdrawOnly` 0/1; `period` the hour index of the accepted view, -1 while it holds the link's cap and daily cap; `at` when accepted), or `""` before the link |
| `getVersions()` | `[{"version","retiresAt"}]`: the admitted versions (Decision 15), `retiresAt` -1 when not retiring; `[]` in Bootstrap, where any version of 1–80 characters passes |
| `getSnapshot()` | `{"period","totalSupply","nextWithdrawalId","signerNonce","mintedBelow"}`: the digest snapshot (§7.6) the first call of the latest hour took in Normal, or `""` |
| `getDigests()` | `[{"period","accepted","hashes":[{"hash","count","slots"}],"marked"}]` for the 2 kept digest periods (`accepted` the hash or `""`; `count` active submitters; `marked` the slots that got a divergence mark for the period) |
| `getVoter(wallet)` | `{"slot","wallet","registeredAt","eligible","lastPositiveDay"}` (`eligible` 1, 0 or -1 = unknown, the last accepted `voters` value; `lastPositiveDay` the UTC day of the last accepted positive value, -1 = none), or `""` when not registered; a malformed address throws `address` |
| `getVoters(from, count)` | `[{"slot","wallet","registeredAt","eligible"}]`: the registered voters with slot ≥ `from`, by slot, at most `count` (≤ 100); the list the relayers attest (Decision 26) |
| `getApplication(id)` | `{"id","status","appliedAt","voteStart","voteEnd","passedAt","rejectedAt","votesYesRelayers","votesYesVoters","votesNo","yesRelayers","n","yesTotal","e","needRelayers","needTotal","passes"}`: the community vote of a relayer record evaluated now (`n`, `e`, `yesRelayers`, `yesTotal` as in §5.4 `activate`; `needRelayers` = max(1, ceil(n/3)), `needTotal` = max(1, ceil(e/3))), or `""` |
| `getReserve(relayerId)` | `{"relayerId","amount","proverShare","prover","slashedAt","appealHash","proverProposal"}`: the slash reserve of a slashed relayer whose record is kept (`appealHash` `""` = no appeal; `proverProposal` the automatic pay-prover proposal was created), or `""`; `-1`: the pooled reserve of compacted records (Task 18) |
| `getBounds()` | `{"<collection>":{"size","bound"},...}`: every bounded collection of the state, as stored (see "Bounded state, compaction and lazy work") |
| `getAccounts()` | `{"supply","balances","bidEscrow","fund","usdcDust","csClaimable","asksEscrow","bidFilledCs","bonds","bondDeposits","reserve","rewards","dust","csLiabilities"}`: csUSDC (`supply = balances + bidEscrow + fund + usdcDust`, §10 I5; `fund` the buyback fund; `usdcDust`: balances left below 0.01, D24) and CS (`csLiabilities` = the sum of the CS accounts as shown, §10 I4; `bidFilledCs`: CS filled into bids, not yet collected by their makers; `rewards` (Task 15): CS the slots bought and not yet credited (the current epoch's, the pending and departed shares, the carry, the owed amounts); claims and dust may hold more than 6 decimals, each is shown rounded down); areas not built yet report `0.000000` |
| `getEpoch()` | `{"epochIndex","epochStart","epochEnd","lastSlot","buybackFund","epochFund","sliceBudget","slotCs","slotSpent","csBought","carry","rollDue","pending","owed","payees"}` as stored (Task 15; the next state-changing call rolls when `rollDue`): `slotCs`/`slotSpent` what the last slot bought and paid; `csBought` the CS bought in the current epoch; `carry` CS for the next epoch's pot; `pending` `[{"relayerId","departed","csReturn","share","ownerShare","epoch","payees"}]` (shares not paid yet, by slot, then the departed ones, with the epoch of their payee list and its length); `owed` `[{"wallet","amount"}]` (reward parts waiting for a claim slot); `payees` `[{"relayerId","epoch","count"}]` (accepted lists) |
| `getAsks(count)`, `getBids(count)` | `[{"id","side","owner","price","remaining","filledCs","at"}]`: open orders best first (asks lowest price, bids highest, then id), at most `count` (≤ 100); a closed bid (remaining 0, CS to collect) is not listed |
| `getOrder(id)` | `{"id","side":"ask\|bid","owner","price","remaining","filledCs","at"}` (`remaining` CS for an ask, csUSDC for a bid; `filledCs` 0 for an ask), also a closed bid, or `""` |
| `getMarket()` | `{"refPrice","floor","ceil","refDay","idleDays","lastPrice","vwap7"}`: the daily band rolled to the current UTC day as the next call would (without changing the state); `floor`/`ceil` as the book uses them (clamped to [0, 10⁶]); `refDay` the UTC day index the reference applies to (-1 and all prices 0 before the link); `idleDays` consecutive days without a qualifying fill; `lastPrice` the last fill; `vwap7` the VWAP of all fills of the 7 complete days before `refDay` (0 without volume). `lastPrice` and `vwap7` are display values that include self-fills and small fills: clients must not use them as defaults for `maxCsPrice` (use `refPrice`/`ceil`) |

## Order book (Task 12; §5.4, §5.5, §5.9)

- `payable` `ask|<price>` (≥ 10 CS; returns `ask <id>`), `placeBid(csUsdcAmount, price)` (≥ 0.10 csUSDC,
  escrowed from the balance, must buy ≥ 0.000001 CS and ≤ 10¹² CS; returns the id), `buy(maxCsUsdc,
  maxPrice)` (`maxPrice` 0 = no limit; returns `bought <cs> for <spent>`), `payable` `sell|<minPrice>`
  (0 = any; returns `sold <cs> for <net>`): Normal only, not paused (§5.12). An order price must lie
  in the daily band (`limit`; below). `cancelAsk(id)`, `cancelBid(id)`,
  `claimOrder(id)`: every state, the owner only (`state`).
- Limits (fix round 1): `MAX_SIDE_ORDERS` 1,000 **open** asks and 1,000 **open** bids (bids with
  csUSDC left), so `MAX_ORDERS` 2,000 open orders in all and a full side never blocks the other;
  closed bids do not count. `MAX_BOOK_RECORDS` 2,100 records in all (open orders and closed bids), 20
  records per wallet (`limit`); prices tick 10⁻⁶, > 0, ≤ 10⁶ (`amount`). At most 50 fills per call.
  Band edges and price limits are clamped to [0, 10⁶] before matching.
- **Eviction** (fix round 1): when its side is full, a new order strictly better priced than the
  worst open order of its side evicts it (worst price, then the newest id): an evicted bid's
  remainder goes back to its owner (`Ledger.settle`) and its filled CS stay as a closed bid; an
  evicted ask's CS go to its owner's `csClaimable` only if a claim slot is free, otherwise the new
  ask is refused (`limit`); a remainder below 1 CS of an owner without a claim needs no slot: it is
  emitted directly or goes to the CS dust (Task 15 fix rounds 2–3). When the records are at `MAX_BOOK_RECORDS`, the oldest closed bid whose
  owner has a claim slot gives its filled CS to that claim (none: `limit`). Every decision is taken
  before any change; a placement credits at most one claim.
- **Holder bound** (fix round 1): the book pays csUSDC only to wallets that hold a balance entry or a
  **reserved holder slot**: the distinct owners of open asks and open bids without a balance entry
  (computed on demand from the book, so always exact; a maker whose entry is emptied while its
  orders are open holds one from then on). A new entry anywhere else needs
  `holders + reserved < MAX_HOLDERS`: `transfer`/`transferFrom` to a new holder (counting a sender
  the transfer empties as reserved when it has open orders), an `ask` by a wallet without an entry
  (`limit`), and a `sell` by a wallet without an entry, which also needs a net of at least 1 csUSDC
  (`amount`; computed by a preview of the matching before any change). Fills, bid refunds and
  cancels then never take the holders past `MAX_HOLDERS`; only the bridge mint can (known risk 1).
- **Residual griefing.** Far-from-market orders no longer block the book (a better order evicts
  them), but 2,000 open orders at competitive prices (inside the daily band) still fill
  a side (1,000 orders) for whoever does not beat their price; the other side stays open (per-side
  caps). An evicted ask needs a free claim slot, so filling the claim table (1,024 claims of at
  least 0.001 CS, freed by anyone's `deliverCs`) makes asks non-evictable meanwhile. **Both sides
  freeze** when the records are at `MAX_BOOK_RECORDS` and the claim table is full with no claim
  below 0.001 CS and no closed-bid owner holding a claim entry: no closed bid can be evicted, so
  every new ask and bid is refused (`limit`) until anyone's `deliverCs` frees a slot (cancels,
  `claimOrder` of owners with a slot, fills and the conversion still work). The claim table is
  scanned once per placement (Task 13), not once per closed bid. Reserved holder
  slots: entry-less makers' asks (≥ 10 CS each, 20 per wallet) can hold holder slots and so stop
  transfers to new holders, like holder griefing (known risk 2) but paid in escrowed CS.
- Matching (§5.9): asks by price ascending then id, bids by price descending then id. A buyer pays
  `cost = ceil6(qty × price)` per fill plus `fee = ceil6(cost × swapFee)` (0.1 %) to the fund; `qty` is
  rounded down. A budget-limited fill is computed in closed form (F9): `cMax` from
  `floor6(remaining / (1 + fee))` with at most 2 corrective steps, `qty = floor6(cMax / price)` with
  at most 2 more, so no step-down loop at any price. A seller into a bid gets `cost − fee` (the fee
  from its proceeds, §8.3); the bid pays `cost` from its escrow. A bid whose remainder cannot buy
  0.000001 CS is closed and the remainder goes back to its maker (`Ledger.settle`).
- Money: every csUSDC paid out (ask makers, sellers, bid refunds and cancels) goes through
  `Ledger.settle` (exempt from the holder rule, never refused); the bid escrow is taken with
  `Ledger.debit`. All amounts are 6-decimal, so I4/I5 hold exactly; a settled remainder below 0.01 on
  a new entry goes to `usdcDust` (D24).
- **CS of bid makers** (ruling b): the CS filled into a bid stay on the bid record (`filledCs`,
  `getAccounts` `bidFilledCs`) until the maker calls `claimOrder(id)` (the bid stays open, or is
  removed when closed) or `cancelBid(id)`, which credit its `csClaimable` after the free-slot check.
  A trade never writes another wallet's claim, so a full claim table never blocks a taker or seller.
- **Taker CS**: the CS bought by `buy` and the unsold CS of `sell` go to the caller's `csClaimable`;
  the caller's slot is checked before any change (`limit`; a `sell` then throws and the node returns
  the CS). `cancelAsk` checks the slot the same way. A new claim entry from `buy` or the unsold CS
  of `sell` needs ≥ 1 CS (`amount`, Task 15 fix round 1); below 1 CS without a claim, `cancelAsk`,
  `cancelBid`, `claimOrder` and evictions emit the CS directly instead (see "Full claimable table").
- Self-fills (taker = maker) are allowed; each `Fill` carries `self`, and they never count as
  qualifying fills for the band (D17).

## Daily price band and conversion at mint (Task 13; §5.7.1, §5.9, D1, D11, D17)

- **Band.** Every ask and bid price lies in `[floor, ceil]`, `floor = ceil6(refPrice × (1 − bandDown))`,
  `ceil = max(floor6(refPrice × (1 + bandUp)), refPrice + 0.000001)` (5 % / 20 %; the ceiling is at
  least one tick above the reference, so a market at a few ticks can still rise, Task 13 ruling
  b(i); `limit` outside, `state` while `refPrice` is 0,
  i.e. before the link). Every match (buy, sell, the conversion, the buyback of Task 15) starts at
  the first order inside the band and stops at its edge (band values clamped to [0, 10⁶]), so orders
  left outside a new band stay in the book unfilled (parked) and can be cancelled as usual.
- **Reference.** The link opens the band at the conservative price. At the first call of each UTC
  day (Decision 30: before the digest snapshot) `refPrice` becomes the VWAP of the previous day's
  **qualifying fills** (value `usdc` ≥ `bandMinTrade` = 100 csUSDC and taker ≠ maker, D17), rounded
  down to 6 decimals, and `idleDays` returns to 0. A day without a qualifying fill keeps the
  reference; after `bandIdleDays` (3) such days in a row it falls by `bandDown` for each further
  idle day (anti-freeze), rounded down, never below 0.000001 (a reference of 0 would close the
  market for ever: no fill could reset it). The roll is bounded and never throws: a regressing
  block time counts as the same day, a gap takes at most 60 daily steps and the remaining idle days
  as one power (`MathContext.DECIMAL128`, then rounded down: within a few ticks of daily steps).
  `days` keeps the volumes of the current day and the 7 complete days before it (≤ 8 entries) for
  `vwap7`.
- **Paused days** (Task 13 ruling b(ii), Task 14). A UTC day during which the contract was paused
  **for the whole day** (every day from `ceil(pause.since / day)` while the pause is open) is
  neutral: neither idle nor a reset (no order could be placed or filled). A day paused only in part
  counts as usual, so the anti-freeze clock stops for at most the time paused, as the vote clock,
  and short pauses cannot hold the reference up. Every pause starts and ends in a call that rolls
  the band first, so only the open pause can cover a day still to be evaluated. `getMarket` rolls
  its copy the same way.
- **Display values.** `lastPrice` and `vwap7` include self-fills and fills below `bandMinTrade`:
  anyone can move them cheaply. They are for display only; the deposit page and other clients must
  not derive a `maxCsPrice` default from them (Task 13 ruling b(iii)).
- **Conversion at mint** (§5.7.1). `budget = floor6(min(conversionRate × net, conversionMax))`, raised
  to `conversionMin` when below it and `net ≥ 10 × conversionMin`; smaller deposits keep the rate
  alone (M3): 2 %, 1, 20 csUSDC. The mint takes asks for `to` inside the band, not above `maxCsPrice`
  (0 = none, D1), spending at most the budget including the swap fee (closed-form fills, ≤ 50). The
  bridge fee and the swap fee go to the fund, the ask makers' csUSDC to their balances (minted;
  their holder slots are reserved by the book), the CS to `csClaimable[to]`, the rest of the net to
  `to`. Example (§16.1): asks at 0.020, a deposit of 100 → 99.850100 CS, 1.997002 to the seller,
  0.001998 fee, 97.951000 to the user; 500 → 499.450500 CS, 9.989010, 0.009990, 489.951000.
- **A mint never fails** (§5.7.1, ruling a): with an empty book, no ask inside the band or under
  `maxCsPrice`, or when `to` cannot get a claim slot (full table, no entry of its own, no claim below
  0.001 CS to displace), the conversion buys nothing and the whole net is minted as csUSDC. A fill of
  the conversion counts in the band like any other (it qualifies only at ≥ 100 csUSDC, so in
  practice never: the budget is at most `conversionMax`).
- **Parameters** (`Params`; governance in Task 16): `conversionRate` 0.02, `conversionMin` 1,
  `conversionMax` 20, `bandDown` 0.05, `bandUp` 0.20, `bandMinTrade` 100, `bandIdleDays` 3. The initial
  `bandDown`/`bandUp` are the String constants `BAND_DOWN`/`BAND_UP`, so `test_book.py` runs the book
  tests on a variant with a band wide enough for their prices.

## Lifecycle: Bootstrap, AwaitingVault, link (§5.14)

- `activateBootstrap()` (Bootstrap only; the caller an `Applied` applicant, `not relayer` otherwise):
  the applicants whose three conditions are accepted true **on today or yesterday** (Decision 23)
  by the Bootstrap rule, evaluated at the call **from the tallies against the applicants of now**
  (at least 3 applicants, at least 2 votes, more than half of the other applicants), never from
  `okSince`/`failSince`; fewer than 3 → `state`. They become `Active` founders (`founder`, their
  current signer key kept as their set-0 key), their runs restart on the day they qualified, the
  runs of applicants left `Applied` are cleared, every `conditions` tally of Bootstrap is dropped
  (Bootstrap outcomes are not final, so Normal never takes them as decided nor counts condition
  divergences against them), signer set 0 is recorded (founders sorted by signer,
  `freezeFounders = false`), the versions the founders declared (`applyRelayer` and the last
  `attest`, ≤ 16) become the admitted ones, state `AwaitingVault`. An applicant not qualified
  stays `Applied` and may cancel.
- `AwaitingVault`: only `link` is attested, by the active founders. `leave(walletSig)` (the `Leave`
  signature with the current `bindNonce`, then + 1) makes a founder `Exiting`. No vault holds a set
  yet, so set 0 is always the founders of now: with 3 or more left it is recorded again (nonce 0,
  pending `link` tallies dropped); with fewer the state returns to `Bootstrap`, the others become
  `Applied` again (their `appliedAt` kept, so they may cancel 7 days after applying), no set exists
  and any version passes again.
- `withdrawBond()` (not paused): a founder that left in AwaitingVault takes its bond 7 days after
  `leave`, in any state (also after the return to Bootstrap); a `Rejected` applicant 7 days after the
  rejection. The bond goes to `csClaimable[csReturn]` and the record is compacted. The Normal exit
  is in "Relayer lifecycle in Normal" below.
- `link` (period 0 only, `time` otherwise): `vault|chainId|initialSignerSetHash|cap|dailyCap|conservativePrice`;
  `vault` a Polygon address other than zero and `USDC_TOKEN` (`address`), `chainId = EVM_CHAIN_ID`
  and the hash of set 0 (`mismatch`), amounts with exactly 6 decimals and a positive price
  (`mismatch`), the vault constructor's cap rules (`cap` ≤ 1,000,000 and ≤ 20,000 while the
  founders reach `T`, `dailyCap` ≤ `cap`/5 in units; `cap`). Accepted when more than half of the
  active founders submitted the same payload: the link (vault, chain id, the vault's domain
  separator, set-0 hash) is stored, the vault view starts from its cap and daily cap, the
  conservative price is kept, state `Normal`.
- `vault` (Normal): the view at the hour index `floor(t / 3,600,000)`, **the current or the previous
  hour only** (`time` otherwise, so one slot cannot push a pending honest hour out with a far-future
  one), accepted at `T`, applied only when newer than the view held. Values stay while no view is
  accepted (F13). A view with `signerNonce` ≥ a relayer's `exitNonce` sets its `removedFromVaultAt`
  once; `withdrawOnly = 1` records `blockedDepositId` as the limit of `approveMint` ids. `approveMint`
  accepts ids below the attested `nextDepositId` + 256. A view whose `signerNonce` is above the last
  recorded set, or (for an hour newer than the held view) below the held view's, is refused
  `mismatch`, at submission and at acceptance: the vault applies only recorded sets, in order, so
  every `exitNonce` is above the nonce of any view accepted before it (`withdrawBond` relies on it).
- Founders (Decision 14): a founder is one only while it holds its set-0 key **and** is `Active` or
  `Inactive` (an `Exiting` or terminal record is none; `getRelayer` `founder`). `foundersReachT`
  applies the 20,000 founder cap as the vault counts it: the founders among the **signer-set members**
  of now (`Active`, or `Inactive` for divergence alone for less than 7 days) against `T` of the member
  count, which is what the next recorded set holds. It is used for the H4 cap rule only (the link, and
  the cap proposals of Task 16); `N` and `T` of mints, attestations and digests count `Active` relayers.
- `proveFalseSignature` is closed (`state`) until the link (see "Slashing by proof").

## Community voters and admission after activation (Task 10; §5.4, §8.5, D18, D19)

**Voters.** `registerVoter()` (every state; returns the voter slot) registers the caller as a
community voter, eligibility unknown. At most `MAX_VOTERS` (1,024) slots; when all are taken a
registration evicts the **oldest** (registration time, then slot) evictable voter: one accepted
false, or one without an accepted positive value for 90 days (counted from its registration day
when it never had one), and never one whose vote is marked on an open (`Applied`) application
(evicted and later admitted as a relayer, it could otherwise vote twice on the same application);
with none it is refused (`limit`, finding 3). A wallet registers once
(`state`). The pending `voters` tallies of a reused slot are cleared. The lazy update (Task 18) also
evicts **stale** voters, without an accepted positive value for 90 days (also one accepted false that
long), never one whose vote is marked on an open application, and drops free slots at the end of the
table; a voter accepted false more recently stays registered (`getVoter` `eligible` 0) until a
registration needs its slot.

**The `voters` attestation** (Normal, Active relayers): `chunkIndex|chunkCount|wallet:E,...`, the
registered voters sorted by raw key, 64 per chunk (≤ 16 chunks), period today or yesterday. Each
value is tallied per element with the voter slot as subject (plan Decision 9): positive at `T`,
negative at more than half of the active relayers, decided once per day; the decision sets the
voter's eligibility for that day (a late acceptance of an older day changes nothing). Wallets that
are not registered voters are skipped. One submission per relayer per (day, chunk): the same chunk
again (every value agreeing with what the relayer recorded) records nothing and re-evaluates the
elements against the `T` of now (the threshold-drop rule); any other payload is `limit`; a value
opposite to the one the relayer gave the same voter in another chunk is `mismatch`. Relayers
attest the list every day (like `conditions`), so spam registrations are accepted false and become
evictable within a day. A voter is **eligible** on a day when its last accepted value is true and a
positive value was accepted in the 90 days before.

**The vote** (`voteApplication(relayerId, yes)`, Normal, also paused): the applicant is `Applied`
and `now < voteEnd` (`time`); never the applicant's own node wallet (`vote`). An `Active` relayer
votes as a relayer: its yes counts while it is `Active` (D19). Anyone else votes as a voter
registered **strictly before** `voteStart` and eligible now (`vote`); its yes stays counted when it
later loses eligibility (D18). One vote per wallet, final (`vote`): a wallet that is both a voter
and a relayer holding a slot is marked on both sides (the bitmap of voter slots, 128 bytes, and a
mask of relayer slots). The vote **passes** as soon as `yesRelayers ≥ max(1, ceil(N/3))` and
`yesTotal ≥ max(1, ceil(E/3))`, where `N` is the Active relayers, `E` the voters registered before
`voteStart` and eligible now together with the Active relayers (each wallet once), `yesTotal` the
voters' yes votes plus `yesRelayers`; `passedAt` is recorded by the vote (or the `activate`) that
makes it hold, and a passed vote stays passed. The `max(1, …)` guard means no admission without at
least one Active relayer's yes (I18). `voteStart` = `appliedAt` and `voteEnd` = `appliedAt` + 14
days for an application made in Normal; an applicant left `Applied` by Bootstrap gets `voteStart` =
the link time and `voteEnd` = the link time + 14 days, so voters registered before Normal began
count for it and it needs the community vote like any later applicant (D18; `getApplication` shows
`voteStart`). At the end of a pause
`Voters.onUnpause(start, end)` runs: every open application whose `voteEnd > start` gets
`voteEnd += end − start` (finding 9), and a passed one whose 90 days of retries were still running
gets `passedAt += end − max(start, passedAt)` (so `passedAt` shows the passing time moved by the
pause). While the pause is open a vote is checked against the end it will have,
`voteEnd + (now − since)` when `voteEnd > since`, so a vote is not refused just before the unpause
extends it (Task 10 ruling).

**activate(relayerId)** (anyone, Normal, not paused; returns `Active`, `passed` or `Rejected`): not
passed and before `voteEnd` → `vote`; not passed at or after `voteEnd` → `Rejected` (`rejectedAt`;
the slot is freed at once, its approvals and attestations cleared when it is reused, Decision 8;
`withdrawBond` 7 days later credits the bond to `csReturn` after the free-claim-slot check and
compacts the record; a bond not withdrawn is credited to `csReturn` by the lazy compaction 30 days after
the rejection, when a claim slot takes it and not while paused, or earlier (from 7 days) when a new
application needs its record slot, Task 18, SPEC-AMEND; then the node wallet may bond and apply again, with
a new signer key, M1).
Passed: with the conditions accepted true on today or yesterday (the last decided day all true,
Decision 23) and `N < 64` → `Active`, the vote data dropped, and a new signer set recorded when the
membership allows one (`Registry.syncSignerSet`: at least 2 members, the next nonce, sorted by
signer, `freezeFounders` true, so the vault never meets a set it rejects); otherwise `passed`, and
later calls retry until `passedAt` + 90 days, then `Rejected`. No check against the vault cap (D20).

**Residual risks** (requirement f, §3.3 item 10):

- *Sybil voters.* Registration is free, but a voter counts only once the relayers accept it
  eligible: 500,000 CS of one-year delegations from other wallets per voter (D19). One holder can
  still back several voters with 500,000 CS each (accepted residual, §9). Voters registered after
  the vote started (`voteStart`) never count (neither in `E` nor as votes), so a holder must register
  them before a target's vote opens; to admit a relayer it also needs one third of the Active relayers' yes.
- *Inflating `E` to block admissions.* Eligible Sybil voters that do not vote raise `E` and so the
  one third of all voters an honest applicant needs. The cost is the same 500,000 CS per voter; the
  remedy is governance and the community, not the contract.
- *Shrinking `E` after voting.* A voter's yes stays counted when it loses eligibility, and `E` is
  evaluated now: voters that vote yes and then let their delegations lapse lower the threshold. The
  delegations are one-year ones, so this needs delegations expiring inside the 14-day window.
- *Registration griefing.* Anyone can fill the free slots with unattested wallets; they are not
  evictable until accepted false (the next day's `voters` attestation, by a majority) or 90 days
  without a positive value, so honest registrations can be refused (`limit`) for about a day after
  each wave, at the cost of the transaction fees. Evicted wallets can re-register only into slots
  that are free or evictable.
- *Relayer collusion.* `T` colluding relayers can accept Sybil voters as eligible (from N ≥ 14, `T`
  is below a majority) and can vote yes themselves, so they meet both thirds with fewer outside
  votes; they can already do worse (mint), and the rejection side (`false`) needs a majority.
- *A repeat after a registration.* A relayer's repeat of a `voters` chunk that now names a voter
  registered since its first submission is `limit` (it differs from what was recorded); the
  re-evaluation then waits for another relayer's submission or the next day.

## Pause (Task 14; §8.9, §5.4 pause/approveUnpause, §5.12; D2, D9, D16, H2, C1)

The same rules as the vault's `PauseLib`. An **episode** runs from the first pause to its end;
`nonce` numbers the episodes (1, 2, …).

- **pause(reason)** (`"paused"` or `"full"`), once linked, in every state: by a signer-set member
  (Active, or Inactive for divergence alone for less than 7 days: it keeps its pause right, M7;
  `not relayer` otherwise). `reason` at most 80 printable ASCII characters (`limit`, `mismatch`).
  Checks in this order: once per episode (`state`), not before `noPauseUntil` (`time`: 7 days after
  the relayer's last pause, 30 days after a pause declared unfounded), membership. The first pause
  opens an episode (`by`; single level: `burnForEvm` passes for net amounts below 1,000, D2). A
  second distinct relayer makes the **full** level (`second`, `fullUntil = now + 72 h`, D9): small
  burns stop too. At `fullUntil` it falls back to the single level (lazily, by block time, D16);
  every later distinct relayer renews it to its own `now + 72 h` (one pause per 7 days each). A
  pauser can never renew its own. At most 64 pausers per episode (`limit`).
- **Mint-mismatch** (§5.7 step 5): full, does not expire, `mismatch` true, opens an episode if none
  is open (`by` -1). Approvals are refused with `mismatch`; it ends only through the conflict
  proposal (Task 16 calls `PauseState.clearMismatch(now, registry)`: with no relayer pauser the
  episode ends, with end effects; otherwise the relayers' pause stays at its own level). A relayer
  pausing during it becomes `by` (no 72 h level).
- **approveUnpause(nonce, unfounded)** by an Active relayer (`not relayer`): while paused another
  nonce is `mismatch`; when nothing is paused, a nonce of an ended episode answers `"done"` (late
  approvals record nothing) and any other `mismatch`. One approval per slot: a repeat records
  nothing (the first `unfounded` stays) but counts again, so the pause can end after N dropped.
  Approvals count among the Active relayers of now (`mask & activeMask`). Returns `"pending k"`;
  at `U = max(T, ceil(2N/3))` the episode ends: `"unfounded"` when at least `U` declared it so,
  else `"unpaused"`. Approvals are not reset by a later pauser in the same episode (as the vault's
  `Unpause` signatures, which name only the nonce).
- **End of an episode**: every pauser's `pausesMs += end − since` (the whole episode, also for a
  later pauser; it extends the bond release after `leave` and the excess-bond release, C1), the
  vote clock moves (`Voters.onUnpause`), and if unfounded every pauser gets `unfoundedUntil` and
  `noPauseUntil` at least `end + 30 days` (status `Inactive`, reason 16, refreshed at once for up to
  15 pausers, the rest at their next call or `updateStatus`; it leaves the signer set). Both levels,
  the pausers and the approvals are cleared; `nonce` stays.
- **While paused** (§5.12): open are transfers, `burnForEvm` (single level, below 1,000),
  `deliverCs`/`claimCs`, return addresses, `voteApplication`, `registerVoter`, `cancelApplication`,
  `appeal`, cancels, `attest`, `submitDigest`, `updateStatus`, `proveFalseSignature`,
  `rotateSigner`, `pause`, `approveUnpause`. Refused with `paused`: `approveMint`, orders,
  `activate`, `applyRelayer` and the CS `bond`, `leave`, `withdrawBond`, `withdrawBondDeposit`.

## Buyback slots, epochs and rewards (Task 15; §8.4, §5.8 `payees`, §8.6; D1; Decisions 17, 18, 26, 30)

- **Fund.** Bridge fees and swap fees go to `buybackFund` (`getAccounts` `fund`). **Epochs** are 7
  days of 168 hour slots from `epochStart`, the start of the hour of the first call in Normal. The
  first call after an epoch ends rolls it (whole epochs, whether or not `closeEpoch` ran):
  `epochFund` = the whole fund at that moment, `sliceBudget = floor6(epochFund / 168)`; fees that
  arrive later wait for the next roll. Lazy order in every call (Decision 30, `Lazy.run`; see "Bounded
  state, compaction and lazy work"): epoch roll (and the status refresh of at most 15 relayers whose
  participation flag changed) → band roll of the UTC day → digest snapshot → slot buyback → mint
  expiry → proposals → relayer compaction → voter eviction → auto proposals → excess bond release →
  Gate → method body, within the call's 50 lazy updates. The roll records no signer set: the method's
  own end (`settleStatuses`, `leave`, `rotateSigner`) or the next such call does, so a call records
  at most one set. A call that fails keeps none of it.
- **Slots** (D1 option d). The first call of each hour slot (block time; a regressing time is the
  same hour, so two calls at the same `now` run one slot) runs its buyback before anything else:
  it buys CS from the lowest asks, oldest first, **inside the day's band** (rolled first, F13), no
  price limit, **no swap fee**, at most **25 fills**, for `min(sliceBudget, buybackFund)` csUSDC.
  The makers are paid from the fund (`Ledger.settle`), the fills count in the band like any other
  (qualifying only at ≥ `bandMinTrade`), the CS stay in the rewards (`getAccounts` `rewards`, part of
  `csLiabilities`, §10 I4). The first call consumes the slot whether or not it bought: paused or
  blocked, without a reference price, with an empty book or no budget it buys nothing and never
  throws. Skipped slots are not caught up; an unspent slice stays in the fund (it is part of the
  next epoch's fund). `buybackTick()` (anyone; Normal, not paused, not blocked: `paused`/`blocked`
  otherwise) only triggers the slot and returns `slot <hour index> bought <cs> for <csUSDC>` of the
  current hour's slot, whichever call ran it.
- **Participation** (Decision 17, §8.4 step 6), per relayer slot and epoch, for the `Active`
  relayers of the moment: **expected** one digest per hour slot (every hour with a call has a
  snapshot), today's `conditions` and yesterday's `participation` report per UTC day (counted at the
  first call of the day), one approval per minted deposit; **done**: a digest of an `Active`
  submitter (once per period; an `Inactive` relayer's digest is compared, not credited), today's
  `conditions` and yesterday's report (once per relayer and day; a repeat, the other chunk of a
  report, another day's period count nothing, so old reports cannot pad the count), the approvals
  of a minted deposit: the slots in the minted hash's mask at the mint and later approvers of the
  same data within 10 minutes of the mint (once per slot and id; approvals of ids never minted
  count nothing). Each `conditionDivergences` pair counted in the epoch takes one done away (never
  below 0; rewards only). `vault`, `voters`, `link` and `payees` submissions are not counted.
  A relayer `Inactive` for participation **alone** has one digest expected per hour slot and its
  digests count (it cannot attest or approve): this measures its recovery for the inactivity rule
  only; it is never eligible for that epoch's rewards (not Active for the whole epoch).
  `getRelayer` shows the current epoch's `participation`.
- **Inactivity** (§8.6, fix round 1): at each roll, done below 50 % of expected over the two
  complete epochs before the roll is "low". A relayer that is not low (measured, or nothing
  expected) loses the participation reason (IR 1); a flagged relayer that stays low keeps it, so the
  flag clears only on measured recovery (its digests). Low `Active` relayers get it lowest ratio
  first (then lowest slot), **only while at least max(3, T of the current signer set) relayers stay
  Active** after the roll: a fleet-wide stop never takes the bridge below a working `T`. The roll
  refreshes at most 15 statuses; the rest move at their next call or `updateStatus`.
- **Eligibility** (§8.4 step 5, Decision 18), snapshot at the roll: `Active` for the whole epoch
  (`activeSince`, the start of its current Active run, at or before the epoch start) and done ≥
  80 % of expected (nothing expected counts as 100 %).
- **Shares** (fix rounds 2–3). At the roll each eligible relayer's `share = floor6(pot / n)` (pot = the
  CS bought in the ended epoch plus `carry`; with nobody eligible everything carries over) goes to the
  **pending entry of its slot** (`getEpoch` `pending`), so every eligible relayer always has room.
  The entry keeps the relayer id, its own copy of the payee list accepted for that epoch and the
  `ownerShare` of the roll (a later `Params` change does not touch it). A later share of a relayer
  that still has an entry is added to it and paid with the kept list. **Unpaid shares are never
  merged into a later pot nor redistributed.** Only the pot's rounding remainder joins `carry`.
- **Departed relayers.** When `applyRelayer` gives a slot to a new relayer, the previous holder's entry
  is paid at once (in one piece, as below) or moved to the **departed** table (`pending` with
  `"departed": true`, at most `MAX_DEPARTED` = 8), which later closes pay first. When that table is
  full, `applyRelayer` is refused (`limit`) until a close pays a departed entry. That needs claim
  slots, which `deliverCs` (anyone) frees, so the refusal is never permanent. A departed share
  below 0.001 CS goes to the CS dust.
- **Close.** `closeEpoch()` (anyone; Normal, also paused or blocked) first retries the owed amounts,
  then pays the departed entries, then the pending ones (by slot), each **in one piece**:
  - `ownerShare` (rounded down) and the rounding of the payees go to `csReturn`;
  - the rest goes to the payees pro rata of their amounts (rounded down); without a list the whole
    share goes to `csReturn`;
  - a payee part below 0.001 CS joins the `csReturn` part, and a `csReturn` total below 0.001 joins
    the first payee's, so every amount paid is at least 0.001 CS;
  - the parts are summed per wallet;
  - a live share below 0.001 CS waits for later shares.

  At most **100 credits per call**, one per wallet paid. An entry that does not fit the claim and
  owed tables is **skipped and kept**, and the close goes on with the others. Returns `more` when
  the budget ran out before every entry was visited, else `done` (skipped entries wait for a later
  call; `getState` `epochCloseDue` stays true while any departed entry or live share of at least 0.001
  CS is pending; a live share below 0.001 waits for later shares and keeps nothing due, Task 16).
- **Owed** (fix rounds 1–3): an amount no claim slot takes is kept as **owed** to its wallet
  (`getEpoch` `owed`, at most `MAX_OWED` = 256 wallets, enforced, part of `rewards` in
  `getAccounts`). Owed holds only amounts of at least 0.001 CS, so it never fills with dust.
  - Owed amounts are retried first at every `closeEpoch`; a retry uses one of the 100 credits only
    when it credits.
  - A wallet that gets a credit while it has an owed entry receives that amount too (the entry is
    removed); a part routed to owed joins the wallet's existing entry.
  - An entry is planned before any change. A wallet with a claim is credited. One without takes a
    new claim entry while the call's pool allows: the free slots plus the claims below 0.001 CS that
    `CsBook.credit` may displace to the CS dust, counted once per call without encoding keys, less
    the plan's own small claims it tops up. Otherwise the amount goes to owed.
  - Existing claims are credited first, and credits never displace a wallet credited in the same
    call (`credit` with an exclusion set).

  Measured: `close(100)` at maximum state ≈ 13–18 ms JIT-warm in the unit runner (835 ms with
  `-Xint` in fix round 2).
- **Payees** (`attest` kind `payees`, see the payload table): the period is the current epoch index,
  the chunk the relayer id; at most `MAX_PAYEES` = **16** entries per relayer (the spec says up to
  100; the owner's decision in fix round 3, with `MAX_HOLDERS` lowered to 14,000 to make room), the
  largest delegators first. One list per relayer and epoch is accepted (at `T` active relayers); it replaces
  the relayer's previous list and is never blocked: the roll copies a relayer's list into its pending
  entry. Lists of ended epochs are dropped at the roll.

## Governance (Task 16; §8.7, §5.4, §5.10, §8.8 D4, §11; D20, D21, D22; Decisions 16, 22, 26, 27)

- **Methods.** `propose(kind, key, value)` (an `Active` relayer, `not relayer` otherwise; returns the
  id), `vote(proposalId, yes)` (an `Active` relayer; `"pending k"` or `"passed"`; changeable until
  `votingEnd = created + 14 days`, `time` after), `execute(proposalId)` (anyone; `"executed"`),
  `releaseExcessBond(relayerId)` (anyone; the CS released). `propose`, `vote`, `execute` are open in
  Normal, paused and blocked; `releaseExcessBond` not while paused (§5.12).
- **Kinds** (key, value; text ≤ 80 / ≤ 120 printable ASCII, `limit`/`mismatch`; decimals plain, no
  sign or exponent, ≤ 6 decimals, `mismatch`):

  | Kind | Key | Value | Pass | Immediate |
  |---|---|---|---|---|
  | `param` | a `getParams` key except `minDeposit` | decimal (whole number for `bandIdleDays`, `minDonors`, `creditsConfirmations`) | majority; two thirds for `minWithdrawal` (§11) | no |
  | `admitVersion` | the version | `""` | majority | at `passedAt` (Decision 16), not while paused |
  | `retireVersion` | an admitted version | `""` | majority | yes; retires 14 days after execution |
  | `price` | `""` | the conservative price | majority | when lower |
  | `cap` | `""` | `cap\|dailyCap` (csUSDC) | two thirds (D20) | when neither rises |
  | `bond` | `""` | CS for new applicants | two thirds (D20) | no |
  | `block` | `""` | `""` | majority | yes |
  | `migration` | the new Credits contract (not zero, not this contract) | the new vault | majority; only while blocked and the vault view shows `withdrawOnly` (`state`, Decision 27) | no |
  | `conflict` | the deposit id | one of the two data hashes of `Mints.conflicts` for it (`mismatch`; Decision 22) | majority | no, but it executes while paused |
  | `reserve` | the slashed relayer id, or `pool` (the pooled reserve of compacted records, Task 18: `reimburse` only) | `return` (needs an appeal), `prover`, `reimburse\|0x<keccak of the reservePayees payload>` | two thirds (D4) | no |
  | `gasParams` | `""` | `gasFee\|gasPoolTarget\|maxRefundPerTx\|maxRefundGasPrice\|maxRefundPerHour` in wei | majority | no |
  | `minDeposit` | `""` | USDC | two thirds (D22) | no |

- **Passing.** Yes votes are slot masks counted among the `Active` relayers of now: majority `yes > N/2`,
  two thirds `yes ≥ ceil(2N/3)`. `passedAt` is set by the first call (a vote, an `execute`, or any
  call's lazy update that reaches the proposal step within its budget, Task 18) at which it passes before `votingEnd`; the first call at or after `votingEnd`
  decides it once (passed, `passedAt = votingEnd`, or failed). `execute` re-checks the votes among the
  Active relayers of now (`vote`) and every hard cap (below).
- **Window.** `[max(passedAt, votingEnd) + 7 days, + 21 days]` (`time` outside); the immediate kinds
  from `passedAt` (re-checked: a cap or price change that no longer lowers waits for the normal
  window). While paused only a risk-lowering change and the conflict resolution execute (`paused`).
- **Hard caps (§11) at propose and execute** (`cap`): `Params.validate` (bridge fee ≤ 1, swap fee ≤
  1 %, `minWithdrawal ≥ 1` and `≥ bridgeFee + 1`, conversion rate ≤ 10 %, conversion min ≤ max ≤ 100,
  band down 1–20 %, up 5–100 %, qualifying fill 10–10,000, idle days 1–30, owner share ≤ 50 %,
  delegation minimum ≥ 500,000 CS, donors 2–64, max donor share ≤ 90 %, signing depth 10–10,000);
  `minDeposit` 2–1,000 USDC and above `bridgeFee` (the vault allows 1; 2 so that a mint to a new holder
  nets at least 1 csUSDC after the fee); bond ≥ `MIN_BOND`; cap ≤ `MAX_CAP`, ≤ 20,000 while the founders
  reach `T`, `dailyCap ≤ cap/5` in units, both positive and at most twice the stricter (lower) of the
  attested vault view and the last executed cap proposal, which also decides raise or lowering, and
  a raise at most once per 7 days (from the last executed raise); price positive, at most twice the
  current, a raise at most once per 7 days; gas values ≤ 0.1 POL, 500 POL, 5 POL, 5,000 gwei, 25 POL
  in wei. `Params.validate` is applied to proposals only, never to the deployed initial values or a
  test variant's.
- **Effects.** `param`, `minDeposit`, `bond` change `getParams` (a bond decrease sets every unslashed
  relayer's `excessReleaseAt = executedAt + 30 days` when its `bondCs` is above the new amount, D21);
  `price` changes the conservative price only: the band's reference comes from trades, so an open band
  does not move (it is used only to open the band at the link); `retireVersion`/`admitVersion` the
  admitted versions; `block` sets `blocked` (`getState`; orders, bonds, applications, activation and the
  buyback stop, §5.12; see "Permanent block, migration and end of life"); `migration` records the new
  contract and vault (`migrate` opens 7 days later); `conflict` ends the mint-mismatch pause of that id (`PauseState.clearMismatch`)
  and keeps the conflict record; `cap` and `gasParams` change nothing on Credits: the vault actions
  (`cap`, `block`, `migration`, `gasParams`, `minDeposit`) are listed by `getApproved` for the relayers to
  sign.
- **Slash reserve** (D4, N4). `return` credits the whole remaining reserve to the slashed relayer's
  `csReturn` (an appeal is needed), `prover` the prover's 10 % to the prover, `reimburse` the list of
  an accepted `reservePayees` attestation (`relayerId|reimburse|wallet:amount,...`, CS with 6 decimals,
  each ≥ 0.001, sorted by raw key, at most 16 entries, period = the proposal id). The list is fixed at
  propose time: the proposal's value carries the keccak of that payload text, and a submission of any
  other payload is refused (`mismatch`), so `T` attesters only confirm the proposed list and cannot
  choose the payees (fix round 1). Accepted at `T`, it is attached to the open proposal (Σ ≤ reserve −
  prover share, `cap`; at most 4 open proposals hold a list, `limit`); votes are refused (`state`)
  until it is attached; its bytes are dropped at execution or when the proposal closes. Every credit checks its claim slots first (`limit`).
- **Automatic pay-prover proposal** (N10): the lazy update (Decision 30: after the mint expiry) of any
  call in Normal creates a `reserve`/`prover` proposal (creator −1, `auto`) for every relayer slashed 30
  days ago without an appeal, at most 4 open at a time; the others wait for a later call.
- **Excess bond** (D21). `releaseExcessBond(id)`: not slashed and a release pending (`state`), `now ≥
  excessReleaseAt + pausesMs` (`time`), a free claim slot for `csReturn` (`limit`); credits `bondCs −
  bondAmount` and sets `bondCs = bondAmount` (an excess gone after a later raise pays nothing). The
  relayer's own next call (not paused, a slot free) releases it lazily. Only the bond is read, never
  the rewards; a slash voids it (`excessReleaseAt = 0`).
- **Bounds** (D24). At most 32 open relayer proposals, 3 per creator, and the last 4 of the 32 only
  for risk-lowering changes, `block` and `conflict` (`limit`; fix round 1: one relayer cannot hold the
  table); 4 open automatic ones; 48 records in all, packed (68-byte header, the text, the reserve
  payees); a new one evicts a closed one: the oldest failed, then expired, then executed, never the
  latest executed vault action of its kind (the highest `seq`, the last executed: Task 17). Closed proposals are removed 21 days after they closed
  (executed, failed at `votingEnd`, expired at the window end). A slot given to another relayer loses
  its votes (Decision 8).
- **Getters.** `getProposal(id)` → `{"id","kind","key","value","creator","auto","created","votingEnd",
  "passedAt","executedAt","status":"open|passed|executed|failed|expired","yes","no","n","need",
  "twoThirds","riskLowering","windowStart","windowEnd","yesSlots","noSlots","payees":[{"wallet","amount"}]}`
  or `""`; `getParams()` → the keys of `Params.KEYS` in that order (decimals as strings; `bandIdleDays`,
  `minDonors`, `creditsConfirmations` numbers) then `bondAmount` and `conservativePrice` (additive);
  `getApproved()` → `[{"proposalId","kind","seq","cap","dailyCap","target","gasFee","gasPoolTarget",
  "maxRefundPerTx","maxRefundGasPrice","maxRefundPerHour","minDeposit","executedAt"}]` ordered by
  `executedAt` (then id), `seq` the action's number among the executed ones of its kind (relayers map
  it to the vault nonce of that kind); `cap`, `gasParams`, `minDeposit` while their record is kept (21
  days, the latest of each kind never evicted), `block` and `migration` from the lifecycle state for as
  long as the block and the migration hold (unused keys `""`; `cap`/`dailyCap` csUSDC with 6 decimals,
  `target` the new vault, gas values in wei, `minDeposit` in 10⁻⁶ units; F14). `getState` `creditsConfirmations` and
  `proofDepth` follow the parameter.

## Permanent block, migration and end of life (Task 17; §8.10, §5.4 migrate/withdrawBond, §5.12; Decisions 19, 27, 28)

- **Block** (`block` proposal, majority, risk-lowering: executes at `passedAt`): `blocked` at once
  (`getState`), `blockedAt`, and `userUsdcAtBlock` = the held vault view's `userUsdc`. No new offers,
  fills or relayers: orders, `payable` `bond`, `applyRelayer`, `activate`, `voteApplication` and the
  buyback refuse `blocked`; cancels, `claimOrder`, `burnForEvm`, governance, attestations, pause and the
  CS paths stay open (§5.12). A mint while blocked converts nothing (no fills): the whole net is minted.
  **No bridge fee while blocked** (fix round 1): neither a mint nor `burnForEvm` charges one, so nothing
  enters the fund after the block and the single distribution below leaves nothing stranded.
- **Deposits accepted before the vault's block** (H6, I13): approvals keep minting until `T` relayers
  attest a vault view with `withdrawOnly = 1`; the first such view accepted **while blocked** sets
  `blockDepositLimit = blockedDepositId` (approvals of ids at or above it: `blocked`) and raises
  `userUsdcAtBlock` to that view's `userUsdc` when larger. **The 1 % base** is therefore the larger of
  the attested `userUsdc` held at the Credits block (the executed `block` proposal) and the one of the
  vault's own block (`permanentBlock`, the first `withdrawOnly` view attested while blocked). A `withdrawOnly`
  view before the Credits block records nothing, so `getState` shows `blockDepositLimit` -1 whenever
  `blocked` is false.
- **Remaining fund** (§8.10 step 4). The CS already bought are allocated by the normal closes (the epoch
  rolls as before). While blocked and not paused, the first `closeEpoch` also freezes the whole
  `buybackFund` into equal csUSDC shares of the relayers `Active` then (`floor6(fund / n)`, the rounding to
  the csUSDC dust; the relayer id of each slot is recorded) and the closes pay them, whole relayers
  within the call's 100 credits, each only to the relayer recorded for its slot, with "the same split",
  i.e. the `ownerShare`/payee split of a CS share: `ownerShare` (rounded down) and the payees' rounding to `csReturn`, the rest to
  the relayer's payees pro rata (its accepted list, else the list its pending share keeps, else none),
  credited to csUSDC balances (`Ledger.settle`, supply unchanged, I5). A payee without a balance while the
  ledger is at `MAX_HOLDERS` gets nothing (its part joins `csReturn`'s), so at most the 64 `csReturn`
  wallets pass the holder bound, once (≤ 2,560 bytes; `closeFund(100)` at maximum state ≈ 13–19 ms in
  the unit runner); a slot emptied or given to another relayer since the freeze pays its share to the
  csUSDC dust (counted by I5, nothing lost); with no `Active` relayer nothing is frozen. **Once**: no fee
  arrives after the block, so the freeze takes the whole remaining fund (a fund of zero closes it with
  nothing). `getState` `epochCloseDue` is true
  while the distribution has work; `closeEpoch` returns `more` until it is paid.
- **End of life** (§8.10 step 5, Decision 19; fix round 1). It binds the relayers that were in the
  vault's signer set at the block (`Life.boundAtBlock`: a vault signer whose removal by the vault was not
  seen by `blockedAt`); the others (dropped by the vault before the block, never a signer, `Rejected`, a
  founder that left in `AwaitingVault`) keep the normal exit rule. The end of life is reached at
  `blockedAt + 365 days` when the attested `userUsdc` is below 1 % of `userUsdcAtBlock` (or zero), and
  at `blockedAt + 730 days` in any case (`time` before). The **final release** (`Life.finalRelease`) is
  the end of life and either `now ≥ blockedAt + 730 days` or a `userUsdc` of 0 in the latest view, counted
  only once a `withdrawOnly` view was attested after the block (`blockDepositLimit ≥ 0`): neither the
  default zero nor a view from before the block releases anyone early. For a bound relayer
  (`Life.checkBoundRelease`, fix rounds 2–3), besides `now ≥ exitAt + 30 days +` its pauses for
  `withdrawBond` (proofs stay possible until then), bond CS leaves only:
  - at the **final release**, for every bound relayer (the fallback: the last members can exit by time
    alone, so nobody may ever sign or attest the vault's set update); or
  - for **a member the set can lose** (its `leave` kept the recorded set at ≥ 2 members and recorded a
    new set), also earlier: the end of life **and** the vault applied a set without it (view
    `signerNonce ≥ exitNonce`, `state`; `removedFromVaultAt + 30 days`, `time`), as in Normal.

  **A member that cannot be removed** (the set would fall below 2, so the vault keeps its key) may
  `leave` only from the final release (no set below 2 is recorded; `state` before). So each relayer
  gets its bond either once the vault applied a set without it, or at the final release (a view attested
  after the block showing an empty vault, or 730 days), the last two included;
  - **every path that moves bond CS out applies the same rule** while blocked: `withdrawBond`,
    `releaseExcessBond` and the lazy excess release (non-throwing guard in `begin`).

  `removedFromVaultAt` is the acceptance time of the view that showed the removal, so a removal the
  vault applied just before the block but attested after it binds the relayer: conservative, a longer
  wait, never a loss.

  **Residual risk (for the final security review).** At their final release the last two members
  (or more, if relayers left only that way) still hold signer keys the vault cannot drop (a set needs 2
  members) and get their bonds back. With userUsdc = 0 nothing is left to steal; at 730 days with
  funds left, `T` of these keys can sign false claims over the **remaining vault funds** (userUsdc
  under the vault's own cap and daily cap) with no bond at stake, and a false signature is no longer
  slashable once the bond is gone (only until `exitAt + 30 days`). The holders are told to withdraw well
  before 730 days (§8.10 step 5).
- **migrate(amount, newCreditsAddress, fallbackEvmAddress)** (§5.4; Decisions 27, 28): Blocked +
  migration only, not paused (`state` / `paused`); from the migration proposal's `executedAt` + 7 days
  (`time`). `newCreditsAddress`: the user's canonical Credits address, not all zero, not this contract,
  not the new contract (`address`);
  `fallbackEvmAddress`: the user's own Polygon address, valid, not zero, not `link.vault`, not
  `USDC_TOKEN`, not the new vault (`address`); `amount ≥ minWithdrawal` (`amount`) and `≤
  vaultView.dailyCap` (`cap`: split it), a balance of `amount` (`amount`). **No bridge fee**: the whole
  amount is burnt and recorded as a kind-1 withdrawal (`to` = the new vault, `creditsTo`, `fallback`);
  returns its id. The vault pays a kind-1 claim to its migration target only from its own
  `migrationTime()` (its `setMigration` + 7 days, always later than `executedAt + 7 days`) and pays the
  fallback at once before it: **relayers and the claim page hold every kind-1 claim until
  `migrationTime()`** (Decision 27; carried to the relayer plan and the claim page). The contract does
  not enforce the hold.

## State matrix (§5.12; Task 17)

`Gate.row` gives, per method, the columns (Bootstrap, AwaitingVault, Normal, Blocked, Blocked +
migration) where it is open and whether the pause or the full pause closes it. A refused call answers
`state` when the column is closed (a lifecycle state, or "—"), `blocked` for a Normal method closed by
the block, then `paused`. `unit/GateTest.java` writes the two §5.12 tables from the spec text and
compares every cell with `Gate.check` (also blocked or blocked + migration with the pause or the full
pause); `harness/test_state_matrix.py` calls every method once in each state. The token methods and the
order cancels are closed before Normal, as §5.12 says (fix round 1). One reviewed deviation from the
text: `withdrawBond` is open in Bootstrap (N7: a founder that left in AwaitingVault after the state went
back to Bootstrap; the spec is being amended). Methods outside §5.12: `setSignatureUrl` like
`setRelayerReturn`; `rotateSigner` from Normal; `withdrawBondDeposit` in every state but paused
(Decision 7); `releaseExcessBond` in Normal and blocked, not paused (D21).

## Withdrawals

`burnForEvm(amount, evmAddress)` returns the withdrawal id (no bridge fee while blocked). It needs `amount ≥ minWithdrawal`
(5 csUSDC), `amount − bridgeFee ≤ vaultView.dailyCap` (`cap`: split a larger withdrawal, so no claim
waits in the vault's queue), an `evmAddress` that is lowercase `0x`+40 hex, not zero, not the vault
and not `USDC_TOKEN` (`address`), and a balance of `amount`. While paused only net amounts below
1,000 csUSDC pass, none during a full pause (`paused`). The bridge fee goes to the fund, the net
is burnt and recorded as a kind-0 claim. When 2 × `WITHDRAWAL_BUCKET` records are kept, the oldest
`WITHDRAWAL_BUCKET` become one root (`getWithdrawalRoot`); every 1,024 bucket roots fold into one
fold root (`getWithdrawalFoldRoot`); relayers keep the full records.

## Relayer registry

`applyRelayer(evmWallet, evmSigner, csReturn, signatureUrl, nodeApi, version, walletSig, signerSig)`
returns the relayer id. It needs a bond deposit (`payable` `bond`) of exactly the bond amount
(`bond`), which becomes `bondCs`; `walletSig` and `signerSig` are the `Bind` signatures (§4.1) of
`evmWallet` and `evmSigner`, both mandatory (the signer proves it holds its key), with the node
wallet's nonce: 0, or the `bindNonce` its last compacted record reached (`signature`); an `evmWallet` bound to no other relayer and
not a registered signer key, an `evmSigner` different from `evmWallet`, never registered before (M1)
and not a relayer's `evmWallet`, a `csReturn` other than the contract, an `https://` `signatureUrl`
(≤ 200 characters) and a `nodeApi` of 1–128 printable characters (`address`). At most 8 `Applied`
and 64 records in all (`limit`): `Exited` and `Cancelled` records are compacted at once, and a
`Rejected` record counts until it is compacted (`withdrawBond`, or the lazy compaction 30 days after the
rejection; Task 18, so the map never holds more than 64 records). The record gets the
lowest free slot (0–63); the mint approvals left by the slot's previous holder are cleared first
(Decision 8).

Every later `Bind` and every `Leave` signs the record's current `bindNonce` (shown by
`getRelayer`), which then grows by one, so a used signature never passes again (`signature`):
`setRelayerReturn(csReturn, walletSig)` (signed by `evmWallet` over the current `evmSigner`) and
`rotateSigner(evmSigner, walletSig, signerSig)` (signed by `evmWallet` and the new key over the
unchanged `csReturn`; both signatures mandatory; status `Active` or `Inactive`; at most 16 keys per
record; open from `Normal` on). A rotation of a relayer in the current signer set records a new set,
and is refused (`state`) when that set cannot be recorded (fewer than 2 members). `cancelApplication()` (status `Applied`, 7 days after
applying, `time`) credits the bond to `csReturn` and removes the record: node wallet, Polygon wallet
and slot are free again, the signer key never; the record's `bindNonce` stays as the node wallet's
nonce floor, so no `Bind` or `Leave` signed for the old record passes again. `setSignatureUrl(url)` changes the URL at once. A
relayer's node wallet cannot `setReturnAddress` (`state`): its CS go to `csReturn`.

Signer sets (Decision 14) hold the `Active` relayers and those `Inactive` for divergence alone for
less than 7 days, sorted by signer; set 0 has `freezeFounders = false`, every later set `true`,
`foundersToAdd` is always empty. A set with fewer than 2 members is never recorded: the last one
stays current, and a relayer that left the set gets as `exitNonce` the first set recorded after.

## Relayer lifecycle in Normal (Task 9; §7.6, §7.7, §8.6)

**Status rules** (`Status`): an `Active` or `Inactive` relayer is `Inactive` while it has a reason, and
`Active` again, with the same bond and no vote, once none is left:

- **orphans**: more than 3 orphan marks in the last 7 days (an approval of a deposit minted with other
  data, or a second hash; `Mints` marks a slot once per id);
- **divergence**: digest divergence marks in 3 of the last 24 digest periods (condition attestations
  never count: they lower rewards only);
- **conditions**: **30 fail days** in the current fail run of §5.3. A day decided false (one condition
  accepted false by more than half of the active relayers) counts once; a day decided true ends the run
  and resets the count; an undecided (unknown) day neither counts nor ends the run. The rule counts
  decided-false days, never `now − failSince`, so a gap of unknown days adds nothing;
- **unfounded**: 30 days after a pause declared unfounded (Task 14 sets `unfoundedUntil`);
- **participation**: set and cleared at the epoch roll (Task 15; see "Buyback slots, epochs and
  rewards"): done below 50 % of expected over the two complete epochs before the roll.

The rules run lazily: for the caller's record at the start of every relayer method in Normal
(`approveMint`, `attest`, `submitDigest`, `setSignatureUrl`, `setRelayerReturn`, `rotateSigner`,
`leave`), for the relayers a call marks (orphans, divergence, a decided conditions day) at its end, and
for any relayer through `updateStatus(id)` (anyone; returns the status). A call refreshes at most 16
records (`MAX_STATUS_UPDATES`: at most 15 by the lazy epoch roll, which charges them to the 50 lazy
updates, and at most 16 by the method itself, the caller and the relayers it marked); the rest
keep their marks and move at their next call or `updateStatus`. Relayers call `updateStatus` for the
others each cycle, since membership also changes with time alone.

`N`, `T` and every mask count the `Active` relayers of now (masks are derived from the statuses at
evaluation time), so an `Inactive` relayer's approvals and attestations stop counting at once and
count again when it is `Active`; mint and attestation records of a slot are cleared only when the slot
is given to another relayer.

**Signer set** (Decision 14): members are the `Active` relayers and those `Inactive` for divergence
alone, for 7 days from the moment an `Active` relayer became so (`divergentSince`; any other reason
ends that membership for the rest of the spell). At the end of each such call the contract compares
the membership of now with the last recorded set and records a new set when it differs; with fewer
than 2 members nothing is recorded, the last set stays current and a relayer that left gets the first
later set as `exitNonce`. A relayer back in a set has its `exitNonce` and `removedFromVaultAt` cleared.

**Digests** (§7.6): the first call of each hour in Normal takes the snapshot (`totalSupply`,
`nextWithdrawalId`, signer nonce, `mintedBelow`; the last 2 kept, `getSnapshot`).
`submitDigest(period, digestHash, version)` (`Active` or `Inactive` relayers: an `Inactive` relayer's
digest is compared, not counted): `period` the current or the previous hour with a snapshot (`time`),
one per relayer per period (the same hash again is re-counted, another is `limit`), returns `pending k`, `accepted` or `divergent`. When a hash
reaches `T` active submitters it is the period's digest; the submitters of every other hash get a
divergence mark, and so does every later submitter of another hash (`divergent`). Every distinct hash
is kept (at most one per slot, so at most 64 per period, 2 periods): nothing is evicted, so there is
no churn to defend against.

**leave(walletSig)** in Normal (not paused): an `Active` or `Inactive` relayer; the `Leave` signature of
`evmWallet` over the current `bindNonce` (`Bind.verifyLeave`), which then grows by one; an empty
signature is accepted after 180 days `Inactive` (`signature` otherwise). Refused (`state`) when the
relayer is a member and the set would fall below 2 members. Status `Exiting`, `exitAt = now`, a new
set is recorded and its nonce is the `exitNonce` (a relayer already out of the last set keeps its
`exitNonce`).

**withdrawBond()** of an `Exiting` relayer (not paused): the vault view shows `signerNonce ≥ exitNonce`
(`state` before), `now ≥ exitAt + 30 days +` the pauses it started and `now ≥ removedFromVaultAt + 30
days` (`time`). A relayer that was never a vault signer (in no recorded set and none left, so
`exitNonce` −1: it became `Active` only while no set of 2 could be recorded) has the time rule alone,
so its bond is never locked for ever. The bond goes to `csClaimable[csReturn]` only (a free claim slot checked first, skipped
for a bond of 0), the record is `Exited` and compacted. While blocked, a relayer in the vault set at the
block follows the end-of-life rule instead (see "Permanent block, migration and end of life").

**Threshold drops** (fix round 1): when a relayer becomes `Inactive`, `T` may drop below what a
pending hash already has. A relayer re-sending the **same** hash it backs (mint approval, exact
attestation payload including a participation chunk, digest) records nothing new and gets the tally
re-evaluated against the `T` of now, so the hash is accepted (and the differing submitters marked);
a different hash is still `limit`. The repeat counts once for participation. No new data enters, so
it opens no churn. (A later differing digest is not kept, so its repeat is `limit`.)

## Slashing by proof, slash reserve, appeal (Task 11; §8.8, D4, Decisions 11, 13, 14)

`proveFalseSignature(id, kind, to, amount, creditsTo, fallback, sigHex, merklePath)` returns the
slashed relayer's id. Open in every state once linked (C1): Normal, paused, full pause, blocked.

1. The signed data is hashed as `hashStruct(Claim)` for every claim the vault's `_validateClaim`
   accepts: kind 0 (`creditsTo`, `fallback` `""`) or 1 (other kinds `proof`), a positive amount with
   at most 6 decimals up to a uint256 of 10⁻⁶ units (`amount`), checked addresses (`address`). The
   digest uses the vault domain of the link; `sigHex` must recover a signer (`proof` for an invalid
   or high-`s` signature or `v` ∉ {27, 28}).
2. The signer is a key of `signerHistory`, current or rotated (M1), whose record is kept and still
   holds a bond: `bondCs > 0`, not `Exited`, `Slashed` or `Cancelled` (so an `Applied`, `Active`,
   `Inactive`, `Exiting` or `Rejected`-with-bond record); otherwise `proof`. A `Rejected` record is
   terminal (no slot) but counts in the 64 records until compacted (Task 18), so slashing one never
   takes the map past 64. The lazy compaction (Task 18) removes `Slashed` records (Rejected-origin ones
   first) 30 days after the slash once their automatic pay-prover proposal was created (or they
   appealed), no reserve proposal concerning them is open (N10; `Gov.reserveOpen`) and their reserve
   is empty or `max(slashedAt, appealAt) + 90 days` passed; what is left of the reserve moves to the
   pooled reserve, spent by `reserve`/`pool` reimbursements (see "Bounded state, compaction and lazy
   work").
3. The prover (caller) is neither the relayer's node wallet nor its `csReturn` (`proof`). The
   relayer's `evmWallet` and `evmSigner` are Polygon keys and name no Credits wallet, so nothing
   more can be checked: a relayer proving its own signature from another wallet loses the whole
   bond and can at most get the 10 % share back, and only by a two-thirds vote.
4. The signature is false (`Proof.isFalse`; otherwise `proof`) when:
   - `id ≥ nextWithdrawalId + 64` (unsigned, as the vault's `uint64`); ids in `[next, next + 64)` are
     not provable;
   - `id` is kept in full, its hash differs and `now − record.time ≥ proofDepth × 2,000 ms`
     (`proofDepth` = max(100, 10 × `creditsConfirmations`) blocks of `getState`: 100 blocks = 200 s
     now); `merklePath` must be `""`;
   - `id` is compacted and `merklePath` proves a different true leaf. **Format** (Decision 13 with
     the D24 folds): `0x` + hex of `trueLeaf(32) ‖ log2(WITHDRAWAL_BUCKET) siblings` (8 at 256,
     bottom first, index `id mod WITHDRAWAL_BUCKET`), verified against `getWithdrawalRoot(bucket)`
     while the bucket's fold is open; once folded (`getWithdrawalRoot` `""`), followed by 10 more
     siblings (index `bucket mod 1,024`) and verified against `getWithdrawalFoldRoot(bucket / 1,024)`
     (one path of 18 siblings at index `id mod 262,144`). The length must be the one of the bucket's
     case. A compacted record has no time rule.

   A correct signature is never provable: its id is below `nextWithdrawalId`, its hash is the kept
   record's, and for a compacted id the fixed-length path binds the leaf at that index to the stored
   root (a different verifying leaf needs a keccak collision), whatever path a prover sends.
5. **Slash**: status `Slashed` (out of every mask and of the signer set; the slot stays held until
   the record is compacted, so mint, attestation and digest records are not cleared); the whole
   `bondCs` goes to the slash reserve (`getAccounts` `reserve`, part of `csLiabilities`), 10 % of it
   (rounded down) earmarked for the prover; an application's vote data is dropped. A new signer set
   is recorded when one of at least 2 members can be (Decision 14); otherwise the last set stays
   current and the relayer's `exitNonce` is the first later set.

The reserve part of a record (`reserveCs`, `proverShare`, `prover`, `slashedAt`, `appealHash`,
`proverProposal`; `getReserve`) lives on the relayer record, so it is bounded by the records and is
compacted with them (§5.1); `Registry.slashReserveCs` is the total. Nothing is paid now: any use
needs a two-thirds vote (Task 16), and every CS credit it makes must check a free claim slot first.

`appeal(evidenceHash)` (caller's record `Slashed`, every state after the link): `0x` + 64 hex, not
zero (`mismatch`), before `slashedAt + 30 days` (`time`), once (`state`). The slash stays in force.
30 days after a slash without an appeal the lazy update of any call in Normal creates the automatic
pay-prover proposal (N10; `proverProposal` true once created; see "Governance").

## Mint approvals: the relayer rule

`approveMint(depositId, to, amount, maxCsPrice, evmTxHash, version)` returns `pending k`,
`minted`, `done`, `mismatch` or `evicted` (§5.7). The contract keeps at most 3 distinct data hashes
per deposit id. A new hash evicts the one with the fewest active approvers (ties: the newest),
never the minted one. An evicted slot may rejoin a hash that is present but never add a new one:
if its hash is absent the call records nothing and returns `evicted`. A recorded approval
(`pending k`) can therefore be evicted later, by other relayers' calls.

**Rule for relayers:** an approval is final only when the id is minted. Until then, once per round
(every poll of the deposit), read `getMint(id)`; if the relayer's slot is in no hash's `slots`
(listed in `evicted`, or absent because the entry expired after 30 days or the slot was reused),
send the same `approveMint` again. The answer `evicted` means the hash is absent for now: try again
next round. A relayer never approves different data for the same id.

Why it is needed and why it is enough (`MintsTest`): with one approval per relayer, `a < T`
attackers can evict the honest hash and leave it below `T` for good (the review schedule N = 7,
T = 4). With the rule they cannot:
- every eviction of the honest hash needs an attacker slot that has never added a hash, so there
  are at most `a − 2` such evictions;
- the i-th of them removes at most floor((2 + i) / 2) honest approvals, because the two other
  hashes must have at least as many active approvers, and those approvers are attackers;
- in total that is fewer than `T ≤ 7` honest approvals (at most 6 for a = 6), so some honest
  approval always remains in the hash, and the hash stays present;
- once the attackers' fresh slots are spent, the evicted honest relayers rejoin it at their next
  round, so it reaches `T` within `a + 2` rounds.

After the mint the evicted mask is cleared, so any relayer may record a dissenting hash and
`mint-mismatch` detection cannot be suppressed.

## EIP-712 and vectors

`Eip712` holds the type strings of §4.1 and §6.2 verbatim. Ids, nonces, deadlines and chain ids
passed as `long` are encoded as unsigned 64-bit, so `-1` is 2^64−1 (Decision 29). `Keccak` and
`Secp` are the pure-Java code of `probes/executor/SigProbe.java`.

- `testvectors/eip712.json` (vault messages) belongs to the vault plan; `CryptoTest` and
  `test_crypto.py::test_vault_vectors_match` only read it.
- `testvectors/bind.json` (`Bind`/`Leave`, chain id 80002, keys K1–K3 of `eip712.json`, fixed
  Credits keys in the generator) is generated by
  `python3 tests/harness/eip712.py bind-vectors > ../../testvectors/bind.json` and checked by
  `tools/vectors/verify_eip712.py`; CI regenerates it and fails on any difference.
- The getters `bindDigest`/`leaveDigest` take neither chain id nor contract key, so `bind.json`
  is checked in `CryptoTest.testBindVectors` (explicit chain id and contract key) and the getters
  in `test_bind_digest_live_80002` against eth-account at the live harness address.

## Attestations

`attest(period, kind, payload, version)` returns `pending k`, `accepted` or `evicted` (§5.8). The payload is
1–4,096 printable ASCII characters without spaces (`limit` above, `mismatch` when malformed);
`version` as for `applyRelayer` (from activation on, an admitted version). Who attests: in
`Bootstrap` the `Applied` relayers (`conditions`, `participation`), in `AwaitingVault` the active
founders (`link` only), in `Normal` the `Active` ones (`conditions`, `participation`, `vault`,
`voters`, `payees`, `reservePayees`); `not relayer` otherwise; an unknown kind is `mismatch`. Participation (Task 15) counts only today's `conditions` and yesterday's
`participation` report, once per relayer and day (`evicted` records nothing); see "Buyback slots,
epochs and rewards".

Counting (plan Decision 9): each relayer submits once per `(kind, period, chunk)`: the same payload
again is re-evaluated and records nothing (see "Threshold drops" above), another payload is `limit`. Exact-payload kinds keep `keccak256(payload)` with a mask of submitter slots, at most 4
hashes per key: a fifth evicts the open (not accepted) hash with the fewest counted submitters
(ties: the newest); with no open hash a new one is refused (`limit`). As for mint approvals, a
slot whose hash was evicted may rejoin a hash that is present but never add a new one: `attest`
then records nothing and returns `evicted`. **Rule for relayers:** until its payload is accepted,
once per round read `getAttestation(kind, period, chunk)`; if the slot is in no hash's `slots`,
send the same payload again (`evicted` means its hash is absent for now: try next round).
The same holds for `approveMint` (`evicted`, see above). A call that throws records nothing: when
the submission that would accept a participation chunk throws `mismatch` (the two chunks do not
form one list of keccak `listHash`) or `limit` (8 chunks already waiting, or `recentTrusted` full),
the relayer keeps re-sending its payload in later rounds, as after `evicted`, until `accepted`. Each
eviction of the honest hash needs an attacker slot that never added a hash, so fewer than `T`
attackers run out of evictions and the re-sent honest payload reaches `T` (AttestTest liveness
tests: the reviewer's churn schedule, a greedy adversary and 400 random ones).

Periods: participation days stay pending while they are in the 30-day window (no day pushes out
another; the day's tallies stay after acceptance, so further reports of the day can still be
accepted); every other kind keeps at most 2 periods: a new period drops the older one (a period
older than both is refused with `time`). The period of `vault` is the hour index and only the
current or the previous hour is accepted; `link` has the single period 0; `conditions` the
current or the previous UTC day: no slot can push a pending period out with a future one. List kinds are tallied per element with a yes-mask and a
no-mask; `u` sets neither. Acceptance:

- `Normal`: a value good for its subject (a condition true, a report chunk) at `T` active
  submitters; a value that harms it (a condition false) at more than half of the active relayers.
  Below 14 active relayers `T` is the majority; from 14 on a positive value needs fewer. An
  element is decided once, by the first rule it meets.
- `Bootstrap`: nothing is accepted before at least 3 applicants are counted; then a value needs
  at least 2 votes and more than half of the applicants other than the subject (3 applicants: the
  two others), for both outcomes; a report chunk: 2 votes and more than half of the applicants.
  Bootstrap outcomes of conditions are not final: they are re-evaluated against the current
  applicants at every submission about the subject, and `getConditions` shows them evaluated now.

### Payload formats (plan Decision 10)

Decimals with `.` and no exponent; csUSDC amounts and prices with exactly 6 decimals; CS amounts
with exactly 6 decimals unless whole CS is stated; booleans `1`/`0`; tri-state `1`/`0`/`u`;
integers in decimal without sign or leading zeros; Credits wallets base58; Polygon addresses
lowercase `0x`+40 hex; hashes lowercase `0x`+64 hex. Lists of wallets are sorted ascending by the
raw 32-byte key compared as unsigned bytes (not by the base58 text), each once. A list cut for
the 4 KB cap holds 64 entries per chunk: `chunkCount = max(1, ceil(n/64))`, chunk `i` (0-based)
holds entries `[64i, 64i+64)`.

| Kind | Payload | Period |
|---|---|---|
| `conditions` | `relayerId:DTF,...` sorted by id, every `Applied`/`Active`/`Inactive` relayer once (D delegations, T trusted in the last 30 days, F full node, each `1`/`0`/`u`); the submitter's own entry `uuu` | the UTC day index `floor(t / 86,400,000)`, today or yesterday |
| `participation` | `day\|chunkIndex\|chunkCount\|listHash\|w1,w2,...` (≤ 128 wallets, so `chunkCount` ≤ 2; an empty list is one chunk with no wallets); `listHash` = `keccak256` of the concatenated raw keys of the whole sorted list (`keccak256("")` when empty) | `day`, one of the 30 days before today (`time` otherwise) |
| `vault` | `userUsdc\|nextDepositId\|cap\|dailyCap\|signerNonce\|withdrawOnly\|blockedDepositId` | hour index `floor(t / 3,600,000)`, the current or the previous hour |
| `voters` | `chunkIndex\|chunkCount\|wallet:E,...` sorted by key, `E` = `1`/`0`/`u`, ≤ 16 chunks of 64 | the UTC day, today or yesterday |
| `payees` | `relayerId\|wallet:amount,...` whole CS (1 to 10¹²), by amount descending then raw key, each wallet once, at most `MAX_PAYEES` (16; `limit`), `relayerId\|` = no payees; the relayer holds a slot | the current epoch index (`time` otherwise), chunk = relayer id (at most 64 lists per epoch); the roll copies the accepted list into the relayer's pending share (Task 15) |
| `link` | `vault\|chainId\|initialSignerSetHash\|cap\|dailyCap\|conservativePrice` | 0 only |
| `reservePayees` | `relayerId\|purpose\|wallet:amount,...` CS with 6 decimals, by key | proposal id (Task 11) |

Conditions: the runs of §5.3 move when a day of a relayer is decided: all three values accepted
true continue (or start) the ok run and end the fail run; one value accepted false does the
reverse; a day with undecided values extends neither (a Bootstrap outcome overturned to undecided
leaves the runs as they are). Kept for today and yesterday only. In `Normal`, a value an `Active`
relayer submitted that differs from the decided one on the same element (subject, condition) on
two consecutive UTC days adds one to its `conditionDivergences`, which lowers its rewards only
(Task 15); it never counts toward the divergence rule that makes a relayer inactive (§5.8
findings 1b and 8).

Participation reports: every relayer submits the report of day D from its first cycle of D+1 and
retries until `accepted`. Each chunk is matched separately (`accepted` when the chunk is); a list
of one chunk applies at once, a chunk of a two-chunk list waits (at most 8 such chunks in all,
`limit`) until a chunk with the same `listHash` and `chunkCount` is accepted for the other index,
and the two must form one sorted list whose keccak is `listHash` (`mismatch` otherwise; a single
chunk is checked at submission). A wallet is trusted on a day when **any** report of that day
accepted at `T` contains it: every accepted report is OR-ed into the trusted days, and the day
counts once in `reportDays`. A submission joining an accepted report answers `accepted`.
`recentTrusted` keeps at most 1,024 wallets over the 30-day window: a report that would add more
is refused (`limit`) until older days leave the window, so the trusted condition is unknown, never
false, meanwhile.
