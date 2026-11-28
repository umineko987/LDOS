package nativesites

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The operation IDs, web client bearer, and payload keys are from the pinned
// gallery-dl Twitter extractor. The bearer identifies the public X web client;
// the user's scoped X cookies authenticate the session. No guest or challenge
// flow is attempted if X rejects these requests.
const (
	twitterAPIPath          = "/i/api/graphql/"
	twitterWebBearer        = "AAAAAAAAAAAAAAAAAAAAANRILgAAAAAAnNwIzUejRCOuH5E6I8xnZz4puTs%3D1Zv7ttfk8LF81IUq16cHjhLTvJu4FA33AGWWjCpTnA"
	twitterUserLookup       = "AMIBMjtxEEATh4z8V9GtRg/UserByScreenName"
	twitterPhotoFeed        = "9SiNhJMRCvjdE957jGo3aQ/UserPhotoTimeline"
	twitterVideoFeed        = "pPxk1XFyAcJJ28hNFCLjTA/UserVideoTimeline"
	twitterTweetDetail      = "qpemjmVMoTWDvcRT43JIVQ/TweetDetail"
	twitterSearchFeed       = "3fEctOs2-FvTB7_mvm1hrQ/SearchTimeline"
	twitterUserFeatures     = `{"hidden_profile_subscriptions_enabled":true,"profile_label_improvements_pcf_label_in_post_enabled":true,"responsive_web_profile_redirect_enabled":true,"rweb_tipjar_consumption_enabled":false,"verified_phone_label_enabled":false,"highlights_tweets_tab_ui_enabled":true,"responsive_web_twitter_article_notes_tab_enabled":true,"subscriptions_feature_can_gift_premium":true,"creator_subscriptions_tweet_preview_api_enabled":true,"responsive_web_graphql_timeline_navigation_enabled":true,"subscriptions_verification_info_is_identity_verified_enabled":true,"subscriptions_verification_info_verified_since_enabled":true}`
	twitterTimelineFeatures = `{
		"rweb_video_screen_enabled":false,"rweb_cashtags_enabled":true,
		"profile_label_improvements_pcf_label_in_post_enabled":true,"responsive_web_profile_redirect_enabled":true,
		"rweb_tipjar_consumption_enabled":false,"verified_phone_label_enabled":false,
		"creator_subscriptions_tweet_preview_api_enabled":true,"responsive_web_graphql_timeline_navigation_enabled":true,
		"premium_content_api_read_enabled":false,"communities_web_enable_tweet_community_results_fetch":true,
		"c9s_tweet_anatomy_moderator_badge_enabled":true,"responsive_web_grok_analyze_button_fetch_trends_enabled":false,
		"rweb_cashtags_composer_attachment_enabled":true,"responsive_web_jetfuel_frame":true,
		"rweb_sports_post_context_enabled":true,"x_elections_post_context_enabled":true,
		"responsive_web_grok_share_attachment_enabled":true,"responsive_web_grok_annotations_enabled":true,
		"articles_preview_enabled":true,"responsive_web_edit_tweet_api_enabled":true,
		"rweb_conversational_replies_downvote_enabled":false,"graphql_is_translatable_rweb_tweet_is_translatable_enabled":true,
		"view_counts_everywhere_api_enabled":true,"longform_notetweets_consumption_enabled":true,
		"responsive_web_twitter_article_tweet_consumption_enabled":true,"content_disclosure_indicator_enabled":true,
		"content_disclosure_ai_generated_indicator_enabled":true,"responsive_web_grok_show_grok_translated_post":true,
		"responsive_web_grok_analysis_button_from_backend":true,"post_ctas_fetch_enabled":false,
		"freedom_of_speech_not_reach_fetch_enabled":true,"standardized_nudges_misinfo":true,
		"tweet_with_visibility_results_prefer_gql_limited_actions_policy_enabled":true,"longform_notetweets_rich_text_read_enabled":true,
		"longform_notetweets_inline_media_enabled":false,"responsive_web_nested_quote_preview_enabled":true,
		"responsive_web_grok_image_annotation_enabled":true,"responsive_web_grok_imagine_annotation_enabled":true,
		"responsive_web_made_on_x_label_enabled":false,"responsive_web_grok_community_note_auto_translation_is_enabled":true,
		"responsive_web_enhance_cards_enabled":false}`
)

var (
	twitterHandle     = regexp.MustCompile(`^[A-Za-z0-9_]{1,15}$`)
	twitterID         = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)
	twitterStatusPath = regexp.MustCompile(`^/([A-Za-z0-9_]{1,15}|i/web)/status(?:es)?/([1-9][0-9]{0,19})(?:/(?:photo|video)/[1-9][0-9]*)?/?$`)
	twitterMediaPath  = regexp.MustCompile(`^/([A-Za-z0-9_]{1,15})(?:/media)?/?$`)
)

func TwitterItems(ctx context.Context, c *Client, in Input, yield func(Item) error) error {
	if in.Keyword != "" {
		return errors.New("X keyword routing is unavailable; provide an explicit X search URL")
	}
	u, err := url.Parse(strings.TrimSpace(in.URL))
	if err != nil || u.User != nil || u.Port() != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("X native extraction unavailable: expected an account media feed, post, or explicit search URL")
	}
	switch strings.ToLower(u.Hostname()) {
	case "x.com", "www.x.com", "mobile.x.com", "twitter.com", "www.twitter.com", "mobile.twitter.com",
		"fxtwitter.com", "www.fxtwitter.com", "vxtwitter.com", "www.vxtwitter.com", "fixupx.com", "www.fixupx.com", "fixvx.com", "www.fixvx.com":
	default:
		return errors.New("X native extraction unavailable: unsupported host")
	}

	// Do not forward the session's custom CSRF header on any redirect. Keep
	// the caller's restricted transport, proxy, cookie jar and timeout.
	api := *c
	httpClient := *c.HTTP
	httpClient.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		if req.URL.Hostname() == "x.com" || req.URL.Hostname() == "twitter.com" {
			switch strings.TrimRight(req.URL.Path, "/") {
			case "/i/flow/login", "/login":
				return NewStatusError(http.StatusUnauthorized)
			}
		}
		return http.ErrUseLastResponse
	}
	api.HTTP = &httpClient

	if strings.EqualFold(strings.TrimSuffix(u.Path, "/"), "/search") {
		return twitterSearch(ctx, &api, u, in, yield)
	}

	if match := twitterStatusPath.FindStringSubmatch(u.EscapedPath()); match != nil {
		return twitterOne(ctx, &api, match[2], in.Pages, yield)
	}
	match := twitterMediaPath.FindStringSubmatch(u.EscapedPath())
	if match == nil || !twitterAccountHandle(match[1]) {
		return errors.New("X native extraction unavailable: expected an account media feed, post, or explicit search URL")
	}
	endpoints := []string{twitterPhotoFeed, twitterVideoFeed}
	switch u.Query().Get("filter") {
	case "photo", "photos":
		endpoints = endpoints[:1]
	case "video", "videos":
		endpoints = endpoints[1:]
	case "":
	default:
		return errors.New("X native extraction unavailable: unsupported media filter")
	}
	return twitterFeed(ctx, &api, match[1], endpoints, in, yield)
}

func twitterAccountHandle(name string) bool {
	if !twitterHandle.MatchString(name) {
		return false
	}
	switch strings.ToLower(name) {
	case "i", "home", "search", "intent", "share", "hashtag", "explore", "settings", "login", "logout", "signup", "account", "compose", "messages", "notifications", "bookmarks", "communities", "tos", "privacy", "about", "help", "download", "oauth", "jobs", "premium":
		return false
	}
	return true
}

func twitterGet(ctx context.Context, c *Client, endpoint string, variables map[string]any, features, toggles string) (twitterData, error) {
	if err := ctx.Err(); err != nil {
		return twitterData{}, err
	}
	encoded, err := json.Marshal(variables)
	if err != nil {
		return twitterData{}, err
	}
	query := url.Values{"variables": {string(encoded)}, "features": {features}}
	if toggles != "" {
		query.Set("fieldToggles", toggles)
	}
	target := &url.URL{Scheme: "https", Host: "x.com", Path: twitterAPIPath + endpoint, RawQuery: query.Encode()}
	var csrf string
	var session bool
	if c.HTTP.Jar != nil {
		for _, cookie := range c.HTTP.Jar.Cookies(target) {
			switch cookie.Name {
			case "auth_token":
				session = session || cookie.Value != ""
			case "ct0":
				if csrf == "" {
					csrf = cookie.Value
				}
			}
		}
	}
	if !session || csrf == "" {
		return twitterData{}, fmt.Errorf("X native extraction unavailable: an authorized x.com session with auth_token and ct0 cookies is required: %w", NewStatusError(http.StatusUnauthorized))
	}
	head := http.Header{
		"Accept":              {"application/json"},
		"Authorization":       {"Bearer " + twitterWebBearer},
		"Referer":             {"https://x.com/"},
		"X-Csrf-Token":        {csrf},
		"X-Twitter-Auth-Type": {"OAuth2Session"},
	}
	var envelope struct {
		Data   twitterData
		Errors []struct{ Code int }
	}
	if err := c.JSON(ctx, http.MethodGet, target.String(), nil, head, &envelope); err != nil {
		return twitterData{}, fmt.Errorf("X native web API unavailable: %w", err)
	}
	if len(envelope.Errors) != 0 {
		for _, entry := range envelope.Errors {
			switch entry.Code {
			case 32, 89, 135, 215:
				return twitterData{}, fmt.Errorf("X native web API did not authorize the session: %w", NewStatusError(http.StatusUnauthorized))
			case 88:
				return twitterData{}, fmt.Errorf("X native web API rate limit: %w", NewStatusError(http.StatusTooManyRequests))
			case 326:
				return twitterData{}, fmt.Errorf("X native web API refused the session: %w", NewStatusError(http.StatusForbidden))
			}
		}
		return twitterData{}, errors.New("X native web API unavailable: request rejected")
	}
	return envelope.Data, nil
}

func twitterOne(ctx context.Context, c *Client, id string, pages []int, yield func(Item) error) error {
	data, err := twitterGet(ctx, c, twitterTweetDetail, map[string]any{
		"focalTweetId": id, "referrer": "profile", "with_rux_injections": false,
		"includePromotedContent": false, "withCommunity": true, "withQuickPromoteEligibilityTweetFields": false,
		"withBirdwatchNotes": true, "withVoice": true,
	}, twitterTimelineFeatures, `{"withPayments":false,"withDmBlocks":false,"withArticleRichContentState":true,"withArticlePlainText":false,"withArticleSummaryText":true,"withArticleVoiceOver":true,"withGrokAnalyze":false,"withDisallowedReplyControls":false}`)
	if err != nil {
		return err
	}
	entries, _, _ := data.Thread.entries()
	for _, tweet := range entries {
		if tweet.id() != id || tweet.Legacy == nil || tweet.isRepost() {
			continue
		}
		if item, ok := tweet.item(pages, false); ok {
			return yield(item)
		}
	}
	return errors.New("X post unavailable: the requested post could not be retrieved")
}

func twitterFeed(ctx context.Context, c *Client, handle string, endpoints []string, in Input, yield func(Item) error) error {
	data, err := twitterGet(ctx, c, twitterUserLookup, map[string]any{"screen_name": handle, "withGrokTranslatedBio": false}, twitterUserFeatures, `{"withPayments":false,"withAuxiliaryUserLabels":true}`)
	if err != nil {
		return err
	}
	user := data.User.Result
	if user.Type == "UserUnavailable" || !twitterID.MatchString(user.ID) {
		return errors.New("X account unavailable: the authorized session could not retrieve it")
	}
	queries := make([]twitterTimelineQuery, 0, len(endpoints))
	for _, endpoint := range endpoints {
		queries = append(queries, twitterTimelineQuery{endpoint, map[string]any{
			"userId": user.ID, "count": 50, "includePromotedContent": false,
			"withClientEventToken": false, "withBirdwatchNotes": false, "withVoice": true,
		}})
	}
	return twitterPaginate(ctx, c, in, user.ID, queries, yield)
}

func twitterSearch(ctx context.Context, c *Client, target *url.URL, in Input, yield func(Item) error) error {
	query, err := url.ParseQuery(target.RawQuery)
	if err != nil || len(query["q"]) != 1 || !utf8.ValidString(query.Get("q")) || strings.ContainsFunc(query.Get("q"), unicode.IsControl) || strings.TrimSpace(query.Get("q")) == "" {
		return errors.New("X search URL requires one nonempty q parameter")
	}
	return twitterPaginate(ctx, c, in, "", []twitterTimelineQuery{{twitterSearchFeed, map[string]any{
		"rawQuery": query.Get("q"), "count": 20, "querySource": "typed_query", "product": "Latest",
		"withGrokTranslatedBio": false, "withQuickPromoteEligibilityTweetFields": false,
	}}}, yield)
}

type twitterTimelineQuery struct {
	endpoint  string
	variables map[string]any
}

func twitterPaginate(ctx context.Context, c *Client, in Input, authorID string, queries []twitterTimelineQuery, yield func(Item) error) error {
	seen := map[string]bool{}
	count := 0
	for _, query := range queries {
		fieldToggles := `{"withPayments":false,"withArticlePlainText":false}`
		emptyPages, emptyLimit := 0, 0
		search := query.endpoint == twitterSearchFeed
		if search {
			fieldToggles = ""
			emptyLimit = 3 // Search can return interim pages with only continuation cursors.
		}
		cursors := map[string]bool{}
		for {
			data, err := twitterGet(ctx, c, query.endpoint, query.variables, twitterTimelineFeatures, fieldToggles)
			if err != nil {
				return err
			}
			timeline := data.User.Result.Timeline.Timeline
			if search {
				timeline = data.Search.Results.Timeline
			}
			if timeline.Instructions == nil {
				return errors.New("X timeline unavailable to the authorized session")
			}
			tweets, next, continueEmpty := timeline.entries()
			for _, tweet := range tweets {
				if err := ctx.Err(); err != nil {
					return err
				}
				if tweet.Legacy == nil || (authorID != "" && tweet.authorID() != authorID) || tweet.isRepost() || tweet.isQuote() || seen[tweet.id()] {
					continue
				}
				item, ok := tweet.item(in.Pages, true)
				if !ok {
					continue
				}
				seen[item.ID] = true
				if err := yield(item); err != nil {
					return err
				}
				count++
				if in.Limit > 0 && count >= in.Limit {
					return nil
				}
			}
			if len(tweets) > 0 || continueEmpty {
				emptyPages = 0
			} else {
				emptyPages++
			}
			if next == "" || cursors[next] || emptyPages > emptyLimit {
				break
			}
			cursors[next], query.variables["cursor"] = true, next
		}
	}
	return nil
}

type twitterData struct {
	User   struct{ Result twitterUser }
	Thread twitterTimeline `json:"threaded_conversation_with_injections_v2"`
	Search struct {
		Results struct{ Timeline twitterTimeline } `json:"search_timeline"`
	} `json:"search_by_raw_query"`
}

type twitterUser struct {
	ID       string `json:"rest_id"`
	Type     string `json:"__typename"`
	Core     twitterProfile
	Legacy   twitterProfile
	Timeline struct{ Timeline twitterTimeline }
}

type twitterProfile struct {
	Handle string `json:"screen_name"`
	Name   string
}

type twitterTimeline struct {
	Instructions []struct {
		Type, Direction string
		Entries         []twitterEntry
		ModuleItems     []twitterEntry
		Entry           twitterEntry
	}
}

type twitterEntry struct {
	ID      string `json:"entryId"`
	Content twitterEntryContent
	Item    twitterEntryContent
}

type twitterEntryContent struct {
	Items       []twitterEntry
	ItemContent twitterTimelineItem
	twitterTimelineItem
}

type twitterTimelineItem struct {
	CursorType          string `json:"cursorType"`
	Value               string
	StopOnEmptyResponse *bool                          `json:"stopOnEmptyResponse"`
	Promoted            json.RawMessage                `json:"promotedMetadata"`
	Tweets              struct{ Result *twitterTweet } `json:"tweet_results"`
}

func (tl twitterTimeline) entries() ([]*twitterTweet, string, bool) {
	var tweets []*twitterTweet
	var cursor string
	var continueEmpty, terminate bool
	add := func(entry twitterEntry, item twitterTimelineItem) {
		if item.Tweets.Result != nil && !twitterPresent(item.Promoted) {
			tweet := item.Tweets.Result
			if tweet.Tweet != nil {
				tweet = tweet.Tweet
			}
			if tweet.Type == "" || tweet.Type == "Tweet" {
				tweets = append(tweets, tweet)
			}
		}
		if item.Value != "" && (strings.EqualFold(item.CursorType, "Bottom") || strings.HasPrefix(entry.ID, "cursor-bottom-")) {
			cursor = item.Value
			continueEmpty = item.StopOnEmptyResponse != nil && !*item.StopOnEmptyResponse
		}
	}
	addEntry := func(entry twitterEntry) {
		add(entry, entry.Content.twitterTimelineItem)
		add(entry, entry.Content.ItemContent)
		add(entry, entry.Item.ItemContent)
		for _, nested := range entry.Content.Items {
			add(nested, nested.Item.ItemContent)
		}
	}
	for _, instr := range tl.Instructions {
		switch instr.Type {
		case "TimelineAddEntries":
			for _, entry := range instr.Entries {
				addEntry(entry)
			}
		case "TimelineAddToModule":
			for _, entry := range instr.ModuleItems {
				addEntry(entry)
			}
		case "TimelineReplaceEntry":
			addEntry(instr.Entry)
		case "TimelineTerminateTimeline":
			terminate = terminate || strings.EqualFold(instr.Direction, "Bottom")
		}
	}
	if terminate {
		cursor = ""
	}
	return tweets, cursor, continueEmpty
}

type twitterTweet struct {
	ID     string `json:"rest_id"`
	Type   string `json:"__typename"`
	Tweet  *twitterTweet
	Legacy *struct {
		ID               string          `json:"id_str"`
		UserID           string          `json:"user_id_str"`
		Text             string          `json:"full_text"`
		CreatedAt        string          `json:"created_at"`
		RepostID         string          `json:"retweeted_status_id_str"`
		Reposted         json.RawMessage `json:"retweeted_status_result"`
		QuoteID          string          `json:"quoted_status_id_str"`
		Quote            bool            `json:"is_quote_status"`
		Entities         twitterEntities
		ExtendedEntities twitterEntities `json:"extended_entities"`
	}
	Core struct {
		Users struct{ Result twitterUser } `json:"user_results"`
	}
	Quoted json.RawMessage `json:"quoted_status_result"`
	Note   struct {
		Results struct {
			Result struct {
				Text     string
				Entities twitterEntities `json:"entity_set"`
			}
		} `json:"note_tweet_results"`
	} `json:"note_tweet"`
}

type twitterEntities struct {
	Media    []twitterAttachment
	Hashtags []struct{ Text string }
}

type twitterAttachment struct {
	Type      string
	Image     string                  `json:"media_url_https"`
	Available struct{ Status string } `json:"ext_media_availability"`
	Video     struct {
		Variants []struct {
			URL         string
			Bitrate     int
			ContentType string `json:"content_type"`
		}
	} `json:"video_info"`
}

func twitterPresent(field json.RawMessage) bool { return len(field) > 0 && string(field) != "null" }

func (t *twitterTweet) id() string {
	if t.ID != "" || t.Legacy == nil {
		return t.ID
	}
	return t.Legacy.ID
}

func (t *twitterTweet) authorID() string {
	if id := t.Core.Users.Result.ID; id != "" {
		return id
	}
	return t.Legacy.UserID
}

func (t *twitterTweet) isRepost() bool {
	return t.Legacy.RepostID != "" || twitterPresent(t.Legacy.Reposted)
}

func (t *twitterTweet) isQuote() bool {
	return t.Legacy.Quote || t.Legacy.QuoteID != "" || twitterPresent(t.Quoted)
}

func (t *twitterTweet) item(pages []int, requireMedia bool) (Item, bool) {
	id := t.id()
	if !twitterID.MatchString(id) {
		return Item{}, false
	}
	attachments := t.Legacy.ExtendedEntities.Media
	if len(attachments) == 0 {
		attachments = t.Legacy.Entities.Media
	}
	if requireMedia && len(attachments) == 0 {
		return Item{}, false
	}

	user := t.Core.Users.Result
	handle, author := user.Core.Handle, user.Core.Name
	if handle == "" {
		handle = user.Legacy.Handle
	}
	if author == "" {
		author = user.Legacy.Name
	}
	var accountURL string
	target := "https://x.com/i/web/status/" + id
	if twitterAccountHandle(handle) {
		accountURL = "https://x.com/" + strings.ToLower(handle)
		target = accountURL + "/status/" + id
		if author == "" {
			author = handle
		}
	}
	item := Item{ID: id, URL: target, Kind: "work", Author: author, AuthorID: t.authorID(), AuthorURL: accountURL, MediaCount: len(attachments)}
	content, tags := t.Legacy.Text, t.Legacy.Entities.Hashtags
	if note := t.Note.Results.Result; note.Text != "" {
		content, tags = note.Text, note.Entities.Hashtags
	}
	item.Title = strings.TrimSpace(html.UnescapeString(content))
	if last := strings.LastIndexByte(item.Title, ' '); last >= 0 && strings.HasPrefix(item.Title[last+1:], "https://t.co/") {
		item.Title = strings.TrimSpace(item.Title[:last])
	} else if strings.HasPrefix(item.Title, "https://t.co/") && !strings.ContainsAny(item.Title, " \t\r\n") {
		item.Title = ""
	}
	if item.Title == "" {
		item.Title = "Post " + id
	}
	for _, tag := range tags {
		if tag.Text != "" {
			item.Tags = append(item.Tags, tag.Text)
		}
	}
	if date, err := time.Parse(time.RubyDate, t.Legacy.CreatedAt); err == nil {
		item.Date = date.UTC().Format(time.RFC3339)
	}
	available := false
	for idx, attachment := range attachments {
		if strings.EqualFold(attachment.Available.Status, "Unavailable") {
			continue
		}
		preview, _ := twitterImage(attachment.Image, "small")
		if item.PreviewURL == "" {
			item.PreviewURL = preview
		}
		var source, extension, quality string
		switch attachment.Type {
		case "photo":
			source, extension = twitterImage(attachment.Image, "orig")
			quality = "original"
		case "video", "animated_gif":
			source, extension = attachment.mp4(), "mp4"
			quality = "display"
		}
		if source == "" {
			continue
		}
		available = true
		if len(pages) == 0 || slices.Contains(pages, idx+1) {
			item.Media = append(item.Media, Media{URL: source, Extension: extension, Quality: quality, Page: idx + 1})
		}
	}
	return item, !requireMedia || available || item.PreviewURL != ""
}

func twitterImage(raw, size string) (string, string) {
	u := twitterMediaURL(raw, "pbs.twimg.com")
	if u == nil || u.Path == "/" {
		return "", ""
	}
	ext := strings.ToLower(u.Query().Get("format"))
	if ext == "" {
		ext = strings.TrimPrefix(strings.ToLower(path.Ext(u.Path)), ".")
	}
	switch ext {
	case "jpg", "jpeg", "png", "webp", "gif":
	default:
		return "", ""
	}
	if strings.HasPrefix(u.Path, "/media/") {
		if suffix := path.Ext(u.Path); strings.EqualFold(suffix, "."+ext) {
			u.Path = strings.TrimSuffix(u.Path, suffix)
			u.RawPath = ""
		}
		u.RawQuery = url.Values{"format": {ext}, "name": {size}}.Encode()
	} else if size == "orig" {
		// Video and GIF poster paths are previews, never original files.
		return "", ""
	}
	return u.String(), ext
}

func twitterMediaURL(raw, host string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != host || u.User != nil || u.Path == "" || u.Fragment != "" {
		return nil
	}
	return u
}

func (a twitterAttachment) mp4() string {
	var best string
	var bitrate int
	for _, variant := range a.Video.Variants {
		u := twitterMediaURL(variant.URL, "video.twimg.com")
		if u != nil && variant.ContentType == "video/mp4" && strings.EqualFold(path.Ext(u.Path), ".mp4") && (best == "" || variant.Bitrate > bitrate) {
			best, bitrate = u.String(), variant.Bitrate
		}
	}
	return best
}
