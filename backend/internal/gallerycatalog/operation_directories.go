package gallerycatalog

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path"
	"strings"

	"golang.org/x/sys/unix"
	"ldos/backend/internal/store"
)

// Stored in the operation journal before moving the tree, including an explicit
// empty set for trees with no indexed members. Unindexed files still move with it.
type directoryMembers struct {
	Assets      []string `json:"assets"`
	Directories []string `json:"directories"`
}

func (s *Service) captureDirectoryMembers(ctx context.Context, root *SafeRoot, sid, indexedPath, diskPath, lifecycle string) (*directoryMembers, error) {
	members := &directoryMembers{}
	assetQuery := `SELECT a.id,a.relative_path FROM gallery_assets a
		WHERE a.source_id=? AND a.lifecycle_state=? AND instr(a.relative_path, ?)=1`
	if lifecycle == "trashed" {
		// Legacy directory logs may lack a member list. A separately logged
		// asset remains owned by that operation even if its path was reused.
		assetQuery += ` AND NOT EXISTS (SELECT 1 FROM gallery_file_operation_items i JOIN gallery_file_operations o ON o.id=i.operation_id
			WHERE i.asset_id=a.id AND i.item_type='asset' AND o.kind='trash' AND o.status='committed')`
	}
	assets, e := s.db.QueryRows(ctx, assetQuery, sid, lifecycle, indexedPath+"/")
	if e != nil {
		return nil, e
	}
	dirs, e := s.db.QueryRows(ctx, `SELECT id,relative_path FROM gallery_directories
		WHERE source_id=? AND lifecycle_state=? AND (relative_path=? OR instr(relative_path, ?)=1)`, sid, lifecycle, indexedPath, indexedPath+"/")
	if e != nil {
		return nil, e
	}
	for _, group := range []struct {
		rows []Row
		mode uint32
		ids  *[]string
	}{{assets, unix.S_IFREG, &members.Assets}, {dirs, unix.S_IFDIR, &members.Directories}} {
		for _, row := range group.rows {
			rel := strings.TrimPrefix(str(row, "relative_path"), indexedPath)
			st, e := root.Stat(path.Join(diskPath, rel))
			if errors.Is(e, os.ErrNotExist) || errors.Is(e, unix.ENOTDIR) {
				continue
			}
			if e != nil {
				return nil, e
			}
			if st.Mode&unix.S_IFMT == group.mode {
				*group.ids = append(*group.ids, str(row, "id"))
			}
		}
	}
	return members, nil
}

func changeDirectoryMembersTx(ctx context.Context, tx *sql.Tx, ids []string, kind string) error {
	if kind != "purge" {
		from, to := "active", "trashed"
		if kind == "restore" {
			from, to = to, from
		}
		_, e := tx.ExecContext(ctx, `UPDATE gallery_directories SET lifecycle_state=?,updated_at=?
			WHERE lifecycle_state=? AND id IN (SELECT value FROM json_each(?))`, to, now(), from, jsonText(ids))
		return e
	}
	rows, e := store.QueryRowsTx(ctx, tx, `SELECT id FROM gallery_directories WHERE lifecycle_state='trashed'
		AND id IN (SELECT value FROM json_each(?)) ORDER BY length(relative_path) DESC`, jsonText(ids))
	if e != nil {
		return e
	}
	for _, row := range rows {
		// A directory is also the foreign-key parent of assets (or directories)
		// owned by older operations. Do not let ON DELETE CASCADE remove them.
		if _, e = tx.ExecContext(ctx, `DELETE FROM gallery_directories WHERE id=?
			AND NOT EXISTS(SELECT 1 FROM gallery_directories WHERE parent_id=?)
			AND NOT EXISTS(SELECT 1 FROM gallery_assets WHERE directory_id=?)`, row["id"], row["id"], row["id"]); e != nil {
			return e
		}
	}
	return nil
}

func restoreAncestorsTx(ctx context.Context, tx *sql.Tx, sid string, leaves map[string]bool) error {
	if len(leaves) == 0 {
		return nil
	}
	source, e := store.QueryRowTx(ctx, tx, "SELECT display_name,indexed_version FROM gallery_sources WHERE id=?", sid)
	if e != nil {
		return e
	}
	seen := map[string]bool{}
	var ensure func(string) error
	ensure = func(rel string) error {
		if seen[rel] {
			return nil
		}
		if rel != "" {
			if e := ensure(parentRelative(rel)); e != nil {
				return e
			}
		}
		seen[rel] = true
		return upsertDirectoryTx(ctx, tx, sid, rel, str(source, "display_name"), num(source, "indexed_version"), now())
	}
	for rel := range leaves {
		if e = ensure(rel); e != nil {
			return e
		}
	}
	return nil
}
