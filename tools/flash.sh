#!/usr/bin/env bash
# Installs the firmware on a board over USB: puts the board into its USB
# bootloader, writes the partition table (two firmware slots, so later
# updates can arrive over WiFi) and then the firmware. Settings already on
# the board are kept.
#
# If the board does not show up as a drive, hold BOOT, tap RESET, release
# BOOT, then run this again.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BUILD="$ROOT/firmware/build"
VOL="/Volumes/RP2350"
for f in partitions.uf2 i75.uf2; do
    [ -f "$BUILD/$f" ] || { echo "missing $BUILD/$f: run 'make firmware' first" >&2; exit 1; }
done

wait_for_drive() {
    for _ in $(seq 1 40); do
        [ -d "$VOL" ] && return 0
        sleep 0.5
    done
    return 1
}

# Copies a UF2 and waits for the board to take it and restart.
load() {
    echo "Writing $(basename "$1")..."
    # The board restarts as soon as the last block lands, which can make cp
    # report an error after a successful write.
    cp -X "$1" "$VOL/" 2>/dev/null || true
    for _ in $(seq 1 40); do
        [ -d "$VOL" ] || return 0
        sleep 0.5
    done
    echo "The drive is still there; the copy may not have completed." >&2
    exit 1
}

if [ ! -d "$VOL" ]; then
    PORT="$(ls /dev/cu.usbmodem* 2>/dev/null | head -1 || true)"
    if [ -n "$PORT" ]; then
        echo "Asking the board on $PORT to enter its bootloader..."
        # Our firmware takes a 1200 baud connection as the request; MicroPython needs mpremote.
        stty -f "$PORT" 1200 2>/dev/null || true
        sleep 2
        if [ ! -d "$VOL" ] && [ -x "$ROOT/.venv/bin/mpremote" ] && [ -e "$PORT" ]; then
            "$ROOT/.venv/bin/mpremote" connect "$PORT" bootloader >/dev/null 2>&1 || true
        fi
    fi
fi
wait_for_drive || { echo "The RP2350 drive did not appear. Hold BOOT, tap RESET, release BOOT, then rerun." >&2; exit 1; }

load "$BUILD/partitions.uf2"
# With a new partition table and no firmware in it yet, the board comes
# straight back as a drive.
wait_for_drive || { echo "The board did not come back after the partition table." >&2; exit 1; }
load "$BUILD/i75.uf2"
echo "Flashed; the board has restarted."
