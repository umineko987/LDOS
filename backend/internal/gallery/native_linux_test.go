package gallery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeResolveRoutesAndOrderedBatch(t *testing.T) {
	r, err := NewNative(Settings{CacheFile: filepath.Join(t.TempDir(), "cache.sqlite")})
	if err != nil {
		t.Fatalf("new native runner: %v", err)
	}
	cases := []struct{ url, site, sub string }{
		{"https://danbooru.donmai.us/posts/42", "danbooru", "post"},
		{"https://example.com/image", "unknown", ""},
		{"https://x.com/user/status/42/photo/1", "twitter", "tweet"},
		{"https://e-hentai.org/g/42/0123456789/", "exhentai", "gallery"},
		{"https://exhentai.org/s/0123456789/42-7", "exhentai", "image"},
		{"https://www.pixiv.net/en/users/42/artworks/", "pixiv", "artworks"},
		{"https://pawchive.st/patreon/user/42/post/7", "pawchive", "post"},
		{"https://danbooru.donmai.us/posts?tags=fixture", "danbooru", "tag"},
		{"https://x.com/search?q=fixture", "twitter", "search"},
		{"https://x.com/search", "twitter", ""},
		{"https://mobile.x.com/test/media", "twitter", "media"},
		{"https://fxtwitter.com/test/status/42", "twitter", "tweet"},
		{"https://g.e-hentai.org/g/42/0123456789/", "exhentai", "gallery"},
		{"https://x.com/home/media", "twitter", ""},
		{"https://x.com.:8443/user/status/42", "twitter", ""},
		{"https://x.com:8443/user/status/42", "twitter", ""},
		{"https://www.pixiv.net/en/users/42/bookmarks/artworks", "pixiv", ""},
		{"https://www.pixiv.net/artworks%2F42", "pixiv", ""},
		{"https://pawchive.pw/patreon/user/../post/7", "pawchive", ""},
		{"https://danbooru.donmai.us/posts/42?api_key=private", "danbooru", ""},
		{"https://danbooru.donmai.us/posts/0", "danbooru", ""},
		{"https://pbs.twimg.com/media/fixture?format=jpg&name=small", "twitter", "media"},
		{"https://video.twimg.com/sample.mp4", "twitter", ""},
		{"https://e-hentai.org/?f_search=fixture", "exhentai", "search"},
	}
	var urls []string
	for _, tc := range cases {
		urls = append(urls, tc.url)
	}
	ctx := context.Background()
	rows, err := r.ResolveBatch(ctx, urls)
	if err != nil || len(rows) != len(cases) {
		t.Fatalf("batch: %+v %v", rows, err)
	}
	for i, tc := range cases {
		got, err := r.Resolve(ctx, tc.url)
		if err != nil || got != rows[i] || got.Site != tc.site || got.Subcategory != tc.sub || got.Supported != (tc.sub != "") {
			t.Errorf("%s: single = %+v, batch = %+v, err = %v", tc.url, got, rows[i], err)
		}
	}
	for _, raw := range []string{"twitter:https://example.com/abc", "exhentai:r:https://e-hentai.org/g/42/0123456789/", "ftp://x.com/user/status/42", "https://name@x.com/user/status/42"} {
		if _, err := r.Resolve(ctx, raw); !errors.Is(err, ErrUnsupportedNativeURL) {
			t.Errorf("%s was not rejected: %v", raw, err)
		}
	}
	if _, err := r.ResolveBatch(ctx, []string{urls[0], "ftp://x.com/user/status/42"}); !errors.Is(err, ErrUnsupportedNativeURL) {
		t.Fatalf("invalid batch: %v", err)
	}
}

func TestNativeRunRejectsUnsupportedURL(t *testing.T) {
	root := t.TempDir()
	r, err := NewNative(Settings{CacheFile: filepath.Join(root, "cache")})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ site, url string }{
		{"", "https://x.com/user/status/42"},
		{"generic", "https://example.com/file"},
		{"twitter", "https://example.com/file"},
		{"pixiv", "https://x.com/user/status/42"},
		{"twitter", "https://x.com/search"},
	} {
		res, err := r.Run(t.Context(), RunRequest{Request: Request{ID: "unsupported", Site: tc.site, URL: tc.url, OutputDir: root}, ValidateURL: func(context.Context, string) error {
			t.Fatal("unsupported URL reached network validation")
			return nil
		}})
		if !errors.Is(err, ErrUnsupportedNativeURL) || res.PID != 0 {
			t.Errorf("%+v: %+v, %v", tc, res, err)
		}
	}
}

func TestNativeOutputDirectoryBoundary(t *testing.T) {
	base, outside := t.TempDir(), t.TempDir()
	root := filepath.Join(base, "allowed")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	r, err := NewNative(Settings{CacheFile: filepath.Join(base, "cache"), OutputRoots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"relative", outside, root + "-suffix"} {
		res, err := r.Run(context.Background(), RunRequest{Request: Request{ID: "native", Site: "twitter", URL: "https://x.com/user/status/42", OutputDir: path}})
		if !errors.Is(err, ErrNativeConfiguration) || res.PID != 0 {
			t.Errorf("output %q = %+v %v", path, res, err)
		}
	}
}

func TestCancelAndStopAllDrainNativeDownloads(t *testing.T) {
	root := t.TempDir()
	r, err := NewNative(Settings{CacheFile: filepath.Join(root, "cache")})
	if err != nil {
		t.Fatal(err)
	}
	for _, stopAll := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		started, done := make(chan struct{}), make(chan error, 1)
		go func() {
			_, err := r.Run(ctx, RunRequest{
				Request: Request{ID: "active", Site: "twitter", URL: "https://pbs.twimg.com/media/fixture?format=jpg", OutputDir: root, HTTPTimeout: time.Second},
				ValidateURL: func(ctx context.Context, _ string) error {
					close(started)
					<-ctx.Done()
					return ctx.Err()
				},
			})
			done <- err
		}()
		select {
		case <-started:
		case <-ctx.Done():
			cancel()
			t.Fatal("native download never reached validation")
		}
		if stopAll {
			r.StopAll()
		} else if !r.Cancel("active") {
			t.Error("active download was not found")
		}
		err := <-done
		cancel()
		if !errors.Is(err, context.Canceled) || r.ActiveCount() != 0 {
			t.Fatalf("stopAll=%v: err=%v active=%d", stopAll, err, r.ActiveCount())
		}
	}
}
