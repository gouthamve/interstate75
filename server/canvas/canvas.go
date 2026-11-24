// Package canvas is what apps draw on: one 0x00RRGGBB word per pixel.
package canvas

import (
	"image"
	"image/color"

	"golang.org/x/image/draw"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

type Frame struct {
	W, H int
	Pix  []uint32 // row by row
}

func New(w, h int) *Frame {
	return &Frame{W: w, H: h, Pix: make([]uint32, w*h)}
}

func RGB(r, g, b uint8) uint32 {
	return uint32(r)<<16 | uint32(g)<<8 | uint32(b)
}

func (f *Frame) Fill(c uint32) {
	for i := range f.Pix {
		f.Pix[i] = c
	}
}

// Set ignores points outside the frame.
func (f *Frame) Set(x, y int, c uint32) {
	if x >= 0 && x < f.W && y >= 0 && y < f.H {
		f.Pix[y*f.W+x] = c
	}
}

func (f *Frame) Rect(x, y, w, h int, c uint32) {
	for yy := max(y, 0); yy < min(y+h, f.H); yy++ {
		for xx := max(x, 0); xx < min(x+w, f.W); xx++ {
			f.Pix[yy*f.W+xx] = c
		}
	}
}

var face = basicfont.Face7x13

// Text sizes at scale 1; both grow with the integer scale.
const (
	CharW = 7
	CharH = 13
)

func TextWidth(s string, scale int) int {
	return len([]rune(s)) * CharW * scale
}

// Text draws s with its top-left corner at x, y. Each font pixel becomes a
// scale x scale block, so text stays crisp on the panel.
func (f *Frame) Text(x, y int, s string, c uint32, scale int) {
	for _, r := range s {
		dr, mask, maskp, _, ok := face.Glyph(fixed.P(0, face.Ascent), r)
		if ok {
			for gy := dr.Min.Y; gy < dr.Max.Y; gy++ {
				for gx := dr.Min.X; gx < dr.Max.X; gx++ {
					_, _, _, a := mask.At(maskp.X+gx-dr.Min.X, maskp.Y+gy-dr.Min.Y).RGBA()
					if a >= 0x8000 {
						f.Rect(x+gx*scale, y+gy*scale, scale, scale, c)
					}
				}
			}
		}
		x += CharW * scale
	}
}

// TextCentered draws s horizontally centred with its top edge at y.
func (f *Frame) TextCentered(y int, s string, c uint32, scale int) {
	f.Text((f.W-TextWidth(s, scale))/2, y, s, c, scale)
}

// Cover returns img scaled to fill a w x h frame, cropping what overflows.
// Transparent areas come out black.
func Cover(img image.Image, w, h int) *Frame {
	b := img.Bounds()
	// The largest centred part of the image with the frame's proportions.
	cw, ch := b.Dx(), b.Dx()*h/w
	if ch > b.Dy() {
		cw, ch = b.Dy()*w/h, b.Dy()
	}
	cw, ch = max(cw, 1), max(ch, 1)
	x0, y0 := b.Min.X+(b.Dx()-cw)/2, b.Min.Y+(b.Dy()-ch)/2
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.Black), image.Point{}, draw.Src)
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, image.Rect(x0, y0, x0+cw, y0+ch), draw.Over, nil)
	f := New(w, h)
	for i := range f.Pix {
		f.Pix[i] = RGB(dst.Pix[i*4], dst.Pix[i*4+1], dst.Pix[i*4+2])
	}
	return f
}

// Pack565 converts the frame to RGB565, reusing dst when it is big enough.
func (f *Frame) Pack565(dst []uint16) []uint16 {
	if cap(dst) < len(f.Pix) {
		dst = make([]uint16, len(f.Pix))
	}
	dst = dst[:len(f.Pix)]
	for i, c := range f.Pix {
		dst[i] = uint16(c>>8&0xF800 | c>>5&0x07E0 | c>>3&0x001F)
	}
	return dst
}
