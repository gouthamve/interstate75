// Per-board settings, kept in the last sector of flash where neither a
// firmware flash nor an update touches them.
#pragma once

#include <cstdint>

// Used when a board has no server of its own saved.
constexpr char DEFAULT_SERVER[] = "i75.localdomain";

struct Config {
    uint16_t w = 64, h = 64;  // picture size
    char ssid[33] = "";
    char password[65] = "";
    char server[64] = "";     // address or name, optionally ":port"

    // False, leaving the defaults, if nothing valid is stored. Either way an
    // empty server becomes DEFAULT_SERVER.
    bool load();
    bool save() const;
};
