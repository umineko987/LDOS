package datasetstages

import (
	"context"
	"fmt"
	"os"
	"slices"
	"syscall"
)

type candidateCache struct {
	key, etag, dataset string
	body               []byte
	models, scored     []string
	floor              float64
}

// The inference generation and SQLite/WAL stat tuples invalidate read-only score
// queries. This is the same cache boundary as Python; no model state is invented.
func (s *Service) candidateKey(id string, entries []Row, inputs []TagInput, floor float64) string {
	if s.deps.Tagger.CacheGeneration == nil {
		return ""
	}
	models := []any{}
	for _, e := range entries {
		models = append(models, []any{e["key"], e["revision"], e["adapter"], e["installed"]})
	}
	signatures := []string{}
	for _, suffix := range []string{"", "-wal"} {
		signature := "missing"
		if path := s.deps.Settings.Tagger.CachePath; path != "" {
			if info, e := os.Stat(path + suffix); e == nil {
				signature = fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
				if st, ok := info.Sys().(*syscall.Stat_t); ok {
					signature = fmt.Sprintf("%d:%d:", st.Dev, st.Ino) + signature
				}
			}
		}
		signatures = append(signatures, signature)
	}
	return encode([]any{id, models, inputs, floor, s.deps.Tagger.CacheGeneration(), signatures})
}
func (s *Service) cachedCandidate(key string) (string, []byte, bool) {
	if key == "" {
		return "", nil, false
	}
	for i, c := range s.candidates {
		if c.key == key {
			s.candidates = append(append(s.candidates[:i], s.candidates[i+1:]...), c)
			return c.etag, append([]byte(nil), c.body...), true
		}
	}
	return "", nil, false
}
func (s *Service) cacheCandidate(entry candidateCache) {
	if entry.key == "" {
		return
	}
	// Everything in the snapshot stays immutable, including during eviction.
	entry.models = slices.Clone(entry.models)
	entry.body = slices.Clone(entry.body)
	s.candidates = append(s.candidates, entry)
	if len(s.candidates) > 4 {
		s.candidates = s.candidates[len(s.candidates)-4:]
	}
}

// CachedCoverage reads the same validated snapshots as the tagging preview.
// A busy worker or no matching snapshot means unknown, never zero coverage.
func (s *Service) CachedCoverage(ctx context.Context, id string) (map[string]bool, error) {
	if !s.candidateMu.TryLock() {
		return nil, nil
	}
	var snapshots []candidateCache
	for _, c := range s.candidates {
		if c.dataset == id {
			snapshots = append(snapshots, c)
		}
	}
	s.candidateMu.Unlock()
	if len(snapshots) == 0 {
		return nil, nil
	}
	inputs, err := s.Inputs(ctx, id, "export", nil)
	if err != nil {
		return nil, err
	}
	var covered map[string]bool
	for _, snapshot := range snapshots {
		entries, err := s.catalog(ctx, snapshot.models)
		if err != nil || s.candidateKey(id, entries, inputs, snapshot.floor) != snapshot.key {
			continue
		}
		if covered == nil {
			covered = map[string]bool{}
		}
		for _, asset := range snapshot.scored {
			covered[asset] = true
		}
	}
	return covered, ctx.Err()
}
