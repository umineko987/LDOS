package discovery

import (
	"ldos/backend/internal/nativesites"
	"testing"
)

func TestNativeMediaProjectionPreservesSourcePositions(t *testing.T) {
	row, _ := nativeRow("twitter", nativesites.Item{Kind: "work", MediaCount: 3, Media: []nativesites.Media{{Page: 1, URL: "https://example.invalid/video.mp4", Extension: "mp4"}, {Page: 2, URL: "https://example.invalid/second.jpg", Extension: "jpg"}, {Page: 3, URL: "https://example.invalid/third.webp", Extension: "webp"}}}, false)
	pages := row["native_image_pages"].([]int)
	if len(pages) != 2 || pages[0] != 2 || pages[1] != 3 || row["downloadable"] != true {
		t.Fatal(row)
	}
	animated, _ := nativeRow("pixiv", nativesites.Item{Kind: "work", MediaCount: 1, Meta: map[string]any{"type": "ugoira"}}, false)
	if animated["downloadable"] != false {
		t.Fatal(animated)
	}
	ordinary, _ := nativeRow("pixiv", nativesites.Item{Kind: "work", MediaCount: 8}, false)
	if ordinary["native_page_count"] != 8 {
		t.Fatal(ordinary)
	}
}

func TestNativeDiscoveryRejectsOtherSitesBeforeTransport(t *testing.T) {
	pool := &transportPool{}
	validator := &transportValidator{}
	svc := New(nativeTransport(t, pool, validator))
	for _, site := range []string{"pixiv", "danbooru"} {
		_, err := svc.Discover(t.Context(), Request{Site: site, URL: "https://example.invalid/posts?tags=fixture", ProxyMode: "required"})
		danErrorCode(t, err, "unsupported_url")
	}
	if len(pool.requests) != 0 || validator.direct != 0 || len(validator.proxy) != 0 {
		t.Fatal("unsupported address entered transport")
	}
}
