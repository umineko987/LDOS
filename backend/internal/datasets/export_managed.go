package datasets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Managed exports use the desktop's configured default root. No tool parameter
// or model-provided text can select a filesystem path. Bind the entire manifest
// and the directory identity, including directories missing at preview time.
func (s *Service) ManagedExport(ctx context.Context, id, root, layout string, captions bool, approved string) (Record, error) {
	options := Record{"target_path": root, "layout": layout, "include_captions": captions, "image_source": "effective"}
	p, e := s.planExportAt(ctx, id, options, true)
	if e != nil {
		return nil, e
	}
	h := sha256.New()
	if e = json.NewEncoder(h).Encode([]any{p.target, p.key, p.identity, p.createTarget, p.targetExists, p.datasetID, p.digest, p.entityTag, p.options, p.items, p.blockers, p.collisions}); e != nil {
		return nil, e
	}
	token := hex.EncodeToString(h.Sum(nil))
	if approved == "" {
		preview := p.public()
		preview["create_target"] = p.createTarget
		preview["plan_digest"] = token
		return preview, nil
	}
	if approved != token {
		return nil, failure(409, "approval_expired", "导出清单或目标目录已变化，请再次核对")
	}
	return s.startPlannedExport(ctx, id, p)
}
func (p *exportPlan) createManagedTarget() error {
	parent, e := openDirectory(filepath.Dir(p.target))
	if e != nil {
		return targetError(e)
	}
	defer parent.Close()
	current, e := identity(parent)
	if e != nil || current != p.identity {
		return failure(409, "target_root_changed", "导出目录的上级目录已变化")
	}
	name := filepath.Base(p.target)
	if !safeLeaf(name) {
		return failure(409, "target_path_unsafe", "导出目录名称无效")
	}
	if e = unix.Mkdirat(int(parent.Fd()), name, 0700); e != nil {
		return targetError(e)
	}
	owned, e := identityAt(parent, name)
	if e != nil {
		return e
	}
	if e = verifyDirectory(p.target, owned); e != nil {
		return e
	}
	p.identity = owned
	p.createTarget = false
	return nil
}
