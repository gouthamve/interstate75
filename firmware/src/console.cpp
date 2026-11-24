#include "console.hpp"

#include <cstdio>
#include <cstdlib>
#include <cstring>

#include "hardware/watchdog.h"
#include "hub75.hpp"
#include "pico/bootrom.h"
#include "pico/stdlib.h"

namespace console {
namespace {

char line[160];
size_t length;

void copy(char *dst, size_t size, const char *value, const char *name) {
    if (strlen(value) >= size) {
        printf("error: %s is too long\n", name);
        return;
    }
    strcpy(dst, value);
    printf("ok\n");
}

void run(Config &config, const char *version) {
    if (char *value = strchr(line, '=')) {
        *value++ = 0;
        if (!strcmp(line, "ssid")) {
            copy(config.ssid, sizeof config.ssid, value, "ssid");
        } else if (!strcmp(line, "password")) {
            copy(config.password, sizeof config.password, value, "password");
        } else if (!strcmp(line, "server")) {
            copy(config.server, sizeof config.server, value, "server");
        } else if (!strcmp(line, "panel")) {
            char *end;
            const unsigned long w = strtoul(value, &end, 10);
            const unsigned long h = (*end == 'x' || *end == 'X') ? strtoul(end + 1, &end, 10) : 0;
            if (*end || !hub75::supports(w, h)) {
                printf("error: unsupported panel %s\n", value);
            } else {
                config.w = uint16_t(w);
                config.h = uint16_t(h);
                printf("ok\n");
            }
        } else {
            printf("error: unknown setting %s\n", line);
        }
    } else if (!strcmp(line, "show")) {
        printf("version=%s\npanel=%ux%u\nssid=%s\npassword=%s\nserver=%s\nok\n", version, config.w, config.h,
               config.ssid, config.password[0] ? "(set)" : "", config.server);
    } else if (!strcmp(line, "save")) {
        if (config.save()) {
            printf("ok, restarting\n");
            stdio_flush();
            sleep_ms(100);
            watchdog_reboot(0, 0, 10);
            for (;;) tight_loop_contents();
        }
        printf("error: could not write settings\n");
    } else if (!strcmp(line, "restart")) {
        watchdog_reboot(0, 0, 10);
        for (;;) tight_loop_contents();
    } else if (!strcmp(line, "bootsel")) {
        rom_reset_usb_boot(0, 0);
    } else if (line[0]) {
        printf("error: unknown command; settings are ssid= password= server= panel=, then save\n");
    }
}

} // namespace

void poll(Config &config, const char *version) {
    for (;;) {
        const int c = getchar_timeout_us(0);
        if (c < 0) return;
        if (c == '\n' || c == '\r') {
            line[length] = 0;
            length = 0;
            run(config, version);
        } else if (length < sizeof line - 1) {
            line[length++] = char(c);
        }
    }
}

} // namespace console
