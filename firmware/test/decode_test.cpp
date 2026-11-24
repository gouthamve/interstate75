// Checks the firmware's frame decoders against the server's encoders, on the
// host. The frames and bytes are the ones in server/proto/proto_test.go
// (TestGolden); change both together.
#include <cstdio>
#include <cstdlib>
#include <string>
#include <vector>

#include "../src/decode.hpp"
#include "../src/text.hpp"

namespace {

const uint16_t PREV[16] = {0, 0, 0, 0, 0xF800, 0xF800, 0, 0, 0, 0, 0, 0, 0x07E0, 0, 0, 0x001F};
const uint16_t CUR[16] = {0, 0xFFFF, 0, 0, 0xF800, 0x1234, 0, 0, 0, 0, 0, 0, 0x07E0, 0xABCD, 0, 0x8410};
const char DELTA[] = "01000100ffff03000100341207000300cdab00001084";
const char PAL[] = "0000ffff00f83412e007cdab1084" "00010000020300000000000004050006";
constexpr uint32_t N = 16;

int failures;

void check(bool ok, const char *what) {
    printf("%s %s\n", ok ? "ok  " : "FAIL", what);
    failures += !ok;
}

std::vector<uint8_t> unhex(const char *s) {
    std::vector<uint8_t> out;
    for (; s[0] && s[1]; s += 2) out.push_back(uint8_t(strtoul(std::string(s, 2).c_str(), nullptr, 16)));
    return out;
}

std::vector<uint8_t> words(const uint16_t *v, uint32_t n) {
    std::vector<uint8_t> out;
    for (uint32_t i = 0; i < n; i++) {
        out.push_back(uint8_t(v[i]));
        out.push_back(uint8_t(v[i] >> 8));
    }
    return out;
}

// What a pixel must come out as: 8-bit channels, dimmed, gamma corrected to
// 14 bits, dithered down to 10.
uint32_t expect(uint16_t c, uint32_t scale, uint32_t dither) {
    uint32_t r = (c >> 8) & 0xF8, g = (c >> 3) & 0xFC, b = (c << 3) & 0xF8;
    r |= r >> 5;
    g |= g >> 6;
    b |= b >> 5;
    auto channel = [&](uint32_t v) { return (decode::gamma14(v * scale >> 8) + dither) >> 4; };
    return channel(r) | channel(g) << 10 | channel(b) << 20;
}

} // namespace

int main() {
    // A map that reverses the pixels, to prove the decoders go through it.
    uint32_t out[N], map[N];
    for (uint32_t i = 0; i < N; i++) map[i] = (N - 1 - i) | (i % 16) << 16;
    decode::Target t;
    t.out = out;
    t.map = map;
    t.n = N;

    auto shows = [&](const uint16_t *frame, uint32_t scale) {
        for (uint32_t i = 0; i < N; i++) {
            if (out[N - 1 - i] != expect(frame[i], scale, i % 16)) return false;
        }
        return true;
    };

    for (uint32_t scale : {256u, 128u, 0u}) {
        decode::set_brightness(t, scale);
        const std::string at = " at brightness " + std::to_string(scale);

        auto cur = words(CUR, N), prev = words(PREV, N);
        check(decode::raw(t, cur.data(), cur.size()) && shows(CUR, scale), ("raw" + at).c_str());

        decode::raw(t, prev.data(), prev.size());
        auto spans = unhex(DELTA);
        check(decode::delta(t, spans.data(), spans.size()) && shows(CUR, scale), ("delta" + at).c_str());

        decode::raw(t, prev.data(), prev.size());
        auto pal = unhex(PAL);
        check(decode::palette(t, pal.data(), 7, pal.size()) && shows(CUR, scale), ("palette" + at).c_str());
    }

    // Frames that do not fit the picture are refused and change nothing.
    decode::set_brightness(t, 256);
    auto prev = words(PREV, N);
    decode::raw(t, prev.data(), prev.size());
    bool refused = true;
    for (const char *bad : {"11000100ffff", "00001100ffff", "0000", "0100010011", "0f000200ffffffff"}) {
        auto spans = unhex(bad);
        refused = refused && !decode::delta(t, spans.data(), spans.size());
    }
    check(refused && shows(PREV, 256), "bad spans refused");
    check(!decode::raw(t, prev.data(), prev.size() - 2), "short raw frame refused");
    auto pal = unhex(PAL);
    check(!decode::palette(t, pal.data(), 7, pal.size() - 1), "short palette frame refused");

    // Full white reaches the panel's full 10 bits; black stays black whatever the dither.
    check(decode::pack(t, 0xFFFF, 15) == (1023u | 1023u << 10 | 1023u << 20), "white is full scale");
    check(decode::pack(t, 0, 15) == 0, "black is black");

    // Status text, shown here to be looked at.
    constexpr int W = 64, H = 32;
    static uint32_t panel[W * H], straight[W * H];
    for (uint32_t i = 0; i < W * H; i++) straight[i] = i;
    decode::Target screen;
    screen.out = panel;
    screen.map = straight;
    screen.n = W * H;
    decode::set_brightness(screen, 256);
    text::message(screen, W, H, {"NO SERVER", "192.168.", "1.25 A-Z:"});
    uint32_t lit = 0;
    for (int y = 0; y < H; y++) {
        for (int x = 0; x < W; x++) {
            lit += panel[y * W + x] != 0;
            putchar(panel[y * W + x] ? '#' : '.');
        }
        putchar('\n');
    }
    check(lit > 200 && lit < 800, "text drawn");

    return failures ? 1 : 0;
}
