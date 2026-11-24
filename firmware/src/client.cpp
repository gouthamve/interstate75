#include "client.hpp"

#include <algorithm>
#include <cstdio>
#include <cstdlib>
#include <cstring>

#include "hardware/watchdog.h"
#include "hub75.hpp"
#include "lwip/dns.h"
#include "lwip/tcp.h"
#include "ota.hpp"
#include "pico/cyw43_arch.h"
#include "pico/stdlib.h"
#include "text.hpp"

namespace client {
namespace {

constexpr uint16_t DEFAULT_PORT = 7575;
constexpr uint32_t SILENCE_MS = 10000;     // the server sends at least one message a second
constexpr uint32_t QUIET_MS = 10000;       // keep the last picture this long before saying NO SERVER
constexpr uint32_t RETRY_MS = 2000;
constexpr uint32_t JOIN_MS = 20000;
constexpr int JOIN_TRIES = 3;              // the first attempt after power-up often fails
constexpr uint32_t NO_POWER_SAVING = 0xa11140; // keeps frames flowing

enum : uint8_t { HELLO = 0x01, ACK = 0x02, RAW = 0x10, DELTA = 0x11, PAL = 0x12, FIRMWARE = 0x22 };

// JOIN..WAIT: getting onto WiFi. IDLE: on WiFi, no connection. CONNECTED: the
// hello is sent but no frame has come back yet (or an update is arriving).
enum class Phase { JOIN, JOINING, WAIT, IDLE, RESOLVING, CONNECTING, CONNECTED, STREAMING };

const Config *config;
decode::Target *target;
const char *version;

Phase phase = Phase::JOIN;
uint32_t phase_at;      // when the phase began
uint32_t lost_at;       // when frames last stopped arriving
bool banner;            // NO SERVER is on the panel
int join_tries;
const char *last_error; // logged once per kind of failure, not per retry

tcp_pcb *conn;
ip_addr_t server_ip;
uint16_t server_port;
const char *failure;    // set while handling data: why the connection must end

uint8_t header[8];
uint8_t payload[hub75::MAX_PIXELS * 2];
uint32_t header_got, size, got;
uint8_t brightness = 255;
uint32_t restart_at; // non-zero once a new image is stored and waiting to be started

uint32_t last_rx, stats_at, frames, bytes, decode_us;

uint32_t now() { return to_ms_since_boot(get_absolute_time()); }

void show(std::initializer_list<const char *> lines) {
    decode::set_brightness(*target, 256);
    brightness = 255;
    text::message(*target, config->w, config->h, lines);
}

void enter(Phase next) {
    phase = next;
    phase_at = now();
}

// Ends the connection. From inside a receive callback the caller must then
// return ERR_ABRT.
void drop(const char *why) {
    if (conn) {
        tcp_arg(conn, nullptr);
        tcp_recv(conn, nullptr);
        tcp_err(conn, nullptr);
        tcp_abort(conn);
        conn = nullptr;
    }
    if (phase == Phase::STREAMING) lost_at = now();
    if (phase == Phase::STREAMING || why != last_error) {
        last_error = why;
        printf("server: %s\n", why);
    }
    enter(Phase::IDLE);
}

bool send(uint8_t type, const void *data, uint32_t len) {
    uint8_t head[8] = {type, 0, 0, 0, uint8_t(len), uint8_t(len >> 8), uint8_t(len >> 16), uint8_t(len >> 24)};
    if (tcp_write(conn, head, sizeof head, TCP_WRITE_FLAG_COPY) != ERR_OK) return false;
    if (len && tcp_write(conn, data, uint16_t(len), TCP_WRITE_FLAG_COPY) != ERR_OK) return false;
    return tcp_output(conn) == ERR_OK;
}

// A whole message has arrived.
void complete() {
    const uint8_t type = header[0];
    header_got = 0;
    if (type == FIRMWARE) {
        failure = ota::finish();
        if (!failure) {
            printf("update: stored, restarting\n");
            restart_at = now() + 500; // time for the server to see the connection close
        }
        return;
    }

    const uint32_t started = time_us_32();
    const uint32_t scale = header[1] + (header[1] >> 7); // 0-255 -> 0-256
    if (header[1] != brightness) {
        brightness = header[1];
        decode::set_brightness(*target, scale);
    }
    bool ok = false;
    if (type == RAW) {
        ok = decode::raw(*target, payload, size);
    } else if (type == DELTA) {
        ok = decode::delta(*target, payload, size);
    } else if (type == PAL) {
        ok = decode::palette(*target, payload, header[2] | header[3] << 8, size);
    }
    if (!ok) {
        failure = "bad frame";
        return;
    }
    decode_us += time_us_32() - started;
    if (!send(ACK, nullptr, 0)) {
        failure = "could not acknowledge";
        return;
    }

    if (phase != Phase::STREAMING) {
        printf("server: streaming\n");
        enter(Phase::STREAMING);
        frames = bytes = decode_us = 0;
        stats_at = now();
        banner = false;
        last_error = nullptr;
        // An update from the server has now shown it can reach the server.
        ota::keep();
    }
    frames++;
    bytes += size + sizeof header;
}

void feed(const uint8_t *data, uint32_t len) {
    while (len && !failure) {
        if (header_got < sizeof header) {
            const uint32_t take = std::min<uint32_t>(len, sizeof header - header_got);
            memcpy(header + header_got, data, take);
            header_got += take;
            data += take;
            len -= take;
            if (header_got < sizeof header) return;

            size = header[4] | header[5] << 8 | header[6] << 16 | uint32_t(header[7]) << 24;
            got = 0;
            switch (header[0]) {
            case RAW:
            case DELTA:
            case PAL:
                if (size > sizeof payload) failure = "frame too large";
                break;
            case FIRMWARE:
                printf("update: receiving %lu bytes\n", (unsigned long)size);
                failure = ota::begin(size);
                if (!failure) show({"UPDATING"});
                break;
            default:
                failure = "unknown message";
            }
            if (!failure && size == 0) complete();
            continue;
        }
        const uint32_t take = std::min(len, size - got);
        if (header[0] == FIRMWARE) {
            failure = ota::write(data, take);
            watchdog_update();
        } else {
            memcpy(payload + got, data, take);
        }
        got += take;
        data += take;
        len -= take;
        if (!failure && got == size) complete();
    }
}

err_t on_recv(void *, tcp_pcb *pcb, pbuf *p, err_t) {
    if (!p) {
        drop("connection closed");
        return ERR_ABRT;
    }
    last_rx = now();
    for (pbuf *q = p; q; q = q->next) feed(static_cast<const uint8_t *>(q->payload), q->len);
    tcp_recved(pcb, p->tot_len);
    pbuf_free(p);
    if (failure) {
        const char *why = failure;
        failure = nullptr;
        drop(why);
        return ERR_ABRT;
    }
    if (restart_at) {
        tcp_arg(pcb, nullptr);
        tcp_recv(pcb, nullptr);
        tcp_err(pcb, nullptr);
        conn = nullptr;
        if (tcp_close(pcb) != ERR_OK) {
            tcp_abort(pcb);
            return ERR_ABRT;
        }
    }
    return ERR_OK;
}

void on_err(void *, err_t) {
    conn = nullptr; // already freed by lwIP
    drop(phase == Phase::CONNECTING ? "cannot connect" : "connection lost");
}

err_t on_connected(void *, tcp_pcb *, err_t) {
    uint8_t mac[6];
    cyw43_wifi_get_mac(&cyw43_state, CYW43_ITF_STA, mac);
    char hello[160];
    const int len = snprintf(hello, sizeof hello,
                             "{\"id\":\"%02x%02x%02x%02x%02x%02x\",\"w\":%u,\"h\":%u,\"fw\":\"%s\"}",
                             mac[0], mac[1], mac[2], mac[3], mac[4], mac[5], config->w, config->h, version);
    header_got = 0;
    last_rx = now();
    if (!send(HELLO, hello, uint32_t(len))) {
        drop("could not send hello");
        return ERR_ABRT;
    }
    enter(Phase::CONNECTED);
    return ERR_OK;
}

void connect() {
    conn = tcp_new_ip_type(IPADDR_TYPE_V4);
    if (!conn) {
        drop("out of memory");
        return;
    }
    tcp_nagle_disable(conn);
    tcp_recv(conn, on_recv);
    tcp_err(conn, on_err);
    enter(Phase::CONNECTING);
    if (tcp_connect(conn, &server_ip, server_port, on_connected) != ERR_OK) drop("cannot connect");
}

void on_resolved(const char *, const ip_addr_t *address, void *) {
    if (phase != Phase::RESOLVING) return;
    if (!address) {
        drop("server name not found");
        return;
    }
    server_ip = *address;
    connect();
}

void resolve() {
    char host[sizeof config->server];
    strcpy(host, config->server);
    server_port = DEFAULT_PORT;
    if (char *colon = strrchr(host, ':')) {
        *colon = 0;
        server_port = uint16_t(atoi(colon + 1));
    }
    enter(Phase::RESOLVING);
    const err_t err = dns_gethostbyname(host, &server_ip, on_resolved, nullptr);
    if (err == ERR_OK) {
        connect();
    } else if (err != ERR_INPROGRESS) {
        drop("bad server address");
    }
}

void report() {
    const uint32_t span = now() - stats_at;
    if (span < 5000) return;
    if (phase == Phase::STREAMING) {
        printf("fps %lu kB/s %lu decode %lu us\n", (unsigned long)(frames * 1000 / span),
               (unsigned long)(bytes / span), (unsigned long)(frames ? decode_us / frames : 0));
    }
    frames = bytes = decode_us = 0;
    stats_at = now();
}

} // namespace

bool start(const Config &c, decode::Target &t, const char *v) {
    config = &c;
    target = &t;
    version = v;
    if (cyw43_arch_init()) return false;
    cyw43_arch_enable_sta_mode();
    cyw43_wifi_pm(&cyw43_state, NO_POWER_SAVING);
    netif_set_hostname(&cyw43_state.netif[CYW43_ITF_STA], "interstate75");
    lost_at = now();
    return true;
}

void poll() {
    cyw43_arch_poll();
    if (restart_at) {
        if (int32_t(now() - restart_at) >= 0) {
            printf("update: %s\n", ota::restart());
            restart_at = 0;
        }
        return;
    }
    report();
    const uint32_t in_phase = now() - phase_at;
    const int link = cyw43_tcpip_link_status(&cyw43_state, CYW43_ITF_STA);

    switch (phase) {
    case Phase::JOIN:
        if (join_tries == 0) show({"WIFI..."});
        banner = false;
        cyw43_arch_wifi_connect_async(config->ssid, config->password,
                                      config->password[0] ? CYW43_AUTH_WPA2_AES_PSK : CYW43_AUTH_OPEN);
        enter(Phase::JOINING);
        break;
    case Phase::JOINING:
        if (link == CYW43_LINK_UP) {
            printf("wifi: %s\n", ip4addr_ntoa(netif_ip4_addr(&cyw43_state.netif[CYW43_ITF_STA])));
            lost_at = now();
            join_tries = 0;
            enter(Phase::IDLE);
            phase_at -= RETRY_MS; // connect straight away
        } else if (link < 0 || in_phase > JOIN_MS) {
            printf("wifi: failed, status %d\n", link);
            if (++join_tries >= JOIN_TRIES) show({"WIFI", "FAILED"});
            enter(Phase::WAIT);
        }
        break;
    case Phase::WAIT:
        if (in_phase > (join_tries < JOIN_TRIES ? 1000u : 5000u)) enter(Phase::JOIN);
        break;
    case Phase::IDLE:
        if (link != CYW43_LINK_UP) {
            // A single bad reading must not tear down a working link.
            if (in_phase > 3000) enter(Phase::JOIN);
            break;
        }
        if (!banner && now() - lost_at >= QUIET_MS) {
            banner = true;
            char ip[20], top[12], bottom[12];
            strcpy(ip, ip4addr_ntoa(netif_ip4_addr(&cyw43_state.netif[CYW43_ITF_STA])));
            char *second = strchr(ip, '.');
            second = second ? strchr(second + 1, '.') : nullptr;
            if (second) {
                snprintf(top, sizeof top, "%.*s", int(second - ip + 1), ip);
                snprintf(bottom, sizeof bottom, "%s", second + 1);
                show({"NO SERVER", top, bottom});
            } else {
                show({"NO SERVER"});
            }
        }
        if (in_phase >= RETRY_MS) resolve();
        break;
    case Phase::RESOLVING:
    case Phase::CONNECTING:
        if (in_phase > SILENCE_MS) drop("cannot connect");
        break;
    case Phase::CONNECTED:
    case Phase::STREAMING:
        if (now() - last_rx > SILENCE_MS) drop("server went quiet");
        break;
    }
}

} // namespace client
