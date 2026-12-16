// Package icon desenha o ícone do app (uma pequena rede: nós ligados por linhas)
// e o codifica em PNG e ICO, sem arquivos de imagem no repositório.
package icon

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
)

// Posições em coordenadas 0..1: três nós ligados em triângulo, o símbolo
// clássico de rede, que continua legível em 16 px.
var nodes = [][2]float64{{0.50, 0.19}, {0.17, 0.79}, {0.83, 0.79}}
var edges = [][2]int{{0, 1}, {0, 2}, {1, 2}}

// Draw desenha o ícone em size×size. template=true gera preto com transparência
// (o macOS recolore para o tema claro/escuro da barra de menus).
func Draw(size int, template bool) *image.NRGBA {
	const ss = 4 // supersampling para bordas suaves
	n := size * ss
	cov := make([]float64, n*n)
	scale := float64(n)
	lineW := math.Max(1.6*ss, float64(n)*0.085)
	nodeR := float64(n) * 0.155

	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			inside := false
			for _, nd := range nodes {
				dx, dy := px-nd[0]*scale, py-nd[1]*scale
				if dx*dx+dy*dy <= nodeR*nodeR {
					inside = true
					break
				}
			}
			if !inside {
				for _, e := range edges {
					a, b := nodes[e[0]], nodes[e[1]]
					if distToSegment(px, py, a[0]*scale, a[1]*scale, b[0]*scale, b[1]*scale) <= lineW/2 {
						inside = true
						break
					}
				}
			}
			if inside {
				cov[y*n+x] = 1
			}
		}
	}

	var fg color.NRGBA
	if template {
		fg = color.NRGBA{0, 0, 0, 255}
	} else {
		fg = color.NRGBA{0x33, 0x8c, 0xed, 255} // azul do app
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			sum := 0.0
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					sum += cov[(y*ss+sy)*n+x*ss+sx]
				}
			}
			a := sum / (ss * ss)
			if a > 0 {
				c := fg
				c.A = uint8(math.Round(a * 255))
				img.SetNRGBA(x, y, c)
			}
		}
	}
	return img
}

func distToSegment(px, py, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	t := ((px-ax)*dx + (py-ay)*dy) / (dx*dx + dy*dy)
	t = math.Max(0, math.Min(1, t))
	cx, cy := ax+t*dx, ay+t*dy
	return math.Hypot(px-cx, py-cy)
}

// PNG devolve o ícone em PNG.
func PNG(size int, template bool) []byte {
	var b bytes.Buffer
	_ = png.Encode(&b, Draw(size, template))
	return b.Bytes()
}

// ICO devolve um .ico (bitmaps de 32 bits, sem PNG embutido, que o Windows carrega
// em qualquer versão) com os tamanhos pedidos.
func ICO(sizes ...int) []byte {
	type entry struct {
		size int
		data []byte
	}
	var entries []entry
	for _, s := range sizes {
		entries = append(entries, entry{s, bmpDIB(Draw(s, false))})
	}
	var b bytes.Buffer
	le := binary.LittleEndian
	_ = binary.Write(&b, le, [3]uint16{0, 1, uint16(len(entries))}) // reservado, tipo=ícone, quantidade
	offset := 6 + 16*len(entries)
	for _, e := range entries {
		dim := byte(e.size)
		if e.size >= 256 {
			dim = 0
		}
		b.Write([]byte{dim, dim, 0, 0})
		_ = binary.Write(&b, le, uint16(1))  // planos
		_ = binary.Write(&b, le, uint16(32)) // bits por pixel
		_ = binary.Write(&b, le, uint32(len(e.data)))
		_ = binary.Write(&b, le, uint32(offset))
		offset += len(e.data)
	}
	for _, e := range entries {
		b.Write(e.data)
	}
	return b.Bytes()
}

// bmpDIB: BITMAPINFOHEADER + pixels BGRA de baixo para cima + máscara AND (toda zero).
func bmpDIB(img *image.NRGBA) []byte {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	var b bytes.Buffer
	le := binary.LittleEndian
	maskStride := ((w + 31) / 32) * 4
	_ = binary.Write(&b, le, struct {
		Size                         uint32
		Width, Height                int32
		Planes, BitCount             uint16
		Compression, SizeImage       uint32
		XPels, YPels, ClrUsed, ClrIm int32
	}{40, int32(w), int32(h * 2), 1, 32, 0, uint32(w*h*4 + maskStride*h), 0, 0, 0, 0})
	for y := h - 1; y >= 0; y-- {
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(x, y)
			b.Write([]byte{c.B, c.G, c.R, c.A})
		}
	}
	b.Write(make([]byte, maskStride*h))
	return b.Bytes()
}
