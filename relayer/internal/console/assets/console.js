// The console's page script. It prepares an operation, shows what it would do, and sends the id of that plan back
// only once the operator has ticked the box and pressed the button. Text is only ever set as text.
// The cookie alone changes nothing: every change carries the secret this tab got when it signed in, kept in
// sessionStorage, which is this tab's and this origin's (port included).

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

/** Sends a change with the tab's secret. A tab without one, or whose one is refused, has to give the token. */
export async function post(send, storage, path, body) {
  const secret = storage.getItem(SECRET);
  if (!secret) throw needToken('this tab has not signed in');
  const resp = await send(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-Console-Secret': secret },
    body: JSON.stringify(body),
  });
  if (resp.status === 204) return {};
  const data = await answerOf(resp);
  if (resp.ok) return data;
  const message = data.Error || `the console answered ${resp.status}`;
  if (resp.status === 401 || resp.status === 403) {
    storage.removeItem(SECRET);
    throw needToken(message);
  }
  throw new Error(message);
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
      show(title, element('pre', text), button('Close and reload', () => location.reload()));
    });
    const cancel = button('Cancel', close);
    const ready = () => {
      confirmed.disabled = !agreed.checked ||
        (!!plan.TypedData && !/^0x[0-9a-fA-F]{130}$/.test(signature.value.trim())) ||
        (plan.Op.Kind === 'accept-incident' && typed.value.trim() !== String(plan.Op.ID));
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
    if (plan.Op.Kind === 'accept-incident') {
      const label = element('label', `Type the number ${plan.Op.ID} to accept:`);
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

  for (const form of document.querySelectorAll('form.op')) {
    const pressed = form.querySelector('button.prepare');
    pressed.addEventListener('click', () => prepare(form, pressed));
    // Enter in a field sends nothing
    form.addEventListener('submit', (e) => e.preventDefault());
    form.addEventListener('input', () => { edited = true; });
  }

  const every = Number(document.body.dataset.refresh);
  if (every > 0) {
    setInterval(() => {
      if (panel.hidden && !edited) location.reload();
    }, every * 1000);
  }
}

if (typeof document !== 'undefined') start();
