// HUB75 scan-out, after Pimoroni's hub75 and ArtMatrix drivers (MIT): one PIO
// state machine shifts a row of pixels out by DMA, a second latches it and
// times the output-enable pulse. Each row is sent once per bit of colour
// depth, lit for twice as long each time.
#include "hub75.hpp"

#include "hardware/clocks.h"
#include "hardware/dma.h"
#include "hardware/irq.h"
#include "hardware/pio.h"
#include "hub75.pio.h"
#include "pico/flash.h"
#include "pico/multicore.h"
#include "pico/stdlib.h"

namespace hub75 {
namespace {

constexpr uint PIN_DATA = 0;    // R0 G0 B0 R1 G1 B1
constexpr uint PIN_ROW = 6;     // A B C D E
constexpr uint PIN_CLOCK = 11;
constexpr uint PIN_LATCH = 12;  // then output enable on 13
constexpr uint BIT_DEPTH = 10;
// Output-enable time for the lowest bit, in PIO cycles; each bit above
// doubles it. Pimoroni's value for the RP2350.
constexpr uint32_t OE_CYCLES = 6;

// Ordered dither thresholds for the 4 bits the panel cannot show.
constexpr uint8_t BAYER[16] = {0, 8, 2, 10, 12, 4, 14, 6, 3, 11, 1, 9, 15, 7, 13, 5};

// Two pixels per word pair: the row from the panel's top half, then the same
// row of its bottom half, as the two halves are shifted in together.
uint32_t scan[MAX_PIXELS];
uint32_t pixel_map[MAX_PIXELS];

uint32_t chain_w, chain_h; // the panels as wired: one long strip
const PIO pio = pio0;
uint sm_data, sm_row, data_offset;
int channel;
uint32_t row, bit;
volatile bool running;

void __not_in_flash_func(row_done)() {
    if (!dma_channel_get_irq1_status(channel)) return;
    dma_channel_acknowledge_irq1(channel);

    // The clock edge for a pixel falls inside the next one, so the last real
    // pair needs a pair behind it.
    pio_sm_put_blocking(pio, sm_data, 0);
    pio_sm_put_blocking(pio, sm_data, 0);
    hub75_wait_tx_stall(pio, sm_data);
    // The row before must have finished its time lit.
    hub75_wait_tx_stall(pio, sm_row);
    pio_sm_put_blocking(pio, sm_row, row | (OE_CYCLES << 5 << bit));

    if (++row == chain_h / 2) {
        row = 0;
        if (++bit == BIT_DEPTH) bit = 0;
        hub75_data_rgb888_set_shift(pio, sm_data, data_offset, bit);
    }
    dma_channel_set_trans_count(channel, chain_w * 2, false);
    dma_channel_set_read_addr(channel, &scan[row * chain_w * 2], true);
}

void core1_main() {
    // Flash writes on core 0 (settings, updates) pause this core.
    flash_safe_execute_core_init();

    for (uint pin = PIN_DATA; pin <= PIN_LATCH + 1; pin++) {
        gpio_init(pin);
        gpio_set_dir(pin, true);
        gpio_put(pin, pin == PIN_LATCH + 1); // output enable is active low
    }

    sm_data = uint(pio_claim_unused_sm(pio, true));
    sm_row = uint(pio_claim_unused_sm(pio, true));
    data_offset = uint(pio_add_program(pio, &hub75_data_rgb888_program));
    const uint row_offset = uint(pio_add_program(pio, &hub75_row_program));
    hub75_data_rgb888_program_init(pio, sm_data, data_offset, PIN_DATA, PIN_CLOCK);
    hub75_row_program_init(pio, sm_row, row_offset, PIN_ROW, 5, PIN_LATCH, clock_get_hz(clk_sys) / 4000000);
    // Narrow panels shift out too quickly for their drivers at full speed.
    pio_sm_set_clkdiv(pio, sm_data, chain_w <= 32 ? 2.0f : 1.0f);

    channel = dma_claim_unused_channel(true);
    dma_channel_config config = dma_channel_get_default_config(channel);
    channel_config_set_transfer_data_size(&config, DMA_SIZE_32);
    channel_config_set_dreq(&config, pio_get_dreq(pio, sm_data, true));
    dma_channel_configure(channel, &config, &pio->txf[sm_data], nullptr, 0, false);

    irq_set_exclusive_handler(DMA_IRQ_1, row_done);
    dma_channel_set_irq1_enabled(channel, true);
    irq_set_enabled(DMA_IRQ_1, true);

    row = bit = 0;
    hub75_data_rgb888_set_shift(pio, sm_data, data_offset, bit);
    dma_channel_set_trans_count(channel, chain_w * 2, false);
    dma_channel_set_read_addr(channel, scan, true);

    running = true;
    for (;;) __wfi();
}

} // namespace

bool supports(uint32_t w, uint32_t h) {
    return w >= 8 && h >= 8 && w <= 1024 && h <= 1024 && !(h & 1) && (h <= 64 || h % 64 == 0) &&
           w * h <= MAX_PIXELS;
}

bool setup(uint32_t w, uint32_t h) {
    if (!supports(w, h)) return false;
    const uint32_t panels = h > 64 ? h / 64 : 1;
    chain_w = w * panels;
    chain_h = h / panels;

    for (uint32_t y = 0; y < h; y++) {
        const uint32_t panel_y = y % chain_h;
        const uint32_t half_row = panel_y % (chain_h / 2);
        const uint32_t bottom = panel_y >= chain_h / 2;
        for (uint32_t x = 0; x < w; x++) {
            const uint32_t chain_x = (y / chain_h) * w + x;
            const uint32_t index = (half_row * chain_w + chain_x) * 2 + bottom;
            pixel_map[y * w + x] = index | uint32_t(BAYER[(y & 3) << 2 | (x & 3)]) << 16;
        }
    }
    return true;
}

uint32_t *buffer() { return scan; }
const uint32_t *map() { return pixel_map; }

void start() {
    multicore_launch_core1(core1_main);
    while (!running) tight_loop_contents();
}

} // namespace hub75
