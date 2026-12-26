package gallerycatalog

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func (s *Service) probeImage(ctx context.Context, f *os.File) (string, int, int, error) {
	if e := ctx.Err(); e != nil {
		return "", 0, 0, e
	}
	config, format, e := image.DecodeConfig(f)
	if e != nil {
		return "", 0, 0, e
	}
	if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 100_000_000 {
		return "", 0, 0, failure("image_too_large", 422)
	}
	return strings.ToUpper(format), config.Width, config.Height, nil
}
func contentETag(assetID string, modified, size int64) string {
	sum := sha1.Sum([]byte(fmt.Sprintf("%s:%d:%d", assetID, modified, size)))
	return `W/"` + hex.EncodeToString(sum[:])[:24] + `"`
}
func (s *Service) Thumbnail(ctx context.Context, assetID string, size int) ([]byte, string, error) {
	return s.thumbnail(ctx, assetID, size, "")
}

func (s *Service) thumbnail(ctx context.Context, assetID string, size int, ifNoneMatch string) ([]byte, string, error) {
	if !ValidThumbnailSize(size) {
		return nil, "", failure("invalid_thumbnail_size", 422)
	}
	release, e := LockThumbnail(ctx, assetID)
	if e != nil {
		return nil, "", e
	}
	defer release()
	f, asset, e := s.OpenImage(ctx, assetID)
	if e != nil {
		return nil, "", e
	}
	defer f.Close()
	before, e := ThumbnailStamp(f)
	if e != nil {
		return nil, "", e
	}
	key := digest([]byte(fmt.Sprintf("catrom-jpeg92-v2:%s:%d:%s:%d", assetID, num(asset, "content_version"), before, size)))
	etag := `"` + key + `"`
	if etag == ifNoneMatch {
		return nil, etag, nil
	}
	name := key + ".jpg"
	cache := s.thumbnailCache()
	if cache != nil {
		defer cache.Close()
	}
	output := cachedJPEG(cache, name)
	miss := output == nil
	if miss {
		output, e = s.renderThumbnail(ctx, f, size)
		if e != nil {
			return nil, "", e
		}
	}
	after, e := ThumbnailStamp(f)
	if e != nil || before != after {
		return nil, "", failure("source_changed", 409)
	}
	if miss && cache != nil {
		_ = cache.CreatePrivate(name, output)
	}
	return output, etag, nil
}

func (s *Service) thumbnailCache() *SafeRoot {
	dir := s.settings.RuntimeDir
	if dir == "" {
		return nil
	}
	path := filepath.Join(dir, "gallery-thumbnails")
	cache, err := OpenSafeRoot(path)
	if os.IsNotExist(err) {
		root, err := OpenSafeRoot(dir)
		if err != nil {
			return nil
		}
		defer root.Close()
		_, _ = root.Mkdir("gallery-thumbnails")
		cache, _ = OpenSafeRoot(path)
	}
	return cache
}

func cachedJPEG(cache *SafeRoot, name string) []byte {
	if cache == nil {
		return nil
	}
	f, err := cache.Open(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := fileStat(f)
	if err != nil || st.Size <= 0 || st.Size > 4<<20 {
		return nil
	}
	data := make([]byte, st.Size)
	if _, err = io.ReadFull(f, data); err != nil {
		return nil
	}
	return data
}

func (s *Service) renderThumbnail(ctx context.Context, f *os.File, size int) ([]byte, error) {
	release, e := AcquireThumbnailSlot(ctx)
	if e != nil {
		return nil, e
	}
	defer release()
	format, _, _, e := s.probeImage(ctx, f)
	if e != nil {
		return nil, failure("thumbnail_unavailable", 422)
	}
	orientation := 1
	if format == "JPEG" {
		header, err := io.ReadAll(io.NewSectionReader(f, 0, 256<<10))
		if err != nil {
			return nil, err
		}
		orientation = exifOrientation(header)
	}
	if _, e = f.Seek(0, 0); e != nil {
		return nil, e
	}
	img, _, e := image.Decode(f)
	if e != nil {
		return nil, &Error{Code: "thumbnail_unavailable", Status: 422, Cause: e}
	}
	resized := ThumbnailPixels(img, size)
	// Premultiplied foreground over a white matte, never JPEG black.
	for i := 3; i < len(resized.Pix); i += 4 {
		if white := 255 - resized.Pix[i]; white != 0 {
			resized.Pix[i-3] += white
			resized.Pix[i-2] += white
			resized.Pix[i-1] += white
			resized.Pix[i] = 255
		}
	}
	var buffer bytes.Buffer
	if e = jpeg.Encode(&buffer, orientImage(resized, orientation), &jpeg.Options{Quality: 92}); e != nil {
		return nil, e
	}
	return buffer.Bytes(), nil
}

func exifOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return 1
	}
	for p := 2; p+4 <= len(data); {
		if data[p] != 0xff {
			return 1
		}
		marker := data[p+1]
		if marker == 0xda || marker == 0xd9 {
			return 1
		}
		size := int(binary.BigEndian.Uint16(data[p+2 : p+4]))
		if size < 2 || p+2+size > len(data) {
			return 1
		}
		if marker == 0xe1 && size >= 16 && string(data[p+4:p+10]) == "Exif\x00\x00" {
			t := data[p+10 : p+2+size]
			var order binary.ByteOrder
			if string(t[:2]) == "II" {
				order = binary.LittleEndian
			} else if string(t[:2]) == "MM" {
				order = binary.BigEndian
			} else {
				return 1
			}
			if len(t) < 8 {
				return 1
			}
			offset := int(order.Uint32(t[4:8]))
			if offset < 0 || offset+2 > len(t) {
				return 1
			}
			count := int(order.Uint16(t[offset : offset+2]))
			for i := 0; i < count; i++ {
				a := offset + 2 + i*12
				if a+12 > len(t) {
					break
				}
				if order.Uint16(t[a:a+2]) == 0x112 && order.Uint16(t[a+2:a+4]) == 3 && order.Uint32(t[a+4:a+8]) == 1 {
					v := int(order.Uint16(t[a+8 : a+10]))
					if v >= 1 && v <= 8 {
						return v
					}
				}
			}
			return 1
		}
		p += size + 2
	}
	return 1
}
func orientImage(src image.Image, o int) image.Image {
	if o == 1 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	out := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			sx, sy := x, y
			switch o {
			case 2:
				sx = w - 1 - x
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sy = h - 1 - y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8:
				sx, sy = w-1-y, x
			}
			out.Set(x, y, src.At(b.Min.X+sx, b.Min.Y+sy))
		}
	}
	return out
}

func (s *Service) HashImage(ctx context.Context, assetID string) (string, error) {
	a, e := s.GetImage(ctx, assetID)
	if e != nil {
		return "", e
	}
	if str(a, "content_sha256") != "" {
		return str(a, "content_sha256"), nil
	}
	release, e := s.LockSources(ctx, str(a, "source_id"))
	if e != nil {
		return "", e
	}
	defer release()
	f, a, e := s.OpenImage(ctx, assetID)
	if e != nil {
		return "", e
	}
	defer f.Close()
	before, e := fileStat(f)
	if e != nil {
		return "", e
	}
	if before.Size != num(a, "size_bytes") || before.Modified != num(a, "modified_ns") {
		return "", failure("source_changed", 409)
	}
	h := sha256.New()
	buf := make([]byte, 128<<10)
	for {
		if e = ctx.Err(); e != nil {
			return "", e
		}
		n, re := f.Read(buf)
		h.Write(buf[:n])
		if re == io.EOF {
			break
		}
		if re != nil {
			return "", re
		}
	}
	after, e := fileStat(f)
	if e != nil || !before.sameSnapshot(after) {
		return "", failure("source_changed", 409)
	}
	root, e := s.OpenSource(ctx, str(a, "source_id"))
	if e != nil {
		return "", e
	}
	current, e := root.Stat(str(a, "relative_path"))
	root.Close()
	if e != nil || !before.sameSnapshot(current) {
		return "", failure("source_changed", 409)
	}
	value := hex.EncodeToString(h.Sum(nil))
	e = s.db.WriteTransaction(ctx, func(tx *sql.Tx) error {
		result, e := tx.ExecContext(ctx, "UPDATE gallery_assets SET content_sha256=? WHERE id=? AND size_bytes=? AND modified_ns=? AND lifecycle_state='active' AND content_sha256=''", value, assetID, before.Size, before.Modified)
		return checkRows(result, e, "source_changed")
	})
	return value, e
}
func (s *Service) EnqueueMissingHashes(ctx context.Context, sourceID string) error {
	rows, e := s.db.QueryRows(ctx, "SELECT id FROM gallery_assets WHERE source_id=? AND lifecycle_state='active' AND content_sha256=''", sourceID)
	if e != nil {
		return e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return failure("service_stopping", 503)
	}
	for _, row := range rows {
		aid := str(row, "id")
		if !s.hashPending[aid] {
			select {
			case s.hashQueue <- aid:
				s.hashPending[aid] = true
			default:
				return nil
			}
		}
	}
	return nil
}
func (s *Service) hashWorker() {
	for {
		select {
		case <-s.ctx.Done():
			return
		case aid := <-s.hashQueue:
			_, _ = s.HashImage(s.ctx, aid)
			s.mu.Lock()
			delete(s.hashPending, aid)
			s.mu.Unlock()
		}
	}
}

// DecodeImageMetadata computes only image metadata. It is suitable for trusted
// peer modules holding a safe file, without reopening a user-supplied path.
func (s *Service) DecodeImageMetadata(ctx context.Context, f *os.File) (Row, error) {
	format, w, h, e := s.probeImage(ctx, f)
	return Row{"format": format, "width": w, "height": h}, e
}

// Oriented returns an image in display coordinates using the same EXIF
// transform as the gallery viewer. It does not resample the original.
func Oriented(src image.Image, header []byte) image.Image {
	return orientImage(src, exifOrientation(header))
}
