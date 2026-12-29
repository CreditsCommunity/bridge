// The claim page's own code (claim.js with the vendored ethers) against the real vault on a test chain, for a claim
// the vault queued:
//   node queuedpage.mjs <claimpage dir> <rpc> <chain id> <vault> <registry> <withdrawal id> <from> look|pay|index [arg]
// look prints what the page finds and says (arg: a queue index to try first); pay also sends executeQueuedFrom as
// the page does and waits for it; index prints the queue index of the claim transaction arg.
// The "wallet" is Anvil, which signs for the funded account <from>.
import { readFileSync } from 'node:fs';
import { join } from 'node:path';

const [dir, rpc, chainId, vault, registry, id, from, mode, arg] = process.argv.slice(2);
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

const text = (v) => JSON.stringify(v, (k, x) => (typeof x === 'bigint' ? x.toString() : x));

if (mode === 'index') {
  const index = await page.queuedIndexOf({ config, id: BigInt(id), hash: arg, request, tries: 20, waitMs: 250 });
  console.log(text({ index }));
} else {
  const q = await page.loadQueued({ config, id: BigInt(id), request, hint: arg === undefined ? null : BigInt(arg) });
  const out = { ...q, text: page.queuedText(q), payable: page.payable(q) };
  if (mode === 'pay') {
    const hash = await page.sendQueued({ config, queued: q, request });
    for (let i = 0; ; i++) {
      const receipt = await request({ method: 'eth_getTransactionReceipt', params: [hash] });
      if (receipt) {
        if (receipt.status !== '0x1') throw new Error(`the payment ${hash} failed`);
        out.gasUsed = BigInt(receipt.gasUsed);
        break;
      }
      if (i === 100) throw new Error(`no receipt of ${hash}`);
      await new Promise((done) => setTimeout(done, 100));
    }
  }
  console.log(text(out));
}
