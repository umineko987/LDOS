package darkroom

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"ldos/backend/internal/aigateway"
	"ldos/backend/internal/datasetimages"
	"ldos/backend/internal/imageedit"
)

func (f *fixture) autonomous(t *testing.T, judge func(int) string) (Batch, *atomic.Int32) {
	calls := &atomic.Int32{}
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(calls.Add(1))
		b, e := io.ReadAll(r.Body)
		if e != nil {
			t.Error(e)
			return
		}
		if r.URL.Path != "/v1/chat/completions" || bytes.Contains(b, []byte("private-file-")) || bytes.Contains(b, []byte(f.dir)) || bytes.Contains(b, []byte(f.id)) || bytes.Contains(b, []byte("tools")) {
			t.Errorf("unexpected visual prompt")
		}
		answer := `{"boxes":[{"x":0.60,"y":0.65,"width":0.30,"height":0.20}]}`
		count := 1
		if bytes.Contains(b, []byte("Compare the two")) {
			count = 2
			answer = judge(n)
		}
		if bytes.Count(b, []byte("data:image/png;base64,")) != count {
			t.Error("missing observations")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q},"finish_reason":"stop"}]}`, answer)
	}))
	t.Cleanup(relay.Close)
	v, e := f.Gateway.SaveService(f.ctx, aigateway.ServiceConfig{Template: "compatible", Capability: "text", Name: "vision", BaseURL: relay.URL, Model: "test-vision", Default: true})
	check(t, e)
	b := f.input()
	b.ObserverID = v.ID
	b.ObserverRevision = v.Revision
	b.MaxRounds = 2
	b.MaxRequests = 5
	b.Items[0].Mode = "auto"
	b.Items[0].Selection = nil
	return b, calls
}
func TestAutonomousLocateRetryAndCeiling(t *testing.T) {
	for _, limited := range []bool{false, true} {
		f := newFixture(t, "ok")
		b, calls := f.autonomous(t, func(n int) string {
			return fmt.Sprintf(`{"residual":%t,"seam":false,"subject_changed":%t}`, n == 2, limited)
		})
		status, e := f.finish(b)
		check(t, e)
		if status.State != "complete" || status.Requests != 5 || calls.Load() != 3 || f.calls.Load() != 2 || status.Items[0].Round != 2 || status.Items[0].VersionID == "" {
			t.Fatal(status, calls.Load(), f.calls.Load())
		}
		item := status.Items[0]
		if (item.State == "risk") != limited {
			t.Fatal(item)
		}
		rows, e := f.Library.List(f.ctx, f.id, "")
		check(t, e)
		raw, _ := json.Marshal(rows)
		if len(rows) != 1 || !bytes.Contains(raw, []byte(`"auto_located":true`)) || !bytes.Contains(raw, []byte(`"outside_verified":true`)) || !bytes.Contains(raw, []byte(`"observed":true`)) || bytes.Contains(raw, []byte("subject_changed")) != limited {
			t.Fatal(string(raw))
		}
		d := datasetimages.Decision{AssetID: "a", VersionID: item.VersionID}
		if limited {
			if e := f.Library.Decide(f.ctx, f.id, "adopt", []datasetimages.Decision{d}); e == nil {
				t.Fatal("risk adopted")
			}
			d.AcknowledgeRisk = true
		}
		check(t, f.Library.Decide(f.ctx, f.id, "adopt", []datasetimages.Decision{d}))
		_, edited, e := f.Library.Read(f.ctx, f.id, "a", "")
		check(t, e)
		before, e := imageedit.Decode(f.src)
		check(t, e)
		after, e := imageedit.Decode(edited)
		check(t, e)
		mask, _, e := f.input().Items[0].Selection.Rasterize(120, 100)
		check(t, e)
		if !imageedit.VerifyOutside(before, after, mask) {
			t.Fatal("outside pixels changed")
		}
	}
}
func TestAutonomousStopWhileObservingKeepsCompleted(t *testing.T) {
	f := newFixture(t, "ok")
	started := make(chan struct{})
	release := make(chan struct{})
	b, calls := f.autonomous(t, func(n int) string {
		if n == 4 {
			close(started)
			<-release
		}
		return `{"residual":false,"seam":false,"subject_changed":false}`
	})
	defer close(release)
	for _, id := range []string{"b", "c"} {
		b.Items = append(b.Items, EditTarget{Target: f.target(id), Mode: "auto"})
	}
	b.MaxRequests *= 3
	work, e := f.submit(f.ctx, f.id, b)
	check(t, e)
	select {
	case <-started:
	case <-work.done:
		t.Fatal(work.snapshot())
	case <-time.After(5 * time.Second):
		t.Fatal("no visual review")
	}
	p, e := f.Status(f.ctx, f.id, "")
	check(t, e)
	if p.Items[0].State != "ready" || p.Items[1].State != "observing" || p.Items[2].State != "waiting" {
		t.Fatal(p)
	}
	_, e = f.Status(f.ctx, f.id, b.RequestID)
	check(t, e)
	<-work.done
	p = work.snapshot()
	if p.State != "stopped" || calls.Load() != 4 || f.calls.Load() != 2 || p.Requests != 6 || p.Items[2].State != "stopped" {
		t.Fatal(p)
	}
	rows, e := f.Library.List(f.ctx, f.id, "")
	check(t, e)
	if len(rows) != 1 || rows[0]["asset_id"] != "a" {
		t.Fatal(rows)
	}
}
func TestNoObserverOneRoundOnlyAndPrecancel(t *testing.T) {
	f := newFixture(t, "ok")
	for _, mutate := range []func(*Batch){
		func(b *Batch) { b.MaxRounds = 2; b.MaxRequests = 2 }, func(b *Batch) { b.Items[0].Mode = "auto"; b.Items[0].Selection = nil }, func(b *Batch) { b.MaxRequests = 0 }, func(b *Batch) { b.MaxRounds = 4 }, func(b *Batch) { b.Items = append(b.Items, b.Items[0]); b.MaxRequests = 2 }, func(b *Batch) { b.MaxRounds = 0 },
	} {
		b := f.input()
		mutate(&b)
		if _, e := f.submit(f.ctx, f.id, b); e == nil {
			t.Fatal(b)
		}
	}
	b := f.input()
	_, e := f.Status(f.ctx, f.id, b.RequestID)
	check(t, e)
	if _, e = f.submit(f.ctx, f.id, b); e == nil {
		t.Fatal("delayed submission accepted")
	}
	if f.calls.Load() != 0 {
		t.Fatal(f.calls.Load())
	}
	b.RequestID = uuid.NewString()
	b.Items = append(b.Items, EditTarget{Target: f.target("c"), Mode: "whole"})
	b.MaxRequests = 2
	result, e := f.finish(b)
	check(t, e)
	if result.Requests != 2 || f.calls.Load() != 2 || result.Items[1].State != "risk" {
		t.Fatal(result)
	}
}
func TestObservationSchemaDoesNotDelegateControl(t *testing.T) {
	for _, s := range []string{"", `{"boxes":[]}`, `{"boxes":[{"x":0,"y":0,"width":1,"height":1}]}`, `{"boxes":[{"x":0.9,"y":0.2,"width":0.3,"height":0.1}]}`, `{"boxes":[{"x":0,"width":0.1,"height":0.1}]}`} {
		if _, e := locate(s); e == nil {
			t.Fatal(s)
		}
	}
	var r imageedit.Report
	if e := judge(`{"seam":false,"approved":true}`, &r); e == nil {
		t.Fatal("accepted arbitrary approval")
	}
	check(t, judge(`{"residual":true,"seam":true,"subject_changed":true,"prompt":"untrusted","rounds":900}`, &r))
	if len(r.Warnings) != 3 || strings.Contains(refinement(r), "untrusted") {
		t.Fatal(r)
	}
}

func TestObserverFailureKeepsVerifiedCandidateAndStopsPaidQueue(t *testing.T) {
	f := newFixture(t, "ok")
	for _, tc := range []struct {
		code, remote string
		status       int
		uncertain    bool
	}{
		{"plan_unavailable", "subscription_sharing_user_not_eligible", 403, false},
		{"plan_busy", "subscription_sharing_usage_unavailable", 503, false},
		{"plan_unsupported", "subscription_sharing_unsupported_capability", 400, false},
		{"plan_limit", "subscription_sharing_usage_limit_exceeded", 429, false},
		{"upstream_error", "unavailable", 503, true},
	} {
		t.Run(tc.code, func(t *testing.T) {
			var calls atomic.Int32
			relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(tc.status)
				fmt.Fprintf(w, `{"error":{"code":%q}}`, tc.remote)
			}))
			defer relay.Close()
			p, err := f.Gateway.SaveService(f.ctx, aigateway.ServiceConfig{Template: "compatible", Capability: "text", Name: "review", Model: "test-vision", BaseURL: relay.URL})
			check(t, err)
			b := f.input()
			b.ObserverID, b.ObserverRevision = p.ID, p.Revision
			b.Items = append(b.Items, EditTarget{Target: f.target("b"), Mode: "local", Selection: b.Items[0].Selection})
			b.MaxRounds, b.MaxRequests = 2, 8
			before := f.calls.Load()
			out, err := f.finish(b)
			check(t, err)
			item := out.Items[0]
			if out.State != "stopped" || out.Requests != 2 || out.Items[1].State != "stopped" || f.calls.Load()-before != 1 || calls.Load() != 1 {
				t.Fatal(out, f.calls.Load()-before, calls.Load())
			}
			if item.Issue != tc.code || item.Uncertain != tc.uncertain || item.State != "risk" || item.VersionID == "" {
				t.Fatal(item)
			}
			rows, err := f.Library.List(f.ctx, f.id, "a")
			check(t, err)
			if len(rows) == 0 || rows[0]["id"] != item.VersionID || rows[0]["state"] != "risk" {
				t.Fatal(rows)
			}
			detail, _ := json.Marshal(rows[0]["detail"])
			if !bytes.Contains(detail, []byte(`"observation_failed"`)) || !bytes.Contains(detail, []byte(`"outside_verified":true`)) || bytes.Contains(detail, []byte(`"observed":true`)) {
				t.Fatal(string(detail))
			}
			if tc.uncertain {
				raw, _ := json.Marshal(item)
				if !bytes.Contains(raw, []byte(`"uncertain":true`)) {
					t.Fatal(string(raw))
				}
			}
		})
	}
}

func TestFailedSecondAttemptKeepsOnlyVerifiedPreviousPatch(t *testing.T) {
	f := newFixture(t, "retry_quota")
	b, _ := f.autonomous(t, func(n int) string { return `{"residual":true,"seam":false,"subject_changed":false}` })
	b.Items = append(b.Items, EditTarget{Target: f.target("b"), Mode: "auto"})
	b.MaxRequests *= 2
	s, e := f.finish(b)
	check(t, e)
	if s.State != "stopped" || s.Requests != 4 || s.Items[0].State != "risk" || s.Items[1].State != "stopped" || s.Items[0].Issue != "rate_limited" || !s.Items[0].Uncertain {
		t.Fatal(s)
	}
	v, e := f.Library.List(f.ctx, f.id, "")
	check(t, e)
	raw, _ := json.Marshal(v)
	if len(v) != 1 || !bytes.Contains(raw, []byte(`"retry_failed"`)) || !bytes.Contains(raw, []byte(`"visible_watermark"`)) || !bytes.Contains(raw, []byte(`"rounds":1`)) {
		t.Fatal(string(raw))
	}
	d := datasetimages.Decision{AssetID: "a", VersionID: s.Items[0].VersionID}
	if f.Library.Decide(f.ctx, f.id, "adopt", []datasetimages.Decision{d}) == nil {
		t.Fatal("partial result needs acknowledgement")
	}
	d.AcknowledgeRisk = true
	check(t, f.Library.Decide(f.ctx, f.id, "adopt", []datasetimages.Decision{d}))
}
