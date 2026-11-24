// Firmware for the Interstate 75 W (RP2350): a display for the frames the
// server sends. Core 0 runs the network and decodes frames; core 1 scans the
// panel.
#include <cstdio>

#include "client.hpp"
#include "config.hpp"
#include "console.hpp"
#include "decode.hpp"
#include "hardware/watchdog.h"
#include "hub75.hpp"
#include "ota.hpp"
#include "pico/stdlib.h"
#include "text.hpp"

namespace {

// The server finds the version of a firmware file by looking for this text.
const char VERSION[] = "I75-FIRMWARE-VERSION=" FW_VERSION;
const char *const version = VERSION + sizeof "I75-FIRMWARE-VERSION=" - 1;

// A new image from the server must reach the server again within this long of
// starting, or the board goes back to the image it had.
constexpr uint32_t TRIAL_MS = 30000;

Config config;
Config edited; // what the console is changing, until saved
decode::Target target;

uint32_t uptime() { return to_ms_since_boot(get_absolute_time()); }

void tick() {
    watchdog_update();
    console::poll(edited, version);
    if (ota::on_trial() && uptime() > TRIAL_MS) {
        printf("update: no server within %lu s, going back\n", (unsigned long)(TRIAL_MS / 1000));
        watchdog_reboot(0, 0, 10);
        for (;;) tight_loop_contents();
    }
}

[[noreturn]] void halt(std::initializer_list<const char *> lines) {
    text::message(target, config.w, config.h, lines);
    for (;;) tick();
}

} // namespace

int main() {
    stdio_init_all();
    const bool configured = config.load();
    if (!hub75::setup(config.w, config.h)) {
        config.w = config.h = 64;
        hub75::setup(64, 64);
    }
    edited = config;
    target.out = hub75::buffer();
    target.map = hub75::map();
    target.n = uint32_t(config.w) * config.h;
    decode::set_brightness(target, 256);
    hub75::start();

    printf("interstate75 %s, panel %ux%u\n", version, config.w, config.h);
    ota::boot();
    // Flashed over USB, or with no server to prove itself against: nothing to wait for.
    const bool can_connect = configured && config.ssid[0] && config.server[0];
    if (!ota::from_server() || !can_connect) ota::keep();
    watchdog_enable(8000, true);

    if (!configured || !config.ssid[0]) halt({"NO WIFI", "SETUP"});
    if (!config.server[0]) halt({"NO SERVER", "SET"});
    text::message(target, config.w, config.h, {"STARTING"});
    if (!client::start(config, target, version)) halt({"WIFI CHIP", "FAILED"});

    for (;;) {
        client::poll();
        tick();
    }
}
