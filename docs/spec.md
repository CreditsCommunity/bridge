# USDC bridge for Credits: specification

Status: draft, revision 8 (2026-12-09: folds in the rulings taken while building the vault and the pre-flight of the Credits contract plan, with the Polygon Amoy measurements; no owner decision changes; revision 7 moved the bridge from BSC + USDT to Polygon PoS + USDC, decision D23; revision 6 folded in the gaps filled by the phase 2 plans and D22), after the security review in
[reviews/2026-11-06-spec-security-review.md](reviews/2026-11-06-spec-security-review.md), the
re-review of the owner's decisions in
[reviews/2026-11-06-decisions-re-review.md](reviews/2026-11-06-decisions-re-review.md), the
third review in [reviews/2026-11-06-third-review.md](reviews/2026-11-06-third-review.md), and the
review of decision D18 in [reviews/2026-12-08-d18-review.md](reviews/2026-12-08-d18-review.md)
(relayer admission and bonds rewritten by D18 on 2026-12-08; the community vote and the vault cap
rewritten by D19 and D20 the same day). Decisions D1–D23 are taken ([§14](#14-open-decisions)).
The vault is built against it (`contracts/evm/`, deployed on Polygon Amoy); the Credits contract and the relayer are not yet.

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
5. [Credits contract `CsUsdcBridge`](#5-credits-contract-csusdcbridge)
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
| **Bridge contract**, `CsUsdcBridge` | The single Java contract on Credits: csUSDC token, mints and burns, relayer registry, bonds, order book, buyback, governance. Credits contracts cannot call other contracts, so everything lives in one. |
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
| **Mint** | Creation of csUSDC on Credits for a deposit, once enough relayers approved it. |
| **Approval** (`approveMint`) | A relayer's Credits transaction saying "deposit id X carries this data". Approvals are counted per data hash. |
| **Orphan approval** | An approval whose data differs from the data that reached the threshold; it marks the approver, it never blocks the mint. |
| **Mint mismatch** | Two different data hashes both reaching the threshold for one deposit: the bridge pauses fully. |
| **Conversion** | At mint, a small part of the deposit (2 %, between 1 and 20 csUSDC) buys CS from the asks, so the user can pay Credits fees. |
| **Burn**, **withdrawal** (`burnForEvm`) | A user destroys csUSDC on Credits and names a Polygon address; the contract records the withdrawal under the next **withdrawal id**. |
| **Claim** | The Polygon transaction, sent by the user, that presents the relayers' signatures for a withdrawal and receives the USDC. **Kind 0** pays the user; **kind 1** moves funds to a new vault during a migration. |
| **Claim page** | A static web page that collects the published signatures and builds the claim. |
| **EIP-712** | The Ethereum standard for signing structured data; the vault checks relayer signatures with it, bound to the Polygon chain id and the vault address so they cannot be replayed elsewhere. |
| **Finalized block** | A Polygon PoS block that can no longer be reorganized (measured 1–2 blocks, 1–3 s, behind the tip on 2026-12-09). Relayers read deposits only from finalized blocks. |
| **Signing depth** | How many Credits blocks must follow a burn before relayers sign it: 10, about 13 seconds on mainnet. |
| **Bridge fee** | 0.05 csUSDC taken in each direction. |

### Limits on what can go wrong

| Term | Meaning |
|---|---|
| **Vault cap** | The most USDC of users the vault accepts. 10,000 at start, at most 20,000 while the founders can reach the threshold alone; after that set by a relayer proposal approved by at least two thirds of the active relayers, raised at most ×2 per 7 days, never above the hard maximum in code (1,000,000 USDC, confirmed by the owner 2026-12-08). It is not bound to the value of the bonds (D20): above that value the vault relies on trust in the relayers plus the daily cap, the 24-hour delay, the pause and slashing. |
| **Daily cap** | The most USDC the vault pays in any rolling 24 hours (2,000, at most a fifth of the vault cap), counted in hourly buckets, so up to about twice that can pass within 24 hours across a bucket boundary ([§3.3](#33-what-is-not-protected)); claims beyond it wait in the queue. |
| **Delay threshold** | 1,000 USDC. Larger claims, or claims that would push the last 24 hours above it, wait 24 hours unless a majority of the whitelist signed them. |
| **Undelayed window** | The amount paid in the last 24 hours without a whitelist majority; counts against the delay threshold. |
| **Queue** | Claims waiting for the daily cap or the 24-hour delay; any relayer can pause in the meantime. |
| **Invariant** | A rule that must always hold, numbered I1–I22 in [§10](#10-invariants). The main one: csUSDC in circulation plus unpaid withdrawals never exceed the users' USDC in the vault. |
| **Watchdog** | The checks each relayer runs every cycle (invariants, unknown claims, conflicting data); on a failure it pauses and publishes the evidence. |

### Relayers and their group

| Term | Meaning |
|---|---|
| **Relayer** | A Credits full node with the relayer software: it reads both chains, approves mints on Credits, signs withdrawals for Polygon, and watches. Its operator manages two wallets, the node wallet on Credits and a Polygon wallet; the software adds a Polygon signing key with no funds ([§7.8](#78-keys)). |
| **Node wallet** | The relayer node's own Credits wallet (its key is on the server). It receives the delegations, pays the 100,000 CS bond and sends the relayer's Credits transactions (D14, D18). It cannot leave or redirect the bond and rewards on its own (D15). |
| **Polygon wallet** | The Polygon wallet the relayer's operator manages, an ordinary key-held account (not a contract wallet): a few cents of POL, no bond (D18); it signs `Bind` and `Leave` and registers the submitter account that receives gas refunds. Bound to the node wallet at registration by signatures the Credits contract verifies (D14). Losing its key means the relayer can no longer leave or change its CS return address (F15). |
| **CS return address** (`csReturn`) | A Credits address chosen by the operator and signed by the Polygon wallet in `Bind`, ideally kept offline. The relayer's CS bond at withdrawal and its owner share of rewards are credited there; changing it needs a new signature of the Polygon wallet (D15). |
| **Polygon signing key** | A key the relayer software generates on the server, holding no funds, used only for EIP-712 signatures; bound to the node wallet with the Polygon wallet (D14). |
| **Gas pool** | POL in the vault, filled by a small fee on deposits, that refunds a relayer's registered submitter account when it submits a signed update to the vault (D13, F6). |
| **Active set**, **`N`** | The relayers currently allowed to approve and sign; `N` is their number. |
| **Threshold `T`** | How many relayers must agree: `max(2, min(floor(N/2) + 1, 7))`, so 2 of 3, 3 of 4 or 5, …, 7 from 13 relayers up. |
| **`U`** | Agreement needed to lift a pause: `max(T, ceil(2N/3))`. |
| **Signer set** | The list of relayers' Polygon keys the vault accepts, with a **nonce** that grows at every change. It follows the active set on Credits. |
| **Relayer conditions** | What every relayer must meet, before and after activation (D18): a bond of 100,000 CS; at least 500,000 CS of incoming one-year delegations to the node wallet from wallets other than the node wallet (at least 2 donors, none above 70 %, carried over); a real trusted signer in consensus rounds in the last 30 days; a full node. Checked by attestations, because a contract cannot read them. |
| **Community node**, **voter** | A Credits node wallet registered in the contract with `registerVoter()` that has at least 500,000 CS of active incoming one-year delegations (`coeff` = `Anni`) from other wallets, the same delegation rule as relayers, as attested by the relayers; it may vote on an application if it was registered before the application and is eligible when the votes are counted. Active relayers vote too (D19). |
| **Participation report** | A daily list, computed by every relayer from the chain (the `realTrusted` mask of each block), of all the wallets that signed blocks as real trusted nodes that UTC day, unfiltered and sorted; accepted at `T` identical attestations; days are independent (D18, review 2026-12-08). |
| **Full-node check** | Relayers ask the candidate's declared node API for 5 old blocks, the same for every relayer (derived from the day and the chain), that a pruned node no longer keeps, and compare them with their own; an unreachable API counts as unknown, not as a failure. It proves the operator can serve the full history, not that the node itself stores it (D18). |
| **Community vote** | After activation, an applicant meeting the conditions becomes a relayer as soon as it has yes votes from at least one third of the active relayers **and** yes votes from at least one third of all eligible voters (relayers included); if both are not reached within 14 days (the clock stops while the contract is paused), it is rejected and its bond comes back after 7 days (D19). |
| **Delegation**, **one-year delegation** | CS that a wallet lends to a node's stake; a delegation of at least about 364 days has reward coefficient 1 (`coeff = Anni`, value 4 in the node) and cannot be withdrawn early. |
| **Attestation** | A relayer's statement on Credits of a fact the contract cannot read itself (relayer conditions, participation reports, vault values, the vault address); a value counts when `T` relayers attest it, but a negative outcome for someone (a condition false, a voter not trusted) needs more than half of the active relayers. |
| **Digest** | An hourly fingerprint of what a relayer sees on both chains; a relayer that differs from the majority gets a **divergence mark**. |
| **Participation** | Share of the epoch's approvals, digests, condition attestations and participation reports a relayer took part in; at least 80 % to earn rewards, below 50 % in 14 days it becomes inactive. |
| **Exit** | `leave()` on Credits, signed also by the Polygon wallet (D15); the vault drops the key; 30 days later the 100,000 CS bond comes back to the CS return address with `withdrawBond`/`claimCs`. There is no USDC bond (D18). |
| **Inactive** | A relayer temporarily out of the active set (offline, divergent, or a relayer condition failing for 30 days); reversible, no loss of bond. |
| **Version hash** | The hash of an admitted relayer software build; approvals from builds not admitted are refused. |
| **Founder** | A relayer admitted before activation, in `Bootstrap`, automatically because it met the relayer conditions (D18). Its bond is the same 100,000 CS as everyone's; founders form the first whitelist and, while they can reach `T` alone, the vault cap stays at most 20,000 USDC. |
| **Whitelist** | Relayers whose majority lets large claims skip the 24-hour delay. Managed by a majority of founders; by all relayers if fewer than 2 founders remain for 30 days. |
| **Bootstrap**, **AwaitingVault**, **link** | The start-up states of the Credits contract: anyone meeting the relayer conditions applies and the applicants attest each other's conditions; at least 3 activate it as founders; the vault is deployed with them; the founders attest (link) the vault address. |

### Bonds, proofs and penalties

| Term | Meaning |
|---|---|
| **Bond** | What a relayer locks to answer for its behaviour: CS in the Credits contract (`bondCs`), 100,000 CS at start; no USDC bond (D18). The amount for new applicants can be changed by a relayer proposal approved by at least two thirds of the active relayers; a relayer keeps the bond it paid (D20). If the amount is lowered by vote, the excess returns after 30 days; never below 50,000 CS. |
| **Conservative price** | A cautious CS price in USDC set by relayer vote; used to value CS bonds against the vault cap and to open the market. |
| **False signature** | A relayer's signature on a withdrawal that the Credits contract never recorded, or recorded with other data. |
| **Proof** (`proveFalseSignature`) | Anyone presents a false signature; the Java contract checks it (secp256k1) and slashes the signer at once. |
| **Slashing** | The relayer is removed from the active set and its CS bond goes to the **slash reserve**. |
| **Prover** | Whoever submits the proof; 10 % of the slashed CS is earmarked for them. |
| **Appeal** | Within 30 days the slashed relayer may publish evidence that it was not at fault (stolen key, Credits reorganization). |
| **Slash reserve** | Confiscated CS. Used only by a two-thirds vote of active relayers: return after an appeal, reimburse users after a shortfall, pay the prover. |

### Emergency and end of life

| Term | Meaning |
|---|---|
| **Pause** | Emergency stop that any single relayer can start. Withdrawals below 1,000 USDC continue within the daily cap; everything else stops. One pause per relayer per 7 days. |
| **Full pause** | A pause where small withdrawals stop too: started by a second, distinct relayer during a pause (it lasts at most 72 hours unless a third distinct relayer renews it, D16), or automatically by a mint mismatch (until resolved by vote). |
| **Unpause** | Lifting a pause needs `U` relayers; if they declare it unfounded, the pauser becomes inactive for 30 days. |
| **Permanent block** | Decided by vote: no new deposits, mints, orders or relayers; withdrawals stay open (**withdraw-only**). |
| **Migration** | After a block, each user may choose to move their own funds to new contracts registered by vote; a **fallback address** of the user receives the USDC if the new vault does not accept within 30 days. There is no function that moves everyone's funds. |
| **End of life** | After a block, relayers stay active and bonded for 12 months (up to 24 while funds remain) so that the last withdrawals can be paid. |

### Trading and rewards

| Term | Meaning |
|---|---|
| **Order book** | The list of open offers inside the bridge contract. |
| **Ask** | An offer to sell CS for csUSDC at a price; the seller sends the CS with `payable()`. |
| **Bid** | An offer to buy CS with csUSDC at a price. |
| **Maker**, **taker**, **fill** | The maker placed the offer, the taker accepts it; a fill is one matched trade. The taker pays the 0.1 % swap fee. |
| **Free market**, **price band** | Prices are free inside a daily band (decisions D1, D11): an offer cannot be more than 5 % below or 20 % above the reference price, which is the previous day's average price of trades of at least 100 csUSDC between different wallets (D17; at the opening, the conservative price). If no such trade happens for 3 days, the reference falls 5 % a day so the market cannot freeze. A depositor may also set a maximum price for their own conversion. |
| **Buyback** | Fees (bridge and swap) buy CS from the lowest asks; the CS go to relayers and their delegators. |
| **Epoch**, **slot** | The reward period (7 days) and its hours (168 slots); each slot spends at most 1/168 of the epoch's fund (`buybackTick`). |
| **Owner share** | 20 % of a relayer's reward to its CS return address (D15); the rest to its delegators pro rata (the 100 largest). |
| **`csClaimable`** | CS the contract owes to a wallet (conversions, rewards, refunds); the wallet takes them with `claimCs`. |
| **Return address** | Where the contract sends a wallet's CS; it defaults to the wallet itself and can be changed by its owner. Exchange addresses that need a memo must not be used: emitted transfers carry no memo. |

### Governance

| Term | Meaning |
|---|---|
| **Proposal**, **vote** | Any active relayer proposes a change; votes run 14 days and it passes with more than half of the active relayers (two thirds for the slash reserve); it can be executed from 7 days after the end of the vote (or after it passed, if later) for 21 days. |
| **Hard cap** | A limit written in the code that no vote can exceed (for example swap fee ≤ 1 %, bridge fee ≤ 1 csUSDC). |
| **Risk-lowering change** | A change that only reduces exposure (lower cap, lower daily cap, lower conservative price); it applies as soon as it has passed, also while paused or blocked. |

---

## 1. Overview and goals

**What it does.**

- A user deposits USDC into `UsdcVault` on Polygon. Independent relayers see the deposit in a
  finalized Polygon block and approve it on Credits. When enough of them agree, the Credits contract
  `CsUsdcBridge` mints the same amount of csUSDC to the user, minus a fixed fee, and converts a small
  part into CS from the sell offers, so the user can pay Credits transaction fees.
- A user burns csUSDC on Credits. The relayers sign the withdrawal for Polygon. The user collects the
  signatures on a static claim page and claims the USDC from `UsdcVault`, paying the Polygon gas.
- On Credits, holders of CS and csUSDC trade through an order book inside `CsUsdcBridge`: atomic, no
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
7. The contract state stays bounded: no user action can grow it without limit (C3).

**Non-goals.** Bridging CS to Polygon; any asset other than USDC in this version; making a colluding
threshold of relayers unable to steal (see [§3](#3-trust-model)).

---

## 2. Decisions

### 2.1 Summary

| Topic | Decision |
|---|---|
| Asset | Native USDC on Polygon PoS (6 decimals) ↔ csUSDC on Credits (6 decimals), 1 to 1, same units on both sides (D23) |
| Credits contracts | One contract, `CsUsdcBridge`: token, bridge, relayer registry, bonds, order book, buyback, governance |
| Polygon contract | `UsdcVault`: deposits, claims with EIP-712 threshold signatures, signer set, founders, whitelist, caps, gas pool; no bonds (D18) |
| Relayer conditions | 100,000 CS bond; ≥ 500,000 CS of incoming 1-year delegations to the node wallet from other wallets; a real trusted signer in the last 30 days; a full node (D18) |
| Admission | Before activation: automatic for anyone meeting the conditions, attested by the other applicants ([§5.14](#514-bootstrap)). After activation: the same conditions, attested by `T` relayers, plus the community vote: yes from at least one third of the active relayers and from at least one third of all eligible voters (community nodes with ≥ 500,000 CS of one-year delegations, relayers included) within 14 days (D18, D19) |
| Operational threshold | `T = max(2, min(floor(N/2) + 1, 7))`, `N` = active relayers |
| Governance threshold | more than half of all active relayers, no cap of 7 |
| Bonds | 100,000 CS for every relayer, founders and later ones; CS only, no USDC bond (D18) |
| Slashing | Automatic, by proof of a false withdrawal signature, verified in the Credits contract, callable in every state |
| Fees | Bridge fee 0.05 csUSDC each way; swap fee 0.1 % paid by the taker; both fund a CS buyback for relayers and their delegators |
| CS for new users | 2 % of each deposit (min 1, max 20 csUSDC) bought as CS from the lowest asks at mint |
| Prices | Free market inside a daily price band (asks and bids within −5 % / +20 % of the previous day's reference price, D11); no further limit on automated purchases; the depositor MAY set a maximum CS price for their own conversion; the buyback is spread in hourly slices over the epoch ([§8.4](#84-fees-buyback-and-rewards)) |
| Large claims | Above 1,000 USDC per rolling 24 h (cumulative, not per claim), 24-hour delay unless the signatures include a majority of the whitelist |
| Exit | Permanent block → withdraw-only on both chains; each user withdraws, or migrates their own funds to new contracts registered by vote, with a fallback to their own Polygon address |

### 2.2 Rejected alternatives

| Alternative | Why it is not used |
|---|---|
| Contract-to-contract calls (`invokeExternalContract`), a separate swap contract | Refused on mainnet: the node rejects `@UsingContract` methods (`Violations::SubsequentCall`) and executor 1518 fails every `invokeExternalContract` |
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
- The swap is inside the bridge contract from the first version, because contracts cannot call
  each other and contracts cannot be upgraded.
- Conversion to CS at mint is always on (2 %), not an option.
- Fees go to a CS buyback rather than being paid to relayers in USDC.
- A 24-hour delay and a trusted whitelist for large claims; founders admitted before activation.

---

## 3. Trust model

### 3.1 Actors

| Actor | Can | Cannot |
|---|---|---|
| User | Deposit, withdraw, trade, migrate own funds, set own return address | Move anyone else's funds |
| A single relayer | Approve, sign, pause both contracts within the pause limits ([§8.9](#89-pause-and-unpause)), propose, vote | Mint, pay a claim, unpause or change a setting alone |
| A threshold `T` of relayers | Mint for a deposit, sign a claim, update the vault's signer set, attest values to the contract (relayer conditions, participation reports, vault view); a positive outcome (a condition true, a wallet trusted on a day) counts at `T` | Deactivate a relayer or make a voter ineligible: a negative outcome needs more than half of the active relayers (review 2026-12-08, finding 1); change a hard cap; move user USDC other than through claims; change the bond or the vault cap without two thirds of the active relayers (D20); release the bond of a relayer still in the vault's signer set; admit a relayer after activation without the community vote; unpause alone (needs `U`, [§8.9](#89-pause-and-unpause)) |
| More than half of active relayers | Change parameters within hard caps (7-day delay), admit versions, block permanently, register migration targets | Change code; exceed hard caps; use the slash reserve; admit or reject an applicant |
| Two thirds of active relayers (`yes ≥ ceil(2N/3)`) | Use the slash reserve: return a bond after an appeal, reimburse users, pay the prover (D4) | Anything else beyond a majority |
| Majority of active founders | Change the trusted whitelist on the vault | Anything else beyond a normal relayer |
| Community nodes (registered node wallets with ≥ 500,000 CS of active one-year delegations from other wallets; active relayers vote too) | Vote on relayer applications after activation: an applicant is admitted with yes votes from one third of the active relayers and one third of all eligible voters within 14 days; only voters registered before the application count (D18, D19) | Anything else; they hold no key of the bridge |
| Anyone | Submit signatures to the vault, trigger buyback slots (`buybackTick`), epoch closes and status updates, submit a fraud proof, deliver claimable CS | — |

### 3.2 What is protected

- **One relayer, or fewer than `T`, misbehaving:** cannot mint or pay anything. A false
  withdrawal signature loses its CS bond by proof, in any contract state. A wrong mint approval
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
- **Contract growth:** every collection in the contract state has a bound in code ([§5.11](#511-bounded-state-and-work)).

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
   - **slashing by proof**: the CS bonds of every signer of a false claim are confiscated, and
     a signer cannot recover its bond while it is still in the vault's signer set (C1, C2).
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
4. **Value of slashed bonds.** CS has no reliable market price; slashed CS may be worth less than
   the loss. Bonds are CS only (D18): there is no USDC bond that a coalition controlling the
   signer set could recover (C2), and csUSDC bonds are not accepted (D6).
5. **Sybil relayers.** Each relayer needs its own full node that was a real trusted signer in
   the last 30 days, 500,000 CS of 1-year delegations, a 100,000 CS bond and, after activation,
   the community vote (D18). This raises the cost of one person running several relayers; it
   cannot prove that two nodes belong to different people. Before activation there is no vote:
   anyone meeting the conditions becomes a founder ([§5.14](#514-bootstrap)).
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
   500,000 CS each. Measured on mainnet (knowledge base, trusted-seat concentration): 17 of the
   stake-eligible nodes send their rewards to one address and 7 are delegated by one holder, so
   one operator can hold a large share of the eligible voters; it still cannot admit anyone
   without one third of the relayers, and the relayers cannot admit anyone without one third of
   all voters. Relayers vote because they were chosen already (owner, D19); from about 15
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
   MiCA-compliant dollar token reachable by EU users.
14. **The Polygon PoS chain** (D23). Polygon PoS has its own validator set (stake in POL), not
   Ethereum's security; a reorganisation beyond `finalized` or a halt of the chain is outside the
   bridge's control. Relayers read only `finalized` blocks (measured 1–3 s), so a deep fork would
   still need the validators to finalise conflicting blocks. A halt stops deposits and claims
   until the chain resumes; no funds move meanwhile.

The bound on the loss from (1) is the vault cap itself, spread over time by the daily cap and the
24-hour delay (item 1). The vault cap is no longer bound to the bonds (D20; the former rule I18
and its "lower cap to the bound" proposals are removed): it is changed by a two-thirds relayer
proposal ([§8.7](#87-governance)) and signed to the vault by `T` relayers ([§6.3](#63-methods)
`setCap`), which enforces the founder limit, the ×2-per-7-days rule and the hard maximum.

---

## 4. Architecture

```
            Polygon                                   Credits
 ┌───────────────────────┐                 ┌──────────────────────────────┐
 │ UsdcVault             │                 │ CsUsdcBridge (one contract)    │
 │  deposit()  ── Deposit(id) ──┐          │  token csUSDC (v1 standard)    │
 │  claim(sigs) ◄─────────────┐ │          │  approveMint / burnForEvm     │
 │  signers, founders,        │ │          │  relayer registry, bonds      │
 │  whitelist, caps, delay    │ │          │  order book CS ↔ csUSDC        │
 └───────────────────────────┘ │ │          │  buyback, rewards, governance │
            ▲                  │ │          └──────────────────────────────┘
            │ claim tx         │ │ finalized reads        ▲ approvals, digests
            │ (user pays gas)  │ ▼                        │ (each relayer, own node)
 ┌──────────┴─────────┐   ┌────┴───────────────────┐      │
 │ static claim page   │◄──│ relayer 1..N            │──────┘
 │ collects signatures │   │  own Credits node       │
 └────────────────────┘   │  ≥ 2 Polygon RPC sources    │
                           │  signatures over HTTPS  │
                           └────────────────────────┘
```

- **`UsdcVault`** (Solidity, Polygon): holds user USDC and, in a separate ledger, the POL gas pool.
  No relayer bonds (D18). Not upgradable, no owner.
- **`CsUsdcBridge`** (Java, Credits, `SmartContract` v3, `ExtensionTokenStandard` v1): the only
  Credits contract. Everything that must interact atomically lives in it, because contracts
  cannot call or pay each other.
- **Relayer**: a separate process next to a Credits full node, never inside the node. Reads
  both chains, sends approvals and digests to Credits, publishes withdrawal signatures at its
  own HTTPS URL. Relayers do not coordinate with each other.
- **Claim page**: static HTML/JS. Reads the withdrawal from Credits (through any public node
  API or a relayer's published copy), fetches signatures from the relayers' URLs registered in
  the contract, orders them, and lets the user send `claim` from their own wallet. When an
  urgent signed update (signer set, pause, unpause) has its signatures but has not been applied
  for more than 1 hour, the page says so and offers a separate button to submit it at the user's
  own cost; it is never added to the user's claim or charged automatically, and the gas pool does
  not refund it (refunds go only to relayers' registered submitters, F6).

### 4.1 Identities of a relayer

| Identity | Chain | Used for |
|---|---|---|
| Node wallet | Credits | The node's own key, on the relayer server (D14). Receives the delegations (its own do not count); pays the 100,000 CS bond (D18); registers the relayer; sends approvals, attestations, digests, votes and pauses; the bond and the owner share of rewards go to `csReturn` (D15) |
| Polygon wallet (`evmWallet`) | Polygon | Managed by the operator, not on the server; an ordinary key-held account, not a contract wallet (F15). Holds a few cents of POL and no bond (D18); sends `setSubmitter`; signs `Bind` at registration and at every signer rotation, and `Leave` |
| Polygon signing key (`evmSigner`) | Polygon (secp256k1) | Generated by the relayer software on the server; holds no funds; signs EIP-712 messages for the vault only and never sends Polygon transactions. A key is registered once in the contract's lifetime (M1) |

**Binding (D14).** The three are tied without any external standard: at registration both
`evmWallet` and `evmSigner` sign the message
`Bind(bytes32 nodeWallet,address evmWallet,address evmSigner,bytes32 csReturn,uint256 chainId,bytes32 creditsContract,uint64 nonce)`
(EIP-712, domain `name = "CreditsUsdcBridgeBind"`, `version = "1"`, `chainId` = Polygon chain id, no
`verifyingContract`; `creditsContract` = the Credits contract's public key; `nonce` = the
relayer's `bindNonce`), and the Credits contract recovers both signers with the same pure-Java
secp256k1 code as the proofs ([§13.1](#131-verified)). The node wallet itself signs the Credits
transaction that carries them. `csReturn` is the Credits address that receives the relayer's CS
bond and its owner share of rewards (D15); it may be any Credits wallet except a contract, ideally
one kept offline.

**Leave (D15).** Leaving also needs the cold Polygon wallet: `evmWallet` signs
`Leave(bytes32 nodeWallet,uint256 chainId,bytes32 creditsContract,uint64 nonce)` in the same
domain, with the relayer's current `bindNonce` (which then grows). A thief of the server keys can
therefore neither leave nor redirect the bond.

### 4.2 Units and encodings

| Quantity | Representation |
|---|---|
| USDC on Polygon | `uint256`, 6 decimals (1 USDC = 10⁶ units) |
| csUSDC | `BigDecimal`, scale 6; `units = amount × 10⁶`, the same integer as the USDC amount on Polygon; no scaling (D23) |
| CS amounts kept by the contract | `BigDecimal`, scale 6 |
| One emitted CS transfer | ≤ 10⁸ CS (L1: a `double` holds 15 significant digits; 10⁸ with 6 decimals is 15); larger amounts are paid in several calls |
| Prices | csUSDC per 1 CS, `BigDecimal` scale 6, tick 10⁻⁶ |
| Time | Credits: `getBlockchainTimeMills()` (block time, ms); Polygon: `block.timestamp` (s) |
| Credits address | Contract: base58 string of the 32-byte ed25519 public key; Polygon data: `bytes32` of the same key |
| Polygon address | Contract: lowercase hex with `0x`, 42 characters, checked; Polygon data: `address` |

Rounding rule: every division rounds in favour of the contract (amounts paid out round down,
amounts charged round up), and every rounding difference is kept in a dust account so that
[§10](#10-invariants) holds exactly.

---

## 5. Credits contract `CsUsdcBridge`

Java 11, one top-level class (nested static classes allowed), `extends
com.credits.scapi.v3.SmartContract implements com.credits.scapi.v1.ExtensionTokenStandard`.
Token name "Credits Bridged USDC", symbol `csUSDC`, 6 decimals. No owner field, no admin method.

Every method that changes state reads time once with `getBlockchainTimeMills()` and runs the
lazy updates that are due (governance applications, status updates, epoch bookkeeping, record
compaction), bounded in work per call ([§5.11](#511-bounded-state-and-work)).

### 5.1 State

| Field | Content | Bound |
|---|---|---|
| `cfg` | Immutable deployment constants: Polygon chain id, hard caps ([§11](#11-parameters)), deploy time | fixed |
| `state` | `Bootstrap`, `AwaitingVault` or `Normal` ([§5.14](#514-bootstrap)); `normalSince` | — |
| `link` | Vault address, EIP-712 domain separator, hash of the vault's initial signer set; set once by the link attestation ([§5.14](#514-bootstrap)) and used by `proveFalseSignature` | fixed |
| `params` | Current governable parameters | fixed size |
| `balances: Map<String, BigDecimal>` | csUSDC balances (free); a zero balance is removed | one per holder (each costs its creator a mint or transfer) |
| `allowed` | Allowances, ERC-20 semantics; zero removed | per holder |
| `totalSupply` | All csUSDC in existence, including escrowed, fund and locked | — |
| `pendingMints: Map<Long, PendingMint>` | Per deposit id: approvals grouped by data hash, first-approval time | ids in `[mintedBelow, attestedNextDepositId + 256)`; expire after 30 days |
| `mintedBelow: long`, `mintedAbove: TreeSet<Long>` | Minted deposit ids | `mintedAbove` ≤ 1,024 entries: approvals for ids ≥ `mintedBelow + 1024` are refused (C3) |
| `withdrawals` | Recent records by id: kind, from, Polygon recipient, fallback, net amount, time, `hashStruct(Claim)` | the last 1,024 ids in full; older ids only in bucket roots |
| `withdrawalRoots: List<bytes32>` | Merkle root of each completed bucket of 1,024 withdrawal hashes | 32 bytes per 1,024 withdrawals (C3) |
| `nextWithdrawalId: long` | Sequential | — |
| `relayers: Map<Long, Relayer>` | Relayer records ([§5.3](#53-relayer-record)), applicants included | ≤ 64 records that are not `Exited`, `Cancelled` or `Rejected`, of which at most 8 `Applied` at a time; `Exited` and `Cancelled` records compacted to `signerHistory`, and `Rejected` records too once their bond is withdrawn (review 2026-12-08, finding 10); `Slashed` records compacted 30 days after the slash once no reserve proposal concerning them is open (N10) |
| `signerHistory: Map<String, SignerUse>` | Every Polygon signer key ever registered → relayer id, valid from/until (M1) | one per key; keys cannot be reused |
| `signerSets: List<SignerSetRecord>` | Every vault signer set by nonce: signers with their node wallets (F3), founders to add, freeze flag, hash (underspecified 3); never a set with fewer than 2 members ([§5.14](#514-bootstrap)) | the last 64 sets in full, older as hashes |
| `asks`, `bids: TreeMap<PriceKey, Order>` | Order book, price then id | ≤ 2,000 open orders in total, ≤ 20 per wallet, minimum size 10 CS and 0.10 csUSDC (C3) |
| `lastPrice`, `dailyStats[8]` | Last fill price; per-day CS and csUSDC volumes for the 7-day VWAP | fixed |
| `refPrice`, `refDay`, `idleDays` | Reference price of the daily price band, the UTC day it applies to, consecutive days without a qualifying fill (D11) | fixed |
| `buybackFund: BigDecimal` | csUSDC from fees, not yet spent | — |
| `epochFund`, `sliceBudget`, `epochStart`, `lastSlot` | `epochFund` is the part of `buybackFund` reserved for the current epoch's slices (a sub-ledger, not a separate balance: I5 counts `buybackFund` once); its 1/168 hourly slice; start of the epoch; last hour slot consumed (N3) | fixed |
| `csClaimable: Map<String, BigDecimal>` | CS owed to wallets (conversions, rewards, refunds) | one per wallet; claims below 0.001 CS stay in dust |
| `returnAddress: Map<String, String>` | Wallet → its return address for CS | one per wallet that set one |
| `csLiabilities` | Sum of all CS the contract owes | — |
| `epoch` | Current reward epoch: participation counters per relayer | fixed per relayer |
| `rewardLists: Map<Long, List<Payee>>` | Per relayer, the attested payee list of the closing epoch | ≤ 100 payees per relayer, replaced each epoch |
| `snapshots` | Contract values at the start of the current and previous digest periods (M7) | 2 entries |
| `digests` | Per relayer, digest of the current and previous period | 2 per relayer |
| `proposals: Map<Long, Proposal>` | Governance | ≤ 32 open; closed ones removed after 21 days |
| `admittedVersions: Map<String, Long>` | Version hash → retirement time (or max) | ≤ 16 |
| `voters: Map<String, Voter>` | Registered community node wallets (`registerVoter`), each with a stable slot index (0–1,023, reused after eviction), its registration time, its eligibility (`true`, `false` or `unknown`, from the `voters` attestation: at least 500,000 CS of active one-year delegations from other wallets) and the day of its last accepted eligibility (D19) | ≤ 1,024 voters; a voter accepted ineligible (a negative value, so by more than half of the active relayers) or without an accepted positive eligibility for 90 days is evicted lazily, and when the map is full a new registration evicts the oldest such voter instead of being refused (review 2026-12-08, finding 3) |
| `recentTrusted: Map<String, int>` | Every wallet that appears in an accepted participation report of the last 30 days → a 30-bit bitmap of the days it was a real trusted signer (D18, findings 2–4) | entries with an empty bitmap removed; ≤ 1,024 entries (mainnet has about 24–30 distinct trusted nodes per 30 days) |
| `reportDays` | 30-bit bitmap of the last 30 UTC days that have an accepted participation report; days are independent, accepted in any order (finding 2) | fixed |
| `pendingAttestations` | Per `(kind, period)`: at most 4 distinct payloads, each stored once with the list of its submitters; at most 2 periods pending per kind, older ones dropped; condition attestations kept for the current and previous day only (finding 10) | ≤ 4 payloads × 2 periods × kinds |
| `pause` | none / paused(by relayer, reason, nonce, since) | — |
| `pauseHistory: Map<Long, Long>` | Relayer id → time of its last pause | per relayer |
| `blocked`, `blockedAt`, `blockDepositLimit` | Permanent block; `blockDepositLimit` attested after the vault block (H6) | — |
| `migration` | New contract, new vault, effective time | — |
| `slashReserveCs`, `reserveByRelayer` | Confiscated CS, in total and per slashed relayer (the prover's 10 % earmarked) | per slashed relayer, compacted with its record |
| `vaultView` | Last values attested by `T` relayers: `userUsdc`, `nextDepositId`, `cap`, `dailyCap`, signer-set nonce applied, block flag; `cap` and `dailyCap` start from the `link` attestation and keep their last value while attestations are stale (F13) | fixed |

`PendingMint` data = `(to, amount, maxCsPrice, evmTxHash)`; its hash is
`keccak256(pad32(depositId) ‖ to32 ‖ pad32(units(amount)) ‖ pad32(units(maxCsPrice)) ‖ evmTxHash32)`,
where units are 10⁻⁶ integers, the same units as the EVM `amount` and the vault's `maxCsPrice` (D23; `maxCsPrice` 0 = no limit), `to32` is the 32-byte Credits key
and `pad32` is big-endian, left-padded to 32 bytes. Relayers compute the same hash for their
"never approve two data" record and `getMint(id)` shows it. The records of the last 1,024 minted
ids are kept for `mint-mismatch` detection; older minted ids answer `done`.

### 5.2 Records instead of events

Credits has no event log. Every action that relayers or the claim page must read is recorded in
contract state under a sequential id and exposed by `@Getter` methods:

- withdrawals by id (`getWithdrawal(id)`, `getWithdrawalsFrom(id, count)`) while in the recent
  window; afterwards relayers' published copies and `getWithdrawalRoot(bucket)`;
- relayer records and the active set (`getRelayers()`, `getSignerSet(nonce)`);
- proposals, pause state, epochs, the order book (`getAsks(count)`, `getBids(count)`).

### 5.3 Relayer record

| Field | Meaning |
|---|---|
| `id` | Sequential |
| `nodeWallet`, `evmWallet`, `csReturn`, `bindNonce` | [§4.1](#41-identities-of-a-relayer); `bindNonce` grows at every binding and at `leave` |
| `evmSigner` | Current signer key; every past key stays in `signerHistory` |
| `signatureUrl` | HTTPS base URL where it publishes signatures and digests |
| `nodeApi` | Public address (host:port) of the node's Thrift API, used for the full-node check (D18) |
| `status` | `Applied`, `Active`, `Inactive`, `Exiting`, `Exited`, `Slashed`, `Rejected`, `Cancelled` (an application withdrawn by `cancelApplication`) |
| `founder` | Admitted in `Bootstrap`, before activation |
| `bondCs` | CS held by this contract: exactly 100,000 for every relayer (D18) |
| `appliedAt`, `activatedAt`, `exitAt`, `removedFromVaultAt` | Times; `removedFromVaultAt` set from the attested vault signer-set nonce (C2) |
| `exitNonce` | Signer-set nonce of the first set without this relayer |
| `conditionsOkSince`, `conditionsFailSince` | Status of the relayer conditions (delegations, trusted participation, full node) from attestations (D18): `conditionsOkSince` is the start of the current run of days on which all three were accepted true, `conditionsFailSince` the start of the current run on which at least one was accepted false; days with only `unknown` values extend neither run |
| `voteEnd`, `votesYes`, `votesNo`, `voted`, `passedAt` | Community vote on an application after activation: end of the 14-day window (moved forward by the time the contract spends paused), tallies, a 1,024-bit bitmap of voter slots that voted (128 bytes, finding 10), and the time the vote passed when `activate` was refused for `cap` (finding 6) (D18) |
| `version` | Last version hash used |
| `participation`, `orphans`, `divergences` | Counters for the current windows; divergences include condition attestations (N5) |
| `slashedAt`, `appealHash` | Slash time and the hash of the published appeal evidence (D4) |

### 5.4 Methods

Caller column: **U** any wallet, **R** node wallet of an active relayer, **W** node wallet of the
relayer concerned, **A** anyone. All amounts are `BigDecimal` (Variant `v_big_decimal`), ids are
`long`, addresses and hashes are `String`. The state in which each method is open is in
[§5.12](#512-methods-by-contract-state).

#### Token (standard v1)

| Method | Caller | Rules |
|---|---|---|
| `getName()`, `getSymbol()`, `getDecimal()`, `totalSupply()`, `balanceOf(owner)`, `allowance(owner, spender)` | A | `@Getter` |
| `transfer(to, amount)` | U | Positive, ≤ 6 decimals, ≤ balance; `to` a valid Credits address ≠ this contract |
| `transferFrom(from, to, amount)` | U | As `transfer`, within allowance |
| `approve(spender, amount)` | U | Sets the allowance (not additive) |
| `burn(amount)` | U | Always throws "use burnForEvm" |
| `setFrozen(frozen)` | U | Always throws: no admin |
| `register()` | U | No-op |
| `payable(amount, userData)` | U | [§5.5](#55-incoming-cs-payable) |

#### Bridge

| Method | Caller | Rules |
|---|---|---|
| `approveMint(depositId, to, amount, maxCsPrice, evmTxHash, version)` | R | [§5.7](#57-mint-approval-counting); `depositId < vaultView.nextDepositId + 256` and `< mintedBelow + 1024`; if blocked and `blockDepositLimit` is attested, `depositId < blockDepositLimit`. Returns `pending k`, `minted`, `done`, `mismatch` |
| `deliverCs(wallet)` | A | Sends `csClaimable[wallet]` to `returnAddress(wallet)` in one emitted transfer (≤ 10⁸ CS); the caller pays the emitted transfer's fee through its `max_fee` (M8) |
| `claimCs()` | U | `deliverCs(initiator)` |
| `burnForEvm(amount, evmAddress)` | U | Not paused; `amount ≥ minWithdrawal`; `amount − bridgeFee ≤ vaultView.dailyCap` (a larger withdrawal is split by the user into several, so no single claim can exceed the daily cap); `evmAddress` valid, not zero, not the vault, not the USDC token (the vault refuses such a claim for ever). `bridgeFee` to the fund, burns `amount − bridgeFee`, records withdrawal `kind=0`. Returns the id |
| `migrate(amount, newCreditsAddress, fallbackEvmAddress)` | U | Migration target effective (7 days after the `migration` proposal executed, [§8.10](#810-permanent-block-migration-and-end-of-life)); as `burnForEvm` with `kind=1`, recipient = registered new vault, `creditsTo` = `newCreditsAddress` (not all zero), `fallback` = the user's own Polygon address (H7), valid, not zero, not the vault, not the USDC token; no bridge fee |
| `getWithdrawal(id)`, `getWithdrawalsFrom(id, n)`, `getWithdrawalRoot(bucket)` | A | `@Getter` |

#### Relayers

| Method | Caller | Rules |
|---|---|---|
| `applyRelayer(evmWallet, evmSigner, csReturn, signatureUrl, nodeApi, version, walletSig, signerSig)` | W | `walletSig` and `signerSig` are valid `Bind` signatures of `evmWallet` and `evmSigner` for this node wallet, `csReturn` and `bindNonce` (D14, D15); `csReturn` not a contract; `evmWallet` not bound to another relayer; not blocked; not already a relayer; `evmSigner` never registered before (M1); the record limits of [§5.1](#51-state); the 100,000 CS bond already paid by the same wallet ([§5.5](#55-incoming-cs-payable) `bond`, [§5.10](#510-bond)). Status `Applied`; in `Normal` the 14-day community vote opens (`voteEnd = now + 14 days`, D18); in `Bootstrap` the applicant is a founder candidate |
| `attest(period, kind, payload, version)` | R (in `Bootstrap`: an `Applied` applicant, conditions of other applicants and participation reports only; in `AwaitingVault`: an active founder, `link` only) | Attestations of facts the contract cannot read ([§5.8](#58-attestations)): relayer conditions, participation reports, payee lists, reserve payees, vault view, signer set applied, block limit, link |
| `registerVoter()` | any node wallet | Registers the caller as a community node voter (the call itself proves the key), eligibility `unknown` until the next accepted `voters` attestation shows at least 500,000 CS of active one-year delegations from other wallets (D19); when 1,024 voters are registered, evicts the oldest ineligible voter (accepted false, or no positive eligibility for 90 days), or is refused if there is none (finding 3) |
| `voteApplication(relayerId, yes)` | registered voter | State `Normal`, also while paused (a vote moves nothing; the 14-day clock stops while paused, finding 9); the applicant is `Applied` and `now < voteEnd`; the voter registered before the applicant's `appliedAt` (finding 5c) and is eligible (accepted `voters` eligibility `true`), or is an active relayer (D19); not the applicant's own node wallet; one vote, final; a vote stays counted if the voter later loses eligibility (D18) |
| `activate(relayerId)` | A | State `Normal`, not paused. The vote passes as soon as both hold (D19): `yesRelayers ≥ ceil(N/3)`, where `yesRelayers` counts yes votes of currently active relayers and `N` is the current number of active relayers; and `yesTotal ≥ ceil(E/3)`, where `E` is the number of eligible voters registered before `appliedAt` plus the active relayers (each wallet counted once) and `yesTotal` the yes votes among them. There is no majority, quorum or early-pass rule. If the vote has not passed by `voteEnd` (14 days, moved forward by paused time), a call after `voteEnd` marks it `Rejected`, bond withdrawable after 7 days; a `Rejected` node wallet may apply again only after withdrawing its bond, with a new `evmSigner` (M1). If it passes: the relayer conditions accepted true not older than one day and `N < 64`; then status `Active` and a new signer set is recorded; with older conditions or `N = 64` the call records `passedAt` and later calls retry, until 90 days after `passedAt`. No check against the vault cap (D20) |
| `activateBootstrap()` | applicant (N6) | State `Bootstrap`; at least 3 applicants each meeting the relayer conditions as attested by more than half of the other applicants (participation reports in `Bootstrap` are accepted when more than half of the applicants submit the same payload, and may cover the 30 days before the deploy, finding 11), each with the 100,000 CS bond paid: all of them become `Active` founders, with no vote (D18); state `AwaitingVault` ([§5.14](#514-bootstrap)) |
| `cancelApplication()` | W | Status `Applied`, at least 7 days after `applyRelayer`, any state (N5): status `Cancelled`, `bondCs` to `csClaimable[csReturn]` |
| `setSignatureUrl(url)`, `setReturnAddress(addr)` | W | Immediate. `setReturnAddress` is for ordinary wallets; it is refused for a relayer's node wallet, whose CS go to `csReturn` (D15) |
| `setRelayerReturn(csReturn, walletSig)` | W | `walletSig` is a `Bind` signature of the registered `evmWallet` over the current `evmSigner`, the new `csReturn` and the next `bindNonce`; `csReturn` not a contract (D15) |
| `rotateSigner(evmSigner, walletSig, signerSig)` | W | New `Bind` signatures by the registered `evmWallet` and the new key, over the unchanged `csReturn` and the next `bindNonce` (D14); new key never registered before; the old key stays in `signerHistory` and stays provable while any bond of this relayer is held; a new signer set is recorded, carrying the node wallet with the new key, so the vault keeps the bond attached to the node wallet (F3) |
| `leave(walletSig)` | W | `walletSig` is a `Leave` signature of the registered `evmWallet` with the current `bindNonce` (D15); it may be empty when the relayer has been `Inactive` for at least 180 days, so a lost Polygon wallet key does not lock the bond for ever: the CS still go only to `csReturn`, which a server thief cannot change (finding 12); not paused (C1); refused if the signer set would fall below 2 members ([§5.14](#514-bootstrap)); status `Exiting`; a new signer set is recorded; `exitAt = now`, `exitNonce` = its nonce. In `AwaitingVault` (N7): open, no signer set exists yet; if active founders fall below 3 the state returns to `Bootstrap` and the remaining founders return to `Applied` |
| `releaseExcessBond(relayerId)` | A | After a bond decrease (D21): 30 days after its execution plus the pauses the relayer started, not paused, relayer not slashed; credits `bondCs − bondAmount` to `csClaimable[csReturn]` and sets `bondCs = bondAmount` |
| `withdrawBond()` | W | Not paused (C1). `Rejected`: 7 days after the rejection, no vault condition (never a signer, L2). `Exiting` that left in `AwaitingVault`: 7 days after `leave`, no vault condition (N7). Otherwise (`Exiting`, `Inactive`-and-leaving): `now ≥ exitAt + 30 days + Σ pauses it started`; `vaultView` shows a signer set with nonce ≥ `exitNonce` applied on the vault and `now ≥ removedFromVaultAt + 30 days` (C2); if blocked, the end-of-life rule of [§8.10](#810-permanent-block-migration-and-end-of-life). Credits `bondCs` to `csClaimable[csReturn]` (D15); marks `Exited`. There is no USDC bond (D18) |
| `submitDigest(period, digestHash, version)` | R | Once per relayer per period ([§7.6](#76-state-digests)) |
| `updateStatus(relayerId)` | A | Applies inactivity, relayer-condition and divergence rules ([§8.6](#86-inactivity-conditions-divergence)) |
| `proveFalseSignature(id, kind, to, amount, creditsTo, fallback, sigHex, merklePath)` | A | Every state once `link` is set (C1; before it no vault exists and no claim can be signed); [§8.8](#88-slashing-by-proof) |

#### Order book

| Method | Caller | Rules |
|---|---|---|
| (`payable`, command `ask`) | U | Places an ask: CS escrowed |
| `placeBid(csUsdcAmount, price)` | U | Escrows csUSDC from the caller's balance; minimum 0.10 csUSDC and the order limits of [§5.1](#51-state) |
| `cancelAsk(id)`, `cancelBid(id)` | owner of the offer | CS to `csClaimable` of the owner; csUSDC back to the balance |
| `buy(maxCsUsdc, maxPrice)` | U | Takes asks from the lowest price, then oldest; spends at most `maxCsUsdc` including the swap fee; `maxPrice` 0 = no limit (the caller's own choice); stops after 50 fills and returns the unspent rest. CS to the caller's `csClaimable` |
| (`payable`, command `sell`) | U | Sells the CS paid into bids from the highest price; see [§5.5](#55-incoming-cs-payable) |

#### Rewards and governance

| Method | Caller | Rules |
|---|---|---|
| `buybackTick()` | A | Explicit trigger of the slot buyback, which also runs lazily at the start of every state-changing call when a new hour slot has begun; a slot is consumed by its first call ([§8.4](#84-fees-buyback-and-rewards), N3) |
| `closeEpoch()` | A | After the epoch end; allocates the CS bought in the epoch; resumable ([§8.4](#84-fees-buyback-and-rewards)) |
| `appeal(evidenceHash)` | W | Status `Slashed`, within 30 days of the slash; records the hash of the published evidence (D4) |
| `propose(kind, key, value)` | R | Kinds: parameter, admit/retire version, conservative CS price, vault cap and daily cap (pass only with `yes ≥ ceil(2N/3)`, D20), minimum deposit (passes only with `yes ≥ ceil(2N/3)`, applies on Credits at once and on the vault by a signed `MinDeposit`, within 1–1,000 USDC, D22), bond amount for new applicants (passes only with `yes ≥ ceil(2N/3)`, D20), permanent block, migration target, conflict resolution, slash reserve use (passes only with `yes ≥ ceil(2N/3)`, D4; carries the payee list of a `reservePayees` attestation, ≤ 100 payees per proposal). Rejected if outside the hard caps. The contract itself creates a "pay prover" proposal 30 days after a slash without appeal (N10) |
| `vote(proposalId, yes)` | R | One vote per active relayer; changeable until the voting end |
| `execute(proposalId)` | A | [§8.7](#87-governance) timing; pass condition re-checked at execution |
| `pause(reason)` | R | Within the pause limits of [§8.9](#89-pause-and-unpause); a second distinct pauser while a pause is open makes it a full pause (D9) for at most `fullPauseMax` (72 h), after which it falls back to the single-level pause unless a third distinct relayer renews it (D16) |
| `approveUnpause(nonce, unfounded)` | R | At `U` approvals the pause ends; `unfounded` true from at least `U` marks the pauser ([§8.9](#89-pause-and-unpause)) |

#### Getters and formats for relayers

Arguments use the Variant types above: ids `long`, amounts `BigDecimal`, everything else `String`.
Signatures (`walletSig`, `signerSig`, `sigHex`) are `0x` + 130 hex with `v` ∈ {27, 28}; hashes and
digests `0x` + 64 lowercase hex; `merklePath` as in [§8.8](#88-slashing-by-proof) (`""` when the id
is not compacted); `creditsTo`/`fallback` of a kind-0 claim are `""`. Results that are not plain
values are compact JSON with keys in the order listed (amounts as strings, csUSDC scale 6, CS scale
6, POL values as wei integer strings, times in ms, Credits keys base58, Polygon addresses lowercase);
list getters cap `count` at 100.

| Call | Result |
|---|---|
| `approveMint` | `"pending k"`, `"minted"`, `"done"` or `"mismatch"` |
| `attest` | `"pending k"` or `"accepted"` |
| `closeEpoch()` | `"done"` or `"more"` |
| `burnForEvm`, `migrate` | the withdrawal id |
| `getState()` | `{"state":"Bootstrap\|AwaitingVault\|Normal","now","pause":{"on","full","mismatch","nonce","by","second","since","fullUntil"},"blocked","blockDepositLimit" (-1 = none),"nextWithdrawalId","mintedBelow","totalSupply","n","t","u","delayThreshold","creditsConfirmations","proofDepth","signerNonce","lastSlot","epochIndex","epochStart","epochCloseDue","link","vaultView"}` |
| `getLink()` | `{"vault","chainId","domainSeparator","initialSetHash"}` |
| `getVaultView()` | `{"userUsdc","nextDepositId","cap","dailyCap","signerNonce","withdrawOnly","blockedDepositId","period","at"}` |
| `getMint(id)` | `{"id","status":"none\|pending\|minted\|mismatch","hashes":[{"hash","count"}]}` |
| `getWithdrawal(id)`, `getWithdrawalsFrom(id, n)` | `{"id","kind","from","to","creditsTo","fallback","amount" (net),"time","hash"}` or a list of them (compacted ids skipped) |
| `getWithdrawalRoot(bucket)` | the bucket's Merkle root, or `""` |
| `getRelayers()`, `getRelayer(id)` | `{"id","nodeWallet","evmWallet","evmSigner","csReturn","signatureUrl","nodeApi","status","founder","slot","appliedAt","bondCs","bindNonce","orphans","divergences","inactiveReasons","version"}` |
| `getSignerSet(nonce)` (`-1` = latest) | `{"nonce","signers","nodeWallets","evmWallets","foundersToAdd","freezeFounders","hash","recordedAt"}`, or `""` |
| `getSnapshot()` | `{"period","totalSupply","nextWithdrawalId","signerNonce","mintedBelow"}` |
| `getApproved()` | executed vault actions still to sign: `[{"proposalId","kind":"cap\|block\|migration\|gasParams\|minDeposit","cap","dailyCap","target","gasFee","gasPoolTarget","maxRefundPerTx","maxRefundGasPrice","maxRefundPerHour","minDeposit","executedAt"}]` (unused keys `""`) |
| `getVoters(from, count)` | `[{"slot","wallet","registeredAt","eligible":1\|0\|-1}]` |
| `getTrust(wallet)` | `{"wallet","trusted":1\|0\|-1,"trustedDays","reportDays"}` |
| `getReportDays()` | `{"baseDay","days":[...]}` (accepted report days of the last 30) |
| `getCsClaimable(wallet)`, `getParams()`, `bindDigest(...)`, `leaveDigest(...)`, `claimHash(...)`, `pauseHash(...)`, `recover(...)`, `getTime()` | CS amount; `{key: value}`; digests and helpers for the relayer and the console |

A change to these names or formats is a change to the relayer.

### 5.5 Incoming CS (`payable`)

`payable(amount, userData)` runs when a wallet transfers CS to the contract. `userData` is the
transaction's text user field (`cs::trx_uf::ordinary::Text`, id 1) passed as bytes. A `payable`
that throws makes the node return the CS to the sender ([§13.1](#131-verified)), so every invalid
payment MUST throw.

Grammar (UTF-8, at most 128 bytes, fields separated by `|`, decimals with `.` and no exponent,
addresses base58):

| Command | Meaning |
|---|---|
| `bond` | Adds `amount` to the sender's relayer bond (`bondCs`); refused if it would take `bondCs` above 100,000 CS (D18) |
| `ask|<price>` | Places an ask of `amount` CS at `price`; minimum 10 CS |
| `sell|<minPrice>` | Sells into bids from the highest price, not below `minPrice` (0 = any), at most 50 fills; the unsold CS go to the sender's `csClaimable` |

Rules: `amount` positive with at most 6 decimals and at most 10⁸ CS; the contract not paused
(except `bond`, refused while paused too: C1) and not blocked; anything else MUST throw.

### 5.6 Outgoing CS

CS leaves only through `deliverCs`, in one emitted `sendTransaction(contractAddress, to,
amount)` per call, to the wallet's return address. Mints, purchases, sells, cancels, rewards and
bond releases only credit `csClaimable` (M8): a failing emitted transfer can never block a mint
or a trade.

- The emitted transfer's fee is charged to the caller of `deliverCs` through the `max_fee` of its
  call (`solver/src/smartcontracts.cpp` prevalidation, `walletscache.cpp`). Relayers call
  `deliverCs` for new depositors, who have no CS yet, with `max_fee` ≥ 0.03 CS.
- A return address that is a contract makes the emitted transfer a violation and the call fails;
  the CS stay claimable and the owner sets another return address.
- Amounts are rounded down to 6 decimals and to at most 10⁸ CS before the `double` conversion;
  after the conversion the contract checks `BigDecimal.valueOf(d) ≤ intended` and otherwise
  lowers by one unit (L1). The difference stays claimable.
- **No memo**: the node drops user data on contract-emitted transactions
  ([§13.1](#131-verified)). Return addresses MUST be wallets the owner controls; the UI MUST
  warn against exchange deposit addresses that need a memo.

### 5.7 Mint approval counting

At each `approveMint` by relayer `r` for `(depositId, data)` (H1):

1. Ignore if `depositId` is minted (`done`, counted for participation within 10 minutes of the
   mint).
2. Record `r`'s approval under `hash(data)`. A relayer approving two different hashes for one id
   gets an orphan mark; only its first approval counts.
3. Count, for that hash, approvals from relayers that are `Active` at this call (approvals of
   relayers that became `Inactive`, `Exiting` or `Slashed` since are dropped).
4. When the count reaches `T` (evaluated now): mint ([§5.7.1](#571-mint-and-conversion)).
   Approvals for other hashes of that id become orphans for their approvers.
5. If, for an id already minted, another hash later collects `T` approvals: automatic pause with
   reason `mint-mismatch`, since `T` relayers disagree with `T` others. This is a **full** pause on
   Credits: unlike a single relayer's alarm (D2), small burns stop too, and relayers sign nothing
   until it is resolved (N2, N9).
6. Pending entries older than 30 days without reaching `T` are dropped lazily; their approvers
   get no mark (the deposit may still be minted later by fresh approvals).

#### 5.7.1 Mint and conversion

For deposit `(id, to, A, maxCsPrice)`:

1. `fee = bridgeFee`; `net = A − fee` (the vault's `minDeposit` keeps `net > 0`).
2. `budget = min(conversionRate × net, conversionMax)`; if `budget < conversionMin` and
   `net ≥ 10 × conversionMin`, `budget = conversionMin`; for smaller deposits the budget is the
   rate alone (M3).
3. Take asks from the lowest price, oldest first, inside the daily band of [§5.9](#59-order-matching)
   and not above `maxCsPrice` if set (no other price limit, D1), spending at most `budget`
   including the swap fee, at most 50 fills.
4. Mint `A`: `fee` and the swap fee to `buybackFund`, the csUSDC paid to the sellers' balances,
   the rest to `to`; CS bought to `csClaimable[to]`.
5. Mark the id minted; update `mintedBelow`/`mintedAbove`.

The mint never fails because of the order book or of a CS delivery.

### 5.8 Attestations

The contract cannot read Polygon, delegations, consensus participation nor a node's storage. Facts it needs are attested by relayers with
`attest(period, kind, payload, version)`; a fact is accepted when `T` active relayers have
submitted the same `(period, kind, payload)` (underspecified 2, 7), with the exceptions below.
In `Bootstrap` the attesters are the applicants and a payload is accepted when more than half of
the applicants submit it (`T` is not defined there, finding 11); in `AwaitingVault` the attesters
are the active founders ([§5.14](#514-bootstrap)). Pending payloads are bounded as in
[§5.1](#51-state) `pendingAttestations`.

**Negative outcomes need a majority** (review 2026-12-08, finding 1). A value that is good for
someone (a relayer condition true, a wallet present in a participation report) is accepted at `T`
identical submissions. A value that harms someone (a relayer condition false) is accepted only
when more than half of the active relayers submitted it. A wallet is a real trusted signer on day
D if it appears in **any** participation report for D accepted at `T`; absence from one report
is not a proof of absence.

| Kind | Payload | Period |
|---|---|---|
| `vault` | `userUsdc`, `nextDepositId`, `cap`, `dailyCap`, applied signer-set nonce, `withdrawOnly`, `nextDepositId` at block (F13) | digest period; values at the Polygon finalized block with the greatest timestamp ≤ period start |
| `conditions` | relayer id; delegations, trusted in the last 30 days, full node, each `true`, `false` or `unknown` (D18) | the UTC day; read by each relayer in the first hour of the day (block time, 00:00–01:00 UTC); delegations at read time (the node API returns current delegations only, TO VERIFY whether a historical read exists, finding 8); trusted days from `recentTrusted`; the full-node check made that day ([§8.5](#85-relayer-admission)); `unknown` when the data could not be read (an unreachable API, a node out of sync) |
| `voters` | sorted list of registered voters (and pending registrations) with, for each, delegation eligibility `true`, `false` or `unknown`: at least 500,000 CS of active incoming one-year (`Anni`) delegations from other wallets (D19) | the UTC day; read from the node API in the first hour of the day like `conditions`; positive values at `T`, negative only at a majority |
| `participation` | day, chunk index, chunk count, hash of the whole list; the chunk of the sorted list of **all** wallets that were real trusted signers in at least one block of that day, from the `realTrusted` mask of each block, unfiltered (finding 4) | the UTC day of block time; any of the last 30 days, in any order (finding 2); the list is bounded to 128 wallets, chunks of ≤ 4 KB; each chunk is matched separately and the day is accepted when all chunks are |
| `payees` | relayer id, list of ≤ 100 `wallet:amount` of the largest counted delegators, rounded down to whole CS | the epoch; read at the epoch start block |
| `link` | vault address, Polygon chain id, hash of the vault's initial signer set, the vault's initial `cap` and `dailyCap`, and the initial conservative CS price (F9, F13) | once, in `AwaitingVault`; accepted when more than half of the active founders submit it (N12) |
| `reservePayees` | slashed relayer id, purpose, list of ≤ 100 `wallet:amount` | once per reserve-use proposal ([§8.8](#88-slashing-by-proof)) |

**Payload text formats** (exact, so that honest relayers produce byte-identical payloads):
decimals with `.` and no exponent; csUSDC amounts and prices with exactly 6 decimals; CS amounts
with exactly 6 decimals unless whole CS is stated; booleans `1`/`0`; tri-state values `1`/`0`/`u`;
integers in decimal; Credits wallets in base58; Polygon addresses lowercase `0x` + 40 hex; hashes
lowercase `0x` + 64 hex. Lists of wallets are sorted ascending by the raw 32-byte public key
compared as unsigned bytes (not by the base58 text). A list cut for the 4 KB cap holds 64 entries
per chunk: `chunkCount = max(1, ceil(n/64))`, chunk `i` (0-based) holds entries `[64i, 64i+64)`.
List kinds (`conditions`, `voters`) are tallied per element; exact-payload kinds store only
`keccak256(payload)` with a submitter mask. Each relayer submits once per `(kind, period, chunk)`.

| Kind | Payload text |
|---|---|
| `vault` | `userUsdc\|nextDepositId\|cap\|dailyCap\|signerNonce\|withdrawOnly\|blockedDepositId`, period = hour index `floor(t / 3,600,000)` |
| `conditions` | `relayerId:DTF,...` sorted by id (D = delegations, T = trusted, F = full node, each `1`/`0`/`u`), every `Applied`/`Active`/`Inactive` relayer, the submitter's own entry `uuu`; period = UTC day index `floor(t / 86,400,000)` |
| `voters` | `chunkIndex\|chunkCount\|wallet:E,...` sorted, period = day |
| `participation` | `day\|chunkIndex\|chunkCount\|listHash\|w1,w2,...`; `listHash` = `keccak256` of the concatenated raw 32-byte keys of the whole sorted list (`keccak256("")` when empty) |
| `payees` | `relayerId\|wallet:amount,...`, whole CS, sorted by amount descending then by key; period = epoch index, chunk = relayer id |
| `link` | `vault\|chainId\|initialSignerSetHash\|cap\|dailyCap\|conservativePrice`, period 0 |
| `reservePayees` | `relayerId\|purpose\|wallet:amount,...` (CS, 6 decimals, sorted by key), period = proposal id |

`initialSignerSetHash` = `hashStruct(SignerSet{nonce 0, the vault constructor's signers sorted
ascending, their nodeWallets, their evmWallets, foundersToAdd [], freezeFounders false})`. Signer
set 0 is recorded by the contract at `activateBootstrap` (the founders, sorted by signer address),
and a `link` payload whose hash differs is refused. Every later set carries `foundersToAdd = []`
and `freezeFounders = true`.

If `T` identical payee lists are not reached by the epoch close, the relayer's whole share goes
to its node wallet's `csReturn` for that epoch. Payloads are capped at 4 KB.

**Participation reports** (D18, findings 2–4). Every relayer submits the report for day D at its
first cycle of day D+1 and retries until it is accepted; a report submission counts in
participation ([§8.4](#84-fees-buyback-and-rewards)). Accepted days set a bit in `reportDays` and
update `recentTrusted`. The trusted condition of a wallet is false only when at least 20 of the
last 30 days have an accepted report and none of them contains the wallet; with fewer accepted
days it is `unknown` ("missing data is not false"), so a stalled report channel never deactivates
the relayers. Reports follow the same counting logic as the CCS design (daily, deterministic from
`realTrusted`); the two contracts receive their own submissions, but the relayer software can
compute them once.

**Relayer conditions** (D18). After activation the decision on an applicant is the community
vote, not the attestations: an applicant whose conditions are not accepted true by the end of its
vote cannot be activated. Condition and report attestations that differ from the accepted value
lower the submitter's participation (rewards) but do not count toward the divergence rule that
makes a relayer inactive (finding 1b); a condition value counts as divergent only if it differs
from the accepted one on two consecutive days (finding 8). Condition attestations for open
applications and active relayers count in participation.

### 5.9 Order matching

- Asks by price ascending then id; bids by price descending then id. Tick 10⁻⁶ csUSDC.
- A buyer pays `qty × price` per fill, rounded up to 6 decimals, plus `swapFee` of the total,
  rounded up. CS quantities are rounded down to 6 decimals. A fill that would give less than
  0.000001 CS stops the order.
- A seller into bids receives `qty × price − swapFee`, rounded down.
- **Fill size in closed form.** For a fill limited by the buyer's remaining budget, the contract
  computes the largest 6-decimal cost `c` with `c + ceil6(c × swapFee) ≤ remaining` from
  `floor6(remaining / (1 + swapFee))` with at most 2 corrective steps of 10⁻⁶, then
  `qty = floor6(c / price)`, with at most 2 further corrective steps of 10⁻⁶ CS if the rounded-up
  cost and fee still exceed `remaining`. It never steps down one unit at a time: lowering `qty` by
  10⁻⁶ lowers the cost by only `price × 10⁻⁶`, so at a price of 10⁻⁶ (the band decay has no
  floor) that would take 10⁶ steps per fill.
- `lastPrice` = price of the last fill; `dailyStats` roll at UTC day boundaries of block time;
  the 7-day VWAP uses the last 7 complete days.
- **Daily price band (decision D11).** Every ask and bid price MUST lie within
  `[refPrice × (1 − bandDown), refPrice × (1 + bandUp)]` (initially −5 % / +20 %); an order
  outside is refused. Fills happen at the resting order's price, so every fill is inside the band.
  - `refPrice` for a UTC day (block time) = the VWAP of the previous day counting only
    **qualifying fills**, whose value is at least `bandMinTrade` (100 csUSDC) and whose taker and
    maker wallets differ (D17), so tiny trades and trades with oneself cannot move it. It is computed lazily at the first call of the day.
  - **Opening:** before the first qualifying day `refPrice = conservativePrice`, whose initial
    value is set by the founders in the `link` attestation (F9); later changes follow the vote
    rules of [§11](#11-parameters). While it is 0 no order can be placed.
  - **Anti-freeze:** if a day has no qualifying fill, `refPrice` is unchanged; after `bandIdleDays`
    (3) consecutive such days it falls by `bandDown` for every further idle day, until a qualifying
    fill resets `idleDays`. A price set too high therefore cannot freeze the market for good. The
    decay has no floor and only lowers, and someone with two wallets can still ratchet the
    reference up by 20 % a day: both residual risks are accepted (D17, [§3.3](#33-what-is-not-protected) item 8).
  - **Orders left outside a new band** stay in the book but are not filled: matching starts at the
    first ask ≥ the band's floor (a sorted map, `tailMap`) and stops at the band's ceiling; the
    same for bids. Their owners may cancel them as usual.
  - The conversion at mint and the buyback follow the same matching, so they never buy outside
    the band; they keep no price limit of their own (D1).
  - Effect: the price can fall at most `bandDown` per day (a halving takes about 14 days at 5 %)
    and rise at most `bandUp` per day.
- At most 50 fills per call; the rest of the order is returned unspent.

### 5.10 Bond

(Decision D18, replacing the value-based requirements of D6 and D8; D20.) Every relayer, founder
or later, locks the current **bond amount** in `bondCs` through the `bond` command before
`applyRelayer`: **100,000 CS** at deploy. There is no USDC bond and no bond on the vault.

Any active relayer may propose a new bond amount; it passes with `yes ≥ ceil(2N/3)` of the active
relayers ([§8.7](#87-governance)) and applies to applications made after it is executed. The
amount can never go below `MIN_BOND` = **50,000 CS**, fixed in code (D21).

- **Raised:** existing relayers keep the bond they paid; nobody is asked for more.
- **Lowered (D21):** every relayer whose `bondCs` exceeds the new amount gets the difference back
  **30 days** after the change is executed, credited to `csClaimable[csReturn]`. During those 30
  days the whole old bond still answers for any false signature (a proof slashes it in full), so a
  coalition cannot vote the bond down and withdraw it before a theft. The release is lazy (at the
  relayer's next call or a `releaseExcessBond()` by anyone), refused while paused, extended by the
  pauses the relayer started, and void if the relayer is slashed before it. The bonds are not used to bound the vault cap (D20, [§3.3](#33-what-is-not-protected) item 12).

### 5.11 Bounded state and work

- Every collection has a bound in [§5.1](#51-state); a call that would exceed it throws.
- Work per call: at most 50 fills, 50 lazy updates, 100 reward allocations, one emitted transfer.
- Community vote and attestations (D18, finding 10): `voted` is a 1,024-bit bitmap per application
  (128 bytes, ≤ 8 open applications); pending attestations as in `pendingAttestations`;
  `recentTrusted` ≤ 1,024 entries of 4 bytes of bitmap each.
- Long jobs (an epoch close with many relayers) are resumable: a second call continues.
- Withdrawal records: when 2,048 records are kept, the oldest bucket of 1,024 is compacted into
  its Merkle root (leaves = `hashStruct(Claim)` in id order, keccak256, sorted-pair-free binary
  tree, odd leaf promoted). Relayers and the claim page keep and publish the full records.
- Hard invariant: the serialised state stays below 1 MB, and a call at maximum state completes in
  under 1 s on the reference machine, well below the 4 s the node waits for the executor
  ([§13.1](#131-verified)). Measured before the design is frozen ([§12.1](#121-executor-harness-no-node)).

### 5.12 Methods by contract state

(underspecified 4)

Bootstrap states ([§5.14](#514-bootstrap)):

| Method | `Bootstrap` | `AwaitingVault` |
|---|---|---|
| getters | yes | yes |
| `payable` `bond`, `applyRelayer` | yes | no |
| `deliverCs`, `claimCs`, `setReturnAddress`, `setRelayerReturn` | yes | yes |
| `attest` | conditions of other applicants, participation reports | `link` only, by active founders |
| `registerVoter` | yes (eligibility attested by the next `voters` attestation) | yes |
| `activateBootstrap` | yes (an applicant) | — |
| `cancelApplication` | yes, 7 days after applying | yes, for an applicant left in `Applied` |
| `leave`, `withdrawBond` | — | yes (N7) |
| `proveFalseSignature` | — (no vault yet) | — (no vault yet) |
| everything else | no | no |

After `Normal` is reached:

| Method | Normal | Paused | Blocked | Blocked + migration |
|---|---|---|---|---|
| `transfer`, `transferFrom`, `approve` | yes | yes | yes | yes |
| `approveMint` | yes | no | yes, ids < `blockDepositLimit` once attested | same |
| `burnForEvm` | yes | only net amounts below `delayThreshold` (D2); none during a full pause (`mint-mismatch` or a second distinct pauser, D9) | yes | yes |
| `migrate` | — | no | — | yes |
| `deliverCs`, `claimCs`, `setReturnAddress`, `setRelayerReturn` | yes | yes | yes | yes |
| `payable` `ask`/`sell`, `placeBid`, `buy` | yes | no | no | no |
| `payable` `bond`, `applyRelayer`, `activate` | yes | no | no | no |
| `voteApplication` | yes | yes (the vote clock stops while paused, finding 9) | no | no |
| `registerVoter` | yes (eligibility attested by the next `voters` attestation) | yes | yes | yes |
| `cancelApplication` | yes | yes | yes | yes |
| `appeal` | yes | yes | yes | yes |
| `cancelAsk`, `cancelBid` | yes | yes | yes | yes |
| `leave`, `withdrawBond` | yes | no | yes (end-of-life rule) | yes |
| `proveFalseSignature` | yes | yes | yes | yes |
| `attest`, `submitDigest`, `updateStatus` | yes | yes | yes | yes |
| `propose`, `vote`, `execute` | yes | yes (only risk-lowering kinds execute) | yes | yes |
| `buybackTick` (and the lazy slot) | yes | no | no: the buyback stops at the block ([§8.10](#810-permanent-block-migration-and-end-of-life)) | no |
| `closeEpoch` | yes | allocation of what was bought | yes | yes |
| `pause`, `approveUnpause` | yes | yes | yes | yes |

### 5.13 Errors

Methods throw `IllegalStateException` with a stable message prefix (`paused`, `blocked`,
`not relayer`, `version`, `mismatch`, `amount`, `address`, `bond`, `cap`, `time`, `proof`,
`limit`). A failed call keeps the previous state and emits nothing (verified in the executor
harness).

### 5.14 Bootstrap

**Polygon chain id.** `Bind` signatures are verified already in `Bootstrap`, before any attestation
can bring the chain id, so the chain id is a compile-time constant `EVM_CHAIN_ID` (137 for Polygon PoS mainnet,
80002 for Polygon Amoy, 31337 for the Anvil test chain), substituted by the build tooling for test variants;
relayers check it before applying by comparing their own `Bind` digest with the `bindDigest`
getter.

**Signer sets of at least 2 members.** The vault refuses a `SignerSet` with fewer than 2 signers
and applies sets only in nonce order ([§6.3](#63-methods)), so one such set would block every later
set. The contract never records one: a voluntary `leave` that would take the set below 2 is
refused (`state`); an involuntary removal (slash, inactivity, divergence) that would leave fewer
than 2 changes the relayer's status but records no set, so the last valid set stays current until
membership is back to at least 2, and the removed relayer's `exitNonce` is the first set recorded
after it.

(underspecified 15; decision D7, 2026-11-06, founder admission by D18) One person deploys, nobody
holds privileges, and the bridge starts only with at least 3 relayers.

1. **Deploy on Credits.** Anyone (in practice one project member) deploys `CsUsdcBridge` with no
   relayers, no owner and no constructor privileges. It starts in state `Bootstrap`: no mints, no
   burns, no orders; only the methods of the bootstrap table in
   [§5.12](#512-methods-by-contract-state).
2. **Founders apply** (D18). Anyone meeting the relayer conditions may apply: the 100,000 CS bond
   (through `bond`), at least 500,000 CS of 1-year delegations, a real trusted signer in the
   last 30 days, a full node. In `Bootstrap` there are no incumbents and no vote: the applicants
   attest each other's conditions and the participation reports ([§8.5](#85-relayer-admission)
   rules); an applicant meets the conditions when more than half of the other applicants attest
   it, and is then a founder automatically. With exactly 3 applicants this means unanimity: one
   applicant can hold up the other two until a fourth applies or it cancels (N12, accepted).
3. **Activation on Credits.** When at least 3 applicants meet the relayer conditions, an applicant (not anyone,
   N6) calls `activateBootstrap()`: they become `Active` founders, the state becomes
   `AwaitingVault`, signer set 0 is recorded (the founders sorted by signer address, `foundersToAdd
   = []`, `freezeFounders = false`), and the version hashes the founders declared in
   `applyRelayer`/`attest` (≤ 16) become the first admitted versions ([§7.7](#77-code-verification)).
   Before that any version string of 1–80 characters is accepted; after it, other builds are
   refused until governance admits them. Fewer than 3: nothing starts; an applicant may `cancelApplication()` and take
   its bond back 7 days after applying.
4. **Vault deploy.** The vault is deployed after that. Its constructor takes the founders as
   `(signer, nodeWallet, evmWallet)` triples equal to the active set and the bindings recorded on
   Credits (anyone can check this before using it; F2). No bond is paid on Polygon (D18). The vault
   refuses deposits while it has fewer than 3 signers (L5).
5. **Link.** More than half of the active founders attest `link` (vault address, Polygon chain id,
   hash of the initial signer set, initial `cap` and `dailyCap`, initial conservative CS price)
   on Credits; the attested hash must equal the one of signer set 0 and the chain id must equal
   the contract's `EVM_CHAIN_ID`; the contract stores the vault address and the
   EIP-712 domain separator from it, and the state becomes `Normal` (`normalSince` = now).
6. **No vault ever linked (N7).** In `AwaitingVault` founders may `leave()` and withdraw their
   bond 7 days later, without the vault conditions. If active founders fall below 3, the state
   returns to `Bootstrap`, the remaining founders return to `Applied` and may cancel.
7. **Publication (N6).** A deploy cannot stop strangers from applying in `Bootstrap`: several
   Sybil applicants with real delegations could reach "more than half of the others" without the
   intended founders and activate themselves; they need real nodes that were trusted signers,
   500,000 CS of delegations each and the 100,000 CS bond (D18). The defence is operational: the Credits address is
   published only together with the vault address and the founders' node wallets, after the link;
   the release tells users to check the founders against `getRelayers()` and the vault's
   constructor arguments. The intended founders pay their bonds and apply within minutes of the
   deploy, before anything is announced (finding 11). Participation reports for the 30 days before
   the deploy may be submitted in `Bootstrap`: they are deterministic from the chain, so founders
   need not wait for a trusted day after the deploy. If a stranger activates first, the project redeploys and publishes the
   new address; nothing of value was ever deposited. Stronger in-contract options were declined
   (decision D10).

The deployer gains nothing from deploying: no key in either contract, no fee, no vote it would
not have as a relayer.

---

## 6. Polygon contract `UsdcVault`

Solidity ≥ 0.8.24, no proxy, no owner. Uses OpenZeppelin `SafeERC20`, `ECDSA`, `EIP712`,
`ReentrancyGuard`. To stay under the EIP-170 size limit, part of the code lives in four external
libraries (`VaultSigLib`, `GasPoolLib`, `PauseLib`, `MigrationLib`): deployed and linked at deploy,
stateless, reached by `DELEGATECALL` only from the vault, at addresses fixed in the vault's code
(I11). Constructor: USDC token address, the founders as `(signer, nodeWallet,
evmWallet)` triples (all initial signers are founders, [§5.14](#514-bootstrap); F2), initial cap and daily cap, Credits
contract address (informational).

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
| `refundedWindow` | Refunds paid in the current clock hour, one fixed bucket (`block.timestamp / 1 hour`); across a bucket boundary up to 2 × `maxRefundPerHour` can be paid within 60 minutes (accepted) |
| `submitterOf[address]` | Submitter account → the Polygon wallet that registered it with `setSubmitter` (F6) |
| `whitelist`, `isWhitelisted` | Trusted signers for immediate large claims |
| `foundersBelowTwoSince` | Time `foundersInSet()` fell below 2 (0 otherwise) |
| `nextDepositId` | Sequential |
| `userUsdc` | User funds: deposits − claims − migrations |
| `claimed[uint64]` | Withdrawal ids paid or queued |
| `queue` | FIFO of queued claims `(id, to, amount, kind, creditsTo, fallback, unlockTime)` |
| `cap`, `pendingCap`, `pendingCapTime` | Vault cap on `userUsdc` |
| `dailyCap`, `pendingDailyCap`, `pendingDailyCapTime` | Rolling 24-h claim cap |
| `window` | Claims of the last 24 h, as 24 hourly buckets (L4): an amount counts for 23 to 24 hours, so up to about 2 × `dailyCap` can be paid within 24 h across a boundary ([§3.3](#33-what-is-not-protected)) |
| `undelayedWindow` | Claims without a whitelist majority in the last 24 h, hourly buckets (H3) |
| `paused`, `pausedBy`, `secondPauser`, `fullPause`, `fullPauseUntil`, `lastPauseBy[address]`, `withdrawOnly`, `blockedDepositId` | `fullPause` set by a second distinct pauser (D9); it counts only while `block.timestamp < fullPauseUntil` (D16) |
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
| `deposit(amount, creditsTo, maxCsPrice)` payable | user | `maxCsPrice` is `uint64` in units of 10⁻⁶ csUSDC per CS, 0 = no limit. `currentGasFee() ≤ msg.value ≤ gasFee` (`currentGasFee()` is `gasFee`, or 0 while `gasPool ≥ gasPoolTarget`), else revert; all of it is added to `gasPool` (D13, F5). The deposit page sends `gasFee` unless the pool is at least 1.5 × the target. Not paused, not `withdrawOnly`; `signers.length ≥ 3` (L5); `amount` > 0 and ≥ `minDeposit`; `creditsTo ≠ 0`; `userUsdc + amount ≤ cap`. Pulls USDC measuring the balance delta. Emits `Deposit(id, from, amount, creditsTo, maxCsPrice)` |
| `claim(Claim, sigs)` | anyone | **While fully paused** (D9): refused. **While paused** (D2, N2): paid only if `kind = 0`, `amount < delayThreshold`, the H3 test passes (a whitelist majority among the signatures, or `undelayedWindow + amount ≤ delayThreshold`) and the rolling daily cap allows it; otherwise the call reverts, is not queued and does not mark `claimed`; both windows are updated as in normal mode. **Not paused:** not claimed; `threshold()` valid signatures; `kind 1` rules below. If the rolling daily cap would be exceeded, the claim is queued (M4) instead of reverting. A direct claim is paid only if, after it, the window still leaves room for the oldest unlocked queued claim (`window + amount + head ≤ dailyCap`); otherwise it is queued behind it (F10). If the signatures include fewer than `floor(W/2)+1` whitelisted signers (`W` = whitelisted members of the signer set; `W = 0` always counts as fewer) and `undelayedWindow + amount > delayThreshold`, it is queued for 24 h (H3). Else paid. Marks `claimed[id]`. An id already claimed (paid or queued) reverts `AlreadyClaimed` in every mode, paused included (not `PausedClaimRefused`), and changes nothing |
| `executeQueued(count)` | anyone | Not paused; walks at most `count` entries of the queue from `queueHead` in FIFO order and pays each claim whose unlock time has passed and that fits in the rolling daily cap; the oldest unlocked claim that does not fit yet keeps its place and reserves its amount: later claims are paid only if they leave room for it (F10); a claim above `dailyCap` (only possible if the cap was lowered after the burn) is paid when the rolling window is otherwise empty and nothing is reserved. One entry never makes the call revert: a queued payout uses a non-reverting transfer, and a refused one (for example to a recipient Circle has blacklisted) or a failed `kind 1` payout is undone exactly, emits `QueuedClaimFailed`, reserves nothing, keeps its place and is retried by later calls. An entry above `userUsdc` (reachable only once I1 is broken, when relayers pause) reserves nothing and is skipped, so FIFO is not kept in an insolvent vault. `queueHead` then advances over the leading paid entries. Returns how many it paid |
| `updateSigners(SignerSet, sigs)` | anyone | `threshold()` of the current signers; `nonce = signerNonce + 1`; new set of at least 2 signers (with 1, every threshold action would be locked for ever, since `threshold()` is at least 2), sorted, ≤ 64, with a node wallet and a Polygon wallet per signer; updates `nodeWalletOf`, `signerOf` and `evmWalletOf`; sets `removedAt[nodeWallet]` only for a node wallet with no key left in the new set and clears it for one that is re-added (F3, F11); `foundersToAdd` only while not `foundersFrozen`, each in the new set (once frozen it must be empty); `freezeFounders` sets `foundersFrozen`, and `true` on an already frozen vault is a no-op (Credits sends it on every set from nonce 1). Founders are signer keys: a founder that rotates its key after the freeze stops counting as a founder, on both chains. Founders leave the founder set only by their own `FounderRemoval` or a matured removal. A key, once bound to a node wallet in `nodeWalletOf`, can never be bound to another |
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
direct claim is queued (`firstSeen` = now) and returns `Queued`; a queued one stays queued with
`QueuedClaimFailed`; `executeQueued` retries it, and it is paid to `fallback` once 30 days have
passed since it was queued. Every claim's `to`, and a `kind 1` claim's `fallback`, is never zero,
the vault or the USDC token, and a `kind 1` `creditsTo` is never zero: such a claim reverts
`BadClaim` for ever, so Credits refuses these addresses before burning ([§5.4](#54-methods)). The new vault's `depositFromMigration` MUST
accept calls only from its registered predecessor and MUST pull the USDC with `transferFrom`
measuring the balance delta (M9).

**Events.** `Deposit(uint64 indexed id, address indexed from, uint256 amount, bytes32 creditsTo,
uint64 maxCsPrice)`; `Claimed(uint64 indexed withdrawalId, uint8 kind, address indexed to, uint256
amount)` when paid (for `kind 1`, `to` is the actual recipient: the target or the fallback); `ClaimQueued(uint64 indexed withdrawalId, uint256 index, uint64 unlockTime,
bool delayed)`; `QueuedClaimPaid(uint256 indexed index, uint64 indexed withdrawalId)`;
`QueuedClaimFailed(uint256 indexed index, uint64 indexed withdrawalId)` (a queued payout refused, retried later);
`MigratedToTarget`, `MigrationFallbackPaid`; `SignersUpdated`, `PauseApplied`, `Unpaused`,
`CapSet`, `VaultBlocked`, `MigrationSet`, `MinDepositSet`, `SubmitterSet`, `Refunded`. A claim's
`creditsTo` and `fallback` are not in `Claimed`: readers take them from `queued(index)`, from the
call data or from the migration events. Views the relayers read: `signers()`, `signerNonce()`,
`nodeWalletOf`, `signerOf`, `evmWalletOf`, `threshold()`, `unpauseThreshold()`, `nonces(uint8)`,
`pauseNonces(address)`, `userUsdc()`, `nextDepositId()`, `cap()`, `dailyCap()`, `minDeposit()`,
`withdrawOnly()`, `blockedDepositId()`, `claimed(uint64)`, `queueHead()`, `queueTail()`,
`queued(uint256)`, `paused()`, `isFullyPaused()`, `domainSeparator()`, `hashTypedData(bytes32)`,
`gasPool()`. `claim` returns a `ClaimOutcome`; `executeQueued(count)` returns how many it paid.

No function transfers user USDC except `claim`/`executeQueued`. The vault holds no bond and no slash reserve (D18).

**Gas pool (D13).** The submitter (`msg.sender`) of a call that applies a signed update is
refunded from `gasPool` at the end of the call, only if it is a relayer's Polygon wallet or the
submitter it registered, for a node wallet with a key in the current signer set (F6); anyone else
may still submit, unrefunded, so a front-runner gains nothing. Refunded calls: `updateSigners`, `requestFounderRemoval`, `cancelFounderRemoval`,
`setWhitelist`, `setCap`, `pause`, `unpause`, `permanentBlock`, `setMigration`, `setGasParams`, `setMinDeposit`. Refund = `min((gasleft at entry − gasleft before the refund + 21,000 + 16 × calldata bytes) ×
min(tx.gasprice, maxRefundGasPrice), maxRefundPerTx, gasPool, maxRefundPerHour − refundedWindow)`;
gas is measured before the transfer, `gasPool` and `refundedWindow` are updated before it
(checks-effects-interactions), and the transfer forwards a fixed stipend of 50,000 gas (F6). Only a call that changes state is refunded (the first valid submission; a call
that reverts pays nothing and a replayed nonce reverts); the refund is sent under the reentrancy guard and, if that transfer fails, is credited back to
the pool without reverting the update. Nothing is refunded when the pool is empty: the update still applies. The calldata term counts
every byte of `msg.data` at 16 gas, and the 21,000 base is counted for every refunded call, so a
submitter can pad the calldata (or batch calls) to be refunded somewhat more than it paid. This
is accepted: only an eligible relayer's submitter is refunded, and the excess is bounded by
`maxRefundPerTx` per call and `maxRefundPerHour` per clock hour (`refundedWindow` is one fixed
hourly bucket, [§6.1](#61-state)). Measured on Polygon Amoy on 2026-12-09 at 60 gwei: a `pause` was
refunded 0.014736 POL (245,600 gas) and an `unpause` 0.0092412 POL (154,020 gas).
User calls (`deposit`, `claim`, `executeQueued`) and `setSubmitter` are not refunded. The vault rejects plain POL transfers (`receive` reverts). `gasPool` is an internal counter:
refunds are paid from it only, and `address(this).balance ≥ gasPool` (POL forced in by
`selfdestruct` stays unreachable, harmlessly; F14).

### 6.4 Reentrancy and tokens

Native USDC on Polygon (`0x3c49…3359`) is an upgradeable proxy controlled by Circle, which can blacklist addresses (the vault included) and pause transfers; it has no transfer fee and no callbacks. The vault still uses
`nonReentrant` on every external function that moves tokens, and checks balance deltas on
deposits.

---

## 7. Relayer process

### 7.1 Components

- Credits client: Thrift API of the operator's own node (never a shared gateway). The `nodeApi` declared for the full-node check SHOULD be a rate-limited front or a second, API-only node, not the consensus node's own API, which would otherwise become a public DoS target (finding 7e).
- Polygon client: at least 2 independent RPC providers, queried for the same `finalized` block; a
  disagreement on a block hash or a log stops the cycle and raises an alarm.
- Signer: holds the node wallet key (the node's own) and the Polygon signing key it generated; never the Polygon wallet ([§7.8](#78-keys)).
- Submitter: sends pending signed updates to the vault from a hot Polygon account that the Polygon wallet registered with `setSubmitter`; the gas pool refunds it (D13, F6). The only POL on the server is in this account.
- Publisher: writes signed withdrawals, full withdrawal records and digests as static JSON under
  `signatureUrl`.
- Store: a local database with cursors and the history of what was signed.

### 7.2 Cursors

| Cursor | Meaning |
|---|---|
| `nextDepositToRead` | Next Polygon deposit id to process |
| `nextWithdrawalToSign` | Next Credits withdrawal id to sign |
| `signedWithdrawals[id] = (data hash, Credits block)` | Never sign two different data for one id |
| `approvedDeposits[id] = data hash` | Never approve two different data for one id |
| `digestPeriod`, `attestations` | Last digest and attestations submitted |

Every cursor and record is written to the store before the corresponding action is sent
("submitted" first), so a restart never repeats an action with different data.

### 7.3 Deposit loop

1. Read `finalized` from each Polygon source; use the lowest common block whose hash all sources agree on.
2. Read `Deposit` logs of the vault up to that block; index by `id`; require ids to be
   contiguous from `nextDepositToRead`. A gap means a source is incomplete: retry, never skip.
3. For each new id, check on Credits that it is not minted, then call `approveMint` with
   `max_fee` ≥ 0.03 CS. If the call fails for a reason other than `done`, retry later.
4. Advance the cursor only after the approval is recorded on Credits or the id is minted.
5. After a mint, call `deliverCs(to)` for the depositor if `csClaimable[to] > 0` and the
   depositor has no CS.

### 7.4 Withdrawal loop

1. Read withdrawals from Credits by id, starting at `nextWithdrawalToSign`, only from blocks at
   least `creditsConfirmations` deep (10 blocks, ≈ 13 s; mainnet measured on 2026-11-06 at
   1.26 s per block, no reorganisation in the available logs), only while the node is in sync (last block time within 60 s of the wall
   clock), not in an uncertain or fork state, and with no `uncertainBlock` reported within the
   last `proofDepth` blocks (M2, F12). The block of a `burnForEvm` is found with
   `TransactionsGet` on the contract and the transaction's `poolNumber`.
2. Check the record against the contract's stored hash; build `Claim`; sign; store with the
   block; publish `/<chainId>/<vault>/claims/<id>.json` with the data, the signature, the block
   and the version.
3. During a pause started by one relayer (D2), sign only withdrawals with a net amount below
   `delayThreshold`, and only if the own watchdog passes. Sign nothing during an automatic
   (`mint-mismatch`) pause or while the own watchdog fails ([§7.5](#75-watchdog-every-cycle)).

### 7.5 Watchdog, every cycle

Invariant I1: `csUSDC totalSupply + Σ net amounts of withdrawals not claimed on the vault ≤
userUsdc`. The gas pool is POL and counted apart; the vault holds no bond (D18). Also: no mint without a matching finalized
deposit; no claimed withdrawal id without a Credits record with the same hash; vault signer set
equal to the Credits active set (after the latest update); queued claims on the vault match
Credits records. On any failure: pause both contracts, publish the evidence, stop signing.

### 7.6 State digests

(M7) Every digest period (1 hour), the contract takes at the first call of the period a snapshot
of its own `totalSupply`, `nextWithdrawalId`, signer-set nonce and mint watermark. Each relayer
submits `keccak256` of these 32-byte words: period, `totalSupply` units, `nextWithdrawalId`,
signer-set nonce, mint watermark, `userUsdc` units, `nextDepositId`, `cap` units, `dailyCap` units,
vault signer nonce, `withdrawOnly`, `invariantOk` (the Polygon values at the finalized block with the
greatest timestamp ≤ period start, found by a binary search on headers that every Polygon source must
agree on; a source without state there skips the period), as `0x` + 64 hex, and publishes the
clear values, plus, outside the hash,
the POL balance of its Polygon wallet and of its submitter account, so a relayer that cannot pay gas
is visible (D13). The contract counts the
most common digest; a relayer whose digest differs from one that has at least `T` submitters
gets a divergence mark.

In the same loop each relayer submits every signed vault update that has reached its signatures
and is not applied yet, after a random delay of 0–120 s so that relayers do not all pay for the
same update; the gas pool refunds the first submitter (D13).

In the same loop each relayer calls `buybackTick()` early in each hour slot if no call has
consumed the slot yet (the slot also runs lazily at the start of any state-changing call), and
`closeEpoch()` after the epoch end.

### 7.7 Code verification

1. **Admitted versions.** The relayer is published as source with reproducible builds; the hash
   of each release is admitted by governance. Approvals, attestations and digests carry the
   version hash; the contract refuses unadmitted versions. A retired version stays valid for
   14 days. An urgent version is admitted immediately when more than half of active relayers
   vote yes and `T` of them already run it (L7). This coordinates upgrades; it does not prove
   what runs.
2. **Consensus on outputs.** Honest relayers compute the same data from the same chains; the
   contract mints on identical approvals and compares digests.
3. **Automatic consequences.** Divergence of digests in 3 of the last 24 digest periods
   (condition and report attestations only lower participation, [§5.8](#58-attestations), finding 1b), or more than 3
   orphan approvals in 7 days → `Inactive` until back in line. A relayer made `Inactive` by
   divergence keeps its pause right and stays in the vault signer set for 7 days (M7). No
   slashing without proof.
4. **Later option.** Remote attestation of the binary on TEE hardware (Intel TDX, AMD SEV).

### 7.8 Keys

- Keys never appear in code, repositories or logs. Files mode `0600`, owned by the relayer user.
- A relayer's operator manages **two wallets**, one per chain; the software adds one key of its
  own (D14). They are kept apart so that a compromised server cannot take the bond or the rewards:

  | Key or wallet | Chain | Holds | Where | Used for |
  |---|---|---|---|---|
  | Node wallet | Credits | the 100,000 CS bond (every relayer, D18); a little CS for fees (≈ 0.02 CS per approval); receives the ≥ 500,000 CS of 1-year delegations | relayer server (it is the node's key) | registering, approvals, attestations, digests, votes, `buybackTick`, pause; rotating the key, changing `csReturn` and leaving only with the Polygon wallet's signature |
  | CS return address (`csReturn`) | Credits | receives the CS bond back and the owner share of rewards | offline, any non-contract Credits wallet | chosen in `Bind`, signed by the Polygon wallet (D15); never signs anything for the relayer |
  | Polygon wallet (`evmWallet`) | Polygon | a few cents of POL; no bond (D18) | the operator's own device, not the server; an ordinary key-held account (F15) | signing `Bind` and `Leave`; `setSubmitter` |
  | Submitter account | Polygon | a little POL, refilled by the gas refunds | relayer server | sending signed updates to the vault; refunded from the gas pool (F6) |
  | Polygon signing key (`evmSigner`) | Polygon | nothing | relayer server, generated by the software | EIP-712 signatures only (claims, signer sets, caps, pause, gas parameters); signing costs nothing |

- The Polygon signing key MUST NOT hold funds and MUST differ from the Polygon wallet.
- Submitting signed messages to the vault is open to anyone; the gas pool refunds only a
  relayer's Polygon wallet or its registered submitter (D13, F6). Claims are always paid by the user.
- Losing the Polygon wallet's key means the relayer can no longer leave or change `csReturn`: keep it backed up (F15).
- The node wallet is the node's key and is on the server: a thief of the server can act as the
  relayer but cannot leave, rotate the key, change `csReturn` or take bonds and rewards (D15,
  [§3.2](#32-what-is-protected)).
- **What an operator needs** (D14, D18): a full node that was a real trusted signer in the last
  30 days, with a public node API for the full-node check; on Credits, the node wallet with the
  100,000 CS bond, a little CS for fees and at least 500,000 CS of one-year delegations received;
  on Polygon, a wallet with a few cents of POL. After activation, also the community vote.

### 7.9 Restarts

On start: reload cursors; re-read every withdrawal signed in the last 24 hours and check the
published file matches the stored hash and that its Credits block is still in the chain;
re-check pending approvals. A crash between storing and sending repeats the same data, which the
contracts treat as a duplicate.

---

## 8. Flows

### 8.1 Deposit (Polygon → Credits)

1. User approves USDC and calls `deposit(100 USDC, creditsTo, maxCsPrice=0.03)` on the vault.
   The deposit page fills `maxCsPrice` by default with a multiple of `lastPrice` read from the
   contract (for example ×2, N11); 0 means no limit and is the user's explicit choice (D1).
2. Each relayer, after finality (≈ 1 s), calls `approveMint(id, to, 100, 0.03, txHash, version)`.
3. At `T` approvals for the same data: fee 0.05 to the fund; conversion budget = 2 % × 99.95 =
   1.999 csUSDC; CS bought from the lowest asks to `csClaimable[to]`; the rest credited as csUSDC.
4. A relayer calls `deliverCs(to)`: the CS reach the user's wallet.
5. Approvals after the mint return `done` and count for participation within 10 minutes.

### 8.2 Withdrawal (Credits → Polygon)

1. User calls `burnForEvm(100, 0xBob)`: 0.05 to the fund, 99.95 burned, withdrawal `id` recorded.
2. Relayers sign `Claim(id, 0, 0xBob, 99950000, 0, 0)` (99.95 USDC in 6-decimal units) once its block is deep enough, and publish.
3. The claim page fetches `T` signatures and Bob sends `claim`. Without a whitelist majority among
   the signatures and above the rolling 1,000 USDC, it is queued for 24 hours, then
   `executeQueued`. If the rolling daily cap is full it waits in the queue until the window
   allows it, without blocking smaller claims behind it. A single withdrawal can never exceed the
   daily cap: larger amounts are split into several burns.

### 8.3 Swap

- Ask: Carol sends 10,000 CS with user data `ask|0.01` → ask id.
- Buy: Alice calls `buy(101, 0)`; she pays 100 csUSDC to Carol's balance plus 0.1 fee to the fund;
  10,000 CS go to her `csClaimable`; she calls `claimCs()`.
- Bid and sell are the mirror image, with the fee taken from the seller's proceeds.

### 8.4 Fees, buyback and rewards

1. Bridge fees and swap fees accumulate in `buybackFund` (csUSDC).
2. **Epoch bookkeeping.** An epoch is 7 days = 168 hour slots of block time. At the first
   state-changing call after an epoch ends (whether or not `closeEpoch()` has run), the contract
   rolls the epoch: `epochStart` advances by whole epochs, `epochFund` = the whole of
   `buybackFund` (a sub-ledger of it, not a separate balance), `sliceBudget = epochFund / 168`.
   Fees arriving during an epoch wait for the next one.
3. **Slots (D1, N3).** At the start of every state-changing call, before the method body, if a
   new hour slot has begun since `lastSlot`, the contract runs that slot's buyback: it buys CS
   from the lowest asks, oldest first, for at most `sliceBudget`, with no price limit and no
   swap fee, at most 25 fills, and sets `lastSlot`. The first call of a slot consumes it whether or
   not anything was bought; skipped slots are not caught up. `buybackTick()` only triggers this
   explicitly. The carrying call then does its own work within its own 50-fill bound. An unspent
   slice stays in `buybackFund`.
4. **What the slices achieve.** Because the slot runs before any other action in the slot, a
   manipulator cannot empty the cheap asks and trigger the slot in the same call or slot. With
   the daily band, though, it does not need to: by holding the reference price up with one
   qualifying wash fill a day, it parks the cheaper honest asks below the floor and the slices
   buy from its own ask ([§3.3](#33-what-is-not-protected) item 8, F7; D17 requires two wallets, the risk is accepted).
5. **`closeEpoch()`** (after the epoch end, resumable) splits the CS bought during the epoch
   equally among relayers active for the whole epoch with ≥ 80 % participation.
6. **Participation** (underspecified 6) = approvals of the epoch's minted deposits within 10
   minutes of the mint, digests submitted, condition attestations for open applications and active
   relayers (N5), and participation reports submitted (finding 2), over the number expected of each; an epoch without deposits counts the others only.
7. Each relayer's share: `ownerShare` (20 %) to its CS return address (`csReturn`, D15), the rest
   to the payees attested for that epoch ([§5.8](#58-attestations)) pro rata; the remainder to
   `csReturn`. Credited to `csClaimable`.
8. Whatever the slices did not spend carries over to the next epoch's fund.

### 8.5 Relayer admission

(Decision D18.)

1. The software generates the Polygon signing key; the Polygon wallet and the signing key sign `Bind`, which names the CS return address ([§4.1](#41-identities-of-a-relayer)). The node wallet pays the 100,000 CS bond (`bond` command). No bond is paid on Polygon.
2. The node wallet calls `applyRelayer(evmWallet, evmSigner, csReturn, signatureUrl, nodeApi, version, walletSig, signerSig)`; `csReturn` is the Credits address that will receive the CS bond and the rewards (D15); `nodeApi` is the public address of the node's API for the full-node check.
3. Each relayer's software checks the relayer conditions every day and attests them
   (`conditions`, [§5.8](#58-attestations)):
   - **delegations**, from its own node in the first hour of the UTC day (`DelegatedItem`:
     `wallet`, `sum`, `validUntil`, `fromTime`, `coeff`; current state, since the API offers no
     historical read, finding 8): counted are incoming delegations with
     `coeff = 4` (`Anni`, a term of at least ≈ 364 days, [§13.1](#131-verified)),
     `validUntil > now`, from wallets other than the node wallet (D14); the relayer console warns
     the operator 30 days before a delegation expires (finding 13: the condition no longer flips
     30 days early, and the 30-day rule of [§8.6](#86-inactivity-conditions-divergence) covers the
     time a renewal takes); total counted
     ≥ 500,000 CS; at least 2 distinct donors and no donor above 70 % of the total (carried over
     from the earlier rule); warning only (not blocking): donors linked to each other or to the
     node wallet by direct transfers in the last 6 months;
   - **trusted participation**: the node wallet has a trusted day in `recentTrusted`, that is, it
     appears in at least one accepted `participation` report of the last 30 days (it signed at
     least one block as a real trusted node, from the `realTrusted` mask); false only when at
     least 20 of the last 30 days have an accepted report and none contains it, otherwise
     `unknown` ([§5.8](#58-attestations));
   - **full node**: every relayer asks the candidate's `nodeApi` for the same 5 blocks. `head` is
     the first block of the UTC day and `seed = (day, relayer id, hash of head)`; block `k` (1–5)
     is `seq_k = 1 + (keccak256(seed ‖ k) mod (head − minAge))`, with `minAge` = 1,000,000 blocks
     (older than anything a pruned node keeps; configurable only so a private test network can use
     50). The call is `PoolInfoGet`, and the relayer compares each block hash and previous-block
     hash with its own node; a relayer never attests its own conditions: all 5 match → `true`; a mismatch or a missing block → `false`; the API unreachable or
     timing out → `unknown`, which never counts toward the 30-day rule nor as a divergence
     (finding 7). The exact Thrift call is TO VERIFY ([§13.2](#132-to-verify)).
4. **Before activation** (`Bootstrap`): the applicants attest each other's conditions; an
   applicant meeting them is a founder automatically, with no vote ([§5.14](#514-bootstrap)).
5. **After activation**: the community vote runs for 14 days from `applyRelayer`, moved forward
   by the time the contract spends paused (finding 9). Voters are the active relayers and the
   community node wallets registered before the application (`registerVoter`) whose accepted
   eligibility shows at least 500,000 CS of active one-year delegations from other wallets
   (D19); one vote each, final, not for their own node. The applicant is admitted as soon as it
   has yes votes from at least one third of the active relayers **and** yes votes from at least
   one third of all eligible voters, relayers included (D19). If both are not reached by the end
   of the 14 days it is `Rejected` and the bond is withdrawable after 7 days (L2). An applicant
   may also `cancelApplication()` 7 days after applying.
6. `activate` after a passed vote, with the conditions accepted true not older than one day; if
   they are older, later calls retry until 90 days after the vote passed. There is no check against
   the vault cap (D20). The relayers sign the new `SignerSet`; anyone submits it to the vault.

### 8.6 Inactivity, conditions, divergence

- Participation below 50 % over 14 days → `Inactive`.
- Any relayer condition (delegations, trusted participation in the last 30 days, full node)
  accepted false for 30 consecutive days → `Inactive` (D18); a negative value needs more than half
  of the active relayers, and `unknown` values neither start nor extend the 30 days
  ([§5.8](#58-attestations), findings 1, 2, 7). When all conditions are attested
  true again → `Active` with the same bond, without a new vote.
- Divergence and orphan rule of [§7.7](#77-code-verification).
- `Inactive` relayers are out of `N` and `T`; they leave the vault signer set at the next
  `SignerSet` (7 days after the change for divergence); they may `leave()` and recover the bond
  under the rules of `withdrawBond`, or return to `Active` when the condition clears.

### 8.7 Governance

(M5)

- `votingEnd = created + 14 days`. `passedAt` is recorded at the first call (vote or execute)
  where yes > half of the active relayers at that moment.
- Executable in `[max(passedAt, votingEnd) + 7 days, + 21 days]`, re-checking yes > half of the
  active relayers at execution. A change of `N` during the vote is taken into account at
  execution only.
- Immediate when it only lowers risk: lowering the vault cap, the daily cap or the conservative
  price, retiring a version (with its 14-day grace), a permanent block. These execute as soon as
  `passedAt` is set.
- Proposals created by the contract itself: "pay prover" 30 days after a slash without appeal
  (N10). It still needs the votes.
- Two-thirds proposals (slash reserve, D4; vault cap and daily cap, bond amount, D20): pass when
  `yes ≥ ceil(2N/3)` of active relayers, `N` taken at execution (N = 2 → 2, 3 → 2, 4 → 3, 5 → 4,
  7 → 5); same windows otherwise. Lowering the vault cap or the daily cap still needs two thirds
  but executes as soon as it has passed (a risk-lowering change).
- Hard caps are checked at proposal and at execution.
- Changes needing the vault (cap, block, migration) are then signed by `T` relayers.
- A `migration` proposal is accepted only while Credits is `blocked` and the attested vault view
  shows `withdrawOnly` (the vault's `setMigration` reverts `NotWithdrawOnly` otherwise).
- Conflict resolution (a deposit id whose mint is in `mint-mismatch`): the proposal must carry the
  data attested by `T` relayers; it cannot introduce data no relayer approved.

### 8.8 Slashing by proof

`proveFalseSignature(id, kind, to, amount, creditsTo, fallback, sig, merklePath)`, callable in every
state (C1):

1. Compute the EIP-712 digest of `Claim` with the vault's domain; recover the signer
   (pure-Java secp256k1, low-`s`).
2. The signer must be a key in `signerHistory` whose relayer still holds any bond on Credits
   (M1).
3. The signature is false if:
   - `id ≥ nextWithdrawalId + 64` (a margin beyond any plausible reorganisation, M2); or
   - `id` is in the recent window and `hashStruct` differs from the stored hash, and the stored
     record is older than `proofDepth = max(100, 10 × creditsConfirmations)` blocks (F12). The
     contract cannot count blocks, so it applies this as time: `now − record.time ≥ proofDepth ×
     2,000 ms` (2,000 s at the initial value, conservative against the measured 1.26 s per block);
     `getState` exposes `proofDepth` so provers use the same rule; or
   - `id` is in a compacted bucket and `merklePath` proves a different leaf for `id`. Format:
     `merklePath` = hex of `trueLeaf(32) ‖ 10 siblings(32 each)`; buckets hold 1,024 leaves, leaf
     index `id mod 1024`, always full; the proof is false when `trueLeaf` verifies against the
     root and differs from `hashStruct(Claim)` of the signed data.
4. Then: status `Slashed`, out of the active set, a new signer set recorded; the 100,000 CS
   `bondCs` to the slash reserve (`proverShare`, 10 %, earmarked for the prover, see below). There
   is no bond on the vault (D18). The prover's wallet must not be the slashed relayer's.

**Slash reserve and appeal (decision D4).** Confiscated funds are never used at once, because a
slashed relayer may show it was not at fault (a stolen key, a Credits reorganisation deeper than
the signing depth):

1. For 30 days after the slash the slashed relayer may call `appeal(evidenceHash)`, publishing
   its evidence. The removal from the active set and from the vault signer set stays in force.
2. Any use of the reserve needs a governance vote passed by **two thirds of the active
   relayers** (not the simple majority of other parameters), with the usual 7-day delay. The
   proposal kinds are: return the bond to the slashed relayer's `csReturn` (appeal accepted; it may then
   apply again as a new relayer); reimburse users pro rata after a shortfall; pay the prover's
   share.
3. Without an appeal, the contract creates a "pay prover" proposal 30 days after the slash; the
   prover's 10 % is paid when it passes by the same two-thirds vote (N10). Until a vote passes,
   everything stays in the reserve.
4. **How the reserve is paid out (N4).** The executed proposal credits `csClaimable` of the
   payees in its list (≤ 100 per proposal, taken from a `reservePayees` attestation by `T`; more
   payees need several proposals). The reserve is CS only (D18).
5. **"Pro rata" for a reimbursement** means pro rata to the unpaid withdrawals at the time of
   the shortfall: withdrawals recorded on Credits and not claimed on the vault, which are bounded
   and cannot be inflated by moving csUSDC between wallets.
6. A `Slashed` record stays until 30 days after the slash and until no reserve proposal
   concerning it is open; it is then compacted into `signerHistory` (N10).

An honest relayer whose signed record was removed by a reorganisation deeper than
`creditsConfirmations` defends with the published file and block; such an event pauses the
bridge through the watchdogs. Other signed messages (`SignerSet`, `Cap`, `Pause`, `GasParams`)
are not provable this way in version 1.

### 8.9 Pause and unpause

Decision D2 (2026-11-06): a pause started by one relayer stops everything except small
withdrawals, so a false alarm never locks users out.

- Any relayer pauses Credits (`pause`) and Polygon (`Pause` signature with a deadline of at most 1
  hour, submitted by the relayer's gas wallet or by anyone). While paused, the methods of [§5.12](#512-methods-by-contract-state)
  apply. Small withdrawals continue: on Credits `burnForEvm` stays open for a net amount below
  `delayThreshold` (1,000 USDC); relayers sign those withdrawals only while their own watchdog
  passes (N9); on Polygon a claim is paid only under the exact paused rule of
  [§6.3](#63-methods) `claim`: `kind 0`, below `delayThreshold`, the normal 24-hour undelayed test
  and the rolling daily cap, otherwise it reverts without being queued or marked `claimed` (N2).
  Deposits, mints, larger burns and claims, queued claims and `kind 1` (migration) claims stop.
- The automatic `mint-mismatch` pause ([§5.7](#57-mint-approval-counting)) is a full pause on
  Credits: small burns stop too and relayers sign nothing.
- **Escalation (decision D9).** While a pause is open, a second relayer, distinct from the first,
  that also pauses turns it into a **full pause** on that chain: small burns and small claims stop
  too, and relayers sign nothing. Both pausers bear the pause limits (7 days, bond lock extended,
  `Inactive` if the pause is declared unfounded). Each contract records the pausers
  (`pausedBy`, `secondPauser`, `fullPause`); on Polygon the second `Pause` signature must come from a
  different signer than the first. Unpause clears both levels with the same `U` rule.
- **Expiry of the full pause (decision D16).** A full pause started by a second pauser lasts at
  most `fullPauseMax` = 72 hours (code constant) from the second pause, on each chain
  (`fullPauseUntil`, lazily checked by block time). Then it falls back to the single-level pause
  of D2, where small withdrawals continue, unless a third relayer, distinct from the first two,
  pauses again: that renews the full level for another 72 hours and counts as that relayer's one
  pause per 7 days. Each later renewal needs yet another distinct relayer within its own limit.
  So two pausers below `T` cannot lock users out for good (F4). The automatic `mint-mismatch`
  full pause does not expire; it ends only when the vote resolves the conflict.
- Cost of this choice: a pause does not stop a colluding threshold; it is paid small false claims
  at the normal rate (1,000 USDC per 24 h without a whitelist majority, the daily cap with one)
  until the unpause decision or the proofs act. Any member of such a coalition may also start the
  pause itself. The bounds are the daily cap and the vault cap. In exchange, an honest pause never locks users out: in a
  stand-off (honest pauser, coalition below `U`) every user can still withdraw in pieces below
  1,000 USDC.
- A relayer that paused cannot pause again for 7 days on either chain; its own bond lock is
  extended by the length of every pause it started (C1).
- Unpause needs `U = max(T, ceil(2N/3))` approvals on Credits and `unpauseThreshold()`
  signatures on Polygon (H3). If at least `U` declare the pause unfounded, the pauser becomes
  `Inactive` for 30 days and cannot pause for 30 days (H2).
- `leave`, `withdrawBond` and the CS `bond` command are refused while paused (C1).

### 8.10 Permanent block, migration and end of life

1. Governance passes `block`. Credits: `blocked = true` at once; no new offers, fills or relayers;
   mints are not yet restricted.
2. The relayers sign `Block`; the vault sets `withdrawOnly` and records `blockedDepositId`.
3. `T` relayers attest `blockedDepositId` ([§5.8](#58-attestations)); only then
   `blockDepositLimit = blockedDepositId` on Credits, so every deposit accepted by the vault
   before its block is minted (H6, I13).
4. `burnForEvm` stays open; asks and bids are refunded on cancel. The buyback stops at the
   block. The next `closeEpoch()` allocates the CS already bought and, once, the remaining
   `buybackFund` in csUSDC, with the same split, credited to the owners' and payees' balances, so
   that no stranded csUSDC keeps `totalSupply` above the 1 % end-of-life threshold.
5. End of life (H7): relayers stay bound for at least 12 months after the block, and bonds stay
   locked until the later of 12 months and the time `totalSupply + unpaid withdrawals` falls
   below 1 % of its value at the block, at most 24 months. After that, `withdrawBond` opens and
   the remaining holders are told to withdraw; the claim page and published records keep working
   while `T` relayers remain.
6. Optional migration, only after steps 1–3 (Credits `blocked`, the vault `withdrawOnly` as
   attested): governance registers new contracts; on Credits `migrate` opens 7 days after the
   proposal executes; the vault target is effective 7 days after `setMigration`
   (`migrationTime()`, always later); each user may call `migrate` instead of `burnForEvm`,
   naming a fallback Polygon address; the relayers sign `kind 1` claims, and relayers and the
   claim page submit them on Polygon only from `migrationTime()`, because before it the vault pays
   the fallback at once. A claim is paid to the new vault, or to the fallback if the new vault
   does not accept it or 30 days have passed since the vault first accepted the claim.

---

## 9. Failure cases

| Case | Behaviour |
|---|---|
| Fewer than `T` relayers online | Mints and claims wait; nothing is lost; resumes when they return |
| Fewer than 3 signers on the vault | The vault refuses new deposits (L5); claims continue |
| One relayer malicious | Cannot reach `T`; false claim signature → slashed by proof in any state; wrong mint approval → orphan mark, mint unaffected (H1) |
| One relayer pausing repeatedly | Once per 7 days; an unfounded pause makes it `Inactive` |
| Nobody submits a signed update to the vault | Every relayer's loop submits it after a random delay and is refunded from the gas pool; a relayer with no POL is visible in the digests; the claim page offers the urgent ones after 1 hour; if the pool is empty the update still applies, at the submitter's cost (D13) |
| Gas pool drained by spam submissions | Only state-changing first submissions are refunded, at most `maxRefundPerTx` each and `maxRefundPerHour` in total, at a capped gas price; signed updates cannot be made up without the threshold (D13) |
| A relayer server is compromised | The attacker gets the node wallet key, the Polygon signing key and the submitter account. **Can:** act as that relayer (approve, sign, attest, submit digests, vote, pause once), spend the little CS and POL on the server, get the relayer slashed; proofs and the threshold apply as for one malicious relayer. **Cannot** (D15): leave, change `csReturn`, rotate the signing key (all need the Polygon wallet's signature), or take the CS bond or the rewards (credited only to `csReturn`); there is no USDC bond (D18). A successful appeal after a slash returns the bond to `csReturn`. The operator rotates the key or leaves with the Polygon wallet |
| Threshold malicious | Paid false claims at the normal rate (1,000 USDC per 24 h without a whitelist majority, the daily cap with one) up to the vault cap; a single pause does not stop small claims (D2); a second distinct pauser makes a full pause that does (D9), which the coalition cannot lift where `T < U`; proofs slash the signers; [§3.3](#33-what-is-not-protected) |
| Relayer restart | Cursors and "submitted first" records; duplicates are ignored |
| Lost Polygon event (RPC gap) | Ids must be contiguous; a gap stops the loop until both sources agree |
| Duplicate event | Approval of an id already minted returns `done` |
| Invented deposit ids | Refused beyond `vaultView.nextDepositId + 256`; pending entries expire after 30 days |
| Polygon reorganisation | Only `finalized` blocks are read; finality ≈ 1–2 blocks |
| Polygon finality stalls | Relayers wait; no fallback to `latest` |
| Credits node out of sync or forked | Relayer signs only from blocks ≥ `creditsConfirmations` deep with a synced node not in an uncertain state |
| Credits reorganisation deeper than the signing depth | Watchdogs pause; proofs require the margin and age rules of [§8.8](#88-slashing-by-proof); residual risk in [§3.3](#33-what-is-not-protected) |
| Credits resync (contract re-execution) | All contract logic depends only on its state, arguments and block time; it never uses `getBalance` |
| Pause and resume | [§8.9](#89-pause-and-unpause); queued claims keep their unlock time and wait for unpause |
| Relayer exits | New signer set; the 100,000 CS bond to `csReturn` after the vault applied the set and 30 more days; no USDC bond (D18) |
| Bond slashed | Out of the set at once; the 100,000 CS to the slash reserve; 30-day appeal; any use of the reserve by a two-thirds vote ([§8.8](#88-slashing-by-proof)) |
| Slashed relayer appeals | Removal stays in force; a two-thirds vote may return the CS bond to `csReturn` |
| Two data hashes each reaching `T` for one deposit | Automatic pause `mint-mismatch`; resolution by vote with attested data |
| Price manipulation | Daily price band (D11): asks and bids within −5 %/+20 % of the previous day's VWAP of fills ≥ 100 csUSDC between different taker and maker wallets (D17); a crash at the opening or a step-by-step walk-down is not possible. Residual (F7): one wash fill of 100 csUSDC a day between two own wallets ratchets `refPrice` up to 20 % a day and keeps the anti-freeze decay from starting; honest asks below the floor are parked, so conversions and buyback slices buy from the manipulator's ask; the holding cost is at most about 100 csUSDC a day; user USDC is not affected. The bond is a fixed 100,000 CS (D18), so prices do not change it. A quiet market decays without a floor (F8). Both residual risks are accepted by decision D17 |
| Applicant never attested | Cannot be activated; `cancelApplication()` 7 days after applying; missing attestations lower the incumbents' participation (N5) |
| Community vote without one third of the relayers or one third of all voters saying yes | Application `Rejected` at the end of the 14 days; bond withdrawable after 7 days (D19) |
| Many community nodes run by one operator | They weigh more in the vote, but each voter needs 500,000 CS of one-year delegations from other wallets (D19); one holder can still back several voters with 500,000 CS each (residual, accepted); they cannot admit anyone without one third of the relayers ([§3.3](#33-what-is-not-protected) item 10) |
| A relayer stops being trusted or becomes a pruned node | Condition accepted false by more than half of the active relayers; `Inactive` after 30 days, bond kept (D18, finding 1) |
| `T` relayers attest honest relayers' conditions false, or omit them from reports | A negative value needs more than half of the active relayers; a wallet is trusted on a day if any report accepted at `T` contains it; condition and report divergences only lower rewards (finding 1) |
| No participation report accepted for many days (bug, lazy relayers) | The trusted condition is `unknown`, not false, unless at least 20 of the last 30 days have an accepted report; nobody is deactivated by a stalled channel (finding 2) |
| Voter registration spam | A registered wallet counts only once a `voters` attestation shows 500,000 CS of one-year delegations from other wallets (D19); ineligible voters (accepted false, or no positive eligibility for 90 days) are evicted when room is needed (finding 3) |
| Candidate's `nodeApi` is a proxy to someone else's full node | Passes the full-node check (accepted residual, [§3.3](#33-what-is-not-protected) item 11); an unreachable API counts as `unknown` (finding 7) |
| A pause during a community vote | Voting stays open and the 14-day clock stops while paused; `activate` waits for the unpause (finding 9) |
| Lost Polygon wallet key | The relayer cannot `leave` with a signature; after 180 days `Inactive` it may `leave` without it, the bond still goes to `csReturn` (finding 12) |
| Vault cap above the value of the bonds | Allowed by D20: the cap is set by two thirds of the relayers, at most ×2 per 7 days and ≤ 1,000,000 USDC; above `T × bond × conservative price` a colluding threshold could take more than it loses; the daily cap, the 24-hour delay, the pause and slashing limit and slow a theft ([§3.3](#33-what-is-not-protected) item 12) |
| Bootstrap taken over by strangers | Possible before the link (N6), but each stranger needs a trusted full node, 500,000 CS of delegations and the 100,000 CS bond (D18); the address is published only after the link with the founders' wallets; redeploy if needed |
| Vault never linked after `activateBootstrap` | Founders `leave()` and withdraw 7 days later; below 3 founders back to `Bootstrap` (N7) |
| Exchange addresses | Returns cannot carry a memo; UI warning; owners can change their return address |
| Return address is a contract | `deliverCs` fails; the CS stay claimable; the owner sets another address |
| Daily cap reached | Claims are queued in order, not reverted (M4); the oldest unlocked claim reserves its room, so later or direct claims cannot starve it (F10) |
| Polygon wallet key lost | The relayer can no longer leave or change `csReturn`, so its CS bond stays locked while it remains a relayer; refunds to that wallet are lost (F15) |
| Two pausers below `T` at `N = 4` or `5` | Full pause for at most 72 hours, then back to the single-level pause where small withdrawals continue (D16); renewing it needs a third distinct relayer |
| Executor timeout | Bounded state and work ([§5.11](#511-bounded-state-and-work)) |
| Contract CS balance short of liabilities | Cannot happen while I4 holds; emitted amounts are rounded down |

---

## 10. Invariants

1. `totalSupply(csUSDC) + Σ unpaid withdrawals ≤ userUsdc(vault)` (unpaid = recorded on Credits,
   not claimed on the vault, net amounts). Equality minus deposits in flight.
2. A deposit id is minted at most once; a minted id never changes data.
3. A withdrawal id is paid at most once; it is paid only with data equal to the Credits record
   (assuming fewer than `T` dishonest signers).
4. `CS balance of CsUsdcBridge ≥ csLiabilities` (asks escrow + bonds + claimables + slash reserve +
   dust).
5. `Σ balances + Σ bid escrow + buybackFund = totalSupply` (`epochFund` is part of `buybackFund`).
6. `USDC balance of vault ≥ userUsdc`; the vault holds no bond and no reserve in USDC (D18).
7. User USDC leaves the vault only through `claim`/`executeQueued`.
8. `T ≥ 2` on both chains; every governable parameter is within its hard cap.
9. Once `foundersFrozen`, the founder set only shrinks.
10. Every relayer's bond is exactly 100,000 CS, fixed in code (D18).
11. No method has an admin; no code can change after deploy. Linked external libraries are
    allowed when they are stateless, reached by `DELEGATECALL` only from the contract and linked at
    addresses fixed at deploy (the vault's `VaultSigLib`, `GasPoolLib`, `PauseLib`, `MigrationLib`,
    which contain no `selfdestruct` or `delegatecall`).
12. While `blocked`, no new deposit is accepted and every holder can still withdraw.
13. Every deposit id below the vault's `blockedDepositId` is mintable (H6).
14. A CS bond is never released while any key of its node wallet is in the vault's signer set
    (as attested in `vaultView`) or less than 30 days after the last one left (C2, F3).
15. `proveFalseSignature` is callable in every state, for every key of every relayer that holds a
    bond (C1, M1).
16. Every collection in the contract state has a bound in code; the serialised state stays below
    1 MB (C3).
17. `dailyCap ≤ cap / 5`; increases of `cap` and `dailyCap` take 7 days.
18. No relayer is activated after `Normal` without a passed community vote: yes votes from at
    least one third of the active relayers and one third of all eligible voters (D18, D19). The
    vault cap and the bond amount change only through a proposal passed by at least two thirds of
    the active relayers, and the vault never accepts `cap > MAX_CAP` (D20). (The former bond bound
    on the cap, N1, is removed by D20.)
19. Slash reserve funds (CS) leave only through an executed two-thirds proposal (D4, N4).
20. `address(this).balance ≥ gasPool`; POL leaves the vault only as refunds to registered
    submitters, each ≤ `maxRefundPerTx`, and never touches users' USDC (D13, F6, F14).
21. Every active relayer's node wallet, Polygon wallet and Polygon signing key are bound by `Bind`
    signatures verified on Credits (D14).
22. A relayer's CS bond and owner share of rewards are credited only to its `csReturn`; `csReturn`
    changes and `leave` happen only with a valid `evmWallet` signature and a fresh `bindNonce`
    (D15). A full pause started by a second pauser lasts at most 72 hours unless renewed by a
    further distinct relayer (D16).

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
| Minimum donors / max share of one donor | 2 / 70 % (carried over) | vote | ≥ 2 / ≤ 90 % |
| Trusted participation | at least one block as a real trusted signer in the last 30 days, from daily participation reports (D18); `unknown` while fewer than 20 of the last 30 days have an accepted report | code | — |
| Full-node check | 5 blocks, the same for every relayer, derived from the day and the chain, uniform in `[1, head − 1,000,000]`, hash and previous hash compared, daily; unreachable = `unknown` (D18, finding 7) | code | — |
| Negative attestation outcome | more than half of the active relayers (finding 1) | code | — |
| Voters | ≤ 1,024; eligible with ≥ 500,000 CS of active one-year delegations from other wallets, attested daily; eviction of ineligible voters when room is needed (finding 3, D19) | code | — |
| Lost-key exit | `leave` without the Polygon wallet's signature after 180 days `Inactive` (finding 12) | code | — |
| Relayer bond | 100,000 CS at deploy, CS only (D18); a rise applies to new applicants only; a fall returns the excess to existing relayers after 30 days (D21) | two-thirds vote (D20) | ≥ `MIN_BOND` = 50,000 CS (code) |
| Admission after activation | community vote: 14 days, clock stopped while paused; admitted as soon as yes ≥ ceil(N/3) of active relayers and yes ≥ ceil(E/3) of all eligible voters (registered before the application, relayers included); otherwise rejected at the end (D19); a passed application with stale conditions retries up to 90 days | code | — |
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
| Minimum deposit / withdrawal | 5 USDC / 5 csUSDC | two-thirds vote; the deposit minimum also reaches the vault by a signed `MinDeposit` (D22) | deposit: 1–1,000 USDC in code on both chains, and a proposal is refused unless `minDeposit > bridgeFee`; `minWithdrawal ≥ bridgeFee + 1` (L3) |
| `proofDepth` as time | `now − record.time ≥ proofDepth × 2,000 ms` | follows `creditsConfirmations` | — |
| Full-node check `minAge` | 1,000,000 blocks | code (a private test network uses 50) | — |
| `EVM_CHAIN_ID` | 137 (Polygon PoS mainnet); 80002 for Polygon Amoy; 31337 for Anvil test variants | compile-time constant | — |
| Bridge fee | 0.05 csUSDC per direction | vote | ≤ 1 csUSDC |
| Swap fee | 0.1 % (taker) | vote | ≤ 1 % |
| Gas fee on deposits (D13) | 0.01 POL, 0 while the pool ≥ target; a deposit may send between the current fee and `gasFee` (F5); rationale: a fifth of a typical update's gas, so 5,000 deposits fill the target | vote, then `GasParams` | ≤ 0.1 POL |
| Gas pool target | 50 POL; rationale: about 1,000 vault updates at a typical 0.05 POL each | vote | ≤ 500 POL |
| Refund caps | 0.5 POL per call (covers 1,000,000 gas at 500 gwei), 2.5 POL per hour (about five worst-case updates), gas price ≤ 500 gwei (Polygon PoS usually runs at tens to a few hundred gwei); only registered submitters; stipend 50,000 gas (F6) | vote | ≤ 5 POL, ≤ 25 POL, ≤ 5,000 gwei |
| Submit delay of relayers | random 0–120 s | relayer software | — |
| Price band down / up (D11) | 5 % / 20 % per UTC day around `refPrice` | vote | down 1–20 %, up 5–100 % |
| Band qualifying fill | 100 csUSDC, taker and maker wallets different (D17) | vote (amount) / code (wallet rule) | 10–10,000 |
| Band idle days before decay | 3 | vote | 1–30 |
| Conversion at mint | 2 %, min 1, max 20 csUSDC | vote | rate ≤ 10 %, max ≤ 100 csUSDC |
| Order limits | min 10 CS / 0.10 csUSDC; ≤ 20 per wallet; ≤ 2,000 total | code | — |
| Reward epoch / participation | 7 days / 80 % | code | — |
| Owner share of rewards | 20 % | vote | ≤ 50 % |
| Paid delegators per relayer | 100 | code | — |
| Digest period / divergence rule | 1 hour / 3 in 24 | code | — |
| Orphan rule | > 3 in 7 days → `Inactive` | code | — |
| Inactivity | < 50 % in 14 days | code | — |
| Conditions grace | 30 days | code | — |
| Bond lock after exit | 30 days after the vault removed the key, plus pauses started | code | — |
| Excess bond release after a decrease (D21) | 30 days after the change, plus pauses started | code | — |
| Pause limits | once per 7 days per relayer; deadline ≤ 1 h on `Pause` messages; withdrawals below `delayThreshold` continue under the undelayed test and the daily cap (D2); `mint-mismatch` is a full pause on Credits | code | — |
| `fullPauseMax` (D16) | 72 h from the second pause; renewable only by a further distinct relayer | code | — |
| Credits signing depth | 10 blocks (≈ 13 s at the measured 1.26 s per block; owner's decision 2026-11-06, to be confirmed over a longer period, §13.2) | vote | ≥ 10 |
| Proof depth (F12) | `max(100, 10 × creditsConfirmations)` blocks | code | — |
| Withdrawal records kept in full | 1,024 to 2,048 | code | — |
| Pending mint window / expiry | 256 ids above the attested deposit id / 30 days | code | — |
| Service after permanent block | 12 months, bonds until supply < 1 % or 24 months | code | — |
| Migration fallback | 30 days | code | — |
| Governance window / delay / execution | 14 days / 7 days / 21 days | code | — |
| Version grace after retirement | 14 days | code | — |
| Prover share | 10 % of slashed CS, paid by a two-thirds vote | code | — |
| Appeal window | 30 days after the slash | code | — |
| Slash reserve use | `yes ≥ ceil(2N/3)` of active relayers; CS only | code | — |
| Buyback slots | 1 hour; 168 slices per 7-day epoch; ≤ 25 fills per slot | code | — |

---

## 12. Test plan

### 12.1 Executor harness (no node)

`probes/executor/` today; later `tests/executor/`, run on both executors (community and
official 1518), every answer compared between the two (the comparison already runs in CI):

- token standard detection (`tokenStandard` 3/4 on community, 0 on 1518 is acceptable for v2;
  this contract uses v1);
- mint counting per data hash, out-of-order ids, orphans, `done`, `mint-mismatch`, bounded
  record (measured: 2,000 deposits × 13 relayers, state ≤ 15.8 KB, median 18 ms per approval);
- withdrawals, compaction into Merkle roots, proofs on recent and compacted ids, the reorg margin,
  high-`s` and tampered signatures (secp256k1 measured on both executors: [§13.1](#131-verified));
- order book: fills, rounding, fees, limits per call and per wallet;
- price band: orders refused outside it, `refPrice` from qualifying fills only, the opening at the
  conservative price, the anti-freeze decay, orders parked outside a new band, conversion and
  buyback inside the band;
- payable grammar and invalid user data;
- pause: a second distinct pauser makes a full pause, both pausers bear the limits and the
  unfounded penalty (D9); the full level falls back after 72 h, a third distinct pauser renews it,
  a pauser cannot renew its own (D16);
- relayer identity: `Bind` with `csReturn`, `setRelayerReturn` and `leave` refused without a
  valid Polygon-wallet signature or with a replayed `bindNonce`; bond and owner share credited only
  to `csReturn`; `setReturnAddress` refused for a relayer's node wallet (D15);
- price band: a fill between the same taker and maker wallet does not count for `refPrice` (D17);
- epochs and reward allocation, resumable;
- governance timing, hard caps, state matrix of [§5.12](#512-methods-by-contract-state) including
  the bootstrap states;
- bootstrap: mutual condition attestations with 3, 4 and 5 applicants, a Sybil majority of applicants,
  `activateBootstrap` only by an applicant, `cancelApplication`, the `AwaitingVault` exit, the
  link attestation;
- buyback slots: lazy execution at the first call of a slot, one slot per hour, 25-fill bound,
  epoch roll when `closeEpoch` is late, the stop at a permanent block;
- admission (D18): the 100,000 CS bond (above refused, below refused at `applyRelayer`);
  `conditions` and `participation` attestations at `T`, negative values only at a majority,
  `unknown` values, reports for any of the last 30 days in any order and in numbered chunks, the
  "20 of 30 days" rule (findings 1, 2, 4); `registerVoter` with eligibility from the `voters`
  attestation (500,000 CS of one-year delegations, D19), eviction when full, the voter limit, the
  `voted` bitmap (findings 3, 10); voters registered after the application not counted; the vote
  clock stopped while paused (findings 5c, 9); `leave` without the Polygon wallet signature after 180
  days `Inactive` (finding 12); `voteApplication` only by eligible voters or active relayers, never
  for their own node, once; admission at the moment both thirds are reached (relayers and all
  voters), not before; rejection at the end of the 14 days; no check against the vault cap (D20);
  `Inactive` after 30 days of a failing condition and back without a vote; divergence marks on
  condition attestations;
- two-thirds proposals for the vault cap, the daily cap and the bond amount; a new bond amount
  applied only to later applications; `setCap` refusing `cap > MAX_CAP` (D20);
- appeal, two-thirds reserve proposals with payee lists, the automatic "pay prover" proposal;
- **performance at the bounds**: maximum state (64 relayers, 2,000 orders, 2,048 withdrawal
  records, roots for 1,000,000 withdrawals, holders), serialise + execute + deserialise time per
  call on both executors; the design is frozen only if every call stays under 1 s.

### 12.2 Private Credits network

`ci/testnet` of the community node with `CONTRACTS=1` (the CI job `probes.yml` runs the network
probe today), mixed executors (`EXECUTOR_JAR_ALT`):

- the TO VERIFY items of [§13.2](#132-to-verify);
- deploy, mints, burns, swaps, payable commands, `deliverCs`, state identical on all nodes;
- a node restarting and resyncing through all of it (`RESTART_AT`), with re-execution on;
- the token API (`tokens_cache=true`) showing csUSDC balances.

### 12.3 Polygon Amoy

- vault deployment with test USDC; deposits, claims, queue in order, rolling caps, delay window,
  pause limits, block, migration with fallback, signer set updates (with node and Polygon wallets),
  founder removal, whitelist fallback;
- paused-mode claims: a small claim within the undelayed window is paid, a small claim beyond
  it reverts without being queued or marked, a large claim reverts; deposits refused with fewer
  than 3 signers;
- gas pool (D13): a deposit with the fee, with too much (reverts), with the pool at target (fee 0); refunds on each refunded call, none on a reverted or replayed call, caps per
  call and per hour, a failing refund transfer that leaves the update applied, plain POL
  rejected;
- binding (D14): `Bind` test vectors signed with eth-account and checked in Java (bad signer,
  wrong node wallet, wrong nonce, reused wallet); rotation with and without the wallet's
  signature; `setSubmitter` only by the `evmWalletOf` a node wallet in the set; after a rotation
  the CS bond stays locked while the new key is a signer (F3);
- gas pool (F5, F6): deposits with `msg.value` between the current fee and `gasFee`, at the
  target boundary and across a `setGasParams`; a front-runner's submission is not refunded; a
  contract receiver cannot burn more than the stipend; refunds only to registered submitters;
- queue (F10): direct small claims cannot starve the oldest unlocked queued claim;
- full pause by a second distinct signer (D9), its 72-hour expiry and renewal by a third distinct signer (D16);
- Foundry unit and invariant tests (I1 via a model of Credits, I6, I7, I14, I17, I20), fuzzing of
  signature sets, EIP-712 test vectors shared with the Java implementation.

### 12.4 Relayers, end to end

A harness running N relayer processes against the private Credits network and Polygon Amoy (or a
local Polygon fork), with faults:

| Scenario | Expected |
|---|---|
| `T − 1` relayers offline | Nothing minted or paid; resumes on return |
| One relayer approves wrong data | Orphan mark; the deposit is minted with the correct data |
| One relayer signs a false claim | Proof slashes it, also while paused; claim impossible without `T` |
| `T` relayers sign false claims | Paid at the normal rate (1,000 USDC per 24 h without a whitelist majority) up to the vault cap; a single pause stops larger claims but not small ones; a second honest pauser makes a full pause, which the coalition cannot lift where `T < U` (D9); proofs slash; bonds of the signers cannot be withdrawn while they remain on the vault |
| Pause by a coalition member | Small false claims continue at the normal rate, no faster |
| Bootstrap with a Sybil majority of applicants meeting the conditions | Strangers can activate; the project redeploys; nothing was deposited |
| A colluder pauses then leaves | `leave` and `withdrawBond` refused while paused; proofs still accepted |
| RPC source returns a gap or a forked log | Loop stops; no approval |
| Relayer killed between store and send | No double or different action |
| Digest divergence | Marks, then `Inactive`; keeps pause right |
| Unadmitted version | Approvals refused |
| Delegations fall below 500,000 CS, or the node stops being trusted or becomes pruned | `Inactive` after 30 days (D18) |
| Application after activation with low turnout | Rejected at the end of the 14 days if one third of the relayers or one third of all voters did not say yes; bond back after 7 days (D19) |
| Founders leave | Whitelist fallback after 30 days |
| Permanent block with deposits in flight | Every deposit below `blockedDepositId` minted |
| Migration target reverts | Claim paid to the fallback after 30 days |
| Repeated single-relayer pause | Refused within 7 days; unfounded pause → `Inactive` |
| Two pausers below `T` at `N = 5` | Full pause for 72 h, then single-level again (D16) |

### 12.5 CI

GitHub Actions in this repository (`.github/workflows/probes.yml`): executor probes on both jars
on every push; the private network probe on push and on demand; later the Polygon-fork end-to-end
tests nightly. Heavy jobs never run on the shared server.

---

## 13. Runtime facts and what is still to verify

### 13.1 Verified

| Fact | Evidence |
|---|---|
| Contract-to-contract calls fail on mainnet | Node: `Violations::SubsequentCall` for `@UsingContract`; executor 1518: `AccessControlException` on `invokeExternalContract` (analysis of 2026-10-30, harness) |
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

### 13.2 TO VERIFY

On the private Credits network unless noted (block time on live nodes, refused payments,
emitted amounts and failed-call reporting are verified in [§13.1](#131-verified)):

1. Block time from `getBlockchainTimeMills()` during re-execution by a node that syncs.
2. Amounts with many decimals through the `double` of `sendTransaction` (whole amounts verified).
3. Why `getBalance` inside a contract differs from `WalletBalanceGet` (not used by the design).
4. How the API reports failed `approveMint` and `burnForEvm` calls to relayers and users.
5. Credits reorganisation depths on mainnet over a longer period: the owner set `creditsConfirmations` = 10 from 100 block intervals and logs with no fork event (2026-11-06); a longer observation must confirm it, and `proofDepth` keeps a wider margin for proofs meanwhile (F12).
6. Performance at the bounds of [§5.11](#511-bounded-state-and-work) on both executors.
7. The token cache shows csUSDC balances after mints, burns, fills and internal moves.
8. Whether the node API can read delegations at a given block; if not, `conditions` reflect the
   state at read time (first hour of the UTC day), as specified (finding 8).
9. That `PoolInfoGet` answers by sequence on full and pruned nodes as the full-node check assumes
   (block hash, previous hash); whether the API can return the node's own public key, so that a
   mismatch with the node wallet fails the check (finding 7).
10. The history a community pruned node keeps (`prune_keep_blocks` and checkpoints; snapshot nodes
    about 2–3 days), to confirm that blocks older than `head − 1,000,000` are absent from any
    pruned node (finding 7).
11. **csUSDC holder count against the state bound (open, not decided).** Holder balances are one
    entry per holder with no bound in this spec, while the contract state must stay under 1 MB and
    1 s per call (I16): the whole state is deserialised and serialised on every call. The Credits
    contract plan (Task 19) measures the state size and call time with 20,000 holders on both
    executors; the result, and a rule if one is needed (for example a minimum balance or freeing
    zero balances), goes to the owner.
12. **Polygon specifics (D23).** The Polygon Amoy faucet and its requirements; at least two
    independent Polygon PoS RPC providers for relayers (`polygon-bor-rpc.publicnode.com` answered
    on 2026-12-09, `polygon-rpc.com` refused the probe); the gas actually used by each refunded vault
    update and deposit on Amoy, to confirm the POL gas-pool values of [§11](#11-parameters); USDC
    and POL withdrawal on Polygon from EU exchanges other than Kraken.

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
| D7 | Who deploys the contracts, and the initial founders | **Decided 2026-11-06.** One person deploys, with no privileges; the bridge activates only with at least 3 eligible founders, who attest each other ([§5.14](#514-bootstrap)). *Founder bond and conditions superseded by D18 (2026-12-08): 100,000 CS, no USDC; the D18 conditions.* | — | — |
| D8 | Minimum CS share in a new entrant's bond (N1) | **Decided 2026-11-06.** At least half of the required value in CS (`bondCs × entryPrice ≥ R / 2`), the rest CS or USDC on the vault (≥ 50); the activation check (I18) stays. *Superseded by D18 (2026-12-08): the bond is 100,000 CS; the I18 cap bound was later removed by D20.* | — | — |
| D9 | Escalation of a pause (N2) | **Decided 2026-11-06.** A second, distinct relayer pausing while a pause is open makes it a full pause on that chain (small burns and claims stop); both pausers bear the pause limits ([§8.9](#89-pause-and-unpause)) | — | — |
| D10 | Bootstrap protection (N6) | **Decided 2026-11-06: (a).** Operational defence only (publish the Credits address after the link, with the founders' node wallets; `activateBootstrap` callable only by an applicant). Owner's assessment: a takeover needs several strangers with 1M CS (500,000 CS since D18) of one-year delegations each and gains nothing, so it is not expected; if it happens, the project redeploys and no user funds are at risk | — | — |
| D11 | Price band (owner's proposal, 2026-11-06) | **Decided 2026-11-06.** Asks and bids within −5 % / +20 % of a daily reference price (previous day's VWAP of fills ≥ 100 csUSDC; the conservative price at the opening); anti-freeze decay after 3 idle days; all configurable by vote within hard caps ([§5.9](#59-order-matching)). Refines D1: free market inside the band | — | — |
| D12 | Return of a relayer's USDC bond (owner, 2026-11-06) | **Decided 2026-11-06.** The Polygon return address is fixed when the bond is first paid; after leaving, the bond is released with the relayers' signatures from 30 days, or by the relayer alone with `reclaimBond` from 60 days if no slash reached the vault. *Superseded by D18 (2026-12-08): there is no USDC bond; `depositBond`, `releaseBond`, `reclaimBond` and `slashBond` are removed.* | — | — |
| D13 | Gas for vault updates (owner, 2026-11-06) | **Decided 2026-11-06.** A small POL fee on deposits (0.01 POL, 0 while the pool holds 50 POL; originally 0.0001 BNB and 0.05 BNB on BSC, converted by D23) fills a gas pool in the vault that refunds whoever submits a signed update; relayers submit automatically after a random delay; no USDC→POL conversion in the vault (a DEX call would add attack surface, sandwich risk and a dependency) ([§6.3](#63-methods)) | — | — |
| D14 | Relayer wallets (owner, 2026-11-06) | **Decided 2026-11-06.** Two wallets per relayer: the node wallet on Credits (bond, delegations, Credits transactions, rewards) and a Polygon wallet (POL, USDC bond, refunds, bond return; *the USDC bond is removed by D18*); the software generates a Polygon signing key with no funds; the three are bound by `Bind` signatures the Credits contract verifies; no separate operator or owner wallet ([§4.1](#41-identities-of-a-relayer), [§7.8](#78-keys)) | — | — |
| D15 | Node wallet is a hot key (F1, third review) | **Decided 2026-11-06: (A).** A Credits `csReturn` address is part of `Bind`, signed by the cold Polygon wallet; the CS bond and the owner share of rewards are credited there; `setRelayerReturn` and `leave` need a Polygon-wallet signature with the next `bindNonce`; a successful appeal returns the bond to `csReturn` ([§4.1](#41-identities-of-a-relayer), [§3.2](#32-what-is-protected)) | — | — |
| D16 | Expiry of a full pause (F4, third review) | **Decided 2026-11-06: (A).** A full pause started by a second pauser lasts at most 72 hours, then falls back to the single-level pause of D2 unless a third distinct relayer renews it (counting as its one pause per 7 days); the `mint-mismatch` full pause is unchanged ([§8.9](#89-pause-and-unpause)) | — | — |
| D17 | Band ratchet and decay (F7, F8, third review) | **Decided 2026-11-06.** Only the wallet check: a fill counts for `refPrice` only if taker and maker wallets differ. The band stays −5 % / +20 % and the anti-freeze decay stays as in D11. Accepted residual risks: with several wallets the reference can still be pushed up 20 % a day and honest asks parked; after a long quiet period the decay can bring the reference close to zero ([§3.3](#33-what-is-not-protected) item 8, [§5.9](#59-order-matching)) | — | — |
| D18 | Relayer admission and bonds (owner, 2026-12-08) | **Decided 2026-12-08.** Every relayer, before and after activation, needs: a bond of exactly 100,000 CS on Credits (no USDC bond for anyone); at least 500,000 CS of incoming one-year delegations (`coeff` = `Anni`) from wallets other than the node wallet (2 donors, none above 70 %, carried over); to have been a real trusted signer in consensus rounds in the last 30 days; a full node. These are attested by relayers (delegations from the node API, participation from daily reports computed from the `realTrusted` mask as in the CCS design, full node by a random old-block check). Before activation anyone meeting them is a founder automatically. After activation the same conditions plus approval by the community nodes trusted in the last 30 days: majority of votes cast within 14 days, quorum one third of eligible voters; otherwise rejected, bond back after 7 days. *The vote rule is replaced by D19 and the fixed bond made changeable by D20 (2026-12-08).* The value-based bonds (1,000 USDC / 10 % of the vault / 5,000 USDC), the half-in-CS rule and all USDC bonds are dropped ([§5.10](#510-bond), [§8.5](#85-relayer-admission), [§5.14](#514-bootstrap)) | — | — |
| D19 | Voter set and approval rule of the community vote (owner, 2026-12-08; review 2026-12-08, finding 5) | **Decided 2026-12-08.** Replaces the D18 vote rule. Voters: registered community node wallets with at least 500,000 CS of active incoming one-year delegations (`coeff` = `Anni`) from other wallets, the same delegation rule as relayers, attested by the relayers (`voters` attestation); the "trusted in the last 30 days" requirement applies to relayers, not to voters. Active relayers vote too, because they were chosen already. An applicant meeting the relayer conditions is admitted as soon as it has yes votes from at least one third of the active relayers **and** yes votes from at least one third of all eligible voters (relayers included); no majority, quorum or early-pass rule. Not reached within 14 days (the clock stops while paused): rejected, bond back after 7 days. Only voters registered before the application count. The 500,000 CS delegation requirement is what makes voters costly to multiply; the residual risk is one holder backing several voters with 500,000 CS each ([§3.3](#33-what-is-not-protected) item 10, [§9](#9-failure-cases)) | — | — |
| D20 | Bond amount and vault capacity (owner, 2026-12-08; review 2026-12-08, finding 6) | **Decided 2026-12-08.** The bond is 100,000 CS at deploy; any active relayer may propose a new amount, which passes with at least two thirds of the active relayers and applies to later applications (existing relayers keep their bond; a decrease returns the excess after 30 days, D21; never below 50,000 CS). The vault cap is no longer bound to the bonds (the I18 bound and its automatic "lower cap" proposals are removed): it changes by a relayer proposal passed by at least two thirds of the active relayers, decreases at once, increases at most ×2 per 7 days, ≤ 20,000 USDC while the founders reach `T` alone, never above `MAX_CAP` = 1,000,000 USDC in code (confirmed by the owner 2026-12-08); `dailyCap ≤ cap / 5` stays. Above the value of the bonds the vault rests on trust in the relayers plus the daily cap, the 24-hour delay, the pause and slashing ([§3.3](#33-what-is-not-protected) item 12) | — | — |
| D21 | Lowering the bond (owner, 2026-12-08) | **Decided 2026-12-08.** When the bond amount is lowered, each relayer's excess over the new amount returns to its `csReturn` 30 days after the change, not while paused, void if slashed before; the bond can never go below 50,000 CS (`MIN_BOND`, code) ([§5.10](#510-bond)) | — | — |
| D22 | Minimum deposit changeable (owner, 2026-12-09) | **Decided 2026-12-09.** `minDeposit` (5 USDC at deploy) changes by a relayer proposal passed by at least two thirds of the active relayers; it applies on Credits at once and on the vault through a signed `MinDeposit(uint64 nonce,uint256 amount)` (nonce kind 7, refunded like other updates); bounds in code 1–1,000 USDC and greater than `bridgeFee` ([§6.2](#62-eip-712), [§6.3](#63-methods), [§11](#11-parameters)) | — | — |
| D23 | Chain and stablecoin (owner, 2026-12-09) | **Decided 2026-12-09.** The bridge moves from BSC + USDT to **Polygon PoS + native USDC** (`0x3c499c542cEF5E3811e1192ce70d8cC03d5c3359`, 6 decimals). Reason: in the EU, after MiCA, retail users can no longer easily obtain USDT (delisted on regulated exchanges) or BNB (Binance restricted its EU service), while USDC is MiCA-compliant and Kraken lists USDC and POL withdrawals on Polygon. Polygon `finalized` lags 1–3 s (Base, the other candidate, lags 19–25 min). Consequences: Credits token **csUSDC** "Credits Bridged USDC", 6 decimals, same units as USDC (no ×10¹⁰ scaling, no multiple-of-10¹⁰ rule); contracts `UsdcVault` (EIP-712 domain `CreditsUsdcVault`, version 1) and `CsUsdcBridge`; gas and the gas pool in POL with new values ([§11](#11-parameters)); `EVM_CHAIN_ID` 137 on mainnet, 80002 on Polygon Amoy, 31337 on Anvil; identifiers renamed `evmWallet`, `evmSigner`, `burnForEvm`, `evmAddress`, `evmTxHash`; new accepted risks: issuer freeze and Polygon validator set ([§3.3](#33-what-is-not-protected) items 13–14). Earlier decision rows have been rewritten in Polygon/USDC terms; BSC measurements and the BSC look-alike token note are kept as history | — | — |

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
- Both pages and the wallet warn about look-alike tokens on BSC, which are not part of the
  bridge: the "Credits"/`CS` token announced in March 2024 (`0xA0275960a6F107A97397D8aDdDa16c779bA491fE`,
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
  per MB; D24 sets a 2 MB budget, about 15,000 holders after the compact encodings). Contracts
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
| N3 buyback sweep and tick | §3.3 item 8, §5.1, §5.4 `buybackTick`, §7.6, §8.4 |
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
| csUSDC holder count against the 1 MB state bound | §13.2 item 11 (open) |

---

## 16. Worked scenarios

Two short stories that follow the money. They use the initial parameters: bridge fee 0.05 csUSDC
each way, conversion 2 % of a deposit (between 1 and 20 csUSDC), swap fee 0.1 % paid by the taker,
price band −5 % / +20 %, delay threshold 1,000 USDC, daily cap 2,000 USDC. Amounts are rounded;
the contract keeps 6 decimals for csUSDC and for CS. Transaction fees in CS and Polygon gas are left
out: every user pays their own.

### 16.1 Three relayers: the basic cycle

**Cast.** Relayers R1, R2, R3 (the three founders; `N = 3`, so `T = 2` and `U = 2`). The founders
reach `T` alone, so the founder cap rule applies: the vault cap is 10,000 USDC (≤ 20,000). Bob holds CS
and wants dollars. Alice and Carol hold USDC on Polygon and want CS. The founders set an initial
conservative price of 0.020 csUSDC per CS in the `link` attestation, so on day 1 the reference
price is 0.020 and orders
must lie between 0.019 and 0.024.

| Step | What happens | USDC (Polygon) | csUSDC (Credits) | CS (Credits) |
|---|---|---|---|---|
| 1 | Bob sends 50,000 CS to the contract with the note `ask 0.020` | — | — | Bob → contract escrow: 50,000 |
| 2 | Alice calls `deposit(100 USDC, her Credits wallet)` on the vault and adds the gas fee of 0.01 POL: deposit id 0 | Alice → vault: 100; Alice → gas pool: 0.01 POL | — | — |
| 3 | R1 and R2 read deposit 0 in a finalized block and send `approveMint`. R3 is offline. Two approvals = `T`: the contract mints | — | 100 minted: 0.05 fee → fund; 1.999 spent on Alice's conversion | — |
| 3a | The conversion buys from Bob's ask at 0.020 | — | ≈ 1.997 → Bob; ≈ 0.002 swap fee → fund; ≈ 97.95 → Alice | escrow → Alice (claimable): ≈ 99.85 |
| 4 | R3 comes back and approves deposit 0: answer `done`, nothing happens | — | — | — |
| 5 | Alice calls `claimCs()`: she now has CS to pay Credits fees | — | — | contract → Alice's wallet: ≈ 99.85 |
| 6 | Carol deposits 500 USDC (id 1) with the 0.01 POL gas fee; R2 and R3 approve | Carol → vault: 500; Carol → gas pool: 0.01 POL | 500 minted: 0.05 → fund, ≈ 9.99 → Bob, ≈ 0.01 → fund, ≈ 489.95 → Carol | escrow → Carol: ≈ 499.45 |
| 7 | Carol calls `buy` for 10,000 CS at up to 0.020 | — | Carol → Bob: 200; Carol → fund: 0.20 | escrow → Carol: 10,000 |
| 8 | Bob calls `burnForEvm(200, 0xBob)`: withdrawal id 0 | — | 0.05 → fund; 199.95 burned | — |
| 9 | Once the burn is 10 blocks deep (≈ 13 s), R1 and R3 sign `Claim(id 0, 0xBob, 199.95)` and publish the signatures | — | — | — |
| 10 | Bob opens the claim page, which collects 2 signatures, and sends `claim` on Polygon. 199.95 is below 1,000: paid at once | vault → Bob: 199.95 | — | — |
| 11 | R2 rotates its Polygon signing key. The three relayers sign the new signer list; R1's software sends it to the vault first from R1's registered submitter account, paying the gas, and the vault refunds it from the gas pool (≈ 0.0135 POL at 40 gwei, about 340,000 refunded gas as the vault's scenario test measures; on Polygon Amoy on 2026-12-09, at 60 gwei, a signed `pause` was refunded 0.014736 POL and an `unpause` 0.0092412 POL) | gas pool → R1's submitter account: ≈ 0.0135 POL | — | — |

**After step 11.**

| Who | USDC (Polygon) | csUSDC | CS |
|---|---|---|---|
| Vault (users' USDC) | 400.05 | — | — |
| Vault gas pool | ≈ 0.0065 POL | — | — |
| Alice | — | ≈ 97.95 | ≈ 99.85 |
| Carol | — | ≈ 289.75 | ≈ 10,499.45 |
| Bob | +199.95 | ≈ 11.99 | ask left: ≈ 39,400.70 in escrow |
| Fee fund | — | ≈ 0.36 | — |
| **csUSDC in circulation** | | **400.05** | |

The main invariant holds: 400.05 csUSDC in circulation = 400.05 USDC of users in the vault. The gas pool is POL kept apart; it only pays refunds for updates sent to the vault.

**Rewards at the end of the epoch.** In every hour slot the contract (`buybackTick`, called by the
relayers) spends 1/168 of the epoch's fund on the lowest asks, here Bob's. With a fund of 0.36
csUSDC it buys ≈ 18 CS over the week. `closeEpoch` gives ≈ 6 CS to each relayer that took part
in at least 80 % of the work: R1, R2 and R3 (R3 missed one deposit out of two, but its later
approval and its hourly digests count). Each share goes 20 % to the relayer's owner and 80 % to
its delegators in proportion to their delegation. With more traffic the same rule gives
proportionally more.

**What each actor needed.** Alice and Carol: POL for the Polygon gas of `deposit` and the 0.01 POL gas fee; no CS beforehand,
the conversion gave them some. Bob: CS for his ask and his burn, POL for the `claim`. Relayers: a
little CS for each approval (≈ 0.02 CS), nothing for signatures.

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

1. Erin deposits 1,500 USDC. R5 is offline. R7 sends `approveMint` with amount 1,600 (a bug or a
   lie).
2. R1, R2, R4 and R6 send the correct data: 4 identical approvals = `T`, so the contract mints
   1,500 csUSDC. Erin receives ≈ 1,479.95 csUSDC and the CS bought with 20 csUSDC (the
   conversion maximum).
3. R7's approval is an orphan: it does not block anything, it gives R7 a mark. More than three
   marks in 7 days make R7 inactive (no bond lost).

**B. A large withdrawal.**

1. Erin burns 1,200 csUSDC (≤ the 2,000 daily cap, so allowed as one withdrawal); net 1,199.95.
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
   `proveFalseSignature` on Credits. The Java contract recovers R7's key from the signature,
   finds no matching record, and slashes R7 at once: R7 leaves the active set and the signer set;
   its 100,000 CS bond goes to the slash reserve, 10 % earmarked for the prover.
3. R7 has 30 days to appeal. The reserve moves only by a two-thirds vote: `ceil(2 × 6 / 3) = 4`
   of the 6 remaining relayers. Now `N = 6`, `T = 4`, `U = 4`.

**D. A pause.**

1. R1's watchdog sees csUSDC in circulation above the USDC in the vault and pauses both chains.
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
   so a price nobody accepts cannot freeze the market.
