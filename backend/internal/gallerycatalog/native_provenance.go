package gallerycatalog

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// NativeImageKey identifies the source position, not an extractor task or a batch.
type NativeImageKey struct {
	Site   string `json:"site"`
	WorkID string `json:"work_id"`
	Page   int    `json:"page"`
}

// NativeProvenance is projected independently of the editable .txt annotation.
type NativeProvenance struct {
	NativeImageKey
	SourceURL string   `json:"source_url,omitempty"`
	Title     string   `json:"title,omitempty"`
	Author    string   `json:"author,omitempty"`
	Tags      []string `json:"tags,omitempty"`
	Date      string   `json:"date,omitempty"`
	Quality   string   `json:"quality,omitempty"`
}

// IndexedImageExists checks the image still matches the catalog snapshot.
func (r *SafeRoot) IndexedImageExists(relative string, size, modified int64) bool {
	st, err := r.Stat(relative)
	return err == nil && st.Mode&unix.S_IFMT == unix.S_IFREG && st.Size == size && st.Modified == modified && size > 0
}

// ReadNativeProvenance only accepts sidecars for a still-live indexed image.
// A missing, stale, unsafe, or malformed pair cannot suppress collection.
func (r *SafeRoot) ReadNativeProvenance(relative string, size, modified int64) *NativeProvenance {
	if !SupportedImage(relative) || !r.IndexedImageExists(relative, size, modified) {
		return nil
	}
	p, _ := r.readNativeProvenance(relative)
	return p
}

// Only an adjacent native sidecar in its stated work/page directory belongs to
// the image. Support renaming its stem without treating unrelated JSON as owned.
func (r *SafeRoot) readNativeProvenance(relative string) (*NativeProvenance, fileIdentity) {
	f, err := r.Open(relative + ".json")
	if err != nil {
		return nil, fileIdentity{}
	}
	defer f.Close()
	before, err := fileStat(f)
	if err != nil {
		return nil, fileIdentity{}
	}
	const maxBytes = 256 << 10
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	var p NativeProvenance
	if err != nil || len(data) > maxBytes || json.Unmarshal(data, &p) != nil || strings.TrimSpace(p.WorkID) == "" || p.Page < 1 {
		return nil, fileIdentity{}
	}
	after, err := fileStat(f)
	if err != nil || !before.sameSnapshot(after) {
		return nil, fileIdentity{}
	}
	switch p.Site {
	case "danbooru", "pixiv", "twitter", "exhentai", "pawchive":
	default:
		return nil, fileIdentity{}
	}
	expectedDir := filepath.Join(p.Site, "work-"+url.QueryEscape(p.WorkID), fmt.Sprintf("page-%06d", p.Page))
	if !strings.HasSuffix(filepath.Dir(filepath.Join(r.path, relative)), "/"+expectedDir) {
		return nil, fileIdentity{}
	}
	if u, err := url.Parse(p.SourceURL); err != nil || u.User != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		p.SourceURL = ""
	}
	return &p, before
}
