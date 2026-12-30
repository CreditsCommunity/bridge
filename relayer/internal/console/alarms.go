package console

import "strings"

// alarmTexts say what each alarm means and what to do, as the README's table (which TestEveryAlarmHasItsText reads).
var alarmTexts = func() map[string]string {
	out := map[string]string{}
	for text, names := range map[string]string{
		"An invariant or a record does not hold and a pause was offered. Read evidence/ and tell the other relayers.":                                                                                                                       "watchdog-failure",
		"A burn you signed is no longer in the chain. Check your node, then tell the other relayers.":                                                                                                                                       "signed-burn-removed",
		"You accepted a finding: it stands until it is taken back (page Pause).":                                                                                                                                                            "incident-accepted",
		"Critical: a pause is wanted and no finalized Polygon block is read, so the vault cannot be paused from here. Fix the Polygon RPC; ask another relayer to check the vault is paused.":                                               "pause-polygon-missing",
		"A queued claim of the vault could be paid and has waited more than an hour. Check the submitter's POL and the log of the step QueuePay; anyone can pay it from the claim page.":                                                    "queue-waiting",
		"A withdrawal you signed could be claimed for its user and has waited more than an hour. Check the submitter's POL and the log of the step ClaimPay; the user can claim it with the claim page.":                                    "claim-waiting",
		"A vault action or a signed update has waited more than an hour. Check the members that have not signed and the submitter's POL.":                                                                                                   "vault-update-stale",
		"Something cannot be read. Check your node and the Polygon RPCs.":                                                                                                                                                                   "watchdog-blind watchdog-unreadable source-unreadable",
		"A loop did not end in time, or crashed. Read the log; report a crash. Restart if it does not clear.":                                                                                                                               "step-hung step-panic",
		"The history of Rewards has not been read to its end for more than an hour: no payout is derived from it. The node answers slowly or not at all; the log of the steps Close and Payout says more.":                                  "rewards-history-behind",
		"This relayer runs with a key that a contract's copy of the signer set does not hold yet: what it signs does not count there. Wait for the set that carries the new key, or restart with the former key file until it has arrived.": "signer-key-not-held",
		"A loop was ended by its time limit three runs in a row; the log names it. The node answers too slowly for it, or it has too much to read. Check the node; report it if it stays.":                                                  "step-cut",
		"Fewer than two Polygon RPCs give debug_traceTransaction. Add an RPC that traces.":                                                                                                                                                  "traces-unavailable",
		"Two RPCs trace one transaction differently; neither is believed. Check them.":                                                                                                                                                      "trace-disagree",
		"A trace is too large to read; the log names the transaction.":                                                                                                                                                                      "trace-too-large",
		"A trace does not come in the time of a reading; the log names the transaction.":                                                                                                                                                    "trace-timeout",
		"Expected after a restore or a new machine; it stays. Check that publish.public_url answers from the server.":                                                                                                                       "store-lost",
		"Nothing is signed yet: Registry's posts are not read. Check the Credits node.":                                                                                                                                                     "restart-unchecked",
		"Your own claim index was not read in the minute after the start: nothing new is signed until publish.public_url answers.":                                                                                                          "own-index-unread",
		"The claim index lists a withdrawal whose file is gone; it is not signed. Restore claims/<id>.json.":                                                                                                                                "claim-file-missing",
		"The watchdog has an open suspicion: no withdrawal is signed until it is settled. Read the log.":                                                                                                                                    "withdrawals-held",
		"relayer.own_url_unreachable is on. Remove it if the server can reach its public URL.":                                                                                                                                              "own-url-unchecked",
		"The running build is not one Registry admits: Attest, Tally and Registry refuse what it sends. Update the build.":                                                                                                                  "version-unadmitted",
		"Expected before apply. Otherwise check the node wallet and contracts.registry.":                                                                                                                                                    "watch-only",
		"Add CS or POL.": "cs-low pol-low pause-submitter-funds",
		"The Polygon RPCs are unreachable or disagree. Check them.": "pause-state-old evm-disagree",
		"A Polygon RPC no longer has the vault at the start of an hour the relayer did not keep. The next hours are not affected; only providers with older states give that one.":                        "vault-hour-unread",
		"Critical: a finalized Polygon block changed since the vault was read in it. Check the Polygon RPCs.":                                                                                             "vault-hour-changed",
		"Two different facts for one key, or something of yours elsewhere differs: that subject is not signed. Check that only one relayer uses these keys, that the store is the newest, and your node.": "cert-conflict",
		"A deposit and Mint do not agree, or cannot be followed. Compare the deposit on Polygon with Mint; tell the other relayers.": "mint-mismatch mint-differs " +
			"mint-list-full mint-unreported mint-unverified mint-history-incomplete deposit-gap deposit-invalid order-differs order-missing",
		"Your bond is cleared and still in Bonds, where a majority can still slash it: withdraw at once (page Membership).": "bond-withdrawable",
		"Something is not delivered. Check the node wallet's CS, that all contracts are configured, and the channel.": "channel-lag " +
			"channel-mismatch copy-lag relay-lag relay-refused decision-undelivered decision-expired epoch-expired unconfigured-target",
		"In Bootstrap the founders are not all applied and qualified, or a stranger is, or the list is empty.": "bootstrap-waiting",
		"A record does not agree with what the relayer derives, or a duty is close to its limit. The log names the record; tell the other relayers.": "burn-record-differs " +
			"applied-differs debit-record-differs exchange-record-differs stored-hash status-differs set-differs set-lost set-unbound-key " +
			"set-waived-key set-grace-key unbound-keys genesis-differs genesis-refused conditions-day-differs " +
			"participation-differs payout-differs payees-differ framed-member vault-view-differs band-params-unknown " +
			"band-ratchet flag-not-rederived flag-off-unrelayed vote-outcome-not-rederived vault-action-unusable " +
			"vault-action-held bind-invalid bond-bar bonds-wallets applications-full delegation-expiring " +
			"decision-contradiction shortfalls shortfall-past slashed-member-in-set slash-withheld " +
			"uphold-without-record withdrawal-gone",
		"The archive cannot rebuild or confirm records, or the day's paid reads are spent. Check the node's history, the executor and replay.classes.": "archive-gap " +
			"replay-late replay-failed replay-malformed-row replay-executor-listener replay-unconfined rebuild-mismatch " +
			"archive-peer-refused timed-reads",
		"Registry holds a genesis and its file is neither here nor at a member: no band and nothing of the rewards is signed. Copy a member's certs/Genesis file into publish.dir.":                                                                                                                                                                                                                       "genesis-missing",
		"The cycle is slow and the node's head, read again, is not usable (not read, or not in sync): withdrawals and credits are not signed meanwhile. Check the Credits node.":                                                                                                                                                                                                                          "head-stale",
		"For ten minutes no submit step has read the queue of certificates to its end; each is still reached in turn. Check the node's speed and the load.":                                                                                                                                                                                                                                               "submit-behind",
		"The payees of a member for this epoch are not read (they can be read only in its first day), or are read and not signed because this relayer may not sign now. Check the node and the watchdog; without the lists the delegators get nothing for the epoch.":                                                                                                                                     "payees-unsigned",
		"A list of parked balances does not give the root Token holds, for longer than the history takes to show why: it is not served. Check that your node is in sync and read the log of the step Parked and the archive's alarms; if it stays, tell the other relayers.":                                                                                                                              "parked-list-differs",
		"Token has made three quarters of the buckets it can for parked balances; once they are all made nothing more is parked and the ledger grows again. Give your node's executor more heap and tell the other relayers.":                                                                                                                                                                             "parked-table",
		"A Payout part on its way was never seen by this relayer, so the payouts Exchange applied are not compared. Nothing is paused and signing goes on. It stays until the part is delivered; after four epochs what is missing is set aside and it stays until accepted.":                                                                                                                             "payouts-unverified",
		"Some applied mint orders or credits can no longer be compared one by one with their source (more than 256 applied between two runs, or a source record kept nowhere). The channel sums still count them, but a false pair made to keep a sum is not seen there. It is also raised while a signer-set copy is older than the sets and hashes Registry keeps. Nothing is paused; it is said once.": "applied-unverified",
		"A request of this console crashed. Read the log and report it.": "console-panic",
		"The web console does not serve. Read the log.":                  "console-down",
	} {
		for _, name := range strings.Fields(names) {
			out[name] = text
		}
	}
	return out
}()

// AlarmText is what the alarm of name means, "" for one the console has no text of. A name may carry what it is
// about after a colon.
func AlarmText(name string) string {
	base, _, _ := strings.Cut(name, ":")
	return alarmTexts[base]
}
