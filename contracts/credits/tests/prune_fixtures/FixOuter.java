import com.credits.scapi.annotations.Getter;
import com.credits.scapi.v3.SmartContract;

import java.math.BigDecimal;
import java.math.BigInteger;
import java.math.RoundingMode;
import java.util.Arrays;
import java.util.List;
import java.util.TreeSet;

/**
 * CsUsdcFix: the pruner's fixture contract (tests/test_prune.py, plan Task 8b), never deployed. Its
 * outer is the contract API, kept whole; module Fix exercises each rule of Decision 23.
 */
public class CsUsdcFix extends SmartContract {

    static final long EVM_CHAIN_ID = 137L;

    final TreeSet<FixItem> items = new TreeSet<>();
    long total;

    public CsUsdcFix() {
        super();
    }

    /** Reaches FixCalls.called, which reaches helper and deeper (transitively). */
    public int calls() {
        return FixCalls.called();
    }

    /** Stores a FixItem in state: its fields stay whether read or not. */
    public void add(long v) {
        items.add(new FixItem(v));
        total += v;
    }

    /** A Decisions.Target, called through the interface only for threshold. */
    public int target(int n) {
        Decisions.Target t = new FixTarget();
        return t.threshold(0, "", n);
    }

    @Getter
    public long getHits() {
        return FixInit.hits + FixGetter.only();
    }

    @Getter
    public String getFirst() {
        return items.isEmpty() ? "" : items.first().toString();
    }

    /** The adversarial cases (review fix round 1): each value, pruned and unpruned alike. */
    public String adv() {
        FixBase b = new FixSub();
        FixGen<String> g = new FixStr();
        return b.g() + "," + FixLam.run() + "," + FixOvl.h(1) + "," + FixBlk.v + "," + FixBlk.w + ","
                + FixColor.GREEN.code() + "," + FixAnon.anon() + "," + FixAnon.local() + "," + g.make() + ","
                + new FixHolder().get() + "," + FixSwitch.pick(3) + "," + FixHide.ARR[0] + "," + FixHide.LIST
                + "," + FixHide.TABLE.length + "," + new FixNoUid(3).v + "," + FixHide.Cnt.C.n + " "
                + FixHide.Pr.R.nextInt(1000);
    }

    //@MODULES
}
