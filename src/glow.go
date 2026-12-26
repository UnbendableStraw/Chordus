package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
	"strings"
)

// Sound Glow on a HomePod takes its colours from the artwork of what plays. Chordus
// sends each speaker a small picture made only of the colours it should glow in.

const (
	glowVoices = ""       // the colours of the tracks the speaker sings
	glowStrong = "strong" // the same, with more movement
	glowPlain  = "plain"  // the same, with nothing added to the sound for the light
	glowEye    = "eye"    // turret red for everybody
	glowOff    = "off"
)

func hexColor(s string) (color.RGBA, bool) {
	var r, g, b uint8
	if n, err := fmt.Sscanf(strings.TrimPrefix(s, "#"), "%02x%02x%02x", &r, &g, &b); n != 3 || err != nil {
		return color.RGBA{}, false
	}
	return color.RGBA{r, g, b, 255}, true
}

// vivid keeps the hue and makes it strong enough for LEDs, where pastels look white.
func vivid(c color.RGBA) color.RGBA {
	r, g, b := float64(c.R)/255, float64(c.G)/255, float64(c.B)/255
	hi, lo := max(r, g, b), min(r, g, b)
	if hi-lo < 0.02 {
		return c
	}
	f := func(v float64) uint8 { return uint8(math.Round(255 * math.Pow((v-lo)/(hi-lo), 0.9))) }
	return color.RGBA{f(r), f(g), f(b), 255}
}

// glowColors lists what a speaker should glow in.
func (sh *Show) glowColors(tracks []string) []color.RGBA {
	switch sh.Glow {
	case glowOff:
		return nil
	case glowEye:
		return []color.RGBA{{255, 24, 8, 255}, {255, 92, 0, 255}}
	}
	var out []color.RGBA
	for _, id := range tracks {
		if t := sh.track(id); t != nil && len(out) < 3 {
			if c, ok := hexColor(t.Color); ok {
				out = append(out, vivid(c))
			}
		}
	}
	return out
}

// chroma is how colourful a HomePod finds a colour (in CIELAB).
func chroma(c color.RGBA) float64 {
	lin := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	f := func(t float64) float64 {
		if t > 216.0/24389 {
			return math.Cbrt(t)
		}
		return (24389.0/27*t + 16) / 116
	}
	r, g, b := lin(c.R), lin(c.G), lin(c.B)
	x := f((0.4124*r + 0.3576*g + 0.1805*b) / 0.95047)
	y := f(0.2126*r + 0.7152*g + 0.0722*b)
	z := f((0.0193*r + 0.1192*g + 0.9505*b) / 1.08883)
	return math.Hypot(500*(x-y), 200*(y-z))
}

func dim(c color.RGBA, k float64) color.RGBA {
	f := func(v uint8) uint8 { return uint8(math.Round(float64(v) * k)) }
	return color.RGBA{f(c.R), f(c.G), f(c.B), 255}
}

// glowPalette picks the five colours a HomePod finds in the picture. The most colourful
// one becomes the patch of light that moves with the sound, the other four the glow
// around it. The patch gets up to twice as bright when it is loud, so it starts well below
// full strength, and what is around it stays dark enough for that to show. The five are
// far enough apart that none of them is taken for a blend of two others.
func glowPalette(cs []color.RGBA) [5]color.RGBA {
	const lit = 0.62
	first := cs[0]
	if chroma(first) < 12 { // grey: warm it a little, or any of the five could be the patch
		hi := max(first.R, first.G, first.B)
		first = color.RGBA{hi, uint8(float64(hi) * 0.86), uint8(float64(hi) * 0.62), 255}
	}
	out := [5]color.RGBA{dim(first, lit)}
	for i, k := range [4]float64{0.36, 0.23, 0.12, 0.03} {
		c := first
		if i < len(cs)-1 && i < 2 { // the other voices, dimmer
			c, k = cs[1+i], 0.34-0.08*float64(i)
		}
		for chroma(dim(c, k)) > 0.75*chroma(out[0]) {
			k *= 0.9
		}
		out[i+1] = dim(c, k)
	}
	return out
}

// glowJPEG paints the five colours as plain stripes, on the borders of the JPEG blocks so
// that nothing blurs into a sixth.
func glowJPEG(cs []color.RGBA) []byte {
	const n = 320
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	pal := glowPalette(cs)
	for y := range n {
		for x := range n {
			img.SetRGBA(x, y, pal[x*5/n])
		}
	}
	var b bytes.Buffer
	jpeg.Encode(&b, img, &jpeg.Options{Quality: 96})
	return b.Bytes()
}

// nowPlaying is what a speaker is told about its part. Call with the lock held.
func (p *Player) nowPlaying(id string) (sig string, lines []string) {
	title, album, secs := "Chordus", "Chordus", 0.0
	var cs []color.RGBA
	if p.show != nil {
		title, album, secs = p.show.Name, p.show.Name, float64(p.show.frames)/rate
		if c := p.show.Cast[id]; c != nil {
			cs = p.show.glowColors(c.Tracks)
			if len(c.Tracks) == 1 {
				if t := p.show.track(c.Tracks[0]); t != nil {
					title = t.Name
				}
			}
		} else if p.show.Glow != glowOff {
			cs = []color.RGBA{{255, 24, 8, 255}, {255, 92, 0, 255}}
		}
	}
	sig = fmt.Sprint(title, album, cs)
	art := ""
	if len(cs) > 0 {
		art = filepath.Join(p.tmp, fmt.Sprintf("glow-%016x.jpg", stableID(fmt.Sprint(cs))))
		if _, err := os.Stat(art); err != nil {
			if os.WriteFile(art, glowJPEG(cs), 0o600) != nil {
				art = ""
			}
		}
	}
	lines = []string{"CONTROLS=", "TITLE=" + oneLine(title), "ARTIST=Chordus", "ALBUM=" + oneLine(album),
		fmt.Sprintf("DURATION=%d", int(math.Ceil(secs))), fmt.Sprintf("ITEMID=%016x", stableID(id, sig)), "ARTWORKFILE=" + art, "ACTION=SENDMETA"}
	return
}
