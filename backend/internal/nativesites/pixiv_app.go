package nativesites

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	pixivTokenURL = "https://oauth.secure.pixiv.net/auth/token"
	// Public mobile-client values and X-Client-Hash protocol from pinned gallery-dl.
	pixivClientID         = "MOBrBDS8blbauoSck0ZfDbtuzpyT"
	pixivClientSecret     = "lsACyCD94FhDUtGTXi3QzcFE2uU1hqtDaKeqrdwj"
	pixivClientHashSecret = "28c1fdd170a5204386cb1313c7077b34f83e4aaf4aa829ce78c231e05b0bae2c"
)

var pixivErrConfig = errors.New("invalid Pixiv credential configuration")

type pixivAuthConfig struct {
	username, refresh, clientID, clientSecret string
}

type pixivAuthFields struct {
	Username     *string `json:"username" yaml:"username"`
	Refresh      *string `json:"refresh-token" yaml:"refresh-token"`
	ClientID     *string `json:"client-id" yaml:"client-id"`
	ClientSecret *string `json:"client-secret" yaml:"client-secret"`
}

func pixivLoadConfig(in Input, kind string) (pixivAuthConfig, error) {
	cfg := pixivAuthConfig{clientID: pixivClientID, clientSecret: pixivClientSecret}
	if in.ConfigFile != "" {
		file, err := os.Open(in.ConfigFile)
		if err != nil {
			return cfg, pixivErrConfig
		}
		defer file.Close()
		const maxBytes = 1 << 20
		data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
		if err != nil || len(data) > maxBytes {
			return cfg, pixivErrConfig
		}
		var root struct {
			Extractor struct {
				pixivAuthFields `yaml:",inline"`
				Pixiv           struct {
					pixivAuthFields `yaml:",inline"`
					Work            pixivAuthFields `json:"work" yaml:"work"`
					Artworks        pixivAuthFields `json:"artworks" yaml:"artworks"`
					Search          pixivAuthFields `json:"search" yaml:"search"`
				} `json:"pixiv" yaml:"pixiv"`
			} `json:"extractor" yaml:"extractor"`
		}
		switch strings.ToLower(filepath.Ext(in.ConfigFile)) {
		case ".toml":
			// Use the same ordinary credential-table syntax as Danbooru.
			var tables map[string]any
			tables, err = danbooruReadTOML(string(data))
			if err == nil {
				data, err = json.Marshal(tables)
				if err == nil {
					err = json.Unmarshal(data, &root)
				}
			}
		case ".yaml", ".yml":
			err = yaml.Unmarshal(data, &root)
		default:
			err = json.Unmarshal(data, &root)
		}
		if err != nil {
			return cfg, pixivErrConfig
		}
		specific := root.Extractor.Pixiv.Work
		switch kind {
		case "artist":
			specific = root.Extractor.Pixiv.Artworks
		case "search":
			specific = root.Extractor.Pixiv.Search
		}
		for _, fields := range []pixivAuthFields{root.Extractor.pixivAuthFields, root.Extractor.Pixiv.pixivAuthFields, specific} {
			for _, field := range []struct{ dst, src *string }{
				{&cfg.username, fields.Username}, {&cfg.refresh, fields.Refresh},
				{&cfg.clientID, fields.ClientID}, {&cfg.clientSecret, fields.ClientSecret},
			} {
				if field.src != nil {
					*field.dst = *field.src
				}
			}
		}
	}
	if in.CredentialsRef != "" {
		// Match the gallery runner's reference-to-credential mapping; its
		// username selects the cache row, not a password grant.
		key := strings.Map(func(ch rune) rune {
			switch {
			case ch >= 'a' && ch <= 'z':
				return ch - 'a' + 'A'
			case ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9':
				return ch
			default:
				return '_'
			}
		}, in.CredentialsRef)
		prefix := "GDL_CREDENTIAL_" + key + "_"
		if username := os.Getenv(prefix + "USERNAME"); username != "" {
			cfg.username = username
		} else if os.Getenv(prefix+"PASSWORD") == "" {
			return cfg, pixivErrConfig
		}
	}
	return cfg, nil
}

func pixivAppHeaders() http.Header {
	return http.Header{
		"App-Os": {"ios"}, "App-Os-Version": {"16.7.2"}, "App-Version": {"7.19.1"},
		"User-Agent": {"PixivIOSApp/7.19.1 (iOS 16.7.2; iPhone12,8)"},
		"Referer":    {pixivAppRoot + "/"},
	}
}

func (p *pixivReader) pixivOAuth(ctx context.Context, config pixivAuthConfig) (string, error) {
	form := url.Values{
		"client_id": {config.clientID}, "client_secret": {config.clientSecret},
		"grant_type": {"refresh_token"}, "refresh_token": {config.refresh}, "get_secure_url": {"1"},
	}
	headers := pixivAppHeaders()
	headers.Set("Content-Type", "application/x-www-form-urlencoded")
	stamp := time.Now().UTC().Format("2006-01-02T15:04:05+00:00")
	hash := md5.Sum([]byte(stamp + pixivClientHashSecret))
	headers.Set("X-Client-Time", stamp)
	headers.Set("X-Client-Hash", hex.EncodeToString(hash[:]))
	var token struct {
		AccessToken string `json:"access_token"`
		Response    struct {
			AccessToken string `json:"access_token"`
		} `json:"response"`
		Error json.RawMessage `json:"error"`
	}
	if err := p.app.JSON(ctx, http.MethodPost, pixivTokenURL, strings.NewReader(form.Encode()), headers, &token); err != nil {
		return "", err
	}
	access := token.AccessToken
	if access == "" {
		access = token.Response.AccessToken
	}
	if len(access) == 0 || len(access) > 4096 || strings.ContainsFunc(access, func(ch rune) bool { return ch <= 0x20 || ch >= 0x7f }) ||
		(len(token.Error) != 0 && string(token.Error) != "null") {
		return "", NewStatusError(http.StatusUnauthorized)
	}
	return access, nil
}

type pixivAppWork struct {
	ID      json.Number `json:"id"`
	Title   string      `json:"title"`
	Type    string      `json:"type"`
	Date    string      `json:"create_date"`
	Pages   int         `json:"page_count"`
	Visible *bool       `json:"visible"`
	User    struct {
		ID   json.Number `json:"id"`
		Name string      `json:"name"`
	} `json:"user"`
	Tags []struct {
		Name string `json:"name"`
	} `json:"tags"`
	Images pixivImageURLs `json:"image_urls"`
	Single struct {
		Original string `json:"original_image_url"`
	} `json:"meta_single_page"`
	Multi []struct {
		Images pixivImageURLs `json:"image_urls"`
	} `json:"meta_pages"`
}

func (p *pixivReader) appItems(ctx context.Context, target pixivTarget, cfg pixivAuthConfig) error {
	var path string
	var query url.Values
	switch target.kind {
	case "work":
		path, query = "/v1/illust/detail", url.Values{"illust_id": {target.id}}
	case "artist":
		path, query = "/v1/user/illusts", url.Values{"user_id": {target.id}}
	case "search":
		path, query = "/v1/search/illust", url.Values{
			"word": target.query["word"], "sort": {"date_desc"}, "search_target": {"partial_match_for_tags"},
		}
	}
	access, err := p.pixivOAuth(ctx, cfg)
	if err != nil {
		return err
	}
	headers := pixivAppHeaders()
	headers.Set("Authorization", "Bearer "+access)
	offset := 0
	for {
		var response struct {
			Work  pixivAppWork    `json:"illust"`
			Works []pixivAppWork  `json:"illusts"`
			Next  string          `json:"next_url"`
			Error json.RawMessage `json:"error"`
		}
		if err := p.app.JSON(ctx, http.MethodGet, pixivAppRoot+path+"?"+query.Encode(), nil, headers, &response); err != nil {
			return err
		}
		if len(response.Error) != 0 && string(response.Error) != "null" {
			return pixivErrResponse
		}
		if target.kind == "work" {
			if response.Work.ID.String() != target.id {
				return pixivErrResponse
			}
			_, err := p.appWork(ctx, response.Work)
			return err
		}
		if response.Works == nil {
			return pixivErrResponse
		}
		for _, work := range response.Works {
			if target.kind == "artist" && work.User.ID.String() != target.id {
				continue
			}
			if stop, err := p.appWork(ctx, work); stop || err != nil {
				return err
			}
		}
		if response.Next == "" {
			return nil
		}
		next, err := url.Parse(response.Next)
		if err != nil || next.Scheme != "https" || next.Host != "app-api.pixiv.net" || next.User != nil ||
			next.Path != path || next.RawPath != "" || next.Fragment != "" {
			return pixivErrResponse
		}
		// Only the server's cursor is used, never a new origin or search/artist.
		n, err := strconv.Atoi(next.Query().Get("offset"))
		if err != nil || n <= offset {
			return pixivErrResponse
		}
		offset = n
		query.Set("offset", strconv.Itoa(n))
	}
}

func (p *pixivReader) appWork(ctx context.Context, work pixivAppWork) (bool, error) {
	id := work.ID.String()
	if !pixivID.MatchString(id) || p.seen[id] {
		return false, nil
	}
	tags := make([]string, 0, len(work.Tags))
	for _, tag := range work.Tags {
		tags = append(tags, tag.Name)
	}
	item := pixivWorkItem(id, work.Title, work.User.Name, work.User.ID.String(), work.Date, tags, work.Pages, work.Type)
	if (work.Visible != nil && !*work.Visible) || pixivLimitURL(work.Single.Original) || pixivLimitURL(work.Images.Large) {
		item.MediaCount = 0
		item.Restricted = true
		return p.emit(ctx, item)
	}
	if work.Type == "ugoira" {
		p.markPixivUgoira(&item)
		return p.emit(ctx, item)
	}
	single := work.Images
	single.Original = work.Single.Original
	first := single
	if len(work.Multi) != 0 {
		first = work.Multi[0].Images
	}
	item.PreviewURL = pixivPreview(id, first)
	if p.input.Mode == "download" {
		if item.MediaCount > 1 && len(work.Multi) != item.MediaCount {
			return false, pixivErrResponse
		}
		if len(work.Multi) == 0 {
			if err := p.addPixivPage(ctx, &item, 1, single); err != nil {
				return false, err
			}
		} else {
			for i, image := range work.Multi {
				if err := p.addPixivPage(ctx, &item, i+1, image.Images); err != nil {
					return false, err
				}
			}
		}
	}
	return p.emit(ctx, item)
}
