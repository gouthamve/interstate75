#include "config.hpp"

#include <cstring>

#include "hardware/flash.h"
#include "pico/flash.h"
#include "pico/stdlib.h"

namespace {

constexpr uint32_t OFFSET = PICO_FLASH_SIZE_BYTES - FLASH_SECTOR_SIZE;
constexpr uint32_t MAGIC = 0x43353749; // "I75C"

struct Stored {
    uint32_t magic;
    Config config;
    uint32_t check;
};

uint32_t checksum(const uint8_t *data, size_t len) {
    uint32_t crc = 0xffffffff;
    for (size_t i = 0; i < len; i++) {
        crc ^= data[i];
        for (int k = 0; k < 8; k++) crc = crc >> 1 ^ (0xedb88320 & -(crc & 1));
    }
    return ~crc;
}

uint8_t sector[FLASH_SECTOR_SIZE];

void write_sector(void *) {
    flash_range_erase(OFFSET, FLASH_SECTOR_SIZE);
    flash_range_program(OFFSET, sector, FLASH_SECTOR_SIZE);
}

} // namespace

bool Config::load() {
    // Read at the flash's own address: the usual window onto flash starts at
    // whichever firmware slot is running.
    Stored stored;
    memcpy(&stored, reinterpret_cast<const void *>(XIP_NOCACHE_NOALLOC_NOTRANSLATE_BASE + OFFSET), sizeof stored);
    const bool valid = stored.magic == MAGIC &&
        stored.check == checksum(reinterpret_cast<const uint8_t *>(&stored.config), sizeof stored.config);
    if (valid) {
        *this = stored.config;
        ssid[sizeof ssid - 1] = password[sizeof password - 1] = server[sizeof server - 1] = 0;
    }
    if (!server[0]) strcpy(server, DEFAULT_SERVER);
    return valid;
}

bool Config::save() const {
    Stored stored = {};
    stored.magic = MAGIC;
    memcpy(&stored.config, this, sizeof stored.config);
    stored.check = checksum(reinterpret_cast<const uint8_t *>(&stored.config), sizeof stored.config);
    memset(sector, 0xff, sizeof sector);
    memcpy(sector, &stored, sizeof stored);
    return flash_safe_execute(write_sector, nullptr, 1000) == PICO_OK;
}
