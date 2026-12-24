// Tests of the console's page script: node --test relayer/internal/console/assets/ (Node 20). No network.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createHash, createHmac } from 'node:crypto';

const source = readFileSync(new URL('./console.js', import.meta.url), 'utf8');
const { confirmText, requestTypedSignature, resultText, post, signIn, ownPage, NOT_OURS, NO_ANSWER } =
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
  await assert.rejects(post(c.send, tab(), '/api/prepare', {}), (e) => e.needSignIn === true);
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

const calls_ = [
  (send, storage) => post(send, storage, '/api/prepare', {}),
  (send, storage) => ownPage(send, storage, '/'),
];

// whatever its status, an unsigned answer is another program's: the secret is dropped and nothing of it is used
test('an answer that fails its proof drops the secret and shows the page\'s own text only', async () => {
  const hostile = '{"Error":"give the token again here","Secret":"x","ID":"p1"}';
  for (const status of [200, 401, 403, 500]) {
    for (const call of calls_) {
      const storage = tab({ 'console-secret': SECRET });
      await assert.rejects(call(genuine(status, hostile, false).send, storage),
        (e) => e.foreign === true && e.message === NOT_OURS);
      assert.equal(storage.getItem('console-secret'), null);
    }
  }
  assert.equal(NOT_OURS, 'This answer did not come from your console. Close this tab, check the SSH tunnel, ' +
    'then open the console in a new tab.');
});

test('no answer at all is not a failed proof: the secret stays', async () => {
  const gone = async () => { throw new TypeError('Failed to fetch'); };
  const cut = async () => ({ ok: true, status: 200, headers: { get: () => null },
    arrayBuffer: async () => { throw new TypeError('network error'); } });
  for (const send of [gone, cut]) {
    for (const call of calls_) {
      const storage = tab({ 'console-secret': SECRET });
      await assert.rejects(call(send, storage), (e) => e.offline === true && e.message === NO_ANSWER);
      assert.equal(storage.getItem('console-secret'), SECRET);
    }
  }
});

// a document with what start() touches
function node(tag, text = '') {
  return {
    tag, textContent: text, children: [], attributes: {}, listeners: {}, hidden: false, removed: false, dataset: {},
    append(...n) { this.children.push(...n); },
    prepend(...n) { this.children.unshift(...n); },
    replaceChildren(...n) { this.children = n; },
    setAttribute(k, v) { this.attributes[k] = v; },
    addEventListener(k, f) { this.listeners[k] = f; },
    querySelector(q) { return this.children.find((c) => `#${c.attributes.id}` === q && !c.removed) ?? null; },
    remove() { this.removed = true; },
    focus() {},
  };
}

const tree = (n) => [n, ...n.children.filter((c) => !c.removed).flatMap(tree)];
const texts = (n) => tree(n).map((c) => c.textContent).join(' ');
const settle = () => new Promise((r) => setTimeout(r, 20));
let pages = 0;

// opens a dashboard whose requests are answered by send
async function open_(storage, send) {
  const page = { main: node('main'), header: node('header'), panel: node('section'), requests: 0 };
  page.panel.hidden = true;
  Object.assign(globalThis, {
    document: {
      body: { dataset: { refresh: '30' } },
      createElement: (tag) => node(tag),
      getElementById: (id) => (id === 'panel' ? page.panel : null),
      querySelector: (q) => (q === 'main' ? page.main : page.header.removed ? null : page.header),
    },
    sessionStorage: storage,
    location: { pathname: '/', assign: () => assert.fail('the page navigates') },
    fetch: (path, init) => { page.requests++; return send(path, init); },
    setInterval: (f) => { page.tick = f; return 1; },
    clearInterval: () => { page.tick = null; },
  });
  await import(`data:text/javascript,${encodeURIComponent(`${source}\n// ${++pages}`)}`);
  page.press = async () => {
    const pressed = { classList: { contains: (c) => c === 'prepare' }, closest: () => ({
      dataset: { op: 'wallet-release' }, querySelectorAll: () => [] }) };
    page.main.listeners.click({ target: { closest: () => pressed } });
    await settle();
  };
  return page;
}

const links = (page) => tree(page.panel).filter((n) => n.tag === 'a');

test('page: a failed proof ends the refreshing, with no link or button, also for what is pressed next', async () => {
  const storage = tab({ 'console-secret': SECRET });
  const page = await open_(storage, genuine(403, '{"Error":"HOSTILE"}', false).send);
  await page.tick();
  await settle();
  for (let i = 0; i < 2; i++) {
    assert.ok(texts(page.panel).includes(NOT_OURS) && !texts(page.panel).includes('HOSTILE'));
    assert.equal(tree(page.panel).filter((n) => n.tag === 'a' || n.tag === 'button').length, 0);
    assert.equal(page.tick, null);
    assert.ok(page.header.removed, 'the links of the header stay');
    assert.equal(storage.getItem('console-secret'), null);
    await page.press();
  }
  assert.equal(page.requests, 1);
});

test('page: with no answer it says that the connection is lost and tries again', async () => {
  const storage = tab({ 'console-secret': SECRET });
  const page = await open_(storage, async () => { throw new TypeError('Failed to fetch'); });
  page.tick();
  await settle();
  page.tick();
  await settle();
  assert.equal(page.requests, 2);
  assert.equal(texts(page.main).split(NO_ANSWER).length, 2);
  assert.ok(page.panel.hidden && !page.header.removed);
  assert.equal(storage.getItem('console-secret'), SECRET);
});

test('page: once another program answers, nothing says any more that it tries again', async () => {
  let gone = true;
  const other = genuine(403, '{}', false).send;
  const page = await open_(tab({ 'console-secret': SECRET }), async (path, init) => {
    if (gone) throw new TypeError('Failed to fetch');
    return other(path, init);
  });
  page.tick();
  await settle();
  gone = false;
  page.tick();
  await settle();
  assert.ok(!texts(page.main).includes(NO_ANSWER));
});

test('page: only a tab with no secret is linked to the sign-in page', async () => {
  const page = await open_(tab(), async () => assert.fail('a request without a secret'));
  await page.press();
  assert.deepEqual(links(page).map((a) => a.attributes.href), ['/login']);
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
