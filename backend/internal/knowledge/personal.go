package knowledge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"

	_ "modernc.org/sqlite"
)

const personalSchemaSQL = `
CREATE TABLE IF NOT EXISTS personal_meta (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	schema_version INTEGER NOT NULL
);
INSERT OR IGNORE INTO personal_meta (id, schema_version) VALUES (1, 1);

CREATE TABLE IF NOT EXISTS personal_tag_overrides (
	scope TEXT NOT NULL,
	tag TEXT NOT NULL,
	lora_slot TEXT NOT NULL DEFAULT '',
	image_action_hint TEXT NOT NULL DEFAULT '',
	updated_at REAL NOT NULL,
	PRIMARY KEY (scope, tag)
);
CREATE INDEX IF NOT EXISTS idx_personal_overrides_tag ON personal_tag_overrides(tag);

CREATE TABLE IF NOT EXISTS personal_entity_cards (
	id TEXT PRIMARY KEY,
	kind TEXT NOT NULL,
	name TEXT NOT NULL,
	canonical_tag TEXT NOT NULL DEFAULT '',
	is_oc INTEGER NOT NULL DEFAULT 0,
	looks_json TEXT NOT NULL DEFAULT '[]',
	outfit_clusters_json TEXT NOT NULL DEFAULT '[]',
	style_medium_tags_json TEXT NOT NULL DEFAULT '[]',
	notes TEXT NOT NULL DEFAULT '',
	ccip_centroid_b64 TEXT NOT NULL DEFAULT '',
	kaloscope_centroid_b64 TEXT NOT NULL DEFAULT '',
	source_dataset_id TEXT NOT NULL DEFAULT '',
	updated_at REAL NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_personal_cards_kind_tag ON personal_entity_cards(kind, canonical_tag);
`

type personalStore struct {
	path string
	db   *sql.DB
	mu   sync.Mutex
}

func openPersonalStore(path string) (*personalStore, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := ensurePrivateDir(filepath.Dir(abs)); err != nil {
		return nil, err
	}
	if err := secureSQLiteFiles(abs); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite", sqliteDSN(abs, false))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err := db.Exec(personalSchemaSQL); err != nil {
		_ = db.Close()
		return nil, err
	}
	_ = secureSQLiteFiles(abs)
	return &personalStore{path: abs, db: db}, nil
}

func (p *personalStore) Close() error {
	if p == nil || p.db == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	err := p.db.Close()
	_ = secureSQLiteFiles(p.path)
	return err
}

func (p *personalStore) Counts(ctx context.Context) (overrides int, cards int) {
	if p == nil || p.db == nil {
		return 0, 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	_ = p.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM personal_tag_overrides").Scan(&overrides)
	_ = p.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM personal_entity_cards").Scan(&cards)
	return overrides, cards
}

// --- Personal Tag Slot Overrides CRUD ---

func (s *Service) ListOverrides(ctx context.Context, scopeFilter string) ([]PersonalOverride, error) {
	scopeFilter = strings.TrimSpace(scopeFilter)
	if scopeFilter != "" {
		normalized, err := validateOverrideScope(scopeFilter)
		if err != nil {
			return nil, err
		}
		scopeFilter = normalized
	}
	if s.personal == nil {
		return []PersonalOverride{}, nil
	}
	s.personal.mu.Lock()
	defer s.personal.mu.Unlock()

	var rows *sql.Rows
	var err error
	if scopeFilter != "" {
		rows, err = s.personal.db.QueryContext(
			ctx,
			`SELECT scope, tag, lora_slot, image_action_hint, updated_at
			 FROM personal_tag_overrides WHERE scope = ? ORDER BY tag ASC`,
			scopeFilter,
		)
	} else {
		rows, err = s.personal.db.QueryContext(
			ctx,
			`SELECT scope, tag, lora_slot, image_action_hint, updated_at
			 FROM personal_tag_overrides ORDER BY scope ASC, tag ASC`,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := []PersonalOverride{}
	for rows.Next() {
		var ov PersonalOverride
		if err := rows.Scan(&ov.Scope, &ov.Tag, &ov.LoraSlot, &ov.ImageActionHint, &ov.UpdatedAt); err != nil {
			return nil, err
		}
		items = append(items, ov)
	}
	return items, rows.Err()
}

func (s *Service) UpsertOverride(ctx context.Context, ov PersonalOverride) (PersonalOverride, error) {
	scope, err := validateOverrideScope(ov.Scope)
	if err != nil {
		return PersonalOverride{}, err
	}
	tag := normalizeTag(ov.Tag)
	if tag == "" || utf8.RuneCountInString(tag) > 256 {
		return PersonalOverride{}, validationError("tag 不能为空且不能超过 256 字符")
	}
	slot := strings.TrimSpace(ov.LoraSlot)
	hint := strings.TrimSpace(ov.ImageActionHint)
	if slot != "" && !ValidLoraSlot(slot) {
		return PersonalOverride{}, validationError("lora_slot 必须为 8 个标准语义槽之一")
	}
	if !ValidImageActionHint(hint) {
		return PersonalOverride{}, validationError("image_action_hint 必须为空或 exclude_image")
	}
	if slot == "" && hint == "" {
		return PersonalOverride{}, validationError("lora_slot 和 image_action_hint 不能同时为空")
	}
	now := float64(s.now().UnixNano()) / 1e9
	result := PersonalOverride{
		Scope:           scope,
		Tag:             tag,
		LoraSlot:        slot,
		ImageActionHint: hint,
		UpdatedAt:       now,
	}
	s.personal.mu.Lock()
	defer s.personal.mu.Unlock()
	_, err = s.personal.db.ExecContext(
		ctx,
		`INSERT INTO personal_tag_overrides (scope, tag, lora_slot, image_action_hint, updated_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(scope, tag) DO UPDATE SET
		   lora_slot = excluded.lora_slot,
		   image_action_hint = excluded.image_action_hint,
		   updated_at = excluded.updated_at`,
		result.Scope, result.Tag, result.LoraSlot, result.ImageActionHint, result.UpdatedAt,
	)
	if err != nil {
		return PersonalOverride{}, err
	}
	return result, nil
}

func (s *Service) DeleteOverride(ctx context.Context, rawScope, rawTag string) (bool, error) {
	scope, err := validateOverrideScope(rawScope)
	if err != nil {
		return false, err
	}
	tag := normalizeTag(rawTag)
	if tag == "" {
		return false, validationError("tag 不能为空")
	}
	s.personal.mu.Lock()
	defer s.personal.mu.Unlock()
	res, err := s.personal.db.ExecContext(
		ctx,
		`DELETE FROM personal_tag_overrides WHERE scope = ? AND tag = ?`,
		scope, tag,
	)
	if err != nil {
		return false, err
	}
	affected, _ := res.RowsAffected()
	return affected > 0, nil
}

func (s *Service) ClearOverrides(ctx context.Context, rawScope string) (int64, error) {
	scope := strings.TrimSpace(rawScope)
	if scope != "" {
		normalized, err := validateOverrideScope(scope)
		if err != nil {
			return 0, err
		}
		scope = normalized
	}
	if s.personal == nil {
		return 0, nil
	}
	s.personal.mu.Lock()
	defer s.personal.mu.Unlock()
	var (
		res sql.Result
		err error
	)
	if scope != "" {
		res, err = s.personal.db.ExecContext(ctx, `DELETE FROM personal_tag_overrides WHERE scope = ?`, scope)
	} else {
		res, err = s.personal.db.ExecContext(ctx, `DELETE FROM personal_tag_overrides`)
	}
	if err != nil {
		return 0, err
	}
	affected, _ := res.RowsAffected()
	return affected, nil
}

func (p *personalStore) overridesForScopes(ctx context.Context, scopes []string) (map[string]map[string]PersonalOverride, error) {
	result := make(map[string]map[string]PersonalOverride, len(scopes))
	if p == nil || p.db == nil || len(scopes) == 0 {
		return result, nil
	}
	placeholders := make([]string, len(scopes))
	args := make([]any, len(scopes))
	for i, sc := range scopes {
		placeholders[i] = "?"
		args[i] = sc
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	rows, err := p.db.QueryContext(
		ctx,
		`SELECT scope, tag, lora_slot, image_action_hint, updated_at
		 FROM personal_tag_overrides
		 WHERE scope IN (`+strings.Join(placeholders, ",")+`)`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ov PersonalOverride
		if err := rows.Scan(&ov.Scope, &ov.Tag, &ov.LoraSlot, &ov.ImageActionHint, &ov.UpdatedAt); err != nil {
			return nil, err
		}
		if result[ov.Scope] == nil {
			result[ov.Scope] = map[string]PersonalOverride{}
		}
		result[ov.Scope][ov.Tag] = ov
	}
	return result, rows.Err()
}

// --- Personal Local Entity Cards CRUD ---

func normalizePersonalCard(in PersonalCard, requireID bool) (PersonalCard, error) {
	card := in
	card.Kind = NormalizeCardKind(card.Kind)
	if !ValidCardKind(card.Kind) {
		return PersonalCard{}, validationError("kind 必须为 character、style 或 concept")
	}
	card.Name = strings.TrimSpace(card.Name)
	if card.Name == "" || !utf8.ValidString(card.Name) || utf8.RuneCountInString(card.Name) > 200 {
		return PersonalCard{}, validationError("name 不能为空且不能超过 200 字符")
	}
	card.CanonicalTag = normalizeTag(card.CanonicalTag)
	if utf8.RuneCountInString(card.CanonicalTag) > 256 {
		return PersonalCard{}, validationError("canonical_tag 过长")
	}
	card.ID = strings.TrimSpace(card.ID)
	if card.ID == "" {
		if requireID {
			return PersonalCard{}, validationError("id 不能为空")
		}
		card.ID = uuid.NewString()
	} else if utf8.RuneCountInString(card.ID) > 128 || strings.ContainsAny(card.ID, "/\\\r\n\t ") {
		return PersonalCard{}, validationError("id 格式无效")
	}
	card.Looks = normalizeTagSlice(card.Looks)
	card.StyleMediumTags = normalizeTagSlice(card.StyleMediumTags)
	if card.OutfitClusters == nil {
		card.OutfitClusters = []json.RawMessage{}
	}
	for _, cluster := range card.OutfitClusters {
		if len(cluster) == 0 || !json.Valid(cluster) {
			return PersonalCard{}, validationError("outfit_clusters 元素必须为合法 JSON")
		}
	}
	if !utf8.ValidString(card.Notes) || utf8.RuneCountInString(card.Notes) > 8000 {
		return PersonalCard{}, validationError("notes 过长或包含非法 UTF-8")
	}
	var err error
	if card.CCIPCentroidB64, err = validateBase64Optional(card.CCIPCentroidB64); err != nil {
		return PersonalCard{}, err
	}
	if card.KaloscopeCentroidB64, err = validateBase64Optional(card.KaloscopeCentroidB64); err != nil {
		return PersonalCard{}, err
	}
	card.SourceDatasetID = strings.TrimSpace(card.SourceDatasetID)
	if utf8.RuneCountInString(card.SourceDatasetID) > 128 {
		return PersonalCard{}, validationError("source_dataset_id 过长")
	}
	return card, nil
}

func scanPersonalCard(scanner interface{ Scan(...any) error }) (PersonalCard, error) {
	var card PersonalCard
	var isOC int
	var looksRaw, outfitsRaw, styleRaw string
	err := scanner.Scan(
		&card.ID, &card.Kind, &card.Name, &card.CanonicalTag, &isOC,
		&looksRaw, &outfitsRaw, &styleRaw, &card.Notes,
		&card.CCIPCentroidB64, &card.KaloscopeCentroidB64, &card.SourceDatasetID, &card.UpdatedAt,
	)
	if err != nil {
		return PersonalCard{}, err
	}
	card.IsOC = isOC != 0
	card.Looks = decodeStringArray(looksRaw)
	card.StyleMediumTags = decodeStringArray(styleRaw)
	card.OutfitClusters = decodeRawArray(outfitsRaw)
	return card, nil
}

func (s *Service) ListCards(ctx context.Context, kindFilter string) ([]PersonalCard, error) {
	kindFilter = NormalizeCardKind(kindFilter)
	if kindFilter != "" && !ValidCardKind(kindFilter) {
		return nil, validationError("kind 必须为 character、style 或 concept")
	}
	if s.personal == nil {
		return []PersonalCard{}, nil
	}
	s.personal.mu.Lock()
	defer s.personal.mu.Unlock()
	var rows *sql.Rows
	var err error
	if kindFilter != "" {
		rows, err = s.personal.db.QueryContext(
			ctx,
			`SELECT id, kind, name, canonical_tag, is_oc, looks_json, outfit_clusters_json,
			        style_medium_tags_json, notes, ccip_centroid_b64, kaloscope_centroid_b64,
			        source_dataset_id, updated_at
			 FROM personal_entity_cards WHERE kind = ? ORDER BY updated_at DESC, id ASC`,
			kindFilter,
		)
	} else {
		rows, err = s.personal.db.QueryContext(
			ctx,
			`SELECT id, kind, name, canonical_tag, is_oc, looks_json, outfit_clusters_json,
			        style_medium_tags_json, notes, ccip_centroid_b64, kaloscope_centroid_b64,
			        source_dataset_id, updated_at
			 FROM personal_entity_cards ORDER BY updated_at DESC, id ASC`,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []PersonalCard{}
	for rows.Next() {
		card, err := scanPersonalCard(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, card)
	}
	return items, rows.Err()
}

func (s *Service) GetCard(ctx context.Context, id string) (*PersonalCard, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, validationError("card id 不能为空")
	}
	if s.personal == nil {
		return nil, nil
	}
	s.personal.mu.Lock()
	defer s.personal.mu.Unlock()
	row := s.personal.db.QueryRowContext(
		ctx,
		`SELECT id, kind, name, canonical_tag, is_oc, looks_json, outfit_clusters_json,
		        style_medium_tags_json, notes, ccip_centroid_b64, kaloscope_centroid_b64,
		        source_dataset_id, updated_at
		 FROM personal_entity_cards WHERE id = ?`,
		id,
	)
	card, err := scanPersonalCard(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &card, nil
}

func (s *Service) CreateCard(ctx context.Context, input PersonalCard) (PersonalCard, error) {
	card, err := normalizePersonalCard(input, false)
	if err != nil {
		return PersonalCard{}, err
	}
	card.UpdatedAt = float64(s.now().UnixNano()) / 1e9
	looksJSON, _ := json.Marshal(card.Looks)
	outfitsJSON, _ := json.Marshal(card.OutfitClusters)
	styleJSON, _ := json.Marshal(card.StyleMediumTags)
	isOC := 0
	if card.IsOC {
		isOC = 1
	}

	s.personal.mu.Lock()
	defer s.personal.mu.Unlock()
	_, err = s.personal.db.ExecContext(
		ctx,
		`INSERT INTO personal_entity_cards (
			id, kind, name, canonical_tag, is_oc, looks_json, outfit_clusters_json,
			style_medium_tags_json, notes, ccip_centroid_b64, kaloscope_centroid_b64,
			source_dataset_id, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		card.ID, card.Kind, card.Name, card.CanonicalTag, isOC,
		string(looksJSON), string(outfitsJSON), string(styleJSON),
		card.Notes, card.CCIPCentroidB64, card.KaloscopeCentroidB64,
		card.SourceDatasetID, card.UpdatedAt,
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return PersonalCard{}, failure(http.StatusConflict, "personal_card_exists", "本地实体卡片 ID 已存在")
		}
		return PersonalCard{}, err
	}
	return card, nil
}

func (s *Service) UpdateCard(ctx context.Context, id string, input PersonalCard) (PersonalCard, error) {
	input.ID = id
	card, err := normalizePersonalCard(input, true)
	if err != nil {
		return PersonalCard{}, err
	}
	card.UpdatedAt = float64(s.now().UnixNano()) / 1e9
	looksJSON, _ := json.Marshal(card.Looks)
	outfitsJSON, _ := json.Marshal(card.OutfitClusters)
	styleJSON, _ := json.Marshal(card.StyleMediumTags)
	isOC := 0
	if card.IsOC {
		isOC = 1
	}

	s.personal.mu.Lock()
	defer s.personal.mu.Unlock()
	res, err := s.personal.db.ExecContext(
		ctx,
		`UPDATE personal_entity_cards SET
			kind = ?, name = ?, canonical_tag = ?, is_oc = ?,
			looks_json = ?, outfit_clusters_json = ?, style_medium_tags_json = ?,
			notes = ?, ccip_centroid_b64 = ?, kaloscope_centroid_b64 = ?,
			source_dataset_id = ?, updated_at = ?
		 WHERE id = ?`,
		card.Kind, card.Name, card.CanonicalTag, isOC,
		string(looksJSON), string(outfitsJSON), string(styleJSON),
		card.Notes, card.CCIPCentroidB64, card.KaloscopeCentroidB64,
		card.SourceDatasetID, card.UpdatedAt, card.ID,
	)
	if err != nil {
		return PersonalCard{}, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return PersonalCard{}, failure(http.StatusNotFound, "personal_card_not_found", "本地实体卡片不存在")
	}
	return card, nil
}

func (s *Service) DeleteCard(ctx context.Context, id string) (bool, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return false, validationError("card id 不能为空")
	}
	s.personal.mu.Lock()
	defer s.personal.mu.Unlock()
	res, err := s.personal.db.ExecContext(ctx, `DELETE FROM personal_entity_cards WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	affected, _ := res.RowsAffected()
	return affected > 0, nil
}

func (p *personalStore) findCardByEntity(ctx context.Context, entityKind, canonicalTag string) (*PersonalCard, error) {
	if p == nil || p.db == nil || canonicalTag == "" {
		return nil, nil
	}
	cardKind := entityKind
	if entityKind == "artist" {
		cardKind = "style"
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	row := p.db.QueryRowContext(
		ctx,
		`SELECT id, kind, name, canonical_tag, is_oc, looks_json, outfit_clusters_json,
		        style_medium_tags_json, notes, ccip_centroid_b64, kaloscope_centroid_b64,
		        source_dataset_id, updated_at
		 FROM personal_entity_cards
		 WHERE kind = ? AND canonical_tag = ?
		 ORDER BY updated_at DESC LIMIT 1`,
		cardKind, canonicalTag,
	)
	card, err := scanPersonalCard(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &card, nil
}

func (p *personalStore) searchCards(ctx context.Context, query, entityKind string, limit int) ([]EntitySearchResult, error) {
	if p == nil || p.db == nil {
		return nil, nil
	}
	qLower := strings.ToLower(strings.TrimSpace(query))
	if qLower == "" {
		return nil, nil
	}
	qNorm := normalizeTag(query)
	cardKind := ""
	switch entityKind {
	case "character":
		cardKind = "character"
	case "artist", "style":
		cardKind = "style"
	case "concept":
		cardKind = "concept"
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	var rows *sql.Rows
	var err error
	if cardKind != "" {
		rows, err = p.db.QueryContext(
			ctx,
			`SELECT id, kind, name, canonical_tag, is_oc, looks_json, outfit_clusters_json,
			        style_medium_tags_json, notes, ccip_centroid_b64, kaloscope_centroid_b64,
			        source_dataset_id, updated_at
			 FROM personal_entity_cards WHERE kind = ? ORDER BY updated_at DESC LIMIT 200`,
			cardKind,
		)
	} else {
		rows, err = p.db.QueryContext(
			ctx,
			`SELECT id, kind, name, canonical_tag, is_oc, looks_json, outfit_clusters_json,
			        style_medium_tags_json, notes, ccip_centroid_b64, kaloscope_centroid_b64,
			        source_dataset_id, updated_at
			 FROM personal_entity_cards ORDER BY updated_at DESC LIMIT 200`,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	results := []EntitySearchResult{}
	for rows.Next() {
		card, err := scanPersonalCard(rows)
		if err != nil {
			continue
		}
		if !strings.Contains(strings.ToLower(card.Name), qLower) &&
			!strings.Contains(strings.ToLower(card.CanonicalTag), qLower) &&
			!(qNorm != "" && strings.Contains(card.CanonicalTag, qNorm)) &&
			!strings.Contains(strings.ToLower(card.Notes), qLower) {
			continue
		}
		resKind := card.Kind
		if resKind == "style" {
			resKind = "artist"
		}
		canonical := card.CanonicalTag
		if canonical == "" {
			canonical = card.ID
		}
		results = append(results, EntitySearchResult{
			Kind:          resKind,
			CanonicalTag:  canonical,
			DisplayName:   card.Name,
			OtherNames:    []string{card.Name},
			BasePriorTier: TierUnlisted,
			Source:        "personal",
		})
		if len(results) >= limit {
			break
		}
	}
	return results, rows.Err()
}
