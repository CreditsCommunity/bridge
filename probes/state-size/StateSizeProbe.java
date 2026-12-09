import com.credits.scapi.annotations.Getter;
import com.credits.scapi.v3.SmartContract;

import java.math.BigDecimal;
import java.util.TreeMap;

/**
 * Probe (not the bridge): how the time of one call grows with the serialized state size.
 * State: a TreeMap of token-balance-like entries (44-char base58-like key, scale-6 value) plus a
 * byte[] blob. Deterministic: keys and values come from a counter, never from time or randomness.
 */
public class StateSizeProbe extends SmartContract {

    private static final String ALPHABET = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz";
    private static final int MAX_ENTRIES_PER_CALL = 5000;
    private static final int MAX_KB_PER_CALL = 1024;

    private TreeMap<String, BigDecimal> balances = new TreeMap<>();
    private byte[] blob = new byte[0];
    private long seq = 0;
    private long touches = 0;

    public StateSizeProbe() {
        super();
    }

    /** Adds entries (at most 5000 per call); returns the number of entries in the map. */
    public int grow(int entries) {
        if (entries < 0 || entries > MAX_ENTRIES_PER_CALL) {
            throw new IllegalStateException("entries out of range 0.." + MAX_ENTRIES_PER_CALL);
        }
        for (int i = 0; i < entries; i++) {
            long n = seq++;
            balances.put(key(n), BigDecimal.valueOf((n * 7919L) % 1000000007L, 6));
        }
        return balances.size();
    }

    /** Appends kb kilobytes of deterministic bytes to the blob (at most 1024 per call); returns its length. */
    public int growBlob(int kb) {
        if (kb < 0 || kb > MAX_KB_PER_CALL) {
            throw new IllegalStateException("kb out of range 0.." + MAX_KB_PER_CALL);
        }
        byte[] next = new byte[blob.length + kb * 1024];
        System.arraycopy(blob, 0, next, 0, blob.length);
        for (int i = blob.length; i < next.length; i++) {
            next[i] = (byte) ((i * 31) ^ (i >>> 8));
        }
        blob = next;
        return blob.length;
    }

    /** A trivial state change. */
    public long touch() {
        touches++;
        return touches;
    }

    public String payable(BigDecimal amount, byte[] userData) {
        throw new IllegalStateException("no payments");
    }

    @Getter
    public String size() {
        return balances.size() + "," + blob.length + "," + touches;
    }

    /** 44 characters from the base58 alphabet, a pure function of n. */
    private static String key(long n) {
        StringBuilder sb = new StringBuilder(44);
        long x = n * 6364136223846793005L + 1442695040888963407L;
        for (int i = 0; i < 44; i++) {
            x = x * 6364136223846793005L + 1442695040888963407L;
            sb.append(ALPHABET.charAt((int) ((x >>> 33) % 58)));
        }
        return sb.toString();
    }
}
