package aigateway

import (
	"context"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// A database backup contains only opaque references. There is no plaintext
// fallback for an unavailable or locked Secret Service.
type secretService interface {
	write(context.Context, string, string) bool
	read(context.Context, string) string
	clear(context.Context, string) bool
}

type desktopKeyring struct{}

func secretTool(ctx context.Context, id, input string, args ...string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	args = append(args, "application", "dev.ldos.desktop", "reference", id)
	cmd := exec.CommandContext(ctx, "/usr/bin/secret-tool", args...)
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.Output()
	return strings.TrimSuffix(string(out), "\n"), err == nil
}
func (desktopKeyring) write(ctx context.Context, id, value string) bool {
	_, ok := secretTool(ctx, id, value, "store", "--label=LDOS · OpenAI")
	return ok
}
func (desktopKeyring) read(ctx context.Context, id string) string {
	out, ok := secretTool(ctx, id, "", "lookup")
	if !ok {
		return ""
	}
	return out
}
func (desktopKeyring) clear(ctx context.Context, id string) bool {
	_, ok := secretTool(ctx, id, "", "clear")
	return ok
}

type vault struct {
	service secretService
	memory  sync.Map
}

func (v *vault) write(ctx context.Context, value string) string {
	id := uuid.NewString()
	if v.service.write(ctx, id, value) {
		return "secret:" + id
	}
	v.memory.Store(id, value)
	return "memory:" + id
}
func (v *vault) read(ctx context.Context, ref string) string {
	kind, id, _ := strings.Cut(ref, ":")
	switch kind {
	case "secret":
		return v.service.read(ctx, id)
	case "memory":
		value, _ := v.memory.Load(id)
		return Text(value)
	}
	return ""
}
func (v *vault) clear(ctx context.Context, ref string) bool {
	kind, id, _ := strings.Cut(ref, ":")
	switch kind {
	case "secret":
		return v.service.clear(ctx, id)
	case "memory":
		v.memory.Delete(id)
	}
	return true
}
func (v *vault) storage(ref string) (string, bool) {
	kind, id, _ := strings.Cut(ref, ":")
	switch kind {
	case "secret":
		return "keyring", true
	case "memory":
		_, ok := v.memory.Load(id)
		return "session", ok
	}
	if ref != "" {
		return "file", true
	}
	return "", false
}
func (p Profile) OfficialOpenAI() bool {
	base := canonicalBase(p.BaseURL)
	return base == openAIBase || base == openAIResource
}
