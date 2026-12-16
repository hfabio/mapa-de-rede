// mkicon gera os arquivos de ícone usados no empacotamento:
//
//	go run ./cmd/mkicon <pasta>
//
// cria <pasta>/icon.png (512 px), <pasta>/icon.ico e <pasta>/AppIcon.iconset/ (para o iconutil do macOS).
package main

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"

	"github.com/hfabio/mapa-de-rede/internal/icon"
)

// appIcon: o desenho de rede em branco sobre um quadrado arredondado azul escuro,
// para ícones de aplicativo (Dock, Finder, Explorer), onde o fundo pode ser qualquer um.
func appIcon(size int) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	bg := color.NRGBA{0x17, 0x1b, 0x21, 255}
	r := float64(size) * 0.22
	pad := float64(size) * 0.06
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if insideRoundRect(float64(x)+0.5, float64(y)+0.5, pad, float64(size)-pad, r) {
				img.SetNRGBA(x, y, bg)
			}
		}
	}
	inner := int(float64(size) * 0.58)
	glyph := icon.Draw(inner, false)
	off := (size - inner) / 2
	draw.Draw(img, image.Rect(off, off+size/40, off+inner, off+inner+size/40), glyph, image.Point{}, draw.Over)
	return img
}

func insideRoundRect(x, y, lo, hi, r float64) bool {
	if x < lo || x > hi || y < lo || y > hi {
		return false
	}
	cx := clamp(x, lo+r, hi-r)
	cy := clamp(y, lo+r, hi-r)
	return (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r
}

func clamp(v, a, b float64) float64 {
	if v < a {
		return a
	}
	if v > b {
		return b
	}
	return v
}

func writePNG(path string, img image.Image) {
	f, err := os.Create(path)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		panic(err)
	}
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "uso: mkicon <pasta>")
		os.Exit(2)
	}
	dir := os.Args[1]
	set := filepath.Join(dir, "AppIcon.iconset")
	if err := os.MkdirAll(set, 0o755); err != nil {
		panic(err)
	}
	writePNG(filepath.Join(dir, "icon.png"), appIcon(512))
	for _, s := range []int{16, 32, 128, 256, 512} {
		writePNG(filepath.Join(set, fmt.Sprintf("icon_%dx%d.png", s, s)), appIcon(s))
		writePNG(filepath.Join(set, fmt.Sprintf("icon_%dx%d@2x.png", s, s)), appIcon(s*2))
	}
	if err := os.WriteFile(filepath.Join(dir, "icon.ico"), icon.ICO(16, 24, 32, 48, 64, 128), 0o644); err != nil {
		panic(err)
	}
}
