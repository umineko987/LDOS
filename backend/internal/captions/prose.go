package captions

import (
	"context"
	"regexp"
	"strings"
	"unicode/utf8"
)

const maxProseBytes = 1 << 20

func validProse(text string) bool {
	return len(text) <= maxProseBytes && utf8.ValidString(text) && !strings.ContainsRune(text, 0)
}

type ProseOpsOptions struct {
	Action           string            `json:"action"`
	Find             string            `json:"find"`
	Replacement      string            `json:"replacement"`
	AssetIDs         []string          `json:"asset_ids"`
	DryRun           *bool             `json:"dry_run"`
	ExpectedVersions map[string]string `json:"expected_versions"`
}

// Only strip introductory phrases. Keep punctuation and paragraph breaks in the description.
var proseIntro = regexp.MustCompile(`(?i)^\s*(?:(?:this|the) (?:image|picture|illustration|artwork|photo) (?:shows|depicts|features)\s+|(?:in (?:this|the) (?:image|picture|illustration),?\s+)?(?:we|you) can see\s+|(?:这[张幅]|该)(?:图片?|照片|插画|画作)(?:中可以看到|展示了|描绘了|呈现了)[，,:： ]*)`)

func (s *Service) runProseOps(ctx context.Context, owner captionOwner, o ProseOpsOptions) (Row, error) {
	if o.DryRun == nil || (o.Action != "replace" && o.Action != "cleanup") || (o.Action == "replace" && (o.Find == "" || !validProse(o.Find) || !validProse(o.Replacement))) {
		return nil, Fail(422, "validation_error", "请选择操作并填写要查找的文字")
	}
	if owner.source || o.AssetIDs != nil {
		if e := ValidateIDs(o.AssetIDs, 1, 50000); e != nil {
			return nil, e
		}
	}
	ctx, done, e := s.begin(ctx)
	if e != nil {
		return nil, e
	}
	defer done()
	return withCaptionOwner(ctx, s, owner, func(ctx context.Context) (Row, error) {
		_, ids, e := s.selectForOwner(ctx, owner, o.AssetIDs)
		if e != nil {
			return nil, e
		}
		if o.ExpectedVersions != nil {
			for _, id := range ids {
				if v := o.ExpectedVersions[id]; len(v) == 0 || len(v) > 128 {
					return nil, Fail(422, "validation_error", "缺少有效的描述版本")
				}
			}
		}
		tooLong := false
		p, e := s.makePlan(ctx, owner, ids, func(_ string, before []string) []string {
			if len(before) == 0 || tooLong {
				return before
			}
			text := before[0]
			if o.Action == "cleanup" {
				return owner.parts(proseIntro.ReplaceAllString(text, ""))
			}
			if growth := len(o.Replacement) - len(o.Find); growth > 0 && strings.Count(text, o.Find) > (maxProseBytes-len(text))/growth {
				tooLong = true
				return before
			}
			return owner.parts(strings.ReplaceAll(text, o.Find, o.Replacement))
		}, o.ExpectedVersions)
		if e != nil {
			return nil, e
		}
		if tooLong {
			return nil, Fail(422, "invalid_prose", "替换后的描述超过 1 MiB")
		}
		return s.execute(ctx, owner, p, "ops", Row{"action": o.Action, "asset_count": len(ids)}, *o.DryRun, 20)
	})
}
