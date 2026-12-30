// The deposit page's own code (deposit.js with the vendored ethers) against the test chain, for Env.DepositViaPage:
//   node depositpage.mjs <claimpage dir> <rpc> <chain id> <vault> <registry> <ten contracts> <from> <amount> <address> <price>
// amount and price are the texts a person would type. The "wallet" is Anvil, which signs for the funded account
// <from>. Prints {"id": ..., "steps": ...} once the deposit is in the vault.
import { readFileSync } from 'node:fs';
import { join } from 'node:path';

const [dir, rpc, chainId, vault, registry, contracts, from, amount, address, price] = process.argv.slice(2);
const read = (name) => readFileSync(join(dir, name), 'utf8');

// as in the browser: the UMD build sets the global, deposit.js reads it
new Function(read('vendor/ethers-6.13.4.umd.min.js'))();
const page = await import('data:text/javascript;base64,' + Buffer.from(read('deposit.js')).toString('base64'));

async function request({ method, params = [] }) {
  if (method === 'eth_requestAccounts' || method === 'eth_accounts') return [from];
  const res = await fetch(rpc, {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({ jsonrpc: '2.0', id: 1, method, params }),
  });
  const answer = await res.json();
  if (answer.error) throw Object.assign(new Error(answer.error.message), { data: answer.error.data });
  return answer.result;
}

const config = page.readDepositConfig((name) => ({
  'bridge-chain-id': chainId, 'bridge-vault': vault, 'bridge-registry': registry, 'bridge-contracts': contracts,
})[name]);

const review = await page.loadDeposit({ config, request, from, amount: page.parseAmount(amount), address,
  maxCsPrice: page.parsePrice(price) });
let steps = 0;
const got = await page.sendDeposit({ config, review, request, waitMs: 500, onStep: (s) => { steps = s.total; } });
if (got.status !== 'deposited') throw new Error(page.outcomeText(got));
console.log(JSON.stringify({ id: String(got.id), steps }));
