package darkroom

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"ldos/backend/internal/aigateway"
	"ldos/backend/internal/aiworkbench"
	"ldos/backend/internal/datasetimages"
	"ldos/backend/internal/datasets"
	"ldos/backend/internal/imageedit"
)

type EditTarget struct {
	Target
	Mode      string               `json:"mode"`
	Selection *imageedit.Selection `json:"selection,omitempty"`
}
type Batch struct {
	RequestID        string       `json:"request_id"`
	ProviderID       string       `json:"provider_id"`
	ProviderRevision int          `json:"provider_revision"`
	ObserverID       string       `json:"observer_id,omitempty"`
	ObserverRevision int          `json:"observer_revision,omitempty"`
	Prompt           string       `json:"prompt"`
	MaxRounds        int          `json:"max_rounds"`
	MaxRequests      int          `json:"max_requests"`
	Items            []EditTarget `json:"items"`
}
type ItemProgress struct {
	AssetID   string `json:"asset_id"`
	State     string `json:"state"`
	Round     int    `json:"round"`
	Requests  int    `json:"requests"`
	VersionID string `json:"version_id,omitempty"`
	Issue     string `json:"issue,omitempty"`
	Uncertain bool   `json:"uncertain,omitempty"`
}
type Progress struct {
	RequestID   string         `json:"request_id"`
	State       string         `json:"state"`
	MaxRounds   int            `json:"max_rounds"`
	MaxRequests int            `json:"max_requests"`
	Requests    int            `json:"requests"`
	Items       []ItemProgress `json:"items"`
}

// A run is in memory for progress only. The immutable results and one-shot
// receipt survive restart. No task is ever replayed when opening a dataset.
type run struct {
	mu     sync.Mutex
	state  Progress
	cancel context.CancelFunc
	done   chan struct{}
}

func (r *run) snapshot() Progress {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.state
	p.Items = slices.Clone(p.Items)
	return p
}
func (r *run) update(i int, state string, round int, issue *aigateway.Failure, version string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	item := &r.state.Items[i]
	item.State = state
	if issue != nil {
		item.Issue, item.Uncertain = issue.Code, issue.Uncertain
		if issue.Parameter == "private_input" {
			item.Issue = "private_input"
		}
	}
	item.VersionID = version
	if round > 0 {
		item.Round = round
	}
}
func (r *run) dispatch(ctx context.Context, i int, stage string, round int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ctx.Err() != nil || r.state.State != "running" {
		return context.Canceled
	}
	if r.state.Requests >= r.state.MaxRequests || round > r.state.MaxRounds {
		return aigateway.Invalid("request_limit")
	}
	r.state.Requests++
	item := &r.state.Items[i]
	item.State = stage
	item.Round = round
	item.Requests++
	return nil
}
func validRequest(id string) bool {
	k, e := uuid.Parse(id)
	return e == nil && k.String() == id && k != uuid.Nil
}
func (b Batch) validate() error {
	if !validRequest(b.RequestID) || b.ProviderID == "" || b.ProviderRevision < 1 || len(b.Items) < 1 || len(b.Items) > 100 || b.MaxRounds < 1 || b.MaxRounds > 3 || strings.TrimSpace(b.Prompt) == "" || utf8.RuneCountInString(b.Prompt) > 2000 {
		return aigateway.Invalid("image_edit")
	}
	if aiworkbench.SensitiveText(b.Prompt) {
		return aigateway.Invalid("private_input")
	}
	vision := b.ObserverID != ""
	if !vision && (b.ObserverRevision != 0 || b.MaxRounds != 1) || vision && b.ObserverRevision < 1 {
		return aigateway.Invalid("observer")
	}
	seen := map[string]bool{}
	cost := 0
	for _, t := range b.Items {
		if e := t.validate(); e != nil {
			return e
		}
		if seen[t.AssetID] {
			return aigateway.Invalid("duplicate")
		}
		seen[t.AssetID] = true
		switch t.Mode {
		case "local":
			if t.Selection == nil {
				return imageedit.ErrEmpty
			}
			if e := t.Selection.Validate(); e != nil {
				return e
			}
		case "auto":
			if !vision || t.Selection != nil {
				return imageedit.ErrMask
			}
			cost++
		case "whole":
			if t.Selection != nil {
				return imageedit.ErrMask
			}
		default:
			return aigateway.Invalid("mode")
		}
		cost += b.MaxRounds
		if vision {
			cost += b.MaxRounds
		}
	}
	if cost != b.MaxRequests {
		return aigateway.Invalid("request_limit")
	}
	return nil
}
func (s *Service) profiles(ctx context.Context, b Batch) (aigateway.Profile, *aigateway.Profile, error) {
	p, e := s.Gateway.WorkbenchProfile(ctx, aigateway.ImageCapability, b.ProviderID, b.ProviderRevision)
	if e != nil || b.ObserverID == "" {
		return p, nil, e
	}
	role := aigateway.TextCapability
	if b.ObserverID == p.ID {
		role = aigateway.ImageCapability
	}
	v, e := s.Gateway.WorkbenchProfile(ctx, role, b.ObserverID, b.ObserverRevision)
	if e != nil {
		return p, nil, e
	}
	if !v.CanObserve() {
		return p, nil, &aigateway.Failure{Code: "observer_unavailable"}
	}
	return p, &v, nil
}
func (s *Service) submit(request context.Context, ds string, b Batch) (*run, error) {
	b.Prompt = strings.TrimSpace(b.Prompt)
	if e := b.validate(); e != nil {
		return nil, e
	}
	if _, _, e := s.profiles(request, b); e != nil {
		return nil, e
	}
	ctx, done, e := s.begin(context.Background(), [2]string{ds, ""})
	if e != nil {
		return nil, e
	}
	started := false
	defer func() {
		if !started {
			done()
		}
	}()
	ids := make([]string, len(b.Items))
	progress := Progress{RequestID: b.RequestID, State: "running", MaxRounds: b.MaxRounds, MaxRequests: b.MaxRequests, Items: make([]ItemProgress, len(b.Items))}
	for i, t := range b.Items {
		ids[i] = t.AssetID
		progress.Items[i] = ItemProgress{AssetID: t.AssetID, State: "waiting"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil || s.closed {
		return nil, context.Canceled
	}
	e = s.Library.Store.WriteTransaction(request, func(tx *sql.Tx) error {
		if e := s.Library.MembersTx(request, tx, ds, ids); e != nil {
			return e
		}
		res, e := tx.ExecContext(request, "INSERT OR IGNORE INTO dataset_image_requests(dataset_id,id,asset_id,created_at) VALUES(?,?,?,?)", ds, b.RequestID, ids[0], time.Now().Unix())
		if e != nil {
			return e
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return &aigateway.Failure{Code: "image_request_used", Uncertain: true}
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(ctx)
	work := &run{state: progress, cancel: cancel, done: make(chan struct{})}
	s.runs[ds] = work
	started = true
	go func() {
		defer close(work.done)
		defer done()
		defer cancel()
		s.execute(ctx, ds, b, work)
	}()
	return work, nil
}

// Stop and dispatch share the same lock. If cancellation wins the race
// with POST, reserve the request ID so its delayed submission cannot run.
func (s *Service) Status(ctx context.Context, ds, stop string) (Progress, error) {
	empty := Progress{State: "idle", Items: []ItemProgress{}}
	if stop != "" && !validRequest(stop) {
		return empty, aigateway.Invalid("request_id")
	}
	if e := s.Datasets.Require(ctx, ds); e != nil {
		return empty, e
	}
	s.mu.Lock()
	work := s.runs[ds]
	if stop != "" && (work == nil || work.state.RequestID != stop) {
		e := s.Library.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO dataset_image_requests(dataset_id,id,asset_id,created_at) VALUES(?,?,'',?)", ds, stop, time.Now().Unix())
			return err
		})
		s.mu.Unlock()
		return empty, e
	}
	s.mu.Unlock()
	if work == nil {
		return empty, nil
	}
	if stop != "" {
		work.mu.Lock()
		if work.state.State == "running" {
			work.state.State = "stopping"
			work.cancel()
		}
		work.mu.Unlock()
	}
	return work.snapshot(), nil
}

func issueCode(e error) string {
	var d *datasets.Error
	switch {
	case errors.As(e, &d):
		return d.Code
	case errors.Is(e, context.Canceled):
		return "cancelled"
	case errors.Is(e, context.DeadlineExceeded):
		return "timeout"
	}
	for _, known := range []error{imageedit.ErrImage, imageedit.ErrEmpty, imageedit.ErrMask, imageedit.ErrLimit, imageedit.ErrOutside, datasetimages.ErrMissing, datasetimages.ErrSource, datasetimages.ErrConflict, datasetimages.ErrData} {
		if errors.Is(e, known) {
			return known.Error()
		}
	}
	return "image_edit_failed"
}

func (s *Service) execute(ctx context.Context, ds string, b Batch, work *run) {
	complete := "complete"
	for i, entry := range b.Items {
		if ctx.Err() != nil {
			complete = "stopped"
			break
		}
		work.update(i, "checking", 0, nil, "")
		id, risk, e := s.process(ctx, ds, b, i, entry, work)
		if e == nil {
			state := "ready"
			if risk {
				state = "risk"
			}
			work.update(i, state, 0, nil, id)
			continue
		}
		var issue *aigateway.Failure
		var stop bool
		if errors.As(e, &issue) {
			stop = issue.StopBatch()
		} else {
			// A stale source or a bad selection is local to this image.
			issue = &aigateway.Failure{Code: issueCode(e)}
			stop = issue.Code == "timeout" || issue.Code == "image_edit_failed"
		}
		state := "failed"
		if ctx.Err() != nil || issue.Code == "cancelled" {
			state, stop = "stopped", true
		} else if id != "" {
			state = "risk"
		}
		work.update(i, state, 0, issue, id)
		if stop {
			complete = "stopped"
			break
		}
	}
	work.mu.Lock()
	defer work.mu.Unlock()
	if ctx.Err() != nil {
		complete = "stopped"
	}
	work.state.State = complete
	for i := range work.state.Items {
		if work.state.Items[i].State == "waiting" {
			work.state.Items[i].State = "stopped"
		}
	}
}
