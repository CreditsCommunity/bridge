# Credits split (nine contracts) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build the nine Credits contracts of decision D25 as revision 9.6 cuts them (Token, Mint, Custody, Bonds, Exchange, Registry, Attest, Tally, Gov), each at or below 90,000 B of byte code and 100,352 B per deploy with a pointer source, coordinated by relayer certificates. They are built by moving the logic of the built single contract `CsUsdcBridge` into a shared module tree, pruned of uncalled code at the source level, then proven on both executors, at each contract's bounds, in a multi-contract harness and on the private Credits network.

**Architecture:**
- **One module tree.** Source lives in `contracts/credits/src/`; a manifest lists each contract's modules.
- **Pinned assembler with a source-level pruner.** `tools/assemble.py` writes each contract's single `.java` file into `contracts/credits/gen/`, pruned of every method and field the contract never reaches (Task 8b, spec 9.6 §5.15). Those files are committed and never edited by hand.
- **One set of bytes.** `javac --release 11 -g:none` with a pinned JDK builds the deployable bytes from the committed, pruned `gen/` file, and every test runs those same bytes. No shrinker.
- **Shared code is copied, not linked.** Encodings, crypto, the certificate engine, the signer-set copy, pending decisions, the lazy runner and the channel checksums are one file per module. The assembler copies each verbatim into every contract that lists it before pruning, so the unpruned copies are identical by construction, and CI fails on any drift.
- **Alone first, then together.** Each contract is built and tested alone with certificates from a Python test signer. Then a relay simulator carries certificates between all nine, in the harness and on the private network.
- **Riskiest first.** After the pruner, Exchange and Bonds are ported and measured first: they carry the most size risk (spec 9.6 §5.15).

**Tech Stack:**
- Java 11: `com.credits.scapi.v3.SmartContract`, and `ExtensionTokenStandard` v1 for Token.
- Eclipse Temurin JDK 11.0.25+9, pinned by sha256; `javap` of the same JDK for the pruner's call graph.
- Python 3: pytest, thriftpy2, base58, eth-account 0.13.4.
- CreditsCommunity/node at `community-v4.2.532-community.16`: `ci/contracts/executor_harness.py` and `ci/testnet/run.sh`.
- GitHub Actions: `contract.yml`, and the composite actions `credits-executors` and `credits-testnet`.
- ProGuard 7.7.0, for an information-only probe and as the upper bound the pruner is compared with.

**Spec:** `docs/spec.md` revision 9.8 is the authority (nine contracts since revision 9.6, owner decision 2026-12-12; revision 9.7 fixes the review of 9.6, `notes/2026-12-12-spec-rev96-review.md`, local, with the owner's option (b) for H-1; revision 9.8 fixes the check of 9.7 in the same file: the genesis locks only its signers' bonds, a 2,048-bit `falseIds` done-set, the reverse check against the archive). Revisions 9.3 to 9.5 came from Tasks 5 and 6b; revision 9.6 from the Task 9 stop and the re-partition study (`notes/2026-12-11-bridge-repartition-study.md`, local). The sections used most are:
- §5: §5.1 the nine contracts, §5.4 certificates, §5.5 Token, §5.5b Mint, §5.6 Custody and Bonds, §5.7 Exchange, §5.11 budgets, §5.14 genesis and waves, §5.15 sizes and the pruner;
- §3.3 items 25 and 32–37 (the accepted costs of revision 9.6);
- §7.6, §7.10, §7.11, §10, §11, §12, §13.

Also:
- **Owner decisions:** Q1–Q9 in `docs/superpowers/specs/2026-12-10-split-open-questions.md` (Q2 changed from (A) to (B) on 2026-12-11; option (C) with (B)'s end-of-life rules adopted on 2026-12-12), the per-channel checksum decision and the size decisions after Task 6b (2026-12-11), and the nine-contract decision (2026-12-12).
- **Review findings:** R1–R4 of `notes/2026-12-11-spec-rev9-security-review.md`, section "Check of revision 9.3" (local, outside the repository).
- **Pre-flight:** the rulings B1–B3, S1–S19 and N1–N16 of `.superpowers/sdd/2026-12-11-credits-split/preflight.md`.
- **Code base reused:** `contracts/credits/legacy/CsUsdcBridge.java` (Tasks 1–19 of `docs/superpowers/plans/2026-12-08-credits-contract.md`), with its README, tests and CI; and the Task 9 work in progress, `.superpowers/sdd/2026-12-11-credits-split/task9-wip.patch` (Custody as one contract, stopped on size; its modules are reused by Tasks 12–14, 19 and 22–23).
- **Rulings and lessons:** `.superpowers/sdd/2026-12-08-credits-contract/progress.md` and `.superpowers/sdd/2026-12-11-credits-split/progress.md`.

## Global Constraints

- **Java and build.** Java 11 only: `javac --release 11 -g:none`, with Temurin 11.0.25+9 pinned in `contracts/credits/tools/jdk.lock`. No shrinker in the deploy build (Q5). The only pruning is the assembler's source-level pruner (Task 8b): the pruned source is committed, reviewed and hashed in the pointer.
- **The nine contracts.**
  - Each has one top-level class extending `com.credits.scapi.v3.SmartContract`: `CsUsdcToken`, `CsUsdcMint`, `CsUsdcCustody`, `CsUsdcBonds`, `CsUsdcExchange`, `CsUsdcRegistry`, `CsUsdcAttest`, `CsUsdcTally`, `CsUsdcGov`.
  - Token also implements `com.credits.scapi.v1.ExtensionTokenStandard`: name `"Credits Bridged USDC"`, symbol `"csUSDC"`, `getDecimal()` = 6.
  - Every other class is `static final` and nested; it implements `java.io.Serializable` when it is stored in state.
  - No owner field, no admin method, no constructor privileges.
  - **Waves** (spec §5.14): wave 1 is Registry and Bonds; wave 2 is Token, Mint, Custody, Exchange, Attest, Tally and Gov.
- **Size and the stop rule.**
  - Limits (owner decisions 2026-12-11 and 2026-12-12, spec 9.6 §5.15): design target ≤ **90,000 B** of byte code per contract (`-g:none`, no shrinker), **measured on the committed, pruned `gen/` file**; CI gate ≤ **100,352 B** (98 KiB) for the deploy transaction including its pointer source, measured as the node's `to_byte_stream` (`deploy_stream`); hard limit 102,400 B, measured on the network (Task 3).
  - The stop rule is Decision 19. It applies to every contract whose `gen/` file a task changes. Every contract task states its expected size.
- **Generated files.**
  - `contracts/credits/gen/*.java` is written only by `tools/assemble.py`, pruned (Task 8b). A module exists once under `contracts/credits/src/`.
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
  - An emission to a contract fails the call. Only Bonds and Exchange hold CS.
- **`payable`.** It throws in Token, Mint, Custody, Registry, Attest, Tally and Gov. Bonds accepts only `bond`; Exchange accepts only `ask|<price>`.
- **Pause.** Only Token has one (two levels). Custody and Bonds have none (spec 9.6 §5.10).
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
  - Targets (spec 9.6 §5.11): Token ≤ 1.2 MB, Mint ≤ 250 KB, Custody ≤ 250 KB, Bonds ≤ 400 KB, Exchange ≤ 500 KB, Registry ≤ 550 KB, Attest ≤ 300 KB, Tally ≤ 400 KB, Gov ≤ 200 KB.
  - Every call takes under 1 s at the contract's maximum state on both executors, with 64 signatures.
- **Certificates (§5.4).**
  - Domain `EIP712Domain(string name,string version,uint256 chainId)`, with name `CreditsUsdcBridgeCert`, version `1`, chainId `EVM_CHAIN_ID`. `SignerSet` alone uses the vault domain.
  - Every struct starts with `bytes32 bridge` = Registry's key.
  - Signatures: `0x` + 130 hex each, low-`s`, `v` ∈ {27, 28}, sorted by signer ascending, no duplicates, at most 64.
  - A signature that does not recover to a member of the target's copy is ignored.
  - Thresholds: positive facts at `T`; harmful facts and `BandDay` at a majority; two-thirds decisions and `BondClear` at `ceil(2N/3)`.
  - `relay` never emits CS and never binds a key, a Polygon wallet or a `csReturn` in Bonds.
- **Thresholds.** On a copy of `N` members:
  - `T = max(2, min(floor(N/2)+1, 7))`;
  - majority = `floor(N/2)+1`;
  - two thirds = `ceil(2N/3)`;
  - `U = max(T, ceil(2N/3))`.
- **Channel checksums (owner decision 2026-12-11; Decision 18).**
  - Every channel of the channel table has, at its source and at each target, a counter and an order-independent accumulator `acc = (acc + uint256(keccak256(channelId ‖ recordKey ‖ recordHash))) mod 2^256` (spec §7.11). The source adds a record on emission, the target on first receipt (also a record it counts without applying).
  - Both appear in each contract's hourly snapshot and in the digest.
  - They are an alarm, never a gate: no call is refused because of a channel accumulator.
- **Hard caps (§11), re-checked in the target.**
  - Fees: bridge fee ≤ 1 csUSDC; swap fee ≤ 1 %; a mint order's fee ≤ `MAX_ORDER_FEE` = 2 csUSDC.
  - Withdrawals and deposits: `minWithdrawal ≥ bridgeFee + 1`; `minDeposit` 2–1,000 and above `bridgeFee`; a mint order ≤ `MAX_DEPOSIT` = 1,000,000.
  - Conversion: rate ≤ 10 %, max ≤ `CONVERSION_MAX_HARD` = 100 (also the per-credit cap of kind 1 in Exchange and the cap of a mint order's conversion in Token).
  - Band: down 1–20 %, up 5–100 % (`BAND_DOWN_MAX` 20 %, `BAND_UP_MAX` 100 %, the ratchet Exchange checks on `BandDay`); qualifying fill one of 10, 100, 1,000, 10,000; idle days 1–30.
  - Rewards: owner share ≤ 50 %.
  - Delegation: minimum ≥ 500,000 CS, donors ≥ 2, max donor share ≤ 90 %.
  - Signing depth ≥ 10; bond ≥ `MIN_BOND` (50,000 CS).
  - Vault: `MAX_CAP` 1,000,000; cap ≤ 20,000 while founders reach `T`; `dailyCap ≤ cap/5`.
  - Credits to Exchange: `MAX_CREDIT` 200,000, `SLICE_MAX` 1,000.
- **Getters.**
  - Registry, Attest, Tally and Gov: compact JSON with keys in a fixed order.
  - Token, Mint, Custody, Bonds and Exchange: `|`-separated text with the same fields in the same order, several records joined by `\n`; no module they list may `require` `Json` (S15, spec 9.6 §5.2).
  - Every revision-8 getter keeps its name and fields in the contract that now holds its data.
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
   - Pinned in Task 6: `CertTest.testFieldsCanonicalOnly` and the matrix check `noncanonical`; the four types of revision 9.6 join both in Task 9.
2. **The same certificate twice in one block, before the genesis, or with an older `seq`.**
   - Expected: the second submission answers `done` with the state unchanged; a certificate before the genesis throws `state`; an older `seq` throws `done`.
   - Pinned in Task 6: matrix checks `replay_same_block`, `before_genesis` and `superseded_seq`, run by every row that declares them.
3. **Bridge addresses as user arguments.**
   - Inputs: the `EXCHANGE` zero key, or any of the nine contract addresses, used as a transfer `to`, a spender, a `csReturn`, a `creditsTo`, a mint `to` or a `newCreditsAddress`.
   - Expected: each is refused `address`, because csUSDC or CS sent there could never move again (a mint to a genesis address skips the conversion instead, N8).
   - Pinned in:
     - Task 15, `test_transfer_to_bridge_contract_refused`;
     - Task 12, `test_csreturn_bridge_address_refused`;
     - Task 18, `test_migrate_new_address_bridge_refused`;
     - Task 24, `test_apply_csreturn_bridge_address_refused`;
     - Task 20, `test_conversion_skipped_to_each_genesis_address`.
4. **Exact hour, day and epoch boundaries, and block times equal or going back across calls.**
   - Expected: a slice, a band day, a snapshot or an epoch close happens exactly once per period; a `VaultView` for the previous hour is accepted at the first millisecond of the next; a `BandDay` for yesterday is accepted until the last millisecond of today.
   - Pinned in:
     - Task 17, `test_slice_once_per_hour_same_and_regressing_time`;
     - Task 14, `test_vault_view_hour_boundary`;
     - Task 11, `test_band_day_today_or_yesterday_at_utc_midnight`;
     - Task 31, `test_close_accounting_at_epoch_boundary`;
     - Task 8, `CoreTest.testSnapshotOncePerHour`.
5. **Lists at their cap and one beyond.**
   - Inputs: payloads of 4,096 and 4,097 B; 64 and 65 signatures; 64 and 65 debits; 64 and 65 payout wallets; 16 and 17 payees; 16 and 17 reserve entries; 64 and 65 voided debit ids.
   - Expected: the cap applies, and one more throws `limit` before any change.
   - Pinned in:
     - Task 6, `CertTest.testPayloadAndSignatureCaps`;
     - Task 18, `test_debits_range_64_and_65`, `test_void_shortfall_64_and_65_ids`;
     - Task 11, `test_payout_part_64_and_65_wallets`;
     - Task 31, `test_payees_16_and_17`;
     - Task 14, `test_reserve_list_16_and_17`.
6. **The trust boundaries of revisions 9.6 to 9.8.**
   - Inputs: a `FalseClaim` at `T` below the majority (N = 14); a `FalseClaim` or `slashUnbound` against an inert bond or an unbound key; a hijacked first-wave genesis followed by `FalseClaim` and `SignerSet`, also one whose set 0 names a founder's real key (spec 9.8, review N-1); a refused `FalseClaim` followed by 300 others (review N-3); a `BondClear` one signature below `ceil(2N/3)`; a `BondClear` of an earlier `exitNonce` or with a non-canonical `at`; a self-proof; an appealed slash with and without `uphold`; a reserve payout above the free reserve; a `BandDay` one tick beyond the ratchet or the 10⁶ cap; a `MintOrder` above a hard cap, beyond Token's window, or pending at the block.
   - Expected: each refused (`signature`, `state`, `cap` or `limit`, never `done` for an unapplied order) or, for the self-proof, a slash without a prover share; the appealed slash returned at 60 days without `uphold`; the pending order credited in full.
   - Pinned in: Task 12 (`test_hijacked_genesis_reaches_only_its_own_bonds`, `test_stranger_genesis_naming_founder_does_not_lock_founder_bond`), Task 13 (`test_false_claim_majority_n14`, `test_refused_false_id_blocks_nothing`, `test_self_proof_still_slashes_no_share`, `test_false_claim_unbound_or_inert_refused_state`), Task 14 (`test_bond_clear_two_thirds`, `test_bond_clear_earlier_exit_releases_nothing`, `test_bond_clear_at_canonical`, `test_appeal_returns_after_60_days_unless_upheld`, `test_payouts_capped_at_free_reserve`), Task 11 (`test_band_day_ratchet_edges`), Task 15 (`test_mint_order_hard_caps`, `test_mint_order_beyond_window_limit_not_done`, `test_mint_order_pending_at_block_credited_in_full`).

---

## Decisions taken by this plan

The spec leaves these open; each is the smallest choice consistent with it. Task 5 folded the items marked SPEC-AMEND into spec revision 9.4; revision 9.6 folded the re-partition study.

1. **Source layout.**
   - **Modules.** Modules live under `contracts/credits/src/{lib,shared,token,mint,custody,bonds,exchange,registry,attest,tally,gov}/`. Each file holds one or more nested classes at 4-space indent, with a header:
     - `//! module: <Name>`;
     - `//! requires: <Module> ...`;
     - `//! consts: <NAME> ...`.
   - **Outer files.** Each contract has `src/<contract>/Outer.java` with one marker line `    //@MODULES`.
   - **Manifest.** `contracts/credits/manifest.json` lists, per contract, its outer file, its modules in order, `"forbid"` (modules it must not include, transitively: every text-getter contract forbids `Json`), `"types"`, `"wave"` and, until its bounds task, `"bounds": "pending:T<n>"`.
   - **Assembler.** `tools/assemble.py` writes `gen/<Contract>.java`, pruned (Decision 23). It fails on:
     - a missing required module;
     - a missing constant;
     - a forbidden module;
     - a pruned output that does not compile or that drops a serialized member.
   - **Committed output.** `gen/` is committed, so the pointer path names reviewable text. `assemble.py --check` regenerates into a temporary directory and fails on any byte difference.
   - **Test aggregate.** The test-only aggregate `gen/CsUsdcLib.java` holds every `lib` and `shared` module and is not pruned.
   - **Errors.** `lib/Err.java` (`static IllegalStateException err(String prefix, String detail)`) is required by every module that throws (N2).
2. **Legacy freeze.**
   - `CsUsdcBridge.java`, its README and its tests move unchanged to `contracts/credits/legacy/`, keeping their relative paths. Nothing there is edited.
   - CI runs the legacy jobs only on `workflow_dispatch` with `legacy: true`.
3. **Compile-time constants.**
   - Which contract declares which:
     - `EVM_CHAIN_ID` (long, 137) and `USDC_TOKEN` (string): every contract.
     - `REGISTRY_KEY` (base58): the eight contracts other than Registry.
     - `SET0_HASH` (`0x` + 64 hex): the seven of wave 2 (Token, Mint, Custody, Exchange, Attest, Tally, Gov).
   - The placeholders in `gen/` are `""`. A contract whose `REGISTRY_KEY` or (second wave) `SET0_HASH` is empty refuses every `Genesis` with `state`, and `build.py --deploy` refuses to build it.
   - The pointer lists only the declared constants (S19). `verify_deploy.py` re-applies them to `gen/<C>.java` at the commit and compares.
4. **Deploy size.**
   - `tools/deploy_tx.py` builds the real deploy transaction: the pointer source, the `byteCodeObjects` sorted by class name, `hashState ""`, `lang 0`, and the contract's `tokenStandard`.
   - It reports two sizes: the Thrift-binary `api.Transaction`, and the node's byte stream (the signed payload of the legacy `smart_transaction` plus the 64-byte signature). Task 3 calibrated both and found that the node checks only the stream; the gate is on the stream (`deploy_stream`).
5. **Numeric codes.**
   - **Contract ids** (`RelayerFlag.source`, `Participation.source`, the digest order of spec §7.6): 1 Token, 2 Custody, 3 Exchange, 4 Registry, 5 Attest, 6 Tally, 7 Gov, **8 Bonds, 9 Mint** (revision 9.6; the existing ids keep their values).
   - **Decision kinds:** 1 `param`, 2 `admitVersion`, 3 `retireVersion`, 4 `price`, 5 `cap`, 6 `gasParams`, 7 `minDeposit`, 8 `bond`, 9 `block`, 10 `migration`, 11 `conflict`, 12 `reserve`, 13 `voidShortfall`, 14 `bondRelease`.
   - **Decision targets** (revision 9.6): `param` to the holder of the key (Token: `bridgeFee`, `minWithdrawal`, `swapFee`; Mint: `bridgeFee`, `minDeposit`, `conversionRate`/`Min`/`Max`, `swapFee`; Custody: `creditsConfirmations`; Attest: the delegation keys; Tally: `ownerShare`); `admitVersion`, `retireVersion` to Registry, Attest, Tally; `minDeposit`, `conflict` to Mint; `bond`, `reserve`, `bondRelease` to Bonds; `block` to Token, Mint, Bonds, Registry, Attest, Tally; `migration`, `voidShortfall` to Token; `price`, `cap`, `gasParams` to no Credits contract. Exchange and Gov receive no `Decision`.
   - **Flag reasons:** 1 participation, 2 conditions, 4 divergence, 8 orphans, 16 unfounded. **Allowed pairs:** Token 16; Mint 8; Attest 2; Tally 1, 4.
   - **Statuses:** `RS_*` as built (0 Applied … 7 Cancelled).
6. **`relay` wire format.**
   - **`fields`:** the struct's values after `bridge`, which the target fills itself. They are `|`-separated and must be canonical:
     - integers: decimal, no sign, no leading zero, `uint64` at most `Long.MAX_VALUE`;
     - `bytes32` values, hashes and Credits keys: `0x` + 64 lowercase hex;
     - addresses: `0x` + 40 lowercase hex;
     - bool: `1`/`0`;
     - `uint256` amounts: 10⁻⁶ units.
   - **`payload`:** at most 4,096 B, following the spec's payload formats. Amounts there are decimal with 6 decimals, including the `ExchangeDebits` amount (N7). Its `keccak256` (UTF-8) must equal the struct's `payloadHash`. `MintOrder`, `FalseClaim`, `BondClear` and `BandDay` carry none.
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
   | `FalseClaim` | falseId (a 2,048-bit done-set in Bonds, spec 9.8) |
   | `BondClear` | `nodeWallet:exitNonce` |
   | `BandDay` | day |
   | `MintOrder` | depositId |

   - `getCertDone` answers `none`, `applied` or `pending <time>`; on a channel target exactly one of `none`, `pending <time>`, `applied`, `late`, `received`, `stale` (Decision 18, spec §7.11).
   - These throw `state`:
     - a type not listed for the contract;
     - any type other than `Genesis` (and Registry's `BootstrapConditions`) before the genesis;
     - `relay("Mint", …)`, since `Mint` arrives only through Mint's `mint` (N15).
8. **Record leaves** (R3, SPEC-AMEND; revision 9.6).
   - **Token burn:** `hashStruct(Burn)` of the record as created.
   - **Token credit:** `hashStruct(ExchangeCredit)` of the record as created, residual excluded.
   - **Exchange debit:** `keccak256(pad32(debitId) ‖ pad32(creditId) ‖ pad32(kind) ‖ wallet32 ‖ pad32(units))`.
   - **Mint order:** `hashStruct(MintOrder)`. **Custody false claim:** `hashStruct(FalseClaim)`.
   - **Custody withdrawal:** `hashStruct(Claim)`, unchanged; Custody alone keeps bucket and fold roots, through `lib/Roots` (S6), computed when the bucket's last id is created.
   - Token and Exchange keep no roots (spec 9.6 §3.3 item 37): their leaves serve the channels and the relayers' archive check of a replayed record. An open credit stays in the open table until it settles.
   - The same leaves are the `recordHash` of the channel checksums (Decision 18).
9. **`bindUpdate` and `leaveBond` name the node wallet** (SPEC-AMEND), in Bonds since revision 9.6:
   - `bindUpdate(nodeWallet, evmSigner, csReturn, nonce, walletSig, signerSig)`;
   - `leaveBond(nodeWallet, nonce, walletSig)`.
   - `signerSig` may be `""` only for a `csReturn` change on the bound current key: Registry's `setRelayerReturn` carries `walletSig` alone.
   - `shared/Bind` takes `creditsContract` as a parameter (N3): `REGISTRY_KEY` in Bonds, the contract's own address in Registry.
10. **`swapFee` lives in Token and in Mint** (R2 as amended by spec 9.6).
    - Token charges `max(swapFee × amount, 0.05)` on every `toExchange` (P2 with R1).
    - Mint charges `ceil6(swapFee × budget)` on each conversion budget into the `MintOrder` fee (spec §5.5b).
    - Exchange charges no swap fee on any kind and records no debit of kind 2 from revision 9.6 (the kind stays in the payload format).
    - A `param` decision on `swapFee` or `bridgeFee` goes to both Token and Mint. `conversionMax` lives in Mint only; Token and Exchange check `CONVERSION_MAX_HARD`.
11. **R1 in Token.**
    - `toExchange` refuses `limit` in three cases: the caller already has 8 open credits; 768 or more credits are open and the caller already has one open; 1,024 credits are open.
    - Kinds 1 (from a mint order) and 2 use any free slot up to 1,024: a mint order never fails, and its conversion goes to `net` at 1,024.
12. **Bridge addresses refused** (Review Focus 3).
    - Token refuses `address` for a `to`, a spender or an owner equal to any of the nine genesis addresses or the zero key; a mint order whose `to` is `EXCHANGE` or zero.
    - Registry and Bonds refuse a `csReturn` equal to their own address always, and to any genesis address once linked.
13. **`getGenesis()`** returns `0x` + `hashStruct(Genesis)` of the applied genesis (`""` before). It is the same in all nine contracts.
14. **Flags and participation sources.**
    - Token (16), Mint (8), Attest (2) and Tally (1, 4) expose `getFlag(String nodeWallet, int reason)`: `seq|on|at` in Token and Mint, `{"seq","on","at"}` in Attest and Tally.
    - Each source draws every flag `seq` from **one monotonic counter per source contract**, so an entry evicted and re-created continues above every value used before (S1).
    - A flag never refuses a user call: when the flag table is full the change waits for room (`Flags.room`/`trySet`, Task 8 ruling); every flag source task has a flag-room test.
    - Mint and Attest expose `getParticipation(long epoch)`: the exact `Participation` payload text.
    - Relayers re-derive these facts before signing (M2).
15. **`RelayerFlag` `off` at a majority.** The §5.4 table and M1 win over §5.5.3 (SPEC-AMEND).
16. **Tally's small parts.** A payee entry below 1,000,000 ppb (0.001 of the pot) merges into the relayer's `csReturn` entry (N12).
17. **CI layout** (`contract.yml`).

    | Job | What it runs, and when |
    |---|---|
    | `assemble` | Regenerates and prunes `gen/` and compares; runs `test_prune.py` and, from Task 38, `check_interface.py`. |
    | `size` | Per contract: gate at 100,352 B (`to_byte_stream`), report against 90,000 B on the pruned `gen/`. |
    | `reproducible` | Builds on two runner images and compares. |
    | `unit` | Matrix: `lib` and the nine contracts. |
    | `harness` | Matrix: the nine contracts plus `multi`, on both jars, traces compared. |
    | `bounds` | Changed contracts, from `git diff` of `gen/<C>.java`, `tests/bounds/<c>.py` and `perf_bounds.py` (S17); contracts still marked `"bounds": "pending:T<n>"` are printed as pending, never silently skipped. |
    | `network` | Dispatch with `network: true`, and `main`. |
    | `deploy-probe` | Dispatch only. |
    | `legacy` | Dispatch only. |

    - **`bounds`:** all contracts run when `github.event.before` is zero or unknown, and on `main`. The dispatch input `bounds` takes a contract name, `all`, or `all-heap` (Task 36, same job, N9). `needs: [harness]`, timeout 240. The controller batches pushes that change `lib` or `shared`.
    - **`shrinker-probe.yml`:** dispatch only.
18. **Channel checksums** (owner decision 2026-12-11, N16; accumulator form by the controller's ruling of the same day; spec §5.2, §7.6, §7.11, I29).
    - **Module.** `lib/Chan.java`:
      - `Chan` keeps `long count` and a 256-bit `acc` (`byte[32]`, big-endian). `add(byte[] channelId, byte[] recordKey, byte[] recordHash)` sets `acc = (acc + uint256(keccak256(channelId ‖ recordKey ‖ recordHash))) mod 2^256` and increments `count`. `channelId = keccak256(UTF-8 channel name)` (a constant per end), `recordKey = keccak256(UTF-8 key text)`.
      - Addition is commutative, so equal `(count, acc)` means the same set of records whatever the order: a reorder never alarms, re-sending the missing records repairs a gap, and a missing, extra or forged record is detected. Every end is 32 B plus a counter, plus the `seq` mask at superseding targets.
      - `SeqWin` (≈ 40 B) is the dedup state of a superseding target (`statuses`, `flags.<source>`) and of `decisions.<target>` over `proposalId`: a received watermark with a 256-bit mask above it. `boolean first(long seq)` answers whether the value is received for the first time; below the window it answers false. Its result feeds `Chan.add` only: **`SeqWin` governs counting, never application**. Whether a status, flag or decision is applied is decided exactly as before, by the per-subject `seq` (`statusSeq`, N7, the mirrors; the per-`(source, nodeWallet, reason)` flag `seq`; the per-`(kind, key)` decision `seq`).
    - **First receipt.** A target adds a record the first time it accepts a valid certificate of that key: applied, `pending`, or counted without being applied (a superseded status or flag, a record it ignores such as a status for a node wallet it holds nothing for, a `FalseClaim` for a released or slashed bond). A void debit is added (its range was applied); a replacing decision on its own arrival; a `Payout` part once, not on the relays that retry its pending entries. A `done` for a key already received adds nothing. Strict and window channels know first receipt from their watermark and window, keyed channels from their done-sets, superseding channels from `SeqWin`.
    - **Keyed done-sets that evict.** `decisions.<target>` keeps its received proposal ids in a `SeqWin` over `proposalId`; `payouts` keeps the parts of Exchange's open epochs.
    - **`getCertDone` on a channel target** answers exactly one of `none` (not received, still appliable or countable: relayers re-send it), `pending <time>`, `applied`, `late` (applied when it arrived but below the window then, so not counted; never re-sent), `received` (counted, not applied; never re-sent) and `stale` (never applied nor counted; never re-sent).
    - **Debits.** Keyed by `debitId` in the channel but by the range's `fromId` as a certificate: missing records come from the counter gap, re-sent only as the archived ranges, exactly as signed (N3).
    - **Where they show.** `@Getter getChannels()`: one entry per channel end in the fixed table order, `channel`, `role`, `counter`, `acc`; JSON `[{"channel","role","counter","acc"}]` in Registry, Attest, Tally and Gov, `channel|role|counter|acc` lines in Token, Mint, Custody, Bonds and Exchange. The hourly snapshot (`Snap`) appends a `count` word and an `acc` word per end. The digest of §7.6 covers all nine contracts in contract-id order (Decision 5).
    - **Alarm.** Relayers compare a source end with each target end. Equal counters with different `acc`, or a counter gap older than the relay SLA, raise an alarm. Nothing is refused.
    - **Relayer duty.** Relayers relay every change of a superseding channel (`RelayerStatus`, `RelayerFlag`), not only the latest per subject; they re-send the keys a target lacks. No submission order is required.
    - **Cost.** About 32 B of state per channel end, plus `SeqWin` (≈ 40 B) at each superseding target, and under 1 KB of code per contract; the projections include it.
    - **Channel tests.** Every channel's test in its source or target task checks, through `certs.check_channel`, that the end equals `certs.acc` of its records and that: (a) the same records added in another order give the same `(count, acc)`; (b) a withheld record shows as a counter gap and its re-send repairs it; (c) on a superseding channel, a superseded record is counted once and a repeat of it adds nothing.
    - **Channel table** (spec 9.6 §7.11; key text, then `recordHash`, in brackets; 59 ends in all):

      | Channel | Source → targets |
      |---|---|
      | `mints` | Polygon deposits → Mint, target end only [`depositId`; `hashStruct(Mint)`] |
      | `mintOrders` | Mint → Token [`depositId`; `hashStruct(MintOrder)`] |
      | `burns` | Token → Custody [`withdrawalId`; `hashStruct(Burn)`] |
      | `credits` | Token → Exchange [`creditId`; `hashStruct(ExchangeCredit)`] |
      | `debits` | Exchange → Token, per debit [`debitId`; Decision 8 leaf] |
      | `sets` | Registry → Token, Mint, Custody, Bonds, Exchange, Attest, Tally, Gov; from nonce 1 [`nonce`; `Members.hashStruct`] |
      | `falseClaims` | Custody → Bonds [`falseId`; `hashStruct(FalseClaim)`] |
      | `slashes` | Bonds → Registry, Gov [`slashId`; `hashStruct(Slashed)`] |
      | `statuses` | Registry → Bonds, Attest, Tally [`nodeWallet:seq`; `hashStruct(RelayerStatus)`] |
      | `flags.<source>` | Token, Attest, Tally, Mint → Registry [`source:nodeWallet:reason:seq`; `hashStruct(RelayerFlag)`] |
      | `conditionsDays` | Attest → Registry [`day`; `hashStruct(ConditionsDay)`] |
      | `voteOutcomes` | Tally → Registry [`relayerId:voteStart`; `hashStruct(VoteOutcome)`] |
      | `participation.<source>` | Attest, Mint → Tally [`epoch:source`; `hashStruct(Participation)`] |
      | `payouts` | Tally → Exchange [`epoch:part`; `hashStruct(Payout)`] |
      | `decisions.<target>` | Gov → each of Token, Custody, Registry, Attest, Tally, Bonds, Mint, one source end per target [`proposalId`; `hashStruct(Decision)`] |

      Out since revision 9.5: `flags.custody`, `participation.token`, `decisions.exchange`. `Genesis`, `BootstrapConditions`, `VaultView`, `Payees`, `BandDay` and `BondClear` have no channel.
19. **Size stop rule** (S8, S9; owner decisions 2026-12-11 and 2026-12-12, spec 9.6 §5.15).
    - **Constants.** Byte-code target **90,000 B** per contract (`-g:none`, no shrinker), measured on the committed, **pruned** `gen/` file. Deploy gate **100,352 B** (98 KiB) on `deploy_stream`; the node refuses above 102,400 B (Task 3).
    - **Report.** At the end of every task that changes a contract's `gen/` file, including changes to shared modules, `build.py --report` is run for each changed contract and recorded in the README, with the projection.
    - **Projection.** The measured byte code plus the spec §5.15 estimate of the rules still to build, plus 1 KB for channels. A projection above 90,000 B is only a **warning** to the controller.
    - **Levers.** Above 90,000 B *measured*, the implementer applies the feature-neutral levers without the owner:
      1. the pruner (lever 1) is always on from Task 8b; if it misses a reachable-only member, fix the pruner, not the contract;
      2. merging lib classes (`Cert` + `Members` + `Done` + `Seqs`; `Enc` + `Eip712` + `Keccak`; `Chan` + `SeqWin` + `Snap`; about 2–3 KB), unless Task 8b already did;
      3. shorter error details and getter keys; merged small nested classes.

      Inline string concatenation (`-XDstringConcat=inline`, 0.9–2.8 KB measured) changes the pinned build command, so it needs the owner; so does a "genesis-lite" for the second wave.
    - **Stop.**
      - If a contract's **measured** byte code is still above 90,000 B after the levers, execution stops and the owner decides.
      - Moving a getter-only view and any feature move or cut need the owner (N13). The study's feature cuts are listed per contract in spec §5.15 (Token: allowances that throw, the vault view to Mint; Gov: no parameter validation).
    - **Expected sizes** (spec 9.6 §5.15, KB of pruned byte code, central and range): Custody ≈ 61, Mint ≈ 63, Bonds ≈ 77.5 (raw ≈ 85–89: the pruner is required), Token ≈ 84.5 (78–90), Exchange ≈ 85 (79–91), Registry ≈ 80–85, Attest ≈ 82, Tally ≈ 84–89, Gov ≈ 83. The Token and Exchange figures include lever 2 and L6; without L6 add 1–3 KB. **Exchange and Bonds are ported first** (Tasks 9 and 12) as the size probes; Token next.
    - **CI flag.** The `size` job flags any contract above 90,000 B and fails any non-test contract above 100,352 B.
20. **Pause** (S7; revision 9.6). Only Token pauses: `token/Pause` (one level, from the Task 9 WIP's `shared/Pause`) and `token/PauseFull` (the second level, the 72 h expiry, the renewal by a further distinct pauser). There is no `mint-mismatch` full pause: Mint's `mismatch` stops orders, and the relayers pause Token.
21. **Bonds `bondAmount` only from kind `bond`** (S2): two thirds, applied at once. Bonds has no `param` key (`param` throws `state`); Custody's `param` holds `creditsConfirmations` only.
22. **Threshold plumbing** (N4, N6).
    - `Decisions.Target.threshold(int kind, String key, int n)` takes the member count. Registry passes the size of its latest recorded set.
    - Registry calls `Genesis.check` with its own key and its recorded set-0 hash.
    - `block` applies at once, also in a paused target; every block target answers a risk class for `Target.risk(9, "")` (Task 7 carry).
    - Gov lists no `Decisions` module: it is a decision source only.
23. **The source-level pruner** (Task 8b; spec 9.6 §5.15).
    - **What it keeps.** The roots: every `public` method of the outer class (the contract's API, `payable`, the `@Getter`s, the token-standard methods), the outer constructor, every method that implements an interface method or overrides a library method the contract's classes reach (`Decisions.Target`, `Comparable`, `Serializable` hooks), static and instance initialisers; for every class that is stored in state (`Serializable`), every field and `serialVersionUID`. From the roots it follows `javap -c -p` of the first, unpruned compile: invocations, field reads and writes, constants, `new`, class literals.
    - **What it drops.** Every other method and field, and every nested class that becomes empty and unreferenced, from the generated `gen/<Contract>.java` text, never from `src/`. Modules stay identical in `src/`; only the generated file differs per contract.
    - **What it checks.** The pruned file compiles; a second prune of it changes nothing (fixed point); the serialized form of every stored class equals the unpruned one (the Task 4 `Uids` helper). `assemble.py --check` compares against the pruned output.
    - **Not a shrinker.** No bytecode is rewritten, renamed or optimised: the pruned source is plain Java, committed and reviewed, and `javac` compiles it. The deploy pointer hashes the pruned file.
24. **Choices inside the four certificates of revision 9.6** (spec §5.4, §5.5b, §5.6.4, §5.7.3).
    - **`FalseClaim`.** Custody accepts a proof only for a key of its `signerHistory` (every key of its copy since set 0, ≤ 2,048, with its node wallet; it cannot fill, Registry registers at most 2,048 keys) and records one false claim per key; it refuses a prover equal to the key's node wallet. Bonds slashes a **locked** bond on arrival; if the prover is the node wallet or its `csReturn`, the whole bond stays in the reserve (a self-proof must not stop the slash). For a key Bonds has not bound, or an inert bond, Bonds refuses `state` (not recorded, relayed again: review M-1); for a released or slashed bond it answers `received`. The slash keeps its `falseId` for the watchdog's reverse check (review H-1). **Bonds' replay key** (spec 9.8, review N-3): a done-set of 2,048 bits over `falseId` (256 B; `falseId ≥ 2,048` throws `cap`), no watermark and no window, since Custody records at most one false claim per key of its 2,048-key history: a refused id holds back nothing.
    - **Appeal and automatic return** (revision 9.7, review H-1, owner option (b)). `appeal(slashId, evidenceHash)` in Bonds within 30 days of `slashedAt`; `returnSlash(slashId)` pays what is left of the slash (prover share included) to `csReturn` from `appealAt + 60 days` unless a `reserve` decision of value `uphold` (key the `slashId`, spec 9.8 review L-b; two thirds, applied at once) arrived first. Payouts: the free reserve is `slashReserveCs` less unpaid prover shares less the leftovers of slashes under appeal and not upheld; every payout is capped at it at payment time; `reimburse` lowers leftovers oldest first, never below an unpaid prover share, never a slash under appeal (review M-6).
    - **Inert bonds** (revision 9.7, review C-1; revision 9.8, review N-1). Only the bonds of the set-0 members whose set-0 key is **among the genesis signatures Bonds recovered** and bonds their owner locked with `lockBond()` are reachable by certificates (a set-0 member that did not sign is inert and listed `unbonded` until `lockBond()`); every other bond is inert: never locked by membership, `FalseClaim`/`slashUnbound` refused `state`, `RelayerStatus` updates only `statusSeq`, withdrawable at any time.
    - **`BondClear`.** `BondClear(bytes32 bridge,bytes32 nodeWallet,uint64 exitNonce,uint64 at)` (revision 9.7, review H-2: `throughWithdrawalId` dropped); key `(nodeWallet, exitNonce)`; `at` canonical = `ceilHour(max(exitAt, removedFromVaultAt) + 30 days + Σ closed pause lengths the node wallet started on Token and the vault while its bond was bound)`; Bonds applies it only for the bond's own last `exitNonce`, with `max(exitAt, removedFromVaultAt) + 30 days ≤ at ≤ now`, the vault view `signerNonce ≥ exitNonce`, not slashed. `withdrawBond` of a former member's locked bond and an early `bondRelease` need it; the final release and inert bonds do not.
    - **`BandDay`.** Exchange checks `ref` within `held.ref × [(1 − BAND_DOWN_MAX)^d, (1 + BAND_UP_MAX)^d]`, never below 0.000001 nor above 10⁶, and `floor`, `ceil` within `[ceil6(ref × 0.8), ref]` and `[ref + 0.000001, floor6(ref × 2)]`; the accumulator keeps four thresholds (10, 100, 1,000, 10,000 csUSDC) for today, yesterday and the day before (three days, spec 9.8 review L-a: a `BandDay` for yesterday reads the day before) and, per threshold, the last qualifying day. The relayers' value is the pure function of spec §5.7.3 (review M-7).
    - **`MintOrder`.** Mint's order is `fee = bridge + swap`, `conversion = budget − swap`, `net = amount − bridge − budget`; Mint keeps 1,024 orders (review H-3). Token checks `MAX_DEPOSIT`, `MAX_ORDER_FEE` = 2 csUSDC, `CONVERSION_MAX_HARD`, `to` and the pause; it refuses `limit` (never `done`) beyond its window; **while blocked it credits the whole amount to `to`** (review C-2).
25. **Token's debit backing** (revision 9.7, review M-4, M-5). A debit is paid only when `EXCHANGE − Σ residuals of the other open credits ≥ amount` (Token keeps `Σ residuals` as a counter); otherwise the range is refused `limit` and counted as a shortfall; `voidShortfall` voids named debit ids and writes off their amounts from their credits' residuals (total kept in `getShortfalls()`); `EXCHANGE` is exempt from the dust sweep and the holder rules.

## Cross-plan interfaces

- **Consumes from the vault plan, unchanged:**
  - `testvectors/eip712.json` (vault domain, `SignerSet`, `Claim`);
  - the vault's `SignerSet` rule (2–64 members, sorted, nonce + 1);
  - `creditsContract` = Custody's key (Custody is in the second wave, deployed before the vault);
  - `tools/vectors/verify_eip712.py`. It is extended only additively (N1): its checks of `eip712.json` and `bind.json` stay byte-identical.
- **Produces for the relayer plan** (`docs/superpowers/plans/2026-12-11-relayer.md`, updated for revision 9.6):
  - every method and getter of the Interfaces blocks;
  - the certificate catalogue (21 types), the channel table (Decision 18), the key strings (Decision 7) and the leaves (Decision 8);
  - `testvectors/certs.json` (Task 6; the four new types in Task 9);
  - `tools/build.py`, `tools/deploy_tx.py`, `tools/verify_deploy.py`;
  - `tests/relay/sim.py`, the reference ordering of relays and the reference `BandDay` and `BondClear` computations;
  - the variant `EVM_CHAIN_ID=31337L` plus the test bond constants (Task 12);
  - the carries of Task 38.
- `testvectors/bind.json` keeps its generator. `Bind` and `Leave` are unchanged (`creditsContract` = Registry's key).

---

## Certificate catalogue (referenced by every task)

| Type string (EIP-712, cert domain unless noted) | Payload | Targets | Threshold | Key, order |
|---|---|---|---|---|
| `SignerSet(uint64 nonce,address[] signers,bytes32[] nodeWallets,address[] evmWallets,address[] foundersToAdd,bool freezeFounders)` (vault domain) | `signer:nodeWallet:evmWallet,...` | Token, Mint, Custody, Bonds, Exchange, Attest, Tally, Gov | `T` of set `n` | `n+1`, strict |
| `Genesis(bytes32 bridge,bytes32 token,bytes32 custody,bytes32 exchange,bytes32 attest,bytes32 tally,bytes32 gov,bytes32 bonds,bytes32 mint,bytes32 rewards,address vault,bytes32 initialSetHash,uint256 cap,uint256 dailyCap,uint256 conservativePrice,uint64 t0,bytes32 versionsHash)` | `signer:nodeWallet:evmWallet,...\|v1,v2,...` | all nine | > half of set 0 | once |
| `VaultView(bytes32 bridge,uint64 hour,uint256 userUsdc,uint64 nextDepositId,uint256 cap,uint256 dailyCap,uint64 signerNonce,bool withdrawOnly,uint64 blockedDepositId)` | — | Token, Mint, Bonds | `T` | newer hour; current or previous |
| `Mint(bytes32 bridge,uint64 depositId,bytes32 to,uint256 amount,uint64 maxCsPrice,bytes32 evmTxHash)` | — | Mint (`mint` only) | `T` | window 256 |
| `Burn(bytes32 bridge,uint64 withdrawalId,uint8 kind,bytes32 from,address to,uint256 amount,bytes32 creditsTo,address fallback)` | — | Custody | majority | strict |
| `ExchangeCredit(bytes32 bridge,uint64 creditId,uint8 kind,bytes32 wallet,uint256 amount,uint64 price)` | — | Exchange | majority | window 256 |
| `ExchangeDebits(bytes32 bridge,uint64 fromId,uint64 toId,bytes32 payloadHash)` | `debitId:creditId:kind:wallet:amount,...` | Token | `T` | strict, ≤ 64 ids |
| `Slashed(bytes32 bridge,uint64 slashId,bytes32 nodeWallet,address signer,uint64 slashedAt,bytes32 prover,uint256 reserveCs)` | — | Registry, Gov | majority | once |
| `RelayerFlag(bytes32 bridge,uint8 source,uint64 seq,bytes32 nodeWallet,uint8 reason,bool on,uint64 at)` | — | Registry | majority | `seq` per `(source,nodeWallet,reason)` |
| `RelayerStatus(bytes32 bridge,uint64 seq,uint64 relayerId,bytes32 nodeWallet,uint8 status,bytes32 csReturn,uint64 voteStart,uint64 voteEnd)` | — | Bonds, Attest, Tally | majority | `seq` per `nodeWallet` |
| `ConditionsDay(bytes32 bridge,uint64 day,bytes32 payloadHash)` | `relayerId,...` | Registry | `T` | once |
| `VoteOutcome(bytes32 bridge,uint64 relayerId,uint64 voteStart,bool passed,uint64 passedAt)` | — | Registry | majority | once |
| `BootstrapConditions(bytes32 bridge,uint64 day,bytes32 payloadHash)` | `relayerId:DTFB,...` | Registry | Bootstrap rule | today/yesterday, idempotent |
| `Participation(bytes32 bridge,uint64 epoch,uint8 source,bytes32 payloadHash)` | `nodeWallet:done:expected,...` | Tally | majority | once |
| `Payees(bytes32 bridge,uint64 epoch,bytes32 nodeWallet,bytes32 payloadHash)` | `wallet:amount,...` (whole CS, ≤ 16) | Tally | `T` | once |
| `Payout(bytes32 bridge,uint64 epoch,uint32 part,bytes32 payloadHash)` | `wallet:ppb,...` (≤ 64) | Exchange | `T` | once (pending until paid) |
| `Decision(bytes32 bridge,uint64 proposalId,uint8 kind,uint64 seq,bytes32 keyHash,bytes32 valueHash,uint64 executedAt)` | `key\|value` | per kind (Decision 5) | majority or `ceil(2N/3)` | once; `seq` per `(kind,key)` |
| `FalseClaim(bytes32 bridge,uint64 falseId,address signer,uint64 withdrawalId,bytes32 claimHash,bytes32 prover,uint64 provedAt)` | — | Bonds | majority | done-set 2,048 (spec 9.8) |
| `BondClear(bytes32 bridge,bytes32 nodeWallet,uint64 exitNonce,uint64 at)` | — | Bonds | `ceil(2N/3)` | once per `(nodeWallet, exitNonce)` |
| `BandDay(bytes32 bridge,uint64 day,uint64 ref,uint64 floor,uint64 ceil)` | — | Exchange | majority | newer day; today or yesterday |
| `MintOrder(bytes32 bridge,uint64 depositId,bytes32 to,uint256 net,uint256 fee,uint256 conversion,uint64 maxCsPrice)` | — | Token | `T` | window 256 |

The first 17 keep their `Cert.C_*` indexes 0–16; the four of revision 9.6 are appended as 17 `FalseClaim`, 18 `BondClear`, 19 `BandDay`, 20 `MintOrder` (Task 9).

## File structure

| Path | Responsibility |
|---|---|
| `contracts/credits/manifest.json` | Contract → outer file, modules in order, forbidden modules, `"types"` it accepts or emits, `"wave"`, `"bounds"` exemptions |
| `contracts/credits/src/lib/` | `Err`, `Amt`, `Enc`, `Recs`, `Keccak`, `Secp`, `Eip712`, `Claims` (Custody only), `Json` (Registry, Attest, Tally, Gov only), `Merkle`, `Roots` (Custody only), `Cert` (with `Members`, `Done`, `Seqs`), `Copy`, `Budget`, `Decisions`, `Core`, `Chan` |
| `contracts/credits/src/shared/` | `Bind` (Registry, Bonds), `Emit` (Bonds, Exchange), `VaultView` (Token, Mint, Bonds), `Flags` (Token, Mint, Attest, Tally), `Tallies` (Attest, Tally), `Mirror` (Attest, Tally) |
| `contracts/credits/src/<contract>/` | That contract's modules and `Outer.java`, for `token`, `mint`, `custody`, `bonds`, `exchange`, `registry`, `attest`, `tally`, `gov` |
| `contracts/credits/gen/` | Generated, pruned `CsUsdc*.java` (nine), `CsUsdcLib.java` and `CsUsdcProbe.java` (tests, not pruned) |
| `contracts/credits/tools/` | `assemble.py`, `prune.py` (Task 8b), `build.py`, `deploy_tx.py`, `verify_deploy.py`, `jdk.lock` |
| `contracts/credits/legacy/` | Frozen `CsUsdcBridge.java`, README, tests |
| `contracts/credits/tests/unit/common/` | `UnitTests`, `Check`, `Keys`, `TestJson`, `BudgetSupport` |
| `contracts/credits/tests/unit/{lib,<contract>}/` | Per-module tests; `StateBudgetTest` per contract |
| `contracts/credits/tests/{unit.sh,stubs/,variants.py,compare_traces.py,test_prune.py}` | Unit runner, API stubs (built into `stubs-classes`), variants, trace comparison, pruner tests |
| `contracts/credits/tests/harness/` | `conftest.py`, `contract.py`, `certs.py`, `eip712.py`; `<contract>/test_*.py`; `matrix/`; `multi/` |
| `contracts/credits/tests/relay/` | `sim.py`, `vault_model.py`, `invariants.py`, `network_transport.py` |
| `contracts/credits/tests/perf_bounds.py`, `tests/bounds/<contract>.py` | Bounds framework and per-contract builders (`probe.py`, `all.py`) |
| `contracts/credits/tests/network/` | `deploy_probe_net.py` (Task 3), `bridge_contract_net.py` (Task 37) |
| `testvectors/certs.json`, `tools/vectors/gen_certs.py` | Certificate vectors of the 20 cert-domain types |
| `.github/workflows/contract.yml`, `shrinker-probe.yml` | CI (Decision 17) |

**Hub files.** Every task that creates a module adds it to `manifest.json` (and to `CsUsdcLib` when it is `lib` or `shared`), runs `assemble.py` and commits `gen/`. The Files lists below say "manifest/gen" for this.

## Shared interfaces (referenced by every task)

**Every contract's outer class** (Tasks 6–8 produce the pieces; each contract task wires them):

```java
public String relay(String type, String fields, String payload, String sigs)  // "applied" | "pending <ms>" | "received"; throws done/signature/cap/time/state/limit/mismatch/amount
@Getter public String getState()      @Getter public String getBounds()     @Getter public String getAccounts()
@Getter public String getSignerSet(long nonce)   // -1 = the copy's current set
@Getter public String getGenesis()    @Getter public String getSnapshot()   @Getter public String getParams()
@Getter public String getCertDone(String type, String key)   // "none" | "applied" | "pending <ms>"; on a channel target also "late" | "received" | "stale"
@Getter public String getChannels()   // JSON in Registry, Attest, Tally, Gov; channel|role|counter|acc lines in Token, Mint, Custody, Bonds, Exchange
@Getter public long getTime()
private long begin(int method)        // now = core.now(getBlockchainTimeMills()); lazy(now, new Budget(MAX_LAZY)); Gate.check
```

**Python harness** (`contract.py`, `certs.py`; Tasks 2 and 6):

```python
class Clock: set(ms); advance(*, days=0, hours=0, minutes=0, seconds=0, ms=0) -> int; now
class Contract:                     # replaces legacy Bridge
    name: str; address: str
    call(who, method, *args) -> dict; ok(who, method, *args); fails(who, method, *args, prefix) -> str
    get(method, *args); getj(method, *args); gett(method, *args) -> list[str]   # text getters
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
def band_day(held: tuple[int, int], day_sums: dict, params: dict) -> tuple[int, int, int]   # reference BandDay (ref, floor, ceil), Task 11
def mint_order(amount: int, params: dict, to_is_genesis: bool, blocked: bool) -> tuple[int, int, int]   # reference (net, fee, conversion), Task 20
L, I, S, D, B = v_long, v_int, v_str, v_dec, v_bool
```

**Lib interfaces after Task 6b** (commit `ee6922c`; `.superpowers/sdd/2026-12-11-credits-split/task-6b-report.md`). The texts of Tasks 1 and 6 describe the modules as first built; where they differ, this block wins, and Tasks 7–38 use these names:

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
  `Members`, `Done` and `Seqs` are in the same module. A caller that must not count some keys (Bonds' slashed keys, M7) passes their member indexes in the copy as `long excluded`; `Copy.applySignerSet` takes no exclusion (Task 7 fix: a copy always follows the vault).
- **`"types"` per contract** in `manifest.json`: the assembler rewrites the type string of every type not listed to `null` (`SignerSet` and `Genesis` are always kept, so the `C_*` indexes hold); `Cert.parse` refuses a nulled type with `state`. The list holds the types a contract accepts **and** the types it emits as records. Every contract task has `test_types_cover_received_and_emitted` (Task 6b carry), and Task 35 checks the whole catalogue.
- **Per-contract modules and types** (revision 9.6; the study's base column; the shared modules of Tasks 7–8 come on top):

  | Contract | lib and shared modules beyond the base (`Err Enc Keccak Secp Eip712 Cert Budget Copy Genesis Chan Core`) | `"types"` (accepted; emitted) |
  |---|---|---|
  | Registry | `Amt Json Decisions Bind`; no `Copy` | `Slashed RelayerFlag ConditionsDay VoteOutcome BootstrapConditions Decision`; `RelayerStatus` |
  | Bonds | `Amt Recs Decisions Emit Bind VaultView` (forbid `Json`) | `VaultView RelayerStatus Decision FalseClaim BondClear`; `Slashed` |
  | Custody | `Amt Recs Claims Merkle Roots Decisions` (forbid `Json`) | `Burn Decision`; `FalseClaim` |
  | Token | `Amt Recs Decisions Flags VaultView` (forbid `Json`) | `VaultView MintOrder ExchangeDebits Decision`; `Burn ExchangeCredit RelayerFlag` |
  | Mint | `Amt Recs Decisions Flags VaultView` (forbid `Json`) | `VaultView Mint Decision`; `MintOrder RelayerFlag Participation` |
  | Exchange | `Amt Recs Emit` (forbid `Json`, no `Decisions`) | `ExchangeCredit Payout BandDay`; `ExchangeDebits` |
  | Attest | `Json Decisions Flags Tallies Mirror` | `RelayerStatus Decision`; `ConditionsDay RelayerFlag Participation` |
  | Tally | `Amt Json Decisions Flags Tallies Mirror` | `RelayerStatus Participation Payees Decision`; `VoteOutcome RelayerFlag Payout` |
  | Gov | `Amt Json`; no `Decisions` | `Slashed`; `Decision` |

  A port that meets legacy code using a module its list leaves out rewrites that code rather than adding the module.
- **Relayer note** (for the relayer plan): `Cert.signers` ignores a signature that recovers nothing, but a signature that recovers to any other address still takes part in the sort-and-duplicate check, so the relayer recovers every collected signature itself and sends only members of the target's copy, sorted by address, without duplicates, at most 64.

---

## Tasks 1–8: done

Tasks 1–8 are complete (commits `be4598f..eddbe0e`, progress ledger `.superpowers/sdd/2026-12-11-credits-split/progress.md`). Their text below is kept as built, for seven contracts; where it cites a later task, it uses the numbering of revision 9.5 (old 9–12 Custody → now 12–14 Bonds and 22–23 Custody; old 13–18 Token → 15–21 Token and Mint; old 19–21 Exchange → 9–11; old 22–31 → 24–33; old 32–36 → 34–38). The small edits revision 9.6 needs in their outputs are steps of the first task that touches them:
- the assembler's wave-1 names (`WAVE1`, `BONDED`: Bonds instead of Custody) and the WIP's `"bounds"` key: **Task 8b**, Step 1;
- `Cert.TYPES` and `C_*` (four types appended), `testvectors/certs.json` (four new vectors, the `Genesis` vector with nine addresses), `GenesisData` with `bonds` and `mint`, the channel names of `Chan` users and the `bounds_matrix` exemption handling: **Task 9**, Step 1;
- the lib `StateBudgetTest` shares (Gov and Exchange carry no decision table): **Task 9**, Step 1.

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

### Task 8b: Source-level pruner (lever 1), the wave-1 name and the size re-measure

The precondition of every contract task (owner decision 2026-12-12, spec 9.6 §5.15). Nothing is ported here.

**Files:**
- Create: `contracts/credits/tools/prune.py`, `contracts/credits/tests/test_prune.py`, `contracts/credits/tests/prune_fixtures/` (small outers and modules that exercise each rule).
- Modify: `contracts/credits/tools/assemble.py` (prune step, `--no-prune`, the `"wave"` and `"bounds"` keys, `WAVE1`/`BONDED` = `CsUsdcBonds`), `contracts/credits/tests/test_assemble.py`, `contracts/credits/manifest.json` (`"wave"` per contract), `gen/` (`CsUsdcProbe` pruned; `CsUsdcLib` not), `.github/workflows/contract.yml` (`assemble` job runs `test_prune.py`), `contracts/credits/README.md` (section "Pruning").

**Interfaces:**
- **Consumes:** `assemble.py`, `build.py` (the pinned JDK, its `javap`), Task 4's `Uids` helper (serialized-form check), the WIP's `assemble.py` change for the `"bounds"` key (`task9-wip.patch`, the hunk of `contracts/credits/tools/assemble.py` only; the rest of the WIP stays uncommitted until Tasks 12, 19 and 22).
- **Produces:**
  - `python3 tools/assemble.py [--check] [--only NAME] [--no-prune]`: the default writes pruned files; `--no-prune` writes the unpruned text into a scratch directory for diagnostics only (never into `gen/`).
  - `tools/prune.py`:
    ```python
    def roots(classes_dir: Path, outer: str) -> set[Member]          # Decision 23 roots
    def reachable(classes_dir: Path, roots: set[Member]) -> set[Member]  # from javap -c -p of the first compile
    def prune_source(java_text: str, keep: set[Member], serialized: set[str]) -> str
    def prune(name: str, java_text: str, jdk: Path) -> PruneReport   # compile, graph, cut, recompile, fixed point
    @dataclass class PruneReport: kept: int; dropped: list[str]; bytes_before: int; bytes_after: int
    ```
  - The manifest key `"wave": 1 | 2` (Registry and Bonds 1; the seven others 2); the assembler's wave check uses it (Task 7's `WAVE1`/`BONDED` constants become Bonds).
- [ ] **Step 1: The small edits Tasks 1–8 need.** Apply the WIP's `"bounds"` key to `assemble.py` (`"bounds": "pending:T<n>"` accepted and printed); rename the wave-1 and bonded-genesis names to `CsUsdcBonds`; move the wave list into the manifest's `"wave"`. Update `test_assemble.py`: `test_wave1_is_registry_and_bonds`, `test_bonded_genesis_only_in_bonds`, `test_second_wave_needs_set0_hash_last_arg` (Task 7's check, renamed).
- [ ] **Step 2: Failing tests** (`test_prune.py`, on fixtures):
  - `test_drops_uncalled_method` and `test_drops_unused_static_field`;
  - `test_keeps_transitively_called`;
  - `test_keeps_public_api_of_outer_and_getters` (the roots of Decision 23 and spec §5.15: every public method of the contract class, `@Getter`s, `relay`, `payable`, the `ExtensionTokenStandard` methods, constructors and initialisers, serialization hooks, interface implementations);
  - `test_check_fails_when_reference_getter_missing` (review L-2: `--check` fails if a getter of the contract's interface reference is absent from the pruned file; the reference is the README table of Task 38, a stub list until then);
  - `test_keeps_interface_impl_and_overrides` (`Decisions.Target`, `Comparable.compareTo`, `Serializable` hooks);
  - `test_keeps_serialized_fields_and_uid`: a field of a stored class read by nobody stays; the serialized form equals the unpruned one (`Uids`);
  - `test_drops_empty_unreferenced_nested_class`;
  - `test_fixed_point`: pruning the pruned file changes nothing;
  - `test_pruned_compiles_and_runs_probe`: `CsUsdcProbe` pruned still answers `Keccak("abc")`;
  - `test_check_fails_on_unpruned_gen`: an unpruned file in `gen/` makes `--check` exit 1;
  - `test_src_never_modified`;
  - `test_module_text_identical_before_pruning` (Task 1's `test_module_copied_verbatim`, now on the `--no-prune` output).
- [ ] **Step 3: Run, expect FAIL** — `python3 -m pytest contracts/credits/tests/test_prune.py contracts/credits/tests/test_assemble.py -q`.
- [ ] **Step 4: Implement** Decision 23: first compile, `javap -c -p` of every class, call graph over invoke, field and `new` instructions, cut at the member level in the generated text (members are delimited by the assembler's own module layout, so the cut never parses arbitrary Java), recompile, fixed point.
- [ ] **Step 5: Run, expect PASS.**
- [ ] **Step 6: Re-measure** (no stop on these, they are probes in a scratch tree, never committed):
  - the base probe and the Task 9 WIP Custody (`task9-wip.patch` applied to a scratch copy of `contracts/credits`), each pruned, against the study's ProGuard bounds: base 36,459 B, Custody WIP 100,808 B (spec §13.1);
  - record in the README the fraction of the ProGuard saving the pruner reaches.
  - **Stop and report** if the pruner reaches less than half of the ProGuard saving on the Custody WIP (less than 4.1 KB): the projections of spec §5.15 assume lever 1.
- [ ] **Step 7: Lever 2 (class merges), only on the controller's word.** It is feature-neutral (Decision 19), but the study asked for the owner's agreement and it changes the class layout Tasks 6–8 tested. If confirmed: merge `Cert` + `Members` + `Done` + `Seqs`, `Enc` + `Eip712` + `Keccak`, `Chan` + `SeqWin` + `Snap`; `unit.sh lib` stays green; re-measure. Otherwise each contract task applies it only when its measure is above 90,000 B.
- [ ] **Step 8: Size** (Decision 19): `build.py CsUsdcProbe --report`; no contract exists yet.
- [ ] **Step 9: CI** (`assemble` job), push, green.
- [ ] **Step 10: Commit** — `feat(credits): source-level pruner in the assembler; wave 1 is Registry and Bonds`.

---

### Task 9: Exchange port: asks, claims, the band accumulator; the 9.6 lib edits; first size probe

Exchange has the least headroom (spec §5.15: ≈ 85 KB pruned, 79–91) and cannot be split (§5.1). This task ports the whole book with **every method of Tasks 10–11 present**, so its measure is the real size; new rules may still throw `state: todo`.

**Files:**
- Create:
  - `contracts/credits/src/exchange/{Outer,Book,Band,Claims,Gate}.java`;
  - `contracts/credits/tests/unit/exchange/{BookTest,BandTest,ClaimsTest,StateBudgetTest}.java`;
  - `contracts/credits/tests/harness/exchange/{test_asks.py,test_claims.py,test_genesis.py}`, `contracts/credits/tests/harness/matrix/rows_exchange.py`.
- Modify:
  - `contracts/credits/src/lib/Cert.java` (four types appended), `contracts/credits/src/lib/Copy.java` (`GenesisData`: `bonds`, `mint`), `tools/vectors/gen_certs.py`, `testvectors/certs.json`, `contracts/credits/tests/harness/certs.py`, `contracts/credits/tests/unit/lib/{CertTest,GenesisTest,StateBudgetTest}.java`;
  - `contracts/credits/tests/bounds_matrix.py` (the exemption rule), manifest/gen (Exchange, wave 2, forbid `Json`, `"bounds": "pending:T11"`).

**Interfaces:**
- **Consumes:** from legacy: `Book`, `Order`, `Fill`, `TakeResult`, `Book.Placed` (asks only); the accumulator part of `Band` (the band rules move to the relayers); `CsBook` without return addresses; the `ask|<price>` grammar of `Payable.Cmd`. `shared/Emit`, `Chan`, `Snap`.
- **Produces:**
  - **Lib, revision 9.6:** `Cert.C_FALSE_CLAIM = 17`, `C_BOND_CLEAR = 18`, `C_BAND_DAY = 19`, `C_MINT_ORDER = 20` with the catalogue's type strings verbatim; `Cert.key` for them (Decision 7); `GenesisData` with nine addresses and the `Genesis` type string of the catalogue; `certs.json` vectors for the 20 cert-domain types.
  - **Exchange methods:** `public String payable(BigDecimal amount, byte[] userData)`; `public void cancelAsk(long id)`; `public void deliverCs(String wallet)` (anyone); `public void claimCs()`.
  - **Getters (text):** `getAsks(int count)`, `getAsk(long id)`, `getMarket()` (`ref|floor|ceil|day|lastPrice|vwap7`), `getBandDay(long day)` (`day|cs10|usdc10|n10|last10|cs100|usdc100|n100|last100|cs1000|usdc1000|n1000|last1000|cs10000|usdc10000|n10000|last10000`, `last` = the last qualifying day), `getCsClaimable(String wallet)`, `getClaims(int from, int count)` (`wallet|cs|untouchedSince` lines).
  - **`relay` types:** `Genesis` (opens the band at the conservative price with the initial 5 % / 20 % in code); `SignerSet` (on `sets`, target end).
  - **`Claims`:** `boolean credit(byte[] wallet, BigDecimal cs, long now, boolean exempt)`; `CLAIM_EVICT_MS = 180 days`.
  - **`Band`:** `void addFill(long day, byte[] taker, byte[] maker, long cs, long usdc)` (the four thresholds, taker ≠ maker, three days kept (spec 9.8, review L-a); the last qualifying day per threshold, spec 9.7); `int[] floorCeil()`; `apply(BandDayFields)` comes in Task 11.
- [ ] **Step 1: The lib edits of revision 9.6** (Tasks 6–8 outputs; a separate commit first):
  - append the four types, with `BondClear(bytes32 bridge,bytes32 nodeWallet,uint64 exitNonce,uint64 at)` (spec 9.7); `CertTest.testTypeStringsVerbatim`, `testVectors`, `testKeys` cover them, with a `BandDay` vector and a `BondClear` vector (review M-7, H-2); the matrix `noncanonical` check gains the four;
  - `GenesisTest.testNineAddresses`; the `Genesis` vector with nine addresses;
  - the channel names of the revision 9.6 table as constants where `Chan` users name them;
  - `bounds_matrix.py`: an exemption `"bounds": "pending:T<n>"` is printed, never silent; `test_exemption_refused_when_builder_exists` (Task 9 ruling of the ledger);
  - lib `StateBudgetTest` shares: Exchange and Gov carry no decision table;
  - commit `feat(credits): revision 9.6 types, nine-address genesis, channel names, bounds exemptions`.
- [ ] **Step 2: Failing tests.** Legacy book tests for asks, plus `test_asks.py`:
  - `test_ask_rules`; `test_cancel_every_state`; `test_small_returns_emitted_or_dust`; `test_payable_other_text_throws`;
  - `test_ask_open_while_blocked` (spec 9.6 §5.7.3: no decisions, so asks stay open);
  - `test_fill_accumulator_four_thresholds_taker_ne_maker`; `test_last_qualifying_day_per_threshold`;
  - `test_claim_slot_check_hoisted`;
  - `test_types_cover_received_and_emitted`.

  `test_claims.py`: `test_deliver_to_claim_wallet`; `test_untouched_definition`; `test_evict_only_180_days_untouched_when_full` (179 days `limit`, 180 evicted); `test_dust_joins_next_pot`; `test_claim_at_least_0001_never_dropped`; `test_claims_credited_at_scale_6`.

  `test_genesis.py`: `test_wrong_set0_hash_refused`; `test_band_opens_at_conservative_price`; `test_genesis_once` (Task 7 carry).

  Rows: `Genesis`, `SignerSet`. `StateBudgetTest.testExchangeWorstCase`: asks, records, claims, the copy, channels, the two band days.
- [ ] **Step 3: Run, expect FAIL**, then **Step 4: Port** (every method of Tasks 10–11 present; getters as `|` text; `Gate` rows of §5.12 for Exchange), then **Step 5: Run, expect PASS.**
- [ ] **Step 6: Size** (Decision 19). Expected: ≈ 85 KB pruned (79–91) once Tasks 10–11 are in; this measure already carries most of it. Record measured and projected. Above 90,000 B measured after levers 2–3: **stop for the owner** (Exchange cannot be split; the study's feature cut is "CS claims only for conversions and rewards", −1.5–2 KB, and L6). Deploy above 100,352 B: stop.
- [ ] **Step 7: CI:** add `exchange` to `unit` and `harness`.
- [ ] **Step 8: Commit** — `feat(exchange): asks, claims and the band accumulator; size measured`.

---

### Task 10: Exchange credits, caps and debit records without roots

**Files:**
- Create: `contracts/credits/src/exchange/{XCredits,XDebits}.java`, `contracts/credits/tests/unit/exchange/{XCreditsTest,XDebitsTest}.java`, `contracts/credits/tests/harness/exchange/test_credits.py`.
- Modify: `contracts/credits/src/exchange/Outer.java`, `StateBudgetTest`, manifest/gen, `matrix/rows_exchange.py`.

**Interfaces:**
- **Consumes:** `Book` (closed-form fills, F9), `Band` (floor and ceiling, the accumulator), `Claims`, `Done`, `Chan`.
- **Produces** (Exchange):
  - **`relay ExchangeCredit`:** majority, window 256; on `credits` (target end) on first receipt.
  - **Debit records:** the last 512 in full, no roots (spec §5.7.2); each added at the source of `debits`.
  - **Getters (text):** `getDebit(long id)` (`id|creditId|kind|wallet|units|time`); `getDebitsFrom(long id, int n)`; `getNextDebitId()`; `getCreditApplied(long creditId)` (`applied|spent|fromDebit|toDebit`); `getCreditWindow()` (`applied24h|room`).
- [ ] **Step 1: Failing tests** (`test_credits.py`):
  - `test_kind0_buy_up_to_price_50_fills_cs_to_claim`;
  - `test_kind1_conversion_no_swap_fee_in_exchange` (R2 as amended: Mint charged it);
  - `test_kind2_slice_no_fee_25_fills_to_pot` (the slice's taker is the zero wallet);
  - `test_debits_name_credit_and_sum_to_amount`; `test_no_debit_of_kind_2_recorded`;
  - `test_kind1_cap_is_conversion_max_hard_100`; `test_per_credit_caps_buy_nothing`;
  - `test_window_200000_applied_volume_rest_returned`;
  - `test_no_claim_slot_buys_nothing`; `test_new_claim_needs_1_cs_for_buys`;
  - `test_credit_once_window_256`;
  - `test_debit_records_512_kept_no_root_getters`;
  - `test_fills_feed_the_accumulator`;
  - `test_false_credit_bounded_by_caps`;
  - `test_credits_channel_target_order_independent`; `test_debits_channel_source_acc`.

  Row: `ExchangeCredit`. Extend the worst case: 512 debits, 256 window hashes.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** spec §5.7.2, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size.** Expected ≈ 85 KB pruned; stop rule as Task 9.
- [ ] **Step 6: Commit** — `feat(exchange): credits with caps, debit records bound to credits, no roots`.

---

### Task 11: Exchange `BandDay`, pots and `Payout`; Exchange bounds

**Files:**
- Create: `contracts/credits/src/exchange/Pots.java`, `contracts/credits/tests/unit/exchange/{PotsTest,BandDayTest}.java`, `contracts/credits/tests/harness/exchange/{test_band_day.py,test_payout.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/exchange.py`.
- Modify: `contracts/credits/src/exchange/{Outer,Band}.java`, `contracts/credits/tests/harness/certs.py` (`band_day` reference), `StateBudgetTest`, manifest/gen (remove `"bounds": "pending:T11"`), `matrix/rows_exchange.py`.

**Interfaces:**
- **Consumes:** the pot and part payment of the legacy `Rewards` (a part is never redistributed; an entry with no slot stays pending); `Chan`.
- **Produces** (Exchange):
  - **`relay BandDay`:** majority; `day` newer than the held day and today or yesterday (`time`); the ratchet of spec §5.7.3 (`cap`); no channel.
  - **`relay Payout`:** `T`; answers `pending` until every entry of the part is paid; on `payouts` (target end) when first accepted.
  - **Getters (text):** `getPot(long epoch)` (`epoch|pot|paid|parts|closed`); `getEpoch()`.
  - **`certs.band_day(held, day_sums, last_qualifying, params_at_t0, blocked_at_t0)`:** the reference computation of the relayers' `BandDay`, the pure function of spec 9.7 §5.7.3 (VWAP at the governed threshold, `decayDays`, neutral days while Gov's block flag was set by 00:00 UTC, risk-raising parameters only after 7 days, `floor6`/`ceil6` rounding, the 10⁶ cap), used by the harness and by the relayer plan; its output is a vector in `certs.json`.
- [ ] **Step 1: Failing tests.**

  `test_band_day.py`:
  - `test_band_day_majority` (N = 14: 7 refused `signature`, 8 applied);
  - `test_band_day_today_or_yesterday_at_utc_midnight`;
  - `test_band_day_ratchet_edges`: `ref` at `held × 0.8^d` and `held × 2^d` applied, one tick beyond each refused `cap`; `ref` never below 0.000001 nor above 10⁶ (review L-5); `floor` and `ceil` at their bounds applied, one tick beyond refused;
  - `test_band_day_after_missing_days_continues_from_held` (review M-7: two withheld days, then one certificate from the held band and the last qualifying day);
  - `test_band_day_for_yesterday_reads_day_before_on_chain` (spec 9.8, review L-a: `getBandDay(day − 1)` still answers for yesterday's `BandDay`; a fourth day back is evicted);
  - `test_missing_day_keeps_band_no_decay`;
  - `test_older_day_done_same_day_done`;
  - `test_matching_uses_new_band_parked_asks`;
  - `test_reference_band_day_matches_certs` (a day of fills, the governed parameters, `certs.band_day` → applied).

  `test_payout.py`: `test_credit_floor6_pot_ppb`; `test_sum_parts_at_most_1e9`; `test_entry_without_slot_pending_retried`; `test_payout_part_64_and_65_wallets`; `test_epoch_closed_after_4_joins_next_done`; `test_rounding_and_dust_to_next_pot`; `test_slices_while_blocked_still_pot`; `test_payouts_channel_target_acc`.

  `test_state_matrix.py`: every column of spec §5.12 for Exchange (no pause, no block).

  Rows: `BandDay`, `Payout`. Extend the worst case: 4 epochs of parts, pending entries.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** spec §5.7.3 (band) and §5.7.4, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder** `tests/bounds/exchange.py`.
  - Timed: `relay ExchangeCredit` filling 50 asks at 0.000001; a slice of 25 fills; `relay Payout` of 64 wallets; `relay BandDay` with 33 and 64 signatures; `deliverCs` with an eviction; `relay SignerSet` with 43 and 64 signatures.
  - Dispatch `bounds: CsUsdcExchange`. Expected: PASS. Record in the README.
- [ ] **Step 6: Size.** Exchange is complete: expected ≈ 85 KB pruned (79–91), deploy ≈ 86.5 KB. Stop rule as Task 9.
- [ ] **Step 7: Commit** — `feat(exchange): band by certificate, pots and payouts; bounds`.

---

### Task 12: Bonds port: deposits, binding in any order, keys, statuses, copy and the wave-1 genesis; second size probe

Bonds is the other size risk (spec §5.15: ≈ 77.5 KB pruned with lever 2, ≈ 81 without; raw ≈ 85–89). This task ports the bond half of the Task 9 WIP with **every method of Tasks 13–14 present**.

**Files:**
- Create:
  - `contracts/credits/src/bonds/{Outer,Bonds,Reserve,Life,Gate}.java` from the WIP's `src/custody/{Bonds,Reserve,Life,Gate}.java` (Reserve slimmed: no appeal, no compaction, no pooled reserve);
  - `contracts/credits/src/shared/{Bind,VaultView}.java` from the WIP;
  - `contracts/credits/tests/unit/bonds/{BondsTest,KeysTest,ReserveTest,LifeTest,StateBudgetTest}.java`, `contracts/credits/tests/unit/lib/BindTest.java`;
  - `contracts/credits/tests/harness/bonds/{test_bonds.py,test_genesis.py}`, `contracts/credits/tests/harness/matrix/rows_bonds.py`.
- Modify: manifest/gen (Bonds, wave 1, forbid `Json`, `"bounds": "pending:T14"`; `CsUsdcLib` lists `Bind` and `VaultView`), `contracts/credits/README.md` (Bonds section).

**Interfaces:**
- **Consumes:** Tasks 6–8; from the WIP (`task9-wip.patch`, measured there: `Bonds` 4,941 B, `Reserve` 4,364, `Bind` 2,328, `Life` 2,312, `VaultView` 1,748, `Gate` 1,353; the WIP outer 18,054 B is split between Custody and Bonds); the legacy bond fields of `Relayer`, bond deposits, `BondPaid` and bond parsing of `CsBook` and `Payable.Cmd`.
- **Produces** (Bonds):
  - **Methods:**
    - `public String payable(BigDecimal amount, byte[] userData)` (`bond` only);
    - `public String bindBond(String nodeWallet, String evmWallet, String evmSigner, String csReturn, long nonce, String walletSig, String signerSig)`;
    - `public String bindUpdate(String nodeWallet, String evmSigner, String csReturn, long nonce, String walletSig, String signerSig)`;
    - `public void lockBond()`;
    - `public String leaveBond(String nodeWallet, long nonce, String walletSig)`;
    - `public void withdrawBondDeposit()`; `public void withdrawBond()`; `public BigDecimal releaseExcessBond(String nodeWallet)`;
    - `public long slashUnbound(String nodeWallet)`, `public BigDecimal payReserve(long proposalId, int index)`, `public void appeal(long slashId, String evidenceHash)` and `public BigDecimal returnSlash(long slashId)` (Tasks 13–14).
  - **Getters (text):** `getBond(String nodeWallet)`: `nodeWallet|evmWallet|csReturn|bindNonce|bondCs|status|statusSeq|locked|exitNonce|exitAt|removedFromVaultAt|clearedExitNonce|excessReleaseAt|slashId`; `getBondDeposit(String)`; `getKey(String evmSigner)`: `nodeWallet|from|until|lifeIndex`; `getState()` lists `unbonded` and `unboundKeys`. No `bindDigest`/`leaveDigest` (the relayer computes them, study §2.2).
  - **`relay` types:** `Genesis` (wave 1: `Genesis.check` with `checkBonded`; locks **only** the bonds of the set-0 members whose set-0 key is among the signatures the engine recovered, spec 9.8 §5.14 step 6, review N-1: Bonds takes the signer set from the certificate engine's recovered members, and if `Genesis.check` does not expose it, this task adds the recovered-signer mask to its result without changing its checks); `SignerSet` (on `sets`, target end; no exclusion, M7); `RelayerStatus` (majority; `statusSeq` ≤ 2,048, kept after compaction, N7; on `statuses`, target end, `SeqWin`, also when superseded or for a wallet with no bond; application by `statusSeq` alone).
  - **Test constants:** `BOND_INITIAL`, `MIN_BOND`, `BOND_MIN_PAYMENT`, as in legacy Decision 5.
- [ ] **Step 1: Failing tests** (`test_bonds.py`):
  - `test_bond_refused_above_amount`; `test_deposit_table_64_stale_eviction_emits`;
  - `test_withdraw_bond_deposit_any_time` (the WIP's 7-day lock on `withdrawBondDeposit` is not in the spec: drop it);
  - `test_bond_inert_until_lock_bond` (review C-1: a bond bound before or after the genesis, not a set-0 bond, is not locked by membership; `FalseClaim` and `slashUnbound` naming its key throw `state`; a `RelayerStatus` updates only `statusSeq`; withdrawable at any time; `lockBond()` makes it reachable);
  - `test_member_with_inert_bond_listed_unbonded` (also a set-0 member whose key did not sign the genesis, spec 9.8);
  - `test_bind_bond_both_signatures_exact_deposit`; `test_bind_any_order`; `test_keys_per_bond_record_16_new_life_resets` (P1);
  - `test_certificate_never_binds`; `test_csreturn_bridge_address_refused`;
  - `test_withdraw_before_genesis_any_time`; `test_status_seq_survives_compaction`;
  - `test_released_7_days_after_cancelled_or_rejected`; `test_rejected_emitted_after_30_days`; `test_valve_180_days_never_member`;
  - `test_leave_bond_highest_nonce_seen` (M5); `test_slashed_status_without_slash_releases_as_exiting` (H5; the release itself waits for `BondClear`, Task 14);
  - `test_inactive_keeps_bond`;
  - `test_old_newest_status_applied_below_seqwin` (applied, not counted, `late`; superseded below the window `stale`; unreceived below the window with a newer `seq` `none`);
  - `test_channels_sets_and_statuses_acc` (`certs.check_channel` (a)–(c));
  - `test_types_cover_received_and_emitted`.

  `test_genesis.py`: `test_genesis_requires_every_set0_bond_with_set0_key`; `test_genesis_locks_only_set0`; `test_genesis_locks_only_signers_bonds` (spec 9.8, review N-1: 2 of 3 founders sign; the third's bond stays inert, `getState` lists it `unbonded`, `withdrawBond` works; after its `lockBond()` it is locked and listed no more); `test_stranger_genesis_naming_founder_does_not_lock_founder_bond` (review N-1: a stranger's set 0 is its two keys plus a founder's real set-0 key and wallets, signed by the stranger's two keys; Bonds applies it and locks only the stranger's two bonds; the founder's bond is inert, a `FalseClaim` for the founder's key throws `state`, the founder withdraws at once); `test_lock_bond_after_genesis`; `test_stranger_genesis_needs_own_bonds`; `test_hijacked_genesis_reaches_only_its_own_bonds` (review C-1: a stranger's genesis, then its `FalseClaim` for a founder's key and a `SignerSet` adding honest node wallets: refused or without effect; the founders withdraw); `test_genesis_once` (Task 7 carry).

  `BindTest`: the `Bind` and `Leave` vectors of `testvectors/bind.json` (Task 1 review M7 carry).

  Rows: `Genesis`, `SignerSet`, `RelayerStatus`. `StateBudgetTest.testBondsWorstCase`: 64 bonds, 2,048 keys, 2,048 `statusSeq`, 64 deposits, the copy, channels with the `statuses` `SeqWin`; at most 400 KB.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Port and implement** spec §5.6.3 items 1–3 and 6 and §5.14 step 6 (Bonds; the lock by signature of revision 9.8); every method of Tasks 13–14 present, the new rules `state: todo`; then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size** (Decision 19). Expected after Task 14: ≈ 77.5 KB pruned with lever 2 (≈ 81 without), deploy ≈ 79 KB; the measured half was 85.2 KB pruned *with* the pause, the flags and the full reserve, which this port leaves out (−10.1 and −3.0 KB). Above 90,000 B measured after levers 2–3: **stop for the owner**. Deploy above 100,352 B: stop.
- [ ] **Step 6: CI:** add `bonds` to `unit` and `harness`.
- [ ] **Step 7: Commit** — `feat(bonds): bond deposits, binding in any order, statuses and the wave-1 genesis; size measured`.

---

### Task 13: Bonds slashing: `FalseClaim`, `slashUnbound`, the `Slashed` source, M7

**Files:**
- Modify: `contracts/credits/src/bonds/{Outer,Bonds,Reserve}.java`, `StateBudgetTest`, manifest/gen, `matrix/rows_bonds.py`.
- Create: `contracts/credits/tests/harness/bonds/test_slash.py`.

**Interfaces:**
- **Consumes:** Task 12; a 2,048-bit done-set over `falseId` (spec 9.8 §5.6.1, review N-3; `Done`'s bitmap without the watermark, or 32 `long`s in Bonds), `Chan`.
- **Produces** (Bonds):
  - **`relay FalseClaim`:** majority; `falseId` once in the done-set of 2,048 bits (no watermark, no window; `falseId ≥ 2,048` throws `cap`; spec 9.8, review N-3); on `falseClaims` (target end, keyed by the done-set) on first receipt; slashes per spec §5.6.4, else answers `received`; a `state` refusal (unbound key, inert bond) sets no bit.
  - **`slashUnbound(nodeWallet)`:** spec §5.6.3 item 2 (refused `limit` while `signerKeys` is full, P1).
  - **Slash records** (the last 256): each added at the source of `slashes`.
  - **Getter:** `getSlash(long slashId)`: the `Slashed` fields in catalogue order, plus `reserveLeft|proverShare|proverPaid|falseId|appealAt|evidenceHash|upheld`.
- [ ] **Step 1: Failing tests** (`test_slash.py`):
  - `test_false_claim_majority_n14` (7 refused `signature`, 8 applied);
  - `test_slash_at_once_bond_to_reserve_10_percent_earmarked`;
  - `test_self_proof_still_slashes_no_share` (prover = node wallet, prover = `csReturn`);
  - `test_false_claim_unbound_or_inert_refused_state` (review M-1: not recorded; after the `Bind` or `lockBond` the same certificate slashes); `test_released_bond_received`; `test_second_false_claim_same_wallet_received`;
  - `test_slash_keeps_false_id` (the watchdog's reverse check, review H-1);
  - `test_false_claim_once_done_set_any_order` (spec 9.8: ids 0 and 2,047 applied in any order, a repeat throws `done`, 2,048 throws `cap`);
  - `test_refused_false_id_blocks_nothing` (review N-3: a former member re-bonds and leaves the new bond inert; its old key's `FalseClaim` throws `state` and sets no bit; 300 padding `FalseClaim`s with keys of released bonds answer `received`; a later real `FalseClaim` still slashes);
  - `test_slash_stops_every_key_at_once_copy_still_applies` (M7: the slashed keys never count for any type but `SignerSet`; a set listing them still applies, counting every member);
  - `test_key_bound_only_by_set_not_slashable_framing_slashes_nobody`;
  - `test_slash_unbound_after_7_days`; `test_slash_unbound_refused_while_signer_keys_full` (P1); `test_slash_unbound_not_when_bound_in_time`; `test_double_rotation_neither_bound_set_chain_moves` (N5);
  - `test_slash_getter_matches_slashed_cert`;
  - `test_false_claims_channel_target_acc`; `test_slashes_channel_source_acc`.

  Rows: `FalseClaim`. Extend the worst case (256 slash records, the 2,048-bit `falseIds` done-set, 256 B).
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** spec §5.6.4 (the Bonds part), then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size.** Expected ≈ 77.5–81 KB pruned; stop rule as Task 12.
- [ ] **Step 6: Commit** — `feat(bonds): slashing by FalseClaim and slashUnbound; Slashed source`.

---

### Task 14: Bonds releases: `BondClear`, vault view, decisions and the end of life; Bonds bounds

**Files:**
- Modify: `contracts/credits/src/bonds/{Outer,Bonds,Reserve,Life,Gate}.java`, `contracts/credits/src/shared/VaultView.java`, `StateBudgetTest`, manifest/gen (remove `"bounds": "pending:T14"`), `matrix/rows_bonds.py`.
- Create: `contracts/credits/tests/harness/bonds/{test_release.py,test_reserve.py,test_life.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/bonds.py`.

**Interfaces:**
- **Consumes:** Tasks 12–13; `Decisions` (Bonds is the first decision target: wire `decisions.bonds` with a `SeqWin` over `proposalId`, the Task 8 carry), `shared/VaultView`.
- **Produces** (Bonds):
  - **`relay BondClear`:** `ceil(2N/3)`; key `nodeWallet:exitNonce`; fields `nodeWallet|exitNonce|at` (spec 9.7: canonical `at`, no `throughWithdrawalId`); spec §5.6.3 item 4 (`state` when the exit, `max(exitAt, removedFromVaultAt) + 30 days ≤ at ≤ now`, the vault view or the slash check fails); no channel.
  - **Methods** (revision 9.7, review H-1): `public void appeal(long slashId, String evidenceHash)` (the slashed node wallet, within 30 days of `slashedAt`); `public BigDecimal returnSlash(long slashId)` (A; from `appealAt + 60 days` unless upheld).
  - **`relay VaultView`:** `T` (`signerNonce` for `removedFromVaultAt`; `userUsdc` for the final release).
  - **`relay Decision`** (on `decisions.bonds`): `bond` (two thirds, at once; `excessReleaseAt`), `reserve` (two thirds, 7 days; `return`, `prover`, `reimburse` with the payout rules of Decision 24: free reserve, caps at payment time, leftovers oldest first; `uphold` at once, keyed by `slashId` and refused `state` unless that slash exists and is under appeal, spec 9.8 review L-b), `bondRelease` (majority, 7 days, the hard checks of spec §5.6.5), `block` (at once). `param` throws `state` (Decision 21).
  - **Methods:** `withdrawBond`, `releaseExcessBond`, the lazy releases and `payReserve` complete.
  - **Getters:** `getReserve()` (`total|unpaidProverShares|payouts`); `getVaultView()`; `getRelease(String key)`.
- [ ] **Step 1: Failing tests.**

  `test_release.py`:
  - `test_withdraw_needs_bond_clear_for_former_member`;
  - `test_bond_clear_two_thirds` (N = 7: 4 refused, 5 applied);
  - `test_bond_clear_earlier_exit_releases_nothing` (rejoin, leave again: the old `exitNonce` refused `state`);
  - `test_bond_clear_refused_before_exit_at_plus_30_days_or_at_in_future`;
  - `test_bond_clear_refused_vault_view_behind_or_slashed`;
  - `test_bond_clear_at_canonical` (review H-2: three signers a minute apart sign the same struct; an `at` below `max(exitAt, removedFromVaultAt) + 30 days` or above now refused);
  - `test_never_member_needs_no_bond_clear`; `test_excess_release_needs_no_bond_clear`;
  - `test_vault_view_hour_boundary`;
  - `test_no_pause_methods` (Bonds has no `pause`; releases open in every state but the end-of-life hold).

  `test_reserve.py`:
  - `test_reserve_two_thirds_7_days_any_order`;
  - `test_appeal_within_30_days_by_slashed_node_only`;
  - `test_appeal_returns_after_60_days_unless_upheld` (review H-1: `returnSlash` refused before 60 days, pays at 60 days, refused after an `uphold` applied at once);
  - `test_uphold_keyed_by_slash_id` (spec 9.8, review L-b: a node wallet slashed in two bond lives; an `uphold` of the second `slashId` leaves the first slash's appeal untouched; an `uphold` for a slash not under appeal throws `state`);
  - `test_self_slash_and_appeal_returns_whole_bond` (spec 9.8 §3.3 item 32, the M-8 valve: a held leaver's old key is proven by a friend, Bonds slashes with a 10 % prover share earmarked, the leaver appeals, no `uphold`; at 60 days `returnSlash` pays the whole bond, the prover share included, to `csReturn`, and the bond needs no `BondClear`);
  - `test_slash_under_appeal_not_spent_by_reimburse_or_prover`;
  - `test_payouts_capped_at_free_reserve` (review M-6: a `pool` reimbursement then a `return` of the same CS pays only what is left; four pending lists never exceed the reserve at payment time);
  - `test_return_to_slashed_csreturn_only`; `test_prover_ten_percent_only`; `test_reimburse_sum_within_total_less_unpaid_shares`;
  - `test_reserve_list_16_and_17`; `test_payouts_only_list_bound_by_hash`;
  - `test_bond_decision_two_thirds_at_once_lowering_releases_excess`;
  - `test_param_refused_state`.

  `test_life.py`: the Task 12 list of revision 9.5 (`test_block_at_once_bond_and_releases_follow_end_of_life`, `test_no_release_without_bond_release_even_after_730_days`, `test_bond_release_majority_7_days`, `test_bond_release_early_hard_checks`, `test_bond_release_final_730_or_empty_view`, `test_zero_path_needs_post_block_view`, `test_final_release_last_two_members`, `test_bond_release_refused_relayed_again_later`, `test_bond_release_skipped_when_slashed_meanwhile`, `test_bond_release_non_member_at_block_keeps_normal_rules`, `test_end_of_life_on_every_bond_out_path`), plus:
  - `test_early_release_needs_bond_clear_final_does_not`;
  - `test_block_target_answers_risk_class` (Task 7 carry: `Target.risk(9, "")`);
  - `test_decision_subjects_ceiling` (Task 7 carry: 256 subjects per target, no eviction, the 257th `limit`; a `bondRelease` per node wallet is the largest family of keys: write into the README the count over the bridge's life, 64 members × churn, and **report to the controller if it can reach 256**, which then sends the alternative, a global decision `seq` in Gov, to Task 32);
  - `test_decisions_channel_seqwin_over_proposal_id` (Task 8 carry: a decision below the window applied when its `(kind, key)` `seq` is newer, not counted, `late`).

  `test_state_matrix.py`: every column of spec §5.12 for Bonds.

  Rows (S12): `BondClear`, `VaultView`, `Decision(bond)`, `Decision(reserve)`, `Decision(bondRelease)`, `Decision(block)`. Extend the worst case (`releases` 64 + 1, 4 × 16 payouts, 16 pending decisions, ≤ 50 KB of decision table, S16).
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** spec §5.6.3 items 4–5, §5.6.4 (reserve), §5.6.5, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder** `tests/bounds/bonds.py`: every bounded structure filled; timed: `relay SignerSet` with 43 and 64 signatures at N = 64; `relay FalseClaim` with 33 and 64; `relay BondClear` with 43 and 64; `withdrawBond`; `payReserve`; `slashUnbound`; every getter. Dispatch `bounds: CsUsdcBonds`. Expected: PASS.
- [ ] **Step 6: Size.** Bonds is complete: expected ≈ 77.5 KB pruned with lever 2, ≈ 81 without; stop rule as Task 12.
- [ ] **Step 7: Commit** — `feat(bonds): releases by BondClear, reserve and bond decisions, end of life; bounds`.

---

### Task 15: Token port: ledger, holder policy, genesis, vault view and `MintOrder`; third size probe

Token is the third size risk (spec §5.15: ≈ 84.5 KB pruned, 78–90, with lever 2 and L6). The port has **every method of Tasks 16–19 present**.

**Files:**
- Create:
  - `contracts/credits/src/token/{Outer,Ledger,Orders,TokenParams,Gate}.java`;
  - `contracts/credits/tests/unit/token/{LedgerTest,OrdersTest,TokenParamsTest,StateBudgetTest}.java`;
  - `contracts/credits/tests/harness/token/{test_token.py,test_genesis.py,test_mint_order.py}`, `contracts/credits/tests/harness/matrix/rows_token.py`.
- Modify: manifest/gen (Token, wave 2, forbid `Json`, `"bounds": "pending:T19"`).

**Interfaces:**
- **Consumes:** from legacy: `Ledger` (D24 packing), the Token keys of `Params`, the cap rules of `LinkPayload`; `shared/VaultView`; `Done` (the order window); Tasks 6–8.
- **Produces** (Token):
  - **Token-standard methods:**
    - `@Getter`: `getName()`, `getSymbol()`, `getDecimal()`, `totalSupply()`, `balanceOf(String)`, `allowance(String, String)`;
    - `boolean transfer(String to, BigDecimal amount)`, `boolean transferFrom(String from, String to, BigDecimal amount)`, `void approve(String spender, BigDecimal amount)`;
    - `boolean burn(BigDecimal)` throws `use burnForEvm`; `boolean setFrozen(boolean)` throws `state`; `void register()` does nothing; `String payable(BigDecimal, byte[])` throws `state`.
  - **`relay` types:** `Genesis`; `SignerSet` (on `sets`); `VaultView`; **`MintOrder`** (`T`; window 256 over `depositId`; spec §5.5.3; on `mintOrders`, target end). `relay("Mint", …)` throws `state` (N15).
  - **`Ledger`:** `long balance(byte[] key)`, `void transfer(...)`; `void credit(byte[] to, long units)` and `void settle(byte[] to, long units)`, both exempt from the holder rule; `void toExchange(byte[] from, long units)`, `void fromExchange(byte[] to, long units)`; `static final byte[] EXCHANGE = new byte[32]`; `MAX_HOLDERS` starts at 20,000.
  - **Getters (text):** `getOrdersApplied()` (`mintedBelow|mintedAbove`); `getVaultView()`.
- [ ] **Step 1: Failing tests.**
  - `LedgerTest`: moved from legacy, plus `testExchangeKeyNeverAnArgument` and `testCreditBeyondMaxHolders`.
  - `test_token.py`: the legacy token tests; `test_exchange_never_swept_to_dust` (review M-5); `test_transfer_to_bridge_contract_refused` (the nine addresses and `EXCHANGE`); `test_new_holder_needs_1_csusdc`; `test_rest_below_001_to_dust`; `test_transfer_from_rest_rule_and_from_eq_to`; `test_allowances_512_20_owner_with_balance`; `test_payable_throws_returns_cs`; `test_types_cover_received_and_emitted`.
  - `test_mint_order.py`:
    - `test_mint_order_t_members_of_token_copy`;
    - `test_mint_order_credits_net_fee_conversion` (net to `to`, fee to `buybackFund`, conversion as a kind-1 credit);
    - `test_mint_order_hard_caps` (`MAX_DEPOSIT`, `MAX_ORDER_FEE` 2 csUSDC, `CONVERSION_MAX_HARD` 100, `to` = `EXCHANGE` or zero: refused, nothing changed);
    - `test_mint_order_pending_at_block_credited_in_full` (review C-2: `block` reaches Token first; an order with fee and conversion is credited in full to `to`, nothing to the fund or `EXCHANGE`);
    - `test_mint_order_beyond_window_limit_not_done` (review H-3: refused `limit`, not recorded, `getCertDone` `none`; applied once the window moves);
    - `test_mint_order_once_any_order_window_256`;
    - `test_mint_order_never_refused_by_holder_table`;
    - `test_mint_orders_channel_target_order_independent` (`certs.check_channel` (a)–(b)).
  - `test_genesis.py`: `test_cap_rules`; `test_wrong_set0_hash_refused` (H6); `test_takes_cap_and_t0_until_first_vault_view`; `test_genesis_once`.
  - Rows: `Genesis`, `SignerSet`, `VaultView`, `MintOrder`, and `Mint` refused `state` (N15).
  - `StateBudgetTest.testTokenWorstCase`: holders, allowances, the order window, the copy, channels.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** spec §5.5.1, §5.5.2 (ledger and holder policy), §5.5.3 and §5.14 step 6 (Token); every method of Tasks 16–19 present, the new rules `state: todo` (B3); then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size** (Decision 19). Expected after Task 19: ≈ 84.5 KB pruned (78–90) with lever 2 and L6, ≈ 86–88 without L6. Above 90,000 B measured after levers 2–3: **stop for the owner**, with the study's Token cuts (allowances that throw −2.5 KB, the vault view moved to Mint −2 KB, L6). Deploy above 100,352 B: stop.
- [ ] **Step 6: CI:** add `token` to `unit` and `harness`.
- [ ] **Step 7: Commit** — `feat(token): ledger, holder policy, genesis, vault view and mint orders; size measured`.

---

### Task 16: Token burn requests (no roots)

**Files:**
- Create: `contracts/credits/src/token/Burns.java`, `contracts/credits/tests/unit/token/BurnsTest.java`, `contracts/credits/tests/harness/token/test_burn.py`.
- Modify: `contracts/credits/src/token/Outer.java`, `StateBudgetTest`, manifest/gen.

**Interfaces:**
- **Consumes:** `Chan`; the checks of the legacy `burnForEvm`.
- **Produces** (Token):
  - **Method:** `public long burnForEvm(BigDecimal amount, String evmAddress)`. Every burn request is added at the source of `burns`.
  - **Getters (text):** `getBurn(long id)` (the `Burn` fields plus `time`); `getBurnsFrom(long id, int n)`; `getNextWithdrawalId()`. No root getters (spec 9.6 §5.5.2).
  - `migrate` comes in Task 18, with `migration` (B3).
- [ ] **Step 1: Failing tests** (`test_burn.py`):
  - `test_burn_rules`; `test_burn_hash_by_contract_initiator_validated_first`;
  - `test_512_burns_one_block_all_accepted` (N2);
  - `test_last_512_kept_older_evicted_no_root`;
  - `test_burn_leaf_is_hash_struct_burn` (the channel `recordHash` and the relayers' archive check);
  - `test_burns_channel_source_acc`.

  Extend the worst case (512 burns in full).
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** spec §5.5.4 (`burnForEvm`) and the C1 rules of revision 9.6, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size**: Token, plus every contract whose `gen/` changed. Expected ≈ 84.5 KB pruned; stop rule as Task 15.
- [ ] **Step 6: Commit** — `feat(token): burn requests`.

---

### Task 17: Token `toExchange`, credit records and buyback slices (R1)

**Files:**
- Create: `contracts/credits/src/token/{Credits,Slices}.java`, `contracts/credits/tests/unit/token/{CreditsTest,SlicesTest}.java`, `contracts/credits/tests/harness/token/test_to_exchange.py`.
- Modify: `contracts/credits/src/token/{Orders,Outer}.java` (the kind-1 credit of a mint order), `StateBudgetTest`, manifest/gen.

**Interfaces:**
- **Consumes:** Tasks 15–16; the epoch and slot logic of the legacy `Rewards`; `Chan`.
- **Produces** (Token):
  - **Method:** `public long toExchange(BigDecimal amount, BigDecimal maxPrice)`. Every credit record (kinds 0, 1, 2) is added at the source of `credits`.
  - **`Credits`:** `open(int kind, byte[] wallet, long units, long price, long now) -> long creditId`; `openCount()`; `long residual(long id)`; `boolean open(long id)`; `void settle(long id, long units)`.
  - **Getters (text):** `getCredit(long id)` (the `ExchangeCredit` fields plus `time|residual`); `getCreditsFrom(long id, int n)`; `getOpenCredits()` (`open|reservedFree|perWallet`); `getEpoch()` (`epoch|slot|sliceBudget|fund`).
- [ ] **Step 1: Failing tests** (`test_to_exchange.py`):
  - `test_amount_bounds`; `test_fee_whole_amount_min_005`;
  - `test_per_wallet_8_open`; `test_last_256_reserved`;
  - `test_mint_order_conversion_takes_any_slot_to_net_at_1024` (N1);
  - `test_credit_leaf_as_created_residual_excluded` (R3);
  - `test_slice_once_per_hour_same_and_regressing_time`; `test_slice_budget_fund_div_168_at_roll`; `test_skipped_slots_not_caught_up`; `test_fees_wait_next_roll`; `test_slice_skipped_when_table_full`;
  - `test_credits_channel_source_acc`.

  `CreditsTest.testResidualAndSettle`. Extend the worst case: 1,024 open credits plus 512 kept (N11).
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** with Decision 11, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size.** Stop rule as Task 15.
- [ ] **Step 6: Commit** — `feat(token): toExchange with per-wallet and reserved limits, credit records, buyback slices`.

---

### Task 18: Token `ExchangeDebits`, the shortfall counter, decisions, block and migration

**Files:**
- Create: `contracts/credits/src/token/Debits.java`, `contracts/credits/tests/unit/token/DebitsTest.java`, `contracts/credits/tests/harness/token/{test_debits.py,test_decisions.py,test_block.py}`.
- Modify: `contracts/credits/src/token/{Outer,TokenParams,Burns,Orders}.java`, `StateBudgetTest`, manifest/gen, `matrix/rows_token.py`.

**Interfaces:**
- **Consumes:** `Credits`, `Ledger`, `Decisions`, `Chan`; the legacy `Params` validation (test variants and initial values accepted).
- **Produces** (Token):
  - **`relay ExchangeDebits`:** `T`, strict `fromId = nextDebitId`, at most 64 ids, payload amounts with 6 decimals (N7). Each debit, void ones included, is added on `debits` (target end). A range with a valid debit that does not fit `EXCHANGE` is refused `limit` and counted (spec 9.6 §5.5.2), until `EXCHANGE` covers it or a `voidShortfall` voids its named debits.
  - **`relay Decision`** (on `decisions.token`, `SeqWin` over `proposalId`): `param` (`bridgeFee`, `minWithdrawal` (two thirds), `swapFee`; a no-op change counts as lowering), `migration`, `block`, `voidShortfall` (≤ 64 debit ids).
  - **Method:** `public long migrate(BigDecimal amount, String newCreditsAddress, String fallbackEvmAddress)`. Its burn requests are added on `burns`.
  - **Getters (text):** `getShortfalls()` (`count|fromId|debitId|voided|writtenOff`); `getDebits()` (`next|void|paid`); `getState()` with `blocked`.
- [ ] **Step 1: Failing tests.**

  `test_debits.py`: `test_strict_from_id`; `test_debits_range_64_and_65`; `test_paid_up_to_residual_credit_settles`; `test_void_debits_counted_no_shortfall` (P3); `test_real_rest_paid_after_false_credit`; `test_settle_exempt_from_holder_rule`; `test_i23_exchange_equals_open_residuals`; `test_debits_channel_target_acc_void_too`; `test_shortfall_refuses_range_counts_and_stops_channel` (an injected bug); `test_debit_paid_only_from_own_credit_backing` (review M-4: a new user's `toExchange` never pays a stuck range); `test_void_shortfall_writes_off_residual_and_credit_settles`; `test_credit_rest_below_001_across_two_ranges` (review M-5).

  `test_decisions.py`: `test_hard_caps_refused_cap`; `test_raising_param_waits_7_days_lowering_at_once`; `test_min_withdrawal_needs_two_thirds`; `test_bridge_fee_and_swap_fee_param_also_targets_mint` (the decision's targets list); `test_void_shortfall_two_thirds_7_days_named_ids_only` (with the 21-day minimum of spec 9.7 item 28 in the README); `test_void_shortfall_64_and_65_ids` (carry: the `voidShortfall` value of 64 ids is about 1,300 characters, above the 1,200 of Task 7's `Decisions` value bound: raise that bound to the measured maximum, `MAX_VALUE`, with its test, or cap the list at the count that fits, and write which into the README); `test_forged_decision_still_capped_and_delayed` (§3.3 item 19); `test_block_target_answers_risk_class`; `test_conflict_kind_refused_state` (it targets Mint).

  `test_block.py` (B3): `test_burn_fee_none_while_blocked`; `test_to_exchange_refused_blocked`; `test_slices_continue_while_blocked`; `test_mint_order_with_fee_refused_while_blocked`; `test_migrate_rules` (only while blocked with a target, 7 days after arrival, no fee, kind 1, `to` = the new vault); `test_migrate_new_address_bridge_refused`.

  Rows: `ExchangeDebits`, and `Decision` for each Token kind. Extend the worst case (64 voided ids, 16 pending decisions).
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size.** Stop rule as Task 15.
- [ ] **Step 6: Commit** — `feat(token): debits bound to credits, shortfall counter, decisions, block and migration`.

---

### Task 19: Token pause with the full level; Token bounds and holder cap

**Files:**
- Create:
  - `contracts/credits/src/token/{Pause,PauseFull}.java` (`Pause` from the WIP's `src/shared/Pause.java`, measured 4,577 B there, moved to `token/`: only Token pauses, Decision 20);
  - `contracts/credits/tests/unit/token/PauseTest.java`, `contracts/credits/tests/harness/token/{test_pause.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/token.py`.
- Modify: `contracts/credits/src/token/{Outer,Gate}.java`, `StateBudgetTest`, manifest/gen (remove `"bounds": "pending:T19"`).

**Interfaces:**
- **Consumes:** Tasks 15–18; the legacy pause tests of Task 14; `Flags` (reason 16).
- **Produces** (Token):
  - **Methods:** `public String pause(String reason)`, `public String approveUnpause(long nonce, boolean unfounded)`.
  - **Getters (text):** `getPause()` (`kind|nonce|by|second|since|fullUntil`, `-1` for none); `getFlag(String nodeWallet, int reason)` (16), on `flags.token`.
  - **Final `MAX_HOLDERS`.** Pause episodes are keyed by node wallet.
- [ ] **Step 1: Failing tests.**

  `test_pause.py`: `test_single_pause_stops_mint_orders_to_exchange_migrate_large_burns`; `test_full_pause_second_distinct_pauser_72h_renewable_by_third`; `test_no_automatic_full_pause` (revision 9.6); `test_u_to_lift_unfounded_flag_30_days`; `test_unfounded_flag_waits_for_room` (Task 8 carry: a full flag table never refuses `approveUnpause`).

  Moved here (B3): `test_small_burn_open_while_paused_closed_full_pause` (§3.3 item 27); `test_to_exchange_refused_paused`; `test_no_slice_while_paused`; `test_debits_refused_in_full_pause_applied_in_single_pause`; `test_mint_order_refused_paused_relayed_later`.

  `test_state_matrix.py`: Token, every column.

  `StateBudgetTest.testTokenWorstCase`, complete: `MAX_HOLDERS` holders, 512 allowances, the order window, 1,024 open credits plus 512 kept, 512 burns, 64 voided ids, 16 pending decisions, the copy, flags, channel ends. Set `MAX_HOLDERS` to the largest multiple of 500 that keeps the state at or below 1.2 MB (Q4).
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder** `tests/bounds/token.py`: every structure filled. Timed: `relay MintOrder` with a conversion; `relay ExchangeDebits` of 64 debits; `toExchange`; `burnForEvm`; a transfer to a new holder at the cap; `relay SignerSet` with 43 and 64 signatures. Dispatch. Expected: PASS.
- [ ] **Step 6: Size.** Token is complete: expected ≈ 84.5 KB pruned (78–90); stop rule as Task 15.
- [ ] **Step 7: Commit** — `feat(token): two-level pause; bounds and holder cap`.

---

### Task 20: Mint port: `mint`, the deposit window, records and mint orders

Mint is new in revision 9.6 (spec §5.5b; ≈ 63 KB pruned). The port has **every method of Task 21 present**.

**Files:**
- Create:
  - `contracts/credits/src/mint/{Outer,Mints,Orders,MintParams,Gate}.java`;
  - `contracts/credits/tests/unit/mint/{MintsTest,OrdersTest,StateBudgetTest}.java`;
  - `contracts/credits/tests/harness/mint/{test_mint.py,test_genesis.py}`, `contracts/credits/tests/harness/matrix/rows_mint.py`.
- Modify: `contracts/credits/tests/harness/certs.py` (`mint_order` reference), manifest/gen (Mint, wave 2, forbid `Json`, `"bounds": "pending:T21"`).

**Interfaces:**
- **Consumes:** from legacy: `Mints`, `MintData`, `MintResult`, the conversion arithmetic of revision 8 §5.7.1; `shared/VaultView`; `Done`; `Chan`.
- **Produces** (Mint):
  - **Method:** `public String mint(long depositId, String to, BigDecimal amount, BigDecimal maxCsPrice, String evmTxHash, String sigs)`. Each mint is added on `mints` (target end) and its order at the source of `mintOrders`.
  - **`relay` types:** `Genesis`; `SignerSet` (on `sets`); `VaultView` (`T`; `blockDepositLimit` from the first `withdrawOnly` view while blocked).
  - **Getters (text):** `getMint(long id)` (`id|status|hash|mask|time|other|otherMask`); `getMintedBelow()`; `getOrder(long id)` (the `MintOrder` fields in catalogue order); `getOrdersFrom(long id, int n)`; `getVaultView()`. Mint keeps the last **1,024** orders (spec 9.7, review H-3) and the last 256 mint records.
  - **`certs.mint_order(amount, params, to_is_genesis, blocked)`:** the reference `(net, fee, conversion)`.
- [ ] **Step 1: Failing tests** (`test_mint.py`):
  - `test_mint_window`; `test_mint_once_done`; `test_mint_needs_t_members_of_mint_copy`;
  - `test_order_arithmetic_matches_certs` (`net + fee + conversion = amount`; the swap fee on the budget, R2 as amended);
  - `test_conversion_skipped_to_each_genesis_address` (N8, nine addresses);
  - `test_blocked_ids_below_limit_no_fee_no_conversion`;
  - `test_mint_never_refused_by_a_table` (N1); `test_orders_kept_1024`;
  - `test_order_getter_matches_mint_order_cert`;
  - `test_mints_channel_order_independent` (deposits 2, 0, 1 give `certs.acc` of 0, 1, 2); `test_mint_orders_channel_source_acc`;
  - `test_types_cover_received_and_emitted`.

  `test_genesis.py`: `test_wrong_set0_hash_refused`; `test_genesis_once`.

  Rows: `Genesis`, `SignerSet`, `VaultView`, `Mint` (through `mint`). `StateBudgetTest.testMintWorstCase`: 256 records, 1,024 orders, the copy, channels; at most 250 KB.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** spec §5.5b ("Mints", "Vault view and block"), then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size.** Expected after Task 21: ≈ 63 KB pruned, ≈ 73 raw (fits without the pruner). Above 90,000 B measured: stop.
- [ ] **Step 6: CI:** add `mint` to `unit` and `harness`.
- [ ] **Step 7: Commit** — `feat(mint): mints by certificate and mint orders`.

---

### Task 21: Mint witness: `reportMintSigs`, orphans, participation, `mismatch`, decisions and block; Mint bounds

**Files:**
- Create: `contracts/credits/src/mint/Witness.java`, `contracts/credits/tests/unit/mint/WitnessTest.java`, `contracts/credits/tests/harness/mint/{test_witness.py,test_decisions.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/mint.py`.
- Modify: `contracts/credits/src/mint/{Outer,Mints,MintParams}.java`, `StateBudgetTest`, manifest/gen (remove `"bounds": "pending:T21"`), `matrix/rows_mint.py`.

**Interfaces:**
- **Consumes:** the orphan counting of the legacy `Status`; `Flags` (reason 8), `Decisions`, `Chan`.
- **Produces** (Mint):
  - **Method:** `public String reportMintSigs(long depositId, String to, BigDecimal amount, BigDecimal maxCsPrice, String evmTxHash, String sigs)`: `ok <joined> <orphans>` or `mismatch`.
  - **`mismatch`:** the second hash at `T` members; `mint` then throws `paused` until `conflict`.
  - **`relay Decision`** (on `decisions.mint`, `SeqWin` over `proposalId`): `param` (`bridgeFee`, `minDeposit`, `conversionRate`, `conversionMin`, `conversionMax`, `swapFee`), `minDeposit`, `conflict` (at once; ends `mismatch`), `block` (at once).
  - **Getters (text):** `getMismatch()` (`depositId|hashA|hashB|since`, or `""`); `getFlag(String nodeWallet, int reason)` (8), on `flags.mint`; `getParticipation(long epoch)`, on `participation.mint` when the epoch ends.
- [ ] **Step 1: Failing tests.**

  `test_witness.py`: `test_report_mint_sigs_participation_10_minutes`; `test_orphans_and_mismatch_at_t_once` (a second other hash marks orphans and starts no second conflict); `test_mismatch_refuses_mint_until_conflict`; `test_orphan_flag_more_than_3_in_7_days_off_at_3`; `test_orphan_flag_waits_for_room` (Task 8 carry); `test_participation_payload_exact`; `test_flags_and_participation_channels_source_acc`.

  `test_decisions.py`: `test_hard_caps_refused_cap`; `test_raising_param_waits_7_days`; `test_conflict_ends_mismatch_at_once`; `test_min_deposit_two_thirds_at_once`; `test_block_target_answers_risk_class`; `test_decisions_channel_seqwin`.

  `test_state_matrix.py`: Mint, every column.

  Rows: `Decision` for each Mint kind. Complete the worst case (orphan marks and participation per member, 2 × 64 flags, 16 pending decisions).
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** spec §5.5b (reports, orphan rule, participation, decisions), then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder** `tests/bounds/mint.py`. Timed: `mint` with 7 and 64 signatures; `reportMintSigs` with 64; `relay SignerSet` with 43 and 64. Dispatch. Expected: PASS.
- [ ] **Step 6: Size.** Mint is complete: expected ≈ 63 KB pruned.
- [ ] **Step 7: Commit** — `feat(mint): mint witness, orphans, participation, conflict state and decisions; bounds`.

---

### Task 22: Custody port: records from `Burn`, roots, `creditsConfirmations`, copy and genesis

Custody keeps the records and proofs (spec §5.6; ≈ 61 KB pruned; the study measured its half at 54.0 KB pruned without `Decisions`).

**Files:**
- Create:
  - `contracts/credits/src/custody/{Outer,Withdrawals,Gate}.java` (the WIP's `Withdrawals`, 4,177 B there), `contracts/credits/src/lib/Roots.java` (the WIP's, 2,578 B, S6);
  - `contracts/credits/tests/unit/custody/{WithdrawalsTest,StateBudgetTest}.java`, `contracts/credits/tests/unit/lib/RootsTest.java`;
  - `contracts/credits/tests/harness/custody/{test_records.py,test_genesis.py}`, `contracts/credits/tests/harness/matrix/rows_custody.py`.
- Modify: manifest/gen (Custody, **wave 2** with `SET0_HASH`, forbid `Json`, types `Burn Decision; FalseClaim`, `"bounds": "pending:T23"`; `CsUsdcLib` lists `Roots`). The WIP's `gen/CsUsdcCustody.java`, `manifest.json` and `src/custody/` are replaced, not merged.

**Interfaces:**
- **Consumes:** the WIP (`task9-wip.patch`): `lib/Roots` (`void add(long id, byte[] leaf)`, `byte[] root(long bucket)`, `byte[] fold(long f)`, `proven(id, path)`), `custody/Withdrawals`; `Decisions`, `Chan`.
- **Produces** (Custody):
  - **`relay` types:** `Genesis`; `SignerSet` (on `sets`; every applied set adds its keys to `signerHistory`, Task 23); `Burn` (majority, strict `withdrawalId = nextWithdrawalId`; on `burns`, target end); `Decision` `param` (`creditsConfirmations` only; on `decisions.custody`).
  - **Getters (text):** `getWithdrawal(long id)` (`id|kind|from|to|creditsTo|fallback|amount|time|hash`); `getWithdrawalsFrom(long id, int n)`; `getWithdrawalRoot(long bucket)`, `getWithdrawalFoldRoot(long fold)`; `getNextWithdrawalId()`; `claimHash(long id, int kind, String to, BigDecimal amount, String creditsTo, String fallback)`.
- [ ] **Step 1: Failing tests.**

  `test_records.py`: `test_burn_majority_strict` (N = 14: 7 `signature`, 8 applied); `test_record_hash_equals_vault_claim`; `test_compaction_buckets_folds_and_limit` (variant `WITHDRAWAL_BUCKET=4L`); `test_record_hash_recomputed_net_le_0_refused`; `test_burn_applies_in_every_state` (no pause; blocked too); `test_param_credits_confirmations_proof_depth`; `test_block_kind_refused_state` (Custody is no `block` target); `test_burns_channel_target_acc`; `test_types_cover_received_and_emitted`.

  `test_genesis.py`: `test_wrong_set0_hash_refused`; `test_genesis_once`; `test_vault_credits_contract_is_custody` (documentation check against the vault's constructor argument in the multi harness, Task 34).

  `RootsTest` from the legacy fold tests, safe under the bucket variant. Rows: `Genesis`, `SignerSet`, `Burn`, `Decision(param)`. `StateBudgetTest.testCustodyWorstCase`: 511 records, 1,023 roots, 256 folds, the copy, channels.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** spec §5.6.1 (Custody) and §5.6.2, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size.** Expected after Task 23: ≈ 61 KB pruned, ≈ 71 raw.
- [ ] **Step 6: CI:** add `custody` to `unit` and `harness`.
- [ ] **Step 7: Commit** — `feat(custody): withdrawal records from Burn, roots and the proof depth`.

---

### Task 23: Custody proofs: `proveFalseSignature`, the signer history, the `FalseClaim` source; Custody bounds

**Files:**
- Create: `contracts/credits/src/custody/{Proof,History,FalseClaims}.java` (`Proof` from the WIP, 2,528 B there, without its bond and key lookups), `contracts/credits/tests/unit/custody/{ProofTest,HistoryTest}.java`, `contracts/credits/tests/harness/custody/{test_proofs.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/custody.py`.
- Modify: `contracts/credits/src/custody/Outer.java`, `StateBudgetTest`, manifest/gen (remove `"bounds": "pending:T23"`), `matrix/rows_custody.py`.

**Interfaces:**
- **Consumes:** Task 22; `Claims`, `Secp`, `Merkle`, `Roots`, `Chan`.
- **Produces** (Custody):
  - **Method:** `public long proveFalseSignature(long id, int kind, String to, BigDecimal amount, String creditsTo, String fallback, String sigHex, String merklePath)` returns the `falseId`.
  - **`History`:** every key of every applied copy set since set 0 → node wallet, with the false-claim mark (≤ 2,048).
  - **False-claim records:** the last 256 in full, then the counter; each added at the source of `falseClaims`.
  - **Getters (text):** `getFalseClaim(long falseId)` (the `FalseClaim` fields in catalogue order); `getFalseClaimOf(String signer)` (`falseId` or `""`); `getSignerHistory(int from, int count)` (`signer|nodeWallet|marked` lines).
- [ ] **Step 1: Failing tests** (`test_proofs.py`):
  - `test_false_cases`: kept record, bucket path, fold path; kind 1 included; `proofDepth` 200 s;
  - `test_honest_signature_not_provable`;
  - `test_signer_must_be_in_history`: a key never in the copy refused `proof`; a rotated-out key still provable;
  - `test_one_false_claim_per_key_done`;
  - `test_prover_not_node_wallet_of_key`;
  - `test_proof_open_in_every_state_and_blocked`;
  - `test_history_bound_2048_set_still_applies` (review L-6: Registry registers at most 2,048 keys; Custody applies every set);
  - `test_false_claim_getter_matches_cert`;
  - `test_false_claims_channel_source_acc`.

  `test_state_matrix.py`: Custody, every column. Complete the worst case (2,048 history entries, 256 false claims, 16 pending decisions).
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** spec §5.6.4 (the Custody part), then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder** `tests/bounds/custody.py`: roots with the bucket variant; timed: `relay Burn` with 33 and 64 signatures; `proveFalseSignature` with a fold path; `relay SignerSet` with 43 and 64 signatures at N = 64; every getter. Dispatch `bounds: CsUsdcCustody`. Expected: PASS.
- [ ] **Step 6: Size.** Custody is complete: expected ≈ 61 KB pruned.
- [ ] **Step 7: Commit** — `feat(custody): proofs, signer history and false-claim records; bounds`.

---

### Task 24: Registry port: records, the `Bind` of every key, signer sets, status counter

Registry is wave 1 with Bonds (≈ 80–85 KB pruned projected; no `Copy`).

**Files:**
- Create:
  - `contracts/credits/src/registry/{Outer,Registry,Sets,Versions,Gate}.java`;
  - `contracts/credits/tests/unit/registry/{RegistryTest,SetsTest,StateBudgetTest}.java`;
  - `contracts/credits/tests/harness/registry/test_registry.py`.
- Modify: manifest/gen (Registry, wave 1, `"bounds": "pending:T26"`).

**Interfaces:**
- **Consumes:**
  - from legacy: `Registry`, `Relayer`, `SetRec`, `SignerSetRecord`, `SignerUse`, `Status`; the bond, digest, pause and vote data are removed;
  - `shared/Bind`, with Registry's own address as `creditsContract` (N3);
  - `Chan`. Task 8's ruling: `Core` does not force `Copy` on Registry.
- **Produces** (Registry):
  - **Methods:** `public long applyRelayer(String evmWallet, String evmSigner, String csReturn, String signatureUrl, String nodeApi, String version, String walletSig, String signerSig)`; `public void cancelApplication()`; `public void setSignatureUrl(String url)`; `public void setRelayerReturn(String csReturn, String walletSig)`; `public void rotateSigner(String evmSigner, String walletSig, String signerSig)`; `public void leave(String walletSig)`.
  - **Getters (JSON, legacy names):** `getRelayers()`, `getRelayer(long id)` (with the legacy keys that remain; `inactiveSince` required), `getSignerSet(long nonce)`, `getApplyNonce(String nodeWallet)`, `getVersions()`. New: `getBind(long id, int keyIndex)`: `{"nodeWallet","evmWallet","evmSigner","csReturn","nonce","walletSig","signerSig"}`; `getRelayerStatus(String nodeWallet)`: the `RelayerStatus` fields in catalogue order.
  - **Channels:** every recorded set from nonce 1 at the source of `sets` (eight targets), every status change at the source of `statuses` (Bonds, Attest, Tally).
- [ ] **Step 1: Failing tests** (legacy registry tests moved, plus `test_registry.py`):
  - `test_apply_no_bond_check_both_signatures` (the bond is Attest's `B`, read from Bonds);
  - `test_apply_csreturn_bridge_address_refused` (the nine addresses);
  - `test_bind_of_every_key_kept`; `test_status_counter_global_on_every_change`;
  - `test_rotate_refused_while_applied_or_no_new_set`; `test_leave_rules`;
  - `test_64_records_evicts_oldest_rejected_7_days`;
  - `test_set_recorded_on_membership_change_only_one_per_call`;
  - `test_sets_and_statuses_channel_source_acc`;
  - `test_get_relayer_inactive_since`;
  - `test_types_cover_received_and_emitted`.

  `StateBudgetTest.testRegistryWorstCase`: 64 records × 16 `Bind`s, 2,048 of history, nonce floors, 64 sets plus 256 hashes, flags and `seq`s, channel ends with the four `flags` `SeqWin`s (Token, Attest, Tally, Mint). At most 550 KB.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** spec §5.8, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size** (Decision 19): expected ≈ 80–85 KB pruned after Task 26; its lever is text getters (owner, interface change). Above 90,000 B measured after levers 2–3: stop.
- [ ] **Step 6: CI:** add `registry`.
- [ ] **Step 7: Commit** — `feat(registry): relayer records with every Bind, sets and status counter`.

---

### Task 25: Registry bootstrap by certificate, genesis, `activate` and `post`

**Files:**
- Create: `contracts/credits/src/registry/Boot.java`, `contracts/credits/tests/unit/registry/BootTest.java`, `contracts/credits/tests/harness/registry/{test_bootstrap.py,test_activate.py}`, `contracts/credits/tests/harness/matrix/rows_registry.py`.
- Modify: `contracts/credits/src/registry/Outer.java`, `StateBudgetTest`, manifest/gen.

**Interfaces:**
- **Consumes:** from legacy: the bootstrap and set-0 rules of `Life` and `LinkPayload`, the Bootstrap counting rule; `Genesis.check` (own key, recorded set-0 hash, nine addresses).
- **Produces** (Registry):
  - **`relay` types:** `BootstrapConditions`; `Genesis`; `ConditionsDay` (on `conditionsDays`); `VoteOutcome` (on `voteOutcomes`).
  - **Methods:** `public void activateBootstrap()`; `public String activate(long relayerId)`; `public String updateStatus(long relayerId)`; `public void post(String type, String key, String sigHex)`.
  - **Getter:** `getBootstrap(long day)`, per subject `{"id","D","T","F","B"}` (`B` read by the applicants from Bonds).
- [ ] **Step 1: Failing tests.**

  `test_bootstrap.py`: `test_value_counts_with_3_applicants_2_signers_more_than_half_of_others`; `test_today_or_yesterday_only`; `test_signers_must_be_applied_applicants`; `test_activate_bootstrap_3_with_dtfb_true`; `test_activation_counts_conditions_by_rule_from_tallies`; `test_versions_limit_deterministic`; `test_awaiting_vault_leave_rerecords_or_back_to_bootstrap` (N7); `test_genesis_set0_equal_normal_applicants_vote_start_now`; `test_genesis_nine_addresses`; `test_genesis_once` (Task 7 carry).

  `test_activate.py`: `test_activate_needs_passed_vote_matching_vote_start_and_conditions_day`; `test_vote_outcome_majority_not_t` (H4); `test_retries_until_passed_at_90_days_then_rejected`; `test_rejected_on_failed_outcome_and_at_vote_end_90`; `test_64_active_limit`; `test_post_records_nothing` (`post` accepts the four new type names); `test_conditions_and_votes_channel_target_acc`.

  Rows: `BootstrapConditions`, `Genesis`, `ConditionsDay`, `VoteOutcome`. Extend the worst case.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** spec §5.14 steps 3–10 and `activate`, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size.** Stop rule as Task 24.
- [ ] **Step 6: Commit** — `feat(registry): bootstrap by certificate, genesis, activate and post`.

---

### Task 26: Registry inputs: `RelayerFlag`, `Slashed`, `Decision`; Registry bounds

**Files:**
- Modify: `contracts/credits/src/registry/{Outer,Registry}.java`, `StateBudgetTest`, manifest/gen (remove `"bounds": "pending:T26"`), `matrix/rows_registry.py`.
- Create: `contracts/credits/tests/harness/registry/{test_status.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/registry.py`.

**Interfaces:**
- **Consumes:** the legacy `Status` rules.
- **Produces** (Registry):
  - **`relay RelayerFlag`:** majority, on and off. Allowed pairs (Decision 5): source 1 (Token) with 16; source 9 (Mint) with 8; source 5 with 2; source 6 with 1 and 4; any other pair, Custody's 2 and Bonds' 8 included, throws `state`. Added on `flags.<source>` (target ends, one `SeqWin` per source) on first receipt, also when superseded.
  - **`relay Slashed`:** majority, from Bonds; on `slashes` (target end).
  - **`relay Decision`:** `admitVersion`, `retireVersion`, `block`; on `decisions.registry`.
  - Thresholds come from the latest recorded set, as a member count.
- [ ] **Step 1: Failing tests** (`test_status.py`): `test_inactive_while_any_reason_active_again_without_vote`; `test_flag_seq_per_source_wallet_reason`; `test_flag_source_reason_pairs_revision_9_6`; `test_participation_not_applied_below_max_3_t`; `test_divergence_member_7_days`; `test_unfounded_30_days`; `test_slashed_terminal_out_of_next_set_keeps_slash_id`; `test_version_admit_retire_14_days_grace`; `test_block_closes_apply_activate`; `test_block_target_answers_risk_class`; `test_status_published_with_next_seq`; `test_refreshes_at_most_16_per_call`; `test_flag_slash_decision_channel_target_acc`.

  `test_state_matrix.py`. Rows: `RelayerFlag`, `Slashed`, `Decision`.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder.** State: every structure, including nonce floors and history (S16). Timed: `applyRelayer` with an eviction; `rotateSigner`; `leave`; `relay RelayerFlag` with 33 and 64 signatures; `updateStatus` with 16 refreshes. Dispatch. Expected: PASS.
- [ ] **Step 6: Size.** Registry is complete: expected ≈ 80–85 KB pruned; stop rule as Task 24.
- [ ] **Step 7: Commit** — `feat(registry): flags, slashes and decisions by certificate; bounds`.

---

### Task 27: Attest port: attestations, conditions with `B` read from Bonds, participation reports, status mirror

**Files:**
- Create:
  - `contracts/credits/src/attest/{Outer,Attest,Trust,Gate}.java`, `contracts/credits/src/shared/{Tallies,Mirror}.java`;
  - `contracts/credits/tests/unit/attest/{AttestTest,TrustTest,StateBudgetTest}.java`;
  - `contracts/credits/tests/harness/attest/test_attest.py`, `contracts/credits/tests/harness/matrix/rows_attest.py`.
- Modify: manifest/gen (Attest, wave 2, `"bounds": "pending:T28"`).

**Interfaces:**
- **Consumes:** from legacy: `Attest`, `Trust`, `Tally` (renamed `ExactTally` in `shared/Tallies`), `ElemTally`. The kinds `vault`, `link`, `voters`, `payees` and `reservePayees` are removed.
- **Produces** (Attest):
  - **Method:** `public String attest(long period, String kind, String payload, String version)`.
  - **`relay` types:** `Genesis`; `SignerSet` (on `sets`); `RelayerStatus` (majority; on `statuses`). The mirror supplies the subjects.
  - **Getters (JSON):** `getAttestation(String kind, long period, int chunk)`, `getConditions(long id)`, `getTrust(String wallet)`, `getReportDays()`.
  - **`Mirror implements Serializable`:** `void apply(Cert status)`; `int status(long relayerId)`, `byte[] node(long relayerId)`; `long seq(byte[] node32)`; bounded at 64 records.
- [ ] **Step 1: Failing tests** (legacy attestation tests moved, plus `test_attest.py`): `test_conditions_dtfb_per_element_positive_t_negative_majority` (`B` is the relayers' reading of Bonds' `getBond` and `getKey`); `test_own_entry_uuuu`; `test_period_validated_before_slot_used`; `test_same_payload_reevaluates_other_limit`; `test_four_hashes_eviction_rejoin_only_existing`; `test_participation_days_independent_or_ed`; `test_trusted_false_only_with_20_report_days`; `test_condition_divergence_two_days_rewards_only`; `test_mirror_follows_status_seq`; `test_types_cover_received_and_emitted`.

  Rows: `Genesis`, `SignerSet`, `RelayerStatus`. `StateBudgetTest.testAttestWorstCase`: at most 300 KB.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size**: expected ≈ 82 KB pruned after Task 28; levers: text getters, digests (owner). Stop rule as Task 24.
- [ ] **Step 6: CI:** add `attest`.
- [ ] **Step 7: Commit** — `feat(attest): conditions with the bond element, reports and status mirror`.

---

### Task 28: Attest outputs and decisions; Attest bounds

**Files:**
- Modify: `contracts/credits/src/attest/{Outer,Attest}.java`, `StateBudgetTest`, manifest/gen (remove `"bounds": "pending:T28"`), `matrix/rows_attest.py`.
- Create: `contracts/credits/tests/harness/attest/{test_outputs.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/attest.py`.

**Interfaces:**
- **Consumes:** `Mirror`, `Flags`, `Decisions`, `Chan`.
- **Produces** (Attest):
  - **`relay Decision`:** `admitVersion`, `retireVersion`, `param` (delegation minimum, donors, maximum donor share), `block`; on `decisions.attest`.
  - **Getters:** `getConditionsDay(long day)`, at the source of `conditionsDays` when the day ends; `getFlag(String nodeWallet, int reason)` (2), on `flags.attest`; `getParticipation(long epoch)`, on `participation.attest`.
- [ ] **Step 1: Failing tests** (`test_outputs.py`): `test_conditions_day_payload_lists_four_true`; `test_conditions_flag_30_decided_false_days_on_ok_run_off`; `test_conditions_flag_waits_for_room` (Task 8 carry); `test_participation_less_one_per_divergence`; `test_delegation_param_caps`; `test_block`; `test_block_target_answers_risk_class`; `test_attest_channels_source_acc`.

  `test_state_matrix.py`. Row: `Decision`.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder.** State: 64 subjects, 1,024 trusted wallets, 30 report days, 4 hashes per key, flags, channels with the `statuses` `SeqWin`. Timed: `attest` of a 128-wallet report; conditions for 64 subjects; `relay RelayerStatus` with 64 signatures. Dispatch. Expected: PASS.
- [ ] **Step 6: Size.** Attest is complete: expected ≈ 82 KB pruned; stop rule as Task 24.
- [ ] **Step 7: Commit** — `feat(attest): certified outputs and decisions; bounds`.

---

### Task 29: Tally port: voters and the community vote

**Files:**
- Create: `contracts/credits/src/tally/{Outer,Voters,Gate}.java`, `contracts/credits/tests/unit/tally/{VotersTest,StateBudgetTest}.java`, `contracts/credits/tests/harness/tally/test_vote.py`, `contracts/credits/tests/harness/matrix/rows_tally.py`.
- Modify: `contracts/credits/src/shared/Mirror.java` (adds `voteStart`, `voteEnd` and `csReturn`; same bound and `seq` rule, N5), manifest/gen (Tally, wave 2, `"bounds": "pending:T31"`; Attest's `gen/` changes too: size rule).

**Interfaces:**
- **Consumes:** the legacy `Voters` and `Voter`; `shared/Tallies`, `Mirror`.
- **Produces** (Tally):
  - **Methods:** `public long registerVoter()`; `public String submitVoters(long day, int chunk, String payload, String version)`; `public void voteApplication(long relayerId, boolean yes)`.
  - **`relay` types:** `Genesis`; `SignerSet` (on `sets`); `RelayerStatus` (on `statuses`).
  - **Getters (JSON):** `getVoter(String)`, `getVoters(int from, int count)`; `getApplication(long relayerId)`; `getVoteOutcome(long relayerId)`: the `VoteOutcome` fields, or `""`, at the source of `voteOutcomes` when decided.
  - The vote runs in block time (S14). The rule behind `vote closed while blocked` is gated by the flag that Task 31 wires (B3).
- [ ] **Step 1: Failing tests** (legacy voter tests moved, plus `test_vote.py`): `test_register_voter_every_state_1024_slots_eviction`; `test_voter_with_open_vote_not_evicted`; `test_vote_only_registered_strictly_before_vote_start`; `test_member_votes_as_relayer_once`; `test_passes_third_of_members_and_third_of_eligible_max1_guard`; `test_rejected_at_vote_end`; `test_outcome_getter_matches_vote_outcome_cert`; `test_vote_outcomes_channel_source_acc`; `test_types_cover_received_and_emitted`.

  Rows: `Genesis`, `SignerSet`, `RelayerStatus`. Start `StateBudgetTest.testTallyWorstCase`.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size:** Tally and Attest. Expected for Tally after Task 31: ≈ 84–89 KB pruned, the tightest of the four unchanged contracts; its lever is text getters (owner). Stop rule as Task 24.
- [ ] **Step 6: CI:** add `tally`.
- [ ] **Step 7: Commit** — `feat(tally): voters and the community vote`.

---

### Task 30: Digests, the divergence flag and the channel words of nine contracts

**Files:**
- Create: `contracts/credits/src/tally/Digests.java`, `contracts/credits/tests/unit/tally/DigestsTest.java`, `contracts/credits/tests/harness/tally/test_digests.py`.
- Modify: `contracts/credits/src/tally/Outer.java`, `StateBudgetTest`, manifest/gen, `contracts/credits/tests/harness/certs.py` (`digest_words(snapshots, vault_values) -> bytes`, the spec 9.6 §7.6 layout).

**Interfaces:**
- **Consumes:** the legacy `Digests`; `Snap` with its channel words.
- **Produces** (Tally):
  - **Method:** `public String submitDigest(long period, String digestHash, String version)`.
  - **Getters:** `getDigests()`; `getFlag(String nodeWallet, int reason)` (1, 4), on `flags.tally`.
  - The reference encoding of the digest over the nine snapshots in contract-id order (Decision 5), for the relayer plan.
  - **`getSnapshot` shape** (Task 8 carry, settled here and pinned in Task 38): JSON contracts `{"period","words":["0x…",…]}`, text contracts `period|0x…|0x…`, the words in the order of spec §7.6.
- [ ] **Step 1: Failing tests** (`test_digests.py`): `test_current_or_previous_hour_one_per_member`; `test_t_active_submitters_fix_digest_others_marked` (the first hash to reach `T` wins, documented); `test_inactive_compared_not_counted`; `test_divergence_3_of_24_flag_seq`; `test_divergence_flag_waits_for_room` (Task 8 carry); `test_same_hash_repeat_recounts_after_t_drop`; `test_snapshot_carries_channel_words` (each contract's `getSnapshot` ends with its channel words in table order); `test_snapshot_shape_json_and_text`; `test_digest_reference_covers_nine_in_order` (`certs.digest_words` over nine snapshots equals the spec layout; a changed channel word changes the digest).
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size.** Stop rule as Task 24.
- [ ] **Step 6: Commit** — `feat(tally): digests, divergence flag and channel words of nine contracts`.

---

### Task 31: Reward accounting: `Participation` from Mint and Attest, `Payees`, `closeAccounting`, `Payout`; Tally bounds

**Files:**
- Create: `contracts/credits/src/tally/Accounting.java`, `contracts/credits/tests/unit/tally/AccountingTest.java`, `contracts/credits/tests/harness/tally/{test_accounting.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/tally.py`.
- Modify: `contracts/credits/src/tally/Outer.java`, `StateBudgetTest`, manifest/gen (remove `"bounds": "pending:T31"`), `matrix/rows_tally.py`.

**Interfaces:**
- **Consumes:** the legacy `Rewards`: eligibility, split, owner-share snapshot, pending shares per slot, the departed table.
- **Produces** (Tally):
  - **`relay` types:** `Participation`: majority, sources Mint (9) and Attest (5); on `participation.attest` and `participation.mint` (target ends); `Payees`: `T`, from a member of the copy; `Decision`: `param ownerShare`, versions, `block`; on `decisions.tally`.
  - **Method:** `public String closeAccounting(long epoch)` returns `done` or `more`.
  - **Getters:** `getAccounting(long epoch)`: `{"epoch","sources","closed","parts","eligible"}`; `getPayout(long epoch, int part)`, at the source of `payouts` when recorded; `getFlag(node, 1)`.
- [ ] **Step 1: Failing tests** (`test_accounting.py`): `test_close_after_both_sources_or_2_days` (the sources are Mint and Attest); `test_participation_source_token_refused` (source 1 throws `state`); `test_close_accounting_at_epoch_boundary`; `test_eligible_member_whole_epoch_80_percent`; `test_owner_share_snapshot_20_percent_to_csreturn_from_status`; `test_payees_pro_rata`; `test_payees_16_and_17`; `test_small_parts_merge_into_csreturn`; `test_parts_at_most_64_wallets_sum_1e9`; `test_pending_shares_never_redistributed`; `test_low_participation_flag_two_epochs_cleared_on_recovery`; `test_participation_flag_waits_for_room` (Task 8 carry); `test_owner_share_cap_50`; `test_vote_closed_while_blocked` (B3); `test_block_target_answers_risk_class`; `test_participation_and_payouts_channel_acc`.

  `test_state_matrix.py`. Rows: `Participation`, `Payees`, `Decision`. Complete the worst case.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder.** State: 1,024 voters, 64 members' digests over 24 periods, 4 epochs, 64 lists of 16 payees, flags, channels. Timed: `closeAccounting` with 64 members; `voteApplication`; `submitDigest`; `relay Payees` with 64 signatures. Dispatch. Expected: PASS.
- [ ] **Step 6: Size.** Tally is complete: expected ≈ 84–89 KB pruned; stop rule as Task 24.
- [ ] **Step 7: Commit** — `feat(tally): reward accounting from Mint and Attest participation, payout parts; bounds`.

---

### Task 32: Gov port: proposals, votes, execution and the `Decision` source of seven targets

**Files:**
- Create: `contracts/credits/src/gov/{Outer,Gov,GovParams,Gate}.java`, `contracts/credits/tests/unit/gov/{GovTest,StateBudgetTest}.java`, `contracts/credits/tests/harness/gov/test_gov.py`, `contracts/credits/tests/harness/matrix/rows_gov.py`.
- Modify: manifest/gen (Gov, wave 2, **no `Decisions` module**, `"bounds": "pending:T33"`).

**Interfaces:**
- **Consumes:** from legacy: `Gov`, `Proposal`, `World`, `Gov.Parsed`, and `Params` (format checks only, plus the hard ranges of the band parameters and the price, which no contract receives since revision 9.6).
- **Produces** (Gov):
  - **Methods:** `public long propose(String kind, String key, String value)`; `public String vote(long proposalId, boolean yes)`; `public String execute(long proposalId)`; `public void attachReserveList(long proposalId, String payload)`.
  - **`relay` types:** `Genesis`; `SignerSet` (on `sets`).
  - **Getters (JSON):** `getProposal(long id)`; `getDecision(long proposalId)`: `{"proposalId","kind","seq","key","value","executedAt","targets"}`, `targets` per Decision 5 (never Exchange or Gov); `getBandParams()`: the executed band parameters and price with their execution times, for the relayers' `BandDay`.
  - **Decisions channel:** each executed decision at the source of `decisions.<target>`, for each of its targets among Token, Custody, Registry, Attest, Tally, Bonds, Mint.
- [ ] **Step 1: Failing tests** (legacy governance tests moved, plus `test_gov.py`): `test_propose_member_text_limits`; `test_vote_changeable_until_voting_end`; `test_majority_and_two_thirds_count_copy_now`; `test_execution_window_delayed_kinds_from_max_passed_voting_end_21_days`; `test_immediate_kinds_from_passed_at`; `test_open_bounds_32_3_per_creator_4_reserved_48_records`; `test_victim_by_seq_never_latest_vault_action`; `test_seq_per_kind_key`; `test_reimburse_list_hash_bound_votes_refused_until_attached`; `test_decision_getter_matches_cert_fields`; `test_targets_revision_9_6` (each kind's targets per Decision 5; `price` and the band parameters target nothing and show in `getBandParams`); `test_band_param_hard_ranges_refused_format` (`bandMinTrade` one of four values); `test_decisions_channel_one_source_end_per_target` (seven ends); `test_relay_decision_refused_state` (Gov receives none); `test_types_cover_received_and_emitted`.

  Rows (S12): `Genesis` and `SignerSet`. `StateBudgetTest.testGovWorstCase`: proposals, records, the copy, seven channel ends; at most 200 KB.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** spec §5.9.3, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size**: expected ≈ 83 KB pruned after Task 33; its lever (owner): no parameter validation, −5.9 KB. If Task 14 reported that the 256-subject ceiling of `Decisions` can be reached, the controller decides here between that ceiling and a global decision `seq` per target in Gov (Task 7 carry), before Task 33.
- [ ] **Step 6: CI:** add `gov`.
- [ ] **Step 7: Commit** — `feat(gov): proposals, votes, execution and decisions to seven targets`.

---

### Task 33: Gov inputs: `Slashed`, the per-slash reserve rules, block, `bondRelease`, vault actions; Gov bounds

**Files:**
- Modify: `contracts/credits/src/gov/{Outer,Gov}.java`, `StateBudgetTest`, manifest/gen (remove `"bounds": "pending:T33"`), `matrix/rows_gov.py`.
- Create: `contracts/credits/tests/harness/gov/{test_slashed.py,test_reserve_rules.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/gov.py`.

**Interfaces:**
- **Consumes:** Task 32; the legacy reserve compaction rules (from the WIP's `Reserve`, the part Bonds left out). Appeals live in Bonds since spec 9.7 (Task 14).
- **Produces** (Gov):
  - **`relay Slashed`:** majority, from Bonds; creates a slash record (≤ 64, the oldest pooled one evicted first); on `slashes` (target end).
  - **Reserve rules:** `uphold` (key the `slashId`, value of kind `reserve`, two thirds, an immediate kind) proposable for any `slashId`, whether or not Gov holds its `Slashed` (spec 9.8, review L-b: Bonds checks the slash); `return` allowed (an early return); the automatic `prover` proposal 30 days after the `Slashed` arrival (relayers sign it only when Bonds shows no appeal or an applied `uphold`); pooling 30 days after arrival once the executed decisions took all of it, or at `max(arrival, appealAt) + 90 days`; `return`/`prover` for a pooled slash refused; `pool` reimbursements allowed.
  - **Getter:** `getSlash(long slashId)` (JSON: the `Slashed` fields, `arrivedAt`, `pooled`); `@Getter getApproved()` in the legacy format, ordered by `executedAt`, with a per-kind `seq`.
  - **`block`:** executing it sets Gov's own flag. **`bondRelease`** (kind 14): refused `state` unless Gov's block flag is set; majority; delayed window; targets Bonds only.
- [ ] **Step 1: Failing tests.**

  `test_slashed.py`: `test_slashed_majority_creates_reserve_record`; `test_auto_prover_proposal_30_days_after_arrival`; `test_manual_prover_when_slashed_withheld`; `test_get_approved_cap_gas_min_deposit_block_migration_seq`; `test_migration_only_while_blocked` (B3); `test_bond_release_only_while_blocked_majority_bonds_only`; `test_slashes_channel_target_acc`.

  `test_reserve_rules.py`: `test_uphold_immediate_two_thirds_by_slash_id_without_slashed`; `test_early_return_allowed`; `test_pooling_rules_and_pool_reimburse`.

  `test_state_matrix.py`. Row: `Slashed`.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement**, then **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder.** State: 32 open proposals, 48 records, 64 slash records, 4 reserve lists, channels. Timed: `vote`, `execute`, `propose`, `relay Slashed` with 33 and 64 signatures. Dispatch. Expected: PASS.
- [ ] **Step 6: Size.** Gov is complete: expected ≈ 83 KB pruned; stop rule as Task 24.
- [ ] **Step 7: Commit** — `feat(gov): slashes and reserve rules, block, bondRelease and vault actions; bounds`.

---

### Task 34: Multi-contract harness and relay simulator: the §12.1 scenarios with nine contracts

**Files:**
- Create:
  - `contracts/credits/tests/relay/{__init__.py,sim.py,vault_model.py,invariants.py}`;
  - `contracts/credits/tests/harness/multi/{conftest.py,test_genesis.py,test_flows.py,test_slashing.py,test_admission.py,test_epoch.py,test_governance.py,test_life.py}`.
- Modify: `contracts/credits/tests/compare_traces.py` (several contracts per test); `.github/workflows/contract.yml` (`multi` in the `harness` matrix, every push).

**Interfaces:**
- **Consumes:** every contract's Interfaces; `TestSigner`; the catalogue; the channel table; `certs.band_day`, `certs.mint_order`.
- **Produces:**
  - **`class Bridge9`:** `deploy_first_wave()` (Registry, Bonds), `deploy_second_wave(set0_hash)` (the seven), `contracts: dict[str, Contract]`, `genesis()` (nine relays); each deploy through `deploy_contract` with the race retry; `multi/conftest.py` keeps the `client_timeout=None` wrap.
  - **`class RelaySim`:** `__init__(self, bridge9, relayers, vault: VaultModel, *, transport)`. `pump(max_rounds=20) -> list[str]` reads every source getter and signs every true fact, including the derived ones: `BandDay` from `getBandDay` and Gov's `getBandParams` (`certs.band_day`), `BondClear` from Bonds' exits, Custody's false claims and the vault model's paid claims. Order (§7.10): sets to the eight copies first; then `Burn` and `ExchangeDebits` in order; then every superseding change; then the rest.
  - **Transports:** `HarnessTransport` here; `NetworkTransport` in Task 37.
  - **`VaultModel`:** `deposit(to, amount, max_cs_price) -> deposit_id`, `claim(withdrawal_id)`, `view(hour) -> list`, `paid_claims() -> list`.
  - **`invariants.check(bridge9, vault) -> None`:** I1 (deposits in flight in Mint and in mint orders counted), I2, I5, I23, equal copy nonces (eight copies), and every channel aligned once the relays settle.
  - **`invariants.alignment(bridge9) -> dict[str, str]`:** the reference of the relayer's `alignment` command.
- [ ] **Step 1: Failing scenarios.** Each calls `invariants.check` after every `pump`.
  - `test_genesis_two_waves_same_get_genesis_hash` (Registry and Bonds first; nine equal hashes);
  - `test_deposit_two_hops_with_conversion` (`Mint` to Mint, `MintOrder` to Token, the credit to Exchange, the debits back);
  - `test_withdrawal_through_burn`;
  - `test_buy_through_to_exchange`;
  - `test_proof_false_claim_slash_then_slashed_to_registry_and_gov_appeal_in_bonds` (§3.3 item 25);
  - `test_fabricated_false_claim_reverse_check_and_return_after_60_days` (§3.3 item 38);
  - `test_block_with_pending_mint_orders_credited_in_full` (C-2);
  - `test_token_pause_300_deposits_then_unpause_all_credited` (H-3);
  - `test_leaver_bond_by_bond_clear` (§3.3 item 32);
  - `test_band_day_from_a_day_of_fills` (§3.3 item 34);
  - `test_admission_end_to_end` (`B` read from Bonds);
  - `test_epoch_slices_accounting_payout` (participation from Mint and Attest);
  - `test_governance_delays_and_targets`;
  - `test_block_end_of_life_migration`.
- [ ] **Step 2: Run, expect FAIL** — `python3 -m pytest contracts/credits/tests/harness/multi -q …`, locally on one jar.
- [ ] **Step 3: Implement** the signatures above.
- [ ] **Step 4: Run, expect PASS.** CI on both jars, traces compared per contract (§13.2 item 16).
- [ ] **Step 5: Size:** no `gen/` change; if one is needed, Decision 19 for that contract.
- [ ] **Step 6: Commit** — `test(credits): nine-contract harness with a relay simulator, invariants and channel alignment`.

---

### Task 35: Fault mode, cross-contract attacks and certificate coverage

**Files:**
- Modify: `contracts/credits/tests/relay/sim.py` (fault options), `contracts/credits/README.md` (section "Residual risks").
- Create: `contracts/credits/tests/harness/multi/{test_faults.py,test_attacks.py}`, `contracts/credits/tests/harness/matrix/test_coverage.py`.

**Interfaces:**
- **Consumes:** Task 34; every matrix row.
- **Produces:**
  - `RelaySim(…, faults=Faults(withhold: set[str] = (), delay_s: dict[str, int] = {}, reorder: bool = False, duplicate: bool = False, replay: bool = False, colluders: list[int] = []))`.
  - `test_coverage.py`: `test_every_type_target_pair_has_a_row` (the 21 types; (Mint, Mint) through `mint`); `test_every_contract_refuses_unlisted_types`; `test_no_row_declares_zero_checks`; `test_manifest_types_cover_catalogue` (Task 6b carry: every type a contract receives or emits is in its `"types"`, and no other).
- [ ] **Step 1: Failing tests.**

  `test_faults.py`:
  - `test_t_minus_1_offline_nothing_moves_then_resumes`;
  - `test_withhold_each_type_nothing_moves_wrongly` (parametrized over the catalogue; `alignment` shows a lag on that channel, §3.3 item 20);
  - `test_withhold_mint_order_deposit_waits_in_mint`;
  - `test_copy_lag_counts_own_members_then_catches_up` (item 15; eight copies);
  - `test_reorder_duplicate_replay_done_and_state_equal`;
  - `test_512_burns_512_credits_520_debits_one_minute` (N2, C1; evicted records certified from the sim's archive checked by replay of the source);
  - `test_512_to_exchange_then_deposit` (N1); `test_1000_to_exchange_fee_and_limit` (R1, P2);
  - `test_skipped_status_change_shows_misalignment` (Decision 18);
  - `test_never_delivered_record_out_of_window_stays_misaligned` (Decision 18: `late` and `stale`);
  - `test_band_day_withheld_band_frozen`;
  - `test_bond_clear_withheld_by_n_minus_two_thirds_plus_1`;
  - `test_burst_above_512_in_one_block_rebuilt_by_replay` (review M-3; the sim's replay against the deployed bytes);
  - `test_false_claim_evicted_before_signing_from_archive` (review M-2);
  - `test_false_claim_before_bind_refused_then_applies` (review M-1).

  `test_attacks.py`:
  - `test_majority_false_burn_records_differ_request_kept` (item 18);
  - `test_majority_false_credit_void_debits_no_shortfall` (item 17; kind 1 up to 100 csUSDC, item 36);
  - `test_t_false_debits_bounded_by_exchange_balance`;
  - `test_vote_outcome_at_t_below_majority_refused`;
  - `test_slashed_without_slash_releases_bond_after_bond_clear`;
  - `test_stranger_genesis_second_wave_refused` (item 21; seven contracts);
  - `test_unbonded_member_listed` (item 24);
  - `test_key_lives_and_rotations` (P1);
  - `test_rotation_in_registry_only_relayed_before_set` (H1);
  - `test_unbound_key_slashed_after_7_days` (item 30);
  - `test_undeliverable_claim_evicted_at_180_days` (item 29);
  - `test_void_shortfall_named_only` (item 28);
  - `test_small_burn_during_pause` (item 27);
  - `test_coalition_withholds_false_claim_n7_bonds_frozen` (item 25: a coalition of 4 of 7 signs a false claim and withholds its `FalseClaim`; Custody keeps the record; no `BondClear` of the coalition reaches 5; at N = 15 the 8 honest relayers apply it);
  - `test_false_claim_n14_gap` (7 colluders of 14 withhold; 7 honest cannot reach 8);
  - `test_self_proof_slashes_without_share`;
  - `test_bond_clear_of_earlier_exit_refused`;
  - `test_majority_band_day_within_ratchet_applied_beyond_refused` (item 34);
  - `test_mint_conflict_stops_orders_relayers_pause_token` (item 33: two distinct relayers fully pause Token; a third renews after 72 h);
  - `test_hijacked_bonds_genesis_false_claim_and_signer_set` (C-1; and spec 9.8, review N-1: the stranger's set 0 names a founder's real key, and the founder's bond is still untouched);
  - `test_majority_fabricated_false_claim_two_thirds_upholds_bounded_by_reserve` (item 38: at N = 3 two colluders uphold and reimburse themselves at most the reserve; at N = 7 four colluders cannot uphold and the bond returns).

  README "Residual risks": rulings for items 18, 22, 23 and 26; the accepted costs of revision 9.6 (items 25, 32–37) with their numbers; carried from legacy: holder-cap griefing, the last vault signers released at 730 days, conversion wash trades.
- [ ] **Step 2: Run, expect FAIL**, then **Step 3: Implement** the fault options, then **Step 4: Run, expect PASS** (CI on both jars).
- [ ] **Step 5: Commit** — `test(credits): relay faults, cross-contract attacks, channel alarms and certificate coverage`.

---

### Task 36: All nine at their bounds: 43 and 64 signatures on one executor heap

**Files:**
- Modify: `contracts/credits/tests/perf_bounds.py` (`--all`, `--xmx 768m`), `.github/workflows/contract.yml` (the `bounds` job handles `bounds: all-heap`, N9).
- Create: `contracts/credits/tests/bounds/all.py`.

**Interfaces:**
- **Consumes:** every `tests/bounds/<contract>.py`.
- **Produces:** `perf_bounds.py --all --xmx 768m`: the nine maximum states in one executor process started with `-Xmx768m` (≈ 3.5–4 MB serialized, spec §13.2 item 20), then interleaved calls to different contracts. Exit 1 on a call above 1 s, an out-of-memory error, or a differing trace.
- [ ] **Step 1: Write `all.py`.** It reuses the nine builders. Each copy contract's call list includes certificates of 43 and 64 signatures (§13.2 item 18), and the calls alternate between contracts.
- [ ] **Step 2: Run** `gh workflow run contract.yml -f bounds=all-heap`. Expected: PASS.
  - If a certificate call misses 1 s at 64 signatures, **stop and report the numbers** (S18). The controller then inserts a dedicated task for the accumulated certificate: files, tests, the `relay` answer for partial certificates, and a size re-check of all nine.
  - If the heap fails, stop and report to the owner (§13.2 item 20).
- [ ] **Step 3: README** results table.
- [ ] **Step 4: Commit** — `test(credits): nine contracts at their bounds on one executor heap`.

---

### Task 37: Private network: the nine deploys, verification and the scenario

**Files:**
- Modify: `contracts/credits/tests/network/bridge_contract_net.py` (rewritten on `tests/relay/sim.py`), `.github/workflows/contract.yml` (the `network` job, unblocked, on the new paths).
- Create: `contracts/credits/tests/relay/network_transport.py`.

**Interfaces:**
- **Consumes:** `build.py --deploy`, `deploy_tx.py`, `verify_deploy.py`, `RelaySim`, `invariants.alignment`; the network job of the legacy Task 20 (action `credits-testnet`, 5 nodes, mixed executors, `RESTART_AT`).
- **Produces:** a green run of §12.2 with the nine contracts.
- [ ] **Step 1: Scenario.** Use the variant `EVM_CHAIN_ID=31337L` with the test bond constants.
  1. Deploy Registry and Bonds (wave 1) with their pointer sources.
  2. Bonds, `bindBond`, `applyRelayer`, `BootstrapConditions`, `activateBootstrap`.
  3. Deploy the seven of wave 2 with `SET0_HASH`. After each deploy, check `SmartContractGet` on every node; a 1518 divergence is reported as the constants race and the deploy is re-run (N14).
  4. Run `verify_deploy.py` on all nine (the pruned `gen/` at the commit).
  5. Send `Genesis` to all nine and check that `getGenesis()` is equal everywhere.
  6. Mints with conversion (two hops); `burnForEvm` with its `Burn` relay; an ask; a `toExchange` buy with its debits; `deliverCs`; a `BandDay`; a proof in Custody with its `FalseClaim`.
  7. Exchange one signature through `post` and read it back with `TransactionsGet` (§13.2 item 19).
  8. Check: csUSDC balances in the token API equal `balanceOf` (item 7); state hashes are equal on all 5 nodes; the restarting node resyncs with re-execution (item 1); every channel is aligned at the end; the latency of each relay is recorded (item 17, both deposit hops and `FalseClaim` included); the deploy fee of each contract (item 21).
- [ ] **Step 2: Run** `gh workflow run contract.yml -f network=true`. Expected: green. An official-JVM crash is a flake: re-run. The README records the TO VERIFY items answered (1, 2, 4, 7, 17, 19, 21) with the run id. The scenario charges no bridge fee while blocked.
- [ ] **Step 3: Commit** — `test(credits): nine contracts on the private network with verification, relays and channel alignment`.

---

### Task 38: Interface reference and spec §13 update

**Files:**
- Modify:
  - `contracts/credits/README.md`: section "Relayer interface";
  - `docs/spec.md`: §13.1 and §13.2, with the evidence of Tasks 8b, 36 and 37;
  - `.github/workflows/contract.yml`: `check_interface.py` in `assemble`.
- Create: `contracts/credits/tests/check_interface.py`.

**Interfaces:**
- **Consumes:** every Interfaces block; `javap` of each built contract.
- **Produces:** the reference the relayer plan is reconciled with (its Task 37), with these carries:
  - Decision 7 keys, Decision 8 leaves, and the channel table with the digest layout of nine contracts;
  - the `getSnapshot` shape (Task 30);
  - which getters are text and which JSON (Global Constraints);
  - `getPause` answers `-1` when there is no pauser (Token only);
  - `getApproved` with `seq` and its order; `getBandParams` with execution times (the 7-day rule of `BandDay`);
  - Attest's `evicted` answer, `getAttestation`, and the re-send rule;
  - deliver only claims of at least 0.001 CS, every claim untouched for 30 days, up to 16 per cycle;
  - hold kind-1 claims until the vault's `migrationTime()`;
  - no bridge fee while blocked; no fee or conversion in a mint order while blocked;
  - the `getMint` and `getOrder` formats;
  - relay every superseding change in `seq` order;
  - **the `late` wording** (Task 5 carry m1): `late` means applied when it arrived below the window, so not counted; the Task 8 `SeqWin` Javadoc says the same;
  - **the off-relay alarm** (Task 8 carry): flag entries off for 30 days are evicted, so an `off` change must be relayed before; the relayer's watchdog alarms when one is still unrelayed near that age;
  - **`voidShortfall`'s value bound** as Task 18 settled it;
  - **the 256-subject ceiling** of `Decisions` per target and what Tasks 14 and 32 decided;
  - **revision 9.8** (check of 9.7): the genesis locks only its signers' bonds; the `falseIds` done-set; `uphold` by `slashId`; three accumulator days in Exchange; the self-slash and appeal valve of item 32;
  - **revision 9.7** (review of 9.6): inert bonds and `lockBond` after the genesis check; `BondClear`'s canonical `at`; `MintOrder` `limit` beyond the window and archive signing; `returnSlash` and `uphold`; the free-reserve cap; the `BandDay` function and its vector; the debit backing test and `writtenOff`; the replay inputs of spec §7.10.
- [ ] **Step 1: Failing check.** `check_interface.py` parses the README tables and compares names and parameter types with `javap -public` of each class in `build/`.
- [ ] **Step 2: Write the tables.** `python3 contracts/credits/tests/check_interface.py` → PASS.
- [ ] **Step 3: Spec §13** updated with the evidence (run ids, commits): the pruner's measured saving (§13.2 item 13), the nine-heap run (item 20), the network items.
- [ ] **Step 4: Commit** — `docs(credits): relayer interface reference; spec runtime facts`.

---

## Self-review

**Spec coverage (revision 9.6).**
- **§5 by section:**
  - §5.1–5.2: Tasks 1, 8, 8b and each contract's port task.
  - §5.3: Task 7, the copy rows, Task 35.
  - §5.4: the catalogue; rows in Tasks 9–33; the coverage test of Task 35.
  - §5.5: Tasks 15–19. §5.5b: Tasks 20–21. §5.6: Tasks 12–14 (Bonds), 22–23 (Custody). §5.7: Tasks 9–11. §5.8: Tasks 24–26. §5.9: Tasks 27–33.
  - §5.10: Task 19 (Token only); Tasks 14 and 23 assert no pause in Bonds and Custody.
  - §5.11: one `StateBudgetTest` per contract, extended by each task, and the bounds runs in Tasks 11, 14, 19, 21, 23, 26, 28, 31, 33 and 36.
  - §5.12: one state-matrix test per contract. §5.13: the Global Constraints.
  - §5.14: Tasks 8b (waves), 9 (nine-address genesis), 12 (wave-1 genesis), 15, 20, 22, 25, 34 and 37. §5.15: Tasks 2, 3, 4, 8b and every Size step.
- **§7:** §7.6 and §7.11: Tasks 5, 8, 9, 30 and 34–37; §7.10: Decision 7, `RelaySim` (with `BandDay` and `BondClear`), `post` (Tasks 25 and 37), and the archive burst (Task 35).
- **§10 invariants:**
  - I1, I5, I23, I24 and I29: Task 34; I2: Tasks 15 and 20; I3: Task 22; I4: Tasks 14 and 11; I8, I26: Tasks 7, 18 and 21;
  - I10: Tasks 12 and 14; I14, I19, I30, I31: Task 14; I15, I32: Tasks 13 and 23; I16: the budget tests; I18: Tasks 25 and 29; I21, I22: Tasks 12 and 24;
  - I25: Tasks 6, 9 and 35; I27: Tasks 2, 3, 8b and 37; I28: Tasks 10–11; I33: Task 11.
  - I6, I7, I9, I11, I12, I13, I17 and I20 belong to the vault, or are carried by Token's and Mint's block tests (Tasks 18, 20) and genesis tests (Tasks 15, 20).
- **§12:** §12.1 by Tasks 6, 7, 12–14, 18, 34–35 and the bounds tasks; §12.2 by Task 37; §12.5 by Decision 17.
- **§13.2 items:** 13: Task 8b and every Size step; 14: Task 3; 15: Task 2; 16: every harness run; 17–21: Tasks 36–37; 1, 2, 4 and 7: Task 37.
- **§3.3 items 15–37:**
  - 15: Task 35; 16: Task 15; 17: Tasks 10 and 35; 18: Task 35 and a ruling; 19: Task 18; 20: Task 35;
  - 21: Tasks 12, 25 and 35; 22: Task 14 and a ruling; 23: Tasks 2, 3, 8b and a ruling; 24: Tasks 12 and 35;
  - 25: Tasks 13, 34 and 35; 26: a ruling and Task 35; 27: Tasks 19 and 35; 28: Tasks 18 and 35; 29: Tasks 9 and 35; 30: Tasks 13 and 35; 31: Task 14;
  - 32: Tasks 14, 34 and 35; 33: Tasks 21 and 35; 34: Tasks 11, 34 and 35; 35: Tasks 14 and 23; 36: Tasks 9, 10 and 35; 37: Tasks 10, 16 and 35.
- **R1–R4:** R1 in Tasks 5, 17 and 35; R2 in Tasks 5, 10 and 20 (as amended); R3 in Tasks 5, 16, 17 and 10; R4 in Tasks 5, 9 and 35.
- **Owner checksum decision:** Tasks 5, 8, every channel's source and target task, 30, 34–37, and the budgets.
- **Owner decision of 2026-12-12:** Task 8b first; Exchange (9–11) and Bonds (12–14) next; the four new types in Tasks 9 (lib), 11 (`BandDay`), 13 (`FalseClaim` in Bonds), 14 (`BondClear`), 15 (`MintOrder` in Token), 20 (`MintOrder` source), 23 (`FalseClaim` source).

**Carries of the ledger** (`.superpowers/sdd/2026-12-11-credits-split/progress.md`):

| Carry | Where |
|---|---|
| Flag-room tests (Task 8 I1: a flag never refuses a user call) | Tasks 19 (Token 16), 21 (Mint 8), 28 (Attest 2), 30 and 31 (Tally 4 and 1) |
| Genesis-once tests (Task 7) | Tasks 9, 12, 15, 20, 22, 25 |
| `Target.risk(9, "")` for the block (Task 7) | Tasks 14, 18, 21, 26, 28, 31 (every block target) |
| Types-coverage check (Task 6b) | every port task (`test_types_cover_received_and_emitted`) and Task 35 |
| M7 (sets never refused, slashed keys never counted) | Task 13 |
| The bounds exemption (`"bounds": "pending:T<n>"`) | Task 8b (assembler key), Task 9 (`bounds_matrix` and its test), each port task sets it and its bounds task removes it |
| `Bind`/`Leave` vectors (Task 1 M7) | Task 12 (`BindTest`) |
| Decisions `SeqWin` over `proposalId` (Task 8) | Task 14 (first decision target), then Tasks 18, 21, 22, 26, 28, 31 |
| The `getSnapshot` shape (Task 8) | Task 30, pinned in Task 38 |
| The `late` wording (Task 5 m1) | spec 9.6 §7.11 (done), Task 38 (Javadoc and reference) |
| The off-relay alarm (Task 8) | Task 38 and the relayer plan's watchdog |
| `voidShortfall` value and `MAX_VALUE` (Task 7) | Task 18 |
| The 256-subject ceiling (Task 7) | Task 14 (measure and report), Task 32 (decide) |

**Pre-flight rulings applied.**

| Ruling | Where it is applied |
|---|---|
| B1 | `Members` in Task 6, `Budget` in Task 7; SignerSet checked against `eip712.json` |
| B2 | Pointer source ≤ 1,024 B |
| B3 | Every pause, block and migration test moved: Bonds → Task 14; Custody → Task 22; Token block and migration → Task 18, pause → Task 19; Mint → Task 21; Exchange → Task 11 (no block); Tally → Task 31; Gov → Task 33 |
| S1 | Monotonic flag counter per source (Decision 14) |
| S2 | Decision 21; Task 14 owns `bond`/`reserve`/`bondRelease`/`block` in Bonds, Task 22 `param` in Custody |
| S3 | "manifest/gen" in every task that touches `src/` |
| S4 | Copies in Tasks 2 and 8 |
| S5 | `BudgetSupport` in `common/` |
| S6 | `lib/Roots` in Task 22 (Custody only); `emittable` removed from `Amt` |
| S7 | `token/Pause` plus `token/PauseFull` (Decision 20) |
| S8, S9 | Decision 19 |
| S10 | 65 signatures → `limit` |
| S11 | 2⁶³ refused `mismatch` |
| S12 | Rows declare their checks; skips reported |
| S13 | Bounds time 43 and 64 signatures, gate at 64 |
| S14 | Task 5, Step 6 |
| S15 | `forbid` in the manifest; no `Json` in Token, Mint, Custody, Bonds, Exchange |
| S16 | Worst case extended per task; bounds fill every structure and print measured against synthetic |
| S17 | Decision 17 |
| S18 | Task 36 stops |
| S19 | Decision 3 and the format test |
| N1–N16 | As cited in each task (N13 accepted as written) |

**Type consistency.**
- These names are the same in every task that uses them: `Cert.parse/hashStruct/signers/need/key`, `Members.parse/hashStruct`, `Budget.take`, `Copy.applySignerSet`, `Decisions.receive/runDue` with `Target.threshold(kind, key, int n)`, `Roots.add/root/fold`, `Chan.add/words`, `SeqWin.first`, `Flags.set/trySet/room/text`, `Credits.open/residual/settle`, `Band.addFill`, `deploy_contract`, `TestSigner.cert`, `certs.acc`, `certs.check_channel`, `certs.band_day`, `certs.mint_order`, `RelaySim.pump`, `Bridge9`, `invariants.check/alignment`, `prune.prune`.
- `bindUpdate` and `leaveBond` carry `nodeWallet` in Tasks 5 and 12. Channel names follow Decision 18 in every task.

**Sizes and stop rule per task.** Every task that changes a contract's `gen/` has a Size step with the expected pruned size of spec §5.15 and the stop rule of Decision 19; Tasks 9, 12 and 15 are the three early size probes (Exchange, Bonds, Token), with every method present.

**Proportion.** Code blocks are signatures only; tests are named with their assertions; bodies are moved from the legacy classes and the Task 9 work in progress each task names.

**Lessons applied.**
- The size gate runs from Task 2 on every push, Task 3 deployed at realistic size on the network, and Task 9 of revision 9.5 stopped on a measure before tests: from Task 8b every port measures first, with all methods present.
- The constants-race retry and the stub idle-timeout fix are in `deploy_contract` and every `conftest.py`, and are inherited by the bounds and multi harnesses.
- State-budget tests are extended in every task that adds state.
- The bounds job runs per contract in parallel, only for changed contracts, with a fallback when the push base is unknown, and never silently skips a pending contract.
