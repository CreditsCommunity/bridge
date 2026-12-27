// The claim page's own code (claim.js with the vendored ethers) against the test chain, for Env.ClaimViaPage:
//   node claimpage.mjs <claimpage dir> <rpc> <chain id> <vault> <registry> <withdrawal id> <root url> <from>
// The "wallet" is Anvil, which signs for the funded account <from>. Prints {"outcome": ...} once the claim is sent.
import { readFileSync } from 'node:fs';
import { join } from 'node:path';

const [dir, rpc, chainId, vault, registry, id, root, from] = process.argv.slice(2);
const read = (name) => readFileSync(join(dir, name), 'utf8');

// as in the browser: the UMD build sets the global, claim.js reads it
new Function(read('vendor/ethers-6.13.4.umd.min.js'))();
const page = await import('data:text/javascript;base64,' + Buffer.from(read('claim.js')).toString('base64'));

async function request({ method, params = [] }) {
  if (method === 'eth_requestAccounts') return [from];
  const res = await fetch(rpc, {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({ jsonrpc: '2.0', id: 1, method, params }),
  });
  const answer = await res.json();
  if (answer.error) throw Object.assign(new Error(answer.error.message), { data: answer.error.data });
  return answer.result;
}

const config = page.readConfig((name) => ({
  'bridge-chain-id': chainId, 'bridge-vault': vault, 'bridge-registry': registry,
})[name]);

const until = Date.now() + 6 * 60_000;
let got;
for (;;) {
  got = await page.loadClaim({ config, id: BigInt(id), request, root });
  if (got.status === 'ready' && !got.refused) break;
  if (got.status === 'claimed' || Date.now() > until) {
    throw new Error(`withdrawal ${id} is ${got.status}, ${got.have} of ${got.need} signatures, `
      + `${got.answered} of ${got.total} relayers answered ${got.refused ?? ''}`);
  }
  await new Promise((done) => setTimeout(done, 2000));
}
const hash = await page.sendClaim({ config, loaded: got, request });
for (;;) {
  const receipt = await request({ method: 'eth_getTransactionReceipt', params: [hash] });
  if (receipt) {
    if (receipt.status !== '0x1') {
      const tx = await request({ method: 'eth_getTransactionByHash', params: [hash] });
      throw new Error(`the claim ${hash} failed: block ${Number(receipt.blockNumber)}, used ${Number(receipt.gasUsed)} `
        + `of ${Number(tx.gas)} gas`);
    }
    break;
  }
  if (Date.now() > until) throw new Error(`no receipt of ${hash}`);
  await new Promise((done) => setTimeout(done, 500));
}
// what the vault did, not what the page foresaw: another claim may have used the day's limit in between
const index = await page.queuedIndexOf({ config, id: BigInt(id), hash, request });
console.log(JSON.stringify({
  outcome: index === null ? 'paid' : 'queued', signatures: got.sigs.length, need: got.need, answered: got.answered,
}));
