"""Checks the board's frame decoders against the server's encoders.

Run on a board with `make client-test`. The frames and bytes are the ones in
server/proto/proto_test.go (TestGolden); change both together.
"""
import binascii
from array import array

import decode

PREV = (0, 0, 0, 0, 0xF800, 0xF800, 0, 0, 0, 0, 0, 0, 0x07E0, 0, 0, 0x001F)
CUR = (0, 0xFFFF, 0, 0, 0xF800, 0x1234, 0, 0, 0, 0, 0, 0, 0x07E0, 0xABCD, 0, 0x8410)
DELTA = "01000100ffff03000100341207000300cdab00001084"
PAL = "0000ffff00f83412e007cdab1084" + "00010000020300000000000004050006"
N = len(CUR)


def expand(c, scale):
    r = (c >> 8) & 0xF8
    g = (c >> 3) & 0xFC
    b = (c << 3) & 0xF8
    r |= r >> 5
    g |= g >> 6
    b |= b >> 5
    return (r * scale >> 8) << 16 | (g * scale >> 8) << 8 | (b * scale >> 8)


def words(values):
    out = bytearray(len(values) * 2)
    for i, v in enumerate(values):
        out[i * 2] = v & 0xFF
        out[i * 2 + 1] = v >> 8
    return out


def check(name, fb, frame, scale):
    want = [expand(c, scale) for c in frame]
    if list(fb) != want:
        raise AssertionError(name + ": " + repr(list(fb)))
    print("ok", name)


for scale in (256, 128, 0):
    fb = array("I", bytes(N * 4))
    decode.raw(fb, words(CUR), scale, N)
    check("raw at {}".format(scale), fb, CUR, scale)

    decode.raw(fb, words(PREV), scale, N)
    spans = binascii.unhexlify(DELTA)
    assert decode.delta(fb, spans, len(spans) // 2, array("i", [scale, N])) == 0
    check("delta at {}".format(scale), fb, CUR, scale)

    data = binascii.unhexlify(PAL)
    pal = array("I", bytes(256 * 4))
    decode.palette(pal, data, 7, scale)
    decode.indexed(fb, memoryview(data)[14:], pal, N)
    check("palette at {}".format(scale), fb, CUR, scale)

fb = array("I", bytes(4 * 4))
for bad in ("05000100ffff", "00000500ffff", "0000"):
    spans = binascii.unhexlify(bad)
    assert decode.delta(fb, spans, len(spans) // 2, array("i", [256, 4])) == -1, bad
assert list(fb) == [0, 0, 0, 0], "a rejected frame wrote pixels"
print("ok bad spans rejected")
