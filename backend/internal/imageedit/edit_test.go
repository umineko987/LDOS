package imageedit

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func sample(w, h int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			a := uint8((x + y) % 256)
			if x%5 == 0 {
				a = 0
			}
			v := uint8((x*3 + y*5) % 256)
			if x%107 < 3 || y%70 == 0 {
				v = 255
			}
			img.SetNRGBA(x, y, color.NRGBA{v, byte(x % 200), byte(y % 200), a})
		}
	}
	raw, _ := encode(img)
	return raw
}
func TestMaskedResultPixelExact(t *testing.T) {
	src := sample(640, 480)
	selection := Selection{Feather: 4, Strokes: []Stroke{Rect(.25, .8, .22, .2), {Kind: "brush", Radius: .02, Points: []Point{{.8, .12}, {.9, .9}}}, {Kind: "erase", Radius: .04, Points: []Point{{.35, .9}}}}}
	for _, mode := range []string{"alpha", "binary", "local", "markup"} {
		t.Run(mode, func(t *testing.T) {
			f, e := Prepare(src, Options{Mode: mode, Selection: selection, MaxEdge: 512, TargetWidth: 1024, TargetHeight: 1024})
			if e != nil {
				t.Fatal(e)
			}
			if f.Mask.GrayAt(224, 432).Y != 0 || f.Mask.GrayAt(180, 432).Y != 255 {
				t.Error("brush erase")
			}
			if mode != "local" {
				m, e := png.Decode(bytes.NewReader(f.MaskPNG))
				if e != nil || m.Bounds().Dx() != f.InputWidth || m.Bounds().Dy() != f.InputHeight {
					t.Fatal(e)
				}
				if mode == "binary" || mode == "alpha" {
					x := (180-f.Crop.Min.X)*f.Content.Dx()/f.Crop.Dx() + f.Content.Min.X
					y := (432-f.Crop.Min.Y)*f.Content.Dy()/f.Crop.Dy() + f.Content.Min.Y
					red, _, _, alpha := m.At(x, y).RGBA()
					if mode == "binary" && red != 65535 || mode == "alpha" && alpha != 0 {
						t.Error("polarity")
					}
				}
			} else if len(f.MaskPNG) != 0 {
				t.Error("local mode sent a mask")
			}
			output, q, e := f.Compose(sample(578, 478))
			if e != nil {
				t.Fatal(e)
			}
			if !q.OutsideVerified || q.ChangedPixels == 0 || q.ChangedPixels > f.Selected {
				t.Fatal(q)
			}
			before, _ := Decode(src)
			after, _ := Decode(output)
			if !VerifyOutside(before, after, f.Mask) {
				t.Fatal("protected RGB or alpha changed")
			}
			after.Pix[0] ^= 1
			if VerifyOutside(before, after, f.Mask) {
				t.Error("failed to detect one bit")
			}
		})
	}
}
func TestMaskGeometryAndQuality(t *testing.T) {
	src := sample(200, 100)
	s := Selection{Strokes: []Stroke{Rect(0, 0, .3, .5), {Kind: "invert"}}}
	f, e := Prepare(src, Options{Mode: "binary", Selection: s})
	if e != nil || f.Selected != 17000 || f.InputWidth != 512 || f.InputHeight != 512 {
		t.Fatal(f, e)
	}
	_, q, e := f.Compose(f.ImagePNG)
	if e != nil || q.ChangedPixels != 0 || len(q.Warnings) == 0 {
		t.Fatal(q, e)
	}
	for _, sel := range []Selection{{}, {Strokes: []Stroke{Rect(-1, 0, 1, 1)}}, {Strokes: []Stroke{{Kind: "invert"}, {Kind: "invert"}}}, {Strokes: []Stroke{{Kind: "brush", Points: []Point{{1, 1}}}}}, {Strokes: []Stroke{Rect(0, 0, 1, 1)}, Feather: 150}} {
		if _, e = Prepare(src, Options{Mode: "alpha", Selection: sel}); e == nil {
			t.Error("invalid selection accepted")
		}
	}
	f, e = Prepare(src, Options{Mode: "whole"})
	if e != nil {
		t.Fatal(e)
	}
	_, q, e = f.Compose(sample(70, 70))
	if e != nil || q.OutsideVerified || len(q.Warnings) < 2 {
		t.Fatal(q, e)
	}
	if _, _, e = s.Rasterize(32000, 32000); e == nil {
		t.Error("no pixel limit")
	}
}
func TestEXIFAndPanorama(t *testing.T) {
	img, _ := Decode(sample(60, 40))
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, nil)
	exif := []byte{0xff, 0xe1, 0, 34, 'E', 'x', 'i', 'f', 0, 0, 'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 0x12, 1, 3, 0, 1, 0, 0, 0, 6, 0, 0, 0, 0, 0, 0, 0}
	raw := append([]byte{0xff, 0xd8}, exif...)
	raw = append(raw, buf.Bytes()[2:]...)
	rotated, e := Decode(raw)
	if e != nil || rotated.Bounds().Dx() != 40 || rotated.Bounds().Dy() != 60 {
		t.Fatal(e)
	}
	panorama := sample(8200, 62)
	f, e := Prepare(panorama, Options{Mode: "binary", Selection: Selection{Strokes: []Stroke{Rect(.99, .2, .01, .3)}}})
	if e != nil || f.InputWidth > 2048 || f.Crop.Dx() >= 8200 {
		t.Fatal(e)
	}
	_, q, e := f.Compose(sample(512, 512))
	if e != nil || !q.OutsideVerified {
		t.Fatal(e)
	}
}
func BenchmarkCompose(b *testing.B) {
	src := sample(1600, 1200)
	f, e := Prepare(src, Options{Mode: "local", Selection: Selection{Feather: 5, Strokes: []Stroke{Rect(.65, .85, .25, .10)}}})
	if e != nil {
		b.Fatal(e)
	}
	reply := sample(f.InputWidth, f.InputHeight)
	b.ResetTimer()
	for b.Loop() {
		if _, _, e = f.Compose(reply); e != nil {
			b.Fatal(e)
		}
	}
}
