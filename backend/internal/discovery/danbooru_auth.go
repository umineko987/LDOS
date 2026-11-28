package discovery

import (
	"context"
	"net/http"

	"ldos/backend/internal/nativesites"
)

type danbooruHeadersKey struct{}

func danbooruRequestHeaders(ctx context.Context) http.Header {
	headers, _ := ctx.Value(danbooruHeadersKey{}).(http.Header)
	return headers
}

func (a *DanbooruAdapter) danAuthContext(ctx context.Context, request Request, target string) (context.Context, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	headers, err := nativesites.DanbooruHeaders(nativesites.Input{Site: "danbooru", URL: target, ConfigFile: request.ConfigFile, CookiesFile: request.CookiesFile, CredentialsRef: request.CredentialsRef})
	if err != nil {
		return nil, &Error{Code: "danbooru_auth_unavailable", Message: "无法解析 Danbooru 凭据，请检查用户名、API key 或 Cookie"}
	}
	return context.WithValue(ctx, danbooruHeadersKey{}, headers), nil
}
