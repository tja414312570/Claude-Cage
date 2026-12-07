package mail

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
)

const (
	AccountsFile   = "mail.json"
	AccountsDomain = "hub-mail-accounts"
	AccountsLimit  = 1 << 20
	OAuthFile      = "google-oauth.json"
	OAuthDomain    = "hub-mail-oauth"
	OAuthLimit     = 1 << 20
	GmailAPIBase   = "https://gmail.googleapis.com/gmail/v1"
	GmailReadScope = "https://www.googleapis.com/auth/gmail.readonly"
)

var (
	// ErrAccountNotFound is returned when deleting or opening a missing account.
	ErrAccountNotFound = errors.New("邮箱账户不存在，请刷新")
)

// Service manages Gmail OAuth configuration, local sealed storage, and mail reads.
type Service struct {
	dir         string
	openBrowser func(string) error
	mu          sync.Mutex
	oauthMu     sync.Mutex
	oauthFlows  map[string]*OAuthFlow
}

// NewService constructs a mail service storing sealed credentials under dir.
func NewService(dir string, openBrowser func(string) error) *Service {
	return &Service{
		dir:         dir,
		openBrowser: openBrowser,
		oauthFlows:  map[string]*OAuthFlow{},
	}
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
