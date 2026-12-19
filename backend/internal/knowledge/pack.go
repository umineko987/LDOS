package knowledge

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ldos/backend/internal/activity"
	"ldos/backend/internal/downloads"
	"ldos/backend/internal/redaction"

	"golang.org/x/sys/unix"
	_ "modernc.org/sqlite"
)

const (
	defaultPackHFRevision = "main"
	defaultPackHFFilename = "knowledge.sqlite3"
	maxPackDownloadBytes  = 2 << 30 // 2 GiB safety cap
	packReadMaxOpenConns  = 4
)

// packHandle wraps a read-only SQLite pool with reference counting so
// hot-reloading or removing the pack never closes an active handle under an
// in-flight query.
type packHandle struct {
	db     *sql.DB
	meta   PackMeta
	counts PackCounts
	size   int64
	info   os.FileInfo

	mu      sync.Mutex
	refs    int
	retired bool
	closed  bool
}

func (h *packHandle) inc() {
	h.mu.Lock()
	h.refs++
	h.mu.Unlock()
}

func (h *packHandle) release() {
	h.mu.Lock()
	h.refs--
	shouldClose := h.retired && h.refs == 0 && !h.closed
	if shouldClose {
		h.closed = true
	}
	h.mu.Unlock()
	if shouldClose && h.db != nil {
		_ = h.db.Close()
	}
}

func (h *packHandle) retire() {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.retired = true
	shouldClose := h.refs == 0 && !h.closed
	if shouldClose {
		h.closed = true
	}
	h.mu.Unlock()
	if shouldClose && h.db != nil {
		_ = h.db.Close()
	}
}

func (s *Service) acquirePack() *packHandle {
	s.packMu.RLock()
	h := s.pack
	if h != nil {
		h.inc()
	}
	s.packMu.RUnlock()
	return h
}

func (s *Service) swapPack(next *packHandle) {
	s.packMu.Lock()
	old := s.pack
	s.pack = next
	s.packMu.Unlock()
	if old != nil {
		old.retire()
	}
}

func (s *Service) packPath() string {
	return filepath.Join(s.packDir, PackFileName)
}

// openAndValidatePack verifies SQLite integrity, schema_version, required
// tables, and FTS5 readability before opening a read-only pool.
func openAndValidatePack(ctx context.Context, path string) (*packHandle, error) {
	if err := rejectSymlinks(path); err != nil {
		return nil, err
	}
	f, err := openRegularNoFollow(path)
	if err != nil {
		return nil, err
	}
	info, statErr := f.Stat()
	_ = f.Close()
	if statErr != nil {
		return nil, statErr
	}
	if info.Size() == 0 {
		return nil, errors.New("knowledge pack file is empty")
	}

	db, err := sql.Open("sqlite", sqliteDSN(path, true))
	if err != nil {
		return nil, err
	}
	// Keep the validated connection bound to its inode across rename. A new
	// connection could resolve the staging path after it has disappeared or
	// read the next version through a retired handle's original path.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	var ok bool
	defer func() {
		if !ok {
			_ = db.Close()
		}
	}()

	var check string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&check); err != nil {
		return nil, fmt.Errorf("SQLite integrity check failed: %w", err)
	}
	if check != "ok" {
		return nil, fmt.Errorf("SQLite integrity check returned %q", check)
	}

	var meta PackMeta
	var sourcesRaw, manifestRaw string
	err = db.QueryRowContext(
		ctx,
		`SELECT schema_version, pack_version, built_at, sources_json, sha256_manifest FROM pack_meta LIMIT 1`,
	).Scan(&meta.SchemaVersion, &meta.PackVersion, &meta.BuiltAt, &sourcesRaw, &manifestRaw)
	if err != nil {
		return nil, fmt.Errorf("invalid pack_meta table: %w", err)
	}
	if meta.SchemaVersion != PackSchemaVersion {
		return nil, fmt.Errorf("unsupported knowledge pack schema_version %d (expected %d)", meta.SchemaVersion, PackSchemaVersion)
	}
	meta.Sources = safeJSONRaw(sourcesRaw, "[]")
	meta.SHA256Manifest = safeJSONRaw(manifestRaw, "{}")

	// Verify all required tables, required columns, and FTS5 virtual table are queryable.
	var counts PackCounts
	tableTargets := []struct {
		schemaQuery string
		countQuery  string
		dest        *int
		name        string
	}{
		{
			`SELECT canonical_tag, danbooru_category, lora_slot, category_l1, category_l2, parent_tag, post_count, other_names_json, image_action_hint, deprecated FROM tags LIMIT 0`,
			`SELECT COUNT(*) FROM tags`,
			&counts.Tags,
			"tags",
		},
		{
			`SELECT alias, canonical_tag FROM tag_aliases LIMIT 0`,
			`SELECT COUNT(*) FROM tag_aliases`,
			&counts.TagAliases,
			"tag_aliases",
		},
		{
			`SELECT antecedent, consequent FROM tag_implications LIMIT 0`,
			`SELECT COUNT(*) FROM tag_implications`,
			&counts.TagImplications,
			"tag_implications",
		},
		{
			`SELECT tag_a, tag_b, relation_group FROM tag_near_synonyms LIMIT 0`,
			`SELECT COUNT(*) FROM tag_near_synonyms`,
			&counts.TagNearSynonyms,
			"tag_near_synonyms",
		},
		{
			`SELECT canonical_tag, base_character, copyright, looks_json, outfit_json, core_tags_json, other_names_json, danbooru_count, solo_count, base_prior_tier, pixiv_tags_json, wiki_url FROM characters LIMIT 0`,
			`SELECT COUNT(*) FROM characters`,
			&counts.Characters,
			"characters",
		},
		{
			`SELECT canonical_tag, other_names_json, danbooru_count, e621_count, base_prior_tier, is_banned, pixiv_tags_json, urls_json, wiki_url FROM artists LIMIT 0`,
			`SELECT COUNT(*) FROM artists`,
			&counts.Artists,
			"artists",
		},
	}
	for _, t := range tableTargets {
		rows, err := db.QueryContext(ctx, t.schemaQuery)
		if err != nil {
			return nil, fmt.Errorf("knowledge pack table %s missing required columns: %w", t.name, err)
		}
		_ = rows.Close()
		if err := db.QueryRowContext(ctx, t.countQuery).Scan(t.dest); err != nil {
			return nil, fmt.Errorf("knowledge pack missing or unreadable table %s: %w", t.name, err)
		}
	}
	ftsRows, err := db.QueryContext(ctx, `SELECT entity_kind, canonical_tag, base_character, copyright, other_names FROM entity_fts LIMIT 0`)
	if err != nil {
		return nil, fmt.Errorf("knowledge pack entity_fts missing required columns: %w", err)
	}
	_ = ftsRows.Close()
	var ftsCount int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM entity_fts").Scan(&ftsCount); err != nil {
		return nil, fmt.Errorf("knowledge pack entity_fts table unreadable: %w", err)
	}
	if ftsCount != counts.Characters+counts.Artists {
		return nil, errors.New("knowledge pack entity_fts row count mismatch")
	}
	var hit int
	if err := db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM entity_fts WHERE entity_fts MATCH 'ldos')").Scan(&hit); err != nil {
		return nil, fmt.Errorf("knowledge pack FTS5 index unreadable: %w", err)
	}

	ok = true
	return &packHandle{
		db:     db,
		meta:   meta,
		counts: counts,
		size:   info.Size(),
		info:   info,
	}, nil
}

// openLivePackPool opens a fresh read-only SQLite pool directly on targetPath
// after atomic rename, verifies that the published regular file matches the
// validated staging inode and size, and warms a connection before swapping.
func openLivePackPool(
	ctx context.Context,
	targetPath string,
	stagedInfo os.FileInfo,
	meta PackMeta,
	counts PackCounts,
	size int64,
) (*packHandle, error) {
	if err := rejectSymlinks(targetPath); err != nil {
		return nil, err
	}
	f, err := openRegularNoFollow(targetPath)
	if err != nil {
		return nil, err
	}
	liveInfo, statErr := f.Stat()
	_ = f.Close()
	if statErr != nil {
		return nil, statErr
	}
	if stagedInfo == nil || !os.SameFile(stagedInfo, liveInfo) || liveInfo.Size() != size {
		return nil, errors.New("published knowledge pack identity changed after rename")
	}

	liveDB, err := sql.Open("sqlite", sqliteDSN(targetPath, true))
	if err != nil {
		return nil, err
	}
	liveDB.SetMaxOpenConns(packReadMaxOpenConns)
	liveDB.SetMaxIdleConns(packReadMaxOpenConns)

	var ok bool
	defer func() {
		if !ok {
			_ = liveDB.Close()
		}
	}()

	if err := liveDB.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("failed to ping live knowledge pack: %w", err)
	}
	var version string
	if err := liveDB.QueryRowContext(ctx, "SELECT pack_version FROM pack_meta LIMIT 1").Scan(&version); err != nil {
		return nil, fmt.Errorf("failed to query live knowledge pack: %w", err)
	}
	if version != meta.PackVersion {
		return nil, fmt.Errorf("published knowledge pack version mismatch: got %q, want %q", version, meta.PackVersion)
	}

	ok = true
	return &packHandle{
		db:     liveDB,
		meta:   meta,
		counts: counts,
		size:   size,
		info:   liveInfo,
	}, nil
}

func safeJSONRaw(raw, fallback string) json.RawMessage {
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" && json.Valid([]byte(trimmed)) {
		return json.RawMessage(trimmed)
	}
	return json.RawMessage(fallback)
}

// loadInitialPack attempts to open an existing knowledge.sqlite3 on startup.
// Missing packs are completely normal (graceful degradation).
func (s *Service) loadInitialPack(ctx context.Context) {
	path := s.packPath()
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return
	}
	handle, err := openAndValidatePack(ctx, path)
	if err != nil {
		s.stateMu.Lock()
		s.lastError = redaction.Text(err.Error(), 400)
		s.stateMu.Unlock()
		return
	}
	handle.db.SetMaxOpenConns(packReadMaxOpenConns)
	handle.db.SetMaxIdleConns(packReadMaxOpenConns)
	s.swapPack(handle)
}

// InstallOrUpdate stages a knowledge pack from a local file, direct URL, or HF
// dataset repo, validates its SHA-256 and SQLite+FTS5 schema, atomically swaps
// knowledge.sqlite3 in place, and hot-reloads the read-only DB pool.
func (s *Service) InstallOrUpdate(ctx context.Context, req InstallPackRequest) (Status, error) {
	req.Mode = strings.ToLower(strings.TrimSpace(req.Mode))
	req.URL = strings.TrimSpace(req.URL)
	req.HFRepo = strings.TrimSpace(req.HFRepo)
	req.HFRevision = strings.TrimSpace(req.HFRevision)
	req.HFFilename = strings.TrimSpace(req.HFFilename)
	req.LocalPath = strings.TrimSpace(req.LocalPath)
	req.ExpectedSHA256 = strings.ToLower(strings.TrimSpace(req.ExpectedSHA256))

	sourcesSet := 0
	if req.URL != "" {
		sourcesSet++
	}
	if req.HFRepo != "" {
		sourcesSet++
	}
	if req.LocalPath != "" {
		sourcesSet++
	}
	switch req.Mode {
	case "":
		if sourcesSet != 1 {
			return Status{}, validationError("必须指定且仅指定 url、hf_repo 或 local_path 之一")
		}
	case "official":
		if sourcesSet != 0 {
			return Status{}, validationError("mode=official 不能同时指定 url、hf_repo 或 local_path")
		}
		var pin string
		req.URL, pin, _ = s.officialPackConfig()
		if pin != "" && req.URL != "" {
			if req.ExpectedSHA256 != "" && req.ExpectedSHA256 != pin {
				return Status{}, validationError("指定的 SHA-256 与官方配置不一致")
			}
			req.ExpectedSHA256 = pin
		}
	case "remote":
		if req.LocalPath != "" || (req.URL == "") == (req.HFRepo == "") {
			return Status{}, validationError("mode=remote 时必须指定且仅指定 url 或 hf_repo 之一")
		}
	case "local_file":
		if req.LocalPath == "" || req.URL != "" || req.HFRepo != "" {
			return Status{}, validationError("mode=local_file 时必须仅指定 local_path")
		}
	case "seed_minimal":
		if sourcesSet != 0 {
			return Status{}, validationError("mode=seed_minimal 不能同时指定 url、hf_repo 或 local_path")
		}
	case "build", "fetch_hf":
		return Status{}, validationError("客户端在线从 HuggingFace CSV 编译知识包（mode=" + req.Mode + "）已下线，请改用预编译知识包（mode=official、remote 或 local_file）")
	default:
		return Status{}, validationError("mode 必须为 official、remote、local_file 或 seed_minimal")
	}
	if req.ExpectedSHA256 != "" {
		if len(req.ExpectedSHA256) != 64 {
			return Status{}, validationError("expected_sha256 必须为 64 位十六进制 SHA-256")
		}
		if _, err := hex.DecodeString(req.ExpectedSHA256); err != nil {
			return Status{}, validationError("expected_sha256 必须为有效十六进制字符串")
		}
	}

	if !s.installMu.TryLock() {
		return Status{}, failure(http.StatusConflict, "knowledge_pack_busy", "知识包正在安装或更新中")
	}
	defer s.installMu.Unlock()

	s.stateMu.Lock()
	s.installing = true
	s.installMessage = "正在准备知识包安装"
	s.lastError = ""
	s.stateMu.Unlock()

	jobID := s.startActivityJob("knowledge_pack_install", "安装领域知识包", map[string]string{"target": "knowledge_pack"})
	finishStatus := activity.StatusSucceeded
	finishMsg := "知识包安装完成"
	defer func() {
		s.stateMu.Lock()
		s.installing = false
		s.installMessage = ""
		s.stateMu.Unlock()
		s.finishActivityJob(jobID, finishStatus, finishMsg)
	}()

	failInstall := func(status int, code, msg string, secrets ...string) (Status, error) {
		safe := redaction.Text(msg, 400, secrets...)
		finishStatus = activity.StatusFailed
		finishMsg = safe
		s.stateMu.Lock()
		s.lastError = safe
		s.stateMu.Unlock()
		return Status{}, failure(status, code, safe)
	}

	dir, err := openPrivateDirectory(s.packDir, true)
	if err != nil {
		return failInstall(http.StatusInternalServerError, "knowledge_pack_path_error", "无法创建知识包目录: "+err.Error())
	}
	defer dir.Close()
	dirFD := int(dir.Fd())
	targetPath := s.packPath()
	if err := rejectSymlinks(targetPath); err != nil {
		return failInstall(http.StatusBadRequest, "knowledge_pack_unsafe_path", err.Error())
	}

	stagingName := "." + PackFileName + "." + rand.Text() + ".part"
	stagingPath := filepath.Join(s.packDir, stagingName)
	defer unix.Unlinkat(dirFD, stagingName, 0)

	var manifest *packManifest
	var secrets []string
	var computedSHA string
	var stageErr error

	if req.Mode == "seed_minimal" {
		s.setInstallProgress(jobID, "正在构建内置基线知识包", 0, 0)
		computedSHA, stageErr = s.buildPackToStaging(ctx, stagingPath, secrets)
		if stageErr != nil {
			var apiErr *Error
			if errors.As(stageErr, &apiErr) {
				return failInstall(apiErr.Status, apiErr.Code, apiErr.Message, secrets...)
			}
			return failInstall(http.StatusBadGateway, "knowledge_pack_build_failed", "构建知识包失败: "+stageErr.Error(), secrets...)
		}
	} else if req.LocalPath != "" {
		s.setInstallProgress(jobID, "正在校验并暂存本地知识包", 0, 0)
		computedSHA, stageErr = stageLocalPackFile(ctx, req.LocalPath, stagingPath)
		if stageErr != nil {
			status := http.StatusBadRequest
			if errors.Is(stageErr, os.ErrNotExist) {
				status = http.StatusNotFound
			}
			return failInstall(status, "knowledge_pack_import_failed", "导入本地知识包失败: "+stageErr.Error())
		}
	} else {
		var env downloads.Environment
		if s.downloads != nil {
			var err error
			env, err = s.downloads.Resolve(ctx, "knowledge-pack-"+rand.Text(), downloads.Overrides{})
			if err != nil {
				return failInstall(http.StatusServiceUnavailable, "knowledge_pack_download_env_failed", "解析下载环境失败: "+err.Error())
			}
			defer func() {
				_ = s.downloads.Release(context.WithoutCancel(ctx), env)
			}()
		}
		if env.Token != nil && *env.Token != "" {
			secrets = append(secrets, *env.Token)
		}
		if env.Proxy != nil && *env.Proxy != "" {
			secrets = append(secrets, *env.Proxy)
		}

		client, err := s.packHTTPClient(env)
		if err != nil {
			return failInstall(http.StatusUnprocessableEntity, "invalid_download_proxy", err.Error(), secrets...)
		}
		defer client.CloseIdleConnections()
		if req.Mode == "official" && req.URL == "" {
			s.setInstallProgress(jobID, "正在检查官方词库版本", 0, 0)
			manifest, err = fetchManifest(ctx, client)
			if err != nil {
				return failInstall(http.StatusBadGateway, "knowledge_manifest_failed", err.Error(), secrets...)
			}
			if req.ExpectedSHA256 != "" && req.ExpectedSHA256 != manifest.SHA256 {
				return failInstall(http.StatusBadGateway, "knowledge_pack_checksum_mismatch", "指定的 SHA-256 与官方清单不一致")
			}
			req.URL, req.ExpectedSHA256 = manifest.URL, manifest.SHA256
			if err = s.cache.RecordPackCheck(ctx, s.now().Unix(), manifest.Version); err != nil {
				return failInstall(http.StatusInternalServerError, "knowledge_check_store_failed", err.Error(), secrets...)
			}
		}
		downloadURL, sendHFToken, err := resolvePackDownloadURL(req, env)
		if err != nil {
			return failInstall(http.StatusUnprocessableEntity, "invalid_pack_url", err.Error(), secrets...)
		}
		token := ""
		if manifest == nil && sendHFToken && env.Token != nil {
			token = *env.Token
		}
		s.setInstallProgress(jobID, "正在下载知识包", 0, 0)
		computedSHA, stageErr = downloadPackToStaging(ctx, client, downloadURL, stagingPath, token, func(done, total int64) {
			s.setInstallProgress(jobID, "正在下载知识包", int(done), int(total))
		})
		if stageErr != nil {
			return failInstall(http.StatusBadGateway, "knowledge_pack_download_failed", "下载知识包失败: "+stageErr.Error(), secrets...)
		}
	}

	if req.ExpectedSHA256 != "" && computedSHA != req.ExpectedSHA256 {
		return failInstall(http.StatusBadGateway, "knowledge_pack_checksum_mismatch", "知识包 SHA-256 校验不匹配")
	}

	sqliteStagingPath := stagingPath
	isGzip, gzProbeErr := isGzipFile(stagingPath)
	if gzProbeErr != nil {
		return failInstall(http.StatusInternalServerError, "knowledge_pack_probe_failed", "读取暂存知识包失败: "+gzProbeErr.Error())
	}
	if manifest != nil {
		info, err := os.Lstat(stagingPath)
		if err != nil || !isGzip || info.Size() != manifest.CompressedBytes {
			return failInstall(http.StatusUnprocessableEntity, "knowledge_pack_size_mismatch", "词库压缩包与官方清单不一致")
		}
	}
	if isGzip {
		s.setInstallProgress(jobID, "正在解压 Gzip 知识包", 0, 0)
		decompressedPath := filepath.Join(s.packDir, "."+PackFileName+"."+rand.Text()+".sqlite.part")
		defer unix.Unlinkat(dirFD, filepath.Base(decompressedPath), 0)
		if err := decompressGzipPack(ctx, stagingPath, decompressedPath); err != nil {
			return failInstall(http.StatusUnprocessableEntity, "knowledge_pack_invalid_gzip", "解压 Gzip 知识包失败: "+err.Error())
		}
		sqliteStagingPath = decompressedPath
	}

	s.setInstallProgress(jobID, "正在校验知识包 SQLite 与 FTS5 结构", 0, 0)
	probeHandle, err := openAndValidatePack(ctx, sqliteStagingPath)
	if err != nil {
		return failInstall(http.StatusUnprocessableEntity, "knowledge_pack_invalid_schema", "知识包结构校验失败: "+err.Error())
	}
	defer func() {
		if probeHandle != nil {
			probeHandle.retire()
		}
	}()
	if manifest != nil && (manifest.Version != probeHandle.meta.PackVersion || manifest.UncompressedBytes != probeHandle.size ||
		manifest.TagCount != probeHandle.counts.Tags || manifest.EntityCount != probeHandle.counts.Characters+probeHandle.counts.Artists) {
		return failInstall(http.StatusUnprocessableEntity, "knowledge_pack_manifest_mismatch", "词库版本、大小或条目数量与官方清单不一致")
	}
	if err := ctx.Err(); err != nil {
		return failInstall(http.StatusRequestTimeout, "knowledge_pack_cancelled", err.Error())
	}
	if err := rejectSymlinks(targetPath); err != nil {
		return failInstall(http.StatusBadRequest, "knowledge_pack_unsafe_path", err.Error())
	}
	if err := unix.Renameat(dirFD, filepath.Base(sqliteStagingPath), dirFD, PackFileName); err != nil {
		return failInstall(http.StatusInternalServerError, "knowledge_pack_publish_failed", "发布知识包失败: "+err.Error())
	}
	meta := probeHandle.meta
	counts := probeHandle.counts
	size := probeHandle.size
	stagedInfo := probeHandle.info
	probeHandle.retire()
	probeHandle = nil

	liveHandle, err := openLivePackPool(ctx, targetPath, stagedInfo, meta, counts, size)
	if err != nil {
		return failInstall(http.StatusInternalServerError, "knowledge_pack_publish_failed", "打开已发布知识包失败: "+err.Error())
	}
	s.swapPack(liveHandle)
	status := s.Status(ctx)
	status.Installing, status.InstallMessage = false, ""
	return status, nil
}

// Remove retires the active read-only pool and removes knowledge.sqlite3 from disk.
func (s *Service) Remove(ctx context.Context) (Status, error) {
	if !s.installMu.TryLock() {
		return Status{}, failure(http.StatusConflict, "knowledge_pack_busy", "知识包正在安装或更新中")
	}
	defer s.installMu.Unlock()

	target := s.packPath()
	if err := rejectSymlinks(target); err != nil {
		return Status{}, failure(http.StatusBadRequest, "knowledge_pack_unsafe_path", err.Error())
	}

	s.swapPack(nil)
	for _, candidate := range []string{target, target + "-wal", target + "-shm"} {
		if err := os.Remove(candidate); err != nil && !errors.Is(err, os.ErrNotExist) {
			return Status{}, failure(http.StatusInternalServerError, "knowledge_pack_remove_failed", "移除知识包失败: "+err.Error())
		}
	}
	s.stateMu.Lock()
	s.lastError = ""
	s.stateMu.Unlock()
	return s.Status(ctx), nil
}

func resolvePackDownloadURL(req InstallPackRequest, env downloads.Environment) (string, bool, error) {
	raw := req.URL
	sendHFToken := false
	if raw == "" {
		sendHFToken = true
		repo := strings.Trim(req.HFRepo, "/")
		if repo == "" || strings.Contains(repo, "..") || strings.ContainsAny(repo, " \t\r\n?#@") {
			return "", false, errors.New("hf_repo 格式无效")
		}
		rev := req.HFRevision
		if rev == "" {
			rev = defaultPackHFRevision
		}
		if strings.Contains(rev, "..") || strings.ContainsAny(rev, " /\t\r\n?#@") {
			return "", false, errors.New("hf_revision 格式无效")
		}
		file := req.HFFilename
		if file == "" {
			file = defaultPackHFFilename
		}
		if strings.Contains(file, "..") || strings.HasPrefix(file, "/") || strings.ContainsAny(file, "\t\r\n?#@") {
			return "", false, errors.New("hf_filename 格式无效")
		}
		endpoint := "https://huggingface.co"
		if env.HFEndpoint != nil && strings.TrimSpace(*env.HFEndpoint) != "" {
			endpoint = strings.TrimRight(strings.TrimSpace(*env.HFEndpoint), "/")
		}
		raw = endpoint + "/datasets/" + repo + "/resolve/" + url.PathEscape(rev) + "/" + file
	} else {
		if strings.HasPrefix(raw, "https://huggingface.co/") {
			sendHFToken = true
			if env.HFEndpoint != nil && strings.TrimSpace(*env.HFEndpoint) != "" {
				raw = strings.TrimRight(strings.TrimSpace(*env.HFEndpoint), "/") + strings.TrimPrefix(raw, "https://huggingface.co")
			}
		} else if env.HFEndpoint != nil && strings.TrimSpace(*env.HFEndpoint) != "" {
			mirrorBase := strings.TrimRight(strings.TrimSpace(*env.HFEndpoint), "/") + "/"
			if strings.HasPrefix(raw, mirrorBase) {
				sendHFToken = true
			}
		}
	}

	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.User != nil {
		return "", false, errors.New("知识包下载地址必须为合法 HTTP(S) URL 且不能包含凭据")
	}
	return parsed.String(), sendHFToken, nil
}

func (s *Service) packHTTPClient(env downloads.Environment) (*http.Client, error) {
	if s.opts.PackHTTPClient != nil {
		return s.opts.PackHTTPClient(env)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.ResponseHeaderTimeout = 120 * time.Second
	if env.Proxy != nil && strings.TrimSpace(*env.Proxy) != "" {
		parsed, err := url.Parse(strings.TrimSpace(*env.Proxy))
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.Port() == "" {
			return nil, errors.New("下载代理地址无效")
		}
		transport.Proxy = http.ProxyURL(parsed)
	}
	return &http.Client{Transport: transport, Timeout: 30 * time.Minute}, nil
}

func stageLocalPackFile(ctx context.Context, srcPath, dstPath string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	src, err := openRegularNoFollow(srcPath)
	if err != nil {
		return "", err
	}
	defer src.Close()

	dst, err := createStagingFile(dstPath)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(dst, h), io.LimitReader(src, maxPackDownloadBytes+1))
	if copyErr == nil && written > maxPackDownloadBytes {
		copyErr = errors.New("knowledge pack exceeds maximum allowed size")
	}
	syncErr := dst.Sync()
	closeErr := dst.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if syncErr != nil {
		return "", syncErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func downloadPackToStaging(
	ctx context.Context,
	client *http.Client,
	targetURL, dstPath, token string,
	progress func(done, total int64),
) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "ldos-knowledge-pack/1.0")
	req.Header.Set("Accept-Encoding", "identity")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("knowledge pack download HTTP %d", resp.StatusCode)
	}

	dst, err := createStagingFile(dstPath)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	buf := make([]byte, 256<<10)
	var done int64
	total := max(int64(0), resp.ContentLength)
	if progress != nil {
		progress(done, total)
	}
	var readErr error
	for {
		if readErr = ctx.Err(); readErr != nil {
			break
		}
		var n int
		n, readErr = resp.Body.Read(buf)
		if n > 0 {
			if done+int64(n) > maxPackDownloadBytes {
				readErr = errors.New("knowledge pack exceeds maximum allowed size")
				break
			}
			if _, wErr := dst.Write(buf[:n]); wErr != nil {
				readErr = wErr
				break
			}
			_, _ = h.Write(buf[:n])
			done += int64(n)
			if progress != nil {
				progress(done, total)
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				readErr = nil
			}
			break
		}
	}
	if readErr == nil {
		readErr = dst.Sync()
	}
	if cErr := dst.Close(); readErr == nil {
		readErr = cErr
	}
	if readErr != nil {
		return "", readErr
	}
	if resp.ContentLength >= 0 && done != resp.ContentLength {
		return "", io.ErrUnexpectedEOF
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func isGzipFile(path string) (bool, error) {
	f, err := openRegularNoFollow(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var magic [2]byte
	n, err := io.ReadFull(f, magic[:])
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return false, nil
		}
		return false, err
	}
	return n == 2 && magic[0] == 0x1f && magic[1] == 0x8b, nil
}

func decompressGzipPack(ctx context.Context, srcPath, dstPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	src, err := openRegularNoFollow(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()

	gz, err := gzip.NewReader(src)
	if err != nil {
		return err
	}
	defer gz.Close()

	dst, err := createStagingFile(dstPath)
	if err != nil {
		return err
	}
	buf := make([]byte, 256<<10)
	var written int64
	var copyErr error
	for {
		if copyErr = ctx.Err(); copyErr != nil {
			break
		}
		n, rErr := gz.Read(buf)
		if n > 0 {
			if written+int64(n) > maxPackDownloadBytes {
				copyErr = errors.New("decompressed knowledge pack exceeds maximum allowed size")
				break
			}
			if _, wErr := dst.Write(buf[:n]); wErr != nil {
				copyErr = wErr
				break
			}
			written += int64(n)
		}
		if rErr != nil {
			if errors.Is(rErr, io.EOF) {
				copyErr = nil
			} else {
				copyErr = rErr
			}
			break
		}
	}
	gzCloseErr := gz.Close()
	if copyErr == nil {
		copyErr = gzCloseErr
	}
	if copyErr == nil {
		copyErr = dst.Sync()
	}
	if cErr := dst.Close(); copyErr == nil {
		copyErr = cErr
	}
	return copyErr
}

func (s *Service) resolveBuildPython() (string, error) {
	candidates := []string{}
	if s.opts.PythonExecutable != nil {
		if v := strings.TrimSpace(s.opts.PythonExecutable()); v != "" {
			candidates = append(candidates, v)
		}
	}
	if v := strings.TrimSpace(s.defaultPython); v != "" {
		candidates = append(candidates, v)
	}
	for _, candidate := range candidates {
		if st, err := os.Stat(candidate); err == nil && st.Mode().IsRegular() {
			return candidate, nil
		}
	}
	if found, err := exec.LookPath("python3"); err == nil && found != "" {
		return found, nil
	}
	return "", failure(http.StatusServiceUnavailable, "knowledge_pack_python_missing", "找不到可用的 Python 3 解释器以构建知识包")
}

func (s *Service) buildPackToStaging(
	ctx context.Context,
	stagingPath string,
	secrets []string,
) (string, error) {
	scriptPath := strings.TrimSpace(s.buildScript)
	if scriptPath == "" {
		return "", failure(http.StatusServiceUnavailable, "knowledge_pack_builder_missing", "未配置知识包构建脚本")
	}
	if err := rejectSymlinks(scriptPath); err != nil {
		return "", failure(http.StatusBadRequest, "knowledge_pack_unsafe_path", err.Error())
	}
	st, err := os.Lstat(scriptPath)
	if err != nil || !st.Mode().IsRegular() {
		return "", failure(http.StatusNotFound, "knowledge_pack_builder_missing", "知识包构建脚本不存在")
	}
	pythonExe, err := s.resolveBuildPython()
	if err != nil {
		return "", err
	}

	args := []string{scriptPath, "--output", stagingPath, "--seed-minimal", "--json"}

	cmdEnv := []string{"PYTHONUTF8=1", "PYTHONUNBUFFERED=1"}
	for _, key := range []string{"PATH", "HOME", "TMPDIR", "LANG", "LC_ALL", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if val, ok := os.LookupEnv(key); ok {
			cmdEnv = append(cmdEnv, key+"="+val)
		}
	}

	cmd := exec.CommandContext(ctx, pythonExe, args...)
	cmd.Env = cmdEnv
	output, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		msg := strings.TrimSpace(string(output))
		if msg == "" {
			msg = err.Error()
		}
		return "", failure(http.StatusBadGateway, "knowledge_pack_build_failed", "构建知识包失败: "+redaction.Text(msg, 350, secrets...))
	}

	if err := rejectSymlinks(stagingPath); err != nil {
		return "", err
	}
	f, err := openRegularNoFollow(stagingPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	written, err := io.Copy(h, io.LimitReader(f, maxPackDownloadBytes+1))
	if err != nil {
		return "", err
	}
	if written > maxPackDownloadBytes {
		return "", errors.New("knowledge pack exceeds maximum allowed size")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
