package aigateway

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"ldos/backend/internal/store"
)

func pngData() []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 8, 4)))
	return buf.Bytes()
}
func check(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func testProfile(protocol string) Profile {
	p := Profile{Name: "testing", Model: "alias-vip", BaseURL: "https://relay.example", Protocol: protocol, Auth: "none"}
	switch protocol {
	case Edits, Generations, Router, Responses:
		p.Preset = "gpt-image-2.6-flare"
		if protocol == Responses {
			p.ToolModel = p.Preset
		}
	case Chat, Gemini, Interactions:
		p.Preset = "gemini-nano-banana-3"
	case Ark, BytePlus:
		p.Preset = "seedream-5.5"
	case Async:
		p.Path = "/submit"
		p.Poll = &Poll{Path: "/tasks/{id}", ID: "data.task_id", Status: "state", Success: "done,finished", Failed: "failed", Result: "output.images", Interval: 1}
	}
	_ = p.Validate(1)
	return p
}
func TestEditContracts(t *testing.T) {
	for protocol, part := range map[string]string{Edits: "/v1/images/edits", Generations: "/v1/images/generations", Chat: "/v1/chat/completions", Responses: "/v1/responses", Gemini: "/v1beta/models/alias-vip:generateContent", Interactions: "/v1beta/interactions", Ark: "/api/v3/images/generations", BytePlus: "/api/v3/images/generations", Router: "/api/v1/images", Async: "/submit"} {
		t.Run(protocol, func(t *testing.T) {
			p := testProfile(protocol)
			check(t, p.Validate(1))
			b := pngData()
			p.Parameters = Object{"seed": 0, "x_option": false}
			input := Input{Role: "edit", Images: [][]byte{b, b}, Prompt: "never-log-me", MaskMode: p.MaskMode()}
			if p.MaskMode() != "local" {
				input.Mask = b
			}
			r, e := p.Build(input)
			check(t, e)
			if r.Endpoint != p.BaseURL+part {
				t.Fatal(r.Endpoint)
			}
			summary := stringify(r.parameters)
			if strings.Contains(summary, "never-log-me") || strings.Contains(summary, "iVBOR") || !strings.Contains(summary, `"seed":0`) || !strings.Contains(summary, `"x_option":false`) {
				t.Fatal(summary)
			}
			payload, ct, e := r.encode()
			check(t, e)
			if p.Encoding == "multipart" {
				req := httptest.NewRequest("POST", r.Endpoint, bytes.NewReader(payload))
				req.Header.Set("Content-Type", ct)
				check(t, req.ParseMultipartForm(1<<20))
				if len(req.MultipartForm.File["image[]"]) != 2 || req.FormValue("seed") != "0" || req.FormValue("store") != "false" || len(req.MultipartForm.File["mask"]) != 1 {
					t.Fatal(req.MultipartForm)
				}
				p.Encoding = "json"
				r, e = p.Build(input)
				check(t, e)
				payload, _, e = r.encode()
				check(t, e)
			}
			var wire Object
			check(t, json.Unmarshal(payload, &wire))
			if bytes.Count(payload, []byte("iVBOR")) < 2 {
				t.Fatal("lost source or reference image")
			}
			if protocol != Gemini && wire["model"] != p.Model {
				t.Fatal("alias lost")
			}
			switch protocol {
			case Edits:
				if lookup(wire, "images.1.image_url") == nil || lookup(wire, "mask.image_url") == nil {
					t.Fatal(wire)
				}
			case Responses:
				if lookup(wire, "tools.0.action") != "edit" || lookup(wire, "tools.0.input_image_mask.image_url") == nil || wire["store"] != false {
					t.Fatal(wire)
				}
			case Chat:
				if lookup(wire, "messages.0.content.1.image_url.url") == nil || wire["modalities"] == nil {
					t.Fatal(wire)
				}
			case Interactions:
				if lookup(wire, "input.1.annotations.0.reference_type") != "mask" || lookup(wire, "response_format.image_size") != "1K" || lookup(wire, "generation_config.thinking_level") != "medium" {
					t.Fatal(wire)
				}
			case Gemini:
				if lookup(wire, "generationConfig.imageConfig.imageSize") != "1K" || lookup(wire, "contents.0.parts.1.inlineData.data") == nil {
					t.Fatal(wire)
				}
			case Ark, BytePlus:
				if wire["watermark"] != false || wire["stream"] != nil || wire["layer_decomposition"] != false || len(array(wire["image"])) != 2 {
					t.Fatal(wire)
				}
			case Router:
				if lookup(wire, "input_references.1.image_url.url") == nil || lookup(wire, "provider.allow_fallbacks") != false {
					t.Fatal(wire)
				}
			}
		})
	}
}
func TestErrorsAndConstraints(t *testing.T) {
	for _, o := range []Object{{"size": "1120x1100"}, {"size": "3840x3840"}, {"quality": "mid"}, {"complexity": "wrong"}, {"n": 1.75}, {"partial_images": 2}, {"output_compression": 0}, {"input_fidelity": "high"}, {"mask": "override"}, {"model": "backup"}, {"extension": Object{"image_url": "http://x"}}, {"auth": "evil"}, {"tools": []any{}}, {"markup": true}} {
		p := testProfile(Edits)
		p.Parameters = o
		if _, e := p.ParametersFor("edit", 1); e == nil {
			t.Errorf("accepted %v", o)
		}
	}
	if _, e := testProfile(Edits).ParametersFor("edit", 0); e == nil {
		t.Error("text generation fallback")
	}
	p := testProfile(Interactions)
	p.Parameters = Object{"image_size": "1024x768", "aspect_ratio": "4:3"}
	if _, e := p.ParametersFor("edit", 1); e == nil {
		t.Error("accepted dimensions with ratio")
	}
	for _, raw := range []string{"http://10.0.0.1", "http://example.org", "https://foo:secret@host", "https://server.example?key=oops", "http://localhost:5555", "https://127.0.0.2"} {
		p := testProfile(Edits)
		p.BaseURL = raw
		if p.Validate(5555) == nil {
			t.Error(raw)
		}
	}
	if f := classify(400, []byte(`{"error":{"message":"Unknown argument: watermark"}}`), "", Object{"watermark": false}); f.Parameter != "watermark" {
		t.Error(f)
	}
	if f := classify(429, nil, "17", nil); f.RetryAfter != "17" || f.Code != "rate_limited" {
		t.Error(f)
	}
	if f := classify(401, []byte("bad key abc123"), "", nil); strings.Contains(stringify(f), "abc") || f.Code != "authentication" {
		t.Error(f)
	}
}
func TestFormatsAndTools(t *testing.T) {
	g := New(nil, "", 1)
	p := testProfile(Edits)
	b := pngData()
	s := base64.StdEncoding.EncodeToString(b)
	for _, raw := range []string{`{"data":[{"b64_json":"%s"}]}`, `{"output":[{"type":"image_generation_call","result":"%s"}]}`, `{"steps":[{"type":"model_output","content":[{"type":"image","data":"%s"}]}]}`, `{"candidates":[{"content":{"parts":[{"inlineData":{"data":"%s"}}]}}]}`, `{"choices":[{"message":{"images":[{"image_url":{"url":"data:image/png;base64,%s"}}]}}]}`, `![edited](data:image/png;base64,%s)`, "data: {\"type\":\"image_edit.partial_image\",\"b64_json\":\"ignore\"}\n\ndata: {\"type\":\"image_edit.completed\",\"b64_json\":\"%s\"}\n\ndata: [DONE]\n"} {
		r, e := g.decode(t.Context(), p, "edit", []byte(fmt.Sprintf(raw, s)), "application/json", "")
		check(t, e)
		if len(r.Images) != 1 || !bytes.Equal(r.Images[0], b) {
			t.Error(raw)
		}

	}
	_, e := g.decode(t.Context(), p, "edit", b, "image/png", "")
	check(t, e)
	for _, raw := range []string{`{}`, `{"data":[{"b64_json":"bogus"}]}`, `{"choices":[{"message":{"refusal":"no"}}]}`, `{"text":"hello"}`, `{"data":[{"url":"http://127.0.0.1:5555/foo"}]}`} {
		if _, e := g.decode(t.Context(), p, "edit", []byte(raw), "application/json", ""); e == nil {
			t.Error(raw)
		}
	}
	for _, pair := range []struct{ protocol, raw string }{{Responses, `{"output":[{"type":"function_call","name":"stats","arguments":"{}"}]}`}, {Chat, `{"choices":[{"message":{"tool_calls":[{"function":{"name":"stats","arguments":"{}"}}]}}]}`}} {
		p = testProfile(pair.protocol)
		r, e := p.Build(Input{Role: "text", Prompt: "stats"})
		check(t, e)
		if r.Body["tools"] != nil {
			t.Fatal("generic tool definitions leaked into a text request")
		}
		if _, e := p.Build(Input{Role: "text", Prompt: "stats", Images: [][]byte{{1}}}); e == nil {
			t.Fatal("text accepted pixels")
		}
		if _, e := g.decode(t.Context(), p, "text", []byte(pair.raw), "application/json", ""); e == nil {
			t.Fatal("accepted a tool call")
		}
	}
}
func TestJournalPollAndSecretIsolation(t *testing.T) {
	var posted, leaked, gets atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/image" {
			if r.Header.Get("Authorization") != "" {
				leaked.Add(1)
			}
			_, _ = w.Write(pngData())
			return
		}
		if r.Header.Get("Authorization") != "Bearer fake-local-test-key" {
			http.Error(w, "invalid", 401)
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"data":[{"id":"one"}]}`)
		case "/submit":
			posted.Add(1)
			io.WriteString(w, `{"data":{"task_id":"job_1"}}`)
		case "/tasks/job_1":
			gets.Add(1)
			fmt.Fprintf(w, `{"state":"done","output":{"images":["%s/image"]}}`, srv.URL)
		case "/redirect":
			http.Redirect(w, r, "/image", 307)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	db, e := store.Open(filepath.Join(t.TempDir(), "test.db"))
	check(t, e)
	defer db.Close()
	dir := t.TempDir()
	g := New(db, dir, 1)
	p := testProfile(Async)
	p.Auth = "bearer"
	p.Roles = []string{"edit"}
	p.BaseURL = srv.URL
	ctx := context.Background()
	p, e = g.Save(ctx, Update{Profile: p, Key: "fake-local-test-key"})
	check(t, e)
	if !p.HasKey || strings.Contains(stringify(p), "fake-local") {
		t.Fatal("secret leak")
	}
	st, e := os.Stat(filepath.Join(dir, "ai-credentials", p.secretID))
	check(t, e)
	if st.Mode().Perm()&0077 != 0 {
		t.Fatal(st.Mode())
	}
	models, e := g.Discover(ctx, p)
	check(t, e)
	if len(models) != 1 || len(p.Capabilities) != 0 {
		t.Fatal(p)
	}
	req, e := p.Build(Input{Role: "edit", Prompt: "edit", Images: [][]byte{pngData()}})
	check(t, e)
	var id string
	r, e := g.Do(ctx, p, req, func(s string) error { id = s; return nil })
	check(t, e)
	if len(r.Images) != 1 || id != "job_1" {
		t.Fatal("no result")
	}
	if posted.Load() != 1 || gets.Load() != 1 || leaked.Load() != 0 {
		t.Error("replayed or forwarded credentials")
	}
	req.Endpoint = srv.URL + "/redirect"
	_, e = g.Do(ctx, p, req, nil)
	if e == nil || leaked.Load() != 0 {
		t.Error("followed a redirect")
	}
	// Old libraries may have recorded capabilities. They apply only to that revision.
	check(t, db.WriteTransaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO ai_capabilities(provider_id,revision,parameter,state,updated_at) VALUES(?,?,'mask','verified',?)", p.ID, p.Revision, stamp())
		return err
	}))
	prev, e := g.Get(ctx, p.ID)
	check(t, e)
	if prev.Capabilities["mask"] != "verified" {
		t.Fatal("lost legacy capability")
	}
	newp, e := g.Save(ctx, Update{Profile: p})
	check(t, e)
	if len(newp.Capabilities) != 0 {
		t.Error("revision reused observations")
	}
	if _, e = g.Save(ctx, Update{Profile: p}); e == nil {
		t.Error("stale config")
	}
	newp.BaseURL = "https://other.example"
	if _, e = g.Save(ctx, Update{Profile: newp}); e == nil {
		t.Error("moved key across origin")
	}
	check(t, g.Delete(ctx, newp.ID, newp.Revision))
}
func TestDraftDiscoveryWithoutPersistingUnverifiedSettings(t *testing.T) {
	db, e := store.Open(filepath.Join(t.TempDir(), "db"))
	check(t, e)
	defer db.Close()
	home := t.TempDir()
	gateway := New(db, home, 1)
	var requests atomic.Int32
	list := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "GET" || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer draft-key" {
			t.Errorf("wrong discovery request")
		}
		io.WriteString(w, `{"data":[{"id":"alias"},{"id":"alias"}]}`)
	}))
	defer list.Close()
	p := Profile{Name: "unsaved", Protocol: Chat, BaseURL: list.URL, Auth: "bearer"}
	ids, e := gateway.DiscoverDraft(t.Context(), Update{Profile: p, Key: "draft-key"})
	check(t, e)
	if len(ids) != 1 || ids[0] != "alias" || requests.Load() != 1 {
		t.Fatal(ids)
	}
	rows, e := gateway.List(t.Context())
	check(t, e)
	if len(rows) != 0 {
		t.Fatal("persisted draft")
	}
	files, e := os.ReadDir(home)
	check(t, e)
	if len(files) != 0 {
		t.Fatal("draft credential persisted")
	}
	p.Model = ids[0]
	saved, e := gateway.Save(t.Context(), Update{Profile: p, Key: "draft-key"})
	check(t, e)
	_, e = gateway.DiscoverDraft(t.Context(), Update{Profile: saved})
	check(t, e)
	saved.BaseURL = list.URL + "/other"
	if _, e = gateway.DiscoverDraft(t.Context(), Update{Profile: saved}); e == nil || requests.Load() != 2 {
		t.Fatalf("changed draft reused saved key: %v", e)
	}
}

func TestOfficialOpenAIBaseNormalizationAndTrustBoundary(t *testing.T) {
	g := loginGateway(t)
	ctx := t.Context()
	for _, tc := range []struct{ raw, want string }{
		{"https://API.OpenAI.COM:443/v1/", openAIResource},
		{"HTTPS://api.openai.com:443", openAIBase},
		{"https://API.openai.com/", openAIBase},
	} {
		p, err := g.Save(ctx, Update{Profile: Profile{Name: "official", Model: "writer", Protocol: Responses, BaseURL: tc.raw}, Key: "fixture-key"})
		check(t, err)
		if p.Storage != "keyring" || p.BaseURL != tc.want || !p.directResponses(TextCapability) || p.Endpoint("") != openAIResource+"/responses" {
			t.Fatalf("official address %s did not use the direct keyring channel: %+v", tc.raw, p.info())
		}
		// Simulate a profile stored before canonicalization. Re-saving the
		// equivalent origin must not require a second copy of the credential.
		check(t, g.db.WriteTransaction(ctx, func(tx *sql.Tx) error {
			_, err := tx.Exec(`UPDATE ai_providers SET profile_json=json_set(profile_json,'$.base_url',?) WHERE id=?`, tc.raw, p.ID)
			return err
		}))
		p, err = g.Save(ctx, Update{Profile: p})
		check(t, err)
		if key, err := g.key(ctx, p); err != nil || key != "fixture-key" {
			t.Fatal("key lost on equivalent origin", err)
		}
		p.BaseURL = "https://api.openai.com:8443/v1"
		if _, err := g.Save(ctx, Update{Profile: p}); err == nil {
			t.Fatal("key followed an origin change")
		}
	}
	if _, err := os.Stat(g.directory); !os.IsNotExist(err) {
		t.Fatal("official credentials reached the file store", err)
	}
	for _, raw := range []string{
		"http://api.openai.com:443", "https://api.openai.com:8443", "https://api.openai.com.example/v1",
		"https://api.openai.com./v1", "https://x@api.openai.com/v1", "https://api.openai.com@elsewhere.test",
		"https://api.openai.com/V1", "https://api.openai.com/v1/other", "https://api.openai.com/v1?x",
		"https://api.openai.com/v1#x", "https://api.openai.com/%761", "https://api.openai.com//v1",
	} {
		p := Profile{Protocol: Responses, BaseURL: raw, Auth: "bearer"}
		if p.OfficialOpenAI() || p.directResponses(TextCapability) {
			t.Fatalf("trusted non-official base %s", raw)
		}
	}
}

func TestLegacyEditCapabilityOutlivesDefaultAssignment(t *testing.T) {
	for _, protocol := range []string{Chat, Responses} {
		t.Run(protocol, func(t *testing.T) {
			g := loginGateway(t)
			ctx := t.Context()
			legacy, err := g.Save(ctx, Update{Profile: Profile{Name: "dual", Model: "test-vision", ToolModel: "image", BaseURL: "http://localhost:11434", Auth: "none", Protocol: protocol, Roles: []string{"agent", "edit"}}})
			check(t, err)
			check(t, g.db.WriteTransaction(ctx, func(tx *sql.Tx) error {
				_, err := tx.Exec(`UPDATE ai_providers SET profile_json=json_remove(profile_json,'$.legacy_edit','$.roles') WHERE id=?`, legacy.ID)
				return err
			}))
			other, err := g.SaveService(ctx, ServiceConfig{Name: "other", Model: "editor", Template: "compatible", Capability: ImageCapability, BaseURL: "http://localhost:11435", Default: protocol == Responses})
			check(t, err)
			if protocol == Chat {
				_, err = g.SetDefault(ctx, ImageCapability, other.ID, other.Revision)
				check(t, err)
			}
			checkDual := func(revision int) {
				t.Helper()
				p, err := g.WorkbenchProfile(ctx, ImageCapability, legacy.ID, revision)
				check(t, err)
				if !slices.Equal(p.info().Capabilities, []string{TextCapability, ImageCapability}) || !slices.Equal(p.info().Defaults, []string{TextCapability}) || !p.CanObserve() {
					t.Fatal(p.info())
				}
				current, err := g.Role(ctx, "edit")
				check(t, err)
				if current.ID != other.ID {
					t.Fatal("profile round trip displaced a different editor")
				}
			}
			checkDual(legacy.Revision)
			edited, err := g.SaveService(ctx, ServiceConfig{ID: legacy.ID, Revision: legacy.Revision, Name: "renamed", Model: legacy.Model, Template: "existing", Capability: ImageCapability, BaseURL: legacy.BaseURL})
			check(t, err)
			checkDual(edited.Revision)
			restored, err := g.SetDefault(ctx, ImageCapability, legacy.ID, edited.Revision)
			check(t, err)
			if !slices.Equal(restored.Defaults, []string{TextCapability, ImageCapability}) {
				t.Fatal(restored)
			}
			text, err := g.Save(ctx, Update{Profile: Profile{Name: "text", Model: "writer", Protocol: protocol, BaseURL: legacy.BaseURL, Auth: "none"}})
			check(t, err)
			if _, err := g.WorkbenchProfile(ctx, ImageCapability, text.ID, text.Revision); err == nil {
				t.Fatal("unrelated text-only profile gained editing capability")
			}
		})
	}
}

func TestServiceAddressChangeDoesNotMoveCredentials(t *testing.T) {
	g := loginGateway(t)
	ctx := t.Context()
	t.Setenv("LDOS_AI_LEGACY", "fixture-key")
	p, err := g.Save(ctx, Update{Profile: Profile{BaseURL: "https://one.example", Protocol: Chat, Name: "old", Model: "test", Auth: "bearer", Env: "LDOS_AI_LEGACY"}})
	check(t, err)
	config := ServiceConfig{ID: p.ID, Revision: p.Revision, Template: "existing", Capability: TextCapability, Model: p.Model, Name: p.Name, BaseURL: "https://two.example"}
	_, err = g.SaveService(ctx, config)
	if f, ok := err.(*Failure); !ok || f.Parameter != "reenter_key" {
		t.Fatal(err)
	}
	_, err = g.DiscoverService(ctx, config)
	if f, ok := err.(*Failure); !ok || f.Parameter != "reenter_key" {
		t.Fatal(err)
	}
	config.Key = "updated-key"
	updated, err := g.SaveService(ctx, config)
	check(t, err)
	changed, err := g.Get(ctx, updated.ID)
	check(t, err)
	key, err := g.key(ctx, changed)
	check(t, err)
	if changed.Env != "" || key != config.Key {
		t.Fatal("credential not replaced")
	}
	config = ServiceConfig{Template: "compatible", Capability: TextCapability, Name: "local", BaseURL: "http://localhost:11434", Model: "test"}
	local, err := g.SaveService(ctx, config)
	check(t, err)
	config.ID, config.Revision, config.BaseURL = local.ID, local.Revision, "https://remote.example"
	_, err = g.SaveService(ctx, config)
	if f, ok := err.(*Failure); !ok || f.Code != "key_missing" {
		t.Fatal(err)
	}
}
