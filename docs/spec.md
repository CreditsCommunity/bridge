# USDC bridge for Credits: specification

Status: draft, revision 9.36 (2026-12-30, decided by the owner: the vault's gas pool also refunds the gas of withdrawals, §6.3); revision 9.35 (2026-12-30, relayer only: a relayer sends the claim of each withdrawal for its user, §7.10); revision 9.34 (2026-12-30, relayer only: bought CS go straight to the wallet, §7.6); revision 9.33 (2026-12-29, relayer only: what a free getter answered is given again while the
state of its contract is the same, §7.10); revision 9.32 (2026-12-29, decided by the owner: one delegator is enough for the delegation condition; the
defaults are 1 donor and a largest share of 100 %, D18); revision 9.31 (2026-12-28, relayer only: no depositor is turned away from the delivery queue, §7.6); revision 9.30 (2026-12-28, approved by the owner: `getPause` and `getMarket` answer without the block
time, so they are free getters, §5.7.3, §5.10; revision 9.29, 2026-12-27, relayer only: of the claims a relayer may deliver, the longest due go first,
§7.6; revision 9.28, 2026-12-27, relayer only: a paid read that fails does not give its subject up for the day,
§5.8; revision 9.27, 2026-12-27: relayers deliver Exchange's claims from 128 claims up, at once from 256,
§5.7.3, §7.6; revision 9.26, 2026-12-27, relayer only: the oldest withdrawals are signed first and a record Token no longer shows is read from the archive, §7.4; revision 9.25, 2026-12-27, approved by the owner: Exchange answers `getBand`, the held band without the block time, §5.7.3; revision 9.24, 2026-12-27, approved by the owner: a signer set Registry never made in any copy is a failure of the watchdog, §7.5, §7.11, I29; revision 9.23, 2026-12-26, approved by the owner: the watchdog fails when a target applied what its source never issued, §7.5, §7.11, I29; revision 9.22 (2026-12-26, owner: Token and Exchange keep the record hash of their last 256 applied records, `getApplied`, §5.5.3, §5.7.2, §7.11; revision 9.21, 2026-12-26: from 512 claims up relayers deliver Exchange's claims early, §5.7.3, §7.6; revision 9.20, 2026-12-26, owner: Mint takes a deposit id up to 4,096 above the vault view, §5.5b; revision 9.19, 2026-12-25, owner: several certificates in one call, the parking of small balances in Token, and the relayer's money lane, §5.4, §5.5.2, §7.5, §7.10; revision 9.18, 2026-12-25: the fixes of the second full review in the contracts and the vault; revision 9.17, 2026-12-25: what the stress tests of the relayer changed: a turn begins when the target can take the certificate, and the payees of an epoch are read on its first day and signed when the relayer may sign, §7.10, §5.9.4; revision 9.16, 2026-12-24, owner: the bridge fee is 0.5 % of the amount with a minimum of 0.05 csUSDC on every deposit and withdrawal, the rate a new parameter `bridgeFeeRate`, and Token's bound of a mint order's fee follows it; revision 9.15, 2026-12-24: a queued claim of the vault whose payout fails is set aside and any entry is paid by its index, §6.3, and the deposit fee at launch is 0.1 POL, §11; revision 9.14, 2026-12-24: the node owner gets at least 50 % of a relayer's reward; revision 9.13: what a relayer signs again after it rotated its key, §7.4 and §7.8; revision 9.12, 2026-12-23: what building the relayer changed, below; revision 9.11, 2026-12-22: the Registry displacement rule that closes final-review I-4, with a stated limit, and the Rewards clamp of `done` to `expected`; revision 9.10, 2026-12-21: the final review's fixes, below; revision 9.9: what the implementation of the split plan changed; nine Credits contracts from revision 9.6, ten since revision 9.9). Revision 9 (2026-12-10) made the Credits
side seven contracts coordinated by relayer certificates, decision D25, because the node refuses any transaction above 100 KiB and the single contract is
about 300 KB of byte code; folds in decision D24 and every SPEC-AMEND ruling of the Credits contract build,
Tasks 1–19), after the security review in
[reviews/2026-11-06-spec-security-review.md](reviews/2026-11-06-spec-security-review.md), the
re-review of the owner's decisions in
[reviews/2026-11-06-decisions-re-review.md](reviews/2026-11-06-decisions-re-review.md), the
third review in [reviews/2026-11-06-third-review.md](reviews/2026-11-06-third-review.md), and the
review of decision D18 in [reviews/2026-12-08-d18-review.md](reviews/2026-12-08-d18-review.md).
Decisions D1–D25 are taken ([§14](#14-open-decisions)); the questions revision 9 leaves to the owner are in
[superpowers/specs/2026-12-10-split-open-questions.md](superpowers/specs/2026-12-10-split-open-questions.md)
(Q1–Q8, cited where they apply; the text follows each recommended default). The vault is built against this
document (`contracts/evm/`, deployed on Polygon Amoy) and needs no change for revision 9. The single Credits
contract of revision 8 is built (`contracts/credits/legacy/`, Tasks 1–19) but cannot be deployed; the ten contracts
of revision 9.6 and the relayer are not built yet (the split plan's shared library, Tasks 1–8, is). The owner accepted the defaults of Q1–Q8 on 2026-12-11
(Q7 was then superseded by the `SET0_HASH` genesis of revision 9.1, and Q2 changed from (A) to (B) in revision 9.5). **Revision 9.1** (2026-12-11) answers the
security review of revision 9 (1 Critical, 6 High, 10 Medium, 8 Low; `notes/2026-12-11-spec-rev9-security-review.md`,
local): where each finding is handled is in [§15](#15-review-findings-and-where-they-are-addressed). **Revision
9.2** answers the re-review of 9.1 (N1–N10) and **revision 9.3** the re-review of 9.2 (P1–P5), in the same
file, both mapped in §15. The re-review of 9.2 found no Critical or High finding; Q9 was accepted by the owner.
**Revision 9.4** answers the check of revision 9.3 (R1–R4, same file), adds the per-channel checksums, an
order-independent accumulator at each end (owner decision 2026-12-11, an alarm, never a gate: [§7.11](#711-channel-checksums)) and folds in the wording that
the split plan (`docs/superpowers/plans/2026-12-11-credits-split.md`) and its pre-flight scan relied on.
**Revision 9.5** (owner decisions of 2026-12-11, after the size spike of the split plan's Task 6b) raises the
byte-code target to 90,000 B and the deploy gate to 100,352 B (98 KiB, measured as the node's `to_byte_stream`),
replaces the size estimates with the spike's measured live code ([§5.15](#515-size-budgets-and-deploy)), and adopts
Q2 option (B): Custody applies end-of-life bond releases from Gov decisions of kind `bondRelease`, still refusing
any release that breaks a condition it can check itself ([§5.6.5](#565-end-of-life)).
**Revision 9.6** (owner decision 2026-12-12, after the split plan's Task 9 stopped on size and the re-partition study
`notes/2026-12-11-bridge-repartition-study.md`, local) makes the Credits side **ten contracts**. Custody splits into
**Custody** (withdrawal records and proofs) and **Bonds** (CS bonds, keys, slash reserve, end of life); Token splits into
**Token** (the csUSDC ledger) and **Mint** (the mint path and the mint witness); Exchange stays whole, takes its daily band
by certificate and receives no decision. Four certificate types are new: `FalseClaim`, `BondClear`, `BandDay` and
`MintOrder` ([§5.4](#54-certificates)). Slashing stays provable by anyone in Custody, but the confiscation now reaches
the bonds by a `FalseClaim` certificate at a majority, which a signing coalition can withhold for N ≤ 14
([§3.3](#33-what-is-not-protected) item 25). A source-level pruner in the assembler is a precondition of every contract
([§5.15](#515-size-budgets-and-deploy)). Where an earlier fix (C1, H1–H6, N1–N10, P1–P5, R1–R4, the channel accumulator,
the `getCertDone` answer set, Q2-B) lived in a contract that split, it now lives in the half named in §15.
**Revision 9.7** (2026-12-12) answers the review of revision 9.6 (`notes/2026-12-12-spec-rev96-review.md`, local: 2
Critical, 3 High, 8 Medium, 7 Low): bonds are inert until their owner locks them (C-1), Token credits a pending mint
order in full when blocked (C-2), an appealed slash returns after 60 days unless two thirds `uphold` it (H-1, owner
decision option (b)), `BondClear` and `BandDay` are pure functions of on-chain values (H-2, M-7), mint orders are never
dropped (H-3), and the Mediums and Lows of §15.
**Revision 9.8** (2026-12-12) answers the check of revision 9.7 (same file, section "Check of 9.7": 1 Critical, 2
Medium, 5 Low): the genesis locks a set-0 bond only when that member's set-0 key signed it (N-1), the reverse
watchdog check compares against Custody's record or the archive checked by replay (N-2), Bonds keeps a 2,048-bit
done-set of `FalseClaim` ids instead of a window (N-3), and §3.3 item 32 states the self-slash and appeal route as
the bound on a held leaver's bond (M-8, L-c).

**Revision 9.12** (2026-12-23) records what building the relayer changed in its duties: no contract, certificate or
constant changes. It corrects the accepted residual of a majority (§3.3 items 3 and 38, §5.6.4) and rewrites the
watchdog (§7.5), the submission of certificates (§7.10) and the order of the pauses (§8.9).

**Revision 9.10** (2026-12-21) records the fixes of the final whole-branch review: **C-3** a `SignerSet` needs a **majority** of the
current set, in every Credits copy and in the vault (claims, mints and the other facts keep `T`); **C-2** Bonds' two thirds count the
ex-members whose bond Bonds still holds, so a slash cannot lower the bar of its own appeal (this closes the delayed two-thirds attack);
**C-1** the vault refuses `maxCsPrice` above 10^12 and a relayer signs `Mint` with `min(maxCsPrice, 10^12)`; **I-1** a bond never listed
and never slashed frees its keys when it leaves, locked or not; **I-2** `cancelAsk` pays its caller directly and the last 256 claim slots
are for rewards and returned asks; **I-3** a `reimburse` entry is paid in full or stays unpaid; **I-4** is an open item (closed in revision 9.11, §14.2).

**Revision 9.9** (2026-12-21) records what building the split plan (Tasks 1 to 38) changed: a tenth contract **Rewards**
(the reward accounting, split from Tally after Tally with accounting measured 112,329 B), the replay rule of `Decision`
(age 14 days, skew 1 hour, idle eviction of subjects), the per-slash subjects of kind 12 and the pooling date judged on
`executedAt`, the reimburse key lock, the two-thirds N of departed nodes, the owner-approved Attest size target of
95,000 B, and the runtime facts of Tasks 8b, 36 and 37. Three questions stay open ([§14.2](#142-open-items-of-revision-99)).

**Revision history.**

| Rev | Date | Change |
|---|---|---|
| 9.36 | 2026-12-30 | Decided by the owner, 2026-12-30: the fee paid at the entry pays the exit too. **Vault** (§6.3): after a successful `claim` (paid or queued), and after an `executeQueued` or `executeQueuedFrom` that paid at least one entry, an eligible sender is refunded from the gas pool, at most 0.1 POL (`MAX_GAS_FEE`) a claim or paid entry, never taking the pool below half of `gasPoolTarget` and never past half of `maxRefundPerHour`; signed updates keep their rule. `gasPoolTarget` is 20 POL at launch (50 before). No new storage, parameter or ABI change; the pool is not yet built, so no migration. A withdrawal is credited the calldata of its canonical encoding at most. The check of a claim's shape moved unchanged to `VaultSigLib`; the vault's code is 24,512 bytes (24,314 before). I20 extended. The relayers' texts follow when they send these calls |
| 9.35 | 2026-12-30 | Relayer only. A withdrawal reaches the user's Polygon address by itself (owner, 2026-12-30): a relayer sends the vault's `claim`, which is open to anyone and pays only `to`, from its submitter account, once the signatures reach the threshold, in turn, so that one relayer advances the gas once (§4, §7.4, §7.10, §9). The claim page stays as the fallback. New setting `claim_payments` (on), alarm `claim-waiting`. No contract or certificate changes |
| 9.34 | 2026-12-30 | Relayer only (§7.6); decided by the owner, 2026-12-30: CS arrive in the wallet directly. A depositor's claim is delivered whatever CS its wallet holds (before, one with 0.1 CS or more was left to call `claimCs`). Every other claim of 0.1 CS or more is delivered once it is 1 minute untouched, not after 30 days; a claim below 0.1 CS still waits 30 days, or goes earlier from 128 claims up as before. A refused claim goes after those never tried also below 128 claims. The relayers pay about 0.02 CS for each of these deliveries. No contract change; `claimCs` stays. |
| 9.33 | 2026-12-29 | Relayer only. A relayer gives again the answer of a free getter while the state of its contract is the same, for at most 5 s and 5 blocks after one run, and for 60 s once a second independent run a confirmation depth later has answered the same (`credits.read_cache`, on by default). A wait for depth served by a confirmed answer is backed by two runs that agree, both possibly older than the wait (§7.10). No contract, certificate or condition to sign changes |
| 9.32 | 2026-12-29 | Decided by the owner, 2026-12-29: node owners have already delegated their CS, locked for a year, from one wallet, so **one donor is enough**. The delegation condition stays 500,000 CS of one-year (`Anni`) delegations from wallets other than the node wallet; Attest's defaults are now `minDonors` 1 and `maxDonorShare` 1.0 (were 2 and 0.7) and its caps `minDonors` 1 to 64 and `maxDonorShare` above 0 and at most 1.0 (were 2 to 64 and at most 0.90). Both parameters stay, so a vote can ask for more donors again (lowering the risk, at once; going back waits 7 days). Attest's code changes; no certificate, answer format or vault change |
| 9.31 | 2026-12-28 | Relayer only (§7.6). The queue of depositors was 256 and turned the next one away: after 300 cold deposits at once a load run delivered 263 claims and then none, and a depositor has no CS for the fee of `claimCs`. The queue now turns nobody away and keeps a depositor whose delivery was refused three times or more, tried once a day. A depositor is left to collect its own claim only from 0.1 CS of its own up, the highest fee a wallet signs for `claimCs`: with any balance, as before, whoever sent it 0.001 CS kept its CS out of reach for 30 days |
| 9.30 | 2026-12-28 | Approved by the owner, 2026-12-28. Exchange **`getMarket`**, **`getCreditWindow`** and Token **`getPause`** no longer read the block time: they take the time of the contract's last recorded call, so all three are free getters on a real node. Answer formats unchanged; every other getter and every state-changing method keep the block time. `vwap7` is that of the 7 days before the day of the last recorded call; `getCreditWindow`'s room is the real one or less (hours since that call are not rolled out); `getPause` can still say `kind` 2 after `fullUntil` when no call came since, so the reader compares `fullUntil` with the time of the node's last block (§5.7.3, §5.10). New: Exchange **`getAsksFrom(from, count)`**, a page of the order book from index `from` in `getAsks`' order and format, at most 100 lines (§5.7.3). The relayer believes a plain `getPause` only when it is no older than what it already knows (§5.10) |
| 9.29 | 2026-12-27 | Relayer only (§7.6). In a load run 64 % of the `deliverCs` calls (2,959 of 4,614) were refused and paid: a call cannot be read before it is sealed (about 2.6 s), and every relayer went through the claims it might deliver in one order, so that those behind caught up with the first and paid for the same claims. Each relayer now sends first the claims whose turn there came first: those it is the first for, then those of a relayer that did not send them in time. A step, which is cut after 20 s, sends for the depositors whose turn has come reading and sending one after the other, gives the new ones their turn, then sweeps, each part for its share of the time: reading all of them before the first send left no time to send under load (load run of revision 9.29, every run of `Deliver` cut). The turns, their times, the 16 a step and the thresholds are unchanged |
| 9.28 | 2026-12-27 | Relayer only. A paid read a relayer makes before it signs (`getConditions`, `getApplication`) or a call of its admission and flag steps (`updateStatus`, `activate`) that a transient error stopped is made again after a wait, at most 8 times a day per subject. The conditions of the relayers a `ConditionsDay` lists are read over as many runs as they take, each once. No check before a signature and no contract changes (§5.8) |
| 9.27 | 2026-12-27 | **Claims delivered earlier** (§5.7.3, §7.6, §9, §11; relayers only, no contract change). In a second load run the claims table stood at 700 to 799 for 5.5 minutes and a conversion found no room: with the thresholds of 9.21 a wave's claims, all younger than 10 minutes, had 68 places between 700 and 768. Early delivery now starts at 128 claims, not 512, and the 10 minutes' minimum ends at 256, not 700, so that a table at rest below 128 and a wave of 600 new claims stay below 768. The cost: relayers pay the delivery, about 0.02 CS each, of more of the buyers' claims, those above 127 that their owners have not collected. |
| 9.26 | 2026-12-27 | Relayer only. After an outage the oldest withdrawals are signed while reads are slow: a source record that Token's list getter does not show is read from the relayer's final archive before the single getter, and `WithdrawalStep` signs the compacted withdrawals first with at most half of its time, the kept ones with the rest, at least one of each a step. No condition to sign and no contract changes (§7.4) |
| 9.25 | 2026-12-27 | Approved by the owner, 2026-12-27. Exchange answers **`getBand()`**: `day\|ref\|floor\|ceil` of the held band, in `getMarket`'s formats, without the block time, so that a wallet shows the accepted price range without a paid call (§5.7.3). Exchange only; Token does not change |
| 9.24 | 2026-12-27 | Approved by the owner, 2026-12-27. A signer set Registry never made, in any copy, is the critical failure `applied-differs`: every copy is compared whole with Registry's own set at the copy's nonce, and the operator can accept one such set (§7.5, §7.11, I29). No contract changes |
| 9.23 | 2026-12-26 | Approved by the owner, 2026-12-26. The watchdog judges what `mintOrders`, `credits` and `payouts` applied against what their sources issued, and the members of the signer-set copies at the same nonce: a difference is the critical failure `applied-differs` (§7.5). The channel checksums stay an alarm in every contract and for every other channel; on these three the relayers' watchdog now pauses on them (§7.11, I29). No contract changes |
| 9.22 | 2026-12-26 | Owner: Token and Exchange keep the `recordHash` of their last 256 applied records (`mintOrders`, `credits`) and answer `getApplied` (§5.5.3, §5.7.2, §7.11). Nothing is refused because of it; certificates, windows and channels are unchanged |
| 9.21 | 2026-12-26 | **Room in Exchange's claims table** (§5.7.3, §7.6, §9, §11; relayers only, no contract change). A buy or a conversion opens a claim only below 768 claims, and relayers delivered a buyer's claim after 30 days, so about 768 purchases of 1 CS or more kept every new conversion from buying for 30 days (seen in a load run with 840 buyers and depositors). From 512 claims up relayers deliver younger claims too, oldest first, until the table is below 512. |
| 9.20 | 2026-12-26 | Mint takes a deposit id below `vaultView.nextDepositId + 4,096`, was + 256 (owner): the view comes once an hour, so about 256 deposits an hour were credited and 256 small ones delayed everybody (§5.5b, §9, §11). `mintedBelow + 256`, `T`, the view, the certificates, Token's windows and every record count are unchanged. The watchdog compares an evicted, unarchived mint by its order or from Mint's history, and does not judge I1 while unseen applied mints exceed what it can take off (§5.5b, §7.5) |
| 9.19 | 2026-12-25 | Speed and holders (owner, 2026-12-25). **Batches** (§5.4): `relayMany` in Token (`MintOrder`), Custody (`Burn`) and Exchange (`ExchangeCredit`), `mintMany` and `reportMany` in Mint: up to 16 certificates in one call, each signed as before, one answer for each. No certificate, threshold, window or channel changes. New getters `getCertsDone` (Token, Mint, Custody, Exchange) and `getMintsFrom` (Mint). **Parking** (§5.5.2): near `HOLDER_CAP` Token moves the 256 smallest balances below 1 csUSDC into a Merkle root; `unpark` gives them back; `getParked`, `getParkedInfo`; `getAccounts` gains `parked`, and I5 with it. **Relayer** (§7.5, §7.10): the money lane and its gate, turns by groups of 16 ids, every collected signature sent with a mint, fixed turns for `deliverCs`. Limits in §3.3 items 42 to 44 **Vault queue** (owner, §6.3, §7.10): the relayers pay it by themselves, beside the claim page's button; the vault does not refund that gas. `maxRefundPerTx` is 1 POL at launch, was 0.5 (§11). |
| 9.18 | 2026-12-25 | Second full review, contracts and vault. **Vault** (§6): nothing in the queue is set aside while USDC refuses every transfer of the vault (`TokenRefusesAll`); small claims go on during a pause whatever waits in the queue; a `kind 1` target gets 1,000,000 gas. **Exchange** (§5.7): undeliverable claims give way from 768 on; purchases use at most 150,000 of the daily window of 200,000, the rest is for conversions; `register()`. **Token**: `register()` runs the lazy work; a second migration is skipped. **Rewards** (§5.9.4): an epoch is split with the `ownerShare` in force when it ended; what the payees do not get (below the floor, or no `Payees` list) returns to the pot, not to the operator (to be confirmed by the owner). **Bonds**: every lowering of `bondAmount` starts its 30 days anew; a whole bond paid at once finds a place. **Registry**: a `Slashed` applies in every status. Limits stated in §3.3 items 40 to 42 |
| 9.17 | 2026-12-25 | What the stress tests of the relayer changed; no contract changes. **Turns** (§7.10): a relayer's turn for a certificate begins when the target can take it (the id before it applied on a strict channel, the window open, no pause), not when the certificate got its signatures: under load the turns ran out while a certificate was queued, every relayer sent it at the same moment, and all but one were refused and paid (56 % of the `Burn` relays measured). On a strict channel the turn order is shared by runs of 16 consecutive ids. **Payees** (§5.9.4): the lists are still read only on the first day of the epoch, and are the same; a relayer that may not sign on that day (its watchdog has not passed) keeps them and signs them when it may, until the end of the next epoch. Before, it signed none, and a member whose list stayed below `T` lost the epoch for all its delegators. Relayer software only: the head of the node is read again in a slow cycle and vouches for no block above the one the cycle began with; a step that is cut keeps its place; the restart checks pass over what an earlier start found settled; a signature made with a former key stays until a target holds the new one. |
| 9.16 | 2026-12-24 | Owner decision: the bridge fee, flat 0.05 csUSDC before, is `max(bridgeFee, floor(amount × bridgeFeeRate))` on every deposit and withdrawal, never above the amount and none while blocked. New parameter `bridgeFeeRate` (0.005; vote 0 to 0.01; Token and Mint); `bridgeFee` stays as the minimum. Token's bound of a mint order's fee becomes 2 csUSDC + 1 % of the order (§5.5, §5.5b, §5.9.3, §8.1, §8.2, §8.4, §11, §16.1) |
| 9.15 | 2026-12-24 | Vault queue, stress findings S1-2 and S1-3 (§6.3, §6.1, §6.4, §9). A queued claim whose payout fails (a recipient Circle has blacklisted, a failed `kind 1` payout) is **set aside**: it reserves nothing, walks skip it and `queueHead` passes it; it stays claimed and is paid by a call that names it. New `executeQueuedFrom(from, count)` pays any entry without a walk over those before it, under the reservation `claim` uses; `executeQueued(count)` is that call from `queueHead`. A queued payout is tried only with 500,000 gas left (`LowGas`). No change to `claim`, the caps, the delay, the pause or any signed message; the vault must be deployed again. Relayers read the queue behind the head too (§7.5). **Deposit fee** (owner, 2026-12-24): `gasFee` is 0.1 POL at launch, the code's top, instead of 0.01 (§11, D13, §16.1); target and refund caps unchanged |
| 9.14 | 2026-12-24 | Owner decision (replaces the 20 % of D5): `ownerShare` is 0.5 at the genesis and a decision sets it from 0.5 to 0.8, `cap` outside; the delegators get the rest. A raise waits 7 days, a cut applies at once, as before. No other change to the accounting (§5.9.2, §5.9.4, §8.4, §11) |
| 9.13 | 2026-12-24 | The rule for a rotated signing key, missing so far: the relayer signs again with the present key what its former one signed and is still needed, the same data only (§7.4 step 5, §7.8). No contract, certificate or constant changes |
| 9.12 | 2026-12-23 | What building the relayer changed. A majority can admit or reject an applicant, and its accepted residual at N = 7 is 300,000 CS, not 200,000 (§3.3 items 3 and 38). Relayer rules: watchdog (§7.5), signer sets with an unbound key, turns, several transactions at once, `post`, derived facts, first-wave mode (§5.14, §7.9, §7.10), `BandDay` for today (§5.7.3), `Payees` as of the epoch's start (§5.9.4), order of the pauses (§8.9). Corrected: the snapshot values (§7.6), the subject of a `reimburse` (§5.9.3), the ways out of a missed status (§5.6.3), the examples of §16. Contract change after all: Registry's `post` takes any type name of 1–32 ASCII letters, not only the types Registry carries (§5.8, §7.10) |
| 9.11 | 2026-12-22 | **I-4** closed, with a limit (owner, 2026-12-22): in `Normal`, on 8 `Applied` records `applyRelayer` cancels the oldest one that is 3 days past `voteStart`, never listed by an applied `ConditionsDay` and without a passed outcome, else `limit` (§5.8, §14.2 item 4). `getRelayer`/`getRelayers` gain `listed` (0/1). **Rewards** clamps a `Participation` entry's `done` to its `expected` instead of refusing the certificate (§5.9.4). **Bonds** evicts status-only wallet rows on a full table, with a `statusFloor` (§5.6.3). No new method, type or channel |
| 9.10 | 2026-12-21 | Final-review fixes. **C-3**: `SignerSet` at a majority of the copy's (and the vault's) current set (§5.3, §5.4 table, §6.3 `updateSigners`, §3.3 items 1 and 25). **C-2**: Bonds' two thirds for kind 12 and `bond` count N = copy members + ex-members whose bond Bonds holds at stake, from its own records (§5.6.4, §5.9.3, §3.3 items 32 and 38); the delayed two-thirds attack is closed. **C-1**: vault `deposit` refuses `maxCsPrice` > 10^12; `Mint` carries `min(maxCsPrice, 10^12)` (§5.5b, §6.3, §7.3, vectors `mintPrice`). **I-1**: Bonds frees the keys of a never-listed, never-slashed life on withdrawal, locked or not (§5.6.3). **I-2**: `cancelAsk` emits to the caller; buys and conversions leave the last 256 claim slots to rewards and returned asks (§5.7.3). **I-3**: a `reimburse` entry is paid in full or stays (§5.6.4). **I-4** open (§14.2). Final re-review: the C-2 shrink-and-wait variant by a majority coalition is a documented residual accepted by the owner on 2026-12-21 (§5.6.4, §3.3 item 38, §14.2 item 3), no code change |
| 9.9 | 2026-12-21 | What the split plan's implementation changed (Tasks 1–38). **Ten contracts**: **Rewards** `CsUsdcRewards` (owner, 2026-12-19) takes the reward accounting from Tally (§5.1, §5.9.2, §5.9.4); `Genesis` names ten addresses, Registry takes the flag pair (10, 1) and the channel `flags.rewards`, `participation.tally` (source 6, only digests that agree with the accepted one) and `decisions.rewards` are new, `payouts` has Rewards as source, 28 channels, 67 ends, the digest of ten contracts (§5.4, §5.8, §7.6, §7.11). **Rewards rules**: epoch current − 1 only, 80 % rule with the hourly digests through source 6, `done` only for agreeing digests, `getPayout` for the epoch closed last, early close only when every eligible member's `Payees` is in (else epoch end + 2 days), member tenure kept in Rewards, `ownerShare` raise after 7 days and cut at once, flag source 10 (§5.9.4). **`Decision` replay rule**: for an absent subject `executedAt ≤ now − 14 days` is `done` and `> now + 1 hour` is `time` (unsigned), an applied subject idle 14 days + 1 hour is evicted (256 subjects, a pending one never), Registry exempts `block` from the age check (§5.4). **Kind 12**: subjects `<slashId>:r`, `<slashId>:p`, `<slashId>` (`uphold`), `pool\|<wallet>`; the pooling date `max(slashedAt, appealAt or the uphold's executedAt) + 90 days`, judged on `executedAt`; `getSlash` `appealAt` shows the `uphold` execution time; the `reimburse` key lock (21 days + 1 hour, passed proposals only); the two-thirds N = members + nodes departed from Gov's copy in the last 90 days (§5.9.3). **Attest** target 95,000 B (owner, 2026-12-19, §5.15). **Runtime facts** (§13): the pruner's saving, ten states on one heap, the ten contracts on a private network; getters that read block time must be signed calls on a real node; csUSDC credited only by relay is absent from the node's holder list. **Open** (§14.2): the delayed two-thirds attack, `stale` vs `none` for a decision refused as not newer, relayer guidance for a first decision older than 14 days. Other amendments recorded in the README's "Relayer interface" and §5.5–§5.14: slice rest as a kind-2 debit, partial write-off by `voidShortfall` limited to the refused range, Mint's mismatch trigger (union of members that disagree, accounting frozen at a set change), bond table eviction (owner, 2026-12-13), Registry application lapses (Bootstrap 30 days, passed `passedAt` + 90 days, one open application per node wallet, key cap on emitted sets), Custody's confirmation lowering waits 7 days and its worst state bound 320,000 B, Registry's worst state 600,000 B, Mint's about 255 KB |
| 9.8 | 2026-12-12 | Fixes from the check of revision 9.7: N-1 the genesis locks a set-0 member's bond only when that member's set-0 key is among the genesis signatures, every other set-0 bond stays inert until `lockBond()` (§5.6.3 item 3, §5.14 steps 6, 8 and 10, §3.3 item 21, I31, §12.1, §12.4); N-2 the reverse watchdog check (`fabricated-slash`) and the `uphold` vote compare against Custody's record or, once evicted, the archive checked by replay (§7.5, §5.6.4, §5.9.3, §3.3 item 38, I32); N-3 Bonds' `falseIds` window replaced by a 2,048-bit done-set over `falseId`, 256 B (§5.4, §5.6.1, §5.6.4, §5.11, §7.11, §12.1); M-8/L-c the self-slash and appeal route (≈ 90 days) stated in §3.3 item 32 as the bound on the hold; L-a Exchange keeps three days of accumulators (§5.7.1, §5.7.3); L-b `uphold` keyed by `slashId` and proposable from Bonds' `getSlash` (§5.6.4, §5.9.3); L-d `B` read as "bound" in `Bootstrap` (§5.14 step 3, §5.9.1); L-e §11 `BondClear` row |
| 9.7 | 2026-12-12 | Fixes from the review of revision 9.6: C-1 bonds inert until their owner locks them (§5.6.3 item 3, §5.14, §3.3 item 21, I31); C-2 a mint order applied in full while Token is blocked (§5.5.3, §5.5.5, §5.12, §11, I2); H-1 appeal in Bonds with automatic return after 60 days unless a two-thirds `uphold` (owner decision option (b)), the reverse watchdog check, payout caps at the free reserve (§5.6.4, §5.9.3, §7.5, §8.8, §3.3 item 38, I32); H-2 `BondClear` without `throughWithdrawalId` and with a canonical `at`; H-3 mint orders signed from the archive, `limit` beyond Token's window, 1,024 orders in Mint; M-1 `FalseClaim` for an unbound key refused `state`; M-2 false claims archived; M-3 the replay specified (§7.10, §13.2 item 22, §3.3 item 39); M-4 per-credit backing and write-off, 21 days stated; M-5 `EXCHANGE` never swept; M-6 the reserve payout rules; M-7 `BandDay` as a pure function; M-8 ruled (no time bound, item 32); L-1–L-3, L-5–L-7 fixed, L-4 accepted (item 36) |
| 9.6 | 2026-12-12 | Owner decision after the Task 9 stop (Custody measured 109,103 B, 100,808 B with lever 1) and the re-partition study: nine contracts. **Custody** keeps withdrawal records, roots and proofs and emits `FalseClaim`; **Bonds** (new, wave 1) holds bond deposits, bonds, keys, the slash reserve and the end of life, has no pause and releases a former member's bond only on a `BondClear` at `ceil(2N/3)`; **Mint** (new) takes `mint`, the mint records, `reportMintSigs`, the orphan flag, the mint participation and the conflict state, and issues `MintOrder` at `T` to **Token**, which keeps the ledger; **Exchange** applies `BandDay` (majority, ratchet hard caps checked on chain) and receives no `Decision`; Token and Exchange keep no source roots (archives and replay) and Token's shortfall table becomes a counter; `\|` text getters in Token, Mint, Custody, Bonds and Exchange; Gov takes `appeal` and the per-slash reserve rules. New types `FalseClaim`, `BondClear`, `BandDay`, `MintOrder`; `Mint`, `Slashed`, `RelayerStatus`, `RelayerFlag`, `Participation`, `VaultView`, `Decision` re-targeted; `Genesis` names nine addresses; set changes relayed to 8 copies; waves: Registry + Bonds, then seven. Sizes: measured base and Custody/Bonds halves, projections with the source-level pruner as a precondition (§5.15). §3.3 items 1, 15, 17, 18, 21, 22, 24, 25, 29–31 amended and items 32–37 added; I2–I4, I14, I15, I19, I21, I24–I27, I30 re-homed, I31–I33 added; §5.1–§5.15, §7, §8, §9, §10, §11, §12, §13 and §15 follow |

| 9.5 | 2026-12-11 | Owner decisions after the Task 6b size spike: byte-code target 90,000 B per contract (`-g:none`, no shrinker; was 70,000), deploy gate 100,352 B = 98 KiB measured as `to_byte_stream` (was 76,800), node limit 102,400 B; the stop rule (§5.15); the estimates replaced by the spike's live code (Token ≈ 97, Custody ≈ 107, Exchange ≈ 98, Registry ≈ 81, Attest ≈ 77, Tally ≈ 78, Gov ≈ 82 KB) with the remaining feature-neutral levers (5–10 KB). Q2 changed from (A) to (B): end-of-life bond releases are Gov decisions of the new kind `bondRelease` (14, majority, 7 days), which Custody applies only when its own hard checks hold; Custody drops `userUsdcAtBlock` (§5.1, §5.4, §5.6, §5.9.3, §5.12, §3.3 items 22 and 31, §8.10, I14, I27, I30). No shrinker in version 1 (Q5 unchanged) |
| 9.4 | 2026-12-11 | Fixes from the check of revision 9.3: at most 8 open credits per wallet and the last 256 of the 1,024 open slots only for wallets with no open credit, minimum swap fee 0.05 csUSDC (R1); `ExchangeCredit` at a majority in §3.1 and §7.10, the swap fee of conversions as a debit of kind 2, `swapFee` and `conversionMax` in Token and Exchange (R2); source roots hash each record as created and are computed when the bucket's last id is created (R3); relayers deliver every claim untouched for 30 days, up to 16 per cycle, eviction after 180 days (R4). Per-channel order-independent checksums (counter and accumulator at each end) in every contract, `getChannels()`, the channel words in the snapshots and the digest of all seven contracts, I29 (owner decision 2026-12-11). Wording from the split plan: `ExchangeDebits` payload with `creditId`, orphan flag cleared at a majority, `bindUpdate`/`leaveBond` with `nodeWallet`, `Burn` at a majority in §5.6.2, deposits 2–1,000 USDC, Custody's `bondAmount` from kind `bond` only, the community vote in block time, Tally's 0.001 reading, Registry's `inactiveSince`, §3.3 order |
| 9.3 | 2026-12-11 | Fixes from the re-review of revision 9.2: Custody counts keys per bond record like Registry, `slashUnbound` refused while `signerKeys` is full (P1); swap fee on every `toExchange`, at least 0.01 csUSDC (P2); every debit names its credit, Token pays it only up to that credit's residual, a false credit's debits are void and create no shortfall, `ExchangeCredit` at a majority, `voidShortfall` only for bugs (P3); relayers deliver claims untouched for 30 days, eviction of undeliverable claims after 90 days, Exchange's CS dust to the next pot (P4); wording (P5) |
| 9.2 | 2026-12-11 | Fixes from the re-review of revision 9.1: no global throttle, a mint never refused by any table or cap (N1, N2); `voidShortfall` at two thirds to recover the debit channel after a false credit (N3, Q9); folded record roots (N4); Registry keeps every key's `Bind`, Custody binds keys in any order, sets with superseded unbound keys may be signed, `slashUnbound` against a key bound elsewhere (N5); the real source of a reimbursement (N6); Custody's status counters survive compaction (N7); conversions skip contract addresses, stale claims evicted after 90 days (N8); N9, N10 |
| 9.1 | 2026-12-11 | Fixes from the security review of revision 9: source records never lost (roots, relayer archives, back-pressure, debit shortfalls, C1); keys relayed to and checked in Custody before a set (H1); caps on Exchange credits and the real bound of a false credit (H2); `Burn`, `VoteOutcome`, `Participation` and flag clearing at a majority (H3, H4, M1, M2); Custody releases a bond on a `Slashed` status it did not issue (H5); `SET0_HASH` compiled into the contracts deployed after the bootstrap (H6, replaces Q7); `appeal` and `leaveBond` in Custody (M4, M5); `seq` and copy semantics (M6, M7); Mediums and Lows of §15 |
| 9 | 2026-12-10 | Seven Credits contracts (Token, Custody, Exchange, Registry, Attest, Tally, Gov) and certificates (D25); per-contract size (≤ 70 KB byte code) and state budgets; pointer-source deploy with a reproducible build; D24 (2 MB state, compact encodings, holder policy, 14,000 holders, 16 payees); the SPEC-AMEND rulings of Tasks 1–19 ([§15](#15-review-findings-and-where-they-are-addressed)) |
| 8 | 2026-12-09 | Rulings taken while building the vault and the pre-flight of the Credits contract plan; Polygon Amoy measurements |
| 7 | 2026-12-09 | BSC + USDT → Polygon PoS + native USDC (D23) |
| 6 | 2026-12-09 | Gaps filled by the phase 2 plans; D22 |
| ≤ 5 | 2026-11-06 to 2026-12-08 | Reviews, decisions D1–D21 |

This document specifies a bridge that carries USDC from Polygon PoS to the Credits
network as csUSDC, 1 to 1, and back; a CS ↔ csUSDC order book on Credits; and the relayer network
that connects the two chains. It replaces the design analysis of 2026-10-14 ("USDC bridge for
Credits: analysis") where the two differ: the decisions taken after it are listed in
[§2.3](#23-decisions-that-changed-since-the-analysis).

Words in capitals (MUST, MUST NOT, SHOULD) carry their usual meaning. "TO VERIFY" marks a fact
that the design depends on and that has not yet been confirmed on a real Credits network
([§13](#13-runtime-facts-and-what-is-still-to-verify)). Review finding ids (C1, H3, …) are
cited where a rule exists because of a finding.

---

> **Token name.** The Credits token is **csUSDC** ("Credits Bridged USDC"): 1:1 with native Circle USDC held by the vault on Polygon PoS, not issued by Circle. Until revision 7 the design carried USDT on BSC as **csUSDT**; decision D23 moved it to USDC on Polygon because in the EU retail users can no longer easily obtain USDT or BNB (MiCA). The name `cUSDT` used in the early analysis and in the reviews in `docs/reviews/` belongs to Compound on Ethereum and was dropped (2026-11-06).

## Contents

0. [Glossary](#0-glossary)
1. [Overview and goals](#1-overview-and-goals)
2. [Decisions](#2-decisions)
3. [Trust model](#3-trust-model)
4. [Architecture](#4-architecture)
5. [Credits contracts](#5-credits-contracts)
6. [Polygon contract `UsdcVault`](#6-polygon-contract-usdcvault)
7. [Relayer process](#7-relayer-process)
8. [Flows](#8-flows)
9. [Failure cases](#9-failure-cases)
10. [Invariants](#10-invariants)
11. [Parameters](#11-parameters)
12. [Test plan](#12-test-plan)
13. [Runtime facts and what is still to verify](#13-runtime-facts-and-what-is-still-to-verify)
14. [Open decisions](#14-open-decisions)
15. [Review findings and where they are addressed](#15-review-findings-and-where-they-are-addressed)
16. [Worked scenarios](#16-worked-scenarios)

---

## 0. Glossary

Terms in the order a reader meets them. Code names are in `backticks`; numbers are the initial
values of [§11](#11-parameters).

### Chains, tokens and contracts

| Term | Meaning |
|---|---|
| **Polygon** | Polygon PoS, where the USDC that backs the bridge is held. |
| **Credits**, **CS** | The Credits blockchain and its native coin. Transaction fees on Credits are paid in CS. |
| **USDC** | Circle's dollar token; on Polygon PoS the native Circle-issued contract `0x3c499c542cEF5E3811e1192ce70d8cC03d5c3359`, 6 decimals (not the older bridged USDC.e). |
| **POL** | The native coin of Polygon PoS, used to pay Polygon gas. |
| **csUSDC** | "Credits Bridged USDC", the token on Credits, 6 decimals like USDC. Each csUSDC is backed by one USDC in the vault; it is not issued by Circle. |
| **Vault**, `UsdcVault` | The Solidity contract on Polygon that holds users' USDC and a small POL gas pool, and pays withdrawals. It holds no relayer bond (D18). No owner, no proxy. |
| **Credits contracts** | The ten Java contracts of the bridge on Credits (D25, revision 9.6): **Token** (the csUSDC ledger, burn requests), **Mint** (mints by certificate, the mint witness), **Custody** (withdrawal records, proofs of false signatures), **Bonds** (CS bonds, keys, slash reserve, end of life), **Exchange** (order book, buyback), **Registry** (relayers, signer sets), **Attest** (conditions, participation reports), **Tally** (voters, community vote, digests), **Rewards** (the relayers' reward accounting and `ownerShare`, split from Tally in revision 9.9), **Gov** (proposals, decisions, appeals). They cannot call or pay each other; relayers carry facts between them as certificates. Revision 8 had one contract, `CsUsdcBridge`, too large to deploy; revision 9 had seven. |
| **Certificate** | An EIP-712 fact (a mint, a burn, a signer set, a decision, …) signed by `T` or more relayers' Polygon signing keys and submitted by anyone to the Credits contract that needs it ([§5.4](#54-certificates)). |
| **Copy** | A contract's own copy of the current signer set, updated with the same `SignerSet` message and signatures the vault accepts; thresholds there count its members. |
| **`EXCHANGE` account** | The reserved account in Token's ledger that holds the csUSDC in flight to and from Exchange. |
| **Pointer source** | The one-line source text a deploy carries in place of the full source: repository, commit, path, hash and build command; anyone rebuilds and compares the byte code ([§5.15](#515-size-budgets-and-deploy)). |
| **Executor** | The Java process next to each Credits node that runs contract code. The official build 1518 and the community build must give identical results. |
| **Getter** | A read-only contract method (`@Getter`), free to call, that changes nothing. |
| **State** | The serialized fields of a contract after a call; every node must end with the same state. |
| **Emitted transfer** | A CS transfer that a contract sends during a call (`sendTransaction`). It carries no user data and cannot go to another contract. |
| **User data** | The text field of a CS transfer to a contract; `payable()` reads it as a command (for example a bond or an ask). |
| **`payable()`** | The contract method the node runs when CS are sent to the contract. If it throws, the CS return to the sender minus the fee. |
| **Lazy update** | Work done at the start of the next call instead of by a timer (contracts have no timers): epoch roll, buyback slot, status changes. |

### Moving money across

| Term | Meaning |
|---|---|
| **Deposit** | A user locks USDC in the vault with `deposit`; the vault gives it the next **deposit id** (0, 1, 2, …). |
| **Mint** | Creation of csUSDC for a deposit: a `Mint` certificate signed by `T` relayers is applied in the Mint contract, which records it and issues a **mint order**; the `MintOrder` certificate, again at `T`, credits the csUSDC in Token (two relays since revision 9.6). |
| **Mint signature** | A relayer's signature on `Mint` data for one deposit id; `T` of them, of members of Mint's copy, form the certificate. |
| **Orphan mark** | A mark on a relayer that signed other data for a minted id (reported with `reportMintSigs`); it never blocks the mint. |
| **Mint mismatch** | `T` members signing other data for a minted id: Mint stops issuing mint orders until a `conflict` decision, and relayers put Token in a full pause by hand (revision 9.6; Token paused itself until revision 9.5). |
| **Conversion** | At mint, a small part of the deposit (2 %, between 1 and 20 csUSDC) buys CS from the asks, so the user can pay Credits fees. |
| **Burn**, **withdrawal** (`burnForEvm`) | A user destroys csUSDC in Token and names a Polygon address; Token records a burn request under the next **withdrawal id**, and relayers certify it to Custody, which keeps the withdrawal record the claim refers to. |
| **Claim** | The Polygon transaction, sent by the user, that presents the relayers' signatures for a withdrawal and receives the USDC. **Kind 0** pays the user; **kind 1** moves funds to a new vault during a migration. |
| **Claim page** | A static web page that collects the published signatures and builds the claim. |
| **EIP-712** | The Ethereum standard for signing structured data; the vault checks relayer signatures with it, bound to the Polygon chain id and the vault address so they cannot be replayed elsewhere. |
| **Finalized block** | A Polygon PoS block that can no longer be reorganized (measured 1–2 blocks, 1–3 s, behind the tip on 2026-12-09). Relayers read deposits only from finalized blocks. |
| **Signing depth** | How many Credits blocks must follow a burn before relayers sign it: 10, about 13 seconds on mainnet. |
| **Bridge fee** | Taken in each direction: 0.5 % of the amount (`bridgeFeeRate`), at least 0.05 csUSDC (`bridgeFee`), no upper limit in money. |

### Limits on what can go wrong

| Term | Meaning |
|---|---|
| **Vault cap** | The most USDC of users the vault accepts. 10,000 at start, at most 20,000 while the founders can reach the threshold alone; after that set by a relayer proposal approved by at least two thirds of the active relayers, raised at most ×2 per 7 days, never above the hard maximum in code (1,000,000 USDC, confirmed by the owner 2026-12-08). It is not bound to the value of the bonds (D20): above that value the vault relies on trust in the relayers plus the daily cap, the 24-hour delay, the pause and slashing. |
| **Daily cap** | The most USDC the vault pays in any rolling 24 hours (2,000, at most a fifth of the vault cap), counted in hourly buckets, so up to about twice that can pass within 24 hours across a bucket boundary ([§3.3](#33-what-is-not-protected)); claims beyond it wait in the queue. |
| **Delay threshold** | 1,000 USDC. Larger claims, or claims that would push the last 24 hours above it, wait 24 hours unless a majority of the whitelist signed them. |
| **Undelayed window** | The amount paid in the last 24 hours without a whitelist majority; counts against the delay threshold. |
| **Queue** | Claims waiting for the daily cap or the 24-hour delay; any relayer can pause in the meantime. |
| **Invariant** | A rule that must always hold, numbered I1–I33 in [§10](#10-invariants). The main one: csUSDC in circulation plus unpaid withdrawals never exceed the users' USDC in the vault. |
| **Watchdog** | The checks each relayer runs every cycle (invariants, unknown claims, conflicting data); on a failure it pauses and publishes the evidence. |

### Relayers and their group

| Term | Meaning |
|---|---|
| **Relayer** | A Credits full node with the relayer software: it reads both chains, signs mints and other certificates for Credits, signs withdrawals for Polygon, and watches. Its operator manages two wallets, the node wallet on Credits and a Polygon wallet; the software adds a Polygon signing key with no funds ([§7.8](#78-keys)). |
| **Node wallet** | The relayer node's own Credits wallet (its key is on the server). It receives the delegations, pays the 100,000 CS bond and sends the relayer's Credits transactions (D14, D18). It cannot leave or redirect the bond and rewards on its own (D15). |
| **Polygon wallet** | The Polygon wallet the relayer's operator manages, an ordinary key-held account (not a contract wallet): a few cents of POL, no bond (D18); it signs `Bind` and `Leave` and registers the submitter account that receives gas refunds. Bound to the node wallet at registration by signatures the Credits contract verifies (D14). Losing its key means the relayer can no longer leave or change its CS return address (F15). |
| **CS return address** (`csReturn`) | A Credits address chosen by the operator and signed by the Polygon wallet in `Bind`, ideally kept offline. The relayer's CS bond at withdrawal and its owner share of rewards are credited there; changing it needs a new signature of the Polygon wallet (D15). |
| **Polygon signing key** | A key the relayer software generates on the server, holding no funds, used only for EIP-712 signatures; bound to the node wallet with the Polygon wallet (D14). |
| **Gas pool** | POL in the vault, filled by a small fee on deposits, that refunds a relayer's registered submitter account when it submits a signed update to the vault and, within narrower limits, when it sends a user's withdrawal (D13, F6; [§6.3](#63-methods)). |
| **Active set**, **`N`** | The relayers currently allowed to approve and sign; `N` is their number. |
| **Threshold `T`** | How many relayers must agree: `max(2, min(floor(N/2) + 1, 7))`, so 2 of 3, 3 of 4 or 5, …, 7 from 13 relayers up. |
| **`U`** | Agreement needed to lift a pause: `max(T, ceil(2N/3))`. |
| **Signer set** | The list of relayers' Polygon keys the vault accepts, with a **nonce** that grows at every change. It follows the active set on Credits. |
| **Relayer conditions** | What every relayer must meet, before and after activation (D18): a bond of 100,000 CS; at least 500,000 CS of incoming one-year delegations to the node wallet from wallets other than the node wallet (one donor is enough, revision 9.32; a vote can ask for more donors and a smaller largest share); a real trusted signer in consensus rounds in the last 30 days; a full node. Checked by attestations, because a contract cannot read them. |
| **Community node**, **voter** | A Credits node wallet registered in Tally with `registerVoter()` that has at least 500,000 CS of active incoming one-year delegations (`coeff` = `Anni`) from other wallets, the same delegation rule as relayers, as attested by the relayers; it may vote on an application if it was registered before the application and is eligible when the votes are counted. Active relayers vote too (D19). |
| **Participation report** | A daily list, computed by every relayer from the chain (the `realTrusted` mask of each block), of all the wallets that signed blocks as real trusted nodes that UTC day, unfiltered and sorted; accepted at `T` identical attestations; days are independent (D18, review 2026-12-08). |
| **Full-node check** | Relayers ask the candidate's declared node API for 5 old blocks, the same for every relayer (derived from the day and the chain), that a pruned node no longer keeps, and compare them with their own; an unreachable API counts as unknown, not as a failure. It proves the operator can serve the full history, not that the node itself stores it (D18). |
| **Community vote** | After activation, an applicant meeting the conditions becomes a relayer as soon as it has yes votes from at least one third of the active relayers **and** yes votes from at least one third of all eligible voters (relayers included); if both are not reached within 14 days (the clock stops while the contract is paused), it is rejected and its bond comes back after 7 days (D19). |
| **Delegation**, **one-year delegation** | CS that a wallet lends to a node's stake; a delegation of at least about 364 days has reward coefficient 1 (`coeff = Anni`, value 4 in the node) and cannot be withdrawn early. |
| **Attestation** | A relayer's statement on Credits of a fact the contract cannot read itself (relayer conditions, participation reports, vault values, the vault address); a value counts when `T` relayers attest it, but a negative outcome for someone (a condition false, a voter not trusted) needs more than half of the active relayers. |
| **Digest** | An hourly fingerprint of what a relayer sees on both chains; a relayer that differs from the majority gets a **divergence mark**. |
| **Participation** | Share of the epoch's mint signatures, digests, condition attestations and participation reports a relayer took part in; at least 80 % to earn rewards, below 50 % in 14 days it becomes inactive. |
| **Exit** | `leave()` on Credits, signed also by the Polygon wallet (D15); the vault drops the key; 30 days later, and once the relayers certify with a `BondClear` that no false signature of its keys is known, the 100,000 CS bond comes back to the CS return address with `withdrawBond` in Bonds. There is no USDC bond (D18). |
| **Inactive** | A relayer temporarily out of the active set (offline, divergent, or a relayer condition failing for 30 days); reversible, no loss of bond. |
| **Version hash** | The hash of an admitted relayer software build; attestations, digests and applications from builds not admitted are refused. |
| **Founder** | A relayer admitted before activation, in `Bootstrap`, automatically because it met the relayer conditions (D18). Its bond is the same 100,000 CS as everyone's; founders form the first whitelist and, while they can reach `T` alone, the vault cap stays at most 20,000 USDC. |
| **Whitelist** | Relayers whose majority lets large claims skip the 24-hour delay. Managed by a majority of founders; by all relayers if fewer than 2 founders remain for 30 days. |
| **Bootstrap**, **AwaitingVault**, **link** | The start-up states of the Credits contract: anyone meeting the relayer conditions applies and the applicants attest each other's conditions; at least 3 activate it as founders; the vault is deployed with them; the founders attest (link) the vault address. |

### Bonds, proofs and penalties

| Term | Meaning |
|---|---|
| **Bond** | What a relayer locks to answer for its behaviour: CS in Bonds (`bondCs`), 100,000 CS at start; no USDC bond (D18). The amount for new applicants can be changed by a relayer proposal approved by at least two thirds of the active relayers; a relayer keeps the bond it paid (D20). If the amount is lowered by vote, the excess returns after 30 days; never below 50,000 CS. |
| **Conservative price** | A cautious CS price in USDC set by relayer vote; used to value CS bonds against the vault cap and to open the market. |
| **False signature** | A relayer's signature on a withdrawal that Custody never recorded, or recorded with other data. |
| **Proof** (`proveFalseSignature`) | Anyone presents a false signature to Custody; Custody checks it (secp256k1) against its records and records a public **false claim**; relayers carry it to Bonds as a `FalseClaim` certificate at a majority, and Bonds slashes the signer's bond on arrival (revision 9.6). |
| **Slashing** | The relayer's CS bond goes to the **slash reserve** in Bonds and its keys stop counting there; it is removed from the active set by a `Slashed` certificate. |
| **Prover** | Whoever submits the proof; 10 % of the slashed CS is earmarked for them. |
| **Appeal** | Within 30 days the slashed relayer may record evidence in Bonds that it was not at fault (stolen key, Credits reorganization, a fabricated `FalseClaim`); since revision 9.7 the slash is returned 60 days later unless two thirds uphold it. |
| **Slash reserve** | Confiscated CS. Used only by a two-thirds vote of active relayers: return after an appeal, reimburse users after a shortfall, pay the prover. |

### Emergency and end of life

| Term | Meaning |
|---|---|
| **Pause** | Emergency stop that any single relayer can start, on the vault and on Token (the only Credits contract with a pause since revision 9.6). Withdrawals below 1,000 USDC continue within the daily cap; everything else stops. One pause per relayer per 7 days. |
| **Full pause** | A pause where small withdrawals stop too: started by a second, distinct relayer during a pause (it lasts at most 72 hours unless a third distinct relayer renews it, D16). A mint mismatch stops mint orders in Mint at once and is answered by the relayers with a full pause of Token (revision 9.6). |
| **Unpause** | Lifting a pause needs `U` relayers; if they declare it unfounded, the pauser becomes inactive for 30 days. |
| **Permanent block** | Decided by vote: no new deposits, mints, orders or relayers; withdrawals stay open (**withdraw-only**). |
| **Migration** | After a block, each user may choose to move their own funds to new contracts registered by vote; a **fallback address** of the user receives the USDC if the new vault does not accept within 30 days. There is no function that moves everyone's funds. |
| **End of life** | After a block, relayers stay active and bonded for 12 months (up to 24 while funds remain) so that the last withdrawals can be paid. |

### Trading and rewards

| Term | Meaning |
|---|---|
| **Order book** | The open offers in Exchange: asks only in this revision (Q1, decided 2026-12-11). |
| **Ask** | An offer to sell CS for csUSDC at a price; the seller sends the CS with `payable()`. |
| **Bid** | An offer to buy CS with csUSDC at a price; not in revision 9's Exchange (Q1): a buy is a `toExchange` credit that takes asks at once. |
| **Maker**, **taker**, **fill** | The maker placed the offer, the taker accepts it; a fill is one matched trade. The taker pays the 0.1 % swap fee. |
| **Free market**, **price band** | Prices are free inside a daily band (decisions D1, D11): an offer cannot be more than 5 % below or 20 % above the reference price, which is the previous day's average price of trades of at least 100 csUSDC between different wallets (D17; at the opening, the conservative price). If no such trade happens for 3 days, the reference falls 5 % a day so the market cannot freeze. Since revision 9.6 the relayers compute each day's band from Exchange's fills and certify it to Exchange (`BandDay`), which checks it against hard ratchet caps. A depositor may also set a maximum price for their own conversion. |
| **Buyback** | Fees (bridge and swap) buy CS from the lowest asks; the CS go to relayers and their delegators. |
| **Epoch**, **slot** | The reward period (7 days) and its hours (168 slots); each slot spends at most 1/168 of the epoch's fund, sent by Token to Exchange as a slice. |
| **Owner share** | At least 50 % of a relayer's reward (`ownerShare`, 50 % to 80 %, [§11](#11-parameters)) to its CS return address (D15); the rest to its delegators pro rata (the 16 largest, owner decision 2026-12-10). |
| **`csClaimable`** | CS that Exchange owes to a wallet (bought CS, conversions, rewards, cancelled asks); the wallet takes them with `claimCs`. Bonds pays bonds and reserve directly. |
| **Return address** | Where a contract sends a wallet's CS: Bonds sends bonds and reserve payouts to the relayer's `csReturn`; Exchange delivers claims to the claim's own wallet (no settable return addresses since revision 9.1). Emitted transfers carry no memo. |

### Governance

| Term | Meaning |
|---|---|
| **Proposal**, **vote** | Any active relayer proposes a change; votes run 14 days and it passes with more than half of the active relayers (two thirds for the slash reserve); it can be executed from 7 days after the end of the vote (or after it passed, if later) for 21 days. |
| **Hard cap** | A limit written in the code that no vote can exceed (for example swap fee ≤ 1 %, bridge fee rate ≤ 1 %, minimum bridge fee ≤ 1 csUSDC). |
| **Risk-lowering change** | A change that only reduces exposure (lower cap, lower daily cap, lower conservative price); it applies as soon as it has passed, also while paused or blocked. |

---

## 1. Overview and goals

**What it does.**

- A user deposits USDC into `UsdcVault` on Polygon. Independent relayers see the deposit in a
  finalized Polygon block and approve it on Credits. When enough of them agree, the Mint contract records
  the deposit and orders it, and Token, the csUSDC ledger, credits the same amount of csUSDC to the user,
  minus a fixed fee, and converts a small part into CS from the sell offers, so the user can pay Credits
  transaction fees.
- A user burns csUSDC on Credits, naming a Polygon address. The relayers sign the withdrawal for Polygon and one of
  them sends the claim to `UsdcVault`, so the USDC reaches that address with nothing more to do; the relayer advances
  the Polygon gas ([§7.10](#710-certificates-and-relays), the users' claims; revision 9.35). If none does, the user
  collects the signatures on a static claim page and claims the USDC, paying the Polygon gas.
- On Credits, holders of CS and csUSDC trade through an order book in the Exchange contract: atomic, no
  arbiter, no capital from the team.

**Goals.**

1. No single key, server or person can take user funds.
2. No team liquidity: the bridge holds only what users deposit; prices come from users' offers.
3. No consensus change on Credits: everything runs as an ordinary contract and as processes next
   to ordinary nodes. The relayer is never part of the C++ node.
4. No admin and no upgradable code. Settings change only by the relayers' rules in this
   document, within hard caps fixed in the code.
5. Users can always get out: after any failure short of a colluding threshold of relayers, every
   csUSDC holder can still withdraw, including after a permanent block ([§8.10](#810-permanent-block-migration-and-end-of-life)).
6. Losses in the worst case are bounded by caps that grow only as the guarantees grow.
7. Each contract's state stays bounded: no user action can grow it without limit (C3).

**Non-goals.** Bridging CS to Polygon; any asset other than USDC in this version; making a colluding
threshold of relayers unable to steal (see [§3](#3-trust-model)).

---

## 2. Decisions

### 2.1 Summary

| Topic | Decision |
|---|---|
| Asset | Native USDC on Polygon PoS (6 decimals) ↔ csUSDC on Credits (6 decimals), 1 to 1, same units on both sides (D23) |
| Credits contracts | Ten contracts (D25, revision 9.6): Token, Mint, Custody, Bonds, Exchange, Registry, Attest, Tally, Rewards, Gov, coordinated by relayer certificates; each ≤ 90 KB (90,000 B) of byte code and ≤ 100,352 B per deploy (revision 9.5), deployed with a pointer source and a reproducible build |
| Polygon contract | `UsdcVault`: deposits, claims with EIP-712 threshold signatures, signer set, founders, whitelist, caps, gas pool; no bonds (D18) |
| Relayer conditions | 100,000 CS bond; ≥ 500,000 CS of incoming 1-year delegations to the node wallet from other wallets; a real trusted signer in the last 30 days; a full node (D18) |
| Admission | Before activation: automatic for anyone meeting the conditions, attested by the other applicants ([§5.14](#514-bootstrap-and-genesis)). After activation: the same conditions, attested by `T` relayers, plus the community vote: yes from at least one third of the active relayers and from at least one third of all eligible voters (community nodes with ≥ 500,000 CS of one-year delegations, relayers included) within 14 days (D18, D19) |
| Operational threshold | `T = max(2, min(floor(N/2) + 1, 7))`, `N` = active relayers |
| Governance threshold | more than half of all active relayers, no cap of 7 |
| Bonds | 100,000 CS for every relayer, founders and later ones; CS only, no USDC bond (D18) |
| Slashing | By proof of a false withdrawal signature, verified in Custody and callable by anyone in every state; the confiscation reaches the bond in Bonds by a `FalseClaim` certificate at a majority (revision 9.6, [§3.3](#33-what-is-not-protected) item 25) |
| Fees | Bridge fee 0.5 % (at least 0.05 csUSDC) each way; swap fee 0.1 % paid by the taker; both fund a CS buyback for relayers and their delegators |
| CS for new users | 2 % of each deposit (min 1, max 20 csUSDC) bought as CS from the lowest asks at mint |
| Prices | Free market inside a daily price band (asks and bids within −5 % / +20 % of the previous day's reference price, D11); no further limit on automated purchases; the depositor MAY set a maximum CS price for their own conversion; the buyback is spread in hourly slices over the epoch ([§8.4](#84-fees-buyback-and-rewards)) |
| Large claims | Above 1,000 USDC per rolling 24 h (cumulative, not per claim), 24-hour delay unless the signatures include a majority of the whitelist |
| Exit | Permanent block → withdraw-only on both chains; each user withdraws, or migrates their own funds to new contracts registered by vote, with a fallback to their own Polygon address |

### 2.2 Rejected alternatives

| Alternative | Why it is not used |
|---|---|
| Contract-to-contract calls (`invokeExternalContract`) | Refused on mainnet: the node rejects `@UsingContract` methods (`Violations::SubsequentCall`) and executor 1518 fails every `invokeExternalContract`; since D25 separate contracts exist, but they exchange facts only through relayer certificates |
| One Credits contract (revision 8) | About 300 KB of byte code with `-g:none`; the node refuses any transaction above 100 KiB, deploys included; even an optimistic shrinker leaves it twice the limit (D25) |
| Five contracts (the split study) | Its Token is about 99 KB with `-g:none` and 89–95 KB with the measured shrinker (−4 % to −10 %): no safe margin under the 101 KB limit (D25) |
| Seven contracts (revisions 9 to 9.5) | The measured shared base is 42.8 KB per contract (36.5 KB pruned); Custody measured 109,103 B at its partial port and 100,808 B pruned, above the gate, and Token and Exchange projected above 90,000 B (re-partition study, 2026-12-11) |
| Eight contracts (the mint witness in Custody, Token keeping the mint path) | Token ≈ 90 KB pruned at the centre (85–95), so it fits only with feature cuts with a trust cost (the full-pause level moved to Gov, allowances removed); nine contracts reach the same sizes with no feature cut (re-partition study §2.7, §6) |
| Exchange split in two | A fill must move CS from the ask escrow to the buyer's claim or the pot in one contract; contracts cannot pay each other, so any split makes fills two-phase (re-partition study §2.5, §4.3) |
| Raising the limit by special order 26 | Needs the network admin key, held by the official team; the owner chose the split (D25) |
| Code sent in chunks and loaded from state at run time | Every call would deserialize hundreds of KB and define the classes again; parity between the executors unknown |
| Proofs fed by certified records | The coalition that signed a false claim could withhold or inflate the records and roots, so its false claims stop being provable ([§5.1](#51-the-ten-contracts) option D). Bonds apart from the proofs (option C) was rejected until revision 9.5 for the same reason and **adopted in revision 9.6** for size, with its trust cost written out in [§3.3](#33-what-is-not-protected) item 25 |
| CS transfers from one contract to another | Refused by the node: a contract-emitted transaction whose target is a contract is a violation (`Violations::SourceIsContract`, `solver/src/smartcontracts.cpp`) |
| Checking a CS balance with `getBalance` | Reads the wallet's current balance, not the balance at the executed block, and the balance can move right after the check |
| Locking the whole eligibility stake as the bond | Locking CS takes them out of the node's stake; the bond is 100,000 CS and the 500,000 CS of 1-year delegations keep earning (staking is on on mainnet, [§13.1](#131-verified)) |
| Sponsors, approval by incumbent relayers alone | Replaced, after activation, by a vote that needs one third of the relayers and one third of all community nodes with ≥ 500,000 CS of one-year delegations (D18, D19) |
| A bond in USDC or a value-based bond (1,000 USDC, 10 % of the vault, 5,000 USDC) | Replaced by a fixed 100,000 CS bond and the community vote (D18) |
| ed25519 checked inside Java, classic multisigs, price oracle, CS minted by the protocol, fixed price | As in the analysis of 2026-10-14 |
| Unbounded prices, or a price limit beyond the daily band | The user wants a free market inside the daily band of D11; automated purchases have no limit of their own (D1) |
| Fee in POL | Would need a DEX conversion on Polygon before buying CS |
| A new reward token | Value would have to come from the fees anyway; CS paid directly is simpler |
| Mass transfer of funds for upgrades | The most valuable target for an attack; replaced by per-user migration |
| Memo/tag on CS returns | The node drops user data on contract-emitted transactions ([§13.1](#131-verified)) |
| csUSDC or USDC as bond collateral | Not accepted (D6, D18): csUSDC's value depends on the vault it should protect, USDC bonds on the vault could be recovered by a coalition that controls the signer set (C2); bonds are CS only |

### 2.3 Decisions that changed since the analysis

- Relayers: 500,000 CS of 1-year delegations instead of a 500k CS balance, plus trusted
  participation in the last 30 days and a full node; a fixed 100,000 CS bond for everyone; after
  activation, approval by a vote of relayers and community nodes instead of sponsors (D18, D19);
  the vault cap set by a two-thirds relayer vote, not bound to the bonds (D20).
- The swap is part of the bridge from the first version, because contracts cannot be upgraded; since D25
  it is its own contract (Exchange), reached by certificates through Token.
- Conversion to CS at mint is always on (2 %), not an option.
- Fees go to a CS buyback rather than being paid to relayers in USDC.
- A 24-hour delay and a trusted whitelist for large claims; founders admitted before activation.

---

## 3. Trust model

### 3.1 Actors

| Actor | Can | Cannot |
|---|---|---|
| User | Deposit, withdraw, trade, migrate own funds | Move anyone else's funds |
| A single relayer | Sign, attest, pause the vault and Token within the pause limits ([§8.9](#89-pause-and-unpause)), propose, vote, prove a false signature | Mint, pay a claim, unpause or change a setting alone |
| A threshold `T` of relayers | Mint for a deposit (the `Mint` to Mint and the `MintOrder` to Token), sign a claim, update the vault's signer set and the copies, certify positive facts between the Credits contracts (debits of `EXCHANGE`, vault views, payouts), attest values (relayer conditions, participation reports, vault view); a positive outcome (a condition true, a wallet trusted on a day) counts at `T` | Deactivate a relayer or make a voter ineligible: a negative outcome needs more than half of the active relayers (review 2026-12-08, finding 1); change a hard cap; move user USDC other than through claims; change the bond or the vault cap without two thirds of the active relayers (D20); release the bond of a relayer still in the vault's signer set, or of any former member without a `BondClear` at two thirds; admit a relayer after activation without the community vote, unless `T` is also the majority (N ≤ 13, [§3.3](#33-what-is-not-protected) item 3); unpause alone (needs `U`, [§8.9](#89-pause-and-unpause)) |
| More than half of active relayers | Certify harmful facts (a false claim to Bonds, a slash, an inactivity flag, a status, a rejected vote), and so also **withhold** a `FalseClaim` (item 25) or fabricate one, which an appeal undoes after 60 days unless two thirds uphold it (item 38); certify a `Burn` that erases a user's withdrawal, unslashably ([§3.3](#33-what-is-not-protected) item 18); certify the credits of `EXCHANGE` (`ExchangeCredit`), which decide whose in-flight csUSDC an id spends (item 17, R2); certify the daily band (`BandDay`) inside Exchange's hard ratchet (item 34); admit or reject an applicant against the community vote (item 3, revision 9.12); change parameters within hard caps (7-day delay in the target), admit versions, block permanently, register migration targets | Change code; exceed hard caps; use the slash reserve; release a former member's bond |
| Two thirds of active relayers (`yes ≥ ceil(2N/3)`) | Use the slash reserve: return a bond after an appeal, reimburse users, pay the prover (D4); certify a `BondClear` that releases a former member's bond (item 32); `uphold` an appealed slash, including a fabricated one, and so keep any honest bond in the reserve (item 38) | Anything else beyond a majority |
| Majority of active founders | Change the trusted whitelist on the vault | Anything else beyond a normal relayer |
| Community nodes (registered node wallets with ≥ 500,000 CS of active one-year delegations from other wallets; active relayers vote too) | Vote on relayer applications after activation: an applicant is admitted with yes votes from one third of the active relayers and one third of all eligible voters within 14 days; only voters registered before the application count (D18, D19) | Anything else; they hold no key of the bridge |
| Anyone | Submit signatures to the vault and certificates to the Credits contracts, trigger buyback slices, accounting closes and status updates, submit a fraud proof, deliver claimable CS | — |

### 3.2 What is protected

- **One relayer, or fewer than `T`, misbehaving:** cannot mint or pay anything. A false
  withdrawal signature is proven by anyone in Custody, in any contract state, and its CS bond is
  confiscated in Bonds when the `FalseClaim` arrives, which a minority cannot stop. A wrong mint approval
  only marks the approver; it cannot block the mint (H1).
- **Lost or duplicated events, restarts, Polygon reorganisations:** deposits are read by sequential
  id from finalized blocks only; mints and claims are once per id ([§9](#9-failure-cases)).
- **Theft of one relayer server's keys** (node wallet, Polygon signing key, submitter account).
  The thief **can** act as that relayer: approve, sign, attest, submit digests, vote, pause once,
  spend the little CS and POL kept on the server, and get the relayer slashed by signing a false
  claim; proofs and the threshold apply as for one malicious relayer. It **cannot** (D15, D14):
  leave (`leave()` needs the Polygon wallet's signature), change the CS return address
  (`setRelayerReturn` needs it too), rotate the signing key, or receive the CS bond or rewards
  (they are credited only to `csReturn`). There is no USDC bond to take (D18).
  If it gets the relayer slashed, a successful appeal returns the bond to `csReturn`, not to the
  thief. The operator answers by rotating the key with the Polygon wallet, or leaving.
- **Contract growth:** every collection in every contract's state has a bound in code ([§5.11](#511-bounded-state-and-work)).
- **Certificates:** fewer than `T` relayers cannot make a certificate; fewer than a majority cannot certify a harmful fact; fewer than two thirds cannot release a former member's bond; no certificate can bind a key or redirect a bond in Bonds.

### 3.3 What is NOT protected

1. **A colluding threshold of relayers.** The vault cannot see Credits. If `T` relayers agree,
   they can sign claims for withdrawals that never happened, and the vault pays them. Equally,
   `T` relayers can approve a mint for a deposit that never happened. Nothing in the contracts
   prevents this. What actually bounds it (H3):
   - **the vault cap**: user USDC in the vault never exceeds it, so a theft never exceeds it;
   - **the rolling daily claim cap**: increases take 7 days and the daily cap is at most 20 % of
     the vault cap. The window is kept in 24 hourly buckets (L4): an amount counts for 23 to 24
     hours, so up to about 2 × `dailyCap` can be paid within one 24-hour span that straddles a
     bucket boundary (accepted). Draining the full cap still takes five payments of `dailyCap`,
     the first and the last about 95 hours apart, so at least four days;
   - **the 24-hour delay**: claims not signed by a whitelist majority wait 24 h once their
     cumulative amount in a rolling 24 h exceeds 1,000 USDC, whatever the size of each claim;
   - **pause** (D2): any honest relayer can pause; a pause stops deposits, mints, claims of
     `delayThreshold` or more and the queue, but small claims continue under the same 24-hour
     undelayed test and the daily cap, so a theft in progress is slowed to the normal rate
     (1,000 USDC per 24 h without a whitelist majority, `dailyCap` with one), not stopped;
     lifting a pause needs `U = max(T, ceil(2N/3))` approvals. A second distinct pauser makes a
     full pause (D9) that stops small claims too: with `N = 5` or `N ≥ 7`, where `T < U`, two
     honest relayers can then stop a colluding `T` completely, for 72 hours at a time, renewable by
     a third distinct relayer. A full pause by two pausers expires after 72 hours (D16), so two
     pausers below `T` cannot lock users out for good (F4);
   - **slashing by proof**: every signer of a false claim is provable by anyone in Custody, and its
     CS bond is confiscated in Bonds when the `FalseClaim` certificate arrives (a majority can withhold
     it, item 25); a signer cannot recover its bond while it is still in the vault's signer set, nor
     afterwards without a `BondClear` signed by two thirds (C1, C2, item 32).
   - **attestations**: `T` relayers can attest positive facts (a condition met, a wallet trusted on
     a day), but a negative outcome (deactivating a relayer, making a voter ineligible) needs more
     than half of the active relayers, so a colluding `T` below a majority cannot shrink the active
     set or the electorate (review 2026-12-08, finding 1).

   When the colluders include a majority of the whitelist, the delay does not apply: the bound
   is then the daily cap, the vault cap and the bonds.
2. **Colluding founders.** With `F` founders, they reach `T` alone while
   `F ≥ T`, that is while `N ≤ 2F − 1` (M10): with 3 founders up to 5 relayers, with 5 up to 9.
   A majority of founders also controls the whitelist, so their large claims are not delayed.
   While founders can reach `T` alone, the vault itself enforces a cap of at most 20,000 USDC
   (H4): users trust a known group for a limited amount.
3. **A majority of all relayers** can change parameters within the hard caps, admit a relayer
   version, block the bridge permanently and register a migration target. Users who disagree
   have 7 days to withdraw before a change applies; migration is never forced.
   A majority can also **admit or reject an applicant whatever the community voted** (revision 9.12): `VoteOutcome` is
   certified at a majority and Registry does not see Tally's votes. For N ≤ 13 the majority is `T`. An admitted relayer
   still needs a `ConditionsDay` at `T` that lists it.
4. **Value of slashed bonds.** CS has no reliable market price; slashed CS may be worth less than
   the loss. Bonds are CS only (D18): there is no USDC bond that a coalition controlling the
   signer set could recover (C2), and csUSDC bonds are not accepted (D6).
5. **Sybil relayers.** Each relayer needs its own full node that was a real trusted signer in
   the last 30 days, 500,000 CS of 1-year delegations, a 100,000 CS bond and, after activation,
   the community vote (D18). This raises the cost of one person running several relayers; it
   cannot prove that two nodes belong to different people. Before activation there is no vote:
   anyone meeting the conditions becomes a founder ([§5.14](#514-bootstrap-and-genesis)).
6. **Relayer code.** Nobody can prove remotely which program a relayer runs. The design checks
   what relayers produce, not what they claim to run ([§7.7](#77-code-verification)).
7. **Credits reorganisations deeper than the signing depth** ([§7.4](#74-withdrawal-loop)) can make
   an honest signature look false; the proof rules give honest relayers a defence (M2), but a
   claim already paid for a burn that a reorganisation removed breaks I1 by its amount.
8. **The reward fund and the conversions** (N3, F7). The buyback and the conversion at mint buy
   inside the daily band without a limit of their own (D1, D11). A manipulator who holds the
   reference price up with one qualifying wash fill of 100 csUSDC a day ratchets it by up to
   `bandUp` a day; honest asks below the new floor are parked, so the buyback slices and every
   conversion (≤ 20 csUSDC each) buy from the manipulator's ask at the floor, and the anti-freeze
   decay never starts. The holding cost is at most about 100 csUSDC a day. User USDC is not
   affected; depositors' conversions and the reward fund are. Decision D17 counts only fills
   between different taker and maker wallets: a manipulator now needs two wallets, which costs
   nothing more than the fees, so the risk remains and is accepted. In the other direction,
   after a long quiet period the anti-freeze decay (−5 % a day, no floor) can bring the reference
   close to zero, and the price then climbs back at most 20 % a day (F8, accepted).
9. **Loss of a Polygon wallet key** (F15). `leave` and `setRelayerReturn` need the Polygon wallet's
   signature; if its key is lost, the relayer can no longer leave or change its CS return
   address, so its CS bond stays locked while it remains a relayer (rewards still reach
   `csReturn`). The Polygon wallet must be an ordinary key-held account: the Credits contract
   recovers its signature with secp256k1 and cannot check contract wallets.
10. **Community vote** (D18, D19). The voters are registered community nodes with at least
   500,000 CS of active one-year delegations from other wallets (the relayers' delegation rule),
   and the active relayers. An applicant is admitted with yes votes from one third of the active
   relayers **and** one third of all eligible voters. The 500,000 CS requirement is what makes
   voters costly to multiply; the residual risk is one holder able to back several voters with
   500,000 CS each. One donor is enough (revision 9.32), so one wallet of the holder can meet it; nothing
   excludes a donor of the holder's own, because one more hop would evade an exclusion, honest donors
   would be hit, and a transfer sent on purpose could disqualify a rival. The relayer software instead shows
   who votes the possible links between an applicant's donors, the applicant and the other relayers, one hop
   deep, as far as the node read keeps the history; this is information only and changes no condition,
   attestation or vote. Measured on mainnet (knowledge base, trusted-seat concentration): 17 of the
   stake-eligible nodes send their rewards to one address and 7 are delegated by one holder, so
   one operator can hold a large share of the eligible voters; it still cannot admit anyone
   without one third of the relayers, and relayers below a majority cannot admit anyone without one third
   of all voters (item 3). Relayers vote because they were chosen already (owner, D19); from about 15
   relayers they are a large part of the electorate. Low turnout rejects an applicant. The vote
   decides who joins, not what the threshold signs.
11. **Full-node check** (D18). The check proves that the operator can serve the full history from
   the declared API, not that the node itself stores it: a pruned node behind a reverse proxy to
   a public full node passes. Accepted residual; TO VERIFY whether the API can return the node's
   own public key, so that a mismatch with the node wallet fails the check (a proxy that rewrites
   it would still pass).
12. **Capacity not bound to the bonds** (D20). The vault cap is set by a relayer proposal
   approved by at least two thirds of the active relayers (at most ×2 per 7 days, never above the
   hard maximum in code, 1,000,000 USDC, confirmed by the owner; at most
   20,000 USDC while the founders reach `T` alone). Above the value of the bonds of a threshold of
   relayers (`T × 100,000 CS × conservative price`, ≈ 8,000 USDC with `T = 4` at 0.020), a colluding
   threshold could take more than it would lose: there the security of the vault rests on trust in
   the relayers plus the daily cap, the 24-hour delay, the pause by any honest relayer, and
   slashing. This is the owner's choice (D20).
13. **The stablecoin issuer** (D23). Native USDC on Polygon is an upgradeable contract controlled
   by Circle, which can blacklist any address, the vault included, and pause transfers. A
   blacklisted vault can neither pay claims nor accept deposits: users' USDC would be frozen until
   Circle lifts it, and the bridge cannot prevent or undo it. The same holds for a blacklisted
   user address (its claim reverts; the claim page should warn). Accepted: USDC is the only
   MiCA-compliant dollar token reachable by EU users. A **queued** claim whose recipient is blacklisted when its
   payout is tried is set aside ([§6.3](#63-methods)) and from then on **reserves nothing**: if Circle clears the
   address later, the claim is paid only when somebody names it while the rolling window has room for it, and for
   an amount close to `dailyCap` ordinary traffic can keep that room away without a bound (accepted: giving it its
   place back would let a refused claim hold the cap again, S1-2). A pause of all transfers or a blacklisting of
   the vault sets nothing aside.
14. **The Polygon PoS chain** (D23). Polygon PoS has its own validator set (stake in POL), not
   Ethereum's security; a reorganisation beyond `finalized` or a halt of the chain is outside the
   bridge's control. Relayers read only `finalized` blocks (measured 1–3 s), so a deep fork would
   still need the validators to finalise conflicting blocks. A halt stops deposits and claims
   until the chain resumes; no funds move meanwhile.
15. **Lag between the copies** (D25). A copy of the signer set can be one or more nonces behind while
   a new set is relayed; meanwhile a removed relayer still counts there, as on the vault until the set
   is applied. There are nine copies (every contract except Registry, revision 9.6). The watchdog alarms
   after 1 hour and pauses after 24 hours of lag.
16. **Holders beyond the cap** (D24). Mints and the debits that pay sellers and return rests may create
   holders beyond `MAX_HOLDERS` (a payment must not fail); each needs a real deposit or trade, and the
   cost degrades gracefully (≈ 20 ms per MB per call). Anyone can tie up holder slots at 1 csUSDC each
   (≈ 20,000 USDC at `MAX_HOLDERS`, recoverable) and block transfers to new holders meanwhile; mints still reach them.
17. **A false Exchange credit** (D25, H2, P3). Exchange cannot check Token, so a colluding **majority**
   (`ExchangeCredit` is carried at a majority since 9.3; equal to `T` for N ≤ 13) can certify a credit that
   Token never recorded and buy asks with csUSDC that does not exist. Every debit names its credit and Token
   pays a debit only up to the residual of a credit it recorded, so the debits of a false credit are **void**:
   the makers who sold into it lose their CS, and **no other user's csUSDC is consumed and no shortfall is
   created**. The loss is bounded by the **CS in the ask book**, and by the credit caps: at most `MAX_CREDIT`
   (200,000 csUSDC) of applied volume per rolling 24 hours, `CONVERSION_MAX_HARD` (100 csUSDC, the hard cap;
   the governed `conversionMax` until revision 9.5, item 36) per conversion, `SLICE_MAX` per slice. A false credit that takes the id of a real credit first spends that user's in-flight amount (at most
   its `toExchange` amount), as a false `Burn` does for a withdrawal (item 18). `T` can take the same CS with an
   invented mint and a real `toExchange`; then the makers are paid in csUSDC that the vault cannot back.
   **Ruling:** the review's 1-hour claim delay with a majority void is not adopted: it helps only from N = 14
   (below, `T` is the majority) and costs Exchange about 2.5 KB it does not have.
18. **Withdrawal records from certified burns** ([§5.1](#51-the-ten-contracts) option A, H3). A colluding
   majority (equal to `T` for N ≤ 13) can certify a `Burn` that differs from Token's request: an invented
   withdrawal (the power and bound of an invented mint, item 1), or, by taking the id of a real request
   first, the **destruction of that user's withdrawal** (at most `dailyCap`). The attack is **unslashable**
   (the signers sign a true claim on a false record) and so **funds nothing**: in revision 8 the equivalent,
   `T` signing a false claim on a real id, was provable and confiscated the signers' bonds. The watchdog
   pauses (I1, I3). A victim can be reimbursed only from bonds slashed on other occasions, by a two-thirds
   vote pro rata to Token's burn requests without a paid claim ([§8.8](#88-slashing-by-proof)); **no
   reimbursement is guaranteed**, and a reserve that holds nothing pays nothing (N6). A signature on a claim
   that Custody does not record is still provable at once, and is confiscated when the `FalseClaim` arrives (item 25).
   **Ruling:** no correction certificate for a recorded id: it would help only from N = 14 and costs Custody's size
   budget.
19. **Governance and rewards by certificate.** A colluding majority could certify a decision Gov never
   executed; the target still re-checks the hard caps and holds a risk-raising change 7 days, so users keep
   their exit window; honest relayers who see such a certificate pause and publish it (it is not slashable:
   Gov holds no bond). Reward splits and payee lists are carried at `T`, as payee lists were before (one
   epoch's rewards at most).
20. **Withheld relays** ([§7.10](#710-certificates-and-relays)). `N − T + 1` silent relayers (a majority
   for N ≤ 13, who could block governance anyway) can stall mints, withdrawal records, buys and payouts;
   nothing moves wrongly, and users keep their Token balances. Signatures are exchanged over HTTPS, with
   Registry's `post` as an on-chain fallback.
21. **Genesis of ten contracts** (N6, D10, H6; revision 9.6). The eight contracts deployed after
   `activateBootstrap` (Token, Mint, Custody, Exchange, Attest, Tally, Rewards, Gov) carry `SET0_HASH` and accept no other
   genesis. Bonds, deployed earlier with Registry for the bonds, cannot know Registry's set 0. It accepts a genesis
   only with a bond bound for every set-0 member, and since revision 9.7 (review C-1) **no certificate reaches a bond
   that its owner has not locked**: the genesis locks only the bonds of the set-0 members whose set-0 key **signed
   that genesis** (revision 9.8, review N-1: a genesis can name any bound key in its set 0, since every bound key and
   wallet is public in Bonds), and every other bond, bound before or after the genesis and named in a set 0 or not,
   stays **inert** until its owner calls `lockBond()`, which the relayer software
   does only after checking Bonds' `getGenesis()` against the published hash ([§5.6.3](#563-bonds) item 3). An inert
   bond is not locked by membership in any copy and is not touched by `FalseClaim`, `slashUnbound`, `RelayerStatus`
   or `BondClear`; its owner withdraws it at any time. A stranger who links Bonds first with its own two bonds, even
   with a set 0 that also names a founder's real key and wallets, therefore reaches only its own bonds, for as long as its genesis stands: there is no window before the real
   genesis in which anyone else's bond can be locked, slashed or paid out. The project redeploys Bonds alone, the
   founders withdraw and bind again there. Sybil founders who activate Registry in `Bootstrap` force a redeploy of
   Registry and Bonds before anything else exists (N6, D10). Custody is in the second wave since revision 9.6, so a
   hijacked first wave never touches the records.
22. **The last members at end of life** (Task 17). At their final release (since revision 9.5 a `bondRelease`
   decision of key `final`, which Bonds applies only after 730 days or a view of an empty vault, item 31) the
   last two members still hold signer keys the vault cannot drop (a set needs 2) and get their bonds back. With `userUsdc` = 0 nothing is
   left; at 730 days with funds left, `T` of these keys could sign false claims over the remaining funds with
   no bond at stake. Holders are told to withdraw well before.
23. **The build is part of what users trust** (D25). The deploy carries a pointer source; users rely on the
   published verification script and the pinned JDK. A shrinker, if ever added, must be pinned the same way. The
   source-level pruner of revision 9.6 runs before compilation and its output is the committed `gen/` file that
   the pointer names, so the deployed bytes stay plain `javac` output of reviewable source ([§5.15](#515-size-budgets-and-deploy)).
24. **Unbonded member.** If `T` relayers attest a bond condition falsely, a relayer without a bond in Bonds
   could join the set; Bonds lists it (`unbonded`) and the watchdog pauses the vault and Token. A member that was
   genuinely slashed is listed too, until the set without it applies: for that it does not pause (revision 9.12,
   [§7.5](#75-watchdog-every-cycle)).
25. **Slashing by certificate** (revision 9.6, owner decision 2026-12-12; option (C) of [§5.1](#51-the-ten-contracts);
   replaces "slashed at once" of revisions 8 to 9.5).
   - **What stays trustless.** Anyone can prove a false signature in Custody, at any time and in any state, with
     no certificate: a signature on a claim with no record (`id ≥ next + 64`), or on data that differs from a kept
     record or a root, is checked on chain and kept as a public **false-claim record**. No relayer can stop the
     proof or erase the record.
   - **What becomes trusted.** The *confiscation* of the bond needs the `FalseClaim` certificate at a **majority**
     in Bonds. `N − floor(N/2)` = `ceil(N/2)` silent relayers withhold it. The coalition that signed the false
     claim has at least `T` members:

     | N | `T` | majority | `ceil(2N/3)` | a coalition of exactly `T` can withhold the slash | it can also release its bonds (`BondClear`) |
     |---:|---:|---:|---:|---|---|
     | 3 | 2 | 2 | 2 | yes | **yes** |
     | 5 | 3 | 3 | 4 | yes | no |
     | 6 | 4 | 4 | 4 | yes | **yes** |
     | 7 | 4 | 4 | 5 | yes | no |
     | 10 | 6 | 6 | 7 | yes | no |
     | 13 | 7 | 7 | 9 | yes | no |
     | 14 | 7 | 8 | 10 | **yes (gap)**: 7 silent of 14 leave 7 < 8 | no |
     | 15 | 7 | 8 | 10 | no: 8 honest reach the majority | no |
     | 20 | 7 | 11 | 14 | no | no |
     | 64 | 7 | 33 | 43 | no | no |

     For N ≤ 13 `T` is the majority, and in revisions 9 to 9.5 the same coalition could already make its claim
     unslashable by first certifying a false `Burn` for that id (item 18), so the practical loss is small: "slashed at
     once" bound only coalitions that did not forge a `Burn` first. N = 14 is the one size where a withholding `T`
     is below the majority. From N = 15 the honest relayers reach the majority and the slash arrives, delayed only by
     the relay SLA.
   - **Bound when withheld.** A withholding coalition keeps its bonds *unconfiscated* but cannot *recover* them
     unless it holds `ceil(2N/3)` signatures: every former member's bond leaves Bonds only after a `BondClear` at
     `ceil(2N/3)` (item 32). At N = 2, 3, 4 and 6 `T` equals `ceil(2N/3)`, so there a coalition of `T` can also
     release; it then controls the reserve and the caps too, as in every revision. Otherwise the CS stays frozen in
     Bonds: the deterrent (100,000 CS per member) holds, and what is lost is the **reimbursement value** of those
     bonds to victims ([§8.8](#88-slashing-by-proof)).
   - **Closing the N = 14 gap (option, not adopted).** Carrying `FalseClaim` at `min(majority, N − T)` (= `T` at
     N = 14, the majority otherwise) would make a harmful fact certifiable at `T` for one N, against the §5.4 rule.
   - **Timing.** A release needs `BondClear`, which relayers sign only after checking every paid claim of the node
     wallet's keys, so the race "bond released before its `FalseClaim` arrives" needs a two-thirds coalition.
   - **Who may change the set** (revision 9.10, final review C-3). Every copy applies a `SignerSet` only with a **majority** of its current
     set, and so does the vault; before, `T` signatures sufficed, and from N = 14 (T = 7 below the majority) seven colluders could have
     installed a set made of themselves in any copy and owned its bonds, reserve and pauses, which would have falsified the table above for
     N ≥ 14 and item 32. A coalition that holds a majority can still evict honest members through Registry (majority flags); the bonds
     of the evicted stay at stake in Bonds and count in its two thirds (item 38, §5.6.4), so to take the reserve it must first release them.
   - **Slashed keys still counting elsewhere.** Bonds stops counting every key of a slashed node wallet at once
     (M7). Custody, Mint, Token and the other copies do not know slashes: the key keeps counting there until a
     `SignerSet` without it is applied, which needs the `Slashed` certificate at a majority to reach Registry; the
     vault keeps the key until the same set reaches it (as item 15).
   - **`slashUnbound`** (item 30) stays trustless: keys and copy are both in Bonds.
26. **No skip valve on the strict channels** (C1, ruling). The review proposed a `skipRange` decision to
   advance `Burn` or `ExchangeDebits` over a lost range. Records cannot be lost (the last 512 in the source,
   relayers' archives, re-execution of the source from the chain's call history, item 37), so the valve is
   unnecessary; it is not adopted. The one way the debit channel can stop for good, a shortfall after a bug, has its
   own narrow remedy, `voidShortfall` (item 28).
27. **Small burns during a pause** (M8). A burn below `delayThreshold` during a single-level pause is
   recorded by `Burn` as usual; until then the burner holds Token's burn request only, which I1 and the
   reimbursement rule count.
28. **`voidShortfall`** (N3, Q9, P3). A shortfall is csUSDC owed to a user that `EXCHANGE` could not pay.
   Since 9.3 a debit is paid only up to its credit's residual, and `EXCHANGE` always holds the sum of the open
   credits' residuals, so a shortfall can arise **only from a bug**, never from a false credit. A `Decision` of
   kind `voidShortfall`, passed by two thirds and applied in Token 7 days after it arrives, voids named debit ids
   (since revision 9.6 a shortfall stops the debit channel at its range instead of filling a table) so that the
   debit channel can run again after such a bug. Since Gov executes a delayed kind only from `votingEnd` (creation
   + 14 days), the channel stops for **at least 21 days** (review M-4): makers' proceeds and rests wait, and once
   1,024 credits are open `toExchange` answers `limit` and conversions are skipped. A debit is paid only from its own
   credit's backing (`EXCHANGE` − the residuals of the other open credits ≥ the debit), so a stuck range is never
   paid with another user's in-flight csUSDC (revision 9.7). The decision moves no csUSDC and touches no balance,
   burn request or withdrawal record; it writes off the voided amount from its credit's residual (Token records the
   total written off, so I23 can be checked again), and it does extinguish what those users were owed: it should be
   used only after the bug's cause and the owed amounts have been published. While shortfalls
   remain, the watchdog keeps Token paused (I23 is broken); this is relayer policy, not enforced: `U`
   relayers can lift the pause (P5). **Way out** (revision 9.12): Token applies the decision only while it is not
   paused, so the relayers' own rule would have kept the repair from ever applying. Once Token holds a `voidShortfall`
   that names ids of the refused range and its 7 days have passed, the shortfall only alarms and honest relayers may
   approve the unpause, for at most 6 hours, once per refused range, and only while the gap does not grow. Without such a
   decision the refused range is sent again once a day, in case the bug was repaired.
29. **Undeliverable claims** (N8, P4, R4). Relayers call `deliverCs` for **every** claim untouched for 30 days
   (from 0.1 CS up after 1 minute, revision 9.34), up to 16 per cycle, oldest first ([§7.6](#76-state-digests)); a claim is **untouched** while nothing was
   credited to it and no delivery succeeded since its last change. `deliverCs` succeeds for any wallet key, so a
   claim still untouched at 180 days (1,024 claims at 16 per hourly cycle take under 3 days, so the margin over
   the 30-day duty is wide even when cycles slow down) is one whose deliveries fail: its wallet is a contract (a conversion to a contract `creditsTo`, an owner
   share to a contract `csReturn`). When the table holds 768 claims or more and a new wallet needs a claim, Exchange evicts such a claim to its CS dust, and the
   CS dust joins the next epoch's reward pot. Mint skips the conversion when `to` is one of the ten genesis
   addresses.
30. **Unbound keys** (N5). A relayer whose key in Bonds' copy is not bound to it in Bonds 7 days after
   Bonds applied the set (possible only if the key is bound to another node wallet, which only its holder
   can arrange) is slashed by anyone with `slashUnbound`; so no relayer can hold the set chain or keep an
   unslashable key. Since `slashUnbound` needs the set applied, such a set is signed 6 hours after Registry recorded it
   ([§7.10](#710-certificates-and-relays), revision 9.12). **Cost:** fewer than `T` keys of a set can have no bond behind
   them, for up to 7 days each, longer if the member rotates again; they cannot sign a claim alone.
31. **End-of-life releases by Gov decision** (Q2 option B, owner decision 2026-12-11, revision 9.5, for size).
   After a block, a bond of a member at the block leaves Bonds only on a `bondRelease` decision passed and
   certified at a **majority** ([§5.6.5](#565-end-of-life)). Bonds refuses any release that breaks a condition
   it checks itself (the final release before 730 days without a view of an empty vault after the block; an early
   release before 365 days, of a member still in its copy, or less than 30 days after the vault dropped it; a
   slashed bond). What it no longer checks is the 1 % condition (`userUsdc` below 1 % of its value at the block)
   for an early release between 365 and 730 days: a colluding majority can release a member that **already left
   the set and the vault** while funds above 1 % remain. That key signs nothing the vault accepts any more; what is
   lost is the bond behind the false signatures it made while it was a member and that are proven only after the
   release. A majority can also **withhold** releases, which keeps bonds locked and harms no user. Relayers check
   the whole rule before voting and signing. An early release also needs the node wallet's `BondClear` (item 32);
   the final release does not.
32. **Former members' bonds released by `BondClear`** (revision 9.6, replaces Custody's pause for the bonds). A
   node wallet that was ever a member of Bonds' copy gets its bond back (`withdrawBond`, and an early end-of-life
   release) only after a `BondClear(nodeWallet, exitNonce, at)` certified at `ceil(2N/3)`, which relayers sign only when
   Custody holds no false-claim record for any of its keys and every vault claim accepted (paid or queued) with those
   keys matches a Custody record ([§5.6.3](#563-bonds)). Its fields are canonical (revision 9.7, review H-2): every
   honest signer signs the same fact, so a split of signers cannot freeze a bond.
   - **Security.** As with the pause it replaces, a coalition below `ceil(2N/3)` cannot release its bonds (and, since revision 9.10, cannot
     install a smaller signer set that would make it two thirds: sets need a majority, §5.3). It is
     stronger than the pause because it is always on, and weaker because one honest relayer can no longer stop
     *all* releases.
   - **Liveness cost.** An honest leaver's bond waits for `ceil(2N/3)` signers: `N − ceil(2N/3) + 1` silent relayers
     hold it (2 of 3 or 5, 3 of 7, 4 of 10, 5 of 14, 7 of 20, 22 of 64), harming only that relayer's operator. The
     `BondClear` alone has **no time bound** (review M-8, ruled in revision 9.7): such a minority can withhold one
     chosen operator's `BondClear` for ever while signing everything else, so its participation never drops. A time
     valve (a majority `BondClear` after a year) would add trust and is not adopted.
   - **The bound on the hold: self-slash and appeal, about 90 days** (revision 9.8, review M-8 and L-c; an intended
     valve). A held leaver recovers its bond without any `BondClear`:
     1. it signs, with one of its own keys, a junk `Claim` for an id ≥ `nextWithdrawalId + 64`. The key is still in
        Custody's `signerHistory`, and since the leaver is out of the vault's set the claim harms no one;
     2. anyone other than its node wallet proves it in Custody, and the majority relays the `FalseClaim`: Bonds
        slashes the bond (locked and held) into the reserve, which also ends the need for a `BondClear`;
     3. the leaver appeals within 30 days (at once, so that no payout can spend the slash meanwhile); 60 days after the appeal `returnSlash` pays what is left of the slash to its
        `csReturn`, unless an `uphold` at `ceil(2N/3)` arrived first.

     **Conditions.** The route works when an **honest majority** relays the `FalseClaim` (it is a real record in
     Custody), and when the minority that blocks the `BondClear` (more than `N − ceil(2N/3)`) is the same that then
     blocks the `uphold`: both need `ceil(2N/3)`. If the relayers willing to sign are two thirds, they sign the
     `BondClear` anyway and the leaver needs no valve (honest software votes `uphold` for every appealed slash whose
     record exists, so a leaver who takes the route while two thirds would uphold loses the bond). **Prover share.**
     The 10 % earmarked for the prover is not paid while the slash is under appeal, and `returnSlash` pays it back
     with the rest: on a return the leaver gets the whole bond and the prover nothing (a prover that is the leaver's
     `csReturn` earns no share anyway, [§5.6.4](#564-slashing-by-proof-and-slash-reserve)). So the hold is bounded at
     about 90 days after the slash (the appeal within 30 days, the return 60 days after it; about 60 days if the
     leaver appeals at once), plus the proof and relay times. The valve is intended (ruling of
     revision 9.8): it moves CS only back to the leaver's own `csReturn`, and only when a two-thirds `uphold` is
     missing, which is exactly what the minority that withholds the `BondClear` causes.
   - **A claim whose signers cannot be read** (revision 9.12). A claim that reached the vault through another contract, or
     whose call cannot be decoded, does not show its signers in the transaction's input. If it is not Custody's payment,
     relayers sign no `BondClear` for **any** member of the vault's set at that block until a trace of the transaction names
     the signers: evidence that is hidden must not free the bond. Honest leavers of that set wait meanwhile.
   - **Not needed** by unbound deposits, bonds of applicants that never became members, the excess of
     `releaseExcessBond` (already a two-thirds `bond` decision) and the final end-of-life release.
33. **Two relays per deposit; Token's full stop on a mint conflict is relayer-driven** (revision 9.6).
   - **Mint.** `Mint` at `T` to Mint, then `MintOrder` at `T` to Token. **Trust is unchanged**: a colluding `T`
     could already invent a mint. **Liveness is unchanged**: each hop is blocked by the same `N − T + 1` silent
     relayers, and H1 holds for both (a relayer signing other data never blocks either). **Latency** grows by one
     relay: the order is signed at `creditsConfirmations` depth (10 blocks, ≈ 13 s) and submitted in turn ([§7.10](#710-certificates-and-relays)).
   - **Conflict.** A second `Mint` hash reaching `T` members puts **Mint** in `mismatch`: it refuses new mints and
     issues no order until the `conflict` decision, so mints still stop on their own. Token no longer has the
     non-expiring `mint-mismatch` full pause of revisions 9 to 9.5: the watchdog of two distinct honest relayers
     pauses Token fully ([§7.5](#75-watchdog-every-cycle)), which stops small burns and debits too. That full pause
     lasts 72 hours per renewal (D16), and each relayer pauses Token at most once per 7 days, so keeping Token fully
     paused takes the first two pausers and one further distinct pauser every 72 hours: at least **4 distinct honest
     relayers** for an indefinite stop (pauses at 0, 0, 72, 144 h, then the first pauser again at 216 h). A colluding
     `T` that controls the first `MintOrder` of a conflicting id gets one invented mint through, as it would get the
     first `Mint` through in revision 9.5.
34. **A relayer-certified band** (revision 9.6, D11, D17, item 8). Exchange no longer computes its daily band: it
   keeps a per-day accumulator of qualifying fills and applies a `BandDay` certified at a **majority**, after checking
   the hard ratchet of [§11](#11-parameters) on chain (`BAND_DOWN_MAX` 20 %, `BAND_UP_MAX` 100 % per elapsed day,
   tick 10⁻⁶). The governed band parameters (5 % / 20 %, 100 csUSDC, 3 idle days, the conservative price) are inputs
   of the relayers' computation, not checks in Exchange. A colluding majority (equal to `T` for N ≤ 13) can therefore
   move the reference by up to −20 % or ×2 a day and set the floor and ceiling anywhere inside those hard bounds,
   wider than the governed −5 % / +20 % that one wash trader can reach (item 8). The ratchet compounds over the days
   since the held band: after `d` days without a certificate one `BandDay` can move the reference by up to 0.8^d or
   2^d (review L-5), never below 0.000001 nor above the price maximum of 10⁶. What it exposes is the same: the
   depositors' conversions (at most `conversionMax`, 20 csUSDC, each; 100 csUSDC hard) and the reward fund's
   slices, never user USDC. Withheld, the band stays where it is and the anti-freeze decay waits for a certificate:
   a long withholding freezes the band (accepted, as F8).
35. **No pause in Custody and Bonds** (revision 9.6). Custody's records and proofs were never paused. Bonds has no
   pause: deposits and binds are always open, a former member's bond waits for `BondClear` (item 32), and reserve
   payouts wait for a two-thirds `reserve` decision held 7 days in Bonds. What is lost: one honest relayer can no
   longer stop every bond release and reserve payout at once, and the extension of a pauser's bond lock by its pauses
   (C1) becomes a condition the relayers check before signing `BondClear` (the pauses it started on Token and the
   vault). The watchdog pauses the vault and Token only.
36. **Exchange receives no decision** (revision 9.6). The conversion's swap fee is charged by Mint into the
   `MintOrder` fee, on the whole conversion budget, whether or not it fills (the P2 rule of `toExchange`). The
   per-credit cap on conversions is the hard `CONVERSION_MAX_HARD` = 100 csUSDC instead of the governed
   `conversionMax`: a false kind-1 credit can buy up to 100 csUSDC of asks instead of 20, while the 24-hour
   `MAX_CREDIT` window of 200,000 csUSDC, the real bound of item 17, is unchanged. While blocked Exchange still
   accepts asks (harmless: Token sends no buy or conversion while blocked, and the asks feed the last buyback slices).
   **Known cost** (review L-4): Mint cannot see Token, so when Token adds a conversion to `net` because 1,024 credits
   are open, the depositor has still paid the conversion's swap fee (at most 1 % of 100 csUSDC) for a swap that did
   not run.
37. **Source records without roots** (revision 9.6, C1; the re-partition study's Token and Exchange reductions). Token
   keeps its last 512 burn requests and credit records, and Exchange its last 512 debit records, in full and no bucket
   or fold roots (Custody keeps its withdrawal roots: proofs need them). A record evicted before it was certified is
   certified from the relayers' archives (stored at first sight, served to peers) and checked by **re-executing the
   source's deployed byte code** from the chain's call history ([§7.10](#710-certificates-and-relays)), not against
   a root. C1 then rests on Token's and Exchange's last 512 records, the archives and local replay, all of which the
   relayer already has. No user funds are at stake beyond items 17 and 18; the cost is a heavier relayer duty (a
   relayer that lost its archive replays instead of checking a peer's copy against a root).
38. **Confiscation by a fabricated `FalseClaim`** (revision 9.7, review H-1, owner decision 2026-12-12 option (b)).
   Bonds cannot check a `FalseClaim` against Custody, so a colluding **majority** (equal to `T` for N ≤ 13) can certify
   one for an honest relayer's key with no record in Custody: Bonds slashes, the bond goes to the reserve and the
   keys stop counting there. **Bound.** The slashed relayer appeals in Bonds within 30 days of the slash; **60 days
   after the appeal the slash is returned automatically** to its `csReturn`, unless a `reserve` decision of kind
   `uphold`, passed and certified at `ceil(2N/3)`, arrived first ([§5.6.4](#564-slashing-by-proof-and-slash-reserve)).
   While a slash is under appeal and not upheld, no reserve payout can spend it. Bonds counts the slashed ex-member in the two thirds of its
   own `uphold` until the slash is settled (revision 9.10, C-2, [§5.6.4](#564-slashing-by-proof-and-slash-reserve): `N' = N + atStake`), so the
   shrinking of the copy by the slash itself, immediately or after any waiting, gives the coalition nothing. **Residual**: a coalition of a **majority** `c` can still do this in bounded form: fabricate slashes against `a` honest members, evict the other honest members through Registry and a `SignerSet` at a majority (the copy becomes `c`), wait the 30-day exit delay and apply `BondClear` for the evictees at two thirds of the plain N (their bonds may go back and stop counting), and then `uphold` once `ceil(2(c+a)/3) <= c`, i.e. `a <= floor(c/2)` **at once** (N = 7, c = 4: two honest bonds; N = 64, c = 33: up to 16). **Corrected in revision 9.12:** that is not the total. A bond that is cleared but not yet withdrawn is not at stake and can still be slashed, so once the first slashes are upheld the evicted members that have not withdrawn follow: at N = 7, c = 4 up to **all three honest bonds, 300,000 CS**, not 200,000. A member that calls `leaveBond` and `withdrawBond` right after its `BondClear` loses nothing (alarm `bond-withdrawable`, [§7.5](#75-watchdog-every-cycle)). **Accepted by the owner on 2026-12-21**, at the lower figure: a majority already reaches `T` and can sign false vault claims, so this adds nothing beyond the honest-majority assumption.
   Short of that, a majority below two thirds
   of `N'` freezes an honest bond for at most 30 + 60 days; a coalition of `ceil(2N/3)` can uphold its fabricated slashes and
   then pay the reserve to itself with `reimburse`: at most **every honest bond** (64 × 100,000 CS at the bounds), and
   never more than the reserve holds (the payout cap of §5.6.4). Such a coalition already controls the reserve, the
   caps and the end of life in every revision. The watchdog checks the reverse direction too: every Bonds slash made
   from a `FalseClaim` must have its Custody record, or, once Custody has evicted it, the relayer's archived record
   checked by replay (revision 9.8, review N-2; [§7.5](#75-watchdog-every-cycle)); a slash with neither is a
   critical failure that pauses the vault and Token and is published, and honest relayers never vote `uphold` for it.
   **Cost of option (b):** when the honest relayers are between half and two thirds, an appealing slashed coalition
   gets its real slash back after 60 days.
39. **Replay as the basis of C1** (revision 9.7, review M-3). With no roots in Token and Exchange (item 37), a burst
   of more than 512 records inside one block produces records no getter ever shows; they exist only in the call
   history. They are certified only after the relayer's own replay of the source, specified in
   [§7.10](#710-certificates-and-relays); if the replay is missing or wrong, the strict `Burn` or `ExchangeDebits`
   channel waits (nothing moves wrongly). The node API's history of contract calls is TO VERIFY
   ([§13.2](#132-to-verify) item 22).
40. **The vault's queue is not strictly first in, first out.** `executeQueuedFrom(from, count)` pays an entry by its
   index, so a later claim can be paid before earlier ones. What protects the earlier ones is the reservation
   ([§6.3](#63-methods)), not the order: the oldest unlocked unpaid claim among the first 16 from `queueHead`
   keeps its amount of the rolling window, and a claim paid by its index must leave that room. Earlier claims
   that are still locked, more than 16 places behind the head, or set aside reserve nothing and can be passed.
   Accepted: without the call by index one refused or locked claim would hold everybody behind it (S1-3).
41. **The Exchange window can be used up on purpose.** The 200,000 csUSDC per rolling 24 hours of item 17 count
   every applied buy and conversion, whoever makes them. A wallet that buys its own asks with `toExchange` gets
   its CS and its csUSDC back and pays only the swap fee (0.1 %): for about 150 csUSDC a day it uses up the buys'
   part (`BUY_WINDOW`, 150,000), and every other buy of that day returns its whole amount, less the swap fee
   where one is due. The conversions of deposits keep the last 50,000 for themselves, enough for 500 conversions
   of 100 csUSDC a day, so a new user still gets the CS for its fees; to use that part up as well takes 500
   deposits with conversion a day, each paying the bridge fee (0.5 %) and the Polygon costs. Accepted: a share
   per wallet would need a table, and the window is first of all the bound of item 17, which is unchanged.
42. **Holders beyond the cap and the node's executor.** `HOLDER_CAP` (22,000) stops transfers from opening new
   holders; mint orders and Exchange's debits are exempt (N1), so Token's state can grow beyond it, and a contract
   executor needs memory in proportion. **Before Token reaches 50,000 holders, a node should run the community
   executor or give its executor more heap than the 768 MB of the node packages** (measured with margin on the
   stress runs of S1-4; relayers watch `holders` in Token's `getState`). Since revision 9.19 the cheap way past the
   cap is closed by parking ([§5.5.2](#552-ledger-holders-and-the-exchange-account)) while buckets are left (item 43): a row
   that parking cannot take holds at least 1 csUSDC, or belongs to one of the at most 512 allowances. The advice to nodes stays.
43. **A parked balance shows as 0** (revision 9.19). While Token is nearly full, the smallest balances below 1 csUSDC leave
   the ledger. `balanceOf` then answers 0, in wallets and explorers too; only the bridge's own page shows the parked
   amount. The owner loses nothing, but needs one call (`unpark`, one Credits fee) and a proof made from the list of
   that parking. Token shows the last four lists, the relayers store and serve all of them, and anybody can rebuild
   one from the chain's calls. While nobody serves the list the amount waits. Filling Token to that point costs an
   attacker little, so small holders can be made to take this step. **The table of roots has a bound**: 8,192 parkings, about
   two million balances, and a parking is never used again. Balances taken back can be parked anew, so filling the table
   does not take much money (about 220 csUSDC, which stay the attacker's) but about two million calls and their fees. Once
   it is full nothing more is parked, for good; nobody's money is touched, and rows grow again as before revision 9.19. So
   parking delays such an attack and makes it visible, it does not rule it out. Relayers alarm from 6,144 parkings on, and
   the answer is then the advice to nodes of item 42.
   While its balance is parked a wallet counts as a new holder: a transfer to it needs at least 1 csUSDC, until a mint
   order, a debit, `unpark` or such a transfer gives it a row again. Mint orders and debits always reach it, but a debit below 0.01 csUSDC, which
   would have been added to its row, goes to `usdcDust` as for any wallet without one.
44. **Batches help large groups less** (revision 9.19). A call reads at most 64 signatures. `Burn` and `ExchangeCredit`
   need a majority, so a call takes 16 of them with 7 relayers, 7 with 16, 3 with 33 and one with 64: at 64 relayers
   withdrawals again go one a transaction. `T` never exceeds 7, so a call always takes at least 9 mints or mint orders.
45. **A withdrawal's refund can exceed what its sender paid** (revision 9.36, owner 2026-12-30). A contract (or
    delegated account) submitter of a relayer that sends several withdrawals in one transaction is credited 21,000 gas
    for each while it paid them once (0.00084 POL at 40 gwei and 0.0105 POL at 500 gwei for each after the first), and
    the canonical calldata of its internal calls, which it did not pay (16 gas a byte: 14,400 gas for a claim with 4
    signatures). Accepted: only an eligible submitter is refunded, at most 0.1 POL a payment and within the limits of
    [§6.3](#63-methods); bytes beyond the canonical encoding are not credited. A `tx.origin` rule would not stop a
    delegated account, and a cap at the votable `gasFee` would leave relayers uncovered after a low vote.

The bound on the loss from (1) is the vault cap itself, spread over time by the daily cap and the
24-hour delay (item 1). The vault cap is no longer bound to the bonds (D20; the former rule I18
and its "lower cap to the bound" proposals are removed): it is changed by a two-thirds relayer
proposal ([§8.7](#87-governance)) and signed to the vault by `T` relayers ([§6.3](#63-methods)
`setCap`), which enforces the founder limit, the ×2-per-7-days rule and the hard maximum.

---

## 4. Architecture

```
        Polygon                         Credits: ten contracts (D25, revision 9.6), no calls between them
 ┌───────────────────┐   ┌───────┐┌──────┐┌────────┐┌───────┐┌────────┐┌────────┐┌───────┐┌───────┐┌──────┐
 │ UsdcVault         │   │ Mint  ││Token ││Custody ││ Bonds ││Exchange││Registry││Attest ││ Tally ││ Gov  │
 │ deposit()─Deposit─┼─┐ │mints, ││csUSDC││records,││bonds, ││asks,   ││relayers││condi- ││votes, ││pro-  │
 │ claim(sigs) ◄─────┼┐│ │witness││ledger││proofs  ││keys,  ││band by ││signer  ││tions, ││digests││posals│
 │ signers, caps     │││ │orders ││burns ││        ││reserve││cert    ││sets    ││reports││rewards││appeal│
 └───────────────────┘││ └──▲────┘└──▲───┘└───▲────┘└───▲───┘└───▲────┘└───▲────┘└───▲───┘└───▲───┘└──▲───┘
        ▲ claim tx    ││    │ certificates: EIP-712 facts signed by T, a majority or two thirds of the relayers  │
 ┌──────┴──────────┐ ┌┴▼────┴────────┴────────┴────────┴────────┴─────────┴─────────┴────────┴────────┴───────┴┐
 │ static claim page│◄│ relayer 1..N: own Credits node, ≥ 2 Polygon RPCs, signatures over HTTPS, `post` fallback │
 └─────────────────┘ └─────────────────────────────────────────────────────────────────────────────────────────┘
```

- **`UsdcVault`** (Solidity, Polygon): holds user USDC and, in a separate ledger, the POL gas pool.
  No relayer bonds (D18). Not upgradable, no owner. **Unchanged by D25 and by revision 9.6**: claims and
  deposits never name a Credits contract ([§6](#6-polygon-contract-usdcvault)).
- **Ten Credits contracts** (Java, `SmartContract` v3; decision D25, revision 9.6, [§5](#5-credits-contracts)).
  A Credits transaction, deploys included, is refused above 100 KiB, and the single contract of
  revision 8 is about 300 KB of byte code ([§13.1](#131-verified)). Each of the ten is designed for
  at most 90,000 B of byte code without any shrinker (revision 9.5; 70 KB until 9.4), compiled from a source
  that the assembler has pruned of uncalled code (revision 9.6), with each deploy at most 100,352 B
  ([§5.15](#515-size-budgets-and-deploy)). Credits contracts cannot call or pay each other, so the ten never
  interact on chain: **relayers carry facts between them as certificates** ([§5.4](#54-certificates)).
  - **Token** (`CsUsdcToken`, token standard v1): the csUSDC ledger, credits from mint orders, burn requests,
    the `EXCHANGE` account. Holds no CS.
  - **Mint** (`CsUsdcMint`, new in 9.6): applies `Mint` certificates, keeps the mint records and the mint witness
    (`reportMintSigs`, orphan marks, mint participation, the conflict state) and issues mint orders to Token.
    Holds no CS and no csUSDC.
  - **Custody** (`CsUsdcCustody`): the withdrawal records the vault's claims refer to, with their roots, and the
    proofs of false signatures, which it keeps as public false-claim records. Holds no CS.
  - **Bonds** (`CsUsdcBonds`, new in 9.6): the CS bond deposits and bonds with their `Bind`, the signer keys, the
    slash reserve, the slashes and the end of life. Slashing reaches it from Custody as a `FalseClaim`
    certificate ([§5.1](#51-the-ten-contracts)).
  - **Exchange** (`CsUsdcExchange`): the CS order book (asks), the daily band set by `BandDay`, the conversion at
    mint, the buyback, the CS of buyers and of rewards.
  - **Registry** (`CsUsdcRegistry`): relayer records, `Bind`, statuses, the signer sets (source of
    truth), the bootstrap.
  - **Attest** (`CsUsdcAttest`): relayer conditions and participation reports.
  - **Tally** (`CsUsdcTally`): community voters and the community vote, digests, the reward
    accounting.
  - **Gov** (`CsUsdcGov`): proposals and votes, parameters and versions, block, migration and
    slash-reserve decisions, appeals.
- **Relayer**: a separate process next to a Credits full node, never inside the node. Reads both
  chains and the ten contracts, signs withdrawals for the vault and certificates for the Credits
  contracts, publishes both at its own HTTPS URL, collects the other relayers' signatures and submits
  certificates ([§7.10](#710-certificates-and-relays)).
- **Claim page**: static HTML/JS. Reads the withdrawal from Custody (through any public node API or a
  relayer's published copy), fetches signatures from the relayers' URLs registered in Registry, orders
  them, and lets the user send `claim` from their own wallet. When an urgent signed update (signer set,
  unpause) has its signatures but has not been applied for more than 1 hour, the page says so
  and offers a separate button to submit it at the user's own cost; it is never added to the user's
  claim or charged automatically, and the gas pool does not refund it (F6). Nor is the user's own `claim`
  refunded: the pool refunds a withdrawal only to a relayer's Polygon wallet or submitter ([§6.3](#63-methods)). A `Pause` is offered 5 minutes after it
  was published, while its deadline is at least 2 minutes away (revision 9.12): it lives at most 1 hour, so the
  1-hour rule would never offer it. The swap page reads the
  book from Exchange and the user's balance from Token.

### 4.1 Identities of a relayer

| Identity | Chain | Used for |
|---|---|---|
| Node wallet | Credits | The node's own key, on the relayer server (D14). Receives the delegations (its own do not count); pays the 100,000 CS bond to Bonds (D18); registers the relayer in Registry; sends attestations to Attest, digests and community votes to Tally, proposals, votes and appeals to Gov, pauses to Token; the bond and the owner share of rewards go to `csReturn` (D15) |
| Polygon wallet (`evmWallet`) | Polygon | Managed by the operator, not on the server; an ordinary key-held account, not a contract wallet (F15). Holds a few cents of POL and no bond (D18); sends `setSubmitter`; signs `Bind` at registration and at every signer rotation, and `Leave` |
| Polygon signing key (`evmSigner`) | Polygon (secp256k1) | Generated by the relayer software on the server; holds no funds; signs EIP-712 messages for the vault (claims, signer sets, …) **and the Credits certificates** ([§5.4](#54-certificates)); never sends a transaction. A key is registered once in the bridge's lifetime (M1) |

**Binding (D14).** The three are tied without any external standard: at registration both
`evmWallet` and `evmSigner` sign the message
`Bind(bytes32 nodeWallet,address evmWallet,address evmSigner,bytes32 csReturn,uint256 chainId,bytes32 creditsContract,uint64 nonce)`
(EIP-712, domain `name = "CreditsUsdcBridgeBind"`, `version = "1"`, `chainId` = Polygon chain id, no
`verifyingContract`; `creditsContract` = **Registry's** public key; `nonce` = the relayer's
`bindNonce`), and both Registry and Bonds recover both signers with the same pure-Java secp256k1
code as the proofs ([§13.1](#131-verified)). The same two signatures go to Registry (`applyRelayer`,
`rotateSigner`, `setRelayerReturn`) and to Bonds (`bindBond`, `bindUpdate`): Bonds never takes a
key, a Polygon wallet or a `csReturn` from a certificate ([§5.6](#56-custody-and-bonds)). `csReturn` is the
Credits address that receives the relayer's CS bond and its owner share of rewards (D15); it may be
any Credits wallet except a contract, ideally one kept offline.

**Leave (D15).** Leaving also needs the cold Polygon wallet: `evmWallet` signs
`Leave(bytes32 nodeWallet,uint256 chainId,bytes32 creditsContract,uint64 nonce)` in the same domain,
with the relayer's current `bindNonce` (which then grows); Registry and Bonds (`leaveBond`) check it. A thief
of the server keys can therefore neither leave nor redirect the bond.

### 4.2 Units and encodings

| Quantity | Representation |
|---|---|
| USDC on Polygon | `uint256`, 6 decimals (1 USDC = 10⁶ units) |
| csUSDC | `BigDecimal`, scale 6; `units = amount × 10⁶`, the same integer as the USDC amount on Polygon; no scaling (D23); stored as a `long` of 10⁻⁶ units (D24) |
| CS amounts kept by a contract | `BigDecimal`, scale 6 |
| One emitted CS transfer | ≤ 10⁸ CS (L1: a `double` holds 15 significant digits; 10⁸ with 6 decimals is 15); larger amounts are paid in several calls |
| Prices | csUSDC per 1 CS, `BigDecimal` scale 6, tick 10⁻⁶, at most 10⁶ |
| Time | Credits: `getBlockchainTimeMills()` (block time, ms); Polygon: `block.timestamp` (s) |
| Credits address | Contract argument: canonical base58 string of the 32-byte ed25519 public key; state and Polygon data: the raw 32 bytes (`bytes32`) (D24) |
| Polygon address | Contract argument: lowercase hex with `0x`, 42 characters, checked; state: 20 bytes; Polygon data: `address` |
| Magnitude of a decimal argument | Refused (`amount`) from its precision and scale alone, before any rescaling, when it has more integer digits than its bound or more than 6 decimals (Task 11: `1E+2147483647` costs microseconds, not executor heap) |

Rounding rule: every division rounds in favour of the contract (amounts paid out round down,
amounts charged round up), and every rounding difference is kept in a dust account so that
[§10](#10-invariants) holds exactly. A csUSDC balance left below 0.01 goes to the csUSDC dust
(`usdcDust`) and its entry is removed (D24).

---

## 5. Credits contracts

Decision D25 (owner, 2026-12-10): the Credits side is split into several contracts coordinated by
relayers with certificates, each deployed as byte code with a pointer source and a reproducible
build ([§5.15](#515-size-budgets-and-deploy)). The study proposed five; a measured shrinker gain of
only 4–10 % (ProGuard 7.7.0, 2026-12-10, [§13.1](#131-verified)) left its Token at about 89–95 KB,
too close to the hard limit, so revision 9 used seven; revision 9.5 raised the byte-code target to **90,000 B**
after the measured spike of the split plan's Task 6b. **Revision 9.6** (owner decision 2026-12-12) uses **nine**,
after the split plan's Task 9 measured Custody's partial port at 109,103 B (100,808 B with every uncalled method
pruned), above the deploy gate, and the re-partition study measured the shared base of every contract
([§5.15](#515-size-budgets-and-deploy)). Revision 8's rules for the single contract `CsUsdcBridge` apply unchanged
unless this section moves them, splits them or says otherwise; the contract built in Tasks 1–19 of the Credits
contract plan is the reference implementation of those rules (`contracts/credits/legacy/README.md`).

### 5.1 The ten contracts

**What decides the cut.**

1. **Size.** Every contract that holds a copy and accepts certificates carries an irreducible base: `Err`, `Enc`,
   `Keccak`, `Secp`, `Eip712`, the certificate engine (`Cert` with `Members`, `Done`, `Seqs`), `Budget`, `Copy`,
   `Genesis`, the channels (`Chan`, `SeqWin`, `Snap`), `Core` and the generic getters. **Measured: 42,816 B of byte
   code, 36,459 B with every uncalled method pruned** (re-partition study, 2026-12-11); `Decisions` costs about
   5–6 KB more where a contract receives decisions. At the 90,000 B target this leaves about 40–45 KB of features
   per contract with pruning, so the source-level pruner is a precondition ([§5.15](#515-size-budgets-and-deploy)).
   Revision 9 assumed 26–27 KB.
2. **Proofs stay trustless; confiscation is a certificate (S1, revision 9.6).** `proveFalseSignature` needs the
   withdrawal records, so it stays in Custody with them, open to anyone in every state. The records, proofs and
   bonds together measure at least 85–90 KB pruned before the rest of the bond rules, so the bonds move to
   **Bonds**, and a proven false signature reaches them as a `FalseClaim` certificate at a majority (option (C)
   below, [§3.3](#33-what-is-not-protected) item 25). **Custody creates each withdrawal record from a `Burn`
   certificate of Token's burn request** ([§5.6.2](#562-withdrawal-records)), as since revision 9.
3. **CS cannot move between contracts.** A contract-emitted transfer to a contract is refused
   ([§13.1](#131-verified)), so the slash reserve stays in Bonds with the bonds it comes from, and the order book's
   escrow, claims and pots stay in one contract.
4. **Trades stay atomic (S2).** A fill moves csUSDC and CS together inside Exchange. Exchange keeps
   no csUSDC balances of users: each buy arrives as a credit from Token carrying its instruction
   (buy, conversion, buyback slice), and every csUSDC that leaves Exchange (makers' proceeds, the
   unspent rest) goes back to Token as a debit ([§5.7](#57-exchange)). The csUSDC that backs Exchange sits in one
   reserved account, `EXCHANGE`, in Token's ledger. Exchange is not split: any split of asks, claims or pots would
   need a certificate inside a fill.
5. **One ledger.** Every csUSDC move stays atomic inside Token. The mint path is the one large block that can leave
   Token with **equal trust**: a `Mint` at `T` becomes a `Mint` at `T` applied in **Mint** plus a `MintOrder` at
   `T` applied in Token, and the mint witness goes with the mint records it needs.

| Contract | Wave | State it holds | Methods | CS held | Byte code (KB, pruned; [§5.15](#515-size-budgets-and-deploy)) |
|---|---|---|---|---|---:|
| **Registry** `CsUsdcRegistry` | 1 | relayer records and statuses with the `Bind` signatures of every key they had, key history and nonce floors (M1), signer sets (source of truth), versions, Bootstrap conditions, genesis | `applyRelayer`, `cancelApplication`, `setSignatureUrl`, `setRelayerReturn`, `rotateSigner`, `leave`, `activate`, `activateBootstrap`, `updateStatus`, `post`, `relay`, getters | none | ≈ 80–85 projected |
| **Bonds** `CsUsdcBonds` | 1 | bond deposits; bonds with their `Bind` data, signer keys and status counters; slash records; slash reserve and payout lists; `bondAmount`; applied `BondClear` keys; vault view; copy; block; the end-of-life releases applied from `bondRelease` decisions (Q2-B); no pause | `payable` `bond`, `bindBond`, `bindUpdate(nodeWallet, …)`, `lockBond`, `leaveBond(nodeWallet, …)`, `withdrawBondDeposit`, `withdrawBond`, `releaseExcessBond`, `slashUnbound`, `appeal`, `returnSlash`, `payReserve`, `relay`, getters (text) | bond deposits, bonds, reserve | ≈ 77.5 projected (measured part 85.2 before the moves of §5.15) |
| **Custody** `CsUsdcCustody` | 2 | withdrawal records, bucket and fold roots; false-claim records and the history of every signer key of its copy; `creditsConfirmations`; copy; no pause | `proveFalseSignature`, `relay`, getters (text) | none | ≈ 61 projected (measured part 54.0) |
| **Token** `CsUsdcToken` (token standard v1) | 2 | csUSDC ledger with `EXCHANGE`, allowances, supply, dust, `buybackFund`; applied mint orders; burn requests and credit records to Exchange (the last 512 in full, no roots); applied debits and shortfalls; Token parameters; vault view; copy; pause (two levels); block | token methods, `burnForEvm`, `migrate`, `toExchange`, `pause`, `approveUnpause`, `relay`, getters (text) | none (`payable` throws) | ≈ 84.5 projected (78–90) |
| **Mint** `CsUsdcMint` | 2 | the deposit window and mint records (hash, signer mask, time, one other hash and mask); mint orders; orphan marks and mint participation; the `mismatch` state; Mint parameters; vault view; block and `blockDepositLimit`; copy; flags | `mint`, `reportMintSigs`, `relay`, getters (text) | none | ≈ 63 projected |
| **Exchange** `CsUsdcExchange` | 2 | asks; the held band and the daily accumulator of qualifying fills; applied credits and the credit caps' window; debit records (the last 512, no roots); reward pots and payout lists; CS claims; copy; no decisions | `payable` `ask`, `cancelAsk`, `deliverCs`, `claimCs`, `relay`, getters (text) | ask escrow, CS bought, rewards, claims | ≈ 85 projected (79–91) |
| **Attest** `CsUsdcAttest` | 2 | attestation tallies (`conditions`, `participation`), condition runs, trusted days, a mirror of the relayer records, versions, copy | `attest`, `relay`, getters | none | ≈ 80–85 projected |
| **Tally** `CsUsdcTally` | 2 | voters and votes, digests and the snapshots they cover (the divergence flag, source 4), the digest participation per epoch, copy; its own `Decision` handler (`admitVersion`, `retireVersion`, `block`) | `registerVoter`, `submitVoters`, `voteApplication`, `submitDigest`, `relay`, getters (text, `getSnapshot` and `getChannels` JSON) | none | 88,827 B measured (Task 31) |
| **Rewards** `CsUsdcRewards` (revision 9.9) | 2 | the epochs' `Participation` from Attest, Tally and Mint, the `Payees` of each member, member tenure (`joined`) from its own mirror, `ownerShare` and its pending decisions, the `Payout` parts of the epoch closed last, the participation flag (source 10), copy | `closeAccounting`, `relay`, getters (JSON) | none | 79,589 B measured (Task 31) |
| **Gov** `CsUsdcGov` | 2 | proposals and votes, the parameter master copy, versions, executed vault actions, slash records with per-slash reserve bookkeeping (pooling, the pay-prover proposal), copy; receives no `Decision` | `propose`, `vote`, `execute`, `attachReserveList`, `relay`, getters | none | ≈ 83 projected |

Every contract: Java 11, one top-level class (nested static classes allowed), `extends
com.credits.scapi.v3.SmartContract`; only Token implements
`com.credits.scapi.v1.ExtensionTokenStandard` (name "Credits Bridged USDC", symbol `csUSDC`, 6
decimals). No owner field, no admin method, no constructor privileges.

**Where slashing could live, and what each choice costs** (Q2: the owner chose (A) on 2026-12-11, changed it to
(B) the same day, revision 9.5, and adopted **(C) with (B)'s end-of-life rules** on 2026-12-12, revision 9.6, for
size; the sizes of (A), (B), (D) and (E) are revision 9's estimates, the measured ones are in
[§5.15](#515-size-budgets-and-deploy)):

| Option | Size | Trust cost |
|---|---|---|
| (A) Custody: records, proofs and bonds together; ledger in Token; records from `Burn` certificates (revisions 9 to 9.4) | estimated 67–71 KB; **measured 109,103 B** at the partial port (100,808 B pruned, about 10 KB of rules still unbuilt) | A signature on a claim the records do not hold is slashed at once, with no certificate. A colluding **majority** (equal to `T` for N ≤ 13) can certify a `Burn` that differs from Token's request ([§3.3](#33-what-is-not-protected) item 18) |
| (B) As (A), with the end-of-life bond rules moved to Gov decisions (revision 9.5) | Custody ≈ 62–68 KB estimated (−4 KB) | Everything of (A). The release of a bond held by the end of life becomes a **majority** decision (`bondRelease`, [§5.6.5](#565-end-of-life)), refused when a hard condition the bonds' contract can check fails ([§3.3](#33-what-is-not-protected) item 31). **Kept in revision 9.6, in Bonds** |
| **(C) Bonds in their own contract, proofs with the records, slashes carried at a majority (adopted in revision 9.6)** | Custody ≈ 61 KB, Bonds ≈ 77.5 KB pruned (study) | **Slashing is no longer automatic**: the proof stays trustless and public, but the confiscation reaches the bonds only by a `FalseClaim` certificate that the coalition that signed the false claim can withhold whenever it is a majority, that is for every N ≤ 14. Bonds releases a former member's bond only on a `BondClear` at `ceil(2N/3)`, so below two thirds the coalition cannot recover its bonds ([§3.3](#33-what-is-not-protected) items 25 and 32) |
| (D) Proofs and bonds together, records certified to them (roots, next id) | saves ≈ 12 KB in Custody | The coalition can withhold or inflate the certified roots and next id, so its false claims stop being provable. Rejected |
| (E) Everything in Token (the study's five-contract Token) | ≈ 99 KB, ≈ 89–95 KB with the measured shrinker | No new trust cost, but no safe margin under the 101 KB limit. Rejected |

### 5.2 Rules common to the ten contracts

- **Lazy work.** Every method that changes state reads time once with `getBlockchainTimeMills()` and
  runs that contract's due lazy updates first (as built, plan Decision 30, each contract running only
  the steps it holds), bounded by 50 lazy updates per call, each charged before its change; a step
  out of budget resumes at the next call. Outside `Normal` only the expiries run.
- **Records instead of events.** Credits has no event log. Every fact that relayers, the claim page or
  another contract needs is recorded in state under a sequential id or a key and exposed by `@Getter`
  methods; certificates are built from these records ([§5.4](#54-certificates)).
- **Getters and formats.** Arguments use Variant types: ids `long`, amounts `BigDecimal`, everything
  else `String`. Signatures are `0x` + 130 hex with `v` ∈ {27, 28}; hashes `0x` + 64 lowercase hex.
  Results that are not plain values are compact JSON with keys in a fixed order in Registry, Attest, Tally and
  Gov, and `|`-separated text with the same fields in the same fixed order in Token, Mint, Custody, Bonds and
  Exchange, which carry no `Json` helper (N9 for Custody; revision 9.6 for the other four, for size; several
  records are joined by `\n`). Amounts as decimal strings, csUSDC and CS scale 6, times in ms, Credits keys
  base58, Polygon addresses lowercase; list getters cap `count` at 100. Every getter of revision 8 (as built,
  `contracts/credits/legacy/README.md` "Getters") keeps its name and fields in the contract that now holds its
  data, in that contract's format; each contract also has
  `getState()`, `getBounds()`, `getAccounts()` (its own ledgers), `getSignerSet(nonce)` (its copy),
  `getGenesis()`, `getSnapshot()`, `getParams()`, `getCertDone(type, key)` (whether a certificate
  was applied, or waits for its delay; on a channel target the answer set of [§7.11](#711-channel-checksums): `none`, `pending`, `applied`, `late`, `received`, `stale`) and `getChannels()` (its channel ends, [§7.11](#711-channel-checksums)).
  A change to these names or formats is a change to the relayer.
- **`getCertsDone(String type, String keys)`** (revision 9.19; Token, Mint, Custody, Exchange): `keys` are 1 to 100
  certificate keys joined by `,` (`limit` otherwise). It answers what `getCertDone(type, key)` answers for each, in
  the same order, joined by `\n`. In Exchange `BandDay` is refused (`state`), so that this getter never reads the time and
  works as a plain getter on a real node.
- **Channel checksums** (owner decision 2026-12-11, [§7.11](#711-channel-checksums)). For every channel end
  of the channel table that a contract holds, it keeps a counter and an order-independent accumulator `acc =
  (acc + uint256(keccak256(channelId ‖ recordKey ‖ recordHash))) mod 2^256`: a source adds each record when it
  emits it, a target each record on first receipt (also one it counts without applying). They show in
  `getChannels()`, in the hourly snapshot and so in the digest. They are an **alarm, never a gate**: no call is
  refused, delayed or changed because of a channel accumulator.
- **Errors** ([§5.13](#513-errors)). A failed call keeps the previous state and emits nothing.
- **Bounded state** ([§5.11](#511-bounded-state-and-work)): every collection has a bound in code; a call
  that would exceed it throws `limit` before any change, or the collection evicts as stated.
- **`payable`** throws in Token, Mint, Custody, Registry, Attest, Tally, Rewards and Gov (the node then returns the CS);
  Bonds accepts only `bond`, Exchange only `ask`.
- **Pause** only in Token ([§5.10](#510-pause), revision 9.6); the other nine move no user value on their
  own (Exchange's csUSDC enters and leaves through Token, whose pause stops it; Mint's orders and Custody's
  records need Token and the vault to move anything; Bonds holds its former members' bonds until `BondClear`).

### 5.3 Signer-set copies and thresholds

- **Source of truth.** Registry records every signer set exactly as revision 8 did (members are the
  `Active` relayers and those `Inactive` for divergence alone for less than 7 days, sorted by signer;
  never fewer than 2 members; set 0 has `freezeFounders = false`, every later set `true`;
  `foundersToAdd` always empty; at most one set per call). The relayers sign each new set as the
  vault's `SignerSet` message ([§6.2](#62-eip-712)).
- **Copies.** Token, Mint, Custody, Bonds, Exchange, Attest, Tally, Rewards and Gov each keep a **copy** (nine copies): the current set
  (signers with their node wallets) and its nonce, starting from set 0 carried by the genesis
  ([§5.14](#514-bootstrap-and-genesis)). A copy at nonce `n` applies set `n + 1` only when given the
  **same `SignerSet` message and signatures the vault accepts**: hashed in the vault's EIP-712 domain
  (vault address and chain id from the genesis), signed by a **majority** (`floor(N/2) + 1`) of the members of set `n`,
  sorted, 2 to 64 members, nonce exactly `n + 1`. This is the vault's own rule ([§6.3](#63-methods)
  `updateSigners`, a majority since revision 9.10), so every copy follows the vault's history and no separate set certificate is
  signed. **Why not `T`** (revision 9.10, final review C-3): from `N = 14` `T = 7` is below the majority, and whoever may install a
  set owns every later majority and two-thirds check of the copy (its bonds, its reserve, its pauses, its `Burn`s). At `T`, seven of
  64 relayers could have signed a set made of themselves into any copy. For `N ≤ 13` `T` is the majority and nothing changes; from
  `N = 14` a set needs 8 to 33 signatures. Claims, mints and every other fact keep `T`; the vault's own `T` actions are unchanged. The
  cost is liveness only: `N − majority + 1` silent relayers stop membership changes, as they already stop burns, credits, statuses and flags. Relayers submit each new set to the vault and to the nine copies
  ([§7.10](#710-certificates-and-relays)).
- **Thresholds in a copy.** `N` = members of the copy; `T = max(2, min(floor(N/2) + 1, 7))`; majority =
  `floor(N/2) + 1`; two thirds = `ceil(2N/3)`; `U = max(T, ceil(2N/3))`. Registry computes the same
  values from its latest recorded set for the certificates it receives; its own on-chain rules keep
  counting its `Active` relayers as in revision 8. Members of a copy include relayers `Inactive` for
  divergence for less than 7 days, as on the vault.
- **Direct calls.** A node wallet listed in a copy may call that contract's relayer methods (`pause`,
  `approveUnpause`, `propose`, `vote`, `attest`, `submitDigest`) without a signature: the set records
  the node wallets (F3).
- **Bonds never counts a slashed key.** When Bonds slashes a relayer ([§5.6.4](#564-slashing-by-proof-and-slash-reserve)),
  every key of that node wallet stops counting in Bonds at once, whatever its copy says, for every certificate
  except `SignerSet`. Bonds still applies every `SignerSet` exactly as the vault does, counting every member of
  its current set, also one that lists a key it slashed: it never refuses a set, so its copy cannot stall while a
  `Slashed` certificate is withheld (M7). The other copies know no slashes ([§3.3](#33-what-is-not-protected)
  item 25).
- **Lag.** A copy can be behind the vault or Registry by one or more nonces while its new set is being
  relayed. Meanwhile it counts its own copy only: a relayer removed by a newer set still counts there,
  and a new member's signature does not count yet; certificates that need a new member wait. The vault
  has the same window ([§3.3](#33-what-is-not-protected) item 15). Every copy exposes its nonce and the
  time it applied it (`getSignerSet(-1)`); the watchdog compares them ([§7.5](#75-watchdog-every-cycle)).

### 5.4 Certificates

A **certificate** carries one fact from the contract (or chain) that holds it to the contract that
needs it. It is an EIP-712 struct signed by relayers' Polygon signing keys (`evmSigner`) and submitted
by anyone, usually a relayer, in one Credits transaction: `relay(type, fields, payload, sigs)` on the
target. **The signers vouch for the fact, not the submitter**: an honest relayer signs a certificate
only when the fact holds in its own reading of the source contract and of Polygon at the stated id,
never because another relayer or contract says so.

**Envelope.**

- Domain: `EIP712Domain(string name,string version,uint256 chainId)` with `name =
  "CreditsUsdcBridgeCert"`, `version = "1"`, `chainId` = `EVM_CHAIN_ID` (no `verifyingContract`:
  Credits keys are 32 bytes). `SignerSet` alone uses the vault's domain.
- Every struct starts with `bytes32 bridge` = Registry's public key, the identity of this bridge
  instance, fixed by the genesis ([§5.14](#514-bootstrap-and-genesis)). A certificate therefore cannot
  be replayed to another bridge or another chain id. It is **not** bound to one target: a fact that
  several contracts need (a block, a slash, a vault view) is signed once and submitted to each; each
  target accepts only the types listed for it and keeps its own record of what it applied.
- `fields`: the struct's values as text, `|`-separated in type-string order (integers decimal; `bytes32`
  values, hashes and Credits keys `0x` + 64 hex; addresses lowercase; `bool` `1`/`0`). Types with a list
  carry it as `payload` (≤ 4 KB, formats of the payload formats below) and its `keccak256` in the
  struct; `payload` is `""` otherwise.
- `sigs`: concatenated 65-byte signatures (`0x` + 130 hex each), low-`s`, `v` ∈ {27, 28}, sorted by
  signer address ascending, no duplicates, at most 64. A signature that does not recover, or recovers to a
  key that is not a member of the target's current copy (for `Genesis` and `BootstrapConditions`: of the
  set the rule names), is **ignored**; the fact applies only when the members' signatures reach the
  threshold (`signature` otherwise) (L1). The submitter sends just enough signatures (with a mint, every one it has
  collected: [§7.10](#710-certificates-and-relays)).
- `relay` answers `applied` or `pending <time>` (accepted, waiting for a delay), or throws `done`
  (already applied or superseded), `signature`, `cap` (a hard cap), `time`, `state` or `limit`.

**Thresholds.** Positive facts at `T`; facts that harm a relayer, the daily band and the **signer set itself** (revision 9.10, C-3), at a **majority**; two-thirds
decisions and the release of a former member's bond (`BondClear`) at **`ceil(2N/3)`**; all counted on the target's copy. For N ≤ 13 `T` is the majority; from N = 14
`T = 7` is below it, which is why harmful facts, signer sets and majority decisions are never carried at `T`.

**Replay, order and done-sets.** Each type names its key below. A target applies a key at most once and
keeps a bounded record: a watermark with a window above it for sequential ids (as
`mintedBelow`/`mintedAbove`), strict order where the table says so, or the last sequence number per
subject where a later certificate supersedes an earlier one. **Sequence numbers** (M6): Registry keeps one
global status counter, increased at every status or `csReturn` change of any record, and `RelayerStatus` is
keyed by node wallet (a relayer id is a slot, reused after compaction, so it is data, not the key); each
flag source keeps **one** monotonic `seq` counter for all its flags (its `flags.<source>` channel, S1), shown per
`(nodeWallet, reason)` by a getter, and relayers sign exactly the value the source shows. A target applies a
sequence number greater than the last it applied for that subject (a node wallet for statuses, a `(nodeWallet,
reason)` pair of that source for flags, the values drawn from the single counter), so a reused slot or a new
holder of it is never refused. No set nonce is carried: signers are
counted against the copy at submission, so a certificate signed earlier by members removed since counts
only its signers who are still members, and nothing pending must be signed again after a set change.

**Delays and caps in the target.** A target re-checks every hard cap of [§11](#11-parameters) in its own
code (Gov does not repeat them). A **risk-raising** decision takes effect in the target 7 days after
the certificate arrives (`pending`), so that even a coalition that skipped Gov cannot take away the
users' exit window; a newer decision of the same key replaces a pending one, and its 7 days restart from
its own arrival. A target refuses (`state`) a `param` for a key it does not hold (L4). While the target is paused
only risk-lowering decisions and `conflict` apply; the others wait. Risk-lowering decisions, the block,
version admissions and retirements, the bond amount and the conflict resolution take effect at once
([§5.9](#593-gov)).

| Type (fields after `bytes32 bridge`) | Source → targets | Threshold | Key, order | Target checks |
|---|---|---|---|---|
| `SignerSet` (the vault's message, vault domain) | Registry's recorded set → Token, Mint, Custody, Bonds, Exchange, Attest, Tally, Rewards, Gov (nine copies) | a **majority** of the copy's set `n` (revision 9.10; `T` before) | `nonce = n + 1`, strict | 2–64 members, sorted; applied exactly as the vault applies it, in every copy (Bonds too, [§5.3](#53-signer-set-copies-and-thresholds)) |
| `Genesis(bytes32 bridge,bytes32 token,bytes32 custody,bytes32 exchange,bytes32 attest,bytes32 tally,bytes32 gov,bytes32 bonds,bytes32 mint,bytes32 rewards,address vault,bytes32 initialSetHash,uint256 cap,uint256 dailyCap,uint256 conservativePrice,uint64 t0,bytes32 versionsHash)` + payload: set 0 and the versions (revision 9.6: nine addresses, `bridge` being Registry's) | founders → all nine | more than half of set 0 | once | [§5.14](#514-bootstrap-and-genesis) |
| `VaultView(bytes32 bridge,uint64 hour,uint256 userUsdc,uint64 nextDepositId,uint256 cap,uint256 dailyCap,uint64 signerNonce,bool withdrawOnly,uint64 blockedDepositId)` | Polygon (finalized, greatest timestamp ≤ hour start) → Token, Mint, Bonds | `T` | `hour` newer than the held view; current or previous hour only | `signerNonce` not above the copy's nonce, not below the held view's (`mismatch`); values stay while none arrives (F13) |
| `Mint(bytes32 bridge,uint64 depositId,bytes32 to,uint256 amount,uint64 maxCsPrice,bytes32 evmTxHash)` | Polygon `Deposit` → **Mint** (method `mint`) | `T` | `depositId` once (watermark, window 256) | [§5.5b](#55b-mint) |
| `MintOrder(bytes32 bridge,uint64 depositId,bytes32 to,uint256 net,uint256 fee,uint256 conversion,uint64 maxCsPrice)` (new in 9.6) | Mint order record → Token | `T` | `depositId` once (watermark, window 256; no strict order, N1) | [§5.5.3](#553-mint-orders) |
| `Burn(bytes32 bridge,uint64 withdrawalId,uint8 kind,bytes32 from,address to,uint256 amount,bytes32 creditsTo,address fallback)` | Token burn request → Custody | **majority** (H3) | `withdrawalId` = Custody's `nextWithdrawalId`, strict | [§5.6.2](#562-withdrawal-records) |
| `ExchangeCredit(bytes32 bridge,uint64 creditId,uint8 kind,bytes32 wallet,uint256 amount,uint64 price)` (kind 0 buy with `price` = maximum price, 1 conversion with `price` = `maxCsPrice`, 2 buyback slice) | Token credit record → Exchange | **majority** (P3: it decides whose in-flight csUSDC an id spends) | `creditId` once (watermark, window 256) | the credit caps of [§5.7.2](#572-credits-in-debits-out) (H2): a credit above them buys nothing and returns its amount (N1) |
| `ExchangeDebits(bytes32 bridge,uint64 fromId,uint64 toId,bytes32 payloadHash)` + payload `debitId:creditId:kind:wallet:amount,...` (kind 0 unspent rest, 1 maker proceeds, 2 swap fees to the fund) | Exchange debit records → Token | `T` | `fromId` = Token's next debit id, strict; a range of ≤ 64 ids | each debit paid only for an open credit Token recorded and only up to its residual; any other debit is **void** (ignored, counted, never a shortfall) and the range still applies (P3); not during a full pause |
| `BandDay(bytes32 bridge,uint64 day,uint64 ref,uint64 floor,uint64 ceil)` (new in 9.6; prices in 10⁻⁶ csUSDC per CS) | relayers' reading of Exchange's day accumulator and Gov's band parameters → Exchange | **majority** (it decides what conversions and the buyback pay, as `ExchangeCredit`) | `day` newer than the held band; today or yesterday only | the hard ratchet of [§5.7.3](#573-asks-and-band) |
| `FalseClaim(bytes32 bridge,uint64 falseId,address signer,uint64 withdrawalId,bytes32 claimHash,bytes32 prover,uint64 provedAt)` (new in 9.6) | Custody false-claim record → Bonds | **majority** (it harms a relayer) | `falseId` once (a done-set of 2,048 bits, one per possible `falseId`, revision 9.8; `falseId ≥ 2,048` refused `cap`) | [§5.6.4](#564-slashing-by-proof-and-slash-reserve) |
| `Slashed(bytes32 bridge,uint64 slashId,bytes32 nodeWallet,address signer,uint64 slashedAt,bytes32 prover,uint256 reserveCs)` | **Bonds** slash record → Registry, Gov | majority | `slashId` once | Registry: status `Slashed` with its `slashId`, out of the next set; Gov: reserve record, appeal window, automatic pay-prover proposal. Bonds releases the bond of a node wallet that Registry calls `Slashed` without a slash in Bonds as for `Exiting` (H5) |
| `BondClear(bytes32 bridge,bytes32 nodeWallet,uint64 exitNonce,uint64 at)` (new in 9.6; `throughWithdrawalId` dropped in 9.7, its fields canonical) | relayers' reading of Custody and of the vault's paid claims → Bonds | **`ceil(2N/3)`** (equal to `U` for every N ≥ 2) | `(nodeWallet, exitNonce)` once; no order between node wallets | [§5.6.3](#563-bonds) item 4 |
| `RelayerFlag(bytes32 bridge,uint8 source,uint64 seq,bytes32 nodeWallet,uint8 reason,bool on,uint64 at)` | Token (16 unfounded), **Mint** (8 orphans), Attest (2 conditions), Tally (4 divergence), **Rewards** (1 participation; flag source 10, revision 9.9) → Registry; Custody and Bonds emit none | majority, `on` and `off` (M1) | per `(source, nodeWallet, reason)`: `seq` drawn from the source's single flag counter (S1), applied when greater than the last applied for that pair (M6) | the source may set that reason ([§5.8](#58-registry)) |
| `RelayerStatus(bytes32 bridge,uint64 seq,uint64 relayerId,bytes32 nodeWallet,uint8 status,bytes32 csReturn,uint64 voteStart,uint64 voteEnd)` | Registry record → **Bonds**, Attest, Tally, **Rewards** | majority | per `nodeWallet`: `seq` = Registry's global status counter, greater than the last applied for that wallet (M6) | Bonds: bond lock and release; Attest, Tally, Rewards: their mirrors; Rewards takes `csReturn` (from `Bind`) for owner shares (M3) |
| `ConditionsDay(bytes32 bridge,uint64 day,bytes32 payloadHash)` + payload: relayer ids with all four conditions accepted true that day | Attest → Registry | `T` | `day` once | [§5.8](#58-registry) `activate` |
| `VoteOutcome(bytes32 bridge,uint64 relayerId,uint64 voteStart,bool passed,uint64 passedAt)` | Tally → Registry | **majority** (H4) | per `(relayerId, voteStart)` once | `voteStart` equals the application's own; [§5.8](#58-registry) `activate` |
| `BootstrapConditions(bytes32 bridge,uint64 day,bytes32 payloadHash)` + payload `relayerId:DTFB,...` | applicants → Registry | the Bootstrap rule, per subject | `day` today or yesterday; idempotent | signers are `Applied` applicants of now ([§5.14](#514-bootstrap-and-genesis)) |
| `Participation(bytes32 bridge,uint64 epoch,uint8 source,bytes32 payloadHash)` + payload `nodeWallet:done:expected,...` | **Mint** (source 9: mint signatures), Attest (5: conditions, reports), Tally (6: digests; revision 9.9) → **Rewards** | **majority** (M2) | `(epoch, source)` once | the epoch has ended and is the last ended one (epoch cur−1) |
| `Payees(bytes32 bridge,uint64 epoch,bytes32 nodeWallet,bytes32 payloadHash)` + payload `wallet:amount,...` (≤ 16) | relayers' delegation reads → **Rewards** | `T` | `(epoch, nodeWallet)` once | a member of the copy; rev 8 `payees` list format; no `csReturn` (M3) |
| `Payout(bytes32 bridge,uint64 epoch,uint32 part,bytes32 payloadHash)` + payload `wallet:ppb,...` (shares of the pot in parts per 10⁹) | **Rewards** accounting → Exchange | `T` | `(epoch, part)` once | Σ of the epoch's parts ≤ 10⁹ |
| `Decision(bytes32 bridge,uint64 proposalId,uint8 kind,uint64 seq,bytes32 keyHash,bytes32 valueHash,uint64 executedAt)` + payload `key\|value` | Gov executed proposal → the contracts its kind names ([§5.9](#593-gov)): Token, Mint, Custody, Bonds, Registry, Attest, Tally, Rewards; never Exchange or Gov (revisions 9.6 and 9.9) | the kind's: majority or `ceil(2N/3)` | `proposalId` once; per `(kind, key)` `seq` greater than the last applied | hard caps; delay if risk-raising |

**The certificates of revision 9.6.**

- **`MintOrder`** (Mint → Token, `T`). It is the same positive fact as the `Mint` it follows: a colluding `T` could
  already invent a `Mint`. Relayers sign it from Mint's order record at `creditsConfirmations` depth, which Mint holds
  only after its own `T` check of the Polygon `Mint`, or, once Mint has evicted that record, from their archive checked
  by a replay of Mint, as for burns, credits and debits (revision 9.7, review H-3). Mint keeps the last 1,024 orders,
  four times Token's window. Token's checks are in [§5.5.3](#553-mint-orders); a mint order is never refused by a
  table (N1), and an order beyond Token's window is refused `limit` and answers `none`, so it is relayed again: no
  order is ever dropped.
- **`FalseClaim`** (Custody → Bonds, majority). Custody is the source: `proveFalseSignature` records it
  ([§5.6.4](#564-slashing-by-proof-and-slash-reserve)). Relayers sign it from Custody's record at `creditsConfirmations`
  depth, or from their archive checked by replay once Custody has evicted it (revision 9.7, review M-2): a
  deterministic on-chain fact, read, not judged. Before submitting it they relay any missing `Bind` of the signer's
  key to Bonds. Bonds refuses (`state`, not recorded) a `FalseClaim` for a key it has not bound or a bond that is
  inert, so it is relayed again later (review M-1); since revision 9.8 (review N-3) Bonds records applied ids in a
  done-set of 2,048 bits with no window, so a refused id never holds back the ids after it; one for a node wallet already slashed, or a bond already
  released, is counted and answers `received` (not applied): the public record in Custody stays as evidence for the
  reserve vote. The payload does not carry the claim and its signature for Bonds to re-verify: real claim signatures
  of honest keys are public on Polygon, so it would not stop a lying majority, and it would cost Bonds the `Claims`
  module. A majority can also certify a `FalseClaim` that Custody never recorded: [§3.3](#33-what-is-not-protected)
  item 38 bounds that power.
- **`BondClear`** (relayers → Bonds, `ceil(2N/3)`). A derived fact like `VaultView` and `Payees`, re-derived by each
  signer (M2), with no channel. Since revision 9.7 (review H-2) its fields are **canonical**, so every honest signer
  signs the same struct and the one-fact-per-key rule of [§7.10](#710-certificates-and-relays) cannot split them:
  `BondClear(bytes32 bridge,bytes32 nodeWallet,uint64 exitNonce,uint64 at)` with `exitNonce` and `exitAt` as Bonds'
  `getBond` shows them and
  `at = ceilHour(max(exitAt, removedFromVaultAt) + 30 days + Σ pauseMs)`, where `Σ pauseMs` is the total length of the
  closed pauses that node wallet started on Token and on the vault while its bond was bound (from Token's call history
  and the vault's `PauseApplied`/`Unpaused` events). A pause counts for the relayer that opened the episode, from its first pause
  to its unpause: a full level that expires leaves the single level and ends nothing (revision 9.12). And `ceilHour` rounds up to the next full
  hour. Relayers sign it only when, in their own reading: `at ≤ now` (Credits block time); no pause that node wallet
  started is still open; Custody holds no false-claim record for any key of that node wallet; and every vault claim
  accepted so far (paid or queued, review L-3) that carries a signature of those keys matches Custody's record (a
  mismatch is proven in Custody first; a claim whose signers cannot be read counts against the whole set of its block,
  [§3.3](#33-what-is-not-protected) item 32). Bonds' checks are in [§5.6.3](#563-bonds) item 4.
- **`BandDay`** (relayers → Exchange, majority). A derived fact with no channel, and since revision 9.7 (review M-7) a
  **pure function of on-chain values**: Exchange's held band, Exchange's accumulator of `day − 1` and its last
  qualifying day per threshold, and Gov's executed parameters as they stood at 00:00 UTC of `day` (a risk-raising band
  parameter counts only if executed at least 7 days before that instant, the delay Exchange applied until revision
  9.5). The computation is in [§5.7.3](#573-asks-and-band). A missing day keeps the held band; the next certificate
  continues from the held band, not from the band that would have been certified. Relayers sign it for today as soon as
  yesterday's is settled ([§5.7.3](#573-asks-and-band), revision 9.12).

**The replay rule of `Decision`** (revision 9.9, Tasks 28, 29 and 32; owner-approved). A target keeps, per
`(kind, key)` subject, the last applied `seq`; a decision is applied only with a greater `seq`. The table of subjects
holds at most 256 per target, and a certificate is judged against block time `now` when its subject is **absent**
(never seen or evicted), so that an old decision cannot be replayed after its subject left the table (comparisons on
`executedAt` are unsigned):

- `executedAt ≤ now − 14 days`: answered `done` and not applied (a decision that old is no longer applied for an unseen
  subject; a relayer sends a decision within 14 days of its execution, and a first decision for a subject that is
  already older must be proposed again);
- `executedAt > now + 1 hour`: answered `time`, never recorded;
- a **subject applied and idle for 14 days + 1 hour is evictable**: it makes room when the table is full, so a contract no
  longer halts for good after about 248 `conflict` decisions (Mint) or about 94 slashes (Bonds) (the Gov-wide `seq`
  of the earlier design is not needed); a subject whose decision is still waiting out its delay is never evicted, and a
  full table of such subjects refuses a new one `limit`;
- **Registry exempts `block` from the age check**: an absent `block` subject is applied whatever its age, because `block`
  only closes `applyRelayer` and `activate`, has no `seq` to protect and is never undone. Attest, Registry, Tally,
  Rewards and the library `Decisions` (Token, Mint, Custody, Bonds) apply the same rule.

A first decision of an unseen subject that is older than 14 days is thus refused, however honest (open item, §14.2:
relayer guidance for the first decision).

**End-of-life releases** (Q2 option B, revision 9.5; in Bonds since 9.6). After a block, Bonds releases the bond of a
node wallet that was a member at `blockedAt` only on a `Decision` of kind **`bondRelease`** (kind 14), the existing
`Decision` certificate with no new type:

| Kind | Key / value | Pass (Gov) | Certified at | Key, order | In Bonds |
|---|---|---|---|---|---|
| `bondRelease` | a node wallet (base58): the early release of a member the set could lose; or `final`: the final release of every bound bond / `—` | majority, only while Gov's block flag is set | majority | `proposalId` once; per `(bondRelease, key)` `seq` greater than the last applied | risk-raising: applied 7 days after arrival (Bonds has no pause); refused `state` at arrival and skipped at application when a hard condition of [§5.6.5](#565-end-of-life) fails |

Relayers vote for and sign a `bondRelease` only when the whole end-of-life rule of [§5.6.5](#565-end-of-life)
holds in their own reading of the vault and of Bonds, including the 1 % condition that Bonds does not check. A
refused certificate is not recorded, so the same one can be relayed again once Bonds' conditions hold, within Gov's
execution window.

**Payload formats** (revision 8 §5.8 rules: decimals with `.` and no exponent, 6 decimals for csUSDC, CS and
prices unless whole CS is stated, `1`/`0`/`u`, Credits wallets base58, Polygon addresses and hashes lowercase;
wallet lists sorted by the raw 32-byte key compared as unsigned bytes). `Genesis`: `signer:nodeWallet:evmWallet,...`
(set 0 sorted by signer), then `|` and the versions sorted and `,`-joined (`versionsHash` = keccak256 of that
part); `MintOrder`, `FalseClaim`, `BondClear` and `BandDay` carry no payload; `BootstrapConditions`: `relayerId:DTFB,...` sorted by id; `ConditionsDay`:
ids sorted, `,`-joined; `ExchangeDebits`: `debitId:creditId:kind:wallet:amount,...` by id, `amount` csUSDC with 6
decimals (the `fields` of a certificate carry 10⁻⁶ units; payloads carry decimals); `Participation`:
`nodeWallet:done:expected,...` by key (Mint's lists the members of its copy first, then the other counted wallets, at most 64; Rewards accepts any order; final review minor 4); `Payees`: `wallet:amount,...` whole CS, by amount descending then key,
≤ 16; `Payout`: `wallet:ppb,...` by key; `Decision`: `key|value` as Gov's proposal text.

**Several certificates in one call** (revision 9.19, owner). Certificates stay as they are, one fact each with its own
signatures; one transaction carries several. `relay`, `mint` and `reportMintSigs` stay.

| Method | Contract | Entries |
|---|---|---|
| `String relayMany(String type, String entries)` (A) | Token: `MintOrder`; Custody: `Burn`; Exchange: `ExchangeCredit`; any other type `state` | certificates of `type` |
| `String mintMany(String entries)` (A) | Mint | `Mint` certificates to apply |
| `String reportMany(String entries)` (A) | Mint | `Mint` data with members' signatures, as `reportMintSigs` |

- **Format.** `entries` is 1 to 16 entries joined by `\n`, with none at the end. An entry is `<fields>#<sigs>`: `fields` and
  `sigs` exactly as in `relay` (in Mint the `Mint` fields `depositId|to|amount|maxCsPrice|evmTxHash`, `to` as `0x` +
  64 hex, integers in 10⁻⁶ units). None of these types has a payload.
- **Bounds**, before anything else (`limit`): 16 entries, 20,480 characters, and **64 signatures in the whole call**, counted
  from the lengths of all `sigs`, the entries that will be skipped included.
- **Two passes.** First every entry is parsed. A malformed one, a wrong type, or what `relay` refuses for the whole contract
  (`paused`, `state`; in `mintMany` an open conflict, `paused`) throws and nothing is applied. Then the entries are taken in
  their order, each seeing the state the one before left.
- **Answer.** One line for each entry, in order, joined by `\n`:

| Line | When | The entry |
|---|---|---|
| `applied` | the checks passed | applied exactly as by `relay` or `mint`, its channel ends included |
| `done` | its key is already applied; in `reportMany`: minted, record no longer kept | skipped before its signatures are recovered |
| `order` | Custody only: `withdrawalId` above `nextWithdrawalId` | skipped before its signatures are recovered |
| `limit` | its id is beyond the window ([§5.5.3](#553-mint-orders), [§5.5b](#55b-mint)) | skipped, not recorded: it can be sent again |
| `blocked` | `mintMany` only: Mint is blocked and the id is at or above `blockDepositLimit` | skipped |
| `signature` | fewer members' signatures than the type's threshold (`reportMany`: none) | nothing applied |
| `later` | Exchange only: 50 fills or more were made in this call before this entry | skipped, and so is every entry after it |
| `state` | `reportMany` only: the id is not minted | nothing recorded |
| `ok <joined> <orphans>`, `mismatch` | `reportMany` only: as `reportMintSigs` | recorded |

- **A contract never catches an exception and goes on.** Each line above other than `applied` and `ok` comes from a check made
  **before** the entry changes anything. Whatever else is refused (`cap`, `address`, unsorted signatures, a bug) throws,
  and the whole call leaves the state as it was. A caught exception could leave half an entry applied.
- **Windowed types** (`MintOrder`, `Mint`, `ExchangeCredit`): a skipped entry does not hold the others. **`Burn` stays
  strict**: after an entry that is not applied, the later ids answer `order`.
- The same key twice in one call: the second answers `done`. Lazy work runs once, before the entries. A call makes at most
  99 fills (49, and one more credit of 50).
- **What does not change:** the digests, the thresholds, the windows, one fact per key, the channels, the participation
  (`mintMany` counts each entry's signers as `mint` does), and the proof of a false signature: that is about the vault's
  `Claim`, one per withdrawal, checked against Custody's record, which a batch creates with the same content.
- A relayer keeps a transaction below 20 KiB, where the node's fee rises, and takes `getCertDone`, not the answer, as the
  truth about each key ([§7.10](#710-certificates-and-relays)).

**Cost** (M9). Each signature costs one secp256k1 recovery. Measured: 7 recoveries in 12–19 ms in CI
(Task 2); `recoverMany` of 16 at the single contract's maximum state 115–172 ms median for the whole call,
234 ms at most (Task 19), so ≈ 5–8 ms per recovery with the JIT; the older probe's 13.6–25 ms medians
included a call each. The 43 signatures of a two-thirds certificate at `N = 64` therefore cost ≈ 0.3–0.4 s:
within the 1 s gate, but to be measured at each contract's bounds ([§13.2](#132-to-verify) item 18). If a
contract misses the gate, the fallback is a certificate accumulated over several calls (a signer mask per
key and struct hash, at most 4 open), at about 1 KB of byte code; N is never capped below 64 for it.
Signatures are call arguments, not state.

**What `relay` never does.** It never moves CS except as the rules of the applied fact say (a `FalseClaim` moves a
bond into the reserve inside Bonds, a `Payout` credits CS claims inside Exchange: nothing leaves a contract by
`relay`), never accepts a type not listed for its contract, and never lets a certificate change a `Bind`, a signer
key or a `csReturn` in Bonds.

**As built (revision 9.9).** A `SignerSet` payload is capped at 8,383 B per type, not 4,096 B for every payload (Task 6: the
lib's `SignerSet` of 64 members). `getCertDone` of a `Payout` whose entry waits for a claim slot answers `pending`
with no time. Every `getCertDone` answer set is in the README's "Relayer interface".

### 5.5 Token

#### 5.5.1 State

| Field | Content | Bound |
|---|---|---|
| constants | `EVM_CHAIN_ID`, `USDC_TOKEN`, `REGISTRY_KEY`, `SET0_HASH`, hard caps | fixed |
| `state`, `genesis` | `Unlinked` until the genesis, then `Normal`; the ten addresses, vault, set-0 hash, `t0` | fixed |
| `params` | `bridgeFee`, `bridgeFeeRate`, `minWithdrawal`, `swapFee` (R2, for `toExchange`); pending risk-raising decisions (revision 9.6: the deposit parameters live in Mint) | ≤ 16 pending |
| `balances` | csUSDC balances, key32 ‖ units (D24); the key of 32 zero bytes is `EXCHANGE` | `MAX_HOLDERS` ([§11](#11-parameters)) |
| `allowed` | allowances, owner32 ‖ spender32 ‖ units | 512 in all, 20 per owner; only owners with a balance |
| `parkRoots`, `parkRows`, `parked` (revision 9.19) | the Merkle roots of the parked balances, one per bucket of 256; the rows of the last 4 buckets; the sum still parked, in 10⁻⁶ units | 8,192 roots of 32 B; 4 × 256 rows of 40 B |
| `totalSupply`, `usdcDust`, `buybackFund` | all csUSDC; balances left below 0.01; bridge and swap fees not yet sent as buyback slices | — |
| `orders` | applied mint orders: `mintedBelow`, `mintedAbove` over `depositId` (revision 9.6; the mint records are in Mint) | window 256 |
| `hashes` (revision 9.22) | the `recordHash` of each of the last applied mint orders, at slot `depositId mod 256` ([§7.11](#711-channel-checksums)) | 256 × 32 B |
| `burns` | burn requests: id (= withdrawal id), kind, from, to, amount, `creditsTo`, `fallback`, time; `nextWithdrawalId` | the last 512 in full, no roots (revision 9.6); never lost (C1: archives and replay) |
| `credits` | credit records to Exchange: id, kind, wallet, amount, price, time, **residual** (amount not yet debited); `nextCreditId` | kept in full while open (residual > 0) or among the last 512; at most 1,024 open, at most 8 open per wallet for `toExchange`, the last 256 open slots only for a wallet with no open credit (P3, R1); an open credit stays in the open table until it settles; no roots (revision 9.6; leaf `hashStruct(ExchangeCredit)` of the record as created, residual excluded, R3, for the channel and the archive) |
| `debits`, `shortfalls` | next debit id to apply; void debits counted; the shortfall counter (ranges refused because `EXCHANGE` was short, only after a bug, P3) and the debit ids a `voidShortfall` voided until their range applies | ≤ 64 voided ids |
| `copy`, `vaultView`, `pause`, `snapshot`, `flags` | [§5.3](#53-signer-set-copies-and-thresholds); last view; [§5.10](#510-pause); digest values at the first call of the hour; the unfounded flag (reason 16) | — |
| `blocked`, `blockedAt`, `migration` | permanent block; the migration target and when `migrate` opens | fixed |

#### 5.5.2 Ledger, holders and the `EXCHANGE` account

Token methods as in revision 8: `getName()`, `getSymbol()`, `getDecimal()`, `totalSupply()`,
`balanceOf(owner)`, `allowance(owner, spender)` (`@Getter`); `transfer`, `transferFrom`, `approve`;
`burn` always throws `use burnForEvm`; `setFrozen` always throws (no admin); `register()` changes
no ledger: it runs the lazy work ([§5.2](#52-rules-common-to-the-ten-contracts): the hourly snapshot, the buyback slot,
the due decisions) and nothing else, in every state, also while paused or blocked. It is the call a relayer makes
in an hour in which nobody else called Token, so that the slice of the hour is sent and the snapshot exists
(a replay of Token's records is confirmed only by a later snapshot). `getNextCreditId()` is
the id the next credit takes: the list getters show only the kept records, so an id below it that they do not show
has left the contract.

**Holder policy (D24, as built).** `transfer`/`transferFrom` create a new holder only with a resulting
balance of at least 1 csUSDC and while fewer than `MAX_HOLDERS` entries exist (`limit`); an existing
holder may receive any amount. A balance left below 0.01 csUSDC goes to `usdcDust` and the entry is
removed. `transferFrom` refuses (`amount`) to leave the owner 0 < rest < 0.01. A new allowance needs an
owner with a balance, and the owner's allowances go with its entry. Mints and applied debits are
exempt (a mint or a payment never fails; each needs a real deposit or a real trade, known risk of
[§3.3](#33-what-is-not-protected) item 16).

**`EXCHANGE` account.** The key of 32 zero bytes holds the csUSDC in flight to and inside Exchange. No
method accepts it as a `to`, `from`, spender or owner argument (`address`). It is **exempt from the 0.01 dust sweep
and from the holder rules** (revision 9.7, review M-5): a few thousandths left between two debit ranges of one credit
still belong to that credit's residual and are never moved to `usdcDust`.

- `toExchange(amount, maxPrice)` (U; `Normal`, not paused, not blocked; `1 ≤ amount ≤ vaultView.dailyCap`,
  `amount` otherwise, C1, H2): refused `limit` before any change when the caller already has **8 open
  credits**, when **768 or more** credits are open and the caller already has one open, or when **1,024** are
  open (P3, R1: the last 256 slots are kept for wallets with no open credit, so a griefer needs at least 1,024
  funded wallets and still cannot shut out a newcomer; a wallet's open credits are those of any kind whose
  `wallet` is the caller). It charges the **swap fee on the whole amount**, `max(swapFee × amount, 0.05)`
  csUSDC (R1: the minimum bridge fee's value), to `buybackFund` whether or not anything fills (P2: a spammer pays the
  buyback that rewards the relayers); moves the rest from the caller to `EXCHANGE` and records credit `k` of
  kind 0: a buy of CS from the asks for at most that rest (no further swap fee in Exchange), not above
  `maxPrice` (0 = any). Returns `k`.
- At a mint order, the conversion budget goes to `EXCHANGE` with a credit of kind 1 (skipped, the conversion
  added to the net for `to`, while 1,024 credits are open: a mint order is never refused, N1). A slice is skipped
  likewise. Credits of
  kinds 1 and 2 take any free slot up to 1,024: neither the per-wallet bound nor the reserved 256 applies to
  them (R1).
- **Buyback slices** (D1, N3): epochs are 7 days of 168 hour slots from the genesis `t0`. At the roll,
  `sliceBudget = floor6(buybackFund / 168)`; the first call of each hour slot, while Token is not paused,
  moves one slice (at most what is left of the fund) to `EXCHANGE` with a credit of kind 2. Skipped slots are
  not caught up.
  Fees that arrive during an epoch wait for the next roll.
- `relay` of `ExchangeDebits`: each debit names its `creditId` and is paid only if that credit is open in
  Token and only up to its residual, which it lowers; a credit whose residual reaches 0 is settled. Paid, it
  moves its amount from `EXCHANGE` to its wallet (kinds 0 and 1) or to `buybackFund` (kind 2, swap fees). Any
  other debit (a credit Token never recorded, a settled credit, more than the residual) is **void**: ignored
  and counted, never a shortfall, and the range still applies (P3). Since `EXCHANGE` always holds the open
  credits' residuals, a valid debit always fits. Since revision 9.7 (review M-4) a debit is paid only from **its own
  credit's backing**: `EXCHANGE − Σ residuals of the other open credits ≥ amount` (Token keeps `Σ residuals` as one
  counter), never against `EXCHANGE` as a whole, so no debit is ever paid with another user's in-flight csUSDC. A
  valid debit that fails this test is a bug, a **shortfall**: Token keeps no shortfall table but refuses the whole
  range (`limit`), counts it (`shortfalls`, the `getShortfalls()` counter with the refused range's `fromId` and debit
  id) and so stops the strict debit channel at that range; the range is retried and applies once its debits pass the
  test (the bug repaired). A `voidShortfall` decision (two thirds, 7 days after arrival, so at least 21 days after
  the proposal, N3, Q9) names debit ids (≤ 64) that Token then treats as void **and writes off from their credits'
  residuals**, recording the total written off (`getShortfalls()`); the range applies and the channel runs again
  ([§3.3](#33-what-is-not-protected) item 28).

**Parking** (revision 9.19, owner 2026-12-25). Mint orders and debits may open rows beyond `HOLDER_CAP`, and any payment can be
sent on until a cent is left, so rows were cheap. Near the cap Token moves the smallest balances out of its ledger
into a Merkle root. The amount stays its owner's.

- **When.** At the start of `relay`, `relayMany`, `register` and `unpark`, once linked, in every state, after the other lazy work and
  before the call's own; once per call, charged as one lazy update. So every call that opens rows past the cap also parks. No other
  method parks, so a user's own call never fails because its balance was just parked (`unpark` pays into a row whether one is
  there or not). It parks when the ledger holds at least `HOLDER_CAP − 256` rows (21,744), at least 256 of them
  may be parked, and fewer than 8,192 buckets exist. Otherwise nothing happens and the call goes on: **no mint order, debit or
  other call is ever refused or delayed for parking**. A call opens at most 64 rows and a parking removes 256.
- **What.** A row may be parked when it holds less than 1 csUSDC, is not `EXCHANGE`, and its owner has given no allowance that is still open.
  The 256 smallest go, ordered by amount, then by the raw 32-byte key as unsigned bytes.
- **Bucket.** They form bucket `b`, the number of buckets made before. Its leaves are in the order of the raw keys (unsigned, ascending),
  index 0 to 255, **not** in the order of the amounts. `leaf = keccak256(key32 ‖ units8)`: the raw key and the amount in 10⁻⁶ csUSDC as an
  8-byte big-endian integer, 40 bytes. A node is `keccak256(left ‖ right)`, 64 bytes; the tree is full, with 8 levels. Token keeps the root,
  and the rows of the last 4 buckets.
- **`void unpark(String owner, long bucket, int index, BigDecimal amount, String path, String to)`** (A; every state once
  linked, also at a full pause and while blocked). `path` is `0x` + 512 hex: the 8 siblings, bottom first. In this order:
  - `amount` as in every Token method (`amount`); `owner` a canonical key (`address`);
  - `to` empty means the owner. The owner itself may name another recipient, under the rules of `transfer` (`address`); any other
    caller may only leave it empty or name the owner (`address`);
  - `path` has its form (`proof`), and `to` is not `EXCHANGE` (`address`);
  - `bucket` exists, `index` is 0 to 255, and the leaf of (`owner`, `amount`) at `index` gives the bucket's root (`proof`);
  - the leaf becomes 32 zero bytes and the root is computed anew with the same path, so each balance is taken once;
  - `parked` falls by the amount and `to` gets it as from a debit: neither the holder cap nor the 1 csUSDC of a new holder
    applies.
- After an `unpark` the other proofs of that bucket are out of date (`proof`) and are made again from the list and the leaves taken since.
- **Getters.** `getParkedInfo()`: `buckets|8192|firstKept|parked` (`firstKept` the lowest bucket whose rows are still shown,
  `parked` csUSDC with 6 decimals). `getParked(long bucket)`: the root as it is now, then, for the last 4 buckets, 256 lines joined by
  `\n`, one per index: `wallet|amount`, or `-` for a leaf already taken; `""` for no such bucket. `getAccounts()` gains
  `parked` as its last field: `supply|exchange|dust|fund|residuals|parked`.
- `balanceOf` does not count a parked balance; `totalSupply` does ([§10](#10-invariants) I5). A holder takes a parked balance back before
  `migrate`. Vectors: `testvectors/parking.json`. The limits are in [§3.3](#33-what-is-not-protected) item 43.

**Source records are never lost (C1).** Burn requests and credit records stay in full for the last 512 ids
(a credit also while it is open, in the open table until it settles). Since revision 9.6 Token keeps **no bucket or
fold roots** (the re-partition study's Token reduction, as Exchange's debits): an older record is kept by the
relayers' archives, stored at first sight and served to peers, and can always be rebuilt by **re-executing Token's
deployed byte code** from the chain's call history ([§7.10](#710-certificates-and-relays), [§3.3](#33-what-is-not-protected)
item 37). **Leaves (R3).** A burn's leaf is `hashStruct(Burn)` and a credit's `hashStruct(ExchangeCredit)` of the
record **as created** (the residual is not part of it): the `recordHash` of the `burns` and `credits` channels
([§7.11](#711-channel-checksums)) and the archive's check of a replayed record. **No throttle** (N2): a burn request or
credit record is never refused for the relayers' sake; the archives and the chain's call history are enough, and a
global hourly limit would be a cheap stall of every user. So a strict channel never needs to skip an id (no
`skipRange` valve, which would let a majority erase records: [§3.3](#33-what-is-not-protected) item 26).

Getters (text): `getCredit(id)`, `getCreditsFrom(id, n)`, `getBurn(id)`, `getBurnsFrom(id, n)`, `getShortfalls()`
([§7.10](#710-certificates-and-relays)).

**As built (revision 9.9; Tasks 10, 17, 18, 19).** A debit is paid only against its own credit: kind 0 against a credit of
kind 0 or 1 and only to that credit's recorded wallet, kind 1 to the maker (never the zero key), kind 2 only against a
kind-2 credit and to `buybackFund` (a zero key in kind 2 is the fund). Credit and debit ids start at 0. A shortfall is
**answered, not thrown**: `limit: shortfall <debitId>` with the count kept (a throw would undo it). `voidShortfall`
(1 to 64 debit ids, two thirds, 7 days) is accepted only while a range is refused and pending and every id lies in
that range, `fromId` to `fromId + 63`; its ids are dropped at apply unless they still belong to the refused range, and
it is refused unless Token's held vault view has `withdrawOnly` for a `migration`. A named debit that fails its
backing test pays `min(amount, backing)` to its recipient and only the rest is written off from the credit's residual
(a partly paid debit counts as paid, one that pays nothing as void), so I5 stays exact. The 64-id value is 1,279
characters, so the decision value bound `Decisions.MAX_VALUE` is 1,280 and a relayer signs shorter ranges when a range of
64 debits does not fit its payload. After an unfounded pause episode the flags are raised on the next call; a flag is
never capped but follows the bans. `slices` stop while paused. A mint order below the minimum bridge fee nets 0 and a mint
order applied while Token is blocked carries no fee or conversion.

#### 5.5.3 Mint orders

Since revision 9.6 Token applies no `Mint` certificate: Mint does ([§5.5b](#55b-mint)) and issues a mint order, which
relayers carry to Token as a `MintOrder` at `T`. `relay` of `MintOrder(depositId, to, net, fee, conversion,
maxCsPrice)` (A; `Normal`, not paused at either level, so mints close on a single pause as before):

1. `depositId < mintedBelow + 256` and not applied (`done`); window and watermark as `mintedBelow`/`mintedAbove`, no
   strict order, so one withheld order never stalls the others (N1). An order at or beyond `mintedBelow + 256` is
   refused **`limit`, never `done`**, and is not recorded: `getCertDone` answers `none` for it, so relayers relay it
   again once the window has moved, lowest `depositId` first (revision 9.7, review H-3). Mint keeps 1,024 orders and
   relayers archive every order, so no order is ever lost while Token is behind.
2. Signers: `T` distinct members of Token's copy.
3. Hard caps (`cap`, [§11](#11-parameters)): `0 < net + fee + conversion ≤ MAX_DEPOSIT` (1,000,000 USDC, the vault's
   `MAX_CAP`); `fee ≤ MAX_ORDER_FEE` (2 csUSDC) `+ floor(1 % × (net + fee + conversion))`: the minimum bridge
   fee's hard cap of 1, 1 % of `CONVERSION_MAX_HARD` for the swap fee, and the bridge fee at its highest rate; no
   parameter is read, so an order made before a change of the fee still applies, and a false order's fee stays
   bounded by its amount;
   `conversion ≤ CONVERSION_MAX_HARD` (100 csUSDC); `to` not `EXCHANGE`, not zero (`address`). The block is **not** a
   reason to refuse (revision 9.7, review C-2): Mint fixes `fee` and `conversion` from its own block flag, and the
   `block` decision reaches Mint and Token as separate relays.
4. Credit `net` to `to`; `fee` to `buybackFund`; `conversion` to `EXCHANGE` with a credit of kind 1 (`to`,
   `conversion`, `maxCsPrice`), or, while 1,024 credits are open, `conversion` to `to` with `net` (N1). **While Token
   is blocked**, the whole `net + fee + conversion` goes to `to`: no fee to `buybackFund`, no credit to `EXCHANGE`
   (the no-fee rule of [§5.5.5](#555-block); N1, I13). So an order Mint recorded before it learned of the block is credited in
   full whenever it reaches Token.
5. Mark `depositId` applied; add the order to the `mintOrders` channel (target end), and keep its `recordHash` at slot
   `depositId mod 256` (revision 9.22, [§7.11](#711-channel-checksums)).

**A mint order is never refused by a table, a cap of the holder policy or a window** other than the deposit-id
window of step 1 (N1): credit records are never refused, the credit is exempt from the holder rule, and the
conversion runs later in Exchange, where a credit that hits a cap or finds no claim slot buys nothing and returns its
whole amount. **H1 holds**: a relayer that signs other data never blocks the order.


#### 5.5.4 Burn requests and migration

`burnForEvm(amount, evmAddress)` (U) and `migrate(amount, newCreditsAddress, fallbackEvmAddress)` (U) keep
revision 8's checks as built, and burn at once in Token:

- `burnForEvm`: the fee is `fee(amount)` of [§11](#11-parameters), taken out of `amount`; `amount ≥ minWithdrawal`;
  `amount − fee(amount) ≤ vaultView.dailyCap` (`cap`: a larger
  withdrawal is split by the user); `evmAddress` lowercase `0x` + 40 hex, not zero, not the vault, not
  `USDC_TOKEN` (`address`); a balance of `amount`. `fee(amount)` to the fund (**none while blocked**), the
  net burnt; burn request `w` of kind 0 recorded. **Open while paused for net amounts below
  `delayThreshold` (1,000 csUSDC), closed during a full pause** (D2, D9; revision 8 §5.12 is right, its
  §5.4 "Not paused" was wrong: SPEC-AMEND Task 5). Returns `w`, the withdrawal id.
- `migrate`: only while blocked with a migration target, from 7 days after the `migration` decision
  arrived (`time`), not paused; `newCreditsAddress` canonical, not all zero, not a contract of this
  bridge, not the new bridge's Token; `fallbackEvmAddress` valid, not zero, not the vault, not
  `USDC_TOKEN`, not the new vault; `minWithdrawal ≤ amount ≤ vaultView.dailyCap`; **no bridge fee**; the
  whole amount burnt, burn request of kind 1 (`to` = the new vault) (SPEC-AMEND Task 17).
- The withdrawal record that the vault's claim refers to is created in Custody from the `Burn`
  certificate of `w` ([§5.6.2](#562-withdrawal-records)). Relayers sign the vault `Claim` only from the
  Custody record, and only when it equals Token's request `w`. A request is refused (`limit`) under the
  rules of [§5.5.2](#552-ledger-holders-and-the-exchange-account) (no throttle).

#### 5.5.5 Block

From the `Decision` kinds `block` and `migration` ([§5.9](#593-gov)), as built in Task 17: `blocked` at
once, `blockedAt`; no bridge fee on burns from then on (SPEC-AMEND §8.10), and a mint order is credited in full to
its `to`, its fee and conversion included (revision 9.7, review C-2); `toExchange` refuses `blocked`; the remaining `buybackFund` keeps leaving as slices (the
buyback CS then go to the relayers as rewards, [§5.7.4](#574-buyback-and-rewards)), so nothing is stranded. A `migration` is set **once**: a second one is refused `state` at arrival, and one that arrived while Token was paused and waited is skipped when it would apply after another (the target and the 7 days of `migrate` never move).
`blockDepositLimit` lives in Mint since revision 9.6 ([§5.5b](#55b-mint)).

### 5.5b Mint

New in revision 9.6: the mint path and the mint witness that were Token's (revision 9 §5.5.3). Mint holds no CS and
no csUSDC; its only output that moves value is the mint order, which Token applies.

**State.**

| Field | Content | Bound |
|---|---|---|
| constants | `EVM_CHAIN_ID`, `USDC_TOKEN`, `REGISTRY_KEY`, `SET0_HASH`, hard caps | fixed |
| `state`, `genesis`, `copy`, `snapshot` | as in Token | — |
| `params` | `bridgeFee`, `bridgeFeeRate`, `minDeposit`, `conversionRate`/`Min`/`Max`, `swapFee` (for the conversion's fee, R2); pending risk-raising decisions | ≤ 16 pending |
| `mints` | `mintedBelow`, `mintedAbove`; records of the last 256 minted ids (`hashStruct(Mint)`, signer mask, time; one other hash with its mask) | window 256; 256 records |
| `orders` | the mint order of each recorded id (`net`, `fee`, `conversion`, `maxCsPrice`), the source of `MintOrder`; `nextOrderId` = the deposit id | the last 1,024 orders (revision 9.7, review H-3: four times Token's window; older ones are signed from the relayers' archives) |
| `orphans`, `participation`, `flags` | orphan marks per node wallet (7 days); mint-signature counts per node wallet and epoch; the orphan flag (reason 8) | per member; 2 × 64 flags |
| `mismatch` | the deposit id and the two hashes of a conflict, until the `conflict` decision | one |
| `vaultView`, `blocked`, `blockedAt`, `blockDepositLimit` | last view; permanent block; the limit set by the first `withdrawOnly` view accepted while blocked | fixed |

**Mints.** `mint(depositId, to, amount, maxCsPrice, evmTxHash, sigs)` (A; `Normal`, not in `mismatch`; while blocked
only ids below `blockDepositLimit` once attested) applies a `Mint` certificate:

1. `depositId < vaultView.nextDepositId + 4,096` and `< mintedBelow + 256`; not minted (`done`); while
   blocked with `blockDepositLimit` set, `depositId < blockDepositLimit` (`blocked`).
2. Signers: `T` distinct members of Mint's copy. The certificate's `maxCsPrice` is at most 10^12 (`amount` otherwise: above it Mint cannot price it, and
   the deposit id would never be minted); see §7.3 step 3 for what relayers sign.
3. `bridge = fee(A)` of [§11](#11-parameters) (none while blocked); conversion budget as revision 8 §5.7.1 step 2 (`budget =
   floor6(min(conversionRate × (A − bridge), conversionMax))`, raised to `conversionMin` when `A − bridge ≥ 10 ×
   conversionMin`); no budget while blocked, nor when `to` is one of the ten genesis addresses, whose claims could
   never be delivered (N8). The conversion's swap fee `swap = ceil6(swapFee × budget)` is charged on the budget,
   whether or not it fills (R2, revision 9.6, as on `toExchange`). The order is `fee = bridge + swap`, `conversion =
   budget − swap`, `net = A − bridge − budget`, so `net + fee + conversion = A`.
4. Record the mint (`hashStruct(Mint)`, signer mask, time) and the **mint order** `depositId` (`to`, `net`, `fee`,
   `conversion`, `maxCsPrice`), added to the `mintOrders` channel (source end), and the deposit to the `mints`
   channel (target end).

The two bounds of step 1 have different work (revision 9.20). `mintedBelow + 256` keeps the record of minted ids
finite (the watermark and its window) and allows at most 256 ids to be minted past the lowest one that is not.
`vaultView.nextDepositId + 4,096` ties a mint to deposits the vault had: it stops an id that is far beyond them, from a
defect or from signers who did not also sign a false view. It is **not** a defence against `T` signers who collude: they
sign the `VaultView` too, at the same threshold, and may give it any `nextDepositId`. Against them the limits are the
two-window pace above, `MAX_DEPOSIT` and Token's order caps on each mint, and the watchdogs, which compare every record
with the finalized deposits of Polygon (`mint-beyond-deposits`, `mint-hash`, I1) and pause. Those `T` signers can
mint enough real deposits after a false one to move its record, and its order, out of Mint at once; the watchdog then
compares the order Mint holds, or reads the mint from Mint's history, and does not count the run as complete until it
has ([§7.5](#75-watchdog-every-cycle)). The view comes once an hour,
so this bound is also the most deposits of one hour, beyond those the view already counted, that are credited without
waiting for the next view.

**A mint is never refused by a table, a cap or a window** other than the deposit-id window of step 1 (N1), and
**H1 holds**: a relayer that signs other data never blocks the mint.

`reportMintSigs(depositId, to, amount, maxCsPrice, evmTxHash, sigs)` (A, every state once linked) takes
members' signatures on `Mint` data for a minted id whose record is kept:

- on the minted data: each new signer joins the record's mask; within 10 minutes of the mint it counts
  for participation (once per signer and id);
- on other data: each signer gets an **orphan mark** (once per id). The first other hash is kept with
  its mask; when that mask reaches `T` members, Mint enters **`mismatch`**: it refuses `mint` (`paused`) and issues
  no order until the `conflict` decision names one of the two hashes. A second other hash marks orphans but does not
  start a second conflict (SPEC-AMEND, Task 4). Token's full stop on a conflict is the relayers' duty
  ([§7.5](#75-watchdog-every-cycle), [§3.3](#33-what-is-not-protected) item 33).

**Orphan rule.** More than 3 orphan marks in 7 days for a node wallet: Mint sets its orphan flag, which relayers
carry to Registry as `RelayerFlag` reason 8 (majority); the flag clears (`off`, also at a **majority**, as the §5.4
table and M1 require) when the 7-day count is back to 3 or fewer. A flag never refuses a user call: when the flag
table is full the change waits for room (Task 8 ruling).

**Participation.** Per epoch Mint counts each member's mint signatures within 10 minutes of each mint; relayers
certify the epoch's counts to Rewards as `Participation` (source 9, Mint).

**Vault view and block.** `relay` of `VaultView` (`T`) as in Token; of `Decision` kinds `param` (`bridgeFee`,
`minDeposit`, `conversionRate`, `conversionMin`, `conversionMax`, `swapFee`, `bridgeFeeRate`), `minDeposit`, `conflict` and `block`.
The first `VaultView` with `withdrawOnly` accepted while blocked sets `blockDepositLimit = blockedDepositId`.

**`mintMany` and `reportMany`** (revision 9.19): several deposits in one call, [§5.4](#54-certificates). An entry of `mintMany` is
applied by the steps above, in the same order; an amount above `MAX_DEPOSIT` throws `cap`.

`getMintsFrom(long id, int n)` (revision 9.19): the `getMint` line of **every** id from `max(id, 0)` on, at most `min(n, 100)`
of them and none above the highest id minted, joined by `\n`; an id in between that is not minted is shown with status 0. So an id
at or above the first one not shown, when fewer than `min(n, 100)` came, is not minted.

Getters (text): `getMint(id)`, `getMintedBelow()`, `getOrder(id)` (the `MintOrder` fields in catalogue order),
`getOrdersFrom(id, n)`, `getMismatch()`, `getFlag(nodeWallet, reason)`, `getParticipation(epoch)`, `getVaultView()`.

**As built (revision 9.9; Tasks 20, 21).** The **mismatch trigger** of Mint is the **union** of the members that
report any hash other than the minted one, once that union reaches `T` (a faulty `T` already breaks the bridge); it
replaces the per-hash count. Mint keeps two other-hash slots (not four) by the state bound, and after a signer-set change
it **freezes** the participation and orphan accounting of an id when it has no old copy (it translates masks by wallet
when it has one). An orphan mark is not recorded while the orphan table is full of raised flags and is retried at the
next report; relayers report the "other" hash again after a conflict ends. `getMintedBelow()` answers
`mintedBelow|nextOrderId`. Mint's worst state is about 255 KB (the 250 KB target has no room), asserted at 256,000 B.

### 5.6 Custody and Bonds

Until revision 9.5 one contract, Custody, held the records, the proofs and the bonds. Since revision 9.6 **Custody**
keeps the withdrawal records and the proofs (§5.6.2, the proof part of §5.6.4) and **Bonds** keeps the bonds, the
keys, the slash reserve and the end of life (§5.6.3, the slash and reserve part of §5.6.4, §5.6.5). A proven false
signature reaches Bonds as a `FalseClaim` certificate ([§5.1](#51-the-ten-contracts) option C). Neither has a pause.

#### 5.6.1 State

**Custody.**

| Field | Content | Bound |
|---|---|---|
| constants | `EVM_CHAIN_ID`, `REGISTRY_KEY`, `SET0_HASH` (Custody is in the second wave since revision 9.6), `USDC_TOKEN`, hard caps | fixed |
| `state`, `genesis`, `copy`, `snapshot` | as in Token; no pause | — |
| `params` | `creditsConfirmations` (for `proofDepth`; the only `param` key); pending decisions | — |
| `withdrawals` | records kept in full (kind, from, to, arrival time, amount, kind-1 `creditsTo` and `fallback`), bucket roots of `WITHDRAWAL_BUCKET` (256), fold roots of 1,024 bucket roots; the claim hash is recomputed, never stored or taken from a caller; `nextWithdrawalId` | 256–511 records; 1,023 roots; 256 folds (≈ 67 M withdrawals) |
| `signerHistory` | every signer key that was a member of Custody's copy since set 0, with its node wallet and whether a false claim was recorded for it (the keys that `proveFalseSignature` accepts, one false claim each) | 2,048 |
| `falseClaims` | false-claim records `falseId → (signer, withdrawalId, claimHash, prover, provedAt)`; `nextFalseId` | the last 256 in full, then the counter |

**Bonds.**

| Field | Content | Bound |
|---|---|---|
| constants | `EVM_CHAIN_ID`, `REGISTRY_KEY` (Registry's key, compiled in: Registry and Bonds are the first wave), `USDC_TOKEN`, `MIN_BOND`, hard caps | fixed |
| `state`, `genesis`, `copy`, `vaultView`, `snapshot` | as in Token; no pause | — |
| `bondAmount` | from a `Decision` of kind `bond` only; Bonds has no `param` key | — |
| `bondDeposits` | CS paid with `bond`, not yet bound | 64; stale eviction |
| `bonds` | per bound node wallet: `evmWallet`, `csReturn`, `bindNonce`, `bondCs`, `locked` (inert until locked, revision 9.7), status mirror (`RelayerStatus` seq, status), membership (`exitNonce`, `exitAt`, `removedFromVaultAt`), the `exitNonce` of its applied `BondClear`, `excessReleaseAt`, `slashId` | 64 records |
| `signerKeys` | every signer key bound in Bonds → node wallet, valid from/until (M1) | 2,048 |
| `statusSeq` | the last applied `RelayerStatus` `seq` per node wallet, kept after the bond record is compacted, so an old status cannot replay against a later bond (N7) | 2,048, like `signerKeys`; full: see §5.6.3 (revision 9.11) |
| `falseIds` | the `FalseClaim` ids received: a done-set of 2,048 bits, one per possible `falseId` (revision 9.8, review N-3: Custody records at most one false claim per key of its `signerHistory`, which holds at most 2,048 keys, M1, so every real `falseId` is below 2,048); no watermark and no window | 2,048 bits (256 B) |
| `slashes` | slash records, the source of `Slashed`: `slashId`, node wallet, signer, prover, `slashedAt`, `reserveCs`, `proverShare`, what is left of them, the `falseId` they came from (or `slashUnbound`), the appeal (`appealAt`, `evidenceHash`) and whether an `uphold` applied (revision 9.7) | the last 256 (each needs a slashed bond) |
| `slashReserveCs`, `reservePayouts` | total reserve; executed payout lists still to pay | 4 lists × 16 |
| `blocked`, `blockedAt` | the block (no 1 % base: the voters check the 1 % rule, Q2-B) | fixed |
| `releases` | applied `bondRelease` decisions: the node wallets released early and the `final` flag; pending ones wait in the decisions table | 64 + 1 |

#### 5.6.2 Withdrawal records

`relay` of a `Burn` certificate at a **majority** (the §5.4 table, H3), strictly in order (`withdrawalId = nextWithdrawalId`), creates
the record of withdrawal `withdrawalId` with the request's fields and Custody's arrival time; ids are
Token's, so a claim, a record and a burn request share one id. Compaction as built (D24): when
`2 × WITHDRAWAL_BUCKET` records are kept, the oldest 256 become one bucket root (leaves
`hashStruct(Claim)` in id order, keccak256 of left ‖ right, always full); every 1,024 bucket roots fold
into one fold root; at most 256 folds (`limit`). Getters: `getWithdrawal(id)`, `getWithdrawalsFrom(id,
n)`, `getWithdrawalRoot(bucket)`, `getWithdrawalFoldRoot(fold)`, `getNextWithdrawalId()`, `claimHash(...)`.

`Burn` is carried at a **majority** (H3): it decides whose withdrawal an id is. A `Burn` that differs from
Token's request cannot be detected by Custody; the relayers' watchdog compares the two
([§7.5](#75-watchdog-every-cycle)) and pauses, and I1 and I3 count it ([§10](#10-invariants)). The false `Burn`
is not slashable and funds nothing; the user whose request lost its id can be reimbursed only from bonds
slashed on other occasions, by a two-thirds vote pro rata to Token's burn requests without a paid claim
([§8.8](#88-slashing-by-proof)), and no reimbursement is guaranteed (N6). This is the trust cost of option (A) of
[§5.1](#51-the-ten-contracts) and [§3.3](#33-what-is-not-protected) item 18. A correction certificate for an
id already recorded is not provided: it would only help from N = 14 and costs Custody's size budget
(ruling, item 18).

#### 5.6.3 Bonds

1. **Deposit.** The node wallet pays the bond with `payable` `bond` (refused above `bondAmount` or while
   blocked). At most 64 unbound deposits; on a full table a new depositor evicts the
   stalest deposit of a wallet with no bound bond whose last payment is at least 7 days old; with none, a depositor that
   pays the whole `bondAmount` in one payment evicts the smallest deposit below it, whatever its age (so 64 young part
   deposits cannot keep a bond out); else `limit` (SPEC-AMEND, Task 3, Decision 7); the evicted amount is **emitted to that wallet** in the same
   call. `withdrawBondDeposit()` emits an unbound deposit back to its wallet.
2. **Bind in Bonds.** `bindBond(nodeWallet, evmWallet, evmSigner, csReturn, nonce, walletSig, signerSig)` (A: the
   signatures authenticate it, so anyone may relay it; H1): the
   same `Bind` signatures as `applyRelayer` (`creditsContract = REGISTRY_KEY`), both mandatory; `nonce`
   greater than any `Bind` nonce Bonds accepted for this node wallet; `evmSigner` never bound before
   (M1); a deposit of exactly `bondAmount`, which becomes `bondCs`. `bindUpdate(nodeWallet, evmSigner,
   csReturn, nonce, walletSig, signerSig)` (A: the signatures authenticate it, so the node wallet is named,
   not taken from the caller) applies a later `Bind` of the bound `evmWallet`: a new `csReturn`
   (`setRelayerReturn`) and/or a new key (`rotateSigner`; the old key stays provable while the bond is held).
   `signerSig` may be `""` only for a change of `csReturn` alone on the bound current key, since Registry's
   `setRelayerReturn` carries `walletSig` alone; a new key needs both signatures. At most 16 keys **per bond record** (the current life of the node wallet), counted exactly as Registry
   counts them per relayer record: a record compacted in Registry (cancelled, rejected, exited) and the bond
   record compacted in Bonds both start a new count, and every check `bindUpdate` makes is one Registry made
   first, so a `Bind` that Registry accepted is always bindable while `signerKeys` has room (P1). **Bonds never takes a key, a
   Polygon wallet or a `csReturn` from a certificate**: otherwise `T` colluders could bind their own key
   to an honest node wallet and get it slashed with a false claim, or redirect its bond.
   **Every key in a set is bound here first (H1, N5).** Registry keeps the `Bind` signatures of **every**
   key a record has had (`getBind(id, keyIndex)`, ≤ 16 per record), so any relayer can relay each of them to
   Bonds. Bonds binds the key of any valid `Bind` it has not seen, **in any order** (a key is never
   reused, M1, so an old `Bind` cannot rebind anything); it changes `csReturn` only from a `Bind` with a
   nonce greater than the last it applied for `csReturn`. Relayers relay every `Bind` they see in Registry
   and sign a `SignerSet` only when each member's key in it is bound in Bonds to that node wallet **or is
   already replaced by that member's key in a later set Registry recorded** (then it is current on the vault
   only between two back-to-back submissions). Bonds lists in `getState` `unboundKeys` the members of its
   copy whose current key it has not bound; the watchdog raises a critical alarm, and pauses the vault and Token only when
   they are `T` or more (revision 9.12: otherwise one member could buy a pause with its bond). **`slashUnbound(nodeWallet)`** (A;
   refused `limit` while `signerKeys` is full, since then nothing could be bound, P1):
   if a member of Bonds' copy still has a current key not bound to it in Bonds 7 days after Bonds
   applied the set that made it current, its bond is slashed as by a proof (the caller is the prover). This
   happens only when the key is bound to another node wallet, which only the key's holder can arrange;
   otherwise any relayer binds it within the 7 days. So no single relayer can stall the set chain or keep an
   unslashable key (N5, [§3.3](#33-what-is-not-protected) item 30). **Honest software calls it only for the member's own act**
   (revision 9.12): when Registry holds a `Bind` of that node wallet for that key, which Registry takes only from the node
   wallet itself. Without one the key was put into the set by others, a majority framing the member: no call is made and
   the critical alarm `framed-member` is raised. Operators send every `Bind` to both
   contracts, `bindUpdate` first (L6: a `csReturn` changed in Registry only is the operator's own fault, and
   any relayer may still relay it).
3. **Lock** (revision 9.7, review C-1: no certificate reaches a bond its owner has not locked).
   - Before the genesis nothing is locked: `withdrawBond` returns a bound bond at any time, since no
     vault exists and nothing can be signed. The genesis requires every set-0 member's bond, bound with its set-0 key,
     and **locks a set-0 member's bond only when that member's set-0 key is among the genesis signatures** that
     Bonds recovered (revision 9.8, review N-1: an owner approves the lock by signing; a genesis can name any bound
     key, since bound keys and wallets are public). A set-0 member that did not sign stays inert, is listed
     `unbonded` (item 6) and locks with `lockBond()` like any other owner ([§5.14](#514-bootstrap-and-genesis) steps
     6 and 10); this also settles N7 without any certificate. The genesis locks **only** the signers' bonds (N9).
   - **Every other bond is inert until its owner locks it**, whether bound before or after the genesis: its owner calls
     `lockBond()` (W), and the relayer software calls it only after checking that Bonds' `getGenesis()` equals the
     published genesis hash ([§5.14](#514-bootstrap-and-genesis) step 10). It compares, again right before it sends, Bonds'
     hash with Registry's, with the one it signed itself and with the published genesis file; a hash that differs or
     cannot be read refuses the call. The same check stands before every payment to Bonds, which passes only while
     Bonds has no genesis or the right one (revision 9.12). An **inert** bond is not locked by
     membership in any copy; a `FalseClaim` or `slashUnbound` naming one of its keys is refused (`state`, not
     recorded, so a real one applies once the bond is locked); a `RelayerStatus` updates only its `statusSeq`; it needs
     no `BondClear`; and its owner withdraws it at any time. So a hijacked genesis, whose copy is the stranger's,
     reaches only the bonds of the keys that signed it, the stranger's own, even when its set 0 names a founder's
     key: no founder or applicant bond can be locked, slashed or paid out
     before the real genesis (H6). The `B` condition requires a locked bond ([§5.9.1](#591-attest); in `Bootstrap`, before
     any bond can be locked, a bound one, [§5.14](#514-bootstrap-and-genesis) step 3, review L-d), and a member of
     Bonds' copy whose bond is not locked is listed `unbonded` (item 6).
   - A locked bond of a node wallet never in Bonds' copy (an applicant's) is released 7 days after a `RelayerStatus`
     `Cancelled` or `Rejected` arrives for its node wallet (a `Rejected` bond not withdrawn is emitted to
     `csReturn` by the lazy update 30 days after: SPEC-AMEND Task 18), or after 180 days
     in which it was never a member of Bonds' copy (a safety valve if Registry's statuses stop
     arriving; longer than any application, 14 days of vote plus 90 days of retries).
   - A locked bond stays locked while its node wallet is a member of Bonds' copy, and then follows item 4.
4. **Release after leaving** (C1, C2, H7; `BondClear` since revision 9.6). `withdrawBond()` (W) **emits** `bondCs` to
   `csReturn` in the same call (a `csReturn` that is a contract makes the call fail and the bond stays;
   the operator changes it with `bindUpdate`) and compacts the record, when:
   - the node wallet is leaving: `leaveBond(nodeWallet, nonce, walletSig)` (A: anyone may relay it) verified the relayer's `Leave` signature
     (the same message Registry checks, nonce greater than the highest nonce Bonds has seen for this node
     wallet, M5, P5), or a
     `RelayerStatus` `Exiting`, `Rejected` or `Cancelled` arrived, or a `RelayerStatus` `Slashed` arrived
     for a node wallet Bonds never slashed (treated as `Exiting`, H5); a relayer that is only `Inactive`
     keeps its bond, so it can never return to the set unbonded;
   - the node wallet left Bonds' copy at nonce `exitNonce`, at `exitAt`, and `now ≥ exitAt + 30 days`;
   - the vault view shows `signerNonce ≥ exitNonce`, and 30 days have passed since the view that first
     showed it (`removedFromVaultAt`); a node wallet never in any copy has the time rule alone;
   - for a locked bond of a node wallet that was ever a member of Bonds' copy, a **`BondClear(nodeWallet, exitNonce,
     at)`** has applied: certified at `ceil(2N/3)`, for this node wallet's last exit (`exitNonce` equal to the bond's,
     so a clear from an earlier membership never releases a later bond), with `max(exitAt, removedFromVaultAt) + 30
     days ≤ at ≤ now`, the vault view showing `signerNonce ≥ exitNonce`, and the bond not slashed (refused `state` at
     arrival otherwise; `at` is canonical, [§5.4](#54-certificates)). An inert bond needs none.
     The relayers' conditions for signing it are in [§5.4](#54-certificates). It replaces Custody's pause of
     revisions 9 to 9.5 for the one thing that pause protected: a bond must not leave before its `FalseClaim`
     arrives ([§3.3](#33-what-is-not-protected) item 32). Unbound deposits, bonds of applicants that never became
     members, the excess of `releaseExcessBond` and the final end-of-life release need no `BondClear`;
   - not slashed; while blocked, the end-of-life rule ([§5.6.5](#565-end-of-life)): for a member at the block,
     an applied `bondRelease`.
5. **Amount (D20, D21).** `bondAmount` comes only from a `Decision` of kind `bond` (two thirds, at once; ≥
   `MIN_BOND` = 50,000 CS in code; a `param` of key `bondAmount` is refused `state`, since it would bypass the
   two thirds) and applies to later `bindBond` calls; existing bonds keep what they paid. Every decrease sets
   `excessReleaseAt = arrival + 30 days` for every unslashed bond above the new amount, also for one whose earlier wait
   is over (a second decrease never releases at once);
   `releaseExcessBond(nodeWallet)` (A) then emits the excess to `csReturn` from `excessReleaseAt`, void if
   slashed before; while blocked it follows the end-of-life rule.
6. **Unbonded members.** A member of Bonds' copy without a bound and locked bond (possible only if `T` relayers
   attested its bond condition falsely, or for a founder whose set-0 key did not sign the genesis until it calls
   `lockBond()`, revision 9.8) is listed by `getState` `unbonded`; the watchdog pauses the vault and
   Token on it. So is a slashed member until its removal arrives, with the exception of [§7.5](#75-watchdog-every-cycle).

CS leave Bonds only by emitted transfers in the call that releases them (as revision 8 §5.6: one
transfer per call, rounded down to 6 decimals and to at most 10⁸ CS, checked after the `double`
conversion, L1; no memo; the caller pays the fee through its `max_fee`, M8). Bonds has no claim table.
CS cannot move to another contract, so the slash reserve stays in Bonds ([§5.1](#51-the-ten-contracts)).

**As built (revision 9.9; Tasks 12, 13, 14, 22).** `bindBond` is the node wallet's own call (`state` otherwise: its
deposit is its consent); a third party's `bindUpdate` may only **record** a new key (both signatures, whatever `csReturn`
the Bind carries) and never takes the `csReturn`; the keys of a listed bond are kept, with no lazy emission. A
`slashUnbound` frame by a colluding `T` that lists an honest wallet with a colluder key is an accepted cost (the appeal
returns the slash unless two thirds uphold it). **Bond-table eviction** (owner, 2026-12-13): on a full table `bindBond`
evicts the oldest idle bond, (i) never locked and never listed, at least 7 days old, or (ii) locked, never listed, never
slashed, once its owner could withdraw (7 days after Rejected or Cancelled, 180 days after the lock), its CS going to the
node wallet that deposited; members, past members and slashed bonds are never evicted. **Keys of a withdrawn or evicted bond**
(revision 9.10, review I-1): a bond that was never listed in an applied copy and never slashed frees the keys of its life
whenever its record goes (withdrawn, evicted), **locked or not** (a locked life keeps its wallet record: the nonce floor in it, M5,
guards against a replayed `Leave`); before, one free `lockBond`
call made them permanent, and 128 such lives (all CS returned) filled the 2,048-key table for good. The argument of `free` holds
unchanged: no key of such a life was ever in an applied copy, so no certificate counted it and no real `FalseClaim` can name it. Keys of
a listed or slashed life stay (M1). Revision 9.11: a wallet record whose last key goes with a never-locked life of a never-slashed
wallet is removed if its `statusSeq` says no more than `statusFloor`, else its nonce floor and lives are cleared, so it holds a
status alone (else one refundable bond recycled through fresh wallets would fill the table with rows never evicted). **Full wallet table** (revision 9.11): Bonds keeps a row (`statusSeq`, nonce floor, lives,
slashed) for every node wallet whose `RelayerStatus` arrives, so on a full table a new row evicts the one with the lowest
`statusSeq` among those that hold nothing else (a wallet that never bound), else `limit`. The highest evicted `statusSeq` is
kept (`statusFloor`): a wallet with no row answers it and a new row starts at it, so an old status never applies again (N7);
one at or below it is counted and not applied. **What it can cost:** only status-only rows are evicted, lowest `statusSeq` first,
so the floor stays about as many statuses behind the newest one as there are status-only rows (nearly the whole table; the
distance **shrinks as locked rows fill the table**). A wallet with a bond has a row from `bindBond` on, which starts at the floor,
so a status at or below it that is still to be delivered is missed also by a bonded wallet: it must be that late. A missed
`Exiting`, `Rejected` or `Cancelled` does not lose the bond (ways out corrected in revision 9.12): the leaver uses `leaveBond` with its Polygon wallet's
signature; a newer status helps only if it is itself a leaving one; the 180-day valve is only for a bond that was never a member's. (A row started at
0 would instead let anyone replay an old `Cancelled` or `Exiting` against a new bond.) A `reserve` `cancel` at two thirds
keyed by `proposalId` drops the unpaid entries of a list; the final release applies to every held locked never-slashed
bond still in the copy. Founders must bind within 7 days of the genesis (relayer rule). Custody's
`creditsConfirmations` waits 7 days when lowered and applies at once when raised, and Custody's worst state is bounded at
320,000 B (the 250 KB plan target is not a platform limit); `WITHDRAWAL_BUCKET` is 256.

#### 5.6.4 Slashing by proof and slash reserve

**Proof, in Custody.** `proveFalseSignature(id, kind, to, amount, creditsTo, fallback, sigHex, merklePath)` (A) as
built (revision 8 §8.8 with the D24 folds), open in every state once linked (C1), with no certificate:

1. The `Claim` is hashed in the vault's domain (kind 0 or 1); the recovered signer must be a key of Custody's
   `signerHistory` (a member of its copy at some time since set 0) with no false claim recorded yet (`done`); the
   caller, the prover, is not that key's node wallet (`proof`). Custody needs no bond or key table: Bonds maps the
   signer to its node wallet with its own `signerKeys`.
2. False when: `id ≥ nextWithdrawalId + 64`; or the record is kept, its hash differs and `now −
   record.time ≥ proofDepth × 2,000 ms` (`proofDepth = max(100, 10 × creditsConfirmations)` blocks: **200 s**
   at the initial value; revision 8's "2,000 s" was a typo, SPEC-AMEND Task 11), with an empty
   `merklePath`; or the id is compacted and `merklePath` (`0x` + `trueLeaf(32) ‖ 8 siblings` against the
   bucket root while its fold is open, or `‖ 10 more siblings` against the fold root) proves a different
   leaf. Relayers sign a `Claim` only from a Custody record at least `creditsConfirmations` deep, so an
   honest signature is never provable.
3. **Record, at once:** false claim `falseId` = (`signer`, `withdrawalId` = `id`, `claimHash` = `hashStruct(Claim)`
   of the signed data, `prover`, `provedAt` = now), public, added to the `falseClaims` channel (source end). The
   signer's history entry is marked, so each key has at most one false claim and the records are bounded by the
   history. Custody keeps the last 256 records in full; relayers archive every record at first sight and certify an
   evicted one from the archive checked by replay ([§7.10](#710-certificates-and-relays); revision 9.7, review M-2),
   so a burst of proofs inside the signing depth cannot make a record unsignable. `signerHistory` cannot fill:
   Registry registers at most 2,048 keys in the bridge's life (M1), and Custody applies every set whatever its
   history holds (review L-6).

**Slash, in Bonds.** `relay` of `FalseClaim` (majority, `falseId` once; since revision 9.8, review N-3, the ids
received are a **done-set of 2,048 bits**, one per possible `falseId`, 256 B, with no watermark or window: Custody
records at most one false claim per key of its `signerHistory` (≤ 2,048 keys, M1), so every real id is below 2,048,
and a `falseId ≥ 2,048` is refused `cap`. A refused id, never recorded, holds back no other id, so padding proofs with
keys of released bonds cannot stop later slashes):
- If the signer is in Bonds' `signerKeys` and its node wallet's bond is **locked** and held (bound, not released, not
  slashed), Bonds **slashes at once**: `bondCs` to the reserve, 10 % earmarked for the prover unless the prover is that
  node wallet or its `csReturn` (then the whole bond stays in the reserve: a self-proof must not stop the slash, and
  Custody can check only the node wallet); every key of the node wallet stops counting in Bonds (M7); Bonds records
  slash `s` with its `falseId`.
- If the signer is not in `signerKeys`, or its bond is inert (§5.6.3 item 3), the certificate is **refused `state`
  and not recorded** (revision 9.7, review M-1): it applies when relayed again after the key's `Bind` has reached
  Bonds or the owner has locked the bond. Relayers relay any missing `Bind` before they submit a `FalseClaim`.
- If the bond was already released or slashed, the certificate is counted and answers `received`; the public record
  in Custody stays as evidence for the reserve vote.

`slashUnbound` ([§5.6.3](#563-bonds) item 2) slashes the same way with the caller as prover. Relayers carry `Slashed`
from Bonds to Registry (removal from the active set and the next signer set) and to Gov (reserve record) at a
majority. Until the vault applies a set without the key, it still lists it, as today.

**Appeal and automatic return, in Bonds** (revision 9.7, review H-1, owner decision 2026-12-12 option (b)).
`appeal(slashId, evidenceHash)` (the slashed node wallet itself, every state) records an appeal within 30 days of
`slashedAt` (D4; Bonds holds the slash, so the clock needs no certificate, M4). From then the slash is **under appeal**:
no reserve payout may spend it (below), and its prover share is not paid. If a `reserve` decision of kind **`uphold`**
for that slash (key the `slashId`, since revision 9.8, review L-b: a node wallet can be slashed again in a later bond
life; two thirds, applied at once: it only keeps CS where they are) arrives
before `appealAt + 60 days`, the slash stays in the reserve as an ordinary slash. Otherwise, from `appealAt + 60 days`,
`returnSlash(slashId)` (A) emits what is left of that slash, prover share included, to the slashed node wallet's
`csReturn` (one emission per call; a `csReturn` that is a contract fails the call, and the operator changes it with
`bindUpdate`). Relayers vote and sign `uphold` only when the false-claim record the slash came from is in Custody, or,
once Custody has evicted it, in their archive checked by replay ([§7.10](#710-certificates-and-relays); revision 9.8,
review N-2), with the same fields (or the slash came from `slashUnbound` and its conditions held).

**Reserve use (D4), in Bonds.** Only by a `Decision` of kind `reserve` at `ceil(2N/3)`, applied 7 days after arrival
(`uphold` at once), key the slashed node wallet or `pool` (`uphold`: the `slashId`, revision 9.8): `return` (what is left of that slash, less any unpaid prover
share, to the slashed node wallet's `csReturn`), `prover` (that slash's 10 %, to its prover; not while under appeal),
`reimburse` (the list bound to the proposal by hash, ≤ 16 entries, each ≥ 0.001 CS). `payReserve(proposalId, index)`
(A) emits one entry per call; entries can be paid in any order. **Payout rules** (revision 9.7, review M-6), checked
at application and again **at payment time**, so that confiscated CS can never exceed the reserve:
- the **free reserve** is `slashReserveCs` less the unpaid prover shares less what is left of every slash under appeal
  and not upheld;
- every payout, of any kind, is capped at the free reserve at payment time (a `return` pays the slash's own leftover,
  which is not counted as free while it is its own);
- a `reimburse` (keyed or `pool`) lowers the leftovers of the slashes it spends, oldest slash first, never below a
  slash's unpaid prover share and never touching a slash under appeal;
- `return` pays `min(leftover, the cap)`; a slash whose leftover is 0 pays nothing;
- a `reimburse` entry is paid **in full or not at all** (revision 9.10, review I-3): `payReserve` of an entry the free reserve no longer
  covers throws `state` and leaves the entry unpaid, instead of paying part (even 0) and marking it paid, which voided the approved
  payout. A list that can never be paid is dropped by a two-thirds `cancel` (its CS stay in the reserve).

**The two-thirds N in Bonds** (revision 9.10, final review C-2; closes the delayed two-thirds attack of revision 9.9 §14.2 item 1). For
`bond` and `reserve` (kind 12: `uphold`, `cancel`, `return`, `prover`, `reimburse`) Bonds requires `ceil(2N'/3)` signatures of members of its
copy, where **`N' = N + atStake`**: `N` the members of the copy and `atStake` the number of bond records Bonds itself holds that are locked,
belong to a node wallet that was a member and is not one now, and are either **slashed and still contestable** (inside the 30 days of the appeal
window, or appealed and not upheld: a slash nobody appealed, or an upheld one, stops counting, and `returnSlash` settles an appealed one 60 days
after the appeal) or **held and not yet cleared** for the current exit (`clearedExit ≠ exitNonce`; a released or withdrawn bond has no
record). Nothing certified or back-datable is used: only Bonds' own records, at most 64. The signatures still come from current members, so
`N'` may exceed what the coalition holds. Why: a coalition that certifies a fabricated `FalseClaim` (a majority) shrinks the copy by the
victim's removal and would then reach two thirds of the smaller N; the victim of a slash now counts until the slash is settled, so a slash
can be upheld only by two thirds of the set *including the slashed node* (N = 7: 5 of the remaining 6), so the shrinking of the copy by the
slash itself gives nothing, however long the coalition waits. **Residual (final re-review, New Breakage 1; corrected in revision 9.12)**: a **majority** `c` can still take honest bonds, `a <= floor(c/2)` at once and then those cleared but not yet withdrawn: at N = 7, c = 4 up to three bonds, 300,000 CS ([§3.3](#33-what-is-not-protected) item 38, accepted). **No deadlock**: every way `atStake` falls avoids the bar: `BondClear` needs two thirds of the plain N, `returnSlash` and the end of
the appeal window need time only. So even when `atStake` is large enough that `ceil(2N'/3)` exceeds N (no bond or reserve decision can pass),
the count drains by itself; the bar is deliberately not capped at N (that would reopen C-2 once the colluders are all of N). Liveness of
bond and reserve decisions depends on `BondClear`s being delivered. Consequences: an honest leaver raises the reserve bar by one until its `BondClear` applies (about 30 days), never the `BondClear`
bar itself (plain N, so mass exits cannot deadlock); if the bar is unreachable the reserve is frozen and appealed slashes return after 60
days, the safe direction (the accepted cost of option (b), item 38). **Gov's 90-day rule** (§5.9.3) is kept as Gov's own bookkeeping for
what it lets pass. For safety it binds nothing, since Bonds checks the certificate itself. **For liveness it does** (revision 9.12): after
4 of 10 relayers leave, Gov's N stays 10 for 90 days and its two thirds, 7, are more than the 6 left, so no `bond` or `reserve` proposal
passes in that time, although Bonds stops counting a leaver at its `BondClear` (about 30 days); a decision already executed, but refused by Bonds'
raised bar, expires 14 days after its execution and must be proposed again. A decision that Gov passes at its N but Bonds' N' refuses is not applied (Bonds is the source of truth for what a reserve decision can do).

**Per-slash bookkeeping, in Gov** ([§5.9.3](#593-gov)). The automatic pay-prover proposal and the pooling of old
slashes are Gov's bookkeeping, checked when Gov passes a `reserve` proposal; Bonds holds the CS, the appeals and the
totals, and re-checks the amounts and recipients above.

#### 5.6.5 End of life

**The rules** (as built in Task 17, SPEC-AMEND §8.10; unchanged in revision 9.5). The end of life binds the node
wallets that were members of Bonds' copy at `blockedAt` = the `executedAt` carried by the `block` decision, the
same in every target (L4). The 1 % base is the larger of the `userUsdc` of the view held at the block and of the
first `withdrawOnly` view accepted after it. The end of life is reached at `blockedAt + 365 days` when the latest
`userUsdc` is below 1 % of that base, and at `blockedAt + 730 days` in any case. **Final release**: the end of life
and either `now ≥ blockedAt + 730 days` or a `userUsdc` of 0 in a view accepted after the block. A bound bond of
such a node wallet leaves only at the final release, or earlier for a member the set could lose (a later set
without it, the vault view showing it applied, `removedFromVaultAt + 30 days`) once the end of life is reached.
At the final release every bound bond is released by time alone, without any status from Registry: the last two
members, whom no set can drop, leave this way (residual risk of [§3.3](#33-what-is-not-protected) item 22).

**Who decides (Q2 option B, revision 9.5).** Bonds no longer decides by itself when these rules hold: Gov does,
by a `Decision` of kind `bondRelease` at a majority ([§5.4](#54-certificates), [§5.9.3](#593-gov)), which Bonds
applies 7 days after arrival. Bonds keeps the **hard checks** it can make from its own state (block, copy, vault
view, bond record), refuses (`state`) a certificate that fails them at arrival, and skips at application one that
fails them then:

- **key = a node wallet** (early release): blocked; `now ≥ blockedAt + 365 days`; the node wallet is not in
  Bonds' copy, the vault view shows `signerNonce ≥ exitNonce`, and `now ≥ removedFromVaultAt + 30 days`; its bond
  is bound and not slashed. The 1 % condition is the voters' check only (Bonds keeps no 1 % base).
- **key = `final`**: blocked; and either `now ≥ blockedAt + 730 days`, or Bonds' held vault view, of an hour
  after `blockedAt`, shows `userUsdc` = 0. Every bound, unslashed bond becomes releasable, by time alone, the last
  members included.

An applied `bondRelease` only lifts the end-of-life hold. `withdrawBond`, `releaseExcessBond` and the lazy release
then pay as before, under the other rules of [§5.6.3](#563-bonds) (not slashed, one emission per call; an early
release also needs the node wallet's `BondClear`, the final release does not). A bond slashed after the decision arrived is never released by it. Bonds of node wallets that were not
members at `blockedAt` keep the rules of [§5.6.3](#563-bonds) items 3 and 4.

### 5.7 Exchange

Since revision 9.6 Exchange receives no `Decision` (it has no `Decisions` module and no `decisions.exchange` channel),
takes its daily band by certificate (`BandDay`), keeps no debit roots and answers its getters in `|` text
([§5.2](#52-rules-common-to-the-ten-contracts)). Everything one fill must move atomically stays here.

#### 5.7.1 State

| Field | Content | Bound |
|---|---|---|
| constants | `EVM_CHAIN_ID`, `REGISTRY_KEY`, `SET0_HASH`, `USDC_TOKEN`; the hard caps `MAX_CREDIT`, `SLICE_MAX`, `CONVERSION_MAX_HARD`, `BAND_DOWN_MAX`, `BAND_UP_MAX` | fixed |
| `state`, `genesis`, `copy`, `snapshot` | as in Token; no parameters, no pending decisions | — |
| `asks` | as built (Tasks 12–13): packed records, open asks, 20 per wallet | 1,000 open asks; 1,100 records |
| `band`, `days` | the held band (`day`, `ref`, `floor`, `ceil` of the last applied `BandDay`; at the genesis the conservative price as `ref`); the accumulator of fills with taker ≠ maker (Σ CS, Σ csUSDC, count at the four size thresholds of [§5.7.3](#573-asks-and-band)) of today, yesterday and the day before (revision 9.8, review L-a: a `BandDay` for yesterday reads the day before it); `lastPrice`, `vwap7` for display | 3 days |
| `credits` | applied `ExchangeCredit` ids; kind-0 and kind-1 volume of the last 24 hourly buckets (H2) | watermark, window 256 |
| `hashes` (revision 9.22) | the `recordHash` of each of the last applied credits, at slot `creditId mod 256` ([§7.11](#711-channel-checksums)) | 256 × 32 B |
| `debits` | debit records to Token: id, `creditId`, kind, wallet, amount, time; `nextDebitId` | the last 512 in full; **no roots** (revision 9.6); never lost (C1: archives and replay, [§3.3](#33-what-is-not-protected) item 37) |
| `rewards` | CS bought by the buyback per epoch (`pot`), what each `Payout` part paid, closed epochs | 4 open epochs |
| `csClaimable`, `csDust` | CS owed to wallets (bought CS, conversions, rewards, cancelled asks), delivered to the wallet itself (no return addresses in Exchange: they cost ≈ 2 KB) | 1,024 claims |

#### 5.7.2 Credits in, debits out

Exchange holds no csUSDC balance of any user: every csUSDC it receives is a credit with an instruction,
executed in the call that applies the credit, and every csUSDC it pays is a debit record.

- **Kind 0, buy** (`toExchange`): take asks from the lowest price, oldest first, inside the daily band
  and not above `price` if set, spending at most `amount` (the swap fee was already paid in Token, P2), at
  most 50 fills
  (revision 8 §5.9 matching, closed-form fill sizes); the CS to `csClaimable[wallet]`.
- **Kind 1, conversion** (mint order): the same with `price` = the depositor's `maxCsPrice` (D1), and **no swap
  fee** in Exchange: since revision 9.6 Mint charges it on the budget into the `MintOrder` fee (R2 as amended).
- **Kind 2, buyback slice**: the same with no price limit and **no swap fee**, at most 25 fills; the CS go
  to the current epoch's reward pot.
- In every kind: every debit names the credit it settles (`creditId`, P3); each ask maker's proceeds are one
  debit of kind 1 per maker per call; the unspent rest of the amount one debit of kind 0 to the wallet (to the
  fund, kind 2, for a slice). **Swap fee by kind** (R2, revision 9.6): kind 0 paid it in Token at `toExchange`
  ([§5.5.2](#552-ledger-holders-and-the-exchange-account)), kind 1 paid it in Mint on the budget, and neither pays
  anything here; kind 2 pays none; debits of kind 2 remain in the format for the fund but Exchange records none from
  revision 9.6. A credit for a wallet that cannot get a claim slot buys nothing: the whole amount goes back (Exchange
  no longer knows the block: Token sends no buy or conversion while blocked). Applying a credit never fails for the
  book's sake.
- The new-claim rule of Task 15 applies: a new claim entry from a buy needs at least 1 CS, otherwise the
  buy is skipped and the amount goes back (conversions and slices are exempt).
- **Caps on credits** (H2; Exchange cannot check Token, so it bounds what one certificate can spend): kind 1
  ≤ `CONVERSION_MAX_HARD` = 100 csUSDC (the hard cap of `conversionMax`, revision 9.6, [§3.3](#33-what-is-not-protected) item 36); kind 2 ≤ `SLICE_MAX` = 1,000 csUSDC (code); kind 0 ≤ the `dailyCap` carried in Token's
  `toExchange` rule, read here as the hard cap `MAX_CREDIT` = 200,000 csUSDC (the vault's maximum daily cap);
  the kind-0 and kind-1 volume **applied** (spent on asks, not the amounts refused) in any rolling 24 hours ≤
  `MAX_CREDIT`; a buy (kind 0) spends only while that volume is below `BUY_WINDOW` = 150,000 csUSDC (three quarters), so the
  last 50,000 of every 24 hours are for conversions alone ([§3.3](#33-what-is-not-protected) item 41). A credit that would exceed the window spends up to the window's room and returns the rest; a
  credit above a per-credit cap is **applied as a credit that buys nothing** (P5): its whole amount goes back as a debit (N1: a cap never holds a
  deposit's conversion or a user's csUSDC). A false credit therefore buys at
  most `MAX_CREDIT` of asks per 24 hours ([§3.3](#33-what-is-not-protected) item 17).
- **Debit records** (C1, N2): kept in full for the last 512, with no bucket or fold roots since revision 9.6;
  never refused, never lost (relayers archive every record at first sight and re-derive an evicted one by
  re-executing Exchange's deployed byte code, [§7.10](#710-certificates-and-relays)); no throttle (each credit
  produces at most 52 debits). The leaf of a debit (R3) is `keccak256(pad32(debitId) ‖ pad32(creditId) ‖ pad32(kind) ‖ wallet32 ‖ pad32(units))`
  (`pad32`: the integer as a 32-byte big-endian word; `wallet32`: the debit's wallet as its 32 raw key bytes; `units`:
  the amount in 10⁻⁶ csUSDC), the record as created. It is the `recordHash` of the `debits` channel
  ([§7.11](#711-channel-checksums)) and the archive's check of a replayed record.
- **Conservation** (L7): the debits recorded while applying a credit sum exactly to its amount.
- Relayers certify debit records in ranges (`ExchangeDebits`, ≤ 64 ids) to Token, which pays them
  ([§5.5.2](#552-ledger-holders-and-the-exchange-account)). Users therefore trade from their Token balance;
  each buy takes one relay in and one relay back for the rest, seconds to a minute.

**As built (revision 9.9; Tasks 10, 11).** The unspent **rest of a buyback slice** is returned to the fund as a **debit of
kind 2** against the slice's own credit (it was a contradiction between §5.7.2 and §5.4), a slice is capped at
`SLICE_MAX`, and the buyback epoch is the **clock hour** (H2). A **forced closure** of an epoch (no claim slot for about 4
weeks) drops its pending payout entries into the current pot, accepted.
`getCreditWindow` answers at the hour of the contract's last recorded call (revision 9.30): no block time is read, so
hours that passed since then are not rolled out, the applied volume answered is the real one or more and the room the
real one or less. The lowest-priced ask is first and the order book holds 1,000 asks (asks only); `getAsks(count)` reads
the first of them and `getAsksFrom(from, count)` any page of the same order, at most 100 a call.

**Applied record hashes (revision 9.22).** Every applied credit (one that buys nothing included), by `relay` or
`relayMany`, keeps its `recordHash` of the `credits` channel, `hashStruct(ExchangeCredit)`, at slot `creditId mod 256`
([§7.11](#711-channel-checksums)).

#### 5.7.3 Asks and band

`payable` `ask|<price>` (≥ 10 CS; `Normal`; also while blocked since revision 9.6, [§3.3](#33-what-is-not-protected) item 36) places an ask; `cancelAsk(id)` (owner, every state)
**emits its CS to the caller at once** (revision 9.10, review I-2; below 0.001 CS, or the part that cannot be emitted, to the CS dust),
never through a claim, so a full claim table cannot keep a maker from cancelling. Rules as built in Tasks 12–13:

- **Limits**: 1,000 open asks, 1,100 records, 20 per wallet; a new ask strictly better than the worst open
  ask of a full book evicts it (its CS to its owner's claim if a slot is free, else the new ask is
  refused); prices tick 10⁻⁶, > 0, ≤ 10⁶.
- **Small CS returns** (Task 15): an eviction that would open a claim below 1 CS for a wallet
  without one emits the CS directly when at least 0.001 CS can be emitted, else to the CS dust; a cancel always does (above).
- **Claim slots for payouts** (revision 9.10, review I-2): a buy or a conversion opens a claim for a new wallet only while the table holds
  fewer than 768 claims, or when a claim gives way; the last 256 slots are taken only by reward payouts and by asks
  returned by an eviction. From 768 claims up, every new claim (of a buy, a conversion or a payout) first sends to the CS dust the smallest
  claim below 0.001 CS, else the claim untouched longest if that is 180 days or more, and takes its place. Claims no one can deliver
  (a contract address as `creditsTo`) therefore never shut rewards out, and shut new buyers out for at most 180 days: at most 768
  of them, and each is evicted after 180 days untouched, when the next new wallet comes.
- **Band** (D11, D17; SPEC-AMEND Task 13; by certificate since revision 9.6): every ask price within the held
  `[floor, ceil]`. Matching starts at the first ask ≥ the floor and stops at the ceiling; asks outside a new band
  stay parked. The band opens at `conservativePrice` from the genesis (`ref` = that price, `floor` and `ceil` by the
  formulas below with the initial `bandDown` 5 % and `bandUp` 20 %, constants in code).
  - **Accumulator.** Exchange receives no parameter, so it does not know the governed `bandMinTrade`. For today,
    yesterday and the day before (three days since revision 9.8, review L-a, so that `day − 1` of a `BandDay` for
    yesterday is still on chain) it keeps, for each of the four thresholds 10, 100, 1,000 and 10,000 csUSDC, the Σ CS, the Σ csUSDC
    and the count of the fills of at least that size whose taker and maker differ (the taker of a credit is its
    wallet, of a slice the zero wallet), and per threshold the last day that had a qualifying fill
    (`lastQualifying`, revision 9.7): about 330 B of state. Since revision 9.6 `bandMinTrade` takes one of these
    four values ([§11](#11-parameters)), and relayers read the matching sums with `getBandDay(day)`.
  - **When they sign** (revision 9.12). The oldest day Exchange still takes comes first: today's `BandDay` is
    signed only once Exchange holds yesterday's at depth. So a day's trades move the band the next day, and every signer
    starts from the same held band. A relayer without the genesis file signs none, since it cannot
    tell the genesis day.
  - **What the relayers compute** ([§5.4](#54-certificates); a pure function of on-chain values since revision 9.7,
    review M-7). For `day` (today or yesterday, after the held band's day `h`), with `T0` = 00:00 UTC of `day`:
    - **parameters**: Gov's band parameters as executed by `T0`, a risk-raising change (a larger `bandDown` or
      `bandUp`, a smaller `bandMinTrade` or `bandIdleDays`) only if executed by `T0 − 7 days`; **neutral** if Gov's
      block flag was set by `T0`;
    - **inputs**: Exchange's held `ref`; its sums of `day − 1` at the threshold equal to `bandMinTrade`
      (`getBandDay(day − 1)`); its last qualifying day at that threshold (`lastQualifying`, kept by Exchange per
      threshold), taken as **no earlier than the day of the genesis** (revision 9.12: Exchange shows none before the first
      trade, and the reference would decay from the first day instead of after `bandIdleDays`);
    - **`ref`**: if neutral, the held `ref`; else if `day − 1` has qualifying fills, their VWAP
      `floor6(Σ csUSDC / Σ CS)`; else, with `decayDays = min(day − h, max(0, (day − 1) − lastQualifying − bandIdleDays
      + 1))`, `max(0.000001, floor6(held.ref × (1 − bandDown)^decayDays))` (each factor applied and floored day by
      day); `ref` never above the price maximum of 10⁶;
    - `floor = ceil6(ref × (1 − bandDown))`, `ceil = max(floor6(ref × (1 + bandUp)), ref + 0.000001)`.

    The conservative price enters the band only at the genesis; after it a `price` decision moves nothing on Credits
    (ruled in revision 9.7). A long pause of Token (no credits) counts as idle days, and the reference may decay
    meanwhile (accepted: asks can still be placed and cancelled). Each relayer archives every day's accumulator.
  - **What Exchange checks** on `relay` of `BandDay(day, ref, floor, ceil)` (majority; `cap` otherwise): `day`
    newer than the held band's and today or yesterday (`time`); with `d` = `day` − the held day (≥ 1),
    `ref ≥ max(0.000001, held.ref × (1 − BAND_DOWN_MAX)^d)` and `ref ≤ min(10⁶, held.ref × (1 + BAND_UP_MAX)^d)`,
    rounded to the tick (the ratchet compounds over `d`, review L-5); `ceil6(ref × (1 − BAND_DOWN_MAX)) ≤ floor ≤ ref` and `ref + 0.000001 ≤ ceil ≤ floor6(ref × (1 +
    BAND_UP_MAX))`; every price on the 10⁻⁶ tick. `BAND_DOWN_MAX` = 20 % and `BAND_UP_MAX` = 100 % are the hard caps
    of `bandDown` and `bandUp` ([§11](#11-parameters)). A missing day keeps the held band.
  - `lastPrice` and `vwap7` are display values only.
  - **`getMarket()`** (`ref|floor|ceil|day|lastPrice|vwap7`) reads no block time (revision 9.30), so it is a free
    getter on a real node. `vwap7` is that of the 7 days before the day of the contract's last recorded call.
  - **`getBand()`** (revision 9.25) answers `day|ref|floor|ceil` of the held band, in `getMarket`'s units and formats.
    It reads no block time, rolls nothing and changes no state, so it is a free getter on a real node: a wallet shows
    the accepted price range without paying.
    `day` is the UTC day of the last applied `BandDay`, or of the genesis. Exchange has no expiry of its own (a later
    day moves only the accumulators, never `ref`, `floor` or `ceil`), so a caller whose today is later than `day` can
    conclude that `floor` to `ceil` is still the range of a new ask and of the matching, and that no `BandDay` of a
    later day has been applied; it cannot conclude that the range is out of force, nor whether or when a `BandDay`
    will change it (an ask priced near an edge may be refused if one is applied first). Before the genesis it answers
    `-1|0.000000|0.000000|0.000000`, what is held, and no ask is accepted.
- **Bids** (revision 8 `placeBid`, `payable` `sell`, `claimOrder`) are **not in this revision's Exchange**
  (Q1, decided 2026-12-11): with bids Exchange is about 78 KB. A separate bids contract can be added later
  without changing the others except Token's credit kinds.
- `register()`, by anyone and in every state, runs the lazy work ([§5.2](#52-rules-common-to-the-ten-contracts): the
  hourly snapshot, the epoch roll) and nothing else, as Token's. Users make debits without any relayer, and a replay
  of the debits is confirmed only by a snapshot of a later hour: a relayer calls it, at most once an hour, when such
  a replay waits and the hour has no snapshot.
- CS leave through `deliverCs(wallet)` and `claimCs()` as revision 8 §5.6, always to the claim's own wallet,
  with the built full-claim-table rules, plus (N8, P4, R4): a claim is **untouched** while nothing was credited to
  it and no delivery succeeded since its last change; relayers deliver **every** claim of 0.1 CS or more
  untouched for 1 minute and every smaller one untouched for 30 days (revision 9.34), up to 16 per cycle, oldest first,
  and from 128 claims up younger ones below 0.1 CS too, until the table is below 128 (revision 9.21, thresholds of 9.27,
  [§7.6](#76-state-digests)); when the table holds 768 claims or more, a claim untouched for
  **180 days**, which therefore cannot be delivered (its wallet is a contract), goes to the CS dust to make room for a new one; **Exchange's CS dust joins the next
  epoch's reward pot** at each roll (I4 holds throughout: dust and pots are CS liabilities of Exchange); (Task 8b: at most 1,024 claims; a claim of at least 0.001 CS is never
  dropped or displaced; the smallest claim below 0.001 CS may go to the dust to make room; else `limit`
  before any change).

#### 5.7.4 Buyback and rewards

- The slices bought in an epoch (from the genesis `t0`) form that epoch's **pot**.
- Rewards computes each epoch's split ([§5.9.4](#594-rewards)) and relayers certify it as
  `Payout` parts: wallets with their share of the pot in parts per 10⁹. Exchange credits `floor6(pot ×
  ppb / 10⁹)` to each wallet's claim; an entry no claim slot takes stays pending in its part and is
  retried by later relays of the same part (`relay` answers `pending` until the part is paid); rounding
  joins the next pot. A pot whose payout has not started 4 epochs later joins the next pot and its epoch is
  **closed**: a `Payout` for a closed epoch answers `done`, so nothing is paid twice; the credits of an
  epoch's parts never exceed its pot (M10, I28).
- While blocked the slices keep spending the remaining fund, so the last fees reach the relayers as CS
  through the same split (revision 8 §8.10 step 4 paid the remaining fund in csUSDC; with no fee after the
  block and the fund spent by slices, nothing is stranded).

### 5.8 Registry

Registry keeps revision 8's relayer registry, statuses and signer sets, without bonds, digests or pause.

**State.** Relayer records (rev 8 §5.3 without `bondCs`, the slash-reserve fields and the vote data;
≤ 64 records, `Rejected` counted until compacted, ≤ 8 `Applied`), each with its latest `Bind` signatures
and nonce for every key it has had (`getBind(id, keyIndex)`, ≤ 16 × 64 × ≈ 130 B ≈ 133 KB at the bounds,
H1, N5); the global status counter (M6); `signerHistory` (every key ever
registered, M1; 2,048) and per-node-wallet nonce floors; signer sets (the last 64 in full, 256 older as
hashes); admitted versions (≤ 16); per relayer the flag bits with the last `seq` per source, the latest
`ConditionsDay` and `VoteOutcome`; Bootstrap condition values per (day, subject); genesis.

| Method | Caller | Rules |
|---|---|---|
| `applyRelayer(evmWallet, evmSigner, csReturn, signatureUrl, nodeApi, version, walletSig, signerSig)` | W | Both `Bind` signatures mandatory (SPEC-AMEND Task 6) with the node wallet's nonce (0, or its nonce floor); no bond check here (the bond is the `B` condition, attested from Bonds, [§5.9.1](#591-attest)); `evmWallet` bound to no other relayer and not a registered key; `evmSigner` ≠ `evmWallet`, never registered (M1); `https://` URL ≤ 200 characters; `nodeApi` 1–128 printable characters; not blocked. With 64 records taken, the oldest `Rejected` record at least 7 days old is evicted (SPEC-AMEND Task 18), else `limit`. At most 8 records are `Applied`; with 8, in `Normal` only, the new application **displaces** the oldest displaceable one (revision 9.11, I-4), else `limit`: status `Applied`, at least 3 days since its `voteStart`, never listed by an applied `ConditionsDay` (remembered on the record, also for a day older than yesterday) and no passed outcome; oldest = smallest `voteStart`, then id. Every check of the new application, both `Bind` signatures included, passes before anything is displaced; one displacement per call; the displaced record takes the path of `cancelApplication` (`Cancelled`, published, compacted, nonce floor and flags kept, key not consumed) and may apply again at once; on a full table of 64 its place is the new record's. `Bootstrap` and `AwaitingVault`: `limit`. **Window:** a vote can pass in Tally before its `VoteOutcome` reaches Registry, and until then the record can be displaced: an applicant should meet the conditions within 3 days of `voteStart` before relying on the vote; the late outcome is refused (`state`), and `voteOutcomes` stays one record behind at Registry. In `Normal` the vote window opens (`voteStart = now`, `voteEnd = now + 14 days`) |
| `cancelApplication()` | W | `Applied`, 7 days after applying: `Cancelled`, compacted (nonce floor kept) |
| `setSignatureUrl(url)`, `setRelayerReturn(csReturn, walletSig)`, `rotateSigner(evmSigner, walletSig, signerSig)` | W | As rev 8; rotation refused while `Applied`, and when the relayer is in the current set and no new set can be recorded (`state`); ≤ 16 keys per record; the operator submits the same signatures to Bonds (`bindUpdate`) |
| `leave(walletSig)` | W | As rev 8 (empty signature after 180 days `Inactive`, finding 12; refused when the set would fall below 2 members); `Exiting`, new set, `exitNonce`; in `AwaitingVault` re-records set 0 or returns to `Bootstrap` below 3 founders (N7). No pause check: the bond, in Bonds, keeps C1 (`BondClear`) |
| `activate(relayerId)` | A | `Normal`, not blocked: a `VoteOutcome` passed (a majority certificate, H4) whose `voteStart` equals this application's own and a `ConditionsDay` of today or yesterday that lists it, and `N < 64` → `Active`, new set; otherwise later calls retry until `passedAt + 90 days`, then `Rejected`; `Rejected` at once on a `VoteOutcome` rejected, and at `voteEnd + 90 days` with no `VoteOutcome` (a safety valve against withheld relays) |
| `activateBootstrap()` | an applicant | [§5.14](#514-bootstrap-and-genesis) |
| `updateStatus(relayerId)` | A | Applies the status rules below |
| `post(type, key, sigHex)` | A | Records nothing; the call, read from the chain's transaction history, carries one certificate signature (the fallback channel of [§7.10](#710-certificates-and-relays)). `type` is any name of 1–32 ASCII letters, else `state`: the channel serves every certificate, also those Registry does not carry |
| `relay`, getters | | [§5.4](#54-certificates); revision 8's getters for relayers, sets, versions, `getApplyNonce`; `getRelayer(id)` and `getRelayers()` keep the legacy keys that remain in Registry and **must** include `inactiveSince`: the block time in ms at which the relayer became `Inactive`, 0 when it is not `Inactive` (the relayer CLI needs it). Since revision 9.11 also `listed` (0/1): an applied `ConditionsDay` listed the id, so relayers can tell when an application slot opens (a passed outcome also protects it and is not in the getters: `getCertDone("VoteOutcome", …)`) |

**Status rules** (revision 8 §8.6 and the built Task 9): an `Active` or `Inactive` relayer is `Inactive`
while it has a reason and `Active` again, with no vote, once none is left. Every reason now arrives as a
`RelayerFlag`: **divergence** (Tally: digest marks in 3 of the last 24 periods; it keeps the relayer in
the set for 7 days, M7), **orphans** (Mint), **conditions** (Attest: 30 decided-false days),
**participation** (Rewards, since revision 9.9: the `(source, reason)` pair `(10, 1)` and the channel `flags.rewards`; not applied when it would leave fewer than `max(3, T)` `Active` relayers,
SPEC-AMEND Task 15), **unfounded** (Token, 30 days); a `Slashed` certificate makes the record
`Slashed` (terminal) and keeps its `slashId`. It does so whenever it arrives and in every status but `Slashed`
(`Exited` and a new application included), and no key is compared: Bonds slashes a bond for any key of the bond's life,
and that life can span two records of Registry (a wallet that left and applied again with a new key keeps its bond), so
the key may be one that only a compacted record held. The certificate is a majority's statement about the node wallet;
a wallet with no record keeps the mark in its floors row. A slashed node wallet is never admitted again. Every status change of a record, its `csReturn` (at
`applyRelayer` and `setRelayerReturn`) and the vote window of an application are published as a
`RelayerStatus` with the next value of the global counter (M6).

**Signer sets.** At the end of each call that changes membership Registry records a new set when the
membership differs and at least 2 members remain ([§5.3](#53-signer-set-copies-and-thresholds));
`getSignerSet(nonce)` gives it with its `hashStruct`.

**As built (revision 9.9; Tasks 24, 25, 26).** An application **lapses**: Normal, at `voteEnd` + 90 days; Bootstrap, 30
days after it applied; after a vote that passed, at `passedAt` + 90 days (the activation window); a failed outcome
rejects at once; a lapsed application becomes **Rejected** (not Cancelled), never with an outcome recorded and only after
the outcome. There is **one open application per node wallet**; a Rejected record keeps one of the 64 slots until evicted
(oldest published first) and the wallet may apply again after 7 days. The 2,048 lifetime key cap counts only the keys that
enter an emitted signer set, and the activation that would be the 2,049th is refused without breaking `SignerSet`.
`Exiting` becomes `Exited` lazily at `exitAt` + 30 days. The genesis versions are the founders' declared ones; for
`BootstrapConditions` the first row per signer and day is kept; `activate` answers `passed` (no room) or `Rejected`
(lapsed); `post` accepts any type name of 1–32 ASCII letters and records nothing; `setRelayerReturn` keeps the key's signer signature in
the Bind. A `RelayerFlag` older than the record's last `appliedAt` is ignored, and a floor per `(source, reason, wallet)`
with its flag bit survives a re-application so that a flagged node cannot shed its flag; a flagged applicant is excluded
from the qualified founders. `getBind` is complete. Registry's worst state is bounded at 600,000 B (was 550,000). A
retired version is pruned with its decision subjects once its `retiresAt` passed. An out-of-order version decision
relayed more than 14 days late is refused (the new proposal repairs it).

**The relayers' reads (revision 9.28, relayer only).** Before it signs a `ConditionsDay` a relayer reads the
conditions of every relayer the day lists, a paid read each. It keeps what it has read and reads each once, over as
many runs as that takes: it starts a read only when the step has room for it, and the next run goes on. It drops what
it has read when the day or the list is another, or an uncertain block was reported since. A paid read, or a call of
`updateStatus` or `activate`, that ended without telling anything (deadline, node unreachable, outcome unknown) is made
again after 1 minute, then twice as long each time up to 30, and after 8 failures in a day the subject waits for the
next day. A call is made again only while the record still asks for it. Any other error, and a reading that
contradicts the source record, give the subject up for the day as before. The checks before a signature are unchanged.

### 5.9 Attest, Tally, Rewards and Gov

#### 5.9.1 Attest

Attest keeps the attestations and trusted days of revision 8, amended as built (Tasks 7, 9). Inputs: its
copy (members = who attests in `Normal`); `RelayerStatus` (its mirror: id, node wallet, status);
`Decision` (versions, delegation parameters, block).

`attest(period, kind, payload, version)` (a member; an admitted version) for `conditions` and
`participation`; the kinds `vault`, `link`, `voters`, `payees` and `reservePayees` of revision 8 are gone
(certificates, Tally, or hash-bound attachments now). Rules as built:

- one submission per relayer per `(kind, period, chunk)`; the same payload again records nothing and
  re-evaluates against the `T` of now (threshold drops, Task 9); another payload is `limit`;
- exact payloads keep at most 4 hashes per key; a fifth evicts the open hash with the fewest counted
  submitters; an evicted slot may only rejoin a hash still present (`evicted`); **relayers re-send their
  payload while `getAttestation` shows their slot uncounted** (SPEC-AMEND §7.3, Tasks 4 and 7);
- `conditions` (today or yesterday; `relayerId:DTFB,...`): **D** delegations, **T** trusted in the last
  30 days, **F** full node and **B** (new) a bond of `bondAmount` bound and locked in Bonds for the
  relayer's node wallet **with the key Registry currently records for it** (H1), read from Bonds' getter (in
  `Bootstrap`, before any bond can be locked, "bound" only: [§5.14](#514-bootstrap-and-genesis) step 3); false for an applicant whose
  Polygon wallet in Registry is not the bond's, since none of its later keys could be bound (revision 9.12); each `1`/`0`/`u`; every `Applied`/`Active`/`Inactive`
  record of the mirror; the submitter's own entry `uuuu`. Tallied per element: positive at `T`, negative
  at a majority, decided once. Runs: a day with the four accepted true continues the ok run; one
  accepted false continues the fail run; an undecided day extends neither. A value that differs from the
  decided one on two consecutive days is a condition divergence (rewards only, findings 1b and 8).
  Relayers leave out, just before they send, the ids Attest's mirror does not hold: one such id refuses the whole
  payload, and a second payload of the day is `limit`. They send neither `conditions` nor voters (Tally) while their own
  watchdog's verdict is not good (revision 9.12);
- `participation` (any of the 30 days before today, days independent; `day|chunkIndex|chunkCount|listHash|w1,...`,
  ≤ 128 wallets): any report accepted at `T` counts for its day, reports OR-ed; `recentTrusted` ≤ 1,024
  wallets; trusted is false only when at least 20 of the last 30 days have an accepted report and none
  contains the wallet (revision 8 §5.8, findings 2–4).

Outputs certified by relayers: `ConditionsDay` (the relayers with four conditions true on a day), the
conditions flag (`RelayerFlag` reason 2), `Participation` (source Attest: conditions and reports
submitted per member and epoch, less one per condition divergence).
A submission counts for `done` whatever it says: a `conditions` payload with the member's own entry alone, or a report
with no wallet, earns the same as a full one, and only a definite value that differs from the decided one costs
anything. Known limit (review F2 M-6): the rule that would close it (credit a report only when its hash is accepted and
`conditions` only with definite values, as Tally does for digests) does not fit in Attest's 95,000 B, which has 34 B
left; a member that attests nothing real is seen in `getAttestation` and can be voted out, not unpaid.

#### 5.9.2 Tally

**Voters and the community vote** (revision 8 §5.4, D18, D19, as built in Task 10): `registerVoter()`
(every state), 1,024 voter slots, eviction of the oldest voter accepted false or without a positive value
for 90 days, never one whose vote is marked on an open application (SPEC-AMEND); the `voters`
attestation moves here as `attest`-like submissions by members (`submitVoters(day, chunk, payload,
version)`, the same counting rules as Attest); `voteApplication(relayerId, yes)` (`Normal`, not blocked)
only from a voter registered **strictly before `voteStart`** and eligible now, or from a member of the
copy (as a relayer), one vote per wallet, final; the vote passes as soon as `yesRelayers ≥ max(1,
ceil(N/3))` and `yesTotal ≥ max(1, ceil(E/3))` (`N` = members of the copy, `E` = eligible voters
registered before `voteStart` plus those members, each once); not passed by `voteEnd` → rejected.
Applications come from `RelayerStatus` (with `voteStart`, `voteEnd`; applicants left `Applied` at the
genesis get `voteStart` = the genesis time, Task 10). Output: `VoteOutcome`.

**Digests** (§7.6, M7, as built in Task 9): `submitDigest(period, digestHash, version)` by members (an
`Inactive` relayer's digest is compared, not counted: SPEC-AMEND); current or previous hour; one per
relayer per period; at `T` active submitters a hash is the period's digest and every other hash gets a
divergence mark. Output: the divergence flag (`RelayerFlag` reason 4) and digest participation.

**Digest participation and the flag.** A member's digest counts toward its epoch participation only when it
**agrees with the accepted digest of its period** (revision 9.9, Task 31b): an early digest is credited when the period
is decided, a later one at once, each once; a divergent digest is never done. Ten minutes after the epoch end Tally
emits one `Participation` of source 6 for the epoch (`participation.tally`, received by Rewards). The reward accounting
is no longer in Tally: it is in Rewards ([§5.9.4](#594-rewards)). Tally keeps its own `Decision` handler for
`admitVersion`, `retireVersion` and `block` (the block flag closes only `voteApplication`), with the same replay guards
as Attest ([§5.4](#54-certificates), the replay rule of revision 9.9).

#### 5.9.3 Gov

**Proposals** as revision 8 §8.7 and the built Task 16: `propose(kind, key, value)` (a member of Gov's
copy; text ≤ 80 / ≤ 120 printable ASCII), `vote(proposalId, yes)` (members; changeable until `votingEnd =
created + 14 days`), `execute(proposalId)` (A). Passing counts the members of the copy now: majority `yes >
N/2`, two thirds `yes ≥ ceil(2N/3)`. Bounds: 32 open relayer proposals, 3 per creator, the last 4 reserved
for risk-lowering kinds, `block` and `conflict`; 4 automatic; 48 records. Gov checks only the format of a
proposal: the hard caps are enforced by the targets and, for the vault's actions, by the vault itself
([§6.3](#63-methods) `setCap`, `setGasParams`, `setMinDeposit`); for the band parameters and the price, which no
contract receives since revision 9.6, Gov also checks the hard ranges of [§11](#11-parameters). Gov has no pause.
Gov is a decision **source** only: it receives no `Decision` and executes its own (block flag, versions,
parameter master copy).

**Execution window.** `[max(passedAt, votingEnd), + 21 days]` for kinds whose targets apply the 7-day
delay; the immediate kinds from `passedAt`. Revision 8's 7-day wait thus moves from Gov into the targets,
so the users' window is unchanged and also holds against a coalition that bypassed Gov (Q3, decided 2026-12-11).

| Kind | Key / value | Pass | Targets | In the target |
|---|---|---|---|---|
| `param` | a parameter key / decimal | majority; two thirds for `minWithdrawal` | the contract that holds the key ([§11](#11-parameters)); `ownerShare` in Rewards | 7 days; Rewards: `ownerShare` from 0.5 to 0.8, a raise 7 days, a cut at once |
| `admitVersion`, `retireVersion` | version | majority | Registry, Attest, Tally, Rewards | at once; a retired version stays valid 14 days |
| `price` | conservative price | majority | none on Credits since revision 9.6: an input of the relayers' `BandDay` | relayers apply a lowering at once, a raise from 7 days after execution, ×2 at most, one raise per 7 days |
| `cap` | `cap\|dailyCap` | two thirds (D20) | none on Credits: `getApproved` for the vault's `Cap` | — |
| `gasParams` | five values in wei | majority | none: `getApproved` for `GasParams` | — |
| `minDeposit` | USDC, 2–1,000, above `bridgeFee` (the minimum fee) | two thirds (D22; ≥ 2 so a mint to a new holder nets ≥ 1 csUSDC) | Mint; `getApproved` for `MinDeposit` | at once |
| `bond` | CS | two thirds (D20) | Bonds | at once (later binds; a decrease releases the excess 30 days later, D21) |
| `block` | — | majority | Token, Mint, Bonds, Registry, Attest, Tally, Rewards (revision 9.6: not Custody, whose records and proofs never stop, nor Exchange, which receives no decision); Gov sets its own flag | at once |
| `migration` | the new bridge's Token / new vault | majority; only while blocked and the vault view in Token shows `withdrawOnly` (relayers check before signing) | Token; `getApproved` for `Migration` | `migrate` opens 7 days after arrival |
| `conflict` | deposit id / one of the two mint hashes | majority | Mint | at once (ends Mint's `mismatch`; Token's full pause is lifted by `U` relayers) |
| `reserve` | `<slashId>:r` / `return`; `<slashId>:p` / `prover`; `pool` or a node wallet / `reimburse\|0x<list hash>`; `<slashId>` / `uphold` or `cancel` (revisions 9.8 and 9.9) | two thirds (D4); `uphold` only for a slash under appeal whose false-claim record is in Custody or in the archive checked by replay (relayers check, review N-2); `pool` only for slashes Gov has pooled | Bonds | 7 days; `uphold` at once (it keeps CS in the reserve) |
| `voidShortfall` | — / debit ids (≤ 64) | two thirds (N3, Q9) | Token | 7 days; only voids the named debits of a refused range (revision 9.6) |
| `bondRelease` | a node wallet or `final` / — | majority; only while Gov's block flag is set (Q2-B, revision 9.5) | Bonds | 7 days; only when Bonds' hard checks of [§5.6.5](#565-end-of-life) hold (relayers check the whole end-of-life rule before voting and signing) |

**Reserve lists, appeals, pay-prover.** A `reimburse` proposal carries the keccak of its list text at
propose time; `attachReserveList(proposalId, payload)` (A) attaches the list whose hash matches; votes are
refused until it is attached; the list travels in the `Decision` payload (SPEC-AMEND Task 16: the list is
bound by hash, so `T` attesters can no longer choose the payees).

**Subjects of kind 12 and the reimburse lock** (revision 9.9, Gov review and fix rounds 2 and 3). Each `reserve`
decision has its own subject in the targets' decision table: `<slashId>:r` for `return`, `<slashId>:p` for `prover`,
`<slashId>` for `uphold` (and `cancel`), and the key itself, `pool` or a node wallet, for a `reimburse` (corrected in revision 9.12). Bonds
acts on **that slash** (it keys `return` and `prover` per slash, not per node), so a newer decision for one slash never
replaces a decision still waiting out its 7-day delay for another, and Gov no longer holds a decision back (`HOLD_MS` is
removed); Bonds is the source of truth for what is paid, and Gov re-arms the automatic pay-prover proposal when its
proposal fails or expires. A `reimburse` for a key is **locked**: Gov refuses to propose one while another `reimburse`
for that key is open, or was executed less than 21 days + 1 hour ago, and refuses `execute` while the key is locked (the
window, or a lower-id proposal of the key that passed and is not executed). Proposals nobody voted for block nothing.
The open `reimburse` proposals are bounded (`MAX_REIMB` 64).

**The two-thirds N** (revision 9.9, Gov re-review of round 4). A fabricated slash removes its victim from the members, so
the count of a two-thirds vote is not the members of now: **N = the members of Gov's copy plus the nodes that departed
from it in the last 90 days** (found by the difference of the old and new signer set, never from `Slashed`, which a
majority can certify with a back-dated time). Departed nodes count in N and cannot vote; the record is bounded (64
nodes) and an overflow is folded into an aggregate that never under-counts. A legitimate exit raises the threshold for 90
days (accepted). It applies to every two-thirds kind, `uphold` included. **Relation to Bonds** (revision 9.10): Gov's N is advisory,
because a `Decision` is a relayer-signed certificate that Bonds checks against its own copy; the bar that binds is Bonds' `N' = N +
atStake` ([§5.6.4](#564-slashing-by-proof-and-slash-reserve)), counted from Bonds' own records with no waiting period. Gov's 90-day departed rule stays
(it is cheap and keeps Gov from passing what Bonds would refuse) but is no longer load-bearing; what it costs when many leave is in [§5.6.4](#564-slashing-by-proof-and-slash-reserve).

**Per-slash reserve rules** (revision 9.6; appeals back in Bonds since revision 9.7, review H-1). Gov keeps a record
per `Slashed` it received (`slashId`, node wallet, prover, `reserveCs`, arrival, pooled), bounded at 64 records with the
oldest pooled one evicted first. Appeals are made in Bonds ([§5.6.4](#564-slashing-by-proof-and-slash-reserve)), which
returns an appealed slash automatically 60 days after the appeal unless an `uphold` arrives; relayers read the appeal
from Bonds' `getSlash`. An `uphold` proposal (key the `slashId`, value `uphold`, two thirds, an immediate kind) may be
proposed for any `slashId` that Bonds' `getSlash` shows, whether or not Gov holds its `Slashed` (revision 9.8, review
L-b: a withheld `Slashed` must not force the return; Bonds checks at arrival that the slash exists and is under
appeal); relayers vote and sign it only when the false-claim record the slash came from is in Custody or, once
evicted, in their archive checked by replay (review N-2).
A `return` proposal is allowed for any slash (an early return); a `prover` proposal only for a slash with no appeal or
an upheld one (relayers check Bonds). The automatic pay-prover proposal (N10) is created by Gov's lazy update 30 days
after the `Slashed` arrived; relayers sign its decision only when Bonds shows no appeal, or an applied `uphold`; if
`Slashed` is withheld from Gov, any member may still propose `prover` by hand. **Compaction** (SPEC-AMEND, Task 18):
Gov pools a slash 30 days after its arrival once the decisions executed for it took all of it, or at the **pooling date**
`max(slashedAt, appealAt or the executedAt of the applied uphold) + 90 days` for a slash not returned (revision 9.9: Bonds
judges the date on the **`executedAt`** the decision carries, not on its arrival, and records the `uphold`'s execution
time when it applies it); from then `return` and `prover` for it are refused and what is left of
it is spent only by a `reimburse` of key `pool`. `getSlash` shows, after an applied `uphold`, **`appealAt` = the
`uphold`'s execution time**, so relayers compute the same date. Bonds re-checks the amounts and recipients and caps every payout at
the free reserve ([§5.6.4](#564-slashing-by-proof-and-slash-reserve)). `getApproved()` lists the executed vault actions with their per-kind `seq` (as built). The
`migration` key is the new bridge's **Token** address and its value the new vault; the new bridge has its own
Registry key, so no certificate crosses between the two (L5).

#### 5.9.4 Rewards

**Rewards** (revision 9.9, owner decision 2026-12-19; `CsUsdcRewards`) holds the reward accounting that Tally held up to
revision 9.8: with it Tally measured 112,329 B, above the deploy gate, so the owner approved a tenth contract. It
receives `Participation` of Attest (source 5), of Tally's digests (6) and of Mint (9), the `Payees` of each member, the
`RelayerStatus` records (its mirror: Active, `csReturn`) and the `Decision` of `admitVersion`, `retireVersion`, `block`
and `param ownerShare`; it emits `Payout` parts to Exchange and the participation flag (`RelayerFlag` source 10, reason 1,
channel `flags.rewards`). It holds no CS, bond or pause. Getters are JSON.

**Epoch window.** Epochs are 7 days from the genesis `t0`. Only the **last ended epoch (current − 1)** is accepted
(`Participation`, `Payees`) or closed; an epoch that has moved on is `time` for good, so a payout is never paid twice,
not after a re-created record and not after a prune. `getPayout(epoch, part)` answers only for the epoch closed last.

**`done` is clamped to `expected`** (revision 9.11): in each `Participation` entry Rewards counts `min(done, expected)` and
never refuses the certificate for it. Attest credits `done` to the epoch of the call but adds `expected` at the first call of
each UTC day, so with `t0` inside a day, where an epoch touches 8 UTC days, `expected` reaches 16 when the first calls of
all 8 fall in it, and a member that attests on both boundary days of an epoch that expects 14 has one day more of `done`
than of `expected` (16 of 14); a refusal would void that source's epoch for everybody. The recorded `hashStruct` (channel) stays the
source's; only the accounting uses the clamped value.

**What the relayers sign** (revision 9.12). `Payees(e)` lists the delegations that began before the start of epoch `e` and
end at least 25 hours after it, read on the first day of `e` from a block past its start: a node deletes ended
delegations, so any later instant would give relayers different lists. A delegation in its last day earns nothing for
that epoch. The first list a relayer signs for a member stands. Reading and signing are two things (revision 9.17): a
relayer that may not sign on that day keeps the lists it read and signs them as soon as it may, for as long as Rewards
takes them; it raises `payees-unsigned` meanwhile. It signs no `Payout` part of an epoch in which Rewards
holds payees other than a list it signed itself (critical alarm `payees-differ`): `T` relayers can certify any list.

**`closeAccounting(epoch)`** (anyone, `Normal`) decides once all three sources have arrived, or 2 days after the epoch
end with what arrived (at least one source; the answer `time: not ready` before). Revision 9.9 rules:

- **eligible**: a member of the copy since before the epoch (its **tenure**, `joined`, is kept in Rewards from its own
  mirror; 0 for a member of set 0), `Active`, with `done ≥ 80 %` of `expected` summed over the sources that arrived. The
  hourly **digests expected** count in the 80 % through source 6, and a digest is `done` **only when it agrees with the
  accepted digest** of its period (§5.9.2). An hour in which nobody called Tally adds no expected digest, and the first
  hour after the genesis counts none;
- **early close**: with all three sources in, the close waits for the `Payees` of **every eligible member** (else for the
  epoch end + 2 days), so nobody loses its list to a caller's haste (griefing). A member with no `Payees` at the close is paid only its
  `ownerShare` at its `csReturn` (from the `RelayerStatus`, not its node wallet); the rest of its share belongs to
  nobody and stays in the pot, so a list that the relayers failed to certify never turns the delegators' part into the
  operator's. A `Payees` with no entry is a list: that member has no delegators and is paid its whole share;
- **split**: `floor(10⁹ / eligible)` parts per 10⁹ for each; the remainder belongs to nobody and joins Exchange's next pot;
  the owner's share (the `ownerShare` in force when the epoch ended: a raise counts from the moment its 7 days are over, a cut from its
  arrival, and a change that comes into force after the epoch end does not reach back to it), and the rounding of the payees' split (at most 15 ppb) to the `csReturn`, the rest pro rata to the payees (≤ 16;
  the floor of the exact product); a payee part below 10⁶ ppb (0.001 of the pot) is paid to nobody and stays in the
  pot like the remainder, it is not the operator's; summed per wallet and sent as
  `Payout` parts of at most 64 wallets; no zero-amount line is emitted (Exchange would refuse the whole part);
- **low participation**: `done` below 50 % of `expected` over this and the previous closed epoch → the participation flag
  (`RelayerFlag` reason 1), level-triggered, never refusing a call; cleared on measured recovery.

**`ownerShare`** (`param`, majority): 0.5 at the genesis, from 0.5 to 0.8, both included (`cap` outside); a **raise waits 7 days**, a cut applies at once; it is a decimal with 6 decimals and
the `block` key and value are not forced empty. Voter and relayer votes use a 16-byte wallet prefix in Tally's state (a collision
needs a second preimage).

### 5.10 Pause

Since revision 9.6 **only Token** has a pause on Credits, with the rules of revision 8 §8.9 and the built Task 14
(episodes numbered by `nonce`; `pause(reason)` by a member of Token's copy, once per episode, not within 7 days of
its last pause in Token, not within 30 days of an unfounded one; `approveUnpause(nonce, unfounded)` by members, the
episode ends at `U`; unfounded by at least `U` → each pauser gets the unfounded flag, carried to Registry, and cannot
pause there for 30 days). The length of each pause a relayer started on Token and the vault extends its bond lock,
checked by the relayers before they sign its `BondClear` ([§5.4](#54-certificates)).

- **Token** keeps the two levels (D2, D9, D16). A **single pause** stops mint orders, `toExchange`, `migrate`
  and burns of net amounts of `delayThreshold` or more; small burns, transfers and debits continue. A
  second distinct pauser makes the **full** level for 72 hours (renewable by a further distinct pauser),
  which stops small burns and debits too. There is no automatic `mint-mismatch` full pause any more: Mint stops
  its orders on a conflict and the relayers pause Token by hand ([§3.3](#33-what-is-not-protected) item 33).
- **Custody and Bonds** have no pause (revision 9.6; Custody had one level until 9.5, which stopped bonds, binds,
  bond releases and `payReserve`). Withdrawal records keep arriving and proofs stay open, as before; a former
  member's bond waits for `BondClear` ([§3.3](#33-what-is-not-protected) items 32 and 35).
- The other six contracts have no pause (Q6): Mint's orders need Token, Exchange moves csUSDC only through Token,
  whose pause stops both; Registry, Attest, Tally, Rewards and Gov hold no value. A decision that reaches a paused target
  waits unless it lowers risk ([§5.4](#54-certificates)).

**`getPause()`** answers `kind|nonce|by|second|since|fullUntil` and reads no block time (revision 9.30), so it is a
free getter on a real node. `nonce`, `by`, `second`, `since`, `fullUntil` and whether a pause is on are exact. `kind` is
that at the contract's last recorded call: it can still say 2 after `fullUntil` when no call came since, so the reader
compares `fullUntil` with the time of the node's last block. A plain getter answers from the node's current state, which
may be behind the history the node has just given. So a relayer that reads `getPause` after it saw a `pause` or
`approveUnpause` succeed believes the answer only if it is no older than the last one it believed (episode `nonce`, its
end, `fullUntil`) and, after a `pause`, either names the pauser as `by` or `second` or was asked for when the node's last
block was already past the call's outcome. Until then the pause state is unknown to it, and it reads again. An approval
only makes the pause less strict, and a member can repeat one in every block: an answer of the approved episode or a later
one is believed, and while it may not include the approval it is read again, so that the end of the episode is seen. An older answer is believed only
when it still comes more than 10 blocks after the first older one, whenever the pause was read: the believed block was then rolled back, and it is believed, with a warning.

The watchdog pauses the vault and Token (two transactions, [§7.5](#75-watchdog-every-cycle)).

### 5.11 Bounded state and work

- Every collection has a bound in code (the tables above and the built `getBounds` of each contract); a
  call that would exceed it throws `limit` before any change, or the collection evicts as stated. Mints
  and applied debits are the exceptions that may create holders beyond `MAX_HOLDERS`.
- Work per call: at most 50 fills (99 in an Exchange `relayMany`, [§5.4](#54-certificates)), one parking in Token, 50 lazy updates (charged before each change), 16 status refreshes by the
  method body, 64 debits or payout entries, one emitted transfer, 64 signatures.
- Long jobs (a payout part, the accounting close) are resumable.
- **State budget per contract (D24, D25).** Each contract's serialized state stays **≤ 2 MB**, with a
  design gate of **1,638,400 B** (2 MB − 20 %) checked by a whole-state worst-case test of that contract
  in CI; a call at that contract's maximum state completes in under 1 s on both executors, well below the
  4 s the node waits. Reason: the executor reads and writes the state of the called contract only, about
  20 ms per MB (D24 measurement), so D24's per-call bound applies to each contract; the node's executor
  heap (`-Xmx768m`) is shared by all contracts (ten states at their bounds on one node: 2.72 MB serialized, measured in Task 36,
  [§13.1](#131-verified)). Design targets, leaving room for fixes (revision 9.6 estimates of the
  re-partition study in brackets): Token ≤ 1.2 MB, and up to 1.55 MB with every parked bucket (revision 9.19) (the ledger at `MAX_HOLDERS` dominates: about 20,000 × 40 B ≈ 800 KB;
  ≤ 1.2 MB by Q4) [≈ 1.05–1.15 MB without the mint records], Mint ≤ 250 KB [≈ 150–200 KB], Custody ≤ 250 KB
  [≈ 150–200 KB with the signer history and false claims], Bonds ≤ 400 KB [≈ 300–350 KB], Exchange ≤ 500 KB
  [≈ 430–480 KB without the decision table and the band days], Registry ≤ 550 KB (with the `Bind` of every key, N5),
  Attest ≤ 300 KB, Tally ≤ 400 KB, Gov ≤ 200 KB (no decision table), Rewards ≤ 190 KB. **As built (revision 9.9)**: worst states asserted by `StateBudgetTest` and measured by the bounds runs: Token 1.22 MB, Registry ≤ 600,000 B, Bonds ≈ 400 KB, Custody ≤ 320,000 B, Mint ≈ 255 KB, Tally ≈ 335 KB, Attest ≈ 215 KB, Exchange ≈ 196 KB, Gov ≈ 190 KB, Rewards ≈ 190 KB.
- **Channel checksums** ([§7.11](#711-channel-checksums)): about 32 B of state per channel end (a 32-byte
  accumulator and a counter; at most 10 ends per contract, Registry), the same on every channel; a superseding
  target (`statuses`, `flags.<source>`) adds a received-`seq` watermark and 256-bit mask (≈ 40 B). Each
  contract's state test includes them.
- **Liveness margins** (as built): `MINT_WINDOW` 256; `WITHDRAWAL_BUCKET` 256 (a record stays in full for
  at least 256 more withdrawals, ≈ 12 h at 500 a day); burn, credit and debit records 512, windows 256. Bonds'
  `falseIds` is a done-set of 2,048 bits (256 B, revision 9.8, review N-3) with no window, so no refused `FalseClaim`
  can hold back the later ones; Bonds' state test counts it (it replaces the window's watermark and 256-bit mask,
  about the same size).

### 5.12 Methods by contract state

Every contract except Registry is `Unlinked` until the genesis certificate, then `Normal`; Registry goes
`Bootstrap` → `AwaitingVault` → `Normal` ([§5.14](#514-bootstrap-and-genesis)). `blocked` is a flag on top
of `Normal`. Getters, `relay`, `deliverCs`/`claimCs`, Exchange's `register` and `post` are open in every state; `relayMany` is open where
`relay` of its type is.

**Before `Normal`.**

| Contract | Open before `Normal` |
|---|---|
| Bonds | `payable` `bond`, `bindBond`, `bindUpdate`, `withdrawBondDeposit`, `withdrawBond` (nothing is locked before the genesis), `relay` of `Genesis` |
| Token, Mint, Custody, Exchange, Attest, Tally, Rewards, Gov | deployed only after `activateBootstrap` ([§5.14](#514-bootstrap-and-genesis)) |
| Token, Mint, Custody, Exchange, Attest, Gov | `relay` of `Genesis` only |
| Tally | `registerVoter`, `relay` of `Genesis` |
| Registry, `Bootstrap` | `applyRelayer`, `cancelApplication` (7 days after applying), `setRelayerReturn`, `setSignatureUrl`, `relay` of `BootstrapConditions`, `activateBootstrap` (an applicant) |
| Registry, `AwaitingVault` | `leave` (N7), `cancelApplication` for an applicant left `Applied`, `setRelayerReturn`, `setSignatureUrl`, `relay` of `Genesis` |

**In `Normal`.** Only Token has a pause (revision 9.6); "—" means the contract has no such state.

| Method | Normal | Paused (Token) | Full pause (Token) | Blocked |
|---|---|---|---|---|
| Token `transfer`, `transferFrom`, `approve` | yes | yes | yes | yes |
| Token applied `MintOrder` | yes | no | no | yes: the whole amount to `to`, no fee, no conversion |
| Token `unpark` | yes | yes | yes | yes |
| Token `burnForEvm` | yes | net < `delayThreshold` | no | yes (no fee) |
| Token `migrate` | — | no | no | with a target, 7 days after it arrived |
| Token `toExchange` | yes | no | no | no |
| Token applied `ExchangeDebits` | yes | yes | no | yes |
| Mint `mint`, `mintMany` | yes (not in `mismatch`) | — | — | ids < `blockDepositLimit` once attested |
| Mint `reportMintSigs`, `reportMany` | yes | — | — | yes |
| Custody `proveFalseSignature`, applied `Burn` | yes | — | — | yes |
| Bonds `payable` `bond`, `bindBond` | yes | — | — | no |
| Bonds `bindUpdate`, `lockBond`, `leaveBond`, `slashUnbound`, `appeal`, `returnSlash`, applied `FalseClaim`, `BondClear` | yes | — | — | yes |
| Bonds `withdrawBond`, `withdrawBondDeposit`, `releaseExcessBond`, `payReserve` | yes | — | — | yes (end-of-life rule for bonds: a member at the block needs an applied `bondRelease`, §5.6.5) |
| Exchange `payable` `ask`, `cancelAsk`, `deliverCs`, `claimCs`, `register` | yes | — | — | yes |
| Exchange applied `ExchangeCredit`, `BandDay`, `Payout` | yes | — | — | yes |
| Registry `applyRelayer`, `activate` | yes | — | — | no |
| Registry `leave` | yes | — | — | yes (end-of-life rule in Bonds) |
| Registry `cancelApplication`, `setSignatureUrl`, `setRelayerReturn`, `rotateSigner`, `updateStatus` | yes | — | — | yes |
| Attest `attest`; Tally `registerVoter`, `submitVoters`, `submitDigest`; Rewards `closeAccounting` | yes | — | — | yes |
| Tally `voteApplication` | yes | — | — | no |
| Gov `propose`, `vote`, `execute`, `attachReserveList` | yes | — | — | yes |
| Token `pause`, `approveUnpause` | yes | yes | yes | yes |

### 5.13 Errors

Methods throw `IllegalStateException` with the message `"<prefix>: <detail>"`, the prefix one of `paused`,
`blocked`, `not relayer`, `version`, `mismatch`, `amount`, `address`, `bond`, `cap`, `time`, `proof`,
`limit`, `state`, `signature`, `vote`, `done` (and `use burnForEvm` for `burn`). SPEC-AMEND: `state`,
`signature`, `vote` as built; `done` for an applied certificate. Details are kept short: every message
string costs byte code.

### 5.14 Bootstrap and genesis

**Polygon chain id.** `Bind` signatures are verified already in `Bootstrap`, so `EVM_CHAIN_ID` is a
compile-time constant in every contract (137 Polygon PoS mainnet, 80002 Polygon Amoy, 31337 Anvil),
substituted by the build tooling for test variants.

**Signer sets of at least 2 members** (rev 8 §5.14): unchanged, in Registry.

One person deploys, nobody holds privileges, and the bridge starts only with at least 3 relayers (D7, D18).

1. **Deploy, in two waves** (H6; revision 9.6). **Wave 1: Registry** (state `Bootstrap`) **and Bonds**, Bonds
   compiled with `REGISTRY_KEY` = Registry's key. **Wave 2: Token, Mint, Custody, Exchange, Attest, Tally, Rewards and Gov**,
   deployed only after `activateBootstrap` (step 4), each compiled with `REGISTRY_KEY` and `SET0_HASH` =
   `hashStruct(SignerSet)` of the recorded set 0; they accept only a `Genesis` with `bridge = REGISTRY_KEY` and
   `initialSetHash = SET0_HASH`, signed by more than half of that set. No privilege is involved: the constants are
   part of the byte code, so of the address, and the pointer source names them (L2). All ten by local compilation
   with a pointer source ([§5.15](#515-size-budgets-and-deploy)); the assembler checks the wave of each contract
   (the first wave's names and the bonded-genesis check belong to Bonds since revision 9.6, to Custody before).
2. **Bond and apply.** Each applicant pays its bond to Bonds (`bond`) and binds it (`bindBond`), and
   applies in Registry (`applyRelayer`) with the same `Bind` signatures.
3. **Conditions in `Bootstrap`.** Applicants sign `BootstrapConditions` for today or yesterday with their
   values `DTFB` for every applicant (trusted read from the chain by each of them, the bond from Bonds'
   getter); anyone relays it to Registry. In `Bootstrap` no bond can be locked yet (`lockBond` opens with the
   genesis), so **`B` reads "bound"** here: a bond of `bondAmount` bound in Bonds with the applicant's current key
   (revision 9.8, review L-d); "bound and locked" applies from the genesis on ([§5.9.1](#591-attest)). Registry counts, per subject, the signers that are `Applied`
   applicants other than the subject: a value counts when at least 3 applicants exist, at least 2 signers
   carry it and more than half of the other applicants carry it, for both outcomes (SPEC-AMEND Task 7).
   Values are re-evaluated against the applicants of now. (No participation reports are needed in
   `Bootstrap`: the applicants attest the trusted value directly, under the same majority rule.)
4. **Activation.** When at least 3 applicants have all four conditions true on today or yesterday, an
   applicant calls `activateBootstrap()`: they become `Active` founders (their current key is their set-0
   key), set 0 is recorded (founders sorted by signer, `freezeFounders = false`), the versions they
   declared (≤ 16) become the admitted ones, state `AwaitingVault`. Then the second wave is deployed with
   `SET0_HASH` (step 1). The relayer software sends the call only when every founder of its
   configured list has applied and is qualified and no other applicant is; the founders check set 0 against the list
   before wave 2.
5. **Vault deploy.** The vault is deployed with the founders' `(signer, nodeWallet, evmWallet)` triples
   equal to set 0, the initial cap and daily cap, and Custody's key as its informational
   `creditsContract` (the contract whose records its claims refer to; Custody is in the second wave, deployed
   before the vault). No bond on Polygon (D18).
6. **Genesis.** More than half of the founders sign `Genesis` (the ten Credits addresses, Registry's as
   `bridge`, the vault, `initialSetHash` = `hashStruct(SignerSet)` of set 0, the vault's initial `cap` and
   `dailyCap`, the initial conservative price, `t0` = the start of the hour of the genesis, the versions), and
   anyone submits it to each of the ten (ten relays):
   - **Registry** checks set 0 against its own and its state `AwaitingVault`; stores the vault and its
     domain separator; `Normal`. Applicants left `Applied` get `voteStart` = now.
   - **Bonds** checks `REGISTRY_KEY`, `EVM_CHAIN_ID`, and that **every set-0 member has a bond of
     `bondAmount` bound in Bonds with its set-0 key**, and **locks the bond of each set-0 member whose set-0 key is
     among the genesis signatures it recovered**, and no other (revision 9.8, review N-1: a genesis can name any
     bound key, since bound keys and wallets are public in Bonds, so only the owner's own signature approves the
     lock); `Normal`. A set-0 member that did not sign stays inert and is listed `unbonded` until it calls
     `lockBond()` (step 10), and the watchdog pauses the vault and Token meanwhile ([§7.5](#75-watchdog-every-cycle)),
     so the founders' software submits the `Genesis` to Bonds with **every founder's signature**, not just more
     than half. The CS bond is the Sybil cost of a takeover, as N6 set it.
   - **Token** checks the cap rules of revision 8's `link` (`cap` ≤ 1,000,000, ≤ 20,000 while the founders
     reach `T`, `dailyCap ≤ cap/5`); the others check the struct against its payload; the eight of the
     second wave also check `SET0_HASH`. Each takes set 0 as its copy (the nine copies), and Custody also starts
     its signer history with it; `Normal`. Exchange opens the band at the conservative price. Token and Mint take
     `cap`, `dailyCap`, the conservative price and `t0` on the founders' word until the first `VaultView` arrives
     (harmless: they only bound what they accept, L7).
   A relayer configured with Registry and Bonds only, before the second wave exists, runs in **first-wave mode**
   (revision 9.12): bootstrap, publishing and its restart checks, no watchdog and no other duty. Either all eight other addresses are configured or
   none, and it refuses to start in this mode once Bonds has a genesis.
7. **Starting relayer set.** Set 0, the founders (at least 3), in every copy and on the vault. Later
   relayers join through the community vote and Registry's next sets.
8. **Publication (N6, D10).** The ten addresses are published with the vault address and the founders'
   node wallets after all ten answer the same `getGenesis()` hash. The eight contracts of the second wave
   accept only the genesis of the recorded set 0, so a stranger cannot link them (H6, replacing Q7's
   operational defence). Bonds, deployed before set 0 exists, accepts a genesis only when every set-0
   member has a bond bound in it: a stranger who wants to link it first must bind at least two bonds of
   100,000 CS of its own, which stay in that Bonds under its own copy. Every other bond in that Bonds is inert
   (revision 9.7, step 3 of [§5.6.3](#563-bonds)), including the bond of a founder whose key the stranger names in its
   set 0, since that founder did not sign the stranger's genesis (revision 9.8, review N-1): the hijacker's copy can sign certificates, but none of them
   locks, slashes or pays out a bond its owner has not locked, and owners lock only after checking the published
   genesis hash. This holds for as long as the hijacked genesis stands, not only until the second wave. The project
   redeploys Bonds alone and the founders withdraw and bind again there (L8, [§3.3](#33-what-is-not-protected) item
   21). Strangers can still apply in `Bootstrap` and activate
   Registry with Sybil founders (N6); the project then redeploys Registry and Bonds, before anything else
   exists.
9. **No vault ever linked (N7).** In `AwaitingVault` founders may `leave`; Bonds has locked nothing, so
   their bonds can be withdrawn at once. Below 3 founders Registry returns to `Bootstrap`; a later set 0
   needs a new second wave (its `SET0_HASH` differs).
10. **Locking.** Every applicant, founders included, binds its bond inert; the bonds of the founders whose set-0 key
    signed the real genesis are locked by it (step 6), and a founder that did not sign calls `lockBond()` after the
    same check as below. Every other applicant, those left `Applied` by the bootstrap and every later one, calls
    `lockBond()` in Bonds to meet its `B` condition, and its relayer software does so only after checking that Bonds'
    `getGenesis()` equals the published genesis hash (revision 9.7, review C-1).
11. **Deploy cost.** Ten deploys of 60–90 KB, each at the 50–100 KiB fee level (≈ 14–18 CS each; 14.30 CS measured
    for 75 KB, [§13.1](#131-verified)); none reaches the 100–256 KiB level (71.64 CS).

The deployer gains nothing: no key in any contract, no fee, no vote it would not have as a relayer.

### 5.15 Size budgets and deploy

**Limits** ([§13.1](#131-verified)). The node refuses any transaction whose serialized form exceeds
`MaxTransactionSize` = 100 KiB (102,400 B), deploys included, with no compression; the API also caps each
Thrift string (each class) at the same value. A deploy's overhead besides the classes is about 1–1.2 KB.

**Budgets per contract** (owner decision 2026-12-11, revision 9.5; revision 9 had 70,000 B and a 76,800 B gate;
unchanged in revision 9.6). Design target **≤ 90,000 B of byte code per contract with `javac --release 11 -g:none`,
without any shrinker**, measured on the committed, pruned `gen/<Contract>.java` (below). CI gate: each deploy
transaction (classes, pointer source, framing) **≤ 100,352 B (98 KiB)**, measured as the node's
`csdb::Transaction::to_byte_stream()` (the only size the node checks, [§13.1](#131-verified)), failing the build
above it; that keeps 2,048 B under the node's limit. The deploy stream adds 1.2–2.2 KB to the byte code (about 45 B
per class plus the pointer), so a contract at the target has about 8–9 KB of room below the gate for fixes.

**The source-level pruner (lever 1), a precondition since revision 9.6.** The assembler (`tools/assemble.py`) builds a
call graph of each contract from a first `javac` pass (`javap` of the classes) and drops from the generated
`gen/<Contract>.java` every method and field the contract never reaches, except the members of serialized classes
that make up their serialized form (fields, `serialVersionUID`). The **roots** of the call graph (revision 9.7, review
L-2) are: every public method of the contract class, which the executor calls by name (the `@Getter` methods, `relay`,
`payable` and every other entry point); the `ExtensionTokenStandard` methods; the constructor and static and instance
initialisers; serialization hooks; and the methods that implement an interface method the contract's classes call
(`Decisions.Target`, `Comparable`). `--check` fails if a getter listed in the contract's interface reference is
missing from the pruned file. The pruned file is what is committed, reviewed,
hashed in the pointer source and compiled: the deployed bytes stay plain `javac` output of that source, so
`verify_deploy.py` and the reproducible build do not change and no shrinker enters the trust base (Q5 unchanged).
Measured upper bound (ProGuard 7.7.0 shrink-only on the same classes): −6.4 KB on the base, −7.9 KB on Bonds, −9.4 KB
on Custody (10–15 %); a source-level pruner reaches somewhat less.

**Stop rule** (plan Decision 19, revision 9.6). Above 90,000 B of **measured** byte code on the pruned `gen/` after the
feature-neutral levers below, work on that contract stops and the owner decides. Exchange and Bonds, the contracts with
the least headroom, are ported and measured first. No feature moves or goes without the owner.

**Measured** (re-partition study, 2026-12-11; pinned Temurin 11.0.25+9, `-g:none`, Polygon constants; "pruned" is the
ProGuard shrink-only upper bound of lever 1):

| Build | What it is | Byte code | Pruned | Deploy stream |
|---|---|---:|---:|---:|
| `CsUsdcLib` (`eddbe0e`) | every lib and shared module (test aggregate) | 60,723 | — | 62,342 |
| Custody, Task 9 partial port | records, proofs and bonds together, ≈ 10 KB of rules unbuilt | 109,103 | 100,808 | 111,268 |
| base (`ExpBase`) | genesis, copy, `SignerSet`, snapshot, one channel, generic getters; no `Decisions` | **42,816** | **36,459** | 44,035 |
| Custody half (`ExpRec`) | base + records, roots, proofs, `FalseClaim` source, text getters; no `Decisions` | 63,441 | 54,029 | 64,832 |
| Bonds half (`ExpBonds`) | the rest of the Task 9 port: bonds, keys, reserve, life, pause, flags, vault view, decisions | 93,116 | 85,201 | 94,903 |

**Projected** (KB; measured halves plus the rules still to build for Custody and Bonds; the others are the Task 6b
spike's live code + 5.4 KB of measured base calibration + 25 % on its stand-ins, ±8 KB):

| Contract | Pruned (central, range) | Raw | Deploy | What gets it there | Headroom at the centre |
|---|---:|---:|---:|---|---|
| Custody | ≈ 61 | ≈ 70.7 | ≈ 72.4 | measured half + `Decisions` for `creditsConfirmations` (+6) + bounds and getters (+1) | ≈ 32 % |
| Mint | ≈ 63 | ≈ 73 | ≈ 74.5 | base + `Decisions Amt Recs Flags VaultView` + mint path, records, reports, orphans, participation, orders (≈ 13) | ≈ 30 % |
| Bonds | ≈ 77.5 | ≈ 85 | ≈ 79.3 | measured half 85.2 + unbuilt rules 9.0 − reserve slim 3.0 − pause and flags 10.1 + `BondClear` 1.2 − digests 0.9, then lever 2 and L6 (−4) | ≈ 14 %; raw ≈ 1 %, so the pruner is required |
| Token | ≈ 84.5 (78–90) | ≈ 92 | ≈ 86 | spike 106 − mint path and witness 11 + `MintOrder` 1 − text getters 1.5 − source roots 3.5–4 − shortfall table 1, with lever 2 and L6 | ≈ 6 %; see below |
| Exchange | ≈ 85 (79–91) | ≈ 93 | ≈ 86.5 | spike 104.5 − band rules 5 − `Decisions` 5.5 − text getters 1.5 − debit roots 3.5, with lever 2 and L6 | ≈ 5–6 % |
| Registry | ≈ 80–85 | — | — | spike + base; levers: text getters | ≈ 6–11 % |
| Attest | ≈ 82 | — | — | spike + base; levers: text getters, digests | ≈ 9 % |
| Tally | ≈ 84–89 | — | — | spike + base; levers: text getters | ≈ 1–7 % |
| Gov | ≈ 83 | — | — | spike + base − `Decisions` receiver (4.9) + `appeal` (0.8); lever: no parameter validation (−5.9, owner) | ≈ 8 % |

**Revision 9.7 additions** (estimates, from the review's fixes): Bonds +1.5–2 KB (inert bonds, the appeal and
`returnSlash`, the payout caps), so ≈ 79–79.5 KB pruned, about 12 % headroom; Token +0.5 KB (the per-credit backing
test, the write-off, the blocked order); Exchange +0.3 KB (the last qualifying day per threshold, the 10⁶ cap); Mint
and Custody state only (1,024 orders; nothing for Custody, whose evicted false claims are signed from the archives);
Gov −0.8 KB (the appeal moved back to Bonds). No contract's projection crosses 90,000 B.

**Revision 9.9: measured sizes** (byte code, pruned `gen/`, `-g:none`; as last recorded per contract in the split plan's
progress log): Exchange 73,687, Custody 70,663, Gov ≈ 72,700, Rewards 79,589, Mint 81,678, Token 86,628, Registry ≈ 88,000,
Tally 88,827, Bonds ≈ 88,850 (headroom to 90,000 B about 1 KB: the stop rule applied to every change of Bonds) and
**Attest 94,966 B**. Attest is above 90,000 B: the **owner approved a target of 95,000 B for Attest** on 2026-12-19
(manifest `size_target` 95,000 with a `size_note`; `assemble.py` accepts an integer above 90,000 only with that note), after
the feature-neutral levers (text getters, class merges not applied), and it stays under the 100,352 B gate with about 3.4 KB
of stream headroom. The ten deploys measured 88–91 KB streams on the private network ([§13.1](#131-verified)). Tally
with its accounting measured 112,329 B, which is why accounting moved to **Rewards** (§5.9.4); Gov was not built in the
Task 6b spike at all and measured about 72.7 KB.

After the fixes of the second review (seat F2), measured the same way: Rewards 80,754 B, Bonds 89,491 B (509 B of
headroom), Registry 88,613 B, Attest 94,966 B (unchanged).

**Revision 9.8 additions** (estimates): Bonds about +0.2 KB (the genesis lock by signer mask, the `falseIds` done-set
in place of the window, `uphold` keyed by `slashId`); Exchange a third accumulator day (state only, ≈ 100 B); Gov
about −0.1 KB (`uphold` no longer checks its own slash table). The projections above stand.

**Token's projection** includes the study's Token reductions, adopted in revision 9.6: text getters
([§5.2](#52-rules-common-to-the-ten-contracts)), no burn or credit roots ([§3.3](#33-what-is-not-protected) item 37) and
the shortfall table replaced by a counter with `voidShortfall` on debit ids ([§5.5.2](#552-ledger-holders-and-the-exchange-account)).
Even so Token has about 6 % headroom at the centre; if its measured byte code stays above 90,000 B after the
feature-neutral levers, the owner chooses among the study's feature cuts: allowances that throw (−2.5 KB), the vault
view moved to Mint (−2 KB), or L6.

**Feature-neutral levers** after lever 1 (the implementer applies them without the owner, plan Decision 19):

1. **Lever 2**, merging lib classes (`Cert` + `Members` + `Done` + `Seqs`; `Enc` + `Eip712` + `Keccak`; `Chan` +
   `SeqWin` + `Snap`): about −2 to −3 KB;
2. shorter error details and getter keys, merging small nested classes (constant pools are 57 % of the byte code);
3. each contract carries only the getter renderer it uses (`text` or `json`) and only the role code of its channel ends
   (lever 1 removes most of it).

Levers that need the owner: inline string concatenation (`-XDstringConcat=inline`, −0.9 to −2.8 KB measured; it
changes the pinned build command); a "genesis-lite" for the second wave (−2.5 KB; changes the bootstrap order); any
feature move or cut, including the Token options above and Gov without parameter validation.

**Deploy method.**

1. **Build.** One source tree of modules, as today; a pinned assembly script generates each contract's
   single `.java` file (its modules plus its outer class); `javac --release 11 -g:none` with a pinned JDK
   and the executor stubs. Classes are sent sorted by name.
2. **Pointer source.** The deploy carries the byte code and, as `sourceCode`, one line:
   `// <ContractName> CreditsCommunity/bridge@<commit> contracts/credits/<path> sha256=<hash of the generated .java>; consts: EVM_CHAIN_ID=… REGISTRY_KEY=… SET0_HASH=… USDC_TOKEN=…; jdk: <vendor> <version> sha256=<archive>; build: <command>`
   (L2). `javac` output is reproducible only with that exact JDK and the same constants; the release repeats
   them.
   The node only checks that the source is non-empty, never compiles it and never compares it with the
   byte code ([§13.1](#131-verified)); sending source next to node-compiled byte code proves nothing
   either. The deploy never uses `SmartContractCompile`. The community wallet caps its own deploys at 50
   KiB, so the bridge's deploy script signs the transaction (fee ≈ 17.87 CS for 50–100 KiB).
3. **Verification by anyone.** A published script rebuilds the pointed commit with the pinned tools,
   compares every class with the `byteCodeObjects` that `SmartContractGet` returns for the address, and
   recomputes the address as `blake2s(deployer key ‖ innerID as 6 bytes LE ‖ concat(byte code))`. A match
   proves the contract runs the published source. The release gives the ten addresses, the commit, the
   hashes and the command; relayers run the script before signing the genesis.
4. **Tests run on the deployed bytes.** The harness, the bounds runs and the executor-parity gates run on
   each contract's deployable byte code ([§12](#12-test-plan)).

---

## 6. Polygon contract `UsdcVault`

Solidity ≥ 0.8.24, no proxy, no owner. Uses OpenZeppelin `SafeERC20`, `ECDSA`, `EIP712`,
`ReentrancyGuard`. To stay under the EIP-170 size limit, part of the code lives in four external
libraries (`VaultSigLib`, `GasPoolLib`, `PauseLib`, `MigrationLib`): deployed and linked at deploy,
stateless, reached by `DELEGATECALL` only from the vault, at addresses fixed in the vault's code
(I11). Constructor: USDC token address, the founders as `(signer, nodeWallet,
evmWallet)` triples (all initial signers are founders, [§5.14](#514-bootstrap-and-genesis); F2), initial cap and daily cap, Credits
contract address (informational; Custody's key since revision 9, the contract whose records the claims
refer to).

### 6.1 State

| Field | Meaning |
|---|---|
| `usdc` | Token |
| `signers: address[]`, `isSigner`, `signerNonce` | Current signer set, sorted; nonce of the last applied set |
| `nodeWalletOf[address]`, `signerOf[bytes32 nodeWallet]`, `removedAt[bytes32 nodeWallet]` | The node wallet of each signer key and the current key of each node wallet, from `SignerSet`; time the node wallet's last key left the set, set only when it has no key left and cleared when it is re-added (C2, F3, F11) |
| `threshold()` | `max(2, min(n/2 + 1, 7))` |
| `unpauseThreshold()` | `max(threshold(), ceil(2n/3))` |
| `founders`, `isFounder`, `foundersFrozen` | Founder set (signer keys); only shrinks once frozen; a founder that rotates its key after the freeze is no longer a founder |
| `foundersInSet()` | Founders that are signers |
| `evmWalletOf[bytes32 nodeWallet]` | Polygon wallet bound to each node wallet in the signer set, from the constructor triples and from `SignerSet` (D14); used only to accept `setSubmitter` (F6) |
| `gasPool`, `gasFee`, `gasPoolTarget`, `maxRefundPerTx`, `maxRefundGasPrice`, `maxRefundPerHour` | POL gas pool (an internal counter) and its parameters (D13, F14) |
| `refundedWindow` | Refunds paid in the current clock hour, of signed updates and of withdrawals alike, one fixed bucket (`block.timestamp / 1 hour`); across a bucket boundary up to 2 × `maxRefundPerHour` can be paid within 60 minutes (accepted) |
| `submitterOf[address]` | Submitter account → the Polygon wallet that registered it with `setSubmitter` (F6) |
| `whitelist`, `isWhitelisted` | Trusted signers for immediate large claims |
| `foundersBelowTwoSince` | Time `foundersInSet()` fell below 2 (0 otherwise) |
| `nextDepositId` | Sequential |
| `userUsdc` | User funds: deposits − claims − migrations |
| `claimed[uint64]` | Withdrawal ids paid or queued |
| `queue` | FIFO of queued claims `(id, to, amount, kind, creditsTo, fallback, unlockTime)`, from `queueHead` to `queueTail`. Behind `queueHead` every entry is paid or set aside (`unlockTime` = 2⁶⁴ − 1, not `paid`: its payout failed, §6.3) |
| `cap`, `pendingCap`, `pendingCapTime` | Vault cap on `userUsdc` |
| `dailyCap`, `pendingDailyCap`, `pendingDailyCapTime` | Rolling 24-h claim cap |
| `window` | Claims of the last 24 h, as 24 hourly buckets (L4): an amount counts for 23 to 24 hours, so up to about 2 × `dailyCap` can be paid within 24 h across a boundary ([§3.3](#33-what-is-not-protected)) |
| `undelayedWindow` | Claims without a whitelist majority in the last 24 h, hourly buckets (H3) |
| `paused`, `pausedBy`, `secondPauser`, `fullPause`, `fullPauseUntil`, `lastPauseBy[nodeWallet]`, `bannedUntil[nodeWallet]`, `withdrawOnly`, `blockedDepositId` | `fullPause` set by a second distinct pauser (D9); it counts only while `block.timestamp < fullPauseUntil` (D16). Pause limits (one per episode, 7-day cooldown, 30-day ban after an unfounded pause) are keyed by the signer's node wallet (`nodeWalletOf[signer]`), so a key rotation during a pause does not make a new pauser (vault fix 2a60b03, Task 14 ruling) |
| `migrationTarget`, `migrationTime` | New vault, effective time |
| `nonces[kind]`, `pauseNonces[signer]` | Replay protection per message kind (§6.2), and per signer for `Pause` |
| `minDeposit` | Minimum deposit, 5 USDC at deploy, changed by `setMinDeposit` within 1–1,000 USDC (D22) |
| `pendingRemoval[founder]` | Time a threshold founder removal becomes effective (0 = none) |

### 6.2 EIP-712

Domain: `EIP712Domain(string name,string version,uint256 chainId,address verifyingContract)` with
`name = "CreditsUsdcVault"`, `version = "1"`. Type strings, exactly (underspecified 1):

| Type string |
|---|
| `Claim(uint64 withdrawalId,uint8 kind,address to,uint256 amount,bytes32 creditsTo,address fallback)` |
| `SignerSet(uint64 nonce,address[] signers,bytes32[] nodeWallets,address[] evmWallets,address[] foundersToAdd,bool freezeFounders)` (`nodeWallets` and `evmWallets` parallel to `signers`, F3, D14) |
| `FounderRemoval(uint64 nonce,address founder)` |
| `FounderRemovalCancel(uint64 nonce,address founder)` (cancels a pending threshold removal; signed by a majority of `foundersInSet()`; its own nonce, kind 8, so a threshold coalition cannot use up the nonce of the founders' cancel) |
| `Whitelist(uint64 nonce,address[] whitelist)` |
| `Cap(uint64 nonce,uint256 cap,uint256 dailyCap)` |
| `Pause(uint64 nonce,uint64 deadline)` |
| `Unpause(uint64 nonce,bool unfounded)` |
| `Block(uint64 nonce)` |
| `Migration(uint64 nonce,address target)` |
| `GasParams(uint64 nonce,uint256 gasFee,uint256 gasPoolTarget,uint256 maxRefundPerTx,uint256 maxRefundGasPrice,uint256 maxRefundPerHour)` (D13) |
| `MinDeposit(uint64 nonce,uint256 amount)` (D22) |

In Solidity the `Claim` field `fallback` is named `fallbackTo` (keyword); the type string, the
vectors, Java and Go keep `fallback`.

**Nonces.** Threshold messages require `nonce == nonces[kind] + 1`, with the kinds
`0 FounderRemoval`, `1 Whitelist`, `2 Cap`, `3 Unpause`, `4 Block`, `5 Migration`, `6 GasParams`,
`7 MinDeposit`, `8 FounderRemovalCancel`, read as `nonces(uint8)`. `SignerSet` uses
`signerNonce + 1` (the constructor set is nonce 0). `Pause` uses a per-signer counter
`pauseNonces[signer] + 1`, so two relayers can pause at the same time.

Java encoding of `hashStruct(Claim)` (used for the stored hash and in proofs):
`keccak256(typeHash ‖ pad32(withdrawalId) ‖ pad32(kind) ‖ pad32(to) ‖ pad32(amount) ‖
creditsTo ‖ pad32(fallback))`, each `pad32` big-endian left-padded to 32 bytes, `to` and
`fallback` the 20-byte address (zero for `kind 0` fallback), `creditsTo` the 32-byte key (zero for
`kind 0`), `amount` the USDC units (6 decimals, D23). The digest is `keccak256(0x19 0x01 ‖ domainSeparator ‖
hashStruct)`.

**Test vectors.** `testvectors/eip712.json` (vault messages) is generated only by the vault's
Foundry script `contracts/evm/script/GenVectors.s.sol` (fixed test keys, chainId 80002, fixed vault
address, integers as decimal strings, deterministic signatures, one high-`s` negative case) and
checked by `tools/vectors/verify_eip712.py`. `testvectors/bind.json` holds the `Bind`/`Leave`
vectors of the Credits domain (§4.1), generated by the Credits contract's tooling in the same
schema and checked by the same script. The Java contract and the Go relayer test against both
files; `testvectors/README.md` documents the schema.

Signatures are 65-byte `(r, s, v)`, low-`s` only, passed sorted by signer address with no
duplicates; every signer MUST be in the current signer set.

### 6.3 Methods

| Method | Who | Rules |
|---|---|---|
| `deposit(amount, creditsTo, maxCsPrice)` payable | user | `maxCsPrice` is `uint64` in units of 10⁻⁶ csUSDC per CS, 0 = no limit, **at most 10¹²** (`MAX_CS_PRICE`, Credits' `Amt.MAX_PRICE` of 1,000,000 csUSDC per CS; above it `MaxPriceTooHigh`, revision 9.10, C-1: Credits cannot represent it and one such deposit would strand every later mint). `currentGasFee() ≤ msg.value ≤ gasFee` (`currentGasFee()` is `gasFee`, or 0 while `gasPool ≥ gasPoolTarget`), else revert; all of it is added to `gasPool` (D13, F5). The deposit page sends `gasFee` unless the pool is at least 1.5 × the target. Not paused, not `withdrawOnly`; `signers.length ≥ 3` (L5); `amount` > 0 and ≥ `minDeposit`; `creditsTo ≠ 0`; `userUsdc + amount ≤ cap`. Pulls USDC measuring the balance delta. Emits `Deposit(id, from, amount, creditsTo, maxCsPrice)` |
| `claim(Claim, sigs)` | anyone | **While fully paused** (D9): refused. **While paused** (D2, N2): paid only if `kind = 0`, `amount < delayThreshold`, the H3 test passes (a whitelist majority among the signatures, or `undelayedWindow + amount ≤ delayThreshold`) and the rolling daily cap allows it (`window + amount ≤ dailyCap`: the queue cannot be paid while paused, so its head reserves nothing against these claims, and a queued claim of any size cannot stop them for the time of the pause); otherwise the call reverts, is not queued and does not mark `claimed`; both windows are updated as in normal mode. **Not paused:** not claimed; `threshold()` valid signatures; `kind 1` rules below. If the rolling daily cap would be exceeded, the claim is queued (M4) instead of reverting. A direct claim is paid only if, after it, the window still leaves room for the oldest unlocked queued claim (`window + amount + head ≤ dailyCap`); otherwise it is queued behind it (F10). If the signatures include fewer than `floor(W/2)+1` whitelisted signers (`W` = whitelisted members of the signer set; `W = 0` always counts as fewer) and `undelayedWindow + amount > delayThreshold`, it is queued for 24 h (H3). Else paid. Marks `claimed[id]`. An id already claimed (paid or queued) reverts `AlreadyClaimed` in every mode, paused included (not `PausedClaimRefused`), and changes nothing. A claim that succeeds, paid or queued, refunds an eligible sender from the gas pool, as a withdrawal (below); it succeeds and pays the same when nothing can be refunded |
| `executeQueued(count)`, `executeQueuedFrom(from, count)` | anyone | Not paused. `executeQueued(count)` is `executeQueuedFrom(queueHead, count)`. Walks at most `count` entries of the queue from index `from` in FIFO order and pays each claim whose unlock time has passed and that fits in the rolling daily cap. Any entry is so paid without a walk over the entries before it, whatever they are (revision 9.15, S1-3): before the walk, the oldest unlocked unpaid claim among the first 16 entries from `queueHead` (`RESERVE_SCAN`) reserves its amount, as it does in `claim`, until the walk reaches it. In the walk the oldest unlocked claim that does not fit yet keeps its place and reserves its amount: later claims are paid only if they leave room for it (F10); a claim above `dailyCap` (only possible if the cap was lowered after the burn) is paid when the rolling window is otherwise empty and nothing is reserved. One entry never makes the call revert: a queued payout uses a non-reverting transfer, and a refused one (for example to a recipient Circle has blacklisted) or a failed `kind 1` payout is undone exactly, emits `QueuedClaimFailed` and **sets the entry aside** (`unlockTime` = 2⁶⁴ − 1, not `paid`; revision 9.15, S1-2 and S1-3). The refusal must be about that recipient: after a failed payout of either kind (a refused `kind 0` transfer, a failed `kind 1` migration payout) the vault tries a transfer of 0 from itself to itself, and when the token refuses that too (Circle has paused all transfers or blacklisted the vault, or the gas ran out) the whole call reverts `TokenRefusesAll` and nothing is set aside, so the queue keeps its order and its reservations until the token works again. An entry set aside has left the FIFO order: it reserves nothing, in `claim` too, a walk skips it and `queueHead` passes it, so it holds back nobody. It stays claimed and is not lost: a call that names it as `from`, or that starts behind `queueHead` and reaches it, tries it again under the same cap and reservation, and it is paid, once, when the token accepts it. A payout is tried only while at least 500,000 gas is left (`PAYOUT_GAS`), else the call reverts `LowGas`: nobody can have a good entry set aside by sending too little gas for its transfer. An entry above `userUsdc` (reachable only once I1 is broken, when relayers pause) reserves nothing and is skipped, so FIFO is not kept in an insolvent vault. When `from ≤ queueHead`, `queueHead` then advances over the leading paid and set-aside entries among those examined. Returns how many it paid. A call that paid at least one entry refunds an eligible sender, as a withdrawal (below); one that paid none refunds nothing. Limits: a refused entry reserves like any other until its first payout is tried, which needs room in the window (for an entry of `dailyCap`, an empty window: up to 24 hours in which later claims are queued, not refused); the reservation looks at 16 entries, so 16 locked entries at the head switch it off until they unlock, as before. The relayers make these calls by themselves ([§7.10](#710-certificates-and-relays)); the claim page's button stays |
| `updateSigners(SignerSet, sigs)` | anyone | a **majority** (`signers.length / 2 + 1`, not `threshold()`: revision 9.10, C-3) of the current signers; `nonce = signerNonce + 1`; new set of at least 2 signers (with 1, every threshold action would be locked for ever, since `threshold()` is at least 2), sorted, ≤ 64, with a node wallet and a Polygon wallet per signer; updates `nodeWalletOf`, `signerOf` and `evmWalletOf`; sets `removedAt[nodeWallet]` only for a node wallet with no key left in the new set and clears it for one that is re-added (F3, F11); `foundersToAdd` only while not `foundersFrozen`, each in the new set (once frozen it must be empty); `freezeFounders` sets `foundersFrozen`, and `true` on an already frozen vault is a no-op (Credits sends it on every set from nonce 1). Founders are signer keys: a founder that rotates its key after the freeze stops counting as a founder, on both chains. Founders leave the founder set only by their own `FounderRemoval` or a matured removal. A key, once bound to a node wallet in `nodeWalletOf`, can never be bound to another |
| `requestFounderRemoval(FounderRemoval, sigs)` | anyone | Signed by the founder alone: immediate. Signed by `threshold()` instead: effective after 30 days unless cancelled |
| `cancelFounderRemoval(FounderRemovalCancel, sigs)` | anyone | A majority of `foundersInSet()`; cancels a pending threshold removal |
| `finalizeFounderRemoval(founder)` | anyone | Applies a threshold removal whose 30 days have passed (not refunded) |
| `setWhitelist(Whitelist, sigs)` | anyone | Normal mode: a majority of `foundersInSet()`, immediate. Fallback mode (`foundersBelowTwoSince` older than 30 days): more than half of all signers, effective after 7 days |
| `setCap(Cap, sigs)` | anyone | `threshold()` signatures, signed only after the two-thirds proposal executed on Credits (D20). Decreases immediate. Increases after 7 days, at most ×2 per step, for `cap` and `dailyCap` both. Always `dailyCap ≤ cap / 5` and `cap ≤ MAX_CAP` (1,000,000 USDC in code, confirmed by the owner, D20). While `foundersInSet() ≥ threshold()`: `cap ≤ 20,000 USDC` (H4) |
| `pause(Pause, sig)` | anyone, with one signer's signature | `deadline` not passed (L6); limits of [§8.9](#89-pause-and-unpause); a second signer distinct from the first, while a pause is open, sets `fullPause` with `fullPauseUntil = now + 72 h` (D9, D16); after that the pause is single-level again unless a third distinct signer renews it (another 72 h, counting as its one pause per 7 days). The signer signs, its gas wallet (or anyone) submits: the signer key never needs POL |
| `unpause(Unpause, sigs)` | anyone | `unpauseThreshold()` signatures; clears both pause levels |
| `setSubmitter(account)` | a Polygon wallet | Registers `account` as the submitter of the caller; refunds are paid only to a registered submitter (or the Polygon wallet itself) of a node wallet that has a key in the current signer set, the Polygon wallet being `evmWalletOf` that node wallet (F6, D14) |
| `setGasParams(GasParams, sigs)` | anyone | `threshold()` signatures, after the Credits vote; hard caps in code: `gasFee ≤ 0.1 POL`, `gasPoolTarget ≤ 500 POL`, `maxRefundPerTx ≤ 5 POL`, `maxRefundGasPrice ≤ 5,000 gwei`, `maxRefundPerHour ≤ 25 POL` (D13, values in POL by D23) |
| `permanentBlock(Block, sigs)` | anyone | The spec's `block` (a Solidity function cannot be named `block`). `threshold()` signatures. Sets `withdrawOnly` forever; records `blockedDepositId = nextDepositId` |
| `setMinDeposit(MinDeposit, sigs)` | anyone | `threshold()` signatures, signed only after the two-thirds proposal executed on Credits (D22); `amount` within `MIN_DEPOSIT_FLOOR` = 1 USDC and `MIN_DEPOSIT_CEIL` = 1,000 USDC (code); applies at once |
| `pokePending()` | anyone | Applies pending cap values and a pending fallback whitelist whose delay has passed (they are also applied lazily at the start of every state-changing call) |
| `setMigration(Migration, sigs)` | anyone | `threshold()` signatures; only while `withdrawOnly` (`NotWithdrawOnly` otherwise); effective after 7 days (`migrationTime()`); target a contract |
| `payMigration(index, QueuedClaim)` | the vault itself | Internal step of `claim` and `executeQueued`, reached by an external self-call (`OnlyVault` for any other caller) so that a failed `kind 1` payout (partial pull, refused fallback) reverts all of its own effects while the calling claim or queue walk goes on; `index` = `type(uint256).max` for a direct claim |

`kind 1` claims (migration): paid to `migrationTarget` through
`IUsdcVault(target).depositFromMigration(amount, creditsTo)` only when the claim's `to` is the
registered target, `migrationTime` has passed and the vault first accepted the claim (`firstSeen`)
less than 30 days ago. Otherwise (target unset, not yet effective, or 30 days passed), and when the
target pulls nothing (paused, refusing, reverting), it is paid to `fallback` as a normal claim
(H7). A `kind 1` claim submitted before `migrationTime` is therefore paid to `fallback` at once:
relayers and the claim page hold `kind 1` claims until `migrationTime()`
([§8.10](#810-permanent-block-migration-and-end-of-life)). A payout that fails (a partial pull
reverts `MigrationPartialPull`, or the fallback transfer is refused) never makes the call revert: a
direct claim is queued (`firstSeen` = now) and returns `Queued`; a queued one is set aside with
`QueuedClaimFailed` like any failed queued payout; a call of `executeQueuedFrom` that names it retries it, and it is
paid to `fallback` once 30 days have passed since it was queued. Every claim's `to`, and a `kind 1` claim's `fallback`, is never zero,
the vault or the USDC token, and a `kind 1` `creditsTo` is never zero: such a claim reverts
`BadClaim` for ever, so Token refuses these addresses before burning ([§5.5.4](#554-burn-requests-and-migration)). The new vault's `depositFromMigration` MUST
accept calls only from its registered predecessor and MUST pull the USDC with `transferFrom`
measuring the balance delta (M9). The vault calls it with **exactly 1,000,000 gas**, whatever its own caller sent, so
that nobody chooses between the target and `fallback` by the gas of a transaction: a `kind 1` payout, direct or
queued, is tried only with 1,500,000 gas left and reverts `LowGas` below that, changing nothing. A successor therefore
MUST complete `depositFromMigration` within 1,000,000 gas at any state it can reach (its own bookkeeping and one
`transferFrom` of USDC; no loop over a growing list) and MUST NOT make its result depend on `gasleft()`: a successor
that needs more pulls nothing, and every migration claim is then paid to its `fallback`.

**Events.** `Deposit(uint64 indexed id, address indexed from, uint256 amount, bytes32 creditsTo,
uint64 maxCsPrice)`; `Claimed(uint64 indexed withdrawalId, uint8 kind, address indexed to, uint256
amount)` when paid (for `kind 1`, `to` is the actual recipient: the target or the fallback); `ClaimQueued(uint64 indexed withdrawalId, uint256 index, uint64 unlockTime,
bool delayed)`; `QueuedClaimPaid(uint256 indexed index, uint64 indexed withdrawalId)`;
`QueuedClaimFailed(uint256 indexed index, uint64 indexed withdrawalId)` (a queued payout failed: the entry is set aside, or stays so);
`MigratedToTarget`, `MigrationFallbackPaid`; `SignersUpdated`, `PauseApplied`, `Unpaused`,
`CapSet`, `VaultBlocked`, `MigrationSet`, `MinDepositSet`, `SubmitterSet`, `Refunded`. A claim's
`creditsTo` and `fallback` are not in `Claimed`: readers take them from `queued(index)`, from the
call data or from the migration events. Views the relayers read: `signers()`, `signerNonce()`,
`nodeWalletOf`, `signerOf`, `evmWalletOf`, `threshold()`, `unpauseThreshold()`, `nonces(uint8)`,
`pauseNonces(address)`, `userUsdc()`, `nextDepositId()`, `cap()`, `dailyCap()`, `minDeposit()`,
`withdrawOnly()`, `blockedDepositId()`, `claimed(uint64)`, `queueHead()`, `queueTail()`,
`queued(uint256)`, `paused()`, `isFullyPaused()`, `domainSeparator()`, `hashTypedData(bytes32)`,
`gasPool()`. `claim` returns a `ClaimOutcome`; `executeQueued(count)` and `executeQueuedFrom(from, count)` return how many
they paid. A reader of the queue reads behind `queueHead` as well: an entry set aside there is still unpaid (the relayers' watchdog
compares every entry once, at its index, and a bad one again while it is unpaid, [§7.5](#75-watchdog-every-cycle)).

No function transfers user USDC except `claim`/`executeQueued`/`executeQueuedFrom`. The vault holds no bond and no slash reserve (D18).

**Gas pool (D13).** The submitter (`msg.sender`) of a call that applies a signed update, or that
sends a withdrawal, is refunded from `gasPool` at the end of the call, only if it is a relayer's Polygon wallet or the
submitter it registered, for a node wallet with a key in the current signer set (F6); anyone else
may still submit, unrefunded, so a front-runner gains nothing. Refunded calls: `updateSigners`, `requestFounderRemoval`, `cancelFounderRemoval`,
`setWhitelist`, `setCap`, `pause`, `unpause`, `permanentBlock`, `setMigration`, `setGasParams`, `setMinDeposit`. Refund = `min((gasleft at entry − gasleft before the refund + 21,000 + 16 × calldata bytes) ×
min(tx.gasprice, maxRefundGasPrice), maxRefundPerTx, gasPool, maxRefundPerHour − refundedWindow)`;
gas is measured before the transfer, `gasPool` and `refundedWindow` are updated before it
(checks-effects-interactions), and the transfer forwards a fixed stipend of 50,000 gas (F6). Only a call that changes state is refunded (the first valid submission; a call
that reverts pays nothing and a replayed nonce reverts); the refund is sent under the reentrancy guard and, if that transfer fails, is credited back to
the pool without reverting the update. Nothing is refunded when the pool is empty: the update still applies. The calldata term counts
every byte of `msg.data` at 16 gas, and the 21,000 base is counted for every refunded call, so a
submitter of a signed update can pad the calldata (or batch calls) to be refunded somewhat more than it paid. This
is accepted: only an eligible relayer's submitter is refunded, and the excess is bounded by
`maxRefundPerTx` per call and `maxRefundPerHour` per clock hour (`refundedWindow` is one fixed
hourly bucket, [§6.1](#61-state)). Measured on Polygon Amoy on 2026-12-09 at 60 gwei: a `pause` was
refunded 0.014736 POL (245,600 gas) and an `unpause` 0.0092412 POL (154,020 gas).
**Withdrawals** (revision 9.36, owner 2026-12-30: the fee paid at the entry pays the exit too). A `claim` that
succeeds (paid or queued) and an `executeQueued` or `executeQueuedFrom` that paid at least one entry are refunded to
the same eligible senders; anyone else sends them as before, unrefunded. `payments` is 1 for a claim and the number
of entries the walk paid. The calldata term is `16 × min(calldata bytes, canonical size)`, the canonical size being that
of the ABI encoding of the arguments: 36 bytes for `executeQueued`, 68 for `executeQueuedFrom`, `260 + 160 ×
sigs.length` for `claim` (every signature is 65 bytes, of a distinct current signer, or the claim reverts, so there are
at most as many as signers). Junk after or between the arguments is so not paid for: a contract submitter would add it
to an internal call at almost no cost. Refund = `min(gas as above × min(tx.gasprice, maxRefundGasPrice), payments × MAX_GAS_FEE
(0.1 POL, what a deposit pays at most), maxRefundPerTx, max(gasPool − gasPoolTarget / 2, 0),
max(maxRefundPerHour / 2 − refundedWindow, 0))`. Half of the target and half of the hourly limit are so left to the
signed updates, a pause among them, which keep the rule above and may use all of both; `refundedWindow` counts both
kinds. A withdrawal never depends on its refund: with the pool at the reserve the user is paid the same, and a
receiver that refuses the POL or burns the stipend changes nothing. A call that fails, or a walk that pays nothing
(a locked entry, one set aside and refused again), is not refunded. At the launch values the reserve is 10 POL, so
withdrawals are refunded only once the pool holds more (from the 101st deposit at the full fee, less what updates
took). A claim refunded by the submitter measured 309,899 gas at N = 3 and 334,709 at N = 7 (252,905 and 277,715
before, execution only, cold storage); the refund counts the gas up to the transfer, so it falls short of the
transaction's cost by the refund's own. **Accepted**: a contract (or delegated account) submitter that sends several
withdrawals in one transaction is credited 21,000 gas for each while it paid them once, 21,000 gas for each after the
first (0.00084 POL at 40 gwei, 0.0105 POL at 500 gwei), and the calldata of its internal calls, which it did not pay
(16 gas a canonical byte: 14,400 gas for a claim with 4 signatures); both within the limits above. A claim anyone else sends costs about 11,600 gas more than before (264,523
and 289,333: the check of who sent it).
`deposit` and `setSubmitter` are not refunded, also when a relayer's submitter makes them. The vault rejects plain POL transfers (`receive` reverts). `gasPool` is an internal counter:
refunds are paid from it only, and `address(this).balance ≥ gasPool` (POL forced in by
`selfdestruct` stays unreachable, harmlessly; F14).

### 6.4 Reentrancy and tokens

Native USDC on Polygon (`0x3c49…3359`) is an upgradeable proxy controlled by Circle, which can blacklist addresses (the vault included) and pause transfers; it has no transfer fee and no callbacks. A queued claim to a blacklisted recipient is set aside ([§6.3](#63-methods)). While Circle has paused all transfers or blacklisted the vault, no queued claim is set aside: a walk of the queue reverts `TokenRefusesAll` and the queue waits as it is. The vault still uses
`nonReentrant` on every external function that moves tokens, and checks balance deltas on
deposits.

---

## 7. Relayer process

### 7.1 Components

- Credits client: Thrift API of the operator's own node (never a shared gateway). The `nodeApi` declared
  for the full-node check SHOULD be a rate-limited front or a second, API-only node, not the consensus
  node's own API, which would otherwise become a public DoS target (finding 7e).
- Polygon client: at least 2 independent RPC providers, queried for the same `finalized` block; a
  disagreement on a block hash or a log stops the cycle and raises an alarm.
- Signer: holds the node wallet key (the node's own) and the Polygon signing key it generated; never the
  Polygon wallet ([§7.8](#78-keys)). The signing key signs vault messages and Credits certificates.
- Submitter: sends pending signed updates to the vault from a hot Polygon account that the Polygon wallet
  registered with `setSubmitter`; the gas pool refunds it (D13, F6). It also sends the claims of the withdrawals for
  their users and pays the vault's queued claims, advancing their gas, which the pool refunds within the limits of a
  withdrawal ([§6.3](#63-methods), [§7.10](#710-certificates-and-relays)). The only POL on the server is in this account.
- **Certificate pipeline** ([§7.10](#710-certificates-and-relays)): watches the source records of every
  certificate type, signs the facts it can confirm, publishes its signatures, collects the others', submits
  complete certificates and checks that they were applied.
- Publisher: writes signed withdrawals, certificate signatures, full withdrawal records and digests as
  static JSON under `signatureUrl`.
- Store: a local database with cursors and the history of what was signed.

### 7.2 Cursors

| Cursor | Meaning |
|---|---|
| `nextDepositToRead` | Next Polygon deposit id to process |
| `nextWithdrawalToSign` | Next Custody withdrawal id to sign |
| `signedWithdrawals[id] = (data hash, Credits block)` | Never sign two different data for one id |
| `signedMints[id] = data hash` | Never sign two different `Mint` data for one id |
| `signedCerts[type, key] = struct hash` | Never sign two different facts for one certificate key |
| `nextBurnToCertify`, `nextCreditToCertify`, `nextDebitToCertify`, `nextOrderToCertify`, `nextFalseClaimToCertify` | Next Token burn request, Token credit, Exchange debit, Mint order, Custody false claim to certify |
| `digestPeriod`, `attestations` | Last digest and attestations submitted |

Every cursor and record is written to the store before the corresponding action is sent ("submitted"
first), so a restart never repeats an action with different data.

### 7.3 Deposit loop

1. Read `finalized` from each Polygon source; use the lowest common block whose hash all sources agree on.
2. Read `Deposit` logs of the vault up to that block; index by `id`; require ids to be contiguous from
   `nextDepositToRead`. A gap means a source is incomplete: retry, never skip.
3. For each new id not minted in Mint, sign `Mint(bridge, id, to, amount, maxCsPrice, evmTxHash)` once
   (record first), with **`maxCsPrice = min(the deposit's maxCsPrice, 10^12)`** (revision 9.10, C-1: the vault refuses a higher value now, this guards a deposit
   made before; no ask is priced above 10^12, so the clamp never changes a fill; test vectors `mintPrice` in `testvectors/certs.json`), publish the signature, collect the others' ([§7.10](#710-certificates-and-relays)); with
   `T` signatures of members of Mint's copy, submit `mint` to **Mint** in turn ([§7.10](#710-certificates-and-relays)) unless the
   id is minted meanwhile.
4. **Second hop** (revision 9.6). Once Mint's order record for the id is `creditsConfirmations` deep, sign
   `MintOrder(bridge, id, to, net, fee, conversion, maxCsPrice)` exactly as Mint shows it, and relay it to Token
   when `T` members of Token's copy signed (not while Token is paused: it waits). Never sign an order Mint does not
   hold.
5. After the mint, submit its own signature to Mint with `reportMintSigs` if it is not in the record's mask
   within 10 minutes (participation). A mint of data other than the finalized deposit is reported too, while the watchdog fails
   as well: a relayer that had not signed the id signs its own data then, for the report alone and unpublished, since the id is
   minted and the signature can mint nothing (revision 9.12). After the order, certify the conversion credit to Exchange.
6. After the conversion, call `deliverCs(to)` on Exchange for the depositor if it has claimable CS, whatever CS its
   wallet holds (revision 9.34), with `max_fee` ≥ 0.03 CS.
7. Advance the cursor once the id is minted in Mint; the order has its own cursor.

### 7.4 Withdrawal loop

1. Certify Token's burn requests to Custody in order (`Burn`, [§7.10](#710-certificates-and-relays)). `Burn`
   is certified in every state, paused or not and whatever the watchdog says (it records a fact and moves
   nothing): a small burn during a single-level pause gets its record, as D2 promises (M8).
2. Read withdrawal records from **Custody** by id, starting at `nextWithdrawalToSign`, only from blocks at
   least `creditsConfirmations` deep after the record was created (10 blocks, ≈ 13 s; mainnet measured on
   2026-11-06 at 1.26 s per block, no reorganisation in the available logs), only while the node is in sync
   (last block time within 60 s of the wall clock), not in an uncertain or fork state, and with no
   `uncertainBlock` reported within the last `proofDepth` blocks (M2, F12).
3. Check the record against Token's burn request of the same id (same kind, sender, recipient, amount) and
   against Custody's recomputed hash; build `Claim`; sign; store with the block; publish
   `/<chainId>/<vault>/claims/<id>.json` with the data, the signature, the block and the version. A record
   with no matching request is never signed: the watchdog pauses ([§7.5](#75-watchdog-every-cycle)).
4. During a pause of Token started by one relayer (D2), sign only withdrawals with a net amount below
   `delayThreshold`, and only if the own watchdog passes. Sign nothing during a full pause of Token, while Mint is
   in `mismatch`, or while the own watchdog fails.
5. **After a rotation of the signing key** (revision 9.13): the vault counts only signatures of its current set, so a
   claim signed with the former key and not yet paid is signed again with the present one and published in its place.
   It is the **stored** claim, never another: with a file, or a Custody record, of another hash nothing is signed and
   the relayer alarms. Steps 3 and 4 hold for it as for a first signature.
6. **The claim is sent for the user** (revision 9.35): from the submitter, once the signatures reach the vault's
   threshold ([§7.10](#710-certificates-and-relays), the users' claims).

### 7.5 Watchdog, every cycle

- **I1**: `Token totalSupply + Σ net amounts of Custody records not claimed on the vault + Σ Token burn
  requests not yet recorded in Custody ≤ userUsdc` (the gas pool is POL and counted apart; the vault holds
  no bond, D18); Mint's orders not yet applied in Token are deposits in flight.
- **Mints and burns**: no mint in Mint without a matching finalized deposit; no applied mint order in Token without
  the same order in Mint; Mint not in `mismatch` (a `mismatch` is a failure: two distinct honest relayers then pause
  Token fully and renew the full pause every 72 hours, [§3.3](#33-what-is-not-protected) item 33); no Custody record without the same
  Token burn request (the `Burn` path of [§5.6.2](#562-withdrawal-records)); no claimed withdrawal id
  without a Custody record with the same hash; queued claims on the vault match Custody records. The mints checked reach up to
  Mint's own highest minted id + 1, the highest first; a record found good at depth is not read again; an id read
  without a record less than 2 minutes ago counts as read when a run's time budget ends (revision 9.12). So a slow node still
  completes a run, and sees a forged mint in such a gap at most 2 minutes later. A mint record that has left Mint and is missing from
  a complete archive is compared by its order with the relayer's own deposit (recipient, net + fee + conversion =
  amount, `maxCsPrice`): the order Mint holds, else the one of Mint's history; a difference is the critical failure
  `mint-hash`. While neither can be read the run is not complete, with the alarm `mint-unverified`. Only a mint from
  before the relayer's watchdog first read Mint (its lowest id then not minted, kept in its records) may stay
  `mint-unverified` alone: else a new relayer could never sign (revision 9.20).
- **A source that lags** (revision 9.20): Mint takes up to 4,096 ids above the vault view, more than the 1,024 the
  watchdog takes off I1 for the applied mints of deposits its finalized block does not show yet. When there are more
  than that, or Mint no longer holds their orders, I1 is neither a failure nor holding in that run, which is not
  complete. Ids of no deposit still fail as `mint-beyond-deposits` once the source would show them.
- **`EXCHANGE`** (I23): `EXCHANGE` balance in Token = Σ credits recorded in Token and not yet applied in
  Exchange + Σ credits applied in Exchange still unspent within the call (always 0 between calls) + Σ
  debits recorded in Exchange and not yet applied in Token; every applied debit matches an Exchange record. Token keeps
  no applied debit, so the relayer folds Exchange's records as the `debits` channel does ([§7.11](#711-channel-checksums))
  and compares with Token's end: a difference is the critical failure `debit-record-differs` (revision 9.12). Without it `T`
  colluders could pay themselves a user's open credit with a false `ExchangeDebits` and only a checksum alarm would show it.
- **Copies**: the vault and the nine copies at the same signer-set nonce; alarm after 1 hour of lag, pause
  after 24 hours (relayer setting); a member of Bonds' copy without a bond (`unbonded`) pauses at once. Keys
  Bonds has not bound (`unboundKeys`, H1) are a critical alarm, and pause from `T` of them on (revision 9.12).
- **A slashed member still in the set** (revision 9.12) is listed `unbonded` until Registry applies its `Slashed`. It is an
  alarm (`slashed-member-in-set`) and no failure while its slash matches Custody's record, is younger than 24 hours
  and such members are fewer than `T` of the copy; a slash not judged yet leaves the run not complete. When `unbonded` is the only failure of
  a complete run, the `Slashed` of a matched slash is signed all the same. Else a genuine slash would stop the bridge, and
  the stop would keep the member in the set for good.
- **Records**: no refused debit range open in Token (a shortfall; its way out is in [§3.3](#33-what-is-not-protected)
  item 28; once the range has applied, the counter that stays is an alarm for 7 days). A source record not relayed for the relay SLA (false
  claims and mint orders included) is an **alarm only**, critical after 24 hours (revision 9.12): lateness loses no money,
  a pause does not cure it and outsiders can cause it. The cost: when a majority withholds certificates, users go on using a
  bridge that delivers late until people react. An `off` flag change unrelayed when its entry is about to be evicted (flags off for 30 days
  are evicted, Task 8 ruling) raises an alarm.
- **Slashes**: every false-claim record in Custody has its `FalseClaim` applied in Bonds within the relay SLA (an
  alarm otherwise, with the evidence: a withheld slash, [§3.3](#33-what-is-not-protected) item 25). **Reverse check**
  (revision 9.7, review H-1; `fabricated-slash`): every Bonds slash made from a `FalseClaim` (`getSlash` shows its
  `falseId`) has the same record (signer, withdrawal id, claim hash, prover, time) in Custody, or, once Custody has
  evicted that `falseId`, in the relayer's archive checked by replay ([§7.10](#710-certificates-and-relays); revision
  9.8, review N-2). Only a slash with a matching record in **neither** is a **failure** (a fabricated `FalseClaim`,
  item 38): the vault and Token are paused, the evidence is published, and the relayer never votes or signs `uphold`
  for that slash. The eviction of a genuine record never fires the check: an evicted `falseId` is read from the
  archive, and a relayer whose archive lacks it replays Custody (or checks a peer's copy by replay) before deciding;
  until the replay answers, the check waits and raises no alarm. The same rule decides the `uphold` vote.
- **Held vault views** (revision 9.12): the `VaultView` that Token, Mint and Bonds hold, against the own vault at that
  hour; a difference is the critical alarm `vault-view-differs` and pauses nothing.
- **Own bond** (revision 9.12): the critical alarm `bond-withdrawable` stands while this relayer's bond has its `BondClear` and is
  still in Bonds, where a majority can still slash it ([§3.3](#33-what-is-not-protected) item 38).
- **Unlocked members**: a member of Bonds' copy whose bond is inert is listed `unbonded` (revision 9.7) and pauses.
- **Genesis**: the ten contracts answer the same `getGenesis()` hash.
- **Applied against issued** (revision 9.23; `applied-differs`, critical): no target applied what its source never
  issued. On `mintOrders` (Mint → Token), `credits` (Token → Exchange) and `payouts` (Rewards → Exchange) the source's
  end of the channel ([§7.11](#711-channel-checksums)), less the terms of the records issued and not yet applied, is
  the target's: `expected = source.acc − Σ term(issued, not applied) = target.acc` (mod 2^256). The target's end is
  read first, then the source's: with equal counts and equal sums no more is read. Else (also with equal counts and
  other sums: a record the source never made counts in the place of one on its way) the applied ids
  are read at the target (all below its watermark or window, and those it says above) and the records on their way at
  the source. An order that left Mint is read from the relayer's records or archive. Rewards shows only the parts of the
  epoch it closed last: while it shows a part not yet delivered the relayer reads it every run and uses what it read
  then; it keeps the term for later only once two readings a confirmation depth apart gave the same, with no new
  uncertain block between, and drops it when a replaced block may have held it (first read within `proofDepth` of an
  uncertain block not more than `proofDepth` behind the head, or within `proofDepth` of the last run before a new
  mark). A dropped term is unverified, never a proof. So is the term of a part whose epoch Exchange closed with parts
  received or whose record there is gone (only a record that shows no part received keeps it: nobody can say of the
  others whether they were paid); all kept terms are dropped when counts and sums agree. A part that expired unpaid is
  therefore one never seen. Counts that do not add up are not
  a failure: the reads are made again, three times, after which the run is not complete. More `payouts` parts on their
  way than the two counts allow is a difference (Exchange applied a part that was never issued). Fewer, because this
  relayer never saw a part, is the alarm `payouts-unverified` and no failure; once the same parts have been missing
  for four epochs none of them can be received any more (§5.7.4), and what the ends differ by is set aside, so that
  everything after it is judged; `payouts-unverified` then stays, with the number of parts and their sum, until the
  operator accepts exactly those. **What a set-aside gap can hide:** false parts applied before it was set aside, among
  parts the relayer never saw (their number is the gap's, their sum is not the parts'); only the operator's own check of
  that number and sum against Rewards can tell. A run without the clock of the epochs keeps nothing of the parts on
  their way and cannot compare while there are some: it is not complete, unless more was received than issued, which
  needs no clock. **Copies of the signer set** (revision 9.24): Registry makes every set, and each copy is compared whole with
  Registry's own set **at the copy's nonce**. A nonce above Registry's latest is a set it never made; at the latest the
  copy is compared with it; behind it with `getSignerSet(nonce)`, one read per distinct nonce, none while every copy is
  at the latest. Registry is read after all the copies, so that a rotation between the reads leaves a copy behind it and
  never ahead. A copy that is only behind, holding a set Registry made, is `copy-lag` and nothing here. What differs
  stands until that copy holds a set Registry made, or the operator accepts it: the difference is named by the copy,
  its nonce and its members, none of which changes when Registry moves on; another false set, or the same members at
  another nonce, fails again. Registry keeps the last 64 sets in full and the hashes of the 256 before them (§5.3): of
  those the `SignerSet` hash is rebuilt from the copy's nonce and members (`freezeFounders` from nonce 1, no founder to
  add) and compared. Only a copy at a nonce of which Registry keeps neither is the alarm `applied-unverified`, which
  clears nothing already suspected or failed. If Registry cannot be read, or shows no set while a copy is past the first, the run is
  not complete. Copies at the same nonce are also compared with one another, which is what remains when Registry cannot
  say; an accepted copy is left out of that. **A channel, or the
  copies, fail once they have differed, by whatever amounts or words, for one confirmation depth** from the first sight
  and are seen differing then; until then, the run is not complete. The wait ends only with a difference of zero (for
  the copies: a reading of all of them that shows none), an acceptance, or, before the failure, a replaced block; a
  failure stands while its comparison cannot be made. When it can no longer be made at all (`payouts` with a part never
  seen, not a reading that failed), the first sight counts by itself: with no replaced block it stands after its depth,
  fails and can be accepted; reached by one it is dropped, and `payouts-unverified` stays. The operator can accept a difference only once that very value
  has stood a depth. An id is believed by its own first sight: read as differing again a depth later, or, when it can
  no longer be read (the target's hash overwritten, the source's record kept nowhere), with a depth passed and no
  replaced block since the first sight; a replaced block reaching an id that cannot be read makes it
  `applied-unverified` instead. It is an accumulator of sums: colluders who choose many records together can
  forge it, and it does not say which record is false, so on `mintOrders` and `credits` **the ids are compared one by
  one** beside it: for every id applied and still held by `getApplied` of Token or Exchange
  ([§7.11](#711-channel-checksums)) the hash must be that of what the source issued under the id, read from the source
  or, when it no longer keeps the record, from the relayer's archive. The target is read before the source; a mismatch
  is read again and names the id in the finding. Verified ids are not read again, except those
  a replaced block may have changed (as for the payout terms). An id that can no longer be compared (overwritten after
  more than 256 later applications, or its source record kept nowhere) is the alarm `applied-unverified`, once for the
  stretch and never a failure: the sums still count it, though a false pair made to keep a sum is not seen there. An acceptance covers the difference and the ids found, not a later
  one. `checkOrders` (an applied order Mint never had) stays.
- **Channels** ([§7.11](#711-channel-checksums)): every source end and its target ends aligned. A mismatch or
  lag raises an **alarm only**: it is not a failure that pauses (I29), the applied-against-issued rule above excepted.

**Failed, or not complete** (revision 9.12). A check that cannot read, or does not finish in its time, has not failed: it
pauses nothing, but the relayer signs only what it signs while the watchdog fails (below), and after 1 hour raises the
critical alarm `watchdog-blind`. Checks that only alarm do not hold signing back.
- What rests on two readings that are not one view (two contracts, or Credits and Polygon) fails only if it still
  stands one confirmation depth later; the state of one contract (Mint's `mismatch`, shortfalls, `unbonded`, the genesis) is
  judged at once.
- Credits is compared with Polygon at a finalized block newer than the Credits time of the first sight, since a source that lags shows the
  vault's past. A finalized block more than 10 seconds newer than the node's last block is replaced by its newest ancestor within that
  limit, at most 2 minutes back; further than that the run is not complete. A mint beyond the deposits for 5 minutes
  with the source still behind is not complete either, never a pause.
- While a suspicion against Polygon is open, no withdrawal is signed and no migration claim submitted, nor is a raise of the vault's cap or a migration signed
  (`withdrawals-held`); all else is.

**The money lane and its gate** (revision 9.19). Until now one loop did everything: read, run the watchdog, then every step. A
conversion waits for that loop at each hop. The relayer now runs three loops, and the watchdog stays the gate of
all signing:

- the **guard**: Refresh, the watchdog, the pauses. It never waits for another loop;
- the **money lane**: deposits, mint orders, burns, debits, credits, the vault's claims, and the pipeline that collects and sends;
- the **slow loop**: everything else. It works under the same verdict and the same rules as the lane.

A **verdict** is what one finished run of the guard leaves: the head `H` of the Credits node and the finalized Polygon block it read,
the values it read there, whether the watchdog passed, and the instant `t` at which its reading **began** (the
relayer's monotonic clock). It is published whole, once the watchdog has finished, and never changed. A run that did not finish leaves none.
A signature is made only when all of this holds **at the moment of signing**:

1. there is a verdict, it has not been revoked, and it is at most **60 seconds** old, counted from `t`;
2. the fact is in a Credits block at most `H − creditsConfirmations`, or at or below the verdict's finalized Polygon block.
   The lane may read a newer head to learn that the node is still in sync and no block became uncertain; a newer head
   **never** raises `H`;
3. the node is in sync and no block is uncertain within `proofDepth` ([§7.4](#74-withdrawal-loop) step 2);
4. the type may be signed under that verdict: all of them when the watchdog passed, only what this section allows when it failed or was not complete;
5. every rule of [§7.10](#710-certificates-and-relays) for that type holds.

A verdict is **revoked at once**, before the pause is sent and without waiting for any step, when a running watchdog finds its
first failure, when a run of the guard fails to read or does not finish within 60 seconds, when any loop reads a
head below `H` or an uncertain block, and when the relayer stops being a member. Revoking excludes signing: a signature is made either wholly before
it or not at all. After it nothing is signed until the guard publishes a new verdict. A failed watchdog publishes one
too, as failed, under which only `Burn`, `SignerSet` and what lowers risk are signed, as before.

A step signs under the verdict it began with, with that verdict's values. When a newer one is published meanwhile it may go on,
while its own is at most 60 seconds old, nothing was revoked in between, and every verdict since allows at least as much; the
type must be allowed under both. After a restart, or when a stored certificate is queued again, nobody has judged the risk of a
decision anew: it is then signed only under a verdict that passed. USDC leaves the vault (claims, payments of its queue) only under a verdict
that passed, with no open suspicion, on every path.

So a new run of the watchdog does not stop the lane while it runs, and nothing is signed that the last finished run did not cover. Sending
a certificate that already has its signatures, collecting and publishing need no verdict, as before.

**Incidents that stay on chain** (revision 9.12). A false record, once proven, stays for good, and its check would fail for
ever, even after the colluders are gone. An operator may accept one finding with `relayer ctl accept-incident <check> <id>`:
exactly that check, id and content, in that relayer's store only; a changed or new finding fails again, and an alarm
stands meanwhile. Only `burn-record-differs`, `mint-hash`, `fabricated-slash`, `debit-record-differs`, `applied-differs`
(the difference of one of its three channels, not of the signer sets) and, once the claim is paid and I1
holds, `unknown-claim` can be accepted: never one that clears by itself or where money is missing now. No pause ends by it, and an
accepted false burn record is never signed.

On any failure: pause the vault and Token (Custody and Bonds have no pause since revision 9.6), publish the evidence, and stop signing claims above
the paused rule and every certificate except `Burn`, `SignerSet`, the risk-lowering ones (M8) and the two exceptions above and in
[§7.3](#73-deposit-loop) step 5. Until
its `Burn` is certified, a burner holds only Token's burn request, which the watchdog and the reserve's
reimbursement rule count ([§8.8](#88-slashing-by-proof)).

### 7.6 State digests

(M7) Every hour each contract takes a snapshot of its digest values at its first call of the hour: Token
(`totalSupply`, `nextWithdrawalId`, `mintedBelow` of the applied orders, `nextCreditId`, next debit to apply,
`EXCHANGE` balance, copy nonce), Custody (`nextWithdrawalId`, number of folds, `nextFalseId`, copy nonce), Exchange (`nextDebitId`,
ask escrow, Σ CS claims, CS dust, Σ reward pots, held band `ref`, copy nonce: 7 values, 15 words with its four channel ends), Registry (signer-set nonce, `Active` count),
Attest, Tally, Rewards and Gov (copy nonce), Bonds (bond total, unbound deposits, reserve, next slash id, copy nonce), Mint (`mintedBelow`,
`nextOrderId` = highest minted id + 1, `mismatch` 1/0, copy nonce). **Channel words** (owner decision 2026-12-11): after these existing values, each
snapshot appends, for every channel end the contract holds ([§7.11](#711-channel-checksums)), in the order of
the channel table, one 32-byte word for its `count` and one for its `acc`. Each relayer submits to Tally, for
the **previous** period only and only after it has ended (L3), `keccak256` of the 32-byte words: period; then,
for **Token, Custody, Exchange, Registry, Attest, Tally, Gov, Bonds, Mint and Rewards** in that order (the contract ids of
the plan, revisions 9.6 and 9.9), the words of each contract's
latest snapshot with period ≤ the digest period (a contract without one contributes as many zero words as
its snapshot has); then the vault values at the finalized block with the greatest timestamp ≤ period start
(`userUsdc` units, `nextDepositId`, `cap` units, `dailyCap` units, vault signer nonce, `withdrawOnly`) and
`invariantOk`. (The values of Custody, Exchange and Bonds are corrected in revision 9.12.) Every value is one 32-byte big-endian word (amounts in 10⁻⁶ units, booleans 1/0); a channel
`acc` is its 256-bit value, big-endian. It publishes the clear values, plus the POL balance of its Polygon wallet and of its
submitter account (D13). Tally counts the digests ([§5.9.2](#592-tally)).

In the same loop each relayer calls `deliverCs` on Exchange, up to 16 per cycle, oldest first, so that CS reach the
wallet they are for without a `claimCs` of its owner (revision 9.34; P4, R4). A **depositor's** claim goes first, by its
own turn, as soon as the conversion credit is applied, whatever CS the wallet holds. **Every other** claim of at least
0.1 CS (bought CS, cancelled asks, rewards) is due once nothing was credited to it or delivered from it for 1 minute, so
that the credits of one batch give one delivery and a wallet that collects by itself is not raced; a claim below 0.1 CS
is due after 30 days, one below 0.001 CS never. **Room in the table** (revision 9.21): a buy or a conversion opens a
claim only while the table holds fewer than 768, so from 128 claims up relayers also deliver claims below 0.1 CS
younger than 30 days, oldest first and within the same 16, until the table is below 128 again (revision 9.27; 512
before). One of these credited or partly delivered less than 10 minutes ago is left alone, except from 256 claims up.
The queue of depositors has no limit of its own (revision 9.31): it holds at most the 1,024 wallets with a claim and the
depositors of the 256 credits of Exchange's window, and drops one only when its claim is gone.
The turns are those of `deliverCs` (§7.10), by the wallet and the time the claim is untouched since, and the claim is
read again before it is sent. That read does not show a call that is not sealed yet, so of the claims whose turn has
come a relayer sends the longest due first, and not the oldest (revision 9.29; a depositor's claims likewise): its own
before those it covers for another, which a relayer that is down or behind leaves to it. A step is cut after 20 s
(revision 9.29): a relayer first sends for the depositors whose turn has come, reading and sending one after the other,
then gives a turn to those that have none (their credits read by `getCertsDone`), then sweeps. Each part takes on no
claim after its share of the time (the sends 10 s while other work waits, the looks 12 s, or 2 s after the sends if those ran over, the sweep 15 s), and always
takes on its first. A claim whose delivery was refused backs off (10 minutes, 1 hour, a day; the wait is of that claim: one that has changed since does not keep it) and goes after those never
tried, so that claims nobody can deliver hold nobody's place. Each delivery costs the relayer that sends it about
0.02 CS, and nobody refunds it: the relayers pay it for every claim of 0.1 CS or more that its owner has not collected
within the minute. The two thresholds leave a table at rest below 128 room for a wave of 600 new claims below 768.

In the same loop each relayer submits every signed vault update that has reached its signatures and is not
applied yet, after a random delay of 0–120 s; the gas pool refunds the first submitter (D13). It also
triggers Token's hourly buyback slice early in each hour (any call to Token does it) and `closeAccounting`
after each epoch end.

**Which vault action is signed** (revision 9.12). The vault counts one nonce per kind of action, and not Gov's `seq`: an action it can
never take, or one Gov has evicted, must not stop the kind. At the vault's next nonce relayers sign the first approved action,
by `seq`, after the last one the vault's events show applied, that the vault would take now; one it would not take
raises `vault-action-unusable`. A signed message that is no longer that one gives way to it, so that signatures do not split; the vault
takes one per nonce. Exception: while that action is withheld because it does not lower risk (the watchdog fails, or a suspicion is open),
the first later one that lowers risk is signed. The cost: the raise in front of it is then passed over and must be voted again.

### 7.7 Code verification

1. **Admitted versions.** The relayer is published as source with reproducible builds; the hash of each
   release is admitted by governance and reaches Registry, Attest and Tally by `Decision`. Attestations,
   digests and applications carry the version hash, and these contracts refuse unadmitted versions;
   certificates carry none (their signatures are checked, not their software). A retired version stays
   valid for 14 days. An urgent version is admitted immediately when more than half of active relayers vote
   yes and `T` of them already run it (L7). This coordinates upgrades; it does not prove what runs.
2. **Consensus on outputs.** Honest relayers compute the same data from the same chains; certificates need
   `T` or more identical signatures and Tally compares digests.
3. **Automatic consequences.** Divergence of digests in 3 of the last 24 digest periods (condition and
   report attestations only lower participation, finding 1b), or more than 3 orphan marks in 7 days →
   `Inactive` until back in line. A relayer made `Inactive` by divergence keeps its pause right and stays in
   the vault signer set for 7 days (M7). No slashing without proof.
4. **Later option.** Remote attestation of the binary on TEE hardware (Intel TDX, AMD SEV).

### 7.8 Keys

- Keys never appear in code, repositories or logs. Files mode `0600`, owned by the relayer user.
- A relayer's operator manages **two wallets**, one per chain; the software adds one key of its own (D14).
  They are kept apart so that a compromised server cannot take the bond or the rewards:

  | Key or wallet | Chain | Holds | Where | Used for |
  |---|---|---|---|---|
  | Node wallet | Credits | pays the 100,000 CS bond to Bonds (every relayer, D18); a little CS for fees (≈ 0.02 CS per transaction); receives the ≥ 500,000 CS of 1-year delegations | relayer server (it is the node's key) | registering, attestations, digests, votes, certificate submissions, pause; rotating the key, changing `csReturn` and leaving only with the Polygon wallet's signature |
  | CS return address (`csReturn`) | Credits | receives the CS bond back and the owner share of rewards | offline, any non-contract Credits wallet | chosen in `Bind`, signed by the Polygon wallet (D15); never signs anything for the relayer |
  | Polygon wallet (`evmWallet`) | Polygon | a few cents of POL; no bond (D18) | the operator's own device, not the server; an ordinary key-held account (F15) | signing `Bind` and `Leave`; `setSubmitter` |
  | Submitter account | Polygon | a little POL, refilled by the gas refunds | relayer server | sending signed updates to the vault; refunded from the gas pool (F6) |
  | Polygon signing key (`evmSigner`) | Polygon | nothing | relayer server, generated by the software | EIP-712 signatures only: claims, signer sets, caps, pause, gas parameters, **Credits certificates**; signing costs nothing |

- The Polygon signing key MUST NOT hold funds and MUST differ from the Polygon wallet.
- Submitting signed messages to the vault and certificates to Credits is open to anyone; the gas pool
  refunds only a relayer's Polygon wallet or its registered submitter (D13, F6). Credits relays are paid by
  the submitting relayer (Q8, decided 2026-12-11). Claims are always paid by the user.
- Losing the Polygon wallet's key means the relayer can no longer leave or change `csReturn`: keep it
  backed up (F15).
- The node wallet is the node's key and is on the server: a thief of the server can act as the relayer but
  cannot leave, rotate the key, change `csReturn` or take bonds and rewards (D15, [§3.2](#32-what-is-protected)).
- **Rotating the signing key** (revision 9.13). The relayer signs with one key. It goes on with the former one until the
  Credits contracts and the vault hold the set with the new key, and only then restarts with that: a contract takes
  only signatures of its own copy. From then on it signs again, with the present key and over the same recorded data,
  each certificate not yet settled, each message the vault still waits for (its signer set included) and each unpaid
  claim (§7.4 step 5). What a former key of its Registry record signed is no trace of a lost store (§7.9).
- **What an operator needs** (D14, D18): a full node that was a real trusted signer in the last 30 days,
  with a public node API for the full-node check; on Credits, the node wallet with the 100,000 CS bond, a
  little CS for fees and at least 500,000 CS of one-year delegations received; on Polygon, a wallet with a
  few cents of POL. After activation, also the community vote.

### 7.9 Restarts

On start: reload cursors; re-read every withdrawal signed in the last 24 hours and check the published file
matches the stored hash and that its Credits block is still in the chain; re-check pending certificates
against `getCertDone`. A crash between storing and sending repeats the same data, which the contracts treat
as a duplicate (`done`).

**A lost or rolled-back store** (revision 9.12) could sign other data for a key already signed. Before a first signature the relayer looks in its
own publish directory and keeps a signature found there. The mark `store-lost`, set when it finds a trace of its signer that the store lacks, or by
the operator, stays in the store: with it every first signature also asks the own public URL and Registry's posts, and waits
while they do not answer.

### 7.10 Certificates and relays

**Relayer rules of revision 9.10.** A relayer collects a **majority** (not `T`) of signatures of the current set before it submits a
`SignerSet` to the vault or to a copy (C-3); it signs `Mint` with `maxCsPrice = min(the deposit's, 10^12)` (C-1, §7.3 step 3); it collects
for a kind-12 or `bond` `Decision` to Bonds every signature it can (Bonds' bar counts the ex-members at stake, C-2) and treats
`signature` there as "wait for more signers", not as final.

**Rule of revision 9.12: a range of debits.** An `ExchangeDebits` range starts at Token's next debit id and closes at 64 ids, at a payload of
4,096 B, or at the last debit made within 30 seconds of its first; it is signed once that time is deep. It is a function of
on-chain ids and times only, and the same constants in every relayer, since two ways to cut a range would split the signatures and stop the
strict channel for good.

**What a relayer signs.** For each certificate type of [§5.4](#54-certificates) the relayer watches the
source: Mint's mint records, mint orders, orphan flag and participation; Token's burn requests, credit records
and unfounded flag; Custody's false-claim records; Bonds' slash records and exits; Exchange's debit records and day
accumulator; Registry's recorded sets and record changes; Attest's condition days, flags and participation; Tally's
vote outcomes and flags; Rewards' payout parts and participation flags; Gov's executed decisions and band parameters; Polygon for `Mint`,
`VaultView` and the paid claims behind `BondClear`; the node API for `Payees`. It signs a fact only when its own
reading confirms it at a block at least `creditsConfirmations` deep (Credits) or finalized (Polygon), and
never two different facts for one key (`signedCerts`). A `RelayerFlag`, a `FalseClaim`, a `Slashed`, a
`VoteOutcome`, a `Burn`, a `Participation`, a `BandDay`, a `BondClear` and every `RelayerStatus` are signed only
when the fact is true in the relayer's own reading, which is what makes the majority threshold mean something. The rule "never two different facts for one
key" needs every fact to be a function of on-chain values; `BondClear` and `BandDay` are defined so since revision 9.7
([§5.4](#54-certificates)), so honest signers never split. **A derived fact is re-derived from its
inputs** (M2): before signing a fact that a contract computed from certified inputs (an eligibility, a low
participation flag, a payout, a band, a bond clearance), the relayer recomputes it from the source records it can
read (Mint's mint records, Tally's digests, Attest's tallies, Exchange's fills, Custody's records and the vault's
paid claims), not from the deriving contract's state. **The re-derivation has three answers** (revision 9.12): it agrees, and the fact is
signed; it contradicts the source, and the fact is never signed and an alarm is raised; the inputs are not at hand (a failed read, a
period this relayer did not see), and it is not signed for now. Where no getter can ever show the inputs (a `VoteOutcome` after the
decision, Tally's divergence flag, whether a pause was declared unfounded, `Participation` of Attest and of the digests), the source record at depth
and every necessary condition that can be read are enough, else these facts would never be carried; an `off` of the participation or orphan flag is
signed unless the inputs contradict it. The cost: a bug in that one contract would be certified instead of stopped. A `Slashed` is signed only if Bonds holds that slash record
(H5); a `FalseClaim` only if Custody holds that false-claim record and a `MintOrder` only if Mint holds that order,
or, once the source has evicted it, from the relayer's archive checked by replay (below; revision 9.7, reviews H-3 and
M-2); a
`SignerSet` only if every member's key in it is bound in Bonds to that node wallet or already replaced by that
member's key in a later recorded set, after relaying any missing `Bind` from Registry's `getBind` (H1, N5).

**A set with an unbound key** (revision 9.12). Refusing such a set for ever would stop every later one, since the nonces are strict, and
`slashUnbound` needs the set applied. So it is signed in two cases:
- a later recorded set, itself signable, ends that key, and the sets up to it already have a majority of signatures each: they
  then go out back to back;
- 6 hours have passed since Registry recorded it, on the contract clock, and fewer than `T` of its keys are unbound (critical alarm
  `set-grace-key`). The time is a constant, below the 24 hours after which a lagging copy pauses. A key Bonds could not be read for starts
  no such time. The cost is in [§3.3](#33-what-is-not-protected) item 30.

**Archive** (C1). Each relayer stores every burn request, credit record, debit record, mint order, false-claim
record and band-day accumulator at first sight and serves them to peers. Since revision 9.6 Token and Exchange keep
no roots ([§3.3](#33-what-is-not-protected) item 37), and Mint and Custody keep their orders and false claims only in
a window: a record evicted from the source is certified from the archive only after checking it by **re-executing the
source contract's deployed byte code**; a peer's archived record is accepted only if that replay gives the same
record. Relayers poll the sources every Credits block, so with no throttle (N2) a burst is archived as it happens; a
burst of more than 512 records inside one block exists only in the call history and is certified from the replay
alone ([§3.3](#33-what-is-not-protected) item 39).

**Replay** (revision 9.7, review M-3). The replay that C1 rests on is specified as follows:
- **Byte code.** The contract's classes from `SmartContractGet`, accepted only if they equal the reproducible build
  of its pointer source ([§5.15](#515-size-budgets-and-deploy)).
- **Executor.** The community contract executor at the version the node pins, run as the relayer's own child process
  with the pinned JDK and executor stubs of §5.15 and no network. It is started in its module form (executor-community-4 and
  later) and confined; the confinement needs Linux 6.7 (Landlock ABI 4), and on an older kernel no executor starts unless
  the operator allows it unconfined (revision 9.12).
- **Inputs.** From the operator's own full node: every transaction to the contract in chain order, failed ones
  included (a failed call fails identically and keeps the state), each with its source, method, arguments, amount,
  user data and block time; `payable` transfers included.
- **Start.** From the deploy, or from the relayer's own checkpoint of the replayed state (every 1,000 transactions).
  A checkpoint is accepted only if its snapshot words equal the contract's hourly snapshot of that hour
  ([§7.6](#76-state-digests)), which the digest already makes common to the relayers.
- **Confirmation.** A replayed record is certified only once a snapshot of the contract of a later hour equals the
  replayed state's, and a contract takes its snapshot at its first call of an hour. Token and Exchange have
  `register()` for an hour without a call ([§5.5.2](#552-ledger-holders-and-the-exchange-account), [§5.7](#57-exchange)).
  - Mint has no such call: its orders are made by relayers' own calls, so a replay of Mint waits for the next mint or relay; more than 1,024 mints in one hour followed by none is not reachable in practice.
  - Custody has no such call: a replay of its false claims waits for Custody's next call; more than 256 false claims in one hour followed by no call is not reachable in practice.
- **Disagreement.** A replayed record that differs from the source's kept records, from a snapshot or from an
  archived copy of its own is the critical alarm `rebuild-mismatch`; nothing is certified from it. A **peer's** copy that differs
  is refused with an alarm and the replay stands (revision 9.12): the own node confirms the replay, and a peer could otherwise
  block it. The two executors are kept
  identical by the parity gates of [§12](#12-test-plan); a relayer does not run both.
- **Time.** A replay must finish within the relay SLA (1 hour) for a burst; the checkpoints keep it to the
  transactions since the last checkpoint. The API this needs is TO VERIFY ([§13.2](#132-to-verify) item 22).

**Exchange of signatures.** Each relayer publishes its signature at
`<signatureUrl>/<chainId>/<registry>/certs/<type>/<key>.json` and polls the other members' URLs. If a peer is
unreachable for 2 minutes, the relayer also posts its own signature on chain with Registry's `post(type, key,
sigHex)`, which stores nothing: peers read it from the transaction history of Registry (TO VERIFY,
[§13.2](#132-to-verify) item 19). Registry checks only the form of the call (the type name is 1–32 ASCII letters), so a reader skips a post whose type, key or signature it does not take. It posts too while it cannot read its **own** files back through its public URL, for every certificate
still queued, since then its signatures reach nobody (revision 9.12). Mints and every other certificate thus never depend on HTTPS alone.

**Submission.** With enough signatures of members of the target's copy, a relayer submits `relay` (or
`mint`) unless `getCertDone` already shows it applied; a `done` answer is
success. Order: each new signer set first, to the vault and the nine copies; then the certificates whose key
is strict (`Burn`, `ExchangeDebits`) in order; then the others (`MintOrder` is window-keyed and `FalseClaim` keyed by a
done-set; neither needs an order). Credits fees (≈ 0.02 CS per relay) are paid
by the submitter, not refunded (Q8).

- **Turns** (revision 9.12; replaces the random delay of 0–60 s). The members of the target's copy, in signer order, start at a place given by a
  hash of the certificate and the target. The first sends at once, the one at distance `d` after `min(d, 4)` × 15 s, from distance 4 on plus a random 0–60 s,
  each only if `getCertDone` still shows nothing. The time counts from the moment the target can take the certificate
  (revision 9.17): on a strict channel when the id before it is applied, for a mint order or a debit when its window is
  open, and not while the target is paused. Counted from the signatures, the turns of a queued certificate were over
  before it could be sent, and all relayers sent it together. On a strict channel (`Burn`, `ExchangeDebits`) the place
  is given by the run of 16 consecutive ids the certificate belongs to (`floor(id / 16)`), not by its own id: the
  relayer that sent an id is then the first for the next one and sends it as soon as the one before is applied; with
  a place of its own for every id the channel moved one id a cycle. A refused or lost relay moves the start on by one. It is an order among honest
  relayers, so that one pays and not all; none relies on another having sent. Vault updates keep their random delay
  ([§7.6](#76-state-digests)).
- **Groups** (revision 9.19). `Mint`, `MintOrder`, `Burn`, `ExchangeCredit` and `ExchangeDebits` take their place by the group `floor(id / 16)`.
  The group gives the order of the relayers; for the windowed types (`Mint`, `MintOrder`, `ExchangeCredit`) the time runs for each
  certificate from when it is ready and the target can take it, so that a steady flow of new ids does not bring everybody's turn at once.
  A relayer sends all those that are due to it in one call
  ([§5.4](#54-certificates)), lowest id first, and **never waits to fill a batch**: one ready certificate goes alone. A call may join
  several groups when it is this relayer's turn for each. It keeps to 16 entries, 64 signatures and 19,000 characters. On a strict channel it holds consecutive
  ids from the target's next one, and one call is in flight at a time.
- **After a batch.** `getCertsDone` at depth says which keys are applied, whatever the answer was. `later`, `order`, `limit` and `blocked` are sent again
  when they can be taken, as the target's state shows, with no back-off. A batch that fails as a whole is sent again one certificate at a
  time, and one that is refused by itself stays single from then on, so that a bad one never holds back the others.
- **Signatures sent.** A certificate goes with exactly its threshold, but **a mint goes with every signature collected**, as far as the
  call has room after each entry has its `T`: each counts for participation at once and needs no report. The relayer does not wait for more than `T`. A member whose signature was
  not in the mint reports it with `reportMany`, up to 16 ids a call, within the 10 minutes of [§5.5b](#55b-mint).
- **`deliverCs`** (revision 9.19; replaces the random delay of up to 60 s): the turns above, by the hash of the wallet and of the claim's credit, at
  Exchange. It carries one emitted transfer, so it is never batched.
- **Parked lists** (revision 9.19). At each parking every relayer reads `getParked`, checks the list against the root at depth, stores it and
  serves it; it follows the later `unpark` calls so that the list, with its taken leaves, always gives the root Token shows. A list it missed comes
  from a peer, accepted only if it gives that root, or from the replay.
  A bucket Token shows no more (a replaced block, a node that is behind) is no longer served, but its list and take-backs stay stored.
  A wallet finds its leaves in `parked/index/<xyz>.json`, one of 4,096 parts named by the first three hex digits of its 32-byte key, so that a
  take-back rewrites one small file; `parked/index.json` names the buckets served, so that "nothing parked" is told from "not known here".
- **Several at once** (revision 9.12). A node wallet has up to 8 transactions in flight (a setting, at most 32) and two places kept free: one for the reads
  Token's emergency pause needs and one for the pause itself. Signer sets go alone to a target, and the strict channels
  one call at a time (a batch since revision 9.19).
- **Inner ids** (revision 9.12). The relayer uses only multiples of 16, stored with the call before it is sent. The node accepts gaps and refuses an id more
  than 1,024 below the highest used; a wallet program takes the last id plus one and so does not collide.
- **Wallet hold** (revision 9.12). The operator can take the node wallet for 30 minutes (at most 4 hours): the relayer sends nothing from it
  meanwhile but Token's emergency pause, with an id at least 64 above the last. Signing, publishing, the watchdog and everything on Polygon go on.
- **A refused call gives no reason** (measured, [§13.1](#131-verified); revision 9.12). The node answers that the call failed and not why; only returned
  answers (`applied`, `pending`, `received`, `late`, `limit`) can be read. So the relayer checks beforehand all it can read, and no rule
  depends on the text of a refusal: "treats `signature` as ..." above means a refused relay of such a decision.

**Liveness.** A certificate at `T` is blocked only by `N − T + 1` silent relayers (a majority for N ≤ 13,
who could block governance anyway); one at a majority by `N − floor(N/2)`. While a relay is withheld:

| Withheld | Effect | What still works |
|---|---|---|
| `Mint` or `MintOrder` (both at `T`, the same `N − T + 1` silent relayers) | deposits wait in Mint or between Mint and Token | everything else; nothing is minted wrongly |
| `Burn` (a majority: blocked by `ceil(N/2)` silent relayers from N = 14, e.g. 7 of 14, instead of `N − T + 1`, N10) | withdrawals wait after the burn (the csUSDC are already burnt in Token) | withholding claim signatures had the same effect before |
| `ExchangeCredit` (a majority since 9.3: blocked by `ceil(N/2)` silent relayers from N = 14, e.g. 7 of 14, instead of `N − T + 1`, R2) | a buy, conversion or slice waits in `EXCHANGE`; once 1,024 credits are open `toExchange` answers `limit` and mints skip the conversion | the user's other csUSDC; mints at `T` |
| `ExchangeDebits` | makers' proceeds and unspent rests wait in `EXCHANGE` | the book; cancels return CS directly |
| `SignerSet` to a copy | that copy lags ([§5.3](#53-signer-set-copies-and-thresholds)) | the others |
| `FalseClaim` (a majority: withheld by `ceil(N/2)` silent relayers, so by a signing coalition for N ≤ 14) | the proven signer's bond is not confiscated ([§3.3](#33-what-is-not-protected) item 25) | the public record in Custody; the bond stays frozen without a `BondClear` at two thirds |
| `Slashed` | the slashed relayer stays in Registry's sets | the bond is already confiscated in Bonds, and its keys no longer count there |
| `BondClear` (`ceil(2N/3)`: withheld by `N − ceil(2N/3) + 1` silent relayers) | a former member's bond stays in Bonds | everything else; it harms only that relayer's operator |
| `BandDay` (a majority) | the band stays where it is; no decay ([§3.3](#33-what-is-not-protected) item 34) | trading inside the held band |
| `Decision`, `Payout` | parameters, payouts, reserve uses wait | nothing moves wrongly |

The relayers' operator console shows every pending certificate with its signers.

**Reading the contracts on a real node** (revision 9.9, Task 37). A getter that reads `getBlockchainTimeMills()`
(`getTime`, `getBandDay`, `getCertDone`, and the getters that run lazy work; `getMarket` and Token's `getPause` read none
since revision 9.30, nor `getCreditWindow`) fails as a plain getter on a
real node: the node answers status 0 and the value `Credits Node error: Failure: `. A relayer sends such a getter as a
**signed call** (`forgetNewState` false) or computes the value from its own clock; the executor harness does not show the
difference. A wallet credited only by relays (`MintOrder`, `ExchangeDebits`) is not in the node's token holder list
(`TokenBalancesGet`) until it makes a standard `transfer`, though `balanceOf` is right ([§13.1](#131-verified)).

**Keeping what a free getter answered** (revision 9.33, relayer only; `credits.read_cache`, on by default). A free
getter is a function of the state of its contract, the caller, the method and the parameters: the bridge's contracts
read no balance and call no other contract, and the getters of the block time are signed calls, which are never kept.
The node tells a contract's state without running a getter (`objectState` of `SmartContractGet`), and a relayer asks it
for every read, after that read began, never taking one asked earlier: whoever saw a block reads a state at least as
new. A getter run counts only if the state asked before it and after it is the same. That does not exclude a state that
changed and came back while the getter ran (a removed block), nor an executor that answered wrongly once, so one run is
not enough to serve a wait for depth: **an answer is given to any run of a step only when two independent runs agree on
it**.

- **A round** is one run of a step. Its mark is the head of the values its step starts with, or the node's highest block
  read by then if that is lower or the step has no head: what the step dates, it dates at the mark or above.
- **Provisional.** An answer with one run is given only under the same state, caller, method and parameters, while the
  node's highest block is less than 5 above the lowest mark of the rounds it was given to and above the asking round's,
  and less than 5 s after its getter started; hits do not extend the 5 s.
- **Confirmed.** A later run with a byte-equal answer that **begins** at least the gap of blocks, the larger of
  `credits.confirmations` and the 10 blocks an older pause state has to stand, and at least 10 s of the process's clock
  after the first run **ended** confirms it. Two runs under way at once therefore never confirm each other. A confirmed
  answer is given to any marked round, also one behind the node, for 60 s from the start of the last run that confirmed
  it; a later equal run renews the 60 s, a hit does not.
- An equal run that comes too early renews the provisional 5 s and 5 blocks and leaves the first run's end. A different
  answer replaces what was kept, and is provisional. A changed state drops everything kept of the contract.
- **Evidence ages.** A run that begins more than 2 minutes after the last equal one started is a first run: provisional,
  and what it repeats does not count. A wrong answer of hours ago and another now do not confirm each other; a key read
  again as its 60 s end stays confirmed.

**The limit of this rule.** A wait for depth served by a confirmed answer is backed by two runs at least the gap apart
that agree under the same state; one served by provisional or direct reads has two different runs, which may be closer,
as with direct reads alone. The two runs of a confirmed answer may both be older than the wait: an executor that is wrong for a full depth can act for up to 60 s longer
than it would with direct reads.

A node that answers a head below the highest one read may have gone back to another chain: everything kept, and what is
being read, is dropped. This is not so for a reading that began before the highest block was last raised, as two under
way may answer out of order. The highest block is never lowered, so after a step back nothing is confirmed until the
node passes it again. The reads that confirm what was recorded or refused (a relay read as done, a certificate seen
refused for good, the one look back at a report after a replaced block) take nothing from the cache, nor from what the
step read earlier for another purpose, and the depth they are compared with is taken before them. A read outside a
step's run, the shared read of Token's pause, or one before the node's head was ever read does not use the cache.

Errors are never kept, and an empty state marks nothing. The second state is waited for at most 2 s, after which the
answer is given and not counted; so is the first, and then the getter is run without it. Where the state cannot be had,
the getter is run as before, and the state of that contract is not asked for 60 s; when the reader itself gave up, the
read fails and nothing is held back. The number and size of the answers kept are bounded. Only the relayer's reads from
its own node's getters are kept: not balances, histories or blocks, nor anything read from a node somebody else named.

**Deadlines the contracts enforce** (revision 9.9, [§5.4](#54-certificates)). A `Decision` is delivered within 14 days of
its `executedAt`: for a subject its target has not seen, an older one is `done` and is not applied, and one dated more
than an hour ahead of block time is `time`. The relayer alarms before the 14 days (10 is suggested) and, for a first
decision that has become too old, proposes it again. An `off` change of a flag is relayed before the flag has been off
30 days, when its entry is evicted; the watchdog alarms when one is still unrelayed near that age.

**The vault's queue.** A queued claim is paid only by a call ([§6.3](#63-methods)), and the relayers make it from their
submitter accounts, beside the button of the claim page. The gas is the relayer's first: the pool refunds a call that
paid at least one entry within the limits of a withdrawal ([§6.3](#63-methods), revision 9.36), and nothing at all while it
is at its reserve.

- **What is sent.** Only what an `eth_call` from the submitter on the latest state says pays at least one entry. The head
  of the line (the first entry from `queueHead` neither paid nor set aside) with `executeQueued(16)`; an entry behind a
  head that is not payable, or one set aside, with `executeQueuedFrom(index, 1)`. At most one payment a run.
- **Nothing is sent** while the vault is paused, while the daily window has no room, while USDC refuses the vault's
  transfers (the simulation reverts `TokenRefusesAll`), while the watchdog of the cycle has not passed (§7.5: the queued
  claim may be what it found), while a signed update waits to be submitted, or while the submitter holds less than
  `min_submitter_pol`: POL for signer updates and pauses comes first. The payment goes through the sender of the updates,
  one nonce sequence: a pause or an update takes the nonce of a queue payment that is not mined.
- **Turns.** The vault's signers in address order, from a start that the entry's index moves; each rank waits 30 s more
  than the one before it, from the time it saw the entry payable, the ranks from the fifth 2 s apart. A relayer simulates
  right before it sends, so one that finds the entry paid sends nothing.
- **Set-aside entries** are tried after an hour, then at twice the interval each time, at most once a day.
- **Bounded reading.** A run reads at most 16 entries from the head, 32 it has not seen and 32 of those it keeps as not
  paid, and keeps its place in the store.
- **Dust.** A claim below `queue_min_usdc` (0.1 USDC) is left to the claim page: its payment costs more gas than it is
  worth.
- **Alarm** `queue-waiting`: an entry that could be paid has waited more than an hour. `status.json` and `ctl status`
  give the number of entries not paid and their sum. `queue_payments = false` switches the payments off; the count and
  the alarm stay.

**The users' claims** (revision 9.35). `claim` is open to anyone and pays only the claim's `to`
([§6.3](#63-methods)), so a relayer sends it for the user, from its registered submitter account: the USDC of a `kind 0`
withdrawal reaches the address by itself. No contract changes. `kind 1` claims stay as in
[§8.10](#810-migration).

- **What is sent.** For each `kind 0` withdrawal this relayer signed and the vault has not claimed: the claim it signed,
  with the signatures over exactly it of current vault signers, read from their claim files, once they are at least
  `threshold()`. `claimed(id)` is read again and the call is simulated on the latest state right before it is sent, so
  an id has one outcome, and a user who claimed by hand costs nobody anything.
- **The whitelist majority.** A claim the vault would queue for want of it waits at most 2 minutes for more signatures,
  then is sent anyway; the queue's payments pay it later.
- **Turns.** As for the queue, with the order moved by the withdrawal's id and counted from the time the claim could be
  sent: in the ordinary case one relayer advances the gas, once.
- **Nothing is sent** under the conditions of the queue's payments: the vault paused, the watchdog not passed (§7.5), a
  signed update waiting, the submitter below `min_submitter_pol`, a gas price above the relayer's highest, or a call the
  vault would revert (USDC refusing the transfer among them; a claim that would only be queued transfers nothing and is
  sent). A pause or an update takes the nonce of a claim payment that is not mined. A refused claim is tried after a
  minute, then at twice the interval, at most once an hour, and holds up no other.
- **Bounded.** A run reads 16 signed withdrawals from its place in the list and keeps the place in the store; at most 8
  claims are on their way at once; at most 1,024 withdrawals with enough signatures are kept between runs. Withdrawals
  signed before the upgrade are in the list.
- **A payment left unmined.** A claim or queue payment also takes, at a raised price, the lowest nonce of one that has
  stayed unmined for 3 minutes: another relayer may have paid what it carried, and all sent after it would wait behind
  it. Pauses and updates keep their precedence.
- **Cost.** About 260,000 gas for a claim with 3 members and 300,000 with 7 that the submitter pays itself; a refunded one
  about 290,000 and 330,000, of which about 237,000 and 278,000 gas come back (at most 0.1 POL), so that 0.0016 POL at
  30 gwei, 0.015 at 280 and 0.045 to 0.065 at 500 stay with the relayer. The relayer advances it all; at
  `maxRefundPerHour` 2.5 POL the withdrawals share 1.25 POL of refunds an hour (relayer README, "Claiming withdrawals
  for the users").
- **Alarm** `claim-waiting`: a claim that could be sent has waited more than an hour. `status.json` and `ctl status` give
  the number of withdrawals signed and not claimed. `claim_payments = false` switches it off; the claim page is the
  fallback and stays.

### 7.11 Channel checksums

(Owner decision 2026-12-11; order-independent form, controller ruling of the same day.) Every channel that
carries records from one contract (or from Polygon) to another keeps an **accumulator at each end**, so that a
withheld, extra or altered record shows as a difference between the source and a target. The checksums are an
**alarm, never a gate**: no contract refuses, delays or changes a call because of a channel accumulator. Relayers
neither withhold a signature or a submission because of one, with one exception (revision 9.23): on `mintOrders`,
`credits` and `payouts` the watchdog judges the two ends against each other once the records on their way are taken
off, and a difference is a failure that pauses ([§7.5](#75-watchdog-every-cycle), `applied-differs`). So is
(revision 9.24) a signer set Registry never made in any copy. A lag or a missing record is never one.

**Accumulator.** Each channel end keeps a counter `count` and a 256-bit `acc`, both starting at 0. Adding a
record does

`acc = (acc + uint256(keccak256(channelId ‖ recordKey ‖ recordHash))) mod 2^256`, `count = count + 1`,

where `channelId = keccak256(UTF-8 channel name)`, `recordKey = keccak256(UTF-8 key text)` with the key text of
the channel table (the record's unique key in its channel), and `recordHash` as in the table: 96 bytes in, each
part 32 bytes. Addition is commutative, so **equal `(count, acc)` means the same set of records** whatever
the order in which they were added: a reorder never raises an alarm, a missing, extra or forged record does,
and re-sending the missing records repairs a gap. Every end holds 32 B plus a counter, the same on every
channel, plus the `seq` mask at superseding targets.

- **Source.** A source adds a record when it emits it (creates the record a certificate will carry).
- **Target.** A target adds a record **on first receipt**: the first time it accepts a valid certificate of
  that key (signatures at the threshold), whether it applies it, holds it `pending`, or counts it without
  applying it. So a void debit is added (its range was applied); a `pending` decision is added on arrival, and a
  later decision that replaces it is added on its own arrival; a `Payout` part is added when first accepted,
  not again on the relays that retry its pending entries; a superseded `RelayerStatus` or `RelayerFlag` (its
  `seq` not above the last applied for its subject) is added though not applied; a record the target ignores
  (for example a status for a node wallet it holds nothing for) is added. An answer `done` for a key already
  received adds nothing, so a duplicate is never counted twice. A certificate refused for its signatures, a
  hard cap or its format adds nothing.
- **First receipt, per kind of channel.** Strict channels (`burns`, `debits`, `sets`) and window channels
  (`mints` at Mint, `mintOrders` at Token, `credits` at Exchange) know it from their watermark
  and window, as today; keyed channels (`falseClaims` at Bonds, a 2,048-bit done-set since revision 9.8, `slashes`,
  `conditionsDays`, `voteOutcomes`, `participation.<source>`, `payouts`, `decisions.<target>`) from their
  done-sets. Superseding channels (`statuses`, `flags.<source>`) carry dense sequence numbers (Registry's global
  status counter; one monotonic counter per flag source, S1), so the target keeps a received-`seq` watermark with a 256-bit
  mask above it (≈ 40 B). **The mask governs counting only**: a `seq` below the window adds nothing to `acc`,
  but whether the certificate is **applied** is decided exactly as before, by the per-subject `seq` (Bonds'
  `statusSeq`, N7, and the mirrors of Attest and Tally for statuses; for flags, the last `seq` applied per
  `(nodeWallet, reason)` of that source, drawn from the source's single counter, in Registry). A status that is still the newest for its node wallet is applied however far it lies
  behind the highest global `seq`, so a backlog released newest-first never drops an `Exiting`, `Rejected` or
  `Cancelled` status (C1, H5).
- **Out of the window.** A record that was never delivered and has fallen out of its target's dedup window
  (a superseding `seq` more than 256 behind, a key a keyed done-set no longer holds) can no longer be added
  (it may still be applied, as above):
  the channel stays misaligned **for good**. This is intended: such a record is a real delivery failure, and a
  permanent alarm is the correct signal for it.
- **Keyed done-sets that evict.** `decisions.<target>` keeps its received proposal ids as a watermark with a
  256-bit mask above it, like the superseding targets; a decision below the window is still applied when its
  `(kind, key)` `seq` is above the last applied, but is no longer counted. `payouts` keeps the parts of Exchange's
  open epochs; a `Payout` of a closed epoch is never paid (M10) and never counted. The other keyed channels keep
  their done-sets as today.
- **`getCertDone` on a channel target** answers exactly one of:
  - `none`: not received, and it would still be applied or counted if it arrived (including a status, flag or
    decision below the window whose `seq` is above the subject's last applied); relayers re-send it;
  - `pending <time>`: received, waiting for its delay (counted);
  - `applied`: applied and counted;
  - `late`: applied when it arrived, but below the window at that moment, so it was **not** counted; never
    re-sent; it explains a permanent counter gap (an applied record may thus be uncounted: `late` is about counting,
    not about application);
  - `received`: counted, not applied (superseded or ignored); never re-sent;
  - `stale`: can never be applied nor counted: a superseded record below the window, a key evicted from a keyed
    done-set (a `Payout` of a closed epoch; a decision below the window whose `(kind, key)` `seq` is not above
    the last applied); never re-sent. **As built (revision 9.9, open item):** a decision refused as not newer answers
    the `relay` itself `done: decision seq not newer`, but `getCertDone` then still answers `none` for it, not `stale`
    (Token, Tally, Attest and Bonds share this receipt pattern). A relayer therefore treats a synchronous `done` or
    `stale` answer of `relay` as final and does not re-send it on the strength of `getCertDone` (§14.2).
- `debits` adds each debit of a range under its own `debitId`; its certificate key is the range's `fromId`, so a
  target's missing debits are found from the counter gap (Token's next debit id against Exchange's
  `nextDebitId`), not by querying `getCertDone` per `debitId`. Token's next debit id is always the start of a
  range; the missing debits are re-sent **only as the archived ranges, exactly as signed**, never regrouped (N3). Set 0 reaches the copies by the genesis, not by
  a channel: `sets` starts with nonce 1 at both ends.

**Channel table** (revisions 9.6 and 9.9). The order of the rows, and inside a row the order of `<source>` (Token, Attest,
Tally, Mint, Rewards) and of `<target>` (Token, Custody, Registry, Attest, Tally, Bonds, Mint, Rewards), is the **table
order** used by `getChannels()` and by the snapshot words. Key texts are those of the certificate keys (wallets base58,
integers decimal). Out since revision 9.5: `flags.custody`, `participation.token`, `decisions.exchange`.

| Channel | Source → targets | Key text | `recordHash` |
|---|---|---|---|
| `mints` | Polygon deposits → **Mint**; target end only | `depositId` | `hashStruct(Mint)` |
| `mintOrders` | Mint → Token | `depositId` | `hashStruct(MintOrder)` |
| `burns` | Token → Custody | `withdrawalId` | `hashStruct(Burn)` of the request as created |
| `credits` | Token → Exchange | `creditId` | `hashStruct(ExchangeCredit)` of the record as created, residual excluded |
| `debits` | Exchange → Token, per debit | `debitId` | the debit leaf of [§5.7.2](#572-credits-in-debits-out) |
| `sets` | Registry → Token, Mint, Custody, Bonds, Exchange, Attest, Tally, Rewards, Gov | `nonce` | `hashStruct(SignerSet)` (vault domain struct) |
| `falseClaims` | Custody → Bonds | `falseId` | `hashStruct(FalseClaim)` |
| `slashes` | **Bonds** → Registry, Gov | `slashId` | `hashStruct(Slashed)` |
| `statuses` | Registry → **Bonds**, Attest, Tally, **Rewards** | `nodeWallet:seq` | `hashStruct(RelayerStatus)` |
| `flags.<source>` | Token, Attest, Tally, **Mint**, **Rewards** → Registry; one channel per source | `source:nodeWallet:reason:seq` | `hashStruct(RelayerFlag)` |
| `conditionsDays` | Attest → Registry | `day` | `hashStruct(ConditionsDay)` |
| `voteOutcomes` | Tally → Registry | `relayerId:voteStart` | `hashStruct(VoteOutcome)` |
| `participation.<source>` | Attest, **Mint**, **Tally** (its digests, source 6) → **Rewards**; one channel per source | `epoch:source` | `hashStruct(Participation)` |
| `payouts` | **Rewards** → Exchange | `epoch:part` | `hashStruct(Payout)` |
| `decisions.<target>` | Gov → each of Token, Custody, Registry, Attest, Tally, Bonds, Mint, Rewards; one source end per target, adding the decisions whose kind names that target | `proposalId` | `hashStruct(Decision)` |

`hashStruct` is the EIP-712 struct hash of the certificate the record is carried by (with `bytes32 bridge`),
the same value the signers sign. `Genesis`, `BootstrapConditions`, `VaultView`, `Payees`, `BandDay` and `BondClear`
have no channel: they are one-off, signed by applicants, hourly views of Polygon, read from the node API, or facts
the relayers derive themselves. `mintOrders` is a window channel (watermark and window 256 at the target), like
`credits`; `falseClaims` is keyed at Bonds by its 2,048-bit done-set (revision 9.8, review N-3).

**Channel ends per contract**, in table order (`s` source, `t` target); 67 ends of 28 channels in all (revision 9.9):

| Contract | Ends |
|---|---|
| Token | `mintOrders` t, `burns` s, `credits` s, `debits` t, `sets` t, `flags.token` s, `decisions.token` t |
| Custody | `burns` t, `sets` t, `falseClaims` s, `decisions.custody` t |
| Exchange | `credits` t, `debits` s, `sets` t, `payouts` t |
| Registry | `sets` s, `slashes` t, `statuses` s, `flags.token` t, `flags.attest` t, `flags.tally` t, `flags.mint` t, `flags.rewards` t, `conditionsDays` t, `voteOutcomes` t, `decisions.registry` t |
| Attest | `sets` t, `statuses` t, `flags.attest` s, `conditionsDays` s, `participation.attest` s, `decisions.attest` t |
| Tally | `sets` t, `statuses` t, `flags.tally` s, `voteOutcomes` s, `participation.tally` s, `decisions.tally` t |
| Rewards | `sets` t, `statuses` t, `flags.rewards` s, `participation.attest` t, `participation.mint` t, `participation.tally` t, `payouts` s, `decisions.rewards` t |
| Gov | `sets` t, `slashes` t, `decisions.token` s, `decisions.custody` s, `decisions.registry` s, `decisions.attest` s, `decisions.tally` s, `decisions.bonds` s, `decisions.mint` s, `decisions.rewards` s |
| Bonds | `sets` t, `falseClaims` t, `slashes` s, `statuses` t, `decisions.bonds` t |
| Mint | `mints` t, `mintOrders` s, `sets` t, `flags.mint` s, `participation.mint` s, `decisions.mint` t |

**Getter.** Every contract exposes `@Getter getChannels()` with one entry per channel end it holds, in table order:
`channel`, `role`, `counter`, `acc`. `channel` is the fixed name of the table (`mints`, `mintOrders`, `burns`,
`credits`, `debits`, `sets`, `falseClaims`, `slashes`, `statuses`, `flags.token`, `flags.attest`, `flags.tally`,
`flags.mint`, `flags.rewards`, `conditionsDays`, `voteOutcomes`, `participation.attest`, `participation.mint`,
`participation.tally`, `payouts`, `decisions.token`, `decisions.custody`, `decisions.registry`, `decisions.attest`, `decisions.tally`,
`decisions.bonds`, `decisions.mint`, `decisions.rewards`); `role` is `source` or `target`; `counter` is `count` (records emitted at a
source, records received at a target); `acc` is `0x` + 64 lowercase hex, big-endian. Registry, Tally, Rewards and Gov
return a compact JSON list `[{"channel","role","counter","acc"}]` (`counter` a JSON number); Token, Mint, Custody,
Bonds, Exchange and Attest return the same fields as `|`-separated text, one `channel|role|counter|acc` line per end, lines
joined by `\n` ([§5.2](#52-rules-common-to-the-ten-contracts), N9). The hourly snapshot carries the same values as
words ([§7.6](#76-state-digests)).

**Record by record** (revision 9.22, owner 2026-12-26). The accumulator is a sum that colluding signers can forge
when many false records are applied together. Token and Exchange therefore also keep the `recordHash` itself of
their last 256 applied records (`mintOrders` at Token, `credits` at Exchange), written by the call that marks the id
applied, `relay` or `relayMany`, and never a reason to refuse anything. An id is applied inside the window
`[below, below + 256)` of its target, so only a later id takes a slot. `@Getter getApplied(long id, int n)` of both
answers, for each of the ids `id` to `id + min(n, 256) − 1`, one line joined by `\n`: the `recordHash` (`0x` + 64 hex),
or `-` when the slot holds no such id (never applied, or `id + 256` has been applied; which id a slot holds is read
from the window, so no id is stored). A relayer compares each hash with the source's record.

**Alarm rule.** Relayers compare each source end with each of its target ends (for `mints`, the target with
their own accumulator over the finalized deposits). An alarm is raised when the counters are equal and the
accumulators differ (a missing record and an extra or altered one), or when the counters differ and the oldest
record not yet received is older than the relay SLA (relayer setting, 1 hour by default). Nothing is refused or
paused because of it: the alarm and its evidence are published. The relayer finds the records a target lacks
by comparing the source's keys (its archive) with the target's `getCertDone` (`none` = to re-send; `late`, `received` and
`stale` are never re-sent; for `debits`, from the counter gap, as the archived ranges), and re-sends them; an extra or
altered record is found by recomputing the source's terms from its archive.

**Relayers' duty.** Relayers relay every change of a superseding channel (not only the latest per subject),
so that a withheld change shows; they put the channel words into their digest (through the snapshots), show
each channel's alignment (source and target counters, lag, accumulator match, records to re-send) in the
operator console, and re-send the certificates a target is missing. No order of submission is required.

---

## 8. Flows

### 8.1 Deposit (Polygon → Credits)

1. User approves USDC and calls `deposit(100 USDC, creditsTo, maxCsPrice=0.03)` on the vault. The deposit
   page fills `maxCsPrice` by default from Exchange's band ceiling (`getMarket` `ceil`), not from `lastPrice`
   (N11, Task 13); 0 means no limit and is the user's explicit choice (D1).
2. Each relayer, after finality (≈ 1 s), signs `Mint(id, to, 100, 0.03, txHash)` and publishes it.
3. With `T` signatures, one relayer submits `mint` to **Mint**: bridge fee 0.5 % × 100 = 0.5; conversion budget = 2 % × 99.5 =
   1.99 csUSDC, of which the swap fee 0.1 % (0.00199) goes to the fee; Mint records mint order `id`: `net` 97.51,
   `fee` 0.50199, `conversion` 1.98801.
4. Once the order is 10 blocks deep, relayers sign `MintOrder` and one submits it to **Token**: 0.50199 to the fund;
   1.98801 csUSDC to `EXCHANGE` as credit `k` (kind 1); 97.51 csUSDC credited to the user.
5. Relayers certify credit `k`; Exchange buys CS from the lowest asks for the user's claim and records the
   makers' proceeds and any unspent rest as debits; relayers certify the debits back to Token.
6. A relayer calls `deliverCs(to)` on Exchange: the CS reach the user's wallet.
7. Signatures sent to Mint after the mint (`reportMintSigs`) count for participation within 10 minutes.

### 8.2 Withdrawal (Credits → Polygon)

1. User calls `burnForEvm(100, 0xBob)` on Token: 0.5 to the fund, 99.5 burnt, burn request `id`.
2. Relayers certify the request to Custody (`Burn`): record `id`.
3. Relayers sign `Claim(id, 0, 0xBob, 99500000, 0, 0)` once the record is deep enough, and publish.
4. A relayer collects `T` signatures and sends `claim` ([§7.10](#710-certificates-and-relays), the users' claims);
   Bob does nothing. If no relayer does, the claim page fetches the signatures and Bob sends `claim`. Without a
   whitelist majority among the signatures and above the rolling 1,000 USDC, it is queued for 24 hours, then `executeQueued`. If the
   rolling daily cap is full it waits in the queue. A single withdrawal never exceeds the daily cap: larger
   amounts are split into several burns.

### 8.3 Swap

- Ask: Carol sends 10,000 CS to Exchange with user data `ask|0.01` → ask id.
- Buy: Alice calls `toExchange(101, 0)` on Token; once the credit is relayed, Exchange takes Carol's ask:
  100 csUSDC as a debit to Carol, 0.1 swap fee as a debit to the fund, the unspent rest as a debit to Alice;
  10,000 CS to Alice's claim in Exchange; a relayer delivers them a minute later (`deliverCs`), or she calls
  `claimCs()` there herself.
- Without bids in this revision (Q1), a CS holder who wants csUSDC places an ask and waits for a buyer, the
  conversions or the buyback.

### 8.4 Fees, buyback and rewards

1. Bridge fees accumulate in Token's `buybackFund`; swap fees come back to it as debits.
2. **Epochs** are 7 days = 168 hour slots from the genesis `t0`. At Token's roll, `sliceBudget =
   floor6(buybackFund / 168)`; fees arriving during an epoch wait for the next one.
3. **Slices (D1, N3).** The first call to Token in each hour slot moves one slice to `EXCHANGE` (credit
   kind 2); Exchange spends it on the lowest asks inside the band, no swap fee, at most 25 fills; the CS join
   the epoch's pot; the unspent rest returns to the fund. Skipped slots are not caught up.
4. **What the slices achieve.** A slice is a public record in Token before it is relayed, so a manipulator
   can see it coming; the band bounds the price, and the residual of F7 (one wash fill a day ratchets the
   reference, honest asks parked) remains as accepted by D17 ([§3.3](#33-what-is-not-protected) item 8).
5. **Accounting** (Rewards, after the epoch end; [§5.9.4](#594-rewards)): eligible relayers (members for the whole epoch, ≥ 80 %
   participation) share the pot equally.
6. **Participation** (underspecified 6) = mint signatures within 10 minutes of the mint, digests,
   condition attestations for open applications and active relayers (N5), and participation reports (finding
   2), over the number expected of each; an epoch without deposits counts the others only.
7. Each share: `ownerShare` (50 % at the genesis, at least 50 %) to `csReturn` (D15), the rest to the payees certified for that epoch pro
   rata; a payee part below 0.001 of the pot is paid to nobody and stays in the pot, and so does the payees' part of a
   member without a certified list. Paid as `Payout` parts to claims in Exchange.
8. Whatever the slices did not spend stays in the fund for the next epoch.

### 8.5 Relayer admission

(Decision D18.)

1. The software generates the Polygon signing key; the Polygon wallet and the signing key sign `Bind`, which
   names the CS return address ([§4.1](#41-identities-of-a-relayer)). The node wallet pays the 100,000 CS bond
   to Bonds (`bond`) and binds it (`bindBond`), before `applyRelayer`; every later `Bind` (rotation, new
   `csReturn`) goes to Bonds first (`bindUpdate`), then to Registry (H1). No bond is paid on Polygon.
2. The node wallet calls `applyRelayer(evmWallet, evmSigner, csReturn, signatureUrl, nodeApi, version,
   walletSig, signerSig)` on Registry with the same signatures.
3. Each relayer's software checks the relayer conditions every day and attests them in Attest
   (`conditions`): delegations, trusted participation, full node exactly as revision 8 §8.5 step 3, and **the
   bond**: a bond of `bondAmount` bound and locked in Bonds for the node wallet and for the Polygon wallet Registry holds.
4. **Before activation** (`Bootstrap`): the applicants sign `BootstrapConditions` for each other; an
   applicant meeting the four conditions is a founder automatically, with no vote ([§5.14](#514-bootstrap-and-genesis)).
5. **After activation**: the community vote in Tally runs for 14 days from `applyRelayer`. Tally and
   Registry have no pause, so the clock runs in block time; finding 9 (the clock stopped while paused) applied
   to the single contract, where a pause closed `activate`. Voters are the members of Tally's copy and the community node
   wallets registered before the application whose accepted eligibility shows at least 500,000 CS of active
   one-year delegations from other wallets (D19); one vote each, final, not for their own node. The
   applicant passes as soon as it has yes votes from at least one third of the members and from at least one
   third of all eligible voters, relayers included (D19). Otherwise it is rejected at the end of the 14 days;
   the bond comes back 7 days after the rejection (L2). An applicant may also `cancelApplication()` 7 days
   after applying.
6. `activate` after a `VoteOutcome` passed and a `ConditionsDay` of today or yesterday that lists the
   applicant; with older conditions later calls retry until 90 days after the vote passed. No check against
   the vault cap (D20). The relayers sign the new `SignerSet`; anyone submits it to the vault and the copies.

### 8.6 Inactivity, conditions, divergence

- Participation below 50 % over 14 days → `Inactive` (flag from Rewards; not below `max(3, T)` `Active`).
- Any relayer condition (delegations, trusted participation in the last 30 days, full node, bond) accepted
  false for 30 decided days → `Inactive` (D18; flag from Attest); a negative value needs more than half of
  the members, and `unknown` values neither start nor extend the 30 days (findings 1, 2, 7). When all
  conditions are attested true again → `Active` with the same bond, without a new vote.
- Divergence (flag from Tally) and orphan (flag from Mint) rules of [§7.7](#77-code-verification).
- `Inactive` relayers are out of `N` and `T` in Registry; they leave the vault signer set and the copies at
  the next `SignerSet` (7 days after the change for divergence); they keep their bond in Bonds; they may
  `leave()` and recover the bond under the rules of `withdrawBond`, or return to `Active` when the reason
  clears.

### 8.7 Governance

(M5)

- `votingEnd = created + 14 days`. `passedAt` is recorded at the first call (vote, execute, or Gov's lazy
  update) where yes > half of the members of Gov's copy at that moment.
- Executable in `[max(passedAt, votingEnd), + 21 days]`, re-checking the votes at execution; the immediate
  kinds from `passedAt`. The **targets** hold risk-raising decisions 7 days after the certificate arrives
  ([§5.4](#54-certificates)): the users' 7-day window of revision 8 is kept there (Q3).
- Immediate when it only lowers risk: lowering the vault cap, the daily cap or the conservative price,
  retiring a version (with its 14-day grace), a permanent block, the conflict resolution.
- Proposals created by Gov itself: "pay prover" 30 days after a slash without appeal in Bonds (N10). It still needs
  the votes.
- Two-thirds proposals (slash reserve, D4; vault cap and daily cap, bond amount, minimum deposit, D20, D22):
  pass when `yes ≥ ceil(2N/3)` of the members, `N` taken at execution; their `Decision` certificates need
  `ceil(2N/3)` signatures of the target's copy.
- Hard caps are checked by every target, and by the vault for its own actions; Gov checks only formats.
- Changes needing the vault (cap, gas parameters, minimum deposit, block, migration) are then signed by `T`
  relayers from `getApproved`.
- A `migration` proposal is accepted only while Credits is blocked and the attested vault view (Token's)
  shows `withdrawOnly`; relayers check it before signing the decision.
- Conflict resolution (a deposit id in Mint's `mismatch`): the proposal names one of the two hashes Mint
  holds for it; it cannot introduce data no relayer signed.

### 8.8 Slashing by proof

As [§5.6.4](#564-slashing-by-proof-and-slash-reserve) (revision 9.6): `proveFalseSignature` in Custody, every state
once linked (C1), records a public false claim at once; relayers carry it to Bonds as a `FalseClaim` at a majority,
and Bonds slashes on arrival; Registry and Gov learn the slash by a `Slashed` certificate at a majority. A signing
coalition that is a majority can withhold the `FalseClaim` ([§3.3](#33-what-is-not-protected) item 25); its bond then
stays frozen in Bonds, since its release needs a `BondClear` at two thirds.

**Slash reserve and appeal (decision D4).** Confiscated CS are never used at once:

1. For 30 days after the slash the slashed relayer may call `appeal(slashId, evidenceHash)` on Bonds (M4; revision
   9.7, review H-1). 60 days after the appeal the slash is returned automatically to its `csReturn` with
   `returnSlash`, unless a two-thirds `reserve` decision of kind `uphold` arrived first. The removal from the active
   set and from the vault signer set stays in force either way.
2. Any use of the reserve needs a Gov proposal passed by **two thirds of the members**, carried to Bonds by
   a `Decision` at `ceil(2N/3)`, applied 7 days after it arrives: return the bond to the slashed relayer's
   `csReturn` early (it may then apply again as a new relayer); reimburse users pro rata after a shortfall; pay the
   prover's share. Every payout is capped at the free reserve at payment time, which excludes slashes under appeal
   and not upheld ([§5.6.4](#564-slashing-by-proof-and-slash-reserve)).
3. Without an appeal (or once upheld), Gov creates a "pay prover" proposal 30 days after the `Slashed` arrived; the prover's 10 % is paid
   when it passes by the same two-thirds vote (N10). Until then everything stays in the reserve.
4. **How the reserve is paid out (N4).** The decision carries its payee list (≤ 16, bound by hash at propose
   time; more payees need several proposals); `payReserve` emits each entry; no relayer does it by itself: an operator sends one
   call per entry with `relayer ctl pay-reserve <proposalId>` (revision 9.12). The reserve is CS only (D18).
5. **"Pro rata" for a reimbursement** means pro rata to the unpaid withdrawals at the time of the shortfall,
   counted from **Token's burn requests** not matched by a paid claim (H3): a user whose request lost its id to
   a false `Burn` is included, though Custody holds no record of it; the reserve holds only bonds slashed on
   other occasions, so nothing is guaranteed (N6). They are bounded and cannot be inflated
   by moving csUSDC.
6. Gov pools an old slash into the pooled reserve as [§5.9.3](#593-gov) says; Bonds keeps the CS.

An honest relayer whose signed record was removed by a reorganisation deeper than `creditsConfirmations`
defends with the published file and block; such an event pauses the bridge through the watchdogs. Other
signed messages (`SignerSet`, `Cap`, `Pause`, `GasParams`, the Credits certificates) are not provable this
way in version 1.

### 8.9 Pause and unpause

Decision D2 (2026-11-06): a pause started by one relayer stops everything except small withdrawals, so a
false alarm never locks users out.

- Any relayer pauses Token (`pause`; the only Credits pause since revision 9.6) and Polygon (`Pause` signature with a deadline of at most 1
  hour, submitted by the relayer's gas wallet or by anyone). While paused, the methods of
  [§5.12](#512-methods-by-contract-state) apply. Small withdrawals continue: on Credits `burnForEvm` stays open
  for a net amount below `delayThreshold` (1,000 USDC) and `Burn` certificates keep reaching Custody; relayers
  sign those withdrawals only while their own watchdog passes (N9); on Polygon a claim is paid only under the
  exact paused rule of [§6.3](#63-methods) `claim` (N2). Deposits, mints, larger burns and claims, queued
  claims, `kind 1` claims and moves into Exchange stop; former members' bonds wait for `BondClear`, which relayers
  do not sign during an incident.
- A mint conflict stops Mint's orders at once ([§5.5b](#55b-mint)); the watchdog of two distinct relayers then puts
  Token in a full pause, renewed every 72 hours by a further distinct relayer while the conflict lasts
  ([§3.3](#33-what-is-not-protected) item 33); relayers sign nothing meanwhile.
- **Escalation (decision D9).** While a pause is open, a second relayer, distinct from the first, that also
  pauses turns it into a **full pause** on that chain (Token on Credits): small burns and small claims stop
  too, and relayers sign nothing. Both pausers bear the pause limits. Unpause clears both levels with the same
  `U` rule.
- **Expiry of the full pause (decision D16).** A full pause started by a second pauser lasts at most
  `fullPauseMax` = 72 hours from the second pause, on each chain; then it falls back to the single-level pause
  unless a third distinct relayer renews it (its one pause per 7 days). Since revision 9.6 there is no
  non-expiring full pause.
- **The order of the watchdogs' pauses** (revision 9.12). All honest relayers see a failure in the same cycle; if all paused at once, each would
  spend its one pause in 7 days and none could renew the full level after 72 hours. So, on each chain, the members that can still pause are ordered by
  a hash of their node wallet and the UTC day. As many as the failure needs pause at once: two for a critical failure, which wants the full
  level, one for any other. Each later one waits 30 seconds more, at most 2 minutes, and reads again before it pauses. A relayer that cannot read who can
  pause does not wait. While the vault is already in full pause no vault pause is signed. An operator's own pause has no order. The cost: if the first
  ones are silent or colluding, the full pause comes up to 2 minutes later. The reads of Token's pause are free
  getters (revision 9.30).
- Cost of this choice: a pause does not stop a colluding threshold; it is paid small false claims at the normal
  rate (1,000 USDC per 24 h without a whitelist majority, the daily cap with one) until the unpause decision or
  the proofs act. In exchange, an honest pause never locks users out.
- A relayer that paused cannot pause again for 7 days in that contract; its bond lock is extended by the length of
  every pause it started on Token and the vault, which the relayers check before signing its `BondClear` (C1).
- Unpause needs `U = max(T, ceil(2N/3))` approvals in each contract and `unpauseThreshold()` signatures on
  Polygon (H3). If at least `U` declare the pause unfounded, the pauser becomes `Inactive` for 30 days (flag to
  Registry) and cannot pause there for 30 days (H2).
- Bonds has no pause: a former member's bond leaves only with a `BondClear` at two thirds ([§5.6.3](#563-bonds)).

### 8.10 Permanent block, migration and end of life

1. Governance passes `block`; the `Decision` reaches Token, Mint, Bonds, Registry, Attest and Tally and
   applies at once: no new buys, bonds, applications or activations; mints are not yet restricted; no
   bridge fee on mints or burns (SPEC-AMEND §8.10). Exchange receives no decision: asks stay possible (harmless).
2. The relayers sign `Block`; the vault sets `withdrawOnly` and records `blockedDepositId`.
3. `T` relayers certify a `VaultView` with `withdrawOnly`; only then `blockDepositLimit = blockedDepositId` in
   Mint, so every deposit accepted by the vault before its block is minted (H6, I13).
4. `burnForEvm` stays open; asks can be cancelled. The remaining `buybackFund` keeps leaving as slices, whose CS
   reach the relayers through the normal accounting, so nothing is stranded.
5. End of life (H7): bonds of the members at the block stay locked in Bonds until the end of life and the
   final release of [§5.6.5](#565-end-of-life) (12 months and `userUsdc` below 1 % of its value at the block,
   24 months at most; a member the set can lose may leave earlier once the vault applied a set without it); the
   claim page and published records keep working while `T` relayers remain. Since revision 9.5 (Q2-B) each of
   these releases is a Gov `bondRelease` decision at a majority, carried to Bonds by the relayers like any
   `Decision`: key `final` for the final release, a node wallet for an early one. Bonds applies it 7 days after
   arrival and only when its own hard checks hold (730 days or an empty vault in a view after the block for
   `final`; 365 days, out of its copy and 30 days off the vault for a node wallet).
6. Optional migration, only after steps 1–3: governance registers new contracts; on Credits `migrate` opens 7
   days after the decision reached Token; the vault target is effective 7 days after `setMigration`
   (`migrationTime()`, later); each user may call `migrate` instead of `burnForEvm`, naming a fallback Polygon
   address; the relayers sign `kind 1` claims, and relayers and the claim page submit them on Polygon only from
   `migrationTime()`, because before it the vault pays the fallback at once. A claim is paid to the new vault,
   or to the fallback if the new vault does not accept it or 30 days have passed since the vault first accepted
   the claim.

---

## 9. Failure cases

| Case | Behaviour |
|---|---|
| Fewer than `T` relayers online | Mints and claims wait; nothing is lost; resumes when they return |
| Fewer than 3 signers on the vault | The vault refuses new deposits (L5); claims continue |
| One relayer malicious | Cannot reach `T`; false claim signature → proven in Custody in any state and slashed in Bonds by the `FalseClaim` the honest majority relays; wrong mint signature → orphan mark, mint unaffected (H1) |
| One relayer pausing repeatedly | Once per 7 days; an unfounded pause makes it `Inactive` |
| No relayer sends a user's claim (none has POL above `min_submitter_pol`, the vault is paused, `claim_payments` off everywhere) | The signatures stay published: the user claims with the claim page, paying the gas; `claim-waiting` after an hour; a claim sent by two relayers at once costs one of them a reverted transaction and pays the user once (revision 9.35) |
| Nobody submits a signed update to the vault | Every relayer's loop submits it after a random delay and is refunded from the gas pool; a relayer with no POL is visible in the digests; the claim page offers a signer set or an unpause after 1 hour and a pause after 5 minutes ([§4](#4-architecture)); if the pool is empty the update still applies, at the submitter's cost (D13) |
| Gas pool drained by spam submissions | Only state-changing first submissions are refunded, at most `maxRefundPerTx` each and `maxRefundPerHour` in total, at a capped gas price; signed updates cannot be made up without the threshold (D13). Withdrawals, which anyone can make many and small (each needs a burn on Credits and its fee), are refunded at most 0.1 POL a payment, only above half of `gasPoolTarget` and within half of `maxRefundPerHour`: they cannot use up what a pause or an update is refunded from (revision 9.36) |
| A relayer server is compromised | The attacker gets the node wallet key, the Polygon signing key and the submitter account. **Can:** act as that relayer (approve, sign, attest, submit digests, vote, pause once), spend the little CS and POL on the server, get the relayer slashed; proofs and the threshold apply as for one malicious relayer. **Cannot** (D15): leave, change `csReturn`, rotate the signing key (all need the Polygon wallet's signature), or take the CS bond or the rewards (credited only to `csReturn`); there is no USDC bond (D18). A successful appeal after a slash returns the bond to `csReturn`. The operator rotates the key or leaves with the Polygon wallet |
| Threshold malicious | Paid false claims at the normal rate (1,000 USDC per 24 h without a whitelist majority, the daily cap with one) up to the vault cap; a single pause does not stop small claims (D2); a second distinct pauser makes a full pause that does (D9), which the coalition cannot lift where `T < U`; proofs slash the signers; [§3.3](#33-what-is-not-protected) |
| Relayer restart | Cursors and "submitted first" records; duplicates are ignored |
| Lost Polygon event (RPC gap) | Ids must be contiguous; a gap stops the loop until both sources agree |
| Duplicate event | A `Mint` certificate for a minted id answers `done` |
| Invented deposit ids | Refused beyond `vaultView.nextDepositId + 4,096` and `mintedBelow + 256`; nothing is pending on chain. `T` colluding signers can move both (a false view, and minting every id between): see §5.5b |
| Many small deposits | Deposits beyond `vaultView.nextDepositId + 4,096` wait for the next view (at most an hour); nothing is lost. To delay others, more than 4,096 deposits of at least `minDeposit` are needed within an hour, each paying Polygon gas, `gasFee` and the bridge fee. At the launch values (5 USDC minimum, 20,000 USDC cap) the vault has no room for that many. Below that, mints go on 256 ids at a time behind `mintedBelow`, 16 a call. A burst can evict Mint's records (256) and orders (1,024) before every relayer has reported or signed them: the orders are then signed from the archives; a signature not yet reported to an evicted record is not counted for participation |
| Polygon reorganisation | Only `finalized` blocks are read; finality ≈ 1–2 blocks |
| Polygon finality stalls | Relayers wait; no fallback to `latest` |
| Credits node out of sync or forked | Relayer signs only from blocks ≥ `creditsConfirmations` deep with a synced node not in an uncertain state |
| Credits reorganisation deeper than the signing depth | Watchdogs pause; proofs require the margin and age rules of [§8.8](#88-slashing-by-proof); residual risk in [§3.3](#33-what-is-not-protected) |
| Credits resync (contract re-execution) | All contract logic depends only on its state, arguments and block time; it never uses `getBalance` |
| Pause and resume | [§8.9](#89-pause-and-unpause); queued claims keep their unlock time and wait for unpause |
| Relayer exits | New signer set; the 100,000 CS bond to `csReturn` after the vault applied the set and 30 more days; no USDC bond (D18) |
| Bond slashed | Out of the set at once; the 100,000 CS to the slash reserve; 30-day appeal; any use of the reserve by a two-thirds vote ([§8.8](#88-slashing-by-proof)) |
| Slashed relayer appeals | Removal stays in force; a two-thirds vote may return the CS bond to `csReturn` |
| Two data each signed by `T` members for one deposit | Mint enters `mismatch` and issues no order; the watchdogs of two distinct relayers fully pause Token and renew it every 72 h; resolution by a `conflict` decision to Mint naming one of the two hashes, then `U` unpause Token |
| Price manipulation | Daily price band (D11): asks and bids within −5 %/+20 % of the previous day's VWAP of fills ≥ 100 csUSDC between different taker and maker wallets (D17); a crash at the opening or a step-by-step walk-down is not possible. Residual (F7): one wash fill of 100 csUSDC a day between two own wallets ratchets `refPrice` up to 20 % a day and keeps the anti-freeze decay from starting; honest asks below the floor are parked, so conversions and buyback slices buy from the manipulator's ask; the holding cost is at most about 100 csUSDC a day; user USDC is not affected. The bond is a fixed 100,000 CS (D18), so prices do not change it. A quiet market decays without a floor (F8). Both residual risks are accepted by decision D17 |
| Applicant never attested | Cannot be activated; `cancelApplication()` 7 days after applying; missing attestations lower the incumbents' participation (N5) |
| Community vote without one third of the relayers or one third of all voters saying yes | Application `Rejected` at the end of the 14 days; bond withdrawable after 7 days (D19) |
| Many community nodes run by one operator | They weigh more in the vote, but each voter needs 500,000 CS of one-year delegations from other wallets (D19); one holder can still back several voters with 500,000 CS each (residual, accepted); they cannot admit anyone without one third of the relayers ([§3.3](#33-what-is-not-protected) item 10) |
| A relayer stops being trusted or becomes a pruned node | Condition accepted false by more than half of the active relayers; `Inactive` after 30 days, bond kept (D18, finding 1) |
| `T` relayers attest honest relayers' conditions false, or omit them from reports | A negative value needs more than half of the active relayers; a wallet is trusted on a day if any report accepted at `T` contains it; condition and report divergences only lower rewards (finding 1) |
| No participation report accepted for many days (bug, lazy relayers) | The trusted condition is `unknown`, not false, unless at least 20 of the last 30 days have an accepted report; nobody is deactivated by a stalled channel (finding 2) |
| Voter registration spam | A registered wallet counts only once a `voters` attestation shows 500,000 CS of one-year delegations from other wallets (D19); ineligible voters (accepted false, or no positive eligibility for 90 days) are evicted when room is needed (finding 3) |
| Candidate's `nodeApi` is a proxy to someone else's full node | Passes the full-node check (accepted residual, [§3.3](#33-what-is-not-protected) item 11); an unreachable API counts as `unknown` (finding 7) |
| A pause during a community vote | Voting stays open; the 14-day clock runs in block time, since Tally and Registry have no pause ([§8.5](#85-relayer-admission)) |
| Lost Polygon wallet key | The relayer cannot `leave` with a signature; after 180 days `Inactive` it may `leave` without it, the bond still goes to `csReturn` (finding 12) |
| Vault cap above the value of the bonds | Allowed by D20: the cap is set by two thirds of the relayers, at most ×2 per 7 days and ≤ 1,000,000 USDC; above `T × bond × conservative price` a colluding threshold could take more than it loses; the daily cap, the 24-hour delay, the pause and slashing limit and slow a theft ([§3.3](#33-what-is-not-protected) item 12) |
| Bootstrap taken over by strangers | Possible before the link (N6), but each stranger needs a trusted full node, 500,000 CS of delegations and the 100,000 CS bond (D18); the address is published only after the link with the founders' wallets; redeploy if needed |
| Vault never linked after `activateBootstrap` | Founders `leave()` and withdraw 7 days later; below 3 founders back to `Bootstrap` (N7) |
| Exchange addresses | Emitted CS carry no memo; Exchange delivers CS only to the claim's own wallet, so a user never names an exchange deposit address there; `csReturn` warnings in the relayer console |
| `csReturn` is a contract | Bonds' emitted transfer fails, the call fails and the bond stays; the operator sets another `csReturn` with `bindUpdate` |
| Daily cap reached | Claims are queued in order, not reverted (M4); the oldest unlocked claim reserves its room, so later or direct claims cannot starve it (F10) |
| Queued claim to an address USDC refuses | Its payout fails once, it is set aside and holds back nobody; many of them cost whoever walks the queue one failed transfer each, once, and a claim behind them is paid by its index at a fixed cost (`executeQueuedFrom`); the claim stays payable if Circle frees the address (revision 9.15) |
| Polygon wallet key lost | The relayer can no longer leave or change `csReturn`, so its CS bond stays locked while it remains a relayer; refunds to that wallet are lost (F15) |
| Two pausers below `T` at `N = 4` or `5` | Full pause for at most 72 hours, then back to the single-level pause where small withdrawals continue (D16); renewing it needs a third distinct relayer |
| Executor timeout | Bounded state and work ([§5.11](#511-bounded-state-and-work)) |
| Contract CS balance short of liabilities | Cannot happen while I4 holds; emitted amounts are rounded down |
| A copy several sets behind (D25) | It counts its own members only; certificates needing newer members wait; watchdog alarm after 1 h, pause after 24 h ([§5.3](#53-signer-set-copies-and-thresholds)) |
| Relays withheld by `N − T + 1` relayers | Mints, withdrawal records, buys and payouts wait; nothing moves wrongly ([§7.10](#710-certificates-and-relays)) |
| Peers' HTTPS endpoints unreachable | Signatures posted on chain with Registry's `post` |
| A majority certifies a `Burn` that differs from Token's request | Watchdog pause (I1, I3); an invented withdrawal, or one user's withdrawal destroyed, reimbursable from the reserve by its Token request ([§3.3](#33-what-is-not-protected) item 18) |
| 512 burns, credits or debits in a minute (C1, N2) | Accepted; older records leave the source and stay in the relayers' archives and the call history, certified after a replay; nothing is lost and nobody is refused |
| Exchange's claim table full (N8, P4, R4) | Relayers have delivered every claim of 0.1 CS or more untouched for 1 minute and every smaller one untouched for 30 days, and from 128 claims up younger small ones, so buys and conversions keep finding room below 768 (up to 16 per cycle and relayer; claims that arrive faster than they go wait); those untouched at 180 days (contract wallets) go to the CS dust, then to the next pot |
| A bug leaves a shortfall (N3, P3) | The debit range is refused and the channel stops; Token paused by the watchdog; the channel resumes when the bug is repaired or after a `voidShortfall` decision (at least 21 days; Token must be unpaused for it to apply, item 28), once the bug and the owed amounts are published |
| A stranger links a first-wave Bonds and relays `FalseClaim`s or a `SignerSet` adding honest node wallets (review C-1) | Refused or without effect: every bond but the bonds of the keys that signed the stranger's genesis is inert until its owner locks it, a founder that its set 0 names included (review N-1); owners withdraw; Bonds is redeployed |
| `block` reaches Token before Mint with mint orders pending (review C-2) | Each order is credited in full to its `to` when it reaches Token |
| Token paused while more than 256 deposits arrive (review H-3) | Orders beyond Token's window answer `limit` and are relayed again, from Mint's 1,024 orders or the archives; none is lost |
| A majority certifies a `FalseClaim` Custody never recorded (review H-1) | Bonds slashes; the watchdog's reverse check pauses; the slashed relayer appeals and gets the bond back 60 days later unless two thirds uphold (item 38) |
| A relayer binds its new key to another node wallet in Bonds (N5) | The set is signed when a later one replaces the key, or after 6 hours ([§7.10](#710-certificates-and-relays)); the relayer is slashed by `slashUnbound` 7 days after the set applied |
| A majority certifies to Bonds a set with a key an honest member never bound (revision 9.12) | Honest software does not call `slashUnbound` for it (alarm `framed-member`); others can, and the appeal returns the bond ([§5.6.3](#563-bonds)) |
| A relayer rotates its key in Registry only (H1) | Its `Bind` is read from Registry and relayed to Bonds by any relayer before the set is signed; otherwise `unboundKeys` alarms, and pauses from `T` keys on |
| `Slashed` certified for an honest relayer without a slash in Bonds (H5) | Registry expels it; Bonds releases its bond as for `Exiting` (after its `BondClear`) |
| A majority certifies a false credit (H2, P3) | Asks bought with csUSDC that does not exist, at most `MAX_CREDIT` of applied volume per 24 hours; the makers' debits are void in Token; no other user's csUSDC is touched (item 17); the relayers fail `applied-differs` and pause, and apply those debits once their operators accept it (§7.5) |
| `T` relayers certify a false debit | Bounded by the `EXCHANGE` balance; watchdog pause (`debit-record-differs`, [§7.5](#75-watchdog-every-cycle)) |
| A stranger sends its own `Genesis` first | Refused by the eight contracts compiled with `SET0_HASH`; accepted by Bonds only with 200,000 CS of the stranger's bonds; Bonds alone is redeployed (item 21) |
| A member without a bond in Bonds | Listed as `unbonded`; watchdog pause (item 24) |
| Token paused while Exchange runs | No credits enter Exchange and debits above the single level wait; asks can still be placed and cancelled |
| Slashed relayer still in Registry's set | The bond is already in the reserve and its keys stop counting in Bonds; the removal follows the `Slashed` certificate at a majority; no pause for it during 24 hours, below `T` such members (§7.5) |
| A majority certifies a `VoteOutcome` Tally did not give (revision 9.12) | An applicant is admitted or rejected against the vote ([§3.3](#33-what-is-not-protected) item 3) |
| A signing coalition that is a majority withholds its own `FalseClaim` (N ≤ 14) | The proof stays public in Custody; the bonds are not confiscated but stay frozen in Bonds, since `BondClear` needs two thirds (item 25) |
| `N − ceil(2N/3) + 1` relayers withhold an honest leaver's `BondClear` | Its bond stays in Bonds; nothing else is affected (item 32) |
| `BandDay` withheld | The band stays put; no decay; trading continues inside it (item 34) |
| A majority certifies a `BandDay` beyond the ratchet | Refused `cap` by Exchange; within the ratchet it is applied (item 34) |
| `MintOrder` withheld | The deposit is recorded in Mint and waits; no csUSDC is credited; the user's other funds are untouched |

---

## 10. Invariants

Each invariant names the contract that holds it; "the bridge" means the ten Credits contracts and the
vault together, checked by the relayers' watchdog ([§7.5](#75-watchdog-every-cycle)).

1. **The bridge:** `Token totalSupply + Σ Custody records not claimed on the vault + Σ Token burn requests
   not yet recorded in Custody ≤ userUsdc(vault)` (net amounts). Equality minus deposits in flight (deposits not
   yet minted in Mint and mint orders not yet applied in Token).
2. **Mint and Token:** Mint records a deposit id at most once and never changes its data, and issues at most one
   order per id, only after its own `T` check of the `Mint`; Token applies a deposit id at most once, only from a
   `MintOrder` at `T` within the hard caps (revision 9.6), never refuses one for the block (it credits the whole amount
   to `to` while blocked) and never answers `done` for an order it has not applied (revision 9.7).
3. **Custody and the vault:** a withdrawal id is paid at most once; it is paid only with data equal to the
   Custody record (assuming fewer than `T` dishonest signers), and every Custody record equals Token's burn
   request of the same id (assuming no dishonest majority, since `Burn` is carried at a majority,
   [§5.1](#51-the-ten-contracts), H3).
4. **CS per contract:** Bonds' CS balance ≥ bond deposits + bonds + slash reserve; Exchange's ≥ ask escrow +
   claims + reward pots + CS dust; Token, Mint, Custody, Registry, Attest, Tally, Rewards and Gov hold no CS (`payable
   throws).
5. **Token:** `Σ balances (EXCHANGE included) + buybackFund + usdcDust + parked = totalSupply` exactly (D24; `parked`,
   the balances moved to a root and not yet taken back, since revision 9.19), and `parked` is the sum of the leaves not yet taken.
6. `USDC balance of vault ≥ userUsdc`; the vault holds no bond and no reserve in USDC (D18).
7. User USDC leaves the vault only through `claim`/`executeQueued`/`executeQueuedFrom`.
8. `T ≥ 2` on the vault and in every copy; every governable parameter is within its hard cap in the
   contract that holds it.
9. Once `foundersFrozen`, the founder set only shrinks.
10. Every relayer's bond is the `bondAmount` in force when it bound it, at least `MIN_BOND` = 50,000 CS in
    code (D18, D20, D21).
11. No method has an admin; no code can change after deploy. Linked external libraries are allowed when
    they are stateless, reached by `DELEGATECALL` only from the contract and linked at addresses fixed at
    deploy (the vault's `VaultSigLib`, `GasPoolLib`, `PauseLib`, `MigrationLib`, which contain no
    `selfdestruct` or `delegatecall`).
12. While blocked, no new deposit is accepted and every holder can still withdraw.
13. Every deposit id below the vault's `blockedDepositId` is mintable (H6).
14. **Bonds:** a locked CS bond is never released while its node wallet is a member of Bonds' copy, less than
    30 days after it left it, before the vault view shows a set without it applied and 30 more days, before it is
    leaving (its `Leave` signature in `leaveBond`, a `RelayerStatus` `Exiting`, `Rejected` or `Cancelled`, or a
    `Slashed` status for a slash Bonds never made, which counts as `Exiting`) (C1, C2, F3, M5, H5), or, for a node
    wallet that was ever a member, before a `BondClear` for its last exit applied (I31); while blocked, the
    end-of-life rule (I30). Every key of a member of Bonds' copy is bound in Bonds, or the watchdog alarms, and pauses from `T` such keys on (H1).
15. **Custody:** `proveFalseSignature` is callable in every state once linked, for every key that was ever a member of
    Custody's copy (C1, M1), and records a public false claim without any certificate; **Bonds** slashes the
    signer's held bond when that `FalseClaim` arrives at a majority (revision 9.6).
16. Every collection in every contract's state has a bound in code; each contract's serialized state stays
    below 2 MB, gated at 1,638,400 B (C3, D24).
17. `dailyCap ≤ cap / 5`; increases of `cap` and `dailyCap` take 7 days.
18. No relayer is activated after `Normal` without a passed community vote (assuming no dishonest majority, which can
    certify another outcome, [§3.3](#33-what-is-not-protected) item 3): yes votes from at least one
    third of the members and one third of all eligible voters (D18, D19). The vault cap and the bond amount
    change only through a proposal passed by at least two thirds of the members, and the vault never accepts
    `cap > MAX_CAP` (D20).
19. **Bonds:** slash reserve CS leave only by a `reserve` decision certified at `ceil(2N/3)` and held 7 days
    (D4, N4).
20. `address(this).balance ≥ gasPool`; POL leaves the vault only as refunds to registered submitters, each ≤
    `maxRefundPerTx`, and never touches users' USDC (D13, F6, F14). The refund of a withdrawal never takes the pool
    below half of `gasPoolTarget` (§6.3).
21. Every active relayer's node wallet, Polygon wallet and Polygon signing key are bound by `Bind` signatures
    verified in Registry, and in Bonds for its bond (D14).
22. A relayer's CS bond and owner share of rewards are credited only to its `csReturn`; `csReturn` changes
    and `leave` happen only with a valid `evmWallet` signature and a fresh `bindNonce` (D15). A full pause
    started by a second pauser lasts at most 72 hours unless renewed by a further distinct relayer (D16).
23. **`EXCHANGE`:** Token's `EXCHANGE` balance = Σ residuals of the open credits recorded in Token (P3), and after a bug
    `EXCHANGE` + the loss the bug caused = Σ residuals + the total a `voidShortfall` wrote off (revision 9.7); every
    debit is paid from its own credit's backing; `EXCHANGE` is never swept to dust;
    Exchange holds no csUSDC between calls; a debit is paid only within its credit's residual, so a false
    credit's debits are void; a shortfall exists only after a bug, and stops the debit channel until `EXCHANGE`
    covers it or a `voidShortfall` decision voids the named debits (N3). No burn request, credit, debit or mint
    order record is ever lost: kept in full in its source for the last 512, then in the relayers' archives and
    rebuildable by re-executing the source (C1, N2; revision 9.6 drops Token's and Exchange's roots); `toExchange` is
    refused for room only at 1,024 open credits, at 8 open credits of the caller, or at 768 for a caller with an
    open credit (P3, R1); a mint and a mint order are never refused by a table, a cap or a window other than the
    deposit-id window (N1).
24. **Copies:** a copy applies signer sets only in nonce order, each signed by `threshold()` of its current
    set, exactly as the vault; a certificate counts only signers who are members of the target's copy now;
    Bonds never counts a key it slashed for any certificate but `SignerSet`, and never refuses a set (M7).
25. **Certificates:** each certificate key is applied at most once per target; every certificate is bound to
    this bridge (Registry's key) and the Polygon chain id; no certificate changes a `Bind`, a key or a
    `csReturn` in Bonds; harmful facts and the band need a majority, two-thirds decisions and `BondClear`
    `ceil(2N/3)`.
26. **Delays:** a risk-raising decision takes effect in its target no earlier than 7 days after the
    certificate arrived (a replacing decision restarts the 7 days), and every hard cap is checked again there;
    the relayers apply the same 7 days to the band parameters and the price they put into `BandDay`.
27. **Deploys:** each contract's deploy transaction is at most 100,352 B as the node measures it
    (`to_byte_stream`, revision 9.5), and its byte code equals the reproducible build of the committed, pruned
    source and constants named by its pointer source (revision 9.6); the eight contracts deployed after
    `activateBootstrap` accept only the genesis of `SET0_HASH` (H6).
28. **Exchange:** the debits recorded while applying a credit sum exactly to its amount; each credit stays
    within its caps (H2); the `Payout` credits of an epoch never exceed its pot, and a closed epoch pays
    nothing (M10).
29. **Channels** (owner decision 2026-12-11, [§7.11](#711-channel-checksums)): in a settled bridge (no
    certificate signed and not yet applied), every target end of a channel has the same `count` and `acc` as
    its source end (for `mints`, as the accumulator over the finalized deposits), that is, it received the same
    set of records. No contract refuses anything because of it. A breach is published and investigated; the watchdog
    does not pause because of it, except (revision 9.23) a target of `mintOrders`, `credits` or `payouts` that applied
    a record its source never issued, which fails `applied-differs` ([§7.5](#75-watchdog-every-cycle)), in a settled
    bridge or not.
30. **Bonds, end of life** (Q2-B, revision 9.5; in Bonds since 9.6): while blocked, the bond of a node wallet that was a
    member at `blockedAt` is released only after a `bondRelease` decision, certified at a majority, has applied 7 days
    after arrival; never before `blockedAt + 730 days` unless a vault view of an hour after `blockedAt` shows
    `userUsdc` = 0 (key `final`), and never, for an early release, before `blockedAt + 365 days`, while the node
    wallet is in Bonds' copy, before `removedFromVaultAt + 30 days`, or without its `BondClear`; a slashed bond never.
31. **Bonds, former members** (revision 9.6): the bond of a node wallet that was ever a member of Bonds' copy leaves
    Bonds (`withdrawBond`, an early end-of-life release) only after a `BondClear` for its last `exitNonce`, certified at
    `ceil(2N/3)`, with the canonical `at ≥ max(exitAt, removedFromVaultAt) + 30 days`, the vault view showing
    `signerNonce ≥ exitNonce`, and the bond not slashed; only the final end-of-life release, the excess of a lowered
    bond, inert bonds and bonds of node wallets never members need none. **Inert bonds** (revision 9.7): a bond its
    owner has not locked, other than the bond of a set-0 member whose set-0 key signed the genesis Bonds applied
    (revision 9.8, review N-1: a set-0 member that did not sign stays inert), is never locked by membership, slashed,
    released by a status or touched by any certificate, and its owner can always withdraw it. No genesis, however
    its set 0 is written, locks the bond of a key that did not sign it.
32. **Custody and Bonds, slashing** (revision 9.6): every false claim Custody records names a key that was a member of
    its copy and is recorded once per key; Bonds slashes a locked bond only on a `FalseClaim` at a majority or by
    `slashUnbound`, and every slash it makes is the source of exactly one `Slashed`. Revision 9.7: every slash made
    from a `FalseClaim` should match a Custody record, or, once evicted, the archived record checked by replay (checked
    by the watchdog, item 38 of §3.3, since Bonds cannot; revision 9.8, review N-2); Bonds applies each `falseId` at
    most once, in a 2,048-bit done-set with no window, so no refused id blocks a later slash (revision 9.8, review N-3);
    an appealed slash leaves the reserve back to its `csReturn` 60 days after the appeal unless an `uphold` applied
    first; no reserve payout spends a slash under appeal, and the sum of the payouts never exceeds the free reserve at
    payment time, so Bonds' CS never falls below its liabilities (I4).
33. **Exchange, band** (revision 9.6): the held band changes only by a `BandDay` certified at a majority for a newer
    day, today or yesterday, with `ref` inside `held.ref × [(1 − BAND_DOWN_MAX)^d, (1 + BAND_UP_MAX)^d]`, never
    below 0.000001 nor above 10⁶, and `floor`, `ceil` inside the hard bounds of [§5.7.3](#573-asks-and-band).

---

## 11. Parameters

| Parameter | Initial | Changed by | Hard cap / rule in code |
|---|---|---|---|
| Operational threshold `T` | `max(2, min(N/2+1, 7))` | code | — |
| Unpause threshold `U` | `max(T, ceil(2N/3))` | code | — |
| Minimum signers for new deposits | 3 | code (vault) | — |
| Maximum relayers | 64 | code | — |
| Delegation minimum | 500,000 CS (D18) | vote | ≥ 500,000 CS |
| Delegation term | `coeff = 4` (`Anni`) | code | — |
| Minimum donors / max share of one donor | 1 / 100 % (revision 9.32; 2 / 70 % before) | vote | 1 to 64 / above 0, ≤ 100 % |
| Trusted participation | at least one block as a real trusted signer in the last 30 days, from daily participation reports (D18); `unknown` while fewer than 20 of the last 30 days have an accepted report | code | — |
| Full-node check | 5 blocks, the same for every relayer, derived from the day and the chain, uniform in `[1, head − 1,000,000]`, hash and previous hash compared, daily; unreachable = `unknown` (D18, finding 7) | code | — |
| Negative attestation outcome | more than half of the active relayers (finding 1) | code | — |
| Voters | ≤ 1,024; eligible with ≥ 500,000 CS of active one-year delegations from other wallets, attested daily; eviction of ineligible voters when room is needed (finding 3, D19) | code | — |
| Lost-key exit | `leave` without the Polygon wallet's signature after 180 days `Inactive` (finding 12) | code | — |
| Relayer bond | 100,000 CS at deploy, CS only (D18); a rise applies to new applicants only; a fall returns the excess to existing relayers after 30 days (D21) | two-thirds vote (D20) | ≥ `MIN_BOND` = 50,000 CS (code) |
| Admission after activation | community vote: 14 days in block time (Tally and Registry have no pause, Q6; [§8.5](#85-relayer-admission)); admitted as soon as yes ≥ ceil(N/3) of active relayers and yes ≥ ceil(E/3) of all eligible voters (registered before the application, relayers included); otherwise rejected at the end (D19); a passed application with stale conditions retries up to 90 days | code | — |
| Admission before activation | automatic when the relayer conditions are attested by more than half of the other applicants (D18) | code | — |
| Voters (who) | registered community node wallets with ≥ 500,000 CS of active one-year delegations from other wallets, plus the active relayers; one vote per application (D19) | code | — |
| Applications open at once | ≤ 8 | code | — |
| Cancel an application | 7 days after applying | code | — |
| Bootstrap | ≥ 3 founders; conditions attested by more than half of the other applicants; link by more than half of active founders | code | — |
| Founder cap rule (vault) | `cap ≤ 20,000 USDC` while `foundersInSet() ≥ threshold()` | code | — |
| Whitelist fallback | 30 days below 2 founders in the set | code | — |
| Vault cap | 10,000 USDC | two-thirds vote + `T` (D20) | ≤ 20,000 while founders reach `T`; ≤ `MAX_CAP` = 1,000,000 USDC (confirmed by the owner 2026-12-08); increases ×2 max per 7 days; not bound to the bonds |
| Conservative CS price | initial value set by the founders in the `link` attestation (F9) | vote | lowering immediate, raising after 7 days, at most ×2 per 7 days |
| Daily claim cap (rolling 24 h) | 2,000 USDC | two-thirds vote + `T` (D20) | ≤ cap / 5; increases after 7 days |
| Large-claim threshold / delay | 1,000 USDC per rolling 24 h without whitelist majority / 24 h | code | — |
| Minimum deposit / withdrawal | 5 USDC / 5 csUSDC | two-thirds vote; the deposit minimum also reaches the vault by a signed `MinDeposit` (D22) | deposit: 2–1,000 USDC on Credits (Token and the `minDeposit` decision, [§5.9.3](#593-gov); ≥ 2 so a mint to a new holder nets ≥ 1 csUSDC), within the vault's own 1–1,000 USDC, and a proposal is refused unless `minDeposit > bridgeFee`; `minWithdrawal − fee(minWithdrawal) ≥ 1` (L3): at least 1 csUSDC is left of a minimum withdrawal after the fee, checked on a change of `bridgeFee`, `bridgeFeeRate` or `minWithdrawal`; a minimum deposit of at least 2 with `bridgeFee ≤ 1` leaves at least 1 at every legal rate |
| `proofDepth` as time | `now − record.time ≥ proofDepth × 2,000 ms` | follows `creditsConfirmations` | — |
| Full-node check `minAge` | 1,000,000 blocks | code (a private test network uses 50) | — |
| `EVM_CHAIN_ID` | 137 (Polygon PoS mainnet); 80002 for Polygon Amoy; 31337 for Anvil test variants | compile-time constant | — |
| Bridge fee, `fee(a)` of an amount `a` deposited or burnt | `max(bridgeFee, floor(a × bridgeFeeRate))` in 10⁻⁶ units, never above `a`, per direction; no upper limit in money; none while blocked | — | — |
| `bridgeFee` (the minimum) | 0.05 csUSDC | vote | ≤ 1 csUSDC |
| `bridgeFeeRate` | 0.005 (0.5 %) | vote (majority; a raise waits 7 days, a cut applies at once) | 0 to 0.01, at most 6 decimals |
| Swap fee | 0.1 % (taker) | vote | ≤ 1 % |
| Gas fee on deposits (D13) | 0.1 POL at launch (owner, 2026-12-24; 0.01 POL before), 0 while the pool ≥ target; a deposit may send between the current fee and `gasFee` (F5); rationale: about two typical updates' gas, so 200 deposits fill the target, and the pool, which pays the relayers' gas for the vault, is full early; it is the code's top, which is inclusive, so a vote can only lower it | vote, then `GasParams` | ≤ 0.1 POL |
| Gas pool target | 20 POL (owner, 2026-12-30; 50 POL before); rationale: the refunds of withdrawals start after about 100 deposits, and the reserve of 10 POL is ten refunds at the per-call cap, some 200 vault updates at a typical 0.05 POL. Half of it is the reserve that withdrawals are never refunded from ([§6.3](#63-methods)) | vote | ≤ 500 POL |
| Refund caps | 1 POL per call (owner, 2026-12-25; covers 2,000,000 gas at 500 gwei), 2.5 POL per hour (two and a half calls at the per-call cap), gas price ≤ 500 gwei (Polygon PoS usually runs at tens to a few hundred gwei); only registered submitters; stipend 50,000 gas (F6) | vote | ≤ 5 POL, ≤ 25 POL, ≤ 5,000 gwei |
| Submit delay of relayers | vault updates: random 0–120 s; certificates to Credits: turns of 15 s ([§7.10](#710-certificates-and-relays)) | relayer software | — |
| Price band down / up (D11) | 5 % / 20 % per UTC day around `refPrice`; since revision 9.6 applied by the relayers in `BandDay` | vote | down 1–20 %, up 5–100 % (`BAND_DOWN_MAX` 20 %, `BAND_UP_MAX` 100 %, the ratchet Exchange checks per elapsed day, [§5.7.3](#573-asks-and-band)) |
| Band qualifying fill | 100 csUSDC, taker and maker wallets different (D17) | vote (amount) / code (wallet rule) | one of 10, 100, 1,000, 10,000 (revision 9.6: Exchange's accumulator thresholds) |
| Band idle days before decay | 3 | vote | 1–30 |
| Conversion at mint | 2 %, min 1, max 20 csUSDC (Mint) | vote | rate ≤ 10 %, max ≤ `CONVERSION_MAX_HARD` = 100 csUSDC (also Token's and Exchange's per-credit cap since revision 9.6) |
| Order limits | asks only (Q1): min 10 CS; ≤ 20 per wallet; ≤ 1,000 open asks, 1,100 records; a better ask evicts the worst of a full book (Task 12) | code | — |
| Reward epoch / participation | 7 days / 80 % | code | — |
| Owner share of rewards | 50 % | vote | 50 % to 80 % |
| Paid delegators per relayer | 16 (owner decision 2026-12-10; revision 8 said 100) | code | — |
| Digest period / divergence rule | 1 hour / 3 in 24 | code | — |
| Orphan rule | > 3 in 7 days → `Inactive` | code | — |
| Inactivity | < 50 % in 14 days | code | — |
| Conditions grace | 30 days | code | — |
| Bond lock after exit | 30 days after the vault removed the key, plus pauses started | code | — |
| Excess bond release after a decrease (D21) | 30 days after the change, plus pauses started | code | — |
| Pause limits | once per 7 days per relayer; deadline ≤ 1 h on `Pause` messages; withdrawals below `delayThreshold` continue under the undelayed test and the daily cap (D2); a mint conflict stops Mint's orders and the relayers fully pause Token (revision 9.6) | code | — |
| `fullPauseMax` (D16) | 72 h from the second pause; renewable only by a further distinct relayer | code | — |
| Credits signing depth | 10 blocks (≈ 13 s at the measured 1.26 s per block; owner's decision 2026-11-06, to be confirmed over a longer period, §13.2) | vote | ≥ 10 |
| Proof depth (F12) | `max(100, 10 × creditsConfirmations)` blocks | code | — |
| Withdrawal records kept in full | 256 to 511 (`WITHDRAWAL_BUCKET` 256); bucket roots folded every 1,024; ≤ 256 folds (D24) | code | — |
| Mint window | a deposit id below the attested `nextDepositId` + 4,096 and below `mintedBelow` + 256; 256 minted records kept | code | — |
| Service after permanent block | 12 months, bonds until supply < 1 % or 24 months | code | — |
| Migration fallback | 30 days | code | — |
| Governance window / delay / execution | 14 days / 7 days / 21 days | code | — |
| Version grace after retirement | 14 days | code | — |
| Prover share | 10 % of slashed CS, paid by a two-thirds vote | code | — |
| Appeal window | 30 days after the slash, in Bonds; automatic return 60 days after the appeal unless a two-thirds `uphold` (revision 9.7) | code | — |
| Slash reserve use | `yes ≥ ceil(2N/3)` of active relayers; CS only | code | — |
| Buyback slots | 1 hour; 168 slices per 7-day epoch from the genesis `t0`, moved by Token as credits; ≤ 25 fills per slice | code | — |
| csUSDC holders (D24) | `MAX_HOLDERS` about 20,000, the value that keeps Token's worst-case state ≤ 1.2 MB, fixed by Token's state test (Q4, owner 2026-12-11; 14,000 in the single contract); new holder ≥ 1 csUSDC; balances below 0.01 to dust | code | — |
| Parking (Token, revision 9.19) | from `HOLDER_CAP − 256` rows on; 256 rows below 1 csUSDC at a time; 8,192 buckets; the last 4 lists shown | code | — |
| Batches (revision 9.19) | 16 entries, 64 signatures, 20,480 characters a call | code | — |
| CS claims (Exchange) | 1,024, delivered to the claim's wallet (no return addresses in Exchange); a claim ≥ 0.001 CS is never dropped | code | — |
| Bond deposits (Bonds) | 64 unbound; stale eviction after 7 days (Task 3) | code | — |
| Certificate windows | 256 ids above each watermark; burn, credit and debit records kept 512 in full, with no roots since revision 9.6 (archives and replay); withdrawal records 256–511 with bucket roots of 256 folded every 1,024 (≤ 256 folds); no throttle (C1, N2, N4) | code | — |
| `toExchange` | 1 csUSDC to `dailyCap` per credit; swap fee on the whole amount, at least 0.05 csUSDC (P2, R1); ≤ 1,024 open credits (P3), ≤ 8 per wallet, the last 256 only for wallets with no open credit (R1; mints and slices take any free slot) | code | — |
| Exchange credit caps (H2) | kind 0 and 1: `MAX_CREDIT` = 200,000 csUSDC per credit and per rolling 24 hours, kind 0 only below `BUY_WINDOW` = 150,000 of it; kind 1 ≤ `CONVERSION_MAX_HARD` = 100 csUSDC (revision 9.6); kind 2 ≤ `SLICE_MAX` = 1,000 csUSDC | code | — |
| Mint order caps (Token, revision 9.6) | `net + fee + conversion ≤ MAX_DEPOSIT` = 1,000,000 USDC; `fee ≤ MAX_ORDER_FEE` (2 csUSDC) `+ floor(1 % × (net + fee + conversion))`; `conversion ≤ CONVERSION_MAX_HARD`; while Token is blocked the whole amount goes to `to` (revision 9.7); beyond the window `limit`, relayed again | code | — |
| `BondClear` (Bonds, revision 9.6) | `ceil(2N/3)`; the canonical `at = ceilHour(max(exitAt, removedFromVaultAt) + 30 days + Σ closed pauses the node wallet started)` (revision 9.7; Bonds checks `max(exitAt, removedFromVaultAt) + 30 days ≤ at ≤ now`, the signers the pauses; review L-e of revision 9.8) | code / relayer software | — |
| False-claim records (Custody, revision 9.6) | one per signer key of the copy's history (2,048); the last 256 in full | code | — |
| Signatures per `relay` | ≤ 64 (accumulation over calls only if the measurement of §13.2 item 18 fails, M9) | code | — |
| Token shortfalls | only after a bug: the debit range is refused and counted, the channel stops until `EXCHANGE` covers it or `voidShortfall` (two thirds, 7 days; ≤ 64 debit ids) voids the named debits (C1, N3, P3; revision 9.6) | code | — |
| Claims (Exchange) | relayers deliver a depositor's claim at once, every other claim of 0.1 CS or more untouched for 1 minute and every smaller one (from 0.001 CS) untouched for 30 days, up to 16 per cycle, oldest first, and from 128 claims up younger small ones (not within 10 minutes of their last change below 256) until the table is below 128 (revisions 9.21, 9.27 and 9.34), at about 0.02 CS a claim to the sending relayer; a claim untouched for 180 days may be evicted to the CS dust by a new claim when the table holds 768 claims or more; the dust joins the next pot (N8, P4, R4) | code / relayer software | — |
| Channel checksums | one counter and order-independent accumulator per channel end; alarm when the accumulators differ at equal counters, or when a target lags behind its source beyond the relay SLA (1 h by default); never a gate in a contract; a failure of the watchdog only for a record applied and never issued on `mintOrders`, `credits`, `payouts` ([§7.11](#711-channel-checksums)) | code / relayer software | — |
| `slashUnbound` grace | 7 days after Bonds applied the set (N5) | code | — |
| Risk-raising delay in the target | 7 days after the certificate arrives | code | — |
| Applicant bond safety valve | released 180 days after binding with no membership | code | — |
| Copy lag | alarm 1 h, pause 24 h | relayer software | — |
| Age of a watchdog verdict that may still sign | 60 s from the start of its reading ([§7.5](#75-watchdog-every-cycle)) | relayer software | — |
| `post` fallback | after 2 minutes without a peer's signature | relayer software | — |
| Byte code per contract | ≤ 90,000 B with `javac --release 11 -g:none`, no shrinker, measured on the pruned committed source (design target, revisions 9.5 and 9.6); deploy ≤ 100,352 B as `to_byte_stream` (CI gate) | build | hard limit 102,400 B per transaction (`to_byte_stream`) |
| State per contract | ≤ 2 MB; gate 1,638,400 B; 1 s per call at the maximum state (D24) | code | — |

**Where each governable parameter lives** (the `Decision` of a `param` goes to that contract; Gov keeps the
master copy; revision 9.6): Token: `bridgeFee`, `bridgeFeeRate`, `minWithdrawal`, `swapFee` (for `toExchange`); Mint: `bridgeFee`,
`bridgeFeeRate`, `minDeposit`, `conversionRate`/`Min`/`Max`, `swapFee` (for the conversion's fee); `bridgeFee`, `bridgeFeeRate` and `swapFee` live in
both Token and Mint, and a `param` on either goes to both (R2 as amended). The two check a value each against its own state (Token also that the fee leaves 1 csUSDC of `minWithdrawal`, Mint that `bridgeFee` stays below `minDeposit`), so one of them can refuse `cap` a value the other took and the two then hold different fees until a value both accept is decided: relayers propose a fee value only when both would take it, and `minWithdrawal` below 1.02 csUSDC, the only range where Token refuses a rate Mint takes, is never proposed; Custody: `creditsConfirmations` (and so
`proofDepth`); Bonds: none (`bondAmount` comes only from a decision of kind `bond`, D21); Exchange: none, it receives
no decision; the band parameters (`bandDown`, `bandUp`, `bandMinTrade`, `bandIdleDays`) and `conservativePrice` are
executed in Gov and read by the relayers for `BandDay`; Attest: delegation minimum, donors, maximum donor share;
Rewards: `ownerShare`; the vault: cap, daily cap, gas parameters, `minDeposit` (signed from `getApproved`).

---

## 12. Test plan

### 12.1 Executor harness (no node)

Each contract has its own harness run on both executors (community and official 1518), every answer
compared between the two (the comparison runs in CI), on the **deployable byte code** of that contract
([§5.15](#515-size-budgets-and-deploy)). Revision 8's harness scenarios (as built in Tasks 1–19) move to
the contract that now holds the code. New for revision 9 (ten contracts since 9.6):

- **Multi-contract harness.** The ten contracts deployed in one harness (wave 1 Registry and Bonds, wave 2 the
  other eight), with a relay simulator that signs certificates with test keys (eth-account), submits them in the
  stated orders and, in fault mode, withholds, delays, reorders, duplicates or replays them. Scenarios: genesis with
  ten relays and one `getGenesis()` hash; deposit with conversion through `Mint` and `MintOrder`; withdrawal
  through `Burn`; buy through `toExchange`; a proof in Custody, its `FalseClaim` to Bonds, then `Slashed` to Registry
  and Gov, an appeal in Gov; a leaver's bond released by `BondClear`; a day of fills and its `BandDay`; admission
  (conditions in Attest with `B` read from Bonds, vote in Tally, `activate` in Registry, new set to the eight
  copies); epoch with slices, accounting and `Payout`; governance decisions with their delays; block, end of life
  and migration.
- **Certificate engine** (every contract): type strings and vectors shared with the relayer
  (`testvectors/certs.json`, generated by eth-account and checked by `tools/vectors/verify_eip712.py`);
  thresholds `T`, majority and two thirds at N = 2…64; non-members, duplicates, unsorted or high-`s`
  signatures refused; replay to another bridge, chain id or type refused; done-sets at their windows;
  strict orders (`SignerSet`, `Burn`, `ExchangeDebits`); superseding by `seq`; 7-day delays and a newer
  decision replacing a pending one; nothing but risk-lowering applied while paused.
- **Copies**: the vault's own `SignerSet` vectors accepted by every copy; a lagging copy counting only its
  members; Bonds never counting a slashed key for anything but `SignerSet`, and still applying every set (M7).
- **Bonds trust boundary**: a certificate can never bind a key, a Polygon wallet or a `csReturn`; a key
  bound only by a set (never by `bindBond`) is not slashable: Custody records the false claim, Bonds answers
  `received`; a framing attempt (a set naming the attacker's key for an honest node wallet, then a false claim with
  that key) slashes nobody; an `Inactive` relayer's bond is not released without `Exiting`; a former member's bond
  is not released without its `BondClear` at two thirds, and a `BondClear` of an earlier `exitNonce` releases
  nothing; a self-proof (the prover is the node wallet or its `csReturn`) still slashes, with no prover share;
  **genesis lock by signature** (revision 9.8, review N-1): a genesis signed by more than half of set 0 locks only the
  signers' bonds, a set-0 member that did not sign stays inert (listed `unbonded`) until `lockBond()`, and a
  stranger's genesis whose set 0 names a founder's real key and wallets does not lock that founder's bond (a
  `FalseClaim` for the founder's key is then refused `state`, and the founder withdraws).
- **The four certificates of revision 9.6**: `FalseClaim` at a majority (at N = 14, 7 signatures refused, 8
  applied), once per `falseId` in the 2,048-bit done-set (revision 9.8: ids applied in any order, an id refused
  `state` holds back none of the 300 ids after it, `falseId` 2,048 refused `cap`), `received` for a released or
  slashed bond; `BondClear` at `ceil(2N/3)` (N = 7: 4
  refused, 5 applied); `BandDay` refused `cap` one tick beyond the ratchet, for an older day or a day before
  yesterday, applied at the edge, the band unchanged on a missing day; `MintOrder` at `T`, once per `depositId`, in
  any order, refused while Token is paused, refused `cap` above the hard caps and with a fee or a conversion while
  blocked, the conversion added to `net` at 1,024 open credits.
- **Key limits across lives** (P1): a relayer that exits, applies again with a new record and rotates up to 16
  times in each life is never refused a bind in Bonds, and `slashUnbound` never applies to it; a double
  rotation with neither key bound (N5) keeps the set chain moving.
- **Debits bound to credits** (P3): debits of a credit Token never recorded, of a settled credit, or above a
  residual are void and create no shortfall; a real user's rest is paid after a false credit.
- **Cross-contract invariants** checked after every step of the multi-contract scenarios: I1, I5, I23 and the
  copies at the same nonce once relays settle.
- **Mints**: `reportMintSigs` participation, orphan marks, `mismatch` at `T` other signers stops Mint's orders, no
  second conflict; the order arithmetic `net + fee + conversion = amount` with the swap fee on the budget.
- **Performance at the bounds** per contract: maximum state of that contract, every method timed on both
  executors, gate 1 s per call and 1,638,400 B of state; certificates with 43 signatures (two thirds of 64);
  `-Xint` informational.

### 12.2 Private Credits network

`ci/testnet` of the community node with `CONTRACTS=1`, mixed executors (`EXECUTOR_JAR_ALT`):

- the ten deploys by local compilation with the pointer source, each at most 100,352 B, and the verification
  script run against them (address formula, byte code equal to the build);
- the TO VERIFY items of [§13.2](#132-to-verify);
- the genesis; mints, burns with their `Burn` relays, asks and buys, `deliverCs`, state identical on all nodes;
- `post` signatures read back from Registry's transaction history;
- a node restarting and resyncing through all of it (`RESTART_AT`), with re-execution on;
- the token API (`tokens_cache=true`) showing csUSDC balances.

### 12.3 Polygon Amoy

Unchanged from revision 8 (vault deployment, deposits, claims, queue, caps, delay, pause limits keyed by node
wallet, block, migration, signer sets, founder removal, whitelist fallback, paused-mode claims, gas pool,
binding vectors, Foundry unit and invariant tests, shared EIP-712 vectors). The vault's constructor
`creditsContract` is Custody's key.

### 12.4 Relayers, end to end

A harness running N relayer processes against the private Credits network and Polygon Amoy (or a local Polygon
fork), with faults. Revision 8's scenarios stay, with these added:

| Scenario | Expected |
|---|---|
| `T − 1` relayers offline | Nothing minted, recorded or paid; resumes on return |
| A copy several sets behind | It counts only its own members; certificates needing new members wait; the watchdog alarms, then pauses after 24 h |
| `N − T + 1` relayers withhold every relay | Mints, `Burn` records, buys and payouts wait; nothing moves wrongly; users keep their Token balances |
| Peers' HTTPS unreachable | Signatures exchanged through `post`; mints continue |
| A majority certifies a `Burn` that differs from Token's request | The watchdog pauses; the victim's request is counted for reimbursement |
| 512 burns / 520 debits / 512 credits in one minute (C1, N2) | Every record accepted and certified in order, from the archive (checked by replay) if evicted; nothing is lost; no user refused |
| 512 `toExchange(1)` then a deposit (N1) | The mint applies; its conversion buys or returns the budget |
| Two rotations in a row, neither bound (N5) | Both `Bind`s relayed from Registry (any order); both sets signed; membership keeps moving |
| A relayer rotates in Registry only (H1) | Its `Bind` is relayed to Bonds before the set is signed; its new key stays slashable |
| `VoteOutcome` passed signed by `T` < majority (H4, N ≥ 14) | Refused; the applicant is not activated |
| `Slashed` without a slash in Bonds (H5) | The bond is released as on `Exiting`, after its `BondClear` |
| `T` relayers certify a false `ExchangeDebits` | Bounded by the `EXCHANGE` balance; the watchdog sees I23 break and pauses |
| A majority certifies a false `ExchangeCredit` (H2, P3) | Refused above the caps; within them asks are bought; its debits are void in Token, no shortfall; I23 holds. The relayers fail `applied-differs` and pause; the debits are applied after the operators accept that difference and unpause (9.23) |
| A relayer exits, applies again with a new record and rotates 16 times in each life (P1) | Bonds counts keys per bond record like Registry; every `Bind` binds; `slashUnbound` never applies |
| 1,000 `toExchange(1)` in a minute (P2, R1) | Each pays at least 0.05 csUSDC to the fund; a wallet stops at 8 open credits; from 768 open credits only wallets with none open are served; at 1,024 `toExchange` answers `limit`, mints skip the conversion |
| A stranger sends its own `Genesis` to a second-wave contract (H6) | Refused (`SET0_HASH`) |
| One relayer signs a false claim | Anyone proves it in Custody, also while Token is paused; the honest majority relays `FalseClaim`; Bonds slashes; Registry and Gov follow by `Slashed` |
| Unbonded member in Bonds' copy | Watchdog pauses the vault and Token; a slashed one only after 24 hours, or with `T` or more of them |
| A coalition of `T` signs a false claim and withholds its `FalseClaim` (N = 7) | The record stays in Custody; the watchdogs alarm; no `BondClear` reaches 5 of 7, so the coalition's bonds stay in Bonds; at N = 15 the 8 honest relayers apply it |
| A relayer leaves | Its bond leaves Bonds only after its `BondClear` (`ceil(2N/3)`, 30 days after the exit); with `N − ceil(2N/3) + 1` relayers silent it waits; a `BondClear` of an earlier exit releases nothing |
| A self-proof (the prover is the signer's node wallet or `csReturn`) | Bonds still slashes; no prover share |
| Two `Mint` hashes each reach `T` (mint conflict) | Mint stops orders; two distinct watchdogs fully pause Token and a third renews it after 72 h; the `conflict` decision ends Mint's `mismatch`; `U` unpause Token |
| `MintOrder` withheld by `N − T + 1` relayers | The deposit waits in Mint; released, the orders apply in any order |
| `BandDay` withheld; a `BandDay` one tick beyond the ratchet | The band is held and does not decay; the excess is refused `cap` |
| A stranger links a first-wave Bonds, then relays a `FalseClaim` for a founder's key and a `SignerSet` adding honest node wallets (C-1) | Refused (`state`) or without effect: the honest bonds are inert; their owners withdraw; Bonds is redeployed |
| `block` reaches Token before Mint, with mint orders pending (C-2) | Every pending order is credited in full to its `to` |
| A majority certifies a `FalseClaim` with no Custody record (H-1) | Bonds slashes; every honest watchdog fails the reverse check and pauses; the victim appeals; 60 days later `returnSlash` pays the bond back; with two thirds honest an `uphold` is never signed |
| Three relayers sign one leaver's `BondClear` a minute apart (H-2) | Identical struct hashes; the certificate applies |
| Token paused while 300 deposits arrive, then unpaused (H-3) | Orders beyond Token's window answer `limit`, are relayed again lowest first, from Mint's records or the archive; all 300 are credited |
| A `FalseClaim` relayed before its key's `Bind` reaches Bonds (M-1) | Refused `state`; the `Bind` is relayed; the `FalseClaim` then slashes |
| 257 proofs inside the signing depth (M-2) | The first false claim is evicted from Custody before it is signed; it is signed from the archive and applies |
| A burst of more than 512 burns in one block (M-3) | The records no getter showed are rebuilt by replay and certified in order |
| A credit's rest below 0.01 csUSDC across two debit ranges (M-5) | `EXCHANGE` keeps it; the second range applies; no shortfall |
| A stranger links a first-wave Bonds with a set 0 of its own two keys plus a founder's real set-0 key, signed by its two keys (N-1) | Bonds applies the genesis but locks only the stranger's two bonds; the founder's bond stays inert; the stranger's `FalseClaim` for the founder's key is refused `state`; no `uphold` or `reimburse` can reach it; the founder withdraws |
| The real genesis reaches Bonds with the signatures of 2 of 3 founders (N-1) | The third founder's bond stays inert and is listed `unbonded`; the watchdog pauses; the founder's software calls `lockBond()` after the genesis check; the pause is lifted |
| 257 false claims, then a genuine slash's record evicted from Custody (N-2) | Every honest watchdog reads the evicted `falseId` from its archive checked by replay; no `fabricated-slash`, no pause; `uphold` is voted from the archive |
| A former member re-bonds and leaves the new bond inert, its old key proven in Custody, then 300 padding proofs with keys of released bonds (N-3) | The old key's `FalseClaim` is refused `state` each time; the padding ones answer `received`; a coalition's real `FalseClaim` after them still slashes |
| A leaver held by 3 of 7 silent relayers signs a junk claim with its old key, a friend proves it (M-8, L-c) | The honest majority relays the `FalseClaim`; Bonds slashes; the leaver appeals; the 3 block the `uphold`; 60 days later `returnSlash` pays the whole bond, prover share included, to its `csReturn` |

### 12.5 CI

GitHub Actions in this repository: per contract, unit tests, the harness on both executors with trace
comparison, the state budget test, the **deploy-size gate** (the serialized deploy transaction of each
contract ≤ 100,352 B as `to_byte_stream`; the byte-code size with `-g:none` reported against the 90,000 B target),
and the bounds run;
the multi-contract harness on every push; the private network on demand and on `main`; the Polygon-fork
end-to-end tests nightly. Heavy jobs never run on the shared server.

---

## 13. Runtime facts and what is still to verify

### 13.1 Verified

| Fact | Evidence |
|---|---|
| Contract-to-contract calls fail on mainnet | Node: `Violations::SubsequentCall` for `@UsingContract`; executor 1518: `AccessControlException` on `invokeExternalContract` (analysis of 2026-10-30, harness). The relayers rely on it: a call made through another contract would leave no call row in a contract's history, from which rewards and pauses are derived. **Enabling such calls in a future network upgrade needs a review of the bridge first** (revision 9.12) |
| Contract → contract CS transfers are refused | `solver/src/smartcontracts.cpp` `test_violations` (`SourceIsContract`), `csnode/src/itervalidator.cpp` (`kContractViolation`) |
| Contract-emitted transfers carry no user data | `solver/src/smartcontracts.cpp` (≈ line 2328): emitted transfers rebuilt as plain transactions without user fields |
| Emitted transfers are paid by the caller | `prevalidate` requires the start transaction's `max_fee` to cover the new state and every emitted transfer; `walletscache.cpp` charges the initiator (security review, M8) |
| A `payable` that throws returns the CS | `walletscache.cpp` `invokeReplenishPayableContract` / `rollbackExceededTimeoutContract`; private network (5 nodes, CI run 42183949839, 2026-11-06): a 7 CS payment without user data was refused, the API answered "call to contract failed", the sender lost only the 0.0175 CS fee, the contract received nothing |
| `payable` receives the text user field | user field id 1 (`cs::trx_uf::ordinary::Text`) passed as `byte[]` (`api/src/executor.cpp`) |
| A call costs ≈ 0.0175 CS, independent of state size | `csnode/src/fee.cpp`: start tx 0.00874 (< 5 KB), new state 0.00874, execution 0.00874 CS per second |
| Time the node waits for the executor | `executor_receive_timeout` default 4,000 ms per node (`client/config/config.hpp`); consensus limit 60 s (`Consensus::TimeSmartContract`) |
| States above 8,192 bytes are not carried in blocks | `Consensus::MaxContractStateSizeToSync`; nodes re-execute or fetch them |
| `getBlockchainTimeMills()` returns block time | `api/src/executor.cpp`: the start transaction's block time; re-execution uses the explicit sequence (code read and review) |
| `getBalance` reads the current balance | `api/src/apihandler.cpp` `APIEXECHandler::WalletBalanceGet` |
| `sendTransaction` takes a `double` | `SmartContract` v3 API; 15 significant digits |
| Failed call keeps the old state | Harness: a throw after a write leaves the supply at 0 |
| Approvals scale | Harness: 2,000 deposits, 13 relayers, threshold 7: 14,000 approvals, 2,000 mints, no double mint, median 18 ms, p95 64 ms, max 1.2 s, state 1.8–15.8 KB |
| Same answers on the official 1518 and the community executor | GitHub Actions `probes.yml`, job "Executors", 2026-11-06: bridge probe (500 deposits, 13 relayers) and secp256k1 probe (50 signatures) with 0 differing steps |
| secp256k1 in Java | Harness: 50/50 signers recovered on both executors, 25 ms median, 63 ms max (community); tampered digest and high-`s` rejected. Slashing by proof works on 1518 |
| Polygon PoS finality | `finalized` 1–2 blocks (1–3 s) behind `latest` on `polygon-bor-rpc.publicnode.com`, 5 samples, 2026-12-09; no `safe` tag. For comparison Base `finalized` lagged 19–25 min (rejected, D23) |
| BSC finality (history, superseded by D23) | `finalized` 1–2 blocks behind `latest` (≈ 0.45–0.9 s) on mainnet and testnet RPCs, 2026-11-06 |
| USDC on Polygon PoS | Circle's address list: native USDC `0x3c499c542cEF5E3811e1192ce70d8cC03d5c3359`; CCTP domain 7 (Standard transfers); Kraken lists USDC and POL withdrawals on Polygon (fee page, 2026-12-09); other EU exchanges unconfirmed |
| Delegations readable from the node API | `api.thrift` `DelegatedItem` (`wallet`, `sum`, `validUntil`, `fromTime`, `coeff`); contracts cannot read them |
| 1-year delegations | `coeff = Anni = 4` for a term ≥ 4 × 7,862,400 s; timed delegations cannot be withdrawn before expiry; minimum 5 CS (`csnode/src/nodecore.cpp`, `itervalidator.cpp`) |
| Mainnet block interval | Last 100 blocks of the owner's mainnet node (2026-11-06): mean 1.26 s, median 1.21 s, max 4.2 s; node logs to 2026-10-24 show no uncertain-block, fork or block-removal event |
| Block time on a real network | Private network: `getBlockchainTimeMills()` in two calls 23.2 s apart (wall clock) returned values 22.7 s apart, 1.1–1.6 s ahead of the sender's clock, recorded identically on all 5 nodes (re-execution while syncing not covered) |
| `payable` with user data | Private network: 11 CS with text user field `bond:relayer-1` accepted; the contract received 11 CS and the exact user data |
| Emitted transfers on a real network | Private network: `sendTransaction(contract, wallet, 3, userData)` delivered exactly 3 CS with no user fields (type 16); an emitted transfer to another contract failed the whole call ("call to contract failed", no CS moved, state unchanged) |
| `getBalance` is not a usable eligibility source | Private network: the contract read 290.004 CS for a wallet the API reported at 299.948 CS around the same time |
| Same state on every node | Private network: the probe contract's state hash was identical on all 5 nodes |
| Executor speed in CI | GitHub runner: approval median 2.7 ms (1518) / 2.9 ms (community), state 1.8–5.3 KB over 500 deposits; secp256k1 recovery median 13.6 / 13.9 ms |
| Staking rewards are on on mainnet | Mainnet node log, 2026-11-05: "stakingOn = true, miningOn = true, blockReward = 1.00" (L8 resolved) |
| Delegation to a contract is refused | `itervalidator.cpp` (`kTransactionProhibited`) |
| Sandbox classes | `BigDecimal`, `BigInteger`, `TreeMap`, `String.format` need no permission (`PermissionsManager.java`); `SigProbe` runs under it |
| Transactions above 100 KiB are refused, deploys included | `Consensus::MaxTransactionSize = 100 * 1024` (`solver/src/consensus.cpp:88`), checked on the whole serialized transaction (`csnode/src/itervalidator.cpp:530`), in consensus (`trustedstage1state.cpp:222`, `smartcontracts.cpp:1193`); the API caps each Thrift string at the same value (`api/src/csconnector.cpp:32`); private network CI run 48632229939 (Task 20) could not deploy the single contract (node `a8b90e2b`, knowledge `platform/max-transaction-size`) |
| No compression of deploys | size checks use the uncompressed `to_byte_stream()`; the executor takes raw class bytes |
| The deploy source is not checked | only "non-empty" (`apihandler.cpp:956-958`, `smartcontracts.cpp:1079-1082`); never compiled nor compared with the byte code; the executor receives only byte code |
| Contract address | `blake2s(deployer key ‖ innerID as 6 bytes LE ‖ concat(byte code))`, the source excluded (`smartcontracts.cpp:442-469`, checked in `itervalidator.cpp:163-171`) |
| Size of the single contract | 576,068 B of source; 303,299 B of byte code with `javac --release 11 -g:none` (60 classes), 338,053 B by default; constant pools 57 % of the byte code (split study, 2026-12-10) |
| Measured shrinker gain | ProGuard 7.7.0 on the single contract (`-g:none`): 290,957 B shrinking and optimizing (−4 %), 273,803 B also renaming non-serialized members (−10 %); the 25 serialized classes keep names, `serialVersionUID` and fields (2026-12-10); the study had estimated −25 % to −40 % |
| Per-call cost of state | ≈ 20–22 ms per MB per call on both executors (state-size probe, CI run 48330833359); the mainnet node runs the executor with `-Xmx768m`, shared by all contracts (D24) |
| The single contract at its bounds | every call below 1 s on both executors at 1,276,468 B of measured state (worst median 172 ms, worst maximum 343 ms; CI run 48607131176, Task 19); synthetic worst case 1,619,339 B |
| Official executor race | 1518's `SmartContractConstants` keeps per-call constants in a `WeakHashMap` keyed by a boxed thread id: ≈ 0.1–0.5 % of deploys fail with "contract constants is null" (fixed in the community build 7b3e0d32; the harness retries on the official jar only) |
| Pointer-source deploys of realistic size | Split plan Task 3, private network CI run 48784317583 (2026-12-11): the node enforces `to_byte_stream()` at exactly 102,400 B (102,401 refused "Transaction is too large."), the Thrift API size is not enforced; a 75 KB deploy with its pointer source landed on 5 nodes with mixed executors, equal state, callable, `verify_deploy.py` exit 0, fee 14.30 CS (71.64 CS at 102 KB) |
| Per-contract base and the Custody split | Re-partition study (2026-12-11, `notes/2026-12-11-bridge-repartition-study.md`, local; Temurin 11.0.25+9, `-g:none`): the irreducible base of a contract with copy, certificates, genesis, snapshot and channels is 42,816 B (36,459 B pruned, ProGuard 7.7.0 shrink-only); Custody's partial port 109,103 B (100,808 B pruned, deploy 111,268 B); its records-and-proofs half 63,441 B (54,029 B) and its bonds half 93,116 B (85,201 B); the deploy stream adds 1.2–2.2 KB; pruning saves 10–15 %, inline concatenation 2–3 % |
| Pruner saving, measured | Task 8b, `contracts/credits/README.md` (Pruning): source-level pruning keeps 75–94 % of ProGuard's shrink-only saving (base probe 42,816 → 37,324 B, Custody partial port 109,103 → 102,870 B, records half 63,441 → 54,587 B, Bonds half 93,116 → 87,195 B); lever 2 (`Eip712` and `Keccak` merged into `Enc`) a further 1.7–2.0 KB per contract |
| Ten contract states on one executor heap | Split plan Task 36, CI run 50634159754 (commit `df88bbd`, both jars, `-Xmx768m`): the ten states at their bounds serialize to 2.72 MB (spec estimate 3.5–4 MB; the builders reach 16–99 % of the synthetic targets), slowest certificate call 255 ms at 43 signatures and 316 ms at 64, slowest call 447 ms, no call above 1 s, no `OutOfMemoryError`, 0 differing trace steps; the heap fills to the cap but a full collection leaves 34–62 MB live |
| The ten contracts on a real network | Task 37, CI run 50688599645 (2026-12-20, commit `4a05985`): ten deploys verified by `verify_deploy.py`, `Genesis` equal on all ten and on all 5 nodes, a restarted node resynchronised to equal state hashes, a `BandDay` applied, 28 channels aligned; deploy fee 14.3039 CS each, relay 0.0176 CS, `SignerSet` to nine copies 0.158 CS, relay latency median 6.8 s and maximum 58.0 s |
| Getters that read block time fail as plain getters | Task 37: a getter that calls `getBlockchainTimeMills()` (`getTime`, `getBandDay`, `getCertDone`, ...; `getMarket` and `getPause` did until revision 9.30) sent as a plain getter (`forgetNewState`) is answered with status 0 and the value `Credits Node error: Failure: `; sent as a **signed call** it answers with the value. Relayers send such getters as signed calls or use their own clock |
| csUSDC credited only by relay is not in the node's holder list | Task 37, node `api/src/tokens.cpp` (`initiateHolder` only on `transfer` and `transferFrom`): `TokenBalancesGet` lists a wallet only after a standard transfer; wallets credited only by `MintOrder` or `ExchangeDebits` are absent and `TokenInfoGet` undercounts holders, though `balanceOf` and `totalSupply` are right. Wallets and explorers that read the token cache will not show those balances (`register()` lists the caller) |
| A refused call gives no reason | Task 37 run 50688599645, six cases, node `apihandler.cpp`: a call whose contract throws answers status 1 and `call to contract failed`; the exception's text never reaches the API. Returned answers are readable ([§7.10](#710-certificates-and-relays)) |
| Amounts with six decimals through `sendTransaction` | Task 37: `deliverCs` of 2277.700020 CS paid exactly that amount |
| `TransactionsGet` returns the arguments of `post` | Task 37: found by `smartContract.method == "post"` with its three arguments (type, key, signature) |
| A syncing node re-executes with the block times of the others | Task 37: a node stopped 44 s at sequence 3200 and restarted had the same state hash of all ten contracts as the other four |

### 13.2 TO VERIFY

On the private Credits network unless noted (block time on live nodes, refused payments,
emitted amounts and failed-call reporting are verified in [§13.1](#131-verified)):

1. **Verified (Task 37, run 50688599645):** a node that synced re-executed with the others' block times. Block time from `getBlockchainTimeMills()` during re-execution by a node that syncs.
2. **Verified (Task 37):** a 6-decimal amount (2277.700020 CS) arrives exactly. Amounts with many decimals through the `double` of `sendTransaction` (whole amounts verified).
3. Why `getBalance` inside a contract differs from `WalletBalanceGet` (not used by the design).
4. **Answered (Task 37, run 50688599645):** a refused call answers status 1, `call to contract failed`, without the reason; a getter that reads block time fails as a plain getter and must be a signed call ([§13.1](#131-verified)). How the API reports failed `relay`, `mint` and `burnForEvm` calls to relayers and users.
5. Credits reorganisation depths on mainnet over a longer period: the owner set `creditsConfirmations` = 10 from 100 block intervals and logs with no fork event (2026-11-06); a longer observation must confirm it, and `proofDepth` keeps a wider margin for proofs meanwhile (F12).
6. **Verified per contract and for the ten together (Tasks 8, 19 to 36; run 50634159754).** Performance at the bounds of [§5.11](#511-bounded-state-and-work) on both executors, per contract (measured for the single contract in Task 19, [§13.1](#131-verified)).
7. **Partly (Task 37):** only wallets that made a `transfer` or `transferFrom` are listed ([§13.1](#131-verified)). The token cache shows csUSDC balances after mints, burns, fills and internal moves.
8. Whether the node API can read delegations at a given block; if not, `conditions` reflect the
   state at read time (first hour of the UTC day), as specified (finding 8).
9. That `PoolInfoGet` answers by sequence on full and pruned nodes as the full-node check assumes
   (block hash, previous hash); whether the API can return the node's own public key, so that a
   mismatch with the node wallet fails the check (finding 7).
10. The history a community pruned node keeps (`prune_keep_blocks` and checkpoints; snapshot nodes
    about 2–3 days), to confirm that blocks older than `head − 1,000,000` are absent from any
    pruned node (finding 7).
11. **csUSDC holder count against the state bound: closed by D24** (2 MB per contract, compact encodings,
    minimum-balance policy, `MAX_HOLDERS` 14,000 in the single contract; about 20,000 in Token by Q4, 2026-12-11).
12. **Polygon specifics (D23).** The Polygon Amoy faucet and its requirements; at least two
    independent Polygon PoS RPC providers for relayers (`polygon-bor-rpc.publicnode.com` answered
    on 2026-12-09, `polygon-rpc.com` refused the probe); the gas actually used by each refunded vault
    update and deposit on Amoy, to confirm the POL gas-pool values of [§11](#11-parameters); USDC
    and POL withdrawal on Polygon from EU exchanges other than Kraken.
13. **Measured (Tasks 6b to 33):** all ten are within 90,000 B but Attest (94,966 B, owner-approved target 95,000 B); the pruner's saving is in [§13.1](#131-verified). **Byte code per contract** with `javac --release 11 -g:none` on the pruned source: the base and the Custody and
    Bonds halves are measured ([§13.1](#131-verified)); the other projections of [§5.15](#515-size-budgets-and-deploy)
    are the Task 6b spike's live code plus the measured base calibration, ±8 KB. The implementation plan measures
    each contract as it is built, against the 90,000 B target, Exchange and Bonds first; what the source-level pruner
    achieves against the ProGuard shrink-only bound (10–15 %) is measured by its first task. Also to verify there: the
    pruned `gen/` keeps every serialized field and `serialVersionUID`, so the state a contract writes is the same as
    with the unpruned source.
14. **Verified** by the split plan's Task 3 ([§13.1](#131-verified)): a 75 KB deploy with a pointer source,
    `SmartContractGet` returning the pointer source and the classes, the address formula recomputed by the
    verification script.
15. The reproducible build: the same bytes from the same commit on two machines with the pinned JDK.
16. Executor parity (1518 and community) of each of the ten contracts and of the multi-contract scenarios.
17. **Measured (Task 37):** median 6.8 s, maximum 58.0 s (`SignerSet` to nine copies). Relay latency in practice: credit to Exchange and debit back, `Burn` to Custody, `Mint` to Mint and `MintOrder` to
    Token (the two hops of a deposit), `FalseClaim` to Bonds, set to nine copies.
18. Certificate cost at the bounds (M9): 43 signature recoveries (two thirds of 64) in one call, at each
    contract's maximum state, on both executors.
19. **Verified (Task 37).** That `TransactionsGet` (or another node API call) returns the arguments of `post` calls to Registry, so
    that signatures can be exchanged through the chain.
20. **Measured for ten (Task 36, run 50634159754):** 2.72 MB serialized, heap at the cap with 34–62 MB live after a full collection ([§13.1](#131-verified)). Ten contract states at their bounds on one node's executor heap (`-Xmx768m`; ≈ 3.5–4 MB serialized, against
    ≈ 3.3 MB for seven; measured 2.72 MB), with calls to different contracts in the same blocks.
21. **Measured (Task 37):** 14.3039 CS per deploy, `SignerSet` to nine copies 0.158 CS. The deploy fee of each of the ten contracts at its measured size (the 50–100 KiB level, ≈ 14–18 CS), and the ten
    `Genesis` relays and nine-copy `SignerSet` relays per set change in fees and latency.
22. **The call history for replay** (revision 9.7, review M-3): that the node API (`TransactionsGet` or another call)
    returns, for every transaction to a contract in chain order, its source, method, arguments, amount, user data,
    block time and outcome (failed calls included), on a full node; and that a replay of Token, Mint, Custody and
    Exchange from it reproduces their records and hourly snapshots on the community executor within the relay SLA.

---

## 14. Open decisions

These need a decision by the project owner. Until then the text follows the current decision.

| # | Topic | Current decision | Review concern | Options |
|---|---|---|---|---|
| D1 | Price limits on automated purchases (H8, M3) | **Decided 2026-11-06.** No price limit of their own on automated purchases (the daily band of D11 applies to every order): the conversion at mint is small (≤ `conversionMax`) and a free market rewards whoever sells CS; the buyback is spread in hourly slices of 1/168 of the epoch fund (option d) | — | — |
| D2 | Single-relayer pause (H2, former §14.3) | **Decided 2026-11-06.** Withdrawals below 1,000 USDC continue during a pause, within the daily cap; one pause per relayer per 7 days; an unfounded pause makes the pauser `Inactive` for 30 days ([§8.9](#89-pause-and-unpause)) | — | — |
| D3 | Objection during the 7-day wait (M6) | **Decided 2026-11-06: removed.** Admission is automatic; only a `T` attestation of ineligibility rejects an applicant. *Admission superseded by D18 (2026-12-08): automatic only before activation, by community vote after.* | — | — |
| D4 | Use of the slash reserve | **Decided 2026-11-06.** Never used at once; 30-day appeal window for the slashed relayer; any use (return after a successful appeal, users' reimbursement, prover's share) only by a two-thirds vote of active relayers ([§8.8](#88-slashing-by-proof)) | — | — |
| D5 | Provisional values | **Confirmed 2026-11-06.** As in the text | — | Bids in the book (yes); taker pays 0.1 % also on the conversion at mint, not on the buyback; owner share 20 % and the 100 largest delegators; participation 80 %; new-entrant bond: CS plus USDC on the vault (at least 50), no csUSDC (D6; superseded by D18: 100,000 CS for everyone); initial vault cap 10,000 (hard 20,000 while founders reach `T`); daily cap 2,000 rolling (≤ cap / 5, was 5,000 per UTC day); minimum 5 USDC; prover share 10 % |
| D6 | Bond assets (C2) | **Decided 2026-11-06.** CS on Credits plus USDC on the vault (at least 50) for the required value; no csUSDC; only CS counts for the cap bound. *Superseded by D18 (2026-12-08): CS only, 100,000 CS.* | — | — |
| D7 | Who deploys the contracts, and the initial founders | **Decided 2026-11-06.** One person deploys, with no privileges; the bridge activates only with at least 3 eligible founders, who attest each other ([§5.14](#514-bootstrap-and-genesis)). *Founder bond and conditions superseded by D18 (2026-12-08): 100,000 CS, no USDC; the D18 conditions.* | — | — |
| D8 | Minimum CS share in a new entrant's bond (N1) | **Decided 2026-11-06.** At least half of the required value in CS (`bondCs × entryPrice ≥ R / 2`), the rest CS or USDC on the vault (≥ 50); the activation check (I18) stays. *Superseded by D18 (2026-12-08): the bond is 100,000 CS; the I18 cap bound was later removed by D20.* | — | — |
| D9 | Escalation of a pause (N2) | **Decided 2026-11-06.** A second, distinct relayer pausing while a pause is open makes it a full pause on that chain (small burns and claims stop); both pausers bear the pause limits ([§8.9](#89-pause-and-unpause)) | — | — |
| D10 | Bootstrap protection (N6) | **Decided 2026-11-06: (a).** Operational defence only (publish the Credits address after the link, with the founders' node wallets; `activateBootstrap` callable only by an applicant). Owner's assessment: a takeover needs several strangers with 1M CS (500,000 CS since D18) of one-year delegations each and gains nothing, so it is not expected; if it happens, the project redeploys and no user funds are at risk | — | — |
| D11 | Price band (owner's proposal, 2026-11-06) | **Decided 2026-11-06.** Asks and bids within −5 % / +20 % of a daily reference price (previous day's VWAP of fills ≥ 100 csUSDC; the conservative price at the opening); anti-freeze decay after 3 idle days; all configurable by vote within hard caps ([§5.9](#573-asks-and-band)). Refines D1: free market inside the band | — | — |
| D12 | Return of a relayer's USDC bond (owner, 2026-11-06) | **Decided 2026-11-06.** The Polygon return address is fixed when the bond is first paid; after leaving, the bond is released with the relayers' signatures from 30 days, or by the relayer alone with `reclaimBond` from 60 days if no slash reached the vault. *Superseded by D18 (2026-12-08): there is no USDC bond; `depositBond`, `releaseBond`, `reclaimBond` and `slashBond` are removed.* | — | — |
| D13 | Gas for vault updates (owner, 2026-11-06) | **Decided 2026-11-06; fee changed 2026-12-24.** A small POL fee on deposits (0.1 POL at launch by the owner's decision of 2026-12-24, the top the code allows, so that a vote can only lower it; 0.01 POL before; 0 while the pool holds its target, 20 POL since 2026-12-30 (50 before); originally 0.0001 BNB and 0.05 BNB on BSC, converted by D23) fills a gas pool in the vault that refunds whoever submits a signed update; relayers submit automatically after a random delay; no USDC→POL conversion in the vault (a DEX call would add attack surface, sandwich risk and a dependency) ([§6.3](#63-methods)) | — | — |
| D14 | Relayer wallets (owner, 2026-11-06) | **Decided 2026-11-06.** Two wallets per relayer: the node wallet on Credits (bond, delegations, Credits transactions, rewards) and a Polygon wallet (POL, USDC bond, refunds, bond return; *the USDC bond is removed by D18*); the software generates a Polygon signing key with no funds; the three are bound by `Bind` signatures the Credits contract verifies; no separate operator or owner wallet ([§4.1](#41-identities-of-a-relayer), [§7.8](#78-keys)) | — | — |
| D15 | Node wallet is a hot key (F1, third review) | **Decided 2026-11-06: (A).** A Credits `csReturn` address is part of `Bind`, signed by the cold Polygon wallet; the CS bond and the owner share of rewards are credited there; `setRelayerReturn` and `leave` need a Polygon-wallet signature with the next `bindNonce`; a successful appeal returns the bond to `csReturn` ([§4.1](#41-identities-of-a-relayer), [§3.2](#32-what-is-protected)) | — | — |
| D16 | Expiry of a full pause (F4, third review) | **Decided 2026-11-06: (A).** A full pause started by a second pauser lasts at most 72 hours, then falls back to the single-level pause of D2 unless a third distinct relayer renews it (counting as its one pause per 7 days); the `mint-mismatch` full pause is unchanged ([§8.9](#89-pause-and-unpause)) | — | — |
| D17 | Band ratchet and decay (F7, F8, third review) | **Decided 2026-11-06.** Only the wallet check: a fill counts for `refPrice` only if taker and maker wallets differ. The band stays −5 % / +20 % and the anti-freeze decay stays as in D11. Accepted residual risks: with several wallets the reference can still be pushed up 20 % a day and honest asks parked; after a long quiet period the decay can bring the reference close to zero ([§3.3](#33-what-is-not-protected) item 8, [§5.9](#573-asks-and-band)) | — | — |
| D18 | Relayer admission and bonds (owner, 2026-12-08) | **Decided 2026-12-08.** Every relayer, before and after activation, needs: a bond of exactly 100,000 CS on Credits (no USDC bond for anyone); at least 500,000 CS of incoming one-year delegations (`coeff` = `Anni`) from wallets other than the node wallet (2 donors, none above 70 %, carried over; *since revision 9.32, owner, 2026-12-29: one donor is enough*); to have been a real trusted signer in consensus rounds in the last 30 days; a full node. These are attested by relayers (delegations from the node API, participation from daily reports computed from the `realTrusted` mask as in the CCS design, full node by a random old-block check). Before activation anyone meeting them is a founder automatically. After activation the same conditions plus approval by the community nodes trusted in the last 30 days: majority of votes cast within 14 days, quorum one third of eligible voters; otherwise rejected, bond back after 7 days. *The vote rule is replaced by D19 and the fixed bond made changeable by D20 (2026-12-08).* The value-based bonds (1,000 USDC / 10 % of the vault / 5,000 USDC), the half-in-CS rule and all USDC bonds are dropped ([§5.10](#563-bonds), [§8.5](#85-relayer-admission), [§5.14](#514-bootstrap-and-genesis)) | — | — |
| D19 | Voter set and approval rule of the community vote (owner, 2026-12-08; review 2026-12-08, finding 5) | **Decided 2026-12-08.** Replaces the D18 vote rule. Voters: registered community node wallets with at least 500,000 CS of active incoming one-year delegations (`coeff` = `Anni`) from other wallets, the same delegation rule as relayers, attested by the relayers (`voters` attestation); the "trusted in the last 30 days" requirement applies to relayers, not to voters. Active relayers vote too, because they were chosen already. An applicant meeting the relayer conditions is admitted as soon as it has yes votes from at least one third of the active relayers **and** yes votes from at least one third of all eligible voters (relayers included); no majority, quorum or early-pass rule. Not reached within 14 days (the clock stops while paused): rejected, bond back after 7 days. Only voters registered before the application count. The 500,000 CS delegation requirement is what makes voters costly to multiply; the residual risk is one holder backing several voters with 500,000 CS each ([§3.3](#33-what-is-not-protected) item 10, [§9](#9-failure-cases)) | — | — |
| D20 | Bond amount and vault capacity (owner, 2026-12-08; review 2026-12-08, finding 6) | **Decided 2026-12-08.** The bond is 100,000 CS at deploy; any active relayer may propose a new amount, which passes with at least two thirds of the active relayers and applies to later applications (existing relayers keep their bond; a decrease returns the excess after 30 days, D21; never below 50,000 CS). The vault cap is no longer bound to the bonds (the I18 bound and its automatic "lower cap" proposals are removed): it changes by a relayer proposal passed by at least two thirds of the active relayers, decreases at once, increases at most ×2 per 7 days, ≤ 20,000 USDC while the founders reach `T` alone, never above `MAX_CAP` = 1,000,000 USDC in code (confirmed by the owner 2026-12-08); `dailyCap ≤ cap / 5` stays. Above the value of the bonds the vault rests on trust in the relayers plus the daily cap, the 24-hour delay, the pause and slashing ([§3.3](#33-what-is-not-protected) item 12) | — | — |
| D21 | Lowering the bond (owner, 2026-12-08) | **Decided 2026-12-08.** When the bond amount is lowered, each relayer's excess over the new amount returns to its `csReturn` 30 days after the change, not while paused, void if slashed before; the bond can never go below 50,000 CS (`MIN_BOND`, code) ([§5.10](#563-bonds)) | — | — |
| D22 | Minimum deposit changeable (owner, 2026-12-09) | **Decided 2026-12-09.** `minDeposit` (5 USDC at deploy) changes by a relayer proposal passed by at least two thirds of the active relayers; it applies on Credits at once and on the vault through a signed `MinDeposit(uint64 nonce,uint256 amount)` (nonce kind 7, refunded like other updates); bounds in code 1–1,000 USDC and greater than `bridgeFee` ([§6.2](#62-eip-712), [§6.3](#63-methods), [§11](#11-parameters)) | — | — |
| D23 | Chain and stablecoin (owner, 2026-12-09) | **Decided 2026-12-09.** The bridge moves from BSC + USDT to **Polygon PoS + native USDC** (`0x3c499c542cEF5E3811e1192ce70d8cC03d5c3359`, 6 decimals). Reason: in the EU, after MiCA, retail users can no longer easily obtain USDT (delisted on regulated exchanges) or BNB (Binance restricted its EU service), while USDC is MiCA-compliant and Kraken lists USDC and POL withdrawals on Polygon. Polygon `finalized` lags 1–3 s (Base, the other candidate, lags 19–25 min). Consequences: Credits token **csUSDC** "Credits Bridged USDC", 6 decimals, same units as USDC (no ×10¹⁰ scaling, no multiple-of-10¹⁰ rule); contracts `UsdcVault` (EIP-712 domain `CreditsUsdcVault`, version 1) and `CsUsdcBridge`; gas and the gas pool in POL with new values ([§11](#11-parameters)); `EVM_CHAIN_ID` 137 on mainnet, 80002 on Polygon Amoy, 31337 on Anvil; identifiers renamed `evmWallet`, `evmSigner`, `burnForEvm`, `evmAddress`, `evmTxHash`; new accepted risks: issuer freeze and Polygon validator set ([§3.3](#33-what-is-not-protected) items 13–14). Earlier decision rows have been rewritten in Polygon/USDC terms; BSC measurements and the BSC look-alike token note are kept as history | — | — |
| D24 | Contract state budget and holders (owner, 2026-12-09; amended 2026-12-10) | **Decided 2026-12-09.** State budget 2 MB (was 1 MB; measured ≈ 20 ms per MB per call, executor `-Xmx768m`), applied per contract since D25; compact binary encodings (Credits keys as 32 raw bytes, amounts as `long` 10⁻⁶ units); csUSDC holder policy: a new holder entry needs a resulting balance of at least 1 csUSDC, balances below 0.01 go to dust and the entry is removed; the holder cap is set by the budget. **2026-12-10:** 16 payees per relayer and `MAX_HOLDERS` 14,000 ([§5.5.2](#552-ledger-holders-and-the-exchange-account), [§5.11](#511-bounded-state-and-work)) | — | — |
| D25 | Size of the Credits side (owner, 2026-12-10) | **Decided 2026-12-10.** The single contract (≈ 300 KB of byte code) cannot be deployed under the node's 100 KiB transaction limit; the owner chose to split it rather than ask the official team for special order 26. The contracts are coordinated by relayers with EIP-712 certificates signed at `T` (majority and two thirds where the decision needs them), each keeps its own copy of the signer set updated by nonce as the vault, and every deploy carries byte code with a pointer source verified by a reproducible build. The study proposed five contracts; after the measured shrinker gain (−4 % to −10 %), revision 9 uses seven of at most about 70 KB each without a shrinker: Token, Custody, Exchange, Registry, Attest, Tally, Gov ([§5](#5-credits-contracts)). Owner questions left: Q1–Q8. Revision 9.5 (owner, 2026-12-11, after the measured spike): target 90,000 B, gate 100,352 B, Q2 option (B). **Revision 9.6 (owner, 2026-12-12, after the Task 9 stop and the re-partition study): nine contracts** (Token, Mint, Custody, Bonds, Exchange, Registry, Attest, Tally, Gov), slashing by `FalseClaim` certificate with bonds released by `BondClear`, the band by `BandDay`, mints in two hops (`Mint`, `MintOrder`), the source-level pruner as a precondition ([§5](#5-credits-contracts), [§3.3](#33-what-is-not-protected) items 25 and 32–37). **Revision 9.9 (owner, 2026-12-19, after the Task 31 stop: Tally with accounting measured 112,329 B): ten contracts**, the reward accounting in a new **Rewards** contract ([§5.9.4](#594-rewards)); Attest target 95,000 B (owner, 2026-12-19) | — | — |

---

### 14.1 Tools for relayers and users (to design later)

Every governance and operator action in this spec must be simple for a relayer operator: no
hand-built transactions. To be designed after the spec is approved:

- **Relayer console**, in the node wallet or a web app: status of the own relayer (active,
  participation, divergence marks, bond lock dates); open proposals with one-click votes; pause
  and unpause with the evidence shown; admission, rotation, exit, bond withdrawal, appeal; the
  reward claims (`claimCs`) and the return address.
  Now planned in the relayer plan (`2026-12-08-relayer.md`, owner request 2026-12-09): Task 34,
  a command-line interface `relayer ctl` that covers every operation, and Task 35, a web console
  with lower priority. Both are local only and talk to the running relayer. The cold Polygon
  wallet signs `Leave` and `Bind` outside the server (`eth_signTypedData_v4`, for example in
  MetaMask).
- **Swap and bridge page** for users: deposit and withdrawal with the claim of the signatures,
  the order book (asks and bids), placing and cancelling orders, the CS to claim.
- The guides and the wallet warn about look-alike tokens on BSC, which are not part of the
  bridge (not the claim and deposit pages, which stay short: owner, 2026-12-30): the "Credits"/`CS` token announced in March 2024 (`0xA0275960a6F107A97397D8aDdDa16c779bA491fE`,
  whole supply held by one owner wallet with mint, blacklist and stop powers, no PancakeSwap
  pair), and an unrelated fee-on-transfer token named `CS` (`0xf5ba9667ec716e35f5c7dd23d714ae62dc60f276`,
  210 billion supply, PancakeSwap USDT/CS pair `0xc22b9a849066f6ed5818c354fd2897bea4bb961e`).
  Checked on BSC on 2026-11-06.
- The Credits wallet (`CreditsCommunity/wallet`) is maintained by another agent; what the bridge
  needs there (csUSDC display, contract calls with user data, the votes above) is to be
  requested from the project owner, not changed from this repository.
- **Future direction: a MetaMask Snap for Credits** (owner, 2026-12-09), so that a user can do
  both sides of the bridge from MetaMask: the Polygon side (deposit, claim) already works with
  plain MetaMask; the Snap would add the Credits side. MetaMask cannot add Credits as an
  ordinary network, because Credits is not EVM-compatible (ed25519 keys, its own transaction
  format, Thrift API). A Snap would:
  - keep the user's Credits key inside MetaMask and sign Credits transactions after a
    confirmation dialog that shows what is signed (order, price, fee);
  - show the CS and csUSDC balances on its own page inside MetaMask, with actions to convert
    (buy or sell CS against csUSDC on the order book, cancel an order), send, and burn csUSDC to
    withdraw USDC on Polygon;
  - leave the full order book (depth, history) to the swap and bridge page above, which asks
    the Snap only for signatures.

  Prerequisites and limits, to be checked when it is designed:
  - an HTTPS gateway in front of one or more Credits nodes, run by the community, because a
    browser cannot reach the nodes' Thrift API (port 9090) directly; the swap page needs the
    same gateway;
  - Credits signing and the transaction format reimplemented in JavaScript, tested against the
    nodes;
  - a third-party Snap shows its data on its own page, not in MetaMask's main asset list, as far
    as known on 2026-12-09;
  - public distribution of a Snap has so far required MetaMask's review and allowlisting; the
    current rules are TO VERIFY.

  Not part of the bridge contracts and not needed for the prototype; a separate project after it.
- **Future direction: sharding csUSDC over several Credits contracts** (owner, 2026-12-09), if the
  number of holders ever approaches what one contract can hold. The limit is the size of one
  contract's state, which the executor reads and writes whole on every call (measured about 20 ms
  per MB; D24 sets a 2 MB budget per contract, about 20,000 holders in Token by Q4). Since D25 the bridge already
  coordinates several contracts with certificates; shards would reuse that pattern. Contracts
  cannot call each other, but relayers can coordinate several identical contracts ("shards"):
  - each user is assigned to one shard at the first deposit (for example from the address);
  - the vault on Polygon stays one; each deposit and each withdrawal names its shard;
  - relayers watch every shard and approve mints and sign claims for each.

  Costs, to be weighed before adopting it:
  - csUSDC is no longer fungible across shards: a transfer to a user of another shard becomes an
    internal bridge (burn on one shard, mint on the other after the relayer threshold), slower
    and relying on the relayers;
  - the CS ↔ csUSDC order book is split (one book per shard, less depth) or kept on one shard,
    which other users reach through an internal transfer;
  - more attestations and fees for relayers.

  Path: the vault's per-user migration (§8.10) can move users to a sharded version without
  rewriting the existing contracts. Not needed for the prototype or the launch.

### 14.2 Open items of revision 9.10

Not decided; the text above follows the current behaviour. They are for the final review and the owner, not decisions of
this revision.

1. **Closed in revision 9.10: the delayed two-thirds attack** (C-2). Bonds counts the ex-members whose bond it still holds in the
   two thirds of `bond` and `reserve` decisions ([§5.6.4](#564-slashing-by-proof-and-slash-reserve)); Gov's 90-day rule remains but is not
   load-bearing.
2. **`stale` or `none` for a decision refused as not newer** (Task 35b B2, §7.11). `relay` answers `done: decision seq
   not newer` but `getCertDone` answers `none`, while §7.11 says `stale`. Not a money or security matter (liveness: a
   relayer re-sends); Bonds and Attest are at their size limits. Until decided, relayers treat a synchronous `done` or
   `stale` as final.
3. **The first decision of a new subject older than 14 days** (M-6 of the Gov review, the replay rule of §5.4). A decision
   whose `executedAt` is at most now − 14 days is refused `done` by a target that has not seen its subject, so a relayer
   that was offline for 14 days after an execution cannot deliver it; the remedy is a new proposal. Relayer guidance
   (deliver within 14 days, alarm at 10) is to be written in the relayer plan; whether the contracts should differ is open. The same rule
   bites a kind-12 or `bond` decision refused `signature` at the raised bar of Bonds (§5.6.4): once its `executedAt` is more than 14 days old
   it cannot be retried, so a relayer treats that refusal as "collect more signatures now" and, past 14 days, Gov must re-propose.
4. **Closed in revision 9.11, with a limit: squatting of Registry's eight `Applied` slots** (final review I-4; owner ruling
   2026-12-22). A new application on 8 `Applied` records displaces the oldest one that is 3 days past its `voteStart`, never listed
   by a `ConditionsDay` and without a passed outcome ([§5.8](#58-registry)). **The limit:** applying is still free and wallets are
   free, so an active attacker can displace its own 3-day-old records with applications of new wallets. The rule turns a lockout
   into a race with known opening times (`voteStart` + 3 days, `listed` in the getters; an application is protected also by a passed outcome, which the getters do not show: `getCertDone("VoteOutcome", "<id>:<voteStart>")` must be `none`). An honest applicant that wins a slot once
   and is listed within 3 days is safe. A vote can pass in Tally before its `VoteOutcome` reaches Registry: until then `passedAt` is 0 and the record can be
   displaced, so an applicant should meet the four conditions within 3 days of `voteStart` before relying on the vote. The late
   outcome is refused (`state`): nothing is recorded or revived, and a new application is untouched; Tally has already counted it,
   so `voteOutcomes` stays one record behind at Registry (as for an application cancelled with its outcome in flight). This
   holds for any outcome in flight, also a failed one at `voteEnd`, one record each: a relayer discounts the outcomes of ids
   Registry no longer holds. **Two further effects:** from about 33 other records, displaced wallets' cancelled records can fill
   the 64-slot mirrors (held 7 days) and keep an applicant from being listed; and each displaced wallet leaves a row in
   Bonds' 2,048-wallet table, which therefore evicts rows that hold a status alone ([§5.6.3](#563-bonds)); the cost, a late
   status being missed (how late depends on how many such rows the table holds), is stated there.
5. **Claim slots held by returned asks** (I-2, residual). The last 256 claim slots are for rewards and asks returned by an eviction; a
   maker that is a contract (its CS cannot be delivered) could occupy them at a cost of at least 10 CS per slot, lost to the dust after 180
   days untouched. `cancelAsk` no longer needs a slot. Accepted; relayers deliver claims untouched for 30 days.

## 15. Review findings and where they are addressed

| Finding | Where |
|---|---|
| C1 proofs blocked while paused | §5.4 `leave`/`withdrawBond`/`proveFalseSignature`, §5.12, §8.8, §8.9, I15 |
| C2 bonds do not bind `T` | §2.2, §3.3, §5.3, §5.4 `withdrawBond`, §5.10, I14, D6, D18 (CS-only bonds) |
| C3 unbounded state | §1 goal 7, §5.1 bounds, §5.11, §12.1, I16 |
| H1 one relayer blocks a mint | §5.7 |
| H2 unlimited pause | §8.9, D2 |
| H3 damage limits | §3.3, §6.1 windows, §6.3 `claim`/`setCap`/`unpause`, I17 |
| H4 20,000 cap and `foundersFrozen` | §3.3(2), §6.3 `setCap`, §11 |
| H5 entry price | §5.10 (no entry price since D18: the bond is 100,000 CS) |
| H6 deposits around the block | §5.1, §8.10, I13 |
| H7 migration and end of life | §5.4 `migrate`, §6.2 `Claim.fallback`, §6.3, §8.10 |
| H8 buyback | §8.4 (hourly slices, D1 decided) |
| M1 rotated keys | §4.1, §5.1 `signerHistory`, §5.4, §8.8 |
| M2 Credits reorganisations | §3.3(7), §7.4, §8.8, §11 |
| M3 conversion in a thin book | §5.7.1 step 2; no price limit by decision D1 (at most `conversionMax` per deposit) |
| M4 daily cap griefing | §6.3 `claim` queue |
| M5 governance timing | §8.7 |
| M6 one-third veto | Removed (D3) |
| M7 digests and attestations | §5.8, §7.6, §7.7 |
| M8 emitted transfers | §5.6, `deliverCs`, §7.3 |
| M9 `depositFromMigration` | §6.3 |
| M10 founder arithmetic | §3.3(2), §11 |
| L1 `double` | §4.2, §5.6 |
| L2 rejected applicant | §5.4 `withdrawBond`, §8.5 step 5 |
| L3 minimum withdrawal | §11 |
| L4 rolling window | §6.1 |
| L5 three relayers | §6.3 `deposit` |
| L6 `Pause` replay, `Bond(action 0)` | §6.2, §6.3 (the `Bond` part removed with the USDC bonds, D18) |
| L7 urgent versions | §7.7 |
| L8 staking off | §13.1 (on on mainnet) |
| L9 50 USDC release | removed with the USDC bonds (D18) |
| Underspecified 1–15 | §6.2 (1), §5.8 (2, 7), §5.1/§5.2 (3), §5.12 (4), §5.7 (5), §8.4 (6), §5.9/§5.1 (8), §11 (9), §5.4/§8.8 (10), §5.5 (11), §7.3/§7.4 (12), §6.3 (13), §5.6 (14), §5.14 (15) |

Re-review of the owner's decisions (`docs/reviews/2026-11-06-decisions-re-review.md`):

| Finding | Where |
|---|---|
| N1 cap bound and USDC-bonded entrants | USDC bonds removed by D18; the cap bound itself removed by D20 (owner's choice; [§3.3](#33-what-is-not-protected) item 12) |
| N2 paused-mode claims | §3.3(1), §5.7 step 5, §6.3 `claim`, §8.9, §9, §12.3, §12.4, D9 |
| N3 buyback sweep and tick | §3.3 item 8, §5.5.2 (slices), §5.7.4, §7.6, §8.4 |
| N4 reserve exit and reimbursement | §5.8 `reservePayees`, §8.8, I19 (the vault side is removed with the USDC bonds, D18) |
| N5 abstention, stuck applicants, rejection | §5.4 `cancelApplication`, §5.8, §7.7, §8.4, §8.5 |
| N6 bootstrap hijack | §5.4 `activateBootstrap`, §5.14 step 7, §9, D10 |
| N7 `AwaitingVault` dead end | §5.4 `leave`/`withdrawBond`, §5.12, §5.14 step 6 |
| N8 founder without USDC bond | no longer applies: no USDC bond (D18) |
| N9 signing while paused | §7.4(3), §8.9 |
| N10 two thirds, `Slashed` records, prover | §5.1, §5.3, §8.7, §8.8 |
| N11 conversion default | §8.1 |
| N12 bootstrap arithmetic, founder clock | §5.8 `link`, §5.9, §5.14 steps 2 and 5 |
| Inconsistencies 1–19 | §5.1 `link`/`state` (1), §5.8 (2), §5.4/§5.12 (3), §5.4/§5.10 (4), §5.4 `withdrawBond` (5), §6/§6.3 (6), §5.12/§8.10 (7), §3.3/§9/§12.4 (8), §3.1 (9), §7.4 (10), §11 (11), §9 (12), §8.4 (13), §5.1/I5 (14), §5.3 (15), §5.4/§5.12 (16), §12 (17), this table (18), §2.1/§11 (19) |

Owner's decisions after the re-review:

| Decision | Where |
|---|---|
| D8 half of a new bond in CS | superseded by D18 |
| D9 full pause by a second pauser | §3.3(1), §5.4 `pause`, §6.1, §6.3 `pause`, §8.9, §9, §12.1, §12.3, §12.4 |
| D10 bootstrap protection | §5.14 step 7 |
| D11 daily price band | §2.1, §5.1, §5.9, §11, §12.1 |
| D12 return of the USDC bond | superseded by D18 (no USDC bond) |
| D13 gas pool | §4, §6.1, §6.2 `GasParams`, §6.3, §7.1, §7.6, §11, I20 |
| D14 relayer wallets | §0, §4.1, §5.3, §5.4, §7.8, §8.5, I21; Polygon wallet without bond since D18 |
| D18 relayer admission and bonds (2026-12-08) | §0, §2.1, §2.2, §2.3, §3.1, §3.3 items 4, 5, 9, 10, §4, §4.1, §5.1, §5.3, §5.4 `applyRelayer`/`registerVoter`/`voteApplication`/`activate`/`activateBootstrap`, §5.5 `bond`, §5.8 `conditions`/`participation`, §5.10, §5.12, §5.14, §6 (bonds removed from the vault), §7.8, §8.5, §8.6, §8.8, §9, I6, I10, I14, I18, I19, I21, §11, §12, §16.2 |
| D19 voters and approval rule (2026-12-08) | §0, §2.1, §2.2, §3.1, §3.3 item 10, §5.1 `voters`, §5.4 `registerVoter`/`voteApplication`/`activate`, §5.8 `voters`, §5.12, §8.5, §9, I18, §11, §12 |
| D20 bond amount and vault cap by two-thirds vote (2026-12-08) | §0, §2.3, §3.1, §3.3 item 12 and the loss bound, §5.4 `propose`/`activate`, §5.10, §6.3 `setCap`, §8.5, §8.6, §8.7, §9, I18, §11, §12, §16.2 |

Third review (`docs/reviews/2026-11-06-third-review.md`):

| Finding | Where |
|---|---|
| F1 node wallet hot key | §3.2, §4.1 `Bind`/`Leave`, §5.4 `setRelayerReturn`/`leave`/`withdrawBond`, §7.8, §8.4, §8.8, §9, I22; decision D15 |
| F2 `depositBond` front-run | no longer applies: `depositBond` removed (D18); founders' triples kept in the vault constructor (§5.14 step 4, §6) |
| F3 bond keyed by an old key after rotation | §5.1 `signerSets`, §5.4 `rotateSigner`, §6.1, §6.2 `SignerSet`, §6.3 `updateSigners`, §12.3, I14 |
| F4 two pausers below `T` | §3.3(1), §5.4 `pause`, §6.1, §6.3 `pause`, §8.9, §9, §11, §12, I22; decision D16 |
| F5 exact gas fee | §6.3 `deposit`, §11, §12.3 |
| F6 refund recipient and measurement | §4 claim page, §6.1, §6.3 `setSubmitter` and gas pool, §7.1, §7.8, §11, §12.3, I20 |
| F7 band ratchet with D1 | §3.3(8), §5.9, §8.4(4), §9, §11; decision D17 (wallet check, residual accepted) |
| F8 decay without floor | §3.3(8), §5.9, §9; decision D17 (accepted) |
| F9 conservative price from 0 | §5.8 `link`, §5.9, §5.14 step 5, §11, §16.1 |
| F10 queue starvation | §6.3 `claim`/`executeQueued`, §9, §12.3 |
| F11 `reclaimBond` edge cases | no longer applies: `reclaimBond` removed (D18); `removedAt` rules kept in §6.3 `updateSigners` |
| F12 proof depth | §7.4, §8.8, §11, §13.2(5) |
| F13 `vaultView.dailyCap` | §5.1, §5.8 `vault`/`link` |
| F14 POL balance | §6.1, §6.3, I20 |
| F15 EOA and key loss | §0, §3.3(9), §4.1, §7.8, §9 |
| Inconsistencies 1–25 | §5.10 (1), §2.2 (2), §2.1/§11 (3), §0/§4/§6.3/§7.1/§7.8/§16.1 (4, 23), §3.2/§7.1 (5), §3.2/§9 (6), §5.4/§9 (7), I14/I21 (8), §6.1 (9), §5.8 (10), §6.3/§12.1/§12.3 (11), §3.3(1)/§9/§12.4 (12), §3.3(8)/§8.4 (13), §5.7.1 (14), §0 (15, 16), §16.2 (17, 18), §16.1 (19), §5.3/§5.4 (20), §12.3 (21), §6 (22), §11/§13.2 (24), this section (25) |


Review of decision D18 ([reviews/2026-12-08-d18-review.md](reviews/2026-12-08-d18-review.md)):

| Finding | Where addressed |
|---|---|
| 1 `T` controls attestations | §3.1, §3.3 item 1, §5.8 (negative outcomes at a majority, any accepted report counts), §7.7(3), §8.6, §9 |
| 2 report liveness cliff | §5.1 `reportDays`/`recentTrusted`, §5.8 (days independent, "20 of 30" rule, `unknown`), §8.4(6), §9 |
| 3 `registerVoter` spam | §5.1 `voters`, §5.4 `registerVoter`, §5.12, §9, §11 |
| 4 report not deterministic | §5.8 `participation` (unfiltered, numbered chunks, ≤ 128 wallets) |
| 5 voter-set capture | §3.3 item 10, §5.4 `voteApplication` (registered before the application); voter set and approval rule decided by D19 |
| 6 cap ceiling with fixed bonds | Superseded by D20: the cap is no longer bound to the bonds; §3.3 item 12, §6.3 `setCap`, §11 |
| 7 full-node check | §3.3 item 11, §5.8, §7.1, §8.5(3), §9, §11, §13.2 items 9–10 |
| 8 no historical delegation read | §5.8 `conditions`, §8.5(3), §13.2 item 8 |
| 9 vote mechanics | §5.4 `voteApplication`/`activate`, §5.12, §8.5(5), §9, §11 |
| 10 state bounds | §5.1, §5.3 `voted`, §5.11 |
| 11 bootstrap | §5.4 `activateBootstrap`, §5.8, §5.14 step 7 |
| 12 Polygon key loss | §5.4 `leave`, §9, §11 |
| 13 delegation anniversary | §8.5(3) |
| Inconsistencies 1–13 | header, §15 rows L2, L6, N6, D10, D14, §5.1, §5.3, §5.8, §0, §11, §8.5, §16 |

**Gaps filled by the phase 2 plans** (folded in 2026-12-09, revision 6; source: the "Decisions
taken by this plan" and "Cross-plan interfaces" sections of `docs/superpowers/plans/2026-12-08-*.md`):

| Gap | Where |
|---|---|
| `FounderRemovalCancel` message; `cancelFounderRemoval`, `finalizeFounderRemoval` | §6.2, §6.3 |
| Founders are signer keys; rotation after the freeze loses founder status | §6.1, §6.3 `updateSigners` |
| `freezeFounders = true` on a frozen vault is a no-op | §6.3 `updateSigners`, §5.8 |
| `block` is `permanentBlock` in Solidity; `Claim.fallback` is `fallbackTo` | §6.2, §6.3 |
| Per-signer `Pause` nonce; nonce kind numbering | §6.2 |
| Vault events and views read by relayers | §6.3 |
| Credits getters and result formats | §5.4 "Getters and formats for relayers" |
| Attestation payload texts, sort order, chunking, `listHash` | §5.8 |
| Digest encoding; deposit (mint) data hash | §7.6, §5.1 |
| `proofDepth` applied as time; Merkle proof format | §8.8, §11 |
| Polygon chain id as a compile-time constant (needed for `Bind` in `Bootstrap`) | §5.14, §11 |
| Initial admitted versions at `activateBootstrap` | §5.14 step 3 |
| Initial signer-set hash in `link` (signer set 0) | §5.8, §5.14 |
| Full-node check: `head`, block selection, `PoolInfoGet`, `minAge` | §8.5(3), §11, §13.2 item 9 |
| Test vectors `eip712.json` and `bind.json`, their generators | §6.2 |
| `minDeposit` changeable on the vault (D22) | §6.1, §6.2, §6.3, §11, §14 |
| csUSDC holder count against the 1 MB state bound | §13.2 item 11 (closed by D24) |

**Rulings of the Credits contract build folded into revision 9** (SPEC-AMEND items of
`contracts/credits/legacy/README.md` and the build ledger, Tasks 1–19, 2026-12-09/10):

| Ruling | Where |
|---|---|
| Bond deposits: 64 slots, stale eviction after 7 days (Task 3, Decision 7) | §5.6.3 |
| `v` ∈ {27, 28} only, as the vault (Task 2) | §5.2, §5.4 |
| Mint approvals: evicted-slot re-send rule, second mismatch no second pause (Task 4) | superseded by mint certificates; the second-mismatch rule kept in §5.5.3; the re-send rule kept for attestations in §5.9.1 |
| `burnForEvm` open at the single pause level for small amounts (Task 5; rev 8 §5.4 said "not paused") | §5.5.4, §5.12 |
| `Bind` signer signature mandatory, nonce floors, rotation rules, 16 keys per record (Task 6) | §4.1, §5.6.3, §5.8 |
| Bootstrap acceptance: ≥ 3 applicants, ≥ 2 votes, more than half of the others; not final (Task 7) | §5.14 |
| Attestation churn rule, threshold-drop re-evaluation, `Inactive` digests compared not counted (Tasks 7, 9) | §5.9.1, §5.9.2 |
| D24: 2 MB state, compact encodings, holder policy, `usdcDust` in I5, settle exempt, claims never dropped, folded withdrawal roots (Task 8b) | §4.2, §5.5.2, §5.6.2, §5.7.3, §5.11, I5, I16 |
| Voters not evictable while their vote is marked on an open application; `voteStart` for carried-over applicants; `max(1, …)` guard (Task 10) | §5.9.2 |
| `proofDepth` as time: 200 s, not 2,000 s (Task 11); `Amt.sane` magnitude bound (Task 11) | §5.6.4, §4.2 |
| Order book: per-side caps, eviction by price, reserved holder slots, bid CS on the record (Task 12) | §5.7.3 (asks; bids per Q1) |
| Band ceiling at least one tick above the reference, decay floor one tick, display-only `lastPrice`/`vwap7` (Task 13) | §5.7.3, §8.1 |
| Pause limits keyed by node wallet on the vault (Task 14) | §6.1 |
| Rewards: never redistribute an owed part, 1 CS new-claim rule, `ownerShare` snapshot, participation floor `max(3, T)`, 16 payees (Task 15, owner) | §5.7.2, §5.7.4, §5.8, §5.9.2 |
| Reserve list bound by hash at propose time; per-creator proposal limit and reserved slots; `getApproved` `seq`; `minDeposit` ≥ 2 USDC (Task 16) | §5.9.3 |
| No bridge fee while blocked; 1 % base; end-of-life binding and final release; `migrate` address rules; `withdrawBond` in Bootstrap (N7) (Task 17) | §5.5.4, §5.5.5, §5.6.5, §5.12, §8.10 |
| `Rejected` records count in the 64, oldest evicted on a full table, bond credited 30 days after rejection; slashed records kept until the reserve is empty or 90 days, pooled reserve (Task 18) | §5.6.3, §5.6.4, §5.8 |
| Bounds as implemented, per-call gate 1 s and 1,638,400 B (Task 19) | §5.11, §12.1, §13.1 |

**Decision D25 and the split study** (`notes/2026-12-10-bridge-contract-size-split-study.md`, local):

| Point of the study | Where, and what changed |
|---|---|
| Five contracts | Seven: the measured shrinker gain left the study's Token at 89–95 KB (§5.1, §5.15) |
| Token holds ledger, records, proofs and bonds | Split into Token (ledger) and Custody (records, proofs, bonds); records from `Burn` certificates; trust cost §5.1 option A, §3.3 item 18 |
| Key history built from the signer sets | Keys, Polygon wallets and `csReturn` only from `Bind` signatures verified in Custody: a set certified by `T` could otherwise frame an honest relayer or redirect its bond (§5.6.3, I25) |
| Bond released for an `Inactive` relayer 30 days out of the set | Only after `Exiting`, `Rejected` or `Cancelled`: otherwise it could return to the set unbonded (§5.6.3, I14) |
| `EXCHANGE` credits provable in Token | Dropped: a false debit, unprovable, moves the same money; Exchange keeps no user balances instead, so little sits in `EXCHANGE` (§5.7.2, §3.3 item 17) |
| Certificates bound to the target, carrying a set nonce | Bound to the bridge instance and chain id, one signature set serving every target; no set nonce (§5.4) |
| A separate signer-set certificate | The vault's own `SignerSet` message and signatures (§5.3) |
| `postMintSig` stored on chain | Stateless `post` in Registry, read from the transaction history (§7.10) |
| Bootstrap conditions in Registry by certificate | Kept, with the bond as a fourth condition and the trusted value attested directly (§5.14) |
| Pause in five contracts | Only Token and Custody (§5.10) |
| Facts missing from the study's table | Orphans, unfounded, participation and divergence flags, statuses to Custody, Attest and Tally, vote outcomes, conditions days, payouts (§5.4) |
| The vault needs no change | Confirmed: claims, deposits and signer sets name no Credits contract; `creditsContract` is informational (§6) |

**Security review of revision 9** (`notes/2026-12-11-spec-rev9-security-review.md`, local; revision 9.1):

| Finding | Where addressed |
|---|---|
| C1 source records evicted under strict targets | §5.5.2 (roots, `toExchange` minimum, shortfalls; the 9.1 back-pressure removed in 9.2, N2), §5.5.1, §5.7.1, §5.7.2, §7.10 (archive), I23, §9, §11, §12.4; `skipRange` ruled out, §3.3 item 26 |
| H1 rotation in Registry only | §5.6.3 item 2 (`bindBond`/`bindUpdate` by anyone, `getBind`, `unboundKeys`), §5.8, §5.9.1 (`B` with the key), §7.5, §7.10, §8.5, I14 |
| H2 false `ExchangeCredit` | §5.7.2 (credit caps), §5.4, §3.3 item 17 (real bound; claim delay ruled out), §9, §11, §12.4, I28 |
| H3 false `Burn` pre-empts a user | §5.4 and §5.6.2 (`Burn` at a majority), §8.8 item 5 (reimbursement by Token burn requests), §5.1 option A, §3.3 item 18 (correction ruled out), I3 |
| H4 `VoteOutcome` at `T` | §5.4 (majority, `voteStart` check), §5.8 `activate` |
| H5 `Slashed` without proof locks the bond | §5.4, §5.6.3 item 4 (treated as `Exiting`), §7.10, I14 |
| H6 early `Genesis` griefing | §5.14 steps 1, 4, 6, 8–10 (`SET0_HASH`, two deploy waves, `lockBond`), §3.3 item 21, I27; Q7 superseded |
| M1 flag `off` at `T` | §5.4 (majority both ways) |
| M2 `Participation` at `T`; derived facts | §5.4 (majority), §5.9.2, §7.10 (re-derive from inputs) |
| M3 `Payees.csReturn` | §5.4 (`csReturn` removed; carried by `RelayerStatus` from `Bind`), §5.9.2 |
| M4 appeal depends on `Slashed` reaching Gov | §5.6.4 (appeal in Custody), §5.9.3, §8.8 |
| M5 leaver's release depends on a majority | §5.6.3 item 4 (`leaveBond` with the `Leave` signature), I14 |
| M6 `seq` and slot reuse | §5.4 (global status counter keyed by node wallet; source counters per pair), §5.8 |
| M7 "slashed keys out" | §5.3, §5.4 (`SignerSet` row), I24 |
| M8 small burns during a pause | §7.4, §7.5, §3.3 item 27 |
| M9 signature recovery cost | §5.4 "Cost" (measured figures, accumulation as fallback), §11, §13.2 item 18 |
| M10 `Payout` after a merge | §5.7.4, I28 |
| L1 foreign signatures | §5.4 (ignored) |
| L2 build parameters in the pointer source | §5.15 |
| L3 digest determinism | §7.6 (previous period, after it ended) |
| L4 key ownership; block skew | §5.4 (`param` of another key refused), §5.6.5 (`blockedAt` = `executedAt`) |
| L5 `migration` key | §5.9.3, §5.5.4 |
| L6 `bindUpdate` nonces | §5.6.3 item 2 |
| L7 genesis values; Σ debits per credit | §5.14 step 6, §5.7.2, I28 |
| L8 Custody at the genesis | §5.14 step 8, §3.3 item 21 |

**Re-review of revision 9.1** (same file, section "Re-review of revision 9.1"; revision 9.2):

| Finding | Where addressed |
|---|---|
| N1 back-pressure could refuse mints | §5.5.2 (no throttle), §5.5.3 (a mint never refused by a table, cap or window), §5.7.2 (a capped credit buys nothing and returns), I23, §12.4 |
| N2 global hourly stall | §5.5.2, §5.7.2 (throttles removed; roots, archives and call history suffice), §7.10, §9, §11 |
| N3 debit channel after a false credit | §5.5.2, §5.9.3 (`voidShortfall`, two thirds, 7 days, Token only), §3.3 item 28, I23; owner question Q9 |
| N4 unbounded record roots | §5.5.2, §5.7.2 (folds of 1,024, ≤ 256 folds), §11 |
| N5 only the latest `Bind` kept | §5.8 (every key's `Bind`, ≈ 133 KB), §5.6.3 item 2 (binding in any order, superseded keys, `slashUnbound`), §7.10, §3.3 item 30, §5.11, §12.4 |
| N6 "reimbursable" wording | §3.1, §3.3 item 18, §5.6.2, §8.8 item 5 |
| N7 status `seq` across compaction | §5.6.1 `statusSeq` |
| N8 undeliverable claims | §5.5.3 (no conversion to genesis addresses), §5.7.3 (90-day eviction to the CS dust), §3.3 item 29, §9, §11 |
| N9 `lockBond` condition; Custody getters | §5.6.3 item 3, §5.2 |
| N10 `Burn` liveness at a majority | §7.10 table |

**Re-review of revision 9.2** (same file; revision 9.3; no Critical or High finding remained):

| Finding | Where addressed |
|---|---|
| P1 Custody's key cap vs Registry's | §5.6.3 item 2 (16 keys per bond record, same checks as Registry, `slashUnbound` refused while `signerKeys` is full), §12.4 |
| P2 `toExchange` spam cost | §5.5.2 (swap fee on the whole amount, at least 0.01 csUSDC), §5.7.2, §11, §12.4 |
| P3 shortfalls hold real users' money | §5.4 (`ExchangeCredit` at a majority; debits carry `creditId`), §5.5.1, §5.5.2 (residuals, void debits, 1,024 open credits), §5.7.2, §3.3 items 17 and 28, I23, §9, §12.4; Q9 note |
| P4 dormant claims evicted | §5.7.3 ("untouched", 30-day delivery duty, 90-day eviction, dust to the next pot), §7.6, §3.3 item 29, §9, §11 |
| P5 wording | §5.6.3 item 4 (`leaveBond` nonce), §3.3 item 28 (the pause is policy), §5.7.2 (the window counts applied volume), §5.7.3 ("untouched") |

**Check of revision 9.3** (same file, section "Check of revision 9.3"; revision 9.4; no Critical or High finding):

| Finding | Where addressed |
|---|---|
| R1 the 1,024 open-credit bound as a priced denial | §5.5.1, §5.5.2 (8 open credits per wallet, the last 256 slots for wallets with no open credit, minimum swap fee 0.05 csUSDC; mints and slices take any free slot), I23, §11, §12.4 |
| R2 tables after the threshold change | §3.1 (`ExchangeCredit` in the majority row), §7.10 (`ceil(N/2)` from N = 14), §5.7.2 (kind 1 pays the swap fee as a debit of kind 2, kind 0 in Token, kind 2 none), §5.7.1 and §11 (`swapFee` and `conversionMax` in Token and Exchange) |
| R3 compaction of a bucket with an open credit | §5.5.1, §5.5.2 (leaves as created, residual excluded; root computed when the bucket's last id is created; the open credit stays in the open table), §5.7.2 (the debit leaf) |
| R4 the delivery sweep against the eviction age | §5.7.3, §7.6, §3.3 item 29, §9, §11 (every claim untouched for 30 days, up to 16 per cycle; eviction at 180 days) |

**Pre-flight scan of the split plan** (finding S14 of the scan, local, and the SPEC-AMEND decisions of
`docs/superpowers/plans/2026-12-11-credits-split.md`; revision 9.4):

| Item | Where |
|---|---|
| S14 `Burn` at `T` in §5.6.2 against the §5.4 majority | §5.6.2 (majority) |
| S14 deposit 1–1,000 in §11 against 2–1,000 in §5.9.3 | §11 (2–1,000 on Credits, within the vault's own 1–1,000) |
| S14 Custody `bondAmount` as a `param` (S2, plan Decision 21) | §5.6.1, §5.6.3 item 5, §11 (kind `bond` only; `param bondAmount` refused `state`) |
| S14 community vote "clock stopped while paused" | §11 (block time, as §8.5; no pause in Tally or Registry, Q6) |
| `ExchangeDebits` payload with `creditId` (plan Decisions 6, 8; N7) | §5.4 payload formats (`debitId:creditId:kind:wallet:amount`, 6 decimals) |
| `RelayerFlag` `off` at a majority (plan Decision 15) | §5.5.3 |
| `bindUpdate` and `leaveBond` name the node wallet (plan Decision 9) | §5.1, §5.6.3 items 2 and 4 |
| Tally's small parts (plan Decision 16, N12) | §5.9.2 (below 1,000,000 ppb paid to nobody: it stays in the pot) |
| `inactiveSince` in Registry's relayer getter (relayer plan) | §5.8 |
| Leftover `Allocation`; §3.3 numbering; references to the legacy README | §5.4, §7.10; §3.3 items 26–30; header, §5, §5.2, §15 |

**Owner decision of 2026-12-11: per-channel checksums** (plan Decision 18, pre-flight N16; revision 9.4):

| Point | Where |
|---|---|
| A counter and an order-independent accumulator `acc = (acc + uint256(keccak256(channelId ‖ recordKey ‖ recordHash))) mod 2^256` at the source and at each target of every channel; the target adds on first receipt, also a record it counts without applying (controller ruling, fix round 1, replacing the ordered chain of plan Decision 18) | §5.2, §7.11 (accumulator, first receipt per kind of channel, the channel table with key texts, the ends per contract) |
| `getChannels()` in every contract, `{"channel","role","counter","acc"}` (Custody as `\|` text) | §5.2, §7.11 |
| The channel words in each hourly snapshot; the digest over all seven contracts | §7.6 |
| An alarm, never a gate; a reorder never alarms; relayers relay every change of a superseding channel and re-send what a target lacks. Narrowed by the owner, 2026-12-26 (revision 9.23): on `mintOrders`, `credits` and `payouts` a record applied and never issued is a failure of the relayers' watchdog; so is, from revision 9.24 (2026-12-27), a signer set Registry never made in any copy | §5.2, §7.5, §7.11, I29 |
| Cost: about 32 B of state per channel end, under 1 KB of code per contract | §5.11, §5.15 |

**Owner decisions of 2026-12-11 after the Task 6b size spike** (`.superpowers/sdd/2026-12-11-credits-split/task-6b-report.md`,
local; revision 9.5):

| Point | Where |
|---|---|
| Byte-code target 90,000 B (`-g:none`, no shrinker), deploy gate 100,352 B measured as `to_byte_stream`, node limit 102,400 B | header, §2.1, §4, §5, §5.15, §11, §12.2, §12.5, §13.2 item 13, I27 |
| Stop rule: above 90,000 B measured after the feature-neutral levers, or Custody's deploy above the gate at Task 9 (option: an eighth contract) | §5.15 (plan Decision 19) |
| Estimates replaced by the spike's live code; the remaining levers (5–10 KB); Token, Exchange and Custody close to the target | §5.1, §5.15 |
| Q2 changed from (A) to (B): end-of-life releases by Gov `bondRelease` decisions (kind 14, majority, 7 days) that Custody applies only when its own hard checks hold; `userUsdcAtBlock` dropped | §5.1, §5.4, §5.6.1, §5.6.3 item 4, §5.6.5, §5.9.3, §5.12, §3.3 items 22 and 31, §8.10, I14, I30 |
| No shrinker in version 1 (Q5 unchanged) | §5.15 |

**Owner decision of 2026-12-12: nine contracts** (re-partition study `notes/2026-12-11-bridge-repartition-study.md`,
local, after the split plan's Task 9 stop; revision 9.6):

| Point | Where |
|---|---|
| Nine contracts: Custody (records, proofs) and Bonds (bonds, keys, reserve, end of life); Token (ledger) and Mint (mint path, witness); Exchange whole | header, §0, §2.1, §2.2, §4, §5, §5.1, §5.5, §5.5b, §5.6, §5.7 |
| `FalseClaim` (Custody → Bonds, majority, `falseId` once, channel `falseClaims`) | §5.4, §5.6.4, §7.10, §7.11, §3.3 item 25, I15, I32 |
| `MintOrder` (Mint → Token, `T`, `depositId` window, channel `mintOrders`) | §5.4, §5.5.3, §5.5b, §7.3, §7.11, §3.3 item 33, I2 |
| `BandDay` (relayers → Exchange, majority, ratchet hard caps on chain) | §5.4, §5.7.3, §7.10, §11, §3.3 item 34, I33 |
| `BondClear` (relayers → Bonds, `ceil(2N/3)`, key `(nodeWallet, exitNonce)`) replacing Custody's pause | §5.4, §5.6.3 item 4, §5.10, §7.10, §3.3 items 32 and 35, I14, I31 |
| Re-targeted: `Mint` → Mint; `Slashed`, `RelayerStatus` → Bonds; orphan `RelayerFlag` and `Participation` → Mint; `VaultView` → Token, Mint, Bonds; `Decision` targets; `Genesis` with nine addresses; `SignerSet` to eight copies | §5.3, §5.4, §5.9.3, §5.14, §7.11 |
| Appeals and per-slash reserve rules in Gov | §5.6.4, §5.9.3, §8.8 |
| Exchange: no decisions, text getters, no debit roots; Token: no burn or credit roots, text getters, shortfall counter | §5.2, §5.5.2, §5.7, §3.3 items 36 and 37, I23 |
| Waves: Registry + Bonds, then seven | §5.14, §3.3 item 21, I27 |
| The source-level pruner as a precondition; measured base; projections | §5.15, §13.1, §13.2 item 13 |
| Accepted costs, with numbers | §3.3 items 25 and 32–37 |

**Where the earlier fixes live in revision 9.6** (each keeps its rule; only the contract changes):

| Fix | Revision 9.5 | Revision 9.6 |
|---|---|---|
| C1 (records never lost; proofs and releases in every state) | Token, Custody and Exchange roots; Custody pause | Custody's withdrawal roots; Token's and Exchange's last 512 plus archives and replay (§3.3 item 37); proofs in Custody in every state; releases held by `BondClear` in Bonds |
| H1 (every key bound before a set) | Custody | Bonds (`bindBond`, `bindUpdate`, `unboundKeys`) |
| H2 (credit caps) | Exchange, `conversionMax` | Exchange, `CONVERSION_MAX_HARD` for kind 1 (§3.3 item 36) |
| H3 (`Burn` at a majority) | Custody | Custody (unchanged) |
| H4 (`VoteOutcome` at a majority) | Registry | Registry (unchanged) |
| H5 (`Slashed` without a slash = `Exiting`) | Custody | Bonds |
| H6 (`SET0_HASH`, two waves) | wave 1 Registry + Custody; five in wave 2 | wave 1 Registry + Bonds; seven in wave 2 |
| N1 (a mint never refused by a table) | Token `mint` | Mint `mint` and Token `MintOrder` |
| N2 (no throttle) | Token, Exchange | unchanged |
| N3 (`voidShortfall`) | Token shortfall table | Token shortfall counter, debit ids voided |
| N4 (folded roots) | Token, Custody, Exchange | Custody only |
| N5 (`Bind` of every key, binding in any order, `slashUnbound`) | Registry, Custody | Registry, Bonds |
| N6 (reimbursement wording) | Custody reserve | Bonds reserve, Gov bookkeeping |
| N7 (`statusSeq` across compaction) | Custody | Bonds |
| N8 (no conversion to genesis addresses) | Token | Mint (nine addresses) |
| N9 (`lockBond`; text getters) | Custody | Bonds (`lockBond`); text getters in Token, Mint, Custody, Bonds, Exchange |
| N10 (`Burn` liveness at a majority) | §7.10 | §7.10 (unchanged) |
| P1 (16 keys per bond record) | Custody | Bonds |
| P2, R1 (`toExchange` fee and open-credit limits) | Token | Token (unchanged) |
| P3 (debits bound to credits, void debits) | Token, Exchange | unchanged |
| P4, R4 (delivery sweep, eviction at 180 days) | Exchange | Exchange (unchanged) |
| P5 (wording) | Custody `leaveBond` | Bonds `leaveBond` |
| R2 (swap fee per kind) | kind 1 in Exchange | kind 1 in Mint, on the budget (§5.5b) |
| R3 (leaves as created) | roots of Token, Exchange | the same leaves as channel `recordHash` and archive check |
| M4 (appeal not dependent on `Slashed`) | appeal in Custody | appeal in Gov, window from the later of the slash and the `Slashed` arrival |
| M7 (slashed keys never count, sets never refused) | Custody | Bonds |
| Channel accumulator, `getCertDone` answer set (none, pending, applied, late, received, stale) | seven contracts | nine contracts, same rules (§7.11) |
| Q2-B (`bondRelease`) | Custody | Bonds; an early release also needs `BondClear` |

**Review of revision 9.6** (`notes/2026-12-12-spec-rev96-review.md`, local; revision 9.7):

| Finding | Where addressed |
|---|---|
| C-1 hijacked first-wave Bonds confiscates pre-genesis bonds | §5.6.3 item 3 (inert until `lockBond`, which relayers call only after checking the genesis hash), §5.6.4 (`FalseClaim` and `slashUnbound` refused for inert bonds), §5.14 steps 8 and 10, §3.3 item 21, §7.5, §9, §12.4, I14, I31 |
| C-2 mint order pending at `block` lost | §5.5.3 steps 3–4, §5.5.5, §5.12, §11, §9, §12.4, I2 |
| H-1 fabricated `FalseClaim` confiscates honest bonds | §3.3 item 38 (power and bound), §5.6.4 (appeal in Bonds, `returnSlash` 60 days after the appeal, `uphold`), §5.9.3, §7.5 (reverse check), §8.8, §3.1, §9, §12.4, I32; owner decision 2026-12-12 option (b) |
| H-2 `BondClear` not canonical | §5.4 (struct without `throughWithdrawalId`, canonical `at`), §5.6.3 item 4, §3.3 item 32, §7.10, §12.4, I31 |
| H-3 Mint ahead of Token by more than 256 orders | §5.4, §5.5.3 step 1 (`limit`, never `done`), §5.5b (1,024 orders), §7.10, §9, §12.4 |
| M-1 `FalseClaim` before the key's `Bind` | §5.4, §5.6.4 (`state` for an unbound key or inert bond), §12.4 |
| M-2 false claims evicted before signing | §5.4, §5.6.4, §7.10 (archived, signed after replay), §12.4 |
| M-3 replay unspecified | §7.10 "Replay", §3.3 item 39, §13.2 item 22, §12.4 |
| M-4 shortfall length and socialised retry | §5.5.2 (per-credit backing, write-off), §3.3 item 28 (at least 21 days), I23, §9 |
| M-5 `EXCHANGE` dust sweep | §5.5.2, I23, §12.4 |
| M-6 reserve checks | §5.6.4 (free reserve, caps at payment time, order of leftovers), §5.9.3, I32 |
| M-7 `BandDay` under-specified | §5.4, §5.7.1, §5.7.3 (pure function, last qualifying day, parameters at 00:00 UTC, the price only at the genesis), §7.10 (accumulators archived) |
| M-8 leaver's bond without a time bound | ruled in §3.3 item 32: unbounded, a time valve left to the owner (it would add trust) |
| L-1 stale text | §5.1, §7.11, §9, §11, glossary |
| L-2 pruner roots | §5.15 |
| L-3 queued claims in `BondClear` | §5.4, §3.3 item 32 |
| L-4 swap fee on a conversion that never runs | accepted as a known cost, §3.3 item 36 |
| L-5 ratchet compounding and the 10⁶ cap | §3.3 item 34, §5.7.3, I33 |
| L-6 full `signerHistory` | §5.6.4 |
| L-7 missing test scenarios | §12.4 |

**Check of 9.7** (`notes/2026-12-12-spec-rev96-review.md`, section "Check of 9.7", local; revision 9.8):

| Finding | Status | Where addressed |
|---|---|---|
| N-1 (Critical) a hijacked genesis locks the bond of a founder it names in its set 0 | Fixed | §5.14 step 6 (Bonds locks only the set-0 members whose set-0 key signed the genesis; the founders submit it to Bonds with every founder's signature), steps 3, 8 and 10, §5.6.3 items 3 and 6, §3.3 item 21, §9, I31, §12.1, §12.4 |
| N-2 (Medium) the reverse watchdog check fires when Custody evicts a genuine record | Fixed | §7.5 (`fabricated-slash` against Custody's record or the archive checked by replay; never on an eviction), §5.6.4 and §5.9.3 (the `uphold` vote by the same rule), §3.3 item 38, I32, §12.4 |
| N-3 (Medium) a refused `FalseClaim` holds Bonds' 256-id window | Fixed | §5.4, §5.6.1, §5.6.4 (a 2,048-bit done-set over `falseId`, 256 B, no window; `falseId ≥ 2,048` refused `cap`), §5.11, §7.10, §7.11, I32, §12.1, §12.4 |
| M-8 (with L-c) the leaver's hold and the 90-day route | Ruled and documented | §3.3 item 32: the self-slash and appeal route is the intended bound on the hold (about 90 days), with its conditions (an honest majority slashes; the minority that blocks `BondClear` also blocks `uphold`) and the prover share returned to the leaver |
| L-a (M-7 residual) `BandDay` for yesterday needs the accumulator of the day before | Fixed | §5.7.1, §5.7.3: Exchange keeps three days |
| L-b `uphold` keyed by node wallet; Gov refuses it without its `Slashed` | Fixed | §5.6.4, §5.9.3: `uphold` keyed by `slashId` and proposable from Bonds' `getSlash`; Bonds checks the slash |
| L-c the 90-day route undocumented | Fixed | with M-8, §3.3 item 32 |
| L-d `B` "bound and locked" before any lock is possible | Fixed | §5.14 step 3, §5.9.1, §5.6.3 item 3: in `Bootstrap` `B` reads "bound" |
| L-e §11 `BondClear` row stale | Fixed | §11 |

Accepted with no change: none.

---

## 16. Worked scenarios

Two short stories that follow the money. They use the initial parameters: bridge fee 0.5 % (at least 0.05 csUSDC)
each way, conversion 2 % of a deposit (between 1 and 20 csUSDC), swap fee 0.1 % paid by the taker,
price band −5 % / +20 %, delay threshold 1,000 USDC, daily cap 2,000 USDC. Amounts are rounded;
the contract keeps 6 decimals for csUSDC and for CS. Transaction fees in CS and Polygon gas are left
out: every user pays their own. The Credits side is ten contracts: a step that
crosses two of them takes a relay (one certificate submitted by a relayer, seconds to a minute).

### 16.1 Three relayers: the basic cycle

**Cast.** Relayers R1, R2, R3 (the three founders; `N = 3`, so `T = 2` and `U = 2`). The founders
reach `T` alone, so the founder cap rule applies: the vault cap is 10,000 USDC (≤ 20,000). Bob holds CS
and wants dollars. Alice and Carol hold USDC on Polygon and want CS. The founders set an initial
conservative price of 0.020 csUSDC per CS in the `link` attestation, so on day 1 the reference
price is 0.020 and orders
must lie between 0.019 and 0.024.

| Step | What happens | USDC (Polygon) | csUSDC (Credits) | CS (Credits) |
|---|---|---|---|---|
| 1 | Bob sends 50,000 CS to Exchange with the note `ask\|0.020` | — | — | Bob → Exchange escrow: 50,000 |
| 2 | Alice calls `deposit(100 USDC, her Credits wallet)` on the vault and adds the gas fee of 0.1 POL: deposit id 0 | Alice → vault: 100; Alice → gas pool: 0.1 POL | — | — |
| 3 | R1 and R2 read deposit 0 in a finalized block and sign `Mint`. R3 is offline. Two signatures = `T`: R1 submits `mint` to Mint, which records mint order 0; 10 blocks later R1 and R2 sign the `MintOrder` and R2 relays it to Token | — | 100 minted: 0.502 fee (bridge fee 0.5 and the conversion's swap fee) → fund; 1.988 → `EXCHANGE` (conversion credit); 97.51 → Alice | — |
| 3a | R2 relays the conversion credit; Exchange buys from Bob's ask at 0.020; the debits are relayed back to Token | — | `EXCHANGE` → Bob ≈ 1.988 | escrow → Alice (claimable in Exchange): ≈ 99.40 |
| 4 | R3 comes back and sends its signature to Mint with `reportMintSigs`: it counts for participation, nothing else happens | — | — | — |
| 5 | A relayer calls `deliverCs(Alice)` on Exchange: she now has CS to pay Credits fees | — | — | Exchange → Alice's wallet: ≈ 99.40 |
| 6 | Carol deposits 500 USDC (id 1) with the 0.1 POL gas fee; R2 and R3 sign, the mint and the conversion are relayed | Carol → vault: 500; Carol → gas pool: 0.1 POL | 500 minted: 2.5 → fund, ≈ 9.94 → Bob, ≈ 0.01 → fund, 487.55 → Carol | escrow → Carol: ≈ 497.00 |
| 7 | Carol calls `toExchange(200.20, 0.020)` on Token; the credit is relayed; Exchange takes 10,000 CS of Bob's ask; the debits are relayed | — | Carol → `EXCHANGE`: 200.20; then → Bob: 200; → fund: 0.20 | escrow → Carol (claimable): 10,000 |
| 8 | Bob calls `burnForEvm(200, 0xBob)` on Token: burn request id 0; R1 relays it to Custody as withdrawal record 0 | — | 1.00 → fund; 199.00 burned | — |
| 9 | Once the Custody record is 10 blocks deep (≈ 13 s), R1 and R3 sign `Claim(id 0, 0xBob, 199.00)` and publish the signatures | — | — | — |
| 10 | Bob opens the claim page, which collects 2 signatures, and sends `claim` on Polygon. 199.00 is below 1,000: paid at once | vault → Bob: 199.00 | — | — |
| 11 | R2 rotates its Polygon signing key (in Registry and Bonds). The three relayers sign the new signer list; R1's software sends it to the nine copies on Credits and to the vault, first from R1's registered submitter account, paying the gas, and the vault refunds it from the gas pool (≈ 0.0135 POL at 40 gwei, about 340,000 refunded gas as the vault's scenario test measures; on Polygon Amoy on 2026-12-09, at 60 gwei, a signed `pause` was refunded 0.014736 POL and an `unpause` 0.0092412 POL) | gas pool → R1's submitter account: ≈ 0.0135 POL | — | — |

**After step 11.**

| Who | USDC (Polygon) | csUSDC | CS |
|---|---|---|---|
| Vault (users' USDC) | 401.00 | — | — |
| Vault gas pool | ≈ 0.1865 POL | — | — |
| Alice | — | ≈ 97.51 | ≈ 99.40 |
| Carol | — | ≈ 287.35 | ≈ 10,496.99 |
| Bob | +199.00 | ≈ 11.93 | ask left: ≈ 39,403.61 in escrow |
| Fee fund | — | ≈ 4.21 | — |
| **csUSDC in circulation** | | **401.00** | |

The main invariant holds: 401.00 csUSDC in circulation = 401.00 USDC of users in the vault. The gas pool is POL kept apart; it only pays refunds for updates sent to the vault and for withdrawals. Bob sent his own claim (step 10), which is never refunded; had a relayer sent it, the pool, below half of its 20 POL target, would still have refunded nothing ([§6.3](#63-methods)).

**Rewards.** For the epoch of these deposits they are zero: a slice spends what the fund held at the epoch's start, and it was
empty (revision 9.12). The fund of 4.21 csUSDC is spent in the next epoch, as follows. In every hour slot Token sends 1/168 of the epoch's fund to Exchange as
a slice, which buys from the lowest asks, here Bob's. With a fund of 4.21
csUSDC it buys ≈ 210 CS over the week, as long as Bob's ask stays inside the band: from the third day without a qualifying trade the
reference falls 5 % a day, and once the ceiling is below 0.020 the slices no longer reach the ask. Rewards' accounting gives ≈ 70 CS to each relayer that took part
in at least 80 % of the work: R1, R2 and R3 (R3 missed one deposit out of two, but its late
signature and its hourly digests count); the shares are paid as claims in Exchange. Each share goes 50 % to the relayer's owner and 50 % to
its delegators in proportion to their delegation. With more traffic the same rule gives
proportionally more.

**What each actor needed.** Alice and Carol: POL for the Polygon gas of `deposit` and the 0.1 POL gas fee; no CS beforehand,
the conversion gave them some. Bob: CS for his ask and his burn, POL for the `claim`. Relayers: a
little CS for each relay they submit (≈ 0.02 CS), nothing for signatures.

### 16.2 Seven relayers: when something goes wrong

**Cast.** R1, R2, R3 are the founders and form the whitelist; R4–R7 joined later, each with the
100,000 CS bond, 500,000 CS of one-year delegations, a full node that was a trusted signer in the
last 30 days, and a passed community vote (D18, D19). `N = 7`, so `T = 4` and `U = max(4, ceil(14/3)) = 5`; a whitelist majority is 2 of the 3
founders. Erin and Frank are users; Grace sells CS. The founders no longer reach `T` alone, so
the 20,000 USDC founder limit no longer applies; the relayers have voted (two thirds, D20) a vault
cap of 10,000 USDC and a daily cap of 2,000 (a fifth of the cap). The bonds of a threshold of
relayers are worth `4 × 100,000 CS × 0.020 = 8,000 USDC`: above that the vault relies on trust in
the relayers (D20).

**A. A deposit with one relayer offline and one wrong.**

1. Erin deposits 1,500 USDC. R5 is offline. R7 signs `Mint` with amount 1,600 (a bug or a lie) and
   publishes it.
2. R1, R2, R4 and R6 sign the correct data: 4 identical signatures = `T`, so the mint certificate is
   relayed to Mint, its mint order to Token, and Token credits 1,500 csUSDC. the bridge fee is 7.5; Erin receives ≈ 1,472.50 csUSDC and the CS bought with 20 csUSDC (the
   conversion maximum).
3. Anyone reports R7's signature with `reportMintSigs`: it does not block anything, it gives R7 an orphan
   mark. More than three
   marks in 7 days make R7 inactive (no bond lost). If R7's own watchdog is wrong in the same way it may pause once; one
   pauser never makes a full pause.

**B. A large withdrawal.**

1. Erin burns 1,200 csUSDC (≤ the 2,000 daily cap, so allowed as one withdrawal); fee 6, net 1,194.
2. If the signatures Erin presents include at least 2 founders (say R1, R2, R4, R6), the claim is
   paid at once: the whitelist vouches for it.
3. If they come only from R4, R5, R6, R7, the claim waits 24 hours in the queue. Every relayer
   checks it against Credits during that time; nothing is wrong, so anyone calls `executeQueued`
   after 24 hours and Erin is paid.
4. A withdrawal of 5,000 csUSDC would be refused on Credits: Erin splits it into three burns of
   at most 2,000 (2,000 + 2,000 + 1,000). The vault pays the first at once and queues the parts
   that do not fit the rolling daily cap (they are not refused); `executeQueued`, which anyone may
   call, pays the second about 24 hours later and the third about 48 hours later.

**C. A false signature.**

1. R7 signs, alone, a claim for 900 USDC to its own address with a withdrawal id at least 64
   beyond the last one Credits recorded (an id inside that margin is provable only once a real
   burn takes it with other data). The vault needs 4 signatures, so nothing is paid.
2. Anyone who sees that signature (it is published like the others) calls
   `proveFalseSignature` on Custody. Custody recovers R7's key from the signature, finds no
   matching record, and records a public false claim at once. The six honest relayers (a majority of 7 is 4)
   sign the `FalseClaim` and one relays it to Bonds, which slashes R7: its 100,000 CS bond goes to the slash
   reserve, 10 % earmarked for the prover, and its key stops counting in Bonds. A `Slashed` certificate signed by
   a majority then takes R7 out of Registry's active set and the next signer set. (Had R4–R7 colluded, they would
   be a majority of 7 and could withhold the `FalseClaim`; their bonds would then stay frozen in Bonds, since a
   `BondClear` needs 5 of 7: [§3.3](#33-what-is-not-protected) item 25.)
3. R7 has 30 days to appeal, in Bonds. The reserve moves only at two thirds, and Bonds counts R7 too while the slash can be
   contested: `ceil(2 × 7 / 3) = 5` of the 6 remaining relayers. Until R7 has left the set its slash is an alarm, not a pause
   ([§7.5](#75-watchdog-every-cycle)). Now `N = 6`, `T = 4`, `U = 4`.

**D. A pause.**

1. R1's watchdog sees csUSDC in circulation above the USDC in the vault and pauses the vault and Token. (Here only R1 sees it. When
   all see such a failure, the first two in the order of [§8.9](#89-pause-and-unpause) pause at once and the pause is full from the start.)
2. Deposits, mints and large withdrawals stop. Frank can still withdraw 300 csUSDC: small
   withdrawals continue within the daily cap.
3. R3 also pauses: two distinct relayers, so it becomes a full pause and small withdrawals stop
   too, for at most 72 hours. If the problem is not solved by then, a third relayer can renew it;
   otherwise it falls back to the normal pause and Frank's small withdrawals resume.
4. The relayers find the cause. `U` relayers approve the unpause on both chains. If they declare
   the pause unfounded, the pauser becomes inactive for 30 days.

**E. The price band.**

1. The reference price is 0.020. Grace, in a hurry, tries to sell at 0.015: refused (below 0.019).
   She sells at 0.019.
2. That day the trades of at least 100 csUSDC between different wallets average 0.0195, so tomorrow's reference is 0.0195
   and the floor 0.0185. The price can fall, but at most 5 % a day.
3. If for 3 days no such trade happens, the reference starts falling 5 % a day,
   so a price nobody accepts cannot freeze the market. The day of the genesis counts as a day with trades.
