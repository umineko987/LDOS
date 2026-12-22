package store

import (
	"path/filepath"
	"testing"
)

func TestImageVersionUpgradePreservesPrivateCaptionsAndExports(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v26.sqlite")
	s, err := Open(path)
	check(t, err)
	check(t, s.Close())
	db := rawDatabase(t, path)
	_, err = db.Exec(`UPDATE meta SET value='26' WHERE key='schema_version';
 DROP TABLE dataset_image_heads; DROP TABLE dataset_image_history; DROP TABLE dataset_image_versions;
 DROP TABLE ai_attempts; DROP TABLE agent_approvals; DROP TABLE agent_runs; DROP TABLE agent_sessions;
 DROP TABLE ai_roles; DROP TABLE ai_capabilities; DROP TABLE ai_providers;
 ALTER TABLE dataset_export_items DROP COLUMN image_version_id;
 INSERT INTO datasets(id,name,kind,created_at,updated_at) VALUES ('d','keep','custom',1,1);
 INSERT INTO dataset_captions(dataset_id,asset_id,track,caption_text,row_version,updated_at) VALUES ('d','a','prose','private',7,1);
 INSERT INTO dataset_export_jobs(id,dataset_id,status,target_path,created_at,updated_at) VALUES ('j','d','interrupted','test',1,1);
 INSERT INTO dataset_export_items(job_id,asset_id,source_id,output_relative_path,source_relative_path) VALUES('j','a','s','a.jpg','a.jpg');`)
	check(t, err)
	check(t, db.Close())
	for range 2 {
		s, err = Open(path)
		check(t, err)
		var v, c string
		check(t, s.reader.QueryRow(`SELECT image_version_id,caption_text FROM dataset_export_items JOIN dataset_captions USING(asset_id) WHERE job_id='j'`).Scan(&v, &c))
		if v != "" || c != "private" {
			t.Fatalf("changed v26 data %q %q", v, c)
		}
		check(t, s.Close())
	}
}
