# interstate75

> [!WARNING]
> **This project was vibecoded.** Nearly all of the code, firmware, docs and 3D models here were written by an AI coding assistant (Claude), with a human steering, testing on real hardware and occasionally reading the diffs. It runs the panels in my home, and that is the extent of its quality guarantee.
>
> Expect rough edges, odd design choices and bugs nobody has found yet. There is **no authentication** on the server, so keep it on a trusted network. Read the code before you trust it with anything you care about, don't use it as an example of how things should be done, and don't expect support. Issues and PRs are welcome but may sit for a while.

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

Open `http://<server>:8075/`. The page lists every panel, shows a live preview of the selected one with what it is showing and why (with **Next screen** to move a rotation on), and sets its display, colour, brightness and speed. `+` adds a preview panel of any size that exists only in the browser, for working on screens without hardware.

What there is to show is set in a config file, described next. Settings and uploads are kept in the `-data` directory (`data/` by default). Other flags: `-config`, `-http`, `-panels`, `-fps` (default 20, at most 60), `-firmware` and `-update=false` (see below). There is no authentication: anyone on the network can change the displays.

## What the panels show

`config.yaml` in the data directory (or the file given with `-config`) defines screens, rotations and each panel's schedule. The server writes a starter file on first run and reads the file again within two seconds of any change. If a change has a mistake in it, the control page and the log say what is wrong and the panels carry on with the last version that worked.

```yaml
homeassistant: {url: "http://homeassistant.local:8123", token_file: ha.token}

screens:
  clock:   {app: clock, color: "#ff7a18"}
  fire:    {app: fire, speed: 0.8}
  family:  {app: pics, hold: 10s}
  playing: {app: nowplaying, entity: media_player.living_room}
  trams:   {app: departures, entity: sensor.my_stop_departures}
  m10:     {app: departures, stop: "Paul-Heyse-Str.", lines: [M10], walk: 6m}
  trip:    {app: journey, calendar: calendar.personal, from: "Alexanderplatz 1, Berlin", urgent: overlay}

rotations:
  morning:
    - {screen: clock, for: 30s}
    - {screen: trams, for: 20s}
    - {screen: family, for: 1m}
    - {screen: playing, for: 30s}
  evening:
    - {screen: fire, for: 5m}
    - {screen: playing, for: 1m}

panels:
  e1a2:
    default: evening
    schedule:
      - {at: "07:00-09:30", days: mon-fri, show: morning}
      - {at: "23:00-07:00", show: off, brightness: 10}
    watch: [trip]
```

**Screens** are an app with its settings, under a name of your choosing. Every screen also accepts `speed` (a multiplier), `urgent` (`takeover` or `overlay`: how it appears when it is urgent) and `eager: true` (treat it as urgent whenever it has anything to show). A screen named `off` always exists.

| App | Shows | Settings |
|---|---|---|
| `clock` | Time and date | `color` |
| `fire`, `rain` | Animations | |
| `color` | One colour | `color` |
| `gif` | An uploaded GIF or image | |
| `pics` | Uploaded photos in turn | `hold` (time on each, default `5s`) |
| `nowplaying` | Album art, title and artist while a media player is playing; nothing otherwise | `entity` (required), `text: false` to show the art alone |
| `departures` | The next trams and trains from a stop, with the minutes until each leaves; nothing when none are due. As an overlay, each line's next times along the bottom | `entity` (a departures sensor, or a list of them) or `stop` (a stop's name or Transitous id), one of them required; `within` (how far ahead to look, default `1h`); with `stop`, `lines` (only these, e.g. `[M10]`) and `walk` (the walk to the stop: leaves out departures sooner than this, and colours the minutes green when there are under 3 minutes to spare before setting off, amber when it is time to go) |
| `todo` | What is to be done today on a Home Assistant to-do list (such as a Todoist project, through the Todoist integration), as Todoist's Today shows it: overdue items first, marked red, then today's; items without a due date are left out. A page at a time when they do not all fit; nothing when nothing is due | `entity` (required: the list, e.g. `todo.home`), `color` |
| `journey` | How to get to the next calendar event that has a location by public transport: the line to take and the minutes left to set off, for the last connections that arrive in time. Nothing until it is nearly time; urgent from then until the event starts | `calendar` (required), `from` (required: the address or stop journeys start from), `before` (how long ahead of the last connection it appears, default `30m`), `early` (how long before the start to be there, default `5m`) |
| `alerts` | Firing Grafana alerts in some namespaces, grouped by alert name, the worst severity first and then the commonest, with how many and where. A page at a time; nothing when nothing fires. Urgent for 5 minutes after a new critical alert appears | `namespaces` (regular expressions matching the whole `namespace` label, e.g. `[checkout-.*]`; required unless there is a `filter`), `filter` (any labels, the way Prometheus writes a selector, e.g. `'{cluster!="eu-1", team=~"checkout\|payments"}'`), `severities` (only these, e.g. `[critical, warning]`), `datasource` (the uid of a Mimir or Loki datasource whose ruler's alerts to show, instead of Grafana-managed ones) |
| `oncall` | Whether you are on call now on any of some OnCall schedules and until when, or else when your next shift starts and how long it is. Urgent for the 15 minutes before a shift starts | `schedules` (required: names, e.g. `[Checkout Primary]`), `user` (an email; whoever gcx is logged in as by default) |
| `oncall-now` | Who is on call now on each of some schedules, and when they hand over; you are marked red | `schedules` (required), `user` |
| `pages` | OnCall alert groups that are firing (red) or acknowledged (amber), newest first, with their age, alert count and team. Nothing when none; urgent while one is firing | `teams` (names, e.g. `[Team Checkout]`) or `mine: true`, one of them required; `when_on_call` (schedules: only urgent while `user` is on call on one of them), `user` |
| `incidents` | Open IRM incidents, newest first, coloured by severity; nothing when none | `labels` (any of these, e.g. `[team:checkout]`), `severities` (e.g. `[Critical, Major]`), `drills: true` to include drills |
| `slo` | How much error budget some SLOs have left, the least first, red when breaching | `slos` (required: regular expressions matched anywhere in the name, e.g. `["^Checkout"]`) |
| `bench` | Noise, for measuring the link | |

Screens without a `color` use the one picked on the control page. Uploads belong to a screen and are kept in `data/screens/<name>/`, so two `pics` screens are two albums.

**Rotations** show screens in turn, each for its `for` (default `30s`). A screen with nothing to show, such as `nowplaying` when nothing is playing, is skipped, and gives up the rest of its turn if it runs out part way through.

**Panels** are listed by id (shown under the preview on the control page). `default` is the rotation or screen to show; `schedule` entries override it by time and day, the first match winning, and can also set `brightness`. A range that ends before it starts runs past midnight and belongs to the day it starts on. `watch` lists screens that are not part of the rotation but are kept running and appear when they turn urgent. A schedule entry can have a `watch` of its own, which is added to the panel's while the entry applies.

What a panel shows is decided in this order:

1. A notice sent through the API (below).
2. An urgent screen with `urgent: takeover`, from `watch` or the rotation. Urgent screens with `urgent: overlay` are drawn as a banner over whatever else is showing.
3. Nothing, while the panel is switched off on the control page or from Home Assistant.
4. What is picked on the control page, until **Auto** is picked again. A panel that the file does not list shows only this.
5. The first matching `schedule` entry.
6. `default`.

A brightness set by hand, on the control page or from Home Assistant, takes over from the schedule's until the schedule moves on to another entry.

So `trip` above never appears in a rotation, because it is only watched, and stays out of the way until half an hour before the last connection that gets you to the next event in time. From then until the event starts it puts the line to take along the bottom of whatever is showing, with the minutes left to set off for that connection and the ones before it. Once none arrives in time it shows the next ones anyway, in red. To have music take the panel over instead of waiting for its turn, give `playing` `eager: true` and add it to `watch`. A schedule entry's `watch` limits a screen like that to part of the day.

`journey` asks the public [VBB API](https://v6.vbb.transport.rest) for routes in Berlin and Brandenburg, so the `from` address and the locations of your coming events are sent there. Both are looked up as you would type them into the journey planner, which takes its best guess rather than refusing: the server log says what each was taken to be. Events without a location, and all-day ones, are ignored. The minutes count down to leaving `from`, the walk to the stop included.

`departures` reads the sensors of the [Berlin transport integration](https://github.com/vas3k/home-assistant-berlin-transport), one for each stop; pick the lines and directions there. It counts the minutes itself, and leaves out departures that are cancelled or closer than the stop's walking time.

With `stop` instead, `departures` needs no Home Assistant: it asks [Transitous](https://transitous.org) (`api.transitous.org`), which covers far more than Berlin, every two minutes while the screen is in use. A stop's name is looked up once and the server log says which stop it was taken to be; give the id from that line (like `de-VBB_de:11000:900120004`) to pin it down. Trips that end at the stop are left out. Transitous is a free community service for non-commercial use, built on [these sources](https://transitous.org/sources/).

### Grafana

The `alerts`, `oncall`, `oncall-now`, `pages`, `incidents` and `slo` screens get what they show from a Grafana stack by running the [gcx](https://github.com/grafana/gcx) CLI on the server's machine, with the login it already has (`gcx login`). Every one of them also takes `context` (the gcx context to use) and `color` (for its heading). An optional block says which gcx to run and the context for screens that name none; without it, it is the `gcx` in `PATH` (or in `/opt/homebrew/bin`, `~/.local/share/mise/shims` and the like, for a server started by launchd) in its current context:

```yaml
grafana: {context: work}   # and gcx: /path/to/gcx if need be

screens:
  alerts:    {app: alerts, namespaces: [checkout-.*, payments], severities: [critical, warning], urgent: overlay}
  oncall:    {app: oncall, schedules: [Checkout Primary, Checkout Secondary], urgent: overlay}
  oncallnow: {app: oncall-now, schedules: [Checkout Primary, Checkout Secondary]}
  pages:     {app: pages, teams: [Team Checkout], when_on_call: [Checkout Primary]}
  incidents: {app: incidents, labels: [team:checkout]}
  budgets:   {app: slo, slos: ["^Checkout"]}
```

gcx runs only for screens in use, at most two at once: firing alerts every minute, pages every 30 seconds, incidents every 2 minutes, SLOs every 5 minutes and the next three weeks of each schedule's shifts every 10 minutes, so whether you are on call is worked out from times already known. Schedule and team names are looked up once an hour; a name that matches none is logged, with similar ones. When gcx fails the server log says why and the screens keep what they had.

### Home Assistant

`homeassistant` takes the `url` and a long-lived access token (from your profile page in Home Assistant), either as `token` or in a `token_file` next to the config file. The server follows every entity's state over the WebSocket API, so changes show within a frame, and fetches album art, calendar events and to-do lists as screens ask for them. A to-do list is fetched again as soon as its count of open items changes, so an item ticked off goes at once. While Home Assistant cannot be reached the control page says so and the screens that depend on it have nothing to show.

Anything Home Assistant can decide can also be sent to the panels as a notice from an automation:

```yaml
rest_command:
  matrix_notify:
    url: "http://<server>:8075/api/notify"
    method: post
    content_type: application/json
    payload: '{"text": "{{ text }}", "color": "#ff3b30", "seconds": 20, "as": "overlay"}'
```

To control the panels from Home Assistant, name the MQTT broker it uses (the Mosquitto add-on, with the MQTT integration set up, is enough):

```yaml
mqtt:
  url: mqtt://homeassistant.local:1883
  username: i75
  password_file: mqtt-password   # or password: ...
```

Each board then appears in Home Assistant by itself, as a device with:

- a light: on, off and brightness. Off leaves the panel dark except for notices and urgent screens, and remembers what was picked for when it is turned on again;
- **Screen**: the rotation or screen to show, or **Auto** to follow the schedule, as on the control page;
- **Showing**: what is on the panel now, with the reason as an attribute.

They are unavailable while the board or the server is not connected. Preview panels are left out. `discovery_prefix` is only needed if Home Assistant's is not `homeassistant`. While the broker cannot be reached the control page says so.

## Boards

The firmware is in `firmware/`: C++ on the Pico SDK, built in Docker so nothing but Docker is needed on the host. Once per board, over USB:

```sh
make setup                                              # venv with the tools for talking to the board
cp secrets.py.example secrets.py                        # then fill in WiFi name and password
make firmware                                           # build firmware/build/i75.uf2 and i75.bin
make flash                                              # write it to the board
make config SIZE=128x128 WIFI=1                         # its panel and the WiFi details
```

`make flash` puts the board into its USB bootloader by itself, whether it runs this firmware or MicroPython; if the board does not respond, hold BOOT, tap RESET and run it again. It writes a partition table with two firmware slots, then the firmware. `SIZE` is the picture size: up to 64 rows for a single panel, and multiples of 64 rows for 64-row panels chained side by side (a 128x128 is two 128x64 panels, the second showing the lower half), up to 32,768 pixels. The board looks for the server at `i75.localdomain`; to use another, add `SERVER=` with its address or name, with `:port` if not 7575, and give it a fixed address in your router. Settings are stored on the board and survive flashing and updates; `make config` with only the values to change updates those, and `make show` prints them.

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

## Adding an app

Add a type in `server/apps/` with `Step(dt, frame)`, which draws the whole `canvas.Frame` (one `0x00RRGGBB` word per pixel, plus `Fill`, `Rect`, `Text`, `Small` for the 5x7 font and `canvas.Cover` for images), and a function that makes one from an `Env` and a settings struct. The struct's `yaml` fields are the app's settings in the config file; keys it does not have are reported as mistakes, and so is anything its optional `Check() error` method rejects. Add one line to `All` in `server/apps/apps.go`. `server/apps/clock.go` is a short example.

An app that is not always worth showing also implements `Status()`, returning `Hidden`, `Normal` or `Urgent`; `server/apps/nowplaying.go` and `journey.go` do. It is called every frame whether or not the app is on the panel, so it must only look at what is already known: `Env.Hass` answers at once from the server's copy of Home Assistant's state, and `Env.Transit` and `Env.Grafana` with what they last looked up. When `Env.Overlay` is set the app is being drawn over another screen and should add only its banner (`Banner` draws one).

## API

All under `http://<server>:8075`. `{id}` is a panel id from the list.

| Request | Effect |
|---|---|
| `GET /api/devices` | Every panel: settings, size, whether a board is connected, fps |
| `POST /api/devices` | Add a preview panel: `{"name": "Desk", "width": 128, "height": 128}` |
| `DELETE /api/devices/{id}` | Forget a panel |
| `GET /api/devices/{id}/state` | One panel, including what it is `showing` and why |
| `POST /api/devices/{id}/state` | Change any of `pin` (a screen or rotation; `""` for Auto), `speed` (0.1-3), `brightness` (0-100), `color` (`#rrggbb`), `name` |
| `POST /api/devices/{id}/next` | Move the panel's rotation on to its next screen with something to show (the **Next screen** button on the control page). An urgent screen that has taken the panel over stays |
| `POST /api/devices/{id}/notify`, `POST /api/notify` | Show a message on one panel or all: `{"text": "Doorbell", "color": "#ffffff", "seconds": 10, "as": "takeover"}`. Only `text` is required; `as` may be `overlay` for a banner |
| `GET /api/shows` | The rotations and screens in the config file, and what is wrong with the file or with Home Assistant, if anything |
| `POST /api/screens/{screen}/gif` | Body is a GIF or image file for a `gif` screen |
| `GET`, `POST /api/screens/{screen}/pics` | List a `pics` screen's pictures; add one (body is an image file) |
| `GET`, `DELETE /api/screens/{screen}/pics/{name}` | Fetch or remove one picture |
| `DELETE /api/screens/{screen}/pics` | Remove all pictures |
| `GET /api/devices/{id}/preview` | WebSocket of frames: width, height (u16 each), then R, G, B per pixel |

The server reads GIF, PNG, JPEG, WebP and BMP. The control page converts anything else the browser can open (HEIC on Apple devices) before uploading. To send a folder of pictures from a shell:

```sh
for f in ~/Pictures/matrix/*; do curl --data-binary "@$f" http://<server>:8075/api/screens/pics/pics; done
```

## Layout

| Path | Purpose |
|---|---|
| `firmware/` | What runs on a board: panel scan-out, WiFi, the connection, frame decoding, updates |
| `tools/` | Flashing a board and changing its settings over USB |
| `third_party/pico-sdk` | The Pico SDK, as a git submodule |
| `server/proto/` | The wire format, documented at the top of `proto.go` |
| `server/device/` | Panels: settings, render loops, board connections, firmware updates |
| `server/config/` | The config file: screens, rotations, schedules |
| `server/director/` | What each panel shows from moment to moment |
| `server/apps/` | The apps, plus GIF and photo storage |
| `server/hass/` | The server's copy of Home Assistant's state, pictures, calendars and to-do lists |
| `server/transit/` | Journeys from the VBB API and departures from Transitous, remembered between frames |
| `server/canvas/` | What apps draw on |
| `server/web/` | Control page and API |
| `hardware/` | Printable stands and panel connectors |

`make test` runs the server's tests. `make firmware-test` checks the firmware's decoders, on this computer, against the same bytes the server's encoder tests use.

## License

Apache License 2.0, see [LICENSE](LICENSE). `firmware/src/hub75.pio` is derived from the Raspberry Pi Pico examples and keeps its BSD-3-Clause notice. The Pico SDK in `third_party/pico-sdk` is under its own license.
