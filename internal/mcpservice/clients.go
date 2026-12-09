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

	"github.com/Lee-xeo/Claude-Cage/internal/authz"
	"github.com/Lee-xeo/Claude-Cage/internal/filelock"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

type Client struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Scopes      []string          `json:"scopes"`
	Permissions map[string]string `json:"permissions,omitempty"`
	Trust       authz.TrustConfig `json:"trust,omitempty"`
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

// EffectivePolicies returns the complete fine-grained permission policy map for c.
// Legacy clients created before fine-grained permissions resolve from c.Scopes;
// clients with explicit c.Permissions default unspecified permissions to "ask".
func EffectivePolicies(c Client) map[string]string {
	if len(c.Permissions) == 0 {
		return authz.ExpandLegacyMCPScopes(c.Scopes)
	}
	cat := authz.Catalog()
	out := make(map[string]string, len(cat.Permissions))
	for _, p := range cat.Permissions {
		if pol, ok := c.Permissions[p.ID]; ok && authz.ValidPolicy(pol) {
			out[p.ID] = pol
		} else {
			out[p.ID] = authz.PolicyAsk
		}
	}
	return out
}

// EffectivePolicy resolves the effective policy ("allow", "ask", or "deny") for perm.
func EffectivePolicy(c Client, perm string) string {
	if len(c.Permissions) > 0 {
		if pol, ok := c.Permissions[perm]; ok && authz.ValidPolicy(pol) {
			return pol
		}
		return authz.PolicyAsk
	}
	if pol, ok := authz.ExpandLegacyMCPScopes(c.Scopes)[perm]; ok {
		return pol
	}
	return authz.PolicyDeny
}

// GetClient looks up one stored MCP client by ID without returning its secret digest.
func GetClient(root, id string) (Client, bool) {
	entries, err := readClients(root)
	if err != nil {
		return Client{}, false
	}
	for _, entry := range entries {
		if entry.ID == id {
			return entry.Client, true
		}
	}
	return Client{}, false
}

func IssueClient(ctx context.Context, root, name string, scopes []string) (Client, string, error) {
	return IssueClientWithPolicy(ctx, root, name, scopes, nil, authz.TrustConfig{})
}

// IssueClientWithPolicy creates a new MCP client credential with optional explicit
// fine-grained permissions and trust mode.
func IssueClientWithPolicy(ctx context.Context, root, name string, scopes []string, perms map[string]string, trust authz.TrustConfig) (Client, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 60 {
		return Client{}, "", errors.New("MCP 客户端名称需为 1 到 60 个字符")
	}
	var grants []string
	if len(scopes) == 0 && len(perms) == 0 {
		grants = []string{"read"}
	} else if len(scopes) > 0 {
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
	}
	if err := authz.ValidatePolicies(perms); err != nil {
		return Client{}, "", err
	}
	normTrust, err := authz.NormalizeTrust(trust, time.Now().UTC())
	if err != nil {
		return Client{}, "", err
	}
	var cleanPerms map[string]string
	if len(perms) > 0 {
		cleanPerms = make(map[string]string, len(perms))
		for k, v := range perms {
			cleanPerms[k] = v
		}
		if len(grants) == 0 {
			grants = summarizeScopesFromPolicies(cleanPerms)
		}
	}

	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return Client{}, "", err
	}
	token := hex.EncodeToString(secret[:])
	digest := sha256.Sum256([]byte(token))
	client := Client{
		ID:          hex.EncodeToString(digest[:8]),
		Name:        name,
		Scopes:      grants,
		Permissions: cleanPerms,
		Trust:       normTrust,
	}
	err = editClients(ctx, root, func(entries []clientSecret) ([]clientSecret, error) {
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

func summarizeScopesFromPolicies(perms map[string]string) []string {
	out := []string{}
	allow := func(keys ...string) bool {
		for _, k := range keys {
			if perms[k] == authz.PolicyAllow {
				return true
			}
		}
		return false
	}
	if allow("instances.read", "proxy.read", "apps.read") {
		out = append(out, "read")
	}
	if allow("instances.write", "instances.lifecycle") {
		out = append(out, "operate")
	}
	if allow("browser.read", "browser.control", "desktop.view", "desktop.control") {
		out = append(out, "desktop")
	}
	if allow("guest.exec", "guest.terminal") {
		out = append(out, "guest")
	}
	if allow("mail.meta", "mail.read") {
		out = append(out, "mail")
	}
	if allow("vault.meta", "vault.read", "vault.write") {
		out = append(out, "vault")
	}
	if allow("instances.delete", "proxy.delete", "apps.admin") {
		out = append(out, "admin")
	}
	return out
}

// UpdateClientPermissions updates an existing client's fine-grained policy map and/or trust mode.
func UpdateClientPermissions(ctx context.Context, root, id string, perms map[string]string, trust *authz.TrustConfig) (Client, error) {
	if perms != nil {
		if err := authz.ValidatePolicies(perms); err != nil {
			return Client{}, err
		}
	}
	var normTrust authz.TrustConfig
	if trust != nil {
		var err error
		if normTrust, err = authz.NormalizeTrust(*trust, time.Now().UTC()); err != nil {
			return Client{}, err
		}
	}
	var updated Client
	err := editClients(ctx, root, func(entries []clientSecret) ([]clientSecret, error) {
		for i, entry := range entries {
			if entry.ID != id {
				continue
			}
			if perms != nil {
				copied := make(map[string]string, len(perms))
				for k, v := range perms {
					copied[k] = v
				}
				entry.Permissions = copied
				entry.Scopes = summarizeScopesFromPolicies(copied)
			}
			if trust != nil {
				entry.Trust = normTrust
			}
			entries[i] = entry
			updated = entry.Client
			return entries, nil
		}
		return nil, errors.New("没有找到该 MCP 客户端")
	})
	return updated, err
}

// SetClientPermission updates a single permission policy on an existing client (from JIT always/deny_always).
func SetClientPermission(ctx context.Context, root, id, perm, policy string) error {
	if !authz.KnownPermission(perm) || !authz.ValidPolicy(policy) {
		return errors.New("MCP 权限参数无效")
	}
	return editClients(ctx, root, func(entries []clientSecret) ([]clientSecret, error) {
		for i, entry := range entries {
			if entry.ID != id {
				continue
			}
			if len(entry.Permissions) == 0 {
				entry.Permissions = EffectivePolicies(entry.Client)
			}
			entry.Permissions[perm] = policy
			entry.Scopes = summarizeScopesFromPolicies(entry.Permissions)
			entries[i] = entry
			return entries, nil
		}
		return nil, errors.New("没有找到该 MCP 客户端")
	})
}

// SetClientTrust updates an existing client's trust mode.
func SetClientTrust(ctx context.Context, root, id string, trust authz.TrustConfig) error {
	normTrust, err := authz.NormalizeTrust(trust, time.Now().UTC())
	if err != nil {
		return err
	}
	return editClients(ctx, root, func(entries []clientSecret) ([]clientSecret, error) {
		for i, entry := range entries {
			if entry.ID != id {
				continue
			}
			entry.Trust = normTrust
			entries[i] = entry
			return entries, nil
		}
		return nil, errors.New("没有找到该 MCP 客户端")
	})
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
