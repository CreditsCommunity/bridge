// The deposit page of the bridge: USDC on Polygon into the vault, csUSDC on Credits. What it trusts: its own
// configuration (chain id, vault, Registry key and the ten Credits contracts, in the meta tags of deposit.html) and
// what the vault and its USDC answer through the user's wallet. It asks no server. Money goes to the address the
// person typed and nobody can bring it back, so whatever cannot be checked is refused. Text never becomes HTML.
//
// ethers is the vendored build, loaded before this module. The few helpers claim.js has too are repeated here, as the
// node harness and the tests load this file alone.

const lib = () => globalThis.ethers;

const MAX_U64 = (1n << 64n) - 1n;
const MAX_CS_PRICE = 10n ** 12n; // UsdcVault.MAX_CS_PRICE, millionths of csUSDC per CS
const MAX_GAS_FEE = 10n ** 17n; // GasPoolLib.MAX_GAS_FEE, 0.1 POL
const MIN_SIGNERS = 3; // UsdcVault.MIN_SIGNERS_FOR_DEPOSIT
const RECEIPT_TRIES = 90;
const RECEIPT_WAIT_MS = 2000;
const ALLOWANCE_READS = 5; // after the approval's receipt: an RPC node may still answer from the block before

// The standard fees of MintParams (members can vote them, and the page cannot read Credits): millionths.
const PPM = 1_000_000n;
const BRIDGE_FEE_MIN = 50_000n;
const BRIDGE_FEE_RATE = 5_000n;
const CONVERSION_RATE = 20_000n;
const CONVERSION_MIN = 1_000_000n;
const CONVERSION_MAX = 20_000_000n;
const SWAP_FEE = 1_000n;

export const VAULT_ABI = [
  'function deposit(uint256 amount, bytes32 creditsTo, uint64 maxCsPrice) payable returns (uint64)',
  'function domainSeparator() view returns (bytes32)',
  'function paused() view returns (bool)',
  'function withdrawOnly() view returns (bool)',
  'function signers() view returns (address[])',
  'function effectiveCap() view returns (uint256)',
  'function userUsdc() view returns (uint256)',
  'function minDeposit() view returns (uint256)',
  'function gasPool() view returns (uint256)',
  'function gasPoolTarget() view returns (uint256)',
  'function gasFee() view returns (uint256)',
  'function usdc() view returns (address)',
  'event Deposit(uint64 indexed id, address indexed from, uint256 amount, bytes32 creditsTo, uint64 maxCsPrice)',
  'error GasFeeOutOfRange()',
  'error DepositsClosed()',
  'error TooFewSigners()',
  'error BadAmount()',
  'error BelowMinDeposit()',
  'error ZeroCreditsTo()',
  'error MaxPriceTooHigh()',
  'error CapExceeded()',
  'error TransferMismatch()',
];

export const USDC_ABI = [
  'function balanceOf(address) view returns (uint256)',
  'function allowance(address owner, address spender) view returns (uint256)',
  'function approve(address spender, uint256 amount) returns (bool)',
  // what a token may refuse with, named so that it can be said; an Error(string) is read by hand
  'error ERC20InsufficientBalance(address sender, uint256 balance, uint256 needed)',
  'error ERC20InsufficientAllowance(address spender, uint256 allowance, uint256 needed)',
];

const vaultInterface = () => new (lib().Interface)(VAULT_ABI);
const usdcInterface = () => new (lib().Interface)(USDC_ABI);

const units = (value, decimals) => lib().formatUnits(value, decimals).replace(/\.0$/, '');
const usd = (value) => units(value, 6);
const same = (a, b) => String(a).toLowerCase() === String(b).toLowerCase();

// --- configuration

// The 32 bytes of canonical base58 text, or null: text that does not encode back to itself is another address.
function keyBytes(text) {
  if (typeof text !== 'string' || !/^[1-9A-HJ-NP-Za-km-z]{32,44}$/.test(text)) return null;
  const n = lib().decodeBase58(text);
  if (n >= 1n << 256n) return null;
  const key = lib().getBytes(lib().toBeHex(n, 32));
  return lib().encodeBase58(key) === text ? key : null;
}

const isZeroKey = (key) => key.every((b) => b === 0);

const tenContracts = (list, registry) => Array.isArray(list) && list.length === 10 && new Set(list).size === 10
  && list.every((c) => {
    const key = keyBytes(c);
    return key !== null && !isZeroKey(key);
  }) && (registry === undefined || list.includes(registry));

const notConfigured = () => new Error('This page is not configured: its operator must set the chain id, the vault, the '
  + 'Registry key and the ten contracts in deposit.html.');

/** The page's own configuration; get(name) is the content of a meta tag of deposit.html. */
export function readDepositConfig(get) {
  try {
    const chain = get('bridge-chain-id');
    const vault = get('bridge-vault');
    const registry = get('bridge-registry');
    const contracts = get('bridge-contracts').trim().split(/\s+/);
    if (!/^[1-9][0-9]{0,19}$/.test(chain) || BigInt(chain) > MAX_U64) throw notConfigured();
    if (!/^0x[0-9a-fA-F]{40}$/.test(vault) || /^0x0{40}$/.test(vault)) throw notConfigured();
    if (!tenContracts(contracts, registry)) throw notConfigured();
    return { chainId: BigInt(chain), vault: lib().getAddress(vault.toLowerCase()), registry, contracts };
  } catch {
    throw notConfigured();
  }
}

// --- what the person types

// a plain decimal of at most 6 decimals in millionths, or null
function millionths(text) {
  const trimmed = typeof text === 'string' ? text.trim() : '';
  const m = trimmed.length <= 32 && /^([0-9]+)(?:\.([0-9]{1,6}))?$/.exec(trimmed);
  return m ? BigInt(m[1]) * PPM + BigInt((m[2] ?? '').padEnd(6, '0')) : null;
}

const badAmount = () => new Error('Enter the amount in USDC, above 0: digits and at most 6 decimals after a point, '
  + 'for example 25 or 25.50.');

export function parseAmount(text) {
  const n = millionths(text);
  if (n === null || n === 0n) throw badAmount();
  return n;
}

const badPrice = () => new Error('Enter the highest price per CS in csUSDC, with at most 6 decimals after a point, or '
  + 'leave it empty.');
const highPrice = () => new Error('The highest price per CS is at most 1000000 csUSDC.');

/** Millionths of csUSDC per CS; 0 is no limit. */
export function parsePrice(text) {
  if (typeof text === 'string' && text.trim() === '') return 0n;
  const n = millionths(text);
  if (n === null) throw badPrice();
  if (n > MAX_CS_PRICE) throw highPrice();
  return n;
}

// --- the Credits address

const P = (1n << 255n) - 19n;

function power(base, exponent) {
  let out = 1n;
  for (let b = base % P, e = exponent; e > 0n; e >>= 1n, b = (b * b) % P) {
    if (e & 1n) out = (out * b) % P;
  }
  return out;
}

const D = ((P - 121665n) * power(121666n, P - 2n)) % P;
const SQRT_MINUS_1 = power(2n, (P - 1n) / 4n);
const L = (1n << 252n) + 27742317777372353535851937790883648493n; // the order of the base point

// a + b in extended coordinates [X, Y, Z, T], the formulas that hold for every two points of this curve, a = b too
function add([x1, y1, z1, t1], [x2, y2, z2, t2]) {
  const a = ((y1 - x1 + P) * (y2 - x2 + P)) % P;
  const b = ((y1 + x1) * (y2 + x2)) % P;
  const c = (((2n * D * t1) % P) * t2) % P;
  const d = (2n * z1 * z2) % P;
  const e = b - a + P;
  const f = d - c + P;
  const g = d + c;
  const h = b + a;
  return [(e * f) % P, (g * h) % P, (f * g) % P, (e * h) % P];
}

const isIdentity = ([x, y, z]) => x === 0n && y === z;

// Whether key is one an ed25519 private key can have: a point of the curve with y below p (RFC 8032, 5.1.3), in the
// subgroup of order L, and not its identity. The sign of x does not matter: a point and its negative are in the same
// subgroups.
function isPublicKey(key) {
  const y = BigInt(lib().hexlify(Uint8Array.from(key).reverse())) & ((1n << 255n) - 1n);
  if (y >= P) return false;
  const y2 = (y * y) % P;
  const u = (y2 + P - 1n) % P;
  const v = (D * y2 + 1n) % P; // never 0: -1/d is not a square
  const v3 = (((v * v) % P) * v) % P;
  const uv3 = (u * v3) % P;
  let x = (uv3 * power((((uv3 * v3) % P) * v) % P, (P - 5n) / 8n)) % P;
  const vx2 = (((v * x) % P) * x) % P;
  if (vx2 !== u) {
    if (vx2 !== (P - u) % P) return false; // no x: not on the curve
    x = (x * SQRT_MINUS_1) % P;
  }
  const point = [x, y, 1n, (x * y) % P];
  if (isIdentity(point)) return false;
  let sum = [0n, 1n, 1n, 0n];
  for (let bit = 252n; bit >= 0n; bit--) {
    sum = add(sum, sum);
    if ((L >> bit) & 1n) sum = add(sum, point);
  }
  return isIdentity(sum);
}

/**
 * The 32 bytes (hex) of a Credits wallet's address, for a deposit. A Credits address has no checksum, so this cannot
 * find every typing error: it refuses what no wallet can have (most mistyped addresses) and the bridge's own contracts.
 */
export function parseCreditsAddress(text, config) {
  if (!tenContracts(config?.contracts)) throw notConfigured();
  const trimmed = typeof text === 'string' ? text.trim() : text;
  const key = keyBytes(trimmed);
  if (key === null) {
    throw new Error('That is not a Credits address: check it character by character.');
  }
  if (isZeroKey(key)) throw new Error('That address is all zeros: nobody can receive there.');
  // canonical text: one key has one text
  if (config.contracts.includes(trimmed)) {
    throw new Error('That is a contract of the bridge, not a wallet: a deposit to it would be lost.');
  }
  if (!isPublicKey(key)) {
    throw new Error('That is not a Credits address (it is not a valid key): check it character by character.');
  }
  return lib().hexlify(key);
}

// --- the estimate

const bigger = (a, b) => (a > b ? a : b);
const smaller = (a, b) => (a < b ? a : b);

/**
 * What Credits makes of a deposit of amount at the standard fees, as MintParams.split rounds it:
 * bridge + swap + conversion + csusdc = amount. conversion buys CS; what finds no CS comes back as csUSDC.
 */
export function estimate(amount) {
  const bridge = smaller(amount, bigger(BRIDGE_FEE_MIN, (amount * BRIDGE_FEE_RATE) / PPM));
  const rest = amount - bridge;
  let budget = smaller((rest * CONVERSION_RATE) / PPM, CONVERSION_MAX);
  if (budget < CONVERSION_MIN && rest >= 10n * CONVERSION_MIN) budget = CONVERSION_MIN;
  const swap = (budget * SWAP_FEE + PPM - 1n) / PPM;
  return { bridge, swap, conversion: budget - swap, csusdc: rest - budget };
}

// value in csUSDC with two decimals: figures to read, never to send
function cents(value) {
  const c = (value + 5_000n) / 10_000n;
  return c === 0n && value > 0n ? 'less than 0.01' : `about ${units(c, 2)}`;
}

/** What a deposit of amount gives and costs, as [name, line, ...]; pol is the vault's fee once it is read. */
export function quoteRows(amount, pol = null) {
  const e = estimate(amount);
  return [
    ['You receive on Credits', `${cents(e.csusdc)} csUSDC`, `+ CS worth ${cents(e.conversion)} USDC`,
      `= ${cents(e.csusdc + e.conversion)} USDC in all`],
    ['It costs you', `${cents(e.bridge + e.swap)} USDC, ${pol === null ? `up to ${units(MAX_GAS_FEE, 18)}` : units(pol, 18)} POL `
      + 'and the Polygon gas'],
  ];
}

// --- the vault and USDC, through the user's wallet

async function read(request, to, iface, name, ...args) {
  const data = iface.encodeFunctionData(name, args);
  const result = await request({ method: 'eth_call', params: [{ to, data }, 'latest'] });
  return iface.decodeFunctionResult(name, result)[0];
}

const wrongNetwork = (chain, config) => Object.assign(
  new Error(`Wrong network: your wallet is on ${networkName(chain)}. Switch it to ${networkName(config.chainId)}.`),
  { wrongNetwork: true });

async function checkVault(request, config) {
  const chain = BigInt(await request({ method: 'eth_chainId' }));
  if (chain !== config.chainId) throw wrongNetwork(chain, config);
  let separator;
  try {
    separator = await read(request, config.vault, vaultInterface(), 'domainSeparator');
  } catch {
    separator = null;
  }
  const want = lib().TypedDataEncoder.hashDomain(
    { name: 'CreditsUsdcVault', version: '1', chainId: config.chainId, verifyingContract: config.vault });
  if (separator !== want) {
    throw new Error('Could not confirm that the configured address is the bridge vault on this network. Do not deposit '
      + 'from here.');
  }
}

const closed = (why) => new Error(`Deposits are closed: ${why}`);
const roomText = (room) => `The vault has room for ${usd(room)} USDC more at the moment: deposit at most that.`;
const minText = (min) => `The smallest deposit is ${usd(min)} USDC.`;
const notEnoughUsdc = 'Not enough USDC in your account. The bridge takes native USDC, not USDC.e.';
const shortApproval = 'The approval does not cover the amount. Review the deposit again.';
const feeChanged = 'The vault’s POL fee changed. Review the deposit again.';

// What the vault and the account hold now, for a deposit of amount from from; throws why it cannot be made.
async function depositState(request, config, from, amount) {
  const iface = vaultInterface();
  const vault = (name) => read(request, config.vault, iface, name);
  const [paused, withdrawOnly, signers, cap, used, minimum, pool, target, gasFee, token] = await Promise.all(
    ['paused', 'withdrawOnly', 'signers', 'effectiveCap', 'userUsdc', 'minDeposit', 'gasPool', 'gasPoolTarget',
      'gasFee', 'usdc'].map(vault));
  if (paused !== false) throw closed('the vault is paused.');
  if (withdrawOnly !== false) throw closed('this vault only pays withdrawals now.');
  if (signers.length < MIN_SIGNERS) throw closed(`the vault has fewer than ${MIN_SIGNERS} signers.`);
  if (amount < minimum) throw new Error(minText(minimum));
  const room = cap > used ? cap - used : 0n;
  if (amount > room) throw new Error(roomText(room));
  if (gasFee > MAX_GAS_FEE) throw new Error('The vault reports a POL fee above its own maximum. Do not deposit from here.');
  // no fee from one and a half times the target on: a margin, as the pool may fall before the transaction is mined
  const fee = 2n * pool >= 3n * target ? 0n : gasFee;
  const erc20 = usdcInterface();
  const [balance, allowance, pol] = await Promise.all([
    read(request, token, erc20, 'balanceOf', from),
    read(request, token, erc20, 'allowance', from, config.vault),
    request({ method: 'eth_getBalance', params: [from, 'latest'] }).then(BigInt),
  ]);
  if (balance < amount) {
    throw new Error(`Your account holds ${usd(balance)} USDC, less than the amount. The bridge takes native USDC, `
      + 'not USDC.e.');
  }
  if (pol <= fee) {
    throw new Error(`Not enough POL: the vault takes ${units(fee, 18)} POL with the deposit, and the gas comes on top.`);
  }
  return { usdc: token, fee, balance, allowance, pol, room, minimum };
}

// the three things the person chose, checked again wherever they are used
function chosen(config, address, amount, maxCsPrice) {
  const creditsTo = parseCreditsAddress(address, config);
  if (typeof amount !== 'bigint' || amount <= 0n) throw badAmount();
  if (typeof maxCsPrice !== 'bigint' || maxCsPrice < 0n) throw badPrice();
  if (maxCsPrice > MAX_CS_PRICE) throw highPrice();
  return creditsTo;
}

/** The review of a deposit: what is shown to the person before the wallet is asked to move money. */
export async function loadDeposit({ config, request, from, amount, address, maxCsPrice = 0n }) {
  chosen(config, address, amount, maxCsPrice);
  await checkVault(request, config);
  const state = await depositState(request, config, from, amount);
  return { from, amount, address: address.trim(), maxCsPrice, estimate: estimate(amount), ...state };
}

// --- sending

const VAULT_REFUSALS = {
  DepositsClosed: 'Deposits are closed: the vault is paused, or only pays withdrawals.',
  TooFewSigners: 'Deposits are closed: the vault has too few signers.',
  GasFeeOutOfRange: feeChanged,
  ERC20InsufficientBalance: notEnoughUsdc,
  ERC20InsufficientAllowance: shortApproval,
};

const TOKEN_TEXTS = [
  [/exceeds balance/, notEnoughUsdc],
  [/exceeds allowance/, shortApproval],
  [/blacklisted/, 'USDC has blocked this account or the vault: it refuses the transfer.'],
  [/^Pausable: paused$/, 'USDC itself is paused: it accepts no transfer for now.'],
];

const revertData = (err) => [err?.data, err?.data?.data, err?.data?.originalError?.data, err?.error?.data]
  .find((d) => typeof d === 'string' && /^0x[0-9a-fA-F]{8}/.test(d));

// The reason of a revert's data in plain words, or null; state is what the vault held just before.
function refusalText(data, state) {
  if (data === undefined) return null;
  if (data.startsWith('0x08c379a0')) { // Error(string): the words of a contract are not shown
    try {
      const [words] = lib().AbiCoder.defaultAbiCoder().decode(['string'], '0x' + data.slice(10));
      const found = TOKEN_TEXTS.find(([re]) => re.test(words));
      if (found) return found[1];
    } catch {
      // not a string
    }
    return 'The vault or USDC refuses this call (Error).';
  }
  for (const iface of [vaultInterface(), usdcInterface()]) {
    let name;
    try {
      name = iface.parseError(data)?.name;
    } catch {
      continue;
    }
    if (!name) continue;
    if (name === 'BelowMinDeposit') return minText(state.minimum);
    if (name === 'CapExceeded') return roomText(state.room);
    return VAULT_REFUSALS[name] ?? `The vault or USDC refuses this call (${name}).`;
  }
  return null;
}

const rejected = (err) => [err?.code, err?.data?.originalError?.code, err?.error?.code].includes(4001)
  || err?.code === 'ACTION_REJECTED';

// tx with its gas limit, with claim.js's margin: the estimate, a fifth of it and 30,000 more.
async function withGas(request, tx) {
  try {
    const gas = BigInt(await request({ method: 'eth_estimateGas', params: [tx] }));
    return { ...tx, gas: '0x' + (gas + gas / 5n + 30_000n).toString(16) };
  } catch {
    return tx;
  }
}

// The receipt of hash, or null if none with a status came in time.
async function receiptOf(request, hash, tries, waitMs) {
  for (let i = 0; i < tries; i++) {
    try {
      const receipt = await request({ method: 'eth_getTransactionReceipt', params: [hash] });
      if (/^0x0*[01]$/.test(receipt?.status)) return receipt; // without a status nothing is known
    } catch {
      // the transaction is out: ask again
    }
    await new Promise((done) => setTimeout(done, waitMs));
  }
  return null;
}

// Throws unless nothing has changed since the review: the page's own word, the network and the account.
async function unchanged(request, config, review) {
  const still = () => {
    if (review.voided) throw new Error('Something changed after the review. Review the deposit again.');
  };
  still();
  await checkVault(request, config);
  const [account] = await request({ method: 'eth_accounts' });
  if (!account || !same(account, review.from)) throw new Error('The account changed. Review the deposit again.');
  still();
}

// Simulates tx from the user's account and asks the wallet to send it; what names it. Returns its hash.
async function ask({ config, request, review }, tx, state, what, none) {
  try {
    await request({ method: 'eth_call', params: [tx, 'latest'] });
  } catch (err) {
    throw new Error(refusalText(revertData(err), state)
      ?? 'The vault or USDC refuses this call, or the wallet could not simulate it. Nothing was sent.');
  }
  const sized = await withGas(request, tx);
  await unchanged(request, config, review); // the wallet takes time: check as late as can be
  const unsure = () => new Error(`The wallet did not answer properly: the ${what} may or may not have been sent. `
    + 'Look at your wallet’s activity before you try again.');
  let hash;
  try {
    const chainId = '0x' + config.chainId.toString(16); // a wallet on another chain must not send it
    hash = await request({ method: 'eth_sendTransaction', params: [{ ...sized, chainId }] });
  } catch (err) {
    if (rejected(err)) throw new Error(`You rejected it in your wallet: ${none}`);
    if (/insufficient funds/i.test(err?.message ?? '')) throw new Error(`Not enough POL for the gas: ${none}`);
    const why = refusalText(revertData(err), state);
    throw why ? new Error(why) : unsure();
  }
  if (typeof hash !== 'string' || !/^0x[0-9a-fA-F]{64}$/.test(hash)) throw unsure();
  return hash;
}

// The deposit id in the vault's own Deposit event of this very deposit, or null.
function depositId(receipt, config, review, creditsTo) {
  const iface = vaultInterface();
  for (const log of receipt.logs ?? []) {
    if (!same(log.address, config.vault)) continue;
    let event;
    try {
      event = iface.parseLog(log);
    } catch {
      continue;
    }
    if (event?.name === 'Deposit' && same(event.args.from, review.from) && event.args.amount === review.amount
      && same(event.args.creditsTo, creditsTo)) return event.args.id;
  }
  return null;
}

/**
 * Sends the deposit of a review: the approval of exactly the amount first if the allowance is short, then the deposit.
 * A review sends once. It throws while no deposit transaction is out; after that it returns
 * {status: 'deposited' | 'failed' | 'unconfirmed' | 'unfound', hash, id}. onStep({step, total, what, hash}) is told
 * before each wallet request and when a hash is there.
 */
export async function sendDeposit({ config, review, request, onStep = () => {}, tries = RECEIPT_TRIES,
  waitMs = RECEIPT_WAIT_MS }) {
  const { from, amount, address, maxCsPrice } = review;
  const creditsTo = chosen(config, address, amount, maxCsPrice); // never to a contract, whatever the form did
  if (review.used) {
    throw new Error('This review was used already. Look at your wallet’s activity, then review the deposit again.');
  }
  review.used = true;
  const context = { config, request, review };
  const reread = async () => {
    await unchanged(request, config, review);
    const state = await depositState(request, config, from, amount);
    if (state.fee !== review.fee) throw new Error(feeChanged);
    if (!same(state.usdc, review.usdc)) throw new Error('The vault’s USDC changed. Do not deposit from here.');
    return state;
  };
  let state = await reread();
  const total = state.allowance < amount ? 2 : 1;
  if (total === 2) {
    onStep({ step: 1, total, what: 'approve' });
    const data = usdcInterface().encodeFunctionData('approve', [config.vault, amount]);
    const hash = await ask(context, { from, to: state.usdc, data }, state, 'approval', 'nothing was sent.');
    onStep({ step: 1, total, what: 'approve', hash });
    const receipt = await receiptOf(request, hash, tries, waitMs);
    if (!receipt) {
      throw new Error(`The approval was sent but is not confirmed yet (transaction ${hash}). Nothing was deposited. `
        + 'When your wallet shows it confirmed, review the deposit again.');
    }
    if (BigInt(receipt.status) !== 1n) {
      throw new Error(`The approval failed on chain (transaction ${hash}): nothing was deposited.`);
    }
    state = await reread();
    for (let reads = 1; state.allowance < amount && reads < ALLOWANCE_READS; reads++) {
      await new Promise((done) => setTimeout(done, waitMs));
      state = await reread();
    }
    if (state.allowance < amount) throw new Error(shortApproval);
  }
  onStep({ step: total, total, what: 'deposit' });
  const data = vaultInterface().encodeFunctionData('deposit', [amount, creditsTo, maxCsPrice]);
  const tx = { from, to: config.vault, data, value: '0x' + state.fee.toString(16) };
  const none = total === 2 ? 'the deposit was not sent. The approval of step 1 stays.' : 'nothing was sent.';
  const hash = await ask(context, tx, state, 'deposit', none);
  onStep({ step: total, total, what: 'deposit', hash });
  const receipt = await receiptOf(request, hash, tries, waitMs);
  if (!receipt) return { status: 'unconfirmed', hash };
  if (BigInt(receipt.status) !== 1n) return { status: 'failed', hash };
  const id = depositId(receipt, config, review, creditsTo);
  return id === null ? { status: 'unfound', hash } : { status: 'deposited', hash, id };
}

/** What the page says of a sendDeposit result. */
export function outcomeText({ status, hash, id }) {
  switch (status) {
    case 'deposited':
      return `Deposit ${id} is in the vault. Transaction ${hash}. The csUSDC usually arrives within a few minutes in `
        + 'your Credits wallet.';
    case 'failed':
      return `The deposit transaction ${hash} failed on chain: nothing was deposited.`;
    case 'unconfirmed':
      return `Sent, not confirmed yet: do not send again. Transaction ${hash}. Your wallet shows when it is confirmed.`;
    default:
      return `Transaction ${hash} is confirmed, but the page found no deposit of yours in it: do not send again, and `
        + 'look at the transaction in a block explorer.';
  }
}

// --- the page

const NETWORKS = { 1: 'Ethereum', 137: 'Polygon PoS', 31337: 'Private test network',
  80002: 'Polygon Amoy (test network)' };
const networkName = (id) => NETWORKS[id] ?? `chain ${id}`;
const EXPLORERS = { 137: 'https://polygonscan.com', 80002: 'https://amoy.polygonscan.com' };

/** What the person checks in the review, as [name, line, ...]. */
export function reviewRows(review) {
  return [
    ['You deposit', `${usd(review.amount)} USDC`],
    ['From your account', review.from],
    ['To this Credits address', review.address],
    ...quoteRows(review.amount, review.fee),
    ...(review.maxCsPrice ? [['Highest price per CS', `${usd(review.maxCsPrice)} csUSDC`]] : []),
    ['Your wallet asks', review.allowance < review.amount ? 'twice: to approve this exact amount, then to deposit'
      : 'once: to deposit'],
  ];
}

/** The technical details of the review, as [name, value]. */
export function detailRows(review, config) {
  return [
    ['Network', `${NETWORKS[config.chainId] ?? 'chain'} (chain id ${config.chainId})`],
    ['Vault', config.vault],
    ['USDC contract', review.usdc],
    ['Your USDC now', `${usd(review.balance)} USDC`],
    ['Your POL now', `${units(review.pol, 18)} POL`],
  ];
}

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
    config = readDepositConfig((name) => document.querySelector(`meta[name="${name}"]`)?.content ?? '');
  } catch (err) {
    return say(err.message, true);
  }
  // the vault's contract, for whoever wants to look at it; a private network has no explorer
  const explorer = EXPLORERS[config.chainId];
  const contract = el(explorer ? 'a' : 'span', config.vault);
  if (explorer) {
    Object.assign(contract, { href: `${explorer}/address/${config.vault}`, target: '_blank', rel: 'noopener noreferrer' });
  }
  rows($('about'), [['Network', `${NETWORKS[config.chainId] ?? 'chain'} (chain id ${config.chainId})`],
    ['Vault contract', '']]);
  $('about').lastElementChild.append(contract);
  if (!window.ethereum) {
    return say('No wallet found. Open this page in a browser with a Polygon wallet, or in your wallet’s browser.', true);
  }
  const request = (args) => window.ethereum.request(args);

  let review = null;
  let sending = false;
  let turn = 0; // a late answer of an older review is dropped
  let account = null; // the one the last review was asked for
  let connecting = false; // eth_requestAccounts is out: which account it will give is not known yet
  let announced = null; // the accounts the wallet named meanwhile
  let sentHash = null; // the deposit's, of the send under way
  // while a send is under way nothing of it can be edited: a request in the wallet still pays what was reviewed
  const lock = (on) => {
    for (const id of ['amount', 'address', 'price']) $(id).disabled = on;
    $('review').disabled = on;
  };
  // the costs beside the amount, as it is typed; nothing while it is no amount, or while the review says them
  const quote = () => {
    let costs = null;
    try {
      costs = quoteRows(parseAmount($('amount').value));
    } catch {
      // still being typed: the review says what is wrong
    }
    if (costs) rows($('costs'), costs);
    $('quote').hidden = !costs || review !== null;
  };
  const reset = () => {
    turn++;
    if (review) review.voided = true; // a send under way asks the wallet for nothing more
    review = null;
    $('result').hidden = true;
    $('mine').checked = false;
    $('send').disabled = true;
    $('switch').hidden = true;
    quote();
  };
  const failed = (err) => {
    say(err.message, true);
    $('switch').hidden = !err.wrongNetwork;
  };
  const network = async () => {
    try {
      const chain = BigInt(await request({ method: 'eth_chainId' }));
      if (chain !== config.chainId) failed(wrongNetwork(chain, config));
    } catch {
      // the review asks again
    }
  };
  const changed = (what) => {
    reset();
    if (sending) {
      // once the deposit has its hash nothing is open in the wallet, and the line with the hash stands
      if (!sentHash) say(`${what} A request may still be open in your wallet: reject it there.`, true);
      return;
    }
    say(`${what} Review the deposit again.`);
    network();
  };

  $('switch').addEventListener('click', async () => {
    try {
      await request({ method: 'wallet_switchEthereumChain', params: [{ chainId: '0x' + config.chainId.toString(16) }] });
    } catch (err) {
      say(err?.code === 4902 ? `Your wallet does not know this network (chain id ${config.chainId}): add it there, then `
        + 'switch to it.' : 'The wallet did not switch the network: switch it there.', true);
    }
  });

  $('form').addEventListener('submit', async (event) => {
    event.preventDefault();
    if (sending) return;
    reset();
    const mine = turn;
    try {
      const amount = parseAmount($('amount').value);
      const address = $('address').value.trim();
      parseCreditsAddress(address, config);
      const maxCsPrice = parsePrice($('price').value);
      say('Reading the vault and your account…');
      announced = null;
      connecting = true;
      let from;
      try {
        [from] = await request({ method: 'eth_requestAccounts' });
      } finally {
        connecting = false;
      }
      if (!from) throw new Error('The wallet gave no account.');
      if (mine !== turn) return;
      account = from;
      if (announced && !same(announced[0], from)) return changed('The account changed.');
      const got = await loadDeposit({ config, request, from, amount, address, maxCsPrice });
      if (mine !== turn) return;
      review = got;
      quote();
      rows($('details'), reviewRows(got));
      rows($('more'), detailRows(got, config));
      $('result').hidden = false;
      say('Check every line below, then tick the box.');
    } catch (err) {
      if (mine === turn) failed(err);
    }
  });
  for (const id of ['amount', 'address', 'price']) {
    $(id).addEventListener('input', () => {
      reset();
      say('');
    });
  }

  const ready = () => Boolean(review) && !review.used && !sending && $('mine').checked;
  $('mine').addEventListener('change', () => {
    $('send').disabled = !ready();
  });

  $('send').addEventListener('click', async () => {
    if (!ready()) return;
    const current = review;
    sending = true;
    sentHash = null;
    $('send').disabled = true;
    lock(true);
    $('sent').textContent = '';
    const over = () => {
      sending = false;
      lock(false);
      reset();
    };
    const onStep = ({ step, total, what, hash }) => {
      const where = `Step ${step} of ${total}: ${what === 'approve' ? 'approve the amount' : 'deposit'}.`;
      if (!hash) return say(`${where} Check the transaction in your wallet.`);
      say(`${where} Sent, waiting for it to be confirmed…`);
      if (what === 'deposit') {
        sentHash = hash;
        // kept apart from the status: no later change takes it away
        $('sent').textContent = `Deposit sent: do not send it again. Transaction ${hash}.`;
      }
    };
    try {
      const got = await sendDeposit({ config, review: current, request, onStep });
      over();
      $('sent').textContent = outcomeText(got);
      say('');
    } catch (err) {
      over();
      if (sentHash === null) failed(err);
      else say(''); // the line with the hash says what is known
    }
  });

  window.ethereum.on?.('chainChanged', () => changed('The network changed.'));
  // wallets also announce the account already in use, and the one just being connected: only another one is a change
  window.ethereum.on?.('accountsChanged', (accounts) => {
    if (connecting) announced = accounts;
    else if (!account || !accounts?.[0] || !same(accounts[0], account)) changed('The account changed.');
  });

  $('review').disabled = false;
  network();
}

if (typeof document !== 'undefined' && document.getElementById('mine')) boot();
