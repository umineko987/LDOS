package subscriptions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ldos/backend/internal/activity"
	"ldos/backend/internal/collect"
	"ldos/backend/internal/discovery"
)

func TestFetchNowReturnsBeforeNetworkAndPublishesCompletion(t *testing.T) {
	env := newTestEnv(t)
	started := make(chan struct{})
	release := make(chan struct{})
	var calls []string
	svc := env.newService(Dependencies{DanbooruBrowse: func(ctx context.Context, _ discovery.Request, opt discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
		calls = append(calls, opt.Query)
		if opt.Query == "slow" {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return &discovery.DanbooruBrowsePage{Items: []discovery.DanbooruPost{{ID: "100"}}}, nil
	}})
	create := func(query string) Subscription {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		res, err := svc.Create(ctx, env.datasetID, CreateSubscriptionsRequest{Sources: []CreateSubscriptionSource{{
			Source: collect.SourceSpec{Site: "danbooru", Kind: "search", Query: query}, InitBaseline: "fetch_now",
		}}})
		if err != nil || len(res.Created) != 1 || res.Created[0].LastCheckStatus != "never" || ctx.Err() != nil {
			t.Fatalf("create blocked or returned completed state: %+v, err=%v, ctx=%v", res, err, ctx.Err())
		}
		return res.Created[0]
	}
	first := create("slow")
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("no background fetch")
	}
	queued := create("queued")
	if svc.activeJobIDFor(env.datasetID) == nil {
		t.Fatal("baseline job missing")
	}
	close(release)
	waitForJobDone(t, svc, env.datasetID)
	if !slices.Equal(calls, []string{"slow", "queued"}) {
		t.Fatalf("calls: %v", calls)
	}
	for _, source := range []Subscription{first, queued} {
		sub, err := svc.getSubscription(t.Context(), env.datasetID, source.ID)
		if err != nil || sub.BaselineState != "ready" || sub.PendingCount != 0 || sub.watermarkID != "100" {
			t.Fatalf("baseline %+v err=%v", sub, err)
		}
		seen := false
		events, _ := env.bus.EventsAfter(0)
		for _, event := range events {
			var data map[string]string
			if event.Kind == "dataset.subscriptions.updated" && json.Unmarshal(event.Data, &data) == nil && data["dataset_id"] == env.datasetID && data["subscription_id"] == source.ID && data["reason"] == "checked" {
				seen = true
			}
		}
		if !seen {
			t.Fatalf("no completion SSE for %s", source.ID)
		}
	}
}

func TestStartupChecksOptInOverdueOnlyAndStopOnRateLimit(t *testing.T) {
	env := newTestEnv(t)
	var calls []string
	deps := Dependencies{DanbooruBrowse: func(_ context.Context, _ discovery.Request, opt discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
		calls = append(calls, opt.Query)
		return nil, errors.New("429 Too Many Requests")
	}}
	svc := env.newService(deps)
	for _, query := range []string{"due", "next", "fresh", "disabled", "auth", "changed"} {
		env.checkerSeed(svc, collect.SourceSpec{Site: "danbooru", Kind: "search", Query: query}, 20, "42")
	}
	env.inboxExec(`UPDATE dataset_subscriptions SET last_checked_at=CASE label WHEN 'next' THEN 2 ELSE 1 END WHERE label!='fresh'`)
	env.inboxExec(`UPDATE dataset_subscriptions SET enabled=0 WHERE label='disabled'`)
	env.inboxExec(`UPDATE dataset_subscriptions SET last_check_status='auth_required' WHERE label='auth'`)
	env.inboxExec(`UPDATE dataset_subscriptions SET baseline_state='needs_rebaseline' WHERE label='changed'`)
	if err := svc.Start(); err != nil {
		t.Fatal(err)
	}
	waitForJobDone(t, svc, env.datasetID)
	if len(calls) != 0 {
		t.Fatalf("unexpected checks before opt-in: %v", calls)
	}
	mux := http.NewServeMux()
	svc.Register(mux)
	patch := func(body string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPatch, "/api/v1/datasets/"+env.datasetID+"/subscriptions", strings.NewReader(body)))
		if w.Code != want {
			t.Fatalf("settings HTTP %d: %s", w.Code, w.Body.String())
		}
	}
	patch(`{}`, http.StatusUnprocessableEntity)
	patch(`{"auto_check":true}`, http.StatusNoContent)
	restarted := env.newService(deps)
	if err := restarted.Start(); err != nil {
		t.Fatal(err)
	}
	waitForJobDone(t, restarted, env.datasetID)
	list, err := restarted.List(t.Context(), env.datasetID)
	if err != nil || !list.Summary.AutoCheck || !slices.Equal(calls, []string{"due"}) {
		t.Fatalf("opt-in summary=%+v calls=%v err=%v", list.Summary, calls, err)
	}
	rows, err := env.db.QueryRows(t.Context(), `SELECT trigger,status FROM dataset_subscription_runs`)
	if err != nil || len(rows) != 1 || rows[0]["trigger"] != "startup" || rows[0]["status"] != "rate_limited" {
		t.Fatalf("runs=%+v err=%v", rows, err)
	}
	// Restarting immediately must not bypass a recent site-wide 429.
	again := env.newService(deps)
	if err := again.Start(); err != nil {
		t.Fatal(err)
	}
	waitForJobDone(t, again, env.datasetID)
	patch(`{"auto_check":false}`, http.StatusNoContent)
	list, err = restarted.List(t.Context(), env.datasetID)
	if err != nil || list.Summary.AutoCheck || len(calls) != 1 {
		t.Fatalf("opt-out summary=%+v calls=%v err=%v", list.Summary, calls, err)
	}
}

func TestSourceSignaturesMatchDesktop(t *testing.T) {
	raw, err := os.ReadFile("testdata/signatures.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Source collect.SourceSpec
		Key    string
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		got, err := NormalizeSource(c.Source, "")
		if got.CanonicalKey != c.Key || (err != nil) != (c.Key == "") {
			t.Errorf("%+v key=%q, want %q, err=%v", c.Source, got.CanonicalKey, c.Key, err)
		}
	}
}

func TestStartupChecksSharedGateSkipUpdatesDoneCountAndMessage(t *testing.T) {
	env := newTestEnv(t)
	ds2 := "ds-test-2"
	now := nowTS()
	err := env.db.WriteTransaction(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec(`INSERT INTO datasets(id,name,kind,trigger_word,config_json,created_at,updated_at,lifecycle_state) VALUES(?,?,'character','','{}',?,?,'active')`, ds2, "Second Dataset", now, now)
		return e
	})
	if err != nil {
		t.Fatalf("insert second dataset: %v", err)
	}

	var returnRateLimit = true
	var calls []string
	svc := env.newService(Dependencies{
		DanbooruBrowse: func(_ context.Context, _ discovery.Request, opt discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
			calls = append(calls, opt.Query)
			if returnRateLimit {
				return nil, errors.New("429 Too Many Requests")
			}
			return nil, errors.New("502 Bad Gateway")
		},
	})

	// Dataset 1: 1 overdue subscription triggers rate_limited and blocks the shared danbooru gate.
	env.checkerSeed(svc, collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "ds1_sub"}, 20, "10")
	// Dataset 2: 2 overdue subscriptions on the same site.
	for _, query := range []string{"ds2_sub_a", "ds2_sub_b"} {
		out, err := svc.Create(t.Context(), ds2, CreateSubscriptionsRequest{Sources: []CreateSubscriptionSource{{
			Source: collect.SourceSpec{Site: "danbooru", Kind: "search", Query: query}, CheckLimit: 20, SeedHeadIDs: []string{"10"},
		}}})
		if err != nil || len(out.Created) != 1 {
			t.Fatalf("seed ds2 %s: %+v err=%v", query, out, err)
		}
	}
	env.inboxExec(`UPDATE dataset_subscriptions SET last_checked_at=1`)
	if err := svc.setAutoCheck(t.Context(), env.datasetID, true); err != nil {
		t.Fatal(err)
	}
	if err := svc.setAutoCheck(t.Context(), ds2, true); err != nil {
		t.Fatal(err)
	}

	// Force ds1's startup check to acquire the shared danbooru gate first, then trigger ds2's startup check
	// so ds2 deterministically hits gate.blocked == true on both of its subscriptions.
	ds1Subs, err := svc.listSubscriptions(t.Context(), env.datasetID)
	if err != nil || len(ds1Subs) != 1 {
		t.Fatalf("list ds1 subs: %+v err=%v", ds1Subs, err)
	}
	ds2Subs, err := svc.listSubscriptions(t.Context(), ds2)
	if err != nil || len(ds2Subs) != 2 {
		t.Fatalf("list ds2 subs: %+v err=%v", ds2Subs, err)
	}

	svc.mu.Lock()
	ds1Resp := svc.startCheckLocked(env.datasetID, ds1Subs, "startup")
	svc.mu.Unlock()
	waitForJobDone(t, svc, env.datasetID)

	svc.mu.Lock()
	ds2Resp := svc.startCheckLocked(ds2, ds2Subs, "startup")
	svc.mu.Unlock()
	waitForJobDone(t, svc, ds2)

	var ds1Job, ds2Job *activity.Job
	for _, j := range env.jobs.List() {
		jCopy := j
		switch j.ID {
		case ds1Resp.JobID:
			ds1Job = &jCopy
		case ds2Resp.JobID:
			ds2Job = &jCopy
		}
	}
	if ds1Job == nil || ds2Job == nil {
		t.Fatalf("missing jobs: ds1=%v ds2=%v", ds1Job, ds2Job)
	}
	if ds1Job.Status != activity.StatusFailed || !strings.Contains(ds1Job.Message, "出现错误") {
		t.Fatalf("expected ds1 source failure job, got %+v", ds1Job)
	}
	if ds2Job.Current == nil || ds2Job.Total == nil || *ds2Job.Current != 2 || *ds2Job.Total != 2 {
		t.Fatalf("expected ds2 Current==Total==2 on gate skip, got current=%v total=%v", ds2Job.Current, ds2Job.Total)
	}
	if ds2Job.Status != activity.StatusSucceeded {
		t.Fatalf("expected ds2 gate-skip job status succeeded, got %s (%s)", ds2Job.Status, ds2Job.Message)
	}
	if !strings.Contains(ds2Job.Message, "站点冷却或需鉴权跳过") || strings.Contains(ds2Job.Message, "出现错误") {
		t.Fatalf("expected ds2 message to distinguish gate skip from source errors, got %q", ds2Job.Message)
	}
	if !slices.Equal(calls, []string{"ds1_sub"}) {
		t.Fatalf("expected ds2 subs to be skipped by shared gate, got calls=%v", calls)
	}

	// Contrast with genuine source-own errors (non-gate 502): must report StatusFailed with "出现错误".
	returnRateLimit = false
	svc.mu.Lock()
	svc.sites["danbooru"] = &siteChecks{busy: make(chan struct{}, 1)}
	errResp := svc.startCheckLocked(ds2, ds2Subs, "incremental")
	svc.mu.Unlock()
	waitForJobDone(t, svc, ds2)

	var errJob *activity.Job
	for _, j := range env.jobs.List() {
		if j.ID == errResp.JobID {
			jCopy := j
			errJob = &jCopy
			break
		}
	}
	if errJob == nil || errJob.Status != activity.StatusFailed || !strings.Contains(errJob.Message, "出现错误") {
		t.Fatalf("expected source-error job to fail with error message, got %+v", errJob)
	}
}

func TestCancelCheckPreservesPendingFetchNowBaselines(t *testing.T) {
	env := newTestEnv(t)
	slowStarted := make(chan struct{})
	releaseSlow := make(chan struct{})
	defer func() {
		select {
		case <-releaseSlow:
		default:
			close(releaseSlow)
		}
	}()
	var callsMu sync.Mutex
	var calls []string

	svc := env.newService(Dependencies{
		DanbooruBrowse: func(ctx context.Context, _ discovery.Request, opt discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
			callsMu.Lock()
			calls = append(calls, opt.Query)
			callsMu.Unlock()
			if opt.Query == "slow_existing" {
				close(slowStarted)
				select {
				case <-releaseSlow:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return &discovery.DanbooruBrowsePage{Items: []discovery.DanbooruPost{{ID: "200"}}}, nil
		},
	})

	env.checkerSeed(svc, collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "slow_existing"}, 20, "100")
	startedResp, err := svc.StartCheck(t.Context(), env.datasetID, StartCheckRequest{Mode: "incremental"})
	if err != nil {
		t.Fatalf("StartCheck: %v", err)
	}
	<-slowStarted

	// Queue a new fetch_now subscription while the incremental check is active.
	res, err := svc.Create(t.Context(), env.datasetID, CreateSubscriptionsRequest{Sources: []CreateSubscriptionSource{{
		Source: collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "pending_fetch_now"}, InitBaseline: "fetch_now",
	}}})
	if err != nil || len(res.Created) != 1 {
		t.Fatalf("Create fetch_now during active check: %+v err=%v", res, err)
	}
	pendingSub := res.Created[0]

	// User cancels the old incremental check job; the queued fetch_now baseline must still execute!
	cancelResp, err := svc.CancelCheck(t.Context(), env.datasetID, startedResp.JobID)
	if err != nil || !cancelResp.Cancelled {
		t.Fatalf("CancelCheck: %+v err=%v", cancelResp, err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		sub, err := svc.getSubscription(t.Context(), env.datasetID, pendingSub.ID)
		if err == nil && sub.BaselineState == "ready" && svc.activeJobIDFor(env.datasetID) == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	gotSub, err := svc.getSubscription(t.Context(), env.datasetID, pendingSub.ID)
	callsMu.Lock()
	recordedCalls := slices.Clone(calls)
	callsMu.Unlock()
	if err != nil || gotSub.BaselineState != "ready" || gotSub.watermarkID != "200" {
		t.Fatalf("expected queued fetch_now baseline to complete after CancelCheck, got %+v err=%v (calls=%v)", gotSub, err, recordedCalls)
	}
}
