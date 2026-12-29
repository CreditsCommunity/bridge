# ProGuard configuration for the shrinker size probe (see tools/shrink_probe.py).
# Paths come from -include'd per-variant files and from shrink_probe.py (-injars, -outjars, -libraryjars).

-optimizationpasses 3
-allowaccessmodification
-dontnote
-dontwarn

# Attributes the executor or the serialized form can depend on. No line numbers, no local names.
-keepattributes *Annotation*,InnerClasses,EnclosingMethod

# Entry point: the contract class, its public methods, fields and constructor (public API and
# @Getter methods, which are public).
-keep public class * extends com.credits.scapi.v3.SmartContract {
    public <init>(...);
    public *;
}
# State of the contract itself is Java-serialized: keep every instance field, with its name.
-keepclassmembers class * extends com.credits.scapi.v3.SmartContract {
    !static <fields>;
    static final long serialVersionUID;
}
# Getter annotations must survive on the methods that carry them.
-keepclassmembers class * {
    @com.credits.scapi.annotations.Getter <methods>;
}

# Every Serializable class: keep its name (never renamed, merged or repackaged), serialVersionUID,
# all instance fields with names and types, and the serialization hooks.
-keepnames class * implements java.io.Serializable
-keepclassmembers class * implements java.io.Serializable {
    static final long serialVersionUID;
    !static <fields>;
    private void writeObject(java.io.ObjectOutputStream);
    private void readObject(java.io.ObjectInputStream);
    private void readObjectNoData();
    java.lang.Object writeReplace();
    java.lang.Object readResolve();
}
