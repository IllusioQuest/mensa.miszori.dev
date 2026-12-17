package ascii

import (
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"mensaplan/internal/photos"
)

func TestDraw(t *testing.T) {
	dir := t.TempDir()
	// A photo as the photo handler saves them, red on the left and green on the right.
	photo := func(name string, w, h int) string {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := range h {
			for x := range w {
				c := color.RGBA{200, 40, 30, 255}
				if x >= w/2 {
					c = color.RGBA{40, 180, 50, 255}
				}
				img.Set(x, y, c)
			}
		}
		path := filepath.Join(dir, name)
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := jpeg.Encode(f, img, nil); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for _, c := range []struct {
		name  string
		src   string
		large bool
		w, h  int
	}{
		{"thumbnail", photo("thumb.jpg", photos.Size, photos.Size), false, photos.Size, photos.Size},
		{"large", photo("large.jpg", photos.LargeWidth, photos.LargeWidth*2/3), true, photos.LargeWidth, 545},
		{"large, small photo", photo("small.jpg", 480, 270), true, 480, 0},
	} {
		dst := filepath.Join(dir, c.name+".png")
		if err := Draw(c.src, dst, c.large); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		f, err := os.Open(dst)
		if err != nil {
			t.Fatal(err)
		}
		art, err := png.Decode(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		b := art.Bounds()
		if b.Dx() != c.w || c.h != 0 && (b.Dy() < c.h-20 || b.Dy() > c.h+20) {
			t.Errorf("%s: drawn %dx%d, want %d wide (and about %d high)", c.name, b.Dx(), b.Dy(), c.w, c.h)
		}
		// The characters keep the photo's colours: reds on the left, greens on the right.
		var red, green int
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				r, g, bl, _ := art.At(x, y).RGBA()
				switch {
				case r>>8 > 120 && r > 2*g && r > 2*bl && x < b.Dx()/2:
					red++
				case g>>8 > 120 && g > 2*r && g > 2*bl && x >= b.Dx()/2:
					green++
				}
			}
		}
		if red == 0 || green == 0 {
			t.Errorf("%s: %d red and %d green pixels, want both", c.name, red, green)
		}
	}
}
