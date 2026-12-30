// Tests of the deposit page: node --test relayer/claimpage/ (Node 20). No network, no dependency beyond the
// vendored ethers. The wallet, the vault and USDC are a small model here; harness/depositpage.mjs runs the same code
// against the real contracts on Anvil.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createHash, createPrivateKey, createPublicKey, generateKeyPairSync } from 'node:crypto';

const read = (rel) => readFileSync(new URL(rel, import.meta.url), 'utf8');

// as in the browser: the UMD build sets the global, the module reads it
new Function(read('./vendor/ethers-6.13.4.umd.min.js'))();
const { ethers } = globalThis;
const url = (source) => 'data:text/javascript;base64,' + Buffer.from(source).toString('base64');
const js = read('./deposit.js');
const html = read('./deposit.html');
const page = await import(url(js));
const {
  readDepositConfig, parseAmount, parsePrice, parseCreditsAddress, estimate, quoteRows, loadDeposit, sendDeposit,
  VAULT_ABI, USDC_ABI,
} = page;

// --- keys

const b58 = (bytes) => ethers.encodeBase58(bytes);
const rawPublic = (key) => Buffer.from(key.export({ format: 'jwk' }).x, 'base64url');
const newKey = () => rawPublic(generateKeyPairSync('ed25519').publicKey);
// the Credits test wallet "user" of relayer/e2e/harness (TestWallet): its seed is sha256("relayer-e2e user")
const seed = createHash('sha256').update('relayer-e2e user').digest();
const USER_KEY = rawPublic(createPublicKey(createPrivateKey({
  key: Buffer.concat([Buffer.from('302e020100300506032b657004220420', 'hex'), seed]), format: 'der', type: 'pkcs8',
})));
const USER = b58(USER_KEY);
// ten contracts that are also valid keys, so that only the contract check can refuse them
const TEN = Array.from({ length: 10 }, () => b58(newKey()));
const REGISTRY = TEN[0];

const P = (1n << 255n) - 19n;
const le = (n) => ethers.getBytes(ethers.toBeHex(n, 32)).reverse();
const pow = (b, e, m = P) => {
  let out = 1n;
  for (b %= m; e > 0n; e >>= 1n, b = (b * b) % m) if (e & 1n) out = (out * b) % m;
  return out;
};
// by Euler's criterion, not the page's square root: is there an x for y?
const onCurve = (y) => {
  const d = (P - 121665n) * pow(121666n, P - 2n) % P;
  const x2 = (y * y - 1n + P) % P * pow((d * y % P * y + 1n) % P, P - 2n) % P;
  return x2 === 0n || pow(x2, (P - 1n) / 2n) === 1n;
};

// the curve in affine coordinates, written apart from the page's: a point is [x, y], the identity [0, 1]
const L = (1n << 252n) + 27742317777372353535851937790883648493n;
const D = (P - 121665n) * pow(121666n, P - 2n) % P;
const inv = (a) => pow(a, P - 2n);
const add = ([a, b], [c, e]) => {
  const t = D * a % P * c % P * b % P * e % P;
  return [(a * e + c * b) % P * inv((1n + t) % P) % P, (b * e + a * c) % P * inv((1n + P - t) % P) % P];
};
const times = (n, q) => {
  let out = [0n, 1n];
  for (; n > 0n; n >>= 1n, q = add(q, q)) if (n & 1n) out = add(out, q);
  return out;
};
const isIdentity = ([x, y]) => x === 0n && y === 1n;
// a point with this y, or null
const pointAt = (y) => {
  const x2 = (y * y - 1n + P) % P * inv((D * y % P * y + 1n) % P) % P;
  let x = pow(x2, (P + 3n) / 8n);
  if (x * x % P !== x2) x = x * pow(2n, (P - 1n) / 4n) % P;
  return x * x % P === x2 ? [x, y] : null;
};
const encode = ([x, y]) => le(y | ((x & 1n) << 255n));
const decode = (bytes) => {
  const n = BigInt(ethers.hexlify(Uint8Array.from(bytes).reverse()));
  const [x, y] = pointAt(n & ((1n << 255n) - 1n));
  return [(x & 1n) === n >> 255n ? x : (P - x) % P, y];
};
// the eight points whose order divides 8: the multiples of one of order 8
const TORSION = (() => {
  for (let y = 2n; ; y++) {
    const q = pointAt(y);
    const t = q && times(L, q);
    if (t && !isIdentity(times(4n, t))) return Array.from({ length: 8 }, (_, k) => times(BigInt(k), t));
  }
})();

const VAULT = '0x000000000000000000000000000000000005a017';
const TOKEN = '0x000000000000000000000000000000000005dc00';
const meta = {
  'bridge-chain-id': '80002', 'bridge-vault': VAULT, 'bridge-registry': REGISTRY, 'bridge-contracts': TEN.join(' '),
};
const configOf = (m) => readDepositConfig((name) => m[name]);
const config = configOf(meta);
const FROM = '0x' + 'f1'.repeat(20);
const OTHER = '0x' + 'f2'.repeat(20);
const HASH = (n) => '0x' + String(n).padStart(2, '0').repeat(32);
const E6 = 1_000_000n;
const POL = 10n ** 18n;

// --- configuration

test('the configuration is read from the meta tags', () => {
  assert.deepEqual(config, { chainId: 80002n, vault: ethers.getAddress(VAULT), registry: REGISTRY, contracts: TEN });
  assert.deepEqual(configOf({ ...meta, 'bridge-contracts': `  ${TEN.join('   ')} ` }).contracts, TEN);
});

test('anything wrong in the configuration closes the page', () => {
  const eleven = [...TEN, b58(newKey())];
  const bad = [
    ['bridge-chain-id', undefined], ['bridge-chain-id', ''], ['bridge-chain-id', '0'], ['bridge-chain-id', '1.5'],
    ['bridge-chain-id', '0x89'], ['bridge-vault', ''], ['bridge-vault', '0x' + '00'.repeat(20)],
    ['bridge-vault', '0x1234'], ['bridge-registry', ''], ['bridge-registry', b58(newKey())],
    ['bridge-contracts', undefined], ['bridge-contracts', ''], ['bridge-contracts', TEN.slice(0, 9).join(' ')],
    ['bridge-contracts', eleven.join(' ')], ['bridge-contracts', [...TEN.slice(0, 9), TEN[1]].join(' ')],
    ['bridge-contracts', [...TEN.slice(0, 9), 'abc'].join(' ')],
    ['bridge-contracts', [...TEN.slice(0, 9), '1' + TEN[9]].join(' ')],
    ['bridge-contracts', [...TEN.slice(0, 9), '1'.repeat(32)].join(' ')],
    ['bridge-contracts', TEN.join(',')],
  ];
  for (const [k, v] of bad) {
    assert.throws(() => configOf({ ...meta, [k]: v }), /not configured/, `${k}=${v}`);
  }
  // eleven entries of ten different keys
  assert.throws(() => configOf({ ...meta, 'bridge-contracts': [...TEN, TEN[1]].join(' ') }), /not configured/);
  // ten good keys without the Registry among them
  const others = Array.from({ length: 10 }, () => b58(newKey()));
  assert.throws(() => configOf({ ...meta, 'bridge-contracts': others.join(' ') }), /not configured/);
});

// --- the amount and the price

test('an amount is a plain decimal of at most 6 decimals, never a float', () => {
  assert.equal(parseAmount('5'), 5n * E6);
  assert.equal(parseAmount(' 25.5 '), 25_500_000n);
  assert.equal(parseAmount('0.000001'), 1n);
  assert.equal(parseAmount('1000000.000001'), 1_000_000_000_001n);
  assert.equal(parseAmount('9007199254.740993'), 9_007_199_254_740_993n); // above 2^53
  for (const bad of ['', ' ', '0', '0.000000', '-5', '+5', '5e2', '5E2', '1,5', '1,000', '1.0000001', '5.', '.5',
    '0x10', '5 0', 'NaN', 'Infinity', '５', '1'.repeat(40), undefined, null, 5]) {
    assert.throws(() => parseAmount(bad), /amount/i, String(bad));
  }
});

test('the highest price is empty or a decimal of at most 10^6 csUSDC', () => {
  assert.equal(parsePrice(''), 0n);
  assert.equal(parsePrice('   '), 0n);
  assert.equal(parsePrice('0.03'), 30_000n);
  assert.equal(parsePrice('1000000'), 10n ** 12n);
  assert.throws(() => parsePrice('1000000.000001'), /at most/);
  for (const bad of ['-1', '1e3', '1,5', '0.0000001', 'x', undefined]) {
    assert.throws(() => parsePrice(bad), /price/i, String(bad));
  }
});

// --- the Credits address

const hexOf = (bytes) => ethers.hexlify(bytes);

test('a real key is accepted, and so are fresh ones', () => {
  assert.equal(parseCreditsAddress(USER, config), hexOf(USER_KEY));
  assert.equal(parseCreditsAddress(` ${USER}\n`, config), hexOf(USER_KEY));
  for (let i = 0; i < 200; i++) {
    const key = newKey();
    assert.equal(parseCreditsAddress(b58(key), config), hexOf(key));
  }
});

test('text that is not canonical base58 of 32 bytes is refused', () => {
  for (const bad of ['', 'abc', USER + '0', USER.slice(0, -1) + '0', USER.slice(0, -1) + 'l', '1' + USER,
    b58(new Uint8Array(31).fill(7)), b58(new Uint8Array(33).fill(7)), 'z'.repeat(44), ethers.hexlify(USER_KEY),
    undefined, null]) {
    assert.throws(() => parseCreditsAddress(bad, config), /not a Credits address/, String(bad));
  }
});

test('the zero address is refused', () => {
  assert.throws(() => parseCreditsAddress('1'.repeat(32), config), /zeros/);
});

test('each of the ten contracts is refused', () => {
  for (const contract of TEN) {
    assert.throws(() => parseCreditsAddress(contract, config), /contract of the bridge/);
  }
});

test('without the ten contracts no address is accepted', () => {
  for (const contracts of [undefined, [], TEN.slice(0, 9)]) {
    assert.throws(() => parseCreditsAddress(USER, { ...config, contracts }), /not configured/);
  }
});

test('y of p or more is refused, also where y mod p is a point', () => {
  assert.equal(onCurve(1n), true);
  assert.equal(onCurve(0n), true);
  for (const y of [P, P + 1n, (1n << 255n) - 1n]) {
    for (const sign of [0n, 1n << 255n]) {
      assert.throws(() => parseCreditsAddress(b58(le(y | sign)), config), /not a valid key/, String(y));
    }
  }
});

test('a point off the curve is refused, and most random strings are', () => {
  assert.throws(() => parseCreditsAddress(b58(le(2n)), config), /not a valid key/);
  assert.equal(onCurve(2n), false);
  let accepted = 0;
  for (let i = 0; i < 400; i++) {
    const bytes = ethers.getBytes(ethers.sha256(ethers.toUtf8Bytes('point ' + i)));
    const y = BigInt(hexOf(Uint8Array.from(bytes).reverse())) & ((1n << 255n) - 1n);
    try {
      parseCreditsAddress(b58(bytes), config);
    } catch {
      continue;
    }
    assert.ok(y < P && onCurve(y), `point ${i}`);
    accepted++;
  }
  assert.ok(accepted > 5 && accepted < 60, `${accepted} of 400, about one in 16 expected`);
});

test('the points of low order are refused, the identity among them', () => {
  assert.equal(new Set(TORSION.map((q) => hexOf(encode(q)))).size, 8);
  assert.ok(isIdentity(TORSION[0]));
  for (const q of TORSION) {
    assert.ok(isIdentity(times(8n, q)));
    assert.throws(() => parseCreditsAddress(b58(encode(q)), config), /not a valid key|zeros/);
  }
  // the identity and its twin with the sign bit
  for (const y of [1n, 1n | (1n << 255n), (P - 1n) | (1n << 255n)]) {
    assert.throws(() => parseCreditsAddress(b58(le(y)), config), /not a valid key/);
  }
});

test('a key with a low-order point added is a point of the curve and is refused', () => {
  const key = decode(USER_KEY);
  assert.equal(hexOf(encode(key)), hexOf(USER_KEY));
  assert.ok(isIdentity(times(L, key)));
  for (const q of TORSION.slice(1)) {
    const mixed = add(key, q);
    assert.ok(onCurve(mixed[1]));
    assert.throws(() => parseCreditsAddress(b58(encode(mixed)), config), /not a valid key/);
  }
});

// a key made the ed25519 way from a fixed seed
const seededKey = (name) => rawPublic(createPublicKey(createPrivateKey({ format: 'der', type: 'pkcs8',
  key: Buffer.concat([Buffer.from('302e020100300506032b657004220420', 'hex'),
    createHash('sha256').update(name).digest()]) })));

test('of 1,000 single-character typos of valid addresses under 10 % pass', () => {
  const alphabet = '123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz';
  let passed = 0;
  for (let k = 0; k < 20; k++) {
    const address = b58(seededKey('typo key ' + k));
    parseCreditsAddress(address, config);
    for (let i = 0; i < 50; i++) {
      const h = createHash('sha256').update(`typo ${k} ${i}`).digest();
      const at = h.readUInt32BE(0) % address.length;
      const others = alphabet.replace(address[at], '');
      const typo = address.slice(0, at) + others[h.readUInt32BE(4) % others.length] + address.slice(at + 1);
      try {
        parseCreditsAddress(typo, config);
        passed++;
      } catch {
        // refused
      }
    }
  }
  assert.ok(passed < 100, `${passed} of 1000 typos pass`);
});

test('the check of an address takes under 100 ms', () => {
  const start = performance.now();
  for (let i = 0; i < 20; i++) parseCreditsAddress(USER, config);
  const each = (performance.now() - start) / 20;
  assert.ok(each < 100, `${each} ms`);
});

// --- the estimate

// MintParams.split at the standard fees: {bridge, swap, conversion, csusdc} in 10^-6
const ESTIMATES = [
  // amount, bridge, swap, turned into CS, csUSDC
  [5_000_000n, 50_000n, 99n, 98_901n, 4_851_000n],
  [20_000_000n, 100_000n, 1_000n, 999_000n, 18_900_000n],
  [50_000_000n, 250_000n, 1_000n, 999_000n, 48_750_000n],
  [1_000_000_000n, 5_000_000n, 19_900n, 19_880_100n, 975_100_000n],
  [1_001_000_000n, 5_005_000n, 19_920n, 19_899_980n, 976_075_100n],
  [1_006_000_000n, 5_030_000n, 20_000n, 19_980_000n, 980_970_000n], // at most 20
  [1_000_000_000_000n, 5_000_000_000n, 20_000n, 19_980_000n, 994_980_000_000n],
  // the smallest CS purchase of 1 csUSDC starts when 10 csUSDC are left after the bridge fee
  [10_050_250n, 50_251n, 200n, 199_799n, 9_800_000n],
  [10_050_251n, 50_251n, 1_000n, 999_000n, 9_000_000n],
  // the bridge fee's minimum: 0.05 up to 10 csUSDC
  [10_000_000n, 50_000n, 199n, 198_801n, 9_751_000n],
  [1n, 1n, 0n, 0n, 0n],
  [100_000_000n, 500_000n, 1_990n, 1_988_010n, 97_510_000n], // the smoke suite's deposit
];

test('the estimate follows the rounding of MintParams.split', () => {
  for (const [a, bridge, swap, conversion, csusdc] of ESTIMATES) {
    assert.deepEqual(estimate(a), { bridge, swap, conversion, csusdc }, String(a));
    assert.equal(bridge + swap + conversion + csusdc, a);
  }
});

test('the quote says in few words what a deposit costs and gives', () => {
  const said = (amount) => Object.fromEntries(quoteRows(amount).map(([name, ...lines]) => [name, lines]));
  assert.deepEqual(said(100_000_000n), {
    'You receive on Credits': ['about 97.51 csUSDC', '+ CS worth about 1.99 USDC', '= about 99.5 USDC in all'],
    'It costs you': ['about 0.5 USDC, up to 0.1 POL and the Polygon gas'],
  });
  assert.deepEqual(said(5_000_000n)['You receive on Credits'],
    ['about 4.85 csUSDC', '+ CS worth about 0.1 USDC', '= about 4.95 USDC in all']);
  assert.deepEqual(said(20_000_000n)['You receive on Credits'],
    ['about 18.9 csUSDC', '+ CS worth about 1 USDC', '= about 19.9 USDC in all']);
  assert.deepEqual(said(1_000_000_000n)['It costs you'], ['about 5.02 USDC, up to 0.1 POL and the Polygon gas']);
  // the smallest amounts are never shown as nothing, nor as more than they are
  assert.equal(said(60_000n)['You receive on Credits'][1], '+ CS worth less than 0.01 USDC');
});

test('the standard fees are those of the contracts’ sources', () => {
  const mint = read('../../contracts/credits/src/mint/MintParams.java');
  for (const [name, value] of [['bridgeFee', '50_000L'], ['rate', '20_000L'], ['convMin', '1_000_000L'],
    ['convMax', '20_000_000L'], ['swapFee', '1_000L'], ['bridgeFeeRate', '5_000L']]) {
    assert.match(mint, new RegExp(`\\blong ${name} = ${value};`), name);
  }
  assert.ok(mint.includes('if (budget < convMin && n >= 10 * convMin)'));
  assert.ok(mint.includes('swap = (budget * swapFee + PPM - 1) / PPM;'));
});

// --- the wallet

const vault = new ethers.Interface(VAULT_ABI);
const usdc = new ethers.Interface(USDC_ABI);
const separator = (chain = 80002n) => ethers.TypedDataEncoder.hashDomain(
  { name: 'CreditsUsdcVault', version: '1', chainId: chain, verifyingContract: VAULT });

// A wallet, the vault and USDC. state may be changed by the hooks, to move the world between two requests.
function world(over = {}) {
  const w = {
    chain: 80002n, accounts: [FROM], separator: separator(), paused: false, withdrawOnly: false,
    signers: [1, 2, 3].map((i) => '0x' + String(i).repeat(40)), cap: 20_000n * E6, used: 100n * E6, min: 5n * E6,
    pool: 0n, target: 50n * POL, gasFee: POL / 10n, balance: 1000n * E6, allowance: 0n, pol: 10n * POL,
    rejectAt: 0, sendError: null, revert: null, status: {}, noReceipt: false, logs: null, sent: [], calls: [],
    onSend: () => {}, onReceipt: () => {}, ...over,
  };
  const answer = (to, data) => {
    const iface = to.toLowerCase() === VAULT ? vault : usdc;
    const call = iface.parseTransaction({ data });
    const out = (v) => iface.encodeFunctionResult(call.fragment, [v]);
    switch (call.name) {
      case 'domainSeparator': return out(w.separator);
      case 'paused': return out(w.paused);
      case 'withdrawOnly': return out(w.withdrawOnly);
      case 'signers': return out(w.signers);
      case 'effectiveCap': return out(w.cap);
      case 'userUsdc': return out(w.used);
      case 'minDeposit': return out(w.min);
      case 'gasPool': return out(w.pool);
      case 'gasPoolTarget': return out(w.target);
      case 'gasFee': return out(w.gasFee);
      case 'usdc': return out(TOKEN);
      case 'balanceOf': return out(w.balance);
      case 'allowance': return out(w.allowance);
      case 'approve': return out(true);
      case 'deposit': return out(0n);
      default: throw new Error(call.name);
    }
  };
  w.request = async ({ method, params = [] }) => {
    w.calls.push(method);
    switch (method) {
      case 'eth_chainId': return '0x' + w.chain.toString(16);
      case 'eth_accounts':
      case 'eth_requestAccounts': return w.accounts;
      case 'eth_getBalance': return '0x' + w.pol.toString(16);
      case 'eth_estimateGas': return '0x186a0';
      case 'eth_call': {
        const [tx] = params;
        const name = (tx.to.toLowerCase() === VAULT ? vault : usdc).parseTransaction({ data: tx.data }).name;
        if (w.revert && w.revert.at === name) throw Object.assign(new Error('execution reverted'), { data: w.revert.data });
        return answer(tx.to, tx.data);
      }
      case 'eth_sendTransaction': {
        const [tx] = params;
        const n = w.sent.push(tx);
        if (w.rejectAt === n) {
          w.sent.pop();
          throw Object.assign(new Error('User rejected the request.'), { code: 4001 });
        }
        if (w.sendError) throw w.sendError;
        w.onSend(n, tx);
        return HASH(n);
      }
      case 'eth_getTransactionReceipt': {
        const n = Number(params[0].slice(2, 4));
        w.onReceipt(n);
        if (w.noReceipt === true || w.noReceipt === n) return null;
        const tx = w.sent[n - 1];
        const status = w.status[n] ?? '0x1';
        if (tx.to.toLowerCase() === TOKEN) {
          if (status === '0x1') w.allowance = usdc.parseTransaction(tx).args[1];
          return { status, logs: [] };
        }
        const [amount, creditsTo, price] = vault.parseTransaction(tx).args;
        const event = (id, from, a, to, at = VAULT) => ({ address: at,
          ...vault.encodeEventLog('Deposit', [id, from, a, to, price]) });
        return { status, logs: w.logs ? w.logs(event, amount, creditsTo) : [event(41n, FROM, amount, creditsTo)] };
      }
      default: throw new Error(method);
    }
  };
  return w;
}

const AMOUNT = 100n * E6;
const load = (w, over = {}) => loadDeposit({ config, request: w.request, from: FROM, amount: AMOUNT, address: USER,
  maxCsPrice: 0n, ...over });
const send = (w, review, over = {}) => sendDeposit({ config, review, request: w.request, tries: 3, waitMs: 1, ...over });
const refused = async (over, error, args = {}) => {
  const w = world(over);
  await assert.rejects(load(w, args), error);
  assert.equal(w.sent.length, 0);
};

test('the review holds what the person checks', async () => {
  const w = world();
  const r = await load(w, { maxCsPrice: 30_000n });
  assert.deepEqual([r.from, r.amount, r.address, r.maxCsPrice, r.fee, r.usdc.toLowerCase()],
    [FROM, AMOUNT, USER, 30_000n, POL / 10n, TOKEN]);
  assert.deepEqual([r.balance, r.pol, r.allowance], [w.balance, w.pol, 0n]);
  assert.deepEqual(r.estimate, estimate(AMOUNT));
  assert.equal(w.sent.length, 0);
});

test('the wrong network and a vault that is not the bridge’s are refused', async () => {
  await refused({ chain: 1n }, /wallet is on Ethereum\. Switch it to Polygon Amoy \(test network\)\./);
  await assert.rejects(load(world({ chain: 1n })), { wrongNetwork: true });
  await refused({ separator: separator(137n) }, /not.*confirm|could not confirm/i);
  await refused({ revert: { at: 'domainSeparator' } }, /could not confirm/i);
});

test('a closed vault is refused, and why', async () => {
  await refused({ paused: true }, /closed.*paused/i);
  await refused({ withdrawOnly: true }, /closed.*withdraw/i);
  await refused({ signers: ['0x' + '1'.repeat(40), '0x' + '2'.repeat(40)] }, /closed.*3 signers/i);
  await refused({ signers: [] }, /closed/i);
});

test('the minimum, exactly and one unit less', async () => {
  await load(world(), { amount: 5n * E6 });
  await refused({}, /smallest deposit is 5 USDC/, { amount: 5n * E6 - 1n });
  await refused({ min: 20n * E6 }, /smallest deposit is 20 USDC/, { amount: 19_999_999n });
});

test('the room under the cap, exactly and one unit more', async () => {
  const over = { cap: 1000n * E6, used: 900n * E6 };
  await load(world(over), { amount: 100n * E6 });
  await refused(over, /room for 100 USDC more/, { amount: 100n * E6 + 1n });
  await refused({ cap: 1000n * E6, used: 1200n * E6 }, /room for 0 USDC more/); // a cap lowered below what is held
});

test('USDC and POL the account lacks', async () => {
  await load(world({ balance: AMOUNT }));
  await refused({ balance: AMOUNT - 1n }, /holds 99\.999999 USDC.*not USDC\.e/);
  await load(world({ pol: POL / 10n + 1n }));
  await refused({ pol: POL / 10n }, /Not enough POL/);
  await refused({ pol: 0n, pool: 75n * POL }, /Not enough POL/); // no fee, but no gas either
});

test('the POL to send: the fee, or 0 from 1.5 times the pool’s target', async () => {
  for (const [pool, fee] of [[0n, POL / 10n], [50n * POL, POL / 10n], [75n * POL - 1n, POL / 10n], [75n * POL, 0n],
    [500n * POL, 0n]]) {
    assert.equal((await load(world({ pool }))).fee, fee, String(pool));
  }
  await refused({ gasFee: POL / 10n + 1n }, /fee above/);
});

test('a price above the vault’s highest, an amount of nothing and a bad address are refused before the wallet', async () => {
  for (const [args, error] of [[{ amount: 0n }, /amount/i], [{ amount: -1n }, /amount/i], [{ amount: 5 }, /amount/i],
    [{ maxCsPrice: 10n ** 12n + 1n }, /price/i], [{ maxCsPrice: -1n }, /price/i], [{ address: TEN[3] }, /contract/]]) {
    const w = world();
    await assert.rejects(load(w, args), error);
    assert.equal(w.calls.length, 0);
  }
});

// --- sending

test('a short allowance: approve the exact amount, wait, then deposit', async () => {
  const w = world({ allowance: AMOUNT - 1n });
  const review = await load(w, { maxCsPrice: 30_000n });
  const steps = [];
  const got = await send(w, review, { onStep: (s) => steps.push([s.step, s.total, s.hash]) });
  assert.deepEqual(got, { status: 'deposited', hash: HASH(2), id: 41n });
  assert.equal(w.sent.length, 2);
  assert.equal(w.sent[0].to.toLowerCase(), TOKEN);
  assert.equal(w.sent[0].from, FROM);
  assert.equal(w.sent[0].value, undefined);
  assert.deepEqual([...usdc.decodeFunctionData('approve', w.sent[0].data)], [ethers.getAddress(VAULT), AMOUNT]);
  assert.equal(w.sent[1].to.toLowerCase(), VAULT);
  assert.equal(BigInt(w.sent[1].value), POL / 10n);
  assert.deepEqual([...vault.decodeFunctionData('deposit', w.sent[1].data)], [AMOUNT, hexOf(USER_KEY), 30_000n]);
  assert.equal(BigInt(w.sent[1].gas), 150_000n); // the estimate, a fifth of it and 30,000 more
  assert.deepEqual(steps.map((s) => [s[0], s[1]]), [[1, 2], [1, 2], [2, 2], [2, 2]]);
  assert.equal(steps.at(-1)[2], HASH(2));
  assert.ok(w.calls.lastIndexOf('eth_call') < w.calls.lastIndexOf('eth_sendTransaction'), 'simulated first');
});

test('an allowance that is enough: one step', async () => {
  for (const allowance of [AMOUNT, AMOUNT + 1n]) {
    const w = world({ allowance });
    const review = await load(w);
    const steps = [];
    assert.equal((await send(w, review, { onStep: (s) => steps.push([s.step, s.total]) })).status, 'deposited');
    assert.equal(w.sent.length, 1);
    assert.equal(w.sent[0].to.toLowerCase(), VAULT);
    assert.deepEqual(steps.at(-1), [1, 1]);
  }
});

test('no fee, no POL sent', async () => {
  const w = world({ pool: 75n * POL, allowance: AMOUNT });
  await send(w, await load(w));
  assert.equal(BigInt(w.sent[0].value), 0n);
});

test('each of the ten contracts is refused in the function that sends', async () => {
  for (const contract of TEN) {
    const w = world({ allowance: AMOUNT });
    const review = await load(w);
    const before = w.calls.length;
    await assert.rejects(send(w, { ...review, address: contract }), /contract of the bridge/);
    assert.equal(w.calls.length, before, 'refused before the wallet is asked anything');
    assert.equal(w.sent.length, 0);
  }
});

test('the function that sends checks the address, amount and price again itself', async () => {
  const w = world({ allowance: AMOUNT });
  const review = await load(w);
  const mixed = b58(encode(add(decode(USER_KEY), TORSION[1])));
  for (const [over, error] of [[{ address: '1'.repeat(32) }, /zeros/], [{ address: b58(le(2n)) }, /valid key/],
    [{ address: mixed }, /valid key/], [{ address: b58(encode(TORSION[0])) }, /valid key/],
    [{ amount: 0n }, /amount/i], [{ amount: 100 }, /amount/i], [{ maxCsPrice: 10n ** 12n + 1n }, /price/i]]) {
    await assert.rejects(send(w, { ...review, ...over }), error);
  }
  assert.equal(w.sent.length, 0);
});

test('a change between review and send is refused', async () => {
  for (const [change, error] of [
    [{ chain: 1n }, /Wrong network/], [{ accounts: [OTHER] }, /account changed/], [{ accounts: [] }, /account changed/],
    [{ paused: true }, /closed/i], [{ withdrawOnly: true }, /closed/i], [{ signers: [] }, /closed/i],
    [{ min: 200n * E6 }, /smallest deposit/], [{ used: 20_000n * E6 }, /room for 0/], [{ balance: 1n }, /holds/],
    [{ pol: 1n }, /POL/], [{ gasFee: POL / 20n }, /fee changed/i], [{ pool: 75n * POL }, /fee changed/i],
  ]) {
    const w = world({ allowance: AMOUNT });
    const review = await load(w);
    Object.assign(w, change);
    await assert.rejects(send(w, review), error);
    assert.equal(w.sent.length, 0, String(error));
  }
});

test('on another network nothing is read as if it were the vault', async () => {
  const w = world({ allowance: AMOUNT });
  const review = await load(w);
  Object.assign(w, { chain: 1n, paused: true, balance: 0n });
  await assert.rejects(send(w, review), /Wrong network/);
});

test('a review voided by the page sends nothing', async () => {
  const w = world();
  const review = await load(w);
  review.voided = true;
  await assert.rejects(send(w, review), /changed after the review/);
  assert.equal(w.sent.length, 0);
});

test('a change while the approval is mined or the wallet is asked stops the deposit', async () => {
  for (const [change, error] of [[(w) => { w.accounts = [OTHER]; }, /account changed/],
    [(w) => { w.chain = 1n; }, /Wrong network/], [(w, r) => { r.voided = true; }, /changed after/],
    [(w) => { w.gasFee = POL / 20n; }, /fee changed/i], [(w) => { w.paused = true; }, /closed/i]]) {
    const w = world();
    const review = await load(w);
    w.onReceipt = () => change(w, review);
    await assert.rejects(send(w, review), error);
    assert.equal(w.sent.length, 1, 'only the approval');
  }
  // between the simulation and the request to the wallet
  for (const [change, error] of [[(w) => { w.accounts = [OTHER]; }, /account changed/],
    [(w) => { w.chain = 1n; }, /Wrong network/], [(w, r) => { r.voided = true; }, /changed after/]]) {
    for (const allowance of [0n, AMOUNT]) {
      const w = world({ allowance });
      const review = await load(w);
      const request = async (args) => {
        const out = await w.request(args);
        if (args.method === 'eth_estimateGas') change(w, review);
        return out;
      };
      await assert.rejects(send(w, review, { request }), error);
      assert.equal(w.sent.length, 0);
    }
  }
});

test('an approval lower than the amount, edited in the wallet, stops the deposit', async () => {
  const w = world();
  const review = await load(w);
  const request = async (args) => {
    const out = await w.request(args);
    if (args.method === 'eth_getTransactionReceipt') w.allowance = AMOUNT - 1n;
    return out;
  };
  await assert.rejects(send(w, review, { request }), /approval does not cover/);
  assert.equal(w.sent.length, 1);
});

// the RPC answers the allowance of before the approval for `lag` reads after its receipt
function lagging(w, lag) {
  let left = 0;
  const seen = { reads: 0 };
  seen.request = async (args) => {
    const out = await w.request(args);
    if (args.method === 'eth_getTransactionReceipt' && w.sent.length === 1) left = lag;
    if (args.method === 'eth_call' && args.params[0].to.toLowerCase() === TOKEN
      && usdc.parseTransaction(args.params[0]).name === 'allowance' && w.sent.length === 1) {
      seen.reads++;
      if (left > 0) {
        left--;
        return usdc.encodeFunctionResult('allowance', [0n]);
      }
    }
    return out;
  };
  return seen;
}

test('an allowance that lags behind the approval’s receipt is read again, five times in all', async () => {
  const w = world();
  const review = await load(w);
  const rpc = lagging(w, 4);
  assert.equal((await send(w, review, { request: rpc.request })).status, 'deposited');
  assert.equal(rpc.reads, 5);
  const late = world();
  const short = await load(late);
  const slow = lagging(late, 5);
  await assert.rejects(send(late, short, { request: slow.request }), /approval does not cover/);
  assert.equal(slow.reads, 5);
  assert.equal(late.sent.length, 1);
});

test('both transactions name their chain', async () => {
  const w = world();
  await send(w, await load(w));
  assert.deepEqual(w.sent.map((tx) => tx.chainId), ['0x13882', '0x13882']);
});

test('rejected at step 1 or 2: nothing more is sent, and it is said', async () => {
  const one = world({ rejectAt: 1 });
  await assert.rejects(send(one, await load(one)), /rejected.*nothing was sent/i);
  assert.equal(one.sent.length, 0);
  const two = world({ rejectAt: 2 });
  await assert.rejects(send(two, await load(two)), /rejected.*deposit was not sent/i);
  assert.equal(two.sent.length, 1);
  const single = world({ rejectAt: 1, allowance: AMOUNT });
  await assert.rejects(send(single, await load(single)), /rejected.*nothing was sent/i);
});

test('a failed or unconfirmed approval stops there', async () => {
  const failed = world({ status: { 1: '0x0' } });
  await assert.rejects(send(failed, await load(failed)), /approval failed.*nothing was deposited/i);
  assert.equal(failed.sent.length, 1);
  const lost = world({ noReceipt: true });
  await assert.rejects(send(lost, await load(lost)), new RegExp(`not confirmed yet.*${HASH(1)}`, 'i'));
  assert.equal(lost.sent.length, 1);
});

test('a failed deposit is said, with its hash', async () => {
  const w = world({ allowance: AMOUNT, status: { 1: '0x0' } });
  assert.deepEqual(await send(w, await load(w)), { status: 'failed', hash: HASH(1) });
});

test('no receipt in time: sent, not confirmed, and never a second send', async () => {
  const w = world({ allowance: AMOUNT, noReceipt: true });
  const review = await load(w);
  assert.deepEqual(await send(w, review), { status: 'unconfirmed', hash: HASH(1) });
  assert.match(page.outcomeText({ status: 'unconfirmed', hash: HASH(1) }),
    new RegExp(`Sent, not confirmed yet: do not send again.*${HASH(1)}`));
  await assert.rejects(send(w, review), /used already/);
  assert.equal(w.sent.length, 1);
});

test('a receipt without a status says nothing: not confirmed, never "failed"', async () => {
  const w = world({ allowance: AMOUNT });
  const review = await load(w);
  const request = async (args) => (args.method === 'eth_getTransactionReceipt' ? { logs: [] } : w.request(args));
  assert.deepEqual(await send(w, review, { request }), { status: 'unconfirmed', hash: HASH(1) });
  const two = world();
  const short = await load(two);
  const none = async (args) => (args.method === 'eth_getTransactionReceipt' ? { logs: [] } : two.request(args));
  await assert.rejects(send(two, short, { request: none }), /not confirmed yet/);
  assert.equal(two.sent.length, 1);
});

test('a receipt the wallet cannot give for a while is asked again', async () => {
  const w = world({ allowance: AMOUNT });
  const review = await load(w);
  let failures = 2;
  const request = async (args) => {
    if (args.method === 'eth_getTransactionReceipt' && failures-- > 0) throw new Error('busy');
    return w.request(args);
  };
  assert.equal((await send(w, review, { request })).status, 'deposited');
});

test('one review sends one deposit, also when pressed twice at once', async () => {
  const w = world({ allowance: AMOUNT });
  const review = await load(w);
  const both = await Promise.allSettled([send(w, review), send(w, review)]);
  assert.deepEqual(both.map((r) => r.status), ['fulfilled', 'rejected']);
  await assert.rejects(send(w, review), /used already/);
  assert.equal(w.sent.length, 1);
});

test('a wallet that does not say whether it sent: it may have', async () => {
  const w = world({ allowance: AMOUNT, sendError: new Error('disconnected') });
  const review = await load(w);
  await assert.rejects(send(w, review), /may or may not have been sent/);
  await assert.rejects(send(w, review), /used already/);
  const none = world({ allowance: AMOUNT });
  const request = async (args) => (args.method === 'eth_sendTransaction' ? null : none.request(args));
  await assert.rejects(send(none, await load(none), { request }), /may or may not have been sent/);
  const poor = world({ allowance: AMOUNT, sendError: new Error('insufficient funds for gas * price + value') });
  await assert.rejects(send(poor, await load(poor)), /Not enough POL.*nothing was sent/);
});

test('only the vault’s own Deposit of this account, amount and address gives the id', async () => {
  const other = '0x' + '0e'.repeat(20);
  const w = world({ allowance: AMOUNT, logs: (event, amount, to) => [
    event(1n, FROM, amount, to, other), event(2n, OTHER, amount, to), event(3n, FROM, amount + 1n, to),
    event(4n, FROM, amount, ethers.id('someone else')), { address: VAULT, topics: [ethers.id('Other()')], data: '0x' },
    event(5n, FROM, amount, to)] });
  assert.equal((await send(w, await load(w))).id, 5n);
  const none = world({ allowance: AMOUNT, logs: (event, amount, to) => [event(2n, OTHER, amount, to)] });
  const got = await send(none, await load(none));
  assert.deepEqual(got, { status: 'unfound', hash: HASH(1) });
  assert.match(page.outcomeText(got), /do not send again/);
});

test('what the page says of a deposit', () => {
  const ok = page.outcomeText({ status: 'deposited', id: 41n, hash: HASH(2) });
  assert.match(ok, /Deposit 41/);
  assert.ok(ok.includes(HASH(2)));
  assert.match(ok, /csUSDC usually arrives within a few minutes in your Credits wallet/);
  assert.match(page.outcomeText({ status: 'failed', hash: HASH(1) }), /failed.*nothing was deposited/i);
});

// --- refusals of the vault and USDC, in plain words

const errorData = (sig, args = []) => {
  const i = new ethers.Interface([`error ${sig}`]);
  return i.encodeErrorResult(sig.slice(0, sig.indexOf('(')), args);
};

test('a refused simulation is said in plain words and nothing is sent', async () => {
  const text = (m) => errorData('Error(string)', [m]);
  for (const [at, data, error] of [
    ['deposit', errorData('DepositsClosed()'), /closed/i],
    ['deposit', errorData('TooFewSigners()'), /closed.*signers/i],
    ['deposit', errorData('BelowMinDeposit()'), /smallest deposit/i],
    ['deposit', errorData('CapExceeded()'), /room for 19900 USDC/],
    ['deposit', errorData('GasFeeOutOfRange()'), /fee changed/i],
    ['deposit', text('ERC20: transfer amount exceeds balance'), /Not enough USDC/],
    ['deposit', errorData('ERC20InsufficientBalance(address,uint256,uint256)', [FROM, 1n, 2n]), /Not enough USDC/],
    ['deposit', text('ERC20: transfer amount exceeds allowance'), /approval does not cover/],
    ['deposit', errorData('ERC20InsufficientAllowance(address,uint256,uint256)', [FROM, 1n, 2n]), /approval does not/],
    ['deposit', text('Blacklistable: account is blacklisted'), /USDC has blocked/],
    ['deposit', text('Pausable: paused'), /USDC.*paused/],
    ['deposit', errorData('TransferMismatch()'), /TransferMismatch/],
    ['deposit', text('secret words of a contract'), /refuses this call \(Error\)/],
    ['deposit', '0xdeadbeef', /could not simulate/],
    ['deposit', undefined, /could not simulate/],
    ['approve', text('Blacklistable: account is blacklisted'), /USDC has blocked/],
  ]) {
    const w = world({ allowance: at === 'approve' ? 0n : AMOUNT });
    const review = await load(w);
    w.revert = { at, data };
    await assert.rejects(send(w, review), error);
    await assert.rejects(send(w, review), /used already/);
    assert.equal(w.sent.length, 0);
  }
});

test('an error the wallet raises on sending, with the vault’s data, is said as the vault’s', async () => {
  const w = world({ allowance: AMOUNT,
    sendError: Object.assign(new Error('x'), { data: { data: errorData('DepositsClosed()') } }) });
  await assert.rejects(send(w, await load(w)), /closed/i);
});

test('every ABI fragment of the page is the vault’s', () => {
  const full = new ethers.Interface(JSON.parse(read('../internal/evm/vaultabi/vault.json')));
  const sig = (i) => i.fragments.filter((f) => f.type !== 'constructor' && f.type !== 'fallback' && f.type !== 'receive')
    .map((f) => `${f.type} ${f.format('sighash')}` + (f.outputs ? '>' + f.outputs.map((o) => o.format('sighash')).join()
      : ''));
  const have = new Set(sig(full));
  for (const s of sig(vault)) assert.ok(have.has(s), s);
});

// --- the page itself

test('strict content security policy, nothing inline, nothing from a third party', () => {
  const csp = html.match(/http-equiv="Content-Security-Policy"\s+content="([^"]+)"/)[1];
  const rules = Object.fromEntries(csp.split(';').map((r) => r.trim().split(/\s+/)).map(([k, ...x]) => [k, x]));
  assert.deepEqual(rules['default-src'], ["'none'"]);
  assert.deepEqual(rules['script-src'], ["'self'"]);
  assert.deepEqual(rules['connect-src'], ["'none'"]);
  assert.deepEqual(rules['base-uri'], ["'none'"]);
  assert.deepEqual(rules['form-action'], ["'none'"]);
  const style = html.match(/<style>([\s\S]*?)<\/style>/)[1];
  assert.deepEqual(rules['style-src'], [`'sha256-${createHash('sha256').update(style).digest('base64')}'`]);
  for (const tag of html.match(/<script\b[^>]*>[\s\S]*?<\/script>/g)) {
    assert.match(tag, /<script[^>]*\ssrc="(vendor\/ethers-6\.13\.4\.umd\.min\.js|deposit\.js)"[^>]*><\/script>/);
  }
  assert.match(html, /name="viewport"/);
  assert.doesNotMatch(html, /\son[a-z]+=|\sstyle=|javascript:|<link\b|<iframe|<img/i);
  assert.doesNotMatch(html + js, /innerHTML|outerHTML|insertAdjacentHTML|document\.write|eval\(|localStorage/);
});

test('the page warns and explains', () => {
  const text = html.replace(/\s+/g, ' ');
  assert.match(text, /native USDC, not USDC\.e/);
  assert.match(text, /wrong address cannot be undone/);
  assert.match(text, /This is my address on Credits/);
  assert.match(text, /catches most typing errors, not all/);
  assert.doesNotMatch(text, /about half/);
  assert.match(text, /<details>/);
  assert.doesNotMatch(text.split('<h1>')[1].split('<form')[0], /%|csUSDC from|swap fee/, 'the costs are figures beside the amount');
  assert.match(text, /members can vote other fees/);
  assert.match(text, /csUSDC is USDC on Credits: 1 csUSDC stands for 1 USDC/);
  assert.doesNotMatch(text, /<details[^>]*\sopen/);
  assert.doesNotMatch(html, /<aside|look-alike/);
  for (const name of ['bridge-chain-id', 'bridge-vault', 'bridge-registry', 'bridge-contracts']) {
    assert.ok(html.includes(`<meta name="${name}" content="`), name);
  }
});

test('no field of the page can cut what is pasted', async () => {
  assert.doesNotMatch(html, /maxlength/i);
  // what is pasted whole is judged whole: spaces around it go, anything more is refused
  assert.equal(parseCreditsAddress(` \t\n ${USER}  \n`, config), hexOf(USER_KEY));
  for (const long of [USER + 'A', 'A' + USER + USER, `${USER} ${USER}`, USER.repeat(100)]) {
    assert.throws(() => parseCreditsAddress(long, config), /not a Credits address/);
  }
  assert.equal(parseAmount(' '.repeat(40) + '25.5' + ' '.repeat(40)), 25_500_000n);
  assert.equal(parsePrice(' '.repeat(40) + '0.03 '), 30_000n);
  assert.throws(() => parseAmount('1'.repeat(33)), /amount/i);
  const p = await boot();
  await p.review('100', `${' '.repeat(5)}${USER}A`);
  assert.match(p.ids.status.textContent, /not a Credits address/);
  assert.equal(p.ids.result.hidden, true);
});

test('the two pages link to each other', () => {
  assert.match(read('./index.html'), /href="deposit\.html"/);
  assert.match(html, /href="(index\.html|\.\/)"/);
});

// --- the page in a small document: what the handlers do

test.after(() => {
  delete globalThis.window;
  delete globalThis.document;
});

async function boot({ w = world(), metas = meta, framed = false, wallet = true } = {}) {
  const node = (tag) => {
    const e = {
      tag, children: [], listeners: {}, textContent: '', className: '', value: '', hidden: false, disabled: false,
      checked: false,
      get lastElementChild() { return e.children.at(-1) ?? null; },
      append: (...c) => e.children.push(...c),
      replaceChildren: (...c) => { e.children = c; },
      setAttribute: () => {},
      addEventListener: (k, f) => { e.listeners[k] = f; },
    };
    return e;
  };
  const ids = Object.fromEntries(['about', 'form', 'amount', 'address', 'price', 'review', 'status', 'switch', 'result',
    'details', 'more', 'quote', 'costs', 'mine', 'send', 'sent'].map((i) => [i, node(i)]));
  for (const id of ['switch', 'result', 'quote']) ids[id].hidden = true;
  for (const id of ['send', 'review']) ids[id].disabled = true;
  const on = {};
  const asked = [];
  globalThis.window = {
    ethereum: wallet ? {
      request: (args) => {
        if (args.method === 'wallet_switchEthereumChain' || args.method === 'wallet_addEthereumChain') {
          asked.push(args);
          return Promise.resolve(null);
        }
        return w.request(args);
      },
      on: (k, f) => { on[k] = f; },
    } : undefined,
  };
  globalThis.window.self = globalThis.window;
  globalThis.window.top = framed ? {} : globalThis.window;
  globalThis.document = {
    getElementById: (i) => ids[i] ?? null,
    createElement: node,
    querySelector: (q) => ({ content: metas[q.match(/name="([^"]+)"/)[1]] ?? '' }),
  };
  // the handlers read these globals when they run: they stay until the next page or the end of the tests
  await import(url(js + `\n// boot ${Math.random()}`));
  await new Promise((done) => setTimeout(done, 5));
  const review = (amount = '100', address = USER, price = '') => {
    Object.assign(ids.amount, { value: amount });
    Object.assign(ids.address, { value: address });
    Object.assign(ids.price, { value: price });
    return ids.form.listeners.submit({ preventDefault() {} });
  };
  const tick = () => {
    ids.mine.checked = true;
    ids.mine.listeners.change();
  };
  const all = (e) => [e, ...e.children.flatMap(all)];
  const shown = (id = 'details') => all(ids[id]).map((e) => e.textContent).join(' | ');
  return { ids, on, asked, w, review, tick, shown };
}

test('a page in a frame, without a wallet or without configuration offers nothing', async () => {
  for (const [over, error] of [[{ framed: true }, /inside another page/], [{ wallet: false }, /No wallet/],
    [{ metas: { ...meta, 'bridge-contracts': '' } }, /not configured/]]) {
    const p = await boot(over);
    assert.match(p.ids.status.textContent, error);
    assert.equal(p.ids.review.disabled, true);
    assert.equal(p.ids.form.listeners.submit, undefined);
  }
});

test('the review shows the facts; the button waits for the checkbox; one press sends once', async () => {
  const p = await boot();
  assert.equal(p.ids.review.disabled, false);
  await p.review('100', ` ${USER} `);
  assert.equal(p.ids.result.hidden, false);
  for (const fact of [USER, FROM, '100 USDC', 'about 0.5 USDC, 0.1 POL', 'about 97.51 csUSDC', '1.99 USDC',
    'about 99.5 USDC in all']) {
    assert.ok(p.shown().includes(fact), `${fact} in ${p.shown()}`);
  }
  for (const fact of [ethers.getAddress(VAULT), ethers.getAddress(TOKEN), '1000 USDC', '10 POL', '80002']) {
    assert.ok(p.shown('more').includes(fact), `${fact} in ${p.shown('more')}`);
  }
  assert.doesNotMatch(p.shown(), /Highest price/, 'only when one is set');
  assert.equal(p.ids.send.disabled, true);
  p.tick();
  assert.equal(p.ids.send.disabled, false);
  const first = p.ids.send.listeners.click();
  assert.equal(p.ids.send.disabled, true);
  assert.equal(p.ids.review.disabled, true);
  await p.ids.send.listeners.click();
  await first;
  assert.equal(p.w.sent.length, 2);
  assert.match(p.ids.sent.textContent, /Deposit 41/);
  assert.equal(p.ids.send.disabled, true);
  assert.equal(p.ids.review.disabled, false);
  p.ids.mine.listeners.change();
  await p.ids.send.listeners.click();
  assert.equal(p.w.sent.length, 2, 'only a new review can send again');
});

test('the costs follow the amount as it is typed, and ask the wallet nothing', async () => {
  const p = await boot();
  const before = p.w.calls.length;
  const type = (text) => {
    p.ids.amount.value = text;
    p.ids.amount.listeners.input();
  };
  assert.equal(p.ids.quote.hidden, true);
  type('100');
  assert.equal(p.ids.quote.hidden, false);
  assert.match(p.shown('costs'), /about 97\.51 csUSDC/);
  type('1000');
  assert.match(p.shown('costs'), /about 975\.1 csUSDC/);
  assert.doesNotMatch(p.shown('costs'), /97\.51/);
  for (const none of ['', '0', '1,5', 'abc', '-3']) {
    type('100');
    type(none);
    assert.equal(p.ids.quote.hidden, true, none);
    assert.equal(p.ids.status.textContent, '', 'no error while typing');
  }
  assert.equal(p.w.calls.length, before);
  // the review says it all: the quote is not said twice, and is back when the review goes
  await p.review('100');
  assert.equal(p.ids.quote.hidden, true);
  p.ids.address.listeners.input();
  assert.equal(p.ids.quote.hidden, false);
});

test('the vault’s contract is named at the top, linked to the explorer of its network', async () => {
  const at = ethers.getAddress(VAULT);
  for (const [chain, link] of [['137', `https://polygonscan.com/address/${at}`],
    ['80002', `https://amoy.polygonscan.com/address/${at}`], ['31337', undefined]]) {
    const p = await boot({ metas: { ...meta, 'bridge-chain-id': chain } });
    const [vaultLine] = p.ids.about.children.at(-1).children;
    assert.equal(vaultLine.textContent, at, chain);
    assert.equal(vaultLine.href, link, chain);
    if (link) assert.deepEqual([vaultLine.target, vaultLine.rel], ['_blank', 'noopener noreferrer']);
  }
  assert.ok(html.indexOf('id="about"') < html.indexOf('id="form"'));
});

test('a highest price is in the review when one is set', async () => {
  const p = await boot();
  await p.review('100', USER, '0.03');
  assert.match(p.shown(), /Highest price per CS \| 0\.03 csUSDC/);
});

test('without the tick nothing is sent', async () => {
  const p = await boot();
  await p.review();
  await p.ids.send.listeners.click();
  assert.equal(p.w.sent.length, 0);
});

test('any change of a field, the account or the chain voids the review', async () => {
  const changes = [['amount'], ['address'], ['price']].map(([id]) => (p) => p.ids[id].listeners.input());
  changes.push((p) => p.on.accountsChanged([OTHER]), (p) => p.on.chainChanged('0x1'));
  for (const change of changes) {
    const p = await boot();
    await p.review();
    p.tick();
    change(p);
    assert.equal(p.ids.result.hidden, true);
    assert.equal(p.ids.send.disabled, true);
    assert.equal(p.ids.mine.checked, false);
    await p.ids.send.listeners.click();
    assert.equal(p.w.sent.length, 0);
  }
});

test('a second Review while a deposit is being sent does not stop it', async () => {
  const p = await boot();
  await p.review();
  p.tick();
  let again;
  p.w.onReceipt = () => {
    again ??= p.ids.form.listeners.submit({ preventDefault() {} });
  };
  await p.ids.send.listeners.click();
  await again;
  assert.equal(p.w.sent.length, 2);
  assert.match(p.ids.sent.textContent, /Deposit 41/);
});

const fields = (p) => ['amount', 'address', 'price'].map((id) => p.ids[id].disabled);
const off = [true, true, true];
const open = [false, false, false];

test('no field can be edited while the wallet may still pay what was reviewed', async () => {
  for (const over of [{}, { rejectAt: 1 }, { rejectAt: 2 }, { sendError: new Error('gone') }, { status: { 1: '0x0' } },
    { allowance: AMOUNT, noReceipt: false, status: { 1: '0x0' } }]) {
    const p = await boot({ w: world(over) });
    await p.review();
    p.tick();
    assert.deepEqual(fields(p), open);
    const seen = [];
    const inner = p.w.request;
    p.w.request = (args) => {
      if (args.method === 'eth_sendTransaction') seen.push(fields(p));
      return inner(args);
    };
    const click = p.ids.send.listeners.click();
    assert.deepEqual(fields(p), off, 'from the click');
    await click;
    assert.ok(seen.length >= 1);
    for (const state of seen) assert.deepEqual(state, off);
    if (!Object.keys(over).length) assert.equal(seen.length, 2);
    assert.deepEqual(fields(p), open, JSON.stringify(Object.keys(over)));
  }
});

const REJECT = /request may still be open in your wallet: reject it there/i;

test('an account or chain change under a send is said, and never covers a hash or a result', async () => {
  for (const change of [(p) => p.on.accountsChanged([OTHER]), (p) => p.on.accountsChanged([]),
    (p) => p.on.chainChanged('0x1')]) {
    for (const step of [1, 2]) {
      const p = await boot();
      await p.review();
      p.tick();
      let said;
      p.w.onSend = (n) => {
        if (n !== step) return;
        change(p);
        said = p.ids.status.textContent;
      };
      await p.ids.send.listeners.click();
      assert.match(said, REJECT, `step ${step}`);
      if (step === 2) {
        assert.match(p.ids.sent.textContent, /Deposit 41/);
        assert.doesNotMatch(p.ids.status.textContent, REJECT);
      }
    }
  }
  // once the deposit's hash is there, nothing is open in the wallet
  const p = await boot({ w: world({ allowance: AMOUNT }) });
  await p.review();
  p.tick();
  let seen;
  p.w.onReceipt = () => {
    p.on.accountsChanged([OTHER]);
    seen = [p.ids.status.textContent, p.ids.sent.textContent];
  };
  await p.ids.send.listeners.click();
  assert.doesNotMatch(seen[0], REJECT);
  assert.ok(seen[1].includes(HASH(1)));
});

const UPPER = '0x' + 'F1'.repeat(20);

test('an accountsChanged that names the account in use changes nothing', async () => {
  const p = await boot();
  await p.review();
  p.tick();
  for (const list of [[FROM], [UPPER], [UPPER, OTHER]]) p.on.accountsChanged(list);
  assert.equal(p.ids.result.hidden, false);
  assert.equal(p.ids.send.disabled, false);
  p.w.onSend = () => p.on.accountsChanged([UPPER]);
  p.w.onReceipt = () => p.on.accountsChanged([FROM]);
  await p.ids.send.listeners.click();
  assert.equal(p.w.sent.length, 2);
  assert.match(p.ids.sent.textContent, /Deposit 41/);
  for (const list of [[OTHER], [], [OTHER, FROM]]) {
    const q = await boot();
    await q.review();
    q.tick();
    q.on.accountsChanged(list);
    assert.equal(q.ids.result.hidden, true, JSON.stringify(list));
    assert.equal(q.ids.send.disabled, true);
  }
});

test('the account just being connected does not void its own review; another one does', async () => {
  for (const [list, kept] of [[[FROM], true], [[UPPER], true], [[OTHER], false], [[], false]]) {
    for (const when of ['before', 'after']) {
      const p = await boot();
      const inner = p.w.request;
      p.w.request = async (args) => {
        const out = await inner(args);
        // the wallet's event comes before its answer to eth_requestAccounts, or just after it
        if (args.method === 'eth_requestAccounts' && when === 'before') p.on.accountsChanged(list);
        if (args.method === 'eth_getBalance' && when === 'after') p.on.accountsChanged(list);
        return out;
      };
      await p.review();
      assert.equal(p.ids.result.hidden, !kept, `${JSON.stringify(list)} ${when}`);
    }
  }
});

test('a late answer of an older review is dropped', async () => {
  const p = await boot();
  const late = p.review();
  p.ids.amount.listeners.input();
  await late;
  assert.equal(p.ids.result.hidden, true);
  p.tick();
  assert.equal(p.ids.send.disabled, true);
});

test('an account change during the approval stops the deposit; one after the hash does not hide it', async () => {
  const during = await boot();
  await during.review();
  during.tick();
  during.w.onReceipt = () => during.on.accountsChanged([OTHER]);
  await during.ids.send.listeners.click();
  assert.equal(during.w.sent.length, 1);
  assert.match(during.ids.status.textContent, /changed after the review/);
  const after = await boot({ w: world({ allowance: AMOUNT }) });
  await after.review();
  after.tick();
  after.w.onSend = () => {
    after.on.accountsChanged([OTHER]);
    after.on.chainChanged('0x1');
  };
  let waiting;
  after.w.onReceipt = () => {
    waiting = after.ids.sent.textContent;
  };
  await after.ids.send.listeners.click();
  assert.match(waiting, /do not send it again/);
  assert.ok(waiting.includes(HASH(1)));
  assert.match(after.ids.sent.textContent, /Deposit 41/);
  after.ids.amount.listeners.input();
  assert.ok(after.ids.sent.textContent.includes(HASH(1)), 'the hash stays when a field changes');
});

test('an error is shown, and a bad field asks the wallet nothing', async () => {
  const p = await boot();
  const before = p.w.calls.length;
  for (const [args, error] of [[['1,5'], /amount/i], [['100', TEN[2]], /contract of the bridge/],
    [['100', USER, '2000000'], /at most/]]) {
    await p.review(...args);
    assert.match(p.ids.status.textContent, error);
    assert.equal(p.ids.status.className, 'error');
    assert.equal(p.ids.result.hidden, true);
  }
  assert.equal(p.w.calls.length, before);
});

test('a network switched under a send: the send says so and the page is ready for a new review', async () => {
  const p = await boot();
  await p.review();
  p.tick();
  p.w.onReceipt = () => {
    p.w.chain = 1n;
    p.on.chainChanged('0x1');
  };
  await p.ids.send.listeners.click();
  assert.equal(p.w.sent.length, 1);
  assert.equal(p.ids.status.className, 'error');
  assert.equal(p.ids.review.disabled, false);
  assert.equal(p.ids.result.hidden, true);
});

test('the wrong network is named and switching offered, no network added', async () => {
  const p = await boot({ w: world({ chain: 1n }) });
  assert.match(p.ids.status.textContent, /wallet is on Ethereum\. Switch it to Polygon Amoy \(test network\)\./);
  assert.equal(p.ids.switch.hidden, false);
  await p.ids.switch.listeners.click();
  assert.deepEqual(p.asked, [{ method: 'wallet_switchEthereumChain', params: [{ chainId: '0x13882' }] }]);
  const ok = await boot();
  assert.equal(ok.ids.switch.hidden, true);
  ok.w.chain = 1n;
  await ok.review();
  assert.equal(ok.ids.switch.hidden, false);
});
