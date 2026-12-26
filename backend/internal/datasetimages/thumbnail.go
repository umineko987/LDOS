package datasetimages

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"sync"

	"ldos/backend/internal/gallerycatalog"
	"ldos/backend/internal/imageedit"
)

// A private derivative never enters the gallery disk cache. Count backing
// storage (not just encoded lengths) and also cap metadata for tiny images.
const thumbnailBudget = 32 << 20

type thumbnailCache struct {
	mu    sync.Mutex
	items map[string][]byte
	order []string
	bytes int
}

func (c *thumbnailCache) get(key string) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.items[key]
}

// Inserts are serialized per asset by LockThumbnail, including the lookup.
func (c *thumbnailCache) put(key string, data []byte) {
	if cap(data) > thumbnailBudget {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		c.items = make(map[string][]byte)
	}
	for c.bytes+cap(data) > thumbnailBudget || len(c.order) >= 512 {
		old := c.order[0]
		c.bytes -= cap(c.items[old])
		delete(c.items, old)
		c.order[0] = ""
		c.order = c.order[1:]
	}
	c.items[key] = data
	c.bytes += cap(data)
	c.order = append(c.order, key)
}

type thumbnailInput struct {
	source, blob *os.File
	snapshot     Snapshot
	etag         string
}

func (in *thumbnailInput) close() {
	in.source.Close()
	if in.blob != nil {
		in.blob.Close()
	}
}

// Every lookup, including a conditional GET, resolves the live member and the
// scoped version through the same checks as Read. A hit is valid only for the
// exact descriptors whose contents were verified on the first render.
func (l *Library) openThumbnail(ctx context.Context, dataset, asset, version, revision string, size int) (*thumbnailInput, error) {
	s, source, err := l.openOriginal(ctx, dataset, asset)
	if err != nil {
		return nil, err
	}
	in := &thumbnailInput{source: source}
	if err = l.loadHead(ctx, dataset, &s); err != nil {
		in.close()
		return nil, err
	}
	if err = l.selectVersion(ctx, dataset, &s, version); err != nil {
		in.close()
		return nil, err
	}
	if revision != "" && revision != strconv.FormatInt(s.Revision, 10) {
		in.close()
		return nil, ErrConflict
	}
	original, err := gallerycatalog.ThumbnailStamp(source)
	if err != nil {
		in.close()
		return nil, ErrSource
	}
	var blob string
	if s.VersionID != "" {
		in.blob, err = OpenBlob(l.SettingsDir, s.SHA)
		if err != nil {
			in.close()
			return nil, err
		}
		blob, err = gallerycatalog.ThumbnailStamp(in.blob)
		if err != nil {
			in.close()
			return nil, ErrMissing
		}
	}
	in.snapshot = s
	in.etag = `"` + SHA([]byte(fmt.Sprintf("catrom-png-v2:%q:%#v:%s:%s:%d", dataset, s, original, blob, size))) + `"`
	return in, nil
}

func (in *thumbnailInput) read() ([]byte, error) {
	if in.blob == nil {
		return checkedBytes(in.source, in.snapshot.OriginalSHA)
	}
	// Stream the original digest rather than retaining a second image's bytes.
	st, err := in.source.Stat()
	if err != nil || st.Size() > maxBytes || verifyBlob(in.source, st.Size(), in.snapshot.OriginalSHA) != nil {
		return nil, ErrSource
	}
	raw, err := checkedBytes(in.blob, in.snapshot.SHA)
	if err != nil {
		return nil, ErrMissing
	}
	return raw, nil
}

func (l *Library) Thumbnail(ctx context.Context, dataset, asset, version, revision string, size int, ifNoneMatch string) ([]byte, string, error) {
	if !gallerycatalog.ValidThumbnailSize(size) {
		return nil, "", ErrData
	}
	unlock, err := gallerycatalog.LockThumbnail(ctx, asset)
	if err != nil {
		return nil, "", err
	}
	defer unlock()
	in, err := l.openThumbnail(ctx, dataset, asset, version, revision, size)
	if err != nil {
		return nil, "", err
	}
	defer in.close()
	if data := l.thumbnails.get(in.etag); data != nil {
		return data, in.etag, nil
	}
	release, err := gallerycatalog.AcquireThumbnailSlot(ctx)
	if err != nil {
		return nil, "", err
	}
	defer release()
	raw, err := in.read()
	if err != nil {
		return nil, "", err
	}
	var data []byte
	if ifNoneMatch != in.etag {
		data, err = imageedit.EncodeThumbnail(raw, size)
		if err != nil {
			return nil, "", err
		}
	}
	// The source, membership or head could change while waiting or decoding.
	current, err := l.openThumbnail(ctx, dataset, asset, version, revision, size)
	if err != nil {
		return nil, "", err
	}
	current.close()
	if current.etag != in.etag {
		return nil, "", ErrConflict
	}
	if data != nil {
		l.thumbnails.put(in.etag, data)
	}
	return data, in.etag, nil
}
