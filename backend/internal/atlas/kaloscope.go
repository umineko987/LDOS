package atlas

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
)

const kaloscopeSHA256 = "b50ab39b8986a2da9c4070226fb7f1009a34896ddf3c316156a84c64b0433219"
const kaloscopeSVD = "kaloscope:" + kaloscopeSHA256 + ":centered_svd1024_int8:v1"
const kaloscopeRAD = "kaloscope:" + kaloscopeSHA256 + ":centered_rad1536_int8:v1"

func kaloscopeReprID(sha string) string {
	if sha == kaloscopeSHA256 {
		return kaloscopeSVD
	}
	return "kaloscope:" + sha + ":centered_rad1536_int8:v1"
}

// Only the worker can check whether the known model exposes the projection node.
func validStyleRepr(expected, actual string) bool {
	return expected != "" && (actual == expected || expected == kaloscopeSVD && actual == kaloscopeRAD)
}

// Reuse a worker-confirmed fallback without changing the preferred ID sent on a cache miss.
func (run loadedRun) matchesInputs(in map[string]string, opts Record) bool {
	if opts["repr_id"] == kaloscopeSVD && object(run.meta["options"])["repr_id"] == kaloscopeRAD {
		opts = clone(opts)
		opts["repr_id"] = kaloscopeRAD
	}
	return text(run.meta["input_digest"]) == Digest(in, opts)
}

// Status polling should not repeatedly hash the 700 MiB weights.
type kaloscopeModel struct {
	mu   sync.Mutex
	info os.FileInfo
	repr string
}

func (s *Service) styleReprID() (string, error) {
	model := &s.kaloscope
	model.mu.Lock()
	defer model.mu.Unlock()
	path := filepath.Join(s.deps.Settings.Dedup.ModelDir, "kaloscope", "kaloscope_2-0.onnx")
	if err := safePath(path); err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("invalid Kaloscope model file")
	}
	if prev := model.info; prev != nil && os.SameFile(prev, info) && info.Size() == prev.Size() && info.ModTime().Equal(prev.ModTime()) {
		return model.repr, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	after, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(info, after) || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
		return "", errors.New("Kaloscope model changed while hashing")
	}
	model.info = info
	model.repr = kaloscopeReprID(hex.EncodeToString(h.Sum(nil)))
	return model.repr, nil
}
