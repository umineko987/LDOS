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
 DROP TABLE dataset_image_requests;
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

func TestWorkbenchReopenKeepsPrivateVersionsAndPreferencesWithoutResumingLegacyRuns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v27.sqlite")
	s, err := Open(path)
	check(t, err)
	var n int
	check(t, s.reader.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name IN ('agent_runs','agent_sessions','agent_approvals','ai_attempts')`).Scan(&n))
	if n != 0 {
		t.Fatal("new installations must not create the old conversation tables")
	}
	check(t, s.Close())
	db := rawDatabase(t, path)
	_, err = db.Exec(`DROP TABLE dataset_image_requests;
	CREATE TABLE agent_runs(id TEXT PRIMARY KEY, status TEXT NOT NULL);
	INSERT INTO agent_runs VALUES('old-run','running');
	INSERT INTO agent_preferences VALUES('keep','Concise English',1);
	INSERT INTO datasets(id,name,kind,created_at,updated_at) VALUES('d','keep','custom',1,1);
	INSERT INTO dataset_image_versions VALUES('v','d','a','old-run','old-attempt','',1,'orig',0,'private',4,1,1,'adopted','{}',1);
	INSERT INTO dataset_image_heads VALUES('d','a','v',1,1);`)
	check(t, err)
	check(t, db.Close())
	for range 2 {
		s, err = Open(path)
		check(t, err)
		var sha, pref, legacy string
		check(t, s.reader.QueryRow(`SELECT v.sha256 FROM dataset_image_heads h JOIN dataset_image_versions v ON h.version_id=v.id WHERE h.dataset_id='d' AND h.asset_id='a'`).Scan(&sha))
		check(t, s.reader.QueryRow(`SELECT instruction FROM agent_preferences WHERE id='keep'`).Scan(&pref))
		check(t, s.reader.QueryRow(`SELECT status FROM agent_runs WHERE id='old-run'`).Scan(&legacy))
		check(t, s.reader.QueryRow(`SELECT count(*) FROM dataset_image_requests`).Scan(&n))
		if sha != "private" || pref != "Concise English" || legacy != "running" || n != 0 {
			t.Fatal(sha, pref, legacy, n)
		}
		check(t, s.Close())
	}
}
