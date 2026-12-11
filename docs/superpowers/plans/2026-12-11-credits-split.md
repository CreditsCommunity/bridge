# Credits split (seven contracts) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build the seven Credits contracts of decision D25 (Token, Custody, Exchange, Registry, Attest, Tally, Gov), each deployable below 76,800 B with a pointer source, coordinated by relayer certificates, by moving the logic of the built single contract `CsUsdcBridge` into a shared module tree and proving the result on both executors, at each contract's bounds, in a multi-contract harness and on the private Credits network.

**Architecture:** One source tree of modules (`contracts/credits/src/`), a manifest that lists each contract's modules, and a pinned assembler that writes each contract's single `.java` file (`contracts/credits/gen/`, committed, never edited by hand); `javac --release 11 -g:none` with a pinned JDK builds the deployable bytes, which are also the bytes every test runs. Shared code (encodings, crypto, the certificate engine, the signer-set copy, pending decisions, the lazy runner) is one file per module, copied verbatim into each contract by the assembler, so the copies are identical by construction and CI fails on any drift. Each contract is built and tested alone, with certificates from a Python test signer, before a relay simulator carries certificates between all seven in the harness and on the private network.

**Tech Stack:** Java 11 (`com.credits.scapi.v3.SmartContract`, `ExtensionTokenStandard` v1 for Token), Eclipse Temurin JDK 11.0.25+9 pinned by sha256, Python 3 (pytest, thriftpy2, base58, eth-account 0.13.4), CreditsCommunity/node `ci/contracts/executor_harness.py` and `ci/testnet/run.sh` at `community-v4.2.532-community.16`, GitHub Actions (`contract.yml`, composite actions `credits-executors`, `credits-testnet`), ProGuard 7.7.0 for an information-only probe.

**Spec:** `docs/spec.md` revision 9.3 (commit `de431dc`), the authority: §5 (contracts, §5.4 certificates, §5.11 budgets, §5.14 genesis, §5.15 deploy), §7.10, §10, §11, §12, §13; owner decisions Q1–Q9 in `docs/superpowers/specs/2026-12-10-split-open-questions.md`; findings R1–R4 of `notes/2026-12-11-spec-rev9-security-review.md` "Check of revision 9.3" (local, not in the repository), folded by Task 5. Code base reused: `contracts/credits/CsUsdcBridge.java` (Tasks 1–19 of `docs/superpowers/plans/2026-12-08-credits-contract.md`, reviewed), its README, tests and CI. Rulings and lessons: `.superpowers/sdd/2026-12-08-credits-contract/progress.md`.

## Global Constraints

- Java 11 only: `javac --release 11 -g:none`, Temurin 11.0.25+9 pinned in `contracts/credits/tools/jdk.lock`; no shrinker in the deploy build (Q5).
- Seven contracts, one top-level class each, `extends com.credits.scapi.v3.SmartContract`: `CsUsdcToken` (also `implements com.credits.scapi.v1.ExtensionTokenStandard`, name `"Credits Bridged USDC"`, symbol `"csUSDC"`, `getDecimal()` = 6), `CsUsdcCustody`, `CsUsdcExchange`, `CsUsdcRegistry`, `CsUsdcAttest`, `CsUsdcTally`, `CsUsdcGov`; every other class `static final` nested, `implements java.io.Serializable` when stored in state. No owner field, no admin method, no constructor privileges.
- Size: design target ≤ 70,000 B of byte code per contract (`-g:none`); CI gate: the serialized deploy transaction with its pointer source ≤ 76,800 B; hard limit 102,400 B (§5.15).
- Generated contract files (`contracts/credits/gen/*.java`) are written only by `tools/assemble.py`; a module exists once under `contracts/credits/src/`; CI regenerates and fails on any difference.
- Pointer source, exactly: `// <ContractName> CreditsCommunity/bridge@<commit> contracts/credits/gen/<ContractName>.java sha256=<sha256 of the compiled .java>; consts: EVM_CHAIN_ID=… REGISTRY_KEY=… SET0_HASH=… USDC_TOKEN=…; jdk: Temurin 11.0.25+9 sha256=<archive>; build: <command>`. The deploy never uses `SmartContractCompile`.
- No contract-to-contract calls (`invokeExternalContract`, `@UsingContract`); never `getBalance`; CS leave only by one emitted `sendTransaction(contractAddress, to, double)` per call, no user data, ≤ 10⁸ CS, rounded down to 6 decimals, `BigDecimal.valueOf(d) ≤ intended` else lower by 0.000001 (L1); an emission to a contract fails the call.
- `payable` throws in Token, Registry, Attest, Tally, Gov; Custody accepts only `bond`, Exchange only `ask|<price>`.
- Units (§4.2): csUSDC stored as `long` 10⁻⁶ units (D24); arguments `BigDecimal` at scale 6; magnitude refused (`amount`) from precision and scale before any rescaling (`Amt.sane`); Credits keys 32 raw bytes in state, base58 in arguments; Polygon addresses lowercase `0x`+40 hex, 20 bytes in state; prices scale 6, tick 10⁻⁶, ≤ 10⁶.
- Rounding: paid out rounds down, charged rounds up, every difference to a dust account; a csUSDC balance below 0.01 goes to `usdcDust` and its entry is removed (D24).
- Time: `getBlockchainTimeMills()` read once per call; `now = max(blockTime, lastTime)` (never back, never throws); lazy updates only, ≤ 50 per call, each charged before its change.
- Determinism: only `TreeMap`/`TreeSet`/`ArrayList`/arrays in state; statuses and kinds are `int` constants; no `HashMap` keyed by objects without value `hashCode`, no lambdas or streams on state paths, no `Random`, no `System.currentTimeMillis`, no floating point except the one `double` of `sendTransaction`.
- Errors: `IllegalStateException("<prefix>: <detail>")`, prefix one of `paused`, `blocked`, `not relayer`, `version`, `mismatch`, `amount`, `address`, `bond`, `cap`, `time`, `proof`, `limit`, `state`, `signature`, `vote`, `done` (and `use burnForEvm`); short details. A failed call keeps the previous state and emits nothing.
- Bounds per call (§5.11): ≤ 50 fills (≤ 25 for a slice), 50 lazy updates, 16 status refreshes by the method body, 64 debits or payout entries, 1 emitted transfer, 64 signatures; list getters cap `count` at 100.
- State per contract ≤ 2 MB, gate 1,638,400 B by a whole-state worst-case test; targets Token ≤ 1.2 MB, Custody ≤ 400 KB, Exchange ≤ 500 KB, Registry ≤ 550 KB, Attest ≤ 300 KB, Tally ≤ 400 KB, Gov ≤ 200 KB; every call < 1 s at the contract's maximum state on both executors.
- Certificates (§5.4): domain `EIP712Domain(string name,string version,uint256 chainId)`, name `CreditsUsdcBridgeCert`, version `1`, chainId `EVM_CHAIN_ID` (`SignerSet` alone uses the vault domain); every struct starts with `bytes32 bridge` = Registry's key; signatures `0x`+130 hex each, low-`s`, `v` ∈ {27, 28}, sorted by signer ascending, no duplicates, ≤ 64; a signature that does not recover to a member of the target's copy is ignored; positive facts at `T`, harmful facts at a majority, two-thirds decisions at `ceil(2N/3)`; `relay` never moves CS and never binds a key, a Polygon wallet or a `csReturn` in Custody.
- Thresholds on a copy of `N` members: `T = max(2, min(floor(N/2)+1, 7))`, majority `floor(N/2)+1`, two thirds `ceil(2N/3)`, `U = max(T, ceil(2N/3))`.
- Hard caps (§11) re-checked in the target: bridge fee ≤ 1 csUSDC; swap fee ≤ 1 %; `minWithdrawal ≥ bridgeFee + 1`; `minDeposit` 2–1,000 and > `bridgeFee`; conversion rate ≤ 10 %, max ≤ 100; band down 1–20 %, up 5–100 %, qualifying fill 10–10,000, idle days 1–30; owner share ≤ 50 %; delegation minimum ≥ 500,000 CS, donors ≥ 2, max donor share ≤ 90 %; signing depth ≥ 10; bond ≥ `MIN_BOND` 50,000 CS; `MAX_CAP` 1,000,000; cap ≤ 20,000 while founders reach `T`; `dailyCap ≤ cap/5`; `MAX_CREDIT` 200,000; `SLICE_MAX` 1,000.
- Getters: compact JSON with keys in a fixed order (Custody: `|`-separated text in a fixed order, no `Json` helper); every revision-8 getter keeps its name and format in the contract that now holds its data.
- Tests: every harness test runs on the deployable bytes on both executor jars in CI, traces compared (the deploy-time token-standard field is the one accepted difference); the harness retries a deploy failing with `contract constants is null` on the official jar only (≤ 3); the executor-harness stub runs without its 3 s idle timeout in every session. Heavy jobs run only on GitHub Actions, never on the shared server.
- Project rules: never touch `mainnet-pruned-c3/` except copying its executor jar and JDK into a scratch directory; GitHub texts in English; no release tag, no merge of consensus-relevant changes and nothing sent to the official team without the owner's approval.

## Review Focus

1. **Certificate text in non-canonical forms** (leading zeros `007`, `+1`, upper-case hex, `0X`, a trailing `|`, empty fields, spaces, `uint64` above 2⁶⁴−1, `uint256` above `Long.MAX_VALUE` units, an extra or missing field, payload entries unsorted or duplicated): a relayer expects one canonical text per fact, so each throws `mismatch` (oversized amounts `amount`), never applies under a second key. Pinned in Task 6 (`CertTest.testFieldsCanonicalOnly`, matrix check `noncanonical`).
2. **The same certificate twice in one block, before the genesis, or after a newer `seq`**: the second answers `done` with the state unchanged; before the genesis `state`; an older `seq` `done`. Pinned in Task 6 (matrix checks `replay_same_block`, `before_genesis`, `superseded_seq`), run by every row.
3. **Bridge addresses as user arguments** (the `EXCHANGE` zero key, any of the seven contract addresses as a transfer `to`, a spender, a `csReturn`, a `creditsTo`, a `newCreditsAddress`): csUSDC or CS sent there could never move again, so each is refused `address`. Pinned in Task 13 (`test_transfer_to_bridge_contract_refused`), Task 10 (`test_csreturn_bridge_address_refused`), Task 15 (`test_migrate_new_address_bridge_refused`), Task 22 (`test_apply_csreturn_bridge_address_refused`).
4. **Exact hour, day and epoch boundaries, and block times equal or going back across calls**: a slice, a band roll, a snapshot or an epoch close happens exactly once per period; a `VaultView` for the previous hour is accepted at the first millisecond of the next. Pinned in Task 16 (`test_slice_once_per_hour_same_and_regressing_time`), Task 12 (`test_vault_view_hour_boundary`), Task 19 (`test_band_roll_once_at_utc_midnight`), Task 29 (`test_close_accounting_at_epoch_boundary`).
5. **Lists at their cap and one beyond** (payload 4,096 and 4,097 B, 64 and 65 signatures, 64 and 65 debits, 64 and 65 payout wallets, 16 and 17 payees, 16 and 17 reserve entries): the cap applies, one more throws `limit` before any change. Pinned in Task 6 (`CertTest.testPayloadAndSignatureCaps`), Task 17 (`test_debits_range_64_and_65`), Task 21 (`test_payout_part_64_and_65_wallets`), Task 29 (`test_payees_16_and_17`), Task 11 (`test_reserve_list_16_and_17`).

---

## Decisions taken by this plan

The spec leaves these open; each is the smallest choice consistent with it. Task 5 folds the ones marked SPEC-AMEND into the spec.

1. **Source layout.** Modules under `contracts/credits/src/{lib,shared,token,custody,exchange,registry,attest,tally,gov}/`, each file one or more nested classes at 4-space indent with a header `//! module: <Name>`, `//! requires: <Module> ...`, `//! consts: <NAME> ...`. Each contract has `src/<contract>/Outer.java` with one marker line `    //@MODULES`. `contracts/credits/manifest.json` lists per contract its outer file and modules in order. `tools/assemble.py` writes `gen/<Contract>.java` (outer with the modules inserted verbatim, a generated-file banner naming the manifest) and fails when a required module or constant is missing. `gen/` is committed so the pointer path names reviewable text; `assemble.py --check` regenerates into a temporary directory and fails on any byte difference. A test-only aggregate `gen/CsUsdcLib.java` holds every `lib` and `shared` module, for their unit tests.
2. **Legacy freeze.** `CsUsdcBridge.java`, its README and tests move unchanged to `contracts/credits/legacy/` (relative paths kept). It stays the reference implementation; CI runs its jobs only on `workflow_dispatch` with `legacy: true`. Code moves into modules by copy and adaptation; nothing in `legacy/` is edited.
3. **Compile-time constants.** `EVM_CHAIN_ID` (long, 137), `USDC_TOKEN` (string, Polygon PoS native USDC) in every contract; `REGISTRY_KEY` (base58 string) in the six contracts other than Registry; `SET0_HASH` (`0x`+64 hex string) in Token, Exchange, Attest, Tally, Gov. Placeholders in `gen/` are `""`; a contract whose `REGISTRY_KEY` or (second wave) `SET0_HASH` is `""` refuses every `Genesis` with `state`, and `build.py --deploy` refuses to build it. Variants keep using `tests/variants.py`.
4. **Deploy size.** `tools/deploy_tx.py` builds the real deploy transaction (pointer source, `byteCodeObjects` sorted by class name, `hashState ""`, `lang 0`, the contract's `tokenStandard`) and reports two sizes: the Thrift-binary `api.Transaction` and the node's byte stream (the signed payload of `bridge_contract_net.smart_transaction` plus the 64-byte signature). The gate takes the larger. Task 3 calibrates both against the node's refusal at 102,400 B.
5. **Contract ids** (`RelayerFlag.source`, `Participation.source`): 1 Token, 2 Custody, 3 Exchange, 4 Registry, 5 Attest, 6 Tally, 7 Gov. **Decision kinds** (`uint8 kind`): 1 `param`, 2 `admitVersion`, 3 `retireVersion`, 4 `price`, 5 `cap`, 6 `gasParams`, 7 `minDeposit`, 8 `bond`, 9 `block`, 10 `migration`, 11 `conflict`, 12 `reserve`, 13 `voidShortfall`. **Flag reasons** as built: 1 participation, 2 conditions, 4 divergence, 8 orphans, 16 unfounded. **Statuses** `RS_*` as built (0 Applied … 7 Cancelled).
6. **`relay` wire format.** `fields`: the struct's values after `bridge` (the target fills `bridge` itself from its genesis or `REGISTRY_KEY`), `|`-separated, canonical only: integers decimal without sign or leading zero; `bytes32`, hashes and Credits keys `0x`+64 lowercase hex; addresses `0x`+40 lowercase; bool `1`/`0`; `uint256` amounts in 10⁻⁶ units. `payload` ≤ 4,096 B, its `keccak256` (UTF-8) must equal the struct's `payloadHash`. `SignerSet` is relayed as `fields = nonce|freezeFounders`, `payload = signer:nodeWallet:evmWallet,...` (sorted by signer, node wallet base58, `foundersToAdd` always empty); its struct hash is the vault's (`Eip712.hashSignerSet`).
7. **Certificate keys** (`Cert.key`, used by `getCertDone(type, key)` and the relayers' URL path `certs/<type>/<key>.json`): `SignerSet` nonce; `Genesis` `0`; `VaultView` hour; `Mint` depositId; `Burn` withdrawalId; `ExchangeCredit` creditId; `ExchangeDebits` fromId; `Slashed` slashId; `RelayerFlag` `source:nodeWallet:reason:seq`; `RelayerStatus` `nodeWallet:seq`; `ConditionsDay` day; `VoteOutcome` `relayerId:voteStart`; `BootstrapConditions` day; `Participation` `epoch:source`; `Payees` `epoch:nodeWallet`; `Payout` `epoch:part`; `Decision` proposalId (wallets base58). `getCertDone` answers `none`, `applied` or `pending <time>`. A type not listed for the contract throws `state`, as does any type but `Genesis` (and Registry's `BootstrapConditions`) before the genesis.
8. **Leaves of the source roots** (R3, SPEC-AMEND): a Token burn leaf is `hashStruct(Burn)` and a credit leaf `hashStruct(ExchangeCredit)` of the record as created (residual excluded); an Exchange debit leaf is `keccak256(pad32(debitId) ‖ pad32(creditId) ‖ pad32(kind) ‖ wallet32 ‖ pad32(units))`; Custody's leaf stays `hashStruct(Claim)`. A bucket root is computed when the bucket's last id is created; an open credit stays in the open table until it settles. Token and Exchange gain fold-root getters like Custody's.
9. **`bindUpdate` and `leaveBond` name the node wallet** (SPEC-AMEND; the signatures authenticate an anyone-caller only with it): `bindUpdate(nodeWallet, evmSigner, csReturn, nonce, walletSig, signerSig)`, `leaveBond(nodeWallet, nonce, walletSig)`. `signerSig` may be `""` only when `evmSigner` is the node wallet's bound current key (a `csReturn` change, Registry's `setRelayerReturn`, which carries `walletSig` alone).
10. **`swapFee` lives in Token and Exchange** (SPEC-AMEND, R2): Token charges `max(swapFee × amount, 0.05)` on every `toExchange` (P2 with R1); Exchange charges it on conversion fills (credit kind 1) as one debit of kind 2, as revision 8 did; buys (kind 0) pay nothing more in Exchange, slices (kind 2) pay nothing. A `param` decision on `swapFee` or `conversionMax` is submitted to both contracts.
11. **R1 in Token**: `toExchange` refuses `limit` when the caller has 8 open credits, or when 768 or more credits are open and the caller has one open already (the last 256 slots are only for wallets without an open credit); kinds 1 and 2 use any free slot up to 1,024 (a mint never fails: the conversion is skipped at 1,024).
12. **Bridge addresses refused** (Review Focus 3): Token refuses `address` for a `to`, a spender or an owner equal to any of the seven genesis addresses or the zero key; Registry and Custody refuse a `csReturn` equal to their own address always and to any genesis address once linked.
13. **`getGenesis()`** returns `0x` + `hashStruct(Genesis)` of the applied genesis (`""` before), the same in all seven.
14. **Source getters for flags and participation.** Token, Custody, Attest and Tally expose `getFlag(String nodeWallet, int reason)` → `{"seq","on","at"}` (Custody: `seq|on|at`) and Token and Attest expose `getParticipation(long epoch)` → the exact `Participation` payload text; relayers re-derive before signing (M2).
15. **`RelayerFlag` `off` at a majority** (§5.4 table and M1 win over §5.5.3's "`off`, `T`"; SPEC-AMEND).
16. **Tally's small parts**: a payee entry below 1,000,000 ppb (0.001 of the pot) merges into the relayer's `csReturn` entry (the plan's reading of §5.9.2).
17. **CI layout** in `contract.yml`: `assemble` (regenerate, compare), `size` (gate per contract, report), `unit` (matrix `lib`, seven contracts), `harness` (matrix seven contracts plus `multi`, both jars, traces compared), `bounds` (matrix of the contracts whose `gen` file changed in the push, all on dispatch or `main`, ≈ 45 min each in parallel), `network` (dispatch with `network: true` and `main`), `legacy` (dispatch only); `shrinker-probe.yml` dispatch only.

## Cross-plan interfaces

- **Consumes** from the vault plan, unchanged: `testvectors/eip712.json` (vault domain, `SignerSet`, `Claim`), `tools/vectors/verify_eip712.py`, the vault's `SignerSet` rule (`VaultSigLib.validateSet`: 2–64 members, sorted, nonce + 1), `creditsContract` = Custody's key.
- **Produces** for the relayer plan, which is rewritten from this plan: every method and getter of the Interfaces blocks below; the certificate catalogue; `testvectors/certs.json` (Task 6); the key strings of Decision 7; the leaves of Decision 8; `tools/build.py`, `tools/deploy_tx.py`, `tools/verify_deploy.py`; `tests/relay/sim.py` (the reference ordering of relays); the variant set `EVM_CHAIN_ID=31337L` plus the test bond constants of each contract (Tasks 9, 10).
- `testvectors/bind.json` keeps its generator; `Bind` and `Leave` are unchanged (`creditsContract` = Registry's key).

---

## Certificate catalogue (referenced by every task)

| Type string (EIP-712, cert domain unless noted) | Payload | Targets | Threshold | Key, order |
|---|---|---|---|---|
| `SignerSet(uint64 nonce,address[] signers,bytes32[] nodeWallets,address[] evmWallets,address[] foundersToAdd,bool freezeFounders)` (vault domain) | `signer:nodeWallet:evmWallet,...` | Token, Custody, Exchange, Attest, Tally, Gov | `T` of set `n` | `n+1`, strict |
| `Genesis(bytes32 bridge,bytes32 token,bytes32 custody,bytes32 exchange,bytes32 attest,bytes32 tally,bytes32 gov,address vault,bytes32 initialSetHash,uint256 cap,uint256 dailyCap,uint256 conservativePrice,uint64 t0,bytes32 versionsHash)` | `signer:nodeWallet:evmWallet,...\|v1,v2,...` | all seven | > half of set 0 | once |
| `VaultView(bytes32 bridge,uint64 hour,uint256 userUsdc,uint64 nextDepositId,uint256 cap,uint256 dailyCap,uint64 signerNonce,bool withdrawOnly,uint64 blockedDepositId)` | — | Token, Custody | `T` | newer hour; current or previous |
| `Mint(bytes32 bridge,uint64 depositId,bytes32 to,uint256 amount,uint64 maxCsPrice,bytes32 evmTxHash)` | — | Token (`mint`) | `T` | window 256 |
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
| `contracts/credits/manifest.json` | Contract → outer file, modules in order |
| `contracts/credits/src/lib/` | `Amt`, `Hex`, `Base58`, `Addr`, `Recs`, `Keccak`, `Secp`, `Eip712`, `Json` (not Custody), `Merkle` (with `Roots`), `Cert`, `Copy`, `Decisions`, `Core` |
| `contracts/credits/src/shared/` | `Bind` (Registry, Custody), `Pause` (Token, Custody), `Emit` (Custody, Exchange), `VaultView` (Token, Custody), `Flags` (Token, Custody, Attest, Tally), `Tallies` (Attest, Tally), `Mirror` (Attest, Tally) |
| `contracts/credits/src/<contract>/` | That contract's modules and `Outer.java` |
| `contracts/credits/gen/` | Generated `CsUsdc*.java` (seven) and `CsUsdcLib.java` (tests) |
| `contracts/credits/tools/` | `assemble.py`, `build.py`, `deploy_tx.py`, `verify_deploy.py`, `jdk.lock` |
| `contracts/credits/legacy/` | Frozen `CsUsdcBridge.java`, README, tests |
| `contracts/credits/tests/unit/{common,lib,<contract>}/` | `UnitTests`, `Check`, `Keys`, `TestJson`; per-module tests; `StateBudgetTest` per contract |
| `contracts/credits/tests/unit.sh` | `unit.sh <group> [Class[.method] ...]` |
| `contracts/credits/tests/harness/` | `conftest.py`, `contract.py`, `certs.py`, `eip712.py`; `<contract>/test_*.py`; `matrix/`; `multi/` |
| `contracts/credits/tests/relay/sim.py` | Relay simulator (harness and network transports) |
| `contracts/credits/tests/perf_bounds.py`, `tests/bounds/<contract>.py` | Bounds framework and per-contract builders |
| `contracts/credits/tests/network/` | `deploy_probe_net.py` (Task 3), `bridge_contract_net.py` (Task 35) |
| `testvectors/certs.json`, `tools/vectors/gen_certs.py` | Certificate vectors (format 1, cert domain) |
| `.github/workflows/contract.yml`, `shrinker-probe.yml` | CI (Decision 17) |

## Shared interfaces (referenced by every task)

**Every contract's outer class** (Tasks 7–8 produce the pieces; each contract task wires them):

```java
public String relay(String type, String fields, String payload, String sigs)  // "applied" | "pending <ms>"; throws done/signature/cap/time/state/limit/mismatch
@Getter public String getState()      @Getter public String getBounds()     @Getter public String getAccounts()
@Getter public String getSignerSet(long nonce)   // -1 = the copy's current set
@Getter public String getGenesis()    @Getter public String getSnapshot()   @Getter public String getParams()
@Getter public String getCertDone(String type, String key)   // "none" | "applied" | "pending <ms>"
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
    pay(who, amount, text) -> dict; relay(who, cert) -> str
def deploy_contract(ex, recorder, name: str, consts: dict, executor=None) -> Contract  # local build bytes, race retry
@dataclass class Cert: type: str; fields: str; payload: str; sigs: str
class TestSigner:
    def __init__(self, keys: list[LocalAccount], *, chain_id=137, bridge: bytes, vault: str | None = None)
    def cert(self, type_name: str, values: list, payload: str = "", signers: list[int] | None = None) -> Cert
    def signer_set(self, nonce: int, members: list["Member"], signers: list[int] | None = None) -> Cert
def fields_text(type_name: str, values: list) -> str; def struct_hash(type_name, values) -> bytes
L, I, S, D, B = v_long, v_int, v_str, v_dec, v_bool
```

---

### Task 1: Module tree, assembler and the legacy freeze

**Files:**
- Create: `contracts/credits/manifest.json`, `contracts/credits/tools/assemble.py`, `contracts/credits/src/lib/{Amt,Hex,Base58,Addr,Recs,Keccak,Secp,Eip712,Json,Merkle}.java`, `contracts/credits/gen/CsUsdcLib.java`, `contracts/credits/tests/unit/common/*` (moved `UnitTests`, `Check`, `Keys`, `TestJson`), `contracts/credits/tests/unit/lib/{AmtTest,AddrTest,CryptoTest,AssembleTest}.java`, `contracts/credits/tests/test_assemble.py`, `contracts/credits/README.md` (new)
- Move (unchanged): `contracts/credits/{CsUsdcBridge.java,README.md,tests/**}` → `contracts/credits/legacy/`
- Modify: `contracts/credits/tests/unit.sh` (new, group argument), `.github/workflows/contract.yml` (jobs `assemble`, `unit` matrix, `legacy` on dispatch), `.gitignore` (`__pycache__/`, `contracts/credits/build/`)

**Interfaces:**
- Consumes: legacy nested classes `Amt`, `Hex`, `Base58`, `Addr`, `Recs`, `Keccak`, `Secp`, `Eip712` (domains, `digest`, `hashSignerSet`, `hashClaim`; `hashBind`/`hashLeave`/`hashPause`/`mintDataHash` go to their owners later), `Json`, `Merkle`.
- Produces: `python3 contracts/credits/tools/assemble.py [--check] [--only NAME]`; module header grammar of Decision 1; `gen/CsUsdcLib.java` (`final class CsUsdcLib` declaring every const with its default); `unit.sh lib|token|custody|exchange|registry|attest|tally|gov [Class[.method] ...]`.

- [ ] **Step 1: Failing tests.** `test_assemble.py`: `test_check_passes_on_committed_gen` (`--check` exit 0); `test_hand_edit_detected` (a byte changed in a copy of `gen/` → exit 1, names the file); `test_missing_required_module_fails` (manifest without `Keccak` for a module requiring it → exit 1 naming both); `test_missing_const_fails`; `test_module_copied_verbatim` (each module's text appears byte-identical in every generated file that lists it). `AssembleTest.testLibAggregateCompiles`. `AmtTest`, `AddrTest`, `CryptoTest` copied from `legacy/tests/unit/` with `CsUsdcBridge.` → `CsUsdcLib.`.
- [ ] **Step 2: Run, expect FAIL.** `python3 -m pytest contracts/credits/tests/test_assemble.py -q` → no assembler; `contracts/credits/tests/unit.sh lib` → missing `gen/CsUsdcLib.java`.
- [ ] **Step 3: Implement.** `git mv` the legacy tree first (one commit-ready move, no edits). Copy the ten classes into `src/lib/` with headers; `assemble.py` reads `manifest.json` (`{"CsUsdcLib": {"outer": "src/lib/LibOuter.java", "modules": [...], "test_only": true}}`), inserts modules at `//@MODULES`, writes the banner `// GENERATED by contracts/credits/tools/assemble.py from manifest.json — do not edit`, LF endings, no trailing whitespace changes. `unit.sh <group>` compiles `tests/stubs` (a copy of `legacy/tests/stubs`), `gen/<Contract>.java` (or `CsUsdcLib.java` for `lib`), `tests/unit/common/*.java` and `tests/unit/<group>/*.java`.
- [ ] **Step 4: Run, expect PASS.** Same commands; plus `contracts/credits/legacy/tests/unit.sh` still passes (the move kept relative paths).
- [ ] **Step 5: CI.** `assemble` job (`assemble.py --check` and `test_assemble.py`), `unit` matrix over `lib` (later tasks add their group), `legacy` job running `legacy/tests/unit.sh` and the legacy harness only on `workflow_dispatch` with input `legacy: true`; the existing `harness`, `bounds` and `network` jobs point at the `legacy/` paths and run only with `legacy: true` (the network job stays BLOCKED on size until Task 35). Push; `gh run watch` green.
- [ ] **Step 6: Commit** — `feat(credits): module tree, assembler and frozen legacy contract`.

---

### Task 2: Build, pointer source, deploy-size gate and the harness on deployable bytes

**Files:**
- Create: `contracts/credits/tools/{build.py,deploy_tx.py,jdk.lock}`, `contracts/credits/tests/test_build.py`, `contracts/credits/tests/harness/{contract.py,conftest.py}` (new, from legacy `bridge.py`/`conftest.py`), `contracts/credits/tests/harness/lib/test_lib_probe.py`, `contracts/credits/src/lib/ProbeOuter.java` (a contract-shaped outer for the probe, test only)
- Modify: `contracts/credits/manifest.json` (`CsUsdcProbe`, test only), `.github/workflows/contract.yml` (jobs `size`, `reproducible`, `harness` matrix)

**Interfaces:**
- Consumes: Task 1 assembler; `tests/variants.py` (copied from legacy).
- Produces:
  - `python3 tools/build.py NAME [--const K=V ...] [--out DIR] [--report] [--gate BYTES] [--deploy --commit SHA]` → `DIR/<NAME>/classes/*.class`, `DIR/<NAME>/<NAME>.java` (constants applied), `DIR/<NAME>/pointer.txt`, `DIR/<NAME>/report.json` `{"bytecode","classes","deploy_api","deploy_stream","deploy","sha256_java","sha256_classes"}`; `--deploy` refuses empty placeholders (Decision 3).
  - `deploy_tx.py`: `deploy_transaction(name, classes: list[tuple[str, bytes]], pointer: str, token_standard: int, deployer_pk: bytes, inner_id: int) -> api.Transaction`; `sizes(tx) -> dict(api=int, stream=int)`; `pointer_source(name, commit, path, sha256_java, consts: dict, jdk: str, command: str) -> str` (exact format of the Global Constraints).
  - Harness: `deploy_contract(ex, recorder, name, consts, executor)` loads `build/<NAME>/classes` as `ByteCodeObject`s sorted by name (never the executor's compile), retries the official 1518 constants race (≤ 3, step popped), and `conftest.py` wraps `executor_harness.make_server` with `client_timeout=None` for the session.

- [ ] **Step 1: Failing tests.** `test_build.py`: `test_pointer_source_format` (regex of the exact format, one line, ≤ 400 B); `test_same_bytes_twice` (two builds, equal `sha256_classes`); `test_deploy_refuses_placeholders` (`--deploy` on a contract with `REGISTRY_KEY=""` → exit 1); `test_gate_fails_above_76800` (`build.py CsUsdcProbe --const PROBE_PAD=90000 --report --gate 76800` → exit 1); `test_sizes_consistent` (`stream ≤ api + 64` and both > bytecode). `test_lib_probe.py::test_probe_runs_deployable_bytes` (deploys `CsUsdcProbe` from `build/`, calls a getter returning `Keccak` of `"abc"`, `4e03657a…`).
- [ ] **Step 2: Run, expect FAIL** (`python3 -m pytest contracts/credits/tests/test_build.py -q`).
- [ ] **Step 3: Implement** the signatures above. `build.py` uses the JDK of `jdk.lock` (`TEMURIN_11_URL`, `TEMURIN_11_SHA256`; downloads into `~/.cache/credits-jdk` once, verifies sha256, never uses a system `javac`), `javac --release 11 -g:none -cp tests/stubs-classes`. `CsUsdcProbe` has a long constant `PROBE_PAD` that sizes one nested class of distinct string constants (Task 3 uses it).
- [ ] **Step 4: Run, expect PASS**; harness locally on one jar: `python3 -m pytest contracts/credits/tests/harness/lib -q --node $S/node --jar $S/contract-executor.jar --jdk $S/jdk --trace-dir $S/tr`.
- [ ] **Step 5: CI.** `size` job: for every non-test contract in the manifest, `build.py NAME --report`, fail when `deploy > 76800`, print a table (`bytecode` vs 70,000, `deploy` vs 76,800) to the step summary; needs a node checkout for the Thrift IDL. `reproducible` job: build every contract on `ubuntu-24.04` and `ubuntu-22.04` and compare `sha256_classes` (§13.2 item 15). `harness` becomes a matrix over groups (`lib` now). Push, green.
- [ ] **Step 6: Commit** — `feat(credits): reproducible build, pointer source and deploy-size gate`.

---

### Task 3: Early private-network deploy of a realistic-size skeleton

**Files:**
- Create: `contracts/credits/tools/verify_deploy.py`, `contracts/credits/tests/network/deploy_probe_net.py`
- Modify: `.github/workflows/contract.yml` (job `deploy-probe`, dispatch input `deploy_probe`), `contracts/credits/README.md` (Deploy section)

**Interfaces:**
- Consumes: `build.py`, `deploy_tx.py`, `CsUsdcProbe` with `PROBE_PAD`; `.github/actions/credits-testnet` (input `hook`); legacy `bridge_contract_net.py` helpers (`smart_transaction`, `exact_balance`, `read_transaction`).
- Produces: `python3 tools/verify_deploy.py --api HOST:PORT --address B58 --deployer B58 --inner-id N --commit SHA NAME [--const K=V ...]` → exit 0 when every class equals `SmartContractGet(address).byteCodeObjects`, the pointer source equals the stored `sourceCode`, and `blake2s(deployer ‖ innerID 6 B LE ‖ concat(byte code))` equals the address; the calibrated size rule recorded in `deploy_tx.py`.

- [ ] **Step 1: Write `deploy_probe_net.py`** (same CLI as `tokens.py`: `work nodes [--via N] [--json OUT]`): build `CsUsdcProbe` at three pads so that the gate size is ≈ 75,000 B, ≈ 102,300 B and ≈ 102,500 B; deploy each with its pointer source by `TransactionFlow` (no `SmartContractCompile`); assert the first two land and are callable (`getTime`, the `Keccak` getter) on all 5 nodes with equal state hashes, the third is refused; run `verify_deploy.py` against the first; record `deploy_api`, `deploy_stream`, the node's verdict and the fee paid into `deploy_probe.json`.
- [ ] **Step 2: Workflow job** `deploy-probe` (dispatch only): `uses: ./.github/actions/credits-testnet` with `hook: contracts/credits/tests/network/deploy_probe_net.py`, `NODES=5 CONTRACTS=1 TOKENS=1 TOKENS_VIA=1 FUND=1`, mixed executors (`EXECUTOR_JAR_ALT=$OFFICIAL_JAR`).
- [ ] **Step 3: Run** `gh workflow run contract.yml -f deploy_probe=true`. Expected: the two smaller deploys land, the largest is refused, and the refusal boundary lies between the two measured sizes of the same measure. If neither measure predicts the boundary, fix `deploy_tx.sizes` until it does and re-run. Record which measure the node uses in the README and in `knowledge/platform/max-transaction-size.md` (§13.2 item 14).
- [ ] **Step 4: Commit** — `test(credits): pointer-source deploys of realistic size on the private network`.

---

### Task 4: Shrinker probe per contract (information only)

**Files:**
- Modify: `.github/workflows/shrinker-probe.yml`

**Interfaces:**
- Consumes: `manifest.json`, `build.py --out`.
- Produces: a dispatch-only report, per contract, of byte code before and after ProGuard variants (a) and (b), with the serialized-form check; never part of a deploy (Q5).

- [ ] **Step 1: Fix the jar set.** Add `log4j-api` and `log4j-core` 2.24.2 and the `org.json` jar at the version `proguard-base-7.7.0.pom` names, each verified against its Maven Central SHA-1 like the existing ones.
- [ ] **Step 2: Iterate over contracts.** Replace the single `CsUsdcBridge.java` compile by `build.py NAME --out work/NAME` for every non-test contract in `manifest.json` (and `legacy/CsUsdcBridge.java` once, as the baseline of §13.1), one size table row per contract and variant.
- [ ] **Step 3: Run** `gh workflow run shrinker-probe.yml`. Expected: green, every contract's serialized-form check "all identical". If it cannot be made green within this task, delete the workflow and `.github/shrinker/` instead and say so in the commit message (Q5: information only).
- [ ] **Step 4: Commit** — `ci(credits): shrinker probe per contract, information only`.

---

### Task 5: Spec amendments R1–R4 and the plan's SPEC-AMEND items (revision 9.4)

**Files:**
- Modify: `docs/spec.md`

**Interfaces:**
- Consumes: R1–R4 of the review's "Check of revision 9.3"; Decisions 8, 9, 10, 15.
- Produces: spec revision 9.4, which every later task implements.

- [ ] **Step 1: R1.** §5.5.1 `credits` bound, §5.5.2 `toExchange`, §11 `toExchange` row: at most 8 open credits per wallet; the last 256 of the 1,024 open slots only for wallets with no open credit; minimum swap fee on `toExchange` **0.05 csUSDC** (was 0.01); §12.4 P2 row to 0.05.
- [ ] **Step 2: R2.** §3.1 `T` row: credits of `EXCHANGE` move to the majority row; §7.10 withheld table: `ExchangeCredit` blocked by `ceil(N/2)` silent relayers from N = 14; §5.7.2: kind 1 pays the swap fee as one debit of kind 2, kind 0 paid it in Token, kind 2 none (Decision 10); §11 "where each parameter lives": `swapFee` and `conversionMax` in Token and Exchange.
- [ ] **Step 3: R3.** §5.5.1 and §5.5.2 (and §5.7.2 for debits): a bucket root hashes each record as created (residual excluded), computed when the bucket's last id is created; leaves as Decision 8; an open credit stays in the open table until it settles.
- [ ] **Step 4: R4.** §5.7.3, §7.6, §3.3 item 29, §11 "Claims (Exchange)": relayers deliver **every** claim untouched for 30 days, up to 16 per cycle, oldest first; the eviction age is **180 days** (was 90).
- [ ] **Step 5: Plan-found wording.** §5.4 payload formats: `ExchangeDebits` is `debitId:creditId:kind:wallet:amount`; §5.5.3 orphan flag clears at a majority (Decision 15); §5.6.3 and §5.1: `bindUpdate(nodeWallet, …)`, `leaveBond(nodeWallet, nonce, walletSig)`, `signerSig` empty for a `csReturn`-only change (Decision 9); §7.10 table: drop the leftover "`Allocation`"; §3.3 items in numeric order (27 before 28).
- [ ] **Step 6: Revision row and §15.** Revision 9.4 in the header and history; §15 rows for R1–R4 pointing at the sections.
- [ ] **Step 7: Commit** — `docs(spec): revision 9.4, R1–R4 and wording from the split plan`.

---

### Task 6: Certificate engine and test signer

**Files:**
- Create: `contracts/credits/src/lib/Cert.java`, `contracts/credits/tests/unit/lib/CertTest.java`, `contracts/credits/tests/harness/certs.py`, `tools/vectors/gen_certs.py`, `testvectors/certs.json`, `contracts/credits/tests/harness/matrix/{__init__.py,checks.py,test_cert_matrix.py}`
- Modify: `tools/vectors/verify_eip712.py` (cert domain, payload hashes), `testvectors/README.md`, `contracts/credits/manifest.json`

**Interfaces:**
- Consumes: `Keccak`, `Secp`, `Eip712.digest`, `Hex`, `Base58`, `Addr`.
- Produces:
  - `Cert.TYPES` (the 17 type strings of the catalogue, verbatim), `Cert.C_SIGNER_SET = 0 … C_DECISION = 16` in catalogue order.
  - `static byte[] Cert.domain(long chainId)`; `static Parsed Cert.parse(String type, String fields, String payload, byte[] bridge32)` (throws `state` for an unknown type, `mismatch` for non-canonical text or a payload hash mismatch, `limit` above 4,096 B, `amount` for a `uint256` above `Long.MAX_VALUE` units); `static byte[] Cert.hashStruct(Parsed p)`; `static byte[] Cert.digest(long chainId, byte[] structHash)`; `static String Cert.key(Parsed p)` (Decision 7).
  - `Parsed`: `int type; String[] f; String payload; long u64(int i); int u8(int i); long units(int i); byte[] b32(int i); String addr(int i); boolean bool(int i)`.
  - `static long Cert.signers(byte[] digest, String sigs, Members m, Excluder ex)` → member-index bitmask (64 bits; ignores non-members and excluded keys; throws `signature` on bad length, more than 64, unsorted or duplicated signers); `static void Cert.need(long mask, int threshold)` (`signature`); `interface Excluder { boolean excluded(byte[] signer20); }`.
  - `static final class Done implements Serializable` (watermark `below` + 256-bit window: `has(long)`, `add(long)` → `limit` at `below + 256`); `static final class Seqs implements Serializable` (`boolean newer(String key, long seq)`, `void set(String key, long seq)`, bounded by its constructor).
  - Python `certs.py` per the Shared interfaces block; `matrix/checks.py`: `CHECKS = [threshold_edge, replay, replay_same_block, wrong_target, stale_set, lag, before_genesis, noncanonical, superseded_seq]`, `Row(type, target, build)` where `build(env) -> Cert` prepares a valid certificate in that target's state; `test_cert_matrix.py` runs every check against every registered row (rows arrive with the contract tasks).
  - `testvectors/certs.json` (format 1, three-field domain `CreditsUsdcBridgeCert`): one vector per type, keys K1–K3 of `eip712.json`, payload and `payloadHash` where the type has one.

- [ ] **Step 1: Failing tests.** `CertTest`: `testTypeStringsVerbatim` (each `Cert.TYPES[i]` equals the catalogue; typeHash equals `certs.json`); `testVectors` (every vector's `structHash` and `digest`); `testThresholdsN2to64` (`T`, majority, two thirds for N = 2…64, e.g. N=14 → 7, 8, 10; N=64 → 7, 33, 43); `testNonMembersIgnoredDuplicatesRefused` (non-member signature ignored; duplicate or unsorted → `signature`; high-`s` → ignored; `v` = 0/1 → ignored); `testReplayOtherBridgeChainType` (other `bridge`, chain id 80002 vs 137, or another type with the same fields: count 0); `testFieldsCanonicalOnly` (`007`, `+1`, `0X…`, upper hex, trailing `|`, empty field, space, 2⁶⁴ → `mismatch`; 2⁶³ units → `amount`); `testPayloadAndSignatureCaps` (4,096 B ok, 4,097 → `limit`; 64 sigs ok, 65 → `signature`); `testDoneWindow` (`below + 255` ok, `+256` → `limit`); `testSeqsSupersede`; `testKeys` (every type's key per Decision 7).
- [ ] **Step 2: Run, expect FAIL** — `contracts/credits/tests/unit.sh lib CertTest`.
- [ ] **Step 3: Implement** the signatures above. Signature counting reuses `Secp.recoverAddress` and recovers every signature (no early exit), so the cost of a call does not depend on the order or validity of the signatures.
- [ ] **Step 4: Vectors.** `python3 tools/vectors/gen_certs.py > testvectors/certs.json`; `python3 -P tools/vectors/verify_eip712.py testvectors/certs.json` passes; CI regenerates and diffs it like `bind.json`.
- [ ] **Step 5: Run, expect PASS** — `unit.sh lib`; `python3 -m pytest contracts/credits/tests/harness/matrix -q …` (no rows yet: passes, prints 0 rows).
- [ ] **Step 6: Commit** — `feat(credits): certificate engine, test signer and certificate vectors`.

---

### Task 7: Signer-set copy, genesis and pending decisions

**Files:**
- Create: `contracts/credits/src/lib/{Copy,Decisions}.java`, `contracts/credits/tests/unit/lib/{CopyTest,DecisionsTest,GenesisTest}.java`
- Modify: `contracts/credits/manifest.json`

**Interfaces:**
- Consumes: `Cert`, `Eip712.hashSignerSet`, `Eip712.domainVault`; legacy `Registry` set records (`SetRec`, `SignerSetRecord`) and `Params` risk classes.
- Produces:
  - `static final class Members` (`String[] signers; byte[][] nodes; String[] evms; static Members parse(String payload)` sorted, 2–64, `mismatch` otherwise; `byte[] hashStruct(long nonce, boolean freeze)`; `int indexOfSigner(String)`; `int indexOfNode(byte[])`).
  - `static final class Copy implements Serializable`: `long nonce; long appliedAt; Members members()`; `int n(), t(), majority(), twoThirds(), u()`; `void genesis(Members set0, long now)`; `String applySignerSet(long chainId, byte[] vaultDomain, Parsed setFields, String payload, String sigs, long now, Excluder ex)` (strict `nonce + 1` else `done`/`state`; `T` of the current members; never refuses a valid set for an excluded key, M7); `String json(); String text()`.
  - `static final class GenesisData implements Serializable` (the seven keys, vault, `initialSetHash`, cap, dailyCap, conservativePrice, `t0`, versions, `hash`); `static GenesisData Genesis.check(Parsed p, String payload, String registryKey, String set0Hash)` (payload set hashes to `initialSetHash`, versions hash to `versionsHash`, `bridge = REGISTRY_KEY`, `SET0_HASH` when non-empty, more than half of set 0 signed; `state` on an empty required constant).
  - `static final class Decisions implements Serializable` (≤ 16 pending): `String receive(Parsed d, String payload, long now, boolean paused, Target t)` → `applied`/`pending <t>`; `int runDue(long now, boolean paused, Target t, Budget b)`; `interface Target { int risk(int kind, String key, String value); int threshold(int kind, String key, Copy c); void apply(int kind, String key, String value, long executedAt, long now); }` with `RISK_LOWER = 0, RISK_RAISE = 1, RISK_NOW = 2` and `-1` refused (`state`, L4); the same `(kind,key)` replaces a pending one and restarts its 7 days; a newer `seq` only.

- [ ] **Step 1: Failing tests.** `CopyTest`: `testVaultSignerSetVectors` (the `signerset-*` vectors of `eip712.json` apply as nonce 1 on a genesis set of K1–K3); `testStrictNonce` (nonce + 2 → `state`, nonce → `done`); `testTwoTo64Members` (1 or 65 → `mismatch`); `testLagCountsOwnMembers` (a signature of a member of set n+1 not yet applied is ignored); `testExcludedKeyNeverCountsButSetApplies` (M7). `GenesisTest`: `testSet0HashRequired` (wrong `initialSetHash` → `state`; empty `SET0_HASH` in a second-wave contract → `state`), `testMoreThanHalfOfSet0` (2 of 4 → `signature`, 3 of 4 ok), `testVersionsHash`. `DecisionsTest`: `testRaisingWaits7Days`, `testReplacementRestarts`, `testLoweringAtOnce`, `testPausedOnlyLoweringAndConflict`, `testUnknownKeyRefused`, `testOlderSeqDone`, `testSixteenPendingThenLimit`.
- [ ] **Step 2: Run, expect FAIL** — `unit.sh lib CopyTest GenesisTest DecisionsTest`.
- [ ] **Step 3: Implement** the signatures above.
- [ ] **Step 4: Run, expect PASS.**
- [ ] **Step 5: Commit** — `feat(credits): signer-set copy, genesis check and pending decisions`.

---

### Task 8: Contract core, common getters, state-budget and bounds frameworks

**Files:**
- Create: `contracts/credits/src/lib/Core.java`, `contracts/credits/src/shared/{Flags,Emit}.java`, `contracts/credits/tests/unit/lib/{CoreTest,FlagsTest,EmitTest,BudgetSupport}.java`, `contracts/credits/tests/bounds/__init__.py`
- Modify: `contracts/credits/tests/perf_bounds.py` (copied from legacy, generalized), `contracts/credits/manifest.json`, `.github/workflows/contract.yml` (`bounds` matrix job)

**Interfaces:**
- Consumes: legacy `Lazy`, `Gate`, `Snapshot`, `Amt.emittable`, `CsBook` emission, `Status`/orphan counters.
- Produces:
  - `static final class Core implements Serializable` (`long lastTime; int state;` `ST_UNLINKED = 0, ST_BOOTSTRAP = 1, ST_AWAITING = 2, ST_NORMAL = 3`; `long now(long blockTime)`; `GenesisData genesis; Copy copy`); `static IllegalStateException err(String prefix, String detail)`; `static final class Budget` (`Budget(int max)`, `boolean take()`, `int used()`); `static final class Snap implements Serializable` (`void take(long now, long[] values)` once per hour, `String json()`).
  - `Flags implements Serializable` (`boolean set(byte[] node32, int reason, boolean on, long now)` → seq + 1 only when `on` changes; `String json(byte[] node32, int reason)`; bounded 2 × 64 entries, entries of wallets off and older than 30 days evicted first).
  - `Emit` (`static BigDecimal emittable(BigDecimal owed)`, `static double toDouble(BigDecimal v)` with the L1 check).
  - Java `BudgetSupport.serializedSize(Object state) -> int` and `assertBudget(String contract, int bytes, int target)` (fails above 1,638,400 B, reports against the target).
  - `perf_bounds.py --contract NAME --node --jar NAME=PATH … --jdk --reps 20 [--xint] [--small] --json OUT --trace-dir DIR`, loading `tests/bounds/<contract>.py` with `build_max(env)`, `calls(env) -> list[Call(label, who, method, args, expect)]`, `state_target: int`; exit 1 on a call > 1,000 ms, a state > 1,638,400 B, a differing trace step or a call that did not take its path.
  - `bounds` CI job: matrix over contracts whose `gen/<NAME>.java` changed in the push (`git diff --name-only ${{ github.event.before }} ${{ github.sha }} -- contracts/credits/gen/`), every contract on `main`; dispatch input `bounds` takes a contract name, `all`, or `all-heap` (Task 34); `needs: [harness]`; timeout 240.

- [ ] **Step 1: Failing tests.** `CoreTest.testTimeNeverGoesBack`, `CoreTest.testBudgetChargedBeforeChange`, `CoreTest.testSnapshotOncePerHour` (two calls in one hour → one snapshot; a call with an earlier block time → none), `FlagsTest.testSeqOnlyOnChange`, `FlagsTest.testBound`, `EmitTest` (legacy `AmtTest.testEmittableRoundsDownAndCaps` moved).
- [ ] **Step 2: Run, expect FAIL**, **Step 3: Implement**, **Step 4: Run, expect PASS** — `unit.sh lib`.
- [ ] **Step 5: Bounds smoke.** `perf_bounds.py --contract CsUsdcProbe --small …` locally on one jar passes (a probe builder of two calls).
- [ ] **Step 6: Commit** — `feat(credits): contract core, flags, emission, state-budget and bounds frameworks`.

---

### Task 9: Custody port and the size gate

**Files:**
- Create: `contracts/credits/src/custody/{Outer,Withdrawals,Proof,Bonds,Reserve,Life,Gate}.java`, `contracts/credits/src/shared/{Bind,Pause,VaultView}.java`, `contracts/credits/tests/unit/custody/{WithdrawalsTest,ProofTest,BondsTest,ReserveTest,LifeTest,StateBudgetTest}.java`, `contracts/credits/tests/unit/lib/{BindTest,PauseTest}.java`
- Modify: `contracts/credits/manifest.json`, `contracts/credits/README.md` (Custody section)

**Interfaces:**
- Consumes: Tasks 6–8; moved from legacy: `Withdrawals`, `WRecord` → `Withdrawals`; `Proof` → `Proof`; `Merkle` folds; `Bind` + `Eip712.hashBind/hashLeave` → `shared/Bind`; `PauseState` → `shared/Pause` (two levels, Custody uses one); `Life` end-of-life rules (`checkBoundRelease`, final release, `userUsdcAtBlock`) → `custody/Life`; bond fields of `Relayer`, `CsBook` bond deposits, `BondPaid`, `Payable.Cmd` bond parsing → `Bonds`; `Reserve` and the reserve parts of legacy `Registry` and `Gov` → `Reserve`; `Link`/`VaultView` → `shared/VaultView`.
- Produces: `gen/CsUsdcCustody.java` compiling with every method of Tasks 10–12 present (bodies moved; new rules may still throw `state: todo`), and the size report.

- [ ] **Step 1: Move the unit tests** of the classes above from `legacy/tests/unit/` into `tests/unit/custody/` and `tests/unit/lib/`, references renamed; records now come from `Burn` fields; they fail to compile.
- [ ] **Step 2: Port.** Copy the classes into the modules above, adapt to `long` units and 32-byte keys where legacy used strings, drop `Json` (getters as `|` text), wire `Outer` with the method signatures of Tasks 10–12 and the `Gate` rows of §5.12 for Custody.
- [ ] **Step 3: Run, expect PASS** — `unit.sh custody`, `unit.sh lib`.
- [ ] **Step 4: Size.** `python3 contracts/credits/tools/build.py CsUsdcCustody --report`. Write in the README the measured byte code, the deploy size and the projection (measured + the §5.15 estimate of each rule still `todo`). **STOP RULE (applies at the end of Tasks 9–12):** if the measured byte code exceeds 70,000 B, or the projection exceeds 70,000 B, stop and report to the controller: the owner decides on Q2 option (B) (end-of-life bond rules to Gov decisions, −4 KB); the report also gives what levers 1–2 of §5.15 (shorter details and getter keys, merged small classes) would save. Nothing moves out of Custody without the owner.
- [ ] **Step 5: CI** — add `custody` to the `unit` matrix; `size` reports Custody. Push, green.
- [ ] **Step 6: Commit** — `feat(custody): port withdrawals, proofs, bonds, reserve and pause; size measured`.

---

### Task 10: Custody bonds: deposits, binding in any order, locks, releases, `RelayerStatus` and genesis

**Files:**
- Modify: `contracts/credits/src/custody/{Outer,Bonds,Life}.java`, `contracts/credits/src/shared/Bind.java`
- Create: `contracts/credits/tests/harness/custody/{test_bonds.py,test_genesis.py}`, `contracts/credits/tests/harness/matrix/rows_custody.py`, `contracts/credits/tests/unit/custody/KeysTest.java`

**Interfaces:**
- Consumes: Task 9 modules; `Copy`, `Genesis.check`, `Seqs`.
- Produces (Custody):
  - `public String payable(BigDecimal amount, byte[] userData)` (`bond` only); `public String bindBond(String nodeWallet, String evmWallet, String evmSigner, String csReturn, long nonce, String walletSig, String signerSig)`; `public String bindUpdate(String nodeWallet, String evmSigner, String csReturn, long nonce, String walletSig, String signerSig)`; `public void lockBond()`; `public String leaveBond(String nodeWallet, long nonce, String walletSig)`; `public void withdrawBondDeposit()`; `public void withdrawBond()`; `public BigDecimal releaseExcessBond(String nodeWallet)`.
  - Getters: `getBond(String nodeWallet)` → `nodeWallet|evmWallet|csReturn|bindNonce|bondCs|status|statusSeq|locked|exitNonce|exitAt|removedFromVaultAt|pausesMs|excessReleaseAt|slashId`; `getBondDeposit(String)`; `getKey(String evmSigner)` → `nodeWallet|from|until|lifeIndex`; `bindDigest(…)`, `leaveDigest(…)` (as legacy); `getState()` lists `unbonded` and `unboundKeys`.
  - `relay` types: `Genesis`, `SignerSet`, `RelayerStatus` (majority; per `nodeWallet` `seq` kept in `statusSeq` ≤ 2,048, surviving compaction, N7).
  - Test constants for the private network and e2e: `BOND_INITIAL`, `MIN_BOND`, `BOND_MIN_PAYMENT` as in legacy Decision 5.

- [ ] **Step 1: Failing tests** (`test_bonds.py`): `test_bond_refused_above_amount_paused_blocked`; `test_deposit_table_64_stale_eviction_emits` (65th depositor evicts a ≥ 7-day-old unbound deposit, the amount emitted to that wallet in the call; none evictable → `limit`); `test_bind_bond_both_signatures_exact_deposit`; `test_bind_any_order` (an older `Bind` binds its key but changes `csReturn` only from a higher nonce); `test_keys_per_bond_record_16_new_life_resets` (P1: 16 keys ok, 17th `limit`; after compaction and a new bond record 16 more bind); `test_certificate_never_binds` (a `RelayerStatus` with another `csReturn` changes nothing in the bond); `test_csreturn_bridge_address_refused` (own address; after genesis each genesis address → `address`); `test_withdraw_before_genesis_any_time`; `test_status_seq_survives_compaction` (old `seq` → `done` after the bond record is compacted); `test_released_7_days_after_cancelled_or_rejected`; `test_rejected_emitted_after_30_days_not_while_paused`; `test_valve_180_days_never_member`; `test_leave_bond_highest_nonce_seen` (M5); `test_withdraw_bond_rules` (exitAt + 30 d + `pausesMs`; vault view `signerNonce ≥ exitNonce` + 30 d; `csReturn` a contract → call fails, bond stays); `test_slashed_status_without_custody_slash_releases_as_exiting` (H5); `test_inactive_keeps_bond`. `test_genesis.py`: `test_genesis_requires_every_set0_bond_with_set0_key`, `test_genesis_locks_only_set0`, `test_lock_bond_after_genesis`, `test_stranger_genesis_needs_own_bonds` (§3.3 item 21). `rows_custody.py`: rows for `Genesis`, `SignerSet`, `RelayerStatus`.
- [ ] **Step 2: Run, expect FAIL** — harness on one jar, `tests/harness/custody`.
- [ ] **Step 3: Implement** the rules of §5.6.3 items 1–6 and §5.14 step 6 (Custody) with the signatures above.
- [ ] **Step 4: Run, expect PASS**; `unit.sh custody`; matrix rows pass.
- [ ] **Step 5: Size** (STOP RULE of Task 9). **Step 6: CI** green on both jars. **Step 7: Commit** — `feat(custody): bonds bound in any order, locks, releases, RelayerStatus and genesis`.

---

### Task 11: Custody records and proofs: `Burn`, `proveFalseSignature`, `slashUnbound`, reserve and appeal

**Files:**
- Modify: `contracts/credits/src/custody/{Outer,Withdrawals,Proof,Reserve}.java`
- Create: `contracts/credits/tests/harness/custody/{test_records.py,test_proofs.py,test_reserve.py}`, rows in `matrix/rows_custody.py`

**Interfaces:**
- Consumes: Task 10.
- Produces (Custody):
  - `relay` types `Burn` (majority, strict `withdrawalId = nextWithdrawalId`), `Decision` kinds `reserve`, `bond`, `param`, `block` (Task 12 applies `block`).
  - `public long proveFalseSignature(long id, int kind, String to, BigDecimal amount, String creditsTo, String fallback, String sigHex, String merklePath)` → slash id; `public long slashUnbound(String nodeWallet)` → slash id; `public void appeal(String evidenceHash)`; `public BigDecimal payReserve(long proposalId, int index)`.
  - Getters: `getWithdrawal(long id)` → `id|kind|from|to|creditsTo|fallback|amount|time|hash`; `getWithdrawalsFrom(long id, int n)` (lines); `getWithdrawalRoot(long bucket)`; `getWithdrawalFoldRoot(long fold)`; `getNextWithdrawalId()`; `claimHash(long id, int kind, String to, BigDecimal amount, String creditsTo, String fallback)`; `getSlash(long slashId)` → exactly the `Slashed` fields in catalogue order plus `appealAt|reserveLeft`; `getReserve()` → `total|pooled|payouts`.

- [ ] **Step 1: Failing tests.** `test_records.py`: `test_burn_majority_strict` (N=14: 7 signatures → `signature`, 8 applied; id + 1 → `state`; same id → `done`); `test_record_hash_equals_vault_claim` (eth-account `Claim` struct hash); `test_compaction_buckets_folds_and_limit` (variant `WITHDRAWAL_BUCKET=4L`); `test_burn_applies_while_paused_and_blocked`. `test_proofs.py`: `test_false_cases` (id ≥ next + 64; kept record with other data after `proofDepth` 200 s; compacted with bucket path and with fold path); `test_honest_signature_not_provable` (before 200 s and on equal data); `test_prover_not_node_nor_csreturn`; `test_slash_stops_every_key_at_once_copy_still_applies` (M7); `test_key_bound_only_by_set_not_slashable_framing_slashes_nobody` (§12.1 trust boundary); `test_slash_unbound_after_7_days`, `test_slash_unbound_refused_while_signer_keys_full` (P1), `test_slash_unbound_not_when_bound_in_time`; `test_double_rotation_neither_bound_set_chain_moves` (N5: both `Bind`s bound in either order, sets apply); `test_proofs_open_paused_blocked`; `test_slash_getter_matches_slashed_cert`. `test_reserve.py`: `test_reserve_two_thirds_7_days_any_order`, `test_return_needs_appeal_within_30_days`, `test_reserve_list_16_and_17`, `test_pool_reimburse_after_compaction` (30 d with empty reserve, `max(slashedAt, appealAt) + 90 d`). Rows for `Burn` and `Decision(reserve)`.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** §5.6.2 and §5.6.4. **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size** (STOP RULE). **Step 6: CI** green. **Step 7: Commit** — `feat(custody): records from Burn, proofs, slashUnbound, reserve and appeal`.

---

### Task 12: Custody pause, vault view, block and end of life; Custody state budget and bounds

**Files:**
- Modify: `contracts/credits/src/custody/{Outer,Life,Gate}.java`, `contracts/credits/src/shared/{Pause,VaultView}.java`
- Create: `contracts/credits/tests/harness/custody/{test_pause.py,test_life.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/custody.py`; update `tests/unit/custody/StateBudgetTest.java`

**Interfaces:**
- Consumes: Tasks 9–11; `Flags` (reason 16).
- Produces (Custody): `public String pause(String reason)`, `public String approveUnpause(long nonce, boolean unfounded)`, `@Getter getPause()`, `@Getter getFlag(String nodeWallet, int reason)`; `relay` `VaultView` (`T`), `Decision` `block`, `param` (`bondAmount`, `creditsConfirmations`); `getVaultView()`.

- [ ] **Step 1: Failing tests.** `test_pause.py`: `test_pause_stops_bond_bind_releases_pay_reserve`; `test_records_and_proofs_continue_while_paused`; `test_once_per_7_days_and_30_after_unfounded`; `test_unfounded_flag_source` (`getFlag(node, 16)` seq + 1, `on`); `test_pauses_ms_extend_release`. `test_life.py` (legacy Task 17 tests moved): `test_vault_view_hour_boundary` (previous hour accepted at its next hour's first ms; older → `done`; `signerNonce` above the copy or below the held view → `mismatch`); `test_block_at_once_bond_and_releases_follow_end_of_life`; `test_end_of_life_365_with_1_percent_and_730`; `test_final_release_last_two_members` (§3.3 item 22, ruling: accepted residual); `test_zero_path_needs_post_block_view`. `test_state_matrix.py`: §5.12 rows for Custody in every state. `StateBudgetTest.testCustodyWorstCase` (64 bonds, 2,048 keys, 2,048 `statusSeq`, 511 records, 1,023 roots, 256 folds, 64 deposits, 4 × 16 payouts; ≤ 400 KB target, fail > 1,638,400 B).
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement.** **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder** `tests/bounds/custody.py`: the maximum state above (roots via the `WITHDRAWAL_BUCKET=4L` variant as in legacy Task 19); timed calls include `relay SignerSet` with 43 signatures at N = 64, `Burn` with 33, `proveFalseSignature` with a fold path, `withdrawBond`, `payReserve`, every getter. Dispatch `bounds: CsUsdcCustody`; expected PASS; record medians in the README.
- [ ] **Step 6: Size** (STOP RULE). **Step 7: Commit** — `feat(custody): pause, vault view, block and end of life; bounds`.

---

### Task 13: Token port: ledger, holder policy, genesis and vault view

**Files:**
- Create: `contracts/credits/src/token/{Outer,Ledger,TokenParams,Gate}.java`, `contracts/credits/tests/unit/token/{LedgerTest,TokenParamsTest,StateBudgetTest}.java`, `contracts/credits/tests/harness/token/{test_token.py,test_genesis.py}`, `contracts/credits/tests/harness/matrix/rows_token.py`
- Modify: `contracts/credits/manifest.json`

**Interfaces:**
- Consumes: legacy `Ledger` (D24 packing), `Params` (Token keys), `LinkPayload` cap rules; `shared/VaultView`; Tasks 6–8.
- Produces (Token): `getName()`, `getSymbol()`, `getDecimal()`, `totalSupply()`, `balanceOf(String)`, `allowance(String, String)` (`@Getter`); `boolean transfer(String to, BigDecimal amount)`; `boolean transferFrom(String from, String to, BigDecimal amount)`; `void approve(String spender, BigDecimal amount)`; `boolean burn(BigDecimal)` (throws `use burnForEvm`); `boolean setFrozen(boolean)` (throws `state`); `void register()`; `String payable(BigDecimal, byte[])` (throws `state`); `relay` `Genesis`, `SignerSet`, `VaultView`. `Ledger`: `long balance(byte[] key)`, `void transfer(...)`, `void mint(byte[] to, long units)` (holder-exempt), `void settle(byte[] to, long units)` (holder-exempt), `void toExchange(byte[] from, long units)`, `void fromExchange(byte[] to, long units)`; `static final byte[] EXCHANGE = new byte[32]`; `MAX_HOLDERS` (Task 18 fixes the value, start 20,000).

- [ ] **Step 1: Failing tests.** `LedgerTest` (moved, plus `testExchangeKeyNeverAnArgument`, `testMintBeyondMaxHolders`); `test_token.py`: legacy `test_token.py` tests; `test_transfer_to_bridge_contract_refused` (each of the seven genesis addresses and the zero key as `to`, spender, owner → `address`); `test_new_holder_needs_1_csusdc`, `test_rest_below_001_to_dust`, `test_transfer_from_rest_rule`; `test_payable_throws_returns_cs`. `test_genesis.py`: `test_cap_rules` (cap ≤ 1,000,000, ≤ 20,000 while founders reach `T`, `dailyCap ≤ cap/5`), `test_wrong_set0_hash_refused` (H6), `test_takes_cap_and_t0_until_first_vault_view`. Rows `Genesis`, `SignerSet`, `VaultView` for Token.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** §5.5.1, §5.5.2 ledger and holder policy, §5.14 step 6 (Token). **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size** — `build.py CsUsdcToken --report`; above 70,000 B after levers 1–2 of §5.15: stop and ask the owner (no feature moves without the owner). Applies at the end of Tasks 13–18.
- [ ] **Step 6: CI** (`token` in `unit` and `harness` matrices). **Step 7: Commit** — `feat(token): ledger, holder policy, genesis and vault view`.

---

### Task 14: Mints by certificate, `reportMintSigs`, orphan flag and participation source

**Files:**
- Create: `contracts/credits/src/token/{Mints,Credits}.java` (Credits: the record table, kinds 1 here, kind 0 and 2 in Task 16), `contracts/credits/tests/unit/token/MintsTest.java`, `contracts/credits/tests/harness/token/test_mint.py`
- Modify: `contracts/credits/src/token/Outer.java`, `matrix/rows_token.py`

**Interfaces:**
- Consumes: legacy `Mints`, `MintData`, `MintResult` (window, records, conflict hashes; approvals replaced by the `Mint` certificate), `Status` orphan counting; `Flags`.
- Produces (Token): `public String mint(long depositId, String to, BigDecimal amount, BigDecimal maxCsPrice, String evmTxHash, String sigs)` → `applied`; `public String reportMintSigs(long depositId, String to, BigDecimal amount, BigDecimal maxCsPrice, String evmTxHash, String sigs)` → `ok <joined> <orphans>` or `mismatch`; getters `getMint(long id)` → `{"id","status","hash","mask","time","other","otherMask"}`, `getMintedBelow()`, `getFlag(String nodeWallet, int reason)` (8), `getParticipation(long epoch)` (source 1 payload). `Credits.open(int kind, byte[] wallet, long units, long price, long now) -> long creditId` and `Credits.openCount()`.

- [ ] **Step 1: Failing tests** (`test_mint.py`): `test_mint_window` (`depositId < nextDepositId + 256` and `< mintedBelow + 256`, else `limit`); `test_mint_once_done`; `test_mint_needs_t_members`; `test_fee_and_conversion_budget` (net 100 → 2 csUSDC; net 9 → min not raised; net ≥ 10 → at least 1; cap 20) with a kind-1 credit; `test_conversion_skipped_to_genesis_address` (N8); `test_conversion_skipped_at_1024_open_mint_applies` (N1); `test_mint_while_blocked_ids_below_limit_no_fee_no_conversion`; `test_report_mint_sigs_participation_10_minutes`; `test_orphans_and_mismatch_at_t_full_pause_once` (a second other hash marks, no re-pause); `test_orphan_flag_more_than_3_in_7_days` (`getFlag(node, 8)` seq/on/off); `test_participation_payload_exact`. Row `Mint` (via `mint`) in the matrix.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** §5.5.3. **Step 4: Run, expect PASS.** **Step 5: Size.** **Step 6: Commit** — `feat(token): mints by certificate, mint reports, orphans and participation`.

---

### Task 15: Burn requests, `migrate` and source roots (R3)

**Files:**
- Create: `contracts/credits/src/token/Burns.java`, `contracts/credits/src/lib/Roots.java` (in `Merkle`'s file if smaller), `contracts/credits/tests/unit/token/BurnsTest.java`, `contracts/credits/tests/harness/token/test_burn.py`
- Modify: `contracts/credits/src/token/Outer.java`

**Interfaces:**
- Consumes: legacy `Withdrawals` (records, buckets, folds → generic `Roots`), legacy `burnForEvm`/`migrate` checks (Decision 28 of the legacy plan).
- Produces (Token): `public long burnForEvm(BigDecimal amount, String evmAddress)`; `public long migrate(BigDecimal amount, String newCreditsAddress, String fallbackEvmAddress)`; getters `getBurn(long id)` → the `Burn` fields plus `time`, `getBurnsFrom(long id, int n)`, `getBurnRoot(long bucket)`, `getBurnFoldRoot(long fold)`, `getNextWithdrawalId()`. `Roots implements Serializable`: `void add(long id, byte[] leaf)` (root at the bucket's last id), `byte[] root(long bucket)`, `byte[] fold(long f)`, kept-in-full rule passed by the owner (512, open items kept).

- [ ] **Step 1: Failing tests.** `test_burn.py`: `test_burn_rules` (`≥ minWithdrawal`; `amount − bridgeFee ≤ dailyCap` else `cap`; address not zero, vault, `USDC_TOKEN`, lowercase); `test_burn_fee_none_while_blocked`; `test_small_burn_open_while_paused_closed_full_pause` (§3.3 item 27); `test_512_burns_one_block_all_accepted` (N2, no throttle); `test_burn_root_leaf_is_hash_struct_burn` (eth-account `Burn` struct hashes, Merkle root equal); `test_fold_after_1024_roots` (variant bucket 4); `test_migrate_rules` (only blocked with target, 7 days after arrival, not paused, no fee, kind 1, `to` = new vault); `test_migrate_new_address_bridge_refused` (each genesis address and the new Token → `address`). `BurnsTest.testRootComputedAtLastIdOfBucket`.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** §5.5.4 and the C1 rules of §5.5.2 with Decision 8. **Step 4: Run, expect PASS.** **Step 5: Size.** **Step 6: Commit** — `feat(token): burn requests, migrate and source roots`.

---

### Task 16: `toExchange`, credit records and buyback slices (R1)

**Files:**
- Modify: `contracts/credits/src/token/{Credits,Outer}.java`
- Create: `contracts/credits/src/token/Slices.java`, `contracts/credits/tests/unit/token/{CreditsTest,SlicesTest}.java`, `contracts/credits/tests/harness/token/test_to_exchange.py`

**Interfaces:**
- Consumes: Tasks 14–15 (`Credits`, `Roots`); legacy `Rewards` epoch and slot logic (slot budget, epoch roll from `t0`).
- Produces (Token): `public long toExchange(BigDecimal amount, BigDecimal maxPrice)` → credit id; getters `getCredit(long id)` → `ExchangeCredit` fields plus `time`, `residual`; `getCreditsFrom(long id, int n)`; `getCreditRoot(long bucket)`; `getCreditFoldRoot(long fold)`; `getOpenCredits()` → `{"open","reservedFree","perWallet"}`; `getEpoch()` → `{"epoch","slot","sliceBudget","fund"}`. `Credits`: `long residual(long id)`, `boolean open(long id)`, `void settle(long id, long units)`.

- [ ] **Step 1: Failing tests.** `test_to_exchange.py`: `test_amount_bounds` (`1 ≤ amount ≤ dailyCap` else `amount`); `test_fee_whole_amount_min_005` (amount 10 → fee 0.05; 100 → 0.1; to `buybackFund` even with no fill, P2/R1); `test_per_wallet_8_open` (9th → `limit`); `test_last_256_reserved` (with 768 open, a wallet with an open credit → `limit`, a wallet without one → ok; at 1,024 → `limit` for all); `test_refused_paused_blocked`; `test_credit_root_as_created` (R3: the leaf ignores the residual; a bucket with an open credit compacts; the open record stays readable by `getCredit`); `test_slice_once_per_hour_same_and_regressing_time` (two calls in one slot, and a call with a lower block time → one kind-2 credit); `test_slice_budget_fund_div_168_at_roll`, `test_skipped_slots_not_caught_up`, `test_fees_wait_next_roll`, `test_slice_skipped_when_table_full`, `test_no_slice_while_paused`. `CreditsTest.testResidualAndSettle`.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** §5.5.2 `toExchange` and slices with Decision 11. **Step 4: Run, expect PASS.** **Step 5: Size.** **Step 6: Commit** — `feat(token): toExchange with per-wallet and reserved limits, credit records, buyback slices`.

---

### Task 17: `ExchangeDebits`, shortfalls and Token decisions

**Files:**
- Create: `contracts/credits/src/token/Debits.java`, `contracts/credits/tests/unit/token/DebitsTest.java`, `contracts/credits/tests/harness/token/{test_debits.py,test_decisions.py}`
- Modify: `contracts/credits/src/token/{Outer,TokenParams}.java`, `matrix/rows_token.py`

**Interfaces:**
- Consumes: `Credits`, `Ledger`, `Decisions`, legacy `Params` validation and conflict resolution.
- Produces (Token): `relay` `ExchangeDebits` (`T`, strict `fromId = nextDebitId`, ≤ 64 ids) and `Decision` kinds `param` (`bridgeFee`, `minWithdrawal` two thirds, `conversionRate`, `conversionMin`, `conversionMax`, `swapFee`), `minDeposit`, `conflict`, `migration`, `block`, `voidShortfall`; getters `getShortfalls()` → `[{"id","debitId","wallet","units"}]`, `getDebits()` → `{"next","void","paid"}`. `Debits.apply(Parsed range, String payload, long now) -> String`.

- [ ] **Step 1: Failing tests.** `test_debits.py`: `test_strict_from_id_and_range_64` and `test_debits_range_64_and_65` (65 ids → `limit`); `test_paid_up_to_residual_credit_settles`; `test_void_debits_counted_no_shortfall` (unknown credit, settled credit, above residual: ignored, `void` + n, range applies; P3); `test_real_rest_paid_after_false_credit`; `test_kind2_to_fund`; `test_settle_exempt_from_holder_rule`; `test_refused_in_full_pause_applies_in_single_pause`; `test_i23_exchange_equals_open_residuals` (after every step). `DebitsTest.testShortfallOnlyOnInjectedBug` (an `EXCHANGE` balance lowered by the test → shortfall recorded, paid first when covered; 256 then `limit`). `test_decisions.py`: `test_hard_caps_refused_cap` (bridgeFee 1.000001, swapFee 1.01 %, conversionRate 10.1 %, conversionMax 101, minWithdrawal below bridgeFee + 1, minDeposit 1 or ≤ bridgeFee); `test_raising_param_waits_7_days_lowering_at_once`; `test_min_withdrawal_needs_two_thirds`; `test_conflict_ends_mint_mismatch_pause`; `test_migration_opens_7_days_after_arrival`; `test_void_shortfall_two_thirds_7_days_named_ids_only` (balances, burns, credits unchanged); `test_forged_decision_still_capped_and_delayed` (§3.3 item 19). Rows `ExchangeDebits`, `Decision` (each Token kind).
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** the `relay` of §5.5.2 and §5.9.3 for Token. **Step 4: Run, expect PASS.** **Step 5: Size.** **Step 6: Commit** — `feat(token): debits bound to credits, shortfalls and decisions`.

---

### Task 18: Token pause, block; Token state budget and bounds

**Files:**
- Modify: `contracts/credits/src/token/{Outer,Gate}.java`, `contracts/credits/src/shared/Pause.java`
- Create: `contracts/credits/tests/harness/token/{test_pause.py,test_block.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/token.py`; update `tests/unit/token/StateBudgetTest.java`

**Interfaces:**
- Consumes: Tasks 13–17; legacy Task 14 and 17 tests.
- Produces (Token): `public String pause(String reason)`, `public String approveUnpause(long nonce, boolean unfounded)`, `getPause()`, `getFlag(node, 16)`; final `MAX_HOLDERS`.

- [ ] **Step 1: Failing tests.** `test_pause.py` (legacy pause tests moved): single pause stops mints, `toExchange`, `migrate`, burns ≥ 1,000 net; full pause by a second distinct pauser for 72 h, renewable by a third; mint-mismatch full pause never expires; `U` to lift; unfounded flag and 30-day ban. `test_block.py`: no fee and no conversion, `toExchange` → `blocked`, slices keep spending the fund, `blockDepositLimit` from the first `withdrawOnly` view. `test_state_matrix.py`: §5.12 rows for Token. `StateBudgetTest.testTokenWorstCase` (holders at `MAX_HOLDERS`, 512 allowances, 256 mint records, 1,024 open credits, 512 burns and 512 credits in full, 1,023 roots and 256 folds each, 256 shortfalls, 16 pending decisions): set `MAX_HOLDERS` to the largest multiple of 500 that keeps the state ≤ 1.2 MB (Q4; expected ≈ 20,000).
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement.** **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder** `tests/bounds/token.py` (the state above without shortfalls, which only a bug creates; their size is covered by the Java test); timed calls include `mint` with a conversion credit, `relay ExchangeDebits` of 64 debits, `toExchange`, `burnForEvm`, `transfer` to a new holder at the cap, `relay SignerSet` with 43 signatures. Dispatch; PASS; README.
- [ ] **Step 6: Size.** **Step 7: Commit** — `feat(token): two-level pause, block; bounds and holder cap`.

---

### Task 19: Exchange port: asks, band and claims (R4)

**Files:**
- Create: `contracts/credits/src/exchange/{Outer,Book,Band,Claims,ExParams,Gate}.java`, `contracts/credits/tests/unit/exchange/{BookTest,BandTest,ClaimsTest,StateBudgetTest}.java`, `contracts/credits/tests/harness/exchange/{test_asks.py,test_claims.py,test_genesis.py}`, `contracts/credits/tests/harness/matrix/rows_exchange.py`
- Modify: `contracts/credits/manifest.json`

**Interfaces:**
- Consumes: legacy `Book`, `Order`, `Fill`, `TakeResult`, `Book.Placed` (asks only: bid paths dropped), `Band` (the neutral day becomes "while blocked"), `CsBook` (claims without return addresses), `Payable.Cmd` (`ask|<price>`); `shared/Emit`.
- Produces (Exchange): `public String payable(BigDecimal amount, byte[] userData)` (`ask|<price>`) → ask id; `public void cancelAsk(long id)`; `public void deliverCs(String wallet)`; `public void claimCs()`; getters `getAsks(int count)`, `getAsk(long id)`, `getMarket()`, `getCsClaimable(String wallet)`, `getClaims(int from, int count)` → `[{"wallet","cs","untouchedSince"}]`; `relay` `Genesis` (band opens at `conservativePrice`), `SignerSet`. `Claims`: `boolean credit(byte[] wallet, BigDecimal cs, long now, boolean exempt)`, `CLAIM_EVICT_MS = 180 days`.

- [ ] **Step 1: Failing tests.** Moved legacy book and band tests for asks; `test_asks.py`: `test_ask_rules` (≥ 10 CS, band, tick, 20 per wallet, 1,000 open, 1,100 records, eviction of the worst by a strictly better ask, refused without a claim slot); `test_cancel_every_state`; `test_small_returns_emitted_or_dust` (Task 15 rule); `test_payable_other_text_throws`; `test_band_roll_once_at_utc_midnight` (two calls at 00:00:00.000 and one with an earlier block time → one roll); `test_neutral_day_only_while_blocked`. `test_claims.py`: `test_deliver_to_claim_wallet`; `test_untouched_definition` (credit or successful delivery resets it); `test_evict_only_180_days_untouched_when_full` (179 days → `limit`; 180 → evicted to CS dust; R4); `test_dust_joins_next_pot`; `test_claim_at_least_0001_never_dropped`. Rows `Genesis`, `SignerSet` for Exchange.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** §5.7.3 with R4. **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size** — above 70,000 B after levers 1–2: stop and ask the owner (bids are already out, Q1). Applies at the end of Tasks 19–21. **Step 6: CI.** **Step 7: Commit** — `feat(exchange): asks, band and claims with untouched eviction`.

---

### Task 20: `ExchangeCredit`, debit records and credit caps

**Files:**
- Create: `contracts/credits/src/exchange/{XCredits,XDebits}.java`, `contracts/credits/tests/unit/exchange/{XCreditsTest,XDebitsTest}.java`, `contracts/credits/tests/harness/exchange/test_credits.py`
- Modify: `contracts/credits/src/exchange/Outer.java`, `matrix/rows_exchange.py`

**Interfaces:**
- Consumes: `Book.take…` (closed-form fills, legacy F9), `Band.floor/ceil`, `Claims`, `Roots`, `Done`.
- Produces (Exchange): `relay` `ExchangeCredit` (majority, window 256); getters `getDebit(long id)` → `{"id","creditId","kind","wallet","units","time"}`, `getDebitsFrom(long id, int n)`, `getDebitRoot(long bucket)`, `getDebitFoldRoot(long fold)`, `getNextDebitId()`, `getCreditApplied(long creditId)` → `{"applied","spent","debits":[from,to]}`, `getCreditWindow()` → `{"applied24h","room"}`.

- [ ] **Step 1: Failing tests** (`test_credits.py`): `test_kind0_buy_up_to_price_50_fills_cs_to_claim`; `test_kind1_conversion_max_cs_price_pays_swap_fee_debit_kind2` (Decision 10); `test_kind2_slice_no_fee_25_fills_to_pot`; `test_debits_name_credit_and_sum_to_amount` (L7, I28); `test_per_credit_caps_buy_nothing` (kind 1 above `conversionMax`, kind 2 above 1,000, kind 0 above 200,000: one debit of the whole amount); `test_window_200000_applied_volume_rest_returned`; `test_blocked_buys_nothing`; `test_no_claim_slot_buys_nothing`; `test_new_claim_needs_1_cs_for_buys`; `test_credit_once_window_256`; `test_debit_records_512_roots_folds` (leaf per Decision 8); `test_false_credit_bounded_by_caps` (§3.3 item 17). Row `ExchangeCredit`.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** §5.7.2. **Step 4: Run, expect PASS.** **Step 5: Size.** **Step 6: Commit** — `feat(exchange): credits with caps, debit records bound to credits`.

---

### Task 21: Pots, `Payout`, Exchange decisions; Exchange state budget and bounds

**Files:**
- Create: `contracts/credits/src/exchange/Pots.java`, `contracts/credits/tests/unit/exchange/PotsTest.java`, `contracts/credits/tests/harness/exchange/{test_payout.py,test_decisions.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/exchange.py`
- Modify: `contracts/credits/src/exchange/{Outer,ExParams}.java`, `matrix/rows_exchange.py`

**Interfaces:**
- Consumes: legacy `Rewards` pot and part payment (owed entries, retry); `Decisions`.
- Produces (Exchange): `relay` `Payout` (`T`; answers `pending` until every entry of the part is paid) and `Decision` kinds `param` (`swapFee`, `bandDown`, `bandUp`, `bandMinTrade`, `bandIdleDays`, `conversionMax`), `price`, `block`; getters `getPot(long epoch)` → `{"epoch","pot","paid","parts","closed"}`, `getEpoch()`.

- [ ] **Step 1: Failing tests.** `test_payout.py`: `test_credit_floor6_pot_ppb`; `test_sum_parts_at_most_1e9`; `test_entry_without_slot_pending_retried`; `test_payout_part_64_and_65_wallets`; `test_epoch_closed_after_4_joins_next_done` (M10); `test_rounding_and_dust_to_next_pot`; `test_slices_while_blocked_still_pot`. `test_decisions.py`: `test_band_caps`; `test_price_lower_now_raise_7_days_x2_once_per_7_days`; `test_swap_fee_param`. `test_state_matrix.py`: Exchange rows of §5.12. `StateBudgetTest.testExchangeWorstCase` (1,000 asks, 1,100 records, 1,024 claims, 512 debits, roots, 4 epochs of parts; ≤ 500 KB).
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** §5.7.4. **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder** `tests/bounds/exchange.py`; timed: `relay ExchangeCredit` filling 50 asks at 0.000001, a slice of 25 fills, `relay Payout` of 64 wallets, `deliverCs` with eviction, `relay SignerSet` with 43 signatures. Dispatch; PASS; README.
- [ ] **Step 6: Size.** **Step 7: Commit** — `feat(exchange): pots and payouts, decisions; bounds`.

---

### Task 22: Registry port: records, the `Bind` of every key, signer sets, status counter

**Files:**
- Create: `contracts/credits/src/registry/{Outer,Registry,Sets,Versions,Gate}.java`, `contracts/credits/tests/unit/registry/{RegistryTest,SetsTest,StateBudgetTest}.java`, `contracts/credits/tests/harness/registry/test_registry.py`
- Modify: `contracts/credits/manifest.json`

**Interfaces:**
- Consumes: legacy `Registry`, `Relayer`, `SetRec`, `SignerSetRecord`, `SignerUse`, `Status` (bonds, digests, pause and vote data removed); `shared/Bind`.
- Produces (Registry): `public long applyRelayer(String evmWallet, String evmSigner, String csReturn, String signatureUrl, String nodeApi, String version, String walletSig, String signerSig)`; `public void cancelApplication()`; `public void setSignatureUrl(String url)`; `public void setRelayerReturn(String csReturn, String walletSig)`; `public void rotateSigner(String evmSigner, String walletSig, String signerSig)`; `public void leave(String walletSig)`; getters (legacy names) `getRelayers()`, `getRelayer(long id)`, `getSignerSet(long nonce)`, `getApplyNonce(String nodeWallet)`, `getVersions()`, plus `getBind(long id, int keyIndex)` → `{"nodeWallet","evmWallet","evmSigner","csReturn","nonce","walletSig","signerSig"}` and `getRelayerStatus(String nodeWallet)` → the `RelayerStatus` fields in catalogue order.

- [ ] **Step 1: Failing tests.** Legacy registry tests moved (bond parts removed); `test_registry.py`: `test_apply_no_bond_check_both_signatures`; `test_apply_csreturn_bridge_address_refused`; `test_bind_of_every_key_kept` (16 keys → 16 `getBind`); `test_status_counter_global_on_every_change` (apply, return change, status change: seq + 1 each); `test_rotate_refused_while_applied_or_no_new_set`; `test_leave_rules` (empty signature after 180 days Inactive; set ≥ 2); `test_64_records_evicts_oldest_rejected_7_days`; `test_set_recorded_on_membership_change_only`. `StateBudgetTest.testRegistryWorstCase` (64 records × 16 `Bind`s ≈ 133 KB, 2,048 history, nonce floors, 64 sets + 256 hashes; ≤ 550 KB).
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** §5.8 State and methods. **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size** — above 70,000 B after levers 1–2: stop and ask the owner. Applies at the end of Tasks 22–24. **Step 6: CI.** **Step 7: Commit** — `feat(registry): relayer records with every Bind, sets and status counter`.

---

### Task 23: Bootstrap by certificate, genesis, `activate` and `post`

**Files:**
- Create: `contracts/credits/src/registry/Boot.java`, `contracts/credits/tests/unit/registry/BootTest.java`, `contracts/credits/tests/harness/registry/{test_bootstrap.py,test_activate.py}`, `contracts/credits/tests/harness/matrix/rows_registry.py`
- Modify: `contracts/credits/src/registry/Outer.java`

**Interfaces:**
- Consumes: legacy `Life` bootstrap and `LinkPayload` set-0 rules, legacy Attest Bootstrap counting rule (Task 7 ruling).
- Produces (Registry): `relay` `BootstrapConditions`, `Genesis`, `ConditionsDay`, `VoteOutcome`; `public void activateBootstrap()`; `public String activate(long relayerId)`; `public String updateStatus(long relayerId)`; `public void post(String type, String key, String sigHex)`; getter `getBootstrap(long day)` → per subject `{"id","D","T","F","B"}`.

- [ ] **Step 1: Failing tests.** `test_bootstrap.py`: `test_value_counts_with_3_applicants_2_signers_more_than_half_of_others` (both outcomes; re-evaluated against applicants of now); `test_today_or_yesterday_only`; `test_signers_must_be_applied_applicants`; `test_activate_bootstrap_3_with_dtfb_true` (founders `Active`, set 0 sorted by signer, `freezeFounders` false, versions ≤ 16, `AwaitingVault`); `test_awaiting_vault_leave_rerecords_or_back_to_bootstrap` (N7); `test_genesis_set0_equal_normal_applicants_vote_start_now`. `test_activate.py`: `test_activate_needs_passed_vote_matching_vote_start_and_conditions_day`; `test_vote_outcome_majority_not_t` (N = 14: 7 → `signature`; H4); `test_retries_until_passed_at_90_days_then_rejected`; `test_rejected_on_failed_outcome_and_at_vote_end_90`; `test_64_active_limit`; `test_post_records_nothing`. Rows `BootstrapConditions`, `Genesis`, `ConditionsDay`, `VoteOutcome`.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** §5.14 steps 3–9 (Registry) and §5.8 `activate`. **Step 4: Run, expect PASS.** **Step 5: Size.** **Step 6: Commit** — `feat(registry): bootstrap by certificate, genesis, activate and post`.

---

### Task 24: Registry inputs: `RelayerFlag`, `Slashed`, `Decision`; Registry bounds

**Files:**
- Modify: `contracts/credits/src/registry/{Outer,Registry}.java`, `matrix/rows_registry.py`
- Create: `contracts/credits/tests/harness/registry/{test_status.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/registry.py`

**Interfaces:**
- Consumes: legacy `Status` rules (Task 9, 15 rulings).
- Produces (Registry): `relay` `RelayerFlag` (majority on and off; allowed pairs: source 1 reasons 8, 16; source 2 reason 16; source 5 reason 2; source 6 reasons 1, 4; others `state`), `Slashed` (majority), `Decision` (`admitVersion`, `retireVersion`, `block`); thresholds from the latest recorded set.

- [ ] **Step 1: Failing tests** (`test_status.py`): `test_inactive_while_any_reason_active_again_without_vote`; `test_flag_seq_per_source_wallet_reason` (older seq `done`, reused slot never refused, M6); `test_flag_source_reason_pairs`; `test_participation_not_applied_below_max_3_t`; `test_divergence_member_7_days`; `test_unfounded_30_days`; `test_slashed_terminal_out_of_next_set_keeps_slash_id`; `test_version_admit_retire_14_days_grace`; `test_block_closes_apply_activate`; `test_status_published_with_next_seq`. `test_state_matrix.py` for Registry. Rows `RelayerFlag`, `Slashed`, `Decision`.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** §5.8 status rules. **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder** `tests/bounds/registry.py` (64 records, 8 Applied, 16 keys each, 2,048 history); timed: `applyRelayer` with eviction, `rotateSigner`, `leave`, `relay RelayerFlag` with 33 signatures at 64 members, `updateStatus` with 16 refreshes. Dispatch; PASS.
- [ ] **Step 6: Size.** **Step 7: Commit** — `feat(registry): flags, slashes and decisions by certificate; bounds`.

---

### Task 25: Attest port: attestations, conditions with `B`, participation reports

**Files:**
- Create: `contracts/credits/src/attest/{Outer,Attest,Trust,Gate}.java`, `contracts/credits/src/shared/{Tallies,Mirror}.java`, `contracts/credits/tests/unit/attest/{AttestTest,TrustTest,StateBudgetTest}.java`, `contracts/credits/tests/harness/attest/test_attest.py`
- Modify: `contracts/credits/manifest.json`

**Interfaces:**
- Consumes: legacy `Attest`, `Trust`, `Tally` (renamed `ExactTally` in `shared/Tallies`), `ElemTally` (kinds `vault`, `link`, `voters`, `payees`, `reservePayees` removed).
- Produces (Attest): `public String attest(long period, String kind, String payload, String version)` (`conditions`, `participation`); `relay` `Genesis`, `SignerSet`, `RelayerStatus` (majority; the subjects of `conditions` come from the mirror); getters `getAttestation(String kind, long period, int chunk)`, `getConditions(long id)`, `getTrust(String wallet)`, `getReportDays()`; `Mirror implements Serializable` (`void apply(Parsed status)`, `int status(long relayerId)`, `byte[] node(long relayerId)`).

- [ ] **Step 1: Failing tests.** Legacy attestation tests moved; `test_attest.py`: `test_conditions_dtfb_per_element_positive_t_negative_majority`; `test_own_entry_uuuu`; `test_same_payload_reevaluates_other_limit`; `test_four_hashes_eviction_rejoin_only_existing`; `test_participation_days_independent_or_ed`; `test_trusted_false_only_with_20_report_days`; `test_condition_divergence_two_days_rewards_only`. `StateBudgetTest.testAttestWorstCase` (≤ 300 KB).
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** §5.9.1 counting. **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size** — above 70,000 B after levers: stop and ask. Applies to Tasks 25–26. **Step 6: CI.** **Step 7: Commit** — `feat(attest): conditions with the bond element and participation reports`.

---

### Task 26: Attest outputs and inputs; Attest bounds

**Files:**
- Modify: `contracts/credits/src/attest/{Outer,Attest}.java`
- Create: `contracts/credits/tests/harness/attest/{test_outputs.py,test_state_matrix.py}`, `contracts/credits/tests/harness/matrix/rows_attest.py`, `contracts/credits/tests/bounds/attest.py`

**Interfaces:**
- Consumes: `Mirror`, `Flags`, `Decisions`.
- Produces (Attest): `relay` `Decision` (`admitVersion`, `retireVersion`, `param` delegation minimum / donors / max donor share, `block`); getters `getConditionsDay(long day)` → the `ConditionsDay` payload, `getFlag(String nodeWallet, int reason)` (2), `getParticipation(long epoch)` (source 5 payload).

- [ ] **Step 1: Failing tests** (`test_outputs.py`): `test_conditions_day_payload_lists_four_true`; `test_conditions_flag_30_decided_false_days_on_ok_run_off`; `test_participation_less_one_per_divergence`; `test_mirror_follows_status_seq`; `test_delegation_param_caps` (< 500,000, donors < 2, share > 90 % → `cap`); `test_block`. Rows `Genesis`, `SignerSet`, `RelayerStatus`, `Decision` for Attest.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement.** **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder** (64 subjects, 1,024 trusted wallets, 30 report days, 4 hashes per key); timed `attest` of a 128-wallet report and of conditions for 64 subjects. Dispatch; PASS.
- [ ] **Step 6: Size.** **Step 7: Commit** — `feat(attest): certified outputs, status mirror and decisions; bounds`.

---

### Task 27: Tally port: voters and the community vote

**Files:**
- Create: `contracts/credits/src/tally/{Outer,Voters,Gate}.java`, `contracts/credits/tests/unit/tally/{VotersTest,StateBudgetTest}.java`, `contracts/credits/tests/harness/tally/test_vote.py`, `contracts/credits/tests/harness/matrix/rows_tally.py`
- Modify: `contracts/credits/manifest.json`

**Interfaces:**
- Consumes: legacy `Voters`, `Voter` (vote data from Registry records), `shared/Tallies`, `Mirror`.
- Produces (Tally): `public long registerVoter()`; `public String submitVoters(long day, int chunk, String payload, String version)`; `public void voteApplication(long relayerId, boolean yes)`; `relay` `Genesis`, `SignerSet`, `RelayerStatus` (applications with `voteStart`, `voteEnd`, `csReturn`); getters `getVoter(String)`, `getVoters(int from, int count)`, `getApplication(long relayerId)`, `getVoteOutcome(long relayerId)` → the `VoteOutcome` fields in catalogue order or `""`.

- [ ] **Step 1: Failing tests.** Legacy voter tests moved; `test_vote.py`: `test_register_voter_every_state_1024_slots_eviction`; `test_voter_with_open_vote_not_evicted`; `test_vote_only_registered_strictly_before_vote_start`; `test_member_votes_as_relayer_once`; `test_passes_third_of_members_and_third_of_eligible`; `test_rejected_at_vote_end`; `test_vote_closed_while_blocked`; `test_outcome_getter_matches_vote_outcome_cert`. `StateBudgetTest.testTallyWorstCase` (filled by Tasks 27–29; ≤ 400 KB).
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** §5.9.2 voters. **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size** — above 70,000 B after levers: stop and ask. Applies to Tasks 27–29. **Step 6: CI.** **Step 7: Commit** — `feat(tally): voters and the community vote`.

---

### Task 28: Digests and the divergence flag

**Files:**
- Create: `contracts/credits/src/tally/Digests.java`, `contracts/credits/tests/unit/tally/DigestsTest.java`, `contracts/credits/tests/harness/tally/test_digests.py`
- Modify: `contracts/credits/src/tally/Outer.java`

**Interfaces:**
- Consumes: legacy `Digests` (Task 9 rulings: same-hash repeat re-counts; Inactive compared, not counted).
- Produces (Tally): `public String submitDigest(long period, String digestHash, String version)`; getters `getDigests()`, `getFlag(String nodeWallet, int reason)` (4).

- [ ] **Step 1: Failing tests:** `test_current_or_previous_hour_one_per_member`; `test_t_active_submitters_fix_digest_others_marked`; `test_inactive_compared_not_counted`; `test_divergence_3_of_24_flag_seq`; `test_same_hash_repeat_recounts_after_t_drop`.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** §5.9.2 digests. **Step 4: Run, expect PASS.** **Step 5: Size.** **Step 6: Commit** — `feat(tally): digests and divergence flag`.

---

### Task 29: Reward accounting: `Participation`, `Payees`, `closeAccounting`, `Payout` source; Tally bounds

**Files:**
- Create: `contracts/credits/src/tally/Accounting.java`, `contracts/credits/tests/unit/tally/AccountingTest.java`, `contracts/credits/tests/harness/tally/{test_accounting.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/tally.py`
- Modify: `contracts/credits/src/tally/Outer.java`, `matrix/rows_tally.py`

**Interfaces:**
- Consumes: legacy `Rewards` (eligibility, split, owner share snapshot, pending shares per slot, departed table; the pot itself is in Exchange).
- Produces (Tally): `relay` `Participation` (majority), `Payees` (`T`, member of the copy), `Decision` (`param` `ownerShare`, versions, `block`); `public String closeAccounting(long epoch)` → `done` | `more`; getters `getAccounting(long epoch)` → `{"epoch","sources","closed","parts","eligible"}`, `getPayout(long epoch, int part)` → the `Payout` payload, `getFlag(node, 1)`.

- [ ] **Step 1: Failing tests** (`test_accounting.py`): `test_close_after_both_sources_or_2_days`; `test_close_accounting_at_epoch_boundary` (a close at the epoch's last ms → `time`; first ms of the next → allowed; once); `test_eligible_member_whole_epoch_80_percent`; `test_owner_share_snapshot_20_percent_to_csreturn_from_status` (M3: never from `Payees`); `test_payees_pro_rata`; `test_payees_16_and_17` (17 entries → `limit`); `test_small_parts_merge_into_csreturn` (Decision 16); `test_parts_at_most_64_wallets_sum_1e9`; `test_low_participation_flag_two_epochs_cleared_on_recovery`; `test_owner_share_cap_50`. Rows `Participation`, `Payees`, `Decision` for Tally.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** §5.9.2 accounting. **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder** (1,024 voters, 64 members' digests over 24 periods, 4 epochs of participation and 64 payee lists of 16); timed `closeAccounting` with 64 members, `voteApplication`, `submitDigest`, `relay Payees`. Dispatch; PASS.
- [ ] **Step 6: Size.** **Step 7: Commit** — `feat(tally): reward accounting and payout parts; bounds`.

---

### Task 30: Gov port: proposals, votes, execution and the `Decision` source

**Files:**
- Create: `contracts/credits/src/gov/{Outer,Gov,GovParams,Gate}.java`, `contracts/credits/tests/unit/gov/{GovTest,StateBudgetTest}.java`, `contracts/credits/tests/harness/gov/test_gov.py`, `contracts/credits/tests/harness/matrix/rows_gov.py`
- Modify: `contracts/credits/manifest.json`

**Interfaces:**
- Consumes: legacy `Gov`, `Proposal`, `World`, `Gov.Parsed`, `Params` (format checks only; the targets enforce hard caps).
- Produces (Gov): `public long propose(String kind, String key, String value)`; `public String vote(long proposalId, boolean yes)`; `public String execute(long proposalId)`; `public void attachReserveList(long proposalId, String payload)`; `relay` `Genesis`, `SignerSet`; getters `getProposal(long id)` (legacy format), `getDecision(long proposalId)` → `{"proposalId","kind","seq","key","value","executedAt","targets"}` (the `Decision` fields and payload).

- [ ] **Step 1: Failing tests** (legacy governance tests moved; `test_gov.py`): `test_propose_member_text_limits`; `test_vote_changeable_until_voting_end`; `test_majority_and_two_thirds_count_copy_now`; `test_execution_window_delayed_kinds_from_max_passed_voting_end_21_days`; `test_immediate_kinds_from_passed_at`; `test_open_bounds_32_3_per_creator_4_reserved_48_records`; `test_seq_per_kind_key`; `test_reimburse_list_hash_bound_votes_refused_until_attached`; `test_migration_only_while_blocked`; `test_decision_getter_matches_cert_fields`. `StateBudgetTest.testGovWorstCase` (≤ 200 KB).
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** §5.9.3. **Step 4: Run, expect PASS.**
- [ ] **Step 5: Size** — above 70,000 B after levers: stop and ask. Applies to Tasks 30–31. **Step 6: CI.** **Step 7: Commit** — `feat(gov): proposals, votes, execution and decisions`.

---

### Task 31: Gov inputs and vault actions; Gov bounds

**Files:**
- Modify: `contracts/credits/src/gov/{Outer,Gov}.java`, `matrix/rows_gov.py`
- Create: `contracts/credits/tests/harness/gov/{test_slashed.py,test_state_matrix.py}`, `contracts/credits/tests/bounds/gov.py`

**Interfaces:**
- Consumes: Task 30.
- Produces (Gov): `relay` `Slashed` (majority; reserve record); the automatic `prover` proposal 30 days after a `Slashed` arrived (the relayers sign its decision only when Custody's `getSlash` shows no appeal); `@Getter getApproved()` (legacy format with per-kind `seq`, ordered by `executedAt`); `block` sets Gov's own flag.

- [ ] **Step 1: Failing tests** (`test_slashed.py`): `test_slashed_majority_creates_reserve_record`; `test_auto_prover_proposal_after_30_days`; `test_manual_prover_when_slashed_withheld`; `test_get_approved_cap_gas_min_deposit_block_migration_seq`. `test_state_matrix.py` for Gov. Row `Slashed` for Gov.
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement.** **Step 4: Run, expect PASS.**
- [ ] **Step 5: Bounds builder** (32 open, 48 records, 4 reserve lists); timed `vote`, `execute`, `propose`, `relay Slashed` with 33 signatures. Dispatch; PASS.
- [ ] **Step 6: Size.** **Step 7: Commit** — `feat(gov): slashes, automatic prover proposal, vault actions; bounds`.

---

### Task 32: Multi-contract harness and relay simulator: the §12.1 scenarios

**Files:**
- Create: `contracts/credits/tests/relay/{__init__.py,sim.py,vault_model.py,invariants.py}`, `contracts/credits/tests/harness/multi/{conftest.py,test_genesis.py,test_flows.py,test_admission.py,test_epoch.py,test_governance.py,test_life.py}`
- Modify: `contracts/credits/tests/compare_traces.py` (several contracts per test), `.github/workflows/contract.yml` (`multi` in the `harness` matrix, on every push)

**Interfaces:**
- Consumes: every contract's Interfaces; `TestSigner`; catalogue.
- Produces:
  - `class Bridge7` (`deploy_first_wave()`, `deploy_second_wave(set0_hash)`, `contracts: dict[str, Contract]`, `genesis()`), deploying Registry and Custody, then the five others compiled with `REGISTRY_KEY` (the harness address of `CsUsdcRegistry`) and `SET0_HASH`, each deploy with the race retry.
  - `class RelaySim` (`__init__(self, bridge7, relayers, vault: VaultModel, *, transport)`; `pump(max_rounds=20) -> list[str]` reads every source getter, signs every true fact with each honest relayer's key, and submits in the §7.10 order: signer sets to the six copies, then `Burn` and `ExchangeDebits` in order, then the rest; a `done` answer is success); `class HarnessTransport`, `class NetworkTransport` (Task 35).
  - `VaultModel` (`deposit(to, amount, max_cs_price) -> deposit_id`, `claim(withdrawal_id)`, `view(hour) -> list` the `VaultView` fields).
  - `invariants.check(bridge7, vault) -> None` asserting I1, I5, I23 and equal copy nonces once relays settle.

- [ ] **Step 1: Failing scenarios** (each calls `invariants.check` after every `pump`): `test_genesis_two_waves_same_get_genesis_hash`; `test_deposit_with_conversion` (mint, credit kind 1, fills, debits back, CS claimable); `test_withdrawal_through_burn` (burn, `Burn` at a majority, Custody record equal to Token's request, claim hash matches eth-account); `test_buy_through_to_exchange`; `test_slash_then_slashed_to_registry_and_gov` (§3.3 item 25: Custody stops counting at once, Registry still lists until `Slashed`); `test_admission_end_to_end` (conditions in Attest, `ConditionsDay`, vote in Tally, `VoteOutcome`, `activate`, new set to the six copies); `test_epoch_slices_accounting_payout`; `test_governance_delays` (a raising `param` pending 7 days in its target; a lowering one at once); `test_block_end_of_life_migration`.
- [ ] **Step 2: Run, expect FAIL** — `python3 -m pytest contracts/credits/tests/harness/multi -q …` locally on one jar.
- [ ] **Step 3: Implement** the signatures above.
- [ ] **Step 4: Run, expect PASS**; CI on both jars, traces compared per contract (§13.2 item 16).
- [ ] **Step 5: Commit** — `test(credits): seven-contract harness with a relay simulator and cross-contract invariants`.

---

### Task 33: Fault mode, cross-contract attacks and certificate coverage

**Files:**
- Modify: `contracts/credits/tests/relay/sim.py` (fault options)
- Create: `contracts/credits/tests/harness/multi/{test_faults.py,test_attacks.py}`, `contracts/credits/tests/harness/matrix/test_coverage.py`
- Modify: `contracts/credits/README.md` (section "Residual risks")

**Interfaces:**
- Consumes: Task 32; every matrix row.
- Produces: `RelaySim(…, faults=Faults(withhold: set[str] = (), delay_s: dict[str, int] = {}, reorder: bool = False, duplicate: bool = False, replay: bool = False, colluders: list[int] = []))`; `test_coverage.py::test_every_type_target_pair_has_a_row` (the catalogue's pairs, 17 types) and `test_every_contract_refuses_unlisted_types` (`state`).

- [ ] **Step 1: Failing tests.** `test_faults.py`: `test_t_minus_1_offline_nothing_moves_then_resumes`; `test_withhold_each_type_nothing_moves_wrongly` (parametrized over the catalogue; users keep Token balances; §3.3 item 20); `test_copy_lag_counts_own_members_then_catches_up` (item 15); `test_reorder_duplicate_replay_done_and_state_equal`; `test_512_burns_512_credits_520_debits_one_minute` (N2, C1: every record certified in order, compacted ones from the archive with the root checked); `test_512_to_exchange_then_deposit` (N1); `test_1000_to_exchange_fee_and_limit` (R1, P2). `test_attacks.py`: `test_majority_false_burn_records_differ_request_kept` (item 18: Custody record ≠ Token request; ruling, no correction certificate); `test_majority_false_credit_void_debits_no_shortfall` (item 17, H2, P3); `test_t_false_debits_bounded_by_exchange_balance`; `test_vote_outcome_at_t_below_majority_refused` (H4, N ≥ 14); `test_slashed_without_custody_slash_releases_bond` (H5); `test_stranger_genesis_second_wave_refused` (H6, item 21); `test_unbonded_member_listed` (item 24); `test_key_lives_and_rotations` (P1); `test_rotation_in_registry_only_relayed_before_set` (H1); `test_unbound_key_slashed_after_7_days` (item 30); `test_undeliverable_claim_evicted_at_180_days` (item 29); `test_void_shortfall_named_only` (item 28); `test_small_burn_during_pause` (item 27). README "Residual risks": rulings for items 18, 22, 23, 26 (no test beyond the above: accepted by the spec).
- [ ] **Step 2: Run, expect FAIL.** **Step 3: Implement** the fault options. **Step 4: Run, expect PASS**; CI both jars.
- [ ] **Step 5: Commit** — `test(credits): relay faults, cross-contract attacks and certificate coverage`.

---

### Task 34: All seven at their bounds: 43-signature certificates and one executor heap

**Files:**
- Modify: `contracts/credits/tests/perf_bounds.py` (`--all`, `--xmx 768m`), `.github/workflows/contract.yml` (job `bounds-all` on dispatch and `main`)
- Create: `contracts/credits/tests/bounds/all.py`

**Interfaces:**
- Consumes: every `tests/bounds/<contract>.py`.
- Produces: `perf_bounds.py --all --xmx 768m` builds the seven maximum states in one executor process started with `-Xmx768m`, then interleaves calls to different contracts; reports per contract and exits 1 on a call > 1 s, an out-of-memory, or a differing trace.

- [ ] **Step 1: Write `all.py`** reusing the seven builders and a call list that alternates contracts, including a 43-signature certificate per copy contract (§13.2 item 18).
- [ ] **Step 2: Run** `gh workflow run contract.yml -f bounds=all-heap`. Expected: PASS. If a certificate call misses 1 s, implement the accumulated certificate of §5.4 "Cost" (a signer mask per key and struct hash, at most 4 open) in `Cert` and re-run; if the heap fails, stop and report the numbers to the owner (§13.2 item 20).
- [ ] **Step 3: README** results table; **Step 4: Commit** — `test(credits): seven contracts at their bounds on one executor heap`.

---

### Task 35: Private network: the seven deploys, verification and the scenario

**Files:**
- Modify: `contracts/credits/tests/network/bridge_contract_net.py` (rewritten on `tests/relay/sim.py`), `.github/workflows/contract.yml` (job `network`, unblocked)
- Create: `contracts/credits/tests/relay/network_transport.py`

**Interfaces:**
- Consumes: `build.py --deploy`, `deploy_tx.py`, `verify_deploy.py`, `RelaySim`, `NetworkTransport`, the Task 20 job of the legacy plan (action `credits-testnet`, 5 nodes, mixed executors, `RESTART_AT`).
- Produces: a green run of §12.2 with the seven contracts.

- [ ] **Step 1: Scenario** (variant `EVM_CHAIN_ID=31337L` and the test bond constants): deploy Registry and Custody with pointer sources; bonds, `bindBond`, `applyRelayer`, `BootstrapConditions`, `activateBootstrap`; build and deploy the second wave with `SET0_HASH`; run `verify_deploy.py` on all seven (address formula, classes, pointer source); `Genesis` to all seven, equal `getGenesis()`; mints with conversion, `burnForEvm` with its `Burn` relay, an ask, a `toExchange` buy with its debits, `deliverCs`; one signature exchanged through Registry's `post` and read back with `TransactionsGet` (§13.2 item 19); csUSDC balances in the token API equal `balanceOf` (item 7); equal state hashes on all 5 nodes; the restarting node resyncs with re-execution (item 1); per relay the latency from source record to applied (item 17).
- [ ] **Step 2: Run** `gh workflow run contract.yml -f network=true`. Expected: green; `tokens.log` reports every check; the README records the answered TO VERIFY items (1, 2, 4, 7, 14, 17, 19) with the run id.
- [ ] **Step 3: Commit** — `test(credits): seven contracts on the private network with verification and relays`.

---

### Task 36: Interface reference and spec §13 update

**Files:**
- Modify: `contracts/credits/README.md` (section "Relayer interface": per contract every method, getter and accepted certificate type, with formats), `docs/spec.md` (§13.1 facts verified by Tasks 3, 34, 35; §13.2 items closed or still open)
- Create: `contracts/credits/tests/check_interface.py`

**Interfaces:**
- Consumes: every Interfaces block; `javap` of each built contract.
- Produces: the reference the relayer plan is rewritten from.

- [ ] **Step 1: Failing check.** `check_interface.py` parses the README tables and compares names and parameter types with `javap -public` of each class in `build/`; a missing or extra public method fails.
- [ ] **Step 2: Write the tables**; run `python3 contracts/credits/tests/check_interface.py` → PASS; add it to the `assemble` job.
- [ ] **Step 3: Spec §13** updated with evidence (run ids, commits).
- [ ] **Step 4: Commit** — `docs(credits): relayer interface reference; spec runtime facts`.

---

## Self-review

- **Spec coverage.**
  - §5.1–5.2 (layout, common rules): Tasks 1, 8, each contract's port task. §5.3 copies: Task 7, rows in every copy contract, Task 33 (lag). §5.4 every type: catalogue; rows in Tasks 10–31; coverage test in Task 33.
  - §5.5 Token: 13–18. §5.6 Custody: 9–12. §5.7 Exchange: 19–21. §5.8 Registry: 22–24. §5.9 Attest 25–26, Tally 27–29, Gov 30–31. §5.10 pause: 12, 18. §5.11 budgets: `StateBudgetTest` per contract, bounds in 12, 18, 21, 24, 26, 29, 31, 34. §5.12: state-matrix tests per contract. §5.13: Global Constraints. §5.14: 10, 13, 23, 32, 35. §5.15: 2, 3, 4, 35.
  - §7.10 (order, keys, `post`, archive): Decision 7, Task 32 `RelaySim`, Task 23 `post`, Task 35 `TransactionsGet`, Task 33 archive burst.
  - §10: I1, I5, I23, I24 (32 invariants); I2 (14); I3, I14, I15, I19 (10–11); I4 (12, 21 accounts); I8, I26 (7, 17); I10 (10, 12); I16 (budgets); I18 (27, 23); I21, I22 (10, 22); I25 (6, 33); I27 (2, 3, 35); I28 (20, 21). I6, I7, I9, I11 (Solidity part), I12, I13, I17, I20 belong to the vault or are carried by Token's block tests (18) and genesis cap rules (13).
  - §12.1: Tasks 6 (engine), 7 (copies), 10–11 (Custody trust boundary, P1, N5), 17 (P3), 32–33 (multi-contract), bounds tasks. §12.2: Task 35. §12.5: Decision 17.
  - §13.2: items 13 (size per task), 14 (3), 15 (2), 16 (every harness), 17–20 (34, 35), 1, 2, 4, 7 (35).
  - §3.3 items 15–30: 15 (33), 16 (13, 14), 17 (20, 33), 18 (33, ruling), 19 (17), 20 (33), 21 (10, 33), 22 (12, ruling), 23 (2, 3, ruling), 24 (10, 33), 25 (32), 26 (ruling; 33 archive burst), 27 (15, 33), 28 (17, 33), 29 (19, 33), 30 (11, 33).
  - Review findings: R1 (5, 16, 33), R2 (5), R3 (5, 15, 16, 20), R4 (5, 19, 33).
- **Type consistency.** `Cert.parse/hashStruct/signers/need/key`, `Copy.applySignerSet`, `Decisions.receive/runDue`, `Members.parse`, `Roots.add/root/fold`, `Flags.set/json`, `Credits.open/residual/settle`, `deploy_contract`, `TestSigner.cert`, `RelaySim.pump` are named the same in every task that uses them; `bindUpdate` and `leaveBond` carry `nodeWallet` in Tasks 5, 10 and the catalogue.
- **Proportion.** Code blocks are signatures only; tests are named with their assertions; bodies are moved from the legacy nested classes named in each task.
- **Lessons applied.** Size gate from Task 2 on every push and a realistic deploy on the network in Task 3 (the 100 KiB limit surfaced only at legacy Task 20); the 1518 constants race retry and the stub idle-timeout fix in `deploy_contract` and `conftest.py` for every session; state-budget tests from each contract's first task; bounds per contract in parallel and only for changed contracts (the legacy bounds job took ≈ 45 min per push).
