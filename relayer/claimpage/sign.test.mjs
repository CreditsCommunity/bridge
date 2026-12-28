// Tests of the signing page: node --test relayer/claimpage/ (Node 20). No network, no dependency beyond the vendored
// ethers. testvectors/typed-data.json is what the relayer prints (Go test TestTypedDataOfTheSignPage).
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createHash } from 'node:crypto';

const read = (rel) => readFileSync(new URL(rel, import.meta.url), 'utf8');

new Function(read('./vendor/ethers-6.13.4.umd.min.js'))();
const { ethers } = globalThis;
const url = (source) => 'data:text/javascript;base64,' + Buffer.from(source).toString('base64');
const { readPageConfig, parseTypedData, signWith } = await import(url(read('./sign.js')));

const printed = JSON.parse(read('../../testvectors/typed-data.json'));
const v = JSON.parse(read('../../testvectors/bind.json'));
const vector = (name) => v.vectors.find((x) => x.name === name);
const key = (name) => new ethers.Wallet(v.keys.find((k) => k.name === name).privateKey);
const b58 = (hex) => ethers.encodeBase58(hex);
const REGISTRY = b58(vector('bind-apply').message.creditsContract);
const config = { chainId: 80002n, registry: REGISTRY };
const clone = (x) => JSON.parse(JSON.stringify(x));
const text = (name, change = () => {}) => {
  const d = clone(printed[name]);
  change(d);
  return JSON.stringify(d);
};

// a wallet that signs what eth_signTypedData_v4 is given, as MetaMask does
const walletOf = (signer, { chainId = 80002n, account = signer.address, asked = [] } = {}) => async (args) => {
  asked.push(args);
  if (args.method === 'eth_requestAccounts') return [account];
  if (args.method === 'eth_chainId') return '0x' + chainId.toString(16);
  assert.equal(args.method, 'eth_signTypedData_v4');
  const [who, json] = args.params;
  assert.equal(who, account);
  const d = JSON.parse(json);
  const { EIP712Domain, ...types } = d.types;
  return signer.signTypedData(d.domain, types, d.message);
};

test('every message the relayer prints is taken, and signed as the test vectors', async () => {
  for (const name of Object.keys(printed)) {
    const x = vector(name);
    const parsed = parseTypedData(JSON.stringify(printed[name], null, 2), config);
    const asked = [];
    const sig = await signWith({ request: walletOf(key('K1'), { asked }), parsed, config });
    assert.equal(sig, x.signatures.find((s) => s.key === 'K1').sig, name);
    const sent = JSON.parse(asked.at(-1).params[1]);
    assert.deepEqual(sent, printed[name]);
    assert.ok(!asked.some((a) => /sendTransaction|eth_sign$|personal_sign/.test(a.method)));
  }
});

test('the fields are said in words', () => {
  const m = vector('bind-apply').message;
  const p = parseTypedData(text('bind-apply'), config);
  const all = [p.summary, ...p.rows.flat()].join('\n');
  for (const want of [b58(m.nodeWallet), b58(m.csReturn), REGISTRY, ethers.getAddress(m.evmWallet),
    ethers.getAddress(m.evmSigner), 'Amoy', '80002', 'CS return wallet']) {
    assert.ok(all.includes(want), want);
  }
  assert.equal(p.wallet, m.evmWallet);
  const leave = parseTypedData(text('leave'), config);
  assert.match(leave.summary, /leave/);
  assert.equal(leave.wallet, null);
  assert.match(parseTypedData(text('bind-apply'), { chainId: 80002n, registry: null }).rows.flat().join('\n'),
    /not checked/);
});

test('anything else is refused', () => {
  const bad = {
    'not JSON': 'sign this please',
    'an array': '[]',
    'null': 'null',
    'a private key': key('K1').privateKey,
    'an extra field at the top': text('bind-apply', (d) => { d.note = 'x'; }),
    'no domain': text('bind-apply', (d) => { delete d.domain; }),
    'a permit': text('bind-apply', (d) => { d.primaryType = 'Permit'; d.types.Permit = d.types.Bind; delete d.types.Bind; }),
    'a vault message': JSON.stringify({ types: { EIP712Domain: [], Unpause: [] }, primaryType: 'Unpause',
      domain: {}, message: {} }),
    'primaryType of the prototype': text('bind-apply', (d) => { d.primaryType = 'constructor'; }),
    'another domain name': text('bind-apply', (d) => { d.domain.name = 'CreditsUsdcVault'; }),
    'another version': text('bind-apply', (d) => { d.domain.version = '2'; }),
    'a verifying contract': text('bind-apply', (d) => { d.domain.verifyingContract = '0x' + '11'.repeat(20); }),
    'a salt': text('bind-apply', (d) => { d.domain.salt = '0x' + '00'.repeat(32); }),
    'another chain': text('bind-apply', (d) => { d.domain.chainId = 1; d.message.chainId = '1'; }),
    'another chain in the domain alone': text('bind-apply', (d) => { d.domain.chainId = 1; }),
    'a chain id as text': text('bind-apply', (d) => { d.domain.chainId = '80002'; }),
    'chain of the message differs': text('bind-apply', (d) => { d.message.chainId = '137'; }),
    'another Registry': text('bind-apply', (d) => { d.message.creditsContract = '0x' + '22'.repeat(32); }),
    'an extra type': text('bind-apply', (d) => { d.types.Other = []; }),
    'an extra member': text('bind-apply', (d) => { d.types.Bind.push({ name: 'x', type: 'uint256' }); }),
    'members in another order': text('bind-apply', (d) => { d.types.Bind.reverse(); }),
    'a member of another type': text('bind-apply', (d) => { d.types.Bind[1].type = 'bytes32'; }),
    'a member with more': text('bind-apply', (d) => { d.types.Bind[0].internalType = 'x'; }),
    'another domain type': text('bind-apply', (d) => { d.types.EIP712Domain.pop(); }),
    'an extra message field': text('bind-apply', (d) => { d.message.amount = '1'; }),
    'a __proto__ field': text('bind-apply').replace('"message":{', '"message":{"__proto__":{},'),
    'a missing message field': text('bind-apply', (d) => { delete d.message.nonce; }),
    'a number for a string': text('bind-apply', (d) => { d.message.nonce = 0; }),
    'a nonce above uint64': text('bind-apply', (d) => { d.message.nonce = '18446744073709551616'; }),
    'a signed nonce': text('bind-apply', (d) => { d.message.nonce = '-1'; }),
    'a short address': text('bind-apply', (d) => { d.message.evmSigner = '0x1234'; }),
    'a zero wallet': text('bind-apply', (d) => { d.message.evmWallet = '0x' + '00'.repeat(20); }),
    'markup for a wallet': text('bind-apply', (d) => { d.message.nodeWallet = '<img src=x>'; }),
    'the wallet as signing key': text('bind-apply', (d) => { d.message.evmSigner = d.message.evmWallet; }),
    'a huge text': ' '.repeat(5000) + text('bind-apply'),
  };
  for (const [name, t] of Object.entries(bad)) {
    assert.throws(() => parseTypedData(t, config), (err) => {
      // nothing of what was pasted is said back
      return err.message.startsWith('This page does not sign that: ') && !err.message.includes('<img') && !err.message.includes(key('K1').privateKey);
    }, name);
  }
});

test('only the wallet the message names, on its chain, and a signature of that wallet', async () => {
  const parsed = parseTypedData(text('bind-apply'), config);
  const signs = (request) => signWith({ request, parsed, config });
  await assert.rejects(signs(walletOf(key('K2'))), /connect the wallet/i);
  await assert.rejects(signs(walletOf(key('K1'), { chainId: 1n })), /network/i);
  // a wallet that answers with another account's signature
  const lying = async (a) => (a.method === 'eth_signTypedData_v4'
    ? key('K2').signTypedData(printed['bind-apply'].domain, { Bind: printed['bind-apply'].types.Bind },
      printed['bind-apply'].message)
    : walletOf(key('K1'))(a));
  await assert.rejects(signs(lying), /signature/i);
  await assert.rejects(signs(async () => []), /account/i);
});

test('the configuration of the page', () => {
  const get = (m) => (name) => m[name] ?? '';
  assert.deepEqual(readPageConfig(get({ 'bridge-chain-id': '137', 'bridge-registry': REGISTRY })),
    { chainId: 137n, registry: REGISTRY });
  assert.deepEqual(readPageConfig(get({ 'bridge-chain-id': '80002' })), { chainId: 80002n, registry: null });
  for (const m of [{}, { 'bridge-chain-id': '0' }, { 'bridge-chain-id': '137', 'bridge-registry': 'x y' }]) {
    assert.throws(() => readPageConfig(get(m)), /configur/i);
  }
});

// --- the files

const html = read('./sign.html');
const js = read('./sign.js');

test('the page runs no inline script, asks no server and takes no text as HTML', () => {
  const csp = html.match(/http-equiv="Content-Security-Policy"\s+content="([^"]+)"/)[1];
  const rules = Object.fromEntries(csp.split(';').map((r) => r.trim().split(/\s+/)).map(([k, ...x]) => [k, x]));
  const style = html.match(/<style>([\s\S]*?)<\/style>/)[1];
  assert.deepEqual(rules['default-src'], ["'none'"]);
  assert.deepEqual(rules['script-src'], ["'self'"]);
  assert.deepEqual(rules['connect-src'], ["'none'"]);
  assert.deepEqual(rules['base-uri'], ["'none'"]);
  assert.deepEqual(rules['form-action'], ["'none'"]);
  assert.deepEqual(rules['style-src'], [`'sha256-${createHash('sha256').update(style).digest('base64')}'`]);
  assert.equal(html.match(/<script[^>]*>[^<]+<\/script>/), null);
  assert.equal(html.match(/\son\w+=/), null);
  assert.deepEqual([...html.matchAll(/<script[^>]*src="([^"]+)"/g)].map((x) => x[1]),
    ['vendor/ethers-6.13.4.umd.min.js', 'sign.js']);
  assert.doesNotMatch(html + js, /innerHTML|outerHTML|insertAdjacentHTML|document\.write|eval\(|localStorage/);
  assert.doesNotMatch(js, /fetch\(|XMLHttpRequest|WebSocket|sendBeacon|sendTransaction|^import /m);
  assert.match(html, /private key or recovery phrase/);
});

test('the signing page starts only on its own page', async () => {
  globalThis.document = { getElementById: () => null };
  try {
    await import(url(js + '\n// again'));
  } finally {
    delete globalThis.document;
  }
});

test('the page: check, sign, copy; editing the text takes the signature away', async () => {
  const node = (tag) => {
    const e = {
      tag, children: [], listeners: {}, textContent: '', className: '', value: '', hidden: false, disabled: false,
      append: (...c) => e.children.push(...c),
      replaceChildren: (...c) => { e.children = c; },
      addEventListener: (k, f) => { e.listeners[k] = f; },
    };
    return e;
  };
  const ids = Object.fromEntries(['status', 'about', 'paste', 'typed', 'check', 'review', 'summary', 'fields', 'sign',
    'done', 'signature', 'copy'].map((i) => [i, node(i)]));
  ids.review.hidden = ids.done.hidden = true;
  const meta = { 'bridge-chain-id': '80002', 'bridge-registry': REGISTRY };
  const copied = [];
  const was = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
  globalThis.window = { ethereum: { request: walletOf(key('K1')), on: () => {} } };
  globalThis.window.top = globalThis.window.self = globalThis.window;
  Object.defineProperty(globalThis, 'navigator', { configurable: true,
    value: { clipboard: { writeText: async (s) => { copied.push(s); } } } });
  globalThis.document = {
    getElementById: (i) => ids[i] ?? null,
    createElement: node,
    querySelector: (q) => ({ content: meta[q.match(/name="([^"]+)"/)[1]] ?? '' }),
  };
  try {
    await import(url(js + '\n// boot'));
    const check = () => ids.paste.listeners.submit({ preventDefault() {} });
    ids.typed.value = 'nonsense';
    check();
    assert.equal(ids.review.hidden, true);
    assert.equal(ids.status.className, 'error');
    ids.typed.value = text('bind-apply');
    check();
    assert.equal(ids.review.hidden, false);
    assert.ok(ids.fields.children.map((c) => c.textContent).includes(b58(vector('bind-apply').message.csReturn)));
    await ids.sign.listeners.click();
    assert.equal(ids.done.hidden, false);
    const sig = vector('bind-apply').signatures.find((s) => s.key === 'K1').sig;
    assert.equal(ids.signature.value, sig);
    await ids.copy.listeners.click();
    assert.deepEqual(copied, [sig]);
    ids.typed.listeners.input();
    assert.equal(ids.review.hidden, true);
    assert.equal(ids.done.hidden, true);
    assert.equal(ids.signature.value, '');
    // a signature that comes late, after the text changed, is dropped
    check();
    const late = ids.sign.listeners.click();
    ids.typed.listeners.input();
    await late;
    assert.equal(ids.done.hidden, true);
    assert.equal(ids.signature.value, '');
  } finally {
    delete globalThis.window;
    delete globalThis.document;
    if (was) Object.defineProperty(globalThis, 'navigator', was);
    else delete globalThis.navigator;
  }
});
