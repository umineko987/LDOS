package knowledge

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ldos/backend/internal/activity"
	"ldos/backend/internal/config"
	"ldos/backend/internal/downloads"
)

func buildMinimalSeedPack(t *testing.T, packVersion string) (string, string) {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	scriptPath := filepath.Join(repoRoot, "scripts", "build-knowledge-pack.py")
	outPath := filepath.Join(t.TempDir(), "seed-"+packVersion+".sqlite3")
	cmd := exec.Command(
		"python3",
		scriptPath,
		"--seed-minimal",
		"--output", outPath,
		"--pack-version", packVersion,
		"--built-at", "2026-04-01T00:00:00Z",
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build-knowledge-pack.py failed: %v\n%s", err, string(output))
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read compiled pack: %v", err)
	}
	sum := sha256.Sum256(raw)
	return outPath, hex.EncodeToString(sum[:])
}

func newTestService(t *testing.T, opts Options) (*Service, string, string, string) {
	t.Helper()
	root := t.TempDir()
	runtimeDir := filepath.Join(root, "runtime")
	settingsDir := filepath.Join(root, "settings")
	modelsDir := filepath.Join(root, "models")
	if opts.PackDir == "" {
		opts.PackDir = filepath.Join(modelsDir, "knowledge")
	}
	if opts.DanbooruRatePath == "" {
		opts.DisableRateLimit = true
	}
	settings := config.Settings{
		RuntimeDir:  runtimeDir,
		SettingsDir: settingsDir,
		Dedup:       config.Dedup{ModelDir: modelsDir},
	}
	svc, err := New(context.Background(), Dependencies{
		Settings: settings,
		Options:  opts,
	})
	if err != nil {
		t.Fatalf("New knowledge service: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc, runtimeDir, settingsDir, modelsDir
}

func TestGracefulDegradationWhenUninstalled(t *testing.T) {
	svc, _, _, _ := newTestService(t, Options{})
	ctx := context.Background()

	st := svc.Status(ctx)
	if st.Installed {
		t.Fatalf("expected installed=false, got true")
	}
	if st.Meta != nil {
		t.Fatalf("expected nil meta when uninstalled")
	}

	searchRes, err := svc.SearchEntities(ctx, "初音未来", "", 20)
	if err != nil {
		t.Fatalf("SearchEntities failed when uninstalled: %v", err)
	}
	if searchRes.Installed || len(searchRes.Items) != 0 {
		t.Fatalf("expected empty uninstalled search result, got %+v", searchRes)
	}

	ent, err := svc.GetEntity(ctx, "character", "hatsune_miku")
	if err != nil {
		t.Fatalf("GetEntity failed when uninstalled: %v", err)
	}
	if ent.Installed || ent.Found || ent.BasePriorTier != TierUnlisted {
		t.Fatalf("unexpected uninstalled entity: %+v", ent)
	}

	// Fallback critical tags must still protect strong-Booru composition & anti-pattern tags.
	resolved, err := svc.ResolveTags(ctx, ResolveTagsRequest{
		Tags: []string{"1girl", "solo", "looking_at_viewer", "simple_background", "chibi", "unknown_xyz_tag"},
	})
	if err != nil {
		t.Fatalf("ResolveTags failed when uninstalled: %v", err)
	}
	if resolved.Installed {
		t.Fatalf("expected installed=false")
	}
	if resolved.ByTag["1girl"].LoraSlot != SlotSceneComposition {
		t.Fatalf("1girl fallback slot = %q, want %q", resolved.ByTag["1girl"].LoraSlot, SlotSceneComposition)
	}
	if resolved.ByTag["simple_background"].LoraSlot != SlotEnvironmentLighting {
		t.Fatalf("simple_background fallback slot = %q", resolved.ByTag["simple_background"].LoraSlot)
	}
	if resolved.ByTag["chibi"].ImageActionHint != ActionExcludeImage {
		t.Fatalf("chibi fallback image_action_hint = %q, want %q", resolved.ByTag["chibi"].ImageActionHint, ActionExcludeImage)
	}
	if resolved.ByTag["unknown_xyz_tag"].Found || resolved.ByTag["unknown_xyz_tag"].Source != "unknown" {
		t.Fatalf("unexpected unknown tag resolution: %+v", resolved.ByTag["unknown_xyz_tag"])
	}
}

func TestPythonBuiltPackImportHotReloadAndRemove(t *testing.T) {
	packV1, shaV1 := buildMinimalSeedPack(t, "seed-1.0.0")
	packV2, shaV2 := buildMinimalSeedPack(t, "seed-2.0.0")

	bus := activity.NewBus(0)
	defer bus.Close()
	jobs := activity.NewRegistry(bus)

	root := t.TempDir()
	svc, err := New(context.Background(), Dependencies{
		Settings: config.Settings{
			RuntimeDir:  filepath.Join(root, "runtime"),
			SettingsDir: filepath.Join(root, "settings"),
			Dedup:       config.Dedup{ModelDir: filepath.Join(root, "models")},
		},
		Jobs:    jobs,
		Options: Options{DisableRateLimit: true},
	})
	if err != nil {
		t.Fatalf("New service: %v", err)
	}
	defer svc.Close()

	ctx := context.Background()
	st, err := svc.InstallOrUpdate(ctx, InstallPackRequest{LocalPath: packV1, ExpectedSHA256: shaV1})
	if err != nil {
		t.Fatalf("InstallOrUpdate v1: %v", err)
	}
	if !st.Installed || st.Meta == nil || st.Meta.PackVersion != "seed-1.0.0" {
		t.Fatalf("unexpected v1 status: %+v", st)
	}
	if st.Counts.Tags < 300 || st.Counts.Characters < 10 || st.Counts.Artists < 10 {
		t.Fatalf("unexpected v1 counts: %+v", st.Counts)
	}
	info, err := os.Stat(st.PackPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 pack permissions, got err=%v mode=%v", err, info.Mode().Perm())
	}
	// Verify activity job recorded.
	allJobs := jobs.List()
	if len(allJobs) == 0 || allJobs[0].Status != activity.StatusSucceeded {
		t.Fatalf("expected succeeded activity job, got %+v", allJobs)
	}

	// Verify multilingual CN/JP/EN FTS5 + CJK infix + alias search.
	for _, tc := range []struct {
		query string
		kind  string
		want  string
	}{
		{"初音未来", "character", "hatsune_miku"},
		{"未来", "character", "hatsune_miku"}, // CJK infix fallback
		{"フリーレン", "character", "frieren"},
		{"芙莉莲", "character", "frieren"},
		{"mika", "artist", "mika_pikazo"},
		{"望月", "artist", "mochizuki_kei"},
		{"saber", "character", "artoria_pendragon_(fate)"},
		{"hoshino_(blue_archive)", "character", "hoshino_(blue_archive)"},
		{"bang_dream!", "character", "chihaya_anon"},
	} {
		res, err := svc.SearchEntities(ctx, tc.query, tc.kind, 20)
		if err != nil {
			t.Fatalf("SearchEntities(%q): %v", tc.query, err)
		}
		found := false
		for _, item := range res.Items {
			if item.CanonicalTag == tc.want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("SearchEntities(%q, %q) missed %q; got %+v", tc.query, tc.kind, tc.want, res.Items)
		}
	}

	// Verify character variants and alias resolution on GetEntity.
	miku, err := svc.GetEntity(ctx, "character", "hatsune_miku")
	if err != nil || !miku.Found || miku.BasePriorTier != TierStrong {
		t.Fatalf("GetEntity(hatsune_miku) = %+v, err=%v", miku, err)
	}
	variantTags := make([]string, 0, len(miku.Variants))
	for _, v := range miku.Variants {
		variantTags = append(variantTags, v.CanonicalTag)
	}
	if !slices.Contains(variantTags, "hatsune_miku_(append)") || !slices.Contains(variantTags, "racing_miku") {
		t.Fatalf("expected miku variants, got %v", variantTags)
	}
	saber, err := svc.GetEntity(ctx, "character", "saber")
	if err != nil || !saber.Found || saber.CanonicalTag != "artoria_pendragon_(fate)" {
		t.Fatalf("expected alias saber -> artoria_pendragon_(fate), got %+v err=%v", saber, err)
	}

	// Verify ResolveTags batch lookup with aliases, implications, near_synonyms, CN/JP names, and exclude_image.
	batch, err := svc.ResolveTags(ctx, ResolveTagsRequest{
		Tags: []string{"1 Girl", "white_background", "grayscale", "chibi", "long_hair"},
	})
	if err != nil {
		t.Fatalf("ResolveTags: %v", err)
	}
	if batch.ByTag["1 Girl"].CanonicalTag != "1girl" || batch.ByTag["1 Girl"].AliasOf != "1girl" || batch.ByTag["1 Girl"].LoraSlot != SlotSceneComposition {
		t.Fatalf("unexpected 1 Girl resolution: %+v", batch.ByTag["1 Girl"])
	}
	if !slices.Contains(batch.ByTag["white_background"].Implies, "simple_background") {
		t.Fatalf("expected white_background implies simple_background, got %+v", batch.ByTag["white_background"])
	}
	gray := batch.ByTag["grayscale"]
	if gray.CanonicalTag != "greyscale" || gray.ImageActionHint != ActionExcludeImage || !slices.Contains(gray.NearSynonyms, "monochrome") {
		t.Fatalf("unexpected grayscale resolution: %+v", gray)
	}
	if !slices.Contains(batch.ByTag["long_hair"].OtherNames, "长发") {
		t.Fatalf("expected CN other_name 长发 on long_hair, got %+v", batch.ByTag["long_hair"].OtherNames)
	}

	// Concurrent hot-reload from v1 -> v2 under active reader load.
	var wg sync.WaitGroup
	stopReaders := make(chan struct{})
	readerErrs := make(chan error, 16)
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stopReaders:
					return
				default:
					if _, err := svc.ResolveTags(ctx, ResolveTagsRequest{Tags: []string{"1girl", "frieren", "chibi"}}); err != nil {
						readerErrs <- err
						return
					}
					if _, err := svc.SearchEntities(ctx, "初音", "character", 5); err != nil {
						readerErrs <- err
						return
					}
				}
			}
		}()
	}

	st2, err := svc.InstallOrUpdate(ctx, InstallPackRequest{LocalPath: packV2, ExpectedSHA256: shaV2})
	close(stopReaders)
	wg.Wait()
	close(readerErrs)
	for rErr := range readerErrs {
		t.Fatalf("concurrent reader error during hot-reload: %v", rErr)
	}
	if err != nil {
		t.Fatalf("hot-reload v2 failed: %v", err)
	}
	if !st2.Installed || st2.Meta == nil || st2.Meta.PackVersion != "seed-2.0.0" {
		t.Fatalf("expected hot-reloaded v2 status, got %+v", st2)
	}

	// Remove pack and verify clean degradation.
	stAfterRemove, err := svc.Remove(ctx)
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if stAfterRemove.Installed {
		t.Fatalf("expected installed=false after Remove")
	}
	if _, err := os.Stat(stAfterRemove.PackPath); !os.IsNotExist(err) {
		t.Fatalf("expected pack file removed, stat err=%v", err)
	}
}

func TestInstallFromURLAndHFMirrorWithTokenScopingAndRedaction(t *testing.T) {
	packPath, packSHA := buildMinimalSeedPack(t, "remote-1.0.0")
	packBytes, err := os.ReadFile(packPath)
	if err != nil {
		t.Fatalf("read pack bytes: %v", err)
	}

	var mu sync.Mutex
	var gotAuth []string
	var gotPaths []string

	hfServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth = append(gotAuth, r.Header.Get("Authorization"))
		gotPaths = append(gotPaths, r.URL.Path)
		mu.Unlock()
		if r.URL.Path == "/datasets/org/broken/resolve/main/knowledge.sqlite3" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(packBytes)
	}))
	defer hfServer.Close()

	thirdPartyAuth := ""
	thirdParty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		thirdPartyAuth = r.Header.Get("Authorization")
		_, _ = w.Write(packBytes)
	}))
	defer thirdParty.Close()

	root := t.TempDir()
	settingsDir := filepath.Join(root, "settings")
	dlStore := downloads.New(settingsDir)
	secretToken := "hf_secret_token_987654321"
	if _, err := dlStore.Update(downloads.Update{
		HFMirror: downloads.String(hfServer.URL),
		HFToken:  downloads.String(secretToken),
	}); err != nil {
		t.Fatalf("configure downloads store: %v", err)
	}

	svc, err := New(context.Background(), Dependencies{
		Settings: config.Settings{
			RuntimeDir:  filepath.Join(root, "runtime"),
			SettingsDir: settingsDir,
			Dedup:       config.Dedup{ModelDir: filepath.Join(root, "models")},
		},
		Downloads: dlStore,
		Options:   Options{DisableRateLimit: true},
	})
	if err != nil {
		t.Fatalf("New service: %v", err)
	}
	defer svc.Close()

	ctx := context.Background()

	// 1. Checksum mismatch must fail without publishing pack.
	_, err = svc.InstallOrUpdate(ctx, InstallPackRequest{
		HFRepo:         "ldos/knowledge-pack",
		ExpectedSHA256: strings.Repeat("0", 64),
	})
	if err == nil {
		t.Fatalf("expected checksum mismatch error")
	}
	if svc.PackInstalled() {
		t.Fatalf("pack must not be installed after checksum mismatch")
	}

	// 2. Valid HF repo install uses mirror + HF token.
	st, err := svc.InstallOrUpdate(ctx, InstallPackRequest{
		HFRepo:         "ldos/knowledge-pack",
		ExpectedSHA256: packSHA,
	})
	if err != nil {
		t.Fatalf("InstallOrUpdate HF repo: %v", err)
	}
	if !st.Installed || st.Meta.PackVersion != "remote-1.0.0" {
		t.Fatalf("unexpected remote pack status: %+v", st)
	}
	mu.Lock()
	sawToken := slices.Contains(gotAuth, "Bearer "+secretToken)
	sawPath := slices.Contains(gotPaths, "/datasets/ldos/knowledge-pack/resolve/main/knowledge.sqlite3")
	mu.Unlock()
	if !sawToken || !sawPath {
		t.Fatalf("expected HF mirror request with Bearer token; auth=%v paths=%v", gotAuth, gotPaths)
	}

	// 3. Arbitrary non-HF URL must NOT receive HF token.
	if _, err := svc.InstallOrUpdate(ctx, InstallPackRequest{URL: thirdParty.URL + "/pack.sqlite3"}); err != nil {
		t.Fatalf("InstallOrUpdate third-party URL: %v", err)
	}
	if thirdPartyAuth != "" {
		t.Fatalf("HF token leaked to non-HF URL: %q", thirdPartyAuth)
	}

	// 4. Error redaction ensures token never leaks into returned error or status.LastError.
	_, err = svc.InstallOrUpdate(ctx, InstallPackRequest{HFRepo: "org/broken"})
	if err == nil {
		t.Fatalf("expected error on 500 response")
	}
	if strings.Contains(err.Error(), secretToken) || strings.Contains(svc.Status(ctx).LastError, secretToken) {
		t.Fatalf("secret token leaked into error: %v / %s", err, svc.Status(ctx).LastError)
	}
}

func TestInstallRejectsInvalidSQLiteAndSymlinks(t *testing.T) {
	svc, _, _, _ := newTestService(t, Options{})
	ctx := context.Background()

	// Garbage file
	garbage := filepath.Join(t.TempDir(), "not-sqlite.bin")
	if err := os.WriteFile(garbage, []byte("not a database"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.InstallOrUpdate(ctx, InstallPackRequest{LocalPath: garbage}); err == nil {
		t.Fatalf("expected invalid SQLite error")
	}

	// SQLite file with wrong schema_version
	badSchema := filepath.Join(t.TempDir(), "bad-schema.sqlite3")
	db, err := sql.Open("sqlite", badSchema)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE pack_meta (id INTEGER PRIMARY KEY, schema_version INTEGER, pack_version TEXT, built_at TEXT, sources_json TEXT, sha256_manifest TEXT);
	INSERT INTO pack_meta VALUES (1, 99, 'future', '2099-01-01', '[]', '{}');`)
	_ = db.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.InstallOrUpdate(ctx, InstallPackRequest{LocalPath: badSchema}); err == nil {
		t.Fatalf("expected unsupported schema_version error")
	}

	// Symlink local path rejected by O_NOFOLLOW
	realPack, _ := buildMinimalSeedPack(t, "sym-test")
	symPath := filepath.Join(t.TempDir(), "link.sqlite3")
	if err := os.Symlink(realPack, symPath); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.InstallOrUpdate(ctx, InstallPackRequest{LocalPath: symPath}); err == nil {
		t.Fatalf("expected symlink LocalPath to be rejected")
	}

	// SQLite file with all tables present and schema_version=1, but missing a required column
	missingCol := filepath.Join(t.TempDir(), "missing-col.sqlite3")
	db2, err := sql.Open("sqlite", missingCol)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db2.Exec(`
		CREATE TABLE pack_meta (id INTEGER PRIMARY KEY, schema_version INTEGER, pack_version TEXT, built_at TEXT, sources_json TEXT, sha256_manifest TEXT);
		INSERT INTO pack_meta VALUES (1, 1, 'bad-cols', '2026-01-01', '[]', '{}');
		CREATE TABLE tags (canonical_tag TEXT PRIMARY KEY, danbooru_category TEXT, lora_slot TEXT);
		CREATE TABLE tag_aliases (alias TEXT PRIMARY KEY, canonical_tag TEXT);
		CREATE TABLE tag_implications (antecedent TEXT, consequent TEXT);
		CREATE TABLE tag_near_synonyms (tag_a TEXT, tag_b TEXT, relation_group TEXT);
		CREATE TABLE characters (canonical_tag TEXT PRIMARY KEY);
		CREATE TABLE artists (canonical_tag TEXT PRIMARY KEY);
		CREATE VIRTUAL TABLE entity_fts USING fts5(entity_kind UNINDEXED, canonical_tag, base_character, copyright, other_names);
	`)
	_ = db2.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.InstallOrUpdate(ctx, InstallPackRequest{LocalPath: missingCol}); err == nil {
		t.Fatalf("expected missing required columns error")
	}
	if svc.PackInstalled() {
		t.Fatalf("invalid-column pack must not be installed")
	}

	// Tier 2 cache & Tier 3 personal stores refuse symlink targets.
	symRoot := t.TempDir()
	realTarget := filepath.Join(symRoot, "real.db")
	if err := os.WriteFile(realTarget, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	cacheLink := filepath.Join(symRoot, CacheFileName)
	if err := os.Symlink(realTarget, cacheLink); err != nil {
		t.Fatal(err)
	}
	if _, err := openCacheStore(cacheLink); err == nil {
		t.Fatalf("expected openCacheStore to refuse symlink")
	}
	personalLink := filepath.Join(symRoot, PersonalFileName)
	if err := os.Symlink(realTarget, personalLink); err != nil {
		t.Fatal(err)
	}
	if _, err := openPersonalStore(personalLink); err == nil {
		t.Fatalf("expected openPersonalStore to refuse symlink")
	}
}

func TestTier2LiveDanbooruRefresh8SlotSlicingAndTTL(t *testing.T) {
	packPath, _ := buildMinimalSeedPack(t, "tier2-base")

	var hits429 bool
	danServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/tags.json":
			name := r.URL.Query().Get("search[name]")
			switch name {
			case "rate_limited_char":
				hits429 = true
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"too many requests"}`))
				return
			case "new_2026_heroine":
				_, _ = w.Write([]byte(`[{"name":"new_2026_heroine","category":4,"post_count":35}]`))
			case "new_2026_artist":
				_, _ = w.Write([]byte(`[{"name":"new_2026_artist","category":1,"post_count":140}]`))
			default:
				_, _ = w.Write([]byte(`[]`))
			}
		case "/wiki_pages.json":
			title := r.URL.Query().Get("search[title]")
			if title == "new_2026_heroine" {
				_, _ = w.Write([]byte(`[{"title":"new_2026_heroine","other_names":["2026新女主","ニューヒロイン"],"body":"A brand-new 2026 character."}]`))
			} else {
				_, _ = w.Write([]byte(`[]`))
			}
		case "/related_tag.json":
			q := r.URL.Query().Get("search[query]")
			switch q {
			case "new_2026_heroine":
				_, _ = w.Write([]byte(`{
					"related_tags": [
						{"tag":{"name":"new_2026_anime","category":3},"overlap_coefficient":0.95},
						{"tag":{"name":"white_hair","category":0},"overlap_coefficient":0.92},
						{"tag":{"name":"red_eyes","category":0},"overlap_coefficient":0.90},
						{"tag":{"name":"pointy_ears","category":0},"overlap_coefficient":0.85},
						{"tag":{"name":"school_uniform","category":0},"overlap_coefficient":0.78},
						{"tag":{"name":"pleated_skirt","category":0},"overlap_coefficient":0.75},
						{"tag":{"name":"glasses","category":0},"overlap_coefficient":0.60},
						{"tag":{"name":"1girl","category":0},"overlap_coefficient":0.98},
						{"tag":{"name":"solo","category":0},"overlap_coefficient":0.94},
						{"tag":{"name":"looking_at_viewer","category":0},"overlap_coefficient":0.82},
						{"tag":{"name":"simple_background","category":0},"overlap_coefficient":0.70},
						{"tag":{"name":"chibi","category":0},"overlap_coefficient":0.22},
						{"tag":{"name":"watermark","category":5},"overlap_coefficient":0.15}
					]
				}`))
			case "new_2026_artist":
				_, _ = w.Write([]byte(`{
					"related_tags": [
						{"tag":{"name":"painterly","category":0},"overlap_coefficient":0.84},
						{"tag":{"name":"thick_lineart","category":0},"overlap_coefficient":0.71},
						{"tag":{"name":"1girl","category":0},"overlap_coefficient":0.95}
					]
				}`))
			default:
				_, _ = w.Write([]byte(`{"related_tags":[]}`))
			}
		case "/artists.json":
			if r.URL.Query().Get("search[name]") == "new_2026_artist" {
				_, _ = w.Write([]byte(`[{"id":4242,"name":"new_2026_artist","other_names":["新画师2026","ニュー絵師"],"is_banned":false}]`))
			} else {
				_, _ = w.Write([]byte(`[]`))
			}
		case "/artist_urls.json":
			if r.URL.Query().Get("search[artist_id]") == "4242" {
				_, _ = w.Write([]byte(`[{"id":1,"url":"https://www.pixiv.net/users/888888","is_active":true},{"id":2,"url":"https://dead.example/old","is_active":false}]`))
			} else {
				_, _ = w.Write([]byte(`[]`))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer danServer.Close()

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	svc, _, _, _ := newTestService(t, Options{
		DanbooruHTTPClient: danServer.Client(),
		DanbooruBaseURL:    danServer.URL,
		CacheTTL:           2 * time.Hour,
		Now:                func() time.Time { return now },
	})
	ctx := context.Background()
	if _, err := svc.InstallOrUpdate(ctx, InstallPackRequest{LocalPath: packPath}); err != nil {
		t.Fatalf("install pack: %v", err)
	}

	// 1. Brand-new 2026 character sliced through Tier 1 8-slot ontology.
	heroine, err := svc.RefreshEntity(ctx, "character", "new_2026_heroine")
	if err != nil {
		t.Fatalf("RefreshEntity character: %v", err)
	}
	if !heroine.Found || heroine.Source != "live_cache" || heroine.BasePriorTier != TierSparse {
		t.Fatalf("unexpected heroine profile: %+v", heroine)
	}
	if heroine.Copyright != "new_2026_anime" {
		t.Fatalf("expected inferred copyright new_2026_anime, got %q", heroine.Copyright)
	}
	for _, wantLook := range []string{"white_hair", "red_eyes", "pointy_ears"} {
		if !slices.Contains(heroine.Looks, wantLook) {
			t.Fatalf("expected %q in looks, got %v", wantLook, heroine.Looks)
		}
	}
	// Composition/background/anti-pattern tags must NEVER contaminate looks!
	for _, forbidden := range []string{"1girl", "solo", "looking_at_viewer", "simple_background", "chibi", "watermark"} {
		if slices.Contains(heroine.Looks, forbidden) || slices.Contains(heroine.Outfit, forbidden) {
			t.Fatalf("forbidden tag %q leaked into looks=%v or outfit=%v", forbidden, heroine.Looks, heroine.Outfit)
		}
	}
	for _, wantOutfit := range []string{"school_uniform", "pleated_skirt", "glasses"} {
		if !slices.Contains(heroine.Outfit, wantOutfit) {
			t.Fatalf("expected %q in outfit, got %v", wantOutfit, heroine.Outfit)
		}
	}
	if !slices.Contains(heroine.CompositionTags, "1girl") || !slices.Contains(heroine.CompositionTags, "simple_background") {
		t.Fatalf("expected composition_tags to hold 1girl & simple_background, got %v", heroine.CompositionTags)
	}
	if !slices.Contains(heroine.OtherNames, "2026新女主") {
		t.Fatalf("expected CN alias in other_names, got %v", heroine.OtherNames)
	}
	if heroine.CacheStale || heroine.RefreshedAt == nil {
		t.Fatalf("expected fresh cache record, stale=%v refreshedAt=%v", heroine.CacheStale, heroine.RefreshedAt)
	}

	// Verify live-cached character shows up in SearchEntities.
	searchRes, err := svc.SearchEntities(ctx, "2026新女主", "character", 10)
	if err != nil || len(searchRes.Items) == 0 || searchRes.Items[0].CanonicalTag != "new_2026_heroine" {
		t.Fatalf("expected live_cache entity in search, got %+v err=%v", searchRes, err)
	}

	// 2. Brand-new 2026 artist with active URL filtering and style_medium slicing.
	artist, err := svc.RefreshEntity(ctx, "artist", "new_2026_artist")
	if err != nil {
		t.Fatalf("RefreshEntity artist: %v", err)
	}
	if !artist.Found || artist.BasePriorTier != TierModerate || artist.DanbooruCount != 140 {
		t.Fatalf("unexpected artist profile: %+v", artist)
	}
	if !slices.Contains(artist.StyleMediumTags, "painterly") || !slices.Contains(artist.StyleMediumTags, "thick_lineart") {
		t.Fatalf("expected style_medium_tags, got %v", artist.StyleMediumTags)
	}
	if len(artist.URLs) != 1 || artist.URLs[0] != "https://www.pixiv.net/users/888888" {
		t.Fatalf("expected only active Pixiv URL, got %v", artist.URLs)
	}

	// 3. TTL expiration check.
	now = now.Add(3 * time.Hour)
	staleProfile, err := svc.GetEntity(ctx, "character", "new_2026_heroine")
	if err != nil || !staleProfile.Found || !staleProfile.CacheStale {
		t.Fatalf("expected stale=true after TTL expiry, got %+v err=%v", staleProfile, err)
	}

	// 4. Rate-limit 429 handling.
	ratePath := filepath.Join(t.TempDir(), "danbooru-rate.lock")
	svcRate, _, _, _ := newTestService(t, Options{
		DanbooruHTTPClient: danServer.Client(),
		DanbooruBaseURL:    danServer.URL,
		DanbooruRatePath:   ratePath,
	})
	if _, err := svcRate.RefreshEntity(ctx, "character", "rate_limited_char"); err == nil {
		t.Fatalf("expected error on 429 response")
	}
	if !hits429 {
		t.Fatalf("expected 429 endpoint to be called")
	}
	if data, err := os.ReadFile(ratePath); err != nil || strings.TrimSpace(string(data)) == "" {
		t.Fatalf("expected danbooru-rate.lock cooldown timestamp written, err=%v data=%q", err, string(data))
	}
}

func TestTier3PersonalOverridesPrecedenceAndRuntimeWipePersistence(t *testing.T) {
	packPath, _ := buildMinimalSeedPack(t, "tier3-base")
	root := t.TempDir()
	runtimeDir := filepath.Join(root, "runtime")
	settingsDir := filepath.Join(root, "settings")
	modelsDir := filepath.Join(root, "models")

	makeSvc := func() *Service {
		svc, err := New(context.Background(), Dependencies{
			Settings: config.Settings{
				RuntimeDir:  runtimeDir,
				SettingsDir: settingsDir,
				Dedup:       config.Dedup{ModelDir: modelsDir},
			},
			Options: Options{DisableRateLimit: true},
		})
		if err != nil {
			t.Fatalf("New service: %v", err)
		}
		return svc
	}

	ctx := context.Background()
	svc := makeSvc()
	if _, err := svc.InstallOrUpdate(ctx, InstallPackRequest{LocalPath: packPath}); err != nil {
		t.Fatalf("install pack: %v", err)
	}

	// Override precedence: global < entity:<tag> < dataset:<id>
	if _, err := svc.UpsertOverride(ctx, PersonalOverride{
		Scope:    "global",
		Tag:      "glasses",
		LoraSlot: SlotIdentityPermanent,
	}); err != nil {
		t.Fatalf("global override: %v", err)
	}
	if _, err := svc.UpsertOverride(ctx, PersonalOverride{
		Scope:    "entity:frieren",
		Tag:      "glasses",
		LoraSlot: SlotIdentityMutable,
	}); err != nil {
		t.Fatalf("entity override: %v", err)
	}
	if _, err := svc.UpsertOverride(ctx, PersonalOverride{
		Scope:    "dataset:ds-chibi",
		Tag:      "glasses",
		LoraSlot: SlotAmbiguousAccessory,
	}); err != nil {
		t.Fatalf("dataset override: %v", err)
	}
	// Explicitly allow chibi images in ds-chibi dataset (clears exclude_image)
	if _, err := svc.UpsertOverride(ctx, PersonalOverride{
		Scope:           "dataset:ds-chibi",
		Tag:             "chibi",
		LoraSlot:        SlotStyleMedium,
		ImageActionHint: "",
	}); err != nil {
		t.Fatalf("chibi dataset override: %v", err)
	}

	rGlobal, err := svc.ResolveTags(ctx, ResolveTagsRequest{Tags: []string{"glasses", "chibi"}})
	if err != nil {
		t.Fatal(err)
	}
	if rGlobal.ByTag["glasses"].LoraSlot != SlotIdentityPermanent || rGlobal.ByTag["glasses"].OverrideScope != "global" || rGlobal.ByTag["glasses"].BaseLoraSlot != SlotAmbiguousAccessory {
		t.Fatalf("unexpected global override result: %+v", rGlobal.ByTag["glasses"])
	}
	if rGlobal.ByTag["chibi"].ImageActionHint != ActionExcludeImage {
		t.Fatalf("expected chibi exclude_image outside ds-chibi, got %+v", rGlobal.ByTag["chibi"])
	}

	rEntity, err := svc.ResolveTags(ctx, ResolveTagsRequest{Tags: []string{"glasses"}, EntityTag: "frieren"})
	if err != nil {
		t.Fatal(err)
	}
	if rEntity.ByTag["glasses"].LoraSlot != SlotIdentityMutable || rEntity.ByTag["glasses"].OverrideScope != "entity:frieren" {
		t.Fatalf("expected entity override to win over global, got %+v", rEntity.ByTag["glasses"])
	}

	rDataset, err := svc.ResolveTags(ctx, ResolveTagsRequest{Tags: []string{"glasses", "chibi"}, EntityTag: "frieren", DatasetID: "ds-chibi"})
	if err != nil {
		t.Fatal(err)
	}
	if rDataset.ByTag["glasses"].LoraSlot != SlotAmbiguousAccessory || rDataset.ByTag["glasses"].OverrideScope != "dataset:ds-chibi" {
		t.Fatalf("expected dataset override to win over entity, got %+v", rDataset.ByTag["glasses"])
	}
	if rDataset.ByTag["chibi"].ImageActionHint != "" || !rDataset.ByTag["chibi"].OverrideApplied {
		t.Fatalf("expected ds-chibi override to clear chibi exclude_image, got %+v", rDataset.ByTag["chibi"])
	}

	// Create personal OC character card & style card
	ocCard, err := svc.CreateCard(ctx, PersonalCard{
		Kind:            "character",
		Name:            "白羽凛 (OC)",
		CanonicalTag:    "shiraha_rin_oc",
		IsOC:            true,
		Looks:           []string{"white_hair", "blue_eyes", "fox_ears"},
		Notes:           "Original character for personal LoRA",
		SourceDatasetID: "ds-oc-1",
	})
	if err != nil {
		t.Fatalf("CreateCard OC: %v", err)
	}

	// Close service, WIPE runtimeDir completely, reopen against same settingsDir!
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := os.RemoveAll(runtimeDir); err != nil {
		t.Fatalf("wipe runtimeDir: %v", err)
	}

	svc2 := makeSvc()
	defer svc2.Close()

	// Personal overrides & OC card must survive runtime wipe intact!
	overrides, err := svc2.ListOverrides(ctx, "")
	if err != nil || len(overrides) != 4 {
		t.Fatalf("expected 4 persisted overrides after runtime wipe, got %d err=%v", len(overrides), err)
	}
	gotCard, err := svc2.GetCard(ctx, ocCard.ID)
	if err != nil || gotCard == nil || gotCard.Name != "白羽凛 (OC)" || !gotCard.IsOC {
		t.Fatalf("expected OC card persisted after runtime wipe, got %+v err=%v", gotCard, err)
	}

	// OC card must be findable via GetEntity and SearchEntities even after removing Tier 1 pack!
	if _, err := svc2.Remove(ctx); err != nil {
		t.Fatalf("Remove pack: %v", err)
	}
	ocEntity, err := svc2.GetEntity(ctx, "character", "shiraha_rin_oc")
	if err != nil || !ocEntity.Found || ocEntity.Source != "personal" || ocEntity.PersonalCard == nil {
		t.Fatalf("expected OC entity from personal card, got %+v err=%v", ocEntity, err)
	}
	ocSearch, err := svc2.SearchEntities(ctx, "白羽凛", "character", 10)
	if err != nil || len(ocSearch.Items) != 1 || ocSearch.Items[0].CanonicalTag != "shiraha_rin_oc" {
		t.Fatalf("expected OC card in SearchEntities, got %+v err=%v", ocSearch, err)
	}
}

func TestEdgeCasesChunkedResolveStartupReloadLegacyRefreshAndValidation(t *testing.T) {
	packPath, _ := buildMinimalSeedPack(t, "edge-1.0.0")
	root := t.TempDir()
	runtimeDir := filepath.Join(root, "runtime")
	settingsDir := filepath.Join(root, "settings")
	modelsDir := filepath.Join(root, "models")
	ctx := context.Background()

	// 1. Install pack, close service, and verify startup auto-load on New().
	svc1, err := New(ctx, Dependencies{
		Settings: config.Settings{
			RuntimeDir:  runtimeDir,
			SettingsDir: settingsDir,
			Dedup:       config.Dedup{ModelDir: modelsDir},
		},
		Options: Options{DisableRateLimit: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc1.InstallOrUpdate(ctx, InstallPackRequest{LocalPath: packPath}); err != nil {
		t.Fatal(err)
	}
	if err := svc1.Close(); err != nil {
		t.Fatal(err)
	}

	// Mock Danbooru supporting legacy {"tags": [...]}, negative OC, and Cloudflare 403.
	danServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/tags.json":
			name := r.URL.Query().Get("search[name]")
			switch name {
			case "cf_blocked":
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`<html>Cloudflare Just a moment</html>`))
				return
			case "legacy_char":
				_, _ = w.Write([]byte(`[{"name":"legacy_char","category":4,"post_count":12}]`))
			default:
				_, _ = w.Write([]byte(`[]`))
			}
		case "/wiki_pages.json":
			_, _ = w.Write([]byte(`[]`))
		case "/related_tag.json":
			if r.URL.Query().Get("search[query]") == "legacy_char" {
				_, _ = w.Write([]byte(`{"tags":[["silver_hair",0],["1girl",0],["simple_background",0],["chibi",0]]}`))
			} else {
				_, _ = w.Write([]byte(`{"related_tags":[]}`))
			}
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer danServer.Close()

	svc2, err := New(ctx, Dependencies{
		Settings: config.Settings{
			RuntimeDir:  runtimeDir,
			SettingsDir: settingsDir,
			Dedup:       config.Dedup{ModelDir: modelsDir},
		},
		Options: Options{
			DisableRateLimit:   true,
			DanbooruHTTPClient: danServer.Client(),
			DanbooruBaseURL:    danServer.URL,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()

	if st := svc2.Status(ctx); !st.Installed || st.Meta == nil || st.Meta.PackVersion != "edge-1.0.0" {
		t.Fatalf("expected auto-loaded pack on restart, got %+v", st)
	}

	// 2. Multi-chunk (>200 tags) batch resolution and >2000 limit enforcement.
	largeTags := make([]string, 0, 260)
	largeTags = append(largeTags, "1girl", "white_background", "chibi", "monochrome", "greyscale")
	for i := range 255 {
		largeTags = append(largeTags, "synthetic_tag_"+string(rune('a'+i%26))+"_"+strings.Repeat("x", i%5+1))
	}
	resLarge, err := svc2.ResolveTags(ctx, ResolveTagsRequest{Tags: largeTags})
	if err != nil {
		t.Fatalf("ResolveTags 260 tags: %v", err)
	}
	if len(resLarge.Items) != len(largeTags) {
		t.Fatalf("expected %d items, got %d", len(largeTags), len(resLarge.Items))
	}
	if !slices.Contains(resLarge.ByTag["monochrome"].NearSynonyms, "greyscale") {
		t.Fatalf("expected monochrome near_synonyms to contain greyscale across chunks")
	}

	tooMany := make([]string, MaxBatchResolveTags+1)
	if _, err := svc2.ResolveTags(ctx, ResolveTagsRequest{Tags: tooMany}); err == nil {
		t.Fatalf("expected error for >2000 tags")
	}

	// 3. Tier 2 legacy format refresh WITHOUT Tier 1 pack installed (fallback 8-slot slicing).
	if _, err := svc2.Remove(ctx); err != nil {
		t.Fatal(err)
	}
	legacy, err := svc2.RefreshEntity(ctx, "character", "legacy_char")
	if err != nil {
		t.Fatalf("RefreshEntity legacy_char: %v", err)
	}
	if !legacy.Found || !slices.Contains(legacy.Looks, "silver_hair") || slices.Contains(legacy.Looks, "1girl") || slices.Contains(legacy.Looks, "chibi") {
		t.Fatalf("unexpected legacy_char fallback slicing: %+v", legacy)
	}

	// Negative OC refresh returns Found=false, unlisted (no error).
	ocMiss, err := svc2.RefreshEntity(ctx, "character", "totally_unlisted_oc_2026")
	if err != nil || ocMiss.Found || ocMiss.BasePriorTier != TierUnlisted {
		t.Fatalf("unexpected negative OC refresh: %+v err=%v", ocMiss, err)
	}

	// Cloudflare 403 returns structured error.
	if _, err := svc2.RefreshEntity(ctx, "character", "cf_blocked"); err == nil || !strings.Contains(err.Error(), "Cloudflare") {
		t.Fatalf("expected Cloudflare error, got %v", err)
	}

	// 4. Tier 3 validation edge cases.
	for _, badOv := range []PersonalOverride{
		{Scope: "badscope", Tag: "1girl", LoraSlot: SlotSceneComposition},
		{Scope: "global", Tag: "", LoraSlot: SlotSceneComposition},
		{Scope: "global", Tag: "1girl", LoraSlot: "invalid_slot"},
		{Scope: "global", Tag: "1girl", ImageActionHint: "delete_disk"},
		{Scope: "global", Tag: "1girl"},
	} {
		if _, err := svc2.UpsertOverride(ctx, badOv); err == nil {
			t.Fatalf("expected validation error for override %+v", badOv)
		}
	}
	for _, badCard := range []PersonalCard{
		{Kind: "invalid", Name: "x"},
		{Kind: "character", Name: ""},
	} {
		if _, err := svc2.CreateCard(ctx, badCard); err == nil {
			t.Fatalf("expected validation error for card %+v", badCard)
		}
	}
}

func TestInstallPackBusyReturns409Conflict(t *testing.T) {
	packPath, _ := buildMinimalSeedPack(t, "busy-1.0.0")
	packBytes, err := os.ReadFile(packPath)
	if err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	slowServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		_, _ = w.Write(packBytes)
	}))
	defer slowServer.Close()

	svc, _, _, _ := newTestService(t, Options{})
	ctx := context.Background()

	firstDone := make(chan error, 1)
	go func() {
		_, err := svc.InstallOrUpdate(ctx, InstallPackRequest{URL: slowServer.URL + "/pack.sqlite3"})
		firstDone <- err
	}()

	<-started
	_, err = svc.InstallOrUpdate(ctx, InstallPackRequest{LocalPath: packPath})
	close(release)
	if err == nil {
		t.Fatalf("expected 409 conflict while install is in-flight")
	}
	if apiErr, ok := err.(*Error); !ok || apiErr.Status != http.StatusConflict {
		t.Fatalf("expected 409 Conflict Error, got %T %v", err, err)
	}
	if firstErr := <-firstDone; firstErr != nil {
		t.Fatalf("first install failed: %v", firstErr)
	}
}

func TestHotReloadContextCancelRecovery(t *testing.T) {
	packV1, shaV1 := buildMinimalSeedPack(t, "cancel-1.0.0")
	packV2, shaV2 := buildMinimalSeedPack(t, "cancel-2.0.0")
	packV3, _ := buildMinimalSeedPack(t, "cancel-3.0.0")

	// Also produce a gzipped v3 pack to cover the .sqlite.part decompression rename path.
	v3Raw, err := os.ReadFile(packV3)
	if err != nil {
		t.Fatal(err)
	}
	packV3Gz := filepath.Join(t.TempDir(), "seed-cancel-3.0.0.sqlite3.gz")
	gzFile, err := os.OpenFile(packV3Gz, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		t.Fatal(err)
	}
	gzWriter := gzip.NewWriter(gzFile)
	if _, err := gzWriter.Write(v3Raw); err != nil {
		t.Fatal(err)
	}
	if err := gzWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzFile.Close(); err != nil {
		t.Fatal(err)
	}
	gzRaw, err := os.ReadFile(packV3Gz)
	if err != nil {
		t.Fatal(err)
	}
	gzSum := sha256.Sum256(gzRaw)
	shaV3Gz := hex.EncodeToString(gzSum[:])

	for _, tc := range []struct {
		name string
		req  InstallPackRequest
		want string
	}{
		{
			name: "plain_part_rename",
			req:  InstallPackRequest{LocalPath: packV2, ExpectedSHA256: shaV2},
			want: "cancel-2.0.0",
		},
		{
			name: "gzip_sqlite_part_rename",
			req:  InstallPackRequest{LocalPath: packV3Gz, ExpectedSHA256: shaV3Gz},
			want: "cancel-3.0.0",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, _, _ := newTestService(t, Options{})
			ctx := context.Background()

			if _, err := svc.InstallOrUpdate(ctx, InstallPackRequest{LocalPath: packV1, ExpectedSHA256: shaV1}); err != nil {
				t.Fatalf("install v1: %v", err)
			}
			st, err := svc.InstallOrUpdate(ctx, tc.req)
			if err != nil {
				t.Fatalf("hot-reload %s: %v", tc.name, err)
			}
			if st.Meta == nil || st.Meta.PackVersion != tc.want {
				t.Fatalf("unexpected pack status after hot-reload: %+v", st)
			}

			// Trigger a deterministic mid-query context cancellation against the live pool
			// so database/sql discards and replaces the underlying connection.
			h := svc.acquirePack()
			if h == nil {
				t.Fatalf("expected active pack handle")
			}
			cancelCtx, cancel := context.WithTimeout(ctx, 2*time.Millisecond)
			var cnt int
			queryErr := h.db.QueryRowContext(
				cancelCtx,
				`WITH RECURSIVE cnt(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM cnt) SELECT COUNT(*) FROM cnt`,
			).Scan(&cnt)
			cancel()
			h.release()
			if queryErr == nil {
				t.Fatalf("expected mid-query recursive CTE to fail on context timeout")
			}

			// Also cancel an already-canceled SearchEntities call and verify subsequent queries recover.
			canceledSearchCtx, cancelSearch := context.WithCancel(ctx)
			cancelSearch()
			_, _ = svc.SearchEntities(canceledSearchCtx, "初音未来", "character", 10)

			// All three read paths must succeed on fresh contexts without SQLITE_CANTOPEN (14).
			searchRes, err := svc.SearchEntities(ctx, "初音未来", "character", 10)
			if err != nil || !searchRes.Installed || len(searchRes.Items) == 0 {
				t.Fatalf("SearchEntities after cancel failed: res=%+v err=%v", searchRes, err)
			}
			ent, err := svc.GetEntity(ctx, "character", "hatsune_miku")
			if err != nil || !ent.Installed || !ent.Found || ent.CanonicalTag != "hatsune_miku" {
				t.Fatalf("GetEntity after cancel failed: ent=%+v err=%v", ent, err)
			}
			resolved, err := svc.ResolveTags(ctx, ResolveTagsRequest{Tags: []string{"1girl", "chibi"}})
			if err != nil || !resolved.Installed || resolved.ByTag["1girl"].LoraSlot != SlotSceneComposition {
				t.Fatalf("ResolveTags after cancel failed: resolved=%+v err=%v", resolved, err)
			}
		})
	}
}

func TestStatusNilCacheDoesNotPanic(t *testing.T) {
	t.Setenv("LDOS_KNOWLEDGE_PACK_URL", "")
	t.Setenv("LDOS_KNOWLEDGE_PACK_VERSION", "")

	for _, tc := range []struct {
		name  string
		cache *cacheStore
	}{
		{name: "nil_cache_store", cache: nil},
		{name: "nil_cache_db", cache: &cacheStore{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &Service{
				runtimeDir:  t.TempDir(),
				settingsDir: t.TempDir(),
				packDir:     t.TempDir(),
				cache:       tc.cache,
			}
			st := svc.Status(context.Background())
			if st.Installed {
				t.Fatalf("expected Installed=false, got true")
			}
			if st.CacheEntries != 0 {
				t.Fatalf("expected CacheEntries=0, got %d", st.CacheEntries)
			}
			if st.OfficialPackVersion != "" {
				t.Fatalf("expected empty OfficialPackVersion, got %q", st.OfficialPackVersion)
			}
		})
	}
}
