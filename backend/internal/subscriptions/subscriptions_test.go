package subscriptions

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ldos/backend/internal/activity"
	"ldos/backend/internal/collect"
	"ldos/backend/internal/discovery"
	"ldos/backend/internal/gallerycatalog"
	"ldos/backend/internal/nativesites"
	"ldos/backend/internal/scheduler"
	"ldos/backend/internal/store"
)

type testEnv struct {
	t         *testing.T
	db        *store.Store
	bus       *activity.Bus
	jobs      *activity.Registry
	datasetID string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	bus := activity.NewBus(128)
	jobs := activity.NewRegistry(bus)
	dsID := "ds-test-1"
	now := nowTS()
	err = db.WriteTransaction(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec(`INSERT INTO datasets(id,name,kind,trigger_word,config_json,created_at,updated_at,lifecycle_state) VALUES(?,?,'character','','{}',?,?,'active')`, dsID, "Test Dataset", now, now)
		return e
	})
	if err != nil {
		t.Fatalf("insert dataset: %v", err)
	}
	return &testEnv{t: t, db: db, bus: bus, jobs: jobs, datasetID: dsID}
}

func (e *testEnv) newService(deps Dependencies) *Service {
	e.t.Helper()
	deps.Store = e.db
	deps.Jobs = e.jobs
	deps.Events = e.bus
	if deps.SignMedia == nil {
		deps.SignMedia = func(site, raw string, _ *[4]int) string {
			if raw == "" {
				return ""
			}
			return "/api/v1/collect/media/signed:" + site + ":" + raw
		}
	}
	svc, err := New(context.Background(), deps)
	if err != nil {
		e.t.Fatalf("new service: %v", err)
	}
	e.t.Cleanup(func() { _ = svc.Stop() })
	return svc
}

// Fixtures may span several subscriptions. Production checks use the snapshot
// taken at the start of the run.
func (s *Service) insertDiscoveredItems(ctx context.Context, items []discoveredItem) (int, error) {
	inserted := 0
	for _, item := range items {
		sub, err := s.getSubscription(ctx, item.DatasetID, item.SubscriptionID)
		if err != nil {
			return inserted, err
		}
		n, err := s.insertCheckedItems(ctx, *sub, []discoveredItem{item})
		if err != nil {
			return inserted, err
		}
		inserted += n
	}
	return inserted, nil
}
func waitForJobDone(t *testing.T, svc *Service, datasetID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if svc.activeJobIDFor(datasetID) == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for subscription check job on %s", datasetID)
}

func TestNormalizeSourceValidationAndCanonicalization(t *testing.T) {
	// Unsupported sources must be rejected with 422 subscription_unsupported_source.
	unsupported := []collect.SourceSpec{
		{Site: "pixiv", Kind: "single_work", URL: "https://www.pixiv.net/artworks/12345"},
		{Site: "twitter", Kind: "single_work", URL: "https://x.com/alice/status/12345"},
		{Site: "exhentai", Kind: "eh_gallery", URL: "https://e-hentai.org/g/12345/abcdef0123/"},
		{Site: "exhentai", Kind: "eh_search", URL: "https://e-hentai.org/g/12345/abcdef0123/"},
		{Site: "exhentai", Kind: "eh_search", URL: "https://e-hentai.org/"},
		{Site: "danbooru", Kind: "search", Query: "id:101,102,103"},
		{Site: "danbooru", Kind: "search", Query: "id:101 order:score"},
		{Site: "danbooru", Kind: "search", Query: "md5:0123456789abcdef0123456789abcdef"},
		{Site: "danbooru", Kind: "search", Query: "order:score"},
		{Site: "twitter", Kind: "search", URL: "https://x.com/search?q=art"},
		{Site: "pawchive", Kind: "single_work", URL: "https://pawchive.pw/patreon/user/12/post/99"},
		{Site: "unknown", Kind: "search", Query: "foo"},
	}
	for _, spec := range unsupported {
		_, err := NormalizeSource(spec, "")
		var own *Error
		if !errors.As(err, &own) || own.Status != 422 || own.Code != "subscription_unsupported_source" {
			t.Fatalf("expected 422 subscription_unsupported_source for %+v, got %v", spec, err)
		}
	}

	// Danbooru search strips order:score / order:favcount without adding id:>N.
	if got := DanbooruCheckQuery("artist_a 1girl order:score order:favcount"); got != "artist_a 1girl" {
		t.Fatalf("unexpected DanbooruCheckQuery: %q", got)
	}
	n1, err := NormalizeSource(collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "1girl artist_a order:score"}, "")
	if err != nil {
		t.Fatalf("danbooru search normalize: %v", err)
	}
	n2, err := NormalizeSource(collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "artist_a 1girl order:favcount"}, "")
	if err != nil {
		t.Fatalf("danbooru search normalize 2: %v", err)
	}
	if n1.CanonicalKey != n2.CanonicalKey {
		t.Fatalf("expected identical canonical keys for order variants: %q vs %q", n1.CanonicalKey, n2.CanonicalKey)
	}

	// Twitter photo check URL appends ?filter=photo.
	tw, err := NormalizeSource(collect.SourceSpec{Site: "twitter", Kind: "timeline", URL: "https://twitter.com/ArtistHandle/media"}, "")
	if err != nil {
		t.Fatalf("twitter normalize: %v", err)
	}
	if tw.Spec.URL != "https://x.com/artisthandle/media" {
		t.Fatalf("unexpected twitter URL: %q", tw.Spec.URL)
	}
	if got := TwitterPhotoCheckURL(tw.Spec.URL); got != "https://x.com/artisthandle/media?filter=photo" {
		t.Fatalf("unexpected twitter check URL: %q", got)
	}

	// EH search strips pagination & unsafe params.
	eh, err := NormalizeSource(collect.SourceSpec{Site: "exhentai", Kind: "eh_search", URL: "https://e-hentai.org/?f_search=artist:foo&next=999&token=secret"}, "")
	if err != nil {
		t.Fatalf("eh_search normalize: %v", err)
	}
	if strings.Contains(eh.Spec.URL, "next=") || strings.Contains(eh.Spec.URL, "token=") {
		t.Fatalf("unsafe params leaked into eh_search URL: %q", eh.Spec.URL)
	}
}

func TestDanbooruSearchTwoBoundaryPartialAndResume(t *testing.T) {
	env := newTestEnv(t)
	var seenQueries []string
	var failPage2 atomic.Bool
	failPage2.Store(true)

	svc := env.newService(Dependencies{
		DanbooruBrowse: func(_ context.Context, _ discovery.Request, opt discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
			seenQueries = append(seenQueries, opt.Query)
			if strings.Contains(opt.Query, "id:>") || strings.Contains(opt.Query, "order:") {
				t.Errorf("check query must strip order:* and never inject id:>N, got %q", opt.Query)
			}
			switch opt.Cursor {
			case "":
				return &discovery.DanbooruBrowsePage{
					Items: []discovery.DanbooruPost{
						{ID: "110", URL: "https://danbooru.donmai.us/posts/110", Title: "P110", PreviewURL: "https://cdn.donmai.us/360x360/110.jpg", FileExt: "jpg", Downloadable: true},
						{ID: "109", URL: "https://danbooru.donmai.us/posts/109", Title: "P109", PreviewURL: "https://cdn.donmai.us/360x360/109.jpg", FileExt: "jpg", Downloadable: true},
					},
					NextCursor: "page2",
				}, nil
			case "page2":
				if failPage2.Load() {
					return nil, nativesites.NewStatusError(http.StatusTooManyRequests)
				}
				return &discovery.DanbooruBrowsePage{
					Items: []discovery.DanbooruPost{
						{ID: "108", URL: "https://danbooru.donmai.us/posts/108", Title: "P108", PreviewURL: "https://cdn.donmai.us/360x360/108.jpg", FileExt: "jpg", Downloadable: true},
						{ID: "100", URL: "https://danbooru.donmai.us/posts/100", Title: "P100", PreviewURL: "https://cdn.donmai.us/360x360/100.jpg", FileExt: "jpg", Downloadable: true},
					},
					NextCursor: "page3",
				}, nil
			default:
				return &discovery.DanbooruBrowsePage{}, nil
			}
		},
	})

	// Create with silent from_head baseline at watermark 100 (0 network calls).
	created, err := svc.Create(context.Background(), env.datasetID, CreateSubscriptionsRequest{
		Sources: []CreateSubscriptionSource{{
			Source:      collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "artist_a order:id_desc"},
			SeedHeadIDs: []string{"100", "99"},
		}},
	})
	if err != nil || len(created.Created) != 1 {
		t.Fatalf("create failed: %+v err=%v", created, err)
	}
	subID := created.Created[0].ID
	if len(seenQueries) != 0 || created.Created[0].BaselineState != "ready" {
		t.Fatalf("from_head should do 0 network calls and be ready: calls=%d state=%s", len(seenQueries), created.Created[0].BaselineState)
	}

	// Run 1: page 1 succeeds (110, 109 persisted), page 2 fails with 429.
	if _, err := svc.StartCheck(context.Background(), env.datasetID, StartCheckRequest{SubscriptionIDs: []string{subID}}); err != nil {
		t.Fatalf("start check 1: %v", err)
	}
	waitForJobDone(t, svc, env.datasetID)

	sub1, err := svc.getSubscription(context.Background(), env.datasetID, subID)
	if err != nil {
		t.Fatalf("get sub after partial: %v", err)
	}
	if sub1.watermarkID != "100" {
		t.Fatalf("CRITICAL: watermark must NOT advance on partial failure, got %q", sub1.watermarkID)
	}
	if !sub1.HasResumeCursor || sub1.resumeCursor.NextCursor != "page2" || sub1.resumeCursor.RunHeadID != "110" {
		t.Fatalf("expected resume cursor at page2 with run_head 110, got %+v", sub1.resumeCursor)
	}
	if sub1.LastCheckStatus != "rate_limited" {
		t.Fatalf("expected rate_limited status, got %q", sub1.LastCheckStatus)
	}
	inbox1, err := svc.ListInbox(context.Background(), env.datasetID, InboxQuery{Status: "pending"})
	if err != nil || len(inbox1.Items) != 2 {
		t.Fatalf("expected 2 persisted items from page 1, got %d err=%v", len(inbox1.Items), err)
	}

	// Run 2: resume mode succeeds on page 2, persists 108, hits old watermark 100, advances watermark to 110.
	failPage2.Store(false)
	if _, err := svc.StartCheck(context.Background(), env.datasetID, StartCheckRequest{SubscriptionIDs: []string{subID}, Mode: "resume"}); err != nil {
		t.Fatalf("start check 2: %v", err)
	}
	waitForJobDone(t, svc, env.datasetID)

	sub2, err := svc.getSubscription(context.Background(), env.datasetID, subID)
	if err != nil {
		t.Fatalf("get sub after resume: %v", err)
	}
	if sub2.watermarkID != "110" || sub2.HasResumeCursor || sub2.LastCheckStatus != "ok" {
		t.Fatalf("expected closed watermark 110, no cursor, ok; got wm=%q cursor=%v status=%q", sub2.watermarkID, sub2.HasResumeCursor, sub2.LastCheckStatus)
	}
	inbox2, err := svc.ListInbox(context.Background(), env.datasetID, InboxQuery{Status: "pending"})
	if err != nil || len(inbox2.Items) != 3 {
		t.Fatalf("expected 3 total items (110, 109, 108), got %d err=%v", len(inbox2.Items), err)
	}
	// Verify preview_url is signed dynamically and raw URL in DB is never signed.
	if !strings.HasPrefix(inbox2.Items[0].PreviewURL, "/api/v1/collect/media/signed:danbooru:") {
		t.Fatalf("expected dynamically signed preview_url, got %q", inbox2.Items[0].PreviewURL)
	}
	row, _ := env.db.QueryRow(context.Background(), `SELECT preview_url FROM dataset_subscription_items WHERE id=?`, inbox2.Items[0].ID)
	if strings.Contains(rowStr(row, "preview_url"), "/api/v1/collect/media/") {
		t.Fatalf("signed media token must never be stored in SQLite: %q", rowStr(row, "preview_url"))
	}
}

func TestDanbooruPoolUpdatedAtShortcutAndMemberDiff(t *testing.T) {
	env := newTestEnv(t)
	meta := DanbooruCollectionMeta{
		ID:        "998",
		Name:      "Pool #998",
		UpdatedAt: "2026-01-01T00:00:00Z",
		PostIDs:   []string{"500", "501"},
	}
	browseCalls := 0
	svc := env.newService(Dependencies{
		DanbooruCollection: func(_ context.Context, _ discovery.Request, kind, ref string) (DanbooruCollectionMeta, error) {
			return meta, nil
		},
		DanbooruBrowse: func(_ context.Context, _ discovery.Request, opt discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
			browseCalls++
			if opt.Query != "id:120,600" {
				t.Fatalf("expected exact set-diff fetch id:120,600 (preserving order including old post 120), got %q", opt.Query)
			}
			return &discovery.DanbooruBrowsePage{
				Items: []discovery.DanbooruPost{
					{ID: "600", URL: "https://danbooru.donmai.us/posts/600", Title: "P600", FileExt: "png", Downloadable: true},
					{ID: "120", URL: "https://danbooru.donmai.us/posts/120", Title: "OldPost120", FileExt: "jpg", Downloadable: true},
				},
			}, nil
		},
	})

	created, err := svc.Create(context.Background(), env.datasetID, CreateSubscriptionsRequest{
		Sources: []CreateSubscriptionSource{{
			Source:        collect.SourceSpec{Site: "danbooru", Kind: "pool", Reference: "998"},
			SeedUpdatedAt: "2026-01-01T00:00:00Z",
			SeedMemberIDs: []string{"500", "501"},
		}},
	})
	if err != nil {
		t.Fatalf("create pool sub: %v", err)
	}
	subID := created.Created[0].ID

	// Check 1: updated_at unchanged -> 0 post requests!
	if _, err := svc.StartCheck(context.Background(), env.datasetID, StartCheckRequest{SubscriptionIDs: []string{subID}}); err != nil {
		t.Fatalf("check 1: %v", err)
	}
	waitForJobDone(t, svc, env.datasetID)
	if browseCalls != 0 {
		t.Fatalf("expected 0 post requests when updated_at unchanged, got %d", browseCalls)
	}

	// Check 2: updated_at changed, old post 120 and new post 600 added -> fetch ONLY diff!
	meta.UpdatedAt = "2026-01-02T00:00:00Z"
	meta.PostIDs = []string{"500", "120", "501", "600"}
	if _, err := svc.StartCheck(context.Background(), env.datasetID, StartCheckRequest{SubscriptionIDs: []string{subID}}); err != nil {
		t.Fatalf("check 2: %v", err)
	}
	waitForJobDone(t, svc, env.datasetID)
	if browseCalls != 1 {
		t.Fatalf("expected exactly 1 diff batch request, got %d", browseCalls)
	}
	inbox, _ := svc.ListInbox(context.Background(), env.datasetID, InboxQuery{Status: "pending"})
	if len(inbox.Items) != 2 {
		t.Fatalf("expected 2 diff items (120, 600), got %d", len(inbox.Items))
	}
}

func TestDanbooruFavoritesOrderedPrefixStopK3(t *testing.T) {
	env := newTestEnv(t)
	var pagesFetched int
	svc := env.newService(Dependencies{
		DanbooruBrowse: func(_ context.Context, _ discovery.Request, opt discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
			pagesFetched++
			return &discovery.DanbooruBrowsePage{
				Items: []discovery.DanbooruPost{
					{ID: "77", URL: "https://danbooru.donmai.us/posts/77", Title: "OldFavNewlyAdded", FileExt: "jpg", Downloadable: true},
					{ID: "500", URL: "https://danbooru.donmai.us/posts/500", FileExt: "jpg", Downloadable: true},
					{ID: "499", URL: "https://danbooru.donmai.us/posts/499", FileExt: "jpg", Downloadable: true},
					{ID: "498", URL: "https://danbooru.donmai.us/posts/498", FileExt: "jpg", Downloadable: true},
					{ID: "497", URL: "https://danbooru.donmai.us/posts/497", FileExt: "jpg", Downloadable: true},
				},
				NextCursor: "should-not-be-fetched",
			}, nil
		},
	})
	created, err := svc.Create(context.Background(), env.datasetID, CreateSubscriptionsRequest{
		Sources: []CreateSubscriptionSource{{
			Source:      collect.SourceSpec{Site: "danbooru", Kind: "favorites", Reference: "alice"},
			SeedHeadIDs: []string{"500", "499", "498"},
		}},
	})
	if err != nil {
		t.Fatalf("create fav sub: %v", err)
	}
	if _, err := svc.StartCheck(context.Background(), env.datasetID, StartCheckRequest{SubscriptionIDs: []string{created.Created[0].ID}}); err != nil {
		t.Fatalf("start check: %v", err)
	}
	waitForJobDone(t, svc, env.datasetID)
	if pagesFetched != 1 {
		t.Fatalf("expected early stop on K=3 consecutive anchors in 1 page, fetched %d", pagesFetched)
	}
	inbox, _ := svc.ListInbox(context.Background(), env.datasetID, InboxQuery{Status: "pending"})
	if len(inbox.Items) != 1 || inbox.Items[0].WorkID != "77" {
		t.Fatalf("expected only post 77 discovered, got %+v", inbox.Items)
	}
}

func TestPixivStrictUint64EarlyStopAndTwitterPhotoAnd401(t *testing.T) {
	env := newTestEnv(t)
	pixivYielded := 0
	var twitterURLSeen string
	var twitterCalls int

	svc := env.newService(Dependencies{
		WalkNative: func(_ context.Context, req discovery.Request, targetURL string, _ int, yield func(nativesites.Item) error) error {
			switch req.Site {
			case "pixiv":
				// Notice "100000000" > "99999999" numerically, whereas lexically "100000000" < "99999999"!
				feed := []nativesites.Item{
					{ID: "100000002", URL: "https://www.pixiv.net/artworks/100000002", Title: "New2", PreviewURL: "https://i.pximg.net/c/250x250_80_a2/img-master/2.jpg", MediaCount: 2},
					{ID: "100000000", URL: "https://www.pixiv.net/artworks/100000000", Title: "New1", PreviewURL: "https://i.pximg.net/c/250x250_80_a2/img-master/1.jpg", MediaCount: 1},
					{ID: "99999999", URL: "https://www.pixiv.net/artworks/99999999", Title: "OldWatermark", MediaCount: 1},
					{ID: "99999998", URL: "https://www.pixiv.net/artworks/99999998", Title: "MustNotReach", MediaCount: 1},
				}
				for _, it := range feed {
					pixivYielded++
					if err := yield(it); err != nil {
						return err
					}
				}
				return nil
			case "twitter":
				twitterURLSeen = targetURL
				twitterCalls++
				return nativesites.NewStatusError(http.StatusUnauthorized)
			default:
				return nil
			}
		},
	})

	created, err := svc.Create(context.Background(), env.datasetID, CreateSubscriptionsRequest{
		Sources: []CreateSubscriptionSource{
			{
				Source:      collect.SourceSpec{Site: "pixiv", Kind: "timeline", URL: "https://www.pixiv.net/users/42/artworks"},
				SeedHeadIDs: []string{"99999999"},
			},
			{
				Source:      collect.SourceSpec{Site: "twitter", Kind: "timeline", URL: "https://x.com/artist_x/media"},
				SeedHeadIDs: []string{"1800000000000000000"},
			},
		},
	})
	if err != nil {
		t.Fatalf("create pixiv+twitter subs: %v", err)
	}
	if _, err := svc.StartCheck(context.Background(), env.datasetID, StartCheckRequest{}); err != nil {
		t.Fatalf("start check: %v", err)
	}
	waitForJobDone(t, svc, env.datasetID)

	// Pixiv must early-stop on 99999999 (3rd item) and never reach 4th item.
	if pixivYielded != 3 {
		t.Fatalf("expected Pixiv timeline to early-stop at item 3, yielded %d", pixivYielded)
	}
	inbox, _ := svc.ListInbox(context.Background(), env.datasetID, InboxQuery{Site: "pixiv", Status: "pending"})
	if len(inbox.Items) != 2 {
		t.Fatalf("expected 2 Pixiv works > 99999999, got %d", len(inbox.Items))
	}

	// Twitter must append ?filter=photo and mark auth_required immediately without retrying.
	if twitterURLSeen != "https://x.com/artist_x/media?filter=photo" {
		t.Fatalf("expected twitter ?filter=photo, got %q", twitterURLSeen)
	}
	if twitterCalls != 1 {
		t.Fatalf("expected 1 twitter attempt (no retry on 401), got %d", twitterCalls)
	}
	twSub, _ := svc.getSubscription(context.Background(), env.datasetID, created.Created[1].ID)
	if twSub.LastCheckStatus != "auth_required" {
		t.Fatalf("expected twitter auth_required, got %q", twSub.LastCheckStatus)
	}
}

func TestPawchiveNonMonotonicAndExhentaiSearchGalleries(t *testing.T) {
	env := newTestEnv(t)
	var ehEnriched bool

	svc := env.newService(Dependencies{
		WalkNative: func(_ context.Context, req discovery.Request, targetURL string, _ int, yield func(nativesites.Item) error) error {
			switch req.Site {
			case "pawchive":
				feed := []nativesites.Item{
					{ID: "patreon:u1:post-z", URL: "https://pawchive.pw/patreon/user/u1/post/post-z", Title: "Post Z", PreviewURL: "https://img.pawchive.pw/thumbnail/a.jpg", MediaCount: 3},
					{ID: "patreon:u1:0001-a", URL: "https://pawchive.pw/patreon/user/u1/post/0001-a", Title: "Post A", PreviewURL: "https://img.pawchive.pw/thumbnail/b.jpg", MediaCount: 1},
					{ID: "patreon:u1:old-1", URL: "https://pawchive.pw/patreon/user/u1/post/old-1"},
					{ID: "patreon:u1:old-2", URL: "https://pawchive.pw/patreon/user/u1/post/old-2"},
					{ID: "patreon:u1:old-3", URL: "https://pawchive.pw/patreon/user/u1/post/old-3"},
					{ID: "patreon:u1:old-4", URL: "https://pawchive.pw/patreon/user/u1/post/old-4"},
					{ID: "patreon:u1:old-5", URL: "https://pawchive.pw/patreon/user/u1/post/old-5"},
					{ID: "patreon:u1:should-not-see", URL: "https://pawchive.pw/patreon/user/u1/post/should-not-see"},
				}
				for _, it := range feed {
					if err := yield(it); err != nil {
						return err
					}
				}
				return nil
			case "exhentai":
				feed := []nativesites.Item{
					{ID: "3000500", Kind: "gallery", URL: "https://e-hentai.org/g/3000500/0123456789/", Title: "Gallery New", MediaCount: 12, Meta: map[string]any{"gallery_token": "0123456789"}},
					{ID: "3000400", Kind: "gallery", URL: "https://e-hentai.org/g/3000400/abcdef0123/", Title: "Gallery Old 1", MediaCount: 8, Meta: map[string]any{"gallery_token": "abcdef0123"}},
				}
				for _, it := range feed {
					if err := yield(it); err != nil {
						return err
					}
				}
				return nil
			}
			return nil
		},
		EnrichEH: func(_ context.Context, res map[string]any, _ scheduler.Policy, _ string, _ float64) (map[string]any, error) {
			ehEnriched = true
			cands := res["candidates"].([]map[string]any)
			cands[0]["title"] = "Enriched EH Gallery"
			cands[0]["thumbnail_url"] = "https://ehgt.org/t/ab/cd/cover.jpg"
			cands[0]["media_count"] = 24
			return res, nil
		},
	})

	_, err := svc.Create(context.Background(), env.datasetID, CreateSubscriptionsRequest{
		Sources: []CreateSubscriptionSource{
			{
				Source:      collect.SourceSpec{Site: "pawchive", Kind: "timeline", URL: "https://pawchive.pw/patreon/user/u1"},
				SeedHeadIDs: []string{"patreon:u1:old-1", "patreon:u1:old-2", "patreon:u1:old-3", "patreon:u1:old-4", "patreon:u1:old-5"},
			},
			{
				Source:      collect.SourceSpec{Site: "exhentai", Kind: "eh_search", URL: "https://e-hentai.org/?f_search=artist:demo"},
				SeedHeadIDs: []string{"3000400"},
			},
		},
	})
	if err != nil {
		t.Fatalf("create pawchive+eh subs: %v", err)
	}
	if _, err := svc.StartCheck(context.Background(), env.datasetID, StartCheckRequest{}); err != nil {
		t.Fatalf("start check: %v", err)
	}
	waitForJobDone(t, svc, env.datasetID)

	pawInbox, _ := svc.ListInbox(context.Background(), env.datasetID, InboxQuery{Site: "pawchive", Status: "pending"})
	if len(pawInbox.Items) != 2 {
		t.Fatalf("expected 2 pawchive items (stopped at K=5), got %d", len(pawInbox.Items))
	}
	ehInbox, _ := svc.ListInbox(context.Background(), env.datasetID, InboxQuery{Site: "exhentai", Status: "pending"})
	if !ehEnriched || len(ehInbox.Items) != 1 {
		t.Fatalf("expected 1 enriched EH gallery item, enriched=%v count=%d", ehEnriched, len(ehInbox.Items))
	}
	g := ehInbox.Items[0]
	if g.Kind != "eh_gallery" || g.CanonicalURL != "https://e-hentai.org/g/3000500/0123456789/" || g.MediaCount != 24 || g.Title != "Enriched EH Gallery" {
		t.Fatalf("unexpected EH gallery inbox item: %+v", g)
	}
}

func TestInboxCollectIdempotencyReuseDedupAndSettlementRevert(t *testing.T) {
	env := newTestEnv(t)
	var attachedAssets []string
	var submittedReqs []collect.SubmitRequest
	batchID := "batch-sub-1"

	// Danbooru post 201 is in_library (asset-lib-201); post 202 needs download; EH gallery 9001 needs download.
	inDatasetWorks := map[string]bool{}
	svc := env.newService(Dependencies{
		DanbooruLocal: func(_ context.Context, _ string, postIDs []string) (map[string]string, map[string]bool, error) {
			local := map[string]string{"201": "asset-lib-201"}
			members := map[string]bool{}
			if inDatasetWorks["danbooru:202"] {
				local["202"] = "asset-ds-202"
				members["asset-ds-202"] = true
			}
			return local, members, nil
		},
		NativeImageAssets: func(_ context.Context, _, site string, workIDs []string) (map[gallerycatalog.NativeImageKey]string, error) {
			out := map[gallerycatalog.NativeImageKey]string{}
			for _, id := range workIDs {
				if inDatasetWorks[site+":"+id] {
					out[gallerycatalog.NativeImageKey{Site: site, WorkID: id, Page: 1}] = "asset-" + id
				}
			}
			return out, nil
		},
		AttachAssets: func(_ context.Context, _ string, ids []string) (int, error) {
			attachedAssets = append(attachedAssets, ids...)
			return len(ids), nil
		},
		SubmitCollect: func(_ context.Context, _ string, req collect.SubmitRequest, _ string) (*collect.SubmitResponse, error) {
			submittedReqs = append(submittedReqs, req)
			return &collect.SubmitResponse{BatchID: &batchID, QueuedSources: len(req.Sources), QueuedCount: 2}, nil
		},
	})

	// Create 2 subscriptions that both discover post 202 (tests cross-subscription dedup).
	created, err := svc.Create(context.Background(), env.datasetID, CreateSubscriptionsRequest{
		Sources: []CreateSubscriptionSource{
			{Source: collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "artist_a"}, InitBaseline: "defer"},
			{Source: collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "tag_b"}, InitBaseline: "defer"},
			{Source: collect.SourceSpec{Site: "exhentai", Kind: "eh_search", URL: "https://e-hentai.org/?f_search=foo"}, InitBaseline: "defer"},
		},
	})
	if err != nil {
		t.Fatalf("create subs: %v", err)
	}
	subA, subB, subEH := created.Created[0].ID, created.Created[1].ID, created.Created[2].ID
	now := nowTS()
	_, err = svc.insertDiscoveredItems(context.Background(), []discoveredItem{
		{DatasetID: env.datasetID, SubscriptionID: subA, Site: "danbooru", WorkID: "201", CanonicalURL: "https://danbooru.donmai.us/posts/201", Title: "LibReuse", Downloadable: true, MediaCount: 1, DiscoveredAt: now},
		{DatasetID: env.datasetID, SubscriptionID: subA, Site: "danbooru", WorkID: "202", CanonicalURL: "https://danbooru.donmai.us/posts/202", Title: "DownloadDan", Downloadable: true, MediaCount: 1, DiscoveredAt: now - 1},
		{DatasetID: env.datasetID, SubscriptionID: subB, Site: "danbooru", WorkID: "202", CanonicalURL: "https://danbooru.donmai.us/posts/202", Title: "DownloadDanDup", Downloadable: true, MediaCount: 1, DiscoveredAt: now - 2},
		{DatasetID: env.datasetID, SubscriptionID: subEH, Site: "exhentai", WorkID: "9001", CanonicalURL: "https://e-hentai.org/g/9001/abcdef0123/", Title: "Gallery9001", Downloadable: true, MediaCount: 10, DiscoveredAt: now - 3},
	})
	if err != nil {
		t.Fatalf("seed discovered items: %v", err)
	}

	inbox, err := svc.ListInbox(context.Background(), env.datasetID, InboxQuery{Status: "pending"})
	if err != nil || len(inbox.Items) != 4 {
		t.Fatalf("list inbox: len=%d err=%v", len(inbox.Items), err)
	}
	if inbox.Items[0].LocalState != "in_library" || inbox.Items[0].LocalAssetID == nil || *inbox.Items[0].LocalAssetID != "asset-lib-201" {
		t.Fatalf("expected live in_library overlay on item 201, got %+v", inbox.Items[0])
	}

	// Missing Idempotency-Key -> 422.
	itemIDs := []string{inbox.Items[0].ID, inbox.Items[1].ID, inbox.Items[3].ID}
	if _, err := svc.CollectInbox(context.Background(), env.datasetID, CollectInboxRequest{ItemIDs: itemIDs}, ""); err == nil {
		t.Fatalf("expected 422 for missing Idempotency-Key")
	}

	// Collect with Idempotency-Key: reuses 201 via AttachAssets, submits 202 + EH 9001 (mode="all"), propagates queued to subB's dup 202.
	res1, err := svc.CollectInbox(context.Background(), env.datasetID, CollectInboxRequest{ItemIDs: itemIDs}, "idem-1")
	if err != nil {
		t.Fatalf("collect inbox: %v", err)
	}
	if res1.ReusedCount != 1 || res1.QueuedCount != 2 || res1.BatchID == nil || *res1.BatchID != batchID {
		t.Fatalf("unexpected collect result: %+v", res1)
	}
	if !slices.Equal(attachedAssets, []string{"asset-lib-201"}) {
		t.Fatalf("expected AttachAssets([asset-lib-201]), got %v", attachedAssets)
	}
	if len(submittedReqs) != 1 || len(submittedReqs[0].Sources) != 2 {
		t.Fatalf("expected 1 collect.Submit with 2 sources (danbooru + eh_gallery), got %+v", submittedReqs)
	}
	if submittedReqs[0].Sources[1].Source.Kind != "eh_gallery" || submittedReqs[0].Sources[1].Range.Mode != "all" {
		t.Fatalf("expected eh_gallery mode=all submission, got %+v", submittedReqs[0].Sources[1])
	}

	// Replay with same Idempotency-Key -> identical response, zero extra Submit/Attach calls!
	res2, err := svc.CollectInbox(context.Background(), env.datasetID, CollectInboxRequest{ItemIDs: itemIDs}, "idem-1")
	if err != nil || res2.QueuedCount != res1.QueuedCount || res2.ReusedCount != res1.ReusedCount {
		t.Fatalf("idempotent replay mismatch: %+v vs %+v err=%v", res2, res1, err)
	}
	if len(submittedReqs) != 1 || len(attachedAssets) != 1 {
		t.Fatalf("idempotent replay must not re-execute side effects")
	}
	// Conflict with different item_ids -> 409!
	if _, err := svc.CollectInbox(context.Background(), env.datasetID, CollectInboxRequest{ItemIDs: []string{inbox.Items[0].ID}}, "idem-1"); err == nil {
		t.Fatalf("expected 409 idempotency_conflict")
	}

	// Duplicate pending item for 202 in subB should also have transitioned to queued!
	queuedInbox, _ := svc.ListInbox(context.Background(), env.datasetID, InboxQuery{Status: "queued"})
	if len(queuedInbox.Items) != 3 { // subA:202, subB:202, subEH:9001
		t.Fatalf("expected 3 queued items (including deduped subB:202), got %d", len(queuedInbox.Items))
	}

	// Simulate batch settlement: danbooru:202 landed in dataset, exhentai:9001 failed to download!
	inDatasetWorks["danbooru:202"] = true
	err = env.db.WriteTransaction(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec(`INSERT INTO crawl_batches(id,status,output_dir,concurrency,max_tasks,created_at,updated_at,finished_at) VALUES(?,?,?,?,?,?,?,?)`,
			batchID, "completed_with_errors", "/tmp/out", 4, 100, now, now, now)
		return e
	})
	if err != nil {
		t.Fatalf("insert crawl_batch: %v", err)
	}
	if err := svc.OnBatchSettled(context.Background(), batchID); err != nil {
		t.Fatalf("OnBatchSettled: %v", err)
	}

	// 202 (both subA & subB) -> collected; 9001 -> reverted to pending!
	pendingAfter, _ := svc.ListInbox(context.Background(), env.datasetID, InboxQuery{Status: "pending"})
	collectedAfter, _ := svc.ListInbox(context.Background(), env.datasetID, InboxQuery{Status: "collected"})
	if len(pendingAfter.Items) != 1 || pendingAfter.Items[0].WorkID != "9001" {
		t.Fatalf("expected failed EH gallery 9001 to revert to pending, got %+v", pendingAfter.Items)
	}
	if len(collectedAfter.Items) != 3 { // 201 reused + subA:202 + subB:202
		t.Fatalf("expected 3 collected items, got %d", len(collectedAfter.Items))
	}
}

func TestPatchRebaselineAndMetadataPreservation(t *testing.T) {
	env := newTestEnv(t)
	svc := env.newService(Dependencies{})

	created, err := svc.Create(context.Background(), env.datasetID, CreateSubscriptionsRequest{
		Sources: []CreateSubscriptionSource{
			{Source: collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "artist_one"}, SeedHeadIDs: []string{"500"}},
			{Source: collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "artist_two"}, SeedHeadIDs: []string{"600"}},
		},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	subID := created.Created[0].ID

	// Pure metadata PATCH preserves watermark & baseline_state='ready'.
	newLabel := "Renamed Artist"
	disabled := false
	newLimit := 300
	updated1, err := svc.Update(context.Background(), env.datasetID, subID, UpdateSubscriptionRequest{
		Label:      &newLabel,
		Enabled:    &disabled,
		CheckLimit: &newLimit,
	})
	if err != nil {
		t.Fatalf("metadata patch: %v", err)
	}
	if updated1.Label != newLabel || updated1.Enabled || updated1.CheckLimit != 300 || updated1.BaselineState != "ready" || updated1.watermarkID != "500" {
		t.Fatalf("metadata patch unexpectedly altered baseline: %+v wm=%q", updated1, updated1.watermarkID)
	}

	// Conflicting source PATCH returns 409 subscription_conflict.
	conflictSrc := collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "artist_two"}
	if _, err := svc.Update(context.Background(), env.datasetID, subID, UpdateSubscriptionRequest{Source: &conflictSrc}); err == nil {
		t.Fatalf("expected 409 on conflicting source PATCH")
	}

	// Query-changing PATCH resets watermark & marks needs_rebaseline.
	newSrc := collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "artist_one solo"}
	updated2, err := svc.Update(context.Background(), env.datasetID, subID, UpdateSubscriptionRequest{Source: &newSrc})
	if err != nil {
		t.Fatalf("source patch: %v", err)
	}
	if updated2.BaselineState != "needs_rebaseline" || updated2.watermarkID != "" {
		t.Fatalf("expected needs_rebaseline and cleared watermark, got state=%q wm=%q", updated2.BaselineState, updated2.watermarkID)
	}
}

func TestConcurrencyGuardSameSiteSerialAndCancelForDeletion(t *testing.T) {
	env := newTestEnv(t)
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var danbooruActive atomic.Int32
	var maxDanbooruConcurrent atomic.Int32

	svc := env.newService(Dependencies{
		DanbooruBrowse: func(ctx context.Context, _ discovery.Request, _ discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
			cur := danbooruActive.Add(1)
			for {
				prev := maxDanbooruConcurrent.Load()
				if cur <= prev || maxDanbooruConcurrent.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer danbooruActive.Add(-1)
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-release:
				return &discovery.DanbooruBrowsePage{}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	})

	_, err := svc.Create(context.Background(), env.datasetID, CreateSubscriptionsRequest{
		Sources: []CreateSubscriptionSource{
			{Source: collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "tag_a"}, SeedHeadIDs: []string{"10"}},
			{Source: collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "tag_b"}, SeedHeadIDs: []string{"20"}},
		},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	startRes, err := svc.StartCheck(context.Background(), env.datasetID, StartCheckRequest{})
	if err != nil {
		t.Fatalf("start check: %v", err)
	}
	<-started

	// Second concurrent StartCheck on same dataset must return 409 subscription_check_active.
	_, err = svc.StartCheck(context.Background(), env.datasetID, StartCheckRequest{})
	var own *Error
	if !errors.As(err, &own) || own.Status != 409 || own.Code != "subscription_check_active" {
		t.Fatalf("expected 409 subscription_check_active, got %v", err)
	}

	// Verify Activity Registry tracks subscription.check with correct ref.
	job := env.jobs.Get(startRes.JobID)
	if job == nil || job.Kind != "subscription.check" || job.Ref["dataset_id"] != env.datasetID {
		t.Fatalf("unexpected activity job projection: %+v", job)
	}

	// CancelForDeletion must cancel and drain cleanly before returning.
	cancelCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := svc.CancelForDeletion(cancelCtx, env.datasetID); err != nil {
		t.Fatalf("CancelForDeletion failed: %v", err)
	}
	if svc.activeJobIDFor(env.datasetID) != nil {
		t.Fatalf("expected active job drained after CancelForDeletion")
	}
	if maxDanbooruConcurrent.Load() > 1 {
		t.Fatalf("same-site checks must be strictly serial, max concurrent=%d", maxDanbooruConcurrent.Load())
	}
	close(release)
}

func TestHTTPContractStrictJSONAndEndpoints(t *testing.T) {
	env := newTestEnv(t)
	svc := env.newService(Dependencies{
		DanbooruBrowse: func(_ context.Context, _ discovery.Request, _ discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
			return &discovery.DanbooruBrowsePage{
				Items: []discovery.DanbooruPost{
					{ID: "801", URL: "https://danbooru.donmai.us/posts/801", Title: "New801", PreviewURL: "https://cdn.donmai.us/360x360/801.jpg", FileExt: "jpg", Downloadable: true},
				},
			}, nil
		},
	})
	mux := http.NewServeMux()
	svc.Register(mux)

	doJSON := func(method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		return rr
	}

	// Unknown field must be rejected with 422.
	rr := doJSON("POST", "/api/v1/datasets/"+env.datasetID+"/subscriptions", map[string]any{"sources": []any{}, "unknown_field": true}, nil)
	if rr.Code != 422 {
		t.Fatalf("expected 422 for unknown field, got %d body=%s", rr.Code, rr.Body.String())
	}

	// POST create -> 201 Created with Cache-Control: no-store.
	rr = doJSON("POST", "/api/v1/datasets/"+env.datasetID+"/subscriptions", CreateSubscriptionsRequest{
		Sources: []CreateSubscriptionSource{{
			Source:      collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "http_tag"},
			SeedHeadIDs: []string{"800"},
		}},
	}, nil)
	if rr.Code != 201 || rr.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 201 no-store, got %d cc=%q body=%s", rr.Code, rr.Header().Get("Cache-Control"), rr.Body.String())
	}
	var createRes CreateSubscriptionsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &createRes); err != nil || len(createRes.Created) != 1 {
		t.Fatalf("decode create response: %v body=%s", err, rr.Body.String())
	}
	subID := createRes.Created[0].ID

	// POST check with empty body -> 202 Accepted.
	req := httptest.NewRequest("POST", "/api/v1/datasets/"+env.datasetID+"/subscriptions/check", nil)
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != 202 {
		t.Fatalf("expected 202 for empty-body check, got %d body=%s", rr.Code, rr.Body.String())
	}
	waitForJobDone(t, svc, env.datasetID)

	// GET inbox -> 200 with 1 item.
	rr = doJSON("GET", "/api/v1/datasets/"+env.datasetID+"/subscriptions/inbox?status=pending", nil, nil)
	if rr.Code != 200 {
		t.Fatalf("expected 200 GET inbox, got %d body=%s", rr.Code, rr.Body.String())
	}
	var inboxRes ListInboxResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &inboxRes); err != nil || len(inboxRes.Items) != 1 {
		t.Fatalf("unexpected inbox response: %+v err=%v", inboxRes, err)
	}

	// POST decision ignore -> restore -> 200.
	itemID := inboxRes.Items[0].ID
	rr = doJSON("POST", "/api/v1/datasets/"+env.datasetID+"/subscriptions/inbox/decision", InboxDecisionRequest{ItemIDs: []string{itemID}, Action: "ignore"}, nil)
	if rr.Code != 200 {
		t.Fatalf("expected 200 ignore, got %d", rr.Code)
	}
	rr = doJSON("POST", "/api/v1/datasets/"+env.datasetID+"/subscriptions/inbox/decision", InboxDecisionRequest{ItemIDs: []string{itemID}, Action: "restore"}, nil)
	if rr.Code != 200 {
		t.Fatalf("expected 200 restore, got %d", rr.Code)
	}

	// GET runs -> 200 with 1 run.
	rr = doJSON("GET", "/api/v1/datasets/"+env.datasetID+"/subscriptions/"+subID+"/runs", nil, nil)
	if rr.Code != 200 {
		t.Fatalf("expected 200 runs, got %d", rr.Code)
	}
	var runsRes ListRunsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &runsRes); err != nil || len(runsRes.Items) != 1 {
		t.Fatalf("unexpected runs response: %+v err=%v", runsRes, err)
	}

	// DELETE subscription -> 204 No Content.
	rr = doJSON("DELETE", "/api/v1/datasets/"+env.datasetID+"/subscriptions/"+subID, nil, nil)
	if rr.Code != 204 {
		t.Fatalf("expected 204 delete, got %d", rr.Code)
	}
}

func TestCrossSiteConcurrencyLimitMax3(t *testing.T) {
	env := newTestEnv(t)
	var active atomic.Int32
	var maxActive atomic.Int32
	var wg sync.WaitGroup
	wg.Add(4)

	svc := env.newService(Dependencies{
		DanbooruBrowse: func(_ context.Context, _ discovery.Request, _ discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(40 * time.Millisecond)
			active.Add(-1)
			wg.Done()
			return &discovery.DanbooruBrowsePage{}, nil
		},
		WalkNative: func(_ context.Context, _ discovery.Request, _ string, _ int, _ func(nativesites.Item) error) error {
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(40 * time.Millisecond)
			active.Add(-1)
			wg.Done()
			return nil
		},
	})

	_, err := svc.Create(context.Background(), env.datasetID, CreateSubscriptionsRequest{
		Sources: []CreateSubscriptionSource{
			{Source: collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "a"}, SeedHeadIDs: []string{"1"}},
			{Source: collect.SourceSpec{Site: "pixiv", Kind: "timeline", URL: "https://www.pixiv.net/users/1/artworks"}, SeedHeadIDs: []string{"1"}},
			{Source: collect.SourceSpec{Site: "twitter", Kind: "timeline", URL: "https://x.com/u1/media"}, SeedHeadIDs: []string{"1"}},
			{Source: collect.SourceSpec{Site: "pawchive", Kind: "timeline", URL: "https://pawchive.pw/patreon/user/u1"}, SeedHeadIDs: []string{"patreon:u1:1"}},
		},
	})
	if err != nil {
		t.Fatalf("create 4 sites: %v", err)
	}
	if _, err := svc.StartCheck(context.Background(), env.datasetID, StartCheckRequest{}); err != nil {
		t.Fatalf("start check: %v", err)
	}
	waitForJobDone(t, svc, env.datasetID)
	wg.Wait()
	if maxActive.Load() > MaxCrossSiteWorkers {
		t.Fatalf("cross-site concurrency exceeded %d: got %d", MaxCrossSiteWorkers, maxActive.Load())
	}
}

func TestExpiredDanbooruCursorFallbackZeroLostZeroDuplicates(t *testing.T) {
	env := newTestEnv(t)
	var expiredOnce atomic.Bool
	expiredOnce.Store(true)
	var failPage2 atomic.Bool
	failPage2.Store(true)

	svc := env.newService(Dependencies{
		DanbooruBrowse: func(_ context.Context, _ discovery.Request, opt discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
			if opt.Cursor == "stale-cursor" && expiredOnce.CompareAndSwap(true, false) {
				return nil, &discovery.Error{Code: "invalid_danbooru_browse", Message: "游标过期"}
			}
			if opt.Cursor == "" {
				return &discovery.DanbooruBrowsePage{
					Items: []discovery.DanbooruPost{
						{ID: "55", URL: "https://danbooru.donmai.us/posts/55", Title: "P55", FileExt: "jpg", Downloadable: true},
						{ID: "54", URL: "https://danbooru.donmai.us/posts/54", Title: "P54", FileExt: "jpg", Downloadable: true},
					},
					NextCursor: "stale-cursor",
				}, nil
			}
			if failPage2.Load() {
				return nil, errors.New("network reset")
			}
			return &discovery.DanbooruBrowsePage{
				Items: []discovery.DanbooruPost{
					{ID: "53", URL: "https://danbooru.donmai.us/posts/53", Title: "P53", FileExt: "jpg", Downloadable: true},
					{ID: "50", URL: "https://danbooru.donmai.us/posts/50", Title: "P50", FileExt: "jpg", Downloadable: true},
				},
			}, nil
		},
	})

	created, err := svc.Create(context.Background(), env.datasetID, CreateSubscriptionsRequest{
		Sources: []CreateSubscriptionSource{{
			Source:      collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "fallback_tag"},
			SeedHeadIDs: []string{"50"},
		}},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	subID := created.Created[0].ID

	// Run 1 fails on page 2 after saving 55, 54.
	_, _ = svc.StartCheck(context.Background(), env.datasetID, StartCheckRequest{SubscriptionIDs: []string{subID}})
	waitForJobDone(t, svc, env.datasetID)

	// Run 2 resumes with stale-cursor -> gets invalid_danbooru_browse -> falls back cleanly to head scan.
	failPage2.Store(false)
	_, _ = svc.StartCheck(context.Background(), env.datasetID, StartCheckRequest{SubscriptionIDs: []string{subID}, Mode: "resume"})
	waitForJobDone(t, svc, env.datasetID)

	sub, _ := svc.getSubscription(context.Background(), env.datasetID, subID)
	if sub.watermarkID != "55" || sub.LastCheckStatus != "ok" || sub.HasResumeCursor {
		t.Fatalf("expected clean fallback close to wm=55, got wm=%q status=%q cursor=%v", sub.watermarkID, sub.LastCheckStatus, sub.HasResumeCursor)
	}
	inbox, _ := svc.ListInbox(context.Background(), env.datasetID, InboxQuery{Status: "pending"})
	if len(inbox.Items) != 3 {
		t.Fatalf("expected exact 3 items (55,54,53) with zero duplicates, got %d", len(inbox.Items))
	}
	var gotIDs []string
	for _, it := range inbox.Items {
		gotIDs = append(gotIDs, it.WorkID)
	}
	for _, want := range []string{"55", "54", "53"} {
		if !slices.Contains(gotIDs, want) {
			t.Fatalf("missing item %s in %v", want, gotIDs)
		}
	}
}

func TestFetchNowBaselineFailureDoesNotFailCreate(t *testing.T) {
	env := newTestEnv(t)
	svc := env.newService(Dependencies{
		DanbooruBrowse: func(_ context.Context, _ discovery.Request, _ discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
			return nil, errors.New("offline")
		},
	})
	res, err := svc.Create(context.Background(), env.datasetID, CreateSubscriptionsRequest{
		Sources: []CreateSubscriptionSource{{
			Source:       collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "offline_tag"},
			InitBaseline: "fetch_now",
		}},
	})
	if err != nil || len(res.Created) != 1 {
		t.Fatalf("create should succeed with uninitialized state when fetch_now fails: res=%+v err=%v", res, err)
	}
	if res.Created[0].BaselineState != "uninitialized" || res.Created[0].LastCheckStatus != "error" {
		t.Fatalf("unexpected state on failed fetch_now: %+v", res.Created[0])
	}
	// Verify zero old items inserted.
	inbox, _ := svc.ListInbox(context.Background(), env.datasetID, InboxQuery{})
	if len(inbox.Items) != 0 {
		t.Fatalf("baseline must not insert items, got %d", len(inbox.Items))
	}
	_ = fmt.Sprint(strconv.Itoa(len(inbox.Items)))
}

func TestPixivSearchGraceWindowAndPawchivePartialResumeAndStartupRecovery(t *testing.T) {
	env := newTestEnv(t)
	var pawFailOnce atomic.Bool
	pawFailOnce.Store(true)
	var pawSeenOffsets []string

	svc := env.newService(Dependencies{
		WalkNative: func(_ context.Context, req discovery.Request, targetURL string, _ int, yield func(nativesites.Item) error) error {
			switch req.Site {
			case "pixiv":
				// Pixiv search order=date_d can have minor ID out-of-order: 4 old IDs, then 1 new ID 205, then 5 old IDs (triggers K=5 stop).
				feed := []nativesites.Item{
					{ID: "210", URL: "https://www.pixiv.net/artworks/210", Title: "P210", MediaCount: 1},
					{ID: "199", URL: "https://www.pixiv.net/artworks/199"},
					{ID: "198", URL: "https://www.pixiv.net/artworks/198"},
					{ID: "197", URL: "https://www.pixiv.net/artworks/197"},
					{ID: "196", URL: "https://www.pixiv.net/artworks/196"},
					{ID: "205", URL: "https://www.pixiv.net/artworks/205", Title: "OutOfOrderNew", MediaCount: 1},
					{ID: "195", URL: "https://www.pixiv.net/artworks/195"},
					{ID: "194", URL: "https://www.pixiv.net/artworks/194"},
					{ID: "193", URL: "https://www.pixiv.net/artworks/193"},
					{ID: "192", URL: "https://www.pixiv.net/artworks/192"},
					{ID: "191", URL: "https://www.pixiv.net/artworks/191"},
					{ID: "999", URL: "https://www.pixiv.net/artworks/999", Title: "MustNotReachAfterK5"},
				}
				for _, it := range feed {
					if err := yield(it); err != nil {
						return err
					}
				}
				return nil
			case "pawchive":
				pawSeenOffsets = append(pawSeenOffsets, targetURL)
				if pawFailOnce.CompareAndSwap(true, false) {
					_ = yield(nativesites.Item{ID: "fanbox:u2:new-1", URL: "https://pawchive.pw/fanbox/user/u2/post/new-1", Title: "New1", MediaCount: 1})
					_ = yield(nativesites.Item{ID: "fanbox:u2:new-2", URL: "https://pawchive.pw/fanbox/user/u2/post/new-2", Title: "New2", MediaCount: 1})
					return errors.New("connection reset mid-stream")
				}
				// Re-read the last persisted work before continuing at the next offset.
				for _, it := range []nativesites.Item{
					{ID: "fanbox:u2:new-2", URL: "https://pawchive.pw/fanbox/user/u2/post/new-2", Title: "New2", MediaCount: 1},
					{ID: "fanbox:u2:new-3", URL: "https://pawchive.pw/fanbox/user/u2/post/new-3", Title: "New3", MediaCount: 1},
					{ID: "fanbox:u2:old-1", URL: "https://pawchive.pw/fanbox/user/u2/post/old-1"},
					{ID: "fanbox:u2:old-2", URL: "https://pawchive.pw/fanbox/user/u2/post/old-2"},
					{ID: "fanbox:u2:old-3", URL: "https://pawchive.pw/fanbox/user/u2/post/old-3"},
					{ID: "fanbox:u2:old-4", URL: "https://pawchive.pw/fanbox/user/u2/post/old-4"},
					{ID: "fanbox:u2:old-5", URL: "https://pawchive.pw/fanbox/user/u2/post/old-5"},
				} {
					if err := yield(it); err != nil {
						return err
					}
				}
				return nil
			}
			return nil
		},
	})

	created, err := svc.Create(context.Background(), env.datasetID, CreateSubscriptionsRequest{
		Sources: []CreateSubscriptionSource{
			{
				Source:      collect.SourceSpec{Site: "pixiv", Kind: "search", Query: "original_tag"},
				SeedHeadIDs: []string{"200"},
			},
			{
				Source:      collect.SourceSpec{Site: "pawchive", Kind: "search", Query: "catgirl"},
				SeedHeadIDs: []string{"fanbox:u2:old-1", "fanbox:u2:old-2", "fanbox:u2:old-3", "fanbox:u2:old-4", "fanbox:u2:old-5"},
			},
		},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	pawID := created.Created[1].ID

	// Run 1: Pixiv search captures 210 AND out-of-order 205 (within K=5 grace window), stops before 999; Pawchive fails mid-stream as partial.
	if _, err := svc.StartCheck(context.Background(), env.datasetID, StartCheckRequest{}); err != nil {
		t.Fatalf("start check 1: %v", err)
	}
	waitForJobDone(t, svc, env.datasetID)

	pixivInbox, _ := svc.ListInbox(context.Background(), env.datasetID, InboxQuery{Site: "pixiv", Status: "pending"})
	if len(pixivInbox.Items) != 2 {
		t.Fatalf("expected 2 pixiv search items (210 and out-of-order 205), got %d", len(pixivInbox.Items))
	}
	pawSub1, _ := svc.getSubscription(context.Background(), env.datasetID, pawID)
	if pawSub1.LastCheckStatus != "partial" || !pawSub1.HasResumeCursor || pawSub1.resumeCursor.Offset != 2 {
		t.Fatalf("expected pawchive partial with offset 2, got status=%q cursor=%+v", pawSub1.LastCheckStatus, pawSub1.resumeCursor)
	}

	// Run 2 verifies new-2 at offset 1 and consumes the remaining works once.
	if _, err := svc.StartCheck(context.Background(), env.datasetID, StartCheckRequest{SubscriptionIDs: []string{pawID}, Mode: "resume"}); err != nil {
		t.Fatalf("start check 2: %v", err)
	}
	waitForJobDone(t, svc, env.datasetID)

	if len(pawSeenOffsets) != 2 || !strings.Contains(pawSeenOffsets[1], "o=1") {
		t.Fatalf("expected Pawchive to verify the previous item at offset 1, got %v", pawSeenOffsets)
	}
	pawSub2, _ := svc.getSubscription(context.Background(), env.datasetID, pawID)
	if pawSub2.LastCheckStatus != "ok" || pawSub2.HasResumeCursor {
		t.Fatalf("expected pawchive ok & cleared cursor, got %q %v", pawSub2.LastCheckStatus, pawSub2.HasResumeCursor)
	}
	pawInbox, _ := svc.ListInbox(context.Background(), env.datasetID, InboxQuery{Site: "pawchive", Status: "pending"})
	if len(pawInbox.Items) != 3 {
		t.Fatalf("expected 3 pawchive items (new-1, new-2, new-3), got %d", len(pawInbox.Items))
	}

	// Startup recovery: stale 'running' run -> 'cancelled', queued item with missing batch -> reverted to 'pending'.
	now := nowTS()
	err = env.db.WriteTransaction(context.Background(), func(tx *sql.Tx) error {
		if _, e := tx.Exec(`INSERT INTO dataset_subscription_runs(id,dataset_id,subscription_id,trigger,status,started_at) VALUES('stale-run',?,?,'manual','running',?)`, env.datasetID, pawID, now); e != nil {
			return e
		}
		_, e := tx.Exec(`UPDATE dataset_subscription_items SET status='queued', crawl_batch_id='missing-batch' WHERE id=?`, pawInbox.Items[0].ID)
		return e
	})
	if err != nil {
		t.Fatalf("seed startup recovery rows: %v", err)
	}
	if err := svc.Start(); err != nil {
		t.Fatalf("Start() recovery failed: %v", err)
	}
	runs, _ := svc.ListRuns(context.Background(), env.datasetID, pawID, 10)
	foundCancelled := false
	for _, r := range runs.Items {
		if r.ID == "stale-run" && r.Status == "cancelled" {
			foundCancelled = true
		}
	}
	if !foundCancelled {
		t.Fatalf("expected stale-run marked cancelled on Start(), got %+v", runs.Items)
	}
	afterStart, _ := svc.ListInbox(context.Background(), env.datasetID, InboxQuery{Site: "pawchive", Status: "pending"})
	if len(afterStart.Items) != 3 {
		t.Fatalf("expected queued item for missing batch reverted to pending on Start(), got %d pending", len(afterStart.Items))
	}
}

func TestOpenAPIResponseKeyConformance(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "httpapi", "openapi.json"))
	if err != nil {
		t.Fatalf("read openapi.json: %v", err)
	}
	var spec struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]any `json:"properties"`
				Required   []string       `json:"required"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatalf("parse openapi.json: %v", err)
	}

	assertSchema := func(name string, payload any) {
		t.Helper()
		schema, ok := spec.Components.Schemas[name]
		if !ok {
			t.Fatalf("schema %s missing from openapi.json", name)
		}
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		var obj map[string]any
		if err := json.Unmarshal(b, &obj); err != nil {
			t.Fatalf("unmarshal %s: %v", name, err)
		}
		for _, req := range schema.Required {
			if _, exists := obj[req]; !exists {
				t.Fatalf("%s missing required field %q in %s", name, req, string(b))
			}
		}
		for k := range obj {
			if _, allowed := schema.Properties[k]; !allowed {
				t.Fatalf("%s has unexpected extra property %q (additionalProperties: false) in %s", name, k, string(b))
			}
		}
	}

	assertSchema("SubscriptionView", Subscription{Source: collect.SourceSpec{Site: "danbooru", Kind: "search"}})
	assertSchema("SubscriptionSummary", SubscriptionSummary{})
	assertSchema("SubscriptionListResponse", ListSubscriptionsResponse{Items: []Subscription{}})
	assertSchema("SubscriptionBatchCreateResponse", CreateSubscriptionsResponse{Created: []Subscription{}, SkippedKeys: []string{}})
	assertSchema("SubscriptionCheckStartResponse", StartCheckResponse{JobID: "j1", SubscriptionIDs: []string{"s1"}})
	assertSchema("SubscriptionCheckCancelResponse", CancelCheckResponse{Cancelled: true, JobID: "j1"})
	assertSchema("SubscriptionInboxCounts", InboxCounts{})
	assertSchema("SubscriptionInboxItem", InboxItem{Tags: map[string][]string{}})
	assertSchema("SubscriptionInboxResponse", ListInboxResponse{Items: []InboxItem{}})
	assertSchema("SubscriptionInboxCollectResponse", CollectInboxResponse{ItemIDs: []string{}})
	assertSchema("SubscriptionInboxDecisionResponse", InboxDecisionResponse{ItemIDs: []string{}})
	assertSchema("SubscriptionRunView", SubscriptionRun{})
	assertSchema("SubscriptionRunListResponse", ListRunsResponse{Items: []SubscriptionRun{}})
}

func TestCollectInboxMarksCollectedWhenSubmitReusesWithoutBatch(t *testing.T) {
	env := newTestEnv(t)
	reusedDuringSubmit := false
	svc := env.newService(Dependencies{
		DanbooruLocal: func(_ context.Context, _ string, _ []string) (map[string]string, map[string]bool, error) {
			if reusedDuringSubmit {
				return map[string]string{"701": "asset-raced-701"}, map[string]bool{"asset-raced-701": true}, nil
			}
			return map[string]string{}, map[string]bool{}, nil
		},
		SubmitCollect: func(_ context.Context, _ string, _ collect.SubmitRequest, _ string) (*collect.SubmitResponse, error) {
			reusedDuringSubmit = true
			return &collect.SubmitResponse{BatchID: nil, ReusedCount: 1, SkippedCount: 0}, nil
		},
	})

	created, err := svc.Create(context.Background(), env.datasetID, CreateSubscriptionsRequest{
		Sources: []CreateSubscriptionSource{{
			Source:       collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "race_reuse"},
			InitBaseline: "defer",
		}},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_, err = svc.insertDiscoveredItems(context.Background(), []discoveredItem{{
		DatasetID: env.datasetID, SubscriptionID: created.Created[0].ID, Site: "danbooru",
		WorkID: "701", CanonicalURL: "https://danbooru.donmai.us/posts/701", Title: "P701",
		Downloadable: true, MediaCount: 1, DiscoveredAt: nowTS(),
	}})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	inbox, _ := svc.ListInbox(context.Background(), env.datasetID, InboxQuery{Status: "pending"})
	if len(inbox.Items) != 1 {
		t.Fatalf("expected 1 pending item, got %d", len(inbox.Items))
	}

	res, err := svc.CollectInbox(context.Background(), env.datasetID, CollectInboxRequest{ItemIDs: []string{inbox.Items[0].ID}}, "idem-race-reuse")
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	if res.BatchID != nil || res.ReusedCount != 1 || len(res.ItemIDs) != 1 {
		t.Fatalf("unexpected response: %+v", res)
	}
	pendingAfter, _ := svc.ListInbox(context.Background(), env.datasetID, InboxQuery{Status: "pending"})
	collectedAfter, _ := svc.ListInbox(context.Background(), env.datasetID, InboxQuery{Status: "collected"})
	if len(pendingAfter.Items) != 0 || len(collectedAfter.Items) != 1 {
		t.Fatalf("expected item transitioned to collected (not stuck pending): pending=%d collected=%d", len(pendingAfter.Items), len(collectedAfter.Items))
	}
	if collectedAfter.Items[0].ReusedAssetID == nil || *collectedAfter.Items[0].ReusedAssetID != "asset-raced-701" {
		t.Fatalf("expected reused_asset_id recorded, got %+v", collectedAfter.Items[0].ReusedAssetID)
	}
}

func TestDanbooruResumeAfterLoweringCheckLimit(t *testing.T) {
	env := newTestEnv(t)
	var failPage2 atomic.Bool
	failPage2.Store(true)

	svc := env.newService(Dependencies{
		DanbooruBrowse: func(_ context.Context, _ discovery.Request, opt discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
			if opt.Cursor == "" {
				items := make([]discovery.DanbooruPost, 0, 5)
				for i := 105; i >= 101; i-- {
					id := strconv.Itoa(i)
					items = append(items, discovery.DanbooruPost{ID: id, URL: "https://danbooru.donmai.us/posts/" + id, Title: "P" + id, FileExt: "jpg", Downloadable: true})
				}
				return &discovery.DanbooruBrowsePage{Items: items, NextCursor: "p2"}, nil
			}
			if failPage2.Load() {
				return nil, nativesites.NewStatusError(http.StatusTooManyRequests)
			}
			return &discovery.DanbooruBrowsePage{
				Items: []discovery.DanbooruPost{
					{ID: "100", URL: "https://danbooru.donmai.us/posts/100", Title: "P100", FileExt: "jpg", Downloadable: true},
				},
			}, nil
		},
	})

	created, err := svc.Create(context.Background(), env.datasetID, CreateSubscriptionsRequest{
		Sources: []CreateSubscriptionSource{{
			Source:      collect.SourceSpec{Site: "danbooru", Kind: "search", Query: "lower_limit_tag"},
			CheckLimit:  50,
			SeedHeadIDs: []string{"100"},
		}},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	subID := created.Created[0].ID

	// Run 1 scans 5 items on page 1, fails on page 2 -> resumeCursor.ScannedCount == 5.
	_, _ = svc.StartCheck(context.Background(), env.datasetID, StartCheckRequest{SubscriptionIDs: []string{subID}})
	waitForJobDone(t, svc, env.datasetID)

	// Lower check_limit below previous ScannedCount (3 < 5).
	lower := 3
	if _, err := svc.Update(context.Background(), env.datasetID, subID, UpdateSubscriptionRequest{CheckLimit: &lower}); err != nil {
		t.Fatalf("patch lower check_limit: %v", err)
	}

	// Run 2 resumes and must still execute at least 1 page and close watermark cleanly.
	failPage2.Store(false)
	_, _ = svc.StartCheck(context.Background(), env.datasetID, StartCheckRequest{SubscriptionIDs: []string{subID}, Mode: "resume"})
	waitForJobDone(t, svc, env.datasetID)

	sub, _ := svc.getSubscription(context.Background(), env.datasetID, subID)
	if sub.LastCheckStatus != "ok" || sub.watermarkID != "105" || sub.HasResumeCursor {
		t.Fatalf("expected clean resume close after lowering check_limit, got status=%q wm=%q cursor=%v", sub.LastCheckStatus, sub.watermarkID, sub.HasResumeCursor)
	}
}
