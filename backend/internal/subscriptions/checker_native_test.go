package subscriptions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ldos/backend/internal/collect"
	"ldos/backend/internal/discovery"
	"ldos/backend/internal/gallerycatalog"
	"ldos/backend/internal/nativesites"
)

func TestCheckerNativeBudgetAndDynamicReplay(t *testing.T) {
	for _, tc := range []struct {
		src                   collect.SourceSpec
		limit, added, scanned int
	}{
		{collect.SourceSpec{Site: "pixiv", Kind: "timeline", URL: "https://www.pixiv.net/users/42/artworks"}, 10, 13, 10},
		{collect.SourceSpec{Site: "pixiv", Kind: "search", Query: "cat"}, 10, 13, 10},
		{collect.SourceSpec{Site: "twitter", Kind: "timeline", URL: "https://x.com/artist_x/media"}, 10, 13, 10},
		{collect.SourceSpec{Site: "exhentai", Kind: "eh_search", Query: "cat"}, 200, 88, 75},
	} {
		t.Run(tc.src.Site+"/"+tc.src.Kind, func(t *testing.T) {
			env := newTestEnv(t)
			top := 100 + tc.added
			s := env.newService(Dependencies{
				WalkNative: func(_ context.Context, _ discovery.Request, _ string, limit int, yield func(nativesites.Item) error) error {
					for i := top; i >= 90 && top-i < limit; i-- {
						id := strconv.Itoa(i)
						link := "https://www.pixiv.net/artworks/" + id
						switch tc.src.Site {
						case "twitter":
							link = "https://x.com/artist_x/status/" + id
						case "exhentai":
							link = "https://e-hentai.org/g/" + id + "/0123456789/"
						}
						if err := yield(nativesites.Item{ID: id, URL: link, MediaCount: 1}); err != nil {
							return err
						}
					}
					return nil
				},
			})
			sub := env.checkerSeed(s, tc.src, tc.limit, "100")
			sub = env.checkerRun(s, sub, "incremental", "partial", tc.scanned)
			if sub.LastErrorCode != "check_limit_reached" || sub.resumeCursor.Offset != tc.scanned {
				t.Fatalf("budget status: %+v", sub)
			}
			top++ // Never skip this new first record when replaying a prefix.
			sub = env.checkerRun(s, sub, "incremental", "ok", tc.added+1)
			if sub.watermarkID != strconv.Itoa(top) {
				t.Fatalf("wrong watermark: %q", sub.watermarkID)
			}
		})
	}
}

func TestCheckerNativeFailureAndSmallLimit(t *testing.T) {
	env := newTestEnv(t)
	calls := 0
	s := env.newService(Dependencies{
		WalkNative: func(_ context.Context, _ discovery.Request, _ string, limit int, yield func(nativesites.Item) error) error {
			calls++
			for n, id := range []string{"105", "104", "103", "100", "99", "98", "97", "96", "999"} {
				if n >= limit {
					break
				}
				if err := yield(nativesites.Item{ID: id, URL: "https://www.pixiv.net/artworks/" + id, MediaCount: 1}); err != nil {
					return err
				}
				if n == 0 && calls == 1 {
					return errors.New("disconnected")
				}
			}
			return nil
		},
		NativeImageAssets: func(context.Context, string, string, []string) (map[gallerycatalog.NativeImageKey]string, error) {
			return map[gallerycatalog.NativeImageKey]string{{Site: "pixiv", WorkID: "105", Page: 1}: "asset"}, nil
		},
	})
	sub := env.checkerSeed(s, collect.SourceSpec{Site: "pixiv", Kind: "search", Query: "cat"}, 2, "100")
	sub = env.checkerRun(s, sub, "incremental", "partial", 0)
	if sub.LastErrorCode != "check_partial" {
		t.Fatalf("unexpected failure: %+v", sub)
	}
	// 105 has no inbox row. The scanner must still get past it, the two
	// inserted items and the five-record grace window on a budget of two.
	for i := 0; i < 3; i++ {
		sub = env.checkerRun(s, sub, "resume", "partial", 2)
	}
	sub = env.checkerRun(s, sub, "resume", "ok", 2)
	if sub.watermarkID != "105" {
		t.Fatalf("grace window lost: %+v", sub)
	}
}

type checkerRoundTrip func(*http.Request) (*http.Response, error)

func (f checkerRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestCheckerPawchiveRealPaginationAndOffsetDrift(t *testing.T) {
	for _, drift := range []bool{false, true} {
		t.Run(fmt.Sprint(drift), func(t *testing.T) {
			env := newTestEnv(t)
			var offsets []int
			start := 0
			client := &nativesites.Client{HTTP: &http.Client{Transport: checkerRoundTrip(func(r *http.Request) (*http.Response, error) {
				offset, err := strconv.Atoi(r.URL.Query().Get("o"))
				if err != nil || offset%50 != 0 || r.URL.Query().Get("q") != "cat" {
					t.Fatalf("invalid native request %s", r.URL)
				}
				offsets = append(offsets, offset)
				posts := []map[string]string{}
				for n := offset + start; n < min(65, offset+start+50); n++ {
					posts = append(posts, map[string]string{"service": "fanbox", "user": "42", "id": strconv.Itoa(n + 1)})
				}
				body, err := json.Marshal(posts)
				if err != nil {
					return nil, err
				}
				return &http.Response{Request: r, StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
			})}}
			s := env.newService(Dependencies{
				WalkNative: func(ctx context.Context, _ discovery.Request, target string, limit int, yield func(nativesites.Item) error) error {
					return nativesites.PawchiveItems(ctx, client, nativesites.Input{URL: target, Mode: "browse", Limit: limit}, yield)
				},
			})
			sub := env.checkerSeed(s, collect.SourceSpec{Site: "pawchive", Kind: "search", Query: "cat"}, 55, "fanbox:42:64", "fanbox:42:65")
			sub = env.checkerRun(s, sub, "incremental", "partial", 55)
			if drift {
				start++ // Without overlap verification the 56th record is lost.
			}
			env.checkerRun(s, sub, "resume", "ok", 63)
			want := []int{0, 50, 50}
			if drift {
				want = append(want, 0, 50)
			}
			if !slices.Equal(offsets, want) {
				t.Fatalf("native offsets %v, want %v", offsets, want)
			}
		})
	}
}

func TestCheckerPawchivePreviewOnlyCannotBeQueued(t *testing.T) {
	const posts = `[
		{"service":"fanbox","user":"42","id":"3","origin":"kemono","file":{"path":"/a.jpg"}},
		{"service":"fanbox","user":"42","id":"2","file":{"path":"/b.jpg","preview_only":true}},
		{"service":"fanbox","user":"42","id":"1","origin":"kemono","file":{"path":"/c.jpg"},
		 "attachments":[{"temp_url":"https://t1.pawchive.pw/f/fixture/d.png?s=private"}]}
	]`
	env := newTestEnv(t)
	client := &nativesites.Client{HTTP: &http.Client{Transport: checkerRoundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{Request: r, StatusCode: 200, Body: io.NopCloser(strings.NewReader(posts))}, nil
	})}}
	s := env.newService(Dependencies{
		WalkNative: func(ctx context.Context, _ discovery.Request, target string, limit int, yield func(nativesites.Item) error) error {
			return nativesites.PawchiveItems(ctx, client, nativesites.Input{URL: target, Mode: "browse", Limit: limit}, yield)
		},
	})
	sub := env.checkerSeed(s, collect.SourceSpec{Site: "pawchive", Kind: "search", Query: "cat"}, 10, "fanbox:42:old")
	env.checkerRun(s, sub, "incremental", "ok", 3)
	list, err := s.ListInbox(t.Context(), env.datasetID, InboxQuery{Site: "pawchive", Status: "pending"})
	if err != nil || len(list.Items) != 3 {
		t.Fatalf("inbox: %+v, %v", list, err)
	}
	var ids []string
	for _, item := range list.Items {
		ids = append(ids, item.ID)
		if item.WorkID == "fanbox:42:1" {
			if !item.Downloadable || !slices.Equal(item.imagePages, []int{2}) || strings.Contains(item.PreviewURL, "private") {
				t.Fatalf("expected the signed second attachment only: %+v", item)
			}
		} else if item.Downloadable || item.UnavailableReason != "no_collectible_images" || item.imagePages == nil || len(item.imagePages) != 0 || item.PreviewURL == "" {
			t.Fatalf("preview-only post was not preserved as unavailable: %+v", item)
		}
	}
	plan, err := s.prepareInboxPlan(t.Context(), env.datasetID, ids)
	if err != nil || plan.Skipped != 2 || len(plan.Items) != 1 || !plan.Items[0].Download || plan.Items[0].WorkID != "fanbox:42:1" {
		t.Fatalf("wrong download selection: %+v, %v", plan, err)
	}
}

func TestCheckerCancelNeverCheckpointsBufferedItems(t *testing.T) {
	for _, count := range []int{1, 26} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			env := newTestEnv(t)
			blocked := make(chan struct{})
			first := true
			s := env.newService(Dependencies{WalkNative: func(ctx context.Context, _ discovery.Request, target string, _ int, yield func(nativesites.Item) error) error {
				u, _ := url.Parse(target)
				offset, _ := strconv.Atoi(u.Query().Get("o"))
				for n := offset; n < count; n++ {
					id := strconv.Itoa(n + 1)
					if err := yield(nativesites.Item{ID: "fanbox:42:" + id, URL: "https://pawchive.pw/fanbox/user/42/post/" + id}); err != nil {
						return err
					}
				}
				if first {
					first = false
					close(blocked)
					<-ctx.Done()
					return ctx.Err()
				}
				return nil
			}})
			sub := env.checkerSeed(s, collect.SourceSpec{Site: "pawchive", Kind: "search", Query: "cat"}, 100, "fanbox:42:old")
			ctx := context.Background()
			job, err := s.StartCheck(ctx, env.datasetID, StartCheckRequest{})
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-blocked:
			case <-time.After(5 * time.Second):
				t.Fatal("walker did not start")
			}
			if _, err := s.CancelCheck(ctx, env.datasetID, job.JobID); err != nil {
				t.Fatal(err)
			}
			waitForJobDone(t, s, env.datasetID)
			list, err := s.ListRuns(ctx, env.datasetID, sub.ID, 10)
			if err != nil || len(list.Items) != 1 || list.Items[0].Status != "cancelled" || list.Items[0].FinishedAt == nil {
				t.Fatalf("cancelled run not finalized: %+v, %v", list, err)
			}
			u, err := s.getSubscription(ctx, env.datasetID, sub.ID)
			if err != nil || u.PendingCount != count-1 || (u.HasResumeCursor && u.resumeCursor.Offset != count-1) || (count > 1 && !u.HasResumeCursor) {
				t.Fatalf("unsafe checkpoint: %+v, %v", u, err)
			}
			if count == 1 {
				// Previously shipped cursors could point beyond the DB prefix.
				u.resumeCursor = &ResumeCursor{Version: 1, Offset: 1, ScannedCount: 1}
			}
			env.checkerRun(s, *u, "resume", "ok", count)
		})
	}
}

func TestCheckerFailedInsertReplaysWholeUncommittedBatch(t *testing.T) {
	env := newTestEnv(t)
	s := env.newService(Dependencies{WalkNative: func(_ context.Context, _ discovery.Request, _ string, limit int, yield func(nativesites.Item) error) error {
		for n := 0; n < min(30, limit); n++ {
			id := strconv.Itoa(130 - n)
			if err := yield(nativesites.Item{ID: id, URL: "https://www.pixiv.net/artworks/" + id, MediaCount: 1}); err != nil {
				return err
			}
		}
		return nil
	}})
	sub := env.checkerSeed(s, collect.SourceSpec{Site: "pixiv", Kind: "timeline", URL: "https://www.pixiv.net/users/42/artworks"}, 40, "100")
	exec := func(statement string) {
		t.Helper()
		if err := env.db.WriteTransaction(context.Background(), func(tx *sql.Tx) error {
			_, err := tx.Exec(statement)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TRIGGER reject_item BEFORE INSERT ON dataset_subscription_items WHEN NEW.work_id='103' BEGIN SELECT RAISE(ABORT, 'injected write failure'); END")
	sub = env.checkerRun(s, sub, "incremental", "partial", 25)
	if sub.resumeCursor.Offset != 25 || sub.resumeCursor.LastID != "106" || sub.LastErrorCode != "check_partial" {
		t.Fatalf("checkpoint covered a rolled-back write: %+v", sub.resumeCursor)
	}
	exec("DROP TRIGGER reject_item")
	sub = env.checkerRun(s, sub, "incremental", "ok", 30)
	if sub.watermarkID != "130" {
		t.Fatalf("wrong watermark after replay: %q", sub.watermarkID)
	}
}
