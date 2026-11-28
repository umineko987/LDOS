package discovery

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
)

type ArtistIdentity struct {
	ID         int      `json:"id"`
	Name       string   `json:"name"`
	OtherNames []string `json:"other_names,omitempty"`
}

// Artist.normalize_name preserves punctuation and repeated underscores (unlike TagKey).
func danCollectName(s string) string {
	return cases.Lower(language.Und).String(strings.ReplaceAll(strings.TrimSpace(s), " ", "_"))
}

// Artist.normalize_other_name also normalizes Unicode and squishes whitespace.
func danCollectAlias(s string) string {
	return danCollectName(strings.Join(strings.Fields(norm.NFC.String(s)), "_"))
}

// Both indexes default to descending ID. Sequential pages avoid Danbooru's
// numbered-page ceiling. Advance on raw rows, never on locally accepted matches.
func (a *DanbooruAdapter) danCollectPages(ctx context.Context, request Request, target string, params url.Values, visit func(int, map[string]any) error) error {
	const limit = 100
	params.Set("limit", strconv.Itoa(limit))
	before := 0
	for {
		outcome, err := a.APIJSON(ctx, target, params, request.Policy, request.ProxyMode, true)
		if err != nil {
			return err
		}
		rows, ok := danRows(outcome.Value)
		if !ok || len(rows) > limit {
			return danProtocol("Danbooru artist API 列表响应无效")
		}
		last := 0
		for _, raw := range rows {
			row, _ := raw.(map[string]any)
			id, ok := danBrowsePositive(stringValue(row["id"]))
			if !ok || (before != 0 && id >= before) || (last != 0 && id > last) {
				return danProtocol("Danbooru artist API 返回了无效 ID 或分页顺序")
			}
			if err := visit(id, row); err != nil {
				return err
			}
			last = id
		}
		if len(rows) < limit {
			return nil
		}
		before = last
		params.Set("page", "b"+strconv.Itoa(before))
	}
}

func danCollectOtherNames(value any) ([]string, bool) {
	if names, ok := value.([]string); ok {
		return names, true
	}
	rows, ok := value.([]any)
	if !ok {
		return nil, false
	}
	names := make([]string, 0, len(rows))
	for _, raw := range rows {
		name, ok := raw.(string)
		if !ok {
			return nil, false
		}
		names = append(names, name)
	}
	return names, true
}

// CollectArtists returns exact primary and literal alias matches, deduplicated by
// artist ID. A primary match does not rule out another artist using the same alias.
func (a *DanbooruAdapter) CollectArtists(ctx context.Context, request Request, input string) ([]ArtistIdentity, error) {
	primary, alias := danCollectName(input), danCollectAlias(input)
	if primary == "" {
		return []ArtistIdentity{}, nil
	}
	ctx, err := a.danAuthContext(ctx, request, danArtistURL(input))
	if err != nil {
		return nil, err
	}
	artists := []ArtistIdentity{}
	seen := map[int]bool{}
	for _, predicate := range []string{"search[name]", "search[other_names_include_any_lower_array][]"} {
		byName := predicate == "search[name]"
		key := alias
		if byName {
			key = primary
		}
		params := url.Values{predicate: {key}, "search[is_deleted]": {"false"}, "search[is_banned]": {"false"}, "only": {"id,name,other_names,is_deleted,is_banned"}}
		err := a.danCollectPages(ctx, request, danBaseURL+"/artists.json", params, func(id int, row map[string]any) error {
			deleted, hasDeleted := row["is_deleted"].(bool)
			banned, hasBanned := row["is_banned"].(bool)
			if !hasDeleted || !hasBanned {
				return danProtocol("Danbooru artist API 缺少有效的艺术家状态")
			}
			if deleted || banned || seen[id] {
				return nil
			}
			name, _ := row["name"].(string)
			names, ok := danCollectOtherNames(row["other_names"])
			if name == "" || !ok {
				return danProtocol("Danbooru artist API 返回了无效艺术家名称")
			}
			if byName && danCollectName(name) == primary || !byName && slices.ContainsFunc(names, func(n string) bool { return danCollectAlias(n) == alias }) {
				artists = append(artists, ArtistIdentity{ID: id, Name: name, OtherNames: names})
				seen[id] = true
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return artists, nil
}

// ActiveArtistURLs returns registered URLs as data; it never fetches them.
func (a *DanbooruAdapter) ActiveArtistURLs(ctx context.Context, request Request, artistID int) ([]string, error) {
	if artistID <= 0 {
		return nil, danBrowseInvalid("Danbooru 艺术家 ID 必须为正整数")
	}
	id := strconv.Itoa(artistID)
	ctx, err := a.danAuthContext(ctx, request, danBaseURL+"/artists?"+url.Values{"search[id]": {id}}.Encode())
	if err != nil {
		return nil, err
	}
	params := url.Values{"search[artist_id]": {id}, "search[is_active]": {"true"}, "search[artist][is_deleted]": {"false"}, "search[artist][is_banned]": {"false"}, "only": {"id,artist_id,url,is_active"}}
	urls := []string{}
	seen := map[string]bool{}
	err = a.danCollectPages(ctx, request, danBaseURL+"/artist_urls.json", params, func(_ int, row map[string]any) error {
		owner, ok := danBrowsePositive(stringValue(row["artist_id"]))
		active, _ := row["is_active"].(bool)
		if !ok || owner != artistID || !active {
			return nil
		}
		if deleted, exists := row["is_deleted"]; exists && deleted != false {
			return nil
		}
		raw, ok := row["url"].(string)
		if !ok || strings.TrimSpace(raw) == "" {
			return danProtocol("Danbooru artist URL API 返回了无效登记地址")
		}
		if !seen[raw] {
			urls = append(urls, raw)
			seen[raw] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return urls, nil
}
