package nativesites

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"strings"
	"time"

	_ "golang.org/x/image/webp"
	"golang.org/x/sys/unix"
)

const maxDownloadProvenance = 256 << 10 // matches the catalog's sidecar read limit

var errDownloadConflict = errors.New("native download position already exists without a matching image and sidecar")

type downloadProvenance struct {
	Site              string   `json:"site"`
	WorkID            string   `json:"work_id"`
	Page              int      `json:"page"`
	SourceURL         string   `json:"source_url"`
	Quality           string   `json:"quality"`
	Author            string   `json:"author"`
	Title             string   `json:"title"`
	Tags              []string `json:"tags"`
	Date              string   `json:"date"`
	Artists           []string `json:"artists,omitempty"`
	Characters        []string `json:"characters,omitempty"`
	Copyrights        []string `json:"copyrights,omitempty"`
	MetaTags          []string `json:"meta_tags,omitempty"`
	Rating            string   `json:"rating,omitempty"`
	Score             *int     `json:"score,omitempty"`
	UpstreamSourceURL string   `json:"upstream_source_url,omitempty"`
}

// Open every path component without symlinks. Subsequent operations use the
// directory descriptors so a path replacement cannot redirect file writes.
func openDownloadRoot(absolute string) (*os.File, error) {
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	dir := os.NewFile(uintptr(fd), "/")
	for component := range strings.SplitSeq(strings.TrimPrefix(absolute, "/"), "/") {
		if component == "" {
			continue
		}
		next, err := openDownloadDir(dir, component, true)
		dir.Close()
		if err != nil {
			return nil, err
		}
		dir = next
	}
	return dir, nil
}

func openDownloadDir(parent *os.File, name string, create bool) (*os.File, error) {
	flags := unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC | unix.O_NOFOLLOW
	fd, err := unix.Openat(int(parent.Fd()), name, flags, 0)
	if create && errors.Is(err, unix.ENOENT) {
		if err := unix.Mkdirat(int(parent.Fd()), name, 0755); err != nil && !errors.Is(err, unix.EEXIST) {
			return nil, err
		}
		fd, err = unix.Openat(int(parent.Fd()), name, flags, 0)
	}
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func downloadPosition(ctx context.Context, c *Client, root *os.File, site, work, page, stem string, media Media, declaration string, meta downloadProvenance, idle time.Duration) (string, error) {
	siteDir, err := openDownloadDir(root, site, true)
	if err != nil {
		return "", err
	}
	defer siteDir.Close()
	workDir, err := openDownloadDir(siteDir, work, true)
	if err != nil {
		return "", err
	}
	defer workDir.Close()
	name, err := existingDownload(workDir, page, stem, meta)
	if !errors.Is(err, os.ErrNotExist) {
		return name, err
	}

	resp, reader, ext, err := downloadMedia(ctx, c, site, media, declaration, idle)
	if ext == "" {
		return "", err
	}
	defer resp.Body.Close()
	name = stem + "." + ext
	data, err := json.Marshal(meta)
	if err != nil {
		return "", err
	}
	if len(data) > maxDownloadProvenance {
		return "", errors.New("native image provenance exceeds sidecar size limit")
	}
	// Stage a pair in the catalog's reserved temporary namespace. Publish the
	// directory in one no-replace operation, never exposing half of the pair.
	temp := ".ldos-copy-native-" + rand.Text()
	workFD := int(workDir.Fd())
	if err := unix.Mkdirat(workFD, temp, 0755); err != nil {
		return "", err
	}
	stage, err := openDownloadDir(workDir, temp, false)
	if err != nil {
		unix.Unlinkat(workFD, temp, unix.AT_REMOVEDIR)
		return "", err
	}
	defer stage.Close()
	committed := false
	defer func() {
		if !committed {
			unix.Unlinkat(int(stage.Fd()), name, 0)
			unix.Unlinkat(int(stage.Fd()), name+".json", 0)
			unix.Unlinkat(workFD, temp, unix.AT_REMOVEDIR)
		}
	}()
	if err := writeDownloadImage(ctx, stage, name, reader, resp.ContentLength); err != nil {
		return "", err
	}
	if err := writeDownloadSidecar(stage, name+".json", data); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	err = unix.Renameat2(workFD, temp, workFD, page, unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.EEXIST) {
		return existingDownload(workDir, page, stem, meta)
	}
	if err != nil {
		return "", err
	}
	committed = true
	return name, nil
}

// Only a previously committed, regular image and its identity-matching sidecar
// may be replayed on retry. A conflict is never replaced or reported as success.
func existingDownload(workDir *os.File, page, stem string, want downloadProvenance) (string, error) {
	dir, err := openDownloadDir(workDir, page, false)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	var name string
	for _, ext := range []string{"jpg", "jpeg", "png", "webp"} {
		candidate := stem + "." + ext
		var st unix.Stat_t
		err := unix.Fstatat(int(dir.Fd()), candidate, &st, unix.AT_SYMLINK_NOFOLLOW)
		if errors.Is(err, unix.ENOENT) {
			continue
		}
		if err != nil {
			return "", err
		}
		if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size == 0 || name != "" {
			return "", errDownloadConflict
		}
		name = candidate
	}
	if name == "" {
		return "", errDownloadConflict
	}
	fd, err := unix.Openat(int(dir.Fd()), name+".json", unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", errDownloadConflict
	}
	f := os.NewFile(uintptr(fd), name+".json")
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxDownloadProvenance {
		return "", errDownloadConflict
	}
	data, err := io.ReadAll(io.LimitReader(f, maxDownloadProvenance+1))
	var got downloadProvenance
	if err != nil || len(data) > maxDownloadProvenance || json.Unmarshal(data, &got) != nil || got.Site != want.Site || got.WorkID != want.WorkID || got.Page != want.Page {
		return "", errDownloadConflict
	}
	return name, nil
}

func createDownloadFile(dir *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0644)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func writeDownloadImage(ctx context.Context, dir *os.File, name string, r io.Reader, length int64) error {
	f, err := createDownloadFile(dir, name)
	if err != nil {
		return err
	}
	defer f.Close()
	n, err := io.Copy(f, downloadReader{ctx: ctx, r: r})
	if err == nil && length > 0 && n != length {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	// Reject signatures followed by a malformed image header without allocating
	// a decoded pixel buffer or keeping the transfer in memory.
	if _, _, err := image.DecodeConfig(f); err != nil {
		return errors.New("site returned an invalid image header")
	}
	return f.Close()
}

func writeDownloadSidecar(dir *os.File, name string, data []byte) error {
	f, err := createDownloadFile(dir, name)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

type downloadReader struct {
	ctx context.Context
	r   io.Reader
}

func (r downloadReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
