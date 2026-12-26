package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
)

var ticketID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
var errEditor = errors.New("editor_unavailable")

func editorPaths() (string, string, error) {
	home, e := os.UserHomeDir()
	if e != nil {
		return "", "", errEditor
	}
	paths, e := linuxPaths(os.Getenv, home)
	if e != nil {
		return "", "", errEditor
	}
	return filepath.Join(paths.cache, "darkroom-copies"), filepath.Join(paths.config, "image-editor"), nil
}
func editorExecutable(file string) bool {
	if !filepath.IsAbs(file) || !utf8.ValidString(file) || strings.ContainsAny(file, "\x00\n\r") {
		return false
	}
	st, e := os.Stat(file)
	return e == nil && st.Mode().IsRegular() && st.Mode().Perm()&0111 != 0
}
func privateFile(file string, directory bool) bool {
	st, e := os.Lstat(file)
	if e != nil || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || st.Mode().Perm()&0077 != 0 {
		return false
	}
	if directory {
		return st.IsDir()
	}
	return st.Mode().IsRegular() && st.Sys().(*syscall.Stat_t).Nlink == 1
}
func savedEditor(path string) (string, error) {
	if _, e := os.Lstat(path); errors.Is(e, os.ErrNotExist) {
		return "", nil
	}
	if !privateFile(path, false) {
		return "", errEditor
	}
	b, e := os.ReadFile(path)
	if e != nil || !editorExecutable(string(b)) {
		return "", errEditor
	}
	return string(b), nil
}
func rememberEditor(path, file string) error {
	if !editorExecutable(file) {
		return errEditor
	}
	dir := filepath.Dir(path)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return errEditor
	}
	f, e := os.CreateTemp(dir, ".editor-*")
	if e != nil {
		return errEditor
	}
	defer os.Remove(f.Name())
	_, e = f.WriteString(file)
	if f.Close() != nil || e != nil || os.Rename(f.Name(), path) != nil {
		return errEditor
	}
	return nil
}

// ImageEditor never accepts an executable from the webview. The native
// chooser is the only way to change the application. Return a name only.
func (*Host) ImageEditor(ctx context.Context, action string) (string, error) {
	_, path, e := editorPaths()
	if e != nil {
		return "", errEditor
	}
	switch action {
	case "choose":
		paths, e := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: mygo.CallerWindow(ctx), Title: "选择图像编辑器 · Choose an image editor"})
		if e != nil || ctx.Err() != nil {
			return "", errEditor
		}
		if len(paths) > 0 && rememberEditor(path, paths[0]) != nil {
			return "", errEditor
		}
	case "default":
		if e := os.Remove(path); e != nil && !errors.Is(e, os.ErrNotExist) {
			return "", errEditor
		}
	case "current":
	default:
		return "", errEditor
	}
	file, e := savedEditor(path)
	if e != nil || file == "" {
		return "", e
	}
	return filepath.Base(file), nil
}
func editorFile(root, id string) (string, error) {
	if !ticketID.MatchString(id) || !privateFile(root, true) {
		return "", errEditor
	}
	dir := filepath.Join(root, id)
	path := filepath.Join(dir, "edit.png")
	if !privateFile(dir, true) || !privateFile(filepath.Join(dir, ".ldos-edit"), false) || !privateFile(path, false) {
		return "", errEditor
	}
	f, e := os.Open(path)
	if e != nil {
		return "", errEditor
	}
	defer f.Close()
	var signature [8]byte
	if _, e := io.ReadFull(f, signature[:]); e != nil || !bytes.Equal(signature[:], []byte("\x89PNG\r\n\x1a\n")) {
		return "", errEditor
	}
	return path, nil
}

// OpenImageCopy only opens a backend-created PNG. The page cannot supply a path or command-line options.
func (*Host) OpenImageCopy(id string) error {
	root, path, e := editorPaths()
	if e != nil {
		return errEditor
	}
	png, e := editorFile(root, id)
	if e != nil {
		return errEditor
	}
	app, e := savedEditor(path)
	if e != nil {
		return errEditor
	}
	if app == "" {
		app = "xdg-open"
	}
	cmd := exec.Command(app, png)
	if e := cmd.Start(); e != nil {
		return errEditor
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case e := <-done:
		if e != nil {
			return errEditor
		}
	case <-time.After(350 * time.Millisecond):
	}
	return nil
}
