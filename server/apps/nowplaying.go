package apps

import (
	"errors"
	"image"

	"github.com/gouthamve/interstate75/server/canvas"
)

type nowPlayingSettings struct {
	Entity string `yaml:"entity"` // a Home Assistant media player
	Text   *bool  `yaml:"text"`   // title and artist over the art; on if left out
}

func (s nowPlayingSettings) Check() error {
	if s.Entity == "" {
		return errors.New("entity is missing: give a media player, such as media_player.living_room")
	}
	return nil
}

// nowPlaying shows the album art of what a media player is playing, with
// the title and artist along the bottom. It has nothing to show unless
// something is playing.
type nowPlaying struct {
	env    Env
	entity string
	text   bool
	source image.Image   // the art that cover was made from
	cover  *canvas.Frame // nil when there is no art
}

func newNowPlaying(env Env, s nowPlayingSettings) App {
	return &nowPlaying{env: env, entity: s.Entity, text: s.Text == nil || *s.Text}
}

func (n *nowPlaying) Status() Status {
	if e, ok := n.env.Hass.Entity(n.entity); ok && e.State == "playing" {
		return Normal
	}
	return Hidden
}

func (n *nowPlaying) Step(_ float64, f *canvas.Frame) {
	e, _ := n.env.Hass.Entity(n.entity)
	title, artist := e.Text("media_title"), e.Text("media_artist")
	now := n.env.now()
	if n.env.Overlay {
		if artist != "" {
			title += " - " + artist
		}
		Banner(f, title, 0xFFFFFF, now)
		return
	}

	// While the next track's art is on its way the last one stays up.
	if art := n.env.Hass.Image(e.Text("entity_picture")); art != nil && art != n.source {
		n.source, n.cover = art, canvas.Cover(art, f.W, f.H)
	} else if e.Text("entity_picture") == "" {
		n.source, n.cover = nil, nil
	}
	if n.cover == nil {
		f.Fill(0)
		if artist != "" {
			title += " - " + artist
		}
		if title == "" {
			title = "NOT PLAYING"
		}
		paragraph(f, 0, f.H, title, canvas.RGB(200, 200, 200))
		return
	}
	copy(f.Pix, n.cover.Pix)
	if !n.text || title == "" {
		return
	}
	lines := []string{title}
	if artist != "" && f.H >= 48 {
		lines = append(lines, artist)
	}
	top := f.H - len(lines)*canvas.SmallH - 2
	f.Dim(0, top, f.W, f.H-top, 70)
	for i, l := range lines {
		colour := uint32(0xFFFFFF)
		if i > 0 {
			colour = canvas.RGB(190, 190, 190)
		}
		line(f, top+2+i*canvas.SmallH, l, colour, now)
	}
}
