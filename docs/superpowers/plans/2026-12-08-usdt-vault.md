# UsdcVault (Polygon) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build, test and deploy to Polygon Amoy the Solidity contract `UsdcVault` of the USDC bridge (deposits, threshold-signed claims with daily cap, queue, 24 h delay and whitelist, signer sets and founders, pause levels, caps, POL gas pool with refunds, permanent block and per-user migration), plus shared EIP-712 test vectors for the Java contract and the Go relayer.

**Architecture:** One non-upgradable contract with no owner (`src/UsdcVault.sol`) on top of two internal libraries: `VaultHashes` (struct types, type hashes, EIP-712 struct hashing, the only place that encodes messages) and `HourlyWindow` (rolling 24 h sums in hourly buckets). Every privileged action is a signed message of the current signer set checked by one internal verifier. A Foundry script generates `testvectors/eip712.json` from `VaultHashes`; an independent Python checker (eth-account) recomputes every digest and signer, so the vectors are not checked only against themselves.

**Tech Stack:** Solidity 0.8.28, Foundry (forge-std v1.9.4, pinned Foundry v1.2.3 in CI), OpenZeppelin Contracts v5.1.0, Python 3.12 + eth-account 0.13.4 (vector checker only), GitHub Actions with `foundry-rs/foundry-toolchain@v1`.

**Spec:** `docs/spec.md` (revision 7, 2026-12-09, D23: Polygon PoS + USDC): §0, §3.2–3.3, §4.2, §6 (all), §8.1, §8.2, §8.9, §8.10, §9, §10, §11, §12.3, §16.

## Global Constraints

- Solidity ≥ 0.8.24 (pinned `solc = "0.8.28"`, `evm_version = "cancun"`); no proxy, no owner, no admin function, no `selfdestruct`/`delegatecall` (I11).
- OpenZeppelin v5.1.0 `SafeERC20`, `ECDSA`, `EIP712`, `ReentrancyGuard`; nothing else from OZ in `src/` except `IERC20`/`ERC20` (mock only).
- EIP-712 domain `EIP712Domain(string name,string version,uint256 chainId,address verifyingContract)`, `name = "CreditsUsdcVault"`, `version = "1"`.
- Type strings, exactly (§6.2): `Claim(uint64 withdrawalId,uint8 kind,address to,uint256 amount,bytes32 creditsTo,address fallback)`; `SignerSet(uint64 nonce,address[] signers,bytes32[] nodeWallets,address[] evmWallets,address[] foundersToAdd,bool freezeFounders)`; `FounderRemoval(uint64 nonce,address founder)`; `Whitelist(uint64 nonce,address[] whitelist)`; `Cap(uint64 nonce,uint256 cap,uint256 dailyCap)`; `Pause(uint64 nonce,uint64 deadline)`; `Unpause(uint64 nonce,bool unfounded)`; `Block(uint64 nonce)`; `Migration(uint64 nonce,address target)`; `GasParams(uint64 nonce,uint256 gasFee,uint256 gasPoolTarget,uint256 maxRefundPerTx,uint256 maxRefundGasPrice,uint256 maxRefundPerHour)`; `FounderRemovalCancel(uint64 nonce,address founder)` (Decision 5); `MinDeposit(uint64 nonce,uint256 amount)` (spec D22).
- Signatures: 65 bytes `(r, s, v)`, low-`s` only, sorted strictly ascending by recovered signer, no duplicates, every signer in the current set; any bad signature reverts the call.
- Units (D23): native USDC on Polygon PoS, 6 decimals; csUSDC on Credits also 6 decimals, the same integer units; no multiple-of-10¹⁰ rule anywhere (amounts only need to be > 0 and within the caps).
- `threshold() = max(2, min(n/2 + 1, 7))`; `unpauseThreshold() = max(threshold(), ceil(2n/3))`; `n = signers.length`, at most 64.
- Constants (§11): `MIN_SIGNERS_FOR_DEPOSIT = 3`, `MAX_SIGNERS = 64`, `MAX_CAP = 1_000_000e6`, `FOUNDER_CAP = 20_000e6`, `DELAY_THRESHOLD = 1_000e6`, `CLAIM_DELAY = 24 hours`, `CHANGE_DELAY = 7 days` (cap/dailyCap increase, migration effect, fallback whitelist), `FOUNDER_REMOVAL_DELAY = 30 days`, `WHITELIST_FALLBACK_AFTER = 30 days`, `MIGRATION_FALLBACK = 30 days`, `FULL_PAUSE_MAX = 72 hours`, `PAUSE_COOLDOWN = 7 days`, `UNFOUNDED_PAUSE_BAN = 30 days`, `MAX_PAUSE_DEADLINE = 1 hours`, `MIN_DEPOSIT_INITIAL = 5e6`, `MIN_DEPOSIT_FLOOR = 1e6`, `MIN_DEPOSIT_CEIL = 1_000e6` (spec D22), `REFUND_STIPEND = 50_000`.
- Gas pool initial values in POL (D23; Solidity `ether` = 10¹⁸ wei = 1 POL): `gasFee = 0.01 ether`, `gasPoolTarget = 50 ether`, `maxRefundPerTx = 0.5 ether`, `maxRefundGasPrice = 500 gwei`, `maxRefundPerHour = 2.5 ether`; hard caps `0.1 ether`, `500 ether`, `5 ether`, `5_000 gwei`, `25 ether`.
- No function transfers user USDC except `claim`/`executeQueued` (I7). POL leaves only as refunds; `address(this).balance ≥ gasPool` (I20). No `receive`/`fallback`: plain POL is rejected.
- `nonReentrant` on every external function that moves USDC or POL (§6.4); checks-effects-interactions everywhere.
- Deployment only to Polygon Amoy, chainId 80002. The deployer key is read from the file at `$DEPLOYER_KEY_FILE`, never printed, logged or committed. No transaction on Polygon PoS mainnet (chainId 137) from any script of this plan.
- Repository texts (code, comments, docs, commit messages) in English.
- Work in the worktree `bridge/.worktrees/phase2` on branch `feat/phase2` (controller ruling); source directory `contracts/evm/`. Commits end with `Co-Authored-By: Claude Opus 5.5 (1M context) <noreply@anthropic.com>`.

## Review Focus

1. **Two relayers pause at the same moment** (both signed against the same vault state): both pauses must apply and the second must escalate to a full pause; a shared per-kind nonce would make the second revert. Pinned by `test_Pause_concurrentSignaturesFromTwoSignersBothApply` (Task 8).
2. **Signatures gathered before a signer-set rotation, submitted after it**: a claim carrying a signature of a key that left the set must revert, and the same claim must succeed once re-signed by current keys (the withdrawal is not burned by the failed attempt). Pinned by `test_Claim_revertsWithSignatureOfRotatedOutKey` (Task 6).
3. **`executeQueued` with nothing to do** (empty queue, only locked entries, `count = 0`, `count` larger than the queue, all entries already paid): returns 0, does not revert, changes nothing. Pinned by `test_ExecuteQueued_noopCasesReturnZero` (Task 7).
4. **A misbehaving successor vault on a `kind 1` claim** (pulls only part, pulls nothing, re-enters): partial pull reverts the claim, no pull pays the fallback, re-entry fails, and the vault's USDC allowance to the target is 0 after every path. Pinned by `test_Migration_successorPartialPullReverts`, `test_Migration_noPullPaysFallback`, `test_Migration_allowanceAlwaysZeroAfter` (Task 11).
5. **Limits lowered below what is already in flight**: a cap below `userUsdc` refuses deposits but leaves claims and the queue working; a `dailyCap` below a queued claim pays that claim once the window is otherwise empty. Pinned by `test_SetCap_capBelowUserUsdcBlocksDepositsOnly` (Task 9) and `test_ExecuteQueued_headAboveDailyCapPaidWhenWindowEmpty` (Task 7).

## Decisions taken by this plan

Where the spec is silent or a literal reading does not compile, this plan decides:

1. **Layout**: Foundry project at `contracts/evm/`; shared vectors at repository root `testvectors/eip712.json`; vector checker at `tools/vectors/`; runbook at `docs/runbooks/amoy-testnet-vault.md`.
2. **Names forced by Solidity**: the `Claim` field `fallback` is `fallbackTo` in Solidity (keyword), while the type string keeps `fallback`; the method `block` is `permanentBlock` (a function named `block` shadows the global `block`). The ABI names therefore differ from §6.3 for this one method.
3. **Nonces**: threshold messages use `nonce == nonces[kind] + 1` (strict, then stored); `SignerSet` uses `signerNonce + 1`; **`Pause` uses a per-signer counter `pauseNonces[signer] + 1`** so that two relayers can pause concurrently (Review Focus 1). `FounderRemoval` and `FounderRemovalCancel` share one counter. The kinds are `enum MsgKind { FounderRemoval /*0*/, Whitelist /*1*/, Cap /*2*/, Unpause /*3*/, Block /*4*/, Migration /*5*/, GasParams /*6*/, MinDeposit /*7*/ }`, read as `nonces(uint8)`; the relayer plan uses these numbers and reads `pauseNonces(address)` and `signerNonce()` for the other two.
4. **Constructor**: 3 to 64 founder triples, signers sorted strictly ascending, node wallets unique and non-zero, Polygon wallets non-zero; the initial whitelist equals the founders (§0 "founders form the first whitelist"); `cap ≤ FOUNDER_CAP` (all initial signers are founders, so they reach `T`), `dailyCap ≤ cap / 5` (no multiple-of-10¹⁰ rule since D23); gas parameters start at the §11 values as code constants; `creditsContract` stored as an immutable, informational only.
5. **Cancelling a threshold founder removal** (§6.3 says "cancelled by a majority of founders" but §6.2 has no message): new type `FounderRemovalCancel(uint64 nonce,address founder)` signed by a majority of `foundersInSet()`; a matured removal is applied by anyone with `finalizeFounderRemoval(founder)` (not refunded). The cancel is refunded like the request. §6.2 of the spec should list the new type.
6. **Founders are signer addresses** as in §6.1; a founder that rotates its key after `foundersFrozen` stops counting as a founder (before the freeze the `SignerSet` can re-add it with `foundersToAdd`). `freezeFounders = true` on an already frozen vault is a no-op (the Credits plan sends it on every set from nonce 1, its Decision 14), and `foundersToAdd` must then be empty. Flagged for the spec.
7. **`nodeWalletOf[key]` is permanent**: once a key is bound to a node wallet it can never be bound to another one (mirrors M1 on Credits and keeps proofs unambiguous); `signerOf`, `evmWalletOf` follow the current set; `removedAt` is set/cleared exactly as §6.3.
8. **Minimum deposit** (spec D22, 2026-12-09): state variable `minDeposit`, initially `MIN_DEPOSIT_INITIAL = 5 USDC`, changed by `setMinDeposit(MinDeposit, sigs)` with `threshold()` signatures (nonce kind 7, immediate, refunded), bounded in code to `[MIN_DEPOSIT_FLOOR, MIN_DEPOSIT_CEIL]` = 1–1,000 USDC (6-decimal units). The vault does not know `bridgeFee`; the Credits side refuses a proposal not above it.
9. **`maxCsPrice`** is `uint64` in units of 10⁻⁶ csUSDC per CS (the Credits price scale, §4.2); 0 = no limit. The vault only emits it.
10. **Rolling windows**: 24 hourly buckets `(uint64 hour, uint192 amount)`; `total(now)` sums buckets with `hour > now/3600 − 24`. The 24 h claim delay is exact seconds (`unlockTime = now + 24 hours`). Refunds use one bucket for the current hour.
11. **Undelayed window accounting**: a claim without a whitelist majority that passes the H3 test adds its amount to `undelayedWindow` when it is accepted (paid directly or queued only for the daily cap); a claim queued for the 24 h delay never adds to it.
12. **Queue**: one FIFO (`mapping(uint256 => QueuedClaim)` with `head`/`tail`), entries flagged paid in place; `head` skips paid entries. The "oldest unlocked queued claim" reservation used by `claim` scans at most `RESERVE_SCAN = 16` entries from `head`. `executeQueued(count)` examines at most `count` entries and returns how many it paid.
13. **Paused-mode claims** test only `window + amount ≤ dailyCap` (no head reservation, the queue is frozen while paused).
14. **Claim validation**: `to ≠ 0`; `amount > 0` (no multiple-of-10¹⁰ rule since D23); `kind 0` requires `creditsTo = 0` and `fallbackTo = 0`; `kind 1` requires `creditsTo ≠ 0` and `fallbackTo ≠ 0`; `kind > 1` reverts.
15. **`kind 1` payment** (at direct payment or from the queue): to the target via `depositFromMigration` only if `migrationTarget ≠ 0`, `block.timestamp ≥ migrationTime`, `to == migrationTarget`, `block.timestamp ≤ firstSeen + 30 days` (`firstSeen` = time of the `claim` call) and the call succeeds having pulled exactly `amount`; pulled 0 or reverted → paid to `fallbackTo`; pulled a different non-zero amount → the whole claim reverts. Approval is `forceApprove(amount)` before and `forceApprove(0)` after. This vault does not implement `depositFromMigration` itself (it is the first vault).
16. **Pause episode**: `pause` while not paused opens an episode (`pausedBy`); any later distinct signer in the same episode sets `fullPauseUntil = now + 72 h` (the second one starts the full level, later ones renew it, before or after expiry); a signer already in the episode reverts. Deadline rule: `now ≤ deadline ≤ now + 1 h`. An unfounded unpause bans every pauser of the episode for 30 days.
17. **Effective cap**: deposits check `userUsdc + amount ≤ effectiveCap()` where `effectiveCap() = foundersInSet() ≥ threshold() ? min(cap, FOUNDER_CAP) : cap`, so H4 also holds if founders regain `T` after a signer-set change.
18. **`setCap`**: every call clears both pending values; for each of `cap`, `dailyCap`, a value ≤ current applies at once, a larger one (≤ 2 × current) becomes pending for 7 days; the targets must satisfy `dailyCap ≤ cap / 5`, `cap ≤ MAX_CAP`, and the founder rule. Pending values (and a pending fallback whitelist) are applied lazily at the start of every state-changing external function and by the permissionless `pokePending()`.
19. **Refund eligibility**: `msg.sender` is a Polygon wallet `w`, or a submitter registered by `w` with `setSubmitter`, where `w == evmWalletOf[nw]` for a node wallet `nw` with `signerOf[nw] ≠ 0`. `setSubmitter` requires the caller to be such a wallet at registration and refuses an account already registered by another wallet. A failed refund transfer restores both `gasPool` and the hourly counter.
20. **Deploy key handling**: `script/deploy-testnet.sh` checks the key file (mode 600, outside the repository, chainId 80002 at the RPC) and passes the key to `forge script` only through the process environment of that one command (`DEPLOYER_PRIVATE_KEY`); `Deploy.s.sol` refuses any chain other than 80002. Testnet founder data (public addresses only) is committed in `contracts/evm/deploy/testnet-founders.json`; their private keys stay outside the repository.
21. **Contract size**: `via_ir = true`, `optimizer_runs = 200`, custom errors only; CI fails if `UsdcVault` runtime bytecode exceeds 24,576 bytes. If it does, lower `optimizer_runs` first (to 1), then move view-only helpers out; no external library linking.
22. **Vectors**: generated by a Foundry script from `VaultHashes` with fixed test keys, chainId 80002 and the fixed vault address `address(uint160(0x5A017))`; all integers are decimal strings; signatures are deterministic (RFC 6979); one negative vector carries the high-`s` twin of a valid signature. `Bind`/`Leave` (Credits domain) are out of scope here: the Credits plan owns and generates them in `testvectors/bind.json` with the same schema, and `tools/vectors/verify_eip712.py` checks that file too (it builds `EIP712Domain` from the domain fields present). `GenVectors.s.sol` is the only generator of `testvectors/eip712.json`; the Credits and relayer plans only read it. `testvectors/README.md` (this plan) documents the schema and both owners.

## Cross-plan interfaces

Ownership across the phase 2 plans: this plan owns the vault ABI and events, the EIP-712 encoding of vault messages, the nonce kinds and `testvectors/eip712.json`; the Credits plan (`2026-12-08-credits-contract.md`) owns contract method names, getter and attestation formats and the `Bind`/`Leave` encoding with `testvectors/bind.json`; the relayer plan (`2026-12-08-relayer.md`) adapts to both.

**Produces**
- `testvectors/eip712.json` and its only generator `script/GenVectors.s.sol` (Task 2); `testvectors/README.md`; `tools/vectors/verify_eip712.py`, which also checks the Credits plan's `bind.json`.
- ABI (from `out/UsdcVault.sol/UsdcVault.json`, extracted by the relayer plan's `make abi`): `deposit(uint256,bytes32,uint64)`; `claim((uint64,uint8,address,uint256,bytes32,address),bytes[]) returns (uint8 ClaimOutcome)` with the tuple component named `fallbackTo` (type string and vectors: `fallback`); `executeQueued(uint256) returns (uint256 paid)`; `updateSigners`, `requestFounderRemoval`, `cancelFounderRemoval`, `finalizeFounderRemoval`, `setWhitelist`, `setCap`, `pause(Pause,bytes)` (one signature), `unpause`, `permanentBlock` (spec name `block`), `setMigration`, `setGasParams`, `setMinDeposit`, `setSubmitter(address)`, `pokePending()`.
- Views the relayer reads: `signers()`, `signerNonce()`, `nodeWalletOf`, `signerOf`, `evmWalletOf`, `threshold()`, `unpauseThreshold()`, `nonces(uint8)`, `pauseNonces(address)`, `userUsdc()`, `nextDepositId()`, `cap()`, `dailyCap()`, `withdrawOnly()`, `blockedDepositId()`, `claimed(uint64)`, `queueHead()`, `queueTail()`, `queued(uint256)`, `paused()`, `isFullyPaused()`, `domainSeparator()`, `hashTypedData(bytes32)`, `gasPool()`.
- Nonces: `MsgKind` 0 FounderRemoval (shared with FounderRemovalCancel), 1 Whitelist, 2 Cap, 3 Unpause, 4 Block, 5 Migration, 6 GasParams, 7 MinDeposit; `SignerSet` uses `signerNonce + 1` (constructor set = nonce 0); `Pause` uses `pauseNonces[signer] + 1`.
- Events: `Deposit(uint64 indexed id, address indexed from, uint256 amount, bytes32 creditsTo, uint64 maxCsPrice)` with `maxCsPrice` in 10⁻⁶ csUSDC per CS (0 = no limit); `Claimed(uint64 indexed withdrawalId, uint8 kind, address indexed to, uint256 amount)` when paid; `ClaimQueued(uint64 indexed withdrawalId, uint256 index, uint64 unlockTime, bool delayed)`; `QueuedClaimPaid(uint256 indexed index, uint64 indexed withdrawalId)`; `MigratedToTarget`, `MigrationFallbackPaid`; `SignersUpdated`, `PauseApplied`, `Unpaused`, `CapSet`, `VaultBlocked`, `MigrationSet`, `SubmitterSet`, `Refunded`. `creditsTo`/`fallback` of a claim are not in `Claimed`: readers take them from `queued(index)` or the call data.

**Consumes**
- From the Credits plan: signer sets with `foundersToAdd = []` and `freezeFounders = true` from nonce 1 on (its Decision 14); `Cap`, `Block`, `Migration`, `GasParams`, `MinDeposit` values from executed proposals (`getApproved`, kind `minDeposit`); Claim data exactly as `hashClaim` of its Task 2; the link's `initialSignerSetHash` = `hashStruct(SignerSet{0, constructor signers, nodeWallets, evmWallets, [], false})`.
- Nothing from the relayer plan.

**Order across plans**
1. Tasks 1–2 land first: the Credits plan's Task 2 and the relayer plan's Task 5 read `testvectors/eip712.json`.
2. Tasks 3–11 land before the relayer plan's Task 31 (ABI extraction, Anvil test); Task 14 is independent of the other plans.

---

## File Structure

| Path | Responsibility |
|---|---|
| `contracts/evm/foundry.toml`, `remappings.txt`, `.gitignore` | Foundry config (profiles `default`, `ci`), fs permissions for `../../testvectors` and `./deploy` |
| `contracts/evm/lib/forge-std`, `lib/openzeppelin-contracts` | Git submodules, pinned tags |
| `contracts/evm/src/lib/VaultTypes.sol` | Message structs, `Founder` triple, `library VaultHashes` (type hashes, struct hashes, domain separator, digest) |
| `contracts/evm/src/lib/HourlyWindow.sol` | `library HourlyWindow` rolling 24 h buckets |
| `contracts/evm/src/interfaces/IUsdcVault.sol` | Events, errors, enums, `QueuedClaim`, external API; `IUsdcVaultSuccessor` |
| `contracts/evm/src/UsdcVault.sol` | The vault |
| `contracts/evm/src/mocks/MockUsdc.sol` | 18-decimal test USDC with open `mint` (tests and testnet) and an outflow counter |
| `contracts/evm/test/utils/UsdcVaultHarness.sol` | Test-only subclass with setup shortcuts |
| `contracts/evm/test/utils/VaultTestBase.sol` | Keys, deployment, signing helpers |
| `contracts/evm/test/mocks/*.sol` | Fee-on-transfer token, successor vaults, gas-burning submitter, re-entrant token |
| `contracts/evm/test/*.t.sol` | One file per area (named in each task) |
| `contracts/evm/test/invariant/{VaultHandler.sol,VaultInvariants.t.sol}` | Invariant suite with a Credits model |
| `contracts/evm/script/GenVectors.s.sol` | Writes `testvectors/eip712.json` |
| `contracts/evm/script/{Deploy.s.sol,Smoke.s.sol,deploy-testnet.sh,smoke-testnet.sh}` | Testnet deployment and smoke run |
| `contracts/evm/deploy/testnet-founders.json`, `deploy/testnet-deployment.json` | Public testnet founder triples; recorded deployment |
| `testvectors/eip712.json` | Shared EIP-712 vectors (generated, committed) |
| `tools/vectors/verify_eip712.py`, `tools/vectors/requirements.txt` | Independent vector checker |
| `docs/runbooks/amoy-testnet-vault.md` | Testnet deploy and smoke runbook |
| `.github/workflows/evm-vault.yml` | CI job |

All `forge` commands below run from `contracts/evm/` unless stated.

---

### Task 1: Foundry scaffold, message types and EIP-712 hashing

> **Status: done before D23** (commits 4e7bea8 on `feat/phase2`, written for BSC/USDT). Task 4b migrates this code to Polygon/USDC; the pinned values below are pre-D23 and are replaced in Task 4b.

**Files:**
- Create: `contracts/evm/foundry.toml`, `contracts/evm/remappings.txt`, `contracts/evm/.gitignore`
- Create: `contracts/evm/src/lib/VaultTypes.sol`
- Test: `contracts/evm/test/VaultHashes.t.sol`

**Interfaces:**
- Produces (file-level, `src/lib/VaultTypes.sol`):
  - `struct Claim { uint64 withdrawalId; uint8 kind; address to; uint256 amount; bytes32 creditsTo; address fallbackTo; }`
  - `struct SignerSet { uint64 nonce; address[] signers; bytes32[] nodeWallets; address[] evmWallets; address[] foundersToAdd; bool freezeFounders; }`
  - `struct FounderRemoval { uint64 nonce; address founder; }`, `struct FounderRemovalCancel { uint64 nonce; address founder; }`
  - `struct Whitelist { uint64 nonce; address[] whitelist; }`, `struct Cap { uint64 nonce; uint256 cap; uint256 dailyCap; }`
  - `struct Pause { uint64 nonce; uint64 deadline; }`, `struct Unpause { uint64 nonce; bool unfounded; }`, `struct Block { uint64 nonce; }`, `struct Migration { uint64 nonce; address target; }`
  - `struct GasParams { uint64 nonce; uint256 gasFee; uint256 gasPoolTarget; uint256 maxRefundPerTx; uint256 maxRefundGasPrice; uint256 maxRefundPerHour; }`
  - `struct MinDeposit { uint64 nonce; uint256 amount; }`
  - `struct Founder { address signer; bytes32 nodeWallet; address evmWallet; }`
  - `library VaultHashes`: constants `NAME = "CreditsUsdcVault"`, `VERSION = "1"`, `CLAIM_TYPEHASH`, `SIGNER_SET_TYPEHASH`, `FOUNDER_REMOVAL_TYPEHASH`, `FOUNDER_REMOVAL_CANCEL_TYPEHASH`, `WHITELIST_TYPEHASH`, `CAP_TYPEHASH`, `PAUSE_TYPEHASH`, `UNPAUSE_TYPEHASH`, `BLOCK_TYPEHASH`, `MIGRATION_TYPEHASH`, `GAS_PARAMS_TYPEHASH`, `MIN_DEPOSIT_TYPEHASH`; overloaded `function hash(X memory m) internal pure returns (bytes32)` for each message struct `X`; `function domainSeparator(uint256 chainId, address vault) internal pure returns (bytes32)`; `function digest(bytes32 domainSep, bytes32 structHash) internal pure returns (bytes32)`.

- [ ] **Step 1: Scaffold.** `forge init --no-git --no-commit contracts/evm` (then delete the sample `Counter` files), `forge install foundry-rs/forge-std@v1.9.4 OpenZeppelin/openzeppelin-contracts@v5.1.0 --no-commit` from `contracts/evm`. `foundry.toml`:

```toml
[profile.default]
src = "src"
test = "test"
script = "script"
out = "out"
libs = ["lib"]
solc = "0.8.28"
evm_version = "cancun"
via_ir = true
optimizer = true
optimizer_runs = 200
fs_permissions = [{ access = "read-write", path = "../../testvectors" }, { access = "read-write", path = "./deploy" }]
[profile.default.fuzz]
runs = 256
[profile.default.invariant]
runs = 64
depth = 64
fail_on_revert = false
[profile.ci.fuzz]
runs = 2000
[profile.ci.invariant]
runs = 256
depth = 128
```

`remappings.txt`: `@openzeppelin/contracts/=lib/openzeppelin-contracts/contracts/` and `forge-std/=lib/forge-std/src/`. `.gitignore`: `out/`, `cache/`, `broadcast/`, `.env`, `*.key`.

- [ ] **Step 2: Write the failing tests** in `test/VaultHashes.t.sol`. The expected constants were computed independently (pure-Python keccak, checked against `keccak256("")` and the well-known `EIP712Domain` type hash); if a test fails, fix the code, not the constant.

```solidity
function test_TypeHashes_matchSpecStrings() public pure {
    assertEq(VaultHashes.CLAIM_TYPEHASH, 0x0a12fd0df0f7ba9788bdea28c2f13c02ffbafeadbb7545499bdcff5b7e833061);
    assertEq(VaultHashes.SIGNER_SET_TYPEHASH, 0xce1fbff8b6bef35d0ce5a18da872613ccf2b0450259c2629eabd5ba269550232);
    assertEq(VaultHashes.FOUNDER_REMOVAL_TYPEHASH, 0x80fa336f4b5d0ec96cbbcadf464a1285e83bec917110dca6ea5151367529d710);
    assertEq(VaultHashes.FOUNDER_REMOVAL_CANCEL_TYPEHASH, 0x7f37a623330fdbf15c96b11cd885779ef57cd32f8f0e5c9e05f8ec28a0ee96d3);
    assertEq(VaultHashes.WHITELIST_TYPEHASH, 0x6778790e9189f641dcd8ef6006e0b25099a78dde5d7058bd917257f8a3b4b55e);
    assertEq(VaultHashes.CAP_TYPEHASH, 0xf1cb6231d8e091a65f1be69506851697faeaeb3c5bdb09c3c72b96af02a83586);
    assertEq(VaultHashes.PAUSE_TYPEHASH, 0x5385ed3c6011bac6888a1489bcdd8b12d8a6bcc446b148eaa3eeca51fc33adb1);
    assertEq(VaultHashes.UNPAUSE_TYPEHASH, 0x593749dcaa097bc9dc6abd8312e5b685ea1afaf03b9b486a230db61e7dee0d72);
    assertEq(VaultHashes.BLOCK_TYPEHASH, 0xc53595c21acd37c569a7ee0ae0ff9f4b71e38a091af364c89ec47ab992d63151);
    assertEq(VaultHashes.MIGRATION_TYPEHASH, 0xcff6d0a147f57383abc9c7390b95b3510af83e74203fae1fe18781a2a3211467);
    assertEq(VaultHashes.GAS_PARAMS_TYPEHASH, 0xc2c70d4ba8f5b26d1ed3ca331364a84f9f372f6a07ff1af61ff895c7f1f8af89);
    assertEq(VaultHashes.MIN_DEPOSIT_TYPEHASH, 0xcc60fe18c6f81420a11f351bb4b8e08d1bfac50d5c0697d9a8adf50e0f2c6255);
}
function test_DomainSeparator_chain97_fixedVault() public pure {
    assertEq(VaultHashes.domainSeparator(80002, address(uint160(0x5A017))),
        0x23d298475fe487b42da940b134af6ea551ff950a2439c4c1b729fa041f35762c);
}
// §16.1 step 9: Claim(id 0, kind 0, to 0x…0B0B, 199.95 USDC, 0, 0)
function test_HashClaim_kind0_matchesJavaEncoding() public pure {
    Claim memory c = Claim(0, 0, address(uint160(0xB0B)), 19995e16, bytes32(0), address(0));
    assertEq(VaultHashes.hash(c), 0x9d2d25350d121000089a4cfe860a3e7550885f2674c1bdcbb69fae272683e10b);
    assertEq(VaultHashes.digest(VaultHashes.domainSeparator(80002, address(uint160(0x5A017))), VaultHashes.hash(c)),
        0x1991295e08e1c1953a422381929dc71fc4d80aa6a4f53e8cc259f47daa0a3999);
}
// arrays hash as keccak256 of the concatenated 32-byte words (EIP-712); empty array = keccak256("")
function test_HashSignerSet_arrays() public pure {
    // nonce 1, signers [0xA1,0xA2], nodeWallets [1,2], evmWallets [0xB1,0xB2], foundersToAdd [], freeze false
    assertEq(VaultHashes.hash(_set()), 0xd2118a488ba05d9ba5a324d58c5563160d7251b02ca0c8cf7bc977a0fa497673);
}
function testFuzz_HashClaim_distinctFieldsDistinctHashes(Claim memory a, Claim memory b) public pure {
    vm.assume(keccak256(abi.encode(a)) != keccak256(abi.encode(b)));
    assertTrue(VaultHashes.hash(a) != VaultHashes.hash(b));
}
```

- [ ] **Step 3: Run** `forge test --match-path test/VaultHashes.t.sol -vv`. Expected: FAIL (compilation error, `VaultTypes.sol` missing).

- [ ] **Step 4: Implement `src/lib/VaultTypes.sol`.** Each type hash is `keccak256` of the exact type string from Global Constraints. Struct hashes use `keccak256(abi.encode(TYPEHASH, field1, …))`, with each array field replaced by `keccak256(abi.encodePacked(array))` (elements of `address[]`/`bytes32[]` are padded to 32 bytes by `encodePacked`) and `fallbackTo` encoded in the `fallback` position. `domainSeparator` = `keccak256(abi.encode(keccak256("EIP712Domain(string name,string version,uint256 chainId,address verifyingContract)"), keccak256(bytes(NAME)), keccak256(bytes(VERSION)), chainId, vault))`; `digest` = `keccak256(abi.encodePacked(hex"1901", domainSep, structHash))`.

- [ ] **Step 5: Run** `forge test --match-path test/VaultHashes.t.sol -vv`. Expected: PASS (5 tests).

- [ ] **Step 6: Commit**

```bash
git add contracts/evm .gitmodules
git commit -m "feat(vault): Foundry scaffold and EIP-712 message hashing"
```

---

### Task 2: Shared EIP-712 test vectors and independent checker

> **Status: done before D23** (commits 94e8dc0..393dc5d on `feat/phase2`, written for BSC/USDT). Task 4b migrates this code to Polygon/USDC; the pinned values below are pre-D23 and are replaced in Task 4b.

**Files:**
- Create: `contracts/evm/script/GenVectors.s.sol`
- Create: `testvectors/eip712.json` (generated), `testvectors/README.md` (schema; owners: `eip712.json` this plan, `bind.json` the Credits plan)
- Create: `tools/vectors/verify_eip712.py`, `tools/vectors/requirements.txt` (`eth-account==0.13.4`)
- Test: `contracts/evm/test/GenVectors.t.sol`

**Interfaces:**
- Consumes: `VaultHashes` (Task 1).
- Produces: `contract GenVectors is Script { function run() external; function build() public returns (string memory json); }`; constants `VECTOR_CHAIN_ID = 80002`, `VECTOR_VAULT = address(uint160(0x5A017))`, `function vectorKey(uint256 i) public pure returns (uint256)` = `uint256(keccak256(abi.encodePacked("credits-usdt-vault-vector-key-", vm.toString(i))))` for `i = 1..7` (test keys only, published on purpose). JSON format (all integers decimal strings, all bytes `0x` lowercase hex):

```json
{ "format": 1,
  "domain": { "name": "CreditsUsdcVault", "version": "1", "chainId": "80002",
              "verifyingContract": "0x000000000000000000000000000000000005a017", "separator": "0x…" },
  "keys": [ { "name": "K1", "privateKey": "0x…", "address": "0x…" } ],
  "vectors": [ { "name": "claim-kind0-16.1", "primaryType": "Claim", "typeString": "Claim(…)",
                 "typeHash": "0x…", "message": { "withdrawalId": "0", "kind": "0", "to": "0x…", "amount": "199950000000000000000",
                 "creditsTo": "0x00…", "fallback": "0x00…" },
                 "structHash": "0x…", "digest": "0x…",
                 "signatures": [ { "key": "K1", "signer": "0x…", "sig": "0x…(65 bytes)", "valid": true } ] } ] }
```

Vectors (names fixed): `claim-kind0-16.1` (Task 1 values), `claim-kind1` (creditsTo and fallback non-zero), `claim-max` (`withdrawalId = 2^64−1`, `amount = 1_000_000e6`), `signerset-3`, `signerset-founders-freeze` (non-empty `foundersToAdd`, `freezeFounders = true`), `signerset-empty-arrays` (hashing only), `founder-removal`, `founder-removal-cancel`, `whitelist-3`, `whitelist-empty`, `cap`, `pause`, `unpause-true`, `unpause-false`, `block`, `migration`, `gas-params`, `min-deposit`. Each vector is signed by K1, K2 and K3, listed sorted by signer address; `claim-kind0-16.1` also carries a fourth entry: the high-`s` twin of K1's signature (`s' = n − s`, `v` flipped) with `"valid": false`.

- [ ] **Step 1: Write the failing test** `test/GenVectors.t.sol`:

```solidity
function test_GenVectors_deterministic() public { assertEq(keccak256(bytes(gen.build())), keccak256(bytes(gen.build()))); }
function test_GenVectors_claimDigestMatchesTask1() public {
    string memory j = gen.build();
    assertEq(vm.parseJsonBytes32(j, ".vectors[0].digest"), 0x1991295e08e1c1953a422381929dc71fc4d80aa6a4f53e8cc259f47daa0a3999);
}
function test_GenVectors_signaturesRecoverAndAreLowS() public {
    // for every vector and every signature with valid=true: ECDSA.recover(digest, sig) == signer and s <= n/2;
    // for valid=false: ECDSA.tryRecover returns RecoverError.InvalidSignatureS
}
```

- [ ] **Step 2: Run** `forge test --match-path test/GenVectors.t.sol -vv`. Expected: FAIL (`GenVectors` missing).

- [ ] **Step 3: Implement `GenVectors`.** Build the JSON by `string.concat` (not `vm.serializeJson`, which may turn numeric strings into numbers) with `vm.toString` for addresses/bytes32 (lowercased with `vm.toLowercase`) and decimal integers; sign with `vm.sign(vectorKey(i), digest)` and pack `abi.encodePacked(r, s, v)`; `run()` writes `../../testvectors/eip712.json` with `vm.writeFile`.

- [ ] **Step 4: Run** `forge test --match-path test/GenVectors.t.sol -vv`. Expected: PASS. Then `forge script script/GenVectors.s.sol` and check `testvectors/eip712.json` exists with 17 vectors.

- [ ] **Step 5: Implement `tools/vectors/verify_eip712.py <path>`.** For each vector: parse field names and types from `typeString`; build the full typed-data dict (domain from the file, `EIP712Domain` with the fields present in `domain`: four for the vault, three without `verifyingContract` for `bind.json`; values converted: `uint*` → `int`, `bytes32` → `bytes`, `bool` from `"true"`/`"false"`); `signable = encode_typed_data(full_message=…)`; assert `keccak(b"\x19\x01" + signable.header + signable.body) == digest`; assert `typeHash` and `structHash` with `hash_type`/`hash_struct` from `eth_account._utils.encode_typed_data.encoding_and_hashing` (private module, hence the exact pin 0.13.4); for `valid=true` assert `Account._recover_hash(digest, signature=sig) == signer` and `s ≤ n/2`; for `valid=false` assert `s > n/2`. Exit 1 with the vector name on the first mismatch; print `OK <count> vectors` otherwise.

- [ ] **Step 6: Run** `python3 -m venv /tmp/vv && /tmp/vv/bin/pip install -r tools/vectors/requirements.txt && /tmp/vv/bin/python -I tools/vectors/verify_eip712.py testvectors/eip712.json` (use the scratchpad instead of `/tmp` when run by an agent). Expected: `OK 17 vectors`.

- [ ] **Step 7: Commit**

```bash
git add contracts/evm/script/GenVectors.s.sol contracts/evm/test/GenVectors.t.sol testvectors/eip712.json testvectors/README.md tools/vectors
git commit -m "feat(vault): shared EIP-712 test vectors with independent checker"
```

---

### Task 3: Vault constructor, views and `deposit` with gas fee

> **Status: done before D23** (commits ee03234 on `feat/phase2`, written for BSC/USDT). Task 4b migrates this code to Polygon/USDC; the pinned values below are pre-D23 and are replaced in Task 4b.

**Files:**
- Create: `contracts/evm/src/interfaces/IUsdcVault.sol`, `contracts/evm/src/UsdcVault.sol`, `contracts/evm/src/mocks/MockUsdc.sol`
- Create: `contracts/evm/test/utils/UsdcVaultHarness.sol`, `contracts/evm/test/utils/VaultTestBase.sol`, `contracts/evm/test/mocks/FeeOnTransferToken.sol`
- Test: `contracts/evm/test/Deposit.t.sol`, `contracts/evm/test/Constructor.t.sol`

**Interfaces:**
- Consumes: Task 1 types.
- Produces:
  - `contract UsdcVault is IUsdcVault, EIP712, ReentrancyGuard` with `constructor(IERC20 usdt_, Founder[] memory founders_, uint256 cap_, uint256 dailyCap_, bytes32 creditsContract_)`.
  - Views: `usdc() → IERC20`, `creditsContract() → bytes32`, `signers() → address[]`, `signerCount() → uint256`, `isSigner(address) → bool`, `signerNonce() → uint64`, `nodeWalletOf(address) → bytes32`, `signerOf(bytes32) → address`, `evmWalletOf(bytes32) → address`, `removedAt(bytes32) → uint64`, `threshold() → uint256`, `unpauseThreshold() → uint256`, `founders() → address[]`, `isFounder(address) → bool`, `foundersFrozen() → bool`, `foundersInSet() → uint256`, `foundersBelowTwoSince() → uint64`, `whitelist() → address[]`, `isWhitelisted(address) → bool`, `nextDepositId() → uint64`, `userUsdc() → uint256`, `cap() → uint256`, `dailyCap() → uint256`, `effectiveCap() → uint256`, `gasPool() → uint256`, `gasFee()`, `gasPoolTarget()`, `maxRefundPerTx()`, `maxRefundGasPrice()`, `maxRefundPerHour()` (all `uint256`), `currentGasFee() → uint256`, `domainSeparator() → bytes32`, `hashTypedData(bytes32 structHash) → bytes32`, plus the public constants of Global Constraints.
  - `function deposit(uint256 amount, bytes32 creditsTo, uint64 maxCsPrice) external payable nonReentrant returns (uint64 id)`.
  - `IUsdcVault` event `Deposit(uint64 indexed id, address indexed from, uint256 amount, bytes32 creditsTo, uint64 maxCsPrice)`; errors `BadFounders()`, `BadCapValues()`, `GasFeeOutOfRange()`, `DepositsClosed()`, `TooFewSigners()`, `BadAmount()`, `BelowMinDeposit()`, `ZeroCreditsTo()`, `CapExceeded()`, `TransferMismatch()`.
  - `MockUsdc is ERC20("Test USDC", "tUSDC")`, 6 decimals (override `decimals()`), `function mint(address to, uint256 amount) external`, `mapping(address => uint256) public outflowOf` incremented on every transfer whose `from` is the key.
  - `UsdcVaultHarness is UsdcVault`: `h_setGasPool(uint256 v)` (also requires `address(this).balance ≥ v`; tests `vm.deal` first), `h_setCaps(uint256 cap_, uint256 dailyCap_)`, `h_setPaused(bool)`, `h_setWithdrawOnly()`. Used only for setup, never to assert rules.
  - `VaultTestBase is Test`: `usdc`, `vault` (harness), `uint256 constant USDC = 1e6`; `pkOf(uint256 r)` / `keyOf(uint256 r)` for relayers R1..R8 (`pk = uint256(keccak256(abi.encode("relayer", r)))`), `altPkOf(r)`/`altKeyOf(r)` for rotated keys, `nodeWalletOfR(r) = bytes32(0xC0DE00 + r)`, `evmWalletOfR(r) = makeAddr(string.concat("evmWallet-R", vm.toString(r)))`; `_r(uint256…)` returns `uint256[]` (1-based relayer numbers, overloads for 1–8 args); `_deploy(uint256 nFounders, uint256 cap_, uint256 dailyCap_)` deploys with founders R1..Rn (triples sorted by key address); `_deposit(address user, uint256 amount) returns (uint64)` (mints, approves, sends `currentGasFee()`); `_sigs(bytes32 structHash, uint256[] memory rs) returns (bytes[] memory)` signing `vault.hashTypedData(structHash)` sorted by signer address.

- [ ] **Step 1: Write the failing tests.**

```solidity
// Constructor.t.sol
function test_Constructor_setsFoundersSignersWhitelist() public {
    _deploy(3, 10_000 * USDC, 2_000 * USDC);
    assertEq(vault.signerCount(), 3); assertEq(vault.foundersInSet(), 3);
    for (uint256 r = 1; r <= 3; r++) {
        assertTrue(vault.isSigner(keyOf(r)) && vault.isFounder(keyOf(r)) && vault.isWhitelisted(keyOf(r)));
        assertEq(vault.nodeWalletOf(keyOf(r)), nodeWalletOfR(r)); assertEq(vault.signerOf(nodeWalletOfR(r)), keyOf(r));
        assertEq(vault.evmWalletOf(nodeWalletOfR(r)), evmWalletOfR(r));
    }
    assertEq(vault.signerNonce(), 0); assertFalse(vault.foundersFrozen()); assertEq(vault.gasFee(), 0.01 ether);
}
function test_Constructor_revertsOnBadFounders() public { /* 2 founders; 65; unsorted; duplicate key; zero nodeWallet; duplicate nodeWallet; zero evmWallet → BadFounders */ }
function test_Constructor_revertsOnBadCaps() public { /* cap 20_000e6+1 (founder rule); dailyCap > cap/5 → BadCapValues */ }
function test_Constructor_domainSeparatorMatchesLibrary() public {
    assertEq(vault.domainSeparator(), VaultHashes.domainSeparator(block.chainid, address(vault)));
}
function test_Constructor_thresholdsForThreeFounders() public { _deploy(3, 10_000 * USDC, 2_000 * USDC); assertEq(vault.threshold(), 2); assertEq(vault.unpauseThreshold(), 2); }

// Deposit.t.sol  (§16.1 steps 2 and 6)
function test_Deposit_16_1_aliceAndCarol() public {
    _deploy(3, 10_000 * USDC, 2_000 * USDC);
    vm.expectEmit(); emit IUsdcVault.Deposit(0, alice, 100 * USDC, aliceCredits, 3_000_000);
    uint64 id0 = _depositWith(alice, 100 * USDC, aliceCredits, 3_000_000, 0.01 ether);
    uint64 id1 = _depositWith(carol, 500 * USDC, carolCredits, 0, 0.01 ether);
    assertEq(id0, 0); assertEq(id1, 1); assertEq(vault.nextDepositId(), 2);
    assertEq(vault.userUsdc(), 600 * USDC); assertEq(usdc.balanceOf(address(vault)), 600 * USDC);
    assertEq(vault.gasPool(), 0.02 ether); assertEq(address(vault).balance, 0.02 ether);
}
function test_Deposit_gasFeeMustEqualFeeBelowTarget() public { /* value 0, 1e14-1, 1e14+1 → GasFeeOutOfRange; 1e14 ok */ }
function test_Deposit_gasFeeOptionalAtTarget() public {
    vm.deal(address(vault), 50 ether); vault.h_setGasPool(50 ether);
    assertEq(vault.currentGasFee(), 0);
    /* values 0, 5e13, 1e14 accepted and added to gasPool; 1e14+1 → GasFeeOutOfRange */
}
function test_Deposit_revertsBadAmounts() public { /* amount 0 → BadAmount; 5e6-1 → BelowMinDeposit; 5e6 ok; creditsTo 0 → ZeroCreditsTo */ }
function test_Deposit_revertsAboveCap() public { /* 10_000e6 ok; then 5e6 → CapExceeded */ }
function test_Deposit_revertsWhenPausedOrWithdrawOnly() public { /* h_setPaused(true) → DepositsClosed; h_setWithdrawOnly() → DepositsClosed */ }
function test_Deposit_feeOnTransferTokenReverts() public { /* vault over FeeOnTransferToken (1% fee) → TransferMismatch */ }
function test_PlainBnbTransferRejected() public { (bool ok,) = address(vault).call{value: 1}(""); assertFalse(ok); }
```

- [ ] **Step 2: Run** `forge test --match-path 'test/{Constructor,Deposit}.t.sol' -vv`. Expected: FAIL (missing contracts).

- [ ] **Step 3: Implement** `IUsdcVault.sol` (events, errors and enums listed in this and later tasks are all declared here as they are introduced), `MockUsdc`, `FeeOnTransferToken`, the constructor, views and `deposit` in `UsdcVault.sol`. `EIP712(VaultHashes.NAME, VaultHashes.VERSION)`; `domainSeparator()` returns `_domainSeparatorV4()`, `hashTypedData` returns `_hashTypedDataV4`. `deposit` order: `_applyPending()` (empty stub for now, filled in Task 9), fee range, `gasPool += msg.value`, state checks (`DepositsClosed` if `paused` or `withdrawOnly`; `TooFewSigners` if `n < 3`), amount checks, `userUsdc + amount ≤ effectiveCap()`, effects (`id = nextDepositId++`, `userUsdc += amount`), then `safeTransferFrom` with a balance-delta check (`TransferMismatch` unless delta == amount), emit.

- [ ] **Step 4: Run** the same command. Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add contracts/evm
git commit -m "feat(vault): constructor, founders, views and deposit with gas fee"
```

---

### Task 4: Signature verification and signer-set updates

> **Status: done before D23** (commits bf7936b..1608170 on `feat/phase2`, written for BSC/USDT). Task 4b migrates this code to Polygon/USDC; the pinned values below are pre-D23 and are replaced in Task 4b.

**Files:**
- Modify: `contracts/evm/src/UsdcVault.sol`, `contracts/evm/src/interfaces/IUsdcVault.sol`, `contracts/evm/test/utils/VaultTestBase.sol`
- Test: `contracts/evm/test/Signers.t.sol`, `contracts/evm/test/SigFuzz.t.sol`

**Interfaces:**
- Consumes: Task 3 base and views.
- Produces:
  - `function _verifySigs(bytes32 structHash, bytes[] calldata sigs, uint256 required) internal view returns (uint256 whitelisted, uint256 founderSigs)`: every signature must be 65 bytes, `ECDSA.tryRecover` without error (rejects high-`s` and bad `v`), recovered address strictly greater than the previous one, `isSigner`; `sigs.length ≥ required` and `≤ n`; returns how many signers are whitelisted and how many are founders. Errors `BadSignature(uint256 index)`, `SignaturesNotSorted(uint256 index)`, `NotSigner(address signer)`, `NotEnoughSignatures(uint256 have, uint256 need)`.
  - `function updateSigners(SignerSet calldata s, bytes[] calldata sigs) external nonReentrant` with errors `BadNonce()`, `BadSignerSet()`, `KeyBoundElsewhere(address key)`, `FoundersFrozen()`, `FounderNotInSet(address)`; event `SignersUpdated(uint64 indexed nonce, address[] signers)`.
  - `function _updateFoundersBelowTwo() internal` (sets `foundersBelowTwoSince = now` when `foundersInSet() < 2` and it was 0; resets to 0 when ≥ 2).
  - Test base: `_setSigners(uint256[] memory rs, uint256[] memory by, uint256[] memory foundersToAdd, bool freeze)` building a sorted `SignerSet` with `signerNonce + 1`; `_setSignersKeys(...)` variant taking explicit `(pk, r)` pairs for rotations; `_setupSeven()` = deploy 3 founders (cap 10,000, daily 2,000) then `_setSigners(_r(1..7), _r(1,2), none, false)`.

- [ ] **Step 1: Write the failing tests** (`Signers.t.sol`):

```solidity
function test_Threshold_tableByN() public {
    // n → (threshold, unpauseThreshold): 3→(2,2) 4→(3,3) 5→(3,4) 6→(4,4) 7→(4,5) 12→(7,8) 13→(7,9) 64→(7,43)
}
function test_UpdateSigners_rotatesKey_16_1_step11() public {
    // N=3; R2 rotates to altKeyOf(2), signed by R1,R2,R3
    assertEq(vault.signerNonce(), 1); assertFalse(vault.isSigner(keyOf(2))); assertTrue(vault.isSigner(altKeyOf(2)));
    assertEq(vault.signerOf(nodeWalletOfR(2)), altKeyOf(2)); assertEq(vault.nodeWalletOf(altKeyOf(2)), nodeWalletOfR(2));
    assertEq(vault.removedAt(nodeWalletOfR(2)), 0); // node wallet still has a key
}
function test_UpdateSigners_removedAtSetAndCleared() public {
    // _setupSeven; remove R7 → removedAt(nw7) == now, signerOf(nw7) == 0, evmWalletOf(nw7) == 0;
    // warp 1 day; re-add R7 → removedAt(nw7) == 0
}
function test_UpdateSigners_keyCannotMoveToAnotherNodeWallet() public { /* keyOf(4) once bound to nw4, later set with keyOf(4)↔nw9 → KeyBoundElsewhere */ }
function test_UpdateSigners_revertsBadSets() public {
    // wrong nonce (0, 2) → BadNonce; empty, 65 signers, unsorted, duplicate signer, length mismatch,
    // zero nodeWallet, duplicate nodeWallet, zero evmWallet → BadSignerSet
}
function test_UpdateSigners_foundersToAdd() public {
    // add R4 as founder while not frozen → isFounder(keyOf(4)); foundersToAdd not in new set → FounderNotInSet;
    // freezeFounders=true → foundersFrozen; next set with foundersToAdd → FoundersFrozen;
    // next set with freezeFounders=true and foundersToAdd=[] → applies (no-op freeze)
}
function test_UpdateSigners_foundersBelowTwoSince() public {
    // _setupSeven; set without R2,R3 → foundersInSet()==1, foundersBelowTwoSince()==now; re-add R2 → 0
}
function test_Deposit_revertsWithFewerThan3Signers() public { /* N=3 → set {R1,R2} → deposit TooFewSigners */ }
function test_Verify_rejectsBadSignatureSets() public {
    // with updateSigners as the entry point: below threshold → NotEnoughSignatures(1,2);
    // non-signer → NotSigner; unsorted → SignaturesNotSorted(1); duplicate → SignaturesNotSorted(1);
    // high-s twin → BadSignature(0); 64-byte sig → BadSignature(0); signature over another chainId's digest → NotSigner (recovers a random address)
}
```

`SigFuzz.t.sol`:

```solidity
function testFuzz_Verify_acceptsAnySortedSubsetAtThreshold(uint256 mask) public { /* N=7, any subset of ≥4 signers sorted → applies */ }
function testFuzz_Verify_rejectsShuffled(uint256 seed) public { /* ≥4 valid sigs in a non-ascending order → SignaturesNotSorted */ }
function testFuzz_Verify_rejectsHighS(uint256 which) public { /* flip one sig to its high-s twin → BadSignature(which) */ }
```

- [ ] **Step 2: Run** `forge test --match-path 'test/{Signers,SigFuzz}.t.sol' -vv`. Expected: FAIL.

- [ ] **Step 3: Implement** `_verifySigs`, `updateSigners` and `_updateFoundersBelowTwo` (also called at the end of the constructor). `updateSigners`: verify with `threshold()` of the current set over `VaultHashes.hash(s)`; validate the new set; for each old signer whose node wallet is not in the new set: `isSigner = false`, `signerOf[nw] = 0`, `evmWalletOf[nw] = 0`, `removedAt[nw] = now`; for each new entry: bind/verify `nodeWalletOf[key]`, `signerOf[nw] = key`, `evmWalletOf[nw] = wallet`, `removedAt[nw] = 0`, `isSigner = true`; replace `signers`; process `foundersToAdd` and `freezeFounders`; `signerNonce = s.nonce`; `_updateFoundersBelowTwo()`.

- [ ] **Step 4: Run** the same command. Expected: PASS.

- [ ] **Step 5: Commit** `git commit -m "feat(vault): signature verification and signer-set updates"` (add the touched files).

---

### Task 4b: Migrate the implemented code to Polygon/USDC (D23)

Tasks 1–4 were implemented for BSC + USDT (18 decimals, multiples of 10¹⁰, domain `CreditsUsdtVault`, chainId 97, `bscWallets`). Spec revision 7 (D23) moves the bridge to Polygon PoS + native USDC. This task changes the existing code and tests only; it adds no new behaviour.

**Files:**
- Move: `contracts/bsc/` → `contracts/evm/` (`git mv`, whole directory; keep `lib/` gitignored and reinstall if needed with the command in `contracts/evm/README.md`)
- Rename: `src/UsdtVault.sol` → `src/UsdcVault.sol`, `src/interfaces/IUsdtVault.sol` → `src/interfaces/IUsdcVault.sol`, `src/mocks/MockUsdt.sol` → `src/mocks/MockUsdc.sol`, `test/utils/UsdtVaultHarness.sol` → `test/utils/UsdcVaultHarness.sol`
- Modify: `src/lib/VaultTypes.sol`, all of the above, `test/utils/VaultTestBase.sol`, `test/VaultHashes.t.sol`, `test/GenVectors.t.sol`, `test/Constructor.t.sol`, `test/Deposit.t.sol`, `test/Signers.t.sol`, `test/SigFuzz.t.sol`, `script/GenVectors.s.sol`, `contracts/evm/README.md`
- Regenerate: `testvectors/eip712.json`; Modify: `testvectors/README.md`, `tools/vectors/verify_eip712.py` only if a name changes

**Interfaces:**
- Consumes: Tasks 1–4 code (commits 4e7bea8..1608170).
- Produces, for Tasks 5–15 and the other two plans: contract `UsdcVault` / interface `IUsdcVault`; `MockUsdc` (6 decimals); `VaultTestBase.USDC = 1e6`; type string `SignerSet(uint64 nonce,address[] signers,bytes32[] nodeWallets,address[] evmWallets,address[] foundersToAdd,bool freezeFounders)`; struct field `evmWallets`; mapping `evmWalletOf`; EIP-712 domain name `"CreditsUsdcVault"`, version `"1"`; vectors on chainId 80002.

- [ ] **Step 1: Move and rename** with `git mv` (paths above); rename identifiers: `UsdtVault`→`UsdcVault`, `IUsdtVault`→`IUsdcVault`, `MockUsdt`→`MockUsdc`, `UsdtVaultHarness`→`UsdcVaultHarness`, `usdt`→`usdc` (state variable and constructor parameter), `userUsdt`→`userUsdc`, `bscWallets`→`evmWallets`, `bscWalletOf`→`evmWalletOf`, `bscWallet`→`evmWallet` (comments and test helpers too). `VaultHashes.NAME = "CreditsUsdcVault"`.
- [ ] **Step 2: Units.** Constants: `MAX_CAP = 1_000_000e6`, `FOUNDER_CAP = 20_000e6`, `DELAY_THRESHOLD = 1_000e6`, `MIN_DEPOSIT_INITIAL = 5e6`, `MIN_DEPOSIT_FLOOR = 1e6`, `MIN_DEPOSIT_CEIL = 1_000e6`. Remove every multiple-of-10¹⁰ check (deposit `amount % 1e10`, constructor/caps checks) and the errors used only by them; `deposit` keeps `amount > 0` (`BadAmount` for 0), `≥ minDeposit`, cap. `MockUsdc` overrides `decimals()` to return 6. Test base `USDC = 1e6`; every `e18` USDC literal in tests becomes `e6`; tests that asserted multiple-of-10¹⁰ reverts are deleted or changed to the `amount == 0` case.
- [ ] **Step 3: Gas pool in POL.** Initial values `gasFee = 0.01 ether`, `gasPoolTarget = 50 ether`, `maxRefundPerTx = 0.5 ether`, `maxRefundGasPrice = 500 gwei`, `maxRefundPerHour = 2.5 ether`; hard-cap constants `MAX_GAS_FEE = 0.1 ether`, `MAX_GAS_POOL_TARGET = 500 ether`, `MAX_REFUND_PER_TX = 5 ether`, `MAX_REFUND_GAS_PRICE = 5_000 gwei`, `MAX_REFUND_PER_HOUR = 25 ether`. Update Deposit tests: fee `0.01 ether`, pool after two deposits `0.02 ether`, target `50 ether`.
- [ ] **Step 4: Chain id and vectors.** `GenVectors.s.sol`: `VECTOR_CHAIN_ID = 80002`; Claim amounts in 6-decimal units (`claim-kind0-16.1` amount `199_950_000`, `claim-max` amount `1_000_000e6`, `cap` vector `cap = 10_000e6, dailyCap = 2_000e6`, `min-deposit` amount `5e6`, `gas-params` with the Step 3 values). Run `forge script script/GenVectors.s.sol` to rewrite `testvectors/eip712.json`, then `python3 -I tools/vectors/verify_eip712.py testvectors/eip712.json` → `OK 18 vectors`.
- [ ] **Step 5: Re-pin Task 1 hashes.** Recompute with eth-account (independent of the Solidity code) the changed values: `SIGNER_SET_TYPEHASH` (type string with `evmWallets`), the domain separator for chainId 80002 and vault `0x5A017` with name `CreditsUsdcVault`, the §16.1 step 9 Claim hash and digest (amount `199_950_000`), and the SignerSet hash; update `test/VaultHashes.t.sol` (rename `test_DomainSeparator_chain97_fixedVault` → `test_DomainSeparator_amoy_fixedVault`). Other type hashes are unchanged.
- [ ] **Step 6: Run** `cd contracts/evm && nice forge test` → all tests pass, output pristine; `forge build --sizes` → `UsdcVault` under 24,576 bytes; `grep -rn "Usdt\|usdt\|bsc\|1e10\|e18" src test script` → only `ether`-denominated POL values remain (no USDC amount in e18, no `bsc`).
- [ ] **Step 7: Commit**

```bash
git add -A contracts/evm testvectors/eip712.json   # the git mv already staged the moves; review `git status` first
git commit -m "refactor(vault): move to Polygon PoS and native USDC (D23)"
```
(Here `-A` is limited to the two paths named; never stage outside them.)

### Task 5: Founder removal and whitelist

**Files:**
- Modify: `contracts/evm/src/UsdcVault.sol`, `contracts/evm/src/interfaces/IUsdcVault.sol`
- Test: `contracts/evm/test/Founders.t.sol`, `contracts/evm/test/Whitelist.t.sol`

**Interfaces:**
- Consumes: `_verifySigs`, `_updateFoundersBelowTwo` (Task 4).
- Produces:
  - `enum MsgKind { FounderRemoval, Whitelist, Cap, Unpause, Block, Migration, GasParams, MinDeposit }`; `function nonces(MsgKind kind) external view returns (uint64)`; `function _useNonce(MsgKind kind, uint64 nonce) internal` (reverts `BadNonce`).
  - `function requestFounderRemoval(FounderRemoval calldata r, bytes[] calldata sigs) external nonReentrant` — one signature recovering to `r.founder` → immediate; else `threshold()` signatures → `pendingFounderRemoval(founder) = now + 30 days`.
  - `function cancelFounderRemoval(FounderRemovalCancel calldata c, bytes[] calldata sigs) external nonReentrant` — founder signatures ≥ `foundersInSet()/2 + 1`.
  - `function finalizeFounderRemoval(address founder) external` — anyone, after maturity.
  - `function pendingFounderRemoval(address founder) external view returns (uint64 effectiveAt)`.
  - `function setWhitelist(Whitelist calldata w, bytes[] calldata sigs) external nonReentrant` — normal mode: founder signatures ≥ `foundersInSet()/2 + 1`, immediate; fallback mode (`foundersBelowTwoSince ≠ 0 && now ≥ foundersBelowTwoSince + 30 days`): `n/2 + 1` signatures, pending for 7 days. `pendingWhitelist() → (address[] list, uint64 effectiveAt)`.
  - Events `FounderRemovalRequested(address indexed founder, uint64 effectiveAt)`, `FounderRemovalCancelled(address indexed founder)`, `FounderRemoved(address indexed founder)`, `WhitelistSet(uint64 indexed nonce, uint64 effectiveAt)`; errors `NotFounder(address)`, `RemovalNotPending()`, `RemovalNotMature()`, `BadWhitelist()`.

- [ ] **Step 1: Write the failing tests.**

```solidity
// Founders.t.sol
function test_FounderRemoval_selfSignedIsImmediate() public { /* R3 signs alone → !isFounder(keyOf(3)), foundersInSet()==2, still signer */ }
function test_FounderRemoval_thresholdTakes30Days() public {
    // _setupSeven; R4..R7 sign removal of R1 → pending = now+30d; finalize at +30d-1 → RemovalNotMature; at +30d → removed
}
function test_FounderRemoval_cancelledByFounderMajority() public { /* R2,R3 sign cancel → pending 0; finalize → RemovalNotPending */ }
function test_FounderRemoval_cancelNeedsFounderSigs() public { /* R4,R5,R6,R7 sign cancel → NotEnoughSignatures (0 founder sigs of 2) */ }
function test_FounderRemoval_nonFounderReverts() public { /* removal of keyOf(4) → NotFounder */ }
function test_FounderRemoval_selfAndThresholdShareNonce() public { /* nonces(FounderRemoval) increments for request and cancel */ }
// Whitelist.t.sol
function test_Whitelist_normalModeFounderMajority() public {
    // _setupSeven; R1,R2 sign whitelist [R1,R2,R4] → immediate; isWhitelisted(keyOf(4)); !isWhitelisted(keyOf(3))
}
function test_Whitelist_nonFounderSigsDoNotCount() public { /* R1,R4,R5,R6 → NotEnoughSignatures (1 founder of 2) */ }
function test_Whitelist_fallbackAfter30DaysBelowTwoFounders() public {
    // _setupSeven; set without R2,R3 (foundersBelowTwoSince = t); at t+30d-1 a 4-of-5 signature is still normal mode
    // (founder majority = 1 sig of R1 works); at t+30d R4..R6 (3 = 5/2+1) sign → pending; applied at +7d by pokePending()
}
function test_Whitelist_revertsUnsortedOrTooLong() public { /* unsorted, duplicate, 65 entries, zero address → BadWhitelist */ }
```

- [ ] **Step 2: Run** `forge test --match-path 'test/{Founders,Whitelist}.t.sol' -vv`. Expected: FAIL.

- [ ] **Step 3: Implement** the methods above. Founder removal removes from `founders`/`isFounder` (swap-and-pop), clears any pending removal, calls `_updateFoundersBelowTwo()`. Add `function pokePending() external` and extend `_applyPending()` to apply a matured pending whitelist.

- [ ] **Step 4: Run** the same command. Expected: PASS.

- [ ] **Step 5: Commit** `git commit -m "feat(vault): founder removal and whitelist modes"`.

---

### Task 6: `claim` (kind 0): rolling windows, daily cap, 24 h delay, whitelist majority

**Files:**
- Create: `contracts/evm/src/lib/HourlyWindow.sol`
- Modify: `contracts/evm/src/UsdcVault.sol`, `contracts/evm/src/interfaces/IUsdcVault.sol`
- Test: `contracts/evm/test/HourlyWindow.t.sol`, `contracts/evm/test/Claim.t.sol`, `contracts/evm/test/Vectors.t.sol`

**Interfaces:**
- Consumes: `_verifySigs` (Task 4), whitelist (Task 5).
- Produces:
  - `library HourlyWindow { struct Bucket { uint64 hour; uint192 amount; } struct Window { Bucket[24] b; } function total(Window storage w, uint256 nowTs) internal view returns (uint256); function add(Window storage w, uint256 nowTs, uint256 amount) internal; }`.
  - `struct QueuedClaim { uint64 withdrawalId; uint8 kind; bool delayed; bool paid; uint64 unlockTime; uint64 firstSeen; address to; address fallbackTo; uint256 amount; bytes32 creditsTo; }` and `enum ClaimOutcome { Paid, Queued }` in `IUsdcVault`.
  - `function claim(Claim calldata c, bytes[] calldata sigs) external nonReentrant returns (ClaimOutcome)`.
  - Views `claimed(uint64 id) → bool`, `windowTotal() → uint256`, `undelayedWindowTotal() → uint256`, `queueHead() → uint256`, `queueTail() → uint256`, `queued(uint256 index) → QueuedClaim`.
  - Internal `_pay(QueuedClaim memory q) internal` (kind 0 here: `userUsdc -= amount`, `window.add`, `safeTransfer(to, amount)`; extended for kind 1 in Task 11), `_enqueue(Claim calldata c, bool delayed) internal`, `_reservedHead() internal view returns (uint256)` (amount of the first unpaid entry with `unlockTime ≤ now` among the first `RESERVE_SCAN = 16` from `head`, else 0).
  - Events `Claimed(uint64 indexed withdrawalId, uint8 kind, address indexed to, uint256 amount)`, `ClaimQueued(uint64 indexed withdrawalId, uint256 index, uint64 unlockTime, bool delayed)`; errors `AlreadyClaimed()`, `BadClaim()`.

Not-paused rule (§6.3, Decisions 11–14): validate; `!claimed`; `(wl, ) = _verifySigs(hash, sigs, threshold())`; `W` = whitelisted members of the signer set; `wlMajority = W > 0 && wl ≥ W/2 + 1`; `delayed = !wlMajority && undelayed + amount > DELAY_THRESHOLD`; mark `claimed`; if `delayed` enqueue with `unlockTime = now + 24 h`; else add to `undelayedWindow` when `!wlMajority`, then pay if `window + amount + _reservedHead() ≤ dailyCap`, otherwise enqueue with `unlockTime = now`.

- [ ] **Step 1: Write the failing tests.**

```solidity
// HourlyWindow.t.sol (t0 = 100 hours exactly)
function test_Window_countsLast24Hours() public { /* add 5 at t0; total(t0+24h-1)==5; total(t0+24h)==0 */ }
function test_Window_sumsSeveralHours() public { /* add 1 at t0, 2 at t0+1h, 3 at t0+23h → total(t0+23h)==6; total(t0+24h)==5 */ }
function test_Window_bucketReusedAfterADay() public { /* add 7 at t0; add 1 at t0+24h → total == 1 */ }

// Claim.t.sol
function test_Claim_16_1_step10_bobPaidAtOnce() public {
    // N=3, deposits 100 and 500; Claim(0,0,bob,199.95e6,0,0) signed by R1,R3
    assertEq(uint8(vault.claim(c, _sigs(VaultHashes.hash(c), _r(1,3)))), uint8(IUsdcVault.ClaimOutcome.Paid));
    assertEq(usdc.balanceOf(bob), 19995e16); assertEq(vault.userUsdc(), 40005e16); assertTrue(vault.claimed(0));
}
function test_Claim_revertsReplay() public { /* same claim again → AlreadyClaimed */ }
function test_Claim_revertsBelowThreshold() public { /* one signature → NotEnoughSignatures(1,2) */ }
function test_Claim_revertsBadFields() public {
    // amount 0, to 0, kind 2, kind 0 with creditsTo≠0, kind 0 with fallbackTo≠0 → BadClaim
}
function test_Claim_revertsWithSignatureOfRotatedOutKey() public {
    // sigs by R1,R2 collected; R2 rotates to altKeyOf(2); claim → NotSigner(keyOf(2)); claimed(id) stays false;
    // re-signed by R1 and altKeyOf(2) → Paid
}
function test_Claim_16_2_B2_whitelistMajorityPaidAtOnce() public {
    // _setupSeven, deposit 1,500; Claim 1,199.95 signed by R1,R2,R4,R6 → Paid; undelayedWindowTotal()==0; windowTotal()==1,199.95
}
function test_Claim_16_2_B3_withoutWhitelistQueued24h() public {
    // same claim signed by R4,R5,R6,R7 → Queued; queued(0).unlockTime == now+24h; queued(0).delayed; claimed(id)
}
function test_Claim_undelayedWindowIsCumulative() public {
    // _setupSeven, non-WL sigs: 600 → Paid; 400 → Paid (exactly 1,000); 1 unit more → Queued delayed; after 24h a new 600 → Paid
}
function test_Claim_W0CountsAsFewer() public { /* whitelist set to [] ; 1,000e6+1 by any 4 → Queued delayed */ }
function test_Claim_dailyCapQueuesInsteadOfReverting() public {
    // WL sigs: 1,500 Paid; 600 → Queued, delayed=false, unlockTime==now; windowTotal()==1,500
}
function test_Claim_directClaimCannotStarveOldestUnlocked() public {
    // WL: 1,500 Paid; 1,500 Queued (cap); warp 1h; 400 WL → 1,500+400+1,500 > 2,000 → Queued behind
}
// Vectors.t.sol
function test_Vectors_claimVectorAcceptedByVault() public {
    // vm.chainId(80002); deployCodeTo("UsdcVault.sol:UsdcVault", abi.encode(usdc, founders K1..K3, 10_000e6, 2_000e6, 0), VECTOR_VAULT);
    // vault.domainSeparator() == domain.separator from testvectors/eip712.json;
    // deposit 200 USDC; claim with the JSON message and the K1,K2 signatures → Paid to 0x…0B0B
}
function test_Vectors_highSVectorRejectedByVault() public { /* K1 high-s twin + K2 → BadSignature(…) */ }
```

- [ ] **Step 2: Run** `forge test --match-path 'test/{HourlyWindow,Claim,Vectors}.t.sol' -vv`. Expected: FAIL.

- [ ] **Step 3: Implement** `HourlyWindow` (index `hour % 24`; `add` resets a bucket whose `hour` differs; `total` sums buckets with `hour + 24 > nowHour`) and `claim` per the rule above. The paused branches come in Task 8 (for now `claim` reverts with `VaultPaused()` if `paused`).

- [ ] **Step 4: Run** the same command. Expected: PASS.

- [ ] **Step 5: Commit** `git commit -m "feat(vault): claims with daily cap, 24h delay and whitelist majority"`.

---

### Task 7: Queue execution (`executeQueued`)

**Files:**
- Modify: `contracts/evm/src/UsdcVault.sol`
- Test: `contracts/evm/test/Queue.t.sol`

**Interfaces:**
- Consumes: queue storage, `_pay`, `_reservedHead` (Task 6).
- Produces: `function executeQueued(uint256 count) external nonReentrant returns (uint256 paid)`; event `QueuedClaimPaid(uint256 indexed index, uint64 indexed withdrawalId)` (emitted in addition to `Claimed`).

Rule (§6.3, F10): reverts `VaultPaused()` if paused; walk from `head`, examining at most `count` entries; skip paid and locked entries; let `reserve` = amount of the first unlocked unpaid entry that did not fit (0 until one is found); an entry fits if `window + amount + reserve ≤ dailyCap`, or, when `amount > dailyCap`, if `window == 0` and `reserve == 0`; pay fitting entries; set the first non-fitting unlocked entry as the reserve and keep walking; finally advance `head` over the leading paid entries.

- [ ] **Step 1: Write the failing tests.**

```solidity
function test_ExecuteQueued_paysDelayedClaimAfter24h_16_2_B3() public {
    // queued 1,199.95 at t; executeQueued(10) at t+24h-1 → 0; at t+24h → 1; erin balance 1,199.95; queueHead()==1
}
function test_ExecuteQueued_16_2_B4_threeBurnsOverMoreThanADay() public {
    // WL claims 2,000; 2,000; 1,000 (net amounts in 6-decimal units): first Paid, others Queued;
    // +24h: executeQueued pays the second only; +48h: pays the third
}
function test_ExecuteQueued_reservesHeadRoom() public {
    // window 900 (paid); queue [1,500 unlocked, 50 unlocked]; executeQueued(10) → 0 (50 would leave no room for 1,500);
    // +24h → 2 paid, in FIFO order
}
function test_ExecuteQueued_laterSmallClaimPaidWhenRoomLeft() public {
    // window 200; queue [1,500 delayed locked, 300 unlocked] → 300 paid (locked entries reserve nothing); head stays 0
}
function test_ExecuteQueued_headAboveDailyCapPaidWhenWindowEmpty() public {
    // queued 1,500 (unlocked); h_setCaps(10_000e6, 1_000e6); with window 100 → 0; after window empties → 1
}
function test_ExecuteQueued_noopCasesReturnZero() public {
    // empty queue; count 0; only locked entries; count > queue length; all paid → returns 0, no revert, state unchanged
}
function test_ExecuteQueued_revertsWhilePaused() public { /* h_setPaused(true) → VaultPaused */ }
function test_ExecuteQueued_respectsCount() public { /* 3 unlocked fitting entries; executeQueued(2) → 2; queueHead()==2 */ }
```

- [ ] **Step 2: Run** `forge test --match-path test/Queue.t.sol -vv`. Expected: FAIL.

- [ ] **Step 3: Implement** `executeQueued` per the rule.

- [ ] **Step 4: Run** the same command, then the whole suite `forge test`. Expected: PASS.

- [ ] **Step 5: Commit** `git commit -m "feat(vault): FIFO queue execution with head reservation"`.

---

### Task 8: Pause, full pause with 72 h expiry, unpause, paused-mode claims

**Files:**
- Modify: `contracts/evm/src/UsdcVault.sol`, `contracts/evm/src/interfaces/IUsdcVault.sol`
- Test: `contracts/evm/test/Pause.t.sol`

**Interfaces:**
- Consumes: `_verifySigs`, `_useNonce` (Tasks 4, 5), claim internals (Task 6).
- Produces:
  - `function pause(Pause calldata p, bytes calldata sig) external nonReentrant` — nonce `pauseNonces[signer] + 1`.
  - `function unpause(Unpause calldata u, bytes[] calldata sigs) external nonReentrant` — `unpauseThreshold()` signatures, `MsgKind.Unpause` nonce.
  - Views `paused() → bool`, `pausedBy() → address`, `secondPauser() → address`, `fullPauseUntil() → uint64`, `isFullyPaused() → bool` (`paused && now < fullPauseUntil`), `pauseNonces(address) → uint64`, `lastPauseBy(address) → uint64`, `pauseBannedUntil(address) → uint64`, `episodePausers() → address[]`.
  - Events `PauseApplied(address indexed signer, bool fullLevel, uint64 fullPauseUntil)`, `Unpaused(uint64 indexed nonce, bool unfounded)`; errors `VaultPaused()`, `NotPaused()`, `FullyPaused()`, `PausedClaimRefused()`, `PauseDeadline()`, `PauseCooldown()`, `AlreadyPausedInEpisode()`.

Paused-mode `claim` (§6.3, N2, Decision 13): `FullyPaused` if `isFullyPaused()`; else pay only if `kind == 0`, `amount < DELAY_THRESHOLD`, `threshold()` valid signatures, `!claimed`, H3 passes (`wlMajority` or `undelayed + amount ≤ DELAY_THRESHOLD`) and `window + amount ≤ dailyCap`; otherwise revert `PausedClaimRefused()` (nothing marked, nothing queued); windows updated as in normal mode.

- [ ] **Step 1: Write the failing tests.**

```solidity
function test_Pause_16_2_D_singlePauseLetsSmallClaimsThrough() public {
    // _setupSeven; R1 pauses (deadline now+1h) → paused; deposit → DepositsClosed;
    // Frank's 300 claim (non-WL sigs R4..R7) → Paid; a 1,000 claim → PausedClaimRefused and claimed(id)==false;
    // executeQueued → VaultPaused; kind 1 claim → PausedClaimRefused
}
function test_Pause_smallClaimBeyondUndelayedWindowReverts() public { /* paid 900 non-WL; 200 more → PausedClaimRefused, not claimed, queue unchanged */ }
function test_Pause_smallClaimBeyondDailyCapReverts() public { /* WL claims fill window to 1,900; 200 → PausedClaimRefused */ }
function test_Pause_16_2_D3_secondDistinctSignerMakesFullPause() public {
    // R1 then R3 → isFullyPaused, fullPauseUntil == now+72h; 300 claim → FullyPaused;
    // at +72h → !isFullyPaused, paused; 300 claim → Paid
}
function test_Pause_thirdDistinctSignerRenews() public { /* R1,R3; +72h; R5 pauses → fullPauseUntil == now+72h; R1 again → AlreadyPausedInEpisode */ }
function test_Pause_concurrentSignaturesFromTwoSignersBothApply() public {
    // R1 and R3 both sign Pause(nonce 1, deadline) before either is submitted; submit both → full pause
}
function test_Pause_deadlineRules() public { /* deadline < now → PauseDeadline; deadline > now+1h → PauseDeadline */ }
function test_Pause_cooldown7Days() public { /* R1 pauses; unpause; R1 at +7d-1 → PauseCooldown; at +7d → ok */ }
function test_Pause_nonSignerOrReplayReverts() public { /* signature of a non-signer → NotSigner; replayed nonce → BadNonce */ }
function test_Unpause_needsU() public {
    // N=7 (U=5): 4 sigs → NotEnoughSignatures(4,5); 5 sigs → !paused, pausedBy()==0, fullPauseUntil()==0
}
function test_Unpause_unfoundedBansPausersFor30Days() public { /* R1,R3 paused; unfounded → R1 pause at +29d → PauseCooldown; at +30d ok */ }
function test_Unpause_revertsWhenNotPaused() public { /* → NotPaused */ }
```

- [ ] **Step 2: Run** `forge test --match-path test/Pause.t.sol -vv`. Expected: FAIL.

- [ ] **Step 3: Implement** `pause`, `unpause` (Decision 16) and the paused branch of `claim`. `lastPauseBy[signer] = now` on every pause; the cooldown check is `now ≥ max(lastPauseBy + 7 days, pauseBannedUntil)`.

- [ ] **Step 4: Run** the same command and `forge test`. Expected: PASS.

- [ ] **Step 5: Commit** `git commit -m "feat(vault): pause, full pause with 72h expiry, unpause"`.

---

### Task 9: Vault cap and daily cap changes

**Files:**
- Modify: `contracts/evm/src/UsdcVault.sol`, `contracts/evm/src/interfaces/IUsdcVault.sol`
- Test: `contracts/evm/test/Cap.t.sol`

**Interfaces:**
- Consumes: `_useNonce`, `_verifySigs`, `_applyPending`, `foundersInSet` (Tasks 3–5).
- Produces: `function setCap(Cap calldata c, bytes[] calldata sigs) external nonReentrant`; views `pendingCap() → (uint256 value, uint64 effectiveAt)`, `pendingDailyCap() → (uint256 value, uint64 effectiveAt)`; event `CapSet(uint64 indexed nonce, uint256 cap, uint256 dailyCap, uint64 effectiveAt)`; error `CapRule(uint8 code)` with codes `1` `cap` or `dailyCap` is 0 (D23: no multiple-of-10¹⁰ rule), `2` `dailyCap > cap/5`, `3` `cap > MAX_CAP`, `4` founder rule, `5` more than ×2.

- [ ] **Step 1: Write the failing tests.**

```solidity
function test_SetCap_decreaseImmediate() public { /* _setupSeven; Cap(8,000, 1,600) by 4 sigs → cap()==8,000e6, dailyCap()==1,600e6 */ }
function test_SetCap_increaseAfter7Days() public {
    // Cap(20,000, 4,000): cap() still 10,000 at +7d-1 (pokePending), 20,000 at +7d; also applied lazily by a deposit at +7d
}
function test_SetCap_atMostDouble() public { /* Cap(20,000+1, 4,000) → CapRule(5); dailyCap 4,000+1 with cap 20,010 → CapRule(5) */ }
function test_SetCap_dailyCapAtMostFifth() public { /* Cap(10,000, 2,000+1) → CapRule(2) */ }
function test_SetCap_maxCap() public {
    // h_setCaps(800_000e6, 100_000e6); Cap(1_000_000e6+1, …) → CapRule(3); Cap(1_000_000e6, 200_000e6) → pending
}
function test_SetCap_founderRuleWhileFoundersReachT() public { /* N=3 founders: Cap(20,000+1, 4,000) → CapRule(4); 20,000 ok */ }
function test_SetCap_effectiveCapWhenFoundersRegainT() public {
    // _setupSeven, raise to 40,000 in two 7-day steps; updateSigners → {R1,R2,R3,R4} (founders 3 ≥ T 3)
    // effectiveCap()==20,000e6; deposit taking userUsdc above 20,000 → CapExceeded
}
function test_SetCap_newCallClearsPending() public { /* increase pending; then Cap(9,000, 1,800) → both pending cleared */ }
function test_SetCap_capBelowUserUsdcBlocksDepositsOnly() public {
    // userUsdc 5,000; Cap(1,000, 200): deposit 5 → CapExceeded; WL claim 150 → Paid; queued claims still run
}
function test_SetCap_needsThresholdAndNonce() public { /* 3 sigs at N=7 → NotEnoughSignatures(3,4); replay → BadNonce */ }
function test_SetCap_zeroCapReverts() public { /* cap 0 → CapRule(1) (D23: no multiple-of-10¹⁰ rule) */ }
```

- [ ] **Step 2: Run** `forge test --match-path test/Cap.t.sol -vv`. Expected: FAIL.

- [ ] **Step 3: Implement** `setCap` (Decision 18; ×2 compares to the currently applied value) and the cap/dailyCap part of `_applyPending()` (at maturity: `cap` applied if `cap ≤ MAX_CAP` and the founder rule holds, else dropped; `dailyCap` applied as `min(pending, cap/5)`).

- [ ] **Step 4: Run** the same command and `forge test`. Expected: PASS.

- [ ] **Step 5: Commit** `git commit -m "feat(vault): cap and daily cap changes with 7-day increases"`.

---

### Task 10: Gas parameters, submitters and refunds

**Files:**
- Modify: `contracts/evm/src/UsdcVault.sol`, `contracts/evm/src/interfaces/IUsdcVault.sol`
- Create: `contracts/evm/test/mocks/GasBurningSubmitter.sol`, `contracts/evm/test/mocks/RevertingSubmitter.sol`
- Test: `contracts/evm/test/GasPool.t.sol`

**Interfaces:**
- Consumes: every refunded method of Tasks 4, 5, 8, 9 (and Task 11's `permanentBlock`/`setMigration`, which add the modifier when created).
- Produces:
  - `function setGasParams(GasParams calldata g, bytes[] calldata sigs) external nonReentrant` (immediate; hard caps; error `GasParamAboveCap(uint8 field)`).
  - `function setMinDeposit(MinDeposit calldata m, bytes[] calldata sigs) external nonReentrant` (spec D22: `threshold()` signatures, `MsgKind.MinDeposit` nonce, immediate; `m.amount` in `[MIN_DEPOSIT_FLOOR, MIN_DEPOSIT_CEIL]`, else `BadAmount`; emits `MinDepositSet(amount)`); view `minDeposit()`.
  - `function setSubmitter(address account) external` (errors `NotEvmWallet()`, `SubmitterTaken()`, `BadAddress()`); view `submitterOf(address account) → address wallet`; event `SubmitterSet(address indexed wallet, address indexed account)`.
  - Views `refundedWindow() → uint256` (current hour), `isRefundEligible(address) → bool`.
  - `modifier refunded()` = `uint256 g0 = gasleft(); _; _refund(g0);` applied to `updateSigners`, `requestFounderRemoval`, `cancelFounderRemoval`, `setWhitelist`, `setCap`, `pause`, `unpause`, `permanentBlock`, `setMigration`, `setGasParams`, `setMinDeposit` (inside `nonReentrant`).
  - `function _refund(uint256 g0) internal`: if eligible, `amount = min((g0 − gasleft() + 21_000 + 16 × msg.data.length) × min(tx.gasprice, maxRefundGasPrice), maxRefundPerTx, gasPool, maxRefundPerHour − refundedWindow())`; if 0 return; update `gasPool` and the hour bucket; `call{value: amount, gas: REFUND_STIPEND}("")`; on failure restore both; event `Refunded(address indexed to, uint256 amount, bool ok)`.

- [ ] **Step 1: Write the failing tests.**

```solidity
function test_Refund_16_1_step11_rotationRefundsRegisteredSubmitter() public {
    // N=3, two deposits with 0.01 POL each (gasPool 0.02); evmWalletOfR(1) calls setSubmitter(r1Submitter);
    // vm.txGasPrice(40 gwei); r1Submitter submits the R2 rotation
    uint256 refund = r1Submitter.balance - before;
    assertGt(refund, 0); assertLe(refund, 0.5 ether); assertEq(vault.gasPool(), 0.02 ether - refund);
    assertEq(address(vault).balance, vault.gasPool()); emit log_named_uint("refund wei (16.1 step 11)", refund);
}
function test_Refund_evmWalletItselfRefunded() public { /* evmWalletOfR(2) submits a pause signed by R2 → refunded */ }
function test_Refund_frontRunnerNotRefunded() public { /* stranger submits the same update first → applied, gasPool unchanged; the relayer's replay → BadNonce */ }
function test_Refund_gasPriceCapped() public { /* vm.txGasPrice(800 gwei) → refund ≤ gasUsedBound × 500 gwei */ }
function test_Refund_perTxAndPerHourCaps() public {
    // setGasParams(maxRefundPerTx=1e13, maxRefundPerHour=2e13): refunds 1e13, 1e13, then 0 in the same hour; next hour 1e13
}
function test_Refund_emptyPoolStillApplies() public { /* gasPool 0 → update applied, no refund, no revert */ }
function test_Refund_failingReceiverKeepsUpdate() public {
    // RevertingSubmitter and GasBurningSubmitter registered: update applied; gasPool and refundedWindow unchanged;
    // GasBurningSubmitter burns at most REFUND_STIPEND gas inside the call
}
function test_Refund_noneForRemovedNodeWallet() public { /* R7 removed from set; its submitter submits → no refund */ }
function test_Refund_appliesToEveryRefundedCall() public {
    // one submission each of updateSigners, requestFounderRemoval, cancelFounderRemoval, setWhitelist, setCap,
    // pause, unpause, setGasParams by a registered submitter → each refunded (> 0)
}
function test_Refund_userCallsNotRefunded() public { /* registered submitter calls deposit, claim, executeQueued, setSubmitter → gasPool only grows by fees */ }
function test_SetSubmitter_rules() public {
    // stranger → NotEvmWallet; zero → BadAddress; account registered by evmWalletOfR(1) then by evmWalletOfR(2) → SubmitterTaken
}
function test_SetGasParams_hardCaps() public {
    // each field above its cap (0.1 ether+1, 500 ether+1, 5 ether+1, 5_000 gwei+1, 25 ether+1) → GasParamAboveCap(i); at caps → applied
}
function test_SetGasParams_depositFeeRangeFollows() public { /* gasFee → 0.02 ether; deposit with 0.0001 → GasFeeOutOfRange; 0.0002 ok */ }
function test_SetMinDeposit_appliesAndBounds() public {
    // minDeposit() == 5e6 at deploy; setMinDeposit(nonce 1, 10e6) by threshold → minDeposit() == 10e6,
    // deposit of 9e6 → BelowMinDeposit, 10e6 ok; amounts 0.5e6, 1_001e6 → BadAmount;
    // replayed nonce → BadNonce; fewer than threshold() signatures → reverts; submitter refunded (> 0)
}
```

- [ ] **Step 2: Run** `forge test --match-path test/GasPool.t.sol -vv`. Expected: FAIL.

- [ ] **Step 3: Implement** the refund machinery, `setSubmitter`, `setGasParams`, `setMinDeposit` (replacing the constant check in `deposit` by the `minDeposit` state variable), and apply `refunded` to the listed methods. Maintain a reverse map `nodeWalletOfEvmWallet[address]` in `updateSigners`/constructor for the eligibility check.

- [ ] **Step 4: Run** the same command and `forge test`. Expected: PASS; note the logged refund for the runbook.

- [ ] **Step 5: Commit** `git commit -m "feat(vault): gas parameters, submitters and capped refunds"`.

---

### Task 11: Permanent block, withdraw-only, migration with fallback

**Files:**
- Modify: `contracts/evm/src/UsdcVault.sol`, `contracts/evm/src/interfaces/IUsdcVault.sol`
- Create: `contracts/evm/test/mocks/MockSuccessorVault.sol` (pulls `amount` with `transferFrom`, accepts only from its predecessor, records `creditsTo`), `RevertingSuccessor.sol`, `PartialSuccessor.sol` (pulls `amount/2`), `LazySuccessor.sol` (pulls nothing), `ReentrantSuccessor.sol` (calls `vault.executeQueued(1)` inside)
- Test: `contracts/evm/test/Block.t.sol`, `contracts/evm/test/Migration.t.sol`

**Interfaces:**
- Consumes: claim/queue internals (Tasks 6, 7), `refunded` (Task 10).
- Produces:
  - `interface IUsdcVaultSuccessor { function depositFromMigration(uint256 amount, bytes32 creditsTo) external; }`.
  - `function permanentBlock(Block calldata b, bytes[] calldata sigs) external nonReentrant refunded`; views `withdrawOnly() → bool`, `blockedDepositId() → uint64`; event `VaultBlocked(uint64 blockedDepositId)`; error `AlreadyBlocked()`.
  - `function setMigration(Migration calldata m, bytes[] calldata sigs) external nonReentrant refunded`; views `migrationTarget() → address`, `migrationTime() → uint64`; event `MigrationSet(address indexed target, uint64 effectiveAt)`; errors `NotWithdrawOnly()`, `BadMigrationTarget()`, `MigrationPartialPull()`.
  - `_pay` extended for `kind 1` (Decision 15); events `MigratedToTarget(uint64 indexed withdrawalId, address indexed target, uint256 amount, bytes32 creditsTo)`, `MigrationFallbackPaid(uint64 indexed withdrawalId, address indexed fallbackTo, uint256 amount)`.

- [ ] **Step 1: Write the failing tests.**

```solidity
// Block.t.sol
function test_Block_setsWithdrawOnlyAndBlockedDepositId() public {
    // 3 deposits; permanentBlock by T → withdrawOnly, blockedDepositId()==3; deposit → DepositsClosed; claim → Paid; again → AlreadyBlocked
}
function test_Block_pauseAndCapsStillWork() public { /* pause, unpause, setCap decrease all apply while withdrawOnly */ }
// Migration.t.sol
function test_Migration_onlyWhileWithdrawOnly() public { /* setMigration before block → NotWithdrawOnly */ }
function test_Migration_targetMustBeContract() public { /* EOA, address(vault), zero → BadMigrationTarget */ }
function test_Migration_kind1PaidToTargetAfter7Days() public {
    // block; setMigration(successor) at t; kind-1 claim at t+7d (to = successor, creditsTo = newCs, fallback = user)
    // → successor balance += amount, successor.lastCreditsTo()==newCs, userUsdc decreased, allowance(vault, successor)==0
}
function test_Migration_beforeEffectiveTimePaysFallback() public { /* claim at t+7d-1 → MigrationFallbackPaid to user */ }
function test_Migration_unsetTargetPaysFallback() public { /* no setMigration; kind 1 → fallback */ }
function test_Migration_revertingTargetPaysFallback() public { /* RevertingSuccessor → fallback */ }
function test_Migration_noPullPaysFallback() public { /* LazySuccessor → fallback; allowance 0 */ }
function test_Migration_successorPartialPullReverts() public { /* PartialSuccessor → MigrationPartialPull; claimed(id)==false */ }
function test_Migration_reentrantSuccessorFails() public { /* ReentrantSuccessor's call reverts on the guard → fallback paid */ }
function test_Migration_queuedMoreThan30DaysPaysFallback() public {
    // kind 1 queued for delay at t; vault paused t+1h .. t+31d; unpause; executeQueued → fallback
}
function test_Migration_allowanceAlwaysZeroAfter() public { /* after each path above, usdc.allowance(vault, target)==0 */ }
function test_Migration_kind1FieldsRequired() public { /* creditsTo 0 or fallbackTo 0 → BadClaim */ }
```

- [ ] **Step 2: Run** `forge test --match-path 'test/{Block,Migration}.t.sol' -vv`. Expected: FAIL.

- [ ] **Step 3: Implement** `permanentBlock`, `setMigration` and the `kind 1` branch of `_pay`: effects first (`userUsdc -= amount`, window), then `forceApprove(target, amount)`, `try IUsdcVaultSuccessor(target).depositFromMigration(amount, creditsTo)`, measure the vault balance delta, `forceApprove(target, 0)`, then: delta == amount → `MigratedToTarget`; delta == 0 → `safeTransfer(fallbackTo, amount)`; else revert `MigrationPartialPull()`.

- [ ] **Step 4: Run** the same command and `forge test`. Expected: PASS.

- [ ] **Step 5: Commit** `git commit -m "feat(vault): permanent block and per-user migration with fallback"`.

---

### Task 12: Worked scenarios of §16 end to end

**Files:**
- Test: `contracts/evm/test/Scenarios.t.sol`

**Interfaces:**
- Consumes: the whole vault API (Tasks 3–11); `VaultTestBase` helpers.

- [ ] **Step 1: Write the tests** (they should pass immediately; any failure is a bug in Tasks 3–11, to be fixed there with its own test).

```solidity
function test_Scenario16_1_basicCycle() public {
    // N=3, T=2, U=2, cap 10,000 ≤ 20,000. Step 2: Alice deposits 100 (+0.01 POL) → id 0.
    // Step 6: Carol deposits 500 (+0.01 POL) → id 1. Step 10: Bob claims Claim(0,0,bob,199.95) with R1,R3 → Paid.
    // Step 11: R2 rotates; R1's registered submitter submits; refunded.
    assertEq(vault.userUsdc(), 40005e16);                        // "Vault (users' USDC) 400.05"
    assertEq(vault.gasPool(), 0.02 ether - refund);            // "≈ 0.014 POL"
    assertEq(vault.threshold(), 2); assertEq(vault.unpauseThreshold(), 2);
}
function test_Scenario16_2_B_largeWithdrawal() public {
    // N=7, T=4, U=5; Erin deposits 1,500; claim 1,199.95 with R1,R2,R4,R6 → Paid at once;
    // a second id of 1,199.95 with R4,R5,R6,R7 → Queued 24 h; executeQueued at +24h → paid
}
function test_Scenario16_2_B4_splitWithdrawal() public { /* 5,000 as 2,000 + 2,000 + 1,000 (WL) → paid over > 1 day */ }
function test_Scenario16_2_C_singleFalseSignatureCannotPay() public { /* R7 alone signs 900 to itself → NotEnoughSignatures(1,4) */ }
function test_Scenario16_2_D_pause() public {
    // R1 pauses; deposit refused; Frank's 300 paid; R3 pauses → full; 300 refused; +72h → 300 paid;
    // 4 unpause sigs refused, 5 accepted → normal; deposits accepted again
}
```

- [ ] **Step 2: Run** `forge test --match-path test/Scenarios.t.sol -vv`. Expected: PASS.

- [ ] **Step 3: Commit** `git commit -m "test(vault): worked scenarios of spec section 16"`.

---

### Task 13: Invariant tests (I1, I6, I7, I8, I9, I12, I14, I17, I20)

**Files:**
- Create: `contracts/evm/test/invariant/VaultHandler.sol`, `contracts/evm/test/invariant/VaultInvariants.t.sol`

**Interfaces:**
- Consumes: the whole API; `MockUsdc.outflowOf`.
- Produces: `contract VaultHandler is VaultTestBase` with actions (all inputs bounded, all calls wrapped in `try`): `deposit(uint256 userSeed, uint256 amountSeed)`; `burn(uint256 amountSeed, bool kind1)` (Credits model: needs `modelSupply ≥ amount`, records withdrawal `{id, amount, kind}`; burns over `dailyCap` refused as on Credits); `claim(uint256 wSeed, uint256 signerMask, bool withWhitelist)` (only recorded withdrawals, signed by a ≥ T subset of the current keys); `executeQueued(uint256 count)`; `warp(uint256 secs)` (≤ 3 days); `pause(uint256 rSeed)`; `unpause(bool unfounded)`; `setCap(uint256 capSeed, uint256 dailySeed)`; `rotate(uint256 rSeed)`; `addOrRemove(uint256 rSeed)`; `removeFounder(uint256 rSeed)`; `freeze()`; `refundedUpdate()`; `block()`. Ghosts: `ghostDeposited`, `ghostPaidOut` (sum of `Claimed`/`MigratedToTarget`/`MigrationFallbackPaid` amounts via `vm.recordLogs`), `modelSupply`, `unpaidNet`, `capIncreaseRequestedAt`, `violationCapTooEarly`, `foundersAtFreeze`, `maxRefundSeen`.

- [ ] **Step 1: Write the invariants** in `VaultInvariants.t.sol` (`targetContract(handler)`):

```solidity
function invariant_I1_supplyPlusUnpaidWithinUserUsdc() public view { assertLe(h.modelSupply() + h.unpaidNet(), vault.userUsdc()); }
function invariant_I6_balanceCoversUserUsdc() public view { assertGe(usdc.balanceOf(address(vault)), vault.userUsdc()); }
function invariant_I7_usdtLeavesOnlyThroughClaims() public view { assertEq(usdc.outflowOf(address(vault)), h.ghostPaidOut()); }
function invariant_I8_thresholdAtLeastTwo() public view { assertGe(vault.threshold(), 2); assertLe(vault.signerCount(), 64); }
function invariant_I9_foundersOnlyShrinkOnceFrozen() public view { if (vault.foundersFrozen()) assertLe(vault.founders().length, h.foundersAtFreeze()); }
function invariant_I12_noDepositAfterBlock() public view { if (vault.withdrawOnly()) assertEq(vault.nextDepositId(), vault.blockedDepositId()); }
function invariant_I14_removedAtConsistent() public view {
    // for each node wallet ever used: signerOf == 0 ⇔ removedAt != 0 (once it has been in a set); signerOf != 0 ⇒ isSigner(signerOf)
}
function invariant_I17_capRules() public view { assertLe(vault.dailyCap(), vault.cap() / 5); assertLe(vault.cap(), vault.MAX_CAP()); assertFalse(h.violationCapTooEarly()); }
function invariant_I20_gasPool() public view { assertGe(address(vault).balance, vault.gasPool()); assertLe(h.maxRefundSeen(), vault.maxRefundPerTx()); }
```

- [ ] **Step 2: Run** `forge test --match-path 'test/invariant/*' -vv`. Expected: PASS. If an invariant fails, reduce the counterexample to a unit test in the owning task's test file, fix, and re-run.

- [ ] **Step 3: Run** `FOUNDRY_PROFILE=ci forge test --match-path 'test/invariant/*'`. Expected: PASS (256 runs × depth 128).

- [ ] **Step 4: Commit** `git commit -m "test(vault): invariant suite with a Credits model"`.

---

### Task 14: Testnet deploy script, smoke run and runbook

**Files:**
- Create: `contracts/evm/script/Deploy.s.sol`, `contracts/evm/script/Smoke.s.sol`, `contracts/evm/script/deploy-testnet.sh`, `contracts/evm/script/smoke-testnet.sh`
- Create: `contracts/evm/deploy/testnet-founders.json` (filled during the runbook), `docs/runbooks/amoy-testnet-vault.md`
- Test: `contracts/evm/test/Deploy.t.sol`

**Interfaces:**
- Consumes: `UsdcVault`, `MockUsdc`.
- Produces:
  - `contract Deploy is Script { function run() external returns (UsdcVault vault, IERC20 usdc); function deploy(uint256 deployerPk, string memory foundersJson, address usdtOrZero, uint256 cap_, uint256 dailyCap_, bytes32 creditsContract_) public returns (UsdcVault, IERC20); }` — `run()` reads `DEPLOYER_PRIVATE_KEY` (env, uint), `deploy/testnet-founders.json`, optional `USDC_ADDRESS`, `INITIAL_CAP` (default 10,000e6), `INITIAL_DAILY_CAP` (default 2,000e6), `CREDITS_CONTRACT` (default 0); `require(block.chainid == 80002, "testnet only")`; deploys `MockUsdc` when `USDC_ADDRESS` is unset; writes `deploy/testnet-deployment.json` (`chainId`, `vault`, `usdc`, `deployBlock`, constructor args, git commit from `GIT_COMMIT` env). Never logs the key.
  - `contract Smoke is Script { function run() external; }` — reads `SMOKE_PK_1..3` and `DEPLOYER_PRIVATE_KEY` from env, `deploy/testnet-deployment.json`; chainId 80002 only; mints 100 tUSDC to the deployer, deposits 100 with `currentGasFee()`, claims `Claim(uint64(block.timestamp), 0, deployer, 50e6, 0, 0)` with founders 1–2, pauses with founder 3's signature and unpauses with founders 1–2, all submitted by the deployer (registered as founder 1's `evmWallet` in the founders file, so the pause/unpause are refunded); prints addresses, ids, gas used and refunds only.
  - `deploy-testnet.sh` (exact copy, it guards the key):

```bash
#!/usr/bin/env bash
# Deploy UsdcVault to Polygon Amoy (chainId 80002). The key never leaves the forge process environment.
set -euo pipefail
cd "$(dirname "$0")/.."
: "${DEPLOYER_KEY_FILE:?path to the deployer key file}"; : "${Polygon_TESTNET_RPC:?Polygon Amoy RPC URL}"
[ "$(stat -c %a "$DEPLOYER_KEY_FILE")" = 600 ] || { echo "key file must have mode 600" >&2; exit 1; }
case "$(realpath "$DEPLOYER_KEY_FILE")" in "$(git rev-parse --show-toplevel)"/*) echo "key file must be outside the repository" >&2; exit 1;; esac
[ "$(cast chain-id --rpc-url "$AMOY_RPC")" = 80002 ] || { echo "RPC is not Polygon Amoy" >&2; exit 1; }
GIT_COMMIT="$(git rev-parse HEAD)" DEPLOYER_PRIVATE_KEY="$(tr -d ' \r\n' < "$DEPLOYER_KEY_FILE")" \
  exec forge script script/Deploy.s.sol --rpc-url "$AMOY_RPC" --broadcast "$@"
```

  `Deploy.s.sol` is for Polygon Amoy only. The relayer plan's Anvil test and e2e harness deploy `MockUsdc` and `UsdcVault` from the forge artifacts (`out/*.sol/*.json` bytecode, constructor arguments of Task 3, founders sorted by signer) and never run this script, so `deploy/*.json` are not overwritten.

  `smoke-testnet.sh` follows the same pattern, reading `SMOKE_KEYS_DIR/founder{1,2,3}.key` (each mode 600, outside the repository) into `SMOKE_PK_1..3` for the one `forge script script/Smoke.s.sol` command.

- [ ] **Step 1: Write the failing test** `test/Deploy.t.sol`:

```solidity
function test_Deploy_refusesOtherChains() public { vm.chainId(137); vm.expectRevert("testnet only"); d.deploy(pk, foundersJson, address(0), 10_000e6, 2_000e6, 0); }
function test_Deploy_onChain97DeploysMockAndVault() public {
    vm.chainId(80002); (UsdcVault v, IERC20 u) = d.deploy(pk, foundersJson, address(0), 10_000e6, 2_000e6, 0);
    assertEq(IERC20Metadata(address(u)).decimals(), 6); assertEq(v.signerCount(), 3); assertEq(v.cap(), 10_000e6);
}
function test_Deploy_usesGivenUsdc() public { /* usdtOrZero = existing MockUsdc → v.usdc() == it, no new token */ }
```

- [ ] **Step 2: Run** `forge test --match-path test/Deploy.t.sol -vv`. Expected: FAIL; implement `Deploy` and `Smoke`; re-run. Expected: PASS. Also `bash -n script/*.sh` and `shellcheck script/*.sh` (if installed). Expected: no output.

- [ ] **Step 3: Write `docs/runbooks/amoy-testnet-vault.md`** with these sections: *Prerequisites* (Foundry v1.2.3, a Polygon Amoy RPC, test POL from the Polygon Amoy faucet (its requirements are TO VERIFY, spec §13.2 item 12), the user's OK for the deployer address and the test POL); *Keys* (`cast wallet new` for the deployer and three test founders, each saved to `~/.config/credits-bridge/bsc-testnet/*.key`, mode 600, never in the repository, never printed; the founder 1 `evmWallet` is the deployer address); *Founders file* (format of `deploy/testnet-founders.json`: sorted `[{signer, nodeWallet, evmWallet}]`, node wallets of test Credits wallets or placeholders `0x…01..03`); *Deploy* (`DEPLOYER_KEY_FILE=… Polygon_TESTNET_RPC=… script/deploy-testnet.sh`; optional `--verify` with `PolygonSCAN_API_KEY`); *Smoke* (`script/smoke-testnet.sh`, expected outputs: deposit id 0, claim Paid, pause then unpause, refunds > 0); *Record* (commit `deploy/testnet-deployment.json`, add a knowledge note with addresses, tx hashes and the measured refund for §16.1 step 11); *Never* (no chainId 137, no key in logs, shell history or commits). The broadcast and smoke steps are run only with the user's explicit approval in the conversation.

- [ ] **Step 4: Commit** `git commit -m "feat(vault): Polygon Amoy deploy and smoke scripts with runbook"` (the deployment record is committed later by the runbook, after the user-approved broadcast).

---

### Task 15: CI job

**Files:**
- Create: `.github/workflows/evm-vault.yml`

**Interfaces:**
- Consumes: `forge` profiles (Task 1), `GenVectors` (Task 2), `verify_eip712.py` (Task 2).

- [ ] **Step 1: Write the workflow** (exact):

```yaml
name: Polygon vault

on:
  push:
    branches: [main]
    paths: ['contracts/evm/**', 'testvectors/**', 'tools/vectors/**', '.github/workflows/evm-vault.yml']
  pull_request:
    paths: ['contracts/evm/**', 'testvectors/**', 'tools/vectors/**', '.github/workflows/evm-vault.yml']
  workflow_dispatch:

concurrency:
  group: evm-vault-${{ github.ref }}
  cancel-in-progress: true

permissions:
  contents: read

jobs:
  foundry:
    runs-on: ubuntu-24.04
    timeout-minutes: 30
    defaults:
      run:
        working-directory: contracts/evm
    env:
      FOUNDRY_PROFILE: ci
    steps:
      - uses: actions/checkout@v4
        with:
          submodules: recursive
      - uses: foundry-rs/foundry-toolchain@v1
        with:
          version: v1.2.3
      - name: Format
        run: forge fmt --check
      - name: Build and size gate
        run: |
          forge build --sizes
          size=$(( ($(forge inspect UsdcVault deployedBytecode | wc -c) - 3) / 2 ))
          echo "UsdcVault runtime size: $size bytes"
          test "$size" -le 24576
      - name: Tests (unit, fuzz, invariant)
        run: forge test -vv
      - name: Vectors are up to date
        run: |
          forge script script/GenVectors.s.sol
          git diff --exit-code -- ../../testvectors
      - uses: actions/setup-python@v5
        with:
          python-version: '3.12'
      - name: Vectors checked independently
        working-directory: .
        run: |
          python -m pip install -r tools/vectors/requirements.txt
          python -I tools/vectors/verify_eip712.py testvectors/eip712.json
          if [ -f testvectors/bind.json ]; then python -I tools/vectors/verify_eip712.py testvectors/bind.json; fi
```

- [ ] **Step 2: Validate locally**: `forge fmt --check && forge build --sizes && FOUNDRY_PROFILE=ci forge test` in `contracts/evm`, then the vector steps. Expected: all pass, size ≤ 24,576, `git diff` empty, `OK 17 vectors`. If `actionlint` is available, `actionlint .github/workflows/evm-vault.yml`. Expected: no output.

- [ ] **Step 3: Commit** `git commit -m "ci: Polygon vault build, tests, size gate and shared vectors"`; after the push of the branch, check the first run with `gh run list --workflow evm-vault.yml` and `gh run view --log-failed` if it fails.

---

## Self-review (done while writing)

- **Spec coverage.** §6.1 state → Tasks 3–11 (every field has a view); §6.2 types and Java encoding → Tasks 1–2 (pinned hashes, vectors, independent checker, vault accepts the vector); §6.3 methods → deposit T3, claim T6/T8/T11, executeQueued T7, updateSigners T4, requestFounderRemoval T5, setWhitelist T5, setCap T9, pause/unpause T8, setSubmitter/setGasParams/refunds T10, block/setMigration T11; §6.4 → `nonReentrant` on all movers, re-entrant successor test T11; §4.2 units → `BadAmount`/`BadClaim`/`CapRule(1)`; §8.1/8.2 → T3, T6, T7, T12; §8.9 → T8; §8.10 vault side → T11; §9 vault rows (fewer than 3 signers, nobody submits/pool drained, daily cap reached, two pausers at N = 5) → T4, T10, T7, T8; §10 I6, I7, I8, I9, I12, I14 (vault side), I17, I20 and I1 via the model → T13; §11 constants → Global Constraints; §12.3 → T3–T14 (paused-mode claims, gas pool F5/F6, queue F10, full pause D9/D16, binding of node and Polygon wallets in the signer set; `Bind` vectors left to the Credits plan, Decision 22); §16 → T12.
- **Gaps flagged rather than invented:** no message to cancel a founder removal (Decision 5, new type); founder identity across key rotation (Decision 6). Both are now in the spec (revision 6), as is `minDeposit` changeable by `MinDeposit` (D22, Decision 8).
- **Type consistency.** `Claim.fallbackTo`, `permanentBlock`, `MsgKind`, `ClaimOutcome`, `QueuedClaim`, `HourlyWindow.Window`, `refunded` and the test-base helpers are named once in their producing task and reused unchanged.
