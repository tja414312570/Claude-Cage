package hubserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// directController talks to the controller that is already running for a
// profile. It is used for read/control paths that must keep working after the
// installed CLI has changed: the controller's build is older than the current
// binary, but its own authenticated HTTP API is still valid.
type directController struct {
	client *http.Client
	origin string
}

func openDirectController(ctx context.Context, profile string) (*directController, error) {
	raw, err := os.ReadFile(filepath.Join(profile, "control.json"))
	if err != nil {
		return nil, errors.New("实例控制器没有运行")
	}
	var control instanceControl
	if json.Unmarshal(raw, &control) != nil || control.Port < 1 || control.Port > 65535 || control.Token == "" {
		return nil, errors.New("实例控制器地址无效")
	}
	origin := fmt.Sprintf("http://localhost:%d", control.Port)
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	c := &directController{client: &http.Client{Jar: jar, Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       12 * time.Second}, origin: origin}
	launch, _, err := c.do(ctx, http.MethodPost, "/api/launch", map[string]string{"token": control.Token})
	if err != nil {
		return nil, err
	}
	var entry struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(launch, &entry) != nil {
		return nil, errors.New("实例控制器没有返回入口")
	}
	address, err := url.Parse(entry.URL)
	if err != nil || address.Scheme != "http" || address.Hostname() != "localhost" || address.Port() != strconv.Itoa(control.Port) || address.User != nil || address.Fragment == "" {
		return nil, errors.New("实例控制器返回了无效入口")
	}
	if _, _, err = c.do(ctx, http.MethodPost, "/api/session", map[string]string{"token": address.Fragment}); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *directController) do(ctx context.Context, method, path string, body any) ([]byte, int, error) {
	var reader io.Reader
	if body != nil && method != http.MethodGet && method != http.MethodHead {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		reader = strings.NewReader(string(data))
	}
	req, err := http.NewRequestWithContext(ctx, method, c.origin+path, reader)
	if err != nil {
		return nil, 0, err
	}
	if reader != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Origin", c.origin)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if readErr != nil {
		return nil, resp.StatusCode, readErr
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return data, resp.StatusCode, fmt.Errorf("实例控制器返回 HTTP %d", resp.StatusCode)
	}
	return data, resp.StatusCode, nil
}
