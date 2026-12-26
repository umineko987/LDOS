package aiworkbench

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"ldos/backend/internal/activity"
)

func TestTagAuditRanksOnlyRealTagsAndBoundsContext(t *testing.T) {
	data := map[string]int{"blue_eyes": 123, "sitting": 101, "watermark": 30}
	for i := range 2300 {
		data[fmt.Sprintf("rare_%04d", i)] = 1
	}
	goal := trainingGoal{Kind: "character", Trigger: "myoc"}
	p := rankTags(goal, data, 140, 1)
	if p.Preview.Total != 2303 || p.Preview.Analyzed != 400 || p.Frequencies[3].Tag != "rare_0000" || p.Preview.Snapshot != rankTags(goal, data, 140, 1).Preview.Snapshot {
		t.Fatal(p.Preview)
	}
	raw := `{"items":[{"tag":"blue_eyes","decision":"bind","reason":"Identity","count":5000,"asset_ids":["invented"]},{"tag":"made_up","decision":"keep","reason":"Imaginary"},{"tag":"rare_2299","decision":"check","reason":"Not sent"},{"tag":"blue_eyes","decision":"keep","reason":"duplicate"},{"tag":"sitting","decision":"keep","reason":"Pose"},{"tag":"watermark","decision":"erase","reason":"Unknown"}]}`
	result, e := parseAudit(p, "```json\n"+raw+"\n```")
	if e != nil || len(result.Items) != 2 || result.Items[0].Count != 123 || result.Items[1].Count != 101 {
		t.Fatal(result, e)
	}
	for _, text := range []string{"", "not json", `{"items":[]}`, `{"items":[{"tag":"blue_eyes","decision":"bind","reason":"Cookie: session"}]}`} {
		if _, err := parseAudit(p, text); err == nil {
			t.Fatalf("accepted %q", text)
		}
	}
	data["blue_eyes"]++
	if rankTags(goal, data, 140, 1).Preview.Snapshot == p.Preview.Snapshot {
		t.Fatal("frequency drift ignored")
	}
	long := map[string]int{}
	for i := range 1000 {
		long[fmt.Sprint(i)+strings.Repeat("词", 190)] = 1
	}
	if n := rankTags(goal, long, 1, 0).Preview.Analyzed; n < 1 || n > 60 {
		t.Fatalf("context cap ignored: %d", n)
	}
}

func TestAuditBudgetIncludesArrayAndSeparators(t *testing.T) {
	// The 160th record would make the serialized table 32 KiB + 1 byte.
	counts := map[string]int{}
	for i := range 160 {
		counts[fmt.Sprintf("%03d", i)+strings.Repeat("x", 181-i/128)] = 1
	}
	p := rankTags(trainingGoal{}, counts, 1, 0)
	table, err := json.Marshal(p.Frequencies)
	if err != nil || len(table) > 32<<10 || p.Preview.Analyzed != 159 || p.Preview.Total != 160 {
		t.Fatalf("table size %d, preview %+v, err %v", len(table), p.Preview, err)
	}
}

func TestTextProgressPublishesOnlyCharacterCounts(t *testing.T) {
	s := &Service{Events: activity.NewBus(50)}
	if s.progress("../private") != nil {
		t.Fatal("unsafe request ID accepted")
	}
	delta := s.progress("desktop-opaque-id")
	delta("中文✓")
	delta("private")
	events, _ := s.Events.EventsAfter(0)
	if len(events) != 1 || events[0].Kind != "text.progress" || string(events[0].Data) != `{"characters":3,"request_id":"desktop-opaque-id"}` {
		t.Fatal(events)
	}
}
