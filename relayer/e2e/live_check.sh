#!/usr/bin/env bash
# The relayer.yml job e2e-network-live's use of a network live.sh has started: the commands, the two files against what
# the node says, the balances, the memory and CPU while idle and during a deposit, and stop. LIVE_DIR and
# CREDITS_NODE as for live.sh.
set -euo pipefail

live=$(cd "$(dirname "$0")" && pwd)/live.sh
dir=${LIVE_DIR:?}
summary=${GITHUB_STEP_SUMMARY:-/dev/stdout}

# expect FILE PYTHON-CONDITION on the JSON a command printed, as got
expect() {
  python3 -I -c 'import json, sys; got = json.load(open(sys.argv[1])); assert eval(sys.argv[2]), got' "$1" "$2"
}

(cd / && "$live" status) | tee "$dir/status.json" # found from any folder
expect "$dir/status.json" 'got["openAsks"] == 0 and not got["vaultPaused"] and got["registryState"] == "Normal"'
python3 -P - "$dir" "${CREDITS_NODE:?}" <<'PY'
import json, os, sys
import thriftpy2
from thriftpy2.protocol import TBinaryProtocolFactory
from thriftpy2.rpc import make_client
from thriftpy2.transport import TBufferedTransportFactory
d, node = sys.argv[1:]
live = json.load(open(os.path.join(d, "live.json")))
wallet = json.load(open(os.path.join(d, "wallet-testnet.json")))
idl = os.path.join(node, "third-party", "thrift-interface-definitions")
diag = thriftpy2.load(os.path.join(idl, "apidiag.thrift"), module_name="apidiag_thrift", include_dirs=[idl])
uuids = set()
assert len(live["nodes"]) == 5, live["nodes"]
for n in live["nodes"]:
    host, port = n["diag"].split(":")
    c = make_client(diag.API_DIAG, host=host, port=int(port), proto_factory=TBinaryProtocolFactory(),
                    trans_factory=TBufferedTransportFactory(), timeout=30_000)
    info = c.GetNodeInfo(diag.NodeInfoRequest(session=False, state=False, grayListContent=False,
                                              blackListContent=False)).info
    c.close()
    uuids.add(str(info.networkUuid % (1 << 64)))
assert uuids == {live["network_uuid"]} == set(wallet), (uuids, live["network_uuid"], list(wallet))
e = wallet[live["network_uuid"]]
assert sorted(e) == ["claim_page", "exchange", "token", "usdc", "vault"] and all(e.values()), e
assert e["vault"] == e["vault"].lower() and e["usdc"] == e["usdc"].lower(), e
assert len(live["contracts"]) == 10 and e["token"] == live["contracts"]["token"], live["contracts"]
assert "private" not in json.dumps([live, wallet]).lower()
print("files agree with the nodes' uuid", live["network_uuid"])
PY

# the deposit page is served, with its script, and configured for this bridge
python3 -I - "$dir" <<'PY'
import json, os, re, sys, urllib.request
live = json.load(open(os.path.join(sys.argv[1], "live.json")))
status = json.load(open(os.path.join(sys.argv[1], "status.json")))
url = live["depositPage"]
assert url == live["claim_page"] + "deposit.html" == status["depositPage"], url
get = lambda u: urllib.request.urlopen(u, timeout=30).read().decode()
page = get(url)
metas = dict(re.findall(r'<meta name="(bridge-[a-z-]+)" content="([^"]*)">', page))
names = ["registry", "bonds", "token", "mint", "custody", "exchange", "attest", "tally", "gov", "rewards"]
assert metas["bridge-chain-id"] == str(live["chain_id"]), metas
assert metas["bridge-vault"].lower() == live["vault"], metas
assert metas["bridge-registry"] == live["contracts"]["registry"], metas
assert metas["bridge-contracts"].split(" ") == [live["contracts"][n] for n in names], metas
assert "sendDeposit" in get(live["claim_page"] + "deposit.js")
get(live["claim_page"] + "vendor/ethers-6.13.4.umd.min.js")
print("the deposit page is served and configured", url)
PY

figures() { # NAME FROM TO
  { echo "### $1"; echo '```'; "$dir/build/bin/relayer-e2e" live -dir "$dir" figures "$2" "$3"; echo '```'; } |
    tee -a "$summary"
}

idle=$(date +%s)
sleep 60
figures "idle (60 s)" "$idle" "$(date +%s)"

# three wallets of the job: any 32 bytes are an address that can receive
keys=$(python3 -c 'import base58, hashlib
for name in ("funded", "depositor", "small"):
    print(base58.b58encode(hashlib.sha256(("live-check " + name).encode()).digest()).decode())')
funded=$(sed -n 1p <<<"$keys")
depositor=$(sed -n 2p <<<"$keys")
small=$(sed -n 3p <<<"$keys")

"$live" fund "$funded" | tee "$dir/fund.json"
# 3 csUSDC at the genesis' 0.02 is 150 CS, and 10 CS
expect "$dir/fund.json" 'float(got["cs"]) == 160'
"$live" fund "$funded" 5 | tee "$dir/fund.json"
expect "$dir/fund.json" 'float(got["cs"]) == 165'

from=$(date +%s)
"$live" deposit "$depositor" 100 | tee "$dir/deposit.json"
figures "during a deposit" "$from" "$(date +%s)"
# 100 less the bridge's fee 0.5 and the swap fee 0.00199 of the conversion's 1.99; the empty book gives 1.98801 back
expect "$dir/deposit.json" 'got["credited_csusdc"] == "99.498010" and got["csusdc"] == "99.498010"'
expect "$dir/deposit.json" 'got["conversion_spent_csusdc"] == "0.000000" and got["conversion_returned_csusdc"] == "1.988010" and float(got["cs_to_collect"]) == 0'
"$live" deposit "$small" 20 | tee "$dir/deposit.json"
# 20 less the fee 0.1 and the swap fee 0.001 of the smallest conversion, 1
expect "$dir/deposit.json" 'got["csusdc"] == "19.899000" and got["conversion_returned_csusdc"] == "0.999000"'

withdrawal=$(python3 -I -c 'import json, sys; print(json.load(open(sys.argv[1]))["test_withdrawal"]["id"])' "$dir/live.json")
# The relayers may have claimed it already; a claim after it must find it paid once.
# 40 csUSDC burned, less the bridge's 0.5 %, to an address nobody has the key of
for _ in 1 2; do
  "$live" claim "$withdrawal" | tee "$dir/claim.json"
  expect "$dir/claim.json" 'float(got["usdc"]) == 39.8 and got["receiver"] == "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed"'
done

"$live" orders
"$live" status | tee "$dir/status.json"
expect "$dir/status.json" 'got["openAsks"] == 3'
"$live" stop
if "$live" status; then
  echo "live_check.sh: status passes on a stopped network" >&2
  exit 1
fi
