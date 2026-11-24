// Frame decoders: RGB565 pixels from the wire, written straight into the
// buffer the panel is scanned from. Nothing here depends on the board, so the
// same code runs in the host test (test/decode_test.cpp).
#pragma once

#include <cmath>
#include <cstddef>
#include <cstdint>

namespace decode {

// Where pixels go. The panel shows 10 bits per channel; the tables hold 14
// bits of linear light, and the 4 spare bits are spent as a 4x4 ordered
// dither, so dark colours keep their steps instead of collapsing to black.
struct Target {
    uint32_t *out = nullptr;       // scan buffer: R | G << 10 | B << 20
    const uint32_t *map = nullptr; // per picture pixel: index in out | dither threshold << 16
    uint32_t n = 0;                // pixels in the picture
    uint16_t red[32], green[64], blue[32];
};

// Linear light for an 8-bit value, 0..1023 << 4. Non-zero values never reach
// zero: the dither shows a 1 as one lit pixel in sixteen.
inline uint16_t gamma14(uint32_t v) {
    if (v == 0) return 0;
    const double light = std::round(16368.0 * std::pow(v / 255.0, 2.2));
    return light < 1 ? 1 : uint16_t(light);
}

// scale is 0..256. Dimming is applied to the 8-bit value, before gamma, so
// the brightness setting is even to the eye.
inline void set_brightness(Target &t, uint32_t scale) {
    static uint16_t table[256];
    static bool built = false;
    if (!built) {
        for (uint32_t v = 0; v < 256; v++) table[v] = gamma14(v);
        built = true;
    }
    for (uint32_t v = 0; v < 32; v++) {
        t.red[v] = t.blue[v] = table[((v << 3 | v >> 2) * scale) >> 8];
    }
    for (uint32_t v = 0; v < 64; v++) {
        t.green[v] = table[((v << 2 | v >> 4) * scale) >> 8];
    }
}

inline uint32_t pack(const Target &t, uint32_t c, uint32_t dither) {
    return ((t.red[c >> 11] + dither) >> 4) |
           ((t.green[(c >> 5) & 63] + dither) >> 4) << 10 |
           ((t.blue[c & 31] + dither) >> 4) << 20;
}

inline void put(const Target &t, uint32_t i, uint32_t c) {
    const uint32_t m = t.map[i];
    t.out[m & 0xffff] = pack(t, c, m >> 16);
}

inline uint32_t word(const uint8_t *p) { return p[0] | uint32_t(p[1]) << 8; }

// A whole frame: one RGB565 word per pixel.
inline bool raw(const Target &t, const uint8_t *src, size_t len) {
    if (len != size_t(t.n) * 2) return false;
    for (uint32_t i = 0; i < t.n; i++) put(t, i, word(src + i * 2));
    return true;
}

// Changes against the frame before: spans of (pixels to skip, pixels that
// follow, the pixels). A frame with a bad span changes nothing.
inline bool delta(const Target &t, const uint8_t *src, size_t len) {
    if (len & 1) return false;
    size_t at = 0;
    uint32_t pixel = 0;
    while (at < len) {
        if (len - at < 4) return false;
        const uint32_t skip = word(src + at), count = word(src + at + 2);
        at += 4;
        if (skip > t.n - pixel || count > t.n - pixel - skip) return false;
        if (len - at < size_t(count) * 2) return false;
        pixel += skip + count;
        at += size_t(count) * 2;
    }
    at = 0;
    pixel = 0;
    while (at < len) {
        pixel += word(src + at);
        uint32_t count = word(src + at + 2);
        at += 4;
        for (; count; count--, at += 2) put(t, pixel++, word(src + at));
    }
    return true;
}

// A whole frame of few colours: the colours, then one index byte per pixel.
inline bool palette(const Target &t, const uint8_t *src, uint32_t colours, size_t len) {
    if (colours > 256 || len != size_t(colours) * 2 + t.n) return false;
    uint16_t pal[256] = {};
    for (uint32_t i = 0; i < colours; i++) pal[i] = uint16_t(word(src + i * 2));
    const uint8_t *index = src + colours * 2;
    for (uint32_t i = 0; i < t.n; i++) put(t, i, pal[index[i]]);
    return true;
}

} // namespace decode
