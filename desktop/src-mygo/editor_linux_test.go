package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestImageEditorOnlyOpensPrivateTicket(t *testing.T) {
	h := &Host{}
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("XDG_CACHE_HOME", root)
	copies, prefs, e := editorPaths()
	if e != nil {
		t.Fatal(e)
	}
	id := "a01c2ee1-0604-48bb-9d20-dfdabf548f05"
	folder := filepath.Join(copies, id)
	if e = os.MkdirAll(folder, 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(folder, ".ldos-edit"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	edit := filepath.Join(folder, "edit.png")
	if e = os.WriteFile(edit, []byte("\x89PNG\r\n\x1a\n"), 0600); e != nil {
		t.Fatal(e)
	}
	editor := filepath.Join(root, "isolated editor")
	log := filepath.Join(root, "observed")
	t.Setenv("LDOS_EDIT_TEST_LOG", log)
	if e = os.WriteFile(editor, []byte("#!/bin/sh\n[ \"$#\" = 1 ] || exit 1\nprintf %s \"$1\" > \"$LDOS_EDIT_TEST_LOG\"\n"), 0700); e != nil {
		t.Fatal(e)
	}
	if e = rememberEditor(prefs, editor); e != nil {
		t.Fatal(e)
	}
	if name, e := h.ImageEditor(context.Background(), "current"); e != nil || name != "isolated editor" {
		t.Fatal(name, e)
	}
	if _, e := h.ImageEditor(context.Background(), editor); e == nil {
		t.Fatal("arbitrary executable accepted")
	}
	for _, bad := range []string{"..", id + "/edit.png", editor, "", id + " --help"} {
		if e = h.OpenImageCopy(bad); e == nil {
			t.Fatal(bad)
		}
	}
	if e = h.OpenImageCopy(id); e != nil {
		t.Fatal(e)
	}
	if b, e := os.ReadFile(log); e != nil || string(b) != edit {
		t.Fatal(string(b), e)
	}
	if e = os.Remove(edit); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(editor, edit); e != nil {
		t.Fatal(e)
	}
	if e = h.OpenImageCopy(id); e == nil {
		t.Fatal("symlink accepted")
	}
	if name, e := h.ImageEditor(t.Context(), "default"); e != nil || name != "" {
		t.Fatal(name, e)
	}
}
