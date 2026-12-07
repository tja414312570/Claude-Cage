package mail

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	stdhtml "html"
	"io"
	"net/http"
	stdmail "net/mail"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// MessageView summarizes one email header for list views.
type MessageView struct {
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

// MessageDetail contains sanitized text/HTML content and attachment names.
type MessageDetail struct {
	MessageView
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

type gmailSession struct {
	account Account
	client  *http.Client
	source  oauth2.TokenSource
}

func (s *Service) account(id string) (Account, error) {
	store, err := s.LoadStore()
	if err != nil {
		return Account{}, err
	}
	for _, account := range store.Accounts {
		if account.ID == id {
			if account.Auth != "oauth" || account.RefreshToken == "" {
				return Account{}, errors.New("这个邮箱需要重新完成 Google 授权")
			}
			return account, nil
		}
	}
	return Account{}, ErrAccountNotFound
}

func (s *Service) noteError(account Account, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	store, loadErr := s.LoadStore()
	if loadErr != nil {
		return
	}
	for i := range store.Accounts {
		if store.Accounts[i].ID != account.ID {
			continue
		}
		store.Accounts[i].LastError = errorMessage(err)
		_ = s.SaveStore(store)
		return
	}
}

func (s *Service) persistToken(accountID string, token *oauth2.Token) {
	s.mu.Lock()
	defer s.mu.Unlock()
	store, err := s.LoadStore()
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
		_ = s.SaveStore(store)
		return
	}
}

func (s *Service) openGmail(ctx context.Context, accountID string) (*gmailSession, error) {
	account, err := s.account(accountID)
	if err != nil {
		return nil, err
	}
	clientConfig, err := s.LoadOAuthClient()
	if err != nil {
		return nil, err
	}
	config := &oauth2.Config{
		ClientID: clientConfig.ClientID, ClientSecret: clientConfig.ClientSecret,
		Endpoint: google.Endpoint, Scopes: []string{GmailReadScope},
	}
	token := &oauth2.Token{
		AccessToken: account.AccessToken, RefreshToken: account.RefreshToken,
		Expiry: account.TokenExpiry, TokenType: "Bearer",
	}
	source := config.TokenSource(ctx, token)
	return &gmailSession{account: account, client: oauth2.NewClient(ctx, source), source: source}, nil
}

func (s *Service) finishGmail(session *gmailSession, err error) {
	if err != nil {
		s.noteError(session.account, err)
		return
	}
	if token, tokenErr := session.source.Token(); tokenErr == nil {
		s.persistToken(session.account.ID, token)
	}
}

func gmailGetJSON(ctx context.Context, client *http.Client, path string, out any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, GmailAPIBase+path, nil)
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

// SearchMessages searches messages in one Gmail account by query syntax.
func (s *Service) SearchMessages(ctx context.Context, accountID, query string, limit int) (views []MessageView, unseen, total int, err error) {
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
	views = make([]MessageView, len(listed))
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
			views[index] = messageViewFromGmail(message, accountID)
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

// ReadMessage fetches and sanitizes the full content of one Gmail message.
func (s *Service) ReadMessage(ctx context.Context, accountID, id string) (detail MessageDetail, err error) {
	session, err := s.openGmail(ctx, accountID)
	if err != nil {
		return MessageDetail{}, err
	}
	defer func() { s.finishGmail(session, err) }()
	var message gmailMessage
	if err = gmailGetJSON(ctx, session.client, "/users/me/messages/"+url.PathEscape(id)+"?format=full", &message); err != nil {
		return MessageDetail{}, err
	}
	view := messageViewFromGmail(message, accountID)
	if message.Payload == nil {
		return MessageDetail{}, errors.New("Gmail 没有返回邮件正文")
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
	detail = MessageDetail{MessageView: view, Body: body, Attachments: attachments, Truncated: truncated}
	if rich.Len() > 0 {
		detail.HTML = SanitizeHTML(rich.String())
	}
	if detail.Attachments == nil {
		detail.Attachments = []string{}
	}
	return detail, nil
}

func messageViewFromGmail(message gmailMessage, accountID string) MessageView {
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
			date, _ = stdmail.ParseDate(value)
		}
	}
	if milliseconds, parseErr := strconv.ParseInt(message.InternalDate, 10, 64); parseErr == nil {
		date = time.UnixMilli(milliseconds)
	}
	return MessageView{
		ID: message.ID, Subject: subject, From: from, To: to, Date: date,
		Unread: hasGmailLabel(message.LabelIDs, "UNREAD"), Size: message.SizeEstimate,
		Folder: "INBOX", Account: accountID, Snippet: message.Snippet,
	}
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

var allowedTags = map[string]bool{
	"p": true, "div": true, "span": true, "br": true, "strong": true, "b": true,
	"em": true, "i": true, "u": true, "s": true, "a": true, "ul": true, "ol": true,
	"li": true, "blockquote": true, "h1": true, "h2": true, "h3": true, "h4": true,
	"h5": true, "h6": true, "table": true, "thead": true, "tbody": true, "tfoot": true,
	"tr": true, "td": true, "th": true, "hr": true, "pre": true, "code": true,
	"small": true, "sub": true, "sup": true, "img": true, "dl": true, "dt": true, "dd": true,
}

var droppedTags = map[string]bool{
	"script": true, "style": true, "head": true, "iframe": true, "object": true,
	"embed": true, "svg": true, "noscript": true, "template": true, "frame": true,
	"frameset": true, "applet": true, "canvas": true, "form": true, "select": true,
	"textarea": true, "button": true, "audio": true, "video": true, "math": true,
	"portal": true, "marquee": true,
}

var voidTags = map[string]bool{
	"br": true, "hr": true, "img": true, "meta": true, "link": true, "base": true,
	"input": true, "source": true, "track": true, "col": true, "area": true,
	"param": true, "wbr": true,
}

const htmlLimit = 4 << 20

// SanitizeHTML keeps the formatting structure of a mail body and drops
// active/unsafe elements such as scripts, styles, embedded objects, and events.
func SanitizeHTML(value string) string {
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
			if droppedTags[name] {
				if tokenType == html.StartTagToken {
					skip++
				}
				continue
			}
			if skip > 0 || !allowedTags[name] {
				continue
			}
			markup, keep := sanitizedTag(name, token.Attr)
			if !keep {
				continue
			}
			out.WriteString(markup)
			if !voidTags[name] && tokenType == html.StartTagToken {
				open = append(open, name)
			}
		case html.EndTagToken:
			name := strings.ToLower(tokenizer.Token().Data)
			if droppedTags[name] {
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
		if out.Len() > htmlLimit {
			closeOpen(0)
			return out.String()
		}
	}
}

func sanitizedTag(name string, attrs []html.Attribute) (string, bool) {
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
		if link := safeLink(href); link != "" {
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
		image := safeImage(src)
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

func safeLink(value string) string {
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

func safeImage(value string) string {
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

// Accounts lists Gmail accounts under dir without OAuth tokens.
func Accounts(dir string) ([]AccountView, error) {
	svc := NewService(dir, nil)
	store, err := svc.LoadStore()
	if err != nil {
		return nil, err
	}
	accounts := make([]AccountView, 0, len(store.Accounts))
	for _, account := range store.Accounts {
		accounts = append(accounts, account.View())
	}
	return accounts, nil
}

func resolveAccount(dir, selector string) (string, error) {
	accounts, err := Accounts(dir)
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

// Search queries messages for one connected Gmail account under dir.
func Search(ctx context.Context, dir, account, query string, limit int) ([]MessageView, int, int, error) {
	accountID, err := resolveAccount(dir, account)
	if err != nil {
		return nil, 0, 0, err
	}
	if limit < 1 || limit > 200 {
		limit = 30
	}
	return NewService(dir, nil).SearchMessages(ctx, accountID, strings.TrimSpace(query), limit)
}

// Read returns one Gmail message's metadata and sanitized content under dir.
func Read(ctx context.Context, dir, account, id string) (MessageDetail, error) {
	accountID, err := resolveAccount(dir, account)
	if err != nil {
		return MessageDetail{}, err
	}
	if strings.TrimSpace(id) == "" || strings.ContainsAny(id, "/\\") {
		return MessageDetail{}, errors.New("邮件编号无效")
	}
	return NewService(dir, nil).ReadMessage(ctx, accountID, id)
}
