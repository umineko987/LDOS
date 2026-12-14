package subscriptions

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ldos/backend/internal/collect"
	"ldos/backend/internal/discovery"
	"ldos/backend/internal/scheduler"
)

type checkerValidator struct{ discovery.Validator }

func (checkerValidator) ValidateDirect(context.Context, string) ([]string, error) {
	return nil, nil
}

func (e *testEnv) checkerSeed(s *Service, src collect.SourceSpec, limit int, heads ...string) Subscription {
	e.t.Helper()
	in := CreateSubscriptionSource{Source: src, CheckLimit: limit, SeedHeadIDs: heads}
	if src.Kind == "pool" || src.Kind == "favorite_group" {
		in.SeedMemberIDs, in.SeedHeadIDs, in.SeedUpdatedAt = heads, nil, "initial"
	}
	out, err := s.Create(context.Background(), e.datasetID, CreateSubscriptionsRequest{Sources: []CreateSubscriptionSource{in}})
	if err != nil || len(out.Created) != 1 || out.Created[0].BaselineState != "ready" {
		e.t.Fatalf("seed subscription: %+v, err %v", out, err)
	}
	return out.Created[0]
}

func (e *testEnv) checkerRun(s *Service, sub Subscription, mode, wantStatus string, wantPending int) Subscription {
	e.t.Helper()
	out := s.runSubscriptionCheck(context.Background(), sub, mode)
	u, err := s.getSubscription(context.Background(), e.datasetID, sub.ID)
	if err != nil || out.Status != wantStatus || u.LastCheckStatus != wantStatus || u.PendingCount != wantPending || out.Scanned > sub.CheckLimit {
		e.t.Fatalf("%s: want %s / %d pending, got %+v, subscription %+v, err %v", mode, wantStatus, wantPending, out, u, err)
	}
	if wantStatus == "partial" && (!u.HasResumeCursor || u.watermarkID != sub.watermarkID || !slices.Equal(u.headAnchors, sub.headAnchors) || !slices.Equal(u.memberIDs, sub.memberIDs)) {
		e.t.Fatalf("open interval replaced its baseline or lost its cursor: %+v", u)
	}
	if wantStatus == "ok" && u.HasResumeCursor {
		e.t.Fatalf("closed interval still has a cursor: %+v", u.resumeCursor)
	}
	return *u
}

// Exercise real bound cursors. Only the HTTP response is simulated.
func TestCheckerDanbooruSearchBudget(t *testing.T) {
	for _, tc := range []struct {
		added, limit int
		mode, query  string
	}{
		{13, 10, "resume", "fixture"},
		{13, 10, "incremental", "fixture"},
		{13, 10, "resume", "fixture id:>50"},
		{120, 150, "incremental", "fixture"},
		{163, 150, "resume", "fixture"},
	} {
		t.Run(fmt.Sprintf("%d/%d/%s/%s", tc.added, tc.limit, tc.mode, tc.query), func(t *testing.T) {
			numbered := strings.Contains(tc.query, "id:")
			top := 100 + tc.added
			env := newTestEnv(t)
			var pages []string
			a := discovery.DanbooruAdapter{Transport: &discovery.Transport{Validator: checkerValidator{}, HTTPRequest: func(_ context.Context, _, _ string, q url.Values, _ any, _ string, _ time.Duration) (discovery.HTTPResult, error) {
				page := q.Get("page")
				pages = append(pages, page)
				limit := min(tc.limit, 100)
				if q.Get("limit") != strconv.Itoa(limit) {
					t.Fatalf("page size changed: %v", q)
				}
				first := top
				if numbered {
					n, err := strconv.Atoi(page)
					if err != nil {
						t.Fatal(err)
					}
					first -= (n - 1) * limit
				} else if page != "" {
					prev, err := strconv.Atoi(strings.TrimPrefix(page, "b"))
					if err != nil {
						t.Fatal(err)
					}
					first = prev - 1
				}
				rows := []map[string]any{}
				for id := first; id >= 100 && len(rows) < limit; id-- {
					rows = append(rows, map[string]any{"id": id, "file_url": fmt.Sprintf("https://cdn.donmai.us/%d.jpg", id)})
				}
				return discovery.HTTPResult{StatusCode: 200, Payload: rows}, nil
			}}}
			s := env.newService(Dependencies{
				DanbooruBrowse: a.Browse,
				RequestFor: func(context.Context, string) (discovery.Request, error) {
					return discovery.Request{Site: "danbooru", Policy: scheduler.Policy{ProxyMode: "direct", NodeTags: []string{"fixture"}}}, nil
				},
			})
			sub := env.checkerSeed(s, collect.SourceSpec{Site: "danbooru", Kind: "search", Query: tc.query}, tc.limit, "100")
			if tc.added > tc.limit {
				sub = env.checkerRun(s, sub, "incremental", "partial", tc.limit)
				if sub.LastErrorCode != "check_limit_reached" || sub.resumeCursor.ScannedCount != tc.limit {
					t.Fatalf("budget exhausted: %+v", sub)
				}
			}
			if numbered {
				top-- // a deletion makes the previous page number unsafe
			}
			sub = env.checkerRun(s, sub, tc.mode, "ok", tc.added)
			if sub.watermarkID != strconv.Itoa(top) || len(pages) < 2 || pages[1] == "" {
				t.Fatalf("unexpected watermark %q or page sequence %v", sub.watermarkID, pages)
			}
			if tc.added == 163 && (len(pages) != 3 || pages[1] != pages[2]) {
				t.Fatalf("expected re-read of partially committed page: %v", pages)
			}
		})
	}
}

func TestCheckerDanbooruFavoritesAndCollectionsReorderDuringResume(t *testing.T) {
	for _, kind := range []string{"favorites", "pool", "favorite_group"} {
		t.Run(kind, func(t *testing.T) {
			env := newTestEnv(t)
			ids := []string{"12", "11", "10", "9", "8", "100", "99", "98", "7"}
			if kind != "favorites" {
				ids = ids[:8]
			}
			s := env.newService(Dependencies{
				DanbooruCollection: func(context.Context, discovery.Request, string, string) (DanbooruCollectionMeta, error) {
					return DanbooruCollectionMeta{PostIDs: ids, UpdatedAt: "new"}, nil
				},
				DanbooruBrowse: func(_ context.Context, _ discovery.Request, opt discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
					page := &discovery.DanbooruBrowsePage{}
					batch := strings.Split(strings.TrimPrefix(opt.Query, "id:"), ",")
					if opt.Kind == "favorites" {
						start, _ := strconv.Atoi(opt.Cursor)
						end := min(start+opt.Limit, len(ids))
						batch = ids[start:end]
						if end < len(ids) {
							page.NextCursor = strconv.Itoa(end)
						}
					}
					for _, id := range batch {
						page.Items = append(page.Items, discovery.DanbooruPost{ID: id, URL: "https://danbooru.donmai.us/posts/" + id})
					}
					return page, nil
				},
			})
			ref := "123"
			if kind == "favorites" {
				ref = "user"
			}
			sub := env.checkerSeed(s, collect.SourceSpec{Site: "danbooru", Kind: kind, Reference: ref}, 3, "100", "99", "98")
			sub = env.checkerRun(s, sub, "incremental", "partial", 3)
			ids = ids[1:] // Removing an earlier entry shifts every page boundary.
			status := "ok"
			if kind == "favorites" {
				status = "partial" // anchor streak spans two runs
			}
			sub = env.checkerRun(s, sub, "incremental", status, 5)
			if kind == "favorites" {
				sub = env.checkerRun(s, sub, "resume", "ok", 5)
				if sub.headAnchors[0] != "11" {
					t.Fatalf("unexpected anchors: %v", sub.headAnchors)
				}
			} else if !slices.Equal(sub.memberIDs, ids) {
				t.Fatalf("wrong membership %v", sub.memberIDs)
			}
		})
	}
}
