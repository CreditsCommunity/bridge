// Tests of the parked-balance page: node --test relayer/claimpage/ (Node 20). No network, no dependency beyond the
// vendored ethers.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createHash } from 'node:crypto';

const read = (rel) => readFileSync(new URL(rel, import.meta.url), 'utf8');

// as in the browser: the UMD build sets the global, the modules read it
new Function(read('./vendor/ethers-6.13.4.umd.min.js'))();
const { ethers } = globalThis;
const url = (source) => 'data:text/javascript;base64,' + Buffer.from(source).toString('base64');
const claimURL = url(read('./claim.js'));
const page = await import(url(read('./parked.js').replace("'./claim.js'", JSON.stringify(claimURL))));
const {
  keyOf, indexPart, parkedRoot, parkedPath, checkHead, checkPart, checkList, readParkedConfig, lookupParked,
  callArgs, resultText, MAX_PART_BYTES,
} = page;

const v = JSON.parse(read('../../testvectors/parking.json'));
const rows = v.rows.map((r) => ({ wallet: r.wallet, amount: r.amount }));
const ZERO = new Uint8Array(32);

// --- the tree

test('the root of the vector rows, and the paths of its two take-backs', () => {
  assert.equal(parkedRoot(rows, []), v.root);
  const [first, second] = v.proofs;
  assert.equal(parkedPath(rows, [], Number(first.index)), first.path);
  assert.equal(first.rootBefore, v.root);
  assert.equal(parkedRoot(rows, [Number(first.index)]), first.rootAfter);
  assert.equal(parkedPath(rows, [Number(first.index)], Number(second.index)), second.path);
  assert.equal(parkedPath(rows, [], Number(second.index)), v.stalePath);
  assert.notEqual(v.stalePath, second.path);
  assert.equal(parkedRoot(rows, [Number(first.index), Number(second.index)]), second.rootAfter);
});

test('a wallet and its part of the index', () => {
  for (const r of v.rows.slice(0, 20)) {
    assert.equal(ethers.hexlify(keyOf(r.wallet)), r.key);
    assert.equal(indexPart(keyOf(r.wallet)), r.key.slice(2, 5));
  }
  assert.deepEqual(keyOf('1'.repeat(32)), ZERO);
  for (const bad of ['', 'abc', 'O'.repeat(43), '<b>x</b>', 'z'.repeat(60), '1'.repeat(33), ' ' + rows[0].wallet,
    7, null]) {
    assert.throws(() => keyOf(bad), /wallet/, String(bad));
  }
});

// --- relayers

const REGISTRY = '4vJ9JU1bJJE96FWSJKvHsmmFADCg4gpZQff4P3bkLKi';
const config = { chainId: 80002n, registry: REGISTRY, token: null };
const ROOT = 'https://own.example/';
const TREE = `80002/${REGISTRY}/`;
const owner = rows[7].wallet; // the vector's first take-back
const partName = (wallet) => indexPart(keyOf(wallet));

// a relayer's tree: the head, the parts of the wallets in `entries`, and the lists
const tree = ({ buckets = [[0, 0]], entries = { [owner]: [[0, 7]] }, lists = { 0: listFile() } } = {}) => {
  const files = { 'parked/index.json': { parts: 4096, buckets } };
  const parts = {};
  for (const [wallet, at] of Object.entries(entries)) (parts[partName(wallet)] ??= {})[wallet] = at;
  for (const [name, wallets] of Object.entries(parts)) files[`parked/index/${name}.json`] = { wallets };
  for (const [b, f] of Object.entries(lists)) files[`parked/${b}.json`] = f;
  return files;
};

function listFile({ bucket = 0, list = rows, taken = [], root } = {}) {
  return { bucket, rows: list, taken, root: root ?? parkedRoot(list, taken) };
}

// relayer n at https://rN.example/, named in this server's relayers.json
const world = (...trees) => {
  const asked = [];
  const relayers = trees.map((_, i) => ({ id: i + 1, signer: '0x' + '0'.repeat(40), url: `https://r${i + 1}.example` }));
  const files = { [`${ROOT}${TREE}relayers.json`]: { relayers, t: 2, u: 2 } };
  trees.forEach((t, i) => {
    for (const [name, body] of Object.entries(t ?? {})) files[`https://r${i + 1}.example/${TREE}${name}`] = body;
  });
  const fetch = async (u) => {
    asked.push(String(u));
    const host = new URL(u).host;
    const n = host.match(/^r(\d+)\./)?.[1];
    if (n && trees[n - 1] === null) throw new Error('connection refused');
    const body = files[String(u)];
    if (body === undefined) return new Response('no', { status: 404 });
    if (typeof body === 'number') return new Response('broken', { status: body });
    return new Response(typeof body === 'string' ? body : JSON.stringify(body));
  };
  return { fetch, asked, files };
};

const look = (w, wallet = owner) => lookupParked({ config, wallet, root: ROOT, fetch: w.fetch });
const R = (n) => `https://r${n}.example/${TREE}`;

test('a parked balance: the six arguments of unpark, proved by the list of two relayers', async () => {
  const got = await look(world(tree(), tree()));
  assert.equal(got.state, 'found');
  assert.equal(got.leaves.length, 1);
  const [leaf] = got.leaves;
  assert.equal(leaf.status, 'offered');
  assert.deepEqual(callArgs(owner, leaf), [['owner', owner], ['bucket', '0'], ['index', '7'],
    ['amount', v.proofs[0].amount], ['path', v.proofs[0].path], ['to', '']]);
  assert.equal(got.total, v.proofs[0].amount);
  assert.match(resultText(got), new RegExp(`Parked: ${v.proofs[0].amount.replace('.', '\\.')} csUSDC\\. It is yours; `
    + 'take it back with this call\\.'));
});

test('one relayer alone never gives the arguments', async () => {
  const got = await look(world(tree(), null));
  assert.equal(got.state, 'unconfirmed');
  assert.equal(got.leaves[0].status, 'unconfirmed');
  assert.equal(got.leaves[0].path, undefined);
  assert.deepEqual(got.silent, [R(2)]);
  assert.throws(() => callArgs(owner, got.leaves[0]), /confirmed/);
  assert.match(resultText(got), /not confirmed/);
});

test('one relayer under two names is one relayer', async () => {
  const w = world(tree(), tree());
  const list = w.files[`${ROOT}${TREE}relayers.json`];
  list.relayers = [{ id: 1, url: 'https://r1.example' }, { id: 1, url: 'https://r2.example' }];
  assert.equal((await look(w)).state, 'unconfirmed');
  list.relayers = [{ id: 1, url: 'https://r1.example' }, { id: 2, url: 'https://r1.example/' }];
  assert.equal((await look(w)).state, 'unconfirmed');
});

test('this server is asked only if relayers.json names no relayer, and alone it confirms nothing', async () => {
  const w = world(tree(), tree());
  await look(w);
  assert.ok(!w.asked.some((u) => u.startsWith(`${ROOT}${TREE}parked/`)));
  delete w.files[`${ROOT}${TREE}relayers.json`];
  for (const [name, body] of Object.entries(tree())) w.files[`${ROOT}${TREE}${name}`] = body;
  const got = await look(w);
  assert.equal(got.state, 'unconfirmed');
});

test('two parked amounts of one wallet are both offered, each with its own call', async () => {
  const other = v.rows.map((r) => ({ wallet: r.wallet, amount: r.amount === '0.777777' ? '0.777776' : r.amount }));
  const two = () => tree({ buckets: [[0, 1]], entries: { [owner]: [[0, 7], [1, 7]] },
    lists: { 0: listFile(), 1: listFile({ bucket: 1, list: other }) } });
  const got = await look(world(two(), two()));
  assert.equal(got.state, 'found');
  assert.deepEqual(got.leaves.map((l) => [l.bucket, l.index, l.status]), [[0, 7, 'offered'], [1, 7, 'offered']]);
  assert.equal(got.total, '0.302520');
  assert.equal(got.leaves[1].path, parkedPath(other, [], 7));
  assert.match(resultText(got), /Parked: 0\.302520 csUSDC\. It is yours; take it back with these calls\./);
});

test('one already taken is said taken, and gets no arguments', async () => {
  const t = () => tree({ lists: { 0: listFile({ taken: [7] }) } }); // the index still lists it
  const got = await look(world(t(), t()));
  assert.equal(got.state, 'taken');
  assert.equal(got.leaves[0].status, 'taken');
  assert.equal(got.leaves[0].path, undefined);
  assert.match(resultText(got), /already taken back/);
});

test('a list another take-back changed gives the new path; the older pair alone gives the older one', async () => {
  const second = v.proofs[1];
  const at = { entries: { [second.wallet]: [[0, 200]] } };
  const stale = () => tree(at);
  const fresh = () => tree({ ...at, lists: { 0: listFile({ taken: [7] }) } });
  const got = await look(world(stale(), fresh(), fresh()), second.wallet);
  assert.equal(got.leaves[0].status, 'offered');
  assert.equal(got.leaves[0].path, second.path);
  assert.deepEqual(got.leaves[0].differ, [R(1)]);
  assert.equal((await look(world(stale(), stale(), fresh()), second.wallet)).leaves[0].path, v.stalePath);
  // two confirmed lists: the one with more taken is the newer
  const both = await look(world(stale(), stale(), fresh(), fresh()), second.wallet);
  assert.equal(both.leaves[0].path, second.path);
});

test('a leaf two relayers prove is offered though others say it was taken, and that is said', async () => {
  const taken = () => tree({ lists: { 0: listFile({ taken: [7] }) } });
  const got = await look(world(tree(), tree(), taken(), taken()));
  assert.equal(got.leaves[0].status, 'offered');
  assert.equal(got.leaves[0].disputed, true);
});

// --- a hostile relayer

const bad = {
  'a wrong amount under the true root': listFile({ list: rows.map((r, i) => (i === 7 ? { ...r, amount: '0.999999' } : r)),
    root: v.root }),
  'a wrong order': listFile({ list: [...rows.slice(0, 7), rows[8], rows[7], ...rows.slice(9)] }),
  'HTML in a wallet name': listFile({ list: rows.map((r, i) => (i === 3 ? { ...r, wallet: '<img src=x>' } : r)),
    root: v.root }),
  'a row too few': { bucket: 0, rows: rows.slice(1), taken: [], root: v.root },
  'another bucket': { ...listFile(), bucket: 1 },
  'taken out of order': { bucket: 0, rows, taken: [8, 7], root: v.root },
  'a blank row that is not taken': { ...listFile(), rows: rows.map((r, i) => (i ? r : { wallet: '', amount: '' })) },
};

for (const [what, list] of Object.entries(bad)) {
  test(`a relayer that gives ${what} is never believed`, async () => {
    const lying = () => tree({ lists: { 0: list } });
    const alone = await look(world(tree(), lying(), lying()));
    assert.equal(alone.leaves[0].status, 'unconfirmed', 'two liars with the same bad list confirm nothing');
    const got = await look(world(tree(), tree(), lying()));
    assert.equal(got.leaves[0].status, 'offered');
    assert.equal(got.leaves[0].amount, v.proofs[0].amount);
    assert.deepEqual(got.leaves[0].differ, [R(3)]);
    assert.doesNotMatch(JSON.stringify(got) + resultText(got), /<img/);
  });
}

test('a relayer that computes its own root for a wrong amount counts alone', async () => {
  const lie = listFile({ list: rows.map((r, i) => (i === 7 ? { ...r, amount: '0.999999' } : r)) });
  const got = await look(world(tree(), tree(), tree({ lists: { 0: lie } })));
  assert.equal(got.leaves[0].amount, v.proofs[0].amount);
  assert.deepEqual(got.leaves[0].differ, [R(3)]);
});

test('the form of the head, a part and a list', () => {
  assert.deepEqual(checkHead({ parts: 4096, buckets: [[0, 2], [4, 4]] }), [[0, 2], [4, 4]]);
  for (const h of [null, [], 'x', {}, { parts: 16, buckets: [] }, { parts: 4096, buckets: {} },
    { parts: 4096, buckets: [[1, 0]] }, { parts: 4096, buckets: [[0, 2], [2, 3]] },
    { parts: 4096, buckets: [[0, 8192]] }, { parts: 4096, buckets: [[0, 1.5]] },
    { parts: 4096, buckets: [['0', '1']] }, { parts: 4096, buckets: [[0]] },
    { parts: 4096, buckets: Array.from({ length: 8193 }, () => [0, 0]) }]) {
    assert.throws(() => checkHead(h), undefined, JSON.stringify(h)?.slice(0, 80));
  }
  assert.deepEqual(checkPart({ wallets: {} }, owner), []);
  assert.deepEqual(checkPart({ wallets: { [owner]: [[1, 7]] } }, owner), [[1, 7]]);
  for (const p of [null, {}, { wallets: [] }, { wallets: { [owner]: {} } }, { wallets: { [owner]: [[0]] } },
    { wallets: { [owner]: [[0, 256]] } }, { wallets: { [owner]: [[8192, 0]] } }, { wallets: { [owner]: [['0', 0]] } },
    { wallets: { [owner]: Array.from({ length: 8193 }, () => [0, 0]) } }]) {
    assert.throws(() => checkPart(p, owner), undefined, JSON.stringify(p)?.slice(0, 80));
  }
  // nothing is read off the prototype
  assert.deepEqual(checkPart({ wallets: {} }, 'constructor'), []);
  assert.throws(() => checkList({ ...listFile(), root: 'x' }, 0));
  assert.throws(() => checkList(listFile(), 1));
});

test('a list of another form is refused, whatever root it states', () => {
  const at = (i, over) => rows.map((r, j) => (j === i ? { ...r, ...over } : r));
  assert.equal(checkList(listFile(), 0).root, v.root);
  const f = listFile();
  for (const [what, list] of Object.entries({
    'a blank row not taken': { ...f, rows: at(0, { wallet: '', amount: '' }) },
    'taken descending': { ...f, taken: [8, 7] },
    'taken twice': { ...f, taken: [7, 7] },
    'taken out of the bucket': { ...f, taken: [256] },
    'a row too few': { ...f, rows: rows.slice(1) },
    'a row too many': { ...f, rows: [...rows, rows[255]] },
    'an amount of 1 csUSDC or more': { ...f, rows: at(0, { amount: '1.000001' }) },
    'no amount': { ...f, rows: at(0, { amount: '0.000000' }) },
    'a number for an amount': { ...f, rows: at(0, { amount: 0.5 }) },
  })) {
    assert.throws(() => checkList(list, 0), /bad /, what);
  }
});

test('a wallet with many entries: those two relayers name come first, and it is said when not all are shown', async () => {
  const many = Array.from({ length: 100 }, (_, i) => [i + 1, 0]);
  const honest = tree();
  const lying = tree({ entries: { [owner]: many }, buckets: [[0, 100]] });
  const got = await look(world(honest, honest, lying));
  assert.equal(got.leaves.find((l) => l.bucket === 0).status, 'offered');
  assert.ok(got.leaves.length <= 64);
  assert.equal(got.left, 101 - got.leaves.length);
  assert.match(resultText(got), /not all/);
});

test('a part larger than the limit is no answer', async () => {
  const t = tree();
  t[`parked/index/${partName(owner)}.json`] = JSON.stringify(t[`parked/index/${partName(owner)}.json`])
    + ' '.repeat(MAX_PART_BYTES);
  const got = await look(world(t, t));
  assert.equal(got.state, 'unknown');
  assert.deepEqual(got.silent, [R(1), R(2)]);
});

// --- nothing parked

const stranger = v.rows[3].wallet;
const nothing = (o) => tree({ entries: {}, lists: {}, ...o });

test('nothing parked: two relayers that serve the same buckets say so', async () => {
  for (const pair of [[nothing(), nothing()], [tree(), tree()]]) {
    const got = await look(world(...pair), stranger);
    assert.equal(got.state, 'none');
    assert.deepEqual(got.leaves, []);
    assert.match(resultText(got), /Nothing parked/);
  }
});

test('otherwise it is not known yet, and the relayers that did not answer are named', async () => {
  const cases = {
    'one relayer': [nothing(), null],
    'no head': [nothing(), {}],
    'a broken part': [nothing(), { ...nothing(), [`parked/index/${partName(stranger)}.json`]: 500 }],
    'a broken head': [nothing(), { 'parked/index.json': 'not JSON' }],
    'other buckets': [nothing(), nothing({ buckets: [[0, 1]] })],
    'a gap': [nothing({ buckets: [[0, 0], [2, 3]] }), nothing({ buckets: [[0, 0], [2, 3]] })],
    'not from the first bucket': [nothing({ buckets: [[1, 3]] }), nothing({ buckets: [[1, 3]] })],
    'a third serves more': [nothing(), nothing(), nothing({ buckets: [[0, 5]] })],
  };
  for (const [what, trees] of Object.entries(cases)) {
    const got = await look(world(...trees), stranger);
    assert.equal(got.state, 'unknown', what);
    assert.match(resultText(got), /not known yet/, what);
    assert.doesNotMatch(resultText(got), /Nothing parked/, what);
  }
  const got = await look(world(nothing(), null, {}), stranger);
  assert.deepEqual(got.silent, [R(2), R(3)]);
  assert.ok(resultText(got).includes(R(2)) && resultText(got).includes(R(3)));
});

test('a relayer that serves no bucket yet, and another, agree', async () => {
  const got = await look(world(nothing({ buckets: [] }), nothing({ buckets: [] })), stranger);
  assert.equal(got.state, 'none');
});

test('an entry of one relayer that two lists disprove does not hide that nothing is parked', async () => {
  const lying = tree({ entries: { [stranger]: [[0, 7]] } });
  const got = await look(world(tree({ entries: {} }), tree({ entries: {} }), lying), stranger);
  assert.equal(got.state, 'none');
});

test('the wallet is checked before anything is asked', async () => {
  const w = world(tree(), tree());
  await assert.rejects(look(w, '<script>'), /wallet/);
  assert.equal(w.asked.length, 0);
});

// --- configuration and the page itself

test('the configuration is the page’s own and is checked', () => {
  const get = (m) => (n) => m[n] ?? '';
  const good = { 'bridge-chain-id': '137', 'bridge-registry': REGISTRY };
  assert.deepEqual(readParkedConfig(get(good)), { chainId: 137n, registry: REGISTRY, token: null });
  const token = rows[0].wallet;
  assert.equal(readParkedConfig(get({ ...good, 'bridge-token': token })).token, token);
  for (const m of [{}, { ...good, 'bridge-registry': '' }, { ...good, 'bridge-chain-id': '0' },
    { ...good, 'bridge-token': '<b>' }]) {
    assert.throws(() => readParkedConfig(get(m)), /not configured/);
  }
});

const html = read('./parked.html');
const js = read('./parked.js');

test('strict content security policy, nothing inline, nothing from a third party', () => {
  const csp = html.match(/http-equiv="Content-Security-Policy"\s+content="([^"]+)"/)[1];
  const rules = Object.fromEntries(csp.split(';').map((r) => r.trim().split(/\s+/)).map(([k, ...x]) => [k, x]));
  assert.deepEqual(rules['default-src'], ["'none'"]);
  assert.deepEqual(rules['script-src'], ["'self'"]);
  assert.deepEqual(rules['connect-src'], ["'self'", 'https:']);
  assert.deepEqual(rules['base-uri'], ["'none'"]);
  assert.deepEqual(rules['form-action'], ["'none'"]);
  const style = html.match(/<style>([\s\S]*?)<\/style>/)[1];
  assert.deepEqual(rules['style-src'], [`'sha256-${createHash('sha256').update(style).digest('base64')}'`]);
  for (const tag of html.match(/<script\b[^>]*>[\s\S]*?<\/script>/g)) {
    assert.match(tag, /<script[^>]*\ssrc="(vendor\/ethers-6\.13\.4\.umd\.min\.js|parked\.js)"[^>]*><\/script>/);
  }
  assert.match(html, /name="viewport"/);
  assert.doesNotMatch(html, /\son[a-z]+=|\sstyle=|javascript:|<link\b|<iframe|<img/i);
  assert.doesNotMatch(html + js, /innerHTML|outerHTML|insertAdjacentHTML|document\.write|eval\(|localStorage/);
});

test('the page says what the call costs and does, and names no executor limit', () => {
  const text = html.replace(/\s+/g, ' ');
  assert.match(text, /one Credits fee/);
  assert.match(text, /Any wallet may make the call/);
  assert.match(text, /goes to the owner/);
  assert.match(text, /below 1 csUSDC may be parked again while Token is nearly full/);
  assert.doesNotMatch(html + js, /22[ ,.]?000|21[ ,.]?744|HOLDER_CAP/);
});

test('the two pages link to each other', () => {
  assert.match(read('./index.html'), /href="parked\.html"/);
  assert.match(html, /href="(index\.html|\.\/)"/);
});

test('the claim page starts only on its own page', async () => {
  globalThis.document = { getElementById: () => null };
  try {
    await import(url(read('./claim.js') + '\n// again'));
  } finally {
    delete globalThis.document;
  }
});

// --- the page in a small document: what the handlers do

test('the page shows the calls as text, with copy buttons, and computes them again', async () => {
  const made = [];
  const node = (tag) => {
    const e = {
      tag, children: [], attrs: {}, listeners: {}, textContent: '', className: '', value: '', hidden: false,
      disabled: false,
      append: (...c) => e.children.push(...c),
      replaceChildren: (...c) => { e.children = c; },
      setAttribute: (k, x) => { e.attrs[k] = x; },
      addEventListener: (k, f) => { e.listeners[k] = f; },
    };
    made.push(e);
    return e;
  };
  const ids = Object.fromEntries(['status', 'wallet', 'lookup', 'check', 'result', 'calls', 'about']
    .map((i) => [i, node(i)]));
  const meta = { 'bridge-chain-id': '80002', 'bridge-registry': REGISTRY };
  const w = world(tree(), tree());
  const copied = [];
  const was = { fetch: globalThis.fetch, navigator: Object.getOwnPropertyDescriptor(globalThis, 'navigator') };
  globalThis.window = { top: null };
  globalThis.window.top = globalThis.window.self = globalThis.window;
  globalThis.location = { href: ROOT + 'claim/parked.html', search: '' };
  globalThis.fetch = w.fetch;
  Object.defineProperty(globalThis, 'navigator', { configurable: true,
    value: { clipboard: { writeText: async (s) => { copied.push(s); } } } });
  globalThis.document = {
    getElementById: (i) => ids[i] ?? null,
    createElement: node,
    querySelector: (q) => ({ content: meta[q.match(/name="([^"]+)"/)[1]] ?? '' }),
  };
  try {
    await import(url(read('./parked.js').replace("'./claim.js'", JSON.stringify(claimURL)) + '\n// boot'));
    ids.wallet.value = ` ${owner} `;
    await ids.lookup.listeners.submit({ preventDefault() {} });
    const all = (e) => [e, ...e.children.flatMap(all)];
    const text = () => all(ids.calls).map((e) => e.textContent).join(' | ');
    assert.match(ids.status.textContent, /It is yours; take it back with this call/);
    assert.ok(text().includes(v.proofs[0].path));
    assert.match(text(), /makes this path stale/);
    const copy = all(ids.calls).filter((e) => e.tag === 'button' && e.textContent === 'Copy');
    assert.equal(copy.length, 6);
    for (const c of copy) await c.listeners.click();
    assert.deepEqual(copied, ['' + owner, '0', '7', v.proofs[0].amount, v.proofs[0].path, '']);
    const again = all(ids.calls).find((e) => e.textContent === 'Compute it again');
    const before = w.asked.length;
    await again.listeners.click();
    assert.ok(w.asked.length > before);
    // a late answer of an older lookup is dropped
    const late = ids.lookup.listeners.submit({ preventDefault() {} });
    ids.wallet.listeners.input();
    await late;
    assert.equal(ids.result.hidden, true);
    assert.equal(ids.status.textContent, '');
    // typing another wallet takes the old answer away
    await ids.lookup.listeners.submit({ preventDefault() {} });
    ids.wallet.listeners.input();
    assert.equal(ids.result.hidden, true);
    assert.equal(ids.status.textContent, '');
  } finally {
    delete globalThis.window;
    delete globalThis.document;
    delete globalThis.location;
    globalThis.fetch = was.fetch;
    if (was.navigator) Object.defineProperty(globalThis, 'navigator', was.navigator); // Node 20 has none
    else delete globalThis.navigator;
  }
});
