// Package datasetimages resolves gallery originals and immutable per-dataset image versions.
package datasetimages

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/google/uuid"
	"ldos/backend/internal/gallerycatalog"
	"ldos/backend/internal/imageedit"
	"ldos/backend/internal/store"
)

type Row = map[string]any
type Source interface {
	OpenImage(ctx context.Context, assetID string) (*os.File, gallerycatalog.Row, error)
	WithSources(ctx context.Context, ids []string, fn func(context.Context) error) error
}
type Library struct {
	Store       *store.Store
	Source      Source
	SettingsDir string
	Member      func(context.Context, string, string) error
	MembersTx   func(context.Context, *sql.Tx, string, []string) error
	Changed     func(string, string)
	thumbnails  thumbnailCache
}

const maxBytes = 256 << 20

var validSHA = regexp.MustCompile(`^[0-9a-f]{64}$`)
var (
	ErrConflict = errors.New("image_version_changed")
	ErrSource   = errors.New("image_original_changed")
	ErrMissing  = errors.New("image_version_missing")
	ErrData     = errors.New("image_data_invalid")
	ErrRisk     = errors.New("image_individual_review_required")
	ErrBusy     = errors.New("image_stage_running")
)

func text(v any) string { s, _ := v.(string); return s }
func num(v any) int64 {
	switch x := v.(type) {
	case int:
		return int64(x)
	case int64:
		return x
	case float64:
		return int64(x)
	}
	return 0
}
func now() float64                        { return float64(time.Now().UnixMicro()) / 1e6 }
func SHA(data []byte) string              { v := sha256.Sum256(data); return hex.EncodeToString(v[:]) }
func Directory(settingsDir string) string { return filepath.Join(settingsDir, "dataset-images") }
func root(settingsDir string, create bool) (*gallerycatalog.SafeRoot, error) {
	path := Directory(settingsDir)
	if !filepath.IsAbs(path) {
		return nil, ErrMissing
	}
	if create {
		if err := os.MkdirAll(path, 0700); err != nil {
			return nil, ErrMissing
		}
	}
	st, e := os.Lstat(path)
	if e != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return nil, ErrMissing
	}
	r, e := gallerycatalog.OpenSafeRoot(path)
	if e != nil {
		return nil, ErrMissing
	}
	return r, nil
}

// OpenBlob only takes a digest from a scoped database query. Never resolve a
// filesystem path supplied by a model, a queue item or an HTTP caller.
func OpenBlob(settingsDir, digest string) (*os.File, error) {
	if !validSHA.MatchString(digest) {
		return nil, ErrMissing
	}
	r, e := root(settingsDir, false)
	if e != nil {
		return nil, e
	}
	defer r.Close()
	f, e := r.Open(digest + ".png")
	if e != nil {
		return nil, ErrMissing
	}
	return f, nil
}
func checkedBytes(f *os.File, expected string) ([]byte, error) {
	before, e := f.Stat()
	if e != nil || !before.Mode().IsRegular() || before.Size() > maxBytes {
		return nil, ErrData
	}
	data := make([]byte, before.Size())
	if _, e = io.ReadFull(f, data); e != nil {
		return nil, ErrData
	}
	after, e := f.Stat()
	if e != nil || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) || expected != "" && SHA(data) != expected {
		return nil, ErrSource
	}
	return data, nil
}
func ReadBlob(settingsDir, digest string) ([]byte, error) {
	f, e := OpenBlob(settingsDir, digest)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	data, e := checkedBytes(f, digest)
	if e != nil {
		return nil, ErrMissing
	}
	return data, nil
}

func verifyBlob(f *os.File, size int64, sha string) error {
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxBytes+1))
	if err != nil || n != size || hex.EncodeToString(h.Sum(nil)) != sha {
		return ErrMissing
	}
	return nil
}

// Stage the PNG before taking the writer. Publish only after all SQL changes
// succeed, while another writer cannot yet adopt or replace the same digest.
func (l *Library) putBlob(ctx context.Context, id, sha string, data []byte, save func(*sql.Tx) error) error {
	r, err := root(l.SettingsDir, true)
	if err != nil {
		return err
	}
	defer r.Close()
	name := sha + ".png"
	temp := ".pending-" + id
	if err := r.CreatePrivate(temp, data); err != nil {
		return err
	}
	owned, err := r.Stat(temp)
	if err != nil {
		return err
	}
	defer r.Remove(temp, &owned)
	var publishing bool
	err = l.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
		if err := save(tx); err != nil {
			return err
		}
		if err := r.AssertCurrent(); err != nil {
			return err
		}
		f, err := r.Open(name)
		if err == nil {
			defer f.Close()
			return verifyBlob(f, int64(len(data)), sha)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return ErrMissing
		}
		publishing = true
		return r.RenameTo(temp, r, name, &owned)
	})
	if err == nil || !publishing {
		return err
	}

	// A directory sync or COMMIT can fail after rename. Reacquire the writer:
	// an intervening transaction (even in another dataset) may now own the PNG.
	cleanup := context.WithoutCancel(ctx)
	removeErr := l.Store.WriteTransaction(cleanup, func(tx *sql.Tx) error {
		var used bool
		if err := tx.QueryRowContext(cleanup, `SELECT EXISTS(SELECT 1 FROM dataset_image_versions WHERE sha256=?)`, sha).Scan(&used); err != nil || used {
			return err
		}
		return r.Remove(name, &owned)
	})
	return errors.Join(err, removeErr)
}

// Attach projects effective metadata while retaining gallery identity for
// annotations, decisions, conflict checks and explicit original exports.
func Attach(ctx context.Context, db *store.Store, dataset string, members []Row) error {
	if len(members) == 0 {
		return nil
	}
	heads, e := db.QueryRows(ctx, `SELECT h.asset_id,h.version_id,h.revision,v.sha256,v.size_bytes,v.width,v.height,v.base_content_version,v.base_sha256 FROM dataset_image_heads h LEFT JOIN dataset_image_versions v ON v.id=h.version_id AND v.dataset_id=h.dataset_id AND v.asset_id=h.asset_id WHERE h.dataset_id=?`, dataset)
	if e != nil {
		return e
	}
	if len(heads) == 0 {
		return nil
	}
	byID := make(map[string]Row, len(heads))
	for _, h := range heads {
		byID[text(h["asset_id"])] = h
	}
	for _, m := range members {
		h := byID[text(m["asset_id"])]
		if h == nil {
			continue
		}
		m["image_revision"] = h["revision"]
		m["image_version_id"] = h["version_id"]
		if h["version_id"] == "" {
			continue
		}
		if !validSHA.MatchString(text(h["sha256"])) || h["base_content_version"] != m["content_version"] || text(m["content_sha256"]) != "" && h["base_sha256"] != m["content_sha256"] {
			m["image_conflict"] = true
		}
		m["original_size_bytes"] = m["size_bytes"]
		m["original_sha256"] = h["base_sha256"]
		m["size_bytes"] = h["size_bytes"]
		m["content_sha256"] = h["sha256"]
		m["width"] = h["width"]
		m["height"] = h["height"]
		m["format"] = "png"
		m["extension"] = ".png"
	}
	return nil
}
func Private(m Row) bool { return text(m["image_version_id"]) != "" }
func CheckSource(f *os.File, m Row) error {
	if !Private(m) {
		return nil
	}
	info, err := f.Stat()
	if m["image_conflict"] == true || err != nil || info.Size() != num(m["original_size_bytes"]) || info.ModTime().UnixNano() != num(m["modified_ns"]) {
		return ErrSource
	}
	return nil
}

// Resolve verifies that the original still agrees with the base revision, then
// returns the pinned input for a native worker. A missing blob never falls back.
func Resolve(settingsDir string, m Row, original *os.File) (*os.File, error) {
	if !Private(m) {
		return original, nil
	}
	defer original.Close()
	if e := CheckSource(original, m); e != nil {
		return nil, e
	}
	return OpenBlob(settingsDir, text(m["content_sha256"]))
}

type Snapshot struct {
	AssetID        string `json:"asset_id"`
	SourceID       string `json:"source_id"`
	VersionID      string `json:"version_id"`
	Revision       int64  `json:"revision"`
	ContentVersion int64  `json:"content_version"`
	OriginalSHA    string `json:"original_sha256"`
	SHA            string `json:"sha256"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
}

func (l *Library) openOriginal(ctx context.Context, dataset, asset string) (Snapshot, *os.File, error) {
	var s Snapshot
	if err := l.Member(ctx, dataset, asset); err != nil {
		return s, nil, err
	}
	f, row, err := l.Source.OpenImage(ctx, asset)
	if err != nil {
		return s, nil, ErrSource
	}
	st, e := f.Stat()
	if e != nil || st.Size() != num(row["size_bytes"]) || st.ModTime().UnixNano() != num(row["modified_ns"]) {
		f.Close()
		return s, nil, ErrSource
	}
	s = Snapshot{AssetID: asset, SourceID: text(row["source_id"]), ContentVersion: num(row["content_version"]), OriginalSHA: text(row["content_sha256"]), Width: int(num(row["width"])), Height: int(num(row["height"]))}
	return s, f, nil
}

func (l *Library) loadHead(ctx context.Context, dataset string, s *Snapshot) error {
	head, e := l.Store.QueryRow(ctx, `SELECT version_id,revision FROM dataset_image_heads WHERE dataset_id=? AND asset_id=?`, dataset, s.AssetID)
	if e != nil {
		return e
	}
	s.VersionID = text(head["version_id"])
	s.Revision = num(head["revision"])
	return nil
}

func (l *Library) original(ctx context.Context, dataset, asset string) (Snapshot, []byte, error) {
	s, f, e := l.openOriginal(ctx, dataset, asset)
	if e != nil {
		return s, nil, e
	}
	defer f.Close()
	data, e := checkedBytes(f, s.OriginalSHA)
	if e != nil {
		return s, nil, e
	}
	if s.OriginalSHA == "" {
		s.OriginalSHA = SHA(data)
	}
	s.SHA = s.OriginalSHA
	if e = l.loadHead(ctx, dataset, &s); e != nil {
		return s, nil, e
	}
	return s, data, nil
}
func (l *Library) version(ctx context.Context, dataset, asset, id string) (Row, error) {
	v, e := l.Store.QueryRow(ctx, `SELECT * FROM dataset_image_versions WHERE dataset_id=? AND asset_id=? AND id=?`, dataset, asset, id)
	if e == nil && v == nil {
		e = ErrMissing
	}
	return v, e
}

// Read allows a specific candidate for review, the original, or the effective head.
func (l *Library) Read(ctx context.Context, dataset, asset, version string) (Snapshot, []byte, error) {
	s, data, e := l.original(ctx, dataset, asset)
	if e != nil {
		return s, nil, e
	}
	if e = l.selectVersion(ctx, dataset, &s, version); e != nil {
		return s, nil, e
	}
	if s.VersionID != "" {
		data, e = ReadBlob(l.SettingsDir, s.SHA)
	}
	return s, data, e
}

// If the catalogue has not yet hashed the original, a preview must verify the
// version's base digest against its open descriptor before first use.
func (l *Library) selectVersion(ctx context.Context, dataset string, s *Snapshot, version string) error {
	if version == "original" {
		s.VersionID = ""
		return nil
	}
	if version == "" {
		version = s.VersionID
	}
	if version == "" {
		return nil
	}
	v, e := l.version(ctx, dataset, s.AssetID, version)
	if e != nil {
		return e
	}
	base := text(v["base_sha256"])
	if num(v["base_content_version"]) != s.ContentVersion || !validSHA.MatchString(base) || s.OriginalSHA != "" && base != s.OriginalSHA {
		return ErrSource
	}
	s.OriginalSHA = base
	s.SHA = text(v["sha256"])
	s.VersionID = version
	s.Width = int(num(v["width"]))
	s.Height = int(num(v["height"]))
	return nil
}
func (l *Library) Check(ctx context.Context, dataset string, want Snapshot) ([]byte, error) {
	s, b, e := l.Read(ctx, dataset, want.AssetID, "")
	if e != nil {
		return nil, e
	}
	if s != want {
		return nil, ErrConflict
	}
	return b, nil
}

// Keep old request traces, provider options and local hashes out of review responses.
type reviewQuality struct {
	OutsideVerified bool     `json:"outside_verified"`
	Warnings        []string `json:"warnings"`
}
type reviewProducer struct {
	ID    string `json:"id,omitempty"`
	Name  string `json:"name,omitempty"`
	Model string `json:"model,omitempty"`
}
type reviewDetail struct {
	Method      string               `json:"method,omitempty"`
	Crop        *imageedit.CropRect  `json:"crop,omitempty"`
	Rounds      int                  `json:"rounds,omitempty"`
	Requests    int                  `json:"requests,omitempty"`
	Observed    bool                 `json:"observed,omitempty"`
	AutoLocated bool                 `json:"auto_located,omitempty"`
	Prompt      string               `json:"prompt,omitempty"`
	Provider    *reviewProducer      `json:"provider,omitempty"`
	Quality     *reviewQuality       `json:"quality,omitempty"`
	Selection   *imageedit.Selection `json:"selection,omitempty"`
	Blocked     string               `json:"adoption_blocked,omitempty"`
}

func reviewInfo(raw string) reviewDetail {
	var stored struct {
		reviewDetail
		Pending bool `json:"vision_pending"`
	}
	if json.Unmarshal([]byte(raw), &stored) != nil {
		return reviewDetail{Blocked: "incomplete_review"}
	}
	d := stored.reviewDetail
	d.Blocked = ""
	if d.Quality != nil && d.Quality.Warnings == nil {
		d.Quality.Warnings = []string{}
	}
	if d.Selection != nil {
		switch {
		case len(d.Selection.Strokes) == 0:
			d.Selection = nil
		case d.Selection.Validate() != nil:
			d.Selection = nil
			d.Blocked = "unverified_mask"
		case d.Quality == nil || !d.Quality.OutsideVerified:
			d.Blocked = "unverified_mask"
		}
	}
	if stored.Pending && d.Blocked == "" {
		d.Blocked = "incomplete_review"
	}
	return d
}

func (l *Library) List(ctx context.Context, dataset, asset string) ([]Row, error) {
	q := `SELECT v.id,v.dataset_id,v.asset_id,v.parent_id,v.base_content_version,v.base_revision,v.width,v.height,v.state,v.detail_json,v.created_at,coalesce(h.version_id,'') AS current_id,coalesce(h.revision,0) AS revision FROM dataset_image_versions v LEFT JOIN dataset_image_heads h ON h.dataset_id=v.dataset_id AND h.asset_id=v.asset_id WHERE v.dataset_id=?`
	args := []any{dataset}
	if asset != "" {
		q += " AND v.asset_id=?"
		args = append(args, asset)
	}
	q += " ORDER BY v.created_at DESC,v.id DESC"
	if asset == "" {
		q += " LIMIT 5000"
	}
	rows, e := l.Store.QueryRows(ctx, q, args...)
	if e != nil {
		return nil, e
	}
	for _, r := range rows {
		r["detail"] = reviewInfo(text(r["detail_json"]))
		delete(r, "detail_json")
		r["current"] = r["current_id"] == r["id"]
	}
	if rows == nil {
		rows = []Row{}
	}
	return rows, nil
}
func (l *Library) History(ctx context.Context, dataset, asset string) ([]Row, error) {
	return l.Store.QueryRows(ctx, "SELECT dataset_id,asset_id,revision,previous_id,version_id,created_at FROM dataset_image_history WHERE dataset_id=? AND asset_id=? ORDER BY revision DESC", dataset, asset)
}

type Candidate struct {
	DatasetID, RunID, AttemptID string
	Supersedes                  string
	Base                        Snapshot
	PNG                         []byte
	Detail                      Row
	Risk                        bool
}

func (l *Library) Add(ctx context.Context, c Candidate) (string, error) {
	return l.add(ctx, c, false)
}

// Pending distinguishes an unchanged editor save from one already dismissed
// in review. Rejecting a candidate does not end the external editing session.
func (l *Library) Pending(ctx context.Context, dataset, asset, version string) (bool, error) {
	row, err := l.Store.QueryRow(ctx, `SELECT 1 FROM dataset_image_versions WHERE dataset_id=? AND asset_id=? AND id=? AND state IN ('candidate','risk')`, dataset, asset, version)
	return row != nil, err
}

// A crop is a single, explicit local edit. Its version, head, history and
// stage invalidations are committed together, or none of them are visible.
func (l *Library) Crop(ctx context.Context, dataset string, base Snapshot, box imageedit.CropRect) (string, error) {
	raw, e := l.Check(ctx, dataset, base)
	if e != nil {
		return "", e
	}
	cropped, e := imageedit.LosslessPNG(raw, &box)
	if e != nil {
		return "", e
	}
	var id string
	e = l.Source.WithSources(ctx, []string{base.SourceID}, func(ctx context.Context) error {
		if _, err := l.Check(ctx, dataset, base); err != nil {
			return err
		}
		run := uuid.NewString()
		var err error
		id, err = l.add(ctx, Candidate{DatasetID: dataset, Base: base, RunID: run, AttemptID: run, PNG: cropped, Detail: Row{"method": "crop", "crop": box}}, true)
		return err
	})
	return id, e
}

func (l *Library) add(ctx context.Context, c Candidate, crop bool) (string, error) {
	s := c.Base
	cfg, e := png.DecodeConfig(bytes.NewReader(c.PNG))
	if e != nil || cfg.Width < 1 || cfg.Height < 1 || int64(cfg.Width)*int64(cfg.Height) > 100000000 {
		return "", ErrData
	}
	if len(c.PNG) > maxBytes {
		return "", ErrData
	}
	detail, e := json.Marshal(c.Detail)
	if e != nil {
		return "", e
	}
	sha := SHA(c.PNG)
	id := uuid.NewString()
	state := "candidate"
	if crop {
		state = "accepted"
	} else if c.Risk || sha == s.SHA || hasWarnings(reviewInfo(string(detail))) {
		state = "risk"
	}
	e = l.putBlob(ctx, id, sha, c.PNG, func(tx *sql.Tx) error {
		if e := l.MembersTx(ctx, tx, c.DatasetID, []string{s.AssetID}); e != nil {
			return e
		}
		if e := checkHead(ctx, tx, c.DatasetID, s); e != nil {
			return e
		}
		if crop {
			if err := checkStage(ctx, tx, c.DatasetID); err != nil {
				return err
			}
		}
		_, e := tx.ExecContext(ctx, `INSERT INTO dataset_image_versions(id,dataset_id,asset_id,run_id,attempt_id,parent_id,base_content_version,base_sha256,base_revision,sha256,size_bytes,width,height,state,detail_json,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, c.DatasetID, s.AssetID, c.RunID, c.AttemptID, s.VersionID, s.ContentVersion, s.OriginalSHA, s.Revision, sha, len(c.PNG), cfg.Width, cfg.Height, state, string(detail), now())
		if e != nil {
			return e
		}
		if c.Supersedes != "" {
			// A manual rejection may have won the race. Never demote an
			// adopted version or replace a save from another editor session.
			res, err := tx.ExecContext(ctx, `UPDATE dataset_image_versions SET state='rejected'
				WHERE id=? AND dataset_id=? AND asset_id=? AND run_id=? AND base_revision=?
				AND state IN ('candidate','risk','rejected')`, c.Supersedes, c.DatasetID, s.AssetID, c.RunID, s.Revision)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return ErrConflict
			}
		}
		if !crop {
			return nil
		}
		if e := setHead(ctx, tx, c.DatasetID, s, id); e != nil {
			return e
		}
		return invalidateStages(ctx, tx, c.DatasetID)
	})
	if e != nil {
		return "", e
	}
	if l.Changed != nil {
		if crop {
			l.Changed(c.DatasetID, "image_adopt")
		} else {
			l.Changed(c.DatasetID, "image_candidate")
		}
	}
	return id, nil
}
func checkHead(ctx context.Context, tx *sql.Tx, dataset string, s Snapshot) error {
	var count int
	e := tx.QueryRowContext(ctx, `SELECT count(*) FROM gallery_assets a LEFT JOIN dataset_image_heads h ON h.asset_id=a.id AND h.dataset_id=? WHERE a.id=? AND a.source_id=? AND a.lifecycle_state='active' AND a.content_version=? AND (a.content_sha256='' OR a.content_sha256=?) AND coalesce(h.version_id,'')=? AND coalesce(h.revision,0)=?`, dataset, s.AssetID, s.SourceID, s.ContentVersion, s.OriginalSHA, s.VersionID, s.Revision).Scan(&count)
	if e != nil {
		return e
	}
	if count != 1 {
		return ErrConflict
	}
	return nil
}

type Decision struct {
	AssetID         string `json:"asset_id"`
	VersionID       string `json:"version_id"`
	Revision        int64  `json:"revision"`
	AcknowledgeRisk bool   `json:"acknowledge_risk,omitempty"`
}

func (l *Library) Decide(ctx context.Context, dataset, action string, items []Decision) error {
	if len(items) < 1 || len(items) > 5000 || !slices.Contains([]string{"adopt", "reject", "restore", "undo"}, action) {
		return ErrConflict
	}
	ids := []string{}
	sources := []string{}
	seen := map[string]bool{}
	for _, d := range items {
		if d.AssetID == "" || seen[d.AssetID] || d.Revision < 0 || (action == "adopt" || action == "reject") && d.VersionID == "" {
			return ErrConflict
		}
		seen[d.AssetID] = true
		ids = append(ids, d.AssetID)
		a, e := l.Store.QueryRow(ctx, "SELECT source_id FROM gallery_assets WHERE id=?", d.AssetID)
		if e != nil {
			return e
		}
		if a == nil {
			return ErrMissing
		}
		sources = append(sources, text(a["source_id"]))
	}
	e := l.Source.WithSources(ctx, sources, func(ctx context.Context) error {
		snapshots := make([]Snapshot, len(items))
		for i, d := range items {
			s, original, e := l.original(ctx, dataset, d.AssetID)
			if e != nil {
				return e
			}
			if s.Revision != d.Revision || s.SourceID != sources[i] {
				return ErrConflict
			}
			if action == "undo" {
				prev, e := l.Store.QueryRow(ctx, "SELECT previous_id FROM dataset_image_history WHERE dataset_id=? AND asset_id=? AND revision=?", dataset, d.AssetID, s.Revision)
				if e != nil {
					return e
				}
				if prev == nil {
					return ErrConflict
				}
				d.VersionID = text(prev["previous_id"])
				items[i] = d
			}
			if d.VersionID != "" {
				v, e := l.version(ctx, dataset, d.AssetID, d.VersionID)
				if e != nil {
					return e
				}
				if v["base_sha256"] != s.OriginalSHA || num(v["base_content_version"]) != s.ContentVersion {
					return ErrSource
				}
				if action != "reject" {
					if err := l.checkReview(ctx, dataset, v, original); err != nil {
						return err
					}
				}
			}
			snapshots[i] = s
		}
		return l.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
			if e := l.MembersTx(ctx, tx, dataset, ids); e != nil {
				return e
			}
			if action != "reject" {
				if e := checkStage(ctx, tx, dataset); e != nil {
					return e
				}
			}
			for i, d := range items {
				s := snapshots[i]
				if e := checkHead(ctx, tx, dataset, s); e != nil {
					return e
				}
				if s.VersionID == d.VersionID {
					return ErrConflict
				}
				if d.VersionID != "" {
					var state, parent string
					var rev int64
					var detail string
					if e := tx.QueryRowContext(ctx, `SELECT state,parent_id,base_revision,detail_json FROM dataset_image_versions WHERE id=? AND dataset_id=? AND asset_id=?`, d.VersionID, dataset, d.AssetID).Scan(&state, &parent, &rev, &detail); e != nil {
						return ErrMissing
					}
					if action == "restore" || action == "undo" {
						if state != "accepted" {
							return ErrConflict
						}
					} else {
						if state != "candidate" && state != "risk" {
							return ErrConflict
						}
						if action == "adopt" && (parent != s.VersionID || rev != s.Revision) {
							return ErrConflict
						}
						if action == "adopt" && (reviewInfo(detail).Blocked != "" || (state == "risk" || hasWarnings(reviewInfo(detail))) && (len(items) != 1 || !d.AcknowledgeRisk)) {
							return ErrRisk
						}
						next := "accepted"
						if action == "reject" {
							next = "rejected"
						}
						if _, e := tx.ExecContext(ctx, "UPDATE dataset_image_versions SET state=? WHERE id=?", next, d.VersionID); e != nil {
							return e
						}
					}
				}
				if action == "reject" {
					continue
				}
				if e := setHead(ctx, tx, dataset, s, d.VersionID); e != nil {
					return e
				}
			}
			if action != "reject" {
				return invalidateStages(ctx, tx, dataset)
			}
			_, e := tx.ExecContext(ctx, "UPDATE datasets SET updated_at=? WHERE id=?", now(), dataset)
			return e
		})
	})
	if e == nil && l.Changed != nil {
		l.Changed(dataset, "image_"+action)
	}
	return e
}
func ThumbnailURL(dataset string, m Row) string {
	return fmt.Sprintf("/api/v1/datasets/%s/assets/%s/thumbnail?size=256&rev=%d", dataset, text(m["asset_id"]), num(m["image_revision"]))
}

// WorkerFile verifies a private immutable input before handing its path to
// existing offline workers. The caller separately checks the gallery source.
func WorkerFile(settingsDir string, m Row) (string, os.FileInfo, error) {
	if !Private(m) || m["image_conflict"] == true {
		return "", nil, ErrSource
	}
	sha := text(m["content_sha256"])
	f, e := OpenBlob(settingsDir, sha)
	if e != nil {
		return "", nil, e
	}
	defer f.Close()
	if e := verifyBlob(f, num(m["size_bytes"]), sha); e != nil {
		return "", nil, e
	}
	st, e := f.Stat()
	if e != nil {
		return "", nil, e
	}
	return filepath.Join(Directory(settingsDir), sha+".png"), st, nil
}

func hasWarnings(info reviewDetail) bool {
	return info.Quality != nil && len(info.Quality.Warnings) > 0
}
func checkStage(ctx context.Context, tx *sql.Tx, dataset string) error {
	var active int
	if e := tx.QueryRowContext(ctx, "SELECT count(*) FROM dataset_stage_runs WHERE dataset_id=? AND stage IN ('clean','dedup','tag') AND status='running'", dataset).Scan(&active); e != nil {
		return e
	}
	if active > 0 {
		return ErrBusy
	}
	return nil
}
func setHead(ctx context.Context, tx *sql.Tx, dataset string, s Snapshot, version string) error {
	t := now()
	if _, e := tx.ExecContext(ctx, `INSERT INTO dataset_image_heads(dataset_id,asset_id,version_id,revision,updated_at) VALUES(?,?,?,?,?) ON CONFLICT(dataset_id,asset_id) DO UPDATE SET version_id=excluded.version_id,revision=excluded.revision,updated_at=excluded.updated_at`, dataset, s.AssetID, version, s.Revision+1, t); e != nil {
		return e
	}
	if _, e := tx.ExecContext(ctx, `INSERT INTO dataset_image_history(dataset_id,asset_id,revision,previous_id,version_id,created_at) VALUES(?,?,?,?,?,?)`, dataset, s.AssetID, s.Revision+1, s.VersionID, version, t); e != nil {
		return e
	}
	return nil
}
func invalidateStages(ctx context.Context, tx *sql.Tx, dataset string) error {
	// Findings remain readable as history. Only automatic exclusions lose their authority.

	if _, e := tx.ExecContext(ctx, "UPDATE dataset_stage_state SET active_run_id='',updated_at=? WHERE dataset_id=? AND stage IN ('clean','dedup','tag')", now(), dataset); e != nil {
		return e
	}
	_, e := tx.ExecContext(ctx, "UPDATE datasets SET updated_at=? WHERE id=?", now(), dataset)
	return e
}

// Never trust a stored checkmark alone. Re-verify the exact immutable PNG
// against its actual parent, even on a later restore. AcknowledgeRisk only
// covers soft warnings and can never waive this check.
func (l *Library) checkReview(ctx context.Context, dataset string, v Row, original []byte) error {
	info := reviewInfo(text(v["detail_json"]))
	if info.Blocked != "" {
		return ErrRisk
	}
	data, err := ReadBlob(l.SettingsDir, text(v["sha256"]))
	if err != nil || info.Selection == nil {
		return err
	}
	if id := text(v["parent_id"]); id != "" {
		parent, e := l.version(ctx, dataset, text(v["asset_id"]), id)
		if e != nil {
			return e
		}
		if parent["state"] != "accepted" || parent["base_sha256"] != v["base_sha256"] {
			return ErrConflict
		}
		original, err = ReadBlob(l.SettingsDir, text(parent["sha256"]))
		if err != nil {
			return err
		}
	}
	return imageedit.CheckOutside(original, data, *info.Selection)
}
