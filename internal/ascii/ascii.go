// Package ascii draws dish photos as coloured ASCII art, for the page's hidden Informatiker mode
// (see photos.ASCIISuffix).
//
// The photo is scaled down to one pixel per character. Each character then takes that pixel's
// colour, and its brightness picks how dense a character it is, from = to @. The characters
// are drawn in cells of 14 by 28 pixels, and the picture is scaled down to the width of the
// photo it stands for.
//
// Before that, the photo's colours are made stronger and its dark parts lighter: otherwise dark
// food (a steak, say) turns into faint characters on the dark background, and the colours of
// small parts, averaged over a character, turn brown.
package ascii

import (
	_ "embed"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"os"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	"mensaplan/internal/photos"
)

// The font: Hack Bold, whose strokes carry more of a character's colour than the regular
// weight. Licence: Hack-LICENSE.md.
//
//go:embed Hack-Bold.ttf
var hackBold []byte

var hack = func() *opentype.Font {
	f, err := opentype.Parse(hackBold)
	if err != nil {
		panic(err) // the embedded font is known to be good
	}
	return f
}()

// How the photos are drawn. The number of characters across sets their size: as the picture
// is scaled down to the photo's width, about 7.5 pixels wide on the large photo and 9 on the
// thumbnail.
const (
	largeColumns = 110      // across the large photo; the rows follow from its shape
	thumbColumns = 18       // across the thumbnail, a square of thumbColumns x thumbColumns/2
	chars        = "=+*#%@" // from dark to light; no space or dot, so every part has a colour
	saturation   = 1.6      // times the colour
	contrast     = 1 / 0.9  // times the distance from the middle grey
	gamma        = 1.5      // over 1 lightens the dark parts more than the light ones

	cellWidth  = 14 // pixels per character, before scaling down
	cellHeight = 28 // twice as high as wide, like a terminal's characters
	fontSize   = 21 // pixels
	margin     = 5  // pixels around the characters
)

// background is the colour behind the characters, a terminal's dark grey.
var background = color.RGBA{13, 17, 23, 255}

// lanczos is the Lanczos filter with a = 3, which keeps small parts' colours sharper than
// Catmull-Rom when the photo shrinks to a pixel per character.
var lanczos = &xdraw.Kernel{Support: 3, At: func(x float64) float64 {
	if x == 0 {
		return 1
	}
	if x <= -3 || x >= 3 {
		return 0
	}
	px := math.Pi * x
	return 3 * math.Sin(px) * math.Sin(px/3) / (px * px)
}}

// Draw reads the JPEG at src, the thumbnail or (large) the large photo, draws it as ASCII art
// and writes that to dst as a PNG of the same width.
func Draw(src, dst string, large bool) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	photo, err := jpeg.Decode(f)
	f.Close()
	if err != nil {
		return fmt.Errorf("reading %s: %w", src, err)
	}

	b := photo.Bounds()
	columns, rows, width := thumbColumns, thumbColumns/2, photos.Size
	if large {
		columns = largeColumns
		rows = max(1, int(float64(columns)*float64(b.Dy())/float64(b.Dx())/2))
		width = min(b.Dx(), photos.LargeWidth)
	}
	full := image.NewNRGBA(b)
	draw.Draw(full, b, photo, b.Min, draw.Src)
	brighten(full)
	small := image.NewNRGBA(image.Rect(0, 0, columns, rows))
	lanczos.Scale(small, small.Bounds(), full, b, xdraw.Src, nil)

	art, err := render(small)
	if err != nil {
		return err
	}
	ab := art.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, width, (ab.Dy()*width+ab.Dx()/2)/ab.Dx()))
	xdraw.CatmullRom.Scale(out, out.Bounds(), art, ab, xdraw.Src, nil)

	g, err := os.Create(dst)
	if err != nil {
		return err
	}
	if err := png.Encode(g, out); err != nil {
		g.Close()
		return err
	}
	return g.Close()
}

// brighten makes img's colours stronger and its dark parts lighter, in place.
func brighten(img *image.NRGBA) {
	var lut [256]uint8 // contrast, then gamma
	for i := range lut {
		v := toByte(((float64(i)/255-0.5)*contrast + 0.5) * 255)
		lut[i] = toByte(math.Pow(float64(v)/255, 1/gamma) * 255)
	}
	for i := 0; i < len(img.Pix); i += 4 {
		p := img.Pix[i : i+3 : i+3]
		h, s, l := toHSL(p[0], p[1], p[2])
		r, g, b := fromHSL(h, min(s*saturation, 1), l)
		p[0], p[1], p[2] = lut[r], lut[g], lut[b]
	}
}

// render draws a character for each pixel of small, in its colour.
func render(small *image.NRGBA) (*image.RGBA, error) {
	face, err := opentype.NewFace(hack, &opentype.FaceOptions{Size: fontSize, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		return nil, err
	}
	defer face.Close()
	// Each character's shape, cut out once. The baseline stands a font size below the cell's
	// top.
	type glyph struct {
		rect image.Rectangle // from the cell's top left corner
		mask *image.Alpha
	}
	var glyphs []glyph
	for _, c := range chars {
		dr, mask, mp, _, ok := face.Glyph(fixed.P(0, fontSize), c)
		if !ok {
			return nil, fmt.Errorf("the font has no %q", c)
		}
		own := image.NewAlpha(dr)
		draw.Draw(own, dr, mask, mp, draw.Src) // the face reuses its mask
		glyphs = append(glyphs, glyph{dr, own})
	}

	sb := small.Bounds()
	art := image.NewRGBA(image.Rect(0, 0, sb.Dx()*cellWidth+2*margin, sb.Dy()*cellHeight+2*margin))
	draw.Draw(art, art.Bounds(), image.NewUniform(background), image.Point{}, draw.Src)
	for y := range sb.Dy() {
		for x := range sb.Dx() {
			c := small.NRGBAAt(sb.Min.X+x, sb.Min.Y+y)
			gray := color.GrayModel.Convert(c).(color.Gray).Y
			g := glyphs[min(int(gray)*len(glyphs)/255, len(glyphs)-1)]
			at := image.Pt(margin+x*cellWidth, margin+y*cellHeight)
			draw.DrawMask(art, g.rect.Add(at), image.NewUniform(color.RGBA{c.R, c.G, c.B, 255}),
				image.Point{}, g.mask, g.rect.Min, draw.Over)
		}
	}
	return art, nil
}

func toByte(v float64) uint8 {
	return uint8(min(max(math.Round(v), 0), 255))
}

// toHSL is the hue, saturation and lightness of a colour, each from 0 to 1.
func toHSL(r8, g8, b8 uint8) (h, s, l float64) {
	r, g, b := float64(r8)/255, float64(g8)/255, float64(b8)/255
	hi, lo := max(r, g, b), min(r, g, b)
	l = (hi + lo) / 2
	d := hi - lo
	if d == 0 {
		return 0, 0, l
	}
	if l < 0.5 {
		s = d / (hi + lo)
	} else {
		s = d / (2 - hi - lo)
	}
	switch hi {
	case r:
		h = (g - b) / d
		if g < b {
			h += 6
		}
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	return h / 6, s, l
}

// fromHSL is toHSL backwards.
func fromHSL(h, s, l float64) (r, g, b uint8) {
	if s == 0 {
		v := toByte(l * 255)
		return v, v, v
	}
	var q float64
	if l < 0.5 {
		q = l * (1 + s)
	} else {
		q = l + s - l*s
	}
	p := 2*l - q
	channel := func(t float64) uint8 {
		t -= math.Floor(t)
		switch {
		case t < 1.0/6:
			return toByte((p + (q-p)*6*t) * 255)
		case t < 1.0/2:
			return toByte(q * 255)
		case t < 2.0/3:
			return toByte((p + (q-p)*(2.0/3-t)*6) * 255)
		}
		return toByte(p * 255)
	}
	return channel(h + 1.0/3), channel(h), channel(h - 1.0/3)
}
