// Joins WiFi, keeps a connection to the display server and shows the frames
// it sends.
#pragma once

#include "config.hpp"
#include "decode.hpp"

namespace client {

// False if the WiFi chip does not start.
bool start(const Config &config, decode::Target &target, const char *version);

// Call continuously from the main loop.
void poll();

} // namespace client
