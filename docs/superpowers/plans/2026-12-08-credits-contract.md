# CsUsdcBridge (Credits contract) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build `CsUsdcBridge`, the single Java smart contract on Credits that holds csUSDC, mints and burns it for the USDC bridge, keeps the relayer registry, bonds, attestations, community vote, slashing proofs, the CS ↔ csUSDC order book with its price band, the buyback and rewards, governance, pause, block and migration. Its tests prove it gives byte-identical results on the official executor 1518 and the community executor.

**Architecture:** One source file `contracts/credits/CsUsdcBridge.java` with exactly one top-level class. Each area of the spec is a nested `static final` class (Ledger, CsBook, Mints, Withdrawals, Registry, Attest, Trust, Voters, Book, Band, Rewards, Gov, PauseState, Life, Gate, plus the pure helpers Amt, Addr, Hex, Base58, Keccak, Secp, Eip712, Json). The nested classes never touch the SmartContract API: they take `now`, the caller and every input as parameters, so plain `java` unit tests can drive them without an executor. The outer class is thin. Each public method reads `initiator` and the block time once, runs the lazy updates, checks the state matrix (`Gate`), delegates to the nested classes, then applies money movements. There are two test layers: Java unit tests of the nested classes (local, seconds), and Python scenario tests through the node's executor harness on both executors (CI; locally with one copied jar). The two executors' traces are compared step by step.

**Tech Stack:** Java 11 (executor sandbox; compiled locally with `javac --release 11`), Credits SmartContract v3 API + `ExtensionTokenStandard` v1, Python 3 + pytest + thriftpy2 + base58 + eth-account (reference EIP-712 vectors and signatures), CreditsCommunity/node `ci/contracts/executor_harness.py` and `ci/testnet/run.sh`, GitHub Actions.

**Spec:** `docs/spec.md` (revision 7, 2026-12-09, D23 binding), mainly §0, §2.1, §3.1, §4.1, §4.2, §5, §6.2, §8.1–8.10, §9, §10, §11, §12.1, §12.2, §13, §16. Probes reused: `probes/executor/SigProbe.java`, `probes/executor/run_probes.py`, `probes/network/bridge_net.py`, `.github/workflows/probes.yml`.

**Pre-flight rulings (2026-12-09).** The rulings F1–F20 of `.superpowers/sdd/2026-12-08-credits-contract/preflight.md` §5 are applied below: csUSDC at scale 6 everywhere (F1, F2, F4), POL gas caps (F3), signer sets of at least 2 (F5), unsigned 64-bit ids and the `Bind` vector checks (F6, option b), migration only while blocked and withdraw-only (F7, option a), recipients the vault refuses (F8), the closed-form fill (F9), one lazy order (F13) and the smaller items F10–F12, F14–F20.

## Global Constraints

- Java 11 only; `public class CsUsdcBridge extends com.credits.scapi.v3.SmartContract implements com.credits.scapi.v1.ExtensionTokenStandard`; **exactly one top-level class**, every other class `static final` nested and `implements java.io.Serializable` if it is stored in state.
- Token: name `"Credits Bridged USDC"`, symbol `"csUSDC"`, `getDecimal()` = 6. No owner field, no admin method; `burn` always throws `"use burnForEvm"`, `setFrozen` always throws (no admin), `register()` is a no-op.
- `payable(BigDecimal amount, byte[] userData)` returns String; every invalid payment MUST throw (the node then returns the CS).
- No contract-to-contract calls (`invokeExternalContract`, `@UsingContract` forbidden); never `getBalance`; CS leaves only through `deliverCs`, one `sendTransaction(contractAddress, to, double)` per call with no user data, ≤ 10⁸ CS, rounded down to 6 decimals, `BigDecimal.valueOf(d) ≤ intended` else lower by 0.000001 (L1).
- Units (§4.2): csUSDC `BigDecimal` scale 6 (D23, the same 6 decimals as USDC); CS scale 6; prices csUSDC per CS scale 6, tick 10⁻⁶; the EVM `amount` is the csUSDC amount in 10⁻⁶ units as `uint256`, with no rescaling; Credits address = base58 of 32 bytes; Polygon address = lowercase `0x` + 40 hex, checked; a Polygon recipient or fallback is never zero, the vault (`link.vault`) or the USDC token (`USDC_TOKEN`, Decision 28), because the vault refuses such a claim for ever.
- Rounding: amounts paid out round down, amounts charged round up; every rounding difference goes to a dust account so §10 I4/I5 hold exactly.
- Time: only `getBlockchainTimeMills()`, read once per call; lazy updates only (no timers); a call whose `now` is lower than the last seen time treats it as equal (never throws, never goes back).
- Determinism (byte-identical on 1518 and community): only `TreeMap`/`TreeSet`/`ArrayList`/arrays in state; never a `HashMap`/`HashSet` keyed by an enum or by an object without a value `hashCode`; statuses and kinds are `int` constants, not enums; no lambdas or streams stored or used in state paths; no `Random`, no `System.currentTimeMillis`, no floating point except the one `double` given to `sendTransaction`.
- Errors: `IllegalStateException` whose message starts with one of `paused`, `blocked`, `not relayer`, `version`, `mismatch`, `amount`, `address`, `bond`, `cap`, `time`, `proof`, `limit` (§5.13) or the three prefixes this plan adds: `state`, `signature`, `vote` (see Decisions). Format: `"<prefix>: <detail>"`. A failed call keeps the previous state and emits nothing.
- Bounds (§5.1, §5.11): every collection has a bound in code; a call that would exceed it throws `limit`. Per call: ≤ 50 fills, ≤ 50 lazy updates, ≤ 100 reward allocations, ≤ 1 emitted transfer; buyback slot ≤ 25 fills. Serialized state < 1 MB, every call < 1 s at maximum state on both executors (the node waits 4 s, `executor_receive_timeout`).
- Signer sets: the contract never records a signer set with fewer than 2 members (the vault refuses `n < 2` in `VaultSigLib.validateSet` and needs `nonce == signerNonce + 1`, so one such set would freeze every later set; Decision 14).
- Thresholds: `T = max(2, min(floor(N/2)+1, 7))`; `U = max(T, ceil(2N/3))`; governance majority `yes > N/2`; two-thirds `yes ≥ ceil(2N/3)`.
- Hard caps (§11): bridge fee ≤ 1 csUSDC; swap fee ≤ 1 %; `minWithdrawal ≥ 1` and `≥ bridgeFee + 1`; conversion rate ≤ 10 %, conversion max ≤ 100; band down 1–20 %, up 5–100 %, qualifying fill 10–10,000, idle days 1–30; owner share ≤ 50 %; delegation minimum ≥ 500,000 CS; donors ≥ 2, max donor share ≤ 90 %; signing depth ≥ 10; bond ≥ `MIN_BOND` = 50,000 CS; `MAX_CAP` = 1,000,000 USDC; cap ≤ 20,000 while founders reach `T`; `dailyCap ≤ cap/5`; cap increase ≤ ×2; gas fee ≤ 0.1 POL, pool target ≤ 500 POL, refund per tx ≤ 5 POL, gas price ≤ 5,000 gwei, refund per hour ≤ 25 POL (the vault's `GasPoolLib` limits; checked in wei by `Params.validate` for the `gasParams` proposal, so the spec's initial values 0.01 POL, 50 POL, 0.5 POL, 500 gwei and 2.5 POL pass).
- EIP-712 type strings exactly as in §4.1 and §6.2 (copy them verbatim into `Eip712`).
- Tests: every Python test runs on both executor jars in CI, and the run fails on any differing trace step except the deploy-time token-standard field, the one accepted difference (§12.1; `compare_traces.py` excludes it, F16). Heavy jobs run only on GitHub Actions, never on the shared server; locally only the Java unit tests and single-jar harness runs.
- Project rules: never touch the local mainnet node `mainnet-pruned-c3/` except reading/copying its executor jar and JDK into a scratch dir; GitHub texts in English; no release tags or merges of consensus-relevant changes without the user's approval.

## Review Focus

1. **BigDecimal arguments in unusual forms** (`5.000000000`, `1E+3`, `-0`, `0.000000001`, 10⁹⁹): a user expects trailing zeros and exponent forms of a valid value to be accepted (scale normalised), and anything negative, zero, beyond 6 decimals (csUSDC and CS), or absurdly large to throw `amount`, never to create dust. Pinned in Task 1 (`AmtTest.testNormalisesScaleAndExponent`) and Task 3 (`test_payable_cs_amount_forms`).
2. **Malformed `payable` user data** (empty, > 128 bytes, invalid UTF-8, extra `|` fields, spaces, `1e-2`, negative or 7-decimal prices, unknown command, upper case `ASK`): every one must throw so the node returns the CS. Pinned in Task 3 (`PayableGrammarTest.testRejectsMalformed`, `test_payable_malformed_refunds`).
3. **Many calls in the same block / equal or regressing block time** (re-execution, several transactions sharing a block): lazy updates, hour slots, epoch rolls and the daily band must run exactly once per period and never throw. Pinned in Task 15 (`RewardsTest.testSameTimeSlotRunsOnce`, `RewardsTest.testTimeGoingBackIsIgnored`).
4. **Address strings at the edges** (base58 of 31 or 33 bytes, the contract's own address, Polygon address in upper or mixed case, `0x0…0`, the vault address, the USDC token address, 41 hex chars, an all-zero new Credits address): refused with `address`, never stored. Pinned in Task 2 (`AddrTest.testCreditsAndEvmEdges`), Task 8 (`test_burn_address_edges`) and Task 17 (`test_migrate_address_edges`).
5. **One wallet in several roles** (a buyer hitting its own ask, a node wallet that is also a registered voter voting on its own application, a relayer whose `csReturn` equals its node wallet, a prover who is the slashed relayer's `csReturn`): self-fills execute but never count for `refPrice`, own-application votes are refused, `csReturn == nodeWallet` is allowed, the slashed relayer's own wallets cannot prove. Pinned in Task 13 (`BandTest.testSelfFillNotQualifying`), Task 10 (`test_vote_own_application_refused`) and Task 11 (`test_prover_cannot_be_slashed_relayer`).

---

## Decisions taken by this plan

The spec is silent or leaves room on these points. Each choice is the smallest one consistent with the spec.

1. **Source layout.** One file `contracts/credits/CsUsdcBridge.java`, sections in a fixed order (constants, helpers, ledgers, bridge, registry, attestations, voting, proofs, book, band, rewards, governance, pause, lifecycle, gate, outer methods). There is no build step that assembles fragments: what is reviewed is what is deployed.
2. **Two test layers.** Java unit tests (`contracts/credits/tests/unit/*Test.java`, a zero-dependency runner, compiled against minimal API stubs in `contracts/credits/tests/stubs/`) for nested-class logic. Python pytest scenarios (`contracts/credits/tests/harness/`) through the executor harness for the public API, the state matrix and parity.
3. **The CI workflow comes in Task 1, not at the end**, so every increment runs on both executors. Task 19 adds the performance-at-bounds job and makes parity a required check. The executor-fetch steps of `probes.yml` move into a composite action that both workflows use.
4. **Block time in the harness** is set through the module global `executor_harness.BLOCK_TIME_MS`, which the stub reads on every `GetDateTime`. Task 1 has a test that proves the executor sees the change.
5. **Polygon chain id** is a compile-time constant `EVM_CHAIN_ID = 137L` (Polygon PoS; Amoy 80002L, Anvil 31337L). `Bind` signatures are needed in `Bootstrap`, before any attestation can bring the chain id. Testnet builds substitute the constant through `tests/variants.py` (the same mechanism lowers `BOND_INITIAL`/`MIN_BOND` for the private network, where wallets hold too little CS). The `link` attestation must repeat the same chain id. The private-network and e2e variant is one fixed set, used by Task 20 and by the relayer plan's e2e harness: `EVM_CHAIN_ID=31337L BOND_INITIAL=100L MIN_BOND=50L BOND_MIN_PAYMENT=10L` (Anvil's chain id; a deployment for the Amoy testnet uses `EVM_CHAIN_ID=80002L`). `variants.py` has a CLI for other languages: `python3 contracts/credits/tests/variants.py SRC NAME=literal ... > OUT`. Relayers check the constant before applying by comparing their own `Bind` digest with the `bindDigest` getter. The USDC token address is a second compile-time constant, `static final String USDC_TOKEN = "0x…";` (lowercase; Polygon PoS `0x3c499c542cef5e3811e1192ce70d8cc03d5c3359`, Amoy MockUsdc `0x3ee03899ac4dac8e685852104c153131b1b36bf6`), substituted by the same `variants.py` (Decision 28); a run against Anvil passes the address of the MockUsdc it deployed as `USDC_TOKEN="0x…"` next to the fixed set.
6. **Extra error prefixes** `state` (method closed in this lifecycle state, or the record is in the wrong status), `signature` (`Bind`/`Leave` signature invalid) and `vote` (voting rule broken). A price outside the band throws `limit`; a withdrawal above `vaultView.dailyCap` throws `cap`.
7. **Bond deposits before `applyRelayer`** are kept in `bondDeposits: TreeMap<String nodeWallet, BigDecimal>` (≤ 16 wallets). The `bond` command needs ≥ 10,000 CS per payment and never takes the total above `params.bondAmount`. A wallet that never applies takes the deposit back with a new method `withdrawBondDeposit()`, 7 days after its last `bond` payment and not while paused. The CS are credited to its own `csClaimable`.
8. **Relayer slots.** Every non-terminal relayer has a `slot` 0–63, reused after compaction. Approvals, attestations, digests, unpause approvals, governance and relayer votes are 64-bit masks of slots. Counts always use `mask & activeMask` at evaluation time.
9. **List attestations** (`conditions`, `voters`) are tallied per element: each element keeps a yes-mask and a no-mask. A positive value is accepted at `T`, a negative one at `> N/2`, and `u` (unknown) sets neither. Exact-payload kinds (`vault`, `link`, `participation` chunks, `payees`, `reservePayees`) store only `keccak256(payload)` with a submitter mask; the submission that reaches acceptance supplies the body. Each relayer submits once per `(kind, period, chunk)`. When 4 distinct payload hashes exist, a new one evicts the hash with the fewest submitters (ties: the newest); its submitters may submit again. `voters` payloads are chunked like `participation` (≤ 4 KB, `chunkIndex|chunkCount|wallet:E,...`).
10. **Attestation payload formats** (decimals with `.` and no exponent; csUSDC amounts and prices with exactly 6 decimals; CS amounts with exactly 6 decimals unless whole CS is stated; booleans `1`/`0`; tri-state values `1`/`0`/`u`; integers in decimal; Credits wallets in base58; Polygon addresses lowercase `0x`+40 hex; hashes lowercase `0x`+64 hex). Wherever a list of wallets is sorted, the order is ascending by the raw 32-byte public key compared as unsigned bytes (not by the base58 text). A list chunked for the 4 KB cap holds 64 entries per chunk: `chunkCount = max(1, ceil(n/64))`, chunk `i` (0-based) holds entries `[64i, 64i+64)`, so every relayer cuts the same chunks.
    `vault` = `userUsdc|nextDepositId|cap|dailyCap|signerNonce|withdrawOnly|blockedDepositId`, period = hour index `floor(t/3,600,000)` (the digest period);
    `conditions` = `relayerId:DTF,...` sorted by id, covering every `Applied`/`Active`/`Inactive` relayer, one payload per relayer per day (the submitter writes `uuu` for its own entry), period = UTC day index `floor(t/86,400,000)`;
    `voters` = `chunkIndex|chunkCount|wallet:E,...` sorted, period = day;
    `participation` = `day|chunkIndex|chunkCount|listHash|w1,w2,...`, period = that day; `listHash` = `keccak256` of the concatenated raw 32-byte keys of the whole sorted list (empty list: `keccak256("")`);
    `payees` = `relayerId|wallet:amount,...` with whole CS amounts, sorted by amount descending then by key, period = epoch index, chunk = relayer id;
    `link` = `vault|chainId|initialSignerSetHash|cap|dailyCap|conservativePrice`, period 0; `initialSignerSetHash` = `hashStruct(SignerSet{nonce 0, the vault constructor's signers sorted ascending, their nodeWallets, their evmWallets, foundersToAdd [], freezeFounders false})`;
    `reservePayees` = `relayerId|purpose|wallet:amount,...` (CS, 6 decimals, sorted by key), period = proposal id.
    The relayer plan's `internal/attest/payload.go` implements exactly these; `contracts/credits/README.md` repeats them.
11. **`proofDepth` in time.** The contract cannot count blocks. A recent record is provable once `now − record.time ≥ proofDepth × 2,000 ms`, with `proofDepth = max(100, 10 × creditsConfirmations)`, which is 2,000 s at the initial value. This is conservative: blocks average 1.26 s. `getState` exposes `proofDepth` (blocks), so the relayer's prover uses the same time rule; the relayer's own signing guard stays in blocks (§7.4).
12. **Mint data hash** = `keccak256(pad32(depositId) ‖ to32 ‖ pad32(units(amount)) ‖ pad32(units(maxCsPrice)) ‖ evmTxHash32)`, where units are 10⁻⁶ integers (scale 6, the same as `Amt.units` and the vault's `uint64 maxCsPrice` in 10⁻⁶ csUSDC per CS; D23; `maxCsPrice` 0 = no limit) and `pad32` is big-endian, left-padded to 32 bytes. The relayer computes the same hash for its "never approve two data" record, and `getMint(id)` shows it. The mint record of the last 1,024 minted ids (hash and approver masks) is kept for `mint-mismatch` detection. Older minted ids answer `done`.
13. **Merkle proof format** for compacted buckets: `merklePath` = hex of `trueLeaf(32) ‖ log2(WITHDRAWAL_BUCKET) siblings(32 each)` (10 at the default bucket of 1,024). Buckets are always full (`WITHDRAWAL_BUCKET` leaves), so no leaf is promoted inside a bucket; the path length check follows the constant (F12). The proof is false when `trueLeaf` verifies against the root and differs from `hashStruct(Claim)` of the signed data.
14. **Signer sets.** Set 0 is recorded at `activateBootstrap` (the founders, sorted by signer address, `foundersToAdd = []`, `freezeFounders = false`), so the link attests its hash and the contract refuses a `link` payload whose hash differs. Every later set has `foundersToAdd = []` and `freezeFounders = true` (no founder is ever added after bootstrap; the vault treats `true` while already frozen as a no-op). Because the vault identifies founders by signer key, a founder that rotates its key (from set 1 on) stops being a founder on the vault; `foundersReachT()` on Credits counts the same way (active founders still holding the key they had in set 0), so the H4 cap rule agrees on both chains. Members are the `Active` relayers plus those `Inactive` for divergence for less than 7 days (§7.7). A new set is recorded on every change of membership or key, never with fewer than 2 members (F5): a voluntary `leave` that would take the set below 2 is refused (`state`); an involuntary removal (slash, inactivity, divergence) that would leave fewer than 2 still changes the relayer's status but records no new set, so the last valid set stays current until membership is back to at least 2, and the relayer's `exitNonce` is the first set recorded after it.
15. **Initial admitted versions.** At `activateBootstrap` the version hashes declared by the founders (from `applyRelayer`/`attest`, ≤ 16) are admitted. Before that, any version string of 1–80 characters is accepted. This is the deploy-time mechanism the relayer plan uses (its Decision 20): a relayer passes its executable hash (64 lowercase hex) as `version` in `applyRelayer` and `attest`, so the build the founders run is admitted at activation and any other build is refused with `version` until governance admits it.
16. **Urgent versions (L7).** `admitVersion` proposals execute as soon as they have passed, because the contract cannot see which build runs. `retireVersion` is risk-lowering, with a 14-day grace.
17. **Participation** = Σ done / Σ expected over approvals of minted deposits (within 10 min of the mint), digests, condition submissions and report submissions since the relayer became Active, counted per epoch. Inactivity (< 50 %) is evaluated over the current and the previous epoch (14 days) at each epoch roll.
18. **Rewards edge cases.** If a second epoch rolls before `closeEpoch` finished, the unallocated CS of the older epoch join the newer one's pot, with the newer one's eligibility. With no eligible relayer the pot carries over.
19. **End of life.** "12 months" = 365 days and "24 months" = 730 days. "`totalSupply + unpaid withdrawals`" is read from `vaultView.userUsdc`, the attested value that equals it, compared with its value at the block.
20. **Allowances** ≤ 20 non-zero spenders per owner (`limit`). Holder balances stay one per holder as the spec says. Task 19 measures 20,000 holders; if that breaks 1 MB or 1 s, the result is reported to the owner instead of inventing a rule.
21. **Getters returning structures** return compact JSON strings with keys in a fixed order (nested `Json` builder), for example `getWithdrawal`, `getRelayers`, `getSignerSet`, `getAsks`, `getMarket`, `getAccounts`. List getters cap `count` at 100.
22. **Conflict resolution** (`mint-mismatch`): the proposal value must be one of the data hashes that reached `T` for that id. Executing it clears the mismatch full pause and keeps the conflict record. It never re-mints.
23. **Bootstrap conditions** count for `activateBootstrap` when accepted true on the current or the previous UTC day, and for `activate` when accepted true on the current or the previous day ("not older than one day").
24. **csReturn "not a contract"** cannot be checked on chain (no API reads code). The contract refuses only its own address; the relayer console checks the rest. A contract `csReturn` only makes `deliverCs` fail, and the operator changes it with `setRelayerReturn`.
25. **Excess bond after a decrease (D21)** uses `excessReleaseAt = executedAt + 30 days`, extended by the pauses the relayer started. It is released at the relayer's next call or by `releaseExcessBond(id)`.
26. **Interface for relayers.** Arguments use the Variant types of §5.4: ids `long`, amounts `BigDecimal`, everything else `String`. Signatures (`walletSig`, `signerSig`, `sigHex`) are `0x` + 130 hex, `v` ∈ {27, 28}; hashes and digests `0x` + 64 lowercase hex; `merklePath` per Decision 13 (`""` when the id is not compacted); `creditsTo`/`fallback` of a kind-0 claim are `""`. Results that are not plain values are compact JSON with keys in this order (amounts as strings, csUSDC scale 6, CS scale 6, POL values as wei integer strings, times in ms, Credits keys base58, Polygon addresses lowercase):
    - `approveMint` → `"pending k"` | `"minted"` | `"done"` | `"mismatch"`; `attest` → `"pending k"` | `"accepted"`; `closeEpoch()` → `"done"` | `"more"`; `burnForEvm`/`migrate` → the withdrawal id.
    - `getState()` → `{"state":"Bootstrap|AwaitingVault|Normal","now","pause":{"on","full","mismatch","nonce","by","second","since","fullUntil"},"blocked","blockDepositLimit" (-1 = none),"nextWithdrawalId","mintedBelow","totalSupply","n","t","u","delayThreshold","creditsConfirmations","proofDepth","signerNonce","lastSlot","epochIndex","epochStart","epochCloseDue","link" (null or as getLink),"vaultView" (null or as getVaultView)}`.
    - `getLink()` → `{"vault","chainId","domainSeparator","initialSetHash"}`; `getVaultView()` → `{"userUsdc","nextDepositId","cap","dailyCap","signerNonce","withdrawOnly","blockedDepositId","period","at"}`.
    - `getMint(id)` → `{"id","status":"none|pending|minted|mismatch","hashes":[{"hash","count"}]}` (an id below `mintedBelow` whose record was dropped answers `minted` with no hashes).
    - `getWithdrawal(id)` / `getWithdrawalsFrom(id, n)` (n ≤ 100; compacted ids are skipped) → `{"id","kind","from","to","creditsTo","fallback","amount" (net),"time","hash"}` / a list of them; `getWithdrawalRoot(bucket)` → hash or `""`.
    - `getRelayers()` / `getRelayer(id)` → `{"id","nodeWallet","evmWallet","evmSigner","csReturn","signatureUrl","nodeApi","status":"Applied|Active|Inactive|Exiting|Exited|Slashed|Rejected|Cancelled","founder","slot","appliedAt","bondCs","bindNonce","orphans","divergences","inactiveReasons","version"}` (`founder` = Decision 14's rule).
    - `getSignerSet(nonce)` (`-1` = latest) → `{"nonce","signers","nodeWallets","evmWallets","foundersToAdd","freezeFounders","hash","recordedAt"}` (`nodeWallets` base58, parallel to `signers`) or `""` if unknown.
    - `getSnapshot()` → `{"period","totalSupply","nextWithdrawalId","signerNonce","mintedBelow"}`.
    - `getApproved()` → the executed vault actions still to sign, `[{"proposalId","kind":"cap|block|migration|gasParams|minDeposit","cap","dailyCap","target","gasFee","gasPoolTarget","maxRefundPerTx","maxRefundGasPrice","maxRefundPerHour","minDeposit","executedAt"}]` (unused keys `""`); a `gasParams` proposal value is `gasFee|gasPoolTarget|maxRefundPerTx|maxRefundGasPrice|maxRefundPerHour` in wei; a `minDeposit` value is the amount in USDC with up to 6 decimals, exported as `minDeposit` in 10⁻⁶ units (D22, D23), e.g. `"20000000"` for 20 USDC; `cap` and `dailyCap` are csUSDC decimal strings with exactly 6 decimals (the general rule of this decision; the relayer converts them to 10⁻⁶ units for the vault's `Cap` message, F14); gas values are wei integer strings. A `migration` entry is signed by relayers as soon as it appears; the kind-1 claims it enables are held until the vault's `migrationTime()` (Decision 27).
    - `getVoters(from, count)` → `[{"slot","wallet","registeredAt","eligible":1|0|-1}]`; `getTrust(wallet)` → `{"wallet","trusted":1|0|-1,"trustedDays","reportDays"}`; `getReportDays()` → `{"baseDay","days":[...]}` (accepted report days of the last 30); `getCsClaimable(wallet)` → CS amount; `getParams()` → `{key: value}` with the keys of Task 16.
    These names and formats are what the relayer plan's `bridgecalls.go` and `payload.go` implement; a change here is a change there.
27. **Migration state and timing (F7, option a).** A `migration` proposal is refused (`state`) unless the contract is `blocked` and the attested `vaultView.withdrawOnly = 1` (the vault's `setMigration` reverts `NotWithdrawOnly` otherwise, §8.10). `migrate` opens at the proposal's `executedAt + 7 days`. The vault's `migrationTime()` is its own `setMigration` time + 7 days and is always later, and the vault pays a kind-1 claim submitted before it to `fallbackTo` at once; so relayers and the claim page read `migrationTime()` and hold every kind-1 claim until then (carried to the relayer plan and the claim page). The contract does not enforce the hold.
28. **Recipients the vault refuses (F8).** `burnForEvm` refuses an `evmAddress` and `migrate` a `fallback` equal to `USDC_TOKEN` or `link.vault` (`address`; zero is already refused by `Addr.evm`), and `migrate` refuses an all-zero `newCreditsAddress` (`address`). The vault's `_validateClaim` reverts `BadClaim` for ever on these, and the burn on Credits is final.
29. **Ids and nonces as unsigned 64-bit (F6a).** `hashClaim`, `hashBind` and `hashLeave` encode the `long` id or nonce as an unsigned 64-bit value (`Long.toUnsignedString` semantics, then `pad32`), so `-1` encodes 2^64−1. The harness passes `L(-1)` for the vectors with id or nonce 2^64−1 (`claim-max`, `bind-max`). Contract counters never reach 2^63, so this only matters for the vectors and for proofs over signed ids beyond the margin.
30. **Lazy update order (F13).** One fixed order inside `begin`: epoch roll → band roll (day) → digest snapshot → slot buyback (unless paused or blocked) → mint expiry → proposals → relayer compaction → voter eviction → auto proposals → excess bond releases → method body. The band roll precedes the buyback so a slot never buys outside the day's band (§5.9).

## Cross-plan interfaces

The phase 2 plans share interfaces. Ownership: the vault plan (`2026-12-08-usdt-vault.md`) owns the vault ABI, events, EIP-712 encoding of vault messages, nonce kinds and `testvectors/eip712.json`; this plan owns contract method names, getter formats, attestation payloads, the mint data hash and the `Bind`/`Leave` encoding with `testvectors/bind.json`; the relayer plan (`2026-12-08-relayer.md`) adapts to both.

**Consumes**
- From the vault plan: `testvectors/eip712.json` (vault Task 2, generator `contracts/evm/script/GenVectors.s.sol`, read-only here) and `tools/vectors/verify_eip712.py` (used on `bind.json`); the type strings of §6.2 (the Solidity field `fallbackTo` is `fallback` in the type string, the vectors and here); the vault constructor's founder triples, sorted by signer, which define signer set 0 and the `link` hash; vault `signerNonce()` starts at 0 (constructor set), so the first `SignerSet` it applies has nonce 1; `freezeFounders = true` on a frozen vault is a no-op; founders are signer keys (vault Decision 6); the vault refuses a signer set with fewer than 2 members (`VaultSigLib.validateSet`), refuses a claim whose `to`/`fallbackTo` is zero, the vault or the token or whose kind-1 `creditsTo` is zero (`_validateClaim`), accepts `setMigration` only while `withdrawOnly`, and pays kind 1 to the target only from `migrationTime()` (`MigrationLib.pay`).
- From the relayer plan: nothing in code. Relayers call the methods of §5.4 with the formats of Decision 26 and pass their executable sha256 as `version`.

**Produces**
- `testvectors/bind.json` (Task 2): `Bind`/`Leave` vectors, schema of `eip712.json`.
- Method names exactly as §5.4 (`approveMint`, `burnForEvm`, `migrate`, `deliverCs`, `attest`, `submitDigest`, `pause`, `approveUnpause(nonce, unfounded)` where `nonce` is the Credits pause nonce of `getState().pause.nonce`, `proveFalseSignature`, `releaseExcessBond(relayerId)`, `rotateSigner`, `leave`, …) and the getters of Decision 26 (adds to §5.4: `getState`, `getLink`, `getVaultView`, `getMint`, `getSnapshot`, `getApproved`, `getVoters`, `getTrust`, `getReportDays`, `getCsClaimable`, `getParams`, `bindDigest`, `leaveDigest`, `claimHash`, `pauseHash`, `recover`, `getTime`).
- Attestation payloads of Decision 10, mint data hash of Decision 12, proof time rule of Decision 11, Merkle proof format of Decision 13 (bucket = `WITHDRAWAL_BUCKET` = 1,024 leaves, leaf index = `id mod 1024`).
- The digest is only compared as a hash here (`submitDigest(period, "0x…", version)`); its encoding belongs to the relayer plan (its Decision 10).
- CI: `.github/workflows/contract.yml`, the composite actions `.github/actions/credits-executors` (Task 1) and `.github/actions/credits-testnet` (Task 20, used by the relayer e2e job); the private-network variant `EVM_CHAIN_ID=31337L BOND_INITIAL=100L MIN_BOND=50L BOND_MIN_PAYMENT=10L` and the `variants.py` CLI.
- Deploy-time admitted versions (Decision 15).
- The `USDC_TOKEN` constant and its values (Decision 5, 28); the kind-1 hold until the vault's `migrationTime()` (Decision 27), which the relayer plan and the claim page implement.
- Units and chain (D23): csUSDC and USDC share 6 decimals, so a Claim/Deposit `amount` is the csUSDC amount in 10⁻⁶ units as `uint256` (`Amt.units`), never ×10¹⁰; prices scale 6; POL values (gas parameters) in wei; chain ids 137 (Polygon PoS), 80002 (Amoy), 31337 (Anvil, private network and e2e).

**Order across plans**
1. Vault Tasks 1–2 and 4b (`VaultHashes`, `testvectors/eip712.json` regenerated for `CreditsUsdcVault` on chainId 80002, `verify_eip712.py`) land before this plan's Task 2 Step 5.
2. This plan's Task 2 (`bind.json`) lands before the relayer plan's Task 5.
3. This plan's Tasks 1–17 and the vault plan's Tasks 3–11 land before the relayer plan's Task 31; this plan's Task 20 (`credits-testnet` action) before the relayer plan's Task 33.
4. A change to Decision 10 or 26 after the relayer plan's Task 10/20 is written must be carried into `bridgecalls.go`/`payload.go` in its Task 31.

---

## File structure

| Path | Responsibility |
|---|---|
| `contracts/credits/CsUsdcBridge.java` | The contract (single top-level class, nested areas) |
| `contracts/credits/README.md` | How to build, test locally (unit and one-jar harness) and in CI; the getter JSON formats; the payload formats of Decision 10 |
| `contracts/credits/tests/stubs/com/credits/scapi/v3/SmartContract.java`, `.../v1/BasicTokenStandard.java`, `.../v1/ExtensionTokenStandard.java`, `.../annotations/Getter.java` | Compile-only stubs with the exact v3/v1 signatures (copied from `contract-executor/sc-api-support`), used by local `javac` and unit tests |
| `contracts/credits/tests/unit.sh` | `javac --release 11` contract + stubs + unit tests, then runs `UnitTests [Class[.method]]` |
| `contracts/credits/tests/unit/UnitTests.java`, `Check.java` | Reflection runner (`test*` static methods of the listed classes) and assertions (`eq`, `isTrue`, `throwsPrefix`) |
| `contracts/credits/tests/unit/<Area>Test.java` | One file per nested area (AmtTest, CryptoTest, LedgerTest, …) |
| `contracts/credits/tests/harness/conftest.py` | pytest options `--node --jar --jdk --trace-dir`, session executor, `bridge` fixture, trace dump per test |
| `contracts/credits/tests/harness/bridge.py` | `Clock`, `Bridge` wrapper (call/ok/fails/get/pay), argument helpers, `Relayer` actors, `bootstrap()`, `link()`, `normal()` fixtures |
| `contracts/credits/tests/harness/eip712.py` | Reference encodings with eth-account (`Claim`, `SignerSet`, `Bind`, `Leave`, `Pause`), Merkle reference, mint data hash |
| `contracts/credits/tests/harness/test_<area>.py` | Scenario tests per area |
| `contracts/credits/tests/compare_traces.py` | Compares the per-test traces of two jars; exit 1 on any difference |
| `contracts/credits/tests/variants.py` | `with_constants(source, {NAME: literal})` for testnet/network variants, and the CLI `variants.py SRC NAME=literal ...` (Decision 5) |
| `testvectors/bind.json` | Shared `Bind`/`Leave` vectors (generated by `tests/harness/eip712.py bind-vectors`, committed; this plan owns them) |
| `.github/actions/credits-testnet/action.yml` | Composite action: build the node for the private network and put a hook script in place of `ci/testnet/tokens.py` (Task 20; the relayer plan's e2e job uses it) |
| `contracts/credits/tests/perf_bounds.py` | Builds maximum state, times every method on both jars, checks < 1 s and < 1 MB |
| `contracts/credits/tests/network/bridge_contract_net.py` | Private-network scenario (replaces `ci/testnet/tokens.py`) |
| `.github/actions/credits-executors/action.yml` | Composite action: fetch the official 1518 and community executors + JDK, export `OFFICIAL_JAR`, `COMMUNITY_JAR`, `PROBE_JDK` |
| `.github/workflows/contract.yml` | Jobs: `unit`, `harness` (both jars + compare), `bounds`, `network` (dispatch / main) |
| `.github/workflows/probes.yml` | Modified: uses the composite action |

---

## Shared interfaces (referenced by every task)

**Harness helpers (`bridge.py`)**, produced in Task 1 and extended later:

```python
class Clock:            # wraps executor_harness.BLOCK_TIME_MS
    def set(self, ms: int) -> None
    def advance(self, *, days=0, hours=0, minutes=0, seconds=0, ms=0) -> int
    @property
    def now(self) -> int
class Bridge:
    address: str                                    # base58 of the contract
    def call(self, who: bytes, method: str, *args) -> dict           # harness result dict
    def ok(self, who: bytes, method: str, *args)                     # asserts ok, returns ret
    def fails(self, who: bytes, method: str, *args, prefix: str) -> str  # asserts error startswith prefix
    def get(self, method: str, *args)                                # getter ret (asserts ok)
    def getj(self, method: str, *args) -> dict | list                # json.loads(get(...))
    def pay(self, who: bytes, amount: str, text: str | bytes) -> dict  # payable(v_dec, v_bytes)
    def accounts(self) -> dict                                       # getj("getAccounts"); asserts I5 and I4 sums
L, I, S, D, B = v_long, v_int, v_str, v_dec, v_bool                  # argument constructors
@dataclass
class Relayer:
    name: str; node: bytes; csreturn: bytes; evm_wallet: LocalAccount; evm_signer: LocalAccount
    url: str; api: str; slot: int | None; id: int | None
def make_relayers(n: int, prefix="R") -> list[Relayer]
def bootstrap(b: Bridge, clock: Clock, rels: list[Relayer]) -> None       # bond+apply+conditions+reports+activateBootstrap
def link(b: Bridge, clock: Clock, rels, *, vault="0x" + "11"*20, cap="10000", daily="2000", price="0.02") -> None
def normal(b: Bridge, clock: Clock, n: int) -> list[Relayer]               # fresh contract in Normal with n founders
def admit(b: Bridge, clock: Clock, rel: Relayer) -> None                  # Task 10: bond, apply, votes, activate → Active
# fixtures rels3 (normal(3)) and rels7 (normal(3) + four admit()), Task 10
def deploy_variant(constants: dict[str, str]) -> Bridge                     # variants.with_constants, fresh contract (Task 2)
def attest_vault(b, rels, *, user_usdc, next_deposit, cap="10000", daily="2000", nonce=0, wo=0, blocked=0) -> None
```

**Java core (outer class), produced in Task 1:**

```java
private long begin(int method)        // now = max(getBlockchainTimeMills(), lastTime); lazy updates; Gate.check
static IllegalStateException err(String prefix, String detail)   // message "prefix: detail"
static final int M_TRANSFER, M_TRANSFER_FROM, M_APPROVE, ...      // one id per public method (Gate)
static final int ST_BOOTSTRAP = 0, ST_AWAITING = 1, ST_NORMAL = 2;
static final int RS_APPLIED=0, RS_ACTIVE=1, RS_INACTIVE=2, RS_EXITING=3, RS_EXITED=4, RS_SLASHED=5, RS_REJECTED=6, RS_CANCELLED=7;
```

`Gate.check(int method, Life life, PauseState pause, long now)` holds the §5.12 matrix as a static table. Each task adds the rows of the methods it introduces, and Task 17 tests the full matrix.

---

### Task 1: Skeleton, token core, test tooling and CI

**Files:**
- Create: `contracts/credits/CsUsdcBridge.java`, `contracts/credits/README.md`
- Create: `contracts/credits/tests/stubs/...` (4 files), `contracts/credits/tests/unit.sh`, `contracts/credits/tests/unit/{UnitTests,Check,AmtTest,LedgerTest}.java`
- Create: `contracts/credits/tests/harness/{conftest.py,bridge.py,test_token.py}`, `contracts/credits/tests/compare_traces.py`, `contracts/credits/tests/variants.py`
- Create: `.github/actions/credits-executors/action.yml`, `.github/workflows/contract.yml`
- Modify: `.github/workflows/probes.yml` (steps "Restore official executor" … "Locate executors" replaced by `uses: ./.github/actions/credits-executors`)

**Interfaces:**
- Consumes: nothing.
- Produces: `Amt.usdc(BigDecimal) -> BigDecimal` (scale 6, throws `amount`), `Amt.cs(BigDecimal) -> BigDecimal` (scale 6, ≤ 10⁸), `Amt.price(BigDecimal) -> BigDecimal` (≥ 0, scale 6), `Amt.units(BigDecimal) -> BigInteger` (csUSDC in 10⁻⁶ units, the EVM `amount`), `Amt.emittable(BigDecimal owed) -> BigDecimal`. `Ledger` with `TreeMap<String,BigDecimal> balances`, `allowed`, `BigDecimal totalSupply` and methods `balance(String)`, `allowance(String,String)`, `transfer(String from,String to,BigDecimal v)`, `transferFrom(String spender,String from,String to,BigDecimal v)`, `approve(String owner,String spender,BigDecimal v)`, `mint(String to,BigDecimal v)`, `burn(String from,BigDecimal v)`, `debit(String from,BigDecimal v)` / `credit(String to,BigDecimal v)` (supply unchanged, for escrow and fund moves). Also the outer `begin`, `err`, `Gate`, `Json`, the lifecycle field `Life life` (state = `ST_BOOTSTRAP`, `deployedAt`), and the harness helpers above (`Clock`, `Bridge`, argument helpers).

- [ ] **Step 1: Write the failing unit tests**

`AmtTest`:
```java
static void testNormalisesScaleAndExponent() {
  Check.eq("5.000000", Amt.usdc(new BigDecimal("5.000000000")).toPlainString());
  Check.eq("1000.000000", Amt.usdc(new BigDecimal("1E+3")).toPlainString());
  Check.throwsPrefix("amount", () -> Amt.usdc(new BigDecimal("0.0000001")));     // 7 decimals
  Check.throwsPrefix("amount", () -> Amt.usdc(new BigDecimal("0.000000001")));
  Check.throwsPrefix("amount", () -> Amt.usdc(BigDecimal.ZERO));
  Check.throwsPrefix("amount", () -> Amt.usdc(new BigDecimal("-1")));
  Check.throwsPrefix("amount", () -> Amt.usdc(new BigDecimal("1E+99")));  // > 10^15 csUSDC
  Check.throwsPrefix("amount", () -> Amt.cs(new BigDecimal("100000000.000001")));
  Check.eq("0.000000", Amt.price(BigDecimal.ZERO).toPlainString());
}
static void testEmittableRoundsDownAndCaps() {
  Check.eq("100000000.000000", Amt.emittable(new BigDecimal("250000000.5")).toPlainString());
  Check.eq("1.234567", Amt.emittable(new BigDecimal("1.2345679")).toPlainString());
  BigDecimal e = Amt.emittable(new BigDecimal("99999999.999999"));
  Check.isTrue(BigDecimal.valueOf(e.doubleValue()).compareTo(e) <= 0);
}
static void testUnitsConversion() { Check.eq(new BigInteger("199950000"), Amt.units(new BigDecimal("199.95"))); }
```
`LedgerTest`: `testTransferMovesAndRemovesZero` (balance moved to 0 is removed from the map), `testTransferFromWithinAllowance` (allowance decreases by the amount; `amount` error beyond it), `testApproveSetsNotAdds` (approve 5 then 3 → 3), `testApproveZeroRemoves`, `testAllowanceLimit20` (21st non-zero spender → `limit`), `testSelfTransferNoop` (balance unchanged, amount still checked), `testMintBurnSupply`.

- [ ] **Step 2: Run, expect FAIL**

Run: `contracts/credits/tests/unit.sh AmtTest LedgerTest`
Expected: compilation fails (`CsUsdcBridge` missing).

- [ ] **Step 3: Implement the skeleton**

Constructor: `super(); life = new Life(getBlockchainTimeMills()); params = Params.initial();` and the other areas empty. Token methods per §5.4 "Token": `transfer`/`transferFrom` refuse `to` invalid or equal to `contractAddress` (`address`); `approve` stores a value at scale 6; getters `getName`, `getSymbol`, `getDecimal`, `totalSupply`, `balanceOf`, `allowance` carry `@Getter`. `burn` throws `"use burnForEvm"`, `setFrozen` throws `"state: no admin"`, `register` does nothing. Until Task 3, `payable` throws `"state: not yet"`. `Gate` rows: token methods open in every state. Tunable constants are single lines `static final long NAME = <literal>L;` (`EVM_CHAIN_ID = 137L`, `BOND_INITIAL = 100000L`, `MIN_BOND = 50000L`, `BOND_MIN_PAYMENT = 10000L`, `WITHDRAWAL_BUCKET = 1024L`), plus the one string constant `static final String USDC_TOKEN = "0x3c499c542cef5e3811e1192ce70d8cc03d5c3359";` (Decision 5), which `variants.with_constants(source, {name: literal})` rewrites; it fails if a name is not found exactly once. The same module is a CLI, `python3 variants.py SRC NAME=literal ... > OUT`, for the relayer plan's e2e harness. `@Getter getAccounts()` returns `{"supply","balances","bidEscrow","fund","csClaimable","asksEscrow","bonds","bondDeposits","reserve","dust","csLiabilities"}` (the areas not built yet report 0). It iterates bounded maps, so it is a getter only.

The stubs copy the signatures from `/home/agent/Projects/credits/contract-executor/sc-api-support/src/main/java/com/credits/scapi/{v3/SmartContract.java,v1/BasicTokenStandard.java,v1/ExtensionTokenStandard.java}`: protected fields `initiator`, `contractAddress`, `accessId`; methods `sendTransaction(String,String,double,byte...)`, `getBlockchainTimeMills()`, `getSeed()`, `getBalance(String)`, `invokeExternalContract(...)`, all throwing `UnsupportedOperationException`. `unit.sh` runs `javac --release 11 -d "$OUT" stubs/**/*.java ../CsUsdcBridge.java unit/*.java && java -cp "$OUT" UnitTests "$@"` with `OUT=${TMPDIR:-/tmp}/csusdc-unit`.

- [ ] **Step 4: Run, expect PASS**

Run: `contracts/credits/tests/unit.sh AmtTest LedgerTest` → `N passed, 0 failed`.

- [ ] **Step 5: Write the harness tests** (`test_token.py`)

```python
def test_clock_reaches_contract(bridge, clock):
    clock.set(1_800_000_000_000); assert int(bridge.get("getTime")) == 1_800_000_000_000
def test_token_metadata(bridge):
    assert bridge.get("getName") == "Credits Bridged USDC" and bridge.get("getSymbol") == "csUSDC"
    assert bridge.get("getDecimal") == 6 and Decimal(bridge.get("totalSupply")) == 0
def test_token_standard_detected(bridge, executor):   # §12.1: community 3 or 4; 1518 0, 3 or 4
    allowed = {"community": (3, 4), "official": (0, 3, 4)}.get(executor, (0, 3, 4))
    assert bridge.contract.token_standard in allowed
def test_burn_and_setfrozen_always_throw(bridge, alice):
    bridge.fails(alice, "burn", D("1"), prefix="use burnForEvm"); bridge.fails(alice, "setFrozen", B(True), prefix="state")
def test_transfer_without_balance_fails_and_keeps_state(bridge, alice, bob):
    before = bridge.contract.state; bridge.fails(alice, "transfer", S(b58(bob)), D("1"), prefix="amount")
    assert bridge.contract.state == before
def test_transfer_to_contract_refused(bridge, alice): bridge.fails(alice, "transfer", S(bridge.address), D("1"), prefix="address")
```
`getTime` is a `@Getter long getTime()` returning `getBlockchainTimeMills()`, kept for tests and relayers. `conftest.py` dumps each test's `Recorder.steps` (through `executor_harness.comparable`) to `<trace-dir>/<nodeid>.jsonl`. `conftest.py` also takes `--executor official|community` (the `executor` fixture; the CI job sets it, a local run may omit it and then the test accepts 0, 3 or 4). `compare_traces.py A B` exits 1 and prints the first 10 differing steps per test; it ignores the deploy-time token-standard field, the one difference §12.1 accepts (F16), and says so in its output.

- [ ] **Step 6: Run locally on one jar**

Prepare once (scratch dir `$S`): `git clone --depth 1 https://github.com/CreditsCommunity/node.git $S/node && git -C $S/node submodule update --init --depth 1 third-party/thrift-interface-definitions`; copy `mainnet-pruned-c3/csnode/contract-executor.jar` and `mainnet-pruned-c3/csnode/ojdkbuild/java-11-openjdk-11.0.4` into `$S` (copy only, read-only source).
Run: `python3 -m pytest contracts/credits/tests/harness/test_token.py -q --node $S/node --jar $S/contract-executor.jar --jdk $S/java-11-openjdk-11.0.4 --trace-dir $S/tr1`
Expected: all PASS.

- [ ] **Step 7: CI**

`contract.yml` has `on: push` (paths `contracts/**`, the workflow, the action) and `workflow_dispatch` (input `network`, boolean). Job `unit` runs `contracts/credits/tests/unit.sh` (setup-java 11). Job `harness`: checkout node at `community-v4.2.532-community.16` + thrift IDL submodule, `uses: ./.github/actions/credits-executors`, pip install `pytest thriftpy2 base58 eth-account`, then pytest once with `--jar $OFFICIAL_JAR --executor official --trace-dir tr-official` and once with `--jar $COMMUNITY_JAR --executor community --trace-dir tr-community`, then `python3 contracts/credits/tests/compare_traces.py tr-official tr-community`, and upload the traces. Push the branch and check that both jobs are green (`gh run watch`).

- [ ] **Step 8: Commit**

```bash
git add contracts/credits .github
git commit -m "feat(contract): CsUsdcBridge skeleton, csUSDC token core, unit and harness tooling, CI on both executors"
```

---

### Task 2: Encodings and crypto (Hex, Base58, Addr, Keccak, Secp, Eip712, Merkle)

**Files:**
- Modify: `contracts/credits/CsUsdcBridge.java` (nested `Hex`, `Base58`, `Addr`, `Keccak`, `Secp`, `Eip712`, `Merkle`; getters)
- Create: `contracts/credits/tests/unit/{AddrTest,CryptoTest}.java`, `contracts/credits/tests/harness/{eip712.py,test_crypto.py}`

**Interfaces:**
- Consumes: `Amt.units`.
- Produces:
  - `Addr.credits(String b58) -> byte[32]` (throws `address`), `Addr.evm(String) -> String` (lowercase `0x`+40 hex, non-zero, throws `address`), `Addr.evm20(String) -> byte[20]`.
  - `Keccak.hash(byte[]) -> byte[32]`; `Secp.recoverAddress(byte[32] digest, byte[65] sig) -> String` (`""` when invalid or high-s), copied from `probes/executor/SigProbe.java`.
  - `Eip712.domainVault(long chainId, String vault) -> byte[32]`, `Eip712.domainBind(long chainId)`, `Eip712.hashClaim(long id, int kind, String to, BigDecimal amount, byte[] creditsTo32, String fallback)`, `Eip712.hashSignerSet(long nonce, String[] signers, byte[][] nodeWallets, String[] evmWallets, String[] foundersToAdd, boolean freeze)`, `Eip712.hashBind(byte[] node32, String evmWallet, String evmSigner, byte[] csReturn32, long chainId, byte[] contract32, long nonce)`, `Eip712.hashLeave(byte[] node32, long chainId, byte[] contract32, long nonce)` (ids and nonces encoded unsigned, Decision 29), `Eip712.hashPause(long nonce, long deadline)`, `Eip712.digest(byte[] domain, byte[] struct) -> byte[32]`, `Eip712.mintDataHash(long id, byte[] to32, BigDecimal amount, BigDecimal maxCsPrice, byte[] txHash32)` (amount and price in 10⁻⁶ units, Decision 12).
  - `Merkle.root(List<byte[]> leaves) -> byte[32]` (keccak(left‖right), odd leaf promoted), `Merkle.verify(byte[] leaf, int index, byte[][] siblings, byte[] root) -> boolean`.
  - Getters (free, for relayers and the claim page): `bindDigest(String nodeWallet, String evmWallet, String evmSigner, String csReturn, long nonce)`, `leaveDigest(String nodeWallet, long nonce)`, `claimHash(long id, int kind, String to, BigDecimal amount, String creditsTo, String fallback)`, `pauseHash(long nonce, long deadline)` (each `0x`+64 hex), and `recover(String digestHex, String sigHex)`.

- [ ] **Step 1: Failing unit tests**

`AddrTest.testCreditsAndEvmEdges`: a 32-byte key round-trips; base58 of 31 and 33 bytes → `address`; `"0xABcd…"` (mixed case) → `address`; `"0x" + "00"*20` → `address`; 41 hex chars → `address`; a valid lowercase address is returned unchanged.
`CryptoTest`: `testKeccakEmpty` (`c5d2460186f7233c927e7db2dcc703c0e500b653ca82273b7bfad8045d85a470`), `testKeccakAbc` (`4e03657aea45a94fc7d47ba826c8d667c0d1e6e33a64a036ec44f58fa12d6c45`), `testRecoverKnownVector` (eth-account vector written into the test: private key `0x4c0883a69102937d6231471b5dbb6204fe5129617082792ae468d01a3f362318`, digest `keccak("bridge")`; expected address `0x2c7536e3605d9c16a7a3d7b1898e529396a65c23`), `testHighSRejected` (`""`), `testMerkleFourLeaves` (root = k(k(l0‖l1)‖k(l2‖l3))), `testMerkleOddPromoted` (3 leaves → k(k(l0‖l1)‖l2)), `testMerkleVerify1024` (index 777 path verifies; one flipped sibling byte fails), `testSignerSetVector` (expected hash = `structHash` of `testvectors/eip712.json` vector `signerset-3`; also `signerset-founders-freeze` and `signerset-empty-arrays`; F10), `testClaimMaxUnsigned` (`hashClaim(-1, …)` equals the `structHash` of `eip712.json` `claim-max`, id 2^64−1; Decision 29), `testBindVectors` (every vector of `testvectors/bind.json`: `Eip712.hashBind`/`hashLeave` called with the explicit chain id 80002 and the vector's `creditsContract` key equal `structHash`, and the digest under `domainBind(80002)` equals `digest`, `bind-max` with nonce `-1`; F6 option b).

- [ ] **Step 2: Run, expect FAIL** — `contracts/credits/tests/unit.sh AddrTest CryptoTest` → compile errors.

- [ ] **Step 3: Implement** the classes with the signatures above. Type strings verbatim from §4.1/§6.2. Arrays in `SignerSet` are encoded as EIP-712 requires: `keccak256(concat(pad32(e_i)))`. `Bind`/`Leave` use domain `EIP712Domain(string name,string version,uint256 chainId)` with name `CreditsUsdcBridgeBind`, version `1`. The vault domain is `EIP712Domain(string name,string version,uint256 chainId,address verifyingContract)` with name `CreditsUsdcVault`, version `1`. In `hashClaim`, `creditsTo` and `fallback` are zero for kind 0. Ids and nonces are encoded unsigned (Decision 29). `testSignerSetVector` and a `testVaultDomainVector` (`domainVault(80002, 0x…5a017)`) take their expected values from `testvectors/eip712.json` (vectors `signerset-3` and `domain.separator`), which the vault plan generates (its Task 2), not from a vector of this plan.

- [ ] **Step 4: Run, expect PASS** — `contracts/credits/tests/unit.sh AddrTest CryptoTest`.

- [ ] **Step 5: Harness vectors** (`eip712.py` builds the reference with `eth_account.messages.encode_typed_data(full_message=…)`. `.header` is the domain separator and `.body` the hashStruct. Signatures come from `Account.sign_typed_data`.)

```python
def test_claim_hash_matches_eth_account(bridge):          # §16.1 step 9: Claim(0, 0, 0xBob, 199950000, 0, 0)
    ref = eip712.claim_struct(0, 0, BOB_EVM, 199_950_000, b"\0"*32, ZERO_ADDR)
    assert bridge.get("claimHash", L(0), I(0), S(BOB_EVM), D("199.95"), S(""), S("")) == "0x" + ref.hex()
def test_claim_hash_kind1(bridge):                         # creditsTo and fallback filled
def test_bind_digest_matches_and_recovers(bridge, rel):   # full digest equals eth-account's; Secp recovers evm_wallet
def test_bind_digest_live_80002(rel):                       # deploy_variant({"EVM_CHAIN_ID": "80002L"}): bindDigest/leaveDigest at the live
                                                           # harness address == eth-account (chainId 80002, that address); nonce L(-1) too
def test_leave_digest_matches(bridge, rel)
def test_pause_hash_matches(bridge)
def test_secp_50_random_signatures(bridge)                 # like probes/executor/sig_probe.py: all recovered, high-s → ""
```
`test_secp_50_random_signatures` uses the getter `recover(String digestHex, String sigHex) -> String` (recovered address or `""`). Relayer tools need it too.

Shared vectors (one owner and one generator per file, see Cross-plan interfaces):
- `test_vault_vectors_match` reads `testvectors/eip712.json` (owned and generated by the vault plan's `GenVectors.s.sol`; this plan only reads it): for every `Claim` vector `claimHash(...) == structHash` (an id of 2^64−1 is passed as `L(-1)`, Decision 29), for `pause` `pauseHash(...) == structHash`, and for every signature with `valid: true` `recover(digest, sig) == signer`, `""` for the high-`s` one.
- `eip712.py bind-vectors` writes `testvectors/bind.json` in the same schema as `eip712.json` (`format`, `domain` without `verifyingContract`, `keys`, `vectors` with `primaryType`, `typeString`, `typeHash`, `message`, `structHash`, `digest`, `signatures`), chainId 80002, keys K1–K3 copied from `eip712.json`'s `keys`, vectors `bind-apply` (nonce 0), `bind-rotate` (nonce 1), `bind-max` (nonce 2^64−1), `leave`, with a fixed `creditsContract` key written in the generator. Messages: `nodeWallet`, `evmWallet`, `evmSigner`, `csReturn`, `chainId`, `creditsContract`, `nonce` as `0x`/decimal strings. The getters `bindDigest`/`leaveDigest` take neither chain id nor contract (compile-time `EVM_CHAIN_ID`, the harness's own address), so the file is checked by `CryptoTest.testBindVectors` with explicit chain id and contract key, and the getters by `test_bind_digest_live_80002` against eth-account at the live harness address (F6 option b; record this in the Task 2 brief). The relayer plan reads this file; the vault plan's `tools/vectors/verify_eip712.py` checks it independently. The `SignerSet` hash is checked against `eip712.json` in `CryptoTest.testSignerSetVector` (F10) and against `eip712.py` in Task 8 (`test_signer_set_hash_matches`), once a set exists.

- [ ] **Step 6: Run** — `python3 contracts/credits/tests/harness/eip712.py bind-vectors > testvectors/bind.json`, `python3 -I tools/vectors/verify_eip712.py testvectors/bind.json`, then `pytest contracts/credits/tests/harness/test_crypto.py -q …` → PASS. Add to the `harness` job of `contract.yml`: regenerate `bind.json` and `git diff --exit-code testvectors/bind.json`, then the independent check; add `testvectors/**` to its paths.
- [ ] **Step 7: Commit** — `git add contracts/credits testvectors/bind.json .github && git commit -m "feat(contract): keccak, secp256k1 recovery, EIP-712 Claim/SignerSet/Bind/Leave/Pause, Merkle, Bind vectors"`

---

### Task 3: Incoming and outgoing CS (`payable` grammar, `csClaimable`, `deliverCs`, return addresses, bond deposits)

**Files:**
- Modify: `CsUsdcBridge.java` (nested `CsBook`, `Payable` parser; methods `payable`, `deliverCs`, `claimCs`, `setReturnAddress`, `withdrawBondDeposit`)
- Create: `tests/unit/{CsBookTest,PayableGrammarTest}.java`, `tests/harness/test_cs.py`

**Interfaces:**
- Consumes: `Amt.cs`, `Amt.price`, `Amt.emittable`, `Addr.credits`, `Gate`.
- Produces:
  - `CsBook`: `TreeMap<String,BigDecimal> claimable`, `TreeMap<String,String> returnAddr`, `BigDecimal dust`, `TreeMap<String,BigDecimal> bondDeposits`, `TreeMap<String,Long> bondDepositAt`. Methods: `credit(String wallet, BigDecimal cs)`, `BigDecimal claimableOf(String)`, `String returnOf(String wallet)`, `setReturn(String wallet, String addr)`, `BigDecimal takeForDelivery(String wallet)` (returns `Amt.emittable(owed)` if ≥ 0.001, else throws `amount`; leaves the rest claimable), `addBondDeposit(String w, BigDecimal v, BigDecimal bondAmount, long now)`, `BigDecimal removeBondDeposit(String w)`.
  - `Payable.parse(byte[] userData) -> Cmd { int kind /*BOND, ASK, SELL*/; BigDecimal price; }` (throws `amount` or `state`).
  - Outer: `private void emit(String to, BigDecimal cs)`, the only `sendTransaction` call site.

- [ ] **Step 1: Failing unit tests**

`PayableGrammarTest.testParsesCommands`: `bond` → BOND; `ask|0.02` → ASK with price `0.020000`; `sell|0` → SELL with price 0.
`PayableGrammarTest.testRejectsMalformed` (each throws): empty; 129 bytes; bytes `0xff 0xfe`; `ask`; `ask|`; `ask|0.02|x`; `ask| 0.02`; `ask|1e-2`; `ask|-0.02`; `ask|0.0000001` (7 decimals); `ask|0.000000001`; `ASK|0.02`; `buy|1`; `bond|x`.
`CsBookTest`: `testDeliverRoundsDownKeepsRest` (owed `1.2345679` → delivers `1.234567`, `0.0000009` stays); `testDeliverBelowDustRefused` (`0.0009` → `amount`); `testDeliverCapsAt1e8`; `testReturnAddressDefaultsToWallet`; `testBondDepositRules` (9,999 → `bond`; 60,000 + 50,000 → `bond`, above 100,000; 60,000 + 40,000 = 100,000 accepted; the 17th wallet → `limit`).

- [ ] **Step 2: Run, expect FAIL.**
- [ ] **Step 3: Implement.** `payable` checks: `Amt.cs(amount)` (> 0, ≤ 6 decimals, ≤ 10⁸); not paused and not blocked (and `bond` only in `Bootstrap`/`Normal`, refused while paused, C1); BOND → `addBondDeposit` and returns `"bond <total>"`. Until Tasks 12–13, ASK/SELL throw `"state: not yet"`. `deliverCs(String wallet)` (A) → `emit(returnOf(wallet), takeForDelivery(wallet))`. `claimCs()` = `deliverCs(initiator)`. `setReturnAddress(String addr)` validates `Addr.credits`, refuses `contractAddress` (`address`) and refuses a relayer's node wallet (`state`; the check comes in Task 6, add the hook now). `withdrawBondDeposit()`: 7 days after the last bond payment, not paused, wallet not a relayer → `credit(initiator, removed)`. `@Getter getCsClaimable(String wallet)` returns the claimable CS (scale 6; the relayer's deposit loop uses it before `deliverCs`). Gate rows from §5.12 for these methods.

- [ ] **Step 4: Run unit tests, expect PASS.**
- [ ] **Step 5: Harness tests** (`test_cs.py`)
```python
def test_payable_bond_accumulates(bridge, r1):        # "bond 60000.000000" then "bond 100000.000000"
def test_payable_bond_above_amount_refused(bridge, r1) # 100000 then 1 → fails "bond"
def test_payable_malformed_refunds(bridge, alice)      # each malformed text from the unit list → ok False, state unchanged
def test_payable_cs_amount_forms(bridge, r1)           # "1E+4" accepted as 10000; "10000.0000001" → "amount"; "100000000.5" → "amount"
def test_deliver_emits_one_transfer(bridge, clock, r1) # after withdrawBondDeposit (+7 days): deliverCs → emitted == [(contract, r1, 100000, 0)]
def test_deliver_to_return_address(bridge, clock, r1, alice)  # setReturnAddress(alice) then deliverCs(r1) → target alice
def test_set_return_address_refuses_contract(bridge, r1)
```
- [ ] **Step 6: Run** → PASS. **Step 7: Commit** — `"feat(contract): payable grammar, csClaimable, deliverCs, bond deposits"`.

---

### Task 4: Mint approval counting and the mint (without conversion)

**Files:**
- Modify: `CsUsdcBridge.java` (nested `Mints`, `MintData`, `MintResult`; outer `approveMint`, `getMint`, `getMintedBelow`)
- Create: `tests/unit/MintsTest.java`

**Interfaces:**
- Consumes: `Eip712.mintDataHash`, `Ledger.mint`, `Rewards.addFee` (a stub field `BigDecimal buybackFund` in a minimal `Rewards` class, completed in Task 15).
- Produces:
  - `MintData { long id; String to; BigDecimal amount; BigDecimal maxCsPrice; String txHash; String hashHex; }`
  - `Mints.approve(MintData d, int slot, long activeMask, int threshold, long now, long attestedNext, long blockLimit /* -1 = none */) -> MintResult { String code /* pending|minted|done|mismatch */; int count; long orphanMask; MintData minted; }`
  - `Mints.isMinted(long id)`, `Mints.expire(long now, int budget) -> int used`, `long mintedBelow`, `TreeSet<Long> mintedAbove`, `TreeMap<Long,Long> recentMintAt` (mint time of ids minted in the last 10 minutes, ≤ 1,024), `TreeMap<Long,String[]> conflicts` (≤ 16).
  - Outer `approveMint(long depositId, String to, BigDecimal amount, BigDecimal maxCsPrice, String evmTxHash, String version) -> String` follows §5.4/§5.7. It mints through `mintFor(MintData)`, which credits `amount − bridgeFee` to `to` and the fee to the fund (Task 13 inserts the conversion here).

- [ ] **Step 1: Failing unit tests** (`MintsTest`, `threshold = 2`, active mask of slots {0,1,2} unless a test states its own)
  - `testMintAtThreshold`: slot 0 → `pending 1`; slot 1 same data → `minted`; slot 2 → `done`.
  - `testOrphanDoesNotBlock` (§16.2A with T = 4 on 7 slots): slot 6 with amount 1600 first, then slots 0,1,3,5 with 1500 → the 4th is `minted` with amount 1500; `orphanMask` has bit 6.
  - `testSecondHashOfSameRelayerOnlyFirstCounts`: slot 0 approves A then B → bit 0 in orphanMask, B count 0.
  - `testInactiveApprovalsDropped`: slots 0 and 1 approve, slot 1 leaves the active mask, slot 2 approves → `minted` only now (count from the current mask).
  - `testOutOfOrderIdsAndWatermark`: mint 1, 3, 0 → `mintedBelow == 2`, `mintedAbove == {3}`.
  - `testWindowLimits`: id ≥ attestedNext + 256 → `limit`; id ≥ mintedBelow + 1024 → `limit`; with blockLimit = 10, id 10 → `blocked`.
  - `testMismatchAfterMint` (active slots {0,1,2,3}, threshold argument 2, stated in the test; F19): data A minted by {0,1}; slots 1 and 2 approve B → slot 1's B is an orphan (only its first counts) and slot 2 alone gives `pending`. Slot 3 approving B → `mismatch`; a conflict record holds both hashes.
  - `testExpiryAfter30Days`: an entry with first approval at t0 is dropped by `expire(t0 + 30d + 1, 50)`, and its approvers get no orphan.
  - `testParticipationWindow`: `recentMintAt` keeps the id at mint+10 min and drops it after.

- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** per §5.7 and Decision 12. `approveMint` gates: caller is the node wallet of an `Active` relayer (`not relayer`); version admitted (`version`, Decision 15); not paused (`paused`); blocked → only ids < `blockDepositLimit` once attested (`blocked`); amount via `Amt.usdc`, price via `Amt.price`, `to` via `Addr.credits`, tx hash 0x+64 hex (`amount`/`address`). On `mismatch`: `pause.mismatch(now, depositId)`; the `PauseState` field (minimal, completed in Task 14) sets `full = true`, `mismatch = true`. Approvals are counted for participation (`Rewards.countApproval(slot, id, now)` stub). **Step 4: Run, expect PASS.**

Harness coverage of `approveMint` comes in Task 8, once a contract can reach `Normal`. Here add only `test_approve_mint_refused_in_bootstrap` (prefix `state`).

- [ ] **Step 5: Commit** — `"feat(contract): mint approval counting per data hash, orphans, mismatch, bounded record"`.

---

### Task 5: Burns, withdrawal records, compaction and getters

**Files:**
- Modify: `CsUsdcBridge.java` (nested `Withdrawals`, `WRecord`; outer `burnForEvm`, `getWithdrawal`, `getWithdrawalsFrom`, `getWithdrawalRoot`, `getNextWithdrawalId`)
- Create: `tests/unit/WithdrawalsTest.java`; add to `tests/harness/test_crypto.py` a Merkle root reference check

**Interfaces:**
- Consumes: `Eip712.hashClaim`, `Merkle.root`, `Ledger.burn`, `Ledger.debit`.
- Produces: `WRecord { long id; int kind; String from; String to; String creditsTo; String fallback; BigDecimal amount; long time; byte[] hash; }`, `Withdrawals.add(int kind, String from, String to, String creditsTo, String fallback, BigDecimal net, long now, byte[] hash) -> long id`, `WRecord get(long id)` (null if compacted), `long next()`, `long firstKept()`, `byte[] root(int bucket)`, `int buckets()`. Compaction: when `2 × WITHDRAWAL_BUCKET` records are kept (2,048), records `[firstKept, firstKept + WITHDRAWAL_BUCKET)` become one root (work: `WITHDRAWAL_BUCKET` leaves, done inside `add`). Kept count, bucket size and Merkle depth (`log2(WITHDRAWAL_BUCKET)`, 10 at 1,024) are derived from the constant, never written as literals, so Task 19's `WITHDRAWAL_BUCKET=4L` variant works (F12).
  This task creates the `Life.link` and `Life.vaultView` holders (null until linked) with only the fields `link.vault` and `vaultView.dailyCap`; Task 8 adds the other fields and the attestations that fill them (F11).
  Outer `burnForEvm(BigDecimal amount, String evmAddress) -> long` per §5.4, using `vaultView.dailyCap` and `link.vault` (until Task 8 the method is closed by Gate outside `Normal`).

- [ ] **Step 1: Failing unit tests** — `testSequentialIds`; `testCompactionAt2048` (after 2,048 adds: `firstKept == 1024`, `buckets() == 1`, `get(5) == null`, `root(0)` equals `Merkle.root` of the hashes of ids 0..1023); `testRecentWindowKeeps1024To2048`; `testGetFromCapsAt100`.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement.** `burnForEvm` rules: Gate (Normal/Paused/Blocked rows); while paused only `net < delayThreshold` (1,000) and never in a full pause (`paused`); `amount ≥ minWithdrawal` (`amount`); `amount − bridgeFee ≤ vaultView.dailyCap` (`cap`); `evmAddress` valid, ≠ `link.vault`, ≠ `USDC_TOKEN` (`address`, Decision 28); move `bridgeFee` from the balance to the fund (`Ledger.debit` + `Rewards.addFee`); `Ledger.burn(net)`; record kind 0 with `hashClaim(id, 0, to, net, zero32, "")`. **Step 4: Run, expect PASS.**
- [ ] **Step 5: Commit** — `"feat(contract): burnForEvm, withdrawal records with Merkle compaction"`.

Harness scenarios for burns (`test_burn_address_edges`, §16.1 step 8, §16.2B) are in Task 8.

---

### Task 6: Relayer registry, binding and identity methods

**Files:**
- Modify: `CsUsdcBridge.java` (nested `Relayer`, `SignerUse`, `SignerSetRecord`, `Registry`; outer `applyRelayer`, `cancelApplication`, `setSignatureUrl`, `setRelayerReturn`, `rotateSigner`, `getRelayers`, `getRelayer`, `getSignerSet`, `getThresholds`)
- Create: `tests/unit/RegistryTest.java`, `tests/harness/test_registry.py`

**Interfaces:**
- Consumes: `Eip712.hashBind`, `Eip712.domainBind`, `Eip712.hashSignerSet`, `Secp.recoverAddress`, `CsBook.removeBondDeposit`, `CsBook.credit`.
- Produces:
  - `Relayer` with the §5.3 fields plus `int slot`, `long pausesMs`, `long lastPauseAt`, `long noPauseUntil`, `int inactiveReasons` (bits `IR_PARTICIPATION=1, IR_CONDITIONS=2, IR_DIVERGENCE=4, IR_ORPHANS=8, IR_UNFOUNDED=16`), `long inactiveSince`, `long divergentSince`, `long excessReleaseAt`, `long[] orphanTimes` (≤ 4), `int divergenceBits` (last 24 periods), `long rejectedAt`, `boolean leftInAwaiting`, `String firstVersion`.
  - `Registry`: `TreeMap<Long,Relayer> relayers`, `TreeMap<String,Long> byNode`, `TreeMap<String,Long> byEvmWallet`, `TreeMap<String,SignerUse> signerHistory`, `ArrayList<SignerSetRecord> sets` (last 64 in full), `ArrayList<String> olderSetHashes`, `long nextId`.
    Methods: `static int threshold(int n)`, `static int unpauseThreshold(int n)`, `static int twoThirds(int n)`, `int activeCount()`, `long activeMask()`, `long mask(int status)`, `Relayer byNodeWallet(String)`, `Relayer bySlot(int)`, `int freeSlot()` (throws `limit`), `Relayer add(...)`, `SignerSetRecord recordSignerSet(long now)` (Decision 14; returns `null` and records nothing when the members are fewer than 2), `SignerSetRecord current()`.
  - Outer helper `private void verifyBind(String node, String evmWallet, String evmSigner, String csReturn, long nonce, String walletSig, String signerSig /* null = not required */)` throws `signature`.

- [ ] **Step 1: Failing unit tests** (`RegistryTest`): `testThresholdTable` (N 1→2, 2→2, 3→2, 4→3, 5→3, 6→4, 7→4, 12→7, 13→7, 64→7); `testUnpauseThreshold` (3→2, 5→4, 6→4, 7→5); `testTwoThirds` (2→2, 3→2, 4→3, 5→4, 6→4, 7→5); `testSlotsReused`; `testLimits` (65th non-terminal → `limit`; 9th `Applied` → `limit`); `testSignerSetSortedBySigner` (members sorted by lowercase signer address, hash equals `Eip712.hashSignerSet` of the parallel arrays); `testNoSignerSetBelowTwo` (F5: with 2 members a voluntary leave is refused with `state`; an involuntary removal to 1 member changes the status but `recordSignerSet` returns `null` and `current()` keeps the last set; a later admission back to 2 records the next nonce, which is the removed relayer's `exitNonce`).
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** per §5.4 "Relayers" rows `applyRelayer`, `cancelApplication`, `setSignatureUrl`, `setReturnAddress` hook, `setRelayerReturn`, `rotateSigner`. Rules to enforce: Bind by both keys with `bindNonce` (applyRelayer uses nonce 0 for a new node wallet); `evmWallet` not bound to another relayer; `evmSigner` never in `signerHistory` (M1); bond deposit == `params.bondAmount` (`bond`); `evmSigner ≠ evmWallet` (`address`); `csReturn ≠ contractAddress`; status `Applied`; in `Normal`, `voteEnd = now + 14 d` (Task 10 uses it). `rotateSigner` records a new signer set only if the relayer is in the current set. `setRelayerReturn` signature over the current `evmSigner`, the new `csReturn` and `bindNonce + 1`. A replayed nonce fails with `signature`. **Step 4: Run, expect PASS.**
- [ ] **Step 5: Harness tests** (`test_registry.py`; helper `bind_sigs(rel, nonce)` in `bridge.py`)
```python
def test_apply_requires_full_bond(bridge, r1)              # 99,999 deposit → apply fails "bond"
def test_apply_with_valid_bind(bridge, r1)                 # getRelayer(0): status "Applied", slot 0, csReturn, bindNonce 1
def test_apply_bad_signer_sig_refused(bridge, r1)          # signerSig by another key → "signature"
def test_apply_wrong_node_wallet_refused(bridge, r1, r2)   # r2 submits r1's sigs → "signature"
def test_evm_wallet_reuse_refused(bridge, r1, r2)          # "address"
def test_signer_key_never_reused(bridge, clock, r1)        # cancel after 7 d, reapply with same signer → "address"
def test_cancel_before_7_days_refused(bridge, clock, r1)   # "time"; after 7 d → claimable[csReturn] == 100000
def test_set_relayer_return_needs_wallet_sig(bridge, r1)   # bad sig "signature"; replay of a used nonce "signature"; good one changes csReturn
def test_set_return_address_refused_for_node_wallet(bridge, r1)   # "state"
```
- [ ] **Step 6: Run** → PASS. **Step 7: Commit** — `"feat(contract): relayer registry, Bind/Leave binding, signer history and sets"`.

---

### Task 7: Attestation engine, relayer conditions, participation reports

**Files:**
- Modify: `CsUsdcBridge.java` (nested `Attest`, `Tally`, `ElemTally`, `Trust`; outer `attest`, `getTrust`, `getReportDays`, `getConditions`)
- Create: `tests/unit/{AttestTest,TrustTest}.java`, `tests/harness/test_attest.py`

**Interfaces:**
- Consumes: `Registry` masks and slots, `Keccak.hash`.
- Produces:
  - `Attest.submitExact(String kind, long period, int chunk, byte[] payloadHash, int slot) -> long submitterMask` (one submission per slot per key, `limit` on repeat; eviction per Decision 9; ≤ 2 periods per kind).
  - `Attest.submitElements(String kind, long period, int slot, long[] subjects, int[][] values /* per subject: 1,0,-1 unknown */)`; `long[] masks(String kind, long period, long subject, int index) -> {yesMask, noMask}`.
  - `Trust`: `TreeMap<String,Integer> recentTrusted` (30-bit day bitmap, ≤ 1,024), `int reportDays`, `long baseDay`; `acceptReport(long day, List<String> wallets, long today)`; `int trusted(String wallet, long today) /* 1, 0, -1 unknown */` (false only if ≥ 20 of the last 30 days have a report and none contains the wallet); `shift(long today)`.
  - Acceptance rules as one outer helper: `private boolean acceptedPositive(long yesMask)` (`popcount(yes & active) ≥ T` in Normal; `> half of applicants other than the subject` in Bootstrap), `private boolean acceptedNegative(long noMask)` (`popcount(no & active) > N/2`).
  - On acceptance of `conditions` for relayer `r` on day `d`: update `conditionsOkSince`/`conditionsFailSince` (§5.3; unknown extends neither) and `r.condAcceptedDay`.
  - Outer `attest(long period, String kind, String payload, String version) -> String` returns `"pending k"` or `"accepted"` and dispatches by kind. This task wires `conditions` and `participation`; the other kinds come in Tasks 8 (`link`, `vault`), 10 (`voters`), 11 (`reservePayees`) and 15 (`payees`).

- [ ] **Step 1: Failing unit tests**
  - `AttestTest.testExactAcceptedAtThresholdOnly`, `testOneSubmissionPerSlot`, `testFifthPayloadEvictsWeakest`, `testOnlyTwoPeriodsKept`, `testElementsPositiveAtT_NegativeAtMajority` (N = 16, so T = 7 and a majority is 9: 7 yes → true; 7 no → not false; 9 no → false. Below 14 relayers `T` equals the majority, so the difference shows only from N = 14), `testUnknownSetsNothing`, `testInactiveSubmittersNotCounted`.
  - `TrustTest.testDaysIndependentAnyOrder` (report for day 5 then day 2 → both bits set), `testTwentyOfThirtyRule` (19 report days without the wallet → unknown; 20 → false; wallet in one report → true), `testShiftDropsOldDays` (after 31 days the bit is gone and an empty bitmap removes the entry), `testLimit1024`.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** per §5.8 and Decisions 9–10. `participation` chunks are matched separately. When every chunk of the day is accepted, the day is accepted: `acceptReport` gets the union of the chunks' wallets, and the list hash must equal `keccak` of the joined sorted list (`mismatch` otherwise). Condition divergence (§5.8 "two consecutive days") sets the relayer's divergence bit only on the second consecutive differing day. Every submission counts for participation (`Rewards.countAttest(slot, kind)` stub). In Bootstrap, attesters are `Applied` relayers; in `AwaitingVault`, only `link` by active founders. **Step 4: Run, expect PASS.**
- [ ] **Step 5: Harness tests** (`test_attest.py`; uses `bootstrap()` up to before activation)
```python
def test_conditions_accepted_by_majority_of_other_applicants(bridge, clock)   # 4 applicants: R1's conditions true by R2,R3 → accepted (2 > 3/2)
def test_conditions_with_three_need_unanimity_of_others(bridge, clock)        # 3 applicants: R2 alone → pending; R2+R3 → accepted
def test_participation_report_chunks_and_any_order(bridge, clock)            # 2 chunks for day D-3, then day D-10; getTrust(w) → true
def test_participation_report_for_30_days_before_deploy(bridge, clock)       # accepted in Bootstrap (finding 11)
def test_attest_by_non_applicant_refused(bridge, alice)                       # "not relayer"
def test_attest_payload_over_4kb_refused(bridge, r1)                          # "limit"
```
- [ ] **Step 6: Run** → PASS. **Step 7: Commit** — `"feat(contract): attestation engine, conditions, participation reports, trusted days"`.

---

### Task 8: Bootstrap, AwaitingVault, link, vault view; first end-to-end deposit and withdrawal

**Files:**
- Modify: `CsUsdcBridge.java` (`Life`: `state`, `normalSince`, `link {vault, chainId, domain, initialSetHash}`, `vaultView {userUsdc, nextDepositId, cap, dailyCap, signerNonce, withdrawOnly, blockedDepositId, at}`; outer `activateBootstrap`, `leave` (AwaitingVault branch), `withdrawBond` (Rejected/AwaitingVault branches), attest kinds `link`, `vault`; getters `getState`, `getLink`, `getVaultView`)
- Create: `tests/unit/LifeTest.java`, `tests/harness/{test_bootstrap.py,test_bridge_flow.py}`

**Interfaces:**
- Consumes: Tasks 4–7.
- Produces: `normal()` harness fixture (works from here on); `Life.state`, `Life.link`, `Life.vaultView`. Outer helpers `private boolean foundersReachT()` (active founders ≥ T) and `private void applyVaultView(VaultView v, long now)` (updates `removedFromVaultAt` of relayers whose node wallet has no key in the set with nonce ≤ `signerNonce` and sets `blockDepositLimit` when `withdrawOnly`).

- [ ] **Step 1: Failing tests**
  - `LifeTest.testActivateBootstrapNeedsThree`, `testOnlyApplicantMayActivate`, `testAwaitingBackToBootstrapBelowThree`, `testLinkRefusesWrongSetHashOrChain`, `testVaultViewKeepsCapWhenStale` (F13).
  - `test_bootstrap.py`: `test_three_founders_activate` (state `AwaitingVault`, set 0 recorded, versions admitted); `test_activate_by_stranger_refused` (`not relayer`); `test_sybil_majority_can_activate` (§12.1: 5 applicants, 3 Sybils attest each other; activation succeeds with them, as the spec accepts); `test_link_by_majority_of_founders` (2 of 3 → `Normal`, `getLink` shows vault and domain); `test_awaiting_leave_and_withdraw_after_7_days` (N7: leave with a Leave sig → `Exiting`; withdrawBond after 7 d → claimable[csReturn] 100000; state back to `Bootstrap`, others `Applied`); `test_cancel_application_in_bootstrap_after_7_days`; `test_prove_refused_before_link` (`state`).
  - `test_bridge_flow.py` (§16.1 with a 3-founder `normal()`, conservative price 0.02, vault view `userUsdc = 600, nextDepositId = 2`):
```python
def test_deposit_minted_at_two_of_three(bridge, clock, rels, alice)    # R1 "pending 1", R2 "minted", R3 "done"; balanceOf(alice) == 99.95 (no asks yet)
def test_approve_mint_id_beyond_window_refused(bridge, rels)          # id 2 + 256 → "limit"
def test_burn_records_withdrawal_0(bridge, rels, bob)                 # §16.1 step 8: id 0, amount 199.95, hash == eip712 reference
def test_burn_address_edges(bridge, bob)                              # upper case, zero, vault, USDC_TOKEN, 41 chars → "address"
def test_burn_above_daily_cap_refused(bridge, erin)                   # §16.2B: 1200 ok; 5000 → "cap"
def test_burn_below_min_withdrawal_refused(bridge, bob)               # 4.99 → "amount"
def test_unadmitted_version_refused(bridge, rels)                     # "version"
def test_invariants_after_flow(bridge)                                # accounts(): Σbalances + bidEscrow + fund == supply
def test_signer_set_hash_matches(bridge, rels)                       # getSignerSet(0).hash == eip712.signer_set_struct(...) and == link payload hash
```
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** per §5.14, §5.4 `activateBootstrap`/`leave`/`withdrawBond`, §5.8 `link`/`vault`, Decisions 14, 15, 23. **Step 4: Run** (`unit.sh LifeTest` and pytest on the two files) → PASS.
- [ ] **Step 5: Commit** — `"feat(contract): bootstrap, founders, link, vault view, first deposit/withdrawal flow"`.

---

### Task 9: Relayer lifecycle in Normal (digests, divergence, orphans, inactivity, leave, withdrawBond)

**Files:**
- Modify: `CsUsdcBridge.java` (nested `Digests`; outer `submitDigest`, `updateStatus`, `leave` (Normal branch), `withdrawBond` (Exiting branch), `getSnapshot`, `getDigests`)
- Create: `tests/unit/StatusTest.java`, `tests/harness/test_lifecycle.py`

**Interfaces:**
- Consumes: Registry, Attest, Life.vaultView, Mints (orphan masks).
- Produces: `Digests.snapshot(long period, BigDecimal supply, long nextWid, long nonce, long mintedBelow)` at the first call of a period (2 kept); `Digests.submit(long period, byte[] hash, int slot) -> long mask`; `Status.evaluate(Relayer r, long now, Params p, int T, long activeMask) -> int newReasons` (pure). Outer `private void setStatus(Relayer r, int status, long now)` records a signer set when membership changes, never one with fewer than 2 members (Decision 14: an involuntary removal below 2 changes the status only; `exitNonce` is the first later set). From here on, every state-changing method that knows the caller's relayer runs `updateStatus` for it, within the 50 lazy-update budget.

- [ ] **Step 1: Failing unit tests** (`StatusTest`): `testOrphansMoreThan3In7Days` (4 → `Inactive`, IR_ORPHANS; 8 days later cleared → `Active`); `testDivergence3Of24` (3 bits → `Inactive`, still in the signer set for 7 days, then out); `testConditionsFalse30Days` (false since d0: at d0+29 still active, at d0+30 inactive; unknown days extend neither; all true again → `Active` without a vote); `testUnfoundedPenalty30Days`; `testLostKeyLeaveAfter180DaysInactive`.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** per §7.6, §7.7, §8.6, §5.4 `leave`/`withdrawBond`/`submitDigest`/`updateStatus`. Digest period = current or previous hour (`time` otherwise); one per relayer per period (`limit`). When a hash reaches `T`, earlier and later differing submitters get a divergence mark. `leave(walletSig)`: Leave signature with the current `bindNonce` (then +1); an empty signature is allowed after 180 days `Inactive`; not paused; refused (`state`) if the signer set would fall below 2 members (Decision 14); status `Exiting`; new set; `exitNonce` = its nonce. `withdrawBond()`: `now ≥ exitAt + 30 d + pausesMs`, `vaultView.signerNonce ≥ exitNonce`, `now ≥ removedFromVaultAt + 30 d` → claimable[csReturn], `Exited`. **Step 4: Run, expect PASS.**
- [ ] **Step 5: Harness tests**
```python
def test_digest_divergence_marks(bridge, clock, rels4)            # 3 equal + 1 different over 3 periods → R4 Inactive after updateStatus
def test_leave_needs_evm_wallet_signature(bridge, rels4)          # empty sig while Active → "signature"; replayed nonce → "signature"
def test_withdraw_bond_waits_for_vault_and_30_days(bridge, clock, rels4)  # refused before vault nonce; refused before removedFromVaultAt+30d; then claimable[csReturn]
def test_bond_goes_only_to_csreturn(bridge, clock, rels4)        # node wallet claimable stays 0
def test_leave_without_sig_after_180_days_inactive(bridge, clock, rels4)
```
- [ ] **Step 6: Run** → PASS. **Step 7: Commit** — `"feat(contract): digests, divergence, orphans, inactivity, leave and bond release"`.

---

### Task 10: Community voters and admission after activation

**Files:**
- Modify: `CsUsdcBridge.java` (nested `Voters`, `Voter`; outer `registerVoter`, `voteApplication`, `activate`, attest kind `voters`; getters `getVoter`, `getVoters(int from, int count)` (the list the relayers attest, Decision 26), `getApplication`)
- Create: `tests/unit/VotersTest.java`, `tests/harness/test_admission.py`

**Interfaces:**
- Consumes: Attest elements, Registry, PauseState (`pausedSince` used for the vote clock).
- Produces: the harness helper `admit(bridge, clock, rel)` and the fixtures `rels3`/`rels7` in `bridge.py` (Task 11 uses them, F15). `Voters`: `TreeMap<String,Voter> byWallet`, `String[] slots = new String[1024]`; `Voter { int slot; long registeredAt; int eligible /* 1,0,-1 */; long lastPositiveDay; }`; `register(String w, long now) -> int slot` (eviction: accepted ineligible, or no positive for 90 days, oldest first; none → `limit`); `setEligibility(int slot, int value, long day)`. `Relayer.voted` is a `byte[128]` bitmap of voter slots plus `long votedRelayerMask`, with `votesYesVoters`, `votesYesRelayers`, `votesNo`. Outer `private int[] tally(Relayer app)` returns `{yesRelayers, N, yesTotal, E}` per §5.4 `activate` (each wallet counted once; E = eligible voters registered before `appliedAt` ∪ active relayers).

- [ ] **Step 1: Failing unit tests** (`VotersTest`): `testRegisterUnknownUntilAttested`, `testEvictionWhenFull` (1,024 voters, one ineligible → a new registration takes its slot; none ineligible → `limit`), `testStaleEligibilityEvictable90Days`, `testBitmapOneVotePerSlot`.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** per §5.4 `registerVoter`, `voteApplication`, `activate` and §8.5. The vote clock: on unpause, every open application with `voteEnd > pauseStart` gets `voteEnd += pauseDuration` (Task 14 calls `Voters.onUnpause(start, end)`; define it now). `activate` after `voteEnd` without a pass → `Rejected`, `rejectedAt = now`; withdrawBond for `Rejected` 7 days after (Task 8 branch). With a pass: if the conditions were accepted true on the current or the previous day and N < 64 → `Active` and a new set; else record `passedAt` and retry until `passedAt + 90 d`. There is no cap check (D20). **Step 4: Run, expect PASS.**
- [ ] **Step 5: Harness tests** (a 3-founder `normal()`, applicant R4, voters V1..V6)
```python
def test_admitted_when_both_thirds_reached(bridge, clock)     # N=3 → ceil(3/3)=1 relayer yes; E=3+6=9 → 3 yes total; passes at the 3rd yes, not the 2nd
def test_voter_registered_after_application_not_counted(bridge, clock)
def test_ineligible_voter_cannot_vote(bridge)                 # "vote"
def test_vote_own_application_refused(bridge)                 # R4's node wallet registered as voter → "vote"
def test_vote_once_final(bridge)                              # second vote → "vote"
def test_rejected_after_14_days(bridge, clock)                # activate → status Rejected; withdrawBond at +7 d → claimable[csReturn]
def test_vote_clock_stops_while_paused(bridge, clock)         # skip-marked until Task 14 (needs pause): pause 2 d during the vote → voteEnd moved by 2 d; activate refused while paused
def test_activate_waits_for_fresh_conditions(bridge, clock)   # passed with 3-day-old conditions → passedAt set, Applied; fresh attestation → Active
def test_new_signer_set_on_activation(bridge)                 # getSignerSet(1) holds 4 signers, sorted
```
- [ ] **Step 6: Run** → PASS (the skip-marked test reported as skipped). **Step 7: Commit** — `"feat(contract): community voters and admission vote (D18, D19)"`.

---

### Task 11: Slashing by proof, slash reserve, appeal

**Files:**
- Modify: `CsUsdcBridge.java` (outer `proveFalseSignature`, `appeal`; `Registry.reserve` fields `BigDecimal slashReserveCs`, `TreeMap<Long,Reserve> reserveByRelayer` with `Reserve {BigDecimal amount; BigDecimal proverShare; String prover; long slashedAt; String appealHash;}`)
- Create: `tests/unit/ProofTest.java`, `tests/harness/test_proofs.py`

**Interfaces:**
- Consumes: `Eip712.hashClaim`, `Eip712.digest`, `Life.link.domain`, `Withdrawals`, `Merkle.verify`, `Registry.signerHistory`.
- Produces: `Proof.isFalse(long id, byte[] signedHash, Withdrawals w, long now, long proofDepthMs, String merklePath) -> boolean` (pure: the three rules of §8.8 step 3 with Decision 11 and 13), outer `private void slash(Relayer r, String prover, long now)` (status `Slashed`, out of the set, new signer set unless it would have fewer than 2 members (Decision 14), bond → reserve, prover share 10 % earmarked). `Gov.autoProverProposal(long relayerId)` is a stub call created 30 days after the slash without an appeal (Task 16 completes it).

- [ ] **Step 1: Failing unit tests** (`ProofTest`): `testIdBeyondMarginIsFalse` (next = 5: id 69 false, id 68 not provable); `testRecentDifferentHashAfterDepth` (different hash: before 2,000 s → not false, after → false; same hash → not false); `testCompactedBucketWithTrueLeaf` (true leaf + path verifies and differs → false; path not verifying → `proof`); `testHighSAndTampered` (recovered `""` → `proof`).
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** per §8.8. The recovered signer must be in `signerHistory` and its relayer must still hold a bond (`bondCs > 0`, not `Exited`/`Slashed`) → else `proof`. Prover = `initiator`, which must be neither the relayer's node wallet nor its `csReturn` (`proof`). Callable in every state once linked. `appeal(evidenceHash)` W: `Slashed`, within 30 days, once. **Step 4: Run, expect PASS.**
- [ ] **Step 5: Harness tests** (§16.2C with a 7-relayer `normal()`: three founders plus four admitted through the Task 10 helper `admit(bridge, clock, rel)`; fixtures `rels7` and `rels3` from Task 10)
```python
def test_false_signature_beyond_margin_slashes(bridge, rels7, alice)   # R7 signs Claim(next+64, 0, R7addr, 900e6) → R7 Slashed; reserve 100000; prover share 10000; N=6 → T=4, U=4
def test_proof_recent_record_mismatch(bridge, clock, rels7)            # sign a burn with another amount; refused before proofDepth, accepted after
def test_proof_on_compacted_bucket(bridge, clock, rels3)               # 2,048 burns, sign id 10 with a wrong amount, prove with merklePath
def test_proof_while_paused_and_blocked(bridge, rels7)                 # C1: accepted in every state
def test_rotated_old_key_still_provable(bridge, rels3)                 # M1
def test_prover_cannot_be_slashed_relayer(bridge, rels7)               # node wallet and csReturn refused
def test_appeal_within_30_days(bridge, clock, rels7)                   # ok at 29 d; at 31 d → "time"
```
- [ ] **Step 6: Run** → PASS. **Step 7: Commit** — `"feat(contract): proveFalseSignature, slash reserve, appeal"`.

---

### Task 12: Order book core

**Files:**
- Modify: `CsUsdcBridge.java` (nested `Book`, `Order`, `Fill`, `TakeResult`; outer payable `ask`/`sell`, `placeBid`, `cancelAsk`, `cancelBid`, `buy`, getters `getAsks(int count)`, `getBids(int count)`, `getOrder(long id)`)
- Create: `tests/unit/BookTest.java`, `tests/harness/test_book.py`

**Interfaces:**
- Consumes: Ledger (`debit`/`credit` for bid escrow), CsBook (`credit`), `Rewards.addFee`.
- Produces:
  - `Order { long id; String owner; BigDecimal price; BigDecimal remaining /* CS for asks, csUSDC for bids */; long at; boolean ask; }`. Keys: asks `String.format("%020d:%020d", priceUnits, id)`, bids `String.format("%020d:%020d", MAX_UNITS − priceUnits, id)`.
  - `Book`: `TreeMap<String,Order> asks, bids`, `TreeMap<Long,String> keyOf`, `TreeMap<String,Integer> perWallet`, `BigDecimal asksEscrowCs`, `BigDecimal bidEscrow`, `long nextOrderId`.
    `long placeAsk(String owner, BigDecimal cs, BigDecimal price, long now)`, `long placeBid(String owner, BigDecimal usdc, BigDecimal price, long now)`, `Order cancel(long id, String owner, boolean ask)`.
    `TakeResult takeAsks(String taker, BigDecimal budget, BigDecimal maxPrice /* null */, BigDecimal floor, BigDecimal ceil, BigDecimal feeRate, int maxFills)`, `TakeResult sellIntoBids(String seller, BigDecimal cs, BigDecimal minPrice, BigDecimal floor, BigDecimal ceil, BigDecimal feeRate, int maxFills)`.
    `TakeResult { BigDecimal cs; BigDecimal usdcGross; BigDecimal fee; BigDecimal unspent; List<Fill> fills; }`, `Fill { long orderId; String maker; BigDecimal price; BigDecimal cs; BigDecimal usdc; }`.
  - Matching follows §5.9 with a closed-form fill (F9): cost `ceil6(qty×price)`, fee `ceil6(cost×rate)`, qty `floor6`. For a budget-limited fill, `cMax` = the largest 6-decimal cost with `cMax + ceil6(cMax × rate) ≤ remaining`, computed from `floor6(remaining / (1 + rate))` with at most 2 corrective steps of 0.000001; then `qty = floor6(cMax / price)`, and if `ceil6(qty×price)` plus its fee still exceeds `remaining`, at most 2 further steps of 0.000001 CS. No unbounded step-down loop (at price 0.000001 it would take 10⁶ steps). Stop below 0.000001 CS; at most 50 fills. A bid whose remainder cannot buy 0.000001 CS is closed and refunded. The book only moves orders; the outer method applies the money.
  - Until Task 13 adds `Band`, `floor = 0` and `ceil = +∞`, and placing orders needs `conservativePrice > 0`.

- [ ] **Step 1: Failing unit tests** (`BookTest`): `testBuyScenario83` (ask 10,000 CS at 0.01; `takeAsks(budget 101)` → cs 10000, gross 100, fee 0.1, unspent 0.9); `testCarolBuy161Step7` (ask remaining 49,400.699400 at 0.02; `takeAsks(200.2, max 0.02)` → cs 10000.000000, gross 200.000000, fee 0.200000); `testLowPriceFillBounded` (ask at 0.000001 with a budget that is not a multiple of the cost: the fill is computed with ≤ 4 corrective steps and `cost + fee ≤ remaining`; F9); `testPriceThenIdOrder`; `testFiftyFillsMax`; `testSellIntoBidsFeeFromSeller` (bid 10 csUSDC at 0.02, sell 500 CS → seller gets 9.99, fee 0.01); `testLimits` (21st order of a wallet, 2,001st order, ask < 10 CS, bid < 0.10 → `limit`/`amount`); `testCancelReturnsEscrow`.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement.** Gate: `payable ask/sell`, `placeBid`, `buy` only `Normal` and not paused or blocked; cancels in every state. `buy(BigDecimal maxCsUsdc, BigDecimal maxPrice) -> String` returns `"bought <cs> for <spent>"`. CS go to the buyer's `csClaimable`, the unsold CS of `sell` too. **Step 4: Run, expect PASS.**
- [ ] **Step 5: Harness tests** — `test_ask_buy_claim_flow` (§8.3), `test_bid_sell_mirror`, `test_cancel_ask_credits_claimable`, `test_orders_refused_while_paused` (skip-marked until Task 14 adds `pause`), and `test_invariants_after_trades` (`accounts()`: I5 and liabilities = asks escrow + bonds + bond deposits + claimable + reserve + dust).
- [ ] **Step 6: Run** → PASS. **Step 7: Commit** — `"feat(contract): CS/csUSDC order book with fills, fees, limits"`.

---

### Task 13: Daily price band and conversion at mint

**Files:**
- Modify: `CsUsdcBridge.java` (nested `Band`; outer `getMarket`; `mintFor` gains the conversion)
- Create: `tests/unit/BandTest.java`, `tests/unit/ConversionTest.java`, `tests/harness/test_band_conversion.py`

**Interfaces:**
- Consumes: Book.takeAsks, `Life.link` (initial conservative price), Params (`bandDown`, `bandUp`, `bandMinTrade`, `bandIdleDays`, `conversionRate/Min/Max`).
- Produces: `Band`: `BigDecimal refPrice, lastPrice`; `long refDay`; `int idleDays`; `TreeMap<Long,BigDecimal[]> days` (≤ 8: `{csAll, usdcAll, csQual, usdcQual}`). Methods: `roll(long day, Params p, BigDecimal conservative)` (loops over skipped days, at most 60 iterations, then applies the remaining decay as one power), `BigDecimal floor()` = `ceil6(ref×(1−down))`, `BigDecimal ceil()` = `floor6(ref×(1+up))`, `void check(BigDecimal price)` (`limit` outside, `state` when `ref == 0`), `void record(Fill f, String taker, long day, BigDecimal minTrade)`. `static BigDecimal conversionBudget(BigDecimal net, Params p)` per §5.7.1 step 2.

- [ ] **Step 1: Failing unit tests**
  - `BandTest.testOpeningAtConservative` (ref 0.02 → floor 0.019000, ceil 0.024000); `testRefFromQualifyingVwap` (§16.2E: qualifying fills averaging 0.0195 → next day ref 0.019500, floor 0.018525); `testSmallFillsIgnored` (99.99 csUSDC fill not counted); `testSelfFillNotQualifying` (taker == maker, 1,000 csUSDC → not counted, ref unchanged); `testAntiFreezeAfter3IdleDays` (days 1–3 idle → ref unchanged; day 4 → ×0.95; day 5 → ×0.95²); `testQualifyingFillResetsIdle`; `testParkedOrdersNotFilled` (an ask below the new floor stays in the book, `takeAsks` starts at the first ask ≥ floor).
  - `ConversionTest.testBudget` (net 99.95 → 1.999; 1,499.95 → 20; net 4.95 → 0.099 with no minimum, M3; net 40 → 1 minimum since 0.8 < 1 and 40 ≥ 10); `testScenario161Vectors` (asks of 50,000 CS at 0.020: deposit 100 → cs 99.850100, seller 1.997002, fee 0.001998, user 97.951000; deposit 500 → cs 499.450500, seller 9.989010, fee 0.009990, user 489.951000 — 6-decimal values (D23) under the rounding rule of §5.9, verified by the pre-flight scan: pin them as written, F20); `testMaxCsPriceRespected` (maxCsPrice 0.019 with the only ask at 0.02 → nothing bought, user gets 99.95); `testEmptyBookMintsAll`.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement.** `Band.roll` runs lazily at the first call of each UTC day. Every place/match uses floor/ceil. The conversion runs inside `mintFor`: takeAsks with `budget`, `maxPrice = maxCsPrice` (0 = none) and swap fee; the fee and `bridgeFee` go to the fund, the sellers' csUSDC to their balances, CS to `csClaimable[to]`, the rest to `to`. A mint never fails because of the book. `getMarket()` returns `{"refPrice","floor","ceil","refDay","idleDays","lastPrice","vwap7"}`. **Step 4: Run, expect PASS.**
- [ ] **Step 5: Harness tests** — `test_scenario_161_full` (steps 1–8 and the "after step 11" table: Alice 97.951000 csUSDC and 99.850100 CS claimable; Carol 289.751000 and 10,499.450500; Bob 11.986012 and ask left 39,400.699400; fund 0.361988; supply 400.050000), `test_grace_sell_below_band_refused` (§16.2E: ask at 0.015 → `limit`, 0.019 accepted), `test_no_orders_while_ref_zero`.
- [ ] **Step 6: Run** → PASS. **Step 7: Commit** — `"feat(contract): daily price band (D11, D17) and conversion at mint"`.

---

### Task 14: Pause, full pause, unpause

**Files:**
- Modify: `CsUsdcBridge.java` (complete `PauseState`; outer `pause`, `approveUnpause`, getter `getPause`)
- Create: `tests/unit/PauseTest.java`, `tests/harness/test_pause.py`

**Interfaces:**
- Consumes: Registry (`lastPauseAt`, `noPauseUntil`, `pausesMs`), Voters.onUnpause.
- Produces: `PauseState { boolean on; long nonce; long since; long by; long second; long fullUntil; boolean mismatch; TreeSet<Long> pausers; long approveMask; long unfoundedMask; }`; `boolean full(long now)` (= `mismatch || now < fullUntil`); `pause(long relayerId, String reason, long now)`; `boolean approve(int slot, boolean unfounded, int U, long activeMask) -> ended`. When a pause ends, every pauser's `pausesMs += end − since`, and `Voters.onUnpause` runs.

- [ ] **Step 1: Failing unit tests** (`PauseTest`): `testOnePausePer7Days`; `testSecondDistinctPauserMakesFull72h`; `testSamePauserCannotEscalate`; `testFullFallsBackAfter72h`; `testThirdDistinctRenews`; `testPauserCannotRenewOwn`; `testUnpauseAtU` (N = 7: 4 approvals → still paused, 5 → ended); `testUnfoundedMarksBothPausers` (Inactive 30 d, IR_UNFOUNDED, no pause for 30 d); `testMismatchPauseNotLiftedByApprovals` (`mismatch`).
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** per §8.9 and §5.4 `pause`/`approveUnpause` (`approveUnpause(long nonce, boolean unfounded)` refuses another nonce with `mismatch`). Enable the skip-marked pause tests of Task 12, and run `test_vote_clock_stops_while_paused` of Task 10, which is skip-marked until here. **Step 4: Run, expect PASS.**
- [ ] **Step 5: Harness tests** (§16.2D, 7 relayers, vault view daily cap 2,000)
```python
def test_single_pause_small_burns_continue(bridge, rels7, frank)   # burn 300 ok; burn 1200 → "paused"; approveMint → "paused"
def test_second_pauser_full_pause(bridge, clock, rels7, frank)     # R3 pauses → burn 300 "paused"; +72h+1 → burn 300 ok
def test_unpause_needs_U(bridge, rels7)                            # 4 approvals not enough, 5 lift it
def test_unfounded_pauser_inactive(bridge, clock, rels7)           # U unfounded → R1 Inactive; pause again within 30 d → "time"
def test_bond_lock_extended_by_pauses(bridge, clock, rels7)        # pauser leaves later: withdrawBond needs +pause length
def test_leave_and_bond_refused_while_paused(bridge, rels7)        # C1
```
- [ ] **Step 6: Run** → PASS. **Step 7: Commit** — `"feat(contract): pause, full pause with 72h expiry, unpause (D2, D9, D16)"`.

---

### Task 15: Buyback slots, epochs and rewards

**Files:**
- Modify: `CsUsdcBridge.java` (complete `Rewards`; outer `buybackTick`, `closeEpoch`, attest kind `payees`; getter `getEpoch`)
- Create: `tests/unit/RewardsTest.java`, `tests/harness/test_rewards.py`

**Interfaces:**
- Consumes: Book.takeAsks (no fee, ≤ 25 fills, band), Registry, Mints.recentMintAt, Attest.
- Produces: `closeEpoch() -> String` (`"done"` or `"more"`, Decision 26); `Rewards { BigDecimal buybackFund, epochFund, sliceBudget, csBought, pot; long epochStart, lastSlot, epochIndex; TreeMap<Integer,long[]> partDone, partExpected /* per slot: {cur, prev} */; TreeMap<Long,List<Payee>> rewardLists; Closing closing; }`; `roll(long now) -> boolean` (whole epochs, `epochFund = buybackFund`, `sliceBudget = floor6(epochFund/168)`, eligibility snapshot, Decision 18); `boolean slotDue(long now)`; `void afterSlot(TakeResult r, long now)`; `int allocate(int budget, …) -> int done` (resumable cursor). Lazy order inside `begin` per Decision 30: epoch roll → band roll → digest snapshot → slot buyback (unless paused or blocked) → … → method body; the band roll precedes the buyback (F13).

- [ ] **Step 1: Failing unit tests** (`RewardsTest`): `testEpochRollSetsSlice` (fund 0.361988 → slice 0.002154); `testSameTimeSlotRunsOnce` (two calls at the same `now` → one slot); `testSkippedSlotsNotCaughtUp`; `testTimeGoingBackIsIgnored` (now − 1 h → no slot, no throw); `testCloseSplitsEquallyAmongEligible` (3 eligible, 18 CS → 6 each; 20 % to csReturn = 1.2, 4.8 pro rata to payees 3:1 → 3.6 / 1.2); `testNoPayeesAllToCsReturn`; `testBelow80PercentNotEligible`; `testResumable100PerCall` (64 relayers × 100 payees → several `closeEpoch` calls, totals equal); `testLateCloseMergesPots`; `testInactivityBelow50Over14Days`.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** per §8.4, §5.8 `payees`, Decisions 17–18. **Step 4: Run, expect PASS.**
- [ ] **Step 5: Harness tests** — `test_slot_buys_from_lowest_ask` (fund from fees, next hour any call → CS bought ≤ slice, ≤ 25 fills), `test_buyback_tick_explicit`, `test_close_epoch_rewards_161` (three relayers ≥ 80 %: equal shares to csReturn and payees), `test_buyback_stops_while_paused`, `test_day_boundary_buyback_uses_new_band` (the first call of a new day rolls the band before the slot buys; F13).
- [ ] **Step 6: Run** → PASS. **Step 7: Commit** — `"feat(contract): hourly buyback slots, epochs, participation and rewards"`.

---

### Task 16: Governance

**Files:**
- Modify: `CsUsdcBridge.java` (nested `Gov`, `Proposal`, `Params` validation; outer `propose`, `vote`, `execute`, `releaseExcessBond`; getters `getProposal`, `getParams`, `getApproved` (cap, gas params and migration to sign))
- Create: `tests/unit/GovTest.java`, `tests/harness/test_governance.py`

**Interfaces:**
- Consumes: Registry masks, Life, PauseState, Mints.conflicts, Registry.reserve, Attest (`reservePayees`).
- Produces: `Proposal { long id; String kind, key, value; long creator; long created, votingEnd, passedAt, executedAt; long yesMask, noMask; boolean twoThirds, riskLowering, auto; List<Payee> payees; }`; `Gov.propose(...)` (≤ 32 open, `limit`), `Gov.vote(long id, int slot, boolean yes, long now)`, `boolean passes(Proposal p, long activeMask, int n)`, `long[] window(Proposal p)`. Kinds (strings): `param`, `admitVersion`, `retireVersion`, `price`, `cap`, `bond`, `block`, `migration` (only while `blocked` and `vaultView.withdrawOnly = 1`, Decision 27), `conflict`, `reserve`, `gasParams`, `minDeposit` (two thirds, D22). `Params.validate(String key, BigDecimal value)` holds every hard cap of §11. `Params` keys: `bridgeFee, swapFee, minDeposit, minWithdrawal, conversionRate, conversionMin, conversionMax, bandDown, bandUp, bandMinTrade, bandIdleDays, ownerShare, delegationMin, minDonors, maxDonorShare, creditsConfirmations`.

- [ ] **Step 1: Failing unit tests** (`GovTest`): `testTimingWindow` (votingEnd = created + 14 d; executable in [max(passedAt, votingEnd)+7 d, +21 d]; outside → `time`); `testMajorityRecheckedAtExecution` (passes at vote, N grows, fails at execute); `testTwoThirdsKinds` (N 7: 4 yes not enough for `cap`, `bond`, `reserve` or `minDeposit`, 5 enough); `testMinDepositProposal` (D22: `minDeposit 0.99` → `cap`; `1000.000001` → `cap`; `minDeposit ≤ bridgeFee` → `cap`; `20` passes with 5 of 7, applies to Credits at execution and appears in `getApproved()` as `{"kind":"minDeposit","minDeposit":"20000000"}`); `testGasParamsCaps` (F3: the spec's initial values 0.01 POL, 50 POL, 0.5 POL, 500 gwei, 2.5 POL in wei pass; each value one wei above 0.1 POL, 500 POL, 5 POL, 5,000 gwei, 25 POL → `cap`); `testMigrationOnlyWhileBlockedAndWithdrawOnly` (F7: `migration` proposal → `state` while not blocked, and while blocked with `vaultView.withdrawOnly = 0`; accepted when blocked and `withdrawOnly = 1`); `testCapUnitsInApproved` (F14: a `cap` proposal of 15,000 / 3,000 appears as `"cap":"15000.000000","dailyCap":"3000.000000"`); `testRiskLoweringImmediate` (lower cap, lower price, retire version, block → executable at passedAt, also while paused); `testHardCapsAtProposeAndExecute` (`swapFee 0.011` → `cap`; `minWithdrawal < bridgeFee+1` → `cap`; `bond 49999` → `cap`; `cap 1000001` → `cap`; `dailyCap > cap/5` → `cap`; `cap > 20000` while founders reach T → `cap`; increase > ×2 → `cap`); `testVoteChangeableUntilEnd`; `testClosedRemovedAfter21Days`; `testConflictValueMustBeApprovedHash`.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** per §8.7, §5.10, §8.8 (reserve kinds: `return` → bond to csReturn; `prover` → earmark to prover; `reimburse` → accepted `reservePayees` list, Σ ≤ reserve), D20, D21 (`bond` decrease sets `excessReleaseAt`), Decisions 16 and 22. The automatic "pay prover" proposal is created by the lazy update 30 days after a slash without appeal. `releaseExcessBond(long relayerId)` A: not paused, not slashed, `now ≥ excessReleaseAt + pausesMs` → credit the excess to csReturn. **Step 4: Run, expect PASS.**
- [ ] **Step 5: Harness tests** — `test_param_change_after_7_days` (swapFee 0.002 applies only after the window), `test_bond_amount_two_thirds_and_new_applicants_only`, `test_bond_decrease_excess_after_30_days` (D21; void if slashed), `test_cap_proposal_records_approved_values`, `test_reserve_use_needs_two_thirds` (§16.2C: 4 of 6), `test_auto_pay_prover_after_30_days`, `test_conflict_resolution_lifts_mismatch_pause`.
- [ ] **Step 6: Run** → PASS. **Step 7: Commit** — `"feat(contract): governance with hard caps, two-thirds kinds, bond changes, reserve use"`.

---

### Task 17: Permanent block, migration, end of life, full state matrix

**Files:**
- Modify: `CsUsdcBridge.java` (`Life.blocked`, `blockedAt`, `blockDepositLimit`, `userUsdcAtBlock`, `migration {newCredits, newVault, effectiveAt}`; outer `migrate`; `closeEpoch` end-of-life branch; `withdrawBond` end-of-life rule; final `Gate` table)
- Create: `tests/unit/GateTest.java`, `tests/harness/{test_block.py,test_state_matrix.py}`

**Interfaces:**
- Consumes: Gov execution hooks (`block`, `migration`), vault attestation (`withdrawOnly`, `blockedDepositId`), Rewards.
- Produces: `migrate(BigDecimal amount, String newCreditsAddress, String fallbackEvmAddress) -> long` (kind 1, recipient = new vault, `creditsTo` = new address bytes, refused all-zero; fallback = the user's Polygon address, ≠ `link.vault`, ≠ `USDC_TOKEN` (Decision 28); no bridge fee; open from the `migration` proposal's `executedAt + 7 days`, Decision 27); the complete `Gate.TABLE`.

- [ ] **Step 1: Failing tests**
  - `GateTest.testMatrix` iterates every (method, state) cell of §5.12 (both tables) and asserts open/closed. The table in the test is written independently from the spec text, not copied from `Gate`.
  - `test_block.py`: `test_block_executes_immediately_and_stops_orders` (risk-lowering; asks refused with `blocked`; cancel ok); `test_mints_until_block_deposit_limit` (I13: before the vault attestation approvals still mint; after the attestation of `blockedDepositId = 7`, id 6 mints and id 7 → `blocked`); `test_burn_open_when_blocked`; `test_migration_proposal_needs_withdraw_only` (refused with `state` before the vault attestation `withdrawOnly = 1`, accepted after); `test_migrate_after_effective` (refused before `executedAt + 7 d`; kind 1 record with fallback; claimHash equals the eip712 reference); `test_migrate_address_edges` (fallback = USDC_TOKEN, vault or zero → `address`; all-zero `newCreditsAddress` → `address`); `test_end_of_life_bond_rule` (withdrawBond refused at 364 d; at 365 d with `userUsdc < 1 %` of the value at the block → ok; otherwise at 730 d); `test_close_epoch_distributes_remaining_fund_once`.
  - `test_state_matrix.py`: one parametrized test calling every public method once in each state (Bootstrap, AwaitingVault, Normal, Paused, Full pause, Blocked, Blocked + migration) and asserting `ok` or the `state`/`paused`/`blocked` prefix.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** per §8.10 and Decisions 19, 27, 28. The contract does not enforce the vault's `migrationTime()`: relayers and the claim page hold kind-1 claims until it (Decision 27; carry to the relayer plan and the claim page). **Step 4: Run, expect PASS.**
- [ ] **Step 5: Commit** — `"feat(contract): permanent block, migration, end of life, complete state matrix"`.

---

### Task 18: Bounded state, compaction, lazy work budget

**Files:**
- Modify: `CsUsdcBridge.java` (`Lazy` runner with budget 50; compaction of `Exited`/`Cancelled`/`Rejected`-after-withdrawal/`Slashed`-after-30 d records into `signerHistory`; signer sets beyond 64 → `olderSetHashes`; voter eviction; proposal removal; pending mint expiry)
- Create: `tests/unit/BoundsTest.java`

**Interfaces:**
- Consumes: every area.
- Produces: `Lazy.run(long now, int budget)` with the fixed order of Decision 30 (epoch roll, band roll, digest snapshot, slot buyback unless paused or blocked, mint expiry, proposals, relayer compaction, voter eviction, auto proposals, excess bond releases). Each step takes from the shared budget and resumes on the next call. `@Getter getBounds()` → JSON with the size of every collection.

- [ ] **Step 1: Failing unit tests** (`BoundsTest`): `testEveryCollectionRefusesBeyondBound` (one assertion per §5.1 bound: pendingMints window, mintedAbove 1,024, withdrawals 2,048, relayers 64/8 applied, signer sets 64 full, orders 2,000/20, proposals 32, versions 16, voters 1,024, recentTrusted 1,024, attestation payloads 4 × 2 periods, payees 100, allowances 20, bond deposits 16); `testLazyBudget50` (200 expired pending mints → 4 calls to clear, each ≤ 50); `testSlashedCompactedAfter30DaysWithoutOpenReserveProposal` (N10); `testRejectedCompactedAfterBondWithdrawn`.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement.** **Step 4: Run, expect PASS.**
- [ ] **Step 5: Commit** — `"feat(contract): bounded collections, compaction, lazy work budget"`.

---

### Task 19: Performance at the bounds and the parity gate

**Files:**
- Create: `contracts/credits/tests/perf_bounds.py`
- Modify: `.github/workflows/contract.yml` (job `bounds`; `harness` becomes required through `needs`), `contracts/credits/README.md` (results table)

**Interfaces:**
- Consumes: harness helpers; every method.
- Produces: `perf_bounds.py --node --jar … --jar … --jdk --json bounds.json`. It builds the maximum state of §12.1: 64 relayers (8 Applied), 2,000 orders, 2,048 withdrawal records and roots for 1,000,000 withdrawals (976 roots), 1,024 voters, 1,024 trusted wallets, 32 proposals, 20,000 holders. It then times every state-changing method and getter 20 times per jar, reports median/max ms and the serialized state size, and exits 1 when any call > 1,000 ms, state ≥ 1,048,576 bytes, or any trace differs between the jars (except the token-standard field, F16). The timed calls include a `buy` and a mint with conversion that fill 50 asks at price 0.000001 (the closed-form fill of Task 12, F9). One million real burns would take too long, so the 976 roots of 1,000,000 withdrawals are built with the variant `with_constants(source, {"WITHDRAWAL_BUCKET": "4L"})`: 3,912 burns give 976 roots of 32 bytes, the same root-list size (976 × 4 + 8 kept = 3,912; this holds because Task 5 derives the kept count, bucket size and depth from the constant, F12). The other bounds use the unmodified source.

- [ ] **Step 1: Write `perf_bounds.py`** with the checks above. The failing condition is the exit status.
- [ ] **Step 2: Run on CI** (`gh workflow run contract.yml`, job `bounds`). Expected: PASS. Record the medians and the state size in `contracts/credits/README.md`. If a limit fails, stop and report the measured numbers (the spec freezes the design only if every call stays under 1 s, §12.1). Do not change bounds without the owner.
- [ ] **Step 3: Commit** — `"test(contract): performance at the bounds on both executors"`.

---

### Task 20: Private-network job

**Files:**
- Create: `contracts/credits/tests/network/bridge_contract_net.py`, `.github/actions/credits-testnet/action.yml`
- Modify: `.github/workflows/contract.yml` (job `network`: on `workflow_dispatch` with `network: true` and on push to `main`)

**Interfaces:**
- Consumes: `probes/network/bridge_net.py` patterns (`transfer_with_text`, `node_tokens.Run`, `contracts.deploy`), `tests/variants.py`, `tests/harness/eip712.py`.
- Produces: a run of §12.2 on 5 nodes with mixed executors.

- [ ] **Step 1: Write the script** with the same CLI as `tokens.py` (`work nodes [--via N] [--json OUT] [--strict-api]`). It deploys `with_constants(source, {"EVM_CHAIN_ID": "31337L", "BOND_INITIAL": "100L", "MIN_BOND": "50L", "BOND_MIN_PAYMENT": "10L"})` (Decision 5, the same variant as the relayer plan's e2e) and funds 3 founders and 3 users from the node wallet. It then runs: bonds with user data `bond`, `applyRelayer` with eth-account Bind signatures, conditions and participation attestations, `activateBootstrap`, `link`, `vault` attestation, an `ask|0.02` payment, two `approveMint`, `deliverCs`, `buy`, `burnForEvm`, `claimCs`, a malformed payment (the CS must come back to the sender), and a `deliverCs` to a contract return address (call fails, CS stay claimable). It checks the contract state hash is equal on all nodes and compares csUSDC balances in the token API (`tokens_cache=true`) with `balanceOf`. Results go to `tokens.json` / `tokens.log`.
- [ ] **Step 2: Composite action and workflow job.** `node/ci/testnet/run.sh` has no hook for outside scripts, so both this job and the relayer plan's e2e job run their script in place of `tokens.py` (the `probes.yml` trick); the steps live once, in `.github/actions/credits-testnet/action.yml`, with inputs `node-ref` (default `community-v4.2.532-community.16`) and `hook` (path of the script to install as `tokens.py`). It checks out the node with its submodules into `node/`, installs the build tools, restores or builds Boost, restores ccache, builds the node with `CREDITS_TESTNET=ON` exactly as the `probes.yml` `network` job, runs `./node/.github/actions/contract-executor`, then copies `node/ci/testnet/tokens.py` to `node_tokens.py` and the hook to `tokens.py`. `probes.yml` keeps its own steps for now (switching it to the action is optional; do not touch a green workflow in this task, F17). The `network` job only calls the action with `hook: contracts/credits/tests/network/bridge_contract_net.py` and sets `BRIDGE_CONTRACT_SOURCE=$PWD/contracts/credits/CsUsdcBridge.java`, env `NODES=5 CONTRACTS=1 TOKENS=1 TOKENS_VIA=1 FUND=1 RESTART_AT=600 EXECUTOR_JAR_ALT=$OFFICIAL_JAR` (even nodes run 1518; the restarting node resyncs through the scenario with re-execution).
- [ ] **Step 3: Run** `gh workflow run contract.yml -f network=true`. Expected: the job is green, `tokens.log` reports every check passed and the same state hash on all 5 nodes. Note the TO VERIFY items of §13.2 that the run answers (1, 2, 4, 7) in the README.
- [ ] **Step 4: Commit** — `"test(contract): private Credits network scenario with mixed executors and a restart"`.

---

## Self-review

- **Spec coverage.**
  - §5.1 state: Tasks 1–18. §5.2 records and getters: 5, 6, 12, 16.
  - §5.3: 6, 9, 10, 11. §5.4: Token 1; Bridge 4, 5, 3, 17 (`migrate`); Relayers 6–11; Order book 12; Rewards and governance 14–16.
  - §5.5: 3, 12. §5.6: 3. §5.7: 4, 13. §5.8: 7, 8, 10, 11, 15. §5.9: 12, 13. §5.10: 3, 6, 16. §5.11: 18, 19. §5.12: Gate rows per task, matrix in 17. §5.13: Global Constraints + Decision 6. §5.14: 8.
  - §6.2 encodings: 2. §8.1–8.3: 8, 12, 13. §8.4: 15. §8.5: 6, 7, 10. §8.6: 9. §8.7: 16. §8.8: 11, 16. §8.9: 14. §8.10: 17.
  - §10: I2 (4), I4 and I5 (`accounts()` in 8, 12, 13), I10 (bond amount; 6 and 16), I11 (no admin, 1), I13 (17), I14 (9), I15 (11), I16 (18, 19), I19 (16), I21 (6), I22 (6, 14).
  - §12.1 bullets: each maps to a task's tests. §12.2: Task 20. §16 vectors: 8, 11, 13, 14.
  - The vault-only parts (§6.1, §6.3 except encodings, §7) are out of scope for this contract plan.
- **Type consistency.** These names are used the same way across tasks: `Registry.threshold/unpauseThreshold/twoThirds`, `Mints.approve`, `Book.takeAsks`, `Band.floor/ceil`, `Rewards.addFee/countApproval/countAttest`, `Voters.onUnpause`, `PauseState.full(now)`, `Life.vaultView`, `CsBook.credit`.
- **Proportion.** Code blocks are tests and signatures only. Bodies are left to the implementer, except the closed-form fill of §5.9 (F9) and the rules quoted from the spec.
- **Pre-flight rulings.** F1–F20 of `preflight.md` §5 and the leftovers of its §4 are applied (2026-12-09); the SPEC-AMEND items of its §6 are folded into spec revision 8.
