package knowledge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"unicode"
)

const sqlBatchChunkSize = 200

// SearchEntities searches characters, artists, and personal local cards across
// Tier 1 (FTS5 + CJK infix LIKE), Tier 2 (live cache), and Tier 3 (personal cards).
func (s *Service) SearchEntities(ctx context.Context, rawQuery, rawKind string, limit int) (EntitySearchResponse, error) {
	query := strings.TrimSpace(rawQuery)
	kind := strings.ToLower(strings.TrimSpace(rawKind))
	if kind != "" && kind != "character" && kind != "artist" && kind != "style" {
		return EntitySearchResponse{}, validationError("kind 必须为空、character、artist 或 style")
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	pack := s.acquirePack()
	installed := pack != nil
	if pack != nil {
		defer pack.release()
	}

	byKey := map[string]EntitySearchResult{}
	orderKeys := []string{}
	addResult := func(item EntitySearchResult) {
		key := item.Kind + ":" + item.CanonicalTag
		if existing, ok := byKey[key]; ok {
			// Merge extra metadata without clobbering richer pack data.
			existing.OtherNames = appendUniqueStrings(existing.OtherNames, item.OtherNames)
			if item.DanbooruCount > existing.DanbooruCount {
				existing.DanbooruCount = item.DanbooruCount
			}
			if item.SoloCount > existing.SoloCount {
				existing.SoloCount = item.SoloCount
			}
			if item.E621Count > existing.E621Count {
				existing.E621Count = item.E621Count
			}
			if existing.DisplayName == "" && item.DisplayName != "" {
				existing.DisplayName = item.DisplayName
			}
			byKey[key] = existing
			return
		}
		item.OtherNames = nonNilStrings(item.OtherNames)
		byKey[key] = item
		orderKeys = append(orderKeys, key)
	}

	// 1. Tier 1 offline pack search
	if pack != nil {
		packKind := kind
		if packKind == "style" {
			packKind = "artist"
		}
		if query == "" {
			items, err := browsePackEntities(ctx, pack.db, packKind, limit)
			if err != nil {
				return EntitySearchResponse{}, err
			}
			for _, item := range items {
				addResult(item)
			}
		} else {
			items, err := searchPackEntities(ctx, pack.db, query, packKind, limit)
			if err != nil {
				return EntitySearchResponse{}, err
			}
			for _, item := range items {
				addResult(item)
			}
		}
	}

	// 2. Tier 2 live Danbooru cache
	if s.cache != nil && query != "" {
		cacheKind := kind
		if cacheKind == "style" {
			cacheKind = "artist"
		}
		if cached, err := s.cache.Search(ctx, query, cacheKind, limit); err == nil {
			for _, item := range cached {
				addResult(item)
			}
		}
	}

	// 3. Tier 3 personal entity cards (OCs & custom styles)
	if s.personal != nil {
		if query == "" {
			cardKind := ""
			if kind == "character" {
				cardKind = "character"
			} else if kind == "artist" || kind == "style" {
				cardKind = "style"
			}
			if cards, err := s.ListCards(ctx, cardKind); err == nil {
				for _, card := range cards {
					resKind := card.Kind
					if resKind == "style" {
						resKind = "artist"
					}
					canonical := card.CanonicalTag
					if canonical == "" {
						canonical = card.ID
					}
					addResult(EntitySearchResult{
						Kind:          resKind,
						CanonicalTag:  canonical,
						DisplayName:   card.Name,
						OtherNames:    []string{card.Name},
						BasePriorTier: TierUnlisted,
						Source:        "personal",
					})
				}
			}
		} else if cards, err := s.personal.searchCards(ctx, query, kind, limit); err == nil {
			for _, item := range cards {
				addResult(item)
			}
		}
	}

	items := make([]EntitySearchResult, 0, len(orderKeys))
	for _, k := range orderKeys {
		items = append(items, byKey[k])
	}

	qNorm := normalizeTag(query)
	qLower := strings.ToLower(query)
	sort.SliceStable(items, func(i, j int) bool {
		if query != "" {
			ri := searchRank(items[i], qNorm, qLower)
			rj := searchRank(items[j], qNorm, qLower)
			if ri != rj {
				return ri < rj
			}
		}
		if items[i].DanbooruCount != items[j].DanbooruCount {
			return items[i].DanbooruCount > items[j].DanbooruCount
		}
		return items[i].CanonicalTag < items[j].CanonicalTag
	})
	if len(items) > limit {
		items = items[:limit]
	}

	return EntitySearchResponse{
		Installed: installed,
		Query:     query,
		Kind:      kind,
		Items:     items,
	}, nil
}

func searchRank(item EntitySearchResult, qNorm, qLower string) int {
	if qNorm != "" && item.CanonicalTag == qNorm {
		return 0
	}
	if qLower != "" {
		for _, alias := range item.OtherNames {
			if strings.EqualFold(alias, qLower) {
				return 1
			}
		}
	}
	if qNorm != "" && strings.HasPrefix(item.CanonicalTag, qNorm) {
		return 2
	}
	if item.Source == "personal" {
		return 3
	}
	return 4
}

func browsePackEntities(ctx context.Context, db *sql.DB, kind string, limit int) ([]EntitySearchResult, error) {
	results := []EntitySearchResult{}
	if kind == "" || kind == "character" {
		rows, err := db.QueryContext(
			ctx,
			`SELECT canonical_tag, base_character, copyright, other_names_json,
			        danbooru_count, solo_count, base_prior_tier
			 FROM characters ORDER BY danbooru_count DESC, canonical_tag ASC LIMIT ?`,
			limit,
		)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var r EntitySearchResult
			var namesRaw string
			if err := rows.Scan(&r.CanonicalTag, &r.BaseCharacter, &r.Copyright, &namesRaw, &r.DanbooruCount, &r.SoloCount, &r.BasePriorTier); err != nil {
				rows.Close()
				return nil, err
			}
			r.Kind = "character"
			r.OtherNames = decodeStringArray(namesRaw)
			r.Source = "pack"
			results = append(results, r)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	if kind == "" || kind == "artist" {
		rows, err := db.QueryContext(
			ctx,
			`SELECT canonical_tag, other_names_json, danbooru_count, e621_count,
			        base_prior_tier, is_banned
			 FROM artists ORDER BY danbooru_count DESC, canonical_tag ASC LIMIT ?`,
			limit,
		)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var r EntitySearchResult
			var namesRaw string
			var banned int
			if err := rows.Scan(&r.CanonicalTag, &namesRaw, &r.DanbooruCount, &r.E621Count, &r.BasePriorTier, &banned); err != nil {
				rows.Close()
				return nil, err
			}
			r.Kind = "artist"
			r.IsBanned = banned != 0
			r.OtherNames = decodeStringArray(namesRaw)
			r.Source = "pack"
			results = append(results, r)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return results, nil
}

func searchPackEntities(ctx context.Context, db *sql.DB, query, kind string, limit int) ([]EntitySearchResult, error) {
	seen := map[string]bool{}
	charTags := []string{}
	artistTags := []string{}
	recordHit := func(ekind, ctag string) {
		key := ekind + ":" + ctag
		if seen[key] {
			return
		}
		seen[key] = true
		if ekind == "character" {
			charTags = append(charTags, ctag)
		} else if ekind == "artist" {
			artistTags = append(artistTags, ctag)
		}
	}

	// Resolve alias hit first (e.g. searching "saber" finds "artoria_pendragon_(fate)").
	if norm := normalizeTag(query); norm != "" {
		var aliasTarget string
		if err := db.QueryRowContext(ctx, `SELECT canonical_tag FROM tag_aliases WHERE alias = ?`, norm).Scan(&aliasTarget); err == nil && aliasTarget != "" {
			if kind == "" || kind == "character" {
				var exists string
				if db.QueryRowContext(ctx, `SELECT canonical_tag FROM characters WHERE canonical_tag = ?`, aliasTarget).Scan(&exists) == nil {
					recordHit("character", exists)
				}
			}
			if kind == "" || kind == "artist" {
				var exists string
				if db.QueryRowContext(ctx, `SELECT canonical_tag FROM artists WHERE canonical_tag = ?`, aliasTarget).Scan(&exists) == nil {
					recordHit("artist", exists)
				}
			}
		}
	}

	// Primary FTS5 search
	ftsExpr := buildFTSQuery(query)
	if ftsExpr != "" {
		var rows *sql.Rows
		var err error
		if kind != "" {
			rows, err = db.QueryContext(
				ctx,
				`SELECT entity_kind, canonical_tag FROM entity_fts WHERE entity_fts MATCH ? AND entity_kind = ? ORDER BY bm25(entity_fts) LIMIT ?`,
				ftsExpr, kind, limit*2,
			)
		} else {
			rows, err = db.QueryContext(
				ctx,
				`SELECT entity_kind, canonical_tag FROM entity_fts WHERE entity_fts MATCH ? ORDER BY bm25(entity_fts) LIMIT ?`,
				ftsExpr, limit*2,
			)
		}
		if err == nil {
			for rows.Next() {
				var ekind, ctag string
				if rows.Scan(&ekind, &ctag) == nil {
					recordHit(ekind, ctag)
				}
			}
			rows.Close()
		}
	}

	// Supplement with LIKE substring search for CJK infix matches (e.g. "未来" -> "初音未来")
	// or partial underscore matches when FTS5 hits are below limit.
	if len(charTags)+len(artistTags) < limit {
		pattern := "%" + escapeLike(strings.ToLower(query)) + "%"
		normPattern := "%" + escapeLike(normalizeTag(query)) + "%"
		if kind == "" || kind == "character" {
			rows, err := db.QueryContext(
				ctx,
				`SELECT canonical_tag FROM characters
				 WHERE lower(canonical_tag) LIKE ? ESCAPE '\'
				    OR lower(base_character) LIKE ? ESCAPE '\'
				    OR lower(copyright) LIKE ? ESCAPE '\'
				    OR lower(other_names_json) LIKE ? ESCAPE '\'
				    OR lower(pixiv_tags_json) LIKE ? ESCAPE '\'
				 ORDER BY danbooru_count DESC LIMIT ?`,
				normPattern, normPattern, normPattern, pattern, pattern, limit,
			)
			if err == nil {
				for rows.Next() {
					var ctag string
					if rows.Scan(&ctag) == nil {
						recordHit("character", ctag)
					}
				}
				rows.Close()
			}
		}
		if kind == "" || kind == "artist" {
			rows, err := db.QueryContext(
				ctx,
				`SELECT canonical_tag FROM artists
				 WHERE lower(canonical_tag) LIKE ? ESCAPE '\'
				    OR lower(other_names_json) LIKE ? ESCAPE '\'
				    OR lower(pixiv_tags_json) LIKE ? ESCAPE '\'
				 ORDER BY danbooru_count DESC LIMIT ?`,
				normPattern, pattern, pattern, limit,
			)
			if err == nil {
				for rows.Next() {
					var ctag string
					if rows.Scan(&ctag) == nil {
						recordHit("artist", ctag)
					}
				}
				rows.Close()
			}
		}
	}

	results := make([]EntitySearchResult, 0, len(charTags)+len(artistTags))
	if len(charTags) > 0 {
		placeholders, args := sqlPlaceholders(charTags)
		rows, err := db.QueryContext(
			ctx,
			`SELECT canonical_tag, base_character, copyright, other_names_json,
			        danbooru_count, solo_count, base_prior_tier
			 FROM characters WHERE canonical_tag IN (`+placeholders+`)`,
			args...,
		)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var r EntitySearchResult
			var namesRaw string
			if err := rows.Scan(&r.CanonicalTag, &r.BaseCharacter, &r.Copyright, &namesRaw, &r.DanbooruCount, &r.SoloCount, &r.BasePriorTier); err != nil {
				rows.Close()
				return nil, err
			}
			r.Kind = "character"
			r.OtherNames = decodeStringArray(namesRaw)
			r.Source = "pack"
			results = append(results, r)
		}
		rows.Close()
	}
	if len(artistTags) > 0 {
		placeholders, args := sqlPlaceholders(artistTags)
		rows, err := db.QueryContext(
			ctx,
			`SELECT canonical_tag, other_names_json, danbooru_count, e621_count,
			        base_prior_tier, is_banned
			 FROM artists WHERE canonical_tag IN (`+placeholders+`)`,
			args...,
		)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var r EntitySearchResult
			var namesRaw string
			var banned int
			if err := rows.Scan(&r.CanonicalTag, &namesRaw, &r.DanbooruCount, &r.E621Count, &r.BasePriorTier, &banned); err != nil {
				rows.Close()
				return nil, err
			}
			r.Kind = "artist"
			r.IsBanned = banned != 0
			r.OtherNames = decodeStringArray(namesRaw)
			r.Source = "pack"
			results = append(results, r)
		}
		rows.Close()
	}
	return results, nil
}

// buildFTSQuery safely quotes user search tokens for SQLite FTS5 prefix matching
// so parentheses, colons, punctuation, or FTS operators never trigger syntax errors.
func buildFTSQuery(raw string) string {
	tokens := strings.FieldsFunc(raw, func(r rune) bool {
		return unicode.IsSpace(r) || r == '_' || r == '(' || r == ')' || r == ':' || r == '"' || r == '*' || r == ',' || r == ';' || r == '/' || r == '\\'
	})
	parts := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		escaped := strings.ReplaceAll(tok, `"`, `""`)
		parts = append(parts, `"`+escaped+`"*`)
		if len(parts) >= 8 {
			break
		}
	}
	return strings.Join(parts, " ")
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

// GetEntity returns the unified Three-Tier profile for a character or artist.
// Missing packs and unlisted entities degrade cleanly (found: false, unlisted).
func (s *Service) GetEntity(ctx context.Context, rawKind, rawTag string) (EntityProfile, error) {
	kind := strings.ToLower(strings.TrimSpace(rawKind))
	if !ValidEntityKind(kind) {
		return EntityProfile{}, validationError("entity kind 必须为 character 或 artist")
	}
	tag := normalizeTag(rawTag)
	if tag == "" || len(tag) > 256 {
		return EntityProfile{}, validationError("entity tag 无效")
	}

	pack := s.acquirePack()
	installed := pack != nil
	if pack != nil {
		defer pack.release()
	}

	canonicalTag := tag
	if pack != nil {
		var aliasTarget string
		if err := pack.db.QueryRowContext(ctx, `SELECT canonical_tag FROM tag_aliases WHERE alias = ?`, tag).Scan(&aliasTarget); err == nil && aliasTarget != "" {
			canonicalTag = aliasTarget
		}
	}

	profile := EntityProfile{
		Installed:       installed,
		Found:           false,
		Kind:            kind,
		CanonicalTag:    canonicalTag,
		Source:          "none",
		Looks:           []string{},
		Outfit:          []string{},
		CoreTags:        []string{},
		CompositionTags: []string{},
		StyleMediumTags: []string{},
		OtherNames:      []string{},
		BasePriorTier:   TierUnlisted,
		PixivTags:       []string{},
		URLs:            []string{},
		Variants:        []EntityVariant{},
	}

	// Tier 1: Offline pack lookup
	if pack != nil {
		if kind == "character" {
			var looksRaw, outfitRaw, coreRaw, namesRaw, pixivRaw string
			err := pack.db.QueryRowContext(
				ctx,
				`SELECT base_character, copyright, looks_json, outfit_json, core_tags_json,
				        other_names_json, danbooru_count, solo_count, base_prior_tier,
				        pixiv_tags_json, wiki_url
				 FROM characters WHERE canonical_tag = ?`,
				canonicalTag,
			).Scan(
				&profile.BaseCharacter, &profile.Copyright, &looksRaw, &outfitRaw, &coreRaw,
				&namesRaw, &profile.DanbooruCount, &profile.SoloCount, &profile.BasePriorTier,
				&pixivRaw, &profile.WikiURL,
			)
			if err == nil {
				profile.Found = true
				profile.Source = "pack"
				profile.Looks = decodeStringArray(looksRaw)
				profile.Outfit = decodeStringArray(outfitRaw)
				profile.CoreTags = decodeStringArray(coreRaw)
				profile.OtherNames = decodeStringArray(namesRaw)
				profile.PixivTags = decodeStringArray(pixivRaw)

				baseKey := profile.BaseCharacter
				if baseKey == "" {
					baseKey = canonicalTag
				}
				vRows, vErr := pack.db.QueryContext(
					ctx,
					`SELECT canonical_tag, other_names_json, danbooru_count, solo_count, base_prior_tier
					 FROM characters WHERE base_character = ? AND canonical_tag != ?
					 ORDER BY danbooru_count DESC, canonical_tag ASC`,
					baseKey, canonicalTag,
				)
				if vErr == nil {
					for vRows.Next() {
						var v EntityVariant
						var vNames string
						if vRows.Scan(&v.CanonicalTag, &vNames, &v.DanbooruCount, &v.SoloCount, &v.BasePriorTier) == nil {
							v.OtherNames = decodeStringArray(vNames)
							profile.Variants = append(profile.Variants, v)
						}
					}
					vRows.Close()
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return EntityProfile{}, err
			}
		} else {
			var namesRaw, pixivRaw, urlsRaw string
			var banned int
			err := pack.db.QueryRowContext(
				ctx,
				`SELECT other_names_json, danbooru_count, e621_count, base_prior_tier,
				        is_banned, pixiv_tags_json, urls_json, wiki_url
				 FROM artists WHERE canonical_tag = ?`,
				canonicalTag,
			).Scan(
				&namesRaw, &profile.DanbooruCount, &profile.E621Count, &profile.BasePriorTier,
				&banned, &pixivRaw, &urlsRaw, &profile.WikiURL,
			)
			if err == nil {
				profile.Found = true
				profile.Source = "pack"
				profile.IsBanned = banned != 0
				profile.OtherNames = decodeStringArray(namesRaw)
				profile.PixivTags = decodeStringArray(pixivRaw)
				profile.URLs = decodeStringArray(urlsRaw)
			} else if !errors.Is(err, sql.ErrNoRows) {
				return EntityProfile{}, err
			}
		}
	}

	// Tier 2: Live Danbooru enrichment cache
	if s.cache != nil {
		rec, err := s.cache.Get(ctx, kind, canonicalTag)
		if err != nil {
			return EntityProfile{}, err
		}
		if rec != nil {
			refAt := rec.FetchedAt
			profile.RefreshedAt = &refAt
			profile.CacheStale = s.now().Unix() > rec.ExpiresAt
			if rec.Payload.Found {
				if !profile.Found {
					profile.Found = true
					profile.Source = "live_cache"
				} else {
					profile.Source = "pack+live_cache"
				}
				if profile.Copyright == "" && rec.Payload.Copyright != "" {
					profile.Copyright = rec.Payload.Copyright
				}
				if profile.BaseCharacter == "" && kind == "character" {
					profile.BaseCharacter = canonicalTag
				}
				profile.Looks = appendUniqueStrings(profile.Looks, rec.Payload.Looks)
				profile.Outfit = appendUniqueStrings(profile.Outfit, rec.Payload.Outfit)
				profile.CoreTags = appendUniqueStrings(profile.CoreTags, rec.Payload.CoreTags)
				profile.CompositionTags = appendUniqueStrings(profile.CompositionTags, rec.Payload.CompositionTags)
				profile.StyleMediumTags = appendUniqueStrings(profile.StyleMediumTags, rec.Payload.StyleMediumTags)
				profile.OtherNames = appendUniqueStrings(profile.OtherNames, rec.Payload.OtherNames)
				profile.PixivTags = appendUniqueStrings(profile.PixivTags, rec.Payload.PixivTags)
				profile.URLs = appendUniqueStringsExact(profile.URLs, rec.Payload.URLs)
				if rec.Payload.DanbooruCount > profile.DanbooruCount {
					profile.DanbooruCount = rec.Payload.DanbooruCount
					profile.BasePriorTier = ComputeBasePriorTier(kind, profile.DanbooruCount, profile.E621Count)
				} else if profile.BasePriorTier == TierUnlisted && rec.Payload.BasePriorTier != "" {
					profile.BasePriorTier = rec.Payload.BasePriorTier
				}
				if rec.Payload.IsBanned {
					profile.IsBanned = true
				}
				if profile.WikiURL == "" && rec.Payload.WikiURL != "" {
					profile.WikiURL = rec.Payload.WikiURL
				}
				if rec.Payload.WikiExcerpt != "" {
					profile.WikiExcerpt = rec.Payload.WikiExcerpt
				}
			}
		}
	}

	// Tier 3: Personal entity card overlay
	if s.personal != nil {
		card, err := s.personal.findCardByEntity(ctx, kind, canonicalTag)
		if err != nil {
			return EntityProfile{}, err
		}
		if card != nil {
			profile.PersonalCard = card
			if !profile.Found {
				profile.Found = true
				profile.Source = "personal"
				profile.Looks = appendUniqueStrings(profile.Looks, card.Looks)
				profile.StyleMediumTags = appendUniqueStrings(profile.StyleMediumTags, card.StyleMediumTags)
				profile.OtherNames = appendUniqueStrings(profile.OtherNames, []string{card.Name})
			} else {
				profile.Source += "+personal"
			}
		}
	}

	return profile, nil
}

// ResolveTags performs batch lookup of Danbooru tags, expanding aliases,
// implications, near-synonyms, CN/JP other_names, 8-slot ontology, anti-pattern
// image_action_hint, and Tier 3 personal overrides (global < entity < dataset).
func (s *Service) ResolveTags(ctx context.Context, req ResolveTagsRequest) (ResolveTagsResponse, error) {
	if len(req.Tags) > MaxBatchResolveTags {
		return ResolveTagsResponse{}, validationError("单次最多解析 2000 个标签")
	}

	pack := s.acquirePack()
	installed := pack != nil
	if pack != nil {
		defer pack.release()
	}

	if len(req.Tags) == 0 {
		return ResolveTagsResponse{
			Installed: installed,
			Items:     []ResolvedTag{},
			ByTag:     map[string]ResolvedTag{},
		}, nil
	}

	normalizedQueries := make([]string, len(req.Tags))
	uniqueNorms := make([]string, 0, len(req.Tags))
	seenNorm := make(map[string]bool, len(req.Tags))
	for i, raw := range req.Tags {
		norm := normalizeTag(raw)
		normalizedQueries[i] = norm
		if norm != "" && !seenNorm[norm] {
			seenNorm[norm] = true
			uniqueNorms = append(uniqueNorms, norm)
		}
	}

	aliasToCanonical := map[string]string{}
	if pack != nil && len(uniqueNorms) > 0 {
		for _, chunk := range chunkStrings(uniqueNorms, sqlBatchChunkSize) {
			ph, args := sqlPlaceholders(chunk)
			rows, err := pack.db.QueryContext(ctx, `SELECT alias, canonical_tag FROM tag_aliases WHERE alias IN (`+ph+`)`, args...)
			if err != nil {
				return ResolveTagsResponse{}, err
			}
			for rows.Next() {
				var a, c string
				if rows.Scan(&a, &c) == nil {
					aliasToCanonical[a] = c
				}
			}
			rows.Close()
		}
	}

	canonicals := make([]string, 0, len(uniqueNorms))
	seenCanon := make(map[string]bool, len(uniqueNorms))
	for _, norm := range uniqueNorms {
		c := norm
		if mapped, ok := aliasToCanonical[norm]; ok {
			c = mapped
		}
		if c != "" && !seenCanon[c] {
			seenCanon[c] = true
			canonicals = append(canonicals, c)
		}
	}

	type packTagRow struct {
		canonicalTag    string
		category        string
		loraSlot        string
		l1              string
		l2              string
		parentTag       string
		postCount       int
		otherNames      []string
		imageActionHint string
		deprecated      bool
	}
	tagMap := map[string]packTagRow{}
	revAliases := map[string][]string{}
	impliesMap := map[string][]string{}
	impliedByMap := map[string][]string{}
	synMap := map[string][]string{}

	if pack != nil && len(canonicals) > 0 {
		for _, chunk := range chunkStrings(canonicals, sqlBatchChunkSize) {
			ph, args := sqlPlaceholders(chunk)

			rows, err := pack.db.QueryContext(
				ctx,
				`SELECT canonical_tag, danbooru_category, lora_slot, category_l1, category_l2,
				        parent_tag, post_count, other_names_json, image_action_hint, deprecated
				 FROM tags WHERE canonical_tag IN (`+ph+`)`,
				args...,
			)
			if err != nil {
				return ResolveTagsResponse{}, err
			}
			for rows.Next() {
				var r packTagRow
				var namesRaw string
				var dep int
				if err := rows.Scan(
					&r.canonicalTag, &r.category, &r.loraSlot, &r.l1, &r.l2,
					&r.parentTag, &r.postCount, &namesRaw, &r.imageActionHint, &dep,
				); err != nil {
					rows.Close()
					return ResolveTagsResponse{}, err
				}
				r.otherNames = decodeStringArray(namesRaw)
				r.deprecated = dep != 0
				tagMap[r.canonicalTag] = r
			}
			rows.Close()

			// Reverse aliases
			if aRows, err := pack.db.QueryContext(ctx, `SELECT alias, canonical_tag FROM tag_aliases WHERE canonical_tag IN (`+ph+`) ORDER BY alias ASC`, args...); err == nil {
				for aRows.Next() {
					var a, c string
					if aRows.Scan(&a, &c) == nil {
						revAliases[c] = append(revAliases[c], a)
					}
				}
				aRows.Close()
			}

			// Implications (outbound & inbound)
			if iRows, err := pack.db.QueryContext(ctx, `SELECT antecedent, consequent FROM tag_implications WHERE antecedent IN (`+ph+`) ORDER BY consequent ASC`, args...); err == nil {
				for iRows.Next() {
					var ant, cons string
					if iRows.Scan(&ant, &cons) == nil {
						impliesMap[ant] = append(impliesMap[ant], cons)
					}
				}
				iRows.Close()
			}
			if ibRows, err := pack.db.QueryContext(ctx, `SELECT antecedent, consequent FROM tag_implications WHERE consequent IN (`+ph+`) ORDER BY antecedent ASC`, args...); err == nil {
				for ibRows.Next() {
					var ant, cons string
					if ibRows.Scan(&ant, &cons) == nil {
						impliedByMap[cons] = append(impliedByMap[cons], ant)
					}
				}
				ibRows.Close()
			}

			// Near-synonyms (symmetric lookup)
			doubleArgs := append(append([]any(nil), args...), args...)
			if sRows, err := pack.db.QueryContext(
				ctx,
				`SELECT tag_a, tag_b FROM tag_near_synonyms WHERE tag_a IN (`+ph+`) OR tag_b IN (`+ph+`)`,
				doubleArgs...,
			); err == nil {
				for sRows.Next() {
					var a, b string
					if sRows.Scan(&a, &b) == nil {
						if seenCanon[a] && !slices.Contains(synMap[a], b) {
							synMap[a] = append(synMap[a], b)
						}
						if seenCanon[b] && !slices.Contains(synMap[b], a) {
							synMap[b] = append(synMap[b], a)
						}
					}
				}
				sRows.Close()
			}
		}
	}

	// Tier 3 personal overrides in strict precedence order: global < entity:<tag> < dataset:<id>
	scopes := []string{"global"}
	if entityNorm := normalizeTag(req.EntityTag); entityNorm != "" {
		scopes = append(scopes, "entity:"+entityNorm)
	}
	if ds := strings.TrimSpace(req.DatasetID); ds != "" {
		scopes = append(scopes, "dataset:"+ds)
	}
	var overridesByScope map[string]map[string]PersonalOverride
	if s.personal != nil {
		var err error
		overridesByScope, err = s.personal.overridesForScopes(ctx, scopes)
		if err != nil {
			return ResolveTagsResponse{}, err
		}
	}

	items := make([]ResolvedTag, 0, len(req.Tags))
	byTag := make(map[string]ResolvedTag, len(req.Tags))

	for i, raw := range req.Tags {
		norm := normalizedQueries[i]
		canonical := norm
		aliasOf := ""
		if mapped, ok := aliasToCanonical[norm]; ok {
			canonical = mapped
			aliasOf = mapped
		}

		rt := ResolvedTag{
			Query:        raw,
			CanonicalTag: canonical,
			Found:        false,
			Source:       "unknown",
			OtherNames:   []string{},
			AliasOf:      aliasOf,
			Aliases:      nonNilStrings(revAliases[canonical]),
			Implies:      nonNilStrings(impliesMap[canonical]),
			ImpliedBy:    nonNilStrings(impliedByMap[canonical]),
			NearSynonyms: sortedStrings(synMap[canonical]),
		}

		if row, ok := tagMap[canonical]; ok {
			rt.Found = true
			rt.Source = "pack"
			rt.DanbooruCategory = row.category
			rt.LoraSlot = row.loraSlot
			rt.BaseLoraSlot = row.loraSlot
			rt.CategoryL1 = row.l1
			rt.CategoryL2 = row.l2
			rt.ParentTag = row.parentTag
			rt.PostCount = row.postCount
			rt.OtherNames = nonNilStrings(row.otherNames)
			rt.ImageActionHint = row.imageActionHint
			rt.BaseImageActionHint = row.imageActionHint
			rt.Deprecated = row.deprecated
		} else if canonical != "" {
			if slot, hint, known := fallbackClassifyTag(canonical); slot != "" {
				rt.LoraSlot = slot
				rt.BaseLoraSlot = slot
				rt.ImageActionHint = hint
				rt.BaseImageActionHint = hint
				if known {
					rt.Source = "fallback"
				} else {
					rt.Source = "heuristic"
				}
			}
		}

		// Merge Tier 3 overrides from least specific to most specific.
		for _, scope := range scopes {
			scopeMap := overridesByScope[scope]
			if len(scopeMap) == 0 {
				continue
			}
			ov, ok := scopeMap[canonical]
			if !ok && norm != canonical {
				ov, ok = scopeMap[norm]
			}
			if !ok {
				continue
			}
			if ov.LoraSlot != "" {
				rt.LoraSlot = ov.LoraSlot
			}
			// Explicit override replaces image_action_hint (including setting exclude_image or clearing it if slot was changed).
			if ov.ImageActionHint != "" || ov.LoraSlot != "" {
				rt.ImageActionHint = ov.ImageActionHint
			}
			rt.OverrideApplied = true
			rt.OverrideScope = scope
			rt.Found = true
			if rt.Source == "unknown" || rt.Source == "fallback" || rt.Source == "heuristic" {
				rt.Source = "personal"
			} else {
				rt.Source = "pack+personal"
			}
		}

		items = append(items, rt)
		byTag[raw] = rt
	}

	return ResolveTagsResponse{
		Installed: installed,
		Items:     items,
		ByTag:     byTag,
	}, nil
}

func sqlPlaceholders(values []string) (string, []any) {
	ph := make([]string, len(values))
	args := make([]any, len(values))
	for i, v := range values {
		ph[i] = "?"
		args[i] = v
	}
	return strings.Join(ph, ","), args
}

func chunkStrings(values []string, size int) [][]string {
	if len(values) == 0 {
		return nil
	}
	chunks := make([][]string, 0, (len(values)+size-1)/size)
	for i := 0; i < len(values); i += size {
		chunks = append(chunks, values[i:min(i+size, len(values))])
	}
	return chunks
}

func decodeStringArray(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func decodeRawArray(raw string) []json.RawMessage {
	if strings.TrimSpace(raw) == "" {
		return []json.RawMessage{}
	}
	var out []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []json.RawMessage{}
	}
	return out
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func sortedStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}

func normalizeTagSlice(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, raw := range in {
		t := normalizeTag(raw)
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

func appendUniqueStrings(base, extra []string) []string {
	out := make([]string, 0, len(base)+len(extra))
	seen := map[string]bool{}
	for _, item := range base {
		s := strings.TrimSpace(item)
		key := strings.ToLower(s)
		if s != "" && !seen[key] {
			seen[key] = true
			out = append(out, s)
		}
	}
	for _, item := range extra {
		s := strings.TrimSpace(item)
		key := strings.ToLower(s)
		if s != "" && !seen[key] {
			seen[key] = true
			out = append(out, s)
		}
	}
	return out
}

func appendUniqueStringsExact(base, extra []string) []string {
	out := make([]string, 0, len(base)+len(extra))
	seen := map[string]bool{}
	for _, item := range base {
		s := strings.TrimSpace(item)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, item := range extra {
		s := strings.TrimSpace(item)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
