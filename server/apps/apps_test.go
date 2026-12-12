package apps

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gouthamve/interstate75/server/canvas"
	"github.com/gouthamve/interstate75/server/proto"
)

func lit(f *canvas.Frame) int {
	n := 0
	for _, c := range f.Pix {
		if c != 0 {
			n++
		}
	}
	return n
}

// required holds settings for the apps that cannot do without any.
var required = map[string]string{
	"nowplaying": "entity: media_player.hifi",
	"departures": "entity: sensor.stop",
	"journey":    "calendar: calendar.home\nfrom: Home Street 1",
	"todo":       "entity: todo.home",
	"alerts":     "namespaces: [checkout-.*]",
	"oncall":     "schedules: [Primary, Secondary]",
	"oncall-now": "schedules: [Primary, Secondary]",
	"pages":      "mine: true",
	"slo":        "slos: [Checkout]",
}

// build makes the named app with as few settings as it accepts, in a house
// where music is playing.
func build(t *testing.T, name string, env Env) App {
	t.Helper()
	make, err := Parse(name, []byte(required[name]))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if env.Hass == nil {
		env.Hass = newHouse()
	}
	if env.Transit == nil {
		env.Transit = timetable{}
	}
	if env.Grafana == nil {
		env.Grafana = newStack()
	}
	if env.Now == nil {
		env.Now = func() time.Time { return testNow }
	}
	return make(env)
}

// house is a stand-in for Home Assistant.
type house struct {
	entities map[string]Entity
	images   map[string]image.Image
	events   map[string][]Event
	todos    map[string][]Todo
}

func (h *house) Entity(id string) (Entity, bool) { e, ok := h.entities[id]; return e, ok }
func (h *house) Image(url string) image.Image    { return h.images[url] }
func (h *house) Events(id string) []Event        { return h.events[id] }
func (h *house) Todos(id string) []Todo          { return h.todos[id] }

func newHouse() *house {
	art := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := range 64 {
		for x := range 64 {
			art.Set(x, y, color.RGBA{uint8(x * 4), uint8(y * 4), 160, 255})
		}
	}
	return &house{
		entities: map[string]Entity{
			"media_player.hifi": {State: "playing", Attrs: map[string]any{
				"media_title": "Pyramid Song", "media_artist": "Radiohead", "entity_picture": "/art",
			}},
			"sensor.stop": stop(
				leaving("M10", "S+U Warschauer Str.", "#D82020", -time.Minute), // gone
				leaving("M10", "S+U Warschauer Str.", "#D82020", 3*time.Minute+10*time.Second),
				leaving("S7", "S Ahrensfelde (Berlin)", "#008D4F", 8*time.Minute),
				leaving("M10", "S+U Hauptbahnhof", "#D82020", 12*time.Minute),
				leaving("S7", "S Potsdam Hbf", "#008D4F", 28*time.Minute),
				leaving("S5", "S Strausberg Nord", "#008D4F", 90*time.Minute), // too far off
			),
		},
		images: map[string]image.Image{"/art": art},
		events: map[string][]Event{"calendar.home": {
			{Start: testNow.Add(-24 * time.Hour), AllDay: true, Summary: "Holiday"},
			{Start: testNow.Add(-time.Hour), Summary: "Already started"},
			{Start: testNow.Add(40 * time.Minute), Summary: "Dentist", Location: "High Street"},
			{Start: testNow.Add(3 * time.Hour), Summary: "Dinner"},
		}},
		todos: map[string][]Todo{"todo.home": {
			{Summary: "Someday"},
			{Summary: "Water the plants", Due: day(-1), AllDay: true},
			{Summary: "Buy milk", Due: day(0), AllDay: true},
			{Summary: "Call the landlord about the heating", Due: testNow.Add(-4 * time.Hour)},
			{Summary: "Pay rent", Due: testNow.Add(3 * time.Hour)},
			{Summary: "Book flights", Due: day(1), AllDay: true},
			{Summary: "Early tomorrow", Due: testNow.Add(10 * time.Hour)},
		}},
	}
}

// testNow is when the house's calendar and timetable were written: the
// dentist is in 40 minutes.
var testNow = time.Date(2026, 11, 24, 14, 50, 0, 0, time.UTC)

// day is midnight local time, days from testNow's day, as Home Assistant
// gives the due date of a whole-day item.
func day(days int) time.Time {
	return time.Date(testNow.Year(), testNow.Month(), testNow.Day()+days, 0, 0, 0, 0, time.Local)
}

// snapshot saves a frame to $I75_SNAPSHOTS, if set, for looking at.
func snapshot(t *testing.T, name string, f *canvas.Frame) {
	dir := os.Getenv("I75_SNAPSHOTS")
	if dir == "" {
		return
	}
	const zoom = 4
	img := image.NewRGBA(image.Rect(0, 0, f.W*zoom, f.H*zoom))
	for i, c := range f.Pix {
		for dy := range zoom {
			for dx := range zoom {
				img.Set(i%f.W*zoom+dx, i/f.W*zoom+dy, color.RGBA{uint8(c >> 16), uint8(c >> 8), uint8(c), 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestNowPlaying(t *testing.T) {
	h := newHouse()
	for _, size := range [][2]int{{64, 64}, {128, 128}, {64, 32}} {
		env := Env{W: size[0], H: size[1], Hass: h}
		app, f := build(t, "nowplaying", env), canvas.New(env.W, env.H)
		if StatusOf(app) != Normal {
			t.Fatal("music is playing, but there is nothing to show")
		}
		app.Step(0.05, f)
		snapshot(t, fmt.Sprintf("nowplaying-%dx%d", env.W, env.H), f)
		if top := f.Pix[env.W-1]; top>>16 < 200 {
			t.Errorf("%dx%d: top right is %06x, want the art's red corner", env.W, env.H, top)
		}
	}

	// As an overlay it only adds a banner.
	env := Env{W: 64, H: 64, Hass: h, Overlay: true}
	f := canvas.New(64, 64)
	f.Fill(0x00FF00)
	build(t, "nowplaying", env).Step(0.05, f)
	snapshot(t, "nowplaying-overlay", f)
	if f.Pix[0] != 0x00FF00 || f.Pix[63*64] == 0x00FF00 {
		t.Errorf("overlay: top %06x bottom %06x", f.Pix[0], f.Pix[63*64])
	}

	// No art: the title is shown alone. Paused or unknown: nothing to show.
	playing := h.entities["media_player.hifi"]
	h.entities["media_player.hifi"] = Entity{State: "playing", Attrs: map[string]any{"media_title": "Radio"}}
	app, f := build(t, "nowplaying", Env{W: 64, H: 64, Hass: h}), canvas.New(64, 64)
	app.Step(0.05, f)
	if lit(f) == 0 || StatusOf(app) != Normal {
		t.Error("nothing drawn for a track without art")
	}
	playing.State = "paused"
	h.entities["media_player.hifi"] = playing
	if StatusOf(app) != Hidden {
		t.Error("paused music is still shown")
	}
	delete(h.entities, "media_player.hifi")
	if StatusOf(app) != Hidden {
		t.Error("a player that is not there is still shown")
	}
	if _, err := Parse("nowplaying", nil); err == nil {
		t.Error("accepted without an entity")
	}
}

func TestSettings(t *testing.T) {
	if _, err := Parse("clock", []byte("color: \"#00ff00\"")); err != nil {
		t.Error(err)
	}
	for app, settings := range map[string]string{
		"clock": "colour: red", "fire": "color: \"#00ff00\"", "pics": "hold: 10ms", "nope": "",
	} {
		if _, err := Parse(app, []byte(settings)); err == nil {
			t.Errorf("%s accepted %q", app, settings)
		}
	}
	accent := uint32(0x123456)
	f := canvas.New(8, 8)
	build(t, "color", Env{W: 8, H: 8, Accent: &accent}).Step(0, f)
	if f.Pix[0] != accent {
		t.Errorf("colour screen drew %06x, want the panel's colour", f.Pix[0])
	}
}

func TestEveryAppDrawsAtEverySize(t *testing.T) {
	for _, size := range [][2]int{{8, 8}, {32, 32}, {64, 32}, {64, 64}, {128, 128}, {256, 64}} {
		for _, e := range All {
			env := Env{W: size[0], H: size[1], Dir: t.TempDir()}
			app, f := build(t, e.Name, env), canvas.New(env.W, env.H)
			for range 100 {
				app.Step(0.05, f)
			}
			if e.Name != "off" && size[0] >= 64 && lit(f) == 0 {
				t.Errorf("%s at %dx%d: nothing drawn", e.Name, env.W, env.H)
			}
		}
	}
}

// Reports what each screen costs on the wire at 128x128 and 20 frames a second.
func TestWireCost(t *testing.T) {
	gifData, err := os.ReadFile("../../media/campfire-128.gif")
	if err != nil {
		t.Fatal(err)
	}
	const w, h, fps, frames = 128, 128, 20, 200
	for _, e := range All {
		env := Env{W: w, H: h, Dir: t.TempDir()}
		if err := SaveAnim(env.Dir, gifData); err != nil {
			t.Fatal(err)
		}
		app, f := build(t, e.Name, env), canvas.New(w, h)
		var prev, cur []uint16
		total, kinds := 0, map[uint8]int{}
		for range frames {
			app.Step(1.0/fps, f)
			cur = f.Pack565(cur)
			typ, b, payload := proto.Encode(prev, cur)
			back := append([]uint16(nil), prev...)
			if prev == nil {
				back = make([]uint16, w*h)
			}
			if err := proto.Decode(proto.Header{Type: typ, B: b}, payload, back); err != nil {
				t.Fatalf("%s: %v", e.Name, err)
			}
			for i := range cur {
				if back[i] != cur[i] {
					t.Fatalf("%s: frame decoded wrongly", e.Name)
				}
			}
			total += len(payload) + proto.HeaderSize
			kinds[typ]++
			prev = append(prev[:0], cur...)
		}
		t.Logf("%-6s %6d bytes/frame  %5.2f Mbit/s at %d fps   raw/delta/palette %d/%d/%d",
			e.Name, total/frames, float64(total)/frames*fps*8/1e6, fps,
			kinds[proto.MsgRaw], kinds[proto.MsgDelta], kinds[proto.MsgPal])
	}
}

func TestGifPlays(t *testing.T) {
	data, err := os.ReadFile("../../media/campfire-128.gif")
	if err != nil {
		t.Fatal(err)
	}
	frames, err := decodeAnim(data, 64, 64)
	if err != nil || len(frames) < 2 {
		t.Fatalf("%d frames, %v", len(frames), err)
	}
	for i, fr := range frames {
		if fr.frame.W != 64 || fr.frame.H != 64 || fr.delay < 0.02 || lit(fr.frame) == 0 {
			t.Fatalf("frame %d: %dx%d delay %v lit %d", i, fr.frame.W, fr.frame.H, fr.delay, lit(fr.frame))
		}
	}
	if err := SaveAnim(t.TempDir(), []byte("not an image")); err == nil {
		t.Error("junk accepted as an animation")
	}
}

func jpegOf(t *testing.T, img image.Image) []byte {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPics(t *testing.T) {
	dir := t.TempDir()
	// Left half red, right half blue, wider than tall and bigger than stored.
	src := image.NewRGBA(image.Rect(0, 0, 1200, 600))
	for y := range 600 {
		for x := range 1200 {
			c := color.RGBA{255, 0, 0, 255}
			if x >= 600 {
				c = color.RGBA{0, 0, 255, 255}
			}
			src.Set(x, y, c)
		}
	}
	data := jpegOf(t, src)
	for range 2 {
		if _, err := AddPic(dir, data); err != nil {
			t.Fatal(err)
		}
	}
	if names := PicNames(dir); len(names) != 2 || names[0] != "0001.png" || names[1] != "0002.png" {
		t.Fatalf("names %v", names)
	}
	f, err := loadPic(dir, "0001.png", 64, 64)
	if err != nil {
		t.Fatal(err)
	}
	if l, r := f.Pix[32*64+4], f.Pix[32*64+60]; l>>16 < 200 || r&0xFF < 200 {
		t.Errorf("left %06x right %06x, want red and blue", l, r)
	}

	// The same picture tagged "rotate 90 degrees clockwise to view" (EXIF
	// orientation 6) must come out with red on top and blue beneath.
	exif := []byte("Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x06\x00\x00\x00\x00\x00\x00")
	tagged := append([]byte{0xFF, 0xD8, 0xFF, 0xE1, byte((len(exif) + 2) >> 8), byte(len(exif) + 2)}, exif...)
	tagged = append(tagged, data[2:]...)
	if o := exifOrientation(tagged); o != 6 {
		t.Fatalf("orientation %d, want 6", o)
	}
	name, err := AddPic(dir, tagged)
	if err != nil {
		t.Fatal(err)
	}
	f, _ = loadPic(dir, name, 64, 64)
	if top, bottom := f.Pix[4*64+32], f.Pix[60*64+32]; top>>16 < 200 || bottom&0xFF < 200 {
		t.Errorf("top %06x bottom %06x, want red and blue", top, bottom)
	}

	// The slideshow holds the first picture, then fades to the next.
	app, frame := newPics(Env{W: 64, H: 64, Dir: dir}, picsSettings{}), canvas.New(64, 64)
	app.Step(0.1, frame)
	first := frame.Pix[32*64+4]
	app.Step(5, frame)
	app.Step(picFade/2, frame)
	app.Step(picFade, frame)
	if first>>16 < 200 || lit(frame) == 0 {
		t.Errorf("slideshow: first %06x, lit %d", first, lit(frame))
	}

	RemovePic(dir, "0001.png")
	RemovePic(dir, "")
	if names := PicNames(dir); len(names) != 0 {
		t.Errorf("after removing all: %v", names)
	}
	if _, err := AddPic(dir, []byte("junk")); err == nil {
		t.Error("junk accepted as a picture")
	}
}

// leaving is a departure as the Berlin transport integration lists it.
func leaving(line, direction, colour string, in time.Duration) map[string]any {
	return map[string]any{
		"line_name": line, "direction": direction, "color": colour, "text_color": nil,
		"timestamp": testNow.Add(in).In(time.FixedZone("CET", 3600)).Format("2006-01-02T15:04:05.000000-07:00"),
		"cancelled": false, "walking_time": 1.0,
	}
}

func stop(departures ...any) Entity {
	return Entity{State: "Next M10 at 14:53", Attrs: map[string]any{"departures": departures}}
}

func TestDepartures(t *testing.T) {
	h := newHouse()
	now := testNow
	env := Env{W: 64, H: 64, Hass: h, Now: func() time.Time { return now }}
	app := build(t, "departures", env).(*departures)

	var got []string
	for _, dep := range app.coming() {
		got = append(got, dep.line+" "+dep.mins)
	}
	if want := "M10 3, S7 8, M10 12, S7 28"; strings.Join(got, ", ") != want {
		t.Errorf("coming: %s, want %s", strings.Join(got, ", "), want)
	}
	f := canvas.New(64, 64)
	app.Step(0.05, f)
	snapshot(t, "departures", f)
	if f.Pix[17*64] != 0xD82020 || f.Pix[27*64] != 0x008D4F { // four rows, centred under the time
		t.Errorf("board: first rows start %06x and %06x", f.Pix[17*64], f.Pix[27*64])
	}
	for _, size := range [][2]int{{128, 64}, {64, 32}, {32, 32}} {
		env.W, env.H = size[0], size[1]
		f := canvas.New(env.W, env.H)
		build(t, "departures", env).Step(0.05, f)
		snapshot(t, fmt.Sprintf("departures-%dx%d", env.W, env.H), f)
	}

	// As an overlay it only adds a strip along the bottom.
	env.W, env.H, env.Overlay = 64, 64, true
	for _, w := range []int{64, 128, 32} {
		env.W = w
		f := canvas.New(w, 64)
		f.Fill(0x0000FF)
		build(t, "departures", env).Step(0.05, f)
		snapshot(t, fmt.Sprintf("departures-overlay-%d", w), f)
		red := 0
		for i, c := range f.Pix {
			if i < (64-BannerH)*w && c != 0x0000FF {
				t.Fatalf("width %d: the overlay drew above its strip", w)
			}
			if c == 0xD82020 {
				red++
			}
		}
		if red == 0 {
			t.Errorf("width %d: no M10 in the strip", w)
		}
	}

	// A tram that cannot be walked to in time is left out, and so is a
	// cancelled one; with nothing left there is nothing to show.
	now = testNow.Add(2*time.Minute + 30*time.Second)
	if next := app.coming()[0]; next.line != "S7" {
		t.Errorf("next is %s, want the S7", next.line)
	}
	cancelled := leaving("U8", "Wittenau", "#2864A6", 5*time.Minute)
	cancelled["cancelled"] = true
	h.entities["sensor.stop"] = stop(cancelled, "nonsense", map[string]any{"line_name": "U8"})
	if StatusOf(app) != Hidden {
		t.Error("showing departures when there are none")
	}
	env.Overlay = false
	build(t, "departures", env).Step(0.05, canvas.New(64, 64))
	delete(h.entities, "sensor.stop")
	if StatusOf(app) != Hidden {
		t.Error("showing departures of a sensor that is not there")
	}

	// Several stops are merged in order of time.
	h.entities["sensor.stop"] = stop(leaving("M10", "Hbf", "#D82020", 9*time.Minute))
	h.entities["sensor.sbahn"] = stop(leaving("S7", "Potsdam", "#008D4F", 4*time.Minute))
	make, err := Parse("departures", []byte("entity: [sensor.stop, sensor.sbahn]\nwithin: 5m"))
	if err != nil {
		t.Fatal(err)
	}
	if list := make(env).(*departures).coming(); len(list) != 1 || list[0].line != "S7" {
		t.Errorf("two stops within 5m: %+v", list)
	}
	if _, err := Parse("departures", nil); err == nil {
		t.Error("departures without a sensor was accepted")
	}
}

// timetable is a stand-in for the journey planner: a U5 every ten minutes
// that takes ten minutes door to door, and when those are too
// late, a tram.
type timetable struct{}

func (timetable) Journeys(from, to string, by time.Time) []Journey {
	var out []Journey
	for _, in := range []time.Duration{2, 12, 22} {
		leave := testNow.Add(in * time.Minute)
		out = append(out, Journey{Leave: leave, Arrive: leave.Add(10 * time.Minute), Rides: []Ride{
			{Line: "U5", Direction: "S+U Hauptbahnhof", Colour: 0x805233, Text: 0xFFFFFF},
		}})
	}
	leave := testNow.Add(31 * time.Minute)
	return append(out, Journey{Leave: leave, Arrive: leave.Add(10 * time.Minute), Rides: []Ride{
		{Line: "M4", Direction: "Hackescher Markt", Colour: 0xD82020, Text: 0xFFFFFF},
	}})
}

// Departures from the timetable's stop: M10s both ways and an M5, with
// one in the past that a cached answer may still hold.
func (timetable) Departures(stop string, within time.Duration) []Departure {
	if stop != "Warschauer Str" {
		return nil
	}
	m10 := func(to string, in time.Duration) Departure {
		return Departure{Line: "M10", Direction: to, At: testNow.Add(in), Colour: 0xD82020, Text: 0xFFFFFF}
	}
	return []Departure{
		m10("Hauptbahnhof", -time.Minute),
		m10("Hauptbahnhof", 2*time.Minute),
		{Line: "M5", Direction: "Zingster Str.", At: testNow.Add(4 * time.Minute), Colour: 0xD82020, Text: 0xFFFFFF},
		m10("S+U Warschauer Str. (Berlin)", 6*time.Minute),
		m10("Hauptbahnhof", 12*time.Minute),
		m10("Hauptbahnhof", 90*time.Minute),
	}
}

func TestDeparturesFromAStop(t *testing.T) {
	env := Env{W: 64, H: 64, Transit: timetable{}, Now: func() time.Time { return testNow }}
	coming := func(settings string) string {
		t.Helper()
		make, err := Parse("departures", []byte(settings))
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, dep := range make(env).(*departures).coming() {
			got = append(got, dep.line+" "+dep.mins+" "+destination(dep.direction))
		}
		return strings.Join(got, ", ")
	}
	if got, want := coming("stop: Warschauer Str\nlines: [m 10]"), "M10 2 Hauptbahnhof, M10 6 Warschauer Str., M10 12 Hauptbahnhof"; got != want {
		t.Errorf("M10s: %s, want %s", got, want)
	}
	if got, want := coming("stop: Warschauer Str\nwalk: 3m\nwithin: 10m"), "M5 4 Zingster Str., M10 6 Warschauer Str."; got != want {
		t.Errorf("walk and within: %s, want %s", got, want)
	}

	// With a walk, the minutes turn green when it is nearly time to go and
	// amber when it is time.
	for _, c := range []struct {
		walk time.Duration
		want []uint32
	}{
		{0, []uint32{0xFFFFFF, 0xFFFFFF, 0xFFFFFF}},
		{time.Minute, []uint32{soonGreen, 0xFFFFFF, 0xFFFFFF}}, // 1, 5 and 11 to spare
		{90 * time.Second, []uint32{nowAmber, 0xFFFFFF, 0xFFFFFF}},
		{4 * time.Minute, []uint32{soonGreen, 0xFFFFFF}}, // the 2 is too soon; 2 to spare for the 6
		{5*time.Minute + 30*time.Second, []uint32{nowAmber, 0xFFFFFF}},
	} {
		make, err := Parse("departures", []byte(fmt.Sprintf("stop: Warschauer Str\nlines: [M10]\nwalk: %s", c.walk)))
		if err != nil {
			t.Fatal(err)
		}
		var got []uint32
		for _, dep := range make(env).(*departures).coming() {
			got = append(got, dep.ink)
		}
		if fmt.Sprintf("%06x", got) != fmt.Sprintf("%06x", c.want) {
			t.Errorf("walk %s: minutes in %06x, want %06x", c.walk, got, c.want)
		}
	}

	make, _ := Parse("departures", []byte("stop: Warschauer Str\nlines: [M10]"))
	f := canvas.New(64, 64)
	make(env).Step(0.05, f)
	snapshot(t, "departures-stop", f)
	if f.Pix[22*64] != 0xD82020 { // three rows, centred under the time
		t.Errorf("board: first row starts %06x", f.Pix[22*64])
	}
	// The time is along the top: 14:50, in the middle.
	clock := canvas.New(64, canvas.SmallH+1)
	clock.Small((64-canvas.SmallWidth("14:50", 1)+1)/2, 1, "14:50", canvas.RGB(170, 170, 170), 1)
	if !slices.Equal(f.Pix[:len(clock.Pix)], clock.Pix) {
		t.Error("the time is not along the top")
	}
	// A 32 high panel has room for it and two rows; one too short for it
	// has the rows alone.
	short := canvas.New(64, 32)
	make(Env{W: 64, H: 32, Transit: timetable{}, Now: env.Now}).Step(0.05, short)
	if !slices.Equal(short.Pix[:len(clock.Pix)], clock.Pix) || short.Pix[11*64] != 0xD82020 || short.Pix[21*64] != 0xD82020 || lit(&canvas.Frame{W: 64, H: 1, Pix: short.Pix[31*64:]}) != 0 {
		t.Error("64x32 board: not the time and two rows")
	}
	short = canvas.New(64, 24)
	make(Env{W: 64, H: 24, Transit: timetable{}, Now: env.Now}).Step(0.05, short)
	if short.Pix[2*64] != 0xD82020 { // two rows, centred
		t.Errorf("64x24 board: first row starts %06x", short.Pix[2*64])
	}
	env.Overlay = true
	f.Fill(0x0000FF)
	make(env).Step(0.05, f)
	for i, c := range f.Pix {
		if i < (64-BannerH)*64 && c != 0x0000FF {
			t.Fatal("the overlay drew above its strip")
		}
	}

	if a := make(Env{W: 64, H: 64, Now: env.Now}); StatusOf(a) != Hidden {
		t.Error("showing departures without a planner")
	}
	for _, bad := range []string{
		"entity: sensor.stop\nstop: Warschauer Str",
		"entity: sensor.stop\nlines: [M10]",
		"entity: sensor.stop\nwalk: 2m",
		"stop: Warschauer Str\nwalk: -2m",
		"stop: Warschauer Str\nlines: ['']",
		"stop: '  '",
	} {
		if _, err := Parse("departures", []byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestJourney(t *testing.T) {
	h := newHouse()
	now := testNow
	env := Env{W: 64, H: 64, Hass: h, Transit: timetable{}, Now: func() time.Time { return now }}
	app := build(t, "journey", env).(*journey)

	// The dentist (the first event with an address) is in 40 minutes, to
	// be there by 35: the U5s leaving in 12 and 22 make it, as did the
	// one in 2. The last is under half an hour off, so it is time.
	list := func(a *journey) string {
		_, deps, _ := a.options()
		var got []string
		for _, d := range deps {
			got = append(got, d.line+" "+d.mins)
		}
		return strings.Join(got, ", ")
	}
	if got := list(app); got != "U5 2, U5 12, U5 22" || StatusOf(app) != Urgent {
		t.Errorf("at first: %s, status %d", got, StatusOf(app))
	}
	f := canvas.New(64, 64)
	app.Step(0.05, f)
	snapshot(t, "journey", f)
	if lit(f) == 0 {
		t.Error("nothing drawn")
	}
	env.Overlay = true
	f.Fill(0x0000FF)
	build(t, "journey", env).Step(0.05, f)
	snapshot(t, "journey-overlay", f)
	if f.Pix[0] != 0x0000FF || f.Pix[63*64] == 0x0000FF {
		t.Error("the overlay is not a strip along the bottom")
	}
	env.Overlay = false

	// Told to appear later, it waits.
	make := func(settings string) *journey {
		t.Helper()
		make, err := Parse("journey", []byte(required["journey"]+"\n"+settings))
		if err != nil {
			t.Fatal(err)
		}
		return make(env).(*journey)
	}
	if late := make("before: 20m"); StatusOf(late) != Hidden {
		t.Error("shown 22 minutes before the last connection, told 20")
	}
	now = testNow.Add(3 * time.Minute)
	if late := make("before: 20m"); StatusOf(late) != Urgent {
		t.Error("not shown 19 minutes before the last connection, told 20")
	}
	// With no need to be early the U5 in 22 is the last, and the one in
	// 2 has gone.
	if got := list(make("early: 0s")); got != "U5 9, U5 19" {
		t.Errorf("3 minutes on: %s", got)
	}

	// Once nothing arrives in time, the next one is shown in red.
	now = testNow.Add(25 * time.Minute)
	_, deps, due := app.options()
	if len(deps) != 1 || deps[0].line != "M4" || deps[0].mins != "6" || deps[0].ink != lateRed || !due {
		t.Errorf("too late: %+v, due %v", deps, due)
	}

	// After it starts the next event is dinner, which has no address.
	now = testNow.Add(41 * time.Minute)
	if StatusOf(app) != Hidden {
		t.Error("still showing after the event started")
	}
	app.Step(0.05, f)

	for _, bad := range []string{"calendar: calendar.home", "from: Home Street 1", required["journey"] + "\nbefore: -1m"} {
		if _, err := Parse("journey", []byte(bad)); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestTodo(t *testing.T) {
	h := newHouse()
	now := testNow
	env := Env{W: 64, H: 64, Hass: h, Now: func() time.Time { return now }}
	app := build(t, "todo", env).(*todo)

	list := func() string {
		var got []string
		for _, it := range app.today() {
			s := it.summary
			if it.overdue {
				s += "!"
			}
			got = append(got, s)
		}
		return strings.Join(got, ", ")
	}
	if got := list(); got != "Water the plants!, Call the landlord about the heating!, Buy milk, Pay rent" {
		t.Errorf("today: %s", got)
	}
	if StatusOf(app) != Normal {
		t.Error("not shown with things to do")
	}

	f := canvas.New(64, 64)
	app.Step(0.05, f)
	snapshot(t, "todo", f)
	if f.Pix[(canvas.SmallH+3)*64] != overdueRed {
		t.Error("the first item is not marked overdue")
	}
	first := slices.Clone(f.Pix)

	// Four items do not fit on 64x32: the page turns.
	small := build(t, "todo", Env{W: 64, H: 32, Hass: h, Now: env.Now})
	f = canvas.New(64, 32)
	small.Step(0.05, f)
	snapshot(t, "todo-64x32", f)
	page := slices.Clone(f.Pix)
	small.Step(listPage, f)
	snapshot(t, "todo-64x32-next", f)
	if slices.Equal(page, f.Pix) {
		t.Error("the page did not turn")
	}
	f = canvas.New(64, 64)
	app.Step(listPage, f)
	if f.Pix[64*64-2] != 0 {
		t.Error("everything fits on 64x64, but there are page dots")
	}

	// The landlord does not fit on two lines: the second scrolls, and the
	// first and the mark stay put.
	const top, landlord = canvas.SmallH + 3, canvas.SmallH + 3 + 2*canvas.SmallH + 1
	lines := func(f *canvas.Frame, from, n int) []uint32 {
		return slices.Clone(f.Pix[from*64 : (from+n*canvas.SmallH)*64])
	}
	if !slices.Equal(lines(f, top, 3), first[top*64:(top+3*canvas.SmallH)*64]) {
		t.Error("the rows above the scrolling line moved")
	}
	before := lines(f, landlord+canvas.SmallH, 1)
	app.Step(1, f)
	after := lines(f, landlord+canvas.SmallH, 1)
	if slices.Equal(before, after) {
		t.Error("the long item did not scroll")
	}
	for y := range canvas.SmallH - 1 {
		if after[y*64] != overdueRed || after[y*64+1] != 0 || after[y*64+2] != 0 {
			t.Fatal("the scrolling text ran over the mark")
		}
	}

	// The clock in the heading keeps the time.
	heading := lines(f, 0, 1)
	now = now.Add(time.Minute)
	app.Step(0, f)
	if slices.Equal(heading, lines(f, 0, 1)) {
		t.Error("the clock did not move on")
	}
	now = testNow

	// Late at night the rent is overdue too.
	now = testNow.Add(8 * time.Hour)
	if got := list(); got != "Water the plants!, Call the landlord about the heating!, Pay rent!, Buy milk" {
		t.Errorf("at night: %s", got)
	}

	empty := build(t, "todo", Env{W: 64, H: 64, Hass: &house{}, Now: env.Now})
	if StatusOf(empty) != Hidden {
		t.Error("shown with nothing to do")
	}
	if _, err := Parse("todo", nil); err == nil {
		t.Error("a to-do screen without a list")
	}
}
