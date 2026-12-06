package gallerycatalog

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestNativeProvenanceProjectionPreservesCaption(t *testing.T) {
	s := testService(t)
	root := t.TempDir()
	const rel = "pixiv/work-101/page-000003/page-000003.png"
	const caption = "An edited caption, not source tags"
	picture(t, root, rel)
	put(t, root, rel+".json", []byte(`{"site":"pixiv","work_id":"101","page":3,"source_url":"https://www.pixiv.net/artworks/101","title":"Original title","author":"Original artist","quality":"original","date":"2024-11-17","tags":["source tag"]}`))
	put(t, root, CaptionRelativePath(rel), []byte(caption))
	source := importScan(t, s, root)
	asset := imageAt(t, s, source, rel)
	mux := http.NewServeMux()
	s.Register(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/gallery/assets/"+str(asset, "asset_id"), nil))
	var detail struct {
		Asset struct {
			Provenance *NativeProvenance `json:"provenance"`
		} `json:"asset"`
	}
	if w.Code != 200 {
		t.Fatalf("detail returned %d: %s", w.Code, w.Body.String())
	}
	must(t, json.Unmarshal(w.Body.Bytes(), &detail))
	p := detail.Asset.Provenance
	if p == nil || p.Site != "pixiv" || p.WorkID != "101" || p.Page != 3 || p.Quality != "original" || p.Date != "2024-11-17" || p.SourceURL != "https://www.pixiv.net/artworks/101" {
		t.Fatalf("wrong provenance: %+v", p)
	}
	contents, err := os.ReadFile(filepath.Join(root, CaptionRelativePath(rel)))
	must(t, err)
	if string(contents) != caption {
		t.Fatalf("caption was changed: %q", contents)
	}
}

func TestRenameLeavesUnownedJSONInPlace(t *testing.T) {
	s := testService(t)
	root := t.TempDir()
	const data = `{"site":"pixiv","work_id":"101","page":3}`
	const ordinary = "ordinary/image.png"
	const native = "pixiv/work-101/page-000003/image.png"
	picture(t, root, ordinary)
	picture(t, root, native)
	put(t, root, ordinary+".json", []byte(data))
	outside := t.TempDir()
	put(t, outside, "provenance.json", []byte(data))
	must(t, os.Symlink(filepath.Join(outside, "provenance.json"), filepath.Join(root, native+".json")))
	sid := importScan(t, s, root)
	for _, rel := range []string{ordinary, native} {
		_, err := s.Rename(s.ctx, assetIDAt(t, s, sid, rel), "renamed")
		must(t, err)
		if _, err := os.Lstat(filepath.Join(root, rel+".json")); err != nil {
			t.Fatalf("unowned sidecar %s was moved: %v", rel, err)
		}
		if _, err := os.Lstat(filepath.Join(root, filepath.Dir(rel), "renamed.png.json")); !os.IsNotExist(err) {
			t.Fatalf("unexpected destination sidecar for %s: %v", rel, err)
		}
	}
}

func TestReadNativeProvenanceExtendedAndLegacySidecars(t *testing.T) {
	root := t.TempDir()
	const danRel = "danbooru/work-423/page-000001/page-000001.png"
	const legacyRel = "pixiv/work-99/page-000001/page-000001.png"
	picture(t, root, danRel)
	picture(t, root, legacyRel)
	put(t, root, danRel+".json", []byte(`{
		"site":"danbooru","work_id":"423","page":1,
		"source_url":"https://danbooru.donmai.us/posts/423",
		"upstream_source_url":"https://www.pixiv.net/artworks/50000000",
		"title":"series_x","author":"artist a","quality":"original",
		"date":"2024-11-17T15:28:01.635Z",
		"tags":["1girl","artist_a","char_a","series_x","highres"],
		"artists":["artist_a"],"characters":["char_a"],"copyrights":["series_x"],"meta_tags":["highres"],
		"rating":"g","score":15
	}`))
	put(t, root, legacyRel+".json", []byte(`{"site":"pixiv","work_id":"99","page":1,"source_url":"https://www.pixiv.net/artworks/99","title":"Old","author":"Legacy","quality":"original","date":"2021-05-01","tags":["legacy"]}`))

	safe, err := OpenSafeRoot(root)
	must(t, err)
	defer safe.Close()

	st, err := safe.Stat(danRel)
	must(t, err)
	p := safe.ReadNativeProvenance(danRel, st.Size, st.Modified)
	if p == nil || p.Rating != "g" || p.Score == nil || *p.Score != 15 ||
		p.UpstreamSourceURL != "https://www.pixiv.net/artworks/50000000" ||
		!slices.Equal(p.Artists, []string{"artist_a"}) ||
		!slices.Equal(p.Characters, []string{"char_a"}) ||
		!slices.Equal(p.Copyrights, []string{"series_x"}) ||
		!slices.Equal(p.MetaTags, []string{"highres"}) {
		t.Fatalf("unexpected extended provenance: %+v", p)
	}

	legacySt, err := safe.Stat(legacyRel)
	must(t, err)
	lp := safe.ReadNativeProvenance(legacyRel, legacySt.Size, legacySt.Modified)
	if lp == nil || lp.Site != "pixiv" || lp.WorkID != "99" || lp.Score != nil || len(lp.Artists) != 0 || lp.UpstreamSourceURL != "" {
		t.Fatalf("unexpected legacy provenance: %+v", lp)
	}

	const unsafeRel = "danbooru/work-424/page-000001/page-000001.png"
	picture(t, root, unsafeRel)
	put(t, root, unsafeRel+".json", []byte(`{"site":"danbooru","work_id":"424","page":1,"upstream_source_url":"https://www.pixiv.net/artworks/50000000?api_key=leaked"}`))
	unsafeSt, err := safe.Stat(unsafeRel)
	must(t, err)
	up := safe.ReadNativeProvenance(unsafeRel, unsafeSt.Size, unsafeSt.Modified)
	if up == nil || up.UpstreamSourceURL != "" {
		t.Fatalf("expected secret upstream URL redacted, got %+v", up)
	}
}

func TestCalibratePublishedAt(t *testing.T) {
	t.Run("non-danbooru sites use exact site_date", func(t *testing.T) {
		for _, tc := range []struct {
			site, date string
			wantYear   int
		}{
			{"pixiv", "2025-04-07T03:02:01+09:00", 2025},
			{"twitter", "2025-03-18T09:00:00Z", 2025},
			{"exhentai", "2023-08-12T14:30:00Z", 2023},
			{"pawchive", "2026-01-01T00:00:00", 2026},
			{"pixiv", "2024-11-17", 2024},
		} {
			unix, source, conf := CalibratePublishedAt(&NativeProvenance{
				NativeImageKey: NativeImageKey{Site: tc.site, WorkID: "1", Page: 1},
				Date:           tc.date,
			})
			if unix <= 0 || source != "site_date" || conf != "exact" || time.Unix(unix, 0).UTC().Year() != tc.wantYear {
				t.Fatalf("%s (%s): got (%d, %q, %q)", tc.site, tc.date, unix, source, conf)
			}
		}
	})

	t.Run("danbooru recent upload keeps site_date as reupload", func(t *testing.T) {
		unix, source, conf := CalibratePublishedAt(&NativeProvenance{
			NativeImageKey:    NativeImageKey{Site: "danbooru", WorkID: "423", Page: 1},
			Date:              "2024-11-17T15:28:01.635Z",
			UpstreamSourceURL: "https://www.pixiv.net/artworks/125688501",
		})
		want := time.Date(2024, time.November, 17, 15, 28, 1, 0, time.UTC).Unix()
		if unix != want || source != "site_date" || conf != "reupload" {
			t.Fatalf("got (%d, %q, %q), want (%d, site_date, reupload)", unix, source, conf, want)
		}
	})

	t.Run("danbooru lagged reupload calibrated from pixiv artwork and pximg URLs", func(t *testing.T) {
		for _, upstream := range []string{
			"https://www.pixiv.net/artworks/50000000",
			"https://www.pixiv.net/en/artworks/50000000",
			"https://pixiv.net/i/50000000",
			"https://www.pixiv.net/member_illust.php?mode=medium&illust_id=50000000",
			"https://i.pximg.net/img-original/img/2015/04/24/12/34/56/50000000_p0.png",
			"https://i.pximg.net/img-master/img/2015/04/24/12/34/56/50000000_p0_master1200.jpg",
			"https://i1.pixiv.net/img-original/img/2015/04/24/12/34/56/50000000_p0.jpg",
		} {
			unix, source, conf := CalibratePublishedAt(&NativeProvenance{
				NativeImageKey:    NativeImageKey{Site: "danbooru", WorkID: "9999999", Page: 1},
				Date:              "2024-11-17T15:28:01Z",
				UpstreamSourceURL: upstream,
			})
			want := time.Date(2015, time.April, 24, 0, 0, 0, 0, time.UTC).Unix()
			if unix != want || source != "pixiv_id_estimated" || conf != "estimated" {
				t.Fatalf("upstream %s: got (%d, %q, %q), want (%d, pixiv_id_estimated, estimated)", upstream, unix, source, conf, want)
			}
		}
	})

	t.Run("danbooru missing date still calibrates from pixiv upstream URL", func(t *testing.T) {
		unix, source, conf := CalibratePublishedAt(&NativeProvenance{
			NativeImageKey:    NativeImageKey{Site: "danbooru", WorkID: "99", Page: 1},
			UpstreamSourceURL: "https://www.pixiv.net/artworks/100000000",
		})
		want := time.Date(2022, time.July, 26, 0, 0, 0, 0, time.UTC).Unix()
		if unix != want || source != "pixiv_id_estimated" || conf != "estimated" {
			t.Fatalf("got (%d, %q, %q), want (%d, pixiv_id_estimated, estimated)", unix, source, conf, want)
		}
	})

	t.Run("non-pixiv or invalid inputs degrade cleanly", func(t *testing.T) {
		if u, s, c := CalibratePublishedAt(nil); u != 0 || s != "" || c != "" {
			t.Fatalf("nil: got (%d, %q, %q)", u, s, c)
		}
		if u, s, c := CalibratePublishedAt(&NativeProvenance{
			NativeImageKey:    NativeImageKey{Site: "danbooru", WorkID: "1", Page: 1},
			Date:              "not-a-date",
			UpstreamSourceURL: "https://x.com/artist/status/1234567890",
		}); u != 0 || s != "" || c != "" {
			t.Fatalf("invalid date + non-pixiv: got (%d, %q, %q)", u, s, c)
		}
		if id, ok := extractPixivIllustID("https://i.pximg.net/user-profile/img/2020/01/01/00/00/00/50000000.jpg"); ok || id != 0 {
			t.Fatalf("user-profile URL should not match illust ID: %d %v", id, ok)
		}
		if id, ok := extractPixivIllustID("https://www.pixiv.net/users/50000000"); ok || id != 0 {
			t.Fatalf("users URL should not match illust ID: %d %v", id, ok)
		}
	})

	t.Run("pixiv anchor table is strictly monotonic across 2008..2026+", func(t *testing.T) {
		for i := 1; i < len(pixivIDAnchors); i++ {
			if pixivIDAnchors[i].id <= pixivIDAnchors[i-1].id || pixivIDAnchors[i].unix <= pixivIDAnchors[i-1].unix {
				t.Fatalf("anchor %d not strictly monotonic: %+v vs %+v", i, pixivIDAnchors[i-1], pixivIDAnchors[i])
			}
		}
		prev := int64(0)
		for id := int64(1); id <= 165_000_000; id += 1_333_337 {
			ts, ok := estimatePixivPublishedAt(id)
			if !ok || ts < prev {
				t.Fatalf("non-monotonic estimate at id=%d: %d < %d", id, ts, prev)
			}
			prev = ts
		}
	})
}
