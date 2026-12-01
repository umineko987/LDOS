package collect

import (
	"context"
	"testing"

	"ldos/backend/internal/crawls"
	"ldos/backend/internal/discovery"
	"ldos/backend/internal/nativesites"
	"ldos/backend/internal/network"
	"ldos/backend/internal/scheduler"
)

type nativeFixtureNetwork struct{}

func (nativeFixtureNetwork) ValidateStatic(raw string) (network.Target, error) {
	return network.ValidateSyntax(raw, false)
}
func (nativeFixtureNetwork) ValidateDirect(context.Context, string) ([]string, error) {
	return []string{"1.1.1.1"}, nil
}
func (v nativeFixtureNetwork) ValidateProxy(ctx context.Context, raw, _ string) ([]string, error) {
	return v.ValidateDirect(ctx, raw)
}

func TestRestrictedPixivProjectionIsSkippedByNativePlanner(t *testing.T) {
	const locked = "https://www.pixiv.net/artworks/42"
	const unknown = "https://www.pixiv.net/artworks/43"
	reader := discovery.NewNativeReader("")
	reader.Walk = func(_ context.Context, _ *nativesites.Client, in nativesites.Input, yield func(nativesites.Item) error) error {
		return yield(nativesites.Item{ID: urlPath(in.URL)[len("/artworks/"):], URL: in.URL, Kind: "work", Restricted: in.URL == locked})
	}
	transport := discovery.NewTransport(reader, nil, nativeFixtureNetwork{}, t.TempDir(), nil)
	adapter := &discovery.GalleryAdapter{Transport: transport}
	discover := func(ctx context.Context, site, target string, limit int, _ string) (map[string]any, error) {
		return adapter.Discover(ctx, discovery.Request{Site: site, URL: target, Limit: limit, Policy: scheduler.DefaultPolicy(), ProxyMode: "direct"})
	}
	svc := New(Dependencies{
		Transport: transport, Discover: discover,
		RequireDataset: func(context.Context, string) error { return nil },
	})
	planner := &crawls.Service{}
	for _, target := range []string{locked, unknown} {
		ctx := t.Context()
		res, err := svc.Browse(ctx, "ds", BrowseRequest{Source: SourceSpec{Site: "pixiv", URL: target, Kind: "single_work"}})
		if err != nil || len(res.Items) != 1 {
			t.Fatalf("browse %s: %+v %v", target, res, err)
		}
		item := res.Items[0]
		if target == locked && (item.Downloadable || item.MediaCount != 0 || item.UnavailableReason != "no_collectible_images" || item.PreviewURL != "") {
			t.Fatalf("restricted card: %+v", item)
		}
		if target == unknown && (!item.Downloadable || item.MediaCount != 0) {
			t.Fatalf("unrestricted work with unknown pages not selectable: %+v", item)
		}
		discovered, err := discover(ctx, "pixiv", target, 1, "post")
		if err != nil {
			t.Fatal(err)
		}
		units, _, err := planner.PlanMedia(ctx, mapSlice(discovered["candidates"]), scheduler.DefaultPolicy(), "direct", "", 1)
		if err != nil || (target == locked && len(units) != 0) || (target == unknown && (len(units) != 1 || len(units[0].ExtraArgs) != 0)) {
			t.Fatalf("plan %s: %+v %v", target, units, err)
		}
	}
}
