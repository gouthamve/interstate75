package apps

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"testing"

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

// build makes the named app with no settings.
func build(t *testing.T, name string, env Env) App {
	t.Helper()
	make, err := Parse(name, nil)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return make(env)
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
