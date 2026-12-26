package imageedit

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"slices"

	xdraw "golang.org/x/image/draw"
)

func validSize(w, h int) bool {
	return w > 0 && h > 0 && w <= 32768 && h <= 32768 && int64(w)*int64(h) <= 100_000_000
}
func Decode(raw []byte) (*image.NRGBA, error) {
	src, err := decodeOriented(raw)
	if err != nil {
		return nil, err
	}
	return previewPixels(src), nil
}
func previewPixels(src image.Image) *image.NRGBA {
	if n, ok := src.(*image.NRGBA); ok && n.Rect.Min == (image.Point{}) && n.Stride == n.Rect.Dx()*4 {
		return n
	}
	b := src.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), src, b.Min, draw.Src)
	return out
}
func encode(img image.Image) ([]byte, error) {
	var b bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	e := encoder.Encode(&b, img)
	return b.Bytes(), e
}
func scaled(src image.Image, w, h int) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	if src.Bounds().Dx() == w && src.Bounds().Dy() == h {
		draw.Draw(out, out.Bounds(), src, src.Bounds().Min, draw.Src)
	} else {
		xdraw.CatmullRom.Scale(out, out.Bounds(), src, src.Bounds(), draw.Src, nil)
	}
	return out
}
func EncodeDisplay(raw []byte, edge int) ([]byte, error) {
	img, e := Decode(raw)
	if e != nil {
		return nil, e
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if edge > 0 && max(w, h) > edge {
		img = scaled(img, max(1, w*edge/max(w, h)), max(1, h*edge/max(w, h)))
	}
	return encode(img)
}

type Options struct {
	ContextPadding int       `json:"context_padding,omitempty"`
	Mode           string    `json:"mode"` // local, alpha, binary or whole
	Selection      Selection `json:"selection"`
	MaxEdge        int       `json:"max_edge"`
	MinPixels      int       `json:"min_pixels"`
	MaxRatio       int       `json:"max_ratio"`
	TargetWidth    int       `json:"target_width"`
	TargetHeight   int       `json:"target_height"`
}
type Geometry struct {
	Width       int             `json:"width"`
	Height      int             `json:"height"`
	Crop        image.Rectangle `json:"crop"`
	Content     image.Rectangle `json:"content"`
	InputWidth  int             `json:"input_width"`
	InputHeight int             `json:"input_height"`
	Selected    int             `json:"selected"`
	Mode        string          `json:"mode"`
}
type Frame struct {
	Geometry
	Source   *image.NRGBA
	precise  image.Image
	Mask     *image.Gray
	ImagePNG []byte
	MaskPNG  []byte
	Hint     string
	feather  int
}

func fit(w, h, maxSide int) (int, int) {
	if max(w, h) <= maxSide {
		return w, h
	}
	return max(1, int(math.Round(float64(w)*float64(maxSide)/float64(max(w, h))))), max(1, int(math.Round(float64(h)*float64(maxSide)/float64(max(w, h)))))
}
func Prepare(raw []byte, o Options) (*Frame, error) {
	if !slices.Contains([]string{"alpha", "binary", "local", "whole"}, o.Mode) {
		return nil, ErrMask
	}
	original, e := decodeOriented(raw)
	if e != nil {
		return nil, e
	}
	src := previewPixels(original)
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	f := &Frame{Source: src, Geometry: Geometry{Width: w, Height: h, Crop: bounds, Mode: o.Mode}, feather: o.Selection.Feather}
	if o.Mode != "whole" && highDepth(original) {
		f.precise = original
	}
	var selected image.Rectangle
	if o.Mode != "whole" {
		f.Mask, selected, e = o.Selection.Rasterize(w, h)
		if e != nil {
			return nil, e
		}
		for _, v := range f.Mask.Pix {
			if v > 0 {
				f.Selected++
			}
		}
		pad := max(80, max(selected.Dx(), selected.Dy())/3) + min(512, max(0, o.ContextPadding))
		f.Crop = selected.Inset(-pad).Intersect(bounds)
	} else if len(o.Selection.Strokes) > 0 {
		return nil, ErrMask
	}
	if o.MaxEdge == 0 {
		o.MaxEdge = 4096
	}
	if o.MaxEdge < 16 || o.MaxEdge > 16384 {
		return nil, ErrLimit
	}
	if o.Mode == "binary" {
		o.MaxEdge = min(o.MaxEdge, 2048)
	}
	cw, ch := f.Crop.Dx(), f.Crop.Dy()
	width, height := fit(cw, ch, o.MaxEdge)
	if o.TargetWidth != 0 || o.TargetHeight != 0 {
		if !validSize(o.TargetWidth, o.TargetHeight) {
			return nil, ErrLimit
		}
		// Pad to the requested aspect, never stretch the source to fill it.
		ratio := float64(o.TargetWidth) / float64(o.TargetHeight)
		if ratio < 1.0/16 || ratio > 16 {
			return nil, ErrLimit
		}
		if float64(width)/float64(height) < ratio {
			width = max(1, int(math.Round(float64(height)*ratio)))
		} else {
			height = max(1, int(math.Round(float64(width)/ratio)))
		}
		width, height = fit(width, height, o.MaxEdge)
	}
	if o.Mode == "binary" {
		width = max(512, width)
		height = max(512, height)
	}
	if o.Mode == "alpha" {
		width = max(width, (height+2)/3)
		height = max(height, (width+2)/3)
	}
	if o.MaxRatio < 0 || o.MaxRatio > 32 || o.MinPixels < 0 || o.MinPixels > o.MaxEdge*o.MaxEdge {
		return nil, ErrLimit
	}
	if o.MaxRatio > 0 {
		width = max(width, (height+o.MaxRatio-1)/o.MaxRatio)
		height = max(height, (width+o.MaxRatio-1)/o.MaxRatio)
	}
	// Seedream imposes an area floor even on a small local patch. Supply
	// edge padding, keeping the content pixel-for-pixel at its original scale.
	if width*height < o.MinPixels {
		scale := math.Sqrt(float64(o.MinPixels) / float64(width*height))
		width = min(o.MaxEdge, int(math.Ceil(float64(width)*scale)))
		height = min(o.MaxEdge, max(int(math.Ceil(float64(height)*scale)), (o.MinPixels+width-1)/width))
		width = max(width, (o.MinPixels+height-1)/height)
	}
	if !validSize(width, height) {
		return nil, ErrLimit
	}
	factor := min(1, float64(width)/float64(cw), float64(height)/float64(ch))
	tw, th := max(1, int(math.Round(float64(cw)*factor))), max(1, int(math.Round(float64(ch)*factor)))
	left, top := (width-tw)/2, (height-th)/2
	f.Content = image.Rect(left, top, left+tw, top+th)
	f.InputWidth = width
	f.InputHeight = height
	content := scaled(src.SubImage(f.Crop), tw, th)
	patch := content
	if width != tw || height != th {
		patch = image.NewNRGBA(image.Rect(0, 0, width, height))
		for y := 0; y < height; y++ {
			sy := max(0, min(th-1, y-top))
			for x := 0; x < width; x++ {
				sx := max(0, min(tw-1, x-left))
				patch.SetNRGBA(x, y, content.NRGBAAt(sx, sy))
			}
		}
	}
	f.ImagePNG, e = encode(patch)
	if e != nil {
		return nil, e
	}
	if f.Mask == nil {
		return f, nil
	}
	// Forward-map every selected pixel so a very thin stroke survives downscaling.
	binary := image.NewGray(patch.Bounds())
	editBox := image.Rectangle{Min: image.Pt(width, height)}
	for y := selected.Min.Y; y < selected.Max.Y; y++ {
		for x := selected.Min.X; x < selected.Max.X; x++ {
			if f.Mask.GrayAt(x, y).Y == 0 {
				continue
			}
			ox, oy := left+(x-f.Crop.Min.X)*tw/cw, top+(y-f.Crop.Min.Y)*th/ch
			binary.SetGray(ox, oy, color.Gray{Y: 255})
			editBox.Min.X = min(editBox.Min.X, ox)
			editBox.Min.Y = min(editBox.Min.Y, oy)
			editBox.Max.X = max(editBox.Max.X, ox+1)
			editBox.Max.Y = max(editBox.Max.Y, oy+1)
		}
	}
	f.Hint = fmt.Sprintf("Edit only the selected area within [%.6f, %.6f, %.6f, %.6f] (left, top, right, bottom as fractions of the supplied patch). Keep the exact canvas, alignment, scale and surrounding artwork. Return the full edited patch.", float64(editBox.Min.X)/float64(width), float64(editBox.Min.Y)/float64(height), float64(editBox.Max.X)/float64(width), float64(editBox.Max.Y)/float64(height))
	switch o.Mode {
	case "binary":
		f.MaskPNG, e = encode(binary)
	case "alpha":
		mask := image.NewNRGBA(patch.Rect)
		for i, v := range binary.Pix {
			mask.Pix[4*i+3] = 255 - v
		}
		f.MaskPNG, e = encode(mask)
	}
	if e != nil {
		return nil, e
	}
	return f, nil
}

type Report struct {
	Geometry           Geometry `json:"geometry"`
	ReturnedWidth      int      `json:"returned_width"`
	ReturnedHeight     int      `json:"returned_height"`
	ChangedPixels      int      `json:"changed_pixels"`
	OutsideVerified    bool     `json:"outside_verified"`
	MeanContextChange  float64  `json:"mean_context_change"`
	MeanBoundaryChange float64  `json:"mean_boundary_change"`
	Warnings           []string `json:"warnings"`
}

func (q *Report) Warn(key string) {
	if !slices.Contains(q.Warnings, key) {
		q.Warnings = append(q.Warnings, key)
	}
}
func change(a, b color.NRGBA) float64 {
	return (math.Abs(float64(a.R)-float64(b.R)) + math.Abs(float64(a.G)-float64(b.G)) + math.Abs(float64(a.B)-float64(b.B)) + math.Abs(float64(a.A)-float64(b.A))) / 4
}
func blend(base, edit, weight byte) byte {
	return byte((int(base)*(255-int(weight)) + int(edit)*int(weight) + 127) / 255)
}
func (f *Frame) Compose(result []byte) ([]byte, Report, error) {
	q := Report{Geometry: f.Geometry, Warnings: []string{}}
	proposed, e := Decode(result)
	if e != nil {
		return nil, q, e
	}
	rw, rh := proposed.Bounds().Dx(), proposed.Bounds().Dy()
	q.ReturnedWidth = rw
	q.ReturnedHeight = rh
	if math.Abs(float64(rw*f.InputHeight)/float64(rh*f.InputWidth)-1) > 0.02 {
		q.Warn("aspect_changed")
	}
	if min(rw, rh) < min(f.Content.Dx(), f.Content.Dy())/2 {
		q.Warn("low_resolution")
	}
	r := image.Rect(f.Content.Min.X*rw/f.InputWidth, f.Content.Min.Y*rh/f.InputHeight, (f.Content.Max.X*rw+f.InputWidth-1)/f.InputWidth, (f.Content.Max.Y*rh+f.InputHeight-1)/f.InputHeight).Intersect(proposed.Bounds())
	if r.Empty() {
		return nil, q, ErrImage
	}
	patch := scaled(proposed.SubImage(r), f.Crop.Dx(), f.Crop.Dy())
	minY, maxY := 255, 0
	visible := 0
	for i := 0; i < len(patch.Pix); i += 4 {
		if patch.Pix[i+3] > 5 {
			visible++
			luma := (int(patch.Pix[i])*77 + int(patch.Pix[i+1])*150 + int(patch.Pix[i+2])*29) / 256
			minY = min(minY, luma)
			maxY = max(maxY, luma)
		}
	}
	if visible == 0 || maxY-minY < 3 {
		q.Warn("blank_result")
	}
	output := image.NewNRGBA(f.Source.Rect)
	copy(output.Pix, f.Source.Pix)
	var alpha *image.Gray
	if f.Mask != nil {
		alpha = weights(f.Mask, f.feather)
	} else {
		q.Warn("whole_image")
	}
	outside, boundary := 0, 0
	for y := f.Crop.Min.Y; y < f.Crop.Max.Y; y++ {
		for x := f.Crop.Min.X; x < f.Crop.Max.X; x++ {
			a := f.Source.NRGBAAt(x, y)
			b := patch.NRGBAAt(x-f.Crop.Min.X, y-f.Crop.Min.Y)
			v := byte(255)
			if alpha != nil {
				v = alpha.GrayAt(x, y).Y
				if v == 0 {
					outside++
					q.MeanContextChange += change(a, b)
					continue
				}
			}
			edited := color.NRGBA{blend(a.R, b.R, v), blend(a.G, b.G, v), blend(a.B, b.B, v), blend(a.A, b.A, v)}
			if a != edited {
				q.ChangedPixels++
			}
			if f.Mask != nil && ((x > 0 && f.Mask.GrayAt(x-1, y).Y == 0) || (x < f.Width-1 && f.Mask.GrayAt(x+1, y).Y == 0) || (y > 0 && f.Mask.GrayAt(x, y-1).Y == 0) || (y < f.Height-1 && f.Mask.GrayAt(x, y+1).Y == 0)) {
				boundary++
				q.MeanBoundaryChange += change(a, edited)
			}
			output.SetNRGBA(x, y, edited)
		}
	}
	if q.ChangedPixels == 0 {
		q.Warn("unchanged")
	}
	if outside > 0 {
		q.MeanContextChange /= float64(outside)
		if q.MeanContextChange > 32 {
			q.Warn("context_redrawn")
		}
	}
	if boundary > 0 {
		q.MeanBoundaryChange /= float64(boundary)
		if q.MeanBoundaryChange > 55 {
			q.Warn("edge_seam")
		}
	}
	if f.Mask != nil && f.Selected >= f.Width*f.Height*9/10 {
		q.Warn("large_selection")
	}
	var base, composite image.Image = f.Source, output
	if f.precise != nil {
		base = f.precise
		composite = patchHighDepth(base, f.Source, output, f.Mask)
	}
	raw, e := encode(composite)
	if e != nil {
		return nil, q, e
	}
	if f.Mask != nil {
		actual, e := decodeOriented(raw)
		if e != nil || !exactOutside(base, actual, f.Mask) {
			return nil, q, ErrOutside
		}
		q.OutsideVerified = true
	}
	return raw, q, nil
}
func VerifyOutside(before, after *image.NRGBA, mask *image.Gray) bool {
	if before == nil || after == nil || mask == nil || before.Rect != after.Rect || before.Rect != mask.Rect {
		return false
	}
	for y := before.Rect.Min.Y; y < before.Rect.Max.Y; y++ {
		for x := before.Rect.Min.X; x < before.Rect.Max.X; x++ {
			if mask.GrayAt(x, y).Y == 0 && before.NRGBAAt(x, y) != after.NRGBAAt(x, y) {
				return false
			}
		}
	}
	return true
}
