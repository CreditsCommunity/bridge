// Tests of the console's page script: node --test relayer/internal/console/assets/ (Node 20). No network.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const source = readFileSync(new URL('./console.js', import.meta.url), 'utf8');
const { confirmText, requestTypedSignature, resultText } =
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
