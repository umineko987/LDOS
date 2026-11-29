// Package authorization owns local authorization state and login lifecycles.
package authorization

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"ldos/backend/internal/authbrowser"
	"ldos/backend/internal/config"
	"ldos/backend/internal/credentials"
	"ldos/backend/internal/downloads"
	"ldos/backend/internal/pixivauth"
)

type Browser interface {
	Ensure(context.Context, string, string) error
	Unmanaged() bool
	WaitExit(context.Context) error
	Running() bool
	Proxy() string
	Open(context.Context, string) (string, error)
	Cookies(context.Context, string) ([]authbrowser.Cookie, error)
	LoginReady(context.Context, string, string) (bool, error)
	CapturePixiv(context.Context, string, string) (string, error)
	CloseTarget(context.Context, string) error
	Stop() error
	ResetProfile() error
	ProfilePresent() bool
}
type TokenCache interface {
	HasToken(context.Context) (bool, error)
	SaveToken(context.Context, string) error
	Clear(context.Context) error
}
type Error struct{ Code, Message string }

func (e *Error) Error() string           { return e.Message }
func problem(code, message string) error { return &Error{code, message} }

var sites = []string{"danbooru", "twitter", "pixiv", "exhentai", "pawchive"}

func normalize(input string) (string, error) {
	site := strings.ToLower(strings.TrimSpace(input))
	switch site {
	case "x":
		site = "twitter"
	case "eh", "e-hentai":
		site = "exhentai"
	}
	for _, allowed := range sites {
		if site == allowed {
			return site, nil
		}
	}
	return "", problem("unsupported_auth_site", "不支持的授权来源")
}

type session struct {
	id, site, state, message, failure, url string
	created, expires                       time.Time
	cookieCount                            int
	missing                                []string
	flow                                   pixivauth.Flow
	manual                                 bool
	exchanging                             bool
	completeCh                             chan chan error
	cancel                                 context.CancelFunc
	done                                   chan struct{}
	proxy                                  downloads.Environment
}

func (s *session) public() map[string]any {
	result := map[string]any{"session_id": s.id, "state": s.state, "message": s.message, "created_at": timestamp(s.created), "expires_at": timestamp(s.expires), "error": nullable(s.failure)}
	if s.site == "pixiv" {
		browserKind, autoCallback := "project_chrome", !s.manual
		if s.manual {
			browserKind = "external"
		}
		result["authorization_url"], result["browser"], result["profile"], result["automatic_callback"] = nullable(s.url), browserKind, "shared", autoCallback
	} else {
		result["site"], result["cookie_count"], result["recommended_missing"] = s.site, s.cookieCount, append([]string{}, s.missing...)
	}
	return result
}
func timestamp(t time.Time) float64 { return float64(t.UnixNano()) / 1e9 }
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
func active(state string) bool {
	switch state {
	case "starting", "starting_browser", "awaiting_login", "awaiting_code", "exchanging":
		return true
	}
	return false
}

type Service struct {
	ops               sync.Mutex
	mu                sync.Mutex
	ctx               context.Context
	cancel            context.CancelFunc
	settings          config.Auth
	configPath        string
	vault             *credentials.Store
	cache             TokenCache
	browser           Browser
	downloads         *downloads.Store
	sessions          map[string]*session
	activeID          string
	resetting, closed bool
	exchange          func(context.Context, pixivauth.Flow, string, string) (string, error)
	exchangeManual    func(context.Context, pixivauth.Flow, string, string) (string, error)
}

func New(parent context.Context, settings config.Auth, configPath string, vault *credentials.Store, cache TokenCache, browser Browser, downloadSettings *downloads.Store) *Service {
	ctx, cancel := context.WithCancel(parent)
	return &Service{
		ctx: ctx, cancel: cancel, settings: settings, configPath: configPath,
		vault: vault, cache: cache, browser: browser, downloads: downloadSettings,
		sessions: map[string]*session{},
		exchange: func(ctx context.Context, f pixivauth.Flow, callback, proxy string) (string, error) {
			return f.Exchange(ctx, callback, proxy)
		},
		exchangeManual: func(ctx context.Context, f pixivauth.Flow, input, proxy string) (string, error) {
			return f.ExchangeManual(ctx, input, proxy)
		},
	}
}

func (s *Service) resolveLoginProxy(ctx context.Context, id string) (downloads.Environment, error) {
	proxy, err := s.downloads.Resolve(ctx, "authorization:"+id, downloads.Overrides{Token: downloads.Null(), HFMirror: downloads.Null()})
	if errors.Is(err, downloads.ErrProxyUnavailable) {
		return downloads.Environment{}, problem("authorization_proxy_unavailable", "登录与模型下载共用的代理池不可用，请先启动代理池或修改代理设置")
	}
	if err != nil {
		return downloads.Environment{}, problem("authorization_proxy_unavailable", "无法读取登录与模型下载的代理设置")
	}
	if s.legacyProxyNotSelected(ctx, proxy) {
		return downloads.Environment{}, problem("authorization_legacy_proxy_unselected", legacyProxyUnselectedMessage)
	}
	return proxy, nil
}

const legacyProxyUnselectedMessage = "旧版登录代理未沿用。请先在登录与模型下载共用的代理设置中选择并保存模式。"

func (s *Service) Start(ctx context.Context, input string) (map[string]any, error) {
	site, err := normalize(input)
	if err != nil {
		return nil, err
	}
	if site != "twitter" && site != "exhentai" && site != "pixiv" {
		return nil, problem("managed_browser_unsupported", "此来源使用其他授权方式")
	}
	s.ops.Lock()
	defer s.ops.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil || s.activeID != "" || s.resetting {
		s.mu.Unlock()
		return nil, problem("shared_browser_busy", "共享授权浏览器正在执行其他授权或清空操作，请稍候。")
	}
	settings := s.settings
	s.mu.Unlock()
	var flow pixivauth.Flow
	if site == "pixiv" {
		flow, err = pixivauth.NewFlow()
		if err != nil {
			return nil, problem("pixiv_oauth_start_failed", "启动 Pixiv 登录授权失败")
		}
	}
	id := strings.ReplaceAll(uuid.NewString(), "-", "")
	proxy, err := s.resolveLoginProxy(ctx, id)
	if err != nil {
		if errors.Is(err, downloads.ErrProxyUnavailable) {
			return nil, problem("authorization_proxy_unavailable", "登录与模型下载共用的代理池不可用，请先启动代理池或修改代理设置")
		}
		return nil, problem("authorization_proxy_unavailable", "无法读取登录与模型下载的代理设置")
	}
	now := time.Now()
	timeout := time.Duration(settings.BrowserLoginTimeoutSeconds * float64(time.Second))
	if site == "pixiv" {
		timeout = min(timeout, 600*time.Second)
	}
	worker, cancel := context.WithDeadline(s.ctx, now.Add(timeout))
	x := &session{
		id: id, proxy: proxy, site: site, flow: flow,
		state: "starting", message: "正在启动项目专属登录窗口。",
		created: now, expires: now.Add(timeout), missing: []string{},
		completeCh: make(chan chan error, 1), cancel: cancel, done: make(chan struct{}),
	}
	if site == "pixiv" {
		x.url, x.state, x.message, x.expires = flow.AuthorizationURL, "starting_browser", "正在共享授权浏览器中打开 Pixiv。", now.Add(600*time.Second)
	}
	s.mu.Lock()
	s.sessions[site], s.activeID = x, x.id
	initial := x.public()
	s.mu.Unlock()
	go s.monitor(worker, x, settings, flow)
	if site == "pixiv" {
		return initial, nil
	}
	status, err := s.Status(ctx, site)
	return map[string]any{"session": initial, "status": status}, err
}

// StartPixivManual opens a browserless Pixiv PKCE session so the user can sign in
// using their everyday uncontrolled browser and paste the callback URL or code.
func (s *Service) StartPixivManual(ctx context.Context) (map[string]any, error) {
	s.ops.Lock()
	defer s.ops.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil || s.resetting {
		s.mu.Unlock()
		return nil, problem("shared_browser_busy", "授权服务正在忙碌，请稍候。")
	}
	// If another site holds the active browser session, block; if an older Pixiv manual session exists, replace it.
	if s.activeID != "" {
		existing := s.sessions["pixiv"]
		if existing == nil || existing.id != s.activeID || !existing.manual {
			s.mu.Unlock()
			return nil, problem("shared_browser_busy", "共享授权浏览器正在执行其他授权或清空操作，请稍候。")
		}
	}
	s.mu.Unlock()
	_, _ = s.cancelSite("pixiv", "", true)

	flow, err := pixivauth.NewFlow()
	if err != nil {
		return nil, problem("pixiv_oauth_start_failed", "启动 Pixiv 登录授权失败")
	}
	id := strings.ReplaceAll(uuid.NewString(), "-", "")
	proxy, err := s.resolveLoginProxy(ctx, id)
	if err != nil {
		if errors.Is(err, downloads.ErrProxyUnavailable) {
			return nil, problem("authorization_proxy_unavailable", "登录与模型下载共用的代理池不可用，请先启动代理池或修改代理设置")
		}
		return nil, problem("authorization_proxy_unavailable", "无法读取登录与模型下载的代理设置")
	}
	now := time.Now()
	expires := now.Add(600 * time.Second)
	worker, cancel := context.WithDeadline(s.ctx, expires)
	x := &session{
		id: id, proxy: proxy, site: "pixiv", flow: flow, manual: true,
		url: flow.AuthorizationURL, state: "awaiting_code",
		message: "请在日常浏览器中完成 Pixiv 登录并粘贴回调链接或授权码。",
		created: now, expires: expires, missing: []string{},
		cancel: cancel, done: make(chan struct{}),
	}
	s.mu.Lock()
	s.sessions["pixiv"], s.activeID = x, x.id
	public := x.public()
	s.mu.Unlock()
	go s.monitorManualPixiv(worker, x)
	return map[string]any{"session": public, "authorization_url": flow.AuthorizationURL}, nil
}

func (s *Service) monitorManualPixiv(ctx context.Context, x *session) {
	defer func() {
		x.cancel()
		_ = s.downloads.Release(context.Background(), x.proxy)
		s.mu.Lock()
		if s.activeID == x.id {
			s.activeID = ""
		}
		if x.state == "authorized" && s.sessions["pixiv"] == x {
			delete(s.sessions, "pixiv")
		} else if x.state != "cancelled" && x.state != "authorized" && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			x.state, x.failure = "timed_out", "Pixiv 登录授权等待超时，请重新生成登录链接。"
			x.message = x.failure
		}
		s.mu.Unlock()
		close(x.done)
	}()
	<-ctx.Done()
}

func (s *Service) monitor(ctx context.Context, x *session, settings config.Auth, flow pixivauth.Flow) {
	var target string
	proxy := ""
	if x.proxy.Proxy != nil {
		proxy = *x.proxy.Proxy
	}
	defer func() {
		x.cancel()
		cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if target != "" {
			_ = s.browser.CloseTarget(cleanup, target)
		}
		cancel()
		_ = s.browser.Stop()
		_ = s.downloads.Release(context.Background(), x.proxy)
		s.mu.Lock()
		if s.activeID == x.id {
			s.activeID = ""
		}
		if x.site == "pixiv" && x.state == "authorized" && s.sessions[x.site] == x {
			delete(s.sessions, x.site)
		}
		s.mu.Unlock()
		close(x.done)
	}()
	err := s.browser.Ensure(ctx, settings.ChromeExecutable, proxy)
	if err == nil {
		loginURL := "about:blank"
		if x.site != "pixiv" {
			loginURL = authbrowser.Sites[x.site].LoginURL
		}
		target, err = s.browser.Open(ctx, loginURL)
	}
	waitMessage := "请在共享授权浏览器中完成登录。"
	if err == nil && x.site != "pixiv" && s.browser.Unmanaged() {
		waitMessage = "请在打开的窗口中完成登录，随后关闭窗口或点击「已完成登录」。"
	}
	if err == nil && s.transition(ctx, x, "awaiting_login", waitMessage) {
		if x.site == "pixiv" {
			err = s.authorizePixiv(ctx, x, target, proxy, flow)
		} else if s.browser.Unmanaged() {
			err = s.authorizeUnmanagedCookies(ctx, x)
		} else {
			err = s.authorizeCookies(ctx, x, target, settings)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if x.state == "cancelled" || x.state == "authorized" {
		return
	}
	if errors.Is(err, authbrowser.ErrWindowClosed) {
		x.state, x.message = "cancelled", "登录窗口已关闭。"
		return
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		x.state, x.failure = "timed_out", "登录等待超时，请重新打开授权标签页。"
	case ctx.Err() != nil:
		x.state, x.message = "cancelled", "登录窗口已关闭。"
		return
	default:
		x.state, x.failure = "failed", "共享授权浏览器登录失败"
		if x.site == "pixiv" {
			x.failure = "Pixiv 共享浏览器授权失败"
		}
		var controlled *Error
		if errors.As(err, &controlled) {
			x.failure = controlled.Message
		}
	}
	x.message = x.failure
}

func (s *Service) transition(ctx context.Context, x *session, state, message string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil || s.sessions[x.site] != x || x.state == "cancelled" || x.state == "authorized" {
		return false
	}
	x.state, x.message = state, message
	return true
}

func hasRequiredCookies(site string, cookies []authbrowser.Cookie) bool {
	spec, ok := authbrowser.Sites[site]
	if !ok {
		return false
	}
	names := make(map[string]bool, len(cookies))
	for _, c := range cookies {
		names[c.Name] = true
	}
	for _, req := range spec.Required {
		if !names[req] {
			return false
		}
	}
	return true
}

func (s *Service) commitSiteCookies(ctx context.Context, x *session, cookies []authbrowser.Cookie, browserLabel string) (bool, error) {
	spec := authbrowser.Sites[x.site]
	names := map[string]bool{}
	for _, cookie := range cookies {
		names[cookie.Name] = true
	}
	for _, name := range spec.Required {
		if !names[name] {
			return false, nil
		}
	}
	missing := []string{}
	for _, name := range spec.Recommended {
		if !names[name] {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if s.sessions[x.site] != x || x.state == "cancelled" {
		return false, context.Canceled
	}
	err := s.vault.SaveCookies(ctx, x.site, authbrowser.Netscape(cookies), map[string]any{
		"method":              "managed_browser",
		"browser":             browserLabel,
		"updated_at":          timestamp(time.Now()),
		"cookie_count":        len(cookies),
		"recommended_missing": missing,
	})
	if err != nil {
		return false, err
	}
	x.cookieCount, x.missing, x.state, x.message = len(cookies), missing, "authorized", "登录成功，导出凭证已保存。"
	return true, nil
}

func (s *Service) authorizeUnmanagedCookies(ctx context.Context, x *session) error {
	exitCh := make(chan error, 1)
	go func() {
		exitCh <- s.browser.WaitExit(ctx)
	}()

	select {
	case reply := <-x.completeCh:
		checkCtx, cancelCheck := context.WithTimeout(ctx, 5*time.Second)
		preview, previewErr := s.browser.Cookies(checkCtx, x.site)
		cancelCheck()
		if previewErr == nil && !hasRequiredCookies(x.site, preview) {
			reply <- problem("login_incomplete", "尚未检测到完整的登录凭证，请完成登录后再试或使用「导入凭证」。")
			// Keep the browser window open so the user can finish signing in.
			return s.authorizeUnmanagedCookies(ctx, x)
		}
		_ = s.browser.Stop()
		saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cookies, err := s.browser.Cookies(saveCtx, x.site)
		if err == nil {
			var ok bool
			ok, err = s.commitSiteCookies(saveCtx, x, cookies, "firefox_profile")
			if err == nil && !ok {
				err = problem("login_incomplete", "尚未检测到完整的登录凭证，请完成登录后再试或使用「导入凭证」。")
			}
		}
		reply <- err
		return err
	case waitErr := <-exitCh:
		if waitErr != nil {
			return waitErr
		}
		_ = s.browser.Stop()
		if err := ctx.Err(); err != nil {
			return err
		}
		cookies, err := s.browser.Cookies(ctx, x.site)
		if err != nil {
			return err
		}
		ok, err := s.commitSiteCookies(ctx, x, cookies, "firefox_profile")
		if err != nil {
			return err
		}
		if !ok {
			return authbrowser.ErrWindowClosed
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) authorizeCookies(ctx context.Context, x *session, target string, settings config.Auth) error {
	spec := authbrowser.Sites[x.site]
	poll := time.NewTicker(max(100*time.Millisecond, time.Duration(settings.BrowserPollIntervalSeconds*float64(time.Second))))
	defer poll.Stop()
	for {
		cookies, err := s.browser.Cookies(ctx, x.site)
		if err != nil {
			return err
		}
		names := map[string]bool{}
		for _, cookie := range cookies {
			names[cookie.Name] = true
		}
		ready := true
		for _, name := range spec.Required {
			ready = ready && names[name]
		}
		if ready {
			ready, err = s.browser.LoginReady(ctx, x.site, target)
			if err != nil {
				return err
			}
		}
		if ready {
			ok, err := s.commitSiteCookies(ctx, x, cookies, "shared_project_chrome")
			if err != nil || ok {
				return err
			}
		}
		select {
		case reply := <-x.completeCh:
			cookies, err := s.browser.Cookies(ctx, x.site)
			if err == nil {
				var ok bool
				ok, err = s.commitSiteCookies(ctx, x, cookies, "shared_project_chrome")
				if err == nil && !ok {
					err = problem("login_incomplete", "尚未检测到完整的登录凭证，请完成登录后再试或使用「导入凭证」。")
				}
			}
			reply <- err
			if err == nil {
				return nil
			}
		case <-ctx.Done():
			return ctx.Err()
		case <-poll.C:
		}
	}
}

func (s *Service) authorizePixiv(ctx context.Context, x *session, target, proxy string, flow pixivauth.Flow) error {
	callback, err := s.browser.CapturePixiv(ctx, target, flow.AuthorizationURL)
	if err != nil {
		return err
	}
	if !s.transition(ctx, x, "exchanging", "已捕获 Pixiv 回调，正在交换授权码。") {
		return context.Canceled
	}
	exchangeCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	token, err := s.exchange(exchangeCtx, flow, callback, proxy)
	if err != nil {
		return problem("pixiv_oauth_exchange_failed", "Pixiv 授权确认失败")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.sessions[x.site] != x || x.state == "cancelled" {
		return context.Canceled
	}
	if err := s.cache.SaveToken(ctx, token); err != nil {
		return problem("pixiv_oauth_cache_failed", "保存 Pixiv 登录授权失败")
	}
	if err := s.vault.SetMetadata(ctx, "pixiv", map[string]any{"method": "oauth", "updated_at": timestamp(time.Now())}); err != nil {
		return err
	}
	x.state, x.message = "authorized", "Pixiv 登录授权完成。"
	return nil
}

// CompleteLogin settles an active browser cookie login session on user confirmation.
func (s *Service) CompleteLogin(ctx context.Context, input, id string) (map[string]any, error) {
	site, err := normalize(input)
	if err != nil {
		return nil, err
	}
	if site != "twitter" && site != "exhentai" {
		return nil, problem("browser_login_session_not_found", "项目专属浏览器登录会话不存在")
	}
	s.ops.Lock()
	defer s.ops.Unlock()
	s.mu.Lock()
	x := s.sessions[site]
	if x == nil || x.id != id {
		s.mu.Unlock()
		return nil, problem("browser_login_session_not_found", "项目专属浏览器登录会话不存在")
	}
	if x.state == "authorized" {
		s.mu.Unlock()
		return s.LoginSession(ctx, site, id)
	}
	if !active(x.state) {
		s.mu.Unlock()
		return nil, problem("browser_login_session_not_found", "项目专属浏览器登录会话已结束")
	}
	done := x.done
	completeCh := x.completeCh
	s.mu.Unlock()

	reply := make(chan error, 1)
	select {
	case completeCh <- reply:
	case <-done:
		return s.LoginSession(ctx, site, id)
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	var settleErr error
	select {
	case settleErr = <-reply:
	case <-done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if settleErr == nil {
		select {
		case <-done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if settleErr != nil {
		var known *Error
		if errors.As(settleErr, &known) {
			return nil, known
		}
		return nil, problem("authorization_operation_failed", "提取浏览器登录凭证失败")
	}
	return s.LoginSession(ctx, site, id)
}

// ImportCookies validates and saves user-supplied cookies for X or ExHentai without launching a browser.
func (s *Service) ImportCookies(ctx context.Context, input, rawCookies string) (map[string]any, error) {
	site, err := normalize(input)
	if err != nil {
		return nil, err
	}
	if site != "twitter" && site != "exhentai" {
		return nil, problem("managed_browser_unsupported", "此来源不支持导入 Cookie")
	}
	cookies, missing, err := authbrowser.ParseCookiesInput(site, rawCookies, time.Now())
	if err != nil {
		if errors.Is(err, authbrowser.ErrMissingRequired) {
			return nil, problem("invalid_cookie_import", "导入内容缺少必需的登录 Cookie，请确认已在浏览器登录该站点")
		}
		return nil, problem("invalid_cookie_import", "无法解析 Cookie，请粘贴 Netscape cookies.txt、Cookie-Editor JSON 或 Cookie 请求头")
	}
	s.ops.Lock()
	defer s.ops.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	busy := s.closed || s.resetting
	s.mu.Unlock()
	if busy {
		return nil, problem("shared_browser_busy", "共享授权浏览器正在清空或关闭，请稍候。")
	}
	_, _ = s.cancelSite(site, "", true)
	err = s.vault.SaveCookies(ctx, site, authbrowser.Netscape(cookies), map[string]any{
		"method":              "imported",
		"browser":             "external",
		"updated_at":          timestamp(time.Now()),
		"cookie_count":        len(cookies),
		"recommended_missing": missing,
	})
	if err != nil {
		return nil, err
	}
	return s.Status(ctx, site)
}

// ImportPixivToken validates and stores a user-supplied Pixiv OAuth refresh token.
func (s *Service) ImportPixivToken(ctx context.Context, rawToken string) (map[string]any, error) {
	token, err := pixivauth.ValidateRefreshToken(rawToken)
	if err != nil {
		return nil, problem("invalid_pixiv_refresh_token", "Pixiv Refresh Token 格式无效")
	}
	s.ops.Lock()
	defer s.ops.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	busy := s.closed || s.resetting
	s.mu.Unlock()
	if busy {
		return nil, problem("shared_browser_busy", "授权服务正在忙碌，请稍候。")
	}
	_, _ = s.cancelSite("pixiv", "", true)
	if err := s.cache.SaveToken(ctx, token); err != nil {
		return nil, problem("pixiv_oauth_cache_failed", "保存 Pixiv 登录授权失败")
	}
	if err := s.vault.SetMetadata(ctx, "pixiv", map[string]any{"method": "oauth", "updated_at": timestamp(time.Now())}); err != nil {
		return nil, err
	}
	return s.Status(ctx, "pixiv")
}

// CompletePixivOAuth exchanges a pasted Pixiv callback URL or code against the active PKCE session.
func (s *Service) CompletePixivOAuth(ctx context.Context, rawCode string) (map[string]any, error) {
	s.ops.Lock()
	defer s.ops.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	x := s.sessions["pixiv"]
	if x == nil {
		s.mu.Unlock()
		return nil, problem("pixiv_oauth_session_not_found", "Pixiv 登录授权会话不存在")
	}
	if x.state == "timed_out" {
		s.mu.Unlock()
		return nil, problem("pixiv_oauth_session_expired", "Pixiv 登录授权会话已过期")
	}
	if !active(x.state) {
		s.mu.Unlock()
		return nil, problem("pixiv_oauth_session_not_found", "Pixiv 登录授权会话不存在")
	}
	if x.exchanging {
		s.mu.Unlock()
		return nil, problem("pixiv_oauth_exchange_active", "正在交换 Pixiv 授权码，请稍候")
	}
	code, parseErr := pixivauth.ExtractManualCode(rawCode)
	if parseErr != nil {
		s.mu.Unlock()
		return nil, problem("invalid_pixiv_oauth_code", "Pixiv 授权码或回调链接无效")
	}
	prevState := x.state
	x.exchanging = true
	x.state = "exchanging"
	flow := x.flow
	proxy := ""
	if x.proxy.Proxy != nil {
		proxy = *x.proxy.Proxy
	}
	done := x.done
	s.mu.Unlock()

	exchangeCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	token, err := s.exchangeManual(exchangeCtx, flow, code, proxy)
	cancel()
	if err != nil {
		s.mu.Lock()
		x.exchanging = false
		if x.state == "exchanging" {
			x.state = prevState
		}
		s.mu.Unlock()
		return nil, problem("pixiv_oauth_exchange_failed", "Pixiv 授权确认失败")
	}

	s.mu.Lock()
	if s.sessions["pixiv"] != x || x.state == "cancelled" {
		s.mu.Unlock()
		return nil, problem("pixiv_oauth_session_not_found", "Pixiv 登录授权会话已取消")
	}
	if err := s.cache.SaveToken(ctx, token); err != nil {
		x.exchanging = false
		x.state = prevState
		s.mu.Unlock()
		return nil, problem("pixiv_oauth_cache_failed", "保存 Pixiv 登录授权失败")
	}
	if err := s.vault.SetMetadata(ctx, "pixiv", map[string]any{"method": "oauth", "updated_at": timestamp(time.Now())}); err != nil {
		x.exchanging = false
		x.state = prevState
		s.mu.Unlock()
		return nil, err
	}
	x.exchanging = false
	x.state, x.message = "authorized", "Pixiv 登录授权完成。"
	x.cancel()
	s.mu.Unlock()

	<-done
	return s.Status(ctx, "pixiv")
}

// cancelSite is called with ops held. Waiting outside mu allows the monitor to
// drain browser/network work before clear or profile replacement can proceed.
func (s *Service) cancelSite(site, id string, remove bool) (*session, error) {
	s.mu.Lock()
	x := s.sessions[site]
	if id != "" && (x == nil || x.id != id) {
		s.mu.Unlock()
		return nil, problem("browser_login_session_not_found", "项目专属浏览器登录会话不存在")
	}
	if x != nil {
		x.state, x.message = "cancelled", "登录窗口已关闭。"
		x.cancel()
		if remove {
			delete(s.sessions, site)
		}
	}
	s.mu.Unlock()
	if x != nil {
		<-x.done
	}
	return x, nil
}
func (s *Service) LoginSession(ctx context.Context, input, id string) (map[string]any, error) {
	site, err := normalize(input)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	x := s.sessions[site]
	if x == nil || x.id != id || site == "pixiv" {
		s.mu.Unlock()
		return nil, problem("browser_login_session_not_found", "项目专属浏览器登录会话不存在")
	}
	public := x.public()
	s.mu.Unlock()
	status, err := s.Status(ctx, site)
	return map[string]any{"session": public, "status": status}, err
}
func (s *Service) CancelLogin(ctx context.Context, input, id string) (map[string]any, error) {
	site, err := normalize(input)
	if err != nil {
		return nil, err
	}
	s.ops.Lock()
	defer s.ops.Unlock()
	if site == "pixiv" {
		return nil, problem("browser_login_session_not_found", "项目专属浏览器登录会话不存在")
	}
	if _, err := s.cancelSite(site, id, false); err != nil {
		return nil, err
	}
	return s.LoginSession(ctx, site, id)
}
func (s *Service) CancelPixiv(ctx context.Context) (map[string]any, error) {
	s.ops.Lock()
	defer s.ops.Unlock()
	_, _ = s.cancelSite("pixiv", "", true)
	return s.Status(ctx, "pixiv")
}
func (s *Service) Clear(ctx context.Context, input string) (map[string]any, error) {
	site, err := normalize(input)
	if err != nil {
		return nil, err
	}
	s.ops.Lock()
	defer s.ops.Unlock()
	_, _ = s.cancelSite(site, "", true)
	if site == "pixiv" {
		if err := s.cache.Clear(ctx); err != nil {
			return nil, problem("auth_cache_clear_failed", "清除 Pixiv 授权缓存失败")
		}
	}
	if err := s.vault.Clear(ctx, site); err != nil {
		return nil, err
	}
	return s.Status(ctx, site)
}
func (s *Service) ResetProfile(ctx context.Context) (map[string]any, error) {
	s.ops.Lock()
	defer s.ops.Unlock()
	s.mu.Lock()
	s.resetting = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.resetting = false; s.mu.Unlock() }()
	for _, site := range sites {
		_, _ = s.cancelSite(site, "", true)
	}
	if err := s.browser.ResetProfile(); err != nil {
		return nil, problem("invalid_browser_profile_path", "共享授权浏览器目录安全校验失败")
	}
	s.mu.Lock()
	s.resetting = false
	s.mu.Unlock()
	auth, err := s.Statuses(ctx)
	return map[string]any{"browser_profile": s.ProfileStatus(), "auth": auth}, err
}
func (s *Service) Stop() error {
	s.ops.Lock()
	defer s.ops.Unlock()
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	for _, site := range sites {
		_, _ = s.cancelSite(site, "", true)
	}
	return s.browser.Stop()
}
