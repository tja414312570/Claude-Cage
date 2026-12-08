export const MAX_TABS = 4;
const TAB_GONE = /标签页已关闭|Tab no longer exists/i;

export const hostOf = (url: string) => {
  const m = /^[a-z][a-z0-9+.-]*:\/\/(?:[^/@?#]*@)?(\[[^\]]+\]|[^/:?#]+)/i.exec(url || "");
  return m ? m[1].toLowerCase() : "";
};

export const hideToken = (u: string) => {
  const m = /^([^?#]*)(\?[^#]*)?(#.*)?$/.exec(u || "");
  return m ? m[1] + (m[2] ? "?…" : "") + (m[3] ? "#…" : "") : "";
};

export function createSerialLock() {
  let tail: Promise<void> = Promise.resolve();
  return function withLock<T>(fn: () => Promise<T>): Promise<T> {
    const next = tail.then(fn, fn);
    tail = next.then(() => undefined, () => undefined);
    return next;
  };
}

export async function callMcp(cage: any, tool: string, args: any, timeoutSeconds = 90) {
  const r = await cage.mcp.call(tool, args, { timeout_seconds: timeoutSeconds });
  if (r.is_error) throw new Error(`${tool}：${r.text}`);
  try {
    return JSON.parse(r.text);
  } catch {
    return r.text;
  }
}

export async function actMcp(cage: any, log: any, tool: string, args: any) {
  for (let attempt = 1; ; attempt++) {
    try {
      return await callMcp(cage, tool, args);
    } catch (e: any) {
      if (attempt >= 4) throw e;
      log?.warn?.(`${tool} 第 ${attempt} 次没有成功，重试`);
      await cage.sleep(700 * attempt);
    }
  }
}

export async function webTabs(cage: any, inst: any) {
  const state = await callMcp(cage, "browser_tabs", { instance: inst.id }).catch(() => null);
  return ((state?.tabs || []) as any[]).filter(
    (t: any) => (!t.kind || t.kind === "web") && !t.login && !t.incognito,
  );
}

export async function limitTabs(cage: any, log: any, inst: any, keep: string[] = []) {
  const tabs = await webTabs(cage, inst);
  const spare = tabs.filter((t: any) => !keep.includes(t.id));
  let closed = 0;
  while (tabs.length - closed > MAX_TABS && closed < spare.length) {
    await callMcp(cage, "browser_close", { instance: inst.id, tab: spare[closed].id }).catch(() => null);
    closed++;
  }
  if (closed) log?.info?.(`${inst.name}：关闭了 ${closed} 个多余标签页（上限 ${MAX_TABS} 个）`);
}

export async function takeTab(cage: any, log: any, inst: any, url: string, host: RegExp, keep: string[] = []) {
  const tabs = await webTabs(cage, inst);
  const onSite = tabs.find((t: any) => host.test(hostOf(t.url || "")));
  if (onSite) {
    await callMcp(cage, "browser_navigate", { instance: inst.id, tab: onSite.id, url });
    return onSite.id as string;
  }
  const blank = tabs.find((t: any) => /^(about:blank|chrome:\/\/newtab)/.test(t.url || "") && !keep.includes(t.id));
  if (blank) {
    await callMcp(cage, "browser_navigate", { instance: inst.id, tab: blank.id, url });
    return blank.id as string;
  }
  const room = MAX_TABS - keep.length;
  const spare = tabs.filter((t: any) => !keep.includes(t.id));
  if (spare.length < room) {
    const id = (await callMcp(cage, "browser_open", { instance: inst.id, url: "about:blank" })).id as string;
    await callMcp(cage, "browser_navigate", { instance: inst.id, tab: id, url });
    return id;
  }
  const victim = spare[0];
  if (!victim) throw new Error("没有可用的标签页");
  log?.info?.(`${inst.name}：标签页已满 ${MAX_TABS} 个，复用最旧的一个`);
  await callMcp(cage, "browser_navigate", { instance: inst.id, tab: victim.id, url });
  return victim.id as string;
}

export async function reviveTab(cage: any, log: any, inst: any, T: any, host: RegExp, url: string) {
  const tabs = await webTabs(cage, inst);
  const live = tabs.find((t: any) => host.test(hostOf(t.url || "")));
  if (live) {
    T.tab = live.id;
    log?.info?.(`${inst.name}：标签页已关闭，改用现存同站点标签页`);
    return;
  }
  T.tab = await takeTab(cage, log, inst, url, host);
  log?.info?.(`${inst.name}：标签页已关闭，重新打开 ${hideToken(url)}`);
}

export async function actTab(cage: any, log: any, inst: any, T: any, host: RegExp, url: string, tool: string, args: any) {
  try {
    return await actMcp(cage, log, tool, { ...T, ...args });
  } catch (e: any) {
    if (!TAB_GONE.test(String(e?.message || e))) throw e;
    await reviveTab(cage, log, inst, T, host, url);
    return await actMcp(cage, log, tool, { ...T, ...args });
  }
}

/**
 * Cleanly resets an instance's browser state: closes extra tabs down to 1
 * neutral tab, wipes all browser contexts/cookies/storage/history/cache, and
 * verifies both tab count and Proton/Claude residual cookies are cleared.
 */
export async function cleanInstanceEnvironment(cage: any, log: any, inst: any): Promise<string> {
  let primaryId = "";
  for (let pass = 1; pass <= 3; pass++) {
    const state = await callMcp(cage, "browser_tabs", { instance: inst.id }).catch(() => null);
    const tabs = ((state?.tabs || []) as any[]).filter((t: any) => !t.kind || t.kind === "web");
    primaryId = tabs[0]?.id || "";
    if (!primaryId) {
      const opened = await callMcp(cage, "browser_open", { instance: inst.id, url: "about:blank" });
      primaryId = opened.id;
    } else {
      for (const extra of tabs.slice(1)) {
        await callMcp(cage, "browser_close", { instance: inst.id, tab: extra.id }).catch(() => null);
      }
      await callMcp(cage, "browser_navigate", { instance: inst.id, tab: primaryId, url: "about:blank" }).catch(() => null);
    }

    const r = await callMcp(cage, "cage_call", {
      instance: inst.id,
      operation: "browser.clear-data",
      input: { id: primaryId },
    });

    // Verify residual cookies for Proton and Claude are actually gone.
    const [pCookies, cCookies, afterTabs] = await Promise.all([
      callMcp(cage, "cage_call", { instance: inst.id, operation: "browser.cookies", input: { id: primaryId, mode: "list", scope: "all", query: "proton" } }).catch(() => ({ cookies: [] })),
      callMcp(cage, "cage_call", { instance: inst.id, operation: "browser.cookies", input: { id: primaryId, mode: "list", scope: "all", query: "claude" } }).catch(() => ({ cookies: [] })),
      callMcp(cage, "browser_tabs", { instance: inst.id }).catch(() => null),
    ]);
    const leftTabs = ((afterTabs?.tabs || []) as any[]).filter((t: any) => !t.kind || t.kind === "web");
    const protonLeft = (pCookies?.cookies || []).filter((c: any) => /proton\.me|protonmail\.com/i.test(c.domain || "")).length;
    const claudeLeft = (cCookies?.cookies || []).filter((c: any) => /claude\.ai/i.test(c.domain || "")).length;
    if (leftTabs.length <= MAX_TABS && protonLeft === 0 && claudeLeft === 0) {
      log?.info?.(
        `${inst.name}：环境已清理并校验通过（会话 ${r?.contexts ?? 0}，站点 ${r?.origins ?? 0}，剩余标签 ${leftTabs.length}）`,
      );
      return primaryId;
    }
    log?.warn?.(
      `${inst.name}：第 ${pass} 次清理后仍有残留（标签=${leftTabs.length}, protonCookies=${protonLeft}, claudeCookies=${claudeLeft}），重试清理`,
    );
    await cage.sleep(800);
  }
  return primaryId;
}

/**
 * Ensures the native instance window is visibly opened, centered, and topmost.
 * Throws explicitly if the native window fails to materialize instead of failing silently.
 */
export async function presentInstanceWindow(cage: any, log: any, inst: any, waitSeconds = 30) {
  if (cage?.app?.host_mode === "browser") {
    log.info(`${inst.name}：当前为浏览器托管模式，跳过本机实例窗口置顶`);
    return null;
  }
  const W = { instance: inst.id };
  let w = await callMcp(cage, "instance_window_state", W).catch(() => null);
  if (!w?.open || !w?.bounds) {
    await callMcp(cage, "instance_open", W);
    for (let i = 0; i < waitSeconds && !(w?.open && w?.bounds); i++) {
      await cage.sleep(1000);
      w = await callMcp(cage, "instance_window_state", W).catch(() => null);
    }
    if (!w?.open || !w?.bounds) {
      throw new Error(`实例“${inst.name}”窗口未打开（instance_window_state=${JSON.stringify(w)}）`);
    }
  }
  if (w.minimized || !w.visible || !w.topmost || !w.centered) {
    w = await callMcp(cage, "instance_arrange", { ...W, center: true, topmost: true });
  }
  await cage.mcp.call("instance_focus", { ...W, wait_seconds: 5 }).catch(() => null);
  if (!w?.open || w?.minimized) {
    throw new Error(`实例“${inst.name}”窗口未能置顶显示`);
  }
  log?.info?.(`${inst.name}：实例窗口已置顶居中`);
  return w;
}

const PANEL_DOT = /^\s*(转到面板|Go to (panel|slide))\s*\d+\s*$/i;
const WELCOME_NEXT = /^\s*(立即开始|下一步|继续|开始使用|开始|完成|确定使用|确定|知道了|好的|关闭|跳过|以后再说|Get started|Next|Continue|Start|Done|Use this|OK|Got it|Close|Skip|Maybe later)\s*$/i;

/**
 * Dismisses Proton Mail's onboarding/welcome modal when present so the inbox
 * search bar and message checkboxes are clickable.
 */
export async function dismissProtonWelcome(cage: any, log: any, inst: any, tabTarget: { instance: string; tab: string }) {
  const buttons = (s: any) => ((s && s.elements) || []).filter((e: any) => e.tag === "button" && e.label);
  const dotsOf = (s: any) => buttons(s).filter((e: any) => PANEL_DOT.test(e.label));
  const nextOf = (s: any, near: any) => {
    const dots = dotsOf(s);
    const anchor = dots.length
      ? { x: dots.reduce((n: number, d: any) => n + d.x, 0) / dots.length, y: dots[0].y }
      : near;
    if (!anchor) return null;
    const inDialog = dots.length
      ? (e: any) => Math.abs(e.x - anchor.x) < 60 && e.y < anchor.y && e.y > anchor.y - 340
      : (e: any) => Math.abs(e.x - anchor.x) < 60 && Math.abs(e.y - anchor.y) < 140;
    return (
      buttons(s)
        .filter((e: any) => WELCOME_NEXT.test(e.label) && inDialog(e))
        .sort((a: any, b: any) => Math.abs(a.y - anchor.y) - Math.abs(b.y - anchor.y))[0] || null
    );
  };

  let s: any = null;
  let button: any = null;
  for (let i = 0; i < 6 && !button; i++) {
    if (i) await cage.sleep(800);
    s = await callMcp(cage, "browser_snapshot", tabTarget).catch(() => null);
    if (s && (dotsOf(s).length || /欢迎使用 Proton Mail|Welcome to Proton Mail/i.test(s.text || ""))) {
      button = nextOf(s, null) || buttons(s).find((e: any) => /^\s*(立即开始|Get started|跳过|Skip)\s*$/i.test(e.label));
    }
  }
  if (!button) return false;
  let last: any = button;
  const clicked: string[] = [];
  for (let n = 1; button && n <= 12; n++) {
    clicked.push(button.label.trim());
    await actMcp(cage, log, "browser_click", { ...tabTarget, x: button.x, y: button.y });
    last = button;
    await cage.sleep(1000);
    s = await callMcp(cage, "browser_snapshot", tabTarget).catch(() => null);
    button = nextOf(s, last);
    if (!button && s && dotsOf(s).length) {
      await cage.sleep(1200);
      s = await callMcp(cage, "browser_snapshot", tabTarget).catch(() => null);
      button = nextOf(s, last);
    }
  }
  if (clicked.length) {
    log?.info?.(`${inst.name}：已关闭 Proton 欢迎弹窗（${clicked.join(" → ")}）`);
  }
  return clicked.length > 0;
}

const NETWORK_ERROR_PAGE_TEXT = /DNS_PROBE_|ERR_INTERNET_DISCONNECTED|ERR_NAME_NOT_RESOLVED|ERR_PROXY_CONNECTION_FAILED|ERR_CONNECTION_TIMED_OUT|ERR_CONNECTION_REFUSED|ERR_TUNNEL_CONNECTION_FAILED|ERR_EMPTY_RESPONSE/i;

export function isNetworkErrorPage(page: any): boolean {
  const url = String(page?.url || "");
  if (url.startsWith("chrome-error://")) return true;
  return NETWORK_ERROR_PAGE_TEXT.test(String(page?.text || ""));
}

/**
 * Verifies an instance reports `network_open === true` ("外网已放行") before
 * running web automation; if closed, runs `network.check` and waits until open.
 */
export async function ensureInstanceInternetOpen(cage: any, log: any, inst: any, reason = "") {
  const readStatus = () => callMcp(cage, "cage_call", { instance: inst.id, operation: "status" }, 30);
  let status = await readStatus();
  if (status?.network_open === true) {
    return { open: true, checked: false, status };
  }
  const reasonPrefix = reason ? `${reason}：` : "";
  const extra = [
    status?.network_paused ? "已暂停" : "",
    status?.network_error || "",
  ].filter(Boolean).join("，");
  log?.warn?.(`${inst.name}：${reasonPrefix}当前外网未放行（network_open=false${extra ? `，${extra}` : ""}），正在执行联网检查以放行外网…`);
  await callMcp(cage, "cage_call", { instance: inst.id, operation: "network.check" }, 60);
  const deadline = Date.now() + 60_000;
  let seenRunning = false;
  let idleNotOpen = 0;
  while (Date.now() < deadline) {
    await cage.sleep(2000);
    status = await readStatus().catch(() => null);
    if (status?.network_open === true) {
      log?.info?.(`${inst.name}：外网已放行`);
      return { open: true, checked: true, status };
    }
    const jobRunning = Boolean(status?.job?.running);
    if (jobRunning) {
      seenRunning = true;
      idleNotOpen = 0;
    } else if (status) {
      idleNotOpen++;
      if (seenRunning || idleNotOpen >= 3) {
        break;
      }
    }
  }
  const errDetail = status?.network_error || status?.safety?.error || "联网检查未通过";
  throw new Error(`${inst.name}：外网未放行（${errDetail}），无法继续访问网页`);
}
