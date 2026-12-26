package aiworkbench

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"ldos/backend/internal/aigateway"
	"ldos/backend/internal/apijson"
	"ldos/backend/internal/store"
)

func workbench(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	db, e := store.Open(filepath.Join(dir, "db.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	g := aigateway.New(db, dir, 1)
	t.Cleanup(func() { g.Close(); _ = db.Close() })
	return &Service{DB: db, Gateway: g}
}
func TestTextPreferencesAndPinnedProvider(t *testing.T) {
	s := workbench(t)
	ctx := t.Context()
	pref, err := s.SavePreference(ctx, Preference{Instruction: "Use concise English"})
	if err != nil {
		t.Fatal(err)
	}
	var count atomic.Int32
	requests := make(chan string, 20)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		requests <- string(b)
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("wrong endpoint %s", r.URL)
		}
		if bytes.Contains(b, []byte("blocked-model")) {
			w.WriteHeader(429)
			fmt.Fprint(w, `{"error":{"code":"rate_limit"}}`)
			return
		}
		if bytes.Contains(b, []byte(`"stream":false`)) || bytes.Contains(b, []byte("json-model")) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"content":"ready"},"finish_reason":"stop"}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: "+`{"choices":[{"delta":{"content":"rea"}}]}`+"\n\n"+"data: "+`{"choices":[{"delta":{"content":"dy"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	for _, tc := range []struct {
		kind, model string
		stream      bool
	}{{"compatible", "stream-model", true}, {"ollama", "local-model", true}, {"lm_studio", "json-model", true}, {"compatible", "nonstream", false}} {
		p, err := s.Gateway.SaveService(ctx, aigateway.ServiceConfig{Template: tc.kind, Name: tc.kind, Capability: "text", Model: tc.model, BaseURL: server.URL + "/v1", Default: true, Stream: &tc.stream})
		if err != nil {
			t.Fatal(err)
		}
		for _, include := range []bool{true, false} {
			var deltas string
			req := TextRequest{ProviderID: p.ID, ProviderRevision: p.Revision, Instructions: "Do this task.", Input: "a short description", IncludePreferences: include}
			got, err := s.CompleteText(ctx, req, func(piece string) { deltas += piece })
			if err != nil || got != "ready" {
				t.Fatalf("%s: %q %v", tc.kind, got, err)
			}
			if tc.stream && tc.model != "json-model" && deltas != got {
				t.Fatalf("%s lost progress: %q", tc.kind, deltas)
			}
			raw := <-requests
			if strings.Contains(raw, pref.Instruction) != include || !strings.Contains(raw, req.Instructions) || !strings.Contains(raw, req.Input) || strings.Contains(raw, pref.ID) || strings.Contains(raw, "data:image") || strings.Contains(raw, "tools") || strings.Contains(raw, "asset_id") {
				t.Fatal(raw)
			}
		}
	}
	p, err := s.Gateway.SaveService(ctx, aigateway.ServiceConfig{Template: "compatible", Name: "quota", Capability: "text", Model: "blocked-model", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	for _, revision := range []int{0, p.Revision + 1, p.Revision} {
		_, err = s.CompleteText(ctx, TextRequest{ProviderID: p.ID, ProviderRevision: revision, Input: "text"}, nil)
		if err == nil {
			t.Fatal("unconfirmed or unavailable channel accepted")
		}
	}
	if count.Load() != 9 {
		t.Fatalf("unexpected fallback or retry: %d", count.Load())
	}
}
func TestStudioBlocksPrivateFieldsBeforeJSONEncoding(t *testing.T) {
	s := workbench(t)
	var calls atomic.Int32
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ready"}}]}`)
	}))
	defer relay.Close()
	p, err := s.Gateway.SaveService(t.Context(), aigateway.ServiceConfig{Template: "compatible", Name: "writer", Capability: "text", Model: "writer", BaseURL: relay.URL})
	if err != nil {
		t.Fatal(err)
	}
	const private = `{"refresh_token":"example"}`
	var goal trainingGoal
	if err := json.Unmarshal([]byte(`{"targetEntities":[{"canonicalTag":"{\"password\":\"test\"}"}]}`), &goal); err != nil {
		t.Fatal(err)
	}
	for _, in := range []studioInput{
		{Instruction: private, Caption: "ordinary"},
		{Caption: private},
		{Caption: "ordinary", Terms: []string{"term", private}},
		{Caption: "ordinary", Goal: trainingGoal{Trigger: private}},
		{Caption: "ordinary", Goal: trainingGoal{Core: []string{private}}},
		{Caption: "ordinary", Goal: goal},
		{Frequencies: []frequency{{Tag: private, Count: 2}}},
		{Caption: "hidden\x00value"},
	} {
		o := TextOptions{ProviderID: p.ID, Revision: p.Revision, Instruction: in.Instruction}
		_, err := s.complete(t.Context(), o, rewritePrompt, in)
		var f *aigateway.Failure
		if !errors.As(err, &f) || f.Parameter != "private_input" {
			t.Fatalf("expected a local privacy rejection, got %v", err)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("private data reached provider")
	}
}

func TestTextErrorDetailsTellQueueWhenToStop(t *testing.T) {
	s := workbench(t)
	for _, tc := range []struct {
		code, body      string
		status          int
		stop, uncertain bool
	}{
		{"plan_busy", `{"error":{"code":"subscription_sharing_user_unavailable"}}`, 429, true, false},
		{"upstream_error", `{"error":{"message":"private raw response"}}`, 503, true, true},
		{"refused", `{"error":{"code":"content_policy_violation"}}`, 400, false, false},
	} {
		t.Run(tc.code, func(t *testing.T) {
			var calls atomic.Int32
			relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer relay.Close()
			p, err := s.Gateway.SaveService(t.Context(), aigateway.ServiceConfig{Template: "compatible", Name: "writer", Capability: "text", Model: "writer", BaseURL: relay.URL})
			if err != nil {
				t.Fatal(err)
			}
			_, err = s.complete(t.Context(), TextOptions{ProviderID: p.ID, Revision: p.Revision}, rewritePrompt, studioInput{Caption: "ordinary"})
			rec := httptest.NewRecorder()
			apijson.Reply(rec, nil, err)
			var envelope struct {
				Error struct {
					Details struct {
						Code      string
						HTTP      int
						Uncertain bool
						Stop      *bool `json:"stop_batch"`
					}
				}
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
			d := envelope.Error.Details
			if d.Stop == nil || *d.Stop != tc.stop || d.HTTP != tc.status || d.Uncertain != tc.uncertain || d.Code != tc.code || strings.Contains(rec.Body.String(), "private raw response") || calls.Load() != 1 {
				t.Fatalf("unexpected error details or retry: %s, calls %d", rec.Body, calls.Load())
			}
		})
	}
}

func TestPreferencesConcurrentUpdateAndSecrets(t *testing.T) {
	s := workbench(t)
	ctx := t.Context()
	for _, value := range []string{
		"账号密码：test-only", "API 密钥: example", "令牌 = example", "sessionid=example", "AIza" + strings.Repeat("a", 35),
		"API Key: example", "Cookie: sid=test", "Authorization: Bearer xyz", "https://a:b@example.org/", "password = value", "https://example.org/?access_token=example", `{"refresh_token":"example"}`, "data:image/png;base64,AAAA",
	} {
		if _, e := s.SavePreference(ctx, Preference{Instruction: value}); e == nil {
			t.Error("accepted sensitive input")
		}
	}
	if SensitiveText("出现密码锁时保留物品标签，最多 70 tokens。") {
		t.Fatal("ordinary style instruction was marked sensitive")
	}
	var saved Preference
	for i := range 16 {
		var err error
		saved, err = s.SavePreference(ctx, Preference{Instruction: fmt.Sprintf("preference %d", i)})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, e := s.SavePreference(ctx, Preference{Instruction: "extra"}); e == nil {
		t.Error("limit ignored")
	}
	update := saved
	update.Instruction = "latest edit"
	if _, e := s.SavePreference(ctx, update); e != nil {
		t.Fatal(e)
	}
	if _, e := s.SavePreference(ctx, saved); e == nil {
		t.Error("stale edit overwrote a newer preference")
	}
	if err := s.deletePreference(ctx, saved.ID); err != nil {
		t.Fatal(err)
	}
	list, err := s.Preferences(ctx)
	if err != nil || len(list) != 15 {
		t.Fatal(list, err)
	}
}
func TestSettingsContractAndRoleSeparation(t *testing.T) {
	s := workbench(t)
	ctx := t.Context()
	mux := http.NewServeMux()
	s.Register(mux)
	req := func(method, path, body string, want int) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body)))
		if w.Code != want {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	req("GET", "agent/sessions", "", 404)
	req("POST", "agent/runs", "{}", 404)
	req("GET", "ai/providers", "", 404)
	req("POST", "ai/services", `{"capability":"text","template":"compatible","path":"/unexpected"}`, 422)
	req("POST", "ai/services", `{"capability":"vision","template":"compatible"}`, 422)
	req("POST", "ai/services", `{"capability":"text","template":"ollama","base_url":"https://example.com"}`, 422)
	req("POST", "ai/preferences", `{"instruction":"Cookie: sensitive"}`, 422)
	var p aigateway.ServiceInfo
	raw := req("POST", "ai/services", `{"capability":"text","template":"compatible","base_url":"http://127.0.0.1:16299","name":"relay","key":"test-key-PRIVATE","model":"local-model","default":true}`, 200)
	if err := json.Unmarshal(raw, &p); err != nil || !p.HasKey || len(p.Defaults) != 1 || p.Defaults[0] != "text" {
		t.Fatal(string(raw), err)
	}
	list := req("GET", "ai/services", "", 200)
	for _, key := range []string{"test-key-PRIVATE", "poll", "protocol", "encoding", "roles", "secret_id", "parameters"} {
		if bytes.Contains(list, []byte(key)) {
			t.Error("exposed provider internals", key)
		}
	}
	if _, e := s.Gateway.WorkbenchProfile(ctx, "image_edit", p.ID, p.Revision); e == nil {
		t.Fatal("text account used for editing")
	}
	_, e := s.Gateway.SaveService(ctx, aigateway.ServiceConfig{ID: p.ID, Revision: p.Revision, Capability: "text", Template: "compatible", Name: "relay", Model: p.Model, BaseURL: "http://127.0.0.1:16300"})
	var f *aigateway.Failure
	if !errors.As(e, &f) || f.Parameter != "reenter_key" {
		t.Fatalf("secret could follow a changed address %v", e)
	}
	req("DELETE", "ai/services/"+p.ID+"?revision=999", "", 409)
	req("DELETE", "ai/services/"+p.ID+"?revision=1", "", 200)
}
