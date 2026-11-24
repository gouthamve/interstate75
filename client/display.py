"""Panel setup and framebuffer access.

The panel size comes from config.py on the board (PANEL = "128x128"); without
one it is 64x64. `fb` holds one 0x00RRGGBB word per pixel, row by row; call
show() after changing it.
"""
import micropython
import interstate75

try:
    from config import PANEL
except ImportError:
    PANEL = "64x64"

W, H = (int(v) for v in PANEL.lower().split("x"))
N = W * H

try:
    _display = getattr(interstate75, "DISPLAY_INTERSTATE75_{}X{}".format(W, H))
except AttributeError:
    raise ValueError("config.py: unsupported PANEL " + PANEL)

i75 = interstate75.Interstate75(display=_display)
graphics = i75.display

try:
    fb = memoryview(graphics)
    direct = len(fb) == N * 4
except TypeError:
    direct = False

if not direct:
    # Firmware does not expose the framebuffer: draw into our own and copy
    # pixel by pixel (slow, but works).
    fb = bytearray(N * 4)


def _slow_copy():
    g = graphics
    i = 0
    for y in range(H):
        for x in range(W):
            g.set_pen(g.create_pen(fb[i + 2], fb[i + 1], fb[i]))
            g.pixel(x, y)
            i += 4


def show():
    if not direct:
        _slow_copy()
    i75.update(graphics)


@micropython.viper
def fill(dst, colour: int, n: int):
    d = ptr32(dst)
    i = 0
    while i < n:
        d[i] = colour
        i += 1


def message(lines, level=100):
    """Replace the picture with short lines of text."""
    fill(fb, 0, N)
    if not direct:
        graphics.set_pen(graphics.create_pen(0, 0, 0))
        graphics.clear()
    g = graphics
    g.set_font("bitmap8")
    g.set_pen(g.create_pen(level, level, level))
    y = 2
    for line in lines:
        g.text(line, 1, y, -1, 1)
        y += 10
    i75.update(g)
