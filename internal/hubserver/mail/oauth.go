package mail

import (
	"context"
	"crypto/subtle"
	"errors"
	stdhtml "html"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// OAuthFlow tracks an in-progress local PKCE loopback OAuth handshake.
type OAuthFlow struct {
	mu      sync.Mutex
	ID      string
	Status  string
	Error   string
	Account AccountView
	server  *http.Server
}

func (f *OAuthFlow) set(status, message string, account AccountView) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Status, f.Error, f.Account = status, message, account
}

// Snapshot returns the JSON-serializable state of the OAuth flow.
func (f *OAuthFlow) Snapshot() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return map[string]any{
		"id": f.ID, "status": f.Status, "error": f.Error, "account": f.Account,
	}
}

// SaveOAuthConfig validates and seals Desktop Google OAuth client JSON.
func (s *Service) SaveOAuthConfig(credentials string) error {
	client, err := ParseOAuthCredentials([]byte(credentials))
	if err != nil {
		return err
	}
	return s.SaveOAuthClient(client)
}

// OpenConsole opens the requested Google Cloud Console helper page in the browser.
func (s *Service) OpenConsole(page string) error {
	urls := map[string]string{
		"credentials": "https://console.cloud.google.com/apis/credentials",
		"consent":     "https://console.cloud.google.com/apis/credentials/consent",
		"gmail":       "https://console.cloud.google.com/apis/library/gmail.googleapis.com",
	}
	address := urls[strings.TrimSpace(page)]
	if address == "" {
		return errors.New("未知的 Google Cloud 页面")
	}
	if s.openBrowser == nil {
		return errors.New("未配置系统浏览器打开器")
	}
	return s.openBrowser(address)
}

// StartOAuth starts a local loopback callback server and returns the PKCE auth URL.
func (s *Service) StartOAuth() (map[string]any, error) {
	client, err := s.LoadOAuthClient()
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	redirectURL := "http://" + listener.Addr().String() + "/oauth2/callback"
	config := &oauth2.Config{
		ClientID: client.ClientID, ClientSecret: client.ClientSecret,
		Endpoint: google.Endpoint, RedirectURL: redirectURL,
		Scopes: []string{GmailReadScope},
	}
	state, verifier := randomToken(), oauth2.GenerateVerifier()
	flowID := randomToken()
	flow := &OAuthFlow{ID: flowID, Status: "pending"}
	mux := http.NewServeMux()
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	flow.server = server
	mux.HandleFunc("/oauth2/callback", func(callback http.ResponseWriter, request *http.Request) {
		defer func() { go func() { time.Sleep(250 * time.Millisecond); _ = server.Shutdown(context.Background()) }() }()
		if subtle.ConstantTimeCompare([]byte(request.URL.Query().Get("state")), []byte(state)) != 1 {
			flow.set("error", "Google 回调状态无效", AccountView{})
			oauthPage(callback, false, "授权状态无效，请返回 Cage 重试。")
			return
		}
		if message := request.URL.Query().Get("error"); message != "" {
			flow.set("error", "Google 授权被取消或拒绝："+message, AccountView{})
			oauthPage(callback, false, "Google 授权未完成，可以关闭此窗口。")
			return
		}
		code := request.URL.Query().Get("code")
		if code == "" {
			flow.set("error", "Google 没有返回授权码", AccountView{})
			oauthPage(callback, false, "Google 没有返回授权码。")
			return
		}
		ctx, cancel := context.WithTimeout(request.Context(), 45*time.Second)
		defer cancel()
		token, err := config.Exchange(ctx, code, oauth2.VerifierOption(verifier))
		if err != nil {
			flow.set("error", errorMessage(err), AccountView{})
			oauthPage(callback, false, "Google 授权码交换失败，请返回 Cage 重试。")
			return
		}
		account, err := s.completeOAuth(ctx, config, token)
		if err != nil {
			flow.set("error", errorMessage(err), AccountView{})
			oauthPage(callback, false, "无法读取 Gmail 账户信息，请返回 Cage 重试。")
			return
		}
		flow.set("success", "", account.View())
		oauthPage(callback, true, "Gmail 授权完成，可以关闭此窗口。")
	})
	s.oauthMu.Lock()
	if s.oauthFlows == nil {
		s.oauthFlows = map[string]*OAuthFlow{}
	}
	s.oauthFlows[flowID] = flow
	s.oauthMu.Unlock()
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			flow.set("error", err.Error(), AccountView{})
		}
	}()
	time.AfterFunc(10*time.Minute, func() {
		flow.mu.Lock()
		pending := flow.Status == "pending"
		flow.mu.Unlock()
		if pending {
			flow.set("error", "等待 Google 授权超时", AccountView{})
			_ = server.Close()
		}
	})
	authURL := config.AuthCodeURL(state,
		oauth2.AccessTypeOffline,
		oauth2.S256ChallengeOption(verifier),
		oauth2.SetAuthURLParam("prompt", "consent"),
	)
	opened := false
	if s.openBrowser != nil {
		opened = s.openBrowser(authURL) == nil
	}
	return map[string]any{"id": flowID, "url": authURL, "opened": opened}, nil
}

// OAuthStatus returns the snapshot of an active or recently finished flow.
func (s *Service) OAuthStatus(flowID string) (map[string]any, bool) {
	id := strings.TrimSpace(flowID)
	s.oauthMu.Lock()
	flow := s.oauthFlows[id]
	s.oauthMu.Unlock()
	if flow == nil {
		return nil, false
	}
	return flow.Snapshot(), true
}

// CancelOAuth shuts down a pending OAuth callback listener and marks it canceled.
func (s *Service) CancelOAuth(flowID string) {
	id := strings.TrimSpace(flowID)
	s.oauthMu.Lock()
	flow := s.oauthFlows[id]
	if flow != nil {
		delete(s.oauthFlows, id)
	}
	s.oauthMu.Unlock()
	if flow == nil {
		return
	}
	flow.set("error", "已取消 Google 授权", AccountView{})
	_ = flow.server.Close()
}

func (s *Service) completeOAuth(ctx context.Context, config *oauth2.Config, token *oauth2.Token) (Account, error) {
	client := config.Client(ctx, token)
	var profile struct {
		EmailAddress string `json:"emailAddress"`
	}
	if err := gmailGetJSON(ctx, client, "/users/me/profile", &profile); err != nil {
		return Account{}, err
	}
	email := strings.ToLower(strings.TrimSpace(profile.EmailAddress))
	if email == "" {
		return Account{}, errors.New("Gmail 没有返回账户地址")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	store, err := s.LoadStore()
	if err != nil {
		return Account{}, err
	}
	now := time.Now().UTC()
	var result Account
	found := false
	for i := range store.Accounts {
		if store.Accounts[i].Provider != "gmail" || !strings.EqualFold(store.Accounts[i].Email, email) {
			continue
		}
		result = store.Accounts[i]
		if token.RefreshToken == "" && result.RefreshToken == "" {
			return Account{}, errors.New("Google 没有返回长期授权，请重新授权")
		}
		if token.RefreshToken != "" {
			result.RefreshToken = token.RefreshToken
		}
		result.Auth = "oauth"
		result.AccessToken = token.AccessToken
		result.TokenExpiry = token.Expiry
		result.Scope = tokenScopes(token)
		result.LastLogin = now
		result.LastError = ""
		store.Accounts[i] = result
		found = true
		break
	}
	if !found {
		if token.RefreshToken == "" {
			return Account{}, errors.New("Google 没有返回长期授权，请重新授权")
		}
		result = Account{
			ID: AccountID(email), Provider: "gmail", Email: email, Auth: "oauth",
			RefreshToken: token.RefreshToken, AccessToken: token.AccessToken,
			TokenExpiry: token.Expiry, Scope: tokenScopes(token), Created: now, LastLogin: now,
		}
		store.Accounts = append(store.Accounts, result)
	}
	if err := s.SaveStore(store); err != nil {
		return Account{}, err
	}
	return result, nil
}

func tokenScopes(token *oauth2.Token) string {
	if raw := token.Extra("scope"); raw != nil {
		if value, ok := raw.(string); ok {
			return value
		}
	}
	return GmailReadScope
}

func oauthPage(w http.ResponseWriter, success bool, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	color := "#2f7d4a"
	if !success {
		color = "#b33a3a"
	}
	_, _ = io.WriteString(w, `<!doctype html><html><head><meta charset="utf-8"><title>Cage Gmail</title>
<style>body{font:16px system-ui,sans-serif;background:#f7f7f5;color:#222;display:grid;place-items:center;height:100vh;margin:0}main{max-width:480px;padding:32px;border:1px solid #ddd;border-radius:16px;background:white;text-align:center}h1{color:`+color+`;font-size:22px}p{line-height:1.6}</style>
</head><body><main><h1>`+stdhtml.EscapeString(message)+`</h1><p>Cage 只在授权成功后关闭此窗口。</p></main>`)
	if success {
		_, _ = io.WriteString(w, `<script>setTimeout(()=>window.close(),1200)</script>`)
	}
	_, _ = io.WriteString(w, `</body></html>`)
}

func errorMessage(err error) string {
	message := strings.TrimSpace(err.Error())
	if message == "" {
		return "Gmail 授权失败"
	}
	return message
}
