package inspection

import (
	"testing"

	"ldos/backend/internal/captions"
	"ldos/backend/internal/datasets"
)

func TestReadableTagsDistinguishesMissingFromUnreadable(t *testing.T) {
	for _, state := range []string{"pair_conflict", "invalid_encoding", "io_error", "unavailable", "unknown"} {
		if _, ok := readableTags(captions.Row{"state": state, "tags": []string{}}); ok {
			t.Fatal(state)
		}
	}
	for _, state := range []string{"blank", "missing"} {
		if tags, ok := readableTags(captions.Row{"state": state, "tags": []string{}}); !ok || len(tags) > 0 {
			t.Fatal(state)
		}
	}
	if tags, ok := readableTags(captions.Row{"state": "normal", "tags": []string{"blue_hair"}}); !ok || len(tags) != 1 {
		t.Fatal(tags)
	}
	if _, ok := readableTags(nil); ok {
		t.Fatal("absent entry was counted")
	}
}

func TestInspectionClueTruncationKeepsFullCount(t *testing.T) {
	g := datasets.NewInspectionGroup("untagged", "")
	for range 6000 {
		g.Add("id")
	}
	if g.Count != 6000 || len(g.AssetIDs) != 5000 {
		t.Fatal(g.Count, len(g.AssetIDs))
	}
}
