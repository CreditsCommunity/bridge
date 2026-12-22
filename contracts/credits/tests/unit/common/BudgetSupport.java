import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.ObjectOutputStream;

/**
 * The state budget of the worst-case tests (plan Task 8, S5, S16; spec §5.11, D24/D25): every
 * contract's StateBudgetTest builds its whole state with every bounded structure at its bound (keys,
 * nonce floors, a copy of 64 members, 2 x 64 flags, pending decisions, channel ends included), measures
 * it with serializedSize (the executor stores the contract by Java serialization) and calls
 * assertBudget. In common/ so that every group's tests (unit.sh compiles common/ with the group) see it.
 */
final class BudgetSupport {
    /** The design gate: 2 MB less 20 % (D24). */
    static final int GATE = 1_638_400;

    private BudgetSupport() {
    }

    /** Bytes of state by Java serialization, as the executor stores it. */
    static int serializedSize(Object state) {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        try (ObjectOutputStream out = new ObjectOutputStream(bytes)) {
            out.writeObject(state);
        } catch (IOException e) {
            throw new AssertionError("not serializable: " + e);
        }
        return bytes.size();
    }

    /**
     * Prints the measure and fails when bytes are above the gate (1,638,400 B) or above the contract's
     * design target (§5.11: Token 1.2 MB, Custody 400 KB, ...): either needs a ruling, never a silent pass.
     */
    static void assertBudget(String contract, int bytes, int target) {
        System.out.println("    " + contract + " worst case serialized: " + bytes + " B (target " + target
                + " B, gate " + GATE + " B)");
        if (bytes > GATE) {
            throw new AssertionError(contract + ": " + bytes + " B above the gate of " + GATE + " B");
        }
        if (bytes > target) {
            throw new AssertionError(contract + ": " + bytes + " B above its target of " + target + " B");
        }
    }

    /** One line of a per-structure breakdown. */
    static int part(String name, Object o) {
        int n = serializedSize(o);
        System.out.println("      " + name + ": " + n + " B");
        return n;
    }
}
