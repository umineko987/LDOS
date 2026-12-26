package datasetstages

import (
	"context"
	"reflect"
	"testing"

	"ldos/backend/internal/datasets"
)

func TestInspectionUsesOnlyFreshPreviewScores(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	generation := uint64(1)
	f.s.deps.Tagger.CacheGeneration = func() uint64 { return generation }
	checkCoverage := func(id string, expected map[string]bool) {
		t.Helper()
		got, err := f.s.CachedCoverage(ctx, id)
		must(t, err)
		if !reflect.DeepEqual(got, expected) {
			t.Fatalf("coverage %v, expected %v", got, expected)
		}
	}
	checkCoverage("d", nil)
	f.candidateLines()
	models := []string{"m"}
	_, _, err := f.s.Candidates(ctx, "d", models, .01)
	must(t, err)
	models[0] = "changed"
	f.s.deps.Tagger.Query = func(context.Context, string, []string, []string, []string) ([]Row, error) {
		t.Fatal("inspection cannot query the model worker")
		return nil, nil
	}
	checkCoverage("d", map[string]bool{"a": true})
	checkCoverage("another", nil)
	f.s.candidateMu.Lock()
	checkCoverage("d", nil)
	f.s.candidateMu.Unlock()
	generation++
	checkCoverage("d", nil)
	generation--
	_, err = f.ds.Decide(ctx, "d", "clean", []string{"b"}, "exclude", "test")
	must(t, err)
	checkCoverage("d", nil)
}

func TestInspectionCountsFirstExclusionAndHonorsOverrides(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	f.run("dedup")
	check := func(expected []datasets.InspectionGroup, live int) {
		t.Helper()
		r, err := f.ds.Inspection(ctx, "d")
		must(t, err)
		if r.MemberCount != 3 || len(r.Survivors) != live || r.Stages[len(r.Stages)-1].Output != live || !reflect.DeepEqual(r.Exclusions, expected) {
			t.Fatalf("got groups %+v, stages %+v, survivors %d", r.Exclusions, r.Stages, len(r.Survivors))
		}
	}
	_, err := f.ds.Decide(ctx, "d", "dedup", []string{"b"}, "approve", "override")
	must(t, err)
	check([]datasets.InspectionGroup{{Kind: "auto", Stage: "dedup", Count: 1, AssetIDs: []string{"c"}}}, 2)
	_, err = f.ds.Decide(ctx, "d", "clean", []string{"a", "c"}, "exclude", "test")
	must(t, err)
	check([]datasets.InspectionGroup{{Kind: "user", Stage: "clean", Count: 2, AssetIDs: []string{"a", "c"}}}, 1)
}
