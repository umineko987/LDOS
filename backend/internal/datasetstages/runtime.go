package datasetstages

import "path/filepath"

func (s *Service) dedupEnabled() bool {
	if s.deps.DedupEnabled != nil {
		return s.deps.DedupEnabled()
	}
	return s.deps.Settings.Dedup.Enabled
}

func (s *Service) pythonExecutable() string {
	if s.deps.PythonExecutable != nil {
		if exe := s.deps.PythonExecutable(); exe != "" {
			return exe
		}
	}
	return s.deps.Settings.Dedup.PythonExecutable
}

func (s *Service) styleAuditScript() string {
	if s.deps.StyleAuditScript != "" {
		return s.deps.StyleAuditScript
	}
	if s.deps.Settings.Dedup.AtlasScript != "" {
		return filepath.Join(filepath.Dir(s.deps.Settings.Dedup.AtlasScript), "style_audit_worker.py")
	}
	if s.deps.Settings.Dedup.CoreScript != "" {
		return filepath.Join(filepath.Dir(s.deps.Settings.Dedup.CoreScript), "style_audit_worker.py")
	}
	if s.deps.Settings.WorkspaceDir != "" {
		return filepath.Join(s.deps.Settings.WorkspaceDir, "dedup", "style_audit_worker.py")
	}
	return ""
}
