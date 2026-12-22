// Package imageedit performs deterministic, bounded local image operations.
// It does not open files or contact a service. Coordinates are in display space.
package imageedit

import (
	"errors"
	"image"
	"math"
)

var (
	ErrMask    = errors.New("invalid_selection")
	ErrEmpty   = errors.New("empty_selection")
	ErrImage   = errors.New("invalid_image")
	ErrLimit   = errors.New("image_limit")
	ErrOutside = errors.New("outside_pixels_changed")
)

type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}
type Stroke struct {
	Kind   string  `json:"kind"`
	Points []Point `json:"points,omitempty"`
	Radius float64 `json:"radius,omitempty"`
}
type Selection struct {
	Strokes []Stroke `json:"strokes"`
	Feather int      `json:"feather"`
}

func Rect(x, y, w, h float64) Stroke {
	return Stroke{Kind: "rect", Points: []Point{{x, y}, {x + w, y + h}}}
}
func valid(v float64) bool { return v >= 0 && v <= 1 }
func (s Selection) Validate() error {
	if len(s.Strokes) == 0 {
		return ErrEmpty
	}
	if len(s.Strokes) > 512 || s.Feather < 0 || s.Feather > 128 {
		return ErrMask
	}
	count := 0
	for _, line := range s.Strokes {
		n := len(line.Points)
		count += n
		if count > 32768 {
			return ErrMask
		}
		switch line.Kind {
		case "invert":
			if n != 0 {
				return ErrMask
			}
		case "rect":
			if n != 2 || line.Points[0].X == line.Points[1].X || line.Points[0].Y == line.Points[1].Y {
				return ErrMask
			}
		case "brush", "erase":
			if n == 0 || !(line.Radius > 0 && line.Radius <= 0.5) {
				return ErrMask
			}
		default:
			return ErrMask
		}
		for _, p := range line.Points {
			if !valid(p.X) || !valid(p.Y) {
				return ErrMask
			}
		}
	}
	return nil
}

// Rasterize strokes as binary spans. Point-to-segment distance gives a round
// brush with no gaps, even when the pointer moved quickly between events.
func (s Selection) Rasterize(w, h int) (*image.Gray, image.Rectangle, error) {
	if e := s.Validate(); e != nil {
		return nil, image.Rectangle{}, e
	}
	if !validSize(w, h) {
		return nil, image.Rectangle{}, ErrLimit
	}
	mask := image.NewGray(image.Rect(0, 0, w, h))
	budget := int64(300_000_000)
	for _, line := range s.Strokes {
		switch line.Kind {
		case "invert":
			budget -= int64(w * h)
			if budget < 0 {
				return nil, image.Rectangle{}, ErrLimit
			}
			for j, v := range mask.Pix {
				mask.Pix[j] = 255 - v
			}
		case "rect":
			a, b := line.Points[0], line.Points[1]
			x0, x1 := int(math.Floor(min(a.X, b.X)*float64(w))), int(math.Ceil(max(a.X, b.X)*float64(w)))
			y0, y1 := int(math.Floor(min(a.Y, b.Y)*float64(h))), int(math.Ceil(max(a.Y, b.Y)*float64(h)))
			budget -= int64((x1 - x0) * (y1 - y0))
			if budget < 0 {
				return nil, image.Rectangle{}, ErrLimit
			}
			for y := y0; y < y1; y++ {
				row := mask.Pix[y*w+x0 : y*w+x1]
				for i := range row {
					row[i] = 255
				}
			}
		case "brush", "erase":
			v := byte(255)
			if line.Kind == "erase" {
				v = 0
			}
			r := max(0.75, line.Radius*float64(min(w, h)))
			for i, p := range line.Points {
				a := line.Points[max(0, i-1)]
				x, y := a.X*float64(w), a.Y*float64(h)
				endX, endY := p.X*float64(w), p.Y*float64(h)
				dx, dy := endX-x, endY-y
				x0, x1 := max(0, int(min(x, endX)-r)), min(w, int(max(x, endX)+r+1))
				y0, y1 := max(0, int(min(y, endY)-r)), min(h, int(max(y, endY)+r+1))
				budget -= int64((x1 - x0) * (y1 - y0))
				if budget < 0 {
					return nil, image.Rectangle{}, ErrLimit
				}
				length := dx*dx + dy*dy
				for j := y0; j < y1; j++ {
					for k := x0; k < x1; k++ {
						u, vv := float64(k)+.5-x, float64(j)+.5-y
						t := 0.0
						if length > 0 {
							t = max(0, min(1, (u*dx+vv*dy)/length))
						}
						u -= dx * t
						vv -= dy * t
						if u*u+vv*vv <= r*r {
							mask.Pix[j*w+k] = v
						}
					}
				}
			}
		}
	}
	b := image.Rectangle{Min: image.Pt(w, h)}
	for y := 0; y < h; y++ {
		for x, v := range mask.Pix[y*w : (y+1)*w] {
			if v != 0 {
				b.Min.X = min(b.Min.X, x)
				b.Min.Y = min(b.Min.Y, y)
				b.Max.X = max(b.Max.X, x+1)
				b.Max.Y = max(b.Max.Y, y+1)
			}
		}
	}
	if b.Empty() {
		return nil, b, ErrEmpty
	}
	return mask, b, nil
}

// Inward-only distance transform. Never blur zeros into the protected region.
func weights(mask *image.Gray, feather int) *image.Gray {
	if feather == 0 {
		return mask
	}
	out := image.NewGray(mask.Bounds())
	copy(out.Pix, mask.Pix)
	w, h := mask.Rect.Dx(), mask.Rect.Dy()
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := y*w + x
			if out.Pix[i] == 0 {
				continue
			}
			d := feather + 1
			if y > 0 {
				d = min(d, int(out.Pix[i-w])+1)
			}
			if x > 0 {
				d = min(d, int(out.Pix[i-1])+1)
			}
			out.Pix[i] = byte(d)
		}
	}
	for y := h - 1; y >= 0; y-- {
		for x := w - 1; x >= 0; x-- {
			i := y*w + x
			d := int(out.Pix[i])
			if d == 0 {
				continue
			}
			if y < h-1 {
				d = min(d, int(out.Pix[i+w])+1)
			}
			if x < w-1 {
				d = min(d, int(out.Pix[i+1])+1)
			}
			out.Pix[i] = byte(d)
		}
	}
	for i, v := range out.Pix {
		out.Pix[i] = byte(int(v) * 255 / (feather + 1))
	}
	return out
}
