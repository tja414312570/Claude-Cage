(() => {
  const APP_NAME = "mcp-test";
  const CONFIG_KEY = "cage-mcp-test-config-v2";
  const STATE_LABEL = {
    running: "进行中",
    succeeded: "已完成",
    failed: "失败",
    canceled: "已取消",
    interrupted: "已中断",
  };
  const FLOW_LABEL = {
    full: "完整流程",
    proton_only: "仅 Proton",
    claude_only: "已有 Proton 补注册 Claude",
  };
  const INST_MODE_LABEL = {
    auto_rolling: "自动启停轮换",
    running_only: "仅运行中实例",
    selected: "指定实例",
  };
  const STAGE_LABEL = {
    unverified_proton: "待探测",
    needs_recovery: "待绑密保",
    needs_claude: "待补 Claude",
    needs_check: "待检测",
    banned: "已封禁",
    complete: "已就绪",
  };

  const el = id => document.getElementById(id);
  const launcherView = el("launcher-view");
  const monitorView = el("monitor-view");
  const alertBox = el("alert-box");
  const instancesPill = el("instances-pill");
  const accountsPill = el("accounts-pill");
  const recentList = el("recent-list");
  const importForm = el("import-form");
  const batchForm = el("batch-form");
  const resumeForm = el("resume-form");

  let activeRunId = "";
  let activeRunState = "";
  let activeRunPaused = false;
  let dismissedRunId = "";
  let latestRuns = [];
  let pollTimer = null;
  let syncTimer = null;
  let leaseTimer = null;
  let syncTick = 0;
  let uiSaveTimer = null;
  let lastLocalEditAt = 0;
  let lastRemoteDigest = "";
  let afterSeq = 0;
  let logEntries = [];
  let cachedInstances = [];
  let cachedAccounts = [];
  let cachedProviders = [];
  let cachedAppMeta = null;
  let cachedMailStatus = null;
  let hasLease = false;

  const isDesktopWindow = Boolean(typeof window !== "undefined" && window.chrome?.webview?.postMessage);
  const CLIENT_ID = isDesktopWindow
    ? "desktop-cage-window"
    : (typeof crypto !== "undefined" && crypto.randomUUID ? crypto.randomUUID() : `win-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`);
  const CLIENT_LABEL = isDesktopWindow ? "桌面窗口 (Cage)" : "浏览器标签页";
  const singletonOverlay = el("singleton-overlay");
  const singletonTitle = el("singleton-title");
  const singletonDesc = el("singleton-desc");
  const takeoverBtn = el("takeover-btn");
  const closeDupBtn = el("close-dup-btn");

  function defaultConfig() {
    return {
      ai_assist: true,
      ai_provider: "",
      ai_user_prompt: "",
      flow_mode: "full",
      instance_mode: "auto_rolling",
      target_count: 2,
      concurrency: 2,
      max_accounts_per_instance: 1,
      ip_quota_window_hours: 24,
      ip_quota_max_count: 3,
      bad_ip_policy: "transfer",
      auto_retry_rounds: 1,
      instance_group: "",
      instance_country: "",
      instance_tag: "",
      stop_when_done: true,
      reset_browser: true,
      test_after: true,
      instances: [],
      res_stages: ["unverified_proton", "needs_recovery", "needs_claude", "needs_check"],
      res_unverified_policy: "mark_invalid",
      res_concurrency: 2,
      res_max_per_inst: 1,
      res_ip_window: 24,
      res_ip_max: 3,
      res_bad_ip_policy: "transfer",
      res_auto_switch_ip: true,
      res_auto_retry: 1,
      res_ip_change_policy: "same_country",
      res_instance_group: "",
      res_instance_country: "",
      res_instance_tag: "",
      res_instance_mode: "auto_rolling",
      res_instances: [],
      res_stop_done: true,
      res_include_invalid: false,
      res_usernames: [],
      chk_proton: false,
      chk_recovery: false,
      chk_claude: false,
      chk_session: true,
      chk_ip_change_policy: "same_country",
      chk_instance_group: "",
    };
  }

  function mergeConfig(raw) {
    const defaults = defaultConfig();
    if (!raw || typeof raw !== "object") return defaults;
    const merged = {
      ...defaults,
      ...raw,
      instances: Array.isArray(raw.instances) ? raw.instances : [],
      res_instances: Array.isArray(raw.res_instances) ? raw.res_instances : [],
      res_stages: Array.isArray(raw.res_stages) ? raw.res_stages : defaults.res_stages,
      res_usernames: Array.isArray(raw.res_usernames) ? raw.res_usernames : [],
    };
    if (!raw.res_bad_ip_policy && raw.res_auto_switch_ip === false) {
      merged.res_bad_ip_policy = "skip";
    }
    if (merged.bad_ip_policy !== "skip") merged.bad_ip_policy = "transfer";
    if (merged.res_bad_ip_policy !== "skip") merged.res_bad_ip_policy = "transfer";
    merged.res_auto_switch_ip = merged.res_bad_ip_policy === "transfer";
    return merged;
  }

  function loadStoredConfig() {
    try {
      return mergeConfig(JSON.parse(localStorage.getItem(CONFIG_KEY) || "{}"));
    } catch {
      return defaultConfig();
    }
  }

  let cfg = loadStoredConfig();

  function saveStoredConfig() {
    lastLocalEditAt = Date.now();
    try {
      localStorage.setItem(CONFIG_KEY, JSON.stringify(cfg));
    } catch {}
    if (uiSaveTimer) clearTimeout(uiSaveTimer);
    uiSaveTimer = setTimeout(() => {
      uiSaveTimer = null;
      const snapshot = JSON.stringify(cfg);
      lastRemoteDigest = snapshot;
      api(`/apps/ui-state/${encodeURIComponent(APP_NAME)}`, cfg).catch(() => {});
    }, 220);
  }

  function applyRemoteUIState(raw) {
    if (!raw || typeof raw !== "object" || Object.keys(raw).length === 0) return false;
    const digest = JSON.stringify(raw);
    if (digest === lastRemoteDigest) return false;
    lastRemoteDigest = digest;
    cfg = mergeConfig(raw);
    try {
      localStorage.setItem(CONFIG_KEY, JSON.stringify(cfg));
    } catch {}
    return true;
  }

  async function api(path, body) {
    const res = await fetch(`/api${path}`, {
      method: body !== undefined ? "POST" : "GET",
      credentials: "same-origin",
      headers: body !== undefined ? { "Content-Type": "application/json" } : undefined,
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
    const text = await res.text();
    if (!res.ok) {
      let msg = text;
      try { msg = JSON.parse(text).error || text; } catch {}
      throw new Error(msg || `HTTP ${res.status}`);
    }
    return text ? JSON.parse(text) : {};
  }

  function showAlert(msg) {
    alertBox.textContent = msg || "";
    alertBox.hidden = !msg;
  }

  function formatTime(iso) {
    if (!iso) return "";
    const d = new Date(iso);
    return Number.isNaN(d.getTime()) ? String(iso) : d.toLocaleString();
  }

  function clampInt(val, fallback, min, max) {
    const n = Number(val);
    if (!Number.isFinite(n)) return fallback;
    return Math.min(max, Math.max(min, Math.trunc(n)));
  }

  function isRunning(inst) {
    return Boolean(inst?.running || inst?.status === "running" || (inst?.state?.service && inst?.state?.vm));
  }

  function classifyAccountClient(acc) {
    if (!acc) return "unverified_proton";
    if (acc.banned === true) return "banned";
    const keyExpired = acc.claude_session_key_expires
      ? (Number.isFinite(Date.parse(String(acc.claude_session_key_expires))) && Date.parse(String(acc.claude_session_key_expires)) <= Date.now())
      : false;
    const keyInvalid = acc.check_state === "密钥无效" || acc.tester_status === "invalid" || keyExpired;
    const hasKey = Boolean(acc.claude_session_key) && !keyInvalid;
    const hasRecVerified = Boolean(acc.recovery_email && (acc.recovery_email_verified !== false || Boolean(acc.claude_session_key) || acc.claude));
    const protonDone = Boolean(acc.proton_verified || acc.nickname || hasRecVerified || acc.claude || Boolean(acc.claude_session_key));
    if (!protonDone) return "unverified_proton";
    if (!acc.recovery_email || acc.recovery_email_verified === false) return "needs_recovery";
    if (!hasKey) return "needs_claude";
    if (!acc.checked_at || !acc.check_state || acc.check_state === "未检测") return "needs_check";
    return "complete";
  }

  function computeInstanceStats() {
    const map = new Map();
    for (const r of cachedAccounts) {
      const id = String(r?.instance_id || "").trim();
      if (!id) continue;
      const item = map.get(id) || { total: 0, claudeDone: 0, pendingClaude: 0 };
      item.total += 1;
      if (r?.claude_session_key || r?.claude_registered) {
        item.claudeDone += 1;
      } else if (r?.recovery_email || r?.password) {
        item.pendingClaude += 1;
      }
      map.set(id, item);
    }
    return map;
  }

  function matchesPoolFilter(inst, group, country, tag) {
    if (!inst) return false;
    const g = String(group || "").trim();
    if (g) {
      const ig = String(inst?.group || "").trim();
      if (g === "__ungrouped__") {
        if (ig !== "") return false;
      } else if (ig.toLowerCase() !== g.toLowerCase()) {
        return false;
      }
    }
    const c = String(country || "").trim().toUpperCase();
    if (c) {
      const ic = String(inst?.exit_country || "").trim().toUpperCase();
      if (!ic || ic !== c) return false;
    }
    const t = String(tag || "").trim();
    if (t) {
      const tags = Array.isArray(inst?.tags) ? inst.tags : [];
      if (!tags.some(x => String(x || "").trim().toLowerCase() === t.toLowerCase())) return false;
    }
    return true;
  }

  function batchPoolInstances() {
    return cachedInstances.filter(inst =>
      matchesPoolFilter(inst, cfg.instance_group, cfg.instance_country, cfg.instance_tag),
    );
  }

  function resumePoolInstances() {
    return cachedInstances.filter(inst =>
      matchesPoolFilter(inst, cfg.res_instance_group, cfg.res_instance_country, cfg.res_instance_tag),
    );
  }

  function computeEligible() {
    const stats = computeInstanceStats();
    const selectedSet = new Set(cfg.instances || []);
    let eligibleInstances = 0;
    let totalSlots = 0;
    for (const inst of batchPoolInstances()) {
      if (cfg.instance_mode === "running_only" && !isRunning(inst)) continue;
      if (cfg.instance_mode === "selected" && !selectedSet.has(inst.id)) continue;
      const st = stats.get(inst.id) || { total: 0, claudeDone: 0, pendingClaude: 0 };
      let slots = Math.max(0, cfg.max_accounts_per_instance - st.total);
      if (cfg.flow_mode === "claude_only") {
        slots = Math.min(st.pendingClaude, Math.max(0, cfg.max_accounts_per_instance - st.claudeDone));
      }
      if (slots > 0) {
        eligibleInstances += 1;
        totalSlots += slots;
      }
    }
    return { eligibleInstances, totalSlots };
  }

  function syncAiBar() {
    el("cfg-ai-assist").checked = Boolean(cfg.ai_assist);
    const promptEl = el("cfg-ai-user-prompt");
    if (promptEl) promptEl.value = cfg.ai_user_prompt || "";
    const sel = el("cfg-ai-provider");
    const hint = el("ai-provider-hint");
    sel.replaceChildren();
    const ready = cachedProviders.filter(p => p.has_key);

    const autoOpt = document.createElement("option");
    autoOpt.value = "";
    autoOpt.textContent = ready.length
      ? `自动选择（默认 ${ready[0].name} · ${ready[0].model}）`
      : "未检测到已填 Key 的 AI 服务";
    sel.appendChild(autoOpt);

    for (const p of cachedProviders) {
      const opt = document.createElement("option");
      opt.value = p.id;
      opt.textContent = `${p.name} (${p.model})${p.has_key ? "" : " - 未填 Key"}`;
      opt.disabled = !p.has_key;
      sel.appendChild(opt);
    }
    sel.value = ready.some(p => p.id === cfg.ai_provider) ? cfg.ai_provider : "";
    sel.disabled = !cfg.ai_assist;
    if (cfg.ai_assist && ready.length === 0) {
      hint.textContent = "请在管理中心「应用中心 → AI 服务」配置接口与 Key";
      hint.hidden = false;
    } else {
      hint.hidden = true;
    }
  }

  function syncBatchUI() {
    el("cfg-flow").value = cfg.flow_mode;
    el("cfg-instance-mode").value = cfg.instance_mode;
    el("cfg-target").value = String(cfg.target_count);
    el("cfg-concurrency").value = String(cfg.concurrency);
    el("cfg-max-per-inst").value = String(cfg.max_accounts_per_instance);
    el("cfg-ip-window").value = String(clampInt(cfg.ip_quota_window_hours, 24, 1, 168));
    el("cfg-ip-max").value = String(clampInt(cfg.ip_quota_max_count, 3, 0, 20));
    el("cfg-bad-ip-policy").value = cfg.bad_ip_policy === "skip" ? "skip" : "transfer";
    el("cfg-auto-retry").value = String(clampInt(cfg.auto_retry_rounds, 1, 0, 3));
    if (el("cfg-instance-group")) el("cfg-instance-group").value = cfg.instance_group || "";
    if (el("cfg-instance-country")) el("cfg-instance-country").value = cfg.instance_country || "";
    if (el("cfg-instance-tag")) el("cfg-instance-tag").value = cfg.instance_tag || "";
    el("cfg-stop-done").checked = Boolean(cfg.stop_when_done);
    el("cfg-stop-done").disabled = cfg.instance_mode === "running_only";
    el("cfg-reset-browser").checked = Boolean(cfg.reset_browser);
    el("cfg-test-after").checked = Boolean(cfg.test_after);
    el("instance-picker-box").hidden = cfg.instance_mode !== "selected";

    const stopNote = cfg.instance_mode === "running_only"
      ? "保持运行"
      : (cfg.stop_when_done ? "跑完停机" : "保留运行");
    const ipPolicyNote = cfg.bad_ip_policy === "skip" ? "坏IP跳过" : "坏IP转移";
    const filterNotes = [
      cfg.instance_group ? `分组=${cfg.instance_group === "__ungrouped__" ? "未分组" : cfg.instance_group}` : "",
      cfg.instance_country ? `国家=${cfg.instance_country}` : "",
      cfg.instance_tag ? `标签=${cfg.instance_tag}` : "",
    ].filter(Boolean);
    el("batch-summary-text").textContent =
      `${FLOW_LABEL[cfg.flow_mode] || cfg.flow_mode} · ${INST_MODE_LABEL[cfg.instance_mode] || cfg.instance_mode} · 并发 ${cfg.concurrency} 台 · 目标 ${cfg.target_count} 个 · 每台最多 ${cfg.max_accounts_per_instance} 个 · ${ipPolicyNote} · ${stopNote}${filterNotes.length ? ` · ${filterNotes.join(" / ")}` : ""}`;

    const { eligibleInstances, totalSlots } = computeEligible();
    const preview = el("batch-preview");
    if (cachedInstances.length === 0) {
      preview.textContent = "实例列表加载中，或当前没有实例。";
      preview.classList.remove("warn");
    } else if (eligibleInstances === 0) {
      preview.textContent = "当前没有满足条件的实例或配额（请调整调度方式、分组/国家/标签限制、实例勾选或每实例上限）。";
      preview.classList.add("warn");
    } else {
      const planned = Math.min(cfg.target_count, totalSlots);
      preview.textContent = `可用实例 ${eligibleInstances} 台，总剩余配额 ${totalSlots} 个，本次最多可执行 ${planned} 个账号。`;
      preview.classList.remove("warn");
    }
  }

  function getResumeMatches(ignoreUserFilter = false) {
    const stageSet = new Set(cfg.res_stages || []);
    const userSet = new Set((cfg.res_usernames || []).map(u => u.toLowerCase()));
    const matches = [];
    for (const acc of cachedAccounts) {
      const stage = classifyAccountClient(acc);
      if (stage === "complete" || stage === "banned") continue;
      if (acc.proton_status === "未注册" && !cfg.res_include_invalid && (ignoreUserFilter || userSet.size === 0)) continue;
      if (!stageSet.has(stage)) continue;
      const uname = String(acc.username || "").toLowerCase();
      if (!ignoreUserFilter && userSet.size > 0 && !userSet.has(uname)) continue;
      matches.push({ acc, stage });
    }
    return matches;
  }

  function syncResumeUI() {
    const stageSet = new Set(cfg.res_stages || []);
    el("res-stage-unver").checked = stageSet.has("unverified_proton");
    el("res-stage-rec").checked = stageSet.has("needs_recovery");
    el("res-stage-claude").checked = stageSet.has("needs_claude");
    el("res-stage-check").checked = stageSet.has("needs_check");
    el("res-include-invalid").checked = Boolean(cfg.res_include_invalid);
    el("res-unverified-policy").value = cfg.res_unverified_policy || "mark_invalid";
    el("res-concurrency").value = String(clampInt(cfg.res_concurrency, 2, 1, 3));
    el("res-max-per-inst").value = String(clampInt(cfg.res_max_per_inst, 1, 1, 5));
    el("res-ip-window").value = String(clampInt(cfg.res_ip_window, 24, 1, 168));
    el("res-ip-max").value = String(clampInt(cfg.res_ip_max, 3, 0, 20));
    el("res-bad-ip-policy").value = cfg.res_bad_ip_policy === "skip" ? "skip" : "transfer";
    el("res-auto-retry").value = String(clampInt(cfg.res_auto_retry, 1, 0, 3));
    if (el("res-ip-change-policy")) el("res-ip-change-policy").value = cfg.res_ip_change_policy || "same_country";
    if (el("res-instance-group")) el("res-instance-group").value = cfg.res_instance_group || "";
    if (el("chk-proton")) el("chk-proton").checked = Boolean(cfg.chk_proton);
    if (el("chk-recovery")) el("chk-recovery").checked = Boolean(cfg.chk_recovery);
    if (el("chk-claude")) el("chk-claude").checked = Boolean(cfg.chk_claude);
    if (el("chk-session")) el("chk-session").checked = cfg.chk_session !== false;
    if (el("chk-ip-change-policy")) el("chk-ip-change-policy").value = cfg.chk_ip_change_policy || "same_country";
    if (el("chk-instance-group")) el("chk-instance-group").value = cfg.chk_instance_group || "";
    if (el("res-instance-country")) el("res-instance-country").value = cfg.res_instance_country || "";
    if (el("res-instance-tag")) el("res-instance-tag").value = cfg.res_instance_tag || "";
    el("res-instance-mode").value = cfg.res_instance_mode || "auto_rolling";
    el("res-stop-done").checked = Boolean(cfg.res_stop_done);
    el("res-stop-done").disabled = cfg.res_instance_mode === "running_only";
    el("res-instance-picker-box").hidden = cfg.res_instance_mode !== "selected";

    const counts = { unverified_proton: 0, needs_recovery: 0, needs_claude: 0, needs_check: 0, complete: 0, invalid: 0 };
    for (const acc of cachedAccounts) {
      const st = classifyAccountClient(acc);
      if (acc.proton_status === "未注册") counts.invalid += 1;
      if (st in counts) counts[st] += 1;
    }

    const badges = el("resume-summary-badges");
    badges.replaceChildren();
    const items = [
      ["待探测 Proton", counts.unverified_proton, "warn"],
      ["待绑密保", counts.needs_recovery, "warn"],
      ["待补 Claude", counts.needs_claude, "warn"],
      ["待检测", counts.needs_check, "warn"],
      ["已就绪", counts.complete, "ok"],
    ];
    for (const [label, n, cls] of items) {
      if (n <= 0 && label !== "已就绪") continue;
      const sp = document.createElement("span");
      sp.className = `stage-pill ${n > 0 ? cls : ""}`;
      sp.textContent = `${label} ${n}`;
      badges.appendChild(sp);
    }

    const targets = getResumeMatches(false);
    const poolCount = resumePoolInstances().length;
    const resFilterNotes = [
      cfg.res_instance_group ? `分组=${cfg.res_instance_group === "__ungrouped__" ? "未分组" : cfg.res_instance_group}` : "",
      cfg.res_instance_country ? `国家=${cfg.res_instance_country}` : "",
      cfg.res_instance_tag ? `标签=${cfg.res_instance_tag}` : "",
    ].filter(Boolean);
    const preview = el("resume-preview");
    if (targets.length === 0) {
      preview.textContent = "当前没有匹配的未完成账号。";
      preview.classList.add("warn");
    } else if (cachedInstances.length > 0 && poolCount === 0) {
      preview.textContent = `已选中 ${targets.length} 个未完成账号，但当前实例过滤条件（${resFilterNotes.join(" / ") || "当前设置"}）下没有可用实例。`;
      preview.classList.add("warn");
    } else {
      preview.textContent = `已选中 ${targets.length} 个未完成账号，按 ${cfg.res_concurrency} 路并发、每台最多 ${clampInt(cfg.res_max_per_inst, 1, 1, 5)} 个账号分配到 ${poolCount} 台候选实例${resFilterNotes.length ? `（${resFilterNotes.join(" / ")}）` : ""}。`;
      preview.classList.remove("warn");
    }
  }

  function renderResumeAccountList() {
    const box = el("resume-account-list");
    box.replaceChildren();
    const candidates = getResumeMatches(true);
    const selected = new Set((cfg.res_usernames || []).map(u => u.toLowerCase()));
    if (candidates.length === 0) {
      const p = document.createElement("span");
      p.className = "muted";
      p.textContent = "没有待续跑的账号。";
      box.appendChild(p);
      return;
    }
    for (const { acc, stage } of candidates) {
      const label = document.createElement("label");
      label.className = "inst-choice";
      const cb = document.createElement("input");
      cb.type = "checkbox";
      cb.checked = selected.has(String(acc.username || "").toLowerCase());
      cb.addEventListener("change", () => {
        const next = new Set(cfg.res_usernames || []);
        if (cb.checked) next.add(acc.username);
        else next.delete(acc.username);
        cfg.res_usernames = [...next];
        saveStoredConfig();
        syncResumeUI();
      });
      const nameSpan = document.createElement("span");
      nameSpan.textContent = acc.username;
      const meta = document.createElement("span");
      meta.className = "inst-choice-meta";
      const statusLabel = acc.proton_status === "未注册" ? "已标未创建" : (STAGE_LABEL[stage] || stage);
      meta.textContent = `${statusLabel}${acc.exit_ip ? ` · ${acc.exit_ip}` : ""}`;
      if (acc.last_error) label.title = `上次故障：${acc.last_error}`;
      label.append(cb, nameSpan, meta);
      box.appendChild(label);
    }
  }

  function populateSelectOptions(selectEl, items, currentValue, anyLabel) {
    if (!selectEl) return;
    const prev = String(currentValue || "");
    selectEl.replaceChildren();
    const anyOpt = document.createElement("option");
    anyOpt.value = "";
    anyOpt.textContent = anyLabel;
    selectEl.appendChild(anyOpt);
    let hasPrev = prev === "";
    for (const item of items) {
      const opt = document.createElement("option");
      opt.value = item.value;
      opt.textContent = item.label;
      if (item.value === prev) hasPrev = true;
      selectEl.appendChild(opt);
    }
    if (!hasPrev && prev) {
      const extra = document.createElement("option");
      extra.value = prev;
      extra.textContent = prev === "__ungrouped__" ? "未分组" : prev;
      selectEl.appendChild(extra);
    }
    selectEl.value = prev;
  }

  function renderPoolFilterSelects() {
    const groupCounts = new Map();
    let ungrouped = 0;
    const countryMap = new Map();
    const tagCounts = new Map();

    for (const inst of cachedInstances) {
      const g = String(inst?.group || "").trim();
      if (g) groupCounts.set(g, (groupCounts.get(g) || 0) + 1);
      else ungrouped += 1;

      const cc = String(inst?.exit_country || "").trim().toUpperCase();
      if (cc) {
        const cur = countryMap.get(cc) || { code: cc, name: String(inst?.exit_country_name || "").trim(), count: 0 };
        if (!cur.name && inst?.exit_country_name) cur.name = String(inst.exit_country_name).trim();
        cur.count += 1;
        countryMap.set(cc, cur);
      }

      if (Array.isArray(inst?.tags)) {
        for (const t of inst.tags) {
          const clean = String(t || "").trim();
          if (clean) tagCounts.set(clean, (tagCounts.get(clean) || 0) + 1);
        }
      }
    }

    const groupItems = [...groupCounts.entries()]
      .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
      .map(([g, n]) => ({ value: g, label: `${g} (${n})` }));
    if (ungrouped > 0) {
      groupItems.push({ value: "__ungrouped__", label: `未分组 (${ungrouped})` });
    }

    const countryItems = [...countryMap.values()]
      .sort((a, b) => b.count - a.count || a.code.localeCompare(b.code))
      .map(c => ({ value: c.code, label: c.name && c.name !== c.code ? `${c.code} · ${c.name} (${c.count})` : `${c.code} (${c.count})` }));

    const tagItems = [...tagCounts.entries()]
      .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
      .map(([t, n]) => ({ value: t, label: `${t} (${n})` }));

    populateSelectOptions(el("cfg-instance-group"), groupItems, cfg.instance_group, "不限（全部实例）");
    populateSelectOptions(el("cfg-instance-country"), countryItems, cfg.instance_country, "不限");
    populateSelectOptions(el("cfg-instance-tag"), tagItems, cfg.instance_tag, "不限");
    populateSelectOptions(el("res-instance-group"), groupItems, cfg.res_instance_group, "不限（全部实例）");
    populateSelectOptions(el("res-instance-country"), countryItems, cfg.res_instance_country, "不限");
    populateSelectOptions(el("res-instance-tag"), tagItems, cfg.res_instance_tag, "不限");
    populateSelectOptions(el("chk-instance-group"), groupItems, cfg.chk_instance_group, "不限（全部实例）");
  }

  function renderInstanceChecklist() {
    const box = el("instance-checklist");
    box.replaceChildren();
    const stats = computeInstanceStats();
    const selectedSet = new Set(cfg.instances || []);
    const pool = batchPoolInstances();
    if (pool.length === 0) {
      const p = document.createElement("span");
      p.className = "muted";
      p.textContent = cachedInstances.length === 0 ? "没有可用实例。" : "当前分组/国家/标签过滤下没有匹配实例。";
      box.appendChild(p);
      return;
    }
    for (const inst of pool) {
      const st = stats.get(inst.id) || { total: 0 };
      const label = document.createElement("label");
      label.className = "inst-choice";
      const cb = document.createElement("input");
      cb.type = "checkbox";
      cb.checked = selectedSet.has(inst.id);
      cb.addEventListener("change", () => {
        const next = new Set(cfg.instances || []);
        if (cb.checked) next.add(inst.id);
        else next.delete(inst.id);
        cfg.instances = [...next];
        saveStoredConfig();
        syncBatchUI();
      });
      const nameSpan = document.createElement("span");
      nameSpan.textContent = inst.name;
      const meta = document.createElement("span");
      meta.className = "inst-choice-meta";
      const extraMeta = [inst.group || "", inst.exit_country || ""].filter(Boolean).join("/");
      meta.textContent = `${isRunning(inst) ? "运行中" : "已停"} · ${st.total}号${extraMeta ? ` · ${extraMeta}` : ""}`;
      label.append(cb, nameSpan, meta);
      box.appendChild(label);
    }
  }

  function renderResumeInstanceChecklist() {
    const box = el("res-instance-checklist");
    box.replaceChildren();
    const stats = computeInstanceStats();
    const selectedSet = new Set(cfg.res_instances || []);
    const pool = resumePoolInstances();
    if (pool.length === 0) {
      const p = document.createElement("span");
      p.className = "muted";
      p.textContent = cachedInstances.length === 0 ? "没有可用实例。" : "当前分组/国家/标签过滤下没有匹配实例。";
      box.appendChild(p);
      return;
    }
    for (const inst of pool) {
      const st = stats.get(inst.id) || { total: 0 };
      const label = document.createElement("label");
      label.className = "inst-choice";
      const cb = document.createElement("input");
      cb.type = "checkbox";
      cb.checked = selectedSet.has(inst.id);
      cb.addEventListener("change", () => {
        const next = new Set(cfg.res_instances || []);
        if (cb.checked) next.add(inst.id);
        else next.delete(inst.id);
        cfg.res_instances = [...next];
        saveStoredConfig();
        syncResumeUI();
      });
      const nameSpan = document.createElement("span");
      nameSpan.textContent = inst.name;
      const meta = document.createElement("span");
      meta.className = "inst-choice-meta";
      const extraMeta = [inst.group || "", inst.exit_country || ""].filter(Boolean).join("/");
      meta.textContent = `${isRunning(inst) ? "运行中" : "已停"} · ${st.total}号${extraMeta ? ` · ${extraMeta}` : ""}`;
      label.append(cb, nameSpan, meta);
      box.appendChild(label);
    }
  }

  function renderImportInstanceSelect() {
    const sel = el("imp-instance");
    const prev = sel.value;
    sel.replaceChildren();
    const auto = document.createElement("option");
    auto.value = "";
    auto.textContent = "自动匹配 IP 或运行时选择";
    sel.appendChild(auto);
    for (const inst of cachedInstances) {
      const opt = document.createElement("option");
      opt.value = inst.id;
      opt.textContent = `${inst.name}${isRunning(inst) ? " (运行中)" : ""}`;
      sel.appendChild(opt);
    }
    if (cachedInstances.some(i => i.id === prev)) sel.value = prev;
  }

  function renderPreflightBar() {
    const bar = el("preflight-bar");
    bar.replaceChildren();
    const settings = Array.isArray(cachedAppMeta?.settings) ? cachedAppMeta.settings : [];
    const testerSet = Boolean(settings.find(s => s.id === "tester_password")?.set);
    const recVal = String(settings.find(s => s.id === "recovery_email")?.value || "").trim();
    const mailAccounts = Array.isArray(cachedMailStatus?.accounts)
      ? cachedMailStatus.accounts
      : (cachedMailStatus?.email ? [cachedMailStatus] : []);
    const connectedMail = mailAccounts.find(m => m?.connected !== false && (m?.email || m?.address));
    const mailAddr = connectedMail?.email || connectedMail?.address || "";
    const readyAi = cachedProviders.filter(p => p.has_key).length;

    const pills = [
      { label: testerSet ? "检测口令 已配置" : "检测口令 未填写", cls: testerSet ? "ok" : "warn" },
      { label: recVal ? `辅助邮箱 ${recVal}` : (mailAddr ? `辅助邮箱 默认({username}@iyanan.uk → ${mailAddr})` : "辅助邮箱 未接入"), cls: (recVal || mailAddr) ? "ok" : "warn" },
      { label: readyAi > 0 ? `AI 服务 ${readyAi} 个可用` : "AI 服务 未配置", cls: readyAi > 0 ? "ok" : "warn" },
    ];
    for (const item of pills) {
      const sp = document.createElement("span");
      sp.className = `stage-pill ${item.cls}`;
      sp.textContent = item.label;
      bar.appendChild(sp);
    }
  }

  function syncQuickSettingsForm() {
    const settings = Array.isArray(cachedAppMeta?.settings) ? cachedAppMeta.settings : [];
    const rec = String(settings.find(s => s.id === "recovery_email")?.value || "");
    const showWin = String(settings.find(s => s.id === "show_instance_window")?.value || "").trim().toLowerCase();
    el("set-tester-password").value = "";
    el("set-recovery-email").value = rec;
    el("set-show-window").checked = ["on", "1", "true", "yes", "开"].includes(showWin);
  }

  function readAllConfigsFromUI() {
    cfg.ai_assist = el("cfg-ai-assist").checked;
    cfg.ai_provider = el("cfg-ai-provider").value;
    cfg.ai_user_prompt = (el("cfg-ai-user-prompt")?.value || "").trim();

    cfg.flow_mode = el("cfg-flow").value;
    cfg.instance_mode = el("cfg-instance-mode").value;
    cfg.target_count = clampInt(el("cfg-target").value, 2, 1, 100);
    cfg.concurrency = clampInt(el("cfg-concurrency").value, 2, 1, 8);
    cfg.max_accounts_per_instance = clampInt(el("cfg-max-per-inst").value, 1, 1, 10);
    cfg.ip_quota_window_hours = clampInt(el("cfg-ip-window").value, 24, 1, 168);
    cfg.ip_quota_max_count = clampInt(el("cfg-ip-max").value, 3, 0, 20);
    cfg.bad_ip_policy = el("cfg-bad-ip-policy").value === "skip" ? "skip" : "transfer";
    cfg.auto_retry_rounds = clampInt(el("cfg-auto-retry").value, 1, 0, 3);
    cfg.instance_group = el("cfg-instance-group")?.value || "";
    cfg.instance_country = el("cfg-instance-country")?.value || "";
    cfg.instance_tag = el("cfg-instance-tag")?.value || "";
    cfg.stop_when_done = el("cfg-stop-done").checked;
    cfg.reset_browser = el("cfg-reset-browser").checked;
    cfg.test_after = el("cfg-test-after").checked;

    const stages = [];
    if (el("res-stage-unver").checked) stages.push("unverified_proton");
    if (el("res-stage-rec").checked) stages.push("needs_recovery");
    if (el("res-stage-claude").checked) stages.push("needs_claude");
    if (el("res-stage-check").checked) stages.push("needs_check");
    cfg.res_stages = stages;
    cfg.res_include_invalid = el("res-include-invalid").checked;
    cfg.res_unverified_policy = el("res-unverified-policy").value;
    cfg.res_concurrency = clampInt(el("res-concurrency").value, 2, 1, 3);
    cfg.res_max_per_inst = clampInt(el("res-max-per-inst").value, 1, 1, 5);
    cfg.res_ip_window = clampInt(el("res-ip-window").value, 24, 1, 168);
    cfg.res_ip_max = clampInt(el("res-ip-max").value, 3, 0, 20);
    cfg.res_bad_ip_policy = el("res-bad-ip-policy").value === "skip" ? "skip" : "transfer";
    cfg.res_auto_switch_ip = cfg.res_bad_ip_policy === "transfer";
    cfg.res_auto_retry = clampInt(el("res-auto-retry").value, 1, 0, 3);
    cfg.res_ip_change_policy = el("res-ip-change-policy")?.value || "same_country";
    cfg.res_instance_group = el("res-instance-group")?.value || "";
    cfg.res_instance_country = el("res-instance-country")?.value || "";
    cfg.res_instance_tag = el("res-instance-tag")?.value || "";
    cfg.res_instance_mode = el("res-instance-mode").value;
    cfg.res_stop_done = el("res-stop-done").checked;
    cfg.chk_proton = Boolean(el("chk-proton")?.checked);
    cfg.chk_recovery = Boolean(el("chk-recovery")?.checked);
    cfg.chk_claude = Boolean(el("chk-claude")?.checked);
    cfg.chk_session = el("chk-session") ? Boolean(el("chk-session").checked) : true;
    cfg.chk_ip_change_policy = el("chk-ip-change-policy")?.value || "same_country";
    cfg.chk_instance_group = el("chk-instance-group")?.value || "";

    saveStoredConfig();
    syncAiBar();
    renderInstanceChecklist();
    renderResumeInstanceChecklist();
    syncBatchUI();
    renderResumeAccountList();
    syncResumeUI();
  }

  async function loadSummary() {
    showAlert("");
    try {
      const [appsData, instData, runsData, provData, uiStateData, mailData] = await Promise.all([
        api("/apps"),
        api("/instances").catch(() => ({ instances: [] })),
        api(`/apps/runs?app=${encodeURIComponent(APP_NAME)}`).catch(() => ({ runs: [] })),
        api("/apps/providers").catch(() => ({ providers: [] })),
        api(`/apps/ui-state/${encodeURIComponent(APP_NAME)}`).catch(() => null),
        api("/mail").catch(() => null),
      ]);
      if (Date.now() - lastLocalEditAt > 1200 && uiStateData?.state) {
        applyRemoteUIState(uiStateData.state);
      }
      const me = (appsData.apps || []).find(a => a.name === APP_NAME) || null;
      cachedAppMeta = me;
      cachedMailStatus = mailData;
      if (me?.version) el("app-version").textContent = `v${me.version}`;

      cachedProviders = provData.providers || [];
      cachedInstances = Array.isArray(instData) ? instData : (instData.instances || []);
      const runningCount = cachedInstances.filter(isRunning).length;
      instancesPill.textContent = `运行中实例 ${runningCount} / ${cachedInstances.length}`;
      instancesPill.classList.toggle("ok", runningCount > 0);

      try {
        const menu = await api(`/apps/menus/${encodeURIComponent(APP_NAME)}/accounts`);
        cachedAccounts = Array.isArray(menu.records) ? menu.records : [];
        accountsPill.textContent = `已存账号 ${cachedAccounts.length}`;
      } catch {
        cachedAccounts = [];
        accountsPill.textContent = "账号管理已就绪";
      }

      renderPreflightBar();
      if (el("quick-settings-form").hidden) syncQuickSettingsForm();
      syncAiBar();
      renderPoolFilterSelects();
      renderInstanceChecklist();
      renderResumeInstanceChecklist();
      renderImportInstanceSelect();
      syncBatchUI();
      renderResumeAccountList();
      syncResumeUI();
      renderRecent((runsData.runs || []).slice(0, 15));
      latestRuns = runsData.runs || [];
      maybeAutoMonitor(latestRuns);
    } catch (err) {
      showAlert(err.message);
    }
  }

  function maybeAutoMonitor(runs) {
    if (activeRunId) return;
    // Let check-keys run quietly in the background unless user explicitly clicks
    // "仅检测未测/失败" / "全量检测" (which call openRun directly), clicks it in Recent Runs,
    // or the run asks an interactive question.
    const live = (runs || []).find(r => r.state === "running" && (r.action !== "check-keys" || Boolean(r.question)));
    if (!live) {
      dismissedRunId = "";
      return;
    }
    if (live.question || live.id !== dismissedRunId) {
      openRun(live.id);
    }
  }

  function renderRecent(runs) {
    recentList.replaceChildren();
    if (runs.length === 0) {
      const li = document.createElement("li");
      li.className = "muted";
      li.textContent = "暂无执行记录。";
      recentList.appendChild(li);
      return;
    }
    for (const r of runs) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "recent-item";

      const left = document.createElement("div");
      const title = document.createElement("strong");
      title.textContent = r.action_title || r.action;
      const meta = document.createElement("div");
      meta.className = "muted";
      meta.textContent = `${formatTime(r.started)}${r.error ? ` · ${r.error}` : ""}`;
      left.append(title, meta);

      const tag = document.createElement("span");
      tag.className = `state-tag ${r.state || ""}`;
      tag.textContent = STATE_LABEL[r.state] || r.state || "";

      btn.append(left, tag);
      btn.addEventListener("click", () => openRun(r.id));
      const li = document.createElement("li");
      li.appendChild(btn);
      recentList.appendChild(li);
    }
  }

  function isDesktopHost() {
    return Boolean(
      window.cageNativeBridge
      || window.webkit?.messageHandlers?.cage
      || window.chrome?.webview?.postMessage
    );
  }

  function hostClientMode() {
    return isDesktopHost() ? "desktop" : "browser";
  }

  function isSafeHubRoute(path) {
    return (
      typeof path === "string"
      && (path.startsWith("/#") || path.startsWith("/api/apps/pages/"))
      && !path.startsWith("//")
      && !path.includes("..")
      && !path.includes("\\")
    );
  }

  async function openQuestionActionInNewTab(action) {
    if (!action || typeof action !== "object") {
      throw new Error("无效的跳转动作");
    }
    const tab = window.open("", "_blank");
    let url = "";
    try {
      if (action.kind === "open_instance_workbench") {
        if (!action.instance_id) throw new Error("缺少目标实例 ID");
        const reply = await api("/instances", {
          action: "open",
          instance: action.instance_id,
          ...(action.browser_view && { browser_view: true }),
          client_mode: "browser",
        });
        url = reply?.url || "";
      } else if (action.kind === "open_hub_route") {
        if (!isSafeHubRoute(action.path)) throw new Error("不允许打开非同源路径");
        url = action.path;
      } else {
        throw new Error("不支持的跳转动作类型");
      }
      if (!url) throw new Error("未获取到目标页面地址");
    } catch (err) {
      if (tab && !tab.closed) {
        try { tab.close(); } catch { /* ignore */ }
      }
      throw err;
    }
    if (tab && !tab.closed) {
      try { tab.opener = null; } catch { /* ignore */ }
      try {
        tab.location.replace(url);
      } catch {
        tab.location.href = url;
      }
      tab.focus?.();
      return { opened: true, blocked: false, url };
    }
    const direct = window.open(url, "_blank");
    if (direct) {
      try { direct.opener = null; } catch { /* ignore */ }
      direct.focus?.();
      return { opened: true, blocked: false, url };
    }
    return { opened: false, blocked: true, url };
  }

  async function startAction(action, inputs = {}) {
    showAlert("");
    try {
      const run = await api("/apps/run", {
        name: APP_NAME,
        action,
        inputs,
        client_mode: hostClientMode(),
      });
      openRun(run.id);
    } catch (err) {
      showAlert(err.message);
    }
  }

  function openRun(runId) {
    activeRunId = runId;
    activeRunState = latestRuns.find(r => r.id === runId)?.state || "running";
    afterSeq = 0;
    logEntries = [];
    el("result-box").hidden = true;
    el("artifacts-box").hidden = true;
    el("log-filter-input").value = "";
    el("log-level-select").value = "all";
    el("logs-pre").textContent = "正在连接任务…";
    el("log-count").textContent = "0 条";
    launcherView.hidden = true;
    monitorView.hidden = false;
    pollRun();
  }

  function closeMonitor() {
    if (activeRunId) dismissedRunId = activeRunId;
    activeRunId = "";
    activeRunState = "";
    if (pollTimer) {
      clearTimeout(pollTimer);
      pollTimer = null;
    }
    monitorView.hidden = true;
    launcherView.hidden = false;
    loadSummary();
  }

  function renderResult(run) {
    const box = el("result-box");
    box.replaceChildren();
    box.classList.remove("warn");
    if (!run.result || typeof run.result !== "object") {
      box.hidden = true;
      return;
    }
    const r = run.result;
    if (typeof r.completed === "number" && typeof r.paused === "number" && Array.isArray(r.rows)) {
      box.hidden = false;
      const allPaused = r.completed === 0 && r.paused > 0 && !(r.skipped > 0);
      if (allPaused) box.classList.add("warn");
      const title = document.createElement("strong");
      title.textContent = allPaused
        ? `继续补全结果（全部暂停）：已完成 0 / 共 ${r.total}，故障暂停 ${r.paused}，跳过 ${r.skipped || 0}`
        : `继续补全结果：已完成 ${r.completed} / 共 ${r.total}，故障暂停 ${r.paused}，跳过 ${r.skipped || 0}`;
      box.appendChild(title);
      const list = document.createElement("div");
      list.className = "result-rows";
      for (const item of r.rows) {
        const pill = document.createElement("span");
        pill.className = `state-tag ${item.ok ? "succeeded" : "failed"}`;
        const status = item.skipped
          ? "已标记未创建并跳过"
          : item.ok
            ? (item.result?.final_stage === "complete" ? "已补全" : (STAGE_LABEL[item.result?.final_stage] || "完成"))
            : `已暂停：${item.error}`;
        pill.textContent = `${item.username} @ ${item.instance}: ${status}`;
        list.appendChild(pill);
      }
      box.appendChild(list);
      const failedUsers = Array.isArray(r.failed_usernames) && r.failed_usernames.length > 0
        ? r.failed_usernames
        : r.rows.filter(x => !x.ok && !x.skipped && x.username).map(x => x.username);
      if (run.state !== "running" && failedUsers.length > 0) {
        const retryWrap = document.createElement("div");
        retryWrap.className = "form-actions";
        retryWrap.style.marginTop = "10px";
        const retryBtn = document.createElement("button");
        retryBtn.type = "button";
        retryBtn.className = "btn secondary";
        retryBtn.textContent = `重试本次失败/暂停账号（${failedUsers.length} 个）`;
        retryBtn.addEventListener("click", () => {
          readAllConfigsFromUI();
          const prevInputs = run.inputs && typeof run.inputs === "object" ? run.inputs : {};
          const payload = {
            ...prevInputs,
            usernames: failedUsers,
            concurrency: cfg.res_concurrency,
            max_accounts_per_instance: clampInt(cfg.res_max_per_inst, 1, 1, 5),
            ip_quota_window_hours: cfg.res_ip_window,
            ip_quota_max_count: cfg.res_ip_max,
            bad_ip_policy: cfg.res_bad_ip_policy,
            auto_switch_bad_ip: cfg.res_bad_ip_policy === "transfer",
            auto_retry_rounds: cfg.res_auto_retry,
            instance_mode: cfg.res_instance_mode,
            stop_when_done: cfg.res_stop_done,
            include_marked_invalid: cfg.res_include_invalid,
            test_after: cfg.test_after,
            ai_assist: cfg.ai_assist,
            ai_provider: cfg.ai_provider,
            ai_user_prompt: cfg.ai_user_prompt || "",
          };
          if (cfg.res_instance_mode === "selected") payload.instances = cfg.res_instances;
          startAction("resume-accounts", payload);
        });
        retryWrap.appendChild(retryBtn);
        box.appendChild(retryWrap);
      }
      return;
    }
    if (typeof r.succeeded === "number" && typeof r.target === "number") {
      box.hidden = false;
      const notes = [];
      if (r.retried_rounds > 0) notes.push(`批末重试 ${r.retried_rounds} 轮`);
      if (Array.isArray(r.bad_ips) && r.bad_ips.length > 0) notes.push(`坏IP冷却 ${r.bad_ips.length} 个`);
      if (r.skipped_slots > 0) notes.push(`跳过坏IP配额 ${r.skipped_slots} 个`);
      const title = document.createElement("strong");
      title.textContent = `批量执行结果：成功 ${r.succeeded} / 目标 ${r.target}，失败 ${r.failed || 0}（自动开机 ${r.started_instances || 0} 台，自动停机 ${r.stopped_instances || 0} 台${notes.length ? `；${notes.join("，")}` : ""}）`;
      box.appendChild(title);
      if (Array.isArray(r.rows) && r.rows.length > 0) {
        const list = document.createElement("div");
        list.className = "result-rows";
        for (const item of r.rows) {
          const pill = document.createElement("span");
          pill.className = `state-tag ${item.ok ? "succeeded" : "failed"}`;
          pill.textContent = `#${item.slot} ${item.instance}: ${item.ok ? (item.value?.account?.proton_email || "成功") : item.error}`;
          list.appendChild(pill);
        }
        box.appendChild(list);
      }
      const shortfall = Math.max(0, r.target - r.succeeded);
      if (run.state !== "running" && shortfall > 0) {
        const retryWrap = document.createElement("div");
        retryWrap.className = "form-actions";
        retryWrap.style.marginTop = "10px";
        const retryBtn = document.createElement("button");
        retryBtn.type = "button";
        retryBtn.className = "btn secondary";
        retryBtn.textContent = `重试补齐未完成（差 ${shortfall} 个）`;
        retryBtn.addEventListener("click", () => {
          readAllConfigsFromUI();
          const prevInputs = run.inputs && typeof run.inputs === "object" ? run.inputs : {};
          startAction("test", {
            ...prevInputs,
            target_count: shortfall,
            ip_quota_window_hours: cfg.ip_quota_window_hours,
            ip_quota_max_count: cfg.ip_quota_max_count,
            bad_ip_policy: cfg.bad_ip_policy,
            auto_retry_rounds: cfg.auto_retry_rounds,
            stop_when_done: cfg.stop_when_done,
            reset_browser: cfg.reset_browser,
            test_after: cfg.test_after,
            ai_assist: cfg.ai_assist,
            ai_provider: cfg.ai_provider,
            ai_user_prompt: cfg.ai_user_prompt || "",
          });
        });
        retryWrap.appendChild(retryBtn);
        box.appendChild(retryWrap);
      }
      return;
    }
    if (typeof r.tested === "number" && typeof r.alive === "number") {
      box.hidden = false;
      const title = document.createElement("strong");
      title.textContent = typeof r.imported === "number"
        ? `批量导入结果：入库 ${r.imported} 条，检测 ${r.tested} 条，正常 ${r.alive} 条${r.pending_login ? `（${r.pending_login} 条待运行续跑登录）` : ""}`
        : `执行结果：检测 ${r.tested} 条，正常 ${r.alive} 条`;
      box.appendChild(title);
      return;
    }
    box.hidden = true;
  }

  function renderArtifacts(run) {
    const box = el("artifacts-box");
    box.replaceChildren();
    const list = Array.isArray(run?.artifacts) ? run.artifacts : [];
    if (list.length === 0) {
      box.hidden = true;
      return;
    }
    box.hidden = false;
    const head = document.createElement("strong");
    head.textContent = `运行产物与故障截图（${list.length} 项）`;
    const grid = document.createElement("div");
    grid.className = "artifact-grid";
    for (const item of list) {
      const name = String(item?.name || "").trim();
      if (!name) continue;
      const url = `/api/apps/runs/${encodeURIComponent(run.id)}/artifacts/${encodeURIComponent(name)}`;
      const a = document.createElement("a");
      a.className = "artifact-card";
      a.href = url;
      a.target = "_blank";
      a.rel = "noopener noreferrer";
      if (String(item?.mime || "").startsWith("image/") || /\.(jpg|jpeg|png|webp)$/i.test(name)) {
        const img = document.createElement("img");
        img.className = "artifact-thumb";
        img.src = url;
        img.alt = name;
        img.loading = "lazy";
        a.appendChild(img);
      }
      const cap = document.createElement("span");
      cap.textContent = name;
      a.appendChild(cap);
      grid.appendChild(a);
    }
    box.append(head, grid);
  }

  function renderFilteredLogs(isRunningState = false) {
    const keyword = String(el("log-filter-input").value || "").trim().toLowerCase();
    const level = el("log-level-select").value;
    const filtered = logEntries.filter(entry => {
      if (level === "warn" && !["warn", "error"].includes(String(entry.level || "").toLowerCase())) {
        return false;
      }
      if (keyword && !String(entry.text || "").toLowerCase().includes(keyword) && !String(entry.level || "").toLowerCase().includes(keyword)) {
        return false;
      }
      return true;
    });
    const pre = el("logs-pre");
    if (logEntries.length === 0) {
      pre.textContent = isRunningState ? "正在执行中，等待日志…" : "无日志输出。";
    } else if (filtered.length === 0) {
      pre.textContent = "没有匹配当前筛选条件的日志。";
    } else {
      pre.textContent = filtered.map(e => `[${e.level}] ${e.text}`).join("\n");
      if (el("log-autoscroll").checked) pre.scrollTop = pre.scrollHeight;
    }
    el("log-count").textContent = filtered.length === logEntries.length
      ? `${logEntries.length} 条`
      : `${filtered.length} / ${logEntries.length} 条`;
  }

  let lastRenderedQuestionId = null;

  function renderQuestionMarkdown(container, content) {
    if (!content || typeof content !== "string") return;
    const wrap = document.createElement("div");
    wrap.className = "question-markdown";
    wrap.style.margin = "8px 0";
    wrap.style.fontSize = "13px";
    wrap.style.lineHeight = "1.5";
    const lines = content.replace(/\r\n/g, "\n").split("\n");
    let i = 0;
    while (i < lines.length) {
      const line = lines[i];
      if (line.trim().startsWith("```")) {
        const codeLines = [];
        i += 1;
        while (i < lines.length && !lines[i].trim().startsWith("```")) {
          codeLines.push(lines[i]);
          i += 1;
        }
        i += 1;
        const pre = document.createElement("pre");
        pre.style.background = "rgba(0,0,0,0.06)";
        pre.style.padding = "8px";
        pre.style.borderRadius = "6px";
        pre.style.overflowX = "auto";
        const code = document.createElement("code");
        code.textContent = codeLines.join("\n");
        pre.appendChild(code);
        wrap.appendChild(pre);
        continue;
      }
      if (!line.trim()) { i += 1; continue; }
      let elNode;
      if (line.startsWith("### ")) {
        elNode = document.createElement("h5");
        elNode.textContent = line.slice(4);
      } else if (line.startsWith("## ")) {
        elNode = document.createElement("h4");
        elNode.textContent = line.slice(3);
      } else if (line.startsWith("# ")) {
        elNode = document.createElement("h3");
        elNode.textContent = line.slice(2);
      } else if (line.startsWith("> ")) {
        elNode = document.createElement("blockquote");
        elNode.className = "muted";
        elNode.textContent = line.slice(2);
      } else {
        elNode = document.createElement("p");
        elNode.style.margin = "4px 0";
        elNode.textContent = line;
      }
      wrap.appendChild(elNode);
      i += 1;
    }
    container.appendChild(wrap);
  }

  function renderQuestion(run) {
    const box = el("question-box");
    if (run.state !== "running" || !run.question) {
      lastRenderedQuestionId = null;
      box.replaceChildren();
      box.hidden = true;
      return;
    }
    const q = run.question;
    const qKey = `${run.id}:${q.id || ""}`;
    if (lastRenderedQuestionId === qKey) {
      return;
    }
    lastRenderedQuestionId = qKey;
    box.replaceChildren();
    box.hidden = false;

    const title = document.createElement("strong");
    title.textContent = q.title || "请确认";
    box.appendChild(title);

    if (q.message) {
      const p = document.createElement("div");
      p.className = "muted";
      p.textContent = q.message;
      box.appendChild(p);
    }

    if (q.markdown) {
      renderQuestionMarkdown(box, q.markdown);
    }

    const fields = Array.isArray(q.fields) ? q.fields : [];
    const hasFields = fields.length > 0;
    const fieldValues = {};
    let textInp = null;

    if (hasFields) {
      const formWrap = document.createElement("div");
      formWrap.className = "question-fields";
      formWrap.style.display = "grid";
      formWrap.style.gap = "8px";
      formWrap.style.margin = "10px 0";
      for (const f of fields) {
        if (!f || !f.name) continue;
        fieldValues[f.name] = f.default !== undefined && f.default !== null
          ? f.default
          : f.type === "checkbox" ? false : f.type === "file" ? null : "";
        const row = document.createElement("div");
        row.className = "field";
        const lbl = document.createElement("label");
        lbl.textContent = `${f.label || f.name}${f.required ? " *" : ""}`;

        if (f.type === "checkbox") {
          const chkLbl = document.createElement("label");
          chkLbl.className = "check-item";
          const cb = document.createElement("input");
          cb.type = "checkbox";
          cb.checked = Boolean(fieldValues[f.name]);
          cb.addEventListener("change", () => { fieldValues[f.name] = cb.checked; });
          const span = document.createElement("span");
          span.textContent = lbl.textContent;
          chkLbl.append(cb, span);
          row.appendChild(chkLbl);
        } else if (f.type === "radio") {
          row.appendChild(lbl);
          const group = document.createElement("div");
          group.style.display = "flex";
          group.style.flexWrap = "wrap";
          group.style.gap = "10px";
          for (const opt of f.options || []) {
            const rl = document.createElement("label");
            rl.className = "check-item";
            const rb = document.createElement("input");
            rb.type = "radio";
            rb.name = `q-${q.id}-${f.name}`;
            rb.value = opt.value;
            rb.checked = fieldValues[f.name] === opt.value;
            rb.addEventListener("change", () => { if (rb.checked) fieldValues[f.name] = opt.value; });
            const sp = document.createElement("span");
            sp.textContent = opt.label || opt.value;
            rl.append(rb, sp);
            group.appendChild(rl);
          }
          row.appendChild(group);
        } else if (f.type === "select") {
          row.appendChild(lbl);
          const sel = document.createElement("select");
          const emptyOpt = document.createElement("option");
          emptyOpt.value = "";
          emptyOpt.textContent = "请选择";
          sel.appendChild(emptyOpt);
          for (const opt of f.options || []) {
            const o = document.createElement("option");
            o.value = opt.value;
            o.textContent = opt.label || opt.value;
            sel.appendChild(o);
          }
          sel.value = String(fieldValues[f.name] || "");
          sel.addEventListener("change", () => { fieldValues[f.name] = sel.value; });
          row.appendChild(sel);
        } else if (f.type === "textarea") {
          row.appendChild(lbl);
          const ta = document.createElement("textarea");
          ta.rows = 3;
          if (f.placeholder) ta.placeholder = f.placeholder;
          ta.value = String(fieldValues[f.name] || "");
          ta.addEventListener("input", () => { fieldValues[f.name] = ta.value; });
          row.appendChild(ta);
        } else if (f.type === "file") {
          row.appendChild(lbl);
          const fi = document.createElement("input");
          fi.type = "file";
          const note = document.createElement("span");
          note.className = "muted";
          fi.addEventListener("change", async () => {
            const file = fi.files?.[0];
            if (!file) { fieldValues[f.name] = null; note.textContent = ""; return; }
            const maxBytes = 32 * 1024;
            let text = "";
            try { text = await file.slice(0, maxBytes).text(); } catch {}
            fieldValues[f.name] = {
              name: file.name,
              size: file.size,
              type: file.type || "application/octet-stream",
              truncated: file.size > maxBytes,
              text,
            };
            note.textContent = `${file.name} (${file.size} B${file.size > maxBytes ? ", 已截断至 32KB" : ""})`;
          });
          row.append(fi, note);
        } else {
          row.appendChild(lbl);
          const ti = document.createElement("input");
          ti.type = "text";
          if (f.placeholder) ti.placeholder = f.placeholder;
          ti.value = String(fieldValues[f.name] || "");
          ti.addEventListener("input", () => { fieldValues[f.name] = ti.value; });
          row.appendChild(ti);
        }
        formWrap.appendChild(row);
      }
      box.appendChild(formWrap);
    }

    const buildSubmission = (optionValue, isTextSubmit) => {
      if (!hasFields) return isTextSubmit ? (textInp?.value?.trim() || "") : String(optionValue || "");
      const txt = isTextSubmit ? (textInp?.value?.trim() || "") : (textInp?.value || "");
      const payload = JSON.stringify({
        option: isTextSubmit ? "" : String(optionValue || ""),
        fields: fieldValues,
        text: txt,
      });
      if (new TextEncoder().encode(payload).length > 240 * 1024) {
        throw new Error("提交内容过大（超过 240 KB 限制），请缩减文本或文件大小。");
      }
      return payload;
    };

    const validateRequired = optionValue => {
      if (!hasFields) return;
      const lower = String(optionValue || "").trim().toLowerCase();
      if (["canceled", "cancel", "skip", "abort", "pause"].includes(lower)) return;
      const missing = [];
      for (const f of fields) {
        if (!f?.required) continue;
        const v = fieldValues[f.name];
        if (f.type === "checkbox") {
          if (v !== true) missing.push(f.label || f.name);
        } else if (f.type === "file") {
          if (!v || !v.name) missing.push(f.label || f.name);
        } else if (String(v ?? "").trim() === "") {
          missing.push(f.label || f.name);
        }
      }
      if (missing.length > 0) {
        throw new Error(`请填写必填项：${missing.join(", ")}`);
      }
    };

    const optionsList = Array.isArray(q.options) ? q.options : [];
    if (optionsList.length > 0) {
      const opts = document.createElement("div");
      opts.className = "question-options";
      for (const opt of optionsList) {
        const b = document.createElement("button");
        b.type = "button";
        const isActionOpen = opt.value === "opened" && q.action && !isDesktopHost();
        b.className = isActionOpen ? "btn primary" : "btn secondary";
        b.textContent = opt.description ? `${opt.label} — ${opt.description}` : opt.label;
        b.addEventListener("click", async () => {
          b.disabled = true;
          try {
            validateRequired(opt.value);
            if (isActionOpen) {
              const res = await openQuestionActionInNewTab(q.action);
              if (res.blocked && res.url) {
                const link = document.createElement("a");
                link.className = "btn primary";
                link.href = res.url;
                link.target = "_blank";
                link.rel = "noopener noreferrer";
                link.textContent = opt.label || "在新标签页打开";
                link.addEventListener("click", async () => {
                  try {
                    await api(`/apps/runs/${encodeURIComponent(run.id)}/answer`, { value: buildSubmission("opened", false) });
                    lastRenderedQuestionId = null;
                    pollRun();
                  } catch (err) {
                    showAlert(err.message);
                  }
                });
                b.replaceWith(link);
                showAlert("浏览器阻止了自动打开新标签页，请点击按钮手动打开。");
                return;
              }
            }
            await api(`/apps/runs/${encodeURIComponent(run.id)}/answer`, { value: buildSubmission(opt.value, false) });
            lastRenderedQuestionId = null;
            pollRun();
          } catch (err) {
            showAlert(err.message);
            b.disabled = false;
          }
        });
        opts.appendChild(b);
      }
      box.appendChild(opts);
    } else if (hasFields && !q.text) {
      const submitFormBtn = document.createElement("button");
      submitFormBtn.type = "button";
      submitFormBtn.className = "btn primary";
      submitFormBtn.textContent = "提交";
      submitFormBtn.addEventListener("click", async () => {
        submitFormBtn.disabled = true;
        try {
          validateRequired("submit");
          await api(`/apps/runs/${encodeURIComponent(run.id)}/answer`, { value: buildSubmission("submit", false) });
          lastRenderedQuestionId = null;
          pollRun();
        } catch (err) {
          showAlert(err.message);
          submitFormBtn.disabled = false;
        }
      });
      box.appendChild(submitFormBtn);
    }

    if (q.text) {
      const row = document.createElement("div");
      row.className = "monitor-actions";
      textInp = document.createElement("input");
      textInp.type = "text";
      textInp.placeholder = "填写补充说明或追问指令…";
      textInp.style.flex = "1";
      const submit = document.createElement("button");
      submit.type = "button";
      submit.className = "btn primary";
      submit.textContent = "提交";
      submit.addEventListener("click", async () => {
        if (!textInp.value.trim() && !hasFields) return;
        submit.disabled = true;
        try {
          validateRequired("");
          await api(`/apps/runs/${encodeURIComponent(run.id)}/answer`, { value: buildSubmission("", true) });
          lastRenderedQuestionId = null;
          pollRun();
        } catch (err) {
          showAlert(err.message);
          submit.disabled = false;
        }
      });
      row.append(textInp, submit);
      box.appendChild(row);
    }
  }

  async function pollRun() {
    if (!activeRunId) return;
    if (pollTimer) {
      clearTimeout(pollTimer);
      pollTimer = null;
    }
    const targetId = activeRunId;
    try {
      const d = await api(`/apps/runs/${encodeURIComponent(targetId)}?after=${afterSeq}`);
      if (targetId !== activeRunId) return;
      activeRunState = d.state || "";
      activeRunPaused = Boolean(d.paused);

      el("run-title").textContent = `${d.app_title || "一键自动化"} · ${d.action_title || d.action}`;
      const stateText = d.state === "running" && activeRunPaused ? "已暂停" : (STATE_LABEL[d.state] || d.state);
      el("run-meta").textContent = `${stateText} · ${formatTime(d.started)}`;
      const pauseBtn = el("pause-run-btn");
      pauseBtn.hidden = d.state !== "running";
      pauseBtn.disabled = false;
      pauseBtn.textContent = activeRunPaused ? "继续运行" : "暂停运行";
      pauseBtn.className = activeRunPaused ? "btn primary" : "btn secondary";
      el("cancel-run-btn").hidden = d.state !== "running";

      const statusBanner = el("status-banner");
      if (d.state === "running" && activeRunPaused) {
        statusBanner.textContent = d.status ? `已暂停（${d.status}）` : "运行已暂停，点击「继续运行」恢复执行";
        statusBanner.hidden = false;
      } else if (d.state === "running" && d.status) {
        statusBanner.textContent = d.status;
        statusBanner.hidden = false;
      } else {
        statusBanner.hidden = true;
      }

      const runError = el("run-error");
      if (d.error) {
        runError.textContent = d.error;
        runError.hidden = false;
      } else {
        runError.hidden = true;
      }

      renderQuestion(d);
      renderResult(d);
      renderArtifacts(d);

      const stepsList = el("steps-list");
      stepsList.replaceChildren();
      if (Array.isArray(d.steps) && d.steps.length > 0) {
        stepsList.hidden = false;
        for (const s of d.steps) {
          const li = document.createElement("li");
          li.textContent = `${s.name}（${STATE_LABEL[s.state] || s.state}）${s.error ? ` - ${s.error}` : ""}`;
          stepsList.appendChild(li);
        }
      } else {
        stepsList.hidden = true;
      }

      if (Array.isArray(d.log_lines) && d.log_lines.length > 0) {
        afterSeq = d.log_lines[d.log_lines.length - 1].seq;
        for (const line of d.log_lines) {
          logEntries.push({ seq: line.seq, level: line.level || "info", text: line.text || "" });
        }
        if (logEntries.length > 1500) logEntries = logEntries.slice(-1500);
      }
      renderFilteredLogs(d.state === "running");

      if (d.state === "running" || (d.log_lines && d.log_lines.length === 1000)) {
        pollTimer = setTimeout(pollRun, 1000);
      } else {
        refreshStatusBadges();
      }
    } catch (err) {
      if (targetId === activeRunId) {
        el("run-error").textContent = err.message;
        el("run-error").hidden = false;
      }
    }
  }

  async function refreshStatusBadges() {
    try {
      const [instData, menu] = await Promise.all([
        api("/instances").catch(() => null),
        api(`/apps/menus/${encodeURIComponent(APP_NAME)}/accounts`).catch(() => null),
      ]);
      if (instData) {
        cachedInstances = Array.isArray(instData) ? instData : (instData.instances || []);
        const runningCount = cachedInstances.filter(isRunning).length;
        instancesPill.textContent = `运行中实例 ${runningCount} / ${cachedInstances.length}`;
        instancesPill.classList.toggle("ok", runningCount > 0);
      }
      if (menu && Array.isArray(menu.records)) {
        cachedAccounts = menu.records;
        accountsPill.textContent = `已存账号 ${cachedAccounts.length}`;
      }
    } catch {}
  }

  function scheduleSyncTick() {
    if (syncTimer) clearTimeout(syncTimer);
    syncTimer = setTimeout(async () => {
      syncTick += 1;
      try {
        const runsData = await api(`/apps/runs?app=${encodeURIComponent(APP_NAME)}`).catch(() => null);
        if (runsData?.runs) latestRuns = runsData.runs;
        if (runsData && !activeRunId) {
          renderRecent((runsData.runs || []).slice(0, 15));
          maybeAutoMonitor(runsData.runs || []);
        }
        if (!activeRunId && syncTick % 2 === 0) {
          await refreshStatusBadges();
          if (Date.now() - lastLocalEditAt > 2000) {
            const uiStateData = await api(`/apps/ui-state/${encodeURIComponent(APP_NAME)}`).catch(() => null);
            if (uiStateData?.state && applyRemoteUIState(uiStateData.state)) {
              syncAiBar();
              renderPoolFilterSelects();
              renderInstanceChecklist();
              renderResumeInstanceChecklist();
              renderImportInstanceSelect();
              syncBatchUI();
              renderResumeAccountList();
              syncResumeUI();
            }
          }
        }
      } catch {}
      scheduleSyncTick();
    }, 2500);
  }

  for (const id of [
    "cfg-ai-assist", "cfg-ai-provider", "cfg-ai-user-prompt",
    "cfg-flow", "cfg-instance-mode", "cfg-target", "cfg-concurrency", "cfg-max-per-inst",
    "cfg-ip-window", "cfg-ip-max", "cfg-bad-ip-policy", "cfg-auto-retry",
    "cfg-instance-group", "cfg-instance-country", "cfg-instance-tag",
    "cfg-stop-done", "cfg-reset-browser", "cfg-test-after",
    "res-stage-unver", "res-stage-rec", "res-stage-claude", "res-stage-check", "res-include-invalid",
    "res-unverified-policy", "res-concurrency", "res-max-per-inst",
    "res-ip-window", "res-ip-max", "res-bad-ip-policy", "res-auto-retry", "res-ip-change-policy",
    "res-instance-group", "res-instance-country", "res-instance-tag",
    "res-instance-mode", "res-stop-done",
    "chk-proton", "chk-recovery", "chk-claude", "chk-session", "chk-ip-change-policy", "chk-instance-group",
  ]) {
    el(id)?.addEventListener("change", readAllConfigsFromUI);
  }

  el("open-accounts-btn").addEventListener("click", () => {
    if (isDesktopHost()) {
      showAlert("桌面模式下请在左侧「Cage 管理中心 → 账号管理」中查看，免重复弹出管理窗口。");
      return;
    }
    openQuestionActionInNewTab({ kind: "open_hub_route", path: "/#app-menu/mcp-test/accounts" }).catch(err => showAlert(err.message));
  });

  el("toggle-settings-btn").addEventListener("click", () => {
    const form = el("quick-settings-form");
    form.hidden = !form.hidden;
    if (!form.hidden) syncQuickSettingsForm();
  });
  el("cancel-settings-btn").addEventListener("click", () => {
    el("quick-settings-form").hidden = true;
  });
  el("quick-settings-form").addEventListener("submit", async event => {
    event.preventDefault();
    showAlert("");
    const pw = el("set-tester-password").value;
    const rec = el("set-recovery-email").value.trim();
    const showWin = el("set-show-window").checked ? "on" : "";
    const settings = { recovery_email: rec, show_instance_window: showWin };
    if (pw) settings.tester_password = pw;
    try {
      await api("/apps", { action: "settings", name: APP_NAME, settings });
      el("quick-settings-form").hidden = true;
      await loadSummary();
    } catch (err) {
      showAlert(err.message);
    }
  });

  el("res-inst-pick-all-btn").addEventListener("click", () => {
    cfg.res_instances = resumePoolInstances().map(i => i.id);
    saveStoredConfig();
    renderResumeInstanceChecklist();
    syncResumeUI();
  });
  el("res-inst-pick-clear-btn").addEventListener("click", () => {
    cfg.res_instances = [];
    saveStoredConfig();
    renderResumeInstanceChecklist();
    syncResumeUI();
  });

  el("pick-all-btn").addEventListener("click", () => {
    cfg.instances = batchPoolInstances().map(i => i.id);
    saveStoredConfig();
    renderInstanceChecklist();
    syncBatchUI();
  });
  el("pick-unused-btn").addEventListener("click", () => {
    const stats = computeInstanceStats();
    cfg.instances = batchPoolInstances().filter(i => (stats.get(i.id)?.total || 0) === 0).map(i => i.id);
    saveStoredConfig();
    renderInstanceChecklist();
    syncBatchUI();
  });
  el("pick-clear-btn").addEventListener("click", () => {
    cfg.instances = [];
    saveStoredConfig();
    renderInstanceChecklist();
    syncBatchUI();
  });

  el("res-pick-all-btn").addEventListener("click", () => {
    cfg.res_usernames = getResumeMatches(true).map(x => x.acc.username);
    saveStoredConfig();
    renderResumeAccountList();
    syncResumeUI();
  });
  el("res-pick-half-btn").addEventListener("click", () => {
    cfg.res_usernames = getResumeMatches(true)
      .filter(x => x.stage === "needs_recovery" || x.stage === "needs_claude")
      .map(x => x.acc.username);
    saveStoredConfig();
    renderResumeAccountList();
    syncResumeUI();
  });
  el("res-pick-clear-btn").addEventListener("click", () => {
    cfg.res_usernames = [];
    saveStoredConfig();
    renderResumeAccountList();
    syncResumeUI();
  });

  el("toggle-batch-btn").addEventListener("click", () => {
    batchForm.hidden = !batchForm.hidden;
    el("toggle-batch-btn").textContent = batchForm.hidden ? "配置参数" : "收起配置";
  });
  el("toggle-resume-btn").addEventListener("click", () => {
    resumeForm.hidden = !resumeForm.hidden;
    el("toggle-resume-btn").textContent = resumeForm.hidden ? "选择处理方式" : "收起选项";
  });

  el("refresh-btn").addEventListener("click", loadSummary);
  el("start-register-btn").addEventListener("click", () => {
    readAllConfigsFromUI();
    if (cfg.instance_mode === "selected" && (!cfg.instances || cfg.instances.length === 0)) {
      batchForm.hidden = false;
      el("toggle-batch-btn").textContent = "收起配置";
      showAlert("请至少勾选 1 个参与批量的实例。");
      return;
    }
    const payload = {
      flow_mode: cfg.flow_mode,
      instance_mode: cfg.instance_mode,
      target_count: cfg.target_count,
      concurrency: cfg.concurrency,
      max_accounts_per_instance: cfg.max_accounts_per_instance,
      ip_quota_window_hours: cfg.ip_quota_window_hours,
      ip_quota_max_count: cfg.ip_quota_max_count,
      bad_ip_policy: cfg.bad_ip_policy,
      auto_retry_rounds: cfg.auto_retry_rounds,
      instance_group: cfg.instance_group || "",
      instance_country: cfg.instance_country || "",
      instance_tag: cfg.instance_tag || "",
      stop_when_done: cfg.stop_when_done,
      reset_browser: cfg.reset_browser,
      test_after: cfg.test_after,
      ai_assist: cfg.ai_assist,
      ai_provider: cfg.ai_provider,
      ai_user_prompt: cfg.ai_user_prompt || "",
    };
    if (cfg.instance_mode === "selected") payload.instances = cfg.instances;
    startAction("test", payload);
  });

  el("start-resume-btn").addEventListener("click", () => {
    readAllConfigsFromUI();
    const matches = getResumeMatches(false);
    if (matches.length === 0) {
      resumeForm.hidden = false;
      el("toggle-resume-btn").textContent = "收起选项";
      showAlert("没有匹配到可继续处理的账号。");
      return;
    }
    if (cfg.res_instance_mode === "selected" && (!cfg.res_instances || cfg.res_instances.length === 0)) {
      resumeForm.hidden = false;
      el("toggle-resume-btn").textContent = "收起选项";
      showAlert("当前选择了指定实例调度，请在下方勾选至少 1 台参与续跑的实例。");
      return;
    }
    const payload = {
      stages: cfg.res_stages,
      usernames: cfg.res_usernames,
      unverified_policy: cfg.res_unverified_policy,
      concurrency: cfg.res_concurrency,
      max_accounts_per_instance: clampInt(cfg.res_max_per_inst, 1, 1, 5),
      ip_quota_window_hours: cfg.res_ip_window,
      ip_quota_max_count: cfg.res_ip_max,
      bad_ip_policy: cfg.res_bad_ip_policy,
      auto_switch_bad_ip: cfg.res_bad_ip_policy === "transfer",
      auto_retry_rounds: cfg.res_auto_retry,
      ip_change_policy: cfg.res_ip_change_policy || "same_country",
      instance_group: cfg.res_instance_group || "",
      instance_country: cfg.res_instance_country || "",
      instance_tag: cfg.res_instance_tag || "",
      instance_mode: cfg.res_instance_mode,
      stop_when_done: cfg.res_stop_done,
      include_marked_invalid: cfg.res_include_invalid,
      test_after: cfg.test_after,
      ai_assist: cfg.ai_assist,
      ai_provider: cfg.ai_provider,
      ai_user_prompt: cfg.ai_user_prompt || "",
    };
    if (cfg.res_instance_mode === "selected") payload.instances = cfg.res_instances;
    startAction("resume-accounts", payload);
  });

  el("start-check-btn").addEventListener("click", () => startAction("check-keys", {}));
  el("start-check-unchecked-btn").addEventListener("click", () => startAction("check-keys", { only_unchecked: true }));
  el("start-deep-check-btn")?.addEventListener("click", () => {
    readAllConfigsFromUI();
    if (!cfg.chk_proton && !cfg.chk_recovery && !cfg.chk_claude && !cfg.chk_session) {
      showAlert("请至少勾选 1 项检测内容。");
      return;
    }
    startAction("check-accounts", {
      check_proton: Boolean(cfg.chk_proton),
      check_recovery: Boolean(cfg.chk_recovery),
      check_claude: Boolean(cfg.chk_claude),
      check_session_key: Boolean(cfg.chk_session),
      ip_change_policy: cfg.chk_ip_change_policy || "same_country",
      instance_group: cfg.chk_instance_group || "",
      concurrency: cfg.res_concurrency || 2,
      stop_when_done: true,
      ai_assist: cfg.ai_assist,
      ai_provider: cfg.ai_provider,
      ai_user_prompt: cfg.ai_user_prompt || "",
    });
  });
  el("toggle-import-btn").addEventListener("click", () => {
    importForm.hidden = !importForm.hidden;
  });
  el("cancel-import-btn").addEventListener("click", () => {
    importForm.hidden = true;
  });
  el("imp-batch-mode").addEventListener("change", () => {
    const batch = el("imp-batch-mode").checked;
    el("imp-single-grid").hidden = batch;
    el("imp-batch-box").hidden = !batch;
    el("imp-email").required = !batch;
  });
  importForm.addEventListener("submit", event => {
    event.preventDefault();
    readAllConfigsFromUI();
    const isBatch = el("imp-batch-mode").checked;
    if (isBatch) {
      const batchText = el("imp-batch-text").value.trim();
      if (!batchText) {
        showAlert("请粘贴至少一行批量导入账号。");
        return;
      }
      startAction("import-account", {
        batch_text: batchText,
        stop_when_done: el("imp-stop-done").checked,
        ai_assist: cfg.ai_assist,
        ai_provider: cfg.ai_provider,
        ai_user_prompt: cfg.ai_user_prompt || "",
      });
      return;
    }
    const inputs = {
      email: el("imp-email").value.trim(),
      stop_when_done: el("imp-stop-done").checked,
      ai_assist: cfg.ai_assist,
      ai_provider: cfg.ai_provider,
      ai_user_prompt: cfg.ai_user_prompt || "",
    };
    if (el("imp-password").value) inputs.password = el("imp-password").value;
    if (el("imp-ip").value.trim()) inputs.ip = el("imp-ip").value.trim();
    if (el("imp-instance").value.trim()) inputs.instance_id = el("imp-instance").value.trim();
    if (el("imp-key").value.trim()) inputs.session_key = el("imp-key").value.trim();
    startAction("import-account", inputs);
  });

  el("log-filter-input").addEventListener("input", () => renderFilteredLogs(activeRunState === "running"));
  el("log-level-select").addEventListener("change", () => renderFilteredLogs(activeRunState === "running"));
  el("log-autoscroll").addEventListener("change", () => renderFilteredLogs(activeRunState === "running"));
  el("log-copy-btn").addEventListener("click", async () => {
    const text = el("logs-pre").textContent || "";
    try {
      await navigator.clipboard.writeText(text);
      const btn = el("log-copy-btn");
      btn.textContent = "已复制";
      setTimeout(() => { btn.textContent = "复制日志"; }, 1200);
    } catch {
      showAlert("复制失败，请手动选中日志内容复制。");
    }
  });
  el("pause-run-btn").addEventListener("click", async () => {
    if (!activeRunId) return;
    const btn = el("pause-run-btn");
    btn.disabled = true;
    try {
      const endpoint = activeRunPaused ? "resume" : "pause";
      await api(`/apps/runs/${encodeURIComponent(activeRunId)}/${endpoint}`, {});
      await pollRun();
    } catch (err) {
      btn.disabled = false;
      showAlert(err.message);
    }
  });
  el("cancel-run-btn").addEventListener("click", async () => {
    if (!activeRunId) return;
    try {
      await api(`/apps/runs/${encodeURIComponent(activeRunId)}/cancel`, {});
      pollRun();
    } catch (err) {
      showAlert(err.message);
    }
  });
  el("back-btn").addEventListener("click", closeMonitor);

  function showSingletonOverlay(displaced, holder) {
    hasLease = false;
    if (pollTimer) { clearTimeout(pollTimer); pollTimer = null; }
    if (syncTimer) { clearTimeout(syncTimer); syncTimer = null; }
    if (leaseTimer) { clearTimeout(leaseTimer); leaseTimer = null; }
    const holderName = holder?.client_label || "另一个窗口";
    singletonTitle.textContent = displaced ? "控制权已迁移至其他窗口" : "「一键自动化」已在其他窗口运行";
    singletonDesc.textContent = displaced
      ? `控制权已被「${holderName}」接管，当前窗口已停止轮询以避免重复操作。如需回到这里操作，可随时一键接管并同步当前全部进度。`
      : `当前活动终端为「${holderName}」。应用采用单例模式运行，如需在此窗口查看并继续操作，可点击下方按钮关闭原端控制权并无缝迁移进度。`;
    singletonOverlay.hidden = false;
  }

  async function claimViewLease(force = false) {
    try {
      const res = await api(`/apps/view-lease/${encodeURIComponent(APP_NAME)}`, {
        action: "claim",
        client_id: CLIENT_ID,
        client_label: CLIENT_LABEL,
        force,
      });
      if (res?.owner) {
        hasLease = true;
        singletonOverlay.hidden = true;
        scheduleLeaseHeartbeat();
        return true;
      }
      showSingletonOverlay(false, res?.holder);
      return false;
    } catch {
      // Fallback: if lease endpoint unavailable, allow normal UI load.
      hasLease = true;
      singletonOverlay.hidden = true;
      return true;
    }
  }

  function scheduleLeaseHeartbeat() {
    if (leaseTimer) clearTimeout(leaseTimer);
    if (!hasLease) return;
    leaseTimer = setTimeout(async () => {
      if (!hasLease) return;
      try {
        const res = await api(`/apps/view-lease/${encodeURIComponent(APP_NAME)}`, {
          action: "heartbeat",
          client_id: CLIENT_ID,
          client_label: CLIENT_LABEL,
        });
        if (res && res.owner === false) {
          showSingletonOverlay(Boolean(res.displaced), res.holder);
          return;
        }
      } catch {}
      if (hasLease) scheduleLeaseHeartbeat();
    }, 2500);
  }

  takeoverBtn.addEventListener("click", async () => {
    takeoverBtn.disabled = true;
    try {
      const ok = await claimViewLease(true);
      if (ok) {
        dismissedRunId = "";
        activeRunId = "";
        monitorView.hidden = true;
        launcherView.hidden = false;
        await loadSummary();
        scheduleSyncTick();
      }
    } finally {
      takeoverBtn.disabled = false;
    }
  });

  const closeConfirmOverlay = el("close-confirm-overlay");
  const closeStayBtn = el("close-stay-btn");
  const closeBgBtn = el("close-bg-btn");
  const closeStopBtn = el("close-stop-btn");

  function runningRunId() {
    if (activeRunId && activeRunState === "running") return activeRunId;
    return latestRuns.find(r => r.state === "running")?.id || "";
  }

  let releasePromise = null;

  async function releaseViewLeaseNow() {
    if (!hasLease) return;
    hasLease = false;
    if (leaseTimer) {
      clearTimeout(leaseTimer);
      leaseTimer = null;
    }
    if (releasePromise) return releasePromise;
    releasePromise = Promise.race([
      api(`/apps/view-lease/${encodeURIComponent(APP_NAME)}`, {
        action: "release",
        client_id: CLIENT_ID,
      }).catch(() => null),
      new Promise(resolve => setTimeout(resolve, 800)),
    ]);
    await releasePromise;
  }

  async function requestNativeClose() {
    await releaseViewLeaseNow();
    if (window.cageApp?.close) {
      window.cageApp.close();
    } else if (isDesktopWindow) {
      window.chrome.webview.postMessage({ action: "closeAppWindow" });
    } else {
      window.close();
    }
  }

  function handleWindowCloseRequest() {
    if (!singletonOverlay.hidden) return false;
    const rid = runningRunId();
    if (rid) {
      if (closeConfirmOverlay) {
        closeConfirmOverlay.hidden = false;
        closeStayBtn?.focus();
        return true;
      }
      return false;
    }
    if (isDesktopWindow && hasLease) {
      void requestNativeClose();
      return true;
    }
    return false;
  }

  if (window.cageApp?.onCloseRequested) {
    window.cageApp.onCloseRequested(() => handleWindowCloseRequest());
  } else {
    window.__cageCloseRequested = () => handleWindowCloseRequest();
  }

  window.addEventListener("beforeunload", event => {
    if (runningRunId()) {
      event.preventDefault();
      event.returnValue = "";
    }
  });

  closeStayBtn?.addEventListener("click", () => {
    if (closeConfirmOverlay) closeConfirmOverlay.hidden = true;
  });

  closeBgBtn?.addEventListener("click", () => {
    if (closeConfirmOverlay) closeConfirmOverlay.hidden = true;
    requestNativeClose();
  });

  closeStopBtn?.addEventListener("click", async () => {
    closeStopBtn.disabled = true;
    if (closeBgBtn) closeBgBtn.disabled = true;
    if (closeStayBtn) closeStayBtn.disabled = true;
    try {
      const ids = [...new Set([
        ...(activeRunId && activeRunState === "running" ? [activeRunId] : []),
        ...latestRuns.filter(r => r.state === "running").map(r => r.id),
      ])];
      await Promise.all(ids.map(id => api(`/apps/runs/${encodeURIComponent(id)}/cancel`, {}).catch(() => null)));
      activeRunState = "canceled";
      latestRuns = [];
    } finally {
      if (closeConfirmOverlay) closeConfirmOverlay.hidden = true;
      closeStopBtn.disabled = false;
      if (closeBgBtn) closeBgBtn.disabled = false;
      if (closeStayBtn) closeStayBtn.disabled = false;
      requestNativeClose();
    }
  });

  closeDupBtn.addEventListener("click", () => {
    if (isDesktopWindow) {
      requestNativeClose();
    } else {
      window.close();
      singletonDesc.textContent = "浏览器禁止脚本直接关闭标签页，请手动关闭本标签页即可。";
    }
  });

  window.addEventListener("pagehide", () => {
    if (!hasLease || !navigator.sendBeacon) return;
    try {
      const payload = new Blob([JSON.stringify({ action: "release", client_id: CLIENT_ID })], { type: "application/json" });
      navigator.sendBeacon(`/api/apps/view-lease/${encodeURIComponent(APP_NAME)}`, payload);
    } catch {}
  });

  syncAiBar();
  syncBatchUI();
  syncResumeUI();
  claimViewLease(false).then(ok => {
    if (ok) {
      loadSummary();
      scheduleSyncTick();
    }
  });
})();
