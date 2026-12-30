// Tests of the claim page: node --test relayer/claimpage/ (Node 20). No network, no dependency beyond the
// vendored ethers.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createHash } from 'node:crypto';

const read = (rel) => readFileSync(new URL(rel, import.meta.url), 'utf8');

// as in the browser: the UMD build sets the global, claim.js reads it
new Function(read('./vendor/ethers-6.13.4.umd.min.js'))();
const { ethers } = globalThis;
const page = await import('data:text/javascript;base64,' + Buffer.from(read('./claim.js')).toString('base64'));
const {
  claimTypedData, collectSignatures, agreeingRecords, encodeClaimCall, claimableNow, urgentUpdates,
  collectUpdate, encodeUpdateCall, readConfig, fetchJson, loadClaim, sendClaim, loadUpdates, sendUpdate,
  PAUSE_WARNING, VAULT_ABI, loadQueued, sendQueued, queuedText, payable, readyText, queuedRows, claimRows, claimDetails, waitingText, queuedIndexOf,
  QUEUE_SCAN,
} = page;

const vectors = JSON.parse(read('../../testvectors/eip712.json'));
const claims = vectors.vectors.filter((v) => v.primaryType === 'Claim');
const VCHAIN = vectors.domain.chainId;
const VVAULT = vectors.domain.verifyingContract;

const ZERO32 = '0x' + '00'.repeat(32);
const ZERO20 = '0x' + '00'.repeat(20);
const keys = [1, 2, 3, 4, 5].map((i) => new ethers.Wallet(ethers.id('claimpage-test-' + i)));
const [a, b, c, d, outsider] = keys;
const VAULT = '0x000000000000000000000000000000000005a017';
const CHAIN = '80002';
const REGISTRY = '4vJ9JU1bJJE96FWSJKvHsmmFADCg4gpZQff4P3bkLKi'; // any base58 key
const config = { chainId: 80002n, vault: ethers.getAddress(VAULT), registry: REGISTRY };

const base = (over = {}) => ({
  chainId: CHAIN, vault: VAULT, withdrawalId: '7', kind: 0, to: '0x' + '0b'.repeat(20), amount: '199950000',
  creditsTo: ZERO32, fallback: ZERO20, ...over,
});

const domainOf = (chain = CHAIN, vault = VAULT) =>
  ({ name: 'CreditsUsdcVault', version: '1', chainId: BigInt(chain), verifyingContract: vault });

async function signed(wallet, over = {}) {
  const f = base(over);
  const td = claimTypedData(f.chainId, f.vault, f);
  const signature = await wallet.signTypedData(td.domain, td.types, td.message);
  return { ...f, signer: wallet.address.toLowerCase(), signature, claimHash: ZERO32, creditsBlock: 5,
    creditsBlockHash: ZERO32, version: 'test' };
}

const sorted = (wallets) => [...wallets].sort((x, y) => (BigInt(x.address) < BigInt(y.address) ? -1 : 1));
const set = (...w) => w.map((x) => x.address);

// --- typed data

test('the claim digest equals the Claim vectors of eip712.json', () => {
  assert.ok(claims.length >= 3);
  for (const v of claims) {
    const td = claimTypedData(VCHAIN, VVAULT, v.message);
    assert.equal(ethers.TypedDataEncoder.hash(td.domain, td.types, td.message), v.digest, v.name);
    assert.equal(ethers.TypedDataEncoder.from(td.types).hash(td.message), v.structHash, v.name);
    assert.equal(ethers.TypedDataEncoder.from(td.types).encodeType('Claim'), v.typeString);
  }
});

const fileOf = (v, s) => ({ ...v.message, kind: Number(v.message.kind), chainId: VCHAIN, vault: VVAULT,
  signer: s.signer, signature: s.sig });

test('the vector signatures are collected, the high-s twin is not', () => {
  for (const v of claims) {
    const files = v.signatures.map((s) => fileOf(v, s));
    const signers = v.signatures.filter((s) => s.valid).map((s) => s.signer);
    const got = collectSignatures(files, signers, signers.length);
    assert.deepEqual(got.sigs, v.signatures.filter((s) => s.valid).map((s) => s.sig), v.name);
    assert.equal(got.claim.withdrawalId, BigInt(v.message.withdrawalId), v.name); // 2^64-1 stays exact
    assert.equal(got.claim.amount, BigInt(v.message.amount));
    for (const bad of v.signatures.filter((s) => !s.valid)) {
      assert.throws(() => collectSignatures([fileOf(v, bad)], signers, 1), /not enough signatures/);
    }
  }
});

test('signatures are sorted by signer; duplicates and outsiders are dropped', async () => {
  const order = sorted([a, b, c]);
  const files = [await signed(order[2]), await signed(outsider), await signed(order[0]), await signed(order[2]),
    await signed(order[1]), await signed(order[0])];
  const got = collectSignatures(files, set(a, b, c, d), 3);
  assert.equal(got.sigs.length, 3);
  assert.deepEqual(got.sigs, [files[2], files[4], files[0]].map((f) => f.signature));
  assert.throws(() => collectSignatures([files[1], files[2], files[2]], set(a, b, c), 2), /not enough signatures/);
});

test('the signer is recovered, never taken from the file', async () => {
  const forged = { ...(await signed(outsider)), signer: a.address.toLowerCase() };
  const files = [forged, await signed(b)];
  assert.throws(() => collectSignatures(files, set(a, b, c), 2), /not enough signatures/);
});

test('signatures over different claims never add up', async () => {
  const files = [await signed(a), await signed(b, { amount: '1' }), await signed(c, { to: '0x' + '0c'.repeat(20) })];
  assert.throws(() => collectSignatures(files, set(a, b, c), 2), /not enough signatures/);
});

test('two claims of one id that both reach the threshold are refused', async () => {
  const files = [await signed(a), await signed(b), await signed(c, { amount: '1' }), await signed(d, { amount: '1' })];
  assert.throws(() => collectSignatures(files, set(a, b, c, d), 2), /conflicting/);
});

test('rubbish files are skipped', async () => {
  const good = [await signed(a), await signed(b)];
  const rubbish = [null, undefined, 7, 'x', [], {}, { ...good[0], signature: '0x12' },
    { ...good[0], amount: 199950000 }, { ...good[0], amount: '1e3' }, { ...good[0], withdrawalId: '07' },
    { ...good[0], withdrawalId: '18446744073709551616' }, { ...good[0], kind: 2 }, { ...good[0], to: ZERO20 },
    { ...good[0], amount: '0' }, { ...good[0], creditsTo: '0x' + '11'.repeat(32) }, // kind 0 with creditsTo
    { ...good[0], signature: good[0].signature.slice(0, -2) + '00' }];
  const got = collectSignatures([...rubbish, ...good], set(a, b, c), 2);
  assert.equal(got.sigs.length, 2);
  assert.throws(() => collectSignatures(rubbish, set(a, b, c), 1), /not enough signatures/);
  assert.throws(() => collectSignatures(good, set(a, b, c), 0), /threshold/);
});

// --- agreement of the published records

const record = (over = {}) => {
  const { vault, ...rest } = base(over);
  return { ...rest, claimHash: ZERO32, creditsBlock: 1, creditsBlockHash: ZERO32, version: 'x' };
};

// what a relayer's tree answered: its record, under the claim file it signed
const answered = async (w, r = record(), over = {}) => ({ claim: await signed(w, over), record: r });
const members = set(a, b, c, d);

test('fewer than t agreeing records give null', async () => {
  const answers = [await answered(a), await answered(b, record({ amount: '1' })),
    await answered(c, record({ amount: '2' })), await answered(d, 'x'), { claim: await signed(a) }];
  assert.equal(agreeingRecords(answers, 2, members), null);
  assert.equal(agreeingRecords([await answered(a)], 2, members), null);
  assert.equal(agreeingRecords([], 1, members), null);
});

test('the record held by t relayers is returned, by its recomputed claim hash', async () => {
  const lie = record({ amount: '1', claimHash: ethers.id('whatever it says') });
  const answers = [await answered(a, lie), await answered(b),
    await answered(c, record({ creditsBlock: 9, claimHash: ethers.id('y') }))];
  assert.equal(agreeingRecords(answers, 2, members).amount, '199950000');
  assert.equal(agreeingRecords([await answered(a), await answered(b), await answered(c, lie), await answered(d, lie)],
    2, members), null, 'two records reach t: none');
});

test('a record counts only under a claim signature of a current signer', async () => {
  const forged = { ...(await signed(outsider)), signer: b.address.toLowerCase() };
  const unsigned = [{ record: record() }, { claim: null, record: record() }, await answered(outsider),
    { claim: forged, record: record() }, { claim: { ...(await signed(b)), signature: '0x12' }, record: record() }];
  assert.equal(agreeingRecords([await answered(a), ...unsigned], 2, members), null);
  assert.equal(agreeingRecords([await answered(a), await answered(b)], 2, set(a, c)), null, 'b is not a member');
});

test('a signer counts once for a record, however many trees serve its claim file', async () => {
  const one = await answered(a);
  assert.equal(agreeingRecords([one, one, one], 2, members), null);
  assert.equal(agreeingRecords([one, one, await answered(b)], 2, members).amount, '199950000');
});

// --- the call

test('the claim call carries fallbackTo and the signatures, as the vault ABI', async () => {
  const f = [await signed(a, { kind: 1, creditsTo: ethers.id('w'), fallback: '0x' + '0f'.repeat(20),
    withdrawalId: '18446744073709551615' }), await signed(b, { kind: 1, creditsTo: ethers.id('w'),
    fallback: '0x' + '0f'.repeat(20), withdrawalId: '18446744073709551615' })];
  const { claim, sigs } = collectSignatures(f, set(a, b, c), 2);
  const data = encodeClaimCall(claim, sigs);
  const full = JSON.parse(read('../internal/evm/vaultabi/vault.json'));
  const got = new ethers.Interface(full).decodeFunctionData('claim', data);
  assert.equal(got[0].withdrawalId, 18446744073709551615n);
  assert.equal(got[0].fallbackTo.toLowerCase(), '0x' + '0f'.repeat(20));
  assert.equal(got[0].creditsTo, ethers.id('w'));
  assert.equal(got[0].amount, 199950000n);
  assert.deepEqual([...got[1]], sigs);
});

test('every ABI fragment of the page is in the vault ABI, identically', () => {
  const full = new ethers.Interface(JSON.parse(read('../internal/evm/vaultabi/vault.json')));
  const mine = new ethers.Interface(VAULT_ABI);
  const sig = (i) => i.fragments.filter((f) => f.type === 'function' || f.type === 'error').map((f) => f.format('sighash') + (f.outputs ? '>' + f.outputs.map((o) =>
    o.format('sighash')).join() : '') + ' ' + f.type);
  const have = new Set(sig(full));
  assert.ok(mine.fragments.length > 10);
  for (const s of sig(mine)) assert.ok(have.has(s), s);
});

test('a kind 1 claim only from migrationTime', () => {
  assert.equal(claimableNow({ kind: 0 }, 100n, 0n), true);
  assert.equal(claimableNow({ kind: 1 }, 100n, 0n), false, 'no migration set');
  assert.equal(claimableNow({ kind: 1 }, 999n, 1000n), false);
  assert.equal(claimableNow({ kind: 1 }, 1000n, 1000n), true);
  assert.equal(claimableNow({ kind: 1 }, 1001n, 1000n), true);
});

// --- urgent updates

const NOW = 1_800_000_000n;
const update = (kind, message, over = {}) => ({ kind, nonce: Number(message.nonce), signer: a.address.toLowerCase(),
  message: { message }, at: NOW - 3601n, ...over });
const applied = { signerset: 4n, unpause: 2n, pause: { [a.address.toLowerCase()]: 0n } };

test('an urgent update only after 1 hour', () => {
  const u = update('unpause', { nonce: '3', unfounded: false });
  assert.equal(urgentUpdates([{ ...u, at: NOW - 3599n }], NOW, applied).length, 0);
  assert.equal(urgentUpdates([{ ...u, at: NOW - 3600n }], NOW, applied).length, 0, 'more than 1 hour');
  assert.equal(urgentUpdates([u], NOW, applied).length, 1);
  assert.equal(urgentUpdates([{ ...u, at: null }], NOW, applied).length, 0, 'age unknown');
});

test('only the next nonce of an urgent kind is offered, and no expired pause', () => {
  assert.equal(urgentUpdates([update('signerset', { nonce: '4' })], NOW, applied).length, 0, 'applied');
  assert.equal(urgentUpdates([update('signerset', { nonce: '6' })], NOW, applied).length, 0, 'not next');
  assert.equal(urgentUpdates([update('signerset', { nonce: '5' })], NOW, applied).length, 1);
  assert.equal(urgentUpdates([update('cap', { nonce: '1' })], NOW, applied).length, 0, 'not urgent');
  assert.equal(urgentUpdates([null, {}, update('unpause', { nonce: 'x' })], NOW, applied).length, 0);
});

test('a pause is offered after 5 minutes and while 2 minutes remain', () => {
  const pause = (age, left) => update('pause', { nonce: '1', deadline: String(NOW + left) }, { at: NOW - age });
  const offered = (age, left) => urgentUpdates([pause(age, left)], NOW, applied).length;
  assert.equal(offered(299n, 3000n), 0, 'published less than 5 minutes ago');
  assert.equal(offered(300n, 3000n), 1);
  assert.equal(offered(3000n, 120n), 1);
  assert.equal(offered(3000n, 119n), 0, 'less than 2 minutes left');
  assert.equal(offered(3000n, -1n), 0, 'expired');
});

const PAUSE = { Pause: [{ name: 'nonce', type: 'uint64' }, { name: 'deadline', type: 'uint64' }] };

async function pauseFile(wallet, deadline = NOW + 1800n, nonce = '1') {
  const message = { nonce, deadline: String(deadline) };
  return { kind: 'pause', nonce: Number(nonce), signer: wallet.address.toLowerCase(), message: { message },
    signature: await wallet.signTypedData(domainOf(), PAUSE, message) };
}

// relayers that publish one pause each, `age` seconds ago
async function pauseWeb(files, age = 600n) {
  const w = await web();
  const modified = new Date(Number(NOW - age) * 1000).toUTCString();
  const hosts = ['r1.example', 'r2.example', 'r3.example'];
  files.forEach((f, i) => { w[hosts[i]][tree + 'updates/pause-1.json'] = f; });
  const fetch = fakeFetch(w);
  return async (url, options) => {
    const res = await fetch(url, options);
    if (String(url).includes('/updates/') && res.ok) res.headers.set('Last-Modified', modified);
    return res;
  };
}

const updates = (wallet, fetch) => loadUpdates({ config, request: wallet.request, root: ROOT, fetch, timeoutMs: 50 });

test('one valid pause of a current signer is offered, simulated first', async () => {
  const wallet = fakeWallet();
  const got = await updates(wallet, await pauseWeb([await pauseFile(a), await pauseFile(b, NOW + 1700n)]));
  assert.equal(got.length, 1, 'one button is enough');
  assert.equal(got[0].kind, 'pause');
  assert.equal(got[0].sigs.length, 1);
  assert.equal(wallet.simulated.length, 1);
  assert.equal(wallet.sent.length, 0);
});

test('no pause from an outsider, a wrong nonce, a paused vault, a refused call or too early', async () => {
  const one = [await pauseFile(a)];
  assert.equal((await updates(fakeWallet(), await pauseWeb([await pauseFile(outsider)]))).length, 0, 'outsider');
  assert.equal((await updates(fakeWallet({ pauseNonce: 1n }), await pauseWeb(one))).length, 0, 'nonce used');
  assert.equal((await updates(fakeWallet({ paused: true }), await pauseWeb(one))).length, 0, 'already paused');
  assert.equal((await updates(fakeWallet({ revert: 'PauseCooldown' }), await pauseWeb(one))).length, 0, 'refused');
  assert.equal((await updates(fakeWallet(), await pauseWeb(one, 200n))).length, 0, 'too early');
});

test('a signer the vault refuses does not hide another signer’s pause', async () => {
  const files = [await pauseFile(a), await pauseFile(b, NOW + 1700n)];
  const wallet = fakeWallet({ refusePause: files[0].signature });
  const got = await updates(wallet, await pauseWeb(files));
  assert.deepEqual(got.map((u) => u.sigs), [[files[1].signature]]);
});

test('the pause is checked again when the button is pressed', async () => {
  const [update] = await updates(fakeWallet(), await pauseWeb([await pauseFile(a)]));
  for (const [over, error] of [[{ paused: true }, /already paused/], [{ now: NOW + 1700n }, /expire/],
    [{ revert: 'PauseDeadline' }, /refuses/], [{ chain: '0x1' }, /network/]]) {
    const wallet = fakeWallet(over);
    await assert.rejects(sendUpdate({ config, update, request: wallet.request }), error);
    assert.equal(wallet.sent.length, 0);
  }
  const wallet = fakeWallet();
  await sendUpdate({ config, update, request: wallet.request });
  assert.deepEqual(wallet.sent, [{ from: d.address, to: config.vault, data: encodeUpdateCall(update) }]);
});

test('the pause button says what it does', () => {
  assert.match(PAUSE_WARNING, /stops the bridge for everyone/);
  assert.match(PAUSE_WARNING, /You pay the gas/);
  assert.match(PAUSE_WARNING, /does not refund/);
});

const UNPAUSE = { Unpause: [{ name: 'nonce', type: 'uint64' }, { name: 'unfounded', type: 'bool' }] };

test('an update counts only the signatures of current signers over that message', async () => {
  const msg = { nonce: '9007199254740993', unfounded: true }; // above 2^53
  const file = async (w, m = msg) => ({ kind: 'unpause', nonce: 0, signer: w.address.toLowerCase(),
    message: { message: m, domain: { name: 'something else' }, types: {} },
    signature: await w.signTypedData(domainOf(), UNPAUSE, m), at: 0n });
  const files = [await file(a), await file(b), await file(outsider), await file(c, { ...msg, unfounded: false })];
  const got = collectUpdate(files, config, set(a, b, c), 2);
  assert.equal(got.length, 1);
  assert.equal(got[0].message.nonce, 9007199254740993n);
  assert.equal(got[0].sigs.length, 2);
  assert.equal(collectUpdate(files.slice(0, 1), config, set(a, b, c), 2).length, 0);
  const call = new ethers.Interface(VAULT_ABI).decodeFunctionData('unpause', encodeUpdateCall(got[0]));
  assert.equal(call[0].nonce, 9007199254740993n);
  assert.equal(call[1].length, 2);
});

// --- configuration and fetching

test('the configuration is the page’s own and is checked', () => {
  const meta = (m) => readConfig((name) => m[name]);
  const good = { 'bridge-chain-id': '137', 'bridge-vault': VAULT, 'bridge-registry': REGISTRY };
  assert.deepEqual(meta(good), { chainId: 137n, vault: ethers.getAddress(VAULT), registry: REGISTRY });
  for (const [k, v] of [['bridge-chain-id', ''], ['bridge-chain-id', '1.5'], ['bridge-vault', ''],
    ['bridge-vault', ZERO20], ['bridge-vault', '0x1234'], ['bridge-registry', '../x']]) {
    assert.throws(() => meta({ ...good, [k]: v }), /configured/, `${k}=${v}`);
  }
});

const respond = (body, init) => new Response(body, init);

test('a fetch is limited in size and time', async () => {
  const big = 'x'.repeat(70_000);
  await assert.rejects(fetchJson('https://r/a', { fetch: async () => respond(`"${big}"`) }), /too large/);
  await assert.rejects(fetchJson('https://r/a', { fetch: async () => respond('{', {}) }));
  await assert.rejects(fetchJson('https://r/a', { fetch: async () => respond('no', { status: 404 }) }));
  const hang = (url, { signal }) => new Promise((_, no) => signal.addEventListener('abort', () => no(signal.reason)));
  const t0 = Date.now();
  await assert.rejects(fetchJson('https://r/a', { fetch: hang, timeoutMs: 30 }));
  // headers arrive, the body never ends
  const stall = async (url, { signal }) => respond(new ReadableStream({
    start(s) { signal.addEventListener('abort', () => s.error(signal.reason)); },
  }));
  await assert.rejects(fetchJson('https://r/a', { fetch: stall, timeoutMs: 30 }));
  assert.ok(Date.now() - t0 < 2000);
  const ok = await fetchJson('https://r/a', { fetch: async (url, opts) => {
    assert.equal(opts.credentials, 'omit');
    assert.equal(opts.referrerPolicy, 'no-referrer');
    return respond('{"a":"1"}', { headers: { 'Last-Modified': 'Wed, 21 Oct 2026 07:28:00 GMT' } });
  } });
  assert.deepEqual(ok, { data: { a: '1' }, at: 1792567680n });
});

// --- the whole page logic against a fake vault and fake relayers

const vaultIface = () => new ethers.Interface(VAULT_ABI);

function fakeWallet(over = {}) {
  const s = { chain: '0x13882', signers: set(a, b, c), threshold: 2n, migrationTime: 0n, claimed: false, now: NOW,
    revert: null, paused: false, pauseNonce: 0n, refusePause: null, simulated: [], sent: [], calls: [],
    queue: [], pays: 1n, queueReads: [], receipt: null, gas: null, estimated: [], ...over };
  const iface = vaultIface();
  s.request = async ({ method, params }) => {
    s.calls.push(method);
    if (method === 'eth_chainId') return s.chain;
    if (method === 'eth_getCode') return '0x60';
    if (method === 'eth_getBlockByNumber') return { timestamp: '0x' + s.now.toString(16) };
    if (method === 'eth_requestAccounts') return [d.address];
    if (method === 'eth_estimateGas') {
      if (s.gas === null) throw new Error('no estimate');
      s.estimated.push(params[0]);
      return s.gas;
    }
    if (method === 'eth_sendTransaction') { s.sent.push(params[0]); return '0x' + 'ab'.repeat(32); }
    if (method === 'eth_getTransactionReceipt') return s.receipt;
    assert.equal(method, 'eth_call');
    assert.equal(params[0].to, config.vault);
    const tx = iface.parseTransaction({ data: params[0].data });
    const out = (...v) => iface.encodeFunctionResult(tx.fragment, v);
    switch (tx.name) {
      case 'domainSeparator': return out(s.separator ?? ethers.TypedDataEncoder.hashDomain(domainOf()));
      case 'signers': return out(s.signers);
      case 'threshold': return out(s.threshold);
      case 'migrationTime': return out(s.migrationTime);
      case 'claimed': return out(s.claimed);
      case 'usdc': return out('0x' + '05'.repeat(20));
      case 'paused': return out(s.paused);
      case 'signerNonce': return out(0);
      case 'nonces': return out(0);
      case 'unpauseThreshold': return out(s.threshold);
      case 'pauseNonces': return out(s.pauseNonce);
      case 'pause': {
        s.simulated.push(params[0]);
        const error = s.revert ?? (tx.args[1] === s.refusePause ? 'PauseCooldown' : null);
        if (error) throw Object.assign(new Error('reverted'), { data: iface.encodeErrorResult(error, []) });
        return '0x';
      }
      case 'queueTail': return out(BigInt(s.queue.length));
      case 'queueHead': return out(0n);
      case 'queued': {
        s.queueReads.push(Number(tx.args[0]));
        return out(s.queue[Number(tx.args[0])] ?? entryOf({ amount: 0n }));
      }
      case 'executeQueuedFrom':
        s.simulated.push(params[0]);
        if (s.revert) throw Object.assign(new Error('reverted'), { data: iface.encodeErrorResult(s.revert, []) });
        return out(s.pays);
      case 'claim':
        if (s.revert) throw Object.assign(new Error('reverted'), { data: iface.encodeErrorResult(s.revert, []) });
        return out(0);
      default: throw new Error('unexpected call ' + tx.name);
    }
  };
  return s;
}

// an entry of the vault's queue, as queued(index) answers it
function entryOf(over = {}) {
  return { withdrawalId: 7n, kind: 0, delayed: false, paid: false, unlockTime: NOW - 10n, firstSeen: NOW - 10n,
    to: '0x' + '0b'.repeat(20), fallbackTo: ethers.ZeroAddress, amount: 1_500_000_000n, creditsTo: ethers.ZeroHash,
    ...over };
}

// a web of relayers: host -> {path -> body}
function fakeFetch(web, seen = []) {
  return async (url, { signal }) => {
    seen.push(String(url));
    const u = new URL(url);
    const site = web[u.host];
    if (site === 'hang') return new Promise((_, no) => signal.addEventListener('abort', () => no(signal.reason)));
    const body = site?.[u.pathname];
    if (body === undefined) return respond('nope', { status: 404 });
    return respond(typeof body === 'string' ? body : JSON.stringify(body));
  };
}

const ROOT = 'https://origin.example/';
const tree = `/${CHAIN}/${REGISTRY}/`;
async function web(extra = {}) {
  const relayers = ['r1', 'r2', 'r3', 'slow', 'junk'].map((h, i) => ({ id: i, signer: '', url: `https://${h}.example` }));
  const site = async (w, over) => ({ [tree + 'claims/7.json']: await signed(w, over),
    [tree + 'withdrawals/7.json']: record(over) });
  return {
    'origin.example': { [tree + 'relayers.json']: { relayers: [...relayers, { url: 'http://plain.example' },
      { url: 'javascript:alert(1)' }, { url: 7 }], t: 1, u: 1 } },
    'r1.example': await site(a), 'r2.example': await site(b), 'r3.example': await site(c),
    slow: 'hang', 'slow.example': 'hang', 'junk.example': { [tree + 'claims/7.json']: '<script>alert(1)</script>' },
    ...extra,
  };
}

const load = async (wallet, w, seen) => loadClaim({ config, id: 7n, request: wallet.request, root: ROOT,
  fetch: fakeFetch(w, seen), timeoutMs: 50 });

test('a claim is shown once T current signers agree, whatever the other relayers do', async () => {
  const seen = [];
  const got = await load(fakeWallet(), await web(), seen);
  assert.equal(got.status, 'ready');
  assert.equal(got.sigs.length, 3);
  assert.equal(got.need, 2);
  assert.equal(got.claim.amount, 199950000n);
  assert.equal(got.outcome, 'paid');
  assert.ok(seen.every((u) => u.startsWith('https://')), 'no plain http relayer');
});

test('with fewer than T signatures no record is returned', async () => {
  const got = await load(fakeWallet({ signers: set(a, d, outsider), threshold: 2n }), await web());
  assert.equal(got.status, 'waiting');
  assert.equal(got.have, 1);
  assert.equal(got.need, 2);
  assert.equal(got.claim, undefined);
});

test('the signer set and threshold come from the vault, not from relayers.json', async () => {
  const got = await load(fakeWallet({ threshold: 4n, signers: set(a, b, c, d) }), await web());
  assert.equal(got.status, 'waiting');
});

test('files of another vault, chain or id do not count', async () => {
  const w = await web();
  for (const [host, over] of [['r1.example', { vault: '0x' + '22'.repeat(20) }], ['r2.example', { chainId: '1' }],
    ['r3.example', { withdrawalId: '8' }]]) {
    w[host][tree + 'claims/7.json'] = await signed(a, over);
  }
  const got = await load(fakeWallet(), w);
  assert.deepEqual([got.status, got.have], ['waiting', 0]);
});

test('records that contradict the signed claim stop the page', async () => {
  const w = await web();
  for (const h of ['r1.example', 'r2.example', 'r3.example']) w[h][tree + 'withdrawals/7.json'] = record({ amount: '1' });
  await assert.rejects(load(fakeWallet(), w), /disagree/);
});

test('records of relayers without a signer’s signature do not stop the page', async () => {
  const lie = { [tree + 'withdrawals/7.json']: record({ amount: '1' }) };
  const w = await web({
    'l1.example': lie, 'l2.example': { ...lie, [tree + 'claims/7.json']: await signed(outsider) },
    'l3.example': { ...lie, [tree + 'claims/7.json']: await signed(a, { withdrawalId: '8' }) },
  });
  w['origin.example'][tree + 'relayers.json'].relayers =
    ['r1', 'r2', 'r3', 'l1', 'l2', 'l3'].map((h) => ({ url: `https://${h}.example` }));
  for (const h of ['r1.example', 'r2.example', 'r3.example']) delete w[h][tree + 'withdrawals/7.json'];
  assert.equal((await load(fakeWallet(), w)).status, 'ready');
});

test('the chain and the vault are checked before anything', async () => {
  const seen = [];
  const wrongChain = fakeWallet({ chain: '0x1' });
  await assert.rejects(load(wrongChain, await web(), seen), /network/);
  assert.deepEqual(wrongChain.calls, ['eth_chainId']);
  await assert.rejects(load(fakeWallet({ separator: ethers.id('other') }), await web(), seen), /vault/);
  assert.equal(seen.length, 0, 'no fetch before the checks');
});

test('an already claimed id is said so', async () => {
  const got = await load(fakeWallet({ claimed: true }), await web());
  assert.equal(got.status, 'claimed');
});

test('a kind 1 claim waits for migrationTime, on block time', async () => {
  const over = { kind: 1, creditsTo: ethers.id('w'), fallback: '0x' + '0f'.repeat(20) };
  const w = await web();
  for (const [h, k] of [['r1.example', a], ['r2.example', b]]) {
    w[h] = { [tree + 'claims/7.json']: await signed(k, over), [tree + 'withdrawals/7.json']: record(over) };
  }
  delete w['r3.example'];
  const held = await load(fakeWallet({ migrationTime: NOW + 10n }), w);
  assert.equal(held.status, 'held');
  assert.equal(held.migrationTime, NOW + 10n);
  const wallet = fakeWallet({ migrationTime: NOW + 10n });
  await assert.rejects(sendClaim({ config, loaded: held, request: wallet.request }), /not yet/);
  assert.equal(wallet.sent.length, 0);
  assert.equal((await load(fakeWallet({ migrationTime: NOW }), w)).status, 'ready');
});

test('the claim is simulated first and sends exactly what was shown', async () => {
  const loaded = await load(fakeWallet(), await web());
  const wallet = fakeWallet();
  assert.equal(await sendClaim({ config, loaded, request: wallet.request }), '0x' + 'ab'.repeat(32));
  assert.deepEqual(wallet.sent, [{ from: d.address, to: config.vault,
    data: encodeClaimCall(loaded.claim, loaded.sigs) }]);
  assert.ok(wallet.calls.lastIndexOf('eth_call') < wallet.calls.indexOf('eth_sendTransaction'));
});

test('a claim is sent with more gas than the estimate, since the vault may change before it lands', async () => {
  const loaded = await load(fakeWallet(), await web());
  const wallet = fakeWallet({ gas: '0x' + (200_000).toString(16) });
  await sendClaim({ config, loaded, request: wallet.request });
  const tx = { from: d.address, to: config.vault, data: encodeClaimCall(loaded.claim, loaded.sigs) };
  assert.deepEqual(wallet.estimated, [tx]);
  assert.deepEqual(wallet.sent, [{ ...tx, gas: '0x' + (270_000).toString(16) }]);
});

test('nothing is sent when the simulation fails, the id is claimed or the network changed', async () => {
  const loaded = await load(fakeWallet(), await web());
  for (const [over, error] of [[{ revert: 'FullyPaused' }, /paused/i], [{ claimed: true }, /already/i],
    [{ chain: '0x1' }, /network/i]]) {
    const wallet = fakeWallet(over);
    await assert.rejects(sendClaim({ config, loaded, request: wallet.request }), error);
    assert.equal(wallet.sent.length, 0);
  }
  const got = await load(fakeWallet({ revert: 'PausedClaimRefused' }), await web());
  assert.match(got.refused, /paused/i);
});

// --- the vault's queue

const others = (n) => Array.from({ length: n }, (_, i) => entryOf({ withdrawalId: 1000n + BigInt(i) }));
const queuedOf = (wallet, more = {}) => loadQueued({ config, id: 7n, request: wallet.request, ...more });

test('a queued claim is found with its index, state and unlock time', async () => {
  const SET_ASIDE = (1n << 64n) - 1n;
  for (const [entry, over, state, text] of [
    [{ unlockTime: NOW + 3600n, delayed: true }, {}, 'waiting', /has to wait until .*GMT/],
    [{}, {}, 'payable', /The wait is over: press “Collect my USDC”/],
    [{}, { pays: 0n }, 'limit', /limit for the last 24 hours/],
    [{ unlockTime: SET_ASIDE }, { pays: 0n }, 'aside', /failed and would fail again now/],
    [{ unlockTime: SET_ASIDE }, {}, 'aside', /failed, but it would work now/],
    [{ paid: true }, {}, 'paid', /has been paid/],
    [{}, { revert: 'VaultPaused' }, 'refused', /vault is paused/],
  ]) {
    const wallet = fakeWallet({ queue: [...others(3), entryOf(entry), ...others(2)], ...over });
    const q = await queuedOf(wallet);
    assert.equal(q.found, true);
    assert.equal(q.index, 3n);
    assert.equal(q.state, state);
    assert.equal(q.amount, 1_500_000_000n);
    assert.equal(q.unlockTime, entry.unlockTime ?? NOW - 10n);
    assert.match(queuedText(q), text);
    assert.doesNotMatch(queuedText(q), /entry|index/, 'the place in the queue is a technical detail');
    const rows = Object.fromEntries(queuedRows(q).map(([name, ...lines]) => [name, lines]));
    assert.deepEqual(rows['You receive on Polygon'], ['1500 USDC']);
    assert.deepEqual(rows['At this address'], [q.to]);
    assert.equal(payable(q), state === 'payable' || (state === 'aside' && over.pays !== 0n));
    assert.equal(wallet.sent.length, 0);
  }
});

test('the search of the queue is bounded, newest first, and an index given finds an older entry', async () => {
  const long = [entryOf(), ...others(QUEUE_SCAN + 40)];
  const wallet = fakeWallet({ queue: long });
  const missed = await queuedOf(wallet);
  assert.deepEqual([missed.found, missed.complete, missed.scanned], [false, false, QUEUE_SCAN]);
  assert.equal(wallet.queueReads.length, QUEUE_SCAN);
  assert.equal(Math.min(...wallet.queueReads), long.length - QUEUE_SCAN);
  assert.match(queuedText(missed), /enter its place in the queue/);
  // the index typed, or kept from the claim: one read
  const hinted = fakeWallet({ queue: long });
  const q = await queuedOf(hinted, { hint: 0n });
  assert.deepEqual([q.found, q.index, hinted.queueReads.length], [true, 0n, 1]);
  // a wrong index is not believed: the entry must be this withdrawal's
  const wrong = await queuedOf(fakeWallet({ queue: long }), { hint: 5n });
  assert.equal(wrong.found, false);
  // a short queue read whole without it: the claim was paid at once
  const paid = await queuedOf(fakeWallet({ queue: others(5) }));
  assert.deepEqual([paid.found, paid.complete], [false, true]);
  assert.match(queuedText(paid), /has been paid/);
  // found near the tail: the search stops there
  const near = fakeWallet({ queue: [...others(100), entryOf(), ...others(3)] });
  assert.equal((await queuedOf(near)).index, 100n);
  assert.ok(near.queueReads.length <= 16);
});

test('the queue index is read from the claim transaction, of this vault and this withdrawal only', async () => {
  const iface = vaultIface();
  const log = (address, id, index) => ({ address,
    ...iface.encodeEventLog('ClaimQueued', [id, index, NOW, false]) });
  const of = (logs) => queuedIndexOf({ config, id: 7n, hash: '0x' + 'ab'.repeat(32), tries: 2, waitMs: 1,
    request: fakeWallet({ receipt: logs && { status: '0x1', logs } }).request });
  assert.equal(await of([log('0x' + '0e'.repeat(20), 7n, 9n), log(config.vault, 8n, 4n), log(config.vault, 7n, 5n)]), 5n);
  assert.equal(await of([{ address: config.vault, topics: [ethers.id('Other()')], data: '0x' }]), null);
  assert.equal(await of(null), null, 'not mined in time');
});

test('a queued claim is paid from the user’s wallet by its index, simulated first', async () => {
  const queue = [...others(3), entryOf()];
  const q = await queuedOf(fakeWallet({ queue }));
  const wallet = fakeWallet({ queue });
  assert.equal(await sendQueued({ config, queued: q, request: wallet.request }), '0x' + 'ab'.repeat(32));
  const data = vaultIface().encodeFunctionData('executeQueuedFrom', [3n, 1n]);
  assert.deepEqual(wallet.sent, [{ from: d.address, to: config.vault, data }]);
  assert.deepEqual(wallet.simulated, [{ from: d.address, to: config.vault, data }]);
  assert.ok(wallet.calls.lastIndexOf('eth_call') < wallet.calls.indexOf('eth_sendTransaction'));
});

test('nothing is sent for a queued claim the vault would not pay, a changed queue or another network', async () => {
  const queue = [...others(3), entryOf()];
  const q = await queuedOf(fakeWallet({ queue }));
  for (const [over, error] of [[{ pays: 0n }, /would not pay/], [{ revert: 'VaultPaused' }, /paused/],
    [{ revert: 'LowGas' }, /gas/], [{ queue: [...others(3), entryOf({ paid: true })] }, /paid already/],
    [{ queue: others(4) }, /queue changed/], [{ chain: '0x1' }, /network/i]]) {
    const wallet = fakeWallet({ queue, ...over });
    await assert.rejects(sendQueued({ config, queued: q, request: wallet.request }), error);
    assert.equal(wallet.sent.length, 0);
  }
  await assert.rejects(sendQueued({ config, queued: { found: false }, request: fakeWallet().request }), /No queued/);
});

test('a vault whose token refuses every transfer: nothing is lost, try later', async () => {
  const queue = [...others(3), entryOf()];
  const q = await queuedOf(fakeWallet({ queue }));
  const wallet = fakeWallet({ queue, revert: 'TokenRefusesAll' });
  const text = /USDC refuses all transfers of the vault for now. Nothing is lost: try again later/;
  await assert.rejects(sendQueued({ config, queued: q, request: wallet.request }), text);
  assert.equal(wallet.sent.length, 0);
  const shown = await queuedOf(fakeWallet({ queue, revert: 'TokenRefusesAll' }));
  assert.equal(shown.state, 'refused');
  assert.match(queuedText(shown), text);
});

test('no text promises a payment that nobody makes', () => {
  const got = { answered: 3, total: 5, have: 2, outcome: 'queued' };
  // the relayers pay the queue (README, "Paying the vault's queue"), all but the smallest claims: "usually"
  assert.match(readyText(got, 3), /has to wait.*relayers usually pay it.*you can also collect it here/);
  assert.match(readyText(got, 3), /2 of 3 relayers have signed: in a few minutes, with more signatures, it may be paid at once/);
  assert.doesNotMatch(readyText({ ...got, have: 3 }, 3), /more signatures/);
  assert.match(readyText({ ...got, outcome: 'paid' }, 3), /Press “Claim” and you are paid at once/);
  assert.doesNotMatch(js, /pay it later|it is paid, or it waits/);
  assert.match(html, /id="pay"/);
});

// --- the page itself

const html = read('./index.html');
const js = read('./claim.js');

test('strict content security policy, nothing inline, nothing from a third party', () => {
  const csp = html.match(/http-equiv="Content-Security-Policy"\s+content="([^"]+)"/)[1];
  const rules = Object.fromEntries(csp.split(';').map((r) => r.trim().split(/\s+/)).map(([k, ...v]) => [k, v]));
  assert.deepEqual(rules['default-src'], ["'none'"]);
  assert.deepEqual(rules['script-src'], ["'self'"]);
  assert.deepEqual(rules['connect-src'], ["'self'", 'https:']);
  assert.deepEqual(rules['base-uri'], ["'none'"]);
  assert.deepEqual(rules['form-action'], ["'none'"]);
  const style = html.match(/<style>([\s\S]*?)<\/style>/)[1];
  assert.deepEqual(rules['style-src'], [`'sha256-${createHash('sha256').update(style).digest('base64')}'`]);
  for (const tag of html.match(/<script\b[^>]*>[\s\S]*?<\/script>/g)) {
    assert.match(tag, /<script[^>]*\ssrc="(vendor\/ethers-6\.13\.4\.umd\.min\.js|claim\.js)"[^>]*><\/script>/);
  }
  assert.doesNotMatch(html, /\son[a-z]+=|\sstyle=|javascript:|<link\b|<iframe|<img/i);
  assert.doesNotMatch(html + js, /innerHTML|outerHTML|insertAdjacentHTML|document\.write|eval\(|localStorage/);
});

test('the page says what a person gets, first, and the technical details apart', () => {
  const claim = { kind: 0, amount: 5_950_000n, to: '0x' + 'a1'.repeat(20) };
  const got = { claim, id: 7n, token: '0x' + 'c0'.repeat(20), have: 2, need: 2 };
  assert.deepEqual(claimRows(got), [['You receive on Polygon', '5.95 USDC'], ['At this address', claim.to],
    ['It costs you', 'the Polygon gas']]);
  const details = claimDetails(got).flat().join(' ');
  for (const fact of ['7', got.token, '2 of the 2 needed']) assert.ok(details.includes(fact), fact);
  // a migration names where the money goes and what happens if the new vault does not take it
  const moved = claimRows({ ...got, claim: { ...claim, kind: 1, creditsTo: '0x' + '05'.repeat(32),
    fallbackTo: '0x' + 'b2'.repeat(20) } }).flat().join(' ');
  for (const fact of [claim.to, '0x' + '05'.repeat(32), '0x' + 'b2'.repeat(20), 'new vault']) {
    assert.ok(moved.includes(fact), fact);
  }
});

test('a withdrawal that is not ready says what to do', () => {
  assert.match(waitingText({ have: 0, need: 2, answered: 0 }), /No relayer has this withdrawal yet: check the number/);
  assert.match(waitingText({ have: 1, need: 2, answered: 2 }), /1 of 2 signatures.*few minutes/);
});

test('the page is short, and links the vault’s contract', () => {
  const text = html.replace(/\s+/g, ' ');
  assert.doesNotMatch(html, /<aside|look-alike/);
  assert.doesNotMatch(text.split('<h1>')[1].split('<form')[0], /signatures|queued|second transaction/);
  assert.match(text, /<details id="urgent" [^>]*hidden/);
  assert.match(js, /https:\/\/polygonscan\.com/);
});

test('the vendored ethers is the file of SHA256SUMS', () => {
  const [sum, name] = read('./vendor/SHA256SUMS').trim().split(/\s+/);
  assert.equal(name, 'ethers-6.13.4.umd.min.js');
  assert.equal(createHash('sha256').update(readFileSync(new URL('./vendor/' + name, import.meta.url))).digest('hex'), sum);
});
