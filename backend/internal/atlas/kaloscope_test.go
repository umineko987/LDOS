package atlas

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPrepareIndexedHashAndThumbnail(t *testing.T) {
	s, _ := fixture(t)
	ctx := context.Background()
	const mtime int64 = 1700000000123456789
	must(t, s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE gallery_assets SET size_bytes=12345, modified_ns=?`, mtime)
		return err
	}))
	thumb := filepath.Join(t.TempDir(), "thumb.jpg")
	must(t, os.WriteFile(thumb, []byte("thumb"), 0600))
	s.deps.Gallery.Thumbnail = func(id string, modified int64, size int) (string, error) {
		if modified != mtime || size != 256 {
			t.Fatalf("thumbnail %s: modified=%d size=%d", id, modified, size)
		}
		return thumb, nil
	}
	p, err := s.prepare(ctx, &activeRun{dataset: "d", id: "1700000000000-12345678", lens: LensContent, options: Record{}})
	must(t, err)
	job, err := readRecord(p.job)
	must(t, err)
	if len(array(job["items"])) != 2 || object(job["options"])["repr_id"] != nil {
		t.Fatal(job)
	}
	for _, raw := range array(job["items"]) {
		item := object(raw)
		if item["mtime_ns"] != json.Number("1700000000123456789") || item["size_bytes"] != json.Number("12345") || item["thumbnail_path"] != thumb || item["sha256"] != p.inputs[text(item["asset_id"])] {
			t.Fatalf("indexed snapshot lost: %v", item)
		}
	}
}

func TestKaloscopeWorkerFallbackDigest(t *testing.T) {
	if got := kaloscopeReprID(kaloscopeSHA256); got != "kaloscope:"+kaloscopeSHA256+":centered_svd1024_int8:v1" {
		t.Fatal(got)
	}
	s, _ := fixture(t)
	ctx := context.Background()
	active := &activeRun{dataset: "d", id: "1700000000000-12345678", lens: LensStyle, options: Record{"lens": LensStyle, "repr_id": kaloscopeSVD}}
	p, err := s.prepare(ctx, active)
	must(t, err)
	svdDigest := p.digest
	payload := Record{"schema_version": 1, "items": []Record{}, "repr_id": kaloscopeReprID("other")}
	path := filepath.Join(p.dir, "atlas.json")
	must(t, writeJSON(path, payload))
	if err := s.commit(ctx, active, p); err == nil {
		t.Fatal("accepted a different model's representation")
	}
	delete(payload, "repr_id")
	payload["params"] = Record{"repr_id": kaloscopeRAD}
	must(t, writeJSON(path, payload))
	must(t, s.commit(ctx, active, p))
	meta, err := readRecord(filepath.Join(p.dir, "run.json"))
	must(t, err)
	want := Digest(p.inputs, Record{"lens": LensStyle, "repr_id": kaloscopeRAD})
	if object(meta["options"])["repr_id"] != kaloscopeRAD || meta["input_digest"] != want || want == svdDigest {
		t.Fatalf("fallback did not switch representation: %v", meta)
	}
	preferred := Record{"lens": LensStyle, "repr_id": kaloscopeSVD}
	cached := loadedRun{meta: meta}
	if !cached.matchesInputs(p.inputs, preferred) || cached.matchesInputs(map[string]string{"new": "hash"}, preferred) || preferred["repr_id"] != kaloscopeSVD {
		t.Fatal("fallback cache did not respect inputs and preferred representation")
	}
}

func TestKaloscopeLegacyAndReplacedModelStale(t *testing.T) {
	s, _ := fixture(t)
	ctx := context.Background()
	path := filepath.Join(s.deps.Settings.Dedup.ModelDir, "kaloscope", "kaloscope_2-0.onnx")
	must(t, os.MkdirAll(filepath.Dir(path), 0700))
	must(t, os.WriteFile(path, []byte("abc"), 0600))
	active := &activeRun{dataset: "d", id: "1700000000000-12345678", lens: LensStyle, options: Record{"lens": LensStyle}}
	p, err := s.prepare(ctx, active)
	must(t, err)
	must(t, writeJSON(filepath.Join(p.dir, "atlas.json"), Record{"schema_version": 1, "items": []Record{}}))
	must(t, s.commit(ctx, active, p))
	check := func(stale bool) {
		t.Helper()
		status, err := s.StatusForLens(ctx, "d", LensStyle)
		must(t, err)
		if status["stale"] != stale || (status["current_digest"] != object(status["run"])["input_digest"]) != stale {
			t.Fatal(status)
		}
	}
	check(true)
	_, err = s.Run(ctx, "d", RunRequest{Lens: LensStyle})
	must(t, err)
	s.mu.Lock()
	run := s.active[lensKey("d", LensStyle)]
	s.mu.Unlock()
	if run != nil {
		<-run.finished
	}
	check(false)
	cached, err := s.Run(ctx, "d", RunRequest{Lens: LensStyle})
	must(t, err)
	if cached["cached"] != true {
		t.Fatal(cached)
	}
	must(t, os.WriteFile(path+".new", []byte("def"), 0600))
	must(t, os.Rename(path+".new", path))
	check(true)
}
