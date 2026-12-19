package collect

import (
	"context"
	"database/sql"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"ldos/backend/internal/config"
	"ldos/backend/internal/discovery"
	"ldos/backend/internal/knowledge"
)

func seedKnowledgeService(t *testing.T) *knowledge.Service {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	projectRoot := filepath.Clean(filepath.Join("..", "..", ".."))
	ks, err := knowledge.New(ctx, knowledge.Dependencies{
		Settings: config.Settings{
			ProjectDir:  projectRoot,
			RuntimeDir:  filepath.Join(tmp, "runtime"),
			SettingsDir: filepath.Join(tmp, "settings"),
		},
		Options: knowledge.Options{DisableRateLimit: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ks.Close() })
	if _, err := ks.InstallOrUpdate(ctx, knowledge.InstallPackRequest{Mode: "seed_minimal"}); err != nil {
		t.Fatal(err)
	}
	return ks
}

func TestResolveCharacterViaKnowledgePackAndCrossSitePixiv(t *testing.T) {
	ks := seedKnowledgeService(t)
	var searched []string
	svc := New(Dependencies{
		RequireDataset: func(context.Context, string) error { return nil },
		Knowledge:      ks,
		SearchSite: func(_ context.Context, site, keyword string, _ int) (map[string]any, error) {
			searched = append(searched, site+":"+keyword)
			return map[string]any{"candidates": []map[string]any{}}, nil
		},
	})

	// 1. Resolve Chinese alias for Hu Tao via entity_kind=character.
	res, err := svc.Resolve(t.Context(), "ds-1", ResolveRequest{
		Input:      "胡桃",
		EntityKind: "character",
		Sites:      []string{"danbooru", "pixiv", "exhentai"},
	})
	if err != nil {
		t.Fatalf("resolve character failed: %v", err)
	}
	if res.ResolvedEntity == nil || res.ResolvedEntity.Kind != "character" || res.ResolvedEntity.CanonicalTag != "hu_tao_(genshin_impact)" {
		t.Fatalf("unexpected resolved_entity: %+v", res.ResolvedEntity)
	}
	if res.ResolvedEntity.BasePriorTier == "" || res.ResolvedEntity.DanbooruCount <= 0 {
		t.Fatalf("missing prior metadata on resolved_entity: %+v", res.ResolvedEntity)
	}
	if len(res.ResolvedEntity.PixivTags) == 0 {
		t.Fatalf("expected cross-site pixiv_tags on character: %+v", res.ResolvedEntity)
	}
	hasDanbooruMain, hasDanbooruClean, hasPixiv := false, false, false
	danbooruCount := 0
	for _, src := range res.Sources {
		if src.Site == "danbooru" {
			danbooruCount++
			if src.ID == "danbooru:character:hu_tao_(genshin_impact)" && src.Query == "hu_tao_(genshin_impact)" {
				hasDanbooruMain = true
			}
			if strings.HasPrefix(src.ID, "danbooru:character_clean:") || strings.Contains(src.Query, "-comic") {
				hasDanbooruClean = true
			}
		}
		if src.Site == "pixiv" && src.Kind == "search" && strings.HasPrefix(src.URL, "https://www.pixiv.net/search.php?") {
			hasPixiv = true
		}
	}
	if !hasDanbooruMain || hasDanbooruClean || danbooruCount != 1 || !hasPixiv {
		t.Fatalf("expected single primary danbooru character source (no character_clean duplicate) and pixiv tag sources, got %+v", res.Sources)
	}
	if len(searched) == 0 {
		t.Fatal("expected EH independent search to run for character")
	}

	// 2. Auto mode with dataset_kind=character resolves without calling Danbooru artist directory.
	res2, err := svc.Resolve(t.Context(), "ds-1", ResolveRequest{
		Input:       "初音未来",
		EntityKind:  "auto",
		DatasetKind: "character",
		Sites:       []string{"danbooru", "pixiv"},
	})
	if err != nil {
		t.Fatalf("auto character resolve failed: %v", err)
	}
	if res2.ResolvedEntity == nil || res2.ResolvedEntity.CanonicalTag != "hatsune_miku" {
		t.Fatalf("expected hatsune_miku, got %+v", res2.ResolvedEntity)
	}

	// 3. Ambiguous multi-character query returns entity_candidates.
	resAmb, err := svc.Resolve(t.Context(), "ds-1", ResolveRequest{
		Input:      "genshin_impact",
		EntityKind: "character",
		Sites:      []string{"danbooru"},
	})
	if err != nil {
		t.Fatalf("ambiguous resolve failed: %v", err)
	}
	if len(resAmb.EntityCandidates) < 2 {
		t.Fatalf("expected multiple entity_candidates for genshin_impact, got %+v", resAmb)
	}

	// 4. Direct tag mode.
	resTag, err := svc.Resolve(t.Context(), "ds-1", ResolveRequest{
		Input:      "blue_archive solo",
		EntityKind: "tag",
		Sites:      []string{"danbooru", "pixiv"},
	})
	if err != nil {
		t.Fatalf("tag resolve failed: %v", err)
	}
	if resTag.ResolvedEntity == nil || resTag.ResolvedEntity.Kind != "tag" || len(resTag.Sources) != 2 {
		t.Fatalf("unexpected tag resolve response: %+v", resTag)
	}
}

func TestResolveArtistEnrichesKnowledgeAndWarnsWhenBanned(t *testing.T) {
	ks := seedKnowledgeService(t)
	// Keep artificial bans in a test-only pack, never in the shipped seed data.
	pack := filepath.Join(t.TempDir(), knowledge.PackFileName)
	cmd := exec.Command("python3", "../../../scripts/build-knowledge-pack.py", "--seed-minimal", "--output", pack)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v: %s", err, out)
	}
	db, err := sql.Open("sqlite", pack)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var bannedTag string
	if err := db.QueryRow("UPDATE artists SET is_banned=1 WHERE canonical_tag=(SELECT min(canonical_tag) FROM artists) RETURNING canonical_tag").Scan(&bannedTag); err != nil {
		t.Fatal(err)
	}
	if _, err := ks.InstallOrUpdate(t.Context(), knowledge.InstallPackRequest{Mode: "local_file", LocalPath: pack}); err != nil {
		t.Fatal(err)
	}

	svc := New(Dependencies{
		RequireDataset: func(context.Context, string) error { return nil },
		Knowledge:      ks,
		DanbooruReq:    func(context.Context) (discovery.Request, error) { return discovery.Request{}, nil },
		CollectArtists: func(context.Context, discovery.Request, string) ([]discovery.ArtistIdentity, error) {
			return []discovery.ArtistIdentity{{ID: 99, Name: bannedTag}}, nil
		},
		ActiveArtistURLs: func(context.Context, discovery.Request, int) ([]string, error) {
			return []string{"https://www.pixiv.net/users/12345"}, nil
		},
	})

	res, err := svc.Resolve(t.Context(), "ds-1", ResolveRequest{
		Input: bannedTag,
		Sites: []string{"danbooru", "pixiv"},
	})
	if err != nil {
		t.Fatalf("artist resolve failed: %v", err)
	}
	if res.ResolvedEntity == nil || !res.ResolvedEntity.IsBanned || res.ResolvedEntity.BasePriorTier == "" {
		t.Fatalf("expected banned artist resolved_entity metadata, got %+v", res.ResolvedEntity)
	}
	foundWarning := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "Pixiv") && strings.Contains(w, "banned") {
			foundWarning = true
			break
		}
	}
	if !foundWarning {
		t.Fatalf("expected banned artist warning recommending Pixiv/X, got %+v", res.Warnings)
	}
}

func TestResolveConceptAndAutoTagFallback(t *testing.T) {
	ks := seedKnowledgeService(t)
	var artistLookups int
	var searched atomic.Bool
	svc := New(Dependencies{
		RequireDataset: func(context.Context, string) error { return nil },
		Knowledge:      ks,
		DanbooruReq:    func(context.Context) (discovery.Request, error) { return discovery.Request{}, nil },
		CollectArtists: func(context.Context, discovery.Request, string) ([]discovery.ArtistIdentity, error) {
			artistLookups++
			return nil, nil
		},
		SearchSite: func(context.Context, string, string, int) (map[string]any, error) {
			searched.Store(true)
			return map[string]any{"candidates": []map[string]any{}}, nil
		},
	})

	// 1. dataset_kind=concept + entity_kind=auto bypasses artist lookup and builds Danbooru + Pixiv + independent tag sources.
	resConcept, err := svc.Resolve(t.Context(), "ds-concept", ResolveRequest{
		Input:       "princess_carry",
		EntityKind:  "auto",
		DatasetKind: "concept",
		Sites:       []string{"danbooru", "pixiv", "exhentai", "pawchive"},
	})
	if err != nil {
		t.Fatalf("concept resolve failed: %v", err)
	}
	if artistLookups != 0 {
		t.Fatalf("expected concept auto resolve to skip artist directory lookup, got %d lookups", artistLookups)
	}
	if resConcept.ResolvedEntity == nil || resConcept.ResolvedEntity.Kind != "tag" || resConcept.ResolvedEntity.CanonicalTag != "princess_carry" {
		t.Fatalf("unexpected concept resolved_entity: %+v", resConcept.ResolvedEntity)
	}
	var hasDan, hasPixiv, hasPaw bool
	for _, src := range resConcept.Sources {
		switch src.ID {
		case "danbooru:tag:princess_carry":
			hasDan = src.AutoEnable && src.Query == "princess_carry"
		case "pixiv:tag:princess_carry":
			hasPixiv = src.Query == "princess_carry"
		case "pawchive:search:princess_carry":
			hasPaw = true
		}
	}
	if !hasDan || !hasPixiv || !hasPaw {
		t.Fatalf("expected Danbooru, Pixiv, and Pawchive sources for concept keyword, got %+v", resConcept.Sources)
	}

	// 2. entity_kind=auto with dataset_kind="" falls back to general Danbooru + Pixiv tag sources when both artist directory and Knowledge Pack return 0 matches.
	resFallback, err := svc.Resolve(t.Context(), "ds-auto", ResolveRequest{
		Input:      "sailor_collar",
		EntityKind: "auto",
		Sites:      []string{"danbooru", "pixiv", "exhentai"},
	})
	if err != nil {
		t.Fatalf("auto fallback resolve failed: %v", err)
	}
	if artistLookups != 1 {
		t.Fatalf("expected 1 artist directory lookup before fallback, got %d", artistLookups)
	}
	if resFallback.ResolvedEntity == nil || resFallback.ResolvedEntity.Kind != "tag" || resFallback.ResolvedEntity.CanonicalTag != "sailor_collar" {
		t.Fatalf("unexpected fallback resolved_entity: %+v", resFallback.ResolvedEntity)
	}
	hasDan, hasPixiv = false, false
	for _, src := range resFallback.Sources {
		if src.ID == "danbooru:tag:sailor_collar" && src.AutoEnable {
			hasDan = true
		}
		if src.ID == "pixiv:tag:sailor_collar" {
			hasPixiv = true
		}
	}
	if !hasDan || !hasPixiv {
		t.Fatalf("expected Danbooru + Pixiv tag fallback sources for sailor_collar, got %+v", resFallback.Sources)
	}
	if !searched.Load() {
		t.Fatal("expected independent EH/Pawchive searches alongside tag fallback")
	}
}
