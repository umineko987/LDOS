package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLegacyGalleryExecutorSettingsAreIgnored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"gallery":{"repo_path":123,"python_executable":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path, func(string) string { return "" }); err != nil {
		t.Fatal(err)
	}
}
