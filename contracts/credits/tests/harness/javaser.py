"""The content of a serialized contract state: the Java serialization stream read into plain Python values, every
back-reference expanded. Two states with the same content can differ in bytes only by which equal immutable objects
(a boxed Long, a string) are one object in memory: that depends on how many calls made them, not on what they hold."""
import struct

_PRIM = {"B": ">b", "C": ">H", "D": ">d", "F": ">f", "I": ">i", "J": ">q", "S": ">h", "Z": ">?"}
_END = object()


class _Stream:
    def __init__(self, data):
        self.d, self.i, self.handles = data, 4, []
        assert data[:4] == b"\xac\xed\x00\x05", "not a serialization stream"

    def take(self, fmt):
        v = struct.unpack_from(fmt, self.d, self.i)
        self.i += struct.calcsize(fmt)
        return v[0]

    def raw(self, n):
        v = self.d[self.i:self.i + n]
        self.i += n
        return v

    def utf(self, fmt=">H"):
        return self.raw(self.take(fmt)).decode("utf-8", "surrogatepass")

    def new(self, v):
        self.handles.append(v)
        return len(self.handles) - 1

    def content(self):
        t = self.take(">B")
        if t == 0x70:                                              # null
            return None
        if t == 0x71:                                              # back-reference
            return self.handles[self.take(">i") - 0x7E0000]
        if t in (0x74, 0x7C):                                      # string
            s = self.utf(">H" if t == 0x74 else ">q")
            self.new(s)
            return s
        if t == 0x72:                                              # class descriptor
            name = self.utf()
            self.take(">q")
            desc = {"name": name}
            self.new(desc)
            desc["flags"] = self.take(">B")
            fields = []
            for _ in range(self.take(">H")):
                kind, field = chr(self.take(">B")), self.utf()
                if kind in "L[":
                    self.content()
                fields.append((kind, field))
            desc["fields"] = fields
            self.annotation()
            desc["super"] = self.content()
            return desc
        if t == 0x73:                                              # object
            desc = self.content()
            chain = []
            while desc is not None:
                chain.insert(0, desc)
                desc = desc["super"]
            obj = {"class": chain[-1]["name"]}
            self.new(obj)
            for c in chain:
                for kind, field in c["fields"]:
                    obj[f"{c['name']}.{field}"] = self.content() if kind in "L[" else self.take(_PRIM[kind])
                if c["flags"] & 1:                                 # its own writeObject data
                    obj[f"{c['name']}.data"] = self.annotation()
            return obj
        if t == 0x75:                                              # array
            desc = self.content()
            kind = desc["name"][1]
            arr = []
            self.new(arr)
            n = self.take(">i")
            arr.extend(self.content() if kind in "L[" else self.take(_PRIM[kind]) for _ in range(n))
            return arr
        if t == 0x77:                                              # block data
            return self.raw(self.take(">B"))
        if t == 0x7A:
            return self.raw(self.take(">i"))
        if t == 0x78:
            return _END
        raise ValueError(f"tag {t:#x} at {self.i - 1}")

    def annotation(self):
        out = []
        while (v := self.content()) is not _END:
            out.append(v)
        return out


def content(state: bytes):
    s = _Stream(state)
    v = s.content()
    assert s.i == len(state), "bytes left in the state"
    return v
