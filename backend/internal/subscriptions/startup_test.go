package subscriptions

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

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
