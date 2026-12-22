package atlas

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"ldos/backend/internal/activity"
	"ldos/backend/internal/datasetimages"
	"ldos/backend/internal/gallerycatalog"
	"ldos/backend/internal/modelservice"
	"ldos/backend/internal/redaction"
)

type RunRequest struct {
	Force      bool     `json:"force"`
	Clusters   *int     `json:"clusters"`
	Perplexity *float64 `json:"perplexity"`
	Lens       string   `json:"lens,omitempty"`
}

func normalize(request RunRequest) (Record, string, error) {
	lens, err := normalizeLens(request.Lens)
	if err != nil {
		return nil, "", err
	}
	opts := Record{}
	if lens == LensStyle {
		opts["lens"] = LensStyle
	}
	if request.Clusters != nil {
		if *request.Clusters < 1 || *request.Clusters > 256 {
			return nil, "", failure(422, "validation_error", "聚类数量必须为 1..256")
		}
		opts["clusters"] = *request.Clusters
	}
	if request.Perplexity != nil {
		v := *request.Perplexity
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 2 || v > 100 {
			return nil, "", failure(422, "validation_error", "perplexity 必须为 2..100")
		}
		opts["perplexity"] = v
	}
	return opts, lens, nil
}
func (s *Service) Run(ctx context.Context, id string, request RunRequest) (Record, error) {
	dataset, e := s.require(ctx, id)
	if e != nil {
		return nil, e
	}
	opts, lens, e := normalize(request)
	if e != nil {
		return nil, e
	}
	if e = s.Start(); e != nil {
		return nil, e
	}
	availability := s.Availability()
	if availability["available"] != true {
		return nil, failure(409, "atlas_unavailable", map[string]string{"dedup_disabled": "语义地图依赖去重环境，去重功能当前已关闭", "python_missing": "去重 Python 环境不存在", "worker_missing": "语义地图 worker 不存在"}[text(availability["reason"])])
	}
	if lens == LensStyle && s.deps.KaloscopeInstalled != nil && !s.deps.KaloscopeInstalled() {
		return nil, failureWithDetails(409, "model_unavailable", "画风特征模型（Kaloscope 2.0）未安装，请先在模型管理中准备该模型", Record{"model_key": modelservice.KaloscopeStyleKey})
	}
	key := lensKey(id, lens)
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return nil, failure(503, "atlas_unavailable", "后端正在关闭")
	}
	if s.active[key] != nil {
		s.mu.Unlock()
		return s.StatusForLens(ctx, id, lens)
	}
	s.mu.Unlock()
	members, e := s.members(ctx, id)
	if e != nil {
		return nil, e
	}
	if len(members) == 0 {
		return nil, failure(422, "atlas_empty", "当前有效工作集没有可用图片，无法生成语义地图")
	}
	var provByAsset map[string]gallerycatalog.AssetProvenance
	if lens == LensStyle {
		repr, err := s.styleReprID()
		if err != nil {
			return nil, failureWithDetails(409, "model_unavailable", "无法读取画风特征模型，请在模型管理中检查该模型", Record{"model_key": modelservice.KaloscopeStyleKey})
		}
		opts["repr_id"] = repr
		provByAsset, _ = gallerycatalog.QueryAssetProvenance(ctx, s.deps.Store, memberAssetIDs(members))
	}
	complete := true
	for _, m := range members {
		if text(m["content_sha256"]) == "" {
			complete = false
		}
	}
	if !request.Force && complete {
		cachedRun := s.currentForLens(id, lens)
		if cachedRun == "" {
			cachedRun = s.latestForLens(id, lens)
		}
		if cached, ok := s.loadRun(id, cachedRun); ok && cached.matchesInputs(inputsForLens(members, provByAsset, lens), opts) {
			s.mu.Lock()
			delete(s.failures, key)
			s.mu.Unlock()
			v, e := s.StatusForLens(ctx, id, lens)
			if e == nil {
				v["cached"] = true
			}
			return v, e
		}
	}
	random := make([]byte, 4)
	if _, e = rand.Read(random); e != nil {
		return nil, e
	}
	run := fmt.Sprintf("%013d-%s", time.Now().UnixMilli(), hex.EncodeToString(random))
	runCtx, cancel := context.WithCancel(s.ctx)
	active := &activeRun{dataset: id, lens: lens, id: run, job: lensJobID(id, lens), phase: "queued", options: opts, force: request.Force, started: now(), cancel: cancel, finished: make(chan struct{})}
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		cancel()
		return nil, failure(503, "atlas_unavailable", "后端正在关闭")
	}
	if s.active[key] != nil {
		s.mu.Unlock()
		cancel()
		return s.StatusForLens(ctx, id, lens)
	}
	s.active[key] = active
	delete(s.failures, key)
	if s.deps.Jobs != nil {
		titlePrefix := "语义地图 · "
		if lens == LensStyle {
			titlePrefix = "画风地图 · "
		}
		_, _ = s.deps.Jobs.Start("atlas.run", titlePrefix+text(dataset["name"]), activity.StartOptions{ID: active.job, Status: activity.StatusQueued, Message: label("queued"), Ref: map[string]string{"dataset_id": id, "run_id": run, "lens": lens}})
	}
	s.wg.Add(1)
	s.mu.Unlock()
	s.publish(id, lens, "running", run)
	go s.execute(runCtx, active)
	return s.StatusForLens(ctx, id, lens)
}
func (s *Service) Cancel(ctx context.Context, id string) (Record, error) {
	return s.CancelForLens(ctx, id, "")
}
func (s *Service) CancelForLens(ctx context.Context, id, rawLens string) (Record, error) {
	if _, e := s.require(ctx, id); e != nil {
		return nil, e
	}
	var keys []string
	returnLens := LensContent
	if rawLens == "" {
		keys = []string{lensKey(id, LensContent), lensKey(id, LensStyle)}
	} else {
		lens, e := normalizeLens(rawLens)
		if e != nil {
			return nil, e
		}
		keys = []string{lensKey(id, lens)}
		returnLens = lens
	}
	var actives []*activeRun
	s.mu.Lock()
	for _, key := range keys {
		if active := s.active[key]; active != nil {
			active.cancel()
			actives = append(actives, active)
		}
	}
	s.mu.Unlock()
	for _, active := range actives {
		select {
		case <-active.finished:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return s.StatusForLens(ctx, id, returnLens)
}
func (s *Service) execute(ctx context.Context, active *activeRun) {
	defer s.wg.Done()
	defer close(active.finished)
	defer active.cancel()
	key := lensKey(active.dataset, active.lens)
	var e error
	select {
	case s.gate <- struct{}{}:
		e = s.executeHeld(ctx, active)
		<-s.gate
	case <-ctx.Done():
		e = ctx.Err()
	}
	status, message := "succeeded", ""
	if e != nil {
		status = "failed"
		message = redaction.Text(e.Error(), 500)
		code := "atlas_internal"
		var api *Error
		if errors.As(e, &api) {
			code, message = api.Code, api.Message
		}
		if ctx.Err() != nil {
			status, message = "cancelled", "已取消"
		} else {
			s.mu.Lock()
			s.failures[key] = Record{"code": code, "message": message, "at": now()}
			s.mu.Unlock()
		}
		s.discard(active.dataset, active.id)
	}
	s.mu.Lock()
	if s.deps.Jobs != nil {
		_, _ = s.deps.Jobs.Finish(active.job, activity.FinishOptions{Status: activity.JobStatus(status), Message: &message})
	}
	if s.active[key] == active {
		delete(s.active, key)
	}
	s.publish(active.dataset, active.lens, status, active.id)
	s.mu.Unlock()
}

type prepared struct {
	dir, job, digest string
	inputs           map[string]string
	skipped          []Record
	count            int
}

func (s *Service) prepare(ctx context.Context, active *activeRun) (*prepared, error) {
	members, e := s.members(ctx, active.dataset)
	if e != nil {
		return nil, e
	}
	missing := []Record{}
	for _, m := range members {
		if text(m["content_sha256"]) == "" {
			missing = append(missing, m)
		}
	}
	if len(missing) > 0 && s.deps.Datasets.HashAsset != nil {
		for i, m := range missing {
			if e = ctx.Err(); e != nil {
				return nil, e
			}
			total := len(missing)
			s.setPhase(active, "hashing", &i, &total)
			_, _ = s.deps.Datasets.HashAsset(ctx, text(m["asset_id"]))
		}
		members, e = s.members(ctx, active.dataset)
		if e != nil {
			return nil, e
		}
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	provByAsset, _ := gallerycatalog.QueryAssetProvenance(ctx, s.deps.Store, memberAssetIDs(members))
	in := inputsForLens(members, provByAsset, active.lens)
	if !active.force {
		cachedRun := s.currentForLens(active.dataset, active.lens)
		if cachedRun == "" {
			cachedRun = s.latestForLens(active.dataset, active.lens)
		}
		if old, ok := s.loadRun(active.dataset, cachedRun); ok && old.matchesInputs(in, active.options) {
			return nil, nil
		}
	}
	p := &prepared{dir: s.runDir(active.dataset, active.id), digest: Digest(in, active.options), inputs: in, skipped: []Record{}}
	p.job = filepath.Join(p.dir, "job.json")
	items := []Record{}
	for _, m := range members {
		if e = ctx.Err(); e != nil {
			return nil, e
		}
		id := text(m["asset_id"])
		sourceID, relative := text(m["source_id"]), text(m["relative_path"])
		source, e := s.deps.Store.QueryRow(ctx, "SELECT root_path,availability FROM gallery_sources WHERE id=?", sourceID)
		if e != nil {
			return nil, e
		}
		if source == nil || text(source["availability"]) != "available" {
			p.skipped = append(p.skipped, Record{"asset_id": id, "reason": "missing"})
			continue
		}
		f, e := s.openSource(ctx, sourceID, relative)
		if e != nil {
			reason := "unreadable"
			if errors.Is(e, os.ErrNotExist) {
				reason = "missing"
			}
			p.skipped = append(p.skipped, Record{"asset_id": id, "reason": reason})
			continue
		}
		if e = datasetimages.CheckSource(f, m); e != nil {
			f.Close()
			return nil, failure(409, "image_original_changed", "原图已变化，请检查采用版本")
		}
		f.Close()
		var hash any
		if h := text(m["content_sha256"]); h != "" {
			hash = h
		}
		path := filepath.Join(text(source["root_path"]), relative)
		path, e = filepath.Abs(path)
		if e != nil {
			return nil, e
		}
		item := Record{"asset_id": id, "path": path, "sha256": hash}
		// Pass the indexed snapshot paired with the hash, never a fresh stat of a possibly changed file.
		size, sizeOK := m["size_bytes"].(int64)
		mtime, timeOK := m["modified_ns"].(int64)
		if datasetimages.Private(m) {
			file, st, err := datasetimages.WorkerFile(s.deps.Settings.EffectiveSettingsDir(), m)
			if err != nil {
				return nil, failure(409, "image_version_missing", "无法读取已采用的图片版本")
			}
			item["path"] = file
			mtime = st.ModTime().UnixNano()
			timeOK = true
		}
		if sizeOK && timeOK {
			item["size_bytes"], item["mtime_ns"] = size, mtime
		}
		if prov, ok := provByAsset[id]; ok {
			if prov.PublishedAt != nil && *prov.PublishedAt > 0 {
				item["published_ts"] = float64(*prov.PublishedAt)
				item["published_confidence"] = prov.PublishedConfidence
			}
			if prov.Site != "" {
				item["site"] = prov.Site
			}
		}
		if !datasetimages.Private(m) && s.deps.Gallery.Thumbnail != nil {
			thumb, e := s.deps.Gallery.Thumbnail(id, mtime, 256)
			if e == nil && thumb != "" && safePath(thumb) == nil && regularFile(thumb) {
				item["thumbnail_path"] = thumb
			}
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		return nil, failure(422, "atlas_empty", "当前有效工作集的图片都无法读取，无法生成语义地图")
	}
	p.count = len(items)
	if e = writeJSON(p.job, Record{"schema_version": 1, "output_dir": p.dir, "items": items, "options": active.options}); e != nil {
		return nil, e
	}
	return p, nil
}
func (s *Service) executeHeld(ctx context.Context, active *activeRun) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	s.setPhase(active, "preparing", nil, nil)
	p, e := s.prepare(ctx, active)
	if e != nil || p == nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	d := s.deps.Settings.Dedup
	args := []string{d.AtlasScript, "--job", p.job, "--output-dir", p.dir, "--model-dir", d.ModelDir, "--device", d.Device, "--workers", strconv.Itoa(max(0, min(d.Workers, 64))), "--torch-threads", strconv.Itoa(max(0, min(d.TorchThreads, 128))), "--deep-batch-size", strconv.Itoa(max(0, min(d.DeepBatchSize, 128)))}
	env := append(modelservice.OfflineEnvironment(), "PYTHONUTF8=1", "PYTHONUNBUFFERED=1")
	zero := 0
	s.setPhase(active, "read", &zero, &p.count)
	var workerError Record
	tail, e := modelservice.RunCommand(ctx, modelservice.Command{Executable: s.pythonExecutable(), Args: args, Dir: filepath.Dir(d.AtlasScript), Env: env, Grace: time.Duration(d.ShutdownGraceSeconds * float64(time.Second))}, func(line string) {
		var event Record
		if json.Unmarshal([]byte(line), &event) != nil {
			return
		}
		switch text(event["type"]) {
		case "stage":
			s.setPhase(active, text(event["stage"]), nil, nil)
		case "progress":
			var done, total *int
			if v, ok := event["done"]; ok && v != nil {
				n := int(number(v))
				done = &n
			}
			if v, ok := event["total"]; ok && v != nil {
				n := int(number(v))
				total = &n
			}
			s.setPhase(active, text(event["stage"]), done, total)
		case "error":
			workerError = event
		}
	})
	_ = writeBytes(filepath.Join(p.dir, "worker.log"), []byte(redaction.Text(tail, 4000)))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if e != nil || !regularFile(filepath.Join(p.dir, "atlas.json")) {
		if workerError != nil {
			code := text(workerError["code"])
			if code == "" {
				code = "internal"
			}
			message := redaction.Text(text(workerError["message"]), 500)
			if message == "" {
				message = "语义地图 worker 失败（" + code + "）"
			}
			return failure(500, "atlas_"+code, message)
		}
		message := redaction.Text(tail, 500)
		if message == "" {
			message = "语义地图 worker 失败"
		}
		return failure(500, "atlas_worker_failed", message)
	}
	return s.commit(ctx, active, p)
}
func (s *Service) commit(ctx context.Context, active *activeRun, p *prepared) error {
	payload, e := readRecord(filepath.Join(p.dir, "atlas.json"))
	if e != nil || number(payload["schema_version"]) != 1 {
		return failure(500, "atlas_output_invalid", "atlas.json 格式无效")
	}
	items, ok := payload["items"].([]any)
	if !ok {
		return failure(500, "atlas_output_invalid", "atlas.json 点位无效")
	}
	if v := payload["sprites"]; v != nil {
		sprites, ok := v.(map[string]any)
		if !ok {
			return failure(500, "atlas_output_invalid", "atlas.json 的雪碧图列表无效")
		}
		sheets, ok := sprites["sheets"].([]any)
		if !ok {
			return failure(500, "atlas_output_invalid", "atlas.json 的雪碧图列表无效")
		}
		for _, sheet := range sheets {
			if !sheetName.MatchString(text(sheet)) {
				return failure(500, "atlas_output_invalid", "atlas.json 的雪碧图列表无效")
			}
		}
	}
	if active.lens == LensStyle {
		actual := text(payload["repr_id"])
		if actual == "" {
			actual = text(object(payload["params"])["repr_id"])
		}
		if actual != "" && actual != text(active.options["repr_id"]) {
			if !validStyleRepr(text(active.options["repr_id"]), actual) {
				return failure(500, "atlas_output_invalid", "画风特征与当前模型不匹配")
			}
			active.options["repr_id"] = actual
			p.digest = Digest(p.inputs, active.options)
		}
	}
	changed, err := s.deps.Store.QueryRow(ctx, "SELECT 1 AS changed FROM dataset_image_heads WHERE dataset_id=? AND updated_at>? LIMIT 1", active.dataset, active.started)
	if err != nil {
		return err
	}
	if changed != nil {
		return failure(409, "image_version_changed", "图片版本已变化，请重新生成图谱")
	}
	previousCurrent := s.currentForLens(active.dataset, active.lens)
	previousLatest := s.latestForLens(active.dataset, active.lens)
	meta := Record{"schema_version": 1, "run_id": active.id, "dataset_id": active.dataset, "lens": active.lens, "started_at": active.started, "finished_at": now(), "input_digest": p.digest, "options": active.options, "inputs": p.inputs, "skipped": p.skipped}
	if e = writeJSON(filepath.Join(p.dir, "run.json"), meta); e != nil {
		return e
	}
	if e = os.Remove(p.job); e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if e = writeJSON(filepath.Join(s.root, active.dataset, latestPointerName(active.lens)), Record{"run_id": active.id}); e != nil {
		return e
	}
	if len(items) > 0 {
		if e = writeJSON(filepath.Join(s.root, active.dataset, currentPointerName(active.lens)), Record{"run_id": active.id}); e != nil {
			return e
		}
	}
	keep := s.allReferencedRuns(active.dataset)
	keep[active.id] = true
	if previousCurrent != "" {
		keep[previousCurrent] = true
	}
	if previousLatest != "" {
		keep[previousLatest] = true
	}
	s.prune(active.dataset, keep)
	return nil
}
