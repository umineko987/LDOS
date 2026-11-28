package nativesites

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPixivTOMLCredentialPrecedence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[extractor.pixiv]\nusername='fixture'\nrefresh-token='cache'\n[extractor.pixiv.work]\nrefresh-token='test-token'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for kind, want := range map[string]string{"artist": "cache", "work": "test-token"} {
		c, err := pixivLoadConfig(Input{ConfigFile: path}, kind)
		if err != nil || c.username != "fixture" || c.refresh != want {
			t.Errorf("%s: credential precedence lost: %v", kind, err)
		}
	}
}
