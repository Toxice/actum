"""Turn docs/icon.ico into the Windows resource that `go build` links into actum.exe by itself.

Run it after changing the icon: python scripts/icon.py
"""
import pathlib
import struct

root = pathlib.Path(__file__).resolve().parent.parent
ico = (root / "docs/icon.ico").read_bytes()
count = struct.unpack_from("<H", ico, 4)[0]
entries = [struct.unpack_from("<BBBBHHII", ico, 6 + 16 * i) for i in range(count)]
images = [ico[e[7]:e[7] + e[6]] for e in entries]
group = ico[:6] + b"".join(struct.pack("<BBBBHHIH", *e[:7], i + 1) for i, e in enumerate(entries))
tree = {3: {i + 1: b for i, b in enumerate(images)}, 14: {1: group}}  # RT_ICON, RT_GROUP_ICON

# three levels of tables (type, id, language), then the data entries, then the data
tables = 16 + 8 * len(tree) + sum(16 + 8 * len(ids) + 24 * len(ids) for ids in tree.values())
leaves = [b for ids in tree.values() for b in ids.values()]
head, sub, leaf, relocs, data, blobs = b"", 16 + 8 * len(tree), 0, [], tables + 16 * len(leaves), b""


def table(items):
    return struct.pack("<IIHHHH", 0, 0, 0, 0, 0, len(items)) + b"".join(struct.pack("<II", *x) for x in items)


top, body = [], b""
for kind, ids in tree.items():
    top.append((kind, sub | 0x80000000))
    langs = sub + 16 + 8 * len(ids)
    body += table([(n, langs + 24 * i | 0x80000000) for i, n in enumerate(ids)])
    for _ in ids:
        body += table([(0x409, tables + 16 * leaf)])
        leaf += 1
    sub = langs + 24 * len(ids)
for i, b in enumerate(leaves):
    relocs.append(tables + 16 * i)
    head += struct.pack("<IIII", data + len(blobs), len(b), 0, 0)
    blobs += b + b"\0" * (-len(b) % 8)
section = table(top) + body + head + blobs

at = 20 + 40
coff = struct.pack("<HHIIIHH", 0x8664, 1, 0, at + len(section) + 10 * len(relocs), 1, 0, 0)
coff += struct.pack("<8sIIIIIIHHI", b".rsrc", 0, 0, len(section), at, at + len(section), 0, len(relocs), 0, 0x40000040)
coff += section + b"".join(struct.pack("<IIH", r, 0, 3) for r in relocs)  # 3: relative to the image base
coff += struct.pack("<8sIhHBB", b".rsrc", 0, 1, 0, 3, 0) + struct.pack("<I", 4)
(root / "cmd/actum/icon_windows_amd64.syso").write_bytes(coff)
