# Runbook: UsdcVault on Polygon Amoy (testnet)

Deploys the four vault libraries, `MockUsdc` (tUSDC, 6 decimals) and `UsdcVault` to Polygon Amoy (chainId 80002),
then runs one smoke pass: mint, deposits, claim, pause, unpause. The vault is already deployed: see
[Deployed](#deployed). The steps below are for a new deployment or a new smoke pass.

**The Deploy and Smoke steps send transactions only when they run with `BROADCAST=1`.** Run each one only after the
owner's explicit approval in the conversation. Before asking, the agent states what will be sent, from which
address, and the expected POL cost. Everything else here sends nothing: keys, the founders file, and the dry runs,
which are the scripts' default.

All commands run from `contracts/evm/`.

## Prerequisites

- **Foundry 1.10.x.** The runs used `forge Version: 1.10.1`, commit `7c15a1d`; check with `forge --version`.
  `forge`, `cast` and `jq` must be on `PATH`.
- **Dependencies** installed as described in `contracts/evm/README.md`; `forge build` and `forge test` must pass.
- **A Polygon Amoy RPC URL in `AMOY_RPC`.**
  - Use `export AMOY_RPC=https://polygon-amoy-bor-rpc.publicnode.com` first: it worked for the real run on
    2026-12-09.
  - `https://polygon-amoy.drpc.org` returned HTTP 500 to forge and times out on the free plan.
  - The scripts refuse an RPC whose chain id is not 80002.
- **Test POL on the deployer.** The deployer is `0x0c1560A87de2D35cb826c5f3473D0362e0E9F149`.
  - It had 0.95 test POL and has 0.3065 left after the first deploy and smoke run (see [Deployed](#deployed)).
  - Test POL comes from the Polygon Amoy faucet; its requirements are TO VERIFY (spec §13.2 item 12).
- **The owner's OK** for the deployer address and for spending its test POL.
- **The CREATE2 deployer** `0x4e59b44847b379578588920ca78fbf26c0b4956c` exists on Amoy. Forge uses it to deploy the
  linked libraries.

### Fees and gas limits

Both scripts set the fee flags themselves. Do not also pass `--with-gas-price`, `--priority-gas-price`,
`--gas-estimate-multiplier` or `--legacy`: the scripts refuse them.

| Variable | Default | Meaning |
|---|---|---|
| `GAS_PRICE_GWEI` | 80 | Max fee per gas (`--with-gas-price`). The smoke run also sizes the gas pool for this price. |
| `PRIORITY_GWEI` | 30 | Tip (`--priority-gas-price`). Amoy refuses a tip below 25 gwei ("gas tip cap 1, minimum needed 25000000000"), and forge's default tip is 1 wei. It must not exceed `GAS_PRICE_GWEI`. |
| `GAS_MULTIPLIER` | deploy 120, smoke 200 | Each transaction's gas limit, as a percentage of forge's simulation. |

On 2026-12-09 the Amoy base fee was about 30 gwei. With these defaults, the effective price was **60 gwei**: base
30 plus tip 30, below the 80 gwei max fee.

**Why the smoke run uses 200%.** Forge simulates every call of a script in one EVM context, with storage already
warm. Its estimate for the later calls is therefore too low for separate transactions on chain. At the default 130%,
the second smoke deposit got a 138,203 gas limit and ran out of gas on Amoy
(tx `0x620a193b228bea2efce4476b8ccb3157d54d29606e615d03d95bce7b4c1c6f9d`, 137,973 gas used, status 0).

Amoy also charged the vault calls 25–60% more gas than anvil measures for the same calls:

| Call | Amoy | Anvil |
|---|---:|---:|
| First deposit | 242,158 | 179,986 |
| Later deposits | 152,458 | 94,486 |
| Claim | 391,084 | 246,040 |
| Pause | 318,874 | 255,850 |
| Unpause | 196,383 | 126,663 |

At 200%, each smoke limit on a fresh anvil vault is at least 1.28 times the gas Amoy used. The tightest is the
unpause: a 251,448 limit against 196,383 used.

**Why 120% is enough for the deploy.** All six deploy transactions are contract creations. Their gas comes from the
code size (200 gas per byte) and the constructor's writes to its own new storage. Neither depends on warm state from
an earlier call, except the CREATE2 deployer account itself, a difference of 2,500 gas. Amoy still charged slightly
more than the simulation: the vault used 6,166,141 against 6,058,621 simulated (+1.8%), and MockUsdc +1.3%. The 110%
limit used in the real run left only 8% headroom on the vault (limit 6,664,483). The default is therefore 120%: a
vault limit of about 7.27M gas, about 18% above Amoy's measurement.

### Cost and balance

Costs use the gas Amoy measured on 2026-12-09, for a fresh deployer with 0.95 POL.

- **Smoke gas assumed:** 5 deposits at an 80 gwei max fee; 1,875,937 gas in total.
- **Smoke fees:** 0.05 POL of gas-pool fees.
- **Refunds:** 399,620 gas × the effective price.

| Effective price | Deploy (8,528,575 gas) | Smoke net | Total | Left of 0.95 |
|---|---:|---:|---:|---:|
| 60 gwei (base 30 + tip 30, as on 2026-12-09) | 0.5117 | 0.1386 | 0.6503 | 0.30 |
| 80 gwei (max fee fully used) | 0.6823 | 0.1681 | 0.8504 | 0.10 |

**Gas-limit reservation.** Before each transaction the node needs `gasLimit × maxFeePerGas` in the balance, at the
80 gwei max fee, whatever the effective price.

- **Deploy:** the vault transaction (about 7.27M gas at 120%) reserves 0.5816 POL. The four libraries and MockUsdc
  have already used 2,362,434 gas, which leaves at least 0.7610 POL at 80 gwei effective.
- **Smoke:** the largest limit is the claim, about 523k gas, which reserves 0.0418 POL. All smoke limits together
  reserve about 0.215 POL ("Estimated amount required" in forge's output). After the deploy at least 0.2677 POL is
  left.

**A second smoke pass on the existing vault.** Allowed after the 7-day pause cooldown. The pool already holds 0.016
POL, so only 3 deposits are needed. It costs about 0.09 POL at 60 gwei, or 0.11 POL at 80 gwei, and the deployer
has 0.3065 POL.

**Rule.** If the Amoy base fee rises above about 50 gwei, so that base + tip exceeds the 80 gwei max fee, wait, or
top up from the faucet and raise `GAS_PRICE_GWEI`.

## Keys

Keys live in `~/.config/credits-bridge/amoy/`, with mode 600. They are never in any repository, never printed, and
never pasted into a chat, a log or a commit. Creating them needs the owner's OK; it sends nothing.

- **Deployer:** the existing JSON key file of `0x0c1560A87de2D35cb826c5f3473D0362e0E9F149`. It has mode 600 and is
  outside the repository, with the fields `address, chain, chainId, created, key, purpose`. The scripts accept this
  JSON (they use the `key` field) or a raw hex key file.
- **Three test founders:** created in the same JSON format, without the key ever reaching the terminal:

```bash
install -d -m 700 ~/.config/credits-bridge/amoy
for n in 1 2 3; do
  f=~/.config/credits-bridge/amoy/founder$n.key
  (umask 077; cast wallet new --json | jq --arg p "Amoy vault smoke founder $n" \
    '.data[0] | {address, chain: "amoy", chainId: 80002, created: (now | todate), key: .private_key, purpose: $p}' > "$f")
  stat -c '%a %n' "$f"; jq -r .address "$f"
done
```

  Founder 1's `evmWallet` is the deployer address, so the deployer submits the smoke pause and unpause as founder
  1's Polygon wallet and receives the refunds. Founders 2 and 3 use their own addresses as `evmWallet` and need no
  POL.

## Founders file

**Format.** The founders file is an array of `{signer, nodeWallet, evmWallet}`, sorted strictly ascending by
`signer`; the constructor rejects any other order. `nodeWallet` is a 32-byte hex value: either the Credits node
wallet public key of a test Credits wallet, or the placeholders `0x…01`, `0x…02`, `0x…03` written in full 64-digit
form.

**Two files:**

- `deploy/testnet-founders.json` is the **unfilled template**: placeholders with zero signers. `Deploy` refuses it
  with `founders file not filled`, and `test/Deploy.t.sol` reads it as that case. **Never overwrite it.**
- The filled file is `deploy/amoy-founders.json`. It is committed, holds addresses only, and is the default
  `FOUNDERS_FILE` of `deploy-testnet.sh`.

The deployed vault's founders are already in `deploy/amoy-founders.json`. To build it for new founder keys:

```bash
K=~/.config/credits-bridge/amoy
D=0x0c1560A87de2D35cb826c5f3473D0362e0E9F149
jq -n --arg d "$D" --arg a1 "$(jq -r .address $K/founder1.key)" --arg a2 "$(jq -r .address $K/founder2.key)" \
  --arg a3 "$(jq -r .address $K/founder3.key)" '[
  {signer: $a1, nodeWallet: "0x0000000000000000000000000000000000000000000000000000000000000001", evmWallet: $d},
  {signer: $a2, nodeWallet: "0x0000000000000000000000000000000000000000000000000000000000000002", evmWallet: $a2},
  {signer: $a3, nodeWallet: "0x0000000000000000000000000000000000000000000000000000000000000003", evmWallet: $a3}
] | sort_by(.signer | ascii_downcase)' > deploy/amoy-founders.json
git diff --stat deploy/testnet-founders.json   # must print nothing: the template is untouched
```

## Deploy

**Optional environment:**

- `FOUNDERS_FILE`: default `deploy/amoy-founders.json`.
- `USDC_ADDRESS`: an existing token. MockUsdc is deployed when it is unset, and the smoke run needs MockUsdc.
- `INITIAL_CAP`: default 10,000e6.
- `INITIAL_DAILY_CAP`: default 2,000e6.
- `CREDITS_CONTRACT`: a bytes32, default 0.

**Dry run by default.** Both scripts send nothing unless `BROADCAST=1` is set, exactly. Any other value (`true`,
`yes`, `DRY_RUN=…`) is still a dry run. Each script states its mode and fees on stderr.

**No tracing.** Both scripts refuse to run with shell tracing on (`bash -x`, `set -x`, `SHELLOPTS=xtrace`), because
tracing would print the key.

1. **Dry run (sends nothing).** Forge simulates against Amoy and writes `deploy/dryrun-deployment.json`, which is
   gitignored.

   ```bash
   DEPLOYER_KEY_FILE=<deployer JSON key file> FOUNDERS_FILE=deploy/amoy-founders.json script/deploy-testnet.sh
   ```

   Check the addresses and forge's "Estimated amount required", then run `rm deploy/dryrun-deployment.json`.

2. **Broadcast (only with the owner's explicit approval in the conversation).**

   ```bash
   BROADCAST=1 DEPLOYER_KEY_FILE=<deployer JSON key file> FOUNDERS_FILE=deploy/amoy-founders.json \
     POLYGONSCAN_API_KEY=<key> script/deploy-testnet.sh --slow --verify
   ```

   **Checks before sending.** The script checks that the key file has mode 600 and is outside the repository, and
   that the RPC answers chain id 80002. Then it `exec`s forge, with the key only in forge's environment.

   **What forge sends.** Forge deploys the four libraries through the CREATE2 deployer, links them, and deploys
   MockUsdc and the vault.

   **The record.** `Deploy.s.sol` reads the linked library addresses back from the vault's runtime code. It then
   writes `deploy/testnet-deployment.json` with `chainId`, `deployer`, `vault`, `usdc`, `usdcIsMock`, `deployBlock`,
   `libraries`, the founders, `cap`, `dailyCap`, `creditsContract`, ABI-encoded `constructorArgs` and `gitCommit`.

   **Re-runs are safe.** If a run stops halfway, run it again. Libraries already on chain at their CREATE2 address are
   reused, not deployed again.

3. **Verification.**

   - `POLYGONSCAN_API_KEY` is exported to forge as `ETHERSCAN_API_KEY`.
   - `--verify` verifies every contract of the broadcast, the four libraries included.
   - Since Etherscan API V2, a single etherscan.io key serves Amoy. Whether an old Polygonscan key still works is TO
     VERIFY.

   If something stays unverified, verify it by hand:

   ```bash
   J=deploy/testnet-deployment.json
   for l in VaultSigLib GasPoolLib PauseLib MigrationLib; do
     forge verify-contract --chain 80002 --watch "$(jq -r .libraries.$l $J)" "src/lib/$l.sol:$l"
   done
   forge verify-contract --chain 80002 --watch "$(jq -r .usdc $J)" src/mocks/MockUsdc.sol:MockUsdc
   forge verify-contract --chain 80002 --watch "$(jq -r .vault $J)" src/UsdcVault.sol:UsdcVault \
     --constructor-args "$(jq -r .constructorArgs $J)" \
     $(for l in VaultSigLib GasPoolLib PauseLib MigrationLib; do printf -- '--libraries src/lib/%s.sol:%s:%s ' $l $l "$(jq -r .libraries.$l $J)"; done)
   ```

4. **Exact deploy block.** `deployBlock` is the block forge simulated at, a lower bound of the real one. Set it from
   the vault's receipt. The comparison ignores case on both sides, and the step stops if no receipt matches:

   ```bash
   v=$(jq -r .vault deploy/testnet-deployment.json)
   b=$(jq -r --arg v "$v" '.receipts[] | select((.contractAddress // "" | ascii_downcase) == ($v | ascii_downcase)) | .blockNumber' \
     broadcast/Deploy.s.sol/80002/run-latest.json)
   [ -n "$b" ] || { echo "no receipt for the vault $v: deployBlock not changed" >&2; false; }
   jq --argjson b "$((b))" '.deployBlock = $b' deploy/testnet-deployment.json > deploy/t.json && mv deploy/t.json deploy/testnet-deployment.json
   ```

## Smoke

Needs `deploy/testnet-deployment.json` with `usdcIsMock: true`. Uses the same fee variables as the deploy. The
smoke run's default `GAS_MULTIPLIER` is 200 (see [Fees and gas limits](#fees-and-gas-limits)).

1. **Dry run (sends nothing):**
   `DEPLOYER_KEY_FILE=<deployer JSON key file> SMOKE_KEYS_DIR=~/.config/credits-bridge/amoy script/smoke-testnet.sh`
2. **Broadcast (only with the owner's explicit approval in the conversation):** the same command with `BROADCAST=1`
   in front and `--slow` at the end.

**What the deployer sends:**

1. `MockUsdc.mint(deployer, 100e6)` and `approve`.
2. The 100 tUSDC split over N deposits, each paying `currentGasFee()` (0.01 POL). These deposits fill the gas pool.
3. A kind-0 `claim` of 50e6 to the deployer, signed by founders 1 and 2. The withdrawal id is the block timestamp.
4. A check that the pool covers the expected refunds.
5. `pause`, signed by founder 3.
6. `unpause`, signed by founders 1 and 2.

**Why several deposits.** The vault refunds pause and unpause from its gas pool:
`min(gasUsed × price, maxRefundPerTx, pool, hourly room)`. The pool grows only through deposit fees of at most
`gasFee` = 0.01 POL each.

- `Smoke` sizes the pool for `(320,000 + 200,000) × max(GAS_PRICE_GWEI, tx.gasprice)`. These are the Amoy refund
  figures (245,600 and 154,020 gas) plus about 30%.
- With a new vault at 80 gwei, that means 5 deposits.
- `Smoke` refuses to pause when the pool is short, and refuses a price that would need more than 10 deposits (about
  192 gwei).
- The measured refunds are therefore `gasUsed × price`, not a pool limit. What remains in the pool stays in the
  vault as its gas reserve.

**Expected output** (new vault, 80 gwei max fee; the simulated gas and refund values vary):

```
deposit id      0
deposits        5
claim outcome   Paid
pool at pause   50000000000000000      (0.05 POL)
refunds needed  41600000000000000      (0.0416 POL)
pause refund    > 0
unpause refund  > 0
```

The vault must end with `paused() == false`. The deployer must hold 50 tUSDC more than before, and the vault 50
more.

**Where the real numbers are.**

- The printed gas and refunds come from forge's simulation, at the RPC's simulated gas price.
- The authoritative values are the receipts in `broadcast/Smoke.s.sol/80002/run-latest.json`, read from the two
  `Refunded(to, amount, ok)` events:

```bash
t=$(cast keccak "Refunded(address,uint256,bool)")
jq -r --arg t "$t" '.receipts[].logs[] | select(.topics[0] == $t) | .data' broadcast/Smoke.s.sol/80002/run-latest.json |
  while read -r d; do echo "amount=$(cast to-dec 0x${d:2:64}) ok=$(cast to-dec 0x${d:66:64})"; done
```

**Re-running.** The smoke pass can run again only 7 days after founder 3's last pause (`PAUSE_COOLDOWN`). For the
deployed vault, that is 7 days after 2026-12-09.

## Deployed

The first deployment ran on 2026-12-09 from commit `fab464e`, with the owner's approval. The record is
`deploy/testnet-deployment.json`, committed in `6bb4a38`. The founders file is `deploy/amoy-founders.json`.

| Contract | Address | Deploy tx |
|---|---|---|
| UsdcVault | `0x841Fd08C337a58aC05F9B6B6685399109a3A2D56` | `0xf346b5d6a92ff901bcaad0a8541cdb4052edee0b9e954081a50adb6cba8d327a` |
| MockUsdc (tUSDC) | `0x3Ee03899ac4daC8e685852104C153131B1B36bF6` | `0xf96cecf5c9cc37c12d1b70c34986c85c9111cd818f0d482822ab2868a8336558` |
| VaultSigLib | `0x9A5F5aBf93f27e83374EAB24CbC286e6C5f8432C` | `0xf7f6bf8ae284f63a575b8fcd7c228d26d49e13712dffa4e5b9d1aa538a74c048` |
| GasPoolLib | `0x987408Ad0210D07Ecc0a3456FfDc943B5062297c` | `0xd15ae9e1b496c0bb365c942f7c0525faac58358e4dd57d08877d2ca6e90a6ac8` |
| PauseLib | `0xF6b9064ffBF8077233F28BA0f25884C46427AD66` | `0xc88a1ddd7ee1708ba2ac0753f1d8b6ea65002b7d0c09d4f1a24a668715e48fe5` |
| MigrationLib | `0xbEca5b7A83dA4C5C30ab4328839dC73b604085d3` | `0x9e69522ee7eea9c5087364da03da74cbc156a1cfc03e9d5cf15b282c03bc0116` |

- **Vault deploy block:** 54,991,029.
- **Founder signers:** `0xaa0C2E4D792998BE4Bd30bE10C187aAE2bEeBDB1`, `0xEdcbf67e9b06c6B807c7CFd126DE79621F20eFCf`,
  `0xF6BDEC3e171b04e9acE3147542889f759C6DAEC1`. Founder 1's `evmWallet` is the deployer.
- **Cap and daily cap:** 10,000 and 2,000 tUSDC. `creditsContract` is 0.
- **Deploy cost:** 8,528,575 gas at an effective 60 gwei (base 30 + tip 30), about **0.51 POL**. It ran with a 110%
  gas multiplier; the vault used 6,166,141 gas against a 6,664,483 limit.

**Smoke run.** It passed after two workarounds, which are now the scripts' defaults: a 30 gwei tip, and a 200% gas
multiplier.

- **Failed attempt:** the first attempt's second deposit ran out of gas
  (`0x620a193b228bea2efce4476b8ccb3157d54d29606e615d03d95bce7b4c1c6f9d`, 137,973 of 138,203 gas, status 0).
- **Pause refund:** 0.014736 POL (245,600 gas × 60 gwei). Pause tx
  `0x80a80d0fda2462f581b9aa4cd82bf8548cc5eb97eec12b95c7c12d4eaa437979`, 318,874 gas used.
- **Unpause refund:** 0.0092412 POL (154,020 gas × 60 gwei). Unpause tx
  `0x03fa7f57e024fa556f279700a2d1ad65b9a5bfab8c96d7e3de0c3fff26be094e`, 196,383 gas used.
- **Claim:** `0xa6acfd55a79b797a91a136227e37aafad1c5eee8a01bd2a504a0587706b09bec`, 391,084 gas used.
- **Gas pool left:** 0.0160228 POL.
- **Deployer left:** 0.3065089 POL.
- **Next smoke pass:** possible only after the 7-day pause cooldown.

## Record

- Commit the filled `contracts/evm/deploy/amoy-founders.json` and `contracts/evm/deploy/testnet-deployment.json`.
  Both hold addresses only, no key.
- Never commit `broadcast/` or `cache/`. Both are gitignored, and `cache/` holds forge's "sensitive values".
- Never commit changes to the template `deploy/testnet-founders.json`.
- Add a knowledge note (Basic Memory project `credits`) with the vault, MockUsdc and library addresses, the tx
  hashes, the deploy block, the gas actually used, and the measured pause and unpause refunds (spec §16.1 step 11).

## Never

- Never use chainId 137 (Polygon PoS mainnet) or any mainnet RPC. `Deploy` and `Smoke` refuse any chain but 80002,
  and the shell scripts check the RPC's chain id.
- Never let a key reach a log, the shell history, a chat or a commit:
  - never put a key on a command line;
  - never `cat` a key file;
  - never trace the scripts (they refuse to run under `bash -x`, `set -x` or `SHELLOPTS=xtrace`).
- Never run with `BROADCAST=1` without the owner's explicit approval in the conversation.
