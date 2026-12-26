package atlas

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"ldos/backend/internal/gallerycatalog"
	"ldos/backend/internal/knowledge"
)

func text(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	}
	return ""
}
func number(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case json.Number:
		n, _ := x.Float64()
		return n
	}
	return 0
}
func object(v any) Record {
	if r, ok := v.(map[string]any); ok {
		return r
	}
	return Record{}
}
func array(v any) []any {
	switch a := v.(type) {
	case []any:
		return a
	case []Record:
		out := make([]any, len(a))
		for i, v := range a {
			out[i] = v
		}
		return out
	}
	return []any{}
}
func scalar(v any) string {
	if v == nil {
		return "None"
	}
	return fmt.Sprint(v)
}
func Fingerprint(member Record) string {
	if scalar(member["image_revision"]) != "" && member["image_revision"] != nil {
		return text(member["content_sha256"]) + "|rev=" + scalar(member["image_revision"]) + "|source=" + scalar(member["content_version"])
	}
	if hash := text(member["content_sha256"]); hash != "" {
		return hash
	}
	return scalar(member["size_bytes"]) + ":" + scalar(member["modified_ns"])
}
func memberAssetIDs(members []Record) []string {
	ids := make([]string, 0, len(members))
	for _, m := range members {
		if id := text(m["asset_id"]); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}
func inputs(members []Record) map[string]string {
	v := map[string]string{}
	for _, m := range members {
		v[text(m["asset_id"])] = Fingerprint(m)
	}
	return v
}
func inputsForLens(members []Record, prov map[string]gallerycatalog.AssetProvenance, lens string) map[string]string {
	v := inputs(members)
	if lens != LensStyle || len(prov) == 0 {
		return v
	}
	for id, fp := range v {
		p, ok := prov[id]
		if !ok {
			continue
		}
		if p.PublishedAt != nil && *p.PublishedAt > 0 {
			fp += "|ts=" + strconv.FormatInt(*p.PublishedAt, 10)
		}
		if p.Site != "" {
			fp += "|site=" + p.Site
		}
		v[id] = fp
	}
	return v
}

// Digest preserves Python json.dumps(sort_keys=True) formatting for the two
// supported numeric options, so existing run.json results remain reusable.
func Digest(in map[string]string, options Record) string {
	h := sha256.New()
	ids := make([]string, 0, len(in))
	for id := range in {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		h.Write([]byte(id + "\x00" + in[id] + "\n"))
	}
	keys := make([]string, 0, len(options))
	for k := range options {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := []string{}
	for _, k := range keys {
		v := options[k]
		if k == "perplexity" {
			v = number(v)
		}
		value := ""
		switch n := v.(type) {
		case float64:
			value = strconv.FormatFloat(n, 'f', -1, 64)
			if !strings.Contains(value, ".") {
				value += ".0"
			}
		default:
			b, _ := json.Marshal(v)
			value = string(b)
		}
		key, _ := json.Marshal(k)
		parts = append(parts, string(key)+": "+value)
	}
	h.Write([]byte("{" + strings.Join(parts, ", ") + "}"))
	return hex.EncodeToString(h.Sum(nil))
}
func ETagMatches(condition, etag string) bool {
	for _, v := range strings.Split(condition, ",") {
		v = strings.TrimSpace(v)
		if v == etag || v == "*" {
			return true
		}
	}
	return false
}
func (s *Service) Status(ctx context.Context, id string) (Record, error) {
	return s.StatusForLens(ctx, id, LensContent)
}
func (s *Service) StatusForLens(ctx context.Context, id, lens string) (Record, error) {
	v, _, e := s.build(ctx, id, lens, false, "")
	return v, e
}
func (s *Service) Payload(ctx context.Context, id, condition string) (Record, string, error) {
	return s.PayloadForLens(ctx, id, LensContent, condition)
}
func (s *Service) PayloadForLens(ctx context.Context, id, lens, condition string) (Record, string, error) {
	return s.build(ctx, id, lens, true, condition)
}
func (s *Service) build(ctx context.Context, id, rawLens string, full bool, condition string) (Record, string, error) {
	lens, e := normalizeLens(rawLens)
	if e != nil {
		return nil, "", e
	}
	dataset, e := s.require(ctx, id)
	if e != nil {
		return nil, "", e
	}
	snapshot := s.StateForLens(id, lens)
	activeRunID := s.currentForLens(id, lens)
	activeLoaded, activeOK := s.loadRun(id, activeRunID)
	latestRunID := s.latestForLens(id, lens)
	latestLoaded, latestOK := s.loadRun(id, latestRunID)
	run := activeRunID
	loaded, ok := activeLoaded, activeOK
	if !ok && latestOK {
		run, loaded, ok = latestRunID, latestLoaded, true
	}
	showingPrevious := activeOK && latestOK && latestRunID != activeRunID
	members, e := s.members(ctx, id)
	if e != nil {
		return nil, "", e
	}
	atlasItems := array(loaded.payload["items"])
	provIDs := memberAssetIDs(members)
	for _, v := range atlasItems {
		if aid := text(object(v)["asset_id"]); aid != "" {
			provIDs = append(provIDs, aid)
		}
	}
	provByAsset, _ := gallerycatalog.QueryAssetProvenance(ctx, s.deps.Store, provIDs)

	current := inputsForLens(members, provByAsset, lens)
	old := object(loaded.meta["inputs"])
	options := object(loaded.meta["options"])
	currentOptions := options
	reprChanged := false
	if lens == LensStyle {
		repr, err := s.styleReprID()
		if err != nil || !validStyleRepr(repr, text(options["repr_id"])) {
			reprChanged = true
			currentOptions = clone(options)
			currentOptions["lens"] = LensStyle
			currentOptions["repr_id"] = repr
		}
	}
	digest := Digest(current, currentOptions)
	added, changed := 0, 0
	for aid, v := range current {
		previous, exists := old[aid]
		if !exists {
			added++
		} else if text(previous) != v {
			changed++
		}
	}
	removed := []string{}
	for _, v := range atlasItems {
		item := object(v)
		if _, exists := current[text(item["asset_id"])]; !exists {
			removed = append(removed, text(item["asset_id"]))
		}
	}
	stale := ok && (reprChanged || added > 0 || changed > 0)
	status := "none"
	if snapshot["running"] == true {
		status = "running"
	} else if snapshot["error"] != nil {
		status = "failed"
	} else if ok {
		status = "ready"
		if stale {
			status = "stale"
		}
	}
	captionWritable := map[string]bool{}
	for aid := range current {
		captionWritable[aid] = true
	}
	overlayVersions := map[string]string{}
	if ovRows, ovErr := s.deps.Store.QueryRows(ctx, "SELECT asset_id,row_version FROM dataset_captions WHERE dataset_id=? AND track='tags'", id); ovErr == nil {
		for _, r := range ovRows {
			overlayVersions[text(r["asset_id"])] = scalar(r["row_version"])
		}
	}
	trigger := strings.TrimSpace(text(dataset["trigger_word"]))
	captionSignature := sha1.New()
	captionSignature.Write([]byte(lens + "\x00" + text(dataset["kind"]) + "\x00" + trigger + "\n"))
	for _, m := range members {
		aid := text(m["asset_id"])
		parts := []string{}
		for _, k := range []string{"asset_id", "name", "txt_version", "txt_state", "txt_size_bytes", "txt_modified_ns"} {
			parts = append(parts, scalar(m[k]))
		}
		parts = append(parts, strconv.FormatBool(captionWritable[aid]))
		if ov, ok := overlayVersions[aid]; ok {
			parts = append(parts, "ov:"+ov)
		}
		if p, ok := provByAsset[aid]; ok {
			pub := ""
			if p.PublishedAt != nil {
				pub = strconv.FormatInt(*p.PublishedAt, 10)
			}
			parts = append(parts, "pv:"+p.Site+":"+p.Author+":"+pub+":"+p.PublishedSource+":"+p.PublishedConfidence)
		}
		captionSignature.Write([]byte(strings.Join(parts, "\x00") + "\n"))
	}
	var runValue, latestValue any
	if run != "" {
		runValue = run
	}
	if latestOK && latestRunID != "" {
		latestValue = latestRunID
	}
	etagInput, _ := json.Marshal([]any{lens, runValue, latestValue, showingPrevious, status, snapshot["progress"], snapshot["error"], digest, snapshot["availability"], hex.EncodeToString(captionSignature.Sum(nil))})
	sum := sha1.Sum(etagInput)
	etag := "W/\"" + hex.EncodeToString(sum[:])[:32] + "\""
	if full && ETagMatches(condition, etag) {
		return nil, etag, nil
	}
	result := Record{"dataset_id": id, "lens": lens, "status": status, "progress": snapshot["progress"], "error": snapshot["error"], "availability": snapshot["availability"], "running_run_id": snapshot["run_id"], "cached": false, "run": nil, "latest_run": nil, "showing_previous": showingPrevious, "stale": stale, "current_digest": digest, "delta": Record{"added": added, "changed": changed, "removed_asset_ids": removed}}
	if ok {
		result["run"] = Record{"run_id": run, "lens": lens, "input_digest": loaded.meta["input_digest"], "started_at": loaded.meta["started_at"], "finished_at": loaded.meta["finished_at"], "options": options, "method": loaded.payload["method"], "params": object(loaded.payload["params"]), "counts": object(loaded.payload["counts"])}
	}
	if showingPrevious {
		latestSkipped := append(append([]any{}, array(latestLoaded.meta["skipped"])...), array(latestLoaded.payload["skipped"])...)
		result["latest_run"] = Record{
			"run_id":       latestRunID,
			"lens":         lens,
			"input_digest": latestLoaded.meta["input_digest"],
			"started_at":   latestLoaded.meta["started_at"],
			"finished_at":  latestLoaded.meta["finished_at"],
			"options":      object(latestLoaded.meta["options"]),
			"counts":       object(latestLoaded.payload["counts"]),
			"empty":        len(array(latestLoaded.payload["items"])) == 0,
			"skipped":      latestSkipped,
		}
	}
	if !full {
		return result, etag, nil
	}
	names := map[string]string{}
	for _, m := range members {
		names[text(m["asset_id"])] = text(m["name"])
	}
	items := []Record{}
	live := []Record{}
	sizes := map[int]int{}
	for _, v := range atlasItems {
		item := clone(object(v))
		aid := text(item["asset_id"])
		item["name"] = nil
		if name, exists := names[aid]; exists {
			item["name"] = name
		}
		item["caption_writable"] = captionWritable[aid]
		if prov, exists := provByAsset[aid]; exists {
			if prov.PublishedAt != nil {
				item["published_at"] = *prov.PublishedAt
			} else {
				item["published_at"] = nil
			}
			item["published_source"] = prov.PublishedSource
			item["published_confidence"] = prov.PublishedConfidence
			item["site"] = prov.Site
			author := strings.TrimSpace(prov.Author)
			if author == "" && len(prov.Artists) > 0 {
				author = strings.TrimSpace(prov.Artists[0])
			}
			item["author"] = author
		}
		items = append(items, item)
		if _, exists := current[aid]; exists {
			live = append(live, item)
			sizes[int(number(item["cluster"]))]++
		}
	}
	captions, e := s.captions(ctx, id, live)
	if e != nil {
		return nil, "", e
	}
	top := s.topTags(ctx, id, text(dataset["kind"]), lens, live, captions, trigger)
	clusters := []Record{}
	over := []Record{}
	for _, v := range array(loaded.payload["clusters"]) {
		cluster := clone(object(v))
		key := int(number(cluster["id"]))
		size := sizes[key]
		share := 0.0
		if len(live) > 0 {
			share = math.RoundToEven(float64(size)/float64(len(live))*1e6) / 1e6
		}
		tags := top[key]
		if tags == nil {
			tags = []string{}
		}
		cluster["live_size"], cluster["live_share"], cluster["top_tags"] = size, share, tags
		clusters = append(clusters, cluster)
		if share > .08 {
			over = append(over, Record{"cluster": cluster["id"], "share": share, "size": size})
		}
	}
	params := object(loaded.payload["params"])
	threshold := 1.0
	if v, exists := params["outlier_threshold"]; exists {
		threshold = number(v)
	}
	outliers := []Record{}
	for _, v := range live {
		if number(v["outlier"]) >= threshold {
			outliers = append(outliers, v)
		}
	}
	sort.SliceStable(outliers, func(i, j int) bool {
		a, b := number(outliers[i]["outlier"]), number(outliers[j]["outlier"])
		if a != b {
			return a > b
		}
		return text(outliers[i]["asset_id"]) < text(outliers[j]["asset_id"])
	})
	outlierIDs := []string{}
	for _, v := range outliers {
		outlierIDs = append(outlierIDs, text(v["asset_id"]))
	}
	var sprites any
	if v, exists := loaded.payload["sprites"].(map[string]any); exists {
		out := Record{}
		for _, key := range []string{"format", "sheet_size", "cell_size", "columns", "per_sheet"} {
			out[key] = v[key]
		}
		urls := []string{}
		for i := range array(v["sheets"]) {
			urls = append(urls, fmt.Sprintf("/api/v1/datasets/%s/atlas/sprites/%d?run=%s", id, i, run))
		}
		out["urls"] = urls
		sprites = out
	}
	skipped := append(append([]any{}, array(loaded.meta["skipped"])...), array(loaded.payload["skipped"])...)
	result["items"], result["clusters"], result["vectors"], result["sprites"], result["skipped"] = items, clusters, loaded.payload["vectors"], sprites, skipped
	result["hints"] = Record{"share_threshold": .08, "outlier_threshold": threshold, "over_represented": over, "outliers": outlierIDs}
	result["style_summary"] = loaded.payload["style_summary"]
	result["top_artists"] = loaded.payload["top_artists"]
	result["era_drift"] = normalizeEraDrift(loaded.payload["era_drift"])
	return result, etag, nil
}
func (s *Service) captions(ctx context.Context, datasetID string, items []Record) (map[string]string, error) {
	ids := []string{}
	for _, v := range items {
		ids = append(ids, text(v["asset_id"]))
	}
	var result map[string]string
	if s.deps.Gallery.Captions != nil {
		var e error
		result, e = s.deps.Gallery.Captions(ctx, ids)
		if e != nil {
			return nil, e
		}
	} else {
		result = map[string]string{}
		for start := 0; start < len(ids); start += 400 {
			end := min(start+400, len(ids))
			args := []any{}
			marks := []string{}
			for _, id := range ids[start:end] {
				args = append(args, id)
				marks = append(marks, "?")
			}
			rows, e := s.deps.Store.QueryRows(ctx, "SELECT asset_id,txt_content FROM gallery_search_index WHERE asset_id IN ("+strings.Join(marks, ",")+")", args...)
			if e != nil {
				return nil, e
			}
			for _, r := range rows {
				result[text(r["asset_id"])] = text(r["txt_content"])
			}
		}
	}
	if len(ids) > 0 {
		ovRows, e := s.deps.Store.QueryRows(ctx, "SELECT asset_id,caption_text FROM dataset_captions WHERE dataset_id=? AND track='tags'", datasetID)
		if e != nil {
			return nil, e
		}
		for _, r := range ovRows {
			result[text(r["asset_id"])] = text(r["caption_text"])
		}
	}
	return result, nil
}
func normalizeEraDrift(raw any) any {
	m, ok := raw.(map[string]any)
	if !ok || len(m) == 0 {
		return nil
	}
	inflectionLabels := []string{}
	inflectionSet := map[string]bool{}
	inflectionDetails := []Record{}
	for _, entry := range array(m["inflection_points"]) {
		switch v := entry.(type) {
		case string:
			label := strings.TrimSpace(v)
			if label != "" && !inflectionSet[label] {
				inflectionSet[label] = true
				inflectionLabels = append(inflectionLabels, label)
			}
		case map[string]any:
			label := strings.TrimSpace(text(v["label"]))
			if label == "" {
				label = strings.TrimSpace(text(v["bucket"]))
			}
			if label != "" && !inflectionSet[label] {
				inflectionSet[label] = true
				inflectionLabels = append(inflectionLabels, label)
			}
			detail := clone(v)
			if label != "" {
				detail["label"] = label
			}
			inflectionDetails = append(inflectionDetails, detail)
		}
	}
	rawBuckets := array(m["buckets"])
	buckets := make([]Record, 0, len(rawBuckets))
	for _, rawBucket := range rawBuckets {
		b := object(rawBucket)
		label := strings.TrimSpace(text(b["label"]))
		if label == "" {
			label = strings.TrimSpace(text(b["bucket"]))
		}
		if label == "" {
			label = strings.TrimSpace(text(b["key"]))
		}
		out := Record{
			"key":           label,
			"label":         label,
			"start_ts":      b["start_ts"],
			"end_ts":        b["end_ts"],
			"count":         int(number(b["count"])),
			"asset_ids":     array(b["asset_ids"]),
			"is_inflection": inflectionSet[label],
		}
		if v, exists := b["drift_vs_prev"]; exists {
			out["drift_vs_prev"] = v
		} else if v, exists := b["drift_from_prev"]; exists {
			out["drift_vs_prev"] = v
		} else {
			out["drift_vs_prev"] = nil
		}
		for _, extra := range []string{"drift_from_first", "mean_internal_dispersion", "mean_centroid_distance"} {
			if v, exists := b[extra]; exists {
				out[extra] = v
			}
		}
		buckets = append(buckets, out)
	}
	normalized := Record{
		"granularity":        m["granularity"],
		"dated_items":        m["dated_items"],
		"total_items":        m["total_items"],
		"coverage":           m["coverage"],
		"earliest_ts":        m["earliest_ts"],
		"latest_ts":          m["latest_ts"],
		"max_step_drift":     m["max_step_drift"],
		"cumulative_drift":   m["cumulative_drift"],
		"buckets":            buckets,
		"inflection_points":  inflectionLabels,
		"inflection_details": inflectionDetails,
	}
	return normalized
}

func normalizeTagKey(tag string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(tag)), " ", "_")
}

func (s *Service) topTags(ctx context.Context, datasetID, datasetKind, lens string, items []Record, captions map[string]string, trigger string) map[int][]string {
	counts := map[int]map[string]int{}
	clusterSizes := map[int]int{}
	globalDF := map[string]int{}
	totalItems := len(items)
	for _, item := range items {
		cluster := int(number(item["cluster"]))
		clusterSizes[cluster]++
		if counts[cluster] == nil {
			counts[cluster] = map[string]int{}
		}
		seen := map[string]bool{}
		for _, tag := range strings.FieldsFunc(captions[text(item["asset_id"])], func(r rune) bool { return r == ',' || r == '\r' || r == '\n' }) {
			tag = strings.TrimSpace(tag)
			if tag != "" && tag != trigger && !seen[tag] {
				seen[tag] = true
				counts[cluster][tag]++
				globalDF[tag]++
			}
		}
	}

	slotByNorm := map[string]string{}
	if s.deps.Knowledge != nil && len(globalDF) > 0 {
		allTags := make([]string, 0, len(globalDF))
		for tag := range globalDF {
			allTags = append(allTags, tag)
		}
		sort.Slice(allTags, func(i, j int) bool {
			if globalDF[allTags[i]] != globalDF[allTags[j]] {
				return globalDF[allTags[i]] > globalDF[allTags[j]]
			}
			return allTags[i] < allTags[j]
		})
		if len(allTags) > knowledge.MaxBatchResolveTags {
			allTags = allTags[:knowledge.MaxBatchResolveTags]
		}
		if resolved, err := s.deps.Knowledge.ResolveTags(ctx, knowledge.ResolveTagsRequest{
			Tags:      allTags,
			DatasetID: datasetID,
		}); err == nil {
			for _, rt := range resolved.Items {
				if rt.LoraSlot != "" {
					slotByNorm[normalizeTagKey(rt.Query)] = rt.LoraSlot
					if rt.CanonicalTag != "" {
						slotByNorm[normalizeTagKey(rt.CanonicalTag)] = rt.LoraSlot
					}
				}
			}
		}
	}

	multiCluster := len(clusterSizes) > 1
	result := map[int][]string{}
	for cluster, clusterCounts := range counts {
		cSize := max(1, clusterSizes[cluster])
		type scoredTag struct {
			tag   string
			score float64
			count int
		}
		scored := make([]scoredTag, 0, len(clusterCounts))
		for tag, count := range clusterCounts {
			tf := float64(count) / float64(cSize)
			df := max(1, globalDF[tag])
			globalShare := float64(df) / float64(max(1, totalItems))
			idf := math.Log(float64(totalItems+1)/float64(df+1)) + 1.0
			base := tf * idf
			if multiCluster {
				lift := tf / math.Max(globalShare, 0.01)
				base *= math.Sqrt(lift)
			}
			weight := 1.0
			slot := slotByNorm[normalizeTagKey(tag)]
			switch {
			case datasetKind == "character":
				switch slot {
				case knowledge.SlotIdentityMutable:
					weight = 1.4
				case knowledge.SlotEnvironmentLighting, knowledge.SlotExpressionPose, knowledge.SlotAmbiguousAccessory:
					weight = 1.1
				case knowledge.SlotStyleMedium:
					weight = 0.9
				case knowledge.SlotSceneComposition:
					if globalShare >= 0.65 {
						weight = 0.2
					} else {
						weight = 0.75
					}
				case knowledge.SlotIdentityPermanent:
					weight = 0.15
				case knowledge.SlotQualityNoiseMeta:
					weight = 0.10
				}
			default:
				switch slot {
				case knowledge.SlotStyleMedium:
					if lens == LensStyle {
						weight = 1.4
					}
				case knowledge.SlotQualityNoiseMeta:
					weight = 0.25
				case knowledge.SlotSceneComposition:
					if multiCluster && globalShare >= 0.80 {
						weight = 0.4
					}
				}
			}
			scored = append(scored, scoredTag{tag: tag, score: base * weight, count: count})
		}
		sort.Slice(scored, func(i, j int) bool {
			if math.Abs(scored[i].score-scored[j].score) > 1e-9 {
				return scored[i].score > scored[j].score
			}
			if scored[i].count != scored[j].count {
				return scored[i].count > scored[j].count
			}
			return scored[i].tag < scored[j].tag
		})
		limit := min(3, len(scored))
		tags := make([]string, limit)
		for i := 0; i < limit; i++ {
			tags[i] = scored[i].tag
		}
		result[cluster] = tags
	}
	return result
}

// InspectionOutliers reports saved Atlas evidence without launching analysis.
func (s *Service) InspectionOutliers(ctx context.Context, id, lens string) ([]string, string) {
	if s.currentForLens(id, lens) == "" && s.latestForLens(id, lens) == "" {
		return nil, "none"
	}
	value, _, err := s.PayloadForLens(ctx, id, lens, "")
	if err != nil {
		return nil, "unavailable"
	}
	if value["run"] == nil {
		return nil, "unavailable"
	}
	assets, _ := object(value["hints"])["outliers"].([]string)
	if value["stale"] == true {
		return assets, "stale"
	}
	return assets, "ready"
}
