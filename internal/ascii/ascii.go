// Package ascii draws dish photos as coloured ASCII art, for the page's hidden Informatiker mode
// (see photos.ASCIISuffix). The drawing itself is done by ascii-image-converter; this package
// prepares the photo for it and brings its picture to the size of the photo it stands for.
//
// Each character takes the colour of the part of the photo it stands for, and its density
// that part's brightness. Before that, the photo's colours are made stronger and its dark parts
// lighter: otherwise dark food (a steak, say) turns into faint characters on the dark
// background, and the colours of small parts, averaged over a character, turn brown.
//
// ascii-image-converter only colours its characters when it believes it writes to a terminal
// with 24-bit colour, which it decides once, at start, from the environment: the server must
// run with COLORTERM=truecolor (the Dockerfile sets it). Works tells whether it does.
package ascii

import (
	_ "embed"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sync"

	aic "github.com/TheZoraiz/ascii-image-converter/aic_package"
	"github.com/disintegration/imaging"
	"golang.org/x/image/draw"

	"mensaplan/internal/photos"
)

// The font: Hack Bold, whose strokes carry more of a character's colour than the regular
// weight. Licence: Hack-LICENSE.md.
//
//go:embed Hack-Bold.ttf
var font []byte

// How the photos are drawn. ascii-image-converter draws every character 14 pixels wide and 28
// high; the picture is then scaled down to the photo's width, so the number of characters
// across sets their size: about 7.5 pixels wide on the large photo, 9 on the thumbnail.
const (
	largeColumns = 110      // across the large photo; the rows follow from its shape
	thumbColumns = 18       // across the thumbnail, a square of thumbColumns x thumbColumns/2
	chars        = "=+*#%@" // from dark to light; no space or dot, so every part has a colour
	saturation   = 60       // percent more colour
	contrast     = 10       // percent more contrast
	gamma        = 1.5      // over 1 lightens the dark parts more than the light ones
)

// background is the colour behind the characters, a terminal's dark grey (red, green, blue
// and, as ascii-image-converter takes it, opacity in percent).
var background = [4]int{13, 17, 23, 100}

// mu keeps drawings one at a time: ascii-image-converter keeps its settings in global
// variables.
var mu sync.Mutex

// Draw reads the JPEG at src, the thumbnail or (large) the large photo, draws it as ASCII art
// and writes that to dst as a PNG of the same width. It works in a temporary folder next to
// dst, which it removes again.
func Draw(src, dst string, large bool) error {
	photo, err := imaging.Open(src)
	if err != nil {
		return err
	}
	photo = imaging.AdjustSaturation(photo, saturation)
	photo = imaging.AdjustContrast(photo, contrast)
	photo = imaging.AdjustGamma(photo, gamma)

	// ascii-image-converter reads the photo and the font from files and writes its picture to
	// a folder, as <name>-ascii-art.png. Named *.tmp, photos.Handler.Prune removes the folder
	// should it stay behind after a crash.
	tmp, err := os.MkdirTemp(filepath.Dir(dst), "ascii-*.tmp")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	in := filepath.Join(tmp, "photo.png")
	if err := imaging.Save(photo, in); err != nil {
		return err
	}
	fontPath := filepath.Join(tmp, "font.ttf")
	if err := os.WriteFile(fontPath, font, 0o644); err != nil {
		return err
	}

	flags := aic.DefaultFlags()
	flags.Colored = true
	flags.CustomMap = chars
	flags.FontFilePath = fontPath
	flags.SaveBackgroundColor = background
	flags.SaveImagePath = tmp
	flags.OnlySave = true // else it prints the whole picture to stdout
	width := photos.Size
	if large {
		flags.Width = largeColumns
		width = min(photo.Bounds().Dx(), photos.LargeWidth)
	} else {
		flags.Dimensions = []int{thumbColumns, thumbColumns / 2}
	}
	mu.Lock()
	_, err = aic.Convert(in, flags)
	mu.Unlock()
	if err != nil {
		return fmt.Errorf("drawing %s: %w", src, err)
	}

	art, err := imaging.Open(filepath.Join(tmp, "photo-ascii-art.png"))
	if err != nil {
		return err
	}
	b := art.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, width, (b.Dy()*width+b.Dx()/2)/b.Dx()))
	draw.CatmullRom.Scale(out, out.Bounds(), art, b, draw.Src, nil)
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	if err := png.Encode(f, out); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Works reports whether Draw can draw in colour here: it draws a small picture in a temporary
// folder in dir and returns the reason if it can't, usually that COLORTERM=truecolor is not
// set.
func Works(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(dir, "ascii-check-*.tmp")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for i := range img.Pix {
		img.Pix[i] = 0x80
	}
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	src := filepath.Join(dir, "check.jpg")
	if err := imaging.Save(img, src); err != nil {
		return err
	}
	if err := Draw(src, filepath.Join(dir, "check.png"), false); err != nil {
		return errors.Join(err, errors.New("ASCII art needs COLORTERM=truecolor in the environment"))
	}
	return nil
}
