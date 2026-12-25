// Tests of the console's page script: node --test relayer/internal/console/assets/ (Node 20). No network.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createHash, createHmac } from 'node:crypto';

const source = readFileSync(new URL('./console.js', import.meta.url), 'utf8');
const { confirmText, requestTypedSignature, resultText, post, signIn, ownPage, memory, NOT_OURS, NO_ANSWER } =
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
  // the console cannot sign once the relayer restarted or the sign-in ended: the text names that cause too
  for (const cause of [/relayer was restarted/, /sign-in has ended/, /another program/, /new tab/]) {
    assert.match(NOT_OURS, cause);
  }
});

// the console refuses a tab it knows (idle too long) with a proof: that is its own answer, and it asks to sign in
test('a refusal that the console signed asks to sign in again, and is not taken for another program', async () => {
  const storage = tab({ 'console-secret': SECRET });
  const refusal = genuine(403, '{"Error":"this tab was idle: sign in again","SignIn":true}');
  await assert.rejects(post(refusal.send, storage, '/api/prepare', {}),
    (e) => e.needSignIn === true && !e.foreign && /idle/.test(e.message));
  assert.equal(storage.getItem('console-secret'), null);
  // another signed refusal is only shown
  const kept = tab({ 'console-secret': SECRET });
  await assert.rejects(post(genuine(403, '{"Error":"no"}').send, kept, '/api/prepare', {}),
    (e) => !e.needSignIn && !e.foreign);
  assert.equal(kept.getItem('console-secret'), SECRET);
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
    elements: { token: { value: 'the token' } },
    get childNodes() { return this.children; },
    append(...n) { this.children.push(...n); },
    prepend(...n) { this.children.unshift(...n); },
    replaceChildren(...n) { this.children = n; },
    setAttribute(k, v) { this.attributes[k] = v; },
    getAttribute(k) { return this.attributes[k] ?? null; },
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
const pageOf = (path) => `<header>menu</header><main>the page ${path}</main>`;

// Opens the sign-in page and (unless signedIn is false) signs in, as the operator does; from then on the requests are
// answered by send. The secret is in the script's memory alone: page.storage must stay empty.
async function open_(send, { signedIn = true } = {}) {
  const page = { main: node('main'), header: null, panel: node('section'), requests: 0, moved: [], title: 'Sign in',
    storage: tab(), listeners: {} };
  page.panel.hidden = true;
  const form = node('form');
  const trouble = node('p');
  const real = genuine(200, pageOf('/'));
  let own = signedIn; // the console itself answers the sign-in and the first page
  const header = () => {
    const h = node('header');
    const link = (href) => { const a = node('a'); a.attributes.href = href; return a; };
    h.append(link('/'), link('/governance'));
    return h;
  };
  Object.assign(globalThis, {
    document: {
      body: { dataset: { refresh: '0' } },
      get title() { return page.title; },
      set title(t) { page.title = t; },
      createElement: (tag) => node(tag),
      getElementById: (id) => ({ panel: page.panel, 'sign-in': form, 'sign-in-trouble': trouble })[id] ?? null,
      querySelector: (q) => (q === 'main' ? page.main : !page.header || page.header.removed ? null : page.header),
      addEventListener: (k, f) => { page.listeners[k] = f; },
    },
    DOMParser: class {
      parseFromString(html) {
        const main = node('main');
        main.append(node('p', html));
        return { title: 'Dashboard', body: { dataset: { refresh: '30' } },
          querySelector: (q) => (q === 'main' ? main : header()) };
      }
    },
    sessionStorage: page.storage,
    localStorage: page.storage,
    location: { pathname: '/login', assign: () => assert.fail('the page navigates'),
      reload: () => assert.fail('the page navigates') },
    history: {
      pushState: (state, unused, path) => { page.moved.push(path); globalThis.location.pathname = path; },
      replaceState: (state, unused, path) => { page.moved.push(path); globalThis.location.pathname = path; },
    },
    addEventListener: (k, f) => { page.listeners[k] = f; },
    fetch: (path, init) => {
      if (own && path === '/login') return { ok: true, status: 200, json: async () => ({ Secret: SECRET }) };
      if (own) return real.send(path, init);
      page.requests++;
      return send(path, init);
    },
    setInterval: (f) => { page.tick = f; return 1; },
    clearInterval: () => { page.tick = null; },
  });
  page.main.before = (h) => { page.header = h; };
  await import(`data:text/javascript,${encodeURIComponent(`${source}\n// ${++pages}`)}`);
  if (signedIn) {
    await form.listeners.submit({ preventDefault() {} });
    await settle();
    assert.equal(page.main.children[0].textContent, pageOf('/'), 'signing in shows the dashboard in place');
    assert.deepEqual(page.moved, ['/']);
    assert.ok(page.header && page.tick, 'no menu or no refreshing after the sign-in');
  }
  own = false;
  page.moved = [];
  page.press = async () => {
    const pressed = { classList: { contains: (c) => c === 'prepare' }, closest: () => ({
      dataset: { op: 'wallet-release' }, querySelectorAll: () => [] }) };
    page.main.listeners.click({ target: { closest: () => pressed } });
    await settle();
  };
  // a click on the menu's link to path; it answers whether the browser was kept from following the link
  page.menu = async (path, kind = 'click') => {
    const link = page.header.children.find((a) => a.attributes.href === path);
    let prevented = false;
    page.listeners[kind]({ target: { closest: (q) => (q === 'header a' ? link : null) },
      preventDefault() { prevented = true; } });
    await settle();
    return prevented;
  };
  page.shown = () => page.main.children.filter((c) => !c.removed).map((c) => c.textContent).join('|');
  return page;
}

const links = (page) => tree(page.panel).filter((n) => n.tag === 'a');
const gone = async () => { throw new TypeError('Failed to fetch'); };

test('page: a failed proof ends the refreshing, with no link or button, also for what is pressed next', async () => {
  const page = await open_(genuine(403, '{"Error":"HOSTILE"}', false).send);
  await page.tick();
  await settle();
  for (let i = 0; i < 2; i++) {
    assert.ok(texts(page.panel).includes(NOT_OURS) && !texts(page.panel).includes('HOSTILE'));
    assert.equal(tree(page.panel).filter((n) => n.tag === 'a' || n.tag === 'button').length, 0);
    assert.equal(page.tick, null);
    assert.ok(page.header.removed, 'the links of the header stay');
    await page.press();
  }
  assert.equal(page.requests, 1);
});

test('page: with no answer it says that the connection is lost and tries again', async () => {
  const page = await open_(gone);
  page.tick();
  await settle();
  page.tick();
  await settle();
  assert.equal(page.requests, 2);
  assert.equal(texts(page.main).split(NO_ANSWER).length, 2);
  assert.ok(page.panel.hidden && !page.header.removed);
});

test('page: once another program answers, nothing says any more that it tries again', async () => {
  let lost = true;
  const other = genuine(403, '{}', false).send;
  const page = await open_(async (path, init) => {
    if (lost) throw new TypeError('Failed to fetch');
    return other(path, init);
  });
  page.tick();
  await settle();
  lost = false;
  page.tick();
  await settle();
  assert.ok(!texts(page.main).includes(NO_ANSWER));
});

test('page: only a tab with no secret is linked to the sign-in page', async () => {
  const page = await open_(async () => assert.fail('a request without a secret'), { signedIn: false });
  await page.press();
  assert.deepEqual(links(page).map((a) => a.attributes.href), ['/login']);
});

// the menu: the tab never leaves its document, so that no other program on the port gets a document of this origin
test('page: a menu link shows the page in place, and the address changes only after its proof', async () => {
  const real = genuine(200, pageOf('/governance'));
  let seen;
  const page = await open_(async (path, init) => {
    seen = { address: globalThis.location.pathname, shown: page.shown() };
    return real.send(path, init);
  });
  for (const kind of ['click', 'auxclick']) {
    assert.equal(await page.menu('/governance', kind), true, 'the browser follows the link');
    assert.deepEqual(seen, { address: '/', shown: pageOf('/') }, 'changed before the answer');
    assert.equal(page.shown(), pageOf('/governance'));
    assert.equal(globalThis.location.pathname, '/governance');
    assert.equal(real.calls.at(-1).path, '/governance');
    assert.ok(real.calls.at(-1).headers['X-Console-Challenge']);
    page.main.replaceChildren(node('p', pageOf('/')));
    globalThis.location.pathname = '/';
  }
  assert.deepEqual(page.moved, ['/governance', '/governance']);
});

test('page: a menu link answered by another program changes nothing and ends the tab', async () => {
  const page = await open_(genuine(200, '<main>HOSTILE</main>', false).send);
  assert.equal(await page.menu('/governance'), true, 'the browser follows the link');
  assert.equal(page.shown(), pageOf('/'));
  assert.deepEqual(page.moved, []);
  assert.ok(texts(page.panel).includes(NOT_OURS) && !texts(page.panel).includes('HOSTILE'));
  assert.ok(page.header.removed && page.tick === null);
  // the secret is gone: what is pressed next asks nothing more
  await page.press();
  assert.equal(page.requests, 1);
});

test('page: while the connection is lost the menu is off, and it comes back with a proved answer', async () => {
  let lost = true;
  const real = genuine(200, pageOf('/governance'));
  const page = await open_(async (path, init) => (lost ? gone() : real.send(path, init)));
  assert.equal(await page.menu('/governance'), true, 'the browser follows the link');
  assert.equal(page.shown().includes(pageOf('/')), true);
  assert.ok(texts(page.main).includes(NO_ANSWER));
  assert.deepEqual(page.moved, []);
  assert.equal(page.header.hidden, true, 'the links of the header stay live with no connection');
  // the header is a flex box: without this rule the attribute would hide nothing
  assert.match(readFileSync(new URL('./console.css', import.meta.url), 'utf8'), /header\[hidden\][^}]*display: none/);
  assert.ok(!page.header.removed && page.tick);
  // a link pressed all the same (by the keyboard, say) is still not followed
  assert.equal(await page.menu('/governance'), true);
  assert.deepEqual(page.moved, []);
  lost = false;
  await page.tick();
  await settle();
  assert.equal(page.header.hidden, false);
  assert.ok(!texts(page.main).includes(NO_ANSWER));
  assert.equal(await page.menu('/governance'), true);
  assert.equal(page.shown(), pageOf('/governance'));
});

test('page: a tab that has not signed in has no secret to lose: its links are the browser\'s', async () => {
  const page = await open_(async () => assert.fail('a request without a secret'), { signedIn: false });
  page.header = node('header');
  page.header.append(Object.assign(node('a'), { attributes: { href: '/governance' } }));
  assert.equal(await page.menu('/governance'), false);
});

// a reload, or a document that another program serves on the port, finds no secret: it is in no storage
test('page: the secret is kept in the script\'s memory alone', async () => {
  const page = await open_(genuine(200, pageOf('/')).send);
  assert.equal(page.storage.m.size, 0);
  assert.ok(!source.includes('sessionStorage') && !source.includes('localStorage'));
  const held = memory();
  held.setItem('console-secret', 'x');
  assert.equal(held.getItem('console-secret'), 'x');
  held.removeItem('console-secret');
  assert.equal(held.getItem('console-secret'), null);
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
