package hubserver

import (
	"testing"
	"time"
)

func TestParseInstanceGateView(t *testing.T) {
	now := time.Date(2026, 12, 9, 13, 45, 0, 0, time.UTC)

	t.Run("open gate with future deadline", func(t *testing.T) {
		raw := []byte(`{"safety":{"gate":{"mode":"open","until":"2026-12-09T13:47:00Z"}}}`)
		mode, summary := parseInstanceGateView(raw, now)
		if mode != "open" || summary != "" {
			t.Fatalf("got mode=%q summary=%q, want open empty", mode, summary)
		}
	})

	t.Run("closed gate uses structured interruption summary", func(t *testing.T) {
		raw := []byte(`{"safety":{"gate":{"mode":"closed","until":"2026-12-09T13:45:00Z","reason":"raw error"}},"network_interruption":{"summary":"当前代理节点无响应或连接中断"}}`)
		mode, summary := parseInstanceGateView(raw, now)
		if mode != "closed" || summary != "当前代理节点无响应或连接中断" {
			t.Fatalf("got mode=%q summary=%q", mode, summary)
		}
	})

	t.Run("manual paused closed gate", func(t *testing.T) {
		raw := []byte(`{"network_paused":true,"safety":{"gate":{"mode":"closed","until":"2026-12-09T13:45:00Z"}}}`)
		mode, summary := parseInstanceGateView(raw, now)
		if mode != "closed" || summary != "外网已手动暂停" {
			t.Fatalf("got mode=%q summary=%q", mode, summary)
		}
	})

	t.Run("expired open lease treated as closed", func(t *testing.T) {
		raw := []byte(`{"safety":{"gate":{"mode":"open","until":"2026-12-09T13:44:00Z","reason":"宿主出口采样失败，外网已暂停"}}}`)
		mode, summary := parseInstanceGateView(raw, now)
		if mode != "closed" || summary != "当前代理节点无响应或连接中断" {
			t.Fatalf("got mode=%q summary=%q", mode, summary)
		}
	})
}
