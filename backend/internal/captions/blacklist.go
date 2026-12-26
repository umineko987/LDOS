package captions

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
)

// Only the most recent outstanding blacklist edit can be undone. Never
// replace the whole saved config with an old snapshot of the training brief.
func (s *Service) undoBlacklist(ctx context.Context, owner captionOwner, id string, b Row) (Row, error) {
	n := Number(b["stats"].(Row)["written"])
	stats := Row{"total": n, "restored": n, "failed": 0, "conflicts": 0}
	params := b["params"].(Row)
	err := s.deps.Store.WithDatasetDeletionLock(ctx, owner.id, func() error {
		return s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
			var raw, latest string
			err := tx.QueryRowContext(ctx, `SELECT config_json,coalesce((SELECT id FROM caption_batches WHERE dataset_id=d.id AND kind='blacklist' AND undone_at IS NULL ORDER BY created_at DESC,rowid DESC LIMIT 1),'') FROM datasets d WHERE d.id=? AND lifecycle_state='active'`, owner.id).Scan(&raw, &latest)
			if err != nil {
				return err
			}
			var config Row
			dec := json.NewDecoder(strings.NewReader(raw))
			dec.UseNumber()
			if err = dec.Decode(&config); err != nil {
				return err
			}
			if latest != id || encode(config["tag_blacklist"]) != encode(params["after"]) {
				return Fail(409, "dataset_config_changed", "黑名单已变动，请先撤销较新的黑名单批次")
			}
			if params["before"] == nil {
				delete(config, "tag_blacklist")
			} else {
				config["tag_blacklist"] = params["before"]
			}
			t := now()
			if _, err = tx.ExecContext(ctx, "UPDATE datasets SET config_json=?,updated_at=? WHERE id=?", encode(config), t, owner.id); err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, "UPDATE caption_batches SET undone_at=?,undo_stats_json=? WHERE id=?", t, encode(stats), id)
			return err
		})
	})
	if err != nil {
		return nil, err
	}
	s.publish(owner, id, "undo", int(n))
	return owner.project(Row{"batch_id": id, "undone": true, "stats": stats, "conflicts": []Row{}, "failed": []Row{}}), nil
}
