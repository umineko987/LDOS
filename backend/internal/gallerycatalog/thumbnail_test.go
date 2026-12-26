package gallerycatalog

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	xdraw "golang.org/x/image/draw"
)

func TestThumbnailReduction(t *testing.T) {
	// A four-pixel stripe period looks black to a two-tap centre sampler.
	// Each output pixel should represent the entire source footprint.
	striped := image.NewGray(image.Rect(0, 0, 2048, 32))
	for i := range striped.Pix {
		if i%4 == 0 || i%4 == 3 {
			striped.Pix[i] = 255
		}
	}
	for _, edge := range []int{256, 512} {
		got := ThumbnailPixels(striped, edge)
		if c := got.RGBAAt(edge/2, 1); c.R < 126 || c.R > 129 || c.A != 255 {
			t.Fatalf("%d: stripe aliasing: %v", edge, c)
		}
	}
	// Compare against x/image's full-buffer reference on odd dimensions,
	// including border support and transparent, high-contrast transitions.
	src := image.NewRGBA(image.Rect(0, 0, 691, 173))
	for y := range 173 {
		for x := range 691 {
			a := byte((x*7 + y*19) % 256)
			src.SetRGBA(x, y, color.RGBA{R: a, G: a / 2, A: a})
		}
	}
	got := ThumbnailPixels(src, 256)
	want := image.NewRGBA(image.Rect(0, 0, 256, 64))
	xdraw.CatmullRom.Scale(want, want.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	if got.Rect != want.Rect {
		t.Fatalf("wrong aspect ratio: %v", got.Rect)
	}
	for i, v := range want.Pix {
		if d := int(v) - int(got.Pix[i]); d < -1 || d > 1 {
			t.Fatalf("channel %d: got %d, Catmull-Rom %d", i, got.Pix[i], v)
		}
	}
}

func TestThumbnailTiersAndCache(t *testing.T) {
	s := testService(t)
	root := t.TempDir()
	src := image.NewNRGBA(image.Rect(0, 0, 1536, 384))
	for y := range 384 {
		for x := range 768 {
			src.SetNRGBA(x, y, color.NRGBA{R: 255, A: 128})
		}
	}
	var b bytes.Buffer
	must(t, png.Encode(&b, src))
	put(t, root, "alpha.png", b.Bytes())
	sid := importScan(t, s, root)
	id := assetIDAt(t, s, sid, "alpha.png")
	mux := http.NewServeMux()
	s.Register(mux)
	get := func(size, etag string, code int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/v1/gallery/assets/"+id+"/thumbnail"+size, nil)
		r.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("thumbnail%s status %d, want %d", size, w.Code, code)
		}
		return w
	}
	get("?size=large", "", 422)
	get("?size=2048", "", 422)
	first := get("", "", 200)
	last := ""
	for _, size := range []int{256, 512, 768, 1024} {
		q := "?size=" + strconv.Itoa(size)
		w := get(q, last, 200)
		last = w.Header().Get("ETag")
		if last == "" || size == 256 && last != first.Header().Get("ETag") {
			t.Fatal("missing or inconsistent default tier ETag")
		}
		img, err := jpeg.Decode(bytes.NewReader(w.Body.Bytes()))
		must(t, err)
		if img.Bounds().Size() != image.Pt(size, size/4) {
			t.Fatalf("%d: unexpected size %v", size, img.Bounds())
		}
		pink := color.RGBAModel.Convert(img.At(8, 8)).(color.RGBA)
		white := color.RGBAModel.Convert(img.At(size-8, 8)).(color.RGBA)
		if pink.R < 250 || pink.G < 124 || pink.G > 130 || pink.B < 124 || pink.B > 130 || min(white.R, white.G, white.B) < 250 {
			t.Fatalf("bad alpha matte: %v, %v", pink, white)
		}
		cache := filepath.Join(s.settings.RuntimeDir, "gallery-thumbnails", strings.Trim(last, `"`)+".jpg")
		disk, err := os.ReadFile(cache)
		must(t, err)
		if !bytes.Equal(disk, w.Body.Bytes()) {
			t.Fatal("wrong cached derivative")
		}
		must(t, os.Remove(cache))
		get(q, last, 304)
		if _, err := os.Stat(cache); !os.IsNotExist(err) {
			t.Fatal("conditional request regenerated thumbnail")
		}
		outside := filepath.Join(t.TempDir(), "foreign")
		must(t, os.WriteFile(outside, []byte("private"), 0600))
		must(t, os.Symlink(outside, cache))
		if !bytes.Equal(get(q, "", 200).Body.Bytes(), disk) {
			t.Fatal("followed cache symlink")
		}
		foreign, err := os.ReadFile(outside)
		must(t, err)
		if string(foreign) != "private" {
			t.Fatal("overwrote foreign file")
		}
	}
	path := filepath.Join(root, "alpha.png")
	st, err := os.Stat(path)
	must(t, err)
	// Even a new inode with the old timestamp and byte length must revalidate.
	put(t, root, "replace", b.Bytes())
	must(t, os.Chtimes(filepath.Join(root, "replace"), st.ModTime(), st.ModTime()))
	must(t, os.Rename(filepath.Join(root, "replace"), path))
	get("?size=1024", last, 200)
}

func TestThumbnailEXIFBeforeDisplay(t *testing.T) {
	s := testService(t)
	root := t.TempDir()
	src := image.NewGray(image.Rect(0, 0, 1024, 128))
	for i := range src.Pix {
		if i%1024 < 512 {
			src.Pix[i] = 255
		}
	}
	var b bytes.Buffer
	must(t, jpeg.Encode(&b, src, nil))
	raw := []byte{0xff, 0xd8, 0xff, 0xe1, 0, 34, 'E', 'x', 'i', 'f', 0, 0, 'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 0x12, 1, 3, 0, 1, 0, 0, 0, 6, 0, 0, 0, 0, 0, 0, 0}
	put(t, root, "portrait.jpg", append(raw, b.Bytes()[2:]...))
	id := assetIDAt(t, s, importScan(t, s, root), "portrait.jpg")
	data, _, err := s.Thumbnail(s.ctx, id, 768)
	must(t, err)
	img, err := jpeg.Decode(bytes.NewReader(data))
	must(t, err)
	if img.Bounds().Size() != image.Pt(96, 768) || color.GrayModel.Convert(img.At(16, 8)).(color.Gray).Y < 250 || color.GrayModel.Convert(img.At(16, 760)).(color.Gray).Y > 5 {
		t.Fatalf("wrong EXIF rotation at %v", img.Bounds())
	}
}
