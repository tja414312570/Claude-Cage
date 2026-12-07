// Package mcpservice owns the small local record that tells Hub where the
// optional Streamable HTTP MCP endpoint is listening.
package mcpservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

const controlFile = "mcp-http.json"

// Record is the local endpoint descriptor. Token is only used by the local
// shutdown endpoint and never appears in client configuration.
type Record struct {
	Port        int       `json:"port"`
	PID         int       `json:"pid"`
	Token       string    `json:"token"`
	URL         string    `json:"url"`
	HealthURL   string    `json:"health_url"`
	Started     time.Time `json:"started"`
	AuthVersion int       `json:"auth_version,omitempty"`
}

func Path(root string) string { return filepath.Join(root, "hub", controlFile) }

func Read(root string) (Record, error) {
	var record Record
	data, err := os.ReadFile(Path(root))
	if err != nil {
		return record, err
	}
	if len(data) > 16<<10 || json.Unmarshal(data, &record) != nil {
		return record, errors.New("MCP HTTP control record is invalid")
	}
	address, err := url.Parse(record.URL)
	if err != nil || address.Scheme != "http" || !isLoopbackHost(address.Hostname()) || address.User != nil ||
		address.Path != "/mcp" || address.RawQuery != "" || address.Fragment != "" ||
		record.Port < 1 || record.Port > 65535 || record.PID < 1 || record.Token == "" {
		return Record{}, errors.New("MCP HTTP control record is invalid")
	}
	if address.Port() != fmt.Sprint(record.Port) || record.HealthURL != "http://"+address.Host+"/health" {
		return Record{}, errors.New("MCP HTTP control record is invalid")
	}
	return record, nil
}

func Write(root string, record Record) error {
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	return managedproxy.Write(Path(root), append(data, '\n'))
}

func Remove(root string, pid int) error {
	record, err := Read(root)
	if err == nil && pid != 0 && record.PID != pid {
		return nil
	}
	err = os.Remove(Path(root))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func Healthy(ctx context.Context, record Record) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, record.HealthURL, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("MCP HTTP health returned HTTP %d", response.StatusCode)
	}
	return nil
}

func Shutdown(ctx context.Context, record Record) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(record.HealthURL, "/health")+"/shutdown", nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+record.Token)
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("MCP HTTP shutdown returned HTTP %d", response.StatusCode)
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
