// The console's page script. It prepares an operation, shows what it would do, and sends the id of that plan back
// only once the operator has ticked the box and pressed the button. Text is only ever set as text.
// The cookie alone changes nothing: every change is signed with the secret this tab got when it signed in, kept in
// sessionStorage, which is this tab's and this origin's (port included). The secret is never sent again, and nothing
// is believed that the console has not signed with it: another program may hold the port.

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

const needToken = (message) => Object.assign(new Error(message), { needToken: true });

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
  if (!secret) throw needToken('this tab has not signed in');
  const challenge = newNonce();
  const resp = await send(path, { redirect: 'manual', cache: 'no-store', headers: { 'X-Console-Challenge': challenge } });
  if (!resp.ok) throw new Error(`the console answered ${resp.status}`);
  const bytes = await resp.arrayBuffer();
  const want = await proof(secret, 'page', path, challenge, await digest(bytes));
  if (!(resp.headers.get('X-Console-Proof') ?? '').split(',').includes(want)) {
    throw new Error('the page was not signed by this console');
  }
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

/** Sends a change signed with the tab's secret. A tab without one, or whose one is refused, has to give the token. */
export async function post(send, storage, path, body) {
  const secret = storage.getItem(SECRET);
  if (!secret) throw needToken('this tab has not signed in');
  const text = JSON.stringify(body);
  const nonce = newNonce();
  const resp = await send(path, {
    method: 'POST',
    redirect: 'manual',
    headers: {
      'Content-Type': 'application/json',
      'X-Console-Nonce': nonce,
      'X-Console-Proof': await proof(secret, 'request', path, nonce, await digest(encoder.encode(text))),
    },
    body: text,
  });
  const bytes = await resp.arrayBuffer();
  const signed = resp.headers.get('X-Console-Proof') ===
    await proof(secret, 'response', nonce, String(resp.status), await digest(bytes));
  let data = {};
  try {
    if (bytes.byteLength) data = JSON.parse(new TextDecoder().decode(bytes));
  } catch {
    data = { Error: `the console answered ${resp.status}` };
  }
  if (resp.status === 401 || resp.status === 403) {
    storage.removeItem(SECRET);
    throw needToken(data.Error || `the console answered ${resp.status}`);
  }
  if (!signed) throw new Error(`the answer (status ${resp.status}) was not signed by this console`);
  if (resp.ok) return data;
  throw new Error(data.Error || `the console answered ${resp.status}`);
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
  const change = (path, body) => post(send, sessionStorage, path, body);
  let asked = 0; // only the answer to the last question is shown
  let sending = false;
  let edited = false;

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

  // a tab without its secret asks for the token and then does what was asked
  function askToken(why, then) {
    asked++;
    const token = element('input', '', { type: 'password', autocomplete: 'off' });
    const trouble = element('p', '', { class: 'warn' });
    const label = element('label', 'Console token ');
    label.append(token);
    const go = button('Sign in this tab', async () => {
      go.disabled = true;
      try {
        await signIn(send, sessionStorage, token.value.trim());
        close();
        await then();
      } catch (e) {
        trouble.textContent = clean(e.message);
        go.disabled = false;
      }
    });
    show('The token again', element('p', clean(why)), label, trouble, go, button('Cancel', close));
    token.focus();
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
      try {
        text = resultText(await change('/api/execute',
          { PlanID: plan.ID, WalletSig: signature.value.trim(), Typed: typed.value.trim() }), plan);
      } catch (e) {
        title = 'Not done, or not known';
        text = `${e.message}\nIf the answer did not arrive, the outcome is not known: ` +
          'look at the status before doing this again.';
      }
      sending = false;
      show(title, element('pre', text), button('Close and update', () => { close(); edited = false; refresh(); }));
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
      if (mine === asked && e.needToken) askToken(e.message, () => prepare(form, pressed));
      else if (mine === asked) show('Refused', element('pre', clean(e.message)), button('Close', close));
    } finally {
      pressed.disabled = false;
    }
  }

  const signOut = async () => {
    try {
      await change('/logout', {});
      sessionStorage.removeItem(SECRET);
      location.assign('/login');
    } catch (e) {
      if (e.needToken) askToken('Signing out needs the token in this tab.', signOut);
      else show('Not signed out', element('pre', clean(e.message)), button('Close', close));
    }
  };
  document.getElementById('sign-out')?.addEventListener('click', signOut);

  const login = document.getElementById('sign-in');
  login?.addEventListener('submit', async (event) => {
    event.preventDefault();
    try {
      await signIn(send, sessionStorage, login.elements.token.value.trim());
      location.assign('/');
    } catch (e) {
      document.getElementById('sign-in-trouble').textContent = clean(e.message);
    }
  });

  // one listener for all, as the content of the page is replaced
  const main = document.querySelector('main');
  main.addEventListener('click', (event) => {
    const pressed = event.target.closest('button');
    if (pressed?.classList.contains('prepare')) prepare(pressed.closest('form'), pressed);
    if (pressed?.classList.contains('read-pending')) readPending(pressed);
  });
  // Enter in a field sends nothing
  main.addEventListener('submit', (event) => { if (event.target.matches('form.op')) event.preventDefault(); });
  main.addEventListener('input', (event) => { if (event.target.closest('form.op')) edited = true; });

  // the page is taken again and put in place of what is shown; it is never loaded again by itself
  let timer;
  async function refresh() {
    try {
      const html = await ownPage(send, sessionStorage, location.pathname);
      if (!panel.hidden || edited) return;
      main.replaceChildren(...new DOMParser().parseFromString(html, 'text/html').querySelector('main').childNodes);
    } catch (e) {
      clearInterval(timer);
      if (e.needToken) askToken('The page is not updated: this tab has no secret.', refresh);
      else {
        show('Connection lost', element('p', `${clean(e.message)}. What is shown is old, and nothing is updated any more. ` +
          'Close this tab, or check the tunnel before reloading it.'), button('Close', close));
      }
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
      if (e.needToken) askToken(e.message, () => readPending(pressed));
      else show('Not read', element('pre', clean(e.message)), button('Close', close));
    } finally {
      pressed.disabled = false;
    }
  }

  const every = Number(document.body.dataset.refresh);
  if (every > 0 && sessionStorage.getItem(SECRET)) {
    timer = setInterval(() => {
      if (panel.hidden && !edited) refresh();
    }, every * 1000);
  }
}

if (typeof document !== 'undefined') start();
