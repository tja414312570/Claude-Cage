package mcpservice

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestClientCredentialsAreScopedHashedAndRevocable(t *testing.T) {
	root, ctx := t.TempDir(), context.Background()
	client, credential, err := IssueClient(ctx, root, "local client", []string{"mail"})
	if err != nil {
		t.Fatal(err)
	}
	if len(client.Scopes) != 2 || client.Scopes[0] != "read" || client.Scopes[1] != "mail" {
		t.Fatal(client.Scopes)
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
