// The claim page of the bridge. What it trusts: its own configuration (chain id, vault, Registry key, in the
// meta tags of index.html) and what the vault answers through the user's wallet. A relayer's files are only
// data: every signature is recovered here and counts only if it is a current vault signer's over exactly the
// claim that is shown and sent. Text from a relayer never becomes HTML.
//
// ethers is the vendored build, loaded before this module.

const lib = () => globalThis.ethers;

const MAX_U64 = (1n << 64n) - 1n;
const MAX_U256 = (1n << 256n) - 1n;
const MAX_BYTES = 64 << 10; // of a relayer's answer
const TIMEOUT_MS = 5000; // of a whole request, body included
const MAX_RELAYERS = 64;
const URGENT_AFTER = 3600n; // seconds an update waits before the page offers it (spec 4)
// A pause's deadline is at most an hour ahead, so it is offered sooner, while there is time to send it.
const PAUSE_AFTER = 300n;
const PAUSE_MARGIN = 120n;
const URGENT_KINDS = ['signerset', 'pause', 'unpause'];
// The queue is looked through from its newest entry, this many at most: an older one is found by its index.
export const QUEUE_SCAN = 256;
const QUEUE_BATCH = 16;
const SET_ASIDE = MAX_U64; // the unlock time of an entry whose payout failed (spec 6.3)

export const VAULT_ABI = [
  'function claim((uint64 withdrawalId,uint8 kind,address to,uint256 amount,bytes32 creditsTo,address fallbackTo) c, bytes[] sigs) returns (uint8)',
  'function updateSigners((uint64 nonce,address[] signers,bytes32[] nodeWallets,address[] evmWallets,address[] foundersToAdd,bool freezeFounders) s, bytes[] sigs)',
  'function pause((uint64 nonce,uint64 deadline) p, bytes sig)',
  'function unpause((uint64 nonce,bool unfounded) u, bytes[] sigs)',
  'function domainSeparator() view returns (bytes32)',
  'function signers() view returns (address[])',
  'function threshold() view returns (uint256)',
  'function unpauseThreshold() view returns (uint256)',
  'function migrationTime() view returns (uint64)',
  'function claimed(uint64) view returns (bool)',
  'function usdc() view returns (address)',
  'function signerNonce() view returns (uint64)',
  'function nonces(uint8) view returns (uint64)',
  'function pauseNonces(address) view returns (uint64)',
  'function paused() view returns (bool)',
  'function queueTail() view returns (uint256)',
  'function queued(uint256 index) view returns ((uint64 withdrawalId,uint8 kind,bool delayed,bool paid,uint64 unlockTime,uint64 firstSeen,address to,address fallbackTo,uint256 amount,bytes32 creditsTo))',
  'function executeQueuedFrom(uint256 from, uint256 count) returns (uint256 paid)',
  'event ClaimQueued(uint64 indexed withdrawalId, uint256 index, uint64 unlockTime, bool delayed)',
  'error AlreadyClaimed()',
  'error BadClaim()',
  'error FullyPaused()',
  'error PausedClaimRefused()',
  'error InsufficientUserFunds()',
  'error NotEnoughSignatures(uint256 have, uint256 need)',
  'error TooManySignatures(uint256 have, uint256 max)',
  'error BadSignature(uint256 index)',
  'error SignaturesNotSorted(uint256 index)',
  'error NotSigner(address signer)',
  'error BadNonce()',
  'error BadSignerSet()',
  'error PauseDeadline()',
  'error PauseCooldown()',
  'error AlreadyPausedInEpisode()',
  'error NotPaused()',
  'error VaultPaused()',
  'error LowGas()',
  'error TokenRefusesAll()',
];

const REFUSALS = {
  AlreadyClaimed: 'This withdrawal has already been claimed.',
  FullyPaused: 'The vault is fully paused: no claim is accepted for now.',
  PausedClaimRefused: 'The vault is paused and does not accept this claim for now. Try again after the pause.',
  InsufficientUserFunds: 'The vault does not hold enough user funds for this claim.',
  NotSigner: 'The signer set of the vault changed. Look the withdrawal up again.',
  NotEnoughSignatures: 'The vault needs more signatures. Look the withdrawal up again.',
  BadNonce: 'This update has already been applied.',
  VaultPaused: 'The vault is paused: queued claims are paid again after the pause.',
  LowGas: 'The transaction has too little gas for the payout: let the wallet estimate it.',
  TokenRefusesAll: 'USDC refuses all transfers of the vault for now. Nothing is lost: try again later.',
};

export const PAUSE_WARNING = 'This button stops the bridge for everyone: new deposits and large withdrawals are refused until the relayers lift the pause (small claims may still be paid). You pay the gas, and the vault does not refund it to you.';

const CLAIM_TYPES = {
  Claim: [
    { name: 'withdrawalId', type: 'uint64' },
    { name: 'kind', type: 'uint8' },
    { name: 'to', type: 'address' },
    { name: 'amount', type: 'uint256' },
    { name: 'creditsTo', type: 'bytes32' },
    { name: 'fallback', type: 'address' },
  ],
};

// the fields of the urgent updates (spec 6.2)
const UPDATES = {
  signerset: {
    primary: 'SignerSet', method: 'updateSigners',
    fields: [['nonce', 'uint64'], ['signers', 'address[]'], ['nodeWallets', 'bytes32[]'], ['evmWallets', 'address[]'],
      ['foundersToAdd', 'address[]'], ['freezeFounders', 'bool']],
  },
  pause: { primary: 'Pause', method: 'pause', fields: [['nonce', 'uint64'], ['deadline', 'uint64']] },
  unpause: { primary: 'Unpause', method: 'unpause', fields: [['nonce', 'uint64'], ['unfounded', 'bool']] },
};

const domain = (chainId, vault) =>
  ({ name: 'CreditsUsdcVault', version: '1', chainId: BigInt(chainId), verifyingContract: vault });

// --- values from a relayer: strict, so that nothing is rounded or guessed

function decimal(s, max) {
  if (typeof s !== 'string' || s.length > 78 || !/^(0|[1-9][0-9]*)$/.test(s)) throw new Error('bad number');
  const n = BigInt(s);
  if (n > max) throw new Error('number too large');
  return n;
}

function hex(s, bytes) {
  if (typeof s !== 'string' || s.length !== 2 + 2 * bytes || !/^0x[0-9a-fA-F]*$/.test(s)) throw new Error('bad hex');
  return s.toLowerCase();
}

const address = (s) => lib().getAddress(hex(s, 20));
const isZero = (s) => /^0x0*$/.test(s);

/** The claim of a claim or withdrawal file, if the vault would take it at all (UsdcVault._validateClaim). */
function parseClaim(f, vault) {
  const claim = {
    withdrawalId: decimal(f.withdrawalId, MAX_U64),
    kind: f.kind,
    to: address(f.to),
    amount: decimal(f.amount, MAX_U256),
    creditsTo: hex(f.creditsTo, 32),
    fallbackTo: address(f.fallback),
  };
  const bad = claim.amount === 0n || isZero(claim.to) || claim.to.toLowerCase() === vault?.toLowerCase()
    || (claim.kind === 0 ? !isZero(claim.creditsTo) || !isZero(claim.fallbackTo)
      : claim.kind !== 1 || isZero(claim.creditsTo) || isZero(claim.fallbackTo));
  if (bad) throw new Error('not a claim the vault takes');
  return claim;
}

const message = (c) => ({
  withdrawalId: c.withdrawalId, kind: c.kind, to: c.to, amount: c.amount, creditsTo: c.creditsTo,
  fallback: c.fallbackTo,
});

const claimHash = (c) => lib().TypedDataEncoder.from(CLAIM_TYPES).hash(message(c));

/** The EIP-712 typed data of the claim of claimFile for the vault on chainId. */
export function claimTypedData(chainId, vault, claimFile) {
  const f = claimFile;
  return {
    domain: domain(chainId, vault),
    types: CLAIM_TYPES,
    message: {
      withdrawalId: BigInt(f.withdrawalId), kind: Number(f.kind), to: f.to, amount: BigInt(f.amount),
      creditsTo: f.creditsTo, fallback: f.fallback,
    },
  };
}

// The signer of digest, by the rules of the vault: 65 bytes, v 27 or 28, low s.
function recover(digest, signature) {
  const sig = hex(signature, 65);
  const v = sig.slice(130);
  if (v !== '1b' && v !== '1c') throw new Error('bad v');
  // Signature.from refuses a high s
  return lib().recoverAddress(digest, lib().Signature.from(sig)).toLowerCase();
}

const bySigner = (sigs) =>
  [...sigs.keys()].sort((x, y) => (BigInt(x) < BigInt(y) ? -1 : 1)).map((k) => sigs.get(k));

/** The claims that current signers signed, each with its signatures: digest -> {claim, sigs: signer -> sig}. */
function signatureGroups(files, signerSet) {
  const members = new Set(signerSet.map((s) => s.toLowerCase()));
  const groups = new Map();
  for (const f of files) {
    try {
      const claim = parseClaim(f, f.vault);
      const chainId = decimal(f.chainId, MAX_U256);
      const digest = lib().TypedDataEncoder.hash(domain(chainId, address(f.vault)), CLAIM_TYPES, message(claim));
      const signer = recover(digest, f.signature);
      if (!members.has(signer)) continue;
      if (!groups.has(digest)) groups.set(digest, { claim, sigs: new Map() });
      groups.get(digest).sigs.set(signer, f.signature.toLowerCase());
    } catch {
      // rubbish from a relayer counts for nothing
    }
  }
  return [...groups.values()];
}

/**
 * The claim that at least threshold signers of signerSet signed, with their signatures sorted by signer.
 * All of them are kept: the vault delays less with a whitelist majority among them.
 */
export function collectSignatures(files, signerSet, threshold) {
  const need = Number(threshold);
  if (!Number.isInteger(need) || need < 1) throw new Error('bad threshold');
  const full = signatureGroups(files, signerSet).filter((g) => g.sigs.size >= need);
  if (full.length === 0) throw new Error('not enough signatures');
  if (full.length > 1) throw new Error('conflicting signatures for this withdrawal: do not claim, report it');
  return { claim: full[0].claim, sigs: bySigner(full[0].sigs) };
}

/**
 * The withdrawal record that t or more signers of signerSet publish identically, by its claim hash; else null.
 * answers is {claim, record} of each relayer. A record is unsigned: it counts for the signer whose signature the
 * relayer's claim file carries, once per record, and not at all without one (review G6 M-7).
 */
export function agreeingRecords(answers, t, signerSet) {
  const count = new Map();
  for (const a of answers) {
    try {
      const hash = claimHash(parseClaim(a.record));
      const signers = signatureGroups([a.claim], signerSet).flatMap((g) => [...g.sigs.keys()]);
      const seen = count.get(hash) ?? { record: a.record, signers: new Set() };
      for (const s of signers) seen.signers.add(s);
      count.set(hash, seen);
    } catch {
      // not a record
    }
  }
  const full = [...count.values()].filter((s) => s.signers.size >= Number(t));
  return full.length === 1 ? full[0].record : null;
}

const vaultInterface = () => new (lib().Interface)(VAULT_ABI);

/** The calldata of UsdcVault.claim; sigs sorted by signer, as collectSignatures gives them. */
export function encodeClaimCall(claim, sigs) {
  return vaultInterface().encodeFunctionData('claim', [claim, sigs]);
}

/** A migration claim (kind 1) is sent only from migrationTime: before it the vault pays the fallback at once. */
export function claimableNow(claim, nowSec, migrationTime) {
  return claim.kind !== 1 || (BigInt(migrationTime) > 0n && BigInt(nowSec) >= BigInt(migrationTime));
}

// --- urgent updates

/**
 * The update files that are urgent and are the next one the vault would take: a signer set or an unpause
 * published more than an hour ago; a pause published 5 minutes ago or more whose deadline is still 2 minutes
 * away or more. Each file carries `at`, the second its relayer published it. appliedNonces is
 * {signerset, unpause, pause: {signer: nonce}} as the vault has them.
 */
export function urgentUpdates(updateFiles, nowSec, appliedNonces) {
  const now = BigInt(nowSec);
  return updateFiles.filter((f) => {
    try {
      if (!URGENT_KINDS.includes(f.kind) || typeof f.at !== 'bigint') return false;
      const pause = f.kind === 'pause';
      if (pause ? now - f.at < PAUSE_AFTER : now - f.at <= URGENT_AFTER) return false;
      const applied = pause ? appliedNonces.pause[f.signer.toLowerCase()] : appliedNonces[f.kind];
      if (applied === undefined || decimal(f.message.message.nonce, MAX_U64) !== BigInt(applied) + 1n) return false;
      return !pause || decimal(f.message.message.deadline, MAX_U64) - now >= PAUSE_MARGIN;
    } catch {
      return false;
    }
  });
}

function typed(type, v) {
  if (type.endsWith('[]')) {
    if (!Array.isArray(v) || v.length > MAX_RELAYERS) throw new Error('bad list');
    return v.map((e) => typed(type.slice(0, -2), e));
  }
  if (type === 'uint64') return decimal(v, MAX_U64);
  if (type === 'address') return address(v);
  if (type === 'bytes32') return hex(v, 32);
  if (v === true || v === 'true') return true;
  if (v === false || v === 'false') return false;
  throw new Error('bad bool');
}

/**
 * The updates of files that `required` signers of signerSet signed: [{kind, message, sigs}]. The types and
 * the domain are the page's, never the file's.
 */
export function collectUpdate(files, config, signerSet, required) {
  const members = new Set(signerSet.map((s) => s.toLowerCase()));
  const groups = new Map();
  for (const f of files) {
    try {
      if (!URGENT_KINDS.includes(f.kind)) continue;
      const { primary, fields } = UPDATES[f.kind];
      const msg = Object.fromEntries(fields.map(([name, type]) => [name, typed(type, f.message.message[name])]));
      const types = { [primary]: fields.map(([name, type]) => ({ name, type })) };
      const digest = lib().TypedDataEncoder.hash(domain(config.chainId, config.vault), types, msg);
      const signer = recover(digest, f.signature);
      // a pause's nonce is its signer's own
      if (!members.has(signer) || (f.kind === 'pause' && signer !== f.signer.toLowerCase())) continue;
      if (!groups.has(digest)) groups.set(digest, { kind: f.kind, message: msg, sigs: new Map() });
      groups.get(digest).sigs.set(signer, f.signature.toLowerCase());
    } catch {
      // rubbish
    }
  }
  return [...groups.values()].filter((g) => g.sigs.size >= Number(required))
    .map((g) => ({ ...g, sigs: bySigner(g.sigs) }));
}

export function encodeUpdateCall(update) {
  const { method } = UPDATES[update.kind];
  return vaultInterface().encodeFunctionData(method,
    [update.message, update.kind === 'pause' ? update.sigs[0] : update.sigs]);
}

// --- configuration

/** The page's own configuration; get(name) is the content of a meta tag of index.html. */
export function readConfig(get) {
  const fail = () => new Error('This page is not configured: its operator must set the chain id, the vault and the Registry key in index.html.');
  try {
    const chainId = decimal(get('bridge-chain-id'), MAX_U64);
    const vault = address(get('bridge-vault'));
    const registry = get('bridge-registry');
    if (chainId === 0n || isZero(vault) || !/^[1-9A-HJ-NP-Za-km-z]{32,44}$/.test(registry)) throw fail();
    return { chainId, vault, registry };
  } catch {
    throw fail();
  }
}

// --- relayers

/** One relayer file as JSON, within a time and a size limit; `at` is its Last-Modified second, or null. */
export async function fetchJson(url, { fetch = globalThis.fetch, timeoutMs = TIMEOUT_MS, maxBytes = MAX_BYTES } = {}) {
  const stop = new AbortController();
  const timer = setTimeout(() => stop.abort(new Error('relayer too slow')), timeoutMs);
  try {
    const res = await fetch(url, {
      signal: stop.signal, credentials: 'omit', referrerPolicy: 'no-referrer', cache: 'no-store',
    });
    if (!res.ok) throw Object.assign(new Error('relayer has no such file'), { status: res.status });
    const reader = res.body.getReader();
    const text = new TextDecoder();
    let body = '';
    for (let size = 0; ;) {
      const { done, value } = await reader.read();
      if (done) break;
      size += value.byteLength;
      if (size > maxBytes) throw new Error('relayer answer too large');
      body += text.decode(value, { stream: true });
    }
    const at = Date.parse(res.headers.get('Last-Modified') ?? '');
    return { data: JSON.parse(body + text.decode()), at: Number.isNaN(at) ? null : BigInt(Math.floor(at / 1000)) };
  } finally {
    clearTimeout(timer);
    stop.abort(); // what was not read is not wanted
  }
}

/** The relayers' published trees: the one of this page's server and those of relayers.json. */
async function sources(config, root, options) {
  const tree = `${config.chainId}/${config.registry}/`;
  const out = new Set([new URL(tree, root).href]);
  try {
    const { data } = await fetchJson(new URL(tree + 'relayers.json', root).href, options);
    for (const r of data.relayers.slice(0, MAX_RELAYERS)) {
      try {
        const u = new URL(r.url);
        // http only when this page itself is served so (local tests)
        const scheme = u.protocol === 'https:' || (u.protocol === 'http:' && root.startsWith('http:'));
        if (!scheme || u.username || u.password || u.search || u.hash) continue;
        out.add(new URL(tree, u.href.replace(/\/*$/, '/')).href);
      } catch {
        // not a URL
      }
    }
  } catch {
    // without the list only this server is asked
  }
  return [...out];
}

// --- the vault, through the user's wallet

async function read(request, config, name, ...args) {
  const iface = vaultInterface();
  const data = iface.encodeFunctionData(name, args);
  const result = await request({ method: 'eth_call', params: [{ to: config.vault, data }, 'latest'] });
  return iface.decodeFunctionResult(name, result)[0];
}

async function checkVault(request, config) {
  const chain = BigInt(await request({ method: 'eth_chainId' }));
  if (chain !== config.chainId) {
    throw new Error(`Wrong network: your wallet is on ${networkName(chain)}. Switch it to ${networkName(config.chainId)}.`);
  }
  let separator;
  try {
    separator = await read(request, config, 'domainSeparator');
  } catch {
    separator = null;
  }
  if (separator !== lib().TypedDataEncoder.hashDomain(domain(config.chainId, config.vault))) {
    throw new Error('Could not confirm that the configured address is the bridge vault on this network. Do not claim from here.');
  }
}

const blockTime = async (request) =>
  BigInt((await request({ method: 'eth_getBlockByNumber', params: ['latest', false] })).timestamp);

function refusal(err) {
  for (const data of [err?.data, err?.data?.data, err?.data?.originalError?.data, err?.error?.data]) {
    if (typeof data !== 'string') continue;
    let name;
    try {
      name = vaultInterface().parseError(data)?.name;
    } catch {
      continue;
    }
    if (name) return REFUSALS[name] ?? `The vault refuses this call (${name}).`;
  }
  return 'The vault refuses this call, or the wallet could not simulate it.';
}

// The result of the call, simulated; throws the reason it would fail.
async function simulate(request, tx) {
  try {
    return await request({ method: 'eth_call', params: [tx, 'latest'] });
  } catch (err) {
    throw new Error(refusal(err));
  }
}

/**
 * Looks up withdrawal id. status is 'ready', 'held' (a migration claim before migrationTime), 'claimed' or
 * 'waiting'; claim and sigs are there only once `need` current signers signed that very claim.
 */
export async function loadClaim({ config, id, request, root, fetch, timeoutMs }) {
  await checkVault(request, config);
  const options = { fetch, timeoutMs };
  const trees = await sources(config, root, options);
  const answers = await Promise.all(trees.map(async (tree) => {
    const [claim, record] = await Promise.allSettled(['claims', 'withdrawals']
      .map((dir) => fetchJson(`${tree}${dir}/${id}.json`, options)));
    return { claim: claim.value?.data, record: record.value?.data };
  }));
  const ours = (f) => f && typeof f === 'object' && f.chainId === String(config.chainId) && f.withdrawalId === String(id);
  const ourClaim = (f) => ours(f) && typeof f.vault === 'string' && f.vault.toLowerCase() === config.vault.toLowerCase();
  const files = answers.map((a) => a.claim).filter(ourClaim);

  const [signers, need, claimed] = await Promise.all(
    [['signers'], ['threshold'], ['claimed', id]].map((c) => read(request, config, ...c)));
  const out = {
    status: claimed ? 'claimed' : 'waiting', id, need: Number(need), total: trees.length, signers: signers.length,
    answered: answers.filter((a) => a.claim !== undefined || a.record !== undefined).length,
  };
  out.have = Math.max(0, ...signatureGroups(files, [...signers]).map((g) => g.sigs.size));
  if (out.have < out.need) return out;
  const { claim, sigs } = collectSignatures(files, [...signers], need);
  const record = agreeingRecords(answers.map((a) => (
    { claim: ourClaim(a.claim) ? a.claim : undefined, record: ours(a.record) ? a.record : undefined })), need,
  [...signers]);
  if (record && claimHash(parseClaim(record)) !== claimHash(claim)) {
    throw new Error('The relayers disagree: the published withdrawal records are not the signed claim. Do not claim.');
  }
  Object.assign(out, { claim, sigs, have: sigs.length, token: await read(request, config, 'usdc') });
  if (claimed) return out;
  if (claim.kind === 1) {
    out.migrationTime = await read(request, config, 'migrationTime');
    if (!claimableNow(claim, await blockTime(request), out.migrationTime)) return { ...out, status: 'held' };
  }
  out.status = 'ready';
  try {
    const result = await simulate(request, { to: config.vault, data: encodeClaimCall(claim, sigs) });
    out.outcome = vaultInterface().decodeFunctionResult('claim', result)[0] === 0n ? 'paid' : 'queued';
  } catch (err) {
    out.refused = err.message;
  }
  return out;
}

// tx with its gas limit: the estimate, a fifth of it and 30,000 more, as the relayers send theirs. What a call needs may
// grow before it lands: the first claim of an hour opens a new bucket of the vault's daily sum. Unused gas is not
// paid. Without an estimate the wallet makes its own.
async function withGas(request, tx) {
  try {
    const gas = BigInt(await request({ method: 'eth_estimateGas', params: [tx] }));
    return { ...tx, gas: '0x' + (gas + gas / 5n + 30_000n).toString(16) };
  } catch {
    return tx;
  }
}

// Simulates data from the user's account, then asks the wallet to send it.
async function send(config, request, data) {
  const [from] = await request({ method: 'eth_requestAccounts' });
  let tx = { from, to: config.vault, data };
  await simulate(request, tx);
  tx = await withGas(request, tx);
  await checkVault(request, config); // the account prompt takes time: the network may have changed
  return request({ method: 'eth_sendTransaction', params: [tx] });
}

// --- the vault's queue: a queued claim is paid only when somebody calls the vault for it

/**
 * The queue index of the ClaimQueued event of transaction hash for withdrawal id, null when it has none (paid at
 * once, or not mined in the time given). Only a log of the configured vault counts.
 */
export async function queuedIndexOf({ config, id, hash, request, tries = 30, waitMs = 2000 }) {
  const iface = vaultInterface();
  for (let i = 0; i < tries; i++) {
    const receipt = await request({ method: 'eth_getTransactionReceipt', params: [hash] });
    if (receipt) {
      for (const log of receipt.logs ?? []) {
        if (String(log.address).toLowerCase() !== config.vault.toLowerCase()) continue;
        let event;
        try {
          event = iface.parseLog(log);
        } catch {
          continue;
        }
        if (event?.name === 'ClaimQueued' && event.args.withdrawalId === BigInt(id)) return event.args.index;
      }
      return null;
    }
    await new Promise((done) => setTimeout(done, waitMs));
  }
  return null;
}

async function simulatePay(request, config, index, from) {
  const data = vaultInterface().encodeFunctionData('executeQueuedFrom', [index, 1n]);
  const result = await simulate(request, { ...(from ? { from } : {}), to: config.vault, data });
  return { data, pays: vaultInterface().decodeFunctionResult('executeQueuedFrom', result)[0] === 1n };
}

/**
 * The entry of withdrawal id in the vault's queue. hint is an index to try first (typed, or read from the claim's
 * transaction). Nothing is kept in the browser.
 * The search is bounded: the hint, then the newest QUEUE_SCAN entries. found false with complete true says that the
 * queue does not hold it (the claim was paid at once); with complete false, that older entries were not read.
 * state is 'paid', 'waiting' (until unlockTime), 'payable', 'limit' (unlocked, the daily limit holds it back now),
 * 'aside' (its payout failed; retry says that it would be paid now) or 'refused' (why says it).
 */
export async function loadQueued({ config, id, request, hint = null }) {
  await checkVault(request, config);
  const want = BigInt(id);
  const tail = await read(request, config, 'queueTail');
  const entry = async (i) => {
    const q = await read(request, config, 'queued', i);
    return q.withdrawalId === want && q.amount > 0n ? q : null;
  };
  let index = null;
  let q = null;
  if (hint !== null && BigInt(hint) < tail) {
    q = await entry(BigInt(hint));
    if (q) index = BigInt(hint);
  }
  const low = tail > BigInt(QUEUE_SCAN) ? tail - BigInt(QUEUE_SCAN) : 0n;
  for (let top = tail; !q && top > low;) {
    const from = top - low > BigInt(QUEUE_BATCH) ? top - BigInt(QUEUE_BATCH) : low;
    const batch = await Promise.all(Array.from({ length: Number(top - from) }, (_, k) => entry(top - 1n - BigInt(k))));
    const at = batch.findIndex((e) => e !== null);
    if (at >= 0) {
      q = batch[at];
      index = top - 1n - BigInt(at);
    }
    top = from;
  }
  if (!q) return { found: false, complete: low === 0n, scanned: Number(tail - low), tail };
  const out = { found: true, index, withdrawalId: want, kind: Number(q.kind), to: q.to, amount: q.amount,
    unlockTime: q.unlockTime, delayed: q.delayed };
  if (q.paid) return { ...out, state: 'paid' };
  const aside = q.unlockTime === SET_ASIDE;
  if (!aside && q.unlockTime > await blockTime(request)) return { ...out, state: 'waiting' };
  try {
    const { pays } = await simulatePay(request, config, index);
    if (aside) return { ...out, state: 'aside', retry: pays };
    return { ...out, state: pays ? 'payable' : 'limit' };
  } catch (err) {
    return { ...out, state: 'refused', why: err.message };
  }
}

/**
 * Pays the queued claim of a loadQueued result from the user's wallet: executeQueuedFrom(index, 1). The entry is
 * read again, and nothing is sent unless the simulation, from the user's account, pays exactly that entry.
 */
export async function sendQueued({ config, queued, request }) {
  await checkVault(request, config);
  if (!queued?.found) throw new Error('No queued claim to pay.');
  const q = await read(request, config, 'queued', queued.index);
  if (q.withdrawalId !== queued.withdrawalId || q.amount !== queued.amount) {
    throw new Error('The queue changed. Look the withdrawal up again.');
  }
  if (q.paid) throw new Error('This queued claim has been paid already.');
  const [from] = await request({ method: 'eth_requestAccounts' });
  const { data, pays } = await simulatePay(request, config, queued.index, from);
  if (!pays) throw new Error('The vault would not pay this claim now. Look the withdrawal up again.');
  const tx = await withGas(request, { from, to: config.vault, data });
  await checkVault(request, config); // the account prompt takes time: the network may have changed
  return request({ method: 'eth_sendTransaction', params: [tx] });
}

const utc = (seconds) => new Date(Number(seconds) * 1000).toUTCString();

/** What the page says of a claimed withdrawal, from its loadQueued result. */
export function queuedText(q) {
  if (!q.found) {
    return q.complete ? 'This withdrawal has been paid.'
      : 'This withdrawal has been claimed, and most likely paid. If it is still waiting, enter its place in the queue '
        + '(the ClaimQueued event of your claim transaction shows it).';
  }
  const collect = 'press “Collect my USDC”';
  switch (q.state) {
    case 'paid':
      return 'This withdrawal has been paid.';
    case 'waiting':
      return `Not paid yet: it has to wait until ${utc(q.unlockTime)}. Then the relayers usually pay it; you can also `
        + `come back and ${collect}.`;
    case 'payable':
      return `The wait is over: ${collect} (you pay the gas), or let the relayers do it.`;
    case 'limit':
      return 'Not paid yet: the vault has reached its limit for the last 24 hours. The relayers usually pay it as soon '
        + 'as there is room; you can also look here again in a few hours.';
    case 'aside':
      return q.retry ? `The payment failed, but it would work now: ${collect}.`
        : 'The payment failed and would fail again now (USDC refuses the address or the transfer, or the vault has '
          + 'reached its daily limit). It stays yours: look here again later.';
    default:
      return `Not paid yet. ${q.why}`;
  }
}

const usdcOf = (amount) => `${lib().formatUnits(amount, 6).replace(/\.0$/, '')} USDC`;

/** What a person gets from a queued claim, as [name, line, ...]. */
export const queuedRows = (q) => [['You receive on Polygon', usdcOf(q.amount)], ['At this address', q.to]];

/** What a person gets from a loadClaim result with its claim, as [name, line, ...]. */
export function claimRows({ claim: c }) {
  if (c.kind !== 1) {
    return [['You receive on Polygon', usdcOf(c.amount)], ['At this address', c.to], ['It costs you', 'the Polygon gas']];
  }
  return [['Moved to the new vault', usdcOf(c.amount), c.to], ['For your Credits wallet (hex)', c.creditsTo],
    ['If the new vault does not take it, paid to', c.fallbackTo], ['It costs you', 'the Polygon gas']];
}

/** The technical details of a loadClaim result, as [name, value]. */
export const claimDetails = (got) => [['Withdrawal number', String(got.id)], ['USDC contract', got.token],
  ['Signatures', `${got.have} of the ${got.need} needed`]];

/** What the page says of a withdrawal without the signatures it needs. */
export const waitingText = (got) => (got.answered === 0
  ? 'No relayer has this withdrawal yet: check the number, or try again in a few minutes.'
  : `Not ready yet: ${got.have} of ${got.need} signatures. Try again in a few minutes.`);

/** Whether the page offers to pay the queued claim of q now. */
export const payable = (q) => Boolean(q?.found) && (q.state === 'payable' || (q.state === 'aside' && q.retry));

/** What the page says of a claim that is ready to send; signers is how many the vault has. */
export function readyText(got, signers) {
  if (got.outcome !== 'queued') return 'Ready. Press “Claim” and you are paid at once.';
  const more = got.have < signers
    ? ` ${got.have} of ${signers} relayers have signed: in a few minutes, with more signatures, it may be paid at once.`
    : '';
  return 'Ready, but this withdrawal has to wait (it is large, or the vault has reached its daily limit). Press “Claim” '
    + `now: when the wait is over the relayers usually pay it, and you can also collect it here.${more}`;
}

/** Sends the claim of a loadClaim result: the very claim and signatures that were shown. */
export async function sendClaim({ config, loaded, request }) {
  await checkVault(request, config);
  const { claim, sigs } = loaded;
  if (!claim) throw new Error('Not enough signatures.');
  if (await read(request, config, 'claimed', claim.withdrawalId)) throw new Error(REFUSALS.AlreadyClaimed);
  if (claim.kind === 1
    && !claimableNow(claim, await blockTime(request), await read(request, config, 'migrationTime'))) {
    throw new Error('A migration claim is not yet open for sending: the new vault is not effective.');
  }
  return send(config, request, encodeClaimCall(claim, sigs));
}

/**
 * The urgent updates to offer (urgentUpdates) that have the signatures they need. A pause needs one signature:
 * one is returned, the first that the vault takes in a simulation, and none while it is already paused.
 */
export async function loadUpdates({ config, request, root, fetch, timeoutMs }) {
  await checkVault(request, config);
  const vault = (...c) => read(request, config, ...c);
  const [signers, signerNonce, unpauseNonce, paused, unpauseNeed, now] = await Promise.all([
    vault('signers'), vault('signerNonce'), vault('nonces', 3), vault('paused'), vault('unpauseThreshold'),
    blockTime(request),
  ]);
  const pause = {};
  for (const s of signers) pause[s.toLowerCase()] = await vault('pauseNonces', s);
  const names = [['signerset', signerNonce + 1n], ...(paused ? [['unpause', unpauseNonce + 1n]]
    : [...new Set(Object.values(pause))].map((n) => ['pause', n + 1n]))];
  const options = { fetch, timeoutMs };
  const trees = await sources(config, root, options);
  const files = (await Promise.all(trees.map(async (tree) => {
    const got = await Promise.allSettled(names.map(async ([kind, nonce]) => {
      const { data, at } = await fetchJson(`${tree}updates/${kind}-${nonce}.json`, options);
      return { ...data, kind, at };
    }));
    return got.filter((g) => g.status === 'fulfilled').map((g) => g.value);
  }))).flat();
  const old = urgentUpdates(files, now, { signerset: signerNonce, unpause: unpauseNonce, pause });
  const need = { signerset: Math.floor(signers.length / 2) + 1, unpause: Number(unpauseNeed), pause: 1 };
  const signed = (kind) => collectUpdate(old.filter((f) => f.kind === kind), config, [...signers], need[kind]);
  const out = [...signed('signerset'), ...(paused ? signed('unpause') : [])];
  if (paused) return out;
  for (const update of signed('pause')) {
    for (const sig of update.sigs) {
      const one = { ...update, sigs: [sig] };
      try {
        await simulate(request, { to: config.vault, data: encodeUpdateCall(one) });
        return [one, ...out];
      } catch {
        // this signer may not pause now; another may
      }
    }
  }
  return out;
}

export async function sendUpdate({ config, update, request }) {
  await checkVault(request, config);
  if (update.kind === 'pause') {
    if (await read(request, config, 'paused')) throw new Error('The bridge is already paused.');
    if (update.message.deadline - await blockTime(request) < PAUSE_MARGIN) {
      throw new Error('This pause is about to expire: reload the page.');
    }
  }
  return send(config, request, encodeUpdateCall(update));
}

// --- the page

const NETWORKS = { 1: 'Ethereum', 137: 'Polygon PoS', 31337: 'Private test network',
  80002: 'Polygon Amoy (test network)' };
const networkName = (id) => NETWORKS[id] ?? `chain ${id}`;
const EXPLORERS = { 137: 'https://polygonscan.com', 80002: 'https://amoy.polygonscan.com' };

function boot() {
  const $ = (id) => document.getElementById(id);
  const say = (text, error = false) => {
    $('status').textContent = text;
    $('status').className = error ? 'error' : '';
  };
  const el = (tag, text) => {
    const e = document.createElement(tag);
    e.textContent = text;
    return e;
  };
  const rows = (list, pairs) => list.replaceChildren(
    ...pairs.flatMap(([k, ...lines]) => [el('dt', k), ...lines.map((line) => el('dd', line))]));

  if (window.top !== window.self) return say('This page must not be shown inside another page.', true);
  let config;
  try {
    config = readConfig((name) => document.querySelector(`meta[name="${name}"]`)?.content ?? '');
  } catch (err) {
    return say(err.message, true);
  }
  const network = `${NETWORKS[config.chainId] ?? 'chain'} (chain id ${config.chainId})`;
  // the vault's contract, for whoever wants to look at it; a private network has no explorer
  const explorer = EXPLORERS[config.chainId];
  const contract = el(explorer ? 'a' : 'span', config.vault);
  if (explorer) {
    Object.assign(contract, { href: `${explorer}/address/${config.vault}`, target: '_blank', rel: 'noopener noreferrer' });
  }
  rows($('about'), [['Network', network], ['Vault contract', '']]);
  $('about').lastElementChild.append(contract);
  if (!window.ethereum) {
    return say('No wallet found. Open this page in a browser with a Polygon wallet, or in your wallet’s browser.', true);
  }
  const request = (args) => window.ethereum.request(args);
  const root = new URL('../', location.href).href; // the page is served under /claim/

  let loaded = null;
  let queued = null;
  let turn = 0; // a late answer of an older lookup is dropped
  const reset = () => {
    turn++;
    loaded = null;
    queued = null;
    $('result').hidden = true;
    $('send').disabled = true;
    $('pay').hidden = true;
    $('pay').disabled = true;
  };

  const show = (got, q = null) => {
    const c = got.claim;
    rows($('details'), q?.found ? queuedRows(q) : c ? claimRows(got) : []);
    rows($('more'), [...(c ? claimDetails(got) : [['Withdrawal number', String(got.id)]]),
      ...(q?.found ? [['Place in the queue', String(q.index)]] : [])]);
    $('result').hidden = !c && !q?.found; // no record without the signatures, or the vault's own entry
    $('send').hidden = got.status !== 'ready' || Boolean(got.refused);
    $('send').disabled = $('send').hidden;
    $('pay').hidden = !payable(q);
    $('pay').disabled = $('pay').hidden;
    $('index-row').hidden = !(q && !q.found && !q.complete);
    if (got.status === 'claimed') {
      say(q ? queuedText(q) : 'This withdrawal has been claimed. Whether it was paid could not be read: try again.');
    } else if (got.status === 'waiting') {
      say(waitingText(got));
    } else if (got.status === 'held') {
      say(got.migrationTime > 0n
        ? `This is a migration claim. It can be sent from ${new Date(Number(got.migrationTime) * 1000).toUTCString()}.`
        : 'This is a migration claim. The new vault is not set yet: come back later.');
    } else if (got.refused) {
      say(got.refused, true);
    } else {
      say(readyText(got, got.signers));
    }
  };

  // the queue index typed by the user, or read from the claim's transaction
  const hintOf = () => {
    try {
      return decimal($('index').value.trim(), MAX_U256);
    } catch {
      return null;
    }
  };
  const queueOf = async (id) => {
    try {
      return await loadQueued({ config, id, request, hint: hintOf() });
    } catch {
      return null;
    }
  };

  $('lookup').addEventListener('submit', async (event) => {
    event.preventDefault();
    reset();
    const mine = turn;
    let id;
    try {
      id = decimal($('id').value.trim(), MAX_U64);
    } catch {
      return say('Enter the number of the withdrawal: a whole number.', true);
    }
    say('Looking the withdrawal up…');
    try {
      const got = await loadClaim({ config, id, request, root });
      const q = got.status === 'claimed' ? await queueOf(id) : null;
      if (mine !== turn) return;
      loaded = got;
      queued = q;
      show(got, q);
    } catch (err) {
      if (mine === turn) say(err.message, true);
    }
  });
  $('id').addEventListener('input', () => {
    reset();
    $('index').value = '';
    $('index-row').hidden = true;
    say('');
  });

  $('send').addEventListener('click', async () => {
    if (!loaded) return;
    $('send').disabled = true;
    say('Check the transaction in your wallet.');
    try {
      const sent = loaded;
      const mine = turn;
      const hash = await sendClaim({ config, loaded: sent, request });
      say(`Sent. Transaction ${hash}. Waiting for it to be confirmed…`);
      // a claim the vault queued is paid only by a second call: say so, and keep its index
      const index = await queuedIndexOf({ config, id: sent.id, hash, request }).catch(() => null);
      if (mine !== turn) return;
      if (index === null) {
        say(`Sent. Transaction ${hash}. Your wallet shows when it is confirmed; look the withdrawal up again to see `
          + 'whether it was paid or has to wait.');
        return;
      }
      $('index').value = String(index);
      const q = await queueOf(sent.id);
      if (mine !== turn) return;
      queued = q;
      show({ ...sent, status: 'claimed' }, q);
    } catch (err) {
      say(err.message, true);
      $('send').disabled = false;
    }
  });

  $('pay').addEventListener('click', async () => {
    if (!queued) return;
    $('pay').disabled = true;
    say('Check the transaction in your wallet.');
    try {
      const hash = await sendQueued({ config, queued, request });
      say(`Sent. Transaction ${hash}. Your wallet shows when it is confirmed; look the withdrawal up again to see it paid.`);
    } catch (err) {
      say(err.message, true);
      $('pay').disabled = false;
    }
  });

  const urgent = async () => {
    let list = [];
    try {
      list = await loadUpdates({ config, request, root });
    } catch {
      // the lookup reports what is wrong; this part stays hidden
    }
    $('urgent-list').replaceChildren(...list.map((u) => {
      const box = document.createElement('div');
      const facts = document.createElement('dl');
      rows(facts, [['Update', UPDATES[u.kind].primary],
        ...Object.entries(u.message).map(([k, v]) => [k, k === 'deadline' ? new Date(Number(v) * 1000).toUTCString()
          : Array.isArray(v) ? v.join(' ') || 'none' : String(v)]),
        ['Signatures', String(u.sigs.length)]]);
      const pause = u.kind === 'pause';
      const button = el('button', pause ? 'Pause the bridge at my own cost'
        : `Submit ${UPDATES[u.kind].primary} at my own cost`);
      button.type = 'button';
      const result = el('p', '');
      result.setAttribute('role', 'status');
      button.addEventListener('click', async () => {
        button.disabled = true;
        result.textContent = 'Check the transaction in your wallet.';
        try {
          result.textContent = `Sent. Transaction ${await sendUpdate({ config, update: u, request })}.`;
        } catch (err) {
          result.textContent = err.message;
          button.disabled = false;
        }
      });
      box.append(facts, ...(pause ? [el('p', PAUSE_WARNING)] : []), button, result);
      return box;
    }));
    $('urgent').hidden = list.length === 0;
  };

  window.ethereum.on?.('chainChanged', () => {
    reset();
    say('The network changed. Look the withdrawal up again.');
    urgent();
  });
  window.ethereum.on?.('accountsChanged', () => {
    reset();
    say('The account changed. Look the withdrawal up again.');
  });

  const asked = new URLSearchParams(location.search).get('id');
  $('check').disabled = false;
  if (asked !== null) $('id').value = asked.slice(0, 20);
  urgent();
}

// parked.js imports this module: it starts only on the claim page
if (typeof document !== 'undefined' && document.getElementById('urgent')) boot();
