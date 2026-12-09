# Runbook: UsdcVault on Polygon Amoy (testnet)

Deploys the four vault libraries, `MockUsdc` (tUSDC, 6 decimals) and `UsdcVault` to Polygon Amoy (chainId 80002),
then runs one smoke pass: mint, deposits, claim, pause, unpause.

**The Deploy step and the Smoke step broadcast transactions when they run with `BROADCAST=1`. Run each of them only after the owner's explicit
approval in the conversation**, given after the agent has said what will be sent, from which address, and the
expected POL cost. Everything else here (keys, founders file, dry runs, which are the scripts' default) sends nothing.

All commands run from `contracts/evm/`.

## Prerequisites

- Foundry 1.10.x (measured with `forge Version: 1.10.1`, commit `7c15a1d`). Check with `forge --version`;
  `forge`, `cast` and `jq` must be on `PATH`.
- Dependencies installed as in `contracts/evm/README.md`, then `forge build` and `forge test` green.
- A Polygon Amoy RPC URL in `AMOY_RPC`, e.g. `export AMOY_RPC=https://polygon-amoy.drpc.org` (the free drpc plan
  times out on some calls; any Amoy RPC works). The scripts refuse an RPC whose chain id is not 80002.
- Test POL on the deployer address. The deployer is `0x0c1560A87de2D35cb826c5f3473D0362e0E9F149`, already funded
  with 0.95 test POL. Deploy plus smoke costs about 0.78 POL at 80 gwei (see Measured cost). More test POL comes from the Polygon Amoy faucet; its requirements are TO VERIFY
  (spec §13.2 item 12).
- The owner's OK for the deployer address and for spending its test POL.
- The CREATE2 deployer `0x4e59b44847b379578588920ca78fbf26c0b4956c` exists on Amoy (checked 2026-12-09). Forge uses
  it to deploy the linked libraries.

### Measured cost

Measured on 2026-12-09 on a local anvil at chainId 80002, running the two scripts below with `BROADCAST=1`. Gas is the
receipt `gasUsed`. The smoke run was sent at exactly 80 gwei (`--legacy`).

| Step | Transactions | Gas used | POL at 80 gwei |
|---|---|---:|---:|
| Libraries (VaultSigLib, GasPoolLib, PauseLib, MigrationLib) | 4 (CREATE2) | 1,856,180 | 0.1485 |
| MockUsdc | 1 | 499,534 | 0.0400 |
| UsdcVault | 1 | 6,058,537 | 0.4847 |
| **Deploy total** | 6 | **8,414,251** | **0.6731** |
| Smoke: mint, approve, 4 deposits, claim, pause, unpause | 9 | 1,196,463 | 0.0957 |
| Smoke: gas-pool fees (4 deposits x 0.01) | | | +0.0400 |
| Smoke: refunds received (pause 205,280 gas, unpause 108,660 gas, both x 80 gwei) | | | -0.0251 |
| **Smoke net** (balance difference measured on anvil) | | | **0.1106** |
| **Deploy + smoke** | 15 | | **0.7837** |

**Why the smoke run makes several deposits.** The vault refunds pause and unpause from its gas pool:
`min(gasUsed x price, maxRefundPerTx, pool, hourly room)`. The pool is fed only by deposit fees of at most
`gasFee` = 0.01 POL each. At 80 gwei the two refunds need about 0.025 POL, so one deposit would let the pause empty
the pool, and the unpause would get nothing. `Smoke` therefore sizes the pool before pausing, for
`(300,000 + 160,000) x max(GAS_PRICE_GWEI, tx.gasprice)`. That is 4 deposits at 80 gwei, 2 at 30 gwei and 5 at
100 gwei. Smoke refuses to pause when the pool is below that amount, and refuses a price that would need more than 10
deposits (about 217 gwei). The refunds it measures are therefore `gasUsed x price`, not a pool limit. The POL left in
the pool (0.0149 at 80 gwei) stays in the vault as its gas reserve.

Estimates at other prices (the same gas; deposits 2 or 5; refunds 313,940 gas x price):

| Gas price | Deploy | Smoke net | Total | Fits in 0.95 POL |
|---|---:|---:|---:|---|
| 30 gwei | 0.2524 | about 0.041 | about 0.29 | yes |
| 80 gwei | 0.6731 | 0.1106 (measured) | 0.7837 | yes, about 0.17 left |
| 100 gwei | 0.8414 | about 0.148 | about 0.99 | **no** |

**Gas-limit reservation.** Before each transaction the node needs `gasLimit x maxFeePerGas` in the balance. Forge's
default gas limit is 130% of the estimate; with `--gas-estimate-multiplier 110`, the vault transaction's limit is
6,664,390 gas.

- At 80 gwei it reserves 0.5332 POL, and 0.7615 POL is left at that point: it passes.
- At 100 gwei with the default 130%, it would need about 0.79 POL with only about 0.71 left: it is refused.

**Rules.**

- Deploy with `--gas-estimate-multiplier 110 --with-gas-price 80gwei`, and smoke with `GAS_PRICE_GWEI=80` (at most
  80).
- On 2026-12-09, `cast gas-price` on Amoy answered about 80 gwei.
- If the network asks more than 80 gwei, wait, or top up from the faucet first.

## Keys

Keys live in `~/.config/credits-bridge/amoy/`, mode 600, never in any repository, never printed, never pasted into a
chat, a log or a commit. Creating them needs the owner's OK; it sends nothing.

- **Deployer:** the existing JSON key file of `0x0c1560A87de2D35cb826c5f3473D0362e0E9F149`. It has mode 600 and is
  kept outside the repository, with the fields `address, chain, chainId, created, key, purpose`. The scripts accept
  this JSON (they use the `key` field) or a raw hex key file.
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

  The founder 1 `evmWallet` is the deployer address, so the deployer submits the smoke pause and unpause as founder
  1's Polygon wallet and gets the refunds. Founders 2 and 3 use their own addresses as `evmWallet` and need no POL.

## Founders file

`deploy/testnet-founders.json` is an array of `{signer, nodeWallet, evmWallet}`, sorted strictly ascending by
`signer`; the constructor rejects any other order. `nodeWallet` is a 32-byte hex value: the Credits node wallet
public key of a test Credits wallet, or the placeholders `0x…01`, `0x…02`, `0x…03` written in full 64-digit form.
The committed file holds those placeholders with zero signers; `Deploy` refuses it with `founders file not filled`.
Fill it in:

```bash
K=~/.config/credits-bridge/amoy
D=0x0c1560A87de2D35cb826c5f3473D0362e0E9F149
jq -n --arg d "$D" --arg a1 "$(jq -r .address $K/founder1.key)" --arg a2 "$(jq -r .address $K/founder2.key)" \
  --arg a3 "$(jq -r .address $K/founder3.key)" '[
  {signer: $a1, nodeWallet: "0x0000000000000000000000000000000000000000000000000000000000000001", evmWallet: $d},
  {signer: $a2, nodeWallet: "0x0000000000000000000000000000000000000000000000000000000000000002", evmWallet: $a2},
  {signer: $a3, nodeWallet: "0x0000000000000000000000000000000000000000000000000000000000000003", evmWallet: $a3}
] | sort_by(.signer | ascii_downcase)' > deploy/testnet-founders.json
```

## Deploy

Optional environment: `USDC_ADDRESS` (an existing token; MockUsdc is deployed when unset, and the smoke run needs
MockUsdc), `INITIAL_CAP` (default 10,000e6), `INITIAL_DAILY_CAP` (default 2,000e6), `CREDITS_CONTRACT` (bytes32,
default 0).

Both scripts are **dry runs by default**. They send nothing unless `BROADCAST=1` is set, exactly; any other value
(`true`, `yes`, `DRY_RUN=…`) is still a dry run. Each script states on stderr which mode it is in. Both refuse to
run with shell tracing on (`bash -x`, `set -x`, `SHELLOPTS=xtrace`), because tracing would print the key.

1. **Dry run (sends nothing):** forge simulates against Amoy and writes `deploy/dryrun-deployment.json` (gitignored).

   ```bash
   DEPLOYER_KEY_FILE=<deployer JSON key file> script/deploy-testnet.sh \
     --gas-estimate-multiplier 110 --with-gas-price 80gwei
   ```

   Check the addresses and forge's "Estimated amount required", then `rm deploy/dryrun-deployment.json`.

2. **Broadcast (only with the owner's explicit approval in the conversation):**

   ```bash
   BROADCAST=1 DEPLOYER_KEY_FILE=<deployer JSON key file> POLYGONSCAN_API_KEY=<key> script/deploy-testnet.sh \
     --gas-estimate-multiplier 110 --with-gas-price 80gwei --slow --verify
   ```

   The script checks that the key file has mode 600 and is outside the repository, and that the RPC answers chain id
   80002. Then it `exec`s forge, with the key only in forge's environment. Forge deploys the four libraries through
   the CREATE2 deployer, links them, and deploys MockUsdc and the vault. `Deploy.s.sol` reads the linked library
   addresses back from the vault's runtime code and writes `deploy/testnet-deployment.json`, which holds `chainId`,
   `deployer`, `vault`, `usdc`, `usdcIsMock`, `deployBlock`, `libraries`, the founders, `cap`, `dailyCap`,
   `creditsContract`, ABI-encoded `constructorArgs` and `gitCommit`.

   If a run stops halfway, run it again. Libraries already on chain at their CREATE2 address are reused, not
   deployed again (checked on anvil).

3. **Verification:** `POLYGONSCAN_API_KEY` is exported to forge as `ETHERSCAN_API_KEY`, and `--verify` verifies
   every contract of the broadcast, the four libraries included. Since Etherscan API V2, a single etherscan.io key
   serves Amoy; whether an old Polygonscan key still works is TO VERIFY. If something stays unverified, verify by
   hand:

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

4. **Exact deploy block:** `deployBlock` is the block forge simulated at, a lower bound of the real one. Set it from
   the vault's receipt:

   ```bash
   v=$(jq -r .vault deploy/testnet-deployment.json | tr 'A-F' 'a-f')
   b=$(jq -r --arg v "$v" '.receipts[] | select(.contractAddress == $v) | .blockNumber' broadcast/Deploy.s.sol/80002/run-latest.json)
   jq --argjson b "$((b))" '.deployBlock = $b' deploy/testnet-deployment.json > deploy/t.json && mv deploy/t.json deploy/testnet-deployment.json
   ```

## Smoke

Needs `deploy/testnet-deployment.json` with `usdcIsMock: true`. `GAS_PRICE_GWEI` (default 80) is passed to forge as
`--with-gas-price`, and the gas pool is sized for it. Do not also pass `--with-gas-price`.

1. **Dry run (sends nothing):**
   `DEPLOYER_KEY_FILE=<deployer JSON key file> SMOKE_KEYS_DIR=~/.config/credits-bridge/amoy GAS_PRICE_GWEI=80 script/smoke-testnet.sh`
2. **Broadcast (only with the owner's explicit approval in the conversation):** the same command with `BROADCAST=1`
   in front and `--slow` at the end.

What the deployer sends:

1. `MockUsdc.mint(deployer, 100e6)` and `approve`.
2. The 100 tUSDC split over N deposits, each with `currentGasFee()` (0.01 POL); N = 4 at 80 gwei. These fill the gas
   pool.
3. A kind-0 `claim` of 50e6 to the deployer, with withdrawal id = block timestamp, signed by founders 1 and 2.
4. A check that the pool covers the expected refunds.
5. `pause`, signed by founder 3.
6. `unpause`, signed by founders 1 and 2.

Expected output (anvil, `BROADCAST=1`, 80 gwei; the simulated gas and refund values vary):

```
deposit id      0
deposits        4
claim outcome   Paid
pool at pause   40000000000000000      (0.04 POL)
refunds needed  36800000000000000      (0.0368 POL)
pause refund    > 0
unpause refund  > 0
```

The vault must end with `paused() == false`, and with 50 tUSDC held by the deployer and 50 by the vault.

**Where the real numbers are.** The printed gas and refunds come from forge's simulation, which runs at the RPC's
simulated gas price, not at `GAS_PRICE_GWEI`. The authoritative values are in the receipts in
`broadcast/Smoke.s.sol/80002/run-latest.json`. Take the two `Refunded(to, amount, ok)` events: on anvil at 80 gwei
they were 0.0164224 and 0.0086928 POL, both `ok = true`, exactly `gasUsed x 80 gwei`. Read them with:

```bash
t=$(cast keccak "Refunded(address,uint256,bool)")
jq -r --arg t "$t" '.receipts[].logs[] | select(.topics[0] == $t) | .data' broadcast/Smoke.s.sol/80002/run-latest.json |
  while read -r d; do echo "amount=$(cast to-dec 0x${d:2:64}) ok=$(cast to-dec 0x${d:66:64})"; done
```

The smoke pass can run again only after `PAUSE_COOLDOWN` (7 days), because founder 3 has just paused.

## Record

- Commit `contracts/evm/deploy/testnet-founders.json` and `contracts/evm/deploy/testnet-deployment.json` (addresses
  only; no key is in either file). Never commit `broadcast/` or `cache/`: both are gitignored, and `cache/` holds
  forge's "sensitive values".
- Add a knowledge note (Basic Memory project `credits`) with the vault, MockUsdc and library addresses, the tx
  hashes, the deploy block, the gas actually used, and the measured pause and unpause refunds (spec §16.1 step 11).

## Never

- Never use chainId 137 (Polygon PoS mainnet) or any mainnet RPC. `Deploy` and `Smoke` refuse any chain but 80002,
  and the shell scripts check the RPC's chain id.
- Never let a key reach a log, the shell history, a chat or a commit. Never put a key on a command line, never
  `cat` a key file, and never trace the scripts: they refuse to run under `bash -x`, `set -x` or
  `SHELLOPTS=xtrace`.
- No `BROADCAST=1` without the owner's explicit approval in the conversation.
