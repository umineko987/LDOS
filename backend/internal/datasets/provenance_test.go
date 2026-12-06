package datasets

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDatasetProvenanceEndpoint(t *testing.T) {
	f := newFixture(t, map[string]string{
		"1.png": "img1",
		"2.png": "img2",
		"3.png": "img3",
	})
	rows, err := f.db.QueryRows(f.ctx, "SELECT id, name FROM gallery_assets ORDER BY name")
	if err != nil || len(rows) != 3 {
		t.Fatalf("expected 3 assets, got %v (%v)", rows, err)
	}
	idByName := map[string]string{}
	for _, r := range rows {
		idByName[str(r["name"])] = str(r["id"])
	}
	a1, a2, a3 := idByName["1.png"], idByName["2.png"], idByName["3.png"]

	pub1 := int64(1650000000)
	pub2 := int64(1700000000)
	err = f.db.WriteTransaction(f.ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec(`INSERT INTO gallery_asset_provenance(asset_id,source_id,site,work_id,page,source_url,upstream_source_url,author,title,quality,rating,published_raw,published_at,published_source,published_confidence,artists_json,characters_json,copyrights_json,tags_json,meta_tags_json,sidecar_version,updated_at)
			VALUES(?,?,'danbooru','10',0,'','','alice','T1','original','g','2022-04-15',?,'exact','high','["alice"]','[]','[]','[]','[]','1',1),
			      (?,?,'pixiv','20',0,'','','bob','T2','original','g','2023-11-14',?,'pixiv_id_estimated','medium','["bob"]','[]','[]','[]','[]','1',1)`,
			a1, f.source, pub1, a2, f.source, pub2)
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	// Exclude a3 so only a1 and a2 are active export-stage members.
	if _, err := f.s.Decide(f.ctx, f.dataset, "clean", []string{a3}, "exclude", "manual"); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	f.s.Register(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/datasets/"+f.dataset+"/provenance", nil))
	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	items, _ := payload["items"].([]any)
	summary, _ := payload["summary"].(map[string]any)
	if len(items) != 2 {
		t.Fatalf("expected 2 provenance items, got %+v", payload)
	}
	if int(summary["total_members"].(float64)) != 2 || int(summary["with_provenance"].(float64)) != 2 {
		t.Fatalf("unexpected summary counts: %+v", summary)
	}
	if int64(summary["earliest_published_at"].(float64)) != pub1 || int64(summary["latest_published_at"].(float64)) != pub2 {
		t.Fatalf("unexpected date range: %+v", summary)
	}
	sites, _ := summary["sites"].(map[string]any)
	authors, _ := summary["authors"].(map[string]any)
	if int(sites["danbooru"].(float64)) != 1 || int(sites["pixiv"].(float64)) != 1 || int(authors["alice"].(float64)) != 1 || int(authors["bob"].(float64)) != 1 {
		t.Fatalf("unexpected site/author breakdowns: %+v", summary)
	}
}
