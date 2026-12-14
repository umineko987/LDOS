package subscriptions

import (
	"context"
	"errors"
	"testing"
	"time"

	"ldos/backend/internal/collect"
	"ldos/backend/internal/discovery"
	"ldos/backend/internal/nativesites"
)

func TestChangeSourceDuringCheck(t *testing.T) {
	for _, mode := range []string{"replace", "replace_then_restore", "label_only"} {
		t.Run(mode, func(t *testing.T) {
			env := newTestEnv(t)
			ctx := t.Context()
			started, release := make(chan struct{}), make(chan struct{})
			svc := env.newService(Dependencies{DanbooruBrowse: func(_ context.Context, _ discovery.Request, _ discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
				close(started)
				<-release // An upstream response can arrive even after cancellation.
				return &discovery.DanbooruBrowsePage{Items: []discovery.DanbooruPost{
					{ID: "101", URL: "https://danbooru.donmai.us/posts/101", Downloadable: true}, {ID: "100"},
				}}, nil
			}})
			defer func() {
				select {
				case <-release:
				default:
					close(release)
				}
			}()
			source := collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "old"}
			res, err := svc.Create(ctx, env.datasetID, CreateSubscriptionsRequest{Sources: []CreateSubscriptionSource{{Source: source, SeedHeadIDs: []string{"100"}}}})
			if err != nil {
				t.Fatal(err)
			}
			initial := res.Created[0]
			if _, err := svc.StartCheck(ctx, env.datasetID, StartCheckRequest{}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("check did not start")
			}
			label := "renamed"
			edit := UpdateSubscriptionRequest{Label: &label}
			if mode != "label_only" {
				edit.Source = &collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "new"}
			}
			if _, err := svc.Update(ctx, env.datasetID, initial.ID, edit); err != nil {
				t.Fatal(err)
			}
			if mode == "replace_then_restore" {
				if _, err := svc.Update(ctx, env.datasetID, initial.ID, UpdateSubscriptionRequest{Source: &source}); err != nil {
					t.Fatal(err)
				}
			}
			close(release)
			waitForJobDone(t, svc, env.datasetID)
			if mode != "label_only" {
				// A stale worker might be queued or finishing with a detached context.
				_, err := svc.insertCheckedItems(ctx, initial, []discoveredItem{{DatasetID: env.datasetID, SubscriptionID: initial.ID, WorkID: "102", Site: initial.Site}})
				if !errors.Is(err, context.Canceled) || !errors.Is(svc.commitCheckSuccess(ctx, initial, baselineUpdate{WatermarkID: "102"}), context.Canceled) || !errors.Is(svc.commitCheckIncomplete(ctx, initial, "partial", "error", "", &ResumeCursor{Version: 1}, nowTS()), context.Canceled) {
					t.Fatal("stale writes must be rejected even without cancellation")
				}
			}
			latest, err := svc.getSubscription(ctx, env.datasetID, initial.ID)
			if err != nil {
				t.Fatal(err)
			}
			runs, err := svc.ListRuns(ctx, env.datasetID, initial.ID, 1)
			if err != nil || len(runs.Items) != 1 || runs.Items[0].FinishedAt == nil {
				t.Fatalf("unfinished run: %+v, %v", runs, err)
			}
			if mode == "label_only" {
				if latest.Label != label || latest.PendingCount != 1 || latest.watermarkID != "101" || runs.Items[0].Status != "ok" {
					t.Fatalf("metadata edit interrupted scan: %+v", latest)
				}
			} else if latest.PendingCount != 0 || latest.BaselineState != "needs_rebaseline" || latest.watermarkID != "" || latest.HasResumeCursor || latest.LastCheckStatus != "never" || latest.LastCheckedAt != nil || latest.LastSuccessAt != nil || runs.Items[0].Status != "cancelled" {
				t.Fatalf("stale check leaked: sub=%+v runs=%+v", latest, runs)
			}
		})
	}
}

func TestRankedPreviewCannotSeedChronologicalCheck(t *testing.T) {
	env := newTestEnv(t)
	ctx := t.Context()
	calls := 0
	svc := env.newService(Dependencies{DanbooruBrowse: func(_ context.Context, _ discovery.Request, opt discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
		calls++
		if opt.Query != "art" {
			t.Fatalf("check query = %q", opt.Query)
		}
		return &discovery.DanbooruBrowsePage{Items: []discovery.DanbooruPost{{ID: "200"}, {ID: "199"}}}, nil
	}})
	res, err := svc.Create(ctx, env.datasetID, CreateSubscriptionsRequest{Sources: []CreateSubscriptionSource{{
		Source: collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "art order:score"}, InitBaseline: "from_head", SeedHeadIDs: []string{"11", "7"},
	}}})
	if err != nil || calls != 1 || res.Created[0].watermarkID != "200" || res.Created[0].PendingCount != 0 {
		t.Fatalf("ranked baseline: %+v calls=%d err=%v", res, calls, err)
	}
	for _, spec := range []collect.SourceSpec{
		{Site: "danbooru", Kind: "pool", Reference: "1", URL: "https://danbooru.donmai.us/pools/2"},
		{Site: "danbooru", Kind: "favorite_group", Reference: "1", URL: "https://danbooru.donmai.us/favorite_groups/2"},
		{Site: "danbooru", Kind: "favorites", Reference: "alice", URL: "https://danbooru.donmai.us/posts?tags=ordfav:bob"},
	} {
		if _, err := NormalizeSource(spec, ""); err == nil {
			t.Errorf("accepted conflicting source: %+v", spec)
		}
		spec.Reference = ""
		norm, err := NormalizeSource(spec, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := NormalizeSource(norm.Spec, ""); err != nil {
			t.Errorf("canonical source rejected: %v", err)
		}
	}
}

func TestChangingSiteKeepsDistinctWorksWithTheSameID(t *testing.T) {
	env := newTestEnv(t)
	ctx := t.Context()
	svc := env.newService(Dependencies{WalkNative: func(_ context.Context, _ discovery.Request, _ string, _ int, yield func(nativesites.Item) error) error {
		return yield(nativesites.Item{ID: "101", URL: "https://www.pixiv.net/artworks/101", MediaCount: 1})
	}})
	env.seedInbox(svc, "art", discoveredItem{Site: "danbooru", WorkID: "101", MediaCount: 1})
	old := env.assertInbox(svc, "pending", 1)[0]
	sub, err := svc.Update(ctx, env.datasetID, old.SubscriptionID, UpdateSubscriptionRequest{Source: &collect.SourceSpec{Site: "pixiv", Kind: "search", Query: "art"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.commitCheckSuccess(ctx, sub, baselineUpdate{WatermarkID: "100"}); err != nil {
		t.Fatal(err)
	}
	current, err := svc.getSubscription(ctx, env.datasetID, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := svc.runSubscriptionCheck(ctx, *current, "incremental")
	if out.Status != "ok" || out.NewPending != 1 {
		t.Fatalf("cross-site work incorrectly deduplicated: %+v", out)
	}
	items := env.assertInbox(svc, "pending", 2)
	if items[0].Site == items[1].Site || items[0].WorkID != items[1].WorkID {
		t.Fatalf("wrong site identity: %+v", items)
	}
}
