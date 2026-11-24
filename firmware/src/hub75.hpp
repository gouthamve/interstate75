// Drives the HUB75 panel from the board's second core.
#pragma once

#include <cstdint>

namespace hub75 {

constexpr uint32_t MAX_PIXELS = 32768;

// Whether a w x h picture can be shown. Panels taller than 64 rows are taken
// to be 64-row panels chained side by side, the picture's second 64 rows on
// the second panel (how a 128x128 is built from two 128x64s).
bool supports(uint32_t w, uint32_t h);

// Lays out the scan buffer for a w x h picture. False if unsupported.
bool setup(uint32_t w, uint32_t h);

// The buffer the panel is scanned from, and where each picture pixel lives in
// it (see decode::Target). Valid after setup.
uint32_t *buffer();
const uint32_t *map();

// Starts scanning on core 1 and returns once it is running.
void start();

} // namespace hub75
