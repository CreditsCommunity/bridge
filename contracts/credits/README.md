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
`approve` and the getters), `getTime` and `getAccounts`; `payable` refuses every payment until the
incoming-CS task.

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

Needs Python 3 with `pytest thriftpy2 base58` (`eth-account` from the crypto tasks on), a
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

Heavy runs (both jars, maximum state) belong to CI, not to a shared machine.

## CI

`.github/workflows/contract.yml`, on every push touching `contracts/**`:

- `unit`: `tests/unit.sh` on JDK 11;
- `harness`: the composite action `.github/actions/credits-executors` fetches the official
  executor 1518 (mainnet release 4.2.532.0, with its JDK) and the community executor, the harness
  runs once per jar (`--executor official`, `--executor community`), then
  `compare_traces.py tr-official tr-community` fails the job on any differing step. The only field
  ignored is the deploy-time token standard reported by `getContractMethods` (§12.1, F16): the API
  reads it, contract execution never does. The traces are uploaded as an artifact.

## Variants

```sh
python3 contracts/credits/tests/variants.py contracts/credits/CsUsdcBridge.java \
    EVM_CHAIN_ID=31337L BOND_INITIAL=100L MIN_BOND=50L BOND_MIN_PAYMENT=10L > CsUsdcBridge.java
```

Each name must be declared exactly once as `static final long NAME = ...;` or
`static final String NAME = "...";`. Constants: `EVM_CHAIN_ID` (137 Polygon PoS, 80002 Amoy,
31337 Anvil), `BOND_INITIAL`, `MIN_BOND`, `BOND_MIN_PAYMENT`, `WITHDRAWAL_BUCKET`, `USDC_TOKEN`
(Polygon PoS `0x3c499c542cef5e3811e1192ce70d8cc03d5c3359`, Amoy MockUsdc
`0x3ee03899ac4dac8e685852104c153131b1b36bf6`). The private-network and e2e set is
`EVM_CHAIN_ID=31337L BOND_INITIAL=100L MIN_BOND=50L BOND_MIN_PAYMENT=10L`, plus
`USDC_TOKEN=0x…` of the MockUsdc deployed on Anvil.

## Units and errors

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
| `getAccounts()` | `{"supply","balances","bidEscrow","fund","csClaimable","asksEscrow","bonds","bondDeposits","reserve","dust","csLiabilities"}`: csUSDC (`supply = balances + bidEscrow + fund`, §10 I5) and CS (`csLiabilities` = the sum of the CS accounts, §10 I4); areas not built yet report `0.000000` |

## Attestation payloads

The payload formats of plan Decision 10 (decimals with `.` and no exponent; csUSDC amounts and
prices with exactly 6 decimals; booleans `1`/`0`; tri-state `1`/`0`/`u`; Credits wallets base58;
Polygon addresses lowercase `0x`+40 hex; hashes lowercase `0x`+64 hex) are documented here by the
attestation task.
