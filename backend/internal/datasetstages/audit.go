package datasetstages

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"ldos/backend/internal/captions"
	"ldos/backend/internal/gallerycatalog"
	"ldos/backend/internal/modelservice"
	"ldos/backend/internal/redaction"
)

var auditDatasetIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type SameFaceAuditRequest struct {
	Force          bool     `json:"force,omitempty"`
	MaxSample      *int     `json:"max_sample,omitempty"`
	MatchThreshold *float64 `json:"match_threshold,omitempty"`
	MinClusterSize *int     `json:"min_cluster_size,omitempty"`
}

type RecommendAnchorsRequest struct {
	TopK           *int               `json:"top_k,omitempty"`
	MaxSample      *int               `json:"max_sample,omitempty"`
	AssetIDs       []string           `json:"asset_ids,omitempty"`
	SoloScores     map[string]float64 `json:"solo_scores,omitempty"`
	FrontScores    map[string]float64 `json:"front_scores,omitempty"`
	ClusterByAsset map[string]any     `json:"cluster_by_asset,omitempty"`
}

func auditSafePath(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	for p := abs; ; p = filepath.Dir(p) {
		st, err := os.Lstat(p)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil && st.Mode()&os.ModeSymlink != 0 {
			return errors.New("path contains symbolic link")
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	return nil
}

func auditExecutableFile(path string) bool {
	if path == "" {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

func auditRegularFile(path string) bool {
	if path == "" || auditSafePath(path) != nil {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

func (s *Service) auditDir(datasetID string) (string, error) {
	if !auditDatasetIDPattern.MatchString(datasetID) {
		return "", fail(404, "dataset_not_found", "数据集不存在")
	}
	if s.deps.Settings.RuntimeDir == "" {
		return "", fail(500, "audit_unavailable", "未配置运行时目录")
	}
	return filepath.Join(s.deps.Settings.RuntimeDir, "dataset-audits", datasetID), nil
}

func (s *Service) sameFaceCachePath(datasetID string) (string, error) {
	dir, err := s.auditDir(datasetID)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "same-face.json"), nil
}

func (s *Service) removeAuditCache(datasetID string) {
	dir, err := s.auditDir(datasetID)
	if err != nil || auditSafePath(dir) != nil {
		return
	}
	_ = os.RemoveAll(dir)
}

func writeAuditJSON(path string, v any) error {
	if err := auditSafePath(path); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".audit-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readAuditJSON(path string) (Row, error) {
	if err := auditSafePath(path); err != nil {
		return nil, err
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("audit cache is not a regular file")
	}
	var out Row
	dec := json.NewDecoder(f)
	dec.UseNumber()
	if err = dec.Decode(&out); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errors.New("audit cache is not a JSON object")
	}
	if dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("trailing JSON in audit cache")
	}
	return out, nil
}

func (s *Service) beginAudit(ctx context.Context, datasetID string) (context.Context, func(), error) {
	s.mu.Lock()
	if s.stopped || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, nil, context.Canceled
	}
	s.wg.Add(1)
	auditCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	job := &auditJob{datasetID: datasetID, cancel: cancel, done: make(chan struct{})}
	s.audits[job] = struct{}{}
	s.mu.Unlock()
	return auditCtx, func() {
		stop()
		cancel()
		s.mu.Lock()
		delete(s.audits, job)
		s.mu.Unlock()
		close(job.done)
		s.wg.Done()
	}, nil
}

func (s *Service) checkAuditAvailable(ctx context.Context) error {
	if !s.dedupEnabled() {
		return fail(409, "dedup_disabled", "视觉审计依赖去重环境，去重功能当前已关闭")
	}
	if !auditExecutableFile(s.pythonExecutable()) {
		return fail(409, "audit_unavailable", "去重 Python 环境不存在")
	}
	if !auditRegularFile(s.styleAuditScript()) {
		return fail(409, "audit_unavailable", "视觉审计 worker 不存在")
	}
	if s.deps.CheckCCIP != nil {
		ok, reason, err := s.deps.CheckCCIP(ctx)
		if err != nil {
			return err
		}
		if !ok {
			if reason == "" {
				reason = "缺少 ccip 模型，请先准备 CCIP 模型"
			}
			return &Error{
				Status:  409,
				Code:    "model_unavailable",
				Message: reason,
				Details: Row{"model_key": "ccip", "reason": reason},
			}
		}
	}
	return nil
}

func (s *Service) buildAuditItems(ctx context.Context, datasetID, stage string, filterIDs []string) ([]Row, int, error) {
	members, err := s.deps.StageInput(ctx, datasetID, stage)
	if err != nil {
		return nil, 0, err
	}
	if len(filterIDs) > 0 {
		if err := captions.ValidateIDs(filterIDs, 1, 50000); err != nil {
			return nil, 0, err
		}
		allowed := map[string]bool{}
		for _, aid := range captions.Dedupe(filterIDs) {
			allowed[aid] = true
		}
		filtered := make([]Row, 0, len(allowed))
		for _, m := range members {
			if allowed[text(m["asset_id"])] {
				filtered = append(filtered, m)
			}
		}
		members = filtered
	}
	totalMembers := len(members)
	if totalMembers == 0 {
		return nil, 0, nil
	}

	assetIDs := make([]string, 0, len(members))
	for _, m := range members {
		if aid := text(m["asset_id"]); aid != "" {
			assetIDs = append(assetIDs, aid)
		}
	}
	provByAsset, _ := gallerycatalog.QueryAssetProvenance(ctx, s.deps.Store, assetIDs)

	sources := map[string]Row{}
	items := make([]Row, 0, len(members))
	for _, m := range members {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		aid := text(m["asset_id"])
		sid := text(m["source_id"])
		source, ok := sources[sid]
		if !ok {
			source, err = s.deps.Store.QueryRow(ctx, "SELECT root_path,availability FROM gallery_sources WHERE id=?", sid)
			if err != nil {
				return nil, 0, err
			}
			sources[sid] = source
		}
		if source == nil || text(source["availability"]) != "available" {
			continue
		}
		root, relative := text(source["root_path"]), text(m["relative_path"])
		root, relative, st, err := s.effectiveInput(root, relative, m)
		if err != nil {
			continue
		}
		absRoot, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		item := Row{
			"asset_id":      aid,
			"source_root":   absRoot,
			"relative_path": relative,
		}
		sha := strings.ToLower(text(m["content_sha256"]))
		if len(sha) == 64 {
			if _, hexErr := hex.DecodeString(sha); hexErr == nil && st.Size == number(m["size_bytes"]) && (text(m["image_version_id"]) != "" || (st.Mtim.Sec*1e9+st.Mtim.Nsec) == number(m["modified_ns"])) {
				item["sha256"] = sha
			}
		}
		if w := int(number(m["width"])); w > 0 {
			item["width"] = w
		}
		if h := int(number(m["height"])); h > 0 {
			item["height"] = h
		}
		if prov, ok := provByAsset[aid]; ok {
			if prov.PublishedAt != nil && *prov.PublishedAt > 0 {
				item["published_ts"] = float64(*prov.PublishedAt)
			}
			if prov.Site != "" {
				item["site"] = prov.Site
			}
		}
		items = append(items, item)
	}
	return items, totalMembers, nil
}

func (s *Service) runStyleAuditWorker(ctx context.Context, payload Row) (Row, error) {
	jobJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	script := s.styleAuditScript()
	args := []string{
		script,
		"--job", "-",
		"--model-dir", s.deps.Settings.Dedup.ModelDir,
	}
	env := append(modelservice.OfflineEnvironment(), "PYTHONUTF8=1", "PYTHONUNBUFFERED=1")
	grace := time.Duration(s.deps.Settings.Dedup.ShutdownGraceSeconds * float64(time.Second))

	var doneResult Row
	var workerErr Row
	tail, err := modelservice.RunCommand(ctx, modelservice.Command{
		Executable: s.pythonExecutable(),
		Args:       args,
		Dir:        filepath.Dir(script),
		Env:        env,
		Input:      bytes.NewReader(jobJSON),
		Grace:      grace,
	}, func(line string) {
		var event Row
		dec := json.NewDecoder(strings.NewReader(line))
		dec.UseNumber()
		if dec.Decode(&event) != nil {
			return
		}
		switch text(event["type"]) {
		case "done":
			if res, ok := event["result"].(map[string]any); ok {
				doneResult = res
			}
		case "error":
			workerErr = event
		}
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || doneResult == nil {
		if workerErr != nil {
			code := text(workerErr["code"])
			msg := redaction.Text(text(workerErr["message"]), 400)
			if code == "model_unavailable" {
				if msg == "" {
					msg = "CCIP 模型不可用，请先准备 CCIP 模型"
				}
				return nil, &Error{Status: 409, Code: "model_unavailable", Message: msg, Details: Row{"model_key": "ccip"}}
			}
			if code == "invalid_job" {
				return nil, fail(422, "validation_error", msg)
			}
			if msg == "" {
				msg = "视觉审计 worker 执行失败"
			}
			return nil, fail(500, "audit_"+code, msg)
		}
		msg := redaction.Text(tail, 400)
		if msg == "" {
			msg = "视觉审计 worker 执行失败"
		}
		return nil, fail(500, "audit_worker_failed", msg)
	}
	return doneResult, nil
}

// GetSameFaceAudit returns the cached reverse-CCIP same-face audit for a dataset
// (or status="none" if it has never been run).
func (s *Service) GetSameFaceAudit(ctx context.Context, datasetID string) (Row, error) {
	if err := s.require(ctx, datasetID); err != nil {
		return nil, err
	}
	currentDigest, err := s.deps.StageInputDigest(ctx, datasetID, "export")
	if err != nil {
		return nil, err
	}
	cachePath, err := s.sameFaceCachePath(datasetID)
	if err != nil {
		return nil, err
	}
	cached, err := readAuditJSON(cachePath)
	if err != nil {
		return Row{
			"dataset_id":         datasetID,
			"status":             "none",
			"cached":             false,
			"stale":              false,
			"input_digest":       nil,
			"current_digest":     currentDigest,
			"clusters":           []Row{},
			"max_cluster_share":  0.0,
			"concentration_risk": "low",
			"sampled_count":      0,
			"total_count":        0,
		}, nil
	}
	stale := text(cached["input_digest"]) != currentDigest || object(cached["options_signature"])["match_threshold"] == nil
	status := "ready"
	if stale {
		status = "stale"
	}
	cached["dataset_id"] = datasetID
	cached["status"] = status
	cached["cached"] = true
	cached["stale"] = stale
	cached["current_digest"] = currentDigest
	return cached, nil
}

// RunSameFaceAudit executes (or returns the cached) reverse-CCIP same-face audit
// keyed by the dataset's export-stage input_digest.
func (s *Service) RunSameFaceAudit(ctx context.Context, datasetID string, req SameFaceAuditRequest) (Row, error) {
	ctx, done, err := s.beginAudit(ctx, datasetID)
	if err != nil {
		return nil, err
	}
	defer done()
	if err := s.require(ctx, datasetID); err != nil {
		return nil, err
	}
	// Include the effective default in the cache identity, just like explicit overrides.
	opts := Row{"match_threshold": 0.165}
	if req.MaxSample != nil {
		if *req.MaxSample < 10 || *req.MaxSample > 5000 {
			return nil, fail(422, "validation_error", "max_sample 必须在 10..5000 之间")
		}
		opts["max_sample"] = *req.MaxSample
	}
	if req.MatchThreshold != nil {
		v := *req.MatchThreshold
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0.01 || v > 1.0 {
			return nil, fail(422, "validation_error", "match_threshold 必须在 0.01..1.0 之间")
		}
		opts["match_threshold"] = v
	}
	if req.MinClusterSize != nil {
		if *req.MinClusterSize < 2 || *req.MinClusterSize > 100 {
			return nil, fail(422, "validation_error", "min_cluster_size 必须在 2..100 之间")
		}
		opts["min_cluster_size"] = *req.MinClusterSize
	}

	digest, err := s.deps.StageInputDigest(ctx, datasetID, "export")
	if err != nil {
		return nil, err
	}
	cachePath, err := s.sameFaceCachePath(datasetID)
	if err != nil {
		return nil, err
	}
	optsSignature := encode(opts)
	if !req.Force {
		s.auditMu.Lock()
		cached, cErr := readAuditJSON(cachePath)
		s.auditMu.Unlock()
		if cErr == nil && text(cached["input_digest"]) == digest && text(cached["options_signature"]) == optsSignature {
			cached["dataset_id"] = datasetID
			cached["status"] = "ready"
			cached["cached"] = true
			cached["stale"] = false
			cached["current_digest"] = digest
			return cached, nil
		}
	}

	if err := s.checkAuditAvailable(ctx); err != nil {
		return nil, err
	}
	items, totalCount, err := s.buildAuditItems(ctx, datasetID, "export", nil)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, fail(422, "dataset_stage_empty", "当前有效工作集没有可用于同脸审计的图片")
	}

	workerResult, err := s.runStyleAuditWorker(ctx, Row{
		"schema_version": 1,
		"mode":           "same_face_audit",
		"items":          items,
		"options":        opts,
	})
	if err != nil {
		return nil, err
	}

	sampledCount := int(number(workerResult["analyzed_items"]))
	if sampledCount == 0 {
		sampledCount = int(number(workerResult["sampled_items"]))
	}
	clusters := workerResult["clusters"]
	if clusters == nil {
		clusters = []Row{}
	}
	skipped := workerResult["skipped"]
	if skipped == nil {
		skipped = []Row{}
	}
	record := Row{
		"dataset_id":              datasetID,
		"status":                  "ready",
		"cached":                  false,
		"stale":                   false,
		"input_digest":            digest,
		"current_digest":          digest,
		"options_signature":       optsSignature,
		"computed_at":             now(),
		"clusters":                clusters,
		"max_cluster_share":       workerResult["max_cluster_share"],
		"concentration_risk":      text(workerResult["concentration_risk"]),
		"sampled_count":           sampledCount,
		"total_count":             totalCount,
		"analyzed_items":          int(number(workerResult["analyzed_items"])),
		"sampled_items":           int(number(workerResult["sampled_items"])),
		"sampled":                 truth(workerResult["sampled"]),
		"recurring_cluster_count": int(number(workerResult["recurring_cluster_count"])),
		"singleton_count":         int(number(workerResult["singleton_count"])),
		"match_threshold":         workerResult["match_threshold"],
		"skipped":                 skipped,
		"seconds":                 workerResult["seconds"],
	}
	if record["concentration_risk"] == "" {
		record["concentration_risk"] = "low"
	}

	s.auditMu.Lock()
	defer s.auditMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.require(ctx, datasetID); err != nil {
		return nil, err
	}
	_ = writeAuditJSON(cachePath, record)
	return record, nil
}

// RecommendCCIPAnchors invokes style_audit_worker.py (recommend_ccip_anchors)
// over active clean-stage members using dimensions and optional solo/front
// scores to recommend 3-5 diverse, clean reference anchor asset_ids.
func (s *Service) RecommendCCIPAnchors(ctx context.Context, datasetID string, req RecommendAnchorsRequest) (Row, error) {
	ctx, done, err := s.beginAudit(ctx, datasetID)
	if err != nil {
		return nil, err
	}
	defer done()
	if err := s.require(ctx, datasetID); err != nil {
		return nil, err
	}
	topK := 5
	if req.TopK != nil {
		if *req.TopK < 1 || *req.TopK > 10 {
			return nil, fail(422, "validation_error", "top_k 必须在 1..10 之间")
		}
		topK = *req.TopK
	}
	opts := Row{"top_k": topK}
	if req.MaxSample != nil {
		if *req.MaxSample < 10 || *req.MaxSample > 5000 {
			return nil, fail(422, "validation_error", "max_sample 必须在 10..5000 之间")
		}
		opts["max_sample"] = *req.MaxSample
	}
	if err := s.checkAuditAvailable(ctx); err != nil {
		return nil, err
	}

	items, totalCount, err := s.buildAuditItems(ctx, datasetID, "clean", req.AssetIDs)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, fail(422, "dataset_stage_empty", "当前清洗阶段没有可用于推荐锚点的图片")
	}

	// Enrich optional solo_score and front_score from captions/overrides or caller-provided scores.
	inferredSolo, inferredFront := s.inferAnchorCaptionScores(ctx, datasetID, items)
	for _, item := range items {
		aid := text(item["asset_id"])
		if score, ok := req.SoloScores[aid]; ok && !math.IsNaN(score) && score >= 0 && score <= 1 {
			item["solo_score"] = score
		} else if score, ok := inferredSolo[aid]; ok {
			item["solo_score"] = score
		}
		if score, ok := req.FrontScores[aid]; ok && !math.IsNaN(score) && score >= 0 && score <= 1 {
			item["front_score"] = score
		} else if score, ok := inferredFront[aid]; ok {
			item["front_score"] = score
		}
		if cid, ok := req.ClusterByAsset[aid]; ok && cid != nil {
			item["cluster_id"] = cid
		}
	}

	workerResult, err := s.runStyleAuditWorker(ctx, Row{
		"schema_version": 1,
		"mode":           "recommend_ccip_anchors",
		"items":          items,
		"options":        opts,
	})
	if err != nil {
		return nil, err
	}

	assetIDs := []string{}
	if rawList, ok := workerResult["recommended_asset_ids"].([]any); ok {
		for _, v := range rawList {
			if id := text(v); id != "" {
				assetIDs = append(assetIDs, id)
			}
		}
	}
	recommendations := workerResult["recommendations"]
	if recommendations == nil {
		recommendations = []Row{}
	}
	clustersCovered := workerResult["clusters_covered"]
	if clustersCovered == nil {
		clustersCovered = []any{}
	}
	skipped := workerResult["skipped"]
	if skipped == nil {
		skipped = []Row{}
	}

	return Row{
		"dataset_id":            datasetID,
		"asset_ids":             assetIDs,
		"recommended_asset_ids": assetIDs,
		"recommendations":       recommendations,
		"clusters_covered":      clustersCovered,
		"total_clusters":        int(number(workerResult["total_clusters"])),
		"analyzed_count":        int(number(workerResult["analyzed_items"])),
		"total_count":           totalCount,
		"skipped":               skipped,
		"seconds":               workerResult["seconds"],
	}, nil
}

func (s *Service) inferAnchorCaptionScores(ctx context.Context, datasetID string, items []Row) (map[string]float64, map[string]float64) {
	soloScores := map[string]float64{}
	frontScores := map[string]float64{}
	if s.deps.Store == nil || len(items) == 0 {
		return soloScores, frontScores
	}
	captionByAsset := map[string]string{}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		if aid := text(item["asset_id"]); aid != "" {
			ids = append(ids, aid)
		}
	}
	for start := 0; start < len(ids); start += 400 {
		end := min(start+400, len(ids))
		chunk := ids[start:end]
		marks := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for i, id := range chunk {
			marks[i] = "?"
			args[i] = id
		}
		rows, err := s.deps.Store.QueryRows(ctx, "SELECT asset_id,txt_content FROM gallery_search_index WHERE asset_id IN ("+strings.Join(marks, ",")+")", args...)
		if err == nil {
			for _, r := range rows {
				captionByAsset[text(r["asset_id"])] = text(r["txt_content"])
			}
		}
	}
	if ovRows, err := s.deps.Store.QueryRows(ctx, "SELECT asset_id,caption_text FROM dataset_captions WHERE dataset_id=? AND track='tags'", datasetID); err == nil {
		for _, r := range ovRows {
			captionByAsset[text(r["asset_id"])] = text(r["caption_text"])
		}
	}

	for aid, raw := range captionByAsset {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		tags := map[string]bool{}
		for _, tok := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '\r' || r == '\n' }) {
			norm := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(tok)), " ", "_")
			if norm != "" {
				tags[norm] = true
			}
		}
		switch {
		case tags["group"] || tags["multiple_girls"] || tags["multiple_boys"] || tags["1girl"] && tags["1boy"] ||
			tags["2girls"] || tags["3girls"] || tags["4girls"] || tags["5girls"] || tags["6+girls"] ||
			tags["2boys"] || tags["3boys"] || tags["4boys"] || tags["5boys"] || tags["6+boys"]:
			soloScores[aid] = 0.15
		case tags["solo"] || tags["solo_focus"] || tags["1girl"] || tags["1boy"]:
			soloScores[aid] = 0.95
		}
		switch {
		case tags["from_behind"] || tags["back"] || tags["facing_away"]:
			frontScores[aid] = 0.20
		case tags["looking_at_viewer"] || tags["straight-on"] || tags["facing_viewer"]:
			frontScores[aid] = 0.92
		case tags["portrait"] || tags["upper_body"] || tags["close-up"]:
			frontScores[aid] = 0.80
		case tags["profile"] || tags["from_side"]:
			frontScores[aid] = 0.55
		}
	}
	return soloScores, frontScores
}
