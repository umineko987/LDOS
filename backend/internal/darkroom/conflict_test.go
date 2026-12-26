package darkroom

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ldos/backend/internal/aigateway"
	"ldos/backend/internal/datasetimages"
	"ldos/backend/internal/imageedit"
)

func TestExternalSaveAfterConcurrentCropCannotReplaceNewHead(t *testing.T) {
	f := newFixture(t, "ok")
	target := f.target("a")
	copy, err := f.StartCopy(f.ctx, f.id, target)
	check(t, err)
	crop, err := f.Crop(f.ctx, f.id, Crop{Target: target, Box: imageedit.CropRect{X: 10, Y: 20, Width: 60, Height: 40}})
	check(t, err)
	path := filepath.Join(f.copyDir, copy.ID, copyName)
	check(t, os.WriteFile(path, pixels(false), 0600))
	if status, err := f.ReadCopy(f.ctx, f.id, copy.ID, true); !errors.Is(err, datasetimages.ErrConflict) || status.VersionID != "" {
		t.Fatalf("stale external save returned %v, %v", status, err)
	}
	rows, err := f.Library.List(f.ctx, f.id, "a")
	check(t, err)
	if len(rows) != 1 || rows[0]["id"] != crop.VersionID || rows[0]["current"] != true || f.calls.Load() != 0 {
		t.Fatalf("unexpected version after concurrent save %v", rows)
	}
}

func TestBatchAdoptionRollsBackEvenWhenSoftRiskAcknowledged(t *testing.T) {
	f := newFixture(t, "ok")
	var decisions []datasetimages.Decision
	for _, asset := range []string{"a", "b"} {
		base, _, err := f.Library.Read(f.ctx, f.id, asset, "")
		check(t, err)
		detail := datasetimages.Row{"method": "ai"}
		if asset == "b" {
			detail["quality"] = datasetimages.Row{"warnings": []string{"edge_seam"}}
		}
		version, err := f.Library.Add(f.ctx, datasetimages.Candidate{DatasetID: f.id, Base: base, PNG: pixels(false), Detail: detail})
		check(t, err)
		decisions = append(decisions, datasetimages.Decision{AssetID: asset, VersionID: version, AcknowledgeRisk: true})
	}
	if err := f.Library.Decide(f.ctx, f.id, "adopt", decisions); !errors.Is(err, datasetimages.ErrRisk) {
		t.Fatalf("batch acknowledgement bypassed individual review: %v", err)
	}
	for _, d := range decisions {
		history, err := f.Library.History(f.ctx, f.id, d.AssetID)
		check(t, err)
		if len(history) != 0 || f.target(d.AssetID).Revision != 0 {
			t.Fatalf("batch partially committed %s: %v", d.AssetID, history)
		}
	}
	decisions[0].AcknowledgeRisk = false
	check(t, f.Library.Decide(f.ctx, f.id, "adopt", decisions[:1]))
	check(t, f.Library.Decide(f.ctx, f.id, "adopt", decisions[1:]))
}

func TestProviderChangedDuringReviewStopsRetryAndRemainingItems(t *testing.T) {
	f := newFixture(t, "ok")
	started, release := make(chan struct{}, 1), make(chan struct{})
	b, observations := f.autonomous(t, func(n int) string {
		if n == 2 {
			started <- struct{}{}
			<-release
		}
		return `{"residual":true,"seam":false,"subject_changed":false}`
	})
	b.Items = append(b.Items, EditTarget{Target: f.target("b"), Mode: "auto"})
	b.MaxRequests *= len(b.Items)
	work, err := f.submit(f.ctx, f.id, b)
	check(t, err)
	select {
	case <-started:
	case <-work.done:
		close(release)
		t.Fatal(work.snapshot())
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("review never started")
	}
	_, err = f.Gateway.SaveService(f.ctx, aigateway.ServiceConfig{
		ID: f.edit.ID, Revision: f.edit.Revision, Template: f.edit.Template, Capability: aigateway.ImageCapability,
		Name: f.edit.Name, BaseURL: f.edit.BaseURL, Model: "replacement-model", Default: true,
	})
	close(release)
	check(t, err)
	select {
	case <-work.done:
	case <-time.After(5 * time.Second):
		t.Fatal("run did not stop after the provider changed")
	}
	progress := work.snapshot()
	if progress.State != "stopped" || progress.Requests != 3 || progress.Items[0].Issue != "revision_changed" || progress.Items[1].State != "stopped" || observations.Load() != 2 || f.calls.Load() != 1 {
		t.Fatalf("requests continued with a changed service: %v", progress)
	}
	rows, err := f.Library.List(f.ctx, f.id, "")
	check(t, err)
	if len(rows) != 0 {
		t.Fatalf("published results from a stale run: %v", rows)
	}
}
