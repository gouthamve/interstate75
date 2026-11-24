"""Frame decoders: RGB565 from the server into 0x00RRGGBB framebuffer words.

`scale` is the brightness, 0-256. The formats are described in
server/proto/proto.go; tests/test_decode.py checks these against the same
bytes the server's tests produce. Viper functions take at most four
arguments, hence the packed `args`.
"""
import micropython


@micropython.viper
def raw(dst, src, scale: int, n: int):
    d = ptr32(dst)
    s = ptr16(src)
    i = 0
    while i < n:
        c = int(s[i])
        r = (c >> 8) & 0xF8
        g = (c >> 3) & 0xFC
        b = (c << 3) & 0xF8
        r |= r >> 5
        g |= g >> 6
        b |= b >> 5
        d[i] = (((r * scale) >> 8) << 16) | (((g * scale) >> 8) << 8) | ((b * scale) >> 8)
        i += 1


@micropython.viper
def delta(dst, src, words: int, args) -> int:
    """Apply (skip, count, pixels...) spans. args: [scale, pixel count].

    Returns 0, or -1 if the data would write outside the framebuffer.
    """
    d = ptr32(dst)
    s = ptr16(src)
    a = ptr32(args)
    scale = int(a[0])
    limit = int(a[1])
    i = 0
    o = 0
    while i + 2 <= words:
        o += int(s[i])
        count = int(s[i + 1])
        i += 2
        if o + count > limit or i + count > words:
            return -1
        while count > 0:
            c = int(s[i])
            r = (c >> 8) & 0xF8
            g = (c >> 3) & 0xFC
            b = (c << 3) & 0xF8
            r |= r >> 5
            g |= g >> 6
            b |= b >> 5
            d[o] = (((r * scale) >> 8) << 16) | (((g * scale) >> 8) << 8) | ((b * scale) >> 8)
            i += 1
            o += 1
            count -= 1
    if i != words:
        return -1
    return 0


@micropython.viper
def palette(dst, src, count: int, scale: int):
    """Expand `count` RGB565 palette entries into framebuffer words."""
    d = ptr32(dst)
    s = ptr16(src)
    i = 0
    while i < count:
        c = int(s[i])
        r = (c >> 8) & 0xF8
        g = (c >> 3) & 0xFC
        b = (c << 3) & 0xF8
        r |= r >> 5
        g |= g >> 6
        b |= b >> 5
        d[i] = (((r * scale) >> 8) << 16) | (((g * scale) >> 8) << 8) | ((b * scale) >> 8)
        i += 1


@micropython.viper
def indexed(dst, src, pal, n: int):
    """dst[i] = pal[src[i]]. pal must hold 256 entries."""
    d = ptr32(dst)
    s = ptr8(src)
    p = ptr32(pal)
    i = 0
    while i < n:
        d[i] = p[s[i]]
        i += 1
