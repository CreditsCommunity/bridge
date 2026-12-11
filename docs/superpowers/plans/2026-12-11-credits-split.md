# Credits split (seven contracts) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build the seven Credits contracts of decision D25 (Token, Custody, Exchange, Registry, Attest, Tally, Gov), each deployable at or below 100,352 B (revision 9.5; 76,800 B before) with a pointer source and coordinated by relayer certificates. They are built by moving the logic of the built single contract `CsUsdcBridge` into a shared module tree, then proven on both executors, at each contract's bounds, in a multi-contract harness and on the private Credits network.

**Architecture:**
- **One module tree.** Source lives in `contracts/credits/src/`; a manifest lists each contract's modules.
- **Pinned assembler.** `tools/assemble.py` writes each contract's single `.java` file into `contracts/credits/gen/`. Those files are committed and never edited by hand.
- **One set of bytes.** `javac --release 11 -g:none` with a pinned JDK builds the deployable bytes, and every test runs those same bytes.
- **Shared code is copied, not linked.** Encodings, crypto, the certificate engine, the signer-set copy, pending decisions, the lazy runner and the channel checksums are one file per module. The assembler copies each verbatim into every contract that lists it, so the copies are identical by construction, and CI fails on any drift.
- **Alone first, then together.** Each contract is built and tested alone with certificates from a Python test signer. Then a relay simulator carries certificates between all seven, in the harness and on the private network.

**Tech Stack:**
- Java 11: `com.credits.scapi.v3.SmartContract`, and `ExtensionTokenStandard` v1 for Token.
- Eclipse Temurin JDK 11.0.25+9, pinned by sha256.
- Python 3: pytest, thriftpy2, base58, eth-account 0.13.4.
- CreditsCommunity/node at `community-v4.2.532-community.16`: `ci/contracts/executor_harness.py` and `ci/testnet/run.sh`.
- GitHub Actions: `contract.yml`, and the composite actions `credits-executors` and `credits-testnet`.
- ProGuard 7.7.0, for an information-only probe.

**Spec:** `docs/spec.md` revision 9.3 (commit `de431dc`) is the authority; Task 5 raised it to revision 9.4, and the owner decisions after Task 6b to revision 9.5 (size target 90,000 B, gate 100,352 B, Q2 option B). The sections used most are:
- §5: §5.4 certificates, §5.11 budgets, §5.14 genesis, §5.15 deploy;
- §7.6, §7.10, §10, §11, §12, §13.

Also:
- **Owner decisions:** Q1–Q9 in `docs/superpowers/specs/2026-12-10-split-open-questions.md` (Q2 changed from (A) to (B) on 2026-12-11), plus the owner's per-channel checksum decision and the size decisions after Task 6b, both of 2026-12-11.
- **Review findings:** R1–R4 of `notes/2026-12-11-spec-rev9-security-review.md`, section "Check of revision 9.3" (local, outside the repository).
- **Pre-flight:** the rulings B1–B3, S1–S19 and N1–N16 of `.superpowers/sdd/2026-12-11-credits-split/preflight.md`.
- **Code base reused:** `contracts/credits/CsUsdcBridge.java` (Tasks 1–19 of `docs/superpowers/plans/2026-12-08-credits-contract.md`), with its README, tests and CI.
- **Rulings and lessons:** `.superpowers/sdd/2026-12-08-credits-contract/progress.md`.

## Global Constraints

- **Java and build.** Java 11 only: `javac --release 11 -g:none`, with Temurin 11.0.25+9 pinned in `contracts/credits/tools/jdk.lock`. No shrinker in the deploy build (Q5).
- **The seven contracts.**
  - Each has one top-level class extending `com.credits.scapi.v3.SmartContract`: `CsUsdcToken`, `CsUsdcCustody`, `CsUsdcExchange`, `CsUsdcRegistry`, `CsUsdcAttest`, `CsUsdcTally`, `CsUsdcGov`.
  - Token also implements `com.credits.scapi.v1.ExtensionTokenStandard`: name `"Credits Bridged USDC"`, symbol `"csUSDC"`, `getDecimal()` = 6.
  - Every other class is `static final` and nested; it implements `java.io.Serializable` when it is stored in state.
  - No owner field, no admin method, no constructor privileges.
- **Size and the stop rule.**
  - Limits (owner decision 2026-12-11, spec 9.5): design target ≤ **90,000 B** of byte code per contract (`-g:none`, no shrinker); CI gate ≤ **100,352 B** (98 KiB) for the deploy transaction including its pointer source, measured as the node's `to_byte_stream` (`deploy_stream`); hard limit 102,400 B, measured on the network (§5.15, Task 3). They replace 70,000 B and 76,800 B.
  - The stop rule is Decision 19. It applies to every contract whose `gen/` file a task changes.
- **Generated files.**
  - `contracts/credits/gen/*.java` is written only by `tools/assemble.py`. A module exists once under `contracts/credits/src/`.
  - Every task that touches `src/` or `manifest.json` runs `assemble.py` and commits `gen/`. CI regenerates the files and fails on any difference.
- **Pointer source.** Exactly one line of at most 1,024 B:
  ```
  // <ContractName> CreditsCommunity/bridge@<commit> contracts/credits/gen/<ContractName>.java sha256=<sha256 of the constants-applied .java that was compiled>; consts: <only the constants the contract declares, in the order EVM_CHAIN_ID REGISTRY_KEY SET0_HASH USDC_TOKEN, as NAME=value>; jdk: Temurin 11.0.25+9 sha256=<archive>; build: <command>
  ```
  The deploy never uses `SmartContractCompile`.
- **No calls between contracts.** No `invokeExternalContract` and no `@UsingContract`.
- **Moving CS.**
  - Never `getBalance`.
  - CS leave a contract only by one emitted `sendTransaction(contractAddress, to, double)` per call, with no user data, at most 10⁸ CS, rounded down to 6 decimals.
  - The emitted amount must satisfy `BigDecimal.valueOf(d) ≤ intended`, otherwise it is lowered by 0.000001 (L1).
  - An emission to a contract fails the call.
- **`payable`.** It throws in Token, Registry, Attest, Tally and Gov. Custody accepts only `bond`; Exchange accepts only `ask|<price>`.
- **Units (§4.2).**
  - csUSDC is stored as a `long` of 10⁻⁶ units (D24); arguments are `BigDecimal` at scale 6.
  - A magnitude is refused (`amount`) from its precision and scale before any rescaling (`Amt.sane`).
  - Credits keys are 32 raw bytes in state and base58 in arguments.
  - Polygon addresses are lowercase `0x` + 40 hex, stored as 20 bytes.
  - Prices are at scale 6, tick 10⁻⁶, at most 10⁶.
- **Rounding.** Amounts paid out round down, amounts charged round up, and every difference goes to a dust account. A csUSDC balance below 0.01 goes to `usdcDust` and its entry is removed (D24).
- **Time.**
  - `getBlockchainTimeMills()` is read once per call, and `now = max(blockTime, lastTime)`: time never goes back and never throws.
  - Only lazy updates: at most 50 per call, each charged to the budget before its change. Method-body status refreshes (≤ 16) are outside those 50.
- **Determinism.**
  - State holds only `TreeMap`, `TreeSet`, `ArrayList` and arrays; statuses and kinds are `int` constants.
  - Not allowed: a `HashMap` keyed by objects without a value `hashCode`; lambdas or streams on state paths; `Random`; `System.currentTimeMillis`; transient scratch fields in state; floating point other than the one `double` of `sendTransaction`.
- **Errors.**
  - `IllegalStateException("<prefix>: <detail>")`, thrown by `Err.err` (Decision 1).
  - The prefix is one of `paused`, `blocked`, `not relayer`, `version`, `mismatch`, `amount`, `address`, `bond`, `cap`, `time`, `proof`, `limit`, `state`, `signature`, `vote`, `done` (and `use burnForEvm`). Details are short.
  - A failed call keeps the previous state and emits nothing.
- **Bounds per call (§5.11).**
  - At most: 50 fills (25 for a slice), 50 lazy updates, 16 status refreshes by the method body, 64 debits or payout entries, 1 emitted transfer, 64 signatures.
  - One bound beyond any of these throws `limit` before any change.
  - List getters cap `count` at 100.
- **State per contract.**
  - At most 2 MB, gated at 1,638,400 B by a whole-state worst-case test that every task adding a bounded structure extends.
  - Targets: Token ≤ 1.2 MB, Custody ≤ 400 KB, Exchange ≤ 500 KB, Registry ≤ 550 KB, Attest ≤ 300 KB, Tally ≤ 400 KB, Gov ≤ 200 KB.
  - Every call takes under 1 s at the contract's maximum state on both executors, with 64 signatures.
- **Certificates (§5.4).**
  - Domain `EIP712Domain(string name,string version,uint256 chainId)`, with name `CreditsUsdcBridgeCert`, version `1`, chainId `EVM_CHAIN_ID`. `SignerSet` alone uses the vault domain.
  - Every struct starts with `bytes32 bridge` = Registry's key.
  - Signatures: `0x` + 130 hex each, low-`s`, `v` ∈ {27, 28}, sorted by signer ascending, no duplicates, at most 64.
  - A signature that does not recover to a member of the target's copy is ignored.
  - Thresholds: positive facts at `T`, harmful facts at a majority, two-thirds decisions at `ceil(2N/3)`.
  - `relay` never moves CS and never binds a key, a Polygon wallet or a `csReturn` in Custody.
- **Thresholds.** On a copy of `N` members:
  - `T = max(2, min(floor(N/2)+1, 7))`;
  - majority = `floor(N/2)+1`;
  - two thirds = `ceil(2N/3)`;
  - `U = max(T, ceil(2N/3))`.
- **Channel checksums (owner decision 2026-12-11; Decision 18).**
  - Every channel of the channel table has, at its source and at each target, a counter and an order-independent accumulator `acc = (acc + uint256(keccak256(channelId ‖ recordKey ‖ recordHash))) mod 2^256` (spec 9.4 §7.11). The source adds a record on emission, the target on first receipt (also a record it counts without applying).
  - Both appear in each contract's hourly snapshot and in the digest.
  - They are an alarm, never a gate: no call is refused because of a channel accumulator.
- **Hard caps (§11), re-checked in the target.**
  - Fees: bridge fee ≤ 1 csUSDC; swap fee ≤ 1 %.
  - Withdrawals and deposits: `minWithdrawal ≥ bridgeFee + 1`; `minDeposit` 2–1,000 and above `bridgeFee`.
  - Conversion: rate ≤ 10 %, max ≤ 100.
  - Band: down 1–20 %, up 5–100 %, qualifying fill 10–10,000, idle days 1–30.
  - Rewards: owner share ≤ 50 %.
  - Delegation: minimum ≥ 500,000 CS, donors ≥ 2, max donor share ≤ 90 %.
  - Signing depth ≥ 10; bond ≥ `MIN_BOND` (50,000 CS).
  - Vault: `MAX_CAP` 1,000,000; cap ≤ 20,000 while founders reach `T`; `dailyCap ≤ cap/5`.
  - Credits to Exchange: `MAX_CREDIT` 200,000, `SLICE_MAX` 1,000.
- **Getters.**
  - Compact JSON with keys in a fixed order. Custody uses `|`-separated text in a fixed order, and no module that Custody lists may `require` `Json` (S15).
  - Every revision-8 getter keeps its name and format in the contract that now holds its data.
- **Tests.**
  - Every harness test runs on the deployable bytes, on both executor jars in CI, and their traces are compared. The deploy-time token-standard field is the one accepted difference.
  - The harness retries a deploy failing with exactly `java.lang.NullPointerException: contract constants is null.` on the official jar only: at most 3 times, popping the failed step.
  - The executor-harness stub runs without its 3 s idle timeout in every session.
  - Heavy jobs run only on GitHub Actions, never on the shared server.
- **Project rules.**
  - Never touch `mainnet-pruned-c3/`, except to copy its executor jar and JDK into a scratch directory.
  - GitHub texts are in English.
  - No release tag, no merge of a consensus-relevant change, and nothing sent to the official team without the owner's approval.

## Review Focus

1. **Certificate text in non-canonical forms.**
   - Inputs: leading zeros (`007`), `+1`, upper-case hex, `0X`, a trailing `|`, empty fields, spaces, an extra or missing field, a `uint64` above `Long.MAX_VALUE`, a `uint256` above `Long.MAX_VALUE` units, payload entries unsorted or duplicated.
   - Expected: one canonical text per fact. Each throws `mismatch` (oversized amounts throw `amount`) and is never applied under a second key.
   - Pinned in Task 6: `CertTest.testFieldsCanonicalOnly` and the matrix check `noncanonical`.
2. **The same certificate twice in one block, before the genesis, or with an older `seq`.**
   - Expected: the second submission answers `done` with the state unchanged; a certificate before the genesis throws `state`; an older `seq` throws `done`.
   - Pinned in Task 6: matrix checks `replay_same_block`, `before_genesis` and `superseded_seq`, run by every row that declares them.
3. **Bridge addresses as user arguments.**
   - Inputs: the `EXCHANGE` zero key, or any of the seven contract addresses, used as a transfer `to`, a spender, a `csReturn`, a `creditsTo` or a `newCreditsAddress`.
   - Expected: each is refused `address`, because csUSDC or CS sent there could never move again.
   - Pinned in:
     - Task 13, `test_transfer_to_bridge_contract_refused`;
     - Task 10, `test_csreturn_bridge_address_refused`;
     - Task 17, `test_migrate_new_address_bridge_refused`;
     - Task 22, `test_apply_csreturn_bridge_address_refused`.
4. **Exact hour, day and epoch boundaries, and block times equal or going back across calls.**
   - Expected: a slice, a band roll, a snapshot or an epoch close happens exactly once per period; a `VaultView` for the previous hour is accepted at the first millisecond of the next.
   - Pinned in:
     - Task 16, `test_slice_once_per_hour_same_and_regressing_time`;
     - Task 12, `test_vault_view_hour_boundary`;
     - Task 19, `test_band_roll_once_at_utc_midnight`;
     - Task 29, `test_close_accounting_at_epoch_boundary`;
     - Task 8, `CoreTest.testSnapshotOncePerHour`.
5. **Lists at their cap and one beyond.**
   - Inputs: payloads of 4,096 and 4,097 B; 64 and 65 signatures; 64 and 65 debits; 64 and 65 payout wallets; 16 and 17 payees; 16 and 17 reserve entries.
   - Expected: the cap applies, and one more throws `limit` before any change.
   - Pinned in:
     - Task 6, `CertTest.testPayloadAndSignatureCaps`;
     - Task 17, `test_debits_range_64_and_65`;
     - Task 21, `test_payout_part_64_and_65_wallets`;
     - Task 29, `test_payees_16_and_17`;
     - Task 11, `test_reserve_list_16_and_17`.

---

## Decisions taken by this plan

The spec leaves these open; each is the smallest choice consistent with it. Task 5 folds the items marked SPEC-AMEND into spec revision 9.4.

1. **Source layout.**
   - **Modules.** Modules live under `contracts/credits/src/{lib,shared,token,custody,exchange,registry,attest,tally,gov}/`. Each file holds one or more nested classes at 4-space indent, with a header:
     - `//! module: <Name>`;
     - `//! requires: <Module> ...`;
     - `//! consts: <NAME> ...`.
   - **Outer files.** Each contract has `src/<contract>/Outer.java` with one marker line `    //@MODULES`.
   - **Manifest.** `contracts/credits/manifest.json` lists, per contract, its outer file, its modules in order, and `"forbid"`: modules it must not include, transitively (Custody forbids `Json`).
   - **Assembler.** `tools/assemble.py` writes `gen/<Contract>.java`. It fails on:
     - a missing required module;
     - a missing constant;
     - a forbidden module.
   - **Committed output.** `gen/` is committed, so the pointer path names reviewable text. `assemble.py --check` regenerates into a temporary directory and fails on any byte difference.
   - **Test aggregate.** The test-only aggregate `gen/CsUsdcLib.java` holds every `lib` and `shared` module.
   - **Errors.** `lib/Err.java` (`static IllegalStateException err(String prefix, String detail)`) is required by every module that throws (N2).
2. **Legacy freeze.**
   - `CsUsdcBridge.java`, its README and its tests move unchanged to `contracts/credits/legacy/`, keeping their relative paths. Nothing there is edited.
   - CI runs the legacy jobs only on `workflow_dispatch` with `legacy: true`.
3. **Compile-time constants.**
   - Which contract declares which:
     - `EVM_CHAIN_ID` (long, 137) and `USDC_TOKEN` (string): every contract.
     - `REGISTRY_KEY` (base58): the six contracts other than Registry.
     - `SET0_HASH` (`0x` + 64 hex): Token, Exchange, Attest, Tally and Gov.
   - The placeholders in `gen/` are `""`. A contract whose `REGISTRY_KEY` or (second wave) `SET0_HASH` is empty refuses every `Genesis` with `state`, and `build.py --deploy` refuses to build it.
   - The pointer lists only the declared constants (S19). `verify_deploy.py` re-applies them to `gen/<C>.java` at the commit and compares.
4. **Deploy size.**
   - `tools/deploy_tx.py` builds the real deploy transaction: the pointer source, the `byteCodeObjects` sorted by class name, `hashState ""`, `lang 0`, and the contract's `tokenStandard`.
   - It reports two sizes: the Thrift-binary `api.Transaction`, and the node's byte stream (the signed payload of the legacy `smart_transaction` plus the 64-byte signature). Task 3 calibrated both and found that the node checks only the stream. Since spec 9.5 the gate is on the stream (`deploy_stream`), the size the owner's 100,352 B gate names; until the gate change lands, `build.py` gates the larger of the two.
5. **Numeric codes.**
   - **Contract ids** (`RelayerFlag.source`, `Participation.source`): 1 Token, 2 Custody, 3 Exchange, 4 Registry, 5 Attest, 6 Tally, 7 Gov.
   - **Decision kinds:** 1 `param`, 2 `admitVersion`, 3 `retireVersion`, 4 `price`, 5 `cap`, 6 `gasParams`, 7 `minDeposit`, 8 `bond`, 9 `block`, 10 `migration`, 11 `conflict`, 12 `reserve`, 13 `voidShortfall`, 14 `bondRelease` (Q2-B, spec 9.5: key a node wallet or `final`, value empty; majority; Custody only; 7 days).
   - **Flag reasons:** 1 participation, 2 conditions, 4 divergence, 8 orphans, 16 unfounded.
   - **Statuses:** `RS_*` as built (0 Applied … 7 Cancelled).
6. **`relay` wire format.**
   - **`fields`:** the struct's values after `bridge`, which the target fills itself. They are `|`-separated and must be canonical:
     - integers: decimal, no sign, no leading zero, `uint64` at most `Long.MAX_VALUE`;
     - `bytes32` values, hashes and Credits keys: `0x` + 64 lowercase hex;
     - addresses: `0x` + 40 lowercase hex;
     - bool: `1`/`0`;
     - `uint256` amounts: 10⁻⁶ units.
   - **`payload`:** at most 4,096 B, following the spec's payload formats. Amounts there are decimal with 6 decimals, including the `ExchangeDebits` amount (N7). Its `keccak256` (UTF-8) must equal the struct's `payloadHash`.
   - **`SignerSet`:** relayed as `fields = nonce|freezeFounders` and `payload = signer:nodeWallet:evmWallet,...` (sorted by signer, node wallet in base58, `foundersToAdd` always empty). Its struct hash is the vault's, built by `Members.hashStruct`.
7. **Certificate keys** (`Cert.key`, used by `getCertDone(type, key)` and by the relayers' URL `certs/<type>/<key>.json`; wallets in base58):

   | Type | Key |
   |---|---|
   | `SignerSet` | nonce |
   | `Genesis` | `0` |
   | `VaultView` | hour |
   | `Mint` | depositId |
   | `Burn` | withdrawalId |
   | `ExchangeCredit` | creditId |
   | `ExchangeDebits` | fromId |
   | `Slashed` | slashId |
   | `RelayerFlag` | `source:nodeWallet:reason:seq` |
   | `RelayerStatus` | `nodeWallet:seq` |
   | `ConditionsDay` | day |
   | `VoteOutcome` | `relayerId:voteStart` |
   | `BootstrapConditions` | day |
   | `Participation` | `epoch:source` |
   | `Payees` | `epoch:nodeWallet` |
   | `Payout` | `epoch:part` |
   | `Decision` | proposalId |

   - `getCertDone` answers `none`, `applied` or `pending <time>`; on a channel target exactly one of `none`, `pending <time>`, `applied`, `late`, `received`, `stale` (Decision 18, spec 9.4 §7.11).
   - These throw `state`:
     - a type not listed for the contract;
     - any type other than `Genesis` (and Registry's `BootstrapConditions`) before the genesis;
     - `relay("Mint", …)`, since `Mint` arrives only through `mint` (N15).
8. **Leaves of the source roots** (R3, SPEC-AMEND).
   - **Token burn:** `hashStruct(Burn)` of the record as created.
   - **Token credit:** `hashStruct(ExchangeCredit)` of the record as created, residual excluded.
   - **Exchange debit:** `keccak256(pad32(debitId) ‖ pad32(creditId) ‖ pad32(kind) ‖ wallet32 ‖ pad32(units))`.
   - **Custody withdrawal:** `hashStruct(Claim)`, unchanged.
   - A bucket root is computed when the bucket's last id is created. An open credit stays in the open table until it settles.
   - One module, `lib/Roots` (S6), serves Custody, Token and Exchange, which all have fold-root getters.
   - The same leaves are the `recordHash` of the channel checksums (Decision 18).
9. **`bindUpdate` and `leaveBond` name the node wallet** (SPEC-AMEND):
   - `bindUpdate(nodeWallet, evmSigner, csReturn, nonce, walletSig, signerSig)`;
   - `leaveBond(nodeWallet, nonce, walletSig)`.
   - `signerSig` may be `""` only for a `csReturn` change on the bound current key: Registry's `setRelayerReturn` carries `walletSig` alone.
   - `shared/Bind` takes `creditsContract` as a parameter (N3): `REGISTRY_KEY` in Custody, the contract's own address in Registry.
10. **`swapFee` lives in Token and in Exchange** (SPEC-AMEND, R2).
    - Token charges `max(swapFee × amount, 0.05)` on every `toExchange` (P2 with R1).
    - Exchange charges it on conversion fills (credit kind 1) as one debit of kind 2, as revision 8 did.
    - Buys (kind 0) pay nothing more in Exchange; slices (kind 2) pay nothing.
    - A `param` decision on `swapFee` or `conversionMax` goes to both contracts.
11. **R1 in Token.**
    - `toExchange` refuses `limit` in three cases: the caller already has 8 open credits; 768 or more credits are open and the caller already has one open; 1,024 credits are open.
    - Kinds 1 and 2 use any free slot up to 1,024: a mint never fails, and its conversion is skipped at 1,024.
12. **Bridge addresses refused** (Review Focus 3).
    - Token refuses `address` for a `to`, a spender or an owner equal to any of the seven genesis addresses or the zero key.
    - Registry and Custody refuse a `csReturn` equal to their own address always, and to any genesis address once linked.
13. **`getGenesis()`** returns `0x` + `hashStruct(Genesis)` of the applied genesis (`""` before). It is the same in all seven contracts.
14. **Flags and participation sources.**
    - Token, Custody, Attest and Tally expose `getFlag(String nodeWallet, int reason)`: `{"seq","on","at"}`, or `seq|on|at` in Custody.
    - Each source draws every flag `seq` from **one monotonic counter per source contract**, so an entry evicted and re-created continues above every value used before (S1).
    - Token and Attest expose `getParticipation(long epoch)`: the exact `Participation` payload text.
    - Relayers re-derive these facts before signing (M2).
15. **`RelayerFlag` `off` at a majority.** The §5.4 table and M1 win over §5.5.3 (SPEC-AMEND).
16. **Tally's small parts.** A payee entry below 1,000,000 ppb (0.001 of the pot) merges into the relayer's `csReturn` entry. The owner accepted this reading; Task 5 writes it into §5.9.2 (N12).
17. **CI layout** (`contract.yml`).

    | Job | What it runs, and when |
    |---|---|
    | `assemble` | Regenerates `gen/` and compares; runs `check_interface.py` from Task 36. |
    | `size` | Per contract: gate at 100,352 B (`to_byte_stream`), report against 90,000 B. |
    | `reproducible` | Builds on two runner images and compares. |
    | `unit` | Matrix: `lib` and the seven contracts. |
    | `harness` | Matrix: the seven contracts plus `multi`, on both jars, traces compared. |
    | `bounds` | Changed contracts, from `git diff` of `gen/<C>.java`, `tests/bounds/<c>.py` and `perf_bounds.py` (S17). |
    | `network` | Dispatch with `network: true`, and `main`. |
    | `deploy-probe` | Dispatch only. |
    | `legacy` | Dispatch only. |

    - **`bounds`:** all contracts run when `github.event.before` is zero or unknown, and on `main`. The dispatch input `bounds` takes a contract name, `all`, or `all-heap` (Task 34, same job, N9). `needs: [harness]`, timeout 240. The controller batches pushes that change `lib` or `shared`.
    - **`shrinker-probe.yml`:** dispatch only.
18. **Channel checksums** (owner decision 2026-12-11, N16; accumulator form by the controller's ruling of the same day; spec 9.4 §5.2, §7.6, §7.11, I29).
    - **Module.** `lib/Chan.java`:
      - `Chan` keeps `long count` and a 256-bit `acc` (`byte[32]`, big-endian). `add(byte[] channelId, byte[] recordKey, byte[] recordHash)` sets `acc = (acc + uint256(keccak256(channelId ‖ recordKey ‖ recordHash))) mod 2^256` and increments `count`. `channelId = keccak256(UTF-8 channel name)` (a constant per end), `recordKey = keccak256(UTF-8 key text)`.
      - Addition is commutative, so equal `(count, acc)` means the same set of records whatever the order: a reorder never alarms, re-sending the missing records repairs a gap, and a missing, extra or forged record is detected. There is no window variant: every end is 32 B plus a counter, plus the `seq` mask at superseding targets.
      - `SeqWin` (≈ 40 B) is the dedup state of a superseding target (`statuses`, `flags.<source>`): a received-`seq` watermark with a 256-bit mask above it. `boolean first(long seq)` answers whether the `seq` is received for the first time; below the window it answers false. Its result feeds `Chan.add` only: **`SeqWin` governs counting, never application**. Whether a status or flag is applied is decided exactly as before, by the per-subject `seq` (`statusSeq`, N7, and the mirrors; the per-`(source, nodeWallet, reason)` flag `seq`), so a status still the newest for its node wallet is applied however far it lies behind the highest global `seq` (no `Exiting`, `Rejected` or `Cancelled` is dropped from a backlog released newest-first, C1, H5). It relies on dense `seq` values (Registry's global status counter; one counter per flag source, Decision 14).
    - **First receipt.** A target adds a record the first time it accepts a valid certificate of that key: applied, `pending`, or counted without being applied (a superseded status or flag, or a record it ignores, such as a status for a node wallet it holds nothing for). A void debit is added (its range was applied); a replacing decision on its own arrival; a `Payout` part once, not on the relays that retry its pending entries. A `done` for a key already received adds nothing. Strict and window channels know first receipt from their watermark and window, keyed channels from their done-sets, superseding channels from `SeqWin`. A record never delivered that has fallen out of the target's dedup window cannot be counted any more (it may still be applied) and stays missing for good: a permanent alarm is the correct signal for that delivery failure.
    - **Keyed done-sets that evict.** `decisions.<target>` keeps its received proposal ids in a `SeqWin` over `proposalId`: a decision below it is still applied when its `(kind, key)` `seq` is above the last applied, but not counted. `payouts` keeps the parts of Exchange's open epochs; a `Payout` of a closed epoch is never paid (M10) nor counted.
    - **`getCertDone` on a channel target** answers exactly one of:
      - `none`: not received, and it would still be applied or counted if it arrived (including a status, flag or decision below the window whose `seq` is above the subject's last applied); relayers re-send it;
      - `pending <time>`: received and counted, waiting for its delay;
      - `applied`: applied and counted;
      - `late`: applied but not counted, because it was below the window when it arrived; never re-sent; it explains a permanent counter gap;
      - `received`: counted, not applied (superseded or ignored); never re-sent;
      - `stale`: never applied nor counted: a superseded record below the window, or a key evicted from a keyed done-set (a `Payout` of a closed epoch; a decision below the window whose `(kind, key)` `seq` is not above the last applied); never re-sent.
    - **Debits.** They are keyed by `debitId` in the channel but by the range's `fromId` as a certificate: their missing records come from the counter gap (Token's next debit id against Exchange's `nextDebitId`), never from per-`debitId` queries. Token's next debit id is always a range start; the missing debits are re-sent only as the archived ranges, exactly as signed, never regrouped (N3).
    - **Flag counters** (Decision 14, S1). Each flag source keeps one monotonic `seq` counter for its `flags.<source>` channel; Registry applies a flag when its `seq` is above the last applied for that `(nodeWallet, reason)` of that source.
    - **Where they show.** Every contract exposes `@Getter getChannels()`: a JSON list with one entry per channel end it holds, in the fixed table order, `[{"channel","role","counter","acc"}]`. `channel` is the name in the table (`decisions.token`, `flags.custody`, …); `role` is `source` or `target`; `counter` is `count` (records emitted at a source, records received at a target); `acc` is `0x` + 64 hex, big-endian. Custody returns the same fields as `|`-separated text, one `channel|role|counter|acc` line per end. Its hourly snapshot (`Snap`) appends a `count` word and an `acc` word per end, after its existing values. The digest of §7.6 covers all seven contracts in the order Token, Custody, Exchange, Registry, Attest, Tally, Gov.
    - **Alarm.** Relayers compare a source end with each target end. Equal counters with different `acc`, or a counter gap older than the relay SLA, raise an alarm. Nothing is refused.
    - **Relayer duty.** Relayers relay every change of a superseding channel (`RelayerStatus`, `RelayerFlag`), not only the latest per subject, so a withheld change shows; they re-send the keys a target lacks. No submission order is required.
    - **Cost.** About 32 B of state per channel end, plus `SeqWin` (≈ 40 B) at each superseding target, and under 1 KB of code per contract; the projections include it.
    - **Channel tests.** Every channel's test in its source or target task checks, through `certs.check_channel`, that the end equals `certs.acc` of its records and that: (a) the same records added in another order give the same `(count, acc)`; (b) a withheld record shows as a counter gap and its re-send repairs it; (c) on a superseding channel, a superseded record is counted once and a repeat of it adds nothing.
    - **Channel table** (key text, then `recordHash`, in brackets):

      | Channel | Source → targets |
      |---|---|
      | `mints` | Polygon deposits → Token, target end only [`depositId`; `hashStruct(Mint)`] |
      | `burns` | Token → Custody [`withdrawalId`; `hashStruct(Burn)`] |
      | `credits` | Token → Exchange [`creditId`; `hashStruct(ExchangeCredit)`] |
      | `debits` | Exchange → Token, per debit [`debitId`; Decision 8 leaf] |
      | `sets` | Registry → Token, Custody, Exchange, Attest, Tally, Gov; from nonce 1 [`nonce`; `Members.hashStruct`] |
      | `slashes` | Custody → Registry, Gov [`slashId`; `hashStruct(Slashed)`] |
      | `statuses` | Registry → Custody, Attest, Tally [`nodeWallet:seq`; `hashStruct(RelayerStatus)`] |
      | `flags.<source>` | Token, Custody, Attest, Tally → Registry [`source:nodeWallet:reason:seq`; `hashStruct(RelayerFlag)`] |
      | `conditionsDays` | Attest → Registry [`day`; `hashStruct(ConditionsDay)`] |
      | `voteOutcomes` | Tally → Registry [`relayerId:voteStart`; `hashStruct(VoteOutcome)`] |
      | `participation.<source>` | Token, Attest → Tally [`epoch:source`; `hashStruct(Participation)`] |
      | `payouts` | Tally → Exchange [`epoch:part`; `hashStruct(Payout)`] |
      | `decisions.<target>` | Gov → each of its six targets, one source end per target [`proposalId`; `hashStruct(Decision)`] |

      Key texts are the Decision 7 keys (wallets base58, integers decimal). Genesis, `BootstrapConditions`, `VaultView` and `Payees` have no channel: they are one-off, applicant-signed, Polygon-hourly or read from the node API.
19. **Size stop rule** (S8, S9; owner decision 2026-12-11 after Task 6b, spec 9.5 §5.15).
    - **Constants.** Byte-code target **90,000 B** per contract (`-g:none`, no shrinker). Deploy gate **100,352 B** (98 KiB) on `deploy_stream`, the node's `to_byte_stream`; the node refuses above 102,400 B (Task 3). They replace 70,000 B and 76,800 B.
    - **Report.** At the end of every task that changes a contract's `gen/` file, including changes to shared modules, `build.py --report` is run for each changed contract and recorded in the README.
    - **Projection.** The measured byte code plus the §5.15 estimate of the rules still to build, plus 1 KB for channels (the accumulator, `SeqWin` where needed, the getter and the snapshot words; no window state since the accumulator ruling). A projection above 90,000 B is only a **warning** to the controller.
    - **Levers.** Above 90,000 B *measured*, the implementer applies the feature-neutral levers of §5.15 without the owner:
      1. pruning lib methods the contract never calls (2–6 KB);
      2. merging more lib classes (`Cert` + `Members` + `Done` + `Seqs`; `Enc` + `Eip712` + `Keccak`; about 2–3 KB);
      3. shorter error details and getter keys; merged small nested classes.

      Inline string concatenation (`-XDstringConcat=inline`, 1–3 KB) changes the pinned build command, so it needs the owner.
    - **Stop.**
      - If a contract's **measured** byte code is still above 90,000 B after the levers, execution stops and the owner decides.
      - If Custody's **measured** deploy size is above the 100,352 B gate at Task 9, execution stops and the owner decides; the option there is an **eighth contract**.
      - Moving a getter-only view and any feature move or cut need the owner (N13). Q2 option (B) is already adopted (Tasks 9–12, 30–31); the shrinker stays out of version 1 (Q5).
    - **Expected sizes** (Task 6b spike, live code, KB): Token ≈ 97, Custody ≈ 107 (≈ 103 with Q2-B; ≈ 99 without and ≈ 95 with Q2-B after the spike's known overcounts of about 8 KB), Exchange ≈ 98, Registry ≈ 81, Attest ≈ 77, Tally ≈ 78, Gov ≈ 82. The levers above save about 5–10 KB per contract. **Token, Exchange and Custody are close to the target** and may stay above it after the levers; their port tasks (9, 13, 19) are the first measures of real code and the stop rule applies there.
    - **CI flag.** The `size` job flags any contract above 90,000 B and fails any non-test contract above 100,352 B.
20. **Pause split** (S7).
    - `shared/Pause`: one level, used by Token and Custody.
    - `token/PauseFull`: the second level, the 72 h expiry, the renewal by a further distinct pauser, and the `mint-mismatch` full pause.
21. **Custody `bondAmount` only from kind `bond`** (S2): two thirds, applied at once. In Custody, `param` holds `creditsConfirmations` only; `param bondAmount` throws `state` (L4).
22. **Threshold plumbing** (N4, N6).
    - `Decisions.Target.threshold(int kind, String key, int n)` takes the member count. Registry passes the size of its latest recorded set.
    - Registry calls `Genesis.check` with its own key and its recorded set-0 hash.
    - `block` applies at once, also in a paused target.

## Cross-plan interfaces

- **Consumes from the vault plan, unchanged:**
  - `testvectors/eip712.json` (vault domain, `SignerSet`, `Claim`);
  - the vault's `SignerSet` rule (2–64 members, sorted, nonce + 1);
  - `creditsContract` = Custody's key;
  - `tools/vectors/verify_eip712.py`. It is extended only additively (N1): its checks of `eip712.json` and `bind.json` stay byte-identical.
- **Produces for the relayer plan** (which is rewritten from this plan and adds the CLI `alignment` command):
  - every method and getter of the Interfaces blocks;
  - the certificate catalogue, the channel table (Decision 18), the key strings (Decision 7) and the leaves (Decision 8);
  - `testvectors/certs.json` (Task 6);
  - `tools/build.py`, `tools/deploy_tx.py`, `tools/verify_deploy.py`;
  - `tests/relay/sim.py`, the reference ordering of relays;
  - the variant `EVM_CHAIN_ID=31337L` plus the test bond constants (Task 10);
  - the carries of Task 36.
- `testvectors/bind.json` keeps its generator. `Bind` and `Leave` are unchanged (`creditsContract` = Registry's key).

---

## Certificate catalogue (referenced by every task)

| Type string (EIP-712, cert domain unless noted) | Payload | Targets | Threshold | Key, order |
|---|---|---|---|---|
| `SignerSet(uint64 nonce,address[] signers,bytes32[] nodeWallets,address[] evmWallets,address[] foundersToAdd,bool freezeFounders)` (vault domain) | `signer:nodeWallet:evmWallet,...` | Token, Custody, Exchange, Attest, Tally, Gov | `T` of set `n` | `n+1`, strict |
| `Genesis(bytes32 bridge,bytes32 token,bytes32 custody,bytes32 exchange,bytes32 attest,bytes32 tally,bytes32 gov,address vault,bytes32 initialSetHash,uint256 cap,uint256 dailyCap,uint256 conservativePrice,uint64 t0,bytes32 versionsHash)` | `signer:nodeWallet:evmWallet,...\|v1,v2,...` | all seven | > half of set 0 | once |
| `VaultView(bytes32 bridge,uint64 hour,uint256 userUsdc,uint64 nextDepositId,uint256 cap,uint256 dailyCap,uint64 signerNonce,bool withdrawOnly,uint64 blockedDepositId)` | — | Token, Custody | `T` | newer hour; current or previous |
| `Mint(bytes32 bridge,uint64 depositId,bytes32 to,uint256 amount,uint64 maxCsPrice,bytes32 evmTxHash)` | — | Token (`mint` only) | `T` | window 256 |
| `Burn(bytes32 bridge,uint64 withdrawalId,uint8 kind,bytes32 from,address to,uint256 amount,bytes32 creditsTo,address fallback)` | — | Custody | majority | strict |
| `ExchangeCredit(bytes32 bridge,uint64 creditId,uint8 kind,bytes32 wallet,uint256 amount,uint64 price)` | — | Exchange | majority | window 256 |
| `ExchangeDebits(bytes32 bridge,uint64 fromId,uint64 toId,bytes32 payloadHash)` | `debitId:creditId:kind:wallet:amount,...` | Token | `T` | strict, ≤ 64 ids |
| `Slashed(bytes32 bridge,uint64 slashId,bytes32 nodeWallet,address signer,uint64 slashedAt,bytes32 prover,uint256 reserveCs)` | — | Registry, Gov | majority | once |
| `RelayerFlag(bytes32 bridge,uint8 source,uint64 seq,bytes32 nodeWallet,uint8 reason,bool on,uint64 at)` | — | Registry | majority | `seq` per `(source,nodeWallet,reason)` |
| `RelayerStatus(bytes32 bridge,uint64 seq,uint64 relayerId,bytes32 nodeWallet,uint8 status,bytes32 csReturn,uint64 voteStart,uint64 voteEnd)` | — | Custody, Attest, Tally | majority | `seq` per `nodeWallet` |
| `ConditionsDay(bytes32 bridge,uint64 day,bytes32 payloadHash)` | `relayerId,...` | Registry | `T` | once |
| `VoteOutcome(bytes32 bridge,uint64 relayerId,uint64 voteStart,bool passed,uint64 passedAt)` | — | Registry | majority | once |
| `BootstrapConditions(bytes32 bridge,uint64 day,bytes32 payloadHash)` | `relayerId:DTFB,...` | Registry | Bootstrap rule | today/yesterday, idempotent |
| `Participation(bytes32 bridge,uint64 epoch,uint8 source,bytes32 payloadHash)` | `nodeWallet:done:expected,...` | Tally | majority | once |
| `Payees(bytes32 bridge,uint64 epoch,bytes32 nodeWallet,bytes32 payloadHash)` | `wallet:amount,...` (whole CS, ≤ 16) | Tally | `T` | once |
| `Payout(bytes32 bridge,uint64 epoch,uint32 part,bytes32 payloadHash)` | `wallet:ppb,...` (≤ 64) | Exchange | `T` | once (pending until paid) |
| `Decision(bytes32 bridge,uint64 proposalId,uint8 kind,uint64 seq,bytes32 keyHash,bytes32 valueHash,uint64 executedAt)` | `key\|value` | per kind (§5.9.3) | majority or `ceil(2N/3)` | once; `seq` per `(kind,key)` |

## File structure

| Path | Responsibility |
|---|---|
| `contracts/credits/manifest.json` | Contract → outer file, modules in order, forbidden modules, and the certificate `"types"` it accepts or emits (Task 6b) |
| `contracts/credits/src/lib/` | `Err`, `Amt`, `Enc` (`Hex`, `Base58` and `Addr` merged in Task 6b), `Recs`, `Keccak`, `Secp`, `Eip712`, `Claims` (Custody only), `Json` (never in Custody), `Merkle`, `Roots`, `Cert` (with `Members`, `Done`, `Seqs`), `Copy`, `Budget`, `Decisions`, `Core`, `Chan` |
| `contracts/credits/src/shared/` | `Bind` (Registry, Custody), `Pause` (Token, Custody), `Emit` (Custody, Exchange), `VaultView` (Token, Custody), `Flags` (Token, Custody, Attest, Tally), `Tallies` (Attest, Tally), `Mirror` (Attest, Tally) |
| `contracts/credits/src/<contract>/` | That contract's modules and `Outer.java` |
| `contracts/credits/gen/` | Generated `CsUsdc*.java` (seven), `CsUsdcLib.java` and `CsUsdcProbe.java` (tests) |
| `contracts/credits/tools/` | `assemble.py`, `build.py`, `deploy_tx.py`, `verify_deploy.py`, `jdk.lock` |
| `contracts/credits/legacy/` | Frozen `CsUsdcBridge.java`, README, tests |
| `contracts/credits/tests/unit/common/` | `UnitTests`, `Check`, `Keys`, `TestJson`, `BudgetSupport` |
| `contracts/credits/tests/unit/{lib,<contract>}/` | Per-module tests; `StateBudgetTest` per contract |
| `contracts/credits/tests/{unit.sh,stubs/,variants.py,compare_traces.py}` | Unit runner, API stubs (built into `stubs-classes`), variants, trace comparison |
| `contracts/credits/tests/harness/` | `conftest.py`, `contract.py`, `certs.py`, `eip712.py`; `<contract>/test_*.py`; `matrix/`; `multi/` |
| `contracts/credits/tests/relay/` | `sim.py`, `vault_model.py`, `invariants.py`, `network_transport.py` |
| `contracts/credits/tests/perf_bounds.py`, `tests/bounds/<contract>.py` | Bounds framework and per-contract builders (`probe.py`, `all.py`) |
| `contracts/credits/tests/network/` | `deploy_probe_net.py` (Task 3), `bridge_contract_net.py` (Task 35) |
| `testvectors/certs.json`, `tools/vectors/gen_certs.py` | Certificate vectors of the 16 cert-domain types |
| `.github/workflows/contract.yml`, `shrinker-probe.yml` | CI (Decision 17) |

**Hub files.** Every task that creates a module adds it to `manifest.json` (and to `CsUsdcLib` when it is `lib` or `shared`), runs `assemble.py` and commits `gen/`. The Files lists below say "manifest/gen" for this.

## Shared interfaces (referenced by every task)

**Every contract's outer class** (Tasks 6–8 produce the pieces; each contract task wires them):

```java
public String relay(String type, String fields, String payload, String sigs)  // "applied" | "pending <ms>"; throws done/signature/cap/time/state/limit/mismatch/amount
@Getter public String getState()      @Getter public String getBounds()     @Getter public String getAccounts()
@Getter public String getSignerSet(long nonce)   // -1 = the copy's current set
@Getter public String getGenesis()    @Getter public String getSnapshot()   @Getter public String getParams()
@Getter public String getCertDone(String type, String key)   // "none" | "applied" | "pending <ms>"
@Getter public String getChannels()   // [{"channel","role","counter","acc"}]; Custody: channel|role|counter|acc lines (Decision 18)
@Getter public long getTime()
private long begin(int method)        // now = core.now(getBlockchainTimeMills()); lazy(now, new Budget(MAX_LAZY)); Gate.check
```

**Python harness** (`contract.py`, `certs.py`; Tasks 2 and 6):

```python
class Clock: set(ms); advance(*, days=0, hours=0, minutes=0, seconds=0, ms=0) -> int; now
class Contract:                     # replaces legacy Bridge
    name: str; address: str
    call(who, method, *args) -> dict; ok(who, method, *args); fails(who, method, *args, prefix) -> str
    get(method, *args); getj(method, *args); gett(method, *args) -> list[str]   # Custody text
    pay(who, amount, text) -> dict; relay(who, cert) -> str; channels() -> dict[str, tuple[int, str]]   # (counter, acc)
def deploy_contract(ex, recorder, name: str, consts: dict, executor=None) -> Contract  # local build bytes, race retry
@dataclass class Cert: type: str; fields: str; payload: str; sigs: str
class TestSigner:
    def __init__(self, keys: list[LocalAccount], *, chain_id=137, bridge: bytes, vault: str | None = None)
    def cert(self, type_name: str, values: list, payload: str = "", signers: list[int] | None = None) -> Cert
    def signer_set(self, nonce: int, members: list["Member"], signers: list[int] | None = None) -> Cert
def fields_text(type_name: str, values: list) -> str; def struct_hash(type_name, values) -> bytes
def acc(channel: str, records: list[tuple[str, bytes]]) -> tuple[int, bytes]   # reference of Chan: (count, acc) over (key text, recordHash)
def check_channel(contract, channel: str, role: str, records, *, resend, superseded=None) -> None   # Decision 18 channel tests (a)–(c)
L, I, S, D, B = v_long, v_int, v_str, v_dec, v_bool
```

**Lib interfaces after Task 6b** (commit `ee6922c`; `.superpowers/sdd/2026-12-11-credits-split/task-6b-report.md`). The texts of Tasks 1 and 6 describe the modules as first built; where they differ, this block wins, and Tasks 7–36 use these names:

- **`Enc`** replaces `Hex`, `Base58` and `Addr`, with the same methods: `of`, `bytes`, `decode`, `encode`, `credits`, `evm`, `evm20`, `isZero`, `key`, `keyOrNull`.
- **`Eip712`** keeps its core only: the words (`text`, `u64`, `addr`, `bool`, `b32(byte[])`, the arrays), `domainVault`, `domainBind`, `digest(domain, struct)` and `hashSignerSet`. **`Claims`** holds `CLAIM_TYPE`, `KIND_*`, `uint`, `hashClaim` and `hashClaimUnits`; only Custody lists it. The `Bind` and `Leave` hashes live in `shared/Bind`.
- **`Cert`** is the parsed certificate (`Parsed` is folded into it): `int type; String[] f; String payload; byte[] bridge; Members members` and the accessors `u64`, `u8`, `units`, `b32`, `addr`, `bool`.
  ```java
  static Cert parse(String type, String fields, String payload, byte[] bridge32)  // a type nulled by the contract's "types" list throws state
  static byte[] hashStruct(Cert p)
  static byte[] digest(long chainId, Cert p)     // cert domain; throws state for C_SIGNER_SET (vault domain, Members.hashStruct)
  static String key(Cert p)                      // Decision 7
  static long signers(byte[] digest, String sigs, Members m, long excluded)  // member-index mask; excluded = mask of member indexes never counted (they still take part in the order check)
  static void need(long mask, int threshold)
  ```
  `Members`, `Done` and `Seqs` are in the same module. `Excluder` is gone: a caller that must not count some keys (Custody's slashed keys, M7) passes their member indexes in the copy as `long excluded`.
- **`"types"` per contract** in `manifest.json`: the assembler rewrites the type string of every type not listed to `null` (`SignerSet` and `Genesis` are always kept, so the `C_*` indexes hold); `Cert.parse` refuses a nulled type with `state`. The list holds the types a contract accepts **and** the types it emits as records (a source computes `hashStruct` of its own records, Decisions 8 and 18). A contract task that adds a type to a contract adds it to that list.
- **Per-contract lib modules** (README "Minimal manifests"; the shared modules of Tasks 7–8 come on top):

  | Contract | lib modules | `"types"` (accepted; emitted) |
  |---|---|---|
  | Token | `Err Amt Enc Recs Keccak Secp Eip712 Json Merkle Cert` | `VaultView Mint ExchangeDebits Decision`; `Burn ExchangeCredit RelayerFlag Participation` |
  | Custody | `Err Amt Enc Recs Keccak Secp Eip712 Claims Merkle Cert` (forbid `Json`) | `VaultView Burn RelayerStatus Decision`; `Slashed RelayerFlag` |
  | Exchange | `Err Amt Enc Recs Keccak Secp Eip712 Json Merkle Cert` | `ExchangeCredit Payout Decision` |
  | Registry | `Err Amt Enc Keccak Secp Eip712 Json Cert` | `Slashed RelayerFlag ConditionsDay VoteOutcome BootstrapConditions Decision`; `RelayerStatus` |
  | Attest | `Err Enc Keccak Secp Eip712 Json Cert` | `RelayerStatus Decision`; `ConditionsDay RelayerFlag Participation` |
  | Tally | `Err Amt Enc Keccak Secp Eip712 Json Cert` | `RelayerStatus Participation Payees Decision`; `VoteOutcome RelayerFlag Payout` |
  | Gov | `Err Amt Enc Keccak Secp Eip712 Json Cert` | `Slashed`; `Decision` |

  `Recs` only in Token, Exchange and Custody, `Merkle` only in Token, Custody and Exchange, `Json` never in Custody. A port that meets legacy code using a module its list leaves out (the legacy Registry and Attest use `Recs` widely) rewrites that code rather than adding the module.
- **Relayer note** (for the relayer plan): `Cert.signers` ignores a signature that recovers nothing, but a signature that recovers to any other address still takes part in the sort-and-duplicate check, so the relayer recovers every collected signature itself and sends only members of the target's copy, sorted by address, without duplicates, at most 64.

---

### Task 1: Module tree, assembler and the legacy freeze

**Files:**
- Create:
  - `contracts/credits/manifest.json`, `contracts/credits/tools/assemble.py`;
  - `contracts/credits/src/lib/{Err,Amt,Hex,Base58,Addr,Recs,Keccak,Secp,Eip712,Json,Merkle,LibOuter}.java`, `contracts/credits/gen/CsUsdcLib.java`;
  - `contracts/credits/tests/unit/common/*`: copies of `UnitTests`, `Check`, `Keys`, `TestJson`;
  - `contracts/credits/tests/unit/lib/{AmtTest,AddrTest,CryptoTest,AssembleTest}.java`, `contracts/credits/tests/test_assemble.py`;
  - `contracts/credits/tests/stubs/` (a copy of the legacy stubs), `contracts/credits/tests/unit.sh`, `contracts/credits/README.md` (new).
- Move (unchanged): `contracts/credits/{CsUsdcBridge.java,README.md,tests/**}` → `contracts/credits/legacy/`.
- Modify: `.github/workflows/contract.yml` (jobs `assemble`, `unit` matrix, `legacy`); `.gitignore` (`__pycache__/`, `contracts/credits/build/`, `tests/stubs-classes/`).

**Interfaces:**
- **Consumes:** the legacy nested classes `Amt`, `Hex`, `Base58`, `Addr`, `Recs`, `Keccak`, `Secp`, `Eip712`, `Json`, `Merkle`, and the outer `err` (legacy line 151).
  - From `Eip712`, only the domains, `digest`, `hashSignerSet` and `hashClaim`.
  - `hashBind` and `hashLeave` go to `shared/Bind` (Task 9); `mintDataHash` and `hashPause` are dropped.
- **Produces:**
  - `python3 contracts/credits/tools/assemble.py [--check] [--only NAME]`;
  - the header grammar and manifest schema of Decision 1, with `"forbid"`;
  - `gen/CsUsdcLib.java` (`final class CsUsdcLib`, declaring every constant with its default);
  - `unit.sh lib|token|custody|exchange|registry|attest|tally|gov [Class[.method] ...]`, which compiles `tests/stubs`, the group's generated file (`CsUsdcLib.java` for `lib`), `tests/unit/common/*.java` and `tests/unit/<group>/*.java`.

- [ ] **Step 1: Failing tests.**
  - `test_assemble.py`:
    - `test_check_passes_on_committed_gen` (`--check` exits 0);
    - `test_hand_edit_detected` (a byte changed in a copy of `gen/` makes it exit 1 and name the file);
    - `test_missing_required_module_fails`;
    - `test_missing_const_fails`;
    - `test_forbidden_module_fails` (a manifest whose Custody pulls `Json` in transitively exits 1, naming the chain);
    - `test_module_copied_verbatim` (each module's text appears byte-identical in every generated file that lists it).
  - `AssembleTest.testLibAggregateHasEveryModule`: each module class is present in `CsUsdcLib`, checked by reflection (N8).
  - `AmtTest`, `AddrTest`, `CryptoTest`: copied from legacy with `CsUsdcBridge.` replaced by `CsUsdcLib.`, plus `CryptoTest.testKeccakBoundaries135_136_137`.
- [ ] **Step 2: Run, expect FAIL.**
  - `python3 -m pytest contracts/credits/tests/test_assemble.py -q`
  - `contracts/credits/tests/unit.sh lib`
- [ ] **Step 3: Implement.**
  - `git mv` the legacy tree first, with no edits.
  - Copy the classes into `src/lib/` with headers. `Err.err` replaces the outer `err`.
  - Document `Merkle.verify` as working on full trees only.
  - The banner of each generated file reads `// GENERATED by contracts/credits/tools/assemble.py from manifest.json — do not edit`. Files have LF endings.
- [ ] **Step 4: Run, expect PASS.** Also check that `contracts/credits/legacy/tests/unit.sh` still passes.
- [ ] **Step 5: CI.**
  - `assemble` job: runs `--check` and `test_assemble.py`.
  - `unit` matrix: `lib` for now.
  - `legacy` job: on dispatch with `legacy: true`, runs `legacy/tests/unit.sh`. The legacy `harness`, `bounds` and `network` jobs point at the `legacy/` paths and run only with `legacy: true`; the network job stays BLOCKED on size until Task 35.
  - Push; green.
- [ ] **Step 6: Commit** — `feat(credits): module tree, assembler and frozen legacy contract`.

---

### Task 2: Build, pointer source, deploy-size gate and the harness on deployable bytes

**Files:**
- Create:
  - `contracts/credits/tools/{build.py,deploy_tx.py,jdk.lock}`, `contracts/credits/tests/test_build.py`;
  - `contracts/credits/tests/harness/{contract.py,conftest.py}`, from legacy `bridge.py` and `conftest.py`;
  - copies from legacy: `contracts/credits/tests/harness/eip712.py`; `contracts/credits/tests/compare_traces.py` (keeping the exclusion of the deploy-time token-standard field, F16); `contracts/credits/tests/variants.py` (adding a check of the `USDC_TOKEN` shape);
  - `contracts/credits/tests/harness/lib/test_lib_probe.py`, `contracts/credits/src/lib/ProbeOuter.java` (test only).
- Modify: `manifest.json`/`gen/` (`CsUsdcProbe`, test only); `.github/workflows/contract.yml` (jobs `size`, `reproducible`, `harness` matrix).

**Interfaces:**
- **Consumes:** Task 1.
- **Produces:**
  - **`build.py`:** `python3 tools/build.py NAME [--const K=V ...] [--out DIR] [--report] [--gate BYTES] [--deploy --commit SHA]`. It writes:
    - `DIR/<NAME>/classes/*.class`;
    - `DIR/<NAME>/<NAME>.java` (constants applied);
    - `DIR/<NAME>/pointer.txt`;
    - `DIR/<NAME>/report.json`: `{"bytecode","classes","deploy_api","deploy_stream","deploy","sha256_java","sha256_classes"}`.

    It compiles `tests/stubs` once into `tests/stubs-classes`. `--deploy` refuses empty placeholders (Decision 3).
  - **`deploy_tx.py`:**
    - `deploy_transaction(name, classes: list[tuple[str, bytes]], pointer: str, token_standard: int, deployer_pk: bytes, inner_id: int) -> api.Transaction`;
    - `sizes(tx) -> dict(api=int, stream=int)`;
    - `pointer_source(name, commit, path, sha256_java, consts: dict, jdk: str, command: str) -> str`, where `consts` holds only the declared constants, in the fixed order (S19).
  - **Harness:** `deploy_contract(ex, recorder, name, consts, executor)`:
    - loads `build/<NAME>/classes` as `ByteCodeObject`s sorted by name, never the executor's compile;
    - retries the official 1518 constants race;
    - `conftest.py` wraps `executor_harness.make_server` with `client_timeout=None` for the session.

- [ ] **Step 1: Failing tests.** In `test_build.py`:
  - `test_pointer_source_format`: the exact regex, one line, at most 1,024 B (B2). Checked for Registry (`EVM_CHAIN_ID USDC_TOKEN`), Custody (`+ REGISTRY_KEY`) and Token (`+ SET0_HASH`); the sha256 is that of `<NAME>.java` with the constants applied (S19).
  - `test_same_bytes_twice`.
  - `test_deploy_refuses_placeholders`.
  - `test_gate_fails_above_76800`: `--const PROBE_PAD=90000 --gate 76800` exits 1. Since spec 9.5 the default gate is 100,352 B on `deploy_stream`; the follow-up that changes `DEPLOY_GATE` and `BYTECODE_TARGET` in `tools/build.py` (and the literals of `tools/size_table.py`, `contract.yml` and the README) renames this test to the new gate and adds one that a probe with `stream` above 100,352 B fails and one at or below it passes.
  - `test_sizes_consistent`: `stream ≤ api + 64`, and both sizes are above the byte code.

  In `test_lib_probe.py`, `test_probe_runs_deployable_bytes`: deploys `CsUsdcProbe` from `build/`; a getter returns `Keccak("abc")` = `4e03657a…`.
- [ ] **Step 2: Run, expect FAIL.**
- [ ] **Step 3: Implement.**
  - `build.py` uses the JDK of `jdk.lock` (`TEMURIN_11_URL`, `TEMURIN_11_SHA256`). It downloads into `~/.cache/credits-jdk`, verifies the sha256, and never uses a system `javac`.
  - `CsUsdcProbe` has the long constant `PROBE_PAD`, which sizes one nested class made of distinct string constants.
- [ ] **Step 4: Run, expect PASS.** Run the harness locally on one jar: `python3 -m pytest contracts/credits/tests/harness/lib -q --node $S/node --jar $S/contract-executor.jar --jdk $S/jdk --trace-dir $S/tr`.
- [ ] **Step 5: CI.**
  - `size` job: builds every non-test contract and fails on a deploy above the gate. Its summary table shows `bytecode` against the target and `deploy` against the gate, and flags byte code above the target (Decision 19). As built: gate 76,800 B on the larger of `api` and `stream`, target 70,000 B; **since spec 9.5: gate 100,352 B on `stream`, target 90,000 B**. It needs a node checkout for the Thrift IDL.
  - `reproducible` job: builds on `ubuntu-24.04` and on `ubuntu-22.04` and compares `sha256_classes` (§13.2 item 15).
  - `harness` matrix: the `lib` group for now. Each group runs pytest on both jars and then `compare_traces.py`.
  - Push; green.
- [ ] **Step 6: Commit** — `feat(credits): reproducible build, pointer source and deploy-size gate`.

---

### Task 3: Early private-network deploy of a realistic-size skeleton

**Files:**
- Create: `contracts/credits/tools/verify_deploy.py`, `contracts/credits/tests/network/deploy_probe_net.py`.
- Modify: `contracts/credits/tools/deploy_tx.py` (the calibrated rule), `.github/workflows/contract.yml` (job `deploy-probe`, dispatch input `deploy_probe`), `contracts/credits/README.md` (Deploy section).
- Separate commit in the knowledge repository: `knowledge/platform/max-transaction-size.md` (N10).

**Interfaces:**
- **Consumes:**
  - `build.py`, `deploy_tx.py`, `CsUsdcProbe`;
  - `.github/actions/credits-testnet` (input `hook`);
  - helpers of the legacy `bridge_contract_net.py`.
- **Produces:**
  - `python3 tools/verify_deploy.py --api HOST:PORT --address B58 --deployer B58 --inner-id N --commit SHA NAME [--const K=V ...]`. It exits 0 when three things hold:
    - every class equals `SmartContractGet(address).byteCodeObjects`;
    - the stored `sourceCode` equals the pointer;
    - `blake2s(deployer ‖ innerID 6 B LE ‖ concat(byte code))` equals the address.

    It re-applies the constants to `gen/<NAME>.java` at the commit.
  - The calibrated size rule in `deploy_tx.sizes`.

- [ ] **Step 1: Write `deploy_probe_net.py`.** Same CLI as `tokens.py`: `work nodes [--via N] [--json OUT]`.
  - Build `CsUsdcProbe` at three pads, so the gate size is about 75,000 B, about 102,300 B and about 102,500 B.
  - Deploy each by `TransactionFlow` with its pointer source.
  - After each deploy, check `SmartContractGet` on every node. A divergence on a 1518 node is reported as the known constants race and re-run, not counted as a failure (N14).
  - Assert that the first two land and are callable on all 5 nodes with equal state hashes, and that the third is refused.
  - Run `verify_deploy.py` on the first.
  - Record both sizes, the node's verdict and the fee in `deploy_probe.json`.
- [ ] **Step 2: Workflow job `deploy-probe`.**
  - `uses: ./.github/actions/credits-testnet`, with `hook: contracts/credits/tests/network/deploy_probe_net.py`.
  - Environment: `NODES=5 CONTRACTS=1 TOKENS=1 TOKENS_VIA=1 FUND=1 EXECUTOR_JAR_ALT=$OFFICIAL_JAR`.
- [ ] **Step 3: Run** `gh workflow run contract.yml -f deploy_probe=true`.
  - Expected: the refusal boundary lies between the two measured sizes of the same measure. If not, fix `deploy_tx.sizes` and re-run.
  - An official-JVM crash (SIGSEGV) is an infrastructure flake: re-run.
  - Record which measure the node uses in the README and in the knowledge note (§13.2 item 14).
- [ ] **Step 4: Commit** — `test(credits): pointer-source deploys of realistic size on the private network`.

---

### Task 4: Shrinker probe per contract (information only)

**Files:** Modify `.github/workflows/shrinker-probe.yml`.

**Interfaces:**
- **Consumes:** `manifest.json`, `build.py --out`.
- **Produces:** a dispatch-only report, per contract, of the byte code before and after ProGuard variants (a) and (b), with the serialized-form check (Q5).

- [ ] **Step 1: Jars.** Add `log4j-api` and `log4j-core` 2.24.2 and the `org.json` jar at the version that `proguard-base-7.7.0.pom` names, each verified against its SHA-1 on Maven Central.
- [ ] **Step 2: Per contract.** Run `build.py NAME --out work/NAME` for every non-test contract in the manifest, plus `legacy/CsUsdcBridge.java` once as the baseline. Output one table row per contract and variant.
- [ ] **Step 3: Run** `gh workflow run shrinker-probe.yml`.
  - Expected: green, with every serialized-form check "all identical".
  - If it cannot be made green in this task, delete the workflow and `.github/shrinker/` and say so in the commit message.
- [ ] **Step 4: Commit** — `ci(credits): shrinker probe per contract, information only`.

---

### Task 5: Spec revision 9.4: R1–R4, channel checksums and the plan's SPEC-AMEND items

**Files:** Modify `docs/spec.md`.

**Interfaces:**
- **Consumes:** R1–R4; Decisions 8, 9, 10, 15, 16, 18, 21; the S14 items of the pre-flight scan.
- **Produces:** spec revision 9.4, which every later task implements.

- [ ] **Step 1: R1.**
  - Sections: §5.5.1 (the `credits` bound), §5.5.2 (`toExchange`), the `toExchange` row of §11.
  - Rule: at most 8 open credits per wallet; the last 256 of the 1,024 open slots only for wallets with no open credit.
  - Minimum swap fee on `toExchange`: **0.05 csUSDC** (was 0.01). The P2 row of §12.4 changes to 0.05.
- [ ] **Step 2: R2.**
  - §3.1, `T` row: the credits of `EXCHANGE` move to the majority row.
  - §7.10, withheld table: `ExchangeCredit` is blocked by `ceil(N/2)` silent relayers from N = 14.
  - §5.7.2: kind 1 pays the swap fee as a debit of kind 2; kind 0 pays it in Token; kind 2 pays none (Decision 10).
  - §11, "where each parameter lives": `swapFee` and `conversionMax` live in Token and in Exchange.
- [ ] **Step 3: R3.**
  - Sections: §5.5.1, §5.5.2, §5.7.2.
  - A root hashes each record as created (residual excluded) and is computed when the bucket's last id is created.
  - The leaves are those of Decision 8, and an open credit stays in the open table until it settles.
- [ ] **Step 4: R4.**
  - Sections: §5.7.3, §7.6, §3.3 item 29, §11.
  - Relayers deliver **every** claim untouched for 30 days, up to 16 per cycle, oldest first.
  - The eviction age becomes **180 days** (was 90).
- [ ] **Step 5: Channel checksums** (owner decision 2026-12-11).
  - **§5.2:** a new rule common to all seven contracts.
  - **New §7.11:** the channel table, the record encoding, the alarm rule and the relayers' duty, taken from Decision 18:
    - `recordHash` and key text per channel;
    - `acc = (acc + uint256(keccak256(channelId ‖ recordKey ‖ recordHash))) mod 2^256` with a counter, the target adding on first receipt (fix round 1);
    - superseding channels relayed change by change.
  - **Getter:** `getChannels()` in every contract, with the format of Decision 18 (JSON list `{"channel","role","counter","acc"}`; Custody `|` text), the fixed channel names and the channel list of the table.
  - **§7.6, digest layout:** each contract's snapshot appends, after its existing values, a 32-byte word for `count` and one for `acc` for every channel end it holds, in table order. The digest covers Token, Custody, Exchange, Registry, Attest, Tally, Gov in that order; a contract with no snapshot contributes zeros.
  - **§5.11 and §5.15:** about 32 B of state per channel end (plus `SeqWin` at superseding targets), under 1 KB of code per contract.
  - **§10:** a new invariant I29: the channel ends of a settled bridge are equal (alarm only).
- [ ] **Step 6: Wording found by the plan and the pre-flight scan.**
  - §5.4 payload formats: `ExchangeDebits` is `debitId:creditId:kind:wallet:amount`, amounts with 6 decimals.
  - §5.5.3: the orphan flag clears at a majority (Decision 15).
  - §5.6.3 and §5.1: `bindUpdate(nodeWallet, …)` and `leaveBond(nodeWallet, nonce, walletSig)`; `signerSig` is empty for a `csReturn`-only change (Decision 9).
  - §5.6.2: `Burn` is relayed at a **majority** (not `T`).
  - §11: deposits 2–1,000 USDC; Custody's `bondAmount` comes from kind `bond` only (Decision 21).
  - §11: the community vote runs in block time, with no pause clock (Q6: no pause in Tally or Registry).
  - §5.9.2: the 0.001 reading of Decision 16.
  - §7.10 table: drop the leftover "`Allocation`".
  - §3.3: items in numeric order.
- [ ] **Step 7: Revision row and §15.** Add revision 9.4 to the header and the history, and §15 rows for R1–R4, S14 and the checksum decision.
- [ ] **Step 8: Commit** — `docs(spec): revision 9.4, R1–R4, channel checksums and wording from the split plan`.

---

### Task 6: Certificate engine, members and the test signer

> **Changed by Task 6b** (`ee6922c`): `Parsed` is folded into `Cert`, `Excluder` became `long excluded`, `Cert.digest` takes the parsed `Cert` and refuses `SignerSet`, `Hex`/`Base58`/`Addr` are `Enc`, the claim hashes are in `Claims`. The text below is the Task 6 brief as built; "Lib interfaces after Task 6b" in Shared interfaces is current.

**Files:**
- Create:
  - `contracts/credits/src/lib/Cert.java` (with `Members`), `contracts/credits/tests/unit/lib/{CertTest,MembersTest}.java`;
  - `contracts/credits/tests/harness/certs.py`;
  - `tools/vectors/gen_certs.py`, `testvectors/certs.json`;
  - `contracts/credits/tests/harness/matrix/{__init__.py,checks.py,test_cert_matrix.py}`.
- Modify: `tools/vectors/verify_eip712.py` (additive only, N1), `testvectors/README.md`, manifest/gen.

**Interfaces:**
- **Consumes:** `Keccak`, `Secp`, `Eip712.digest`, `Eip712.hashSignerSet`, `Eip712.domainVault`, `Hex`, `Base58`, `Addr`, `Amt.sane`, `Err`.
- **Produces:**
  - **Type strings:** `Cert.TYPES`, the 17 type strings of the catalogue, verbatim. `Cert.C_SIGNER_SET = 0 … C_DECISION = 16`, in catalogue order.
  - **`Members`** (B1):
    - `String[] signers; byte[][] nodes; String[] evms`;
    - `static Members parse(String payload)`: sorted, 2–64 members, otherwise `mismatch`;
    - `byte[] hashStruct(long nonce, boolean freeze)` (vault rules, via `Eip712.hashSignerSet`);
    - `int indexOfSigner(String)`, `int indexOfNode(byte[])`;
    - `String text()`. There is no JSON renderer inside lib modules used by Custody (S15).
  - **Parsing and hashing:**
    - `static byte[] Cert.domain(long chainId)`;
    - `static Parsed Cert.parse(String type, String fields, String payload, byte[] bridge32)`. It throws `state` for an unknown type; `mismatch` for non-canonical text, a `uint64` above `Long.MAX_VALUE` (S11) or a payload-hash mismatch; `limit` above 4,096 B; `amount` for a `uint256` above `Long.MAX_VALUE` units.
    - `static byte[] Cert.hashStruct(Parsed p)`. `SignerSet` delegates to `Members.hashStruct`.
    - `static byte[] Cert.digest(long chainId, byte[] structHash)`.
    - `static String Cert.key(Parsed p)` (Decision 7).
  - **`Parsed`:** `int type; String[] f; String payload; long u64(int i); int u8(int i); long units(int i); byte[] b32(int i); String addr(int i); boolean bool(int i)`.
  - **Signatures:**
    - `static long Cert.signers(byte[] digest, String sigs, Members m, Excluder ex)` returns a member-index bitmask. It recovers every signature, with no early exit. Non-members and excluded keys are ignored.
    - It throws `limit` above 64 signatures (S10), and `signature` on a bad length or on unsorted or duplicated signers.
    - `static void Cert.need(long mask, int threshold)` throws `signature` when the threshold is not reached.
    - `interface Excluder { boolean excluded(byte[] signer20); }`.
  - **Done-sets:**
    - `Done implements Serializable`: a watermark `below` plus a 256-bit window; `has(long)`; `add(long)` throws `limit` at `below + 256`.
    - `Seqs implements Serializable`: `boolean newer(String key, long seq)`, `void set(String key, long seq)`, bounded by its constructor.
  - **Python:**
    - `certs.py`, as in the Shared interfaces block;
    - `matrix/checks.py`: `CHECKS = [threshold_edge, replay, replay_same_block, wrong_target, stale_set, lag, before_genesis, noncanonical, superseded_seq]`;
    - `Row(type, target, build, checks: set[str])`, where `build(env) -> Cert`;
    - `test_cert_matrix.py` runs only the declared checks. Every other check is reported as **skipped**, never passed (S12), and an empty registry skips explicitly (N8).
  - **`certs.json`:** format 1, three-field domain `CreditsUsdcBridgeCert`, one vector for each of the **16** cert-domain types, with keys K1–K3 of `eip712.json` and a `payloadHash` where the type has one. `SignerSet` is checked against `eip712.json` (B1).

- [ ] **Step 1: Failing tests.**
  - `CertTest.testTypeStringsVerbatim`: the typeHash of each of the 16 types equals `certs.json`; the `SignerSet` typeHash equals `eip712.json`.
  - `CertTest.testVectors`.
  - `MembersTest.testSignerSetVectorsOfEip712`: the `structHash` of the `signerset-*` vectors.
  - `MembersTest.testTwoTo64Sorted`.
  - `CertTest.testThresholdsN2to64`: N = 14 gives 7, 8, 10; N = 64 gives 7, 33, 43.
  - `CertTest.testNonMembersIgnoredDuplicatesRefused`: high-`s` and `v` ∈ {0, 1} are ignored.
  - `CertTest.testReplayOtherBridgeChainType`.
  - `CertTest.testFieldsCanonicalOnly`:
    - `007`, `+1`, `0X…`, upper-case hex, a trailing `|`, an empty field, a space, 2⁶⁴ and **2⁶³** throw `mismatch`;
    - 2⁶³ units throws `amount`.
  - `CertTest.testPayloadAndSignatureCaps`: 4,096 B passes and 4,097 throws `limit`; 64 signatures pass and **65 throw `limit`**.
  - `CertTest.testDoneWindow`.
  - `CertTest.testSeqsSupersede`.
  - `CertTest.testKeys`.
- [ ] **Step 2: Run, expect FAIL** — `contracts/credits/tests/unit.sh lib CertTest MembersTest`.
- [ ] **Step 3: Implement** the signatures above.
- [ ] **Step 4: Vectors.**
  - Generate: `python3 tools/vectors/gen_certs.py > testvectors/certs.json`.
  - Check: `python3 -P tools/vectors/verify_eip712.py testvectors/certs.json`. Its `eip712.json` and `bind.json` checks stay unchanged.
  - CI regenerates `certs.json` and diffs it.
- [ ] **Step 5: Run, expect PASS.** `unit.sh lib`; the matrix reports "0 rows, skipped".
- [ ] **Step 6: Commit** — `feat(credits): certificate engine, members, test signer and certificate vectors`.

---

### Task 7: Lazy budget, signer-set copy, genesis and pending decisions

**Files:**
- Create: `contracts/credits/src/lib/{Budget,Copy,Decisions}.java`, `contracts/credits/tests/unit/lib/{BudgetTest,CopyTest,DecisionsTest,GenesisTest}.java`.
- Modify: manifest/gen.

**Interfaces:**
- **Consumes:**
  - `Cert` (the parsed certificate; `Parsed` folded in) and `Members` (Tasks 6 and 6b; see "Lib interfaces after Task 6b");
  - from legacy: the `Registry` set records and the risk classes of `Params`.
- **Produces:**
  - **`Budget`** (B1): `Budget(int max)`, `boolean take()`, `int used()`. It is charged before each change and never exceeded.
  - **`Copy implements Serializable`:**
    - `long nonce; long appliedAt; Members members()`;
    - `int n(), t(), majority(), twoThirds(), u()`;
    - `void genesis(Members set0, long now)`;
    - `String applySignerSet(long chainId, byte[] vaultDomain, Cert setFields, String payload, String sigs, long now, long excluded)`. `excluded` is a mask of member indexes of the current copy that never count (Custody's slashed keys; `0` elsewhere). The nonce must be exactly `nonce + 1`: an older one throws `done`, a later one `state`. The set must carry `T` of the current members. A valid set is never refused for an excluded key (M7). The set is hashed in the vault's domain through `Members.hashStruct` and `Eip712.digest(vaultDomain, …)`, never through `Cert.digest`, which throws `state` for `SignerSet`.
    - `String text()`.
  - **`GenesisData implements Serializable`:** the seven keys, the vault, `initialSetHash`, `cap`, `dailyCap`, `conservativePrice`, `t0`, the versions, and `hash`.
  - **`static GenesisData Genesis.check(Cert p, String payload, String registryKey, String set0Hash)`.** Registry passes its own key and its recorded set-0 hash (N4). Every check must pass:
    - the payload set hashes to `initialSetHash`, and the versions hash to `versionsHash`;
    - `bridge = registryKey`;
    - `set0Hash` matches when it is not empty;
    - more than half of set 0 signed.

    An empty required constant throws `state`.
  - **`Decisions implements Serializable`** (at most 16 pending):
    - `String receive(Cert d, String payload, long now, boolean paused, Target t)` returns `applied` or `pending <t>`;
    - `int runDue(long now, boolean paused, Target t, Budget b)`;
    - `interface Target { int risk(int kind, String key, String value); int threshold(int kind, String key, int n); void apply(int kind, String key, String value, long executedAt, long now); }` (N4);
    - risk classes: `RISK_LOWER = 0`, `RISK_RAISE = 1`, `RISK_NOW = 2`; `-1` means refused (`state`, L4);
    - `block` is `RISK_NOW` and applies while paused (N6);
    - a newer decision with the same `(kind, key)` replaces a pending one and restarts its 7 days; only a newer `seq` is accepted.

- [ ] **Step 1: Failing tests.**
  - `BudgetTest.testChargedBeforeChangeNeverExceeded`.
  - `CopyTest`:
    - `testVaultSignerSetVectors`: the `signerset-*` vectors apply as nonce 1 on a genesis set of K1–K3;
    - `testStrictNonce`;
    - `testLagCountsOwnMembers`;
    - `testExcludedKeyNeverCountsButSetApplies`.
  - `GenesisTest`:
    - `testSet0HashRequired`;
    - `testMoreThanHalfOfSet0`: 2 of 4 throws `signature`;
    - `testVersionsHash`;
    - `testRegistryPassesOwnKeyAndRecordedHash`.
  - `DecisionsTest`:
    - `testRaisingWaits7Days`;
    - `testReplacementRestarts`;
    - `testLoweringAtOnce`;
    - `testPausedOnlyLoweringConflictAndBlock`;
    - `testUnknownKeyRefused`;
    - `testOlderSeqDone`;
    - `testSixteenPendingThenLimit`;
    - `testThresholdFromMemberCount`.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS** — `unit.sh lib`.
- [ ] **Step 5: Commit** — `feat(credits): lazy budget, signer-set copy, genesis check and pending decisions`.

---

### Task 8: Contract core, flags, emission, channel checksums, state-budget and bounds frameworks

**Files:**
- Create:
  - `contracts/credits/src/lib/{Core,Chan}.java`, `contracts/credits/src/shared/{Flags,Emit}.java`;
  - `contracts/credits/tests/unit/lib/{CoreTest,ChanTest,SeqWinTest,FlagsTest,EmitTest}.java`, `contracts/credits/tests/unit/common/BudgetSupport.java` (S5);
  - `contracts/credits/tests/perf_bounds.py` (copied from legacy and generalized), `contracts/credits/tests/bounds/{__init__.py,probe.py}`.
- Modify:
  - `contracts/credits/src/lib/Amt.java`: `emittable` is removed (S6);
  - `contracts/credits/tests/unit/lib/AmtTest.java`: its emittable test moves to `EmitTest`;
  - manifest/gen;
  - `.github/workflows/contract.yml`: the `bounds` job (Decision 17).

**Interfaces:**
- **Consumes:** `Budget`, `Copy`, `GenesisData`; from legacy: `Lazy`, `Gate`, `Snapshot`, `Amt.emittable`, the emission code of `CsBook`, and the counters of `Status`.
- **Produces:**
  - **`Core implements Serializable`:**
    - `long lastTime; int state`, with `ST_UNLINKED = 0`, `ST_BOOTSTRAP = 1`, `ST_AWAITING = 2`, `ST_NORMAL = 3`;
    - `long now(long blockTime)`;
    - `GenesisData genesis; Copy copy`.
  - **`Snap implements Serializable`:** `void take(long now, long[] values, Chan[] chans)` once per hour (values, then `count` and `acc` per end); `String text()`.
  - **`Chan implements Serializable`** (Decision 18): `long count; byte[] acc; Chan(String name); void add(String keyText, byte[] recordHash)` (adds `keccak256(channelId ‖ keccak256(keyText) ‖ recordHash)` mod 2^256); `String[] words()` (count, acc); `static String json(String[] names, int[] roles, Chan[] ends)` and `static String text(…)` (Custody) render `getChannels()`, built by hand so that no Custody module requires `Json`.
  - **`SeqWin implements Serializable`** (Decision 18): `long below; long[] mask` (256 bits); `boolean first(long seq)`: true once per `seq` inside the window, false below it or on a repeat; its result feeds `Chan.add` only, never the decision to apply; `String receipt(long seq, boolean appliedNow, boolean appliable)` serves `getCertDone` for a key not `pending`: inside the window and received → `applied` or `received`; below it → `late` (applied when it arrived), `stale` (not appliable), or `none` (still appliable, never received); inside the window and not received → `none`.
  - **`Flags implements Serializable`:**
    - `boolean set(byte[] node32, int reason, boolean on, long now)` takes `seq` from the per-source monotonic counter, only when `on` changes (S1), and also returns the record for the `flags` channel;
    - `String text(byte[] node32, int reason)`;
    - bounded at 2 × 64 entries; entries off for more than 30 days are evicted first.
  - **`Emit`:** `static BigDecimal emittable(BigDecimal owed)`, `static double toDouble(BigDecimal v)`, with the L1 check (the note on JDK 11 `Double.toString` is kept).
  - **`BudgetSupport`:** `serializedSize(Object state) -> int`; `assertBudget(String contract, int bytes, int target)` fails above 1,638,400 B.
  - **`perf_bounds.py`:**
    - CLI: `perf_bounds.py --contract NAME --node --jar NAME=PATH … --jdk --reps 20 [--xint] [--small] --json OUT --trace-dir DIR`.
    - It deploys through `deploy_contract` (race retry) and keeps the `client_timeout=None` wrap.
    - It loads `tests/bounds/<contract>.py`: `build_max(env)`, `calls(env) -> list[Call(label, who, method, args, expect)]` (exact answers and refusal messages), `state_target: int`.
    - It prints the measured state against the synthetic size.
    - Exit 1 on: a call above 1,000 ms; a state above 1,638,400 B; a differing trace step; a call that did not take its path.
    - `-Xint` failures are recorded as notes.

- [ ] **Step 1: Failing tests.**
  - `CoreTest.testTimeNeverGoesBack`.
  - `CoreTest.testSnapshotOncePerHour`: two calls in one hour, and one with an earlier block time, give one snapshot that includes the channel words.
  - `ChanTest.testAccMatchesPython`: equal to `certs.acc`, including a sum that wraps mod 2^256.
  - `ChanTest.testOrderIndependent`: records 3, 1, 2 and 1, 2, 3 give the same `(count, acc)`.
  - `ChanTest.testResendRepairsGap`: an end missing record 2 differs from the source; adding it makes them equal.
  - `ChanTest.testChannelIdSeparates`: the same key and `recordHash` on two channel names give different terms.
  - `ChanTest.testGetterFormats`: the JSON entry `{"channel","role","counter","acc"}` (`acc` `0x` + 64 hex, big-endian) and Custody's `channel|role|counter|acc` line.
  - `SeqWinTest.testFirstOncePerSeq`: a `seq` is first once; a repeat and a `seq` below the window are not; the window slides past 256.
  - `FlagsTest.testSeqOnlyOnChange`.
  - `FlagsTest.testSeqMonotonicAcrossEviction` (S1).
  - `FlagsTest.testBound`.
  - `EmitTest`: moved from `AmtTest`.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS** — `unit.sh lib`.
- [ ] **Step 5: Bounds smoke.** `perf_bounds.py --contract CsUsdcProbe --small …` passes locally on one jar.
- [ ] **Step 6: Commit** — `feat(credits): contract core, channel checksums, flags, emission, budget and bounds frameworks`.

---

### Task 9: Custody port and the size measure

**Files:**
- Create:
  - `contracts/credits/src/custody/{Outer,Withdrawals,Proof,Bonds,Reserve,Life,Gate}.java`;
  - `contracts/credits/src/lib/Roots.java`, as its own file (S6);
  - `contracts/credits/src/shared/{Bind,Pause,VaultView}.java`, with `Pause` one level only (S7);
  - `contracts/credits/tests/unit/custody/{WithdrawalsTest,ProofTest,BondsTest,ReserveTest,LifeTest,StateBudgetTest}.java`;
  - `contracts/credits/tests/unit/lib/{RootsTest,BindTest,PauseTest}.java`.
- Modify: manifest/gen (Custody forbids `Json`), `contracts/credits/README.md` (Custody section).

**Interfaces:**
- **Consumes:** Tasks 6–8. Moved from legacy:

  | Legacy | New module |
  |---|---|
  | buckets and folds of `Withdrawals` | `lib/Roots` (`void add(long id, byte[] leaf)`, `byte[] root(long bucket)`, `byte[] fold(long f)`, the keep rule passed in) |
  | `Withdrawals`, `WRecord` (on `Roots`) | `custody/Withdrawals` |
  | `Proof` | `custody/Proof` |
  | `Bind` with the legacy `Eip712.hashBind`/`hashLeave` (lib `Eip712` now gives only `domainBind`, `digest` and the words) | `shared/Bind`, which holds the two hashes (`creditsContract` as a parameter, N3) |
  | first level of `PauseState` | `shared/Pause` |
  | end-of-life rules of `Life`: only the hard checks of spec 9.5 §5.6.5 (Q2-B); the 1 % base and Custody's own end-of-life decision are not ported | `custody/Life` |
  | bond fields of `Relayer`; bond deposits, `BondPaid` and bond parsing of `CsBook` and `Payable.Cmd` | `custody/Bonds` |
  | `Reserve`, reserve parts of legacy `Registry` and `Gov` | `custody/Reserve` |
  | `Link`, `VaultView` | `shared/VaultView` |

- **Produces:**
  - `gen/CsUsdcCustody.java`, compiling with every method of Tasks 10–12 present. Bodies are moved; new rules may still throw `state: todo`, and new rules are gated by state flags that Tasks 10–12 wire (B3).
  - The size report.

- [ ] **Step 1: Move the unit tests** of the classes above, with references renamed and records built from `Burn` fields. `RootsTest` comes from the legacy fold tests and must be safe under the bucket variant. Check that they fail.
- [ ] **Step 2: Port.**
  - Adapt to `long` units and 32-byte keys; no transient scratch fields; `Amt.sane` on every `BigDecimal` input.
  - Getters render `|` text.
  - Wire `Outer` and the §5.12 `Gate` rows for Custody.
  - Implement `StateBudgetTest.testCustodyWorstCase` over every ported structure: 64 bonds, 2,048 keys, 2,048 `statusSeq`, 511 records, 1,023 roots, 256 folds, 64 deposits, 4 × 16 payouts, a copy of 64 members, 2 × 64 flags, 16 pending decisions, channel ends with the `statuses` `SeqWin`. It stays at or below 400 KB.
- [ ] **Step 3: Run, expect PASS** — `unit.sh custody`, `unit.sh lib`.
- [ ] **Step 4: Size** (Decision 19). Run `build.py CsUsdcCustody --report` and write into the README the measured byte code, the deploy size and the projection (measured + the §5.15 estimates of the `todo` rules + 1 KB for channels).
  - A projection above 90,000 B: warn the controller and continue.
  - Measured byte code above 90,000 B: apply the levers of Decision 19, measure again, and stop for the owner only if it is still above. The Task 6b spike expects Custody at about 103 KB live with Q2-B (about 95 after its known overcounts), so this is likely: report the measured and projected sizes with the lever savings.
  - **Measured deploy above 100,352 B: stop for the owner** (Decision 19); the option there is an eighth contract.
  - Q2 option (B) is adopted: port no end-of-life decision logic of legacy `Life` (the 1 % base `userUsdcAtBlock`, the end-of-life clock, the release of every bond at the final release by Custody's own check). `custody/Life` keeps only the hard checks of spec §5.6.5 and the `bondRelease` hold (Task 12).
- [ ] **Step 5: CI.** Add `custody` to `unit` and `harness`. Push; green.
- [ ] **Step 6: Commit** — `feat(custody): port withdrawals, roots, proofs, bonds, reserve and pause; size measured`.

---

### Task 10: Custody bonds: deposits, binding in any order, locks, releases, `RelayerStatus`, copy and genesis

**Files:**
- Modify: `contracts/credits/src/custody/{Outer,Bonds,Life}.java`, `contracts/credits/src/shared/Bind.java`, `tests/unit/custody/StateBudgetTest.java`, manifest/gen.
- Create: `contracts/credits/tests/harness/custody/{test_bonds.py,test_genesis.py}`, `contracts/credits/tests/harness/matrix/rows_custody.py`, `contracts/credits/tests/unit/custody/KeysTest.java`.

**Interfaces:**
- **Consumes:** Task 9; `Copy`, `Genesis.check`, `Seqs`, `Chan`.
- **Produces** (Custody):
  - **Methods:**
    - `public String payable(BigDecimal amount, byte[] userData)` (`bond` only);
    - `public String bindBond(String nodeWallet, String evmWallet, String evmSigner, String csReturn, long nonce, String walletSig, String signerSig)`;
    - `public String bindUpdate(String nodeWallet, String evmSigner, String csReturn, long nonce, String walletSig, String signerSig)`;
    - `public void lockBond()`;
    - `public String leaveBond(String nodeWallet, long nonce, String walletSig)`;
    - `public void withdrawBondDeposit()`;
    - `public void withdrawBond()`;
    - `public BigDecimal releaseExcessBond(String nodeWallet)`.
  - **Getters:**
    - `getBond(String nodeWallet)`: `nodeWallet|evmWallet|csReturn|bindNonce|bondCs|status|statusSeq|locked|exitNonce|exitAt|removedFromVaultAt|pausesMs|excessReleaseAt|slashId`;
    - `getBondDeposit(String)`;
    - `getKey(String evmSigner)`: `nodeWallet|from|until|lifeIndex`;
    - `bindDigest(…)` and `leaveDigest(…)`, as in legacy;
    - `getState()` lists `unbonded` and `unboundKeys`.
  - **`relay` types:**
    - `Genesis`;
    - `SignerSet`, added on channel `sets` (target end);
    - `RelayerStatus`: majority; the per-wallet `seq` kept in `statusSeq` (at most 2,048) survives compaction (N7); added on channel `statuses` (target end, `SeqWin`) on first receipt, also when superseded or for a wallet with no bond; application is decided by `statusSeq` alone, never by `SeqWin`.
  - **Test constants:** `BOND_INITIAL`, `MIN_BOND`, `BOND_MIN_PAYMENT`, as in legacy Decision 5.

- [ ] **Step 1: Failing tests** (`test_bonds.py`):
  - `test_bond_refused_above_amount`;
  - `test_deposit_table_64_stale_eviction_emits`;
  - `test_bind_bond_both_signatures_exact_deposit`: the bind nonce signs the stored value, then increments;
  - `test_bind_any_order`;
  - `test_keys_per_bond_record_16_new_life_resets` (P1);
  - `test_certificate_never_binds`;
  - `test_csreturn_bridge_address_refused`;
  - `test_withdraw_before_genesis_any_time`;
  - `test_status_seq_survives_compaction`;
  - `test_released_7_days_after_cancelled_or_rejected`;
  - `test_rejected_emitted_after_30_days`;
  - `test_valve_180_days_never_member`;
  - `test_never_in_set_leaves_by_time_rule`;
  - `test_leave_bond_highest_nonce_seen` (M5);
  - `test_withdraw_bond_rules`;
  - `test_slashed_status_without_custody_slash_releases_as_exiting` (H5);
  - `test_inactive_keeps_bond`;
  - `test_old_newest_status_applied_below_seqwin`: 300 statuses of other wallets, then a wallet's `Exiting` with a `seq` 300 behind → applied (bond released per §5.6.3), not counted, `getCertDone` `late`; a superseded status below the window answers `stale`; an unreceived status below the window whose `seq` is above its wallet's last applied answers `none`;
  - `test_channels_sets_and_statuses_acc`: `getChannels` equals `certs.acc` of the received certificates; `certs.check_channel` (a)–(c), with a superseded status counted once.

  `test_genesis.py`:
  - `test_genesis_requires_every_set0_bond_with_set0_key`;
  - `test_genesis_locks_only_set0`;
  - `test_lock_bond_after_genesis`;
  - `test_stranger_genesis_needs_own_bonds`.

  `rows_custody.py`: rows `Genesis`, `SignerSet` and `RelayerStatus`, each declaring its checks.

  Extend `testCustodyWorstCase` for every structure this task adds.
- [ ] **Step 2: Run, expect FAIL.**
- [ ] **Step 3: Implement** §5.6.3 items 1–6 and §5.14 step 6 (Custody).
- [ ] **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size** (Decision 19).
- [ ] **Step 6: CI** green on both jars.
- [ ] **Step 7: Commit** — `feat(custody): bonds bound in any order, locks, releases, RelayerStatus and genesis`.

---

### Task 11: Custody records and proofs: `Burn`, `proveFalseSignature`, `slashUnbound`, `bond` and `reserve` decisions, appeal

**Files:**
- Modify: `contracts/credits/src/custody/{Outer,Withdrawals,Proof,Reserve}.java`, `tests/unit/custody/StateBudgetTest.java`, manifest/gen, `matrix/rows_custody.py`.
- Create: `contracts/credits/tests/harness/custody/{test_records.py,test_proofs.py,test_reserve.py}`.

**Interfaces:**
- **Consumes:** Task 10; `Roots`, `Decisions`, `Chan`.
- **Produces** (Custody):
  - **`relay` types:**
    - `Burn`: majority, strict `withdrawalId = nextWithdrawalId`; added on channel `burns` (target end);
    - `Decision` kinds `bond` (two thirds, at once) and `reserve` (two thirds, 7 days) (S2); added on `decisions.custody` (target end).
  - **Methods:**
    - `public long proveFalseSignature(long id, int kind, String to, BigDecimal amount, String creditsTo, String fallback, String sigHex, String merklePath)`;
    - `public long slashUnbound(String nodeWallet)`;
    - `public void appeal(String evidenceHash)`;
    - `public BigDecimal payReserve(long proposalId, int index)`.
  - **Slashes channel:** every slash record is added at the source of channel `slashes`.
  - **Getters:**
    - `getWithdrawal(long id)`: `id|kind|from|to|creditsTo|fallback|amount|time|hash`;
    - `getWithdrawalsFrom(long id, int n)`;
    - `getWithdrawalRoot(long bucket)`, `getWithdrawalFoldRoot(long fold)`;
    - `getNextWithdrawalId()`;
    - `claimHash(long id, int kind, String to, BigDecimal amount, String creditsTo, String fallback)`;
    - `getSlash(long slashId)`: the `Slashed` fields in catalogue order, plus `appealAt|reserveLeft`;
    - `getReserve()`: `total|pooled|payouts`.

- [ ] **Step 1: Failing tests.**

  `test_records.py`:
  - `test_burn_majority_strict`: at N = 14, 7 signatures throw `signature` and 8 apply;
  - `test_record_hash_equals_vault_claim`;
  - `test_compaction_buckets_folds_and_limit` (variant `WITHDRAWAL_BUCKET=4L`);
  - `test_record_hash_recomputed_net_le_0_refused`;
  - `test_burns_channel_target_acc`.

  `test_proofs.py`:
  - `test_false_cases`: kept record, bucket path, fold path; kind 1 included; `proofDepth` 200 s;
  - `test_honest_signature_not_provable`;
  - `test_prover_not_node_nor_csreturn`;
  - `test_slash_stops_every_key_at_once_copy_still_applies` (M7);
  - `test_key_bound_only_by_set_not_slashable_framing_slashes_nobody`;
  - `test_slash_unbound_after_7_days`;
  - `test_slash_unbound_refused_while_signer_keys_full` (P1);
  - `test_slash_unbound_not_when_bound_in_time`;
  - `test_double_rotation_neither_bound_set_chain_moves` (N5);
  - `test_slash_getter_matches_slashed_cert`;
  - `test_slashes_channel_source_acc`.

  `test_reserve.py`:
  - `test_reserve_two_thirds_7_days_any_order`;
  - `test_return_needs_appeal_within_30_days`;
  - `test_reserve_list_16_and_17`;
  - `test_payouts_only_list_bound_by_hash`;
  - `test_pool_reimburse_after_compaction`;
  - `test_bond_decision_two_thirds_at_once_lowering_releases_excess`.

  Rows: `Burn`, `Decision(reserve)`, `Decision(bond)`. Extend the worst case.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** §5.6.2 and §5.6.4, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size** (Decision 19).
- [ ] **Step 6: CI.**
- [ ] **Step 7: Commit** — `feat(custody): records from Burn, proofs, slashUnbound, bond and reserve decisions`.

---

### Task 12: Custody pause, vault view, `param` and `block`, end of life by `bondRelease` (Q2-B); the moved pause/block tests; Custody bounds

**Files:**
- Modify: `contracts/credits/src/custody/{Outer,Life,Gate}.java`, `contracts/credits/src/shared/{Pause,VaultView}.java`, `tests/unit/custody/StateBudgetTest.java`, manifest/gen, `matrix/rows_custody.py`.
- Create: `contracts/credits/tests/harness/custody/{test_pause.py,test_life.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/custody.py`.

**Interfaces:**
- **Consumes:** Tasks 9–11; `Flags` (reason 16).
- **Produces** (Custody):
  - **Methods:** `public String pause(String reason)`, `public String approveUnpause(long nonce, boolean unfounded)`.
  - **Getters:**
    - `@Getter getPause()`: `by` and `second` are `-1` when there is none;
    - `@Getter getFlag(String nodeWallet, int reason)`; flags added on `flags.custody` (source end);
    - `getVaultView()`.
  - **`relay` types:**
    - `VaultView` (`T`);
    - `Decision` `param`: `creditsConfirmations` only; `param bondAmount` throws `state` (S2);
    - `Decision` `block`: at once, also while paused;
    - `Decision` `bondRelease` (kind 14, Q2-B, spec 9.5 §5.4 and §5.6.5): majority; risk-raising, applied 7 days after arrival and waiting while paused; key a node wallet (early release) or `final`. At arrival and again at application, Custody checks only its hard conditions: blocked; for a node wallet, `now ≥ blockedAt + 365 days`, not in the copy, vault view `signerNonce ≥ exitNonce`, `now ≥ removedFromVaultAt + 30 days`, bond bound and not slashed; for `final`, `now ≥ blockedAt + 730 days` or a held vault view of an hour after `blockedAt` with `userUsdc` = 0. A failure at arrival throws `state` (not recorded, relayable again); at application the decision is skipped. No 1 % base is kept.
  - **State:** `releases` (the node wallets released early and the `final` flag; 64 + 1). `blocked`, `blockedAt` stay; `userUsdcAtBlock` is not ported.

- [ ] **Step 1: Failing tests.**

  `test_pause.py`:
  - `test_pause_stops_bond_bind_releases_pay_reserve`;
  - `test_once_per_7_days_and_30_after_unfounded`;
  - `test_unfounded_flag_source`;
  - `test_pauses_ms_extend_release`.

  Tests moved here from Tasks 10 and 11 (B3):
  - `test_bond_refused_paused_blocked`;
  - `test_rejected_emitted_not_while_paused`;
  - `test_burn_applies_while_paused_and_blocked`;
  - `test_proofs_open_paused_blocked`.

  `test_life.py`:
  - `test_vault_view_hour_boundary`;
  - `test_param_credits_confirmations_proof_depth`;
  - `test_param_bond_amount_refused`;
  - `test_block_at_once_bond_and_releases_follow_end_of_life`;
  - `test_no_release_without_bond_release_even_after_730_days`: a member at the block keeps its bond until a `bondRelease` applies;
  - `test_bond_release_majority_7_days_waits_while_paused`;
  - `test_bond_release_early_hard_checks`: refused `state` before 365 days, while in the copy, before the vault view shows the set applied, before `removedFromVaultAt + 30 days`; applied once they hold, whatever `userUsdc` (the 1 % rule is the voters' check);
  - `test_bond_release_final_730_or_empty_view`: refused before 730 days without a post-block view with `userUsdc` = 0; applied with either;
  - `test_zero_path_needs_post_block_view`;
  - `test_final_release_last_two_members` (§3.3 item 22; ruling: accepted residual);
  - `test_bond_release_refused_relayed_again_later`;
  - `test_bond_release_skipped_when_slashed_meanwhile`;
  - `test_bond_release_non_member_at_block_keeps_normal_rules`;
  - `test_end_of_life_on_every_bond_out_path`: `withdrawBond`, `releaseExcessBond` and the lazy release all need the applied `bondRelease`.

  `test_state_matrix.py`: every state column of §5.12 for Custody.

  Rows (S12): `VaultView`, `Decision(block)`, `Decision(param)`, `Decision(bondRelease)`.

  Extend the worst case (`releases` at 64 + 1).
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder** `tests/bounds/custody.py`.
  - It fills every bounded structure: keys, `statusSeq`, the copy, flags, pending decisions, channels. Roots use the `WITHDRAWAL_BUCKET=4L` variant.
  - Timed calls: `relay SignerSet` with **43 and 64** signatures at N = 64 (S13); `Burn` with 33 and 64; `proveFalseSignature` with a fold path; `withdrawBond`; `payReserve`; every getter.
  - Dispatch `bounds: CsUsdcCustody`. Expected: PASS, with the 1 s gate at 64 signatures. Record the medians and the measured against the synthetic size in the README. Note there that a single pause does not expire, and the case of fewer than 2 members during a pause.
- [ ] **Step 6: Size** (Decision 19).
- [ ] **Step 7: Commit** — `feat(custody): pause, vault view, param and block, end of life by bondRelease; bounds`.

---

### Task 13: Token port: ledger, holder policy, genesis and vault view

**Files:**
- Create:
  - `contracts/credits/src/token/{Outer,Ledger,TokenParams,Gate}.java`;
  - `contracts/credits/tests/unit/token/{LedgerTest,TokenParamsTest,StateBudgetTest}.java`;
  - `contracts/credits/tests/harness/token/{test_token.py,test_genesis.py}`, `contracts/credits/tests/harness/matrix/rows_token.py`.
- Modify: manifest/gen.

**Interfaces:**
- **Consumes:**
  - from legacy: `Ledger` (D24 packing), the Token keys of `Params`, the cap rules of `LinkPayload`;
  - `shared/VaultView`, `shared/Pause` (flag only, B3);
  - Tasks 6–8.
- **Produces** (Token):
  - **Token-standard methods:**
    - `@Getter`: `getName()`, `getSymbol()`, `getDecimal()`, `totalSupply()`, `balanceOf(String)`, `allowance(String, String)`;
    - `boolean transfer(String to, BigDecimal amount)`, `boolean transferFrom(String from, String to, BigDecimal amount)`, `void approve(String spender, BigDecimal amount)`;
    - `boolean burn(BigDecimal)` throws `use burnForEvm`; `boolean setFrozen(boolean)` throws `state`; `void register()` does nothing; `String payable(BigDecimal, byte[])` throws `state`.
  - **`relay` types:** `Genesis`; `SignerSet` (on `sets`, target end); `VaultView`. `relay("Mint", …)` throws `state` (N15).
  - **`Ledger`:**
    - `long balance(byte[] key)`, `void transfer(...)`;
    - `void mint(byte[] to, long units)` and `void settle(byte[] to, long units)`, both exempt from the holder rule;
    - `void toExchange(byte[] from, long units)`, `void fromExchange(byte[] to, long units)`;
    - `static final byte[] EXCHANGE = new byte[32]`;
    - `MAX_HOLDERS` starts at 20,000.

- [ ] **Step 1: Failing tests.**
  - `LedgerTest`: moved from legacy, plus `testExchangeKeyNeverAnArgument` and `testMintBeyondMaxHolders`.
  - `test_token.py`:
    - the legacy token tests;
    - `test_transfer_to_bridge_contract_refused`;
    - `test_new_holder_needs_1_csusdc`;
    - `test_rest_below_001_to_dust`;
    - `test_transfer_from_rest_rule_and_from_eq_to`;
    - `test_allowances_512_20_owner_with_balance`;
    - `test_payable_throws_returns_cs`.
  - `test_genesis.py`:
    - `test_cap_rules`;
    - `test_wrong_set0_hash_refused` (H6);
    - `test_takes_cap_and_t0_until_first_vault_view`.
  - Rows: `Genesis`, `SignerSet`, `VaultView`, and `Mint` declared as relayed through `mint` (N15).
  - `StateBudgetTest.testTokenWorstCase`: holders, allowances, the copy, channels. Later Token tasks extend it.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** §5.5.1, §5.5.2 (ledger and holder policy) and §5.14 step 6 (Token), then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size** (Decision 19).
- [ ] **Step 6: CI:** add `token` to `unit` and `harness`.
- [ ] **Step 7: Commit** — `feat(token): ledger, holder policy, genesis and vault view`.

---

### Task 14: Mints by certificate, `reportMintSigs`, orphan flag and participation source

**Files:**
- Create: `contracts/credits/src/token/{Mints,Credits}.java`, `contracts/credits/tests/unit/token/MintsTest.java`, `contracts/credits/tests/harness/token/test_mint.py`.
- Modify: `contracts/credits/src/token/Outer.java`, `StateBudgetTest`, manifest/gen, `matrix/rows_token.py`.

**Interfaces:**
- **Consumes:**
  - from legacy: `Mints`, `MintData`, `MintResult`, and the orphan counting of `Status`;
  - `Flags`, `Chan`.
- **Produces** (Token):
  - **Methods:**
    - `public String mint(long depositId, String to, BigDecimal amount, BigDecimal maxCsPrice, String evmTxHash, String sigs)`. Applied mints are added on `mints` (target end) when applied.
    - `public String reportMintSigs(long depositId, String to, BigDecimal amount, BigDecimal maxCsPrice, String evmTxHash, String sigs)`. It returns `ok <joined> <orphans>` or `mismatch`; the mismatch sets the mismatch flag that Task 18 turns into the full pause.
  - **Getters:**
    - `getMint(long id)`: `{"id","status","hash","mask","time","other","otherMask"}`;
    - `getMintedBelow()`;
    - `getFlag(String nodeWallet, int reason)` (8), added on `flags.token`;
    - `getParticipation(long epoch)`, added on `participation.token` when the epoch ends.
  - **`Credits`:** `open(int kind, byte[] wallet, long units, long price, long now) -> long creditId`; `openCount()`.

- [ ] **Step 1: Failing tests** (`test_mint.py`):
  - `test_mint_window`;
  - `test_mint_once_done`;
  - `test_mint_needs_t_members`;
  - `test_fee_and_conversion_budget`;
  - `test_conversion_skipped_to_genesis_address` (N8);
  - `test_conversion_skipped_at_1024_open_mint_applies` (N1);
  - `test_report_mint_sigs_participation_10_minutes`;
  - `test_orphans_and_mismatch_at_t_flag_once`: a second other hash marks orphans and raises no second mismatch;
  - `test_orphan_flag_more_than_3_in_7_days`;
  - `test_participation_payload_exact`;
  - `test_mints_channel_order_independent`: deposits 2, 0, 1 minted give `certs.acc` of 0, 1, 2; `certs.check_channel` (a)–(b).

  Extend the worst case (256 mint records, open credits).
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** §5.5.3, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size.**
- [ ] **Step 6: Commit** — `feat(token): mints by certificate, mint reports, orphans and participation`.

---

### Task 15: Burn requests and their source root

**Files:**
- Create: `contracts/credits/src/token/Burns.java`, `contracts/credits/tests/unit/token/BurnsTest.java`, `contracts/credits/tests/harness/token/test_burn.py`.
- Modify: `contracts/credits/src/token/Outer.java`, `StateBudgetTest`, manifest/gen (`Roots` added to Token).

**Interfaces:**
- **Consumes:** `lib/Roots` (Task 9), `Chan`; the checks of the legacy `burnForEvm`.
- **Produces** (Token):
  - **Method:** `public long burnForEvm(BigDecimal amount, String evmAddress)`. Every burn request is added at the source of `burns`.
  - **Getters:**
    - `getBurn(long id)`: the `Burn` fields plus `time`;
    - `getBurnsFrom(long id, int n)`;
    - `getBurnRoot(long bucket)`, `getBurnFoldRoot(long fold)`;
    - `getNextWithdrawalId()`.
  - `migrate` comes in Task 17, with `migration` (B3).

- [ ] **Step 1: Failing tests** (`test_burn.py`):
  - `test_burn_rules`;
  - `test_burn_hash_by_contract_initiator_validated_first`;
  - `test_512_burns_one_block_all_accepted` (N2);
  - `test_burn_root_leaf_is_hash_struct_burn`;
  - `test_fold_after_1024_roots` (bucket variant);
  - `test_burns_channel_source_acc`.

  `BurnsTest.testRootComputedAtLastIdOfBucket`. Extend the worst case (512 burns in full, roots, folds).
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** §5.5.4 (`burnForEvm`) and the C1 rules with Decision 8, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size**: Token, plus every contract whose `gen/` changed (Decision 19).
- [ ] **Step 6: Commit** — `feat(token): burn requests and their source roots`.

---

### Task 16: `toExchange`, credit records and buyback slices (R1)

**Files:**
- Create: `contracts/credits/src/token/Slices.java`, `contracts/credits/tests/unit/token/{CreditsTest,SlicesTest}.java`, `contracts/credits/tests/harness/token/test_to_exchange.py`.
- Modify: `contracts/credits/src/token/{Credits,Outer}.java`, `StateBudgetTest`, manifest/gen.

**Interfaces:**
- **Consumes:** Tasks 14–15; the epoch and slot logic of the legacy `Rewards`; `Chan`.
- **Produces** (Token):
  - **Method:** `public long toExchange(BigDecimal amount, BigDecimal maxPrice)`. Every credit record (kinds 0, 1, 2) is added at the source of `credits`.
  - **Getters:**
    - `getCredit(long id)`: the `ExchangeCredit` fields plus `time` and `residual`;
    - `getCreditsFrom(long id, int n)`;
    - `getCreditRoot(long bucket)`, `getCreditFoldRoot(long fold)`;
    - `getOpenCredits()`: `{"open","reservedFree","perWallet"}`;
    - `getEpoch()`: `{"epoch","slot","sliceBudget","fund"}`.
  - **`Credits`:** `long residual(long id)`, `boolean open(long id)`, `void settle(long id, long units)`.

- [ ] **Step 1: Failing tests** (`test_to_exchange.py`):
  - `test_amount_bounds`;
  - `test_fee_whole_amount_min_005`;
  - `test_per_wallet_8_open`;
  - `test_last_256_reserved`;
  - `test_credit_root_as_created` (R3);
  - `test_slice_once_per_hour_same_and_regressing_time`;
  - `test_slice_budget_fund_div_168_at_roll`;
  - `test_skipped_slots_not_caught_up`;
  - `test_fees_wait_next_roll`;
  - `test_slice_skipped_when_table_full`;
  - `test_credits_channel_source_acc`.

  `CreditsTest.testResidualAndSettle`. Extend the worst case: 1,024 open credits plus 512 kept, roots, folds (N11).
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** with Decision 11, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size.**
- [ ] **Step 6: Commit** — `feat(token): toExchange with per-wallet and reserved limits, credit records, buyback slices`.

---

### Task 17: `ExchangeDebits`, shortfalls, Token decisions, block and migration

**Files:**
- Create: `contracts/credits/src/token/Debits.java`, `contracts/credits/tests/unit/token/DebitsTest.java`, `contracts/credits/tests/harness/token/{test_debits.py,test_decisions.py,test_block.py}`.
- Modify: `contracts/credits/src/token/{Outer,TokenParams,Burns}.java`, `StateBudgetTest`, manifest/gen, `matrix/rows_token.py`.

**Interfaces:**
- **Consumes:** `Credits`, `Ledger`, `Decisions`, `Chan`; the legacy `Params` validation (test variants and initial values accepted) and the conflict resolution.
- **Produces** (Token):
  - **`relay ExchangeDebits`:** `T`, strict `fromId = nextDebitId`, at most 64 ids, payload amounts with 6 decimals (N7). Each debit, void ones included, is added on `debits` (target end).
  - **`relay Decision`:** added on `decisions.token`. Kinds:
    - `param`: `bridgeFee`, `minWithdrawal` (two thirds), `conversionRate`, `conversionMin`, `conversionMax`, `swapFee`; a no-op change counts as lowering;
    - `minDeposit`;
    - `conflict`;
    - `migration`;
    - `block`;
    - `voidShortfall`.
  - **Method:** `public long migrate(BigDecimal amount, String newCreditsAddress, String fallbackEvmAddress)`. Its burn requests are added on `burns`.
  - **Getters:**
    - `getShortfalls()`: `[{"id","debitId","wallet","units"}]`;
    - `getDebits()`: `{"next","void","paid"}`;
    - `getState().blocked` and `blockDepositLimit`, kept consistent.

- [ ] **Step 1: Failing tests.**

  `test_debits.py`:
  - `test_strict_from_id`;
  - `test_debits_range_64_and_65`;
  - `test_paid_up_to_residual_credit_settles`;
  - `test_void_debits_counted_no_shortfall` (P3);
  - `test_real_rest_paid_after_false_credit`;
  - `test_kind2_to_fund`;
  - `test_settle_exempt_from_holder_rule`;
  - `test_i23_exchange_equals_open_residuals`;
  - `test_debits_channel_target_acc_void_too`.

  `DebitsTest.testShortfallOnlyOnInjectedBug`.

  `test_decisions.py`:
  - `test_hard_caps_refused_cap`;
  - `test_raising_param_waits_7_days_lowering_at_once`;
  - `test_min_withdrawal_needs_two_thirds`;
  - `test_conflict_ends_mint_mismatch`;
  - `test_void_shortfall_two_thirds_7_days_named_ids_only`;
  - `test_forged_decision_still_capped_and_delayed` (§3.3 item 19).

  `test_block.py`, tests moved here from Tasks 14–16 (B3):
  - `test_mint_while_blocked_ids_below_limit_no_fee_no_conversion`;
  - `test_burn_fee_none_while_blocked`;
  - `test_to_exchange_refused_blocked`;
  - `test_slices_continue_while_blocked`;
  - `test_block_deposit_limit_from_first_withdraw_only_view`;
  - `test_migrate_rules`: only while blocked with a target, 7 days after arrival, no fee, kind 1, `to` = the new vault;
  - `test_migrate_new_address_bridge_refused`.

  Rows: `ExchangeDebits`, and `Decision` for each Token kind. Extend the worst case (256 shortfalls, 16 pending).
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size.**
- [ ] **Step 6: Commit** — `feat(token): debits bound to credits, shortfalls, decisions, block and migration`.

---

### Task 18: Token pause with the full level; Token bounds and holder cap

**Files:**
- Create:
  - `contracts/credits/src/token/PauseFull.java` (S7);
  - `contracts/credits/tests/harness/token/{test_pause.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/token.py`.
- Modify: `contracts/credits/src/token/{Outer,Gate}.java`, `StateBudgetTest`, manifest/gen.

**Interfaces:**
- **Consumes:** Tasks 13–17, `shared/Pause`; the legacy tests of Task 14.
- **Produces** (Token):
  - **Methods:** `public String pause(String reason)`, `public String approveUnpause(long nonce, boolean unfounded)`.
  - **Getters:** `getPause()` (`-1` for none); `getFlag(node, 16)`, added on `flags.token`.
  - **Final `MAX_HOLDERS`.**
  - Pause episodes are keyed by node wallet.

- [ ] **Step 1: Failing tests.**

  `test_pause.py` (legacy pause tests):
  - `test_single_pause_stops_mints_to_exchange_migrate_large_burns`;
  - `test_full_pause_second_distinct_pauser_72h_renewable_by_third`;
  - `test_mint_mismatch_full_pause_never_expires_until_conflict`;
  - `test_u_to_lift_unfounded_flag_30_days`.

  Tests moved here (B3):
  - `test_orphans_and_mismatch_at_t_full_pause_once`;
  - `test_small_burn_open_while_paused_closed_full_pause` (§3.3 item 27);
  - `test_to_exchange_refused_paused`;
  - `test_no_slice_while_paused`;
  - `test_debits_refused_in_full_pause_applied_in_single_pause`.

  `test_state_matrix.py`: Token, every column.

  `StateBudgetTest.testTokenWorstCase`, complete:
  - `MAX_HOLDERS` holders, 512 allowances, 256 mint records;
  - 1,024 open credits plus 512 kept;
  - 512 burns, roots and folds;
  - 256 shortfalls, 16 pending decisions;
  - the copy, flags, participation per member, channel ends.

  Set `MAX_HOLDERS` to the largest multiple of 500 that keeps the state at or below 1.2 MB (Q4).
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder** `tests/bounds/token.py`.
  - It fills every structure except shortfalls, which the Java test covers.
  - Timed: `mint` with a conversion; `relay ExchangeDebits` of 64 debits; `toExchange`; `burnForEvm`; a transfer to a new holder at the cap; `relay SignerSet` with 43 and 64 signatures.
  - Dispatch. Expected: PASS. Record in the README.
- [ ] **Step 6: Size:** Token, plus every contract whose `gen/` changed.
- [ ] **Step 7: Commit** — `feat(token): two-level pause; bounds and holder cap`.

---

### Task 19: Exchange port: asks, band and claims (R4)

**Files:**
- Create:
  - `contracts/credits/src/exchange/{Outer,Book,Band,Claims,ExParams,Gate}.java`;
  - `contracts/credits/tests/unit/exchange/{BookTest,BandTest,ClaimsTest,StateBudgetTest}.java`;
  - `contracts/credits/tests/harness/exchange/{test_asks.py,test_claims.py,test_genesis.py}`, `contracts/credits/tests/harness/matrix/rows_exchange.py`.
- Modify: manifest/gen.

**Interfaces:**
- **Consumes:** from legacy:
  - `Book`, `Order`, `Fill`, `TakeResult`, `Book.Placed`, asks only;
  - `Band`;
  - `CsBook`, without return addresses;
  - the `ask|<price>` grammar of `Payable.Cmd`.

  Also `shared/Emit`.
- **Produces** (Exchange):
  - **Methods:**
    - `public String payable(BigDecimal amount, byte[] userData)`;
    - `public void cancelAsk(long id)`;
    - `public void deliverCs(String wallet)` (anyone may call it);
    - `public void claimCs()`.
  - **Getters:**
    - `getAsks(int count)`, `getAsk(long id)`, `getMarket()`;
    - `getCsClaimable(String wallet)`;
    - `getClaims(int from, int count)`: `[{"wallet","cs","untouchedSince"}]`.
  - **`relay` types:** `Genesis`; `SignerSet`, on `sets` (target end).
  - **`Claims`:** `boolean credit(byte[] wallet, BigDecimal cs, long now, boolean exempt)`; `CLAIM_EVICT_MS = 180 days`. The neutral-day rule is gated by the block flag that Task 21 wires (B3).

- [ ] **Step 1: Failing tests.**

  Legacy book and band tests for asks, plus `test_asks.py`:
  - `test_ask_rules`;
  - `test_cancel_every_state`;
  - `test_small_returns_emitted_or_dust`;
  - `test_payable_other_text_throws`;
  - `test_band_roll_once_at_utc_midnight`;
  - `test_band_ceiling_at_least_ref_plus_tick_clamped`;
  - `test_claim_slot_check_hoisted`.

  `test_claims.py`:
  - `test_deliver_to_claim_wallet`;
  - `test_untouched_definition`;
  - `test_evict_only_180_days_untouched_when_full`: at 179 days it throws `limit`, at 180 the claim is evicted;
  - `test_dust_joins_next_pot`;
  - `test_claim_at_least_0001_never_dropped`;
  - `test_claims_credited_at_scale_6`.

  Rows: `Genesis`, `SignerSet`. `StateBudgetTest.testExchangeWorstCase`: asks, records, claims, the copy, channels.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** §5.7.3 with R4, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size.**
- [ ] **Step 6: CI.**
- [ ] **Step 7: Commit** — `feat(exchange): asks, band and claims with untouched eviction`.

---

### Task 20: `ExchangeCredit`, debit records and credit caps

**Files:**
- Create: `contracts/credits/src/exchange/{XCredits,XDebits}.java`, `contracts/credits/tests/unit/exchange/{XCreditsTest,XDebitsTest}.java`, `contracts/credits/tests/harness/exchange/test_credits.py`.
- Modify: `contracts/credits/src/exchange/Outer.java`, `StateBudgetTest`, manifest/gen (adds `Roots`), `matrix/rows_exchange.py`.

**Interfaces:**
- **Consumes:** `Book` (closed-form fills, F9), `Band.floor/ceil`, `Claims`, `Roots`, `Done`, `Chan`.
- **Produces** (Exchange):
  - **`relay ExchangeCredit`:** majority, window 256. Added on `credits` (target end) on first receipt.
  - **Debit records:** added at the source of `debits`.
  - **Getters:**
    - `getDebit(long id)`: `{"id","creditId","kind","wallet","units","time"}`;
    - `getDebitsFrom(long id, int n)`;
    - `getDebitRoot(long bucket)`, `getDebitFoldRoot(long fold)`;
    - `getNextDebitId()`;
    - `getCreditApplied(long creditId)`: `{"applied","spent","debits":[from,to]}`;
    - `getCreditWindow()`: `{"applied24h","room"}`.

- [ ] **Step 1: Failing tests** (`test_credits.py`):
  - `test_kind0_buy_up_to_price_50_fills_cs_to_claim`;
  - `test_kind1_conversion_pays_swap_fee_debit_kind2`;
  - `test_kind2_slice_no_fee_25_fills_to_pot`: the slice's taker is the zero wallet;
  - `test_debits_name_credit_and_sum_to_amount`;
  - `test_per_credit_caps_buy_nothing`;
  - `test_window_200000_applied_volume_rest_returned`;
  - `test_no_claim_slot_buys_nothing`;
  - `test_new_claim_needs_1_cs_for_buys`;
  - `test_credit_once_window_256`;
  - `test_debit_records_512_roots_folds`;
  - `test_false_credit_bounded_by_caps`;
  - `test_credits_channel_target_order_independent`;
  - `test_debits_channel_source_acc`.

  Row: `ExchangeCredit`. Extend the worst case: 512 debits and roots, 256 pending window hashes.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** §5.7.2, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size.**
- [ ] **Step 6: Commit** — `feat(exchange): credits with caps, debit records bound to credits`.

---

### Task 21: Pots, `Payout`, Exchange decisions and block; Exchange bounds

**Files:**
- Create: `contracts/credits/src/exchange/Pots.java`, `contracts/credits/tests/unit/exchange/PotsTest.java`, `contracts/credits/tests/harness/exchange/{test_payout.py,test_decisions.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/exchange.py`.
- Modify: `contracts/credits/src/exchange/{Outer,ExParams}.java`, `StateBudgetTest`, manifest/gen, `matrix/rows_exchange.py`.

**Interfaces:**
- **Consumes:** the pot and part payment of the legacy `Rewards` (a part is never redistributed; an entry with no slot stays pending); `Decisions`, `Chan`.
- **Produces** (Exchange):
  - **`relay Payout`:** `T`; it answers `pending` until every entry of the part is paid. Added on `payouts` (target end) when the part is first accepted.
  - **`relay Decision`:** added on `decisions.exchange`. Kinds:
    - `param`: `swapFee`, `bandDown`, `bandUp`, `bandMinTrade`, `bandIdleDays`, `conversionMax`;
    - `price`: a raise does not move an open band until the next roll (the legacy T13 question, decided here);
    - `block`.
  - **Getters:** `getPot(long epoch)`: `{"epoch","pot","paid","parts","closed"}`; `getEpoch()`.

- [ ] **Step 1: Failing tests.**

  `test_payout.py`:
  - `test_credit_floor6_pot_ppb`;
  - `test_sum_parts_at_most_1e9`;
  - `test_entry_without_slot_pending_retried`;
  - `test_payout_part_64_and_65_wallets`;
  - `test_epoch_closed_after_4_joins_next_done`;
  - `test_rounding_and_dust_to_next_pot`;
  - `test_slices_while_blocked_still_pot`;
  - `test_payouts_channel_target_acc`.

  `test_decisions.py`:
  - `test_band_caps`;
  - `test_price_lower_now_raise_7_days_x2_once_per_7_days`;
  - `test_swap_fee_param`.

  Moved here (B3):
  - `test_neutral_day_only_while_blocked`;
  - `test_blocked_buys_nothing`;
  - `test_ask_refused_blocked`.

  `test_state_matrix.py`: every column for Exchange.

  Rows: `Payout`, and `Decision` (each kind). Extend the worst case: 4 epochs of parts, pending entries, 16 pending decisions.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** §5.7.4, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder.**
  - Timed: `relay ExchangeCredit` filling 50 asks at 0.000001; a slice of 25 fills; `relay Payout` of 64 wallets; `deliverCs` with an eviction; `relay SignerSet` with 43 and 64 signatures.
  - Dispatch. Expected: PASS.
- [ ] **Step 6: Size.**
- [ ] **Step 7: Commit** — `feat(exchange): pots and payouts, decisions and block; bounds`.

---

### Task 22: Registry port: records, the `Bind` of every key, signer sets, status counter

**Files:**
- Create:
  - `contracts/credits/src/registry/{Outer,Registry,Sets,Versions,Gate}.java`;
  - `contracts/credits/tests/unit/registry/{RegistryTest,SetsTest,StateBudgetTest}.java`;
  - `contracts/credits/tests/harness/registry/test_registry.py`.
- Modify: manifest/gen.

**Interfaces:**
- **Consumes:**
  - from legacy: `Registry`, `Relayer`, `SetRec`, `SignerSetRecord`, `SignerUse`, `Status`; the bond, digest, pause and vote data are removed;
  - `shared/Bind`, with Registry's own address as `creditsContract` (N3);
  - `Chan`.
- **Produces** (Registry):
  - **Methods:**
    - `public long applyRelayer(String evmWallet, String evmSigner, String csReturn, String signatureUrl, String nodeApi, String version, String walletSig, String signerSig)`;
    - `public void cancelApplication()`;
    - `public void setSignatureUrl(String url)`;
    - `public void setRelayerReturn(String csReturn, String walletSig)`;
    - `public void rotateSigner(String evmSigner, String walletSig, String signerSig)`;
    - `public void leave(String walletSig)`.
  - **Getters (legacy names):** `getRelayers()`, `getRelayer(long id)` (with the legacy keys that remain; `inactiveSince` is required: the time in ms since the relayer became `Inactive`, 0 when it is not, needed by the relayer CLI), `getSignerSet(long nonce)`, `getApplyNonce(String nodeWallet)`, `getVersions()`. New:
    - `getBind(long id, int keyIndex)`: `{"nodeWallet","evmWallet","evmSigner","csReturn","nonce","walletSig","signerSig"}`;
    - `getRelayerStatus(String nodeWallet)`: the `RelayerStatus` fields in catalogue order.
  - **Channels:** every recorded set from nonce 1 is added at the source of `sets`, and every status change at the source of `statuses`.

- [ ] **Step 1: Failing tests** (legacy registry tests moved, plus `test_registry.py`):
  - `test_apply_no_bond_check_both_signatures`;
  - `test_apply_csreturn_bridge_address_refused`;
  - `test_bind_of_every_key_kept`;
  - `test_status_counter_global_on_every_change`;
  - `test_rotate_refused_while_applied_or_no_new_set`;
  - `test_leave_rules`;
  - `test_64_records_evicts_oldest_rejected_7_days`;
  - `test_set_recorded_on_membership_change_only_one_per_call`;
  - `test_sets_and_statuses_channel_source_acc`.
  - `test_get_relayer_inactive_since`: 0 while `Active`; the block time of the change once `Inactive`; 0 again when `Active` (completed by the status rules of Task 24).

  `StateBudgetTest.testRegistryWorstCase`: 64 records × 16 `Bind`s, 2,048 of history, nonce floors, 64 sets plus 256 hashes, flags and `seq`s, channel ends with the four `flags` `SeqWin`s. It stays at or below 550 KB.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** §5.8, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size** (Decision 19); the projection includes `inactiveSince` and the channel getter.
- [ ] **Step 6: CI.**
- [ ] **Step 7: Commit** — `feat(registry): relayer records with every Bind, sets and status counter`.

---

### Task 23: Bootstrap by certificate, genesis, `activate` and `post`

**Files:**
- Create: `contracts/credits/src/registry/Boot.java`, `contracts/credits/tests/unit/registry/BootTest.java`, `contracts/credits/tests/harness/registry/{test_bootstrap.py,test_activate.py}`, `contracts/credits/tests/harness/matrix/rows_registry.py`.
- Modify: `contracts/credits/src/registry/Outer.java`, `StateBudgetTest`, manifest/gen.

**Interfaces:**
- **Consumes:** from legacy: the bootstrap and set-0 rules of `Life` and `LinkPayload`, and the Bootstrap counting rule; `Genesis.check` (own key, recorded set-0 hash).
- **Produces** (Registry):
  - **`relay` types:**
    - `BootstrapConditions`;
    - `Genesis`;
    - `ConditionsDay` (on `conditionsDays`, target end);
    - `VoteOutcome` (on `voteOutcomes`, target end).
  - **Methods:**
    - `public void activateBootstrap()`;
    - `public String activate(long relayerId)`;
    - `public String updateStatus(long relayerId)`;
    - `public void post(String type, String key, String sigHex)`.
  - **Getter:** `getBootstrap(long day)`, per subject `{"id","D","T","F","B"}`.

- [ ] **Step 1: Failing tests.**

  `test_bootstrap.py`:
  - `test_value_counts_with_3_applicants_2_signers_more_than_half_of_others`;
  - `test_today_or_yesterday_only`;
  - `test_signers_must_be_applied_applicants`;
  - `test_activate_bootstrap_3_with_dtfb_true`;
  - `test_activation_counts_conditions_by_rule_from_tallies`;
  - `test_versions_limit_deterministic`;
  - `test_awaiting_vault_leave_rerecords_or_back_to_bootstrap` (N7);
  - `test_genesis_set0_equal_normal_applicants_vote_start_now`.

  `test_activate.py`:
  - `test_activate_needs_passed_vote_matching_vote_start_and_conditions_day`;
  - `test_vote_outcome_majority_not_t` (H4);
  - `test_retries_until_passed_at_90_days_then_rejected`;
  - `test_rejected_on_failed_outcome_and_at_vote_end_90`;
  - `test_64_active_limit`;
  - `test_post_records_nothing`;
  - `test_conditions_and_votes_channel_target_acc`.

  Rows: `BootstrapConditions`, `Genesis`, `ConditionsDay`, `VoteOutcome`. Extend the worst case.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** §5.14 steps 3–9 and `activate`, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size.**
- [ ] **Step 6: Commit** — `feat(registry): bootstrap by certificate, genesis, activate and post`.

---

### Task 24: Registry inputs: `RelayerFlag`, `Slashed`, `Decision`; Registry bounds

**Files:**
- Modify: `contracts/credits/src/registry/{Outer,Registry}.java`, `StateBudgetTest`, manifest/gen, `matrix/rows_registry.py`.
- Create: `contracts/credits/tests/harness/registry/{test_status.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/registry.py`.

**Interfaces:**
- **Consumes:** the legacy `Status` rules.
- **Produces** (Registry):
  - **`relay RelayerFlag`:** majority, on and off. Allowed pairs: source 1 with reasons 8 and 16; source 2 with 16; source 5 with 2; source 6 with 1 and 4; any other pair throws `state`. Added on `flags.<source>` (target ends, one `SeqWin` per source) on first receipt, also when superseded.
  - **`relay Slashed`:** majority; on `slashes` (target end).
  - **`relay Decision`:** `admitVersion`, `retireVersion`, `block`; on `decisions.registry`.
  - Thresholds come from the latest recorded set, as a member count.

- [ ] **Step 1: Failing tests** (`test_status.py`):
  - `test_inactive_while_any_reason_active_again_without_vote`;
  - `test_flag_seq_per_source_wallet_reason`;
  - `test_flag_source_reason_pairs`;
  - `test_participation_not_applied_below_max_3_t`;
  - `test_divergence_member_7_days`;
  - `test_unfounded_30_days`;
  - `test_slashed_terminal_out_of_next_set_keeps_slash_id`;
  - `test_version_admit_retire_14_days_grace`;
  - `test_block_closes_apply_activate`;
  - `test_status_published_with_next_seq`;
  - `test_refreshes_at_most_16_per_call`;
  - `test_flag_slash_decision_channel_target_acc`.

  `test_state_matrix.py`. Rows: `RelayerFlag`, `Slashed`, `Decision`.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder.**
  - It fills every structure, including nonce floors and history (S16).
  - Timed: `applyRelayer` with an eviction; `rotateSigner`; `leave`; `relay RelayerFlag` with 33 and 64 signatures; `updateStatus` with 16 refreshes.
  - Dispatch. Expected: PASS.
- [ ] **Step 6: Size.**
- [ ] **Step 7: Commit** — `feat(registry): flags, slashes and decisions by certificate; bounds`.

---

### Task 25: Attest port: attestations, conditions with `B`, participation reports, status mirror

**Files:**
- Create:
  - `contracts/credits/src/attest/{Outer,Attest,Trust,Gate}.java`, `contracts/credits/src/shared/{Tallies,Mirror}.java`;
  - `contracts/credits/tests/unit/attest/{AttestTest,TrustTest,StateBudgetTest}.java`;
  - `contracts/credits/tests/harness/attest/test_attest.py`, `contracts/credits/tests/harness/matrix/rows_attest.py`.
- Modify: manifest/gen.

**Interfaces:**
- **Consumes:** from legacy: `Attest`, `Trust`, `Tally` (renamed `ExactTally` in `shared/Tallies`), `ElemTally`. The kinds `vault`, `link`, `voters`, `payees` and `reservePayees` are removed.
- **Produces** (Attest):
  - **Method:** `public String attest(long period, String kind, String payload, String version)`.
  - **`relay` types:**
    - `Genesis`;
    - `SignerSet` (on `sets`);
    - `RelayerStatus` (majority; on `statuses`). The mirror supplies the subjects.
  - **Getters:** `getAttestation(String kind, long period, int chunk)`, `getConditions(long id)`, `getTrust(String wallet)`, `getReportDays()`.
  - **`Mirror implements Serializable`:**
    - `void apply(Cert status)`;
    - `int status(long relayerId)`, `byte[] node(long relayerId)`;
    - `long seq(byte[] node32)`: the last applied `seq` per node wallet;
    - bounded at 64 records.

- [ ] **Step 1: Failing tests** (legacy attestation tests moved, plus `test_attest.py`):
  - `test_conditions_dtfb_per_element_positive_t_negative_majority`;
  - `test_own_entry_uuuu`;
  - `test_period_validated_before_slot_used`;
  - `test_same_payload_reevaluates_other_limit`;
  - `test_four_hashes_eviction_rejoin_only_existing`;
  - `test_participation_days_independent_or_ed`;
  - `test_trusted_false_only_with_20_report_days`;
  - `test_condition_divergence_two_days_rewards_only`;
  - `test_mirror_follows_status_seq`.

  Rows: `Genesis`, `SignerSet`, `RelayerStatus`. `StateBudgetTest.testAttestWorstCase`: at most 300 KB.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size.**
- [ ] **Step 6: CI.**
- [ ] **Step 7: Commit** — `feat(attest): conditions with the bond element, reports and status mirror`.

---

### Task 26: Attest outputs and decisions; Attest bounds

**Files:**
- Modify: `contracts/credits/src/attest/{Outer,Attest}.java`, `StateBudgetTest`, manifest/gen, `matrix/rows_attest.py`.
- Create: `contracts/credits/tests/harness/attest/{test_outputs.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/attest.py`.

**Interfaces:**
- **Consumes:** `Mirror`, `Flags`, `Decisions`, `Chan`.
- **Produces** (Attest):
  - **`relay Decision`:** `admitVersion`, `retireVersion`, `param` (delegation minimum, donors, maximum donor share), `block`; on `decisions.attest`.
  - **Getters:**
    - `getConditionsDay(long day)`, added on `conditionsDays` (source end) when the day ends;
    - `getFlag(String nodeWallet, int reason)` (2), on `flags.attest`;
    - `getParticipation(long epoch)`, on `participation.attest`.

- [ ] **Step 1: Failing tests** (`test_outputs.py`):
  - `test_conditions_day_payload_lists_four_true`;
  - `test_conditions_flag_30_decided_false_days_on_ok_run_off`;
  - `test_participation_less_one_per_divergence`;
  - `test_delegation_param_caps`;
  - `test_block`;
  - `test_attest_channels_source_acc`.

  `test_state_matrix.py`. Row: `Decision`.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder.**
  - State: 64 subjects, 1,024 trusted wallets, 30 report days, 4 hashes per key, flags, channels with the `statuses` `SeqWin`.
  - Timed: `attest` of a 128-wallet report; conditions for 64 subjects; `relay RelayerStatus` with 64 signatures.
  - Dispatch. Expected: PASS.
- [ ] **Step 6: Size.**
- [ ] **Step 7: Commit** — `feat(attest): certified outputs and decisions; bounds`.

---

### Task 27: Tally port: voters and the community vote

**Files:**
- Create: `contracts/credits/src/tally/{Outer,Voters,Gate}.java`, `contracts/credits/tests/unit/tally/{VotersTest,StateBudgetTest}.java`, `contracts/credits/tests/harness/tally/test_vote.py`, `contracts/credits/tests/harness/matrix/rows_tally.py`.
- Modify: `contracts/credits/src/shared/Mirror.java` (adds `voteStart`, `voteEnd` and `csReturn`; same bound and `seq` rule, N5), manifest/gen (Attest's `gen/` changes too: size rule).

**Interfaces:**
- **Consumes:** the legacy `Voters` and `Voter`; `shared/Tallies`, `Mirror`.
- **Produces** (Tally):
  - **Methods:**
    - `public long registerVoter()`;
    - `public String submitVoters(long day, int chunk, String payload, String version)`;
    - `public void voteApplication(long relayerId, boolean yes)`.
  - **`relay` types:** `Genesis`; `SignerSet` (on `sets`); `RelayerStatus` (on `statuses`).
  - **Getters:**
    - `getVoter(String)`, `getVoters(int from, int count)`;
    - `getApplication(long relayerId)`;
    - `getVoteOutcome(long relayerId)`: the `VoteOutcome` fields, or `""`. Added on `voteOutcomes` (source end) when decided.
  - The vote runs in block time (S14). The rule behind `vote closed while blocked` is gated by the flag that Task 29 wires (B3).

- [ ] **Step 1: Failing tests** (legacy voter tests moved, plus `test_vote.py`):
  - `test_register_voter_every_state_1024_slots_eviction`;
  - `test_voter_with_open_vote_not_evicted`;
  - `test_vote_only_registered_strictly_before_vote_start`;
  - `test_member_votes_as_relayer_once`;
  - `test_passes_third_of_members_and_third_of_eligible_max1_guard`;
  - `test_rejected_at_vote_end`;
  - `test_outcome_getter_matches_vote_outcome_cert`;
  - `test_vote_outcomes_channel_source_acc`.

  Rows: `Genesis`, `SignerSet`, `RelayerStatus`. Start `StateBudgetTest.testTallyWorstCase` (voters, mirror, copy, channels with the `statuses` `SeqWin`).
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size:** Tally and Attest.
- [ ] **Step 6: CI.**
- [ ] **Step 7: Commit** — `feat(tally): voters and the community vote`.

---

### Task 28: Digests, the divergence flag and the channel words in the digest

**Files:**
- Create: `contracts/credits/src/tally/Digests.java`, `contracts/credits/tests/unit/tally/DigestsTest.java`, `contracts/credits/tests/harness/tally/test_digests.py`.
- Modify: `contracts/credits/src/tally/Outer.java`, `StateBudgetTest`, manifest/gen, `contracts/credits/tests/harness/certs.py` (`digest_words(snapshots, vault_values) -> bytes`, the §7.6 layout of spec 9.4).

**Interfaces:**
- **Consumes:** the legacy `Digests`; `Snap` with its channel words.
- **Produces** (Tally):
  - **Method:** `public String submitDigest(long period, String digestHash, String version)`.
  - **Getters:** `getDigests()`; `getFlag(String nodeWallet, int reason)` (1, 4), on `flags.tally`.
  - The reference encoding of the digest with the channel words, in the harness, for the relayer plan.

- [ ] **Step 1: Failing tests** (`test_digests.py`):
  - `test_current_or_previous_hour_one_per_member`;
  - `test_t_active_submitters_fix_digest_others_marked`: the first hash to reach `T` wins (documented);
  - `test_inactive_compared_not_counted`;
  - `test_divergence_3_of_24_flag_seq`;
  - `test_same_hash_repeat_recounts_after_t_drop`;
  - `test_snapshot_carries_channel_words`: every contract's `getSnapshot` ends with its channel `count|acc` words in table order;
  - `test_digest_reference_covers_seven_in_order`: `certs.digest_words` over the seven snapshots equals the spec 9.4 layout, and a changed channel word changes the digest.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size.**
- [ ] **Step 6: Commit** — `feat(tally): digests, divergence flag and channel words in the digest`.

---

### Task 29: Reward accounting: `Participation`, `Payees`, `closeAccounting`, `Payout` source, decisions and block; Tally bounds

**Files:**
- Create: `contracts/credits/src/tally/Accounting.java`, `contracts/credits/tests/unit/tally/AccountingTest.java`, `contracts/credits/tests/harness/tally/{test_accounting.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/tally.py`.
- Modify: `contracts/credits/src/tally/Outer.java`, `StateBudgetTest`, manifest/gen, `matrix/rows_tally.py`.

**Interfaces:**
- **Consumes:** the legacy `Rewards`: eligibility, split, owner-share snapshot, pending shares per slot, the departed table.
- **Produces** (Tally):
  - **`relay` types:**
    - `Participation`: majority; on `participation.<source>` (target ends);
    - `Payees`: `T`, from a member of the copy;
    - `Decision`: `param ownerShare`, versions, `block`; on `decisions.tally`.
  - **Method:** `public String closeAccounting(long epoch)` returns `done` or `more`.
  - **Getters:**
    - `getAccounting(long epoch)`: `{"epoch","sources","closed","parts","eligible"}`;
    - `getPayout(long epoch, int part)`: added on `payouts` (source end) when the part is recorded;
    - `getFlag(node, 1)`.

- [ ] **Step 1: Failing tests** (`test_accounting.py`):
  - `test_close_after_both_sources_or_2_days`;
  - `test_close_accounting_at_epoch_boundary`;
  - `test_eligible_member_whole_epoch_80_percent`;
  - `test_owner_share_snapshot_20_percent_to_csreturn_from_status`;
  - `test_payees_pro_rata`;
  - `test_payees_16_and_17`;
  - `test_small_parts_merge_into_csreturn`;
  - `test_parts_at_most_64_wallets_sum_1e9`;
  - `test_pending_shares_never_redistributed`;
  - `test_low_participation_flag_two_epochs_cleared_on_recovery`;
  - `test_owner_share_cap_50`;
  - `test_vote_closed_while_blocked` (moved here from Task 27, B3);
  - `test_participation_and_payouts_channel_acc`.

  `test_state_matrix.py`. Rows: `Participation`, `Payees`, `Decision`. Complete the worst case.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder.**
  - State: 1,024 voters, 64 members' digests over 24 periods, 4 epochs, 64 lists of 16 payees, flags, channels.
  - Timed: `closeAccounting` with 64 members; `voteApplication`; `submitDigest`; `relay Payees` with 64 signatures.
  - Dispatch. Expected: PASS.
- [ ] **Step 6: Size.**
- [ ] **Step 7: Commit** — `feat(tally): reward accounting, payout parts, decisions; bounds`.

---

### Task 30: Gov port: proposals, votes, execution and the `Decision` source

**Files:**
- Create: `contracts/credits/src/gov/{Outer,Gov,GovParams,Gate}.java`, `contracts/credits/tests/unit/gov/{GovTest,StateBudgetTest}.java`, `contracts/credits/tests/harness/gov/test_gov.py`, `contracts/credits/tests/harness/matrix/rows_gov.py`.
- Modify: manifest/gen.

**Interfaces:**
- **Consumes:** from legacy: `Gov`, `Proposal`, `World`, `Gov.Parsed`, and `Params` (format checks only).
- **Produces** (Gov):
  - **Methods:**
    - `public long propose(String kind, String key, String value)`;
    - `public String vote(long proposalId, boolean yes)`;
    - `public String execute(long proposalId)`;
    - `public void attachReserveList(long proposalId, String payload)`.
  - **`relay` types:** `Genesis`; `SignerSet` (on `sets`).
  - **Getters:**
    - `getProposal(long id)`;
    - `getDecision(long proposalId)`: `{"proposalId","kind","seq","key","value","executedAt","targets"}`.
  - **Decisions channel:** each executed decision is added at the source of `decisions.<target>`, for each target of its kind.

- [ ] **Step 1: Failing tests** (legacy governance tests moved, plus `test_gov.py`):
  - `test_propose_member_text_limits`;
  - `test_vote_changeable_until_voting_end`;
  - `test_majority_and_two_thirds_count_copy_now`;
  - `test_execution_window_delayed_kinds_from_max_passed_voting_end_21_days`;
  - `test_immediate_kinds_from_passed_at`;
  - `test_open_bounds_32_3_per_creator_4_reserved_48_records`;
  - `test_victim_by_seq_never_latest_vault_action`;
  - `test_seq_per_kind_key`;
  - `test_reimburse_list_hash_bound_votes_refused_until_attached`;
  - `test_decision_getter_matches_cert_fields`;
  - `test_decisions_channel_one_source_end_per_target`.

  Rows (S12): `Genesis` and `SignerSet`. `StateBudgetTest.testGovWorstCase`: proposals, records, the copy, six channel ends; at most 200 KB.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** §5.9.3, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size.**
- [ ] **Step 6: CI.**
- [ ] **Step 7: Commit** — `feat(gov): proposals, votes, execution and decisions`.

---

### Task 31: Gov inputs, block, `bondRelease` and vault actions; Gov bounds

**Files:**
- Modify: `contracts/credits/src/gov/{Outer,Gov}.java`, `StateBudgetTest`, manifest/gen, `matrix/rows_gov.py`.
- Create: `contracts/credits/tests/harness/gov/{test_slashed.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/gov.py`.

**Interfaces:**
- **Consumes:** Task 30.
- **Produces** (Gov):
  - **`relay Slashed`:** majority; creates a reserve record; on `slashes` (target end).
  - **The automatic `prover` proposal:** created by the lazy update 30 days after a `Slashed` arrived. Relayers sign its decision only when Custody's `getSlash` shows no appeal.
  - **Getter:** `@Getter getApproved()`, in the legacy format, ordered by `executedAt`, with a per-kind `seq`.
  - **`block`:** executing it sets Gov's own flag.
  - **`bondRelease`** (kind 14, Q2-B, spec 9.5 §5.9.3): `propose("bondRelease", key, "")` with key a node wallet (base58) or `final`; refused `state` unless Gov's block flag is set; passes at a majority; execution window of the delayed kinds (`[max(passedAt, votingEnd), + 21 days]`); its decision targets Custody only and is added on `decisions.custody`. Gov checks only the format and the block flag: the end-of-life rule is the voters' check and Custody's hard checks (§5.6.5).

- [ ] **Step 1: Failing tests** (`test_slashed.py`):
  - `test_slashed_majority_creates_reserve_record`;
  - `test_auto_prover_proposal_after_30_days_reliably`;
  - `test_manual_prover_when_slashed_withheld`;
  - `test_get_approved_cap_gas_min_deposit_block_migration_seq`;
  - `test_migration_only_while_blocked` (moved here from Task 30, B3);
  - `test_bond_release_only_while_blocked_majority_custody_only`: refused before `block`; key `final` or a base58 node wallet, anything else refused; passes at a majority; delayed window; `getDecision(...).targets` is Custody alone;
  - `test_slashes_channel_target_acc`.

  `test_state_matrix.py`. Row: `Slashed`.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder.**
  - State: 32 open proposals, 48 records, 4 reserve lists, channels.
  - Timed: `vote`, `execute`, `propose`, and `relay Slashed` with 33 and 64 signatures.
  - Dispatch. Expected: PASS.
- [ ] **Step 6: Size.**
- [ ] **Step 7: Commit** — `feat(gov): slashes, automatic prover proposal, block, bondRelease and vault actions; bounds`.

---

### Task 32: Multi-contract harness and relay simulator: the §12.1 scenarios

**Files:**
- Create:
  - `contracts/credits/tests/relay/{__init__.py,sim.py,vault_model.py,invariants.py}`;
  - `contracts/credits/tests/harness/multi/{conftest.py,test_genesis.py,test_flows.py,test_admission.py,test_epoch.py,test_governance.py,test_life.py}`.
- Modify:
  - `contracts/credits/tests/compare_traces.py`: several contracts per test;
  - `.github/workflows/contract.yml`: `multi` in the `harness` matrix, run on every push.

**Interfaces:**
- **Consumes:** every contract's Interfaces; `TestSigner`; the catalogue; the channel table.
- **Produces:**
  - **`class Bridge7`:**
    - `deploy_first_wave()`, `deploy_second_wave(set0_hash)`, `contracts: dict[str, Contract]`, `genesis()`;
    - each deploy goes through `deploy_contract` with the race retry;
    - `multi/conftest.py` keeps the parent's `client_timeout=None` wrap.
  - **`class RelaySim`:** `__init__(self, bridge7, relayers, vault: VaultModel, *, transport)`.
    - `pump(max_rounds=20) -> list[str]` reads every source getter and signs every true fact.
    - Submission order follows §7.10: sets to the six copies first; then `Burn` and `ExchangeDebits` in order; then every superseding change (each one, not only the latest); then the rest. Channel alignment does not depend on the order.
  - **Transports:** `HarnessTransport` here; `NetworkTransport` in Task 35.
  - **`VaultModel`:** `deposit(to, amount, max_cs_price) -> deposit_id`, `claim(withdrawal_id)`, `view(hour) -> list`.
  - **`invariants.check(bridge7, vault) -> None`:** asserts I1, I5 and I23, equal copy nonces, and **every channel aligned** (source and target ends equal) once the relays settle.
  - **`invariants.alignment(bridge7) -> dict[str, str]`:** the reference of the relayer's `alignment` command.

- [ ] **Step 1: Failing scenarios.** Each calls `invariants.check` after every `pump`.
  - `test_genesis_two_waves_same_get_genesis_hash`;
  - `test_deposit_with_conversion`;
  - `test_withdrawal_through_burn`;
  - `test_buy_through_to_exchange`;
  - `test_slash_then_slashed_to_registry_and_gov` (§3.3 item 25);
  - `test_admission_end_to_end`;
  - `test_epoch_slices_accounting_payout`;
  - `test_governance_delays`;
  - `test_block_end_of_life_migration`.
- [ ] **Step 2: Run, expect FAIL** — `python3 -m pytest contracts/credits/tests/harness/multi -q …`, locally on one jar.
- [ ] **Step 3: Implement** the signatures above.
- [ ] **Step 4: Run, expect PASS.** CI on both jars, traces compared per contract (§13.2 item 16).
- [ ] **Step 5: Commit** — `test(credits): seven-contract harness with a relay simulator, invariants and channel alignment`.

---

### Task 33: Fault mode, cross-contract attacks and certificate coverage

**Files:**
- Modify: `contracts/credits/tests/relay/sim.py` (fault options), `contracts/credits/README.md` (section "Residual risks").
- Create: `contracts/credits/tests/harness/multi/{test_faults.py,test_attacks.py}`, `contracts/credits/tests/harness/matrix/test_coverage.py`.

**Interfaces:**
- **Consumes:** Task 32; every matrix row.
- **Produces:**
  - `RelaySim(…, faults=Faults(withhold: set[str] = (), delay_s: dict[str, int] = {}, reorder: bool = False, duplicate: bool = False, replay: bool = False, colluders: list[int] = []))`.
  - `test_coverage.py`:
    - `test_every_type_target_pair_has_a_row`: every pair of the catalogue, with (Mint, Token) through `mint`;
    - `test_every_contract_refuses_unlisted_types`: they throw `state`;
    - `test_no_row_declares_zero_checks`.

- [ ] **Step 1: Failing tests.**

  `test_faults.py`:
  - `test_t_minus_1_offline_nothing_moves_then_resumes`;
  - `test_withhold_each_type_nothing_moves_wrongly`: parametrized over the catalogue; `alignment` shows a lag on that channel (§3.3 item 20);
  - `test_copy_lag_counts_own_members_then_catches_up` (item 15);
  - `test_reorder_duplicate_replay_done_and_state_equal`: every channel stays aligned under reorder, and a duplicate adds nothing;
  - `test_512_burns_512_credits_520_debits_one_minute` (N2, C1);
  - `test_512_to_exchange_then_deposit` (N1);
  - `test_1000_to_exchange_fee_and_limit` (R1, P2);
  - `test_skipped_status_change_shows_misalignment` (Decision 18): a withheld status shows a counter gap; its re-send repairs it, even after a later status of the same wallet was applied;
  - `test_never_delivered_record_out_of_window_stays_misaligned` (Decision 18): a status withheld past 256 later `seq`s of other wallets is still `none`, is applied on re-send and then answers `late` (counter gap stays, explained); one withheld past a later status of its own wallet answers `stale` and is never re-sent; the alarm stays in both cases.

  `test_attacks.py`:
  - `test_majority_false_burn_records_differ_request_kept`: item 18; the `burns` counters are equal and the `acc` values differ, which is the alarm;
  - `test_majority_false_credit_void_debits_no_shortfall`: item 17; `credits` is misaligned;
  - `test_t_false_debits_bounded_by_exchange_balance`;
  - `test_vote_outcome_at_t_below_majority_refused`;
  - `test_slashed_without_custody_slash_releases_bond`;
  - `test_stranger_genesis_second_wave_refused` (item 21);
  - `test_unbonded_member_listed` (item 24);
  - `test_key_lives_and_rotations` (P1);
  - `test_rotation_in_registry_only_relayed_before_set` (H1);
  - `test_unbound_key_slashed_after_7_days` (item 30);
  - `test_undeliverable_claim_evicted_at_180_days` (item 29);
  - `test_void_shortfall_named_only` (item 28);
  - `test_small_burn_during_pause` (item 27).

  README "Residual risks":
  - rulings for items 18, 22, 23 and 26;
  - carried from legacy: holder-cap griefing, the last vault signers released at 730 days, conversion wash trades, the mismatch pause of at least 21 days.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** the fault options, then **Step 4: Run, expect PASS** (CI on both jars).
- [ ] **Step 5: Commit** — `test(credits): relay faults, cross-contract attacks, channel alarms and certificate coverage`.

---

### Task 34: All seven at their bounds: 43 and 64 signatures on one executor heap

**Files:**
- Modify: `contracts/credits/tests/perf_bounds.py` (`--all`, `--xmx 768m`), `.github/workflows/contract.yml` (the `bounds` job handles `bounds: all-heap`, N9).
- Create: `contracts/credits/tests/bounds/all.py`.

**Interfaces:**
- **Consumes:** every `tests/bounds/<contract>.py`.
- **Produces:** `perf_bounds.py --all --xmx 768m`.
  - It builds the seven maximum states in one executor process started with `-Xmx768m`, then interleaves calls to different contracts.
  - Exit 1 on a call above 1 s, an out-of-memory error, or a differing trace.

- [ ] **Step 1: Write `all.py`.** It reuses the seven builders. Each copy contract's call list includes certificates of 43 and 64 signatures (§13.2 item 18), and the calls alternate between contracts.
- [ ] **Step 2: Run** `gh workflow run contract.yml -f bounds=all-heap`. Expected: PASS.
  - If a certificate call misses 1 s at 64 signatures, **stop and report the numbers** (S18). The controller then inserts a dedicated task for the accumulated certificate: files, tests, the `relay` answer for partial certificates, and a size re-check of all seven.
  - If the heap fails, stop and report to the owner (§13.2 item 20).
- [ ] **Step 3: README** results table.
- [ ] **Step 4: Commit** — `test(credits): seven contracts at their bounds on one executor heap`.

---

### Task 35: Private network: the seven deploys, verification and the scenario

**Files:**
- Modify: `contracts/credits/tests/network/bridge_contract_net.py` (rewritten on `tests/relay/sim.py`), `.github/workflows/contract.yml` (the `network` job, unblocked, on the new paths).
- Create: `contracts/credits/tests/relay/network_transport.py`.

**Interfaces:**
- **Consumes:** `build.py --deploy`, `deploy_tx.py`, `verify_deploy.py`, `RelaySim`, `invariants.alignment`; the network job of the legacy Task 20 (action `credits-testnet`, 5 nodes, mixed executors, `RESTART_AT`).
- **Produces:** a green run of §12.2 with the seven contracts.

- [ ] **Step 1: Scenario.** Use the variant `EVM_CHAIN_ID=31337L` with the test bond constants.
  1. Deploy Registry and Custody with their pointer sources.
  2. Bonds, `bindBond`, `applyRelayer`, `BootstrapConditions`, `activateBootstrap`.
  3. Deploy the second wave with `SET0_HASH`. After each deploy, check `SmartContractGet` on every node; a 1518 divergence is reported as the constants race and the deploy is re-run (N14).
  4. Run `verify_deploy.py` on all seven.
  5. Send `Genesis` to all seven and check that `getGenesis()` is equal everywhere.
  6. Mints with conversion; `burnForEvm` with its `Burn` relay; an ask; a `toExchange` buy with its debits; `deliverCs`.
  7. Exchange one signature through `post` and read it back with `TransactionsGet` (§13.2 item 19).
  8. Check: csUSDC balances in the token API equal `balanceOf` (item 7); state hashes are equal on all 5 nodes; the restarting node resyncs with re-execution (item 1); every channel is aligned at the end; the latency of each relay is recorded (item 17).
- [ ] **Step 2: Run** `gh workflow run contract.yml -f network=true`.
  - Expected: green. An official-JVM crash is a flake: re-run.
  - The README records the TO VERIFY items answered (1, 2, 4, 7, 14, 17, 19) with the run id. The scenario charges no bridge fee while blocked.
- [ ] **Step 3: Commit** — `test(credits): seven contracts on the private network with verification, relays and channel alignment`.

---

### Task 36: Interface reference and spec §13 update

**Files:**
- Modify:
  - `contracts/credits/README.md`: section "Relayer interface";
  - `docs/spec.md`: §13.1 and §13.2, with the evidence of Tasks 3, 34 and 35;
  - `.github/workflows/contract.yml`: `check_interface.py` in `assemble`.
- Create: `contracts/credits/tests/check_interface.py`.

**Interfaces:**
- **Consumes:** every Interfaces block; `javap` of each built contract.
- **Produces:** the reference the relayer plan is rewritten from, with these carries:
  - Decision 7 keys, Decision 8 leaves, and the channel table with the digest layout;
  - `getPause` answers `-1` when there is no pauser;
  - `getApproved` with `seq` and its order;
  - Attest's `evicted` answer, `getAttestation`, and the re-send rule;
  - deliver only claims of at least 0.001 CS, every claim untouched for 30 days, up to 16 per cycle;
  - hold kind-1 claims until the vault's `migrationTime()`;
  - no bridge fee while blocked;
  - the `getMint` format;
  - relay every superseding change in `seq` order.

- [ ] **Step 1: Failing check.** `check_interface.py` parses the README tables and compares names and parameter types with `javap -public` of each class in `build/`.
- [ ] **Step 2: Write the tables.** `python3 contracts/credits/tests/check_interface.py` → PASS.
- [ ] **Step 3: Spec §13** updated with the evidence (run ids, commits).
- [ ] **Step 4: Commit** — `docs(credits): relayer interface reference; spec runtime facts`.

---

## Self-review

**Spec coverage.**
- **§5 by section:**
  - §5.1–5.2: Tasks 1, 8, and each contract's port task.
  - §5.3: Task 7, the copy rows, Task 33.
  - §5.4: the catalogue; rows in Tasks 10–31; the coverage test of Task 33.
  - §5.5: Tasks 13–18. §5.6: Tasks 9–12. §5.7: Tasks 19–21. §5.8: Tasks 22–24. §5.9: Tasks 25–31.
  - §5.10: Tasks 12 and 18.
  - §5.11: one `StateBudgetTest` per contract, extended by each task, and the bounds runs in Tasks 12, 18, 21, 24, 26, 29, 31 and 34.
  - §5.12: one state-matrix test per contract. §5.13: the Global Constraints.
  - §5.14: Tasks 10, 13, 23, 32 and 35. §5.15: Tasks 2, 3, 4 and 35.
- **§7:**
  - §7.6 and the new §7.11 (channels): Tasks 5, 8, 28 and 32–35.
  - §7.10: Decision 7, `RelaySim`, `post` (Tasks 23 and 35), and the archive burst (Task 33).
- **§10 invariants:**
  - I1, I5, I23, I24 and the new I29: Task 32;
  - I2: Task 14; I3, I14, I15, I19: Tasks 10–12; I4: Tasks 12 and 21; I8, I26: Tasks 7 and 17;
  - I10: Tasks 10–11; I16: the budget tests; I18: Tasks 23 and 27; I21, I22: Tasks 10 and 22;
  - I25: Tasks 6 and 33; I27: Tasks 2, 3 and 35; I28: Tasks 20–21.
  - I6, I7, I9, I11, I12, I13, I17 and I20 belong to the vault, or are carried by Token's block (Task 17) and genesis (Task 13) tests.
- **§12:** §12.1 by Tasks 6, 7, 10–11, 17 and 32–33 and the bounds tasks; §12.2 by Task 35; §12.5 by Decision 17.
- **§13.2 items:**
  - 13: size per task; 14: Task 3; 15: Task 2; 16: every harness run;
  - 17–20: Tasks 34–35; 1, 2, 4 and 7: Task 35.
- **§3.3 items 15–30:**
  - 15: Task 33; 16: Tasks 13–14; 17: Tasks 20 and 33; 18: Task 33 and a ruling; 19: Task 17; 20: Task 33;
  - 21: Tasks 10 and 33; 22: Task 12 and a ruling; 23: Tasks 2–3 and a ruling; 24: Tasks 10 and 33;
  - 25: Task 32; 26: a ruling and Task 33; 27: Tasks 18 and 33; 28: Tasks 17 and 33; 29: Tasks 19 and 33; 30: Tasks 11 and 33.
- **R1–R4:** R1 in Tasks 5, 16 and 33; R2 in Task 5; R3 in Tasks 5, 15, 16 and 20; R4 in Tasks 5, 19 and 33.
- **Owner checksum decision:** Tasks 5, 8, every channel's source and target task, 28, 32–35, and the budgets.

**Pre-flight rulings applied.**

| Ruling | Where it is applied |
|---|---|
| B1 | `Members` in Task 6, `Budget` in Task 7; SignerSet checked against `eip712.json` |
| B2 | Pointer source ≤ 1,024 B |
| B3 | Every pause, block and migration test moved: Custody → Task 12; Token block and migration → Task 17, pause → Task 18; Exchange → Task 21; Tally → Task 29; Gov → Task 31 (`migrate` moved to Task 17) |
| S1 | Monotonic flag counter per source (Decision 14) |
| S2 | Decision 21; Task 11 owns `bond`/`reserve`, Task 12 owns `param`/`block` |
| S3 | "manifest/gen" in every task that touches `src/` |
| S4 | Copies in Tasks 2 and 8 |
| S5 | `BudgetSupport` in `common/` |
| S6 | `lib/Roots` in Task 9; `emittable` removed from `Amt` |
| S7 | `shared/Pause` plus `token/PauseFull` |
| S8, S9 | Decision 19 |
| S10 | 65 signatures → `limit` |
| S11 | 2⁶³ refused `mismatch` |
| S12 | Rows declare their checks; skips reported; rows added in Tasks 12 and 30 |
| S13 | Bounds time 43 and 64 signatures, gate at 64 |
| S14 | Task 5, Step 6 |
| S15 | `forbid` in the manifest; no `Json` in lib modules used by Custody |
| S16 | Worst case extended per task; bounds fill every structure and print measured against synthetic |
| S17 | Decision 17 |
| S18 | Task 34 stops |
| S19 | Decision 3 and the format test |
| N1–N16 | As cited in each task (N13 accepted as written) |

**Type consistency.**
- These names are the same in every task that uses them: `Cert.parse/hashStruct/signers/need/key`, `Members.parse/hashStruct`, `Budget.take`, `Copy.applySignerSet`, `Decisions.receive/runDue` with `Target.threshold(kind, key, int n)`, `Roots.add/root/fold`, `Chan.add/words`, `SeqWin.first`, `Flags.set/text`, `Credits.open/residual/settle`, `deploy_contract`, `TestSigner.cert`, `certs.acc`, `certs.check_channel`, `RelaySim.pump`, `invariants.check/alignment`.
- `bindUpdate` and `leaveBond` carry `nodeWallet` in Tasks 5 and 10. Channel names follow Decision 18 in every task.

**Proportion.** Code blocks are signatures only; tests are named with their assertions; bodies are moved from the legacy classes each task names. The plan stays well below the spec's length.

**Lessons applied.**
- The size gate runs from Task 2 on every push, and Task 3 deploys at realistic size on the network.
- The constants-race retry and the stub idle-timeout fix are in `deploy_contract` and every `conftest.py`, and are inherited by the bounds and multi harnesses.
- State-budget tests are extended in every task that adds state.
- The bounds job runs per contract in parallel, only for changed contracts, with a fallback when the push base is unknown.
