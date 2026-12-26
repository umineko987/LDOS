package imageedit

import (
	"image"
	"image/color"
)

func highDepth(src image.Image) bool {
	switch src.ColorModel() {
	case color.NRGBA64Model, color.RGBA64Model, color.Gray16Model:
		return true
	}
	return false
}

// Straight alpha matters here. Premultiplication loses the RGB values of
// fully transparent pixels, making two different source samples look equal.
func sample64(src image.Image, x, y int) color.NRGBA64 {
	switch im := src.(type) {
	case *image.NRGBA64:
		return im.NRGBA64At(x, y)
	case *image.Gray16:
		v := im.Gray16At(x, y).Y
		return color.NRGBA64{R: v, G: v, B: v, A: 65535}
	default:
		return color.NRGBA64Model.Convert(src.At(x, y)).(color.NRGBA64)
	}
}

// The service sees only a display patch. Preserve the source's original
// bit depth for every untouched sample, even inside a feathered edge.
func patchHighDepth(src image.Image, before, after *image.NRGBA, mask *image.Gray) *image.NRGBA64 {
	out := image.NewNRGBA64(before.Rect)
	for y := 0; y < before.Rect.Dy(); y++ {
		for x := 0; x < before.Rect.Dx(); x++ {
			value := sample64(src, x, y)
			if mask.GrayAt(x, y).Y != 0 {
				a, b := before.NRGBAAt(x, y), after.NRGBAAt(x, y)
				if a.R != b.R {
					value.R = uint16(b.R) * 257
				}
				if a.G != b.G {
					value.G = uint16(b.G) * 257
				}
				if a.B != b.B {
					value.B = uint16(b.B) * 257
				}
				if a.A != b.A {
					value.A = uint16(b.A) * 257
				}
			}
			out.SetNRGBA64(x, y, value)
		}
	}
	return out
}
func exactOutside(before, after image.Image, mask *image.Gray) bool {
	if before.Bounds() != after.Bounds() || mask == nil || mask.Bounds() != before.Bounds() {
		return false
	}
	if !highDepth(before) && !highDepth(after) {
		return VerifyOutside(previewPixels(before), previewPixels(after), mask)
	}
	if highDepth(before) != highDepth(after) {
		return false
	}
	for y := 0; y < mask.Rect.Dy(); y++ {
		for x := 0; x < mask.Rect.Dx(); x++ {
			if mask.GrayAt(x, y).Y == 0 && sample64(before, x, y) != sample64(after, x, y) {
				return false
			}
		}
	}
	return true
}

// CheckOutside reopens the actual parent and stored PNG on adoption and
// restore. A previously recorded check is insufficient on its own.
func CheckOutside(parent, candidate []byte, sel Selection) error {
	before, e := decodeOriented(parent)
	if e != nil {
		return e
	}
	after, e := decodeOriented(candidate)
	if e != nil {
		return e
	}
	mask, _, e := sel.Rasterize(before.Bounds().Dx(), before.Bounds().Dy())
	if e != nil || !exactOutside(before, after, mask) {
		return ErrOutside
	}
	return nil
}
