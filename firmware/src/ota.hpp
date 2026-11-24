// Firmware updates over the network, using the RP2350's two firmware slots.
// A new image is written to the slot that is not running and started once on
// trial; it only replaces the old one after keep() is called. If it never
// gets that far, the next reset runs the old image again.
#pragma once

#include <cstddef>
#include <cstdint>

namespace ota {

// Call once at start.
void boot();

// True while this image is running on trial.
bool on_trial();
// True if the trial came from the server, so the image should prove it can
// reach the server before being kept.
bool from_server();
// Makes the running image the one that starts from now on.
void keep();

// Receiving an image: begin, write everything in order, finish, restart. Each
// returns nullptr or what went wrong; restart only returns if it failed.
const char *begin(uint32_t size);
const char *write(const uint8_t *data, size_t len);
const char *finish();
const char *restart();

} // namespace ota
