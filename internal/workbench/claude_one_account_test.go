package workbench

import (
	"errors"
	"testing"
)

func TestBoundInstanceKeepsOneClaudeAccount(t *testing.T) {
	s, _, _ := boundServer(t)
	one := claudeAccountList{Accounts: []claudeAccount{{ID: "aaaaaaaaaaaaaaaaaaaaaaaa", Source: "managed", Label: "a@example.com"}}}
	if err := s.saveClaudeAccounts(one); err != nil {
		t.Fatalf("the first account: %v", err)
	}
	two := one
	two.Accounts = append(append([]claudeAccount(nil), one.Accounts...), claudeAccount{ID: "bbbbbbbbbbbbbbbbbbbbbbbb", Source: "managed", Label: "b@example.com"})
	if err := s.saveClaudeAccounts(two); !errors.Is(err, errOneClaudeAccount) {
		t.Fatalf("a second account: %v", err)
	}
	saved, err := s.loadClaudeAccounts()
	if err != nil || len(saved.Accounts) != 1 {
		t.Fatalf("saved: %+v %v", saved.Accounts, err)
	}
	if err := s.saveClaudeAccounts(claudeAccountList{}); err != nil {
		t.Errorf("removing the account: %v", err)
	}
}

func TestUnboundProfileKeepsSeveralClaudeAccounts(t *testing.T) {
	s := testServer(t)
	two := claudeAccountList{Accounts: []claudeAccount{
		{ID: "aaaaaaaaaaaaaaaaaaaaaaaa", Source: "managed", Label: "a@example.com"},
		{ID: "bbbbbbbbbbbbbbbbbbbbbbbb", Source: "managed", Label: "b@example.com"},
	}}
	if err := s.saveClaudeAccounts(two); err != nil {
		t.Errorf("a profile without a binding: %v", err)
	}
}
