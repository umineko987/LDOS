package datasets

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"ldos/backend/internal/gallerycatalog"
	"ldos/backend/internal/store"
)

// NativeImageAssets finds source pages already present in the selected dataset,
// independent of which crawl produced them or whether all tasks succeeded.
// Narrow the catalog lookup before opening files: the native downloader stores
// each image under <site>/work-<escaped work id>/page-<ordinal>/.
// The image stem is not part of page identity; gallery rename keeps this directory.
func NativeImageAssets(ctx context.Context, db *store.Store, datasetID, site string, workIDs []string) (map[gallerycatalog.NativeImageKey]string, error) {
	if len(workIDs) == 0 {
		return nil, nil
	}
	workDirs := make([]string, len(workIDs))
	for i, id := range workIDs {
		workDirs[i] = url.QueryEscape(id)
	}
	workJSON, _ := jsonText(workDirs)
	prefix := "/" + site + "/work-"
	rows, err := db.QueryRows(ctx, `WITH assets AS (
		SELECT a.id,a.source_id,a.relative_path,a.size_bytes,a.modified_ns,s.root_path,
			substr(s.root_path||'/'||a.relative_path,instr(s.root_path||'/'||a.relative_path,?)+length(?)) AS work_path
		FROM gallery_assets a JOIN gallery_sources s ON s.id=a.source_id
		WHERE s.availability='available' AND a.lifecycle_state='active' AND a.read_state='ok' AND a.dedup_visibility!='excluded'
			AND instr(s.root_path||'/'||a.relative_path,?)>0 AND `+memberPredicate()+`
	) SELECT id,source_id,relative_path,size_bytes,modified_ns,root_path FROM assets
	WHERE substr(work_path,1,instr(work_path,'/')-1) IN (SELECT value FROM json_each(?)) ORDER BY source_id,id`, prefix, prefix, prefix, datasetID, datasetID, datasetID, datasetID, workJSON)
	if err != nil {
		return nil, err
	}
	assets := map[gallerycatalog.NativeImageKey]string{}
	var sourceID string
	var root *gallerycatalog.SafeRoot
	closeRoot := func() {
		if root != nil {
			root.Close()
		}
	}
	defer closeRoot()
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if sid := str(row["source_id"]); sid != sourceID {
			closeRoot()
			root, _ = gallerycatalog.OpenSafeRoot(str(row["root_path"]))
			sourceID = sid
		}
		if root != nil {
			relative := str(row["relative_path"])
			p := root.ReadNativeProvenance(relative, num(row["size_bytes"]), num(row["modified_ns"]))
			if p == nil || p.Site != site || assets[p.NativeImageKey] != "" {
				continue
			}
			actual := filepath.Dir(filepath.Join(str(row["root_path"]), relative))
			expected := filepath.Join(site, "work-"+url.QueryEscape(p.WorkID), fmt.Sprintf("page-%06d", p.Page))
			if strings.HasSuffix(actual, "/"+expected) {
				assets[p.NativeImageKey] = str(row["id"])
			}
		}
	}
	return assets, nil
}

// LiveCollectionAssets validates legacy file-name provenance against the actual
// files. A stale gallery row alone must not block another download.
func LiveCollectionAssets(ctx context.Context, db *store.Store, ids []string) (map[string]bool, error) {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := db.QueryRows(ctx, `SELECT a.id,a.relative_path,a.size_bytes,a.modified_ns,s.root_path
		FROM gallery_assets a JOIN gallery_sources s ON s.id=a.source_id
		WHERE s.availability='available' AND a.lifecycle_state='active' AND a.read_state='ok' AND a.dedup_visibility!='excluded'
		AND a.id IN (`+strings.TrimRight(strings.Repeat("?,", len(ids)), ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	live := make(map[string]bool, len(rows))
	for _, row := range rows {
		root, err := gallerycatalog.OpenSafeRoot(str(row["root_path"]))
		if err == nil {
			live[str(row["id"])] = root.IndexedImageExists(str(row["relative_path"]), num(row["size_bytes"]), num(row["modified_ns"]))
			root.Close()
		}
	}
	return live, nil
}
