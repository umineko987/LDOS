package gallerycatalog

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestScanIndexesProvenanceUpdatesAndCleansStaleRows(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	root := t.TempDir()

	// 1. Danbooru asset with extended sidecar & lagged Pixiv upstream URL (triggers calibration).
	const danRel = "danbooru/work-9001/page-000001/page-000001.png"
	const danCaption = "curated training caption, do not overwrite"
	picture(t, root, danRel)
	put(t, root, CaptionRelativePath(danRel), []byte(danCaption))
	put(t, root, danRel+".json", []byte(`{
		"site":"danbooru","work_id":"9001","page":1,
		"source_url":"https://danbooru.donmai.us/posts/9001",
		"upstream_source_url":"https://www.pixiv.net/artworks/50000000",
		"title":"series_x","author":"artist alpha","quality":"original",
		"date":"2024-11-17T15:28:01Z",
		"tags":["1girl","artist_alpha","char_one","series_x","highres"],
		"artists":["artist_alpha"],"characters":["char_one"],"copyrights":["series_x"],"meta_tags":["highres"],
		"rating":"g","score":88
	}`))

	// 2. Pixiv asset with legacy sidecar (no extended fields).
	const pixivRel = "pixiv/work-202/page-000001/page-000001.png"
	picture(t, root, pixivRel)
	put(t, root, pixivRel+".json", []byte(`{
		"site":"pixiv","work_id":"202","page":1,
		"source_url":"https://www.pixiv.net/artworks/202",
		"title":"Morning Sky","author":"artist alpha","quality":"original",
		"date":"2025-04-07T03:02:01+09:00","tags":["landscape"]
	}`))

	// 3. Twitter asset with exact date and distinct author.
	const twRel = "twitter/work-303/page-000001/page-000001.png"
	picture(t, root, twRel)
	put(t, root, twRel+".json", []byte(`{
		"site":"twitter","work_id":"303","page":1,
		"source_url":"https://x.com/beta/status/303",
		"title":"Sketch","author":"artist beta","quality":"original",
		"date":"2023-06-15T12:00:00Z","tags":["fanart"]
	}`))

	// 4. Ordinary local image without provenance sidecar (plus an unowned JSON that must be ignored).
	const localRel = "ordinary/local.png"
	picture(t, root, localRel)
	put(t, root, localRel+".json", []byte(`{"site":"pixiv","work_id":"1","page":1}`))

	sid := importScan(t, s, root)
	danID := assetIDAt(t, s, sid, danRel)
	pixivID := assetIDAt(t, s, sid, pixivRel)
	twID := assetIDAt(t, s, sid, twRel)
	localID := assetIDAt(t, s, sid, localRel)

	// Verify editable .txt caption on disk and in gallery_assets was untouched.
	danAsset := imageAt(t, s, sid, danRel)
	if str(danAsset, "txt_state") != "normal" {
		t.Fatalf("unexpected txt_state: %v", danAsset["txt_state"])
	}
	diskCaption, err := os.ReadFile(filepath.Join(root, CaptionRelativePath(danRel)))
	must(t, err)
	if string(diskCaption) != danCaption {
		t.Fatalf("disk caption modified: %q", diskCaption)
	}

	allIDs := []string{danID, pixivID, twID, localID, danID, ""} // include duplicate & empty to test dedup
	byAsset, summary, err := s.AssetProvenanceSummary(ctx, allIDs)
	must(t, err)

	if len(byAsset) != 3 {
		t.Fatalf("indexed provenance count = %d, want 3: %+v", len(byAsset), byAsset)
	}
	if _, ok := byAsset[localID]; ok {
		t.Fatalf("unowned JSON for ordinary image should not be indexed: %+v", byAsset[localID])
	}

	danProv := byAsset[danID]
	wantCalibrated := time.Date(2015, time.April, 24, 0, 0, 0, 0, time.UTC).Unix()
	if danProv.Site != "danbooru" || danProv.Author != "artist alpha" || danProv.Rating != "g" ||
		danProv.Score == nil || *danProv.Score != 88 ||
		danProv.PublishedAt == nil || *danProv.PublishedAt != wantCalibrated ||
		danProv.PublishedSource != "pixiv_id_estimated" || danProv.PublishedConfidence != "estimated" ||
		!slices.Equal(danProv.Artists, []string{"artist_alpha"}) ||
		!slices.Equal(danProv.Characters, []string{"char_one"}) ||
		!slices.Equal(danProv.Copyrights, []string{"series_x"}) ||
		!slices.Equal(danProv.MetaTags, []string{"highres"}) ||
		danProv.SidecarVersion == "" {
		t.Fatalf("unexpected danbooru projection: %+v", danProv)
	}

	pixivProv := byAsset[pixivID]
	wantPixiv := time.Date(2025, time.April, 6, 18, 2, 1, 0, time.UTC).Unix()
	if pixivProv.Site != "pixiv" || pixivProv.Score != nil ||
		pixivProv.PublishedAt == nil || *pixivProv.PublishedAt != wantPixiv ||
		pixivProv.PublishedSource != "site_date" || pixivProv.PublishedConfidence != "exact" ||
		len(pixivProv.Artists) != 0 {
		t.Fatalf("unexpected pixiv projection: %+v", pixivProv)
	}

	// Verify aggregate summary stats.
	if summary.TotalAssets != 4 || summary.CoveredAssets != 3 || math.Abs(summary.CoverageRatio-0.75) > 1e-9 ||
		summary.DatedAssets != 3 || math.Abs(summary.DateCoverageRatio-0.75) > 1e-9 ||
		summary.CalibratedCount != 1 {
		t.Fatalf("unexpected summary counts: %+v", summary)
	}
	if summary.EarliestPublished == nil || *summary.EarliestPublished != wantCalibrated ||
		summary.LatestPublished == nil || *summary.LatestPublished != wantPixiv {
		t.Fatalf("unexpected summary date range: %+v", summary)
	}
	if summary.SiteCounts["danbooru"] != 1 || summary.SiteCounts["pixiv"] != 1 || summary.SiteCounts["twitter"] != 1 {
		t.Fatalf("unexpected site counts: %+v", summary.SiteCounts)
	}
	if len(summary.TopAuthors) != 2 || summary.TopAuthors[0].Author != "artist alpha" || summary.TopAuthors[0].Count != 2 ||
		math.Abs(summary.TopAuthors[0].Share-2.0/3.0) > 1e-9 || summary.TopAuthors[1].Author != "artist beta" {
		t.Fatalf("unexpected top authors: %+v", summary.TopAuthors)
	}

	// Modify Danbooru sidecar in place (without touching image file), delete Pixiv sidecar, remove Twitter image.
	oldVersion := danProv.SidecarVersion
	put(t, root, danRel+".json", []byte(`{
		"site":"danbooru","work_id":"9001","page":1,
		"source_url":"https://danbooru.donmai.us/posts/9001",
		"title":"series_x","author":"artist alpha","quality":"original",
		"date":"2024-11-17T15:28:01Z",
		"tags":["1girl","artist_alpha"],
		"artists":["artist_alpha"],"rating":"s","score":120
	}`))
	must(t, os.Remove(filepath.Join(root, filepath.FromSlash(pixivRel+".json"))))
	must(t, os.Remove(filepath.Join(root, filepath.FromSlash(twRel))))

	_, err = s.Scan(ctx, sid)
	must(t, err)

	byAsset2, summary2, err := s.AssetProvenanceSummary(ctx, []string{danID, pixivID, twID, localID})
	must(t, err)
	if len(byAsset2) != 1 {
		t.Fatalf("after sidecar removal & asset deletion, expected 1 provenance row, got %d: %+v", len(byAsset2), byAsset2)
	}
	updatedDan := byAsset2[danID]
	wantReupload := time.Date(2024, time.November, 17, 15, 28, 1, 0, time.UTC).Unix()
	if updatedDan.Rating != "s" || updatedDan.Score == nil || *updatedDan.Score != 120 ||
		updatedDan.PublishedSource != "site_date" || updatedDan.PublishedConfidence != "reupload" ||
		updatedDan.PublishedAt == nil || *updatedDan.PublishedAt != wantReupload ||
		updatedDan.SidecarVersion == oldVersion {
		t.Fatalf("expected updated Danbooru provenance on rescan: %+v", updatedDan)
	}
	if summary2.CoveredAssets != 1 || summary2.CalibratedCount != 0 {
		t.Fatalf("unexpected updated summary: %+v", summary2)
	}
}

func TestQueryAssetProvenanceLargeChunkedBatch(t *testing.T) {
	s := testService(t)
	ctx := context.Background()

	const total = 1125 // exceeds provenanceQueryChunkSize (500) across 3 chunks
	ids := make([]string, 0, total)
	must(t, s.db.WriteTransaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO gallery_sources(id,kind,display_name,root_path,canonical_root_key,created_at,updated_at) VALUES('src','imported','Src','/unused/src','/unused/src',1,1)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO gallery_directories(id,source_id,relative_path,name,sort_key,created_at,updated_at) VALUES('dir','src','','Src','',1,1)`); err != nil {
			return err
		}
		for i := range total {
			aid := fmt.Sprintf("asset-%04d", i)
			ids = append(ids, aid)
			if _, err := tx.ExecContext(ctx, `INSERT INTO gallery_assets(id,source_id,directory_id,relative_path,name,extension,sort_key,size_bytes,modified_ns,created_at,updated_at) VALUES(?,'src','dir',?,?,'png',?,10,1,1,1)`, aid, aid+".png", aid+".png", aid); err != nil {
				return err
			}
			if i%2 == 0 {
				ts := int64(1700000000 + i*100)
				if _, err := tx.ExecContext(ctx, `INSERT INTO gallery_asset_provenance(asset_id,source_id,site,work_id,page,author,published_at,published_source,published_confidence,updated_at) VALUES(?,'src','pixiv',?,1,'batch_author',?,'site_date','exact',1)`, aid, fmt.Sprintf("%d", i+1), ts); err != nil {
					return err
				}
			}
		}
		return nil
	}))

	byAsset, summary, err := QueryAssetProvenanceSummary(ctx, s.db, ids)
	must(t, err)
	wantCovered := (total + 1) / 2 // even indices 0,2,...,1124 => 563
	if len(byAsset) != wantCovered || summary.TotalAssets != total || summary.CoveredAssets != wantCovered {
		t.Fatalf("chunked query got %d covered (summary=%+v), want %d", len(byAsset), summary, wantCovered)
	}
	if summary.EarliestPublished == nil || *summary.EarliestPublished != 1700000000 ||
		summary.LatestPublished == nil || *summary.LatestPublished != 1700000000+1124*100 {
		t.Fatalf("unexpected chunked date range: %+v", summary)
	}

	// Empty input returns clean zero summary without error.
	emptyMap, emptySummary, err := QueryAssetProvenanceSummary(ctx, s.db, nil)
	must(t, err)
	if len(emptyMap) != 0 || emptySummary.TotalAssets != 0 || emptySummary.CoverageRatio != 0 || emptySummary.EarliestPublished != nil {
		t.Fatalf("unexpected empty summary: %+v %+v", emptyMap, emptySummary)
	}
}
