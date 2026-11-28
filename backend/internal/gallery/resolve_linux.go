package gallery

import (
	"context"
	"fmt"
)

// SiteInfo describes native routing, independent of task and HTTP service types.
type SiteInfo struct {
	Site        string `json:"site"`
	Subcategory string `json:"subcategory"`
	Extractor   string `json:"extractor"`
	Supported   bool   `json:"supported"`
	Host        string `json:"host"`
}

// Resolve classifies a URL locally, without network access.
func (r *Runner) Resolve(ctx context.Context, url string) (SiteInfo, error) {
	if err := ctx.Err(); err != nil {
		return SiteInfo{}, err
	}
	target, err := classifyNativeURL(url)
	return target.info, err
}

// ResolveBatch classifies URLs in input order.
func (r *Runner) ResolveBatch(ctx context.Context, urls []string) ([]SiteInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	infos := make([]SiteInfo, len(urls))
	for i, raw := range urls {
		info, err := r.Resolve(ctx, raw)
		if err != nil {
			return nil, fmt.Errorf("resolve URL %d: %w", i+1, err)
		}
		infos[i] = info
	}
	return infos, nil
}
