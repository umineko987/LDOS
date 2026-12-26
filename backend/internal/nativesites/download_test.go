package nativesites

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const downloadFixturePost = "https://pawchive.pw/fanbox/user/12/post/34"

func fixtureDownloadBytes(t *testing.T, ext string) []byte {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var err error
	switch ext {
	case "webp":
		b, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
		if err != nil {
			t.Fatal(err)
		}
		return b
	case "png":
		err = png.Encode(&buf, img)
	default:
		err = jpeg.Encode(&buf, img, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func fixtureDownloadResponse(r *http.Request, status int, data []byte) *http.Response {
	return &http.Response{Request: r, StatusCode: status, Header: http.Header{"Content-Type": {"image/jpeg"}}, Body: io.NopCloser(bytes.NewReader(data)), ContentLength: int64(len(data))}
}

func fixtureDownloadClient(f func(*http.Request) (*http.Response, error)) *Client {
	return &Client{HTTP: &http.Client{Transport: roundTripFunc(f)}}
}

func fixtureReadDownload(t *testing.T, file string) []byte {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func assertDownloadFiles(t *testing.T, root string, expected ...string) {
	t.Helper()
	var paths []string
	if err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && (!d.IsDir() || strings.HasPrefix(d.Name(), ".ldos-copy-native-")) {
			paths = append(paths, p)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(paths, expected) {
		t.Fatalf("files = %q, want %q", paths, expected)
	}
}

func TestDownloadPartialRetryAndSafeProvenance(t *testing.T) {
	const album = `{"id":"34","user":"12","service":"fanbox","title":"Fixture","username":"Artist","published":"2026-01-01","tags":["ink"],
		"file":{"path":"/first.png"},"attachments":[{"path":"/movie.mp4"},{"temp_url":"https://t1.pawchive.pw/f/signed-path-token/last.png?token=signed-query-token"}]}`
	root := t.TempDir()
	png := fixtureDownloadBytes(t, "png")
	requests := map[string]int{}
	c := fixtureDownloadClient(func(r *http.Request) (*http.Response, error) {
		requests[r.URL.Path]++
		switch r.URL.Path {
		case "/api/v1/fanbox/user/12/post/34":
			return fixtureDownloadResponse(r, 200, []byte(album)), nil
		case "/data/first.png":
			return fixtureDownloadResponse(r, 200, png), nil
		case "/f/signed-path-token/last.png":
			if r.URL.Query().Get("token") != "signed-query-token" || r.Referer() != downloadFixturePost {
				t.Fatal("download lost the required signed URL or headers")
			}
			if requests[r.URL.Path] == 1 {
				return fixtureDownloadResponse(r, 503, []byte("private error body")), nil
			}
			return fixtureDownloadResponse(r, 200, png), nil
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
			return nil, nil
		}
	})
	var files []string
	onFile := func(f string) error {
		if got := fixtureReadDownload(t, f); !bytes.Equal(got, png) {
			t.Fatal("download bytes were changed")
		}
		if !filepath.IsAbs(f) {
			t.Fatal("callback path is not absolute")
		}
		raw := fixtureReadDownload(t, f+".json")
		if strings.Contains(string(raw), "signed-") || strings.Contains(string(raw), "private") {
			t.Fatalf("provenance disclosed a credential: %s", raw)
		}
		var meta downloadProvenance
		if err := json.Unmarshal(raw, &meta); err != nil || meta.Site != "pawchive" || meta.WorkID != "fanbox:12:34" || meta.SourceURL != downloadFixturePost || meta.Author != "Artist" || meta.Title != "Fixture" || meta.Quality != "original" || meta.Date != "2026-01-01" || !slices.Equal(meta.Tags, []string{"ink"}) || (meta.Page != 1 && meta.Page != 3) {
			t.Fatalf("bad provenance: %s (%v)", raw, err)
		}
		files = append(files, f)
		return nil
	}
	in := Input{Site: "pawchive", URL: downloadFixturePost}
	count, err := Download(context.Background(), c, in, root, onFile)
	var status *StatusError
	if count != 1 || len(files) != 1 || !errors.As(err, &status) || status.Status != 503 || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "signed-") {
		t.Fatalf("partial = %d, %v, %q", count, err, files)
	}
	first := files[0]
	assertDownloadFiles(t, root, first, first+".json")
	files = nil
	count, err = Download(context.Background(), c, in, root, onFile)
	if count != 2 || err != nil || len(files) != 2 || files[0] != first || filepath.Base(files[1]) != "page-000003.png" || requests["/data/first.png"] != 1 {
		t.Fatalf("retry = %d, %v, %q, requests %v", count, err, files, requests)
	}
	assertDownloadFiles(t, root, first, first+".json", files[1], files[1]+".json")
	selectedRoot := t.TempDir()
	if err := Options(&in, []string{"--range", "3"}); err != nil {
		t.Fatal(err)
	}
	files = nil
	count, err = Download(context.Background(), c, in, selectedRoot, onFile)
	if count != 1 || err != nil || len(files) != 1 || filepath.Base(files[0]) != "page-000003.png" || requests["/data/first.png"] != 1 {
		t.Fatalf("selected source ordinal = %d, %v, %q, requests %v", count, err, files, requests)
	}
}

func TestDownloadPublishesDanbooruDisplaySample(t *testing.T) {
	const sample = "https://cdn.donmai.us/sample/00/01/sample-photo.jpg"
	const post = `{"id":34,"file_ext":"png","large_file_url":"` + sample + `"}`
	photo := fixtureDownloadBytes(t, "jpg")
	c := fixtureDownloadClient(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case "https://danbooru.donmai.us/posts/34.json":
			return fixtureDownloadResponse(r, 200, []byte(post)), nil
		case sample:
			return fixtureDownloadResponse(r, 200, photo), nil
		default:
			t.Fatalf("unexpected Danbooru request: %s", r.URL)
			return nil, nil
		}
	})
	root := t.TempDir()
	in := Input{Site: "danbooru", URL: "https://danbooru.donmai.us/posts/34"}
	n, err := Download(context.Background(), c, in, root, func(f string) error {
		if filepath.Ext(f) != ".jpg" || !bytes.Equal(fixtureReadDownload(t, f), photo) {
			t.Fatalf("expected the JPEG sample, got %s", f)
		}
		var p downloadProvenance
		if err := json.Unmarshal(fixtureReadDownload(t, f+".json"), &p); err != nil || p.Quality != "display" || p.SourceURL != in.URL || p.WorkID != "34" {
			t.Fatalf("display provenance = %+v (%v)", p, err)
		}
		return nil
	})
	if n != 1 || err != nil {
		t.Fatalf("download display sample = %d, %v", n, err)
	}
}

func TestDownloadSelectsEHPageAndKeepsGalleryPermalink(t *testing.T) {
	photo := fixtureDownloadBytes(t, "jpeg")
	c := fixtureDownloadClient(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case exhentaiFixturePage:
			return exhentaiFixtureResponse(r, 200, "text/html", exhentaiFixtureImageHTML), nil
		case exhentaiFixtureDisplay:
			if r.Referer() != exhentaiFixturePage {
				t.Fatalf("wrong EH referer %q", r.Referer())
			}
			return fixtureDownloadResponse(r, 200, photo), nil
		default:
			t.Fatalf("unexpected EH request %s", r.URL)
			return nil, nil
		}
	})
	root := t.TempDir()
	in := Input{Site: "exhentai", URL: exhentaiFixturePage, EHImageMode: "resample"}
	if err := Options(&in, []string{"--range", "1"}); err != nil {
		t.Fatal(err)
	}
	count, err := Download(context.Background(), c, in, root, func(f string) error {
		meta := fixtureReadDownload(t, f+".json")
		var p downloadProvenance
		if err := json.Unmarshal(meta, &p); err != nil || filepath.Base(f) != "page-000003.jpg" || p.WorkID != "42" || p.Page != 3 || p.SourceURL != exhentaiFixtureGallery || p.Quality != "display" || bytes.Contains(meta, []byte("0123456789")) {
			t.Fatalf("EH page publication %s %s", f, meta)
		}
		return nil
	})
	if err != nil || count != 1 {
		t.Fatalf("EH range = %d, %v", count, err)
	}
}

func TestDownloadEHProvenanceAcceptsOnlyMatchingGallery(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{exhentaiFixtureGallery + "?key=fixture-token#fragment", exhentaiFixtureGallery},
		{"https://e-hentai.org/g/42/abcdef1234/", ""},
		{"https://exhentai.org/g/43/abcdef1234/", ""},
		{"https://sample.hath.network/h/image/signed.png", ""},
		{"", ""},
	} {
		item := Item{URL: exhentaiFixturePage, Meta: map[string]any{"gallery_url": tc.raw}}
		if got := downloadSourceURL("exhentai", "42", item); got != tc.want {
			t.Errorf("from %q got %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestDownloadChecksActualBytesAndOriginalURL(t *testing.T) {
	png := fixtureDownloadBytes(t, "png")
	jpeg := fixtureDownloadBytes(t, "jpeg")
	webp := fixtureDownloadBytes(t, "webp")
	network := errors.New("fixture connection reset")
	for _, tc := range []struct {
		name         string
		data         []byte
		redirect     string
		status       int
		err, wantErr error
		wantExt      string
	}{
		{name: "html listed as jpeg", data: []byte("<html>not an image</html>"), wantErr: ErrInvalidMediaResponse},
		{name: "html fragment with BOM", data: []byte("\xef\xbb\xbf  <div>unavailable</div>"), wantErr: ErrInvalidMediaResponse},
		{name: "empty response", wantErr: ErrInvalidMediaResponse},
		{name: "video listed as jpeg", data: []byte("\x00\x00\x00\x14ftypmp42\x00\x00\x00\x00mp42"), wantErr: ErrNoCollectibleImages},
		{name: "redirected thumbnail", data: jpeg, redirect: "https://pbs.twimg.com/media/photo?format=jpeg&name=small", wantErr: ErrNoCollectibleImages},
		{name: "auth", status: 403},
		{name: "network", err: network, wantErr: network},
		{name: "jpeg", data: jpeg, wantExt: ".jpeg"},
		{name: "actual png", data: png, wantExt: ".png"},
		{name: "actual webp", data: webp, wantExt: ".webp"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			c := fixtureDownloadClient(func(r *http.Request) (*http.Response, error) {
				if q := r.URL.Query(); q.Get("name") != "orig" || q.Get("format") != "jpeg" || q.Has("token") {
					t.Fatalf("unexpected original request: %s", r.URL)
				}
				if tc.err != nil {
					return nil, tc.err
				}
				status := tc.status
				if status == 0 {
					status = 200
				}
				resp := fixtureDownloadResponse(r, status, tc.data)
				if tc.redirect != "" {
					resp.Request, _ = http.NewRequest("GET", tc.redirect, nil)
				}
				return resp, nil
			})
			in := Input{Site: "twitter", URL: "https://pbs.twimg.com/media/photo.jpeg?name=small&token=private-fixture"}
			var file string
			n, err := Download(context.Background(), c, in, root, func(f string) error {
				file = f
				return nil
			})
			if tc.status != 0 {
				var s *StatusError
				if !errors.As(err, &s) || s.Status != tc.status {
					t.Fatalf("status error = %v", err)
				}
			} else if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if tc.wantExt == "" {
				if n != 0 || file != "" {
					t.Fatalf("unexpected publication: %d %s", n, file)
				}
				assertDownloadFiles(t, root)
			} else {
				if n != 1 || filepath.Ext(file) != tc.wantExt {
					t.Fatalf("publication = %d %s", n, file)
				}
				assertDownloadFiles(t, root, file, file+".json")
				if bytes.Contains(fixtureReadDownload(t, file+".json"), []byte("private-fixture")) {
					t.Fatal("source URL query token was persisted")
				}
			}
		})
	}
}

func TestDownloadPawchivePartialResponseRetriesOnlyFailedPage(t *testing.T) {
	const post = `{"id":"34","user":"12","service":"fanbox","file":{"path":"/first.jpg"},
		"attachments":[{"path":"/skip.jpg","preview_only":true},{"path":"/last.jpg","server":"https://file2.pawchive.pw"}]}`
	for _, tc := range []struct {
		name, body, contentType string
		status                  int
		length                  int64
		want                    error
	}{
		{"empty stream", "", "image/jpeg", 200, -1, ErrInvalidMediaResponse},
		{"no content", "", "", 204, 0, ErrInvalidMediaResponse},
		{"html header", "private error page", "Text/HTML; charset=UTF-8", 200, -1, ErrInvalidMediaResponse},
		{"html body", "<!doctype html><title>private</title>", "image/jpeg", 200, -1, ErrInvalidMediaResponse},
		{"truncated", "partial", "image/jpeg", 200, 120, io.ErrUnexpectedEOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			data := fixtureDownloadBytes(t, "jpg")
			var first, last int
			c := fixtureDownloadClient(func(r *http.Request) (*http.Response, error) {
				switch r.URL.String() {
				case "https://pawchive.pw/api/v1/fanbox/user/12/post/34":
					return fixtureDownloadResponse(r, 200, []byte(post)), nil
				case "https://file.pawchive.pw/data/first.jpg":
					first++
				case "https://file2.pawchive.pw/data/last.jpg":
					last++
					if last == 1 {
						resp := fixtureDownloadResponse(r, tc.status, []byte(tc.body))
						resp.Header.Set("Content-Type", tc.contentType)
						resp.ContentLength = tc.length
						return resp, nil
					}
				default:
					t.Fatalf("unexpected media request %s", r.URL)
				}
				return fixtureDownloadResponse(r, 200, data), nil
			})
			in := Input{Site: "pawchive", URL: downloadFixturePost}
			var files []string
			report := func(file string) error { files = append(files, file); return nil }
			n, err := Download(t.Context(), c, in, root, report)
			if !errors.Is(err, tc.want) || n != 1 || len(files) != 1 || strings.Contains(err.Error(), "private") {
				t.Fatalf("partial download: count=%d, files=%v, err=%v", n, files, err)
			}
			assertDownloadFiles(t, root, files[0], files[0]+".json")
			files = nil
			n, err = Download(t.Context(), c, in, root, report)
			if err != nil || n != 2 || first != 1 || last != 2 || len(files) != 2 || filepath.Base(files[1]) != "page-000003.jpg" {
				t.Fatalf("retry: count=%d, files=%v, requests=%d/%d, err=%v", n, files, first, last, err)
			}
			assertDownloadFiles(t, root, files[0], files[0]+".json", files[1], files[1]+".json")
		})
	}
}

func TestDownloadEHMediaPageErrorsTakePrecedence(t *testing.T) {
	for _, tc := range []struct {
		body string
		want error
	}{
		{"Please log in first", exhentaiErrLogin},
		{"Image viewing limit exceeded", exhentaiErrImageLimit},
		{"Downloading this file requires GP", exhentaiErrGP},
		{"Unexpected gateway page", ErrInvalidMediaResponse},
	} {
		t.Run(tc.body, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, exhentaiFixtureOriginal, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp := exhentaiFixtureResponse(req, 200, "text/html", "<p>"+tc.body+"</p>")
			defer resp.Body.Close()
			_, ext, err := sniffDownloadMedia(resp, "exhentai", req.URL, "original", "png")
			if ext != "" || !errors.Is(err, tc.want) {
				t.Fatalf("got %q, %v; want %v", ext, err, tc.want)
			}
		})
	}
}

func TestDownloadLoginRedirectIsNotAnEmptyAlbum(t *testing.T) {
	c := fixtureDownloadClient(func(r *http.Request) (*http.Response, error) {
		resp := fixtureDownloadResponse(r, 200, []byte("<html>login</html>"))
		resp.Request, _ = http.NewRequest("GET", "https://x.com/i/flow/login/", nil)
		return resp, nil
	})
	in := Input{Site: "twitter", URL: "https://pbs.twimg.com/media/photo.jpg"}
	root := t.TempDir()
	n, err := Download(t.Context(), c, in, root, nil)
	var status *StatusError
	if n != 0 || !errors.As(err, &status) || status.Status != http.StatusUnauthorized {
		t.Fatalf("login redirect: %d, %v", n, err)
	}
	assertDownloadFiles(t, root)
}

func TestDownloadRemovesUncommittedFiles(t *testing.T) {
	in := Input{Site: "twitter", URL: "https://pbs.twimg.com/media/photo.jpg"}
	for _, cancel := range []bool{false, true} {
		ctx, stop := context.WithCancel(context.Background())
		defer stop()
		root := t.TempDir()
		data := append(fixtureDownloadBytes(t, "jpeg"), bytes.Repeat([]byte{1}, 4096)...)
		want := io.ErrUnexpectedEOF
		if cancel {
			want = context.Canceled
		}
		c := fixtureDownloadClient(func(r *http.Request) (*http.Response, error) {
			resp := fixtureDownloadResponse(r, 200, data)
			resp.Body = io.NopCloser(io.MultiReader(bytes.NewReader(data), downloadFixtureReader(func([]byte) (int, error) {
				if cancel {
					stop()
				}
				return 0, want
			})))
			return resp, nil
		})
		n, err := Download(ctx, c, in, root, nil)
		if n != 0 || !errors.Is(err, want) {
			t.Fatalf("interrupted transfer = %d, %v; want %v", n, err, want)
		}
		assertDownloadFiles(t, root)
	}
}

type downloadFixtureReader func([]byte) (int, error)

func (f downloadFixtureReader) Read(p []byte) (int, error) { return f(p) }

func TestDownloadRefusesSymlinksAndDoesNotReplaceExistingFiles(t *testing.T) {
	in := Input{Site: "twitter", URL: "https://pbs.twimg.com/media/photo.jpg"}
	c := fixtureDownloadClient(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("unsafe/conflicting position made a request: %s", r.URL)
		return nil, nil
	})
	outside := t.TempDir()
	root := t.TempDir()
	link := filepath.Join(root, "twitter")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if n, err := Download(context.Background(), c, in, root, nil); n != 0 || err == nil {
		t.Fatalf("symlink position = %d, %v", n, err)
	}
	assertDownloadFiles(t, outside)
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(root, "twitter", "work-media%3Aphoto", "page-000001")
	if err := os.MkdirAll(page, 0700); err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(page, "page-000001.jpg")
	if err := os.WriteFile(media, []byte("user data"), 0600); err != nil {
		t.Fatal(err)
	}
	if n, err := Download(context.Background(), c, in, root, nil); n != 0 || !errors.Is(err, errDownloadConflict) {
		t.Fatalf("conflicting position = %d, %v", n, err)
	}
	if got := fixtureReadDownload(t, media); string(got) != "user data" {
		t.Fatalf("existing file was modified: %q", got)
	}
}

func TestDownloadDoesNotReplacePositionCreatedDuringTransfer(t *testing.T) {
	in := Input{Site: "twitter", URL: "https://pbs.twimg.com/media/photo.jpg"}
	root := t.TempDir()
	page := filepath.Join(root, "twitter", "work-media%3Aphoto", "page-000001")
	media := filepath.Join(page, "page-000001.jpg")
	photo := fixtureDownloadBytes(t, "jpg")
	c := fixtureDownloadClient(func(r *http.Request) (*http.Response, error) {
		if err := os.Mkdir(page, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(media, []byte("concurrent file"), 0600); err != nil {
			t.Fatal(err)
		}
		return fixtureDownloadResponse(r, 200, photo), nil
	})
	if n, err := Download(context.Background(), c, in, root, nil); n != 0 || !errors.Is(err, errDownloadConflict) {
		t.Fatalf("concurrent position = %d, %v", n, err)
	}
	assertDownloadFiles(t, root, media)
	if got := fixtureReadDownload(t, media); string(got) != "concurrent file" {
		t.Fatalf("concurrent file was modified: %q", got)
	}
}

func TestDownloadDanbooruExtendedProvenanceAndLegacyReuse(t *testing.T) {
	const original = "https://cdn.donmai.us/original/ab/cd/abcd.png"
	const post = `{
		"id": 9001,
		"created_at": "2024-11-17T15:28:01.635Z",
		"source": "https://www.pixiv.net/artworks/50000000",
		"tag_string": "artist_one char_alpha series_beta highres 1girl",
		"tag_string_artist": "artist_one artist_two",
		"tag_string_character": "char_alpha",
		"tag_string_copyright": "series_beta",
		"tag_string_meta": "highres commentary_request",
		"rating": "s",
		"score": 42,
		"file_ext": "png",
		"file_url": "` + original + `"
	}`
	pngBytes := fixtureDownloadBytes(t, "png")
	mediaFetches := 0
	c := fixtureDownloadClient(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case "https://danbooru.donmai.us/posts/9001.json":
			return fixtureDownloadResponse(r, 200, []byte(post)), nil
		case original:
			mediaFetches++
			return fixtureDownloadResponse(r, 200, pngBytes), nil
		default:
			t.Fatalf("unexpected request: %s", r.URL)
			return nil, nil
		}
	})
	root := t.TempDir()
	in := Input{Site: "danbooru", URL: "https://danbooru.donmai.us/posts/9001"}
	var saved string
	n, err := Download(context.Background(), c, in, root, func(f string) error {
		saved = f
		raw := fixtureReadDownload(t, f+".json")
		var p downloadProvenance
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatalf("unmarshal provenance: %v", err)
		}
		if p.Site != "danbooru" || p.WorkID != "9001" || p.Page != 1 || p.Rating != "s" || p.Score == nil || *p.Score != 42 ||
			p.UpstreamSourceURL != "https://www.pixiv.net/artworks/50000000" ||
			!slices.Equal(p.Artists, []string{"artist_one", "artist_two"}) ||
			!slices.Equal(p.Characters, []string{"char_alpha"}) ||
			!slices.Equal(p.Copyrights, []string{"series_beta"}) ||
			!slices.Equal(p.MetaTags, []string{"highres", "commentary_request"}) {
			t.Fatalf("unexpected extended provenance: %+v (raw=%s)", p, raw)
		}
		return nil
	})
	if n != 1 || err != nil || mediaFetches != 1 {
		t.Fatalf("first download = %d, %v, fetches=%d", n, err, mediaFetches)
	}

	// Replace the sidecar with a minimal legacy v1 sidecar (no extended fields)
	// and verify existingDownload still recognizes and reuses it without re-fetching.
	legacyJSON := `{"site":"danbooru","work_id":"9001","page":1,"source_url":"https://danbooru.donmai.us/posts/9001","quality":"original","author":"artist one","title":"series_beta","tags":["1girl"],"date":"2024-11-17T15:28:01.635Z"}`
	if err := os.WriteFile(saved+".json", []byte(legacyJSON), 0644); err != nil {
		t.Fatal(err)
	}
	var reused string
	n, err = Download(context.Background(), c, in, root, func(f string) error {
		reused = f
		return nil
	})
	if n != 1 || err != nil || reused != saved || mediaFetches != 1 {
		t.Fatalf("legacy reuse = %d, %v, reused=%s, fetches=%d", n, err, reused, mediaFetches)
	}
}

func TestDownloadDanbooruZeroScoreAndOmitEmptyFields(t *testing.T) {
	const original = "https://cdn.donmai.us/original/00/02/zero.png"
	pngBytes := fixtureDownloadBytes(t, "png")

	t.Run("explicit zero score preserved", func(t *testing.T) {
		const post = `{"id":9002,"rating":"g","score":0,"file_ext":"png","file_url":"` + original + `","source":"https://example.com/art?token=secret"}`
		c := fixtureDownloadClient(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() == "https://danbooru.donmai.us/posts/9002.json" {
				return fixtureDownloadResponse(r, 200, []byte(post)), nil
			}
			return fixtureDownloadResponse(r, 200, pngBytes), nil
		})
		n, err := Download(context.Background(), c, Input{Site: "danbooru", URL: "https://danbooru.donmai.us/posts/9002"}, t.TempDir(), func(f string) error {
			raw := fixtureReadDownload(t, f+".json")
			if bytes.Contains(raw, []byte("secret")) || bytes.Contains(raw, []byte("upstream_source_url")) {
				t.Fatalf("unsafe upstream source URL persisted: %s", raw)
			}
			var p downloadProvenance
			if err := json.Unmarshal(raw, &p); err != nil || p.Score == nil || *p.Score != 0 {
				t.Fatalf("expected explicit score 0, got %+v (%v)", p, err)
			}
			if bytes.Contains(raw, []byte(`"artists"`)) || bytes.Contains(raw, []byte(`"characters"`)) || bytes.Contains(raw, []byte(`"meta_tags"`)) {
				t.Fatalf("expected empty additive fields omitted: %s", raw)
			}
			return nil
		})
		if n != 1 || err != nil {
			t.Fatalf("download = %d, %v", n, err)
		}
	})

	t.Run("missing score omitted", func(t *testing.T) {
		const post = `{"id":9003,"file_ext":"png","file_url":"` + original + `"}`
		c := fixtureDownloadClient(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() == "https://danbooru.donmai.us/posts/9003.json" {
				return fixtureDownloadResponse(r, 200, []byte(post)), nil
			}
			return fixtureDownloadResponse(r, 200, pngBytes), nil
		})
		n, err := Download(context.Background(), c, Input{Site: "danbooru", URL: "https://danbooru.donmai.us/posts/9003"}, t.TempDir(), func(f string) error {
			raw := fixtureReadDownload(t, f+".json")
			if bytes.Contains(raw, []byte(`"score"`)) || bytes.Contains(raw, []byte(`"rating"`)) {
				t.Fatalf("expected missing score/rating omitted: %s", raw)
			}
			var p downloadProvenance
			if err := json.Unmarshal(raw, &p); err != nil || p.Score != nil {
				t.Fatalf("expected nil score, got %+v (%v)", p, err)
			}
			return nil
		})
		if n != 1 || err != nil {
			t.Fatalf("download = %d, %v", n, err)
		}
	})
}
