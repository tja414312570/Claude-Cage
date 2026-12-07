package mcpservice

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/filelock"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

type Client struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Scopes []string `json:"scopes"`
}

type clientSecret struct {
	Client
	Digest string `json:"digest"`
}

func clientsPath(root string) string { return filepath.Join(root, "hub", "mcp-clients.json") }

func readClients(root string) ([]clientSecret, error) {
	data, err := os.ReadFile(clientsPath(root))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var entries []clientSecret
	if len(data) > 256<<10 || json.Unmarshal(data, &entries) != nil {
		return nil, errors.New("MCP 客户端清单无效")
	}
	return entries, nil
}

func Clients(root string) ([]Client, error) {
	entries, err := readClients(root)
	out := make([]Client, 0, len(entries))
	for _, entry := range entries {
		out = append(out, entry.Client)
	}
	return out, err
}

func editClients(ctx context.Context, root string, edit func([]clientSecret) ([]clientSecret, error)) error {
	path := clientsPath(root)
	if err := host.EnsurePrivateDir(filepath.Dir(path)); err != nil {
		return err
	}
	unlock, err := filelock.Acquire(ctx, path+".lock", 5*time.Second, "MCP 客户端清单正被使用")
	if err != nil {
		return err
	}
	defer unlock()
	entries, err := readClients(root)
	if err != nil {
		return err
	}
	entries, err = edit(entries)
	if err != nil {
		return err
	}
	data, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	return managedproxy.Write(path, data)
}

func IssueClient(ctx context.Context, root, name string, scopes []string) (Client, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 60 {
		return Client{}, "", errors.New("MCP 客户端名称需为 1 到 60 个字符")
	}
	grants := []string{"read"}
	for _, scope := range scopes {
		switch scope {
		case "read", "operate", "desktop", "guest", "mail", "vault", "admin":
			if !slices.Contains(grants, scope) {
				grants = append(grants, scope)
			}
		default:
			return Client{}, "", errors.New("MCP 权限范围无效")
		}
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return Client{}, "", err
	}
	token := hex.EncodeToString(secret[:])
	digest := sha256.Sum256([]byte(token))
	client := Client{ID: hex.EncodeToString(digest[:8]), Name: name, Scopes: grants}
	err := editClients(ctx, root, func(entries []clientSecret) ([]clientSecret, error) {
		if len(entries) >= 100 {
			return nil, errors.New("MCP 客户端最多 100 个，请先撤销不再使用的客户端")
		}
		return append(entries, clientSecret{Client: client, Digest: hex.EncodeToString(digest[:])}), nil
	})
	if err != nil {
		return Client{}, "", err
	}
	return client, token, nil
}

func RevokeClient(ctx context.Context, root, id string) error {
	return editClients(ctx, root, func(entries []clientSecret) ([]clientSecret, error) {
		return slices.DeleteFunc(entries, func(entry clientSecret) bool { return entry.ID == id }), nil
	})
}

// AuthenticateClient checks every HTTP request so revocation takes effect
// without restarting either the Hub or the transport.
func AuthenticateClient(root, token string) (Client, bool) {
	if len(token) != 64 {
		return Client{}, false
	}
	entries, err := readClients(root)
	if err != nil {
		return Client{}, false
	}
	digest := sha256.Sum256([]byte(token))
	key := hex.EncodeToString(digest[:])
	for _, entry := range entries {
		if subtle.ConstantTimeCompare([]byte(key), []byte(entry.Digest)) == 1 {
			return entry.Client, true
		}
	}
	return Client{}, false
}
