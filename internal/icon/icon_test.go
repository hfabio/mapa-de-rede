package icon

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"testing"
)

func TestPNG(t *testing.T) {
	img, err := png.Decode(bytes.NewReader(PNG(32, true)))
	if err != nil || img.Bounds().Dx() != 32 {
		t.Fatalf("PNG inválido: %v", err)
	}
}

func TestICO(t *testing.T) {
	b := ICO(16, 32)
	var hdr [3]uint16
	_ = binary.Read(bytes.NewReader(b), binary.LittleEndian, &hdr)
	if hdr[1] != 1 || hdr[2] != 2 {
		t.Fatalf("cabeçalho ICO errado: %v", hdr)
	}
	// primeira imagem: 16x16 a 32 bits
	if b[6] != 16 || b[7] != 16 || binary.LittleEndian.Uint16(b[12:]) != 32 {
		t.Errorf("entrada 16x16 errada")
	}
	size := binary.LittleEndian.Uint32(b[14:])
	off := binary.LittleEndian.Uint32(b[18:])
	if int(off+size) > len(b) || size != 40+16*16*4+4*16 {
		t.Errorf("tamanho/offset errados: size=%d off=%d len=%d", size, off, len(b))
	}
}
