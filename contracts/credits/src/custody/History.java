//! module: History
//! requires: Cert Enc Err
    /**
     * Custody's signer history (spec §5.6.1; plan Task 23): every key that was a member of the copy since set 0, with its
     * node wallet and, once a false claim was recorded for it, that claim's id (the keys `proveFalseSignature` accepts,
     * one false claim each). At most MAX = 2,048 keys (Registry registers at most 2,048 keys in the bridge's life, M1).
     * Packed: an entry is signer(20) ‖ node index(2) ‖ falseId + 1 (2, 0 = no claim; a falseId is below 2,048 because each
     * key has one); the node wallets are kept once in a table of 32-byte entries and referenced by index. A key already
     * held keeps its first node wallet. Review L-6: a SignerSet is always applied, whatever the history holds; a key that
     * does not fit is not recorded, counted in `unrecorded` and shown by getHistoryInfo, and such a key can never be
     * proved (reachable only if Registry's bound were exceeded).
     */
    static final class History implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int MAX = 2048;
        static final int ENT = 24;
        static final int MAX_LIST = 100;
        byte[] ent = new byte[0];
        byte[] nodes = new byte[0];
        long unrecorded;

        int size() {
            return ent.length / ENT;
        }

        /** The index of signer (20 bytes), or -1. */
        int find(byte[] s20) {
            for (int i = 0; i < ent.length; i += ENT) {
                int k = 0;
                while (k < 20 && ent[i + k] == s20[k]) {
                    k++;
                }
                if (k == 20) {
                    return i / ENT;
                }
            }
            return -1;
        }

        private int node(byte[] n32) {
            for (int i = 0; i < nodes.length; i += 32) {
                int k = 0;
                while (k < 32 && nodes[i + k] == n32[k]) {
                    k++;
                }
                if (k == 32) {
                    return i / 32;
                }
            }
            nodes = java.util.Arrays.copyOf(nodes, nodes.length + 32);
            System.arraycopy(n32, 0, nodes, nodes.length - 32, 32);
            return nodes.length / 32 - 1;
        }

        /** Records the keys of m that are not held yet, up to MAX; the rest are counted in `unrecorded`. */
        void add(Members m) {
            for (int i = 0; i < m.signers.length; i++) {
                byte[] s = Enc.bytes(m.signers[i], 20, "address");
                if (find(s) >= 0) {
                    continue;
                }
                if (size() >= MAX) {
                    unrecorded++;
                    continue;
                }
                int n = node(m.nodes[i]);
                byte[] e = java.util.Arrays.copyOf(ent, ent.length + ENT);
                System.arraycopy(s, 0, e, ent.length, 20);
                e[ent.length + 20] = (byte) (n >> 8);
                e[ent.length + 21] = (byte) n;
                ent = e;
            }
        }

        byte[] signer(int i) {
            return java.util.Arrays.copyOfRange(ent, i * ENT, i * ENT + 20);
        }

        byte[] node(int i) {
            int n = (ent[i * ENT + 20] & 0xff) << 8 | ent[i * ENT + 21] & 0xff;
            return java.util.Arrays.copyOfRange(nodes, n * 32, n * 32 + 32);
        }

        /** The falseId recorded for entry i, or -1. */
        long claim(int i) {
            return ((ent[i * ENT + 22] & 0xff) << 8 | ent[i * ENT + 23] & 0xff) - 1L;
        }

        void mark(int i, long falseId) {
            ent[i * ENT + 22] = (byte) ((falseId + 1) >> 8);
            ent[i * ENT + 23] = (byte) (falseId + 1);
        }

        /** getSignerHistory: up to min(count, 100) lines signer|nodeWallet|marked from index from. */
        String text(int from, int count) {
            StringBuilder b = new StringBuilder();
            int k = 0;
            for (int i = Math.max(from, 0); i < size() && k < Math.min(count, MAX_LIST); i++, k++) {
                b.append(k == 0 ? "" : "\n").append(Enc.of(signer(i))).append('|').append(Enc.encode(node(i))).append('|')
                        .append(claim(i) >= 0 ? 1 : 0);
            }
            return b.toString();
        }
    }
