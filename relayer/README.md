# Relayer

The USDC bridge relayer: a separate Go process that runs next to a Credits node.
Plan: `docs/superpowers/plans/2026-12-11-relayer.md`. Spec: `docs/spec.md`.

Go module `github.com/CreditsCommunity/bridge/relayer`, Go 1.22.

## Build

| Target | What it does |
| --- | --- |
| `make gen` | Fetches the Thrift IDL and generates the Go stubs (below). |
| `make test` | `go vet ./...` and `go test ./...`. |
| `make build TAG=<tag>` | Reproducible static binary into `bin/` (see "Running the relayer"). |
| `make dist VERSION=x` | The reproducible Linux release archive into `dist/` (check: `scripts/test-dist.sh`). |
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

`go.mod` pins every library of the plan's Tech Stack.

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
  `NodePrivate.txt`. With the node's package, its installer offers the copy (run it only from a freshly
  unpacked, checked package, with `--node-dir`: see the operator's guide). By hand, read it as the node's user and write it as the relayer's, never over an existing file:

  ```sh
  sudo -u <node user> cat -- <NodePrivate.txt> | sudo -u credits-relayer sh -c 'umask 077; set -C; cat > /var/lib/credits-relayer/keys/node.key'
  ```

  If the read fails this leaves an empty `node.key`: remove it and run the command again. Never read or write it as
  root by path: the node's user, or the relayer's, could put a link in the way.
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

The systemd unit is [`packaging/credits-relayer.service`](packaging/credits-relayer.service). If `publish.dir` or
`store.path` is elsewhere, list those directories in its `ReadWritePaths=` and nothing else. If the node's data
directory is under `/home` or `/root`, `ProtectHome=yes` hides it and the start check fails: use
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
- **Payments to a payable.** A real node answers a transfer into a contract 30 s after the contract has run, with the
  id of no transaction (-1.0) and no fee (community release 20.5.2, `api/src/apihandler.cpp:1376`). `Send` does not
  take that answer for anything but a refusal: it reads the outcome, the id and the fee from the wallet's history and
  returns as soon as the chain shows them. Without them after 120 s the outcome is unknown. `relayer bond` is the only
  command that sends CS to a contract; the running relayer sends none.
- **Idle connections.** Required of the node: its API closes a connection that is silent for
  `server_receive_timeout` (`[api]` in the node's `config.ini`, 30000 ms by default); leave it above 10 s. The client
  does not use a connection idle for more than 10 s again, it dials a new one. A read that still finds a reused
  connection closed is repeated once; a send never is: its outcome is unknown and the inner id decides.
- **Max fee.** The node's 16-bit encoding is coarse. A transaction whose max fee decodes below 0.03 CS is refused
  before it is sent. This includes a configured `9.99999` (encoded as 0) and also exactly `0.03` (encoded as 0.02998);
  the default `0.1` is accepted.
- **Getters.** A getter that throws answers with a text value starting `Credits Node error:`; this is
  `ErrGetterFailed`, never data. `ReadSigned` is paid and is only for the getters that read the block time. Token's
  `getPause` and Exchange's `getMarket` read none: they are plain getters. A `getPause` read after a `pause` or
  `approveUnpause` seen in the history is believed only if it is not older than what is already known
  ([spec §5.10](../docs/spec.md#510-pause)); until then the pause state is unknown and it is read again.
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

**Read cache.** With `credits.read_cache` (default true) the running relayer's `Node.Read` keeps the answer of a plain
getter and gives it again while the contract's state, asked with `SmartContractGet` for every read, stays the same
(`internal/credits/readcache.go`; spec "Keeping what a free getter answered"). After one getter run the answer is
provisional: for at most 5 s from its start, and never to two rounds 5 blocks or more apart. A second run that begins
at least `credits.confirmations` blocks (never fewer than 10) and 10 s after the first ended, and answers the same,
confirms it: it is then given to any round for 60 s. A round is one run of a step, marked by the relayer with
`Node.Round` and the head of the step's values; a read without a mark, or before the node's first `Sync`, does not use
the cache. The reads that confirm a relay or a report use no cache. `ReadSigned`, sends, balances, histories, blocks and `DialStranger` nodes are not cached. A binary with the
`faults` tag counts, in the meter's `cache` lines, the hits (confirmed and provisional), the misses by cause, the reads during which the state
changed and the states asked, with their time; the `read` lines count only getters that ran.

## Polygon sources

`internal/evm` reads Polygon through at least 2 RPC providers (`polygon.rpc`); what it returns is what gets minted.
Only blocks up to the lowest `finalized` one are read, never `latest`, and every source must agree on block hashes,
logs and call results. `ErrDisagree` (also matched by `ErrBadData`, an answer that cannot be true) is the alarm;
`ErrUnavailable` means a source did not answer and nothing was concluded. Log index numbers only order the logs and
are not compared. Errors name the provider's host, never the URL (it may carry an API key) or the provider's message;
redirects are not followed, so configure the final URL. Each provider must report block headers whose hash matches
their fields.

**What a provider must keep.** The headers and the vault's logs from `polygon.vault_deploy_block` on, and the state of
the recent blocks: some minutes are enough. The hourly work needs no older state. The vault view, the digest and the
watchdog's check of the held views read the vault at the start of an hour; the relayer reads it when that hour begins
and keeps it, with the block's number and hash, for that hour and the three before. A kept hour whose block is no
longer the chain's is read again, with the alarm `vault-hour-changed`.

**What is lost with providers that drop older states** (every provider must have them, as all must answer):

- an hour the relayer did not see begin, because it was down or started more than some minutes after it: no vault view
  is signed for it, no digest of it is published by this relayer, and a held view of it cannot be checked, so the
  watchdog raises `watchdog-unreadable`, in time `watchdog-blind`, while such a view of the last three hours is held
  (nothing is paused or unsigned for it). The alarm `vault-hour-unread` says the cause once for that hour; the next
  hour is unaffected;
- after a stop or on a first start, the judging of older vault claims, which reads the vault's signers and the traces
  at the claim's block;
- in the end of life of a blocked vault, the early bond release, which reads the vault hour by hour since the block.

A provider that keeps older states makes these work.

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
## Certificate pipeline

`internal/pipeline` signs, publishes, collects, posts and relays every certificate. The loops give it an `Item`; it does
the rest, one `Collect`, `PostStep`, `SubmitStep` per cycle. `Restore` queues at start what the store holds and has not
settled.

- **Signing order.** The fact is recorded in the store first (synced), then signed, then published. A failed record
  signs nothing; another fact for a signed key is the alarm `cert-conflict`.
- **Peers.** A peer only contributes a signature over the digest of this relayer's own fact. All peers are read at once,
  each within 5 s per cycle, so a slow one delays a cycle by 5 s at most.
- **Post.** A signature is posted on Registry while a member's files have been unreachable for `PostAfter`. A relayer
  also reads one of its own files through its public URL (its entry in `MemberURLs`) once per `PostAfter`; while that
  has failed for `PostAfter`, or it has no public URL, it posts every queued certificate.
- **Reading posts.** Only a member's post counts. One for a certificate not signed yet is kept in memory, at most 1,024
  keys and 2 signatures a key per sender, so a sender can only push out its own; a restart reads the last 20,000 blocks
  of posts again.
- **Queue.** At most 4,096 certificates. Beyond that `Sign` returns `ErrQueueFull` before anything is recorded, so the
  caller keeps its cursor and tries again: nothing is dropped. A certificate none of whose remaining targets has an
  adapter is left out with the alarm `unconfigured-target` and queued again by `Restore`.
- **Paid calls.** Before a relay it reads `getCertDone`, the copy's threshold, the strict channel's next id, Token's
  window and pause. A refusal gives no reason on a real node: it is sent again after 10 minutes, 1 hour, then daily, or
  at once on a new signature or a new set; a `bond` or `reserve` decision after a day or a new signature, with every
  signature. A relay of unknown outcome waits the same back-off. The state is in the store, so a restart changes none of
  this. A `done` or `stale` answer of the relay itself is final.
- **Done is provisional.** What `getCertDone` shows at the head, and an answer `applied`, `pending <ms>`, `received` or
  `late`, is read again once the head of that reading is deep (`Deps.Depth`, `Deps.Head`), or at once when a block seen
  uncertain since may have held it; `none` is sent again, also after a restart. At most 64 are read again a step.
- **Waiting payouts.** A `Payout` answered `pending` with no date is unpaid: it stays queued, and is relayed again only
  when Exchange's `getBounds` shows a free claim slot (hourly when that cannot be read).
- **Decisions.** `Deps.Decisions` gives the executed decisions read from Gov. A decision older than 14 days for a
  subject its target has not seen is dropped with the alarm `decision-expired`.
- **Fees** are what the node wallet's balance lost over the call.
- **Alarms** (`Alarms()`): `cert-conflict`, `relay-refused:<type>`, `decision-expired`, `unconfigured-target`.

## Deposit loop

`internal/loops` holds the duties, one step function each, over a plain `Env` (the dependencies, and the values
`Refresh` reads once a cycle). `Refresh` empties those values first, so a failed one leaves nothing that looks fresh,
and it leaves `WatchdogOK` false: only the watchdog sets it, and until then `CanSign` allows only `Burn`, `SignerSet`
and decisions that lower risk. Token's pause is read there once. Time is that of the
node's last block. Nothing is signed while the node is out of sync or saw an uncertain block lately.

- `DepositStep` reads the finalized `Deposit` logs from `polygon.vault_deploy_block` (needed with `vault`), window by
  window, and signs `Mint` for each id not minted, in order, none skipped, inside Mint's window. The cursor passes an
  id once it is minted 10 blocks deep. A deposit no certificate takes (amount 0 or above 1,000,000 USDC, zero
  `creditsTo`; the vault refuses all of them) is left unsigned with the alarm `deposit-invalid`; those behind it go on.
  An id the vault counts that is in no log is `deposit-gap`.
- `MintOrderStep` signs Mint's order record once the successful `mint` call is 10 blocks deep, exactly as Mint shows
  it, after checking it against the deposit (parts add up, Token's caps, recipient, price), else `order-differs`.
  Every order is archived, and signed from the archive once Mint has evicted it (1,024 orders).
- `ReportMintStep` sends `reportMintSigs` once, within 10 minutes of a mint of this relayer's data whose record
  lacks its signature, once the mint is deep (the record's mask spares it only while the signer set is that of the
  mint), and archives the
  mint records. A `mint` goes with every signature collected, so few are left to report. A relayer that had not signed the mint makes that signature for the report alone, once the mint is
  deep and matches its finalized deposit: it is no `Mint` certificate and is not published.
- A minted deposit is compared with the finalized one, also by a relayer that never signed it, while the watchdog
  fails and while Token is paused. One of other data (critical alarm `mint-differs`) enters the list of open
  differing mints in the store (`Env.OpenMints`, read by the watchdog), and the cursors move on. Once that mint is 10
  blocks deep, `ReportMintStep` signs the own data, for `reportMintSigs` only (never published: the id is minted, so
  it can mint nothing).
  - An entry closes only on a deep fact: Mint's mismatch for the id was opened, or resolved (the successful
    `conflict` relay in Mint's history); the record holds the own data (a replaced block); or the record was evicted
    (alarm `mint-unreported`). A closing record is archived once its 10 minutes are over.
  - An accepted report (`ok`, `mismatch`) only stops further ones under the same signer set. A conflict relay of
    unknown outcome (anyone can send one) is no end of a conflict: if Mint does not show that conflict, the report may
    go again, at the pace of the back-off. It is due again when
    a conflict of another id ends (Mint opens one mismatch at a time; the confirmed end also resets the back-off, once), and, after the back-off, when the deep record
    lacks this member's bit (a replaced block). A mask bit alone proves nothing. Not a member: it waits. Refused or outcome unknown: again after 10 minutes, 1 hour, then daily. A new
    set: due at once.
  - Mint's history is scanned once to its start and then only what is new, at most 20 pages a cycle; until done, or
    while it fails, the reports go on and the alarm `mint-history-incomplete` stands.

### Reading a contract's history (`credits.Scanner`)

One reader for every place that keeps a position in a history (`PostScan`, Token's `PauseWatch`, the resolved mint
conflicts). It walks from the newest row down to a stored `Position` (a transaction id, never an offset), joins each
call with its state row across pages, and hands over, oldest first, the successful calls whose call and state blocks
are both deep; a wanted call without a state row holds the position for 1,000 blocks, then is handed over as unknown.
Rows the caller did not ask for never hold it. A page that does not show the last row read (shrunk or replaced
history, a short or empty page) restarts the pass with the position unmoved. `Pending` and `Early` are hints for a
caller that must act at once. Store the position together with what was made of the calls.
  - So while the other relayers do not report, the entry stays with its alarm, at no fee. At most 256 entries (the
    records Mint keeps); a full list (`mint-list-full`) takes no more, drops nothing and holds the cursor on the id.
- Once Mint has evicted a record (256 mints) its hash is gone: what was minted is then in the successful `mint` call
  of Mint's history (recipient, amount, `maxCsPrice`, transaction) and in the archived `mints` and `orders` records;
  comparing those is the watchdog's (`mint-hash`).

## Exchange channel, the daily band and CS delivery

`loops.CreditStep`, `DebitStep`, `BandStep` and `DeliverStep` run after `Env.Refresh` and after the archive's `Step`,
which fills `Env.Records`.

- **Credits.** Each credit of Token is signed once deep, for ids from the lowest one Exchange has not applied
  (`nextCreditToCertify`) up to 255 above it. The wallet of a conversion is queued for delivery.
- **Debits.** One range at a time, from Token's next debit id. It closes at 64 debits, at 4,096 bytes of payload, or at
  the last debit made within 30 s of its first one, once that time is deep. The 30 s are a constant that every relayer
  must share: it makes the range the same for all, whenever they look. After `limit: shortfall` the pipeline sends the
  range again when a `voidShortfall` applied, and otherwise once a day by the member
  whose turn it is; the alarm `shortfalls` stands meanwhile.
- **Band.** Once today's start is deep, the `BandDay` of each day Exchange still takes and does not hold. Yesterday's
  goes first (its sums are of the day before). Today's, from yesterday's fills, only once Exchange is seen at depth to
  hold yesterday's or a later one: until then yesterday's can still change the band it is computed from. So a day
  without a majority keeps the band, and today's waits for it. A market just opened has its `bandIdleDays` too: the
  day of the genesis T0 (from the genesis file) counts as the last qualifying day until a trade is later; without the
  file nothing is signed. `getMarket` (free) and `getBandDay` (paid) are read once a day and
  kept (report `band/<day>`). Gov shows only the present band parameters, so the relayer keeps what it saw of them
  (report `bandParams`); if it never saw the value that counted a week before the day, it signs nothing and raises
  `band-params-unknown`. A band outside Exchange's ratchet raises `band-ratchet`.
- **Delivery.** CS go straight to the wallet they are for: `deliverCs` at most 16 times a cycle, first for the
  depositors with a claim, whatever CS their wallet holds, as soon as the conversion credit is applied; then for every
  other claim of at least 0.1 CS left alone for 1 minute (so that one batch of credits gives one delivery and a wallet
  that collects by itself is not raced) and for smaller ones, from 0.001 CS, untouched for 30 days; from 128 claims up
  also for younger small ones until the table is below 128 (from 10 minutes after their last change; at once from 256
  up). Each goes in turn among Exchange's members (as a certificate to Credits, by the wallet and the credit awaited, or
  the time the claim is untouched since; the step that first finds a claim sends nothing) and after a fresh read of the
  claim. Of those whose turn has come the longest due go first (the read does not show a call not yet sealed, so relayers
  that went in one order would pay for the same claims). The step sends for the depositors whose turn has come, then
  gives the new ones their turn, then sweeps, each for its share of the 20 s. A depositor is queued before its credit is
  signed. The queue turns nobody away: a depositor leaves it when the claim is gone. A refused one waits 10 minutes, 1
  hour, then a day, and goes after those never tried. A delivery costs the relayer that sends it about 0.02 CS, which
  nobody refunds (see "Balances to keep").

## Burn relays

`BurnStep` signs the `Burn` of Token's requests from Custody's next withdrawal on, in order, paused or not and
whatever the watchdog says; the pipeline relays them to Custody strictly in order. It signs from the archive's final
records (the cycle runs `Archive.Step` before it), so the depth counts from the head at which the archive first saw a
request, never from before the block that made it, and a request that left Token is still certified. A final record
that Token now shows otherwise is `burn-record-differs` and nothing after it is signed. A withheld `Burn` leaves the
cursor where it is.

## Withdrawals

`WithdrawalStep` signs the vault `Claim` of Custody's records by id and publishes `claims/<id>.json` with
`withdrawals/<id>.json`. It signs only a record that equals Token's burn request (as `getBurnsFrom` shows it, else the
final archived one, else `getBurn`) and whose hash is that of the claim, after writing it to the store. A mismatch stops at its id with a
critical alarm (`burn-record-differs`, `stored-hash`, `cert-conflict`). An id the vault shows claimed at the
finalized block is skipped. The records Custody keeps in full are signed from its first kept id on, whatever holds
the compacted ones below; the cursor stays on the lowest id not done with. A step signs the compacted ones, the
oldest, first with at most half of its time and the kept ones with the rest, at least one of each. Nothing is signed while the
node is not in sync or saw an uncertain block lately, the watchdog fails, Token is in full pause or Mint in mismatch;
during a single pause only kind 0 below 1,000 USDC, the rest after it.

- Depth counts from the node's head at which the relayer first saw the record (kept in the store, set again for a
  changed record or one dated before an uncertain block), not from a search of Custody's history: it is never earlier
  than the block of the creating relay, and it also holds for a relay made through another contract.
- A record Custody has compacted (it keeps 256 to 511) is rebuilt from Token's requests, or the archive, and signed
  only if the 256 claims of its bucket give Custody's bucket root. An unclaimed id of a bucket already folded is put
  in a list of at most 256 (critical alarm `withdrawal-gone`, once) and the cursor goes past it; with the list full
  the cursor stays. Each step tries 16 of the list: one is signed when the bucket roots of its fold, rebuilt a few a
  step from 262,144 requests, give Custody's fold root.
- `MigrationClaimsStep` sends the signed kind 1 claims from `migrationTime()` (the finalized Polygon header's time),
  after a random 0 to 120 s, with `threshold()` signatures of current vault signers over exactly the claim this
  relayer signed; only the signatures of peers' files are used. A refund of the gas is not counted on: one attempt per claim, and
  another only after an error that is not `ErrSendUnknown` (nothing is then on its way). It waits while the watchdog
  fails, Token is in full pause or Mint in mismatch.
- Peers are asked all at once (`publish.Ask`), until there are enough signatures, 5 s each and 15 s for a whole
  step; one that did not answer is not asked again in that step. A step works on at most 16 claims, oldest first
  from where the last one stopped, so that claims that never complete hold up no other. `BurnStep` and
  `WithdrawalStep` take on no further record after 30 s; a record that left Token is replayed in the background, and
  both steps wait at its id while the archive answers `ErrReplaying`.
- What is no longer needed is dropped: the first sight of a record once it is signed and passed, and, a few each
  step (`MigrationClaimsStep`), the claims the vault has paid leave the unpaid list; what was signed stays.

## Vault reader and submitter

`evm.VaultReader` reads `UsdcVault` through every source at a finalized block number, as above. `ClaimEvents` rebuilds
each claim from the calldata of a `claim` sent to the vault, or from `queued(index)`; a kind 0 claim made through
another contract is rebuilt from its event, a kind 1 one stays unknown.

`evm.Submitter` sends the signed vault updates, and the migration claims, from the submitter account, which pays the
gas in POL. Before anything is sent it checks the signatures (sorted signers; a majority for a signer set) and
simulates the call: any revert stops an update (a `pause` is not simulated, see below). Every source gets the
same signed bytes: sent if any takes it. The lowest gas price given is paid first, the highest once a transaction is
stuck (a `pause` pays each source's own price).

Cost of one transaction:

| Kind | Gas at most | Price at most | POL at most |
|---|---|---|---|
| `pause` | 400,000 or 4,000,000, from the vault's state (below) | 2,000 gwei | 8 |
| every other | 16,000,000 (`updateSigners` with 64 new signers executes about 12.5M) | 500 gwei (the vault's initial `maxRefundGasPrice`) | 8 |

While the lowest price given is above the cap of a kind, nothing new of that kind is signed (a `pause`: a source whose
own price is above it signs nothing). The price is the one given plus a fifth, never below 30 gwei. A pause above the
gas pool's `maxRefundGasPrice` is refunded only in part.

**Gas of a pause.** A `pause` also applies whatever matured change is waiting in the vault, and a transaction that runs
out of gas does not pause and still uses its nonce. No source's estimate decides the limit: `RefreshPauseState`, to be
called every cycle, reads `pendingWhitelist()` through all sources at a finalized block and keeps the last agreed
answer.

| State | Every pause is signed with | Balance needed at 2,000 gwei |
|---|---|---|
| no pending whitelist matures within 2 hours (nor before the pause's deadline) | 400,000 (it needs 312,000; 343,000 when it also applies pending caps) | **0.8 POL** |
| one does, or the state is unknown | 4,000,000 (a 64-entry whitelist over none needs 3,589,000) | **8 POL** |

A node takes a transaction only if the account holds its gas limit times its price, though only the gas used is paid. A
change is scheduled 7 days before it matures, so an answer stays good until a pause could be applied 7 days after the
block it was read at (6 days 22 hours of failing reads); then, and before the first agreed read, the state is unknown.
In the second state there is no smaller copy, also after "insufficient funds": the lane's `Gas` says which limit it
was, for the alarm "submitter needs funds". `pokePending()` applies a matured change and ends that state.

**Pause.** A `pause` waits for no other update (one that is not a pause and not signed yet gives up, `ErrPauseFirst`).
It goes out on one lane per source, and nothing one source answers is merged with another's. A lane signs at its own
source's mined nonce, with that source's price, and sends to that source only. "Underpriced" doubles the price; "nonce
too low" reads the nonce again, once. `PauseSubmitter.SubmitPause` says what each source did; no error only means that
one accepted, so call again every cycle until the vault shows the pause. A repeated call offers the same bytes, until
the source asks more, 30 s pass or the limit must be higher; then the price rises by a fifth at least. An update is told
apart by its calldata, so the same message signed by two signers is two pauses, which compete for the same nonce.
Nothing is simulated: a pause the vault refuses is sent like any other and costs its gas if mined. A lane whose source
has the same pause mined and not final yet signs no second one at the next nonce, for at most 5 minutes after the first
was signed; what the source does not answer holds nothing back.

The vault applies one copy of an update: it has one pause nonce per signer and a deadline of at most an hour; a copy
mined later reverts and costs about 57,000 gas (37,000 past its deadline), 0.11 POL at 2,000 gwei. Only one transaction
per nonce is mined, each at most 8 POL, and a lane signs for at most two nonces in a call: with sources that all lie,
the hard bound of a call is 32 POL for 2 sources and 48 POL for 3; with honest ones, which share the nonce, 8 POL. A
source that names a new future nonce in every call gets one signed pause each time: the daily budget has to count them.
A nonce with a recorded pause is used by no other kind.

A transaction of another kind not mined is offered again with the same bytes; after 3 minutes it is signed again at
least a tenth higher, or, at the cap, offered again. A send with no clear answer is a `*SendUnknownError` carrying every
hash sent, since any of them may be mined: it is never reported as a failure. What was sent is kept by a `SentLog`, in
memory for now; every signed transaction passes through `Save` before it is sent, and `SentTx.MaxCost` with
`MaxCost(kind)` serve a daily budget. Records of mined nonces are removed by the next update other than a pause.

The ABI in `internal/evm/vaultabi/vault.json` is generated from `contracts/evm` with `make -C relayer abi` (forge and
`jq`, with the libraries of [contracts/evm](../contracts/evm/README.md) installed); the CI job `vault-abi` regenerates
it and fails on any difference.

## Source archive and replay

`internal/archive` keeps the records of the source contracts (burns, credits, debits, mint orders, false claims;
also Tally's digests and Registry's signer sets). A record is kept at first sight as **not final** and is never
served, published or signed until the block of first sight (from a replay: the block of the state the creating call
wrote) is `confirmations` deep and the record is unchanged. Final records go to `archive/<source>/<id>.json`.

**Replays run in the background.** `Get` (and `Step`, for records that left a contract unseen) starts one and goes
on: `Get` answers `ErrReplaying`, which is no failure, and a later call finds the records. One replay per contract
at a time (one executor, so contracts wait their turn); it reads every evicted record from the first one still
missing. A replayed record is stored as not final and made final by the `Step` that finds its block deep and
unchanged (a `Step` reads at most 32 block hashes, 2 s each, without the archive lock). The outcome of a failed replay stands for a minute. A source still waiting after the relay SLA (1 h)
raises `replay-late`. `Progress` lists the running replays (contract, transactions done, since when); `Close` stops
them.

**What a replay gives is taken only once a snapshot confirms it.** The replay collects the records asked and goes
on until its state has a snapshot it did not have when the last record was found (by the contract's own clock,
which a block time does not give), equal to the one the contract still shows
or the relayer stored and read again at depth (every `Step` stores those of the four replayed contracts: 64 words of 32 bytes an hour,
about 25 MB a year as stored, some 40 MB of database). Until a contract has had a call in a later hour, or when a
new relayer's history holds no hour it knows, the answer is `ErrUnverified` (wait and ask again, not a mismatch).
The hashes of the state blocks are taken with the history; a record is dropped, and replayed again, if its block
has another hash, or the watch has seen an uncertain block since, when it is stored or made final.

A record that left its contract is accepted only from a **replay**: the deployed byte code, run again on the
contract's whole history. A peer's copy never replaces it. The replay stops with an error, and nothing is taken
from it, when

- the history does not start at the deploy (`archive-gap`: the node does not hold the whole chain);
- a row is unreadable or unknown, a state row has no call, or a call has two outcomes;
- a call that succeeded on chain fails in the replay, or a replayed record or snapshot differs from the
  contract's or from the archived one (`rebuild-mismatch`; a peer's differing copy only raises `archive-peer-refused`);
- the byte code does not hash to `replay.classes`.

A call without a state row stops the replay before it, unless the node gives it as failed and it is more than
200 blocks old. Calls that failed on chain are executed and their result is discarded. Checkpoints (every 1,000
transactions, the last 8 per contract) are kept only when their newest snapshot equals the contract's snapshot of
that hour.

**Configuration** (`[replay]`, needed once all ten contracts are linked): the community contract executor jar at
the version your node pins (executor-community-4 or later, see below), its JDK 11, a free loopback port, and `classes`: for token, mint, custody and exchange
the `sha256_classes` that `contracts/credits/tools/build.py` writes to `report.json` for your build of the deployed
contracts (`verify_deploy.py` checks the same build against the chain). The pointer source of a contract names only
the hash of the `.java`, so the relayer compares byte code with your build and does not compile.

**The executor process** runs as the relayer user, in its own process group, killed with the relayer, with no
inherited environment, a temporary working directory, a 768 MB heap, CPU, file size and descriptor limits.
**Start the executor in its module form (executor-community-4 and later):** beside `replay.executor_jar` there
must be `contract-executor-core.jar` and `sc-api-support.jar`, and `replay.jdk` must have its `release` file
(the modules are listed there); otherwise no executor starts.

To start it, the relayer runs itself as a small stage (`/proc/self/exe` with a hidden argument, given the rules
and no secret) that confines itself and then execs the JDK's `java`: same process id, process group and
parent-death signal. A program that uses `internal/archive` calls `archive.Stage()` first thing in `main`;
without that call no executor is started. No root is needed.

**The kernel must have Landlock ABI 4 or later (Linux 6.7)**, else no executor starts: before it TCP cannot be
restricted, and before ABI 3 a file outside the grants can be emptied just by opening it. From Linux 6.12 (ABI 6)
Landlock also keeps signals and abstract unix sockets inside, which seccomp does on every kernel. The seccomp
filter is written for amd64 and arm64; elsewhere no executor starts.

What the confinement holds:

- files (Landlock): read the JDK, the three jars (a fixed list, not the jar's manifest; each a regular file that
  does not lead out of the jar's directory; a manifest asking for another library stops the start), the
  system's library and locale directories and a few files a JVM reads under `/proc/self`, `/proc`, `/sys`,
  `/dev` and `/etc`; write only its working directory. Nothing else of `/usr`, and no other process's `/proc`
  entries. No grant may be, lie in or contain a private or a served path (`config.PrivatePaths`,
  `ServedPaths`), links followed, or the executor does not start;
- programs (Landlock and seccomp): of the files on disk only the JDK's `bin/java` and the dynamic loader it
  names can be executed, and no new process can be made, only threads. Other code the executor manages to load runs
  under the same confinement;
- sockets (seccomp): only TCP over IPv4 and IPv6 (no UDP, MPTCP, raw, netlink, unix or other family; a unix
  stream pair is allowed, the JVM needs one), and no TCP Fast Open, which would connect past the port rules;
- TCP ports (Landlock, kernel 6.7 or later): it may only bind `replay.port` and connect to the port of the
  relayer's stub of the node;
- other processes (seccomp): signals, resource limits, priorities and affinity only for itself; no `ptrace`,
  `pidfd`, access to another process's memory, or making a process the owner of a descriptor's signals;
- the rest (seccomp): no namespaces, mounts, `bpf`, `io_uring`, `userfaultfd`, performance events, kernel
  keyrings, System V or POSIX message queues and shared memory, changes of file modes, owners, times or
  extended attributes, truncation by name, or system calls newer than Linux 6.6. It cannot leave its process
  group or drop its parent-death signal.

**On an older kernel** no record is taken from a replay, unless `replay.allow_unconfined = true`. Then the
executor runs with what the kernel has, and the alarm `replay-unconfined` says what that leaves open: files of
the relayer's user (keys and store among them) can be destroyed and the network is open, and without Landlock at
all they can also be read. Only the seccomp filter is then certain.

**Its sockets.** Landlock covers neither a socket that listens without binding, which gets a port on every
address, nor who connects to the executor. So the relayer checks that the only TCP sockets the executor holds,
in the descriptor tables of all its threads, are the listener on `127.0.0.1:replay.port`, the one connection the
relayer keeps to it and its own connections to the stub: at the start, every 3 seconds, and before anything it
answered is accepted. Otherwise, also for a connection it accepted from anyone else, it kills it, drops the
result and raises the critical alarm `replay-executor-listener`. `sendmsg` and `sendmmsg` are refused, so a
socket cannot be put out of the check's sight by sending it.

The node's own executor runs third-party code on the same host, and that code reaches the loopback. So the
relayer checks in `/proc/net/tcp` and `tcp6` that the listener on `replay.port` is its own child (and bound to the
loopback only, which needs the community executor's `contract.executor.host`), that the other end of the one
connection it keeps to it is the child too, and it closes every connection to its stub of the node that is not the
child's. Access ids are random; a request that names another one is refused and forgotten.

What the confinement does not hold:

- **Any local process can connect to `replay.port` while a replay runs** and have the executor run its own byte
  code, confined as above: the executor has no authentication. The check above then drops the replay, so such a
  process can also keep replays from succeeding.
- Landlock's TCP rules name ports, not addresses: a host elsewhere can be reached on the stub's port number.
- Remaining limit of the socket check: a socket kept out of the descriptor tables, and a listener or connection
  that lives only between two looks, are not seen; the firewall rule and the separate machine below are the
  answer.
- The heap, CPU time, file size and descriptors are limited; other memory and the number of files in the working
  directory are not, so the executor can still exhaust the host's memory or disk.
- The kernel itself: a flaw in an allowed system call is not stopped by any of this.

**Recommended:** run the relayer on a machine or container of its own, with no node, no other service and no
other user; and add an nftables rule by user, so that only the relayer's user can reach `replay.port` and
nothing from outside can reach the executor. For example, with `relayer` as the user and `9180` as
`replay.port`:

    table inet relayer {
      chain output {
        type filter hook output priority 0;
        oifname "lo" tcp dport 9180 meta skuid != "relayer" reject with tcp reset
      }
      chain input {
        type filter hook input priority 0;
        iifname != "lo" tcp dport 32768-60999 ct state new drop
      }
    }

The first chain keeps other users from `replay.port`. The second drops new connections from outside to the
kernel's ephemeral ports (the range of `net.ipv4.ip_local_port_range`). The executor itself shares the
relayer's user, so a rule by user does not limit what it reaches beyond what the list above says.

Before it starts, the relayer checks every grant against its own paths (`archive.WithProtected(archive.ProtectedPaths(cfg))`):
without `keys.dir` among them it starts no executor.

**Tests.** `go test ./internal/archive` uses fakes for the chain, the contract and the executor. The replay of the
real contracts on a real executor is `go test -tags replay` on histories from `scripts/gen_replay_history.py`
(CI job `replay`); without `REPLAY_HISTORY`, `REPLAY_JAR` and `REPLAY_JDK` it is skipped. Do not run it on a host
that holds a node's keys.

## End-to-end test tools

For tests only; none of them is part of a relayer build.

`e2e/harnessnode/server.py` is the part of a Credits node's API the relayer uses, over one contract executor:

    python3 e2e/harnessnode/server.py --port 9090 --jar community=contract-executor.jar --jdk JDK_DIR \
        --fund WALLET_B58=1000000 [--block-ms 1260] [--history 200] [--trusted WALLET_B58] [--host 127.0.0.1]

It needs a CreditsCommunity/node checkout (`$CREDITS_NODE`, or `node/` at the repository root), `thriftpy2`, `pynacl`
and `base58`. A contract's `TransactionsGet` rows are the node's: deploys, calls and payments with their state
(pending until the next block) and state transaction, the state transactions and emitted transfers. It checks signatures and inner ids, charges fees, keeps hash-chained blocks and answers as the node does.
Two answers to remember: a signed call that throws is status 1 `call to contract failed`, without the exception text;
a getter (`forgetNewState`) that throws is status 0 with the exception's message as its value, and reading the block
time throws in a getter (`Credits Node error: Failure: `). Why a call failed is in the node's log. Every wallet with at least 500,000 CS of incoming
delegations is real trusted in every block. The history blocks, dated before today, list in
addition the wallets named by `--trusted`. It is one producer without forks, with a constant execution fee, and it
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
    HARNESS_JAR=... HARNESS_JDK=... go test -tags 'e2enode replay' -run TestReplay ./e2e/harnessnode

### The bridge end to end

`e2e/run.sh WORK_DIR [smoke]` runs real relayer processes (built with `-tags faults`) against the ten contracts in the
harness node and the vault on Anvil. Everything is local, with fixed test keys:

    HARNESS_JAR=contract-executor.jar HARNESS_JDK=JDK_DIR CREDITS_NODE=node-checkout relayer/e2e/run.sh /tmp/e2e

Use the community executor, started in its module form (executor-community-4 and later). The setup is an operator's:
wave 1, three founders that fund, delegate, bond and apply with the relayer's commands, the first-wave relayers that
activate the bootstrap, wave 2, the vault, `genesis-sign`, the submitters. The smoke then has one deposit minted with
its conversion and one withdrawal recorded and claimed by the relayers, with nobody claiming. `WORK_DIR/e2e.json` says
`"passed": true` and the exit code is 0 only when every scenario passed; `WORK_DIR/logs` holds what each process
printed. `E2E_USERS=a,b,c` runs each relayer as its own OS user through `sudo -n` (CI does), so that the key isolation
check is the real one; without it the relayers run with `insecure_same_user`. The relayers serve their files over
https with a certificate of a test authority the harness makes. CI job `e2e-smoke` runs it on every push, twice: with
the fault switches and, with `E2E_RELEASE=1`, on relayers built as released (no tags).

`gh workflow run relayer.yml -f e2e=recovery` runs the recovery suite on both executors: two data of one deposit signed
by T members (the harness signs the second with test keys), the full pause, and the conflict decision and unpause that
end it. A report's scenario with `"skipped": true` was not run or had nothing to check: it has not passed. The `faults`
suite adds an `iptables` rule (through `sudo -n`) to make two relayers' URLs unreachable.

### Stress suites

`gh workflow run relayer.yml -f e2e_stress=SUITE -f e2e_stress_args=ARGS -f e2e_stress_relayers=N` runs one stress suite
and nothing else (`E2E_STRESS=ARGS E2E_RELAYERS=N e2e/run.sh WORK_DIR SUITE` elsewhere). What it measured is in the
report's `facts`, also when it fails; `E2E_SUBMIT_TURN` (input `e2e_stress_turn`) is the relayers' `submit_turn`, 5 s as
in the other suites or `15s` as operators have it; the same `seed` makes the same users, amounts, order and faults, not the same timing.

| Suite | What it does | Settings |
|---|---|---|
| `stress-load` | for each n: n deposits seen together by relayers that start; then n deposits while all earlier users buy CS with a part and burn the rest, at once | `n=20+100+300` |
| `stress-attack` | the same mixed wave under spam, a lying Polygon source, false signers and a silent one, a wrong mint with its pause, a slash; wants 7 relayers | `n`, `spammers` |
| `stress-soak` | wave after wave with relayers killed and stopped, the node frozen and the Polygon sources away; the clock moves `jump` hours every third wave | `n`, `minutes`, `jump` |
| `stress-outage` | `burns` withdrawals asked of one user while no relayer runs (Token keeps the last 512 requests); with `wake=1` the user asks one more in each hour it waits | `n`, `burns`, `wake` |
| `network-stress` | `stress-load` on five real nodes, seven relayers | `n` |

After each wave every deposit has to be minted, credited and delivered, every withdrawal recorded and paid, every credit
settled, each exactly once and with the amounts the contracts themselves record; no fee is a number of the suites.
`break=1` has half the relayers sign no Burn: `stress-load` must then fail with the withdrawals it misses.

### On a private network of real nodes

`gh workflow run relayer.yml -f e2e=network-smoke` runs the smallest suite alone (genesis and one deposit).
`gh workflow run relayer.yml -f e2e=network` runs the bridge on five real nodes (`ci/testnet/run.sh` of
CreditsCommunity/node, community release 20.5.2, executors mixed) with seven relayers and the vault on Anvil, in four
jobs with a network each: `network` (the user's path, call answers, latencies, a node stopped and restarted, replay of
the history), `network-faults` (silent relayers, signatures by `post` alone), `network-false-claim` (one relayer signs a false
claim; on its own, because the members read a peer's claim index once an hour) and `network-coalition` (the false claim
of T, the pause, the proofs). The replay runs on the community executor: start the executor in its module form
(executor-community-4 and later). `e2e/credits_hook.py` is what `run.sh` runs; it starts `relayer-e2e -mode
network` (`e2e/harness/network.go`), whose report `e2e.json` also records runtime facts. It only goes on when the node's
last block shows a chain that started from 0. Two things differ from the harness node: time cannot be moved, and no
block is older than the run, so the harness sends the founders' `BootstrapConditions` with their keys (the relayers
withhold theirs; `activateBootstrap` is theirs).

### A test network that stays up

Test networks only: every key in it is public, and nothing in it may hold value.

`relayer/e2e/live.sh start` runs five real Credits nodes, the ten contracts, three relayers and an Anvil "Polygon" on
one Linux machine, and returns once the network can trade (some 20 minutes). It stays up for `E2E_LIVE_HOURS` (default
8, at most 72; in a GitHub job 1.5 is 90 minutes, after the time `start` takes) or until `live.sh stop`. From any
folder:

| Command | What it does |
| --- | --- |
| `live.sh status` | The nodes' heads, the relayers, the pause state, the offers and the hours left. Exit 0 only while the network can trade. |
| `live.sh fund PUBLIC_KEY [CS]` | Sends test CS to a wallet (default: 3 csUSDC worth at the day's reference price, and 10 CS). |
| `live.sh deposit PUBLIC_KEY AMOUNT` | Mints test USDC and deposits it. AMOUNT is what the vault takes, before the bridge's fee. Returns when the csUSDC are credited and the deposit's conversion into CS is over (at most 8 minutes); prints what the conversion spent, what came back and the CS to collect. |
| `live.sh claim WITHDRAWAL_ID` | Collects a withdrawal on Anvil. No key of the receiver is needed: another account sends it. |
| `live.sh orders` | Places a few sell orders. Exchange's book is empty after `start`, so until then a deposit's conversion buys nothing. |
| `live.sh stop` | Ends every process it started. |

The network leaves one withdrawal to be claimed (`test_withdrawal` of `live.json`).

`start` needs the node built with `CREDITS_TESTNET=ON` (artifact `credits-node-testnet` of a run of `relayer.yml` with
`e2e=network-live`), a checkout of CreditsCommunity/node at the same release with
`third-party/thrift-interface-definitions`, the community executor with a JDK 11, and go, thrift 0.19.0, forge (with
the contract libraries installed), anvil, node 20, a C compiler and python3 with thriftpy2, base58 and pynacl. Take the
artifact: do not build the node on a machine that serves something else.

```sh
NODE_BIN=$HOME/credits-node/node CREDITS_NODE=$HOME/node-checkout HARNESS_JAR=$HOME/executor/contract-executor.jar \
  HARNESS_JDK=$HOME/jdk-11 relayer/e2e/live.sh start
```

Everything listens on loopback. The directory (`LIVE_DIR`, default `~/credits-live`) holds `live.json` (network uuid,
nodes, contracts, vault, USDC, Anvil, claim page) and `wallet-testnet.json`, the file a wallet built with the tag
`bridge_testnet` reads through `CREDITS_WALLET_BRIDGE_TESTNET_FILE`. From a laptop, or a phone with an ssh client,
forward node 1, its diagnostic API, Anvil and the claim page, on the same port numbers:

```sh
ssh -N -L 9090:127.0.0.1:9090 -L 9401:127.0.0.1:9401 -L 8545:127.0.0.1:8545 -L 8640:127.0.0.1:8640 user@server
```

The claim page is then `http://127.0.0.1:8640/claim/`; the same port serves the relayers' files. The deposit page is
`http://127.0.0.1:8640/claim/deposit.html` (`depositPage` of `live.json` and of `live.sh status`). In the browser's
Polygon wallet add a network with RPC `http://127.0.0.1:8545` and chain id 31337. The other four nodes are on
9102-9105, with diagnostic APIs on 9402-9405.

## Publishing and peers

`internal/publish` writes the relayer's public files, serves them, and reads those of its peers. This is the
relayer's only surface on the network.

- **Files** live under `<publish.dir>/<chainId>/<registry base58>/`: `claims/<id>.json`, `claims/index.json` (the
  highest 2,048 ids), `withdrawals/<id>.json`, `certs/<type>/<key>.json`, `archive/<source>/<id>.json` and
  `archive/<source>/roots/<bucket>.json` (sources `burns`, `credits`, `debits`, `orders`, `falseclaims`, `digests`,
  `signersets`, `withdrawals`), `digests/<period>.json`, `updates/<kind>-<nonce>.json`, `evidence/<atMs>.json`,
  `status.json` and `relayers.json`. Writes are atomic. `certs/<type>/open.json` holds the relayer's signatures of
  that type not yet settled (`key`, `hash`, `sig`), at most 256 and within the 64 KiB a peer reads, the newest last. A
  relayer reads that one file of each peer, and asks for a single file only for a certificate missing from it and
  signed 30 s ago or more, or whose peer's file is full (256), or from a peer that has no `open.json`.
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

It is the fallback for a withdrawal: the relayers claim it for the user by themselves ("Claiming withdrawals for the
users" below), and a user who finds it claimed has nothing to do.

**Queued claims.** The vault queues a claim that is large without a whitelist majority among its signatures (24
hours), or that does not fit the rolling daily limit, and pays it only when somebody calls `executeQueued` or
`executeQueuedFrom`. The relayers do so by themselves ("Paying the vault's queue" below), and the page keeps its
button for who does not want to wait and for what they leave. So the page says before the claim that it will be queued (and, when not all
relayers have signed yet, that more signatures may avoid it), reads the queue index from the claim's transaction,
and for a claimed withdrawal shows its entry: amount, recipient, state and, under "Technical details", index (payable from a time, payable now,
held back by the daily limit, set aside after a failed payout, paid). When the vault would pay it, the button "Collect
my USDC" sends `executeQueuedFrom(index, 1)` from the user's wallet (about 180,000 gas, not refunded),
after a simulation from that account that pays exactly this entry. To find the entry the page reads at most the
newest 256 entries of the queue; for an older one it asks for the index, which the `ClaimQueued` event of the claim
transaction shows. It keeps nothing in the browser.

**Parked balances.** `parked.html` (linked from the claim page) is where a person finds a parked csUSDC balance
(spec §5.5.2 "Parking"). The visitor enters a Credits wallet; the page reads `parked/index.json`, the wallet's part
of the index and the lists from the relayers that `relayers.json` names, and shows for each parked balance the six
arguments of Token's `unpark`, which the person calls in the Credits wallet: the page signs and sends nothing. It
cannot read Credits, so it gives the arguments only when two relayers show a list with the same root, and computes
that root itself. It says "Nothing parked" only when two relayers that serve the same buckets, without a gap, list
nothing and none serves more; otherwise it says it is not known yet and names the relayers that did not answer. The
path is that of the list at that moment: another take-back from the same bucket makes it stale, and the button
computes it again. One wallet's index part is read up to 4 MiB, and 64 of a wallet's entries are looked at. Set in
the copy's `parked.html` the meta tags `bridge-chain-id` and `bridge-registry`, and, so that the page names the
contract to call, `bridge-token` (Token's base58 key).

**Deposit page.** `deposit.html` (linked from the claim page, and back) is where a person deposits native USDC from
Polygon into the vault for csUSDC on Credits. Set in the copy's `deposit.html` the meta tags `bridge-chain-id`,
`bridge-vault`, `bridge-registry` and `bridge-contracts`: the base58 keys of the ten Credits contracts, the Registry
among them, separated by spaces. Without ten different keys the page offers nothing.

- **What it trusts:** that configuration, and what the vault and its `usdc()` answer through the user's wallet. It asks
  no server (`connect-src 'none'`).
- **The Credits address** must be canonical base58 of 32 bytes, not zero, none of the ten contracts, and an ed25519
  public key (a point of the prime-order subgroup); the function that sends checks it again. A Credits address has no
  checksum: the page catches most typing errors, not all, and a wrong address cannot be undone. No field has a length
  limit that would cut a pasted text.
- **Before a wallet request:** the network and the vault's domain separator, that deposits are open, the minimum, the
  room under the cap, the account's USDC and POL. The person reviews these and ticks that the address is theirs; a
  change of a field, the account or the chain voids the review.
- **Sending:** an approval of exactly the amount if the allowance is short, then `deposit`, each simulated first. The
  POL sent is `gasFee()`, or 0 while the pool holds at least 1.5 times its target; if it changed since the review,
  nothing is sent. One review sends one deposit: with no receipt in time the page says not to send again.
- **Costs:** beside the amount, as it is typed: the csUSDC and the CS to receive and the fees. They are estimates at the
  standard fees: the page cannot read Credits. Network, vault, USDC contract and balances are under the review's
  "Technical details".

**Signing page.** `sign.html` is where a relayer operator signs with the Polygon wallet what `relayer setup`,
`bind-typed-data` or `ctl leave | set-return | rotate-signer` print: a `Bind` or a `Leave`, and nothing else (the
exact domain, types and fields of `testvectors/typed-data.json`). It says the fields in words, asks the wallet for
`eth_signTypedData_v4` (the account named by a `Bind`), checks the answer and lets the operator copy the signature.
It asks no server (`connect-src 'none'`) and sends no transaction. In the copy's `sign.html` set `bridge-chain-id`
and `bridge-registry`.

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
shown once at least `threshold()` current signers signed that very claim. A withdrawal record is unsigned: it
stops the claim only when `threshold()` current signers publish it beside their claim signatures. Each fetch is limited to 5 s and
64 KiB, over `https` only.

Test with Node 20: `node --test relayer/claimpage/`. `claimpage/vendor/` is `dist/ethers.umd.min.js` and
`LICENSE.md` of the npm package `ethers` 6.13.4 (`https://registry.npmjs.org/ethers/-/ethers-6.13.4.tgz`,
integrity `sha512-21YtnZVg4/zKkCQPjrDj38B1r4nQvTZLopUGMLQ1ePU2zV/joCfDC3t3iKQjWRzjjjbzR+mdAIoikeBRNkdllA==`);
check the committed file with `sha256sum -c SHA256SUMS`.

## Simulated world

`internal/sim` is the only fake of both chains for unit and acceptance tests (plan Decision 21): the vault on a
virtual Polygon and the ten contracts on a virtual Credits network, with the rules of the built contracts (Registry
and Rewards with the behaviour of `feat/registry-displacement`).

- `sim.NewWorld(sim.Options{Relayers: 7, Spares: 1})` starts after the genesis as a running bridge: set 0 are Active
  records in Registry and their statuses are already in Attest, Tally, Bonds and Rewards. `Spares` are bonded
  identities in no set; `NoGenesis` starts Registry in Bootstrap and leaves every contract to take `Genesis` by relay.
  The admitted version is `0.1.0`.
- Nothing is relayed by itself: statuses, sets, outputs and decisions reach a contract only through `Relay`.
- Contracts do their timed work (votes, delays, epochs, days) at the next call that changes them, not with time alone;
  a getter does none of it.
- Blocks are computed from `Clock`, so `Advance` of a month costs nothing. `Advance(d)` moves the head's block time by
  `d` only to the nearest block: cross a day, an hour or a deadline with a margin.
- A new block watch store signs at once after `PrimeStore(store, proofDepth + 2*confirmations)`. After a jump of more
  than `proofDepth` blocks between two updates, a watch that already runs waits `proofDepth` blocks, as on a node.
- A refused call answers `contracts.ErrRefused` with no word, as a node does; `LastRefusal()` has the contract's word.
- `Token(i)` is one adapter per identity, which reads the pause again only after a pause call; `Restart(i)` forgets it.
- Community wallets use `RegisterVoter` and `VoteApplication` of the world; `SetSubmitter(i)` registers identity i's
  submitter for the vault's refunds (`Refunds`).
- Inspection: `Status(i)`, `Flags(wallet)`, `Attested(kind, period)`, `PauseState()`, `Slashed(wallet)`.

Not modelled: the budget of 50 lazy updates per call (only `closeAccounting` has it), a refund's gas (a fixed cost),
csUSDC transfers and allowances, and plain getters other than `getState` through `Read`.

## Signer sets and Bind relays

Two loop steps (`internal/loops/sets.go`), run each cycle after `Refresh`.

`BindRelayStep` sends Bonds a `bindUpdate` for every `Bind` Registry keeps whose key Bonds does not have. It checks
both signatures against the bond's Polygon wallet first, and waits 10 minutes, 1 hour, then 24 hours after a call that
did not bind. Every relayer runs it, so more than one may pay for the same call (about 0.02 CS).

`SetsStep` signs each signer set Registry recorded that a copy or the vault has not applied, once it is
`credits.confirmations` blocks deep, counted from when this relayer first read it. Every member's key must be bound in
Bonds to that member in the current life of its bond. A set with another key is signed only when a later set, itself
signable, ends that key (the member has another, bound key there, or is gone) and the pipeline already holds, for
every set j up to it, the signatures of a majority of set j-1, which counts it: then they go out back to back. The
pipeline collects them over the cycles (for set j it asks every member of set j-1 and of the copies behind until each
has signed, past any majority), so such a set waits a cycle or more. A full queue never refuses a signer set. A key
that Bonds' own copy does not list counts as bound only if the wallet has a bond and, since the call that bound the
key (by block time, and by place within its block), its payments to Bonds do not add up to a bond; a payment not yet
settled counts. This is read from Bonds' transaction history. The pipeline relays it to the copies behind at a
majority of their set; the signature is also kept for the vault. A failing watchdog or a pause does not stop it.

A key that cannot be accounted for delays a set, it does not stop the sets: 6 h (`SetUnboundGrace`, not
configurable) after Registry recorded it, on the contract clock, a set with fewer than T such members is signed with
the critical alarm `set-grace-key`. The 6 h of a pair of node wallet and key count from the first of the unbroken row
of recorded sets that hold it. A key that Bonds could not be read for is unaccounted but starts no grace; one whose part of
Bonds' history is longer than a scan reads (10,000 pages, all answered) is unaccounted and the grace runs for it.
The history is read over the steps: at most 20 pages and about 1 s of them per `SetsStep`, the keys by turns, those of
the oldest unsigned sets first. A key still being read is unaccounted and starts no grace; a set that waits only for such keys raises
`set-unbound-key` 6 h after its record. An answer is kept while its pass began at most 100 blocks before and no block
is uncertain since, so keys read by turns are known together. After the
first pass each step reads the newer rows before the key counts as bound. "Not paid" counts only from a pass begun
at most 100 blocks before. While the head is not more than the proof depth past the last uncertain block, nothing counts
and the rows from the proof depth and twice the confirmations below it are read again; a head that moved by more than the proof depth
between two steps drops the scan.
Histories are read for sets not yet deep too. The scans are in memory: a restart begins
them again.

| Alarm | Meaning |
|---|---|
| `set-unbound-key` | a member's key is not bound in Bonds to it and no later signable set with a ready certificate ends it, nor is its grace over, or T or more members are so (then critical): that set is not signed (the log gives the reason) |
| `set-grace-key` | critical: a set with such a key was signed because its 6 h grace is over: get the member's key bound, or the member out |
| `set-waived-key` | a set with such a key was signed, a later one with a ready certificate ending it: check that both reach the copies |
| `set-lost` | Registry keeps only the hash of a needed set (older than the last 64), or nothing, and the own archive has no final record of it: this relayer does not sign it |
| `set-differs` | the node gives members that are not those of the recorded set |
| `bind-invalid` | a `Bind` of Registry whose signatures do not fit it: check the node |

A set that too few relayers signed or archived before Registry dropped its members cannot be carried any further, and
the copies behind it stay at the nonce before.

## Registry facts: statuses, flags, slashes and admission

Four steps (`internal/loops/status.go`, re-derivations in `derive.go`). A fact is kept from its first reading (report
`facts/<step>`) and signed once that reading is deep, so a source that changes in between loses no change. A reading
at or before an uncertain block is dropped and made again.

| Step | Signs or calls | Signed only if |
|---|---|---|
| `StatusStep` | `RelayerStatus` | it agrees with Registry's record; with no record, only Rejected, Exited, Cancelled |
| `FlagStep` | `RelayerFlag`, `updateStatus` (once a day per relayer) | the re-derivation agrees |
| `SlashedStep` | `Slashed` | Bonds holds the slash (cursor `nextSlashToCertify`, 256 ids a cycle) |
| `AdmissionStep` | `ConditionsDay`, `VoteOutcome`, `activate` (once a day) | the re-derivation agrees |

A re-derivation has three answers. **Agrees:** signed. **Contradicts** the source record: never signed, alarm
`flag-not-rederived`, `vote-outcome-not-rederived` or `conditions-day-differs`. **Not at hand** (a failed read, the
daily budget of paid reads spent, a period this relayer did not see): not signed, tried again, a warning that names the
missing input. Where no getter can show the inputs, the source record at depth and every necessary condition that can be
read are enough.

| Fact | Checked | Not at hand |
|---|---|---|
| Flag 16 (Token) on | the wallet was a pauser of an observed pause that fits | no such pause seen |
| Flag 16 off | the flag was seen on; at least 30 days after its pause began | that flag or its pause not seen |
| Flag 8 (Mint) | more than 3 orphan marks in the 7 days before the flag; a mark lies between its mint, or the last complete pass without it, and the pass that first showed it, and is kept over set changes | the bounds leave it open, or the 7 days were not watched by complete passes at most 1 h apart |
| Flag 2 (Attest) | `getConditions`: a failing run of 30 days | budget spent, failed read, no record |
| Flag 4 (Tally) | nothing more: `getDigests` does not name wallets | |
| Flag 1 (Rewards) on | done below 50 % of expected over the last two closed epochs | no genesis values, or an epoch without facts |
| Flag 1 off | nothing more: Rewards also spares wallets below 50 % (logged) | |
| `VoteOutcome` | `getApplication` shows the same decision; the thirds rule while the relayer votes are shown | budget spent, failed read |

`getConditions` and `getApplication` cost a call: once a day per subject, and again, after a wait that doubles from 1 to
30 minutes, only when a transient error stopped it (at most 8 failures a day); the same holds for `updateStatus` and
`activate`. The conditions of a `ConditionsDay` are read over as many runs of `AdmissionStep` as they take, each
relayer's once (spec 5.8). `FlagStep` reads Mint's records on
both sides of its watermark (512 ids) every cycle.
## Vault views and digests

`loops.VaultViewStep` signs the `VaultView` of the running hour of Credits block time once, from the vault at the
finalized Polygon block with the greatest time not after the start of the hour; the pipeline carries it to Token, Mint
and Bonds. While that block is not finalized the next cycle tries again. Like every certificate that does not lower
risk it needs the watchdog's `WatchdogOK`.

`loops.DigestStep` publishes `digests/<period>.json` for the previous hour and submits its hash to Tally once. The
digest (`loops.DigestHash`, spec 7.6) is over the ten `getSnapshot` words, the vault values at the start of the period
and `invariantOk` (`Env.Invariant`, set by the watchdog; while it is unknown nothing is built or sent). The file lists every word in clear and the POL of the Polygon wallet
and of the submitter. A contract that cannot be read holds the digest back to a later cycle; a published digest is
never recomputed. A submission that certainly sent nothing is made again in the next cycle. After a refusal or an
unknown outcome the same hash is sent again 10 minutes of block time later (Tally does not tell a relayer its slot, so
only a hash counted for every member of the copy shows that it landed; a repeat records nothing), at most 3 times in
all and only while the period is the previous hour; then it is given up with a warning.

Claims of kind 1 (`loops.MigrationClaimsStep`) carry every signature found. With a whitelist on the vault they wait up
to 10 minutes after they are due for a whitelist majority, then go out with the threshold.

## Gov decisions, vault updates and the submitter

`loops.DecisionStep`, `loops.UpdatesStep` and `loops.SubmitterStep` (and `loops.PauseStep` for the watchdog) are run
every cycle. The pipeline's `Deps.Decisions` is `(*loops.Env).Decisions`.

- **Decisions.** `getDecision` is read from `CurProposalScan` to Gov's `nextId` (a bounded number a step); `getProposal`
  (paid) is read once per executed proposal: executed, with the decision's own subject, `seq` and `executedAt`, at
  depth. Gov checked the bar when it executed, so the votes are counted again only while its signer-set copy is the one
  that stood then; too few there is the critical alarm `decision-contradiction`. A proposal Gov no longer shows is left
  unsigned and read again. The per-kind checks of the Certificate duties table follow. A decision
  signed at 14 days or later raises `decision-expired` with the `relayer ctl propose` command. `bondRelease` refused by
  Bonds is sent again hourly.
- **Uphold.** For every appealed slash (Bonds' `getSlash`) whose false-claim record is in Custody or in the archive,
  the relayer proposes (if no open or passed proposal stands), votes and executes the `uphold`. The slash ids are
  walked in bounded parts up to the next slash id of Bonds' snapshot; an evicted id is skipped.
- **Vault actions.** The applied actions are those the vault's own events show (`CapSet`, `GasParamsSet`,
  `MigrationSet`, `MinDepositSet`, read from `vault_deploy_block` on, matched in order with `getApproved`; an event of
  an evicted action is passed over). At the vault's next nonce the first approved action after the last applied one, by
  `seq`, that the vault would take at the finalized block is signed; one it would not take raises the critical alarm
  `vault-action-unusable`, and with none nothing is signed. While the first one may not be signed because it does not
  lower risk (a check of the watchdog fails, or a suspicion is open), the first later one that lowers it is signed and
  `vault-action-held` stands; when the hold ends, the first one is signed again. A signed message stays while the vault would take it;
  else another takes its place (these five kinds only). Every signature is an update file
  (`updates/<kind>-<nonce>.json`), also the one of a signer set; `loops.SignAndPublish` is what the CLI uses.
- **Submitter.** Sends what reached its signatures after a random 0-120 s, from the next nonce of the vault: the most
  signed message first, then the others (three a step; a refused one rests 10 minutes). Founder signatures are counted
  from `founders()`. Below
  `min_submitter_pol` it raises `pol-low`; below an estimated cost it waits. It refreshes the pause state every cycle
  and sends `pokePending` as soon as a pending change matures.
- **Restarts.** Give `evm.NewSubmitterWithLog` the log `loops.NewSentLog(store)`: it keeps the sent transactions and the
  last agreed pause state.

### Paying the vault's queue

The step `QueuePay` (`loops.QueuePayStep`, every 10 s) pays the vault's queued claims from the submitter account,
once the daily limit has room and a claim's delay is over. It sends only what an `eth_call` from the submitter says
pays at least one entry: the head of the line with `executeQueued(16)`, an entry behind a locked head, or one set
aside, with `executeQueuedFrom(index, 1)`. A set-aside entry is tried after an hour, then at twice the interval each
time, at most once a day. The relayers take turns (the vault's signers, 30 s apart), and each simulates right before it
sends, so one that finds the entry paid sends nothing.

Nothing is sent while the vault is paused, the daily window has no room, USDC refuses the vault's transfers, the
watchdog has not passed, a signed update waits, or the submitter is below `min_submitter_pol`. A queue payment uses
the sender of the updates, so the nonces do not clash, and a pause or an update takes the nonce of a queue payment
that is not mined.

**What it costs you.** You advance the gas and the vault refunds it to the registered submitter, within limits
([What comes back](#what-comes-back)). One payment of one claim is about 180,000 gas: about
0.005 POL at 30 gwei, 0.1 POL at the highest price the relayer pays for it (500 gwei); a call that pays several claims
costs more, about in proportion. With N relayers taking turns each pays about 1/N of the claims. A withdrawal that is
paid at once, the ordinary case, needs no queue payment, only its claim ([below](#claiming-withdrawals-for-the-users)).

**Settings** (`[polygon]`): `queue_payments = true`; `false` switches the payments off. `queue_min_usdc = "0.1"`: a
smaller claim is left to the claim page's button. The default is about the gas of one payment at the highest price
(200,000 gas at 500 gwei is 0.1 POL), taking POL at 1 USD or less.

**Seeing it.** `ctl status` and the console show the number of claims waiting and their sum, `status.json` has them as
`queueWaiting` and `queueUsdc`. The alarm `queue-waiting` says that a claim that could be paid has waited more than an
hour.

### Claiming withdrawals for the users

The step `ClaimPay` (`loops.ClaimPayStep`, every 5 s) sends from the submitter account the vault's `claim` of each
withdrawal (kind 0) this relayer signed: the call is open to anyone and pays only the address the user named, so the
USDC arrives by itself. It collects the members' signatures from their claim files and sends once they reach the
vault's threshold. A claim the vault would queue for want of a whitelist majority waits up to 2 minutes for more
signatures, then goes anyway, and the step `QueuePay` pays it later. The relayers take turns (the vault's signers, in
an order the withdrawal's id moves, 30 s apart, from the fifth 2 s), and each simulates right before it sends: in the
ordinary case one relayer advances the gas, once. A user who claims by hand first costs nobody anything.

Nothing is sent under the conditions of the queue's payments: the vault paused, the watchdog not passed, a signed
update waiting, the submitter below `min_submitter_pol`, a gas price above the relayer's highest (500 gwei), or a
claim the vault would revert (USDC refusing the transfer among the reasons; a claim that would only be queued transfers
nothing and is sent). A claim the vault refuses is tried after a minute, then at twice the interval, at most once an
hour, and holds up no other. A pause or an update takes the nonce of a claim payment that is not mined, which is then
sent again. So does the next claim or queue payment, at a raised price, with one that has stayed unmined for 3 minutes:
another relayer may have paid what it carried, and nothing else would price it again.

**Many at once.** A run reads 16 signed withdrawals from its place in the list, which is kept in the store, and has at
most 8 claims sent and not yet seen on the vault. A relayer so sends about 8 each time the vault shows the last ones
(some seconds): 100 withdrawals asked at once are about 1 minute with 3 relayers and less with more, if no send
fails. Where a relayer is that far behind, the next one in turn may send the same claim: one of the two transactions
reverts and costs about 50,000 gas.

**What a relayer advances.** A claim the submitter pays itself is about 260,000 gas with 3 members and 300,000 with 7
(the signatures of the threshold, 2 and 4; a claim that is queued about 12,000 more; measured on the vault with the
test's USDC, Polygon's USDC costs somewhat more):

| Gas price | 3 members, nothing back | 7 members, nothing back | 3 members, refunded | 7 members, refunded |
| --- | --- | --- | --- | --- |
| 30 gwei | 0.0077 POL | 0.0089 POL | 0.0016 POL | 0.0015 POL |
| 280 gwei | 0.072 POL | 0.083 POL | 0.015 POL | 0.014 POL |
| 500 gwei (the highest paid) | 0.13 POL | 0.15 POL | 0.045 POL | 0.065 POL |

The figures are of the first claim of the vault's daily window; the next ones are about 34,000 gas less. "Refunded" is
what stays with you when the refund below comes: a refunded claim is itself about 33,000 gas more (about 290,000 and
330,000), of which about 237,000 and 278,000 gas come back, at most 0.1 POL.

With N relayers taking turns each advances about 1/N of the claims.

#### What comes back

The vault's gas pool, filled by the POL fee of the deposits, refunds the gas of a claim, and of a queue payment that paid,
to a member's Polygon wallet or registered submitter (`setSubmitter`): at most 0.1 POL a claim or paid entry, and only
from what the pool holds above **half of `gasPoolTarget`** (25 POL at launch). The rest is kept for pauses and signer
updates. So at first, until about 250 deposits have paid the fee, **nothing comes back** for withdrawals and you carry
their gas; so do keep POL for it. Refunds are also limited by the hour: at `maxRefundPerHour` 2.5 POL all the
withdrawals, of every sender, share **1.25 POL an hour** (about 19 claims at 280 gwei), and those above it are not
refunded. The withdrawal is paid to the user in any case.

**Settings** (`[polygon]`): `claim_payments = true`; `false` leaves the users to the claim page. `status.json` and
`ctl status` give the withdrawals signed and not claimed (`claimsWaiting`), and the alarm `claim-waiting` says that one
that could be claimed has waited more than an hour.

### Pause interface (for the watchdog)

`loops.PauseStep(ctx, env, wanted)`: call it every cycle, `wanted` true while a reason to pause stands. It signs one
pause at a time, only when the vault allows this relayer one (member; not paused, or not yet a pauser of the episode;
cooldown and ban over; nonce `pauseNonces + 1`), offers the same bytes every cycle until the latest block shows it applied
(then it waits up to 5 minutes for that block to be final), and raises
the critical alarm `pause-submitter-funds` when the full limit is refused for lack of POL. It never holds a pause back
for the balance. The gas limit of a pause comes from the last agreed reading of the
vault's pending changes alone (small for 7 days after it), never from what a source answers to a transaction; the alarm
`pause-state-old` says that reading is over 24 h old (critical from 5 days, or with none after the first hour), and
`pause-submitter-funds` is raised at once, pause or not, while a pause would take the full limit and the balance does
not cover its cost. `SubmitterStep` does this also after a failed `Refresh`.

## Attestations

`internal/attest` holds the rules; `loops.ReportsStep`, `ConditionsStep` and `VotersStep` run them (spec 5.9, 8.5).
Every time is block time, nothing is read while the node is not safe to sign from, and only a member of the target's
copy attests. A value that cannot be read (a source of ours or a candidate's node failing) is `u`, never `0`.

- **Participation reports** (Attest `attest`, kind `participation`): the real trusted wallets of every block of a UTC
  day, sent for each of the last 30 days nobody had accepted (`getReportDays`, a paid read, once a day) and for
  yesterday in any case. At most 2 days are computed and 8 chunks sent per step. A chunk goes again, at most hourly,
  until `getAttestation` shows this relayer's slot counted. The slot is read with `getConditions` of the own record, a
  paid read, once a day.
- **Conditions** (kind `conditions`): read in the first hour of the day, one payload a day for every `Applied`,
  `Active` and `Inactive` relayer, the own entry `uuuu`. The reading goes in parts, so that it does not hold the cycle:
  a step starts at most 8 candidates and none after 5 s, `Active` ones first, then by id; the progress is stored, and
  what is not read when the hour ends is `u`. **D** from the node's delegations and Attest's parameters
  (`coeff` = 4, not ended, not the node wallet's own). **T** from `getTrust` (paid, once a day each). **F** asks the
  record's `nodeApi` for 5 old blocks (5 s in all, the candidates of a part at once); only a different or missing
  block is `0`. The applicant chose that address, so only an address of the public internet that is not this
  machine's is dialled, checked on the resolved address of every connection, and an answer holds at most 64 KiB; a
  refused address is `u`. `allow_http_peers` (tests and private networks) opens all addresses, as for peers, with a
  warning in the log. **B** from Bonds: a bond of `bondAmount`, locked, with Registry's current key bound to it.
  Attest refuses a whole payload for one id its mirror does not hold as a subject, so just before each send the ids
  are checked: `getCertDone` of the record's latest `RelayerStatus` (`applied`: held), else the paid `getConditions`.
  Where neither tells (a failed read, the paid budget spent, 5 s of paid reads in a step), an `Applied` relayer is left
  out, and an `Active` or `Inactive` one stays until a call of the day was refused. The log names those left out; an
  empty payload is not sent. The call is repeated hourly until Attest answers, up to the next day; what it recorded
  stays. Tally's voters chunks and the participation reports are not refused for an unknown wallet.
- **Voters** (Tally `submitVoters`): the eligibility of every registered voter by the delegation rule, read in the
  first hour of the day, in chunks of 64. Tally shows no pending tallies: a chunk goes again hourly until it is
  answered, and one answered `pending` until `getVoter` shows what was sent.

| Alarm | Meaning |
|---|---|
| `delegation-expiring` | a delegation the node wallet counts on ends within 30 days: ask the donor to renew |

A `post` of a signature whose outcome is unknown or refused is made again when Registry's history, read to its end 10
minutes later, does not show it: three times in all.

## Watchdog

`loops.WatchdogStep` runs right after `Env.Refresh` (spec 7.5). `Env.WatchdogOK` is true only after a run in which
every check completed and none failed; `Env.Invariant` says what it found of I1.

- A check that cannot read is never a failure: it holds `WatchdogOK` false (`watchdog-unreadable`, and after one hour
  the critical `watchdog-blind`). Checks run one by one, each under its own budget and panic recovery, and a failure
  is paused for as soon as its check returns.
- What rests on two readings that are not one view (two contracts, or Credits and Polygon) is a failure only when it
  still stands one confirmation depth later. The state of one contract (mismatch, shortfalls, `i23`, `unbonded`,
  `genesis`) is judged at once.
- A genuinely slashed member stays in Bonds' copy, listed `unbonded`, until Registry applies its `Slashed`. It does
  not fail the check while its slash is matched with Custody's record (`slashed-member-in-set` meanwhile) or not judged
  yet (the check waits), is younger than 24 hours and such members, matched and not, are together fewer than T of the
  copy. When `unbonded`
  is the only failure of a complete run, the `Slashed` of a matched slash is signed all the same.
- `debit-record-differs` (critical) is the part of I23 that needs Exchange: every debit Token applied is what Exchange
  recorded under its id. The relayer folds Exchange's records as the `debits` channel does and compares at a counter it
  read at Token; an id Exchange does not have is the same failure, and a wrong accumulator of Token's channel fails it
  too. An archive behind Token is lag for 10 minutes; after that the run is incomplete (`debits at N of M`). A range
  that differs is listed by its first id and the comparison goes on from Token's end of it. It is judged at depth and,
  like `burn-record-differs`, has no way out short of a replaced block; `U` can still approve an unpause. A listed
  range leaves only when a new fold that covers its ids agrees at depth; a counter below one already read, with no
  uncertain block, is a lagging node and changes nothing. After a replaced block
  the comparison starts again from the last end that agreed at depth, and listed ids that Token no longer applies for a
  confirmation depth are dropped.
- `applied-differs` (critical) is that a target applied what its source never issued: an order of Token another than
  Mint's (another recipient or amount), a credit of Exchange another than Token's, a `Payout` part Rewards never
  issued, or a signer set Registry never made in any copy. Each copy is compared whole with Registry's own set at
  the copy's nonce (a nonce above Registry's latest is never made; an older one is read once per nonce), and copies at
  the same nonce with one another. A copy only behind is `copy-lag`. Registry is read after the copies; unreadable, the
  run is not complete. Of the older sets Registry keeps only the hash, which is rebuilt from the copy and compared. A nonce of which it keeps
  neither raises `applied-unverified` and clears nothing. On `mintOrders`,
  `credits` and `payouts` the source's end of the channel (spec 7.11), less the records on their way, must be the
  target's. The target's end is read first; with equal counts that is all, else the applied ids and the records on
  their way are read too, and counts that do not add up are read again, three times, after which the run is not
  complete. An order Mint no longer lists comes from this relayer's records or archive. A `Payout` part is read from
  Rewards every run while it is on its way; its term is kept for when Rewards no longer shows it only after two equal
  readings a confirmation depth apart, and dropped when a replaced block may have held it. A channel, or the copies,
  fail once they have differed, by whatever amounts, for a confirmation depth; a difference can be accepted only once
  that very value has stood it (an id by its own first sight, also when it can no longer be read again and no replaced
  block came since). Until then nothing but what lowers risk is signed, and one already failed stays failed while it
  cannot be read. A `payouts` difference that can no longer be judged, a part never having been seen, stands on its
  first sight. An accepted credit id that Token had not reached yet changes the difference when Token issues that id:
  it fails once more. The details give
  the channel, its number (1 `mintOrders`, 2 `credits`, 3 `payouts`), the two counts, the difference and the ids
  applied since about the last agreement. A sum of hashes can be forged by colluders who choose many records
  together, and does not say which record is false, so on `mintOrders` and `credits` every applied id is also compared
  one by one: Token and Exchange answer `getApplied` with the record hash of each of the last 256 applied ids, and it
  must be the hash of what the source issued under the id (its record, or this relayer's archive). The finding names
  the ids that differ or were never issued. Ids already compared are not read again, except after a replaced block.
  Ids that can no longer be compared (more than 256 applied between two runs, a new relayer, a source record kept
  nowhere) raise `applied-unverified` once; the sums still count them, though not a false pair made to keep them. The difference stays for good, so the operator can
  accept it (`accept-incident applied-differs <number>`): exactly that difference and those ids, anything more fails
  again. A copy's false set can be accepted too, by the copy's number, 100 plus the contract's (Token 101, Custody
  102, Exchange 103, Attest 105, Tally 106, Gov 107, Bonds 108, Mint 109, Rewards 110): exactly those members at
  the copy's nonce (shown with them), wherever Registry has moved to. Copies that differ from one another, and that Registry cannot judge, cannot be
  accepted.
- A shortfall is open while the refused debit range has not applied (Token's next debit id is not past its `fromId`)
  or `EXCHANGE` holds less than the residuals. Once it has applied, only Token's counter stays: `shortfall-past` for 7
  days, no failure.
- The way out (spec 3.3 item 28): Token applies `voidShortfall` only while it is not paused. A refused range, known by its
  first debit id, has one such time: once a decision Token honours for it (first seen pending while this range was refused, naming one of its
  ids still to come) is held with its 7 days passed, or has applied and the range has not, `shortfalls` and `i23` only
  alarm (`shortfall-void`, critical) and `MayUnpauseToken` is true. It lasts at most 6 h from each relayer's first run
  that sees Token unpaused (kept over a restart). A gap between the residuals and `EXCHANGE` larger than at the first
  sight of the shortfall, or the 6 h over, close it for that range, whatever other decisions exist. A read that fails
  keeps the last answer while the gap is not known to have grown and the time is not over; the check is incomplete.
  Without any `voidShortfall` the refused range is sent again once a day, in case the bug was repaired: the members of
  Token's copy take the days in turn.
- Catching up (records, claim events, deposits, mints, slashes) is resumed at the next run from the store.
- A pause is Token's `pause("watchdog:<check>")` and the vault's `Pause` signature. A critical failure also makes a
  pause another relayer started a full one; while Mint is in `mismatch` the full level is renewed in its last hour.
- The watchdog's pauses go in turn (spec 8.9, D16; `pauseorder.go`), so that relayers that see a failure in the same
  cycle do not all spend their one pause in seven days. Per chain, the members that can still pause (not banned, no
  pause of their own in the last seven days or in this episode) are sorted by keccak256(node wallet, UTC day). As many
  as bring the chain to the level the failure wants pause at once: full for a critical one, paused for any other. Each
  later rank waits 30 s more from its own first sight of the need, 2 minutes at most, returning from the step meanwhile,
  then reads again. A wait is kept in the store: neither a restart nor a further failure starts it again. Token's
  pausers are kept in the store too, and only the history since the last look is read; a history longer than is read
  keeps the order with the pausers known. A relayer is first only when the members (on the vault: what says who can
  pause) cannot be read. Token's turn goes by the state `Refresh` read, the vault's by the finalized block; after
  waiting, a pause seen only in the latest block is waited for until the next finalized one. `ctl pause` has no order.
  No vault pause is signed while the vault is paused in full.
- A source record not relayed only alarms (`relay-lag` with channel, key and age): plain after 1 h, critical after
  24 h. It never pauses and never stops signing: lateness loses no money (I1, `i23` and the mint, order, claim and
  slash checks see money), a pause does not cure it, and outsiders can cause it.
- `channels`, `flags`, `decisions`, `applications`, `bonds-wallets`, `own-bond`, `budgets` and `records` only alarm: when one
  cannot be read it raises `watchdog-unreadable` (and `watchdog-blind` after an hour) but leaves `WatchdogOK` alone.
  All the other checks stop signing when they cannot complete.
- A comparison of Credits with Polygon counts only at a finalized block newer than the node time at which it was
  first seen: a source that lags shows the vault's past. Mints, the queue and claims are aged by id. `i1` leaves out
  of the sum the applied mints of deposits the finalized block does not have, until they are overdue by that rule;
  what it leaves out is watched by `mint-beyond-deposits`. A mint beyond the deposits for 5 minutes from its first
  sight, with the source still behind, leaves the check incomplete; that ends in `watchdog-blind`, never in a pause.
- While any such suspicion is open (`mint-beyond-deposits`, `mint-hash`, `i1`, `queue`, `unknown-claim`), young ones
  included, the relayer signs no withdrawal (`withdrawals-held`), submits no migration claim, signs no raise of the
  vault's cap and no migration, and keeps its failure flag: a source that always lags by a round costs that relayer
  what lets USDC leave the vault only. `WithdrawalStep` and `MigrationClaimsStep` share one condition: node deep,
  watchdog clean, no suspicion open, Token not fully paused, no mint mismatch, relayer not withheld.
- A bad burn record, a claim that does not match and a bad slash are read again, and cleared only by a record that
  matches; a claim that had no open record (a second payment) is never cleared. A pause of its own that Token and the
  history no longer show (its block was replaced) is sent again.
- Nothing that cannot be read holds a pause back: without the node's head time only the checks of one contract's state
  run, and a pause is still sent. Token's pause keeps two dates, the last attempt (sent again after 10 minutes, by the
  process clock if the node's time is not known) and the last pause known to have succeeded (the 7 days); a history
  that cannot be read, or is too long, is no success.
- What outsiders can make large is walked in bounded parts: what this relayer signed (the newest every run); the
  certificates of the channels whose sources cannot be listed, each read once by its place in the store and then
  watched until it is delivered; the vault's queue, each entry compared once (500 a run) and then only the unpaid bad
  ones.
- A walk keeps what it has read when a later read or the check's budget fails. For what was signed, a run is complete
  once the newest are compared: the older ones go on in the next runs, and one that cannot be read is kept to be read
  again (at most 100): unread for 10 minutes, or with the list full, the check is incomplete.
- A `VoteOutcome` whose relayer id Registry, read with success and at depth, no longer holds as Applied with that
  vote start is settled as `superseded`: no more paid calls, and it is no longer a missing record.
- "Could not read" is no answer: it clears no suspicion that waits for depth, and a record that was missing and is
  not answered in this run keeps its first time and alarms.
- `mint-unverified`: an evicted mint record that the archive, complete up to its id, does not hold cannot be
  compared. While the archive is behind, or its copy is not final, the check is incomplete.
## Rewards

`loops.ParticipationStep`, `MintHistoryStep`, `PayeesStep`, `CloseStep`, `PayoutStep` and `SliceStep` (spec 5.9.4). All need the genesis time (`CycleView.Genesis`).

A derivation has three answers. It agrees: the certificate is signed. It contradicts the source: never signed, critical alarm (`participation-differs`, `payout-differs`). An input is not at hand (`loops.ErrNotAtHand`): not signed, a plain warning names the input, tried again. The source's own record, read at depth, is always required.

The split the relayer derives is Rewards' own (`PayoutParts`): each eligible member's share is split with the `ownerShare` in force when the epoch ended; the owner's part and the rounding go to its `csReturn`, the rest pro rata to its payees; a payee part below 0.001 of the pot is nobody's and stays in the pot, and a member for which Rewards holds no Payees at the close (an empty list is a list, and is signed for a node without delegators) is paid its owner's part only.

Before a Payout part is signed, the payees Rewards holds for each member are compared with the list this relayer signed. If they differ it signs no part of that epoch (critical `payees-differ`); with no list of its own it only says so.

| Certificate | What the relayer checks it against |
|---|---|
| Participation of Mint | the payload rebuilt from Mint's call history (mints, witness reports, set changes) |
| Participation of Tally | the conditions that can be read: members, `done <= expected`, the sum of `done` against the agreeing submitters of the hourly `getDigests` readings (the whole epoch must have been seen), hash and format |
| Participation of Attest | the conditions that can be read: members, `expected <= 16` (an epoch from a `t0` inside a day touches 8 UTC days), `done <= min(expected + 4, 16)`, hash and format (no getter shows its reports and penalties) |
| Payees | the delegations of the epoch start, read in the first day of the epoch once the deep block is past that start: of the rule's term, made before the start, ending after the start plus 25 hours; so every relayer signs one list, whenever it reads. A delegation of the term without a start is an error for that member. The first list signed stands |
| Payout | the split of spec 5.9.4 (`PayoutParts`) over the inputs read from Rewards' call history |

Payees and Participation are relayed from the end of their epoch on and are dropped, with alarm `epoch-expired`, once the following epoch has ended. The alarm ends when a later epoch's certificate of that type is applied, or after one more epoch.

Mint's and Rewards' histories are read from their first call, oldest first, at most 20 pages of 100 rows a step. Mint's is read by `MintHistoryStep`, in the background: every cycle while it is behind (not read through, or the Mint participation of the last ended epoch is not signed and Rewards still takes it), else every 10 minutes; `ParticipationStep`, every 10 minutes, signs from what is kept. Anybody can lengthen that history with failed calls: 2,000 rows a cycle are read, two rows a call. The calls above the deep block are counted from the newest row down to it, within the same budget; not reached, the history is not read through in that step. That holds up to about 40 failed calls a second (2 s blocks, 10 confirmations). A block with more rows than a page is read through page by page, and the place is lost only once its rows were read from one side to the other without it. Only what an open epoch needs is stored, with the row reached, so a restart goes on from there. A block replaced at or below that row, or a history that no longer shows it, sends the reading back to an older stored state or to the start. That older state is taken only when the history has just shown its row, so one that is lost too leads to the start. A step is stored in one transaction. What was read is compared with the contract's channel counters and current signer set; a history that does not match them is an input not at hand. Nothing of a row is stored as it came, since anyone can call these contracts with any parameters: each call is read at once into the few bounded values the reading uses, and a call of another shape keeps only its id, kind and time. Only calls the replay may need wait for their state rows (relay, mint, reportMintSigs, closeAccounting, with arguments of the method's types and, of a relay, a certificate type the replay uses); of any other call a successful state row is enough. A waiting call is stored under its own key; the reading of a step is bounded, the number of waiting calls is not. As for the node, a call whose state row is not there 1,000 blocks later changed nothing: if it did, the epoch is not at hand where a counter or set of the contract shows the call missing (a mint, a set, a participation or status relay), and a lost report or payee list shows as a payload or split that differs, which is not signed. Signatures are counted over the certificate Mint applied, and by what Mint answered, which the node keeps in the call's state row: a report counts as many members as it added (`ok <joined> <marks>`; `mismatch` adds none), and an epoch whose signatures do not give that number is not at hand. A `mint` that answered `applied` takes its certificate from the values sent when they are in a usual BigDecimal form, else that of the deposit id from Mint's record, else the archived record, else the deposit read in the vault at a finalised block. A call without an answer counts only if its values can be read and, for a report, are those of the mint; else the epoch is not at hand. A replaced block drops every stored state that holds anything learnt from it or from a later one. A history that cannot be stored is logged and read again the next step, and does not stop what follows from it. Past sets of a copy are known from the Genesis and SignerSet relays in its history (a copy shows only its current set); the membership checks of Tally and Attest use Registry's sets.

`CloseStep` calls `closeAccounting` at most 5 times a cycle. `SliceStep` calls Token's `register()`, which runs Token's lazy work, once in an hour slot nobody has taken; while Token is paused (no slot is taken then) once in an hour that has no snapshot yet, because a replay of Token's records is confirmed only by a snapshot of a later hour. `ExchangeWakeStep` calls Exchange's `register()` in the same way (random delay, once an hour), only while a replay of the debits waits for a snapshot of a later hour and the hour has none. An epoch of Mint that no call has closed is woken by a witness report, at most hourly.

## Setup commands, bootstrap and genesis

`relayer setup -config FILE` walks an operator through them, in a terminal, as the relayer's user, the relayer
stopped: the isolation checks of the start; the signer and gas keys, made if missing
(`RelayerSignerPrivate.txt`, `RelayerGasPrivate.txt`, each with a `...Public.txt` holding its address) and the secret
of `relayer ctl`; the balances; the Polygon wallet's `Bind` signature, checked before anything is spent; then what
`bond` and `apply` do, each spending call confirmed by typing `send`. It can be run again at any point, replaces
nothing and never resends a payment of unknown outcome. Without contract addresses it stops after the balances.
`relayer keys -config FILE` prints the node wallet, signer and gas addresses, also while the relayer runs.
The operator's guides are [`packaging/relayer-guide.md`](packaging/relayer-guide.md) and
[`relayer-guide.it.md`](packaging/relayer-guide.it.md); `make dist VERSION=x` builds the release archive with them.

The setup commands run in their own process and refuse while the relayer runs ("relayer running: use relayer ctl").
All take `-config relayer.toml`. Those that spend print the amount, the target and the network first, check the
balance, and can be run again after an interruption.

| Command | What it does |
|---|---|
| `keygen -out FILE` | a new secp256k1 key, mode 0600; prints only the address; never replaces a file |
| `bind-typed-data -evm-wallet 0x.. -cs-return B58 [-nonce N]` | the `Bind` typed data for the Polygon wallet to sign, and the signing key's signature of it |
| `bond -evm-wallet 0x.. -cs-return B58 -wallet-sig 0x.. [-nonce N]` | pays the missing part of the bond, then `bindBond` |
| `apply -signature-url https://.. -node-api HOST:PORT -wallet-sig 0x..` | `applyRelayer`, with the wallet and return address of the bond |
| `lock-bond -genesis-hash 0x..` | `lockBond`, only if Bonds answers the published genesis (and Registry, the genesis this relayer signed and its genesis file agree, where there) |
| `genesis-sign -token .. -mint .. -custody .. -bonds .. -exchange .. -attest .. -tally .. -rewards .. -gov .. -vault 0x.. -conservative-price 0.02 [-t0 MS] [-yes] [-sign-genesis 0x..] [-sign-without-own-url]` | shows the genesis, compares it with those the other founders published, asks for `sign`, signs and publishes `certs/Genesis/0.json`. It refuses when another founder published another genesis or `publish.dir` holds one, and see below for a new or lost store |
| `submitter-calldata [-vault 0x..]` | `{to, data}` of `setSubmitter` for the Polygon wallet to send |

Notes:

- A genesis anyone links on a first-wave Bonds reaches every locked bond (spec 5.6.3 item 3). `bond`, `lock-bond` and
  `ctl lock-bond` read Bonds' genesis again right before they send and refuse a value that is unread or differs from
  any this relayer knows. `ctl lock-bond` takes Registry's genesis as the published one: while Registry has none, lock
  with `relayer lock-bond -genesis-hash`, the relayer stopped.
- If a bond payment's outcome is unknown, `bond` stops. Check the wallet's history; only if the payment did not
  happen, run it again with `-previous-payment-failed`.
- **A genesis is signed once, so all must sign the same one.** Before it signs, `genesis-sign` reads
  `certs/Genesis/0.json` of the other founders (`relayer.founders`, or set 0 without a list) at the URLs of their
  applications in Registry, and counts a file only with that founder's own signature.
  - Agree on one `t0` (a full hour, in ms) before anybody signs, and give it to all with `-t0`: `-yes` is refused
    without it, because two founders who sign on the two sides of an hour would sign two geneses that differ in `t0`
    alone. Without `-t0`, and asked for `sign`, it takes the `t0` of the genesis found there and says so; the first
    founder to sign takes the current hour.
  - If a founder published another genesis it refuses, also with `-yes`, and shows both hashes and the fields that
    differ. Find out with the other founders which one is right before anybody else signs.
  - A founder that has published none, or whose file cannot be read, is named and does not stop it: compare the hash
    with that founder by hand.
  - `-sign-genesis 0x<hash>` signs the genesis of that hash although another founder published another one, so that one
    founder cannot hold up the rest. Use it only for the hash agreed with the others: enough of them must sign it.
- While the relayer runs, the genesis is relayed once more than half of set 0 signed it. Bonds gets it when every
  founder signed, or after 24 hours; a founder left out runs `lock-bond`.
- **Founders.** Every founder sets `relayer.founders` to the node wallets of all the agreed founders (3 to 8, its
  own included), the same list at each. `BootstrapStep` sends `activateBootstrap` (after a random delay of up to two
  minutes) only when every founder of the list has applied and is qualified by Registry's own reading, and no applicant
  outside the list is qualified. There is no time limit: a smaller or different set 0 comes only from the operators
  changing their lists. In the last 10 minutes before 00:00 UTC it is not sent while a founder is qualified only by
  the previous day's values, which Registry would no longer count if the call ran the next day. Without a list the relayer attests and never sends. While Registry is in `Bootstrap` and this is
  not so, the alarm `bootstrap-waiting` is on, and `ctl status` and `ctl pending` say who has not applied, who lacks
  which condition, which stranger is qualified and how many applications are not on the list.
  - **Stranger applications.** Registry holds 8 applications (so at most 8 founders), an application costs no bond,
    only its sender can cancel it, and it lapses after 30 days. With F founders, `9 - F` strangers keep one founder
    out; and since a condition counts with more than half of the other applicants, `F - 1` strangers that never vote
    are enough for nobody to qualify. The way out is to deploy Registry and Bonds again, before anything of value
    exists. Keep the address of Registry private until the activation.
  - **By hand.** Any applicant can still call Registry's `activateBootstrap` from its node wallet, which founds
    whoever is qualified then. **Before the second wave is deployed, the founders compare the members of set 0
    (`getRelayers`, the `Active` ones) with the list they agreed on.**
- **The first hour.** A vault view is the vault at the start of an hour of block time, so the hour in which the vault
  was deployed has none: until the first full hour after it, no `VaultView` is signed or held, and no digest of that
  hour. Token and Mint take `cap`, `dailyCap`, the conservative price and `t0` from the genesis (spec 5.14), and
  deposits are minted. What reads the held view waits: withdrawing a bond (`no vault view yet`; a release takes 30
  days anyway) and a migration.

## Linked wallets behind an applicant

One donor is enough by default (500,000 CS of one-year delegations from wallets other than the node wallet; a vote
can ask for more donors), and a donor may be a wallet the applicant's holder funds. No
condition excludes that: one more hop would evade it, it would hit honest donors, and anybody could disqualify a
rival by sending CS to its donors. Instead, whoever votes is shown what may link the wallets. It changes no
condition, attestation, vote or signature.

From the one-year delegations that count today, one hop back:

- **direct**: a donor received CS from the applicant's node wallet or `csReturn` wallet, or is that wallet;
- **common source**: two donors received CS from the same wallet, or one donor from another;
- **across relayers**: a donor, or a wallet that funded one, delegates to another relayer or applicant, funds its
  donors, or is its node or `csReturn` wallet.

A transfer counts when it came before the donor's delegation, and a source when what it sent is at least 10 % of
what the donor delegated. A source that sends to 20 wallets or more, each at least a tenth of what the donors got
from it on average, may be an exchange or a service: the notice says so beside the link. Anybody can do that on
purpose, so the link still counts among the possible ones.

```
relayer ctl links <relayer id or wallet>
relayer links -node-api HOST:PORT -registry <Registry's address> <wallet>
```

`ctl status` and `ctl pending`, `relayer-tui` and the console show a line at each application; the first one says
`links being read` while the histories are read in the background. The second command needs no configuration, key
or store, for a node that votes and runs no relayer.

**It needs a node with the whole history.** A pruned node, such as one started from a published snapshot, keeps
only the newest blocks and gives none of the older transfers: the result then says that the links were not checked,
or from which date the history was read, never that there are none. Such a node can give `-node-api` the address of
somebody's full node: the answer is then that node's word, so ask a second one too, and not the applicant's own.

Bounds of one reading: 10 pages of 100 transactions for each wallet, 200 wallets, 90 seconds. What they leave out
is said.

## Running the relayer

```sh
make -C relayer gen build TAG=<tag>
relayer version                      # the tag, and the sha256 of the binary: the version the relayer sends
relayer run -config /etc/credits-relayer/config.toml
```

The build is reproducible: the same sources, Go toolchain and `TAG` give the same bytes (`make build && sha256sum
bin/relayer > a && make build && sha256sum -c a`). The version the relayer sends to the contracts is the sha256 of
the executable it runs.

### What it needs

- **A Credits node with the full history** (not pruned): the records that left a contract are rebuilt from it.
- **Linux 6.7 or later** when `[replay]` is set: the confinement of the replay executor needs Landlock ABI 4.
  `replay.allow_unconfined = true` runs it on an older kernel, with less protection.
- **The executor** started in its module form (executor-community-4 and later): beside `replay.executor_jar` stand
  `contract-executor-core.jar` and `sc-api-support.jar`.
- **`replay.classes`**: the hashes of your own build of the deployed contracts (see "Source archive and replay").
- **Keys** in `keys.dir`, isolated as described above; `run` checks it before it reads any key.
- **A public URL** (`publish.public_url`, HTTPS): the other relayers read your signatures there. A renewed
  certificate in `publish.tls_cert` is served without a restart. A server that cannot reach its own public URL (NAT
  without hairpin) takes its files as unreadable and posts every signature on Registry, which costs CS.

### Balances to keep

| Where | What for | How much |
| --- | --- | --- |
| Node wallet (CS) | relays, posts and deliveries (`deliverCs`, for every deposit and every claim of 0.1 CS or more, shared among the relayers by turns); each costs about 0.02 CS and is not refunded; paid reads | above `credits.min_balance_cs` (alarm `cs-low`) |
| Submitter account (POL) | vault updates and pauses, refunded by the vault's gas pool; payments of the vault's queue and the users' claims, advanced and refunded within limits ([What comes back](#what-comes-back)) | 2 POL (`polygon.min_submitter_pol`, alarm `pol-low`), and above it what the claims take: 0.009 to 0.15 POL each ([Claiming withdrawals](#claiming-withdrawals-for-the-users)). For 100 withdrawals, 1 POL at 30 gwei and 15 POL at 500, shared among the relayers |
| Polygon wallet (POL) | the one `setSubmitter` call | a few cents |

A pause takes about 400,000 gas, and up to 4,000,000 when it applies a pending whitelist: from about 0.01 POL at 30
gwei to 8 POL at the highest price the relayer pays (2,000 gwei). The gas pool refunds at most its
`maxRefundGasPrice`. `pause-submitter-funds` says how much to add.

### The store, its backups and restarts

`store.path` records what was signed, so that no fact is signed in two ways. What a second signature does:

- **A claim costs the bond.** The only signature that can be proven false is that of a claim (`Claim`, a withdrawal the
  vault pays) that Custody contradicts: anyone can show it to Custody, and the
  bond is slashed.
- **A second, different certificate costs no bond, but does harm.** It splits the signatures between two versions of a
  fact: neither may reach the number it needs, and a channel that takes its records in order stops there.
- The vault's own messages (`unpause`, `whitelist`, founder removals, Gov's actions) cost nothing: the vault takes one
  for each nonce. See `--replace` in "Operator commands".

So:

- **Keep the store and the publish directory (`publish.dir`) on separate backups, and never restore an old snapshot of
  the whole machine without the mark `store-lost` (`relayer run -store-lost`).** A signature that was published but
  never posted or claimed, and that neither your store nor your files hold any more, cannot be found. The facts come
  from settled records and signatures are deterministic, so signing it again normally gives the same bytes; it is a
  different one only if the sources changed in between.
- Before the first signature of a subject the store does not hold, the relayer reads its own file of that subject in
  the publish directory, takes an own signature found there, and signs nothing else for it.
- The mark `store-lost` stays in the store for good. It is set on a first start that finds, or cannot rule out, a trace
  of your signer (files, claim index at `publish.public_url`, posts on Registry), whenever something of yours is found
  that the store lacks, or by `relayer run -store-lost`. With it, each new signature is first asked for at your public
  URL and in Registry's posts (and at the peers, for copies of yours); no answer means that subject waits, and what its
  contracts show as applied is not signed at all. The cost is one request per new signature. Only
  `relayer run -clear-store-lost` removes it, at the risk above.
- `publish.public_url` must be reachable from the server itself. `relayer.own_url_unreachable = true` is for one that
  cannot: the URL is then not asked and alarm `own-url-unchecked` stays on.
- A store is marked when it is made new, by whichever command. The mark goes when a genesis is signed, or when
  `relayer run` has made its restart checks and found no trace of a lost store. While it stands, or with `store-lost`,
  `genesis-sign` asks `publish.public_url` for `certs/Genesis/0.json`: another genesis there is refused, none is signed
  over, and when the URL cannot be read it refuses too. `-sign-without-own-url` signs all the same; if a genesis was
  signed and lost, that makes a second, different genesis signature. Founders who run the relayer before the genesis
  are asked nothing.

At each start, and until it has read its posts on Registry, nothing is signed (alarm `restart-unchecked`, tried again
every 30 s). The first start reads them all, which takes several tries on a long history; the store keeps how far they
were read, and a later start goes on from there. The watchdog and the pauses go on. When the alarm clears, the claim
index may still be unread: nothing new is signed then until `publish.public_url` answers (alarm `own-index-unread`).

It also reads again the calls it sent and did not see done, writes again the claim files that are gone, and pauses
if the block of a burn signed in the last 24 hours is no longer in the chain.

A node wallet with no record in Registry only watches (`watch-only`): it keeps the archive and runs the watchdog,
and signs and sends nothing.

### The cycle

Every `relayer.cycle_interval` the relayer reads the chains, runs the watchdog, offers a pause if one is needed,
then runs the loops, each with its own deadline: a loop that fails, hangs or crashes does not hold the others. While
the watchdog does not finish, nothing is signed. `status.json` carries the alarms, the watchdog's state, the fees of
24 hours, the paid reads of the day, the balances and the running replays.

### Alarms

An alarm that repeats writes at most 20 lines in a cycle of a step (a critical one is still written once after them),
and the next cycle says in one line how many were left out (`alarm lines left out`); the alarm itself stands as before.
An error longer than 4 KB is cut in the log, with the number of errors left out.

| Alarm | What to do |
| --- | --- |
| `watchdog-failure` | An invariant or a record does not hold and a pause was offered. Read `evidence/` and tell the other relayers. |
| `signed-burn-removed` | A burn you signed is no longer in the chain. Check your node, then tell the other relayers. |
| `incident-accepted` | You accepted a finding (`relayer ctl incidents`): it stands until `accept-incident <check> <id> --undo`. |
| `pause-polygon-missing` | Critical: a pause is wanted and no finalized Polygon block is read, so the vault cannot be paused from here. Fix the Polygon RPC that does not answer; meanwhile ask another relayer to check the vault is paused (`relayer ctl status`). |
| `claim-waiting` | A withdrawal you signed could be claimed for its user and has waited more than an hour. Check the submitter's POL (`pol-low`) and the log of the step `ClaimPay`; the user can claim it with the claim page. |
| `queue-waiting` | A queued claim of the vault could be paid and has waited more than an hour. Check the submitter's POL (`pol-low`) and the log of the step `QueuePay`; anyone can pay it from the claim page. |
| `vault-update-stale` | An approved vault action, or a signed update, has waited more than an hour. `relayer ctl pending` shows it: check the members that have not signed, the submitter's POL (`pol-low`) and `vault-action-held` / `vault-action-unusable`. |
| `watchdog-blind`, `watchdog-unreadable`, `source-unreadable` | Something cannot be read. Check your node and the Polygon RPCs. |
| `step-hung`, `step-panic` | A loop did not end in time, or crashed. Read the log; report a crash. Restart if it does not clear. |
| `step-cut` | A loop was ended by its time limit three runs in a row; the log names it (`step=`). Loops that read much keep their place and go on in the next run, so this means that one run is too short for a single part of the work: the node answers very slowly, or a record is very large. Check the node; report it if it stays. |
| `traces-unavailable` | Fewer than two Polygon RPCs give `debug_traceTransaction` (one, with `polygon.trust_one_trace_source`). A claim sent through another contract that matches no record then blocks the bond release of that vault set. Add an RPC that traces. |
| `trace-disagree` | Two RPCs trace one transaction differently; neither is believed. Check them. |
| `trace-too-large` | A trace is too large to read; the log names the transaction. After 3 readings it is read once an hour. |
| `trace-timeout` | A trace does not come in the time of a reading; the log names the transaction. After 3 readings it is read once an hour. |
| `store-lost` | Expected after a restore or a new machine; it stays. Check that `publish.public_url` answers from the server. |
| `restart-unchecked` | Nothing is signed yet: Registry's posts are not read. Check the Credits node. When it clears the posts are read; the own claim index is another matter, see `own-index-unread`. |
| `own-index-unread` | Your own claim index was not read in the minute after the start: nothing new is signed until `publish.public_url` answers from the server. The log and `relayer ctl status` give the last error. For a server that cannot reach its own URL, set `relayer.own_url_unreachable = true`. |
| `claim-file-missing` | The claim index lists a withdrawal whose file is gone; it is not signed. Restore `claims/<id>.json`. It clears once the claim is paid on the vault. |
| `withdrawals-held` | The watchdog has an open suspicion: no withdrawal is signed until it is settled. Read the log for what it found. |
| `own-url-unchecked` | `relayer.own_url_unreachable` is on. Remove it if the server can reach its public URL. |
| `version-unadmitted` | The running build's hash is not one Registry admits: Attest, Tally and Registry refuse what it sends with its version (its signatures still count, and nothing is paused). Update the build, or have this version admitted (`admitVersion`). `relayer ctl status` shows the running build beside the version Registry holds of you. |
| `console-down`, `console-panic` | The web console is configured and does not serve (port taken, token file missing or readable by others), or one of its requests crashed. The relayer goes on; read the log, fix it and restart. |
| `genesis-missing` | Registry holds a genesis and its file is neither here nor at any member that was asked: without its T0 this relayer signs no `BandDay` and nothing of the rewards (Participation, Payees, Close, Payout). The members are asked again every 10 minutes and the file, once fetched, is kept in `publish.dir` and served on. If it stays, copy `certs/Genesis/0.json` of a member's `publish.dir` into yours: it is taken in the next cycle. |
| `head-stale` | A cycle took so long that the node's head was read again before a step (it holds for 60 s), and that reading failed or says the node is not in sync: what needs a block at depth (`Burn`, the Exchange certificates, withdrawals, the archive) is not signed in this cycle. Check the Credits node. A slow cycle whose second reading is good raises nothing. |
| `submit-behind` | For ten minutes no submit step has read the queue of certificates to its end: there are more than one step reads, or the node answers slowly. Nothing is skipped: withdrawals and signer sets are read first in every step, and the rest goes on where the last step stopped. Check the node and `relayer ctl pending`. |
| `signer-key-not-held` | A contract's copy of the signer set (the log names them) holds this relayer with another key than the one it runs with: it was restarted with a new key before the set that carries that key reached the copy. What it signs with the running key does not count there; critical while no copy holds the running key. The signatures it made with the former key for certificates still open are left in place until a target of theirs holds the new key, so the set that carries it can still complete. Wait for that set, or restart with the former key file until it has arrived. `ctl status` says the same. |
| `rewards-history-behind` | Rewards' history has not been read to its end for more than an hour of this relayer's clock (a first start, a lost store, a slow node): it derives no payout and takes no payees from it meanwhile. A pass that is cut keeps what it read and goes on at the next step; if the alarm stays, look at the node. |
| `payees-unsigned` | Past the first hour of an epoch a member of Rewards' copy has no list of payees derived here (the log names the members and why: the delegations are not read; critical in the last 6 hours of the day in which they can be read), or a list derived more than an hour ago is not signed, because this relayer may not sign now (the watchdog has not passed, the restart checks). The lists are read in the epoch's first day whatever the watchdog says and are signed as soon as signing is allowed, until the end of the next epoch. A member whose list does not reach `T` signatures is paid its whole share at its `csReturn`: its delegators get nothing for that epoch. |
| `payouts-unverified` | A `Payout` part on its way was never seen by this relayer (Rewards shows only the epoch it closed last), so what Exchange applied of `payouts` cannot be compared. Nothing is paused and signing goes on. It stays until the part is delivered. After four epochs no part of then can be received any more (spec 5.7.4): what the two ends differ by is set aside and everything after it is judged. The alarm then stays, with `parts` and `sum`, until the operator accepts exactly those (`accept-incident payouts-unverified 1`): check them first, a false part applied before can be among them. Nothing is paused at any point. |
| `applied-unverified` | Some applied ids of `mintOrders` or `credits` could not be compared one by one with what their source issued: more than 256 applied between two complete runs, a new relayer, or a source record that is kept nowhere. The channel sums still count them, but a false pair made to keep a sum is not seen there. Nothing is paused; said once for a stretch. Also: a signer-set copy is at a nonce of which Registry keeps neither the set nor its hash, so it cannot be compared (said while it is so). |
| `parked-list-differs` | A stored list of parked balances does not give the root Token holds, for longer than the history takes to show what changed it: the list is not served until it does, so the owners in that bucket cannot make their proof from this relayer. The log names the bucket. Check that your node is in sync, read the log of the step `Parked` and see whether an `archive-gap` or `replay-failed` alarm stands (the leaves come back from another relayer or from a replay). If it stays, tell the other relayers. |
| `parked-table` | Token has made three quarters of the 8,192 buckets it can make for parked balances. Once all are made nothing more is parked: nobody's money is touched, and the ledger grows again (spec §3.3 items 42 and 43). Give your node's executor more heap, as item 42 says, and tell the other relayers. |
| `watch-only` | Expected before `apply`. Otherwise check the node wallet and `contracts.registry`. |
| `cs-low`, `pol-low`, `pause-submitter-funds` | Add CS or POL. |
| `pause-state-old`, `evm-disagree` | Check the Polygon RPCs: they are unreachable or disagree. |
| `vault-hour-unread` | The vault at the start of an hour was not kept and a Polygon RPC no longer has it. Nothing to do for the next hours; to recover that one, use providers with older states ([Polygon sources](#polygon-sources)). |
| `vault-hour-changed` | Critical: a finalized Polygon block has another hash than when the vault was read in it. Check the Polygon RPCs. |
| `cert-conflict` | Two different facts for one key, or something of yours elsewhere differs: that subject is not signed. Check that only one relayer uses these keys, that the store is the newest, and your node. |
| `mint-mismatch`, `mint-differs`, `mint-list-full`, `mint-unreported`, `mint-unverified`, `mint-history-incomplete`, `deposit-gap`, `deposit-invalid`, `order-differs`, `order-missing` | A deposit and Mint do not agree, or cannot be followed. Compare the deposit on Polygon with Mint; tell the other relayers. |
| `bond-withdrawable` | Your bond is cleared and still in Bonds, where a majority can still slash it: withdraw at once. If you were expelled (you did not leave yourself), run `relayer ctl leave` then `relayer ctl withdraw-bond`, one right after the other; Registry refuses its half of the leave, Bonds takes its own, so go on. A leaver needs only `withdraw-bond`. An expelled member can run `leave` at once, before the BondClear. |
| `channel-lag`, `channel-mismatch`, `copy-lag`, `relay-lag`, `relay-refused:<target>`, `decision-undelivered`, `decision-expired`, `epoch-expired`, `unconfigured-target` | Something is not delivered. Check the node wallet's CS, that all contracts are configured, and `relayer ctl` status of the channel. |
| `bootstrap-waiting` | In `Bootstrap`: the founders of `relayer.founders` are not all applied and qualified, or a stranger is qualified, or the list is empty; `activateBootstrap` is not sent. See "Setup commands, bootstrap and genesis". |
| `burn-record-differs`, `applied-differs`, `debit-record-differs`, `exchange-record-differs`, `stored-hash`, `status-differs`, `set-differs`, `set-lost`, `set-unbound-key`, `set-waived-key`, `set-grace-key`, `unbound-keys`, `genesis-differs`, `genesis-refused`, `conditions-day-differs`, `participation-differs`, `payout-differs`, `payees-differ`, `framed-member`, `vault-view-differs`, `band-params-unknown`, `band-ratchet`, `flag-not-rederived`, `flag-off-unrelayed`, `vote-outcome-not-rederived`, `vault-action-unusable`, `vault-action-held`, `bind-invalid`, `bond-bar`, `bonds-wallets`, `applications-full`, `delegation-expiring`, `decision-contradiction`, `shortfalls`, `shortfall-past`, `slashed-member-in-set`, `slash-withheld`, `uphold-without-record`, `withdrawal-gone` | A record does not agree with what the relayer derives, or a duty is close to its limit. The log names the record; the relayer does not sign what differs. Tell the other relayers. |
| `archive-gap`, `replay-late`, `replay-failed`, `replay-malformed-row`, `replay-executor-listener`, `replay-unconfined`, `rebuild-mismatch`, `archive-peer-refused`, `timed-reads` | The archive cannot rebuild or confirm records, or the day's paid reads are spent (`getPause`'s have a count of their own and are never refused). Check the node's history, the executor and `replay.classes`. `replay-failed` gives in the log why a replay ended, an executor that does not start among the causes (Java, the executor's jars, the kernel): the records it was to give, such as withdrawals that have left Token's 512, wait until it runs. |
## Several transactions at once, turns and the wallet hold

**One allocator.** Every transaction of the node wallet (certificates, attestations, digests, votes, CS delivery,
pauses, the paid reads, the setup commands) goes through `credits.Node.Send`. Up to `credits.max_in_flight` (8; 1
sends one after the other) are in flight at once, plus one place for the urgent calls (the reads Token's emergency
pause needs) and one that only the pause itself takes. A call also waits while the node wallet's balance does not
cover the max fees and amounts of those in flight and two max fees more.

**Inner ids.** The relayer uses only multiples of 16: the next is the first above the chain's last id and every
recorded one. A wallet program takes the last id plus one, so it does not collide. Id, contract, method and content
hash are stored (bucket `inflight`) before the call is handed to the node. A resend keeps id and content. While a
call of one subject (one certificate at one target; Token's pause) may still land, the next call of that subject
takes its id, after the chain was read: only one of them can land. A new id is given only once the chain shows that
the first landed or can never. The node accepts gaps and refuses an id more than 1,024 below the highest used.

To learn whether a recorded id landed, the allocator reads the wallet's history (`TransactionsGet`; the node answers no
question about one inner id). Strangers' transfers are in it too: only the wallet's own rows end the search, by the id
or by the block time. A search longer than one call reads goes on at the next call from the block it reached. Token's
pause waits at most 2 seconds for it and then sends with a new id; the contract refuses a second pause.

**What goes together.** `SubmitStep` decides certificate by certificate, then sends the chosen ones at once. Signer
sets go one per target, and nothing else goes to that target in the same step; `Burn` and `ExchangeDebits` one at a
time, the next once the chain shows the one before; two certificates of one subject (a relayer's status, a flag, a
decision) one after the other.

**Turns.** The members of a target's copy, in signer order, start at a place that depends on the certificate and the
target. The first sends at once, the one at distance d after min(d,4) x `credits.submit_turn` (15 s), from distance
4 on plus a random 0 to 60 s, and only if `getCertDone` still shows nothing. A refusal or a lost relay moves the
start on by one. It is only an order among honest relayers: none relies on another having sent.
`relayer.submit_delay_max` no longer delays certificates to Credits (it still spreads the genesis relays).

**Wallet hold.** `relayer ctl wallet-hold [--for 30m]` (30 minutes by default, at most 4 hours) frees the node
wallet for a wallet program. It lists what this relayer alone has to send meanwhile, starts no new transaction,
waits for those in flight and answers "the wallet is free until HH:MM"; when an outcome stays unknown it names the
call, and the hold stands. Reading, the watchdog, signing, publishing and everything on Polygon (its own key, the
vault's pause included) go on; the other relayers submit in turn. Paid reads wait too. Token's
emergency pause is still sent, with an inner id at least 64 above the chain's last. The hold ends by itself, also
after a restart; `relayer ctl wallet-release` ends it at once; a second `wallet-hold` replaces the end. `ctl`
commands that send from the node wallet are refused meanwhile. `ctl status`, `status.json` (`walletHeldUntilMs`) and
the log show it.

**Measurement.** `e2e/run.sh WORK_DIR load` (CI: run `relayer.yml` by hand with `load`) queues 20 deposits with a
conversion while the three relayers are stopped, starts them and counts to the last `Mint` and the last `MintOrder`;
`load.json` holds the result. On a CI runner, without and with this section's changes (runs 51302123400 and
51314819536):

| 20 deposits, three relayers | one call at a time, random delay | several in flight, turns |
|---|---|---|
| last `Mint` | 59.3 s, 47 blocks | 3.8 s, 3 blocks |
| last `MintOrder` | 143.7 s, 114 blocks | 49.3 s, 39 blocks |
| `mint` calls (refused) | 39 (24) | 20 (0) |
| `MintOrder` relays (refused) | 29 (16) | 20 (0) |
| other calls (refused) | 54 (12) | 70 (0) |

## Operator commands (`relayer ctl`)

Everything an operator does while the relayer runs goes through `relayer ctl` (or the [web console](#web-console),
or the [terminal interface](#terminal-interface-relayer-tui)). The command talks to the running
relayer over a Unix socket (`control.socket`); the relayer is the one sender, so nothing is ever sent twice from two
processes. Every command that changes something is shown first (the calls, the highest fee, the warnings) and asks
`proceed? [y/N]`; a plan is good for 10 minutes, runs once, and is refused if what it was built on has changed.
`unpause` of Token and `prove-false-claim` also ask the watchdog's judgement again right before sending.

`pause` is the exception: nothing that changed since the plan refuses it, and Token and the vault are paused
separately. One that cannot be read, or cannot be paused now, does not hold back the other; the answer says what went
out on each chain, and the exit code is 0 only when every pause asked for was sent.

```sh
relayer ctl [-config path] [--json] [--yes] <command>    # -config defaults to /etc/credits-relayer/config.toml
```

Exit codes: 0 done, 1 error (or an outcome that is not known), 2 refused by a contract, 3 not confirmed. With `--json`
the answer is JSON on standard output and everything meant for a person is on standard error. `--yes` skips the
question, except for `prove-false-claim`.

### Access

Run the command as the relayer's user (`sudo -u credits-relayer relayer ctl status`). The socket answers only that
user (`SO_PEERCRED`), its directory is 0700, and every request carries the secret of `<keys.dir>/ctl.secret`: the
contract executor runs third-party code as the same user, and it is kept out of the key directory. The relayer makes
the file at start. With the key directory read-only (the systemd unit above), make it once by hand, then restart:

```sh
sudo -u credits-relayer sh -c 'umask 077; openssl rand -hex 32 > /var/lib/credits-relayer/keys/ctl.secret'
```

### Looking

```sh
relayer ctl status       # this relayer: record, bond, sets, pauses, vault, watchdog, alarms, balances, fees
relayer ctl pending      # votes, certificates and their signers, vault updates, claims, late decisions
relayer ctl alignment    # one row per channel: counters, lag, accumulator match, missing keys
```

In `alignment`, `lag` is how far the target is behind the source, and `acc` compares the two accumulators: `yes`,
`NO` (equal counters, different contents: tell the other relayers and check your node), or `-` while the counters
differ. A lag that goes away by itself is delivery in progress. Send again when a key stays under `missing` for more
than an hour, or `channel-lag` or `relay-lag` stands:

```sh
relayer ctl resend burns                       # all that the channel misses (one call per certificate, may take minutes)
relayer ctl resend burns --key 120 --key 122   # only these
relayer ctl why Burn 120 Custody               # why a relay was refused, in the contract's own words
```

`why` runs the refused call again on a replayed copy of the contract, so it needs `[replay]`.

### Pauses, votes and proposals

```sh
relayer ctl pause --evidence reason.json                  # Token and the vault; the file is published as evidence
relayer ctl pause --evidence auto --contract vault        # the watchdog runs now and must find a failure
relayer ctl unpause                                       # --unfounded if the pause had no ground: agree on it first
relayer ctl vote application 4 yes
relayer ctl vote proposal 12 no
relayer ctl propose cap "" "30000|6000"                   # kind, key, value
relayer ctl execute 12
relayer ctl attach-reserve-list 12 reserve-list.txt
```

One pause per node wallet in 7 days: a second is refused with the date the next is allowed. Quote values that hold
`|`. `propose`, `vote proposal` and `execute` warn when the vault would not take the action, and when a raise and a cut
of the cap both wait (the older one is signed first; if the later one is applied first, the older one is voted again).

Gov checks only the format of a `param` value; its range is checked by the contract that holds the parameter, after
the vote, and a decision it refuses is lost with its week. So `propose` and `vote proposal` also warn when a `param`
value is outside the fixed range of its target: `ownerShare` 0.5 to 0.8, `bridgeFeeRate` and `swapFee` 0 to 0.01,
`bridgeFee` 0 to 1, `conversionRate` 0 to 0.1, `conversionMax` 0 to 100, `delegationMin` 500000 to 100000000,
`minDonors` 1 to 64, `maxDonorShare` up to 1, `creditsConfirmations` 10 to 10000. Rates and shares are fractions
(0.005 is 0.5 %). Limits that depend on another value (the fee against the smallest deposit or withdrawal,
`conversionMin` against `conversionMax`) are not checked before the vote.

### Membership and the bond

```sh
relayer ctl set-signature-url https://relayer.example.org/sig
relayer ctl cancel-application
relayer ctl set-return <base58 wallet>
relayer ctl rotate-signer --new-key /var/lib/credits-relayer/keys/signer-2.key
relayer ctl leave
relayer ctl leave --no-wallet-sig       # only after 180 days of inactivity, when the wallet's key is lost
relayer ctl lock-bond
relayer ctl withdraw-bond
relayer ctl withdraw-bond-deposit
relayer ctl release-excess-bond
relayer ctl appeal 3 --evidence appeal.txt   # the chain keeps the file's hash: publish the file yourself
relayer ctl return-slash 3
relayer ctl pay-reserve 7                    # sends every entry of the reserve list of proposal 7
relayer ctl deliver-cs                       # or: deliver-cs <base58 wallet>
```

`pay-reserve` sends every entry: Bonds says how many are paid, not which, so a paid one answers `already paid`; an
entry the free reserve cannot cover is named and stays. On a node that gives no reason both show as refused.

**Before you leave.** Rewards splits an epoch's pot among the members it has when the epoch is closed. Leaving in
the middle of an epoch gives up that epoch. An epoch you served in full is also lost, for you and your delegators,
if you leave after its end and before its close. The close normally follows shortly after the end, and 2 days after
it when an input is missing. So `leave` refuses while the last ended epoch is not closed, or when that cannot be
read, and names the epoch; run it again once `getAccounting(<epoch>)` of Rewards shows `"closed":1`. Once an epoch
is closed its payouts are fixed, and leaving loses nothing of it. `--give-up-epoch` leaves all the same. A leave
sent without this command has no such check.

`unpause` of the vault shows the checks the watchdog fails for, again when it runs, and is not refused for them.

The vault counts the signatures of one message only, and `--unfounded` makes another message: it bans the relayers that
paused from pausing for 30 days. If the members sign different ones, none reaches the number needed and the vault stays
paused. So `unpause` shows, before the question, what the members have signed for this nonce and who signed it, and warns
when it differs from yours. To change a message you signed, run the command again with the right flag and `--replace`: it
shows the signed message and the new one. Without `--replace` another message is refused.

`set-return`, `rotate-signer` and `leave` send to Bonds first, then to Registry. If Registry's call fails after Bonds
took it, run the command again.

`rotate-signer` first reads all that Registry checks and refuses, with the reason, what Registry would refuse: Bonds
would keep the new key for good. If Registry's half fails all the same (a lost call, a node that is down), your bond's
key and your record differ until you run the same command again with the same file: it then sends Registry's half
alone. The new file must be in `keys.dir` (`relayer keygen -out FILE`).

**When to restart with the new key.** Keep the relayer running with the old key after `rotate-signer`: each contract and
the vault take the new one only with the next signer set. The answer of the command and `relayer ctl status` name the
contracts, and the vault, that still miss it. When none does, `status` says "restart now": set
`polygon.signer_key_file` to the new file and restart `relayer run`. It then signs again, with the new key, the same
certificates, vault messages and unpaid claims that the old key signed and that are still needed. Restarted too early,
it logs which contracts do not hold the key yet: they take none of its signatures until they do. Keep the old file
until then.

### Signing with the Polygon wallet (cold wallet)

`set-return`, `rotate-signer` and `leave` need a signature of the Polygon wallet, which the relayer never holds:

1. `relayer ctl leave --typed-data-out leave.json` prints the typed data and the address that must sign it.
2. Sign that JSON with `eth_signTypedData_v4` in the wallet that holds that address (MetaMask: from a page console,
   `await ethereum.request({method: 'eth_signTypedData_v4', params: [address, json]})`; or a hardware wallet).
3. Paste the `0x...` signature at the prompt, or run the command again with `--wallet-sig 0x...`.

The signature is checked against the expected address before anything is sent.

### The founders' and the members' signatures for the vault

```sh
relayer ctl sign-whitelist 0x1111...,0x2222...
relayer ctl sign-founder-removal 0x3333...
relayer ctl sign-founder-removal-cancel 0x3333...
```

Each publishes this relayer's signature at the vault's next nonce; the update is sent once enough members signed. As
`unpause`, each shows first what the members have signed for that nonce, and signs another message in the place of one
you signed only with `--replace`.

### A false claim the relayer could not attribute

```sh
relayer ctl prove-false-claim claim.json --signatures sigs.txt   # one 0x... signature per line
```

It refuses a claim that Custody records, shows whose key each signature is, and always asks: each call is paid.

Also worth knowing:

- `bond` with a stale nonce is refused by Bonds after the payment was made (the deposit is not lost). Run
  `relayer bond` again with `-nonce` set to the current one.
- Before `genesis-sign`, start `relayer run` once until its restart checks pass, stop it, then sign; and compare the
  genesis hash shown with the other founders before typing `sign`.
- For wallet and explorer authors: csUSDC that a wallet received only through relays is not in the node's token
  holder list until that wallet makes a transfer. `balanceOf` is right; `register()` lists the caller.

### Accepting an incident that stays for good

A false record that was once proven stays on chain for ever. The check that found it then fails for ever, and this
relayer signs nothing but `Burn`, `SignerSet` and risk-lowering decisions, even after the colluders are gone.

```sh
relayer ctl incidents                                                     # what is listed, with its evidence
relayer ctl accept-incident burn-record-differs 41 --reason "see report"  # asks for the number; --yes does not skip it
relayer ctl accept-incident burn-record-differs 41 --undo
```

Accept only after all of these: the colluders' keys are out of the signer set (`status`, the sets); the loss, if any,
is covered and published; the other operators have read the same evidence and agree. Read the values shown against the
chain yourself first.

| Check | Can be accepted |
|---|---|
| `burn-record-differs`, `mint-hash`, `fabricated-slash` | yes |
| `applied-differs` (the number is the channel: 1 `mintOrders`, 2 `credits`, 3 `payouts`) | once at depth; not while only suspected. A signer set Registry never made in a copy: its number is 100 plus the contract's, once at depth |
| `payouts-unverified` (number 1: payout parts never seen and set aside) | yes; it only silences the alarm |
| `debit-record-differs` (the number is the first debit of a range) | once the range is at depth; not while it is only suspected, or compared again after a replaced block |
| `unknown-claim` (a claim the vault took without its record) | only once it is paid, and only while `i1` passes (the loss is covered again) |
| `unknown-claim` of a queued claim | no: it is not paid yet |
| `queue` | no: it leaves the check by itself once the claim is paid. The vault has no call that voids a queued claim |
| `i1`, `shortfalls`, `mint-beyond-deposits`, `mint-mismatch`, `unbonded`, `copies`, `i23`, any other | no: it clears by itself, or money is missing now |

- Exactly one finding is accepted: the check, the number and what was found. If the values change, or another finding
  appears, the check fails again.
- It is kept in this relayer's store only. Nothing is sent to a chain, and every operator decides for itself. A lost
  store loses the acceptances: accept again.
- While it stands the alarm `incident-accepted` stays on, `status` and `incidents` show it, and `status.json` names the
  check and the number.
- Every finding of these checks is kept, however many, and `incidents` lists them all. The evidence, the log and the
  alarm of a failure name the lowest 16 ids not accepted, and `count` says how many there are.
- An accepted burn record is never signed: its id is passed and later withdrawals are signed. I1 counts it as what
  Token's request says (0 without one), so a payment of the false record still breaks I1. Undoing brings all back.
- After `fabricated-slash` is accepted signing does not restart: the slashed member stays in Bonds' copy without a
  bond, so `unbonded` keeps failing and cannot be accepted. The way out is that member's own `leave`.
- It ends no pause: Token and the vault still need their `U` signatures. No other condition for signing changes.

## Web console

The same operations as `relayer ctl`, as pages in a browser, for one person on their own server. It is off unless
configured, and it listens on a loopback address only.

```sh
sudo -u credits-relayer relayer console-token -out /var/lib/credits-relayer/keys/console.token
```

```toml
[control]
console_listen = "127.0.0.1:8547"
console_token_file = "/var/lib/credits-relayer/keys/console.token"
```

Restart the relayer, then from your own computer:

```sh
ssh -o ExitOnForwardFailure=yes -L 8547:127.0.0.1:8547 server   # and open http://127.0.0.1:8547
```

Sign in with the content of the token file. **Never expose the console**: no port forwarding on the server, no
reverse proxy, no `0.0.0.0`. It speaks plain HTTP, which only the SSH tunnel protects.

The tab that signed in keeps its secret in the page's memory only, and never loads another document: the menu's
pages are put in place of what is shown, each after the console has proved that the answer is its own. So a reload
(F5), a typed address or a bookmark opens a page with no secret, which shows the state and asks you to sign in
again before it prepares anything; whatever answers on the port then finds nothing of the tab's. While the
connection is lost the page says so and takes its menu away until the console answers again: restore the tunnel and
wait, or open a new tab and sign in. Close the console's tabs when the tunnel ends, and do not type the token if
`ssh` reported that the port was taken, or
while the relayer raises `console-down`: another program may be answering on the port. Over plain HTTP it can show a
false sign-in page, which the console cannot prevent. After a doubt, make a new token file.

- Every operation is shown first, with its calls, fees and warnings, and is sent only after you tick the box and
  confirm. A plan is good for 10 minutes and runs once. Overrides such as `--replace` are off until you turn them on.
- A session lasts 12 hours, and a tab that changes nothing for 30 minutes has to sign in again. Change the token by
  removing the file and making it again: all sessions end at once. Wrong tokens are refused and logged (one line a
  minute, with their number); the right one is always taken.
- What needs a file or a key on the server (`keygen`, `bond`, `apply`, `lock-bond`, `genesis-sign`) stays on the
  command line.
- What the pages show is read at most every 30 seconds (the channels: every 5 minutes), and again after an operation.
  The dashboard updates itself only while the console proves that it is the one answering; on an answer without that
  proof the page drops the tab's secret, takes away its links and stops. It then says "This answer is not signed by
  the console this tab signed in to": the relayer was restarted or your sign-in has ended (12 hours), or another
  program answers on the port. The page cannot tell which, so in each case close the tab, check that the relayer runs
  and that the tunnel is up, and sign in from a new tab. A tab that was only idle for 30 minutes is told so by the
  console itself, and gets a link to the sign-in page. The token is typed on the sign-in page only.
- **Pending** (applications, proposals, decisions, claims) is read with paid calls, so no page reads it by itself:
  "Read again (paid)" does, at most once in 10 minutes, and the pages show its age. After an operation it is marked old.
- The paid reads of the operator, from the console and `ctl` together, are at most 100 of the day's
  `timed_reads_per_day` (a fifth of a smaller budget), so that the relayer's own are never short of them.
- A web address inside a proposal's value shows as "(address hidden)" on the pages; the confirmation of a vote shows it
  whole.
- Cookies are not bound to a port: a program serving another port of `127.0.0.1` on your computer may receive the
  console's cookie, with which it can read the pages but change nothing and cause no paid read. To change something a
  tab needs the secret it got when you signed in, which it uses to sign its requests and never sends again; a new tab,
  a reloaded page or a reopened browser shows the pages and links to the sign-in page before it prepares anything.
- On a shared computer other local programs can reach the tunnel's port: sign out when done.
- If the console cannot start, the relayer runs all the same, with the alarm `console-down`.

## Terminal interface (`relayer-tui`)

A full-screen interface for the operator, over SSH or on the server. It is a client of the control socket, as
`relayer ctl`: the same `-config`, the same user, the same secret file, and no operation or rule of its own. Each
operation is prepared, shown as `ctl` shows it, confirmed and executed by the relayer.

It is a program apart from the relayer, built from a module of its own (`cmd/relayer-tui`), so that none of its
libraries is in the relayer: the relayer's `go.mod`, dependency versions and build do not change with it
(`cmd/relayer/deps_test.go`).

### Install

Build it on the same tag as the relayer and put it beside it. `make gen` first ("Thrift generation").

```sh
make gen && make tui                                     # bin/relayer-tui
sudo install -m 0755 bin/relayer-tui /usr/local/bin/relayer-tui
sudo -u credits-relayer relayer-tui                      # -config /etc/credits-relayer/config.toml by default
```

It needs no unit of its own: it runs while you use it. Updating it does not touch the running relayer.

### The home screen (80x24)

```
Relayer: Home                                                  read 12:00:00 UTC
pause: none | watchdog ok | alarms 1
relayer 3: Active (active), founder false
  version v1 (admitted yes), running build v1 (admitted yes)
watchdog ok, last cycle 2026-12-26 12:00 UTC
Token pause: none (nonce 0, since -, full until -); next own pause from -
vault: paused false, withdraw only false, user USDC 100, cap 20000, daily cap
  3000 (block 0, 0s old)

Alarms
! cs-low
  Add CS or POL.

Balances
node wallet 12.5 CS  LOW
submitter 3.0 POL
Polygon wallet 1.0 POL
fees: 0.4 CS in 24h, 2.9 CS in 7d; 3 timed reads today, 0.02 CS

Waiting for you
paid read of 12:00:00 UTC, 0s ago (R reads again, at most once in 10 minutes)
-- 7 more lines: pgdn --
[ctrl+p] PAUSE  [v] votes  [p] pause  [m] membership  [c] channels
[i] incidents  [a] all operations  [R] paid read  [?] help  [q] quit
```

The second line is on every screen: the pauses, the watchdog, how many alarms and, as `critical 2+`, how
many of them are critical at least (the watchdog's failure and those the relayer always raises as critical; the status
does not give an alarm's level, so one that is critical only in some cases is not in that count: read the alarms). Alarms carry the same meanings as in the web console, critical
ones first; a balance is marked `LOW` while the relayer raises its alarm.

### Keys and screens

| Key | |
|---|---|
| `ctrl+p` | **Pause**, from every screen: the plan of a pause of Token and the vault, sent with `y` |
| `v` | Votes and proposals: `f` vote yes, `n` vote no, `e` execute |
| `p` | Pauses: `p` pause with a reason or a file, `u` unpause, `i` incidents |
| `m` | Membership and CS: bond, exit, return wallet, key rotation, claim of CS, the hold of the node wallet |
| `c` | Channels: `s` send again, `w` why was it refused, `r` read again |
| `i` | Incidents: `a` accept, `u` take back, `f` prove a false claim |
| `a` | Every operation of `ctl`, searched by name |
| `R` | Read what is pending (paid) |
| `esc`, `?`, `q` | Back, help, quit (on the home screen; `ctrl+c` anywhere) |

- **Confirmation.** The answer is No: only `y` sends, once the question has been on the screen for a second and no
  other key came in the last half second, so a held or impatient key sends nothing. A plan longer than the screen has
  to be paged to its end first (a jump with `end` does not count). A false claim takes the word `yes` typed, an incident its number. A plan is good for 10 minutes; an expired
  or refused one says so and nothing is sent again by itself. When the answer is lost, or a chain does not say what
  became of a call, it is shown as **not known**, never as done or failed.
- **The emergency pause.** `ctrl+p` takes the watchdog's finding as evidence, as `ctl pause --evidence auto`. When the
  watchdog finds nothing, the relayer refuses that, and the form asks the reason: `ctrl+p`, type the reason, `enter`,
  read the plan, `y`. The reason is published as the evidence. The pause is tried even while the interface shows the
  connection as lost.
- **Reads.** As the web console: the status at most every 30 seconds, the channels at most every 5 minutes and only
  while looked at. What is pending is read with paid calls, so never by itself: `R`, at most once in 10 minutes (in
  one run of the program; the relayer's daily share of the operator's paid reads holds across all of them).
- **The Polygon wallet.** For `set-return`, `rotate-signer` and `leave` the typed data is written to a file, whose
  path is shown (mode 0600, of the relayer's user; `-typed-data-dir`, the temporary directory by default). Sign it
  and paste the `0x...` signature.
- **Files** (evidence, reserve list, claim) are named by their path on the server.
- **Lost connection.** The last state stays, marked old with its time, and no action but the pause is taken until the
  relayer answers again. A read that is only slow is marked overdue, not lost.
- **Terminal.** 80x24; `NO_COLOR` is honoured, and nothing is said by colour alone. Text of the chain and of peers is
  cleaned of control characters before it is drawn.

## False claims, BondClear and unbound keys

Four steps of `internal/loops`, which the cycle runs:

| Step | Suggested interval | What it does |
| --- | --- | --- |
| `ProverStep` | 1 min | proves in Custody each key of the signer history that signed a false claim, one paid call a key a step: the signatures the vault took first, then those only found in an input, then the peers' claim files, read once an hour, 64 a step. A refused proof waits (10 minutes, 1 hour, then daily) by claim, and the key's next claim is tried. Of the peers' claims of one key, 4 judged false and 4 not judged yet are kept; none replaces one not tried |
| `FalseClaimStep` | every cycle | signs `FalseClaim` for Custody's records Bonds has not taken (relaying a missing `Bind` first), calls `returnSlash` 60 days after an unanswered appeal |
| `BondClearStep` | 1 min (each wallet once an hour) | signs `BondClear` at the canonical time of Decision 28 |
| `SlashUnboundStep` | 10 min | relays a missing `Bind`; 7 days after Bonds applied the set, calls `slashUnbound` for a key that cannot be bound |

The vault's claims are read from `vault_deploy_block` on, 40 windows of `log_window` blocks a call, and Token's history
20 pages a call: the first `BondClear` after a new start waits until both are read through.

A claim that came through another contract has no signatures in the transaction's input. `Env.ClaimCalls` gives the
calls inside a transaction (`ClaimCall`: target, input, reverted), from a trace (`debug_traceTransaction`) or the
transaction's own input. Each call has its frame type, the contract it ran as, its input and whether it, or a frame
above it, was reverted. Only a trace attributes such a claim: `CALL` frames run by the vault, not reverted, read at
offset 0 as the vault reads them, that fit the event, agree, and carry signatures the vault takes (all good, ascending,
its threshold of its set at the block). A wrapper's input, and a claim further inside a call, is a hint for the prover
alone.
A source that does not answer leaves the claim pending; it is asked again. Until a claim that is not Custody's payment,
or cannot be compared with it, is attributed, no member of the vault's set at that block gets a `BondClear`, and
`false-claim-unattributed` stands. This includes an honest migration claimed through a wrapper while no trace is wired.

A pause counts for `BondClear` from the first pause of its episode to its unpause, on Token and on the vault (a full
level that runs out leaves the single level), for the relayer that opened it. Token's pause is
replayed from the successful calls of its history (sets applied, pauses, approvals), so the end of an episode is the time
of one call, whenever it is read; a set's members are Registry's record of it. The replay stops at the first call still
open (a `relay`, or a `pause` or approval of a wallet of any set Token may hold), and one without a state row is waited for at most 1,000 blocks. No
`BondClear` is signed while a copy's set is older than the exit or still holds the wallet, or before the vault is read past its removal.

Each peer's claim files get their own share of a step's time and reads, the first
peer rotating; a file that cannot be had after four tries raises `peer-claims-unreadable`.

Alarms (`slash-withheld` is the watchdog's): `false-claim-differs`, `false-claim-unattributed`, `claim-ledger-full`,
`bondclear-vault-differs`, `unbound-inert` (only the owner can act, with `lockBond`), `unbound-not-bound`.

`SlashUnboundStep` slashes only when Registry holds a Bind of the member's node wallet for that key, signed by the
Polygon wallet the record itself names: Registry takes a Bind only from the node wallet, so it is the member's own act,
also when the bond's wallet is another. Without one the critical `framed-member` is raised instead; a Bind that cannot
be read makes no call. An applicant whose Registry wallet is not its bond's fails the B condition.

The watchdog also compares the VaultView that Token, Mint and Bonds hold with the own vault at that hour:
`vault-view-differs` (critical, no pause; also for an hour past the own finalized block). It stays, across restarts,
until the contract holds another view that agrees. A view or a vault that cannot be read raises `watchdog-unreadable`,
and `watchdog-blind` after an hour; only a state older than 3 hours that the RPC no longer serves is left unsaid.

## Drift check against the real contracts and vault (plan Task 37)

- `internal/contracts/channels_real_test.go` recomputes every source end of `getChannels()` from
  `testdata/common/records.json` with the relayer's certificate keys and record hashes, and the digest of the last
  snapshots against `certs.digest_words`. Both files come from `scripts/gen_fixtures.py`.
- A dispatch with `-f fixtures=true` regenerates the fixtures and fails on any difference from the committed ones; the
  `vault-abi` job does the same for the vault ABI.
- `internal/evm/anvil_test.go` (tag `anvil`, job `anvil`) runs the relayer against the real `UsdcVault` on a local
  Anvil: deposits, claim, signer set, caps and refund, pause, the shared vector's digest, the gas of `pause` against
  `minPauseGas` and `maxPauseGas`, and the `callTracer` answers in `internal/evm/testdata/trace` (`TRACE_UPDATE=1`
  rewrites them). Locally: `forge build` in `contracts/evm`, then
  `ANVIL_REQUIRE=1 go test -tags anvil ./internal/evm -run Anvil -v`.
