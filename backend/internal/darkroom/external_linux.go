package darkroom

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
	"ldos/backend/internal/aigateway"
	"ldos/backend/internal/datasetimages"
	"ldos/backend/internal/gallerycatalog"
	"ldos/backend/internal/imageedit"
)

const copyName = "edit.png"
const maxCopyBytes = 256 << 20
const settleTime = 350 * time.Millisecond
const copyLease = 12 * time.Hour

// The desktop opens a fixed filename by opaque ticket only. Neither a
// filesystem path nor an editor command can be supplied through HTTP.
type CopyStatus struct {
	ID        string `json:"id"`
	State     string `json:"state"`
	VersionID string `json:"version_id,omitempty"`
}
type externalCopy struct {
	mu                                sync.Mutex
	id, dataset, dir, digest, version string
	base                              datasetimages.Snapshot
	lease                             *os.File
	expiry                            *time.Timer
	last                              os.FileInfo
}

func copyFailure(code string) error { return &aigateway.Failure{Code: code} }
func copyRoot(settings string) string {
	if root := os.Getenv("LDOS_DARKROOM_DIR"); filepath.IsAbs(root) && filepath.Base(filepath.Clean(root)) == "darkroom-copies" {
		return filepath.Clean(root)
	}
	return filepath.Join(settings, "darkroom-copies")
}
func ownedDirectory(path string) bool {
	st, e := os.Lstat(path)
	return e == nil && st.IsDir() && st.Mode().Perm()&0077 == 0 && st.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}
func lockCopy(dir string) (*os.File, error) {
	if !ownedDirectory(dir) {
		return nil, copyFailure("copy_unavailable")
	}
	fd, e := unix.Open(dir, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if e != nil {
		return nil, e
	}
	if e = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); e != nil {
		unix.Close(fd)
		return nil, e
	}
	return os.NewFile(uintptr(fd), dir), nil
}

// Reclaim abandoned sessions after an unclean exit. A second backend using
// the same cache cannot clean up a live editor's files.
func reclaimCopies(root string) {
	if !ownedDirectory(root) {
		return
	}
	dirs, _ := os.ReadDir(root)
	for _, v := range dirs {
		if !v.IsDir() {
			continue
		}
		id, e := uuid.Parse(v.Name())
		if e != nil || id.String() != v.Name() {
			continue
		}
		dir := filepath.Join(root, id.String())
		if _, e = os.Lstat(filepath.Join(dir, ".ldos-edit")); e != nil {
			continue
		}
		f, e := lockCopy(dir)
		if e != nil {
			continue
		}
		_ = os.RemoveAll(dir)
		f.Close()
	}
}
func (s *Service) StartCopy(ctx context.Context, ds string, t Target) (CopyStatus, error) {
	var out CopyStatus
	ctx, done, e := s.begin(ctx, [2]string{ds, t.AssetID})
	if e != nil {
		return out, e
	}
	defer done()
	base, raw, e := s.read(ctx, ds, t)
	if e != nil {
		return out, e
	}
	data, e := imageedit.LosslessPNG(raw, nil)
	if e != nil {
		return out, e
	}
	if len(data) > maxCopyBytes {
		return out, imageedit.ErrLimit
	}
	if _, e = s.Library.Check(ctx, ds, base); e != nil {
		return out, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || ctx.Err() != nil {
		return out, context.Canceled
	}
	if len(s.copies) >= 8 {
		return out, copyFailure("image_edit_busy")
	}
	for _, existing := range s.copies {
		if existing.dataset == ds && existing.base.AssetID == t.AssetID {
			return out, copyFailure("image_edit_busy")
		}
	}
	if os.MkdirAll(s.copyDir, 0700) != nil || !ownedDirectory(s.copyDir) {
		return out, copyFailure("copy_unavailable")
	}
	id := uuid.NewString()
	dir := filepath.Join(s.copyDir, id)
	if os.Mkdir(dir, 0700) != nil {
		return out, copyFailure("copy_unavailable")
	}
	lock, e := lockCopy(dir)
	if e != nil {
		os.RemoveAll(dir)
		return out, copyFailure("copy_unavailable")
	}
	path := filepath.Join(dir, copyName)
	if os.WriteFile(filepath.Join(dir, ".ldos-edit"), nil, 0600) != nil || os.WriteFile(path, data, 0600) != nil {
		os.RemoveAll(dir)
		lock.Close()
		return out, copyFailure("copy_unavailable")
	}
	st, _ := os.Lstat(path)
	c := &externalCopy{id: id, dataset: ds, dir: dir, lease: lock, base: base, digest: datasetimages.SHA(data), last: st}
	c.expiry = time.AfterFunc(copyLease, func() { s.closeCopies(ds, "", id) })
	s.copies[id] = c
	return CopyStatus{ID: id, State: "waiting"}, nil
}

func (s *Service) closeCopies(ds, asset, id string) error {
	s.mu.Lock()
	var closing []*externalCopy
	for key, c := range s.copies {
		if (ds == "" || c.dataset == ds) && (id == "" || key == id) && (asset == "" || asset == c.base.AssetID) {
			delete(s.copies, key)
			closing = append(closing, c)
		}
	}
	s.mu.Unlock()
	var result error
	for _, c := range closing {
		c.mu.Lock()
		c.expiry.Stop()
		if err := os.RemoveAll(c.dir); err != nil {
			result = copyFailure("copy_cleanup")
		}
		c.lease.Close()
		c.lease = nil
		c.mu.Unlock()
	}
	return result
}

func sameSave(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime() == b.ModTime() && a.Sys().(*syscall.Stat_t).Ctim == b.Sys().(*syscall.Stat_t).Ctim
}

var errChanging = errors.New("saving")

func readSave(root *gallerycatalog.SafeRoot, prev os.FileInfo, force bool) ([]byte, os.FileInfo, error) {
	f, e := root.Open(copyName)
	if e != nil {
		return nil, nil, errChanging
	}
	defer f.Close()
	a, e := f.Stat()
	if e != nil || a.Size() == 0 {
		return nil, nil, errChanging
	}
	st := a.Sys().(*syscall.Stat_t)
	if st.Nlink != 1 || st.Uid != uint32(os.Geteuid()) || a.Size() > maxCopyBytes {
		return nil, nil, copyFailure("copy_unavailable")
	}
	if !force && sameSave(prev, a) {
		return nil, a, nil
	}
	raw, e := io.ReadAll(io.LimitReader(f, maxCopyBytes+1))
	if e != nil || int64(len(raw)) != a.Size() {
		return nil, nil, errChanging
	}
	b, e := f.Stat()
	if e != nil || !sameSave(a, b) {
		return nil, nil, errChanging
	}
	return raw, b, nil
}

func (s *Service) ReadCopy(ctx context.Context, ds, id string, force bool) (CopyStatus, error) {
	out := CopyStatus{ID: id, State: "saving"}
	s.mu.Lock()
	c := s.copies[id]
	s.mu.Unlock()
	if c == nil || c.dataset != ds {
		return out, copyFailure("copy_expired")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lease == nil {
		return out, copyFailure("copy_expired")
	}
	c.expiry.Reset(copyLease)
	root, e := gallerycatalog.OpenSafeRoot(c.dir)
	if e != nil {
		return out, copyFailure("copy_unavailable")
	}
	defer root.Close()
	first, st, e := readSave(root, c.last, force)
	if e == errChanging {
		return out, nil
	}
	if e != nil {
		return out, e
	}
	if first == nil || datasetimages.SHA(first) == c.digest {
		c.last = st
		out.State = "waiting"
		if c.version != "" {
			pending, err := s.Library.Pending(ctx, ds, c.base.AssetID, c.version)
			if err != nil {
				return out, err
			}
			if pending {
				out.State = "ready"
				out.VersionID = c.version
			} else {
				c.version = ""
			}
		}
		return out, nil
	}
	// A saver may write in place, rename over the PNG, or leave a truncated
	// file open. Require two identical complete reads and decode the whole file.
	select {
	case <-ctx.Done():
		return out, ctx.Err()
	case <-time.After(settleTime):
	}
	second, st2, e := readSave(root, nil, true)
	if e == errChanging {
		return out, nil
	}
	if e != nil {
		return out, e
	}
	digest := datasetimages.SHA(second)
	if !sameSave(st, st2) || digest != datasetimages.SHA(first) {
		return out, nil
	}
	data, e := imageedit.LosslessPNG(second, nil)
	if e != nil {
		out.State = "invalid"
		return out, nil
	}
	if _, e = s.Library.Check(ctx, ds, c.base); e != nil {
		return out, e
	}
	if root.AssertCurrent() != nil {
		return out, copyFailure("copy_unavailable")
	}
	if raw, _, e := readSave(root, st2, false); e != nil || raw != nil {
		return out, nil
	}
	v, e := s.Library.Add(ctx, datasetimages.Candidate{
		DatasetID: ds, Base: c.base, PNG: data, RunID: id, AttemptID: uuid.NewString(),
		Supersedes: c.version, Detail: datasetimages.Row{"method": "external"},
	})
	if e != nil {
		return out, e
	}
	c.version = v
	c.digest = digest
	c.last = st2
	out.State = "ready"
	out.VersionID = v
	return out, nil
}
