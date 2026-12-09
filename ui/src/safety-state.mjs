export function isSafetyCheckMessage(message) {
  return typeof message === "string" && /关键(?:检查|检测)(?:尚未|未|失败|证据不完整)|完成关键检查|外网(?:未放行|保持关闭)|浏览器配置检查未通过/.test(message);
}

export function networkState(status, now = Date.now()) {
  if (!status?.vm_running) return { mode: "stopped", label: "环境已停止" };
  const gate = status.safety?.gate;
  if (!gate) return { mode: "unknown", label: "外网状态待确认" };
  const until = Date.parse(gate.until);
  if (gate.mode === "open" && Number.isFinite(until) && until > now)
    return { mode: "open", label: "外网已放行" };
  if (gate.mode === "checking" && Number.isFinite(until) && until > now)
    return { mode: "checking", label: "正在检查" };
  if (gate.mode === "closed" || (Number.isFinite(until) && until <= now))
    return { mode: "closed", label: "外网已关闭" };
  return { mode: "unknown", label: "外网状态待确认" };
}

export function classifyNetworkClosureReason(reason = "", lastError = "", paused = false) {
  if (paused) {
    return {
      category: "manual_paused",
      summary: "外网已手动暂停",
      suggestedAction: "点击「立即重检」即可恢复外网连接。",
    };
  }
  const combined = `${lastError || ""}\n${reason || ""}`.trim();
  const lower = combined.toLowerCase();
  const has = (...needles) => needles.some((n) => combined.includes(n) || lower.includes(n.toLowerCase()));
  if (has("出口不符合", "出口规则", "出口地区", "静态 IP", "中国大陆", "exit_consistency", "已保存规则")) {
    return {
      category: "exit_policy_mismatch",
      summary: "当前出口 IP 或地区不符合已保存规则",
      suggestedAction: "可切换到符合规则的代理节点，或在「出口规则」中调整后重新检测。",
    };
  }
  if (has("授权已到期", "未能续期", "lease")) {
    return {
      category: "lease_expired",
      summary: "联网安全许可已到期，正在等待重检",
      suggestedAction: "等待自动重检完成，或点击「立即重检」手动恢复。",
    };
  }
  if (has("配置与运行环境不一致", "运行配置已变化", "配置已变化")) {
    return {
      category: "config_changed",
      summary: "代理或网络配置已变更，需重新应用",
      suggestedAction: "应用最新网络设置后点击「重新检测」。",
    };
  }
  if (has("时区", "语言", "浏览器配置检查未通过", "guest observation")) {
    return {
      category: "guest_mismatch",
      summary: "环境时区或语言校验未通过",
      suggestedAction: "点击「立即重检」核对环境配置，必要时重启实例。",
    };
  }
  if (has("宿主出口采样失败", "代理", "TLS", "503", "连接在返回完整结果前中断", "测速超时", "proxy_transport", "DNS", "SOCKS5", "节点", "出口 IP")) {
    return {
      category: "proxy_unreachable",
      summary: "当前代理节点无响应或连接中断",
      suggestedAction: "可先点击「立即重检」；若仍失败，请在代理设置中测速或切换可用节点。",
    };
  }
  return {
    category: "check_failed",
    summary: "联网与隔离检查未通过，外网保持关闭",
    suggestedAction: "查看下方检查项详情，处理异常项后点击「重新检测」。",
  };
}

export function describeNetworkClosure(status) {
  const interruption = status?.network_interruption || null;
  const paused = Boolean(status?.network_paused);
  const rawReason = interruption?.reason || status?.network_error || status?.safety?.error || status?.safety?.gate?.reason || "";
  const rawLastError = interruption?.last_error || "";
  const fallback = classifyNetworkClosureReason(rawReason, rawLastError, paused);
  const useBackend = !paused && Boolean(interruption?.summary);
  const category = useBackend && interruption?.category ? interruption.category : fallback.category;
  const summary = useBackend ? interruption.summary : fallback.summary;
  const suggestedAction = (useBackend && interruption?.suggested_action) || fallback.suggestedAction;
  const details = [];
  if (interruption?.reason) details.push(interruption.reason);
  if (interruption?.last_error && interruption.last_error !== interruption.reason) {
    details.push(interruption.last_error);
  }
  if (!details.length && rawReason) {
    details.push(rawReason);
  }
  return {
    category,
    summary,
    suggestedAction,
    detail: details.join("\n"),
    recoveryText: (!paused && interruption?.recovery_status) || "",
    autoRecheckAt: (!paused && interruption?.next) || null,
  };
}

export function canonicalExitPolicy(value = {}) {
  return {
    mode: value.mode || "dynamic",
    scope: value.scope || "country",
    ip: (value.ip || "").trim(),
    country_code: (value.country_code || "").trim().toUpperCase(),
    region: (value.region || "").trim().replace(/\s+/g, " "),
    city: (value.city || "").trim().replace(/\s+/g, " "),
  };
}

export function reportForSharing(report) {
  return {
    policy: report.policy,
    created_at: report.created_at,
    checks: report.checks,
    scope: "采样与运行时策略检查；不代表平台账号资格或完整虚拟化审计",
  };
}

export function isGuestLocalURL(value) {
  if (value === "about:blank") return true;
  try {
    const url = new URL(value);
    return (
      ["http:", "https:"].includes(url.protocol) &&
      ["localhost", "127.0.0.1", "[::1]"].includes(url.hostname)
    );
  } catch {
    return false;
  }
}
