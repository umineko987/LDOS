package gallery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeResolveRoutesAndOrderedBatch(t *testing.T) {
	r, err := NewNative(Settings{CacheFile: filepath.Join(t.TempDir(), "cache.sqlite"), PythonExecutable: "/missing/python"}, "/missing/executors")
	if err != nil || !r.NativeChannels() {
		t.Fatalf("new native runner: %v", err)
	}
	cases := []struct{ url, site, sub string }{
		{"https://danbooru.donmai.us/posts/42", "danbooru", "post"},
		{"https://example.com/image", "unknown", ""},
		{"x:https://x.com/user/status/42/photo/1", "twitter", "tweet"},
		{"exhentai:r:https://e-hentai.org/g/42/0123456789/", "exhentai", "gallery"},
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
	for _, raw := range []string{"twitter:https://example.com/abc", "pixiv:https://x.com/user/status/42", "generic:https://x.com/user/status/42", "https://name@x.com/user/status/42"} {
		if _, err := r.Resolve(ctx, raw); !errors.Is(err, ErrUnsupportedNativeURL) {
			t.Errorf("%s was not rejected: %v", raw, err)
		}
	}
	if _, err := r.ResolveBatch(ctx, []string{urls[0], "pixiv:https://x.com/user/status/42"}); !errors.Is(err, ErrUnsupportedNativeURL) {
		t.Fatalf("mismatched batch: %v", err)
	}
}

func TestNativeNeverFallsBackAndKeepsLegacyBatchOrder(t *testing.T) {
	legacy, req := newTestRunner(t)
	r, err := NewNative(legacy.settings, legacy.executorsRoot)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	urls := []string{"https://example.com/one", "https://x.com/user/status/42", "https://example.com/two", "https://x.com/search"}
	rows, err := r.ResolveBatch(ctx, urls)
	if err != nil || len(rows) != 4 || rows[0].Site != urls[0] || rows[1].Subcategory != "tweet" || rows[2].Site != urls[2] || rows[3].Site != "twitter" || rows[3].Supported {
		t.Fatalf("mixed batch: %+v, %v", rows, err)
	}
	req.OnStarted = func(int, string) error { t.Error("started a legacy worker"); return nil }
	for _, site := range []string{"", "generic", "unknown", "pixiv"} {
		req.URL, req.Site = urls[1], site
		got, err := r.Run(ctx, RunRequest{Request: req})
		if !errors.Is(err, ErrUnsupportedNativeURL) || got.PID != 0 {
			t.Errorf("site %q: %+v, %v", site, got, err)
		}
	}
	req.URL, req.Site = urls[3], "twitter"
	if _, err := r.Run(ctx, RunRequest{Request: req}); !errors.Is(err, ErrUnsupportedNativeURL) {
		t.Fatalf("unsupported native route fell back: %v", err)
	}
	if _, err := r.Capture(ctx, CaptureRequest{Request: req}); !errors.Is(err, ErrUnsupportedNativeURL) {
		t.Fatalf("native route reached legacy capture: %v", err)
	}
}

func TestNativeOutputDirectoryBoundary(t *testing.T) {
	base, outside := t.TempDir(), t.TempDir()
	root := filepath.Join(base, "allowed")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	r, err := NewNative(Settings{CacheFile: filepath.Join(base, "cache"), OutputRoots: []string{root}}, "")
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
