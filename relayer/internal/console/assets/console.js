// The console's page script. It prepares an operation, shows what it would do, and sends the id of that plan back
// only once the operator has ticked the box and pressed the button. Text is only ever set as text.
// The cookie alone changes nothing: every change is signed with the secret this tab got when it signed in, kept in
// this script's memory and in no storage of the browser. The secret is never sent again, and nothing is believed that
// the console has not signed with it: another program may hold the port. Such a program is of the console's origin,
// so the tab that signed in never loads another document: the menu's pages are put in place of what is shown.

// as the server cleans it: no control or format character, so that no text can pose as a line of its own
export function clean(s) {
  return String(s ?? '').replace(/[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/gu, ' ');
}

const OVERRIDES = [
  ['Unfounded', 'unfounded: the pause had no ground; the relayers that paused may not pause for 30 days'],
  ['Replace', 'replace: another message is signed at a nonce this relayer has signed'],
  ['GiveUpEpoch', 'give-up-epoch: the share of an ended epoch is lost, or may be'],
  ['NoWalletSig', 'no-wallet-sig: sent without the Polygon wallet\'s signature'],
];

/** What the operator confirms: every call, every warning, what was published and every override. */
export function confirmText(plan) {
  const lines = [`operation: ${clean(plan.Op?.Kind)}`, clean(plan.Summary)];
  for (const c of plan.Calls ?? []) {
    const fee = c.MaxFee ? `, max fee ${clean(c.MaxFee)} CS` : '';
    lines.push(`  ${clean(c.Chain)} ${clean(c.Contract)}.${clean(c.Method)}(${(c.Args ?? []).map(clean).join(', ')})${fee}`);
  }
  if (plan.Published?.length) lines.push('signed and published so far:');
  for (const m of plan.Published ?? []) lines.push(`  ${clean(m)}`);
  for (const w of plan.Warnings ?? []) lines.push(`WARNING: ${clean(w)}`);
  for (const [name, text] of OVERRIDES) {
    if (plan.Op?.[name]) lines.push(`OVERRIDE ${text}`);
  }
  if (plan.ExpectedSigner) lines.push(`to be signed by the Polygon wallet ${clean(plan.ExpectedSigner)}`);
  return lines.join('\n');
}

/** Asks the browser's wallet to sign the plan's typed data, with the plan's account and no other. */
export async function requestTypedSignature(ethereum, plan) {
  if (!plan.TypedData || !plan.ExpectedSigner) throw new Error('this plan has nothing to sign');
  if (!ethereum) throw new Error('no wallet in this browser: sign elsewhere and paste the signature');
  const [account] = (await ethereum.request({ method: 'eth_requestAccounts' })) ?? [];
  if (!account || account.toLowerCase() !== plan.ExpectedSigner.toLowerCase()) {
    throw new Error(`the wallet's account is ${account ?? 'none'}: switch it to ${plan.ExpectedSigner}`);
  }
  return ethereum.request({ method: 'eth_signTypedData_v4', params: [account, JSON.stringify(plan.TypedData)] });
}

/** What became of an executed plan. */
export function resultText(res, plan) {
  const lines = (res.Sent ?? []).map((s) =>
    `${clean(s.Contract)}.${clean(s.Method)}: ${clean(s.Outcome)} ${clean(s.Detail)}`);
  if (res.Refusal) {
    lines.push(`refused by the contract: ${clean(res.Refusal.Message)}`);
    if (res.Refusal.Prefix) lines.push(`reason word: ${clean(res.Refusal.Prefix)}`);
  }
  if (plan.Op?.Kind === 'resend') lines.push(`${res.Requeued} certificates queued again`);
  if (res.Note) lines.push(clean(res.Note));
  return lines.join('\n') || 'done';
}

const SECRET = 'console-secret';

// An answer that fails its proof may be another program's, which holds the port: the secret is dropped, and nothing of
// the answer is shown or acted on. Such a program is the console's own origin, so nothing here may send the tab to it.
// The console itself cannot sign either once it has forgotten the tab (a restart, a sign-in that ended): the text
// names both causes, and the way out is the same.
export const NOT_OURS = 'This answer is not signed by the console this tab signed in to. Either the relayer was ' +
  'restarted or your sign-in has ended, or another program answers on this port. Close this tab, check that the ' +
  'relayer runs and that the SSH tunnel is up, then open the console in a new tab and sign in again.';
// No answer at all proves nothing either way: the secret stays.
export const NO_ANSWER = 'The connection to the console is lost.';

const noSecret = () => Object.assign(new Error('This tab has not signed in.'), { needSignIn: true });

/**
 * Where the tab's secret is kept: in the script's memory and nowhere else. A reload, or a document that another
 * program serves on the console's port, finds none; the cost is a new sign-in after a reload.
 */
export function memory() {
  let held = null;
  return { getItem: () => held, setItem: (name, value) => { held = value; }, removeItem: () => { held = null; } };
}

// the answer to a signed request or a challenge: proved(resp, bytes) says whether the console signed it
async function answered(send, storage, path, init, proved) {
  let resp;
  let bytes;
  try {
    resp = await send(path, init);
    bytes = await resp.arrayBuffer();
  } catch {
    throw Object.assign(new Error(NO_ANSWER), { offline: true });
  }
  if (!(await proved(resp.headers.get('X-Console-Proof') ?? '', resp.status, await digest(bytes)))) {
    storage.removeItem(SECRET);
    throw Object.assign(new Error(NOT_OURS), { foreign: true });
  }
  return { resp, bytes };
}

const encoder = new TextEncoder();
const hex = (bytes) => Array.from(new Uint8Array(bytes), (b) => b.toString(16).padStart(2, '0')).join('');
const digest = async (bytes) => hex(await crypto.subtle.digest('SHA-256', bytes));
const newNonce = () => hex(crypto.getRandomValues(new Uint8Array(16)));

// as proof() of the server
async function proof(secret, ...parts) {
  const key = await crypto.subtle.importKey('raw', encoder.encode(secret), { name: 'HMAC', hash: 'SHA-256' },
    false, ['sign']);
  return hex(await crypto.subtle.sign('HMAC', key, encoder.encode(parts.join('\n'))));
}

/** A page of this console, as text: it throws unless the console proves that the answer is its own. */
export async function ownPage(send, storage, path) {
  const secret = storage.getItem(SECRET);
  if (!secret) throw noSecret();
  const challenge = newNonce();
  const { resp, bytes } = await answered(send, storage, path,
    { redirect: 'manual', cache: 'no-store', headers: { 'X-Console-Challenge': challenge } },
    async (got, status, sum) => got.split(',').includes(await proof(secret, 'page', path, challenge, sum)));
  if (!resp.ok) throw new Error(`the console answered ${resp.status}`);
  return new TextDecoder().decode(bytes);
}

const answerOf = async (resp) => resp.json().catch(() => ({ Error: `the console answered ${resp.status}` }));

/** Signs this tab in: the secret of the answer goes into the tab's storage and nowhere else. */
export async function signIn(send, storage, token) {
  const resp = await send('/login', {
    method: 'POST',
    headers: { Accept: 'application/json', 'Content-Type': 'application/x-www-form-urlencoded' },
    body: new URLSearchParams({ token }).toString(),
  });
  const data = await answerOf(resp);
  if (!resp.ok || !data.Secret) throw new Error(data.Error || `the console answered ${resp.status}`);
  storage.setItem(SECRET, data.Secret);
}

/** Sends a change signed with the tab's secret, and takes the answer only if the console signed it. */
export async function post(send, storage, path, body) {
  const secret = storage.getItem(SECRET);
  if (!secret) throw noSecret();
  const text = JSON.stringify(body);
  const nonce = newNonce();
  const { resp, bytes } = await answered(send, storage, path, {
    method: 'POST',
    redirect: 'manual',
    headers: {
      'Content-Type': 'application/json',
      'X-Console-Nonce': nonce,
      'X-Console-Proof': await proof(secret, 'request', path, nonce, await digest(encoder.encode(text))),
    },
    body: text,
  }, async (got, status, sum) => got === await proof(secret, 'response', nonce, String(status), sum));
  const data = bytes.byteLength ? JSON.parse(new TextDecoder().decode(bytes)) : {};
  if (resp.ok) return data;
  const refusal = new Error(data.Error || `the console answered ${resp.status}`);
  if (data.SignIn !== true) throw refusal;
  // the console's own, proved word that this tab's secret has ended
  storage.removeItem(SECRET);
  throw Object.assign(refusal, { needSignIn: true });
}

// ---- the page ----------------------------------------------------------------------------------

const MAX_FILE = 64 * 1024;

function element(tag, text, attributes = {}) {
  const e = document.createElement(tag);
  if (text) e.textContent = text;
  for (const [k, v] of Object.entries(attributes)) e.setAttribute(k, v);
  return e;
}

function start() {
  const panel = document.getElementById('panel');
  const send = (path, init) => fetch(path, init);
  const storage = memory();
  let asked = 0; // only the answer to the last question is shown
  let sending = false;
  let edited = false;
  let timer;
  let turn = 0; // of the pages asked for: only the last one is shown

  // With no answer nobody says who holds the port: until an answer is proved, the menu is off.
  const lost = () => {
    const header = document.querySelector('header');
    if (header) header.hidden = true;
    const main = document.querySelector('main');
    if (!main.querySelector('#link-lost')) {
      main.prepend(element('p', `${NO_ANSWER} What is shown is old; trying again.`, { class: 'warn', id: 'link-lost' }));
    }
  };
  const back = () => {
    const header = document.querySelector('header');
    if (header) header.hidden = false;
    document.querySelector('main').querySelector('#link-lost')?.remove();
  };
  // an answer of the console: an error that is neither of the three below came with a proof too
  const proving = async (call) => {
    try {
      const out = await call;
      back();
      return out;
    } catch (e) {
      if (e.offline) lost();
      else if (!e.foreign && !e.needSignIn) back();
      throw e;
    }
  };
  const change = (path, body) => proving(post(send, storage, path, body));
  const page = (path) => proving(ownPage(send, storage, path));

  const close = () => {
    asked++;
    panel.hidden = true;
    panel.replaceChildren();
  };

  function show(title, ...nodes) {
    panel.replaceChildren(element('h2', title), ...nodes);
    panel.hidden = false;
  }

  function button(label, action) {
    const b = element('button', label, { type: 'button' });
    b.addEventListener('click', action);
    return b;
  }

  const signInLink = () => element('a', 'Open the sign-in page', { href: '/login' });

  let foreign = false; // once another program has answered, nothing here leads to it

  function distrust() {
    foreign = true;
    turn++;
    clearInterval(timer);
    document.querySelector('header')?.remove();
    document.querySelector('main').querySelector('#link-lost')?.remove();
  }

  // what stops an action: an answer that was not the console's, or a tab with no secret
  function stop(e) {
    asked++;
    if (e.foreign) distrust();
    if (!storage.getItem(SECRET)) clearInterval(timer); // nothing more can be asked for
    if (foreign) show('Stopped', element('p', NOT_OURS, { class: 'warn' }));
    else show('Not signed in', element('p', e.message, { class: 'warn' }), signInLink(), button('Close', close));
  }

  async function base64(file) {
    if (file.size > MAX_FILE) throw new Error(`${file.name} holds more than ${MAX_FILE} bytes`);
    let out = '';
    for (const byte of new Uint8Array(await file.arrayBuffer())) out += String.fromCharCode(byte);
    return btoa(out);
  }

  async function request(form) {
    const fields = {};
    const files = {};
    for (const e of form.querySelectorAll('input, select')) {
      if (e.type === 'file') {
        if (e.files.length) files[e.name] = await base64(e.files[0]);
      } else if (e.type === 'checkbox') {
        if (e.checked) fields[e.name] = 'true';
      } else {
        fields[e.name] = e.value;
      }
    }
    return { Kind: form.dataset.op, Fields: fields, Files: files };
  }

  // the panel of a plan: what it does, what it needs, and a button that is off until all of it is there
  function confirm(plan) {
    const nodes = [element('pre', confirmText(plan))];
    if (plan.Op.Kind === 'why') {
      show('Answer (nothing is sent)', ...nodes, button('Close', close));
      return;
    }
    const agreed = element('input', '', { type: 'checkbox' });
    const signature = element('input', '', { type: 'text', autocomplete: 'off', spellcheck: 'false' });
    const typed = element('input', '', { type: 'text', autocomplete: 'off' });
    const confirmed = button('Confirm and send', async () => {
      if (sending) return;
      sending = true;
      confirmed.disabled = true;
      cancel.disabled = true;
      let title = 'Result';
      let text;
      let failed = {};
      try {
        text = resultText(await change('/api/execute',
          { PlanID: plan.ID, WalletSig: signature.value.trim(), Typed: typed.value.trim() }), plan);
      } catch (e) {
        title = 'Not done, or not known';
        failed = e;
        text = `${e.message}\nIf the answer did not arrive, the outcome is not known: ` +
          'look at the status before doing this again.';
      }
      sending = false;
      if (failed.foreign) distrust();
      let next = [button('Close and update', () => { close(); edited = false; refresh(); })];
      if (failed.needSignIn) next = [signInLink(), button('Close', close)];
      if (foreign) next = [];
      show(title, element('pre', text), ...next);
    });
    const cancel = button('Cancel', close);
    const ready = () => {
      confirmed.disabled = !agreed.checked ||
        (!!plan.TypedData && !/^0x[0-9a-fA-F]{130}$/.test(signature.value.trim())) ||
        (!!plan.Typed && typed.value.trim() !== plan.Typed);
    };
    for (const e of [agreed, signature, typed]) e.addEventListener('input', ready);
    agreed.addEventListener('change', ready);

    if (plan.TypedData) {
      const trouble = element('p', '', { class: 'warn' });
      const label = element('label', 'Signature (0x...), from the wallet above or pasted:');
      label.append(signature);
      nodes.push(element('p', 'The Polygon wallet has to sign this typed data (eth_signTypedData_v4):'),
        element('pre', JSON.stringify(plan.TypedData)),
        button('Sign with the browser\'s wallet', async () => {
          trouble.textContent = '';
          try {
            signature.value = await requestTypedSignature(window.ethereum, plan);
          } catch (e) {
            trouble.textContent = e.message;
          }
          ready();
        }), trouble, label);
    }
    if (plan.Typed) {
      const label = element('label', `Type the number ${plan.Typed} to accept:`);
      label.append(typed);
      nodes.push(label);
    }
    const label = element('label', ' I have read the calls and the warnings above.');
    label.prepend(agreed);
    confirmed.disabled = true;
    show('Confirm', ...nodes, label, confirmed, cancel);
    cancel.focus();
  }

  async function prepare(form, pressed) {
    if (sending) return;
    close();
    const mine = asked;
    pressed.disabled = true;
    show('Preparing', element('p', 'The relayer is building the plan; this may take a while.'), button('Cancel', close));
    try {
      const plan = await change('/api/prepare', await request(form));
      if (mine === asked) confirm(plan);
    } catch (e) {
      if (e.foreign || (mine === asked && e.needSignIn)) stop(e);
      else if (mine === asked) show('Refused', element('pre', clean(e.message)), button('Close', close));
    } finally {
      pressed.disabled = false;
    }
  }

  const signOut = async () => {
    try {
      await change('/logout', {});
      storage.removeItem(SECRET);
      location.assign('/login');
    } catch (e) {
      if (e.foreign || e.needSignIn) stop(e);
      else show('Not signed out', element('pre', clean(e.message)), button('Close', close));
    }
  };

  // one listener for all, as the content of the page is replaced
  const main = document.querySelector('main');

  const arm = (every) => {
    clearInterval(timer);
    timer = undefined;
    if (every > 0 && storage.getItem(SECRET) && !foreign) {
      timer = setInterval(() => {
        if (panel.hidden && !edited) refresh();
      }, every * 1000);
    }
  };

  // Puts a page of the console in place of what is shown. The tab that signed in never loads another document: one
  // that another program served on this port would be of this origin. So the page is asked for with a challenge,
  // and what is shown and the address change only once its proof holds. move is the history method to tell it with.
  async function go(path, move) {
    if (sending) return;
    close();
    const mine = ++turn;
    try {
      const got = new DOMParser().parseFromString(await page(path), 'text/html');
      if (mine !== turn) return;
      if (!document.querySelector('header')) main.before(got.querySelector('header'));
      main.replaceChildren(...got.querySelector('main').childNodes);
      document.title = got.title;
      edited = false;
      if (move) history[move](null, '', path);
      arm(Number(got.body.dataset.refresh));
    } catch (e) {
      if (e.foreign || e.needSignIn) stop(e);
      else if (!e.offline) show('Not shown', element('pre', clean(e.message)), button('Close', close));
    }
  }

  // the menu and "Sign out", in a header that signing in puts there
  const follow = (event) => {
    const link = event.target.closest('header a');
    // a tab with no secret has nothing to lose: its links are the browser's, and lead to the sign-in
    if (!link || (!storage.getItem(SECRET) && !foreign)) return;
    event.preventDefault();
    if (!foreign) go(link.getAttribute('href'), 'pushState');
  };
  document.addEventListener('click', (event) => {
    if (event.target.closest('#sign-out')) signOut();
    else follow(event);
  });
  document.addEventListener('auxclick', follow); // the middle button would open the link in a new tab
  // back and forward among the pages shown in place; the browser has changed the address already
  globalThis.addEventListener?.('popstate', () => {
    if (storage.getItem(SECRET)) go(location.pathname, '');
  });

  const login = document.getElementById('sign-in');
  login?.addEventListener('submit', async (event) => {
    event.preventDefault();
    const trouble = document.getElementById('sign-in-trouble');
    trouble.textContent = '';
    try {
      await signIn(send, storage, login.elements.token.value.trim());
    } catch (e) {
      trouble.textContent = clean(e.message);
      return;
    }
    // no new document: the secret lives in this one. The sign-in page leaves the history with it.
    await go('/', 'replaceState');
  });
  main.addEventListener('click', (event) => {
    const pressed = event.target.closest('button');
    if (pressed?.classList.contains('prepare')) prepare(pressed.closest('form'), pressed);
    if (pressed?.classList.contains('read-pending')) readPending(pressed);
  });
  // Enter in a field sends nothing
  main.addEventListener('submit', (event) => { if (event.target.matches('form.op')) event.preventDefault(); });
  main.addEventListener('input', (event) => { if (event.target.closest('form.op')) edited = true; });

  // the page is taken again and put in place of what is shown; it is never loaded again by itself
  async function refresh() {
    try {
      const mine = turn;
      const html = await page(location.pathname);
      if (!panel.hidden || edited || mine !== turn) return;
      main.replaceChildren(...new DOMParser().parseFromString(html, 'text/html').querySelector('main').childNodes);
    } catch (e) {
      if (e.foreign || e.needSignIn) stop(e);
    }
  }

  async function readPending(pressed) {
    if (sending) return;
    close();
    pressed.disabled = true;
    try {
      await change('/api/pending', {});
      edited = false;
      await refresh();
    } catch (e) {
      if (e.foreign || e.needSignIn) stop(e);
      else show('Not read', element('pre', clean(e.message)), button('Close', close));
    } finally {
      pressed.disabled = false;
    }
  }

  arm(Number(document.body.dataset.refresh));
}

if (typeof document !== 'undefined') start();
