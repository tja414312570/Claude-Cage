package mcpservice

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/authz"
)

func TestClientCredentialsAreScopedHashedAndRevocable(t *testing.T) {
	root, ctx := t.TempDir(), context.Background()
	client, credential, err := IssueClient(ctx, root, "local client", []string{"mail"})
	if err != nil {
		t.Fatal(err)
	}
	if len(client.Scopes) != 1 || client.Scopes[0] != "mail" {
		t.Fatal(client.Scopes)
	}
	defaultClient, _, err := IssueClient(ctx, root, "default client", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(defaultClient.Scopes) != 1 || defaultClient.Scopes[0] != "read" {
		t.Fatalf("default scopes = %v, want [read]", defaultClient.Scopes)
	}
	file, err := os.ReadFile(clientsPath(root))
	if err != nil || strings.Contains(string(file), credential) {
		t.Fatal("a reusable credential was stored on disk", err)
	}
	if _, ok := AuthenticateClient(root, credential); !ok {
		t.Fatal("valid credential refused")
	}
	if _, ok := AuthenticateClient(root, strings.Repeat("0", 64)); ok {
		t.Fatal("unknown credential accepted")
	}
	if err := RevokeClient(ctx, root, client.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := AuthenticateClient(root, credential); ok {
		t.Fatal("revoked credential accepted")
	}
}

func TestClientFineGrainedPoliciesAndTrustUpdate(t *testing.T) {
	root, ctx := t.TempDir(), context.Background()
	client, _, err := IssueClientWithPolicy(ctx, root, "Cursor", nil, map[string]string{
		"instances.read": authz.PolicyAllow,
		"mail.read":      authz.PolicyAsk,
		"vault.write":    authz.PolicyDeny,
	}, authz.TrustConfig{Mode: authz.TrustNone})
	if err != nil {
		t.Fatal(err)
	}
	if got := EffectivePolicy(client, "instances.read"); got != authz.PolicyAllow {
		t.Fatalf("instances.read = %s, want allow", got)
	}
	if got := EffectivePolicy(client, "mail.read"); got != authz.PolicyAsk {
		t.Fatalf("mail.read = %s, want ask", got)
	}
	if got := EffectivePolicy(client, "vault.write"); got != authz.PolicyDeny {
		t.Fatalf("vault.write = %s, want deny", got)
	}
	trust := authz.TrustConfig{Mode: authz.Trust24h}
	updated, err := UpdateClientPermissions(ctx, root, client.ID, map[string]string{
		"instances.read": authz.PolicyAllow,
		"mail.read":      authz.PolicyAllow,
	}, &trust)
	if err != nil {
		t.Fatal(err)
	}
	if EffectivePolicy(updated, "mail.read") != authz.PolicyAllow || !updated.Trust.IsTrusted(updated.Trust.Until.Add(-timeDelta)) {
		t.Fatalf("updated client unexpected: %+v", updated)
	}
}

const timeDelta = 1 * 60 * 1000000000
