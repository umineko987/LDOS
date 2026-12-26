package aiworkbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ldos/backend/internal/aigateway"
)

func TestResponsesUsesCurrentPreferencesOnlyWhenEnabled(t *testing.T) {
	s := workbench(t)
	ctx := t.Context()
	requests := make(chan map[string]any, 4)
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		requests <- body
		if r.URL.Path != "/v1/responses" {
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ready"}]}]}}

`)
	}))
	defer relay.Close()
	p, err := s.Gateway.Save(ctx, aigateway.Update{Profile: aigateway.Profile{
		Name: "responses", Protocol: aigateway.Responses, Auth: "none", BaseURL: relay.URL, Model: "local-writer",
	}})
	if err != nil {
		t.Fatal(err)
	}
	pref, err := s.SavePreference(ctx, Preference{Instruction: "Prefer concise sentences"})
	if err != nil {
		t.Fatal(err)
	}
	checkRequest := func(include bool, want string) {
		t.Helper()
		req := TextRequest{ProviderID: p.ID, ProviderRevision: p.Revision, Instructions: "Keep the user's language.", Input: "Caption to rewrite", IncludePreferences: include}
		if got, err := s.CompleteText(ctx, req, nil); err != nil || got != "ready" {
			t.Fatalf("response %q, err %v", got, err)
		}
		body := <-requests
		system, _ := body["instructions"].(string)
		input, _ := json.Marshal(body["input"])
		if !strings.HasPrefix(system, req.Instructions) || body["store"] != false || body["stream"] != true || body["tools"] != nil || !strings.Contains(string(input), req.Input) {
			t.Fatalf("unexpected Responses request %v", body)
		}
		if want == "" && system != req.Instructions || want != "" && !strings.HasSuffix(system, want) {
			t.Fatalf("unexpected preferences in %q", system)
		}
		if strings.Contains(system, pref.ID) || strings.Contains(string(input), "Prefer ") {
			t.Fatal("preference metadata or style instruction leaked into user text")
		}
	}
	checkRequest(true, `["Prefer concise sentences"]`)
	checkRequest(false, "")
	pref.Instruction = `Prefer "plain" language`
	pref, err = s.SavePreference(ctx, pref)
	if err != nil {
		t.Fatal(err)
	}
	checkRequest(true, `["Prefer \"plain\" language"]`)
	if err := s.deletePreference(ctx, pref.ID); err != nil {
		t.Fatal(err)
	}
	checkRequest(true, "")
}

func TestTextStopCancelsStreamAndDiscardsPartialResult(t *testing.T) {
	s := workbench(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var calls atomic.Int32
	stopped := make(chan struct{}, 1)
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) != 1 {
			t.Error("unexpected retry after stop")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"partial"}}]}

`)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			stopped <- struct{}{}
		case <-time.After(5 * time.Second):
			t.Error("provider never received cancellation")
		}
	}))
	defer relay.Close()
	p, err := s.Gateway.SaveService(ctx, aigateway.ServiceConfig{Template: "compatible", Capability: "text", Name: "writer", Model: "local-writer", BaseURL: relay.URL})
	if err != nil {
		t.Fatal(err)
	}
	req := TextRequest{ProviderID: p.ID, ProviderRevision: p.Revision, Input: "Sample caption"}
	got, err := s.CompleteText(ctx, req, func(piece string) {
		if piece != "partial" {
			t.Errorf("unexpected delta %q", piece)
		}
		cancel()
	})
	var failure *aigateway.Failure
	if got != "" || !errors.As(err, &failure) || failure.Code != "cancelled" || !failure.Uncertain {
		t.Fatalf("stopped request returned %q, %v", got, err)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("upstream request remained open")
	}
	if _, err := s.CompleteText(ctx, req, nil); err == nil || calls.Load() != 1 {
		t.Fatalf("cancelled request sent again: %d calls, %v", calls.Load(), err)
	}
}
