"""Thin client: joins WiFi, connects to the display server and shows the
frames it sends. Everything about what is shown lives on the server.

Board-local files, never sent by the server:
  secrets.py  WIFI_SSID, WIFI_PASSWORD
  config.py   PANEL = "128x128", SERVER = "192.168.1.10" (or "host:port")
"""
import binascii
import gc
import json
import machine
import network
import os
import socket
import struct
import time
from array import array

import decode
import display
from log import log

PORT = 7575
TIMEOUT_S = 10  # the server sends at least one message a second
QUIET_MS = 10000  # keep the last picture this long before saying NO SERVER
HEADER = "<BBHI"
HELLO, ACK, RAW, DELTA, PAL, FILE, REBOOT = 0x01, 0x02, 0x10, 0x11, 0x12, 0x20, 0x21
LOCAL_FILES = ("secrets.py", "config.py")

try:
    from secrets import WIFI_SSID, WIFI_PASSWORD
except ImportError:
    WIFI_SSID = WIFI_PASSWORD = None
try:
    from config import SERVER
except ImportError:
    SERVER = None
try:
    from version import VERSION
except ImportError:
    VERSION = ""

N = display.N
buf = bytearray(N * 2)
head = bytearray(8)
pal = array("I", bytes(256 * 4))
args = array("i", [256, N])
streaming = False  # True once the server has sent a frame on this connection


def read_exact(sock, view, n):
    got = 0
    while got < n:
        r = sock.readinto(view[got:n])
        if not r:
            raise OSError("connection closed")
        got += r


def receive_file(sock, name_len, size):
    """Store a file pushed by the server (a new version of this client)."""
    view = memoryview(buf)
    read_exact(sock, view, name_len)
    name = bytes(view[:name_len]).decode()
    if "/" in name or not name.endswith(".py") or name in LOCAL_FILES:
        raise ValueError("refused file " + name)
    remaining = size - name_len
    with open(name + ".new", "wb") as f:
        while remaining:
            n = min(4096, len(buf), remaining)
            read_exact(sock, view, n)
            f.write(view[:n])
            remaining -= n
    try:
        os.rename(name + ".new", name)
    except OSError:
        os.remove(name)
        os.rename(name + ".new", name)
    print("updated", name)


def stream(sock):
    global streaming
    view = memoryview(buf)
    head_view = memoryview(head)
    ack = struct.pack(HEADER, ACK, 0, 0, 0)
    frames = 0
    received = 0
    mark = time.ticks_ms()
    while True:
        read_exact(sock, head_view, 8)
        kind, a, b, size = struct.unpack(HEADER, head)
        if kind == FILE:
            receive_file(sock, a, size)
            continue
        if kind == REBOOT:
            sock.close()
            machine.reset()
        if size > len(buf):
            raise ValueError("frame too large")
        read_exact(sock, view, size)
        scale = a + (a >> 7)  # 0-255 -> 0-256
        if kind == RAW:
            if size != N * 2:
                raise ValueError("bad raw frame")
            decode.raw(display.fb, buf, scale, N)
        elif kind == DELTA:
            args[0] = scale
            if size & 1 or decode.delta(display.fb, buf, size // 2, args):
                raise ValueError("bad delta frame")
        elif kind == PAL:
            if b > 256 or size != b * 2 + N:
                raise ValueError("bad palette frame")
            decode.palette(pal, buf, b, scale)
            decode.indexed(display.fb, view[b * 2:], pal, N)
        else:
            raise ValueError("unknown message")
        if size:  # an empty delta is a keepalive
            display.show()
        sock.sendall(ack)
        streaming = True

        frames += 1
        received += size + 8
        now = time.ticks_ms()
        span = time.ticks_diff(now, mark)
        if span >= 5000:
            print("fps", frames * 1000 // span, "kB/s", received // span, "free", gc.mem_free())
            frames = received = 0
            mark = now
            gc.collect()


def session(wlan):
    host, _, port = SERVER.partition(":")
    addr = socket.getaddrinfo(host, int(port or PORT))[0][-1]
    sock = socket.socket()
    try:
        sock.settimeout(TIMEOUT_S)
        sock.connect(addr)
        try:
            sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        except (AttributeError, OSError):
            pass
        hello = json.dumps({
            "id": binascii.hexlify(wlan.config("mac")).decode(),
            "w": display.W,
            "h": display.H,
            "fw": VERSION,
        }).encode()
        sock.sendall(struct.pack(HEADER, HELLO, 0, 0, len(hello)) + hello)
        stream(sock)
    finally:
        sock.close()


def join(wlan):
    if wlan.isconnected():
        return True
    time.sleep(3)  # a single bad reading must not tear down a working link
    if wlan.isconnected():
        return True
    display.message(["WIFI..."])
    wlan.disconnect()
    wlan.connect(WIFI_SSID, WIFI_PASSWORD)
    for _ in range(40):
        if wlan.isconnected():
            print("wifi:", wlan.ifconfig()[0])
            return True
        time.sleep_ms(500)
    return False


def main():
    global streaming
    print("panel", display.PANEL, "framebuffer direct:", display.direct, "version", VERSION or "none")
    if not WIFI_SSID or WIFI_SSID == "your-network":
        print("wifi: no credentials in secrets.py")
        display.message(["NO WIFI", "SETUP"])
        return
    if not SERVER:
        print("config.py: no SERVER")
        display.message(["NO SERVER", "SET"])
        return
    network.hostname("interstate75")
    wlan = network.WLAN(network.STA_IF)
    wlan.active(True)
    wlan.config(pm=0xA11140)  # no power saving: keeps frames flowing
    display.message(["STARTING"])

    last_error = None  # written to flash once per kind of failure, not per retry
    lost_at = time.ticks_ms()
    while True:
        if not join(wlan):
            if last_error != "wifi":
                last_error = "wifi"
                log("wifi: failed, status", wlan.status())
            display.message(["WIFI", "FAILED"])
            time.sleep(5)
            continue
        streaming = False
        error = "connection closed"
        try:
            session(wlan)
        except Exception as e:
            error = repr(e)
        if streaming:
            lost_at = time.ticks_ms()
        if streaming or error != last_error:
            last_error = error
            log("server:", error)
        if time.ticks_diff(time.ticks_ms(), lost_at) >= QUIET_MS:
            a, b, c, d = wlan.ifconfig()[0].split(".")
            display.message(["NO SERVER", a + "." + b + ".", c + "." + d])
        gc.collect()
        time.sleep(2)


main()
