# Credits USDC vault (Polygon PoS)

Dependencies are not vendored (`lib/` is gitignored). Install them from this directory:

    forge install --no-git foundry-rs/forge-std@v1.9.4 OpenZeppelin/openzeppelin-contracts@v5.1.0

Then `forge build` and `forge test`.

## Gas pool

The pool refunds a relayer's Polygon wallet or registered submitter for signed updates and for withdrawals
(`claim`; `executeQueued` / `executeQueuedFrom` that paid at least one entry). A withdrawal's refund is at most 0.1 POL
a payment, never takes the pool below half of `gasPoolTarget`, and never goes past half of `maxRefundPerHour` (spec 6.3); its calldata is credited up to the canonical encoding only.
Tests: `test/GasPool.t.sol`, `test/WithdrawalRefund.t.sol`.

The vault is close to the EIP-170 limit (24,576 bytes; 24,512 now): check `forge build src --sizes` after any change.
