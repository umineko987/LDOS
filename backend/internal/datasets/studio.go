package datasets

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Check the config the editor actually saw, inside the same transaction as
// the PATCH. Caption changes, selection and image version changes are unrelated.
func guardConfig(ctx context.Context, tx *sql.Tx, id string, changes Record) (string, error) {
	next, ok := changes["config"].(Record)
	if !ok {
		return "", nil
	}
	var raw string
	if err := tx.QueryRowContext(ctx, "SELECT config_json FROM datasets WHERE id=?", id).Scan(&raw); err != nil {
		return "", err
	}
	current := object(raw)
	before, _ := jsonText(current["tag_blacklist"])
	after, err := jsonText(next["tag_blacklist"])
	if err != nil {
		return "", err
	}
	expected, guarded := changes["expected_config"].(Record)
	actual, _ := jsonText(current)
	seen, err := jsonText(expected)
	if err != nil {
		return "", err
	}
	if guarded && actual != seen || !guarded && before != after {
		return "", failure(409, "dataset_config_changed", "数据集设置已更新，请核对最新黑名单和训练目标后重试")
	}
	if before == after {
		return "", nil
	}
	var tags []string
	if json.Unmarshal([]byte(after), &tags) != nil || len(tags) > 500 {
		return "", validation()
	}
	for _, tag := range tags {
		if strings.TrimSpace(tag) == "" || utf8.RuneCountInString(tag) > 200 || strings.ContainsAny(tag, ",\r\n") {
			return "", validation()
		}
	}
	// Keep the difference in the studio history. A missing list and an explicit
	// empty list have different meanings when export defaults are resolved.
	params, err := jsonText(Record{"before": current["tag_blacklist"], "after": next["tag_blacklist"]})
	if err != nil {
		return "", err
	}
	changed := map[string]bool{}
	for _, list := range [][]string{stringList(current["tag_blacklist"]), tags} {
		for _, t := range unique(list) {
			changed[t] = !changed[t]
		}
	}
	n := 0
	for _, t := range changed {
		if t {
			n++
		}
	}
	stats, _ := jsonText(Record{"written": n})
	batch := uuid.NewString()
	_, err = tx.ExecContext(ctx, `INSERT INTO caption_batches(id,dataset_id,track,kind,params_json,stats_json,created_at) VALUES(?,?,'tags','blacklist',?,?,?)`, batch, id, params, stats, now())
	return batch, err
}

// StudioMember uses the same roots, live asset and effective human/automatic
// exclusion rules as StageInput("export"), without loading the entire dataset
// for every single description in a rewrite run.
func (s *Service) StudioMember(ctx context.Context, id, asset string) (bool, error) {
	q := "SELECT a.id FROM gallery_assets a WHERE a.id=? AND a.lifecycle_state='active' AND a.dedup_visibility!='excluded' AND " + memberPredicate()
	args := append([]any{asset}, memberArgs(id)...)
	for _, stage := range Stages[:len(Stages)-1] {
		q += " AND NOT " + effectiveStageExcludedSQL()
		args = append(args, effectiveStageExcludedArgs(id, stage)...)
	}
	row, e := s.deps.Store.QueryRow(ctx, q, args...)
	return row != nil, e
}

// DarkroomMembers lists names and effective geometry, never private paths,
// image contents or masks. A pending count is enough for the contact sheet.
func (s *Service) DarkroomMembers(ctx context.Context, id string) ([]Record, error) {
	if err := s.Require(ctx, id); err != nil {
		return nil, err
	}
	args := append([]any{id, id}, memberArgs(id)...)
	return s.deps.Store.QueryRows(ctx, `SELECT a.id AS asset_id,a.name,a.content_version,
 COALESCE(h.revision,0) AS revision,COALESCE(h.version_id,'') AS version_id,
 COALESCE(v.width,a.width,0) AS width,COALESCE(v.height,a.height,0) AS height,
 CASE WHEN coalesce(h.version_id,'')<>'' AND (v.id IS NULL OR v.base_content_version!=a.content_version OR (a.content_sha256!='' AND a.content_sha256!=v.base_sha256)) THEN 1 ELSE 0 END AS conflict,
 (SELECT COUNT(*) FROM dataset_image_versions p WHERE p.dataset_id=? AND p.asset_id=a.id AND p.state IN ('candidate','risk')) AS pending
 FROM gallery_assets a LEFT JOIN dataset_image_heads h ON h.dataset_id=? AND h.asset_id=a.id
 LEFT JOIN dataset_image_versions v ON v.id=h.version_id AND v.dataset_id=h.dataset_id AND v.asset_id=h.asset_id
 WHERE a.lifecycle_state='active' AND `+memberPredicate()+` ORDER BY a.sort_key,a.name,a.id`, args...)
}
