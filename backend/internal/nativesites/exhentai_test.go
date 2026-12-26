package nativesites

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const (
	exhentaiFixtureGallery   = "https://exhentai.org/g/42/abcdef1234/"
	exhentaiFixturePage      = "https://exhentai.org/s/0123456789/42-3"
	exhentaiFixtureDisplay   = "https://sample.hath.network/h/image/display.jpg"
	exhentaiFixtureOriginal  = "https://sample.hath.network/h/image/original.png"
	exhentaiFixtureImageHTML = `<div id="i3"><a onclick="return load_image('NEXT')"><img id="img" src="` + exhentaiFixtureDisplay + `"></a></div>
<div id="i6"><a href="/g/42/abcdef1234/">Back to Gallery</a><a href="/fullimg.php?gid=42&amp;page=3&amp;key=sample">Download original 1600 x 2400</a></div>`
)

func exhentaiFixtureResponse(req *http.Request, status int, contentType, body string) *http.Response {
	return &http.Response{Request: req, StatusCode: status, Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(strings.NewReader(body))}
}

func exhentaiFixtureClient(fn func(*http.Request) (*http.Response, error)) *Client {
	return &Client{HTTP: &http.Client{Transport: roundTripFunc(fn)}}
}

func TestExhentaiSearchGalleryPaginationAndHostScope(t *testing.T) {
	var requests []string
	c := exhentaiFixtureClient(func(r *http.Request) (*http.Response, error) {
		requests = append(requests, r.URL.String())
		if r.URL.Host != "e-hentai.org" || r.URL.Path != "/" || r.URL.Query().Get("f_search") != "bird & flower" {
			t.Fatalf("unexpected request: %s", r.URL)
		}
		var body string
		switch r.URL.Query().Get("next") {
		case "":
			body = `<table class="itg gltc"><tr><td><a href="/g/10/0123456789/"><img src="https://ehgt.org/t/cover.jpg"></a></td>
<td><a href="/g/10/0123456789/"><div class="glink">Birds &amp; Flowers</div></a><div>16 pages</div></td></tr></table>
<a href="https://exhentai.org/g/99/0123456789/">Private gallery</a>
<script>var nexturl="/?f_search=bird+%26+flower&amp;next=10";</script>`
		case "10":
			body = `<a href="/g/10/0123456789/">duplicate</a><a href="https://g.e-hentai.org/g/20/abcdef0123/">Second gallery</a><script>var nexturl="";</script>`
		default:
			t.Fatalf("unexpected cursor: %s", r.URL)
		}
		return exhentaiFixtureResponse(r, 200, "text/html", body), nil
	})
	var got []Item
	err := ExhentaiItems(context.Background(), c, Input{Site: "exhentai", Keyword: "bird & flower", Mode: "browse"}, func(item Item) error {
		got = append(got, item)
		return nil
	})
	if err != nil || len(requests) != 2 || len(got) != 2 {
		t.Fatalf("items=%+v requests=%v err=%v", got, requests, err)
	}
	if first := got[0]; first.ID != "10" || first.Kind != "gallery" || first.Title != "Birds & Flowers" || first.MediaCount != 16 || first.PreviewURL != "https://ehgt.org/t/cover.jpg" || len(first.Media) != 0 {
		t.Fatalf("first result: %+v", first)
	}
	if got[1].URL != "https://e-hentai.org/g/20/abcdef0123/" || got[1].Meta["gallery_token"] != "abcdef0123" {
		t.Fatalf("second result: %+v", got[1])
	}
}

func TestExhentaiGalleryBrowseAndSelectedDownloads(t *testing.T) {
	const prefix = `<h1 id="gn">Gallery &amp; <b>Flowers</b></h1><div id="gdn"><a href="/uploader/Example">Example</a></div>
<table><tr><td>Length:</td><td class="gdt2">4 pages</td></tr><tr><td>Posted:</td><td class="gdt2">2026-04-12 16:30</td></tr></table><a href="/tag/artist:sample+artist">sample artist</a>`
	var requests []string
	c := exhentaiFixtureClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "exhentai.org" {
			t.Fatalf("unexpected host: %s", r.URL)
		}
		requests = append(requests, r.URL.Path+"?"+r.URL.RawQuery)
		var body string
		switch r.URL.Path {
		case "/g/42/abcdef1234/":
			switch r.URL.Query().Get("p") {
			case "":
				body = prefix + `<div id="gdt"><a href="/s/0123456789/42-2"><div style="width:100px;height:146px;background:transparent url(//s.exhentai.org/t/sprite.jpg) -108px 0 no-repeat"></div></a>
<a href="/s/0123456789/42-1"><img data-src="https://s.exhentai.org/t/page1.jpg" src="data:image/gif;base64,R0lG"></a></div>`
			case "1":
				body = prefix + `<div id="gdt"><a href="/s/0123456789/42-3"><img src="https://s.exhentai.org/t/page3.jpg"></a><a href="/s/0123456789/42-4"><img src="https://s.exhentai.org/t/page4.jpg"></a></div>`
			default:
				t.Fatalf("unexpected index page: %s", r.URL)
			}
		case "/s/0123456789/42-3":
			if r.Referer() != exhentaiFixtureGallery {
				t.Fatalf("image page referer = %s", r.Referer())
			}
			body = exhentaiFixtureImageHTML
		default:
			t.Fatalf("unexpected request: %s", r.URL)
		}
		return exhentaiFixtureResponse(r, 200, "text/html", body), nil
	})
	var got []Item
	yield := func(item Item) error { got = append(got, item); return nil }
	in := Input{URL: exhentaiFixtureGallery + "?p=7#section", Mode: "browse", Limit: 2}
	if err := ExhentaiItems(context.Background(), c, in, yield); err != nil || len(got) != 2 || !slices.Equal(requests, []string{"/g/42/abcdef1234/?"}) {
		t.Fatalf("items=%+v requests=%v err=%v", got, requests, err)
	}
	if got[0].ID != "42:1" || got[0].Title != "Gallery & Flowers · P1" || got[0].AuthorID != "Example" || got[0].Date != "2026-04-12T16:30:00Z" || len(got[0].Media) != 0 || len(got[0].Tags) != 1 || got[0].Tags[0] != "artist:sample artist" {
		t.Fatalf("first page: %+v", got[0])
	}
	if got[1].Meta["page"] != 2 || got[1].Meta["gallery_total"] != 4 || !reflect.DeepEqual(got[1].Meta["thumbnail_sprite"], map[string]int{"width": 100, "height": 146, "x": -108, "y": 0}) {
		t.Fatalf("second page: %+v", got[1])
	}
	got, requests = nil, nil
	in.Mode, in.EHImageMode, in.Pages = "download", "resample", []int{3}
	if err := ExhentaiItems(context.Background(), c, in, yield); err != nil || len(got) != 1 || !slices.Equal(requests, []string{"/g/42/abcdef1234/?", "/g/42/abcdef1234/?p=1", "/s/0123456789/42-3?"}) {
		t.Fatalf("items=%+v requests=%v err=%v", got, requests, err)
	}
	if m := got[0].Media[0]; m.URL != exhentaiFixtureDisplay || m.Page != 3 || m.Quality != "display" || m.Headers.Get("Referer") != exhentaiFixturePage {
		t.Fatalf("media: %+v", m)
	}
}

func TestExhentaiOriginalAndGPPolicy(t *testing.T) {
	network := errors.New("fixture transport failure")
	cases := []struct {
		name, policy, responseType, body, wantQuality string
		status                                        int
		wantErr                                       error
	}{
		{name: "original redirect", status: 302, wantQuality: "original"},
		{name: "GP stop", status: 200, responseType: "text/html", body: `<p>Downloading this file requires <b>GP</b>.</p>`, wantErr: exhentaiErrGP},
		{name: "GP fallback", policy: "resized", status: 200, responseType: "text/html", body: `<p>Downloading this file requires GP.</p>`, wantQuality: "display"},
		{name: "transport failure", policy: "resized", wantErr: network},
		{name: "HTTP failure", policy: "resized", status: 503, responseType: "text/html", body: `<p>Downloading this file requires GP.</p>`},
		{name: "image limit", policy: "resized", status: 509, wantErr: exhentaiErrImageLimit},
		{name: "login", policy: "resized", status: 200, responseType: "text/html", body: `<p>Please log in first.</p>`, wantErr: exhentaiErrLogin},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var requests []string
			c := exhentaiFixtureClient(func(r *http.Request) (*http.Response, error) {
				requests = append(requests, r.URL.Path)
				switch r.URL.Path {
				case "/s/0123456789/42-3":
					return exhentaiFixtureResponse(r, 200, "text/html", exhentaiFixtureImageHTML), nil
				case "/fullimg.php":
					if r.Referer() != exhentaiFixturePage || r.URL.Query().Get("page") != "3" || r.URL.Query().Get("key") != "sample" || r.Header.Get("Range") == "" {
						t.Fatalf("original request: %s %v", r.URL, r.Header)
					}
					if tc.status == 0 {
						return nil, network
					}
					resp := exhentaiFixtureResponse(r, tc.status, tc.responseType, tc.body)
					if tc.status == 302 {
						resp.Header.Set("Location", exhentaiFixtureOriginal)
					}
					return resp, nil
				case "/h/image/original.png":
					if r.Header.Get("Range") != "bytes=0-511" || r.Referer() != "" {
						t.Fatalf("redirected original probe headers: %v", r.Header)
					}
					return exhentaiFixtureResponse(r, 206, "image/png", "\x89PNG"), nil
				default:
					t.Fatalf("unexpected request: %s", r.URL)
					return nil, nil
				}
			})
			c.HTTP.CheckRedirect = func(req *http.Request, via []*http.Request) error {
				if req.URL.Host != via[len(via)-1].URL.Host {
					req.Header = make(http.Header)
				}
				return nil
			}
			var got []Item
			err := ExhentaiItems(context.Background(), c, Input{URL: exhentaiFixturePage, Mode: "download", EHGPPolicy: tc.policy}, func(item Item) error {
				got = append(got, item)
				return nil
			})
			wantRequests := 2
			if tc.status == 302 {
				wantRequests++
			}
			if len(requests) != wantRequests {
				t.Fatalf("requests=%v; want %d", requests, wantRequests)
			}
			if tc.wantQuality != "" {
				if err != nil || len(got) != 1 || got[0].Meta["gallery_url"] != exhentaiFixtureGallery || len(got[0].Media) != 1 {
					t.Fatalf("items=%+v err=%v", got, err)
				}
				m := got[0].Media[0]
				if m.Page != 3 || m.Quality != tc.wantQuality || (m.Quality == "original" && (m.URL != exhentaiFixtureOriginal || m.Extension != "png")) || (m.Quality == "display" && (m.URL != exhentaiFixtureDisplay || m.Extension != "jpg")) {
					t.Fatalf("media: %+v", m)
				}
			} else if tc.wantErr != nil {
				if len(got) != 0 || !errors.Is(err, tc.wantErr) {
					t.Fatalf("items=%+v err=%v; want %v", got, err, tc.wantErr)
				}
			} else {
				var status *StatusError
				if len(got) != 0 || !errors.As(err, &status) || status.Status != tc.status {
					t.Fatalf("items=%+v err=%v; want HTTP %d", got, err, tc.status)
				}
			}
		})
	}
}

func TestExhentaiDisplayOriginalQuality(t *testing.T) {
	for _, tc := range []struct{ path, quality string }{
		{"/h/image/key=abc;page=3;xres=org/file.jpg", "original"},
		{"/h/image/key=abc;xres=org;page=3/file.jpg", "original"},
		{"/h/image/file.jpg;xres=org", "original"},
		{"/h/image/key=abc;xres=orgwide/file.jpg", "display"},
		{"/h/image/key=abc;xres=1280/file.jpg?next=;xres=org", "display"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			const root = "https://sample.hath.network"
			data := fixtureDownloadBytes(t, "jpg")
			c := exhentaiFixtureClient(func(r *http.Request) (*http.Response, error) {
				switch r.URL.String() {
				case exhentaiFixturePage:
					body := strings.Replace(exhentaiFixtureImageHTML, exhentaiFixtureDisplay, root+tc.path, 1)
					return exhentaiFixtureResponse(r, 200, "text/html", body), nil
				case root + tc.path:
					return fixtureDownloadResponse(r, 200, data), nil
				default:
					t.Fatalf("unexpected original probe: %s", r.URL)
					return nil, nil
				}
			})
			in := Input{Site: "exhentai", URL: exhentaiFixturePage, EHImageMode: "resample"}
			var saved string
			n, err := Download(t.Context(), c, in, t.TempDir(), func(f string) error { saved = f; return nil })
			if err != nil || n != 1 {
				t.Fatalf("download: %d, %v", n, err)
			}
			var meta downloadProvenance
			if err := json.Unmarshal(fixtureReadDownload(t, saved+".json"), &meta); err != nil || meta.Quality != tc.quality || meta.SourceURL != exhentaiFixtureGallery {
				t.Fatalf("wrong provenance: %+v, %v", meta, err)
			}
		})
	}
}

func TestExhentaiStructuralFailuresAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		name, url, body string
		status          int
		want            error
	}{
		{"blank private", exhentaiFixtureGallery, "", 200, exhentaiErrLogin},
		{"restricted gallery", exhentaiFixtureGallery, `<h1>Gallery Not Available</h1>`, 404, exhentaiErrLogin},
		{"capacity", exhentaiFixtureGallery, `<p>We are currently experiencing a heavy load.</p>`, 200, exhentaiErrCapacity},
		{"509 image", exhentaiFixturePage, `<div id="i3"><img id="img" src="https://ehgt.org/g/509.gif?test=1"></div>`, 200, exhentaiErrImageLimit},
		{"no search hits", "https://e-hentai.org/?f_search=nonexistent", `<p>No hits found</p>`, 200, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := exhentaiFixtureClient(func(r *http.Request) (*http.Response, error) {
				return exhentaiFixtureResponse(r, tc.status, "text/html", tc.body), nil
			})
			err := ExhentaiItems(context.Background(), c, Input{URL: tc.url, Mode: "download"}, func(i Item) error { t.Fatalf("unexpected item: %+v", i); return nil })
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v; want %v", err, tc.want)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := exhentaiFixtureClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/" {
			t.Fatalf("unexpected request after cancellation: %s", r.URL)
		}
		return exhentaiFixtureResponse(r, 200, "text/html", `<a href="/g/1/0123456789/">one</a><a href="/g/2/0123456789/">two</a>`), nil
	})
	calls := 0
	err := ExhentaiItems(ctx, c, Input{Mode: "browse", Keyword: "fixture"}, func(i Item) error { calls++; cancel(); return nil })
	if calls != 1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("yield calls=%d err=%v", calls, err)
	}
}

func TestExhentaiRequiresFullImageAndDoesNotProbeKnownNonImageMedia(t *testing.T) {
	for _, tc := range []struct {
		name, src, wantExt string
	}{
		{"non-image attachment", "https://sample.hath.network/h/image/movie.mp4", "mp4"},
		{"thumbnail only", "https://s.exhentai.org/t/cover.jpg", ""},
		{"missing media", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := exhentaiFixtureClient(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != exhentaiFixturePage {
					t.Fatalf("unexpected request: %s", r.URL)
				}
				return exhentaiFixtureResponse(r, 200, "text/html", strings.Replace(exhentaiFixtureImageHTML, exhentaiFixtureDisplay, tc.src, 1)), nil
			})
			var got []Item
			err := ExhentaiItems(context.Background(), c, Input{URL: exhentaiFixturePage, Mode: "download"}, func(i Item) error { got = append(got, i); return nil })
			if tc.wantExt == "" {
				if err == nil || len(got) != 0 {
					t.Fatalf("items=%+v err=%v", got, err)
				}
			} else if err != nil || len(got) != 1 || len(got[0].Media) != 1 || got[0].Media[0].Extension != tc.wantExt {
				t.Fatalf("items=%+v err=%v", got, err)
			}
		})
	}
}
