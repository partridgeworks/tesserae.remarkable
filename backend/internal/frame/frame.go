// Package frame turns the bytes Tesserae serves into images the tablet can
// show. PNG frames are validated and used as-is; packed .bin frames from the
// greyscale, mono and Spectra renderers are unpacked into an image.
package frame

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"

	_ "image/jpeg"

	_ "golang.org/x/image/bmp"
)

// Kind names the wire layout a frame was decoded from.
type Kind string

const (
	KindPNG     Kind = "png"
	KindGray4   Kind = "gray4"   // 4 bpp, 16 greys (esp32_gray_bin)
	KindGray2   Kind = "gray2"   // 2 bpp, 4 greys (esp32_gray2_bin)
	KindMono    Kind = "mono"    // 1 bpp (esp32_bw_bin)
	KindSpectra Kind = "spectra" // 4 bpp palette indices (esp32_bin)
)

// MaxImagePixels bounds the decoded size so a hostile frame cannot exhaust
// memory on the tablet.
const MaxImagePixels = 40_000_000

// ValidateImage checks that payload is a PNG, JPEG or BMP of sane size and
// returns its format and dimensions without decoding the pixels.
func ValidateImage(payload []byte) (format string, w, h int, err error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(payload))
	if err != nil {
		return "", 0, 0, fmt.Errorf("decode image header: %w", err)
	}
	if format != "png" && format != "jpeg" && format != "bmp" {
		return "", 0, 0, fmt.Errorf("unsupported image format %q", format)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 10000 || cfg.Height > 10000 || int64(cfg.Width)*int64(cfg.Height) > MaxImagePixels {
		return "", 0, 0, fmt.Errorf("unsafe image dimensions: %dx%d", cfg.Width, cfg.Height)
	}
	return format, cfg.Width, cfg.Height, nil
}

// DecodeGray4 unpacks a 4-bpp greyscale frame: width*height/2 bytes,
// row-major, high nibble = left pixel, 0x0 black to 0xF white.
func DecodeGray4(data []byte, w, h int) (*image.Gray, error) {
	if err := checkDims(w, h, 2); err != nil {
		return nil, err
	}
	if len(data) != w*h/2 {
		return nil, fmt.Errorf("gray4 frame is %d bytes, expected %d for %dx%d", len(data), w*h/2, w, h)
	}
	img := image.NewGray(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		row := data[y*w/2 : (y+1)*w/2]
		dst := img.Pix[y*img.Stride : y*img.Stride+w]
		for x := 0; x < w; x += 2 {
			b := row[x/2]
			dst[x] = (b >> 4) * 17
			dst[x+1] = (b & 0x0f) * 17
		}
	}
	return img, nil
}

// DecodeGray2 unpacks a 2-bpp frame: width*height/4 bytes, four pixels per
// byte, MSB pair = left pixel, 0 black to 3 white.
func DecodeGray2(data []byte, w, h int) (*image.Gray, error) {
	if err := checkDims(w, h, 4); err != nil {
		return nil, err
	}
	if len(data) != w*h/4 {
		return nil, fmt.Errorf("gray2 frame is %d bytes, expected %d for %dx%d", len(data), w*h/4, w, h)
	}
	img := image.NewGray(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		row := data[y*w/4 : (y+1)*w/4]
		dst := img.Pix[y*img.Stride : y*img.Stride+w]
		for x := 0; x < w; x++ {
			shift := uint(6 - 2*(x%4))
			dst[x] = ((row[x/4] >> shift) & 0x03) * 85
		}
	}
	return img, nil
}

// DecodeMono unpacks a 1-bpp frame: width*height/8 bytes, MSB = left pixel,
// a set bit is white.
func DecodeMono(data []byte, w, h int) (*image.Gray, error) {
	if err := checkDims(w, h, 8); err != nil {
		return nil, err
	}
	if len(data) != w*h/8 {
		return nil, fmt.Errorf("mono frame is %d bytes, expected %d for %dx%d", len(data), w*h/8, w, h)
	}
	img := image.NewGray(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		row := data[y*w/8 : (y+1)*w/8]
		dst := img.Pix[y*img.Stride : y*img.Stride+w]
		for x := 0; x < w; x++ {
			if row[x/8]&(0x80>>uint(x%8)) != 0 {
				dst[x] = 255
			}
		}
	}
	return img, nil
}

// spectraPalette maps Waveshare E6 nibble values to colours. The firmware
// reserves 0x4 and 0x7; anything unexpected renders as white.
var spectraPalette = map[byte]color.NRGBA{
	0x0: {0, 0, 0, 255},
	0x1: {255, 255, 255, 255},
	0x2: {255, 255, 0, 255},
	0x3: {255, 0, 0, 255},
	0x5: {0, 0, 255, 255},
	0x6: {0, 255, 0, 255},
}

// DecodeSpectra unpacks a 4-bpp Spectra 6 palette frame (esp32_bin) into an
// RGB image so a colour-capable panel, or the greyscale dither, can show it.
func DecodeSpectra(data []byte, w, h int) (*image.NRGBA, error) {
	if err := checkDims(w, h, 2); err != nil {
		return nil, err
	}
	if len(data) != w*h/2 {
		return nil, fmt.Errorf("spectra frame is %d bytes, expected %d for %dx%d", len(data), w*h/2, w, h)
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		row := data[y*w/2 : (y+1)*w/2]
		for x := 0; x < w; x++ {
			n := row[x/2]
			if x%2 == 0 {
				n >>= 4
			} else {
				n &= 0x0f
			}
			c, ok := spectraPalette[n]
			if !ok {
				c = color.NRGBA{255, 255, 255, 255}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	return img, nil
}

// DecodeBin picks the .bin layout from the renderer id the server named and,
// failing that, from the byte count, then unpacks it.
func DecodeBin(data []byte, w, h int, rendererID string) (image.Image, Kind, error) {
	if err := checkDims(w, h, 2); err != nil {
		return nil, "", err
	}
	renderer := strings.ToLower(rendererID)
	switch {
	case strings.HasPrefix(renderer, "esp32_gray_bin"):
		img, err := DecodeGray4(data, w, h)
		return img, KindGray4, err
	case strings.HasPrefix(renderer, "esp32_gray2_bin"):
		img, err := DecodeGray2(data, w, h)
		return img, KindGray2, err
	case strings.HasPrefix(renderer, "esp32_bw_bin"):
		img, err := DecodeMono(data, w, h)
		return img, KindMono, err
	case strings.HasPrefix(renderer, "esp32_bin"), strings.HasPrefix(renderer, "pi_bin"), strings.HasPrefix(renderer, "pico_bin"):
		img, err := DecodeSpectra(data, w, h)
		return img, KindSpectra, err
	}
	switch len(data) {
	case w * h / 2:
		img, err := DecodeGray4(data, w, h)
		return img, KindGray4, err
	case w * h / 4:
		img, err := DecodeGray2(data, w, h)
		return img, KindGray2, err
	case w * h / 8:
		img, err := DecodeMono(data, w, h)
		return img, KindMono, err
	}
	return nil, "", fmt.Errorf("frame is %d bytes, which matches no known layout for %dx%d", len(data), w, h)
}

// EncodePNG writes img as a PNG to w.
func EncodePNG(w io.Writer, img image.Image) error {
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	return enc.Encode(w, img)
}

// WritePNG encodes img atomically to path.
func WritePNG(img image.Image, path string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".frame-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(tmp, img); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, 0600); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// checkDims validates a panel geometry for a packed layout that stores
// pixelsPerByte pixels in each byte, so a row must be a whole number of bytes.
func checkDims(w, h, pixelsPerByte int) error {
	if w <= 0 || h <= 0 || int64(w)*int64(h) > MaxImagePixels {
		return errors.New("frame geometry is invalid")
	}
	if w%pixelsPerByte != 0 {
		return fmt.Errorf("frame width %d is not a multiple of %d pixels per byte", w, pixelsPerByte)
	}
	return nil
}
