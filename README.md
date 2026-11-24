# interstate75

LED matrix panels driven by Pimoroni Interstate 75 W (RP2350) boards, with everything they show drawn by one server. Each board runs a small MicroPython client that connects to the server over WiFi and displays the frames it is sent. Screens, settings, GIFs and photos live on the server, so adding a screen or a panel never means reflashing a board.

```
server (Go, always on)                         board (MicroPython)
  draws each panel's picture 20 times a second    joins WiFi, connects to the server,
  control page + live preview on :8075     --->   says its id and panel size,
  boards connect to :7575                         shows each frame and acknowledges it
```

## Server

```sh
make server     # or: make build && ./i75d -data /var/lib/i75
```

Open `http://<server>:8075/`. The page lists every panel, shows a live preview of the selected one, and sets its display, colour, brightness and speed. `+` adds a preview panel of any size that exists only in the browser, for working on screens without hardware.

Settings and uploads are kept in the `-data` directory (`data/` by default). Other flags: `-http`, `-panels`, `-fps` (default 20), `-update=false` (see below). There is no authentication: anyone on the network can change the displays.

## Boards

Once per board, over USB (close Thonny or anything else using the serial port):

```sh
make setup                                     # venv + mpremote
cp secrets.py.example client/secrets.py        # then fill in WiFi name and password
make flash                                     # copy the client to the board
make config SIZE=128x128 SERVER=192.168.1.10   # its panel, and where the server is
```

`SIZE` is one of the firmware's `DISPLAY_INTERSTATE75_*` sizes: 32x32, 64x32, 64x64, 96x32, 96x48, 128x32, 128x64, 128x128, 192x64, 256x64. `SERVER` is the server's address, with `:port` if not 7575; give it a fixed address in your router. With more than one board plugged in, pick one with `MPREMOTE=".venv/bin/mpremote connect /dev/cu.usbmodemXXXX"`.

The board then appears on the control page, named after the end of its MAC address; rename it there.

After that, boards update themselves: when one connects running client code different from the code built into the server, the server sends it the new files and restarts it. A change to `client/` reaches every board by restarting the server. A client that cannot connect at all cannot be fixed this way and needs `make flash` again. Run the server with `-update=false` to leave boards alone.

A board that loses the server keeps its last picture for 10 seconds, then shows `NO SERVER` and its own IP address, and retries every 2 seconds. Problems are appended to `error.log` on the board (`.venv/bin/mpremote cat error.log`). `make repl` shows its log, including frames per second and kB/s received.

## Performance

What each screen costs to send to a 128x128 panel at 20 frames a second (`go test ./server/apps -run WireCost -v`):

| Screen | Bytes per frame | Mbit/s |
|---|---|---|
| Benchmark (noise, worst case) | 32,776 | 5.24 |
| Fireplace | 16,024 | 2.56 |
| Rain | 10,768 | 1.72 |
| GIF (`media/campfire-128.gif`) | 778 | 0.12 |
| Clock, photos, solid colour | 89 | 0.01 |

Measured on an Interstate 75 W (RP2350) over WiFi, as frames the board confirmed showing. "Ceiling" is with the server drawing 60 a second (`-fps 60`):

| Screen | 64x64 ceiling | 128x128 ceiling | 128x128 at the default 20 |
|---|---|---|---|
| Benchmark (noise) | 43 | 14 | 14 |
| Fireplace | 30 (all it draws) | 27 | 20 |
| Rain | 59 | 40 | 20 |

The link carried about 3.6 Mbit/s, which is the limit: a 128x128 screen holds 20 frames a second as long as it needs less than about 22 KB a frame. Only full-screen content with more than 256 colours changing everywhere (noise, video) falls short, at about 14. To measure again, select a screen and read the fps on the control page or in the server log.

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
| `client/` | What runs on a board: WiFi, the connection, frame decoding |
| `server/proto/` | The wire format, documented at the top of `proto.go` |
| `server/device/` | Panels: settings, render loops, board connections, client updates |
| `server/apps/` | The screens, plus GIF and photo storage |
| `server/canvas/` | What screens draw on |
| `server/web/` | Control page and API |
| `hardware/` | Printable stands and panel connectors |

`make test` runs the server's tests. `make client-test` checks a connected board's decoders against the same bytes.
