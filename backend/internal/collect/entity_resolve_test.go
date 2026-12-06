package collect

import (
	"context"
	"path/filepath"
	"strings"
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
	for _, src := range res.Sources {
		if src.Site == "danbooru" && src.Query == "hu_tao_(genshin_impact)" {
			hasDanbooruMain = true
		}
		if src.Site == "danbooru" && strings.Contains(src.Query, "-comic -4koma -monochrome -chibi") {
			hasDanbooruClean = true
		}
		if src.Site == "pixiv" && src.Kind == "search" && strings.HasPrefix(src.URL, "https://www.pixiv.net/search.php?") {
			hasPixiv = true
		}
	}
	if !hasDanbooruMain || !hasDanbooruClean || !hasPixiv {
		t.Fatalf("expected danbooru main, clean exclude suggestion, and pixiv tag sources, got %+v", res.Sources)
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
	// Find a banned artist in the seed pack (or check known artist from seed pack).
	searchRes, err := ks.SearchEntities(t.Context(), "", "artist", 50)
	if err != nil || len(searchRes.Items) == 0 {
		t.Fatalf("failed to list seed artists: %v", err)
	}
	var bannedTag string
	for _, item := range searchRes.Items {
		if item.IsBanned {
			bannedTag = item.CanonicalTag
			break
		}
	}
	if bannedTag == "" {
		t.Fatal("expected at least one banned artist in seed-minimal pack")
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
