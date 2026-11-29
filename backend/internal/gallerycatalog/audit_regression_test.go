package gallerycatalog

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"io"
	"testing"
)

func TestScanRetainsRenamedIDWhenOldPathIsReused(t *testing.T) {
	for _, tc := range []struct {
		name  string
		width int
	}{{"same dimensions", 16}, {"different dimensions", 24}} {
		t.Run(tc.name, func(t *testing.T) {
			s := testService(t)
			ctx := s.ctx
			root := t.TempDir()
			makeImage := func(width int, c color.RGBA) []byte {
				img := image.NewRGBA(image.Rect(0, 0, width, 8))
				for y := 0; y < 8; y++ {
					for x := 0; x < width; x++ {
						img.SetRGBA(x, y, c)
					}
				}
				var b bytes.Buffer
				must(t, png.Encode(&b, img))
				return b.Bytes()
			}
			old := makeImage(16, color.RGBA{B: 255, A: 255})
			fresh := makeImage(tc.width, color.RGBA{R: 255, A: 255})
			put(t, root, "mark.png", old)
			put(t, root, "mark.txt", []byte("original caption"))
			sid := importScan(t, s, root)
			oldID := AssetID(sid, "mark.png")
			_, e := s.Rename(ctx, oldID, "final")
			must(t, e)
			put(t, root, "mark.png", fresh)
			put(t, root, "mark.txt", []byte("new caption"))
			_, e = s.Scan(ctx, sid)
			must(t, e)
			newID := str(imageAt(t, s, sid, "mark.png"), "asset_id")
			if newID == oldID {
				t.Fatal("new image reused the renamed ID")
			}
			_, e = s.Scan(ctx, sid)
			must(t, e)
			if len(allImages(t, s, sid)) != 2 {
				t.Fatal("repeated scan did not keep both assets")
			}
			for _, asset := range []struct {
				id, rel, caption string
				image            []byte
			}{{oldID, "final.png", "original caption", old}, {newID, "mark.png", "new caption", fresh}} {
				f, row, e := s.OpenImage(ctx, asset.id)
				must(t, e)
				b, e := io.ReadAll(f)
				must(t, f.Close())
				must(t, e)
				a, e := s.GetAnnotation(ctx, asset.id)
				must(t, e)
				if str(row, "relative_path") != asset.rel || !bytes.Equal(b, asset.image) || str(a, "content") != asset.caption {
					t.Fatalf("mismatched image/TXT pair for %s: %+v %+v", asset.id, row, a)
				}
			}
		})
	}
}
