package darkroom

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"ldos/backend/internal/aigateway"
	"ldos/backend/internal/config"
	"ldos/backend/internal/datasetimages"
	"ldos/backend/internal/datasets"
	"ldos/backend/internal/gallerycatalog"
	"ldos/backend/internal/imageedit"
	"ldos/backend/internal/store"
)

type fixture struct {
	*Service
	t              *testing.T
	ctx            context.Context
	id, other, dir string
	edit           aigateway.ServiceInfo
	src            []byte
	calls          atomic.Int32
	scenario       string
	started        chan struct{}
}

func check(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func pixels(mark bool) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 120, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 120; x++ {
			img.SetNRGBA(x, y, color.NRGBA{byte(x * 2), byte(y * 2), 100, byte((x + y) % 255)})
			if mark && x >= 80 && x < 100 && y > 70 && y < 82 {
				img.SetNRGBA(x, y, color.NRGBA{240, 240, 240, 255})
			}
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}
func newFixture(t *testing.T, scenario string) *fixture {
	t.Helper()
	f := &fixture{t: t, ctx: t.Context(), scenario: scenario, src: pixels(true)}
	dir := t.TempDir()
	t.Setenv("LDOS_DARKROOM_DIR", filepath.Join(dir, "darkroom-copies"))
	f.dir = filepath.Join(dir, "gallery")
	check(t, os.Mkdir(f.dir, 0700))
	db, e := store.Open(filepath.Join(dir, "store.db"))
	check(t, e)
	t.Cleanup(func() { db.Close() })
	settings := config.Settings{SettingsDir: dir}
	d, e := datasets.New(f.ctx, datasets.Dependencies{Store: db, Settings: settings})
	check(t, e)
	t.Cleanup(func() { d.Stop() })
	g, e := gallerycatalog.New(f.ctx, gallerycatalog.Dependencies{Store: db, Settings: settings})
	check(t, e)
	t.Cleanup(func() { g.Stop() })
	created, e := d.Create(f.ctx, datasets.CreateOptions{Name: "private_dataset_name"})
	check(t, e)
	f.id = aigateway.Text(created["dataset_id"])
	check(t, db.WriteTransaction(f.ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec(`INSERT INTO gallery_sources(id,kind,display_name,root_path,canonical_root_key,created_at,updated_at) VALUES('src','imported','test',?,?,1,1)`, f.dir, f.dir)
		if e != nil {
			return e
		}
		_, e = tx.Exec(`INSERT INTO gallery_directories(id,source_id,relative_path,name,sort_key,created_at,updated_at) VALUES('dir','src','','folder','',1,1)`)
		if e != nil {
			return e
		}
		_, e = tx.Exec(`INSERT INTO dataset_roots(id,dataset_id,source_id,directory_id,relative_path,origin,created_at) VALUES('root',?,'src','dir','','library',1)`, f.id)
		if e != nil {
			return e
		}
		for _, a := range []string{"a", "b", "c"} {
			name := "private-file-" + a + ".png"
			p := filepath.Join(f.dir, name)
			if e = os.WriteFile(p, f.src, 0600); e != nil {
				return e
			}
			st, _ := os.Stat(p)
			_, e = tx.Exec(`INSERT INTO gallery_assets(id,source_id,directory_id,relative_path,name,extension,sort_key,size_bytes,modified_ns,format,width,height,created_at,updated_at) VALUES(?,'src','dir',?,?,'png',?,?,?,'png',120,100,1,1)`, a, name, name, a, len(f.src), st.ModTime().UnixNano())
			if e != nil {
				return e
			}
		}
		return nil
	}))
	other, e := d.Create(f.ctx, datasets.CreateOptions{Name: "other"})
	check(t, e)
	f.other = aigateway.Text(other["dataset_id"])
	check(t, db.WriteTransaction(f.ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec(`INSERT INTO dataset_roots(id,dataset_id,source_id,directory_id,relative_path,origin,created_at) VALUES('other-root',?,'src','dir','','library',1)`, f.other)
		return e
	}))
	f.started = make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := f.calls.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		if r.URL.Path != "/v1/images/edits" || !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data;") || !bytes.Contains(body, []byte("repair")) {
			t.Errorf("unexpected edit request %s", r.URL)
		}
		for _, v := range []string{"private-file-", "private_dataset_name", f.id, f.dir} {
			if bytes.Contains(body, []byte(v)) {
				t.Error("private catalog metadata sent to image service")
			}
		}
		w.Header().Set("Content-Type", "application/json")
		switch scenario {
		case "retry_quota":
			if call > 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				fmt.Fprint(w, `{"error":{"message":"quota"}}`)
				return
			}

		case "stop":
			f.started <- struct{}{}
			select {
			case <-r.Context().Done():
			case <-time.After(time.Second * 4):
				t.Error("cancel did not reach provider")
			}
			return
		case "quota":
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"message":"quota"}}`)
			return
		}
		fmt.Fprintf(w, `{"data":[{"b64_json":%q}]}`, base64.StdEncoding.EncodeToString(pixels(false)))
	}))
	t.Cleanup(srv.Close)
	gw := aigateway.New(db, dir, 1)
	t.Cleanup(gw.Close)
	f.edit, e = gw.SaveService(f.ctx, aigateway.ServiceConfig{Template: "compatible", Capability: "image_edit", Name: "edits", BaseURL: srv.URL, Model: "test-model", Default: true})
	check(t, e)
	f.Service = New(gw, d.ImageLibrary(g), d)
	t.Cleanup(func() { check(t, f.Stop(context.Background())) })
	return f
}
func (f *fixture) input() Batch {
	mask := imageedit.Selection{Strokes: []imageedit.Stroke{imageedit.Rect(.60, .65, .30, .20)}, Feather: 2}
	return Batch{RequestID: uuid.NewString(), ProviderID: f.edit.ID, ProviderRevision: f.edit.Revision, Prompt: "repair", MaxRounds: 1, MaxRequests: 1, Items: []EditTarget{{Target: f.target("a"), Mode: "local", Selection: &mask}}}
}
func (f *fixture) finish(b Batch) (Progress, error) {
	work, e := f.submit(f.ctx, f.id, b)
	if e != nil {
		return Progress{}, e
	}
	select {
	case <-work.done:
	case <-time.After(5 * time.Second):
		f.t.Fatal("run timeout")
	}
	return work.snapshot(), nil
}
func TestPrivateCandidateLifecycleAndReplay(t *testing.T) {
	f := newFixture(t, "ok")
	input := f.input()
	out, e := f.finish(input)
	check(t, e)
	if len(out.Items) != 1 || out.Items[0].VersionID == "" {
		t.Fatal(out)
	}
	v := out.Items[0].VersionID
	if _, e = f.finish(input); e == nil || f.calls.Load() != 1 {
		t.Fatal("replayed a paid request", e)
	}
	rows, e := f.Library.List(f.ctx, f.id, "")
	check(t, e)
	b, _ := json.Marshal(rows)
	if len(rows) != 1 || !bytes.Contains(b, []byte(`"outside_verified":true`)) || bytes.Contains(b, []byte("attempt_id")) || bytes.Contains(b, []byte("base_sha256")) {
		t.Fatalf("invalid public projection %s", b)
	}
	for _, id := range []string{f.id, f.other} {
		_, raw, e := f.Library.Read(f.ctx, id, "a", "")
		check(t, e)
		if !bytes.Equal(raw, f.src) {
			t.Error("changed head before review")
		}
	}
	if _, _, e := f.Library.Read(f.ctx, f.other, "a", v); e == nil {
		t.Error("version was accessible across datasets")
	}
	d := datasetimages.Decision{AssetID: "a", VersionID: v, AcknowledgeRisk: true}
	check(t, f.Library.Decide(f.ctx, f.id, "adopt", []datasetimages.Decision{d}))
	snap, raw, e := f.Library.Read(f.ctx, f.id, "a", "")
	check(t, e)
	if snap.VersionID != v || bytes.Equal(raw, f.src) {
		t.Fatal("missing private version")
	}
	input.RequestID = uuid.NewString()
	if status, e := f.finish(input); e != nil || status.Items[0].Issue != datasetimages.ErrConflict.Error() || f.calls.Load() != 1 {
		t.Fatal("stale edit escaped", e)
	}
	_, raw, e = f.Library.Read(f.ctx, f.other, "a", "")
	check(t, e)
	if !bytes.Equal(raw, f.src) {
		t.Fatal("changed other dataset")
	}
	if e := f.Library.Decide(f.ctx, f.id, "restore", []datasetimages.Decision{{AssetID: "a"}}); !errors.Is(e, datasetimages.ErrConflict) {
		t.Fatal("stale restore", e)
	}
	d.Revision = snap.Revision
	check(t, f.Library.Decide(f.ctx, f.id, "undo", []datasetimages.Decision{d}))
	snap, raw, e = f.Library.Read(f.ctx, f.id, "a", "")
	check(t, e)
	if snap.VersionID != "" || !bytes.Equal(raw, f.src) {
		t.Fatal("undo did not restore original")
	}
	original, e := os.ReadFile(filepath.Join(f.dir, "private-file-a.png"))
	check(t, e)
	if !bytes.Equal(original, f.src) {
		t.Fatal("source changed")
	}
}
func TestHardBlocksAndSoftRisk(t *testing.T) {
	f := newFixture(t, "ok")
	base, _, e := f.Library.Read(f.ctx, f.id, "a", "")
	check(t, e)
	for _, detail := range []datasetimages.Row{{"vision_pending": true}, {"selection": f.input().Items[0].Selection, "quality": datasetimages.Row{"outside_verified": false}}, {"selection": f.input().Items[0].Selection}, {"quality": datasetimages.Row{"warnings": []string{"edge_seam"}}}} {
		detail["requested"] = datasetimages.Row{"path": "not-public"}
		detail["provider"] = datasetimages.Row{"endpoint": "not-public"}
		id, e := f.Library.Add(f.ctx, datasetimages.Candidate{DatasetID: f.id, Base: base, PNG: pixels(false), Risk: true, Detail: detail})
		check(t, e)
		d := datasetimages.Decision{AssetID: "a", VersionID: id}
		if e := f.Library.Decide(f.ctx, f.id, "adopt", []datasetimages.Decision{d}); !errors.Is(e, datasetimages.ErrRisk) {
			t.Fatal(e)
		}
		d.AcknowledgeRisk = true
		e = f.Library.Decide(f.ctx, f.id, "adopt", []datasetimages.Decision{d})
		if detail["vision_pending"] != nil || detail["selection"] != nil {
			if !errors.Is(e, datasetimages.ErrRisk) {
				t.Fatal("ack bypassed hard block", e)
			}
		} else {
			check(t, e)
		}
	}
	rows, e := f.Library.List(f.ctx, f.id, "a")
	check(t, e)
	raw, _ := json.Marshal(rows)
	if bytes.Contains(raw, []byte("not-public")) || !bytes.Contains(raw, []byte("unverified_mask")) || !bytes.Contains(raw, []byte("incomplete_review")) {
		t.Fatalf("unexpected projection %s", raw)
	}
}
func TestCancellationDuplicateGuardAndNoRetry(t *testing.T) {
	f := newFixture(t, "stop")
	input := f.input()
	work, e := f.submit(f.ctx, f.id, input)
	check(t, e)
	select {
	case <-f.started:
	case <-work.done:
		t.Fatal(work.snapshot())
	case <-time.After(time.Second * 5):
		t.Fatal("no edit request")
	}
	if _, e := f.finish(f.input()); e == nil {
		t.Fatal("concurrent submit accepted")
	}
	check(t, f.CancelDataset(f.ctx, f.id))
	<-work.done
	if p := work.snapshot(); p.State != "stopped" || p.Items[0].Issue != "cancelled" || !p.Items[0].Uncertain {
		t.Fatalf("lost the outcome of an in-flight cancellation: %+v", p)
	}
	if f.calls.Load() != 1 {
		t.Fatal("duplicate outgoing calls")
	}
	rows, e := f.Library.List(f.ctx, f.id, "")
	check(t, e)
	if len(rows) != 0 {
		t.Fatal("cancelled result published")
	}
	if _, e = f.finish(input); e == nil || f.calls.Load() != 1 {
		t.Fatal("uncertain charge replayed")
	}
}
func TestPaidEditFailureDisposition(t *testing.T) {
	f := newFixture(t, "ok")
	for _, tc := range []struct {
		code               string
		status             int
		body               string
		uncertain, partial bool
	}{
		{"quota", 429, `{"error":{"code":"insufficient_quota"}}`, false, false},
		{"authentication", 401, `{}`, false, false},
		{"model_unavailable", 404, `{"error":{"code":"model_not_found"}}`, false, false},
		{"upstream_error", 503, `{}`, true, false},
		{"encoding_rejected", 415, `{}`, true, false},
		{"parameter_rejected", 422, `{"error":{"param":"mask"}}`, true, false},
		{"invalid_response", 200, `{`, true, false},
		{"download_failed", 200, "", true, false},
		{"download_failed", 200, "", true, true},
		{"refused", 400, `{"error":{"code":"content_policy_violation"}}`, false, false},
		{"refused", 200, `{"choices":[{"message":{"refusal":"no"}}]}`, false, false},
	} {
		t.Run(tc.code, func(t *testing.T) {
			var posts, downloads atomic.Int32
			relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/result" {
					downloads.Add(1)
					w.WriteHeader(503)
					return
				}
				if posts.Add(1) > 1 {
					w.Write(pixels(false))
					return
				}
				w.WriteHeader(tc.status)
				if tc.code == "download_failed" {
					fmt.Fprintf(w, `{"data":[{"url":"http://%s/result"}`, r.Host)
					if tc.partial {
						fmt.Fprintf(w, `,{"b64_json":%q}`, base64.StdEncoding.EncodeToString(pixels(false)))
					}
					fmt.Fprint(w, `]}`)
					return
				}
				fmt.Fprint(w, tc.body)
			}))
			defer relay.Close()
			p, err := f.Gateway.SaveService(f.ctx, aigateway.ServiceConfig{Template: "compatible", Capability: "image_edit", Name: "edits", BaseURL: relay.URL, Model: "test-model"})
			check(t, err)
			b := f.input()
			b.ProviderID, b.ProviderRevision = p.ID, p.Revision
			b.Items = append(b.Items, EditTarget{Target: f.target("b"), Mode: "whole"})
			b.MaxRequests = 2
			out, err := f.finish(b)
			check(t, err)
			first, second := out.Items[0], out.Items[1]
			if first.Issue != tc.code || first.Uncertain != tc.uncertain || first.Requests != 1 || (first.VersionID != "") != tc.partial {
				t.Fatal(out)
			}
			if tc.partial && first.State != "risk" || !tc.partial && first.State != "failed" {
				t.Fatal(out)
			}
			if tc.code == "refused" {
				if out.State != "complete" || second.VersionID == "" || posts.Load() != 2 || out.Requests != 2 {
					t.Fatal("item refusal stopped another image or caused a retry", out, posts.Load())
				}
			} else if out.State != "stopped" || second.State != "stopped" || second.Requests != 0 || posts.Load() != 1 || out.Requests != 1 {
				t.Fatal("paid request continued after failure", out, posts.Load())
			}
			if tc.code == "download_failed" && downloads.Load() != 1 {
				t.Fatal("retried result download", downloads.Load())
			}
		})
	}
}

func TestHTTPValidationAndPrivateMedia(t *testing.T) {
	f := newFixture(t, "quota")
	mux := http.NewServeMux()
	f.Register(mux)
	send := func(method, path, body string, want int) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/datasets/"+f.id+path, strings.NewReader(body)))
		if w.Code != want {
			t.Fatalf("%s got %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	send("POST", "/image-edits", `{"scope":{"dataset_id":"other"},"edit":{"action":"locate"}}`, 422)
	send("POST", "/image-edits", `{"asset_id":"a"} {}`, 422)
	send("POST", "/image-edits/preview", "{}", 405)
	if !bytes.Equal(send("GET", "/assets/a/content", "", 200), f.src) {
		t.Fatal("wrong original")
	}
	send("GET", "/assets/b/thumbnail?rev=99", "", 409)
	input := f.input()
	input.Prompt = "请修复选区。密钥：test-only"
	if _, e := f.finish(input); e == nil || f.calls.Load() != 0 {
		t.Fatal("credential in prompt was not blocked locally")
	} else if failure, ok := e.(*aigateway.Failure); !ok || failure.Parameter != "private_input" {
		t.Fatal("missing actionable credential warning", e)
	}
	input = f.input()
	input.ProviderRevision++
	if _, e := f.finish(input); e == nil {
		t.Fatal("stale provider")
	}
	input = f.input()
	input.Items[0].ContentVersion++
	if status, e := f.finish(input); e != nil || status.Items[0].State != "failed" || f.calls.Load() != 0 {
		t.Fatal("stale content")
	}
	input = f.input()
	if status, e := f.finish(input); e != nil || status.Items[0].State != "failed" || f.calls.Load() != 1 {
		t.Fatal("retry or fallback after quota error")
	}
}
