# Variant (b): shrink, optimize and obfuscate members that are not serialized.
# Names kept by common.pro (public API, serialized classes and their fields) stay as they are.
-repackageclasses ''
-useuniqueclassmembernames
