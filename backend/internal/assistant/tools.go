package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"ldos/backend/internal/aigateway"
	"ldos/backend/internal/atlas"
	"ldos/backend/internal/captions"
	"ldos/backend/internal/collect"
	"ldos/backend/internal/datasets"
	"ldos/backend/internal/datasetstages"
)

type definition struct {
	name, help string
	approve    bool
	fields     Row
}

func options(values ...string) Row { return Row{"type": "string", "enum": values} }
func toolDefinitions() []definition {
	word := Row{"type": "string", "minLength": 1, "maxLength": 150}
	limit := Row{"type": "integer", "minimum": 1, "maximum": 100}
	flag := Row{"type": "boolean"}
	stage := options("collect", "clean", "dedup", "tag", "export")
	tagArgs := Row{"operation": options("remove", "add", "pin"), "tag": word}
	model := Row{"model": word}
	search := Row{"keyword": word, "limit": limit}
	export := Row{"layout": options("flat", "kohya"), "include_captions": flag}
	lens := Row{"lens": options("content", "style")}
	job := Row{"kind": options("export", "tag", "atlas")}
	return []definition{
		{"datasets_list", "List local datasets and stage counts.", false, Row{}},
		{"dataset_stats", "Inspect the active dataset including its stage funnel.", false, Row{}},
		{"dataset_create", "Create a new empty dataset without attaching files.", true, Row{"name": word, "kind": options("character", "concept", "style")}},
		{"members_filter", "List scoped member filenames matching text. Use an empty query for all.", false, Row{"query": Row{"type": "string", "maxLength": 150}, "limit": limit}},
		{"stage_status", "Read progress and stale input status for a stage.", false, Row{"stage": stage}},
		{"collect_resolve", "Resolve a Danbooru keyword through the configured site. No URL input.", true, Row{"keyword": word}},
		{"collect_search", "Search and preview posts from Danbooru by keyword.", true, search},
		{"collect_submit", "Queue a bounded Danbooru keyword search in the current dataset.", true, search},
		{"clean_run", "Configure monochrome/sketch rules and run non-destructive cleaning for the dataset.", true, Row{"monochrome": flag, "sketch": flag}},
		{"clean_items", "Preview automatic cleaning suggestions and prepare decisions. Does not apply them.", false, Row{"limit": limit}},
		{"dedup_run", "Start a dataset-wide non-destructive duplicate analysis.", true, Row{}},
		{"dedup_groups", "Review duplicate groups and recommended keepers without modifying files.", false, Row{"limit": limit}},
		{"atlas_run", "Compute a local semantic or style map.", true, lens},
		{"atlas_query", "Inspect clusters, outliers and analysis status.", false, lens},
		{"image_locate", "Use a vision model to classify watermark, signature, speech and scene text. all=false checks tagged images first.", true, Row{"all": flag}},
		{"image_edit", "Edit approved selections. For watermark removal precede this with image_locate. Use check=true for extra vision QA. The first batch has two samples.", true, Row{"instruction": Row{"type": "string", "minLength": 1, "maxLength": 3000}, "check": flag}},
		{"image_candidates", "List candidates, quality checks and version history for comparison. Cannot adopt.", false, Row{}},
		{"tags_query", "Inspect scoped local image annotations and tag frequencies.", false, Row{}},
		{"tag_run", "Run the named installed local tagger on the dataset. No disk writes.", true, model},
		{"tag_merge", "Merge the named installed tagger's predictions into scoped private tags.", true, model},
		{"tags_preview", "Preview the effect of a tag operation on scoped private captions.", false, tagArgs},
		{"tags_apply", "Apply one explicit private tag change. Does not touch the gallery annotations.", true, tagArgs},
		{"export_check", "Inspect export-stage count and issues.", false, Row{}},
		{"export_preview", "Prepare the current dataset export using the application's configured output root and effective images.", false, export},
		{"export_run", "Export effective images to a new directory in the configured output root. Never overwrite.", true, export},
		{"tasks_list", "Inspect task progress and recent job errors.", false, Row{}},
		{"task_cancel", "Cancel the current dataset's latest job of the selected kind.", true, job},
		{"export_resume", "Resume the latest interrupted dataset export from its frozen manifest.", true, Row{}},
	}
}
func schema(d definition) Row {
	keys := []string{}
	for k := range d.fields {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return Row{"type": "object", "properties": d.fields, "required": keys, "additionalProperties": false}
}
func Tools() []aigateway.Tool {
	out := []aigateway.Tool{}
	for _, d := range toolDefinitions() {
		out = append(out, aigateway.Tool{Name: d.name, Description: d.help, Schema: schema(d)})
	}
	return out
}
func validArgs(fields, args Row) bool {
	if args == nil || len(fields) != len(args) {
		return false
	}
	for k, spec := range fields {
		rule := spec.(Row)
		value, present := args[k]
		if !present {
			return false
		}
		switch rule["type"] {
		case "string":
			v, ok := value.(string)
			if !ok || strings.ContainsAny(v, "\x00\r") || strings.TrimSpace(v) == "" && num(rule["minLength"]) > 0 {
				return false
			}
			if limit := num(rule["maxLength"]); limit > 0 && len([]rune(v)) > limit {
				return false
			}
			if allowed, ok := rule["enum"].([]string); ok && !slices.Contains(allowed, v) {
				return false
			}
			if k == "keyword" && (strings.ContainsAny(v, "/\\:\n@?#") || strings.Contains(v, "..")) {
				return false
			}
			if k == "model" && (strings.ContainsAny(v, "/\\:\n") || strings.Contains(v, "..")) {
				return false
			}
			if k == "tag" && strings.ContainsAny(v, ",\n") {
				return false
			}
		case "boolean":
			if _, ok := value.(bool); !ok {
				return false
			}
		case "integer":
			if num(value) < num(rule["minimum"]) || num(value) > num(rule["maximum"]) {
				return false
			}
		default:
			return false
		}
	}
	return true
}
func planStep(c aigateway.Call) (Step, error) {
	for _, d := range toolDefinitions() {
		if c.Name == d.name {
			if !validArgs(d.fields, c.Arguments) {
				return Step{}, fail("invalid_tool_call")
			}
			return Step{Tool: c.Name, Args: c.Arguments, Status: "planned", RequiresApproval: d.approve}, nil
		}
	}
	return Step{}, fail("forbidden_tool")
}
func needsDataset(tool string) bool {
	return tool != "datasets_list" && tool != "dataset_create" && tool != "tasks_list"
}
func fullStage(tool string) bool {
	return slices.Contains([]string{"tag_run", "atlas_run", "dedup_run", "clean_run", "export_run", "export_preview", "export_resume", "collect_submit"}, tool)
}
func imageStep(step *Step) bool { return step.Tool == "image_edit" || step.Tool == "image_locate" }
func scoped(scope Scope) bool {
	return len(scope.AssetIDs) > 0 || scope.ViewingID != "" || scope.Filter != ""
}
func (s *Service) members(ctx context.Context, scope Scope) ([]Row, error) {
	all, e := s.Datasets.MemberRows(ctx, scope.DatasetID)
	if e != nil {
		return nil, e
	}
	members := map[string]Row{}
	ids := []string{}
	for _, m := range all {
		if m["lifecycle_state"] != "active" {
			continue
		}
		id := str(m["asset_id"])
		members[id] = m
		ids = append(ids, id)
	}
	if len(scope.AssetIDs) > 0 {
		ids = scope.AssetIDs
	} else if scope.ViewingID != "" {
		ids = []string{scope.ViewingID}
	}
	out := []Row{}
	seen := map[string]bool{}
	for _, id := range ids {
		m := members[id]
		if m == nil || seen[id] {
			return nil, fail("scope_changed")
		}
		seen[id] = true
		if scope.Filter != "" && len(scope.AssetIDs) == 0 && scope.ViewingID == "" && !strings.Contains(strings.ToLower(str(m["name"])), strings.ToLower(scope.Filter)) {
			continue
		}
		out = append(out, m)
	}
	return out, nil
}
func assetIDs(members []Row) []string {
	ids := make([]string, 0, len(members))
	for _, m := range members {
		ids = append(ids, str(m["asset_id"]))
	}
	return ids
}
func (s *Service) annotations(ctx context.Context, id string, ids []string) (map[string][]string, map[string]string, error) {
	tags := map[string][]string{}
	versions := map[string]string{}
	if s.Captions == nil {
		return tags, versions, fail("captions_unavailable")
	}
	entries, e := s.Captions.DatasetTags(ctx, id, ids)
	if e != nil {
		return nil, nil, e
	}
	for _, v := range entries {
		aid := str(v["asset_id"])
		tags[aid], _ = v["tags"].([]string)
		versions[aid] = str(v["version"])
	}
	return tags, versions, nil
}
func (s *Service) inputDigest(ctx context.Context, scope Scope) (string, error) {
	if scope.DatasetID == "" {
		return digest(scope), nil
	}
	m, e := s.members(ctx, scope)
	if e != nil {
		return "", e
	}
	d, e := s.DB.QueryRow(ctx, "SELECT name,trigger_word,config_json,caption_revision FROM datasets WHERE id=?", scope.DatasetID)
	if e != nil {
		return "", e
	}
	stages, e := s.Datasets.ListDecisions(ctx, scope.DatasetID)
	if e != nil {
		return "", e
	}
	return digest([]any{d, scope, datasets.InputDigest("export", m), stages}), nil
}
func (s *Service) local(ctx context.Context, r *Run, step *Step) (Row, error) {
	id := r.Scope.DatasetID
	a := step.Args
	tool := step.Tool
	if needsDataset(tool) && id == "" {
		return nil, fail("dataset_required")
	}
	if fullStage(tool) && scoped(r.Scope) {
		return nil, fail("dataset_scope_required")
	}
	members := func() ([]Row, error) { return s.members(ctx, r.Scope) }
	switch tool {
	case "datasets_list":
		rows, e := s.Datasets.List(ctx)
		return Row{"items": rows}, e
	case "dataset_stats":
		return s.Datasets.Get(ctx, id)
	case "dataset_create":
		return s.Datasets.Create(ctx, datasets.CreateOptions{Name: str(a["name"]), Kind: str(a["kind"])})
	case "members_filter":
		m, e := members()
		if e != nil {
			return nil, e
		}
		filtered := []Row{}
		count := 0
		for _, item := range m {
			if strings.Contains(strings.ToLower(str(item["name"])), strings.ToLower(str(a["query"]))) {
				count++
				if len(filtered) < num(a["limit"]) {
					filtered = append(filtered, Row{"asset_id": item["asset_id"], "name": item["name"], "width": item["width"], "height": item["height"], "image_version_id": item["image_version_id"]})
				}
			}
		}
		return Row{"total": count, "items": filtered}, nil
	case "stage_status", "export_check":
		f, e := s.Datasets.Funnel(ctx, id)
		if e != nil {
			return nil, e
		}
		for _, item := range f["stages"].([]Row) {
			if item["stage"] == a["stage"] || tool == "export_check" && item["stage"] == "export" {
				return item, nil
			}
		}
		return nil, invalid("stage")
	case "collect_resolve", "collect_search", "collect_submit":
		if s.Collect == nil {
			return nil, fail("collect_unavailable")
		}
		q := str(a["keyword"])
		n := num(a["limit"])
		if tool == "collect_resolve" {
			v, e := s.Collect.Resolve(ctx, id, collect.ResolveRequest{Input: q, Sites: []string{"danbooru"}, EntityKind: "tag"})
			return record(v), e
		}
		source := collect.SourceSpec{ID: "danbooru:search:" + q, Kind: "search", Site: "danbooru", Query: q, Label: q, UnitKind: "post", DefaultMode: "top_n", DefaultTopN: n}
		if tool == "collect_search" {
			v, e := s.Collect.Browse(ctx, id, collect.BrowseRequest{Source: source, Limit: n})
			return record(v), e
		}
		v, e := s.Collect.Submit(ctx, id, collect.SubmitRequest{Sources: []collect.SubmitSource{{Source: source, Range: collect.SubmitRange{Mode: "top_n", TopN: n}}}}, r.ID+"-"+tool)
		return record(v), e
	case "clean_run", "dedup_run":
		stage := strings.TrimSuffix(tool, "_run")
		o := datasetstages.RunOptions{}
		if stage == "clean" {
			o.Options = Row{"filter_monochrome": a["monochrome"], "filter_sketch": a["sketch"]}
		}
		v, e := s.Stages.Run(ctx, id, stage, o)
		if e != nil {
			return nil, e
		}
		return s.waitStage(ctx, id, stage, v)
	case "clean_items", "dedup_groups":
		opt := datasetstages.PageOptions{Limit: num(a["limit"]), IncludeAutomatic: true, State: "all"}
		if tool == "clean_items" {
			return s.Stages.CleanItems(ctx, id, opt)
		}
		return s.Stages.DedupGroups(ctx, id, opt)
	case "atlas_run":
		v, e := s.Atlas.Run(ctx, id, atlas.RunRequest{Lens: str(a["lens"])})
		if e != nil {
			return nil, e
		}
		for v["running"] == true || v["status"] == "running" {
			if e = delay(ctx); e != nil {
				_, _ = s.Atlas.CancelForLens(context.WithoutCancel(ctx), id, str(a["lens"]))
				return nil, e
			}
			v, e = s.Atlas.StatusForLens(ctx, id, str(a["lens"]))
			if e != nil {
				return nil, e
			}
		}
		return v, nil
	case "atlas_query":
		v, _, e := s.Atlas.PayloadForLens(ctx, id, str(a["lens"]), "")
		if e != nil {
			return nil, e
		}
		dest := Row{}
		for _, key := range []string{"status", "clusters", "outliers", "stats", "stale", "total", "run_id", "items"} {
			if x, ok := v[key]; ok {
				if list, ok := x.([]any); ok {
					x = list[:min(100, len(list))]
				}
				dest[key] = x
			}
		}
		return dest, nil
	case "tags_query", "tags_preview", "tags_apply", "tag_merge":
		rows, e := members()
		if e != nil {
			return nil, e
		}
		ids := assetIDs(rows)
		if len(ids) == 0 {
			return nil, fail("scope_empty")
		}
		tags, versions, e := s.annotations(ctx, id, ids)
		if e != nil {
			return nil, e
		}
		if tool == "tags_query" {
			counts := map[string]int{}
			for _, values := range tags {
				for _, v := range values {
					counts[v]++
				}
			}
			return Row{"total": len(tags), "tags": counts}, nil
		}
		if tool == "tag_merge" {
			return s.Stages.CaptionsFromTagger(ctx, id, datasetstages.FromTaggerOptions{Models: []string{str(a["model"])}, Mode: "merge", AssetIDs: ids, SampleLimit: 20, KeepUnderscores: true, ExpectedVersions: versions})
		}
		return s.Captions.RunOps(ctx, id, captions.OpsOptions{AssetIDs: ids, Ops: []captions.Op{{Op: str(a["operation"]), Tags: []string{str(a["tag"])}}}, DryRun: tool == "tags_preview", SampleLimit: 20, ExpectedVersions: versions})
	case "tag_run":
		v, e := s.Stages.RunTag(ctx, id, []string{str(a["model"])}, 8)
		if e != nil {
			return nil, e
		}
		rid := str(v["run_id"])
		v, e = s.Stages.WaitTag(ctx, rid)
		if ctx.Err() != nil {
			_, _ = s.Stages.CancelTag(context.WithoutCancel(ctx), rid)
		}
		if e == nil && v["status"] != "succeeded" {
			e = fail("tag_failed")
		}
		return v, e
	case "image_candidates":
		m, e := members()
		if e != nil {
			return nil, e
		}
		allowed := map[string]bool{}
		for _, v := range m {
			allowed[str(v["asset_id"])] = true
		}
		rows, e := s.Library.List(ctx, id, "", "")
		if e != nil {
			return nil, e
		}
		out := []Row{}
		for _, v := range rows {
			if allowed[str(v["asset_id"])] {
				out = append(out, v)
				if len(out) == 100 {
					break
				}
			}
		}
		return Row{"items": out}, nil
	case "export_preview", "export_run":
		if s.OutputRoot == "" {
			return nil, fail("output_root_missing")
		}
		digest := ""
		if tool == "export_run" {
			digest = str(step.Preview["plan_digest"])
			if digest == "" {
				return nil, fail("approval_expired")
			}
		}
		v, e := s.Datasets.ManagedExport(ctx, id, s.OutputRoot, str(a["layout"]), a["include_captions"] == true, digest)
		if tool == "export_preview" {
			return v, e
		}
		if e != nil {
			return nil, e
		}
		return s.waitExport(ctx, str(v["export_id"]))
	case "tasks_list":
		if s.Jobs == nil {
			return Row{"items": []Row{}}, nil
		}
		out := []Row{}
		for _, j := range s.Jobs.List() {
			if id == "" || j.Ref["dataset_id"] == id {
				out = append(out, record(j))
			}
		}
		return Row{"items": out}, nil
	case "task_cancel", "export_resume":
		job := str(step.Preview["job_id"])
		if job == "" {
			return nil, fail("job_missing")
		}
		if a["kind"] == "atlas" {
			v, e := s.Atlas.Status(ctx, id)
			if e != nil {
				return nil, e
			}
			if v["running_run_id"] != job {
				return nil, fail("approval_expired")
			}
			return s.Atlas.CancelForLens(ctx, id, "content")
		}
		if a["kind"] == "tag" {
			return s.Stages.CancelTag(ctx, job)
		}
		var e error
		if tool == "task_cancel" {
			return s.Datasets.CancelExport(ctx, job)
		}
		if _, e = s.Datasets.ResumeExport(ctx, job); e != nil {
			return nil, e
		}
		return s.waitExport(ctx, job)
	}
	return nil, fail("forbidden_tool")
}
func delay(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(500 * time.Millisecond):
		return nil
	}
}
func (s *Service) waitExport(ctx context.Context, id string) (Row, error) {
	v, e := s.Datasets.WaitExport(ctx, id)
	if ctx.Err() != nil {
		_, _ = s.Datasets.CancelExport(context.WithoutCancel(ctx), id)
	}
	if e == nil && v["status"] != "succeeded" {
		e = fail("export_failed")
	}
	return v, e
}
func (s *Service) waitStage(ctx context.Context, id, stage string, v Row) (Row, error) {
	for {
		run := record(v["run"])
		if run["status"] != "running" {
			if run["status"] != "succeeded" {
				return v, fail("stage_failed")
			}
			return v, nil
		}
		if e := delay(ctx); e != nil {
			return nil, e
		}
		var e error
		v, e = s.Stages.Summary(ctx, id, stage)
		if e != nil {
			return nil, e
		}
	}
}
func cloneEdit(e *Edit) *Edit {
	if e == nil {
		return nil
	}
	var c Edit
	_ = json.Unmarshal([]byte(encode(e)), &c)
	return &c
}
func tagMergeOptions(model string, ids []string) datasetstages.FromTaggerOptions {
	return datasetstages.FromTaggerOptions{Models: []string{model}, Mode: "merge", AssetIDs: ids, SampleLimit: 20, KeepUnderscores: true, DryRun: true}
}
