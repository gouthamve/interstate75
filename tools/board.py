#!/usr/bin/env python3
"""Talks to a board running the firmware over its USB serial port.

  board.py config [--panel 128x128] [--server 192.168.1.10] [--wifi]
  board.py show
  board.py monitor          print what the board logs (Ctrl-C to stop)
  board.py bootsel          restart into the USB bootloader, for flashing

--wifi sends the network name and password from secrets.py, or from
the WIFI_SSID and WIFI_PASSWORD environment variables.
"""
import argparse
import glob
import os
import re
import sys
import time

import serial


def find_port():
    ports = sorted(glob.glob("/dev/cu.usbmodem*") + glob.glob("/dev/ttyACM*"))
    if not ports:
        sys.exit("no board found on USB")
    return ports[0]


def wifi_credentials():
    ssid, password = os.environ.get("WIFI_SSID"), os.environ.get("WIFI_PASSWORD")
    if ssid is None:
        path = os.path.join(os.path.dirname(__file__), "..", "secrets.py")
        try:
            text = open(path).read()
        except OSError:
            sys.exit("no WIFI_SSID in the environment and no secrets.py")
        values = dict(re.findall(r'^(WIFI_\w+)\s*=\s*["\'](.*)["\']\s*$', text, re.M))
        ssid, password = values.get("WIFI_SSID"), values.get("WIFI_PASSWORD", "")
    if not ssid:
        sys.exit("no WiFi network name")
    return ssid, password or ""


def command(port, line, quiet=False):
    """Sends one line and returns the reply, which ends with ok or error."""
    port.reset_input_buffer()
    port.write(line.encode() + b"\n")
    reply = []
    deadline = time.time() + 3
    while time.time() < deadline:
        text = port.readline().decode(errors="replace").strip()
        if not text:
            continue
        reply.append(text)
        if text.startswith("ok") or text.startswith("error"):
            break
    else:
        sys.exit("no answer to: " + line.split("=")[0])
    if reply[-1].startswith("error"):
        sys.exit(reply[-1])
    if not quiet:
        print("\n".join(reply[:-1] or reply))
    return reply


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("action", choices=["config", "show", "monitor", "bootsel"])
    parser.add_argument("--port")
    parser.add_argument("--panel")
    parser.add_argument("--server")
    parser.add_argument("--wifi", action="store_true")
    args = parser.parse_args()
    name = args.port or find_port()

    if args.action == "bootsel":
        # Opening the port at 1200 baud is the request.
        serial.Serial(name, 1200).close()
        return

    with serial.Serial(name, 115200, timeout=0.5) as port:
        if args.action == "monitor":
            try:
                while True:
                    line = port.readline().decode(errors="replace").rstrip()
                    if line:
                        print(line, flush=True)
            except KeyboardInterrupt:
                return
        if args.action == "show":
            command(port, "show")
            return
        settings = {}
        if args.wifi:
            settings["ssid"], settings["password"] = wifi_credentials()
        if args.panel:
            settings["panel"] = args.panel
        if args.server:
            settings["server"] = args.server
        if not settings:
            sys.exit("nothing to set: give --panel, --server or --wifi")
        for key, value in settings.items():
            command(port, key + "=" + value, quiet=True)
        command(port, "show")
        command(port, "save", quiet=True)
        print("saved; the board is restarting")


main()
