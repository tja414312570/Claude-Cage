package apps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/sealed"
)

// Provider is an AI model service with an OpenAI-compatible
// /chat/completions endpoint. Its key stays in the Hub: scripts name the
// provider and never see the key.
type Provider struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	BaseURL string `json:"base_url"`
	Model   string `json:"model"`
	APIKey  string `json:"api_key,omitempty"`
}

// ProviderView is a provider without its key.
type ProviderView struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	BaseURL string `json:"base_url"`
	Model   string `json:"model"`
	HasKey  bool   `json:"has_key"`
}

// The presets shown before the user configures anything.
var presetProviders = []Provider{
	{ID: "deepseek", Name: "DeepSeek", BaseURL: "https://api.deepseek.com", Model: "deepseek-chat"},
}

var providerID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

func (e *Engine) loadProviders() ([]Provider, error) {
	var list []Provider
	key, err := e.secretKey()
	if err != nil {
		return nil, fmt.Errorf("无法读取 AI 服务配置：%w", err)
	}
	found, err := sealed.Open(e.dir("providers.json"), key, providersDomain, sealedLimit, &list)
	if err != nil && !errors.Is(err, sealed.ErrNotSealed) {
		return nil, fmt.Errorf("无法读取 AI 服务配置：%w", err)
	}
	if !found {
		// A file written before sealing is read once and sealed again.
		raw, readErr := os.ReadFile(e.dir("providers.json"))
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			return nil, readErr
		}
		if readErr == nil {
			if json.Unmarshal(raw, &list) != nil {
				return nil, errors.New("AI 服务配置文件损坏；现有文件未修改")
			}
			if err = e.saveProviders(list); err != nil {
				return nil, err
			}
		}
	}
	if list == nil {
		list = append([]Provider{}, presetProviders...)
	}
	return list, nil
}

func (e *Engine) saveProviders(list []Provider) error {
	key, err := e.secretKey()
	if err != nil {
		return err
	}
	return sealed.Seal(e.dir("providers.json"), key, providersDomain, sealedLimit, list)
}

// Providers lists AI providers without keys.
func (e *Engine) Providers() ([]ProviderView, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	list, err := e.loadProviders()
	if err != nil {
		return nil, err
	}
	out := make([]ProviderView, 0, len(list))
	for _, p := range list {
		out = append(out, ProviderView{ID: p.ID, Name: p.Name, BaseURL: p.BaseURL, Model: p.Model, HasKey: p.APIKey != ""})
	}
	return out, nil
}

// SaveProvider adds or changes a provider. An empty key keeps the stored one.
func (e *Engine) SaveProvider(p Provider) ([]ProviderView, error) {
	p.ID = strings.TrimSpace(p.ID)
	p.Name = strings.TrimSpace(p.Name)
	p.BaseURL = strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	p.Model = strings.TrimSpace(p.Model)
	p.APIKey = strings.TrimSpace(p.APIKey)
	switch {
	case !providerID.MatchString(p.ID):
		return nil, errors.New("服务 id 只能用小写字母、数字和连字符")
	case p.Name == "" || len([]rune(p.Name)) > 60:
		return nil, errors.New("请填写服务名称，最多 60 个字符")
	case p.Model == "" || len(p.Model) > 120:
		return nil, errors.New("请填写默认模型")
	case len(p.APIKey) > 4096 || strings.ContainsAny(p.APIKey, "\r\n"):
		return nil, errors.New("API Key 无效")
	}
	u, err := url.Parse(p.BaseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" {
		return nil, errors.New("接口地址需要是 http 或 https 地址，例如 https://api.deepseek.com")
	}
	e.mu.Lock()
	list, err := e.loadProviders()
	if err == nil {
		found := false
		for i := range list {
			if list[i].ID == p.ID {
				if p.APIKey == "" {
					p.APIKey = list[i].APIKey
				}
				list[i] = p
				found = true
			}
		}
		if !found {
			if len(list) >= 20 {
				err = errors.New("最多 20 个 AI 服务")
			} else {
				list = append(list, p)
			}
		}
		if err == nil {
			err = e.saveProviders(list)
		}
		if err == nil {
			e.rememberSecretLocked(p.APIKey)
		}
	}
	e.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return e.Providers()
}

// RemoveProvider deletes a provider, or clears only its key.
func (e *Engine) RemoveProvider(id string, keyOnly bool) ([]ProviderView, error) {
	e.mu.Lock()
	list, err := e.loadProviders()
	if err == nil {
		next := list[:0]
		found := false
		for _, p := range list {
			if p.ID == id {
				found = true
				if keyOnly {
					p.APIKey = ""
					next = append(next, p)
				}
				continue
			}
			next = append(next, p)
		}
		if !found {
			err = errors.New("没有这个 AI 服务")
		} else {
			err = e.saveProviders(next)
		}
	}
	e.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return e.Providers()
}

func (e *Engine) providerKeys() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	list, _ := e.loadProviders()
	var keys []string
	for _, p := range list {
		if p.APIKey != "" {
			keys = append(keys, p.APIKey)
		}
	}
	return keys
}

type chatInput struct {
	Provider    string            `json:"provider,omitempty"`
	Model       string            `json:"model,omitempty"`
	Messages    []json.RawMessage `json:"messages"`
	JSON        bool              `json:"json,omitempty"`
	Temperature *float64          `json:"temperature,omitempty"`
	MaxTokens   int               `json:"max_tokens,omitempty"`
	TimeoutSecs int               `json:"timeout_seconds,omitempty"`
}

func (rc *runCtx) chat(ctx context.Context, params json.RawMessage) (any, error) {
	in, err := decode[chatInput](params)
	if err != nil {
		return nil, err
	}
	if len(in.Messages) == 0 || len(in.Messages) > 200 {
		return nil, errors.New("messages 需要 1 到 200 条")
	}
	for _, raw := range in.Messages {
		var m struct {
			Role string `json:"role"`
		}
		if json.Unmarshal(raw, &m) != nil || (m.Role != "system" && m.Role != "user" && m.Role != "assistant") {
			return nil, errors.New("每条 message 需要 role 为 system、user 或 assistant")
		}
	}
	rc.e.mu.Lock()
	list, err := rc.e.loadProviders()
	rc.e.mu.Unlock()
	if err != nil {
		return nil, err
	}
	var p *Provider
	for i := range list {
		if in.Provider == "" && list[i].APIKey != "" || in.Provider != "" && list[i].ID == in.Provider {
			p = &list[i]
			break
		}
	}
	if p == nil {
		if in.Provider == "" {
			return nil, errors.New("还没有配置 AI 服务：请在管理中心的“应用 → AI 服务”里填写 API Key")
		}
		return nil, fmt.Errorf("没有 AI 服务“%s”", in.Provider)
	}
	if p.APIKey == "" {
		return nil, fmt.Errorf("AI 服务“%s”还没有填写 API Key", p.Name)
	}
	model := in.Model
	if model == "" {
		model = p.Model
	}
	body := map[string]any{"model": model, "messages": in.Messages}
	if in.JSON {
		body["response_format"] = map[string]string{"type": "json_object"}
	}
	if in.Temperature != nil {
		body["temperature"] = *in.Temperature
	}
	if in.MaxTokens > 0 {
		body["max_tokens"] = in.MaxTokens
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	if len(data) > 8<<20 {
		return nil, errors.New("请求超过 8 MB")
	}
	timeout := time.Duration(in.TimeoutSecs) * time.Second
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, min(timeout, 10*time.Minute))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.BaseURL+"/chat/completions", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.APIKey)
	client := rc.e.aiClient()
	started := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("AI 服务“%s”请求失败：%v", p.Name, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var reply struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content,omitempty"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage json.RawMessage `json:"usage"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &reply)
	if resp.StatusCode != http.StatusOK || len(reply.Choices) == 0 {
		msg := strings.TrimSpace(string(raw))
		if reply.Error != nil && reply.Error.Message != "" {
			msg = reply.Error.Message
		}
		if len(msg) > 500 {
			msg = msg[:500]
		}
		return nil, fmt.Errorf("AI 服务“%s”返回 HTTP %d：%s", p.Name, resp.StatusCode, msg)
	}
	choice := reply.Choices[0]
	out := map[string]any{
		"text": choice.Message.Content, "model": reply.Model, "provider": p.ID,
		"finish_reason": choice.FinishReason, "usage": reply.Usage, "ms": time.Since(started).Milliseconds(),
	}
	if choice.Message.ReasoningContent != "" {
		out["reasoning"] = choice.Message.ReasoningContent
	}
	if in.JSON {
		var v any
		text := strings.TrimSpace(choice.Message.Content)
		text = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(text, "```json"), "```"), "```")
		if json.Unmarshal([]byte(strings.TrimSpace(text)), &v) == nil {
			out["json"] = v
		} else {
			out["json"] = nil
		}
	}
	rc.e.log(rc.run, "info", fmt.Sprintf("AI：%s / %s，用时 %.1f 秒", p.Name, model, time.Since(started).Seconds()))
	return out, nil
}

func (e *Engine) aiClient() *http.Client {
	if e.AI != nil {
		return e.AI
	}
	e.clientMu.Lock()
	defer e.clientMu.Unlock()
	if e.aiDefault == nil {
		e.aiDefault = &http.Client{Transport: &http.Transport{
			Proxy: nil, TLSHandshakeTimeout: 15 * time.Second,
			MaxIdleConns: 20, MaxIdleConnsPerHost: 10, IdleConnTimeout: 60 * time.Second,
		}}
	}
	return e.aiDefault
}

// ProviderTestResult summarizes a lightweight connectivity check against a
// configured AI provider.
type ProviderTestResult struct {
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latency_ms"`
	Model     string `json:"model"`
	Message   string `json:"message"`
}

// TestProvider verifies that the stored provider configuration and API key can
// complete a minimal chat completion call.
func (e *Engine) TestProvider(ctx context.Context, id string) (ProviderTestResult, error) {
	id = strings.TrimSpace(id)
	e.mu.Lock()
	list, err := e.loadProviders()
	e.mu.Unlock()
	if err != nil {
		return ProviderTestResult{}, err
	}
	var p *Provider
	for i := range list {
		if list[i].ID == id {
			p = &list[i]
			break
		}
	}
	if p == nil {
		return ProviderTestResult{}, fmt.Errorf("没有 AI 服务“%s”", id)
	}
	if p.APIKey == "" {
		return ProviderTestResult{}, fmt.Errorf("AI 服务“%s”还没有填写 API Key", p.Name)
	}
	body, err := json.Marshal(map[string]any{
		"model":      p.Model,
		"messages":   []map[string]string{{"role": "user", "content": "ping"}},
		// OpenAI Responses-compatible backends enforce a minimum of 16 output tokens.
		"max_tokens": 16,
	})
	if err != nil {
		return ProviderTestResult{}, err
	}
	testCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(testCtx, http.MethodPost, p.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return ProviderTestResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.APIKey)
	started := time.Now()
	resp, err := e.aiClient().Do(req)
	latency := time.Since(started).Milliseconds()
	if err != nil {
		msg := strings.ReplaceAll(err.Error(), p.APIKey, "******")
		return ProviderTestResult{OK: false, LatencyMS: latency, Model: p.Model, Message: msg}, nil
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return ProviderTestResult{OK: true, LatencyMS: latency, Model: p.Model, Message: "连接正常"}, nil
	}
	var errReply struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &errReply)
	msg := strings.TrimSpace(string(raw))
	if errReply.Error != nil && errReply.Error.Message != "" {
		msg = errReply.Error.Message
	}
	msg = strings.ReplaceAll(msg, p.APIKey, "******")
	if len(msg) > 200 {
		msg = msg[:200]
	}
	if msg == "" {
		msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
	} else {
		msg = fmt.Sprintf("HTTP %d：%s", resp.StatusCode, msg)
	}
	return ProviderTestResult{OK: false, LatencyMS: latency, Model: p.Model, Message: msg}, nil
}
