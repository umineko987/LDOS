// Package assistant coordinates local tools, model calls and human review. A
// model proposes typed calls only. Authorization lives in the durable run and
// never in assistant text, tool output, or data extracted from images.
package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"ldos/backend/internal/activity"
	"ldos/backend/internal/aigateway"
	"ldos/backend/internal/atlas"
	"ldos/backend/internal/captions"
	"ldos/backend/internal/collect"
	"ldos/backend/internal/datasetimages"
	"ldos/backend/internal/datasets"
	"ldos/backend/internal/datasetstages"
	"ldos/backend/internal/imageedit"
	"ldos/backend/internal/store"
)

type Row = map[string]any
type Failure = aigateway.Failure

const (
	Planning  = "planning"
	Pending   = "waiting_approval"
	Running   = "running"
	Stopped   = "paused"
	Reviewing = "waiting_review"
	Unknown   = "result_unknown"
	Partial   = "partial"
	Failed    = "failed"
	Cancelled = "cancelled"
	Completed = "succeeded"
)

type Dependencies struct {
	DB         *store.Store
	Gateway    *aigateway.Gateway
	Library    *datasetimages.Library
	Datasets   *datasets.Service
	Captions   *captions.Service
	Stages     *datasetstages.Service
	Collect    *collect.Service
	Atlas      *atlas.Service
	Jobs       *activity.Registry
	Events     *activity.Bus
	OutputRoot string
}
type Service struct {
	Dependencies
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	active  map[string]*worker
	stopped bool
	wg      sync.WaitGroup
	pixels  chan struct{}
}
type worker struct {
	firstRevision int
	cancel        context.CancelFunc
	done          chan struct{}
	dataset       string
	job           string
}

type Scope struct {
	DatasetID string   `json:"dataset_id,omitempty"`
	AssetIDs  []string `json:"asset_ids,omitempty"`
	Stage     string   `json:"stage,omitempty"`
	Filter    string   `json:"filter,omitempty"`
	ViewingID string   `json:"viewing_id,omitempty"`
}
type Budget struct {
	MaxRequests int      `json:"max_requests"`
	MaxCost     *float64 `json:"max_cost,omitempty"`
	Seconds     int      `json:"seconds"`
}

// ImageInput binds the pixels visible while the operator drew a selection.
// A gallery rescan or a dataset-local undo invalidates that selection even if
// the user has not yet generated the approval preview.
type ImageInput struct {
	Revision       int64 `json:"revision"`
	ContentVersion int64 `json:"content_version"`
}
type Edit struct {
	AssetIDs   []string                       `json:"asset_ids,omitempty"`
	Inputs     map[string]ImageInput          `json:"inputs,omitempty"`
	Action     string                         `json:"action"` // locate, edit or workflow
	ProviderID string                         `json:"provider_id,omitempty"`
	VisionID   string                         `json:"vision_id,omitempty"`
	Prompt     string                         `json:"prompt,omitempty"`
	Mode       string                         `json:"mode,omitempty"` // local or whole
	All        bool                           `json:"all,omitempty"`
	Check      bool                           `json:"check,omitempty"`
	Sample     int                            `json:"sample,omitempty"`
	Selection  *imageedit.Selection           `json:"selection,omitempty"`
	Selections map[string]imageedit.Selection `json:"selections,omitempty"`
	References []string                       `json:"references,omitempty"`
	Parameters Row                            `json:"parameters,omitempty"`
	Omit       []string                       `json:"omit,omitempty"`
	MaskMode   string                         `json:"mask_mode,omitempty"`
	Encoding   string                         `json:"encoding,omitempty"`
}
type Message struct {
	Prompt     string `json:"prompt"`
	Scope      Scope  `json:"scope"`
	Budget     Budget `json:"budget"`
	ProviderID string `json:"provider_id,omitempty"`
	Edit       *Edit  `json:"edit,omitempty"`
}
type Manual struct {
	SessionID string `json:"session_id,omitempty"`
	Scope     Scope  `json:"scope"`
	Budget    Budget `json:"budget"`
	Edit      Edit   `json:"edit"`
}
type Action struct {
	Action      string  `json:"action"`
	Revision    int     `json:"revision"`
	Fingerprint string  `json:"fingerprint,omitempty"`
	Edit        *Edit   `json:"edit,omitempty"`
	Budget      *Budget `json:"budget,omitempty"`
	OnlyOne     bool    `json:"only_one,omitempty"`
	Remember    bool    `json:"remember,omitempty"`
}
type Target struct {
	ID        string   `json:"id"`
	Revision  int      `json:"revision"`
	Name      string   `json:"name"`
	Model     string   `json:"model"`
	Preset    string   `json:"preset"`
	Protocol  string   `json:"protocol"`
	Endpoint  string   `json:"endpoint"`
	UnitPrice *float64 `json:"unit_price"`
	Currency  string   `json:"currency"`
}
type Step struct {
	Tool             string                   `json:"tool"`
	Args             Row                      `json:"args"`
	RequiresApproval bool                     `json:"requires_approval"`
	Status           string                   `json:"status"`
	Output           Row                      `json:"output,omitempty"`
	Edit             *Edit                    `json:"edit,omitempty"`
	Target           *Target                  `json:"target,omitempty"`
	Inspector        *Target                  `json:"inspector,omitempty"`
	Preview          Row                      `json:"preview,omitempty"`
	Assets           []datasetimages.Snapshot `json:"assets,omitempty"`
	References       []datasetimages.Snapshot `json:"references,omitempty"`
	Locations        map[string][]Region      `json:"locations,omitempty"`
	Versions         []string                 `json:"versions,omitempty"`
	Cursor           int                      `json:"cursor"`
	Limit            int                      `json:"limit"`
	Requests         int                      `json:"requests"`
	Cost             *float64                 `json:"cost,omitempty"`
	Warnings         []string                 `json:"warnings,omitempty"`
	RemoteID         string                   `json:"remote_id,omitempty"`
	PendingAttempt   string                   `json:"pending_attempt,omitempty"`
	Single           *Edit                    `json:"single,omitempty"`
	Retries          int                      `json:"retries,omitempty"`
	Inspecting       string                   `json:"inspecting,omitempty"`
}
type Region struct {
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	W          float64 `json:"w"`
	H          float64 `json:"h"`
	Kind       string  `json:"kind"`
	Confidence float64 `json:"confidence"`
	Reason     string  `json:"reason"`
}
type Proposal struct {
	Kind      string `json:"kind"`
	Parameter string `json:"parameter,omitempty"`
	Before    any    `json:"before,omitempty"`
	After     any    `json:"after,omitempty"`
	Impact    string `json:"impact"`
}
type Run struct {
	ID              string    `json:"id"`
	SessionID       string    `json:"session_id"`
	Kind            string    `json:"kind"`
	Status          string    `json:"status"`
	Revision        int       `json:"revision"`
	Fingerprint     string    `json:"fingerprint"`
	Created         float64   `json:"created_at"`
	Updated         float64   `json:"updated_at"`
	Prompt          string    `json:"prompt"`
	Answer          string    `json:"answer"`
	Scope           Scope     `json:"scope"`
	Planner         *Target   `json:"planner,omitempty"`
	Budget          Budget    `json:"budget"`
	Used            int       `json:"used"`
	Spent           float64   `json:"spent"`
	CostUnknown     bool      `json:"cost_unknown"`
	Currency        string    `json:"currency,omitempty"`
	Steps           []Step    `json:"steps"`
	Index           int       `json:"index"`
	InputDigest     string    `json:"input_digest,omitempty"`
	Error           *Failure  `json:"error,omitempty"`
	Proposal        *Proposal `json:"proposal,omitempty"`
	Review          string    `json:"review,omitempty"`
	Edit            *Edit     `json:"edit,omitempty"`
	ApprovedThrough int       `json:"approved_through"`
	StrictDisabled  bool      `json:"strict_disabled,omitempty"`
	ActiveSeconds   float64   `json:"active_seconds"`
}

func (r *Run) current() *Step {
	if r.Index < 0 || r.Index >= len(r.Steps) {
		return nil
	}
	return &r.Steps[r.Index]
}
func (r *Run) terminal() bool { return r.Status == Completed || r.Status == Cancelled }
func target(p aigateway.Profile) *Target {
	return &Target{ID: p.ID, Revision: p.Revision, Name: p.Name, Model: p.Model, Preset: p.Preset, Protocol: p.Protocol, Endpoint: p.Endpoint(""), UnitPrice: p.UnitPrice, Currency: p.Currency}
}
func str(v any) string            { return aigateway.Text(v) }
func num(v any) int               { return aigateway.Int(v) }
func stamp() float64              { return float64(time.Now().UnixMicro()) / 1e6 }
func encode(v any) string         { b, _ := json.Marshal(v); return string(b) }
func record(v any) Row            { var r Row; _ = json.Unmarshal([]byte(encode(v)), &r); return r }
func fail(code string) *Failure   { return &Failure{Code: code} }
func invalid(key string) *Failure { return aigateway.Invalid(key) }
func failure(e error) *Failure {
	var f *Failure
	var d *datasets.Error
	var st *datasetstages.Error
	var c *captions.Error
	var a *atlas.Error
	var co *collect.Error
	switch {
	case errors.As(e, &f):
		return f
	case errors.As(e, &d):
		return fail(d.Code)
	case errors.As(e, &st):
		return fail(st.Code)
	case errors.As(e, &c):
		return fail(c.Code)
	case errors.As(e, &a):
		return fail(a.Code)
	case errors.As(e, &co):
		return fail(co.Code)
	case errors.Is(e, context.Canceled):
		return fail("cancelled")
	case errors.Is(e, context.DeadlineExceeded):
		return fail("timeout")
	}
	for _, err := range []error{datasetimages.ErrSource, datasetimages.ErrConflict, datasetimages.ErrMissing, datasetimages.ErrData, datasetimages.ErrRisk, datasetimages.ErrBusy, imageedit.ErrLimit, imageedit.ErrMask, imageedit.ErrEmpty, imageedit.ErrImage, imageedit.ErrOutside} {
		if errors.Is(e, err) {
			return fail(err.Error())
		}
	}
	return fail("ai_internal")
}
