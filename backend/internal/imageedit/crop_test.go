package imageedit

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestLosslessCropCopiesExactSamples(t *testing.T) {
	src := image.NewNRGBA64(image.Rect(0, 0, 15, 22))
	for y := 0; y < 22; y++ {
		for x := 0; x < 15; x++ {
			src.SetNRGBA64(x, y, color.NRGBA64{R: uint16(x * 1043), G: uint16(y * 546), B: 4327, A: uint16((x % 4) * 21787)})
		}
	}
	raw, e := encode(src)
	if e != nil {
		t.Fatal(e)
	}
	for _, box := range []*CropRect{nil, {X: 4, Y: 5, Width: 7, Height: 11}, {X: 14, Y: 21, Width: 1, Height: 1}} {
		out, e := LosslessPNG(raw, box)
		if e != nil {
			t.Fatal(e)
		}
		got, e := png.Decode(bytes.NewReader(out))
		if e != nil {
			t.Fatal(e)
		}
		if box == nil {
			box = &CropRect{Width: 15, Height: 22}
		}
		if got.Bounds() != image.Rect(0, 0, box.Width, box.Height) {
			t.Fatal(got.Bounds())
		}
		for y := 0; y < box.Height; y++ {
			for x := 0; x < box.Width; x++ {
				if got.At(x, y) != src.At(x+box.X, y+box.Y) {
					t.Fatalf("pixel changed (%d,%d): %v != %v", x, y, got.At(x, y), src.At(x+box.X, y+box.Y))
				}
			}
		}
	}
	for _, b := range []CropRect{{}, {-1, 0, 10, 10}, {0, 0, 16, 22}, {0, 0, 15, 22}, {int(^uint(0) >> 1), 0, 1, 1}} {
		if _, e := LosslessPNG(raw, &b); !errors.Is(e, ErrMask) && !errors.Is(e, ErrEmpty) {
			t.Fatal(b, e)
		}
	}
}

func TestRepairPreservesSixteenBitOutsideAndRejectsOneBitDrift(t *testing.T) {
	src := image.NewNRGBA64(image.Rect(0, 0, 160, 128))
	for y := 0; y < 128; y++ {
		for x := 0; x < 160; x++ {
			src.SetNRGBA64(x, y, color.NRGBA64{R: uint16(372 * x), G: uint16(409 * y), B: 6587, A: uint16(406 * x)})
		}
	}
	raw, err := encode(src)
	if err != nil {
		t.Fatal(err)
	}
	sel := Selection{Strokes: []Stroke{Rect(.3, .4, .2, .1)}, Feather: 3}
	f, e := Prepare(raw, Options{Selection: sel, Mode: "local"})
	if e != nil {
		t.Fatal(e)
	}
	patch := image.NewNRGBA(image.Rect(0, 0, f.InputWidth, f.InputHeight))
	proposal, e := encode(patch)
	if e != nil {
		t.Fatal(e)
	}
	result, report, e := f.Compose(proposal)
	if e != nil || !report.OutsideVerified || report.ChangedPixels == 0 {
		t.Fatal(e, report)
	}
	if e = CheckOutside(raw, result, sel); e != nil {
		t.Fatal(e)
	}
	decoded, e := png.Decode(bytes.NewReader(result))
	if e != nil {
		t.Fatal(e)
	}
	actual := decoded.(*image.NRGBA64)
	for _, x := range []int{0, 4, 151} {
		value := actual.NRGBA64At(x, 3)
		if value != src.NRGBA64At(x, 3) {
			t.Fatal("sample truncated")
		}
		value.B ^= 1
		actual.SetNRGBA64(x, 3, value)
		corrupt, e := encode(actual)
		if e != nil {
			t.Fatal(e)
		}
		if !errors.Is(CheckOutside(raw, corrupt, sel), ErrOutside) {
			t.Fatal("accepted a one-bit change", x)
		}
		actual.SetNRGBA64(x, 3, src.NRGBA64At(x, 3))
	}
}
