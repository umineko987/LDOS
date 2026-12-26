package aiworkbench

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"ldos/backend/internal/aigateway"
)

type Preference struct {
	ID          string  `json:"id,omitempty"`
	Instruction string  `json:"instruction"`
	Updated     float64 `json:"updated_at,omitempty"`
}

// Check preferences and outgoing text before saving or sending it. Include
// common bare API keys as well as labeled values, headers and credentials in URLs.
var credentialPattern = regexp.MustCompile(
	`(?i)(?:\bsk-[a-z0-9_-]{16,}|\bAIza[a-z0-9_-]{35}\b|` +
		`(?:\b(?:authorization|cookie|set-cookie|x-api-key|api[ _-]?key|(?:access|refresh|id)[ _-]?token|client[ _-]?secret|proxy[ _-]?password|password|passwd|token|secret|session[ _-]?id)|密码|口令|密钥|令牌)["']?\s*[:=：]\s*\S+|` +
		`\bBearer\s+[a-z0-9._~+/-]{12,}|https?://[^/\s]+:[^/\s]+@|data:image/[^;]+;base64,)`)

func SensitiveText(s string) bool {
	return credentialPattern.MatchString(s) || strings.ContainsRune(s, 0)
}
func (s *Service) Preferences(ctx context.Context) ([]Preference, error) {
	rows, e := s.DB.QueryRows(ctx, "SELECT id,instruction,updated_at FROM agent_preferences ORDER BY updated_at DESC,id")
	if e != nil {
		return nil, e
	}
	result := make([]Preference, 0, len(rows))
	for _, r := range rows {
		v, _ := r["updated_at"].(float64)
		result = append(result, Preference{aigateway.Text(r["id"]), aigateway.Text(r["instruction"]), v})
	}
	return result, nil
}
func (s *Service) SavePreference(ctx context.Context, v Preference) (Preference, error) {
	v.Instruction = strings.TrimSpace(v.Instruction)
	if SensitiveText(v.Instruction) {
		return Preference{}, aigateway.Invalid("private_input")
	}
	if v.Instruction == "" || len([]rune(v.Instruction)) > 320 {
		return Preference{}, aigateway.Invalid("preference")
	}
	prev := v.Updated
	v.Updated = float64(time.Now().UnixMicro()) / 1e6
	e := s.DB.WriteTransaction(ctx, func(tx *sql.Tx) error {
		if v.ID == "" {
			v.ID = uuid.NewString()
			res, e := tx.ExecContext(ctx, `INSERT INTO agent_preferences(id,instruction,updated_at) SELECT ?,?,? WHERE (SELECT count(*) FROM agent_preferences)<16`, v.ID, v.Instruction, v.Updated)
			if e != nil {
				return e
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return &aigateway.Failure{Code: "preference_limit"}
			}
			return nil
		}
		res, e := tx.ExecContext(ctx, "UPDATE agent_preferences SET instruction=?,updated_at=? WHERE id=? AND updated_at=?", v.Instruction, v.Updated, v.ID, prev)
		if e != nil {
			return e
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return &aigateway.Failure{Code: "revision_changed"}
		}
		return nil
	})
	return v, e
}
func (s *Service) deletePreference(ctx context.Context, id string) error {
	return s.DB.WriteTransaction(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, "DELETE FROM agent_preferences WHERE id=?", id)
		return e
	})
}
