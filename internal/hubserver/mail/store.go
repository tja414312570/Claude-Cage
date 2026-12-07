package mail

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/sealed"
)

// Store is the sealed representation of connected Gmail accounts on disk.
type Store struct {
	Version  int       `json:"version"`
	Accounts []Account `json:"accounts"`
}

// Account holds OAuth credentials and status for one connected Gmail mailbox.
type Account struct {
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

// AccountView is the token-free public representation of a connected mailbox.
type AccountView struct {
	ID         string    `json:"id"`
	Provider   string    `json:"provider"`
	Email      string    `json:"email"`
	Authorized bool      `json:"authorized"`
	Created    time.Time `json:"created"`
	LastLogin  time.Time `json:"last_login,omitempty"`
	LastError  string    `json:"last_error,omitempty"`
}

// OAuthClient holds Google Desktop OAuth client credentials.
type OAuthClient struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	Source       string `json:"-"`
}

// StorePath returns the path to the sealed accounts file.
func (s *Service) StorePath() string { return filepath.Join(s.dir, AccountsFile) }

// OAuthPath returns the path to the sealed OAuth client credentials file.
func (s *Service) OAuthPath() string { return filepath.Join(s.dir, OAuthFile) }

func (s *Service) localKey() ([]byte, error) {
	return sealed.LocalKey(s.dir)
}

// LoadStore reads the sealed mail store, transparently migrating legacy
// plaintext mail.json files when encountered.
func (s *Service) LoadStore() (Store, error) {
	store := Store{Version: 2, Accounts: []Account{}}
	if _, err := os.Stat(s.StorePath()); errors.Is(err, os.ErrNotExist) {
		return store, nil
	} else if err != nil {
		return store, err
	}
	key, err := s.localKey()
	if err != nil {
		return store, err
	}
	found, err := sealed.Open(s.StorePath(), key, AccountsDomain, AccountsLimit, &store)
	if err != nil {
		if data, readErr := os.ReadFile(s.StorePath()); readErr == nil && len(data) <= AccountsLimit {
			var probe struct {
				Accounts json.RawMessage `json:"accounts"`
				Nonce    json.RawMessage `json:"nonce"`
				Data     json.RawMessage `json:"data"`
			}
			if json.Unmarshal(data, &probe) == nil && len(probe.Nonce) == 0 && len(probe.Data) == 0 && probe.Accounts != nil {
				if json.Unmarshal(data, &store) != nil {
					return Store{}, errors.New("邮箱账户文件无效")
				}
				if store.Accounts == nil {
					store.Accounts = []Account{}
				}
				if migrateErr := s.SaveStore(store); migrateErr != nil {
					return store, migrateErr
				}
				return store, nil
			}
		}
		if errors.Is(err, sealed.ErrNotSealed) {
			return Store{}, errors.New("邮箱账户文件无效")
		}
		return Store{}, err
	}
	if !found || store.Accounts == nil {
		store.Accounts = []Account{}
	}
	return store, nil
}

// SaveStore writes store sealed at rest with the local device key.
func (s *Service) SaveStore(store Store) error {
	store.Version = 2
	if store.Accounts == nil {
		store.Accounts = []Account{}
	}
	key, err := s.localKey()
	if err != nil {
		return err
	}
	return sealed.Seal(s.StorePath(), key, AccountsDomain, AccountsLimit, store)
}

// AccountID derives a deterministic short identifier from an email address.
func AccountID(email string) string {
	sum := sha256.Sum256([]byte("gmail:" + strings.ToLower(strings.TrimSpace(email))))
	return hex.EncodeToString(sum[:8])
}

// View returns the token-free summary of a mail account.
func (a Account) View() AccountView {
	return AccountView{
		ID: a.ID, Provider: a.Provider, Email: a.Email,
		Authorized: a.Auth == "oauth" && a.RefreshToken != "",
		Created:    a.Created, LastLogin: a.LastLogin, LastError: a.LastError,
	}
}

// ParseOAuthCredentials extracts desktop Google OAuth client credentials from JSON.
func ParseOAuthCredentials(data []byte) (OAuthClient, error) {
	if len(data) == 0 || len(data) > 64<<10 {
		return OAuthClient{}, errors.New("Google OAuth 客户端 JSON 无效")
	}
	var wrapper struct {
		Installed    *OAuthClient `json:"installed"`
		Web          *OAuthClient `json:"web"`
		ClientID     string       `json:"client_id"`
		ClientSecret string       `json:"client_secret"`
	}
	if json.Unmarshal(data, &wrapper) != nil {
		return OAuthClient{}, errors.New("Google OAuth 客户端 JSON 无效")
	}
	client := OAuthClient{
		ClientID:     strings.TrimSpace(wrapper.ClientID),
		ClientSecret: strings.TrimSpace(wrapper.ClientSecret),
	}
	if wrapper.Installed != nil {
		client.ClientID = strings.TrimSpace(wrapper.Installed.ClientID)
		client.ClientSecret = strings.TrimSpace(wrapper.Installed.ClientSecret)
	} else if wrapper.Web != nil && client.ClientID == "" {
		return OAuthClient{}, errors.New("请在 Google Cloud 创建“桌面应用”OAuth 客户端并导入下载的 JSON")
	}
	if client.ClientID == "" || client.ClientSecret == "" {
		return OAuthClient{}, errors.New("Google OAuth 客户端配置不完整")
	}
	return client, nil
}

// LoadOAuthClient returns Google OAuth client credentials from environment or
// the sealed config file, transparently migrating legacy plaintext files.
func (s *Service) LoadOAuthClient() (OAuthClient, error) {
	if clientID := strings.TrimSpace(os.Getenv("CAGE_GOOGLE_CLIENT_ID")); clientID != "" {
		secret := strings.TrimSpace(os.Getenv("CAGE_GOOGLE_CLIENT_SECRET"))
		if secret == "" {
			return OAuthClient{}, errors.New("缺少 CAGE_GOOGLE_CLIENT_SECRET")
		}
		return OAuthClient{ClientID: clientID, ClientSecret: secret, Source: "environment"}, nil
	}
	if _, err := os.Stat(s.OAuthPath()); errors.Is(err, os.ErrNotExist) {
		return OAuthClient{}, errors.New("尚未配置 Google OAuth 客户端")
	} else if err != nil {
		return OAuthClient{}, err
	}
	key, err := s.localKey()
	if err != nil {
		return OAuthClient{}, err
	}
	var saved struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	}
	found, err := sealed.Open(s.OAuthPath(), key, OAuthDomain, OAuthLimit, &saved)
	if errors.Is(err, sealed.ErrNotSealed) {
		data, readErr := os.ReadFile(s.OAuthPath())
		if readErr != nil {
			return OAuthClient{}, readErr
		}
		client, parseErr := ParseOAuthCredentials(data)
		if parseErr != nil {
			return OAuthClient{}, parseErr
		}
		_ = s.SaveOAuthClient(client)
		client.Source = "file"
		return client, nil
	}
	if err != nil {
		return OAuthClient{}, err
	}
	if !found {
		return OAuthClient{}, errors.New("尚未配置 Google OAuth 客户端")
	}
	client := OAuthClient{
		ClientID:     strings.TrimSpace(saved.ClientID),
		ClientSecret: strings.TrimSpace(saved.ClientSecret),
		Source:       "file",
	}
	if client.ClientID == "" || client.ClientSecret == "" {
		return OAuthClient{}, errors.New("Google OAuth 客户端配置不完整")
	}
	return client, nil
}

// SaveOAuthClient seals Google OAuth client credentials at rest.
func (s *Service) SaveOAuthClient(client OAuthClient) error {
	if client.ClientID == "" || client.ClientSecret == "" {
		return errors.New("Google OAuth 客户端配置不完整")
	}
	key, err := s.localKey()
	if err != nil {
		return err
	}
	return sealed.Seal(s.OAuthPath(), key, OAuthDomain, OAuthLimit, map[string]string{
		"client_id":     client.ClientID,
		"client_secret": client.ClientSecret,
	})
}

// DeleteAccount removes one account by ID from the store.
func (s *Service) DeleteAccount(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	store, err := s.LoadStore()
	if err != nil {
		return err
	}
	kept := store.Accounts[:0]
	found := false
	for _, account := range store.Accounts {
		if account.ID == id {
			found = true
			continue
		}
		kept = append(kept, account)
	}
	if !found {
		return ErrAccountNotFound
	}
	store.Accounts = kept
	return s.SaveStore(store)
}

// Status returns the current mail accounts view and OAuth setup summary.
func (s *Service) Status() (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	store, err := s.LoadStore()
	if err != nil {
		return nil, err
	}
	accounts := make([]AccountView, 0, len(store.Accounts))
	for _, account := range store.Accounts {
		accounts = append(accounts, account.View())
	}
	oauth := map[string]any{"configured": false}
	if client, err := s.LoadOAuthClient(); err == nil {
		oauth["configured"] = true
		oauth["source"] = client.Source
	} else if !strings.Contains(err.Error(), "尚未配置") {
		oauth["error"] = err.Error()
	}
	return map[string]any{
		"accounts":  accounts,
		"oauth":     oauth,
		"provider":  map[string]any{"id": "gmail", "name": "Gmail", "scope": GmailReadScope},
		"plaintext": false,
	}, nil
}
