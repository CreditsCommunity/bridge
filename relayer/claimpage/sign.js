// The page on which a relayer operator signs with the Polygon wallet. It takes the typed data the relayer prints
// (Bind and Leave, spec 4.1), says it in words, and has the wallet sign exactly that with eth_signTypedData_v4. It asks
// no server, sends no transaction and takes nothing else: not another domain, type or field.
//
// ethers is the vendored build, loaded before this module.

const lib = () => globalThis.ethers;

const NAME = 'CreditsUsdcBridgeBind';
const VERSION = '1';
const MAX_TEXT = 4096; // the longest the relayer prints is under 1,000 characters
const NETWORKS = { 137: 'Polygon', 80002: 'Polygon Amoy test network' };

const fields = (list) => list.split(',').map((f) => {
  const [type, name] = f.split(' ');
  return { name, type };
});
const DOMAIN_TYPE = fields('string name,string version,uint256 chainId');
// the type strings of internal/eip712
const TYPES = new Map([
  ['Bind', fields('bytes32 nodeWallet,address evmWallet,address evmSigner,bytes32 csReturn,uint256 chainId,'
    + 'bytes32 creditsContract,uint64 nonce')],
  ['Leave', fields('bytes32 nodeWallet,uint256 chainId,bytes32 creditsContract,uint64 nonce')],
]);

// no message ever repeats what was pasted: it may be a key
const refuse = (what) => new Error(`This page does not sign that: ${what}.`);

const isObject = (v) => typeof v === 'object' && v !== null && !Array.isArray(v);

// v is an object with exactly the keys of names
function exact(v, names, what) {
  if (!isObject(v) || Object.keys(v).length !== names.length || !names.every((n) => Object.hasOwn(v, n))) {
    throw refuse(`${what} does not have exactly the expected fields`);
  }
  return v;
}

const sameFields = (got, want, what) => {
  if (!Array.isArray(got) || got.length !== want.length) throw refuse(`${what} is not the expected type`);
  got.forEach((f, i) => {
    exact(f, ['name', 'type'], what);
    if (f.name !== want[i].name || f.type !== want[i].type) throw refuse(`${what} is not the expected type`);
  });
};

const FORMS = {
  bytes32: (v) => /^0x[0-9a-f]{64}$/.test(v),
  address: (v) => /^0x[0-9a-f]{40}$/.test(v) && !/^0x0{40}$/.test(v),
  uint64: (v) => /^(0|[1-9][0-9]{0,19})$/.test(v) && BigInt(v) < 1n << 64n,
  uint256: (v) => /^(0|[1-9][0-9]{0,77})$/.test(v) && BigInt(v) < 1n << 256n,
};

const b58 = (hex) => lib().encodeBase58(hex);
const sum = (address) => lib().getAddress(address);

/** The configuration of the page: the Polygon chain and, optional, the Registry contract. */
export function readPageConfig(get) {
  const chain = get('bridge-chain-id');
  const registry = get('bridge-registry');
  if (!/^[1-9][0-9]{0,17}$/.test(chain) || (registry !== '' && !/^[1-9A-HJ-NP-Za-km-z]{32,44}$/.test(registry))) {
    throw new Error('This copy of the page is not configured correctly: do not use it.');
  }
  return { chainId: BigInt(chain), registry: registry || null };
}

/**
 * Reads the pasted typed data. Returns the data to sign (built anew from the checked values, so that what is shown is
 * what is signed), the wallet the message names (null for a Leave), a summary and the fields in words.
 */
export function parseTypedData(text, config) {
  if (typeof text !== 'string' || text.length > MAX_TEXT) throw refuse('the text is too long');
  let d;
  try {
    d = JSON.parse(text);
  } catch {
    throw refuse('it is not the typed data the relayer prints (never paste a key or a recovery phrase)');
  }
  exact(d, ['types', 'primaryType', 'domain', 'message'], 'the typed data');
  const type = d.primaryType;
  const want = TYPES.get(type);
  if (!want) throw refuse('it is not a Bind or a Leave of the bridge');
  exact(d.types, ['EIP712Domain', type], 'the list of types');
  sameFields(d.types.EIP712Domain, DOMAIN_TYPE, 'the domain type');
  sameFields(d.types[type], want, 'the message type');
  const domain = exact(d.domain, ['name', 'version', 'chainId'], 'the domain');
  if (domain.name !== NAME || domain.version !== VERSION) throw refuse('it is not of the bridge’s domain');
  if (!Number.isSafeInteger(domain.chainId) || BigInt(domain.chainId) !== config.chainId) {
    throw refuse(`it is not for chain ${config.chainId}`);
  }
  const m = exact(d.message, want.map((f) => f.name), 'the message');
  const message = {};
  for (const { name, type: t } of want) {
    if (typeof m[name] !== 'string' || !FORMS[t](m[name])) throw refuse(`the field ${name} is not valid`);
    message[name] = m[name];
  }
  if (message.chainId !== String(config.chainId)) throw refuse('the message is for another chain than its domain');
  const registry = b58(message.creditsContract);
  if (config.registry && registry !== config.registry) throw refuse('it names another Registry contract than this site');

  const node = b58(message.nodeWallet);
  const last = [
    ['Network', `${NETWORKS[config.chainId] ?? 'chain'} (chain id ${config.chainId})`],
    ['Registry contract (Credits)', config.registry ? `${registry} (the one of this site)`
      : `${registry} (not checked: this copy of the page names no Registry)`],
    ['Number of the request (nonce)', message.nonce],
  ];
  let summary;
  let rows;
  let wallet = null;
  if (type === 'Bind') {
    if (message.evmSigner === message.evmWallet) throw refuse('the signing key is the Polygon wallet itself');
    wallet = message.evmWallet;
    const csReturn = b58(message.csReturn);
    summary = `With this signature your Polygon wallet ${sum(wallet)} declares that the relayer of the Credits node `
      + `wallet ${node} signs with the key ${sum(message.evmSigner)}, and that the bond and the rewards return to the `
      + `Credits wallet ${csReturn}. Check that this last wallet is yours.`;
    rows = [
      ['Polygon wallet that must sign', sum(wallet)],
      ['Node wallet of the relayer (Credits)', node],
      ['Signing key of the relayer (Polygon address)', sum(message.evmSigner)],
      ['CS return wallet (receives the bond and the rewards: check it is yours)', csReturn],
    ];
  } else {
    summary = `With this signature you ask that the relayer of the Credits node wallet ${node} leaves the bridge. The `
      + 'message names no Polygon wallet: connect the one you used for the bond.';
    rows = [['Node wallet of the relayer (Credits)', node]];
  }
  const data = {
    types: { EIP712Domain: DOMAIN_TYPE, [type]: want },
    primaryType: type,
    domain: { name: NAME, version: VERSION, chainId: domain.chainId },
    message,
  };
  return { primaryType: type, data, wallet, summary, rows: [...rows, ...last] };
}

/** The signature of parsed by the connected wallet, checked to be that account's. */
export async function signWith({ request, parsed, config }) {
  const [account] = (await request({ method: 'eth_requestAccounts' })) ?? [];
  if (typeof account !== 'string') throw new Error('The wallet gave no account.');
  if (parsed.wallet && account.toLowerCase() !== parsed.wallet) {
    throw new Error(`Connect the wallet ${sum(parsed.wallet)}: the connected account is another one.`);
  }
  const chain = BigInt(await request({ method: 'eth_chainId' }));
  if (chain !== config.chainId) {
    throw new Error(`Wrong network: your wallet is on chain ${chain}. Switch it to chain ${config.chainId}.`);
  }
  const { data } = parsed;
  const signature = await request({ method: 'eth_signTypedData_v4', params: [account, JSON.stringify(data)] });
  let who = null;
  if (typeof signature === 'string' && /^0x[0-9a-fA-F]{130}$/.test(signature)) {
    try {
      who = lib().verifyTypedData(data.domain, { [data.primaryType]: data.types[data.primaryType] }, data.message,
        signature);
    } catch {
      who = null;
    }
  }
  if (who?.toLowerCase() !== account.toLowerCase()) {
    throw new Error('The wallet’s answer is not a signature of this message by the connected account. The relayer '
      + 'needs an ordinary key wallet, not a contract wallet.');
  }
  return signature;
}

function boot() {
  const $ = (id) => document.getElementById(id);
  const say = (message, error = false) => {
    $('status').textContent = message;
    $('status').className = error ? 'error' : '';
  };
  const el = (tag, content) => {
    const e = document.createElement(tag);
    e.textContent = content;
    return e;
  };
  const list = (node, pairs) => node.replaceChildren(...pairs.flatMap(([k, v]) => [el('dt', k), el('dd', v)]));

  if (window.top !== window.self) return say('This page must not be shown inside another page.', true);
  let config;
  try {
    config = readPageConfig((name) => document.querySelector(`meta[name="${name}"]`)?.content ?? '');
  } catch (err) {
    return say(err.message, true);
  }
  list($('about'), [['Network', `${NETWORKS[config.chainId] ?? 'chain'} (chain id ${config.chainId})`]]);

  let parsed = null;
  let turn = 0; // a signature that comes after the text changed is dropped
  const reset = () => {
    turn += 1;
    parsed = null;
    $('review').hidden = true;
    $('done').hidden = true;
    $('signature').value = '';
    say('');
  };

  $('typed').addEventListener('input', reset);
  $('paste').addEventListener('submit', (event) => {
    event.preventDefault();
    reset();
    try {
      parsed = parseTypedData($('typed').value.trim(), config);
    } catch (err) {
      return say(err.message, true);
    }
    $('summary').textContent = parsed.summary;
    list($('fields'), parsed.rows);
    $('sign').disabled = false;
    $('review').hidden = false;
  });
  $('sign').addEventListener('click', async () => {
    if (!parsed) return;
    if (!window.ethereum) {
      return say('No wallet found. Open this page in a browser with your Polygon wallet, or in the wallet’s browser.',
        true);
    }
    const mine = turn;
    $('sign').disabled = true;
    say('Look at your wallet…');
    try {
      const signature = await signWith({ request: (a) => window.ethereum.request(a), parsed, config });
      if (mine !== turn) return;
      $('signature').value = signature;
      $('copy').textContent = 'Copy';
      $('done').hidden = false;
      say('Signed. Paste the signature where the relayer asks for it.');
    } catch (err) {
      if (mine === turn) say(err.message, true);
    } finally {
      $('sign').disabled = false;
    }
  });
  $('copy').addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText($('signature').value);
      $('copy').textContent = 'Copied';
    } catch {
      $('copy').textContent = 'Not copied: select the text';
    }
  });
  $('check').disabled = false;
}

if (typeof document !== 'undefined' && document.getElementById('typed')) boot();
