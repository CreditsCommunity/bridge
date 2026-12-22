# Relayer

The USDC bridge relayer: a separate Go process that runs next to a Credits node.
Plan: `docs/superpowers/plans/2026-12-11-relayer.md`. Spec: `docs/spec.md`.

Go module `github.com/CreditsCommunity/bridge/relayer`, Go 1.22.

## Build

| Target | What it does |
| --- | --- |
| `make gen` | Fetches the Thrift IDL and generates the Go stubs (below). |
| `make test` | `go vet ./...` and `go test ./...`. |
| `make build` | Static binary into `bin/` (`CGO_ENABLED=0 -trimpath -buildvcs=false`). |
| `make vectors` | Regenerates test vectors (no generators yet). |

CI (`.github/workflows/relayer.yml`) runs `make -C relayer gen test`.

## Thrift generation

The Go stubs in `internal/credits/gen/{api,general,apidiag}` are generated at
build time and never committed (git-ignored). `make gen` needs the `thrift`
compiler **0.19.0** on `PATH` (it fails on any other version; Ubuntu 24.04
ships it as `thrift-compiler`) and network access to GitHub.

`scripts/fetch-idl.sh` fetches `CreditsCommunity/thrift-interface-definitions`
at commit `0b6e6d0d357af8c38ea39256593bfee73187846c` into `.idl/` (git-ignored)
and fails if the checked-out commit differs.

`make gen` also generates the executor services (`executor.thrift`, `apiexec.thrift`; the same commit, and equal
to what the node pins) into `internal/archive/gen/`, git-ignored.

IDL patches: one. In `executor.thrift`, `map<general.Address, binary>` is renamed to `map<binary, binary>` (same
wire format): the Go generator emits code that does not compile for a map keyed by that typedef. The script
patches only the `.idl/` copy; a rename of an identifier would keep the wire format too, as binary encoding uses
field ids.

## Dependencies

`go.mod` pins every library of the plan's Tech Stack. `internal/deps/deps.go`
holds blank imports of them so that tasks developed in parallel never edit
`go.mod`; it is removed when the real imports exist (Task 33).

<!-- Later tasks add their sections below (configuration, keys, operation, claim page, e2e). -->

## Amounts and periods

`internal/units` holds csUSDC (`CsUSDC`, also `Price`) and CS (`CS`) as integers in units of 10^-6; decimals are
parsed by hand, with no float and no exponent, and printed with 6 decimals. The node's `Amount` can carry up to
18 decimals: `CSFromAmount` and `CS.WholeCS` round towards minus infinity. `internal/period` derives hour, day,
epoch and slot from block times in milliseconds; epochs are 7 days (168 slots) from the genesis `t0`, and the
epoch is 0 before `t0`, as in the contracts. Values that do not fit panic instead of wrapping.

## Configuration

One TOML file; `config.example.toml` lists every key with its default. An
unknown key is an error. `registry`, `bonds`, `polygon_wallet`, the node and
Polygon key files and the directories are required; the other eight contract
keys and `vault` stay empty until they are deployed. All key files must be
inside `keys.dir`, which must be outside the node's data directory and outside
the published directories. `polygon_wallet` must differ from the signing key's
address.

## Process and key isolation

The node's contract executor runs code deployed by third parties, so the node's
process and files are not a place for relayer keys.

Set up:

```sh
useradd --system --home-dir /var/lib/credits-relayer --shell /usr/sbin/nologin credits-relayer
install -d -o credits-relayer -g credits-relayer -m 0755 /var/lib/credits-relayer
install -d -o credits-relayer -g credits-relayer -m 0700 /var/lib/credits-relayer/keys
install -d -o credits-relayer -g credits-relayer -m 0700 /var/lib/credits-relayer/db
```

- Run the relayer as this dedicated user, never as root or as the node's user.
- Keep every key in the `keys.dir` directory: mode `0700`, every key file
  `0600`, both owned by `credits-relayer`. It is never in or under the node's
  data directory and never readable by the node's user.
- The node wallet key is the node's own key (D14). The relayer keeps its own
  `0600` copy in its key directory (`credits.node_key_file`), in the format of
  `NodePrivate.txt`. Copy it as root with
  `install -o credits-relayer -g credits-relayer -m 0600 <NodePrivate.txt> /var/lib/credits-relayer/keys/node.key`.
- The Polygon signing key and the submitter key exist only in the key
  directory. Each file holds the secret as 64 hex digits.

The relayer checks this at start and refuses to run, naming the broken rule:

- the process is root, the `keys.node_user` user, or the owner of
  `keys.node_data_dir`;
- `keys.dir` is not a `0700` directory of the relayer user, or lies inside
  `keys.node_data_dir`;
- a key file is not inside `keys.dir`, is a symlink or not a regular file, gives
  any access to group or others, or has another owner.

Symlinked directories are followed before these checks. Key file paths must be
clean absolute paths (no `.` or `..`). The relayer user must be able to `stat`
`keys.node_data_dir` (search permission on its parent directories), otherwise
it refuses to start. `keys.insecure_same_user` lifts only the two "node's user"
rules and is allowed on the development chain (31337) only.

Systemd unit, `/etc/systemd/system/credits-relayer.service`:

```ini
[Unit]
Description=Credits USDC bridge relayer
After=network-online.target
Wants=network-online.target

[Service]
User=credits-relayer
Group=credits-relayer
ExecStart=/usr/local/bin/relayer run -config /etc/credits-relayer/config.toml
Restart=on-failure
RestartSec=10
UMask=0077
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
# The store, the control socket and the published files; the keys stay read-only.
ReadWritePaths=/var/lib/credits-relayer
ReadOnlyPaths=/var/lib/credits-relayer/keys

[Install]
WantedBy=multi-user.target
```

If `publish.dir` or `store.path` is elsewhere, list those directories in
`ReadWritePaths=` and nothing else. If the node's data directory is under
`/home` or `/root`, `ProtectHome=yes` hides it and the start check fails: use
`ProtectHome=read-only` there.
## Certificates

`internal/cert` is the catalogue of the 21 certificates: their canonical `relay` texts, payloads, keys, struct
hashes and digests, thresholds and targets, checked against `contracts/credits/src/lib/Cert.java`,
`testvectors/certs.json` and the `signerset-*` vectors of `testvectors/eip712.json`. A `Fact` comes from a
builder or from `Parse` (for a peer's file or a node's answer); both refuse what is not canonical, and the methods
of a `Fact` panic on one made any other way.

`Participation` keeps the entry order of the source contract (the members of its copy first) and takes its counts as
they are, `done` above `expected` included (Rewards clamps it); the other payload lists are sorted by the builder. `Targets` is empty for a flag pair or participation source that no contract takes.


## Credits transactions

`internal/credits/tx.go` builds and signs the node's `api.Transaction` with the node wallet key: contract calls
(`NewCall`), getters (`NewGetter`, unsigned and free), CS transfers with and without a text user field (a contract's
`payable` is reached only by the one with text), and, for the end-to-end tests, delegations and deploys. Amounts are
integers (`units.CS`); only the max fee is encoded from a float, as the node does.

`internal/credits/testdata/tx_vectors.json` holds the signed bytes, signatures and encodings that the node's own
`ci/testnet` scripts produce for a fixed test seed; the file records the node commit. The CI job `tx-vectors`
regenerates it from that commit and fails on any difference. To regenerate it by hand (nothing is sent anywhere),
in a virtual environment with `thriftpy2`, `base58` and `pynacl`:

```sh
git clone https://github.com/CreditsCommunity/node.git <node>   # then check out the commit of the CI job
git -C <node> submodule update --init third-party/thrift-interface-definitions
python3 scripts/gen_tx_vectors.py <node>
```
## Store

`internal/store` is one bbolt file (`store.path`) with everything the relayer signed and sent, its cursors and its
archive. It is what keeps the relayer from signing two different facts for one key, so:

- Its directory must be `0700` and the file `0600`, both owned by the relayer user; missing ones are created so,
  and anything looser is refused. The install above
  creates `/var/lib/credits-relayer/db` for it (`path = "/var/lib/credits-relayer/db/store.db"`).
- A record is synced before the relayer signs or sends; a failed write stops the store until a restart.
- A recorded value is not replaced by another one, with two exceptions. A `Pause` (`RecordPauseSig`, per signer key
  and nonce) is replaced once its recorded deadline has passed in Polygon time, because its nonce moves on chain only
  when it is applied; a nonce below a recorded one is refused. An archived record (`PutRecord`) that is not yet final,
  that is not `creditsConfirmations` deep, is replaced, because its block may be; a final one never changes. Nothing
  is to be signed from, or served to peers from, a record that is not final.
- A damaged or empty file is refused at start. Never delete the store, or restore an older copy of it, to get past
  an error: a relayer that forgot what it signed can sign a second fact for one key and lose its bond.
- One process at a time (`ErrLocked`). A store recorded for another chain, vault, Registry or node wallet is
  refused.

## Credits node client

`credits.Node` (`internal/credits/node.go`, `chain.go`) talks to the operator's own node: `Dial(addr, timeout)`, then
the reads of `credits.Chain`, `Read` and `ReadSigned` for getters, and `Send` for transactions. `timeout` bounds each
socket read, so it must be longer than the time the node takes to run a transaction. The end of the context closes the
connection of the call in progress.

- **Unknown outcome.** A transaction that was handed to the node and got no clear answer (lost connection, timeout,
  cancellation, "in progress" for 120 s) is an `*OutcomeUnknownError` (`ErrOutcomeUnknown`): it may have landed. It is
  never reported as a refusal. `Send` reads the inner id from the node before every attempt, and after "in progress" it
  resends only while the node still gives the same id, so at most one copy can land.
- **Max fee.** The node's 16-bit encoding is coarse. A transaction whose max fee decodes below 0.03 CS is refused
  before it is sent. This includes a configured `9.99999` (encoded as 0) and also exactly `0.03` (encoded as 0.02998);
  the default `0.1` is accepted.
- **Getters.** A getter that throws answers with a text value starting `Credits Node error:`; this is
  `ErrGetterFailed`, never data. `ReadSigned` is paid and is only for the getters that read the block time.
- **History.** `ContractTxs` gives each row's kind (call, deploy, transfer, state), target, amount, user fields and
  outcome. A call succeeded only if `Succeeded()`: `State` success with `StateTx`, the transaction in whose block the
  contract's state changed (count the depth from it, not from the call). The state row of the chain wins over what the
  node holds in memory (it turns "pending" into "failed" after about 100 blocks); `ContractTxs` applies it when both
  rows are in one page, so a reader of several pages matches `StartTx` itself. A row that its sender made unreadable
  or over 128 KiB is `Malformed`: of no known kind, without method or arguments, and it does not fail the page. A
  state row that the contract did not write is of no known kind either. `SendResult.StateID` is the state transaction
  of a call that was sent.
- **Answers** are bounded (32 MiB, 2^18 elements or bytes per list or string, 128 levels of nesting) and checked;
  `Blocks` returns the blocks from `from` downwards, `ContractTxs` the newest transactions first, at most 100 each.
## Polygon sources

`internal/evm` reads Polygon through at least 2 RPC providers (`polygon.rpc`); what it returns is what gets minted.
Only blocks up to the lowest `finalized` one are read, never `latest`, and every source must agree on block hashes,
logs and call results. `ErrDisagree` (also matched by `ErrBadData`, an answer that cannot be true) is the alarm;
`ErrUnavailable` means a source did not answer and nothing was concluded. Log index numbers only order the logs and
are not compared. Errors name the provider's host, never the URL (it may carry an API key) or the provider's message;
redirects are not followed, so configure the final URL. Each provider must report block headers whose hash matches
their fields.

## Block watch

`credits.Watch` (`internal/credits/blockwatch.go`) decides whether a fact read from Credits may be signed (spec
§7.4). `Update` runs once per cycle; `Health.SafeToSign(seq)` is true only when

- the node is synced: its last block time is within 60 s of the wall clock, either way, and `currRound` is 0 to 3
  rounds ahead of its last block;
- block `seq` is at least `credits.confirmations` deep;
- the last uncertain block is more than `proofDepth = max(100, 10 x confirmations)` blocks behind.

The API has no uncertain-block signal, so the watch stores the hashes of the newest
`proofDepth + 2 x confirmations` blocks and re-checks the newest `2 x confirmations` each cycle. A changed hash,
a broken `prevHash` link or a head that went backwards is an uncertain block. So is every stretch that was not
watched: the first start, a stop of more than `proofDepth` blocks and a gap in the stored hashes mark the current
head. **Expect no signature for `proofDepth` blocks (100 blocks, about 2 minutes) after those.** The mark is in
the store and survives restarts. A failed `Update` gives no usable `Health`, and any earlier one stops being safe.

## Fault injection and clock

`internal/faults` makes a relayer misbehave on purpose in tests. Only a binary built with `-tags faults` can do
it: without the tag `Has` is constant false whatever `RELAYER_FAULTS` holds, and the parser is not in the build.
**Never run a binary built with the tag on a real chain.**

`RELAYER_FAULTS` is a comma-separated list of `name[=arg]`; an argument may hold commas up to the next fault name.
An unknown name, a bad argument or a fault given twice is an error.

| Name | Argument | The relayer |
| --- | --- | --- |
| `wrong-mint` | | signs `Mint` with the amount + 1 unit |
| `false-claim` | none or `collude` (a shared false claim) | signs a false claim |
| `false-cert` | a certificate type name | signs a false fact of that type |
| `withhold` | `all` or a list of type names | signs and submits nothing of those types |
| `no-https` | | publishes nothing over HTTP (peers must use `post`) |
| `drop-copy` | a contract that holds the signer set | never submits `SignerSet` to it |
| `divergent-digest` | | publishes a diverging digest |
| `spurious-pause` | | pauses without a reason |
| `crash-after-store` | an action | crashes after storing it |
| `offline` | | does nothing |

`internal/clock` is the wall clock (`System`, or `Fake` with `Advance` in tests). Periods and deadlines come
from block time, not from it.

CI runs the tests twice: without the tag and with `-tags faults`.
## Vault reader and submitter

`evm.VaultReader` reads `UsdcVault` through every source at a finalized block number, as above. `ClaimEvents` rebuilds
each claim from the calldata of a `claim` sent to the vault, or from `queued(index)`; a kind 0 claim made through
another contract is rebuilt from its event, a kind 1 one stays unknown.

`evm.Submitter` sends the signed vault updates, and the migration claims, from the submitter account, which pays the
gas in POL. Before anything is sent it checks the signatures (sorted signers; a majority for a signer set), simulates
the call and refuses one that reverts.

Cost of one transaction:

| Kind | Gas at most | Price at most | POL at most |
|---|---|---|---|
| `pause` | 3,500,000 (a pause is about 270,000; 2.8M when it also applies a pending 64-entry whitelist) | 2,000 gwei | 7 |
| every other | 16,000,000 (`updateSigners` with 64 new signers executes about 12.5M) | 500 gwei (the vault's initial `maxRefundGasPrice`) | 8 |

While the network asks more than the cap of a kind, nothing of that kind is sent. The price is the network's plus a
fifth, never below 30 gwei. A pause above the gas pool's `maxRefundGasPrice` is refunded only in part, and the
submitter's balance must cover gas times price: keep more POL than `min_submitter_pol` if a pause must pass at a high
price (a 270,000 gas pause at 2,000 gwei costs 0.54 POL, and about 0.71 POL must be on the account).

Pending transactions. A `pause` takes the first nonce not yet mined and replaces what waits there, raising the price by
a tenth at least (and doubling it while a source answers "underpriced"). Any other kind replaces only its own
transaction for the same update, after 3 minutes, and otherwise queues behind; it never replaces a pause. A send with no
clear answer is a `*SendUnknownError` carrying every hash sent for that nonce, since any of them may be mined: it is
never reported as a failure. What was sent is kept by a `SentLog`, in memory for now: after a restart only the chain's
latest and pending nonces are known, so a pause still replaces the first pending transaction (finding the price it
needs by doubling), while other kinds queue behind whatever is pending.

The ABI in `internal/evm/vaultabi/vault.json` is generated from `contracts/evm` with `make -C relayer abi` (forge and
`jq`, with the libraries of [contracts/evm](../contracts/evm/README.md) installed); the CI job `vault-abi` regenerates
it and fails on any difference.

## Source archive and replay

`internal/archive` keeps the records of the source contracts (burns, credits, debits, mint orders, false claims;
also Tally's digests and Registry's signer sets). A record is kept at first sight as **not final** and is never
served, published or signed until the block of first sight (from a replay: the block of the state the creating call
wrote) is `confirmations` deep and the record is unchanged. Final records go to `archive/<source>/<id>.json`.

A record that left its contract is accepted only from a **replay**: the deployed byte code, run again on the
contract's whole history. A peer's copy never replaces it. The replay stops with an error, and nothing is taken
from it, when

- the history does not start at the deploy (`archive-gap`: the node does not hold the whole chain);
- a row is unreadable or unknown, a state row has no call, or a call has two outcomes;
- a call that succeeded on chain fails in the replay, or a replayed record or snapshot differs from the
  contract's, from the archived one or (for `Rebuild`) from a peer's (`rebuild-mismatch`);
- the byte code does not hash to `replay.classes`.

A call without a state row stops the replay before it, unless the node gives it as failed and it is more than
200 blocks old. Calls that failed on chain are executed and their result is discarded. Checkpoints (every 1,000
transactions, the last 8 per contract) are kept only when their newest snapshot equals the contract's snapshot of
that hour.

**Configuration** (`[replay]`, needed once all ten contracts are linked): the community contract executor jar at
the version your node pins, its JDK 11, a free loopback port, and `classes`: for token, mint, custody and exchange
the `sha256_classes` that `contracts/credits/tools/build.py` writes to `report.json` for your build of the deployed
contracts (`verify_deploy.py` checks the same build against the chain). The pointer source of a contract names only
the hash of the `.java`, so the relayer compares byte code with your build and does not compile.

**The executor process** runs as the relayer user, in its own process group, killed with the relayer, with no
inherited environment, a temporary working directory, a 768 MB heap, CPU, file size and descriptor limits. Without
root it is confined by Linux Landlock:

- files: read and execute the JDK, `contract-executor.jar` and `sc-api-support.jar` (a fixed list, not the jar's
  manifest; each a regular file that does not lead out of the jar's directory; a manifest asking for another
  library stops the start), `/usr`, `/lib`, `/proc` and a few files a JVM reads under `/etc`; write only its
  working directory. No grant may be, lie in or contain a private or a served path (`config.PrivatePaths`,
  `ServedPaths`: keys, node data, store, TLS key, control socket, console token, published files and claim page),
  links followed, or the executor does not start;
- unix sockets: a seccomp filter refuses them (and any datagram socket pair, and io_uring), so the executor
  cannot reach the control socket or another local service; amd64 and arm64 only;
- TCP (kernel 6.7 or later): it may only listen on `replay.port` and connect to the port of the relayer's stub
  of the node.

**Without Landlock** (kernel before 5.13, or Landlock disabled) the executor does not run, so no record is taken
from a replay, unless `replay.allow_unconfined = true`; then it runs unconfined and raises the alarm
`replay-unconfined`. With Landlock but no TCP rules (before 6.7) it runs with the files confined and the same
alarm.

Not covered, and left to the operator: Landlock TCP rules name ports, not addresses, so a host elsewhere could be
reached on the stub's port number; UDP is not restricted; any local user can connect to
`replay.port` while a replay runs (the executor has no authentication). An egress firewall rule for the relayer
user and a relayer host without other users close these. The relayer checks that the listener on the port is its
own process and bound to the loopback address only, which needs the community executor
(`contract.executor.host`).

The wiring gives the replayer the paths to keep away (`archive.WithProtected(archive.ProtectedPaths(cfg))`);
without `keys.dir` among them it starts no executor.

**Tests.** `go test ./internal/archive` uses fakes for the chain, the contract and the executor. The replay of the
real contracts on a real executor is `go test -tags replay` on histories from `scripts/gen_replay_history.py`
(CI job `replay`); without `REPLAY_HISTORY`, `REPLAY_JAR` and `REPLAY_JDK` it is skipped. Do not run it on a host
that holds a node's keys.

## End-to-end test tools

For tests only; none of them is part of a relayer build.

`e2e/harnessnode/server.py` is the part of a Credits node's API the relayer uses, over one contract executor:

    python3 e2e/harnessnode/server.py --port 9090 --jar community=contract-executor.jar --jdk JDK_DIR \
        --fund WALLET_B58=1000000 [--block-ms 1260] [--history 200] [--host 127.0.0.1]

It needs a CreditsCommunity/node checkout (`$CREDITS_NODE`, or `node/` at the repository root), `thriftpy2`, `pynacl`
and `base58`. It checks signatures and inner ids, charges fees, keeps hash-chained blocks and answers as the node does.
Two answers to remember: a signed call that throws is status 1 `call to contract failed`, without the exception text;
a getter (`forgetNewState`) that throws is status 0 with the exception's message as its value, and reading the block
time throws in a getter (`Credits Node error: Failure: `). Why a call failed is in the node's log. Every wallet with at least 500,000 CS of incoming
delegations is real trusted in every block. It is one producer without forks, with a constant execution fee, and it
records the state of a call of block N in block N+1.

`e2e/rpcproxy` is an `http.Handler` in front of Anvil: `New(upstream, finalityLag)` answers the tag `finalized` as
`latest - finalityLag`; `SetFault(DropDepositLog{ID} | AlterDepositLog{ID} | AlterBlockHash{N})` makes this source
lie (the altered block is consistent in itself), `ClearFaults()` ends it.
**Run Anvil with `--hardfork cancun`**, as Polygon: the relayer's go-ethereum does not hash the `requestsHash` of a
Prague header and refuses every such block.

`e2e/deploy10.py wave1|wave2 --api HOST:PORT --deployer-key FILE --consts USDC_TOKEN=0x... [K=V ...]` deploys the ten
contracts (wave 2 also needs `REGISTRY_KEY`), verifies each with `verify_deploy.py` and prints the addresses as JSON.
Before it reads the key or sends anything it asks the node's `SyncStateGet` and goes on only when `lastBlock` is at
most 5,000,000 (a test network starts from 0, mainnet is far above): an error or no value refuses too. It also refuses
chain id 137, a public API address and, by name, this host's mainnet node 172.17.0.2. The key file has the format of the node's `NodePrivate.txt` and mode 0600.

Tests (CI job `harness-node`; the executor ones are not run on a shared machine):

    python3 -m pytest e2e/harnessnode                                   # HARNESS_JAR, HARNESS_JDK for the contracts
    go test ./e2e/rpcproxy                                              # anvil on PATH for TestProxyOnAnvil
    HARNESS_JAR=... HARNESS_JDK=... go test -tags e2enode ./e2e/harnessnode
## Publishing and peers

`internal/publish` writes the relayer's public files, serves them, and reads those of its peers. This is the
relayer's only surface on the network.

- **Files** live under `<publish.dir>/<chainId>/<registry base58>/`: `claims/<id>.json`, `claims/index.json` (the
  highest 2,048 ids), `withdrawals/<id>.json`, `certs/<type>/<key>.json`, `archive/<source>/<id>.json` and
  `archive/<source>/roots/<bucket>.json` (sources `burns`, `credits`, `debits`, `orders`, `falseclaims`, `digests`,
  `signersets`, `withdrawals`), `digests/<period>.json`, `updates/<kind>-<nonce>.json`, `evidence/<atMs>.json`,
  `status.json` and `relayers.json`. Writes are atomic.
- **Server.** `GET` and `HEAD` only, CORS `*`, no listing. Only these names and, under `/claim/`, the claim page
  (`.html .js .css .svg .png .ico .json`, at most one directory, `vendor/`) are served; never a dotfile, a symlink
  or a file with a second hard link (copy the claim page, do not link it). TLS with `publish.tls_cert` and
  `tls_key`. At most 256 connections at once.
- **Isolation.** The relayer refuses to start if the publish or the claim page directory holds, or is inside,
  `keys.dir`, the node's data directory, a key file, the store, the TLS key, the control socket or the console
  token. If another web server serves the directories, give it nothing else, and do not let it follow symlinks.
- **Peers.** A peer's URL is what it wrote in Registry. Requests are `https` only, to public addresses only (not
  loopback, private, link-local, reserved or one of this machine's own), with 5 s, 64 KiB, 3 redirects and 4
  parallel requests per host. `relayer.allow_http_peers` lifts the `https` and the address rules: test and
  private networks only. No proxy is used.
- **`post`.** `PostScan.Since` reads the signatures posted through Registry's `post`. Its cursor is the position of
  a transaction, not an offset.

## Claim page

`claimpage/` is a static page where a user turns the relayers' signatures into USDC on Polygon (`claim` on
`UsdcVault`, sent from the user's own wallet). It also offers, on a separate button and at the user's cost, a
signer set or unpause that has had its signatures for more than an hour and was not submitted, and a pause
published at least 5 minutes ago whose deadline is at least 2 minutes away (one signature of a current signer,
while the vault is not paused).

To serve it: copy the directory (do not link it), set in the copy's `index.html` the three `<meta>` tags
`bridge-chain-id`, `bridge-vault` and `bridge-registry`, and point `publish.claim_page_dir` at the copy. It is
then at `/claim/`; it reads `relayers.json` from the same server, one level up. Another static host must give the
same layout.

The relayer's server sends these headers for `/claim/`. If the page is hosted elsewhere, set them there, and keep
the page's own `<meta>` policy:

```
Content-Security-Policy: frame-ancestors 'none'
X-Frame-Options: DENY
X-Content-Type-Options: nosniff
Referrer-Policy: no-referrer
```

The vault, chain id and Registry key come only from the page's configuration; the signer set, threshold,
`migrationTime` and `claimed` come from the vault through the wallet. A relayer's files are only data: a claim is
shown once at least `threshold()` current signers signed that very claim. Each fetch is limited to 5 s and
64 KiB, over `https` only.

Test with Node 20: `node --test relayer/claimpage/`. `claimpage/vendor/` is `dist/ethers.umd.min.js` and
`LICENSE.md` of the npm package `ethers` 6.13.4 (`https://registry.npmjs.org/ethers/-/ethers-6.13.4.tgz`,
integrity `sha512-21YtnZVg4/zKkCQPjrDj38B1r4nQvTZLopUGMLQ1ePU2zV/joCfDC3t3iKQjWRzjjjbzR+mdAIoikeBRNkdllA==`);
check the committed file with `sha256sum -c SHA256SUMS`.
