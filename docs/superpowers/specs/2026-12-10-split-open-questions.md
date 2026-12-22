# Spec revision 9: questions for the owner

Date: 2026-12-10. Context: decision D25 (split the Credits contract) and
[`docs/spec.md`](../../spec.md) revision 9. The spec text follows the recommended default of each
question; a different answer changes the sections named.

The partition changed after the split study. A shrinker measured on the single contract saves only
4–10 % (ProGuard 7.7.0, 2026-12-10), so the study's Token (about 99 KB of byte code with
`javac -g:none`) would stay at about 89–95 KB, too close to the 101 KB limit. Revision 9 therefore uses
**seven** contracts of at most about 70 KB each without a shrinker: Token, Custody, Exchange, Registry,
Attest, Tally, Gov (spec §5.1, §5.15).

| # | Question | Recommended default | Why |
|---|---|---|---|
| Q1 | Exchange with bids is about 77 KB, above the 70 KB target. Keep bids (`placeBid`, `sell` into bids) in version 1? Options: (a) no bids in version 1, a separate bids contract later; (b) bids in a second exchange contract now, with the daily band shared by certificate; (c) accept about 77 KB for Exchange; (d) ask the official team for special order 26 instead of shrinking scope. | (a) | Conversions, the buyback and users' buys need only asks; a bids contract can be added later without changing the other contracts, while (b) adds a cross-contract band and (c) leaves little room for fixes. |
| Q2 | Trustless slashing needs records, proofs and bonds in one contract: about **54 KB** of the about 70 KB budget, so Custody comes out at about 66–72 KB. Options: (A) Custody as specified, records created from certified burns of Token; (B) as (A), with the end-of-life bond rules moved to Gov decisions (−4 KB); (C) bonds in their own contract and slashes carried by certificate (−9 KB; slashing no longer trustless); (D) records certified to a proof contract (−12 KB; the coalition can withhold the records). | (A) | A false claim stays slashable at once with no certificate; the only new path for a colluding `T` (certifying a burn that never happened) has the same power and bound as the invented mint it can already make. (B) makes the final bond release a majority decision, (C) and (D) let the coalition block its own slashing. |
| Q3 | The 7-day wait before a risk-raising change applies: keep it in Gov and add the targets' own 7 days (14 days in all), or move it into the targets only? | Move it into the targets (Gov executes from `max(passedAt, votingEnd)`) | Users keep the same 7-day window, now also against a coalition that bypasses Gov with a forged decision; governance is not slowed by a second wait. |
| Q4 | `MAX_HOLDERS` was lowered to 14,000 to fit one 2 MB contract. Token now holds the ledger with little else. Raise the cap? | Raise it, after the per-contract state test, to what keeps Token at or below 1.2 MB (expected about 20,000; spec §5.11 targets 1.0 MB at 14,000) | The reason for 14,000 (the book and rewards in the same state) is gone; each 1,000 extra holders cost 40 KB of state and about 0.8 ms per call (D24: ≈ 20 ms per MB). |
| Q5 | Use a class shrinker (ProGuard 7.7.0, pinned by checksum) in the deploy build? | No in version 1; measure it in CI as information only | It saves only 4–10 %; leaving it out keeps the reproducible build (JDK plus one assembly script) simple for anyone who verifies a deploy. |
| Q6 | Pauses only in Token and Custody (plus the vault): Exchange, Registry, Attest, Tally and Gov have none, to save byte code. Accept? | Yes | Exchange reaches csUSDC only through Token, whose pause stops it, and the other four hold no value; a decision that reaches a paused target waits unless it lowers risk. |
| Q7 | Before the genesis, a stranger could send its own genesis certificate to an unlinked contract other than Custody (which demands the bonds). Accept the operational defence of D10 (publish the addresses only after all seven agree; redeploy all seven if not)? | Yes | Nothing of value exists before publication, the founders send the genesis within minutes of the deploys, and an in-contract defence would need deploy-time privileges the design forbids. |
| Q8 | Relays on Credits (about 0.02 CS each) are paid by the relayer that submits them, with no refund: per deposit about two (mint, conversion credit, plus its debits), per withdrawal one (`Burn`), per hour one buyback slice, per signer-set change six. Accept? | Yes | The cost is small against the rewards, the first relayer to submit pays and the others see `done`; a CS refund pool on Credits would add a contract-held fund and more code. |

## Owner decisions (2026-12-11)

All eight defaults accepted: Q1 asks only in version 1 (bids later in their own contract); Q2 layout (A), slashing core in Custody (**changed to (B) on 2026-12-11, spec revision 9.5: size**, see below); Q3 the 7-day delay applies in the target contracts; Q4 `MAX_HOLDERS` raised to about 20,000 with Token state ≤ 1.2 MB; Q5 no shrinker in the version 1 deploy build (CI measurement only); Q6 pause only in Token and Custody (plus the vault); Q7 operational defence against an early `Genesis`; Q8 relays on Credits paid by the submitting relayer, no refund.

**Q7 superseded (2026-12-11, spec revision 9.1, review finding H6):** Token, Exchange, Attest, Tally and Gov are now deployed after `activateBootstrap` with `SET0_HASH` compiled in and accept no other genesis. This defence needs no privilege and is strictly safer than the operational one, which a watcher could defeat for a few cents during the hours before the genesis.

## Added with spec revision 9.2 (2026-12-11)

| # | Question | Recommended default | Why |
|---|---|---|---|
| Q9 | After a false Exchange credit, the makers' debits become shortfalls in Token that no real csUSDC should cover, and a full table (256) stops the debit channel. Add a `Decision` kind `voidShortfall` that drops named shortfall ids? It would pass by two thirds of the members, apply in Token 7 days after arrival, and could only remove entries of Token's shortfall table: no csUSDC moves, and no balance, burn request, withdrawal record or credit is touched. | Yes, with exactly those limits | It confirms a loss the false credit already caused to the makers who sold into it, bounded by the credit caps, and lets the channel resume. Token stays paused meanwhile (I23 broken), so no new user money fills the hole. Without it the debit channel can stop for good after one false credit (re-review N3, spec §3.3 item 28). |

Q9 (owner, 2026-12-11): accepted — `voidShortfall` at two thirds, applied in Token 7 days after arrival, only named entries of the shortfall table.

**Q9 premise corrected in spec revision 9.3 (2026-12-11, re-review finding P3).** As first written, a shortfall could hold a real user's rest or proceeds (Token paid debits in arrival order, so phantom debits from a false credit could consume other users' in-flight csUSDC), and dropping shortfalls would have chosen which users bear the loss. Since 9.3 every debit names its credit and Token pays it only up to that credit's residual, so a false credit's debits are void and create no shortfall. A shortfall can now arise only from a bug, and `voidShortfall` is a bug-only remedy that moves no csUSDC and touches no balance, burn request, withdrawal record or credit. It extinguishes only what `EXCHANGE` could not pay because of that bug, after the bug and the amounts are published. The owner's acceptance (two thirds, 7 days, Token only) stands on this corrected premise.

## Changed with spec revision 9.5 (2026-12-11)

**Q2 changed from (A) to (B) on 2026-12-11.** Reason: size (the Task 6b spike measured Custody at about 107 KB of live byte code, above the new 90,000 B target; (B) saves about 4 KB). The end-of-life rules themselves are unchanged; Gov now decides each end-of-life bond release by a `Decision` of kind `bondRelease` (majority, applied in Custody 7 days after arrival), and Custody still refuses any release that breaks a condition it can check itself (spec §5.6.5, §3.3 item 31).

Also on 2026-12-11, not a change of these answers: the byte-code target is 90,000 B per contract and the deploy gate 100,352 B (98 KiB, `to_byte_stream`); Q5 is unchanged (no shrinker in version 1); Q1 is unchanged.
