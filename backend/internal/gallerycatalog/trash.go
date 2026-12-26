package gallerycatalog

import (
	"context"
	"errors"
	"maps"
	"math"
	"path"

	"golang.org/x/sys/unix"
)

func diskUsage(root *SafeRoot, relative string) (int64, error) {
	st, e := root.Stat(relative)
	if e != nil {
		return 0, e
	}
	if st.Mode&unix.S_IFMT == unix.S_IFREG {
		return st.Size, nil
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return 0, failure("unsafe_source_path", 409)
	}
	entries, e := root.ReadDir(relative)
	if e != nil {
		return 0, e
	}
	var total int64
	for _, entry := range entries {
		n, e := diskUsage(root, path.Join(relative, entry.Name()))
		if e != nil {
			return 0, e
		}
		total += n
	}
	return total, nil
}
func (s *Service) ListTrash(ctx context.Context, cursor string, limit int) (Row, error) {
	limit, e := pageLimit(limit)
	if e != nil {
		return nil, e
	}
	where := "kind='trash' AND status='committed'"
	args := []any{}
	if cursor != "" {
		row, e := s.db.QueryRow(ctx, "SELECT id,created_at FROM gallery_file_operations WHERE id=?", cursor)
		if e != nil {
			return nil, e
		}
		if row == nil {
			return nil, failure("invalid_cursor", 422)
		}
		where += " AND (created_at,id)<(?,?)"
		args = append(args, row["created_at"], row["id"])
	}
	args = append(args, limit+1)
	rows, e := s.db.QueryRows(ctx, "SELECT * FROM gallery_file_operations WHERE "+where+" ORDER BY created_at DESC,id DESC LIMIT ?", args...)
	if e != nil {
		return nil, e
	}
	var next any
	if len(rows) > limit {
		next = rows[limit-1]["id"]
		rows = rows[:limit]
	}
	type sourceMeta struct {
		name string
		path string
	}
	sources := map[string]sourceMeta{}
	sourceFor := func(sourceID string) sourceMeta {
		if meta, ok := sources[sourceID]; ok {
			return meta
		}
		meta := sourceMeta{name: sourceID}
		if src, err := s.db.QueryRow(ctx, "SELECT display_name,root_path FROM gallery_sources WHERE id=?", sourceID); err == nil && src != nil {
			if name := str(src, "display_name"); name != "" {
				meta.name = name
			}
			meta.path = str(src, "root_path")
		} else if snap, err := s.db.QueryRow(ctx, "SELECT source_name_snapshot,root_path_snapshot FROM trash_batches WHERE source_id=? ORDER BY created_at DESC LIMIT 1", sourceID); err == nil && snap != nil {
			if name := str(snap, "source_name_snapshot"); name != "" {
				meta.name = name
			}
			meta.path = str(snap, "root_path_snapshot")
		}
		sources[sourceID] = meta
		return meta
	}

	const maxSampleNames = 5
	out := []Row{}
	for _, op := range rows {
		_, items, e := s.operation(ctx, str(op, "id"))
		if e != nil {
			return nil, e
		}
		var bytes int64
		errors, txt := 0, 0
		sampleNames := []string{}
		sourceNames := []string{}
		sourcePaths := []string{}
		seenSources := map[string]bool{}
		for _, it := range items {
			if len(sampleNames) < maxSampleNames && it.Origin != "" {
				label := it.Origin
				if it.ItemType == "directory" {
					label += "/"
				}
				sampleNames = append(sampleNames, label)
			}
			if it.SourceID != "" && !seenSources[it.SourceID] {
				seenSources[it.SourceID] = true
				meta := sourceFor(it.SourceID)
				sourceNames = append(sourceNames, meta.name)
				if meta.path != "" {
					sourcePaths = append(sourcePaths, meta.path)
				}
			}
			if it.HasTxt {
				txt++
			}
			root, e := s.OpenSource(ctx, it.SourceID)
			if e != nil {
				errors++
				continue
			}
			itemError := false
			for _, rel := range itemPaths(it, false) {
				n, e := diskUsage(root, rel)
				if e != nil {
					itemError = true
				} else {
					bytes += n
				}
			}
			root.Close()
			if itemError {
				errors++
			}
		}
		at, _ := op["created_at"].(float64)
		if at == 0 {
			at = float64(num(op, "created_at"))
		}
		out = append(out, Row{
			"operation_id":     op["id"],
			"created_at":       int64(math.Round(at)),
			"item_count":       len(items),
			"has_txt_count":    txt,
			"item_error_count": errors,
			"disk_usage_bytes": bytes,
			"sample_names":     sampleNames,
			"source_names":     sourceNames,
			"source_paths":     sourcePaths,
		})
	}
	return Row{"operations": out, "next_cursor": next}, nil
}
func (s *Service) PurgeAllTrash(ctx context.Context, operationIDs []string) (Row, error) {
	if len(operationIDs) == 0 {
		return nil, failure("invalid_request", 422)
	}
	approved := make(map[string]bool, len(operationIDs))
	for _, opID := range operationIDs {
		if _, duplicate := approved[opID]; duplicate || opID == "" {
			return nil, failure("invalid_request", 422)
		}
		approved[opID] = false
	}

	// Collect the complete lock set from the journal, including every source
	// of a mixed operation. Keep the existing oldest-first failure order.
	rows, e := s.db.QueryRows(ctx, `
		SELECT o.id, i.source_id FROM gallery_file_operations o
		JOIN gallery_file_operation_items i ON i.operation_id = o.id
		WHERE o.kind = 'trash' AND o.status = 'committed'
		GROUP BY o.id, i.source_id ORDER BY o.created_at, o.id`)
	if e != nil {
		return nil, e
	}
	ops := make([]string, 0, len(operationIDs))
	sources := map[string]bool{}
	for _, row := range rows {
		opID := str(row, "id")
		seen, ok := approved[opID]
		if !ok {
			return nil, failure("trash_changed", 409)
		}
		if !seen {
			ops = append(ops, opID)
			approved[opID] = true
		}
		sources[str(row, "source_id")] = true
	}
	if len(ops) != len(operationIDs) {
		return nil, failure("trash_changed", 409)
	}
	sourceIDs := make([]string, 0, len(sources))
	for sid := range sources {
		sourceIDs = append(sourceIDs, sid)
	}
	var result Row
	e = s.WithSources(ctx, sourceIDs, func(ctx context.Context) error {
		// An operation may have settled or arrived while we waited for locks.
		current, err := s.db.QueryRows(ctx, "SELECT id FROM gallery_file_operations WHERE kind='trash' AND status='committed' ORDER BY created_at,id")
		if err != nil {
			return err
		}
		if len(current) != len(ops) {
			return failure("trash_changed", 409)
		}
		for i, row := range current {
			if str(row, "id") != ops[i] {
				return failure("trash_changed", 409)
			}
		}
		result, err = s.purgeTrashGroups(ctx, ops)
		return err
	})
	return result, e
}

func (s *Service) purgeTrashGroups(ctx context.Context, ops []string) (Row, error) {
	operations, count := 0, 0
	for _, opID := range ops {
		result, e := s.Purge(ctx, opID)
		if e != nil {
			// Earlier operations are already committed; preserve the failure of this
			// operation and report the portion that was never attempted.
			partial := &Error{Code: "gallery_operation_failed", Status: 500, Cause: e, Details: Row{}}
			var cause *Error
			if errors.As(e, &cause) {
				partial.Code, partial.Status = cause.Code, cause.Status
				maps.Copy(partial.Details, cause.Details)
			}
			partial.Details["purged_operations"] = operations
			partial.Details["purged_items"] = count
			partial.Details["failed_operation_id"] = opID
			partial.Details["unattempted_operations"] = len(ops) - operations - 1
			return nil, partial
		}
		operations++
		count += result.ItemCount
	}
	return Row{"purged_operations": operations, "purged_items": count}, nil
}
