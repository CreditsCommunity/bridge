//! module: Reserve
//! requires: Amt Enc
    /**
     * One slash (spec §5.6.1 `slashes`, §5.6.4; the source of the Slashed certificate): its node wallet, the key,
     * when, the prover, the CS that went to the reserve and what is left of it, the prover's 10 % and whether it
     * was paid, the falseId it came from (-1: slashUnbound), the appeal (time, evidence hash) and whether an
     * `uphold` applied (revision 9.7).
     */
    static final class Slash implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        long id;
        byte[] node;
        String signer;
        long at;
        byte[] prover;
        long cs;
        long left;
        long proverShare;
        boolean proverPaid;
        long falseId = -1;
        long appealAt;
        byte[] evidence;
        boolean upheld;
    }

    /**
     * The slash reserve (spec §5.6.1, §5.6.4), slimmed for revision 9.6 (no pooled reserve, no compaction here):
     * the total, the slash records (the last 256, Task 13) and the executed reserve payout lists still to pay (at
     * most 4 lists of 16 entries node32 ‖ units(8) ‖ paid(1), Task 14). Task 12 holds the state and the getters.
     */
    static final class Reserve implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int MAX_SLASHES = 256;
        static final int MAX_LISTS = 4;
        static final int MAX_ENTRIES = 16;
        static final int PAY = 41;
        long total;
        long nextId;
        final java.util.TreeMap<Long, Slash> slashes = new java.util.TreeMap<>();
        /** proposalId -> packed entries. */
        final java.util.TreeMap<Long, byte[]> payouts = new java.util.TreeMap<>();

        /** The prover shares not yet paid. */
        long unpaidShares() {
            long s = 0;
            for (Slash x : slashes.values()) {
                s += x.proverPaid ? 0 : x.proverShare;
            }
            return s;
        }

        /**
         * getSlash: the Slashed fields in catalogue order (slashId|nodeWallet|signer|slashedAt|prover|reserveCs), then
         * reserveLeft|proverShare|proverPaid|falseId|appealAt|evidenceHash|upheld ("" none).
         */
        String text(long id) {
            Slash s = slashes.get(id);
            return s == null ? "" : String.join("|", Long.toString(s.id), Enc.encode(s.node), s.signer,
                    Long.toString(s.at), Enc.encode(s.prover), Amt.dec(s.cs), Amt.dec(s.left), Amt.dec(s.proverShare),
                    s.proverPaid ? "1" : "0", Long.toString(s.falseId), Long.toString(s.appealAt),
                    s.evidence == null ? "" : Enc.of(s.evidence), s.upheld ? "1" : "0");
        }

        /** getReserve: total|unpaidProverShares|payouts (proposalId:paid/entries, comma-joined). */
        String text() {
            StringBuilder b = new StringBuilder();
            for (java.util.Map.Entry<Long, byte[]> e : payouts.entrySet()) {
                int paid = 0;
                byte[] l = e.getValue();
                for (int i = 0; i < l.length / PAY; i++) {
                    paid += l[i * PAY + 40];
                }
                b.append(b.length() == 0 ? "" : ",").append(e.getKey()).append(':').append(paid).append('/')
                        .append(l.length / PAY);
            }
            return Amt.dec(total) + "|" + Amt.dec(unpaidShares()) + "|" + b;
        }
    }
