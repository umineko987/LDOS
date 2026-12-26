package aiworkbench

import (
	"regexp"
	"time"
	"unicode/utf8"
)

var progressID = regexp.MustCompile(`^desktop-[a-zA-Z0-9-]{1,112}$`)

// Never put captions, partially parsed model output or dataset details into
// the shell's replay buffer. Count actual deltas on the same request only.
func (s *Service) progress(id string) func(string) {
	if s.Events == nil || !progressID.MatchString(id) {
		return nil
	}
	var last time.Time
	var count int
	return func(piece string) {
		count += utf8.RuneCountInString(piece)
		if count == 0 || time.Since(last) < 180*time.Millisecond {
			return
		}
		last = time.Now()
		_, _ = s.Events.Publish("text.progress", map[string]any{"request_id": id, "characters": count})
	}
}
