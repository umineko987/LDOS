package gallerycatalog

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func trashRequest(t *testing.T, mux *http.ServeMux, method, path, body string, status int, code string) Row {
	t.Helper()
	req := httptest.NewRequest(method, "/api/v1/gallery/"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, status, w.Body)
	}
	var response Row
	must(t, json.Unmarshal(w.Body.Bytes(), &response))
	if code == "" {
		return response
	}
	failure, _ := response["error"].(Row)
	if str(failure, "code") != code {
		t.Fatalf("want %s, got %s", code, w.Body)
	}
	details, _ := failure["details"].(Row)
	return details
}

func requireInTrash(t *testing.T, root, opID string, names ...string) {
	t.Helper()
	for _, name := range names {
		if exists(t, root, name) || !exists(t, root, filepath.Join(".ldos/trash", opID, "files", name)) {
			t.Fatalf("%s/%s no longer in trash operation %s", root, name, opID)
		}
	}
}

func TestUnregisterRejectsMixedTrashBeforeAnyOperation(t *testing.T) {
	for _, action := range []string{"purge", "restore"} {
		t.Run(action, func(t *testing.T) {
			s := testService(t)
			mux := http.NewServeMux()
			s.Register(mux)
			ctx := context.Background()
			a, b := t.TempDir(), t.TempDir()
			picture(t, a, "earlier.png")
			for _, root := range []string{a, b} {
				picture(t, root, "shared.png")
				put(t, root, "shared.txt", []byte(root))
			}
			sidA, sidB := importScan(t, s, a), importScan(t, s, b)
			_, err := s.UpdateSource(ctx, sidB, filepath.Base(a)) // Same label, different sources.
			must(t, err)
			first, err := s.Trash(ctx, Selection{AssetIDs: []string{assetIDAt(t, s, sidA, "earlier.png")}})
			must(t, err)
			mixed, err := s.Trash(ctx, Selection{AssetIDs: []string{assetIDAt(t, s, sidA, "shared.png"), assetIDAt(t, s, sidB, "shared.png")}})
			must(t, err)

			path := "sources/" + sidA
			preview := trashRequest(t, mux, "DELETE", path, "", 409, "source_has_trashed_items")
			token := str(preview, "trash_snapshot")
			if token == "" || preview["mixed_sources"] != true || num(preview, "trash_batch_count") != 2 || num(preview, "trash_item_count") != 2 {
				t.Fatal(preview)
			}
			blocked := trashRequest(t, mux, "DELETE", path+"?trash_action="+action+"&trash_snapshot="+url.QueryEscape(token), "", 409, "source_has_trashed_items")
			if str(blocked, "trash_snapshot") != token || blocked["mixed_sources"] != true {
				t.Fatal(blocked)
			}
			requireInTrash(t, a, first.OperationID, "earlier.png")
			for _, root := range []string{a, b} {
				requireInTrash(t, root, mixed.OperationID, "shared.png", "shared.txt")
			}
			for _, sid := range []string{sidA, sidB} {
				if str(imageAt(t, s, sid, "shared.png"), "lifecycle_state") != "trashed" {
					t.Fatal("unregister changed the mixed operation's catalog entries")
				}
			}

			page, err := s.ListTrash(ctx, "", 10)
			must(t, err)
			group := page["operations"].([]Row)[0]
			if str(group, "operation_id") != mixed.OperationID || len(group["source_names"].([]string)) != 2 || !slices.Equal(group["source_paths"].([]string), []string{a, b}) {
				t.Fatalf("incomplete scope for explicit trash action: %v", group)
			}
			if action == "restore" {
				trashRequest(t, mux, "POST", "trash/"+mixed.OperationID+"/restore", "", 200, "")
			} else {
				trashRequest(t, mux, "DELETE", "trash/"+mixed.OperationID, "", 200, "")
			}
			for _, root := range []string{a, b} {
				for _, name := range []string{"shared.png", "shared.txt"} {
					if exists(t, root, name) != (action == "restore") || exists(t, root, filepath.Join(".ldos/trash", mixed.OperationID, "files", name)) {
						t.Fatalf("explicit %s missed %s/%s", action, root, name)
					}
				}
			}
			requireInTrash(t, a, first.OperationID, "earlier.png")
		})
	}
}

func TestUnregisterRequiresCurrentTrashSnapshot(t *testing.T) {
	s := testService(t)
	mux := http.NewServeMux()
	s.Register(mux)
	ctx := context.Background()
	root := t.TempDir()
	picture(t, root, "one.png")
	picture(t, root, "two.png")
	sid := importScan(t, s, root)
	path := "sources/" + sid
	first, err := s.Trash(ctx, Selection{AssetIDs: []string{assetIDAt(t, s, sid, "one.png")}})
	must(t, err)
	preview := trashRequest(t, mux, "DELETE", path, "", 409, "source_has_trashed_items")
	token := str(preview, "trash_snapshot")
	if token == "" || preview["mixed_sources"] != false {
		t.Fatal(preview)
	}
	trashRequest(t, mux, "DELETE", path+"?trash_action=purge", "", 422, "invalid_request")
	later, err := s.Trash(ctx, Selection{AssetIDs: []string{assetIDAt(t, s, sid, "two.png")}})
	must(t, err)
	for _, action := range []string{"purge", "restore"} {
		stale := trashRequest(t, mux, "DELETE", path+"?trash_action="+action+"&trash_snapshot="+url.QueryEscape(token), "", 409, "source_has_trashed_items")
		if str(stale, "trash_snapshot") == token || num(stale, "trash_batch_count") != 2 {
			t.Fatal(stale)
		}
		requireInTrash(t, root, first.OperationID, "one.png")
		requireInTrash(t, root, later.OperationID, "two.png")
	}
	// Equal counts do not mean the same operation was confirmed.
	_, err = s.Restore(ctx, first.OperationID)
	must(t, err)
	confirm := path + "?trash_action=purge&trash_snapshot="
	updated := trashRequest(t, mux, "DELETE", confirm+url.QueryEscape(token), "", 409, "source_has_trashed_items")
	requireInTrash(t, root, later.OperationID, "two.png")
	_, err = s.Restore(ctx, later.OperationID)
	must(t, err)
	trashRequest(t, mux, "DELETE", confirm+url.QueryEscape(str(updated, "trash_snapshot")), "", 409, "trash_changed")
	_, err = s.Source(ctx, sid)
	must(t, err)
}

func TestPurgeAllTrashBindsEveryPageBeforeDeleting(t *testing.T) {
	s := testService(t)
	mux := http.NewServeMux()
	s.Register(mux)
	ctx := context.Background()
	a, b := t.TempDir(), t.TempDir()
	picture(t, a, "first.png")
	picture(t, a, "shared.png")
	picture(t, b, "shared.png")
	picture(t, b, "later.png")
	sidA, sidB := importScan(t, s, a), importScan(t, s, b)
	first, err := s.Trash(ctx, Selection{AssetIDs: []string{assetIDAt(t, s, sidA, "first.png")}})
	must(t, err)
	mixed, err := s.Trash(ctx, Selection{AssetIDs: []string{assetIDAt(t, s, sidA, "shared.png"), assetIDAt(t, s, sidB, "shared.png")}})
	must(t, err)
	body := func(ids ...string) string { return jsonText(Row{"operation_ids": ids}) }
	for _, invalid := range []string{"", `{}`, `{"operation_ids":[]}`, body(first.OperationID, mixed.OperationID, mixed.OperationID)} {
		trashRequest(t, mux, "DELETE", "trash", invalid, 422, "invalid_request")
	}
	var approved []string
	for cursor := ""; ; {
		page := trashRequest(t, mux, "GET", "trash?view=desktop&limit=1&cursor="+url.QueryEscape(cursor), "", 200, "")
		group := page["operations"].([]any)[0].(Row)
		approved = append(approved, str(group, "operation_id"))
		cursor = str(page, "next_cursor")
		if cursor == "" {
			break
		}
	}
	trashRequest(t, mux, "DELETE", "trash", body(approved[0]), 409, "trash_changed")
	later, err := s.Trash(ctx, Selection{AssetIDs: []string{assetIDAt(t, s, sidB, "later.png")}})
	must(t, err)
	trashRequest(t, mux, "DELETE", "trash", body(approved...), 409, "trash_changed")
	requireInTrash(t, a, first.OperationID, "first.png")
	requireInTrash(t, b, later.OperationID, "later.png")
	for _, root := range []string{a, b} {
		requireInTrash(t, root, mixed.OperationID, "shared.png")
	}
	_, err = s.Restore(ctx, first.OperationID)
	must(t, err)
	trashRequest(t, mux, "DELETE", "trash", body(approved...), 409, "trash_changed")
	result := trashRequest(t, mux, "DELETE", "trash", body(later.OperationID, mixed.OperationID), 200, "")
	if num(result, "purged_operations") != 2 || num(result, "purged_items") != 3 || !exists(t, a, "first.png") {
		t.Fatal(result)
	}
	for _, root := range []string{a, b} {
		if exists(t, root, filepath.Join(".ldos/trash", mixed.OperationID, "files/shared.png")) {
			t.Fatal("approved mixed operation was not fully purged")
		}
	}
}
