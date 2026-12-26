package imageedit

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"

	"ldos/backend/internal/gallerycatalog"
)

// CropRect is an integer, half-open box in the oriented parent image. Keep
// this exact origin for review, including multiple successive private crops.
type CropRect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

func decodeOriented(raw []byte) (image.Image, error) {
	return decodeDisplay(raw, 0)
}

func decodeDisplay(raw []byte, edge int) (image.Image, error) {
	config, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, ErrImage
	}
	if !validSize(config.Width, config.Height) {
		return nil, ErrLimit
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, ErrImage
	}
	if edge > 0 && max(config.Width, config.Height) > edge {
		src = gallerycatalog.ThumbnailPixels(src, edge)
	}
	return gallerycatalog.Oriented(src, raw), nil
}

func EncodeThumbnail(raw []byte, edge int) ([]byte, error) {
	src, err := decodeDisplay(raw, edge)
	if err != nil {
		return nil, err
	}
	return encode(src)
}

// LosslessPNG exports a metadata-free, oriented PNG. No resize or lossy
// encoder. Preserve 16-bit PNG samples, alpha and transparent RGB values.
func LosslessPNG(raw []byte, box *CropRect) ([]byte, error) {
	src, err := decodeOriented(raw)
	if err != nil {
		return nil, err
	}
	r := src.Bounds()
	if box != nil {
		if box.X < 0 || box.Y < 0 || box.Width < 1 || box.Height < 1 || box.X > r.Dx()-box.Width || box.Y > r.Dy()-box.Height {
			return nil, ErrMask
		}
		if box.Width == r.Dx() && box.Height == r.Dy() {
			return nil, ErrEmpty
		}
		r = image.Rect(box.X, box.Y, box.X+box.Width, box.Y+box.Height).Add(r.Min)
	}
	if sub, ok := src.(interface {
		SubImage(image.Rectangle) image.Image
	}); ok {
		switch src.ColorModel() {
		case color.NRGBA64Model, color.RGBA64Model, color.Gray16Model, color.NRGBAModel, color.RGBAModel, color.GrayModel:
			return encode(sub.SubImage(r))
		}
	}
	out := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(out, out.Bounds(), src, r.Min, draw.Src)
	return encode(out)
}

// Observation uses exactly the inspected patch in matching coordinates.
func (f *Frame) Observation(result []byte) ([][]byte, error) {
	after, e := Decode(result)
	if e != nil || after.Rect != f.Source.Rect {
		return nil, ErrImage
	}
	w, h := fit(f.Crop.Dx(), f.Crop.Dy(), 1024)
	out := make([][]byte, 0, 2)
	for _, img := range []*image.NRGBA{f.Source, after} {
		raw, e := encode(scaled(img.SubImage(f.Crop), w, h))
		if e != nil {
			return nil, e
		}
		out = append(out, raw)
	}
	return out, nil
}
