package discovery

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"ldos/backend/internal/nativesites"
	"ldos/backend/internal/scheduler"
)

func TestBrowseTimelineLookahead(t *testing.T) {
	for _, tc := range []struct {
		site, source, target, canonicalSite string
		limit, posts                        int
	}{
		{"pixiv", "http://pixiv.net/en/users/42/?from=profile", "https://www.pixiv.net/users/42/artworks", "pixiv", 1, 2},
		{"x", "https://twitter.com/Some_Artist/media/?s=12", "https://x.com/some_artist/media", "twitter", 1000, 1001},
		{"pixiv", "https://www.pixiv.net/users/42/artworks", "https://www.pixiv.net/users/42/artworks", "pixiv", 1, 0},
	} {
		t.Run(fmt.Sprintf("%s_%d", tc.site, tc.posts), func(t *testing.T) {
			validator := &transportValidator{}
			tr := nativeTransport(t, &transportPool{}, validator)
			tr.Native.Walk = func(ctx context.Context, _ *nativesites.Client, in nativesites.Input, emit func(nativesites.Item) error) error {
				if in.URL != tc.target || in.Site != tc.canonicalSite || in.Limit != tc.limit+1 || in.Mode != "browse" || in.ConfigFile != "fixture-config" {
					t.Fatalf("unexpected native request: %+v", in)
				}
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("timeline read has no deadline")
				}
				for i := 1; i <= tc.posts; i++ {
					if err := emit(nativesites.Item{ID: fmt.Sprint(i), Kind: "work", URL: tc.target, Title: "Fixture", Author: "Artist", MediaCount: 1}); err != nil {
						return err
					}
				}
				return nil
			}
			items, more, err := New(tr).BrowseTimeline(t.Context(), Request{Site: tc.site, URL: tc.source, Limit: tc.limit, ProxyMode: "direct", ConfigFile: "fixture-config", Policy: scheduler.DefaultPolicy()})
			if err != nil || items == nil || len(items) != min(tc.limit, tc.posts) || more != (tc.posts > tc.limit) || validator.direct != 1 {
				t.Fatalf("count=%d more=%v err=%v validations=%d", len(items), more, err, validator.direct)
			}
			for i, item := range items {
				if item["id"] != fmt.Sprint(i+1) || item["author"] != "Artist" || item["download_url"] != tc.target || item["media_count"] != 1 {
					t.Fatal(item)
				}
			}
		})
	}
}

func TestBrowseTimelineRejectsUnsafeRequestsBeforeNetwork(t *testing.T) {
	svc := &Service{}
	for _, req := range []Request{
		{Site: "pixiv", URL: "https://www.pixiv.net/users/42/artworks", Limit: 1001},
		{Site: "pixiv", URL: "https://www.pixiv.net/users/42/artworks", Limit: 0},
		{Site: "pixiv", URL: "https://www.pixiv.net/users/42/artworks", Limit: 1, ExtraArgs: []string{"--post-range=1-999999"}},
		{Site: "twitter", URL: "https://www.pixiv.net/users/42/artworks", Limit: 1},
		{Site: "twitter", URL: "https://user:secret@x.com/artist/media", Limit: 1},
	} {
		if items, more, err := svc.BrowseTimeline(t.Context(), req); err == nil || items != nil || more {
			t.Fatalf("browse(%+v) returned %v, %v, %v", req, items, more, err)
		}
	}
}

func TestBrowseTimelineFailsClosedOnNativeErrors(t *testing.T) {
	const secret = "fixture-secret"
	for _, tc := range []struct {
		err  error
		code string
	}{
		{nativesites.NewStatusError(http.StatusUnauthorized), "authentication"},
		{errors.New("late read failed: " + secret), "discovery_failed"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			tr := nativeTransport(t, &transportPool{}, &transportValidator{})
			tr.Native.Walk = func(_ context.Context, _ *nativesites.Client, _ nativesites.Input, emit func(nativesites.Item) error) error {
				if err := emit(nativesites.Item{ID: "42", Kind: "work"}); err != nil {
					return err
				}
				return tc.err
			}
			policy := scheduler.DefaultPolicy()
			policy.RetryLimit = 0
			items, more, err := New(tr).BrowseTimeline(t.Context(), Request{Site: "twitter", URL: "https://x.com/search?q=art", Limit: 1, ProxyMode: "direct", Policy: policy})
			var public *Error
			if !errors.As(err, &public) || public.Code != tc.code || strings.Contains(public.Error(), secret) || public.Details != nil || items != nil || more {
				t.Fatalf("items=%v, more=%v, err=%#v", items, more, err)
			}
		})
	}
}
