package captions

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ldos/backend/internal/datasets"
)

const dsBase = "/api/v1/datasets/d"

func trackFixture(t *testing.T, paths ...string) (*fixture, *datasets.Service, string, string) {
	t.Helper()
	f := newFixture(t)
	cat := installGallery(t, f)
	root, source := importCaptionSource(t, cat, paths...)
	ctx := context.Background()
	ds, err := datasets.New(ctx, datasets.Dependencies{Store: f.db})
	must(t, err)
	t.Cleanup(func() { _ = ds.Stop() })
	_, _, err = ds.AttachSource(ctx, "d", source)
	must(t, err)
	must(t, ds.WaitHashing(ctx))
	f.s.deps.StageInput = func(ctx context.Context, id, stage string) ([]Row, error) { return ds.StageInput(ctx, id, stage) }
	return f, ds, root, source
}

func trackItem(t *testing.T, f *fixture, base, id, track string) Row {
	t.Helper()
	data, _ := galleryRequest(t, f, "GET", base+"/captions?track="+track, nil, 200)
	for _, raw := range data["items"].([]any) {
		row := raw.(Row)
		if row["asset_id"] == id {
			return row
		}
	}
	t.Fatalf("asset %s missing: %v", id, data)
	return nil
}
func editTrack(t *testing.T, f *fixture, base, id, track, text string, version any, status int) Row {
	t.Helper()
	response, _ := galleryRequest(t, f, "PUT", base+"/captions/"+id+"?track="+track, Row{"text": text, "expected_version": version}, status)
	return response
}
func undoTrack(t *testing.T, f *fixture, result Row) {
	t.Helper()
	response, _ := galleryRequest(t, f, "POST", "/api/v1/caption-batches/"+Text(result["batch_id"])+"/undo", nil, 200)
	if response["undone"] != true {
		t.Fatal(response)
	}
}
func readTestFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	must(t, err)
	return string(b)
}
func TestIndependentTrackCASHistorySyncAndUndo(t *testing.T) {
	f, _, root, src := trackFixture(t, "a.png")
	id := assetIDByPath(t, f, src, "a.png")
	gallery := "/api/v1/gallery/sources/" + src
	tagsPath, prosePath := filepath.Join(root, "a.txt"), filepath.Join(root, "a.caption")
	must(t, os.WriteFile(tagsPath, []byte("blue_eyes"), 0600))
	must(t, os.WriteFile(prosePath, []byte("Original."), 0600))
	const prose = "This image shows an orange, with_a_leaf.\n第二段，保留标点。\n"
	for _, base := range []string{dsBase, gallery} {
		tagsBefore := trackItem(t, f, base, id, "tags")
		before := trackItem(t, f, base, id, "prose")
		p := editTrack(t, f, base, id, "prose", prose, before["version"], 200)
		tagEdit := editTrack(t, f, base, id, "tags", "two, tags", tagsBefore["version"], 200)
		if c := p["caption"].(Row); c["text"] != prose || len(c["tags"].([]any)) != 0 {
			t.Fatal(c)
		}
		editTrack(t, f, base, id, "tags", "stale", tagsBefore["version"], 409)
		editTrack(t, f, base, id, "prose", "stale", before["version"], 409)
		for _, track := range []string{"tags", "prose"} {
			history, _ := galleryRequest(t, f, "GET", base+"/caption-batches?track="+track, nil, 200)
			rows := history["items"].([]any)
			if len(rows) != 1 || rows[0].(Row)["track"] != track {
				t.Fatal(history)
			}
		}
		if base == dsBase && (readTestFile(t, prosePath) != "Original." || readTestFile(t, tagsPath) != "blue_eyes") {
			t.Fatal("private edit reached disk")
		}
		undoTrack(t, f, p)
		if got := trackItem(t, f, base, id, "tags"); got["text"] != "two, tags" {
			t.Fatal(got)
		}
		original := trackItem(t, f, base, id, "prose")
		if original["text"] != "Original." {
			t.Fatal(original)
		}
		p2 := editTrack(t, f, base, id, "prose", prose, original["version"], 200)
		editTrack(t, f, base, id, "prose", "stale", p["caption"].(Row)["version"], 409)
		undoTrack(t, f, p2)
		undoTrack(t, f, tagEdit)
	}
	initial := trackItem(t, f, dsBase, id, "prose")
	editTrack(t, f, dsBase, id, "prose", prose, initial["version"], 200)
	for _, op := range []Row{{"action": "cleanup"}, {"action": "replace", "find": "orange", "replacement": "apple"}} {
		op["asset_ids"] = []string{id}
		op["expected_versions"] = Row{id: trackItem(t, f, dsBase, id, "prose")["version"]}
		for _, dry := range []bool{true, false} {
			op["dry_run"] = dry
			result, _ := galleryRequest(t, f, "POST", dsBase+"/captions/prose-ops", op, 200)
			if len(result["samples"].([]any)) != 1 {
				t.Fatal(result)
			}
		}
	}
	const want = "an apple, with_a_leaf.\n第二段，保留标点。\n"
	const syncPath = dsBase + "/captions/sync-to-gallery?track=prose"
	preview, _ := galleryRequest(t, f, "POST", syncPath, Row{"dry_run": true}, 200)
	if readTestFile(t, prosePath) != "Original." {
		t.Fatal("preview wrote to disk")
	}
	apply := Row{"dry_run": false, "preview_token": preview["preview_token"]}
	must(t, os.WriteFile(prosePath, []byte("Edited elsewhere."), 0600))
	galleryRequest(t, f, "POST", syncPath, apply, 409)
	if readTestFile(t, prosePath) != "Edited elsewhere." {
		t.Fatal("stale preview overwrote an external edit")
	}
	preview, _ = galleryRequest(t, f, "POST", syncPath, Row{"dry_run": true}, 200)
	apply["preview_token"] = preview["preview_token"]
	review := preview["review"].(Row)["items"].([]any)[0].(Row)
	if review["asset_id"] != id || review["before"] != "Edited elsewhere." || review["after"] != want || review["target_path"] != prosePath {
		t.Fatal(review)
	}
	skipped, _ := galleryRequest(t, f, "POST", syncPath, apply, 200)
	if Number(skipped["stats"].(Row)["skipped"]) != 1 || readTestFile(t, prosePath) != "Edited elsewhere." {
		t.Fatalf("retry without approval changed the original: %v", skipped)
	}
	apply["approved_review_ids"] = []string{id}
	galleryRequest(t, f, "POST", syncPath, apply, 200)
	if got := readTestFile(t, prosePath); got != want || readTestFile(t, tagsPath) != "blue_eyes" {
		t.Fatalf("sync: %q", got)
	}
	galleryRequest(t, f, "GET", dsBase+"/captions?track=unknown", nil, 422)
	galleryRequest(t, f, "POST", dsBase+"/captions/ops?track=prose", Row{}, 422)
}

func TestProseImportSafetyAndMatching(t *testing.T) {
	f, _, _, source := trackFixture(t, "1/a.png", "2/a.png", "unique.png", "3/b.png")
	a := assetIDByPath(t, f, source, "1/a.png")
	b := assetIDByPath(t, f, source, "3/b.png")
	dir := t.TempDir()
	write := func(name, value string) {
		path := filepath.Join(dir, name)
		must(t, os.MkdirAll(filepath.Dir(path), 0700))
		must(t, os.WriteFile(path, []byte(value), 0600))
	}
	write("1/a.caption", "Exact, match.\n")
	write("a.caption", "ambiguous target")
	write("x/unique.caption", "ambiguous source")
	write("y/unique.caption", "ambiguous source")
	write("b.caption", "fallback")
	write("extra.caption", "unmatched")
	opts := Row{"path": dir, "format": "caption", "dry_run": true}
	const url = dsBase + "/captions/import-prose"
	preview, _ := galleryRequest(t, f, "POST", url, opts, 200)
	if Number(preview["ambiguous_count"]) != 3 || Number(preview["unmatched_count"]) != 1 || len(preview["samples"].([]any)) != 2 {
		t.Fatal(preview)
	}
	opts["dry_run"] = false
	opts["preview_token"] = preview["preview_token"]
	write("b.caption", "changed")
	galleryRequest(t, f, "POST", url, opts, 409)
	if trackItem(t, f, dsBase, a, "prose")["overlay"] == true {
		t.Fatal("preview wrote data")
	}
	write("b.caption", "fallback")
	res, _ := galleryRequest(t, f, "POST", url, opts, 200)
	if trackItem(t, f, dsBase, a, "prose")["text"] != "Exact, match.\n" || trackItem(t, f, dsBase, b, "prose")["text"] != "fallback" {
		t.Fatal(res)
	}
	undoTrack(t, f, res)
	if trackItem(t, f, dsBase, a, "prose")["overlay"] == true {
		t.Fatal("undo retained overlay")
	}
	opts["dry_run"] = true
	for _, bad := range []string{"\xff", "a\x00b", strings.Repeat("a", maxProseBytes+1)} {
		write("bad.caption", bad)
		galleryRequest(t, f, "POST", url, opts, 422)
	}
	must(t, os.Symlink(filepath.Join(dir, "b.caption"), filepath.Join(dir, "link.caption")))
	must(t, os.Remove(filepath.Join(dir, "bad.caption")))
	galleryRequest(t, f, "POST", url, opts, 422)
	opts["path"] = filepath.Join(dir, "data.jsonl")
	opts["format"] = "jsonl"
	for _, bad := range []string{"{", "\xff", encode(Row{"image": "/a.png", "caption": "outside"}), encode(Row{"image": "a.png", "caption": strings.Repeat("a", maxProseBytes+1)})} {
		write("data.jsonl", bad)
		galleryRequest(t, f, "POST", url, opts, 422)
	}
	write("data.jsonl", encode(Row{"image": "a.png", "caption": "ambiguous"})+"\n"+encode(Row{"image": "other/b.png", "caption": "one"})+"\n"+encode(Row{"image": "also/b.png", "caption": "two"}))
	check, _ := galleryRequest(t, f, "POST", url, opts, 200)
	if Number(check["ambiguous_count"]) != 3 || len(check["samples"].([]any)) != 0 {
		t.Fatal(check)
	}
}

func TestLabelFlowRoundTripAndTrainerRead(t *testing.T) {
	f, ds, root, source := trackFixture(t, "nested/art.png")
	ctx := context.Background()
	id := assetIDByPath(t, f, source, "nested/art.png")
	initial := trackItem(t, f, dsBase, id, "tags")
	editTrack(t, f, dsBase, id, "tags", "blue_eyes, flower", initial["version"], 200)
	target := t.TempDir()
	export := func(name string, captions bool) string {
		job, err := ds.CreateExport(ctx, "d", Row{"layout": "flat", "target_path": target, "folder_name": name, "pin_trigger": false, "include_captions": captions, "include_metadata_jsonl": captions})
		must(t, err)
		job, err = ds.WaitExport(ctx, Text(job["export_id"]))
		must(t, err)
		if job["status"] != "succeeded" {
			t.Fatal(job)
		}
		dir := Text(job["output_path"])
		if md5.Sum([]byte(readTestFile(t, filepath.Join(dir, "art.png")))) != md5.Sum([]byte(readTestFile(t, filepath.Join(root, "nested/art.png")))) {
			t.Fatal("flat export changed image bytes")
		}
		return dir
	}
	flat := export("input", false)
	if _, err := os.Lstat(filepath.Join(flat, "art.txt")); !os.IsNotExist(err) {
		t.Fatal("image-only export should have no label")
	}
	const text = "A flower, blue and white.\nThe light falls softly."
	must(t, os.WriteFile(filepath.Join(flat, "art.txt"), []byte(text), 0600))
	apply := func(path, format string, layout bool) Row {
		o := Row{"path": path, "format": format, "dry_run": true, "include_layout": layout}
		const url = dsBase + "/captions/import-prose"
		p, _ := galleryRequest(t, f, "POST", url, o, 200)
		o["dry_run"] = false
		o["preview_token"] = p["preview_token"]
		r, _ := galleryRequest(t, f, "POST", url, o, 200)
		if tags := trackItem(t, f, dsBase, id, "tags"); tags["text"] != "blue_eyes, flower" {
			t.Fatal(tags)
		}
		return r
	}
	imported := apply(flat, "txt", false)
	if got := trackItem(t, f, dsBase, id, "prose"); got["text"] != text {
		t.Fatal(got)
	}
	folder := export("training", true)
	if got := readTestFile(t, filepath.Join(folder, "art.caption")); got != text {
		t.Fatal(got)
	}
	if got := readTestFile(t, filepath.Join(folder, "art.txt")); got != "blue_eyes, flower" {
		t.Fatal(got)
	}
	var metadata Row
	must(t, json.Unmarshal([]byte(readTestFile(t, filepath.Join(folder, "metadata.jsonl"))), &metadata))
	if metadata["caption"] != text || metadata["image"] != "art.png" {
		t.Fatal(metadata)
	}
	t.Run("KohakuMossTrainer", func(t *testing.T) {
		python := os.Getenv("LDOS_TRAINER_PYTHON")
		if python == "" {
			t.Skip("set LDOS_TRAINER_PYTHON and PYTHONPATH for the external trainer reader test")
		}
		out, err := exec.Command(python, "-c", `
import os, sys
from kohakumoss_data.sources.folder import FolderSource
from kohakumoss_data.sources.jsonl import JsonlSource
root, expected = sys.argv[1:]
for source in (FolderSource(root), JsonlSource(os.path.join(root, "metadata.jsonl"))):
    row, = source.scan()
    assert (row.locator, row.w, row.h) == ("art.png", 2, 2), row
    assert source.open(row.locator).startswith(b"\x89PNG"), row
    assert row.tags == ["blue_eyes", "flower"], row
    assert row.caption_nl == expected, row
    print(type(source).__name__, row.locator, row.w, row.h, row.tags, repr(row.caption_nl))
`, folder, text).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		t.Log(string(out))
	})
	undoTrack(t, f, imported)
	if got := trackItem(t, f, dsBase, id, "prose"); got["overlay"] == true || got["text"] != "" {
		t.Fatal(got)
	}
	manifest := filepath.Join(target, "session.jsonl")
	write := func(format, caption string) {
		must(t, os.WriteFile(manifest, []byte(encode(Row{"image": "../input/art.png", "output_format": format, "caption": caption, "facts": Row{}})+"\n"), 0600))
	}
	write("nl", text)
	imported = apply(manifest, "jsonl", false)
	if got := trackItem(t, f, dsBase, id, "prose"); got["text"] != text {
		t.Fatal(got)
	}
	const layout = `{"objects":[{"caption":"red, blue"}]}`
	write("layout", layout)
	skipped := apply(manifest, "jsonl", false)
	if skipped["batch_id"] != nil || Number(skipped["layout_skipped"]) != 1 {
		t.Fatal(skipped)
	}
	layoutBatch := apply(manifest, "jsonl", true)
	if got := trackItem(t, f, dsBase, id, "prose"); got["text"] != layout {
		t.Fatal(got)
	}
	undoTrack(t, f, layoutBatch)
	if got := trackItem(t, f, dsBase, id, "prose"); got["text"] != text {
		t.Fatal(got)
	}
	undoTrack(t, f, imported)
	if got := trackItem(t, f, dsBase, id, "prose"); got["overlay"] == true || got["text"] != "" {
		t.Fatal(got)
	}
	write("tags", "one, two")
	if r := apply(manifest, "jsonl", false); r["batch_id"] != nil || Number(r["tags_skipped"]) != 1 {
		t.Fatal(r)
	}
}
