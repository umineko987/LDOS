package datasets

import "context"

// Inspection inputs follow the same first-exclusion order as the funnel and
// use the effective private image dimensions. No inference is started here.
func (s *Service) Inspection(ctx context.Context, id string) (LocalInspection, error) {
	result := LocalInspection{Stages: []InspectionStage{}, Exclusions: []InspectionGroup{}, Survivors: []Record{}}
	members, err := s.MemberRows(ctx, id)
	if err != nil {
		return result, err
	}
	rows, err := s.ListDecisions(ctx, id)
	if err != nil {
		return result, err
	}
	decisions := decisionsByAsset(rows)
	totals, err := s.funnelWithDecisions(ctx, id, members, decisions)
	if err != nil {
		return result, err
	}
	result.MemberCount = len(members)
	for _, stage := range totals["stages"].([]Record) {
		result.Stages = append(result.Stages, InspectionStage{
			Stage: str(stage["stage"]), Input: int(num(stage["input"])), Output: int(num(stage["output"])), Excluded: int(num(stage["excluded"])),
			Status: str(stage["status"]), Stale: stage["stale"] == true,
		})
	}
	exclusions := map[[2]string]*InspectionGroup{}
	origins := map[[2]string]string{}
	for _, d := range rows {
		if d["decision"] == "exclude" {
			origins[[2]string{str(d["asset_id"]), str(d["stage"])}] = str(d["origin"])
		}
	}
	for _, m := range members {
		aid := str(m["asset_id"])
		excluded := false
		for _, stage := range Stages {
			if origin := origins[[2]string{aid, stage}]; origin != "" {
				key := [2]string{stage, origin}
				if exclusions[key] == nil {
					exclusions[key] = NewInspectionGroup(origin, stage)
				}
				exclusions[key].Add(aid)
				excluded = true
				break
			}
		}
		if !excluded && live(m) {
			result.Survivors = append(result.Survivors, m)
		}
	}
	for _, stage := range Stages {
		for _, origin := range []string{"auto", "user"} {
			if g := exclusions[[2]string{stage, origin}]; g != nil {
				result.Exclusions = append(result.Exclusions, *g)
			}
		}
	}
	return result, nil
}

type InspectionStage struct {
	Stage    string `json:"stage"`
	Input    int    `json:"input"`
	Output   int    `json:"output"`
	Excluded int    `json:"excluded"`
	Status   string `json:"status"`
	Stale    bool   `json:"stale"`
}

type InspectionGroup struct {
	Kind     string   `json:"kind"`
	Stage    string   `json:"stage,omitempty"`
	Count    int      `json:"count"`
	AssetIDs []string `json:"asset_ids"`
}

func NewInspectionGroup(kind, stage string) *InspectionGroup {
	return &InspectionGroup{Kind: kind, Stage: stage, AssetIDs: []string{}}
}
func (g *InspectionGroup) Add(id string) {
	g.Count++
	// Limit only the handoff payload. The displayed count is over all members.
	if len(g.AssetIDs) < 5000 {
		g.AssetIDs = append(g.AssetIDs, id)
	}
}

type LocalInspection struct {
	MemberCount int               `json:"member_count"`
	Stages      []InspectionStage `json:"stages"`
	Exclusions  []InspectionGroup `json:"-"`
	Survivors   []Record          `json:"-"`
}
