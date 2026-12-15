package gallerycatalog

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func exportDirectory(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	must(t, err)
	t.Cleanup(func() { must(t, f.Close()) })
	return f
}

func TestRegisterDatasetExportReusesSourceAndPreservesTrash(t *testing.T) {
	s, ctx := testService(t), context.Background()
	path := filepath.Join(t.TempDir(), "exported copy")
	picture(t, path, "image.png")
	committed := exportDirectory(t, path)
	sourceID, directoryID, err := s.RegisterDatasetExport(ctx, path, committed)
	must(t, err)
	sources, err := s.ListSources(ctx)
	must(t, err)
	if len(sources) != 1 || str(sources[0], "display_name") != filepath.Base(path) || num(sources[0], "asset_count") != 1 {
		t.Fatal(sources)
	}
	if sourceID != str(sources[0], "source_id") || directoryID != str(sources[0], "root_directory_id") {
		t.Fatal(sourceID, directoryID, sources)
	}
	assetID := str(imageAt(t, s, sourceID, "image.png"), "asset_id")
	_, err = s.Trash(ctx, Selection{AssetIDs: []string{assetID}})
	must(t, err)
	if _, err := os.Stat(filepath.Join(path, "image.png")); !os.IsNotExist(err) {
		t.Fatalf("image was not moved to trash: %v", err)
	}
	// Even if a file with the same relative path reappears, it stays hidden.
	picture(t, path, "image.png")
	picture(t, path, "new.png")
	reusedSource, reusedDirectory, err := s.RegisterDatasetExport(ctx, path, committed)
	must(t, err)
	if reusedSource != sourceID || reusedDirectory != directoryID {
		t.Fatal(reusedSource, reusedDirectory)
	}
	sources, err = s.ListSources(ctx)
	must(t, err)
	if len(sources) != 1 || str(sources[0], "source_id") != sourceID {
		t.Fatal(sources)
	}
	images := allImages(t, s, sourceID)
	if len(images) != 1 || str(images[0], "relative_path") != "new.png" {
		t.Fatal(images)
	}
}

func TestRegisterDatasetExportRescansContainingSourceAfterRunningScan(t *testing.T) {
	s := testService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	parent := t.TempDir()
	picture(t, parent, "before.png")
	source, err := s.ImportSource(ctx, parent, "original name")
	must(t, err)
	sourceID := str(source, "source_id")
	first, release := make(chan struct{}), make(chan struct{})
	s.AddScanListener(func(string) {
		select {
		case <-first:
			return
		default:
			close(first)
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
	})
	original, err := s.StartScan(ctx, sourceID)
	must(t, err)
	select {
	case <-first:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	path := filepath.Join(parent, "exported")
	picture(t, path, "image.png")
	committed := exportDirectory(t, path)
	result := make(chan error, 1)
	go func() {
		sid, did, err := s.RegisterDatasetExport(ctx, path, committed)
		if err == nil && (sid != sourceID || did != DirectoryID(sourceID, "exported")) {
			t.Errorf("wrong location: %q %q", sid, did)
		}
		result <- err
	}()
	close(release)
	select {
	case err := <-result:
		must(t, err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	sources, err := s.ListSources(ctx)
	must(t, err)
	if len(sources) != 1 || str(sources[0], "source_id") != sourceID || str(sources[0], "display_name") != "original name" || num(sources[0], "asset_count") != 2 {
		t.Fatal(sources)
	}
	scan, err := s.GetScan(ctx, sourceID)
	must(t, err)
	if scan["operation_id"] == original["operation_id"] || str(scan, "state") != "succeeded" {
		t.Fatal(scan)
	}
	imageAt(t, s, sourceID, "exported/image.png")
}

func TestRegisterDatasetExportRejectsOverlappingOrReplacedRoot(t *testing.T) {
	s, ctx := testService(t), context.Background()
	path := filepath.Join(t.TempDir(), "exported")
	child := filepath.Join(path, "already imported")
	picture(t, child, "image.png")
	original, err := s.ImportSource(ctx, child, "")
	must(t, err)
	committed := exportDirectory(t, path)
	_, _, err = s.RegisterDatasetExport(ctx, path, committed)
	wantError(t, err, "source_conflict")
	must(t, os.Rename(path, path+"-moved"))
	picture(t, path, "wrong-image.png")
	_, _, err = s.RegisterDatasetExport(ctx, path, committed)
	wantError(t, err, "unsafe_source_path")
	must(t, os.Symlink(path+"-moved", path+"-link"))
	_, _, err = s.RegisterDatasetExport(ctx, path+"-link", committed)
	wantError(t, err, "unsafe_source_path")
	sources, err := s.ListSources(ctx)
	must(t, err)
	if len(sources) != 1 || sources[0]["source_id"] != original["source_id"] {
		t.Fatal(sources)
	}
}

func TestRegisterDatasetExportReportsScanFailure(t *testing.T) {
	s, ctx := testService(t), context.Background()
	path := filepath.Join(t.TempDir(), "exported")
	picture(t, path, "image.png")
	must(t, s.exec(ctx, `CREATE TRIGGER fail_export_scan BEFORE INSERT ON gallery_assets BEGIN SELECT RAISE(FAIL, 'test scan failure'); END`))
	sourceID, directoryID, err := s.RegisterDatasetExport(ctx, path, exportDirectory(t, path))
	wantError(t, err, "gallery_scan_failed")
	if sourceID != "" || directoryID != "" {
		t.Fatal(sourceID, directoryID)
	}
	sources, err := s.ListSources(ctx)
	must(t, err)
	if len(sources) != 1 || num(sources[0], "asset_count") != 0 {
		t.Fatal(sources)
	}
	scan, err := s.GetScan(ctx, str(sources[0], "source_id"))
	must(t, err)
	if str(scan, "state") != "failed" {
		t.Fatal(scan)
	}
}

func TestDirectoryExportAllowlistIncludesCaptionSidecars(t *testing.T) {
	s, ctx := testService(t), context.Background()
	sourceRoot := t.TempDir()
	targetRoot := t.TempDir()

	picture(t, sourceRoot, "album/a.png")
	put(t, sourceRoot, "album/a.txt", []byte("1girl, solo"))
	put(t, sourceRoot, "album/a.caption", []byte("A girl standing by the window."))
	put(t, sourceRoot, "album/b.CAPTION", []byte("Uppercase caption sidecar."))
	put(t, sourceRoot, "album/ignored.bin", []byte("binary-data"))
	put(t, sourceRoot, "album/ignored.json", []byte(`{"skip":true}`))

	sourceID := importScan(t, s, sourceRoot)
	albumDirID := DirectoryID(sourceID, "album")

	started, err := s.StartDirectoryExport(ctx, []string{albumDirID}, targetRoot, "export-caption-allowlist")
	must(t, err)
	result, err := s.WaitDirectoryExport(ctx, str(started, "operation_id"))
	must(t, err)
	if str(result, "state") != "completed" || num(result, "copied_file_count") != 4 {
		t.Fatalf("unexpected directory export result: %+v", result)
	}

	exportedAlbum := filepath.Join(targetRoot, "album")
	if !exists(t, exportedAlbum, "a.png") {
		t.Fatalf("expected exported a.png")
	}
	checkDiskText(t, exportedAlbum, "a.txt", "1girl, solo")
	checkDiskText(t, exportedAlbum, "a.caption", "A girl standing by the window.")
	checkDiskText(t, exportedAlbum, "b.CAPTION", "Uppercase caption sidecar.")
	if exists(t, exportedAlbum, "ignored.bin") || exists(t, exportedAlbum, "ignored.json") {
		t.Fatalf("non-allowlisted files should not be exported")
	}
}
