package captions

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"ldos/backend/internal/activity"
	"ldos/backend/internal/store"
)

type fixture struct {
	t            *testing.T
	db           *store.Store
	s            *Service
	root, dbPath string
	mu           sync.Mutex
	versions     map[string]int64
	unavailable  map[string]string
	writeErrors  map[string]error
	hook         func(context.Context, string)
	calls        []string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	dbPath := filepath.Join(root, "state.db")
	db, e := store.Open(dbPath)
	must(t, e)
	f := &fixture{t: t, db: db, root: root, dbPath: dbPath, versions: map[string]int64{}, unavailable: map[string]string{}, writeErrors: map[string]error{}}
	f.exec("INSERT INTO datasets(id,name,kind,trigger_word,created_at,updated_at) VALUES('d','Dataset','character','trigger',1,1)")
	f.s = f.service()
	t.Cleanup(func() { _ = f.s.Stop(); _ = f.db.Close() })
	return f
}
func (f *fixture) service() *Service {
	s, e := New(context.Background(), Dependencies{Store: f.db, StageInput: func(ctx context.Context, id, stage string) ([]Row, error) {
		if stage != "export" {
			f.t.Fatalf("captions requested retired or unexpected stage %q", stage)
		}
		if id != "d" {
			return nil, Fail(404, "dataset_not_found", "missing")
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		out := []Row{}
		for _, aid := range []string{"a", "b", "c", "d"} {
			if _, ok := f.versions[aid]; ok {
				out = append(out, Row{"asset_id": aid, "name": aid + ".png"})
			}
		}
		return out, nil
	}, ReadAnnotations: f.read, WriteAnnotation: f.write, WithSources: func(ctx context.Context, _ []string, fn func(context.Context) error) error {
		return fn(ctx)
	}})
	must(f.t, e)
	return s
}
func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	must(f.t, f.db.WriteTransaction(context.Background(), func(tx *sql.Tx) error { _, e := tx.Exec(q, args...); return e }))
}
func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func code(t *testing.T, e error, want string) {
	t.Helper()
	var api *Error
	if !errors.As(e, &api) || api.Code != want {
		t.Fatalf("error %v want %s", e, want)
	}
}
func (f *fixture) put(id string, value *string) {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.versions[id]++
	if value == nil {
		_ = os.Remove(filepath.Join(f.root, id+".txt"))
		return
	}
	must(f.t, os.WriteFile(filepath.Join(f.root, id+".txt"), []byte(*value), 0600))
}
func ptr(v string) *string { return &v }
func (f *fixture) annotation(id string) Annotation {
	a := Annotation{AssetID: id, TXTVersion: f.versions[id], State: "missing", DiskVersion: "missing"}
	if why := f.unavailable[id]; why != "" {
		a.Error = why
		a.State = "unavailable"
		return a
	}
	b, e := os.ReadFile(filepath.Join(f.root, id+".txt"))
	if os.IsNotExist(e) {
		return a
	}
	if e != nil {
		a.Error = "io_error"
		return a
	}
	sum := sha256.Sum256(b)
	a.DiskVersion = hex.EncodeToString(sum[:])
	if !utf8.Valid(b) {
		a.State = "invalid_encoding"
		return a
	}
	v := string(b)
	a.BOM = strings.HasPrefix(v, "\ufeff")
	v = strings.TrimPrefix(v, "\ufeff")
	a.Content = &v
	a.State = "normal"
	if strings.TrimSpace(v) == "" {
		a.State = "blank"
	}
	return a
}
func (f *fixture) read(ctx context.Context, ids []string, track string) (map[string]Annotation, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]Annotation{}
	for _, id := range ids {
		out[id] = f.annotation(id)
	}
	return out, nil
}
func (f *fixture) write(ctx context.Context, id string, value *string, o AnnotationWrite) (Annotation, error) {
	if f.hook != nil {
		f.hook(ctx, id)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return Annotation{}, e
	}
	if e := f.writeErrors[id]; e != nil {
		return Annotation{}, e
	}
	a := f.annotation(id)
	if a.Error != "" {
		return Annotation{}, Fail(409, a.Error, a.Error)
	}
	if a.TXTVersion != o.TXTVersion || a.DiskVersion != o.DiskVersion {
		return Annotation{}, Fail(409, "txt_disk_conflict", "changed")
	}
	f.calls = append(f.calls, id)
	if value == nil {
		if e := os.Remove(filepath.Join(f.root, id+".txt")); e != nil && !os.IsNotExist(e) {
			return Annotation{}, e
		}
	} else {
		v := *value
		if o.BOM {
			v = "\ufeff" + v
		}
		tmp, e := os.CreateTemp(f.root, ".caption-")
		if e != nil {
			return Annotation{}, e
		}
		name := tmp.Name()
		defer os.Remove(name)
		if _, e = tmp.WriteString(v); e != nil {
			tmp.Close()
			return Annotation{}, e
		}
		if e = tmp.Close(); e != nil {
			return Annotation{}, e
		}
		if e = os.Rename(name, filepath.Join(f.root, id+".txt")); e != nil {
			return Annotation{}, e
		}
	}
	f.versions[id]++
	return f.annotation(id), nil
}
func (f *fixture) ops(ids []string, ops []Op, dry bool) (Row, error) {
	return f.s.RunOps(context.Background(), "d", OpsOptions{AssetIDs: ids, Ops: ops, DryRun: dry, SampleLimit: 20})
}
func (f *fixture) sourceOps(src string, ids []string, ops []Op, dry bool) (Row, error) {
	return f.s.runOps(context.Background(), captionOwner{id: src, source: true}, OpsOptions{AssetIDs: ids, Ops: ops, DryRun: dry, SampleLimit: 20})
}
func (f *fixture) seedSource(src string, ids ...string) captionOwner {
	f.t.Helper()
	f.exec(`INSERT OR IGNORE INTO gallery_sources(id,kind,display_name,root_path,canonical_root_key,created_at,updated_at) VALUES(?,'imported','Source',?,?,1,1)`, src, f.root, f.root)
	f.exec(`INSERT OR IGNORE INTO gallery_directories(id,source_id,relative_path,name,sort_key,created_at,updated_at) VALUES(?||'root',?,'','Source','',1,1)`, src, src)
	for _, id := range ids {
		f.exec(`INSERT OR IGNORE INTO gallery_assets(id,source_id,directory_id,relative_path,name,extension,sort_key,size_bytes,modified_ns,txt_relative_path,txt_state,created_at,updated_at) VALUES(?,?,?||'root',?||'.png',?||'.png','.png',?,5,1,?||'.txt','normal',1,1)`, id, src, src, id, id, id, id)
	}
	return captionOwner{id: src, source: true}
}
func (f *fixture) datasetEntry(datasetID, id string) Annotation {
	f.t.Helper()
	entries, e := f.s.readForOwner(context.Background(), captionOwner{id: datasetID}, []string{id})
	must(f.t, e)
	return entries[id]
}
func (f *fixture) overlayValue(id string) string {
	f.t.Helper()
	return TextValue(f.datasetEntry("d", id).Content)
}
func (f *fixture) value(id string) string {
	f.t.Helper()
	b, e := os.ReadFile(filepath.Join(f.root, id+".txt"))
	must(f.t, e)
	return string(b)
}
func (f *fixture) request(method, url, body string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	f.s.Register(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, url, strings.NewReader(body)))
	return w
}

func TestTagOperationsAndManualOverrides(t *testing.T) {
	if got := Parse(" A, B\nA\r , c_c, (x) "); !reflect.DeepEqual(got, []string{"A", "B", "c_c", "(x)"}) {
		t.Fatal(got)
	}
	cases := []struct {
		before []string
		ops    []Op
		want   []string
	}{
		{[]string{"a", "b"}, []Op{{Op: "add", Tags: []string{"b", "c"}, Position: "front"}}, []string{"c", "a", "b"}},
		{[]string{"a", "b"}, []Op{{Op: "replace", From: "a", To: "b"}}, []string{"b"}},
		{[]string{"x", "b", "a", "c"}, []Op{{Op: "merge", Tags: []string{"a", "b"}, Into: "c"}}, []string{"x", "c"}},
		{[]string{"a", "trigger", "b"}, []Op{{Op: "pin", Tags: []string{"b", "absent"}}}, []string{"trigger", "b", "a"}},
		{[]string{"a", "trigger"}, []Op{{Op: "remove", Tags: []string{"trigger"}}}, []string{"a"}},
	}
	for _, tc := range cases {
		if got := ApplyOps(tc.before, tc.ops, "trigger"); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%v want %v", got, tc.want)
		}
	}
	if got := MergeTagger([]string{"manual", "old"}, []string{"old", "removed", "fresh"}, []string{"old", "removed"}, "merge", "trigger"); !reflect.DeepEqual(got, []string{"trigger", "manual", "old", "fresh"}) {
		t.Fatal(got)
	}
}
func TestPreviewWriteUndoAndHistory(t *testing.T) {
	f := newFixture(t)
	f.put("a", ptr("a, b"))
	f.put("b", nil)
	f.put("c", ptr(string([]byte{0xff})))
	op := []Op{{Op: "add", Tags: []string{"c"}}}
	preview, e := f.ops([]string{"a", "b", "c"}, op, true)
	must(t, e)
	stats := preview["stats"].(map[string]int)
	if stats["changed"] != 1 || stats["new"] != 1 || stats["skipped"] != 1 || stats["written"] != 0 || f.value("a") != "a, b" {
		t.Fatal(preview)
	}
	history, e := f.s.History(context.Background(), "d", 50)
	must(t, e)
	if len(history) != 0 {
		t.Fatal(history)
	}
	r, e := f.ops([]string{"a", "b", "c"}, op, false)
	must(t, e)
	batch := Text(r["batch_id"])
	if batch == "" || r["stats"].(map[string]int)["written"] != 2 {
		t.Fatal(r)
	}
	// Dataset ops write to dataset_captions overlay; raw disk stays untouched!
	if f.overlayValue("a") != "a, b, c" || f.overlayValue("b") != "c" || f.value("a") != "a, b" {
		t.Fatalf("overlay/disk mismatch: ovA=%q ovB=%q diskA=%q", f.overlayValue("a"), f.overlayValue("b"), f.value("a"))
	}
	if _, e = os.Stat(filepath.Join(f.root, "b.txt")); !os.IsNotExist(e) {
		t.Fatalf("dataset ops unexpectedly created raw b.txt: %v", e)
	}
	history, e = f.s.History(context.Background(), "d", 50)
	must(t, e)
	if len(history) != 1 || history[0]["can_undo"] != true || Number(history[0]["changed_count"]) != 2 {
		t.Fatal(history)
	}
	u, e := f.s.Undo(context.Background(), batch)
	must(t, e)
	if u["undone"] != true || Number(u["stats"].(Row)["restored"]) != 2 || f.overlayValue("a") != "a, b" || f.value("a") != "a, b" {
		t.Fatal(u)
	}
	if f.datasetEntry("d", "b").Overlay || f.datasetEntry("d", "b").State != "missing" {
		t.Fatalf("undo did not remove overlay for b: %+v", f.datasetEntry("d", "b"))
	}
	if _, e = os.Stat(filepath.Join(f.root, "b.txt")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	_, e = f.s.Undo(context.Background(), batch)
	code(t, e, "caption_batch_already_undone")
}
func TestConflictsEditAndAtomicFailure(t *testing.T) {
	f := newFixture(t)
	f.put("a", ptr("old"))
	f.seedSource("src", "a")
	a := f.datasetEntry("d", "a")
	_, e := f.s.Edit(context.Background(), "d", "a", "new", "wrong")
	code(t, e, "caption_version_conflict")
	r, e := f.s.Edit(context.Background(), "d", "a", " new , x\nx ", a.DiskVersion)
	must(t, e)
	if f.overlayValue("a") != "new, x" || f.value("a") != "old" {
		t.Fatalf("edit result=%v ov=%q disk=%q", r, f.overlayValue("a"), f.value("a"))
	}
	// A subsequent dataset edit conflicts with undoing the earlier batch.
	a2 := f.datasetEntry("d", "a")
	_, e = f.s.Edit(context.Background(), "d", "a", "external", a2.DiskVersion)
	must(t, e)
	u, e := f.s.Undo(context.Background(), Text(r["batch_id"]))
	must(t, e)
	if Number(u["stats"].(Row)["conflicts"]) != 1 || f.overlayValue("a") != "external" {
		t.Fatal(u)
	}
	// Gallery-source disk writes report atomic disk failure without modifying raw disk.
	f.put("a", ptr("external"))
	f.writeErrors["a"] = Fail(409, "txt_write_failed", "failed")
	r, e = f.sourceOps("src", []string{"a"}, []Op{{Op: "add", Tags: []string{"later"}}}, false)
	must(t, e)
	if r["batch_id"] != nil || r["stats"].(map[string]int)["failed"] != 1 || f.value("a") != "external" {
		t.Fatal(r)
	}
	_, e = f.s.Edit(context.Background(), "d", "unknown", "x", "v")
	code(t, e, "caption_asset_not_in_stage")
}
func TestRejectedCASDoesNotClaimAnotherWritersCaption(t *testing.T) {
	f := newFixture(t)
	f.put("a", ptr("a"))
	f.put("b", ptr("b"))
	f.seedSource("src", "a", "b")
	f.hook = func(_ context.Context, id string) {
		if id == "a" {
			f.put("a", ptr("a, next"))
		}
	}
	ops := []Op{{Op: "add", Tags: []string{"next"}}}
	allRejected, e := f.sourceOps("src", []string{"a"}, ops, false)
	must(t, e)
	if stats := allRejected["stats"].(map[string]int); allRejected["batch_id"] != nil || stats["written"] != 0 || stats["conflicts"] != 1 {
		t.Fatal(allRejected)
	}
	f.put("a", ptr("a"))
	mixed, e := f.sourceOps("src", []string{"a", "b"}, ops, false)
	must(t, e)
	if stats := mixed["stats"].(map[string]int); mixed["batch_id"] == nil || stats["written"] != 1 || stats["conflicts"] != 1 || stats["failed"] != 0 {
		t.Fatal(mixed)
	}
	ctx := context.Background()
	history, e := f.s.sourceHistory(ctx, "src", 10)
	must(t, e)
	if len(history) != 1 || Number(history[0]["changed_count"]) != 1 {
		t.Fatal(history)
	}
	undone, e := f.s.Undo(ctx, Text(mixed["batch_id"]))
	must(t, e)
	if Number(undone["stats"].(Row)["restored"]) != 1 || f.value("a") != "a, next" || f.value("b") != "b" {
		t.Fatal(undone, f.value("a"), f.value("b"))
	}
}
func TestUndoRetryBOMAndChain(t *testing.T) {
	f := newFixture(t)
	f.put("a", ptr("\ufefforiginal\n"))
	f.put("b", ptr("b"))
	f.seedSource("src", "a", "b")
	r, e := f.sourceOps("src", []string{"a", "b"}, []Op{{Op: "add", Tags: []string{"one"}}}, false)
	must(t, e)
	batch := Text(r["batch_id"])
	f.unavailable["b"] = "source_offline"
	u, e := f.s.Undo(context.Background(), batch)
	must(t, e)
	if u["undone"] != false || f.value("a") != "\ufefforiginal\n" {
		t.Fatal(u)
	}
	delete(f.unavailable, "b")
	u, e = f.s.Undo(context.Background(), batch)
	must(t, e)
	if u["undone"] != true || Number(u["stats"].(Row)["restored"]) != 1 {
		t.Fatal(u)
	}
	r, e = f.sourceOps("src", []string{"b"}, []Op{{Op: "add", Tags: []string{"first"}}}, false)
	must(t, e)
	r2, e := f.sourceOps("src", []string{"b"}, []Op{{Op: "add", Tags: []string{"second"}}}, false)
	must(t, e)
	_, e = f.s.Undo(context.Background(), Text(r2["batch_id"]))
	must(t, e)
	_, e = f.s.Undo(context.Background(), Text(r["batch_id"]))
	must(t, e)
	if f.value("b") != "b" {
		t.Fatal(f.value("b"))
	}
	// Dataset overlay multi-step undo chain restores base without touching disk.
	dr1, e := f.ops([]string{"b"}, []Op{{Op: "add", Tags: []string{"d1"}}}, false)
	must(t, e)
	dr2, e := f.ops([]string{"b"}, []Op{{Op: "add", Tags: []string{"d2"}}}, false)
	must(t, e)
	if f.overlayValue("b") != "b, d1, d2" || f.value("b") != "b" {
		t.Fatalf("overlay=%q disk=%q", f.overlayValue("b"), f.value("b"))
	}
	_, e = f.s.Undo(context.Background(), Text(dr2["batch_id"]))
	must(t, e)
	if f.overlayValue("b") != "b, d1" || !f.datasetEntry("d", "b").Overlay {
		t.Fatalf("after undo 2: %+v", f.datasetEntry("d", "b"))
	}
	_, e = f.s.Undo(context.Background(), Text(dr1["batch_id"]))
	must(t, e)
	if f.overlayValue("b") != "b" || f.datasetEntry("d", "b").Overlay {
		t.Fatalf("after undo 1: %+v", f.datasetEntry("d", "b"))
	}
}
func (f *fixture) applyTagger(o TaggerOptions) (Row, error) {
	f.t.Helper()
	o.DryRun = true
	preview, err := f.s.ApplyTagger(f.t.Context(), "d", o)
	if err != nil {
		return nil, err
	}
	o.DryRun = false
	o.PreviewToken = Text(preview["preview_token"])
	return f.s.ApplyTagger(f.t.Context(), "d", o)
}

func TestTaggerPreviewRejectsUnseenChanges(t *testing.T) {
	f := newFixture(t)
	f.put("a", ptr("manual a"))
	f.put("b", ptr("manual b"))
	o := TaggerOptions{Mode: "overwrite", Tags: map[string][]string{"a": {"first"}, "b": {"second"}}, DryRun: true, SampleLimit: 1}
	preview, err := f.s.ApplyTagger(t.Context(), "d", o)
	must(t, err)
	o.DryRun = false
	o.SampleLimit = 0
	reject := func() {
		t.Helper()
		_, err := f.s.ApplyTagger(t.Context(), "d", o)
		code(t, err, "tagger_preview_changed")
		if f.datasetEntry("d", "a").Overlay || f.datasetEntry("d", "b").Overlay {
			t.Fatal("stale preview partially wrote captions")
		}
	}
	reject()
	o.PreviewToken = Text(preview["preview_token"])
	o.Tags["b"] = []string{"different"}
	reject()
	o.Tags["b"] = []string{"second"}
	o.AssetIDs = []string{"a"}
	reject()
	o.AssetIDs = nil
	// A version-only change on the unsampled second row is significant.
	f.put("b", ptr("manual b"))
	reject()
}

func TestTaggerMergeTracksBaselineAndUndo(t *testing.T) {
	f := newFixture(t)
	f.put("a", ptr("manual"))
	apply := func(mode string, tags []string) (Row, error) {
		return f.applyTagger(TaggerOptions{Tags: map[string][]string{"a": tags}, AssetIDs: []string{"a"}, Mode: mode, SampleLimit: 20})
	}
	r, e := apply("merge", []string{"old", "removed"})
	must(t, e)
	if f.overlayValue("a") != "trigger, manual, old, removed" || f.value("a") != "manual" {
		t.Fatal(r, f.overlayValue("a"), f.value("a"))
	}
	_, e = f.s.Edit(context.Background(), "d", "a", "trigger, manual, old, added", f.datasetEntry("d", "a").DiskVersion)
	must(t, e)
	r, e = apply("merge", []string{"old", "removed", "new"})
	must(t, e)
	if f.overlayValue("a") != "trigger, manual, added, old, new" {
		t.Fatal(r, f.overlayValue("a"))
	}
	r, e = apply("fill_empty", []string{"no"})
	must(t, e)
	if r["batch_id"] != nil {
		t.Fatal(r)
	}
	r, e = apply("overwrite", []string{"only"})
	must(t, e)
	if f.overlayValue("a") != "trigger, only" {
		t.Fatal(r, f.overlayValue("a"))
	}
	_, e = f.s.Undo(context.Background(), Text(r["batch_id"]))
	must(t, e)
	if f.overlayValue("a") != "trigger, manual, added, old, new" || f.value("a") != "manual" {
		t.Fatal(f.overlayValue("a"), f.value("a"))
	}
}
func TestTaggerMergeUsesProvenContributionsNotHits(t *testing.T) {
	f := newFixture(t)
	f.put("a", ptr("blue hair"))
	f.put("b", ptr("base"))
	f.exec("INSERT INTO caption_batches(id,dataset_id,kind,created_at,state) VALUES('legacy','d','from_tagger',1,'complete')")
	f.exec(`INSERT INTO caption_batch_items(batch_id,asset_id,before_version,after_version,tagger_tags_json) VALUES('legacy','a','before','after','["blue hair"]')`)
	apply := func(a, b []string, want string) Row {
		t.Helper()
		r, e := f.applyTagger(TaggerOptions{Tags: map[string][]string{"a": a, "b": b}, Mode: "merge"})
		must(t, e)
		if got := f.overlayValue("a"); got != want {
			t.Fatalf("caption = %q, want %q; result = %v", got, want, r)
		}
		if f.value("a") != "blue hair" {
			t.Fatalf("raw disk mutated to %q", f.value("a"))
		}
		return r
	}
	apply(nil, nil, "trigger, blue hair") // Unknown legacy ownership does not authorize deletion.
	apply([]string{"blue hair", "model", "deleted"}, nil, "trigger, blue hair, model, deleted")
	_, e := f.s.Edit(context.Background(), "d", "a", "trigger, blue hair, model", f.datasetEntry("d", "a").DiskVersion)
	must(t, e)
	apply([]string{"blue hair", "model", "deleted"}, []string{"extra"}, "trigger, blue hair, model") // a is unchanged while b writes.
	apply([]string{"model", "deleted", "new"}, []string{"extra"}, "trigger, blue hair, model, new")
	r := apply([]string{"deleted", "new"}, []string{"extra"}, "trigger, blue hair, new")
	_, e = f.s.Undo(context.Background(), Text(r["batch_id"]))
	must(t, e)
	apply([]string{"new", "deleted"}, []string{"extra"}, "trigger, blue hair, new")
}
func TestRecoveryAfterDatabaseReopenAndOfflinePending(t *testing.T) {
	f := newFixture(t)
	f.put("a", ptr("after"))
	f.put("b", ptr("before"))
	f.exec("INSERT INTO caption_batches(id,dataset_id,kind,created_at,state) VALUES('batch','d','ops',2,'writing')")
	for _, id := range []string{"a", "b"} {
		f.exec("INSERT INTO caption_batch_items(batch_id,asset_id,before_text,before_version,after_text,after_version,write_state) VALUES('batch',?,'before','before','after','','planned')", id)
	}
	f.unavailable["b"] = "source_offline"
	must(t, f.s.Stop())
	must(t, f.db.Close())
	var e error
	f.db, e = store.Open(f.dbPath)
	must(t, e)
	f.s = f.service()
	n, e := f.s.Recover(context.Background())
	must(t, e)
	if n != 0 {
		t.Fatal(n)
	}
	b, e := f.s.batch(context.Background(), "batch")
	must(t, e)
	if Text(b["state"]) != "writing" || Number(b["changed_count"]) != 1 {
		t.Fatal(b)
	}
	delete(f.unavailable, "b")
	n, e = f.s.Recover(context.Background())
	must(t, e)
	if n != 1 {
		t.Fatal(n)
	}
	u, e := f.s.Undo(context.Background(), "batch")
	must(t, e)
	if Number(u["stats"].(Row)["restored"]) != 1 || f.value("a") != "before" {
		t.Fatal(u)
	}
}
func TestCancelledWriteDoesNotCommitAndRecoversJournal(t *testing.T) {
	f := newFixture(t)
	f.put("a", ptr("before"))
	f.seedSource("src", "a")
	ctx, cancel := context.WithCancel(context.Background())
	f.hook = func(context.Context, string) { cancel() }
	_, e := f.s.runOps(ctx, captionOwner{id: "src", source: true}, OpsOptions{AssetIDs: []string{"a"}, Ops: []Op{{Op: "add", Tags: []string{"after"}}}})
	if !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if f.value("a") != "before" {
		t.Fatal("cancelled write committed")
	}
	f.hook = nil
	n, e := f.s.Recover(context.Background())
	must(t, e)
	if n != 1 {
		t.Fatal(n)
	}
	h, e := f.s.sourceHistory(context.Background(), "src", 50)
	must(t, e)
	if len(h) != 0 {
		t.Fatal(h)
	}
}
func TestHTTPETagValidationAndConcurrentEdits(t *testing.T) {
	f := newFixture(t)
	f.put("a", ptr("base"))
	w := f.request("GET", "/api/v1/datasets/d/captions", "")
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	var listing Row
	must(t, json.Unmarshal(w.Body.Bytes(), &listing))
	etag := w.Header().Get("ETag")
	mux := http.NewServeMux()
	f.s.Register(mux)
	r := httptest.NewRequest("GET", "/api/v1/datasets/d/captions", nil)
	r.Header.Set("If-None-Match", "W/"+etag)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 304 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request("POST", "/api/v1/datasets/d/captions/ops", `{"asset_ids":["a"],"ops":[{"op":"wat","tags":["x"]}]}`)
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	a := f.datasetEntry("d", "a")
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, e := f.s.Edit(context.Background(), "d", "a", fmt.Sprintf("edit-%d", i), a.DiskVersion)
			results <- e
		}(i)
	}
	wg.Wait()
	close(results)
	success, conflict := 0, 0
	for e := range results {
		if e == nil {
			success++
		} else {
			code(t, e, "caption_version_conflict")
			conflict++
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatal(success, conflict)
	}
}

func TestSyncRejectsChangedOverlayBeforeWritingAnyFile(t *testing.T) {
	f := newFixture(t)
	f.put("a", ptr("original"))
	f.put("b", ptr("original"))
	_, err := f.ops([]string{"a", "b"}, []Op{{Op: "add", Tags: []string{"first"}}}, false)
	must(t, err)
	preview, err := f.s.SyncToGallery(t.Context(), "d", SyncToGalleryOptions{DryRun: true, SampleLimit: 1})
	must(t, err)
	_, err = f.ops([]string{"b"}, []Op{{Op: "add", Tags: []string{"later"}}}, false)
	must(t, err)
	for _, token := range []string{"", Text(preview["preview_token"])} {
		w := f.request("POST", "/api/v1/datasets/d/captions/sync-to-gallery", encode(Row{"dry_run": false, "preview_token": token}))
		if w.Code != 409 || f.value("a") != "original" || f.value("b") != "original" {
			t.Fatalf("stale sync: %d %s, disk=%q %q", w.Code, w.Body.String(), f.value("a"), f.value("b"))
		}
	}
}
func TestDatasetOverlayIsolationAndSyncToGallery(t *testing.T) {
	f := newFixture(t)
	f.put("a", ptr("shared_base"))
	f.exec("INSERT INTO datasets(id,name,kind,trigger_word,created_at,updated_at) VALUES('d2','Dataset 2','style','style_trig',1,1)")
	baseStageInput := f.s.deps.StageInput
	f.s.deps.StageInput = func(ctx context.Context, id, stage string) ([]Row, error) {
		if id == "d2" {
			return []Row{{"asset_id": "a", "name": "a.png"}}, nil
		}
		return baseStageInput(ctx, id, stage)
	}
	// Editing dataset d writes only to d's overlay; raw disk and dataset d2 remain isolated.
	_, e := f.s.RunOps(context.Background(), "d", OpsOptions{AssetIDs: []string{"a"}, Ops: []Op{{Op: "add", Tags: []string{"only_d"}}}})
	must(t, e)
	if got := f.overlayValue("a"); got != "shared_base, only_d" {
		t.Fatalf("d overlay = %q", got)
	}
	if got := TextValue(f.datasetEntry("d2", "a").Content); got != "shared_base" || f.datasetEntry("d2", "a").Overlay {
		t.Fatalf("d2 leaked overlay: %+v", f.datasetEntry("d2", "a"))
	}
	if f.value("a") != "shared_base" {
		t.Fatalf("raw disk mutated: %q", f.value("a"))
	}
	// Explicit HTTP dry-run sync-to-gallery previews without mutating raw disk.
	w := f.request("POST", "/api/v1/datasets/d/captions/sync-to-gallery", `{"dry_run":true}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var dryRes Row
	must(t, json.Unmarshal(w.Body.Bytes(), &dryRes))
	if Number(dryRes["stats"].(map[string]any)["changed"]) != 1 || Number(dryRes["stats"].(map[string]any)["written"]) != 0 || f.value("a") != "shared_base" {
		t.Fatalf("dry-run sync unexpected: %v disk=%q", dryRes, f.value("a"))
	}
	// Explicit apply sync-to-gallery writes back to raw gallery disk.
	w = f.request("POST", "/api/v1/datasets/d/captions/sync-to-gallery", encode(Row{"dry_run": false, "preview_token": dryRes["preview_token"]}))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var applyRes Row
	must(t, json.Unmarshal(w.Body.Bytes(), &applyRes))
	if Number(applyRes["stats"].(map[string]any)["written"]) != 1 || f.value("a") != "shared_base, only_d" {
		t.Fatalf("apply sync unexpected: %v disk=%q", applyRes, f.value("a"))
	}
}

func TestW01TaggerExpectedVersionsRejectsStaleOverlay(t *testing.T) {
	f := newFixture(t)
	f.put("a", ptr("initial"))
	v0 := f.datasetEntry("d", "a").DiskVersion
	// Concurrent manual edit advances dataset overlay version.
	_, e := f.s.Edit(context.Background(), "d", "a", "manual_edit", v0)
	must(t, e)
	// Tagger apply with stale ExpectedVersions rejects without clobbering manual_edit.
	r, e := f.applyTagger(TaggerOptions{
		Tags:             map[string][]string{"a": {"model_tag"}},
		AssetIDs:         []string{"a"},
		Mode:             "overwrite",
		ExpectedVersions: map[string]string{"a": v0},
	})
	must(t, e)
	if r["batch_id"] != nil || r["stats"].(map[string]int)["conflicts"] != 1 || f.overlayValue("a") != "manual_edit" {
		t.Fatalf("W01 failed to reject stale tagger apply: %v overlay=%q", r, f.overlayValue("a"))
	}
}

func TestCaptionJobTitles(t *testing.T) {
	f := newFixture(t)
	f.put("a", ptr("before"))
	deps := f.s.deps
	deps.Jobs = activity.NewRegistry(activity.NewBus(0))
	must(t, f.s.Stop())
	var e error
	f.s, e = New(context.Background(), deps)
	must(t, e)

	r, e := f.s.RunOps(context.Background(), "d", OpsOptions{AssetIDs: []string{"a"}, Ops: []Op{{Op: "add", Tags: []string{"tag1"}}}})
	must(t, e)
	batchID := Text(r["batch_id"])
	writeJob := deps.Jobs.Get("captions:" + batchID)
	if writeJob == nil || writeJob.Kind != "captions.write" || writeJob.Title != "写入标注" {
		t.Fatalf("unexpected write job: %#v", writeJob)
	}

	_, e = f.s.Undo(context.Background(), batchID)
	must(t, e)
	undoJob := deps.Jobs.Get("captions:undo:" + batchID)
	if undoJob == nil || undoJob.Kind != "captions.undo" || undoJob.Title != "撤销标注" {
		t.Fatalf("unexpected undo job: %#v", undoJob)
	}
}
