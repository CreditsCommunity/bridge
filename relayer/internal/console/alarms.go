package console

import "strings"

// alarmTexts say what each alarm means and what to do, as the README's table (which TestEveryAlarmHasItsText reads).
var alarmTexts = func() map[string]string {
	out := map[string]string{}
	for text, names := range map[string]string{
		"An invariant or a record does not hold and a pause was offered. Read evidence/ and tell the other relayers.":                                                                         "watchdog-failure",
		"A burn you signed is no longer in the chain. Check your node, then tell the other relayers.":                                                                                         "signed-burn-removed",
		"You accepted a finding: it stands until it is taken back (page Pause).":                                                                                                              "incident-accepted",
		"Critical: a pause is wanted and no finalized Polygon block is read, so the vault cannot be paused from here. Fix the Polygon RPC; ask another relayer to check the vault is paused.": "pause-polygon-missing",
		"A vault action or a signed update has waited more than an hour. Check the members that have not signed and the submitter's POL.":                                                     "vault-update-stale",
		"Something cannot be read. Check your node and the Polygon RPCs.":                                                                                                                     "watchdog-blind watchdog-unreadable source-unreadable",
		"A loop did not end in time, or crashed. Read the log; report a crash. Restart if it does not clear.":                                                                                 "step-hung step-panic",
		"Fewer than two Polygon RPCs give debug_traceTransaction. Add an RPC that traces.":                                                                                                    "traces-unavailable",
		"Two RPCs trace one transaction differently; neither is believed. Check them.":                                                                                                        "trace-disagree",
		"A trace is too large to read; the log names the transaction.":                                                                                                                        "trace-too-large",
		"A trace does not come in the time of a reading; the log names the transaction.":                                                                                                      "trace-timeout",
		"Expected after a restore or a new machine; it stays. Check that publish.public_url answers from the server.":                                                                         "store-lost",
		"Nothing is signed yet: Registry's posts are not read. Check the Credits node.":                                                                                                       "restart-unchecked",
		"Your own claim index was not read in the minute after the start: nothing new is signed until publish.public_url answers.":                                                            "own-index-unread",
		"The claim index lists a withdrawal whose file is gone; it is not signed. Restore claims/<id>.json.":                                                                                  "claim-file-missing",
		"The watchdog has an open suspicion: no withdrawal is signed until it is settled. Read the log.":                                                                                      "withdrawals-held",
		"relayer.own_url_unreachable is on. Remove it if the server can reach its public URL.":                                                                                                "own-url-unchecked",
		"The running build is not one Registry admits: Attest, Tally and Registry refuse what it sends. Update the build.":                                                                    "version-unadmitted",
		"Expected before apply. Otherwise check the node wallet and contracts.registry.":                                                                                                      "watch-only",
		"Add CS or POL.": "cs-low pol-low pause-submitter-funds",
		"The Polygon RPCs are unreachable or disagree. Check them.": "pause-state-old evm-disagree",
		"Two different facts for one key, or something of yours elsewhere differs: that subject is not signed. Check that only one relayer uses these keys, that the store is the newest, and your node.": "cert-conflict",
		"A deposit and Mint do not agree, or cannot be followed. Compare the deposit on Polygon with Mint; tell the other relayers.": "mint-mismatch mint-differs " +
			"mint-list-full mint-unreported mint-unverified mint-history-incomplete deposit-gap deposit-invalid order-differs order-missing",
		"Your bond is cleared and still in Bonds, where a majority can still slash it: withdraw at once (page Membership).": "bond-withdrawable",
		"Something is not delivered. Check the node wallet's CS, that all contracts are configured, and the channel.": "channel-lag " +
			"channel-mismatch copy-lag relay-lag relay-refused decision-undelivered decision-expired epoch-expired unconfigured-target",
		"In Bootstrap the founders are not all applied and qualified, or a stranger is, or the list is empty.": "bootstrap-waiting",
		"A record does not agree with what the relayer derives, or a duty is close to its limit. The log names the record; tell the other relayers.": "burn-record-differs " +
			"debit-record-differs exchange-record-differs stored-hash status-differs set-differs set-lost set-unbound-key " +
			"set-waived-key set-grace-key unbound-keys genesis-differs genesis-refused conditions-day-differs " +
			"participation-differs payout-differs payees-differ framed-member vault-view-differs band-params-unknown " +
			"band-ratchet flag-not-rederived flag-off-unrelayed vote-outcome-not-rederived vault-action-unusable " +
			"vault-action-held bind-invalid bond-bar bonds-wallets applications-full delegation-expiring " +
			"decision-contradiction shortfalls shortfall-past slashed-member-in-set slash-withheld " +
			"uphold-without-record withdrawal-gone",
		"The archive cannot rebuild or confirm records, or the day's paid reads are spent. Check the node's history, the executor and replay.classes.": "archive-gap " +
			"replay-late replay-malformed-row replay-executor-listener replay-unconfined rebuild-mismatch " +
			"archive-peer-refused timed-reads",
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
