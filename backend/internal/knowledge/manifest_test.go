package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOfficialReleaseInstallAndUpgrade(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	pkg, err := os.ReadFile("../../../desktop/package.json")
	var info struct{ Version string }
	if err != nil || json.Unmarshal(pkg, &info) != nil || info.Version != ldosVersion {
		t.Fatalf("manifest version gate must track desktop/package.json (%s)", info.Version)
	}
	server := httptest.NewServer(http.FileServer(http.Dir(root)))
	defer server.Close()
	t.Setenv("LDOS_KNOWLEDGE_PACK_MANIFEST_URL", server.URL+"/manifest.json")
	t.Setenv("LDOS_KNOWLEDGE_PACK_URL", "")
	publish := func(version string) {
		t.Helper()
		cmd := exec.Command("python3", "../../../scripts/build-knowledge-pack.py", "--manifest", "--seed-minimal", "--pack-version", version, "--output", filepath.Join(root, PackFileName))
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("publish: %v %s", err, output)
		}
	}
	publish("v1")
	svc, _, _, _ := newTestService(t, Options{})
	mux := http.NewServeMux()
	svc.Register(mux)
	rec := doJSON(t, mux, http.MethodPost, "/api/v1/knowledge/pack/check", nil)
	var status Status
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &status) != nil || status.Installed || status.OfficialPackVersion != "v1" {
		t.Fatal(rec.Body.String())
	}
	install := func(version string) {
		t.Helper()
		status, err := svc.InstallOrUpdate(ctx, InstallPackRequest{Mode: "official"})
		if err != nil || status.Installing || status.Meta == nil || status.Meta.PackVersion != version || status.OfficialPackVersion != version {
			t.Fatalf("install %s: %v %+v", version, err, status)
		}
	}
	install("v1")
	if _, err := svc.CreateCard(ctx, PersonalCard{Kind: "character", Name: "Grayscale", CanonicalTag: "grayscale", IsOC: true, Looks: []string{"red_eyes"}}); err != nil {
		t.Fatal(err)
	}
	if profile, err := svc.GetEntity(ctx, "character", "grayscale"); err != nil || profile.PersonalCard == nil || len(profile.Looks) != 1 || profile.Looks[0] != "red_eyes" {
		t.Fatalf("public alias masked OC preset: %+v %v", profile, err)
	}
	old := svc.acquirePack()
	defer old.release()
	publish("v2")
	install("v2")
	var version string
	if err := old.db.QueryRow("SELECT pack_version FROM pack_meta").Scan(&version); err != nil || version != "v1" {
		t.Fatalf("retired handle read %q: %v", version, err)
	}
	publish("v3")
	path := filepath.Join(root, "manifest.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for key, invalid := range map[string]any{"sha256": strings.Repeat("0", 64), "version": "v4", "min_ldos_version": "0.10.0", "schema_version": 2, "tag_count": 0, "compressed_bytes": 1, "uncompressed_bytes": 2, "url": "missing.gz"} {
		t.Run(key, func(t *testing.T) {
			var manifest map[string]any
			if err := json.Unmarshal(raw, &manifest); err != nil {
				t.Fatal(err)
			}
			manifest[key] = invalid
			data, _ := json.Marshal(manifest)
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			_, err := svc.InstallOrUpdate(ctx, InstallPackRequest{Mode: "official"})
			var e *Error
			if !errors.As(err, &e) || key == "sha256" && e.Code != "knowledge_pack_checksum_mismatch" {
				t.Fatalf("unexpected error: %v", err)
			}
			st := svc.Status(ctx)
			if st.LastError == "" || st.Meta == nil || st.Meta.PackVersion != "v2" {
				t.Fatalf("lost previous version or error: %+v", st)
			}
			if profile, err := svc.GetEntity(ctx, "character", "hatsune_miku"); err != nil || !profile.Found {
				t.Fatalf("active pack unusable: %v", err)
			}
			files, err := os.ReadDir(svc.packDir)
			if err != nil || len(files) != 1 || files[0].Name() != PackFileName {
				t.Fatalf("unexpected staging files %v: %v", files, err)
			}
			disk, err := openAndValidatePack(ctx, svc.packPath())
			if err != nil || disk.meta.PackVersion != "v2" {
				t.Fatalf("previous pack lost on disk: %v", err)
			}
			disk.retire()
		})
	}
}

func TestStartupCheckSilentCooldownAndManualRetry(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	t.Setenv("LDOS_KNOWLEDGE_PACK_URL", "")
	t.Setenv("LDOS_KNOWLEDGE_PACK_MANIFEST_URL", server.URL)
	now := time.Unix(1_800_000_000, 0)
	svc, _, _, _ := newTestService(t, Options{CheckOnStartup: true, Now: func() time.Time { return now }})
	svc.checks.Wait()
	ctx := context.Background()
	if err := svc.checkForUpdate(ctx, true); err != nil || attempts.Load() != 1 {
		t.Fatalf("cooldown failed: %v", err)
	}
	if st := svc.Status(ctx); st.LastError != "" || st.Installed {
		t.Fatalf("startup failure leaked into status: %+v", st)
	}
	if _, err := svc.CheckForUpdate(ctx); err == nil || attempts.Load() != 2 {
		t.Fatal("manual check should bypass cooldown and return error")
	}
	now = now.Add(checkInterval)
	if err := svc.checkForUpdate(ctx, true); err == nil || attempts.Load() != 3 {
		t.Fatal("cooldown did not expire")
	}
}
