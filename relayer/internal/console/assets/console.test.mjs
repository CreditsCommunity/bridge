// Tests of the console's page script: node --test relayer/internal/console/assets/ (Node 20). No network.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createHash, createHmac } from 'node:crypto';

const source = readFileSync(new URL('./console.js', import.meta.url), 'utf8');
const { confirmText, requestTypedSignature, resultText, post, signIn, ownPage, NOT_OURS } =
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

const SECRET = 'ab'.repeat(32);
const mac = (...parts) => createHmac('sha256', SECRET).update(parts.join('\n')).digest('hex');
const sha = (data) => createHash('sha256').update(data).digest('hex');

// the console itself, or (sign false) a program that took its port
const genuine = (status, body, sign = true) => {
  const calls = [];
  const send = async (path, init) => {
    calls.push({ path, ...init });
    const bytes = new TextEncoder().encode(body);
    let proof = null;
    if (sign) {
      proof = init.method === 'POST'
        ? mac('response', init.headers['X-Console-Nonce'], String(status), sha(bytes))
        : `${'0'.repeat(64)},${mac('page', path, init.headers['X-Console-Challenge'], sha(bytes))}`;
    }
    return { ok: status < 300, status, headers: { get: () => proof }, arrayBuffer: async () => bytes.buffer };
  };
  return { calls, send };
};

test('a change is signed with the tab\'s secret, which is never sent', async () => {
  const c = genuine(200, '{"ID":"p1"}');
  await assert.rejects(post(c.send, tab(), '/api/prepare', {}), (e) => e.needToken === true);
  assert.equal(c.calls.length, 0);
  assert.deepEqual(await post(c.send, tab({ 'console-secret': SECRET }), '/api/prepare', { Kind: 'x' }), { ID: 'p1' });
  const sent = c.calls[0];
  assert.equal(sent.headers['X-Console-Proof'],
    mac('request', '/api/prepare', sent.headers['X-Console-Nonce'], sha(sent.body)));
  assert.match(sent.headers['X-Console-Nonce'], /^[0-9a-f]{32}$/);
  assert.ok(!JSON.stringify(sent).includes(SECRET));
  await post(c.send, tab({ 'console-secret': SECRET }), '/api/prepare', { Kind: 'x' });
  assert.notEqual(c.calls[1].headers['X-Console-Nonce'], sent.headers['X-Console-Nonce']);
});

// whatever its status, an unsigned answer is not acted on: a program that took the port must not get the token typed
test('an unsigned answer leaves the secret and shows the page\'s own text only', async () => {
  const hostile = '{"Error":"give the token again here","Secret":"x","ID":"p1"}';
  for (const status of [200, 401, 403, 500]) {
    for (const call of [
      (send, storage) => post(send, storage, '/api/prepare', {}),
      (send, storage) => ownPage(send, storage, '/'),
    ]) {
      const storage = tab({ 'console-secret': SECRET });
      await assert.rejects(call(genuine(status, hostile, false).send, storage),
        (e) => e.lost === true && e.message === NOT_OURS);
      assert.equal(storage.getItem('console-secret'), SECRET);
    }
  }
  assert.ok(NOT_OURS.includes('check the SSH tunnel') && !NOT_OURS.includes('token'));
});

test('an answer that the console signed is shown', async () => {
  await assert.rejects(post(genuine(422, '{"Error":"no such plan"}').send, tab({ 'console-secret': SECRET }),
    '/api/execute', {}), /^Error: no such plan$/);
});

// the token is typed in the sign-in form of /login and nowhere else
test('the script makes no field for the token', () => {
  assert.ok(!source.includes('password') && !source.includes('askToken'));
  assert.equal(source.match(/signIn\(send/g).length, 2); // its definition and the sign-in form
  assert.equal(source.match(/token\.value/g).length, 1);
  assert.ok(source.includes("href: '/login'"));
});

test('a page is taken only from the console itself', async () => {
  const storage = tab({ 'console-secret': SECRET });
  const c = genuine(200, '<main>x</main>');
  assert.equal(await ownPage(c.send, storage, '/'), '<main>x</main>');
  assert.equal(c.calls[0].redirect, 'manual');
  assert.ok(!JSON.stringify(c.calls[0]).includes(SECRET));
  for (const other of [genuine(200, '<main>x</main>', false), genuine(303, '')]) {
    await assert.rejects(ownPage(other.send, storage, '/'));
  }
  const none = genuine(200, '<main>x</main>');
  await assert.rejects(ownPage(none.send, tab(), '/'));
  assert.equal(none.calls.length, 0);
  assert.ok(!source.includes('location.reload') && !source.includes('Op.ID'));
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
