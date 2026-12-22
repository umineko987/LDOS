package assistant

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"ldos/backend/internal/aigateway"
)

func New(ctx context.Context, d Dependencies) *Service {
	parent, cancel := context.WithCancel(ctx)
	return &Service{Dependencies: d, ctx: parent, cancel: cancel, active: map[string]*worker{}, pixels: make(chan struct{}, 2)}
}
func (s *Service) Start() error {
	ctx := s.ctx
	// The process may have died between writing a POST and receiving its result.
	// Preserve the request and any task ID. Restart is never authorization to POST.
	rows, e := s.DB.QueryRows(ctx, `SELECT state_json FROM agent_runs WHERE status IN ('planning','running','queued')`)
	if e != nil {
		return e
	}
	for _, row := range rows {
		r, e := loadRun(row)
		if e != nil {
			return e
		}
		pending, e := s.DB.QueryRow(ctx, "SELECT * FROM ai_attempts WHERE run_id=? AND status IN ('sending','polling') ORDER BY created_at DESC LIMIT 1", r.ID)
		if e != nil {
			return e
		}
		r.Status = Stopped
		r.Error = fail("interrupted")
		r.ApprovedThrough = 0
		if pending != nil {
			r.Status = Unknown
			r.Error = &Failure{Code: "interrupted", Uncertain: true}
			if step := r.current(); step != nil {
				step.RemoteID = str(pending["remote_id"])
				step.PendingAttempt = str(pending["id"])
			}
		}
		if e = s.persist(ctx, r, nil, func(tx *sql.Tx) error {
			_, e := tx.ExecContext(ctx, "UPDATE ai_attempts SET status='result_unknown',error_code='interrupted',updated_at=? WHERE run_id=? AND status IN ('sending','polling')", stamp(), r.ID)
			return e
		}); e != nil {
			return e
		}
	}
	return nil
}
func (s *Service) Stop() error {
	s.mu.Lock()
	s.stopped = true
	s.cancel()
	s.mu.Unlock()
	s.wg.Wait()
	return nil
}
func (s *Service) CancelDataset(ctx context.Context, id string) error {
	s.mu.Lock()
	var wait []chan struct{}
	for _, w := range s.active {
		if w.dataset == id {
			w.cancel()
			wait = append(wait, w.done)
		}
	}
	s.mu.Unlock()
	for _, done := range wait {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
		}
	}
	rows, e := s.DB.QueryRows(ctx, "SELECT state_json FROM agent_runs WHERE dataset_id=? AND status NOT IN ('succeeded','cancelled')", id)
	if e != nil {
		return e
	}
	for _, row := range rows {
		r, e := loadRun(row)
		if e != nil {
			return e
		}
		r.Status = Cancelled
		r.ApprovedThrough = 0
		if e = s.save(ctx, r); e != nil {
			return e
		}
	}
	return nil
}
func (s *Service) Session(ctx context.Context, title string) (Row, error) {
	title = strings.TrimSpace(title)
	if len([]rune(title)) > 160 {
		return nil, invalid("title")
	}
	id := uuid.NewString()
	t := stamp()
	e := s.DB.WriteTransaction(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, "INSERT INTO agent_sessions(id,title,created_at,updated_at) VALUES(?,?,?,?)", id, title, t, t)
		return e
	})
	return Row{"id": id, "title": title, "created_at": t, "updated_at": t}, e
}
func (s *Service) Sessions(ctx context.Context) ([]Row, error) {
	rows, e := s.DB.QueryRows(ctx, `SELECT s.*,(SELECT r.status FROM agent_runs r WHERE r.session_id=s.id ORDER BY r.created_at DESC LIMIT 1) AS status FROM agent_sessions s ORDER BY updated_at DESC LIMIT 200`)
	if rows == nil {
		rows = []Row{}
	}
	return rows, e
}
func (s *Service) Runs(ctx context.Context, session, dataset string) ([]*Run, error) {
	rows, e := s.DB.QueryRows(ctx, `SELECT state_json FROM agent_runs WHERE (?='' OR session_id=?) AND (?='' OR dataset_id=?) ORDER BY created_at DESC LIMIT 100`, session, session, dataset, dataset)
	if e != nil {
		return nil, e
	}
	result := []*Run{}
	for _, row := range rows {
		r, e := loadRun(row)
		if e != nil {
			return nil, e
		}
		result = append(result, r)
	}
	return result, nil
}
func loadRun(row Row) (*Run, error) {
	if row == nil {
		return nil, fail("run_missing")
	}
	var r Run
	if e := json.Unmarshal([]byte(str(row["state_json"])), &r); e != nil {
		return nil, fail("journal_error")
	}
	return &r, nil
}
func (s *Service) Get(ctx context.Context, id string) (*Run, error) {
	row, e := s.DB.QueryRow(ctx, "SELECT state_json FROM agent_runs WHERE id=?", id)
	if e != nil {
		return nil, e
	}
	return loadRun(row)
}
func (s *Service) Trace(ctx context.Context, id string) (Row, error) {
	r, e := s.Get(ctx, id)
	if e != nil {
		return nil, e
	}
	attempts, e := s.DB.QueryRows(ctx, "SELECT * FROM ai_attempts WHERE run_id=? ORDER BY created_at", id)
	if e != nil {
		return nil, e
	}
	for _, a := range attempts {
		for _, k := range []string{"requested", "sent", "received"} {
			var v Row
			_ = json.Unmarshal([]byte(str(a[k+"_json"])), &v)
			a[k] = v
			delete(a, k+"_json")
		}
	}
	approvals, e := s.DB.QueryRows(ctx, "SELECT * FROM agent_approvals WHERE run_id=? ORDER BY revision", id)
	if e != nil {
		return nil, e
	}
	for _, approval := range approvals {
		var v Row
		_ = json.Unmarshal([]byte(str(approval["scope_json"])), &v)
		approval["scope"] = v
		delete(approval, "scope_json")
	}
	if approvals == nil {
		approvals = []Row{}
	}
	if attempts == nil {
		attempts = []Row{}
	}
	return Row{"run": r, "attempts": attempts, "approvals": approvals}, nil
}
func digest(v any) string { sum := sha256.Sum256([]byte(encode(v))); return hex.EncodeToString(sum[:]) }
func scopeRecord(r *Run) Row {
	return Row{"id": r.ID, "revision": r.Revision, "index": r.Index, "scope": r.Scope, "input_digest": r.InputDigest, "budget": r.Budget, "used": r.Used, "steps": r.Steps, "prompt": r.Prompt, "planner": r.Planner, "proposal": r.Proposal, "strict_disabled": r.StrictDisabled}
}

type consent struct {
	revision           int
	fingerprint, scope string
}

func (s *Service) save(ctx context.Context, r *Run) error { return s.persist(ctx, r, nil, nil) }

// The revision comparison and creation of an approval or an attempt are one
// SQLite transaction. Two windows cannot approve the same step twice.
func (s *Service) persist(ctx context.Context, r *Run, approval *consent, extra func(*sql.Tx) error) error {
	old := r.Revision
	r.Revision++
	r.Updated = stamp()
	if r.Created == 0 {
		r.Created = r.Updated
	}
	r.Fingerprint = digest(scopeRecord(r))
	data := encode(r)
	if data == "" || len(data) > 48<<20 {
		r.Revision = old
		return fail("plan_too_large")
	}
	err := s.DB.WriteTransaction(ctx, func(tx *sql.Tx) error {
		var result sql.Result
		var e error
		if old == 0 {
			result, e = tx.ExecContext(ctx, `INSERT INTO agent_runs(id,session_id,dataset_id,kind,status,revision,state_json,created_at,updated_at) SELECT ?,?,?,?,?,?,?,?,? WHERE EXISTS(SELECT 1 FROM agent_sessions WHERE id=?)`, r.ID, r.SessionID, r.Scope.DatasetID, r.Kind, r.Status, r.Revision, data, r.Created, r.Updated, r.SessionID)
		} else {
			result, e = tx.ExecContext(ctx, `UPDATE agent_runs SET status=?,revision=?,state_json=?,updated_at=? WHERE id=? AND revision=?`, r.Status, r.Revision, data, r.Updated, r.ID, old)
		}
		if e != nil {
			return e
		}
		if n, _ := result.RowsAffected(); n != 1 {
			if old == 0 {
				return fail("session_missing")
			}
			return fail("revision_changed")
		}
		if approval != nil {
			if _, e = tx.ExecContext(ctx, `INSERT INTO agent_approvals(run_id,revision,fingerprint,scope_json,created_at) VALUES(?,?,?,?,?)`, r.ID, approval.revision, approval.fingerprint, approval.scope, r.Updated); e != nil {
				return e
			}
		}
		if extra != nil {
			if e = extra(tx); e != nil {
				return e
			}
		}
		_, e = tx.ExecContext(ctx, "UPDATE agent_sessions SET updated_at=?,title=CASE WHEN title='' THEN substr(?,1,64) ELSE title END WHERE id=?", r.Updated, r.Prompt, r.SessionID)
		return e
	})
	if err != nil {
		r.Revision = old
		return err
	}
	if s.Events != nil {
		_, _ = s.Events.Publish("agent_run_updated", Row{"run_id": r.ID, "dataset_id": r.Scope.DatasetID, "session_id": r.SessionID, "revision": r.Revision, "status": r.Status, "current": r.Index, "total": len(r.Steps)})
	}
	return nil
}
func (s *Service) profile(ctx context.Context, role, id string) (aigateway.Profile, error) {
	var p aigateway.Profile
	var e error
	if id != "" {
		p, e = s.Gateway.Get(ctx, id)
	} else {
		p, e = s.Gateway.Role(ctx, role)
	}
	if e != nil {
		return p, e
	}
	if !p.Supports(role) {
		return p, invalid("role")
	}
	if p.Auth != "none" && !p.HasKey {
		return p, fail("key_missing")
	}
	return p, nil
}
func (s *Service) bound(ctx context.Context, t *Target) (aigateway.Profile, error) {
	if t == nil {
		return aigateway.Profile{}, fail("provider_missing")
	}
	p, e := s.Gateway.Get(ctx, t.ID)
	if e != nil {
		return p, e
	}
	if p.Revision != t.Revision || p.Model != t.Model || p.Endpoint("") != t.Endpoint || p.Protocol != t.Protocol {
		return p, fail("revision_changed")
	}
	return p, nil
}
func (r *Run) charge(p aigateway.Profile) error {
	if r.Used >= r.Budget.MaxRequests {
		return fail("request_budget_exhausted")
	}
	if r.Currency == "" {
		r.Currency = p.Currency
	}
	if p.UnitPrice == nil || r.Currency != p.Currency {
		if r.Budget.MaxCost != nil {
			return fail("unknown_price")
		}
		r.CostUnknown = true
	} else {
		if r.Budget.MaxCost != nil && r.Spent+*p.UnitPrice > *r.Budget.MaxCost+1e-9 {
			return fail("cost_budget_exhausted")
		}
		r.Spent += *p.UnitPrice
	}
	r.Used++
	return nil
}
func (s *Service) attempt(ctx context.Context, r *Run, asset string, p aigateway.Profile, req aigateway.Request) (aigateway.Result, string, error) {
	var result aigateway.Result
	var e error
	step := r.current()
	id := uuid.NewString()
	remote := ""
	if step != nil && step.RemoteID != "" {
		remote = step.RemoteID
		id = step.PendingAttempt
		if id == "" || step.Target == nil || step.Target.ID != p.ID {
			return result, "", fail("task_mismatch")
		}
	}
	if remote == "" {
		used, spent, unknown, currency := r.Used, r.Spent, r.CostUnknown, r.Currency
		if e = r.charge(p); e != nil {
			return result, "", e
		}
		if step != nil {
			step.PendingAttempt = id
		}
		e = s.persist(ctx, r, nil, func(tx *sql.Tx) error {
			var revision int
			if e := tx.QueryRowContext(ctx, "SELECT revision FROM ai_providers WHERE id=?", p.ID).Scan(&revision); e != nil || revision != p.Revision {
				return fail("revision_changed")
			}
			_, e := tx.ExecContext(ctx, `INSERT INTO ai_attempts(id,run_id,step_index,asset_id,provider_id,revision,status,requested_json,sent_json,created_at,updated_at) VALUES(?,?,?,?,?,?,'sending',?,?,?,?)`, id, r.ID, r.Index, asset, p.ID, p.Revision, encode(req.Requested), encode(req.Preview), stamp(), stamp())
			return e
		})
		if e != nil {
			r.Used, r.Spent, r.CostUnknown, r.Currency = used, spent, unknown, currency
			if step != nil {
				step.PendingAttempt = ""
			}
			return result, "", e
		}
		result, e = s.Gateway.Do(ctx, p, req, func(task string) error {
			if step == nil {
				return fail("unexpected_async")
			}
			step.RemoteID = task
			return s.persist(context.WithoutCancel(ctx), r, nil, func(tx *sql.Tx) error {
				_, err := tx.Exec("UPDATE ai_attempts SET status='polling',remote_id=?,updated_at=? WHERE id=?", task, stamp(), id)
				return err
			})
		})
	} else {
		result, e = s.Gateway.Query(ctx, p, remote)
	}
	state, code := Completed, ""
	if e != nil {
		f := failure(e)
		code = f.Code
		state = Failed
		if f.Uncertain {
			state = Unknown
		}
		if f.Code == "parameter_rejected" && f.Parameter != "" {
			_ = s.Gateway.Observe(context.WithoutCancel(ctx), p, f.Parameter, "rejected")
		}
	}
	if result.Meta == nil {
		result.Meta = Row{}
	}
	if e == nil && req.Role == "edit" {
		params, _ := req.Preview["parameters"].(Row)
		observed := aigateway.Evidence(p, params, result)
		result.Meta["capabilities"] = observed
		for k, v := range observed {
			_ = s.Gateway.Observe(context.WithoutCancel(ctx), p, k, v)
		}
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	err := s.DB.WriteTransaction(writeCtx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(writeCtx, "UPDATE ai_attempts SET status=?,received_json=?,error_code=?,updated_at=? WHERE id=? AND run_id=?", state, encode(result.Meta), code, stamp(), id, r.ID)
		return err
	})
	if err != nil {
		return result, id, &Failure{Code: "journal_error", Uncertain: true}
	}
	if step != nil && e == nil {
		step.RemoteID = ""
		step.PendingAttempt = ""
	}
	if ctx.Err() != nil && e == nil {
		return result, id, &Failure{Code: "cancelled", Uncertain: true}
	}
	return result, id, e
}
func (s *Service) history(ctx context.Context, r *Run) ([]aigateway.Turn, error) {
	rows, e := s.DB.QueryRows(ctx, `SELECT state_json FROM agent_runs WHERE session_id=? AND kind='chat' AND id!=? AND created_at<? ORDER BY created_at DESC LIMIT 6`, r.SessionID, r.ID, r.Created)
	if e != nil {
		return nil, e
	}
	turns := []aigateway.Turn{}
	for j := len(rows) - 1; j >= 0; j-- {
		prev, err := loadRun(rows[j])
		if err != nil {
			return nil, err
		}
		if prev.Planner == nil || r.Planner == nil || prev.Planner.ID != r.Planner.ID || prev.Planner.Revision != r.Planner.Revision {
			continue
		}
		// Only direct conversational text may leave the machine. No dataset IDs,
		// tool outputs, file paths, thumbnails, captions or vision results are replayed.
		if len(prev.Prompt) < 8000 {
			turns = append(turns, aigateway.Turn{Role: "user", Text: prev.Prompt})
		}
		if prev.Answer != "" && len(prev.Answer) < 8000 {
			turns = append(turns, aigateway.Turn{Role: "assistant", Text: prev.Answer})
		}
	}
	return turns, nil
}
