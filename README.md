# interstate75

LED matrix panels driven by Pimoroni Interstate 75 W (RP2350) boards, with everything they show drawn by one server. Each board runs a small firmware that connects to the server over WiFi and displays the frames it is sent. Screens, settings, GIFs and photos live on the server, so adding a screen or a panel never means reflashing a board.

```
server (Go, always on)                         board (C++ firmware)
  draws each panel's picture 20 times a second    joins WiFi, connects to the server,
  control page + live preview on :8075     --->   says its id and panel size,
  boards connect to :7575                         shows each frame and acknowledges it
```

## Server

```sh
make server     # or: make build && ./i75d -data /var/lib/i75 -firmware i75.bin
```

Open `http://<server>:8075/`. The page lists every panel, shows a live preview of the selected one, and sets its display, colour, brightness and speed. `+` adds a preview panel of any size that exists only in the browser, for working on screens without hardware.

Settings and uploads are kept in the `-data` directory (`data/` by default). Other flags: `-http`, `-panels`, `-fps` (default 20, at most 60), `-firmware` and `-update=false` (see below). There is no authentication: anyone on the network can change the displays.

## Boards

The firmware is in `firmware/`: C++ on the Pico SDK, built in Docker so nothing but Docker is needed on the host. Once per board, over USB:

```sh
make setup                                              # venv with the tools for talking to the board
cp secrets.py.example secrets.py                        # then fill in WiFi name and password
make firmware                                           # build firmware/build/i75.uf2 and i75.bin
make flash                                              # write it to the board
make config SIZE=128x128 SERVER=192.168.1.10 WIFI=1     # its panel, the server, and the WiFi details
```

`make flash` puts the board into its USB bootloader by itself, whether it runs this firmware or MicroPython; if the board does not respond, hold BOOT, tap RESET and run it again. It writes a partition table with two firmware slots, then the firmware. `SIZE` is the picture size: up to 64 rows for a single panel, and multiples of 64 rows for 64-row panels chained side by side (a 128x128 is two 128x64 panels, the second showing the lower half), up to 32,768 pixels. `SERVER` is the server's address or name, with `:port` if not 7575; give it a fixed address in your router. Settings are stored on the board and survive flashing and updates; `make config` with only the values to change updates those, and `make show` prints them.

The board then appears on the control page, named after the end of its MAC address; rename it there.

After that, boards update themselves. The server watches the firmware file it was started with (`make server` uses `firmware/build/i75.bin`); when the file changes, boards running anything else are sent it, which takes about 15 seconds a board. So `make firmware` is all it takes to update every board. A new image is written to the slot that is not running and started on trial: it becomes permanent only once it has reached the server again, and a board that cannot do that within 30 seconds restarts into the firmware it had. Run the server with `-update=false` to leave boards alone.

A board that loses the server keeps its last picture for 10 seconds, then shows `NO SERVER` and its own IP address, and retries every 2 seconds. `make monitor` shows its log: WiFi, errors, and frames per second received.

## Performance

What each screen costs to send to a 128x128 panel at 20 frames a second (`go test ./server/apps -run WireCost -v`):

| Screen | Bytes per frame | Mbit/s |
|---|---|---|
| Benchmark (noise, worst case) | 32,776 | 5.24 |
| Fireplace | 16,024 | 2.56 |
| Rain | 10,768 | 1.72 |
| GIF (`media/campfire-128.gif`) | 778 | 0.12 |
| Clock, photos, solid colour | 89 | 0.01 |

Measured on an Interstate 75 W (RP2350) over WiFi, as frames the board confirmed showing, with the server drawing its maximum of 60 a second (`-fps 60`):

| Screen | 64x64 | 128x128 | 128x128, earlier MicroPython client |
|---|---|---|---|
| Benchmark (noise) | 60 | about 55 | 14 |
| Fireplace | 30 (all it draws) | 60 | 27 |
| Rain | 58 | 60 | 40 |

Every screen is limited by the server's 60 frames a second except noise at 128x128, which is limited by the radio: the link carries about 15 Mbit/s, against 3.6 with the MicroPython client this project started with. Over five minutes at that rate it stayed between 50 and 59 apart from one dip of under a minute, which it recovered from by itself; ordinary screens at 20 a second use a fraction of the link. Decoding a 128x128 frame takes the board 3 ms. To measure again, select a screen and read the fps on the control page, in the server log or in `make monitor`.

The firmware also shows more of each colour than the stock driver: frames are gamma corrected to 14 bits and dithered down to the panel's 10, so dark shades keep their steps instead of banding, and brightness is applied on the board at that precision.

The server never queues frames for a slow board. At most two are in flight; anything drawn while it waits is skipped, so a weak link lowers the frame rate instead of adding delay.

## Adding a screen

Add a type in `server/apps/` with `Configure(Settings)` and `Step(dt, frame)`, which draws the whole `canvas.Frame` (one `0x00RRGGBB` word per pixel, plus `Fill`, `Rect`, `Text` and `canvas.Cover` for images). Add one line to `All` in `server/apps/apps.go`; the control page builds its buttons from that list. `server/apps/clock.go` is a short example.

## API

All under `http://<server>:8075`. `{id}` is a panel id from the list.

| Request | Effect |
|---|---|
| `GET /api/devices` | Every panel: settings, size, whether a board is connected, fps |
| `POST /api/devices` | Add a preview panel: `{"name": "Desk", "width": 128, "height": 128}` |
| `DELETE /api/devices/{id}` | Forget a panel and its uploads |
| `GET /api/devices/{id}/state` | One panel |
| `POST /api/devices/{id}/state` | Change any of `effect`, `speed` (0.1-3), `brightness` (0-100), `color` (`#rrggbb`), `name` |
| `POST /api/devices/{id}/gif` | Body is a GIF or image file; the panel switches to it |
| `GET`, `POST /api/devices/{id}/pics` | List slideshow pictures; add one (body is an image file) |
| `GET`, `DELETE /api/devices/{id}/pics/{name}` | Fetch or remove one picture |
| `DELETE /api/devices/{id}/pics` | Remove all pictures |
| `GET /api/apps` | The screens, as `name` and `label` |
| `GET /api/devices/{id}/preview` | WebSocket of frames: width, height (u16 each), then R, G, B per pixel |

The server reads GIF, PNG, JPEG, WebP and BMP. The control page converts anything else the browser can open (HEIC on Apple devices) before uploading. To send a folder of pictures from a shell:

```sh
for f in ~/Pictures/matrix/*; do curl --data-binary "@$f" http://<server>:8075/api/devices/<id>/pics; done
```

## Layout

| Path | Purpose |
|---|---|
| `firmware/` | What runs on a board: panel scan-out, WiFi, the connection, frame decoding, updates |
| `tools/` | Flashing a board and changing its settings over USB |
| `third_party/pico-sdk` | The Pico SDK, as a git submodule |
| `server/proto/` | The wire format, documented at the top of `proto.go` |
| `server/device/` | Panels: settings, render loops, board connections, firmware updates |
| `server/apps/` | The screens, plus GIF and photo storage |
| `server/canvas/` | What screens draw on |
| `server/web/` | Control page and API |
| `hardware/` | Printable stands and panel connectors |

`make test` runs the server's tests. `make firmware-test` checks the firmware's decoders, on this computer, against the same bytes the server's encoder tests use.
