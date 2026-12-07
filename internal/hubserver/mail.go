package hubserver

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hubserver/mail"
)

type MailAccountView = mail.AccountView
type MailMessageView = mail.MessageView
type MailMessageDetail = mail.MessageDetail

func (s *Server) mailService() *mail.Service {
	s.mailSvcMu.Lock()
	defer s.mailSvcMu.Unlock()
	if s.mailSvc == nil {
		s.mailSvc = mail.NewService(Dir(s.Root), func(address string) error {
			open := s.OpenBrowser
			if open == nil {
				open = openSystemBrowser
			}
			return open(address)
		})
	}
	return s.mailSvc
}

func (s *Server) mailStatus(w http.ResponseWriter, r *http.Request) {
	status, err := s.mailService().Status()
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, status)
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
	if err := s.mailService().DeleteAccount(in.ID); err != nil {
		if errors.Is(err, mail.ErrAccountNotFound) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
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
	if err := s.mailService().SaveOAuthConfig(in.Credentials); err != nil {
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
	if err := s.mailService().OpenConsole(in.Page); err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"ok": true, "opened": true})
}

func (s *Server) mailOAuthStart(w http.ResponseWriter, r *http.Request) {
	reply, err := s.mailService().StartOAuth()
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, reply)
}

func (s *Server) mailOAuthStatus(w http.ResponseWriter, r *http.Request) {
	snapshot, ok := s.mailService().OAuthStatus(r.URL.Query().Get("flow"))
	if !ok {
		http.Error(w, "OAuth 流程不存在或已过期", http.StatusNotFound)
		return
	}
	jsonReply(w, snapshot)
}

func (s *Server) mailOAuthCancel(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Flow string `json:"flow"`
	}
	if !readJSON(w, r, &in, 4<<10) {
		return
	}
	s.mailService().CancelOAuth(in.Flow)
	jsonReply(w, map[string]bool{"ok": true})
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
	views, unseen, total, err := s.mailService().SearchMessages(ctx, accountID, query, limit)
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"messages": views, "unseen": unseen, "total": total})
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
	detail, err := s.mailService().ReadMessage(ctx, accountID, id)
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, detail)
}

// MailAccounts lists Gmail accounts without OAuth tokens.
func MailAccounts(root string) ([]MailAccountView, error) {
	return mail.Accounts(Dir(root))
}

// SearchGmail searches a connected Gmail account using Gmail's query syntax.
func SearchGmail(ctx context.Context, root, account, query string, limit int) ([]MailMessageView, int, int, error) {
	return mail.Search(ctx, Dir(root), account, query, limit)
}

// ReadGmail returns one Gmail message's metadata and text body.
func ReadGmail(ctx context.Context, root, account, id string) (MailMessageDetail, error) {
	return mail.Read(ctx, Dir(root), account, id)
}
