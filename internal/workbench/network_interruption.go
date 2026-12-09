package workbench

import (
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

// Diagnostic evidence only. The gate remains the sole owner of permission.
type networkInterruption struct {
	runID, configuration string
	ClosedAt             *time.Time `json:"closed_at,omitempty"`
	Reason               string     `json:"reason,omitempty"`
	Category             string     `json:"category,omitempty"`
	Summary              string     `json:"summary,omitempty"`
	SuggestedAction      string     `json:"suggested_action,omitempty"`
	LastCheckedAt        *time.Time `json:"last_checked_at,omitempty"`
	LastError            string     `json:"last_error,omitempty"`
	Next                 *time.Time `json:"next,omitempty"`
	RecoveryStatus       string     `json:"recovery_status,omitempty"`
}

func classifyNetworkInterruption(reason, lastError string, paused bool) (category, summary, suggestedAction string) {
	if paused {
		return "manual_paused", "外网已手动暂停", "点击「立即重检」即可恢复外网连接。"
	}
	combined := strings.TrimSpace(lastError + "\n" + reason)
	switch {
	case containsAnyText(combined, "出口不符合", "出口规则", "出口地区", "静态 IP", "中国大陆", "exit_consistency", "已保存规则"):
		return "exit_policy_mismatch", "当前出口 IP 或地区不符合已保存规则", "可切换到符合规则的代理节点，或在「出口规则」中调整后重新检测。"
	case containsAnyText(combined, "授权已到期", "未能续期", "lease"):
		return "lease_expired", "联网安全许可已到期，正在等待重检", "等待自动重检完成，或点击「立即重检」手动恢复。"
	case containsAnyText(combined, "配置与运行环境不一致", "运行配置已变化", "配置已变化"):
		return "config_changed", "代理或网络配置已变更，需重新应用", "应用最新网络设置后点击「重新检测」。"
	case containsAnyText(combined, "时区", "语言", "浏览器配置检查未通过", "guest observation"):
		return "guest_mismatch", "环境时区或语言校验未通过", "点击「立即重检」核对环境配置，必要时重启实例。"
	case containsAnyText(combined, "宿主出口采样失败", "代理", "TLS", "503", "连接在返回完整结果前中断", "测速超时", "proxy_transport", "DNS", "SOCKS5", "节点", "出口 IP"):
		return "proxy_unreachable", "当前代理节点无响应或连接中断", "可先点击「立即重检」；若仍失败，请在代理设置中测速或切换可用节点。"
	default:
		return "check_failed", "联网与隔离检查未通过，外网保持关闭", "查看下方检查项详情，处理异常项后点击「重新检测」。"
	}
}

func containsAnyText(s string, needles ...string) bool {
	if s == "" {
		return false
	}
	lower := strings.ToLower(s)
	for _, needle := range needles {
		if strings.Contains(s, needle) || strings.Contains(lower, strings.ToLower(needle)) {
			return true
		}
	}
	return false
}

// Called when publishing an accepted gate state, with s.mu held. A status poll
// after a controller restart cannot identify the first reason of an old closure.
func (s *Server) observeInterruptionLocked(old *cage.GateStatus, state cage.GateStatus) string {
	incident := s.safety.interruption
	if s.networkPaused || s.closing || (incident != nil && (incident.runID != state.RunID || incident.configuration != state.Configuration)) {
		s.safety.interruption = nil
		return ""
	}
	at := state.ChangedAt
	if incident != nil && state.Mode == cage.GateOpen {
		s.safety.interruption = nil
		return "reopened" + transitionTime(at)
	}
	if old == nil || old.Mode != cage.GateOpen || state.Mode != cage.GateClosed || old.RunID != state.RunID || old.Configuration != state.Configuration || state.Epoch != old.Epoch+1 {
		return ""
	}
	incident = &networkInterruption{runID: state.RunID, configuration: state.Configuration, Reason: diagnostics.Redact(state.Reason)}
	if !at.IsZero() {
		incident.ClosedAt = &at
	}
	s.safety.interruption = incident
	return "closed" + transitionTime(at) + " reason=" + incident.Reason
}

func transitionTime(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return " at=" + at.UTC().Format(time.RFC3339Nano)
}

// next is zero for a user-requested check that has no retry scheduled here.
func (s *Server) recordInterruptionCheckLocked(incident *networkInterruption, message string, next time.Time) {
	now := time.Now()
	incident.LastCheckedAt, incident.LastError = &now, message
	event := "recheck_failed"
	if !next.IsZero() {
		event += " next=" + next.UTC().Format(time.RFC3339Nano)
	}
	_ = diagnostics.New(s.profile).Record("warn", "network-interruption", event+" reason="+message)
}

// Copy scheduling data from the current recovery only: a manual action can
// supersede its timer between status polls.
func (s *Server) interruptionStatusLocked(now time.Time) *networkInterruption {
	gate := s.safety.Gate
	if gate == nil || s.networkPaused || s.closing || gate.Mode == cage.GateOpen {
		return nil
	}
	recovery, next := s.networkRecoveryStatusLocked(now)
	current := s.safety.interruption
	if current == nil && recovery == "" {
		return nil
	}
	var view networkInterruption
	if current != nil {
		view = *current
	}
	reasonForClass := view.Reason
	if reasonForClass == "" {
		reasonForClass = gate.Reason
		if reasonForClass == "" {
			reasonForClass = s.safety.Error
		}
	}
	view.Category, view.Summary, view.SuggestedAction = classifyNetworkInterruption(reasonForClass, view.LastError, false)
	view.RecoveryStatus = recovery
	view.Next = next
	return &view
}
