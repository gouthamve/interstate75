#include "ota.hpp"

#include <cstdio>
#include <cstring>

#include "boot/picobin.h"
#include "boot/picoboot_constants.h"
#include "hardware/flash.h"
#include "hardware/structs/watchdog.h"
#include "pico/bootrom.h"
#include "pico/flash.h"
#include "pico/stdlib.h"

namespace ota {
namespace {

// Left in a watchdog scratch register across the restart into a new image,
// to tell an update from the server apart from one flashed over USB.
constexpr uint32_t SERVER_UPDATE = 0x49373555;

alignas(4) uint8_t workarea[4096];
alignas(4) uint8_t sector[FLASH_SECTOR_SIZE];

bool trial, server_update;
int8_t slot = -1; // the partition this image runs from, or negative

uint32_t target_start, target_size; // flash offsets of the slot being written
uint32_t image_size, written, buffered;

// Start and size of a partition, as flash offsets.
bool partition(int index, uint32_t &start, uint32_t &size) {
    if (rom_load_partition_table(workarea, sizeof workarea, false) < 0) return false;
    uint32_t info[3];
    const uint32_t flags = PT_INFO_PARTITION_LOCATION_AND_FLAGS | PT_INFO_SINGLE_PARTITION;
    if (rom_get_partition_table_info(info, 3, flags | uint32_t(index) << 24) != 3) return false;
    const uint32_t first = (info[1] & PICOBIN_PARTITION_LOCATION_FIRST_SECTOR_BITS) >> PICOBIN_PARTITION_LOCATION_FIRST_SECTOR_LSB;
    const uint32_t last = (info[1] & PICOBIN_PARTITION_LOCATION_LAST_SECTOR_BITS) >> PICOBIN_PARTITION_LOCATION_LAST_SECTOR_LSB;
    start = first * FLASH_SECTOR_SIZE;
    size = (last + 1 - first) * FLASH_SECTOR_SIZE;
    return last >= first && start + size <= PICO_FLASH_SIZE_BYTES;
}

struct Op {
    uint32_t offset;
    bool program;
};

void flash_op(void *param) {
    const Op *op = static_cast<const Op *>(param);
    flash_range_erase(op->offset, FLASH_SECTOR_SIZE);
    if (op->program) flash_range_program(op->offset, sector, FLASH_SECTOR_SIZE);
}

bool flush() {
    memset(sector + buffered, 0xff, sizeof sector - buffered);
    Op op = {target_start + written - buffered, true};
    buffered = 0;
    return flash_safe_execute(flash_op, &op, 1000) == PICO_OK;
}

} // namespace

void boot() {
    boot_info_t info = {};
    if (rom_get_boot_info(&info)) slot = info.partition;
    trial = rom_get_last_boot_type() == BOOT_TYPE_FLASH_UPDATE;
    server_update = trial && watchdog_hw->scratch[0] == SERVER_UPDATE;
    watchdog_hw->scratch[0] = 0;
    printf("boot: slot %d%s\n", slot, trial ? (server_update ? ", on trial from the server" : ", on trial") : "");
}

bool on_trial() { return trial; }
bool from_server() { return server_update; }

void keep() {
    if (!trial) return;
    trial = false;
    const int rc = rom_explicit_buy(workarea, sizeof workarea);
    printf("update: kept this image (%d)\n", rc);
    // Both slots now hold a good image and the boot ROM would pick between
    // them by version, which these images do not carry. Retire the old one.
    uint32_t start, size;
    if ((slot == 0 || slot == 1) && partition(slot ^ 1, start, size)) {
        Op op = {start, false};
        flash_safe_execute(flash_op, &op, 1000);
    }
}

const char *begin(uint32_t size) {
    if (trial) return "still on trial";
    if (slot != 0 && slot != 1) return "no firmware slots: flash the partition table";
    if (!partition(slot ^ 1, target_start, target_size)) return "no second firmware slot";
    if (size == 0 || size > target_size) return "image does not fit";
    image_size = size;
    written = buffered = 0;
    return nullptr;
}

const char *write(const uint8_t *data, size_t len) {
    while (len) {
        const size_t take = len < sizeof sector - buffered ? len : sizeof sector - buffered;
        memcpy(sector + buffered, data, take);
        buffered += take;
        written += take;
        data += take;
        len -= take;
        if (written > image_size) return "more data than announced";
        if (buffered == sizeof sector && !flush()) return "flash write failed";
    }
    return nullptr;
}

const char *finish() {
    if (written != image_size) return "image incomplete";
    if (buffered && !flush()) return "flash write failed";
    return nullptr;
}

const char *restart() {
    // The image carries a hash that the boot ROM checks before running it.
    watchdog_hw->scratch[0] = SERVER_UPDATE;
    rom_reboot(REBOOT2_FLAG_REBOOT_TYPE_FLASH_UPDATE | REBOOT2_FLAG_NO_RETURN_ON_SUCCESS, 100, XIP_BASE + target_start, 0);
    watchdog_hw->scratch[0] = 0;
    return "restart refused";
}

} // namespace ota
