package captions

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSyncProtectsExternalEditOutsideSamples(t *testing.T) {
	paths := []string{"a.png", "b.png", "c.png", "d.png", "e.png", "f.png", "g.png"}
	f, _, root, source := trackFixture(t, paths...)
	var ids []string
	for _, path := range paths {
		ids = append(ids, assetIDByPath(t, f, source, path))
		must(t, os.WriteFile(filepath.Join(root, path[:1]+".txt"), []byte("original"), 0600))
	}
	_, err := f.ops(ids, []Op{{Op: "add", Tags: []string{"dataset"}}}, false)
	must(t, err)
	const syncPath = dsBase + "/captions/sync-to-gallery"
	preview := func() Row {
		p, _ := galleryRequest(t, f, "POST", syncPath, Row{"dry_run": true, "asset_ids": ids, "sample_limit": 6}, 200)
		return p
	}
	apply := func(p Row, status int, approve ...string) Row {
		r, _ := galleryRequest(t, f, "POST", syncPath, Row{"dry_run": false, "asset_ids": ids, "preview_token": p["preview_token"], "approved_review_ids": approve}, status)
		return r
	}
	first := preview()
	if len(first["samples"].([]any)) != 6 || first["review"] != nil {
		t.Fatal(first)
	}
	last := ids[6]
	path := filepath.Join(root, "g.txt")
	must(t, os.WriteFile(path, []byte("original, hand_edited"), 0600))
	apply(first, 409)
	if readTestFile(t, filepath.Join(root, "a.txt")) != "original" {
		t.Fatal("stale preview allowed a partial write")
	}
	// Further private edits must not rebase on the new disk version.
	_, err = f.ops([]string{last}, []Op{{Op: "add", Tags: []string{"private"}}}, false)
	must(t, err)
	p := preview()
	items := p["review"].(Row)["items"].([]any)
	item := items[0].(Row)
	if len(items) != 1 || item["asset_id"] != last || item["reason"] != "disk_changed" || item["target_path"] != path || item["before"] != "original, hand_edited" || item["after"] != "original, dataset, private" {
		t.Fatal(p)
	}
	apply(p, 422, ids[0]) // An ordinary item cannot be approved as a conflict.
	result := apply(p, 200)
	stats := result["stats"].(Row)
	if Number(stats["written"]) != 6 || Number(stats["skipped"]) != 1 || readTestFile(t, path) != "original, hand_edited" {
		t.Fatal(result)
	}
	p = preview()
	must(t, os.WriteFile(path, []byte("another edit"), 0600))
	apply(p, 409, last)
	if readTestFile(t, path) != "another edit" {
		t.Fatal("approval survived a second external change")
	}
	apply(preview(), 200, last)
	if readTestFile(t, path) != "original, dataset, private" {
		t.Fatal("approved item not written")
	}
	_, err = f.ops(ids, []Op{{Op: "add", Tags: []string{"next"}}}, false)
	must(t, err)
	if next := preview(); next["review"] != nil || Number(next["stats"].(Row)["changed"]) != 7 {
		t.Fatalf("successful writes did not advance their baselines: %v", next)
	}
}

func TestSyncReviewPagesAndSelectiveApproval(t *testing.T) {
	f, _, root, source := trackFixture(t, "a.png", "b.png", "c.png", "d.png", "e.png", "f.png", "g.png")
	var ids []string
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		id := assetIDByPath(t, f, source, name+".png")
		ids = append(ids, id)
		f.exec(`INSERT INTO dataset_captions(dataset_id,asset_id,caption_text,row_version,updated_at) VALUES('d',?,'private',1,1)`, id)
	}
	const syncPath = dsBase + "/captions/sync-to-gallery"
	body := Row{"asset_ids": ids, "dry_run": true, "sample_limit": 0}
	p, _ := galleryRequest(t, f, "POST", syncPath, body, 200)
	review := p["review"].(Row)
	if Number(review["total"]) != 7 || Number(review["pages"]) != 2 || len(review["items"].([]any)) != 6 || len(p["samples"].([]any)) != 0 {
		t.Fatal(p)
	}
	body["review_page"] = 1
	body["preview_token"] = p["preview_token"]
	page, _ := galleryRequest(t, f, "POST", syncPath, body, 200)
	item := page["review"].(Row)["items"].([]any)[0].(Row)
	if item["asset_id"] != ids[6] || item["reason"] != "unknown_base" || item["before"] != nil || page["preview_token"] != p["preview_token"] {
		t.Fatal(page)
	}
	r, _ := galleryRequest(t, f, "POST", syncPath, Row{"asset_ids": ids, "dry_run": false, "preview_token": p["preview_token"], "approved_review_ids": []string{ids[1], ids[6]}}, 200)
	if Number(r["stats"].(Row)["written"]) != 2 || Number(r["stats"].(Row)["skipped"]) != 5 || readTestFile(t, filepath.Join(root, "g.txt")) != "private" {
		t.Fatal(r)
	}
	if _, err := os.Stat(filepath.Join(root, "a.txt")); !os.IsNotExist(err) {
		t.Fatal("unapproved legacy caption was written")
	}
	galleryRequest(t, f, "POST", syncPath, body, 409)
}
