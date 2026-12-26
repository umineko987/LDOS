package gallerycatalog

import (
	"context"
	"fmt"
	"image"
	"image/draw"
	"math"
	"os"
	"strconv"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/sys/unix"
)

func ThumbnailSize(raw string) int {
	if raw == "" {
		return 256
	}
	size, err := strconv.Atoi(raw)
	if err != nil || !ValidThumbnailSize(size) {
		return 0
	}
	return size
}

func ValidThumbnailSize(size int) bool {
	return size == 256 || size == 512 || size == 768 || size == 1024
}

// Stamp a descriptor, not a path. Include change time so replacing pixels and
// restoring the original mtime and length cannot resurrect a cached preview.
func ThumbnailStamp(f *os.File) (string, error) {
	var stat unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &stat); err != nil {
		return "", err
	}
	return fmt.Sprint(identity(&stat), stat.Ctim), nil
}

// Stripe the existing cancellable locks: a separate permanent lock per image
// and revision would retain every asset ever scrolled past.
var thumbnailLocks = NewFilesystemLocks()

func LockThumbnail(ctx context.Context, asset string) (func(), error) {
	return thumbnailLocks.Hold(ctx, digest([]byte(asset))[:2])
}

// The gallery and dataset media routes share this budget. A single decode can
// already reach the 100 MP source limit; never decode a grid's worth at once.
var thumbnailSlots = make(chan struct{}, 2)

func AcquireThumbnailSlot(ctx context.Context) (func(), error) {
	select {
	case thumbnailSlots <- struct{}{}:
		return func() { <-thumbnailSlots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type filterSpan struct {
	start   int
	weights []float32
}

// The same widened, edge-normalized Catmull-Rom kernel as x/image/draw.Scale.
// Precompute each axis once, then stream horizontal results through a ring
// instead of allocating Scale's [4]float64 buffer of width * sourceHeight.
func thumbnailFilter(src, dst int) ([]filterSpan, int) {
	scale := float64(src) / float64(dst)
	radius := xdraw.CatmullRom.Support * scale
	spans := make([]filterSpan, dst)
	weights := make([]float32, 0, 4*src+dst)
	longest := 0
	for i := range spans {
		center := (float64(i)+0.5)*scale - 0.5
		start := max(0, int(math.Ceil(center-radius)))
		end := min(src, int(math.Floor(center+radius))+1)
		base := len(weights)
		var total float64
		for j := start; j < end; j++ {
			weight := xdraw.CatmullRom.At(math.Abs(float64(j)-center) / scale)
			weights = append(weights, float32(weight))
			total += weight
		}
		span := weights[base:]
		norm := float32(1 / total)
		for j := range span {
			span[j] *= norm
		}
		spans[i] = filterSpan{start, span}
		longest = max(longest, len(span))
	}
	return spans, longest
}

// Large reductions average adjacent source pixels before applying the cubic
// kernel. Keep only one reduced scanline, even for very wide panoramas.
func boxRow(src image.Image, y, width, height int, row *image.RGBA, sums [][4]uint32) {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	top, bottom := y*h/height, (y+1)*h/height
	clear(sums)
	for sy := top; sy < bottom; sy++ {
		x := 0
		for left := 0; left < w; left += row.Rect.Dx() {
			n := min(row.Rect.Dx(), w-left)
			draw.Draw(row, image.Rect(0, 0, n, 1), src, b.Min.Add(image.Pt(left, sy)), draw.Src)
			for sx := left; sx < left+n; {
				end := (x + 1) * w / width
				sum := sums[x]
				for stop := min(end, left+n); sx < stop; sx++ {
					p := row.Pix[4*(sx-left):][:4]
					sum[0] += uint32(p[0])
					sum[1] += uint32(p[1])
					sum[2] += uint32(p[2])
					sum[3] += uint32(p[3])
				}
				sums[x] = sum
				if sx == end {
					x++
				}
			}
		}
	}
	for x, sum := range sums {
		count := uint32(((x+1)*w/width - x*w/width) * (bottom - top))
		for c := range 4 {
			row.Pix[4*x+c] = byte((sum[c] + count/2) / count)
		}
	}
}

// ThumbnailPixels scales premultiplied channels together. Rotate only the
// bounded result, not a second full-size copy of the decoded source.
func ThumbnailPixels(src image.Image, edge int) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	long := max(w, h)
	if long <= edge {
		if rgba, ok := src.(*image.RGBA); ok {
			return rgba
		}
		out := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(out, out.Rect, src, b.Min, draw.Src)
		return out
	}
	dw, dh := max(1, (w*edge+long/2)/long), max(1, (h*edge+long/2)/long)
	out := image.NewRGBA(image.Rect(0, 0, dw, dh))
	// Keep at least 2x target sampling density before the final cubic pass.
	step := max(1, long/(2*edge))
	pw, ph := (w+step-1)/step, (h+step-1)/step
	xFilter, _ := thumbnailFilter(pw, dw)
	yFilter, rows := thumbnailFilter(ph, dh)
	row := image.NewRGBA(image.Rect(0, 0, min(w, 65536), 1))
	var sums [][4]uint32
	if step > 1 {
		sums = make([][4]uint32, pw)
	}
	ring := make([]float32, rows*out.Stride)
	sum := make([]float32, out.Stride)
	next := 0
	for y, vertical := range yFilter {
		clear(sum)
		for i, weight := range vertical.weights {
			sy := vertical.start + i
			offset := sy % rows * out.Stride
			line := ring[offset : offset+out.Stride]
			if sy >= next {
				if step > 1 {
					boxRow(src, sy, pw, ph, row, sums)
				} else {
					draw.Draw(row, row.Rect, src, image.Pt(b.Min.X, b.Min.Y+sy), draw.Src)
				}
				for x, horizontal := range xFilter {
					var r, g, blue, a float32
					pixels := row.Pix[4*horizontal.start:]
					for j, k := range horizontal.weights {
						p := pixels[4*j : 4*j+4]
						r += float32(p[0]) * k
						g += float32(p[1]) * k
						blue += float32(p[2]) * k
						a += float32(p[3]) * k
					}
					line[x*4], line[x*4+1], line[x*4+2], line[x*4+3] = r, g, blue, a
				}
				next = sy + 1
			}
			for j, v := range line {
				sum[j] += v * weight
			}
		}
		for x := 0; x < out.Stride; x += 4 {
			p := out.Pix[y*out.Stride+x:][:4]
			p[3] = byte(min(255, max(0, sum[x+3]+0.5)))
			for j := range 3 {
				p[j] = byte(min(float32(p[3]), max(0, sum[x+j]+0.5)))
			}
		}
	}
	return out
}
