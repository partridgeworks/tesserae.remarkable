package frame

import (
	"bytes"
	"image/png"
	"testing"
)

func TestDecodeGray4NibbleOrder(t *testing.T) {
	// 8x1: pixels 0,15,8,7,1,14,2,13
	data := []byte{0x0f, 0x87, 0x1e, 0x2d}
	img, err := DecodeGray4(data, 8, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []uint8{0, 255, 136, 119, 17, 238, 34, 221}
	for i, v := range want {
		if img.Pix[i] != v {
			t.Fatalf("pixel %d = %d, want %d", i, img.Pix[i], v)
		}
	}
}

func TestDecodeGray4RejectsWrongLength(t *testing.T) {
	if _, err := DecodeGray4(make([]byte, 5), 8, 1); err == nil {
		t.Fatal("expected a length error")
	}
}

func TestDecodeGray2AndMono(t *testing.T) {
	g, err := DecodeGray2([]byte{0b00011011, 0b11100100}, 8, 1)
	if err != nil {
		t.Fatal(err)
	}
	wantG := []uint8{0, 85, 170, 255, 255, 170, 85, 0}
	for i, v := range wantG {
		if g.Pix[i] != v {
			t.Fatalf("gray2 pixel %d = %d, want %d", i, g.Pix[i], v)
		}
	}
	m, err := DecodeMono([]byte{0b10000001}, 8, 1)
	if err != nil {
		t.Fatal(err)
	}
	if m.Pix[0] != 255 || m.Pix[1] != 0 || m.Pix[7] != 255 {
		t.Fatalf("mono pixels wrong: %v", m.Pix)
	}
}

func TestDecodeSpectraPalette(t *testing.T) {
	img, err := DecodeSpectra([]byte{0x01, 0x23, 0x56, 0x44}, 8, 1)
	if err != nil {
		t.Fatal(err)
	}
	if c := img.NRGBAAt(0, 0); c.R != 0 || c.G != 0 || c.B != 0 {
		t.Fatalf("index 0 should be black: %v", c)
	}
	if c := img.NRGBAAt(3, 0); c.R != 255 || c.G != 0 {
		t.Fatalf("index 3 should be red: %v", c)
	}
	if c := img.NRGBAAt(6, 0); c.R != 255 || c.G != 255 || c.B != 255 {
		t.Fatalf("reserved index should render white: %v", c)
	}
}

func TestDecodeBinPrefersRendererIDThenByteCount(t *testing.T) {
	data := make([]byte, 8*2/2)
	if _, kind, err := DecodeBin(data, 8, 2, "esp32_gray_bin__rm2"); err != nil || kind != KindGray4 {
		t.Fatalf("renderer id should select gray4: %v %v", kind, err)
	}
	if _, kind, err := DecodeBin(data, 8, 2, "esp32_bin__rm2"); err != nil || kind != KindSpectra {
		t.Fatalf("renderer id should select spectra: %v %v", kind, err)
	}
	if _, kind, err := DecodeBin(make([]byte, 2), 8, 2, ""); err != nil || kind != KindMono {
		t.Fatalf("byte count should select mono: %v %v", kind, err)
	}
	if _, _, err := DecodeBin(make([]byte, 3), 8, 2, ""); err == nil {
		t.Fatal("expected an unknown layout error")
	}
}

func TestDecodeBinAcceptsTheReMarkablePanel(t *testing.T) {
	// 1404 is divisible by 4 but not by 8: fine for 4-bpp, not for mono.
	data := make([]byte, 1404*1872/2)
	img, kind, err := DecodeBin(data, 1404, 1872, "esp32_gray_bin__rm2")
	if err != nil || kind != KindGray4 || img.Bounds().Dx() != 1404 {
		t.Fatalf("gray4 at 1404x1872 should decode: %v %v", kind, err)
	}
	if _, err := DecodeMono(make([]byte, 1404*1872/8), 1404, 1872); err == nil {
		t.Fatal("mono needs a width that is a multiple of 8")
	}
}

func TestValidateImage(t *testing.T) {
	img, _ := DecodeGray4(make([]byte, 8), 8, 2)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	format, w, h, err := ValidateImage(buf.Bytes())
	if err != nil || format != "png" || w != 8 || h != 2 {
		t.Fatalf("unexpected: %s %dx%d %v", format, w, h, err)
	}
	if _, _, _, err := ValidateImage([]byte("<html>")); err == nil {
		t.Fatal("HTML should not validate as an image")
	}
}
