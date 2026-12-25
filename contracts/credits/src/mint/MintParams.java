//! module: MintParams
//! requires: Amt Cert Decisions Enc Err
    /**
     * Mint's parameters and the conversion arithmetic of a mint order (spec §5.5b step 3, revision 8 §5.7.1 step 2, R2).
     * Amounts are 10^-6 csUSDC units; rate and swapFee are parts per million. The decision kinds that change them come
     * with the witness (Task 21).
     *
     * split(a): bridge = max(bridgeFee, floor(bridgeFeeRate x a)), at most a (none while blocked); n = a - bridge; budget = min(floor(rate x n),
     * conversionMax), raised to conversionMin when n >= 10 x conversionMin (none while blocked, nor for a recipient that
     * can never be delivered a claim, N8); swap = ceil(swapFee x budget) is charged on the budget whether or not it fills
     * (R2). The order is fee = bridge + swap, conversion = budget - swap, net = a - bridge - budget, so net + fee +
     * conversion = a.
     *
     * It is also Mint's decision target (spec §5.5b, §5.9.3): `param` keys bridgeFee, minDeposit, conversionRate,
     * conversionMin, conversionMax, swapFee, bridgeFeeRate (a decimal of at most 6 decimals, within the hard caps of §11: `cap`; a
     * raise waits 7 days, a lowering applies at once; minDeposit, also as its own kind, at two thirds, at once),
     * `conflict` (majority, at once: ends `mismatch`) and `block` (majority, at once).
     */
    static final class MintParams implements java.io.Serializable, Decisions.Target {
        private static final long serialVersionUID = 1L;
        /** Hard cap of a mint order (spec §11: MAX_DEPOSIT 1,000,000 csUSDC). */
        static final long MAX_DEPOSIT = 1_000_000_000_000L;
        static final long PPM = 1_000_000L;
        long bridgeFee = 50_000L;
        long minDeposit = 5_000_000L;
        long rate = 20_000L;
        long convMin = 1_000_000L;
        long convMax = 20_000_000L;
        long swapFee = 1_000L;
        long bridgeFeeRate = 5_000L;
        /** The record state the block and conflict decisions change (wired by the outer class). */
        Mints mints;
        static final int K_PARAM = 1;
        static final int K_MIN_DEPOSIT = 7;
        static final int K_BLOCK = 9;
        static final int K_CONFLICT = 11;
        static final String[] KEYS = {"bridgeFee", "minDeposit", "conversionRate", "conversionMin", "conversionMax", "swapFee",
            "bridgeFeeRate"};

        /** {net, fee, conversion} of a deposit of a units. */
        long[] split(long a, boolean blocked, boolean noConversion) {
            long bridge = blocked ? 0 : Amt.bridgeFee(a, bridgeFee, bridgeFeeRate);
            long n = a - bridge;
            long budget = 0;
            long swap = 0;
            if (!blocked && !noConversion) {
                budget = Math.min(n * rate / PPM, convMax);
                if (budget < convMin && n >= 10 * convMin) {
                    budget = convMin;
                }
                swap = (budget * swapFee + PPM - 1) / PPM;
            }
            return new long[] {n - budget, bridge + swap, budget - swap};
        }

        /** getParams: bridgeFee|minDeposit|conversionRate|conversionMin|conversionMax|swapFee|bridgeFeeRate, as decimals. */
        String text() {
            return Amt.dec(bridgeFee) + "|" + Amt.dec(minDeposit) + "|" + Amt.dec(rate) + "|" + Amt.dec(convMin) + "|"
                    + Amt.dec(convMax) + "|" + Amt.dec(swapFee) + "|" + Amt.dec(bridgeFeeRate);
        }
    
        private int index(String key) {
            for (int i = 0; i < KEYS.length; i++) {
                if (KEYS[i].equals(key)) {
                    return i;
                }
            }
            return -1;
        }

        private long get(int i) {
            return new long[] {bridgeFee, minDeposit, rate, convMin, convMax, swapFee, bridgeFeeRate}[i];
        }

        /** The hard caps of §11 for v as KEYS[i]'s new value, against the other current values. */
        private boolean fits(int i, long v) {
            return i == 0 ? v <= 1_000_000L && minDeposit > v
                    : i == 1 ? v >= 2_000_000L && v <= 1_000_000_000L && v > bridgeFee
                    : i == 2 ? v <= 100_000L
                    : i == 3 ? v <= convMax
                    : i == 4 ? v >= convMin && v <= 100_000_000L : v <= 10_000L;
        }

        private static boolean minDeposit(int kind, String key) {
            return kind == K_MIN_DEPOSIT || key.equals("minDeposit");
        }

        @Override
        public int risk(int kind, String key, String value) {
            if (kind == K_BLOCK) {
                return Decisions.RISK_NOW;
            }
            if (kind == K_CONFLICT) {
                if (mints.mismatch < 0 || !key.equals(Long.toString(mints.mismatch))) {
                    throw Err.err("state", "no conflict");
                }
                if (!value.equals(Enc.of(mints.mmA)) && !value.equals(Enc.of(mints.mmB))) {
                    throw Err.err("mismatch", "hash");
                }
                return Decisions.RISK_NOW;
            }
            int i = kind == K_MIN_DEPOSIT ? 1 : kind == K_PARAM ? index(key) : -1;
            if (i < 0) {
                return -1;
            }
            if (!value.matches("[0-9]{1,12}(\\.[0-9]{1,6})?")) {
                throw Cert.bad();
            }
            long v = new java.math.BigDecimal(value).movePointRight(6).longValue();
            if (!fits(i, v)) {
                throw Err.err("cap", KEYS[i]);
            }
            return i == 1 ? Decisions.RISK_NOW : v > get(i) ? Decisions.RISK_RAISE : Decisions.RISK_LOWER;
        }

        @Override
        public int threshold(int kind, String key, int n) {
            return minDeposit(kind, key) ? Cert.twoThirds(n) : Cert.majority(n);
        }

        @Override
        public void apply(int kind, String key, String value, long proposalId, long executedAt, long now) {
            if (kind == K_BLOCK) {
                if (!mints.blocked) {
                    mints.blocked = true;
                    mints.blockedAt = executedAt;
                }
            } else if (kind == K_CONFLICT) {
                if (mints.mismatch >= 0 && key.equals(Long.toString(mints.mismatch))) {
                    Mints.Rec r = mints.recs.get(mints.mismatch);
                    if (r != null) {                      // resolved: the same id cannot open a mismatch again
                        r.clearOthers();
                        r.resolved = true;
                    }
                    mints.mismatch = -1;
                    mints.mmA = null;
                    mints.mmB = null;
                }
            } else {
                int i = kind == K_MIN_DEPOSIT ? 1 : index(key);
                long v = new java.math.BigDecimal(value).movePointRight(6).longValue();
                if (fits(i, v)) {
                    if (i == 0) {
                        bridgeFee = v;
                    } else if (i == 1) {
                        minDeposit = v;
                    } else if (i == 2) {
                        rate = v;
                    } else if (i == 3) {
                        convMin = v;
                    } else if (i == 4) {
                        convMax = v;
                    } else if (i == 5) {
                        swapFee = v;
                    } else {
                        bridgeFeeRate = v;
                    }
                }
            }
        }
    }
