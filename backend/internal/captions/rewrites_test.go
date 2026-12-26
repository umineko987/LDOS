package captions

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestRewriteSelectionConflictAndUndo(t *testing.T) {
	f, ds, root, src := trackFixture(t, "a.png", "b.png", "c.png", "d.png", "e.png")
	ctx := t.Context()
	ids := map[string]string{}
	var changes []ProseChange
	for _, key := range []string{"a", "b", "c", "d", "e"} {
		id := assetIDByPath(t, f, src, key+".png")
		ids[key] = id
		text := "Original " + key
		if key == "c" {
			text = "  "
		}
		must(t, os.WriteFile(filepath.Join(root, key+".caption"), []byte(text), 0600))
		item := trackItem(t, f, dsBase, id, "prose")
		if key == "d" {
			item = editTrack(t, f, dsBase, id, "prose", "Private D", item["version"], 200)["caption"].(Row)
		}
		before, e := f.s.StudioProse(ctx, "d", id, Text(item["version"]))
		if key == "c" {
			if e == nil {
				t.Fatal("accepted blank description")
			}
		} else if e != nil || before != item["text"] {
			t.Fatal(item, before, e)
		}
		changes = append(changes, ProseChange{id, Text(item["version"]), "A new caption, " + key + "."})
	}
	editTrack(t, f, dsBase, ids["b"], "prose", "Manual", changes[1].Expected, 200)
	_, e := ds.Decide(ctx, "d", "dedup", []string{ids["e"]}, "exclude", "duplicate")
	must(t, e)
	if ok, e := ds.StudioMember(ctx, "d", ids["e"]); e != nil || ok {
		t.Fatal(ok, e)
	}
	if ok, e := ds.StudioMember(ctx, "d", ids["a"]); e != nil || !ok {
		t.Fatal(ok, e)
	}
	if _, e := f.s.ApplyRewrites(ctx, "d", []ProseChange{changes[0], changes[0]}); e == nil {
		t.Fatal("duplicate changes accepted")
	}
	result, e := f.s.ApplyRewrites(ctx, "d", changes)
	must(t, e)
	stats := result["stats"].(map[string]int)
	if stats["written"] != 2 || stats["skipped"] != 1 || stats["conflicts"] != 1 || stats["unchanged"] != 1 {
		t.Fatal(result)
	}
	for _, k := range []string{"a", "d"} {
		if item := trackItem(t, f, dsBase, ids[k], "prose"); item["text"] != "A new caption, "+k+"." || item["overlay"] != true {
			t.Fatal(item)
		}
	}
	if got := readTestFile(t, filepath.Join(root, "a.caption")); got != "Original a" {
		t.Fatal(got)
	}
	undoTrack(t, f, result)
	for k, want := range map[string]string{"a": "Original a", "b": "Manual", "c": "  ", "d": "Private D"} {
		if got := trackItem(t, f, dsBase, ids[k], "prose"); got["text"] != want {
			t.Fatal(k, got)
		}
	}
}

func TestBlacklistCASHistoryAndUndoKeepOtherSettings(t *testing.T) {
	f, ds, _, _ := trackFixture(t, "a.png")
	ctx := t.Context()
	next := Row{"tag_blacklist": []string{"scarf", "portrait"}}
	changed, e := ds.Update(ctx, "d", Row{"expected_config": Row{}, "config": next})
	must(t, e)
	first := Text(changed["blacklist_batch_id"])
	if first == "" {
		t.Fatal(changed)
	}
	if _, e = ds.Update(ctx, "d", Row{"expected_config": Row{}, "config": Row{"brief": Row{}}}); e == nil {
		t.Fatal("stale config accepted")
	}
	if _, e = ds.Update(ctx, "d", Row{"config": Row{}}); e == nil {
		t.Fatal("unguarded list removal accepted")
	}
	newer := Row{"tag_blacklist": []string{"scarf"}, "brief": Row{"characterMode": "body_only"}}
	second, e := ds.Update(ctx, "d", Row{"config": newer, "expected_config": next})
	must(t, e)
	if _, e = f.s.Undo(ctx, first); e == nil {
		t.Fatal("out of order undo accepted")
	}
	history, e := f.s.History(ctx, "d", 3)
	must(t, e)
	if len(history) != 2 || history[0]["can_undo"] != true || history[1]["can_undo"] != false || Number(history[1]["changed_count"]) != 2 {
		t.Fatal(history)
	}
	_, e = f.s.Undo(ctx, Text(second["blacklist_batch_id"]))
	must(t, e)
	_, e = f.s.Undo(ctx, first)
	must(t, e)
	current, e := ds.Get(ctx, "d")
	must(t, e)
	if config := current["config"].(Row); config["brief"].(Row)["characterMode"] != "body_only" || config["tag_blacklist"] != nil {
		t.Fatal(config)
	}
}

func TestRewriteReportsEverySkippedRow(t *testing.T) {
	f, _, _, _ := trackFixture(t, "a.png")
	changes := make([]ProseChange, 251)
	for i := range changes {
		changes[i] = ProseChange{fmt.Sprintf("excluded-%04d", i), "old", "Private"}
	}
	result, e := f.s.ApplyRewrites(t.Context(), "d", changes)
	must(t, e)
	if len(result["skipped"].([]Row)) != len(changes) || result["batch_id"] != nil {
		t.Fatal(result)
	}
}
