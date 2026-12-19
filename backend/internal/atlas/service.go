// Package atlas owns semantic-map jobs, durable results and dataset projections.
package atlas

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"ldos/backend/internal/activity"
	"ldos/backend/internal/config"
	"ldos/backend/internal/knowledge"
	"ldos/backend/internal/store"
)

const (
	LensContent = "content"
	LensStyle   = "style"
)

type Record = map[string]any
type DatasetCallbacks struct {
	StageInput func(context.Context, string, string) ([]Record, error)
	HashAsset  func(context.Context, string) (string, error)
	SetAside   func(context.Context, string, string, []string, string) (Record, error)
	PutBack    func(context.Context, string, string, []string, string) (Record, error)
}
type GalleryCallbacks struct {
	OpenImage func(context.Context, string, string) (*os.File, error)
	Thumbnail func(string, int64, int) (string, error)
	Captions  func(context.Context, []string) (map[string]string, error)
}
type Dependencies struct {
	Store              *store.Store
	Settings           config.Settings
	PythonExecutable   func() string
	KaloscopeInstalled func() bool
	Knowledge          *knowledge.Service
	Jobs               *activity.Registry
	Events             *activity.Bus
	Datasets           DatasetCallbacks
	Gallery            GalleryCallbacks
}
type Error struct {
	Status        int
	Code, Message string
	Details       any
}

func (e *Error) Error() string { return e.Message }
func failure(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}
func failureWithDetails(status int, code, message string, details any) *Error {
	return &Error{Status: status, Code: code, Message: message, Details: details}
}

func normalizeLens(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", LensContent:
		return LensContent, nil
	case LensStyle:
		return LensStyle, nil
	default:
		return "", failure(422, "validation_error", "lens 必须为 content 或 style")
	}
}

func lensKey(datasetID, lens string) string {
	if lens == LensStyle {
		return datasetID + ":" + LensStyle
	}
	return datasetID
}

func lensJobID(datasetID, lens string) string {
	if lens == LensStyle {
		return "atlas:" + datasetID + ":" + LensStyle
	}
	return "atlas:" + datasetID
}

type activeRun struct {
	dataset, lens, id, job, phase string
	options                       Record
	force                         bool
	started                       float64
	done, total                   *int
	cancel                        context.CancelFunc
	finished                      chan struct{}
}
type loadedRun struct{ meta, payload Record }
type Service struct {
	deps                       Dependencies
	ctx                        context.Context
	cancel                     context.CancelFunc
	root                       string
	mu                         sync.Mutex
	active                     map[string]*activeRun
	failures                   map[string]Record
	enabled, stopping, started bool
	gate                       chan struct{}
	wg                         sync.WaitGroup
	cacheMu                    sync.Mutex
	cache                      map[string]loadedRun
	cacheOrder                 []string
	kaloscope                  kaloscopeModel
}

var datasetID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
var runID = regexp.MustCompile(`^\d{13}-[0-9a-f]{8}$`)
var sheetName = regexp.MustCompile(`^sprites/sheet-\d{4}\.(webp|png)$`)
var phaseLabels = map[string]string{"queued": "排队中", "preparing": "整理输入", "hashing": "计算文件哈希", "read": "读取图片", "embed": "计算嵌入", "pca": "降维", "neighbors": "近邻", "layout": "布局", "cluster": "聚类", "write": "写出结果"}

func New(ctx context.Context, deps Dependencies) (*Service, error) {
	if deps.Store == nil || deps.Datasets.StageInput == nil {
		return nil, errors.New("atlas: Store and Datasets.StageInput are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	return &Service{deps: deps, ctx: ctx, cancel: cancel, root: filepath.Join(deps.Settings.RuntimeDir, "atlas"), active: map[string]*activeRun{}, failures: map[string]Record{}, enabled: deps.Settings.Dedup.Enabled, gate: make(chan struct{}, 1), cache: map[string]loadedRun{}}, nil
}
func (s *Service) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return errors.New("atlas stopped")
	}
	if s.started {
		return nil
	}
	if e := s.cleanupOrphans(s.ctx); e != nil {
		return e
	}
	s.started = true
	return nil
}
func (s *Service) Stop() error {
	s.mu.Lock()
	s.stopping = true
	s.cancel()
	for _, run := range s.active {
		run.cancel()
	}
	s.mu.Unlock()
	s.wg.Wait()
	return nil
}
func (s *Service) Enable() error { s.mu.Lock(); s.enabled = true; s.mu.Unlock(); return nil }
func (s *Service) Availability() Record {
	s.mu.Lock()
	enabled := s.enabled
	s.mu.Unlock()
	reason := ""
	if !enabled {
		reason = "dedup_disabled"
	} else if !regularFile(s.pythonExecutable()) {
		reason = "python_missing"
	} else if !regularFile(s.deps.Settings.Dedup.AtlasScript) {
		reason = "worker_missing"
	}
	res := Record{"available": reason == "", "reason": reason}
	if s.deps.KaloscopeInstalled != nil {
		res["kaloscope_installed"] = s.deps.KaloscopeInstalled()
	}
	return res
}
func regularFile(path string) bool { st, e := os.Stat(path); return e == nil && st.Mode().IsRegular() }
func (s *Service) require(ctx context.Context, id string) (Record, error) {
	if !datasetID.MatchString(id) {
		return nil, failure(404, "dataset_not_found", "数据集不存在")
	}
	r, e := s.deps.Store.QueryRow(ctx, "SELECT * FROM datasets WHERE id=? AND lifecycle_state='active'", id)
	if e != nil {
		return nil, e
	}
	if r == nil {
		return nil, failure(404, "dataset_not_found", "数据集不存在")
	}
	return r, nil
}

// CancelForDeletion cancels any in-flight Atlas runs (across all lenses) for a
// dataset being deleted and cleans up its on-disk artifacts without requiring
// lifecycle_state='active'.
func (s *Service) CancelForDeletion(ctx context.Context, id string) error {
	keys := []string{lensKey(id, LensContent), lensKey(id, LensStyle)}
	var actives []*activeRun
	s.mu.Lock()
	for _, key := range keys {
		if active := s.active[key]; active != nil {
			active.cancel()
			actives = append(actives, active)
		}
		delete(s.failures, key)
	}
	s.mu.Unlock()
	for _, active := range actives {
		select {
		case <-active.finished:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s.cacheMu.Lock()
	order := []string{}
	for _, key := range s.cacheOrder {
		if len(key) > len(id)+1 && key[:len(id)+1] == id+"/" {
			delete(s.cache, key)
		} else {
			order = append(order, key)
		}
	}
	s.cacheOrder = order
	s.cacheMu.Unlock()
	if datasetID.MatchString(id) {
		dir := filepath.Join(s.root, id)
		if safePath(dir) == nil {
			_ = os.RemoveAll(dir)
		}
	}
	return nil
}
func (s *Service) members(ctx context.Context, id string) ([]Record, error) {
	return s.deps.Datasets.StageInput(ctx, id, "export")
}
func (s *Service) runDir(id, run string) string { return filepath.Join(s.root, id, "runs", run) }
func (s *Service) publish(id, lens, status, run string) {
	if s.deps.Events != nil {
		if lens == "" {
			lens = LensContent
		}
		_, _ = s.deps.Events.Publish("atlas.updated", Record{"dataset_id": id, "lens": lens, "status": status, "run_id": run})
	}
}
func now() float64 { return float64(time.Now().UnixNano()) / 1e9 }
func clone(v Record) Record {
	out := Record{}
	for k, x := range v {
		out[k] = x
	}
	return out
}
func (s *Service) State(id string) Record {
	return s.StateForLens(id, LensContent)
}
func (s *Service) StateForLens(id, lens string) Record {
	key := lensKey(id, lens)
	s.mu.Lock()
	r := s.active[key]
	var progress, run, err any
	if r != nil {
		progress = Record{"phase": r.phase, "label": label(r.phase), "done": r.done, "total": r.total}
		run = r.id
	}
	if v := s.failures[key]; v != nil {
		err = clone(v)
	}
	s.mu.Unlock()
	return Record{"running": r != nil, "run_id": run, "progress": progress, "error": err, "availability": s.Availability()}
}
func label(phase string) string {
	if v := phaseLabels[phase]; v != "" {
		return v
	}
	return phase
}
func (s *Service) setPhase(r *activeRun, phase string, done, total *int) {
	s.mu.Lock()
	r.phase, r.done, r.total = phase, done, total
	s.mu.Unlock()
	if s.deps.Jobs != nil {
		message := label(phase)
		_, _ = s.deps.Jobs.Update(r.job, activity.UpdateOptions{Status: activity.StatusRunning, Current: done, Total: total, Message: &message})
	}
}
func (s *Service) Remove(ctx context.Context, id string, ids []string) (Record, error) {
	if _, e := s.require(ctx, id); e != nil {
		return nil, e
	}
	if s.deps.Datasets.SetAside == nil {
		return nil, failure(503, "atlas_unavailable", "数据集移除接口未连接")
	}
	return s.deps.Datasets.SetAside(ctx, id, "tag", ids, "atlas")
}
func (s *Service) Restore(ctx context.Context, id string, ids []string) (Record, error) {
	if _, e := s.require(ctx, id); e != nil {
		return nil, e
	}
	if s.deps.Datasets.PutBack == nil {
		return nil, failure(503, "atlas_unavailable", "数据集恢复接口未连接")
	}
	tagRes, e := s.deps.Datasets.PutBack(ctx, id, "tag", ids, "atlas")
	if e != nil {
		return nil, e
	}
	// Clear any legacy stage="dedup", reason="atlas" exclusions written prior to Decision 1A.
	legacyRes, e := s.deps.Datasets.PutBack(ctx, id, "dedup", ids, "atlas")
	if e != nil {
		return nil, e
	}
	legacyUpdated := int64(number(legacyRes["updated"]))
	if legacyUpdated == 0 {
		return tagRes, nil
	}
	merged := clone(legacyRes)
	seen := map[string]bool{}
	mergedIDs := []string{}
	for _, rawList := range []any{tagRes["updated_asset_ids"], legacyRes["updated_asset_ids"]} {
		switch list := rawList.(type) {
		case []string:
			for _, aid := range list {
				if aid != "" && !seen[aid] {
					seen[aid] = true
					mergedIDs = append(mergedIDs, aid)
				}
			}
		case []any:
			for _, v := range list {
				if aid := text(v); aid != "" && !seen[aid] {
					seen[aid] = true
					mergedIDs = append(mergedIDs, aid)
				}
			}
		}
	}
	merged["updated"] = int64(number(tagRes["updated"])) + legacyUpdated
	merged["updated_asset_ids"] = mergedIDs
	return merged, nil
}
