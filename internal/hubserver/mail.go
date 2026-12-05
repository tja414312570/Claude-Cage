package hubserver

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	stdhtml "html"
	"io"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

const (
	mailAccountsFile = "mail.json"
	mailOAuthFile    = "google-oauth.json"
	gmailAPIBase     = "https://gmail.googleapis.com/gmail/v1"
	gmailReadScope   = "https://www.googleapis.com/auth/gmail.readonly"
)

type mailStore struct {
	Version  int           `json:"version"`
	Accounts []mailAccount `json:"accounts"`
}

type mailAccount struct {
	ID           string    `json:"id"`
	Provider     string    `json:"provider"`
	Email        string    `json:"email"`
	Auth         string    `json:"auth"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	AccessToken  string    `json:"access_token,omitempty"`
	TokenExpiry  time.Time `json:"token_expiry,omitempty"`
	Scope        string    `json:"scope,omitempty"`
	Created      time.Time `json:"created"`
	LastLogin    time.Time `json:"last_login,omitempty"`
	LastError    string    `json:"last_error,omitempty"`
}

type mailAccountView struct {
	ID         string    `json:"id"`
	Provider   string    `json:"provider"`
	Email      string    `json:"email"`
	Authorized bool      `json:"authorized"`
	Created    time.Time `json:"created"`
	LastLogin  time.Time `json:"last_login,omitempty"`
	LastError  string    `json:"last_error,omitempty"`
}

type googleOAuthClient struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	Source       string `json:"-"`
}

type mailOAuthFlow struct {
	mu      sync.Mutex
	ID      string
	Status  string
	Error   string
	Account mailAccountView
	server  *http.Server
}

func (f *mailOAuthFlow) set(status, message string, account mailAccountView) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Status, f.Error, f.Account = status, message, account
}

func (f *mailOAuthFlow) snapshot() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return map[string]any{
		"id": f.ID, "status": f.Status, "error": f.Error, "account": f.Account,
	}
}

type mailMessageView struct {
	ID      string    `json:"id"`
	Subject string    `json:"subject"`
	From    string    `json:"from"`
	To      string    `json:"to,omitempty"`
	Date    time.Time `json:"date,omitempty"`
	Unread  bool      `json:"unread"`
	Size    int64     `json:"size"`
	Folder  string    `json:"folder"`
	Account string    `json:"account"`
	Snippet string    `json:"snippet,omitempty"`
}

type mailMessageDetail struct {
	mailMessageView
	Body        string   `json:"body"`
	HTML        string   `json:"html,omitempty"`
	Attachments []string `json:"attachments"`
	Truncated   bool     `json:"truncated"`
}

type gmailHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type gmailBody struct {
	Data         string `json:"data"`
	Size         int    `json:"size"`
	AttachmentID string `json:"attachmentId"`
}

type gmailPayload struct {
	MIMEType string         `json:"mimeType"`
	Filename string         `json:"filename"`
	Headers  []gmailHeader  `json:"headers"`
	Body     gmailBody      `json:"body"`
	Parts    []gmailPayload `json:"parts"`
}

type gmailMessage struct {
	ID           string        `json:"id"`
	ThreadID     string        `json:"threadId"`
	Snippet      string        `json:"snippet"`
	InternalDate string        `json:"internalDate"`
	LabelIDs     []string      `json:"labelIds"`
	SizeEstimate int64         `json:"sizeEstimate"`
	Payload      *gmailPayload `json:"payload"`
}

func (s *Server) mailStorePath() string { return filepath.Join(Dir(s.Root), mailAccountsFile) }
func (s *Server) mailOAuthPath() string { return filepath.Join(Dir(s.Root), mailOAuthFile) }

func (s *Server) loadMailStore() (mailStore, error) {
	store := mailStore{Version: 2, Accounts: []mailAccount{}}
	data, err := os.ReadFile(s.mailStorePath())
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return store, err
	}
	if len(data) > 1<<20 || json.Unmarshal(data, &store) != nil {
		return mailStore{}, errors.New("邮箱账户文件无效")
	}
	if store.Accounts == nil {
		store.Accounts = []mailAccount{}
	}
	return store, nil
}

func (s *Server) saveMailStore(store mailStore) error {
	store.Version = 2
	if store.Accounts == nil {
		store.Accounts = []mailAccount{}
	}
	data, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	return managedproxy.Write(s.mailStorePath(), append(data, '\n'))
}

func mailAccountID(email string) string {
	sum := sha256.Sum256([]byte("gmail\x00" + strings.ToLower(email)))
	return hex.EncodeToString(sum[:6])
}

func (a mailAccount) view() mailAccountView {
	return mailAccountView{
		ID: a.ID, Provider: a.Provider, Email: a.Email,
		Authorized: a.Auth == "oauth" && a.RefreshToken != "",
		Created:    a.Created, LastLogin: a.LastLogin, LastError: a.LastError,
	}
}

func parseGoogleOAuthCredentials(data []byte) (googleOAuthClient, error) {
	var wrapper struct {
		Installed *struct {
			ClientID     string `json:"client_id"`
			ClientSecret string `json:"client_secret"`
		} `json:"installed"`
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	}
	if len(data) > 64<<10 || json.Unmarshal(data, &wrapper) != nil {
		return googleOAuthClient{}, errors.New("Google OAuth 客户端 JSON 无效")
	}
	client := googleOAuthClient{ClientID: strings.TrimSpace(wrapper.ClientID), ClientSecret: strings.TrimSpace(wrapper.ClientSecret)}
	if wrapper.Installed != nil {
		client.ClientID = strings.TrimSpace(wrapper.Installed.ClientID)
		client.ClientSecret = strings.TrimSpace(wrapper.Installed.ClientSecret)
	}
	if client.ClientID == "" || client.ClientSecret == "" {
		return googleOAuthClient{}, errors.New("请在 Google Cloud 创建“桌面应用”OAuth 客户端并导入下载的 JSON")
	}
	return client, nil
}

func (s *Server) googleOAuthClient() (googleOAuthClient, error) {
	if clientID := strings.TrimSpace(os.Getenv("CAGE_GOOGLE_CLIENT_ID")); clientID != "" {
		secret := strings.TrimSpace(os.Getenv("CAGE_GOOGLE_CLIENT_SECRET"))
		if secret == "" {
			return googleOAuthClient{}, errors.New("缺少 CAGE_GOOGLE_CLIENT_SECRET")
		}
		return googleOAuthClient{ClientID: clientID, ClientSecret: secret, Source: "environment"}, nil
	}
	data, err := os.ReadFile(s.mailOAuthPath())
	if errors.Is(err, os.ErrNotExist) {
		return googleOAuthClient{}, errors.New("尚未配置 Google OAuth 客户端")
	}
	if err != nil {
		return googleOAuthClient{}, err
	}
	client, err := parseGoogleOAuthCredentials(data)
	if err != nil {
		return googleOAuthClient{}, err
	}
	client.Source = "file"
	return client, nil
}

func (s *Server) saveGoogleOAuthClient(client googleOAuthClient) error {
	if client.ClientID == "" || client.ClientSecret == "" {
		return errors.New("Google OAuth 客户端配置不完整")
	}
	data, err := json.MarshalIndent(map[string]string{
		"client_id": client.ClientID, "client_secret": client.ClientSecret,
	}, "", "  ")
	if err != nil {
		return err
	}
	return managedproxy.Write(s.mailOAuthPath(), append(data, '\n'))
}

func (s *Server) mailStatus(w http.ResponseWriter, r *http.Request) {
	s.mailMu.Lock()
	defer s.mailMu.Unlock()
	store, err := s.loadMailStore()
	if err != nil {
		requestError(w, err)
		return
	}
	accounts := make([]mailAccountView, 0, len(store.Accounts))
	for _, account := range store.Accounts {
		accounts = append(accounts, account.view())
	}
	oauth := map[string]any{"configured": false}
	if client, err := s.googleOAuthClient(); err == nil {
		oauth["configured"] = true
		oauth["source"] = client.Source
	} else if !strings.Contains(err.Error(), "尚未配置") {
		oauth["error"] = err.Error()
	}
	jsonReply(w, map[string]any{
		"accounts":  accounts,
		"oauth":     oauth,
		"provider":  map[string]any{"id": "gmail", "name": "Gmail", "scope": gmailReadScope},
		"plaintext": true,
	})
}

func (s *Server) mailAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action string `json:"action"`
		ID     string `json:"id"`
	}
	if !readJSON(w, r, &in, 16<<10) {
		return
	}
	if in.Action != "delete" {
		requestError(w, errors.New("不支持的邮箱操作"))
		return
	}
	s.mailMu.Lock()
	defer s.mailMu.Unlock()
	store, err := s.loadMailStore()
	if err != nil {
		requestError(w, err)
		return
	}
	kept := store.Accounts[:0]
	found := false
	for _, account := range store.Accounts {
		if account.ID == in.ID {
			found = true
			continue
		}
		kept = append(kept, account)
	}
	if !found {
		http.Error(w, "邮箱账户不存在，请刷新", http.StatusNotFound)
		return
	}
	store.Accounts = kept
	if err := s.saveMailStore(store); err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]bool{"ok": true})
}

func (s *Server) mailOAuthConfig(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action      string `json:"action"`
		Credentials string `json:"credentials"`
	}
	if !readJSON(w, r, &in, 96<<10) {
		return
	}
	if in.Action != "save" {
		requestError(w, errors.New("不支持的 OAuth 配置操作"))
		return
	}
	client, err := parseGoogleOAuthCredentials([]byte(in.Credentials))
	if err != nil {
		requestError(w, err)
		return
	}
	if err := s.saveGoogleOAuthClient(client); err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"ok": true, "configured": true})
}

func (s *Server) mailOAuthConsole(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Page string `json:"page"`
	}
	if !readJSON(w, r, &in, 4<<10) {
		return
	}
	urls := map[string]string{
		"credentials": "https://console.cloud.google.com/apis/credentials",
		"consent":     "https://console.cloud.google.com/apis/credentials/consent",
		"gmail":       "https://console.cloud.google.com/apis/library/gmail.googleapis.com",
	}
	address := urls[strings.TrimSpace(in.Page)]
	if address == "" {
		requestError(w, errors.New("未知的 Google Cloud 页面"))
		return
	}
	open := s.OpenBrowser
	if open == nil {
		open = openSystemBrowser
	}
	if err := open(address); err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"ok": true, "opened": true})
}

func (s *Server) mailOAuthStart(w http.ResponseWriter, r *http.Request) {
	client, err := s.googleOAuthClient()
	if err != nil {
		requestError(w, err)
		return
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		requestError(w, err)
		return
	}
	redirectURL := "http://" + listener.Addr().String() + "/oauth2/callback"
	config := &oauth2.Config{
		ClientID: client.ClientID, ClientSecret: client.ClientSecret,
		Endpoint: google.Endpoint, RedirectURL: redirectURL,
		Scopes: []string{gmailReadScope},
	}
	state, verifier := randomToken(), oauth2.GenerateVerifier()
	flowID := randomToken()
	flow := &mailOAuthFlow{ID: flowID, Status: "pending"}
	mux := http.NewServeMux()
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	flow.server = server
	mux.HandleFunc("/oauth2/callback", func(callback http.ResponseWriter, request *http.Request) {
		defer func() { go func() { time.Sleep(250 * time.Millisecond); _ = server.Shutdown(context.Background()) }() }()
		if subtle.ConstantTimeCompare([]byte(request.URL.Query().Get("state")), []byte(state)) != 1 {
			flow.set("error", "Google 回调状态无效", mailAccountView{})
			oauthPage(callback, false, "授权状态无效，请返回 Cage 重试。")
			return
		}
		if message := request.URL.Query().Get("error"); message != "" {
			flow.set("error", "Google 授权被取消或拒绝："+message, mailAccountView{})
			oauthPage(callback, false, "Google 授权未完成，可以关闭此窗口。")
			return
		}
		code := request.URL.Query().Get("code")
		if code == "" {
			flow.set("error", "Google 没有返回授权码", mailAccountView{})
			oauthPage(callback, false, "Google 没有返回授权码。")
			return
		}
		ctx, cancel := context.WithTimeout(request.Context(), 45*time.Second)
		defer cancel()
		token, err := config.Exchange(ctx, code, oauth2.VerifierOption(verifier))
		if err != nil {
			flow.set("error", mailErrorMessage(err), mailAccountView{})
			oauthPage(callback, false, "Google 授权码交换失败，请返回 Cage 重试。")
			return
		}
		account, err := s.completeMailOAuth(ctx, config, token)
		if err != nil {
			flow.set("error", mailErrorMessage(err), mailAccountView{})
			oauthPage(callback, false, "无法读取 Gmail 账户信息，请返回 Cage 重试。")
			return
		}
		flow.set("success", "", account.view())
		oauthPage(callback, true, "Gmail 授权完成，可以关闭此窗口。")
	})
	s.mailOAuthMu.Lock()
	if s.mailOAuthFlows == nil {
		s.mailOAuthFlows = map[string]*mailOAuthFlow{}
	}
	s.mailOAuthFlows[flowID] = flow
	s.mailOAuthMu.Unlock()
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			flow.set("error", err.Error(), mailAccountView{})
		}
	}()
	time.AfterFunc(10*time.Minute, func() {
		flow.mu.Lock()
		pending := flow.Status == "pending"
		flow.mu.Unlock()
		if pending {
			flow.set("error", "等待 Google 授权超时", mailAccountView{})
			_ = server.Close()
		}
	})
	authURL := config.AuthCodeURL(state,
		oauth2.AccessTypeOffline,
		oauth2.S256ChallengeOption(verifier),
		oauth2.SetAuthURLParam("prompt", "consent"),
	)
	open := s.OpenBrowser
	if open == nil {
		open = openSystemBrowser
	}
	jsonReply(w, map[string]any{"id": flowID, "url": authURL, "opened": open(authURL) == nil})
}

func (s *Server) mailOAuthStatus(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("flow"))
	s.mailOAuthMu.Lock()
	flow := s.mailOAuthFlows[id]
	s.mailOAuthMu.Unlock()
	if flow == nil {
		http.Error(w, "OAuth 流程不存在或已过期", http.StatusNotFound)
		return
	}
	jsonReply(w, flow.snapshot())
}

func (s *Server) mailOAuthCancel(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Flow string `json:"flow"`
	}
	if !readJSON(w, r, &in, 4<<10) {
		return
	}
	id := strings.TrimSpace(in.Flow)
	s.mailOAuthMu.Lock()
	flow := s.mailOAuthFlows[id]
	if flow != nil {
		delete(s.mailOAuthFlows, id)
	}
	s.mailOAuthMu.Unlock()
	if flow == nil {
		jsonReply(w, map[string]bool{"ok": true})
		return
	}
	flow.set("error", "已取消 Google 授权", mailAccountView{})
	_ = flow.server.Close()
	jsonReply(w, map[string]bool{"ok": true})
}

func (s *Server) completeMailOAuth(ctx context.Context, config *oauth2.Config, token *oauth2.Token) (mailAccount, error) {
	client := config.Client(ctx, token)
	var profile struct {
		EmailAddress string `json:"emailAddress"`
	}
	if err := gmailGetJSON(ctx, client, "/users/me/profile", &profile); err != nil {
		return mailAccount{}, err
	}
	email := strings.ToLower(strings.TrimSpace(profile.EmailAddress))
	if email == "" {
		return mailAccount{}, errors.New("Gmail 没有返回账户地址")
	}
	s.mailMu.Lock()
	defer s.mailMu.Unlock()
	store, err := s.loadMailStore()
	if err != nil {
		return mailAccount{}, err
	}
	now := time.Now().UTC()
	var result mailAccount
	found := false
	for i := range store.Accounts {
		if store.Accounts[i].Provider != "gmail" || !strings.EqualFold(store.Accounts[i].Email, email) {
			continue
		}
		result = store.Accounts[i]
		if token.RefreshToken == "" && result.RefreshToken == "" {
			return mailAccount{}, errors.New("Google 没有返回长期授权，请重新授权")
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
			return mailAccount{}, errors.New("Google 没有返回长期授权，请重新授权")
		}
		result = mailAccount{
			ID: mailAccountID(email), Provider: "gmail", Email: email, Auth: "oauth",
			RefreshToken: token.RefreshToken, AccessToken: token.AccessToken,
			TokenExpiry: token.Expiry, Scope: tokenScopes(token), Created: now, LastLogin: now,
		}
		store.Accounts = append(store.Accounts, result)
	}
	if err := s.saveMailStore(store); err != nil {
		return mailAccount{}, err
	}
	return result, nil
}

func tokenScopes(token *oauth2.Token) string {
	if raw := token.Extra("scope"); raw != nil {
		if value, ok := raw.(string); ok {
			return value
		}
	}
	return gmailReadScope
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

func mailErrorMessage(err error) string {
	message := strings.TrimSpace(err.Error())
	if message == "" {
		return "Gmail 授权失败"
	}
	return message
}

func (s *Server) mailAccount(id string) (mailAccount, error) {
	store, err := s.loadMailStore()
	if err != nil {
		return mailAccount{}, err
	}
	for _, account := range store.Accounts {
		if account.ID == id {
			if account.Auth != "oauth" || account.RefreshToken == "" {
				return mailAccount{}, errors.New("这个邮箱需要重新完成 Google 授权")
			}
			return account, nil
		}
	}
	return mailAccount{}, errors.New("邮箱账户不存在，请刷新")
}

func (s *Server) noteMailError(account mailAccount, err error) {
	s.mailMu.Lock()
	defer s.mailMu.Unlock()
	store, loadErr := s.loadMailStore()
	if loadErr != nil {
		return
	}
	for i := range store.Accounts {
		if store.Accounts[i].ID != account.ID {
			continue
		}
		store.Accounts[i].LastError = mailErrorMessage(err)
		_ = s.saveMailStore(store)
		return
	}
}

func (s *Server) persistMailToken(accountID string, token *oauth2.Token) {
	s.mailMu.Lock()
	defer s.mailMu.Unlock()
	store, err := s.loadMailStore()
	if err != nil {
		return
	}
	for i := range store.Accounts {
		if store.Accounts[i].ID != accountID {
			continue
		}
		store.Accounts[i].AccessToken = token.AccessToken
		store.Accounts[i].TokenExpiry = token.Expiry
		if token.RefreshToken != "" {
			store.Accounts[i].RefreshToken = token.RefreshToken
		}
		_ = s.saveMailStore(store)
		return
	}
}

type gmailSession struct {
	account mailAccount
	client  *http.Client
	source  oauth2.TokenSource
}

func (s *Server) openGmail(ctx context.Context, accountID string) (*gmailSession, error) {
	account, err := s.mailAccount(accountID)
	if err != nil {
		return nil, err
	}
	clientConfig, err := s.googleOAuthClient()
	if err != nil {
		return nil, err
	}
	config := &oauth2.Config{
		ClientID: clientConfig.ClientID, ClientSecret: clientConfig.ClientSecret,
		Endpoint: google.Endpoint, Scopes: []string{gmailReadScope},
	}
	token := &oauth2.Token{
		AccessToken: account.AccessToken, RefreshToken: account.RefreshToken,
		Expiry: account.TokenExpiry, TokenType: "Bearer",
	}
	source := config.TokenSource(ctx, token)
	return &gmailSession{account: account, client: oauth2.NewClient(ctx, source), source: source}, nil
}

func (s *Server) finishGmail(session *gmailSession, err error) {
	if err != nil {
		s.noteMailError(session.account, err)
		return
	}
	if token, tokenErr := session.source.Token(); tokenErr == nil {
		s.persistMailToken(session.account.ID, token)
	}
}

func gmailGetJSON(ctx context.Context, client *http.Client, path string, out any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, gmailAPIBase+path, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("Gmail API 连接失败：%w", err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var apiError struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(data, &apiError)
		message := strings.TrimSpace(apiError.Error.Message)
		if message == "" {
			message = strings.TrimSpace(string(data))
		}
		if message == "" {
			message = response.Status
		}
		return fmt.Errorf("Gmail API 返回错误：%s", message)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return errors.New("Gmail API 返回了无效数据")
	}
	return nil
}

func (s *Server) mailMessages(w http.ResponseWriter, r *http.Request) {
	accountID := strings.TrimSpace(r.URL.Query().Get("account"))
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 || limit > 50 {
		limit = 30
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	views, unseen, total, err := s.searchGmailMessages(ctx, accountID, query, limit)
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"messages": views, "unseen": unseen, "total": total})
}

func (s *Server) searchGmailMessages(ctx context.Context, accountID, query string, limit int) (views []mailMessageView, unseen, total int, err error) {
	session, err := s.openGmail(ctx, accountID)
	if err != nil {
		return nil, 0, 0, err
	}
	defer func() { s.finishGmail(session, err) }()
	var inbox struct {
		MessagesTotal  int `json:"messagesTotal"`
		MessagesUnread int `json:"messagesUnread"`
	}
	if err = gmailGetJSON(ctx, session.client, "/users/me/labels/INBOX", &inbox); err != nil {
		return nil, 0, 0, err
	}
	var listed []struct {
		ID string `json:"id"`
	}
	pageToken := ""
	for len(listed) < limit {
		params := url.Values{}
		pageSize := min(100, limit-len(listed))
		params.Set("maxResults", strconv.Itoa(pageSize))
		if query != "" {
			params.Set("q", query)
		}
		if pageToken != "" {
			params.Set("pageToken", pageToken)
		}
		var list struct {
			Messages []struct {
				ID string `json:"id"`
			} `json:"messages"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err = gmailGetJSON(ctx, session.client, "/users/me/messages?"+params.Encode(), &list); err != nil {
			return nil, 0, 0, err
		}
		listed = append(listed, list.Messages...)
		pageToken = list.NextPageToken
		if pageToken == "" || len(list.Messages) == 0 {
			break
		}
	}
	if len(listed) > limit {
		listed = listed[:limit]
	}
	views = make([]mailMessageView, len(listed))
	errs := make([]error, len(listed))
	sem := make(chan struct{}, 6)
	var wait sync.WaitGroup
	for i, item := range listed {
		wait.Add(1)
		go func(index int, id string) {
			defer wait.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				errs[index] = ctx.Err()
				return
			}
			var message gmailMessage
			metadata := url.Values{}
			metadata.Set("format", "metadata")
			for _, header := range []string{"From", "To", "Subject", "Date"} {
				metadata.Add("metadataHeaders", header)
			}
			if fetchErr := gmailGetJSON(ctx, session.client, "/users/me/messages/"+url.PathEscape(id)+"?"+metadata.Encode(), &message); fetchErr != nil {
				errs[index] = fetchErr
				return
			}
			views[index] = gmailMessageView(message, accountID)
		}(i, item.ID)
	}
	wait.Wait()
	for _, fetchErr := range errs {
		if fetchErr != nil {
			err = fetchErr
			return nil, 0, 0, err
		}
	}
	sort.SliceStable(views, func(i, j int) bool { return views[i].Date.After(views[j].Date) })
	return views, inbox.MessagesUnread, inbox.MessagesTotal, nil
}

func gmailMessageView(message gmailMessage, accountID string) mailMessageView {
	payload := message.Payload
	subject, from, to := "（无主题）", "", ""
	var date time.Time
	if payload != nil {
		if value := gmailHeaderValue(payload.Headers, "Subject"); value != "" {
			subject = value
		}
		from = gmailHeaderValue(payload.Headers, "From")
		to = gmailHeaderValue(payload.Headers, "To")
		if value := gmailHeaderValue(payload.Headers, "Date"); value != "" {
			date, _ = mail.ParseDate(value)
		}
	}
	if milliseconds, parseErr := strconv.ParseInt(message.InternalDate, 10, 64); parseErr == nil {
		date = time.UnixMilli(milliseconds)
	}
	return mailMessageView{
		ID: message.ID, Subject: subject, From: from, To: to, Date: date,
		Unread: hasGmailLabel(message.LabelIDs, "UNREAD"), Size: message.SizeEstimate,
		Folder: "INBOX", Account: accountID, Snippet: message.Snippet,
	}
}

func (s *Server) mailMessage(w http.ResponseWriter, r *http.Request) {
	accountID := strings.TrimSpace(r.URL.Query().Get("account"))
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" || strings.ContainsAny(id, "/\\") {
		requestError(w, errors.New("邮件编号无效"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	detail, err := s.readGmailMessage(ctx, accountID, id)
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, detail)
}

func (s *Server) readGmailMessage(ctx context.Context, accountID, id string) (detail mailMessageDetail, err error) {
	session, err := s.openGmail(ctx, accountID)
	if err != nil {
		return mailMessageDetail{}, err
	}
	defer func() { s.finishGmail(session, err) }()
	var message gmailMessage
	if err = gmailGetJSON(ctx, session.client, "/users/me/messages/"+url.PathEscape(id)+"?format=full", &message); err != nil {
		return mailMessageDetail{}, err
	}
	view := gmailMessageView(message, accountID)
	if message.Payload == nil {
		return mailMessageDetail{}, errors.New("Gmail 没有返回邮件正文")
	}
	var plain, rich strings.Builder
	var attachments []string
	truncated := collectGmailBody(message.Payload, &plain, &rich, &attachments)
	body := strings.TrimSpace(plain.String())
	if body == "" && rich.Len() > 0 {
		body = htmlText(rich.String())
	}
	if body == "" {
		body = "（这封邮件没有可显示的文本正文）"
	}
	detail = mailMessageDetail{mailMessageView: view, Body: body, Attachments: attachments, Truncated: truncated}
	if rich.Len() > 0 {
		detail.HTML = sanitizeMailHTML(rich.String())
	}
	if detail.Attachments == nil {
		detail.Attachments = []string{}
	}
	return detail, nil
}

func collectGmailBody(payload *gmailPayload, plain, rich *strings.Builder, attachments *[]string) bool {
	truncated := false
	if payload == nil {
		return false
	}
	if payload.Filename != "" {
		*attachments = append(*attachments, payload.Filename)
	}
	if payload.Body.Data != "" {
		if data, err := decodeGmailData(payload.Body.Data); err == nil {
			if len(data) > 2<<20 {
				data = data[:2<<20]
				truncated = true
			}
			switch {
			case strings.HasPrefix(strings.ToLower(payload.MIMEType), "text/html"):
				rich.Write(data)
			case strings.HasPrefix(strings.ToLower(payload.MIMEType), "text/plain"):
				plain.Write(data)
			}
		}
	}
	for i := range payload.Parts {
		if collectGmailBody(&payload.Parts[i], plain, rich, attachments) {
			truncated = true
		}
	}
	return truncated
}

func decodeGmailData(value string) ([]byte, error) {
	data, err := base64.RawURLEncoding.DecodeString(value)
	if err == nil {
		return data, nil
	}
	return base64.URLEncoding.DecodeString(value)
}

func gmailHeaderValue(headers []gmailHeader, name string) string {
	for _, header := range headers {
		if strings.EqualFold(header.Name, name) {
			return header.Value
		}
	}
	return ""
}

func hasGmailLabel(labels []string, want string) bool {
	for _, label := range labels {
		if label == want {
			return true
		}
	}
	return false
}

func htmlText(value string) string {
	tokenizer := html.NewTokenizer(strings.NewReader(value))
	var out strings.Builder
	skip := 0
	breakTag := func(name string) bool {
		switch name {
		case "br", "p", "div", "li", "tr", "h1", "h2", "h3", "h4", "h5", "h6", "blockquote":
			return true
		default:
			return false
		}
	}
	for {
		switch tokenizer.Next() {
		case html.ErrorToken:
			text := stdhtml.UnescapeString(out.String())
			text = strings.ReplaceAll(text, "\r", "")
			for strings.Contains(text, "\n\n\n") {
				text = strings.ReplaceAll(text, "\n\n\n", "\n\n")
			}
			return strings.TrimSpace(text)
		case html.StartTagToken:
			token := tokenizer.Token()
			if token.Data == "script" || token.Data == "style" {
				skip++
			}
			if skip == 0 && breakTag(token.Data) {
				out.WriteByte('\n')
			}
		case html.EndTagToken:
			token := tokenizer.Token()
			if token.Data == "script" || token.Data == "style" {
				if skip > 0 {
					skip--
				}
			} else if skip == 0 && breakTag(token.Data) {
				out.WriteByte('\n')
			}
		case html.TextToken:
			if skip == 0 {
				out.Write(tokenizer.Text())
			}
		}
	}
}

var mailHTMLAllowedTags = map[string]bool{
	"p": true, "div": true, "span": true, "br": true, "strong": true, "b": true,
	"em": true, "i": true, "u": true, "s": true, "a": true, "ul": true, "ol": true,
	"li": true, "blockquote": true, "h1": true, "h2": true, "h3": true, "h4": true,
	"h5": true, "h6": true, "table": true, "thead": true, "tbody": true, "tfoot": true,
	"tr": true, "td": true, "th": true, "hr": true, "pre": true, "code": true,
	"small": true, "sub": true, "sup": true, "img": true, "dl": true, "dt": true, "dd": true,
}

var mailHTMLDroppedTags = map[string]bool{
	"script": true, "style": true, "head": true, "iframe": true, "object": true,
	"embed": true, "svg": true, "noscript": true, "template": true, "frame": true,
	"frameset": true, "applet": true, "canvas": true, "form": true, "select": true,
	"textarea": true, "button": true, "audio": true, "video": true, "math": true,
	"portal": true, "marquee": true,
}

var mailHTMLVoidTags = map[string]bool{
	"br": true, "hr": true, "img": true, "meta": true, "link": true, "base": true,
	"input": true, "source": true, "track": true, "col": true, "area": true,
	"param": true, "wbr": true,
}

const mailHTMLLimit = 4 << 20

// sanitizeMailHTML keeps the formatting structure of a mail body and drops
// everything that could execute code, load remote content or leak the page
// layout: scripts, styles, embedded objects and every attribute except a few
// whitelisted ones.
func sanitizeMailHTML(value string) string {
	tokenizer := html.NewTokenizer(strings.NewReader(value))
	var out strings.Builder
	var open []string
	skip := 0
	closeOpen := func(downTo int) {
		for i := len(open) - 1; i >= downTo; i-- {
			out.WriteString("</" + open[i] + ">")
		}
		open = open[:downTo]
	}
	for {
		tokenType := tokenizer.Next()
		switch tokenType {
		case html.ErrorToken:
			closeOpen(0)
			return out.String()
		case html.StartTagToken, html.SelfClosingTagToken:
			token := tokenizer.Token()
			name := strings.ToLower(token.Data)
			if mailHTMLDroppedTags[name] {
				if tokenType == html.StartTagToken {
					skip++
				}
				continue
			}
			if skip > 0 || !mailHTMLAllowedTags[name] {
				continue
			}
			markup, keep := mailHTMLTag(name, token.Attr)
			if !keep {
				continue
			}
			out.WriteString(markup)
			if !mailHTMLVoidTags[name] && tokenType == html.StartTagToken {
				open = append(open, name)
			}
		case html.EndTagToken:
			name := strings.ToLower(tokenizer.Token().Data)
			if mailHTMLDroppedTags[name] {
				if skip > 0 {
					skip--
				}
				continue
			}
			if skip > 0 {
				continue
			}
			for i := len(open) - 1; i >= 0; i-- {
				if open[i] == name {
					closeOpen(i)
					break
				}
			}
		case html.TextToken:
			if skip == 0 {
				out.WriteString(stdhtml.EscapeString(tokenizer.Token().Data))
			}
		}
		if out.Len() > mailHTMLLimit {
			closeOpen(0)
			return out.String()
		}
	}
}

func mailHTMLTag(name string, attrs []html.Attribute) (string, bool) {
	var out strings.Builder
	out.WriteString("<" + name)
	attr := func(key, val string) {
		out.WriteString(" " + key + `="` + stdhtml.EscapeString(val) + `"`)
	}
	switch name {
	case "a":
		href, title := "", ""
		for _, item := range attrs {
			switch strings.ToLower(item.Key) {
			case "href":
				href = strings.TrimSpace(item.Val)
			case "title":
				title = strings.TrimSpace(item.Val)
			}
		}
		if link := safeMailLink(href); link != "" {
			attr("href", link)
			attr("target", "_blank")
			attr("rel", "noreferrer noopener")
		}
		if title != "" {
			attr("title", title)
		}
	case "img":
		src, alt := "", ""
		for _, item := range attrs {
			switch strings.ToLower(item.Key) {
			case "src":
				src = strings.TrimSpace(item.Val)
			case "alt":
				alt = strings.TrimSpace(item.Val)
			}
		}
		image := safeMailImage(src)
		if image == "" {
			return "", false
		}
		attr("src", image)
		if alt != "" {
			attr("alt", alt)
		}
	case "td", "th":
		for _, item := range attrs {
			key := strings.ToLower(item.Key)
			if key != "colspan" && key != "rowspan" {
				continue
			}
			if span, err := strconv.Atoi(strings.TrimSpace(item.Val)); err == nil && span > 1 && span <= 64 {
				attr(key, strconv.Itoa(span))
			}
		}
	}
	out.WriteString(">")
	return out.String(), true
}

func safeMailLink(value string) string {
	if value == "" || len(value) > 2048 || strings.ContainsAny(value, "\r\n\t ") {
		return ""
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return ""
	}
	switch strings.ToLower(parsed.Scheme) {
	case "mailto":
		return value
	case "http", "https":
		if parsed.Host == "" {
			return ""
		}
		return value
	}
	return ""
}

func safeMailImage(value string) string {
	const prefix = "data:image/"
	if len(value) < len(prefix)+16 || len(value) > 512<<10 {
		return ""
	}
	head, data, found := strings.Cut(value, ",")
	if !found {
		return ""
	}
	head = strings.ToLower(head)
	if !strings.HasPrefix(head, prefix) || !strings.HasSuffix(head, ";base64") {
		return ""
	}
	switch strings.TrimSuffix(strings.TrimPrefix(head, prefix), ";base64") {
	case "png", "jpeg", "jpg", "gif", "webp", "bmp", "avif":
	default:
		return ""
	}
	data = strings.TrimSpace(data)
	if _, err := base64.StdEncoding.DecodeString(data); err != nil {
		if _, err := base64.RawStdEncoding.DecodeString(data); err != nil {
			return ""
		}
	}
	return head + "," + data
}

type MailAccountView = mailAccountView
type MailMessageView = mailMessageView
type MailMessageDetail = mailMessageDetail

// MailAccounts lists Gmail accounts without OAuth tokens.
func MailAccounts(root string) ([]MailAccountView, error) {
	server := &Server{Root: root}
	store, err := server.loadMailStore()
	if err != nil {
		return nil, err
	}
	accounts := make([]MailAccountView, 0, len(store.Accounts))
	for _, account := range store.Accounts {
		accounts = append(accounts, account.view())
	}
	return accounts, nil
}

func resolveMailAccount(root, selector string) (string, error) {
	accounts, err := MailAccounts(root)
	if err != nil {
		return "", err
	}
	selector = strings.TrimSpace(selector)
	if selector == "" {
		if len(accounts) == 1 {
			return accounts[0].ID, nil
		}
		if len(accounts) == 0 {
			return "", errors.New("还没有连接 Gmail")
		}
		return "", errors.New("有多个 Gmail 账户，请指定 account")
	}
	for _, account := range accounts {
		if strings.EqualFold(account.ID, selector) || strings.EqualFold(account.Email, selector) {
			return account.ID, nil
		}
	}
	return "", errors.New("Gmail 账户不存在")
}

// SearchGmail searches a connected Gmail account using Gmail's query syntax.
func SearchGmail(ctx context.Context, root, account, query string, limit int) ([]MailMessageView, int, int, error) {
	accountID, err := resolveMailAccount(root, account)
	if err != nil {
		return nil, 0, 0, err
	}
	if limit < 1 || limit > 200 {
		limit = 30
	}
	server := &Server{Root: root}
	return server.searchGmailMessages(ctx, accountID, strings.TrimSpace(query), limit)
}

// ReadGmail returns one Gmail message's metadata and text body.
func ReadGmail(ctx context.Context, root, account, id string) (MailMessageDetail, error) {
	accountID, err := resolveMailAccount(root, account)
	if err != nil {
		return MailMessageDetail{}, err
	}
	if strings.TrimSpace(id) == "" || strings.ContainsAny(id, "/\\") {
		return MailMessageDetail{}, errors.New("邮件编号无效")
	}
	server := &Server{Root: root}
	return server.readGmailMessage(ctx, accountID, id)
}
