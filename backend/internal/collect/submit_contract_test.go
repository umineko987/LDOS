package collect

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"ldos/backend/internal/crawls"
	"ldos/backend/internal/discovery"
)

func TestSubmitSingleWorkExclusionsUseCanonicalIdentity(t *testing.T) {
	for _, tc := range []struct{ site, url, id, other string }{
		{"pixiv", "https://www.pixiv.net/artworks/42", "42", "43"},
		{"twitter", "https://x.com/i/status/42", "42", "43"},
		{"pawchive", "https://pawchive.pw/patreon/user/12/post/42", "patreon:12:42", "patreon:99:42"},
	} {
		t.Run(tc.site, func(t *testing.T) {
			s := New(Dependencies{})
			src := SourceSpec{Kind: "single_work", Site: tc.site, URL: tc.url, WorkID: "43"}
			for _, rng := range []SubmitRange{
				{Mode: "all", ExcludedIDs: []string{tc.id}},
				{Mode: "explicit", ExcludedIDs: []string{tc.id}, Items: []SubmitItem{{ID: "43", URL: tc.url}}},
				{Mode: "all", ExcludedIDs: []string{tc.other}},
				{Mode: "explicit"},
			} {
				plan := submitPlan{}
				addresses := 0
				if err := s.compileTimelineSource(src, rng, nil, nil, &plan, func(string, crawls.Address, int) error {
					addresses++
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				want := 1
				if slices.Contains(rng.ExcludedIDs, tc.id) {
					want = 0
				}
				if addresses != want || plan.SkippedCount != 1-want {
					t.Fatalf("range %+v produced %d addresses, %d skips", rng, addresses, plan.SkippedCount)
				}
			}
		})
	}
}

func TestSubmitDanbooruCollectionLimitAndFixedPageLength(t *testing.T) {
	for _, tc := range []struct {
		kind, mode  string
		total, topN int
		want        int
	}{
		{"pool", "all", 2000, 0, 2000},
		{"pool", "all", 2001, 0, -1},
		{"favorite_group", "all", 2001, 0, -1},
		{"favorite_group", "top_n", 2001, 150, 150},
		{"search", "top_n", 270, 150, 150},
	} {
		t.Run(fmt.Sprintf("%s/%s/%d", tc.kind, tc.mode, tc.total), func(t *testing.T) {
			calls := 0
			svc := New(Dependencies{
				DanbooruReq: func(context.Context) (discovery.Request, error) { return discovery.Request{}, nil },
				DanbooruBrowse: func(_ context.Context, _ discovery.Request, opts discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
					if opts.Limit != 100 || (calls > 0 && opts.Cursor != strconv.Itoa(calls*100)) {
						t.Fatalf("incompatible cursor/page size: %+v", opts)
					}
					start := calls * opts.Limit
					end := min(start+opts.Limit, tc.total)
					calls++
					page := &discovery.DanbooruBrowsePage{}
					if tc.kind != "search" {
						page.Total = &tc.total
					}
					for i := start + 1; i <= end; i++ {
						page.Items = append(page.Items, discovery.DanbooruPost{ID: strconv.Itoa(i)})
					}
					if end < tc.total {
						page.NextCursor = strconv.Itoa(end)
					}
					return page, nil
				},
			})
			posts, err := svc.resolveDanbooruTargetPosts(context.Background(), SourceSpec{Kind: tc.kind}, SubmitRange{Mode: tc.mode, TopN: tc.topN})
			if tc.want < 0 {
				if e, ok := err.(*Error); !ok || e.Status != 422 || calls != 1 || len(posts) > 0 {
					t.Fatalf("oversize all: posts=%d calls=%d err=%v", len(posts), calls, err)
				}
				return
			}
			if err != nil || len(posts) != tc.want || posts[len(posts)-1].ID != strconv.Itoa(tc.want) {
				t.Fatalf("selected prefix: posts=%d err=%v", len(posts), err)
			}
		})
	}
}

func TestResolveDanbooruPasteDoesNotReturnAnUnbrowsableQuery(t *testing.T) {
	svc := New(Dependencies{RequireDataset: func(context.Context, string) error { return nil }})
	var urls []string
	for i := range 110 {
		urls = append(urls, fmt.Sprintf("https://danbooru.donmai.us/posts/%d", 10000000+i))
	}
	urls = append(urls, "https://danbooru.donmai.us/posts/1000000")
	res, err := svc.Resolve(context.Background(), "ds", ResolveRequest{Input: strings.Join(urls, "\n")})
	if err != nil || len(res.Sources) != 1 || len(res.Sources[0].Query) != discovery.MaxDanbooruQueryBytes {
		t.Fatalf("exact query limit: %+v err=%v", res, err)
	}
	urls = append(urls, "https://danbooru.donmai.us/posts/1000001")
	res, err = svc.Resolve(context.Background(), "ds", ResolveRequest{Input: strings.Join(urls, "\n")})
	if e, ok := err.(*Error); !ok || e.Status != 422 || len(res.Sources) != 0 {
		t.Fatalf("oversize query: %+v err=%v", res, err)
	}
}

func TestSubmitDeferredSourcesCountAddressesNotEstimatedDownloads(t *testing.T) {
	svc := New(Dependencies{})
	plan, err := svc.compilePlan(t.Context(), "ds", SubmitRequest{Sources: []SubmitSource{
		{Source: SourceSpec{Site: "danbooru", Kind: "search", Query: "tag"}, Range: SubmitRange{Mode: "all"}},
		{Source: SourceSpec{Site: "pixiv", Kind: "timeline", URL: "https://www.pixiv.net/users/42/artworks"}, Range: SubmitRange{Mode: "top_n", TopN: 50}},
		{Source: SourceSpec{Site: "exhentai", Kind: "eh_gallery", URL: "https://exhentai.org/g/42/0123456789/", Total: intPtr(5)}, Range: SubmitRange{Mode: "all"}},
	}}, false)
	if err != nil || plan.QueuedSources != 3 || plan.QueuedCount != 0 || len(plan.CrawlBody) == 0 {
		t.Fatalf("source-level submit: %+v err=%v", plan, err)
	}
}

func TestSubmitEHOnlyNewPagesDoNotBecomeWholeGallery(t *testing.T) {
	s := New(Dependencies{})
	src := SourceSpec{URL: "https://exhentai.org/g/42/0123456789/", Total: intPtr(5)}
	for _, tc := range []struct {
		rangeSpec SubmitRange
		want      []int
	}{
		{SubmitRange{Mode: "explicit", Items: []SubmitItem{{ID: "1"}, {ID: "2"}}}, []int{1, 2}},
		{SubmitRange{Mode: "all"}, nil},
	} {
		plan := submitPlan{}
		var addresses []crawls.Address
		err := s.compileEHSource(context.Background(), src, tc.rangeSpec, &plan, func(_ string, addr crawls.Address, _ int) error {
			addresses = append(addresses, addr)
			return nil
		})
		if err != nil || len(addresses) != 1 || !slices.Equal(addresses[0].EHPages, tc.want) || plan.QueuedCount != len(tc.want) {
			t.Fatalf("%+v: addresses=%+v enumerated=%d err=%v", tc.rangeSpec, addresses, plan.QueuedCount, err)
		}
	}
}
