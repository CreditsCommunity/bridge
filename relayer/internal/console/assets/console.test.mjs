// Tests of the console's page script: node --test relayer/internal/console/assets/ (Node 20). No network.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const source = readFileSync(new URL('./console.js', import.meta.url), 'utf8');
const { confirmText, requestTypedSignature, resultText, post, signIn } =
  await import('data:text/javascript;base64,' + Buffer.from(source).toString('base64'));

const SIGNER = '0xAbCd000000000000000000000000000000000001';
const typed = { domain: { name: 'x' }, message: { nonce: '18446744073709551615' } };
const plan = { ID: 'p1', Op: { Kind: 'leave' }, ExpectedSigner: SIGNER, TypedData: typed };

function wallet(account) {
  const calls = [];
  return {
    calls,
    request: async (r) => {
      calls.push(r);
      return r.method === 'eth_requestAccounts' ? [account] : '0xsig';
    },
  };
}

test('the typed data is signed with eth_signTypedData_v4 by the expected account', async () => {
  const eth = wallet(SIGNER.toLowerCase());
  assert.equal(await requestTypedSignature(eth, plan), '0xsig');
  assert.deepEqual(eth.calls.map((c) => c.method), ['eth_requestAccounts', 'eth_signTypedData_v4']);
  assert.equal(eth.calls[1].params[0], SIGNER.toLowerCase());
  assert.equal(eth.calls[1].params[1], JSON.stringify(typed));
});

test('a wrong account is refused before signing', async () => {
  for (const account of ['0x0000000000000000000000000000000000000002', undefined]) {
    const eth = wallet(account);
    await assert.rejects(requestTypedSignature(eth, plan), new RegExp(SIGNER));
    assert.deepEqual(eth.calls.map((c) => c.method), ['eth_requestAccounts']);
  }
  await assert.rejects(requestTypedSignature(undefined, plan), /no wallet/i);
  await assert.rejects(requestTypedSignature(wallet(SIGNER), { ...plan, TypedData: undefined }), /nothing to sign/i);
});

test('the confirm text lists every call, warning, published message and override', () => {
  const text = confirmText({
    ID: 'p1',
    Op: { Kind: 'unpause', Unfounded: true, Replace: true, GiveUpEpoch: true, NoWalletSig: true },
    Summary: 'unpause both',
    Calls: [
      { Chain: 'Credits', Contract: 'Token', Method: 'unpause', Args: ['1', '2'], MaxFee: '0.1' },
      { Chain: 'Polygon', Contract: 'Vault', Method: 'unpause', Args: null, MaxFee: '' },
    ],
    Warnings: ['first warning', 'second\nproceed? yes‮'],
    Published: ['member 0x1 signed another'],
    ExpectedSigner: SIGNER,
  });
  for (const want of ['unpause both', 'Credits Token.unpause(1, 2), max fee 0.1 CS', 'Polygon Vault.unpause()',
    'WARNING: first warning', 'WARNING: second proceed? yes', 'member 0x1 signed another', 'unfounded', 'replace',
    'give-up-epoch', 'no-wallet-sig', SIGNER]) {
    assert.ok(text.includes(want), `no "${want}" in\n${text}`);
  }
  assert.ok(!text.includes('‮'));
  assert.ok(!text.split('\n').some((l) => l.startsWith('proceed?')), 'a warning posed as a line of its own');
  assert.ok(!confirmText({ Op: { Kind: 'leave' }, Summary: 's' }).includes('OVERRIDE'));
});

test('the result says what became of each call', () => {
  const text = resultText({
    Sent: [{ Contract: 'Token', Method: 'pause', Outcome: 'unknown', Detail: 'timeout' }],
    Refusal: { Message: 'no', Prefix: 'x' }, Requeued: 3, Note: 'read the chain',
  }, { Op: { Kind: 'resend' } });
  for (const want of ['Token.pause: unknown timeout', 'refused by the contract: no', 'reason word: x',
    '3 certificates queued again', 'read the chain']) {
    assert.ok(text.includes(want), text);
  }
});

// a tab's storage, and a console that records what it is sent
const tab = (start = {}) => {
  const m = new Map(Object.entries(start));
  return { getItem: (k) => m.get(k) ?? null, setItem: (k, v) => m.set(k, v), removeItem: (k) => m.delete(k), m };
};
const console_ = (status, body) => {
  const calls = [];
  const send = async (path, init) => {
    calls.push({ path, ...init });
    return { ok: status < 300, status, json: async () => body };
  };
  return { calls, send };
};

test('a change carries the secret of the tab, and a tab without one sends nothing', async () => {
  const c = console_(200, { ID: 'p1' });
  await assert.rejects(post(c.send, tab(), '/api/prepare', {}), (e) => e.needToken === true);
  assert.equal(c.calls.length, 0);
  await post(c.send, tab({ 'console-secret': 'abc' }), '/api/prepare', { Kind: 'x' });
  assert.equal(c.calls[0].headers['X-Console-Secret'], 'abc');
  assert.ok(!c.calls[0].path.includes('abc') && !c.calls[0].body.includes('abc'));
});

test('a refused secret is dropped and the token asked for again', async () => {
  for (const status of [401, 403]) {
    const storage = tab({ 'console-secret': 'old' });
    await assert.rejects(post(console_(status, { Error: 'no' }).send, storage, '/api/prepare', {}),
      (e) => e.needToken === true);
    assert.equal(storage.getItem('console-secret'), null);
  }
});

test('signing in keeps the secret in the tab\'s storage only', async () => {
  const c = console_(200, { Secret: 's3cr3t' });
  const storage = tab();
  await signIn(c.send, storage, 'the token');
  assert.equal(storage.getItem('console-secret'), 's3cr3t');
  assert.equal(c.calls[0].path, '/login');
  assert.equal(c.calls[0].headers.Accept, 'application/json');
  assert.ok(String(c.calls[0].body).includes('token=the+token'));
  await assert.rejects(signIn(console_(401, { Error: 'not the token' }).send, tab(), 'x'), /not the token/);
  assert.ok(!source.includes('localStorage') && !source.includes('document.cookie'));
});
