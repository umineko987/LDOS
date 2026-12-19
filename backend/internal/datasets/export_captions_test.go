package datasets

import (
	"crypto/md5"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ldos/backend/internal/config"
	"ldos/backend/internal/knowledge"
)

func (f *fixture) prose(asset, text string) {
	f.t.Helper()
	rel := strings.TrimSuffix(asset, filepath.Ext(asset)) + ".caption"
	path := filepath.Join(f.root, rel)
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		f.t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		f.t.Fatal(err)
	}
	f.exec("UPDATE gallery_assets SET prose_relative_path=?,prose_state='normal',prose_size_bytes=?,prose_modified_ns=?,prose_sha256=? WHERE id=?", rel, info.Size(), info.ModTime().UnixNano(), hashBytes([]byte(text)), asset)
}

func (f *fixture) overlay(asset, track, text string) {
	f.t.Helper()
	f.exec("INSERT INTO dataset_captions(dataset_id,asset_id,track,caption_text,row_version,updated_at) VALUES(?,?,?,?,1,10)", f.dataset, asset, track, text)
}

func (f *fixture) preview(options Record) Record {
	f.t.Helper()
	options["target_path"] = f.target
	p, err := f.s.PreviewExport(f.ctx, f.dataset, options)
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

func TestSeparateFilesFlatMetadataAndOverlay(t *testing.T) {
	const prose = "她说，‘Hello, world!’\r\nKeep_this.\nSecond paragraph <&>."
	f := newFixture(t, map[string]string{"a/same.png": "image1\x00", "b/same.JPG": "image2"})
	f.caption("a/same.png", "disk_tag")
	f.prose("a/same.png", "disk prose")
	f.overlay("a/same.png", "tags", "blue_hair, blue hair, excluded")
	f.overlay("a/same.png", "prose", prose)
	f.prose("b/same.JPG", "  \n")
	f.exec("INSERT INTO gallery_asset_provenance(asset_id,source_id,author,rating,updated_at) VALUES('a/same.png',?,'alice','g',1)", f.source)
	f.exec("UPDATE gallery_assets SET content_sha256='' WHERE id='a/same.png'")
	o := Record{"layout": "flat", "include_metadata_jsonl": true, "tag_blacklist": []string{"excluded"}, "underscore_to_space": true}
	plan := f.preview(o)
	items := records(plan["items"])
	if object(plan["options"])["caption_mode"] != "separate_files" || num(plan["caption_count"]) != 2 || num(plan["prose_count"]) != 1 || num(plan["prose_bytes"]) != int64(len(prose)) || items[0]["prose_output_relative_path"] != "same.caption" || items[0]["prose_preview"] != prose || items[1]["prose_output_relative_path"] != nil {
		t.Fatal(plan)
	}
	job := f.wait(f.createExport(o), "succeeded")
	out := str(job["output_path"])
	manifest := readFile(t, filepath.Join(out, "metadata.jsonl"))
	lines := strings.Split(strings.TrimSuffix(manifest, "\n"), "\n")
	if len(lines) != 2 || !strings.HasSuffix(manifest, "\n") || int64(len(manifest)) != num(plan["metadata_bytes"]) || num(job["total_bytes"]) != num(plan["total_bytes"]) || num(job["copied_bytes"]) != num(job["total_bytes"]) {
		t.Fatal(job, plan, manifest)
	}
	var total = int64(len(manifest))
	for i, source := range []string{"a/same.png", "b/same.JPG"} {
		var row map[string]string
		if err := json.Unmarshal([]byte(lines[i]), &row); err != nil {
			t.Fatal(err)
		}
		name := []string{"same.png", "same_2.JPG"}[i]
		stem := strings.TrimSuffix(name, filepath.Ext(name))
		image := readFile(t, filepath.Join(out, name))
		tags := readFile(t, filepath.Join(out, stem+".txt"))
		if md5.Sum([]byte(image)) != md5.Sum([]byte(readFile(t, filepath.Join(f.root, source)))) || len(row) != 6 || row["image"] != name || row["tags"] != tags || row["sha256"] != hashBytes([]byte(image)) {
			t.Fatal(row)
		}
		total += int64(len(image) + len(tags))
		if i == 0 {
			if tags != "char_tok, blue hair" || row["caption"] != prose || readFile(t, filepath.Join(out, "same.caption")) != prose || row["artist"] != "alice" || row["rating"] != "g" {
				t.Fatal(row)
			}
			total += int64(len(prose))
		} else {
			missing(t, filepath.Join(out, stem+".caption"))
			if row["caption"] != "" || tags != "char_tok" {
				t.Fatal(row)
			}
		}
	}
	if total != num(job["total_bytes"]) || readFile(t, filepath.Join(f.root, "a/same.caption")) != "disk prose" || readFile(t, filepath.Join(f.root, "a/same.txt")) != "disk_tag" {
		t.Fatal(total, job)
	}
}

func TestExportCaptionModes(t *testing.T) {
	const prose = "First, second!\r\nNext_line."
	const tags = "char_tok, blue_hair, solo, smile, painterly"
	f := newFixture(t, map[string]string{"a.png": "picture"})
	f.caption("a.png", "blue_hair, solo, smile, painterly")
	f.prose("a.png", prose)
	for _, tc := range []struct {
		name, mode string
		options    Record
		want       string
	}{
		{"tags", "tags_txt", Record{}, tags},
		{"plain", "nl_txt", Record{"underscore_to_space": true, "tag_blacklist": []string{"First"}}, prose},
		{"prefix", "nl_txt", Record{"nl_trigger_placement": "prefix"}, "char_tok " + prose},
		{"suffix", "nl_txt", Record{"nl_trigger_placement": "suffix"}, prose + " char_tok"},
		{"blocks", "hybrid_txt", Record{}, tags + "\n" + prose},
		{"period", "hybrid_txt", Record{"hybrid_separator": "period"}, tags + ". First, second! Next_line."},
		{"reverse", "hybrid_txt", Record{"hybrid_separator": "period", "hybrid_order": "nl_first"}, "First, second! Next_line. " + tags},
		{"anchors", "hybrid_txt", Record{"hybrid_tags": "anchors_only"}, "char_tok, blue_hair, painterly\n" + prose},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := tc.options
			o["caption_mode"], o["folder_name"] = tc.mode, tc.name
			p := f.preview(o)
			if records(p["items"])[0]["caption_preview"] != tc.want || num(p["prose_count"]) != 0 || num(p["txt_bytes"]) != int64(len(tc.want)) {
				t.Fatal(p)
			}
			job := f.wait(f.createExport(o), "succeeded")
			out := str(job["output_path"])
			if got := readFile(t, filepath.Join(out, "a.txt")); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			missing(t, filepath.Join(out, "a.caption"))
			missing(t, filepath.Join(out, "metadata.jsonl"))
		})
	}
}

func TestExportAnchorsUseKnowledgeScopeAndBlacklist(t *testing.T) {
	f := newFixture(t, map[string]string{"a.png": "image"})
	f.caption("a.png", "glasses, smile, blue_hair, blue_eyes, solo, dress, indoors, highres, line_style, unknown, twintails, watercolor")
	f.overlay("a.png", "prose", "A sentence.")
	f.exec(`UPDATE datasets SET kind='character',config_json='{"brief":{"targetEntities":[{"kind":"character","canonicalTag":"elf"}]}}' WHERE id=?`, f.dataset)
	dir := t.TempDir()
	service, err := knowledge.New(f.ctx, knowledge.Dependencies{Settings: config.Settings{RuntimeDir: dir, SettingsDir: dir}})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	f.s.deps.Knowledge = func() *knowledge.Service { return service }
	for _, ov := range []knowledge.PersonalOverride{
		{Scope: "global", Tag: "line_style", LoraSlot: knowledge.SlotStyleMedium},
		{Scope: "entity:elf", Tag: "glasses", LoraSlot: knowledge.SlotIdentityPermanent},
		{Scope: "entity:elf", Tag: "smile", LoraSlot: knowledge.SlotIdentityPermanent},
		{Scope: "dataset:" + f.dataset, Tag: "smile", LoraSlot: knowledge.SlotExpressionPose},
		{Scope: "dataset:" + f.dataset, Tag: "blue_eyes", LoraSlot: knowledge.SlotIdentityMutable},
	} {
		if _, err := service.UpsertOverride(f.ctx, ov); err != nil {
			t.Fatal(err)
		}
	}
	o := Record{"caption_mode": "hybrid_txt", "hybrid_tags": "anchors_only", "tag_blacklist": []string{"blue hair"}, "underscore_to_space": true, "include_metadata_jsonl": true}
	want := "char_tok, glasses, line style, twintails, watercolor\nA sentence."
	if p := f.preview(o); records(p["items"])[0]["caption_preview"] != want {
		t.Fatal(p)
	}
	job := f.wait(f.createExport(o), "succeeded")
	out := str(job["output_path"])
	if got := readFile(t, filepath.Join(out, "a.txt")); got != want {
		t.Fatal(got)
	}
	var row metadataRow
	if err = json.Unmarshal([]byte(readFile(t, filepath.Join(out, "metadata.jsonl"))), &row); err != nil || !strings.Contains(row.Tags, "solo") || strings.Contains(row.Tags, "blue hair") || row.Caption != "A sentence." {
		t.Fatal(row, err)
	}
}

func TestExportMissingProseAndImageOnly(t *testing.T) {
	f := newFixture(t, map[string]string{"a.png": "picture"})
	f.caption("a.png", "blue_hair")
	o := Record{"caption_mode": "nl_txt"}
	if p := f.preview(o); len(records(p["blockers"])) != 1 || records(p["blockers"])[0]["code"] != "missing_prose" {
		t.Fatal(p)
	}
	_, err := f.s.CreateExport(f.ctx, f.dataset, o)
	assertCode(t, err, "export_missing_prose")
	for policy, want := range map[string]string{"empty": "", "fallback_tags": "char_tok, blue_hair"} {
		o["missing_prose"], o["folder_name"] = policy, policy
		p := f.preview(o)
		if num(p["caption_count"]) != 1 || records(p["items"])[0]["caption_output_relative_path"] != "a.txt" {
			t.Fatal(p)
		}
		job := f.wait(f.createExport(o), "succeeded")
		if got := readFile(t, filepath.Join(str(job["output_path"]), "a.txt")); got != want {
			t.Fatal(got)
		}
	}
	f.prose("a.png", "full prose")
	job := f.wait(f.createExport(Record{"layout": "flat", "include_captions": false, "include_metadata_jsonl": true}), "succeeded")
	entries, err := os.ReadDir(str(job["output_path"]))
	if err != nil || len(entries) != 1 || entries[0].Name() != "a.png" {
		t.Fatal(entries, err)
	}
}

func TestExportTrackSelectionAndSafePairing(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		metadata   bool
		want       string
	}{
		{"tags_ignore_bad_prose", "tags_txt", false, ""},
		{"prose_ignores_bad_tags", "nl_txt", false, ""},
		{"metadata_reads_prose", "tags_txt", true, "prose_unreadable"},
		{"metadata_reads_tags", "nl_txt", true, "caption_unreadable"},
		{"hybrid_reads_both", "hybrid_txt", false, "prose_unreadable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, map[string]string{"a.png": "picture"})
			f.prose("a.png", "Natural, intact.")
			f.caption("a.png", "tag")
			if tc.mode == "nl_txt" {
				f.exec("UPDATE gallery_assets SET txt_state='pair_conflict'")
			} else {
				f.exec("UPDATE gallery_assets SET prose_state='pair_conflict'")
			}
			o := Record{"caption_mode": tc.mode, "include_metadata_jsonl": tc.metadata, "missing_prose": "fallback_tags"}
			p := f.preview(o)
			blockers := records(p["blockers"])
			if tc.want != "" {
				if len(blockers) != 1 || blockers[0]["code"] != tc.want {
					t.Fatal(p)
				}
				_, err := f.s.CreateExport(f.ctx, f.dataset, o)
				assertCode(t, err, "export_"+tc.want)
			} else {
				if len(blockers) != 0 {
					t.Fatal(p)
				}
				f.wait(f.createExport(o), "succeeded")
			}
		})
	}
	for _, kind := range []string{"same_stem", "symlink", "oversized", "invalid_utf8", "wrong_path"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t, map[string]string{"a.png": "picture"})
			f.prose("a.png", "Natural, intact.")
			switch kind {
			case "same_stem":
				if err := os.WriteFile(filepath.Join(f.root, "a.jpg"), []byte("peer"), 0600); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				path := filepath.Join(f.root, "a.caption")
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(f.root, "a.png"), path); err != nil {
					t.Fatal(err)
				}
			case "oversized":
				f.prose("a.png", strings.Repeat("x", captionMaxBytes+1))
			case "invalid_utf8":
				f.prose("a.png", "\xff")
			case "wrong_path":
				f.exec("UPDATE gallery_assets SET prose_relative_path='../a.caption'")
			}
			o := Record{"caption_mode": "nl_txt", "missing_prose": "empty"}
			if p := f.preview(o); len(records(p["blockers"])) != 1 || records(p["items"])[0]["caption_preview"] != "" {
				t.Fatal(p)
			}
			if _, err := f.s.CreateExport(f.ctx, f.dataset, o); err == nil {
				t.Fatal("unsafe source accepted")
			}
		})
	}
}

func TestExportDualTrackSnapshotResume(t *testing.T) {
	for _, kind := range []string{"resume", "disk", "version", "new_overlay", "overlay_version", "overlay_removed", "late_peer", "staged_tamper"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t, map[string]string{"a.png": "first", "b.png": "second"})
			f.prose("a.png", "first prose")
			f.prose("b.png", "second prose")
			f.overlay("b.png", "tags", "fixed_tag")
			if kind == "overlay_version" || kind == "overlay_removed" {
				f.overlay("b.png", "prose", "second prose")
			}
			f.s.afterItem = func(string, int) error { return errSimulatedCrash }
			id := f.createExport(Record{"include_metadata_jsonl": true})
			f.s.wg.Wait()
			staging := filepath.Join(f.target, StagingName(id))
			job, err := f.s.GetExport(f.ctx, id)
			if err != nil || num(job["copied_bytes"]) != int64(len("first")+len("char_tok")+len("first prose")) {
				t.Fatal(job, err)
			}
			write := func(path, body string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			switch kind {
			case "resume":
				write(filepath.Join(staging, "b.caption"), "partial")
				write(filepath.Join(staging, "metadata.jsonl"), "partial")
				if err := os.Remove(filepath.Join(f.root, "a.caption")); err != nil {
					t.Fatal(err)
				}
				f.exec("UPDATE gallery_assets SET txt_version=txt_version+1 WHERE id='b.png'")
			case "disk":
				write(filepath.Join(f.root, "b.caption"), "mutate prose")
			case "version":
				f.exec("UPDATE gallery_assets SET prose_version=prose_version+1 WHERE id='b.png'")
			case "new_overlay":
				f.overlay("b.png", "prose", "second prose")
			case "overlay_version":
				f.exec("UPDATE dataset_captions SET row_version=row_version+1 WHERE track='prose'")
			case "overlay_removed":
				f.exec("DELETE FROM dataset_captions WHERE track='prose'")
			case "late_peer":
				write(filepath.Join(f.root, "b.jpg"), "unindexed")
			case "staged_tamper":
				write(filepath.Join(staging, "a.caption"), "tamper text")
			}
			recoverService(t, f)
			if _, err := f.s.ResumeExport(f.ctx, id); err != nil {
				t.Fatal(err)
			}
			if kind != "resume" {
				job = f.wait(id, "failed")
				want := "source_changed"
				if kind == "staged_tamper" {
					want = "target_path_changed"
				}
				if job["error_code"] != want || job["resumable"] != false {
					t.Fatal(job)
				}
				missing(t, filepath.Join(f.target, "10_char_tok"))
				return
			}
			job = f.wait(id, "succeeded")
			out := str(job["output_path"])
			if readFile(t, filepath.Join(out, "a.caption")) != "first prose" || readFile(t, filepath.Join(out, "b.caption")) != "second prose" {
				t.Fatal("wrong sidecars")
			}
			lines := strings.Split(strings.TrimSpace(readFile(t, filepath.Join(out, "metadata.jsonl"))), "\n")
			if len(lines) != 2 {
				t.Fatal(lines)
			}
			for i, line := range lines {
				var row metadataRow
				if err := json.Unmarshal([]byte(line), &row); err != nil || row.Caption != []string{"first prose", "second prose"}[i] || row.SHA256 != hashBytes([]byte(readFile(t, filepath.Join(out, row.Image)))) {
					t.Fatal(row, err)
				}
			}
		})
	}
}

func TestExportDetectsLivePeerDuringCopy(t *testing.T) {
	f := newFixture(t, map[string]string{"a.png": "first", "b.png": "second"})
	f.prose("b.png", "second prose")
	f.s.afterItem = func(_ string, index int) error {
		if index == 1 {
			return os.WriteFile(filepath.Join(f.root, "b.jpg"), []byte("unindexed"), 0600)
		}
		return nil
	}
	job := f.wait(f.createExport(Record{"caption_mode": "nl_txt", "missing_prose": "empty"}), "failed")
	if job["error_code"] != "source_changed" {
		t.Fatal(job)
	}
	missing(t, filepath.Join(f.target, "10_char_tok"))
}
func TestExportDualTrackDigestAndBoundedPreview(t *testing.T) {
	f := newFixture(t, map[string]string{"a.png": "image"})
	f.overlay("a.png", "tags", "tag")
	digest := func() string {
		d, err := f.s.StageInputDigest(f.ctx, f.dataset, "export")
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	original := digest()
	f.prose("a.png", "disk prose")
	disk := digest()
	f.overlay("a.png", "prose", strings.Repeat("字", 301))
	overlay := digest()
	f.exec("UPDATE dataset_captions SET row_version=2 WHERE track='prose'")
	if original == disk || disk == overlay || overlay == digest() {
		t.Fatal("prose missing from digest")
	}
	p := f.preview(Record{})
	item := records(p["items"])[0]
	if item["caption_preview"] != "char_tok, tag" || item["prose_preview"] != strings.Repeat("字", 300) || num(p["prose_bytes"]) != 903 {
		t.Fatal(p)
	}
	for _, field := range captionOptions {
		_, err := f.s.PreviewExport(f.ctx, f.dataset, Record{field.name: "bad", "target_path": f.target})
		assertCode(t, err, "validation_error")
	}
}
