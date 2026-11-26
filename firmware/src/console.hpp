// Settings over the USB serial port, one command per line:
//
//   ssid=...  password=...  server=...  panel=128x128
//             (an empty server= goes back to DEFAULT_SERVER after save)
//   save      store the settings and restart
//   show      print the settings
//   restart, bootsel
#pragma once

#include "config.hpp"

namespace console {

// Handles whatever has arrived. Changes stay in config until "save".
void poll(Config &config, const char *version);

} // namespace console
