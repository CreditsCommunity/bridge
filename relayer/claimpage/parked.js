// The page for a parked csUSDC balance (spec 5.5.2 "Parking"). A person gives a Credits wallet; the page asks the
// relayers where it has something parked and gives the arguments of Token's unpark, which the person calls in the
// Credits wallet. The page signs and sends nothing.
//
// It cannot read the Credits chain, so a relayer's files are only data: a list counts only if its rows give the root
// it states, and the arguments are given only when two relayers show that same root. Every type, length and number
// of entries is checked before use, and text from a relayer never becomes HTML.
//
// ethers is the vendored build, loaded before this module.

import { fetchJson } from './claim.js';

const lib = () => globalThis.ethers;

const ROWS = 256; // leaves of a bucket
const DEPTH = 8; // siblings of a proof
const PARTS = 4096; // of the index
const BUCKETS = 8192; // Token's table of roots
const MAX_RELAYERS = 64;
const MAX_ENTRIES = 64; // looked at for one wallet
const MAX_LIST_BYTES = 64 << 10;
export const MAX_PART_BYTES = 4 << 20; // a part holds the wallets of one 4,096th of the keys
const PART_TIMEOUT_MS = 20000;

// --- values

const isObject = (v) => typeof v === 'object' && v !== null && !Array.isArray(v);
const isInt = (v, below) => Number.isInteger(v) && v >= 0 && v < below;
const need = (ok, what) => {
  if (!ok) throw new Error(`bad ${what}`);
};

/** The 32 bytes of a Credits wallet, from its base58 text as Credits writes it. */
export function keyOf(wallet) {
  const bad = () => new Error('That is not a Credits wallet: enter its address in base58.');
  if (typeof wallet !== 'string' || !/^[1-9A-HJ-NP-Za-km-z]{32,44}$/.test(wallet)) throw bad();
  const n = lib().decodeBase58(wallet);
  if (n >= 1n << 256n) throw bad();
  const key = lib().getBytes(lib().toBeHex(n, 32));
  if (lib().encodeBase58(key) !== wallet) throw bad();
  return key;
}

/** The part of the index that holds a key: the first three hex digits. */
export const indexPart = (key) => lib().hexlify(key).slice(2, 5);

// an amount of a row, in 10^-6 csUSDC: above nothing and below 1
function unitsOf(amount) {
  need(typeof amount === 'string' && /^0\.[0-9]{6}$/.test(amount), 'amount');
  const n = BigInt(amount.slice(2));
  need(n > 0n, 'amount');
  return n;
}

const amountText = (units) => `${units / 1000000n}.${String(units % 1000000n).padStart(6, '0')}`;

// --- the tree

const hash = (a, b) => lib().keccak256(lib().concat([a, b]));

// all levels of the tree of rows, the leaves of taken being 32 zero bytes
function levels(rows, taken) {
  need(Array.isArray(rows) && rows.length === ROWS, 'rows');
  const gone = new Set(taken);
  const out = [rows.map((r, i) => (gone.has(i) ? lib().ZeroHash
    : hash(keyOf(r.wallet), lib().toBeHex(unitsOf(r.amount), 8))))];
  while (out[out.length - 1].length > 1) {
    const last = out[out.length - 1];
    out.push(Array.from({ length: last.length / 2 }, (_, i) => hash(last[2 * i], last[2 * i + 1])));
  }
  return out;
}

export const parkedRoot = (rows, taken) => levels(rows, taken)[DEPTH][0];

/** The path of unpark for leaf index of the list as it is: the 8 siblings, bottom first. */
export function parkedPath(rows, taken, index) {
  const tree = levels(rows, taken);
  return lib().concat(Array.from({ length: DEPTH }, (_, d) => tree[d][(index >> d) ^ 1]));
}

// --- the files of a relayer

/** The ranges of buckets parked/index.json says are served, adjacent ones as one. */
export function checkHead(data) {
  need(isObject(data) && data.parts === PARTS && Array.isArray(data.buckets),
    'index');
  const out = [];
  for (const r of data.buckets) {
    need(Array.isArray(r) && r.length === 2 && isInt(r[0], BUCKETS) && isInt(r[1], BUCKETS) && r[0] <= r[1], 'range');
    const last = out[out.length - 1];
    need(!last || r[0] > last[1], 'order of the ranges');
    if (last && r[0] === last[1] + 1) last[1] = r[1];
    else out.push([r[0], r[1]]);
  }
  return out;
}

/** The [bucket, index] pairs a part of the index holds for wallet. */
export function checkPart(data, wallet) {
  need(isObject(data) && isObject(data.wallets), 'part');
  if (!Object.hasOwn(data.wallets, wallet)) return [];
  const list = data.wallets[wallet];
  need(Array.isArray(list) && list.length <= BUCKETS, 'entries');
  return list.map((e) => {
    need(Array.isArray(e) && e.length === 2 && isInt(e[0], BUCKETS) && isInt(e[1], ROWS), 'entry');
    return [e[0], e[1]];
  });
}

/** The list of a bucket, of the form a relayer publishes; whether it gives its root is not looked at here. */
export function checkList(data, bucket) {
  need(isObject(data) && data.bucket === bucket, 'bucket');
  const { rows, taken, root } = data;
  need(typeof root === 'string' && /^0x[0-9a-fA-F]{64}$/.test(root), 'root');
  need(Array.isArray(taken) && taken.length <= ROWS && taken.every((n, i) => isInt(n, ROWS)
    && (i === 0 || n > taken[i - 1])), 'taken');
  need(Array.isArray(rows) && rows.length === ROWS, 'rows');
  const gone = new Set(taken);
  let last = '';
  const out = rows.map((r, i) => {
    need(isObject(r) && typeof r.wallet === 'string' && typeof r.amount === 'string', 'row');
    if (r.wallet === '' && r.amount === '') {
      need(gone.has(i), 'blank row');
      return { wallet: '', amount: '' };
    }
    unitsOf(r.amount);
    const key = lib().hexlify(keyOf(r.wallet));
    need(key > last, 'order of the rows');
    last = key;
    return { wallet: r.wallet, amount: r.amount };
  });
  return { rows: out, taken: [...taken], root: root.toLowerCase() };
}

// --- relayers

/**
 * The published trees of the relayers this server names, one for each relayer: two names of one relayer must not
 * count as two. This server's own tree only if it names none.
 */
async function relayerTrees(config, root, options) {
  const tree = `${config.chainId}/${config.registry}/`;
  const urls = new Set();
  const ids = new Set();
  try {
    const { data } = await fetchJson(new URL(tree + 'relayers.json', root).href, options);
    for (const r of data.relayers.slice(0, MAX_RELAYERS)) {
      try {
        const u = new URL(r.url);
        // http only when this page itself is served so (local tests)
        const scheme = u.protocol === 'https:' || (u.protocol === 'http:' && root.startsWith('http:'));
        if (!scheme || u.username || u.password || u.search || u.hash || ids.has(r.id)) continue;
        urls.add(new URL(tree, u.href.replace(/\/*$/, '/')).href);
        if (Number.isInteger(r.id)) ids.add(r.id);
      } catch {
        // not a URL
      }
    }
  } catch {
    // without the list only this server is asked
  }
  return urls.size ? [...urls] : [new URL(tree, root).href];
}

// What a relayer says of wallet: the ranges it serves and the entries it lists; null if it did not answer or cannot
// say. A part it does not have means nothing is parked there; a missing index means it cannot say.
async function ask(url, part, wallet, options) {
  try {
    const ranges = checkHead((await fetchJson(`${url}parked/index.json`, options)).data);
    let entries = [];
    try {
      const got = await fetchJson(`${url}parked/index/${part}.json`,
        { ...options, maxBytes: MAX_PART_BYTES, timeoutMs: options.timeoutMs ?? PART_TIMEOUT_MS });
      entries = checkPart(got.data, wallet);
    } catch (err) {
      if (err.status !== 404) throw err;
    }
    return { url, ranges, entries };
  } catch {
    return null;
  }
}

// The lists of a bucket that give their own root, those of the same root together: the newest (most taken) first.
// Only a root that two relayers show is kept.
async function confirmedLists(answering, bucket, options) {
  const groups = new Map();
  await Promise.all(answering.map(async ({ url }) => {
    try {
      const got = await fetchJson(`${url}parked/${bucket}.json`, { ...options, maxBytes: MAX_LIST_BYTES });
      const list = checkList(got.data, bucket);
      if (parkedRoot(list.rows, list.taken) !== list.root) return;
      if (!groups.has(list.root)) groups.set(list.root, { ...list, by: [] });
      groups.get(list.root).by.push(url);
    } catch {
      // no list, or not one: it confirms nothing
    }
  }));
  return [...groups.values()].filter((g) => g.by.length >= 2)
    .sort((x, y) => y.taken.length - x.taken.length || y.by.length - x.by.length);
}

// The leaf [bucket, index] as the confirmed lists show it; null if they show that it is not this wallet's.
function leafOf(wallet, [bucket, index], lists, answering) {
  const holds = lists.find((g) => !g.taken.includes(index) && g.rows[index].wallet === wallet);
  const taken = lists.some((g) => g.taken.includes(index));
  if (holds) {
    return {
      bucket, index, status: 'offered', amount: holds.rows[index].amount,
      path: parkedPath(holds.rows, holds.taken, index),
      differ: answering.map((a) => a.url).filter((u) => !holds.by.includes(u)), disputed: taken,
    };
  }
  if (taken) return { bucket, index, status: 'taken' };
  return lists.length ? null : { bucket, index, status: 'unconfirmed' };
}

// whether every bucket of ranges `of` is in `ranges`
const covers = (ranges, of) => of.every(([lo, hi]) => ranges.some(([a, b]) => a <= lo && hi <= b));

// Two relayers that list nothing and serve the same buckets, from the first one without a gap, and no relayer that
// serves a bucket they do not.
function agreedNothing(answering) {
  const empty = answering.filter((a) => a.entries.length === 0);
  return empty.some((a) => {
    const same = empty.filter((b) => JSON.stringify(b.ranges) === JSON.stringify(a.ranges));
    const whole = a.ranges.length === 0 || (a.ranges.length === 1 && a.ranges[0][0] === 0);
    return same.length >= 2 && whole && answering.every((b) => covers(a.ranges, b.ranges));
  });
}

/**
 * What is parked for wallet. state is 'found' (leaves to take back), 'unconfirmed', 'taken', 'none' or 'unknown';
 * silent are the relayers that did not answer; left the entries that were not looked at.
 */
export async function lookupParked({ config, wallet, root, fetch, timeoutMs }) {
  const part = indexPart(keyOf(wallet));
  const options = { fetch, timeoutMs };
  const trees = await relayerTrees(config, root, options);
  const answers = await Promise.all(trees.map((url) => ask(url, part, wallet, options)));
  const answering = answers.filter(Boolean);

  // entries named by more relayers first: one relayer cannot crowd out what the others list
  const named = new Map();
  for (const { entries } of answering) {
    for (const key of new Set(entries.map((e) => e.join(':')))) named.set(key, (named.get(key) ?? 0) + 1);
  }
  const all = [...named].map(([key, count]) => ({ at: key.split(':').map(Number), count }))
    .sort((x, y) => y.count - x.count || y.at[0] - x.at[0] || x.at[1] - y.at[1]);
  const shown = all.slice(0, MAX_ENTRIES).map((e) => e.at).sort((x, y) => x[0] - y[0] || x[1] - y[1]);

  const lists = new Map();
  const leaves = [];
  for (const at of shown) {
    if (!lists.has(at[0])) lists.set(at[0], await confirmedLists(answering, at[0], options));
    const leaf = leafOf(wallet, at, lists.get(at[0]), answering);
    if (leaf) leaves.push(leaf);
  }

  const of = (status) => leaves.filter((l) => l.status === status);
  let state = 'unknown';
  if (of('offered').length) state = 'found';
  else if (of('unconfirmed').length) state = 'unconfirmed';
  else if (of('taken').length) state = 'taken';
  else if (agreedNothing(answering)) state = 'none';
  return {
    state, leaves, left: all.length - shown.length,
    total: amountText(of('offered').reduce((sum, l) => sum + unitsOf(l.amount), 0n)),
    silent: trees.filter((_, i) => !answers[i]),
  };
}

/** The six arguments of unpark(owner, bucket, index, amount, path, to); to is left empty: it goes to the owner. */
export function callArgs(wallet, leaf) {
  if (leaf.status !== 'offered') throw new Error('This balance is not confirmed by two relayers.');
  return [['owner', wallet], ['bucket', String(leaf.bucket)], ['index', String(leaf.index)], ['amount', leaf.amount],
    ['path', leaf.path], ['to', '']];
}

/** What the page says of a lookupParked result. */
export function resultText(got) {
  const offered = got.leaves.filter((l) => l.status === 'offered').length;
  const silent = got.silent.length ? ` Relayers that did not answer: ${got.silent.join(', ')}.` : '';
  const more = got.left ? ` These are not all: ${got.left} more entries are not shown.` : '';
  switch (got.state) {
    case 'found':
      return `Parked: ${got.total} csUSDC. It is yours; take it back with ${offered > 1 ? 'these calls' : 'this call'}.`
        + more + (got.leaves.length > offered ? ' Other entries are listed below.' : '') + silent;
    case 'taken':
      return `This parked balance was already taken back: nothing is left to take back.${more}${silent}`;
    case 'unconfirmed':
      return 'A relayer lists a parked balance for this wallet, but it is not confirmed: two relayers must show the '
        + `same list. Try again later.${more}${silent}`;
    case 'none':
      return `Nothing parked for this wallet.${silent}`;
    default:
      return 'It is not known yet whether something is parked for this wallet: two relayers that serve the same '
        + `lists must say so. Try again later.${silent}`;
  }
}

// --- the page

const NETWORKS = { 137: 'Polygon PoS', 80002: 'Polygon Amoy (test network)' };

/** The page's own configuration; get(name) is the content of a meta tag of parked.html. */
export function readParkedConfig(get) {
  const fail = () => new Error('This page is not configured: its operator must set the chain id and the Registry key in parked.html.');
  try {
    const chain = get('bridge-chain-id');
    const registry = get('bridge-registry');
    const token = get('bridge-token');
    if (!/^[1-9][0-9]{0,18}$/.test(chain) || !/^[1-9A-HJ-NP-Za-km-z]{32,44}$/.test(registry)) throw fail();
    if (token) keyOf(token);
    return { chainId: BigInt(chain), registry, token: token || null };
  } catch {
    throw fail();
  }
}

function boot() {
  const $ = (id) => document.getElementById(id);
  const say = (text, error = false) => {
    $('status').textContent = text;
    $('status').className = error ? 'error' : '';
  };
  const el = (tag, text = '') => {
    const e = document.createElement(tag);
    e.textContent = text;
    return e;
  };
  const button = (text, press) => {
    const b = el('button', text);
    b.type = 'button';
    b.addEventListener('click', () => press(b));
    return b;
  };

  if (window.top !== window.self) return say('This page must not be shown inside another page.', true);
  let config;
  try {
    config = readParkedConfig((name) => document.querySelector(`meta[name="${name}"]`)?.content ?? '');
  } catch (err) {
    return say(err.message, true);
  }
  $('about').replaceChildren(el('dt', 'Network of the bridge'),
    el('dd', `${NETWORKS[config.chainId] ?? 'chain'} (chain id ${config.chainId})`),
    el('dt', 'Contract to call'), el('dd', config.token ?? 'Token, the csUSDC contract of the bridge'));
  const root = new URL('../', location.href).href; // the page is served under /claim/
  let turn = 0; // a late answer of an older lookup is dropped

  const reset = () => {
    turn++;
    $('result').hidden = true;
    $('calls').replaceChildren();
    say('');
  };

  const card = (wallet, leaf, again) => {
    const box = el('section');
    box.className = 'note';
    const where = `bucket ${leaf.bucket}, index ${leaf.index}`;
    if (leaf.status === 'taken') {
      box.append(el('h2', 'Already taken back'), el('p', `The balance at ${where} was already taken back.`));
      return box;
    }
    if (leaf.status === 'unconfirmed') {
      box.append(el('h2', 'Not confirmed'),
        el('p', `The entry at ${where} is not shown the same by two relayers, so no call is offered for it.`));
      return box;
    }
    const args = el('dl');
    for (const [name, value] of callArgs(wallet, leaf)) {
      const dd = el('dd');
      dd.append(el('code', value || '(leave empty)'), button('Copy', async (b) => {
        try {
          await navigator.clipboard.writeText(value);
          b.textContent = 'Copied';
        } catch {
          b.textContent = 'Not copied: select the text';
        }
      }));
      args.append(el('dt', name), dd);
    }
    box.append(el('h2', `${leaf.amount} csUSDC`), el('p', 'Call unpark in the Credits wallet with:'), args,
      el('p', 'Another take-back from the same bucket makes this path stale, and the call is then refused: compute it '
        + 'again just before you make the call.'),
      button('Compute it again', again));
    if (leaf.disputed) {
      box.append(el('p', 'Some relayers show this balance as taken already. If it was, the call is refused and you '
        + 'lose only its fee.'));
    }
    if (leaf.differ.length) box.append(el('p', `Not confirmed by: ${leaf.differ.join(', ')}.`));
    return box;
  };

  const look = async () => {
    reset();
    const mine = turn;
    const wallet = $('wallet').value.trim();
    say('Asking the relayers…');
    try {
      const got = await lookupParked({ config, wallet, root });
      if (mine !== turn) return;
      say(resultText(got));
      $('calls').replaceChildren(...got.leaves.map((leaf) => card(wallet, leaf, look)));
      $('result').hidden = got.leaves.length === 0;
    } catch (err) {
      if (mine === turn) say(err.message, true);
    }
  };

  $('lookup').addEventListener('submit', (event) => {
    event.preventDefault();
    return look();
  });
  $('wallet').addEventListener('input', reset);
  const asked = new URLSearchParams(location.search).get('wallet');
  if (asked !== null) $('wallet').value = asked.slice(0, 44);
  $('check').disabled = false;
}

if (typeof document !== 'undefined' && document.getElementById('calls')) boot();
