package apps

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/gif"
	_ "image/jpeg" // decoders for uploads
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/gouthamve/interstate75/server/canvas"
)

const (
	MaxUpload = 64 << 20 // bytes accepted for one GIF or picture
	MaxPics   = 500
	maxFrames = 1500       // longer animations have frames dropped evenly
	maxSource = 40_000_000 // pixels in one uploaded image
	storedMax = 512        // pictures are kept at most this many pixels a side
)

type animFrame struct {
	frame *canvas.Frame
	delay float64 // seconds
}

func animPath(dir string) string { return filepath.Join(dir, "anim") }

// SaveAnim checks that data is a GIF or still image and stores it as the
// panel's animation.
func SaveAnim(dir string, data []byte) error {
	if _, err := decodeAnim(data, 8, 8); err != nil {
		return err
	}
	return writeFile(animPath(dir), data)
}

func checkSize(data []byte) error {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return errors.New("not an image this server can read (GIF, PNG, JPEG, WebP, BMP)")
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width*cfg.Height > maxSource {
		return fmt.Errorf("image is %dx%d; too large", cfg.Width, cfg.Height)
	}
	return nil
}

// decodeAnim turns a GIF (or any still image) into panel-sized frames.
func decodeAnim(data []byte, w, h int) ([]animFrame, error) {
	if err := checkSize(data); err != nil {
		return nil, err
	}
	g, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil || len(g.Image) == 0 {
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		return []animFrame{{canvas.Cover(orient(img, data), w, h), 1}}, nil
	}

	bounds := image.Rect(0, 0, g.Config.Width, g.Config.Height)
	if bounds.Empty() {
		bounds = g.Image[0].Bounds()
	}
	if bounds.Dx()*bounds.Dy()*len(g.Image) > 400*maxSource {
		return nil, errors.New("animation is too large")
	}
	// Frames are patches over the previous picture; build each whole one.
	screen := image.NewRGBA(bounds)
	keep := (len(g.Image) + maxFrames - 1) / maxFrames
	var frames []animFrame
	for i, patch := range g.Image {
		var before *image.RGBA
		if g.Disposal[i] == gif.DisposalPrevious {
			before = image.NewRGBA(bounds)
			copy(before.Pix, screen.Pix)
		}
		draw.Draw(screen, patch.Bounds(), patch, patch.Bounds().Min, draw.Over)
		delay := float64(g.Delay[i]) / 100
		if delay < 0.02 {
			delay = 0.1 // browsers treat very short delays as 100 ms; match them
		}
		if i%keep == 0 {
			frames = append(frames, animFrame{canvas.Cover(screen, w, h), delay})
		} else {
			frames[len(frames)-1].delay += delay
		}
		switch g.Disposal[i] {
		case gif.DisposalBackground:
			draw.Draw(screen, patch.Bounds(), image.Transparent, image.Point{}, draw.Src)
		case gif.DisposalPrevious:
			screen = before
		}
	}
	return frames, nil
}

var picName = regexp.MustCompile(`^\d{4,8}\.png$`)

func ValidPic(name string) bool { return picName.MatchString(name) }

func picsDir(dir string) string { return filepath.Join(dir, "pics") }

func PicPath(dir, name string) string { return filepath.Join(picsDir(dir), name) }

// PicNames lists the stored pictures in the order they are shown.
func PicNames(dir string) []string {
	entries, _ := os.ReadDir(picsDir(dir))
	names := []string{}
	for _, e := range entries {
		if ValidPic(e.Name()) {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	return names
}

var ErrFull = errors.New("no room for more pictures")

// AddPic stores a picture after the existing ones, shrunk to a size any
// panel can use, and returns its name.
func AddPic(dir string, data []byte) (string, error) {
	if err := checkSize(data); err != nil {
		return "", err
	}
	names := PicNames(dir)
	if len(names) >= MaxPics {
		return "", ErrFull
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	img = orient(img, data)
	b := img.Bounds()
	if longest := max(b.Dx(), b.Dy()); longest > storedMax {
		small := image.NewRGBA(image.Rect(0, 0, max(1, b.Dx()*storedMax/longest), max(1, b.Dy()*storedMax/longest)))
		draw.CatmullRom.Scale(small, small.Bounds(), img, b, draw.Src, nil)
		img = small
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return "", err
	}
	number := 1
	if len(names) > 0 {
		fmt.Sscanf(names[len(names)-1], "%d", &number)
		number++
	}
	name := fmt.Sprintf("%04d.png", number)
	if err := os.MkdirAll(picsDir(dir), 0o755); err != nil {
		return "", err
	}
	return name, writeFile(PicPath(dir, name), out.Bytes())
}

// RemovePic removes one picture, or all of them when name is empty.
func RemovePic(dir, name string) {
	if name != "" {
		os.Remove(PicPath(dir, name))
		return
	}
	for _, n := range PicNames(dir) {
		os.Remove(PicPath(dir, n))
	}
}

func loadPic(dir, name string, w, h int) (*canvas.Frame, error) {
	file, err := os.Open(PicPath(dir, name))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	img, err := png.Decode(file)
	if err != nil {
		return nil, err
	}
	return canvas.Cover(img, w, h), nil
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", data, 0o644); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// orient turns a photo the way its camera says it was held. Go's JPEG
// decoder ignores that tag, and phone photos rely on it.
func orient(img image.Image, data []byte) image.Image {
	o := exifOrientation(data)
	if o < 2 || o > 8 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	swap := o >= 5
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	if swap {
		out = image.NewRGBA(image.Rect(0, 0, h, w))
	}
	for y := range h {
		for x := range w {
			var dx, dy int
			switch o {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			out.Set(dx, dy, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return out
}

// exifOrientation returns a JPEG's EXIF orientation (1-8), or 0 if it has none.
func exifOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 0
	}
	for p := 2; p+4 <= len(data) && data[p] == 0xFF; {
		marker, size := data[p+1], int(binary.BigEndian.Uint16(data[p+2:]))
		seg := data[p+4:]
		if size < 2 || size-2 > len(seg) {
			return 0
		}
		seg = seg[:size-2]
		if marker == 0xDA {
			return 0 // image data starts; no EXIF before it
		}
		if marker == 0xE1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			tiff := seg[6:]
			var order binary.ByteOrder = binary.BigEndian
			if tiff[0] == 'I' {
				order = binary.LittleEndian
			}
			ifd := int(order.Uint32(tiff[4:]))
			if ifd < 8 || ifd+2 > len(tiff) {
				return 0
			}
			count := int(order.Uint16(tiff[ifd:]))
			for i := range count {
				entry := ifd + 2 + i*12
				if entry+12 > len(tiff) {
					return 0
				}
				if order.Uint16(tiff[entry:]) == 0x0112 {
					return int(order.Uint16(tiff[entry+8:]))
				}
			}
			return 0
		}
		p += 2 + size
	}
	return 0
}
